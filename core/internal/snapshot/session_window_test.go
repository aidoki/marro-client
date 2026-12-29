package snapshot

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestSessionWindowUsage(t *testing.T) {
	s, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	now := time.Date(2026, 12, 29, 15, 30, 0, 0, time.Local)

	insert := func(id, sid, model string, at time.Time, tokens int64, cost any) {
		t.Helper()
		_, err := s.DB().Exec(`INSERT INTO usage_events(usage_event_id, session_id, host_id, agent, model, ts, date_local, total_tokens, input_tokens, output_tokens, recorded_cost)
VALUES(?, ?, 'local', 'claude', ?, ?, ?, ?, ?, 0, ?)`,
			id, sid, model, at.UnixMilli(), at.Format(time.DateOnly), tokens, tokens, cost)
		if err != nil {
			t.Fatal(err)
		}
	}

	// s1: activity in last 1h AND earlier today AND 3 days ago.
	insert("e1", "s1", "claude-sonnet-4", now.Add(-10*time.Minute), 1000, 0.25)
	insert("e2", "s1", "claude-sonnet-4", now.Add(-2*time.Hour), 2000, 0.50)
	insert("e3", "s1", "claude-sonnet-4", now.AddDate(0, 0, -3), 4000, 1.00)
	// s2: activity only 10 days ago.
	insert("e4", "s2", "claude-sonnet-4", now.AddDate(0, 0, -10), 8000, 2.00)
	// s3: activity 40 days ago with unknown model and no recorded cost.
	insert("e5", "s3", "unknown-model", now.AddDate(0, 0, -40), 16000, nil)

	checkEntry := func(m map[string]SessionWindowUsage, sid string, wantTok int64, wantCost *float64) {
		t.Helper()
		got, ok := m[sid]
		if !ok {
			t.Fatalf("missing session %s in %+v", sid, m)
		}
		if got.Tokens == nil || *got.Tokens != wantTok {
			t.Fatalf("%s tokens = %v, want %d", sid, got.Tokens, wantTok)
		}
		if wantCost == nil {
			if got.CostUSD != nil {
				t.Fatalf("%s cost = %v, want nil", sid, *got.CostUSD)
			}
		} else if got.CostUSD == nil || math.Abs(*got.CostUSD-*wantCost) > 1e-9 {
			t.Fatalf("%s cost = %v, want %v", sid, got.CostUSD, *wantCost)
		}
	}

	f := func(v float64) *float64 { return &v }

	hour, err := b.sessionWindowUsageAt(t.Context(), "1h", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(hour) != 1 {
		t.Fatalf("1h len = %d, want 1", len(hour))
	}
	checkEntry(hour, "s1", 1000, f(0.25))

	day, err := b.sessionWindowUsageAt(t.Context(), "1d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(day) != 1 {
		t.Fatalf("1d len = %d, want 1", len(day))
	}
	checkEntry(day, "s1", 3000, f(0.75))

	week, err := b.sessionWindowUsageAt(t.Context(), "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(week) != 1 {
		t.Fatalf("7d len = %d, want 1", len(week))
	}
	checkEntry(week, "s1", 7000, f(1.75))

	month, err := b.sessionWindowUsageAt(t.Context(), "30d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(month) != 2 {
		t.Fatalf("30d len = %d, want 2", len(month))
	}
	checkEntry(month, "s1", 7000, f(1.75))
	checkEntry(month, "s2", 8000, f(2.00))

	all, err := b.sessionWindowUsageAt(t.Context(), "all", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("all len = %d, want 3", len(all))
	}
	checkEntry(all, "s1", 7000, f(1.75))
	checkEntry(all, "s2", 8000, f(2.00))
	checkEntry(all, "s3", 16000, nil)

	if _, err := b.sessionWindowUsageAt(t.Context(), "bogus", now); err == nil {
		t.Fatal("expected error for invalid window")
	}
}
