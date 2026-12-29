package briefing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
)

// The same deterministic CLI fixture is used for the before/after comparison.
// Only synthetic input reaches the subprocess.
func dailyReply(t *testing.T, home, text string) {
	t.Helper()
	p := filepath.Join(home, "pi")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(text)
	script := strings.Replace(string(b), `"fake summary"`, strings.ReplaceAll(string(encoded), "'", "'\\''"), 1)
	if err = os.WriteFile(p, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}
func TestDailyReplay(t *testing.T) {
	for i, name := range []string{"53-events", "early-blocker", "parallel", "overnight", "retry", "clean", "research", "offline", "empty", "custom", "english", "wrong-reference"} {
		t.Run(name, func(t *testing.T) {
			g, home := scheduledGenerator(t)
			ctx := t.Context()
			start := at(i+1, 22, 0).UnixMilli()
			end := start + 4*3600000
			add := func(id, title string, delta int64, rs ...index.RecordRow) {
				seedReview(t, g, id, "/private/work", start+delta, append([]index.RecordRow{request(title)}, rs...)...)
			}
			reply := `[{"section":"progress","work":"W1","claim":"test_passed","refs":["E1"],"text":"搜索筛选的回归测试已通过。"}]`
			want := "搜索筛选"
			switch name {
			case "53-events":
				events := []index.RecordRow{result("error: signing"), result("error: signing"), result("error: signing")}
				for range 49 {
					events = append(events, index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "Read"})
				}
				add("build", "安装包签名", 1, events...)
			case "early-blocker":
				add("build", "安装包签名", 1, result("FAIL\tsign\n1 failed"))
				var many []index.RecordRow
				for n := range 63 {
					many = append(many, request(fmt.Sprintf("检查模块 %d", n)), result(fmt.Sprintf("ok  \tmod%d\n1 passed", n)))
				}
				add("later", "检查项目", 5000, many...)
				want = "安装包签名"
			case "parallel":
				add("other", "导出历史", 1, result("FAIL\texport\n1 failed"))
				want = "导出历史"
			case "overnight", "retry":
				delta := int64(5000)
				if name == "overnight" {
					delta = 3 * 3600000
				}
				add("search", "搜索筛选", delta, result("FAIL\tsearch\n1 failed"), result("ok  \tsearch\n1 passed"))
				reply = `[{"section":"progress","work":"W1","claim":"test_recovered","refs":["E1","E2"],"text":"搜索筛选测试首次失败，重试通过。"}]`
			case "research":
				add("docs", "比较缓存策略", 1, index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "Read"})
				reply = `[{"section":"progress","work":"W1","claim":"attempted","refs":["E1"],"text":"查阅了缓存策略资料，尚未验证效果。"}]`
				want = "缓存策略"
			case "offline":
				if err := g.store.UpsertHost(ctx, index.Host{HostID: "dev", Kind: "ssh", Label: "Dev", Enabled: true, Status: "offline"}); err != nil {
					t.Fatal(err)
				}
			case "empty":
				want = ""
			case "custom":
				if err := g.SaveReportPrompt("daily", "仅概括搜索回归"); err != nil {
					t.Fatal(err)
				}
			case "english":
				t.Setenv("MARRO_LANGUAGE", "en")
				reply = `[{"section":"progress","work":"W1","claim":"test_passed","refs":["E1"],"text":"Search filter regression tests passed."}]`
				want = "Search filter"
			case "wrong-reference":
				reply = `[{"section":"progress","work":"W1","claim":"deployed","refs":["E99"],"text":"已部署"}]`
			}
			if name != "empty" && name != "research" && name != "retry" && name != "overnight" && name != "early-blocker" {
				title := "搜索筛选"
				if name == "english" {
					title = "Search filter"
				}
				add("search", title, 180000, result("ok  \tsearch\n1 passed"))
			}
			dailyReply(t, home, reply)
			b, err := g.Summarize(ctx, "daily", start, end)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s %s", b.GenerationStatus, b.Markdown)
			if !strings.Contains(b.Markdown, want) || strings.Contains(b.Markdown, "已部署") {
				t.Errorf("missing %s or invented delivery", want)
			}
			data, _ := os.ReadFile(filepath.Join(home, "prompts"))
			if name == "empty" {
				if b.GenerationStatus != "empty" || len(data) != 0 {
					t.Error("empty window called model")
				}
				return
			}
			if strings.Count(string(data), "\n") != 1 || strings.Contains(string(data), "/private/") {
				t.Error("unexpected request count or path leak")
			}
			if name == "custom" && !strings.Contains(string(data), "仅概括搜索回归") {
				t.Error("lost customization")
			}
			if name == "offline" && !strings.Contains(b.CoverageJSON, "offline") {
				t.Error("lost offline host")
			}
			if name == "clean" && !strings.Contains(b.Markdown, "回归测试已通过") {
				t.Error("lost free-form summary")
			}
			if name == "wrong-reference" && b.GenerationStatus != "local" {
				t.Error("invalid response credited to model")
			}
		})
	}
}

