package ingest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/source"
)

// TrajectoryRecord is only used by the detail endpoint. Inputs never enter the index.
type TrajectoryRecord struct {
	index.RecordRow
	Unavailable  bool    `json:"SourceUnavailable,omitempty"`
	CallID       string  `json:"CallID,omitempty"`
	ParentCallID string  `json:"ParentCallID,omitempty"`
	ToolInput    *string `json:"ToolInput,omitempty"`
	ActivityID   *string `json:"ActivityID,omitempty"`
	StepID       *string `json:"StepID,omitempty"`
	TurnID       *string `json:"TurnID,omitempty"`
	StartMS      *int64  `json:"StartMS,omitempty"`
	EndMS        *int64  `json:"EndMS,omitempty"`
	TimingScope  string  `json:"TimingScope,omitempty"`
}

// LocalReply verifies a single truncated assistant message using the same
// source root, identity and digest checks as the session viewer. A brief can
// fall back to the indexed first line for missing, large or changed files.
func (p *SSHPuller) LocalReply(ctx context.Context, session index.SessionRow, reply index.RecordRow) string {
	if session.HostID != "local" || reply.HostID != "local" || session.SessionID != reply.SessionID ||
		reply.Role != "assistant" || (reply.Kind != "message" && reply.Kind != "request") ||
		len(reply.Digest) == 0 || reply.BodySize > 128<<10 || ctx.Err() != nil {
		return ""
	}
	info, err := os.Lstat(reply.SourcePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return ""
	}
	verified := Trajectory(ctx, p.store, p, &session, []index.RecordRow{reply})[0]
	if verified.Unavailable {
		return ""
	}
	return verified.Content
}

func Trajectory(ctx context.Context, store *index.Store, p *SSHPuller, s *index.SessionRow, records []index.RecordRow) []TrajectoryRecord {
	out := make([]TrajectoryRecord, len(records))
	byID := make(map[string]int, len(records))
	for i, r := range records {
		out[i].RecordRow = r
		if len(r.Digest) > 0 {
			out[i].Content = ""
			out[i].Unavailable = true
		}
		byID[r.RecordID] = i
	}
	rows, err := store.DB().QueryContext(ctx, `SELECT r.record_id,o.call_id FROM record_projection r JOIN record_overview o ON r.overview_key=o.record_id WHERE r.session_id=? AND o.call_id!=''`, s.SessionID)
	if err == nil {
		for rows.Next() {
			var id, call string
			if err := rows.Scan(&id, &call); err != nil {
				break
			}
			if i, ok := byID[id]; ok {
				out[i].CallID = call
			}
		}
		rows.Close()
	}
	if p == nil || len(records) == 0 || s.SourcePath == "" {
		return out
	}
	if s.HostID != "local" && p.peerDetails(ctx, s, out, byID) {
		return out
	}
	paths := map[string]bool{}
	for _, r := range records {
		if r.SourcePath == "" || paths[r.SourcePath] {
			continue
		}
		paths[r.SourcePath] = true
		header := *s
		header.SourcePath = r.SourcePath
		if store.CompactRecords() && s.HostID == "local" && s.Agent == "codex" && filepath.Base(r.SourcePath) == filepath.Base(s.SourcePath) && adapters.CodexNativeFromFilename(filepath.Base(s.SourcePath)) == s.NativeID {
			if _, err := os.Lstat(r.SourcePath); os.IsNotExist(err) {
				header.SourcePath = s.SourcePath
			}
		}
		source := p.readTrajectory(ctx, &header, func(id, body string) bool {
			i, ok := byID[s.SessionID+"|"+id]
			return ok && out[i].SourcePath == r.SourcePath && out[i].MatchesContent(body)
		})
		if ctx.Err() != nil {
			break
		}
		if source != nil {
			applySource(s.SessionID, r.SourcePath, source, out, byID)
		}
	}
	return out
}

