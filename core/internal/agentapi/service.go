// Package agentapi exposes a small, read-only projection of the local index.
// Only the app's inherited pipe can update the grant. No socket route grants access.
package agentapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/time/rate"
	"marro/core/internal/index"
	"marro/core/internal/snapshot"
)

const Prefix = "/v1/agent/"

var (
	errDenied   = errors.New("access_denied")
	errInvalid  = errors.New("invalid_arguments")
	errNotFound = errors.New("not_found")
)

// Each frame replaces the entire grant. Missing scope in an older frame
// authorizes only its exact projects. Remote grants are search-only.
type grant struct {
	Enabled        bool                     `json:"enabled"`
	Search         bool                     `json:"search"`
	FullText       bool                     `json:"fullText"`
	Brief          bool                     `json:"brief"`
	Usage          bool                     `json:"usage"`
	Scope          string                   `json:"scope,omitempty"`
	Hosts          []string                 `json:"hosts,omitempty"`
	Projects       []string                 `json:"projects"`
	RemoteProjects []index.SessionDirectory `json:"remoteProjects,omitempty"`
	Visibility     *index.SessionFilter     `json:"visibility"`
	Providers      map[string]sample        `json:"providers"`
}

type Service struct {
	// Optional local source verification for one truncated assistant reply.
	LocalReply func(context.Context, index.SessionRow, index.RecordRow) string
	store      *index.Store
	snapshot   *snapshot.Builder
	current    atomic.Pointer[grant]
	limit      *rate.Limiter
}

func New(store *index.Store, snap *snapshot.Builder) *Service {
	return &Service{store: store, snapshot: snap, limit: rate.NewLimiter(5, 20)}
}

func (s *Service) ReadGrants(parent io.Reader) {
	defer s.current.Store(nil)
	lines := bufio.NewScanner(parent)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		s.update(lines.Bytes())
	}
}

func (s *Service) update(raw []byte) {
	// A missing minimum must not silently turn the user's filter off.
	g := grant{Visibility: &index.SessionFilter{Minimum: -1}}
	if decode(raw, &g) != nil || !g.Enabled || !g.valid() {
		s.current.Store(nil)
		return
	}
	s.current.Store(&g)
}

func validRemoteHost(host string) bool {
	return host != "" && len(host) <= 255 && strings.TrimSpace(host) == host &&
		!strings.EqualFold(host, "local") && !strings.ContainsAny(host, "/\\") &&
		strings.IndexFunc(host, unicode.IsControl) < 0
}

func validProject(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && !strings.ContainsRune(p, 0)
}

func (g *grant) valid() bool {
	switch g.Scope {
	case "", "projects":
		if len(g.Hosts) != 0 {
			return false
		}
	case "hosts", "all":
		if len(g.Projects)+len(g.RemoteProjects) != 0 || (g.Scope == "all" && len(g.Hosts) != 0) {
			return false
		}
		for _, host := range g.Hosts {
			if host != "local" && !validRemoteHost(host) {
				return false
			}
		}
	default:
		return false
	}
	if g.Search || g.Usage {
		if g.Visibility == nil || g.Visibility.Minimum < 0 || g.Visibility.Paths == nil {
			return false
		}
		for _, dir := range g.Visibility.Paths {
			if !path.IsAbs(dir.Path) {
				return false
			}
		}
		for _, p := range g.Projects {
			if !validProject(p) {
				return false
			}
		}
		for _, p := range g.RemoteProjects {
			if !validRemoteHost(p.Host) || !validProject(p.Path) {
				return false
			}
		}
	}
	for p := range g.Providers {
		switch p {
		case "codex", "claude", "agy", "go", "zen", "deepseek":
		default:
			return false
		}
	}
	return true
}

func decode(raw []byte, dest any) error {
	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '{' || !json.Valid(b) {
		return errInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dest)
}

func (s *Service) Register(mux *http.ServeMux) {
	handle(mux, s, "get_quota", s.quota)
	handle(mux, s, "search_sessions", s.search)
	handle(mux, s, "get_session_brief", s.brief)
	handle(mux, s, "get_usage", s.usage)
}

// Check the immutable grant again before replying so a revocation also
// invalidates in-flight reads. Never forward database errors or raw arguments.
func handle[I, O any](mux *http.ServeMux, s *Service, name string, query func(context.Context, *grant, I) (O, error)) {
	mux.HandleFunc("POST "+Prefix+name, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		g := s.current.Load()
		if g == nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !s.limit.Allow() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		var in I
		if err != nil || decode(data, &in) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		out, err := query(ctx, g, in)
		switch {
		case g != s.current.Load(), errors.Is(err, errDenied):
			w.WriteHeader(http.StatusForbidden)
		case errors.Is(err, errNotFound):
			w.WriteHeader(http.StatusNotFound)
		case errors.Is(err, errInvalid):
			w.WriteHeader(http.StatusBadRequest)
		case err != nil:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		}
	})
}
