package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const retentionSchema = `
CREATE TABLE IF NOT EXISTS retained_sessions(session_id TEXT PRIMARY KEY,checks BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS retention_policy(id INTEGER PRIMARY KEY CHECK(id=1),mode TEXT NOT NULL,last_day TEXT NOT NULL);
INSERT OR IGNORE INTO retention_policy VALUES(1,'standard','');`

func (s *Store) Retention(ctx context.Context) string {
	if !s.leanUsage {
		return ""
	}
	var mode string
	if s.db.QueryRowContext(ctx, "SELECT mode FROM retention_policy WHERE id=1").Scan(&mode) != nil {
		return ""
	}
	return mode
}
func (s *Store) SetRetention(ctx context.Context, mode string) error {
	if !s.leanUsage || (mode != "light" && mode != "standard" && mode != "full") {
		return errors.New("invalid retention policy")
	}
	_, err := s.db.ExecContext(ctx, "UPDATE retention_policy SET mode=?,last_day='' WHERE id=1", mode)
	return err
}
func (s *Store) Checks(ctx context.Context, id string) ([]byte, error) {
	var b []byte
	err := s.db.QueryRowContext(ctx, "SELECT checks FROM retained_sessions WHERE session_id=?", id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, err
}

// Checks are independent of the host prefix added by peer sync.
func CheckRecord(r RecordRow) [16]byte {
	d := r.Digest
	if len(d) == 0 {
		d = digest(r.Content)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", strings.TrimPrefix(r.RecordID, r.SessionID+"|"), r.Kind, r.Role, r.ToolName)
	if r.TS != nil {
		fmt.Fprintf(h, "%d", *r.TS)
	}
	h.Write(d)
	return [16]byte(h.Sum(nil)[:16])
}

// EventCountSQL preserves the original number of events in a retained group.
const EventCountSQL = `CASE WHEN substr(usage_event_id,length(session_id)+2,4)='~d1:' THEN CAST(substr(usage_event_id,length(session_id)+6) AS INTEGER) ELSE 1 END`

func (s *Store) summarize(ctx context.Context, tx *sql.Tx, key int64, id string) error {
	var insight string
	err := tx.QueryRowContext(ctx, "SELECT body FROM session_insights WHERE session_id=?", id).Scan(&insight)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	records, err := listSessionRecords(ctx, tx, id)
	if err != nil {
		return err
	}
	checks := make([]byte, 1, 1+16*len(records))
	checks[0] = 1
	for _, r := range records {
		h := CheckRecord(r)
		checks = append(checks, h[:]...)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO retained_sessions VALUES(?,?)", id, checks); err != nil {
		return err
	}
	if s.FullText() {
		if _, err = tx.ExecContext(ctx, "DELETE FROM records_fts WHERE rowid IN (SELECT rowid_id FROM record_facts WHERE sid=?)", key); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM record_facts WHERE sid=?", key); err != nil {
		return err
	}
	if err = summarizeUsage(ctx, tx, key); err == nil && insight != "" {
		_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO session_insights VALUES(?,?)", id, insight)
	}
	return err
}

func summarizeUsage(ctx context.Context, tx *sql.Tx, key int64) error {
	// Stage the sums before removing the source rows in this same transaction.
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_facts(suffix,sid,`+usageValues+`)
 SELECT '~d1:'||count(*)||':'||min(uid),sid,host_id,agent,provider,model,min(ts),date_local,SUM(`+EventTokensSQL+`),
 SUM(input_tokens),SUM(output_tokens),SUM(cache_read_tokens),SUM(cache_write_tokens),SUM(reasoning_tokens),
 input_includes_cache,output_includes_reasoning,SUM(recorded_cost),recorded_currency,speed,cost_multiplier
 FROM usage_facts WHERE sid=? AND suffix NOT GLOB '~d1:*'
 GROUP BY sid,date_local,date(ts/1000,'unixepoch'),
 input_tokens IS NULL,output_tokens IS NULL,
 input_tokens<COALESCE(cache_read_tokens,0)+COALESCE(cache_write_tokens,0),
 output_tokens<COALESCE(reasoning_tokens,0),host_id,agent,provider,model,recorded_currency,recorded_cost IS NULL,speed,cost_multiplier,input_includes_cache,output_includes_reasoning`, key)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM usage_facts WHERE sid=? AND suffix NOT GLOB '~d1:*'", key)
	return err
}

// Maintain processes at most 24 whole sessions per transaction. An interruption
// can leave completed sessions summarized but never half of a session.
func (s *Store) Maintain(ctx context.Context, now time.Time, idle func() bool) error {
	if !s.leanUsage {
		return nil
	}
	var mode, last string
	if err := s.db.QueryRowContext(ctx, "SELECT mode,last_day FROM retention_policy WHERE id=1").Scan(&mode, &last); err != nil {
		return err
	}
	day := now.Format(time.DateOnly)
	if last == day || mode == "full" {
		return nil
	}
	days, high, low := 90, 250, 180
	if mode == "light" {
		days, high, low = 30, 125, 90
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	cutoff := midnight.AddDate(0, 0, 1-days).UnixMilli()
	pressure := false
	var after int64
	for {
		if idle != nil && !idle() {
			return nil
		}
		if s.Retention(ctx) != mode {
			return ctx.Err()
		}
		n, next, err := s.retentionBatch(ctx, cutoff, after, pressure)
		if err != nil {
			return err
		}
		after = next
		if n < 24 || pressure {
			var live int64
			if err = s.db.QueryRowContext(ctx, "SELECT (page_count-freelist_count)*page_size FROM pragma_page_count,pragma_freelist_count,pragma_page_size").Scan(&live); err != nil {
				return err
			}
			if !pressure && live > int64(high)<<20 {
				pressure = true
				cutoff = midnight.AddDate(0, 0, -7).UnixMilli()
				after = 0
			} else if n < 24 || live <= int64(low)<<20 {
				break
			}
		}
		if idle != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM review_cache WHERE ended_at<?", midnight.AddDate(0, 0, -30).UnixMilli()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "UPDATE retention_policy SET last_day=? WHERE id=1 AND mode=?", day, mode)
	return err
}

func (s *Store) retentionBatch(ctx context.Context, cutoff, after int64, pressure bool) (int, int64, error) {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	order := "d.id"
	if pressure {
		order = "s.updated_at,d.id"
		after = 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT d.id,d.session_id FROM record_sessions d JOIN sessions s USING(session_id)
 WHERE d.id>? AND s.updated_at>0 AND s.updated_at<? AND NOT EXISTS(SELECT 1 FROM retained_sessions t WHERE t.session_id=s.session_id)
 AND (EXISTS(SELECT 1 FROM record_facts WHERE sid=d.id) OR EXISTS(SELECT 1 FROM usage_facts WHERE sid=d.id))
 AND NOT EXISTS(SELECT 1 FROM usage_facts WHERE sid=d.id AND ts>=?)
 AND NOT EXISTS(SELECT 1 FROM record_facts r LEFT JOIN record_paths p ON p.id=r.pid WHERE r.sid=d.id AND (r.ts>=? OR p.path IS NOT s.source_path))
 ORDER BY `+order+` LIMIT 24`, after, cutoff, cutoff, cutoff)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	type item struct {
		key int64
		id  string
	}
	var items []item
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.key, &x.id); err != nil {
			return 0, 0, err
		}
		items = append(items, x)
		after = x.key
	}
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, x := range items {
		if err = s.summarize(ctx, tx, x.key, x.id); err != nil {
			return 0, 0, err
		}
	}
	return len(items), after, tx.Commit()
}

