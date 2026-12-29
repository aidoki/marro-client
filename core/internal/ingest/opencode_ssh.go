package ingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

//go:embed opencode_ssh.py
var openCodeExport string

var openCodeColumns = map[string]string{
	"session":         "id,parent_id,directory,title,time_created,time_updated",
	"message":         "id,session_id,time_created,data",
	"part":            "id,message_id,session_id,time_created,data",
	"session_v2":      "id,parent_id,fork_session_id,fork_boundary,directory,title,time_created,time_updated,time_archived,model",
	"session_message": "id,session_id,type,seq,time_created,data",
}

func (p *SSHPuller) pullOpenCode(ctx context.Context, target RemoteTarget, path string, stats *IngestStats) error {
	cursor := index.SourceCursor{HostID: target.HostID, Agent: "opencode", SourcePath: path, SourceKind: "sqlite", Inode: "remote"}
	cur, err := p.store.GetCursor(ctx, cursor.HostID, cursor.Agent, path, cursor.Inode)
	if err != nil {
		return err
	}
	prev := openCodePrevious(cur)
	known := []string{}
	for _, v := range prev.Versions {
		known = append(known, v)
	}
	stamps, _ := json.Marshal(known)
	if len(stamps) > 96000 {
		stamps = []byte("[]")
	} // stay below the remote shell argument limit
	columns, _ := json.Marshal(openCodeColumns)
	cmd := "python3 -c " + shellQuote(openCodeExport) + " " + shellQuote(path) + " " + shellQuote(string(stamps)) + " " + shellQuote(string(columns))
	if prev.Schema == 1 {
		cmd += " headers"
	}
	data, err := p.runner.Run(ctx, target.SSHAlias, cmd)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	stats.FilesScanned++
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer reader.Close()
	tmp, err := os.CreateTemp("", "marro-opencode-*.db")
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	versions, err := restoreOpenCode(ctx, tmp.Name(), reader)
	if err != nil {
		return err
	}
	updated, n, u, err := p.collector.commitOpenCode(ctx, adapters.OpenCode{Path: tmp.Name()}, cursor, prev, openCodeState{Versions: versions})
	if err != nil {
		return err
	}
	if updated {
		stats.FilesUpdated++
		stats.RecordsAdded += n
		stats.UsageEvents += u
	}
	return nil
}

// Rebuild only the changed sessions in a private scratch DB. Only local schema
// constants are interpolated; remote values are bound as SQLite parameters.
func restoreOpenCode(ctx context.Context, path string, r io.Reader) (map[string]string, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	inserts := map[string]*sql.Stmt{}
	for table, cols := range openCodeColumns {
		ddl := "CREATE TABLE " + table + "(" + cols + ", PRIMARY KEY(id));"
		if strings.Contains(cols, ",session_id,") {
			ddl += "CREATE INDEX " + table + "_idx ON " + table + "(session_id);"
		}
		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			return nil, err
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+table+" VALUES(?"+strings.Repeat(",?", strings.Count(cols, ","))+")")
		if err != nil {
			return nil, err
		}
		inserts[table] = stmt
	}
	versions := map[string]string{}
	dec := json.NewDecoder(r)
	for {
		var row []any
		if err := dec.Decode(&row); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if len(row) < 3 {
			return nil, fmt.Errorf("malformed OpenCode row")
		}
		table, _ := row[0].(string)
		if table == "revision" {
			id, _ := row[1].(string)
			version, _ := row[2].(string)
			if id == "" || version == "" {
				return nil, fmt.Errorf("invalid OpenCode revision")
			}
			versions[id] = version
			continue
		}
		stmt := inserts[table]
		if stmt == nil {
			return nil, fmt.Errorf("unknown OpenCode table")
		}
		if _, err := stmt.ExecContext(ctx, row[1:]...); err != nil {
			return nil, err
		}
	}
	return versions, tx.Commit()
}

// Read one session from the same enabled SQLite source used for ingestion.
func (p *SSHPuller) readOpenCode(ctx context.Context, s *index.SessionRow) *adapters.Session {
	var alias string
	err := p.store.DB().QueryRowContext(ctx, `SELECT h.ssh_alias FROM source_cursors c JOIN hosts h USING(host_id)
 WHERE c.host_id=? AND c.agent='opencode' AND c.source_path=? AND c.inode='remote' AND c.status='active'
 AND h.enabled=1 AND h.kind='ssh' AND h.status!='offline'`, s.HostID, s.SourcePath).Scan(&alias)
	if err != nil || alias == "" || s.NativeID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	columns, _ := json.Marshal(openCodeColumns)
	cmd := "python3 -c " + shellQuote(openCodeExport) + " " + shellQuote(s.SourcePath) + " '[]' " + shellQuote(string(columns)) + " detail " + shellQuote(s.NativeID)
	data, err := p.runner.Run(ctx, alias, cmd)
	if err != nil {
		return nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	defer reader.Close()
	tmp, err := os.CreateTemp("", "marro-opencode-detail-*.db")
	if err != nil {
		return nil
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if _, err = restoreOpenCode(ctx, tmp.Name(), reader); err != nil {
		return nil
	}
	session, err := (adapters.OpenCode{Path: tmp.Name()}).GetContext(ctx, s.NativeID)
	if err != nil {
		return nil
	}
	return session
}
