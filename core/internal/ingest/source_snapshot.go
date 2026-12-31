package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/source"
)

func isOMP(spec *source.Definition, path string) bool {
	return spec.Kind() == source.OMP || (spec == nil && adapters.IsOMP(path))
}

func requiresSnapshot(agent, path string, spec *source.Definition) bool {
	return spec.Kind() == source.JSONL || (agent == "codex" && adapters.IsOrcaUsage(path)) || (agent == "pi" && isOMP(spec, path))
}

// Mapped logs and some native readers use whole-session snapshots. A
// producer can rewrite an earlier event, repeat counters, or use a task
// name for a worker file. Unchanged files still use the cursor fast path.
func (c *Collector) ingestSnapshot(ctx context.Context, cur index.SourceCursor, raw []byte, file RemoteFileStat) (bool, int, int, error) {
	spec := file.Spec
	lines, end, err := adapters.SplitCompleteJSONLLines(raw, false)
	if err != nil || len(lines) == 0 {
		return false, 0, 0, err
	}
	raw = raw[:end]
	mt := time.Unix(0, cur.MtimeNs)
	path, agent := cur.SourcePath, cur.Agent
	native := adapters.NativeIDFromPath(agent, path)
	var session *adapters.Session
	var facts []adapters.UsageFact
	if spec.Kind() == source.JSONL {
		session, facts, err = adapters.ParseMapped(spec, path, lines)
		if err != nil {
			return false, 0, 0, permanentFileError{err}
		}
		native = strings.TrimPrefix(session.ID, agent+":")
	} else if agent == "codex" {
		h, err := adapters.CodexSummaryFromReader(bytes.NewReader(raw), path, mt)
		if err != nil || h == nil || h.ID != adapters.MakeID(agent, native) {
			return false, 0, 0, err
		}
		session = &adapters.Session{Summary: *h}
	} else {
		headerID := adapters.PiSessionID(lines)
		if headerID == "" || !adapters.IsOMPTranscript(path) || (adapters.OMPWorkerParent(path) == "" && headerID != native) {
			return false, 0, 0, nil
		}
		native = headerID
		session, err = adapters.ParseSessionLines(agent, native, path, lines, mt, mt)
		if err != nil {
			return false, 0, 0, err
		}
	}
	previous, skip, err := c.previousSource(ctx, cur.HostID, agent, native, path)
	if err != nil {
		return false, 0, 0, err
	}
	id := adapters.MakeHostID(agent, cur.HostID, native)
	embeddedID := spec.Kind() == source.JSONL || (isOMP(spec, path) && adapters.OMPWorkerParent(path) != "")
	if embeddedID {
		if old, exists := file.inventory[previous]; cur.HostID != "local" && exists && previous != path {
			skip = preferSource(agent, RemoteFileStat{Path: previous, Spec: old}, RemoteFileStat{Path: path, Spec: spec})
		}
	}
	if !skip && spec.Kind() != source.JSONL {
		facts, err = adapters.RemoteUsage(agent, native, raw, mt)
		if err != nil {
			return false, 0, 0, err
		}
	}
	if spec.Revision() != "" {
		if err := c.checkSnapshot(ctx, cur.HostID, agent, path, id, !skip && len(facts) == 0); err != nil {
			return false, 0, 0, err
		}
	}
	if embeddedID {
		var token remoteCursorMeta
		if cur.CursorToken != "" {
			_ = json.Unmarshal([]byte(cur.CursorToken), &token)
		}
		token.Reader, token.Session = spec.Revision(), id
		rawToken, _ := json.Marshal(token)
		cur.CursorToken = string(rawToken)
		if skip {
			cur.ByteOffset, cur.LineCount, cur.SourceKind, cur.Status = end, int64(len(lines)), "jsonl", "active"
			return false, 0, 0, c.store.IngestBatch(ctx, index.IngestBatch{Cursors: []index.SourceCursor{cur}})
		}
	} else if cur.CursorToken == "" && spec.Revision() != "" {
		tok, _ := json.Marshal(cursorState{Reader: spec.Revision()})
		cur.CursorToken = string(tok)
	}
	if skip {
		return false, 0, 0, nil
	}
	if session.StartedAt.IsZero() && len(facts) != 0 {
		session.StartedAt = facts[0].Timestamp
	}
	batch := buildIngestBatch(cur.HostID, agent, native, id, path, cur.Inode, "jsonl", end, cur.FileSize, cur.MtimeNs, int64(len(lines)), cur.CursorToken, 0, session, mt)
	if len(session.Messages) == 0 && len(facts) == 0 {
		return false, 0, 0, c.store.IngestBatch(ctx, index.IngestBatch{Cursors: batch.Cursors})
	}
	c.appendUsage(&batch, id, cur.HostID, agent, facts)
	if agent == "codex" {
		// Journal messages and background counters can arrive in either order.
		// Keep the journal as the source for conversation detail.
		if adapters.IsOrcaJournal(previous) {
			batch.Sessions[0].SourcePath = previous
		}
		batch.ReplaceUsageFor = id
	} else {
		batch.ReplaceSessionData = true
	}
	batch.AfterRecordsHook = c.afterRecordsHook
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	return true, len(batch.Records), len(facts), nil
}

// Check every known copy, including files that never owned a session row.
// The existing cursor index also avoids scanning all sessions for each log.
func (c *Collector) checkSnapshot(ctx context.Context, host, agent, path, id string, dropsUsage bool) error {
	var conflict bool
	err := c.store.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM source_cursors
            WHERE host_id=? AND agent=? AND source_path=?
            AND CASE WHEN json_valid(cursor_token) THEN json_extract(cursor_token,'$.session') END <> ?)
        OR (? AND EXISTS(SELECT 1 FROM usage_events WHERE session_id=?))`, host, agent, path, id, dropsUsage, id).Scan(&conflict)
	if err != nil {
		return err
	}
	if conflict {
		return permanentFileError{fmt.Errorf("source identity or counters conflict with indexed data")}
	}
	return nil
}
