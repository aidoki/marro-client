package ingest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

const launcherID = "019b870e-0bea-7c07-9ff5-db88f9220ec3"

func launcherHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"MARRO_PI_HOME", "PI_CODING_AGENT_DIR", "MARRO_AGY_HOME", "ANTIGRAVITY_HOME", "MARRO_CODEX_HOME", "CODEX_HOME"} {
		t.Setenv(key, "")
	}
	return home
}

func writeLauncherFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func orcaCounters(total int) string {
	return fmt.Sprintf(`{"type":"session_meta","payload":{"id":"%s","cwd":"/work"}}
{"type":"turn_context","payload":{"model":"gpt-5"}}
{"type":"event_msg","timestamp":"2026-12-30T11:00:00Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":2,"total_tokens":%d}}}}
`, launcherID, total-2, total)
}

func agyReply(step, tokens int) string {
	return fmt.Sprintf(`{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":%d,"created_at":"2026-12-30T11:00:00Z","model":"gemini-3-flash","input_tokens":%d,"output_tokens":1,"content":"done"}
`, step, tokens-1)
}

// Exercise both SSH storage formats through the real shell inventory, including
// the spaces in Application Support. Start the collector before any roots exist.
func TestLauncherCollection(t *testing.T) {
	for _, mode := range []string{"local", "local-compact", "ssh", "ssh-compact"} {
		t.Run(mode, func(t *testing.T) {
			home := launcherHome(t)
			ctx := t.Context()
			open := index.Open
			if strings.Contains(mode, "compact") {
				open = index.OpenClient
			}
			store, err := open(filepath.Join(t.TempDir(), "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			c := NewCollector(store, DefaultLocalRoots())
			p := NewSSHPuller(store, c, t.TempDir(), shRunner{})
			target := RemoteTarget{HostID: "box", SSHAlias: "test", Agents: map[string]string{
				"codex": "~/.codex/sessions", "pi": "~/.pi/agent/sessions", "agy": "~/.gemini/antigravity-cli",
			}}
			host := "local"
			sync := func() IngestStats {
				t.Helper()
				var s IngestStats
				var e error
				if strings.HasPrefix(mode, "ssh") {
					host = target.HostID
					s, e = p.PullHost(ctx, target)
				} else {
					s, e = c.SyncAll(ctx)
				}
				if e != nil || s.Errors != 0 {
					t.Fatalf("sync %+v %v", s, e)
				}
				return s
			}
			check := func(sessions, visible, events, tokens int) {
				t.Helper()
				var n, usage, sum, daily int
				err := store.DB().QueryRow("SELECT (SELECT count(*) FROM sessions),count(*),COALESCE(sum("+index.EventTokensSQL+"),0),(SELECT COALESCE(sum(total_tokens),0) FROM usage_daily) FROM usage_events").Scan(&n, &usage, &sum, &daily)
				if err != nil || n != sessions || usage != events || sum != tokens || daily != tokens {
					t.Fatalf("want sessions=%d events=%d tokens=%d, got %d %d %d daily=%d err=%v", sessions, events, tokens, n, usage, sum, daily, err)
				}
				list, err := store.SessionLibrary(ctx)
				if err != nil || len(list) != visible {
					t.Fatalf("want %d visible, got %d err=%v", visible, len(list), err)
				}
			}
			field := func(agent, native string) *index.SessionRow {
				t.Helper()
				row, err := store.GetSession(ctx, adapters.MakeHostID(agent, host, native))
				if err != nil || row == nil {
					t.Fatalf("missing %s session %v", agent, err)
				}
				return row
			}
			background := filepath.Join(home, "Library/Application Support/orca/background-run-usage/codex", launcherID+".jsonl")
			other := filepath.Join(home, ".orca/background-run-usage/codex", launcherID+".jsonl")
			writeLauncherFile(t, background, orcaCounters(10)+orcaCounters(10))
			writeLauncherFile(t, other, orcaCounters(10))
			writeLauncherFile(t, filepath.Join(filepath.Dir(other), "settings.jsonl"), orcaCounters(900))
			writeLauncherFile(t, filepath.Join(home, ".codex/sessions", launcherID+".jsonl"), orcaCounters(900))
			sync()
			check(1, 0, 1, 10)
			base := field("codex", launcherID)
			if base.Model != "gpt-5" || base.Cwd != "/work" || base.StartedAt != time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC).UnixMilli() {
				t.Fatalf("bad counter header: %+v", base)
			}
			writeLauncherFile(t, base.SourcePath, orcaCounters(10)+orcaCounters(17)+`{"type":`)
			sync()
			check(1, 0, 2, 17)
			writeLauncherFile(t, base.SourcePath, orcaCounters(10)+orcaCounters(17)+orcaCounters(17))
			sync()
			check(1, 0, 2, 17)

			rollout := filepath.Join(home, ".codex/sessions/2026/12/30", "rollout-2026-12-30T11-00-00-"+launcherID+".jsonl")
			archive := filepath.Join(home, ".codex/archived_sessions", filepath.Base(rollout))
			writeLauncherFile(t, archive, orcaCounters(20))
			sync()
			check(1, 0, 1, 20)
			writeLauncherFile(t, rollout, orcaCounters(30)+`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}
`)
			sync()
			check(1, 1, 1, 30)
			if host == "local" {
				writeLauncherFile(t, other, orcaCounters(900))
				if s, err := c.IngestPaths(ctx, []string{other, archive, rollout, other}); err != nil || s.FilesUpdated != 0 {
					t.Fatalf("fallback displaced live rollout: %+v %v", s, err)
				}
				check(1, 1, 1, 30)
			}
			if err := os.Remove(rollout); err != nil {
				t.Fatal(err)
			}
			sync()
			check(1, 0, 1, 20)

			logs := filepath.Join(home, ".orca/agy-sessions/run/brain/conversation/.system_generated/logs")
			short := filepath.Join(logs, "transcript.jsonl")
			full := filepath.Join(logs, "transcript_full.jsonl")
			writeLauncherFile(t, short, agyReply(2, 90))
			sync()
			check(2, 1, 2, 110)
			writeLauncherFile(t, full, agyReply(1, 50)+agyReply(1, 50))
			sync()
			check(2, 1, 2, 70)
			// Simulate an older collector which indexed both variants and
			// left the short transcript as the current source.
			if _, err := store.DB().Exec("UPDATE source_cursors SET status='active' WHERE source_path=?", short); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB().Exec("UPDATE sessions SET source_path=? WHERE agent='agy'", short); err != nil {
				t.Fatal(err)
			}
			sync()
			if field("agy", "conversation").SourcePath != full {
				t.Fatal("old cursors prevented migration to the full transcript")
			}
			check(2, 1, 2, 70)
			if host == "local" {
				writeLauncherFile(t, short, agyReply(2, 99))
				if s, err := c.IngestPaths(ctx, []string{logs, short}); err != nil || s.FilesUpdated != 0 {
					t.Fatalf("duplicate AGY: %+v %v", s, err)
				}
			}
			writeLauncherFile(t, full, agyReply(1, 50)+agyReply(1, 50)+agyReply(3, 8))
			sync()
			check(2, 1, 3, 78)
			if field("agy", "conversation").SourcePath != full {
				t.Fatal("did not select full transcript")
			}

			omp := filepath.Join(home, ".omp/agent/sessions/project", "2026-12-30T11-00-00-000Z_"+launcherID+".jsonl")
			const header = `{"type":"title","title":"One","pad":"  "}
{"type":"session","id":"` + launcherID + `","cwd":"/project","timestamp":"2026-12-30T11:00:00Z"}
`
			const messages = `{"type":"message","id":"m1","timestamp":"2026-12-30T11:00:01Z","message":{"role":"user","content":"first prompt"}}
{"type":"message","id":"m2","timestamp":"2026-12-30T11:00:02Z","message":{"role":"assistant","content":"answer","model":"test","usage":{"input":5,"output":3,"reasoningTokens":1,"cacheRead":4,"totalTokens":12}}}
`
			const extra = `{"type":"model_usage","id":"aux","timestamp":"2026-12-30T11:00:03Z","purpose":"title","model":"aux-model","usage":{"input":4,"output":2,"totalTokens":6}}
`
			writeLauncherFile(t, omp, header)
			workers := strings.TrimSuffix(omp, ".jsonl")
			writeLauncherFile(t, filepath.Join(workers, "changes.jsonl"), header+messages)
			writeLauncherFile(t, strings.Replace(omp, launcherID, "abcdef", 1), header+messages)
			sync()
			check(2, 1, 3, 78)
			writeLauncherFile(t, omp, header+messages+extra+extra)
			sync()
			check(3, 2, 5, 96)
			row := field("pi", launcherID)
			if row.Title != "One" || row.Cwd != "/project" || row.ReasoningTokens == nil || *row.ReasoningTokens != 1 {
				t.Fatalf("bad OMP metadata: %+v", row)
			}
			writeLauncherFile(t, omp, strings.Replace(header, "One", "Two", 1)+messages+extra+extra)
			sync()
			if field("pi", launcherID).Title != "Two" {
				t.Fatal("missed OMP title rewrite")
			}
			worker := filepath.Join(workers, "Review.jsonl")
			const workerID = "12345678-1234-7123-8123-123456789abc"
			writeLauncherFile(t, worker, strings.Replace(header, launcherID, workerID, 1)+messages)
			sync()
			check(4, 3, 6, 108)
			if r := field("pi", workerID); !r.IsSubagent || r.ParentSessionID != row.SessionID {
				t.Fatalf("worker relation: %+v", r)
			}
			pi := filepath.Join(home, ".pi/agent/sessions/project", filepath.Base(omp))
			writeLauncherFile(t, pi, header+messages)
			sync()
			check(4, 3, 5, 102)
			if field("pi", launcherID).SourcePath != pi {
				t.Fatal("Pi copy lost precedence")
			}
			if s := sync(); s.FilesUpdated != 0 {
				t.Fatalf("unchanged replay: %+v", s)
			}
			check(4, 3, 5, 102)
		})
	}
}
