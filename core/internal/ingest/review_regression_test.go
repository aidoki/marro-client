package ingest

import (
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"marro/core/internal/briefing"
	"marro/core/internal/index"
	"marro/core/internal/snapshot"
	"marro/core/internal/timeline"
)

type shRunner struct{}

func (shRunner) Run(ctx context.Context, _ string, cmd string) ([]byte, error) {
	return exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
}

type badWireRunner struct{}

func (badWireRunner) Run(_ context.Context, _, _ string) ([]byte, error) {
	return []byte("dev:ino\\t123\\t1700000000\\t/tmp/sample.jsonl\n"), nil
}

// Repro #2: Real /bin/sh stat wire protocol returns exact file list; malformed wire returns error.
func TestSSHWireRealShellAndParseFailure(t *testing.T) {
	dir := t.TempDir()
	sample := filepath.Join(dir, "sample.jsonl")
	if err := os.WriteFile(sample, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewSSHPuller(nil, nil, dir, shRunner{})
	files, err := p.listRemoteFiles(context.Background(), "local", "claude", dir)
	if err != nil {
		t.Fatalf("real shell listRemoteFiles failed: %v", err)
	}
	if len(files) != 1 || files[0].Path != sample || files[0].Size != 3 {
		t.Fatalf("unexpected remote files: %+v", files)
	}

	// Empty directory returns empty slice with nil error.
	emptyDir := t.TempDir()
	emptyFiles, err := p.listRemoteFiles(context.Background(), "local", "claude", emptyDir)
	if err != nil || len(emptyFiles) != 0 {
		t.Fatalf("expected empty list nil err, got %+v err=%v", emptyFiles, err)
	}

	// Malformed literal \t line must return an explicit parse error (never silently 0 files + ok).
	badP := NewSSHPuller(nil, nil, dir, badWireRunner{})
	if _, err := badP.listRemoteFiles(context.Background(), "local", "claude", dir); err == nil {
		t.Fatal("expected parse error for malformed stat output, got nil")
	}
}

// Repro #3a: Same-inode, same-length in-place rewrite (alpha -> bravo) updates stored record & FTS5.
func TestSameLengthInPlaceRewriteUpdatesRecord(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := filepath.Join(dir, "sess-rewrite.jsonl")
	c := NewCollector(store, nil)
	ctx := context.Background()

	for _, v := range []string{"alpha", "bravo"} {
		line := `{"type":"user","uuid":"u1","timestamp":"2026-12-20T13:00:00Z","message":{"role":"user","content":"` + v + `"}}` + "\n"
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
		if _, _, _, err := c.IngestFile(ctx, "local", "claude", p, ""); err != nil {
			t.Fatal(err)
		}
	}

	recs, err := store.ListSessionRecords(ctx, "claude:sess-rewrite")
	if err != nil || len(recs) == 0 || !strings.Contains(recs[len(recs)-1].Content, "bravo") {
		t.Fatalf("expected bravo after same-length rewrite, got %+v err=%v", recs, err)
	}
	hitsBravo, _ := store.Search(ctx, index.SearchQuery{Query: "bravo"})
	hitsAlpha, _ := store.Search(ctx, index.SearchQuery{Query: "alpha"})
	if len(hitsBravo) != 1 || len(hitsAlpha) != 0 {
		t.Fatalf("expected FTS5 updated to bravo only, bravo=%d alpha=%d", len(hitsBravo), len(hitsAlpha))
	}
}

// Repro #3b: Multi-root same-agent SyncAll does NOT mark the other root's cursors missing.
func TestMultiRootSameAgentDoesNotClobberMissing(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rootA := filepath.Join(dir, "agy-cli", "brain", "conv-a", ".system_generated", "logs")
	rootB := filepath.Join(dir, "agy-app", "brain", "conv-b", ".system_generated", "logs")
	_ = os.MkdirAll(rootA, 0o755)
	_ = os.MkdirAll(rootB, 0o755)

	sample := `{"type":"USER_INPUT","step_index":0,"created_at":"2026-12-20T10:00:00Z","user_response":{"items":[{"text":"hello"}]}}` + "\n"
	_ = os.WriteFile(filepath.Join(rootA, "transcript.jsonl"), []byte(sample), 0o600)
	_ = os.WriteFile(filepath.Join(rootB, "transcript.jsonl"), []byte(sample), 0o600)

	c := NewCollector(store, []SourceRoot{
		{HostID: "local", Agent: "agy", Root: filepath.Join(dir, "agy-cli")},
		{HostID: "local", Agent: "agy", Root: filepath.Join(dir, "agy-app")},
	})
	ctx := context.Background()
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	active, err := store.ListActiveCursors(ctx, "local", "agy")
	if err != nil || len(active) != 2 {
		t.Fatalf("expected 2 active cursors across dual roots, got %d: %+v", len(active), active)
	}
}

// Repro #4a: Revising the same Claude message.id from 10/2 to 10/5 updates in place (10/5, NOT 20/7).
func TestClaudeRevisedUsageUpdatesInPlace(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := filepath.Join(dir, "sess-usage.jsonl")
	c := NewCollector(store, nil)
	ctx := context.Background()
	log := ""
	for _, n := range []string{"2", "5"} {
		log += `{"type":"assistant","timestamp":"2026-10-01T16:00:0` + n + `Z","message":{"role":"assistant","id":"a","content":"hello","usage":{"input_tokens":10,"output_tokens":` + n + `,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
		if err := os.WriteFile(p, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := c.IngestFile(ctx, "local", "claude", p, ""); err != nil {
			t.Fatal(err)
		}
	}
	var inSum, outSum int64
	if err := store.DB().QueryRow("SELECT SUM(input_tokens), SUM(output_tokens) FROM usage_events").Scan(&inSum, &outSum); err != nil {
		t.Fatal(err)
	}
	if inSum != 10 || outSum != 5 {
		t.Fatalf("expected revised totals 10/5, got %d/%d", inSum, outSum)
	}
}

// Repro #4b: Snapshot total_tokens respects input_includes_cache (Codex does not double-count cache_read).
func TestSnapshotRespectsInputIncludesCache(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	today := time.Now().Format(time.DateOnly)
	nowMs := time.Now().UnixMilli()
	tTrue, tFalse := true, false
	in1, out1, cr1 := int64(1000), int64(200), int64(400)
	in2, out2, cr2, cw2 := int64(1000), int64(200), int64(400), int64(100)

	if err := store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{
			{SessionID: "codex:c1", HostID: "local", Agent: "codex", NativeID: "c1", Title: "c1", StartedAt: nowMs, UpdatedAt: nowMs},
			{SessionID: "claude:k1", HostID: "local", Agent: "claude", NativeID: "k1", Title: "k1", StartedAt: nowMs, UpdatedAt: nowMs},
		},
		UsageEvents: []index.UsageEventRow{
			// Codex: input_tokens (1000) ALREADY includes cache_read (400) -> total must be 1000 + 200 = 1200.
			{UsageEventID: "codex:c1:id:r1", SessionID: "codex:c1", HostID: "local", Agent: "codex", Model: "gpt-5.4", TS: nowMs, DateLocal: today, InputTokens: &in1, OutputTokens: &out1, CacheReadTokens: &cr1, InputIncludesCache: &tTrue},
			// Claude: input_tokens (1000) excludes cache (400+100) -> total must be 1000 + 200 + 400 + 100 = 1700.
			{UsageEventID: "claude:k1:id:m1", SessionID: "claude:k1", HostID: "local", Agent: "claude", Model: "claude-opus-4-6", TS: nowMs, DateLocal: today, InputTokens: &in2, OutputTokens: &out2, CacheReadTokens: &cr2, CacheWriteTokens: &cw2, InputIncludesCache: &tFalse},
		},
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := snapshot.NewBuilder(store, "").Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	codexTot := snap.ByAgentToday["codex"].Tokens
	claudeTot := snap.ByAgentToday["claude"].Tokens
	if codexTot == nil || *codexTot != 1200 {
		t.Fatalf("expected codex total 1200 (no cache double-count), got %v", codexTot)
	}
	if claudeTot == nil || *claudeTot != 1700 {
		t.Fatalf("expected claude total 1700, got %v", claudeTot)
	}
	if snap.TodayTokens == nil || *snap.TodayTokens != 2900 {
		t.Fatalf("expected combined today total 2900, got %v", snap.TodayTokens)
	}
}

// Recheck #1: Codex incremental batches with session_meta, blank lines, multi-block message,
// inode rotation replay, and .gz archive replay keep stable record_id & evidence_id with zero dupes.
func TestCodexIncrementalAbsoluteLineIDsAndReplay(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c := NewCollector(store, nil)
	ctx := context.Background()
	p := filepath.Join(dir, "rollout-2026-10-01T10-00-00-12345678-1234-1234-1234-123456789abc.jsonl")

	// Batch 1: session_meta + blank line + user message 1 (line 3)
	log := `{"type":"session_meta","timestamp":"2026-10-01T05:00:00Z","payload":{"id":"12345678-1234-1234-1234-123456789abc","cwd":"/work/repo","model":"gpt-5.4"}}` + "\n" +
		"\n" +
		`{"type":"response_item","timestamp":"2026-10-01T05:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"alpha"}]}}` + "\n"
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "codex", p, ""); err != nil {
		t.Fatal(err)
	}

	// Batch 2: multi-block assistant message (2 text blocks sharing 1 evidence_id at line 4)
	log += `{"type":"response_item","timestamp":"2026-10-01T05:00:02Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"bravo-1"},{"type":"output_text","text":"bravo-2"}]}}` + "\n"
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "codex", p, ""); err != nil {
		t.Fatal(err)
	}

	// Batch 3: blank line + user message 3 (line 6)
	log += "\n" + `{"type":"response_item","timestamp":"2026-10-01T05:00:03Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"charlie"}]}}` + "\n"
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "codex", p, ""); err != nil {
		t.Fatal(err)
	}

	assertCounts := func(stage string) {
		t.Helper()
		var n, ev int
		if err := store.DB().QueryRow("SELECT COUNT(*), COUNT(DISTINCT evidence_id) FROM records").Scan(&n, &ev); err != nil {
			t.Fatal(err)
		}
		// 1 (alpha) + 2 (bravo-1, bravo-2 sharing 1 evidence_id) + 1 (charlie) = 4 records, 3 distinct evidence_ids.
		if n != 4 || ev != 3 {
			t.Fatalf("%s: expected 4 records and 3 distinct evidence_ids, got records=%d evidence=%d", stage, n, ev)
		}
	}
	assertCounts("after-3-incremental-batches")

	// Rotate inode and replay full file.
	_ = os.Rename(p, p+".old")
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "codex", p, ""); err != nil {
		t.Fatal(err)
	}
	assertCounts("after-inode-replay")

	// Compressed .jsonl.gz replay produces zero duplicates.
	gzPath := p + ".gz"
	gzFile, err := os.Create(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(gzFile)
	_, _ = gw.Write([]byte(log))
	_ = gw.Close()
	_ = gzFile.Close()
	if _, _, _, err := c.IngestFile(ctx, "local", "codex", gzPath, ""); err != nil {
		t.Fatal(err)
	}
	assertCounts("after-gz-replay")
}

