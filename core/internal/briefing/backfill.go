package briefing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"marro/core/internal/index"
)

// Only RunDue registers windows. Manual summaries never opt themselves in.
// The daemon calls this on the schedule worker, outside its ingest lock.
func (g *Generator) runBackfills(ctx context.Context, now time.Time, notify func()) {
	s := g.schedule()
	if !s.AutoBackfill || s.CLI == "" || s.EnabledAt <= 0 {
		return
	}
	db := g.store.DB()
	_, err := db.ExecContext(ctx, `UPDATE scheduled_reports SET due_at=?
 WHERE due_at=0 AND revision<>'' AND id IN (SELECT id FROM briefings WHERE freshness='new_evidence')`, now.Add(2*time.Minute).UnixMilli())
	if err != nil {
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT kind,window_start,window_end,revision
 FROM scheduled_reports JOIN briefings USING(id)
 WHERE due_at BETWEEN 1 AND ? AND window_end>=? AND freshness='new_evidence' AND needs_check=0
 ORDER BY window_end DESC, id`, now.UnixMilli(), s.EnabledAt-1)
	if err != nil {
		return
	}
	type window struct {
		kind, revision string
		start, end     int64
	}
	var due []window
	for rows.Next() {
		var w window
		if err := rows.Scan(&w.kind, &w.start, &w.end, &w.revision); err != nil {
			rows.Close()
			return
		}
		due = append(due, w)
	}
	if rows.Err() != nil {
		return
	}
	for _, w := range due {
		if ctx.Err() != nil {
			return
		}
		// Avoid rebuilding every outstanding report on every tick after the cap.
		if s.DailyLimit != nil {
			var used int
			if err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM engine_state WHERE key=?),0)`, "brief-count:"+now.Format(time.DateOnly)).Scan(&used); err != nil || used >= *s.DailyLimit {
				return
			}
		}
		row, err := g.summarizeWindow(ctx, w.kind, w.start, w.end, now, w.revision)
		if row != nil || err != nil {
			notify()
		}
	}
}

var errReportLimit = errors.New("daily report quota exhausted")

// Commit the attempt and its daily charge together before invoking the CLI.
// Include the resolved model when available. Some CLIs select it at runtime.
func (g *Generator) claimReport(ctx context.Context, s Schedule, now time.Time, row *index.BriefingRow, model, prompt string) (bool, error) {
	tx, err := g.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	fingerprint := sha256.Sum256([]byte(row.ID + "\x00" + row.SourceRevision + "\x00" + s.CLI + "\x00" + model + "\x00" + prompt))
	res, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO engine_state(key,value) VALUES(?,?)", fmt.Sprintf("brief-attempt:%x", fingerprint), now.UnixMilli())
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if err := chargeCall(ctx, tx, s, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

type callCounter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func chargeCall(ctx context.Context, db callCounter, s Schedule, now time.Time) error {
	limit := -1
	if s.DailyLimit != nil {
		limit = max(0, *s.DailyLimit)
	}
	res, err := db.ExecContext(ctx, `INSERT INTO engine_state(key,value)
 SELECT ?,1 WHERE ?!=0
 ON CONFLICT(key) DO UPDATE SET value=value+1 WHERE ?<0 OR value<?`,
		"brief-count:"+now.Format(time.DateOnly), limit, limit, limit)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errReportLimit
	}
	return nil
}
