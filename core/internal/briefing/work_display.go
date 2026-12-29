package briefing

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

// Look up only records linked by the snapshot. A path is local metadata, not
// a new claim about an outcome and never part of the model input.
type sessionContext struct {
	title, root string
	ambiguous   bool
}

func (g *Generator) workContext(ctx context.Context, row *index.BriefingRow, tasks []index.TaskRow) (map[string]*sessionContext, map[string]string) {
	roots := map[string]map[string]bool{}
	var missing, outcomes []string
	sessions := map[string]*sessionContext{}
	subjects := map[string]string{}
	for _, t := range tasks {
		if root := t.RepoRoot; root != "" && root != "/" {
			if roots[t.HostID] == nil {
				roots[t.HostID] = map[string]bool{}
			}
			roots[t.HostID][root] = true
		}
		for _, ref := range proofs(t) {
			if t.RepoRoot == "" && ref.Session != "" && sessions[ref.Session] == nil {
				sessions[ref.Session] = &sessionContext{}
				missing = append(missing, ref.Session)
			}
			if ref.Status == "committed" || ref.Status == "passed" || ref.Status == "failed" {
				outcomes = append(outcomes, ref.Record)
			}
		}
	}
	if len(missing) > 0 {
		ids, _ := json.Marshal(missing)
		rows, err := g.store.DB().QueryContext(ctx, `SELECT s.session_id,s.host_id,substr(s.title,1,160),coalesce(r.file_path,'')
   FROM sessions s LEFT JOIN records r ON r.session_id=s.session_id AND r.ts BETWEEN ? AND ? AND r.file_path<>''
   WHERE s.session_id IN (SELECT value FROM json_each(?))`, row.WindowStart, row.WindowEnd, string(ids))
		if err == nil {
			for rows.Next() {
				var sid, host, title, file string
				if rows.Scan(&sid, &host, &title, &file) != nil {
					continue
				}
				c := sessions[sid]
				c.title = reportName(timeline.ReviewLabel(title))
				best := ""
				for root := range roots[host] {
					if strings.HasPrefix(path.Clean(file), root+"/") && len(root) > len(best) {
						best = root
					}
				}
				if best != "" {
					if c.root != "" && c.root != best {
						c.ambiguous = true
					}
					c.root = best
				}
			}
			rows.Close()
		}
	}
	if len(outcomes) > 0 {
		ids, _ := json.Marshal(outcomes)
		rows, err := g.store.DB().QueryContext(ctx, `SELECT record_id,substr(content,1,512) FROM records WHERE kind='tool_result' AND record_id IN (SELECT value FROM json_each(?))`, string(ids))
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, text string
				if rows.Scan(&id, &text) != nil {
					continue
				}
				if _, subject, ok := strings.Cut(commitOutput.FindString(text), "] "); ok {
					subjects[id] = cleanReportText(dailyGoal(subject))
				} else if packages := packageLine.FindAllStringSubmatch(text, 2); len(packages) == 1 {
					subjects[id] = reportName(path.Base(packages[0][2]))
				}
			}
		}
	}
	return sessions, subjects
}

var workBullet = regexp.MustCompile(`^- (.+) \[([1-9][0-9]*)\]$`)

