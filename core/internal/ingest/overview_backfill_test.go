package ingest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/index"
	"marro/core/internal/ingest"
)

func TestOverviewBackfillUsesOnlyLocalAndMirror(t *testing.T) {
	ctx := t.Context()
	store, dir := openTestEnv(t)
	local, remote := filepath.Join(dir, "local"), filepath.Join(dir, "remote")
	const source = `{"type":"assistant","uuid":"m1","timestamp":"2026-12-20T10:00:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"call","input":{"command":"git status -- private"}}]}}
`
	for _, root := range []string{local, remote} {
		mustWriteFile(t, filepath.Join(root, "s.jsonl"), source)
	}
	changed := filepath.Join(local, "changed.jsonl")
	mustWriteFile(t, changed, source)
	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: local}})
	if _, err := col.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	runner := &fakeSSHRunner{rootDir: remote}
	p := ingest.NewSSHPuller(store, col, filepath.Join(dir, "mirrors"), runner)
	if _, err := p.PullHost(ctx, ingest.RemoteTarget{HostID: "remote", SSHAlias: "test", Agents: map[string]string{"claude": remote}}); err != nil {
		t.Fatal(err)
	}
	runner.offline = true
	if err := os.Remove(filepath.Join(remote, "s.jsonl")); err != nil {
		t.Fatal(err)
	}
	if n := countTable(t, store, "record_overview"); n != 3 {
		t.Fatalf("initial facts=%d", n)
	}
	if hits, err := store.Search(ctx, index.SearchQuery{Query: "private"}); err != nil || len(hits) != 0 {
		t.Fatalf("raw arguments in FTS: %d %v", len(hits), err)
	}
	if _, err := store.DB().Exec("DELETE FROM record_overview; INSERT INTO session_insights SELECT session_id, X'01' FROM sessions"); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, changed, strings.Replace(source, "Bash", "Read", 1))
	if err := p.BackfillOverview(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.DB().QueryRow("SELECT COUNT(*) FROM record_overview WHERE command='git'").Scan(&n); err != nil || n != 2 {
		t.Fatalf("backfill facts=%d err=%v", n, err)
	}
	if n := countTable(t, store, "session_insights"); n != 1 {
		t.Fatalf("cached sessions=%d", n)
	}
	if _, err := store.DB().Exec("DELETE FROM record_overview"); err != nil {
		t.Fatal(err)
	}
	if err := p.BackfillOverview(ctx); err != nil {
		t.Fatal(err)
	}
	if countTable(t, store, "record_overview") != 0 {
		t.Fatal("backfill repeated after completion")
	}
}
