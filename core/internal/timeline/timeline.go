package timeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/outcome"
)

const activityGapMs = int64(30 * time.Minute / time.Millisecond)

// Evidence holds the 4 deterministic evidence columns for an activity or task.
type Evidence struct {
	Tests      []TestEvidence `json:"tests,omitempty"`
	Files      []string       `json:"files,omitempty"`
	Commits    []string       `json:"commits,omitempty"`
	AgentNotes []string       `json:"agent_notes,omitempty"`
	FinalTest  string         `json:"final_test,omitempty"` // passed | failed | none
}

// TestEvidence captures one observed test/command verification record.
type TestEvidence struct {
	RecordID string `json:"record_id"`
	Status   string `json:"status"` // passed | failed
	Summary  string `json:"summary"`
	TS       int64  `json:"ts"`
}

// Engine derives activities and tasks from indexed sessions, records, edges, and manual overrides.
type Engine struct {
	store     *index.Store
	rebuildMu sync.Mutex
}

// NewEngine creates a timeline grouping engine.
func NewEngine(store *index.Store) *Engine {
	return &Engine{store: store}
}

// RebuildActivities splits a single session into one or more contiguous activities
// based on time gaps (>30m) or explicit topic/branch shifts, persisting them into SQLite.
func (e *Engine) RebuildActivities(ctx context.Context, sessionID string) ([]index.ActivityRow, error) {
	tx, err := e.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	sess, records, err := index.ActivityInputs(ctx, tx, sessionID)
	if err != nil || len(records) == 0 {
		return nil, err
	}

	type segment struct {
		records []index.RecordRow
		startTS int64
		endTS   int64
	}
	var segs []segment
	var cur *segment

	for _, r := range records {
		ts := sess.StartedAt
		if r.TS != nil && *r.TS > 0 {
			ts = *r.TS
		}
		if cur == nil {
			cur = &segment{records: []index.RecordRow{r}, startTS: ts, endTS: ts}
			continue
		}
		gap := ts - cur.endTS
		newTopic := gap > activityGapMs || isExplicitTaskBoundary(r)
		if newTopic {
			segs = append(segs, *cur)
			cur = &segment{records: []index.RecordRow{r}, startTS: ts, endTS: ts}
			continue
		}
		cur.records = append(cur.records, r)
		if ts > cur.endTS {
			cur.endTS = ts
		}
	}
	if cur != nil {
		segs = append(segs, *cur)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM activities WHERE session_id = ?`, sessionID); err != nil {
		return nil, err
	}

	var rows []index.ActivityRow
	for i, seg := range segs {
		ev := extractEvidence(seg.records)
		outcome := deriveOutcome(seg.records, ev)
		filesJSON, _ := json.Marshal(ev.Files)
		evJSON, _ := json.Marshal(ev)
		act := index.ActivityRow{
			ActivityID:   fmt.Sprintf("%s:act:%d", sessionID, i),
			SessionID:    sessionID,
			HostID:       sess.HostID,
			RepoRoot:     sess.RepoRoot,
			GitBranch:    sess.GitBranch,
			StartedAt:    seg.startTS,
			UpdatedAt:    seg.endTS,
			StartSeq:     seg.records[0].Seq,
			EndSeq:       seg.records[len(seg.records)-1].Seq,
			Outcome:      outcome,
			FilesJSON:    string(filesJSON),
			EvidenceJSON: string(evJSON),
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO activities(
  activity_id, session_id, host_id, repo_root, git_branch,
  started_at, updated_at, start_seq, end_seq, outcome, files_json, evidence_json
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, act.ActivityID, act.SessionID, act.HostID, nullStr(act.RepoRoot), nullStr(act.GitBranch),
			act.StartedAt, act.UpdatedAt, act.StartSeq, act.EndSeq, act.Outcome, act.FilesJSON, act.EvidenceJSON); err != nil {
			return nil, err
		}
		rows = append(rows, act)
	}

	// Also refresh session last_outcome from the latest activity's resolved state.
	if len(rows) > 0 {
		lastOutcome := rows[len(rows)-1].Outcome
		_, _ = tx.ExecContext(ctx, `UPDATE sessions SET last_outcome = ? WHERE session_id = ?`, lastOutcome, sessionID)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return rows, nil
}

// RebuildTasksIfNeeded skips a full task graph rebuild only when persistent tasks_dirty_gen
// matches tasks_built_gen, all sessions have cached activities, and tasks table is populated.
func (e *Engine) RebuildTasksIfNeeded(ctx context.Context) ([]index.TaskRow, error) {
	e.rebuildMu.Lock()
	defer e.rebuildMu.Unlock()
	var dirtyGen, builtGen int64
	_ = e.store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM engine_state WHERE key = 'tasks_dirty_gen'), 0)`).Scan(&dirtyGen)
	_ = e.store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM engine_state WHERE key = 'tasks_built_gen'), 0)`).Scan(&builtGen)
	if dirtyGen > builtGen {
		return e.rebuildTasks(ctx)
	}

	var missing int
	if err := e.store.DB().QueryRowContext(ctx, `
