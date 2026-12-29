package briefing

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/outcome"
	"marro/core/internal/timeline"
)

type proof struct {
	Action  string `json:"action,omitempty"`
	Record  string `json:"record_id"`
	Session string `json:"session_id"`
	Host    string `json:"host_id"`
	TS      int64  `json:"ts"`
	Status  string `json:"status"`
}

var (
	packageLine   = regexp.MustCompile(`(?m)^(FAIL|ok)[ \t]+([^\s]+)`)
	commitOutput  = regexp.MustCompile(`(?m)^\[[^\]\n]+ [a-f0-9]{7,40}\] .+`)
	rolloutOutput = regexp.MustCompile(`(?m)^deployment "[^"\n]+" successfully rolled out$`)
)

// Never infer a retry from a shared project, a title, or a bare pass count.
// The index deliberately omits command arguments. Only a named runner target
// can link two results within a task.
func classifyProof(content string, bad bool) (status, target string) {
	if !bad && commitOutput.MatchString(content) {
		return "committed", ""
	}
	if !bad && rolloutOutput.MatchString(content) {
		return "deployed", ""
	}
	status = outcome.ClassifyTestOutput("tool_result", false, content)
	if bad && status == "passed" {
		return "", ""
	}
	if matches := packageLine.FindAllStringSubmatch(content, 2); len(matches) == 1 && ((status == "failed" && matches[0][1] == "FAIL") || (status == "passed" && matches[0][1] == "ok")) {
		target = matches[0][2]
	}
	return
}

func excludedReportPath(filter index.SessionFilter, host, root string) bool {
	return slices.ContainsFunc(filter.Paths, func(d index.SessionDirectory) bool {
		if d.Host != "" && d.Host != host || !path.IsAbs(d.Path) {
			return false
		}
		dir := path.Clean(d.Path)
		return dir == "/" || strings.HasPrefix(path.Clean(root)+"/", dir+"/")
	})
}

