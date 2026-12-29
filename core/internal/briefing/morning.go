package briefing

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

type morningBatch struct {
	prompt string
	topics []reportTopic
}

// Keep reference chains whole. A topic too large even on its own must not
// prevent smaller topics later in the priority order from being sent.
func morningBatches(p Prompt, topics []reportTopic, budget promptBudget) []morningBatch {
	header := p.Prefix + p.Text + p.Suffix + "\n"
	if !budget.take(header + "[]") {
		return nil
	}
	var batches []morningBatch
	var batch morningBatch
	var body strings.Builder
	left := budget
	flush := func() {
		if len(batch.topics) == 0 {
			return
		}
		batch.prompt = header + "[" + body.String() + "]"
		batches = append(batches, batch)
		batch = morningBatch{}
		body.Reset()
	}
	for _, topic := range topics {
		data, _ := json.Marshal(topic)
		piece := string(data)
		if len(batch.topics) > 0 {
			piece = "," + piece
		}
		if !left.take(piece) {
			fresh := budget
			piece = string(data)
			if !fresh.take(piece) {
				continue
			}
			flush()
			left = fresh
		}
		body.WriteString(piece)
		batch.topics = append(batch.topics, topic)
	}
	flush()
	return batches
}

// Only verified batch subjects and their original verdicts enter the merge.
func finishMorning(p Prompt, budget promptBudget, batches []morningBatch, first string, row *index.BriefingRow, call reportCall) string {
	var notes []reportTopic
	var summaries []string
	raw := first
	for i, b := range batches {
		if i > 0 {
			before := row.Usage.Calls
			reply, err := call(b.prompt)
			if row.Usage.Calls > before {
				row.OmittedCount -= len(b.topics)
			}
			if err != nil || strings.TrimSpace(reply.Text) == "" {
				row.FallbackReason = batchReason(err)
				break
			}
			raw = reply.Text
		}
		summary, selected := checkTopics(raw, b.topics, len(b.topics))
		if len(batches) == 1 {
			return summary
		}
		summaries = append(summaries, summary)
		notes = append(notes, selected...)
	}
	if len(summaries) > 1 && row.FallbackReason == "" {
		p.Suffix += i18n.Text(" 综合各批摘要，优先保留阻塞，沿用原引用。", " Merge batch summaries, prioritizing blockers and preserving citations.")
		merged := morningBatches(p, notes, budget)
		if len(merged) == 1 && len(merged[0].topics) == len(notes) {
			reply, err := call(merged[0].prompt)
			if err == nil && strings.TrimSpace(reply.Text) != "" {
				body, _ := checkTopics(reply.Text, notes, len(notes))
				return body
			}
			row.FallbackReason = batchReason(err)
		}
	}
	return strings.Join(summaries, "\n")
}

var morningCitations = regexp.MustCompile(` \[([0-9]+)\](?: \[[0-9]+\])*$`)

// Resolve context locally after model selection. The first citation identifies
// the task even when the model reorders items or a retry has several proofs.
func (g *Generator) addMorningContext(ctx context.Context, row *index.BriefingRow, tasks []index.TaskRow) {
	type source struct{ project, session string }
	sources := map[int]source{}
	n := 1
	for _, task := range tasks {
		refs := proofs(task)
		if len(refs) == 0 {
			continue
		}
		project := path.Base(task.RepoRoot)
		if project == "." || project == "/" {
			project = ""
		}
		sources[n] = source{reportName(project), refs[0].Session}
		n += len(refs)
	}
	lines := strings.Split(row.Markdown, "\n")
	for i, line := range lines {
		body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
		if strings.HasPrefix(body, "【") {
			continue
		}
		match := morningCitations.FindStringSubmatch(body)
		if match == nil {
			continue
		}
		id, _ := strconv.Atoi(match[1])
		src := sources[id]
		var title string
		if src.session != "" {
			// Sessions may have expired since an older report was saved.
			_ = g.store.DB().QueryRowContext(ctx, "SELECT substr(title,1,200) FROM sessions WHERE session_id=?", src.session).Scan(&title)
		}
		title = reportName(timeline.ReviewLabel(title))
		label := src.project
		if title != "" && title != label && !strings.Contains(body, title) && !unsupportedClaim.MatchString(title) {
			if label != "" {
				label += " · "
			}
			label += title
		}
		if label != "" {
			lines[i] = "- 【" + label + "】" + body
		}
	}
	row.Markdown = strings.Join(lines, "\n")
}

var idleNotice = regexp.MustCompile(`(?i)\bNO_REPLY\b|未返回回复|未回复.*(?:消息|采取)|未作回复|没有其他动作|未收到回复|no (?:reply|response or action)`)

