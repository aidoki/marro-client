package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"strings"
	"testing"
	"time"
)

func TestOpenCodeCLIRequiresCompleteIsolatedReply(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		mode    string
		want    string
	}{
		{name: "V1", version: "1.19.3", mode: "ok"},
		{name: "V2", version: "opencode v2.1.1", mode: "ok"},
		{name: "V2 export mismatch", version: "opencode v2.1.1", mode: "mismatch", want: "llm.parse"},
		{name: "V2 missing guard", version: "opencode v2.1.1", mode: "no-guard", want: "llm.not_configured"},
		{name: "V1 incomplete", version: "1.19.3", mode: "truncated", want: "llm.parse"},
		{name: "V1 tool event", version: "1.19.3", mode: "tool", want: "llm.unsupported_tool_call"},
		{name: "unknown protocol", version: "2.2.0", mode: "ok", want: "llm.not_configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("USERPROFILE", dir)
			for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT"} {
				t.Setenv(key, "")
			}
			t.Setenv("TEST_OPENCODE_VERSION", tc.version)
			t.Setenv("TEST_OPENCODE_MODE", tc.mode)
			t.Setenv("TEST_OPENCODE_RUN_MARKER", filepath.Join(dir, "run-marker"))
			t.Setenv("OPENCODE_DB", filepath.Join(dir, "private.db"))
			fixture := filepath.Join(dir, "opencode")
			if err := os.WriteFile(fixture, []byte(openCodeCLIFixture), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			p := Provider{executable: fixture, Model: "synthetic/model"}
			var emitted []Event
			prompt := agentPrompt([]Message{{Role: "user", Content: "synthetic source"}})
			got, err := p.runOpenCode(ctx, prompt, func(event Event) {
				emitted = append(emitted, event)
			})
			if tc.want != "" {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != tc.want || got.Text != "" {
					t.Fatalf("completion = %+v, error = %v, want %s", got, err, tc.want)
				}
				if tc.want == "llm.not_configured" && !openCodeMissing(os.Getenv("TEST_OPENCODE_RUN_MARKER")) {
					t.Fatal("model execution began despite a rejected protocol")
				}
				return
			}
			if err != nil || got.Text != "Result" || got.Model != "synthetic/model" {
				t.Fatalf("completion = %+v, error = %v", got, err)
			}
			if len(emitted) != 2 || emitted[0].Kind != "reasoning_delta" || emitted[0].Text != "Think" || emitted[1].Kind != "text_delta" {
				t.Fatalf("unexpected stream events: %+v", emitted)
			}
			want := 8
			if strings.Contains(tc.version, "2.1.") {
				want = 26
			}
			if got.Usage["total_tokens"] != want {
				t.Fatalf("total tokens = %v, want %d", got.Usage, want)
			}
			run, err := os.ReadFile(os.Getenv("TEST_OPENCODE_RUN_MARKER"))
			if err != nil || !openCodeMissing(string(run)) {
				t.Fatal("the isolated run profile was not cleaned up")
			}
		})
	}
}

func TestOpenCodeProfileKeepsModelConfigurationAndIsolatesRuntime(t *testing.T) {
	root, run := t.TempDir(), t.TempDir()
	original := map[string]string{
		"HOME": root, "USERPROFILE": root, "OPENCODE_CONFIG_DIR": root,
		"OPENCODE_DB": filepath.Join(root, "unread-private.db"), "OPENCODE_API_KEY": "synthetic-env-only",
		"SYNTHETIC_API_KEY": `quoted " credential // punctuation`,
	}
	config := `{
  /* synthetic example */
  "model":"custom/model",
  "providers":{"custom":{"package":"@opencode/ai/providers/openai-compatible","settings":{
    "baseURL":"https://example.test/with//slashes",
    "apiKey":"{env:SYNTHETIC_API_KEY}",
    "otherKey":"{file:token}",
  }}},
  "policies":[{"action":"provider.use","resource":"blocked","effect":"deny"}],
  "plugins":["file:///test/must-not-load"],
  "mcp":{"bad":{"command":["disabled"]}},
  "instructions":["https://example.test/instructions"],
}`
	path := filepath.Join(root, "opencode.jsonc")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	envList, err := prepareOpenCodeProfile(run, original, true)
	if err != nil {
		t.Fatal(err)
	}
	env := openCodeEnviron(envList)
	if env["OPENCODE_DB"] != "" || env["OPENCODE_API_KEY"] != original["OPENCODE_API_KEY"] || env["HOME"] != filepath.Join(run, "home") {
		t.Fatal("private runtime environment did not isolate storage and preserve the synthetic API key")
	}
	private := filepath.Join(run, "config", "opencode", "opencode.json")
	raw, err := os.ReadFile(private)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Model     string
		Providers map[string]struct{ Settings map[string]string }
		Policies  []map[string]string
		MCP       map[string]any
		Plugins   []string
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	settings := data.Providers["custom"].Settings
	if data.Model != "custom/model" || settings["apiKey"] != original["SYNTHETIC_API_KEY"] || settings["otherKey"] != "{file:"+filepath.Join(root, "token")+"}" || settings["baseURL"] != "https://example.test/with//slashes" {
		t.Fatal("synthetic model settings did not survive profile projection")
	}
	if len(data.Policies) != 5 || data.Policies[0]["resource"] != "blocked" || len(data.MCP) != 0 || strings.Contains(strings.Join(data.Plugins, " "), "must-not-load") {
		t.Fatal("provider and tool policies did not project correctly")
	}
	persisted, err := os.ReadFile(path)
	if err != nil || string(persisted) != config {
		t.Fatal("the native fixture config was modified")
	}
	if info, err := os.Stat(private); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("the profile file is not private")
	}
}

