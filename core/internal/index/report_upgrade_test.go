package index

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestLegacyReportUpgradeAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE briefings(id TEXT PRIMARY KEY,kind TEXT,window_start INTEGER,window_end INTEGER,coverage_json TEXT,evidence_json TEXT,markdown TEXT,source_revision TEXT,generation_status TEXT,llm_model TEXT,created_at INTEGER,updated_at INTEGER);
 INSERT INTO briefings VALUES('old','morning',1,2,'{}','[]','original','legacy','summarized',NULL,3,4)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListReports(t.Context(), "morning", 1)
		s.Close()
		if err != nil || len(rows) != 1 {
			t.Fatalf("%+v %v", rows, err)
		}
		b := rows[0]
		data, _ := json.Marshal(b)
		var wire map[string]any
		json.Unmarshal(data, &wire)
		if _, exists := wire["usage"]; exists || b.Usage != nil {
			t.Fatalf("invented usage %s", data)
		}
		if _, ok := wire["work_coverage"]; ok || b.WorkCoverage != nil || b.Markdown != "original" || b.SourceRevision != "legacy" || b.UpdatedAt != 4 || wire["freshness"] != "" || wire["current_coverage_json"] == "" || wire["current_coverage_json"] == nil {
			t.Fatalf("lost report state %s", data)
		}
	}
}

func TestDailyReportUpgradePreservesFreshness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deployed.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE briefings(id TEXT PRIMARY KEY,kind TEXT,window_start INTEGER,window_end INTEGER,coverage_json TEXT,evidence_json TEXT,markdown TEXT,source_revision TEXT,generation_status TEXT,llm_model TEXT,created_at INTEGER,updated_at INTEGER,freshness TEXT,omitted_count INTEGER,needs_check INTEGER);
 INSERT INTO briefings VALUES('old','daily',1,2,'{}','[]','original','legacy','summarized','pi',3,4,'new_evidence',7,2)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		row, err := s.GetBriefing(t.Context(), "old")
		s.Close()
		if err != nil || row == nil {
			t.Fatalf("%v %v", row, err)
		}
		data, _ := json.Marshal(row)
		var wire map[string]any
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		if row.WorkCoverage != nil || row.Freshness != "new_evidence" || row.OmittedCount != 7 || row.Markdown != "original" || wire["body_source"] != "" || wire["fallback_reason"] != "" {
			t.Fatalf("missing or altered report state %s", data)
		}
	}
}

func TestLocalDailyReportIsVisibleAndTracksBackfill(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	row := BriefingRow{ID: "daily", Kind: "daily", WindowStart: 1, WindowEnd: 100, GenerationStatus: "local", BodySource: "local", FallbackReason: "invalid_output", Markdown: "overview"}
	if err := s.UpsertBriefing(ctx, row); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListReports(ctx, "daily", 1)
	if err != nil || len(rows) != 1 || rows[0].BodySource != "local" || rows[0].FallbackReason != "invalid_output" {
		t.Fatalf("%v %v", rows, err)
	}
	if err := s.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{{SessionID: "late", NativeID: "late", HostID: "local", Agent: "pi", StartedAt: 20, UpdatedAt: 40}}}); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := s.DB().QueryRow("SELECT needs_check FROM briefings WHERE id='daily'").Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("pending %d, err %v", pending, err)
	}
	row.GenerationStatus = "summarized"
	row.BodySource = "model"
	row.FallbackReason = ""
	row.Markdown = "summary"
	if err := s.UpsertBriefing(ctx, row); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBriefing(ctx, row.ID)
	if err != nil || got == nil || got.BodySource != "model" || got.FallbackReason != "" || got.Markdown != "summary" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestWorkCoverageRoundTrip(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "reports.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	row := BriefingRow{ID: "week", Kind: "weekly", GenerationStatus: "summarized", WorkCoverage: &WorkCoverage{Total: 110, ModelItems: 12, ReusedDays: 4, RebuiltSlices: 3}}
	if err := s.UpsertBriefing(ctx, row); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetBriefing(ctx, row.ID)
	if err != nil || got == nil || got.WorkCoverage == nil || *got.WorkCoverage != *row.WorkCoverage {
		t.Fatalf("get %+v %v", got, err)
	}
	coverage, err := json.Marshal(got.WorkCoverage)
	if err != nil || string(coverage) != `{"total":110,"model_items":12,"reused_days":4,"rebuilt_slices":3}` {
		t.Fatalf("unexpected coverage %s %v", coverage, err)
	}
	for _, next := range []*WorkCoverage{{Total: 111}, nil} {
		row.WorkCoverage = next
		if err := s.UpsertBriefing(ctx, row); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListReports(ctx, row.Kind, 1)
		if err != nil || len(rows) != 1 || (rows[0].WorkCoverage == nil) != (next == nil) || next != nil && *rows[0].WorkCoverage != *next {
			t.Fatalf("list %+v %v", rows, err)
		}
	}
}

