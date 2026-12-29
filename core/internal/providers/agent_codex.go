package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var codexRequiredFeatures = strings.Fields(
	"shell_tool hooks plugins apps multi_agent computer_use browser_use code_mode image_generation skip_host_skill_discovery",
)

var codexDisabledFeatures = strings.Fields(
	"shell_tool shell_snapshot shell_snapshot_v2 hooks codex_hooks plugins apps multi_agent multi_agent_v2 " +
		"multi_agent_v2_dynamic_tools multi_agent_mode collaboration_modes computer_use browser_use browser_use_external " +
		"browser_use_full_cdp_access in_app_browser in_app_local_automation code_mode code_mode_host code_mode_host_grpc " +
		"code_mode_tool_search code_mode_only code_mode_prewarm image_generation artifact view_image enable_mcp_apps skill_search " +
		"skill_mcp_dependency_install skill_env_var_dependency_prompt memories agent_message_board goals request_permissions_tool " +
		"request_rule auth_elicitation default_mode_request_user_input send_async_message send_message_to_user_async tool_suggest " +
		"standalone_web_search web_search_cached web_search_request recommended_plugins external_agent_memory_import " +
		"daemon_auto_start realtime_conversation",
)

func (p Provider) codexInvocation(ctx context.Context, cwd string) ([]string, []string, error) {
	args, env, err := p.codexPreflight(ctx, cwd)
	if err != nil {
		return nil, nil, err
	}
	args = append(append([]string{"exec"}, args...), "--json", "--ephemeral", "--skip-git-repo-check", "--ignore-rules",
		"--sandbox", "read-only", "--color", "never")
	return args, env, nil
}

func (p Provider) codexPreflight(ctx context.Context, cwd string) ([]string, []string, error) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, ErrNotConfigured
		}
		home = filepath.Join(userHome, ".codex")
	}
	if !filepath.IsAbs(home) {
		return nil, nil, ErrNotConfigured
	}
	if _, err := os.Lstat(filepath.Join(home, "environments.toml")); !os.IsNotExist(err) {
		return nil, nil, ErrNotConfigured
	}
	env := slices.DeleteFunc(p.agentEnv(cwd, "CODEX_EXEC_SERVER_URL=", "CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1"), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return strings.HasPrefix(strings.ToUpper(key), "CODEX_EXEC_SERVER_NOISE_")
	})
	help, err := p.agentCapture(ctx, []string{"exec", "--help"}, cwd, env, true, 0)
	if err != nil {
		return nil, nil, err
	}
	if !agentHelpFlags(help, []string{"--json", "--ephemeral", "--skip-git-repo-check", "--ignore-rules", "--sandbox", "--color", "--config", "--model"}) {
		return nil, nil, ErrNotConfigured
	}
	args, err := p.codexSafetyArgs(ctx, cwd, env)
	if err != nil {
		return nil, nil, err
	}
	if err := p.checkCodexPolicy(ctx, cwd, env, args); err != nil {
		return nil, nil, err
	}
	return args, env, nil
}

func (p Provider) codexSafetyArgs(ctx context.Context, cwd string, env []string) ([]string, error) {
	configArgs := func(args []string, tail ...string) []string {
		return append(slices.Clone(args), tail...)
	}
	featureStates := func(args []string) (map[string]bool, error) {
		output, err := p.agentCapture(ctx, configArgs(args, "features", "list"), cwd, env, false, 0)
		if err != nil {
			return nil, err
		}
		features := map[string]bool{}
		for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				return nil, fail("llm.parse", "")
			}
			status := fields[len(fields)-1]
			if status != "true" && status != "false" {
				return nil, fail("llm.parse", "")
			}
			if !slices.Contains(fields[1:len(fields)-1], "removed") {
				features[fields[0]] = status == "true"
			}
		}
		return features, nil
	}
	features, err := featureStates(nil)
	if err != nil {
		return nil, err
	}
	for _, name := range codexRequiredFeatures {
		if _, present := features[name]; !present {
			return nil, ErrNotConfigured
		}
	}
	instructions := filepath.Join(cwd, "instructions.txt")
	if err := os.WriteFile(instructions, []byte("Complete the supplied conversation. Use its message roles and return the requested assistant response. The workspace is temporary and read-only; external integrations are disabled.\n"), 0600); err != nil {
		return nil, fail("llm.connection", "")
	}
	quote := func(value string) string {
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	var args []string
	for _, setting := range []string{
		`approval_policy="never"`, `default_permissions=":read-only"`, `web_search="disabled"`,
		"project_doc_max_bytes=0", "notify=[]", "features.skip_host_skill_discovery=true",
		`history.persistence="none"`, `developer_instructions=""`, "skills.include_instructions=false",
		"skills.bundled.enabled=false", "cloud.skills.enabled=false", "analytics.enabled=false",
		`otel.exporter="none"`, `otel.trace_exporter="none"`, `otel.metrics_exporter="none"`,
		"otel.log_user_prompt=false", "otel.log_agent_responses=false",
		"sqlite_home=" + quote(filepath.Join(cwd, "state")), "log_dir=" + quote(filepath.Join(cwd, "logs")),
		"model_instructions_file=" + quote(instructions),
	} {
		args = append(args, "-c", setting)
	}
	for _, name := range codexDisabledFeatures {
		if _, present := features[name]; present {
			args = append(args, "-c", "features."+name+"=false")
		}
	}

	type mcpServer struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	mcpServers := func() ([]mcpServer, error) {
		output, err := p.agentCapture(ctx, configArgs(args, "mcp", "list", "--json"), cwd, env, false, 0)
		if err != nil {
			return nil, err
		}
		var servers []mcpServer
		if json.Unmarshal([]byte(output), &servers) != nil || servers == nil {
			return nil, fail("llm.parse", "")
		}
		for _, server := range servers {
			if server.Name == "" || server.Enabled == nil {
				return nil, fail("llm.parse", "")
			}
		}
		return servers, nil
	}
	servers, err := mcpServers()
	if err != nil {
		return nil, err
	}
	if len(servers) > 0 {
		disabled := make([]string, 0, len(servers))
		for _, server := range servers {
			disabled = append(disabled, quote(server.Name)+"={enabled=false}")
		}
		args = append(args, "-c", "mcp_servers={"+strings.Join(disabled, ",")+"}")
	}
	effective, err := featureStates(args)
	if err != nil {
		return nil, err
	}
	if !effective["skip_host_skill_discovery"] {
		return nil, ErrNotConfigured
	}
	for _, name := range codexDisabledFeatures {
		if _, native := features[name]; native {
			if enabled, present := effective[name]; !present || enabled {
				return nil, ErrNotConfigured
			}
		}
	}
	servers, err = mcpServers()
	if err != nil {
		return nil, err
	}
	for _, server := range servers {
		if *server.Enabled {
			return nil, ErrNotConfigured
		}
	}
	return args, nil
}

