package index

import (
	"path/filepath"
	"testing"
)

func TestSessionLibraryByUsageDayAndHost(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.DB().Exec(`
 INSERT INTO sessions(session_id, host_id,agent,native_id,title,cwd,started_at,updated_at) VALUES
 ('a','local','codex','a','test','/repo',0,1),('b','ssh','pi','b','test2','/repo',0,2);
 INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,input_tokens,output_tokens,cache_read_tokens,input_includes_cache) VALUES
 ('m','a','local','codex',3,'2026-05-01',10,5,8,1),
 ('n','a','local','codex',4,'2026-05-01',15,3,2,1),
 ('o','a','local','codex',5,'2026-05-02',NULL,NULL,NULL,NULL);
 `)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.SessionLibrary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Host != "ssh" || rows[1].Host != "local" || len(rows[0].Days) != 0 || len(rows[1].Days) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	days := rows[1].Days
	if days[0].Events != 2 || days[0].Tokens == nil || *days[0].Tokens != 33 || days[1].Tokens != nil {
		t.Fatalf("daily: %+v", days)
	}
	events, err := s.SessionUsage(t.Context(), "a")
	if err != nil || len(events) != 3 || events[0].Total == nil || *events[0].Total != 15 || events[2].Total != nil {
		t.Fatalf("events: %+v, %v", events, err)
	}
}
