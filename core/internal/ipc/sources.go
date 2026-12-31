package ipc

import (
	"context"
	"io"
	"net/http"

	"marro/core/internal/ingest"
	"marro/core/internal/source"
)

// SourceManager is private to the local Core socket. Peer HTTP requests never
// accept definitions, directory selections or executable discovery commands.
type SourceManager interface {
	Settings() any
	Preview(context.Context, *source.Catalog) (ingest.SourcePreview, error)
	Apply(context.Context, *source.Catalog) error
	Parse([]byte) (source.Catalog, error)
}

func (s *Server) handleSources(w http.ResponseWriter, r *http.Request) {
	if s.Sources == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "source configuration unavailable"})
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.Sources.Settings())
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, source.MaxBytes))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	catalog, err := s.Sources.Parse(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var result any
	switch r.URL.Path {
	case "/v1/sources/validate":
		// Syntax and supported capabilities only. Don't probe imported paths
		// until the user has seen and approved the directory list.
		result = catalog
	case "/v1/sources/preview":
		result, err = s.Sources.Preview(r.Context(), &catalog)
	case "/v1/sources":
		err = s.Sources.Apply(r.Context(), &catalog)
		if err == nil {
			s.Notify("sources_updated")
			result = map[string]bool{"ok": true}
		}
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
