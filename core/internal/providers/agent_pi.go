package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"marro/core/internal/agentenv"
)

var piFlags = []string{
	"--no-tools", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates",
	"--no-themes", "--no-context-files", "--no-session", "--no-approve", "--offline",
}

// UsePiBriefingProvider preserves Pi's configured default for users of
// pi-custom-provider. Do not enable discovery of other user or project extensions.
func (p *Provider) UsePiBriefingProvider() {
	if p.Command == nil || *p.Command != "pi" {
		return
	}
	dir := agentenv.Value(p.agentEnvironment, "PI_CODING_AGENT_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dir = filepath.Join(home, ".pi", "agent")
	}
	if !filepath.IsAbs(dir) {
		return
	}
	ext := filepath.Join(dir, "extensions", "pi-custom-provider.ts")
	if fi, err := os.Lstat(ext); err != nil || !fi.Mode().IsRegular() {
		return
	}
	var settings struct{ DefaultProvider, DefaultModel string }
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || json.Unmarshal(data, &settings) != nil || !ValidAgentModelID(settings.DefaultProvider) || !ValidAgentModelID(settings.DefaultModel) {
		return
	}
	config := agentenv.Value(p.agentEnvironment, "PI_CUSTOM_PROVIDER_CONFIG")
	if config == "" {
		config = filepath.Join(dir, "custom_providers.json")
	}
	if !filepath.IsAbs(config) {
		return
	}
	var registry struct {
		Providers []struct {
			ID, Prefix string
			Enabled    *bool
		}
	}
	data, err = os.ReadFile(config)
	if err != nil || json.Unmarshal(data, &registry) != nil {
		return
	}
	for _, entry := range registry.Providers {
		// The extension exposes prefix as the Pi provider and uses id for its own cache.
		if entry.Prefix != "" {
			entry.ID = entry.Prefix
		}
		if entry.ID == settings.DefaultProvider && (entry.Enabled == nil || *entry.Enabled) {
			p.piProviderExtension = ext
			p.Model = settings.DefaultProvider + "/" + settings.DefaultModel
			return
		}
	}
}

func (p Provider) piInvocation(ctx context.Context, cwd string) ([]string, []string, error) {
	env := p.agentEnv(cwd, "PI_OFFLINE=1", "PI_TELEMETRY=0")
	help, err := p.agentCapture(ctx, append(append([]string{}, piFlags...), "--help"), cwd, env, true, 0)
	if err != nil {
		return nil, nil, err
	}
	args := append([]string{"--print", "--mode", "json"}, piFlags...)
	required := append(append([]string{}, piFlags...), "--mode", "--print", "--model", "--system-prompt", "--append-system-prompt")
	if !agentHelpFlags(help, required) {
		return nil, nil, ErrNotConfigured
	}
	if p.piProviderExtension != "" {
		args = append(args, "-e", p.piProviderExtension)
	}
	args = append(args, "--system-prompt", "Transform the supplied conversation into the requested text. No tools.",
		"--append-system-prompt", "Use only the supplied conversation.")
	return args, env, nil
}

type piStream struct {
	emit    func(Event)
	model   string
	message string
	usage   map[string]int
	report  *ReportUsage
	ended   bool
	final   Completion
}

