package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"marro/core/internal/index"
)

// The same cursor is retried. Only a fully decoded page reaches IngestBatch.
// Limit payloads after a failure without changing the identity of the feed.
func (p *SSHPuller) fetchPeerPage(ctx context.Context, t RemoteTarget, q url.Values, after int64, fallback string) (*index.PeerPage, []byte, error) {
	var err error
	for n, limit := range []int{32, 4, 1} {
		if n > 0 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(time.Duration(n) * time.Second):
			}
		}
		q.Set("limit", strconv.Itoa(limit))
		cmd := peerCommand("/v1/peer/index?"+q.Encode(), fallback)
		start := time.Now()
		var raw []byte
		raw, err = p.runner.Run(ctx, t.SSHAlias, cmd)
		elapsed := time.Since(start)
		record := func(result string, count int) {
			// Never store SSH stderr, paths, query strings or response bodies.
			_, e := p.store.DB().ExecContext(ctx, `INSERT INTO peer_transfers(host_id,started_ms,elapsed_ms,bytes,attempt,page_limit,after_revision,sessions,result) VALUES(?,?,?,?,?,?,?,?,?)`, t.HostID, start.UnixMilli(), elapsed.Milliseconds(), len(raw), n+1, limit, after, count, result)
			if e != nil && ctx.Err() == nil {
				log.Printf("marro: peer transfer log: %v", e)
			}
		}
		if err != nil {
			reason, retry := transferError(err)
			record(reason, 0)
			// A failed initial connection with no response has no evidence of a
			// peer transfer. Report offline immediately for ordinary SSH targets.
			if !retry || ctx.Err() != nil || (q.Get("epoch") == "" && len(raw) == 0 && !t.DiscoverSources) {
				return nil, nil, err
			}
			continue
		}
		out, peer := bytes.CutPrefix(raw, []byte("MARRO/1\n"))
		if !peer {
			if q.Get("epoch") != "" {
				record("unavailable", 0)
			}
			if out == nil {
				out = []byte{}
			}
			return nil, out, nil
		}
		body, code, ok := splitPeerResponse(out)
		if !ok {
			err = errors.New("incomplete response from remote Marro Core")
			record("incomplete", 0)
			continue
		}
		if code != 200 {
			record(fmt.Sprintf("http_%d", code), 0)
			if code == 404 || code == 409 {
				return nil, nil, nil
			}
			err = fmt.Errorf("remote Marro Core HTTP %d", code)
			if code >= 500 || code == 429 || code == 408 {
				continue
			}
			return nil, nil, err
		}
		var page index.PeerPage
		if err = json.Unmarshal(body, &page); err != nil {
			record("invalid_json", 0)
			if !strings.Contains(err.Error(), "unexpected end") {
				return nil, nil, err
			}
			continue
		}
		record("ok", len(page.Items))
		return &page, nil, nil
	}
	return nil, nil, fmt.Errorf("peer transfer after 3 attempts: %w", err)
}

func splitPeerResponse(out []byte) ([]byte, int, bool) {
	n := len(out) - 4
	if n < 0 || out[n] != '\n' {
		return nil, 0, false
	}
	status, err := strconv.Atoi(string(out[n+1:]))
	return out[:n], status, err == nil && status >= 100 && status <= 599
}

func transferError(err error) (string, bool) {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "permission denied"), strings.Contains(msg, "host key"), strings.Contains(msg, "authentication failed"):
		return "ssh_auth", false
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"), strings.Contains(msg, "curl: (28)"):
		return "timeout", true
	case strings.Contains(msg, "exit status 255"):
		return "ssh_255", true
	case strings.Contains(msg, "reset"):
		return "reset", true
	case strings.Contains(msg, "refused"):
		return "refused", true
	default:
		return "transport", true
	}
}
