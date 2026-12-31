package ingest

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

func orcaTestJournal(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY, adopted_native_id TEXT, record_json TEXT);
CREATE TABLE journal_chat_state(session_id TEXT PRIMARY KEY, epoch INTEGER, last_sequence INTEGER);
CREATE TABLE journal_items(session_id TEXT, epoch INTEGER, ordinal INTEGER, item_id TEXT, codex_thread_id TEXT,
 kind TEXT, message_role TEXT, hidden INTEGER, root INTEGER, payload_json TEXT);
INSERT INTO agent_session_records VALUES('chat','` + launcherID + `',
 '{"provider":"codex","lastRunPlacement":{"kind":"direct"},"conversationName":"Report","launchDirectory":"/repo","options":{"model":"gpt-5"},"createdAt":1798628300000,"updatedAt":1798628303000}');
INSERT INTO journal_chat_state VALUES('chat',2,7);
INSERT INTO journal_items VALUES
 ('chat',1,1,'old',NULL,'message','user',0,1,'{"body":{"blocks":[{"type":"text","text":"prior epoch"}]}}'),
 ('chat',2,1,'first',NULL,'message','user',0,1,'{"observedAt":1798628300000,"body":{"blocks":[{"type":"text","text":"question"},{"type":"image","text":"unused"}]}}'),
 ('chat',2,2,'answer','` + launcherID + `','message','assistant',0,1,'{"observedAt":1798628301000,"body":{"blocks":[{"type":"text","text":"answer"}]}}'),
 ('chat',2,3,'turn',NULL,'turn',NULL,0,1,'{"body":{"contextUsage":{"used":{"usedTokens":88888}}}}'),
 ('chat',2,4,'hidden',NULL,'message','user',1,1,'{"body":{"blocks":[{"type":"text","text":"hidden"}]}}'),
 ('chat',2,5,'other','another','message','assistant',0,1,'{"body":{"blocks":[{"type":"text","text":"wrong thread"}]}}'),
 ('chat',2,6,'worker',NULL,'message','assistant',0,0,'{"body":{"blocks":[{"type":"text","text":"worker"}]}}');
INSERT INTO agent_session_records SELECT 'desktop','12345678-1234-7123-8123-123456789abc',
 json_set(record_json,'$.lastRunPlacement.kind','desktop') FROM agent_session_records WHERE session_id='chat';
INSERT INTO journal_chat_state VALUES('desktop',2,1);
INSERT INTO journal_items SELECT 'desktop',epoch,ordinal,item_id,codex_thread_id,kind,message_role,hidden,root,payload_json
 FROM journal_items WHERE item_id='first';`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOrcaJournalAndCounters(t *testing.T) {
	for _, host := range []string{"local", "ssh"} {
		t.Run(host, func(t *testing.T) {
			ctx := t.Context()
			home := launcherHome(t)
			orca := filepath.Join(home, "Library/Application Support/orca")
			path := filepath.Join(orca, adapters.OrcaJournalName)
			counts := filepath.Join(orca, "background-run-usage/codex", launcherID+".jsonl")
			store, err := index.OpenClient(filepath.Join(t.TempDir(), "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			c := NewCollector(store, DefaultLocalRoots())
			p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
			sync := func(paths ...string) IngestStats {
				t.Helper()
				var stats IngestStats
				var e error
				if host != "local" {
					stats, e = p.PullHost(ctx, RemoteTarget{HostID: host, SSHAlias: "test", Agents: map[string]string{"codex": "~/.codex/sessions"}})
				} else if len(paths) != 0 {
					stats, e = c.IngestPaths(ctx, paths)
				} else {
					stats, e = c.SyncAll(ctx)
				}
				if e != nil || stats.Errors != 0 {
					t.Fatalf("journal sync %+v %v", stats, e)
				}
				return stats
			}
			id := adapters.MakeHostID("codex", host, launcherID)
			check := func(source string, want int, text ...string) {
				t.Helper()
				list, err := store.SessionLibrary(ctx)
				if err != nil || len(list) != 1 || list[0].ID != id {
					t.Fatalf("journal visibility %+v %v", list, err)
				}
				s, err := store.GetSession(ctx, id)
				if err != nil || s == nil || s.SourcePath != source {
					t.Fatalf("source %+v %v", s, err)
				}
				rows, err := store.ListSessionRecords(ctx, id)
				if err != nil || len(rows) != len(text) {
					t.Fatalf("records %d, want %d: %v", len(rows), len(text), err)
				}
				for i, record := range Trajectory(ctx, store, p, s, rows) {
					if record.Unavailable || record.Content != text[i] {
						t.Fatalf("record %d mismatch: %+v", i, record)
					}
				}
				var total, daily, sessions int
				err = store.DB().QueryRow(`SELECT COALESCE(sum(total_tokens),0),
 (SELECT COALESCE(sum(total_tokens),0) FROM usage_daily),(SELECT count(*) FROM sessions) FROM usage_events`).Scan(&total, &daily, &sessions)
				if err != nil || total != want || daily != want || sessions != 1 {
					t.Fatalf("total=%d daily=%d sessions=%d want=%d err=%v", total, daily, sessions, want, err)
				}
			}
			db := orcaTestJournal(t, path)
			if host == "ssh" {
				writeLauncherFile(t, counts, orcaCounters(5))
				sync()
				check(path, 5, "question", "answer")
			} else {
				sync(path+"-wal", path)
				check(path, 0, "question", "answer")
			}
			writeLauncherFile(t, counts, orcaCounters(5)+orcaCounters(13))
			sync(counts, counts)
			check(path, 13, "question", "answer")
			if _, err := db.Exec(`UPDATE journal_items SET payload_json=json_set(payload_json,'$.body.blocks[0].text','revised') WHERE item_id='answer';
