package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestReadStatusOnlyReportWithoutRegeneration(t *testing.T) {
	store, err := index.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	evidence, _ := json.Marshal([]index.TaskRow{{Title: "构建安装包", Status: "blocked", EvidenceJSON: `[{"status":"blocked","session_id":"build"}]`}})
	row := index.BriefingRow{ID: "daily", Kind: "daily", GenerationStatus: "summarized", Markdown: "- 执行异常 [1]", EvidenceJSON: string(evidence)}
	if err = store.UpsertBriefing(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	h := NewServer(store, nil, nil, nil, nil).Handler()
	for _, path := range []string{"/v1/briefings?reports=1", "/v1/briefings/daily"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if !strings.Contains(w.Body.String(), `"markdown":"- 构建安装包 · 执行异常 [1]"`) {
			t.Error(path, w.Body.String())
		}
	}
	stored, err := store.GetBriefing(t.Context(), row.ID)
	if err != nil || stored.Markdown != row.Markdown {
		t.Fatal("read modified original report")
	}
}
