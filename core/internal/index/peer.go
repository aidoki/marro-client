package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// PeerPage is a local-only snapshot of changed sessions. Next is meaningful only
// for this epoch and the same requested roots. Never use the transcript time
// as a watermark: a rewrite or backfill can leave that timestamp unchanged.
type PeerPage struct {
	Epoch string
	Next  int64
	More  bool
	Items []PeerItem
}

type PeerItem struct {
	Checks   []byte `json:",omitempty"`
	Session  SessionRow
	Records  []RecordRow
	Usage    []UsageEventRow
	Edges    []SessionEdgeRow
	Overview map[string]OverviewFact
	Deleted  bool
}

// Retain just the latest revision per session, including tombstones. IngestBatch
// always updates sessions when recomputing totals, even on usage-only replay.
// AUTOINCREMENT is independent of wall time and cannot recycle a committed seq.
const peerSchema = `
CREATE TABLE IF NOT EXISTS peer_identity (epoch TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS peer_changes (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL UNIQUE,
  agent TEXT NOT NULL,
  native_id TEXT NOT NULL,
  source_path TEXT,
  deleted INTEGER NOT NULL
);
INSERT INTO peer_changes(session_id,agent,native_id,source_path,deleted)
 SELECT session_id,agent,native_id,source_path,0 FROM sessions
 WHERE host_id='local' AND NOT EXISTS (SELECT 1 FROM peer_identity);
INSERT INTO peer_identity SELECT lower(hex(randomblob(16))) WHERE NOT EXISTS (SELECT 1 FROM peer_identity);
CREATE INDEX IF NOT EXISTS idx_peer_edges_from ON session_edges(from_session_id);
CREATE INDEX IF NOT EXISTS idx_peer_edges_to ON session_edges(to_session_id);
CREATE TRIGGER IF NOT EXISTS peer_insert AFTER INSERT ON sessions WHEN new.host_id='local' BEGIN
 INSERT INTO peer_changes(session_id,agent,native_id,source_path,deleted)
 VALUES(new.session_id,new.agent,new.native_id,new.source_path,0)
 ON CONFLICT(session_id) DO UPDATE SET seq=excluded.seq,agent=excluded.agent,native_id=excluded.native_id,source_path=excluded.source_path,deleted=0;
END;
CREATE TRIGGER IF NOT EXISTS peer_update AFTER UPDATE ON sessions WHEN new.host_id='local' BEGIN
 UPDATE peer_changes SET seq=(SELECT max(seq)+1 FROM peer_changes),source_path=new.source_path,
 agent=new.agent,native_id=new.native_id WHERE session_id=new.session_id;
END;
CREATE TRIGGER IF NOT EXISTS peer_delete AFTER DELETE ON sessions WHEN old.host_id='local' BEGIN
 UPDATE peer_changes SET seq=(SELECT max(seq)+1 FROM peer_changes),deleted=1 WHERE session_id=old.session_id;
END;
`

func initPeer(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(peerSchema); err != nil {
		return err
	}
	return tx.Commit()
}

// PeerSources lists the server's eligible roots, including multiple roots for
// the same agent. OpenCode entries name the database rather than its directory.
type PeerSources map[string][]string

func (roots PeerSources) contains(s SessionRow) bool {
	if !filepath.IsAbs(s.SourcePath) {
		return false
	}
	path := filepath.Clean(s.SourcePath)
	for _, root := range roots[s.Agent] {
		if !filepath.IsAbs(root) {
			continue
		}
		if s.Agent == "opencode" || filepath.Base(root) == "agent-session-domain.db" {
			if path == root {
				return true
			}
			continue
		}
		if strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
		if s.Agent == "codex" && filepath.Base(root) == "sessions" && strings.HasPrefix(path, filepath.Join(filepath.Dir(root), "archived_sessions")+"/") {
			return true
		}
	}
	return false
}

func (s *Store) ExportPeer(ctx context.Context, roots map[string]string, epoch string, after int64) (PeerPage, error) {
	sources := make(PeerSources)
	for agent, root := range roots {
		sources[agent] = []string{root}
	}
	return s.ExportPeerPage(ctx, sources, epoch, after, 64)
}

