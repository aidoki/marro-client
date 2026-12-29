package ipc

import (
	"encoding/json"
	"errors"
	"net/http"

	"marro/core/internal/briefing"
)

func (s *Server) handleBriefingPrompt(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	var err error
	if r.Method == http.MethodPut {
		var req struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err = s.briefing.SaveReportPrompt(kind, req.Text); err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	} else {
		var p briefing.Prompt
		if p, err = s.briefing.ReportPrompt(kind); err == nil {
			writeJSON(w, http.StatusOK, p)
			return
		}
	}
	status := http.StatusInternalServerError
	if errors.Is(err, briefing.ErrInvalidPrompt) {
		status = http.StatusBadRequest
	}
	writeErr(w, status, err)
}
