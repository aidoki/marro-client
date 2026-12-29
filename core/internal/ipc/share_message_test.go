package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/briefing"
	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

func TestShareSummaryOnlyMarksUserFacingErrorsForDisplay(t *testing.T) {
	db, err := index.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	engine := timeline.NewEngine(db)
	h := NewServer(db, engine, briefing.NewGenerator(db, engine), nil, nil).Handler()
	for _, tc := range []struct {
		end     string
		display bool
	}{
		{"2026-12-25", true}, // No briefing tool configured.
		{"invalid-date", false},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/usage/summary", strings.NewReader(`{"days":1,"end":"`+tc.end+`"}`)))
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["error"] == "" || (body["user_message"] != "") != tc.display {
			t.Fatalf("%s: %s", tc.end, w.Body)
		}
	}
}
