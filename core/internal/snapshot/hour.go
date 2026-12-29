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
    SELECT *, CASE WHEN recorded_currency IS NULL OR recorded_currency IN ('','USD')
        THEN recorded_cost END AS usd
    FROM usage_events WHERE ts > ? AND ts <= ?
)
SELECT agent, COALESCE(model,''), COALESCE(SUM(`+index.EventTokensSQL+`),0), SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM recent GROUP BY agent, model, usd IS NULL`, now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var tokens int64
	var cost *float64
	for rows.Next() {
		var agent, model string
		var count, input, output, read, write int64
		var recorded *float64
		if err := rows.Scan(&agent, &model, &count, &recorded, &input, &output, &read, &write); err != nil {
			return 0, nil, err
		}
		tokens += count
		estimated, _ := prices.estimateRowCost(agent, model, recorded, input, output, read, write)
		addCost(&cost, estimated)
	}
	return tokens, cost, rows.Err()
}

// todayHourly aggregates today's usage_events into 24 local-hour buckets (overall + per agent).
// Grouping by 15-minute UTC buckets handles all timezones and DST shifts while keeping SQL output small.
func (b *Builder) todayHourly(ctx context.Context, todayStart, todayEnd time.Time, prices priceTable) ([]HourlyPoint, map[string][]HourlyPoint, error) {
	overall := make([]HourlyPoint, 24)
	for h := 0; h < 24; h++ {
		overall[h].Hour = h
	}
	byAgent := map[string][]HourlyPoint{}
	getAgent := func(agent string) []HourlyPoint {
		if pts, ok := byAgent[agent]; ok {
			return pts
		}
		pts := make([]HourlyPoint, 24)
		for h := 0; h < 24; h++ {
			pts[h].Hour = h
		}
		byAgent[agent] = pts
		return pts
	}

	rows, err := b.store.DB().QueryContext(ctx, `
WITH today AS (
    SELECT ts, agent, COALESCE(model,'') AS model,
           CASE WHEN recorded_currency IS NULL OR recorded_currency IN ('','USD')
                THEN recorded_cost END AS usd,
           `+index.EventTokensSQL+` AS tok,
           COALESCE(input_tokens,0) AS input_tokens,
           COALESCE(output_tokens,0) AS output_tokens,
           COALESCE(cache_read_tokens,0) AS cache_read_tokens,
           COALESCE(cache_write_tokens,0) AS cache_write_tokens
    FROM usage_events WHERE ts >= ? AND ts < ?
)
SELECT ts / 900000 AS qtr, agent, model, COUNT(*), COALESCE(SUM(tok),0), SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM today GROUP BY qtr, agent, model, usd IS NULL`, todayStart.UnixMilli(), todayEnd.UnixMilli())
	if err != nil {
		return overall, byAgent, err
	}
	defer rows.Close()
	for rows.Next() {
		var qtr int64
		var agent, model string
		var events, count, input, output, read, write int64
		var recorded *float64
		if err := rows.Scan(&qtr, &agent, &model, &events, &count, &recorded, &input, &output, &read, &write); err != nil {
			return overall, byAgent, err
		}
		h := time.Unix(qtr*900, 0).In(b.loc).Hour()
		if h < 0 || h >= 24 {
			continue
		}
		estimated, _ := prices.estimateRowCost(agent, model, recorded, input, output, read, write)
		tok := count
		addTok(&overall[h].Tokens, &tok)
		addCost(&overall[h].CostUSD, estimated)
		overall[h].Events += events

		if agent != "" {
			ag := getAgent(agent)
			addTok(&ag[h].Tokens, &tok)
			addCost(&ag[h].CostUSD, estimated)
			ag[h].Events += events
		}
	}
	return overall, byAgent, rows.Err()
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