func (g *Generator) reportInputs(ctx context.Context, start, end int64, tasks []index.TaskRow) ([]index.TaskRow, error) {
	filter := index.SessionFilter{Paths: g.schedule().ExcludedPaths}
	r, err := g.Review(ctx, start, end, filter, false, false, time.UnixMilli(end+reviewDelay))
	if err != nil {
		return nil, err
	}

	// A host-wide exclusion also covers sessions with no known working directory.
	r.Phases = slices.DeleteFunc(r.Phases, func(p Phase) bool {
		return slices.ContainsFunc(p.Steps, func(s timeline.ReviewStep) bool { return excludedReportPath(filter, s.Host, s.Root) })
	})
	steps := map[string][]timeline.ReviewStep{}
	for _, p := range r.Phases {
		for _, s := range p.Steps {
			steps[s.Activity] = append(steps[s.Activity], s)
		}
	}
	for id := range steps {
		slices.SortFunc(steps[id], func(a, b timeline.ReviewStep) int { return cmp.Compare(a.Seq, b.Seq) })
	}
	rows, err := g.store.DB().QueryContext(ctx, `SELECT a.activity_id,r.seq,r.record_id,r.ts,r.is_error,r.kind,
 CASE WHEN r.kind='tool_result' THEN substr(r.content,1,4096) ELSE '' END
 FROM records r JOIN activities a ON a.session_id=r.session_id AND r.seq BETWEEN a.start_seq AND a.end_seq
 WHERE (r.kind IN ('tool_result','tool_call','error') OR (r.kind='message' AND r.role='user')) AND r.ts BETWEEN ? AND ? ORDER BY r.ts,r.seq,r.record_id`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type group struct {
		task index.TaskRow
		refs []proof
	}
	type key struct{ host, root, task, target string }
	groups := map[key]*group{}
	type stepKey struct {
		activity string
		seq      int
	}
	covered := map[stepKey]bool{}
	actions := map[stepKey]proof{}
	for rows.Next() {
		var id, content, kind string
		var seq int
		var bad bool
		var ref proof
		if err = rows.Scan(&id, &seq, &ref.Record, &ref.TS, &bad, &kind, &content); err != nil {
			return nil, err
		}
		list := steps[id]
		i, _ := slices.BinarySearchFunc(list, seq+1, func(s timeline.ReviewStep, n int) int { return cmp.Compare(s.Seq, n) })
		if i == 0 {
			continue
		}
		s := list[i-1]
		if ref.TS > s.End || ref.TS < s.Start {
			continue
		}
		keyForStep := stepKey{id, s.Seq}
		ref.Host, ref.Session = s.Host, s.Session
		// An assistant message is never a source of execution evidence.
		if kind == "message" || kind == "tool_call" {
			if kind == "message" {
				if actions[keyForStep].Record != "" {
					continue
				}
				ref.Status = "proposed"
			} else {
				ref.Status = "attempted"
			}
			actions[keyForStep] = ref
			continue
		}
		status, target := classifyProof(content, bad)
		if status == "" && (kind == "error" || bad || outcome.IsCommandErrorText(content)) {
			status = "blocked"
		}
		if status == "" {
			continue
		}
		ref.Status = status
		if target == "" {
			target = ref.Record
		}
		k := key{s.Host, s.Root, cmp.Or(s.Task, id), target}
		b := groups[k]
		if b == nil {
			b = &group{task: index.TaskRow{TaskID: ref.Record, Title: s.Intent, HostID: s.Host, RepoRoot: s.Root, StartedAt: ref.TS}}
			groups[k] = b
		}
		b.refs = append(b.refs, ref)
		if !slices.Contains(b.task.ActivityIDs, id) {
			b.task.ActivityIDs = append(b.task.ActivityIDs, id)
		}
		b.task.UpdatedAt = ref.TS
		b.task.Status = map[string]string{"blocked": "blocked", "failed": "blocked", "passed": "verified", "committed": "committed", "deployed": "deployed"}[status]
		covered[keyForStep] = true
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var phases []Phase
	for _, p := range r.Phases {
		before := len(p.Steps)
		p.Steps = slices.DeleteFunc(p.Steps, func(s timeline.ReviewStep) bool { return covered[stepKey{s.Activity, s.Seq}] || idleCheck(s) })
		if len(p.Steps) != before {
			// Never attach a cached composite verdict to a remaining unrelated step.
			if len(p.Steps) > 0 {
				phases = append(phases, (&segment{steps: p.Steps}).phases(end+reviewDelay)...)
			}
		} else if len(p.Steps) > 0 {
			phases = append(phases, p)
		}
	}
	var legacy []index.TaskRow
	for _, t := range tasks {
		if len(t.ActivityIDs) != 0 {
			continue
		}
		if !excludedReportPath(filter, t.HostID, t.RepoRoot) {
			legacy = append(legacy, t)
		}
	}
	out := phaseTopics(phases, legacy)
	// Preserve the phase's original navigation links. Cite its strongest actual
	// action, without promoting a request or a tool call to a successful result.
	byTopic := map[string]proof{}
	for _, p := range phases {
		var chosen proof
		for _, step := range p.Steps {
			a := actions[stepKey{step.Activity, step.Seq}]
			if a.Status == "attempted" || chosen.Record == "" {
				chosen = a
			}
		}
		byTopic[phaseID(p)] = chosen
	}
	for i := range out {
		if ref := byTopic[out[i].TaskID]; ref.Record != "" {
			raw, _ := json.Marshal([]proof{ref})
			out[i].EvidenceJSON = string(raw)
			out[i].Status = ref.Status
		}
	}
	for _, b := range groups {
		raw, _ := json.Marshal(b.refs)
		b.task.EvidenceJSON = string(raw)
		out = append(out, b.task)
	}
	rank := func(t index.TaskRow) int {
		switch t.Status {
		case "blocked":
			return 0
		case "committed", "deployed", "verified":
			return 1
		}
		return 2
	}
	slices.SortFunc(out, func(a, b index.TaskRow) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.UpdatedAt, a.UpdatedAt), cmp.Compare(a.TaskID, b.TaskID))
	})
	return out, nil
}

func proofs(t index.TaskRow) []proof {
	var refs []proof
	if strings.HasPrefix(t.EvidenceJSON, "[") {
		_ = json.Unmarshal([]byte(t.EvidenceJSON), &refs)
	}
	return refs
}

func proofLabel(refs []proof) string {
	switch refs[len(refs)-1].Status {
	case "proposed":
		return i18n.Text("已提出，尚未验证", "Requested, unverified")
	case "attempted":
		return i18n.Text("已尝试，尚未验证", "Attempted, unverified")
	case "blocked":
		return i18n.Text("执行异常", "Execution error")
	case "failed":
		return i18n.Text("测试失败", "Tests failed")
	case "passed":
		if refs[0].Status == "failed" {
			return i18n.Text("首次失败，重试通过", "Initial failure, retry passed")
		}
		return i18n.Text("测试通过", "Tests passed")
	case "committed":
		return i18n.Text("已提交", "Committed")
	case "deployed":
		return i18n.Text("已部署", "Deployed")
	}
	return ""
}

func verdict(t index.TaskRow, n *int) string {
	refs := proofs(t)
	if len(refs) == 0 {
		return ""
	}
	label := proofLabel(refs)
	for range refs {
		*n++
		label += fmt.Sprintf(" [%d]", *n)
	}
	return label
}

var unsupportedClaim = regexp.MustCompile(`(?i)[\[\]]|通过|失败|已完成|已上线|已部署|已提交|成功|passed|failed|deployed|committed|shipped|completed`)