// Recheck #2: Remote same-length rewrite (alpha -> bravo) AND growing prefix rewrite update cleanly via real shell.
func TestRemoteSameLengthAndPrefixRewrite(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c := NewCollector(store, nil)
	ctx := context.Background()
	remoteRoot := t.TempDir()
	path := filepath.Join(remoteRoot, "review.jsonl")
	p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": remoteRoot}}

	cases := []string{"alpha", "bravo", "charlie-longer"}
	for i, v := range cases {
		if err := os.WriteFile(path, []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-20T13:00:00Z","message":{"role":"user","content":"`+v+`"}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(time.Duration(i+1) * time.Minute)
		_ = os.Chtimes(path, stamp, stamp)
		if _, err := p.PullHost(ctx, target); err != nil {
			t.Fatalf("stage %s PullHost failed: %v", v, err)
		}
		var got string
		if err := store.DB().QueryRow("SELECT content FROM records").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != v {
			t.Fatalf("stage %s expected %q got %q", v, v, got)
		}
	}
}

// Recheck #5b: Corrupt remote archive fails PullHost and marks host 'error' (never silently 'ok').
func TestRemoteParseErrorMarksHostErrorNotOK(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c := NewCollector(store, nil)
	ctx := context.Background()
	remoteRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(remoteRoot, "corrupt.jsonl.gz"), []byte("not-a-valid-gzip-stream"), 0o600)

	p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote-bad", Label: "Remote Bad", SSHAlias: "bad", Agents: map[string]string{"claude": remoteRoot}}
	if _, err := p.PullHost(ctx, target); err == nil {
		t.Fatal("expected error for corrupt remote gzip archive, got nil")
	}
	hosts, _ := store.ListHosts(ctx)
	for _, h := range hosts {
		if h.HostID == "remote-bad" {
			if h.Status != "error" {
				t.Fatalf("expected host status 'error', got %q", h.Status)
			}
			return
		}
	}
	t.Fatal("remote-bad host missing from hosts table")
}