func (s *piStream) read(event map[string]any, kind string) error {
	if s.final.Text != "" {
		return fail("llm.parse", "")
	}
	switch kind {
	case "session", "agent_start", "turn_start":
		return nil
	case "auto_retry_start", "auto_retry_end", "compaction_start", "compaction_end":
		return fail("llm.connection", "")
	case "message_start", "message_end", "turn_end":
		message, ok := event["message"].(map[string]any)
		if !ok {
			return fail("llm.parse", "")
		}
		role, _ := message["role"].(string)
		if (role == "user" || role == "system") && kind != "turn_end" {
			return nil
		}
		toolResults, _ := event["toolResults"].([]any)
		if role != "assistant" || len(toolResults) > 0 {
			return fail("llm.unsupported_tool_call", "")
		}
		return s.readMessage(message, kind)
	case "message_update":
		return s.readUpdate(event)
	case "agent_end":
		if event["willRetry"] != false || strings.TrimSpace(s.message) == "" {
			return fail("llm.connection", "")
		}
		s.ended = true
	case "agent_settled":
		if event["aborted"] != false || !s.ended {
			return fail("llm.connection", "")
		}
		s.final = Completion{Text: s.message, Model: s.model, Usage: s.usage, ReportUsage: s.report}
	default:
		if strings.HasPrefix(kind, "tool_execution") {
			return fail("llm.unsupported_tool_call", "")
		}
		return fail("llm.parse", "")
	}
	return nil
}

func (s *piStream) readMessage(message map[string]any, kind string) error {
	content, ok := message["content"].([]any)
	if !ok {
		return fail("llm.parse", "")
	}
	var text strings.Builder
	for _, value := range content {
		part, ok := value.(map[string]any)
		if !ok {
			return fail("llm.parse", "")
		}
		switch part["type"] {
		case "thinking":
		case "text":
			partText, ok := part["text"].(string)
			if !ok {
				return fail("llm.parse", "")
			}
			text.WriteString(partText)
		default:
			return fail("llm.unsupported_tool_call", "")
		}
	}
	if kind != "message_end" {
		return nil
	}
	if message["stopReason"] != "stop" {
		return piMessageError(message)
	}
	s.message = text.String()
	if model, ok := message["model"].(string); ok {
		s.model = model
	}
	raw, _ := message["usage"].(map[string]any)
	s.report = reportUsage(raw["input"], raw["output"], raw["cacheRead"], raw["cacheWrite"], raw["cost"])
	native := intUsage(raw)
	s.usage = map[string]int{}
	for source, target := range map[string]string{"input": "prompt_tokens", "output": "completion_tokens", "cacheRead": "cached_input_tokens"} {
		if count, ok := native[source]; ok && count >= 0 {
			s.usage[target] = count
		}
	}
	if input, ok := s.usage["prompt_tokens"]; ok {
		if output, ok := s.usage["completion_tokens"]; ok {
			s.usage["total_tokens"] = input + output
		}
	}
	return nil
}

func (s *piStream) readUpdate(event map[string]any) error {
	update, _ := event["assistantMessageEvent"].(map[string]any)
	kind, _ := update["type"].(string)
	switch kind {
	case "text_delta", "thinking_delta":
		delta, ok := update["delta"].(string)
		if !ok {
			return fail("llm.parse", "")
		}
		if kind == "thinking_delta" {
			kind = "reasoning_delta"
		}
		s.emit(Event{Kind: kind, Text: delta, Model: s.model})
	case "start", "text_start", "text_end", "thinking_start", "thinking_end", "done":
	case "error":
		message, _ := update["error"].(map[string]any)
		return piMessageError(message)
	default:
		if strings.HasPrefix(kind, "toolcall") {
			return fail("llm.unsupported_tool_call", "")
		}
		return fail("llm.parse", "")
	}
	return nil
}

// Pi streams provider failures before message_end. Preserve only the status
// category, since the remaining message can contain private provider data.
func piMessageError(message map[string]any) error {
	if message["stopReason"] == "aborted" {
		return fail("llm.cancelled", "")
	}
	raw, _ := message["errorMessage"].(string)
	status, _, _ := strings.Cut(strings.TrimSpace(raw), " ")
	switch strings.TrimSuffix(status, ":") {
	case "401", "403":
		return fail("llm.auth", "")
	case "402":
		return fail("llm.http", "402")
	case "408", "504":
		return fail("llm.timeout", "")
	case "429":
		return fail("llm.rate_limit", "")
	case "400", "404", "413", "422":
		return fail("llm.http", "")
	}
	return fail("llm.connection", "")
}
