package ipc

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/snapshot"
)

func TestUsageAllModelsOptIn(t *testing.T) {
	db, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	for i := 1; i <= 15; i++ {
		day := now
		if i == 15 {
			day = now.AddDate(0, 0, -10)
		}
		_, err := db.DB().Exec(`INSERT INTO usage_daily
			(date, host_id, agent, model, input_tokens, output_tokens, total_tokens, session_count, updated_at)
			VALUES (?, 'local', 'codex', ?, ?, 0, ?, 1, 1)`, day.Format(time.DateOnly), fmt.Sprintf("model-%d", i), i, i)
		if err != nil {
			t.Fatal(err)
		}
	}
	h := NewServer(db, nil, nil, snapshot.NewBuilder(db, ""), nil).Handler()
	for _, tc := range []struct {
		query string
		count int
		last  string
	}{
		{"days=7", 12, "model-3"},
		{"days=7&models=all", 14, "model-1"},
		{"days=30&models=all", 15, "model-1"},
		{"days=30&models=all&agent=pi", 0, ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/usage?"+tc.query, nil))
		var got snapshot.UsageReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Models) != tc.count ||
			(tc.count > 0 && got.Models[tc.count-1].Model != tc.last) {
			t.Errorf("%s: got %d models, expected %d ending in %q", tc.query, len(got.Models), tc.count, tc.last)
		}
	}
}

func TestUsageHourlyOnlyForTodayDashboard(t *testing.T) {
	db, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	at := time.Date(now.Year(), now.Month(), now.Day(), 9, 30, 0, 0, time.Local)
	tokens, cost := int64(120), 0.75
	err = db.IngestBatch(t.Context(), index.IngestBatch{
		Sessions: []index.SessionRow{{SessionID: "s", HostID: "local", Agent: "codex", NativeID: "s"}},
		UsageEvents: []index.UsageEventRow{{
			UsageEventID: "a", SessionID: "s", HostID: "local", Agent: "codex",
			TS: at.UnixMilli(), DateLocal: at.Format(time.DateOnly), TotalTokens: &tokens, RecordedCost: &cost,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewServer(db, nil, nil, snapshot.NewBuilder(db, ""), nil).Handler()
	get := func(query string) snapshot.UsageReport {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/usage?"+query, nil))
		var got snapshot.UsageReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: status %d, %s", query, w.Code, w.Body.String())
		}
		return got
	}
	today := get("days=1&host=local&agent=codex")
	if len(today.TodayHourly) != 24 || today.Hourly != nil {
		t.Fatalf("unexpected hourly dashboard data: %+v", today)
	}
	if today.TotalTokens == nil || *today.TotalTokens != tokens || today.TotalCostUSD == nil || *today.TotalCostUSD != cost {
		t.Fatalf("unexpected dashboard totals: %+v", today)
	}
	hour := today.TodayHourly[9]
	if hour.Hour != 9 || hour.Tokens == nil || *hour.Tokens != tokens || hour.CostUSD == nil || *hour.CostUSD != cost || hour.Events != 1 {
		t.Fatalf("unexpected 09:00 reading: %+v", hour)
	}
	for _, query := range []string{"days=7", "days=30", "days=0"} {
		if got := get(query); got.TodayHourly != nil || got.Hourly != nil {
			t.Errorf("%s: unexpected hourly data", query)
		}
	}
	shared := get("days=1&share=1")
	if shared.TodayHourly != nil || shared.Hourly[shared.EndDate][9] != tokens {
		t.Errorf("share should still return its comparison window: %+v", shared)
	}
}
