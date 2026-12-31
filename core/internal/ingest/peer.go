package ingest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

// PeerRoots exposes only local collector roots. Explicit requests must match
// each configured path exactly. Discovery retains every root for each agent.
func (p *SSHPuller) PeerRoots(requested map[string]string, discover bool) (index.PeerSources, bool) {
	roots := make(index.PeerSources)
	for _, src := range p.collector.effectiveRoots() {
		if src.HostID != "local" || !filepath.IsAbs(src.Root) {
			continue
		}
		root := filepath.Clean(src.Root)
		if src.Agent == "opencode" {
			root = filepath.Join(root, openCodeFilename())
		}
		if !discover {
			path := requested[src.Agent]
			if strings.HasPrefix(path, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil, false
				}
				path = filepath.Join(home, path[2:])
			}
			if filepath.Clean(path) != root {
				continue
			}
		}
		roots[src.Agent] = append(roots[src.Agent], root)
	}
	return roots, len(roots) > 0 && (discover || len(roots) == len(requested))
}

// Curl runs on the SSH destination. Never forward the writable Core socket.
func peerCommand(path, fallback string) string {
	return `if [ -S "$HOME/.marro/run/core.sock" ] && command -v curl >/dev/null 2>&1; then printf 'MARRO/1\n'; curl -q -sS --noproxy '*' --max-time 60 --unix-socket "$HOME/.marro/run/core.sock" -w '\n%{http_code}' ` + shellQuote("http://localhost"+path) + `; else ` + fallback + `; fi`
}

// Probe and enumerate in the same SSH request on machines without Core.
// A nil inventory means the index path handled the entire poll.
func (p *SSHPuller) pullPeer(ctx context.Context, t RemoteTarget, stats *IngestStats, progress func(context.Context)) (map[string][]RemoteFileStat, error) {
	if len(t.Agents) == 0 {
		if plan, _ := p.inventoryCommand(t); len(plan) > 0 {
			return p.scanRoots(ctx, t)
		}
		return nil, nil
	}
	roots, _ := json.Marshal(t.Agents)
	scope := sha256Hex(append(roots, t.SSHAlias...))
	var epoch string
	var after int64
	err := p.store.DB().QueryRowContext(ctx, "SELECT epoch,revision FROM peer_sync WHERE host_id=? AND scope=?", t.HostID, scope).Scan(&epoch, &after)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	for {
		q := url.Values{"roots": {string(roots)}, "epoch": {epoch}, "after": {strconv.FormatInt(after, 10)}}
		if p.store.CompactRecords() {
			q.Set("facts", "1")
			if p.store.Retention(ctx) != "" {
				q.Set("retention", "1")
			}
		}
		var plan []SourceRoot
		fallback := ":"
		if epoch == "" {
			plan, fallback = p.inventoryCommand(t)
		}
		if t.DiscoverSources {
			q.Set("discover", "1")
		}
		page, raw, err := p.fetchPeerPage(ctx, t, q, after, fallback)
		if err != nil {
			return nil, err
		}
		if page == nil {
			if epoch != "" {
				return nil, errors.New("remote Marro index unavailable; cached sessions retained")
			}
			if raw == nil {
				return p.scanRoots(ctx, t)
			}
			return parseInventory(plan, raw)
		}
		if page.Epoch != epoch {
			after = 0
		}
		if page.Epoch == "" || page.Next < after || ((page.More || len(page.Items) > 0) && page.Next == after) {
			return nil, errors.New("invalid peer index revision")
		}
		if epoch == page.Epoch && after == page.Next {
			return nil, nil
		}
		batch, err := p.peerBatch(t, scope, *page)
		if err != nil {
			return nil, err
		}
		if err := p.store.IngestBatch(ctx, batch); err != nil {
			return nil, err
		}
		stats.FilesScanned += len(page.Items)
		stats.FilesUpdated += len(page.Items)
		stats.RecordsAdded += len(batch.Records)
		stats.UsageEvents += len(batch.UsageEvents)
		progress(ctx)
		if !page.More {
			return nil, nil
		}
		epoch, after = page.Epoch, page.Next
	}
}

