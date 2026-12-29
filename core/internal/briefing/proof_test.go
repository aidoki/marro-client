package briefing

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestReportIndependentTestTargets(t *testing.T) {
	g, _ := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "private-session", "/repo", start, request("修复结算"), result("FAIL\tpay\n1 failed"), result("ok  \tcache\n1 passed"))
	row, err := g.Summarize(t.Context(), "morning", start, start+6000)
	if err != nil || !strings.Contains(row.Markdown, "测试失败") || strings.Contains(row.Markdown, "重试通过") || !strings.Contains(row.EvidenceJSON, "private-session-1") {
		t.Fatalf("%+v %v", row, err)
	}
}

func TestReportKeepsEarlyBlocker(t *testing.T) {
	g, _ := scheduledGenerator(t)
	var tasks []index.TaskRow
	for i := range 63 {
		tasks = append(tasks, index.TaskRow{Title: fmt.Sprintf("task %d", i), UpdatedAt: int64(90 - i)})
	}
	tasks[62].Status = "blocked"
	got, err := g.reportInputs(t.Context(), 1, 100, tasks)
	if err != nil || len(got) != 63 || got[0].Title != "task 62" {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestVerdictCannotUseOtherTasksProof(t *testing.T) {
	tasks := []index.TaskRow{
		{Title: "结算", Status: "blocked", EvidenceJSON: `[{"record_id":"private-record","host_id":"private-host","status":"failed"}]`},
		{Title: "缓存", Status: "verified", EvidenceJSON: `[{"status":"passed"}]`},
	}
	p := Prompt{}.render(tasks)
	if strings.Contains(p, "private-") || !strings.Contains(p, "测试失败 [1]") || !strings.Contains(p, "测试通过 [2]") {
		t.Fatal(p)
	}
	const valid = "结算 测试失败 [1]\n缓存 测试通过 [2]"
	if got := checkedSummary(valid, tasks); got != valid {
		t.Fatal(got)
	}
	for _, s := range []string{"缓存 测试失败 [1]\n结算 测试通过 [2]", "结算 测试通过 [1]", "缓存 测试通过 [99]", "缓存 测试通过 [2]", "已部署 测试通过 [2]", "测试失败 [1]\n测试失败 [1]"} {
		if got := checkedSummary(s, tasks); got != "- 结算 · 测试失败 [1]\n- 缓存 · 测试通过 [2]" {
			t.Errorf("%q => %q", s, got)
		}
	}
}

func TestReportExcludesDirectoryBeforeSelection(t *testing.T) {
	g, _ := scheduledGenerator(t)
	if err := os.WriteFile(g.SchedulePath, []byte(`{"CLI":"pi","ExcludedPaths":[{"host":"local","path":"/repo"},{"host":"remote","path":"/"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	seedReview(t, g, "private", "/repo/hidden", 100, request("secret"), result("1 failed"))
	tasks := []index.TaskRow{{HostID: "local", RepoRoot: "/repo/sub", Title: "secret"}, {HostID: "remote", RepoRoot: "/foo", Title: "secret"}, {HostID: "local", RepoRoot: "/repo2", Title: "public"}}
	got, err := g.reportInputs(t.Context(), 1, 2000, tasks)
	if err != nil || len(got) != 1 || got[0].Title != "public" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestUnverifiedReportRejectsInventedProof(t *testing.T) {
	const claim = "已部署 [1]"
	if got := checkedSummary(claim, []index.TaskRow{{Title: "发布服务", Status: "done"}}); got == claim {
		t.Fatal(got)
	}
}

func TestReportIntentAndAttemptAreNotDelivery(t *testing.T) {
	g, _ := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	said := index.RecordRow{Kind: "message", Role: "assistant", Content: "Successfully deployed"}
	seedReview(t, g, "ask", "/one", start, request("发布网页"), said)
	seedReview(t, g, "try", "/two", start+5000, request("修复程序"), index.RecordRow{Kind: "tool_call", ToolName: "Edit", Role: "assistant"}, said)
	got, err := g.reportInputs(t.Context(), start, start+10000, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, task := range got {
		refs := proofs(task)
		want := map[string]string{"attempted": "try-1", "proposed": "ask-0"}[task.Status]
		if len(refs) != 1 || refs[0].Record != want || refs[0].Status != task.Status {
			t.Fatalf("%+v", task)
		}
	}
	if s := checkedSummary("已部署 [1]", got); strings.Contains(s, "已部署") {
		t.Fatal(s)
	}
}

func TestDailyReportKeepsSubjects(t *testing.T) {
	g, _ := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "build", "/repo", start, request("构建安装包"), result("error: unavailable"), result("error: retry"), result("error: exhausted"))
	seedReview(t, g, "search", "/repo", start+5000, request("搜索索引"), result("1 passed"))
	row, err := g.Summarize(t.Context(), "daily", start, start+10000)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(row.Markdown)
	for _, term := range []string{"构建安装包", "搜索索引", "[1]", "[2]"} {
		if !strings.Contains(row.Markdown, term) {
			t.Fatalf("missing %s", term)
		}
	}
	var items []index.TaskRow
	if json.Unmarshal([]byte(row.EvidenceJSON), &items) != nil || len(items) != 2 || len(proofs(items[1])) != 3 || row.BodySource != "local" {
		t.Fatalf("unexpected grouped sources %+v", row)
	}
	if strings.Count(row.Markdown, "执行异常") != 1 {
		t.Fatal("repeated errors crowded out other topics")
	}
}

func TestBareVerdictHasNoSubject(t *testing.T) {
	tasks := []index.TaskRow{{Title: "构建安装包", Status: "blocked", EvidenceJSON: `[{"status":"blocked"}]`}}
	for _, text := range []string{"- 执行异常 [1]", "模型未给引用", "- 构建安装包 执行异常 [1]"} {
		got := checkedSummary(text, tasks)
		t.Logf("%q -> %q", text, got)
		if !strings.Contains(got, "构建安装包") {
			t.Error("missing subject")
		}
	}
}
