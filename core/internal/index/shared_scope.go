package index

import (
	"context"
	"encoding/json"
	"path"
	"strings"
)

// SharedScope pairs each exact working directory with the host that recorded it.
type SharedScope struct {
	Projects   []SessionDirectory
	Visibility SessionFilter
	Agent      string
	FullText   bool
}

// SharedDirectories resolves host grants against the current index. Project
// name lookups also filter visibility here, before checking for ambiguity.
func (s *Store) SharedDirectories(ctx context.Context, allHosts bool, hosts []string, visibility SessionFilter) ([]SessionDirectory, error) {
	stmt := `SELECT DISTINCT s.host_id, COALESCE(NULLIF(s.cwd,''),s.repo_root,'')
        FROM sessions s ` + visibleListingSQL
	var args []any
	if !allHosts {
		ids, _ := json.Marshal(hosts)
		stmt += " AND s.host_id IN (SELECT value FROM json_each(?))"
		args = append(args, string(ids))
	}
	if ids, values := visibility.HiddenSQL(); ids != "" {
		stmt += " AND s.session_id NOT IN (" + ids + ")"
		args = append(args, values...)
	}
	rows, err := s.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []SessionDirectory
	for rows.Next() {
		var dir SessionDirectory
		if err := rows.Scan(&dir.Host, &dir.Path); err != nil {
			return nil, err
		}
		dirs = append(dirs, dir)
	}
	return dirs, rows.Err()
}

// Select is shared by search, brief lookup and usage. Apply access restrictions
// before ranking, limiting and aggregating. An empty allowlist matches nothing.
func (scope SharedScope) Select() (string, []any) {
	projects, _ := json.Marshal(scope.Projects)
	stmt := `SELECT s.session_id, s.host_id, s.native_id, s.agent, s.title, s.updated_at,
        COALESCE(NULLIF(s.cwd,''),s.repo_root,'') AS project,
        's_'||lower(substr(hex(marro_digest(s.session_id)),1,24)) AS session_ref
        FROM sessions s ` + visibleListingSQL + `
        AND (s.host_id, COALESCE(NULLIF(s.cwd,''),s.repo_root,'')) IN
            (SELECT value->>'host', value->>'path' FROM json_each(?))`
	args := []any{string(projects)}
	if scope.Agent != "" {
		stmt += " AND s.agent=?"
		args = append(args, scope.Agent)
	}
	if ids, values := scope.Visibility.HiddenSQL(); ids != "" {
		stmt += " AND s.session_id NOT IN (" + ids + ")"
		args = append(args, values...)
	}
	return stmt, args
}

type SharedMatch struct {
	Ref, Host, Agent, Title, Project string
	UpdatedAt                        int64
}

// SearchShared uses the existing index only. SSH sessions contribute metadata
// even when a legacy store also contains indexed remote records.
func (s *Store) SearchShared(ctx context.Context, scope SharedScope, query string, limit int, display func(string) string) ([]SharedMatch, bool, error) {
	s.storageMu.RLock()
	defer s.storageMu.RUnlock()
	allowed, args := scope.Select()
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil, false, nil
	}
	fts := BuildFTSQuery(query)
	body := scope.FullText && s.FullText() && fts != ""
	match := "0"
	if body {
		match = `host_id='local' AND session_id IN (
            SELECT r.session_id FROM records_fts JOIN records r ON r.rowid_id=records_fts.rowid
            WHERE r.host_id='local' AND records_fts MATCH ?
        )`
		args = append(args, "content : ("+fts+")")
	}
	stmt := `WITH allowed AS (` + allowed + `)
        SELECT session_ref,host_id,agent,title,project,updated_at,` + match + ` FROM allowed
        ORDER BY updated_at DESC,session_id`
	rows, err := s.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []SharedMatch
	for rows.Next() {
		var hit SharedMatch
		var bodyHit bool
		if err := rows.Scan(&hit.Ref, &hit.Host, &hit.Agent, &hit.Title, &hit.Project, &hit.UpdatedAt, &bodyHit); err != nil {
			return nil, false, err
		}
		// Match display text before limiting so a hidden suffix or redacted value
		// cannot be probed by searching for it.
		if !bodyHit {
			label := strings.ToLower(display(hit.Title) + "\n" + display(path.Base(hit.Project)))
			if !containsTerms(label, terms) {
				continue
			}
		}
		out = append(out, hit)
		if len(out) == limit {
			break
		}
	}
	return out, body, rows.Err()
}

func containsTerms(label string, terms []string) bool {
	for _, term := range terms {
		if !strings.Contains(label, term) {
			return false
		}
	}
	return true
}