func TestDayFactsInvalidation(t *testing.T) {
	ctx := t.Context()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	session := SessionRow{SessionID: "session", NativeID: "session", Agent: "pi", HostID: "local", StartedAt: 20, UpdatedAt: 40}
	if err := s.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{session}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO briefing_day_facts VALUES
 ('before',1,19,'a',x'00'), ('left',10,20,'a',x'00'), ('right',40,45,'b',x'00'), ('after',41,70,'a',x'00');
 CREATE TRIGGER block_delete BEFORE DELETE ON briefing_day_facts BEGIN SELECT RAISE(ABORT,'blocked'); END;`); err != nil {
		t.Fatal(err)
	}
	check := func(count, gen int) {
		t.Helper()
		var n, g int
		if err := s.db.QueryRow(`SELECT count(*), (SELECT value FROM engine_state WHERE key='tasks_dirty_gen') FROM briefing_day_facts`).Scan(&n, &g); err != nil || n != count || g != gen {
			t.Fatalf("got count=%d gen=%d want %d %d err=%v", n, g, count, gen, err)
		}
	}
	batch := IngestBatch{Sessions: []SessionRow{session}}
	if err := s.IngestBatch(ctx, batch); err == nil {
		t.Fatal("ingest must roll back if invalidation fails")
	}
	check(4, 1)
	if _, err := s.db.Exec("DROP TRIGGER block_delete"); err != nil {
		t.Fatal(err)
	}
	if err := s.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	check(2, 2)
	var ids string
	if err := s.db.QueryRow("SELECT group_concat(id, ',' ORDER BY start_ms) FROM briefing_day_facts").Scan(&ids); err != nil || ids != "before,after" {
		t.Fatalf("%s %v", ids, err)
	}
	ts := int64(50)
	if err := s.IngestBatch(ctx, IngestBatch{Records: []RecordRow{{RecordID: "late", SessionID: "session", HostID: "local", Seq: 1, Kind: "message", Role: "user", Content: "hello", TS: &ts}}}); err != nil {
		t.Fatal(err)
	}
	check(1, 3)
	// The replacement snapshot ends at 40 and removes the late record at 50.
	if _, err := s.db.Exec("INSERT INTO briefing_day_facts VALUES ('late',50,60,'a',x'00')"); err != nil {
		t.Fatal(err)
	}
	batch.ReplaceSessionData = true
	if err := s.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	check(1, 4)
	if err := s.RestoreRoles(ctx, map[string]string{"session": "primary"}); err != nil {
		t.Fatal(err)
	}
	check(0, 5)
	if _, err := s.db.Exec("INSERT INTO briefing_day_facts VALUES ('before',1,19,'a',x'00')"); err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreRoles(ctx, map[string]string{"session": "primary"}); err != nil {
		t.Fatal(err)
	}
	check(1, 5)
	if err := s.SetTaskOverride(ctx, "activity", "task"); err != nil {
		t.Fatal(err)
	}
	check(0, 6)
}

func TestBriefingUsageRoundTrip(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "reports.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	row := BriefingRow{ID: "week", Kind: "weekly", GenerationStatus: "summarized", WorkCoverage: &WorkCoverage{Total: 700},
		Usage: &BriefingUsage{Calls: 4, TokenCalls: 3, CostCalls: 2, EstimatedCalls: 1,
			InputTokens: 3100000000, OutputTokens: 120, CacheReadTokens: 90, CacheWriteTokens: 20, CostUSD: 0.000035}}
	if err := s.UpsertBriefing(ctx, row); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetBriefing(ctx, row.ID)
	if err != nil || got == nil || got.Usage == nil || *got.Usage != *row.Usage || got.WorkCoverage == nil || *got.WorkCoverage != *row.WorkCoverage {
		t.Fatalf("reopened report %+v: %v", got, err)
	}
	for _, usage := range []*BriefingUsage{{}, nil} {
		row.Usage = usage
		if err := s.UpsertBriefing(ctx, row); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListReports(ctx, row.Kind, 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("list %+v: %v", rows, err)
		}
		raw, err := json.Marshal(rows[0])
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if v, exists := wire["usage"]; exists != (usage != nil) || exists && string(v) != `{"calls":0,"token_calls":0,"cost_calls":0,"estimated_calls":0,"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"cost_usd":0}` {
			t.Fatalf("unexpected usage %s", raw)
		}
	}
}
