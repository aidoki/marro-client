package snapshot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestOfflinePricingAndHistoricalAgent(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.DB().Exec(`INSERT INTO sessions(session_id, host_id, agent, native_id, title, started_at, updated_at) VALUES('opencode:a','local','opencode','a','old',1,1);
	INSERT INTO usage_daily(date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,updated_at)
	VALUES(?, 'local','codex','gpt-6.3-astra',1200000,100000,1000000,1)`, time.Now().Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	builder := NewBuilder(store, filepath.Join(dir, "menu.json"))
	snap, err := builder.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Agents) != 2 || snap.Agents[1].Agent != "opencode" || snap.Agents[1].PeriodSessions != 0 || snap.Agents[1].PeriodTokens != nil {
		t.Fatalf("historical agent not retained with empty period: %v", snap.Agents)
	}
	if snap.TodayCostUSD == nil || *snap.TodayCostUSD != 6 || snap.PeriodCostUSD == nil || *snap.PeriodCostUSD != 6 {
		t.Fatalf("wrong cache accounting: %v", snap.TodayCostUSD)
	}
	report, err := builder.BuildUsageReport(t.Context(), 30, "local", "codex")
	if err != nil || report.TotalCostUSD == nil || *report.TotalCostUSD != 6 {
		t.Fatalf("dashboard cost mismatch: %v, %v", report, err)
	}
}

func TestCatalogRefreshAndFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "menu.json")
	b := NewBuilder(nil, path)
	data := `{"models":{"vendor/test":{}},"providers":{
		"another":{"models":{"test":{"canonical_model_id":"vendor/test","cost":{"input":1,"output":2}}}},
		"vendor":{"models":{"test":{"cost":{"input":4,"output":0}}}}
	}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			fmt.Fprint(w, "{}")
			return
		}
		fmt.Fprint(w, data)
	}))
	defer server.Close()
	if err := b.refreshPrices(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshPrices(t.Context(), server.URL+"/broken"); err == nil {
		t.Fatal("empty catalog accepted")
	}
	for _, builder := range []*Builder{b, NewBuilder(nil, path)} {
		p := builder.prices.Load()
		for id, want := range map[string]float64{"test": 4, "vendor/test": 4, "private/test": 4, "another/test": 3} {
			got, _ := p.estimateRowCost("pi", id, 1, nil, 1000000, 1000000, 0, 0)
			if got == nil || *got != want {
				t.Errorf("model %s expected %v got %v", id, want, got)
			}
		}
		if got, _ := p.estimateRowCost("pi", "test", 1, nil, 1, 1, 1, 0); got != nil {
			t.Error("missing cache price counted as free")
		}
	}
}

func TestRecordedCostAndEffortSuffix(t *testing.T) {
	table := initialPrices("")
	zero := 0.0
	if got, _ := table.estimateRowCost("pi", "unknown", 1, &zero, 100, 0, 0, 0); got == nil || *got != 0 {
		t.Error("free recorded cost ignored")
	}
	for _, model := range []string{"gemini-4-neon-minimal", "gemini-4-neon-low", "gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-neon-max"} {
		if got, _ := table.estimateRowCost("agy", model, 1, nil, 1000000, 0, 1000000, 0); got == nil || *got != 3.15 {
			t.Errorf("effort suffix not resolved for %s: got %v", model, got)
		}
	}
	if got, _ := table.estimateRowCost("codex", "gpt-5-unlisted", 1, nil, 100, 0, 0, 0); got != nil {
		t.Error("unknown model was priced")
	}
}

func TestEstimateBriefingCost(t *testing.T) {
	b := NewBuilder(nil, filepath.Join(t.TempDir(), "menu.json"))
	// Same usage as the historical Codex row in TestOfflinePricingAndHistoricalAgent.
	if got := b.EstimateBriefingCost("codex", "gpt-6.3-astra", 200000, 100000, 1000000, 0); got == nil || *got != 6 {
		t.Fatalf("cached tokens double-counted: %v", got)
	}
	zero, input, output, read, write := 0., 1., 2., 3., 4.
	table := priceTable{
		"exact": {Input: &input, Output: &output, Read: &read, Write: &write},
		"free":  {Input: &zero},
	}
	b.prices.Store(&table)
	if got := b.EstimateBriefingCost("pi", "vendor/exact", 1000000, 1000000, 1000000, 1000000); got == nil || *got != 10 {
		t.Fatalf("unexpected estimated cost %v", got)
	}
	if got := b.EstimateBriefingCost("pi", "free", 1, 0, 0, 0); got == nil || *got != 0 {
		t.Fatalf("lost free input rate %v", got)
	}
	for _, id := range []string{"free", "unknown", "exact-preview", "vendor/exact-latest"} {
		if got := b.EstimateBriefingCost("pi", id, 1, 1, 0, 0); got != nil {
			t.Errorf("estimated missing rate for %q at %v", id, *got)
		}
	}
}
