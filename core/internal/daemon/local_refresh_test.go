package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"marro/core/internal/ingest"
	"marro/core/internal/snapshot"
)

func TestLocalRefreshDeadlinesAndOnDemandTimeline(t *testing.T) {
	dir := t.TempDir()
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		d, err := New(Options{DataDir: dir, LocalRoots: []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}}, ExternalWatcher: true})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer func() { cancel(); synctest.Wait() }()
		go d.runLocalRefresh(ctx, 5*time.Second, time.Minute)
		h := d.IPC.Handler()
		writeFile := func(id string) string {
			t.Helper()
			p := filepath.Join(root, id+".jsonl")
			line := `{"type":"user","sessionId":"` + id + `","uuid":"` + id + `","timestamp":"` + time.Now().UTC().Format(time.RFC3339) + `","message":{"role":"user","content":"work on ` + id + `"}}`
			if err := os.WriteFile(p, []byte(line+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			return p
		}
		ingestFile := func(id string) {
			t.Helper()
			p := writeFile(id)
			b, _ := json.Marshal(map[string][]string{"paths": {p}})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/ingest/notify", strings.NewReader(string(b))))
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"files_updated":1`) {
				t.Fatal(w.Body.String())
			}
			synctest.Wait()
		}
		count := func(want int) {
			t.Helper()
			var n int
			if err := d.Store.DB().QueryRow("SELECT count(*) FROM tasks").Scan(&n); err != nil || n != want {
				t.Fatalf("tasks %d want %d err %v", n, want, err)
			}
		}
		generated := func() int64 {
			t.Helper()
			b, err := os.ReadFile(d.snapPath)
			var snap snapshot.MenuBarSnapshot
			if err != nil || json.Unmarshal(b, &snap) != nil {
				t.Fatalf("snapshot %v", err)
			}
			return snap.GeneratedAt
		}
		start := time.Now()
		ingestFile("first")
		time.Sleep(4 * time.Second)
		ingestFile("second")
		if _, err := os.Stat(d.snapPath); !os.IsNotExist(err) {
			t.Fatal("unexpected early snapshot")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if generated() != start.Add(5*time.Second).UnixMilli() {
			t.Fatal("deadline moved")
		}
		count(0)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/timeline", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "second") {
			t.Fatal(w.Body.String())
		}
		count(2)
		ingestFile("third")
		count(2)
		time.Sleep(55 * time.Second)
		synctest.Wait()
		count(3)
		last := generated()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if generated() != last {
			t.Fatal("idle refresh")
		}
		writeFile("manual")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/sync/now?scope=local", nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		count(4)
		last = generated()
		if last != time.Now().UnixMilli() {
			t.Fatal("manual sync did not publish immediately")
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if generated() != last {
			t.Fatal("manual sync scheduled a duplicate refresh")
		}
	})
}
