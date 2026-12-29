package ingest

import (
	"marro/core/internal/index"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryPullAppendAndDetails(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := index.OpenClient(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := filepath.Join(dir, "source")
	if err = os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "s.jsonl")
	mirror := filepath.Join(dir, "mirror")
	target := RemoteTarget{HostID: "dev", SSHAlias: "test", Agents: map[string]string{"claude": root}}
	p := NewSSHPuller(db, NewCollector(db, nil), mirror, shRunner{})
	row := `{"type":"user","uuid":"m1","timestamp":"2026-12-20T10:00:10Z","message":{"role":"user","content":"` + strings.Repeat("long", 200) + `"}}`
	write := func(data string, want int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		mt := time.Unix(1700000000+int64(len(data)), 0)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
		st, err := p.PullHost(ctx, target)
		if err != nil || st.RecordsAdded != want {
			t.Fatal(st, err)
		}
		if _, err := os.Stat(mirror); !os.IsNotExist(err) {
			t.Fatal("created mirror")
		}
	}
	raw := row + "\n" + strings.Replace(row, "m1", "m2", 1)
	write(raw, 1)
	write(raw+"\n", 1)
	write(raw+"\n", 0)
	id := "claude:host=dev:s"
	h, err := db.GetSession(ctx, id)
	if err != nil || h == nil {
		t.Fatal(err)
	}
	rows, err := db.ListSessionRecords(ctx, id)
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
	for _, r := range Trajectory(ctx, db, p, h, rows) {
		if r.Unavailable || len(r.Content) != 800 {
			t.Fatal("missing remote source")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, r := range Trajectory(ctx, db, p, h, rows) {
		if !r.Unavailable || r.Content != "" {
			t.Fatal("unverified detail")
		}
	}
}
