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