UPDATE journal_chat_state SET last_sequence=last_sequence+1;`); err != nil {
				t.Fatal(err)
			}
			sync(path + "-wal")
			check(path, 13, "question", "revised")
			if s := sync(); s.FilesUpdated != 0 {
				t.Fatalf("unchanged: %+v", s)
			}
			if host == "local" {
				roots, ok := p.PeerRoots(nil, true)
				page, err := store.ExportPeerPage(ctx, roots, "", 0, 64)
				if !ok || err != nil || len(page.Items) != 1 || len(page.Items[0].Usage) != 2 || len(page.Items[0].Records) != 2 {
					t.Fatalf("peer direct export: items=%d err=%v", len(page.Items), err)
				}
				// The session points at the journal. A late notification for
				// the other counter copy must still obey inventory precedence.
				primary := filepath.Join(home, ".orca/background-run-usage/codex", launcherID+".jsonl")
				writeLauncherFile(t, primary, orcaCounters(16))
				sync(primary)
				writeLauncherFile(t, counts, orcaCounters(7))
				sync(counts)
				check(path, 16, "question", "revised")
				if err := os.Remove(primary); err != nil {
					t.Fatal(err)
				}
				sync()
				check(path, 7, "question", "revised")
			}
			rollout := filepath.Join(home, ".codex/sessions", "rollout-2026-12-30T11-00-00-"+launcherID+".jsonl")
			writeLauncherFile(t, rollout, orcaCounters(17)+`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"native"}]}}
