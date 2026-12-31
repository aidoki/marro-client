package ingest

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/source"
)

// Older indexes could track both Antigravity transcripts. Watch events
// can also leave two active counter files until the next complete scan.
// Rebuild the winning file once, even when it has not changed.
func groupCursors(cursors []index.SourceCursor) (map[string][]index.SourceCursor, map[string]bool) {
	byPath := map[string][]index.SourceCursor{}
	first, replay := map[string]string{}, map[string]bool{}
	for _, cur := range cursors {
		path := cur.SourcePath
		byPath[path] = append(byPath[path], cur)
		if cur.Agent == "agy" || (cur.Agent == "codex" && adapters.IsOrcaUsage(path)) {
			id := adapters.NativeIDFromPath(cur.Agent, path)
			if prev := first[id]; prev != "" && prev != path {
				replay[path], replay[prev] = true, true
			}
			first[id] = path
		}
	}
	return byPath, replay
}

// Use the same deterministic choice for a full scan and an out-of-order
// file notification. Compare only files with the same host, agent and ID.
func sourcePriority(agent, path string, spec *source.Definition) int {
	switch agent {
	case "codex":
		return codexPriority(path)
	case "agy":
		rank := 0
		if !strings.HasPrefix(filepath.Base(path), "transcript_full.jsonl") {
			rank += 2
		}
		if strings.Contains(filepath.ToSlash(path), "/agy-sessions/") {
			rank++
		}
		return rank
	case "pi":
		if spec.Kind() == source.OMP || (spec == nil && adapters.IsOMP(path)) {
			return 1
		}
	}
	return 0
}

func preferSource(agent string, a, b RemoteFileStat) bool {
	x, y := sourcePriority(agent, a.Path, a.Spec), sourcePriority(agent, b.Path, b.Spec)
	if x != y {
		return x < y
	}
	if (a.Spec.Revision() == "") != (b.Spec.Revision() == "") {
		return a.Spec.Revision() == ""
	}
	return a.Path < b.Path
}

// Choose by native identity only where it can be known without reading a
// header. Names of tasks and arbitrary mapped files need not be unique.
func preferredSources(agent string, files []RemoteFileStat) []RemoteFileStat {
	byID := map[string]int{}
	out := files[:0]
	for _, f := range files {
		if !matchesAgentPath(agent, f.Path, f.Spec) {
			continue
		}
		native := adapters.NativeIDFromPath(agent, f.Path)
		if adapters.IsOrcaJournal(f.Path) || f.Spec.Kind() == source.JSONL || (isOMP(f.Spec, f.Path) && adapters.OMPWorkerParent(f.Path) != "") {
			native = f.Path
		}
		if i, ok := byID[native]; ok {
			if preferSource(agent, f, out[i]) {
				out[i] = f
			}
			continue
		}
		byID[native] = len(out)
		out = append(out, f)
	}
	return out
}

// A watch notification contains only one path, not a complete inventory.
// Never let a late write to a fallback displace a preferred file that exists.
// Remote inventories have already selected the winning file.
func (c *Collector) previousSource(ctx context.Context, hostID, agent, native, path string) (previous string, skip bool, err error) {
	if agent == "opencode" {
		return "", false, nil
	}
	existing, err := c.store.GetSession(ctx, adapters.MakeHostID(agent, hostID, native))
	if err != nil || existing == nil {
		return "", false, err
	}
	previous = existing.SourcePath
	if hostID != "local" {
		return previous, false, nil
	}
	preferredFile := func(candidate string) bool {
		if candidate == "" || candidate == path {
			return false
		}
		r, ok := bindingForPath(c.localRoots(), hostID, agent, candidate)
		if !ok && c.dynamicDefaults {
			r, ok = bindingForPath(c.effectiveRoots(), hostID, agent, candidate)
		}
		if !ok || !matchesAgentPath(agent, candidate, r.Spec) {
			return false
		}
		prior := RemoteFileStat{Path: candidate, Spec: r.Spec}
		current, _ := bindingForPath(c.localRoots(), hostID, agent, path)
		incoming := RemoteFileStat{Path: path, Spec: current.Spec}
		if !preferSource(agent, prior, incoming) {
			return false
		}
		return fileAvailable(candidate)
	}
	if !adapters.IsOrcaJournal(previous) {
		return previous, preferredFile(previous), nil
	}
	// The journal owns the source path, so check the configured counter
	// directories independently when both Orca installations have a copy.
	if adapters.IsOrcaUsage(path) {
		for _, r := range c.localRoots() {
			if r.HostID == hostID && r.Agent == agent && adapters.IsOrcaUsageDir(r.Root) && preferredFile(filepath.Join(r.Root, filepath.Base(path))) {
				return previous, true, nil
			}
		}
	}
	return previous, skip, nil
}

func replacesOrca(agent, previous string) bool {
	return agent == "codex" && (adapters.IsOrcaJournal(previous) || adapters.IsOrcaUsage(previous))
}

// A filename can be arbitrary when an ID is stored inside the log. Remember
// the parsed session on its cursor. A surviving copy is replayed exactly once
// when its previously preferred source disappears, even if it is unchanged.
func (c *Collector) prepareCopies(ctx context.Context, host, agent string, files []RemoteFileStat, cursors []index.SourceCursor, replay map[string]bool) error {
	if !strings.HasPrefix(agent, "custom-") && agent != "pi" {
		return nil
	}
	present := make(map[string]*source.Definition, len(files))
	for _, f := range files {
		present[f.Path] = f.Spec
	}
	for i := range files {
		files[i].inventory = present
	}
	if len(cursors) == 0 {
		return nil
	}
	bySession := map[string][]string{}
	for _, cur := range cursors {
		if _, ok := present[cur.SourcePath]; !ok {
			continue
		}
		var token struct {
			Session string `json:"session"`
		}
		if json.Unmarshal([]byte(cur.CursorToken), &token) == nil && token.Session != "" {
			bySession[token.Session] = append(bySession[token.Session], cur.SourcePath)
		}
	}
	if len(bySession) == 0 {
		return nil
	}
	rows, err := c.store.DB().QueryContext(ctx, "SELECT session_id,source_path FROM sessions WHERE host_id=? AND agent=?", host, agent)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, owner string
		if err := rows.Scan(&id, &owner); err != nil {
			return err
		}
		if _, ok := present[owner]; ok {
			continue
		}
		for _, path := range bySession[id] {
			replay[path] = true
		}
	}
	return rows.Err()
}
