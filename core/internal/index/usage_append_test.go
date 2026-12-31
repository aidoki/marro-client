package index

import (
	"reflect"
	"testing"
)

func TestAppendDailyMatchesReaggregation(t *testing.T) {
	for _, open := range []func(string) (*Store, error){Open, OpenClient} {
		testAppendDaily(t, open)
	}
}
func testAppendDaily(t *testing.T, open func(string) (*Store, error)) {
	s, err := open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err := s.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{{SessionID: "a", Agent: "codex", HostID: "local", NativeID: "a"}, {SessionID: "b", Agent: "codex", HostID: "local", NativeID: "b"}}}); err != nil {
		t.Fatal(err)
	}
	n, cache, total := int64(12), int64(3), int64(100)
	included := true
	cost := 0.25
	events := []UsageEventRow{
		{UsageEventID: "one", SessionID: "a"},
		{UsageEventID: "two", SessionID: "a", InputTokens: &n, CacheReadTokens: &cache, InputIncludesCache: &included, RecordedCost: &cost},
		{UsageEventID: "three", SessionID: "b", TotalTokens: &total, RecordedCost: &cost, RecordedCurrency: "SGD"},
		{UsageEventID: "four", SessionID: "b", ReasoningTokens: &n, OutputTokens: &n, CacheWriteTokens: &cache, RecordedCost: &cost, RecordedCurrency: "USD"},
		{UsageEventID: "five", SessionID: "a", Model: "other", InputTokens: &n},
		{UsageEventID: "six", SessionID: "a", Model: "other", CacheReadTokens: &cache},
		{UsageEventID: "seven", SessionID: "a", Model: "other", Speed: "fast", InputTokens: &n},
		{UsageEventID: "eight", SessionID: "b", Model: "other", Speed: "fast", InputTokens: &n},
		{UsageEventID: "nine", SessionID: "b", Model: "other", InputTokens: &n},
		{UsageEventID: "eight", SessionID: "b", Model: "other", Speed: "ultrafast", InputTokens: &n},
		{UsageEventID: "two", SessionID: "a", DateLocal: "2026-12-23", InputTokens: &n},
	}
	read := func() []DailyUsageRow {
		rows, err := s.ListDailyUsage(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range rows {
			rows[i].UpdatedAt = 0
		}
		return rows
	}
	for i, u := range events {
		u.Agent, u.HostID = "codex", "local"
		if u.DateLocal == "" {
			u.DateLocal = "2026-12-24"
		}
		if err := s.IngestBatch(ctx, IngestBatch{UsageEvents: []UsageEventRow{u}}); err != nil {
			t.Fatal(err)
		}
		got := read()
		tx, err := s.DB().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, date := range []string{"2026-12-23", "2026-12-24"} {
			if err := recomputeDailyUsageTx(ctx, tx, date, "local", "codex", 1); err != nil {
				tx.Rollback()
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if want := read(); !reflect.DeepEqual(got, want) {
			t.Fatalf("event %d: got %+v want %+v", i, got, want)
		}
	}
}

func TestCheckpointReplaySkipsUnchangedPrefixAndReplacesCorrections(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	event := func(id string, n int64) UsageEventRow {
		return UsageEventRow{UsageEventID: id, SessionID: "s", HostID: "local", Agent: "codex", DateLocal: "2026-12-24", TotalTokens: &n}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	replay := func(want int, events ...UsageEventRow) {
		t.Helper()
		if err := s.IngestBatch(t.Context(), IngestBatch{ReplaceUsageFor: "s", UsageEvents: events}); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListDailyUsage(t.Context(), "")
		if err != nil || len(rows) != 1 || rows[0].TotalTokens == nil || *rows[0].TotalTokens != int64(want) || rows[0].SessionCount != 1 {
			t.Fatalf("daily %+v %v", rows, err)
		}
	}
	replay(10, event("a", 10))
	exec(`CREATE TRIGGER keep_old BEFORE DELETE ON usage_events BEGIN SELECT RAISE(FAIL,'unexpected deletion'); END;
 CREATE TRIGGER keep_previous BEFORE UPDATE ON usage_events BEGIN SELECT RAISE(FAIL,'unexpected update'); END;`)
	replay(12, event("a", 10), event("b", 2))
	replay(12, event("a", 10), event("b", 2))
	exec("DROP TRIGGER keep_old; DROP TRIGGER keep_previous")
	replay(22, event("a", 20), event("b", 2))
	replay(20, event("a", 20))
}
