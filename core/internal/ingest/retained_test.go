package ingest_test

import (
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetainedSource(t *testing.T) {
	dir := t.TempDir()
	store, err := index.OpenClient(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := filepath.Join(dir, "source")
	path := filepath.Join(root, "s.jsonl")
	const data = `{"type":"user","uuid":"m1","timestamp":"2026-01-01T10:00:00Z","message":{"role":"user","content":"original"}}
`
	mustWriteFile(t, path, data)
	ctx := t.Context()
	c := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	if _, err = c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	p := ingest.NewSSHPuller(store, c, filepath.Join(dir, "mirror"), nil)
	if err = store.Maintain(ctx, time.Now().AddDate(1, 0, 0), nil); err != nil {
		t.Fatal(err)
	}
	s, err := store.GetSession(ctx, "claude:s")
	if err != nil || s == nil {
		t.Fatal(err)
	}
	checks, err := store.Checks(ctx, s.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	r, missing := ingest.RetainedTrajectory(ctx, p, s, checks)
	if len(r) != 1 || missing || r[0].Content != "original" {
		t.Fatalf("record count %d missing %v checks %d", len(r), missing, len(checks))
	}
	mustWriteFile(t, path, strings.Replace(data, "original", "modified", 1))
	if r, missing = ingest.RetainedTrajectory(ctx, p, s, checks); len(r) != 0 || !missing {
		t.Fatal("accepted modified content")
	}
	mustWriteFile(t, path, data+strings.NewReplacer("m1", "m2", "original", "another").Replace(data))
	if _, err = c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	if r, err := store.ListSessionRecords(ctx, s.SessionID); err != nil || len(r) != 2 {
		t.Fatal(len(r), err)
	}
}
