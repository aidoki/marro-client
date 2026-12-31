package snapshot

import (
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestMenuBarSnapshotPrecomputes1d7d30dWindows(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().In(time.Local)
	day0 := now.Format(time.DateOnly)
	day3 := now.AddDate(0, 0, -3).Format(time.DateOnly)
	day15 := now.AddDate(0, 0, -15).Format(time.DateOnly)

	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	ts0 := todayStart.Add(time.Hour).UnixMilli()
	ts3 := todayStart.AddDate(0, 0, -3).Add(time.Hour).UnixMilli()
	ts15 := todayStart.AddDate(0, 0, -15).Add(time.Hour).UnixMilli()

	insertUsage := func(date, agent, model string, input, output int64, usd float64) {
		t.Helper()
		if _, err := s.DB().Exec(`INSERT INTO usage_daily
			(date, host_id, agent, model, input_tokens, output_tokens, total_tokens, estimated_cost_usd, session_count, updated_at)
			VALUES (?, 'local', ?, ?, ?, ?, ?, ?, 1, 1)`, date, agent, model, input, output, input+output, usd); err != nil {
			t.Fatal(err)
		}
	}
	insertSession := func(id, agent, repo string, updatedAt int64) {
		t.Helper()
		if _, err := s.DB().Exec(`INSERT INTO sessions
			(session_id, host_id, agent, native_id, title, repo_root, cwd, started_at, updated_at)
			VALUES (?, 'local', ?, ?, ?, ?, ?, ?, ?)`, id, agent, id, id, repo, repo, updatedAt, updatedAt); err != nil {
			t.Fatal(err)
		}
	}

	insertUsage(day0, "claude", "claude-sonnet", 100, 50, 1.0)
	insertUsage(day3, "claude", "claude-opus", 300, 100, 4.0)
	insertUsage(day15, "codex", "gpt-5", 1000, 200, 10.0)

	insertSession("s0", "claude", "/repo/a", ts0)
	insertSession("s3", "claude", "/repo/b", ts3)
	insertSession("s15", "codex", "/repo/c", ts15)

	b := NewBuilder(s, "")
	snap, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	w1, ok := snap.Windows["1"]
	if !ok {
		t.Fatal("missing 1d window")
	}
	if w1.Days != 1 || w1.StartDate != day0 || w1.EndDate != day0 || valOr0(w1.Tokens) != 150 || *w1.CostUSD != 1.0 || w1.Sessions != 1 || w1.Projects != 1 || w1.TopModel != "claude-sonnet" || w1.TokenBreakdown.Total != 150 {
		t.Fatalf("unexpected 1d window: %+v", w1)
	}

	w7, ok := snap.Windows["7"]
	if !ok {
		t.Fatal("missing 7d window")
	}
	if w7.Days != 7 || valOr0(w7.Tokens) != 550 || *w7.CostUSD != 5.0 || w7.Sessions != 2 || w7.Projects != 2 || w7.TopModel != "claude-opus" || w7.TokenBreakdown.Total != 550 {
		t.Fatalf("unexpected 7d window: %+v", w7)
	}

	w30, ok := snap.Windows["30"]
	if !ok {
		t.Fatal("missing 30d window")
	}
	if w30.Days != 30 || valOr0(w30.Tokens) != 1750 || *w30.CostUSD != 15.0 || w30.Sessions != 3 || w30.Projects != 3 || w30.TopModel != "gpt-5" || w30.TokenBreakdown.Total != 1750 {
		t.Fatalf("unexpected 30d window: %+v", w30)
	}

	var claude *AgentSummary
	for i := range snap.Agents {
		if snap.Agents[i].Agent == "claude" {
			claude = &snap.Agents[i]
			break
		}
	}
	if claude == nil {
		t.Fatal("missing claude agent summary")
	}
	if valOr0(claude.Windows["1"].Tokens) != 150 || claude.Windows["1"].Projects != 1 {
		t.Fatalf("unexpected claude 1d window: %+v", claude.Windows["1"])
	}
	if valOr0(claude.Windows["7"].Tokens) != 550 || claude.Windows["7"].Projects != 2 {
		t.Fatalf("unexpected claude 7d window: %+v", claude.Windows["7"])
	}
}

func TestMenuBarSnapshotPrecomputesTodayHourlyHeatmap(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().In(time.Local)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	h9 := todayStart.Add(9*time.Hour + 20*time.Minute).UnixMilli()
	h14 := todayStart.Add(14*time.Hour + 45*time.Minute).UnixMilli()
	yesterday := todayStart.Add(-2 * time.Hour).UnixMilli()

	insertEvent := func(id, agent string, ts, input, output int64, cost float64) {
		t.Helper()
		dayStr := time.UnixMilli(ts).In(time.Local).Format(time.DateOnly)
		if _, err := s.DB().Exec(`INSERT INTO usage_events
			(usage_event_id, host_id, agent, session_id, ts, date_local, model, input_tokens, output_tokens, total_tokens, recorded_cost, recorded_currency)
			VALUES (?, 'local', ?, 's1', ?, ?, 'claude-sonnet', ?, ?, ?, ?, 'USD')`,
			id, agent, ts, dayStr, input, output, input+output, cost); err != nil {
			t.Fatal(err)
		}
	}

	insertEvent("e1", "claude", h9, 100, 50, 0.5)
	insertEvent("e2", "codex", h9, 200, 100, 1.0)
	insertEvent("e3", "claude", h14, 500, 100, 2.0)
	insertEvent("e_old", "claude", yesterday, 999, 1, 9.0)

	b := NewBuilder(s, "")
	snap, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.TodayHourly) != 24 {
		t.Fatalf("expected 24 hourly buckets, got %d", len(snap.TodayHourly))
	}
	if valOr0(snap.TodayHourly[9].Tokens) != 450 || snap.TodayHourly[9].Events != 2 || *snap.TodayHourly[9].CostUSD != 1.5 {
		t.Fatalf("unexpected hour 9 bucket: %+v", snap.TodayHourly[9])
	}
	if valOr0(snap.TodayHourly[14].Tokens) != 600 || snap.TodayHourly[14].Events != 1 || *snap.TodayHourly[14].CostUSD != 2.0 {
		t.Fatalf("unexpected hour 14 bucket: %+v", snap.TodayHourly[14])
	}
	if valOr0(snap.TodayHourly[22].Tokens) != 0 || snap.TodayHourly[22].Events != 0 {
		t.Fatalf("yesterday event leaked into today: %+v", snap.TodayHourly[22])
	}
}

