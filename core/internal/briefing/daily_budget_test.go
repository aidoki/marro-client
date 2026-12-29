package briefing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/providers"
)

func TestWorkBudget(t *testing.T) {
	facts := make([]dailyFact, 500)
	for i := range facts {
		facts[i] = dailyFact{Work: fmt.Sprintf("W%d", i+1), Project: "P1", Goal: "缓存<>&\n", Claim: "test_passed", Refs: []string{fmt.Sprintf("E%d", i+1)}}
	}
	facts[497].Groups = []string{"G1"}
	facts[498].Project = "P2"
	facts[499].Claim = "test_failed"
	p := Prompt{Prefix: "开始", Text: strings.Repeat("甲", 900), Suffix: "结束"}
	prompt, omitted := renderDaily(p, facts, fallbackBudget())
	var sent []dailyFact
	if len(prompt) > 32<<10 || json.Unmarshal([]byte(strings.TrimPrefix(prompt, p.Prefix+p.Text+p.Suffix+"\n")), &sent) != nil || len(sent) <= 60 || omitted == 0 || len(sent)+omitted != len(facts) {
		t.Fatalf("bytes=%d sent=%d omitted=%d", len(prompt), len(sent), omitted)
	}
	for i, n := range []int{498, 499, 500} {
		if sent[len(sent)-3+i].Work != fmt.Sprintf("W%d", n) {
			t.Fatalf("lost W%d", n)
		}
	}
}

func TestWorkBudgetPreservesReferences(t *testing.T) {
	facts := []dailyFact{
		{Work: "W1", Project: "P1", projectName: "missing", Claim: "test_failed", Refs: []string{"E1"}, Actions: []string{strings.Repeat("<", 6000)}},
		{Work: "W2", Project: "P2", Claim: "test_passed", Refs: []string{"E2"}},
		{Work: "W3", Project: "P2", Groups: []string{"G1"}, groupNames: []string{"local group"}, Claim: "test_passed", Refs: []string{"E3"}, Actions: []string{strings.Repeat("&", 6000)}},
	}
	prompt, omitted := renderDaily(Prompt{}, facts, fallbackBudget())
	if omitted != 2 || !strings.Contains(prompt, `"work":"W2"`) {
		t.Fatalf("omitted=%d", omitted)
	}
	out := compileDaily(`[{"section":"progress","work":"W1","claim":"test_failed","text":"冒用测试失败","refs":["E1"]},{"section":"progress","work":"W2","claim":"test_passed","text":"缓存测试通过。","refs":["E2"]}]`, facts)
	if out.accepted != 1 || strings.Contains(out.body, "冒用") || !strings.Contains(out.body, "missing") || !strings.Contains(out.body, "缓存测试通过。 [2]") || !strings.Contains(out.body, "local group") || !strings.Contains(out.body, "[3]") {
		t.Fatal(out)
	}
}

func TestWorkBudgetOversizePrompt(t *testing.T) {
	g, home := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "one", "/project", start, request("检查"), result("1 failed"))
	if err := g.SaveReportPrompt("weekly", strings.Repeat("甲", 12000)); err != nil {
		t.Fatal(err)
	}
	row, err := g.Summarize(t.Context(), "weekly", start, start+60000)
	if err != nil {
		t.Fatal(err)
	}
	if row.BodySource != "local" || row.FallbackReason != "prompt_budget" || row.OmittedCount != 1 || !strings.Contains(row.Markdown, "[1]") {
		t.Fatal(row)
	}
	if _, err := os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
		t.Fatal("unexpected CLI invocation", err)
	}
}

