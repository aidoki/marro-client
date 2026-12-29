package index

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
)

func TestExportPeerSessionChanges(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	root := map[string]string{"codex": "/test/sessions"}
	read := func(prev PeerPage) PeerPage {
		t.Helper()
		p, err := db.ExportPeer(ctx, root, prev.Epoch, prev.Next)
		if err != nil {
			t.Fatal(err)
		}
		if p.Epoch == "" {
			t.Fatal("no epoch")
		}
		return p
	}
	sql := func(query string) {
		t.Helper()
		if _, err := db.DB().Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	// Simulate a pre-upgrade index with a mix of local, alternate and remote sources.
	sql("DROP TRIGGER peer_insert;DROP TRIGGER peer_update;DROP TRIGGER peer_delete;DROP TABLE peer_changes;DROP TABLE peer_identity")
	session := SessionRow{HostID: "local", SessionID: "s", NativeID: "n", Agent: "codex", SourcePath: "/test/archived_sessions/f"}
	u := int64(8)
	flag := true
	batch := IngestBatch{
		Sessions: []SessionRow{session,
			{HostID: "remote", SessionID: "a", Agent: "codex", SourcePath: "/test/sessions/a"},
			{HostID: "local", SessionID: "b", Agent: "codex", SourcePath: "/test/sessions2/b"},
			{HostID: "local", SessionID: "c", Agent: "claude", SourcePath: "/test/sessions/c"},
		},
		Records:     []RecordRow{{RecordID: "r", SessionID: "s", HostID: "local", Kind: "tool_call", Content: "payload", Overview: &OverviewFact{Command: "git"}}},
		UsageEvents: []UsageEventRow{{UsageEventID: "u", SessionID: "s", HostID: "local", Agent: "codex", DateLocal: "2026-02-01", TotalTokens: &u, InputIncludesCache: &flag}},
		Edges:       []SessionEdgeRow{{EvidenceID: "local:e", FromSessionID: "s", ToSessionID: "t"}},
	}
	if err = db.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p := read(PeerPage{})
	if len(p.Items) != 1 || p.More || p.Next == 0 {
		t.Fatalf("initial %+v", p)
	}
	item := p.Items[0]
	if item.Session.SessionID != "s" || len(item.Records) != 1 || item.Records[0].Content != "payload" || len(item.Edges) != 1 || len(item.Usage) != 1 || *item.Usage[0].TotalTokens != 8 || !*item.Usage[0].InputIncludesCache || item.Overview["r"].Command != "git" {
		t.Fatalf("initial facts %+v", item)
	}
	if q := read(p); q.Next != p.Next || len(q.Items) != 0 {
		t.Fatalf("repeat %+v", q)
	}
	sql("BEGIN;DELETE FROM sessions WHERE session_id='s';ROLLBACK")
	if q := read(p); q.Next != p.Next {
		t.Fatalf("rollback %+v", q)
	}
	if err = db.IngestBatch(ctx, IngestBatch{ReplaceUsageFor: "s"}); err != nil {
		t.Fatal(err)
	}
	q := read(p)
	if q.Next <= p.Next || len(q.Items) != 1 || len(q.Items[0].Usage) != 0 {
		t.Fatalf("replay %+v", q)
	}
	sql("DELETE FROM sessions WHERE session_id='s'")
	gone := read(q)
	if len(gone.Items) != 1 || !gone.Items[0].Deleted || gone.Items[0].Session.NativeID != "n" || len(gone.Items[0].Records) > 0 {
		t.Fatalf("delete %+v", gone)
	}
	if err = db.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{session}}); err != nil {
		t.Fatal(err)
	}
	back := read(gone)
	if len(back.Items) != 1 || back.Items[0].Deleted || back.Next <= gone.Next {
		t.Fatalf("back %+v", back)
	}
	back.Epoch = "previous"
	if len(read(back).Items) != 1 {
		t.Fatal("epoch mismatch should start over")
	}
}