// Recheck #3: Cross-day revision updates BOTH old and new usage_daily slices and marks Day 1 briefing stale.
func TestCrossDayUsageRevisionRecomputesBothDaysAndBriefings(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c := NewCollector(store, nil)
	tl := timeline.NewEngine(store)
	br := briefing.NewGenerator(store, tl)
	ctx := context.Background()
	p := filepath.Join(dir, "sess-day.jsonl")

	day1Start := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	day1End := time.Date(2026, 10, 1, 23, 59, 59, 0, time.UTC).UnixMilli()

	log := fmt.Sprintf(`{"type":"assistant","timestamp":"2026-10-01T05:00:00Z","message":{"role":"assistant","id":"a","content":"hello","usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n")
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "claude", p, ""); err != nil {
		t.Fatal(err)
	}
	bDay1, err := br.Generate(ctx, "daily", day1Start, day1End)
	if err != nil {
		t.Fatal(err)
	}

	// Revise same message id "a" onto Day 2 with 10/5.
	log += fmt.Sprintf(`{"type":"assistant","timestamp":"2026-10-02T05:00:00Z","message":{"role":"assistant","id":"a","content":"hello","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n")
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "claude", p, ""); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"usage_events", "usage_daily"} {
		var i, o int
		if err := store.DB().QueryRow("SELECT SUM(input_tokens), SUM(output_tokens) FROM "+table).Scan(&i, &o); err != nil {
			t.Fatal(err)
		}
		if i != 10 || o != 5 {
			t.Fatalf("%s expected 10/5 across both days, got %d/%d", table, i, o)
		}
	}
	staleDay1, _ := store.GetBriefing(ctx, bDay1.ID)
	if staleDay1.GenerationStatus != "stale" {
		t.Fatalf("expected Day 1 briefing to be marked stale on cross-day revision, got %q", staleDay1.GenerationStatus)
	}
}

