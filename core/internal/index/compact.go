package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"marro/core/internal/outcome"
	"modernc.org/sqlite"
)

// The dictionary survives peer header replacement. A session can have several
// source files, so the path belongs to the record, not the session.
const factsSchema = `
CREATE TABLE record_sessions(id INTEGER PRIMARY KEY,session_id TEXT UNIQUE NOT NULL,host_id TEXT NOT NULL,prefix TEXT NOT NULL);
CREATE TABLE record_paths(id INTEGER PRIMARY KEY,path TEXT UNIQUE NOT NULL);
CREATE TABLE record_facts(
 rowid_id INTEGER PRIMARY KEY AUTOINCREMENT,
 sid INTEGER NOT NULL REFERENCES record_sessions(id), suffix TEXT NOT NULL,
 evidence_id TEXT, seq INTEGER NOT NULL, kind TEXT NOT NULL, role TEXT NOT NULL,
 tool_name TEXT, fact TEXT NOT NULL, digest BLOB NOT NULL CHECK(length(digest)=32),
 body_size INTEGER NOT NULL, ts INTEGER, is_error INTEGER NOT NULL,
 file_path TEXT, change_kind TEXT, pid INTEGER REFERENCES record_paths(id), cursor TEXT,
 UNIQUE(sid,suffix));
CREATE TABLE record_overview(
 record_id INTEGER PRIMARY KEY REFERENCES record_facts(rowid_id) ON DELETE CASCADE,
 command TEXT NOT NULL,skill TEXT NOT NULL,tool_tokens INTEGER NOT NULL,schema_tokens INTEGER NOT NULL,call_id TEXT NOT NULL);
CREATE VIEW records AS SELECT r.rowid_id,
 CASE WHEN substr(r.suffix,1,1)='=' THEN substr(r.suffix,2) ELSE d.prefix||r.suffix END AS record_id,
 r.evidence_id,d.session_id,d.host_id,r.seq,r.kind,r.role,r.tool_name,r.fact AS content,r.ts,r.is_error,
 r.file_path,r.change_kind,p.path AS source_path,COALESCE(r.cursor,'seq:'||r.seq) AS source_cursor,
 r.digest,r.body_size,r.rowid_id AS overview_key
 FROM record_facts r JOIN record_sessions d ON d.id=r.sid LEFT JOIN record_paths p ON p.id=r.pid;
CREATE VIEW record_projection AS SELECT * FROM records;
`
const factsIndexes = `
CREATE INDEX idx_records_session_seq ON record_facts(sid,seq);

CREATE INDEX idx_records_ts ON record_facts(ts DESC);
CREATE TRIGGER invalidate_records_insert AFTER INSERT ON record_facts BEGIN
 DELETE FROM session_insights WHERE session_id=(SELECT session_id FROM record_sessions WHERE id=new.sid); END;
CREATE TRIGGER invalidate_records_delete AFTER DELETE ON record_facts BEGIN
 DELETE FROM session_insights WHERE session_id=(SELECT session_id FROM record_sessions WHERE id=old.sid); END;
CREATE TRIGGER invalidate_records_update AFTER UPDATE ON record_facts BEGIN
 DELETE FROM session_insights WHERE session_id=(SELECT session_id FROM record_sessions WHERE id=new.sid); END;
`

func digest(body string) []byte { h := sha256.Sum256([]byte(body)); return h[:] }
func (r RecordRow) MatchesContent(body string) bool {
	if len(r.Digest) == 0 {
		return body == r.Content
	}
	return r.BodySize == len(body) && bytes.Equal(digest(body), r.Digest)
}

