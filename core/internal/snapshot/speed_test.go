package snapshot

import (
	"path/filepath"
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestMixedSpeedsAndRecordedCosts(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := index.OpenClient(filepath.Join(dir, "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	builder := NewBuilder(store, filepath.Join(dir, "menu.json"))
	sess := index.SessionRow{SessionID: "s", HostID: "local", NativeID: "s", Agent: "codex", Cwd: "/p", StartedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli(), Speed: "fast", Persistent: true}
	if err := store.IngestBatch(ctx, index.IngestBatch{Sessions: []index.SessionRow{sess}}); err != nil {
		t.Fatal(err)
	}
	n := int64(1_000_000)
	zero, paid := 0.0, 0.25
	for _, row := range []struct {
		id, speed string
		recorded  *float64
	}{
		{"first", "standard", nil}, {"second", "fast", nil}, {"third", "fast", &zero}, {"fourth", "fast", &paid},
	} {
		fact := index.UsageEventRow{SessionID: "s", HostID: "local", Agent: "codex", Model: "gpt-6.3-astra", UsageEventID: "s:" + row.id,
			Speed: row.speed, InputTokens: &n, TS: now.UnixMilli(), DateLocal: now.Format(time.DateOnly), RecordedCost: row.recorded}
		if err := store.IngestBatch(ctx, index.IngestBatch{UsageEvents: []index.UsageEventRow{fact}}); err != nil {
			t.Fatal(err)
		}
	}
	// One standard and one fast estimate plus two authoritative charges.
	const wantCost = 8 + 16 + 0 + 0.25
	check := func(name string, tokens *int64, cost *float64) {
		t.Helper()
		if tokens == nil || *tokens != 4*n || cost == nil || *cost != wantCost {
			t.Errorf("%s: tokens %v, cost %v", name, valOr0(tokens), cost)
		}
	}
	menu, err := builder.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check("today", menu.TodayTokens, menu.TodayCostUSD)
	check("rolling hour", menu.HourTokens, menu.HourCostUSD)
	check("week", menu.WeekTokens, menu.WeekCostUSD)
	check("month", menu.PeriodTokens, menu.PeriodCostUSD)
	report, err := builder.buildUsageReport(ctx, 1, "local", "codex", now)
	if err != nil {
		t.Fatal(err)
	}
	if err = builder.AddTodayHourly(ctx, report); err != nil {
		t.Fatal(err)
	}
	check("report", report.TotalTokens, report.TotalCostUSD)
	checkModel := func(rep *UsageReport) {
		t.Helper()
		if len(rep.Models) != 1 || rep.Models[0].Sessions != 1 || len(rep.Models[0].Modes) != 2 {
			t.Fatalf("expected one model and two speeds: %+v", rep.Models)
		}
		model := rep.Models[0]
		check("model", &model.Tokens, model.CostUSD)
		if len(rep.Projects) != 1 || rep.Projects[0].Sessions != 1 || rep.Projects[0].Project != "/p" {
			t.Fatalf("mixed speeds counted more than once: %+v", rep.Projects)
		}
		check("project", &rep.Projects[0].Tokens, rep.Projects[0].CostUSD)
		base, fast := model.Modes[0], model.Modes[1]
		if base.Speed != "base" || valOr0(base.Tokens) != n || base.CostUSD == nil || *base.CostUSD != 8 ||
			fast.Speed != "fast" || valOr0(fast.Tokens) != 3*n || fast.CostUSD == nil || *fast.CostUSD != 16.25 {
			t.Fatalf("wrong estimates or recorded amounts: %+v", model.Modes)
		}
	}
	checkModel(report)
	hour := report.TodayHourly[now.Hour()]
	check("hourly", hour.Tokens, hour.CostUSD)
	if report.TotalSessions != 1 || hour.Events != 4 || menu.LocalToday.SessionCount != 1 {
		t.Fatalf("sessions=%d, events=%d, local=%d", report.TotalSessions, hour.Events, menu.LocalToday.SessionCount)
	}
	events, err := store.SessionUsage(ctx, "s")
	if err != nil || len(events) != 4 {
		t.Fatalf("usage %+v %v", events, err)
	}
	for _, event := range events {
		if (event.EstimatedMultiplier != nil) != (event.ID == "s:second") {
			t.Errorf("wrong multiplier for %+v", event)
		}
	}
	checkWindows := func() {
		t.Helper()
		window, err := builder.SessionWindowUsage(ctx, "all")
		if err != nil {
			t.Fatal(err)
		}
		check("session", window["s"].Tokens, window["s"].CostUSD)
		if window["s"].Events != 4 {
			t.Fatalf("billed groups changed the event count: %+v", window["s"])
		}
		scope := index.SharedScope{Projects: []index.SessionDirectory{{Host: "local", Path: "/p"}}}
		local, byAgent, err := builder.LocalUsage(ctx, scope, "", "", "agent")
		if err != nil || byAgent["codex"] == nil || !local.Estimated {
			t.Fatalf("local %+v %v", local, err)
		}
		check("project", local.Tokens, local.CostUSD)
		check("agent", byAgent["codex"].Tokens, byAgent["codex"].CostUSD)
	}
	checkWindows()
	if err := store.Maintain(ctx, now.AddDate(1, 0, 0), nil); err != nil {
		t.Fatal(err)
	}
	if checks, err := store.Checks(ctx, "s"); err != nil || checks == nil {
		t.Fatalf("summary missing: %v", err)
	}
	checkWindows()
	after, err := builder.buildUsageReport(ctx, 0, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	checkModel(after)
}

// Speeds can share a price. A missing price must stay distinct from a recorded zero.
func TestModelModesAreScopedAndIndependentOfRate(t *testing.T) {
	ctx := t.Context()
	store, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	builder := NewBuilder(store, "")
	zero, paid := 0.0, 0.75
	var batch index.IngestBatch
	for _, fact := range []struct {
		id, host, agent, speed string
		age, tokens            int64
		cost                   *float64
	}{
		{"a", "local", "codex", "", 0, 10, nil},
		{"b", "local", "codex", "standard", 0, 11, nil},
		{"c", "local", "codex", "fast", 1, 20, &zero},
		{"d", "remote", "codex", "ultrafast", 0, 30, &paid},
		{"e", "local", "claude", "fast", 0, 40, &paid},
	} {
		when := now.AddDate(0, 0, -int(fact.age))
		batch.Sessions = append(batch.Sessions, index.SessionRow{SessionID: fact.id, NativeID: fact.id, HostID: fact.host, Agent: fact.agent})
		batch.UsageEvents = append(batch.UsageEvents, index.UsageEventRow{UsageEventID: fact.id + ":1",
			SessionID: fact.id, HostID: fact.host, Agent: fact.agent, Model: "no-price", Speed: fact.speed,
			TotalTokens: &fact.tokens, RecordedCost: fact.cost, TS: when.UnixMilli(), DateLocal: when.Format(time.DateOnly)})
	}
	if err := store.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	get := func(days int, host, agent string) ModelRankItem {
		t.Helper()
		r, err := builder.buildUsageReport(ctx, days, host, agent, now)
		if err != nil || len(r.Models) != 1 {
			t.Fatalf("report %v, %v", r, err)
		}
		return r.Models[0]
	}
	today := get(1, "local", "codex")
	if today.Modes != nil || today.Tokens != 21 || today.CostUSD != nil || today.Sessions != 2 {
		t.Fatalf("single speed: %+v", today)
	}
	local := get(7, "local", "codex")
	if local.Tokens != 41 || len(local.Modes) != 2 || local.Modes[0].Speed != "base" || local.Modes[0].CostUSD != nil ||
		local.Modes[1].Speed != "fast" || local.Modes[1].CostUSD == nil || *local.Modes[1].CostUSD != 0 {
		t.Fatalf("unexpected local speeds: %+v", local)
	}
	all := get(0, "", "")
	if len(all.Modes) != 3 || all.Modes[2].Speed != "ultrafast" || valOr0(all.Modes[2].Tokens) != 30 ||
		valOr0(all.Modes[1].Tokens) != 60 || all.Tokens != 111 || all.Sessions != 5 || all.CostUSD == nil || *all.CostUSD != 1.50 {
		t.Fatalf("unexpected overall speeds: %+v", all)
	}
}
