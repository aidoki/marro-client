package ingest_test

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/ingest"
	"marro/core/internal/ipc"
)

func TestTrajectoryDetailLocalMirrorAndFallback(t *testing.T) {
	store, dir := openTestEnv(t)
	root := filepath.Join(dir, "source")
	path := filepath.Join(root, "s.jsonl")
	const data = `{"type":"assistant","uuid":"m1","timestamp":"2026-12-20T10:00:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Task","id":"first","input":{"description":"review"}},{"type":"tool_use","name":"Bash","id":"second","parent_tool_use_id":"first","input":{"command":"git diff -- example"},"stepId":"st","turnId":"t1"}]}}
{"type":"user","uuid":"m2","timestamp":"2026-12-20T10:00:10Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"second","content":"done"}]}}
`
	mustWriteFile(t, path, data)
	ctx := t.Context()
	c := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	runner := &fakeSSHRunner{rootDir: root}
	p := ingest.NewSSHPuller(store, c, filepath.Join(dir, "mirror"), runner)
	if _, err := p.PullHost(ctx, ingest.RemoteTarget{HostID: "dev", SSHAlias: "dev", Agents: map[string]string{"claude": root}}); err != nil {
		t.Fatal(err)
	}
	runner.offline = true
	srv := ipc.NewServer(store, nil, nil, nil, nil)
	srv.TrajectorySources = p
	load := func(id string) []ingest.TrajectoryRecord {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/sessions/"+id, nil))
		var res struct{ Records []ingest.TrajectoryRecord }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || len(res.Records) != 3 {
			t.Fatalf("bad details %s", rec.Body)
		}
		return res.Records
	}
	check := func(id string) {
		t.Helper()
		r := load(id)
		if r[1].ToolInput == nil || !strings.Contains(*r[1].ToolInput, "git diff") || r[1].ActivityID == nil || r[1].TurnID == nil || *r[1].TurnID != "t1" || r[1].StepID == nil || *r[1].StepID != "st" || r[1].StartMS != nil || r[1].EndMS != nil || r[0].CallID == "" || r[1].ParentCallID != r[0].CallID || r[1].CallID == "" || r[1].CallID == "second" || r[1].CallID != r[2].CallID {
			t.Fatalf("details %s %+v", id, r)
		}
	}
	check("claude:s")
	mustWriteFile(t, path, strings.Replace(data, "git diff", "git show", 1))
	r := load("claude:s")
	if r[1].ToolInput != nil || r[1].CallID == "" || r[1].CallID != r[2].CallID {
		t.Fatal("did not fall back to hash-only index after rewrite")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("claude:host=dev:s")
	var leaked int
	if err := store.DB().QueryRow("SELECT count(*) FROM records WHERE content LIKE '%git diff%'").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal("tool arguments persisted")
	}
}

func TestTrajectoryProviderTiming(t *testing.T) {
	store, dir := openTestEnv(t)
	t.Setenv("MARRO_CODEX_HOME", filepath.Join(dir, "codex"))
	path := filepath.Join(dir, "codex", "rollout-2026-12-20T00-00-00-abcdef.jsonl")
	mustWriteFile(t, path, `{"type":"event_msg","timestamp":"2026-12-20T10:00:03Z","payload":{"type":"item_completed","turn_id":"t","item":{"id":"tool1","type":"CommandExecution"},"started_at_ms":1000,"completed_at_ms":1500}}
`)
	ctx := t.Context()
	c := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "codex", Root: filepath.Dir(path)}})
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	p := ingest.NewSSHPuller(store, c, dir, nil)
	s, err := store.GetSession(ctx, "codex:abcdef")
	if err != nil || s == nil {
		t.Fatalf("session %v %v", s, err)
	}
	records, err := store.ListSessionRecords(ctx, s.SessionID)
	if err != nil || len(records) != 1 {
		t.Fatalf("records %v %v", records, err)
	}
	r := ingest.Trajectory(ctx, store, p, s, records)[0]
	if r.TimingScope != "tool" || r.StartMS == nil || *r.StartMS != 1000 || r.EndMS == nil || *r.EndMS != 1500 {
		t.Fatalf("timing %+v", r)
	}
}

func TestTrajectoryOpenCodeLocal(t *testing.T) {
	store, dir := openTestEnv(t)
	path := filepath.Join(dir, "opencode.db")
	t.Setenv("MARRO_OPENCODE_DB", path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE session(id TEXT PRIMARY KEY,parent_id,directory,title,time_created,time_updated);
CREATE TABLE message(id TEXT PRIMARY KEY,session_id,time_created,time_updated,data);
CREATE TABLE part(id TEXT PRIMARY KEY,message_id,session_id,time_created,time_updated,data);
INSERT INTO session VALUES('s1',NULL,'/test','old',1000,2000);
INSERT INTO message VALUES('a1','s1',1000,1000,'{"role":"assistant"}');
INSERT INTO part VALUES('p1','a1','s1',1200,1200,'{"type":"tool","tool":"bash","callID":"oc1","state":{"input":{"command":"git status"},"output":"done"}}');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	c := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "opencode", Root: dir}})
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := store.GetSession(ctx, "opencode:s1")
	if err != nil || s == nil {
		t.Fatalf("session %v %v", s, err)
	}
	rows, err := store.ListSessionRecords(ctx, s.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	r := ingest.Trajectory(ctx, store, ingest.NewSSHPuller(store, c, dir, nil), s, rows)
	if len(r) != 2 || r[0].ToolInput == nil || !strings.Contains(*r[0].ToolInput, "git status") || r[0].CallID == "" || r[0].CallID != r[1].CallID || r[1].ToolInput != nil {
		t.Fatalf("records %+v", r)
	}
}

func TestCompactSourceVerification(t *testing.T) {
	store, dir := openTestEnv(t)
	ctx := t.Context()
	if err := store.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "source")
	path := filepath.Join(root, "sample.jsonl")
	body := strings.Repeat("example ", 64) + "private tail"
	data := `{"type":"user","uuid":"u1","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"` + body + `"}}` + "\n"
	mustWriteFile(t, path, data)
	c := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	p := ingest.NewSSHPuller(store, c, dir, nil)
	h, err := store.GetSession(ctx, "claude:sample")
	if err != nil || h == nil {
		t.Fatal(err)
	}
	rows, err := store.ListSessionRecords(ctx, h.SessionID)
	if err != nil || len(rows) != 1 || strings.Contains(rows[0].Content, "private tail") {
		t.Fatal("stored original", err)
	}
	check := func(missing bool) {
		t.Helper()
		r := ingest.Trajectory(ctx, store, p, h, rows)[0]
		if r.Unavailable != missing || missing && r.Content != "" || !missing && r.Content != body {
			t.Fatal("source verification failed")
		}
	}
	check(false)
	mustWriteFile(t, path, strings.Replace(data, "private tail", "changed tail", 1))
	check(true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(true)
	mustWriteFile(t, path, data)
	check(false)
}