// Use only the saved, redacted topic and its own numbered evidence. Repeated
// events can share a line, but never merge outcomes across sessions or tasks.
func localSummary(topics []reportTopic, limit int) (string, []reportTopic) {
	type key struct{ host, root, session, activity, title, status string }
	seen := map[key]int{}
	var notes []reportTopic
	for _, topic := range topics {
		task := topic.task
		refs := proofs(task)
		if len(refs) == 0 {
			continue
		}
		label := proofLabel(refs)
		if label == "" {
			continue
		}
		k := key{task.HostID, task.RepoRoot, refs[0].Session, strings.Join(task.ActivityIDs, "\x00"), task.Title, label}
		i, ok := seen[k]
		if !ok {
			if len(notes) >= limit {
				continue
			}
			i = len(notes)
			seen[k] = i
			title, _, _ := strings.Cut(task.Title, " · ")
			title = timeline.ReviewLabel(title)
			title = strings.Map(func(r rune) rune {
				if strings.ContainsRune("[]*_`<>\\", r) {
					return ' '
				}
				return r
			}, title)
			title = strings.Join(strings.Fields(title), " ")
			if title == "" {
				title = fmt.Sprintf(i18n.Text("工作项 %d", "Work item %d"), i+1)
			}
			if chars := []rune(title); len(chars) > 38 {
				title = string(chars[:38]) + "…"
			}
			topic.Title = title
			notes = append(notes, topic)
		} else {
			notes[i].Verdict += strings.TrimPrefix(topic.Verdict, label)
		}
	}
	var lines []string
	for _, note := range notes {
		lines = append(lines, "- "+note.Title+" · "+note.Verdict)
	}
	return strings.Join(lines, "\n"), notes
}

// Restore older reports for display without rewriting their snapshots.
func (g *Generator) RestoreSubjects(ctx context.Context, row *index.BriefingRow) {
	if workReport(row.Kind) && row.BodySource != "" {
		g.restoreWork(ctx, row)
		return
	}
	if row.BodySource != "" || row.GenerationStatus != "summarized" || !strings.Contains(row.Markdown, "[") {
		return
	}
	var tasks []index.TaskRow
	if json.Unmarshal([]byte(row.EvidenceJSON), &tasks) != nil {
		return
	}
	var old []string
	n := 0
	for _, task := range tasks {
		if label := verdict(task, &n); label != "" {
			old = append(old, "- "+label)
		}
		if len(old) == 4 {
			break
		}
	}
	if len(old) > 0 && strings.Join(old, "\n") == strings.TrimSpace(row.Markdown) {
		if body, _ := localSummary(numberTopics(tasks), 4); body != "" {
			row.Markdown = body
		}
	}
	if row.Kind == "morning" {
		if strings.HasPrefix(row.Markdown, "**") {
			return
		}
		// Only expand the exact old fallback, never rewrite custom prose.
		if oldBody, _ := localSummary(numberTopics(tasks), 4); oldBody == row.Markdown {
			g.groupMorning(ctx, row, tasks)
			return
		}
		g.addMorningContext(ctx, row, tasks)
	}
}

func checkedSummary(text string, tasks []index.TaskRow) string {
	body, _ := checkTopics(text, numberTopics(tasks), 4)
	return body
}

func checkTopics(text string, topics []reportTopic, limit int) (string, []reportTopic) {
	type subject struct {
		topic    reportTopic
		required bool
	}
	allowed := map[string]subject{}
	for _, t := range topics {
		label := t.Verdict
		if label == "" {
			continue
		}
		allowed[label] = subject{t, t.Status == "blocked" && len(allowed) < limit}
	}
	if len(allowed) == 0 {
		if unsupportedClaim.MatchString(text) {
			text = i18n.Text("有工作记录，尚无可核实的结果。请查看相关任务。", "Activity recorded. No verified outcome yet. See related tasks.")
		}
		return text, []reportTopic{{Title: text}}
	}
	var notes []reportTopic
	// A reference chain must be complete, unique and paired with its exact
	// local verdict. Only a short subject may precede it.
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for _, line := range lines {
		valid := false
		for label, source := range allowed {
			topic, ok := strings.CutSuffix(strings.TrimSpace(line), label)
			topic = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(topic), "-"))
			if ok && topic != "" && strings.Contains(strings.ToLower(source.topic.Title), strings.ToLower(topic)) && len([]rune(topic)) <= 60 && !unsupportedClaim.MatchString(topic) {
				source.topic.Title = topic
				notes = append(notes, source.topic)
				delete(allowed, label)
				valid = true
				break
			}
		}
		if !valid || len(lines) > limit {
			return localSummary(topics, limit)
		}
	}
	for _, source := range allowed {
		if source.required {
			return localSummary(topics, limit)
		}
	}
	return text, notes
}