// Rank by the validated selection, then restore uncovered work from the
// snapshot. Never use an annotation's free-form summary as outcome evidence.
func (g *Generator) groupMorning(ctx context.Context, row *index.BriefingRow, tasks []index.TaskRow) {
	_, notes := localSummary(numberTopics(tasks), len(tasks))
	if len(notes) == 0 {
		return
	}
	rank := map[string]int{}
	selected := map[string]string{}
	for i, line := range strings.Split(row.Markdown, "\n") {
		if m := morningCitations.FindStringSubmatch(line); m != nil {
			rank[m[1]] = i + 1
			selected[m[1]] = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		}
	}
	type item struct {
		project, session, subject, status, label, marks string
		priority                                        int
	}
	var items []item
	var ids []string
	concise := map[string]bool{}
	for _, note := range notes {
		refs := proofs(note.task)
		label := proofLabel(refs)
		last := refs[len(refs)-1].Status
		if (last == "attempted" || last == "proposed") && (idleNotice.MatchString(note.task.Title) || strings.HasPrefix(note.Title, "──── From:")) {
			continue
		}
		marks := strings.TrimPrefix(note.Verdict, label)
		m := morningCitations.FindStringSubmatch(marks)
		if m == nil {
			continue
		}
		order := rank[m[1]]
		if order == 0 {
			order = len(tasks) + 1
		}
		subject := note.Title
		if prefix, ok := strings.CutSuffix(selected[m[1]], note.Verdict); ok {
			short := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(prefix), "·"))
			if short != "" && strings.Contains(note.task.Title, short) && !unsupportedClaim.MatchString(short) {
				subject = reportName(timeline.ReviewLabel(short))
			}
		}
		if !strings.ContainsAny(subject, "？?…") {
			concise[refs[0].Session] = true
		}
		ids = append(ids, refs[0].Session)
		items = append(items, item{reportProject(note.task.RepoRoot), refs[0].Session, subject, last, label, marks, order})
	}
	// Older fallbacks included entire user questions. Prefer the short phases
	// from the same session, but never discard its only subject or a result.
	items = slices.DeleteFunc(items, func(it item) bool {
		return it.session != "" && concise[it.session] && (it.status == "attempted" || it.status == "proposed") && strings.ContainsAny(it.subject, "？?…") && len([]rune(it.subject)) > 24
	})
	if len(items) == 0 {
		row.Markdown = i18n.Text("仅有例行检查，暂无需要跟进的变化。", "Only routine checks were recorded. No changes need attention.")
		return
	}
	slices.SortStableFunc(items, func(a, b item) int { return a.priority - b.priority })
	titles := map[string]string{}
	data, _ := json.Marshal(ids)
	rows, err := g.store.DB().QueryContext(ctx, "SELECT session_id,substr(title,1,200) FROM sessions WHERE session_id IN (SELECT value FROM json_each(?))", string(data))
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, title string
			if rows.Scan(&id, &title) == nil {
				title = reportName(timeline.ReviewLabel(title))
				if !unsupportedClaim.MatchString(title) && !strings.HasPrefix(title, "────") && title != "你好" && len([]rune(title)) <= 32 {
					titles[id] = title
				}
			}
		}
	}
	// Fold repeated steps only within one session and verdict. Keep each
	// subject next to its citations and break long runs into readable lines.
	type key struct{ project, session, label string }
	type line struct {
		key
		subjects []string
		marks    string
		blocked  bool
	}
	current := map[key]*line{}
	groups := map[string][]*line{}
	var projects, pending, plans []string
	planned := map[string]bool{}
	workload := map[string]int{}
	for _, it := range items {
		workload[it.project]++
		k := key{it.project, it.session, it.label}
		if k.session == "" {
			k.session = it.subject
		}
		l := current[k]
		repeat := l != nil && slices.Contains(l.subjects, it.subject)
		if !repeat && (l == nil || len([]rune(strings.Join(l.subjects, "")+it.subject)) > 46) {
			l = &line{key: k, blocked: it.status == "failed" || it.status == "blocked"}
			current[k] = l
			if groups[it.project] == nil {
				projects = append(projects, it.project)
			}
			groups[it.project] = append(groups[it.project], l)
		}
		if !repeat {
			l.subjects = append(l.subjects, it.subject)
		}
		l.marks += it.marks
		if l.blocked && len(plans) == 0 {
			plans = append(plans, fmt.Sprintf(i18n.Text("- 先排查「%s」的失败原因，修复后复测。", "- Investigate the failure in “%s” first, then rerun the check."), it.subject)+it.marks)
			planned[it.project] = true
		}
	}
	// When there is no blocker, prefer active projects over isolated lookups.
	slices.SortStableFunc(items, func(a, b item) int { return workload[b.project] - workload[a.project] })
	for _, it := range items {
		if len(plans) >= 2 {
			break
		}
		if it.status != "attempted" || planned[it.project] || strings.ContainsAny(it.subject, "？?…") {
			continue
		}
		tip := i18n.Text("- %s：核对「%s」的结果，记录仍需处理的问题。", "- %s: Verify the outcome of “%s” and note any remaining issues.")
		if len(plans) > 0 {
			tip = i18n.Text("- %s：对照「%s」的目标检查还有哪些遗漏。", "- %s: Check for gaps against the goal of “%s”.")
		}
		plans = append(plans, fmt.Sprintf(tip, it.project, it.subject)+it.marks)
		planned[it.project] = true
	}
	var blocks []string
	if len(plans) > 0 {
		blocks = append(blocks, i18n.Text("**今日建议**", "**Today’s suggestions**")+"\n"+strings.Join(plans, "\n"))
	}
	for _, project := range projects {
		block := []string{"**" + project + "**"}
		previous := ""
		for _, l := range groups[project] {
			subject := strings.Join(l.subjects, i18n.Text("、", ", "))
			title := titles[l.session]
			if strings.Contains(subject, title) || title == project {
				title = ""
			}
			body := subject + " · " + l.label + l.marks
			if l.blocked {
				context := project
				if title != "" {
					context += " · " + title
				}
				pending = append(pending, "- 【"+context+"】"+body)
				continue
			}
			if title != "" && title != previous {
				body = title + " · " + body
			}
			previous = title
			block = append(block, "- "+body)
		}
		if len(block) > 1 {
			blocks = append(blocks, strings.Join(block, "\n"))
		}
	}
	if len(pending) > 0 {
		blocks = append(blocks, i18n.Text("**待跟进**", "**Follow-up**")+"\n"+strings.Join(pending, "\n"))
	}
	row.Markdown = strings.Join(blocks, "\n\n")
}
