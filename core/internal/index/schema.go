package index

const dailySchema = `CREATE TABLE IF NOT EXISTS usage_daily (
  date                TEXT NOT NULL,
  host_id             TEXT NOT NULL,
  agent               TEXT NOT NULL,
  model               TEXT NOT NULL DEFAULT '',
  input_tokens        INTEGER,
  output_tokens       INTEGER,
  cache_read_tokens   INTEGER,
  cache_write_tokens  INTEGER,
  reasoning_tokens    INTEGER,
  total_tokens        INTEGER,
  recorded_cost_usd   REAL,
  estimated_cost_usd  REAL,
  session_count       INTEGER NOT NULL DEFAULT 0,
  updated_at          INTEGER NOT NULL,
  cost_multiplier     REAL NOT NULL DEFAULT 1,
  has_recorded        INTEGER NOT NULL DEFAULT 0,
  speed               TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (date, host_id, agent, model, cost_multiplier, has_recorded, speed)
);`

const schemaSQL = `
CREATE TABLE IF NOT EXISTS hosts (
  host_id       TEXT PRIMARY KEY,
  label         TEXT NOT NULL,
  kind          TEXT NOT NULL,
  ssh_alias     TEXT,
  enabled       INTEGER NOT NULL DEFAULT 1,
  status        TEXT NOT NULL DEFAULT 'unknown',
  last_sync_at  INTEGER,
  last_error    TEXT
);

CREATE TABLE IF NOT EXISTS peer_transfers (
 id INTEGER PRIMARY KEY, host_id TEXT NOT NULL, started_ms INTEGER NOT NULL,
 elapsed_ms INTEGER NOT NULL, bytes INTEGER NOT NULL, attempt INTEGER NOT NULL,
 page_limit INTEGER NOT NULL, after_revision INTEGER NOT NULL, sessions INTEGER NOT NULL,
 result TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS trim_peer_transfers AFTER INSERT ON peer_transfers BEGIN
 DELETE FROM peer_transfers WHERE id<=new.id-1000;
END;

CREATE TABLE IF NOT EXISTS peer_sync (
 host_id TEXT PRIMARY KEY, scope TEXT NOT NULL, epoch TEXT NOT NULL, revision INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS peer_members (
 session_id TEXT PRIMARY KEY, host_id TEXT NOT NULL, epoch TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS peer_members_host ON peer_members(host_id,epoch);

CREATE TABLE IF NOT EXISTS remote_progress (
  host_id TEXT PRIMARY KEY,
  attempted_at INTEGER NOT NULL,
  scanned INTEGER NOT NULL,
  updated INTEGER NOT NULL,
  records INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS source_cursors (
  host_id       TEXT NOT NULL,
  agent         TEXT NOT NULL,
  source_path   TEXT NOT NULL,
  inode         TEXT NOT NULL DEFAULT '',
  source_kind   TEXT NOT NULL DEFAULT 'jsonl',
  byte_offset   INTEGER NOT NULL DEFAULT 0,
  file_size     INTEGER NOT NULL DEFAULT 0,
  mtime_ns      INTEGER NOT NULL DEFAULT 0,
  wal_mtime_ns  INTEGER NOT NULL DEFAULT 0,
  wal_size      INTEGER NOT NULL DEFAULT 0,
  cursor_token  TEXT,
  line_count    INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'active',
  updated_at    INTEGER NOT NULL,
  PRIMARY KEY (host_id, agent, source_path, inode)
);
CREATE INDEX IF NOT EXISTS idx_source_cursors_host_path ON source_cursors(host_id, agent, source_path);

CREATE TABLE IF NOT EXISTS sessions (
  session_id          TEXT PRIMARY KEY,
  host_id             TEXT NOT NULL,
  agent               TEXT NOT NULL,
  native_id           TEXT NOT NULL,
  title               TEXT NOT NULL,
  cwd                 TEXT,
  repo_root           TEXT,
  git_branch          TEXT,
  provider            TEXT,
  model               TEXT,
  speed               TEXT NOT NULL DEFAULT '',
  persistent          INTEGER NOT NULL DEFAULT 0,
  parent_session_id   TEXT,
  is_subagent         INTEGER NOT NULL DEFAULT 0,
  session_role        TEXT NOT NULL DEFAULT 'unknown',
  trigger_source      TEXT NOT NULL DEFAULT 'unknown',
  started_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL,
  input_tokens        INTEGER,
  output_tokens       INTEGER,
  cache_read_tokens   INTEGER,
  cache_write_tokens  INTEGER,
  reasoning_tokens    INTEGER,
  estimated_cost_usd  REAL,
  last_outcome        TEXT NOT NULL DEFAULT 'unknown',
  source_path         TEXT
);
CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_sessions_repo ON sessions(host_id, repo_root, updated_at DESC);

CREATE TABLE IF NOT EXISTS session_edges (
  evidence_id      TEXT PRIMARY KEY,
  from_session_id  TEXT NOT NULL,
  to_session_id    TEXT NOT NULL,
  edge_type        TEXT NOT NULL,
  confidence       TEXT NOT NULL,
  ts               INTEGER
);

` + dailySchema + `

CREATE TABLE IF NOT EXISTS activities (
  activity_id       TEXT PRIMARY KEY,
  session_id        TEXT NOT NULL,
  host_id           TEXT NOT NULL,
  repo_root         TEXT,
  git_branch        TEXT,
  started_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  start_seq         INTEGER NOT NULL,
  end_seq           INTEGER NOT NULL,
  outcome           TEXT NOT NULL DEFAULT 'unknown',
  files_json        TEXT NOT NULL DEFAULT '[]',
  evidence_json     TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_activities_session ON activities(session_id, started_at);
CREATE INDEX IF NOT EXISTS idx_activities_time ON activities(updated_at DESC);

CREATE TABLE IF NOT EXISTS review_cache (
  fingerprint TEXT PRIMARY KEY,
  phase TEXT NOT NULL,
  ended_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_review_cache_end ON review_cache(ended_at);

CREATE TABLE IF NOT EXISTS tasks (
  task_id           TEXT PRIMARY KEY,
  title             TEXT NOT NULL,
  host_id           TEXT NOT NULL,
  repo_root         TEXT,
  git_branch        TEXT,
  status            TEXT NOT NULL,
  started_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  evidence_json     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_updated ON tasks(updated_at DESC);

CREATE TABLE IF NOT EXISTS task_activities (
  task_id      TEXT NOT NULL,
  activity_id  TEXT NOT NULL,
  assigned_by  TEXT NOT NULL DEFAULT 'auto',
  updated_at   INTEGER NOT NULL,
  PRIMARY KEY (task_id, activity_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_task_activities_activity ON task_activities(activity_id);

CREATE TABLE IF NOT EXISTS task_overrides (
  activity_id  TEXT PRIMARY KEY,
  task_id      TEXT NOT NULL,
  updated_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS device_presence (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  event       TEXT NOT NULL,
  ts          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS briefings (
  id                 TEXT PRIMARY KEY,
  kind               TEXT NOT NULL,
  window_start       INTEGER NOT NULL,
  window_end         INTEGER NOT NULL,
  coverage_json      TEXT NOT NULL,
  evidence_json      TEXT NOT NULL,
  markdown           TEXT NOT NULL,
  source_revision    TEXT NOT NULL,
  generation_status  TEXT NOT NULL DEFAULT 'ready',
  llm_model          TEXT,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_briefings_kind_time ON briefings(kind, window_start DESC);

CREATE TABLE IF NOT EXISTS briefing_day_facts (
  id        TEXT PRIMARY KEY,
  start_ms  INTEGER NOT NULL,
  end_ms    INTEGER NOT NULL,
  scope     TEXT NOT NULL,
  data      BLOB NOT NULL
);


-- Derived rollups only. Source changes invalidate the corresponding session
-- in the same transaction, including replacements, deletes and rollbacks.
CREATE TABLE IF NOT EXISTS session_insights (
  session_id TEXT PRIMARY KEY REFERENCES sessions(session_id) ON DELETE CASCADE,
  body BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS scheduled_reports (
  id TEXT PRIMARY KEY,
  revision TEXT NOT NULL DEFAULT '',
  due_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS engine_state (
  key   TEXT PRIMARY KEY,
  value INTEGER NOT NULL
);
`

