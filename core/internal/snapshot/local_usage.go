package snapshot

import (
	"context"

	"marro/core/internal/index"
)

// LocalTotals contains sums over known values only. A missing amount differs
// from a measured zero. Coverage flags prevent subtotals looking like a bill.
type LocalTotals struct {
	Tokens        *int64   `json:"tokens,omitempty"`
	CostUSD       *float64 `json:"cost_usd,omitempty"`
	Estimated     bool     `json:"includes_estimates"`
	MissingTokens bool     `json:"missing_tokens"`
	MissingCost   bool     `json:"missing_cost"`
}

func (t *LocalTotals) add(tok *int64, cost *float64, estimated bool) {
	addTok(&t.Tokens, tok)
	addCost(&t.CostUSD, cost)
	t.MissingTokens = t.MissingTokens || tok == nil
	t.MissingCost = t.MissingCost || cost == nil
	t.Estimated = t.Estimated || estimated
}

// LocalUsage applies the project grant before summarizing. Unlike usage_daily,
// usage_events retains session identity, including after daily compaction.
func (b *Builder) LocalUsage(ctx context.Context, scope index.SharedScope, from, to, group string) (LocalTotals, map[string]*LocalTotals, error) {
	var total LocalTotals
	parts := map[string]*LocalTotals{}
	allowed, args := scope.Select()
	date := ""
	if from != "" {
		date = " AND date_local BETWEEN ? AND ?"
		args = append(args, from, to)
	}
	rows, err := b.store.DB().QueryContext(ctx, `
WITH allowed AS (`+allowed+`), scoped AS (
    SELECT a.project, u.agent, COALESCE(u.model,'') AS model,
           CASE WHEN (recorded_currency IS NULL OR recorded_currency IN ('','USD')) AND recorded_cost>=0
                THEN recorded_cost END AS usd,
           `+index.EventTokensSQL+` AS tok,
           input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
    FROM usage_events u JOIN allowed a ON u.session_id=a.session_id AND u.agent=a.agent
    WHERE u.host_id='local'`+date+`
)
SELECT project,agent,model,SUM(tok),SUM(usd),
       COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0)
FROM scoped
GROUP BY project,agent,model,usd IS NULL,tok IS NULL,
         COALESCE(input_tokens,output_tokens,cache_read_tokens,cache_write_tokens) IS NULL`, args...)
	if err != nil {
		return total, nil, err
	}
	defer rows.Close()
	prices := b.prices.Load()
	for rows.Next() {
		var project, agent, model string
		var tok *int64
		var usd *float64
		var input, output, read, write int64
		if err := rows.Scan(&project, &agent, &model, &tok, &usd, &input, &output, &read, &write); err != nil {
			return total, nil, err
		}
		key := agent
		switch group {
		case "project":
			key = project
		case "model":
			key = model
		}
		if parts[key] == nil {
			parts[key] = &LocalTotals{}
		}
		cost, _ := prices.estimateRowCost(agent, model, usd, input, output, read, write)
		total.add(tok, cost, usd == nil && cost != nil)
		parts[key].add(tok, cost, usd == nil && cost != nil)
	}
	return total, parts, rows.Err()
}
