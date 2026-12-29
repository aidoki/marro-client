package providers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"

	"slices"
	"strings"
	"unicode/utf8"
)

const openCodeConfigLimit = 1 << 20

var openCodeEnvRef = regexp.MustCompile(`\{env:([^}]+)\}`)
var openCodeFileRef = regexp.MustCompile(`\{file:([^{}]+)\}`)
var openCodeJSONCToken = regexp.MustCompile(`"(?:\\.|[^"\\])*"|//[^\r\n]*|(?s:/\*.*?\*/)`)

func invalidOpenCodeProfile() error {
	return fail("llm.not_configured", "OpenCode model configuration could not be isolated.")
}

func openCodeEnviron(environ []string) map[string]string {
	env := make(map[string]string, len(environ))
	for _, assignment := range environ {
		key, value, ok := strings.Cut(assignment, "=")
		if ok && key != "" {
			env[key] = value
		}
	}
	return env
}

func openCodeNativeHome(env map[string]string) string {

	return env["HOME"]
}

func openCodePath(path, home string) (string, error) {
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		path = filepath.Join(home, path[2:])
	}
	return filepath.Abs(path)
}

func openCodeNativePath(env map[string]string, key, home, fallback string) string {
	if value := env[key]; value != "" {
		return value
	}
	return filepath.Join(home, fallback)
}

func openCodePrivateEnv(cwd string, original map[string]string, v2, keepAuth bool) ([]string, error) {
	env := make(map[string]string, len(original))
	for key, value := range original {
		upper := strings.ToUpper(key)
		switch {
		case upper == "OPENCODE_API_KEY" && keepAuth:
		case upper == "OPENCODE_AUTH_CONTENT" && !v2 && keepAuth:
		case strings.HasPrefix(upper, "OPENCODE_"), strings.HasPrefix(upper, "OTEL_"):
			continue
		case slices.Contains([]string{"HOME", "USERPROFILE", "PWD", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}, upper):
			continue
		}
		env[key] = value
	}
	privateHome := filepath.Join(cwd, "home")
	privateRuntime := filepath.Join(cwd)
	if os.MkdirAll(privateHome, 0o700) != nil || os.MkdirAll(privateRuntime, 0o700) != nil {
		return nil, invalidOpenCodeProfile()
	}
	env["HOME"], env["USERPROFILE"], env["PWD"] = privateHome, privateHome, cwd
	for _, kind := range []string{"CONFIG", "DATA", "CACHE", "STATE"} {
		env["XDG_"+kind+"_HOME"] = filepath.Join(cwd, strings.ToLower(kind))
	}
	env["XDG_RUNTIME_DIR"] = privateRuntime
	env["OPENCODE_CONFIG_DIR"] = filepath.Join(cwd, "config", "opencode")
	for _, flag := range []string{"DISABLE_CLAUDE_CODE", "DISABLE_AUTOUPDATE", "DISABLE_MODELS_FETCH"} {
		env["OPENCODE_"+flag] = "1"
	}
	if v2 {
		env["OPENCODE_CONFIG_PROJECT_DISABLE"] = "1"
		env["OPENCODE_DISABLE_FFF"] = "1"
	} else {
		for _, flag := range []string{"PURE", "DISABLE_PROJECT_CONFIG", "DISABLE_CLAUDE_CODE_PROMPT", "DISABLE_CLAUDE_CODE_SKILLS", "DISABLE_AUTOCOMPACT", "DISABLE_PRUNE", "EXPERIMENTAL_DISABLE_FILEWATCHER"} {
			env["OPENCODE_"+flag] = "1"
		}
		env["OPENCODE_PERMISSION"] = `{"*":"deny"}`
	}
	output := make([]string, 0, len(env))
	for key, value := range env {
		output = append(output, key+"="+value)
	}
	return output, nil
}

func openCodeMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}

