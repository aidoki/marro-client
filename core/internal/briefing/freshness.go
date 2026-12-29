package briefing

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"marro/core/internal/index"
)

// Hash only selected facts. Poll timestamps and unrelated activity metadata
// must not change a published report's revision.
func reportRevision(b *index.BriefingRow, tasks []index.TaskRow) string {
	facts := slices.Clone(tasks)
	for i := range facts {
		t := &facts[i]
		t.StartedAt, t.UpdatedAt = 0, 0
		t.ReportLabel = "" // Group edits alone must not trigger paid backfill.
		t.ActivityIDs = slices.Clone(t.ActivityIDs)
		slices.Sort(t.ActivityIDs)
	}
	data, _ := json.Marshal(facts)
	return computeRevision(b.Kind, b.WindowStart, b.WindowEnd, data)
}

func (g *Generator) prepareReport(ctx context.Context, kind string, start, end int64) (*index.BriefingRow, []index.TaskRow, error) {
	return g.prepareReportVersion(ctx, kind, start, end, false)
}

func (g *Generator) prepareReportVersion(ctx context.Context, kind string, start, end int64, legacy bool) (*index.BriefingRow, []index.TaskRow, error) {
	var excluded []index.SessionDirectory
	if workReport(kind) && !legacy {
		_, paths, err := g.groupSettings()
		if err != nil {
			return nil, nil, err
		}
		excluded = paths
	}
	return g.prepareScopedReport(ctx, kind, start, end, legacy, excluded, false)
}

func (g *Generator) prepareScopedReport(ctx context.Context, kind string, start, end int64, legacy bool, excluded []index.SessionDirectory, cacheDaily bool) (*index.BriefingRow, []index.TaskRow, error) {
	var gen int64
	if err := g.store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM engine_state WHERE key='tasks_dirty_gen'),0)`).Scan(&gen); err != nil {
		return nil, nil, err
	}
	row, err := g.prepare(ctx, kind, start, end, false)
	if err != nil {
		return nil, nil, err
	}
	var tasks []index.TaskRow
	if err = json.Unmarshal([]byte(row.EvidenceJSON), &tasks); err != nil {
		return nil, nil, err
	}
	if workReport(kind) && !legacy {
		row.InputGeneration = gen
		row.WorkCoverage = &index.WorkCoverage{}
		tasks, err = g.windowWork(ctx, row, tasks, excluded, cacheDaily)
		row.WorkCoverage.Total = len(tasks)
	} else {
		tasks, err = g.reportInputs(ctx, start, end, tasks)
		if kind != "morning" && len(tasks) > 60 {
			row.OmittedCount = len(tasks) - 60
			tasks = tasks[:60]
		}
	}
	if err != nil {
		return nil, nil, err
	}
	evidence, err := json.Marshal(tasks)
	if err != nil {
		return nil, nil, err
	}
	row.InputGeneration = gen
	row.EvidenceJSON = string(evidence)
	row.SourceRevision = reportRevision(row, tasks)
	row.Markdown = ""
	return row, tasks, nil
}

// Pre-coverage snapshots retained only the selected items. An upgrade alone
// must not trigger paid backfill when the count and known facts are unchanged.
func previousSelectionRevision(old *index.BriefingRow, previous, current []index.TaskRow) string {
	if len(previous)+old.OmittedCount != len(current) {
		return ""
	}
	byID := make(map[string]index.TaskRow, len(current))
	for _, t := range current {
		byID[t.TaskID] = t
	}
	known := make([]index.TaskRow, 0, len(previous))
	for _, t := range previous {
		now, ok := byID[t.TaskID]
		if !ok {
			return ""
		}
		known = append(known, now)
	}
	return reportRevision(old, known)
}

// Ingest increments the counter in the same transaction as the new records.
// Compare outside that transaction and only acknowledge the observed version.
func (g *Generator) checkReports(ctx context.Context) (int, error) {
	rows, err := g.store.DB().QueryContext(ctx, `SELECT id,needs_check,COALESCE(revision,'') FROM briefings
 LEFT JOIN scheduled_reports USING(id) WHERE needs_check>0 AND generation_status IN ('summarized','empty','failed','local') AND freshness!='updating'`)
	if err != nil {
		return 0, err
	}
	type check struct {
		count    int64
		revision string
	}
	pending := map[string]check{}
	for rows.Next() {
		var id string
		var n check
		if err := rows.Scan(&id, &n.count, &n.revision); err != nil {
			rows.Close()
			return 0, err
		}
		pending[id] = n
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	changed := 0
	for id, n := range pending {
		old, err := g.store.GetBriefing(ctx, id)
		if err != nil {
			return changed, err
		}
		if old == nil || old.Freshness == "updating" {
			continue
		}
		// Compare historical reports with the original selector. Switching the
		// grouping algorithm alone must not schedule a paid regeneration.
		legacy := workReport(old.Kind) && old.BodySource == "" && old.GenerationStatus == "summarized"
		next, current, err := g.prepareReportVersion(ctx, old.Kind, old.WindowStart, old.WindowEnd, legacy)
		if err != nil {
			return changed, err
		}
		var previous []index.TaskRow
		if err = json.Unmarshal([]byte(old.EvidenceJSON), &previous); err != nil {
			return changed, fmt.Errorf("read %s: %w", id, err)
		}
		state := ""
		comparison := next.SourceRevision
		if old.Kind == "morning" && old.OmittedCount > 0 && len(previous) == 60 && len(current) == 60+old.OmittedCount {
			comparison = reportRevision(old, current[:60])
		} else if !legacy && workReport(old.Kind) && old.WorkCoverage == nil && old.OmittedCount > 0 {
			comparison = previousSelectionRevision(old, previous, current)
		}
		if comparison != reportRevision(old, previous) {
			state = "new_evidence"
			if legacy {
				next, _, err = g.prepareReport(ctx, old.Kind, old.WindowStart, old.WindowEnd)
				if err != nil {
					return changed, err
				}
			}
		}
		if old.Freshness == "failed" && (n.revision == "" || n.revision == next.SourceRevision) {
			state = "failed"
		}
		tx, err := g.store.DB().BeginTx(ctx, nil)
		if err != nil {
			return changed, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE briefings SET needs_check=0,freshness=? WHERE id=? AND needs_check=? AND source_revision=? AND freshness=?`, state, id, n.count, old.SourceRevision, old.Freshness)
		if err != nil {
			tx.Rollback()
			return changed, err
		}
		count, _ := result.RowsAffected()
		if count > 0 {
			// Restart the quiet period only for a different set of facts.
			if _, err = tx.ExecContext(ctx, `UPDATE scheduled_reports SET revision=?,due_at=0 WHERE id=? AND revision<>?`, next.SourceRevision, id, next.SourceRevision); err != nil {
				tx.Rollback()
				return changed, err
			}
		}
		if err = tx.Commit(); err != nil {
			return changed, err
		}
		if count > 0 && state != old.Freshness {
			changed++
		}
	}
	return changed, nil
}

// The upsert queues a comparison if the index changed while the CLI was running.
func (g *Generator) saveReport(ctx context.Context, row *index.BriefingRow) (*index.BriefingRow, error) {
	if err := g.store.UpsertBriefing(ctx, *row); err != nil {
		return nil, err
	}
	if _, err := g.checkReports(ctx); err != nil {
		return nil, err
	}
	return g.store.GetBriefing(ctx, row.ID)
}
