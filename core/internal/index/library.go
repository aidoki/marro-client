package index

import (
	"context"
	"database/sql"
)

// SessionListing deliberately excludes record bodies. A project is scoped to
// the recording host and working directory, even for identical paths on SSH.
type SessionListing struct {
	Speed                                                           string   `json:",omitempty"`
	Persistent                                                      bool     `json:",omitempty"`
	HiddenByUsage                                                   bool     `json:",omitempty"`
	HiddenByPath                                                    bool     `json:",omitempty"`
	Cwd                                                             string   `json:",omitempty"`
	RepoRoot                                                        string   `json:",omitempty"`
	OriginHints                                                     []string `json:",omitempty"`
	MatchedPrefixes                                                 []string `json:",omitempty"`
	MatchedMessages                                                 []string `json:",omitempty"`
	ID, Host, Agent, Title, Project, Branch, Model, Outcome, Parent string
	Role, Trigger                                                   string
	Subagent, Hidden                                                bool
	Started, Updated                                                int64
	Days                                                            []UsageDay
	Context                                                         map[string]int64
	Turns                                                           int
}

type UsageDay struct {
	Date                                 string
	Events                               int64
	Tokens, Cache                        *int64
	Input, Output, CacheWrite, Reasoning *int64
	Tools, Commands, Skills, Categories  map[string]int64
}

const listingFields = `s.session_id, s.host_id, s.agent, s.title, COALESCE(NULLIF(s.cwd,''),s.repo_root,''),
 COALESCE(s.git_branch,''),COALESCE(s.model,''),s.last_outcome,COALESCE(s.parent_session_id,''),s.is_subagent,s.started_at,s.updated_at,
 COALESCE(NULLIF(s.session_role,''),'unknown'),s.trigger_source,s.speed,s.persistent`

func (r *SessionListing) scanFields(rest ...any) []any {
	return append([]any{&r.ID, &r.Host, &r.Agent, &r.Title, &r.Project, &r.Branch, &r.Model, &r.Outcome, &r.Parent,
		&r.Subagent, &r.Started, &r.Updated, &r.Role, &r.Trigger, &r.Speed, &r.Persistent}, rest...)
}

const visibleListingSQL = `WHERE NOT (s.agent='codex' AND (
 instr(COALESCE(s.source_path,''),'/archived_sessions/')>0 OR
 instr(COALESCE(s.source_path,''),'/background-run-usage/codex/')>0 OR
 COALESCE(s.source_path,'') LIKE '%.jsonl.zst'))`

// LatestLocalSessionProvider never skips an unknown provider in favor of an older session.
func (s *Store) LatestLocalSessionProvider(ctx context.Context) (agent, provider string, err error) {
	err = s.db.QueryRowContext(ctx, `
SELECT s.agent, COALESCE(NULLIF(TRIM(s.provider),''),
 (SELECT u.provider FROM usage_events u WHERE u.session_id=s.session_id AND u.host_id='local'
  ORDER BY u.ts DESC, u.rowid DESC LIMIT 1), '')
FROM sessions s `+visibleListingSQL+` AND s.host_id='local'
ORDER BY s.updated_at DESC, s.session_id LIMIT 1`).Scan(&agent, &provider)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return agent, provider, err
}

// Normalize each event before summing. The same session may have requests
// with different provider counter semantics. Unknown components remain NULL.
const uncachedInputSQL = `CASE WHEN input_includes_cache=1 THEN
 MAX(0,input_tokens-COALESCE(cache_read_tokens,0)-COALESCE(cache_write_tokens,0)) ELSE input_tokens END`
const plainOutputSQL = `CASE WHEN output_includes_reasoning=1 THEN
 MAX(0,output_tokens-COALESCE(reasoning_tokens,0)) ELSE output_tokens END`

func (s *Store) SessionLibrary(ctx context.Context) ([]SessionListing, error) {
	return s.FilteredLibrary(ctx, SessionFilter{})
}

