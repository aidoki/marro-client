package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type inventoryShell struct{ calls int }

func (r *inventoryShell) Run(ctx context.Context, alias, cmd string) ([]byte, error) {
	r.calls++
	return shRunner{}.Run(ctx, alias, cmd)
}

func TestSSHCombinedInventory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for _, path := range []string{
		"sessions/rollout-a.jsonl", "sessions/no.jsonl", "archived_sessions/rollout-a.jsonl.zst",
		"archived_sessions/rollout-b.jsonl.gz", "claude ' $/a b.jsonl", "agy/transcript.jsonl", "agy/skip.jsonl",
	} {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := RemoteTarget{Agents: map[string]string{
		"codex": "~/sessions", "claude": "~/claude ' $", "pi": "~/missing", "agy": "~/agy", "opencode": "~/db",
	}}
	for _, path := range []string{os.Getenv("PATH"), "/usr/bin:/bin"} {
		t.Setenv("PATH", path)
		runner := &inventoryShell{}
		p := NewSSHPuller(nil, nil, dir, runner)
		files, err := p.scanRoots(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		if runner.calls != 1 || len(files) != 4 || len(files["pi"]) != 0 {
			t.Fatalf("calls=%d files=%+v", runner.calls, files)
		}
		for agent, expected := range map[string][]string{
			"codex":  {"sessions/rollout-a.jsonl", "archived_sessions/rollout-b.jsonl.gz"},
			"claude": {"claude ' $/a b.jsonl"}, "agy": {"agy/transcript.jsonl"},
		} {
			if len(files[agent]) != len(expected) {
				t.Fatalf("%s: %+v", agent, files[agent])
			}
			for i, f := range files[agent] {
				name := filepath.Join(dir, expected[i])
				info, err := os.Stat(name)
				if err != nil || f.Path != name || f.Size != 3 || f.MtimeNs != info.ModTime().UnixNano() {
					t.Fatalf("%s: %+v stat=%+v err=%v", agent, f, info, err)
				}
			}
		}
	}
}

func TestSSHCombinedInventoryIncomplete(t *testing.T) {
	p := NewSSHPuller(nil, nil, "", badWireRunner{})
	files, err := p.scanRoots(context.Background(), RemoteTarget{Agents: map[string]string{"pi": "~/pi", "claude": "~/claude"}})
	if err == nil || files != nil {
		t.Fatalf("accepted incomplete inventory: %+v", files)
	}
}

func TestSSHAgyDefaultRootScansSecondaryAndT3(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	paths := []string{
		".gemini/antigravity-cli/brain/a/.system_generated/logs/transcript.jsonl",
		".gemini/antigravity/brain/b/.system_generated/logs/transcript.jsonl",
		".t3/userdata/providers/antigravity/hash1/antigravity-acp/brain/c/.system_generated/logs/transcript.jsonl",
	}
	for _, rel := range paths {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := &inventoryShell{}
	p := NewSSHPuller(nil, nil, dir, runner)
	files, err := p.scanRoots(context.Background(), RemoteTarget{Agents: map[string]string{
		"agy": "~/.gemini/antigravity-cli",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(files["agy"]) != len(paths) {
		t.Fatalf("got %d agy files (%+v), want %d", len(files["agy"]), files["agy"], len(paths))
	}
}

func (p *SSHPuller) listRemoteFiles(ctx context.Context, sshAlias, agent, remoteRoot string) ([]RemoteFileStat, error) {
	inventory, err := p.scanRoots(ctx, RemoteTarget{SSHAlias: sshAlias, Agents: map[string]string{agent: remoteRoot}})
	return inventory[agent], err
}
