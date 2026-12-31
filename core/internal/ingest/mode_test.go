package ingest

import (
	"os"
	"path/filepath"
	"testing"

	"marro/core/internal/index"
)

// A settings-only append does not relabel the previous response. The next
// response in the same turn uses the new speed, including after a restart.
func TestSessionSpeedSwitch(t *testing.T) {
	for _, host := range []string{"local", "remote"} {
		t.Run(host, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			t.Setenv("MARRO_CODEX_HOME", root)
			db, err := index.OpenClient(filepath.Join(root, "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			path := filepath.Join(root, "rollout-2026-12-31T10-00-00-11111111-1111-1111-1111-111111111111.jsonl")
			c := NewCollector(db, nil)
			syncFile := func(appendText string, label string, count int) {
				t.Helper()
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.WriteString(appendText); err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err != nil {
					t.Fatal(err)
				}
				if host == "local" {
					_, _, _, err = c.IngestFile(ctx, host, "codex", path, path)
				} else {
					p := NewSSHPuller(db, c, filepath.Join(root, "mirror"), shRunner{})
					_, err = p.PullHost(ctx, RemoteTarget{HostID: host, SSHAlias: "test", Agents: map[string]string{"codex": root}})
				}
				if err != nil {
					t.Fatal(err)
				}
				rows, err := db.SessionLibrary(ctx)
				if err != nil || len(rows) != 1 || rows[0].Speed != label || rows[0].Persistent != (label == "fast") {
					t.Fatalf("latest label %s, got %+v, %v", label, rows, err)
				}
				header, err := db.GetSession(ctx, rows[0].ID)
				if err != nil || header == nil || header.Speed != label || header.Persistent != rows[0].Persistent {
					t.Fatalf("header %+v, %v", header, err)
				}
				events, err := db.SessionUsage(ctx, rows[0].ID)
				if err != nil || len(events) != count || events[0].Speed != "fast" || events[0].EstimatedMultiplier == nil || *events[0].EstimatedMultiplier != 2 {
					t.Fatalf("events %+v, %v", events, err)
				}
				if count == 2 && (events[1].Speed != "" || events[1].EstimatedMultiplier != nil) {
					t.Fatalf("standard event %+v", events[1])
				}
			}
			syncFile(`{"type":"session_meta","payload":{"id":"11111111-1111-1111-1111-111111111111"}}
{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"priority","reasoning_effort":"persistent"}}}
{"type":"turn_context","payload":{"turn_id":"t","model":"gpt-6.3-astra","effort":"persistent"}}
{"type":"token_usage_record","timestamp":"2026-12-31T02:00:00Z","payload":{"turn_id":"t","response_id":"r1","usage":{"input_tokens":10},"thread_token_usage":{"input_tokens":10}}}
`, "fast", 1)
			syncFile(`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"default","reasoning_effort":"medium"}}}
`, "fast", 1)
			c = NewCollector(db, nil)
			syncFile(`{"type":"token_usage_record","timestamp":"2026-12-31T02:01:00Z","payload":{"turn_id":"t","response_id":"r2","usage":{"input_tokens":20},"thread_token_usage":{"input_tokens":30}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":30}}}}
`, "standard", 2)
			if _, err = db.DB().Exec(`UPDATE source_cursors SET cursor_token=json_set(cursor_token,'$.recount',json('true'));
UPDATE sessions SET speed='',persistent=0`); err != nil {
				t.Fatal(err)
			}
			syncFile("", "standard", 2)
		})
	}
}
