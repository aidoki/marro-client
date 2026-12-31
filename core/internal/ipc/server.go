package ipc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"marro/core/internal/agentapi"
	"marro/core/internal/briefing"
	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/snapshot"
	"marro/core/internal/timeline"
)

// IngestFileError reports a single file error from external watcher ingestion.
type IngestFileError struct {
	Path      string `json:"path"`
	Error     string `json:"error"`
	Retryable bool   `json:"retryable"`
}

// IngestNotifyResult reports per-batch ingest outcomes to external watchers.
type IngestNotifyResult struct {
	FilesScanned int               `json:"files_scanned"`
	FilesUpdated int               `json:"files_updated"`
	Errors       []IngestFileError `json:"errors,omitempty"`
}

// Server exposes the minimal Unix Domain Socket API consumed by native UI shells and CLI.
type Server struct {
	Sources           SourceManager
	Agent             *agentapi.Service
	TrajectorySources *ingest.SSHPuller
	store             *index.Store
	timeline          *timeline.Engine
	briefing          *briefing.Generator
	snapshot          *snapshot.Builder
	SyncHost          func(string) error
	syncNowFn         func(context.Context) error
	localSyncNowFn    func(context.Context) error
	onPresenceFn      func(context.Context, string)
	onIngestPathsFn   func(context.Context, []string) (IngestNotifyResult, error)
	getConfigFn       func() (any, error)
	putConfigFn       func([]byte) error
	getRootsFn        func() []string

	mu          sync.Mutex
	subscribers map[chan string]struct{}
	httpSrv     *http.Server
	listener    net.Listener
	sockPath    string
}

// SetOnPresence registers a callback invoked when lock/unlock/sleep/wake arrives.
func (s *Server) SetOnPresence(fn func(context.Context, string)) { s.onPresenceFn = fn }

// SetOnIngestPaths registers a callback invoked by an external OS watcher (e.g. macOS FSEventStream).
func (s *Server) SetOnIngestPaths(fn func(context.Context, []string) (IngestNotifyResult, error)) {
	s.onIngestPathsFn = fn
}

// SetConfigHandlers registers GET/PUT handlers for daemon config.json.
func (s *Server) SetConfigHandlers(getFn func() (any, error), putFn func([]byte) error) {
	s.getConfigFn = getFn
	s.putConfigFn = putFn
}

// SetGetRoots registers a handler returning effective local roots watched by Core.
func (s *Server) SetGetRoots(fn func() []string) { s.getRootsFn = fn }

// SetLocalSyncNow registers a non-blocking local-only sync handler for POST /v1/sync/now?scope=local.
func (s *Server) SetLocalSyncNow(fn func(context.Context) error) { s.localSyncNowFn = fn }

