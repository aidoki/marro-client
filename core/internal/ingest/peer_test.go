package ingest_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/ipc"
)

type peerShell struct {
	home                    string
	calls, failAt, failures int
}

func (r *peerShell) Run(ctx context.Context, _ string, cmd string) ([]byte, error) {
	r.calls++
	if r.calls >= r.failAt && r.failures > 0 {
		r.failures--
		return []byte("partial"), errors.New("ssh test: exit status 255")
	}
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Env = append(os.Environ(), "HOME="+r.home)
	return c.Output()
}

func TestPeerPull(t *testing.T) {
	for _, layout := range []string{"records", "record_facts", "retained"} {
		t.Run(layout, func(t *testing.T) { testPeerPull(t, layout) })
	}
}
func testPeerPull(t *testing.T, layout string) {
	ctx := t.Context()
	usageTable := "usage_events"
	open := openTestEnv
	if layout != "records" {
		usageTable = "usage_facts"
		open = func(t *testing.T) (*index.Store, string) {
			dir := t.TempDir()
			db, err := index.OpenClient(filepath.Join(dir, "db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			return db, dir
		}
	}
	remote, dir := open(t)
	local, cache := open(t)
	home, err := os.MkdirTemp("/tmp", "marro-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	socket := filepath.Join(home, ".marro/run/core.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	root := filepath.Join(dir, "claude")
	path := filepath.Join(root, "sample.jsonl")
	data := `{"type":"assistant","uuid":"m1","timestamp":"2026-12-20T10:00:00Z","message":{"role":"assistant","id":"msg1","model":"claude-sonnet-4","content":[{"type":"tool_use","name":"Bash","id":"first","input":{"command":"git diff -- example"}}],"usage":{"input_tokens":90,"output_tokens":15}}}
`
	mustWriteFile(t, path, data)
	c := ingest.NewCollector(remote, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	if _, err = c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	if layout == "retained" {
		if err = remote.Maintain(ctx, time.Now().AddDate(1, 0, 0), nil); err != nil {
			t.Fatal(err)
		}
	}
	srv := ipc.NewServer(remote, nil, nil, nil, nil)
	srv.TrajectorySources = ingest.NewSSHPuller(remote, c, "", nil)
	server := &http.Server{Handler: srv.Handler()}
	defer server.Close()
	go server.Serve(ln)
	shell := &peerShell{home: home}
	mirror := filepath.Join(cache, "mirror")
	p := ingest.NewSSHPuller(local, ingest.NewCollector(local, nil), mirror, shell)
	target := ingest.RemoteTarget{HostID: "box", SSHAlias: "box", Agents: map[string]string{"claude": root}}
	pull := func(n int) {
		t.Helper()
		stats, err := p.PullHost(ctx, target)
		if err != nil || stats.FilesUpdated != n {
			t.Fatalf("expected %d, got %+v err %v", n, stats, err)
		}
	}
	pull(1)
	pull(0)
	if shell.calls != 2 || countTable(t, local, "usage_events") != 1 {
		t.Fatalf("calls %d usage %d remote %d", shell.calls, countTable(t, local, "usage_events"), countTable(t, remote, "usage_events"))
	}
	if _, err = os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatal("unexpected file mirror")
	}
	id := "claude:host=box:sample"
	s, err := local.GetSession(ctx, id)
	if err != nil || s == nil {
		t.Fatal(err)
	}
	if layout == "retained" {
		checks, e := local.Checks(ctx, id)
		if e != nil || len(checks) != 17 {
			t.Fatal("missing peer summary", e)
		}
		records, missing := ingest.RetainedTrajectory(ctx, p, s, checks)
		if missing || len(records) != 1 || records[0].ToolInput == nil {
			t.Fatal("peer read failed", missing, len(records))
		}
		if countTable(t, local, "records") != 0 {
			t.Fatal("detail persisted")
		}
		mustWriteFile(t, path, data+`{"type":"user","uuid":"m2","timestamp":"2026-12-20T10:00:10Z","message":{"role":"user","content":"new message"}}
`)
		if _, err = c.SyncAll(ctx); err != nil {
			t.Fatal(err)
		}
		pull(1)
		if countTable(t, local, "records") != 2 || countTable(t, local, "usage_events") != 1 || countTable(t, local, "retained_sessions") != 0 {
			t.Fatal("peer reactivation")
		}
		return
	}
	records, err := local.ListSessionRecords(ctx, id)
	if err != nil || len(records) != 1 {
		t.Fatalf("%+v %v", records, err)
	}
	detail := ingest.Trajectory(ctx, local, p, s, records)
	if detail[0].ToolInput == nil || !strings.Contains(*detail[0].ToolInput, "git diff") {
		t.Fatalf("missing live details %+v", detail)
	}
	mustWriteFile(t, path, data+`{"type":"user","uuid":"m2","timestamp":"2026-12-20T10:00:10Z","message":{"role":"user","content":"new message"}}
`)
	if _, err = c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate a local write failure after the page checkpoint was staged.
	if _, err = local.DB().Exec("CREATE TRIGGER fail_import BEFORE INSERT ON " + layout + " BEGIN SELECT RAISE(ABORT,'test rollback'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.PullHost(ctx, target); err == nil || countTable(t, local, "records") != 1 {
		t.Fatal("failed import was not atomic")
	}
	if _, err = local.DB().Exec("DROP TRIGGER fail_import"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{layout, usageTable} {
		for _, op := range []string{"UPDATE", "DELETE"} {
			name := "guard_" + table + op
			if _, err = local.DB().Exec("CREATE TRIGGER " + name + " BEFORE " + op + " ON " + table + " BEGIN SELECT RAISE(ABORT,'unchanged peer fact rewritten'); END"); err != nil {
				t.Fatal(err)
			}
		}
	}
	pull(1)
	for _, table := range []string{layout, usageTable} {
		for _, op := range []string{"UPDATE", "DELETE"} {
			if _, err = local.DB().Exec("DROP TRIGGER guard_" + table + op); err != nil {
				t.Fatal(err)
			}
		}
	}
	if countTable(t, local, "records") != 2 || countTable(t, local, "usage_events") != 1 {
		t.Fatal("incorrect replacement")
	}
	// A revised overview alone invalidates the prefix. A shorter snapshot
	// must also remove stale search entries and usage totals.
	revise := func(sql string) {
		t.Helper()
		if _, err := remote.DB().Exec(sql + "; UPDATE sessions SET updated_at=updated_at+1 WHERE session_id='claude:sample'"); err != nil {
			t.Fatal(err)
		}
		pull(1)
	}
	revise("UPDATE record_overview SET command='revised'")
	var command string
	if err := local.DB().QueryRow("SELECT command FROM record_overview").Scan(&command); err != nil || command != "revised" {
		t.Fatalf("overview %q: %v", command, err)
	}
	revise("DELETE FROM " + layout + " WHERE role='user'; DELETE FROM " + usageTable)
	if countTable(t, local, "records") != 1 || (layout == "records" && countTable(t, local, "records_fts") != 1) || countTable(t, local, "usage_events") != 0 {
		t.Fatal("stale facts after truncation")
	}
	back, err := local.ExportPeer(ctx, target.Agents, "", 0)
	if err != nil || len(back.Items) != 0 {
		t.Fatal("remote facts re-exported")
	}
	if _, err = remote.DB().Exec("DELETE FROM sessions WHERE session_id='claude:sample'"); err != nil {
		t.Fatal(err)
	}
	pull(1)
	if countTable(t, local, "records")+countTable(t, local, "sessions")+countTable(t, local, "usage_events") != 0 {
		t.Fatal("tombstone not applied")
	}
	var batch index.IngestBatch
	for i := range 65 {
		native := fmt.Sprint(i)
		batch.Sessions = append(batch.Sessions, index.SessionRow{SessionID: "claude:" + native, HostID: "local", NativeID: native, Agent: "claude", SourcePath: filepath.Join(root, native+".jsonl")})
	}
	if err = remote.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	shell.failAt = shell.calls + 2
	shell.failures = 3
	if _, err = p.PullHost(ctx, target); err == nil || countTable(t, local, "sessions") != 32 {
		t.Fatalf("interruption %v", err)
	}
	shell.failAt = shell.calls + 1
	shell.failures = 1
	pull(33)
	var attempts string
	if err = local.DB().QueryRow("SELECT group_concat(page_limit||':'||result,',') FROM (SELECT * FROM peer_transfers ORDER BY id DESC LIMIT 6)").Scan(&attempts); err != nil || attempts != "32:ok,4:ok,32:ssh_255,1:ssh_255,4:ssh_255,32:ssh_255" {
		t.Fatalf("retry sequence %s err=%v", attempts, err)
	}
	// A custom root outside Core's configured sources must still use raw SSH.
	custom := filepath.Join(dir, "custom")
	mustWriteFile(t, filepath.Join(custom, "other.jsonl"), data)
	customTarget := ingest.RemoteTarget{HostID: "custom", SSHAlias: "custom", Agents: map[string]string{"claude": custom}}
	if _, err = p.PullHost(ctx, customTarget); err != nil {
		t.Fatal(err)
	}
	if h, err := local.GetSession(ctx, "claude:host=custom:other"); err != nil || h == nil {
		t.Fatal("missing custom source", err)
	}
	alt := filepath.Join(dir, "alternate")
	srv.TrajectorySources = ingest.NewSSHPuller(remote, ingest.NewCollector(remote, []ingest.SourceRoot{
		{HostID: "local", Agent: "claude", Root: root},
		{HostID: "local", Agent: "agy", Root: alt},
		{HostID: "local", Agent: "agy", Root: alt + "-cli"},
	}), "", nil)
	extra := index.IngestBatch{}
	for _, dir := range []string{alt, alt + "-cli"} {
		native := filepath.Base(dir)
		extra.Sessions = append(extra.Sessions, index.SessionRow{HostID: "local", Agent: "agy", NativeID: native, SessionID: "agy:" + native, SourcePath: filepath.Join(dir, "brain", "transcript.jsonl")})
	}
	if err = remote.IngestBatch(ctx, extra); err != nil {
		t.Fatal(err)
	}
	pull(0)
	target.DiscoverSources = true
	if _, err = p.PullHost(ctx, target); err != nil || countTable(t, local, "sessions") != 68 {
		t.Fatalf("discovery %v", err)
	}
	pull(0)
	if err = server.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = p.PullHost(ctx, target); err == nil || countTable(t, local, "sessions") != 68 {
		t.Fatal("offline cache lost or unexpected fallback")
	}
}
