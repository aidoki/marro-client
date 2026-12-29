package index

import (
	"path/filepath"
	"testing"
)

func TestLeanUsageConversion(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.db")
	dst := filepath.Join(dir, "lean.db")
	db, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	n := int64(11)
	batch := IngestBatch{Sessions: []SessionRow{{SessionID: "a", Agent: "codex", HostID: "local", NativeID: "a"}}}
	for _, id := range []string{"a:one", "a:=two", "other"} {
		batch.UsageEvents = append(batch.UsageEvents, UsageEventRow{UsageEventID: id, SessionID: "a", HostID: "local", Agent: "codex", TS: 1, DateLocal: "2026-12-01", TotalTokens: &n})
	}
	if err = db.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = BuildCompact(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	db, err = OpenClient(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(want int) {
		t.Helper()
		var sum int
		if err := db.DB().QueryRow("select sum(total_tokens) from usage_events where session_id='a'").Scan(&sum); err != nil || sum != want {
			t.Fatalf("sum %d expected %d: %v", sum, want, err)
		}
	}
	check(33)
	for _, event := range batch.UsageEvents {
		var ct int
		if err := db.DB().QueryRow("select count(*) from usage_events where usage_event_id=?", event.UsageEventID).Scan(&ct); err != nil || ct != 1 {
			t.Fatal("lost event", err)
		}
	}
	n = 17
	batch.UsageEvents = batch.UsageEvents[:1]
	batch.UsageEvents[0].DateLocal = "2026-12-02"
	if err = db.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	check(39)
	batch.ReplaceUsageFor = "a"
	if err = db.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	check(17)
}
