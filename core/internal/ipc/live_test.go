package ipc

import (
	"net/http/httptest"
	"testing"

	"marro/core/internal/index"
)

func TestActiveFilesOnlyWatchLocalSources(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.DB().Exec(`INSERT INTO source_cursors(host_id,agent,source_path,source_kind,mtime_ns,status,updated_at) VALUES
	('ssh','codex','remote.jsonl','jsonl',9,'active',0),
	('local','codex','archive.gz','archive',8,'active',0),
	('local','claude','missing.jsonl','jsonl',7,'missing',0),
	('local','pi','test.jsonl','jsonl',6,'active',0),
	('local','opencode','opencode.db','sqlite',5,'active',0)`)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(s, nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/roots/active", nil))
	if rec.Code != 200 || rec.Body.String() != "[\"test.jsonl\",\"opencode.db\",\"opencode.db-wal\"]\n" {
		t.Fatalf("active files %s", rec.Body.String())
	}
}
