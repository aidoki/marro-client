package index

import (
	"path/filepath"
	"testing"
)

func TestSessionUsageKeepsRecordLink(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.db.Exec(`
 INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at)
 VALUES ('s','local','codex','s','test',1,100);
 INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content,ts)
 VALUES ('r','s','local',1,'message','assistant','x',10);
 INSERT INTO usage_events(usage_event_id,record_id,session_id,host_id,agent,ts,date_local,total_tokens)
 VALUES ('a','r','s','local','codex',10,'1970-01-01',13), ('b',NULL,'s','local','codex',10,'1970-01-01',7)`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionUsage(t.Context(), "s")
	if err != nil || len(got) != 2 || got[0].RecordID != "r" || got[1].RecordID != "" || got[0].Total == nil || *got[0].Total != 13 {
		t.Fatalf("%+v, %v", got, err)
	}
}
