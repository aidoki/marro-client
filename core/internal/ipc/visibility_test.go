package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

func TestSessionVisibility(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.DB().Exec(`
 INSERT INTO sessions(session_id,agent,host_id,native_id,title,cwd,repo_root,started_at,updated_at) VALUES
 ('small','codex','local','small','hello','/home/code','',1,10),
 ('big','pi','local','big','work','/home/code','',1,9),
 ('unknown','pi','ssh','unknown','no counters','/home/a%_b-old','',1,8),
 ('child','pi','ssh','child','hidden','/home/a%_b/nested','',1,7),
 ('root','pi','ssh','root','no cwd','','/home/a%_b',1,6),
 ('zero','pi','local','zero','ping','/other','',1,5),
 ('local','pi','local','local','visible','/home/a%_b','',1,4);
 INSERT INTO usage_events(usage_event_id,session_id,agent,host_id,ts,date_local,total_tokens,input_tokens,output_tokens,cache_read_tokens,input_includes_cache) VALUES
 ('e1','small','codex','local',1,'2026-01-01',NULL,90,9,80,1),
 ('e2','big','pi','local',1,'2026-01-01',40,NULL,NULL,NULL,NULL),
 ('e3','big','pi','local',86400001,'2026-01-02',60,NULL,NULL,NULL,NULL),
 ('e4','zero','pi','local',2,'2026-01-01',0,NULL,NULL,NULL,NULL),
 ('e5','unknown','pi','ssh',2,'2026-01-01',NULL,NULL,NULL,NULL,NULL);
 INSERT INTO activities(activity_id,session_id,host_id,started_at,updated_at,start_seq,end_seq,outcome) SELECT session_id||':act:1',session_id,host_id,1,updated_at,1,1,'done' FROM sessions;
 INSERT INTO tasks(task_id,title,host_id,status,started_at,updated_at,evidence_json) VALUES
 ('t1','noise','local','done',1,10,'{}'),('t2','work','local','done',1,9,'{}');
 INSERT INTO task_activities VALUES ('t1','small:act:1','auto',1),('t2','big:act:1','auto',1),('t2','zero:act:1','auto',1);`)
	if err != nil {
		t.Fatal(err)
	}
	later, earlier := int64(2), int64(1)
	err = s.IngestBatch(t.Context(), index.IngestBatch{Records: []index.RecordRow{
		{RecordID: "z", SessionID: "small", HostID: "local", Content: "needle", TS: &later},
		{RecordID: "a", SessionID: "big", HostID: "local", Content: "needle", TS: &earlier}}})
	if err != nil {
		t.Fatal(err)
	}
	// Ingestion invalidates cached activities. Restore the two and mark the fixture graph current.
	_, err = s.DB().Exec(`INSERT OR IGNORE INTO activities(activity_id,session_id,host_id,started_at,updated_at,start_seq,end_seq,outcome) SELECT session_id||':act:1',session_id,host_id,1,updated_at,1,1,'done' FROM sessions;
 INSERT OR IGNORE INTO task_activities VALUES ('t1','small:act:1','auto',1),('t2','big:act:1','auto',1);
 INSERT INTO engine_state(key,value) SELECT 'tasks_built_gen',value FROM engine_state WHERE key='tasks_dirty_gen';`)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewServer(s, timeline.NewEngine(s), nil, nil, nil).Handler()
	query := url.QueryEscape(`{"minimum":100,"paths":[{"host":"ssh","path":"/home/a%_b/"}]}`)
	get := func(path string, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/"+path, nil))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatalf("response %d %s", w.Code, w.Body)
		}
	}
	for _, page := range []string{"sessions", "insights"} {
		var rows []index.SessionListing
		get(page+"?visibility="+query, &rows)
		hidden := map[string]bool{}
		for _, row := range rows {
			if row.Hidden {
				hidden[row.ID] = true
			}
		}
		if len(rows) != 7 || !reflect.DeepEqual(hidden, map[string]bool{"small": true, "child": true, "zero": true, "root": true}) {
			t.Fatalf("%s hidden %v", page, hidden)
		}
		get(page, &rows)
		for _, r := range rows {
			if r.Hidden {
				t.Fatal("unfiltered listing changed")
			}
		}
	}
	var res struct{ Hits []index.SearchHit }
	get("search?group=session&q=needle&limit=1&visibility="+query, &res)
	if len(res.Hits) != 1 || res.Hits[0].SessionID != "big" {
		t.Fatalf("unexpected search hits %+v", res)
	}
	var tasks struct{ Tasks []index.TaskRow }
	get("timeline?limit=1&visibility="+query, &tasks)
	if len(tasks.Tasks) != 1 || tasks.Tasks[0].TaskID != "t2" || !reflect.DeepEqual(tasks.Tasks[0].ActivityIDs, []string{"big:act:1"}) {
		t.Fatalf("unexpected timeline %+v", tasks)
	}
	get("timeline?limit=1", &tasks)
	if len(tasks.Tasks) != 1 || tasks.Tasks[0].TaskID != "t1" {
		t.Fatal("filter persisted on server")
	}
}
