package ingest_test

import (
	"context"
	"path/filepath"
	"testing"

	"marro/core/internal/ingest"
)

func TestPiIncrementalUsageAndReplay(t *testing.T) {
	store, dir := openTestEnv(t)
	root := filepath.Join(dir, "sessions")
	const id = "12345678-1234-7123-8123-123456789abc"
	path := filepath.Join(root, "--work--", "2026-11-25T09-17-30-000Z_"+id+".jsonl")
	const start = `{"type":"session","id":"` + id + `","cwd":"/work","timestamp":"2026-11-25T09:17:30Z"}
{"type":"message","id":"m1","timestamp":"2026-11-25T09:17:31Z","message":{"role":"user","content":"Test Pi"}}
`
	const reply = `{"type":"message","id":"m2","timestamp":"2026-11-25T09:17:32Z","message":{"role":"assistant","provider":"openai","model":"gpt-5","content":[{"type":"thinking","thinking":"plan"},{"type":"text","text":"done"}],"usage":{"input":10,"output":7,"reasoning":3,"cacheRead":20,"cacheWrite":2,"totalTokens":39,"cost":{"total":0.03}}}}
`
	ctx := context.Background()
	col := ingest.NewCollector(store, []ingest.SourceRoot{{HostID: "local", Agent: "pi", Root: root}})
	mustWriteFile(t, path, start)
	if stats, err := col.SyncAll(ctx); err != nil || stats.RecordsAdded != 1 {
		t.Fatalf("initial Pi ingest=%+v err=%v", stats, err)
	}
	mustWriteFile(t, path, start+reply)
	if _, n, u, err := col.IngestFile(ctx, "local", "pi", path, ""); err != nil || n != 2 || u != 1 {
		t.Fatalf("Pi append records=%d usage=%d err=%v", n, u, err)
	}
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			if _, _, _, err := col.IngestFileForce(ctx, "local", "pi", path, ""); err != nil {
				t.Fatal(err)
			}
		}
		s, err := store.GetSession(ctx, "pi:"+id)
		if err != nil || s == nil || s.Title != "Test Pi" || s.Cwd != "/work" || s.Model != "gpt-5" {
			t.Fatalf("Pi session %+v err=%v", s, err)
		}
		if countTable(t, store, "records") != 3 || countTable(t, store, "usage_events") != 1 {
			t.Fatal("unstable Pi record or usage identity")
		}
		var matches int
		err = store.DB().QueryRow(`SELECT count(*) FROM usage_events WHERE agent='pi' AND input_tokens=10 AND output_tokens=7 AND cache_read_tokens=20 AND cache_write_tokens=2 AND reasoning_tokens=3 AND recorded_cost=0.03 AND input_includes_cache=0 AND output_includes_reasoning=1`).Scan(&matches)
		if err != nil || matches != 1 {
			t.Fatalf("Pi usage matches=%d err=%v", matches, err)
		}
	}

	puller := ingest.NewSSHPuller(store, col, filepath.Join(dir, "mirror"), &fakeSSHRunner{rootDir: root})
	if _, err := puller.PullHost(ctx, ingest.RemoteTarget{
		HostID: "test", Label: "test", SSHAlias: "test", Agents: map[string]string{"pi": root},
	}); err != nil {
		t.Fatal(err)
	}
	remote, err := store.GetSession(ctx, "pi:host=test:"+id)
	if err != nil || remote == nil || remote.InputTokens == nil || *remote.InputTokens != 10 || countTable(t, store, "usage_events") != 2 {
		t.Fatalf("remote Pi session %+v err=%v", remote, err)
	}
}
