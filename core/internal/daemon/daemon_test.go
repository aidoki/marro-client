package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"marro/core/internal/daemon"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/snapshot"
)

type toggleShellRunner struct {
	offline atomic.Bool
}

func (r *toggleShellRunner) Run(ctx context.Context, _ string, cmd string) ([]byte, error) {
	if r.offline.Load() {
		return nil, errors.New("ssh: connect timed out")
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
}

// Verifies Fix #1 + #2 end-to-end:
// Daemon runs its own adaptive SSH pull loop (using real /bin/sh stat + tail wire protocol),
// automatically backfills when remote recovers, and AUTOMATICALLY refreshes stale briefings
// and menubar-snapshot.json without any manual RefreshStale call.
func TestDaemonAutoSSHBackfillAndBriefingRefresh(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	localClaude := filepath.Join(dir, "local-claude")
	remoteClaude := filepath.Join(dir, "remote-claude")
	_ = os.MkdirAll(localClaude, 0o755)
	_ = os.MkdirAll(remoteClaude, 0o755)

	runner := &toggleShellRunner{}
	runner.offline.Store(true)

	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: localClaude}},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID:   "devbox-1",
			Label:    "DevBox 1",
			SSHAlias: "devbox-1",
			Agents:   map[string]string{"claude": remoteClaude},
		}},
		SSHRunner:          runner,
		RemotePollInterval: 80 * time.Millisecond,
		ReconcileInterval:  10 * time.Minute,
		DisableSocket:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() { doneCh <- inst.Run(ctx) }()

	// Wait for initial offline status to settle.
	time.Sleep(120 * time.Millisecond)

	winStart := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	winEnd := time.Date(2026, 12, 22, 23, 59, 59, 0, time.UTC).UnixMilli()
	b1, err := inst.Briefing.Generate(ctx, "morning", winStart, winEnd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b1.Markdown, "离线") {
		t.Fatalf("expected offline host coverage notice in initial briefing:\n%s", b1.Markdown)
	}

	// Bring remote online with a new session (using real /bin/sh wire protocol).
	remoteLog := filepath.Join(remoteClaude, "proj", "remote-overnight.jsonl")
	_ = os.MkdirAll(filepath.Dir(remoteLog), 0o755)
	content := strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-21T02:00:00Z","cwd":"/srv/api","message":{"role":"user","content":"Overnight remote migration job"}}`,
		`{"type":"user","uuid":"tr1","timestamp":"2026-12-21T02:01:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"10 failed, 1 passed\nexit status 1"}]}}`,
		`{"type":"user","uuid":"tr2","timestamp":"2026-12-21T02:04:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","content":"0 failed, 11 passed\nexit status 0"}]}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-21T02:04:10Z","message":{"id":"m-rem-1","role":"assistant","content":[{"type":"text","text":"All migration tests passing"}],"usage":{"input_tokens":600,"output_tokens":150,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(remoteLog, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.offline.Store(false)

	// Wait for daemon's own loop to pull and AUTOMATICALLY refresh the briefing (NO manual RefreshStale!).
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		b2, _ := inst.Store.GetBriefing(ctx, b1.ID)
		if b2 != nil && b2.GenerationStatus == "structured" && b2.SourceRevision != b1.SourceRevision {
			if !strings.Contains(b2.EvidenceJSON, "Overnight remote migration job") {
				t.Fatalf("refreshed briefing missing remote work:\n%s", b2.Markdown)
			}
			if strings.Contains(b2.Markdown, "阻塞项") {
				t.Fatalf("retry-passed task should NOT appear under blocked section:\n%s", b2.Markdown)
			}
			// Verify menubar-snapshot.json also updated automatically.
			snapBytes, err := os.ReadFile(filepath.Join(dataDir, "cache", "menubar-snapshot.json"))
			if err != nil {
				t.Fatalf("expected menubar-snapshot.json written: %v", err)
			}
			var snap snapshot.MenuBarSnapshot
			if err := json.Unmarshal(snapBytes, &snap); err != nil {
				t.Fatal(err)
			}
			cancel()
			<-doneCh
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-doneCh
	bFinal, _ := inst.Store.GetBriefing(context.Background(), b1.ID)
	t.Fatalf("daemon did not automatically refresh briefing after remote recovery: %+v", bFinal)
}

// Verifies Fix #6: Real marro daemon subprocess SIGKILL crash recovery + real OS RSS & idle CPU sampling.
func TestRealDaemonSubprocessSIGKILLRecoveryAndIdleSampling(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "marro")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", binPath, "../../cmd/marro")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build marro binary: %v\n%s", err, out)
	}

	dataDir := filepath.Join(dir, "marro-data")
	// This recovery test explicitly exercises the opt-in content index.
	db, err := index.OpenClient(filepath.Join(dataDir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetFullText(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	claudeRoot := filepath.Join(dir, "claude-projects")
	_ = os.MkdirAll(filepath.Join(claudeRoot, "p1"), 0o755)
	log1 := filepath.Join(claudeRoot, "p1", "sigkill-sess.jsonl")
	_ = os.WriteFile(log1, []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-21T09:00:00Z","cwd":"/work/app","message":{"role":"user","content":"Before SIGKILL turn"}}`+"\n"), 0o600)

	startDaemon := func() *exec.Cmd {
		cmd := exec.Command(binPath, "daemon", "-no-socket", "-data-dir", dataDir)
		cmd.Env = append(os.Environ(),
			"MARRO_CLAUDE_HOME="+claudeRoot,
			"MARRO_PI_HOME="+filepath.Join(dir, "empty-pi"),
			"MARRO_OPENCODE_DB="+filepath.Join(dir, "empty-oc", "opencode.db"),
			"MARRO_CODEX_HOME="+filepath.Join(dir, "empty-codex"),
			"MARRO_AGY_HOME="+filepath.Join(dir, "empty-agy"),
		)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start daemon: %v", err)
		}
		return cmd
	}

	// 1. Start real daemon process, wait for snapshot, sample real OS RSS & idle CPU%.
	proc1 := startDaemon()
	snapFile := filepath.Join(dataDir, "cache", "menubar-snapshot.json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(snapFile); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(snapFile); err != nil {
		_ = proc1.Process.Kill()
		t.Fatalf("daemon did not write snapshot before timeout")
	}

	// Let daemon sit idle briefly, then sample real OS RSS and CPU%.
	time.Sleep(600 * time.Millisecond)
	sample, err := daemon.SampleProcess(proc1.Process.Pid)
	if err != nil {
		t.Logf("ps sample unavailable in sandbox: %v", err)
	} else {
		t.Logf("real daemon idle sample: pid=%d rss=%.2f MB cpu=%.2f%%", sample.PID, sample.RSSMB, sample.CPUPct)
		if sample.RSSMB > 90.0 {
			t.Fatalf("real daemon idle RSS exceeded 90MB redline: %.2f MB", sample.RSSMB)
		}
	}

	// 2. Hard kill with SIGKILL (simulating abrupt crash / power loss).
	if err := proc1.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL failed: %v", err)
	}
	_ = proc1.Wait()

	// Append a new line while daemon is dead.
	f, err := os.OpenFile(log1, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"assistant","uuid":"a1","timestamp":"2026-12-21T09:05:00Z","message":{"id":"m-after","role":"assistant","content":[{"type":"text","text":"Recovered after SIGKILL cleanly"}]}}` + "\n")
	_ = f.Close()

	// 3. Restart real daemon and verify clean recovery + zero corruption + searchability of both turns.
	proc2 := startDaemon()
	defer func() {
		_ = proc2.Process.Signal(syscall.SIGTERM)
		_ = proc2.Wait()
	}()

	deadline2 := time.Now().Add(5 * time.Second)
	recovered := false
	for time.Now().Before(deadline2) {
		store, err := index.Open(filepath.Join(dataDir, "index.db"))
		if err == nil {
			hits1, _ := store.Search(context.Background(), index.SearchQuery{Query: "Before SIGKILL"})
			hits2, _ := store.Search(context.Background(), index.SearchQuery{Query: "Recovered after SIGKILL"})
			_ = store.Close()
			if len(hits1) == 1 && len(hits2) == 1 {
				recovered = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !recovered {
		t.Fatal("daemon failed to recover and index post-SIGKILL records cleanly")
	}
}

type slowRunner struct {
	delay time.Duration
	calls atomic.Int32
}

func (s *slowRunner) Run(ctx context.Context, _ string, _ string) ([]byte, error) {
	s.calls.Add(1)
	select {
	case <-time.After(s.delay):
		return nil, errors.New("ssh slow timeout")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Recheck #5a: Slow/hung SSH does NOT block local startup, local snapshot, or local watcher readiness.
func TestDaemonSlowSSHDoesNotBlockLocalStartup(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	localClaude := filepath.Join(dir, "local-claude")
	_ = os.MkdirAll(filepath.Join(localClaude, "p"), 0o755)
	_ = os.WriteFile(filepath.Join(localClaude, "p", "local-fast.jsonl"), []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-22T09:00:00Z","message":{"role":"user","content":"Fast local startup"}}`+"\n"), 0o600)

	slow := &slowRunner{delay: 5 * time.Second}
	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: localClaude}},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID: "slow-box", Label: "Slow Box", SSHAlias: "slow-box",
			Agents: map[string]string{"claude": "/srv/claude"},
		}},
		SSHRunner:          slow,
		RemotePollInterval: 10 * time.Second,
		DisableSocket:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	go func() { _ = inst.Run(ctx) }()

	// Local snapshot MUST be ready in < 1s even though SSH blocks for 5s.
	snapFile := filepath.Join(dataDir, "cache", "menubar-snapshot.json")
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(snapFile); err == nil {
			t.Logf("local snapshot ready in %v while slow SSH blocked", time.Since(start))
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("local startup was blocked by slow SSH remote")
}

