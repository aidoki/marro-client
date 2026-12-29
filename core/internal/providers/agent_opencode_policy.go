package providers

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
)

const openCodeSystemPrompt = "Transform the supplied conversation. Do not use tools."

var openCodeDisabledPlugins = []string{
	"-opencode.tool.*", "-opencode.tools", "-opencode.tools.*", "-opencode.config.instruction",
	"-opencode.config.skill", "-opencode.skill", "-opencode.config.mcp", "-opencode.config.command", "-opencode.config.reference",
}

func openCodeGuard(cwd string) string { return filepath.Join(cwd, "text-only-guard") }

func openCodeGuardReady(cwd string) string { return filepath.Join(cwd, "text-only-guard.ready") }

func openCodePolicy(action, resource, effect string) map[string]any {
	return map[string]any{"action": action, "resource": resource, "effect": effect}
}

func openCodeFixedPolicies(cwd string) []any {
	return []any{
		openCodePolicy("provider.use", "marro-probe-unavailable", "deny"),
		openCodePolicy("tool.use", "*", "deny"),
		openCodePolicy("integration.use", "*", "deny"),
		openCodePolicy("integration.use", "plugin:"+openCodeGuard(cwd), "allow"),
	}
}

func projectOpenCodePolicies(data map[string]any, env map[string]string, directory string) ([]any, error) {
	var experimental map[string]any
	if value, present := data["experimental"]; present {
		var ok bool
		experimental, ok = value.(map[string]any)
		if !ok {
			return nil, invalidOpenCodeProfile()
		}
	}
	var policies []any
	for _, config := range []map[string]any{experimental, data} {
		value, present := config["policies"]
		if !present {
			continue
		}
		list, ok := value.([]any)
		if !ok {
			return nil, invalidOpenCodeProfile()
		}
		for _, item := range list {
			policy, ok := item.(map[string]any)
			if !ok {
				return nil, invalidOpenCodeProfile()
			}
			if _, err := normalizeOpenCodeRefs(policy, env, directory); err != nil {
				return nil, err
			}
			action, _ := policy["action"].(string)
			if strings.Contains(action, "{file:") {
				return nil, invalidOpenCodeProfile()
			}
			if action != "provider.use" {
				continue
			}
			resource, ok := policy["resource"].(string)
			effect, _ := policy["effect"].(string)
			if !ok || (effect != "allow" && effect != "deny") {
				return nil, invalidOpenCodeProfile()
			}
			policies = append(policies, openCodePolicy(action, resource, effect))
		}
	}
	return policies, nil
}

func applyOpenCodeRestrictions(profile map[string]any, cwd string, v2 bool) error {
	profile["$schema"] = "https://opencode.ai/config.json"
	profile["mcp"] = map[string]any{}
	profile["instructions"] = []string{}
	profile["share"] = "disabled"
	profile["lsp"] = false
	profile["formatter"] = false
	if !v2 {
		deny := map[string]string{"*": "deny"}
		profile["permission"] = deny
		profile["agent"] = map[string]any{openCodeAgent: map[string]any{
			"mode": "primary", "permission": deny, "prompt": openCodeSystemPrompt,
		}}
		profile["plugin"] = []string{}
		profile["snapshot"] = false
		profile["autoupdate"] = false
		profile["compaction"] = map[string]bool{"auto": false, "prune": false}
		profile["experimental"] = map[string]bool{"openTelemetry": false, "continue_loop_on_deny": false}
		return nil
	}
	deny := []any{openCodePolicy("*", "*", "deny")}
	profile["permissions"] = deny
	profile["agents"] = map[string]any{openCodeAgent: map[string]any{
		"mode": "primary", "permissions": deny, "steps": 2, "system": openCodeSystemPrompt,
	}}
	profile["default_agent"] = openCodeAgent
	profile["update"] = "disable"
	profile["plugins"] = append(append([]string(nil), openCodeDisabledPlugins...), openCodeGuard(cwd))
	profile["skills"] = []string{}
	profile["snapshots"] = false
	profile["warming"] = false
	profile["compaction"] = map[string]bool{"auto": false}
	policies, _ := profile["policies"].([]any)
	profile["policies"] = append(policies, openCodeFixedPolicies(cwd)...)
	return writeOpenCodeGuard(cwd)
}

