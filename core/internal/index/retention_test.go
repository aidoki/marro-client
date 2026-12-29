package index

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRetentionModesAndReplay(t *testing.T) {
	ctx := t.Context()
	db, err := OpenClient(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ts := now.AddDate(0, 0, -60).UnixMilli()
	n := int64(11)
	b := IngestBatch{Sessions: []SessionRow{{SessionID: "codex:a", Agent: "codex", NativeID: "a", HostID: "local", SourcePath: "/a", UpdatedAt: ts}},
		Records: []RecordRow{{SessionID: "codex:a", HostID: "local", SourcePath: "/a", RecordID: "codex:a|one", Kind: "message", Role: "user", Content: "test", TS: &ts}}}
	for _, id := range []string{"one", "two"} {
		b.UsageEvents = append(b.UsageEvents, UsageEventRow{UsageEventID: "codex:a:" + id, SessionID: "codex:a", HostID: "local", Agent: "codex", TS: ts, DateLocal: "2026-10-25", TotalTokens: &n})
	}
	must(db.IngestBatch(ctx, b))
	check := func(events, records int) {
		t.Helper()
		var rows, total, count, r int
		must(db.db.QueryRow("select count(*),sum(total_tokens),sum("+eventCountSQL+"),(select count(*) from records) from usage_events").Scan(&rows, &total, &count, &r))
		if rows != events || total != 22 || count != 2 || r != records {
			t.Fatalf("rows=%d total=%d count=%d records=%d", rows, total, count, r)
		}
	}
	if db.Retention(ctx) != "standard" {
		t.Fatal("default")
	}
	must(db.Maintain(ctx, now, nil))
	check(2, 1)
	must(db.SetRetention(ctx, "full"))
	must(db.Maintain(ctx, now.AddDate(1, 0, 0), nil))
	check(2, 1)
	must(db.SetRetention(ctx, "light"))
	must(db.Maintain(ctx, now, func() bool { return false }))
	check(2, 1)
	must(db.Maintain(ctx, now, nil))
	check(1, 0)
	must(db.Maintain(ctx, now.AddDate(0, 0, 1), nil))
	check(1, 0)
	checks, err := db.Checks(ctx, "codex:a")
	must(err)
	if len(checks) != 17 || [16]byte(checks[1:]) != CheckRecord(b.Records[0]) {
		t.Fatal("checksum")
	}
	if err = db.IngestBatch(ctx, b); err == nil {
		t.Fatal("accepted partial replay")
	}
	check(1, 0)
	b.ReplaceUsageFor = "codex:a"
	must(db.IngestBatch(ctx, b))
	must(db.IngestBatch(ctx, b))
	check(2, 1)
}

func TestRetentionProtectsRecentAndRollsBack(t *testing.T) {
	ctx := t.Context()
	db, err := OpenClient(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	old, recent := now.AddDate(0, 0, -20).UnixMilli(), now.UnixMilli()
	for _, id := range []string{"eligible", "active", "moved", "newUsage"} {
		ts := old
		if id == "active" {
			ts = recent
		}
		path := "/a"
		if id == "moved" {
			path = "/b"
		}
		b := IngestBatch{Sessions: []SessionRow{{SessionID: id, HostID: "local", Agent: "codex", NativeID: id, UpdatedAt: old, SourcePath: "/a"}},
			Records: []RecordRow{{SessionID: id, HostID: "local", RecordID: id + "|one", SourcePath: path, Kind: "message", Role: "user", TS: &ts}}}
		if id == "newUsage" {
			b.UsageEvents = []UsageEventRow{{SessionID: id, UsageEventID: id + ":one", HostID: "local", Agent: "codex", TS: recent, DateLocal: now.Format(time.DateOnly)}}
		}
		if err = db.IngestBatch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := now.AddDate(0, 0, -7).UnixMilli()
	if _, err = db.db.Exec("CREATE TRIGGER fail_purge BEFORE DELETE ON record_facts BEGIN SELECT RAISE(ABORT,'stop'); END"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.retentionBatch(ctx, cutoff, 0, true); err == nil {
		t.Fatal("expected rollback")
	}
	if checks, err := db.Checks(ctx, "eligible"); err != nil || checks != nil {
		t.Fatal("partial purge", err)
	}
	if _, err = db.db.Exec("DROP TRIGGER fail_purge"); err != nil {
		t.Fatal(err)
	}
	if n, _, err := db.retentionBatch(ctx, cutoff, 0, true); err != nil || n != 1 {
		t.Fatal("pressure candidates", n, err)
	}
	if checks, err := db.Checks(ctx, "eligible"); err != nil || len(checks) != 17 {
		t.Fatal("expected one retained record", err)
	}
}