func TestOpenCodeRejectsDynamicProviderCodeAndPolicyActions(t *testing.T) {
	for _, config := range []string{
		`{"providers":{"custom":{"package":"untrusted-package"}}}`,
		`{"provider":{"custom":{"models":{"x":{"provider":{"npm":"file:///private/unsafe.js"}}}}}}`,
		`{"providers":{"custom":{"package":"{file:provider}"}}}`,
		`{"policies":[{"action":"{file:policy}","resource":"blocked","effect":"deny"}]}`,
		`{"providers":{"{env:SYNTHETIC_PROVIDER}":{}}}`,
	} {
		run := t.TempDir()
		original := map[string]string{"HOME": run, "USERPROFILE": run, "OPENCODE_CONFIG_CONTENT": config}
		_, err := prepareOpenCodeProfile(run, original, true)
		var failure *Error
		if !errors.As(err, &failure) || failure.Code != "llm.not_configured" {
			t.Fatalf("dynamic config %s returned %v", config, err)
		}
	}
}

const openCodeCLIFixture = `#!/bin/sh
set -eu
case "${1:-}" in
  --version) printf '%s\n' "$TEST_OPENCODE_VERSION"; exit 0;;
esac
[ -z "${OPENCODE_DB:-}" ]
[ "$HOME" = "$PWD/home" ]
case "$*" in
  'run --help')
    printf '%s\n' '--pure --standalone --format --agent --model --title'
    ;;
  *'debug config')
    if [ "$TEST_OPENCODE_VERSION" = '1.19.3' ]; then
      cat "$OPENCODE_CONFIG_DIR/opencode.json"
    else
      printf '%s' '[{"type":"document","info":'
      cat "$OPENCODE_CONFIG_DIR/opencode.json"
      printf '%s\n' '}]'
    fi
    ;;
  *'marro-probe-unavailable/no-model'*)
    if [ "$TEST_OPENCODE_MODE" != 'no-guard' ]; then
      printf '%s' 'ready' > "$PWD/text-only-guard.ready"
    fi
    printf '%s\n' '{"type":"error","error":{"type":"provider.no-route"}}'
    exit 1
    ;;
  'session export ses_123')
    text='Result'
    if [ "$TEST_OPENCODE_MODE" = 'mismatch' ]; then text='Changed'; fi
    printf '{"info":{"id":"ses_123","outcome":"succeeded"},"messages":[{"type":"assistant","finish":"stop","time":{"completed":1},"content":[{"type":"text","text":"%s"}],"tokens":{"input":3,"output":5,"cache":{"read":7,"write":11}}}]}\n' "$text"
    ;;
  run*)
    printf '%s' "$PWD" > "$TEST_OPENCODE_RUN_MARKER"
    prompt=$(cat)
    case "$prompt" in *'synthetic source'*) :;; *) exit 2;; esac
    case "$*" in *'--model synthetic/model'*) :;; *) exit 2;; esac
    if [ "$TEST_OPENCODE_MODE" = 'tool' ]; then
      printf '%s\n' '{"type":"tool_use","part":{"type":"tool"}}'
      exit 0
    fi
    printf '%s\n' '{"type":"reasoning","sessionID":"ses_123","part":{"type":"reasoning","text":"Think"}}'
    printf '%s\n' '{"type":"text","sessionID":"ses_123","part":{"type":"text","text":"Result"}}'
    if [ "$TEST_OPENCODE_VERSION" = '1.19.3' ] && [ "$TEST_OPENCODE_MODE" != 'truncated' ]; then
      printf '%s\n' '{"type":"step_finish","part":{"type":"step-finish","reason":"stop","tokens":{"input":3,"output":5}}}'
    fi
    ;;
  *) exit 3;;
esac
`
