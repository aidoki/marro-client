package snapshot

import (
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestStatusTotalIncludesRemoteOnceAndIsolatesLocal(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	day := time.Now().Format(time.DateOnly)
	write := func(host string, tokens int, usd float64) {
		t.Helper()
		if _, err := s.DB().Exec(`INSERT OR REPLACE INTO usage_daily
			(date, host_id, agent, model, total_tokens, estimated_cost_usd, updated_at)
			VALUES (?, ?, 'codex', 'demo', ?, ?, 1)`, day, host, tokens, usd); err != nil {
			t.Fatal(err)
		}
	}
	check := func(all, local int64, totalCost, localCost float64) {
		t.Helper()
		snap, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if *snap.TodayTokens != all || *snap.TodayCostUSD != totalCost || *snap.LocalToday.Tokens != local || *snap.LocalToday.CostUSD != localCost {
			t.Fatalf("unexpected usage %+v", snap)
		}
	}
	write("local", 100, 1)
	write("remote", 200, 2)
	check(300, 100, 3, 1)
	write("remote", 300, 3)
	check(400, 100, 4, 1)
	write("local", 150, 1.5)
	write("remote", 350, 3.5)
	check(500, 150, 5, 1.5)
	check(500, 150, 5, 1.5)
}
