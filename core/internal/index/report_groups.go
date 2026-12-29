package index

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// ReportClass is local metadata. Neither raw paths nor group names belong in a prompt.
type ReportClass struct {
	Project string
	Groups  []string
}

// Mirror the JSONEncoder representation of MarroCoreKit.SmartGroup.
type reportGroup struct {
	Name               string
	Rules              []reportRule
	Any, Paused        bool
	Included, Excluded []string
}

type reportRule struct {
	Field, Value string
	Exclude      bool
}

func (rule reportRule) matches(r SessionListing) bool {
	v := strings.TrimSpace(rule.Value)
	if v == "" && rule.Field != "orcaDirectory" {
		return false
	}
	switch rule.Field {
	case "agent":
		return r.Agent == v
	case "host":
		return r.Host == v
	case "project":
		return r.Project == v
	case "role":
		return r.Role == v
	case "trigger":
		return r.Trigger == v
	case "title":
		return strings.Contains(strings.ToLower(r.Title), strings.ToLower(v))
	case "titlePrefix":
		return strings.HasPrefix(strings.ToLower(r.Title), strings.ToLower(v))
	case "hint":
		return slices.Contains(r.OriginHints, v)
	case "message":
		return slices.Contains(r.MatchedMessages, v)
	case "request":
		return slices.Contains(r.MatchedPrefixes, v)
	case "directory", "exactDirectory", "orcaDirectory":
		if rule.Field == "orcaDirectory" {
			v = "~/.orca/bots"
		}
		home := strings.HasPrefix(v, "~/")
		if !home && !strings.HasPrefix(v, "/") {
			return false
		}
		parts := func(path string) []string { return strings.FieldsFunc(path, func(r rune) bool { return r == '/' }) }
		target := parts(strings.TrimPrefix(v, "~/"))
		for _, path := range []string{r.Cwd, r.RepoRoot, r.Project} {
			if !strings.HasPrefix(path, "/") {
				continue
			}
			actual := parts(path)
			if home {
				if len(actual) < 2 || (actual[0] != "Users" && actual[0] != "home") {
					continue
				}
				actual = actual[2:]
			}
			if rule.Field == "exactDirectory" && len(actual) != len(target) {
				continue
			}
			if len(actual) >= len(target) && slices.Equal(actual[:len(target)], target) {
				return true
			}
		}
	}
	return false
}

func (g reportGroup) matches(r SessionListing) bool {
	if g.Paused || r.Hidden || slices.Contains(g.Excluded, r.ID) {
		return false
	}
	if slices.Contains(g.Included, r.ID) {
		return true
	}
	hit := false
	for _, rule := range g.Rules {
		matched := rule.matches(r)
		if rule.Exclude {
			if matched {
				return false
			}
		} else if matched {
			hit = true
		} else if !g.Any {
			return false
		}
	}
	return hit
}

// ReportMembership evaluates current rules for the sessions in a report. The
// usage threshold limits group membership only. Excluded paths are never read.
func (s *Store) ReportMembership(ctx context.Context, raw []byte, excluded []SessionDirectory, sessions []string) (map[string]ReportClass, error) {
	out := make(map[string]ReportClass)
	if len(sessions) == 0 {
		return out, nil
	}
	var cfg struct {
		Groups     []reportGroup
		Visibility struct {
			SessionFilter
			Enabled *bool
		}
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, err
		}
	}
	f := cfg.Visibility
	if f.Enabled != nil && !*f.Enabled {
		f.Minimum = 0
	}
	var prefixes, patterns []string
	var recurring, messages bool
	for _, group := range cfg.Groups {
		if group.Paused {
			continue
		}
		for _, rule := range group.Rules {
			switch rule.Field {
			case "trigger":
				recurring = true
			case "hint":
				switch strings.TrimSpace(rule.Value) {
				case "recurring":
					recurring = true
				case "schedule_template":
				default:
					messages = true
				}
			case "message":
				patterns = append(patterns, strings.TrimSpace(rule.Value))
				messages = true
			case "request":
				prefixes = append(prefixes, strings.TrimSpace(rule.Value))
				messages = true
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Recurrence depends on dates outside the report window. Keep those
	// sessions for markRecurring only, never for reading prompts.
	low, args := (SessionFilter{Minimum: f.Minimum}).listingFlag()
	query := `SELECT ` + listingFields + `,COALESCE(s.cwd,''),COALESCE(s.repo_root,''),` + low + ` FROM sessions s ` + visibleListingSQL
	if hidden, params := (SessionFilter{Paths: append(f.Paths, excluded...)}).HiddenSQL(); hidden != "" {
		query += " AND s.session_id NOT IN (" + hidden + ")"
		args = append(args, params...)
	}
	ids, _ := json.Marshal(sessions)
	query += " AND (s.session_id IN (SELECT value FROM json_each(?))"
	args = append(args, string(ids))
	if recurring {
		query += " OR s.trigger_source='unknown'"
	}
	rows, err := tx.QueryContext(ctx, query+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	want := make(map[string]bool, len(sessions))
	for _, id := range sessions {
		want[id] = true
	}
	var candidates []SessionListing
	for rows.Next() {
		var r SessionListing
		if err := rows.Scan(&r.ID, &r.Host, &r.Agent, &r.Title, &r.Project, &r.Branch, &r.Model, &r.Outcome, &r.Parent, &r.Subagent, &r.Started, &r.Updated, &r.Role, &r.Trigger, &r.Cwd, &r.RepoRoot, &r.Hidden); err != nil {
			return nil, err
		}
		if want[r.ID] {
			out[r.ID] = ReportClass{Project: r.Project}
		}
		if r.Hidden {
			continue
		}
		if r.Trigger == "scheduled" {
			r.addHint("schedule_template")
		}
		candidates = append(candidates, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if recurring {
		markRecurring(candidates)
		candidates = slices.DeleteFunc(candidates, func(r SessionListing) bool { return !want[r.ID] })
	}
	if err := matchGroupRequests(ctx, tx, candidates, prefixes, patterns, messages); err != nil {
		return nil, err
	}
	for _, r := range candidates {
		entry := out[r.ID]
		for _, g := range cfg.Groups {
			name := strings.TrimSpace(g.Name)
			if name != "" && g.matches(r) && !slices.Contains(entry.Groups, name) {
				entry.Groups = append(entry.Groups, name)
			}
		}
		out[r.ID] = entry
	}
	return out, nil
}
