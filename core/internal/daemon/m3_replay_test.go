package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"marro/core/internal/daemon"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
)

// M3 Real-Trajectory Replay Boundary Test #1:
// Same-repo parallel work touching disjoint files stays cleanly split into separate tasks.
func TestM3ReplaySameRepoParallelDisjointFilesStaySplit(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	claudeRoot := filepath.Join(dir, "claude")
	_ = os.MkdirAll(filepath.Join(claudeRoot, "p1"), 0o755)

	// Keep both fixtures in the current local reporting day, even just after midnight.
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	first := now.Add(-2 * time.Minute)
	if first.Before(midnight) {
		first = midnight
	}
	ts1 := first.UTC().Format(time.RFC3339)
	ts2 := now.UTC().Format(time.RFC3339)

	// Session A touches auth/login.go; Session B touches billing/invoice.go in the SAME repo & time window.
	_ = os.WriteFile(filepath.Join(claudeRoot, "p1", "sess-auth.jsonl"), []byte(strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"sess-auth","cwd":"/repo/app","timestamp":"` + ts1 + `","message":{"role":"user","content":"Implement OAuth refresh"}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"sess-auth","cwd":"/repo/app","timestamp":"` + ts1 + `","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/repo/app/auth/login.go"}}],"usage":{"input_tokens":500,"output_tokens":200,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n"), 0o600)

	_ = os.WriteFile(filepath.Join(claudeRoot, "p1", "sess-bill.jsonl"), []byte(strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"sess-bill","cwd":"/repo/app","timestamp":"` + ts2 + `","message":{"role":"user","content":"Fix invoice PDF rounding"}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"sess-bill","cwd":"/repo/app","timestamp":"` + ts2 + `","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"/repo/app/billing/invoice.go"}}],"usage":{"input_tokens":600,"output_tokens":300,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n"), 0o600)

	inst, err := daemon.New(daemon.Options{
		DataDir:         dataDir,
		LocalRoots:      []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}},
		DisableSocket:   true,
		ExternalWatcher: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx := context.Background()
	if err := inst.SyncLocalNow(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := inst.Timeline.ListTasks(ctx, 0, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 separate tasks for disjoint files in same repo, got %d: %+v", len(tasks), tasks)
	}
	// Auto daily & weekly briefings must be generated automatically when activity exists.
	daily, _ := inst.Store.ListBriefings(ctx, "daily", 5)
	weekly, _ := inst.Store.ListBriefings(ctx, "weekly", 5)
	if len(daily) == 0 || len(weekly) == 0 {
		t.Fatalf("expected auto daily & weekly briefings after ingest, got daily=%d weekly=%d", len(daily), len(weekly))
	}
}

// M3 Real-Trajectory Replay Boundary Test #2 & #3:
// Cross-day continuation merges 2 sessions into 1 task (with both session IDs preserved in ActivityIDs),
// splits usage_daily accurately by calendar day, and transitions blocked -> done when retry passes in session 2.
func TestM3ReplayCrossDayContinuationAndRetryPassAcrossSessions(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")

	inst, err := daemon.New(daemon.Options{
		DataDir:         dataDir,
		LocalRoots:      []ingest.SourceRoot{},
		DisableSocket:   true,
		ExternalWatcher: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx := context.Background()
	loc := time.Local
	now := time.Now().In(loc)
	day1 := time.Date(now.Year(), now.Month(), now.Day()-1, 22, 30, 0, 0, loc)
	day2 := time.Date(now.Year(), now.Month(), now.Day(), 0, 45, 0, 0, loc) // 2h15m later, next calendar day (<4h window)
	t1 := day1.UnixMilli()
	t2 := day2.UnixMilli()
	in1, out1 := int64(1000), int64(250)
	in2, out2 := int64(1500), int64(500)

	// Day 1 session: modifies pay.go and FAILS tests -> blocked.
	if err := inst.Store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "claude:cont-1", HostID: "local", Agent: "claude", NativeID: "cont-1",
			Title: "Refactor payment gateway", RepoRoot: "/repo/pay", GitBranch: "feat/pay",
			StartedAt: t1, UpdatedAt: t1 + 5000,
		}},
		Records: []index.RecordRow{
			{RecordID: "claude:cont-1|r1", SessionID: "claude:cont-1", HostID: "local", Seq: 0, Kind: "tool_call", Role: "assistant", ToolName: "Edit", FilePath: "/repo/pay/gateway.go", Content: "edit gateway", TS: &t1},
			{RecordID: "claude:cont-1|r2", SessionID: "claude:cont-1", HostID: "local", Seq: 1, Kind: "tool_result", Role: "tool", Content: "3 failed, 1 passed\nexit status 1", TS: &t1, IsError: true},
		},
		UsageEvents: []index.UsageEventRow{{
			UsageEventID: "u-day1", SessionID: "claude:cont-1", HostID: "local", Agent: "claude",
			Model: "claude-sonnet-4-5", TS: t1, DateLocal: day1.Format(time.DateOnly),
			InputTokens: &in1, OutputTokens: &out1,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Day 2 continuation session (explicit parent edge + overlapping gateway.go): tests PASS -> done!
	if err := inst.Store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "claude:cont-2", HostID: "local", Agent: "claude", NativeID: "cont-2",
			Title: "Fix payment retry", RepoRoot: "/repo/pay", GitBranch: "feat/pay",
			ParentSessionID: "claude:cont-1", StartedAt: t2, UpdatedAt: t2 + 5000,
		}},
		Records: []index.RecordRow{
			{RecordID: "claude:cont-2|r1", SessionID: "claude:cont-2", HostID: "local", Seq: 0, Kind: "tool_call", Role: "assistant", ToolName: "Edit", FilePath: "/repo/pay/gateway.go", Content: "fix retry", TS: &t2},
			{RecordID: "claude:cont-2|r2", SessionID: "claude:cont-2", HostID: "local", Seq: 1, Kind: "tool_result", Role: "tool", Content: "0 failed, 4 passed\nexit status 0", TS: &t2},
		},
		UsageEvents: []index.UsageEventRow{{
			UsageEventID: "u-day2", SessionID: "claude:cont-2", HostID: "local", Agent: "claude",
			Model: "claude-sonnet-4-5", TS: t2, DateLocal: day2.Format(time.DateOnly),
			InputTokens: &in2, OutputTokens: &out2,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	tasks, err := inst.Timeline.RebuildTasksIfNeeded(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected cross-day continuation to merge into 1 task, got %d: %+v", len(tasks), tasks)
	}
	if tasks[0].Status != "done" || !strings.Contains(tasks[0].EvidenceJSON, `"final_test":"passed"`) {
		t.Fatalf("expected merged task to transition blocked->done after day-2 pass, got %+v", tasks[0])
	}
	if len(tasks[0].ActivityIDs) != 2 {
		t.Fatalf("expected 2 activity IDs (2 sessions) on merged task, got %+v", tasks[0].ActivityIDs)
	}

	// Daily usage must split accurately across day1 (1250 tokens) and day2 (2000 tokens).
	dailyUsage, err := inst.Store.ListDailyUsage(ctx, day1.Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	byDate := map[string]int64{}
	for _, r := range dailyUsage {
		if r.TotalTokens != nil {
			byDate[r.Date] += *r.TotalTokens
		}
	}
	if byDate[day1.Format(time.DateOnly)] != 1250 || byDate[day2.Format(time.DateOnly)] != 2000 {
		t.Fatalf("unexpected cross-day usage split: %+v", byDate)
	}
}

type backfillSSHRunner struct {
	online atomic.Bool
	srcDir string
}

func (r *backfillSSHRunner) Run(ctx context.Context, _ string, remoteCmd string) ([]byte, error) {
	if !r.online.Load() {
		return nil, os.ErrDeadlineExceeded
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", remoteCmd).Output()
}

// M3 Real-Trajectory Replay Boundary Test #4:
// Remote host offline -> morning briefing generated noting offline host -> remote reconnects and backfills
// 2 days of records -> previously generated morning briefing auto-refreshes with backfilled tasks & online coverage.
func TestM3ReplayRemoteOfflineTwoDaysBackfillAutoRefreshesBriefing(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	remoteClaude := filepath.Join(dir, "remote-claude")
	_ = os.MkdirAll(remoteClaude, 0o755)

	now := time.Now().UTC()
	tsYesterday := now.Add(-18 * time.Hour).Format(time.RFC3339)
	_ = os.WriteFile(filepath.Join(remoteClaude, "remote-backfill.jsonl"), []byte(strings.Join([]string{
		`{"type":"user","uuid":"ru1","sessionId":"remote-backfill","cwd":"/srv/api","timestamp":"` + tsYesterday + `","message":{"role":"user","content":"Deploy worker queue hotfix on devbox"}}`,
		`{"type":"assistant","uuid":"ra1","sessionId":"remote-backfill","cwd":"/srv/api","timestamp":"` + tsYesterday + `","message":{"id":"rm1","role":"assistant","content":[{"type":"text","text":"Hotfix deployed and verified."}],"usage":{"input_tokens":800,"output_tokens":300,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n"), 0o600)

	runner := &backfillSSHRunner{srcDir: remoteClaude}
	runner.online.Store(false) // Initially offline!

	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID: "devbox-2", Label: "DevBox 2", SSHAlias: "devbox-2",
			Agents: map[string]string{"claude": remoteClaude},
		}},
		SSHRunner:          runner,
		RemotePollInterval: 60 * time.Millisecond,
		DisableSocket:      true,
		ExternalWatcher:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = inst.Run(ctx) }()

	// Wait for offline poll to record devbox-2 offline.
	var bBefore *index.BriefingRow
	for until := time.Now().Add(3 * time.Second); ; {
		bBefore, err = inst.Briefing.EnsureAutoMorning(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(bBefore.Markdown, "离线") || time.Now().After(until) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(bBefore.Markdown, "DevBox 2") || !strings.Contains(bBefore.Markdown, "离线") {
		t.Fatalf("expected initial morning briefing to report offline DevBox 2:\n%s", bBefore.Markdown)
	}

	// Bring devbox-2 back online -> background poll backfills remote-backfill.jsonl & auto-refreshes morning briefing!
	runner.online.Store(true)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		bNow, _ := inst.Store.GetBriefing(ctx, bBefore.ID)
		if bNow != nil && bNow.UpdatedAt >= bBefore.UpdatedAt &&
			strings.Contains(bNow.EvidenceJSON, "Deploy worker queue hotfix") &&
			!strings.Contains(bNow.Markdown, "离线") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	bFinal, _ := inst.Store.GetBriefing(ctx, bBefore.ID)
	t.Fatalf("morning briefing did not auto-refresh after remote backfill:\n%+v", bFinal)
}

// M3 Hardening Regression: POST /v1/sync/now?scope=local never blocks on a slow/hung SSH host.
func TestM3LocalScopedSyncNowDoesNotBlockOnSlowSSH(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	claudeRoot := filepath.Join(dir, "claude")
	_ = os.MkdirAll(claudeRoot, 0o755)

	runner := &slowRunner{delay: 5 * time.Second}
	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID: "slow-ssh", Label: "Slow SSH", SSHAlias: "slow-ssh",
			Agents: map[string]string{"claude": "/remote"},
		}},
		SSHRunner:       runner,
		DisableSocket:   true,
		ExternalWatcher: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	_ = os.WriteFile(filepath.Join(claudeRoot, "fast.jsonl"),
		[]byte(`{"type":"user","uuid":"u1","sessionId":"fast","timestamp":"2026-12-22T18:00:00Z","message":{"role":"user","content":"instant local catchup"}}`+"\n"), 0o600)

	t0 := time.Now()
	rec := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sync/now?scope=local", strings.NewReader("{}")))
	elapsed := time.Since(t0)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sync/now?scope=local failed: %d %s", rec.Code, rec.Body.String())
	}
	if elapsed > 1*time.Second {
		t.Fatalf("local-scoped sync blocked on slow SSH: elapsed=%v", elapsed)
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if hits, _ := inst.Store.Search(context.Background(), index.SearchQuery{Query: "instant local catchup"}); len(hits) != 1 {
		t.Fatalf("expected local catchup to index fast.jsonl immediately, got %d hits", len(hits))
	}
}

func TestM3ReplaySummarizedMorningBackfill(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "pi"), `#!/bin/sh
case "$*" in
 *"--mode rpc"*) exit 0;;
 *--help*) echo '--no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-themes --no-context-files --no-session --no-approve --offline --mode --print --model --system-prompt --append-system-prompt'; exit 0;;
esac
echo call >> "$HOME/calls"
cat >> "$HOME/prompts"
echo '{"type":"message_end","message":{"role":"assistant","model":"fake","stopReason":"stop","content":[{"type":"text","text":"Payment tests"}]}}'
echo '{"type":"agent_end","willRetry":false}'
echo '{"type":"agent_settled","aborted":false}'
`)
	remote := t.TempDir()
	target := ingest.RemoteTarget{HostID: "devbox", Label: "DevBox", SSHAlias: "devbox", Agents: map[string]string{"claude": remote}}
	runner := &backfillSSHRunner{srcDir: remote}
	opts := daemon.Options{DataDir: t.TempDir(), LocalRoots: []ingest.SourceRoot{}, RemoteTargets: []ingest.RemoteTarget{target}, SSHRunner: runner, DisableSocket: true, ExternalWatcher: true}
	open := func() *daemon.Instance {
		t.Helper()
		instance, err := daemon.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		return instance
	}
	inst := open()
	defer func() { inst.Close() }()
	write(inst.Briefing.SchedulePath, `{"CLI":"pi"}`)
	pull := func(online bool) {
		t.Helper()
		runner.online.Store(online)
		if _, err := inst.SSHPuller.PullHost(ctx, target); online && err != nil {
			t.Fatal(err)
		}
	}
	const first = `{"type":"user","uuid":"u","sessionId":"pay","cwd":"/srv/pay","timestamp":"2026-12-20T20:00:00Z","message":{"role":"user","content":"Check payment tests"}}
{"type":"assistant","uuid":"a","sessionId":"pay","cwd":"/srv/pay","timestamp":"2026-12-20T20:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"one","name":"Bash","input":{"command":"go test ./pay"}}]}}
{"type":"user","uuid":"r1","sessionId":"pay","cwd":"/srv/pay","timestamp":"2026-12-20T20:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"one","content":"FAIL\tpay\n1 failed\nexit status 1","is_error":true}]}}
`
	const retry = `{"type":"assistant","uuid":"b","sessionId":"pay","cwd":"/srv/pay","timestamp":"2026-12-20T20:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"two","name":"Bash","input":{"command":"go test ./pay"}}]}}
{"type":"user","uuid":"r2","sessionId":"pay","cwd":"/srv/pay","timestamp":"2026-12-20T20:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"two","content":"ok  \tpay\n1 passed\nexit status 0"}]}}
`
	path := filepath.Join(remote, "pay.jsonl")
	write(path, first)
	pull(true)
	pull(false)
	start := time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC).UnixMilli()
	end := start + time.Hour.Milliseconds()*2
	generate := func() *index.BriefingRow {
		t.Helper()
		r, err := inst.Briefing.Summarize(ctx, "morning", start, end)
		if err != nil || r.GenerationStatus != "summarized" {
			t.Fatalf("report=%+v err=%v", r, err)
		}
		t.Logf("report %s body=%s evidence=%s", r.ID, r.Markdown, r.EvidenceJSON)
		return r
	}
	before := generate()
	if !strings.Contains(before.CoverageJSON, "offline") {
		t.Fatal(before.CoverageJSON)
	}
	pull(true)
	check := func(stale bool) {
		t.Helper()
		rows, err := inst.Store.ListReports(ctx, "morning", 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%+v %v", rows, err)
		}
		r := rows[0]
		if r.ID != before.ID || r.Markdown != before.Markdown || r.SourceRevision != before.SourceRevision || r.CoverageJSON != before.CoverageJSON || (r.Freshness == "new_evidence") != stale {
			t.Fatalf("want new_evidence=%v with preserved report, got %+v", stale, r)
		}
		if !stale {
			var current index.Coverage
			if err := json.Unmarshal([]byte(r.CurrentCoverageJSON), &current); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, host := range current.Hosts {
				if host.HostID == target.HostID && host.Status == "ok" {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing current host status: %s", r.CurrentCoverageJSON)
			}
		}
		if calls, _ := os.ReadFile(filepath.Join(home, "calls")); string(calls) != "call\n" {
			t.Fatalf("unexpected calls %q", calls)
		}
	}
	check(false)
	write(path, first+retry)
	pull(true)
	pull(true)
	check(true)
	if err := inst.Close(); err != nil {
		t.Fatal(err)
	}
	inst = open()
	check(true)
	after := generate()
	if after.ID != before.ID || after.SourceRevision == before.SourceRevision || after.Freshness == "new_evidence" ||
		!strings.Contains(before.Markdown, "测试失败") || !strings.Contains(after.Markdown, "首次失败，重试通过") {
		t.Fatalf("missing retry evidence: %+v", after)
	}
	var tasks []index.TaskRow
	if err := json.Unmarshal([]byte(after.EvidenceJSON), &tasks); err != nil || len(tasks) != 1 {
		t.Fatalf("unexpected tasks %v: %v", tasks, err)
	}
	var refs []struct {
		RecordID  string `json:"record_id"`
		SessionID string `json:"session_id"`
		TS        int64  `json:"ts"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal([]byte(tasks[0].EvidenceJSON), &refs); err != nil || len(refs) != 2 || refs[0].Status != "failed" || refs[1].Status != "passed" {
		t.Fatalf("unexpected references %v: %v", refs, err)
	}
	records, err := inst.Store.ListSessionRecords(ctx, refs[0].SessionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		found := false
		for _, record := range records {
			if record.Kind == "tool_result" && ref.RecordID == record.RecordID && ref.SessionID == record.SessionID && record.TS != nil && ref.TS == *record.TS {
				t.Logf("matched %s %s %d", record.SessionID, record.RecordID, ref.TS)
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("unresolved evidence: %+v", ref)
		}
	}
	calls, _ := os.ReadFile(filepath.Join(home, "calls"))
	t.Logf("total CLI calls=%d", strings.Count(string(calls), "call"))
	if string(calls) != "call\ncall\n" {
		t.Fatalf("unexpected calls %q", calls)
	}
}
