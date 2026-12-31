// Package source describes session discovery. Catalogs are data only. The
// executable readers, identity rules and SSH operations belong to Core.
package source

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	Codex       = "codex.v1"
	Claude      = "claude.v1"
	OpenCode    = "opencode.sqlite.v1"
	Pi          = "pi.v1"
	OMP         = "pi.omp.v1"
	Agy         = "agy.v1"
	T3          = "agy.t3.v1"
	Accounts    = "codex.accounts.v1"
	Counters    = "codex.counters.v1"
	OrcaCodex   = "codex.orca.v1"
	OrcaPi      = "pi.orca.v1"
	OrcaAgy     = "agy.orca.v1"
	JSONL       = "jsonl.v1"
	MaxBytes    = 512 << 10
	MaxLogBytes = 64 << 20
)

// Folder formats can be assigned directly in Settings. Other formats need
// an explicit mapping or a built-in, constrained database layout.
type FolderFormat struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var FolderFormats = []FolderFormat{
	{Codex, "Codex"}, {Claude, "Claude Code"}, {Pi, "Pi"}, {OMP, "OMP"}, {Agy, "Antigravity"},
}

type Catalog struct {
	Schema  int          `json:"schema"`
	Sources []Definition `json:"sources"`
}

// ChangedRemoteRoots is shared by preview and the SSH scheduler. A local
// folder, a label edit or a removal never requires a new remote read.
func (c *Catalog) ChangedRemoteRoots(previous *Catalog) int {
	var count int
	for _, def := range c.Sources {
		if def.HostID == "" {
			continue
		}
		for _, path := range def.Roots {
			if previous != nil && slices.ContainsFunc(previous.Sources, func(old Definition) bool {
				return old.HostID == def.HostID && old.Revision() == def.Revision() && slices.Contains(old.Roots, path)
			}) {
				continue
			}
			count++
		}
	}
	return count
}

// ID identifies this binding. Agent and native ID determine the session key.
// HostID is empty for local folders and explicit for SSH file collection.
type Definition struct {
	ID        string            `json:"id"`
	Client    string            `json:"client"`
	Format    string            `json:"format"`
	Roots     []string          `json:"roots"`
	HostID    string            `json:"host_id,omitempty"`
	Match     string            `json:"match,omitempty"`
	Namespace string            `json:"namespace,omitempty"`
	Usage     string            `json:"usage,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	revision  string
}

func (s *Definition) Kind() string {
	if s == nil {
		return ""
	}
	return s.Format
}
func (s *Definition) Revision() string {
	if s == nil {
		return ""
	}
	return s.revision
}
func (s *Definition) Agent() string {
	switch s.Kind() {
	case Codex, Accounts, Counters, OrcaCodex:
		return "codex"
	case Claude:
		return "claude"
	case Pi, OMP, OrcaPi:
		return "pi"
	case Agy, T3, OrcaAgy:
		return "agy"
	case OpenCode:
		return "opencode"
	case JSONL:
		return "custom-" + s.Namespace
	}
	return ""
}

//go:embed builtin.json
var builtinData []byte

var Builtin = func() Catalog {
	c, err := decode(builtinData)
	if err != nil {
		panic(err)
	}
	for i := range c.Sources {
		s := &c.Sources[i]
		if s.Agent() == "" || len(s.Roots) == 0 {
			panic("invalid built-in session source " + s.ID)
		}
	}
	return c
}()

func DefaultAgents() map[string]string {
	out := map[string]string{}
	for i := range Builtin.Sources {
		s := &Builtin.Sources[i]
		switch s.Format {
		case Codex, Claude, Agy, Pi, OpenCode:
			if out[s.Agent()] == "" {
				out[s.Agent()] = s.Roots[0]
			}
		}
	}
	return out
}

func Expand(home, path string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return filepath.Clean(path)
}

func decode(data []byte) (Catalog, error) {
	var c Catalog
	if len(data) > MaxBytes {
		return c, errors.New("source catalog exceeds 512 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	if dec.Decode(new(any)) != io.EOF || c.Schema != 1 || c.Sources == nil || len(c.Sources) > 128 {
		return c, errors.New("expected schema 1 and up to 128 sources")
	}
	return c, nil
}

var (
	keyPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	filePattern  = regexp.MustCompile(`^[a-zA-Z0-9_.*?-]{1,96}\.(jsonl|ndjson|log)$`)
	fieldPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+){0,11}$`)
	hostPattern  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
)

