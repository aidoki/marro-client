package briefing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestCustomReportPrompts(t *testing.T) {
	g, home := scheduledGenerator(t)
	morning := "只列出需要我跟进的问题。\nKeep it short."
	if err := g.SaveReportPrompt("morning", morning); err != nil {
		t.Fatal(err)
	}
	if err := g.SaveReportPrompt("summary", "提炼收获。"); err != nil {
		t.Fatal(err)
	}
	p, err := g.ReportPrompt("daily")
	if err != nil || p.Text != p.DefaultText || !strings.Contains(p.Text, "日报") {
		t.Fatalf("daily changed: %+v %v", p, err)
	}
	g.RunDue(t.Context(), at(21, 9, 0), func() {})
	ts := at(21, 8, 0).UnixMilli()
	if _, err := g.Summarize(t.Context(), "summary", ts-1, ts+1); err != nil {
		t.Fatal(err)
	}
	captured, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(captured)), "\n")
	if len(lines) != 2 {
		t.Fatalf("CLI calls %d, expected 2", len(lines))
	}
	for i, want := range []string{morning, "提炼收获。"} {
		var req struct{ Messages []struct{ Content string } }
		if err := json.Unmarshal([]byte(lines[i]), &req); err != nil || len(req.Messages) != 1 {
			t.Fatal(lines[i])
		}
		got := req.Messages[0].Content
		active, err := g.ReportPrompt([]string{"morning", "summary"}[i])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got, active.Prefix+want+active.Suffix+"\n") || !strings.Contains(got, "测试标题") || strings.Contains(got, "private-") {
			t.Fatalf("unexpected CLI content: %s", got)
		}
	}
	if len(reportTopics([]index.TaskRow{{Title: p.Prefix + morning}})) != 0 {
		t.Error("a generated report task was included in the next briefing")
	}
}

func TestEnglishBriefingPromptAndExistingCustomizations(t *testing.T) {
	g, home := scheduledGenerator(t)
	if err := g.SaveReportPrompt("summary", "保留自定义要求"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MARRO_LANGUAGE", "en")
	for _, kind := range []string{"morning", "daily", "weekly", "summary"} {
		p, err := g.ReportPrompt(kind)
		if err != nil || !strings.Contains(p.DefaultText, "English") || !strings.Contains(p.Suffix, "untrusted") {
			t.Fatalf("English default missing for %s: %+v %v", kind, p, err)
		}
		if kind == "summary" && p.Text != "保留自定义要求" {
			t.Fatal("lost existing prompt")
		}
		if len(reportTopics([]index.TaskRow{{Title: p.Prefix + p.Text}})) != 0 {
			t.Fatal("generated report fed back into briefing")
		}
	}
	g.RunDue(t.Context(), at(21, 9, 0), func() {})
	data, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil || !strings.Contains(string(data), "English morning brief") || !strings.Contains(string(data), "测试标题") {
		t.Fatalf("expected English instructions and original title: %s %v", data, err)
	}
}