const ftsSchema = `CREATE VIRTUAL TABLE IF NOT EXISTS records_fts USING fts5(
  content,
  tool_name,
  file_path,
  content='',
  contentless_delete=1,
  tokenize='unicode61'
);

`

const legacyRecords = `CREATE TABLE IF NOT EXISTS records (
  rowid_id       INTEGER PRIMARY KEY AUTOINCREMENT,
  record_id      TEXT NOT NULL UNIQUE,
  evidence_id    TEXT,
  session_id     TEXT NOT NULL,
  host_id        TEXT NOT NULL,
  seq            INTEGER NOT NULL,
  kind           TEXT NOT NULL,
  role           TEXT NOT NULL,
  tool_name      TEXT,
  content        TEXT NOT NULL,
  ts             INTEGER,
  is_error       INTEGER NOT NULL DEFAULT 0,
  file_path      TEXT,
  change_kind    TEXT,
  source_path    TEXT,
  source_cursor  TEXT
);
CREATE INDEX IF NOT EXISTS idx_records_session_seq ON records(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_records_evidence ON records(evidence_id);
CREATE INDEX IF NOT EXISTS idx_records_ts ON records(ts DESC);

CREATE TABLE IF NOT EXISTS record_overview (
  record_id TEXT PRIMARY KEY REFERENCES records(record_id) ON DELETE CASCADE,
  command TEXT NOT NULL,
  skill TEXT NOT NULL,
  tool_tokens INTEGER NOT NULL,
  schema_tokens INTEGER NOT NULL,
  call_id TEXT NOT NULL
) WITHOUT ROWID;

CREATE TRIGGER IF NOT EXISTS invalidate_records_insert AFTER INSERT ON records BEGIN
  DELETE FROM session_insights WHERE session_id=NEW.session_id;
END;
CREATE TRIGGER IF NOT EXISTS invalidate_records_delete AFTER DELETE ON records BEGIN
  DELETE FROM session_insights WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS invalidate_records_update AFTER UPDATE ON records BEGIN
  DELETE FROM session_insights WHERE session_id IN (OLD.session_id, NEW.session_id);
END;

CREATE VIEW IF NOT EXISTS record_projection AS SELECT *,record_id AS overview_key,NULL AS digest,octet_length(content) AS body_size FROM records;
` + ftsSchema

