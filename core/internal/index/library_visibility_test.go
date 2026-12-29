package index

import (
	"path/filepath"
	"testing"
)

func TestLibraryVisibilityAcrossDays(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"low", "equal", "unknown", "none", "directory"} {
		if _, err := s.DB().Exec(`INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,cwd)
 VALUES (?,'local','pi',?,'test',1,2,'/'||?)`, id, id, id); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.DB().Exec(`INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,total_tokens,input_tokens,cache_read_tokens,input_includes_cache) VALUES
 ('1','low','local','pi',1,'a',NULL,9,5,1),
 ('2','equal','local','pi',1,'a',4,99,NULL,0),
 ('3','equal','local','pi',2,'b',NULL,5,1,0),
 ('4','unknown','local','pi',1,'a',NULL,NULL,NULL,NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	f := SessionFilter{Minimum: 10, Paths: []SessionDirectory{{Host: "local", Path: "/directory"}}}
	rows, err := s.FilteredLibrary(t.Context(), f)
	if err != nil || len(rows) != 5 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	for _, r := range rows {
		if r.HiddenByUsage != (r.ID == "low") || r.HiddenByPath != (r.ID == "directory") || r.Hidden != (r.ID == "low" || r.ID == "directory") {
			t.Errorf("unexpected visibility: %s", r.ID)
		}
	}
	groups, err := s.GroupLibrary(t.Context(), f, nil, nil)
	if err != nil || len(groups) != 3 {
		t.Fatalf("groups=%d err=%v", len(groups), err)
	}
	for _, r := range groups {
		if r.ID == "low" || r.ID == "directory" {
			t.Errorf("hidden session %s", r.ID)
		}
	}
}
