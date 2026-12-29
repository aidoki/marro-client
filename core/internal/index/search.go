package index

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only quick search returns previews. Full records remain available through the session API.
func searchExcerpt(content, query string) string {
	const width = 180
	text := strings.Join(strings.Fields(content), " ")
	if utf8.RuneCountInString(text) <= width {
		return text
	}
	pos := 0
	folded := strings.ToLower(text)
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if idx := strings.Index(folded, term); idx >= 0 {
			pos = utf8.RuneCountInString(folded[:idx])
			break
		}
	}
	runes := []rune(text)
	start := max(0, pos-28)
	end := min(len(runes), start+width)
	preview := strings.TrimFunc(string(runes[start:end]), unicode.IsSpace)
	if start > 0 {
		preview = "…" + preview
	}
	if end < len(runes) {
		preview += "…"
	}
	return preview
}

// Metadata remains searchable when a source is offline or the user has not
// enabled a content index. Filter hidden sessions before applying the limit.
func (s *Store) metadataSearch(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	terms := strings.Fields(q.Query)
	if len(terms) == 0 {
		return nil, nil
	}
	stmt := `SELECT session_id,host_id,agent,title,coalesce(repo_root,''),coalesce(cwd,''),native_id,updated_at FROM sessions WHERE 1`
	var args []any
	if q.HostID != "" {
		stmt += " AND host_id=?"
		args = append(args, q.HostID)
	}
	if q.Agent != "" {
		stmt += " AND agent=?"
		args = append(args, q.Agent)
	}
	if h, v := q.Filter.HiddenSQL(); h != "" {
		stmt += " AND session_id NOT IN (" + h + ")"
		args = append(args, v...)
	}
	for _, term := range terms {
		stmt += ` AND instr(lower(native_id||char(10)||title||char(10)||coalesce(repo_root,'')||char(10)||coalesce(cwd,'')||char(10)||coalesce(source_path,'')),lower(?))>0`
		args = append(args, term)
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, stmt+" ORDER BY updated_at DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.SessionID, &h.HostID, &h.Agent, &h.Title, &h.RepoRoot, &h.Cwd, &h.NativeID, &h.TS); err != nil {
			return nil, err
		}
		h.Kind = "session"
		h.RecordID = h.SessionID
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// SetFullText controls only the optional term index. Never retain input text.
func (s *Store) SetFullText(ctx context.Context, on bool) error {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if on == s.FullText() {
		return nil
	}
	if !s.compact {
		return errors.New("compact the legacy index first")
	}
	stmt := ftsSchema
	if !on {
		stmt = "DROP TABLE records_fts"
	}
	if _, err := s.db.ExecContext(ctx, stmt); err != nil {
		return err
	}
	s.fullText.Store(on)
	return nil
}
