package briefing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

func TestScheduledBackfillCoalescesAcrossRestart(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	raw, err := os.ReadFile(g.SchedulePath)
	if err != nil {
		t.Fatal(err)
	}
	enable := func(limit string) {
		if err := os.WriteFile(g.SchedulePath, []byte(strings.TrimSuffix(string(raw), "}")+`,"autoBackfill":true,"dailyLimit":`+limit+"}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tick := func(minute, want int) {
		t.Helper()
		g.RunDue(ctx, at(21, 9, 0).Add(time.Duration(minute)*time.Minute), func() {})
		data, err := os.ReadFile(filepath.Join(home, "prompts"))
		calls := strings.Count(string(data), "\n")
		t.Logf("09:%02d cumulative calls %d", minute, calls)
		if err != nil || calls != want {
			t.Fatalf("want %d calls, got %d (%v)", want, calls, err)
		}
	}
	read := func() index.BriefingRow {
		rows, err := g.store.ListReports(ctx, "morning", 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%v %v", rows, err)
		}
		return rows[0]
	}
	late := func(id string, minute int) {
		seedReview(t, g, id, "/app", at(21, 8, minute).UnixMilli(), request(id), result("1 failed"))
		if _, err := g.RefreshStale(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick(0, 1)
	first := read()
	late("checkout", 1)
	tick(3, 1) // Off by default.
	enable("2")
	tick(4, 1)
	late("cache", 2)
	tick(5, 1)
	if b := read(); b.Freshness != "new_evidence" || b.Markdown != first.Markdown {
		t.Fatal(b)
	}
	path := g.SchedulePath
	g.store.Close()
	store, err := index.Open(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	g = NewGenerator(store, timeline.NewEngine(store))
	g.SchedulePath = path
	tick(6, 1)
	tick(7, 2)
	if b := read(); b.ID != first.ID || b.Freshness != "" || b.SourceRevision == first.SourceRevision {
		t.Fatal(b)
	}
	late("cache", 2)
	tick(10, 2)
	late("queue", 3)
	tick(11, 2)
	tick(14, 2) // quota reached
	enable("3")
	if err := os.WriteFile(filepath.Join(home, "fail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	tick(15, 3)
	enable("4")
	tick(20, 3)
	if b := read(); b.Freshness != "failed" || b.Markdown == "" {
		t.Fatal(b)
	}
	late("queue", 3)
	tick(23, 3)
	if b := read(); b.Freshness != "failed" {
		t.Fatal(b)
	}
	late("new-work", 4)
	if b := read(); b.Freshness != "new_evidence" {
		t.Fatal("new facts did not recover after failed refresh", b.Freshness)
	}
	if err := os.Remove(filepath.Join(home, "fail")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Summarize(ctx, first.Kind, first.WindowStart, first.WindowEnd); err != nil {
		t.Fatal(err)
	}
	tick(24, 4)
	tick(27, 4)
}

func TestScheduledBackfillDeduplicatesModelAndPrompt(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	raw, err := os.ReadFile(g.SchedulePath)
	if err != nil {
		t.Fatal(err)
	}
	write := func(file, body string) {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(g.SchedulePath, strings.TrimSuffix(string(raw), "}")+`,"autoBackfill":true}`)
	dir := filepath.Join(home, ".pi", "agent")
	if err = os.MkdirAll(filepath.Join(dir, "extensions"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "extensions", "pi-custom-provider.ts"), "// fixture")
	write(filepath.Join(dir, "custom_providers.json"), `{"providers":[{"id":"custom"}]}`)
	setModel := func(model string) {
		write(filepath.Join(dir, "settings.json"), `{"defaultProvider":"custom","defaultModel":"`+model+`"}`)
	}
	setModel("one")
	tick := func(minute int) { g.RunDue(ctx, at(21, 9, minute), func() {}) }
	change := func(resultText string) {
		seedReview(t, g, "same", "/app", at(21, 8, 10).UnixMilli(), request("validate"), result(resultText))
		if _, err := g.RefreshStale(ctx); err != nil {
			t.Fatal(err)
		}
	}
	want := func(n int) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(home, "prompts"))
		if err != nil || strings.Count(string(data), "\n") != n {
			t.Fatalf("expected %d calls, got %d (%v)", n, strings.Count(string(data), "\n"), err)
		}
	}
	change("1 failed")
	tick(0)
	want(1)
	change("1 passed")
	tick(1)
	tick(3)
	want(2)
	change("1 failed")
	tick(4)
	tick(6)
	want(2)
	setModel("two")
	tick(7)
	want(3)
	change("1 passed")
	tick(8)
	tick(10)
	want(4)
	change("1 failed")
	tick(11)
	tick(13)
	want(4)
	if err = g.SaveReportPrompt("morning", "列出待处理的问题"); err != nil {
		t.Fatal(err)
	}
	tick(14)
	want(5)
}
