package ingest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

func TestCodexMirrorAndNewSessionRoles(t *testing.T) {
	root := t.TempDir()
	store, err := index.Open(filepath.Join(root, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := NewSSHPuller(store, nil, root, nil)
	// Identical paths on two hosts must read different headers.
	local := filepath.Join(root, "rollout.jsonl")
	remote := p.mirrorFilePath("remote", "codex", local, "123")
	if err := os.MkdirAll(filepath.Dir(remote), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(`{"type":"session_meta","payload":{"thread_source":"user"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(remote, []byte(`{"type":"session_meta","payload":{"source":{"subagent":{"thread_spawn":{}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = store.DB().Exec(`INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,session_role,source_path) VALUES
       ('a','local','codex','a','local',1,2,'',?), ('b','remote','codex','b','remote',1,2,'',?);
       INSERT INTO source_cursors(host_id,agent,source_path,inode,updated_at) VALUES('remote','codex',?,'123',1)`, local, local, local)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.BackfillCodexRoles(); err != nil {
		t.Fatal(err)
	}
	rows, err := store.SessionLibrary(t.Context())
	if err != nil || len(rows) != 2 || rows[0].Role != "primary" || rows[1].Role != "spawned-subagent" || rows[1].Trigger != "delegated" {
		t.Fatalf("mirror roles: %+v %v", rows, err)
	}
	for _, structure := range []adapters.Structure{{SpawnMechanism: "other"}, {SpawnMechanism: "thread_spawn"}, {}} {
		session := &adapters.Session{Summary: adapters.Summary{Structure: structure}}
		batch := buildIngestBatch("remote", "codex", "x", "codex:host=remote:x", local, "123", "jsonl", 0, 0, 0, 0, "", 0, session, time.Now())
		if batch.Sessions[0].Role != structure.Role() {
			t.Fatalf("lost structure %+v", structure)
		}
	}
}
