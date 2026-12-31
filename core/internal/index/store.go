package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

// Store owns the local SQLite + FTS5 index for Marro Core.
type Store struct {
	compact    bool
	leanUsage  bool
	fullText   atomic.Bool
	storageMu  sync.RWMutex
	insightsMu sync.Mutex // Prevent overlapping cold scans of the same sessions.
	db         *sql.DB
	path       string
}

// Host describes one local or SSH collection endpoint.
type Host struct {
	LastAttemptAt int64  `json:"last_attempt_at,omitempty"`
	FilesScanned  int    `json:"files_scanned"`
	FilesUpdated  int    `json:"files_updated"`
	RecordsAdded  int    `json:"records_added"`
	HostID        string `json:"host_id"`
	Label         string `json:"label"`
	Kind          string `json:"kind"` // local | ssh
	SSHAlias      string `json:"ssh_alias,omitempty"`
	Enabled       bool   `json:"enabled"`
	Status        string `json:"status"` // ok | syncing | offline | error | unknown
	LastSyncAt    *int64 `json:"last_sync_at,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// SourceCursor tracks incremental read progress for one file or SQLite source.
type SourceCursor struct {
	HostID      string
	Agent       string
	SourcePath  string
	Inode       string
	SourceKind  string // jsonl | sqlite | archive
	ByteOffset  int64
	FileSize    int64
	MtimeNs     int64
	WalMtimeNs  int64
	WalSize     int64
	CursorToken string
	LineCount   int64
	Status      string // active | rotated | missing
	UpdatedAt   int64
}

// SessionRow is one normalized cross-host session record.
type SessionRow struct {
	SessionID        string
	HostID           string
	Agent            string
	NativeID         string
	Title            string
	Cwd              string
	RepoRoot         string
	GitBranch        string
	Provider         string
	Model            string
	Speed            string `json:",omitempty"`
	Persistent       bool   `json:",omitempty"`
	ParentSessionID  string
	IsSubagent       bool
	Role             string
	StartedAt        int64
	UpdatedAt        int64
	LastOutcome      string
	SourcePath       string
	InputTokens      *int64
	OutputTokens     *int64
	CacheReadTokens  *int64
	CacheWriteTokens *int64
	ReasoningTokens  *int64
	EstimatedCostUSD *float64
}

// SessionEdgeRow records an explicit cross-session relationship.
type SessionEdgeRow struct {
	EvidenceID    string
	FromSessionID string
	ToSessionID   string
	EdgeType      string
	Confidence    string
	TS            *int64
}

// RecordRow is one trajectory fact; RecordID is globally unique while EvidenceID may be shared.
type RecordRow struct {
	Digest       []byte        `json:",omitempty"`
	BodySize     int           `json:",omitempty"`
	Overview     *OverviewFact `json:"-"`
	RecordID     string
	EvidenceID   string
	SessionID    string
	HostID       string
	Seq          int
	Kind         string
	Role         string
	ToolName     string
	Content      string
	TS           *int64
	IsError      bool
	FilePath     string
	ChangeKind   string
	SourcePath   string
	SourceCursor string
}

// UsageEventRow stores one deduplicated raw usage fact for arbitrary-range recomputation.
type UsageEventRow struct {
	TotalTokens             *int64
	UsageEventID            string
	RecordID                string
	SessionID               string
	HostID                  string
	Agent                   string
	Provider                string
	Model                   string
	TS                      int64
	DateLocal               string
	InputTokens             *int64
	OutputTokens            *int64
	CacheReadTokens         *int64
	CacheWriteTokens        *int64
	ReasoningTokens         *int64
	InputIncludesCache      *bool
	OutputIncludesReasoning *bool
	RecordedCost            *float64
	RecordedCurrency        string
	Speed                   string `json:",omitempty"`
}

// DailyUsageRow is one aggregated daily usage cache row.
type DailyUsageRow struct {
	Speed            string   `json:"speed,omitempty"`
	CostMultiplier   float64  `json:"cost_multiplier"`
	Date             string   `json:"date"`
	HostID           string   `json:"host_id"`
	Agent            string   `json:"agent"`
	Model            string   `json:"model"`
	InputTokens      *int64   `json:"input_tokens"`
	OutputTokens     *int64   `json:"output_tokens"`
	CacheReadTokens  *int64   `json:"cache_read_tokens"`
	CacheWriteTokens *int64   `json:"cache_write_tokens"`
	ReasoningTokens  *int64   `json:"reasoning_tokens"`
	TotalTokens      *int64   `json:"total_tokens"`
	RecordedCostUSD  *float64 `json:"recorded_cost_usd"`
	EstimatedCostUSD *float64 `json:"estimated_cost_usd"`
	SessionCount     int64    `json:"session_count"`
	UpdatedAt        int64    `json:"updated_at"`
}

// ActivityRow is one contiguous work activity inside a session.
type ActivityRow struct {
	ActivityID   string `json:"activity_id"`
	SessionID    string `json:"session_id"`
	HostID       string `json:"host_id"`
	RepoRoot     string `json:"repo_root,omitempty"`
	GitBranch    string `json:"git_branch,omitempty"`
	StartedAt    int64  `json:"started_at"`
	UpdatedAt    int64  `json:"updated_at"`
	StartSeq     int    `json:"start_seq"`
	EndSeq       int    `json:"end_seq"`
	Outcome      string `json:"outcome"`
	FilesJSON    string `json:"files_json"`
	EvidenceJSON string `json:"evidence_json"`
}

// TaskRow groups one or more activities into a user-facing timeline task.
type TaskRow struct {
	ReportLabel  string   `json:"report_label,omitempty"`
	TaskID       string   `json:"task_id"`
	Title        string   `json:"title"`
	HostID       string   `json:"host_id"`
	RepoRoot     string   `json:"repo_root,omitempty"`
	GitBranch    string   `json:"git_branch,omitempty"`
	Status       string   `json:"status"`
	StartedAt    int64    `json:"started_at"`
	UpdatedAt    int64    `json:"updated_at"`
	EvidenceJSON string   `json:"evidence_json"`
	ActivityIDs  []string `json:"activity_ids,omitempty"`
}

// WorkCoverage distinguishes source work items from the condensed model input.
type WorkCoverage struct {
	Total         int `json:"total"`
	ModelItems    int `json:"model_items"`
	ReusedDays    int `json:"reused_days"`
	RebuiltSlices int `json:"rebuilt_slices"`
}

// BriefingRow is one read-only morning/daily/weekly briefing or knowledge summary.
type BriefingRow struct {
	Usage               *BriefingUsage `json:"usage,omitempty"`
	WorkCoverage        *WorkCoverage  `json:"work_coverage,omitempty"`
	InputGeneration     int64          `json:"-"`
	BodySource          string         `json:"body_source"`
	FallbackReason      string         `json:"fallback_reason"`
	Freshness           string         `json:"freshness"`
	CurrentCoverageJSON string         `json:"current_coverage_json"`
	OmittedCount        int            `json:"omitted_count"`
	ID                  string         `json:"id"`
	Kind                string         `json:"kind"`
	WindowStart         int64          `json:"window_start"`
	WindowEnd           int64          `json:"window_end"`
	CoverageJSON        string         `json:"coverage_json"`
	EvidenceJSON        string         `json:"evidence_json"`
	Markdown            string         `json:"markdown"`
	SourceRevision      string         `json:"source_revision"`
	GenerationStatus    string         `json:"generation_status"`
	LLMModel            string         `json:"llm_model,omitempty"`
	CreatedAt           int64          `json:"created_at"`
	UpdatedAt           int64          `json:"updated_at"`
}

// IngestBatch bundles all mutations from one incremental ingest pass into a single ACID transaction.
type IngestBatch struct {
	// Only enrich existing usage rows of an unchanged source.
	ModeBackfill       *SessionRow
	Peer               *PeerCommit
	ReplaceUsageFor    string // Complete usage replay for one session, independent of transcript ingestion.
	ReplaceSessionData bool   // Complete session snapshot, never a JSONL delta.
	ReplaceRecordsOnly bool   // The transcript and counters have separate sources.
	Sessions           []SessionRow
	Edges              []SessionEdgeRow
	Records            []RecordRow
	UsageEvents        []UsageEventRow
	Cursors            []SourceCursor
	AfterRecordsHook   func() error // Optional test hook to verify atomic rollback on crash/failure.
}

// SearchQuery filters FTS5 full-text search across all hosts and agents.
type SearchQuery struct {
	Filter        SessionFilter
	GroupSessions bool
	Query         string
	HostID        string
	Agent         string
	Limit         int
}

// SearchHit is one FTS5 search result linked back to its session and evidence.
type SearchHit struct {
	RecordID   string `json:"record_id"`
	EvidenceID string `json:"evidence_id,omitempty"`
	SessionID  string `json:"session_id"`
	NativeID   string `json:"native_id,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	HostID     string `json:"host_id"`
	Agent      string `json:"agent"`
	Title      string `json:"title"`
	RepoRoot   string `json:"repo_root,omitempty"`
	Kind       string `json:"kind"`
	Role       string `json:"role"`
	ToolName   string `json:"tool_name,omitempty"`
	FilePath   string `json:"file_path,omitempty"`
	Content    string `json:"content"`
	TS         *int64 `json:"ts,omitempty"`
}

