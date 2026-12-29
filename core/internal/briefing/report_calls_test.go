package briefing

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"marro/core/internal/index"
	"marro/core/internal/providers"
)

func TestLayeredReportUsage(t *testing.T) {
	for _, tc := range []string{"success", "invalid", "failed", "cross-batch"} {
		t.Run(tc, func(t *testing.T) {
			g, _ := scheduledGenerator(t)
			g.EstimateCost = func(cli, model string, in, out, read, write int64) *float64 {
				if cli != "pi" || model != "test" || in != 10 || out != 2 || read != 4 || write != 1 {
					t.Fatal("wrong pricing inputs")
				}
				n := 0.002
				return &n
			}
			facts := []dailyFact{
				{Work: "W1", Project: "P1", Goal: "缓存", Actions: []string{strings.Repeat("a", 650)}, Claim: "test_passed", Refs: []string{"E1"}},
				{Work: "W2", Project: "P2", Goal: "导出", Actions: []string{strings.Repeat("b", 650)}, Claim: "test_passed", Refs: []string{"E2"}},
			}
			budget := promptBudget{bytes: 1000}
			_, left := renderDaily(Prompt{}, facts, budget)
			if left != 1 {
				t.Fatal(left)
			}
			row := &index.BriefingRow{Usage: &index.BriefingUsage{}, OmittedCount: left, WorkCoverage: &index.WorkCoverage{Total: 2, ModelItems: 1}}
			first := `[{"section":"progress","work":"W1","claim":"test_passed","refs":["E1"],"text":"缓存测试通过。"}]`
			second := `[{"section":"progress","work":"W2","claim":"test_passed","refs":["E2"],"text":"导出测试通过。"}]`
			final := `[{"section":"summary","text":"两项测试通过。","refs":["E1","E2"]},` + first[1:len(first)-1] + "," + second[1:]
			cost := 0.001
			known := providers.Completion{Model: "test", ReportUsage: &providers.ReportUsage{TokensKnown: true, Input: 10, Output: 2, CacheRead: 4, CacheWrite: 1, CostUSD: &cost}}
			g.recordCall(row.Usage, "pi", known)
			out := layeredReport(Prompt{}, budget, facts, first, row, func(prompt string) (providers.Completion, error) {
				r := known
				if row.Usage.Calls == 1 {
					if strings.Contains(prompt, "W1") || !strings.Contains(prompt, "W2") {
						t.Fatal("wrong second batch")
					}
					r.ReportUsage = &providers.ReportUsage{TokensKnown: true, Input: 10, Output: 2, CacheRead: 4, CacheWrite: 1}
					r.Text = second
					if tc == "cross-batch" {
						r.Text = first
					}
				} else {
					if !strings.Contains(prompt, "缓存测试通过") || !strings.Contains(prompt, "导出测试通过") || strings.Contains(prompt, strings.Repeat("a", 600)) {
						t.Fatal("wrong synthesis input")
					}
					r.Text = final
					if tc == "invalid" {
						r.Text = "bad"
					}
					if tc == "failed" {
						g.recordCall(row.Usage, "pi", providers.Completion{})
						return providers.Completion{}, errors.New("failed")
					}
				}
				g.recordCall(row.Usage, "pi", r)
				return r, nil
			})
			u := row.Usage
			wantCalls, wantKnown := 3, 3
			if tc == "cross-batch" {
				wantCalls = 2
				wantKnown = 2
			}
			if tc == "failed" {
				wantKnown = 2
			}
			if row.OmittedCount != 0 || row.WorkCoverage.ModelItems != 2 || u.Calls != wantCalls || u.TokenCalls != wantKnown || u.CostCalls != wantKnown || u.EstimatedCalls != 1 || u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens != int64(wantKnown*17) || math.Abs(u.CostUSD-0.001*float64(wantKnown+1)) > 1e-10 {
				t.Fatalf("%+v", u)
			}
			if !strings.Contains(out.body, "[1]") || !strings.Contains(out.body, "[2]") || strings.Contains(out.body, "两项测试通过") != (tc == "success") || tc != "success" && out.reason != "batch_error" {
				t.Fatal(out)
			}
		})
	}
}

func TestReportUsageSurvivesReadback(t *testing.T) {
	g, home := scheduledGenerator(t)
	script, err := os.ReadFile(home + "/pi")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(script), `"stopReason":"stop"`, `"usage":{"input":123,"output":45,"cacheRead":67,"cacheWrite":8,"cost":{"total":0.00073}},"stopReason":"stop"`, 1)
	if err = os.WriteFile(home+"/pi", []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "one", "/repo", start, request("检查缓存"), result("1 passed"))
	for _, kind := range []string{"daily", "weekly", "morning", "summary"} {
		row, err := g.Summarize(t.Context(), kind, start, start+60000)
		if err != nil {
			t.Fatal(err)
		}
		want := index.BriefingUsage{Calls: 1, TokenCalls: 1, CostCalls: 1, InputTokens: 123, OutputTokens: 45, CacheReadTokens: 67, CacheWriteTokens: 8, CostUSD: 0.00073}
		if row.Usage == nil || *row.Usage != want {
			b, _ := json.Marshal(row.Usage)
			t.Fatalf("%s: %s", kind, b)
		}
	}
}
