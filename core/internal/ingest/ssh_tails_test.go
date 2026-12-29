package ingest_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/ingest"
)

type tailRunner struct {
	truncate         bool
	batches, singles int
}

func (r *tailRunner) Run(ctx context.Context, _ string, cmd string) ([]byte, error) {
	body, err := exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
	if strings.Contains(cmd, " | head -c ") {
		r.batches++
		if r.truncate && len(body) > 0 {
			body = body[:len(body)-1]
		}
	} else if strings.HasPrefix(cmd, "tail ") {
		r.singles++
	}
	return body, err
}

func TestSSHBatchAppend(t *testing.T) {
	for _, mode := range []string{"append", "short batch", "overlap mismatch"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			store, dir := openTestEnv(t)
			r := &tailRunner{truncate: mode == "short batch"}
			p := ingest.NewSSHPuller(store, ingest.NewCollector(store, nil), filepath.Join(dir, "mirror"), r)
			root := filepath.Join(dir, "with ' quotes")
			target := ingest.RemoteTarget{HostID: "box", Label: "box", SSHAlias: "box", Agents: map[string]string{"claude": root}}
			line := func(id, content string) string {
				return `{"type":"user","uuid":"` + id + `","timestamp":"2026-11-21T10:00:00Z","message":{"role":"user","content":"` + content + `"}}` + "\n"
			}
			for round := 0; round < 2; round++ {
				for _, id := range []string{"abc", "def", "ghi"} {
					path := filepath.Join(root, id+".jsonl")
					first := strings.Repeat(id, 300)
					if mode == "overlap mismatch" && round == 1 && id == "abc" {
						first = strings.Repeat("zzz", 300)
					}
					data := line(id, first)
					if round == 1 {
						data += line(id+"2", id+" delta")
					}
					mustWriteFile(t, path, data)
					stamp := time.Unix(1700000000+int64(round), 1234)
					if err := os.Chtimes(path, stamp, stamp); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := p.PullHost(ctx, target); err != nil {
					t.Fatal(err)
				}
				if round == 0 {
					r.singles = 0
				}
			}
			expected := map[string]int{"append": 0, "short batch": 3, "overlap mismatch": 1}[mode]
			if r.batches != 1 || r.singles != expected {
				t.Fatalf("batch reads %d single reads %d want 1 and %d", r.batches, r.singles, expected)
			}
			if n := countTable(t, store, "records"); n != 6 {
				t.Fatalf("got %d records", n)
			}
			var count int
			if err := store.DB().QueryRow("SELECT count(*) FROM records WHERE content IN ('abc delta','def delta','ghi delta')").Scan(&count); err != nil || count != 3 {
				t.Fatalf("deltas %d err %v", count, err)
			}
		})
	}
}
