package briefing

import (
	"os"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestShareSummaryScope(t *testing.T) {
	g, home := scheduledGenerator(t)
	base := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "visible", "/private-project", base, request("修复搜索跳转 password=secretvalue"), index.RecordRow{Kind: "message", Role: "assistant", Content: "已修复搜索结果定位问题。"}, result("2 passed"))
	seedReview(t, g, "hidden", "/hidden", base, request("隐藏内容"), result("2 passed"))
	seedReview(t, g, "excluded", "/excluded", base, request("简报排除项"), result("2 passed"))
	if err := os.WriteFile(g.SchedulePath, []byte(`{"CLI":"pi","excludedPaths":[{"host":"local","path":"/excluded"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	seedReview(t, g, "outside", "/other", base-86400000, request("昨天内容"), result("2 passed"))
	filter := index.SessionFilter{Paths: []index.SessionDirectory{{Path: "/hidden"}}}
	for _, scope := range [][2]string{{"remote", "pi"}, {"local", "codex"}} {
		if _, err := g.ShareSummary(t.Context(), base, base+60000, scope[0], scope[1], filter); err == nil {
			t.Fatal("expected empty scope")
		}
	}
	if _, err := os.Stat(home + "/prompts"); !os.IsNotExist(err) {
		t.Fatal("model called for empty scope")
	}
	got, err := g.ShareSummary(t.Context(), base, base+60000, "local", "pi", filter)
	if err != nil || got != "fake summary" {
		t.Fatalf("%q %v", got, err)
	}
	raw, err := os.ReadFile(home + "/prompts")
	if err != nil || !strings.Contains(string(raw), "搜索跳转") || !strings.Contains(string(raw), "已修复搜索结果定位问题") {
		t.Fatalf("%s %v", raw, err)
	}
	for _, s := range []string{"private-project", "隐藏内容", "简报排除项", "昨天内容", "secretvalue", "2 passed"} {
		if strings.Contains(string(raw), s) {
			t.Fatalf("leaked %q", s)
		}
	}
}