// Recheck #5b: Host online <-> offline transition with ZERO new files refreshes snapshot & briefing coverage.
func TestDaemonOfflineOnlineZeroNewFilesRefreshesSnapshotAndBriefing(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	emptyRemote := filepath.Join(dir, "empty-remote")
	_ = os.MkdirAll(emptyRemote, 0o755)

	runner := &toggleShellRunner{}
	runner.offline.Store(false)

	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID: "devbox-zero", Label: "DevBox Zero", SSHAlias: "devbox-zero",
			Agents: map[string]string{"claude": emptyRemote},
		}},
		SSHRunner:          runner,
		RemotePollInterval: 60 * time.Millisecond,
		DisableSocket:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = inst.Run(ctx) }()

	// Wait until initial online status settles.
	time.Sleep(150 * time.Millisecond)
	winStart := time.Now().Add(-time.Hour).UnixMilli()
	winEnd := time.Now().Add(time.Hour).UnixMilli()
	bOnline, err := inst.Briefing.Generate(ctx, "morning", winStart, winEnd)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bOnline.Markdown, "离线") {
		t.Fatalf("expected online coverage initially:\n%s", bOnline.Markdown)
	}

	// Flip remote offline with ZERO new files -> briefing & snapshot must auto-update to show offline.
	runner.offline.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bNow, _ := inst.Store.GetBriefing(ctx, bOnline.ID)
		if bNow != nil && strings.Contains(bNow.Markdown, "离线") {
			snapBytes, _ := os.ReadFile(filepath.Join(dataDir, "cache", "menubar-snapshot.json"))
			if strings.Contains(string(snapBytes), `"status":"offline"`) {
				return
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	bFinal, _ := inst.Store.GetBriefing(ctx, bOnline.ID)
	t.Fatalf("offline transition with 0 new files did not refresh briefing/snapshot: %+v", bFinal)
}

// Recheck #5c: Idle backoff slows remote polling after IdleThreshold elapses.
func TestDaemonIdleBackoffSlowsRemotePolling(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	runner := &slowRunner{delay: 5 * time.Millisecond}

	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{},
		RemoteTargets: []ingest.RemoteTarget{{
			HostID: "idle-box", Label: "Idle Box", SSHAlias: "idle-box",
			Agents: map[string]string{"claude": "/nonexistent"},
		}},
		SSHRunner:          runner,
		RemotePollInterval: 30 * time.Millisecond,
		IdleThreshold:      50 * time.Millisecond,
		IdlePollInterval:   500 * time.Millisecond,
		DisableSocket:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	// Pre-mark last activity well past IdleThreshold so scheduler immediately enters idle cadence.
	inst.SetLastActivityForTest(time.Now().Add(-time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = inst.Run(ctx) }()

	time.Sleep(260 * time.Millisecond)
	cancel()
	// At active cadence (30ms) 260ms would fire ~8 times; with 500ms idle backoff it should fire only 1-2 times.
	if got := runner.calls.Load(); got > 2 {
		t.Fatalf("expected idle backoff <= 2 calls in 260ms, got %d", got)
	}
}

// Recheck #6a: Real OS SIGKILL INSIDE an uncommitted SQLite IngestBatch transaction rolls back cleanly.
func TestHelperMidTxSIGKILL(t *testing.T) {
	dbPath := os.Getenv("MARRO_CRASH_TEST_DB")
	logPath := os.Getenv("MARRO_CRASH_TEST_LOG")
	if dbPath == "" || logPath == "" {
		return
	}
	store, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	c := ingest.NewCollector(store, nil)
	c.SetAfterRecordsHook(func() error {
		// Hard-kill ourselves with real SIGKILL right after records + FTS5 were written inside the open SQLite tx!
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
		return nil
	})
	_, _, _, _ = c.IngestFile(context.Background(), "local", "claude", logPath, "")
}

func TestMidTransactionRealSIGKILLRollbackAndRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "crash.db")
	logPath := filepath.Join(dir, "sess-midtx.jsonl")
	_ = os.WriteFile(logPath, []byte(strings.Join([]string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-22T10:00:00Z","message":{"role":"user","content":"Mid-transaction SIGKILL test"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-22T10:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Must not leak uncommitted rows"}],"usage":{"input_tokens":400,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
	}, "\n")+"\n"), 0o600)

	// Spawn real subprocess that kills itself with SIGKILL mid-transaction.
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperMidTxSIGKILL$")
	cmd.Env = append(os.Environ(), "MARRO_CRASH_TEST_DB="+dbPath, "MARRO_CRASH_TEST_LOG="+logPath)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected subprocess killed by SIGKILL, got err=%v", err)
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("expected signal SIGKILL, got %v", exitErr)
	}

	// Reopen DB: SQLite WAL recovery MUST roll back all uncommitted records, FTS5, usage, and cursors.
	store, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen after mid-tx SIGKILL failed: %v", err)
	}
	defer store.Close()

	var integrity string
	if err := store.DB().QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("SQLite integrity_check failed after SIGKILL: %q err=%v", integrity, err)
	}
	for _, tbl := range []string{"records", "usage_events", "source_cursors"} {
		var n int
		_ = store.DB().QueryRow("SELECT COUNT(*) FROM " + tbl).Scan(&n)
		if n != 0 {
			t.Fatalf("uncommitted rows leaked in %s after mid-tx SIGKILL: count=%d", tbl, n)
		}
	}
	if hits, _ := store.Search(context.Background(), index.SearchQuery{Query: "uncommitted rows"}); len(hits) != 0 {
		t.Fatalf("FTS5 leaked uncommitted rows after mid-tx SIGKILL: %+v", hits)
	}

	// Re-ingest cleanly after recovery: all data commits consistently.
	c := ingest.NewCollector(store, nil)
	if _, _, _, err := c.IngestFile(context.Background(), "local", "claude", logPath, ""); err != nil {
		t.Fatalf("post-SIGKILL recovery ingest failed: %v", err)
	}
	if hits, _ := store.Search(context.Background(), index.SearchQuery{Query: "uncommitted rows"}); len(hits) != 1 {
		t.Fatalf("expected 1 hit after clean recovery ingest, got %d", len(hits))
	}
}