func checkOpenCodeManaged(env map[string]string, v2 bool) error {
	var managed []string
	system := "/Library/Application Support/opencode"
	preferences := "/Library/Managed Preferences"
	managed = append(managed, filepath.Join(preferences, "ai.opencode.managed.plist"))
	if current, err := user.Current(); err == nil {
		managed = append(managed, filepath.Join(preferences, current.Username, "ai.opencode.managed.plist"))
	}
	managed = append(managed, filepath.Join(system, "opencode.json"), filepath.Join(system, "opencode.jsonc"))
	if v2 {
		managed = append(managed, system)
	}
	for _, path := range managed {
		if !openCodeMissing(path) {
			return invalidOpenCodeProfile()
		}
	}
	return nil
}

func readOpenCodeFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > openCodeConfigLimit {
		return nil, invalidOpenCodeProfile()
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, invalidOpenCodeProfile()
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, openCodeConfigLimit+1))
	if err != nil || len(data) > openCodeConfigLimit || !utf8.Valid(data) {
		return nil, invalidOpenCodeProfile()
	}
	return data, nil
}

func writeOpenCodeFile(path string, data []byte) error {
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil || os.WriteFile(path, data, 0o600) != nil {
		return invalidOpenCodeProfile()
	}
	return nil
}

func decodeOpenCodeConfig(data []byte) (map[string]any, error) {
	if len(data) > openCodeConfigLimit || !utf8.Valid(data) {
		return nil, invalidOpenCodeProfile()
	}
	plain := openCodeJSONCToken.ReplaceAllFunc(data, func(token []byte) []byte {
		if token[0] == '/' {
			return []byte{' '}
		}
		return token
	})
	quoted, escaped := false, false
	for i, char := range plain {
		if quoted {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == '"' {
				quoted = false
			}
		} else if char == '"' {
			quoted = true
		} else if char == ',' {
			next := bytes.TrimLeft(plain[i+1:], " \t\r\n")
			if len(next) != 0 && (next[0] == ']' || next[0] == '}') {
				plain[i] = ' '
			}
		}
	}
	var dataObject map[string]any
	if json.Unmarshal(plain, &dataObject) != nil || dataObject == nil {
		return nil, invalidOpenCodeProfile()
	}
	return dataObject, nil
}

func mergeOpenCodeConfig(target, source map[string]any) {
	for key, value := range source {
		incoming, incomingObject := value.(map[string]any)
		current, currentObject := target[key].(map[string]any)
		if incomingObject && currentObject {
			mergeOpenCodeConfig(current, incoming)
		} else {
			target[key] = value
		}
	}
}

func normalizeOpenCodeRefs(value any, env map[string]string, directory string) (any, error) {
	// Resolve environment values before serialization so OpenCode receives them as JSON strings.
	switch item := value.(type) {
	case map[string]any:
		for key, field := range item {
			if strings.Contains(key, "{env:") || strings.Contains(key, "{file:") {
				return nil, invalidOpenCodeProfile()
			}
			normalized, err := normalizeOpenCodeRefs(field, env, directory)
			if err != nil {
				return nil, err
			}
			item[key] = normalized
		}
	case []any:
		for index, field := range item {
			normalized, err := normalizeOpenCodeRefs(field, env, directory)
			if err != nil {
				return nil, err
			}
			item[index] = normalized
		}
	case string:
		var invalid bool
		item = openCodeEnvRef.ReplaceAllStringFunc(item, func(ref string) string {
			literal := env[ref[5:len(ref)-1]]
			invalid = invalid || strings.Contains(literal, "{env:") || strings.Contains(literal, "{file:")
			return literal
		})
		if invalid || strings.Contains(item, "{env:") {
			return nil, invalidOpenCodeProfile()
		}
		item = openCodeFileRef.ReplaceAllStringFunc(item, func(ref string) string {
			path := ref[6 : len(ref)-1]
			if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
				path = filepath.Join(openCodeNativeHome(env), path[2:])
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(directory, path)
			}
			return "{file:" + path + "}"
		})
		return item, nil
	}
	return value, nil
}

