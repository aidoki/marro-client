package briefing

import (
	"encoding/json"
	"marro/core/internal/index"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportEmptyLateActivityAndInterruptedUpdate(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	start := at(21, 10, 0).UnixMilli()
	end := start + 60000
	empty, err := g.Summarize(ctx, "daily", start, end)
	if err != nil || empty.GenerationStatus != "empty" {
		t.Fatalf("%+v %v", empty, err)
	}
	dailyReply(t, home, `[{"section":"followup","work":"W1","claim":"test_failed","text":"Checkout tests failed.","refs":["E1"]}]`)
	seedReview(t, g, "one", "/app", start, request("Check checkout"), result("1 failed"))
	if _, err = g.RefreshStale(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() *index.BriefingRow {
		b, err := g.store.GetBriefing(ctx, empty.ID)
		if err != nil || b == nil {
			t.Fatalf("%+v %v", b, err)
		}
		return b
	}
	if b := read(); b.Freshness != "new_evidence" {
		t.Fatal(b)
	}
	first, err := g.Summarize(ctx, "daily", start, end)
	if err != nil || first.GenerationStatus != "summarized" || first.Freshness != "" {
		t.Fatalf("%+v %v", first, err)
	}
	pi := filepath.Join(home, "pi")
	script, err := os.ReadFile(pi)
	if err != nil {
		t.Fatal(err)
	}
	blocked := strings.Replace(string(script), `/bin/cat >> "$HOME/prompts"`, `touch_marker="$HOME/started"
echo ready > "$touch_marker"
while [ ! -e "$HOME/release" ]; do /bin/sleep 0.05; done
/bin/cat >> "$HOME/prompts"`, 1)
	if err = os.WriteFile(pi, []byte(blocked), 0700); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, e := g.Summarize(ctx, "daily", start, end); done <- e }()
	release := func() { _ = os.WriteFile(filepath.Join(home, "release"), nil, 0600) }
	defer release()
	for until := time.Now().Add(10 * time.Second); ; {
		if _, e := os.Stat(filepath.Join(home, "started")); e == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("CLI did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	seedReview(t, g, "two", "/other", start+4000, request("Validate queue"), result("1 passed"))
	if _, err = g.RefreshStale(ctx); err != nil {
		t.Fatal(err)
	}
	if b := read(); b.Freshness != "updating" || b.Markdown != first.Markdown {
		t.Fatal(b)
	}
	release()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if b := read(); b.Freshness != "new_evidence" || b.SourceRevision != first.SourceRevision {
		t.Fatal(b)
	}
	if err = os.WriteFile(filepath.Join(home, "fail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Summarize(ctx, "daily", start, end); err == nil {
		t.Fatal("expected CLI failure")
	}
	if b := read(); b.Freshness != "failed" || b.Markdown != first.Markdown {
		t.Fatal(b)
	}
	if err = os.Remove(filepath.Join(home, "fail")); err != nil {
		t.Fatal(err)
	}
	if b, e := g.Summarize(ctx, "daily", start, end); e != nil || b.Freshness != "" || b.SourceRevision == first.SourceRevision {
		t.Fatalf("%+v %v", b, e)
	}
}

func TestScheduledReportLimits(t *testing.T) {
	for _, rule := range []string{`"dailyLimit":0`, `"excludedPaths":[{"host":"local","path":"/private"}]`, `"excludedPaths":[{"host":"local","path":"/"}]`} {
		t.Run(rule, func(t *testing.T) {
			g, home := scheduledGenerator(t)
			seedReview(t, g, "secret", "/private/app", at(21, 8, 0).UnixMilli(), request("sensitive"), result("1 passed"))
			raw, err := os.ReadFile(g.SchedulePath)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw[:len(raw)-1], []byte(","+rule+"}")...)
			if !json.Valid(raw) {
				t.Fatal(string(raw))
			}
			if err = os.WriteFile(g.SchedulePath, raw, 0600); err != nil {
				t.Fatal(err)
			}
			g.RunDue(t.Context(), at(21, 9, 0), func() {})
			if data, e := os.ReadFile(filepath.Join(home, "prompts")); !os.IsNotExist(e) {
				t.Fatalf("restricted request %s %v", data, e)
			}
		})
	}
}
