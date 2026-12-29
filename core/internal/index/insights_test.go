package index

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestInsightsCacheInvalidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	exec := func(q string) {
		t.Helper()
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<70)
 INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at)
 SELECT 's'||i,'local','codex','s'||i,'session',1,100-i FROM n;
 INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content,ts)
 VALUES ('m','s1','local',1,'message','user','hello',1234);`)
	checkCount := func(want int) {
		t.Helper()
		var got int
		if err := s.db.QueryRow("SELECT count(*) FROM session_insights").Scan(&got); err != nil || got != want {
			t.Fatalf("cached %d sessions want %d: %v", got, want, err)
		}
	}
	read := func() SessionListing {
		t.Helper()
		rows, err := s.Insights(t.Context())
		if err != nil || len(rows) != 70 {
			t.Fatalf("insights len=%d %v", len(rows), err)
		}
		checkCount(70)
		return rows[0]
	}
	if first := read(); first.Context["user"] != 2 {
		t.Fatal(first)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	checkCount(70)
	exec("BEGIN; UPDATE records SET content='x' WHERE record_id='m';ROLLBACK;")
	checkCount(70)
	exec("UPDATE records SET content='hi' WHERE record_id='m'")
	checkCount(69)
	if first := read(); first.Context["user"] != 1 {
		t.Fatal(first)
	}
	exec(`INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,input_tokens,output_tokens,cache_read_tokens,reasoning_tokens,input_includes_cache,output_includes_reasoning)
 VALUES('evt','s1','local','codex',1000,'1970-01-01',2,4,9,8,1,1)`)
	checkCount(69)
	if d := read().Days[0]; *d.Input != 0 || *d.Output != 0 || d.Events != 1 {
		t.Fatal(d)
	}
	exec("UPDATE usage_events SET input_tokens=20 WHERE usage_event_id='evt'")
	if d := read().Days[0]; *d.Input != 11 {
		t.Fatal(d)
	}
	exec("DELETE FROM records; DELETE FROM usage_events")
	checkCount(69)
	if first := read(); first.Turns != 0 || len(first.Context) != 0 || len(first.Days) != 0 {
		t.Fatal(first)
	}
	exec("UPDATE sessions SET title='new title' WHERE session_id='s1'")
	if first := read(); first.Title != "new title" {
		t.Fatal(first)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Insights(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