// Keep bounded evidence for grouping and reports. The session API replaces
// these facts with verified originals, never presents them as a transcript.
func evidence(kind, role, body string, bad bool) string {
	switch kind {
	case "boundary":
		return clip(body, 64)
	case "message", "request":
		if role == "user" {
			if i := strings.LastIndex(body, "<user_request>"); i >= 0 {
				body = body[i:]
			}
			return clip(body, 256)
		}
		if role == "assistant" {
			line, _, _ := strings.Cut(body, "\n")
			return clip(line, 120)
		}
	case "error", "tool_result":
		// Preserve the outcome and one named Go package for report correlation.
		if body == "Tool result" {
			return body
		}
		status := outcome.ClassifyTestOutput(kind, bad, body)
		var runner, proof string
		for line := range strings.SplitSeq(body, "\n") {
			if strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "ok\t") || strings.HasPrefix(line, "FAIL ") || strings.HasPrefix(line, "FAIL\t") {
				if runner != "" {
					runner = "-"
				} else if fields := strings.Fields(line); len(fields) > 1 {
					runner = clip(fields[0]+" "+fields[1], 100)
				}
			}
			if proof == "" && (strings.HasPrefix(line, "deployment \"") && strings.HasSuffix(line, " successfully rolled out") || strings.HasPrefix(line, "[") && strings.Contains(line, "] ")) {
				proof = clip(line, 140)
			}
		}
		if status != "" {
			if runner != "-" && runner != "" && outcome.ClassifyTestOutput(kind, bad, runner) == status {
				return runner
			}
			return "tests " + status
		}
		if proof != "" {
			return proof
		}
		if strings.Contains(body, "create mode ") || strings.Contains(body, "git commit") {
			return "git commit"
		}
		if bad {
			return clip(body, 120)
		}
	}
	return ""
}
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
func project(r RecordRow) RecordRow {
	if len(r.Digest) == 0 {
		r.Digest = digest(r.Content)
		r.BodySize = len(r.Content)
		r.Content = evidence(r.Kind, r.Role, r.Content, r.IsError)
	}
	return r
}
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("marro_digest", 1, func(_ *sqlite.FunctionContext, v []driver.Value) (driver.Value, error) {
		body, ok := v[0].(string)
		if !ok {
			return nil, errors.New("invalid record body")
		}
		return digest(body), nil
	})
	sqlite.MustRegisterDeterministicScalarFunction("marro_fact", 4, func(_ *sqlite.FunctionContext, v []driver.Value) (driver.Value, error) {
		k, a := v[0].(string)
		r, b := v[1].(string)
		body, c := v[2].(string)
		bad, d := v[3].(int64)
		if !a || !b || !c || !d {
			return nil, errors.New("invalid legacy record")
		}
		return evidence(k, r, body, bad != 0), nil
	})
}
func (s *Store) CompactRecords() bool { return s.compact }
func (s *Store) FullText() bool       { return s.fullText.Load() }

// Compact runs only at creation or on an offline candidate. A failure never
// changes the original database selected by the running client.
func (s *Store) Compact(ctx context.Context) error {
	if s.compact {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
 DROP VIEW record_projection;
 ALTER TABLE records RENAME TO old_records;
 ALTER TABLE record_overview RENAME TO old_overview;`+factsSchema+`
 INSERT INTO record_sessions(session_id,host_id,prefix)
 SELECT session_id,host_id,session_id||'|'||agent||':'||native_id FROM sessions;
 INSERT INTO record_paths(path) SELECT DISTINCT source_path FROM old_records WHERE source_path IS NOT NULL;
 INSERT INTO record_facts
 SELECT r.rowid_id,d.id,CASE WHEN substr(r.record_id,1,length(d.prefix))=d.prefix AND substr(r.record_id,length(d.prefix)+1,1)<>'=' THEN substr(r.record_id,length(d.prefix)+1) ELSE '='||r.record_id END,
 r.evidence_id,r.seq,r.kind,r.role,r.tool_name,marro_fact(r.kind,r.role,r.content,r.is_error),
 marro_digest(r.content),octet_length(r.content),r.ts,r.is_error,r.file_path,r.change_kind,p.id,
 CASE WHEN r.source_cursor='seq:'||r.seq THEN NULL ELSE coalesce(r.source_cursor,'') END
 FROM old_records r JOIN record_sessions d ON d.session_id=r.session_id AND d.host_id=r.host_id LEFT JOIN record_paths p ON p.path=r.source_path;
 INSERT INTO record_overview SELECT r.rowid_id,o.command,o.skill,o.tool_tokens,o.schema_tokens,o.call_id FROM old_overview o JOIN old_records r USING(record_id);`)
	if err != nil {
		return fmt.Errorf("copy record facts: %w", err)
	}
	var failed bool
	err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM old_overview)!=(SELECT count(*) FROM record_overview)
 OR EXISTS(SELECT 1 FROM old_records o LEFT JOIN records r USING(rowid_id)
 WHERE r.record_id IS NOT o.record_id OR r.session_id IS NOT o.session_id OR r.host_id IS NOT o.host_id
 OR r.source_path IS NOT o.source_path OR r.source_cursor IS NOT coalesce(o.source_cursor,'') OR r.digest IS NOT marro_digest(o.content))`).Scan(&failed)
	if err != nil {
		return err
	}
	if failed {
		return errors.New("record verification failed; original retained")
	}
	if _, err = tx.ExecContext(ctx, "DROP TABLE old_overview;DROP TABLE old_records;DROP TABLE records_fts;"+factsIndexes); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.compact = true
	s.fullText.Store(false)
	_, err = s.db.ExecContext(ctx, "VACUUM")
	return err
}

