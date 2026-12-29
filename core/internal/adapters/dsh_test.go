package adapters

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestDSHReadsLatestConcatenatedFramesWithoutReplayData(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project", "native~003Aone")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	header := []byte(`{"type":"session","version":4,"id":"native:one","isSeeded":false,"createdAt":1700000000000,"delegationDepth":0}` + "\n")
	events := []byte(`{"type":"session/title","seq":0,"time":1700000000100,"data":{"title":"Review"}}` + "\n" +
		`{"type":"user/message","surfaceOp":"append","seq":1,"time":1700000000200,"data":{"role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"Read the proposal."}]}}` + "\n" +
		`{"type":"assistant/message","surfaceOp":{"op":"replace"},"seq":2,"time":1700000000300,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"private model replay"}]}}}` + "\n" +
		`{"type":"assistant/message","surfaceOp":"append","seq":3,"time":1700000000400,"data":{"message":{"role":"assistant","content":[{"type":"text","text":"Ready."}]},"usage":{"inputTokens":14,"outputTokens":2}}}` + "\n")
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	compressed := bytes.Join([][]byte{encoder.EncodeAll(header, nil), encoder.EncodeAll(events, nil)}, nil)
	if err := os.WriteFile(filepath.Join(dir, "session.v3.jsonl"), []byte("earlier format"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.v4.jsonl.zstd"), compressed, 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := DSH{Root: root}
	rows, err := adapter.List()
	if err != nil || len(rows) != 1 || rows[0].Title != "Review" || rows[0].Structure.Role() != "primary" {
		t.Fatalf("unexpected DSH summaries: %+v, %v", rows, err)
	}
	session, err := adapter.Get("native:one")
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "Read the proposal." ||
		session.Messages[1].Content != "Ready." {
		t.Fatalf("unexpected DSH messages: %+v", session.Messages)
	}
	if usage := session.Records[1].Usage; usage == nil || usage.InputTokens == nil || *usage.InputTokens != 14 {
		t.Fatalf("missing DSH usage: %+v", session.Records)
	}
	if usage := ReadTokenUsage("dsh", rows[0].SourcePath, "native:one"); usage.Status != "recorded" || usage.TotalTokens == nil || *usage.TotalTokens != 16 {
		t.Fatalf("unexpected DSH summary usage: %+v", usage)
	}
	if len(adapter.SourceFiles("native:one")) != 0 {
		t.Fatal("DSH sources must not be exposed to file mutations")
	}
}

func TestDSHUsageSummary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project", "s")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"type":"session","version":4,"id":"s","isSeeded":true,"createdAt":1700000000000}
{"type":"assistant/message","surfaceOp":"append","seq":0,"time":1700000000000,"data":{"usage":{"totalTokens":900}}}
{"type":"session/end-seed","seq":1,"time":1700000000000,"data":{"inherited":true}}
{"type":"request/header","seq":2,"time":1700000000000,"data":{"header":{"config":{"provider":"deepseek","model":"a"}}}}
{"type":"assistant/message","surfaceOp":"append","seq":3,"time":1700000000000,"data":{"usage":{"inputTokens":20,"outputTokens":4,"cacheReadTokens":6,"totalTokens":30}}}
{"type":"assistant/message","surfaceOp":{"op":"replace"},"seq":4,"time":1700000000000,"data":{"usage":{"totalTokens":30}}}
{"type":"model/selection","seq":5,"time":1700086400000,"data":{"provider":"deepseek","model":"b"}}
{"type":"assistant/message","surfaceOp":"append","seq":6,"time":1700086400000,"data":{"usage":{"inputTokens":10,"outputTokens":5,"cacheWriteTokens":2}}}
`)
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	for name, contents := range map[string][]byte{"session.v4.jsonl": raw, "session.v4.jsonl.zstd": enc.EncodeAll(raw, nil)} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, contents, 0600); err != nil {
			t.Fatal(err)
		}
		u := ReadTokenUsage("dsh", path, "s")
		if u.TotalTokens == nil || *u.TotalTokens != 47 || u.RecordCount != 2 || len(u.Daily) != 2 {
			t.Fatalf("%s: unexpected usage %+v", name, u)
		}
		g := ReadPricedUsage("dsh", path, "s")
		if len(g) != 2 || g[0].Provider == nil || *g[0].Provider != "deepseek" || g[0].Model == nil || *g[0].Model != "a" || g[1].Model == nil || *g[1].Model != "b" || g[1].TotalTokens == nil || *g[1].TotalTokens != 17 {
			t.Fatalf("unexpected pricing groups %+v", g)
		}
		if other := ReadTokenUsage("dsh", path, "other"); other.Status != "unavailable" {
			t.Fatalf("unexpected usage for another session %+v", other)
		}
	}
}
