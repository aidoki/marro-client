// Package agentenv resolves Machine-local Agent executable and environment overrides.
// Values remain private to the owning Machine and are never rendered in errors.
package agentenv

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const MaxBytes = 128 << 10

var ErrInvalid = errors.New("Agent runtime configuration is invalid or inaccessible")
var ErrExecutable = errors.New("Agent executable is unavailable; check its configured absolute path and PATH")
var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type Config struct {
	ExecutablePath string            `json:"executable_path"`
	Environment    map[string]string `json:"environment"`
}

func KnownAgent(agent string) bool {
	return agent == "codex" || agent == "claude" || agent == "opencode" || agent == "pi"
}

func ValidVariable(name, value string) bool {
	return len(name) <= 128 && variableName.MatchString(name) && len(value) <= 16<<10 && !strings.ContainsRune(value, 0)
}

func validate(c Config) error {
	if len(c.Environment) > 128 || len(c.ExecutablePath) > 4096 || strings.ContainsAny(c.ExecutablePath, "\r\n\x00") {
		return ErrInvalid
	}
	for name, value := range c.Environment {
		if !ValidVariable(name, value) {
			return ErrInvalid
		}
	}
	if c.ExecutablePath != "" {
		if !filepath.IsAbs(c.ExecutablePath) {
			return ErrExecutable
		}
	}
	b, err := json.Marshal(c)
	if err != nil || len(b) > MaxBytes {
		return ErrInvalid
	}
	return nil
}

// Load pins each private state directory and rejects links before reading values.
// Missing configuration is the ordinary inherited-environment default.
func Load(home, agent string) (Config, error) {
	c := Config{Environment: map[string]string{}}
	if !KnownAgent(agent) {
		return c, ErrInvalid
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return c, ErrInvalid
	}
	defer func() { root.Close() }()
	for _, name := range []string{".local", "state", "marro", "harness-runtime"} {
		st, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		if err != nil || !st.IsDir() {
			return c, ErrInvalid
		}
		next, err := root.OpenRoot(name)
		if err != nil {
			return c, ErrInvalid
		}
		observed, err := next.Stat(".")
		if err != nil || !os.SameFile(st, observed) {
			next.Close()
			return c, ErrInvalid
		}
		root.Close()
		root = next
	}
	name := agent + ".json"
	before, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Size() > MaxBytes {
		return c, ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return c, ErrInvalid
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(before, st) || !st.Mode().IsRegular() || st.Size() > MaxBytes {
		return c, ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	after, statErr := f.Stat()
	if err != nil || statErr != nil || int64(len(b)) != st.Size() || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) || after.Mode() != st.Mode() {
		return c, ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.Decode(new(any)) != io.EOF || validate(c) != nil {
		return Config{}, ErrInvalid
	}
	if c.Environment == nil {
		c.Environment = map[string]string{}
	}
	return c, nil
}

// Merge applies later entries last and emits each variable exactly once.
func Merge(base []string, updates ...string) []string {
	values := map[string]string{}
	for _, pair := range append(append([]string{}, base...), updates...) {
		if key, value, ok := strings.Cut(pair, "="); ok {
			values[key] = value
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

func (c Config) Environ(base []string) []string {
	updates := make([]string, 0, len(c.Environment))
	for key, value := range c.Environment {
		updates = append(updates, key+"="+value)
	}
	return Merge(base, updates...)
}

func Value(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if name, value, ok := strings.Cut(env[i], "="); ok && name == key {
			return value
		}
	}
	return ""
}

func executable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

func Resolve(name string, env []string) (string, error) {
	if filepath.IsAbs(name) {
		if executable(name) {
			return name, nil
		}
		return "", ErrExecutable
	}
	if strings.ContainsAny(name, `/\`) {
		return "", ErrExecutable
	}
	for _, dir := range filepath.SplitList(Value(env, "PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, name)
		if executable(path) {
			return path, nil
		}
	}
	return "", ErrExecutable
}

func (c Config) Resolve(agent string, base []string) (string, error) {
	if c.ExecutablePath != "" {
		return Resolve(c.ExecutablePath, c.Environ(base))
	}
	return Resolve(agent, c.Environ(base))
}

// Current resolves one Agent for a caller running on its owning Machine.
func Current(agent string) (string, []string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, ErrInvalid
	}
	c, err := Load(home, agent)
	if err != nil {
		return "", nil, err
	}
	base := os.Environ()
	path, err := c.Resolve(agent, base)
	return path, c.Environ(base), err
}