func TestWorkBudgetHonorsScheduledLimitAcrossBatches(t *testing.T) {
	g, home := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	for i := range 8 {
		seedReview(t, g, fmt.Sprint(i), "/project", start+int64(i)*4000, request("检查缓存"), result("1 passed"))
	}
	p, err := g.ReportPrompt("daily")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.SaveReportPrompt("daily", strings.Repeat("a", unknownPromptBytes-len(p.Prefix)-len(p.Suffix)-500)); err != nil {
		t.Fatal(err)
	}
	dailyReply(t, home, `[{"section":"progress","work":"W1","claim":"test_passed","refs":["E1"],"text":"缓存测试通过。"}]`)
	cfg := g.schedule()
	limit := 1
	cfg.DailyLimit = &limit
	data, _ := json.Marshal(cfg)
	if err = os.WriteFile(g.SchedulePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	row, err := g.summarizeWindow(t.Context(), "daily", start, start+60000, at(21, 18, 0), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Messages []struct{ Content string } }
	if json.Unmarshal(b, &req) != nil || len(req.Messages) != 1 {
		t.Fatal("expected one call")
	}
	n := strings.Count(req.Messages[0].Content, `"project":"P1"`)
	row, err = g.store.GetBriefing(t.Context(), row.ID)
	if err != nil || row == nil {
		t.Fatal("missing saved report", err)
	}
	if row.Usage.Calls != 1 || row.FallbackReason != "batch_quota" {
		t.Fatalf("usage %+v reason %s", row.Usage, row.FallbackReason)
	}
	var work []json.RawMessage
	if json.Unmarshal([]byte(row.EvidenceJSON), &work) != nil || len(work) != 8 || n == 0 || n >= 8 || row.OmittedCount != 8-n || row.WorkCoverage == nil || row.WorkCoverage.Total != 8 || row.WorkCoverage.ModelItems != n {
		t.Fatalf("evidence=%d sent=%d omitted=%d coverage=%+v", len(work), n, row.OmittedCount, row.WorkCoverage)
	}
}

func TestWorkBudgetByteBoundary(t *testing.T) {
	facts := []dailyFact{{Work: "W1", Goal: "日<\""}, {Work: "W2", Goal: "周\n"}}
	data, _ := json.Marshal(facts)
	p := Prompt{Prefix: "前", Suffix: "后"}
	p.Text = strings.Repeat("x", unknownPromptBytes-len(p.Prefix+p.Suffix+"\n")-len(data))
	prompt, omitted := renderDaily(p, facts, fallbackBudget())
	if omitted != 0 || prompt != p.Prefix+p.Text+p.Suffix+"\n"+string(data) {
		t.Fatal("exact fit failed")
	}
	p.Text += "x"
	prompt, omitted = renderDaily(p, facts, fallbackBudget())
	if omitted != 1 || len(prompt) > unknownPromptBytes || !facts[1].unsent {
		t.Fatal("one byte over budget")
	}
}

func TestModelContextBudget(t *testing.T) {
	small := contextBudget(providers.AgentModel{ContextWindow: 4096})
	large := contextBudget(providers.AgentModel{ContextWindow: 1000000, MaxTokens: 384000})
	if small.tokens >= 4096 || large.tokens < 900000 || large.tokens >= 1000000 {
		t.Fatal(small, large)
	}
	limited := contextBudget(providers.AgentModel{ContextWindow: 1000000, MaxInput: 4096})
	if limited.tokens > 4096 {
		t.Fatal("ignored model input cap")
	}
	facts := make([]dailyFact, 500)
	for i := range facts {
		facts[i] = dailyFact{Work: fmt.Sprint(i), Goal: "验证 JSON 转义 \" & 界面 🚀", Project: "P1"}
	}
	prompt, omitted := renderDaily(Prompt{}, facts, small)
	if omitted == 0 || omitted == len(facts) || !small.take(prompt) {
		t.Fatalf("small window: omitted %d", omitted)
	}
	prompt, omitted = renderDaily(Prompt{}, facts, large)
	if omitted != 0 || len(prompt) <= unknownPromptBytes || !large.take(prompt) {
		t.Fatalf("large window: omitted %d", omitted)
	}
	before := limited
	if limited.take(strings.Repeat("数据", 5000)) || limited != before || !limited.take("短项") {
		t.Fatal("a rejected item consumed the budget")
	}
}
