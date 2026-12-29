package index

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
)

// PeerCommit advances the checkpoint in the same transaction as the projected
// records, FTS and daily totals. Only reconcile old members after the last page.
type PeerCommit struct {
	Summaries          map[string][]byte
	Host, Scope, Epoch string
	Revision           int64
	More               bool
	Deleted            []string
}

func (p PeerCommit) apply(ctx context.Context, tx *sql.Tx, sessions []SessionRow, touched map[string]bool) error {
	if p.Host == "" || p.Host == "local" || p.Epoch == "" {
		return errors.New("invalid peer checkpoint")
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO peer_sync VALUES(?,?,?,?)", p.Host, p.Scope, p.Epoch, p.Revision); err != nil {
		return err
	}
	for _, s := range sessions {
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO peer_members VALUES(?,?,?)", s.SessionID, p.Host, p.Epoch); err != nil {
			return err
		}
		touched[s.SessionID] = true
	}
	if !p.More {
		rows, err := tx.QueryContext(ctx, "SELECT session_id FROM peer_members WHERE host_id=? AND epoch<>?", p.Host, p.Epoch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			p.Deleted = append(p.Deleted, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for _, id := range p.Deleted {
		if _, err := tx.ExecContext(ctx, "DELETE FROM retained_sessions WHERE session_id=?", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM peer_members WHERE host_id=? AND session_id=?", p.Host, id); err != nil {
			return err
		}
		touched[id] = true
	}
	// A peer page supplies complete headers. Do not retain fields from an older
	// revision through the partial-append merge used by file ingestion.
	for id := range touched {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE host_id=? AND session_id=?", p.Host, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM session_edges WHERE from_session_id=?", id); err != nil {
			return err
		}
	}
	return nil
}

// Peer snapshots are authoritative. Keep the indexed prefix only if every
// existing fact still matches, including overview metadata and nullable costs.
// A correction or truncation falls back to replacement for that session only.
func (b *IngestBatch) trimPeerReplay(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	records := make(map[string][]int)
	usage := make(map[string]*UsageEventRow)
	for i, r := range b.Records {
		records[r.SessionID] = append(records[r.SessionID], i)
	}
	for i, u := range b.UsageEvents {
		usage[u.UsageEventID] = &b.UsageEvents[i]
	}
	appended := make(map[string]bool)
	skip := make(map[string]bool)
session:
	for _, s := range b.Sessions {
		old := PeerItem{Session: s}
		if err := old.loadProjection(ctx, tx); err != nil {
			return nil, err
		}
		next := records[s.SessionID]
		if len(old.Records) > len(next) {
			continue
		}
		for i := range old.Records {
			if o, ok := old.Overview[old.Records[i].RecordID]; ok {
				old.Records[i].Overview = &o
			}
			if !reflect.DeepEqual(&old.Records[i], &b.Records[next[i]]) {
				continue session
			}
		}
		if slices.ContainsFunc(old.Usage, func(u UsageEventRow) bool { return !reflect.DeepEqual(&u, usage[u.UsageEventID]) }) {
			continue
		}
		appended[s.SessionID] = true
		for _, r := range old.Records {
			skip[r.RecordID] = true
		}
		for _, u := range old.Usage {
			delete(usage, u.UsageEventID)
		}
	}
	var added []RecordRow
	for _, r := range b.Records {
		if !skip[r.RecordID] {
			added = append(added, r)
		}
	}
	var events []UsageEventRow
	for _, u := range b.UsageEvents {
		if usage[u.UsageEventID] != nil {
			events = append(events, u)
		}
	}
	b.Records, b.UsageEvents = added, events
	return appended, nil
}
