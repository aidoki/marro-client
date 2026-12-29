package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

const openCodeAgent = "marro-session-processing"

const openCodeTitle = "Marro Session processing"

var openCodeV1Version = regexp.MustCompile(`^1\.19\.([3-9]|[1-9][0-9]+)$`)
var openCodeV2Version = regexp.MustCompile(`^(opencode v)?2\.1\.[1-9][0-9]*$`)

type openCodeRun struct {
	p   Provider
	cwd string
	env []string
	v2  bool
}

func (p Provider) runOpenCode(ctx context.Context, prompt string, emit func(Event)) (Completion, error) {
	cwd, err := os.MkdirTemp("", "marro-opencode-")
	if err != nil {
		return Completion{}, fail("llm.connection", "Could not create an isolated OpenCode profile.")
	}
	defer os.RemoveAll(cwd)
	run, err := p.prepareOpenCode(ctx, cwd)
	if err != nil {
		return Completion{}, err
	}
	if err = run.checkProtocol(ctx); err != nil {
		return Completion{}, err
	}
	args := run.arguments(openCodeTitle)
	if run.v2 {
		args = append(args, "--thinking")
	}
	if p.Model != "" {
		args = append(args, "--model", p.Model)
	}
	stream := openCodeStream{v2: run.v2, model: p.Model, emit: emit}
	if err = runAgentProcess(ctx, p.executable, args, cwd, run.env, strings.NewReader(prompt), stream.read); err != nil {
		return Completion{}, err
	}
	if run.v2 {
		if stream.sessionID == "" {
			return Completion{}, fail("llm.parse", "OpenCode completion has no session identity.")
		}
		data, err := run.capture(ctx, []string{"session", "export", stream.sessionID}, 0, 16<<20)
		if err != nil {
			return Completion{}, err
		}
		if err := stream.verifyExport(data); err != nil {
			return Completion{}, err
		}
	}
	if !stream.finished {
		return Completion{}, fail("llm.parse", "OpenCode response ended without successful completion.")
	}
	return Completion{Text: stream.text.String(), Model: p.Model, Usage: stream.usage, ReportUsage: stream.report}, nil
}

func (p Provider) probeOpenCode(ctx context.Context, cwd string) error {
	run, err := p.prepareOpenCode(ctx, cwd)
	if err != nil {
		return err
	}
	return run.checkProtocol(ctx)
}

func (p Provider) prepareOpenCode(ctx context.Context, cwd string) (openCodeRun, error) {
	original := openCodeEnviron(p.agentEnv(cwd))
	bootstrap, err := openCodePrivateEnv(cwd, original, true, false)
	if err != nil {
		return openCodeRun{}, err
	}
	run := openCodeRun{p: p, cwd: cwd, env: bootstrap}
	raw, err := run.capture(ctx, []string{"--version"}, 0, 1024)
	if err != nil {
		return openCodeRun{}, err
	}
	version := strings.TrimSpace(string(raw))
	run.v2 = openCodeV2Version.MatchString(version)
	if !run.v2 && !openCodeV1Version.MatchString(version) {
		return openCodeRun{}, fail("llm.not_configured", "OpenCode requires the verified 1.19.3+ (1.19.x) or 2.1.1+ (2.1.x) protocol.")
	}
	run.env, err = prepareOpenCodeProfile(cwd, original, run.v2)
	return run, err
}

func (r openCodeRun) arguments(title string) []string {
	mode, logLevel := "--pure", "ERROR"
	if r.v2 {
		mode, logLevel = "--standalone", "error"
	}
	return []string{"run", mode, "--log-level", logLevel, "--format", "json", "--agent", openCodeAgent, "--title", title}
}

func (r openCodeRun) capture(ctx context.Context, args []string, expectedExit, limit int) ([]byte, error) {
	var output bytes.Buffer
	err := runAgentProcessExit(ctx, r.p.executable, args, r.cwd, r.env, nil, func(line []byte) error {
		if len(line) >= limit-output.Len() {
			return fail("llm.parse", "OpenCode protocol output exceeded the supported size.")
		}
		output.Write(line)
		output.WriteByte('\n')
		return nil
	}, expectedExit)
	return output.Bytes(), err
}

func (r openCodeRun) checkProtocol(ctx context.Context) error {
	help, err := r.p.agentCapture(ctx, []string{"run", "--help"}, r.cwd, r.env, true, 0)
	if err != nil {
		return err
	}
	args := r.arguments(openCodeTitle)
	if !agentHelpFlags(help, []string{args[1], "--format", "--agent", "--model", "--title"}) {
		return invalidOpenCodeProfile()
	}
	debugArgs := []string{"--pure", "--log-level", "ERROR", "debug", "config"}
	if r.v2 {
		debugArgs = []string{"--log-level", "error", "debug", "config"}
	}
	raw, err := r.capture(ctx, debugArgs, 0, openCodeConfigLimit)
	if err != nil {
		return err
	}
	if err := checkOpenCodeEffectiveConfig(raw, r.cwd, r.v2); err != nil {
		return err
	}
	if !r.v2 {
		return nil
	}

	// The denied provider verifies that the private server loaded the guard without calling a model.
	probe := append(r.arguments("Marro protocol probe"), "--model", "marro-probe-unavailable/no-model", "Protocol check; no model request.")
	raw, err = r.capture(ctx, probe, 1, openCodeConfigLimit)
	if err != nil {
		return err
	}
	var rejected struct {
		Type  string
		Error struct{ Type string }
	}
	if json.Unmarshal(raw, &rejected) != nil || rejected.Type != "error" || rejected.Error.Type != "provider.no-route" {
		return invalidOpenCodeProfile()
	}
	ready, err := readOpenCodeFile(openCodeGuardReady(r.cwd))
	if err != nil || string(ready) != "ready" {
		return invalidOpenCodeProfile()
	}
	return nil
}
