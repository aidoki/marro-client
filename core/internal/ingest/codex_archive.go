package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

func codexArchiveRoot(root string) string {
	if filepath.Base(root) != "sessions" {
		return ""
	}
	return filepath.Join(filepath.Dir(root), "archived_sessions")
}

func codexArchive(path string) bool {
	return strings.Contains(filepath.ToSlash(path), "/archived_sessions/") || strings.HasSuffix(path, ".jsonl.zst")
}

// Prefer live JSONL over compressed copies, and either over archived_sessions.
func codexPriority(path string) int {
	if strings.Contains(filepath.ToSlash(path), "/archived_sessions/") {
		return 2
	}
	if strings.HasSuffix(path, ".jsonl") {
		return 0
	}
	return 1
}

func preferredRollouts[T any](files []T, path func(T) string) []T {
	byID := map[string]int{}
	out := files[:0]
	for _, f := range files {
		name := path(f)
		native := adapters.NativeIDFromPath("codex", name)
		if i, ok := byID[native]; ok {
			if codexPriority(name) < codexPriority(path(out[i])) {
				out[i] = f
			}
			continue
		}
		byID[native] = len(out)
		out = append(out, f)
	}
	return out
}

// Archives are reporting sources only. Do not import transcript text into FTS.
func (c *Collector) ingestCodexArchive(ctx context.Context, path string, cur index.SourceCursor, info os.FileInfo) (bool, int, int, error) {
	summary, err := adapters.ReadCodexArchiveSummary(path)
	if err != nil {
		return false, 0, 0, err
	}
	if summary == nil {
		return false, 0, 0, nil
	}
	native := adapters.NativeIDFromPath("codex", cur.SourcePath)
	id := adapters.MakeHostID("codex", cur.HostID, native)
	if cur.HostID == "local" {
		existing, err := c.store.GetSession(ctx, id)
		if err != nil {
			return false, 0, 0, err
		}
		if existing != nil && codexPriority(existing.SourcePath) < codexPriority(cur.SourcePath) {
			if _, err := os.Stat(existing.SourcePath); err == nil {
				return false, 0, 0, nil
			}
		}
	}
	facts, err := adapters.ExtractUsageFacts("codex", path, native, info.ModTime())
	if err != nil {
		return false, 0, 0, err
	}
	batch := buildIngestBatch(cur.HostID, "codex", native, id, cur.SourcePath, cur.Inode, "archive", info.Size(), info.Size(), info.ModTime().UnixNano(), 0, "", 0, &adapters.Session{Summary: *summary}, info.ModTime())
	c.appendUsage(&batch, id, cur.HostID, "codex", facts)
	batch.ReplaceUsageFor = id
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	return true, 0, len(facts), nil
}