// ExportPeerPage takes a single SQLite snapshot so that the revision, header,
// records and token facts always agree even with active local ingestion.
func (s *Store) ExportPeerPage(ctx context.Context, sources PeerSources, epoch string, after int64, limit int) (PeerPage, error) {
	if after < 0 || limit < 1 || limit > 64 {
		return PeerPage{}, errors.New("invalid peer cursor or page limit")
	}
	roots := make(PeerSources, len(sources))
	// Keep the original scalar JSON for every agent with one effective
	// root, so upgrading does not invalidate an unchanged peer checkpoint.
	scope := make(map[string]any, len(sources))
	for agent, paths := range sources {
		cleaned := make([]string, 0, len(paths))
		for _, path := range paths {
			cleaned = append(cleaned, filepath.Clean(path))
		}
		slices.Sort(cleaned)
		cleaned = slices.Compact(cleaned)
		// Legacy Codex "sessions" already includes its sibling archive.
		if agent == "codex" {
			cleaned = slices.DeleteFunc(cleaned, func(path string) bool {
				return filepath.Base(path) == "archived_sessions" && slices.Contains(paths, filepath.Join(filepath.Dir(path), "sessions"))
			})
		}
		roots[agent] = cleaned
		if len(cleaned) == 1 {
			scope[agent] = cleaned[0]
		} else {
			scope[agent] = cleaned
		}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PeerPage{}, err
	}
	defer tx.Rollback()
	var page PeerPage
	if err = tx.QueryRowContext(ctx, "SELECT epoch FROM peer_identity").Scan(&page.Epoch); err != nil {
		return PeerPage{}, err
	}
	// The set of members changes with the selected roots. A new scope must
	// run a complete pass even against the very same database.
	paths, err := json.Marshal(scope)
	if err != nil {
		return PeerPage{}, err
	}
	digest := sha256.Sum256(append(paths, page.Epoch...))
	page.Epoch = hex.EncodeToString(digest[:16])
	if epoch == page.Epoch {
		page.Next = after
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,session_id,agent,native_id,coalesce(source_path,''),deleted FROM peer_changes WHERE seq>? ORDER BY seq`, page.Next)
	if err != nil {
		return PeerPage{}, err
	}
	defer rows.Close()
	// A large session is indivisible. Stop the page immediately after it.
	var size int
	for rows.Next() {
		var item PeerItem
		h := &item.Session
		h.HostID = "local"
		var seq int64
		if err = rows.Scan(&seq, &h.SessionID, &h.Agent, &h.NativeID, &h.SourcePath, &item.Deleted); err != nil {
			return PeerPage{}, err
		}
		if !roots.contains(*h) {
			page.Next = seq
			continue
		}
		if len(page.Items) >= limit || size >= 4<<20 {
			page.More = true
			break
		}
		if !item.Deleted {
			header, err := getSession(ctx, tx, h.SessionID)
			if err != nil {
				return PeerPage{}, err
			}
			if header == nil || header.HostID != "local" || !roots.contains(*header) {
				return PeerPage{}, errors.New("inconsistent peer session")
			}
			item.Session = *header
			if err = item.loadFacts(ctx, tx); err != nil {
				return PeerPage{}, err
			}
			for _, r := range item.Records {
				size += len(r.Content) + 256
			}
		}
		page.Items = append(page.Items, item)
		page.Next = seq
	}
	return page, rows.Err()
}

func (item *PeerItem) loadFacts(ctx context.Context, tx *sql.Tx) error {
	id := item.Session.SessionID
	if err := tx.QueryRowContext(ctx, "SELECT checks FROM retained_sessions WHERE session_id=?", id).Scan(&item.Checks); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := item.loadProjection(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT evidence_id,from_session_id,to_session_id,edge_type,confidence,ts FROM session_edges
    WHERE (from_session_id=? OR to_session_id=?) AND substr(evidence_id,1,6)='local:' ORDER BY evidence_id`, id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e SessionEdgeRow
		if err := rows.Scan(&e.EvidenceID, &e.FromSessionID, &e.ToSessionID, &e.EdgeType, &e.Confidence, &e.TS); err != nil {
			return err
		}
		item.Edges = append(item.Edges, e)
	}
	return rows.Err()
}

func (item *PeerItem) loadProjection(ctx context.Context, tx *sql.Tx) error {
	id := item.Session.SessionID
	var err error
	item.Records, err = listSessionRecords(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, r := range item.Records {
		if r.HostID != item.Session.HostID {
			return errors.New("foreign record in local session")
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.record_id,command,skill,tool_tokens,schema_tokens,call_id FROM record_projection r
    JOIN record_overview o ON o.record_id=r.overview_key WHERE r.session_id=?`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rid string
		var o OverviewFact
		if err := rows.Scan(&rid, &o.Command, &o.Skill, &o.ToolTokens, &o.SchemaTokens, &o.CallID); err != nil {
			return err
		}
		if item.Overview == nil {
			item.Overview = make(map[string]OverviewFact)
		}
		item.Overview[rid] = o
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows, err = tx.QueryContext(ctx, usageSelect+`
    FROM usage_events WHERE session_id=? AND host_id=? ORDER BY usage_event_id`, id, item.Session.HostID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u UsageEventRow
		if err := u.scanUsage(rows); err != nil {
			return err
		}
		item.Usage = append(item.Usage, u)
	}
	return rows.Err()
}
