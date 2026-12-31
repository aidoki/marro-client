package daemon_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"marro/core/internal/daemon"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/source"
)

func TestSourceSettingsLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "data")
	root := filepath.Join(home, "meteor")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const oldConfig = `{"reconcile_seconds":180,"remote_poll_seconds":60}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(oldConfig), 0600); err != nil {
		t.Fatal(err)
	}
	const raw = `{"schema":1,"sources":[{"id":"sky","client":"Sky","format":"jsonl.v1","namespace":"sky","roots":["~/meteor"],"usage":"event","fields":{"session_id":"sid","event_id":"eid","timestamp":"ts","role":"role","text":"body","total":"usage.total"}}]}`
	const event = `{"sid":"run","other":"changed","eid":"one","ts":1795302200,"role":"user","body":"sample","usage":{"total":11,"v2":17}}
`
	ctx := t.Context()
	var d *daemon.Instance
	start := func() {
		t.Helper()
		var err error
		d, err = daemon.New(daemon.Options{DataDir: dir, CompactNew: true, LocalRoots: []ingest.SourceRoot{{HostID: "local", Agent: "codex", Root: filepath.Join(home, "builtin")}}, DisableSocket: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	start()
	defer func() { d.Close() }()
	call := func(method, path, body string, code int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		d.IPC.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("%s %s: status %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	get := func() (result struct {
		Catalog  source.Catalog    `json:"catalog"`
		Previous *source.Catalog   `json:"previous"`
		Defaults map[string]string `json:"default_agents"`
		Problem  string            `json:"problem"`
	}) {
		t.Helper()
		if err := json.Unmarshal([]byte(call("GET", "/v1/sources", "", 200)), &result); err != nil {
			t.Fatal(err)
		}
		return
	}
	preview := func(input string) ingest.SourcePreview {
		t.Helper()
		var result ingest.SourcePreview
		if err := json.Unmarshal([]byte(call("POST", "/v1/sources/preview", input, 200)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	put := func(input string) { t.Helper(); call("PUT", "/v1/sources", input, 200) }
	check := func(sessions, count int) {
		t.Helper()
		var got, n, daily int
		err := d.Store.DB().QueryRow("SELECT (SELECT count(*) FROM sessions),COALESCE(sum("+index.EventTokensSQL+"),0),(SELECT COALESCE(sum(total_tokens),0) FROM usage_daily) FROM usage_events").Scan(&n, &got, &daily)
		if err != nil || got != count || daily != count || n != sessions {
			t.Fatalf("sessions=%d tokens=%d daily=%d want %d and %d %v", n, got, daily, sessions, count, err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if x := get(); len(x.Catalog.Sources) != 0 || x.Defaults["codex"] != "~/.codex/sessions" || x.Previous != nil {
		t.Fatalf("bad defaults %+v", x)
	}
	write("a.jsonl", event+event)
	write("z-copy.jsonl", event)
	write("other.jsonl", "{}\n")
	call("POST", "/v1/sources/validate", strings.Replace(raw, "~/meteor", "~/builtin", 1), 200)
	for _, bad := range []string{strings.Replace(raw, `"id"`, `"command":"read","id"`, 1), raw + raw, strings.Repeat(" ", source.MaxBytes) + raw} {
		call("POST", "/v1/sources/validate", bad, 400)
		call("PUT", "/v1/sources", bad, 400)
	}
	if err := os.Symlink(root, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"~/builtin", "~/builtin/nested", "~/data", "~/link"} {
		input := strings.Replace(raw, "~/meteor", folder, 1)
		call("POST", "/v1/sources/preview", input, 400)
		call("PUT", "/v1/sources", input, 400)
	}
	if p := preview(raw); p.Files != 3 || p.New != 1 || p.Duplicates != 1 || p.Errors != 1 || p.Replacements != 0 {
		t.Fatalf("wrong preview %+v", p)
	}
	if _, err := os.Stat(filepath.Join(dir, "sources.json")); !os.IsNotExist(err) {
		t.Fatal("preview wrote configuration")
	}
	check(0, 0)
	if err := os.Remove(filepath.Join(root, "other.jsonl")); err != nil {
		t.Fatal(err)
	}
	put(raw)
	if !slices.Contains(d.Collector.Roots(), root) {
		t.Fatal("new binding not published")
	}
	if err := d.SyncLocalNow(ctx); err != nil {
		t.Fatal(err)
	}
	check(1, 11)
	if p := preview(strings.Replace(raw, "Sky", "New name", 1)); p.Files != 0 {
		t.Fatalf("label re-read files: %+v", p)
	}
	changed := strings.Replace(raw, "usage.total", "usage.v2", 1)
	if p := preview(changed); p.Replacements != 1 || p.Duplicates != 1 {
		t.Fatalf("missing replacement: %+v", p)
	}
	check(1, 11)
	put(changed)
	if err := d.SyncLocalNow(ctx); err != nil {
		t.Fatal(err)
	}
	check(1, 17)
	old := get().Previous
	if old == nil || len(old.Sources) != 1 || old.Sources[0].Fields["total"] != "usage.total" {
		t.Fatalf("bad rollback: %+v", old)
	}
	for _, name := range []string{"sources.json", "sources.previous.json"} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("permissions %s %v", name, err)
		}
	}
	call("PUT", "/v1/sources", strings.Replace(raw, `"namespace":"sky"`, `"namespace":"other"`, 1), 400)
	if p := preview(strings.Replace(raw, "usage.total", "usage.missing", 1)); p.Errors == 0 {
		t.Fatalf("lost existing usage: %+v", p)
	}
	if p := preview(strings.Replace(raw, `"sid"`, `"other"`, 1)); p.Errors == 0 {
		t.Fatalf("remapped an indexed identity: %+v", p)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	start()
	if stats, err := d.Collector.SyncAll(ctx); err != nil || stats.FilesUpdated != 0 {
		t.Fatalf("restart replayed: %+v %v", stats, err)
	}
	check(1, 17)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sources.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	start()
	if state := get(); state.Problem == "" || len(state.Catalog.Sources) != 1 {
		t.Fatalf("missing fallback %+v", state)
	}
	if err := d.SyncLocalNow(ctx); err != nil {
		t.Fatal(err)
	}
	check(1, 11)
	put(`{"schema":1,"sources":[]}`)
	if slices.Contains(d.Collector.Roots(), root) || strings.Contains(call("GET", "/v1/roots/active", "", 200), "/meteor/") {
		t.Fatal("removed directory still active")
	}
	write("a.jsonl", strings.Replace(event, "11", "33", 1))
	if err := d.SyncLocalNow(ctx); err != nil {
		t.Fatal(err)
	}
	check(1, 11)
	if raw, err := os.ReadFile(filepath.Join(dir, "config.json")); err != nil || string(raw) != oldConfig {
		t.Fatalf("config changed: %v", err)
	}
	if n := get().Previous; n == nil || len(n.Sources) != 1 {
		t.Fatal("cannot undo removal")
	}
	if state := preview(fmt.Sprintf(`{"schema":1,"sources":[{"id":"remote","format":"pi.v1","client":"Pi","host_id":"box","roots":[%q]}]}`, "~/remote")); state.Remote != 1 || state.Files != 0 {
		t.Fatalf("preview contacted remote %+v", state)
	}
}