// A concurrent idle pass may have summarized a file since its cursor was read.
// Never commit a delta against daily totals. Leave the cursor for a full retry.
func (b *IngestBatch) prepareRetention(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	recheck := map[string]bool{}
	ids := map[string]int64{}
	for _, s := range b.Sessions {
		ids[s.SessionID] = s.UpdatedAt
	}
	for _, r := range b.Records {
		if _, ok := ids[r.SessionID]; !ok {
			ids[r.SessionID] = 0
		}
	}
	for _, u := range b.UsageEvents {
		if _, ok := ids[u.SessionID]; !ok {
			ids[u.SessionID] = 0
		}
	}
	if b.ReplaceUsageFor != "" && len(b.Sessions) == 0 {
		ids[b.ReplaceUsageFor] = 0
	}
	for id, updated := range ids {
		var prev int64
		err := tx.QueryRowContext(ctx, "SELECT s.updated_at FROM retained_sessions r JOIN sessions s USING(session_id) WHERE r.session_id=?", id).Scan(&prev)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !b.ReplaceSessionData && !b.ReplaceRecordsOnly && b.ReplaceUsageFor != id {
			return nil, errors.New("retained session needs complete replay")
		}
		if b.Peer == nil && !b.ReplaceRecordsOnly && len(b.UsageEvents) == 0 {
			var hadUsage bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM usage_events WHERE session_id=?)", id).Scan(&hadUsage); err != nil {
				return nil, err
			}
			if hadUsage {
				return nil, errors.New("empty replay of retained usage")
			}
		}
		// A counters-only replay cannot rebuild the retained transcript.
		// Keep its checks and summarize the new events for peer export.
		if b.Peer == nil && !b.ReplaceSessionData && b.ReplaceUsageFor == id && len(b.Records) == 0 {
			recheck[id] = true
			continue
		}
		if b.Peer != nil && updated == prev && b.Peer.Summaries[id] == nil {
			recheck[id] = true
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM retained_sessions WHERE session_id=?", id); err != nil {
			return nil, err
		}
	}
	return recheck, nil
}
