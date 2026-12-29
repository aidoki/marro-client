package index

import "database/sql"

// EventTokensSQL prefers the native total. Codex input already contains cached tokens.
const EventTokensSQL = `COALESCE(total_tokens, CASE WHEN COALESCE(input_tokens, output_tokens, cache_read_tokens, cache_write_tokens) IS NOT NULL THEN
 COALESCE(input_tokens,0) + COALESCE(output_tokens,0)
 + CASE WHEN input_includes_cache=1 THEN 0 ELSE COALESCE(cache_read_tokens,0)+COALESCE(cache_write_tokens,0) END END)`

// Flag only sessions that could have inherited or replayed counters. The next
// ordinary sync can replay usage from the local source or SSH mirror without
// dropping data for unavailable hosts or re-indexing transcript text.
func markUsageReplays(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var present bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('usage_events') WHERE name='total_tokens')").Scan(&present); err != nil {
		return err
	}
	if !present {
		if _, err := tx.Exec("ALTER TABLE usage_events ADD COLUMN total_tokens INTEGER"); err != nil {
			return err
		}
	}
	result, err := tx.Exec("INSERT OR IGNORE INTO engine_state(key,value) VALUES('fork_usage_v1',1)")
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	_, err = tx.Exec(`UPDATE source_cursors
 SET cursor_token=json_set(COALESCE(NULLIF(cursor_token,''),'{}'),'$.recount',json('true'))
 WHERE (host_id,agent,source_path) IN (
   SELECT host_id,agent,source_path FROM sessions AS s
   WHERE (agent IN ('codex','pi','claude') AND parent_session_id IS NOT NULL)
      OR (agent='codex' AND EXISTS (
           SELECT 1 FROM usage_events u WHERE u.session_id=s.session_id AND (u.usage_event_id LIKE '%:id:ckpt:%' OR (u.input_tokens IS NULL AND u.output_tokens IS NULL))
      ))
 )`)
	if err != nil {
		return err
	}
	return tx.Commit()
}
