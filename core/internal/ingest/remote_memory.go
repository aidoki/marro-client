package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

// The remote inode is the only cursor. Commit the framing and parser state
// with the records so a failed batch can retry the exact same byte range.
func (p *SSHPuller) ingestRemote(ctx context.Context, t RemoteTarget, agent string, f RemoteFileStat, cur *index.SourceCursor, prev remoteCursorMeta, raw []byte, overlap int64, fullHash string) (bool, int, int, error) {
	var offset, lineCount int64
	var state cursorState
	if overlap > 0 {
		offset, lineCount, state = cur.ByteOffset, cur.LineCount, prev.State
	}
	n := f.Size - offset + overlap
	if n < overlap || int64(len(raw)) < n {
		return false, 0, 0, fmt.Errorf("short SSH file read")
	}
	raw = raw[:n]
	if requiresSnapshot(agent, f.Path, f.Spec) {
		meta, err := json.Marshal(remoteCursorMeta{Root: f.root, Reader: f.Spec.Revision(), ContentHash: fullHash, RecheckOnce: isCoarseActiveMtime(f.MtimeNs)})
		if err != nil {
			return false, 0, 0, err
		}
		return p.collector.ingestSnapshot(ctx, index.SourceCursor{HostID: t.HostID, Agent: agent, SourcePath: f.Path, Inode: f.Inode, FileSize: f.Size, MtimeNs: f.MtimeNs, CursorToken: string(meta)}, raw, f)
	}
	lines, consumed, err := adapters.RemoteLines(f.Path, raw[overlap:])
	if err != nil {
		return false, 0, 0, err
	}
	if consumed == 0 {
		return false, 0, 0, nil
	}
	kind := sourceKindFromPath(f.Path)
	native := adapters.NativeIDFromPath(agent, f.Path)
	if offset == 0 {
		if err := adapters.CheckFolderLog(f.Spec, native, lines); err != nil {
			return false, 0, 0, err
		}
	}
	id := adapters.MakeHostID(agent, t.HostID, native)
	mt := time.Unix(0, f.MtimeNs)
	meta := remoteCursorMeta{Root: f.root, Reader: f.Spec.Revision(), ContentHash: fullHash, RecheckOnce: kind == "jsonl" && isCoarseActiveMtime(f.MtimeNs)}
	var data []byte
	if kind == "archive" {
		consumed = f.Size
		data = bytes.Join(lines, []byte("\n"))
	} else {
		end := overlap + consumed
		data = raw[overlap:end]
		meta.State.TailHash = sha256Hex(raw[max(0, end-512):end])
	}
	if prev.Recount && cur != nil && cur.FileSize == f.Size && cur.MtimeNs == f.MtimeNs && cur.ByteOffset == f.Size && !prev.RecheckOnce && !meta.RecheckOnce {
		facts, err := adapters.RemoteUsage(agent, native, data, mt)
		if err != nil {
			return false, 0, 0, err
		}
		return p.collector.commitUsageRecount(ctx, *cur, id, facts)
	}
	var session *adapters.Session
	archive := agent == "codex" && codexArchive(f.Path) && !strings.HasSuffix(f.Path, ".gz")
	if archive {
		h, e := adapters.CodexSummaryFromReader(bytes.NewReader(data), f.Path, mt)
		if e != nil || h == nil {
			return false, 0, 0, e
		}
		session = &adapters.Session{Summary: *h}
	} else {
		session, meta.State.PendingCalls, err = adapters.ParseSessionLinesWithState(agent, native, p.mirrorFilePath(t.HostID, agent, f.Path, f.Inode), lines, int(lineCount)+1, state.PendingCalls, mt, mt)
		if err != nil {
			return false, 0, 0, err
		}
	}
	meta.State.Seq = state.Seq + len(session.Records)
	token, err := json.Marshal(meta)
	if err != nil {
		return false, 0, 0, err
	}
	end := offset + consumed
	batch := buildIngestBatch(t.HostID, agent, native, id, f.Path, f.Inode, kind, end, f.Size, f.MtimeNs, lineCount+int64(len(lines)), string(token), state.Seq, session, mt)
	var facts []adapters.UsageFact
	var next *adapters.CodexBaseline
	recount := offset > 0 && agent == "claude" && bytes.Contains(data, []byte("forkedFrom"))
	if agent == "codex" {
		var base *adapters.CodexBaseline
		if offset > 0 && !prev.Recount {
			base = p.collector.counters.take(id, cur, state.TailHash)
		}
		recount = offset > 0 && base == nil && (prev.Recount || bytes.Contains(data, []byte("token_count")) || bytes.Contains(data, []byte("token_usage_record")))
		if offset == 0 || base != nil {
			facts, next, err = adapters.CodexUsage(bytes.NewReader(data), native, mt, base)
			if errors.Is(err, adapters.ErrReprice) {
				recount = true
			} else if err != nil {
				return false, 0, 0, err
			}
		}
	}
	if recount {
		if agent == "codex" {
			cmd := fmt.Sprintf(`LC_ALL=C awk -v last=%d '/token_count|token_usage_record|session_meta|turn_context|thread_settings_applied/ {print} NR==last {exit} END {if(NR<last)exit 1}' %s`, lineCount+int64(len(lines)), shellQuote(f.Path))
			data, err = p.runner.Run(ctx, t.SSHAlias, cmd)
		} else {
			data, err = p.fetchRemoteBytes(ctx, t.SSHAlias, f.Path, 0)
			if err == nil && int64(len(data)) < end {
				return false, 0, 0, fmt.Errorf("short SSH usage read")
			}
			if err == nil {
				data = data[:end]
			}
		}
		if err != nil {
			return false, 0, 0, err
		}
	}
	if agent != "codex" {
		facts, err = adapters.RemoteUsage(agent, native, data, mt)
	} else if recount {
		facts, next, err = adapters.CodexUsage(bytes.NewReader(data), native, mt, nil)
	}
	if err != nil {
		return false, 0, 0, err
	}
	p.collector.appendUsage(&batch, id, t.HostID, agent, facts)
	batch.ReplaceSessionData = offset == 0 && (agent == "agy" || agent == "pi")
	if offset == 0 && agent == "codex" {
		previous, _, err := p.collector.previousSource(ctx, t.HostID, agent, native, f.Path)
		if err != nil {
			return false, 0, 0, err
		}
		batch.ReplaceSessionData = replacesOrca(agent, previous)
	}
	checks, err := p.store.Checks(ctx, id)
	if err != nil {
		return false, 0, 0, err
	}
	if offset > 0 && checks != nil {
		return false, 0, 0, fmt.Errorf("retained session requires full read")
	}
	if checks != nil || recount || prev.Recount || archive || (offset == 0 && agent == "codex" && len(facts) > 0) {
		batch.ReplaceUsageFor = id
	}
	batch.AfterRecordsHook = p.collector.afterRecordsHook
	if err := p.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	if next != nil && !archive {
		p.collector.counters.save(id, batch.Cursors[0], meta.State.TailHash, next)
	}
	return true, len(batch.Records), len(batch.UsageEvents), nil
}