SELECT COUNT(*)
FROM sessions s
WHERE NOT EXISTS (SELECT 1 FROM activities a WHERE a.session_id = s.session_id)
  AND EXISTS (SELECT 1 FROM records r WHERE r.session_id = s.session_id)
`).Scan(&missing); err != nil {
		return nil, err
	}
	if missing == 0 {
		var taskCnt, actCnt int
		_ = e.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&taskCnt)
		_ = e.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM activities`).Scan(&actCnt)
		if taskCnt > 0 || actCnt == 0 {
			return nil, nil
		}
	}
	return e.rebuildTasks(ctx)
}

type taskLink struct {
	activityID, assignedBy string
}

type taskAcc struct {
	row   index.TaskRow
	files map[string]bool
	links []taskLink
	ev    Evidence
}

// RebuildTasks groups all activities into tasks honoring:
// P0 manual task_overrides(activity_id) -> P1 explicit session_edges/parent -> P2 overlapping files in same repo+branch.
// Same-repo parallel work touching disjoint files stays separate.
func (e *Engine) RebuildTasks(ctx context.Context) ([]index.TaskRow, error) {
	e.rebuildMu.Lock()
	defer e.rebuildMu.Unlock()
	return e.rebuildTasks(ctx)
}

func (e *Engine) rebuildTasks(ctx context.Context) ([]index.TaskRow, error) {
	// Capture dirty generation BEFORE reading activities/tasks so any new IngestBatch committing
	// concurrently keeps dirtyGen > builtGen and is never accidentally cleared.
	var startDirtyGen int64
	_ = e.store.DB().QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM engine_state WHERE key = 'tasks_dirty_gen'), 0)`).Scan(&startDirtyGen)

	// Only rebuild activities for sessions missing cached activities (touched sessions are invalidated in IngestBatch).
	sRows, err := e.store.DB().QueryContext(ctx, `
SELECT s.session_id
FROM sessions s
WHERE NOT EXISTS (SELECT 1 FROM activities a WHERE a.session_id = s.session_id)
  AND EXISTS (SELECT 1 FROM records r WHERE r.session_id = s.session_id)