func prepareOpenCodeProfile(cwd string, original map[string]string, v2 bool) ([]string, error) {
	if err := checkOpenCodeManaged(original, v2); err != nil {
		return nil, err
	}
	home := openCodeNativeHome(original)
	nativeRoot := filepath.Join(openCodeNativePath(original, "XDG_CONFIG_HOME", home, ".config"), "opencode")
	paths := []string{}
	root := nativeRoot
	if v2 && original["OPENCODE_CONFIG_DIR"] != "" {
		var err error
		root, err = openCodePath(original["OPENCODE_CONFIG_DIR"], home)
		if err != nil {
			return nil, invalidOpenCodeProfile()
		}
	}
	if !v2 {
		if !openCodeMissing(filepath.Join(root, "config")) {
			return nil, invalidOpenCodeProfile()
		}
		paths = append(paths, filepath.Join(root, "config.json"))
	}
	paths = append(paths, filepath.Join(root, "opencode.json"), filepath.Join(root, "opencode.jsonc"))
	if path := original["OPENCODE_CONFIG"]; path != "" {
		explicit, err := openCodePath(path, home)
		if err != nil || openCodeMissing(explicit) {
			return nil, invalidOpenCodeProfile()
		}
		paths = append(paths, explicit)
	}
	if !v2 && original["OPENCODE_CONFIG_DIR"] != "" {
		dir, err := openCodePath(original["OPENCODE_CONFIG_DIR"], home)
		if err != nil {
			return nil, invalidOpenCodeProfile()
		}
		paths = append(paths, filepath.Join(dir, "opencode.json"), filepath.Join(dir, "opencode.jsonc"))
	}
	profile := map[string]any{}
	seen := map[string]bool{}
	for _, path := range paths {
		if (v2 && seen[path]) || openCodeMissing(path) {
			continue
		}
		seen[path] = true
		raw, err := readOpenCodeFile(path)
		if err != nil {
			return nil, err
		}
		if err := projectOpenCodeConfig(profile, raw, original, filepath.Dir(path), v2); err != nil {
			return nil, err
		}
	}
	if inline := original["OPENCODE_CONFIG_CONTENT"]; inline != "" {
		dir, err := os.Getwd()
		if err != nil {
			return nil, invalidOpenCodeProfile()
		}
		if err := projectOpenCodeConfig(profile, []byte(inline), original, dir, v2); err != nil {
			return nil, err
		}
	}
	for _, key := range []string{"provider", "providers"} {
		if value, exists := profile[key]; exists && !validOpenCodeProviders(value, v2) {
			return nil, invalidOpenCodeProfile()
		}
	}
	if err := applyOpenCodeRestrictions(profile, cwd, v2); err != nil {
		return nil, err
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return nil, invalidOpenCodeProfile()
	}
	if err := writeOpenCodeFile(filepath.Join(cwd, "config", "opencode", "opencode.json"), data); err != nil {
		return nil, err
	}
	if !v2 {
		if err := openCodeV1NativeState(cwd, original, home); err != nil {
			return nil, err
		}
	}
	return openCodePrivateEnv(cwd, original, v2, true)
}

func projectOpenCodeConfig(profile map[string]any, raw []byte, env map[string]string, directory string, v2 bool) error {
	data, err := decodeOpenCodeConfig(raw)
	if err != nil {
		return err
	}
	if _, ok := data["providers"]; ok && !v2 {
		return invalidOpenCodeProfile()
	}
	keys := []string{"model", "provider", "enabled_providers", "disabled_providers", "small_model"}
	if v2 {
		keys[len(keys)-1] = "providers"
		policies, err := projectOpenCodePolicies(data, env, directory)
		if err != nil {
			return err
		}
		existing, _ := profile["policies"].([]any)
		profile["policies"] = append(policies, existing...)
	}
	projected := map[string]any{}
	for _, key := range keys {
		if value, ok := data[key]; ok {
			normalized, err := normalizeOpenCodeRefs(value, env, directory)
			if err != nil {
				return err
			}
			projected[key] = normalized
		}
	}
	mergeOpenCodeConfig(profile, projected)
	return nil
}

