package ingest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

func openCodeFilename() string { return filepath.Base((adapters.OpenCode{}).DBPath()) }

type openCodeState struct {
	Schema      int
	Fingerprint string
	Versions    map[string]string
}

func openCodePrevious(cur *index.SourceCursor) openCodeState {
	var prev openCodeState
	if cur != nil && cur.Status == "active" {
		if err := json.Unmarshal([]byte(cur.CursorToken), &prev); err != nil || (prev.Schema != 1 && prev.Schema != 2) {
			return openCodeState{}
		}
	}
	return prev
}

func (c *Collector) ingestOpenCode(ctx context.Context, path string, cursor index.SourceCursor, cur *index.SourceCursor, force bool) (bool, int, int, error) {
	db := adapters.OpenCode{Path: path}
	prev := openCodePrevious(cur)
	if force {
		prev = openCodeState{}
	}
	state := openCodeState{Fingerprint: db.SourceFingerprint()}
	if prev.Schema != 1 && state.Fingerprint != "" && state.Fingerprint == prev.Fingerprint {
		return false, 0, 0, nil
	}
	if w, err := os.Stat(path + "-wal"); err == nil {
		cursor.WalMtimeNs = w.ModTime().UnixNano()
		cursor.WalSize = w.Size()
	}
	versions, err := db.Revisions(ctx, state.Fingerprint)
	if err != nil {
		return false, 0, 0, err
	}
	state.Versions = versions
	return c.commitOpenCode(ctx, db, cursor, prev, state)
}

// Only advance the source cursor after all changed sessions have committed. A retry
// after an interrupted pass is safe because messages and usage have stable IDs.
func (c *Collector) commitOpenCode(ctx context.Context, db adapters.OpenCode, cursor index.SourceCursor, prev, state openCodeState) (bool, int, int, error) {
	// Version 1 cursors already identify changed sessions. Only read headers
	// for unchanged ones so migration never replays their messages or usage.
	if prev.Schema == 1 {
		summaries, err := db.List()
		if err != nil {
			return false, 0, 0, err
		}
		roles := map[string]string{}
		for _, s := range summaries {
			roles[qualifySessionRef(cursor.HostID, s.ID)] = s.Structure.Role()
		}
		if err := c.store.RestoreRoles(ctx, roles); err != nil {
			return false, 0, 0, err
		}
	}
	records, usage, changed := 0, 0, false
	for native, version := range state.Versions {
		if prev.Versions[native] == version {
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, 0, 0, err
		}
		session, err := db.Get(native)
		if err != nil {
			return false, 0, 0, err
		}
		facts, err := adapters.ExtractUsageFacts("opencode", db.DBPath(), native, session.UpdatedAt)
		if err != nil {
			return false, 0, 0, err
		}
		canonical := adapters.MakeHostID("opencode", cursor.HostID, native)
		batch := buildIngestBatch(cursor.HostID, "opencode", native, canonical, cursor.SourcePath, cursor.Inode, "sqlite", 0, 0, 0, 0, "", 0, session, session.UpdatedAt)
		batch.Cursors = nil
		batch.ReplaceSessionData = session.Metadata["source_limited"] != true
		c.appendUsage(&batch, canonical, cursor.HostID, "opencode", facts)
		batch.AfterRecordsHook = c.afterRecordsHook
		if err := c.store.IngestBatch(ctx, batch); err != nil {
			return false, 0, 0, err
		}
		records += len(batch.Records)
		usage += len(batch.UsageEvents)
		changed = true
	}
	state.Schema = 2 // Includes session roles.
	token, err := json.Marshal(state)
	if err != nil {
		return false, 0, 0, err
	}
	cursor.CursorToken = string(token)
	cursor.Status = "active"
	if err := c.store.IngestBatch(ctx, index.IngestBatch{Cursors: []index.SourceCursor{cursor}}); err != nil {
		return false, 0, 0, err
	}
	return changed, records, usage, nil
}
