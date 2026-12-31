package ingest

import (
	"os"
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/source"
)

// Existing environment overrides replace all built-in roots for that agent.
// Explicitly registered folders are additional, per-machine choices.
func DefaultLocalRoots() []SourceRoot {
	home, _ := os.UserHomeDir()
	override := map[string]string{}
	if os.Getenv("MARRO_CODEX_HOME") != "" || os.Getenv("CODEX_HOME") != "" {
		override["codex"] = (adapters.Codex{}).Root()
	}
	if os.Getenv("MARRO_CLAUDE_HOME") != "" || os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		override["claude"] = (adapters.Claude{}).Root()
	}
	if os.Getenv("MARRO_PI_HOME") != "" || os.Getenv("PI_CODING_AGENT_DIR") != "" {
		override["pi"] = (adapters.Pi{}).Root()
	}
	if strings.TrimSpace(os.Getenv("MARRO_AGY_HOME")) != "" || strings.TrimSpace(os.Getenv("ANTIGRAVITY_HOME")) != "" {
		override["agy"] = (adapters.Agy{}).CollectionRoots()[0]
	}
	if os.Getenv("MARRO_OPENCODE_DB") != "" || os.Getenv("XDG_DATA_HOME") != "" {
		override["opencode"] = (adapters.OpenCode{}).DBPath()
	}
	var entries []SourceRoot
	defaults := source.DefaultAgents()
	for i := range source.Builtin.Sources {
		def := &source.Builtin.Sources[i]
		var paths []string
		if path := override[def.Agent()]; path != "" {
			if def.Roots[0] != defaults[def.Agent()] {
				continue
			}
			paths = []string{path}
			if def.Format == source.Pi && adapters.IsOMP(filepath.Join(path, "session")) {
				def = &source.Definition{Format: source.OMP, Client: "OMP", ID: "omp.override"}
			}
		} else {
			paths = def.LocalPaths(home)
		}
		for _, path := range paths {
			if def.Format == source.OpenCode {
				path = filepath.Dir(path)
			}
			entries = append(entries, SourceRoot{"local", def.Agent(), path, def})
			if def.Format == source.Codex {
				if archive := codexArchiveRoot(path); archive != "" {
					entries = append(entries, SourceRoot{"local", "codex", archive, def})
				}
			}
		}
	}
	return entries
}

func CatalogRoots(catalog *source.Catalog, host string) []SourceRoot {
	if catalog == nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	var roots []SourceRoot
	for i := range catalog.Sources {
		def := &catalog.Sources[i]
		scope := def.HostID
		if scope == "" {
			scope = "local"
		}
		if scope != host {
			continue
		}
		for _, raw := range def.Roots {
			path := raw
			if host == "local" {
				path = source.Expand(home, raw)
			}
			roots = append(roots, SourceRoot{host, def.Agent(), path, def})
		}
	}
	return roots
}

// SetCatalog publishes an immutable snapshot. A new catalog never changes
// the built-in definitions or the keys of the existing index.
func (c *Collector) SetCatalog(catalog *source.Catalog) {
	c.catalog.Store(catalog)
	select {
	case c.rootsChanged <- struct{}{}:
	default:
	}
}

func (c *Collector) baseRoots() []SourceRoot {
	if c.dynamicDefaults {
		return DefaultLocalRoots()
	}
	return c.roots
}

func (c *Collector) localRoots() []SourceRoot {
	return c.withExtraRoots(c.roots)
}

func (c *Collector) withExtraRoots(base []SourceRoot) []SourceRoot {
	extra := CatalogRoots(c.catalog.Load(), "local")
	if len(extra) == 0 {
		return base
	}
	return append(base[:len(base):len(base)], extra...)
}

// An absolute SSH path cannot be matched to a home-relative rule by suffix.
// The inventory saves the exact root and parser that produced each cursor.
func (c *Collector) remoteDefinition(host, agent string, meta remoteCursorMeta) *source.Definition {
	for _, r := range CatalogRoots(c.catalog.Load(), host) {
		if r.Agent == agent && r.Root == meta.Root && r.Spec.Revision() == meta.Reader {
			return r.Spec
		}
	}
	return nil
}

func bindingForPath(roots []SourceRoot, host, agent, path string) (SourceRoot, bool) {
	for _, r := range roots {
		if r.HostID == host && r.Agent == agent && r.Root != "" && (r.Root == path || strings.HasPrefix(path, r.Root+"/")) {
			return r, true
		}
	}
	return SourceRoot{}, false
}