func (s *Store) FilteredLibrary(ctx context.Context, filter SessionFilter) ([]SessionListing, error) {
	return libraryRows(ctx, s.db, filter, false)
}

type libraryQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func libraryRows(ctx context.Context, db libraryQuery, filter SessionFilter, groups bool) ([]SessionListing, error) {
	// Reuse daily totals for visibility instead of scanning usage_events twice.
	flag, args := (SessionFilter{Paths: filter.Paths}).listingFlag()
	total, lowUsage := "", "0"
	if filter.Minimum > 0 {
		total = ", SUM(SUM(" + EventTokensSQL + ")) OVER (PARTITION BY session_id) AS session_tokens"
		lowUsage = "COALESCE(u.session_tokens < ?, 0)"
		args = append(args, filter.Minimum)
	}
	paths := ""
	if groups {
		paths = ",COALESCE(s.cwd,''),COALESCE(s.repo_root,'')"
	}
	rows, err := db.QueryContext(ctx, `
SELECT `+listingFields+`,`+flag+`,`+lowUsage+`,
 u.day,u.events,u.tokens,u.cache`+paths+`
FROM sessions s LEFT JOIN (
 SELECT session_id, date_local day, SUM(`+EventCountSQL+`) events, SUM(`+EventTokensSQL+`) tokens, SUM(cache_read_tokens) cache`+total+`
 FROM usage_events GROUP BY session_id, date_local
) u ON s.session_id=u.session_id
`+visibleListingSQL+`
ORDER BY s.updated_at DESC, s.session_id,u.day`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionListing{}
	for rows.Next() {
		var r SessionListing
		var date *string
		var count *int64
		var day UsageDay
		dest := r.scanFields(&r.HiddenByPath, &r.HiddenByUsage, &date, &count, &day.Tokens, &day.Cache)
		if groups {
			dest = append(dest, &r.Cwd, &r.RepoRoot)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		r.Hidden = r.HiddenByPath || r.HiddenByUsage
		if groups && r.Hidden {
			continue
		}
		if len(out) == 0 || out[len(out)-1].ID != r.ID {
			if groups && r.Trigger == "scheduled" {
				r.addHint("schedule_template")
			}
			r.Days = []UsageDay{}
			out = append(out, r)
		}
		if date != nil {
			day.Date = *date
			day.Events = *count
			last := &out[len(out)-1]
			last.Days = append(last.Days, day)
		}
	}
	markRecurring(out)
	return out, rows.Err()
}

type SessionUsage struct {
	ID, RecordID, Model, Provider, Date                    string
	Speed                                                  string   `json:",omitempty"`
	EstimatedMultiplier                                    *float64 `json:",omitempty"`
	TS                                                     int64
	Input, Output, CacheRead, CacheWrite, Reasoning, Total *int64
	UncachedInput, PlainOutput                             *int64
}

func (s *Store) SessionUsage(ctx context.Context, id string) ([]SessionUsage, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT usage_event_id, COALESCE(record_id,''), COALESCE(model,''), COALESCE(provider,''),date_local,ts,speed,
 CASE WHEN cost_multiplier>1 AND (`+RecordedUSDSQL+`) IS NULL THEN cost_multiplier END,
 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, `+EventTokensSQL+`,`+uncachedInputSQL+`,`+plainOutputSQL+`
FROM usage_events WHERE session_id=? ORDER BY ts,usage_event_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionUsage{}
	for rows.Next() {
		var r SessionUsage
		if err := rows.Scan(&r.ID, &r.RecordID, &r.Model, &r.Provider, &r.Date, &r.TS, &r.Speed, &r.EstimatedMultiplier,
			&r.Input, &r.Output, &r.CacheRead, &r.CacheWrite, &r.Reasoning, &r.Total, &r.UncachedInput, &r.PlainOutput); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
