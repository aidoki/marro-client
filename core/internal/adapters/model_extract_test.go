package adapters

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeJSONLLines(t *testing.T, path string, rows []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexListAndGetExtractModel(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MARRO_CODEX_HOME", root)

	native1 := "019dab12-1111-2222-3333-444455556666"
	path1 := filepath.Join(root, "2026", "12", "01", "rollout-2026-12-01T01-00-00-"+native1+".jsonl")
	writeJSONLLines(t, path1, []map[string]any{
		{"timestamp": "2026-12-01T01:00:00Z", "type": "session_meta", "payload": map[string]any{
			"id": native1, "cwd": "/work/codex-one", "model_provider": "openai",
		}},
		{"timestamp": "2026-12-01T01:00:01Z", "type": "turn_context", "payload": map[string]any{
			"model": "gpt-5.4", "turn_id": "turn-1",
		}},
		{"timestamp": "2026-12-01T01:00:02Z", "type": "response_item", "payload": map[string]any{
			"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "hello"}},
		}},
	})

	native2 := "019dab12-7777-8888-9999-aaaabbbbcccc"
	path2 := filepath.Join(root, "2026", "12", "01", "rollout-2026-12-01T02-00-00-"+native2+".jsonl")
	writeJSONLLines(t, path2, []map[string]any{
		{"timestamp": "2026-12-01T02:00:00Z", "type": "session_meta", "payload": map[string]any{
			"id": native2, "cwd": "/work/codex-two", "model_provider": "openai",
		}},
		{"timestamp": "2026-12-01T02:00:01Z", "type": "turn_context", "payload": map[string]any{
			"collaboration_mode": map[string]any{"settings": map[string]any{"model": "gpt-5.3-codex"}},
		}},
	})

	rows, err := (Codex{}).List()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Summary{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if s := byID[MakeID("codex", native1)]; s.Model == nil || *s.Model != "gpt-5.4" {
		t.Fatalf("expected codex List model gpt-5.4, got %+v", s.Model)
	}
	if s := byID[MakeID("codex", native2)]; s.Model == nil || *s.Model != "gpt-5.3-codex" {
		t.Fatalf("expected codex List nested model gpt-5.3-codex, got %+v", s.Model)
	}
	got, err := (Codex{}).Get(native2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model == nil || *got.Model != "gpt-5.3-codex" {
		t.Fatalf("expected codex Get nested model gpt-5.3-codex, got %+v", got.Model)
	}
}

func TestPiListAndGetExtractModel(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MARRO_PI_HOME", root)

	native1 := "11111111-2222-3333-4444-555555556666"
	path1 := filepath.Join(root, "2026-12-01T01-00-00Z_"+native1+".jsonl")
	writeJSONLLines(t, path1, []map[string]any{
		{"type": "session", "id": native1, "cwd": "/work/pi-one", "timestamp": "2026-12-01T01:00:00Z"},
		{"type": "model_change", "provider": "anthropic", "modelId": "claude-sonnet-4-5"},
		{"type": "message", "id": "m1", "message": map[string]any{"role": "user", "content": "hi"}},
	})

	native2 := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	path2 := filepath.Join(root, "2026-12-01T02-00-00Z_"+native2+".jsonl")
	writeJSONLLines(t, path2, []map[string]any{
		{"type": "session", "id": native2, "cwd": "/work/pi-two", "timestamp": "2026-12-01T02:00:00Z"},
		{"type": "message", "id": "m2", "message": map[string]any{
			"role": "assistant", "provider": "openai", "model": "gpt-5.4", "content": "done",
		}},
	})

	rows, err := (Pi{}).List()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Summary{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if s := byID[MakeID("pi", native1)]; s.Model == nil || *s.Model != "claude-sonnet-4-5" || s.Provider == nil || *s.Provider != "anthropic" {
		t.Fatalf("expected pi model_change model/provider, got model=%v provider=%v", s.Model, s.Provider)
	}
	if s := byID[MakeID("pi", native2)]; s.Model == nil || *s.Model != "gpt-5.4" || s.Provider == nil || *s.Provider != "openai" {
		t.Fatalf("expected pi message model/provider, got model=%v provider=%v", s.Model, s.Provider)
	}
	got, err := (Pi{}).Get(native2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model == nil || *got.Model != "gpt-5.4" || got.Provider == nil || *got.Provider != "openai" {
		t.Fatalf("expected pi Get message model/provider, got model=%v provider=%v", got.Model, got.Provider)
	}
}

func TestClaudeListAndGetExtractModelSkippingSynthetic(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MARRO_CLAUDE_HOME", root)

	native := "5f0c9a52-1111-4222-8333-944445555666"
	path := filepath.Join(root, "-work-claude", native+".jsonl")
	writeJSONLLines(t, path, []map[string]any{
		{"type": "user", "sessionId": native, "cwd": "/work/claude", "uuid": "u1",
			"message": map[string]any{"role": "user", "content": "hello"}},
		{"type": "assistant", "sessionId": native, "cwd": "/work/claude", "uuid": "a1",
			"message": map[string]any{"role": "assistant", "model": "claude-opus-4-6", "content": "world"}},
		{"type": "assistant", "sessionId": native, "cwd": "/work/claude", "uuid": "a2",
			"message": map[string]any{"role": "assistant", "model": "<synthetic>", "content": "interrupted"}},
	})

	rows, err := (Claude{}).List()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Model == nil || *rows[0].Model != "claude-opus-4-6" {
		t.Fatalf("expected claude List model claude-opus-4-6, got %+v", rows)
	}
	got, err := (Claude{}).Get(native)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model == nil || *got.Model != "claude-opus-4-6" {
		t.Fatalf("expected claude Get model claude-opus-4-6, got %+v", got.Model)
	}
}
