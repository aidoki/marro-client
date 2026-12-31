package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/source"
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

// All native rollouts take precedence over Orca's counters-only copy.
func codexPriority(path string) int {
	if adapters.IsOrcaUsage(path) {
		return 3
	}
	if strings.Contains(filepath.ToSlash(path), "/archived_sessions/") {
		return 2
	}
	if strings.HasSuffix(path, ".jsonl") {
		return 0
	}
	return 1
}

// Archives are reporting sources only. Do not import transcript text into FTS.
func (c *Collector) ingestCodexArchive(ctx context.Context, path string, cur index.SourceCursor, info os.FileInfo, replace bool, spec *source.Definition) (bool, int, int, error) {
	summary, err := adapters.ReadCodexArchiveSummary(path)
	if err != nil {
		return false, 0, 0, err
	}
	if summary == nil {
		return false, 0, 0, nil
	}
	native := adapters.NativeIDFromPath("codex", cur.SourcePath)
	id := adapters.MakeHostID("codex", cur.HostID, native)
	var token string
	if spec.Revision() != "" {
		if summary.ID != adapters.MakeID("codex", native) {
			return false, 0, 0, permanentFileError{fmt.Errorf("mismatched Codex archive ID")}
		}
		raw, _ := json.Marshal(cursorState{Reader: spec.Revision()})
		token = string(raw)
	}
	facts, err := adapters.ExtractUsageFacts("codex", path, native, info.ModTime())
	if err != nil {
		return false, 0, 0, err
	}
	batch := buildIngestBatch(cur.HostID, "codex", native, id, cur.SourcePath, cur.Inode, "archive", info.Size(), info.Size(), info.ModTime().UnixNano(), 0, token, 0, &adapters.Session{Summary: *summary}, info.ModTime())
	c.appendUsage(&batch, id, cur.HostID, "codex", facts)
	batch.ReplaceUsageFor = id
	batch.ReplaceSessionData = replace
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	return true, 0, len(facts), nil
}
