package adapters

import (
	"math"
	"time"
)

// ReadPricedUsage returns the billing counters and recorded USD amounts for a session.
func ReadPricedUsage(agent, path, native string) []PricedUsage {
	var groups []PricedUsage
	readUsage(agent, path, native, func(samples []usageSample) { groups = groupPricedUsage(agent, samples) })
	return groups
}

func moneyValue(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok && n >= 0 && !math.IsInf(n, 0) && !math.IsNaN(n)
}

func recordedCost(v any) map[string]float64 {
	if n, ok := moneyValue(v); ok {
		return map[string]float64{"total": n}
	}
	obj := asMap(v)
	if obj == nil {
		return nil
	}
	var result map[string]float64
	for src, key := range map[string]string{"input": "input", "output": "output", "cacheRead": "cache_read", "cacheWrite": "cache_write", "total": "total"} {
		if n, ok := moneyValue(obj[src]); ok {
			if result == nil {
				result = map[string]float64{}
			}
			result[key] = n
		}
	}
	return result
}

func groupPricedUsage(agent string, samples []usageSample) []PricedUsage {
	type key struct {
		date, model, provider string
		fields                uint8
	}
	var order []key
	byKey := map[key][]usageSample{}
	for _, s := range samples {
		var k key
		if s.at != nil {
			k.date = s.at.Format(time.DateOnly)
		}
		if s.model != nil {
			k.model = *s.model
		}
		if s.provider != nil {
			k.provider = *s.provider
		}
		for i, name := range []string{"total", "input", "output", "cache_read", "cache_write"} {
			if _, ok := s.estimate[name]; ok {
				k.fields |= 1 << i
			}
		}
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], s)
	}
	var groups []PricedUsage
	for _, k := range order {
		rows := byKey[k]
		group := PricedUsage{Date: k.date, TokenUsage: summarizeTokenUsage(agent, rows, nil, nil, false), Model: rows[0].model, Provider: rows[0].provider}
		if group.TotalTokens != nil && k.date != "" {
			group.HourlyTokens = make(map[int]int64)
			byHour := make(map[int][]usageSample)
			byMinute := make(map[int][]usageSample)
			for _, row := range rows {
				hour := row.at.Hour()
				byHour[hour] = append(byHour[hour], row)
				minute := hour*60 + row.at.Minute()
				byMinute[minute] = append(byMinute[minute], row)
			}
			group.MinuteBreakdown = make(map[int]MinuteBreakdown)
			for minute, records := range byMinute {
				usage := summarizeTokenUsage(agent, records, nil, nil, false)
				if usage.TotalTokens != nil || usage.InputTokens != nil || usage.OutputTokens != nil || usage.CacheReadTokens != nil {
					group.MinuteBreakdown[minute] = MinuteBreakdown{
						Total: usage.TotalTokens, HourlyBreakdown: HourlyBreakdown{Input: usage.InputTokens, Output: usage.OutputTokens, CacheRead: usage.CacheReadTokens},
					}
				}
			}
			group.HourlyBreakdown = make(map[int]HourlyBreakdown)
			for hour, samples := range byHour {
				usage := summarizeTokenUsage(agent, samples, nil, nil, false)
				if usage.TotalTokens != nil {
					group.HourlyTokens[hour] = *usage.TotalTokens
				}
				if usage.InputTokens != nil || usage.OutputTokens != nil || usage.CacheReadTokens != nil {
					group.HourlyBreakdown[hour] = HourlyBreakdown{Input: usage.InputTokens, Output: usage.OutputTokens, CacheRead: usage.CacheReadTokens}
				}
			}
		}
		if k.fields != 0 {
			group.Estimate = map[string]float64{}
			for _, s := range rows {
				for field, n := range s.estimate {
					group.Estimate[field] += n
				}
			}
		}
		groups = append(groups, group)
	}
	return groups
}

// The CLI result can supply a final model charge for messages which omit costs.
// Keep per-message charges when all of them are recorded, including zero.
func applyClaudeResultCosts(rows []usageSample, result map[string]any) {
	byModel := map[string][]int{}
	for i, row := range rows {
		id := ""
		if row.model != nil {
			id = *row.model
		}
		byModel[id] = append(byModel[id], i)
	}
	for id, indexes := range byModel {
		cost, ok := moneyValue(asMap(asMap(result["modelUsage"])[id])["costUSD"])
		if !ok && len(byModel) == 1 {
			cost, ok = moneyValue(result["total_cost_usd"])
		}
		if !ok {
			continue
		}
		messages := make([]usageSample, len(indexes))
		for j, i := range indexes {
			messages[j] = rows[i]
		}
		allocateRemainingCost(messages, cost)
		for j, i := range indexes {
			rows[i].estimate = messages[j].estimate
		}
	}
}

// When only an aggregate dollar amount is recorded, retain message costs and
// apportion the unassigned amount by token count for daily reporting.
func allocateRemainingCost(rows []usageSample, total float64) {
	var missing []int
	var tokens int64
	for i, row := range rows {
		if cost, ok := row.estimate["total"]; ok {
			total -= cost
		} else if row.total != nil && *row.total > 0 {
			missing = append(missing, i)
			tokens += *row.total
		}
	}
	if total < 0 || tokens == 0 {
		return
	}
	for _, i := range missing {
		n := *rows[i].total
		share := total
		if n < tokens {
			share *= float64(n) / float64(tokens)
		}
		if rows[i].estimate == nil {
			rows[i].estimate = map[string]float64{}
		}
		rows[i].estimate["total"] = share
		tokens -= n
		total -= share
	}
}