const legacyUsage = `CREATE TABLE IF NOT EXISTS usage_events (
  usage_event_id            TEXT PRIMARY KEY,
  record_id                 TEXT,
  session_id                TEXT NOT NULL,
  host_id                   TEXT NOT NULL,
  agent                     TEXT NOT NULL,
  provider                  TEXT,
  model                     TEXT,
  ts                        INTEGER NOT NULL,
  date_local                TEXT NOT NULL,
  total_tokens              INTEGER,
  input_tokens              INTEGER,
  output_tokens             INTEGER,
  cache_read_tokens         INTEGER,
  cache_write_tokens        INTEGER,
  reasoning_tokens          INTEGER,
  input_includes_cache      INTEGER,
  output_includes_reasoning INTEGER,
  recorded_cost             REAL,
  recorded_currency         TEXT,
  speed                     TEXT NOT NULL DEFAULT '',
  cost_multiplier           REAL NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_usage_time ON usage_events(ts);
CREATE INDEX IF NOT EXISTS idx_usage_events_date ON usage_events(date_local, host_id, agent);
CREATE INDEX IF NOT EXISTS idx_usage_events_session ON usage_events(session_id, ts);

CREATE TRIGGER IF NOT EXISTS invalidate_usage_events_insert AFTER INSERT ON usage_events BEGIN
  DELETE FROM session_insights WHERE session_id=NEW.session_id;
END;
CREATE TRIGGER IF NOT EXISTS invalidate_usage_events_delete AFTER DELETE ON usage_events BEGIN
  DELETE FROM session_insights WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS invalidate_usage_events_update AFTER UPDATE ON usage_events BEGIN
  DELETE FROM session_insights WHERE session_id IN (OLD.session_id, NEW.session_id);
END;
`