func (s *Store) writeFacts(ctx context.Context, tx *sql.Tx, records []RecordRow, window func(int64)) error {
	type key struct {
		id     int64
		prefix string
	}
	sessions := map[string]key{}
	paths := map[string]int64{}
	put, err := tx.PrepareContext(ctx, `INSERT INTO record_facts(sid,suffix,evidence_id,seq,kind,role,tool_name,fact,digest,body_size,ts,is_error,file_path,change_kind,pid,cursor)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(sid,suffix) DO UPDATE SET
 evidence_id=excluded.evidence_id,seq=excluded.seq,kind=excluded.kind,role=excluded.role,tool_name=excluded.tool_name,
 fact=excluded.fact,digest=excluded.digest,body_size=excluded.body_size,ts=coalesce(excluded.ts,record_facts.ts),
 is_error=excluded.is_error,file_path=excluded.file_path,change_kind=excluded.change_kind,pid=excluded.pid,cursor=excluded.cursor RETURNING rowid_id`)
	if err != nil {
		return err
	}
	defer put.Close()
	for _, raw := range records {
		if raw.RecordID == "" {
			continue
		}
		r := project(raw)
		k, ok := sessions[r.SessionID]
		if !ok {
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO record_sessions(session_id,host_id,prefix)
    SELECT session_id,host_id,session_id||'|'||agent||':'||native_id FROM sessions WHERE session_id=?`, r.SessionID); err != nil {
				return err
			}
			if err = tx.QueryRowContext(ctx, "SELECT id,prefix FROM record_sessions WHERE session_id=? AND host_id=?", r.SessionID, r.HostID).Scan(&k.id, &k.prefix); err != nil {
				return fmt.Errorf("missing record session: %w", err)
			}
			sessions[r.SessionID] = k
		}
		var pid any
		if r.SourcePath != "" {
			id, ok := paths[r.SourcePath]
			if !ok {
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO record_paths(path) VALUES(?)", r.SourcePath); err != nil {
					return err
				}
				if err = tx.QueryRowContext(ctx, "SELECT id FROM record_paths WHERE path=?", r.SourcePath).Scan(&id); err != nil {
					return err
				}
				paths[r.SourcePath] = id
			}
			pid = id
		}
		suffix, found := strings.CutPrefix(r.RecordID, k.prefix)
		if !found || strings.HasPrefix(suffix, "=") {
			suffix = "=" + r.RecordID
		}
		var cursor any
		if r.SourceCursor != fmt.Sprintf("seq:%d", r.Seq) {
			cursor = r.SourceCursor
		}
		var old sql.NullInt64
		err = tx.QueryRowContext(ctx, "SELECT ts FROM record_facts WHERE sid=? AND suffix=?", k.id, suffix).Scan(&old)
		existing := err == nil
		if !existing && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		window(old.Int64)
		var rid int64
		if err = put.QueryRowContext(ctx, k.id, suffix, nullStr(r.EvidenceID), r.Seq, r.Kind, r.Role, nullStr(r.ToolName), r.Content, r.Digest, r.BodySize, r.TS, r.IsError, nullStr(r.FilePath), nullStr(r.ChangeKind), pid, cursor).Scan(&rid); err != nil {
			return err
		}
		if s.FullText() {
			if existing {
				if _, err = tx.ExecContext(ctx, "DELETE FROM records_fts WHERE rowid=?", rid); err != nil {
					return err
				}
			}
			if raw.HostID == "local" && len(raw.Digest) == 0 {
				if _, err = tx.ExecContext(ctx, `INSERT INTO records_fts(rowid,content,tool_name,file_path) VALUES(?,?,?,?)`, rid, PrepareFTSText(raw.Content), PrepareFTSText(r.ToolName), PrepareFTSText(r.FilePath)); err != nil {
					return err
				}
			}
		}
		if o := r.Overview; o != nil {
			_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO record_overview VALUES(?,?,?,?,?,?)", rid, o.Command, o.Skill, o.ToolTokens, o.SchemaTokens, o.CallID)
		} else if existing {
			_, err = tx.ExecContext(ctx, "DELETE FROM record_overview WHERE record_id=?", rid)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
