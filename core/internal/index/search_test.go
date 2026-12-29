package index

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestSearchFiltersBeforeLimitAndGroupsBySession(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	latest := int64(100)
	text := strings.Repeat("前文", 100) + "支付超时 TEST.go" + strings.Repeat("后文", 100)
	batch := IngestBatch{
		Sessions: []SessionRow{
			{SessionID: "pi:host=test:1", HostID: "test", Agent: "pi", NativeID: "1", Title: "First"},
			{SessionID: "claude:2", HostID: "local", Agent: "claude", NativeID: "2", Title: "Second"},
		},
		Records: []RecordRow{{SessionID: "pi:host=test:1", HostID: "test", RecordID: "first", Content: text, TS: &latest}},
	}
	for i := 0; i < 2001; i++ {
		ts := int64(i)
		batch.Records = append(batch.Records, RecordRow{SessionID: "claude:2", HostID: "local", RecordID: fmt.Sprint(i), Seq: i, Content: "支付超时 test.go", TS: &ts})
	}
	if err := s.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, SearchQuery{Query: "支付超时", HostID: "test", Agent: "pi", Limit: 1})
	if err != nil || len(hits) != 1 || hits[0].Content != text {
		t.Fatalf("filtered record search: %v %d", err, len(hits))
	}
	hits, err = s.Search(ctx, SearchQuery{Query: "支付超时 test.go", GroupSessions: true, Limit: 2})
	if err != nil || len(hits) != 2 || hits[0].RecordID != "2000" || hits[1].NativeID != "1" || hits[1].RecordID != "first" || !strings.Contains(hits[1].Content, "支付超时 TEST.go") || len([]rune(hits[1].Content)) > 182 {
		t.Fatalf("session search: %v %+v", err, hits)
	}
}

func TestMetadataSearchReturnsNativeIdentityWithoutTranscriptPath(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	row := SessionRow{SessionID: "codex:host=mac:abc", NativeID: "abc", HostID: "mac", Agent: "codex", Title: "Review", Cwd: "/project/src", RepoRoot: "/project", SourcePath: "/logs/rollout.jsonl"}
	if err := s.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{row}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.metadataSearch(ctx, SearchQuery{Query: "ABC", GroupSessions: true})
	if err != nil || len(hits) != 1 {
		t.Fatalf("search: %v %+v", err, hits)
	}
	h := hits[0]
	if h.SessionID != row.SessionID || h.NativeID != row.NativeID || h.Title != row.Title || h.Cwd != row.Cwd || h.RepoRoot != row.RepoRoot || h.Content != "" || h.FilePath != "" {
		t.Fatalf("unexpected metadata: %+v", h)
	}
}
