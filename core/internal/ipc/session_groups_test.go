package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestGroupLibraryOnlyReturnsRequestedMatches(t *testing.T) {
	store, err := index.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.DB().Exec(`
 INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,cwd,repo_root,parent_session_id,trigger_source) VALUES
 ('a','local','pi','a','plain',1,1,'/custom','/root',NULL,'scheduled'),
 ('b','local','pi','b','plain',1,1,'/Users/example/.orca/bots/foo',NULL,NULL,'user'),
 ('c','local','pi','c','hidden',1,1,'/hidden/project',NULL,NULL,'user'),
 ('d','local','pi','d','fork',1,1,'/custom',NULL,'a','unknown');
 INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content) VALUES
 ('1','a','local',1,'message','user','# AGENTS.md instructions'),
 ('2','a','local',2,'message','user','[Orca: history <<<old private>>> Check deployment SECRET'),
 ('3','b','local',1,'message','user','see <bot_profile>'),
 ('4','c','local',1,'message','user','Check deployment SECRET'),
 ('5','d','local',1,'message','user','<bot_profile> private >>> Check deployment SECRET')`)
	if err != nil {
		t.Fatal(err)
	}
	h := NewServer(store, nil, nil, nil, nil).Handler()
	call := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code || strings.Contains(w.Body.String(), "SECRET") || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("status %d or unexpected message content", w.Code)
		}
		return w.Body.String()
	}
	api := "/v1/sessions?groups=1"
	regular := call("GET", api, "", 200)
	if strings.Contains(regular, "OriginHints") || strings.Contains(regular, "RepoRoot") {
		t.Fatal("group fields on GET")
	}
	call("POST", api, "{", 400)
	call("POST", api+"&visibility=bad", "{}", 400)
	call("POST", api, `{"prefixes":[""]}`, 400)
	call("POST", "/v1/sessions", "{}", 400)
	out := call("POST", api+"&visibility="+url.QueryEscape(`{"paths":[{"host":"local","path":"/hidden"}]}`), `{"prefixes":["check","old","Check Depl","<bot_profile>"],"messages":["[Orca:","[Orca:*old","Check*ment","old"]}`, 200)
	var rows []index.SessionListing
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 3 {
		t.Fatal(err, out)
	}
	a := rows[0]
	if !slices.Equal(a.MatchedMessages, []string{"[Orca:", "Check*ment"}) || a.Cwd != "/custom" || a.RepoRoot != "/root" || !slices.Equal(a.MatchedPrefixes, []string{"check", "Check Depl"}) || !slices.Contains(a.OriginHints, "orca") || !slices.Contains(a.OriginHints, "schedule_template") {
		t.Fatal(a)
	}
	for _, row := range rows[1:] {
		if len(row.MatchedMessages) != 0 || len(row.MatchedPrefixes) != 0 || len(row.OriginHints) != 0 {
			t.Fatal(row)
		}
	}
}
