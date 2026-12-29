package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
)

func workReport(kind string) bool { return kind == "daily" || kind == "weekly" }

func (g *Generator) groupSettings() ([]byte, []index.SessionDirectory, error) {
	excluded := g.schedule().ExcludedPaths
	if g.SchedulePath == "" {
		return nil, excluded, nil
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(g.SchedulePath), "brief-groups.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, excluded, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var settings struct{ Visibility index.SessionFilter }
	if err = json.Unmarshal(raw, &settings); err != nil {
		return nil, nil, err
	}
	return raw, append(excluded, settings.Visibility.Paths...), nil
}

// A label is presentation-only. Never put a local name or path into a provider
// message, or allow a user-defined group name to manufacture evidence links.
func cleanReportText(name string) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune("[]*<>`\\#|", r) {
			return ' '
		}
		return r
	}, dailyPath.ReplaceAllString(name, "…"))
	return strings.Join(strings.Fields(name), " ")
}

func reportName(name string) string {
	name = cleanReportText(name)
	if chars := []rune(name); len(chars) > 48 {
		return string(chars[:48]) + "…"
	}
	return name
}

func (g *Generator) classifyWork(ctx context.Context, row *index.BriefingRow, tasks []index.TaskRow, raw []byte, excluded []index.SessionDirectory) ([]dailyFact, error) {
	facts := dailyFacts(tasks)
	var sessions []string
	seenSessions := map[string]bool{}
	for _, f := range facts {
		for _, session := range f.sessions {
			if !seenSessions[session] {
				seenSessions[session] = true
				sessions = append(sessions, session)
			}
		}
	}
	bySession, err := g.store.ReportMembership(ctx, raw, excluded, sessions)
	if err != nil {
		return nil, err
	}
	projects := map[[2]string]string{}
	aliases := map[string]string{}
	titles := map[string]string{}
	ambiguous := map[string]bool{}
	for i, t := range tasks {
		f := &facts[i]
		project := t.RepoRoot
		for _, session := range f.sessions {
			c, ok := bySession[session]
			if !ok {
				continue
			}
			// Use the last observation's project for explicit continuations.
			if c.Project != "" {
				project = c.Project
			}
			for _, name := range c.Groups {
				if aliases[name] == "" {
					aliases[name] = fmt.Sprintf("G%d", len(aliases)+1)
				}
				if !slices.Contains(f.Groups, aliases[name]) {
					f.Groups = append(f.Groups, aliases[name])
					if label := reportName(name); label != "" {
						f.groupNames = append(f.groupNames, label)
					}
				}
			}
		}
		key := [2]string{t.HostID, project}
		if projects[key] == "" {
			projects[key] = fmt.Sprintf("P%d", len(projects)+1)
		}
		f.Project = projects[key]
		title := reportProject(project)
		if project == "" || title == "" || title == "." || project == "/" {
			title = i18n.Text("未归属项目", "Unassigned")
		}
		if prev := titles[title]; prev != "" && prev != f.Project {
			ambiguous[title] = true
		}
		titles[title] = f.Project
		f.projectName = title
	}
	for i, f := range facts {
		if ambiguous[f.projectName] {
			facts[i].projectName += " · " + f.Project
		}
		tasks[i].ReportLabel = facts[i].label()
	}
	data, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	row.EvidenceJSON = string(data)
	return facts, nil
}

func (f dailyFact) label() string {
	if len(f.groupNames) == 0 {
		return f.projectName
	}
	return f.projectName + " · " + strings.Join(f.groupNames, " / ")
}

func reportProject(root string) string {
	if _, tail, ok := strings.Cut(root, "/.orca/bots/"); ok {
		bot, _, _ := strings.Cut(tail, "/")
		return "Orca Bot · " + reportName(bot)
	}
	if root == "" || root == "/" {
		return i18n.Text("未归属项目", "Unassigned")
	}
	if strings.HasSuffix(root, "/.orca/threads/home") {
		return "Orca Threads"
	}
	return reportName(path.Base(root))
}
