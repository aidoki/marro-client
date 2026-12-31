package index

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpeedMultiplier(t *testing.T) {
	end := time.Date(2027, 3, 1, 8, 0, 0, 0, time.UTC).UnixMilli()
	for _, tc := range []struct {
		agent, model, speed string
		ts                  int64
		want                float64
	}{
		{"codex", "gpt-6.3-astra", "", 1, 1},
		{"codex", "gpt-6.3-astra", "standard", 1, 1},
		{"codex", "gpt-6.3-astra", "fast", 1, 2},
		{"codex", "openai/gpt-5.5", "fast", 1, 2.5},
		{"codex", "gpt-6.2-astra", "ultrafast", end - 1, 3},
		{"codex", "gpt-6.2-sol", "ultrafast", end, 6},
		{"codex", "gpt-6-astra", "ultrafast", end - 1, 6},
		{"codex", "other", "fast", 1, 1},
		{"claude", "anthropic/claude-opus-5-6", "fast", 1, 2},
		{"claude", "claude-opus-4-8", "fast", 1, 2},
		{"claude", "other", "fast", 1, 1},
		{"pi", "gpt-6.3-astra", "fast", 1, 1},
	} {
		event := UsageEventRow{Agent: tc.agent, Model: tc.model, Speed: tc.speed, TS: tc.ts}
		if got := event.costMultiplier(); got != tc.want {
			t.Errorf("%+v: got %g", tc, got)
		}
	}
}

func TestUpgradeSpeedPricing(t *testing.T) {
	for name, open := range map[string]func(string) (*Store, error){"original": Open, "compact": OpenClient} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "index.db")
			s, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			exec := func(q string) {
				t.Helper()
				if _, err := s.DB().Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			n := int64(123)
			batch := IngestBatch{
				Sessions: []SessionRow{
					{SessionID: "s", NativeID: "s", HostID: "local", Agent: "codex", SourcePath: "/s"},
					{SessionID: "r", NativeID: "r", HostID: "local", Agent: "claude", SourcePath: "/r"},
				},
				UsageEvents: []UsageEventRow{{UsageEventID: "s:a", SessionID: "s", HostID: "local", Agent: "codex", Model: "gpt-5.5", TotalTokens: &n, DateLocal: "2026-12-31"}},
				Cursors: []SourceCursor{
					{HostID: "local", Agent: "codex", SourcePath: "/s", CursorToken: `{"seq":5}`},
					{HostID: "local", Agent: "claude", SourcePath: "/r", CursorToken: "{}"},
				},
			}
			if err = s.IngestBatch(t.Context(), batch); err != nil {
				t.Fatal(err)
			}
			// Reconstruct the layout from before speed was recorded.
			exec(`INSERT INTO retained_sessions VALUES ('r',x'01');
ALTER TABLE sessions DROP COLUMN speed;
ALTER TABLE sessions DROP COLUMN persistent;
CREATE TABLE old_daily AS SELECT date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,
 cache_write_tokens,reasoning_tokens,total_tokens,recorded_cost_usd,estimated_cost_usd,session_count,updated_at FROM usage_daily;
DROP TABLE usage_daily;
ALTER TABLE old_daily RENAME TO usage_daily;`)
			if s.leanUsage {
				exec(`DROP VIEW usage_events;
ALTER TABLE usage_facts DROP COLUMN speed;
ALTER TABLE usage_facts DROP COLUMN cost_multiplier;` + strings.Replace(usageView, ",u.speed,u.cost_multiplier", "", 1))
			} else {
				exec(`ALTER TABLE usage_events DROP COLUMN speed; ALTER TABLE usage_events DROP COLUMN cost_multiplier;`)
			}
			for pass := 0; pass < 2; pass++ {
				s.Close()
				s, err = open(path)
				if err != nil {
					t.Fatal(err)
				}
				daily, err := s.ListDailyUsage(t.Context(), "")
				if err != nil || len(daily) != 1 || daily[0].CostMultiplier != 1 || daily[0].TotalTokens == nil || *daily[0].TotalTokens != n {
					t.Fatalf("daily: %+v, %v", daily, err)
				}
				usage, err := s.SessionUsage(t.Context(), "s")
				if err != nil || len(usage) != 1 || usage[0].EstimatedMultiplier != nil || usage[0].Speed != "" {
					t.Fatalf("events: %+v, %v", usage, err)
				}
				var active, retained, seq int
				err = s.DB().QueryRow(`SELECT
 sum(source_path='/s' AND coalesce(json_extract(cursor_token,'$.recount'),0)),
 sum(source_path='/r' AND coalesce(json_extract(cursor_token,'$.recount'),0)),
 max(json_extract(cursor_token,'$.seq')) FROM source_cursors`).Scan(&active, &retained, &seq)
				if err != nil || active != 1-pass || retained != 0 || seq != 5 {
					t.Fatalf("pass %d active=%d retained=%d seq=%d err=%v", pass, active, retained, seq, err)
				}
				exec(`UPDATE source_cursors SET cursor_token=json_remove(cursor_token,'$.recount','$.backfill_modes')`)
			}
			// A newer parser can recognize a different model or timestamp. Only
			// the speed of the matching event may change in an existing index.
			header := batch.Sessions[0]
			header.Speed, header.Persistent = "fast", true
			update := IngestBatch{ModeBackfill: &header, UsageEvents: []UsageEventRow{
				{UsageEventID: "s:a", Agent: "codex", Model: "gpt-6.3-astra", Speed: "fast"},
				{UsageEventID: "s:absent", Agent: "codex", Speed: "fast"},
			}}
			if err := s.IngestBatch(t.Context(), update); err != nil {
				t.Fatal(err)
			}
			daily, err := s.ListDailyUsage(t.Context(), "")
			if err != nil || len(daily) != 1 || daily[0].Model != "gpt-5.5" || daily[0].CostMultiplier != 2.5 ||
				daily[0].TotalTokens == nil || *daily[0].TotalTokens != n || daily[0].SessionCount != 1 {
				t.Fatalf("backfill changed the original usage: %+v, %v", daily, err)
			}
			got, err := s.GetSession(t.Context(), "s")
			if err != nil || got == nil || got.Speed != "fast" || !got.Persistent {
				t.Fatalf("bad mode after upgrade: %+v, %v", got, err)
			}
			s.Close()
		})
	}
}

