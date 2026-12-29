package ingest_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/briefing"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/ipc"
	"marro/core/internal/snapshot"
	"marro/core/internal/timeline"
)

func openTestEnv(t *testing.T) (*index.Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "marro.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dir
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func countTable(t *testing.T, store *index.Store, table string) int {
	t.Helper()
	var n int
	if err := store.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// Test 1: Re-importing the exact same log 10 times produces zero duplicate records or tokens.
func TestM1_01_IdempotentReimportTenTimes(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	logPath := filepath.Join(claudeRoot, "proj-a", "sess-idem-1.jsonl")
	mustWriteFile(t, logPath, strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T09:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Fix login timeout"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T09:00:05Z","costUSD":0.025,"message":{"id":"msg-1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Fixed timeout"}],"usage":{"input_tokens":1000,"output_tokens":300,"cache_read_input_tokens":200,"cache_creation_input_tokens":50}}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()

	var firstRecs, firstUsage int
	for i := 0; i < 10; i++ {
		// Force re-parse on half of the passes by bumping mtime to prove DB-level idempotency.
		if i%2 == 1 {
			ts := time.Now().Add(time.Duration(i) * time.Second)
			_ = os.Chtimes(logPath, ts, ts)
		}
		if _, err := col.SyncAll(ctx); err != nil {
			t.Fatalf("pass %d sync: %v", i, err)
		}
		if i == 0 {
			firstRecs = countTable(t, store, "records")
			firstUsage = countTable(t, store, "usage_events")
		}
	}

	if got := countTable(t, store, "records"); got != firstRecs || got < 2 {
		t.Fatalf("records drifted after 10 imports: got %d want %d", got, firstRecs)
	}
	if got := countTable(t, store, "usage_events"); got != firstUsage || got != 1 {
		t.Fatalf("usage_events drifted after 10 imports: got %d want 1", got)
	}
	sess, err := store.GetSession(ctx, "claude:sess-idem-1")
	if err != nil || sess == nil || sess.InputTokens == nil || *sess.InputTokens != 1000 {
		t.Fatalf("unexpected session input_tokens after 10 imports: %+v err=%v", sess, err)
	}
}

// Test 2: Single message containing text + multiple tool_use blocks sharing one EvidenceID preserves ALL blocks.
func TestM1_02_MultiToolBlocksShareEvidenceID(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	logPath := filepath.Join(claudeRoot, "proj-a", "sess-multi-block.jsonl")
	mustWriteFile(t, logPath, strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T10:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Inspect and edit two files"}}`,
		`{"type":"assistant","uuid":"a-shared","timestamp":"2026-12-20T10:00:05Z","message":{"id":"msg-shared","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Running three tools now"},{"type":"tool_use","id":"call-1","name":"Read","input":{"file_path":"a.go"}},{"type":"tool_use","id":"call-2","name":"Edit","input":{"file_path":"b.go"}},{"type":"tool_use","id":"call-3","name":"Bash","input":{"command":"go test ./..."}}]}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	if _, err := col.SyncAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	recs, err := store.ListSessionRecords(context.Background(), "claude:sess-multi-block")
	if err != nil {
		t.Fatal(err)
	}
	// Expect 1 user message + 1 text block + 3 tool_call blocks = 5 records total.
	if len(recs) != 5 {
		t.Fatalf("expected 5 records (1 user + 1 text + 3 tool_use), got %d: %+v", len(recs), recs)
	}
	toolCalls := 0
	sharedEvidence := map[string]int{}
	for _, r := range recs {
		if r.Kind == "tool_call" {
			toolCalls++
		}
		if r.EvidenceID != "" {
			sharedEvidence[r.EvidenceID]++
		}
	}
	if toolCalls != 3 {
		t.Fatalf("expected 3 tool_call records preserved, got %d", toolCalls)
	}
	foundShared := false
	for _, cnt := range sharedEvidence {
		if cnt == 4 {
			foundShared = true
		}
	}
	if !foundShared {
		t.Fatalf("expected 4 records sharing one EvidenceID, got map %v", sharedEvidence)
	}
}

// Test 3: Partial trailing JSONL line without newline is deferred and cleanly resumed after flush.
func TestM1_03_PartialTrailingLineRecovery(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	logPath := filepath.Join(claudeRoot, "proj-a", "sess-partial.jsonl")

	line1 := `{"type":"user","uuid":"u1","timestamp":"2026-12-20T11:00:00Z","cwd":"/work/app","message":{"role":"user","content":"First complete turn"}}` + "\n"
	line2PartA := `{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T11:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Second turn `
	line2PartB := `completed cleanly"}]}}` + "\n"

	mustWriteFile(t, logPath, line1+line2PartA)
	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()

	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	recs, _ := store.ListSessionRecords(ctx, "claude:sess-partial")
	if len(recs) != 1 {
		t.Fatalf("expected only 1 complete line ingested before flush, got %d", len(recs))
	}

	// Complete the truncated trailing line and re-sync.
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(line2PartB)
	_ = f.Close()

	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	recs, _ = store.ListSessionRecords(ctx, "claude:sess-partial")
	if len(recs) != 2 {
		t.Fatalf("expected 2 records after line completion, got %d", len(recs))
	}
	hits, err := store.Search(ctx, index.SearchQuery{Query: "completed cleanly"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected FTS hit for resumed line, got %v err=%v", hits, err)
	}
}

// Test 4: Crash/abort mid-ingest rolls back records, FTS5, usage_events, and source_cursors atomically.
func TestM1_04_AtomicRollbackOnMidIngestCrash(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	logPath := filepath.Join(claudeRoot, "proj-a", "sess-crash.jsonl")
	mustWriteFile(t, logPath, strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T12:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Crash consistency check"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T12:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Should rollback atomically"}],"usage":{"input_tokens":500,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	col.SetAfterRecordsHook(func() error { return errors.New("simulated SIGKILL mid-transaction") })
	ctx := context.Background()

	stats, _ := col.SyncAll(ctx)
	if stats.Errors != 1 {
		t.Fatalf("expected 1 simulated error, got %+v", stats)
	}
	if countTable(t, store, "records") != 0 || countTable(t, store, "source_cursors") != 0 || countTable(t, store, "usage_events") != 0 {
		t.Fatalf("transaction did not roll back cleanly: records=%d cursors=%d usage=%d",
			countTable(t, store, "records"), countTable(t, store, "source_cursors"), countTable(t, store, "usage_events"))
	}
	hits, _ := store.Search(ctx, index.SearchQuery{Query: "rollback atomically"})
	if len(hits) != 0 {
		t.Fatalf("FTS5 leaked uncommitted record after rollback: %+v", hits)
	}

	// Recover without hook: everything commits cleanly on next pass.
	col.SetAfterRecordsHook(nil)
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	if countTable(t, store, "records") != 2 || countTable(t, store, "source_cursors") != 1 || countTable(t, store, "usage_events") != 1 {
		t.Fatalf("recovery pass incomplete: records=%d cursors=%d usage=%d",
			countTable(t, store, "records"), countTable(t, store, "source_cursors"), countTable(t, store, "usage_events"))
	}
}

// Test 5: File rotation, .gz archive compression, and source deletion retain all historical data without duplication.
func TestM1_05_RotationArchiveAndDeletionPreserveHistory(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	logPath := filepath.Join(claudeRoot, "proj-a", "sess-rotate.jsonl")
	origContent := strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T13:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Original historical line"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T13:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Historical answer preserved"}],"usage":{"input_tokens":700,"output_tokens":200,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n") + "\n"
	mustWriteFile(t, logPath, origContent)

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}

	// Simulate rotation: compress original to .jsonl.gz, remove original, create a new file at same path (new inode).
	gzPath := filepath.Join(claudeRoot, "proj-a", "sess-rotate.jsonl.gz")
	gzFile, err := os.Create(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(gzFile)
	_, _ = gw.Write([]byte(origContent))
	_ = gw.Close()
	_ = gzFile.Close()

	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	newContent := `{"type":"user","uuid":"u2","timestamp":"2026-12-20T14:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Post-rotation new turn"}}` + "\n"
	mustWriteFile(t, logPath, newContent)

	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	// Now delete both source files completely: Marro must retain all 3 historical records & 700 tokens.
	_ = os.Remove(logPath)
	_ = os.Remove(gzPath)
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}

	recs, _ := store.ListSessionRecords(ctx, "claude:sess-rotate")
	if len(recs) != 3 {
		t.Fatalf("expected 3 preserved records across rotation/archive/delete (no loss, no dup), got %d", len(recs))
	}
	sess, _ := store.GetSession(ctx, "claude:sess-rotate")
	if sess == nil || sess.InputTokens == nil || *sess.InputTokens != 700 {
		t.Fatalf("expected 700 input tokens preserved after archive & delete, got %+v", sess)
	}
}

type fakeSSHRunner struct {
	offline bool
	rootDir string
}

func (f *fakeSSHRunner) Run(_ context.Context, _ string, remoteCmd string) ([]byte, error) {
	if f.offline {
		return nil, errors.New("ssh: connect to host devbox-1 port 22: Operation timed out")
	}
	// Handle tail -c +N '<path>'
	if strings.HasPrefix(remoteCmd, "tail -c +") {
		idx := strings.Index(remoteCmd, "'")
		end := strings.LastIndex(remoteCmd, "'")
		offsetStr := strings.TrimSpace(strings.TrimPrefix(remoteCmd[:idx], "tail -c +"))
		var off int64
		fmt.Sscanf(offsetStr, "%d", &off)
		p := remoteCmd[idx+1 : end]
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if off > 1 && int(off-1) <= len(data) {
			return data[off-1:], nil
		}
		return data, nil
	}
	// Handle SQLite WAL probe command.
	if strings.Contains(remoteCmd, "stat_one()") {
		return []byte("4096 1734700000 16384 1734700120\n"), nil
	}
	// Handle inventory listing by walking f.rootDir.
	var out strings.Builder
	_ = filepath.Walk(f.rootDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(info.Name(), ".jsonl") || strings.HasSuffix(info.Name(), ".jsonl.gz") {
			fmt.Fprintf(&out, "dev1:ino-%s\t%d\t%d\t%s\n", info.Name(), info.Size(), info.ModTime().Unix(), path)
		}
		return nil
	})
	return []byte(out.String()), nil
}

// Test 6: Same native session ID on local Mac and remote SSH devbox stay strictly isolated.
func TestM1_06_LocalAndRemoteSameNativeIDIsolated(t *testing.T) {
	store, dir := openTestEnv(t)
	localClaude := filepath.Join(dir, "local-claude")
	remoteClaude := filepath.Join(dir, "remote-claude")
	mirrorDir := filepath.Join(dir, "mirror")

	mustWriteFile(t, filepath.Join(localClaude, "p", "shared-id-99.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T08:00:00Z","cwd":"/work/local","message":{"role":"user","content":"Local mac work"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T08:00:03Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Local done"}],"usage":{"input_tokens":111,"output_tokens":22,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n")
	mustWriteFile(t, filepath.Join(remoteClaude, "p", "shared-id-99.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T08:10:00Z","cwd":"/srv/remote","message":{"role":"user","content":"Remote devbox work"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T08:10:03Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Remote done"}],"usage":{"input_tokens":333,"output_tokens":44,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: localClaude}})
	ctx := context.Background()
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}

	runner := &fakeSSHRunner{rootDir: remoteClaude}
	puller := ingest.NewSSHPuller(store, col, mirrorDir, runner)
	if _, err := puller.PullHost(ctx, ingest.RemoteTarget{
		HostID: "devbox-1", Label: "DevBox 1", SSHAlias: "devbox-1",
		Agents: map[string]string{"claude": remoteClaude},
	}); err != nil {
		t.Fatal(err)
	}

	localSess, _ := store.GetSession(ctx, "claude:shared-id-99")
	remoteSess, _ := store.GetSession(ctx, "claude:host=devbox-1:shared-id-99")
	if localSess == nil || remoteSess == nil {
		t.Fatalf("expected both local and remote sessions isolated, got local=%v remote=%v", localSess, remoteSess)
	}
	if *localSess.InputTokens != 111 || *remoteSess.InputTokens != 333 {
		t.Fatalf("token isolation failed: local=%d remote=%d", *localSess.InputTokens, *remoteSess.InputTokens)
	}
}

// Test 7: Remote offline for 2 days then reconnects -> backfills usage_daily and auto-refreshes stale briefing.
func TestM1_07_RemoteOfflineBackfillAndAutoRefreshBriefing(t *testing.T) {
	store, dir := openTestEnv(t)
	remoteClaude := filepath.Join(dir, "remote-claude")
	mirrorDir := filepath.Join(dir, "mirror")
	col := ingest.NewCollector(store, nil)
	runner := &fakeSSHRunner{offline: true, rootDir: remoteClaude}
	puller := ingest.NewSSHPuller(store, col, mirrorDir, runner)
	tl := timeline.NewEngine(store)
	br := briefing.NewGenerator(store, tl)
	ctx := context.Background()

	target := ingest.RemoteTarget{
		HostID: "devbox-1", Label: "DevBox 1", SSHAlias: "devbox-1",
		Agents: map[string]string{"claude": remoteClaude},
	}

	// Day 1-2: Remote offline.
	if _, err := puller.PullHost(ctx, target); err == nil {
		t.Fatal("expected offline error")
	}
	winStart := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC).UnixMilli()
	winEnd := time.Date(2026, 12, 21, 23, 59, 59, 0, time.UTC).UnixMilli()

	// Morning briefing generated while devbox-1 is offline explicitly notes offline host.
	b1, err := br.Generate(ctx, "morning", winStart, winEnd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b1.Markdown, "离线") {
		t.Fatalf("expected offline host coverage warning in briefing, got:\n%s", b1.Markdown)
	}

	// Remote comes back online with 2 days of sessions.
	mustWriteFile(t, filepath.Join(remoteClaude, "p", "remote-2day.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-19T15:00:00Z","cwd":"/srv/api","message":{"role":"user","content":"Day1 remote migration"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-19T15:05:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Migration completed"}],"usage":{"input_tokens":800,"output_tokens":200,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"user","uuid":"u2","timestamp":"2026-12-20T16:00:00Z","cwd":"/srv/api","message":{"role":"user","content":"Day2 remote benchmark"}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-20T16:05:00Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"Benchmark finished"}],"usage":{"input_tokens":900,"output_tokens":300,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n")
	runner.offline = false

	if _, err := puller.PullHost(ctx, target); err != nil {
		t.Fatalf("reconnect pull failed: %v", err)
	}

	// Briefing must be marked stale by atomic ingest, then auto-refreshed with new evidence.
	staleCheck, _ := store.GetBriefing(ctx, b1.ID)
	if staleCheck.GenerationStatus != "stale" {
		t.Fatalf("expected briefing to be marked stale after remote backfill, got %q", staleCheck.GenerationStatus)
	}
	refreshed, err := br.RefreshStale(ctx)
	if err != nil || refreshed != 1 {
		t.Fatalf("expected 1 stale briefing refreshed, got %d err=%v", refreshed, err)
	}
	b2, _ := store.GetBriefing(ctx, b1.ID)
	if b2.SourceRevision == b1.SourceRevision || !strings.Contains(b2.EvidenceJSON, "Day1 remote migration") {
		t.Fatalf("expected refreshed briefing with remote work, got:\n%s", b2.Markdown)
	}
	daily, _ := store.ListDailyUsage(ctx, "2026-12-19")
	if len(daily) < 2 {
		t.Fatalf("expected 2 daily usage rows backfilled across 2 days, got %d: %+v", len(daily), daily)
	}
}

// Test 8: Search accurately matches Chinese keywords, file paths, and error codes.
func TestM1_08_SearchChinesePathsAndErrorCodes(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	mustWriteFile(t, filepath.Join(claudeRoot, "p", "sess-search.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T10:00:00Z","cwd":"/work/app","message":{"role":"user","content":"帮忙排查支付回调超时和内存泄漏问题"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T10:01:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"定位到 core/internal/index/store.go:142 与 parser.test.ts:42 报 ECONNREFUSED 和 ERR_TOKEN_EXPIRED"}]}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{"超时", "内存泄漏", "支付回调", "parser.test.ts:42", "store.go:142", "ECONNREFUSED", "ERR_TOKEN_EXPIRED"} {
		hits, err := store.Search(ctx, index.SearchQuery{Query: q})
		if err != nil || len(hits) == 0 {
			t.Fatalf("search %q failed: hits=%d err=%v", q, len(hits), err)
		}
	}
}

// Test 9: One session spanning 3 days and 3 distinct tasks splits usage by day & activities by task,
// and supports activity-level manual override without dragging the whole session.
func TestM1_09_MultiDayMultiTaskSessionAndActivityOverride(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	mustWriteFile(t, filepath.Join(claudeRoot, "p", "sess-3days.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-18T10:00:00Z","cwd":"/work/repo","message":{"role":"user","content":"Task A: auth fix"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-18T10:05:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Updated auth"}],"usage":{"input_tokens":100,"output_tokens":50,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"user","uuid":"u2","timestamp":"2026-12-19T14:00:00Z","cwd":"/work/repo","message":{"role":"user","content":"Task B: billing refactor"}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-19T14:05:00Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"Updated billing"}],"usage":{"input_tokens":200,"output_tokens":60,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"user","uuid":"u3","timestamp":"2026-12-20T16:00:00Z","cwd":"/work/repo","message":{"role":"user","content":"Task C: metrics endpoint"}}`,
		`{"type":"assistant","uuid":"a3","timestamp":"2026-12-20T16:05:00Z","message":{"id":"m3","role":"assistant","content":[{"type":"text","text":"Added metrics"}],"usage":{"input_tokens":300,"output_tokens":70,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}

	daily, err := store.ListDailyUsage(ctx, "2026-12-18")
	if err != nil || len(daily) != 3 {
		t.Fatalf("expected 3 separate daily usage rows across 3 days, got %d: %+v", len(daily), daily)
	}

	tl := timeline.NewEngine(store)
	tasks, err := tl.RebuildTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 {
		t.Fatalf("expected 3 independent tasks for 3 time-separated activities in one session, got %d", len(tasks))
	}

	// Manually merge activity 1 into activity 0's task while leaving activity 2 independent.
	if err := store.SetTaskOverride(ctx, "claude:sess-3days:act:1", "task:claude:sess-3days:act:0"); err != nil {
		t.Fatal(err)
	}
	tasksAfter, err := tl.RebuildTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasksAfter) != 2 {
		t.Fatalf("expected 2 tasks after activity-level manual override, got %d", len(tasksAfter))
	}
}

// Test 10: Initial test failure followed by a passing retry updates task outcome to 'done' (not 'blocked').
func TestM1_10_TestFailureThenRetryPassUpdatesOutcome(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	mustWriteFile(t, filepath.Join(claudeRoot, "p", "sess-retry.jsonl"), strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-20T15:00:00Z","cwd":"/work/repo","message":{"role":"user","content":"Run parser tests and fix failures"}}`,
		`{"type":"user","uuid":"tr1","timestamp":"2026-12-20T15:01:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"--- FAIL: TestParser (0.01s)\nexit status 1"}]}}`,
		`{"type":"user","uuid":"tr2","timestamp":"2026-12-20T15:03:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","content":"--- PASS: TestParser (0.01s)\nok  \tmarro/core/internal/index\t0.02s"}]}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-20T15:03:10Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Fixed parser bug and verified all tests pass."}]}}`,
	}, "\n")+"\n")

	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx := context.Background()
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	tl := timeline.NewEngine(store)
	tasks, err := tl.RebuildTasks(ctx)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d err=%v", len(tasks), err)
	}
	if tasks[0].Status != "done" {
		t.Fatalf("expected final task status 'done' after passing retry, got %q (evidence=%s)", tasks[0].Status, tasks[0].EvidenceJSON)
	}
	var ev timeline.Evidence
	_ = json.Unmarshal([]byte(tasks[0].EvidenceJSON), &ev)
	if ev.FinalTest != "passed" || len(ev.Tests) != 2 {
		t.Fatalf("expected 2 test events ending with FinalTest='passed', got %+v", ev)
	}
}

// Bonus: Verify remote SQLite WAL probe and Unix Domain Socket IPC round-trip.
func TestM1_11_RemoteSQLiteWALProbeAndUnixSocketIPC(t *testing.T) {
	store, dir := openTestEnv(t)
	col := ingest.NewCollector(store, nil)
	puller := ingest.NewSSHPuller(store, col, filepath.Join(dir, "mirror"), &fakeSSHRunner{})
	probe, err := puller.ProbeRemoteSQLite(context.Background(), "devbox-1", "~/.local/share/opencode/opencode.db")
	if err != nil {
		t.Fatal(err)
	}
	if probe.WalSize != 16384 || probe.WalMtimeNs <= probe.MainMtimeNs {
		t.Fatalf("expected WAL changes detected independently of main DB: %+v", probe)
	}

	tl := timeline.NewEngine(store)
	br := briefing.NewGenerator(store, tl)
	snap := snapshot.NewBuilder(store, filepath.Join(dir, "menubar-snapshot.json"))
	srv := ipc.NewServer(store, tl, br, snap, nil)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /v1/snapshot, got %d: %s", rec.Code, rec.Body.String())
	}
	var gotSnap snapshot.MenuBarSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &gotSnap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if len(gotSnap.Hosts) == 0 || gotSnap.Hosts[0].HostID != "local" {
		t.Fatalf("expected local host in snapshot, got %+v", gotSnap.Hosts)
	}
}

// Measure fsnotify (kqueue) FD overhead on 200 directories and verify live append visibility < 3s.
func TestM1_12_FsnotifyWatcherFDAndLiveVisibility(t *testing.T) {
	store, dir := openTestEnv(t)
	claudeRoot := filepath.Join(dir, "claude")
	for i := 0; i < 200; i++ {
		if err := os.MkdirAll(filepath.Join(claudeRoot, fmt.Sprintf("proj-%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	fdBefore, _ := os.ReadDir("/dev/fd")
	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	watched, err := col.Watch(ctx, 10*time.Minute)
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	fdAfter, _ := os.ReadDir("/dev/fd")
	t.Logf("fsnotify watchedDirs=%d openFDDelta=%d (before=%d after=%d)", watched, len(fdAfter)-len(fdBefore), len(fdBefore), len(fdAfter))

	// Write a brand new session file and confirm visibility within < 3 seconds.
	livePath := filepath.Join(claudeRoot, "proj-042", "sess-live.jsonl")
	start := time.Now()
	mustWriteFile(t, livePath, `{"type":"user","uuid":"u1","timestamp":"2026-12-20T18:00:00Z","cwd":"/work/live","message":{"role":"user","content":"Live fsnotify detection check"}}`+"\n")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hits, _ := store.Search(ctx, index.SearchQuery{Query: "Live fsnotify detection"})
		if len(hits) == 1 {
			t.Logf("live record visible in %v", time.Since(start))
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("new record was not visible within 3s via fsnotify watcher")
}