// Parse accepts no executable expressions or free-form commands. Reject
// ambiguous nested folders even when they have different source IDs.
func Parse(data []byte, home string) (Catalog, error) {
	c, err := decode(data)
	if err != nil {
		return Catalog{}, err
	}
	ids := map[string]bool{}
	for _, s := range Builtin.Sources {
		ids[s.ID] = true
	}
	folders := map[string][]string{}
	for i := range c.Sources {
		s := &c.Sources[i]
		if !keyPattern.MatchString(s.ID) || ids[s.ID] || len(s.Roots) == 0 || len(s.Roots) > 16 ||
			strings.TrimSpace(s.Client) == "" || len(s.Client) > 96 || strings.ContainsAny(s.Client, "\n\r\t") {
			return Catalog{}, fmt.Errorf("invalid or duplicate source at position %d", i+1)
		}
		ids[s.ID] = true
		if s.HostID == "local" {
			s.HostID = ""
		}
		if s.HostID != "" && (!hostPattern.MatchString(s.HostID) || strings.EqualFold(s.HostID, "local")) {
			return Catalog{}, fmt.Errorf("%s: invalid host ID", s.ID)
		}
		if err := s.validateFormat(); err != nil {
			return Catalog{}, fmt.Errorf("%s: %w", s.ID, err)
		}
		for _, path := range s.Roots {
			if (!filepath.IsAbs(path) && !strings.HasPrefix(path, "~/")) || strings.ContainsAny(path, "\x00\r\n\t") ||
				filepath.Clean(path) != path || path == "/" || path == "~" || len(path) > 4096 {
				return Catalog{}, fmt.Errorf("%s: expected a specific absolute or home-relative folder", s.ID)
			}
			if s.HostID == "" {
				path = Expand(home, path)
				if path == home || strings.HasPrefix(home, path+"/") {
					return Catalog{}, fmt.Errorf("%s: choose a session folder", s.ID)
				}
			}
			for _, other := range folders[s.HostID] {
				if Overlaps(path, other) {
					return Catalog{}, fmt.Errorf("%s: overlapping source folders", s.ID)
				}
			}
			folders[s.HostID] = append(folders[s.HostID], path)
		}
		// Moving a folder or editing a label never changes its parser.
		parser := Definition{Format: s.Format, Match: s.Match, Namespace: s.Namespace, Usage: s.Usage, Fields: s.Fields}
		raw, _ := json.Marshal(parser)
		s.revision = fmt.Sprintf("%x", sha256.Sum256(raw))[:16]
	}
	return c, nil
}

func Overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (s *Definition) validateFormat() error {
	if s.Format != JSONL {
		for _, kind := range FolderFormats {
			if kind.ID == s.Format && s.Match == "" && s.Namespace == "" && s.Usage == "" && len(s.Fields) == 0 {
				return nil
			}
		}
		return errors.New("unknown or incompatible folder format")
	}
	if s.Match == "" {
		s.Match = "*.jsonl"
	}
	if !keyPattern.MatchString(s.Namespace) || !filePattern.MatchString(s.Match) {
		return errors.New("invalid namespace or filename filter")
	}
	for key, field := range s.Fields {
		switch key {
		case "session_id", "event_id", "timestamp", "role", "text", "title", "cwd", "model", "provider", "input", "output", "total":
		default:
			return fmt.Errorf("unknown field %q", key)
		}
		if len(field) > 256 || !fieldPattern.MatchString(field) {
			return fmt.Errorf("invalid field path %q", field)
		}
	}
	f := s.Fields
	if f["session_id"] == "" || f["event_id"] == "" || f["timestamp"] == "" {
		return errors.New("session_id, event_id and timestamp are required")
	}
	if (f["text"] == "") != (f["role"] == "") {
		return errors.New("text and role must be paired")
	}
	if f["input"] == "" && f["output"] == "" && f["total"] == "" {
		if f["text"] == "" || s.Usage != "" {
			return errors.New("expected messages or usage fields")
		}
	} else if s.Usage != "event" && s.Usage != "cumulative" {
		return errors.New("specify event or cumulative usage")
	}
	return nil
}