ORDER BY s.updated_at DESC`)
	if err != nil {
		return nil, err
	}
	var sessionIDs []string
	for sRows.Next() {
		var id string
		if err := sRows.Scan(&id); err == nil {
			sessionIDs = append(sessionIDs, id)
		}
	}
	sRows.Close()
	for _, sid := range sessionIDs {
		if _, err := e.RebuildActivities(ctx, sid); err != nil {
			return nil, err
		}
	}

	// Load activities, sessions metadata, edges, and manual activity overrides.
	acts, err := e.loadAllActivities(ctx)
	if err != nil {
		return nil, err
	}
	overrides, err := e.loadOverrides(ctx)
	if err != nil {
		return nil, err
	}
	parentOf, err := e.loadExplicitParents(ctx)
	if err != nil {
		return nil, err
	}
	titles, err := e.loadSessionTitles(ctx)
	if err != nil {
		return nil, err
	}

	byID := map[string]*taskAcc{}
	sessionToTask := map[string]string{}
	// Bucket active candidates by host+repo to keep P2 file-overlap matching O(N) at 10k+ sessions.
	byHostRepo := map[string][]*taskAcc{}

	addToTask := func(taskID string, act index.ActivityRow, by string, files []string) {
		var ev Evidence
		_ = json.Unmarshal([]byte(act.EvidenceJSON), &ev)

		t, ok := byID[taskID]
		if !ok {
			t = &taskAcc{
				row: index.TaskRow{
					TaskID:    taskID,
					Title:     titles[act.SessionID],
					HostID:    act.HostID,
					RepoRoot:  act.RepoRoot,
					GitBranch: act.GitBranch,
					Status:    mapOutcomeToStatus(act.Outcome),
					StartedAt: act.StartedAt,
					UpdatedAt: act.UpdatedAt,
				},
				files: map[string]bool{},
			}
			byID[taskID] = t
			if act.RepoRoot != "" {
				hk := act.HostID + "\x00" + act.RepoRoot
				byHostRepo[hk] = append(byHostRepo[hk], t)
			}
		}
		t.row.ActivityIDs = append(t.row.ActivityIDs, act.ActivityID)
		t.links = append(t.links, taskLink{act.ActivityID, by})
		if act.StartedAt < t.row.StartedAt {
			t.row.StartedAt = act.StartedAt
		}
		if act.UpdatedAt >= t.row.UpdatedAt {
			t.row.UpdatedAt = act.UpdatedAt
			t.row.Status = mapOutcomeToStatus(act.Outcome)
		}
		for _, f := range files {
			t.files[f] = true
		}
		mergeEvidence(&t.ev, ev)
		sessionToTask[act.SessionID] = taskID
	}

	// Process oldest to newest so parent/earlier activities anchor task IDs cleanly.
	sort.Slice(acts, func(i, j int) bool {
		if acts[i].StartedAt != acts[j].StartedAt {
			return acts[i].StartedAt < acts[j].StartedAt
		}
		return acts[i].ActivityID < acts[j].ActivityID
	})

	for _, act := range acts {
		var actFiles []string
		_ = json.Unmarshal([]byte(act.FilesJSON), &actFiles)
		// P0: Manual activity override always wins.
		if forcedTask, ok := overrides[act.ActivityID]; ok && forcedTask != "" {
			addToTask(forcedTask, act, "manual", actFiles)
			continue
		}
		// P1: Explicit parent / continuation edge.
		if parentSess, ok := parentOf[act.SessionID]; ok {
			if parentTask, exists := sessionToTask[parentSess]; exists {
				addToTask(parentTask, act, "auto", actFiles)
				continue
			}
		}
		// P2: Overlapping file set in same host+repo+branch within 4h window.
		// Disjoint files in the same repo stay separate (parallel vibe coding).
		matchedTask := ""
		if len(actFiles) > 0 && act.RepoRoot != "" {
			hk := act.HostID + "\x00" + act.RepoRoot
			const fourHoursMs = int64(4 * time.Hour / time.Millisecond)
			cands := byHostRepo[hk]
			kept := cands[:0]
			for _, candidate := range cands {
				if act.StartedAt-candidate.row.UpdatedAt > fourHoursMs {
					continue
				}
				kept = append(kept, candidate)
				if matchedTask != "" {
					continue
				}
				if candidate.row.GitBranch != "" && act.GitBranch != "" && candidate.row.GitBranch != act.GitBranch {
					continue
				}
				if hasFileOverlap(candidate.files, actFiles) {
					matchedTask = candidate.row.TaskID
				}
			}
			byHostRepo[hk] = kept
		}
		if matchedTask != "" {
			addToTask(matchedTask, act, "auto", actFiles)
			continue
		}
		// Default: each distinct activity starts its own task so multi-task sessions stay cleanly split.
		addToTask("task:"+act.ActivityID, act, "auto", actFiles)
	}

	result := make([]index.TaskRow, 0, len(byID))
	for _, t := range byID {
		// Re-derive final status after merging retries across grouped activities.
		if t.ev.FinalTest == "passed" && t.row.Status == "blocked" {
			t.row.Status = "done"
		}
		evJSON, _ := json.Marshal(t.ev)
		t.row.EvidenceJSON = string(evJSON)
		if t.row.Title == "" {
			t.row.Title = "(untitled task)"
		}
		result = append(result, t.row)
	}
	// Persist rebuilt tasks & task_activities atomically.
	tx, err := e.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := syncTasks(ctx, tx, byID); err != nil {
		return nil, err
	}
	if startDirtyGen > 0 {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO engine_state(key, value) VALUES('tasks_built_gen', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value WHERE engine_state.value < excluded.value
`, startDirtyGen); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].UpdatedAt > result[j].UpdatedAt
	})

	return result, nil
}

