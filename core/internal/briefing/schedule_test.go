package briefing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.FixedZone("SGT", 8*3600))
}

func TestScheduleBoundaries(t *testing.T) {
	// Friday 18th to Monday 21st in Singapore.
	s := Schedule{Start: "22:00", End: "06:00", WeeklyDay: 1, WeeklyTime: "10:00", Days: []int{1, 2, 3, 4, 5}}
	for _, tc := range []struct {
		kind            string
		now, start, end time.Time
	}{
		{"daily", at(19, 6, 0), at(18, 6, 0), at(19, 6, 0)},
		{"daily", at(21, 23, 0), at(18, 6, 0), at(19, 6, 0)},
		{"morning", at(21, 22, 0), at(19, 6, 0), at(21, 22, 0)},
		{"daily", at(22, 6, 0), at(19, 6, 0), at(22, 6, 0)},
		{"weekly", at(21, 9, 59), at(7, 10, 0), at(14, 10, 0)},
		{"weekly", at(21, 10, 0), at(14, 10, 0), at(21, 10, 0)},
	} {
		end := s.cutoff(tc.kind, tc.now)
		if start := s.start(tc.kind, end); !start.Equal(tc.start) || !end.Equal(tc.end) {
			t.Errorf("%s at %s got %s to %s, want %s to %s", tc.kind, tc.now, start, end, tc.start, tc.end)
		}
	}
}

func scheduledGenerator(t *testing.T) (*Generator, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	// No shell tools or real providers are resolved through the user's PATH.
	const pi = `#!/bin/sh
case "$*" in
 *"--mode rpc"*) [ ! -f "$HOME/catalog" ] || /bin/cat "$HOME/catalog"; exit 0;;
 *--help*) echo '--no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-themes --no-context-files --no-session --no-approve --offline --mode --print --model --system-prompt --append-system-prompt'; exit 0;;
esac
/bin/cat >> "$HOME/prompts"
echo >> "$HOME/prompts"
[ ! -f "$HOME/fail" ] || exit 1
echo '{"type":"message_end","message":{"role":"assistant","model":"fake","stopReason":"stop","content":[{"type":"text","text":"fake summary"}]}}'
echo '{"type":"agent_end","willRetry":false}'
echo '{"type":"agent_settled","aborted":false}'
`
	if err := os.WriteFile(filepath.Join(home, "pi"), []byte(pi), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	g := NewGenerator(store, timeline.NewEngine(store))
	g.SchedulePath = filepath.Join(home, "schedule.json")
	cfg := Schedule{Start: "09:00", End: "18:00", WeeklyTime: "19:00", WeeklyDay: 1, Days: []int{1, 2, 3, 4, 5}, CLI: "pi", EnabledAt: at(21, 8, 30).UnixMilli()}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.SchedulePath, b, 0600); err != nil {
		t.Fatal(err)
	}
	ts := at(21, 8, 0).UnixMilli()
	_, err = store.DB().Exec(`INSERT INTO tasks(task_id,title,host_id,repo_root,git_branch,status,started_at,updated_at,evidence_json)
 VALUES ('private-id','测试标题','private-host','private-root','private-branch','blocked',?,?, '{"note":"private-evidence"}')`, ts, ts)
	if err != nil {
		t.Fatal(err)
	}
	return g, home
}

func TestRunDueOnlyOnceAndMinimalPrompt(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	count := 0
	notify := func() { count++ }
	g.RunDue(ctx, at(21, 8, 59), notify)
	if count != 0 {
		t.Fatal("ran before start or backfilled pre-enable windows")
	}
	g.RunDue(ctx, at(21, 9, 0), notify)
	if count != 1 {
		t.Fatalf("morning count %d", count)
	}
	// A new generator sharing the persisted claims must not invoke Pi twice.
	restarted := NewGenerator(g.store, timeline.NewEngine(g.store))
	restarted.SchedulePath = g.SchedulePath
	restarted.RunDue(ctx, at(21, 9, 1), notify)
	restarted.RunDue(ctx, at(21, 19, 0), notify)
	restarted.RunDue(ctx, at(21, 19, 1), notify)
	if count != 3 {
		t.Fatalf("expected one notification each for morning, daily, weekly, got %d", count)
	}
	for _, kind := range []string{"morning", "daily", "weekly"} {
		rows, err := g.store.ListBriefings(ctx, kind, 2)
		if workReport(kind) {
			if err != nil || len(rows) != 1 || rows[0].GenerationStatus != "local" || rows[0].FallbackReason != "invalid_output" || !strings.Contains(rows[0].Markdown, "测试标题") {
				t.Fatalf("daily fallback: %+v %v", rows, err)
			}
			continue
		}
		if err != nil || len(rows) != 1 || rows[0].GenerationStatus != "summarized" || rows[0].Markdown != "fake summary" {
			t.Fatalf("%s: %+v %v", kind, rows, err)
		}
	}
	prompts, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(prompts)), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d CLI invocations", len(lines))
	}
	for _, line := range lines {
		var req struct{ Messages []struct{ Content string } }
		if err := json.Unmarshal([]byte(line), &req); err != nil || len(req.Messages) != 1 || strings.Contains(line, "private-") {
			t.Fatalf("unexpected prompt %s", line)
		}
		if strings.Contains(req.Messages[0].Content, "daily-v2") || strings.Contains(req.Messages[0].Content, "weekly-v2") {
			if !strings.Contains(req.Messages[0].Content, "测试标题") || !strings.Contains(req.Messages[0].Content, "unverified") {
				t.Fatal("legacy daily task lost")
			}
			continue
		}
		var facts []map[string]string
		_, payload, ok := strings.Cut(req.Messages[0].Content, "\n")
		if !ok || json.Unmarshal([]byte(payload), &facts) != nil || len(facts) != 1 || len(facts[0]) != 2 || facts[0]["Title"] != "测试标题" || facts[0]["Status"] != "blocked" {
			t.Fatalf("expected only title/status, got %s", payload)
		}
	}
}

