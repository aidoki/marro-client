package ingest

import (
	"os"
	"path/filepath"
	"testing"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

func TestCodexCounterAppend(t *testing.T) {
	for _, mode := range []string{"local", "ssh"} {
		t.Run(mode, func(t *testing.T) { testCounterAppend(t, mode) })
	}
}
func testCounterAppend(t *testing.T, mode string) {
	ctx := t.Context()
	root := t.TempDir()
	db, e := index.OpenClient(filepath.Join(root, "test.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	c := NewCollector(db, nil)
	puller := NewSSHPuller(db, c, filepath.Join(root, "mirror"), shRunner{})
	target := RemoteTarget{HostID: "remote", SSHAlias: "test", Agents: map[string]string{"codex": root}}
	path := filepath.Join(root, "rollout-2026-12-24T10-00-00-11111111-1111-1111-1111-111111111111.jsonl")
	meta := `{"type":"session_meta","payload":{"id":"11111111-1111-1111-1111-111111111111","model":"m"}}`
	first := `{"type":"event_msg","timestamp":"2026-12-23T00:00:00Z","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":100}}}}`
	second := `{"type":"token_usage_record","timestamp":"2026-12-24T00:00:00Z","payload":{"response_id":"resp","usage":{"total_tokens":40},"thread_token_usage":{"total_tokens":140}}}`
	third := `{"type":"event_msg","timestamp":"2026-12-24T00:01:00Z","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":150}}}}`
	for i, l := range []string{meta + "\n" + first, second, second, third} {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(l + "\n")
		f.Close()
		var n int
		if mode == "ssh" {
			var stats IngestStats
			stats, err = puller.PullHost(ctx, target)
			n = stats.UsageEvents
		} else {
			_, _, n, err = c.IngestFile(ctx, "local", "codex", path, path)
		}
		if err != nil || n != []int{1, 1, 0, 1}[i] {
			t.Fatalf("step %d submitted %d usage rows, %v", i, n, err)
		}
		var sum int
		if err = db.DB().QueryRow("SELECT sum(total_tokens) FROM usage_events").Scan(&sum); err != nil || sum != []int{100, 140, 140, 150}[i] {
			t.Fatal(i, sum, err)
		}
	}
}

func TestCounterCachePrefixAndCommit(t *testing.T) {
	var cache counterCache
	cur := index.SourceCursor{SourcePath: "a", Inode: "1", ByteOffset: 200}
	base := new(adapters.CodexBaseline)
	for _, field := range []string{"offset", "tail", "inode", "path"} {
		cache.save("s", cur, "hash", base)
		next, tail := cur, "hash"
		switch field {
		case "offset":
			next.ByteOffset++
		case "tail":
			tail = "changed"
		case "inode":
			next.Inode = "2"
		case "path":
			next.SourcePath = "b"
		}
		if cache.take("s", &next, tail) != nil {
			t.Fatalf("reused after %s change", field)
		}
	}
	cache.save("s", cur, "hash", base)
	if cache.take("s", &cur, "hash") != base || cache.take("s", &cur, "hash") != nil {
		t.Fatal("uncommitted state reused")
	}
}