func writeOpenCodeGuard(cwd string) error {
	path, _ := json.Marshal(openCodeGuardReady(cwd))
	source := `import { writeFile } from "node:fs/promises";
export default { id: "marro.text-only", async setup(ctx) {
  const requested = new Set();
  await ctx.session.hook("model.request", event => {
    if (event.kind !== "primary" || requested.has(event.sessionID))
      throw new Error("Marro text-only request limit");
    requested.add(event.sessionID);
  });
  await ctx.session.hook("retry", event => { event.decision = {retry:false}; });
  await ctx.session.hook("context", event => { event.tools = {}; });
  await writeFile(` + string(path) + `, "ready", {mode:0o600});
} };
`
	if err := writeOpenCodeFile(filepath.Join(openCodeGuard(cwd), "server.mjs"), []byte(source)); err != nil {
		return err
	}
	return writeOpenCodeFile(filepath.Join(cwd, "config", "opencode", "service.json"), []byte(`{"disabled":true}`))
}

func openCodeJSONEqual(value, expected any) bool {
	left, err := json.Marshal(value)
	if err != nil {
		return false
	}
	right, err := json.Marshal(expected)
	return err == nil && bytes.Equal(left, right)
}

func openCodeConfigEmpty(value any) bool {
	switch item := value.(type) {
	case nil:
		return true
	case []any:
		return len(item) == 0
	case map[string]any:
		return len(item) == 0
	default:
		return false
	}
}

func checkOpenCodeEffectiveConfig(raw []byte, cwd string, v2 bool) error {
	var config map[string]any
	if v2 {
		var entries []struct {
			Type string
			Info map[string]any
		}
		if json.Unmarshal(raw, &entries) != nil {
			return invalidOpenCodeProfile()
		}
		documents := 0
		for _, entry := range entries {
			if entry.Type == "document" {
				documents++
				config = entry.Info
			}
		}
		if documents != 1 {
			return invalidOpenCodeProfile()
		}
	} else if json.Unmarshal(raw, &config) != nil {
		return invalidOpenCodeProfile()
	}
	if config["share"] != "disabled" || config["lsp"] != false || config["formatter"] != false ||
		!openCodeConfigEmpty(config["mcp"]) || !openCodeConfigEmpty(config["instructions"]) {
		return invalidOpenCodeProfile()
	}
	for _, key := range []string{"provider", "providers"} {
		if value, exists := config[key]; exists && !validOpenCodeProviders(value, v2) {
			return invalidOpenCodeProfile()
		}
	}
	if !v2 {
		agents, _ := config["agent"].(map[string]any)
		agent, _ := agents[openCodeAgent].(map[string]any)
		deny := map[string]string{"*": "deny"}
		if !openCodeJSONEqual(config["permission"], deny) || !openCodeJSONEqual(agent["permission"], deny) ||
			!openCodeConfigEmpty(config["plugin"]) || config["snapshot"] != false {
			return invalidOpenCodeProfile()
		}
		return nil
	}
	agents, _ := config["agents"].(map[string]any)
	agent, _ := agents[openCodeAgent].(map[string]any)
	deny := []any{openCodePolicy("*", "*", "deny")}
	policies, _ := config["policies"].([]any)
	fixed := openCodeFixedPolicies(cwd)
	plugins := append(append([]string(nil), openCodeDisabledPlugins...), openCodeGuard(cwd))
	if len(policies) < len(fixed) || !openCodeJSONEqual(policies[len(policies)-len(fixed):], fixed) ||
		!openCodeJSONEqual(config["permissions"], deny) || !openCodeJSONEqual(agent["permissions"], deny) ||
		!openCodeJSONEqual(agent["steps"], 2) || !openCodeJSONEqual(config["plugins"], plugins) ||
		!openCodeJSONEqual(config["compaction"], map[string]bool{"auto": false}) ||
		!openCodeConfigEmpty(config["skills"]) || config["snapshots"] != false || config["warming"] != false {
		return invalidOpenCodeProfile()
	}
	return nil
}