// Recheck #6b: Newly created subdirectory after Watch() starts immediately ingests files written inside it.
func TestWatchNewSubdirCreatedAfterStartupIngestsImmediately(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := filepath.Join(dir, "claude")
	_ = os.MkdirAll(root, 0o755)
	c := NewCollector(store, []SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := c.Watch(ctx, 10*time.Minute); err != nil {
		t.Fatal(err)
	}

	// Create a new project subdir AFTER Watch started and write a file immediately.
	newSub := filepath.Join(root, "brand-new-project")
	_ = os.MkdirAll(newSub, 0o755)
	_ = os.WriteFile(filepath.Join(newSub, "sess-new.jsonl"), []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-22T10:00:00Z","message":{"role":"user","content":"Immediate post-mkdir write"}}`+"\n"), 0o600)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hits, _ := store.Search(ctx, index.SearchQuery{Query: "post-mkdir write"})
		if len(hits) == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("file written into newly created subdir after Watch startup was not ingested")
}

// Standards check: Pre-v1.1 DB missing usage_daily.total_tokens migrates and backfills existing Claude/Codex rows.
func TestOldSchemaTotalTokensMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
CREATE TABLE usage_daily (
  date TEXT, host_id TEXT, agent TEXT, model TEXT,
  input_tokens INTEGER, output_tokens INTEGER, cache_read_tokens INTEGER, cache_write_tokens INTEGER,
  reasoning_tokens INTEGER, recorded_cost_usd REAL, estimated_cost_usd REAL, session_count INTEGER, updated_at INTEGER,
  PRIMARY KEY (date, host_id, agent, model)
);
INSERT INTO usage_daily VALUES ('2026-12-20','local','codex','gpt-5.4',1000,200,400,0,0,0.01,0.01,1,1);
INSERT INTO usage_daily VALUES ('2026-12-20','local','claude','claude-opus-4-6',1000,200,400,100,0,0.02,0.02,1,1);
`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	store, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("migration on legacy usage_daily failed: %v", err)
	}
	defer store.Close()
	rows, err := store.ListDailyUsage(context.Background(), "2026-01-01")
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListDailyUsage failed after migration: len=%d err=%v", len(rows), err)
	}
	for _, r := range rows {
		if r.TotalTokens == nil {
			t.Fatalf("expected backfilled total_tokens for %s, got nil", r.Agent)
		}
		if r.Agent == "codex" && *r.TotalTokens != 1200 {
			t.Fatalf("codex backfilled total_tokens=%d want 1200", *r.TotalTokens)
		}
		if r.Agent == "claude" && *r.TotalTokens != 1700 {
			t.Fatalf("claude backfilled total_tokens=%d want 1700", *r.TotalTokens)
		}
	}
}

// Round-3 P0: Antigravity incremental appends + multi-block PLANNER_RESPONSE + inode rotation replay.
func TestAgyIncrementalAppendsMultiBlockAndRotationReplay(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c := NewCollector(store, nil)
	ctx := context.Background()
	p := filepath.Join(dir, "transcript.jsonl")

	log := ""
	// 3 incremental USER_INPUT appends.
	for i, v := range []string{"alpha", "bravo", "charlie"} {
		log += fmt.Sprintf(`{"type":"USER_INPUT","source":"USER_EXPLICIT","step_index":%d,"created_at":"2026-12-21T09:00:0%dZ","content":"%s"}`+"\n", i, i, v)
		if err := os.WriteFile(p, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		updated, n, _, err := c.IngestFile(ctx, "local", "agy", p, "")
		if err != nil || !updated || n != 1 {
			t.Fatalf("append %s failed: updated=%v n=%d err=%v", v, updated, n, err)
		}
	}
	// 4th append: PLANNER_RESPONSE with thinking + assistant text + 2 tool calls sharing 1 line evidence_id.
	log += `{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":3,"created_at":"2026-12-21T09:00:05Z","model":"gemini-4-neon-high","thinking":"Checking files","content":"Running tools","tool_calls":[{"name":"read_file","args":{"Path":"a.go"}},{"name":"edit_file","args":{"Path":"b.go"}}]}` + "\n"
	if err := os.WriteFile(p, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := c.IngestFile(ctx, "local", "agy", p, ""); err != nil {
		t.Fatal(err)
	}

	assertCounts := func(stage string) {
		t.Helper()
		var n, ev int
		if err := store.DB().QueryRow("SELECT COUNT(*), COUNT(DISTINCT evidence_id) FROM records").Scan(&n, &ev); err != nil {
			t.Fatal(err)
		}
		// 3 USER_INPUT (3 records, 3 evidence_ids) + 4 PLANNER_RESPONSE blocks (1 shared evidence_id) = 7 records, 4 distinct evidence_ids.
		if n != 7 || ev != 4 {
			t.Fatalf("%s: expected 7 records and 4 distinct evidence_ids, got records=%d ev=%d", stage, n, ev)
		}
	}
	assertCounts("after-incremental-appends")

	// Rotate inode and replay full file -> must remain identical (7 records, 4 evidence_ids).
	_ = os.Rename(p, p+".old")
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "agy", p, ""); err != nil {
		t.Fatal(err)
	}
	assertCounts("after-inode-replay")
}

// Round-3 P1: Watch mounts a configured source root created AFTER Watch() starts.
func TestWatchMissingSourceRootCreatedAfterStartup(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := filepath.Join(dir, "claude-not-yet-created")
	c := NewCollector(store, []SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := c.Watch(ctx, 150*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "one.jsonl"), []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"first after root mkdir"}}`+"\n"), 0o600)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = store.DB().QueryRow("SELECT COUNT(*) FROM records").Scan(&n)
		if n == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("missing source root created after startup was never ingested")
}

// Round-3 P1: SSH same-second, same-length rewrite (200ms -> 400ms within same second) updates alpha -> bravo.
func TestSSHSameSecondSameLengthRewrite(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	p := filepath.Join(root, "one.jsonl")
	pull := NewSSHPuller(store, NewCollector(store, nil), t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": root}}
	ctx := context.Background()

	for i, v := range []string{"alpha", "bravo"} {
		_ = os.WriteFile(p, []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"`+v+`"}}`+"\n"), 0o600)
		stamp := time.Unix(1797900000, int64(i+1)*200_000_000)
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := pull.PullHost(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	var body string
	if err := store.DB().QueryRow("SELECT content FROM records").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "bravo" {
		t.Fatalf("same-second rewrite expected bravo, got %q", body)
	}
}

