package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"marro/core/internal/index"
	"marro/core/internal/snapshot"
)

func TestCodexUsageAppendAndMirrorReplay(t *testing.T) {
	for _, host := range []string{"local", "remote", "compact"} {
		t.Run(host, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			root := filepath.Join(dir, "sessions")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "rollout-2026-12-21T10-39-00-abcdef.jsonl")
			log := `{"timestamp":"2026-12-21T10:39:00.097Z","type":"session_meta","payload":{"id":"abcdef","forked_from_id":"123456","timestamp":"2026-12-21T10:39:00.056Z"}}
{"timestamp":"2026-12-21T10:39:31.977Z","type":"token_usage_record","payload":{"thread_id":"abcdef","response_id":"r1","usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11},"thread_token_usage":{"input_tokens":110,"output_tokens":11,"total_tokens":121}}}
`
			write := func() {
				t.Helper()
				if err := os.WriteFile(path, []byte(log), 0600); err != nil {
					t.Fatal(err)
				}
				stamp := time.Unix(1780000000+int64(len(log)), 0)
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			open := func() *index.Store {
				openStore := index.Open
				if host == "compact" {
					openStore = index.OpenClient
				}
				store, err := openStore(filepath.Join(dir, "db"))
				if err != nil {
					t.Fatal(err)
				}
				return store
			}
			store := open()
			defer func() { store.Close() }()
			sync := func(want, updated int) IngestStats {
				t.Helper()
				c := NewCollector(store, []SourceRoot{{HostID: host, Agent: "codex", Root: root}})
				var stats IngestStats
				var err error
				if host == "local" {
					stats, err = c.SyncAll(ctx)
				} else {
					p := NewSSHPuller(store, c, filepath.Join(dir, "mirror"), shRunner{})
					stats, err = p.PullHost(ctx, RemoteTarget{HostID: host, SSHAlias: "test", Agents: map[string]string{"codex": root}})
				}
				if err != nil || stats.Errors != 0 || stats.FilesUpdated != updated {
					t.Fatalf("sync %+v %v", stats, err)
				}
				var usage, cached, daily int
				if err := store.DB().QueryRow("SELECT (SELECT sum(input_tokens+output_tokens) FROM usage_events),(SELECT sum(input_tokens+output_tokens) FROM sessions),(SELECT sum(total_tokens) FROM usage_daily)").Scan(&usage, &cached, &daily); err != nil || usage != want || cached != want || daily != want {
					t.Fatalf("want %d, usage=%d cached=%d daily=%d err=%v", want, usage, cached, daily, err)
				}
				return stats
			}
			write()
			sync(11, 1)
			log += `{"timestamp":"2026-12-21T10:39:38.990Z","type":"token_usage_record","payload":{"thread_id":"abcdef","response_id":"r2","usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22},"thread_token_usage":{"input_tokens":130,"output_tokens":13,"total_tokens":143}}}
`
			write()
			sync(33, 1)
			log += `{"timestamp":"2026-12-21T10:39:39.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":130,"output_tokens":13,"total_tokens":143},"last_token_usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22}}}}
`
			write()
			sync(33, 1)
			// Simulate an old cursor with an inherited checkpoint and an obsolete daily slice.
			seed := `INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,input_tokens,output_tokens)
 SELECT session_id||':id:ckpt:1',session_id,host_id,agent,1000,'1970-01-01',100,10 FROM sessions;`
			if host == "compact" {
				seed = `INSERT INTO usage_facts(suffix,sid,host_id,agent,ts,date_local,input_tokens,output_tokens)
 SELECT 'id:ckpt:1',id,host_id,'codex',1000,'1970-01-01',100,10 FROM record_sessions;`
			}
			if _, err := store.DB().Exec(seed + `DELETE FROM engine_state WHERE key='fork_usage_v1';
 INSERT INTO usage_daily(date,host_id,agent,model,total_tokens,session_count,updated_at)
 SELECT '1970-01-01',host_id,agent,'',110,1,1000 FROM sessions;`); err != nil {
				t.Fatal(err)
			}
			store.Close()
			store = open()
			if stats := sync(33, 1); stats.RecordsAdded != 0 {
				t.Fatalf("unexpected transcript replay %+v", stats)
			}
			sync(33, 0)
		})
	}
}

func TestCodexArchiveOnlyUsageAndActivePrecedence(t *testing.T) {
	root := t.TempDir()
	sessions := filepath.Join(root, "sessions")
	archive := filepath.Join(root, "archived_sessions")
	t.Setenv("MARRO_CODEX_HOME", sessions)
	for _, dir := range []string{sessions, archive} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := index.Open(filepath.Join(root, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var roots []SourceRoot
	for _, r := range DefaultLocalRoots() {
		if r.Agent == "codex" {
			roots = append(roots, r)
		}
	}
	c := NewCollector(store, roots)
	ctx := context.Background()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	now := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	name := "rollout-2026-12-21T10-39-00-abcdef.jsonl"
	write := func(dir string, zipped bool, total string) {
		t.Helper()
		data := []byte(`{"type":"session_meta","payload":{"id":"abcdef","cwd":"/tmp"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"archived prompt"}]}}
{"timestamp":"` + now + `","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":` + total + `}}}}
`)
		path := filepath.Join(dir, name)
		if zipped {
			path += ".zst"
			data = enc.EncodeAll(data, nil)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int64, visible int) {
		t.Helper()
		if s, err := c.SyncAll(ctx); err != nil || s.Errors != 0 {
			t.Fatalf("sync %+v %v", s, err)
		}
		snap, err := snapshot.NewBuilder(store, "").Build(ctx)
		if err != nil || snap.HourTokens == nil || *snap.HourTokens != want || snap.PeriodTokens == nil || *snap.PeriodTokens != want {
			t.Fatalf("want %d %+v %v", want, snap, err)
		}
		rows, err := store.SessionLibrary(ctx)
		if err != nil || len(rows) != visible {
			t.Fatalf("archive visibility %d %v", len(rows), err)
		}
		var n int
		if err := store.DB().QueryRow("SELECT count(*) FROM records").Scan(&n); err != nil || n != visible {
			t.Fatalf("records: %d %v", n, err)
		}
	}
	write(archive, true, "100")
	check(100, 0)
	write(sessions, true, "120")
	check(120, 0)
	write(sessions, false, "150")
	check(150, 1)
}
