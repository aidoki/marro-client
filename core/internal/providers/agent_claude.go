package providers

import (
	"context"
	"encoding/json"
	"strings"
)

var claudeFlags = []string{
	"--print", "--input-format", "--output-format", "--verbose", "--include-partial-messages",
	"--tools", "--strict-mcp-config", "--mcp-config", "--no-session-persistence", "--safe-mode",
	"--permission-prompts", "--permission-mode", "--disable-slash-commands", "--no-chrome", "--settings", "--model",
}

func (p Provider) claudeInvocation(ctx context.Context, cwd string) ([]string, []string, error) {
	env := p.agentEnv(cwd)
	help, err := p.agentCapture(ctx, []string{"--help"}, cwd, env, true, 0)
	if err != nil {
		return nil, nil, err
	}
	if !agentHelpFlags(help, claudeFlags) {
		return nil, nil, ErrNotConfigured
	}
	return []string{
		"--print", "--input-format", "text", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--no-session-persistence", "--safe-mode", "--permission-prompts", "none", "--permission-mode", "dontAsk",
		"--disable-slash-commands", "--no-chrome", "--settings", `{"disableAllHooks":true}`,
	}, env, nil
}

func (p Provider) checkClaudeAuth(ctx context.Context, cwd string, env []string) error {
	output, err := p.agentCapture(ctx, []string{"auth", "status", "--json"}, cwd, env, false, 0)
	if ctx.Err() != nil {
		return ctxError(ctx)
	}
	var auth struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal([]byte(output), &auth) == nil && auth.LoggedIn != nil && !*auth.LoggedIn {
		return fail("llm.auth", "")
	}
	if err != nil {
		return err
	}
	if auth.LoggedIn == nil {
		return fail("llm.parse", "")
	}
	return nil
}

type claudeStream struct {
	emit  func(Event)
	model string
	text  strings.Builder
	final Completion
}

func (s *claudeStream) read(event map[string]any, kind string) error {
	if kind == "rate_limit_event" {
		info, _ := event["rate_limit_info"].(map[string]any)
		switch info["status"] {
		case "allowed", "allowed_warning", "rejected":
			return nil
		}
		return fail("llm.parse", "")
	}
	if s.final.Text != "" {
		return fail("llm.parse", "")
	}
	switch kind {
	case "system":
		if event["subtype"] == "init" {
			if model, ok := event["model"].(string); ok {
				s.model = model
			}
		}
	case "stream_event":
		update, ok := event["event"].(map[string]any)
		if !ok {
			return fail("llm.parse", "")
		}
		return s.readUpdate(update)
	case "assistant":
		message, _ := event["message"].(map[string]any)
		content, ok := message["content"].([]any)
		if !ok {
			return fail("llm.parse", "")
		}
		for _, block := range content {
			if err := checkClaudeBlock(block); err != nil {
				return err
			}
		}
	case "result":
		if event["is_error"] != false || event["subtype"] != "success" {
			return fail("llm.connection", "")
		}
		text, ok := event["result"].(string)
		if !ok || strings.TrimSpace(text) == "" || !strings.HasPrefix(text, s.text.String()) {
			return fail("llm.parse", "")
		}
		if rest := text[s.text.Len():]; rest != "" {
			s.emit(Event{Kind: "text_delta", Text: rest, Model: s.model})
		}
		raw, _ := event["usage"].(map[string]any)
		s.final = Completion{Text: text, Model: s.model, Usage: nativeAgentUsage(raw),
			ReportUsage: reportUsage(raw["input_tokens"], raw["output_tokens"], raw["cache_read_input_tokens"], raw["cache_creation_input_tokens"], event["total_cost_usd"])}
	case "tool_use", "tool_result", "tool_progress", "permission_request":
		return fail("llm.unsupported_tool_call", "")
	default:
		return fail("llm.parse", "")
	}
	return nil
}

func (s *claudeStream) readUpdate(update map[string]any) error {
	if update["type"] == "content_block_start" {
		return checkClaudeBlock(update["content_block"])
	}
	delta, _ := update["delta"].(map[string]any)
	switch delta["type"] {
	case "input_json_delta":
		return fail("llm.unsupported_tool_call", "")
	case "text_delta":
		text, ok := delta["text"].(string)
		if !ok {
			return fail("llm.parse", "")
		}
		s.text.WriteString(text)
		s.emit(Event{Kind: "text_delta", Text: text, Model: s.model})
	case "thinking_delta":
		reasoning, ok := delta["thinking"].(string)
		if !ok {
			return fail("llm.parse", "")
		}
		s.emit(Event{Kind: "reasoning_delta", Text: reasoning, Model: s.model})
	}
	return nil
}

func checkClaudeBlock(value any) error {
	block, ok := value.(map[string]any)
	if !ok {
		return fail("llm.parse", "")
	}
	switch block["type"] {
	case "text", "thinking", "redacted_thinking":
		return nil
	}
	return fail("llm.unsupported_tool_call", "")
}

func nativeAgentUsage(value any) map[string]int {
	raw := intUsage(value)
	usage := map[string]int{}
	for source, target := range map[string]string{
		"input_tokens": "prompt_tokens", "output_tokens": "completion_tokens",
		"cached_input_tokens": "cached_input_tokens",
	} {
		if count, ok := raw[source]; ok && count >= 0 {
			usage[target] = count
		}
	}
	if count, ok := raw["cache_read_input_tokens"]; ok && count >= 0 {
		usage["cached_input_tokens"] = count
	}
	if input, ok := usage["prompt_tokens"]; ok {
		if output, ok := usage["completion_tokens"]; ok {
			usage["total_tokens"] = input + output
		}
	}
	return usage
}