func TestShareActivityFiltersAndCalendarWindow(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	b.loc = time.FixedZone("UTC+0545", 5*3600+45*60)
	now := time.Date(2026, 12, 24, 0, 15, 0, 0, b.loc)
	for i, row := range []struct {
		host, agent string
		offset      int
	}{
		{"local", "codex", 0}, {"local", "codex", -29}, {"local", "codex", -30},
		{"other", "codex", 0}, {"local", "claude", 0}, {"local", "codex", 1},
	} {
		at := now.AddDate(0, 0, row.offset)
		_, err := s.DB().Exec(`INSERT INTO usage_events
			(usage_event_id,host_id,agent,session_id,ts,date_local,total_tokens)
			VALUES (?,?,?,'s',?,?,70)`, i, row.host, row.agent, at.UnixMilli(), at.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
	}
	report := UsageReport{Days: 1, EndDate: "2026-12-24", HostFilter: "local", AgentFilter: "codex"}
	if err := b.AddShareActivity(t.Context(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Hourly) != 2 || report.Hourly["2026-12-24"][0] != 70 || report.Hourly["2026-11-25"][0] != 70 {
		t.Fatalf("unexpected share activity: %v", report.Hourly)
	}
}

func TestUsageReportCalendarDaysAndAllTimeFilters(t *testing.T) {
	store, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b := NewBuilder(store, "")
	b.loc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, b.loc)
	day := func(back int) string { return now.AddDate(0, 0, -back).Format(time.DateOnly) }
	insert := func(back int, host, agent string, tokens int64) {
		t.Helper()
		if _, err := store.DB().Exec(`INSERT INTO usage_daily
			(date,host_id,agent,model,input_tokens,output_tokens,total_tokens,session_count,updated_at)
			VALUES (?,?,?,'sample',?,0,?,1,1)`, day(back), host, agent, tokens, tokens); err != nil {
			t.Fatal(err)
		}
	}
	insert(364, "local", "pi", 2500000)
	insert(200, "local", "codex", 500)
	insert(179, "local", "pi", 300)
	insert(5, "remote", "pi", 80)
	insert(0, "local", "pi", 70)
	insert(0, "remote", "pi", 10)
	insert(-1, "remote", "pi", 200)

	check := func(host, agent string, days, history, slots int, tokens, latest int64) *UsageReport {
		t.Helper()
		report, err := b.buildUsageReport(t.Context(), days, host, agent, now)
		if err != nil {
			t.Fatal(err)
		}
		if report.StartDate != day(history-1) || report.EndDate != day(0) || valOr0(report.TotalTokens) != tokens {
			t.Fatalf("wrong scope %q %q %d: %s–%s, %d tokens", host, agent, days, report.StartDate, report.EndDate, valOr0(report.TotalTokens))
		}
		if len(report.Daily) != slots || report.Days != slots {
			t.Fatalf("wrong number of days %q %q %d: got %d (%d points), want %d", host, agent, days, report.Days, len(report.Daily), slots)
		}
		if report.Daily[0].Date != day(slots-1) ||
			report.Daily[slots-1].Date != day(0) || valOr0(report.Daily[slots-1].Tokens) != latest {
			t.Fatalf("wrong daily range %q %q %d: %d days, last point %+v", host, agent, days, len(report.Daily), report.Daily[len(report.Daily)-1])
		}
		return report
	}
	for _, back := range []int{1, 0, -1} {
		date := day(back)
		midnight := time.Date(now.Year(), now.Month(), now.Day()-back, 0, 0, 0, 0, b.loc).UnixMilli()
		if _, err := store.DB().Exec(`INSERT INTO sessions
			(session_id, host_id, agent, native_id, title, repo_root, started_at, updated_at)
			VALUES (?, 'local', 'pi', ?, ?, ?, ?, ?)`, date, date, date, date, midnight, midnight); err != nil {
			t.Fatal(err)
		}
	}
	today := check("", "", 1, 1, 1, 80, 80)
	if today.TotalProjects != 1 || len(today.Projects) != 1 || today.Projects[0].Project != day(0) {
		t.Fatalf("expected only today's project, got %+v", today.Projects)
	}
	check("remote", "pi", 1, 1, 1, 10, 10)
	check("local", "codex", 1, 1, 1, 0, 0)
	check("local", "pi", 7, 7, 7, 70, 70)
	check("", "", 30, 30, 30, 160, 80)
	check("local", "pi", 0, 365, 180, 2500370, 70)
	check("remote", "pi", 0, 6, 6, 90, 10)
	if _, err = store.DB().Exec("DELETE FROM usage_daily WHERE date < ?", day(179)); err != nil {
		t.Fatal(err)
	}
	check("local", "pi", 0, 180, 180, 370, 70)
}
