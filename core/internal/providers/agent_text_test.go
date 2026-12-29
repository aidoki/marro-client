package providers

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"strings"
	"testing"
	"time"
)

func textAgentFixture(t *testing.T, command, script string) Provider {
	t.Helper()
	path := filepath.Join(t.TempDir(), command)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return Provider{Command: &command, executable: path}
}

func TestClaudeAgentTextProtocol(t *testing.T) {
	p := textAgentFixture(t, "claude", `
case "$1" in
  --help)
    printf '%s\n' '--print --input-format --output-format --verbose --include-partial-messages --tools --strict-mcp-config --mcp-config --no-session-persistence --safe-mode --permission-prompts --permission-mode --disable-slash-commands --no-chrome --settings --model' >&2
    ;;
  auth)
    printf '%s\n' '{"loggedIn":true}'
    ;;
  --print)
    case " $* " in *' --tools  --strict-mcp-config '*) ;; *) exit 15 ;; esac
    case " $* " in *' --model fixture-model '*) ;; *) exit 15 ;; esac
    prompt=$(cat)
    case "$prompt" in *'"content":"synthetic transcript"'*) ;; *) exit 16 ;; esac
    if [ "${MARRO_TEST_CLAUDE_TOOL:-}" = yes ]; then
      printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use"}}}'
      exit 0
    fi
    printf '%s\n' \
      '{"type":"system","subtype":"init","model":"reported-model"}' \
      '{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}' \
      '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"fixture"}}}' \
      '{"type":"result","subtype":"success","is_error":false,"result":"fixture result","usage":{"input_tokens":2,"output_tokens":3}}'
    ;;
  *) exit 17 ;;
esac
`)
	p.Model = "fixture-model"
	if err := p.ProbeAgent(t.Context()); err != nil {
		t.Fatal(err)
	}
	msgs := []Message{{Role: "user", Content: "synthetic transcript"}}
	var events []Event
	reply, err := p.streamAgent(context.Background(), msgs, func(event Event) { events = append(events, event) })
	if err != nil || reply.Text != "fixture result" || reply.Model != "reported-model" || reply.Usage["total_tokens"] != 5 {
		t.Fatalf("stream completion = %+v, %v", reply, err)
	}
	if len(events) != 6 || events[0].Text != "connecting" || events[1].Text != "streaming" || events[2].Text != "fixture" || events[3].Text != " result" {
		t.Fatalf("stream events = %+v", events)
	}
	t.Setenv("MARRO_TEST_CLAUDE_TOOL", "yes")
	_, err = p.Complete(context.Background(), msgs)
	assertAgentError(t, err, "llm.unsupported_tool_call")
}

func TestCodexAgentTextProtocol(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := textAgentFixture(t, "codex", `
case " $* " in
  ' exec --help ')
    printf '%s\n' '--json --ephemeral --skip-git-repo-check --ignore-rules --sandbox --color --config --model'
    ;;
  *' features list ')
    skip=false
    shell=true
    case " $* " in *' features.skip_host_skill_discovery=true '*) skip=true ;; esac
    case " $* " in *' features.shell_tool=false '*) shell=false ;; esac
    for feature in hooks plugins apps multi_agent computer_use browser_use code_mode image_generation; do
      printf '%s stable false\n' "$feature"
    done
    printf 'skip_host_skill_discovery stable %s\nshell_tool stable %s\n' "$skip" "$shell"
    ;;
  *' mcp list --json ')
    case " $* " in *' mcp_servers={"native.example"={enabled=false}} '*)
      printf '%s\n' '[{"name":"native.example","enabled":false}]'
      ;;
    *) printf '%s\n' '[{"name":"native.example","enabled":true}]' ;;
    esac
    ;;
  ' app-server --help ')
    printf '%s\n' '--strict-config --listen'
    ;;
  *' app-server --strict-config --listen stdio:// ')
    IFS= read -r init
    IFS= read -r notification
    IFS= read -r request
    case "$request" in *'configRequirements/read'*) ;; *) exit 14 ;; esac
    if [ "${MARRO_TEST_CODEX_POLICY:-}" = denied ]; then
      printf '%s\n' '{"id":2,"result":{"requirements":{"allowedSandboxModes":["workspace-write"]}}}'
    else
      printf '%s\n' '{"id":2,"result":{"requirements":null}}'
    fi
    IFS= read -r unused
    ;;
  *' exec '*' --sandbox read-only '*)
    prompt=$(cat)
    case "$prompt" in *'"content":"synthetic transcript"'*) ;; *) exit 16 ;; esac
    printf '%s\n' \
      '{"type":"item.completed","item":{"type":"command_execution","command":"private diagnostic"}}' \
      '{"type":"item.completed","item":{"type":"agent_message","text":"fixture result"}}' \
      '{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}'
    ;;
  *) exit 17 ;;
esac
`)
	msgs := []Message{{Role: "user", Content: "synthetic transcript"}}
	var text strings.Builder
	reply, err := p.streamAgent(context.Background(), msgs, func(event Event) {
		if event.Kind == "text_delta" {
			text.WriteString(event.Text)
		}
	})
	if err != nil || reply.Text != "fixture result" || text.String() != reply.Text || reply.Usage["total_tokens"] != 7 {
		t.Fatalf("stream completion = %+v, %v, %q", reply, err, text.String())
	}
	t.Setenv("MARRO_TEST_CODEX_POLICY", "denied")
	_, err = p.Complete(context.Background(), msgs)
	assertAgentError(t, err, "llm.not_configured")
}

func TestAgentCancellationClosesProcessOutput(t *testing.T) {
	p := textAgentFixture(t, "pi", `
sleep 30 &
printf 'ready\n'
wait
`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := runAgentProcess(ctx, p.executable, nil, t.TempDir(), nil, nil, func(line []byte) error {
		if string(line) != "ready" {
			t.Fatalf("unexpected process output %q", line)
		}
		cancel()
		return nil
	})
	assertAgentError(t, err, "llm.cancelled")
	if time.Since(start) >= time.Second {
		t.Fatal("process did not stop promptly")
	}
}

func assertAgentError(t *testing.T, err error, code string) {
	t.Helper()
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != code {
		t.Fatalf("provider error = %v, want %s", err, code)
	}
}
