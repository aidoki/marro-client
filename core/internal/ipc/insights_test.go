package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestInsightsAndEventCounterSemantics(t *testing.T) {
	db, err := index.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.DB().Exec(`
 INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,source_path) VALUES
 ('a','ssh','codex','a','Example',1,4,NULL),('b','local','pi','b','Empty',1,3,NULL),
 ('x','local','codex','x','Hidden',1,5,'/tmp/archived_sessions/x.jsonl'),
 ('z','local','codex','z','Hidden',1,6,'/tmp/z.jsonl.zst');
 INSERT INTO records(record_id,session_id,host_id,seq,kind,role,tool_name,content,ts) VALUES
 ('r0','a','ssh',0,'system','system',NULL,'系统',1000),
 ('r1','a','ssh',1,'tool_definition','system',NULL,'schema',1000),
 ('r2','a','ssh',2,'message','user',NULL,'ask',1000),
 ('r3','a','ssh',3,'reasoning','assistant',NULL,'👋x',1000),
 ('r4','a','ssh',4,'tool_call','assistant','read','read',1000),
 ('r5','a','ssh',5,'tool_result','tool',NULL,'abcde',1000),
 ('r6','a','ssh',6,'context','user',NULL,'text',1000),
 ('r7','a','ssh',7,'message','assistant',NULL,'okay',1000),
 ('r8','a','ssh',8,'message','user',NULL,'abcde',1000),
 ('r9','a','ssh',9,'tool_call','assistant','bash','{"command":"git status -- private_arg"}',86400000),
 ('r10','a','ssh',10,'message','assistant',NULL,'not_in_prompt',NULL);
 INSERT INTO record_overview(record_id,command,skill,tool_tokens,schema_tokens,call_id) VALUES
 ('r4','','coding',5,2,'call'),('r5','','',0,0,'call');
 INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,input_includes_cache,output_includes_reasoning) VALUES
 ('bad','b','local','pi',0,'2026-01-01',3,6,1,0,2,0,1),
 ('bad2','b','local','pi',9223372036854775807,'2026-01-02',NULL,NULL,NULL,NULL,NULL,NULL,NULL),
 ('u1','a','ssh','codex',86399999,'1970-01-02',10,7,3,2,4,1,1),
 ('u2','a','ssh','codex',1000,'1970-01-01',8,4,1,0,1,0,0),
 ('u3','a','ssh','codex',172800001,'1970-01-03',NULL,NULL,NULL,NULL,NULL,NULL,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewServer(db, nil, nil, nil, nil).Handler()
	get := func(path string, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), "private_arg") || strings.Contains(w.Body.String(), "not_in_prompt") {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
	var got []index.SessionListing
	get("/v1/insights", &got)
	if len(got) != 2 || got[0].ID != "a" || got[0].Turns != 2 || len(got[0].Days) != 3 || len(got[1].Days) != 1 || got[1].Context == nil {
		t.Fatalf("sessions: %+v", got)
	}
	if unknown := got[1].Days[0]; unknown.Date != "" || unknown.Events != 2 || *unknown.Output != 4 || *unknown.Reasoning != 2 || *unknown.Tokens != 10 {
		t.Fatalf("undated bucket: %+v", unknown)
	}
	if !reflect.DeepEqual(got[0].Context, map[string]int64{"system": 2, "user": 3, "assistant": 4, "tool": 2, "inject": 1}) {
		t.Fatalf("prefix %+v", got[0].Context)
	}
	d := got[0].Days[0]
	if d.Date != "1970-01-01" || d.Events != 2 || *d.Input != 13 || *d.Output != 7 || *d.Cache != 4 || *d.CacheWrite != 2 || *d.Reasoning != 5 || *d.Tokens != 30 {
		t.Fatalf("usage day %+v", d)
	}
	if d.Skills["coding"] != 1 || d.Tools["read"] != 1 || !reflect.DeepEqual(d.Categories, map[string]int64{"system": 2, "tools": 4, "user": 3, "reasoning": 2, "tool": 5, "skill": 2, "inject": 1, "assistant": 1}) {
		t.Fatalf("overview %+v", d)
	}
	d = got[0].Days[1]
	if d.Commands["git"] != 1 || d.Tools["bash"] != 1 || d.Tokens != nil || d.Events != 0 {
		t.Fatalf("tool day %+v", d)
	}
	var events []index.SessionUsage
	get("/v1/sessions/a/analysis", &events)
	if len(events) != 3 || *events[1].UncachedInput != 5 || *events[1].PlainOutput != 3 || events[2].PlainOutput != nil || events[2].UncachedInput != nil {
		t.Fatalf("events %+v", events)
	}
	var warm []index.SessionListing
	get("/v1/insights", &warm)
	if !reflect.DeepEqual(warm, got) {
		t.Fatal("cache mismatch")
	}
}
