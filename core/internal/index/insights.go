package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"marro/core/internal/i18n"
)

// Only the derived data is cached. Listing metadata is always read directly
// so renaming a session doesn't require rescanning the conversation.
type insightData struct {
	Context map[string]int64
	Turns   int
	Days    []UsageDay
}

func (data insightData) apply(row *SessionListing) {
	row.Context, row.Turns, row.Days = data.Context, data.Turns, data.Days
}

// Insights returns the latest prompt composition and per-UTC-day aggregates.
func (s *Store) Insights(ctx context.Context) ([]SessionListing, error) {
	return s.FilteredInsights(ctx, SessionFilter{})
}

func (s *Store) FilteredInsights(ctx context.Context, filter SessionFilter) ([]SessionListing, error) {
	flag, args := filter.listingFlag()
	s.insightsMu.Lock()
	defer s.insightsMu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+listingFields+`,`+flag+`,i.body
 FROM sessions s LEFT JOIN session_insights i ON i.session_id=s.session_id
 `+visibleListingSQL+` ORDER BY s.updated_at DESC,s.session_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionListing{}
	var missing []int
	for rows.Next() {
		var r SessionListing
		var body []byte
		if err := rows.Scan(&r.ID, &r.Host, &r.Agent, &r.Title, &r.Project, &r.Branch, &r.Model, &r.Outcome, &r.Parent, &r.Subagent, &r.Started, &r.Updated, &r.Role, &r.Trigger, &r.Hidden, &body); err != nil {
			return nil, err
		}
		var data insightData
		if len(body) > 0 && json.Unmarshal(body, &data) == nil {
			data.apply(&r)
		} else {
			missing = append(missing, len(out))
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Release the single database connection between batches so a cold cache
	// doesn't starve ingestion or other IPC requests.
	for batch := range slices.Chunk(missing, 64) {
		if err := s.rebuildInsights(ctx, out, batch); err != nil {
			return nil, err
		}
	}
	markRecurring(out)
	return out, nil
}

type insightAccumulator struct {
	insightData
	byDate     map[string]*UsageDay
	prefix     map[string]int64
	skillCalls map[string]bool
}

func (a *insightAccumulator) day(date string) *UsageDay {
	if d := a.byDate[date]; d != nil {
		return d
	}
	d := &UsageDay{Date: date, Tools: map[string]int64{}, Commands: map[string]int64{}, Skills: map[string]int64{}, Categories: map[string]int64{}}
	a.byDate[date] = d
	return d
}

func (s *Store) rebuildInsights(ctx context.Context, out []SessionListing, indices []int) error {
	ids := make([]string, 0, len(indices))
	pending := make(map[string]*insightAccumulator, len(indices))
	for _, i := range indices {
		id := out[i].ID
		ids = append(ids, id)
		pending[id] = &insightAccumulator{
			insightData: insightData{Context: map[string]int64{}, Days: []UsageDay{}},
			byDate:      map[string]*UsageDay{}, prefix: map[string]int64{}, skillCalls: map[string]bool{},
		}
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := aggregateUsage(ctx, tx, string(data), pending); err != nil {
		return err
	}
	if err := aggregateRecords(ctx, tx, string(data), pending); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO session_insights(session_id,body) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, i := range indices {
		a := pending[out[i].ID]
		for _, date := range slices.Sorted(maps.Keys(a.byDate)) {
			a.Days = append(a.Days, *a.byDate[date])
		}
		a.apply(&out[i])
		body, err := json.Marshal(a.insightData)
		if err != nil {
			return err
		}
		if _, err = stmt.ExecContext(ctx, out[i].ID, body); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func aggregateUsage(ctx context.Context, tx *sql.Tx, ids string, pending map[string]*insightAccumulator) error {
	rows, err := tx.QueryContext(ctx, `SELECT session_id,COALESCE(CASE WHEN ts>0 THEN date(ts/1000.0,'unixepoch') END,'') day,
 SUM(`+eventCountSQL+`),SUM(`+EventTokensSQL+`),SUM(cache_read_tokens),SUM(`+uncachedInputSQL+`),
 SUM(`+plainOutputSQL+`),SUM(cache_write_tokens),SUM(reasoning_tokens)
 FROM usage_events WHERE session_id IN (SELECT value FROM json_each(?))
 GROUP BY session_id,day`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var date string
		var d UsageDay
		if err := rows.Scan(&id, &date, &d.Events, &d.Tokens, &d.Cache, &d.Input, &d.Output, &d.CacheWrite, &d.Reasoning); err != nil {
			return err
		}
		day := pending[id].day(date)
		day.Events, day.Tokens, day.Cache = d.Events, d.Tokens, d.Cache
		day.Input, day.Output, day.CacheWrite, day.Reasoning = d.Input, d.Output, d.CacheWrite, d.Reasoning

	}
	return rows.Err()
}

// Match ContextProjection: a turn is the complete prefix through one user
// message. Tool calls are assistant output here, unlike the overview chart.
func contextCategory(kind, role string) string {
	switch kind {
	case "system", "developer":
		return "system"
	case "context", "request":
		return "inject"
	case "tool_call", "reasoning":
		return "assistant"
	case "tool_result":
		return "tool"
	case "message":
		if role == "user" {
			return "user"
		}
		return "assistant"
	case "skill":
		return "skill"
	}
	return ""
}

type insightRecord struct {
	kind, role, name, excerpt, command, skill, call string
	ts, size, toolTokens, schemaTokens              int64
}

func (a *insightAccumulator) add(r insightRecord) {
	estimate := (r.size + 3) / 4
	if category := contextCategory(r.kind, r.role); category != "" {
		a.prefix[category] += estimate
		if category == "user" {
			a.Turns++
			maps.Copy(a.Context, a.prefix)
		}
	}
	if r.ts <= 0 {
		return
	}
	category := overviewCategory(r.kind, r.role, r.name)
	if r.kind == "skill" {
		category = "skill"
	}
	if category == "" {
		return
	}
	if r.excerpt != "" {
		r.command, r.skill = overviewNames(r.kind, r.role, r.name, r.excerpt)
	}
	day := a.day(time.UnixMilli(r.ts).UTC().Format(time.DateOnly))
	switch r.kind {
	case "tool_call":
		if r.name == "" {
			day.Tools[i18n.Text("其他工具", "Other tools")]++
		} else if name := safeMetricName(r.name); name != "" {
			day.Tools[name]++
		}
		if r.command != "" {
			day.Commands[r.command]++
		}
		if r.skill != "" && r.call != "" {
			a.skillCalls[r.call] = true
		}
		if r.toolTokens >= 0 {
			estimate = r.toolTokens
		} else if strings.HasPrefix(strings.TrimSpace(r.excerpt), "{") {
			estimate = (int64(len(r.name)) + r.size + 3) / 4
		}
		if r.schemaTokens > 0 {
			day.Categories["tools"] += r.schemaTokens
		}
	case "tool_result":
		if r.excerpt == "Tool result" {
			estimate = 0
		}
		if a.skillCalls[r.call] {
			category = "skill"
			delete(a.skillCalls, r.call)
		}
	case "message", "context", "request":
		if r.skill != "" {
			category = "skill"
		}
	}
	if r.skill != "" {
		day.Skills[r.skill]++
	}
	if estimate > 0 {
		day.Categories[category] += estimate
	}
}

// octet_length reads UTF-8 byte counts without materializing large bodies.
// Only inspect bounded candidates for embedded skills or legacy tool JSON.
func aggregateRecords(ctx context.Context, tx *sql.Tx, ids string, pending map[string]*insightAccumulator) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.session_id,r.kind,r.role,COALESCE(r.tool_name,''),COALESCE(r.ts,0),r.body_size,
 CASE
 WHEN r.kind='tool_call' AND o.record_id IS NULL AND octet_length(r.content)<=65536 THEN r.content
 WHEN r.kind='tool_result' AND octet_length(r.content)=11 THEN r.content
 WHEN r.kind IN ('context','request') OR (r.kind='message' AND r.role='user')
 THEN CASE WHEN octet_length(r.content)<=512 THEN r.content ELSE substr(r.content,1,300)||substr(r.content,-16) END
 ELSE '' END,
 COALESCE(o.command,''),COALESCE(o.skill,''),COALESCE(o.call_id,''),COALESCE(o.tool_tokens,-1),COALESCE(o.schema_tokens,0)
 FROM record_projection r LEFT JOIN record_overview o ON o.record_id=CASE WHEN r.kind IN ('tool_call','tool_result') THEN r.overview_key END
 WHERE r.session_id IN (SELECT value FROM json_each(?))
 ORDER BY r.session_id,r.seq,r.rowid_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	var id string
	var r insightRecord
	for rows.Next() {
		if err := rows.Scan(&id, &r.kind, &r.role, &r.name, &r.ts, &r.size, &r.excerpt, &r.command, &r.skill, &r.call, &r.toolTokens, &r.schemaTokens); err != nil {
			return err
		}
		pending[id].add(r)
	}
	return rows.Err()
}