// syncTasks compares the complete grouping inside the write transaction. A changed
// session can regroup other sessions through parent edges or overlapping files.
func syncTasks(ctx context.Context, tx *sql.Tx, next map[string]*taskAcc) error {
	rows, err := tx.QueryContext(ctx, `
SELECT task_id, title, host_id, COALESCE(repo_root, ''), COALESCE(git_branch, ''),
       status, started_at, updated_at, evidence_json FROM tasks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	unchanged := make(map[string]bool, len(next))
	var removed []string
	for rows.Next() {
		var r index.TaskRow
		if err := rows.Scan(&r.TaskID, &r.Title, &r.HostID, &r.RepoRoot, &r.GitBranch, &r.Status, &r.StartedAt, &r.UpdatedAt, &r.EvidenceJSON); err != nil {
			return err
		}
		t := next[r.TaskID]
		if t == nil {
			removed = append(removed, r.TaskID)
			continue
		}
		n := t.row
		unchanged[r.TaskID] = r.Title == n.Title && r.HostID == n.HostID && r.RepoRoot == n.RepoRoot &&
			r.GitBranch == n.GitBranch && r.Status == n.Status && r.StartedAt == n.StartedAt &&
			r.UpdatedAt == n.UpdatedAt && r.EvidenceJSON == n.EvidenceJSON
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// ListTasks exposes rowid order within a task. Remove changed groups before
	// adding any links so an activity can move between tasks in either order.
	links, err := tx.QueryContext(ctx, `SELECT task_id,activity_id,assigned_by FROM task_activities ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer links.Close()
	old := make(map[string][]taskLink, len(next))
	for links.Next() {
		var id string
		var link taskLink
		if err := links.Scan(&id, &link.activityID, &link.assignedBy); err != nil {
			return err
		}
		old[id] = append(old[id], link)
	}
	if err := links.Err(); err != nil {
		return err
	}
	for id, group := range old {
		if t := next[id]; t != nil && slices.Equal(group, t.links) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM task_activities WHERE task_id=?`, id); err != nil {
			return err
		}
		delete(old, id)
	}
	for _, id := range removed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE task_id=?`, id); err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	for id, t := range next {
		if !unchanged[id] {
			r := t.row
			if _, err := tx.ExecContext(ctx, `
INSERT INTO tasks(task_id, title, host_id, repo_root, git_branch, status, started_at, updated_at, evidence_json)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(task_id) DO UPDATE SET
 title=excluded.title, host_id=excluded.host_id, repo_root=excluded.repo_root, git_branch=excluded.git_branch,
 status=excluded.status, started_at=excluded.started_at, updated_at=excluded.updated_at, evidence_json=excluded.evidence_json`, id, r.Title, r.HostID, nullStr(r.RepoRoot), nullStr(r.GitBranch), r.Status, r.StartedAt, r.UpdatedAt, r.EvidenceJSON); err != nil {
				return err
			}
		}
		if old[id] != nil {
			continue
		}
		for _, link := range t.links {
			if _, err := tx.ExecContext(ctx, `INSERT INTO task_activities(task_id,activity_id,assigned_by,updated_at) VALUES(?,?,?,?)`, id, link.activityID, link.assignedBy, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// ListTasks returns stored tasks filtered by optional time range or host.
func (e *Engine) ListTasks(ctx context.Context, fromMs, toMs int64, hostID string) ([]index.TaskRow, error) {
	return e.ListTasksLimit(ctx, fromMs, toMs, hostID, 0)
}

// ListTasksLimit returns stored tasks filtered by optional time range, host, and optional row limit.
func (e *Engine) ListTasksLimit(ctx context.Context, fromMs, toMs int64, hostID string, limit int) ([]index.TaskRow, error) {
	return e.ListVisibleTasks(ctx, fromMs, toMs, hostID, limit, index.SessionFilter{})
}

func (e *Engine) ListVisibleTasks(ctx context.Context, fromMs, toMs int64, hostID string, limit int, filter index.SessionFilter) ([]index.TaskRow, error) {
	var args []any
	where := []string{"1=1"}
	hidden, filterArgs := filter.HiddenSQL()
	if hidden != "" {
		where = append(where, `task_id IN (SELECT t.task_id FROM task_activities t JOIN activities a USING(activity_id)
          WHERE a.session_id NOT IN (`+hidden+`))`)
		args = append(args, filterArgs...)
	}
	if fromMs > 0 {
		where = append(where, "updated_at >= ?")
		args = append(args, fromMs)
	}
	if toMs > 0 {
		where = append(where, "started_at <= ?")
		args = append(args, toMs)
	}
	if hostID != "" {
		where = append(where, "host_id = ?")
		args = append(args, hostID)
	}
	limitSQL := ""
	if limit > 0 {
		limitSQL = " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := e.store.DB().QueryContext(ctx, `
SELECT task_id, title, host_id, COALESCE(repo_root, ''), COALESCE(git_branch, ''),
       status, started_at, updated_at, evidence_json
FROM tasks
WHERE `+strings.Join(where, " AND ")+`
ORDER BY updated_at DESC`+limitSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []index.TaskRow
	byTask := map[string]int{}
	for rows.Next() {
		var r index.TaskRow
		if err := rows.Scan(&r.TaskID, &r.Title, &r.HostID, &r.RepoRoot, &r.GitBranch, &r.Status, &r.StartedAt, &r.UpdatedAt, &r.EvidenceJSON); err != nil {
			return nil, err
		}
		byTask[r.TaskID] = len(out)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		var arows *sql.Rows
		var aerr error
		query := "SELECT t.task_id, t.activity_id FROM task_activities t"
		var aArgs []any
		if hidden != "" {
			query += " JOIN activities a USING(activity_id) WHERE a.session_id NOT IN (" + hidden + ")"
			aArgs = append(aArgs, filterArgs...)
		} else {
			query += " WHERE 1=1"
		}
		if len(out) <= 500 {
			placeholders := make([]string, len(out))
			for i, t := range out {
				placeholders[i] = "?"
				aArgs = append(aArgs, t.TaskID)
			}
			query += " AND t.task_id IN (" + strings.Join(placeholders, ",") + ")"
		}
		arows, aerr = e.store.DB().QueryContext(ctx, query+" ORDER BY t.rowid ASC", aArgs...)
		if aerr != nil {
			return nil, aerr
		}
		defer arows.Close()
		for arows.Next() {
			var tid, aid string
			if err := arows.Scan(&tid, &aid); err != nil {
				return nil, err
			}
			if idx, ok := byTask[tid]; ok {
				out[idx].ActivityIDs = append(out[idx].ActivityIDs, aid)
			}
		}
		if err := arows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func extractEvidence(records []index.RecordRow) Evidence {
	var ev Evidence
	fileSet := map[string]bool{}
	commitSet := map[string]bool{}
	ev.FinalTest = "none"

	for _, r := range records {
		if r.FilePath != "" && !fileSet[r.FilePath] {
			fileSet[r.FilePath] = true
			ev.Files = append(ev.Files, r.FilePath)
		}
		low := strings.ToLower(r.Content)
		ts := int64(0)
		if r.TS != nil {
			ts = *r.TS
		}
		if r.Kind == "tool_result" || r.Kind == "error" {
			switch outcome.ClassifyTestOutput(r.Kind, r.IsError, r.Content) {
			case "failed":
				ev.Tests = append(ev.Tests, TestEvidence{RecordID: r.RecordID, Status: "failed", Summary: firstLineTrim(r.Content, 140), TS: ts})
				ev.FinalTest = "failed"
			case "passed":
				ev.Tests = append(ev.Tests, TestEvidence{RecordID: r.RecordID, Status: "passed", Summary: firstLineTrim(r.Content, 140), TS: ts})
				ev.FinalTest = "passed"
			}
			if strings.Contains(low, "git commit") || strings.Contains(low, "create mode ") {
				line := firstLineTrim(r.Content, 120)
				if line != "" && !commitSet[line] {
					commitSet[line] = true
					ev.Commits = append(ev.Commits, line)
				}
			}
		}
		if r.Kind == "message" && r.Role == "assistant" && len(ev.AgentNotes) < 3 {
			note := firstLineTrim(r.Content, 160)
			if note != "" {
				ev.AgentNotes = append(ev.AgentNotes, note)
			}
		}
	}
	sort.Strings(ev.Files)
	return ev
}

func deriveOutcome(records []index.RecordRow, ev Evidence) string {
	// A later passing test explicitly supersedes an earlier failure in the same activity.
	if ev.FinalTest == "passed" {
		return "ok"
	}
	if ev.FinalTest == "failed" {
		return "error"
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].IsError || records[i].Kind == "error" {
			return "error"
		}
		if records[i].Kind == "message" && records[i].Role == "assistant" {
			return "ok"
		}
	}
	return "unknown"
}

func isExplicitTaskBoundary(r index.RecordRow) bool {
	if r.Kind != "boundary" {
		return false
	}
	low := strings.ToLower(r.Content)
	// Ignore per-turn / token_count telemetry checkpoints emitted by Codex/OpenCode.
	return strings.Contains(low, "compact") || strings.Contains(low, "new task") || strings.Contains(low, "session reset")
}

func isTestFailText(low string) bool {
	return outcome.IsFailText(low)
}

func isTestPassText(low string) bool {
	return outcome.IsPassText(low)
}

func mapOutcomeToStatus(outcome string) string {
	switch outcome {
	case "ok":
		return "done"
	case "error":
		return "blocked"
	case "active":
		return "active"
	default:
		return "unverified"
	}
}

func mergeEvidence(dst *Evidence, src Evidence) {
	seenF := map[string]bool{}
	for _, f := range dst.Files {
		seenF[f] = true
	}
	for _, f := range src.Files {
		if !seenF[f] {
			dst.Files = append(dst.Files, f)
			seenF[f] = true
		}
	}
	dst.Tests = append(dst.Tests, src.Tests...)
	if src.FinalTest != "none" && src.FinalTest != "" {
		dst.FinalTest = src.FinalTest
	}
	dst.Commits = append(dst.Commits, src.Commits...)
	for _, n := range src.AgentNotes {
		if len(dst.AgentNotes) < 5 {
			dst.AgentNotes = append(dst.AgentNotes, n)
		}
	}
}

func hasFileOverlap(a map[string]bool, b []string) bool {
	for _, f := range b {
		if a[f] {
			return true
		}
	}
	return false
}

func firstLineTrim(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	runes := []rune(s)
	if len(runes) > maxLen {
		return string(runes[:maxLen]) + "…"
	}
	return s
}

func (e *Engine) loadAllActivities(ctx context.Context) ([]index.ActivityRow, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
SELECT activity_id, session_id, host_id, COALESCE(repo_root, ''), COALESCE(git_branch, ''),
       started_at, updated_at, outcome, files_json, evidence_json
FROM activities
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []index.ActivityRow
	for rows.Next() {
		var r index.ActivityRow
		if err := rows.Scan(&r.ActivityID, &r.SessionID, &r.HostID, &r.RepoRoot, &r.GitBranch, &r.StartedAt, &r.UpdatedAt, &r.Outcome, &r.FilesJSON, &r.EvidenceJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (e *Engine) loadOverrides(ctx context.Context) (map[string]string, error) {
	rows, err := e.store.DB().QueryContext(ctx, `SELECT activity_id, task_id FROM task_overrides`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, t string
		if err := rows.Scan(&a, &t); err == nil {
			out[a] = t
		}
	}
	return out, rows.Err()
}

func (e *Engine) loadExplicitParents(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	rows, err := e.store.DB().QueryContext(ctx, `SELECT session_id, parent_session_id FROM sessions WHERE parent_session_id IS NOT NULL AND parent_session_id <> ''`)
	if err == nil {
		for rows.Next() {
			var child, parent string
			if rows.Scan(&child, &parent) == nil {
				out[child] = parent
			}
		}
		rows.Close()
	}
	eRows, err := e.store.DB().QueryContext(ctx, `SELECT from_session_id, to_session_id FROM session_edges`)
	if err == nil {
		for eRows.Next() {
			var from, to string
			if eRows.Scan(&from, &to) == nil {
				if _, exists := out[to]; !exists {
					out[to] = from
				}
			}
		}
		eRows.Close()
	}
	return out, nil
}

func (e *Engine) loadSessionTitles(ctx context.Context) (map[string]string, error) {
	rows, err := e.store.DB().QueryContext(ctx, `SELECT session_id, title FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, title string
		if rows.Scan(&id, &title) == nil {
			out[id] = title
		}
	}
	return out, rows.Err()
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
