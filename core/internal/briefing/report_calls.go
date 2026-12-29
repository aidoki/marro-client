package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/providers"
)

// Account for every attempt, including responses rejected by the evidence
// validator. Missing usage must not turn a partially priced run into a total.
func (g *Generator) recordCall(u *index.BriefingUsage, cli string, r providers.Completion) {
	u.Calls++
	v := r.ReportUsage
	if v == nil {
		return
	}
	cost := v.CostUSD
	if v.TokensKnown {
		u.TokenCalls++
		u.InputTokens += v.Input
		u.OutputTokens += v.Output
		u.CacheReadTokens += v.CacheRead
		u.CacheWriteTokens += v.CacheWrite
		if cost == nil && g.EstimateCost != nil && r.Model != "" {
			cost = g.EstimateCost(cli, r.Model, v.Input, v.Output, v.CacheRead, v.CacheWrite)
			if cost != nil {
				u.EstimatedCalls++
			}
		}
	}
	if cost != nil {
		u.CostCalls++
		u.CostUSD += *cost
	}
}

type reportCall func(string) (providers.Completion, error)

func (g *Generator) reportCaller(ctx context.Context, p *providers.Provider, s Schedule, scheduled time.Time, row *index.BriefingRow) reportCall {
	return func(prompt string) (providers.Completion, error) {
		if err := ctx.Err(); err != nil {
			return providers.Completion{}, err
		}
		// claimReport has already reserved the first scheduled call.
		if !scheduled.IsZero() && row.Usage.Calls > 0 {
			if err := chargeCall(ctx, g.store.DB(), s, scheduled); err != nil {
				return providers.Completion{}, err
			}
		}
		p.Timeout = 120 * time.Second
		r, err := p.Complete(ctx, []providers.Message{{Role: "user", Content: prompt}})
		g.recordCall(row.Usage, s.CLI, r)
		return r, err
	}
}

// Each batch uses global IDs but can only cite its own inputs. The final
// pass sees validated lines and their claims, never unchecked model output.
func layeredReport(template Prompt, budget promptBudget, facts []dailyFact, first string, row *index.BriefingRow, call reportCall) dailyResult {
	if row.OmittedCount == 0 {
		return compileDaily(first, facts)
	}
	var lines []dailyLine
	var condensed []dailyFact
	var reason string
	batches := 0
	batch := slices.Clone(facts)
	raw := first
	for {
		accepted, _, _, _ := validateDaily(raw, batch)
		if len(accepted) == 0 {
			if batches == 0 {
				return compileDaily(first, facts)
			}
			reason = "batch_error"
			break
		}
		batches++
		for i, f := range batch {
			text, ok := accepted[i]
			if !ok {
				continue
			}
			section := "progress"
			if followup(f.Claim) {
				section = "followup"
			}
			lines = append(lines, dailyLine{Section: section, Work: f.Work, Claim: f.Claim, Text: text, Refs: f.Refs})
			f.Actions = []string{text}
			condensed = append(condensed, f)
		}
		batch = slices.DeleteFunc(batch, func(f dailyFact) bool { return !f.unsent })
		if len(batch) == 0 {
			break
		}
		prompt, left := renderDaily(template, batch, budget)
		if prompt == "" {
			break
		}
		before := row.Usage.Calls
		reply, err := call(prompt)
		if row.Usage.Calls > before {
			row.WorkCoverage.ModelItems += len(batch) - left
			row.OmittedCount = left
		}
		if err != nil {
			reason = batchReason(err)
			break
		}
		raw = reply.Text
	}
	if batches == 1 {
		out := compileDaily(first, facts)
		if reason != "" {
			out.source = "partial"
			out.reason = reason
		}
		return out
	}
	// The final validator only accepts work IDs for which this run already
	// validated an entire evidence chain, including in later batches.
	allowed := make(map[string]bool, len(lines))
	for _, line := range lines {
		allowed[line.Work] = true
	}
	for i := range facts {
		facts[i].unsent = !allowed[facts[i].Work]
	}
	if reason == "" {
		template.Suffix += i18n.Text(" 这是跨批汇总。actions 为已核验的分批摘要。综合各项目重点，保留未解决风险和原引用。", " Merge the validated batch notes in actions. Keep outstanding risks and the original citations.")
		prompt, left := renderDaily(template, condensed, budget)
		if prompt != "" && left == 0 {
			reply, err := call(prompt)
			if err == nil && strings.TrimSpace(reply.Text) != "" {
				if final := compileDaily(reply.Text, facts); final.source != "local" {
					return final
				}
			}
			reason = batchReason(err)
		}
	}
	data, _ := json.Marshal(lines)
	out := compileDaily(string(data), facts)
	if reason != "" {
		out.source = "partial"
		out.reason = reason
	}
	return out
}

func batchReason(err error) string {
	if errors.Is(err, errReportLimit) {
		return "batch_quota"
	}
	return "batch_error"
}