func TestSplitDailySpeedsKeepsHistoryWithoutReplaying(t *testing.T) {
	for name, open := range map[string]func(string) (*Store, error){"original": Open, "compact": OpenClient} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.db")
			store, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			day := "2026-12-31"
			first, second := int64(123), int64(456)
			row := UsageEventRow{SessionID: "s", HostID: "local", Agent: "codex", DateLocal: day, Model: "same-rate",
				UsageEventID: "s:1", TotalTokens: &first}
			fast := row
			fast.UsageEventID, fast.Speed, fast.TotalTokens = "s:2", "fast", &second
			if err := store.IngestBatch(ctx, IngestBatch{
				Sessions:    []SessionRow{{SessionID: "s", NativeID: "s", HostID: "local", Agent: "codex", SourcePath: "/s"}},
				UsageEvents: []UsageEventRow{row, fast},
				Cursors:     []SourceCursor{{HostID: "local", Agent: "codex", SourcePath: "/s", CursorToken: `{"seq":3}`}},
			}); err != nil {
				t.Fatal(err)
			}
			// Simulate a pricing-aware cache that still groups only by rate.
			_, err = store.DB().Exec(`
CREATE TABLE old_daily AS SELECT date,host_id,agent,model,input_tokens,output_tokens,cache_read_tokens,
 cache_write_tokens,reasoning_tokens,SUM(total_tokens) AS total_tokens,recorded_cost_usd,estimated_cost_usd,
 SUM(session_count) AS session_count,updated_at,cost_multiplier,has_recorded FROM usage_daily GROUP BY model;
INSERT INTO old_daily(date,host_id,agent,model,total_tokens,session_count,updated_at,cost_multiplier,has_recorded)
 VALUES('2026-12-31','local','codex','archive',700,1,1,1,0);
DROP TABLE usage_daily;
ALTER TABLE old_daily RENAME TO usage_daily;`)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				store.Close()
				store, err = open(path)
				if err != nil {
					t.Fatal(err)
				}
				daily, err := store.ListDailyUsage(ctx, day)
				if err != nil || len(daily) != 3 {
					t.Fatalf("daily rows %+v, %v", daily, err)
				}
				for i, want := range []int64{700, first, second} {
					if daily[i].TotalTokens == nil || *daily[i].TotalTokens != want || daily[i].CostMultiplier != 1 {
						t.Fatalf("unexpected row %d: %+v", i, daily[i])
					}
				}
				if daily[1].Speed != "" || daily[2].Speed != "fast" || daily[1].SessionCount+daily[2].SessionCount != 1 {
					t.Fatalf("wrong modes or duplicated session: %+v", daily)
				}
				var cursor string
				if err := store.DB().QueryRow(`SELECT cursor_token FROM source_cursors WHERE source_path='/s'`).Scan(&cursor); err != nil || cursor != `{"seq":3}` {
					t.Fatalf("cursor changed to %q, %v", cursor, err)
				}
			}
			store.Close()
		})
	}
}