`)
			sync()
			check(rollout, 17, "native")
			if _, err := db.Exec("UPDATE journal_chat_state SET last_sequence=last_sequence+1"); err != nil {
				t.Fatal(err)
			}
			writeLauncherFile(t, counts, orcaCounters(999))
			sync(counts, path+"-wal")
			check(rollout, 17, "native")
		})
	}
}

func TestOrcaRetainedSession(t *testing.T) {
	ctx := t.Context()
	home := launcherHome(t)
	dir := filepath.Join(home, ".orca")
	path := filepath.Join(dir, adapters.OrcaJournalName)
	counts := filepath.Join(dir, "background-run-usage/codex", launcherID+".jsonl")
	db := orcaTestJournal(t, path)
	writeLauncherFile(t, counts, orcaCounters(5)+orcaCounters(13))
	store, err := index.OpenClient(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := NewCollector(store, DefaultLocalRoots())
	p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
	id := adapters.MakeID("codex", launcherID)
	replica, err := index.OpenClient(filepath.Join(t.TempDir(), "replica"))
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	receiver := NewSSHPuller(replica, NewCollector(replica, nil), t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote", DiscoverSources: true}
	roots, _ := p.PeerRoots(nil, true)
	if err := store.SetRetention(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	check := func(day, want int) {
		t.Helper()
		if stats, err := c.SyncAll(ctx); err != nil || stats.Errors != 0 {
			t.Fatalf("sync %+v %v", stats, err)
		}
		if err := store.Maintain(ctx, time.Now().AddDate(0, 6, day), nil); err != nil {
			t.Fatal(err)
		}
		row, err := store.GetSession(ctx, id)
		if err != nil || row == nil {
			t.Fatalf("get retained session: %v", err)
		}
		checks, err := store.Checks(ctx, id)
		if err != nil || checks == nil {
			t.Fatalf("missing retained checks: %v", err)
		}
		out, missing := RetainedTrajectory(ctx, p, row, checks)
		if missing || len(out) != 2 || out[1].Content != "answer" {
			t.Fatalf("unavailable retained transcript: missing=%v records=%d", missing, len(out))
		}
		list, err := store.SessionLibrary(ctx)
		if err != nil || len(list) != 1 || len(list[0].Days) != 1 || list[0].Days[0].Events != 2 {
			t.Fatalf("retained event count %+v err=%v", list, err)
		}
		var total, daily int
		err = store.DB().QueryRow("SELECT sum(total_tokens),(SELECT sum(total_tokens) FROM usage_daily) FROM usage_events").Scan(&total, &daily)
		if err != nil || total != want || daily != want {
			t.Fatalf("retained usage total=%d daily=%d want=%d err=%v", total, daily, want, err)
		}
		page, err := store.ExportPeerPage(ctx, roots, "", 0, 64)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("peer export day %d: %v", day, err)
		}
		batch, err := receiver.peerBatch(target, "test", page)
		if err != nil {
			t.Fatalf("peer validation day %d: %v", day, err)
		}
		if err := replica.IngestBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
		if err = replica.DB().QueryRow("SELECT sum(total_tokens) FROM usage_daily").Scan(&daily); err != nil || daily != want {
			t.Fatalf("peer totals day %d: got %d want %d err=%v", day, daily, want, err)
		}
	}
	check(0, 13)
	for i := 1; i <= 2; i++ {
		if _, err := db.Exec("UPDATE journal_chat_state SET last_sequence=last_sequence+1"); err != nil {
			t.Fatal(err)
		}
		check(i, 13)
	}
	writeLauncherFile(t, counts, orcaCounters(5)+orcaCounters(21))
	check(3, 21)
}

func TestLauncherCustomRoots(t *testing.T) {
	home := launcherHome(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, "custom"))
	t.Setenv("MARRO_PI_HOME", filepath.Join(home, "pi"))
	t.Setenv("ANTIGRAVITY_HOME", filepath.Join(home, "agy"))
	for _, r := range DefaultLocalRoots() {
		if adapters.IsOrcaJournal(r.Root) || adapters.IsOrcaUsageDir(r.Root) || filepath.Base(r.Root) == "agy-sessions" || adapters.IsOMP(r.Root+"/test") {
			t.Fatalf("expanded an explicit root: %+v", r)
		}
	}
	writeLauncherFile(t, filepath.Join(home, ".orca/background-run-usage/codex", launcherID+".jsonl"), orcaCounters(5))
	inv, err := NewSSHPuller(nil, nil, "", shRunner{}).scanRoots(t.Context(), RemoteTarget{Agents: map[string]string{"codex": "~/custom/sessions"}})
	if err != nil || len(inv["codex"]) != 0 {
		t.Fatalf("expanded explicit SSH root: %+v %v", inv, err)
	}
}

func TestOrcaFailedPiFallback(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	store, err := index.OpenClient(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := NewCollector(store, DefaultLocalRoots())
	path := filepath.Join(home, ".orca", adapters.OrcaJournalName)
	db := orcaTestJournal(t, path)
	const name = "2026-12-30T11-00-00-000Z_" + launcherID + ".jsonl"
	if _, err := db.Exec(`UPDATE agent_session_records SET adopted_native_id=?,
