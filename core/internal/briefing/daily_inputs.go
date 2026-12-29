package briefing

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/outcome"
	"marro/core/internal/timeline"
)

// The timeline's task ID can join sessions by file overlap alone. Restrict
// daily validation chains to a session or an explicit continuation as well.
type dailyTask struct{ host, root, task, session string }
type dailyWork struct {
	item index.TaskRow
	refs []proof
}

var dailyPath = regexp.MustCompile(`(?:[a-zA-Z]:[\\/]|\\\\|~?/)[^\s，。；]*`)

func dailyGoal(title string) string {
	return dailyPath.ReplaceAllString(timeline.ReviewLabel(title), "…")
}

// A known subdirectory must correspond to the tested package. A root
// file or an edit without a path may affect any test in the task.
func touchesPackage(root, file, target string) bool {
	if root == "" || file == "" || !strings.Contains(target, "/") {
		return true
	}
	dir := path.Dir(strings.TrimPrefix(file, strings.TrimSuffix(root, "/")+"/"))
	return dir == "." || dir == target || strings.HasSuffix(target, "/"+dir)
}

func (w *dailyWork) add(s workStep, p proof, claim string) {
	if len(w.refs) == 0 {
		w.item = index.TaskRow{TaskID: p.Record, HostID: s.Host, RepoRoot: s.Root, Title: s.Intent, StartedAt: p.TS}
	}
	if !slices.Contains(w.item.ActivityIDs, s.Activity) {
		w.item.ActivityIDs = append(w.item.ActivityIDs, s.Activity)
	}
	w.refs = append(w.refs, p)
	w.item.UpdatedAt = p.TS
	w.item.Status = claim
}

// Persist only normalized facts. A later week can replay a retry or edit
// against the previous day's result without storing raw command output.
type workStep struct {
	Activity, Task, Root, Intent, Session, Host string
	Seq                                         int
}
type workEvent struct {
	Step                             workStep
	Proof                            proof
	Kind, Tool, File, Parent, Target string
	CommandError, ExitOne            bool
}