func TestDailyAcceptsOnlyGroundedItems(t *testing.T) {
	facts := []dailyFact{
		{Work: "W1", Goal: "安装包签名", Claim: "test_failed", Refs: []string{"E1"}},
		{Work: "W2", Goal: "搜索筛选", Claim: "test_recovered", Refs: []string{"E2", "E3"}},
		{Work: "W3", Goal: "项目导出", Claim: "attempted", Refs: []string{"E4"}},
	}
	const good = `{"section":"progress","work":"W2","claim":"test_recovered","text":"搜索筛选首次测试失败，重试通过。","refs":["E2","E3"]}`
	const bad = `{"section":"followup","work":"W1","claim":"test_failed","text":"安装包已部署。","refs":["E1"]}`
	const overview = `{"section":"summary","text":"搜索筛选已通过复验，安装包签名仍待跟进。","refs":["E2","E3","E1"]}`
	const follow = `{"section":"followup","work":"W1","claim":"test_failed","text":"安装包签名测试失败。","refs":["E1"]}`
	const tip = `{"section":"suggestion","work":"W1","claim":"test_failed","text":"先核对签名步骤。","refs":["E1"]}`
	got := compileDaily("["+overview+","+good+","+follow+","+tip+"]", facts)
	if got.source != "model" || !strings.HasPrefix(got.body, "搜索筛选已通过复验") || !strings.Contains(got.body, "**建议**") || !strings.Contains(got.body, "重试通过。 [2]") {
		t.Errorf("valid summary dropped %+v", got)
	}
	got = compileDaily("["+overview+","+good+","+bad+","+tip+"]", facts)
	if got.source != "partial" || strings.Contains(got.body, "部署") || strings.Contains(got.body, "先核对") || strings.Contains(got.body, "复验") || !strings.Contains(got.body, "重试通过。 [2]") || !strings.Contains(got.body, "安装包签名") {
		t.Errorf("invalid item contaminated valid work %+v", got)
	}
	for _, wrong := range []string{
		strings.Replace(good, "搜索筛选", "项目导出", 1),
		strings.Replace(good, "重试通过", "已成功上线", 1),
		strings.Replace(good, `"E2","E3"`, `"E1"`, 1),
		strings.Replace(good, `"E2","E3"`, `"E3","E2"`, 1),
		strings.Replace(good, "test_recovered", "deployed", 1),
		strings.Replace(good, "搜索筛选首次测试失败，重试通过。", "测试通过", 1),
		`{"section":"progress","work":"W3","claim":"attempted","text":"项目导出已完成。","refs":["E4"]}`,
	} {
		if r := compileDaily("["+wrong+"]", facts); r.source != "local" {
			t.Errorf("credited unsupported claim %s", wrong)
		}
	}
}

func TestDailySummarySubsetAndNegation(t *testing.T) {
	facts := []dailyFact{
		{Work: "W1", Goal: "安装包签名", Claim: "test_failed", Refs: []string{"E1", "E2", "E3"}},
		{Work: "W2", Goal: "搜索筛选", Claim: "test_passed", Refs: []string{"E4"}},
	}
	const report = `[
	{"section":"summary","text":"安装包签名仍待跟进。","refs":["E3","E2","E1"]},
	{"section":"followup","work":"W1","claim":"test_failed","text":"安装包签名测试连续失败三次，截止时未见通过记录。","refs":["E1","E2","E3"]},
	{"section":"progress","work":"W2","claim":"test_passed","text":"搜索筛选的回归测试已通过。","refs":["E4"]}
	]`
	got := compileDaily(report, facts)
	if got.source != "model" || !strings.HasPrefix(got.body, "安装包签名仍待跟进。 [1]\n") || !strings.Contains(got.body, "未见通过记录") {
		t.Errorf("lost supported negative statement or wrong references %+v", got)
	}
	for _, wrong := range []string{"安装包签名已通过。", "搜索筛选仍待跟进。"} {
		got = compileDaily(strings.Replace(report, "安装包签名仍待跟进。", wrong, 1), facts)
		if got.source != "partial" || strings.Contains(got.body, wrong) {
			t.Errorf("unsupported summary %+v", got)
		}
	}
}

