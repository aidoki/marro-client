package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"marro/core/internal/daemon"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
)

func TestLegacyMacRemoteRoots(t *testing.T) {
	dir := t.TempDir()
	const data = `{"remote_targets":[{"host_id":"mac","agents":{"codex":"~/.codex/sessions","claude":"~/.claude/projects","agy":"~/.gemini/antigravity-cli"}},{"host_id":"custom","agents":{"pi":"/srv/pi"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := daemon.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	defaults := cfg.RemoteTargets[0].Agents
	custom := cfg.RemoteTargets[1].Agents
	if defaults["pi"] != "~/.pi/agent/sessions" || defaults["opencode"] != "~/.local/share/opencode/opencode.db" || len(custom) != 1 || custom["pi"] != "/srv/pi" {
		t.Fatalf("roots %+v", cfg)
	}
}

func TestSingleHostRetryKeepsLastSuccess(t *testing.T) {
	dir := t.TempDir()
	runner := &toggleShellRunner{}
	inst, err := daemon.New(daemon.Options{DataDir: dir, LocalRoots: []ingest.SourceRoot{}, RemoteTargets: []ingest.RemoteTarget{{HostID: "test", SSHAlias: "example", Agents: map[string]string{"pi": dir}}}, SSHRunner: runner, DisableSocket: true, RemotePollInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- inst.Run(ctx) }()
	defer func() { cancel(); <-done; inst.Close() }()
	wait := func(status string) index.Host {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			b, _ := os.ReadFile(filepath.Join(dir, "cache", "menubar-snapshot.json"))
			var snapshot struct {
				Hosts []index.Host `json:"hosts"`
			}
			if json.Unmarshal(b, &snapshot) == nil {
				for _, h := range snapshot.Hosts {
					if h.HostID == "test" && h.Status == status {
						return h
					}
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("did not get %s", status)
		return index.Host{}
	}
	success := wait("ok")
	runner.offline.Store(true)
	for _, tc := range []struct {
		id   string
		want int
	}{{"missing", http.StatusBadRequest}, {"test", http.StatusAccepted}} {
		rec := httptest.NewRecorder()
		inst.IPC.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/sync/now?host="+tc.id, nil))
		if rec.Code != tc.want {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	failure := wait("offline")
	if failure.LastError == "" || success.LastSyncAt == nil || failure.LastSyncAt == nil || *failure.LastSyncAt != *success.LastSyncAt || failure.LastAttemptAt < success.LastAttemptAt {
		t.Fatalf("status before %+v after %+v", success, failure)
	}
}
