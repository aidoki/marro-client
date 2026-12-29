package timeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestOutcomeClassificationWordBoundariesAndMixedOutput(t *testing.T) {
	if isTestPassText("10 failed, 1 passed\nexit status 1") {
		t.Fatal("10 failed must NOT match passed")
	}
	if !isTestFailText("10 failed, 1 passed\nexit status 1") {
		t.Fatal("10 failed must match failed")
	}
	if !isTestPassText("0 failed, 12 passed\nexit status 0") {
		t.Fatal("0 failed, 12 passed should match passed")
	}
	if isTestPassText("PASS TestA\n--- FAIL: TestB\nexit status 1") {
		t.Fatal("mixed output containing FAIL must NOT match passed")
	}
}

func TestMixedOutputStaysBlockedUntilSubsequentCleanPass(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).UnixMilli()
	t2 := t1 + 5000
	t3 := t1 + 10000

	// First: mixed failing test output -> task must be blocked.
	if err := store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "codex:mixed-1", HostID: "local", Agent: "codex", NativeID: "mixed-1",
			Title: "Fix parser edge case", RepoRoot: "/work/marro", StartedAt: t1, UpdatedAt: t2,
		}},
		Records: []index.RecordRow{
			{RecordID: "codex:mixed-1|r1", SessionID: "codex:mixed-1", HostID: "local", Seq: 0, Kind: "tool_result", Role: "tool", Content: "10 failed, 1 passed\nexit status 1", TS: &t2, IsError: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(store)
	tasks, err := eng.RebuildTasks(ctx)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d err=%v", len(tasks), err)
	}
	if tasks[0].Status != "blocked" {
		t.Fatalf("expected blocked after '10 failed, 1 passed', got %q", tasks[0].Status)
	}

	// Next: clean passing retry -> status transitions to done.
	if err := store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "codex:mixed-1", HostID: "local", Agent: "codex", NativeID: "mixed-1",
			Title: "Fix parser edge case", RepoRoot: "/work/marro", StartedAt: t1, UpdatedAt: t3,
		}},
		Records: []index.RecordRow{
			{RecordID: "codex:mixed-1|r2", SessionID: "codex:mixed-1", HostID: "local", Seq: 1, Kind: "tool_result", Role: "tool", Content: "0 failed, 11 passed\nexit status 0", TS: &t3},
		},
	}); err != nil {
		t.Fatal(err)
	}

	tasks2, err := eng.RebuildTasks(ctx)
	if err != nil || len(tasks2) != 1 || tasks2[0].Status != "done" {
		t.Fatalf("expected done after clean pass, got %+v err=%v", tasks2, err)
	}
	if !strings.Contains(tasks2[0].EvidenceJSON, `"final_test":"passed"`) {
		t.Fatalf("expected final_test passed in evidence: %s", tasks2[0].EvidenceJSON)
	}
}

// Recheck #4: Unrelated shell command exiting 0 (e.g. git status) must NEVER override an earlier test failure.
func TestUnrelatedCommandExitZeroDoesNotOverrideTestFailure(t *testing.T) {
	ev := extractEvidence([]index.RecordRow{
		{Kind: "tool_result", Content: "10 failed\nexit status 1"},
		{Kind: "tool_result", Content: "git status\nexit status 0"},
	})
	if ev.FinalTest != "failed" {
		t.Fatalf("expected FinalTest='failed' after unrelated git status exit 0, got %q", ev.FinalTest)
	}
	if len(ev.Tests) != 1 {
		t.Fatalf("expected git status not recorded as test evidence, got %+v", ev.Tests)
	}
}