record_json=json_set(record_json,'$.provider','pi','$.lastRunPlacement.kind','relayed','$.lastTurn.outcome','failure') WHERE session_id='desktop'`, "/sessions/"+name); err != nil {
		t.Fatal(err)
	}
	if s, err := c.IngestPaths(ctx, []string{path + "-wal"}); err != nil || s.Errors != 0 || s.RecordsAdded != 3 {
		t.Fatalf("shared journal notification %+v %v", s, err)
	}
	s, err := store.GetSession(ctx, "pi:"+launcherID)
	if err != nil || s == nil || s.LastOutcome != "error" || s.InputTokens != nil || s.SourcePath != path {
		t.Fatalf("failed Pi fallback %+v %v", s, err)
	}
	p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
	records, err := store.ListSessionRecords(ctx, s.SessionID)
	if err != nil || len(records) != 1 || Trajectory(ctx, store, p, s, records)[0].Content != "question" {
		t.Fatalf("failed request unavailable: %+v %v", records, err)
	}
	log := filepath.Join(home, ".pi/agent/sessions/project", name)
	writeLauncherFile(t, log, `{"type":"session","id":"`+launcherID+`"}
{"type":"message","id":"reply","message":{"role":"assistant","content":"done","usage":{"input":3,"output":2,"totalTokens":5}}}
`)
	if s, err := c.SyncAll(ctx); err != nil || s.Errors != 0 {
		t.Fatalf("native Pi sync %+v %v", s, err)
	}
	if s, err = store.GetSession(ctx, "pi:"+launcherID); err != nil || s == nil || s.SourcePath != log || s.LastOutcome != "ok" {
		t.Fatalf("native Pi precedence %+v %v", s, err)
	}
}

func TestManagedCodexHomes(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	store, err := index.OpenClient(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := NewCollector(store, DefaultLocalRoots())
	c.SetDynamicDefaultRoots(true)
	accounts := filepath.Join(home, "Library/Application Support/orca/codex-accounts")
	official := filepath.Join(home, ".codex/sessions")
	private := filepath.Join(accounts, "private/home")
	shared := filepath.Join(accounts, "shared/home")
	if err := os.MkdirAll(shared, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(official, filepath.Join(shared, "sessions")); err != nil {
		t.Fatal(err)
	}
	name := "rollout-2026-12-30T11-00-00-" + launcherID + ".jsonl"
	writeLauncherFile(t, filepath.Join(official, name), orcaCounters(8))
	writeLauncherFile(t, filepath.Join(private, "sessions", name), orcaCounters(8))
	writeLauncherFile(t, filepath.Join(private, "archived_sessions", name), orcaCounters(8))
	next := "019b870e-0bea-7c07-9ff5-db88f9220ec4"
	newPath := filepath.Join(private, "sessions", strings.Replace(name, launcherID, next, 1))
	writeLauncherFile(t, newPath, strings.ReplaceAll(orcaCounters(13), launcherID, next))
	writeLauncherFile(t, filepath.Join(private, "unrelated", "rollout-ignore.jsonl"), orcaCounters(1000))
	s, err := c.SyncAll(ctx)
	if err != nil || s.Errors != 0 || s.FilesScanned != 2 {
		t.Fatalf("managed sync %+v %v", s, err)
	}
	for _, root := range c.Roots() {
		if strings.HasPrefix(root, shared) {
			t.Fatal("registered a linked home twice")
		}
	}
	writeLauncherFile(t, newPath, strings.ReplaceAll(orcaCounters(21), launcherID, next))
	if s, err := c.IngestPaths(ctx, []string{newPath}); err != nil || s.FilesUpdated != 1 {
		t.Fatalf("new private account %+v %v", s, err)
	}
	p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "remote", SSHAlias: "test", Agents: map[string]string{"codex": "~/.codex/sessions"}}
	if s, err := p.PullHost(ctx, target); err != nil || s.FilesScanned != 2 {
		t.Fatalf("SSH managed sync %+v %v", s, err)
	}
	var n, total int
	if err := store.DB().QueryRow("SELECT count(DISTINCT session_id),sum(total_tokens) FROM usage_events").Scan(&n, &total); err != nil || n != 4 || total != 58 {
		t.Fatalf("expected two sessions per host: n=%d tokens=%d err=%v", n, total, err)
	}
}
