package ipc

import (
	"encoding/json"
	"io"
	"marro/core/internal/index"
	"net/http"
	"strings"
	"unicode/utf8"
)

func visibility(r *http.Request) index.SessionFilter {
	var f index.SessionFilter
	if raw := r.URL.Query().Get("visibility"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return index.SessionFilter{}
		}
	}
	return f
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.FilteredLibrary(r.Context(), visibility(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) handleSessionWindowUsage(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	switch window {
	case "", "all", "1h", "1d", "7d", "30d":
	default:
		http.Error(w, "invalid window", http.StatusBadRequest)
		return
	}
	usage, err := s.snapshot.SessionWindowUsage(r.Context(), window)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (s *Server) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.SessionUsage(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) handleInsights(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.FilteredInsights(r.Context(), visibility(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) handleGroupLibrary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var f index.SessionFilter
	if q.Get("groups") != "1" || (q.Get("visibility") != "" && json.Unmarshal([]byte(q.Get("visibility")), &f) != nil) {
		http.Error(w, "invalid group query", http.StatusBadRequest)
		return
	}
	var search struct {
		Prefixes []string `json:"prefixes"`
		Messages []string `json:"messages"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil || json.Unmarshal(raw, &search) != nil || len(search.Prefixes)+len(search.Messages) > 256 {
		http.Error(w, "invalid group rules", http.StatusBadRequest)
		return
	}
	for _, p := range append(search.Prefixes, search.Messages...) {
		if strings.TrimSpace(p) == "" || utf8.RuneCountInString(strings.TrimSpace(p)) > 100 {
			http.Error(w, "invalid group prefix", http.StatusBadRequest)
			return
		}
	}
	rows, err := s.store.GroupLibrary(r.Context(), f, search.Prefixes, search.Messages)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}