func applySource(sessionID, path string, source *adapters.Session, out []TrajectoryRecord, byID map[string]int) {
	for _, r := range source.Records {
		if r.ID == "" {
			continue
		}
		i, ok := byID[sessionID+"|"+r.ID]
		if !ok {
			continue
		}
		dst := &out[i]
		if dst.SourcePath != path || dst.Kind != r.Kind || dst.Role != r.Role || dst.ToolName != deref(r.ToolName) || !dst.MatchesContent(r.Content) {
			continue
		}
		if (dst.TS == nil) != (r.Timestamp == nil) || (dst.TS != nil && *dst.TS != r.Timestamp.UnixMilli()) {
			continue
		}
		call := index.OverviewCallID(r.CallID)
		if dst.CallID != "" && dst.CallID != call {
			continue
		}
		dst.Content = r.Content
		dst.Unavailable = false
		dst.CallID = call
		dst.ParentCallID = index.OverviewCallID(r.ParentCallID)
		if r.Kind == "tool_call" {
			dst.ToolInput = r.ToolInput
		}
		dst.ActivityID = r.ActivityID
		dst.StepID = r.NativeStepID
		dst.TurnID = r.NativeTurnID
		if t := r.Timing; t != nil && !t.StartedAt.IsZero() && !t.CompletedAt.IsZero() && !t.CompletedAt.Before(t.StartedAt) {
			start, end := t.StartedAt.UnixMilli(), t.CompletedAt.UnixMilli()
			dst.StartMS, dst.EndMS, dst.TimingScope = &start, &end, t.Scope
		}
	}
}