// NewServer builds the minimal local IPC server.
func NewServer(store *index.Store, tl *timeline.Engine, br *briefing.Generator, snap *snapshot.Builder, syncNow func(context.Context) error) *Server {
	s := &Server{
		Agent:       agentapi.New(store, snap),
		store:       store,
		timeline:    tl,
		briefing:    br,
		snapshot:    snap,
		syncNowFn:   syncNow,
		subscribers: map[chan string]struct{}{},
	}
	mux := http.NewServeMux()
	s.Agent.Register(mux)
	mux.HandleFunc("GET /v1/peer/index", s.handlePeerIndex)
	mux.HandleFunc("GET /v1/storage", s.handleStorage)
	mux.HandleFunc("PUT /v1/storage", s.handleStorage)
	mux.HandleFunc("GET /v1/snapshot", s.handleSnapshot)
	mux.HandleFunc("GET /v1/usage", s.handleUsage)
	mux.HandleFunc("POST /v1/usage/summary", s.handleShareSummary)
	mux.HandleFunc("GET /v1/timeline", s.handleTimeline)
	mux.HandleFunc("GET /v1/timeline/review", s.handleReview)
	mux.HandleFunc("POST /v1/timeline/review", s.handleReview)
	mux.HandleFunc("GET /v1/search", s.handleSearch)
	mux.HandleFunc("GET /v1/sessions", s.handleLibrary)
	mux.HandleFunc("POST /v1/sessions", s.handleGroupLibrary)
	mux.HandleFunc("GET /v1/sessions/usage", s.handleSessionWindowUsage)
	mux.HandleFunc("GET /v1/insights", s.handleInsights)
	mux.HandleFunc("GET /v1/sessions/{id}/analysis", s.handleAnalysis)
	mux.HandleFunc("GET /v1/sessions/{id}", s.handleSession)
	mux.HandleFunc("GET /v1/sessions/{id}/handoff", s.handleHandoff)
	mux.HandleFunc("GET /v1/briefing-prompts/{kind}", s.handleBriefingPrompt)
	mux.HandleFunc("PUT /v1/briefing-prompts/{kind}", s.handleBriefingPrompt)
	mux.HandleFunc("GET /v1/briefings", s.handleBriefings)
	mux.HandleFunc("GET /v1/briefings/{id}", s.handleBriefingDetail)
	mux.HandleFunc("POST /v1/briefings/generate", s.handleBriefingGenerate)
	mux.HandleFunc("POST /v1/tasks/override", s.handleTaskOverride)
	mux.HandleFunc("POST /v1/presence", s.handlePresence)
	mux.HandleFunc("POST /v1/ingest/notify", s.handleIngestNotify)
	mux.HandleFunc("GET /v1/sources", s.handleSources)
	mux.HandleFunc("POST /v1/sources/validate", s.handleSources)
	mux.HandleFunc("POST /v1/sources/preview", s.handleSources)
	mux.HandleFunc("PUT /v1/sources", s.handleSources)
	mux.HandleFunc("GET /v1/roots", s.handleGetRoots)
	mux.HandleFunc("GET /v1/roots/active", s.handleActiveFiles)
	mux.HandleFunc("GET /v1/config", s.handleGetConfig)
	mux.HandleFunc("PUT /v1/config", s.handlePutConfig)
	mux.HandleFunc("POST /v1/sync/now", s.handleSyncNow)
	mux.HandleFunc("GET /v1/events", s.handleEvents)
	s.httpSrv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return s
}

// Handler exposes the underlying HTTP router for in-process testing.
func (s *Server) Handler() http.Handler { return s.httpSrv.Handler }

// ListenAndServe binds a 0600 Unix Domain Socket at sockPath.
func (s *Server) ListenAndServe(sockPath string) error {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return err
	}
	_ = os.Chmod(sockPath, 0o600)
	s.sockPath = sockPath
	s.listener = ln
	return s.httpSrv.Serve(ln)
}

// Shutdown cleanly closes the listener and removes the socket file.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.httpSrv.Shutdown(ctx)
	if s.sockPath != "" {
		_ = os.Remove(s.sockPath)
	}
	return err
}

