package briefing

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestWeeklyReplaysDailyFacts(t *testing.T) {
	g, home := scheduledGenerator(t)
	if err := os.WriteFile(g.SchedulePath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	day := 24 * time.Hour.Milliseconds()
	start := at(21, 18, 0).UnixMilli()
	end := start + 3*day - 1
	seedReview(t, g, "one", "/repo", start+1000, request("检查缓存"), result("FAIL\tcache\n1 failed\nraw-secret-output"))
	seedReview(t, g, "two", "/repo", start+day+1000, request("复验缓存"), result("ok  cache\n1 passed"))
	seedReview(t, g, "three", "/other", end-2000, request("整理项目文档"), result("[main deadbee] docs"))
	if _, err := g.store.DB().Exec("UPDATE sessions SET parent_session_id='one' WHERE session_id='two'"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.timeline.RebuildTasks(ctx); err != nil {
		t.Fatal(err)
	}
	direct, items, err := g.prepareReport(ctx, "weekly", start, end)
	if err != nil || len(items) != 2 || !strings.Contains(direct.EvidenceJSON, "test_recovered") {
		t.Fatalf("%v %+v", err, items)
	}
	for _, span := range [][2]int64{{start, start + day/2}, {start, start + day - 1}, {start + day, start + 2*day - 1}} {
		if _, err := g.Summarize(ctx, "daily", span[0], span[1]); err != nil {
			t.Fatal(err)
		}
	}
	var raw string
	if err := g.store.DB().QueryRow("SELECT CAST(data AS TEXT) FROM briefing_day_facts WHERE end_ms=?", start+day-1).Scan(&raw); err != nil || strings.Contains(raw, "raw-secret-output") {
		t.Fatalf("cache contains raw output or error %v", err)
	}
	check := func(reused, rebuilt int) {
		t.Helper()
		row, _, err := g.prepareReport(ctx, "weekly", start, end)
		if err != nil {
			t.Fatal(err)
		}
		c := row.WorkCoverage
		if c.ReusedDays != reused || c.RebuiltSlices != rebuilt || c.Total != 2 || direct.EvidenceJSON != row.EvidenceJSON || direct.SourceRevision != row.SourceRevision {
			t.Fatalf("coverage %+v\n%s\n%s", c, direct.EvidenceJSON, row.EvidenceJSON)
		}
	}
	check(2, 1)
	if _, err := g.store.DB().Exec("UPDATE briefing_day_facts SET data='broken' WHERE start_ms=?", start); err != nil {
		t.Fatal(err)
	}
	check(1, 2)
	if err := os.WriteFile(g.SchedulePath, []byte(`{"excludedPaths":[{"host":"local","path":"/repo"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	row, items, err := g.prepareReport(ctx, "weekly", start, end)
	if err != nil || row.WorkCoverage.ReusedDays != 0 || len(items) != 1 || items[0].RepoRoot != "/other" {
		t.Fatalf("%v %+v", err, items)
	}
	if err := os.WriteFile(g.SchedulePath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	seedReview(t, g, "late", "/other", start+day+5000, request("补录发布"), result("deployment \"api\" successfully rolled out"))
	before, _ := os.ReadFile(home + "/prompts")
	row, err = g.Summarize(ctx, "weekly", start, end)
	if err != nil || row.WorkCoverage.Total != 3 || row.WorkCoverage.ReusedDays != 0 {
		t.Fatalf("%v %+v", err, row)
	}
	after, _ := os.ReadFile(home + "/prompts")
	if string(before) != string(after) {
		t.Fatal("rebuilding gaps called a model")
	}
}

func TestWeeklyAvoidsSplittingActivity(t *testing.T) {
	g, _ := scheduledGenerator(t)
	if err := os.WriteFile(g.SchedulePath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	start := at(21, 17, 59).UnixMilli()
	seedReview(t, g, "one", "/repo", start, request("检查缓存"), result("FAIL\tcache\n1 failed"), result("ok  cache\n1 passed"))
	if _, err := g.Summarize(t.Context(), "daily", start, start+1500); err != nil {
		t.Fatal(err)
	}
	row, items, err := g.prepareReport(t.Context(), "weekly", start, start+3000)
	if err != nil || row.WorkCoverage.ReusedDays != 0 || len(items) != 1 || items[0].Status != "test_recovered" {
		t.Fatalf("%v %+v %+v", err, row, items)
	}
}

func TestWeeklySevenHundredItems(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	start := at(22, 18, 0).UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	if err := os.WriteFile(g.SchedulePath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		records := []index.RecordRow{request(fmt.Sprintf("整理缓存模块 %d", i))}
		for j := range 100 {
			records = append(records, result(fmt.Sprintf("[main %07x] change", i*100+j)))
		}
		base := start + int64(i)*day
		seedReview(t, g, fmt.Sprint(i), "/repo", base, records...)
		row, err := g.Summarize(ctx, "daily", base, base+day-1)
		if err != nil || row.WorkCoverage.Total != 100 {
			t.Fatalf("day %d: %v", i, err)
		}
	}
	if err := os.WriteFile(g.SchedulePath, []byte(`{"CLI":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	const catalog = `{"type":"response","command":"get_state","success":true,"data":{"model":{"provider":"test","id":"large"}}}
{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"provider":"test","id":"other","contextWindow":4096},{"provider":"test","id":"large","contextWindow":1000000,"maxTokens":384000}]}}
`
	if err := os.WriteFile(home+"/catalog", []byte(catalog), 0600); err != nil {
		t.Fatal(err)
	}
	dailyReply(t, home, `[{"section":"progress","work":"W1","claim":"committed","refs":["E1"],"text":"整理缓存模块 6，已提交变更。"}]`)
	row, err := g.Summarize(ctx, "weekly", start, start+7*day-1)
	if err != nil {
		t.Fatal(err)
	}
	c := row.WorkCoverage
	var items []index.TaskRow
	if row.GenerationStatus != "summarized" || json.Unmarshal([]byte(row.EvidenceJSON), &items) != nil || len(items) != 700 || c.Total != 700 || c.ReusedDays != 7 || c.RebuiltSlices != 0 || c.ModelItems != 700 || row.OmittedCount != 700-c.ModelItems {
		t.Fatalf("items=%d coverage=%+v", len(items), c)
	}
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.TaskID] = true
	}
	if len(seen) != 700 {
		t.Fatal("duplicate work items")
	}
	b, err := os.ReadFile(home + "/prompts")
	var req struct{ Messages []struct{ Content string } }
	if err != nil || json.Unmarshal(b, &req) != nil || len(req.Messages) != 1 || len(req.Messages[0].Content) <= unknownPromptBytes {
		t.Fatal("expected one bounded weekly call", err)
	}
	var sent []dailyFact
	_, data, ok := strings.Cut(req.Messages[0].Content, "\n[")
	if !ok || json.Unmarshal([]byte("["+data), &sent) != nil || len(sent) != 700 {
		t.Fatalf("weekly request has %d items", len(sent))
	}
	t.Logf("coverage=%+v prompt=%d bytes", c, len(req.Messages[0].Content))
}

func TestPreviousSelectionDoesNotTriggerBackfillOnUpgrade(t *testing.T) {
	old := &index.BriefingRow{Kind: "weekly", OmittedCount: 1}
	previous := []index.TaskRow{{TaskID: "a", Status: "test_failed"}, {TaskID: "b", Status: "committed"}}
	current := []index.TaskRow{previous[1], {TaskID: "c"}, previous[0]}
	rev := reportRevision(old, previous)
	if previousSelectionRevision(old, previous, current) != rev {
		t.Fatal("upgrade changed known facts")
	}
	current[2].Status = "test_recovered"
	if previousSelectionRevision(old, previous, current) == rev || previousSelectionRevision(old, previous, current[:2]) == rev {
		t.Fatal("missed change")
	}
}

func TestDailyFreshnessDoesNotRewriteCache(t *testing.T) {
	g, _ := scheduledGenerator(t)
	ctx := t.Context()
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "session", "/repo", start, request("检查缓存"), result("ok  cache\n1 passed"))
	row, _, err := g.prepareReport(ctx, "daily", start, start+60000)
	if err != nil {
		t.Fatal(err)
	}
	row.GenerationStatus = "local"
	if _, err = g.saveReport(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err = g.store.DB().Exec("UPDATE briefings SET needs_check=1; CREATE TRIGGER reject_cache BEFORE INSERT ON briefing_day_facts BEGIN SELECT RAISE(ABORT,'cache rewritten'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = g.checkReports(ctx); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err = g.store.DB().QueryRow("SELECT needs_check FROM briefings WHERE id=?", row.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending %d, err %v", pending, err)
	}
}
