package ingest

import (
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

type overviewSource struct {
	id, agent, host, path, inode string
	size                         int64
}

// BackfillOverview is a one-time migration for pre-projection sessions. It only
// reads existing local logs and mirrors. No SSH, transcript changes or FTS replay.
func (p *SSHPuller) BackfillOverview(ctx context.Context) error {
	db := p.store.DB()
	var done int
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM engine_state WHERE key='overview_backfill_v1')").Scan(&done); err != nil || done != 0 {
		return err
	}
	rows, err := db.QueryContext(ctx, `
SELECT s.session_id,s.agent,s.host_id,c.source_path,c.inode,c.file_size
FROM sessions s JOIN source_cursors c
 ON c.host_id=s.host_id AND c.agent=s.agent AND c.source_path=s.source_path
WHERE s.agent IN ('codex','claude','pi','agy') AND c.status='active'
 AND EXISTS (SELECT 1 FROM record_projection r LEFT JOIN record_overview o ON r.overview_key=o.record_id
             WHERE r.session_id=s.session_id AND r.kind='tool_call' AND o.record_id IS NULL)
ORDER BY s.updated_at DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var sources []overviewSource
	for rows.Next() {
		var src overviewSource
		if err := rows.Scan(&src.id, &src.agent, &src.host, &src.path, &src.inode, &src.size); err != nil {
			return err
		}
		if strings.HasSuffix(src.path, ".gz") {
			continue
		}
		if src.host != "local" {
			if p.store.CompactRecords() {
				continue
			}
			if filepath.Base(src.host) != src.host || src.host == ".." || src.host == "." {
				continue
			}
			src.path = p.mirrorFilePath(src.host, src.agent, src.path, src.inode)
		}
		sources = append(sources, src)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	updated := 0
	for i, src := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i%50 == 0 {
			log.Printf("overview migration: checked %d/%d, updated %d", i, len(sources), updated)
		}
		ok, err := p.backfillOverviewSource(ctx, src)
		if err != nil {
			return err
		}
		if ok {
			updated++
		}
	}
	log.Printf("overview migration: checked %d, updated %d", len(sources), updated)
	_, err = db.ExecContext(ctx, "INSERT OR IGNORE INTO engine_state(key,value) VALUES('overview_backfill_v1',1)")
	return err
}

func (p *SSHPuller) backfillOverviewSource(ctx context.Context, src overviewSource) (bool, error) {
	if src.host == "local" {
		if root, ok := p.collector.matchRootForPath(src.path); !ok || root.Agent != src.agent {
			return false, nil
		}
	}
	info, err := os.Lstat(src.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != src.size || (src.host == "local" && fileInode(info) != src.inode) {
		return false, nil
	}
	type entry struct {
		id, kind, name string
		ts             sql.NullInt64
		fact           *index.OverviewFact
	}
	db := p.store.DB()
	rows, err := db.QueryContext(ctx, `SELECT record_id,kind,COALESCE(tool_name,''),ts FROM records WHERE session_id=? AND kind IN ('tool_call','tool_result') ORDER BY seq, rowid_id`, src.id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var tools []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.id, &e.kind, &e.name, &e.ts); err != nil {
			return false, err
		}
		tools = append(tools, e)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}

	// The legacy overview reader streams JSONL, but does not expose record IDs.
	// Reject the entire projection if the indexed sequence and source diverge.
	i := 0
	mismatch := false
	err = adapters.VisitOverviewRecords(ctx, adapters.Summary{ID: src.id, Agent: src.agent, SourcePath: src.path}, func(r adapters.Record) {
		if mismatch || (r.Kind != "tool_call" && r.Kind != "tool_result") {
			return
		}
		if i >= len(tools) {
			mismatch = true
			return
		}
		e := &tools[i]
		if r.Kind != e.kind || (r.Kind == "tool_call" && deref(r.ToolName) != e.name) || (r.Timestamp != nil) != e.ts.Valid || (e.ts.Valid && r.Timestamp.UnixMilli() != e.ts.Int64) {
			mismatch = true
			return
		}
		e.fact = index.ProjectOverview(r.Kind, e.name, r.ToolInput, r.ToolSchema, r.CallID)
		i++
	})
	if err != nil || mismatch || i != len(tools) {
		return false, ctx.Err()
	}
	after, err := os.Lstat(src.path)
	if err != nil || !os.SameFile(info, after) || after.Size() != src.size || !after.ModTime().Equal(info.ModTime()) {
		return false, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO record_overview(record_id,command,skill,tool_tokens,schema_tokens,call_id)
 SELECT overview_key,?,?,?,?,? FROM record_projection WHERE record_id=? AND session_id=?`)
	if err != nil {
		return false, err
	}
	defer stmt.Close()
	changed := false
	for _, e := range tools {
		o := e.fact
		if o == nil {
			continue
		}
		result, err := stmt.ExecContext(ctx, o.Command, o.Skill, o.ToolTokens, o.SchemaTokens, o.CallID, e.id, src.id)
		if err != nil {
			return false, err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			changed = true
		}
	}
	if changed {
		if _, err := tx.ExecContext(ctx, "DELETE FROM session_insights WHERE session_id=?", src.id); err != nil {
			return false, err
		}
	}
	return changed, tx.Commit()
}