// Open initializes the SQLite database with low-memory pragmas and creates all tables.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create index dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single pooled connection prevents SQLITE_BUSY write contention and bounds per-conn cache.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA temp_store = MEMORY;",
		"PRAGMA cache_size = -8000;",
		"PRAGMA mmap_size = 0;",
		"PRAGMA busy_timeout = 3000;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	var compact, fts, lean bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='usage_facts'), EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='record_facts'), EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='records_fts')").Scan(&lean, &compact, &fts); err != nil {
		db.Close()
		return nil, err
	}
	schema := schemaSQL + retentionSchema
	if !lean {
		schema += legacyUsage
	}
	if !compact {
		schema += legacyRecords
		fts = true
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	// Idempotent transactional migration + self-healing backfill for pre-v1.1 databases missing total_tokens.
	if err := migrateUsageDailyTotalTokens(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateReports(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade reports: %w", err)
	}
	if err := migrateSessionOrigins(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("classify sessions: %w", err)
	}
	if err := markUsageReplays(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("schedule usage replays: %w", err)
	}
	if err := migrateSpeed(db, lean); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade speed pricing: %w", err)
	}
	// Older indexes gain total_tokens in markUsageReplays above.
	if !lean {
		if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_usage_library ON usage_events(session_id, date_local, " + EventTokensSQL + ", cache_read_tokens)"); err != nil {
			db.Close()
			return nil, fmt.Errorf("index session usage: %w", err)
		}
	}
	if err := initPeer(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("init peer export: %w", err)
	}
	s := &Store{db: db, path: path, compact: compact, leanUsage: lean}
	s.fullText.Store(fts)
	// Ensure local host always exists.
	if err := s.UpsertHost(context.Background(), Host{
		HostID:  "local",
		Label:   "Local Mac",
		Kind:    "local",
		Enabled: true,
		Status:  "ok",
	}); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying handle for read-only diagnostics or tests.
func (s *Store) DB() *sql.DB { return s.db }

// UpsertHost registers or updates a collection host.
func (s *Store) UpsertHost(ctx context.Context, h Host) error {
	if strings.EqualFold(strings.TrimSpace(h.HostID), "local") {
		h.HostID = "local"
		h.Kind = "local"
		h.SSHAlias = ""
		h.Enabled = true
		if h.Label == "" {
			h.Label = "Local Mac"
		}
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO hosts(host_id, label, kind, ssh_alias, enabled, status, last_sync_at, last_error)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(host_id) DO UPDATE SET
  label = excluded.label,
  kind = excluded.kind,
  ssh_alias = excluded.ssh_alias,
  enabled = excluded.enabled,
  status = CASE WHEN excluded.status = 'unknown' THEN hosts.status ELSE excluded.status END,
  last_sync_at = COALESCE(excluded.last_sync_at, hosts.last_sync_at),
  last_error = CASE WHEN excluded.status = 'unknown' THEN hosts.last_error ELSE excluded.last_error END
`, h.HostID, h.Label, h.Kind, nullStr(h.SSHAlias), boolInt(h.Enabled), defaultStr(h.Status, "unknown"), h.LastSyncAt, nullStr(h.LastError))
	return err
}

// SetHostStatus updates sync status and error text for one host.
func (s *Store) SetHostStatus(ctx context.Context, hostID, status, errMsg string, syncedAt *int64) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE hosts
SET status = ?, last_error = ?, last_sync_at = COALESCE(?, last_sync_at)
WHERE host_id = ?
`, status, nullStr(errMsg), syncedAt, hostID)
	return err
}

