package snapshot

import (
	"path/filepath"
	"testing"

	"marro/core/internal/index"
)

func TestQuotaTracksLatestLocalSession(t *testing.T) {
	store, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	builder := NewBuilder(store, "")
	check := func(want string) {
		t.Helper()
		snap, err := builder.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if snap.LocalQuotaProvider != want {
			t.Fatalf("local provider = %q, want %q", snap.LocalQuotaProvider, want)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := store.DB().Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	check("")
	exec(`INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,provider,source_path) VALUES
	('one','local','codex','1','test',1,10,'openai','a.jsonl'),
	('two','local','opencode','2','test',2,8,'opencode-go','b.db'),
	('three','remote','opencode','3','test',3,20,'deepseek','c.db'),
	('four','local','codex','4','test',4,21,'custom','/archived_sessions/4.jsonl')`)
	check("codex")
	exec("UPDATE sessions SET updated_at=11 WHERE session_id='two'")
	check("go")
	exec("UPDATE sessions SET provider='proxy',model='deepseek-chat' WHERE session_id='two'")
	check("")
	exec("UPDATE sessions SET provider=NULL WHERE session_id='two'")
	check("")
	exec(`INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,provider) VALUES
	('a','two','local','opencode',9,'2026-01-01','deepseek'),
	('b','two','local','opencode',10,'2026-01-01','opencode')`)
	check("zen")
}
