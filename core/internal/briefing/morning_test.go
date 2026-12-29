package briefing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
	"marro/core/internal/providers"
)

func TestMorningCoverage(t *testing.T) {
	for _, tc := range []struct {
		title    string
		count    int
		multiple bool
	}{{"short", 64, false}, {strings.Repeat("长", 160), 150, true}} {
		g, home := scheduledGenerator(t)
		ts := at(21, 8, 0).UnixMilli()
		_, err := g.store.DB().Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
 INSERT INTO tasks(task_id,title,host_id,status,started_at,updated_at,evidence_json)
 SELECT 't'||i,?||i,'local','done',?,?, '{}' FROM n`, tc.count, tc.title, ts, ts)
		if err != nil {
			t.Fatal(err)
		}
		row, err := g.Summarize(t.Context(), "morning", ts-1, ts+1)
		if err != nil {
			t.Fatal(err)
		}
		var items []index.TaskRow
		if json.Unmarshal([]byte(row.EvidenceJSON), &items) != nil || len(items) != tc.count+1 || row.OmittedCount != 0 || (row.Usage.Calls > 1) != tc.multiple {
			t.Fatalf("items=%d omitted=%d calls=%d", len(items), row.OmittedCount, row.Usage.Calls)
		}
		data, err := os.ReadFile(filepath.Join(home, "prompts"))
		if err != nil || strings.Count(string(data), tc.title) != tc.count {
			t.Fatalf("sent %d: %v", strings.Count(string(data), tc.title), err)
		}
	}
}

func TestMorningBatchesKeepGlobalProofs(t *testing.T) {
	tasks := []index.TaskRow{
		{Title: "构建" + strings.Repeat("甲", 140), Status: "verified", EvidenceJSON: `[{"status":"passed","record_id":"secret"},{"status":"passed"}]`},
		{Title: "搜索" + strings.Repeat("乙", 140), Status: "verified", EvidenceJSON: `[{"status":"passed"}]`},
	}
	budget := promptBudget{bytes: 600}
	batches := morningBatches(Prompt{}, numberTopics(tasks), budget)
	if len(batches) != 2 || !strings.Contains(batches[1].prompt, "[3]") || strings.Contains(batches[0].prompt, "secret") {
		t.Fatalf("unexpected batches: %d", len(batches))
	}
	row := &index.BriefingRow{OmittedCount: 1, Usage: &index.BriefingUsage{Calls: 1}}
	body := finishMorning(Prompt{}, budget, batches, "构建 测试通过 [1] [2]", row, func(prompt string) (providers.Completion, error) {
		row.Usage.Calls++
		if len(prompt) > budget.bytes {
			t.Fatal("oversize")
		}
		if row.Usage.Calls == 2 {
			// A citation from the first batch cannot be used in the second.
			return providers.Completion{Text: "构建 测试通过 [1] [2]"}, nil
		}
		if !strings.Contains(prompt, "搜索") || !strings.Contains(prompt, "[1] [2]") || !strings.Contains(prompt, "[3]") {
			t.Fatal(prompt)
		}
		return providers.Completion{Text: "搜索 测试通过 [3]"}, nil
	})
	if row.Usage.Calls != 3 || row.OmittedCount != 0 || body != "搜索 测试通过 [3]" {
		t.Fatalf("%s %+v", body, row)
	}
}

func TestMorningBudgetSkipsOversizeAndStopsAtQuota(t *testing.T) {
	topics := []reportTopic{{Title: strings.Repeat("a", 150)}, {Title: strings.Repeat("b", 500)}, {Title: strings.Repeat("c", 150)}}
	budget := promptBudget{bytes: 220}
	batches := morningBatches(Prompt{}, topics, budget)
	if len(batches) != 2 || batches[1].topics[0].Title != topics[2].Title {
		t.Fatal("oversize blocked later topic")
	}
	row := &index.BriefingRow{OmittedCount: 2, Usage: &index.BriefingUsage{Calls: 1}}
	body := finishMorning(Prompt{}, budget, batches, "首批", row, func(string) (providers.Completion, error) { return providers.Completion{}, errReportLimit })
	if row.OmittedCount != 2 || row.FallbackReason != "batch_quota" || body != "首批" {
		t.Fatalf("%s %+v", body, row)
	}
}

func TestMorningModelWindow(t *testing.T) {
	topics := make([]reportTopic, 200)
	for i := range topics {
		topics[i].Title = strings.Repeat("中文\"🚀", 12)
	}
	for _, size := range []int{4096, 1000000} {
		budget := contextBudget(providers.AgentModel{ContextWindow: size})
		batches := morningBatches(Prompt{Text: "晨报"}, topics, budget)
		if (len(batches) == 1) != (size == 1000000) {
			t.Fatalf("window=%d batches=%d", size, len(batches))
		}
		sent := 0
		for _, b := range batches {
			left := budget
			if !left.take(b.prompt) {
				t.Fatal("exceeded model window")
			}
			sent += len(b.topics)
		}
		if sent != len(topics) {
			t.Fatalf("sent %d", sent)
		}
	}
}

func TestMorningTaskContext(t *testing.T) {
	g, home := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "perf", "/private/marro-client", start, request("排查并降低 CPU 占用"), result("FAIL\tpay\n1 failed"))
	if _, err := g.store.DB().Exec("UPDATE sessions SET title='App 内存与资源占用评估' WHERE session_id='perf'"); err != nil {
		t.Fatal(err)
	}
	row, err := g.Summarize(t.Context(), "morning", start, start+6000)
	if err != nil {
		t.Fatal(err)
	}
	const label = "【marro-client · App 内存与资源占用评估】"
	if !strings.Contains(row.Markdown, label+"排查并降低 CPU 占用") || strings.Contains(row.Markdown, "/private") {
		t.Fatal(row.Markdown)
	}
	prompt, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil || strings.Contains(string(prompt), "资源占用评估") || strings.Contains(string(prompt), "marro-client") {
		t.Fatalf("unexpected prompt context: %v", err)
	}

	// Older snapshots can have reordered subjects, multiple proofs and missing sessions.
	tasks := []index.TaskRow{
		{RepoRoot: "/private/share", EvidenceJSON: `[{"session_id":"expired","status":"failed"},{"session_id":"expired","status":"passed"}]`},
		{RepoRoot: "/private/marro-client", EvidenceJSON: `[{"session_id":"perf","status":"proposed"}]`},
	}
	data, _ := json.Marshal(tasks)
	row.EvidenceJSON = string(data)
	row.Markdown = "确认瞬时峰值可接受 已提出，尚未验证 [3]\n- 增加分享图规格选择 · 首次失败，重试通过 [1] [2]"
	want := "- " + label + "确认瞬时峰值可接受 已提出，尚未验证 [3]\n- 【share】增加分享图规格选择 · 首次失败，重试通过 [1] [2]"
	for range 2 {
		g.RestoreSubjects(t.Context(), row)
		if row.Markdown != want || row.EvidenceJSON != string(data) {
			t.Fatal(row.Markdown)
		}
	}
}

func TestMorningRestoresMissingWorkAndPlans(t *testing.T) {
	g, _ := scheduledGenerator(t)
	var tasks []index.TaskRow
	for i, name := range []string{"查看待办 · NO_REPLY", "优化内存", "排查 CPU", "新增分享尺寸", "恢复八模型输入", "补齐驾驶评测", "回归搜索"} {
		root, session, status := "/private/client", "performance", "attempted"
		if i == 0 || i >= 4 {
			root, session = "/private/.orca/bots/research", "research"
		}
		if i == 6 {
			status = "failed"
		}
		tasks = append(tasks, index.TaskRow{Title: name, RepoRoot: root, Status: status, EvidenceJSON: `[{"session_id":"` + session + `","status":"` + status + `"}]`})
	}
	data, _ := json.Marshal(tasks)
	row := index.BriefingRow{Kind: "morning", GenerationStatus: "summarized", EvidenceJSON: string(data), Markdown: "- 查看待办 · 已尝试，尚未验证 [1]\n- 优化内存 · 已尝试，尚未验证 [2]\n- 排查 CPU · 已尝试，尚未验证 [3]\n- 新增分享尺寸 · 已尝试，尚未验证 [4]"}
	g.RestoreSubjects(t.Context(), &row)
	for _, term := range []string{"**今日建议**", "**client**", "**Orca Bot · research**", "恢复八模型输入", "补齐驾驶评测", "**待跟进**", "测试失败 [7]"} {
		if !strings.Contains(row.Markdown, term) {
			t.Fatalf("missing %s: %s", term, row.Markdown)
		}
	}
	if strings.Contains(row.Markdown, "查看待办") || strings.Contains(row.Markdown, "/private") {
		t.Fatal(row.Markdown)
	}
	first := row.Markdown
	g.RestoreSubjects(t.Context(), &row)
	if row.Markdown != first {
		t.Fatal(row.Markdown)
	}
}

func TestReportsCoverDifferentSessionsInOneProject(t *testing.T) {
	facts := []dailyFact{
		{Work: "W1", Project: "P1", Goal: "内存评估", Claim: "test_passed", Refs: []string{"E1"}, sessions: []string{"a"}},
		{Work: "W2", Project: "P1", Goal: "驾驶评测", Claim: "attempted", Refs: []string{"E2"}, sessions: []string{"b"}},
		{Work: "W3", Project: "P1", Goal: "驾驶评测", Claim: "attempted", Refs: []string{"E3"}, sessions: []string{"b"}},
	}
	got := compileDaily(`[{"section":"progress","work":"W1","claim":"test_passed","text":"内存评估测试通过。","refs":["E1"]}]`, facts)
	if strings.Count(got.body, "驾驶评测") != 1 {
		t.Fatal(got.body)
	}
}

func TestReportsDropSilentPollButKeepFailure(t *testing.T) {
	g, _ := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	silent := index.RecordRow{Kind: "message", Role: "assistant", Content: "NO_REPLY"}
	seedReview(t, g, "idle", "/private/.orca/bots/check", start, request("查看待处理建议"), index.RecordRow{Kind: "tool_call", Role: "assistant", ToolName: "Read"}, silent)
	seedReview(t, g, "failure", "/private/.orca/bots/check", start, request("回归评测"), result("FAIL\tpay\n1 failed"), silent)
	for _, kind := range []string{"morning", "daily", "weekly"} {
		row, tasks, err := g.prepareScopedReport(t.Context(), kind, start, start+10000, false, nil, true)
		if err != nil || len(tasks) != 1 || !strings.Contains(tasks[0].Title, "回归评测") {
			t.Fatalf("%s %v %+v", kind, err, tasks)
		}
		if kind != "morning" {
			facts, err := g.classifyWork(t.Context(), row, tasks, nil, nil)
			if err != nil || facts[0].projectName != "Orca Bot · check" {
				t.Fatalf("%s %v %+v", kind, err, facts)
			}
		}
	}
}

func TestMorningAcceptsMoreThanFourValidatedSubjects(t *testing.T) {
	var tasks []index.TaskRow
	var lines []string
	for i, name := range []string{"转换", "推理", "训练", "评测", "对照", "导出"} {
		tasks = append(tasks, index.TaskRow{Title: name + "操作", EvidenceJSON: `[{"status":"attempted"}]`})
		lines = append(lines, name+" 已尝试，尚未验证 ["+string(rune('1'+i))+"]")
	}
	raw := strings.Join(lines, "\n")
	got, _ := checkTopics(raw, numberTopics(tasks), len(tasks))
	if got != raw {
		t.Fatal(got)
	}
}
