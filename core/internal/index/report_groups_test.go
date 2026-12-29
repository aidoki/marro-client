package index

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestReportGroupRuleFields(t *testing.T) {
	s := SessionListing{ID: "x", Host: "remote", Agent: "pi", Title: "巡检 Run 12", Cwd: "/home/me/work/tool", RepoRoot: "/home/me/work", Project: "/home/me/work/tool", Role: "primary", Trigger: "scheduled", OriginHints: []string{"orca"}, MatchedPrefixes: []string{"Check"}}
	for _, tc := range []struct{ field, yes, no string }{
		{"agent", "pi", "codex"}, {"host", "remote", "local"}, {"project", "/home/me/work/tool", "/home/me/work"},
		{"directory", "~/work/", "/home/me/wo"}, {"exactDirectory", "~/work", "/home/me"},
		{"title", "  RUN ", "run 13"}, {"titlePrefix", "巡检 r", "run"},
		{"role", "primary", "other-subagent"}, {"trigger", "scheduled", "delegated"},
		{"hint", "orca", "bot_profile"}, {"request", " Check ", "check"},
	} {
		if !(reportRule{Field: tc.field, Value: tc.yes}).matches(s) || (reportRule{Field: tc.field, Value: tc.no}).matches(s) {
			t.Fatalf("rule %s", tc.field)
		}
	}
	if (reportRule{Field: "orcaDirectory"}).matches(s) {
		t.Error("custom directory mistaken for default")
	}
	s.Cwd = "/Users/u/.orca/bots/demo"
	if !(reportRule{Field: "orcaDirectory"}).matches(s) || (reportRule{Field: "hint", Value: "bot_profile"}).matches(s) {
		t.Error("directory is not an identity")
	}
}

func TestReportMembership(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, id := range []string{"a", "b", "c", "d", "hidden", "other", "manual", "fork"} {
		ts := time.Date(2026, 12, 10+i, 9, i/3, 0, 0, time.Local).UnixMilli()
		dir := "/custom"
		if id == "hidden" || id == "other" {
			dir = "/" + id
		}
		if _, err := s.DB().Exec("INSERT INTO sessions(session_id,host_id,agent,native_id,title,cwd,started_at,updated_at) VALUES (?,'local','pi',?,'Morning headlines',?,?,?)", id, id, dir, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.DB().Exec(`
	UPDATE sessions SET parent_session_id='a' WHERE session_id='fork';
	INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,total_tokens) VALUES('event','a','local','pi',1,'2026-12-23',321);
	INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content) VALUES
	('r','a','local',1,'message','user','[Orca: history <<<quoted>>> Review SECRET'),
	('f','fork','local',1,'message','user','[Orca: chat]'||char(10)||'Review SECRET');
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"visibility":{"enabled":false,"minimum":10000,"paths":[{"host":"local","path":"/hidden"}]},"groups":[
	{"name":"Scheduled","rules":[{"field":"trigger","value":"scheduled"},{"field":"hint","value":"recurring"}]},
	{"name":"prefix","rules":[{"field":"hint","value":"orca"},{"field":"request","value":"review"}]},
	{"name":"prefix","rules":[{"field":"request","value":"review"}]},
	{"name":"overlap","any":true,"rules":[{"field":"agent","value":"claude"},{"field":"request","value":"Review"},{"field":"title","value":"blocked","exclude":true}]},
	{"name":"none","rules":[]},
	{"name":"not-only","rules":[{"field":"agent","value":"claude","exclude":true}]},
	{"name":"override","included":["manual","a","hidden","other"],"excluded":["a"],"rules":[{"field":"host","value":"local","exclude":true}]},
	{"name":"veto","rules":[{"field":"agent","value":"pi"},{"field":"host","value":"local","exclude":true}]},
	{"name":"paused","paused":true,"included":["a"]},
	{"name":"wrapper","rules":[{"field":"message","value":"[Orca:"},{"field":"message","value":"Rev*ew"}]},
    {"name":"quoted","rules":[{"field":"request","value":"quoted"}]}]}`)
	got, err := s.ReportMembership(t.Context(), raw, []SessionDirectory{{Path: "/other"}}, []string{"a", "a", "d", "manual", "fork", "hidden", "other", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]ReportClass{"a": {"/custom", []string{"Scheduled", "prefix", "overlap", "wrapper"}}, "d": {Project: "/custom"}, "manual": {"/custom", []string{"override"}}, "fork": {Project: "/custom"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	for _, tc := range []struct {
		enabled string
		count   int
	}{{"false", 1}, {"true", 0}} {
		config := []byte(`{"visibility":{"enabled":` + tc.enabled + `,"minimum":10000},"groups":[{"name":"Recurring","rules":[{"field":"hint","value":"recurring"}]}]}`)
		result, err := s.ReportMembership(t.Context(), config, nil, []string{"a"})
		if err != nil || result["a"].Project != "/custom" || len(result["a"].Groups) != tc.count {
			t.Errorf("usage threshold %s, got %v %v", tc.enabled, result, err)
		}
	}
	_, err = s.ReportMembership(t.Context(), []byte("{"), nil, []string{"a"})
	if err == nil {
		t.Error("malformed configuration accepted")
	}
	if none, err := s.ReportMembership(t.Context(), nil, nil, nil); err != nil || len(none) > 0 {
		t.Error("empty request should be a no-op")
	}
	plain, err := s.ReportMembership(t.Context(), nil, nil, []string{"a"})
	if err != nil || plain["a"].Project != "/custom" || len(plain["a"].Groups) > 0 {
		t.Errorf("unconfigured project %v %v", plain, err)
	}
}
