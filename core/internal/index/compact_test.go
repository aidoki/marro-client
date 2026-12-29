package index

import (
	"strings"
	"testing"
)

func TestCompactProjection(t *testing.T) {
	path := t.TempDir() + "/index.db"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	body := "private marker " + strings.Repeat("不应存储", 300)
	h := SessionRow{SessionID: "codex:abc", NativeID: "abc", HostID: "local", Agent: "codex", Title: "排查支付", Cwd: "/repo/pay"}
	r := RecordRow{RecordID: "codex:abc|codex:abc:trajectory:line:2", SessionID: h.SessionID, HostID: "local", Kind: "tool_result", Role: "tool", SourcePath: "/tmp/file", SourceCursor: "seq:0", Content: body, Overview: &OverviewFact{CallID: "abc"}}
	b := IngestBatch{Sessions: []SessionRow{h}, Records: []RecordRow{r}}
	if err = s.IngestBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err = s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.CompactRecords() || s.FullText() {
		t.Fatal("unexpected mode")
	}
	check := func(body string) {
		t.Helper()
		rr, err := s.ListSessionRecords(ctx, h.SessionID)
		if err != nil || len(rr) != 1 || !rr[0].MatchesContent(body) || rr[0].Content == body || rr[0].SourceCursor != "seq:0" || rr[0].SourcePath != r.SourcePath || rr[0].RecordID != r.RecordID {
			t.Fatalf("invalid projection %v", err)
		}
	}
	check(body)
	for _, q := range []string{"支付", "/repo/pay"} {
		hits, err := s.Search(ctx, SearchQuery{Query: q})
		if err != nil || len(hits) != 1 || hits[0].SessionID != h.SessionID {
			t.Fatal(q, err)
		}
	}
	if hits, err := s.Search(ctx, SearchQuery{Query: "private marker"}); err != nil || len(hits) > 0 {
		t.Fatal("unexpected body search", err)
	}
	if err := s.SetFullText(ctx, true); err != nil {
		t.Fatal(err)
	}
	b.Records[0].Content = "different body"
	if err = s.IngestBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	check("different body")
	for _, term := range []string{"different", "支付"} {
		if hits, err := s.Search(ctx, SearchQuery{Query: term}); err != nil || len(hits) != 1 {
			t.Fatal(term, err)
		}
	}
	if err := s.SetFullText(ctx, false); err != nil {
		t.Fatal(err)
	}
	if hits, err := s.Search(ctx, SearchQuery{Query: "different"}); err != nil || len(hits) != 0 {
		t.Fatal("disabled index", err)
	}
	b.ReplaceSessionData = true
	b.Records = nil
	if err = s.IngestBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	if rr, err := s.ListSessionRecords(ctx, h.SessionID); err != nil || len(rr) > 0 {
		t.Fatal("stale records", err)
	}
}