func (g *Generator) scanWork(ctx context.Context, start, end int64, excluded []index.SessionDirectory) ([]workEvent, error) {
	filter := index.SessionFilter{Paths: excluded}
	work, _, err := g.timeline.ReviewSteps(ctx, start, end, filter)
	if err != nil {
		return nil, err
	}
	steps := map[string][]timeline.ReviewStep{}
	for _, s := range work {
		if !excludedReportPath(filter, s.Host, s.Root) && !idleCheck(s) {
			steps[s.Activity] = append(steps[s.Activity], s)
		}
	}
	for id := range steps {
		slices.SortFunc(steps[id], func(a, b timeline.ReviewStep) int { return cmp.Compare(a.Seq, b.Seq) })
	}
	querySQL := `SELECT a.activity_id,r.seq,r.record_id,COALESCE(r.ts,a.started_at),r.is_error,r.kind,
 COALESCE(r.tool_name,''),CASE WHEN r.kind='tool_result' THEN substr(r.content,1,4096) ELSE '' END,
 COALESCE(s.parent_session_id,''),COALESCE(r.file_path,'')
 FROM activities a JOIN sessions s USING(session_id)
 JOIN records r ON r.session_id=a.session_id AND r.seq BETWEEN a.start_seq AND a.end_seq
 WHERE a.updated_at>=? AND a.started_at<=? AND COALESCE(r.ts,a.started_at) BETWEEN ? AND ?
 AND (r.kind IN ('tool_result','tool_call','error') OR (r.kind='message' AND r.role='user'))`
	args := []any{start, end, start, end}
	if sql, values := filter.HiddenSQL(); sql != "" {
		querySQL += " AND a.session_id NOT IN (" + sql + ")"
		args = append(args, values...)
	}
	rows, err := g.store.DB().QueryContext(ctx, querySQL+" ORDER BY COALESCE(r.ts,a.started_at),r.seq,r.record_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []workEvent
	for rows.Next() {
		var id, kind, tool, content, parent, file string
		var seq int
		var bad bool
		var p proof
		if err = rows.Scan(&id, &seq, &p.Record, &p.TS, &bad, &kind, &tool, &content, &parent, &file); err != nil {
			return nil, err
		}
		list := steps[id]
		i, _ := slices.BinarySearchFunc(list, seq+1, func(s timeline.ReviewStep, n int) int { return cmp.Compare(s.Seq, n) })
		if i == 0 {
			continue
		}
		s := list[i-1]
		if p.TS < s.Start || p.TS > s.End {
			continue
		}
		p.Session, p.Host = s.Session, s.Host
		e := workEvent{Step: workStep{id, s.Task, s.Root, dailyGoal(s.Intent), s.Session, s.Host, s.Seq}, Kind: kind}
		switch kind {
		case "tool_call":
			e.Tool, e.File = tool, file
			p.Action = strings.Join(s.Operations, " · ")
		case "tool_result", "error":
			p.Status, e.Target = classifyProof(content, bad)
			e.Parent = parent
			e.ExitOne = strings.TrimSpace(content) == "exit status 1"
			e.CommandError = kind == "error" || bad || outcome.IsCommandErrorText(content)
			if p.Status == "" && !e.CommandError {
				continue
			}
		}
		e.Proof = p
		events = append(events, e)
	}
	return events, rows.Err()
}

func reduceWork(events []workEvent, tasks []index.TaskRow, excluded []index.SessionDirectory) ([]index.TaskRow, error) {
	filter := index.SessionFilter{Paths: excluded}
	type turn struct {
		activity string
		seq      int
	}
	actions := map[turn]proof{}
	resolved := map[turn]bool{}
	query := map[turn]bool{}
	tests := map[dailyTask]map[string]*dailyWork{}
	issues := map[turn]*dailyWork{}
	var groups []*dailyWork
	create := func() *dailyWork { w := &dailyWork{}; groups = append(groups, w); return w }
	for _, e := range events {
		s, p := e.Step, e.Proof
		id, kind, tool, file, parent := s.Activity, e.Kind, e.Tool, e.File, e.Parent
		k := turn{id, s.Seq}
		key := dailyTask{s.Host, s.Root, cmp.Or(s.Task, id), s.Session}
		switch kind {
		case "message":
			if actions[k].Record == "" {
				p.Status = "proposed"
				p.Action = i18n.Text("提出需求", "Requested")
				actions[k] = p
			}
			continue
		case "tool_call":
			p.Status = "attempted"
			p.Action = cmp.Or(p.Action, i18n.Text("调用工具", "Used a tool"))
			query[k] = false
			switch strings.ToLower(tool) {
			case "grep", "rg", "glob":
				query[k] = true
			case "edit", "write", "write_file", "edit_file", "apply_patch", "multiedit", "str_replace_editor":
				p.Action = i18n.Text("编辑文件", "Edited files")
				for target, test := range tests[key] {
					if !touchesPackage(s.Root, file, target) {
						continue
					}
					if test.item.Status == "test_passed" || test.item.Status == "test_recovered" {
						test.add(s, p, "needs_retest")
						resolved[k] = true
					}
				}
			}
			actions[k] = p
			continue
		}
		status, target := p.Status, e.Target
		switch status {
		case "passed", "failed":
			if target == "" {
				target = p.Record
			}
			if tests[key] == nil {
				tests[key] = map[string]*dailyWork{}
			}
			w := tests[key][target]
			// Only a direct continuation may take over a previous chain.
			// Sibling agents may share an ancestor and work on the same target.
			if w == nil && parent != "" {
				prior := key
				prior.session = parent
				w = tests[prior][target]
				delete(tests[prior], target)
			}
			if w == nil {
				w = create()
			}
			tests[key][target] = w
			claim := "test_" + status
			if status == "passed" && (w.item.Status == "test_failed" || w.item.Status == "test_recovered") {
				claim = "test_recovered"
			}
			p.Action = i18n.Text("运行测试", "Ran tests")
			w.add(s, p, claim)
		case "committed", "deployed":
			p.Action = i18n.Text("提交变更", "Committed changes")
			if status == "deployed" {
				p.Action = i18n.Text("部署服务", "Deployed service")
			}
			create().add(s, p, status)
		default:
			if query[k] && e.ExitOne {
				continue
			}
			if !e.CommandError {
				continue
			}
			// A failed command need not block the goal. Keep its trace separate
			// from test results and never infer delivery from the next exit code.
			if issues[k] == nil {
				issues[k] = create()
			}
			p.Status = "blocked"
			p.Action = i18n.Text("执行异常，影响待确认", "Command error, impact unknown")
			issues[k].add(s, p, "uncertain")
		}
		resolved[k] = true
	}
	for _, e := range events {
		s := e.Step
		k := turn{s.Activity, s.Seq}
		if p := actions[k]; !resolved[k] && p.Record != "" {
			create().add(s, p, p.Status)
			delete(actions, k)
		}
	}
	var out []index.TaskRow
	for _, w := range groups {
		data, err := json.Marshal(w.refs)
		if err != nil {
			return nil, err
		}
		w.item.EvidenceJSON = string(data)
		out = append(out, w.item)
	}
	for _, t := range tasks {
		if len(t.ActivityIDs) > 0 || excludedReportPath(filter, t.HostID, t.RepoRoot) {
			continue
		}
		t.Title = dailyGoal(t.Title)
		t.Status = "unverified"
		if clean := reportTopics([]index.TaskRow{t}); len(clean) > 0 {
			out = append(out, clean[0])
		}
	}
	rank := func(t index.TaskRow) int {
		switch t.Status {
		case "test_failed", "blocked":
			return 0
		case "test_passed", "test_recovered", "needs_retest", "committed", "deployed":
			return 1
		case "uncertain":
			return 3
		}
		return 2
	}
	slices.SortFunc(out, func(a, b index.TaskRow) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.TaskID, b.TaskID))
	})
	return out, nil
}

// A silent poll may still have changed files or reported a failure.
func idleCheck(s timeline.ReviewStep) bool {
	return !s.Failed && s.Test == "" && s.Commits == 0 && len(s.Files) == 0 && strings.EqualFold(strings.TrimSpace(s.Outcome), "NO_REPLY")
}
