package ingest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/source"
)

func meteorRule(host string, roots ...string) source.Definition {
	return source.Definition{
		ID: "meteor.events", Client: "Meteor", Format: source.JSONL, Namespace: "meteor", HostID: host, Roots: roots,
		Match: "*.events.ndjson", Usage: "event", Fields: map[string]string{
			"session_id": "chat.id", "event_id": "key", "timestamp": "ts", "role": "message.who", "text": "message.body", "total": "metrics.all",
		},
	}
}

func parseRules(t *testing.T, rules ...source.Definition) *source.Catalog {
	t.Helper()
	raw, err := json.Marshal(source.Catalog{Schema: 1, Sources: append([]source.Definition{}, rules...)})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := source.Parse(raw, os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	return &catalog
}

func meteorEvent(id, key string, n int) string {
	return fmt.Sprintf(`{"chat":{"id":%q,"other":"alien"},"key":%q,"ts":1795302200000,"message":{"who":"assistant","body":"answer %s"},"metrics":{"all":%d,"revised":%d}}
`, id, key, key, n, n+10)
}

func assertTotals(t *testing.T, db *index.Store, sessions, events, total int) {
	t.Helper()
	var count, n, sum, daily int
	err := db.DB().QueryRow("SELECT (SELECT count(*) FROM sessions),count(*),COALESCE(sum("+index.EventTokensSQL+"),0),(SELECT COALESCE(sum(total_tokens),0) FROM usage_daily) FROM usage_events").Scan(&count, &n, &sum, &daily)
	if err != nil || count != sessions || n != events || sum != total || daily != total {
		t.Fatalf("sessions/events/tokens/daily=%d/%d/%d/%d, want %d/%d/%d/%d err=%v", count, n, sum, daily, sessions, events, total, total, err)
	}
}

func TestCatalogCollection(t *testing.T) {
	for _, mode := range []string{"local", "local-compact", "ssh", "ssh-compact"} {
		t.Run(mode, func(t *testing.T) {
			home := launcherHome(t)
			ctx := t.Context()
			open := index.Open
			if strings.Contains(mode, "compact") {
				open = index.OpenClient
			}
			db, err := open(filepath.Join(t.TempDir(), "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			c := NewCollector(db, []SourceRoot{})
			p := NewSSHPuller(db, c, t.TempDir(), shRunner{})
			host := "local"
			if strings.HasPrefix(mode, "ssh") {
				host = "box"
			}
			target := RemoteTarget{HostID: "box", SSHAlias: "test", Agents: map[string]string{"claude": "~/unrelated"}}
			sync := func() IngestStats {
				t.Helper()
				var s IngestStats
				var e error
				if host == "local" {
					s, e = c.SyncAll(ctx)
				} else {
					s, e = p.PullHost(ctx, target)
				}
				if e != nil || s.Errors != 0 {
					t.Fatalf("sync %+v %v", s, e)
				}
				return s
			}
			rule := meteorRule(host, "~/A Meteor's $logs", "~/Z backups")
			c.SetCatalog(parseRules(t, rule))
			first := filepath.Join(home, "A Meteor's $logs", "live.events.ndjson")
			backup := filepath.Join(home, "Z backups", "copy.events.ndjson")
			writeLauncherFile(t, backup, meteorEvent("m1", "e1", 10))
			writeLauncherFile(t, filepath.Join(filepath.Dir(backup), "ignored.ndjson"), meteorEvent("m2", "e1", 999))
			sync()
			assertTotals(t, db, 1, 1, 10)
			writeLauncherFile(t, first, meteorEvent("m1", "e1", 14)+meteorEvent("m1", "e1", 15)+meteorEvent("m1", "e2", 6))
			sync()
			assertTotals(t, db, 1, 2, 21)
			row, err := db.GetSession(ctx, adapters.MakeHostID("custom-meteor", host, "m1"))
			if err != nil || row == nil || row.SourcePath != first {
				t.Fatalf("unexpected row %+v err=%v", row, err)
			}
			records, err := db.ListSessionRecords(ctx, row.SessionID)
			if err != nil || len(records) != 2 {
				t.Fatalf("records=%d %v", len(records), err)
			}
			detail := Trajectory(ctx, db, p, row, records)
			if len(detail) != 2 || detail[0].Unavailable || detail[0].Content != "answer e1" {
				t.Fatalf("detail %+v", detail)
			}
			writeLauncherFile(t, backup, meteorEvent("m1", "e1", 99))
			sync()
			assertTotals(t, db, 1, 2, 21)
			if s := sync(); s.FilesUpdated != 0 {
				t.Fatalf("duplicate replay %+v", s)
			}
			rule.Client = "Meteor Portable"
			c.SetCatalog(parseRules(t, rule))
			if s := sync(); s.FilesUpdated != 0 {
				t.Fatalf("renaming replayed %+v", s)
			}
			rule.Fields["total"] = "metrics.revised"
			c.SetCatalog(parseRules(t, rule))
			sync()
			assertTotals(t, db, 1, 2, 41)
			if err := os.Remove(first); err != nil {
				t.Fatal(err)
			}
			sync()
			assertTotals(t, db, 1, 1, 109)
			c.SetCatalog(parseRules(t))
			writeLauncherFile(t, backup, meteorEvent("m1", "e1", 120))
			sync()
			if host == "local" {
				result, err := c.IngestPaths(ctx, []string{backup})
				if err != nil || result.FilesScanned != 0 {
					t.Fatalf("removed root notified %+v %v", result, err)
				}
				if result, err = c.ReconcileActive(ctx); err != nil || result.FilesScanned != 0 {
					t.Fatalf("removed root reconciled %+v %v", result, err)
				}
			}
			assertTotals(t, db, 1, 1, 109)
		})
	}
}

// Swift consumes these exact roots from Core. Priority and dynamic discovery
// are tested here so the app needs no second copy of the catalog.
func TestCatalogEnvironmentAndDynamicRoots(t *testing.T) {
	home := launcherHome(t)
	for _, key := range []string{"MARRO_OPENCODE_DB", "XDG_DATA_HOME", "MARRO_CLAUDE_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, "")
	}
	c := NewCollector(nil, DefaultLocalRoots())
	c.SetDynamicDefaultRoots(true)
	has := func(p string, want bool) {
		t.Helper()
		if slices.Contains(c.Roots(), source.Expand(home, p)) != want {
			t.Fatalf("want %s present=%v in %v", p, want, c.Roots())
		}
	}
	for _, path := range []string{"~/.pi/agent/sessions", "~/.omp/agent/sessions", "~/.local/share/opencode", "~/.gemini/antigravity-cli", "~/.codex/archived_sessions", "~/.claude/projects", "~/.orca/agent-session-domain.db", "~/Library/Application Support/orca/agent-session-domain.db"} {
		has(path, true)
	}
	for _, path := range []string{"~/.t3/userdata/providers/antigravity/abc/antigravity-acp", "~/.orca/codex-accounts/a/home/sessions"} {
		has(path, false)
		if err := os.MkdirAll(source.Expand(home, path), 0700); err != nil {
			t.Fatal(err)
		}
		has(path, true)
	}
	clients := map[string]string{}
	for _, entry := range c.LocalSourcePaths() {
		if _, ok := clients[entry.Path]; ok {
			t.Fatalf("duplicate source path %q", entry.Path)
		}
		clients[entry.Path] = entry.Client
	}
	for path, want := range map[string]string{
		"~/.codex/archived_sessions":                               "Codex",
		"~/.t3/userdata/providers/antigravity/abc/antigravity-acp": "T3 Code",
		"~/.orca/agent-session-domain.db":                          "Orca",
		"~/.omp/agent/sessions":                                    "OMP",
	} {
		if got := clients[source.Expand(home, path)]; got != want {
			t.Fatalf("%s: client %q, want %q", path, got, want)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", "/custom/pi")
	t.Setenv("XDG_DATA_HOME", "/custom/data")
	t.Setenv("ANTIGRAVITY_HOME", "/custom/agy")
	for _, path := range []string{"/custom/pi/sessions", "/custom/data/opencode", "/custom/agy", "~/.orca/agent-session-domain.db"} {
		has(path, true)
	}
	has("~/.omp/agent/sessions", false)
	t.Setenv("MARRO_PI_HOME", "/override/pi")
	t.Setenv("MARRO_OPENCODE_DB", "/override/data/db")
	t.Setenv("MARRO_AGY_HOME", "/override/agy")
	t.Setenv("CODEX_HOME", "/custom/codex")
	for _, path := range []string{"/override/pi", "/override/data", "/override/agy", "/custom/codex/sessions", "/custom/codex/archived_sessions"} {
		has(path, true)
	}
	for _, path := range []string{"/custom/pi/sessions", "/custom/data/opencode", "/custom/agy", "~/.orca/agent-session-domain.db", "~/Library/Application Support/orca/background-run-usage/codex", "~/.orca/agy-sessions"} {
		has(path, false)
	}
}

func TestCatalogPeerAndRollback(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	db, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	local, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	root := filepath.Join(home, "unlisted")
	path := filepath.Join(root, "weird.events.ndjson")
	rule := meteorRule("", root)
	writeLauncherFile(t, path, meteorEvent("m1", "a", 10)+meteorEvent("m1", "a", 10))
	c := NewCollector(db, []SourceRoot{{HostID: "local", Agent: "claude", Root: filepath.Join(home, "claude")}})
	c.SetCatalog(parseRules(t, rule))
	p := NewSSHPuller(db, c, t.TempDir(), shRunner{})
	receiver := NewSSHPuller(local, NewCollector(local, nil), t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "host", SSHAlias: "alias", Agents: source.DefaultAgents(), DiscoverSources: true}
	run := func(expected int) {
		t.Helper()
		s, err := c.SyncAll(ctx)
		if err != nil || s.Errors != 0 || s.FilesUpdated != expected {
			t.Fatalf("sync %+v %v", s, err)
		}
	}
	run(1)
	restricted, ok := p.PeerRoots(map[string]string{"claude": filepath.Join(home, "claude")}, false)
	if !ok || len(restricted) != 1 {
		t.Fatalf("restricted peers=%v", restricted)
	}
	page, err := db.ExportPeerPage(ctx, restricted, "", 0, 8)
	if err != nil || len(page.Items) != 0 {
		t.Fatal("custom source leaked into restricted request", err)
	}
	discovered, ok := p.PeerRoots(nil, true)
	if !ok || !slices.Equal(discovered["custom-meteor"], []string{root}) {
		t.Fatalf("missing custom root %+v", discovered)
	}
	var prev index.PeerPage
	replicate := func(expected int) {
		t.Helper()
		page, err := db.ExportPeerPage(ctx, discovered, prev.Epoch, prev.Next, 8)
		if err != nil || len(page.Items) != expected {
			t.Fatalf("peer changes %d want %d: %v", len(page.Items), expected, err)
		}
		batch, err := receiver.peerBatch(target, "test", page)
		if err != nil {
			t.Fatal(err)
		}
		if err := local.IngestBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
		prev = page
	}
	replicate(1)
	replicate(0)
	assertTotals(t, local, 1, 1, 10)
	rule.Fields["total"] = "metrics.revised"
	c.SetCatalog(parseRules(t, rule))
	c.SetAfterRecordsHook(func() error { return fmt.Errorf("cancel transaction") })
	if s, err := c.SyncAll(ctx); err != nil || s.Errors != 1 {
		t.Fatalf("expected interrupted replay %+v %v", s, err)
	}
	c.SetAfterRecordsHook(nil)
	assertTotals(t, db, 1, 1, 10)
	replicate(0)
	run(1)
	replicate(1)
	assertTotals(t, local, 1, 1, 20)
	rule.Fields["total"] = "metrics.all"
	c.SetCatalog(parseRules(t, rule))
	run(1)
	replicate(1)
	assertTotals(t, local, 1, 1, 10)
	for _, bad := range []string{meteorEvent("m1", "a", 6) + meteorEvent("m2", "b", 9), meteorEvent("alien", "a", 90), "{bad}\n"} {
		writeLauncherFile(t, path, bad)
		s, err := c.IngestPaths(ctx, []string{path})
		if err != nil || s.Errors != 1 {
			t.Fatalf("expected rejection %+v %v", s, err)
		}
		assertTotals(t, db, 1, 1, 10)
	}
	writeLauncherFile(t, path, meteorEvent("m1", "a", 10)+`{"chat":`)
	run(1)
	assertTotals(t, db, 1, 1, 10)
	writeLauncherFile(t, path, meteorEvent("m1", "a", 10)+meteorEvent("m1", "b", 3))
	run(1)
	assertTotals(t, db, 1, 2, 13)
	replicate(1)
	assertTotals(t, local, 1, 2, 13)
}

func TestCatalogNamedWorkersAndNativeCopies(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprintf("remote-%t", remote), func(t *testing.T) {
			home := launcherHome(t)
			root := filepath.Join(home, "any-client", "logs")
			ctx := t.Context()
			db, err := index.OpenClient(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			c := NewCollector(db, DefaultLocalRoots())
			p := NewSSHPuller(db, c, t.TempDir(), shRunner{})
			host := "local"
			if remote {
				host = "box"
			}
			target := RemoteTarget{HostID: "box", SSHAlias: "test", Agents: map[string]string{"pi": "~/.pi/agent/sessions"}}
			sync := func() IngestStats {
				t.Helper()
				var stats IngestStats
				var err error
				if remote {
					stats, err = p.PullHost(ctx, target)
				} else {
					stats, err = c.SyncAll(ctx)
				}
				if err != nil || stats.Errors > 0 {
					t.Fatalf("sync %+v err=%v", stats, err)
				}
				return stats
			}
			body := func(id string, delta int) string {
				return fmt.Sprintf(`{"type":"session","id":%q,"cwd":"/project","timestamp":"2026-12-30T11:00:00Z"}
{"type":"message","id":"e","timestamp":"2026-12-30T11:00:02Z","message":{"role":"assistant","content":"worker response","usage":{"input":2,"output":%d,"totalTokens":%d}}}
`, id, delta, 2+delta)
			}
			const stamp = "2026-12-30T11-00-00-000Z_"
			parents := []string{"12345678-abcd-7123-8123-123456789abc", "12345678-abcd-7123-8123-123456789def"}
			for i, id := range parents {
				file := filepath.Join(root, "work", stamp+id)
				writeLauncherFile(t, file+".jsonl", body(id, 3))
				writeLauncherFile(t, filepath.Join(file, "Review.jsonl"), body(fmt.Sprintf("11111111-abcd-7123-8123-123456789ab%d", i), 4))
				writeLauncherFile(t, filepath.Join(file, "changes.jsonl"), body("ignored", 999))
			}
			sync()
			assertTotals(t, db, 0, 0, 0)
			rule := source.Definition{ID: "any.logs", Format: source.OMP, Client: "Example", Roots: []string{"~/any-client/logs"}, HostID: host}
			c.SetCatalog(parseRules(t, rule))
			sync()
			assertTotals(t, db, 4, 4, 22)
			for i, id := range parents {
				worker := adapters.MakeHostID("pi", host, fmt.Sprintf("11111111-abcd-7123-8123-123456789ab%d", i))
				row, err := db.GetSession(ctx, worker)
				if err != nil || row == nil || !row.IsSubagent || row.ParentSessionID != adapters.MakeHostID("pi", host, id) {
					t.Fatalf("lost named worker %+v %v", row, err)
				}
			}
			native := filepath.Join(home, ".pi", "agent", "sessions", stamp+parents[0]+".jsonl")
			writeLauncherFile(t, native, body(parents[0], 11))
			sync()
			assertTotals(t, db, 4, 4, 30)
			if !remote {
				fallback := filepath.Join(root, "work", filepath.Base(native))
				writeLauncherFile(t, fallback, body(parents[0], 99))
				if s, err := c.IngestPaths(ctx, []string{fallback}); err != nil || s.FilesUpdated != 0 {
					t.Fatalf("fallback overrode native %+v %v", s, err)
				}
			}
			if s := sync(); s.FilesUpdated != 0 {
				t.Fatalf("replayed %+v", s)
			}
			assertTotals(t, db, 4, 4, 30)
		})
	}
}

func TestCatalogDoesNotFollowLinkedFiles(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	db, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := NewCollector(db, nil)
	folder := filepath.Join(home, "logs")
	outside := filepath.Join(home, "other")
	c.SetCatalog(parseRules(t, meteorRule("local", folder)))
	file := filepath.Join(folder, "main.events.ndjson")
	external := filepath.Join(outside, "external.events.ndjson")
	writeLauncherFile(t, file, meteorEvent("original", "original", 7))
	writeLauncherFile(t, external, meteorEvent("outside", "o", 20))
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "child")); err != nil {
		t.Fatal(err)
	}
	got, err := c.IngestPaths(ctx, []string{file, filepath.Join(folder, "child", "external.events.ndjson"), folder})
	if err != nil || got.FilesScanned != 0 {
		t.Fatalf("followed symlink %+v %v", got, err)
	}
	if got, err = c.ReconcileActive(ctx); err != nil || got.FilesScanned != 0 {
		t.Fatalf("reopened through symlink %+v %v", got, err)
	}
	assertTotals(t, db, 1, 1, 7)
}

// Attaching the same native session in a second folder must not create
// another usage stream, even when the second directory sorts first.
func TestCatalogNativeFolders(t *testing.T) {
	for _, test := range []struct {
		format, name, body string
		tokens             int
	}{
		{source.Codex, "rollout-2026-12-30T11-00-00-" + launcherID + ".jsonl", orcaCounters(10), 10},
		{source.Claude, "c1.jsonl", `{"sessionId":"c1","type":"assistant","uuid":"a","timestamp":"2026-12-30T11:00:00Z","message":{"role":"assistant","id":"a","usage":{"input_tokens":5,"output_tokens":2},"content":"ok"}}
`, 7},
		{source.Pi, "2026-12-30T11-00-00-000Z_" + launcherID + ".jsonl", `{"type":"session","id":"` + launcherID + `","timestamp":"2026-12-30T11:00:00Z"}
{"type":"message","id":"a","timestamp":"2026-12-30T11:00:01Z","message":{"role":"assistant","content":"ok","usage":{"input":2,"output":3,"totalTokens":5}}}
`, 5},
		{source.Agy, "brain/c1/.system_generated/logs/transcript_full.jsonl", agyReply(1, 11), 11},
	} {
		t.Run(test.format, func(t *testing.T) {
			home := launcherHome(t)
			ctx := t.Context()
			db, err := index.OpenClient(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rule := source.Definition{ID: "alternate", Client: "Alternate", Format: test.format, Roots: []string{"~/a"}}
			original := filepath.Join(home, "z")
			c := NewCollector(db, []SourceRoot{{HostID: "local", Agent: rule.Agent(), Root: original}})
			next := parseRules(t, rule)
			writeLauncherFile(t, filepath.Join(home, "a", test.name), test.body)
			if err := c.CheckCatalog(ctx, next, t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
			preview := func(want SourcePreview) {
				t.Helper()
				if got, err := c.PreviewCatalog(ctx, next); err != nil || got != want {
					t.Fatalf("preview=%+v want %+v err=%v", got, want, err)
				}
			}
			sync := func(expected int) {
				t.Helper()
				if s, err := c.SyncAll(ctx); err != nil || s.Errors != 0 || s.FilesUpdated != expected {
					t.Fatalf("sync %+v err=%v", s, err)
				}
				assertTotals(t, db, 1, 1, test.tokens)
			}
			preview(SourcePreview{Files: 1, New: 1})
			assertTotals(t, db, 0, 0, 0)
			path := filepath.Join(original, test.name)
			writeLauncherFile(t, path, test.body)
			sync(1)
			preview(SourcePreview{Files: 1, Duplicates: 1})
			c.SetCatalog(next)
			sync(0)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			sync(1)
			sync(0)
			writeLauncherFile(t, path, test.body)
			sync(1)
			sync(0)
		})
	}
}

func TestCatalogMappedCopyCannotSplit(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	db, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	primary := meteorRule("", "~/a")
	backup := meteorRule("", "~/b")
	backup.ID = "alternate"
	for _, folder := range []string{"a", "b"} {
		writeLauncherFile(t, filepath.Join(home, folder, "m.events.ndjson"), meteorEvent("s1", "e1", 4))
	}
	c := NewCollector(db, nil)
	c.SetCatalog(parseRules(t, primary, backup))
	if stats, err := c.SyncAll(ctx); err != nil || stats.Errors != 0 {
		t.Fatalf("sync %+v %v", stats, err)
	}
	assertTotals(t, db, 1, 1, 4)
	// Even a lower-priority copy has a known ID. A wrong field mapping
	// must not promote the same events into a second, unrelated session.
	backup.Fields["session_id"] = "chat.other"
	next := parseRules(t, primary, backup)
	preview, err := c.PreviewCatalog(ctx, next)
	if err != nil || preview.New != 0 || preview.Errors != 1 {
		t.Errorf("preview %+v %v", preview, err)
	}
	c.SetCatalog(next)
	if stats, err := c.SyncAll(ctx); err != nil || stats.Errors != 1 {
		t.Errorf("expected one identity error, got %+v %v", stats, err)
	}
	assertTotals(t, db, 1, 1, 4)
}

func TestCatalogRemoteDetailMapping(t *testing.T) {
	home := launcherHome(t)
	ctx := t.Context()
	db, err := index.OpenClient(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := NewCollector(db, nil)
	p := NewSSHPuller(db, c, t.TempDir(), shRunner{})
	target := RemoteTarget{HostID: "box", SSHAlias: "test", Agents: map[string]string{"claude": "~/other"}}
	a := meteorRule("box", "~/records")
	b := meteorRule("box", "~/studio/records")
	a.ID = "other"
	a.Fields["text"] = "alternate.body"
	c.SetCatalog(parseRules(t, a, b))
	writeLauncherFile(t, filepath.Join(home, "studio", "records", "run.events.ndjson"), meteorEvent("s1", "e1", 3))
	if stats, err := p.PullHost(ctx, target); err != nil || stats.Errors != 0 {
		t.Fatalf("%+v %v", stats, err)
	}
	row, err := db.GetSession(ctx, adapters.MakeHostID("custom-meteor", "box", "s1"))
	if err != nil || row == nil {
		t.Fatal("session not collected", err)
	}
	if detail := p.readTrajectory(ctx, row, nil); detail == nil || len(detail.Records) != 1 {
		t.Error("reader chosen from folder suffix instead of the active cursor")
	}
	c.SetCatalog(parseRules(t, a))
	if detail := p.readTrajectory(ctx, row, nil); detail != nil {
		t.Error("read removed remote folder")
	}
	assertTotals(t, db, 1, 1, 3)
}
