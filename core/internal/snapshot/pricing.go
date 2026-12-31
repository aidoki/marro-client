package snapshot

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// USD per million tokens. A missing price differs from an explicitly free class.
type modelRates struct {
	Input  *float64 `json:"input,omitempty"`
	Output *float64 `json:"output,omitempty"`
	Read   *float64 `json:"cache_read,omitempty"`
	Write  *float64 `json:"cache_write,omitempty"`
}

type priceTable map[string]modelRates

// Author offers from models.dev/catalog.json?type=all, 2026-12-22.
//
//go:embed models-dev.json
var embeddedPrices []byte

func initialPrices(cache string) priceTable {
	var table priceTable
	if data, err := os.ReadFile(cache); err == nil && json.Unmarshal(data, &table) == nil && len(table) > 0 {
		return table
	}
	table = priceTable{}
	if err := json.Unmarshal(embeddedPrices, &table); err != nil {
		panic(err)
	}
	for id, rate := range table {
		if _, short, ok := strings.Cut(id, "/"); ok {
			table[short] = rate
		}
	}
	return table
}

// Match the desktop catalog: prefer the author's own offer, otherwise use
// a single provider's card. Never mix the cheapest fields across providers.
func parseCatalog(data []byte) (priceTable, error) {
	var doc struct {
		Models    map[string]json.RawMessage
		Providers map[string]struct {
			Models map[string]struct {
				Canonical string `json:"canonical_model_id"`
				Status    string
				Cost      modelRates
			}
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("missing canonical models")
	}
	table := priceTable{}
	aliases := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(doc.Providers)) {
		p := doc.Providers[name]
		for _, id := range slices.Sorted(maps.Keys(p.Models)) {
			row := p.Models[id]
			if row.Status == "alpha" || (row.Cost.Input == nil && row.Cost.Output == nil) {
				continue
			}
			key := strings.ToLower(name + "/" + id)
			table[key] = row.Cost
			target := key
			for _, candidate := range []string{row.Canonical, id, key} {
				if _, exists := doc.Models[candidate]; exists {
					target = strings.ToLower(candidate)
					if _, ok := table[target]; !ok {
						table[target] = row.Cost
					}
					break
				}
			}
			short := strings.ToLower(id)
			if prev, ok := aliases[short]; ok && prev != target {
				aliases[short] = ""
			} else {
				aliases[short] = target
			}
		}
	}
	if len(table) == 0 {
		return nil, fmt.Errorf("missing provider prices")
	}
	shortIDs := map[string]string{}
	for k := range doc.Models {
		id := strings.ToLower(k)
		short := id
		if _, suffix, ok := strings.Cut(id, "/"); ok {
			short = suffix
		}
		if _, ok := shortIDs[short]; ok {
			shortIDs[short] = ""
		} else {
			shortIDs[short] = id
		}
	}
	maps.Copy(aliases, shortIDs)
	for alias, k := range aliases {
		if rate, ok := table[k]; ok {
			if _, exists := table[alias]; !exists {
				table[alias] = rate
			}
		}
	}
	return table, nil
}

func (b *Builder) priceCache() string {
	return filepath.Join(filepath.Dir(b.path), "model-prices.json")
}

// RunPriceUpdates refreshes the public directory independently of ingestion.
// No session data or model IDs leave this machine.
func (b *Builder) RunPriceUpdates(ctx context.Context, updated func(context.Context)) {
	if b.path == "" {
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		info, err := os.Stat(b.priceCache())
		if err != nil || time.Since(info.ModTime()) >= 24*time.Hour {
			if err := b.refreshPrices(ctx, "https://models.dev/catalog.json?type=all"); err == nil {
				updated(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (b *Builder) refreshPrices(ctx context.Context, endpoint string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("catalog: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	table, err := parseCatalog(data)
	if err != nil {
		return err
	}
	data, err = json.Marshal(table)
	if err != nil {
		return err
	}
	path := b.priceCache()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	b.prices.Store(&table)
	return nil
}

func (p priceTable) lookup(agent, model string) (modelRates, bool) {
	id := strings.ToLower(strings.TrimSpace(model))
	if rate, ok := p[id]; ok {
		return rate, true
	}
	if _, short, ok := strings.Cut(id, "/"); ok {
		id = short
	}
	if rate, ok := p[id]; ok {
		return rate, true
	}
	if agent == "agy" {
		for _, suffix := range []string{"-minimal", "-low", "-medium", "-high", "-xhigh", "-max"} {
			if base, ok := strings.CutSuffix(id, suffix); ok {
				r, ok := p[base]
				return r, ok
			}
		}
	}
	return modelRates{}, false
}

// EstimateBriefingCost uses the current local catalog. Briefing providers
// already separate cached tokens from input, including for Codex.
func (b *Builder) EstimateBriefingCost(agent, model string, input, output, read, write int64) *float64 {
	rate, ok := b.prices.Load().lookup(agent, model)
	if !ok {
		return nil
	}
	return rate.estimate(input, output, read, write)
}

func (p priceTable) estimateRowCost(agent, model string, multiplier float64, recorded *float64, input, output, read, write int64) (*float64, *float64) {
	rate, ok := p.lookup(agent, model)
	var savings *float64
	if read > 0 && rate.Input != nil && rate.Read != nil && *rate.Read >= 0 && *rate.Input > *rate.Read {
		s := float64(read) * (*rate.Input - *rate.Read) * multiplier / 1e6
		savings = &s
	}
	if recorded != nil && *recorded >= 0 && !math.IsInf(*recorded, 0) {
		return recorded, savings
	}
	if agent == "codex" {
		input -= read + write
	}
	if !ok {
		return nil, nil
	}
	cost := rate.estimate(input, output, read, write)
	if cost == nil {
		return nil, nil
	}
	*cost *= multiplier
	return cost, savings
}

func (rate modelRates) estimate(input, output, read, write int64) *float64 {
	if input+output+read+write == 0 {
		return nil
	}
	total := 0.0
	for _, part := range []struct {
		n    int64
		rate *float64
	}{{input, rate.Input}, {output, rate.Output}, {read, rate.Read}, {write, rate.Write}} {
		if part.n == 0 {
			continue
		}
		if part.n < 0 || part.rate == nil || *part.rate < 0 {
			return nil
		}
		total += float64(part.n) * *part.rate / 1e6
	}
	return &total
}
