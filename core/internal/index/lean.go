package index

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// A session may have usage but no transcript (for instance an archive).
func usageSessionKey(ctx context.Context, tx *sql.Tx, u UsageEventRow) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM record_sessions WHERE session_id=? AND host_id=?", u.SessionID, u.HostID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `INSERT INTO record_sessions(session_id,host_id,prefix)
 SELECT session_id,host_id,session_id||'|'||agent||':'||native_id FROM sessions WHERE session_id=? AND host_id=? RETURNING id`, u.SessionID, u.HostID).Scan(&id)
	}
	return id, err
}

func usageSuffix(session, id string) string {
	suffix, ok := strings.CutPrefix(id, session+":")
	if !ok || strings.HasPrefix(suffix, "=") {
		return "=" + id
	}
	return suffix
}

const usageValues = `host_id,agent,provider,model,ts,date_local,total_tokens,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,input_includes_cache,output_includes_reasoning,recorded_cost,recorded_currency,speed,cost_multiplier`

const usageLayout = `
CREATE TABLE usage_facts(
 uid INTEGER PRIMARY KEY, suffix TEXT NOT NULL, record_id TEXT, sid INTEGER NOT NULL REFERENCES record_sessions(id),
 host_id TEXT NOT NULL, agent TEXT NOT NULL,provider TEXT,model TEXT,ts INTEGER NOT NULL,date_local TEXT NOT NULL,
 total_tokens INTEGER,input_tokens INTEGER,output_tokens INTEGER,cache_read_tokens INTEGER,cache_write_tokens INTEGER,
 reasoning_tokens INTEGER,input_includes_cache INTEGER,output_includes_reasoning INTEGER,recorded_cost REAL,recorded_currency TEXT,
 speed TEXT NOT NULL DEFAULT '',cost_multiplier REAL NOT NULL DEFAULT 1,
 UNIQUE(sid,suffix));` + usageView

const usageView = `
CREATE VIEW usage_events AS SELECT u.uid AS rowid,
 CASE WHEN substr(u.suffix,1,1)='=' THEN substr(u.suffix,2) ELSE d.session_id||':'||u.suffix END AS usage_event_id,
 u.record_id,d.session_id,u.host_id,u.agent,u.provider,u.model,u.ts,u.date_local,u.total_tokens,u.input_tokens,u.output_tokens,
 u.cache_read_tokens,u.cache_write_tokens,u.reasoning_tokens,u.input_includes_cache,u.output_includes_reasoning,u.recorded_cost,u.recorded_currency,u.speed,u.cost_multiplier
 FROM usage_facts u JOIN record_sessions d ON d.id=u.sid;
`
const usageIndexes = `
CREATE INDEX idx_usage_time ON usage_facts(ts);
CREATE INDEX idx_usage_events_date ON usage_facts(date_local,host_id,agent);
CREATE INDEX idx_usage_events_session ON usage_facts(sid,ts);
CREATE INDEX idx_usage_library ON usage_facts(sid,date_local,` + EventTokensSQL + `,cache_read_tokens);
CREATE TRIGGER invalidate_usage_events_insert AFTER INSERT ON usage_facts BEGIN
 DELETE FROM session_insights WHERE session_id=(SELECT session_id FROM record_sessions WHERE id=NEW.sid); END;
CREATE TRIGGER invalidate_usage_events_delete AFTER DELETE ON usage_facts BEGIN
 DELETE FROM session_insights WHERE session_id=(SELECT session_id FROM record_sessions WHERE id=OLD.sid); END;
CREATE TRIGGER invalidate_usage_events_update AFTER UPDATE ON usage_facts BEGIN
 DELETE FROM session_insights WHERE session_id IN (SELECT session_id FROM record_sessions WHERE id IN (OLD.sid,NEW.sid)); END;
`

// Run only on a new index or an offline candidate. Keep row order for replay.
func (s *Store) compactUsage(ctx context.Context) error {
	if s.leanUsage {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `ALTER TABLE usage_events RENAME TO old_usage;`+usageLayout+`
 INSERT OR IGNORE INTO record_sessions(session_id,host_id,prefix)
 SELECT session_id,host_id,session_id||'|'||agent||':'||native_id FROM sessions;
 INSERT INTO usage_facts
 SELECT u.rowid,CASE WHEN substr(u.usage_event_id,1,length(u.session_id)+1)=u.session_id||':' AND substr(u.usage_event_id,length(u.session_id)+2,1)<>'='
 THEN substr(u.usage_event_id,length(u.session_id)+2) ELSE '='||u.usage_event_id END,
 u.record_id,d.id,u.`+usageValues+` FROM old_usage u JOIN record_sessions d ON d.session_id=u.session_id AND d.host_id=u.host_id;`)
	if err != nil {
		return err
	}
	var mismatch bool
	err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM old_usage)!=(SELECT count(*) FROM usage_facts)
 OR EXISTS(SELECT 1 FROM old_usage o JOIN usage_events v ON v.rowid=o.rowid WHERE o.usage_event_id IS NOT v.usage_event_id OR o.session_id IS NOT v.session_id OR o.total_tokens IS NOT v.total_tokens OR o.recorded_cost IS NOT v.recorded_cost OR o.speed IS NOT v.speed OR o.cost_multiplier IS NOT v.cost_multiplier)`).Scan(&mismatch)
	if err != nil {
		return err
	}
	if mismatch {
		return errors.New("usage verification failed")
	}
	if _, err = tx.ExecContext(ctx, `DROP TABLE old_usage; DROP INDEX IF EXISTS idx_records_evidence;`+usageIndexes); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.leanUsage = true
	_, err = s.db.ExecContext(ctx, "VACUUM")
	return err
}