func openCodeV1NativeState(cwd string, env map[string]string, home string) error {
	// Native v1 authentication may refresh the public auth file through this link.
	data := openCodeNativePath(env, "XDG_DATA_HOME", home, ".local/share")
	auth := filepath.Join(data, "opencode", "auth.json")
	if !openCodeMissing(auth) {
		absolute, err := filepath.Abs(auth)
		if err != nil {
			return invalidOpenCodeProfile()
		}
		resolved, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return invalidOpenCodeProfile()
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			return invalidOpenCodeProfile()
		}
		target := filepath.Join(cwd, "data", "opencode", "auth.json")
		if os.MkdirAll(filepath.Dir(target), 0o700) != nil || os.Symlink(resolved, target) != nil {
			return invalidOpenCodeProfile()
		}
	}
	state := openCodeNativePath(env, "XDG_STATE_HOME", home, ".local/state")
	recent := filepath.Join(state, "opencode", "model.json")
	if !openCodeMissing(recent) {
		data, err := readOpenCodeFile(recent)
		if err != nil {
			return err
		}
		return writeOpenCodeFile(filepath.Join(cwd, "state", "opencode", "model.json"), data)
	}
	return nil
}

var openCodeV1Packages = []string{
	"@ai-sdk/amazon-bedrock", "@ai-sdk/amazon-bedrock/mantle", "@ai-sdk/anthropic", "@ai-sdk/azure", "@ai-sdk/google", "@ai-sdk/google-vertex",
	"@ai-sdk/google-vertex/anthropic", "@ai-sdk/openai", "@ai-sdk/openai-compatible", "@openrouter/ai-sdk-provider", "@ai-sdk/xai",
	"@ai-sdk/mistral", "@ai-sdk/groq", "@ai-sdk/deepinfra", "@ai-sdk/cerebras", "@ai-sdk/cohere", "@ai-sdk/gateway", "@ai-sdk/togetherai",
	"@ai-sdk/perplexity", "@ai-sdk/vercel", "@ai-sdk/alibaba", "gitlab-ai-provider", "@ai-sdk/github-copilot", "venice-ai-sdk-provider",
}

var openCodeV2Packages = []string{
	"anthropic", "anthropic-compatible", "openai", "openai/chat", "openai/responses", "openai-compatible", "deepseek", "openrouter",
	"google", "google-vertex", "azure", "azure/chat", "azure/responses",
}

func validOpenCodeProviders(value any, v2 bool) bool {
	providers, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, item := range providers {
		provider, ok := item.(map[string]any)
		if !ok || !validOpenCodeProviderEntry(provider, v2) {
			return false
		}
		if value, exists := provider["models"]; exists {
			models, ok := value.(map[string]any)
			if !ok {
				return false
			}
			for _, item := range models {
				model, ok := item.(map[string]any)
				if !ok || !validOpenCodeProviderEntry(model, v2) {
					return false
				}
			}
		}
	}
	return true
}

func validOpenCodeProviderEntry(entry map[string]any, v2 bool) bool {
	selectors := []map[string]any{entry}
	if nested, exists := entry["provider"]; exists {
		object, ok := nested.(map[string]any)
		if !ok {
			return false
		}
		selectors = append(selectors, object)
	}
	for _, selector := range selectors {
		for _, field := range []string{"package", "npm"} {
			value := selector[field]
			if value == nil {
				continue
			}
			name, ok := value.(string)
			if !ok {
				return false
			}
			if v2 {
				short, ok := strings.CutPrefix(name, "@opencode/ai/providers/")
				if !ok || !slices.Contains(openCodeV2Packages, short) {
					return false
				}
			} else if !slices.Contains(openCodeV1Packages, name) {
				return false
			}
		}
	}
	return true
}
