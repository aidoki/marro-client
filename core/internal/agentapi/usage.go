package agentapi

import (
	"cmp"
	"context"
	"path"
	"slices"
	"time"

	"marro/core/internal/snapshot"
)

type UsageInput struct {
	Window  string `json:"window,omitempty" jsonschema:"Local calendar days including today: 1d, 7d (default), 30d, 90d, or all."`
	Agent   string `json:"agent,omitempty" jsonschema:"Optional exact agent, e.g. codex, claude, agy, pi or opencode."`
	Project string `json:"project,omitempty" jsonschema:"Optional project_ref or unique short project name."`
	GroupBy string `json:"group_by,omitempty" jsonschema:"Group by agent (default), project or model."`
}

type UsageGroup struct {
	Name       string               `json:"name"`
	ProjectRef string               `json:"project_ref,omitempty"`
	Totals     snapshot.LocalTotals `json:"totals"`
}

type UsageResult struct {
	Window  string               `json:"window"`
	From    string               `json:"from_date,omitempty"`
	To      string               `json:"to_date,omitempty"`
	GroupBy string               `json:"group_by"`
	Totals  snapshot.LocalTotals `json:"totals" jsonschema:"Known amounts only, over all shared matching sessions. Absent amounts are unknown. Missing flags indicate incomplete sums."`
	Groups  []UsageGroup         `json:"groups" jsonschema:"Up to 20 groups by known tokens, empty if there are no matching records."`
	More    bool                 `json:"more"`
}

func (s *Service) usage(ctx context.Context, g *grant, in UsageInput) (UsageResult, error) {
	out := UsageResult{Window: cmp.Or(in.Window, "7d"), GroupBy: cmp.Or(in.GroupBy, "agent"), Groups: []UsageGroup{}}
	if !g.Usage {
		return out, errDenied
	}
	scope, err := s.scope(ctx, g, "local", in.Project, in.Agent)
	if err != nil {
		return out, err
	}
	switch out.GroupBy {
	case "agent", "project", "model":
	default:
		return out, errInvalid
	}
	if out.Window != "all" {
		days := map[string]int{"1d": 1, "7d": 7, "30d": 30, "90d": 90}[out.Window]
		if days == 0 {
			return out, errInvalid
		}
		now := time.Now()
		out.From = now.AddDate(0, 0, 1-days).Format(time.DateOnly)
		out.To = now.Format(time.DateOnly)
	}
	total, parts, err := s.snapshot.LocalUsage(ctx, scope, out.From, out.To, out.GroupBy)
	if err != nil {
		return out, err
	}
	out.Totals = total
	for name, part := range parts {
		row := UsageGroup{Totals: *part}
		if out.GroupBy == "project" {
			row.ProjectRef = projectRef("local", name)
			name = path.Base(name)
		}
		row.Name = cmp.Or(publicText(name), "unknown")
		out.Groups = append(out.Groups, row)
	}
	tokens := func(g UsageGroup) int64 {
		if g.Totals.Tokens == nil {
			return -1
		}
		return *g.Totals.Tokens
	}
	slices.SortFunc(out.Groups, func(a, b UsageGroup) int {
		return cmp.Or(cmp.Compare(tokens(b), tokens(a)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ProjectRef, b.ProjectRef))
	})
	if len(out.Groups) > 20 {
		out.More = true
		out.Groups = out.Groups[:20]
	}
	return out, nil
}
