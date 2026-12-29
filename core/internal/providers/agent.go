package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"marro/core/internal/agentenv"
)

func Resolve(command string) (*Provider, error) {
	path, environment, err := agentenv.Current(command)
	if err != nil {
		return nil, ErrNotConfigured
	}
	return &Provider{Command: &command, executable: path, agentEnvironment: environment}, nil
}

const AgentPromptLimit = 16 << 20

func agentPrompt(msgs []Message) string {
	prompt, _ := json.Marshal(struct {
		Instruction string    `json:"instruction"`
		Messages    []Message `json:"messages"`
	}{"Continue the conversation in messages, respecting the message roles. Return only the next assistant response.", msgs})
	return string(prompt)
}

func agentEvent(line []byte) (map[string]any, string, error) {
	var event map[string]any
	if json.Unmarshal(line, &event) != nil {
		return nil, "", fail("llm.parse", "")
	}
	kind, ok := event["type"].(string)
	if !ok || kind == "" {
		return nil, "", fail("llm.parse", "")
	}
	return event, kind, nil
}

func agentHelpFlags(output string, required []string) bool {
	fields := strings.FieldsFunc(output, func(r rune) bool {
		return strings.ContainsRune(" \t\n\r,[]=", r)
	})
	for _, flag := range required {
		if !slices.Contains(fields, flag) {
			return false
		}
	}
	return true
}

func (p Provider) agentEnv(cwd string, updates ...string) []string {
	base := p.agentEnvironment
	if base == nil {
		base = os.Environ()
	}
	return agentenv.Merge(base, append(updates, "PWD="+cwd)...)
}

func (p Provider) ProbeAgent(ctx context.Context) error {
	if p.Command == nil || p.executable == "" {
		return ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	cwd, err := os.MkdirTemp("", "marro-cli-")
	if err != nil {
		return fail("llm.connection", "")
	}
	defer os.RemoveAll(cwd)
	if *p.Command == "opencode" {
		return p.probeOpenCode(ctx, cwd)
	}
	_, _, err = p.agentInvocation(ctx, cwd)
	return err
}

// ProbeBriefingAgent checks readiness without submitting any session data.
// Use the same isolated CLI environment as a noninteractive completion.
func (p Provider) ProbeBriefingAgent(ctx context.Context) error {
	if p.Command != nil && *p.Command == "pi" {
		catalog, err := p.AgentModels(ctx)
		if err != nil {
			return err
		}
		if catalog.Default == "" {
			return fail("llm.not_configured", "")
		}
		return nil
	}
	if err := p.ProbeAgent(ctx); err != nil {
		return err
	}
	cwd, err := os.MkdirTemp("", "marro-brief-probe-")
	if err != nil {
		return fail("llm.connection", "")
	}
	defer os.RemoveAll(cwd)
	switch *p.Command {
	case "claude":
		return p.checkClaudeAuth(ctx, cwd, p.agentEnv(cwd))
	case "codex":
		_, err = p.agentCapture(ctx, []string{"login", "status"}, cwd, p.agentEnv(cwd), false, 0)
		return err
	}
	return nil
}

func (p Provider) streamAgent(ctx context.Context, msgs []Message, emit func(Event)) (Completion, error) {
	if p.Command == nil || p.executable == "" || strings.HasPrefix(p.Model, "-") {
		return Completion{}, ErrNotConfigured
	}
	prompt := agentPrompt(msgs)
	if len(prompt) > AgentPromptLimit {
		return Completion{}, fail("llm.parse", "")
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	emit(Event{Kind: "lifecycle", Text: "connecting", Model: p.Model})
	started := false
	var reasoning strings.Builder
	forward := func(e Event) {
		if (e.Kind == "text_delta" || e.Kind == "reasoning_delta") && e.Text != "" && !started {
			started = true
			emit(Event{Kind: "lifecycle", Text: "streaming", Model: e.Model})
		}
		if e.Kind == "reasoning_delta" {
			reasoning.WriteString(e.Text)
		}
		emit(e)
	}

	var result Completion
	var err error
	if *p.Command == "opencode" {
		result, err = p.runOpenCode(ctx, prompt, forward)
	} else {
		result, err = p.runTextAgent(ctx, prompt, forward)
	}
	if err != nil {
		return Completion{}, err
	}
	if ctx.Err() != nil {
		return Completion{}, ctxError(ctx)
	}
	if strings.TrimSpace(result.Text) == "" {
		return Completion{}, fail("llm.parse", "")
	}
	result.Reasoning = reasoning.String()
	if len(result.Usage) > 0 {
		emit(Event{Kind: "usage", Usage: result.Usage, Model: result.Model})
	}
	emit(Event{Kind: "complete", Model: result.Model})
	return result, nil
}

// Keep only enough of Pi's private diagnostics to recognize its startup auth error.
type piDiagnostics struct{ prefix []byte }

func (d *piDiagnostics) Write(data []byte) (int, error) {
	d.prefix = append(d.prefix, data[:min(len(data), 4096-len(d.prefix))]...)
	return len(data), nil
}

func (p Provider) runTextAgent(ctx context.Context, prompt string, emit func(Event)) (Completion, error) {
	cwd, err := os.MkdirTemp("", "marro-cli-")
	if err != nil {
		return Completion{}, fail("llm.connection", "")
	}
	defer os.RemoveAll(cwd)
	args, env, err := p.agentInvocation(ctx, cwd)
	if err != nil {
		return Completion{}, err
	}
	var read func(map[string]any, string) error
	var final *Completion
	switch *p.Command {
	case "pi":
		state := piStream{emit: emit, model: p.Model}
		read, final = state.read, &state.final
	case "claude":
		if err := p.checkClaudeAuth(ctx, cwd, env); err != nil {
			return Completion{}, err
		}
		state := claudeStream{emit: emit, model: p.Model}
		read, final = state.read, &state.final
	case "codex":
		state := codexStream{emit: emit, model: p.Model}
		read, final = state.read, &state.final
	default:
		return Completion{}, ErrNotConfigured
	}
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	var stderr []io.Writer
	var diagnostics piDiagnostics
	if *p.Command == "pi" {
		stderr = append(stderr, &diagnostics)
	}
	err = agentProcess(ctx, p.executable, args, cwd, env, strings.NewReader(prompt), func(line []byte) error {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}
		event, kind, err := agentEvent(line)
		if err != nil {
			return err
		}
		return read(event, kind)
	}, 0, false, false, stderr...)
	if err != nil {
		var failure *Error
		if errors.As(err, &failure) && failure.Code == "llm.connection" &&
			bytes.Contains(diagnostics.prefix, []byte("No API key found")) {
			return Completion{}, fail("llm.auth", "")
		}
		return Completion{}, err
	}
	// pi-custom-provider substitutes a zero rate when no pricing is configured.
	// Preserve explicit zeroes elsewhere, including a genuinely empty request.
	if u := final.ReportUsage; p.piProviderExtension != "" && u != nil && u.CostUSD != nil && *u.CostUSD == 0 &&
		(u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0) {
		u.CostUSD = nil
	}
	return *final, nil
}

func (p Provider) agentInvocation(ctx context.Context, cwd string) ([]string, []string, error) {
	switch *p.Command {
	case "pi":
		return p.piInvocation(ctx, cwd)
	case "claude":
		return p.claudeInvocation(ctx, cwd)
	case "codex":
		return p.codexInvocation(ctx, cwd)
	}
	return nil, nil, ErrNotConfigured
}