func (p *SSHPuller) peerBatch(t RemoteTarget, scope string, page index.PeerPage) (index.IngestBatch, error) {
	host := t.HostID
	b := index.IngestBatch{ReplaceSessionData: true, Peer: &index.PeerCommit{Host: host, Scope: scope, Epoch: page.Epoch, Revision: page.Next, More: page.More}}
	for _, item := range page.Items {
		s := item.Session
		local := adapters.MakeID(s.Agent, s.NativeID)
		if s.HostID != "local" || s.Agent == "" || (!t.DiscoverSources && t.Agents[s.Agent] == "") || s.NativeID == "" || s.SessionID != local {
			return b, errors.New("unexpected peer session identity")
		}
		id := adapters.MakeHostID(s.Agent, host, s.NativeID)
		if item.Deleted {
			b.Peer.Deleted = append(b.Peer.Deleted, id)
			continue
		}
		if item.Checks != nil {
			if len(item.Checks)%16 != 1 || item.Checks[0] != 1 || len(item.Records) != 0 {
				return b, errors.New("invalid peer summary")
			}
			if b.Peer.Summaries == nil {
				b.Peer.Summaries = map[string][]byte{}
			}
			b.Peer.Summaries[id] = item.Checks
		}
		s.HostID, s.SessionID = host, id
		s.ParentSessionID = qualifySessionRef(host, s.ParentSessionID)
		b.Sessions = append(b.Sessions, s)
		for _, r := range item.Records {
			if len(r.Digest) > 0 && (!p.store.CompactRecords() || len(r.Digest) != 32 || r.BodySize < 0 || len(r.Content) > 259) {
				return b, errors.New("invalid peer facts")
			}
			if r.SessionID != local || r.HostID != "local" || !strings.HasPrefix(r.RecordID, local+"|") {
				return b, errors.New("invalid peer record")
			}
			if o, ok := item.Overview[r.RecordID]; ok {
				r.Overview = &o
			}
			r.HostID, r.SessionID = host, id
			r.RecordID = id + strings.TrimPrefix(r.RecordID, local)
			if r.EvidenceID != "" {
				r.EvidenceID = host + "|" + r.EvidenceID
			}
			b.Records = append(b.Records, r)
		}
		for _, u := range item.Usage {
			if u.SessionID != local || u.HostID != "local" || !strings.HasPrefix(u.UsageEventID, local+":") {
				return b, errors.New("invalid peer usage")
			}
			u.HostID, u.SessionID, u.Agent = host, id, s.Agent
			u.UsageEventID = id + strings.TrimPrefix(u.UsageEventID, local)
			if u.RecordID != "" {
				u.RecordID = id + strings.TrimPrefix(u.RecordID, local)
			}
			if item.Checks == nil {
				u.DateLocal = time.UnixMilli(u.TS).In(p.collector.loc).Format(time.DateOnly)
			} else if !strings.HasPrefix(u.UsageEventID, id+":~d1:") {
				return b, errors.New("missing peer daily summary")
			}
			b.UsageEvents = append(b.UsageEvents, u)
		}
		for _, e := range item.Edges {
			e.EvidenceID = host + ":" + strings.TrimPrefix(e.EvidenceID, "local:")
			e.FromSessionID = qualifySessionRef(host, e.FromSessionID)
			e.ToSessionID = qualifySessionRef(host, e.ToSessionID)
			b.Edges = append(b.Edges, e)
		}
	}
	return b, nil
}

// Keep raw tool inputs out of the replicated index. Only hydrate matching
// records on demand, using the same local-only boundary as the change feed.
func (p *SSHPuller) peerDetails(ctx context.Context, s *index.SessionRow, out []TrajectoryRecord, byID map[string]int) bool {
	records, peer := p.fetchPeerDetails(ctx, s)
	if !peer {
		return false
	}
	local := adapters.MakeID(s.Agent, s.NativeID)
	for _, r := range records {
		if !strings.HasPrefix(r.RecordID, local+"|") {
			continue
		}
		i, found := byID[s.SessionID+strings.TrimPrefix(r.RecordID, local)]
		if !found {
			continue
		}
		dst := out[i]
		if r.Unavailable || dst.SourcePath != r.SourcePath || !dst.MatchesContent(r.Content) || dst.ToolName != r.ToolName || dst.Kind != r.Kind || dst.Role != r.Role || dst.CallID != "" && dst.CallID != r.CallID || (dst.TS == nil) != (r.TS == nil) || dst.TS != nil && *dst.TS != *r.TS {
			continue
		}
		dst.Content = r.Content
		r.RecordRow = dst.RecordRow
		out[i] = r
	}
	return true
}

func (p *SSHPuller) fetchPeerDetails(ctx context.Context, s *index.SessionRow) ([]TrajectoryRecord, bool) {
	var alias, status string
	err := p.store.DB().QueryRowContext(ctx, `SELECT h.ssh_alias,h.status FROM peer_members m JOIN hosts h ON h.host_id=m.host_id WHERE m.session_id=? AND h.enabled=1`, s.SessionID).Scan(&alias, &status)
	if err != nil {
		return nil, false
	}
	if status == "offline" {
		return nil, true
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	local := adapters.MakeID(s.Agent, s.NativeID)
	raw, err := p.runner.Run(ctx, alias, peerCommand("/v1/sessions/"+url.PathEscape(local)+"?localOnly=1", ":"))
	if err != nil {
		return nil, true
	}
	raw, ok := bytes.CutPrefix(raw, []byte("MARRO/1\n"))
	if !ok {
		return nil, true
	}
	raw, ok = bytes.CutSuffix(raw, []byte("\n200"))
	var res struct {
		Session index.SessionRow
		Records []TrajectoryRecord
	}
	if !ok || json.Unmarshal(raw, &res) != nil || res.Session.HostID != "local" || res.Session.SessionID != local || res.Session.SourcePath != s.SourcePath {
		return nil, true
	}
	return res.Records, true
}
