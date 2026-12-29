package snapshot

import (
	"context"
	"fmt"
	"time"

	"marro/core/internal/index"
)

// SessionWindowUsage aggregates tokens and USD cost for one session within a selected time window.
type SessionWindowUsage struct {
	Tokens  *int64   `json:"tokens,omitempty"`
	CostUSD *float64 `json:"cost_usd,omitempty"`
	Events  int64    `json:"events"`
}

// SessionWindowUsage aggregates per-session tokens and estimated/recorded USD cost
// for one of the supported windows: "1h", "1d", "7d", "30d", or "all".
func (b *Builder) SessionWindowUsage(ctx context.Context, window string) (map[string]SessionWindowUsage, error) {
	return b.sessionWindowUsageAt(ctx, window, time.Now().In(b.loc))
}

func (b *Builder) sessionWindowUsageAt(ctx context.Context, window string, now time.Time) (map[string]SessionWindowUsage, error) {
	var where string
	var args []any
	today := now.Format(time.DateOnly)
	switch window {
	case "1h":
		where = "WHERE ts > ? AND ts <= ?"
		args = []any{now.Add(-time.Hour).UnixMilli(), now.UnixMilli()}
	case "1d":
		where = "WHERE date_local = ?"
		args = []any{today}
	case "7d":
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).AddDate(0, 0, -6).Format(time.DateOnly)
		where = "WHERE date_local >= ? AND date_local <= ?"
		args = []any{start, today}
	case "30d":
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).AddDate(0, 0, -29).Format(time.DateOnly)
		where = "WHERE date_local >= ? AND date_local <= ?"
		args = []any{start, today}
	case "", "all":
		where = ""
	default:
		return nil, fmt.Errorf("invalid window: %s", window)
	}

	rows, err := b.store.DB().QueryContext(ctx, `
WITH scoped AS (
    SELECT session_id, agent, COALESCE(model,'') AS model,
           CASE WHEN recorded_currency IS NULL OR recorded_currency IN ('','USD')
                THEN recorded_cost END AS usd,
           `+index.EventTokensSQL+` AS tok,
           input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
    FROM usage_events `+where+`
)
SELECT session_id, agent, model, COUNT(*), SUM(tok), SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM scoped
GROUP BY session_id, agent, model, usd IS NULL`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	prices := b.prices.Load()
	out := map[string]SessionWindowUsage{}
	for rows.Next() {
		var sid, agent, model string
		var events, input, output, read, write int64
		var tok *int64
		var recorded *float64
		if err := rows.Scan(&sid, &agent, &model, &events, &tok, &recorded, &input, &output, &read, &write); err != nil {
			return nil, err
		}
		acc := out[sid]
		acc.Events += events
		addTok(&acc.Tokens, tok)
		estimated, _ := prices.estimateRowCost(agent, model, recorded, input, output, read, write)
		addCost(&acc.CostUSD, estimated)
		out[sid] = acc
	}
	return out, rows.Err()
}