// Round-4 P1: Agy multi-tool PLANNER_RESPONSE keeps shared line-level EvidenceID while binding
// file_path and change_kind strictly per tool_call (never leaking to sibling calls, thinking, or prose).
func TestAgySameStepPerCallFileTouchAndSharedEvidence(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := filepath.Join(dir, "transcript.jsonl")
	c := NewCollector(store, nil)
	ctx := context.Background()
	log := `{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":3,"created_at":"2026-12-21T09:00:05Z","thinking":"Checking files","content":"Running tools","tool_calls":[{"name":"edit_file","args":{"Path":"a.go"}},{"name":"write_file","args":{"Path":"b.go"}}]}` + "\n"
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "agy", p, ""); err != nil {
		t.Fatal(err)
	}

	rows, err := store.DB().Query(`SELECT kind, COALESCE(tool_name,''), COALESCE(file_path,''), COALESCE(change_kind,''), COALESCE(evidence_id,'') FROM records ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	evSet := map[string]bool{}
	count := 0
	for rows.Next() {
		var kind, tool, fp, ck, ev string
		if err := rows.Scan(&kind, &tool, &fp, &ck, &ev); err != nil {
			t.Fatal(err)
		}
		count++
		evSet[ev] = true
		switch tool {
		case "edit_file":
			if fp != "a.go" || ck != "modify" {
				t.Fatalf("edit_file got path=%q kind=%q, want a.go/modify", fp, ck)
			}
		case "write_file":
			if fp != "b.go" || ck != "create" {
				t.Fatalf("write_file got path=%q kind=%q, want b.go/create", fp, ck)
			}
		default:
			if fp != "" || ck != "" {
				t.Fatalf("%s/%s leaked file touch path=%q kind=%q", kind, tool, fp, ck)
			}
		}
	}
	if count != 4 || len(evSet) != 1 {
		t.Fatalf("expected 4 records sharing 1 line evidence_id, got count=%d evs=%v", count, evSet)
	}
}

// Round-4 P1: Root directory existing at startup, then renamed away and recreated at same path, remounts cleanly.
func TestWatchRootRenamedAndRecreatedRemounts(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := filepath.Join(dir, "claude")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	c := NewCollector(store, []SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := c.Watch(ctx, 150*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "one.jsonl"), []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"recreated root file"}}`+"\n"), 0o600)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = store.DB().QueryRow("SELECT COUNT(*) FROM records").Scan(&n)
		if n == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("recreated root directory was never remounted")
}