// M2 Recheck Spec #2: Interrupted task write after activities commit must persist dirty generation
// and recover cleanly on retry AND across DB close/reopen (process restart).
func TestInterruptedTaskRefreshAndRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db")
	store, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).UnixMilli()
	t2 := t1 + 5000
	t3 := t1 + 10000

	if err := store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "codex:mixed-1", HostID: "local", Agent: "codex", NativeID: "mixed-1",
			Title: "Fix parser edge case", RepoRoot: "/work/marro", StartedAt: t1, UpdatedAt: t2,
		}},
		Records: []index.RecordRow{
			{RecordID: "codex:mixed-1|r1", SessionID: "codex:mixed-1", HostID: "local", Seq: 0, Kind: "tool_result", Role: "tool", Content: "10 failed, 1 passed\nexit status 1", TS: &t2, IsError: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(store)
	tasks, err := eng.RebuildTasksIfNeeded(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "blocked" {
		t.Fatalf("expected initial blocked task, got %+v err=%v", tasks, err)
	}

	// Passing retry ingested, but task table commit fails after activities already committed.
	if err := store.IngestBatch(ctx, index.IngestBatch{
		Sessions: []index.SessionRow{{
			SessionID: "codex:mixed-1", HostID: "local", Agent: "codex", NativeID: "mixed-1",
			Title: "Fix parser edge case", RepoRoot: "/work/marro", StartedAt: t1, UpdatedAt: t3,
		}},
		Records: []index.RecordRow{
			{RecordID: "codex:mixed-1|r2", SessionID: "codex:mixed-1", HostID: "local", Seq: 1, Kind: "tool_result", Role: "tool", Content: "0 failed, 11 passed\nexit status 0", TS: &t3},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := store.DB().Exec("CREATE TRIGGER fail_task BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, 'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RebuildTasksIfNeeded(ctx); err == nil {
		t.Fatal("expected refresh failure while trigger active")
	}
	if _, err := store.DB().Exec("DROP TRIGGER fail_task"); err != nil {
		t.Fatal(err)
	}

	// Simulate full process restart: close DB and reopen before recovering.
	_ = store.Close()
	store2, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()

	eng2 := NewEngine(store2)
	if _, err := eng2.RebuildTasksIfNeeded(ctx); err != nil {
		t.Fatalf("recovery RebuildTasksIfNeeded failed: %v", err)
	}
	got, err := eng2.ListTasks(ctx, 0, 0, "")
	if err != nil || len(got) != 1 || got[0].Status != "done" || !strings.Contains(got[0].EvidenceJSON, "passed") {
		t.Fatalf("expected done with passed evidence after restart recovery, got %+v err=%v", got, err)
	}
}

func TestRebuildWritesOnlyChangedTasksAndPreservesLinkOrder(t *testing.T) {
	store, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	db := store.DB()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO activities(activity_id,session_id,host_id,started_at,updated_at,start_seq,end_seq)
 VALUES ('a','s1','local',1,2,0,1),('b','s2','local',3,4,0,1),('c','s3','local',5,6,0,1)`)
	e := NewEngine(store)
	rebuild := func() {
		t.Helper()
		if _, err := e.RebuildTasksIfNeeded(ctx); err != nil {
			t.Fatal(err)
		}
	}
	changes := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rebuild()
	before := changes()
	if _, err := e.RebuildTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if changes() != before {
		t.Fatal("identical rebuild wrote rows")
	}
	exec("UPDATE activities SET updated_at=7 WHERE activity_id='c'")
	before = changes()
	if _, err := e.RebuildTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if n := changes() - before; n != 1 {
		t.Fatalf("single timestamp change wrote %d rows, want 1", n)
	}
	// Move an older activity into an existing task. Its link must precede b.
	if err := store.SetTaskOverride(ctx, "a", "task:b"); err != nil {
		t.Fatal(err)
	}
	rebuild()
	tasks, err := e.ListTasks(ctx, 0, 0, "")
	if err != nil || len(tasks) != 2 || tasks[1].TaskID != "task:b" || strings.Join(tasks[1].ActivityIDs, ",") != "a,b" {
		t.Fatalf("unexpected tasks after regroup: %+v, %v", tasks, err)
	}
	if err := store.SetTaskOverride(ctx, "b", "task:b"); err != nil {
		t.Fatal(err)
	}
	rebuild()
	var by string
	if err := db.QueryRow("SELECT assigned_by FROM task_activities WHERE activity_id='b'").Scan(&by); err != nil || by != "manual" {
		t.Fatalf("assignment=%q err=%v", by, err)
	}
	exec("DELETE FROM activities")
	if _, err := e.RebuildTasks(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM task_activities)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale rows=%d err=%v", n, err)
	}
}
