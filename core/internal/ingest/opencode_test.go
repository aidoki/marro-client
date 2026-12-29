package ingest

import (
	"context"
	"database/sql"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"marro/core/internal/index"
)

func TestOpenCodeWAL(t *testing.T) {
	for _, mode := range []string{"local", "ssh"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := exec.LookPath("python3"); mode == "ssh" && err != nil {
				t.Skip("remote SQLite export needs python3")
			}
			root := t.TempDir()
			path := filepath.Join(root, "OpenCode's data.db")
			t.Setenv("MARRO_OPENCODE_DB", path)
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			run := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			run(`PRAGMA journal_mode=WAL;
 CREATE TABLE session_v2(id TEXT PRIMARY KEY,parent_id,fork_session_id,fork_boundary,directory,title,time_created,time_updated,time_archived,model);
 CREATE TABLE session_message(id TEXT PRIMARY KEY,session_id,type,seq,time_created,time_updated,data);
 CREATE TABLE session(id TEXT PRIMARY KEY,parent_id,directory,title,time_created,time_updated);
 CREATE TABLE message(id TEXT PRIMARY KEY,session_id,time_created,time_updated,data);
 CREATE TABLE part(id TEXT PRIMARY KEY,message_id,session_id,time_created,time_updated,data);
 INSERT INTO session VALUES('s1',NULL,'/test','old',1000,2000),('s2',NULL,'/test','duplicate',1000,3000);
 INSERT INTO message VALUES('a1','s1',1000,1000,'{"role":"assistant"}');
 INSERT INTO part VALUES('p1','a1','s1',1200,1200,'{"type":"step-finish","tokens":{"input":6}}');
 INSERT INTO session_v2 VALUES('s2',NULL,NULL,NULL,'/test','current',1000,2000,NULL,NULL);
 INSERT INTO session_message VALUES('a2','s2','assistant',1,1100,1100,'{"tokens":{"input":9,"output":3,"cache":{"read":4}},"model":{"id":"m","providerID":"p"},"cost":0.3,"content":[{"type":"text","text":"response"}]}');`)
			store, err := index.Open(filepath.Join(root, "index.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			c := NewCollector(store, []SourceRoot{{HostID: "local", Agent: "opencode", Root: root}})
			ctx := context.Background()
			p := NewSSHPuller(store, c, root, shRunner{})
			sync := func(first bool) IngestStats {
				t.Helper()
				var s IngestStats
				var err error
				if mode == "ssh" {
					s, err = p.PullHost(ctx, RemoteTarget{HostID: "remote", SSHAlias: "test", Agents: map[string]string{"opencode": path}})
				} else if first {
					s, err = c.SyncAll(ctx)
				} else {
					s, err = c.IngestPaths(ctx, []string{path + "-wal", path})
				}
				if err != nil || s.Errors != 0 {
					t.Fatalf("sync: %+v %v", s, err)
				}
				return s
			}
			if s := sync(true); s.FilesUpdated != 1 || s.UsageEvents != 2 || s.RecordsAdded == 0 {
				t.Fatalf("initial: %+v", s)
			}
			var matched int
			if err := store.DB().QueryRow("SELECT count(*) FROM usage_events WHERE model='m' AND provider='p'").Scan(&matched); err != nil || matched != 1 {
				t.Fatalf("nested model lost: %d, %v", matched, err)
			}
			// Simulate an existing cursor with unchanged v1 and v2 sessions.
			_, err = store.DB().Exec(`UPDATE sessions SET session_role='unknown';
                UPDATE source_cursors SET cursor_token=json_set(cursor_token,'$.Schema',1) WHERE agent='opencode'`)
			if err != nil {
				t.Fatal(err)
			}
			if s := sync(false); s.FilesUpdated != 0 || s.RecordsAdded != 0 || s.UsageEvents != 0 {
				t.Fatalf("unchanged: %+v", s)
			}
			var restored int
			if err := store.DB().QueryRow("SELECT count(*) FROM sessions WHERE (native_id='s1' AND session_role='unknown') OR (native_id='s2' AND session_role='primary')").Scan(&restored); err != nil || restored != 2 {
				t.Fatalf("roles %d %v", restored, err)
			}
			run(`UPDATE session_message SET time_updated=1400,data=replace(data,'"input":9','"input":8')`)
			c.SetAfterRecordsHook(func() error { return errors.New("interrupt") })
			if mode == "local" {
				if s, _ := c.IngestPaths(ctx, []string{path + "-wal"}); s.Errors != 1 {
					t.Fatalf("expected failed update: %+v", s)
				}
			}
			c.SetAfterRecordsHook(nil)
			if s := sync(false); s.UsageEvents != 1 {
				t.Fatalf("expected one changed session: %+v", s)
			}
			var n, total, cache int
			var cost float64
			if err := store.DB().QueryRow("SELECT count(*),sum(input_tokens),sum(cache_read_tokens),sum(recorded_cost) FROM usage_events").Scan(&n, &total, &cache, &cost); err != nil || n != 2 || total != 14 || cache != 4 || cost != 0.3 {
				t.Fatalf("usage %d %d %d %f %v", n, total, cache, cost, err)
			}
			run(`UPDATE message SET time_updated=1600,data='{"role":"assistant","tokens":{"input":7}}'`)
			if s := sync(false); s.UsageEvents != 1 {
				t.Fatalf("legacy message completion: %+v", s)
			}
			if err := store.DB().QueryRow("SELECT count(*),sum(input_tokens) FROM usage_events").Scan(&n, &total); err != nil || n != 2 || total != 15 {
				t.Fatalf("duplicate fallback events: %d %d %v", n, total, err)
			}
			id := "opencode:s2"
			if mode == "ssh" {
				id = "opencode:host=remote:s2"
				row, err := store.GetSession(ctx, id)
				if err != nil || row == nil {
					t.Fatal(err)
				}
				detail := p.readOpenCode(ctx, row)
				if detail == nil || len(detail.Records) == 0 {
					t.Fatal("missing SSH OpenCode detail")
				}
			}
			if row, err := store.GetSession(ctx, id); err != nil || row == nil || row.Title != "current" || row.SourcePath != path {
				t.Fatalf("session %+v %v", row, err)
			}
		})
	}
}
