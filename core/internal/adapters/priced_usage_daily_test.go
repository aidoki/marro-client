package adapters

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestArchivedCodexPricingUsesDatedDeltasAndOriginalResponseCosts(t *testing.T) {
	records := `{"type":"session_meta","payload":{"model_provider":"openai"}}
{"type":"turn_context","payload":{"model":"a"}}
{"timestamp":"2026-10-01T23:59:50Z","type":"token_usage_record","payload":{"response_id":"a","usage":{"input_tokens":30,"total_tokens":30,"cost_usd":0.125},"thread_token_usage":{"input_tokens":30,"total_tokens":30,"cost_usd":0.125}}}
{"type":"turn_context","payload":{"model":"b"}}
{"timestamp":"2026-10-02T00:00:00Z","type":"token_usage_record","payload":{"response_id":"b","usage":{"input_tokens":40,"total_tokens":40},"thread_token_usage":{"input_tokens":100,"total_tokens":100,"cost_usd":0.625}}}
{"timestamp":"2026-10-03T00:00:00Z","type":"token_usage_record","payload":{"response_id":"b","usage":{"input_tokens":40,"total_tokens":40},"thread_token_usage":{"input_tokens":100,"total_tokens":100,"cost_usd":0.625}}}
{"type":"token_usage_record","payload":{"response_id":"new","usage":{"input_tokens":10,"total_tokens":10,"cost_usd":0.25}}}`
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	path := filepath.Join(t.TempDir(), "rollout.jsonl.zst")
	if err := os.WriteFile(path, encoder.EncodeAll([]byte(records), nil), 0600); err != nil {
		t.Fatal(err)
	}
	rows := ReadPricedUsage("codex", path, "session")
	if len(rows) != 3 {
		t.Fatalf("unexpected groups: %+v", rows)
	}
	wantDates := []string{"2026-10-01", "2026-10-02", ""}
	wantModels := []string{"a", "b", "b"}
	wantTokens := []int64{30, 70, 10}
	wantCosts := []float64{0.125, 0.5, 0.25}
	for i, row := range rows {
		if row.Date != wantDates[i] || row.Model == nil || *row.Model != wantModels[i] ||
			row.TotalTokens == nil || *row.TotalTokens != wantTokens[i] || row.Estimate["total"] != wantCosts[i] {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
}

func TestFinalCostAllocatedAcrossDatesPreservesKnownAmounts(t *testing.T) {
	rows := []usageSample{
		{total: ptr(int64(20)), estimate: map[string]float64{"total": 0.25}},
		{total: ptr(int64(10)), estimate: map[string]float64{"input": 0.125}},
		{total: ptr(int64(20))},
	}
	applyClaudeResultCosts(rows, map[string]any{"total_cost_usd": 1.25})
	if rows[0].estimate["total"] != 0.25 || rows[1].estimate["input"] != 0.125 ||
		math.Abs(rows[1].estimate["total"]-1.0/3) > 1e-12 ||
		rows[2].estimate["total"] != 1-rows[1].estimate["total"] {
		t.Fatalf("incorrect allocation: %+v", rows)
	}
}

func TestHourlyTokensWithinDailyPricingGroup(t *testing.T) {
	rows := groupPricedUsage("codex", []usageSample{
		{at: ParseTime("2026-10-01T00:00:01+08:00"), in: ptr(int64(6)), out: ptr(int64(4)), cacheRead: ptr(int64(0)), total: ptr(int64(10))},
		{at: ParseTime("2026-10-01T00:59:59+08:00"), in: ptr(int64(20)), out: ptr(int64(5)), total: ptr(int64(25))},
		{at: ParseTime("2026-10-01T00:59:30+08:00"), total: ptr(int64(2))},
		{at: ParseTime("2026-10-01T01:00:00+08:00"), total: ptr(int64(0))},
		{at: ParseTime("2026-10-01T02:00:00+08:00"), in: ptr(int64(3))},
		{total: ptr(int64(5))},
	})
	if len(rows) != 2 || rows[0].Date != "2026-10-01" ||
		!maps.Equal(rows[0].HourlyTokens, map[int]int64{0: 37, 1: 0}) || len(rows[1].HourlyTokens) != 0 {
		t.Fatalf("unexpected hourly groups: %+v", rows)
	}
	minutes := rows[0].MinuteBreakdown
	if len(minutes) != 4 || len(rows[1].MinuteBreakdown) != 0 ||
		minutes[59].Total == nil || *minutes[59].Total != 27 || minutes[59].Input == nil || *minutes[59].Input != 20 ||
		minutes[60].Total == nil || *minutes[60].Total != 0 || minutes[120].Total != nil ||
		minutes[120].Input == nil || *minutes[120].Input != 3 {
		t.Fatalf("incorrect source-calendar minute counters: %+v", minutes)
	}
	first := rows[0].HourlyBreakdown[0]
	if first.Input == nil || *first.Input != 26 || first.Output == nil || *first.Output != 9 ||
		first.CacheRead == nil || *first.CacheRead != 0 {
		t.Fatalf("incorrect counters for midnight: %+v", first)
	}
	second := rows[0].HourlyBreakdown[2]
	if second.Input == nil || *second.Input != 3 || second.Output != nil || second.CacheRead != nil {
		t.Fatalf("incorrect partial counters: %+v", second)
	}
}