// Round-4 P1: SSH coarse whole-second mtime rewrite inside active window updates alpha -> bravo cleanly.
func TestSSHCoarseWholeSecondSameLengthRewrite(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	root := t.TempDir()
	p := filepath.Join(root, "one.jsonl")
	pull := NewSSHPuller(store, NewCollector(store, nil), t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": root}}
	ctx := context.Background()
	stamp := time.Now().Truncate(time.Second)

	for _, v := range []string{"alpha", "bravo"} {
		_ = os.WriteFile(p, []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"`+v+`"}}`+"\n"), 0o600)
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := pull.PullHost(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	var body string
	if err := store.DB().QueryRow("SELECT content FROM records").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "bravo" {
		t.Fatalf("coarse same-second rewrite expected bravo, got %q", body)
	}
	// Third pull with byte-identical content must NOT trigger redundant DB writes.
	stats3, err := pull.PullHost(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if stats3.FilesUpdated != 0 {
		t.Fatalf("expected 0 updates on unchanged third pull, got %+v", stats3)
	}
}

// Round-4 P2: Agy tool_result in a subsequent incremental batch preserves tool_name from prior PLANNER_RESPONSE,
// matches full replay, and does not fabricate tool_name when no prior call exists.
func TestAgyCrossBatchToolResultMatchesFullReplay(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := filepath.Join(dir, "transcript.jsonl")
	c := NewCollector(store, nil)
	ctx := context.Background()

	line1 := `{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":3,"created_at":"2026-12-21T09:00:05Z","tool_calls":[{"name":"edit_file","args":{"Path":"a.go"}}]}` + "\n"
	line2 := `{"type":"GENERIC","source":"MODEL","step_index":4,"created_at":"2026-12-21T09:00:06Z","content":"success"}` + "\n"
	line3 := `{"type":"GENERIC","source":"MODEL","step_index":5,"created_at":"2026-12-21T09:00:07Z","content":"orphan generic"}` + "\n"

	log := ""
	for _, chunk := range []string{line1, line2, line3} {
		log += chunk
		_ = os.WriteFile(p, []byte(log), 0o600)
		if _, _, _, err := c.IngestFile(ctx, "local", "agy", p, ""); err != nil {
			t.Fatal(err)
		}
	}

	checkResults := func(stage string) {
		t.Helper()
		rows, err := store.DB().Query(`SELECT content, COALESCE(tool_name,'') FROM records WHERE kind='tool_result' ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got [][2]string
		for rows.Next() {
			var content, tn string
			_ = rows.Scan(&content, &tn)
			got = append(got, [2]string{content, tn})
		}
		if len(got) != 2 || got[0] != [2]string{"success", "edit_file"} || got[1] != [2]string{"orphan generic", ""} {
			t.Fatalf("%s unexpected tool_result linkage: %+v", stage, got)
		}
	}
	checkResults("after-incremental")

	// Rotate inode and replay full file -> must match incremental result identically.
	_ = os.Rename(p, p+".old")
	_ = os.WriteFile(p, []byte(log), 0o600)
	if _, _, _, err := c.IngestFile(ctx, "local", "agy", p, ""); err != nil {
		t.Fatal(err)
	}
	checkResults("after-full-replay")
}

// Round-5 P1: Coarse whole-second SSH rewrites caught across delayed next poll (2.3s) AND identical 900B tail front edits,
// plus clean retry recovery when IngestFile fails after mirror write.
func TestSSHCoarseDeferredNextPollAndSameTailFrontEdit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		pad   int
	}{
		{"next_poll_after_window", 2300 * time.Millisecond, 0},
		{"same_900B_tail_front_edit", 0, 900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := index.Open(filepath.Join(dir, "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			root := t.TempDir()
			p := filepath.Join(root, "one.jsonl")
			col := NewCollector(store, nil)
			pull := NewSSHPuller(store, col, t.TempDir(), shRunner{})
			target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": root}}
			ctx := context.Background()
			stamp := time.Now().Truncate(time.Second)

			for i, v := range []string{"alpha", "bravo"} {
				_ = os.WriteFile(p, []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"`+v+strings.Repeat("x", tc.pad)+`"}}`+"\n"), 0o600)
				if err := os.Chtimes(p, stamp, stamp); err != nil {
					t.Fatal(err)
				}
				if i > 0 {
					time.Sleep(tc.delay)
				}
				if _, err := pull.PullHost(ctx, target); err != nil {
					t.Fatal(err)
				}
			}
			var body string
			if err := store.DB().QueryRow("SELECT substr(content,1,5) FROM records").Scan(&body); err != nil {
				t.Fatal(err)
			}
			if body != "bravo" {
				t.Fatalf("%s expected bravo, got %q", tc.name, body)
			}
		})
	}
}

