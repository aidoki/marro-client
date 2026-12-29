package briefing

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
)

func (g *Generator) dailyInputs(ctx context.Context, start, end int64, tasks []index.TaskRow) ([]index.TaskRow, error) {
	_, excluded, err := g.groupSettings()
	if err != nil {
		return nil, err
	}
	events, err := g.scanWork(ctx, start, end, excluded)
	if err != nil {
		return nil, err
	}
	return reduceWork(events, tasks, excluded)
}

func TestDailyInputsEvidence(t *testing.T) {
	edit := index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Edit", FilePath: "/repo/private.go"}
	for _, tc := range []struct {
		name    string
		records []index.RecordRow
		want    string
		refs    int
	}{
		{"recovered", []index.RecordRow{result("FAIL\tcache\n1 failed"), result("ok  cache\n1 passed")}, "test_recovered", 2},
		{"edited_after_pass", []index.RecordRow{result("ok  cache\n1 passed"), edit}, "needs_retest", 2},
		{"transient_error", []index.RecordRow{result("exit status 1"), result("error: retry"), result("error: unavailable")}, "uncertain", 3},
		{"research", []index.RecordRow{{Kind: "tool_call", Role: "assistant", ToolName: "Read"}, {Kind: "message", Role: "assistant", Content: "deployed successfully"}}, "attempted", 1},
		{"proposal", []index.RecordRow{{Kind: "message", Role: "assistant", Content: "all tests passed"}}, "proposed", 1},
		{"commit", []index.RecordRow{result("[main deadbee] fix private key")}, "committed", 1},
		{"deploy", []index.RecordRow{result("deployment \"private\" successfully rolled out")}, "deployed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := scheduledGenerator(t)
			ts := at(21, 10, 0).UnixMilli()
			seedReview(t, g, "one", "/repo", ts, append([]index.RecordRow{request("检查缓存 password=private")}, tc.records...)...)
			got, err := g.dailyInputs(t.Context(), ts, ts+10000, nil)
			if err != nil || len(got) != 1 || got[0].Status != tc.want || len(proofs(got[0])) != tc.refs || strings.Contains(got[0].Title+got[0].EvidenceJSON, "private") {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestDailyInputsSameProjectParallel(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	for i, status := range []string{"FAIL\tcache\n1 failed", "ok  cache\n1 passed"} {
		seedReview(t, g, fmt.Sprint(i), "/repo", ts+int64(i*5000), request("同一个标题"), index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Edit", FilePath: "/repo/main.go"}, result(status))
	}
	got, err := g.dailyInputs(t.Context(), ts, ts+20000, nil)
	if err != nil || len(got) != 2 || got[0].Status != "test_failed" || got[1].Status != "test_passed" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestDailyInputsCrossDay(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 23, 59).UnixMilli()
	seedReview(t, g, "one", "/repo", ts, request("检查缓存"), result("FAIL\tcache\n1 failed"))
	seedReview(t, g, "two", "/repo", ts+time.Minute.Milliseconds(), request("复验缓存"), result("ok  cache\n1 passed"))
	if _, err := g.store.DB().Exec("UPDATE sessions SET parent_session_id='one' WHERE session_id='two'"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.timeline.RebuildTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := g.dailyInputs(t.Context(), ts, ts+70000, nil)
	if err != nil || len(got) != 1 || got[0].Status != "test_recovered" || len(got[0].ActivityIDs) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestDailyInputsBudget(t *testing.T) {
	g, home := scheduledGenerator(t)
	if err := os.WriteFile(g.SchedulePath, []byte(`{"CLI":"pi","excludedPaths":[{"host":"local","path":"/secret"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "one", "/repo", ts, request("检查缓存"), result("FAIL\tcache\n1 failed"))
	seedReview(t, g, "hidden", "/secret/sub", ts, request("private"), result("ok  hidden\n1 passed"))
	var tasks []index.TaskRow
	for i := range 64 {
		tasks = append(tasks, index.TaskRow{TaskID: fmt.Sprint(i), Title: fmt.Sprintf("工作 %d", i), RepoRoot: "/large", UpdatedAt: ts + int64(i)})
	}
	tasks[0].RepoRoot = "/small"
	got, err := g.dailyInputs(t.Context(), ts, ts+10000, tasks)
	if err != nil || len(got) != 65 || got[0].Status != "test_failed" {
		t.Fatalf("got %d %v", len(got), err)
	}
	for _, item := range got {
		if item.RepoRoot == "/small" {
			return
		}
	}
	t.Fatal("small project crowded out", home)
}

func TestDailyInputsEvidenceBoundaries(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "targets", "/repo", ts, request("校验搜索"), result("FAIL\tsearch\n1 failed"), result("ok  other\n1 passed"), result("1 passed"))
	got, err := g.dailyInputs(t.Context(), ts, ts+10000, nil)
	if err != nil || len(got) != 3 || got[0].Status != "test_failed" {
		t.Fatalf("%v %v", got, err)
	}
	for _, w := range got {
		if w.Status == "test_recovered" {
			t.Fatal("wrong runner target cleared failure")
		}
	}
}

func TestDailyInputsSkipQueryMissAndCancellation(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "query", "/repo", ts, request("检索缓存"), index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Grep"}, result("exit status 1"))
	seedReview(t, g, "cancel", "/repo", ts+4000, request("编译应用"), index.RecordRow{Kind: "tool_result", Role: "tool", IsError: true, Content: "the user cancelled"})
	got, err := g.dailyInputs(t.Context(), ts, ts+10000, nil)
	if err != nil || len(got) != 1 || got[0].Status != "attempted" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestDailyInputsDoNotMergeSiblingSessions(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "root", "/repo", ts, request("检查项目"), index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Read"})
	seedReview(t, g, "a", "/repo", ts+2000, request("检查缓存"), result("FAIL\tcache\n1 failed"))
	seedReview(t, g, "b", "/repo", ts+4000, request("检查缓存"), result("ok  cache\n1 passed"))
	if _, err := g.store.DB().Exec("UPDATE sessions SET parent_session_id='root' WHERE session_id IN ('a','b')"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.timeline.RebuildTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := g.dailyInputs(t.Context(), ts, ts+10000, nil)
	if err != nil || len(got) != 3 || got[0].Status != "test_failed" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestDailyInputsOnlySafeGoals(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "search", "/repo", ts, request("检查 /private 和 C:\\private\\file 登录 api_key=private"), result("ok  cache\n1 passed"))
	got, err := g.dailyInputs(t.Context(), ts, ts+2000, nil)
	if err != nil || len(got) != 1 || strings.Contains(got[0].Title, "private") {
		t.Fatal(got, err)
	}
}

func TestDailyInputsSkipUnrelatedChanges(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ts := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "one", "/repo", ts, request("测试缓存"), result("ok  example.org/app/cache\n1 passed"), index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Edit", FilePath: "/repo/ui/main.go"})
	got, err := g.dailyInputs(t.Context(), ts, ts+5000, nil)
	if err != nil || len(got) != 1 || got[0].Status != "test_passed" {
		t.Fatalf("%+v %v", got, err)
	}
}
