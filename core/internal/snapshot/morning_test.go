package snapshot

import (
	"testing"
	"time"

	"marro/core/internal/index"
)

func TestMorningBadgeTracksCurrentReportVersion(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBuilder(s, "")
	now := time.Now().UnixMilli()
	row := index.BriefingRow{ID: "morning", Kind: "morning", WindowEnd: now, UpdatedAt: now, GenerationStatus: "summarized"}
	check := func(want bool) {
		t.Helper()
		if err := s.UpsertBriefing(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		snap, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if snap.UnreadMorning != want || (want && (snap.LatestBriefID != row.ID || snap.LatestBriefUpdatedAt != row.UpdatedAt)) {
			t.Fatalf("badge %t, report %q updated %d", snap.UnreadMorning, snap.LatestBriefID, snap.LatestBriefUpdatedAt)
		}
	}
	check(true)
	row.UpdatedAt++
	check(true)
	row.WindowEnd = time.Now().AddDate(0, 0, -1).UnixMilli()
	check(false)
	row.WindowEnd = now
	row.GenerationStatus = "failed"
	check(false)
}

func TestReportNotices(t *testing.T) {
	s, err := index.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, status := range []string{"summarized", "empty", "failed", "structured", "local"} {
		row := index.BriefingRow{ID: status, Kind: "daily", WindowEnd: int64(i + 1), GenerationStatus: status, UpdatedAt: 123}
		if err := s.UpsertBriefing(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := NewBuilder(s, "").Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.CompletedReports) != 1 || snap.CompletedReports[0] != (ReportNotice{"summarized", "daily", 123}) || snap.UnreadMorning {
		t.Fatal(snap.CompletedReports)
	}
}
