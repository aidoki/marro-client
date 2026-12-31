package index

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Recorded zero is authoritative. Keep unpriced events in a separate group.
const RecordedUSDSQL = `CASE WHEN (recorded_currency IS NULL OR recorded_currency IN ('','USD')) AND recorded_cost>=0 THEN recorded_cost END`

// A speed changes the estimated API price of an individual request. The latest
// session label and subscription quota multipliers never enter the calculation.
// https://developers.openai.com/api/docs/pricing
// https://platform.claude.com/docs/en/about-claude/pricing#fast-mode-pricing
func (u UsageEventRow) costMultiplier() float64 {
	if u.Speed != "fast" && u.Speed != "ultrafast" {
		return 1
	}
	model := strings.ToLower(strings.TrimSpace(u.Model))
	switch u.Agent {
	case "codex":
		model = strings.TrimPrefix(model, "openai/")
		if u.Speed == "ultrafast" {
			switch model {
			case "gpt-6.2-astra", "gpt-6.2-sol":
				// The introductory rate ends at midnight Pacific on March 1.
				if u.TS > 0 && u.TS < time.Date(2027, 3, 1, 8, 0, 0, 0, time.UTC).UnixMilli() {
					return 3
				}
				return 6
			case "gpt-6-astra", "gpt-6.1-sol":
				return 6
			}
			return 1
		}
		switch model {
		case "gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra",
			"gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-5.4":
			return 2
		case "gpt-5.5":
			return 2.5
		}
	case "claude":
		if u.Speed == "fast" {
			switch strings.TrimPrefix(model, "anthropic/") {
			case "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5", "claude-opus-5-6", "claude-fable-5-2", "claude-mythos-5-2":
				return 2
			}
		}
	}
	return 1
}

// The previous daily key merged recorded and estimated costs and all speeds.
// Preserve old daily totals until each available source is replayed.
func migrateSpeed(db *sql.DB, lean bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var present, bySpeed bool
	if err = tx.QueryRow(`SELECT max(name='cost_multiplier'), max(name='speed') FROM pragma_table_info('usage_daily')`).Scan(&present, &bySpeed); err != nil || bySpeed {
		return err
	}
	if present {
		return splitDailySpeeds(tx)
	}
	table := "usage_events"
	if lean {
		table = "usage_facts"
	}
	// A partially populated legacy database can have newly created tables.
	for name, extra := range map[string]string{"sessions": "persistent INTEGER NOT NULL DEFAULT 0", table: "cost_multiplier REAL NOT NULL DEFAULT 1"} {
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='speed')", name).Scan(&present); err != nil {
			return err
		}
		if !present {
			if _, err = tx.Exec("ALTER TABLE " + name + " ADD COLUMN speed TEXT NOT NULL DEFAULT ''; ALTER TABLE " + name + " ADD COLUMN " + extra); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`
ALTER TABLE usage_daily RENAME TO previous_usage_daily;
` + dailySchema + `
INSERT INTO usage_daily(date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
 total_tokens,recorded_cost_usd,estimated_cost_usd,session_count,updated_at,has_recorded)
 SELECT date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
 total_tokens,recorded_cost_usd,estimated_cost_usd,session_count,updated_at,recorded_cost_usd IS NOT NULL FROM previous_usage_daily;
DROP TABLE previous_usage_daily;
UPDATE source_cursors
SET cursor_token=json_set(COALESCE(NULLIF(cursor_token,''),'{}'),'$.recount',json('true'),'$.backfill_modes',json('true'))
WHERE agent IN ('codex','claude') AND status='active'
 AND COALESCE(json_extract(NULLIF(cursor_token,''),'$.recount'),0)=0
 AND (host_id,agent,source_path) IN (
 SELECT host_id,agent,source_path FROM sessions s
 WHERE agent IN ('codex','claude') AND NOT EXISTS (SELECT 1 FROM retained_sessions r WHERE r.session_id=s.session_id)
);`); err != nil {
		return err
	}
	if lean {
		if _, err = tx.Exec("DROP VIEW usage_events;" + usageView); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// A speed can share the base rate or have several rates over time. Rebuild
// only affected days from indexed facts, without replaying session files.
func splitDailySpeeds(tx *sql.Tx) error {
	if _, err := tx.Exec("ALTER TABLE usage_daily RENAME TO previous_usage_daily;" + dailySchema); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT DISTINCT date_local,host_id,agent FROM usage_events WHERE speed<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := time.Now().UnixMilli()
	for rows.Next() {
		var date, host, agent string
		if err := rows.Scan(&date, &host, &agent); err != nil {
			return err
		}
		if err := recomputeDailyUsageTx(context.Background(), tx, date, host, agent, now); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Keep old aggregates with no corresponding facts, including older archives.
	if _, err := tx.Exec(`
INSERT INTO usage_daily(date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
 total_tokens,recorded_cost_usd,estimated_cost_usd,session_count,updated_at,cost_multiplier,has_recorded)
SELECT date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
 total_tokens,recorded_cost_usd,estimated_cost_usd,session_count,updated_at,cost_multiplier,has_recorded
FROM previous_usage_daily p WHERE NOT EXISTS (
 SELECT 1 FROM usage_daily d WHERE d.date=p.date AND d.host_id=p.host_id AND d.agent=p.agent AND d.model=p.model
 AND d.cost_multiplier=p.cost_multiplier AND d.has_recorded=p.has_recorded
);
DROP TABLE previous_usage_daily;`); err != nil {
		return err
	}
	return tx.Commit()
}

// An unchanged source only needs its labels and rates filled in. Match existing
// event IDs so an upgrade never replaces counters, model attribution or activity.
func (s *Store) backfillModesTx(ctx context.Context, tx *sql.Tx, header SessionRow, events []UsageEventRow, now int64) error {
	table, match := "usage_events", "session_id=? AND usage_event_id=?"
	if s.leanUsage {
		table, match = "usage_facts", "sid=(SELECT id FROM record_sessions WHERE session_id=?) AND suffix=?"
	}
	query := "SELECT rowid,COALESCE(model,''),ts,date_local FROM " + table + " WHERE " + match
	dates := map[string]bool{}
	for _, u := range events {
		if u.Speed != "fast" && u.Speed != "ultrafast" {
			continue
		}
		key := u.UsageEventID
		if s.leanUsage {
			key = usageSuffix(header.SessionID, key)
		}
		var rowID int64
		err := tx.QueryRowContext(ctx, query, header.SessionID, key).Scan(&rowID, &u.Model, &u.TS, &u.DateLocal)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET speed=?,cost_multiplier=? WHERE rowid=?", u.Speed, u.costMultiplier(), rowID); err != nil {
			return err
		}
		dates[u.DateLocal] = true
	}
	if len(dates) == 0 && !header.Persistent {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET speed=?,persistent=? WHERE session_id=?", header.Speed, header.Persistent, header.SessionID); err != nil {
		return err
	}
	for date := range dates {
		if err := recomputeDailyUsageTx(ctx, tx, date, header.HostID, header.Agent, now); err != nil {
			return err
		}
	}
	return nil
}