// Round-5 P2: Claude same-message duplicate edits to a.go (distinct ids) + call_id edit to b.go preserve all 3 paths.
func TestClaudeMultipleCallsSameFileAndCallIDAlias(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p := filepath.Join(dir, "one.jsonl")
	_ = os.WriteFile(p, []byte(`{"type":"assistant","uuid":"u1","message":{"role":"assistant","content":[{"type":"tool_use","id":"edit1","name":"Edit","input":{"file_path":"a.go"}},{"type":"tool_use","id":"edit2","name":"Edit","input":{"file_path":"a.go"}},{"type":"tool_use","call_id":"edit3","name":"Edit","input":{"file_path":"b.go"}}]}}`+"\n"), 0o600)

	c := NewCollector(store, nil)
	if _, _, _, err := c.IngestFile(context.Background(), "local", "claude", p, ""); err != nil {
		t.Fatal(err)
	}
	rows, err := store.DB().Query(`SELECT COALESCE(file_path,'-') FROM records WHERE kind='tool_call' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var fp string
		_ = rows.Scan(&fp)
		paths = append(paths, fp)
	}
	if strings.Join(paths, ",") != "a.go,a.go,b.go" {
		t.Fatalf("expected a.go,a.go,b.go got %v", paths)
	}
}

type countingShRunner struct{ tailReads int }

func (r *countingShRunner) Run(ctx context.Context, _ string, cmd string) ([]byte, error) {
	if strings.HasPrefix(cmd, "tail ") {
		r.tailReads++
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
}

// Round-6 P1: Pending coarse RecheckOnce takes precedence even when remote file also grew (front rewrite + append),
// and once settled beyond the active window, the next poll performs 0 tail reads.
func TestSSHCoarseRewriteThenAppendAndPersistRetry(t *testing.T) {
	ctx := context.Background()

	t.Run("rewrite_then_append_past_window", func(t *testing.T) {
		root := t.TempDir()
		mirror := t.TempDir()
		store, err := index.Open(filepath.Join(t.TempDir(), "db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		runner := &countingShRunner{}
		pull := NewSSHPuller(store, NewCollector(store, nil), mirror, runner)
		target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": root}}
		p := filepath.Join(root, "one.jsonl")
		stamp := time.Now().Truncate(time.Second)

		for _, v := range []string{"alpha", "bravo"} {
			log := `{"type":"user","uuid":"u1","message":{"role":"user","content":"` + v + strings.Repeat("x", 900) + `"}}` + "\n"
			if v == "bravo" {
				log += `{"type":"user","uuid":"u2","message":{"role":"user","content":"delta"}}` + "\n"
			}
			_ = os.WriteFile(p, []byte(log), 0o600)
			_ = os.Chtimes(p, stamp, stamp)
			if v == "bravo" {
				time.Sleep(5500 * time.Millisecond)
			}
			if _, err := pull.PullHost(ctx, target); err != nil {
				t.Fatal(err)
			}
		}
		// Next poll after RecheckOnce cleared must do 0 tail reads.
		readsBefore := runner.tailReads
		if _, err := pull.PullHost(ctx, target); err != nil {
			t.Fatal(err)
		}
		if runner.tailReads != readsBefore {
			t.Fatalf("expected 0 tail reads after RecheckOnce cleared, got +%d", runner.tailReads-readsBefore)
		}
		var body string
		if err := store.DB().QueryRow(`SELECT group_concat(substr(content,1,5),',') FROM (SELECT content FROM records ORDER BY seq)`).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if body != "bravo,delta" {
			t.Fatalf("want bravo,delta got %q", body)
		}
	})

	t.Run("persist_across_restart_and_rollback_retry", func(t *testing.T) {
		root := t.TempDir()
		mirror := t.TempDir()
		dbPath := filepath.Join(t.TempDir(), "db")
		p := filepath.Join(root, "one.jsonl")
		target := RemoteTarget{HostID: "remote", Label: "Remote", SSHAlias: "test", Agents: map[string]string{"claude": root}}
		stamp := time.Now().Truncate(time.Second)

		write := func(v string) {
			_ = os.WriteFile(p, []byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"`+v+strings.Repeat("x", 900)+`"}}`+"\n"), 0o600)
			_ = os.Chtimes(p, stamp, stamp)
		}
		for _, stage := range []string{"initial", "rollback", "retry", "skip"} {
			s, err := index.Open(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			c := NewCollector(s, nil)
			r := &countingShRunner{}
			pull := NewSSHPuller(s, c, mirror, r)
			switch stage {
			case "initial":
				write("alpha")
			case "rollback":
				write("bravo")
				time.Sleep(5500 * time.Millisecond)
				c.SetAfterRecordsHook(func() error { return errors.New("injected rollback") })
			}
			_, pullErr := pull.PullHost(ctx, target)
			if (pullErr != nil) != (stage == "rollback") {
				t.Fatalf("%s unexpected err=%v", stage, pullErr)
			}
			var body string
			_ = s.DB().QueryRow("SELECT substr(content,1,5) FROM records").Scan(&body)
			_ = s.Close()
			if (body == "alpha") != (stage == "initial" || stage == "rollback") || (stage == "skip" && r.tailReads != 0) {
				t.Fatalf("%s failed: body=%q reads=%d", stage, body, r.tailReads)
			}
		}
	})
}
