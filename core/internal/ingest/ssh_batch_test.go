package ingest_test

import (
	"context"
	"marro/core/internal/ingest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type countingShell struct{ batches, tails int }

func (s *countingShell) Run(ctx context.Context, alias, cmd string) ([]byte, error) {
	if strings.HasPrefix(cmd, "COPYFILE_DISABLE=1 tar ") {
		s.batches++
	}
	if strings.HasPrefix(cmd, "tail ") {
		s.tails++
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", cmd).Output()
}

func TestSSHProgressAndBatch(t *testing.T) {
	store, dir := openTestEnv(t)
	runner := &countingShell{}
	p := ingest.NewSSHPuller(store, ingest.NewCollector(store, nil), filepath.Join(dir, "mirror"), runner)
	target := ingest.RemoteTarget{HostID: "box", Label: "test", SSHAlias: "box", Agents: map[string]string{"claude": filepath.Join(dir, "some ' files")}}
	for _, id := range []string{"abc", "def", "ghi"} {
		mustWriteFile(t, filepath.Join(target.Agents["claude"], id+".jsonl"), `{"type":"user","uuid":"`+id+`","timestamp":"2026-11-21T10:00:00Z","message":{"role":"user","content":"hello"}}`+"\n")
	}
	ctx := context.Background()
	_, err := p.PullHost(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := store.ListHosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		if h.HostID == "box" && h.LastAttemptAt > 0 && h.LastSyncAt != nil && h.FilesScanned == 3 && h.RecordsAdded == 3 && runner.batches == 1 && runner.tails == 0 {
			return
		}
	}
	t.Fatalf("hosts %+v runner %+v", hosts, runner)
}
