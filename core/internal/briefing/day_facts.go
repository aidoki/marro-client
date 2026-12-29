package briefing

import (
	"context"
	"encoding/json"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
)

type dayFacts struct {
	Start, End int64
	Events     []workEvent
}

// Never cache generated prose or group assignments. Both the weekly outcome
// and the current project labels are determined after stitching the windows.
func (g *Generator) windowWork(ctx context.Context, row *index.BriefingRow, tasks []index.TaskRow, excluded []index.SessionDirectory, cacheDaily bool) ([]index.TaskRow, error) {
	start, end := row.WindowStart, row.WindowEnd
	settings, _ := json.Marshal([]any{excluded, i18n.English(), time.Local.String()})
	scope := computeRevision("day-facts-v2", 0, 0, settings)
	var events []workEvent
	if row.Kind == "daily" {
		var err error
		events, err = g.scanWork(ctx, start, end, excluded)
		if err != nil {
			return nil, err
		}
		// A freshness probe only compares revisions. Do not serialize and
		// rewrite a full day of evidence on every cross-day append.
		if !cacheDaily {
			return reduceWork(events, tasks, excluded)
		}
		data, err := json.Marshal(dayFacts{start, end, events})
		if err != nil {
			return nil, err
		}
		// A concurrent ingest may already have invalidated this window.
		_, err = g.store.DB().ExecContext(ctx, `INSERT OR REPLACE INTO briefing_day_facts(id,start_ms,end_ms,scope,data)
  SELECT ?,?,?,?,? WHERE ?=COALESCE((SELECT value FROM engine_state WHERE key='tasks_dirty_gen'),0)`, row.ID, start, end, scope, data, row.InputGeneration)
		if err != nil {
			return nil, err
		}
	} else {
		days, err := g.cachedDays(ctx, start, end, scope, tasks)
		if err != nil {
			return nil, err
		}
		cursor := start
		fill := func(last int64) error {
			if cursor > last {
				return nil
			}
			missing, err := g.scanWork(ctx, cursor, last, excluded)
			if err != nil {
				return err
			}
			events = append(events, missing...)
			row.WorkCoverage.RebuiltSlices++
			return nil
		}
		for _, day := range days {
			if err := fill(day.Start - 1); err != nil {
				return nil, err
			}
			events = append(events, day.Events...)
			row.WorkCoverage.ReusedDays++
			cursor = day.End + 1
		}
		if err := fill(end); err != nil {
			return nil, err
		}
	}
	return reduceWork(events, tasks, excluded)
}

// Use complete, disjoint windows, longest first for identical start times.
// If an edge cuts a turn, scan it together with its neighbours instead.
func (g *Generator) cachedDays(ctx context.Context, start, end int64, scope string, tasks []index.TaskRow) ([]dayFacts, error) {
	rows, err := g.store.DB().QueryContext(ctx, `SELECT start_ms,end_ms,data FROM briefing_day_facts
 WHERE scope=? AND start_ms>=? AND end_ms<=? AND end_ms>=start_ms
 AND (start_ms=? OR NOT EXISTS (SELECT 1 FROM activities WHERE started_at<start_ms AND updated_at>=start_ms))
 AND (end_ms=? OR NOT EXISTS (SELECT 1 FROM activities WHERE started_at<=end_ms AND updated_at>end_ms))
 ORDER BY start_ms,end_ms DESC`, scope, start, end, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	current := map[string]string{}
	for _, t := range tasks {
		for _, id := range t.ActivityIDs {
			current[id] = t.TaskID
		}
	}
	var days []dayFacts
	cursor := start
	for rows.Next() {
		var first, last int64
		var data []byte
		if err := rows.Scan(&first, &last, &data); err != nil {
			return nil, err
		}
		var day dayFacts
		if first < cursor || json.Unmarshal(data, &day) != nil || day.Start != first || day.End != last {
			continue
		}
		// Task IDs may change when a newer session joins a previous task.
		for i := range day.Events {
			step := &day.Events[i].Step
			step.Task = current[step.Activity]
		}
		days = append(days, day)
		cursor = last + 1
	}
	return days, rows.Err()
}
