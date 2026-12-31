package ingest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"marro/core/internal/index"
	"marro/core/internal/source"
)

// CheckCatalog reserves the existing scope, including aliases of the same
// local folder. A rule cannot reinterpret already indexed files as a second
// agent. Removing a rule only stops future collection.
func (c *Collector) CheckCatalog(ctx context.Context, next *source.Catalog, dataDir string, targets []RemoteTarget) error {
	home, _ := os.UserHomeDir()
	resolvedHome := resolveExistingAncestor(home)
	reserved := map[string][]string{"": {dataDir}}
	for _, r := range c.baseRoots() {
		if r.HostID == "local" {
			reserved[""] = append(reserved[""], r.Root)
		}
	}
	// Reserve parent layouts even when no accounts have been created yet.
	if c.dynamicDefaults {
		for _, def := range source.Builtin.Sources {
			if def.Format == source.Accounts || def.Format == source.T3 {
				for _, path := range def.Roots {
					reserved[""] = append(reserved[""], source.Expand(home, path))
				}
			}
		}
	}
	for i, path := range reserved[""] {
		reserved[""][i] = resolveExistingAncestor(path)
	}
	for _, t := range targets {
		for _, r := range defaultRemoteRoots(t) {
			reserved[t.HostID] = append(reserved[t.HostID], r.Root)
		}
	}
	current := c.catalog.Load()
	for _, rule := range next.Sources {
		if current != nil {
			for _, old := range current.Sources {
				if old.ID == rule.ID && (old.Agent() != rule.Agent() || old.HostID != rule.HostID) {
					return fmt.Errorf("%s: a source cannot change its session namespace or host", rule.ID)
				}
			}
		}
		for _, raw := range rule.Roots {
			path := raw
			if rule.HostID == "" {
				path = source.Expand(home, path)
				if fi, err := os.Lstat(path); err == nil && !fi.IsDir() {
					return fmt.Errorf("%s: select a directory, not a file or symbolic link", rule.ID)
				}
				path = resolveExistingAncestor(path)
			}
			if rule.HostID == "" && (resolvedHome == path || strings.HasPrefix(resolvedHome, path+"/")) {
				return fmt.Errorf("%s: choose a session directory", rule.ID)
			}
			for _, old := range reserved[rule.HostID] {
				if old != "" && source.Overlaps(path, old) {
					return fmt.Errorf("%s: directory overlaps another session source or Marro data", rule.ID)
				}
			}
			reserved[rule.HostID] = append(reserved[rule.HostID], path)
			if rule.HostID == "" {
				var conflict bool
				err := c.store.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM source_cursors
                    WHERE host_id='local' AND agent<>? AND instr(source_path,?)=1)`, rule.Agent(), source.Expand(home, raw)+"/").Scan(&conflict)
				if err != nil {
					return err
				}
				if conflict {
					return fmt.Errorf("%s: directory already indexed under another session namespace", rule.ID)
				}
			}
		}
	}
	return nil
}

type SourcePreview struct {
	Files        int `json:"files"`
	New          int `json:"new"`
	Duplicates   int `json:"duplicates"`
	Replacements int `json:"replacements"`
	WithoutUsage int `json:"without_usage"`
	Errors       int `json:"errors"`
	Unavailable  int `json:"unavailable"`
	Remote       int `json:"remote"`
}

// PreviewCatalog runs changed local bindings with the real readers and an
// isolated index. No transfer, production cursor write or usage update.
func (c *Collector) PreviewCatalog(ctx context.Context, next *source.Catalog) (SourcePreview, error) {
	var result SourcePreview
	current := c.catalog.Load()
	var changed []SourceRoot
	result.Remote = next.ChangedRemoteRoots(current)
	existing := CatalogRoots(current, "local")
	for _, r := range CatalogRoots(next, "local") {
		old, ok := bindingForPath(existing, "local", r.Agent, r.Root)
		if ok && old.Root == r.Root && old.Spec.Revision() == r.Spec.Revision() {
			continue
		}
		if info, err := os.Lstat(r.Root); err != nil || !info.IsDir() {
			result.Unavailable++
			continue
		}
		changed = append(changed, r)
	}
	if len(changed) == 0 {
		return result, nil
	}
	sandbox, err := index.OpenClient(":memory:")
	if err != nil {
		return result, err
	}
	defer sandbox.Close()
	stats, err := NewCollector(sandbox, changed).SyncAll(ctx)
	if err != nil {
		return result, err
	}
	result.Files = stats.FilesMatched
	result.Duplicates = stats.FilesMatched - stats.FilesScanned
	result.Errors = stats.Errors
	rows, err := sandbox.DB().QueryContext(ctx, `SELECT session_id,agent,source_path,
        EXISTS (SELECT 1 FROM usage_events e WHERE e.session_id=s.session_id) FROM sessions s`)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	effective := slices.Concat(c.baseRoots(), CatalogRoots(next, "local"))
	var sessions int
	for rows.Next() {
		var id, agent, path, oldPath string
		var metered bool
		if err := rows.Scan(&id, &agent, &path, &metered); err != nil {
			return result, err
		}
		sessions++
		incoming, _ := bindingForPath(changed, "local", agent, path)
		if requiresSnapshot(agent, path, incoming.Spec) {
			if err := c.checkSnapshot(ctx, "local", agent, path, id, !metered); err != nil {
				var permanent permanentFileError
				if errors.As(err, &permanent) {
					result.Errors++
					continue
				}
				return result, err
			}
		}
		if !metered {
			result.WithoutUsage++
		}
		err := c.store.DB().QueryRowContext(ctx, "SELECT source_path FROM sessions WHERE session_id=?", id).Scan(&oldPath)
		if errors.Is(err, sql.ErrNoRows) {
			result.New++
			continue
		}
		if err != nil {
			return result, err
		}
		prior, active := bindingForPath(effective, "local", agent, oldPath)
		if oldPath == path || !active || !fileAvailable(oldPath) || preferSource(agent, RemoteFileStat{Path: path, Spec: incoming.Spec}, RemoteFileStat{Path: oldPath, Spec: prior.Spec}) {
			result.Replacements++
		} else {
			result.Duplicates++
		}
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	// Only count successfully parsed copies. Partial lines and unreadable
	// snapshots must not be reported as duplicates.
	var copies int
	if err := sandbox.DB().QueryRowContext(ctx, `SELECT count(*) FROM source_cursors c JOIN sessions s
        ON s.session_id=json_extract(c.cursor_token,'$.session') WHERE c.source_path<>s.source_path`).Scan(&copies); err != nil {
		return result, err
	}
	result.Duplicates += copies
	result.Errors += max(0, stats.FilesScanned-stats.Errors-sessions-copies)
	return result, nil
}

func fileAvailable(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
