package briefing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestProjectGroupReport(t *testing.T) {
	for _, kind := range []string{"daily", "weekly"} {
		t.Run(kind, func(t *testing.T) {
			g, home := scheduledGenerator(t)
			start := at(21, 10, 0).UnixMilli()
			ctx := t.Context()
			seedReview(t, g, "private-a", "/private/one/client", start, request("检查导出"), result("ok  export\n1 passed"))
			seedReview(t, g, "private-b", "/private/two/client", start+3000, request("检查登录"), result("ok  login\n1 passed"))
			seedReview(t, g, "private-c", "/private/secret", start+6000, request("不应出现"), result("FAIL hidden\n1 failed"))
			file := filepath.Join(home, "brief-groups.json")
			const config = `{"visibility":{"enabled":false,"paths":[{"host":"local","path":"/private/secret"}]},"groups":[{"name":"客户端巡检","rules":[{"field":"agent","value":"pi"}]},{"name":"登录组","included":["private-b"]},{"name":"已暂停","paused":true,"included":["private-b"]}]}`
			if err := os.WriteFile(file, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			dailyReply(t, home, `[{"section":"progress","work":"W1","claim":"test_passed","text":"登录测试通过。","refs":["E1"]},{"section":"progress","work":"W2","claim":"test_passed","text":"导出测试通过。","refs":["E2"]}]`)
			b, err := g.Summarize(ctx, kind, start, start+60000)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(b.Markdown)
			if b.BodySource != "model" || strings.Count(b.Markdown, "登录测试通过") != 1 || !strings.Contains(b.Markdown, "客户端巡检 / 登录组") || strings.Contains(b.Markdown, "已暂停") || !strings.Contains(b.Markdown, "client · P1") || !strings.Contains(b.Markdown, "client · P2") || strings.Contains(b.EvidenceJSON, "不应出现") {
				t.Fatal("missing groups, duplicate or hidden result")
			}
			data, err := os.ReadFile(filepath.Join(home, "prompts"))
			if err != nil {
				t.Fatal(err)
			}
			var req struct{ Messages []struct{ Content string } }
			if json.Unmarshal(data, &req) != nil || len(req.Messages) != 1 {
				t.Fatal("expected exactly one invocation")
			}
			prompt := req.Messages[0].Content
			for _, bad := range []string{"private", "client", "登录组", "客户端巡检", "不应出现"} {
				if strings.Contains(prompt, bad) {
					t.Fatalf("leaked %s", bad)
				}
			}
			if !strings.Contains(prompt, `"groups":["G1","G2"]`) || !strings.Contains(prompt, kind+"-v2") {
				t.Fatal("aliases absent")
			}
			if err := os.WriteFile(file, []byte(strings.Replace(config, "登录组", "新组", 1)), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := g.store.DB().ExecContext(ctx, "UPDATE briefings SET needs_check=1 WHERE id=?", b.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := g.checkReports(ctx); err != nil {
				t.Fatal(err)
			}
			old, err := g.store.GetBriefing(ctx, b.ID)
			if err != nil || old.Freshness != "" || old.Markdown != b.Markdown || old.EvidenceJSON != b.EvidenceJSON {
				t.Fatal("rules changed published report")
			}
			updated, err := g.Summarize(ctx, kind, start, start+60000)
			if err != nil || !strings.Contains(updated.Markdown, "新组") || strings.Contains(updated.Markdown, "登录组") {
				t.Fatal("regeneration failed to pick up renamed group")
			}
		})
	}
}

func TestScheduledReportsUseLocalMembership(t *testing.T) {
	g, home := scheduledGenerator(t)
	seedReview(t, g, "private-local", "/dev/service", at(21, 10, 0).UnixMilli(), request("回归搜索"), result("FAIL search\n1 failed"))
	err := os.WriteFile(filepath.Join(home, "brief-groups.json"), []byte(`{"groups":[{"name":"自定义组 [99]","rules":[{"field":"request","value":"回归"}]}]}`), 0600)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	g.RunDue(ctx, at(21, 19, 0), func() {})
	for _, kind := range []string{"daily", "weekly"} {
		rows, err := g.store.ListBriefings(ctx, kind, 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s missing", kind)
		}
		b := rows[0]
		if b.BodySource != "local" || !strings.Contains(b.Markdown, "service · 自定义组") || strings.Contains(b.Markdown, "[99]") {
			t.Fatalf("%s bad local fallback %s", kind, b.Markdown)
		}
		var tasks []index.TaskRow
		if json.Unmarshal([]byte(b.EvidenceJSON), &tasks) != nil || !strings.Contains(tasks[0].ReportLabel, "自定义组") {
			t.Fatal("classification not saved")
		}
	}
}

func TestGroupCoverageUsesOneLineForOverlappingGroups(t *testing.T) {
	facts := []dailyFact{
		{Work: "W1", Project: "P1", projectName: "客户端", Groups: []string{"G1"}, groupNames: []string{"回归"}, Goal: "登录", Claim: "test_passed", Refs: []string{"E1"}},
		{Work: "W2", Project: "P1", projectName: "客户端", Groups: []string{"G1", "G2", "G3"}, groupNames: []string{"回归", "发版", "构建"}, Goal: "签名", Claim: "test_passed", Refs: []string{"E2"}},
		{Work: "W3", Project: "P2", projectName: "同步", Goal: "补录", Claim: "attempted", Refs: []string{"E3"}},
	}
	got := compileDaily(`[{"section":"progress","work":"W1","claim":"test_passed","text":"登录测试通过。","refs":["E1"]}]`, facts)
	if got.source != "partial" || got.reason != "coverage" || strings.Count(got.body, "**客户端**") != 1 || strings.Count(got.body, "签名") != 1 || !strings.Contains(got.body, "发版 / 构建") || !strings.Contains(got.body, "**同步**") {
		t.Fatalf("%+v", got)
	}
}

func TestGroupFollowupNegatedRetest(t *testing.T) {
	facts := []dailyFact{{Work: "W1", Project: "P1", projectName: "Sync", groupNames: []string{"同步服务"}, Goal: "断网补录", Claim: "test_failed", Refs: []string{"E1"}}}
	got := compileDaily(`[{"section":"followup","work":"W1","claim":"test_failed","text":"断网补录测试失败，尚未见复验通过记录。","refs":["E1"]}]`, facts)
	if got.source != "model" || !strings.Contains(got.body, "Sync · 同步服务 · 断网补录测试失败") {
		t.Fatalf("%+v", got)
	}
}