func TestExportPeerPaging(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	var batch IngestBatch
	for i := 0; i < 70; i++ {
		id := fmt.Sprint(i)
		batch.Sessions = append(batch.Sessions, SessionRow{HostID: "local", Agent: "opencode", SessionID: id, NativeID: id, SourcePath: "/db"})
	}
	if err = s.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	p, err := s.ExportPeer(ctx, map[string]string{"opencode": "/db2"}, "", 0)
	if err != nil || len(p.Items) != 0 {
		t.Fatalf("other db %+v %v", p, err)
	}
	roots := map[string]string{"opencode": "/db"}
	first, err := s.ExportPeer(ctx, roots, p.Epoch, p.Next)
	if err != nil || first.Epoch == p.Epoch || !first.More || len(first.Items) != 64 {
		t.Fatalf("first %d %v", len(first.Items), err)
	}
	next, err := s.ExportPeer(ctx, roots, first.Epoch, first.Next)
	if err != nil || next.More || len(next.Items) != 6 || next.Next <= first.Next {
		t.Fatalf("second %d %v", len(next.Items), err)
	}
}

func TestExportPeerDiscoveredRootsAndLimits(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	var batch IngestBatch
	for i, path := range []string{"/cli/a", "/legacy/brain/b", "/legacy2/c", "/cli/d"} {
		host := "local"
		if i == 3 {
			host = "other"
		}
		id := fmt.Sprint(i)
		batch.Sessions = append(batch.Sessions, SessionRow{HostID: host, Agent: "agy", SessionID: id, NativeID: id, SourcePath: path})
	}
	if err := db.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	cli, err := db.ExportPeer(ctx, map[string]string{"agy": "/cli"}, "", 0)
	if err != nil || len(cli.Items) != 1 || cli.Items[0].Session.NativeID != "0" {
		t.Fatalf("explicit %+v %v", cli, err)
	}
	roots := PeerSources{"agy": {"/cli", "/legacy"}}
	first, err := db.ExportPeerPage(ctx, roots, cli.Epoch, cli.Next, 1)
	if err != nil || first.Epoch == cli.Epoch || len(first.Items) != 1 || !first.More || first.Items[0].Session.NativeID != "0" {
		t.Fatalf("first %+v %v", first, err)
	}
	reordered := PeerSources{"agy": {"/legacy/", "/cli", "/legacy"}}
	next, err := db.ExportPeerPage(ctx, reordered, first.Epoch, first.Next, 8)
	if err != nil || next.Epoch != first.Epoch || len(next.Items) != 1 || next.More || next.Items[0].Session.NativeID != "1" {
		t.Fatalf("next %+v %v", next, err)
	}
	for _, n := range []int{0, 65} {
		if _, err := db.ExportPeerPage(ctx, roots, "", 0, n); err == nil {
			t.Fatalf("accepted limit %d", n)
		}
	}
}

func TestExportPeerSingleRootEpochCompatibility(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var identity string
	if err := db.DB().QueryRow("SELECT epoch FROM peer_identity").Scan(&identity); err != nil {
		t.Fatal(err)
	}
	old := sha256.Sum256([]byte(`{"agy":"/cli","codex":"/code/sessions"}` + identity))
	epoch := fmt.Sprintf("%x", old[:16])
	roots := PeerSources{"agy": {"/cli"}, "codex": {"/code/sessions", "/code/archived_sessions"}}
	p, err := db.ExportPeerPage(t.Context(), roots, epoch, 42, 8)
	if err != nil || p.Epoch != epoch || p.Next != 42 {
		t.Fatalf("unnecessary reset %+v %v", p, err)
	}
}

func TestPeerTransferRetention(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.DB().Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1005)
 INSERT INTO peer_transfers(host_id,started_ms,elapsed_ms,bytes,attempt,page_limit,after_revision,sessions,result)
 SELECT 'test',i,100,10000,1,32,0,1,'ok' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	var count, first, last int
	if err = db.DB().QueryRow("SELECT count(*),min(started_ms),max(started_ms) FROM peer_transfers").Scan(&count, &first, &last); err != nil || count != 1000 || first != 6 || last != 1005 {
		t.Fatalf("retained %d (%d-%d), err=%v", count, first, last, err)
	}
}