// ListHosts returns all configured hosts.
func (s *Store) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT host_id, label, kind, COALESCE(ssh_alias, ''), enabled, status, last_sync_at, COALESCE(last_error, '')
, COALESCE(attempted_at,0), COALESCE(scanned,0), COALESCE(updated,0), COALESCE(records,0)
FROM hosts LEFT JOIN remote_progress USING(host_id) ORDER BY CASE WHEN host_id = 'local' THEN 0 ELSE 1 END, host_id
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		var h Host
		var enabled int
		var syncAt sql.NullInt64
		if err := rows.Scan(&h.HostID, &h.Label, &h.Kind, &h.SSHAlias, &enabled, &h.Status, &syncAt, &h.LastError, &h.LastAttemptAt, &h.FilesScanned, &h.FilesUpdated, &h.RecordsAdded); err != nil {
			return nil, err
		}
		h.Enabled = enabled != 0
		if syncAt.Valid {
			v := syncAt.Int64
			h.LastSyncAt = &v
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetCursor fetches the cursor for a specific (host, agent, path, inode).
func (s *Store) GetCursor(ctx context.Context, hostID, agent, sourcePath, inode string) (*SourceCursor, error) {
	var c SourceCursor
	var tok sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT host_id, agent, source_path, inode, source_kind, byte_offset, file_size, mtime_ns,
       wal_mtime_ns, wal_size, cursor_token, line_count, status, updated_at
FROM source_cursors
WHERE host_id = ? AND agent = ? AND source_path = ? AND inode = ?
`, hostID, agent, sourcePath, inode).Scan(
		&c.HostID, &c.Agent, &c.SourcePath, &c.Inode, &c.SourceKind, &c.ByteOffset, &c.FileSize,
		&c.MtimeNs, &c.WalMtimeNs, &c.WalSize, &tok, &c.LineCount, &c.Status, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.CursorToken = tok.String
	return &c, nil
}

// ListActiveCursors returns active cursors for a given host and agent.
func (s *Store) ListActiveCursors(ctx context.Context, hostID, agent string) ([]SourceCursor, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT host_id, agent, source_path, inode, source_kind, byte_offset, file_size, mtime_ns,
       wal_mtime_ns, wal_size, COALESCE(cursor_token, ''), line_count, status, updated_at
FROM source_cursors
WHERE host_id = ? AND agent = ? AND status = 'active'
`, hostID, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SourceCursor
	for rows.Next() {
		var c SourceCursor
		if err := rows.Scan(
			&c.HostID, &c.Agent, &c.SourcePath, &c.Inode, &c.SourceKind, &c.ByteOffset, &c.FileSize,
			&c.MtimeNs, &c.WalMtimeNs, &c.WalSize, &c.CursorToken, &c.LineCount, &c.Status, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkCursorStatus updates cursor status ('rotated' or 'missing') without deleting historical records.
func (s *Store) MarkCursorStatus(ctx context.Context, hostID, agent, sourcePath, inode, status string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE source_cursors SET status = ?, updated_at = ?
WHERE host_id = ? AND agent = ? AND source_path = ? AND inode = ?
`, status, time.Now().UnixMilli(), hostID, agent, sourcePath, inode)
	return err
}

// IngestBatch atomically writes sessions, edges, records + FTS5, usage_events, daily caches, cursors,
// and marks overlapping briefings stale in a single SQLite transaction.
func (s *Store) IngestBatch(ctx context.Context, batch IngestBatch) error {
	s.storageMu.RLock()
	defer s.storageMu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin ingest tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UnixMilli()
	if batch.ModeBackfill != nil {
		if err := s.backfillModesTx(ctx, tx, *batch.ModeBackfill, batch.UsageEvents, now); err != nil {
			return err
		}
		batch.UsageEvents = nil
	}
	touchedSessions := map[string]bool{}
	var edgesChanged bool
	type dailyKey struct{ date, hostID, agent string }
	touchedDaily := map[dailyKey]bool{}
	var minTS, maxTS int64

	recordWindow := func(ts int64) {
		if ts <= 0 {
			return
		}
		if minTS == 0 || ts < minTS {
			minTS = ts
		}
		if ts > maxTS {
			maxTS = ts
		}
	}

	var recheck map[string]bool
	if s.leanUsage {
		recheck, err = batch.prepareRetention(ctx, tx)
		if err != nil {
			return err
		}
	}
	if batch.Peer != nil {
		if err := batch.Peer.apply(ctx, tx, batch.Sessions, touchedSessions); err != nil {
			return err
		}
	}

	// 1. Upsert sessions.
	if len(batch.Sessions) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO sessions(
  session_id, host_id, agent, native_id, title, cwd, repo_root, git_branch,
  provider, model, parent_session_id, is_subagent, started_at, updated_at, last_outcome, source_path, session_role, speed, persistent
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(session_id) DO UPDATE SET
  title = CASE WHEN excluded.title <> '' AND excluded.title <> '(untitled session)' THEN excluded.title ELSE sessions.title END,
  cwd = COALESCE(NULLIF(excluded.cwd, ''), sessions.cwd),
  repo_root = COALESCE(NULLIF(excluded.repo_root, ''), sessions.repo_root),
  git_branch = COALESCE(NULLIF(excluded.git_branch, ''), sessions.git_branch),
  provider = COALESCE(NULLIF(excluded.provider, ''), sessions.provider),
  model = COALESCE(NULLIF(excluded.model, ''), sessions.model),
  speed = COALESCE(NULLIF(excluded.speed, ''), sessions.speed),
  persistent = CASE WHEN excluded.speed='' THEN sessions.persistent ELSE excluded.persistent END,
  parent_session_id = COALESCE(NULLIF(excluded.parent_session_id, ''), sessions.parent_session_id),
  session_role = CASE
    WHEN excluded.session_role='spawned-subagent' THEN excluded.session_role
    WHEN sessions.session_role IN ('spawned-subagent','other-subagent') OR excluded.session_role='unknown' THEN sessions.session_role
    ELSE excluded.session_role END,
  is_subagent = CASE WHEN excluded.is_subagent = 1 THEN 1 ELSE sessions.is_subagent END,
  started_at = CASE WHEN excluded.started_at > 0 AND (sessions.started_at = 0 OR excluded.started_at < sessions.started_at) THEN excluded.started_at ELSE sessions.started_at END,
  updated_at = CASE WHEN excluded.updated_at > sessions.updated_at THEN excluded.updated_at ELSE sessions.updated_at END,
  last_outcome = CASE WHEN excluded.last_outcome <> 'unknown' THEN excluded.last_outcome ELSE sessions.last_outcome END,
  source_path = COALESCE(NULLIF(excluded.source_path, ''), sessions.source_path)
`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, sess := range batch.Sessions {
			if sess.SessionID == "" {
				continue
			}
			touchedSessions[sess.SessionID] = true
			recordWindow(sess.StartedAt)
			recordWindow(sess.UpdatedAt)
			if _, err := stmt.ExecContext(ctx,
				sess.SessionID, sess.HostID, sess.Agent, sess.NativeID,
				defaultStr(sess.Title, "(untitled session)"),
				nullStr(sess.Cwd), nullStr(sess.RepoRoot), nullStr(sess.GitBranch),
				nullStr(sess.Provider), nullStr(sess.Model), nullStr(sess.ParentSessionID),
				boolInt(sess.IsSubagent), sess.StartedAt, sess.UpdatedAt,
				defaultStr(sess.LastOutcome, "unknown"), nullStr(sess.SourcePath), defaultStr(sess.Role, "unknown"), sess.Speed, boolInt(sess.Persistent),
			); err != nil {
				return fmt.Errorf("upsert session %s: %w", sess.SessionID, err)
			}
		}
	}

	// 2. Upsert explicit session edges.
	if len(batch.Edges) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO session_edges(evidence_id, from_session_id, to_session_id, edge_type, confidence, ts)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(evidence_id) DO UPDATE SET
  edge_type = excluded.edge_type,
  confidence = excluded.confidence,
  ts = COALESCE(excluded.ts, session_edges.ts)
`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, e := range batch.Edges {
			if e.EvidenceID == "" {
				continue
			}
			edgesChanged = true
			if _, err := stmt.ExecContext(ctx, e.EvidenceID, e.FromSessionID, e.ToSessionID, e.EdgeType, e.Confidence, e.TS); err != nil {
				return fmt.Errorf("upsert edge %s: %w", e.EvidenceID, err)
			}
		}
	}

	// OpenCode can replace interim step counters with a final assistant total,
	// or remove individual parts. Keep only the current projection of this session.
	var appended map[string]bool
	if batch.Peer != nil && batch.ReplaceSessionData {
		if s.compact {
			batch.Records = append([]RecordRow(nil), batch.Records...)
			for i := range batch.Records {
				batch.Records[i] = project(batch.Records[i])
			}
		}
		var err error
		appended, err = batch.trimPeerReplay(ctx, tx)
		if err != nil {
			return err
		}
	}
	if batch.ReplaceSessionData || batch.ReplaceRecordsOnly {
		for sid := range touchedSessions {
			if appended[sid] {
				continue
			}
			// Removed records can precede the replacement snapshot's first event.
			var first, last sql.NullInt64
			if err := tx.QueryRowContext(ctx, "SELECT min(ts), max(ts) FROM records WHERE session_id=?", sid).Scan(&first, &last); err != nil {
				return err
			}
			recordWindow(first.Int64)
			recordWindow(last.Int64)
			if s.FullText() {
				if _, err := tx.ExecContext(ctx, "DELETE FROM records_fts WHERE rowid IN (SELECT rowid_id FROM records WHERE session_id=?)", sid); err != nil {
					return err
				}
			}
			remove := "DELETE FROM records WHERE session_id=?"
			if s.compact {
				remove = "DELETE FROM record_facts WHERE sid=(SELECT id FROM record_sessions WHERE session_id=?)"
			}
			if _, err := tx.ExecContext(ctx, remove, sid); err != nil {
				return err
			}
		}
	}
	if batch.ReplaceUsageFor != "" {
		touchedSessions[batch.ReplaceUsageFor] = true
		if !batch.ReplaceSessionData && len(batch.UsageEvents) > 0 {
			if err := batch.trimUsageReplay(ctx, tx); err != nil {
				return err
			}
		}
	}
	if batch.ReplaceSessionData || batch.ReplaceUsageFor != "" {
		for sid := range touchedSessions {
			if appended[sid] || (!batch.ReplaceSessionData && sid != batch.ReplaceUsageFor) {
				continue
			}
			del := "DELETE FROM usage_events WHERE session_id=?"
			if s.leanUsage {
				del = "DELETE FROM usage_facts WHERE sid=(SELECT id FROM record_sessions WHERE session_id=?)"
			}
			old, err := tx.QueryContext(ctx, del+" RETURNING date_local,host_id,agent,ts", sid)
			if err != nil {
				return err
			}
			for old.Next() {
				var key dailyKey
				var ts int64
				if err := old.Scan(&key.date, &key.hostID, &key.agent, &ts); err != nil {
					old.Close()
					return err
				}
				touchedDaily[key] = true
				recordWindow(ts)
			}
			if err := old.Err(); err != nil {
				return err
			}
			if err := old.Close(); err != nil {
				return err
			}
		}
	}

	// 3. Upsert records AND keep FTS5 synchronized inside the exact same transaction.
	if s.compact && len(batch.Records) > 0 {
		for _, r := range batch.Records {
			if r.RecordID == "" {
				continue
			}
			touchedSessions[r.SessionID] = true
			if r.TS != nil {
				recordWindow(*r.TS)
			}
		}
		if err := s.writeFacts(ctx, tx, batch.Records, recordWindow); err != nil {
			return err
		}
	} else if len(batch.Records) > 0 {
		selExisting, err := tx.PrepareContext(ctx, `SELECT rowid_id, content, COALESCE(tool_name, ''), COALESCE(file_path, ''), ts FROM records WHERE record_id = ?`)
		if err != nil {
			return err
		}
		defer selExisting.Close()

		insRec, err := tx.PrepareContext(ctx, `
INSERT INTO records(
  record_id, evidence_id, session_id, host_id, seq, kind, role,
  tool_name, content, ts, is_error, file_path, change_kind, source_path, source_cursor
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`)
		if err != nil {
			return err
		}
		defer insRec.Close()

		updRec, err := tx.PrepareContext(ctx, `
UPDATE records SET
  evidence_id = ?, seq = ?, kind = ?, role = ?, tool_name = ?, content = ?,
  ts = COALESCE(?, ts), is_error = ?, file_path = ?, change_kind = ?, source_path = ?, source_cursor = ?
WHERE rowid_id = ?
`)
		if err != nil {
			return err
		}
		defer updRec.Close()

		insFTS, err := tx.PrepareContext(ctx, `INSERT INTO records_fts(rowid, content, tool_name, file_path) VALUES(?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insFTS.Close()

		delFTS, err := tx.PrepareContext(ctx, `DELETE FROM records_fts WHERE rowid = ?`)
		if err != nil {
			return err
		}
		defer delFTS.Close()

		saveOverview, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO record_overview
(record_id, command, skill, tool_tokens, schema_tokens, call_id) VALUES(?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer saveOverview.Close()

		for _, r := range batch.Records {
			if r.RecordID == "" {
				continue
			}
			touchedSessions[r.SessionID] = true
			if r.TS != nil {
				recordWindow(*r.TS)
			}
			var existingID int64
			var oldTS sql.NullInt64
			var oldContent, oldTool, oldFile string
			err := selExisting.QueryRowContext(ctx, r.RecordID).Scan(&existingID, &oldContent, &oldTool, &oldFile, &oldTS)
			recordWindow(oldTS.Int64)
			indexedContent := PrepareFTSText(r.Content)
			indexedTool := PrepareFTSText(r.ToolName)
			indexedFile := PrepareFTSText(r.FilePath)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				res, err := insRec.ExecContext(ctx,
					r.RecordID, nullStr(r.EvidenceID), r.SessionID, r.HostID, r.Seq,
					r.Kind, r.Role, nullStr(r.ToolName), r.Content, r.TS,
					boolInt(r.IsError), nullStr(r.FilePath), nullStr(r.ChangeKind),
					nullStr(r.SourcePath), nullStr(r.SourceCursor),
				)
				if err != nil {
					return fmt.Errorf("insert record %s: %w", r.RecordID, err)
				}
				rowID, err := res.LastInsertId()
				if err != nil {
					return err
				}
				if _, err := insFTS.ExecContext(ctx, rowID, indexedContent, indexedTool, indexedFile); err != nil {
					return fmt.Errorf("insert fts %s: %w", r.RecordID, err)
				}
			case err == nil:
				if _, err := updRec.ExecContext(ctx,
					nullStr(r.EvidenceID), r.Seq, r.Kind, r.Role, nullStr(r.ToolName), r.Content,
					r.TS, boolInt(r.IsError), nullStr(r.FilePath), nullStr(r.ChangeKind),
					nullStr(r.SourcePath), nullStr(r.SourceCursor), existingID,
				); err != nil {
					return fmt.Errorf("update record %s: %w", r.RecordID, err)
				}
				if oldContent != r.Content || oldTool != r.ToolName || oldFile != r.FilePath {
					if _, err := delFTS.ExecContext(ctx, existingID); err != nil {
						return fmt.Errorf("delete fts %s: %w", r.RecordID, err)
					}
					if _, err := insFTS.ExecContext(ctx, existingID, indexedContent, indexedTool, indexedFile); err != nil {
						return fmt.Errorf("reinsert fts %s: %w", r.RecordID, err)
					}
				}
			default:
				return err
			}
			if o := r.Overview; o != nil {
				if _, err := saveOverview.ExecContext(ctx, r.RecordID, o.Command, o.Skill, o.ToolTokens, o.SchemaTokens, o.CallID); err != nil {
					return fmt.Errorf("save overview %s: %w", r.RecordID, err)
				}
			} else if existingID != 0 {
				if _, err := tx.ExecContext(ctx, "DELETE FROM record_overview WHERE record_id=?", r.RecordID); err != nil {
					return err
				}
			}
		}
	}

	if batch.AfterRecordsHook != nil {
		if err := batch.AfterRecordsHook(); err != nil {
			return err
		}
	}

	// 4. Upsert raw usage_events, capturing prior (date_local, host_id, agent, ts) so cross-day
	// revisions recompute BOTH old and new usage_daily slices and invalidate both briefing windows.
	if len(batch.UsageEvents) > 0 {
		lookup := "SELECT date_local, host_id, agent, ts FROM usage_events WHERE usage_event_id=?"
		insert := "INSERT INTO usage_events(usage_event_id,record_id,session_id,"
		conflict := "ON CONFLICT(usage_event_id)"
		if s.leanUsage {
			lookup = "SELECT date_local,host_id,agent,ts FROM usage_facts WHERE suffix=? AND sid=?"
			insert = "INSERT INTO usage_facts(suffix,record_id,sid,"
			conflict = "ON CONFLICT(sid,suffix)"
		}
		selPrevUsage, err := tx.PrepareContext(ctx, lookup)
		if err != nil {
			return err
		}
		defer selPrevUsage.Close()

		stmt, err := tx.PrepareContext(ctx, insert+`host_id, agent, provider, model, ts, date_local, total_tokens,
  input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
  input_includes_cache, output_includes_reasoning, recorded_cost, recorded_currency, speed, cost_multiplier
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`+conflict+` DO UPDATE SET
  record_id = COALESCE(excluded.record_id, record_id),
  provider = COALESCE(excluded.provider, provider),
  model = COALESCE(excluded.model, model),
  ts = excluded.ts,
  date_local = excluded.date_local,
  total_tokens = excluded.total_tokens,
  input_tokens = excluded.input_tokens,
  output_tokens = excluded.output_tokens,
  cache_read_tokens = excluded.cache_read_tokens,
  cache_write_tokens = excluded.cache_write_tokens,
  reasoning_tokens = excluded.reasoning_tokens,
  input_includes_cache = excluded.input_includes_cache,
  output_includes_reasoning = excluded.output_includes_reasoning,
  speed = excluded.speed,
  cost_multiplier = excluded.cost_multiplier,
  recorded_cost = excluded.recorded_cost,
  recorded_currency = COALESCE(excluded.recorded_currency, recorded_currency)
`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		sessionKeys := map[string]int64{}
		for _, u := range batch.UsageEvents {
			if u.UsageEventID == "" {
				continue
			}
			var oldDate, oldHost, oldAgent string
			var oldTS int64
			key := u.UsageEventID
			var session any = u.SessionID
			args := []any{key}
			if s.leanUsage {
				sid, ok := sessionKeys[u.SessionID]
				if !ok {
					sid, err = usageSessionKey(ctx, tx, u)
					if err != nil {
						return err
					}
					sessionKeys[u.SessionID] = sid
				}
				key = usageSuffix(u.SessionID, key)
				session = sid
				args = []any{key, sid}
			}
			prevErr := selPrevUsage.QueryRowContext(ctx, args...).Scan(&oldDate, &oldHost, &oldAgent, &oldTS)
			if prevErr != nil && !errors.Is(prevErr, sql.ErrNoRows) {
				return prevErr
			}
			if prevErr == nil {
				if oldDate != "" {
					touchedDaily[dailyKey{date: oldDate, hostID: oldHost, agent: oldAgent}] = true
				}
				recordWindow(oldTS)
			}
			touchedSessions[u.SessionID] = true
			if u.DateLocal != "" {
				touchedDaily[dailyKey{date: u.DateLocal, hostID: u.HostID, agent: u.Agent}] = true
			}
			recordWindow(u.TS)
			if _, err := stmt.ExecContext(ctx,
				key, nullStr(u.RecordID), session, u.HostID, u.Agent,
				nullStr(u.Provider), nullStr(u.Model), u.TS, u.DateLocal, u.TotalTokens,
				u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ReasoningTokens,
				nullBoolInt(u.InputIncludesCache), nullBoolInt(u.OutputIncludesReasoning),
				u.RecordedCost, nullStr(u.RecordedCurrency), u.Speed, u.costMultiplier(),
			); err != nil {
				return fmt.Errorf("upsert usage_event %s: %w", u.UsageEventID, err)
			}
			// A single new event can extend an existing daily aggregate. Replays,
			// revisions and bulk imports still use the authoritative group-by.
			if prevErr == sql.ErrNoRows && len(batch.UsageEvents) == 1 && !batch.ReplaceSessionData && batch.ReplaceUsageFor == "" && u.DateLocal != "" {
				added, err := appendDailyUsage(ctx, tx, u, now, session, key, s.leanUsage)
				if err != nil {
					return err
				}
				if added {
					delete(touchedDaily, dailyKey{date: u.DateLocal, hostID: u.HostID, agent: u.Agent})
				}
			}
		}
		if batch.Peer == nil {
			for id := range recheck {
				if err := summarizeUsage(ctx, tx, sessionKeys[id]); err != nil {
					return err
				}
			}
		}
	}

	for _, sess := range batch.Sessions {
		if sess.SessionID != "" {
			if err := refreshTrigger(ctx, tx, sess.SessionID); err != nil {
				return err
			}
		}
	}

	// 5. Recompute cached session usage totals from usage_events and mark activities + tasks dirty for touched sessions.
	for sid := range touchedSessions {
		// A transcript-only append preserves the existing totals. Replacements
		// can remove events or recreate the header even with an empty delta.
		if batch.ReplaceSessionData || batch.ReplaceUsageFor != "" || len(batch.UsageEvents) != 0 {
			if err := recomputeSessionUsageTx(ctx, tx, sid); err != nil {
				return err
			}
		}
		if batch.Peer != nil {
			if checks := batch.Peer.Summaries[sid]; checks != nil {
				if _, err := tx.ExecContext(ctx, "INSERT INTO retained_sessions VALUES(?,?)", sid, checks); err != nil {
					return err
				}
				continue
			}
			if recheck[sid] {
				var key int64
				if err := tx.QueryRowContext(ctx, "SELECT id FROM record_sessions WHERE session_id=?", sid).Scan(&key); err != nil {
					return err
				}
				if err := s.summarize(ctx, tx, key, sid); err != nil {
					return err
				}
				continue
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM activities WHERE session_id = ?`, sid); err != nil {
			return err
		}
	}
	if len(touchedSessions) > 0 || edgesChanged {
		if err := markTasksDirty(ctx, tx); err != nil {
			return err
		}
	}

	// 6. Recompute rebuildable usage_daily cache for touched (date, host, agent) slices.
	for dk := range touchedDaily {
		if err := recomputeDailyUsageTx(ctx, tx, dk.date, dk.hostID, dk.agent, now); err != nil {
			return err
		}
	}

	// 7. Upsert source_cursors atomically with data.
	if len(batch.Cursors) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO source_cursors(
  host_id, agent, source_path, inode, source_kind, byte_offset, file_size,
  mtime_ns, wal_mtime_ns, wal_size, cursor_token, line_count, status, updated_at
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(host_id, agent, source_path, inode) DO UPDATE SET
  source_kind = excluded.source_kind,
  byte_offset = excluded.byte_offset,
  file_size = excluded.file_size,
  mtime_ns = excluded.mtime_ns,
  wal_mtime_ns = excluded.wal_mtime_ns,
  wal_size = excluded.wal_size,
  cursor_token = COALESCE(excluded.cursor_token, source_cursors.cursor_token),
  line_count = excluded.line_count,
  status = excluded.status,
  updated_at = excluded.updated_at
`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range batch.Cursors {
			ts := c.UpdatedAt
			if ts == 0 {
				ts = now
			}
			if _, err := stmt.ExecContext(ctx,
				c.HostID, c.Agent, c.SourcePath, c.Inode, defaultStr(c.SourceKind, "jsonl"),
				c.ByteOffset, c.FileSize, c.MtimeNs, c.WalMtimeNs, c.WalSize,
				nullStr(c.CursorToken), c.LineCount, defaultStr(c.Status, "active"), ts,
			); err != nil {
				return fmt.Errorf("upsert cursor %s: %w", c.SourcePath, err)
			}
		}
	}

	// 8. Mark any existing briefing whose window overlaps newly ingested events as stale.
	if minTS > 0 && maxTS > 0 {
		if _, err := tx.ExecContext(ctx, `
UPDATE briefings
SET generation_status = 'stale', updated_at = ?
WHERE window_start <= ? AND window_end >= ? AND generation_status IN ('ready', 'structured')
`, now, maxTS, minTS); err != nil {
			return fmt.Errorf("mark stale briefings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM briefing_day_facts WHERE start_ms<=? AND end_ms>=?`, maxTS, minTS); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE briefings SET needs_check=needs_check+1
 WHERE window_start<=? AND window_end>=? AND generation_status IN ('summarized','empty','failed','local')`, maxTS, minTS); err != nil {
			return err
		}
	} else if len(touchedSessions) > 0 || edgesChanged {
		if err := invalidateAllDayFacts(ctx, tx); err != nil {
			return err
		}
	}

	return tx.Commit()
}

const usageSelect = `SELECT usage_event_id,coalesce(record_id,''),session_id,host_id,agent,coalesce(provider,''),coalesce(model,''),ts,date_local,
    total_tokens,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,input_includes_cache,output_includes_reasoning,recorded_cost,coalesce(recorded_currency,''),speed`

func (u *UsageEventRow) scanUsage(rows *sql.Rows) error {
	return rows.Scan(&u.UsageEventID, &u.RecordID, &u.SessionID, &u.HostID, &u.Agent, &u.Provider, &u.Model, &u.TS, &u.DateLocal,
		&u.TotalTokens, &u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheWriteTokens, &u.ReasoningTokens, &u.InputIncludesCache, &u.OutputIncludesReasoning, &u.RecordedCost, &u.RecordedCurrency, &u.Speed)
}

// Codex checkpoints can revise earlier events. Only switch a replay to an
// append when every stored event is an exact prefix of the new projection.
// Any correction, removal or reordering keeps the full replacement path.
func (b *IngestBatch) trimUsageReplay(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, usageSelect+` FROM usage_events WHERE session_id=? ORDER BY rowid`, b.ReplaceUsageFor)
	if err != nil {
		return err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var u UsageEventRow
		if err := u.scanUsage(rows); err != nil {
			return err
		}
		if i >= len(b.UsageEvents) || !reflect.DeepEqual(u, b.UsageEvents[i]) {
			return nil
		}
		i++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	b.UsageEvents = b.UsageEvents[i:]
	b.ReplaceUsageFor = ""
	return nil
}

func recomputeSessionUsageTx(ctx context.Context, tx *sql.Tx, sessionID string) error {
	_, err := tx.ExecContext(ctx, `
UPDATE sessions SET (input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, estimated_cost_usd) =
 (SELECT SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens), SUM(reasoning_tokens),
         SUM(CASE WHEN recorded_currency IS NULL OR recorded_currency IN ('','USD') THEN recorded_cost END)
  FROM usage_events WHERE session_id = ?)
WHERE session_id = ?
`, sessionID, sessionID)
	return err
}

// COALESCE(a+b,a,b) preserves SUM's NULL semantics, including two unknowns.
// Check session membership through the session index, not the whole day.
func appendDailyUsage(ctx context.Context, tx *sql.Tx, u UsageEventRow, now int64, session any, key string, lean bool) (bool, error) {
	table, sid, event := "usage_events", "session_id", "usage_event_id"
	if lean {
		table, sid, event = "usage_facts", "sid", "suffix"
	}
	res, err := tx.ExecContext(ctx, `
UPDATE usage_daily AS d SET
 input_tokens=COALESCE(d.input_tokens+x.i,d.input_tokens,x.i),
 output_tokens=COALESCE(d.output_tokens+x.o,d.output_tokens,x.o),
 cache_read_tokens=COALESCE(d.cache_read_tokens+x.r,d.cache_read_tokens,x.r),
 cache_write_tokens=COALESCE(d.cache_write_tokens+x.w,d.cache_write_tokens,x.w),
 reasoning_tokens=COALESCE(d.reasoning_tokens+x.reason,d.reasoning_tokens,x.reason),
 total_tokens=COALESCE(d.total_tokens+x.tokens,d.total_tokens,x.tokens),
 recorded_cost_usd=COALESCE(d.recorded_cost_usd+x.usd,d.recorded_cost_usd,x.usd),
 estimated_cost_usd=COALESCE(d.estimated_cost_usd+x.usd,d.estimated_cost_usd,x.usd),
 session_count=d.session_count+NOT EXISTS (
   SELECT 1 FROM `+table+` p INDEXED BY idx_usage_events_session WHERE p.`+sid+`=? AND p.date_local=d.date AND p.host_id=d.host_id
   AND p.agent=d.agent AND COALESCE(p.model,'')=d.model AND p.`+event+`<>?),
 updated_at=?
FROM (SELECT input_tokens i,output_tokens o,cache_read_tokens r,cache_write_tokens w,reasoning_tokens reason,
 `+EventTokensSQL+` AS tokens, cost_multiplier, speed,
 `+RecordedUSDSQL+` AS usd
 FROM `+table+` WHERE `+sid+`=? AND `+event+`=?) x
WHERE d.date=? AND d.host_id=? AND d.agent=? AND d.model=?
 AND d.cost_multiplier=x.cost_multiplier AND d.has_recorded=(x.usd IS NOT NULL) AND d.speed=x.speed`,
		session, key, now, session, key, u.DateLocal, u.HostID, u.Agent, u.Model)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func recomputeDailyUsageTx(ctx context.Context, tx *sql.Tx, date, hostID, agent string, now int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_daily WHERE date = ? AND host_id = ? AND agent = ?`, date, hostID, agent); err != nil {
		return err
	}
	// One session can contribute several price groups on the same model/day.
	// Assign its count to the first event, matching the single-append path.
	_, err := tx.ExecContext(ctx, `
WITH events AS (
 SELECT COALESCE(model,'') AS model_id, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
        `+EventTokensSQL+` AS tokens, `+RecordedUSDSQL+` AS usd, cost_multiplier, speed,
        ROW_NUMBER() OVER (PARTITION BY session_id,COALESCE(model,'') ORDER BY rowid) AS session_event
 FROM usage_events WHERE date_local = ? AND host_id = ? AND agent = ?
)
INSERT INTO usage_daily(
  date, host_id, agent, model, input_tokens, output_tokens, cache_read_tokens,
  cache_write_tokens, reasoning_tokens, total_tokens, recorded_cost_usd, estimated_cost_usd, session_count, updated_at,
  cost_multiplier, has_recorded, speed
)
SELECT ?, ?, ?, model_id, SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens),
       SUM(reasoning_tokens), SUM(tokens), SUM(usd), SUM(usd), SUM(session_event=1), ?, cost_multiplier, usd IS NOT NULL, speed
FROM events GROUP BY model_id, cost_multiplier, usd IS NOT NULL, speed
`, date, hostID, agent, date, hostID, agent, now)
	return err
}

// Search performs FTS5 search supporting CJK keywords, file paths, and error codes.
func (s *Store) Search(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	s.storageMu.RLock()
	defer s.storageMu.RUnlock()
	if !s.FullText() {
		return s.metadataSearch(ctx, q)
	}
	ftsExpr := BuildFTSQuery(q.Query)
	if ftsExpr == "" {
		if s.compact {
			return s.metadataSearch(ctx, q)
		}
		return nil, nil
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{ftsExpr}
	// Apply filters before limiting candidates so a busy source cannot mask
	// another host's matches. Keep the unfiltered record scan rowid-ordered.
	from := " FROM records_fts"
	selectIDs := "SELECT records_fts.rowid AS rid"
	order := " ORDER BY records_fts.rowid DESC LIMIT ?"
	hidden, filterArgs := q.Filter.HiddenSQL()
	if q.HostID != "" || q.Agent != "" || q.GroupSessions || hidden != "" {
		from += " JOIN records r ON r.rowid_id = records_fts.rowid"
	}
	if q.Agent != "" {
		from += " JOIN sessions s ON s.session_id = r.session_id"
	}
	from += " WHERE records_fts MATCH ?"
	if q.HostID != "" {
		from += " AND r.host_id = ?"
		args = append(args, q.HostID)
	}
	if q.Agent != "" {
		from += " AND s.agent = ?"
		args = append(args, q.Agent)
	}
	if hidden != "" {
		from += " AND r.session_id NOT IN (" + hidden + ")"
		args = append(args, filterArgs...)
	}
	if q.GroupSessions {
		// SQLite returns the bare rowid from the row supplying the single MAX.
		selectIDs = "SELECT r.rowid_id AS rid, MAX(COALESCE(r.ts, 0)) AS latest"
		order = " GROUP BY r.session_id ORDER BY latest DESC, rid DESC LIMIT ?"
		args = append(args, limit)
	} else {
		args = append(args, max(limit*10, 200))
	}
	args = append(args, limit)
	sqlStr := "WITH matched AS (" + selectIDs + from + order + `)
SELECT r.record_id, COALESCE(r.evidence_id, ''), r.session_id, r.host_id,
       COALESCE(s.native_id, ''), COALESCE(s.cwd, ''),
       COALESCE(s.agent, ''), COALESCE(s.title, ''), COALESCE(s.repo_root, ''),
       r.kind, COALESCE(r.role, ''), COALESCE(r.tool_name, ''), COALESCE(r.file_path, ''),
       r.content, r.ts
FROM matched m
JOIN records r ON r.rowid_id = m.rid
LEFT JOIN sessions s ON s.session_id = r.session_id
ORDER BY COALESCE(r.ts, 0) DESC, r.rowid_id DESC
LIMIT ?`

	rows, err := s.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("fts search: %w", err)
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		var ts sql.NullInt64
		if err := rows.Scan(
			&h.RecordID, &h.EvidenceID, &h.SessionID, &h.HostID,
			&h.NativeID, &h.Cwd, &h.Agent, &h.Title, &h.RepoRoot, &h.Kind, &h.Role,
			&h.ToolName, &h.FilePath, &h.Content, &ts,
		); err != nil {
			return nil, err
		}
		if ts.Valid {
			v := ts.Int64
			h.TS = &v
		}
		if q.GroupSessions {
			h.Content = searchExcerpt(h.Content, q.Query)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.compact && len(hits) < limit {
		meta, err := s.metadataSearch(ctx, q)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, h := range hits {
			seen[h.SessionID] = true
		}
		for _, h := range meta {
			if !seen[h.SessionID] {
				hits = append(hits, h)
				if len(hits) == limit {
					break
				}
			}
		}
	}
	return hits, nil
}

// ListDailyUsage returns pre-aggregated daily usage rows since startDate (YYYY-MM-DD).
func (s *Store) ListDailyUsage(ctx context.Context, startDate string) ([]DailyUsageRow, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT date, host_id, agent, model, input_tokens, output_tokens, cache_read_tokens,
       cache_write_tokens, reasoning_tokens, total_tokens, recorded_cost_usd, estimated_cost_usd,
       session_count, updated_at, cost_multiplier, speed
FROM usage_daily
WHERE date >= ?
ORDER BY date DESC, host_id, agent, model, cost_multiplier, has_recorded, speed
`, startDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyUsageRow
	for rows.Next() {
		var r DailyUsageRow
		var inTok, outTok, crTok, cwTok, reasTok, totTok sql.NullInt64
		var recCost, estCost sql.NullFloat64
		if err := rows.Scan(
			&r.Date, &r.HostID, &r.Agent, &r.Model,
			&inTok, &outTok, &crTok, &cwTok, &reasTok, &totTok,
			&recCost, &estCost, &r.SessionCount, &r.UpdatedAt, &r.CostMultiplier, &r.Speed,
		); err != nil {
			return nil, err
		}
		r.InputTokens = nullIntPtr(inTok)
		r.OutputTokens = nullIntPtr(outTok)
		r.CacheReadTokens = nullIntPtr(crTok)
		r.CacheWriteTokens = nullIntPtr(cwTok)
		r.ReasoningTokens = nullIntPtr(reasTok)
		r.TotalTokens = nullIntPtr(totTok)
		r.RecordedCostUSD = nullFloatPtr(recCost)
		r.EstimatedCostUSD = nullFloatPtr(estCost)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSession returns one session header by canonical session_id.
func (s *Store) GetSession(ctx context.Context, sessionID string) (*SessionRow, error) {
	return getSession(ctx, s.db, sessionID)
}

func getSession(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sessionID string) (*SessionRow, error) {
	var r SessionRow
	var cwd, repo, branch, prov, model, parent, src sql.NullString
	var isSub int
	var inTok, outTok, crTok, cwTok, reasTok sql.NullInt64
	var cost sql.NullFloat64
	err := db.QueryRowContext(ctx, `
SELECT session_id, host_id, agent, native_id, title, cwd, repo_root, git_branch,
       provider, model, parent_session_id, is_subagent, started_at, updated_at,
       input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
       reasoning_tokens, estimated_cost_usd, last_outcome, source_path, session_role, speed, persistent
FROM sessions WHERE session_id = ?
`, sessionID).Scan(
		&r.SessionID, &r.HostID, &r.Agent, &r.NativeID, &r.Title,
		&cwd, &repo, &branch, &prov, &model, &parent, &isSub,
		&r.StartedAt, &r.UpdatedAt, &inTok, &outTok, &crTok, &cwTok,
		&reasTok, &cost, &r.LastOutcome, &src, &r.Role, &r.Speed, &r.Persistent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Cwd, r.RepoRoot, r.GitBranch = cwd.String, repo.String, branch.String
	r.Provider, r.Model, r.ParentSessionID, r.SourcePath = prov.String, model.String, parent.String, src.String
	r.IsSubagent = isSub != 0
	r.InputTokens = nullIntPtr(inTok)
	r.OutputTokens = nullIntPtr(outTok)
	r.CacheReadTokens = nullIntPtr(crTok)
	r.CacheWriteTokens = nullIntPtr(cwTok)
	r.ReasoningTokens = nullIntPtr(reasTok)
	r.EstimatedCostUSD = nullFloatPtr(cost)
	return &r, nil
}

// ActivityInputs reads the session and records in the transaction that replaces
// its activities. A concurrent ingest must invalidate the replacement, not the old rows.
func ActivityInputs(ctx context.Context, tx *sql.Tx, id string) (*SessionRow, []RecordRow, error) {
	session, err := getSession(ctx, tx, id)
	if err != nil || session == nil {
		return nil, nil, err
	}
	records, err := listSessionRecords(ctx, tx, id)
	return session, records, err
}

// ListSessionRecords returns ordered records for one session.
func (s *Store) ListSessionRecords(ctx context.Context, sessionID string) ([]RecordRow, error) {
	return listSessionRecords(ctx, s.db, sessionID)
}

func listSessionRecords(ctx context.Context, db libraryQuery, sessionID string) ([]RecordRow, error) {
	rows, err := db.QueryContext(ctx, `
SELECT record_id, COALESCE(evidence_id, ''), session_id, host_id, seq, kind, role,
       COALESCE(tool_name, ''), content, ts, is_error, COALESCE(file_path, ''),
       COALESCE(change_kind, ''), COALESCE(source_path, ''), COALESCE(source_cursor, ''),digest,body_size
FROM record_projection
WHERE session_id = ?
ORDER BY seq ASC, rowid_id ASC
`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecordRow
	for rows.Next() {
		var r RecordRow
		var ts sql.NullInt64
		var isErr int
		if err := rows.Scan(
			&r.RecordID, &r.EvidenceID, &r.SessionID, &r.HostID, &r.Seq,
			&r.Kind, &r.Role, &r.ToolName, &r.Content, &ts, &isErr,
			&r.FilePath, &r.ChangeKind, &r.SourcePath, &r.SourceCursor, &r.Digest, &r.BodySize,
		); err != nil {
			return nil, err
		}
		if len(r.Digest) == 0 {
			r.BodySize = 0
		}
		if ts.Valid {
			v := ts.Int64
			r.TS = &v
		}
		r.IsError = isErr != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordPresence inserts a lock/unlock/sleep/wake event for morning briefing windows.
func (s *Store) RecordPresence(ctx context.Context, event string, ts int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO device_presence(event, ts) VALUES(?, ?)`, event, ts)
	return err
}

// UpsertBriefing stores or refreshes one read-only briefing.
func (s *Store) UpsertBriefing(ctx context.Context, b BriefingRow) error {
	now := time.Now().UnixMilli()
	if b.CreatedAt == 0 {
		b.CreatedAt = now
	}
	if b.UpdatedAt == 0 {
		b.UpdatedAt = now
	}
	coverage, err := optionalReportJSON(b.WorkCoverage)
	if err != nil {
		return err
	}
	usage, err := optionalReportJSON(b.Usage)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO briefings(
  id, kind, window_start, window_end, coverage_json, evidence_json,
  markdown, source_revision, generation_status, llm_model, created_at, updated_at, freshness, omitted_count, body_source, fallback_reason, work_coverage_json, usage_json, needs_check
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
 ?, ?, ? != COALESCE((SELECT value FROM engine_state WHERE key='tasks_dirty_gen'),0))
ON CONFLICT(id) DO UPDATE SET
  window_start = excluded.window_start,
  window_end = excluded.window_end,
  coverage_json = excluded.coverage_json,
  evidence_json = excluded.evidence_json,
  markdown = excluded.markdown,
  source_revision = excluded.source_revision,
  generation_status = excluded.generation_status,
  llm_model = excluded.llm_model,
  freshness = excluded.freshness,
  omitted_count = excluded.omitted_count,
  body_source = excluded.body_source,
  fallback_reason = excluded.fallback_reason,
  work_coverage_json = excluded.work_coverage_json,
  usage_json = excluded.usage_json,
  needs_check = excluded.needs_check,
  updated_at = excluded.updated_at
`, b.ID, b.Kind, b.WindowStart, b.WindowEnd, b.CoverageJSON, b.EvidenceJSON,
		b.Markdown, b.SourceRevision, b.GenerationStatus, nullStr(b.LLMModel), b.CreatedAt, b.UpdatedAt, b.Freshness, b.OmittedCount, b.BodySource, b.FallbackReason, coverage, usage, b.InputGeneration)
	return err
}

const briefingColumns = `id, kind, window_start, window_end, coverage_json, evidence_json,
 markdown, source_revision, generation_status, COALESCE(llm_model, ''), created_at, updated_at,
 freshness, omitted_count, body_source, fallback_reason, work_coverage_json, usage_json`

func scanBriefing(row interface{ Scan(...any) error }) (BriefingRow, error) {
	var b BriefingRow
	var coverage, usage sql.NullString
	err := row.Scan(
		&b.ID, &b.Kind, &b.WindowStart, &b.WindowEnd, &b.CoverageJSON, &b.EvidenceJSON,
		&b.Markdown, &b.SourceRevision, &b.GenerationStatus, &b.LLMModel, &b.CreatedAt, &b.UpdatedAt,
		&b.Freshness, &b.OmittedCount, &b.BodySource, &b.FallbackReason, &coverage, &usage,
	)
	if err == nil && coverage.Valid {
		err = json.Unmarshal([]byte(coverage.String), &b.WorkCoverage)
	}
	if err == nil && usage.Valid {
		err = json.Unmarshal([]byte(usage.String), &b.Usage)
	}
	return b, err
}

// GetBriefing returns one read-only briefing by id.
func (s *Store) GetBriefing(ctx context.Context, id string) (*BriefingRow, error) {
	b, err := scanBriefing(s.db.QueryRowContext(ctx, "SELECT "+briefingColumns+" FROM briefings WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.CurrentCoverageJSON, err = s.currentCoverage(ctx)
	return &b, err
}

// ListBriefings returns recent briefings optionally filtered by kind.
func (s *Store) ListBriefings(ctx context.Context, kind string, limit int) ([]BriefingRow, error) {
	return s.listBriefings(ctx, kind, limit, false)
}

// ListReports excludes old calendar checklists before the history limit is applied.
func (s *Store) ListReports(ctx context.Context, kind string, limit int) ([]BriefingRow, error) {
	return s.listBriefings(ctx, kind, limit, true)
}

func (s *Store) listBriefings(ctx context.Context, kind string, limit int, reportsOnly bool) ([]BriefingRow, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := "SELECT " + briefingColumns + " FROM briefings WHERE 1=1"
	var args []any
	if kind != "" {
		query += " AND kind = ?"
		args = append(args, kind)
	}
	if reportsOnly {
		query += " AND generation_status IN ('summarized','empty','failed','local')"
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY window_start DESC, updated_at DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BriefingRow
	for rows.Next() {
		b, err := scanBriefing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	current, err := s.currentCoverage(ctx)
	for i := range out {
		out[i].CurrentCoverageJSON = current
	}
	return out, err
}

func markTasksDirty(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO engine_state(key, value) VALUES('tasks_dirty_gen', 1)
ON CONFLICT(key) DO UPDATE SET value = engine_state.value + 1`)
	return err
}

// Graph edits without a reliable time window can regroup work across days.
func invalidateTaskGraph(ctx context.Context, tx *sql.Tx) error {
	if err := markTasksDirty(ctx, tx); err != nil {
		return err
	}
	return invalidateAllDayFacts(ctx, tx)
}

func invalidateAllDayFacts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM briefing_day_facts;
UPDATE briefings SET needs_check=needs_check+1
 WHERE generation_status IN ('summarized','empty','failed','local')`)
	return err
}

// SetTaskOverride pins one activity_id to a user-chosen task_id.
func (s *Store) SetTaskOverride(ctx context.Context, activityID, taskID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_overrides(activity_id, task_id, updated_at) VALUES(?, ?, ?)
ON CONFLICT(activity_id) DO UPDATE SET task_id = excluded.task_id, updated_at = excluded.updated_at
`, activityID, taskID, time.Now().UnixMilli()); err != nil {
		return err
	}
	if err := invalidateTaskGraph(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// PrepareFTSText spaces CJK runes so SQLite unicode61 matches arbitrary-length CJK substrings
// alongside Latin identifiers, paths, and error codes.
func PrepareFTSText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + len(s)/4)
	prevCJK := false
	for _, r := range s {
		if isCJKRune(r) {
			if b.Len() > 0 && !prevCJK {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			b.WriteByte(' ')
			prevCJK = true
		} else {
			b.WriteRune(r)
			prevCJK = false
		}
	}
	return b.String()
}

// BuildFTSQuery converts raw user search text (Chinese keywords, paths, error codes) into a safe FTS5 MATCH expression.
func BuildFTSQuery(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	var terms []string
	for _, f := range fields {
		tokens := splitSearchTokens(f)
		if len(tokens) == 0 {
			continue
		}
		terms = append(terms, quoteFTS(strings.Join(tokens, " ")))
	}
	return strings.Join(terms, " AND ")
}

func splitSearchTokens(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case isCJKRune(r):
			flush()
			out = append(out, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return out
}

func quoteFTS(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func isCJKRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func defaultStr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullBoolInt(b *bool) any {
	if b == nil {
		return nil
	}
	return boolInt(*b)
}

func nullIntPtr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func nullFloatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

func migrateUsageDailyTotalTokens(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	hasCol := false
	rows, err := tx.Query("PRAGMA table_info(usage_daily)")
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "total_tokens" {
			hasCol = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasCol {
		if _, err := tx.Exec("ALTER TABLE usage_daily ADD COLUMN total_tokens INTEGER"); err != nil {
			return err
		}
	}
	// Self-healing backfill: skips already-populated rows and recovers if a prior startup failed before backfill.
	if _, err := tx.Exec(`
UPDATE usage_daily
SET total_tokens = COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)
  + CASE WHEN agent = 'codex' THEN 0 ELSE COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0) END
WHERE total_tokens IS NULL
  AND (input_tokens IS NOT NULL OR output_tokens IS NOT NULL OR cache_read_tokens IS NOT NULL OR cache_write_tokens IS NOT NULL)
`); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkAllActiveBriefingsStale marks recent briefings stale when host coverage changes (e.g. online/offline).
func (s *Store) MarkAllActiveBriefingsStale(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE briefings
SET generation_status = 'stale', updated_at = ?
WHERE generation_status IN ('ready', 'structured')
`, time.Now().UnixMilli())
	return err
}