func (p *SSHPuller) readTrajectory(ctx context.Context, s *index.SessionRow, matchLegacy func(string, string) bool) *adapters.Session {
	path := s.SourcePath
	var spec *source.Definition
	mapped := func(lines [][]byte) *adapters.Session {
		src, _, err := adapters.ParseMapped(spec, s.SourcePath, lines)
		if err != nil || src.ID != adapters.MakeID(s.Agent, s.NativeID) {
			return nil
		}
		return src
	}
	if (s.Agent == "codex" || s.Agent == "pi") && adapters.IsOrcaJournal(path) {
		return p.orcaTrajectory(ctx, s)
	}
	if s.HostID == "local" {
		root, ok := p.collector.matchRootForPath(path)
		if !ok || root.Agent != s.Agent {
			return nil
		}
		spec = root.Spec
		if spec.Revision() != "" && !matchesAgentPath(s.Agent, path, spec) {
			return nil
		}
		resolved, e := filepath.EvalSymlinks(path)
		base, e2 := filepath.EvalSymlinks(root.Root)
		if e != nil || e2 != nil || (resolved != base && !strings.HasPrefix(resolved, base+"/")) {
			return nil
		}
		if s.Agent == "opencode" {
			if filepath.Base(path) != openCodeFilename() {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			session, err := (adapters.OpenCode{Path: path}).GetContext(ctx, s.NativeID)
			if err != nil {
				return nil
			}
			return session
		}
	} else {
		if s.Agent == "opencode" {
			return p.readOpenCode(ctx, s)
		}
		if filepath.Base(s.HostID) != s.HostID || s.HostID == ".." || s.HostID == "." {
			return nil
		}
		var alias, inode, token string
		var size int64
		err := p.store.DB().QueryRowContext(ctx, `SELECT c.inode,COALESCE(c.cursor_token,''),c.file_size,COALESCE(h.ssh_alias,'')
            FROM source_cursors c LEFT JOIN hosts h ON h.host_id=c.host_id AND h.enabled=1 AND h.kind='ssh'
            WHERE c.host_id=? AND c.agent=? AND c.source_path=? AND c.status='active'
            ORDER BY c.updated_at DESC,c.rowid DESC LIMIT 1`, s.HostID, s.Agent, path).Scan(&inode, &token, &size, &alias)
		if err != nil {
			return nil
		}
		var meta remoteCursorMeta
		_ = json.Unmarshal([]byte(token), &meta)
		if meta.Reader != "" || strings.HasPrefix(s.Agent, "custom-") {
			spec = p.collector.remoteDefinition(s.HostID, s.Agent, meta)
			if spec == nil || !matchesAgentPath(s.Agent, path, spec) {
				return nil
			}
		}
		if p.store.CompactRecords() {
			if alias == "" || !filepath.IsAbs(path) || size <= 0 || size > 256<<20 {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			raw, err := p.runner.Run(ctx, alias, fmt.Sprintf("head -c %d %s", size, shellQuote(path)))
			if err != nil || int64(len(raw)) != size {
				return nil
			}
			lines, _, err := adapters.RemoteLines(path, raw)
			if err != nil {
				return nil
			}
			if spec.Kind() == source.JSONL {
				return mapped(lines)
			}
			source, err := adapters.TrajectoryFromLines(s.Agent, s.NativeID, path, lines, matchLegacy)
			if err != nil {
				return nil
			}
			return source
		}
		path = p.mirrorFilePath(s.HostID, s.Agent, path, inode)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if !p.store.CompactRecords() {
		cur, err := p.store.GetCursor(ctx, s.HostID, s.Agent, s.SourcePath, fileInode(info))
		if err != nil || cur == nil || cur.FileSize != info.Size() || cur.MtimeNs != info.ModTime().UnixNano() {
			return nil
		}
		var state cursorState
		if json.Unmarshal([]byte(cur.CursorToken), &state) == nil && state.TailHash != "" {
			hash, err := computeTailHash(path, cur.ByteOffset)
			if err != nil || hash != state.TailHash {
				return nil
			}
		}
	}
	var src *adapters.Session
	if spec.Kind() == source.JSONL {
		if info.Size() > source.MaxLogBytes {
			return nil
		}
		lines, _, e := adapters.ReadAllLinesDecompressed(path, false)
		if e != nil {
			return nil
		}
		src = mapped(lines)
	} else if p.store.CompactRecords() && s.Agent == "codex" && info.Size() > 64<<20 && strings.HasSuffix(path, ".jsonl") {
		src, err = largeCodex(ctx, path, s.NativeID, info)
	} else {
		src, err = adapters.ReadMatchingTrajectory(s.Agent, s.NativeID, path, matchLegacy)
	}
	if err != nil {
		return nil
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil
	}
	return src
}

// Decode large rollouts in bounded batches, preserving absolute line IDs.
func largeCodex(ctx context.Context, path, native string, info os.FileInfo) (*adapters.Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scan := bufio.NewScanner(io.LimitReader(f, info.Size()))
	scan.Buffer(nil, 64<<20)
	out := &adapters.Session{}
	start := 1
	for {
		var lines [][]byte
		for n := 0; n < 4<<20 && scan.Scan(); {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lines = append(lines, append([]byte(nil), scan.Bytes()...))
			n += len(scan.Bytes()) + 1
		}
		if scan.Err() != nil {
			return nil, scan.Err()
		}
		if len(lines) == 0 {
			return out, nil
		}
		part, err := adapters.ParseSessionLinesAt("codex", native, path, lines, start, info.ModTime(), info.ModTime())
		if err != nil {
			return nil, err
		}
		if part != nil {
			out.Records = append(out.Records, part.Records...)
		}
		start += len(lines)
	}
}

// RetainedTrajectory reads only on demand and never persists the result.
func RetainedTrajectory(ctx context.Context, p *SSHPuller, s *index.SessionRow, checks []byte) ([]TrajectoryRecord, bool) {
	out := []TrajectoryRecord{}
	if p == nil || len(checks) <= 1 || len(checks)%16 != 1 || checks[0] != 1 {
		return out, true
	}
	want := map[[16]byte]bool{}
	for i := 1; i < len(checks); i += 16 {
		want[[16]byte(checks[i:i+16])] = true
	}
	var records []TrajectoryRecord
	var peer bool
	if s.HostID != "local" {
		records, peer = p.fetchPeerDetails(ctx, s)
		local := adapters.MakeID(s.Agent, s.NativeID)
		for i := range records {
			r := &records[i]
			if r.Unavailable || r.SessionID != local || r.SourcePath != s.SourcePath || !strings.HasPrefix(r.RecordID, local+"|") {
				r.Unavailable = true
				continue
			}
			r.HostID, r.SessionID = s.HostID, s.SessionID
			r.RecordID = s.SessionID + strings.TrimPrefix(r.RecordID, local)
			if r.EvidenceID != "" {
				r.EvidenceID = s.HostID + "|" + r.EvidenceID
			}
			r.Digest = nil // Verify actual content, not a supplied hash.
		}
	}
	if !peer {
		src := p.readTrajectory(ctx, s, func(string, string) bool { return false })
		if src == nil {
			return out, true
		}
		batch := buildIngestBatch(s.HostID, s.Agent, s.NativeID, s.SessionID, s.SourcePath, "", "jsonl", 0, 0, 0, 0, "", 0, src, time.Time{})
		byID := map[string]int{}
		for i, r := range batch.Records {
			byID[r.RecordID] = i
			records = append(records, TrajectoryRecord{RecordRow: r})
		}
		applySource(s.SessionID, s.SourcePath, src, records, byID)
	}
	for _, r := range records {
		k := index.CheckRecord(r.RecordRow)
		if !r.Unavailable && want[k] {
			out = append(out, r)
			delete(want, k)
		}
	}
	return out, len(want) > 0
}
