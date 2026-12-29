package ipc

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// Only configured local roots are eligible. A client with a different source
// layout can still read the explicitly requested directory with the file puller.
func (s *Server) handlePeerIndex(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	discover := q.Get("discover") == "1"
	limit := 64
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 64 {
			http.Error(w, "invalid page limit", 400)
			return
		}
		limit = n
	}
	var requested map[string]string
	after, err := strconv.ParseInt(q.Get("after"), 10, 64)
	if err != nil || after < 0 || (!discover && (json.Unmarshal([]byte(q.Get("roots")), &requested) != nil || len(requested) == 0)) {
		http.Error(w, "invalid peer query", 400)
		return
	}
	if s.TrajectorySources == nil {
		http.NotFound(w, r)
		return
	}
	roots, ok := s.TrajectorySources.PeerRoots(requested, discover)
	if !ok {
		http.Error(w, "incompatible roots", 409)
		return
	}
	page, err := s.store.ExportPeerPage(r.Context(), roots, q.Get("epoch"), after, limit)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if q.Get("retention") != "1" {
		for _, item := range page.Items {
			if item.Checks != nil {
				http.Error(w, "update peer to read summaries", 426)
				return
			}
		}
	}
	if s.store.CompactRecords() && q.Get("facts") != "1" {
		for _, item := range page.Items {
			if len(item.Records) > 0 {
				http.Error(w, "update peer to read compact records", 426)
				return
			}
		}
	}
	writeJSON(w, 200, page)
}
