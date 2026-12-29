package adapters

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenCodeSQLiteSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
PRAGMA journal_mode=wal;
CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, fork_session_id TEXT,
  fork_boundary TEXT, directory TEXT, title TEXT, time_created INTEGER,
  time_updated INTEGER, time_archived INTEGER, model TEXT);
CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT,
  type TEXT, seq INTEGER, time_created INTEGER, data TEXT);
CREATE TABLE session (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT,
  time_created INTEGER, time_updated INTEGER);
CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);
CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, time_created INTEGER, data TEXT);
INSERT INTO session_v2 VALUES ('s2',NULL,'fork-source','{"type":"through","messageID":"fork-message"}',
  '/fixture/project','Current history',1000,9000,8000,'{"id":"fixture-model","providerID":"fixture-provider"}');
INSERT INTO session VALUES ('s2',NULL,'/fixture/project','Old duplicate',1000,90000);
INSERT INTO session VALUES ('s1',NULL,'/fixture/legacy','Legacy history',1000,8000);
INSERT INTO message VALUES ('old-message','s1',1000,'{"role":"user"}');
INSERT INTO part VALUES ('old-part','old-message','s1',1000,'{"type":"text","text":"Legacy prompt"}');
INSERT INTO message VALUES ('legacy-assistant','s1',3000,'{"role":"assistant","providerID":"legacy-provider","modelID":"legacy-model","tokens":{"input":7,"output":4,"total":11}}');
INSERT INTO part VALUES ('legacy-redundant','legacy-assistant','s1',3000,'{"type":"step-finish","tokens":{"input":700,"total":700}}');
INSERT INTO message VALUES ('legacy-fallback','s1',4000,'{"role":"assistant"}');
INSERT INTO part VALUES ('legacy-step','legacy-fallback','s1',86400000,'{"type":"step-finish","tokens":{"input":3,"output":2,"total":5}}');
INSERT INTO session_message VALUES ('user-message','s2','user',1,5000,'{"text":"First prompt"}');
INSERT INTO session_message VALUES ('idle','s2','idle',3,6000,'{}');
`)
	exec("INSERT INTO session_message VALUES ('assistant-message','s2','assistant',2,2000,?)", `{
  "cost":0.375,"tokens":{"input":11,"output":7,"reasoning":3,"total":24,"cache":{"read":2,"write":1}},
  "content":[
    {"type":"reasoning","text":"Reasoning excerpt","native":{"opaque":"DO NOT EXPOSE"}},
    {"type":"tool","id":"call-2","name":"read","time":{"created":2100,"ran":2200,"completed":2300},
     "state":{"status":"completed","input":{"file":"example.txt"},"content":[{"type":"text","text":"Tool excerpt"}]}},
    {"type":"text","text":"Final response"},
    {"type":"future-event","native":{"opaque":"DO NOT EXPOSE"}}
  ]
}`)

	// Keep an uncommitted writer active while the adapter opens a read-only WAL
	// snapshot. Native sequence and the latest committed index remain visible.
	writer, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.Exec("UPDATE session_v2 SET title='Uncommitted title' WHERE id='s2'"); err != nil {
		t.Fatal(err)
	}
	adapter := OpenCode{Path: path}
	rows, err := adapter.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != "opencode:s2" || rows[0].Title != "Current history" || *rows[0].MessageCount != 2 ||
		*rows[0].Provider != "fixture-provider" || rows[0].Model == nil || *rows[0].Model != "fixture-model" || rows[0].ProviderArchived == nil || !*rows[0].ProviderArchived || rows[1].ID != "opencode:s1" ||
		rows[1].Model == nil || *rows[1].Model != "legacy-model" || rows[1].Provider == nil || *rows[1].Provider != "legacy-provider" {
		t.Fatalf("unexpected merged summary: %+v", rows)
	}
	if len(adapter.SourceFiles("s2")) != 0 {
		t.Fatal("shared SQLite index exposed as a file that can be mutated")
	}
	s, err := adapter.Get("s2")
	if err != nil {
		t.Fatal(err)
	}
	if s.Malformed != 0 || len(s.Messages) != 2 || s.Messages[0].Role != "user" ||
		s.Messages[1].Content != "[reasoning]\nReasoning excerpt\n[tool: read]\nFinal response" {
		t.Fatalf("unexpected transcript: %+v", s.Messages)
	}
	kinds := []string{}
	for _, record := range s.Records {
		kinds = append(kinds, record.Kind)
	}
	if !slices.Equal(kinds, []string{"message", "reasoning", "tool_call", "tool_result", "message"}) {
		t.Fatalf("unexpected trajectory: %v", kinds)
	}
	if call, result := s.Records[2], s.Records[3]; call.CallID == nil || result.CallID == nil ||
		*call.CallID != "call-2" || *result.CallID != *call.CallID || result.Content != "Tool excerpt" ||
		call.Timing == nil || call.Timing.CompletedAt.Sub(call.Timing.StartedAt) != 100*time.Millisecond {
		t.Fatalf("tool call pairing or timing was lost: %+v, %+v", call, result)
	}
	usage := ReadTokenUsage("opencode", path, "s2")
	if usage.Status != "recorded" || usage.RecordCount != 1 || usage.InputTokens == nil || *usage.InputTokens != 11 ||
		usage.TotalTokens == nil || *usage.TotalTokens != 24 {
		t.Fatalf("aggregate did not preserve explicit native counters: %+v", usage)
	}
	priced := ReadPricedUsage("opencode", path, "s2")
	if len(priced) != 1 || priced[0].Estimate["total"] != 0.375 {
		t.Fatalf("OpenCode recorded cost: %+v", priced)
	}
	if u := s.Records[1].Usage; u == nil || u.InputTokens == nil || *u.InputTokens != 11 {
		t.Fatal("recorded model usage was lost")
	}
	if s.Structure.ParentSessionID == nil || *s.Structure.ParentSessionID != "opencode:fork-source" ||
		s.Metadata["fork_point_message_id"] != "fork-message" || s.Metadata["provider_archived"] != true {
		t.Fatalf("unexpected lineage and native archive metadata: %+v", s.Metadata)
	}
	wire, err := json.Marshal(s)
	if err != nil || strings.Contains(string(wire), "DO NOT EXPOSE") {
		t.Fatal("opaque provider content escaped the native adapter")
	}
	old, err := adapter.Get("s1")
	if err != nil || len(old.Messages) != 3 || old.Messages[0].Content != "Legacy prompt" {
		t.Fatalf("legacy fallback: %v", err)
	}
	legacyUsage := ReadTokenUsage("opencode", path, "s1")
	if legacyUsage.RecordCount != 2 || legacyUsage.TotalTokens == nil || *legacyUsage.TotalTokens != 16 {
		t.Fatalf("legacy counters double counted a step or lost its fallback: %+v", legacyUsage)
	}
	for date, want := range map[string]int64{"1970-01-01": 11, "1970-01-02": 5} {
		day := legacyUsage.Daily[date]
		if day.TotalTokens == nil || *day.TotalTokens != want {
			t.Fatalf("OpenCode usage on %s = %+v, want %d", date, day, want)
		}
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}

	before := adapter.SourceFingerprint()
	exec("UPDATE session_message SET data=? WHERE id='assistant-message'", strings.Repeat("x", openCodeDataLimit+1))
	if after := adapter.SourceFingerprint(); before == "" || after == "" || before == after {
		t.Fatal("SQLite source fingerprint did not observe a committed WAL change")
	}
	limited, err := adapter.Get("s2")
	if err != nil || limited.Metadata["source_limited"] != true || len(limited.Records) != 0 {
		t.Fatalf("oversized transcript was not bounded: %v", err)
	}
}