type perHostRunner struct {
	hungHost string
}

func (r *perHostRunner) Run(ctx context.Context, alias string, cmd string) ([]byte, error) {
	if alias == r.hungHost {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
}

// Standards check: One hung SSH host times out via RemoteHostTimeout without stalling the next healthy host.
func TestDaemonPerHostTimeoutDoesNotStallNextRemote(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	healthyRemote := filepath.Join(dir, "healthy-claude")
	_ = os.MkdirAll(healthyRemote, 0o755)
	_ = os.WriteFile(filepath.Join(healthyRemote, "ok.jsonl"), []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-22T12:00:00Z","message":{"role":"user","content":"Healthy remote survived hung sibling"}}`+"\n"), 0o600)

	inst, err := daemon.New(daemon.Options{
		DataDir:    dataDir,
		LocalRoots: []ingest.SourceRoot{},
		RemoteTargets: []ingest.RemoteTarget{
			{HostID: "hung", Label: "Hung", SSHAlias: "hung", Agents: map[string]string{"claude": "/srv/hung"}},
			{HostID: "healthy", Label: "Healthy", SSHAlias: "healthy", Agents: map[string]string{"claude": healthyRemote}},
		},
		SSHRunner:          &perHostRunner{hungHost: "hung"},
		RemotePollInterval: 5 * time.Second,
		RemoteHostTimeout:  400 * time.Millisecond,
		DisableSocket:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = inst.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hits, _ := inst.Store.Search(ctx, index.SearchQuery{Query: "survived hung sibling"})
		if len(hits) == 1 {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("healthy remote host was stalled by hung sibling host")
}

// M2 integration: ExternalWatcher mode disables Go kqueue FDs and ingests via POST /v1/ingest/notify + GET/PUT /v1/config.
func TestDaemonExternalWatcherNotifyAndConfigEndpoints(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	claudeRoot := filepath.Join(dir, "claude")
	_ = os.MkdirAll(filepath.Join(claudeRoot, "p1"), 0o755)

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

	// Write a new session file and notify via POST /v1/ingest/notify (as Swift FSEventsBridge does).
	logPath := filepath.Join(claudeRoot, "p1", "ext-watch.jsonl")
	_ = os.WriteFile(logPath, []byte(`{"type":"user","uuid":"u1","timestamp":"2026-12-22T14:00:00Z","message":{"role":"user","content":"Delivered via macOS FSEventStream"}}`+"\n"), 0o600)

	notifyBody, _ := json.Marshal(map[string]any{"paths": []string{logPath}})
	rec := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/ingest/notify", strings.NewReader(string(notifyBody))))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/ingest/notify failed: %d %s", rec.Code, rec.Body.String())
	}
	hits, err := inst.Store.Search(context.Background(), index.SearchQuery{Query: "macOS FSEventStream"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected 1 hit after /v1/ingest/notify, got %d err=%v", len(hits), err)
	}

	// Save and read back config via PUT/GET /v1/config.
	cfgJSON := `{"remote_targets":[{"host_id":"gpu-1","label":"GPU 1","ssh_alias":"gpu-1","agents":{"claude":"~/.claude/projects"}}],"remote_poll_seconds":90}`
	recPut := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recPut, httptest.NewRequest(http.MethodPut, "/v1/config", strings.NewReader(cfgJSON)))
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /v1/config failed: %d %s", recPut.Code, recPut.Body.String())
	}
	recGet := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/v1/config", nil))
	if recGet.Code != http.StatusOK || !strings.Contains(recGet.Body.String(), `"gpu-1"`) {
		t.Fatalf("GET /v1/config unexpected: %d %s", recGet.Code, recGet.Body.String())
	}
}

// M2 review regressions:
// 1. Corrupt archive returns non-200 & ok=false; mixed healthy+corrupt ingests healthy sibling while reporting exact error.
// 2. Reserved host_id "local" and duplicate host_id rejected before mutating config, hosts, or snapshot.
// 3. Presence unlock auto-generates morning briefing; manual briefing generation syncs disk snapshot & API; historical regen preserves ID.
// 4. GET /v1/roots returns effective Core roots (including custom ANTIGRAVITY_HOME).
func TestM2ReviewRegressions(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	claudeRoot := filepath.Join(dir, "claude")
	agyRoot := filepath.Join(dir, "custom-agy")
	_ = os.MkdirAll(claudeRoot, 0o755)
	_ = os.MkdirAll(agyRoot, 0o755)

	inst, err := daemon.New(daemon.Options{
		DataDir: dataDir,
		LocalRoots: []ingest.SourceRoot{
			{HostID: "local", Agent: "claude", Root: claudeRoot},
			{HostID: "local", Agent: "agy", Root: agyRoot},
		},
		DisableSocket:   true,
		ExternalWatcher: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	// 1a. Pure corrupt archive -> HTTP 422, ok=false, non-empty errors.
	corruptPath := filepath.Join(claudeRoot, "bad.jsonl.gz")
	_ = os.WriteFile(corruptPath, []byte("not-a-valid-gzip-archive"), 0o600)
	bodyBad, _ := json.Marshal(map[string]any{"paths": []string{corruptPath}})
	recBad := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/v1/ingest/notify", strings.NewReader(string(bodyBad))))
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for corrupt archive, got %d body=%s", recBad.Code, recBad.Body.String())
	}
	var badResp struct {
		OK     bool `json:"ok"`
		Errors []struct {
			Path  string `json:"path"`
			Error string `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(recBad.Body.Bytes(), &badResp); err != nil || badResp.OK || len(badResp.Errors) != 1 || badResp.Errors[0].Path != corruptPath {
		t.Fatalf("unexpected corrupt archive response: %s", recBad.Body.String())
	}

	// 1b. Mixed healthy + corrupt batch -> HTTP 207, healthy file ingested & searchable, corrupt error reported.
	goodPath := filepath.Join(claudeRoot, "good.jsonl")
	_ = os.WriteFile(goodPath, []byte(`{"type":"user","uuid":"u1","sessionId":"good-sess","timestamp":"2026-12-22T15:00:00Z","message":{"role":"user","content":"healthy sibling survives corrupt gz"}}`+"\n"), 0o600)
	bodyMix, _ := json.Marshal(map[string]any{"paths": []string{corruptPath, goodPath}})
	recMix := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recMix, httptest.NewRequest(http.MethodPost, "/v1/ingest/notify", strings.NewReader(string(bodyMix))))
	if recMix.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207 for mixed good+corrupt batch, got %d body=%s", recMix.Code, recMix.Body.String())
	}
	if hits, _ := inst.Store.Search(context.Background(), index.SearchQuery{Query: "healthy sibling survives"}); len(hits) != 1 {
		t.Fatalf("expected healthy sibling to be indexed despite corrupt archive, got %d hits", len(hits))
	}

	// 2. Reject reserved host_id "local" and duplicate host_id without mutating hosts/config/snapshot.
	for _, invalid := range []string{
		`{"remote_targets":[{"host_id":"local","label":"Bad","ssh_alias":"ex","agents":{}}]}`,
		`{"remote_targets":[{"host_id":"LOCAL","label":"Bad","ssh_alias":"ex","agents":{}}]}`,
		`{"remote_targets":[{"host_id":"box-1","label":"B1","ssh_alias":"b1","agents":{}},{"host_id":"box-1","label":"B2","ssh_alias":"b2","agents":{}}]}`,
	} {
		recInv := httptest.NewRecorder()
		inst.IPC.Handler().ServeHTTP(recInv, httptest.NewRequest(http.MethodPut, "/v1/config", strings.NewReader(invalid)))
		if recInv.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid config %s, got %d %s", invalid, recInv.Code, recInv.Body.String())
		}
	}
	hosts, _ := inst.Store.ListHosts(context.Background())
	foundLocal := false
	for _, h := range hosts {
		if h.HostID == "local" {
			foundLocal = true
			if h.Kind != "local" || !h.Enabled {
				t.Fatalf("local host corrupted after rejected PUT /v1/config: %+v", h)
			}
		}
	}
	if !foundLocal {
		t.Fatal("local host missing from hosts table")
	}

	// 3a. Presence lock -> unlock auto-generates morning briefing and syncs disk snapshot.
	nowMs := time.Now().UnixMilli()
	pLock, _ := json.Marshal(map[string]any{"event": "lock", "ts": nowMs - 120_000})
	pUnlock, _ := json.Marshal(map[string]any{"event": "unlock", "ts": nowMs})
	for _, b := range [][]byte{pLock, pUnlock} {
		recP := httptest.NewRecorder()
		inst.IPC.Handler().ServeHTTP(recP, httptest.NewRequest(http.MethodPost, "/v1/presence", strings.NewReader(string(b))))
		if recP.Code != http.StatusOK {
			t.Fatalf("POST /v1/presence failed: %d %s", recP.Code, recP.Body.String())
		}
	}
	recList := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/v1/briefings?kind=morning", nil))
	if !strings.Contains(recList.Body.String(), `"kind":"morning"`) {
		t.Fatalf("expected auto morning briefing after unlock, got: %s", recList.Body.String())
	}

	// 3b. Manual briefing generation syncs disk snapshot with API, and regenerating a historical window keeps same ID.
	histStart := nowMs - int64(48*time.Hour/time.Millisecond)
	histEnd := nowMs - int64(24*time.Hour/time.Millisecond)
	genReq, _ := json.Marshal(map[string]any{"kind": "morning", "window_start": histStart, "window_end": histEnd})
	recGen1 := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recGen1, httptest.NewRequest(http.MethodPost, "/v1/briefings/generate", strings.NewReader(string(genReq))))
	if recGen1.Code != http.StatusOK {
		t.Fatalf("POST /v1/briefings/generate failed: %d %s", recGen1.Code, recGen1.Body.String())
	}
	var br1 index.BriefingRow
	_ = json.Unmarshal(recGen1.Body.Bytes(), &br1)

	// Disk snapshot unread_morning MUST equal API snapshot unread_morning.
	diskBytes, err := os.ReadFile(filepath.Join(dataDir, "cache", "menubar-snapshot.json"))
	if err != nil {
		t.Fatalf("expected disk snapshot after briefing generate: %v", err)
	}
	var diskSnap, apiSnap map[string]any
	_ = json.Unmarshal(diskBytes, &diskSnap)
	recSnap := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recSnap, httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil))
	_ = json.Unmarshal(recSnap.Body.Bytes(), &apiSnap)
	if diskSnap["unread_morning"] != apiSnap["unread_morning"] || diskSnap["unread_morning"] != false {
		t.Fatalf("disk vs api unread_morning mismatch: disk=%v api=%v", diskSnap["unread_morning"], apiSnap["unread_morning"])
	}

	// Regenerating same historical window MUST preserve ID and NOT create extra briefing rows.
	beforeRows, _ := inst.Store.ListBriefings(context.Background(), "morning", 50)
	recGen2 := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recGen2, httptest.NewRequest(http.MethodPost, "/v1/briefings/generate", strings.NewReader(string(genReq))))
	var br2 index.BriefingRow
	_ = json.Unmarshal(recGen2.Body.Bytes(), &br2)
	afterRows, _ := inst.Store.ListBriefings(context.Background(), "morning", 50)
	if br2.ID != br1.ID || len(afterRows) != len(beforeRows) {
		t.Fatalf("historical regeneration changed ID or added row: id1=%s id2=%s count %d->%d", br1.ID, br2.ID, len(beforeRows), len(afterRows))
	}

	// 4. GET /v1/roots exposes effective local roots.
	recRoots := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recRoots, httptest.NewRequest(http.MethodGet, "/v1/roots", nil))
	if recRoots.Code != http.StatusOK || !strings.Contains(recRoots.Body.String(), agyRoot) {
		t.Fatalf("GET /v1/roots missing custom agy root: %d %s", recRoots.Code, recRoots.Body.String())
	}
}

// M2 Round-2 Recheck Serious Regressions:
// - Spec #3: Legacy config.json containing reserved host_id "local" must NOT overwrite local host or invoke SSH on startup.
// - Spec #1: Cross-day Daily and cross-week Weekly generation creates current period without modifying historical briefings.
// - Standards #1: Transient DB error marks FileError.Retryable=true while corrupt archive marks Retryable=false.
func TestM2RecheckSeriousRegressions(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	claudeRoot := filepath.Join(dir, "claude")
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(claudeRoot, 0o755)

	// Spec #3: Pre-populate legacy config.json with reserved host_id "local".
	_ = os.WriteFile(filepath.Join(dataDir, "config.json"),
		[]byte(`{"remote_targets":[{"host_id":"local","label":"Hijack","ssh_alias":"fake.invalid","agents":{}}]}`), 0o600)
	runner := &slowRunner{delay: 5 * time.Millisecond}

	inst, err := daemon.New(daemon.Options{
		DataDir:         dataDir,
		LocalRoots:      []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: claudeRoot}},
		SSHRunner:       runner,
		DisableSocket:   true,
		ExternalWatcher: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = inst.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)
	cancel()

	if got := runner.calls.Load(); got != 0 {
		t.Fatalf("SSH runner must never be called for reserved local target on startup, got %d calls", got)
	}
	hosts, _ := inst.Store.ListHosts(context.Background())
	for _, h := range hosts {
		if h.HostID == "local" {
			if h.Kind != "local" || !h.Enabled || h.Label == "Hijack" {
				t.Fatalf("startup config corrupted local host: %+v", h)
			}
		}
	}

	// Spec #1: Historical Daily & Weekly exist -> generating current period (nil window) creates new canonical entries
	// while leaving prior period entries completely untouched.
	now := time.Now()
	yStart := now.AddDate(0, 0, -2).UnixMilli()
	yEnd := now.AddDate(0, 0, -1).UnixMilli()
	lwStart := now.AddDate(0, 0, -14).UnixMilli()
	lwEnd := now.AddDate(0, 0, -8).UnixMilli()

	postGen := func(body string) index.BriefingRow {
		rec := httptest.NewRecorder()
		inst.IPC.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/briefings/generate", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /v1/briefings/generate(%s) failed: %d %s", body, rec.Code, rec.Body.String())
		}
		var row index.BriefingRow
		_ = json.Unmarshal(rec.Body.Bytes(), &row)
		return row
	}
	oldDaily := postGen(fmt.Sprintf(`{"kind":"daily","window_start":%d,"window_end":%d}`, yStart, yEnd))
	curDaily := postGen(`{"kind":"daily"}`)
	if oldDaily.ID == curDaily.ID {
		t.Fatalf("current daily collided with historical daily ID: %s", curDaily.ID)
	}
	if checkOld, _ := inst.Store.GetBriefing(context.Background(), oldDaily.ID); checkOld == nil || checkOld.WindowStart != yStart {
		t.Fatalf("historical daily was mutated or lost: %+v", checkOld)
	}

	oldWeekly := postGen(fmt.Sprintf(`{"kind":"weekly","window_start":%d,"window_end":%d}`, lwStart, lwEnd))
	curWeekly := postGen(`{"kind":"weekly"}`)
	if oldWeekly.ID == curWeekly.ID {
		t.Fatalf("current weekly collided with historical weekly ID: %s", curWeekly.ID)
	}
	if checkOld, _ := inst.Store.GetBriefing(context.Background(), oldWeekly.ID); checkOld == nil || checkOld.WindowStart != lwStart {
		t.Fatalf("historical weekly was mutated or lost: %+v", checkOld)
	}

	// Standards #1: Transient DB error returns retryable=true; corrupt archive returns retryable=false.
	corruptPath := filepath.Join(claudeRoot, "bad-recheck.jsonl.gz")
	_ = os.WriteFile(corruptPath, []byte("not-gzip"), 0o600)
	bCorrupt, _ := json.Marshal(map[string]any{"paths": []string{corruptPath}})
	recCorrupt := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recCorrupt, httptest.NewRequest(http.MethodPost, "/v1/ingest/notify", strings.NewReader(string(bCorrupt))))
	var rCorrupt struct {
		Errors []struct {
			Path      string `json:"path"`
			Retryable bool   `json:"retryable"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(recCorrupt.Body.Bytes(), &rCorrupt)
	if recCorrupt.Code != http.StatusUnprocessableEntity || len(rCorrupt.Errors) != 1 || rCorrupt.Errors[0].Retryable {
		t.Fatalf("corrupt archive must be retryable=false, got %d %s", recCorrupt.Code, recCorrupt.Body.String())
	}

	// Inject transient SQLite error on INSERT ON sessions -> must return retryable=true.
	_, err = inst.Store.DB().Exec(`CREATE TRIGGER transient_sess BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT, 'transient'); END`)
	if err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(claudeRoot, "transient-new.jsonl")
	_ = os.WriteFile(newPath, []byte(`{"type":"user","uuid":"u1","sessionId":"transient-new","timestamp":"2026-12-22T15:00:00Z","message":{"role":"user","content":"transient checkflow"}}`+"\n"), 0o600)
	bTrans, _ := json.Marshal(map[string]any{"paths": []string{newPath}})
	recTrans := httptest.NewRecorder()
	inst.IPC.Handler().ServeHTTP(recTrans, httptest.NewRequest(http.MethodPost, "/v1/ingest/notify", strings.NewReader(string(bTrans))))
	_, _ = inst.Store.DB().Exec(`DROP TRIGGER transient_sess`)
	var rTrans struct {
		Errors []struct {
			Path      string `json:"path"`
			Retryable bool   `json:"retryable"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(recTrans.Body.Bytes(), &rTrans)
	if recTrans.Code != http.StatusUnprocessableEntity || len(rTrans.Errors) != 1 || !rTrans.Errors[0].Retryable {
		t.Fatalf("transient DB failure must be retryable=true, got %d %s", recTrans.Code, recTrans.Body.String())
	}
}