// Rebuild only generated work bullets, retaining their original work numbers.
// Unknown formats and custom paragraphs are left alone.
func (g *Generator) restoreWork(ctx context.Context, row *index.BriefingRow) {
	var tasks []index.TaskRow
	if json.Unmarshal([]byte(row.EvidenceJSON), &tasks) != nil || len(tasks) == 0 {
		return
	}
	sessions, subjects := g.workContext(ctx, row, tasks)
	for i, t := range tasks {
		refs := proofs(t)
		if len(refs) == 0 || t.RepoRoot != "" {
			continue
		}
		c := sessions[refs[0].Session]
		if c == nil || c.ambiguous || c.root == "" {
			continue
		}
		tasks[i].RepoRoot = c.root
		tasks[i].ReportLabel = reportProject(c.root)
	}
	type key struct{ host, root, session, status, body string }
	type section struct {
		title string
		lines []string
		seen  map[key]int
	}
	var sections []*section
	groups := map[string]*section{}
	var intro, tail []string
	for _, block := range strings.Split(row.Markdown, "\n\n") {
		lines := strings.Split(block, "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[0], "**") || !strings.HasSuffix(lines[0], "**") {
			if strings.HasPrefix(block, "**") {
				tail = append(tail, block)
			} else if !genericOverview.MatchString(block) {
				intro = append(intro, block)
			}
			continue
		}
		pending := lines[0] == "**待跟进**" || lines[0] == "**Follow-up**"
		for _, line := range lines[1:] {
			m := workBullet.FindStringSubmatch(line)
			if m == nil || strings.Contains(m[1], "[") {
				return
			}
			n, _ := strconv.Atoi(m[2])
			if n < 1 || n > len(tasks) {
				return
			}
			t := tasks[n-1]
			refs := proofs(t)
			if len(refs) == 0 {
				return
			}
			ref := refs[0]
			heading, body := lines[0], m[1]
			if c := sessions[ref.Session]; c != nil && !c.ambiguous && c.root != "" && t.RepoRoot == c.root {
				if pending {
					body = unassignedLabel.ReplaceAllStringFunc(body, func(string) string { return t.ReportLabel + " · " })
				} else {
					heading = "**" + t.ReportLabel + "**"
				}
			}
			if t.Status == "committed" && subjects[ref.Record] != "" {
				body = i18n.Text("提交：", "Commit: ") + subjects[ref.Record]
			} else if t.Status == "test_passed" || t.Status == "test_failed" || t.Status == "needs_retest" {
				prefix, detail := "", body
				if pending {
					if before, after, ok := strings.Cut(body, " · "); ok {
						prefix, detail = before+" · ", after
					}
				}
				if vagueTest.MatchString(detail) {
					goal := subjects[ref.Record]
					if goal == "" {
						goal = reportName(timeline.ReviewLabel(t.Title))
					}
					if goal == "" || strings.Contains(goal, "user_request") || strings.ContainsAny(goal, "？?") {
						if c := sessions[ref.Session]; c != nil {
							goal = c.title
						}
					}
					if goal != "" && !strings.Contains(goal, "user_request") {
						body = prefix + goal + " · " + detail
					}
				}
			}
			if groups[heading] == nil {
				groups[heading] = &section{title: heading, seen: map[key]int{}}
				sections = append(sections, groups[heading])
			}
			group := groups[heading]
			k := key{t.HostID, t.RepoRoot, ref.Session, t.Status, body}
			mark := fmt.Sprintf(" [%d]", n)
			if i, ok := group.seen[k]; ok && ref.Session != "" {
				group.lines[i] += mark
			} else {
				group.seen[k] = len(group.lines)
				group.lines = append(group.lines, "- "+body+mark)
			}
		}
	}
	if len(sections) == 0 {
		return
	}
	for _, group := range sections {
		intro = append(intro, group.title+"\n"+strings.Join(group.lines, "\n"))
	}
	data, err := json.Marshal(tasks)
	if err != nil {
		return
	}
	row.EvidenceJSON = string(data)
	row.Markdown = strings.Join(append(intro, tail...), "\n\n")
}

var unassignedLabel = regexp.MustCompile(`^(?:未归属项目|Unassigned)(?: · P\d+)? · `)
var genericOverview = regexp.MustCompile(`(?i)^(?:最重要的变化是)?(?:相关项目|多个项目|several projects|multiple projects).*(?:提交|测试|commits|tests).*(?:\[[0-9]+\] ){4}`)
var vagueTest = regexp.MustCompile(`(?i)^(?:(?:相关|基础功能相关)?测试(?:通过|未通过)|相关修改后仍需复测|related tests)`)
