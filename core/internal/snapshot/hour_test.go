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

func TestTodayHourlyLocalDayAndFilters(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	b.loc = time.FixedZone("UTC+0545", 5*3600+45*60)
	start := time.Date(2026, 12, 31, 0, 0, 0, 0, b.loc)
	add := func(id, host, agent string, offset time.Duration, tokens, cost any) {
		t.Helper()
		at := start.Add(offset)
		_, err := s.DB().Exec(`INSERT INTO usage_events
			(usage_event_id,host_id,agent,session_id,ts,date_local,total_tokens,recorded_cost)
			VALUES (?,?,?,'s',?,?,?,?)`, id, host, agent, at.UnixMilli(), at.Format(time.DateOnly), tokens, cost)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("before", "local", "pi", -time.Millisecond, 999, 5)
	add("midnight", "local", "pi", 0, 100, 1)
	add("late", "local", "pi", 59*time.Minute, 80, 0.25)
	add("other-host", "remote", "pi", 30*time.Minute, 200, 2)
	add("other-agent", "local", "codex", 30*time.Minute, 400, 4)
	add("zero", "local", "pi", time.Hour, 0, 0)
	add("missing", "local", "pi", 2*time.Hour, nil, nil)
	add("last", "local", "pi", 24*time.Hour-time.Millisecond, 15, nil)
	add("tomorrow", "local", "pi", 24*time.Hour, 999, 5)

	report := UsageReport{EndDate: start.Format(time.DateOnly), HostFilter: "local", AgentFilter: "pi"}
	if err := b.AddTodayHourly(t.Context(), &report); err != nil {
		t.Fatal(err)
	}
	hours := report.TodayHourly
	if len(hours) != 24 {
		t.Fatalf("got %d hours", len(hours))
	}
	for i, h := range hours {
		if h.Hour != i {
			t.Fatalf("hour %d at index %d", h.Hour, i)
		}
	}
	if h := hours[0]; h.Events != 2 || valOr0(h.Tokens) != 180 || h.CostUSD == nil || *h.CostUSD != 1.25 {
		t.Errorf("wrong first hour: %+v", h)
	}
	if h := hours[1]; h.Tokens == nil || *h.Tokens != 0 || h.CostUSD == nil || *h.CostUSD != 0 {
		t.Errorf("lost measured zero: %+v", h)
	}
	if h := hours[2]; h.Events != 1 || h.Tokens != nil || h.CostUSD != nil {
		t.Errorf("unknown amounts should remain unknown: %+v", h)
	}
	if h := hours[23]; h.Events != 1 || valOr0(h.Tokens) != 15 || h.CostUSD != nil {
		t.Errorf("wrong last hour: %+v", h)
	}
}

func TestTodayHourlyDaylightSaving(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	b.loc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2026-03-08", "2026-11-01"} {
		start, err := time.ParseInLocation(time.DateOnly, day, b.loc)
		if err != nil {
			t.Fatal(err)
		}
		// Include the following midnight to catch a fixed 24-hour cutoff.
		for at := start; !at.After(start.AddDate(0, 0, 1)); at = at.Add(time.Hour) {
			_, err := s.DB().Exec(`INSERT INTO usage_events
				(usage_event_id,host_id,agent,session_id,ts,date_local,total_tokens)
				VALUES (?,'local','pi','s',?,?,10)`, at.UnixMilli(), at.UnixMilli(), at.Format(time.DateOnly))
			if err != nil {
				t.Fatal(err)
			}
		}
		report := UsageReport{EndDate: day}
		if err := b.AddTodayHourly(t.Context(), &report); err != nil {
			t.Fatal(err)
		}
		for i, h := range report.TodayHourly {
			want := int64(1)
			if day == "2026-03-08" && i == 2 {
				want = 0
			}
			if day == "2026-11-01" && i == 1 {
				want = 2
			}
			if h.Events != want || valOr0(h.Tokens) != 10*want {
				t.Errorf("%s hour %d: got %+v, want %d events", day, i, h, want)
			}
		}
	}
}
