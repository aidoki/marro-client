package providers

import "math"

// ReportUsage is a single CLI completion's disjoint token counts and the
// dollar amount reported by the CLI, which may itself be an estimate.
type ReportUsage struct {
	Input, Output, CacheRead, CacheWrite int64
	TokensKnown                          bool
	CostUSD                              *float64
}

func reportCost(value any) *float64 {
	if parts, ok := value.(map[string]any); ok {
		value = parts["total"]
	}
	if cost, ok := value.(float64); ok && cost >= 0 && !math.IsInf(cost, 0) {
		return &cost
	}
	return nil
}

func reportCount(value any, optional bool) (int64, bool) {
	switch n := value.(type) {
	case nil:
		return 0, optional
	case *int:
		if n == nil {
			return 0, optional
		}
		return int64(*n), *n >= 0
	case float64:
		return int64(n), n >= 0 && n == float64(int64(n))
	}
	return 0, false
}

func reportUsage(input, output, read, write, cost any) *ReportUsage {
	in, okIn := reportCount(input, false)
	out, okOut := reportCount(output, false)
	r, okRead := reportCount(read, true)
	w, okWrite := reportCount(write, true)
	u := &ReportUsage{CostUSD: reportCost(cost)}
	if okIn && okOut && okRead && okWrite {
		u.Input, u.Output, u.CacheRead, u.CacheWrite = in, out, r, w
		u.TokensKnown = true
	}
	return u
}

func codexReportUsage(event map[string]any) *ReportUsage {
	raw, _ := event["usage"].(map[string]any)
	u := reportUsage(raw["input_tokens"], raw["output_tokens"], raw["cached_input_tokens"], raw["cache_write_input_tokens"], event["total_cost_usd"])
	// Codex input already includes cache hits and writes; output includes reasoning.
	if u.Input < u.CacheRead || u.Input-u.CacheRead < u.CacheWrite {
		return &ReportUsage{CostUSD: u.CostUSD}
	}
	u.Input -= u.CacheRead + u.CacheWrite
	return u
}
