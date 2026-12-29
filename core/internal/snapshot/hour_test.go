package snapshot

import (
	"marro/core/internal/index"
	"path/filepath"
	"testing"
	"time"
)

func TestRollingHourCost(t *testing.T) {
	s, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	now := time.Date(2026, 12, 22, 0, 15, 0, 0, time.Local)
	insert := func(id, model string, delta time.Duration, cost any) {
		t.Helper()
		_, err := s.DB().Exec(`INSERT INTO usage_events(usage_event_id, session_id,host_id, agent,model,ts,date_local,total_tokens,input_tokens,output_tokens,cache_read_tokens,input_includes_cache,recorded_cost)
  VALUES(?, 'a','local','codex',?,?,?,1300000,1200000,100000,1000000,1,?)`, id, model, now.Add(delta).UnixMilli(), now.Add(delta).Format(time.DateOnly), cost)
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(events int64, want float64) {
		t.Helper()
		tokens, cost, err := b.hourUsage(t.Context(), now, *b.prices.Load())
		if err != nil || tokens != 1300000*events {
			t.Fatalf("tokens=%d err=%v", tokens, err)
		}
		if want < 0 && cost != nil || want >= 0 && (cost == nil || *cost != want) {
			t.Fatalf("cost=%v, expected %v", cost, want)
		}
	}
	check(0, -1)
	insert("old", "gpt-6.3-astra", -time.Hour, 24.0)
	insert("future", "gpt-6.3-astra", time.Second, 23.0)
	insert("unknown", "unknown", -time.Minute, nil)
	check(1, -1)
	insert("free", "gpt-6.3-astra", -time.Minute, 0)
	check(2, 0)
	insert("previous-day", "gpt-6.3-astra", -59*time.Minute, nil)
	insert("now", "gpt-6.3-astra", 0, 1.25)
	check(4, 7.25)
}