func TestScheduleManualRetryPreservesSummary(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	fail := filepath.Join(home, "fail")
	if err := os.WriteFile(fail, nil, 0600); err != nil {
		t.Fatal(err)
	}
	now := at(21, 9, 0)
	g.RunDue(ctx, now, func() {})
	g.RunDue(ctx, now.Add(time.Minute), func() {})
	prompts, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil || strings.Count(string(prompts), "测试标题") != 1 {
		t.Fatalf("unexpected automatic retry, err %v", err)
	}
	rows, err := g.store.ListBriefings(ctx, "morning", 2)
	if err != nil || len(rows) != 1 || rows[0].GenerationStatus != "failed" {
		t.Fatalf("failed briefing: %+v %v", rows, err)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	b := rows[0]
	retry, err := g.Summarize(ctx, b.Kind, b.WindowStart, b.WindowEnd)
	if err != nil || retry.GenerationStatus != "summarized" || retry.Markdown != "fake summary" {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	if err := os.WriteFile(fail, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.store.DB().Exec("UPDATE tasks SET title='更新任务'"); err != nil {
		t.Fatal(err)
	}
	_, err = g.Summarize(ctx, b.Kind, b.WindowStart, b.WindowEnd)
	kept, readErr := g.store.GetBriefing(ctx, b.ID)
	if err == nil || readErr != nil || kept == nil || kept.Markdown != "fake summary" || kept.GenerationStatus != "summarized" {
		t.Fatalf("previous summary lost: %+v %v %v", kept, err, readErr)
	}
}

func TestScheduleNoModelCallWithoutTasks(t *testing.T) {
	g, home := scheduledGenerator(t)
	if _, err := g.store.DB().Exec("DELETE FROM tasks"); err != nil {
		t.Fatal(err)
	}
	g.RunDue(t.Context(), at(21, 19, 0), func() {})
	if _, err := os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
		t.Fatalf("empty windows should not invoke Pi: %v", err)
	}
}

func TestBriefingFiltersBeforeBudgetAndHidesLegacy(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	now := at(21, 20, 0)
	start, end := g.ManualWindow("morning", now)
	if start != at(18, 18, 0).UnixMilli() || end != at(21, 9, 0).UnixMilli()-1 {
		t.Fatalf("wrong morning %d..%d", start, end)
	}
	for _, title := range []string{"Health check. Reply with one word only: PONG, then the number 500", "[Orca: your other chats active in the last 48 h]", "GPU 空闲 5 小时巡检 run 308", "# AGENTS.md instructions", "You are working inside Orca, follow commands"} {
		_, err := g.store.DB().Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<110)
  INSERT INTO tasks(task_id,title,host_id,status,started_at,updated_at,evidence_json)
  SELECT ?||i,?||i,'remote','done',?,?, '{}' FROM n`, title, title, end-2000, end-1000)
		if err != nil {
			t.Fatal(err)
		}
	}
	// The legacy midnight-based window sorts ahead of the actual report.
	legacy, err := g.Generate(ctx, "morning", at(20, 0, 0).UnixMilli(), at(21, 23, 59).UnixMilli())
	if err != nil || strings.Contains(legacy.Markdown, "PONG") || strings.Contains(legacy.Markdown, "测试标题") {
		t.Fatalf("local overview leaked text: %v", err)
	}
	result, err := g.Summarize(ctx, "morning", start, end)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := g.store.ListReports(ctx, "morning", 1)
	if err != nil || len(rows) != 1 || rows[0].ID != result.ID || rows[0].Markdown != "fake summary" {
		t.Fatalf("wrong history: %v", err)
	}
	prompt, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil || !strings.Contains(string(prompt), "测试标题") {
		t.Fatalf("meaningful work was crowded out: %v", err)
	}
	for _, noise := range []string{"PONG", "Orca", "巡检 run", "AGENTS.md", "private-evidence"} {
		if strings.Contains(string(prompt), noise) || strings.Contains(result.EvidenceJSON, noise) {
			t.Errorf("leaked %s", noise)
		}
	}
}

func TestTopicsRespectProjectAndPreserveFailures(t *testing.T) {
	in := []index.TaskRow{
		{Title: "Fix   server", RepoRoot: "a", Status: "done", ActivityIDs: []string{"1"}},
		{Title: "fix server", RepoRoot: "a", Status: "blocked", ActivityIDs: []string{"2"}},
		{Title: "fix server", RepoRoot: "b"},
		{Title: "Health check. Reply with PONG", Status: "blocked"},
	}
	out := reportTopics(in)
	if len(out) != 3 || out[0].Status != "done" || len(out[0].ActivityIDs) != 2 || out[2].Title != "健康检查异常" {
		t.Fatalf("%+v", out)
	}
}