// Notify broadcasts an SSE event name (e.g. "snapshot_updated", "briefing_updated") to listeners.
func (s *Server) Notify(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subscribers {
		select {
		case ch <- event:
		default:
		}
	}
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := s.snapshot.Build(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleShareSummary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		End, Host, Agent string
		Days             int
		Visibility       index.SessionFilter
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Days != 1 && req.Days != 7) {
		writeJSON(w, 400, map[string]string{"error": i18n.Text("时间范围无效", "Invalid time range")})
		return
	}
	end, err := time.ParseInLocation(time.DateOnly, req.End, time.Local)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if _, err = s.timeline.RebuildTasksIfNeeded(r.Context()); err != nil {
		writeErr(w, 500, err)
		return
	}
	from := end.AddDate(0, 0, 1-req.Days).UnixMilli()
	to := end.AddDate(0, 0, 1).UnixMilli() - 1
	summary, err := s.briefing.ShareSummary(r.Context(), from, to, req.Host, req.Agent, req.Visibility)
	if message, ok := err.(briefing.ShareMessage); ok {
		writeJSON(w, 500, map[string]string{"error": message.Error(), "user_message": message.Error()})
		return
	}
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]string{"summary": summary})
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	days := 30
	if raw := query.Get("days"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			days = parsed
		}
	}
	host := query.Get("host")
	agent := query.Get("agent")
	rep, err := s.snapshot.BuildUsageReport(r.Context(), days, host, agent)
	if err == nil {
		switch {
		case (days == 1 || days == 7) && query.Get("share") == "1":
			err = s.snapshot.AddShareActivity(r.Context(), rep)
		case days == 1:
			err = s.snapshot.AddTodayHourly(r.Context(), rep)
		}
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Keep the dashboard's top 12 unless the caller needs the full model list.
	if query.Get("models") != "all" && len(rep.Models) > 12 {
		rep.Models = rep.Models[:12]
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	fromMs, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	toMs, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	hostID := r.URL.Query().Get("host")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 && fromMs == 0 && toMs == 0 {
		limit = 200
	}
	if _, err := s.timeline.RebuildTasksIfNeeded(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	tasks, err := s.timeline.ListVisibleTasks(r.Context(), fromMs, toMs, hostID, limit, visibility(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	if from <= 0 || to < from || to-from > 50*time.Hour.Milliseconds() {
		writeJSON(w, 400, map[string]string{"error": i18n.Text("时间范围无效", "Invalid time range")})
		return
	}
	if r.Method == http.MethodPost && q.Get("auto") == "1" && q.Get("skipUnchanged") == "1" {
		result, err := s.briefing.AutoReview(r.Context(), from, to, visibility(r), time.Now())
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if _, err := s.timeline.RebuildTasksIfNeeded(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	result, err := s.briefing.Review(r.Context(), from, to, visibility(r), r.Method == http.MethodPost, q.Get("auto") == "1", time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	hits, err := s.store.Search(r.Context(), index.SearchQuery{
		Filter:        visibility(r),
		Query:         r.URL.Query().Get("q"),
		HostID:        r.URL.Query().Get("host"),
		Agent:         r.URL.Query().Get("agent"),
		Limit:         limit,
		GroupSessions: r.URL.Query().Get("group") == "session",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.store.GetSession(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if sess == nil || (r.URL.Query().Get("localOnly") == "1" && sess.HostID != "local") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	checks, err := s.store.Checks(r.Context(), id)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if checks != nil {
		details, missing := ingest.RetainedTrajectory(r.Context(), s.TrajectorySources, sess, checks)
		writeJSON(w, 200, map[string]any{"session": sess, "records": details, "summarized": true, "sourceUnavailable": missing})
		return
	}
	recs, err := s.store.ListSessionRecords(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	details := ingest.Trajectory(r.Context(), s.store, s.TrajectorySources, sess, recs)
	writeJSON(w, http.StatusOK, map[string]any{"session": sess, "records": details})
}

func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	md, err := s.briefing.BuildHandoff(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"session_id": id, "markdown": md})
}

func (s *Server) handleBriefings(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list := s.store.ListBriefings
	if r.URL.Query().Get("reports") == "1" {
		list = s.store.ListReports
	}
	rows, err := list(r.Context(), kind, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for i := range rows {
		s.briefing.RestoreSubjects(r.Context(), &rows[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"briefings": rows})
}

func (s *Server) handleBriefingDetail(w http.ResponseWriter, r *http.Request) {
	row, err := s.store.GetBriefing(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if row == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "briefing not found"})
		return
	}
	s.briefing.RestoreSubjects(r.Context(), row)
	writeJSON(w, http.StatusOK, row)
}

func (s *Server) handleBriefingGenerate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind        string `json:"kind"`
		WindowStart int64  `json:"window_start"`
		WindowEnd   int64  `json:"window_end"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Kind == "" {
		req.Kind = "daily"
	}
	if req.WindowStart == 0 && req.WindowEnd == 0 {
		req.WindowStart, req.WindowEnd = s.briefing.ManualWindow(req.Kind, time.Now())
	} else {
		if req.WindowEnd == 0 {
			req.WindowEnd = time.Now().UnixMilli()
		}
		if req.WindowStart == 0 {
			req.WindowStart = req.WindowEnd - int64(24*time.Hour/time.Millisecond)
		}
	}
	row, err := s.briefing.Summarize(r.Context(), req.Kind, req.WindowStart, req.WindowEnd)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	_, _ = s.snapshot.WriteAtomic(r.Context())
	s.Notify("snapshot_updated")
	s.Notify("briefing_updated")
	if row != nil {
		display := *row
		s.briefing.RestoreSubjects(r.Context(), &display)
		row = &display
	}
	writeJSON(w, http.StatusOK, row)
}

func (s *Server) handleTaskOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActivityID string `json:"activity_id"`
		TaskID     string `json:"task_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.SetTaskOverride(r.Context(), req.ActivityID, req.TaskID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	_, _ = s.timeline.RebuildTasks(r.Context())
	s.Notify("timeline_updated")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Event string `json:"event"`
		TS    int64  `json:"ts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.TS == 0 {
		req.TS = time.Now().UnixMilli()
	}
	if err := s.store.RecordPresence(r.Context(), req.Event, req.TS); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.onPresenceFn != nil {
		s.onPresenceFn(r.Context(), req.Event)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleIngestNotify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var res IngestNotifyResult
	if s.onIngestPathsFn != nil && len(req.Paths) > 0 {
		var err error
		res, err = s.onIngestPathsFn(r.Context(), req.Paths)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if len(res.Errors) > 0 {
		status := http.StatusUnprocessableEntity
		if res.FilesUpdated > 0 {
			status = http.StatusMultiStatus
		}
		writeJSON(w, status, map[string]any{
			"ok":            false,
			"files_scanned": res.FilesScanned,
			"files_updated": res.FilesUpdated,
			"errors":        res.Errors,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"files_scanned": res.FilesScanned,
		"files_updated": res.FilesUpdated,
		"errors":        []IngestFileError{},
	})
}

// Seed the bounded file watches when a CLI already has its log open.
// FSEvents discovers new files. Never hand out SSH cursors or archives.
func (s *Server) handleActiveFiles(w http.ResponseWriter, r *http.Request) {
	var roots []string
	if s.getRootsFn != nil {
		roots = s.getRootsFn()
	}
	rows, err := s.store.DB().QueryContext(r.Context(), `
SELECT source_path, source_kind FROM source_cursors
WHERE host_id = 'local' AND status = 'active' AND source_kind IN ('jsonl','sqlite')
ORDER BY MAX(mtime_ns, wal_mtime_ns) DESC LIMIT 16`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	paths := []string{}
	for rows.Next() {
		var path, kind string
		if err := rows.Scan(&path, &kind); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if s.getRootsFn != nil && !slices.ContainsFunc(roots, func(root string) bool { return root == path || strings.HasPrefix(path, root+"/") }) {
			continue
		}
		paths = append(paths, path)
		if kind == "sqlite" {
			paths = append(paths, path+"-wal")
		}
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, paths)
}

func (s *Server) handleGetRoots(w http.ResponseWriter, _ *http.Request) {
	var roots []string
	if s.getRootsFn != nil {
		roots = s.getRootsFn()
	}
	if roots == nil {
		roots = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"roots": roots})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	if s.getConfigFn == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	cfg, err := s.getConfigFn()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if s.putConfigFn == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "config update unavailable"})
		return
	}
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.putConfigFn(raw); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.Notify("snapshot_updated")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSyncNow(w http.ResponseWriter, r *http.Request) {
	if id := r.URL.Query().Get("host"); id != "" && s.SyncHost != nil {
		if err := s.SyncHost(id); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope == "local" && s.localSyncNowFn != nil {
		if err := s.localSyncNowFn(r.Context()); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	} else if s.syncNowFn != nil {
		if err := s.syncNowFn(r.Context()); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	// Both sync callbacks publish their snapshot before returning.
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := make(chan string, 16)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subscribers, ch)
		s.mu.Unlock()
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			_, _ = w.Write([]byte("event: " + ev + "\ndata: {}\n\n"))
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var req struct {
			Retention *string `json:"retention"`
			FullText  *bool   `json:"fullText"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || (req.FullText == nil) == (req.Retention == nil) {
			http.Error(w, "expected fullText or retention", 400)
			return
		}
		var err error
		if req.Retention != nil {
			err = s.store.SetRetention(r.Context(), *req.Retention)
		} else {
			err = s.store.SetFullText(r.Context(), *req.FullText)
		}
		if err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	res := map[string]any{"compact": s.store.CompactRecords(), "fullText": s.store.FullText()}
	if mode := s.store.Retention(r.Context()); mode != "" {
		res["retention"] = mode
	}
	writeJSON(w, 200, res)
}
