package snapshot

import (
	"context"
	"time"

	"marro/core/internal/index"
)

// Use a rolling timestamp window across midnight. Keep recorded and unpriced
// events separate so a recorded charge never hides another event's estimate.
func (b *Builder) hourUsage(ctx context.Context, now time.Time, prices priceTable) (int64, *float64, error) {
	rows, err := b.store.DB().QueryContext(ctx, `
WITH recent AS (
    SELECT *, `+index.RecordedUSDSQL+` AS usd
    FROM usage_events WHERE ts > ? AND ts <= ?
)
SELECT agent, COALESCE(model,''), cost_multiplier, COALESCE(SUM(`+index.EventTokensSQL+`),0), SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM recent GROUP BY agent, model, cost_multiplier, usd IS NULL`, now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var tokens int64
	var cost *float64
	for rows.Next() {
		var agent, model string
		var multiplier float64
		var count, input, output, read, write int64
		var recorded *float64
		if err := rows.Scan(&agent, &model, &multiplier, &count, &recorded, &input, &output, &read, &write); err != nil {
			return 0, nil, err
		}
		tokens += count
		estimated, _ := prices.estimateRowCost(agent, model, multiplier, recorded, input, output, read, write)
		addCost(&cost, estimated)
	}
	return tokens, cost, rows.Err()
}

// AddTodayHourly uses the report date even if the request crosses midnight.
func (b *Builder) AddTodayHourly(ctx context.Context, report *UsageReport) error {
	start, err := time.ParseInLocation(time.DateOnly, report.EndDate, b.loc)
	if err != nil {
		return err
	}
	report.TodayHourly, err = b.todayHourly(ctx, start, *b.prices.Load(), report.HostFilter, report.AgentFilter, nil)
	return err
}

func emptyHours() []HourlyPoint {
	hours := make([]HourlyPoint, 24)
	for h := range hours {
		hours[h].Hour = h
	}
	return hours
}

// Group in UTC quarters before mapping to local hours to support fractional offsets and DST.
// Only the menu needs the additional breakdown by agent.
func (b *Builder) todayHourly(ctx context.Context, start time.Time, prices priceTable, hostFilter, agentFilter string, byAgent map[string][]HourlyPoint) ([]HourlyPoint, error) {
	rows, err := b.store.DB().QueryContext(ctx, `
WITH today AS (
    SELECT ts, agent, COALESCE(model,'') AS model, cost_multiplier,
           `+index.RecordedUSDSQL+` AS usd,
           `+index.EventCountSQL+` AS event_count, `+index.EventTokensSQL+` AS tok,
           COALESCE(input_tokens,0) AS input_tokens,
           COALESCE(output_tokens,0) AS output_tokens,
           COALESCE(cache_read_tokens,0) AS cache_read_tokens,
           COALESCE(cache_write_tokens,0) AS cache_write_tokens
    FROM usage_events WHERE ts >= ? AND ts < ?
      AND (? = '' OR host_id = ?) AND (? = '' OR agent = ?)
)
SELECT ts / 900000 AS qtr, agent, model, cost_multiplier, SUM(event_count), SUM(tok), SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM today GROUP BY qtr, agent, model, cost_multiplier, usd IS NULL`,
		start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli(), hostFilter, hostFilter, agentFilter, agentFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	overall := emptyHours()
	for rows.Next() {
		var qtr int64
		var agent, model string
		var multiplier float64
		var events, input, output, read, write int64
		var count *int64
		var recorded *float64
		if err := rows.Scan(&qtr, &agent, &model, &multiplier, &events, &count, &recorded, &input, &output, &read, &write); err != nil {
			return nil, err
		}
		h := time.Unix(qtr*900, 0).In(b.loc).Hour()
		estimated, _ := prices.estimateRowCost(agent, model, multiplier, recorded, input, output, read, write)
		overall[h].add(count, estimated, events)
		if byAgent != nil && agent != "" {
			if byAgent[agent] == nil {
				byAgent[agent] = emptyHours()
			}
			byAgent[agent][h].add(count, estimated, events)
		}
	}
	return overall, rows.Err()
}

func (h *HourlyPoint) add(tokens *int64, cost *float64, events int64) {
	addTok(&h.Tokens, tokens)
	addCost(&h.CostUSD, cost)
	h.Events += events
}

// AddShareActivity loads the comparison window only for short share cards.
func (b *Builder) AddShareActivity(ctx context.Context, report *UsageReport) error {
	end, err := time.ParseInLocation(time.DateOnly, report.EndDate, b.loc)
	if err != nil {
		return err
	}
	until := end.AddDate(0, 0, 1).UnixMilli()
	rows, err := b.store.DB().QueryContext(ctx, `
SELECT ts / 900000 AS quarter, COALESCE(SUM(`+index.EventTokensSQL+`),0)
FROM usage_events WHERE ts >= ? AND ts < ?
AND (? = '' OR host_id = ?) AND (? = '' OR agent = ?) GROUP BY quarter`,
		end.AddDate(0, 0, -29).UnixMilli(), until, report.HostFilter, report.HostFilter, report.AgentFilter, report.AgentFilter)
	if err != nil {
		return err
	}
	defer rows.Close()
	report.Hourly = make(map[string][24]int64)
	for rows.Next() {
		var quarter, tokens int64
		if err := rows.Scan(&quarter, &tokens); err != nil {
			return err
		}
		at := time.Unix(quarter*900, 0).In(b.loc)
		date := at.Format(time.DateOnly)
		hours := report.Hourly[date]
		hours[at.Hour()] += tokens
		report.Hourly[date] = hours
	}
	return rows.Err()
}