func TestDailyLocalFallbackAndPreservation(t *testing.T) {
	for _, reason := range []string{"disabled", "quota", "cli_error", "invalid_output"} {
		t.Run(reason, func(t *testing.T) {
			g, home := scheduledGenerator(t)
			ctx := t.Context()
			cfg := g.schedule()
			if reason == "disabled" {
				cfg.CLI = ""
			}
			if reason == "quota" {
				n := 0
				cfg.DailyLimit = &n
			}
			data, _ := json.Marshal(cfg)
			if err := os.WriteFile(g.SchedulePath, data, 0600); err != nil {
				t.Fatal(err)
			}
			if reason == "cli_error" {
				if err := os.WriteFile(filepath.Join(home, "fail"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if reason == "quota" {
				g.RunDue(ctx, at(21, 18, 0), func() {})
			} else if _, err := g.Summarize(ctx, "daily", at(21, 7, 0).UnixMilli(), at(21, 9, 0).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			rows, err := g.store.ListReports(ctx, "daily", 1)
			if err != nil || len(rows) != 1 || rows[0].BodySource != "local" || rows[0].GenerationStatus != "local" || rows[0].FallbackReason != reason || rows[0].Markdown == "" {
				t.Fatalf("%+v %v", rows, err)
			}
			if reason == "disabled" || reason == "quota" {
				if _, err = os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
					t.Fatal("unexpected CLI invocation")
				}
			}
		})
	}
}

func TestInvalidDailyRefreshKeepsSuccess(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	start := at(21, 11, 0).UnixMilli()
	seedReview(t, g, "search", "/app", start, request("搜索筛选"), result("1 passed"))
	p := filepath.Join(home, "pi")
	original, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	dailyReply(t, home, `[{"section":"progress","work":"W1","claim":"test_passed","refs":["E1"],"text":"搜索筛选回归测试已通过。"}]`)
	b, err := g.Summarize(ctx, "daily", start, start+5000)
	if err != nil || b.BodySource != "model" {
		t.Fatal(b, err)
	}
	if err = os.WriteFile(p, original, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Summarize(ctx, b.Kind, b.WindowStart, b.WindowEnd); err == nil {
		t.Fatal("expected invalid reply")
	}
	kept, err := g.store.GetBriefing(ctx, b.ID)
	if err != nil || kept.Markdown != b.Markdown || kept.UpdatedAt != b.UpdatedAt || kept.EvidenceJSON != b.EvidenceJSON || kept.Freshness != "failed" || kept.BodySource != "model" || kept.FallbackReason != "invalid_output" {
		t.Fatal(kept, err)
	}
}

func TestLegacyDailyUpgradeWaitsForRealEvidence(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ctx := t.Context()
	start := at(21, 10, 0).UnixMilli()
	end := start + 60000
	seedReview(t, g, "original", "/repo", start, request("搜索筛选"), result("ok  search\n1 passed"))
	old, _, err := g.prepareReportVersion(ctx, "daily", start, end, true)
	if err != nil {
		t.Fatal(err)
	}
	old.GenerationStatus, old.Markdown = "summarized", "历史正文"
	if _, err = g.saveReport(ctx, old); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if _, err := g.store.DB().ExecContext(ctx, "UPDATE briefings SET needs_check=1 WHERE id=?", old.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := g.checkReports(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := g.store.GetBriefing(ctx, old.ID)
		if err != nil || got.Freshness != want || got.Markdown != old.Markdown || got.EvidenceJSON != old.EvidenceJSON {
			t.Fatalf("unexpected legacy update, want %q, err %v", want, err)
		}
	}
	check("")
	seedReview(t, g, "later", "/repo", start+10000, request("导出"), result("FAIL export\n1 failed"))
	check("new_evidence")
}