func (p Provider) checkCodexPolicy(ctx context.Context, cwd string, env, args []string) error {
	help, err := p.agentCapture(ctx, []string{"app-server", "--help"}, cwd, env, true, 0)
	if err != nil {
		return err
	}
	if !agentHelpFlags(help, []string{"--strict-config", "--listen"}) {
		return ErrNotConfigured
	}
	received := errors.New("codex requirements received")
	requests := `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"marro_cli_preflight","version":"1"}}}
{"method":"initialized","params":{}}
{"id":2,"method":"configRequirements/read","params":{}}
`
	err = agentProcess(ctx, p.executable, append(slices.Clone(args), "app-server", "--strict-config", "--listen", "stdio://"),
		cwd, env, strings.NewReader(requests), func(line []byte) error {
			var response struct {
				ID     int                        `json:"id"`
				Error  json.RawMessage            `json:"error"`
				Result map[string]json.RawMessage `json:"result"`
			}
			if json.Unmarshal(line, &response) != nil {
				return fail("llm.parse", "")
			}
			if len(response.Error) > 0 {
				return ErrNotConfigured
			}
			if response.ID != 2 {
				return nil
			}
			raw, ok := response.Result["requirements"]
			if !ok {
				return fail("llm.parse", "")
			}
			var requirements map[string]json.RawMessage
			if json.Unmarshal(raw, &requirements) != nil {
				return fail("llm.parse", "")
			}
			if profiles := requirements["allowedPermissionProfiles"]; len(profiles) > 0 && string(profiles) != "null" {
				return ErrNotConfigured
			}
			for field, allowed := range map[string]string{
				"allowedSandboxModes": "read-only", "allowedApprovalPolicies": "never", "allowedWebSearchModes": "disabled",
			} {
				if raw := requirements[field]; len(raw) > 0 && string(raw) != "null" {
					var values []string
					if json.Unmarshal(raw, &values) != nil || !slices.Contains(values, allowed) {
						return ErrNotConfigured
					}
				}
			}
			return received
		}, 0, false, true)
	if errors.Is(err, received) {
		return nil
	}
	if err == nil {
		return ErrNotConfigured
	}
	return err
}

type codexStream struct {
	emit  func(Event)
	model string
	text  string
	final Completion
}

func (s *codexStream) read(event map[string]any, kind string) error {
	if s.final.Text != "" {
		return fail("llm.parse", "")
	}
	switch kind {
	case "thread.started", "turn.started":
	case "error", "turn.failed":
		return fail("llm.connection", "")
	case "turn.completed":
		if strings.TrimSpace(s.text) == "" {
			return fail("llm.parse", "")
		}
		s.final = Completion{Text: s.text, Model: s.model, Usage: nativeAgentUsage(event["usage"]), ReportUsage: codexReportUsage(event)}
		s.emit(Event{Kind: "text_delta", Text: s.text, Model: s.model})
	case "item.started", "item.updated", "item.completed":
		item, ok := event["item"].(map[string]any)
		if !ok {
			return fail("llm.parse", "")
		}
		switch item["type"] {
		case "agent_message":
			if kind == "item.completed" {
				text, ok := item["text"].(string)
				if !ok {
					return fail("llm.parse", "")
				}
				s.text = text
			}
		case "reasoning", "command_execution", "file_change", "todo_list", "error":
			// Sandbox process details remain private.
		default:
			return fail("llm.unsupported_tool_call", "")
		}
	default:
		return fail("llm.parse", "")
	}
	return nil
}
