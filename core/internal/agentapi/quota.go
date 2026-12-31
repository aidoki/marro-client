package agentapi

import (
	"context"
	"maps"
	"slices"
	"time"

	"marro/core/internal/quota"
)

// No source, diagnostics, account identifiers or credentials cross this boundary.
type sample struct {
	ObservedAt int64          `json:"observedAt"`
	Metrics    []quota.Metric `json:"metrics"`
}

type QuotaInput struct {
	Provider string `json:"provider,omitempty" jsonschema:"One of codex, claude, agy (Antigravity), go (OpenCode Go), zen (OpenCode Zen), deepseek. Omit for all shared providers."`
}

type QuotaResult struct {
	Accounts []Account `json:"accounts"`
}

type Account struct {
	Provider   string   `json:"provider"`
	Status     string   `json:"status" jsonschema:"ok, partial, stale or unavailable. No reading is different from zero remaining."`
	ObservedAt string   `json:"observed_at,omitempty"`
	Metrics    []Metric `json:"metrics"`
}

type Metric struct {
	Label         string  `json:"label"`
	Remaining     float64 `json:"remaining"`
	Unit          string  `json:"unit" jsonschema:"percent (0-100), credits, USD or CNY"`
	ResetAt       string  `json:"reset_at,omitempty"`
	WindowSeconds int64   `json:"window_seconds,omitempty"`
}

func (s *Service) quota(_ context.Context, g *grant, in QuotaInput) (QuotaResult, error) {
	var out QuotaResult
	if len(g.Providers) == 0 {
		return out, errDenied
	}
	names := slices.Sorted(maps.Keys(g.Providers))
	if in.Provider != "" {
		if _, ok := g.Providers[in.Provider]; !ok {
			return out, errDenied
		}
		names = []string{in.Provider}
	}
	now := time.Now()
	for _, name := range names {
		out.Accounts = append(out.Accounts, g.Providers[name].account(name, now))
	}
	return out, nil
}

func (v sample) account(name string, now time.Time) Account {
	a := Account{Provider: name, Status: "unavailable", Metrics: []Metric{}}
	observed := time.Unix(v.ObservedAt, 0)
	if len(v.Metrics) == 0 || v.ObservedAt <= 0 || observed.After(now) {
		return a
	}
	a.ObservedAt = observed.UTC().Format(time.RFC3339)
	// The app polls every five minutes. The Claude status line is updated
	// independently by CLI activity and retains its original observation time.
	ttl := 10 * time.Minute
	if name == "claude" {
		ttl = 30 * time.Minute
	}
	if now.Sub(observed) >= ttl {
		a.Status = "stale"
		return a
	}
	for _, m := range v.Metrics {
		if m.Reset > 0 && m.Reset <= now.Unix() {
			continue
		}
		metric := Metric{Label: publicText(m.Label), Remaining: m.Value, Unit: m.Unit, WindowSeconds: m.WindowSeconds}
		switch m.Unit {
		case "%":
			metric.Unit = "percent"
		case "credits", "积分":
			metric.Unit = "credits"
		case "USD", "CNY":
		default:
			continue
		}
		if m.Reset > 0 {
			metric.ResetAt = time.Unix(m.Reset, 0).UTC().Format(time.RFC3339)
		}
		a.Metrics = append(a.Metrics, metric)
		if len(a.Metrics) >= 32 {
			break
		}
	}
	switch len(a.Metrics) {
	case 0:
		a.Status = "stale"
	case len(v.Metrics):
		a.Status = "ok"
	default:
		a.Status = "partial"
	}
	return a
}
