package adapters

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLauncherNativeIDs(t *testing.T) {
	const id = "12345678-1234-7123-8123-123456789abc"
	for _, path := range []string{
		"rollout-2026-12-30T11-00-00-" + id + ".jsonl",
		"archived_sessions/rollout-2026-12-30T11-00-00-" + id + ".jsonl.zst",
		".orca/background-run-usage/codex/" + id + ".jsonl",
	} {
		if got := NativeIDFromPath("codex", path); got != id {
			t.Errorf("native ID for %s = %s", path, got)
		}
	}
}

func TestLauncherAdapterDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"MARRO_PI_HOME", "PI_CODING_AGENT_DIR", "MARRO_AGY_HOME", "ANTIGRAVITY_HOME"} {
		t.Setenv(key, "")
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	omp := filepath.Join(home, ".omp/agent/sessions/project")
	const parent = "2026-12-30T11-00-00-000Z_abcd"
	const user = `{"type":"message","id":"first","message":{"role":"user","content":"prompt"}}
`
	const header = `{"type":"title","title":"Initial","pad":"    "}
{"type":"session","id":"abcd","cwd":"/project"}
`
	write(filepath.Join(omp, parent+".jsonl"), header+user+`{"type":"title_change","title":"Updated"}
`)
	write(filepath.Join(omp, parent, "changes.jsonl"), header+user)
	write(filepath.Join(omp, parent, "Check.jsonl"), `{"type":"session","id":"beef"}
`+user)
	write(filepath.Join(omp, "2026-12-30T11-00-00-000Z_dead.jsonl"), `{"type":"session","id":"dead"}
`)
	pi := Pi{}
	list, err := pi.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("unexpected Pi list %v %v", list, err)
	}
	root, err := pi.Get("abcd")
	if err != nil || root.Title != "Updated" || len(root.Messages) != 1 {
		t.Fatalf("unexpected OMP parent %v %v", root, err)
	}
	child, err := pi.Get("beef")
	if err != nil || child.Structure.ParentSessionID == nil || *child.Structure.ParentSessionID != root.ID || child.Structure.IsSubagent == nil || !*child.Structure.IsSubagent {
		t.Fatalf("unexpected OMP worker %v %v", child, err)
	}
	normal := filepath.Join(home, ".pi/agent/sessions", parent+".jsonl")
	write(normal, header+user)
	list, err = pi.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("duplicated Pi list %v %v", list, err)
	}
	if s, err := pi.Get("abcd"); err != nil || s.SourcePath != normal {
		t.Fatalf("Pi native source %v %v", s, err)
	}
	logs := filepath.Join(home, ".orca/agy-sessions/run/brain/abc123/.system_generated/logs")
	const response = `{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":1,"content":"reply"}
`
	write(filepath.Join(logs, "transcript.jsonl"), response)
	full := filepath.Join(logs, "transcript_full.jsonl")
	write(full, response)
	agy := Agy{}
	if list, err := agy.List(); err != nil || len(list) != 1 || list[0].SourcePath != full {
		t.Fatalf("unexpected AGY list %v %v", list, err)
	}
	if s, err := agy.Get("abc123"); err != nil || s.SourcePath != full {
		t.Fatalf("unexpected AGY detail %v %v", s, err)
	}
}
