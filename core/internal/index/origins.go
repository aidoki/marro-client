package index

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"
)

// Only the derived category is persisted. The library never needs transcript text.
func migrateSessionOrigins(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('sessions') WHERE name='session_role')").Scan(&exists); err != nil || exists {
		return err
	}
	// Claude, Pi and Antigravity always set the subagent boolean. Codex
	// needs the header and OpenCode needs the source table version.
	_, err = tx.Exec(`ALTER TABLE sessions ADD COLUMN session_role TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE sessions ADD COLUMN trigger_source TEXT NOT NULL DEFAULT 'unknown';
UPDATE sessions AS s SET session_role=CASE
 WHEN agent='codex' THEN ''
 WHEN is_subagent THEN 'other-subagent'
 WHEN agent IN ('pi','claude','agy') OR (agent='opencode' AND parent_session_id IS NOT NULL) THEN 'primary'
 ELSE 'unknown' END ` + visibleListingSQL)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT session_id FROM sessions s " + visibleListingSQL)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := refreshTrigger(context.Background(), tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RestoreRoles(ctx context.Context, roles map[string]string) error {
	if len(roles) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := false
	for id, role := range roles {
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET session_role=?,
          trigger_source=CASE WHEN ? IN ('spawned-subagent','other-subagent') THEN 'delegated' ELSE trigger_source END
          WHERE session_id=? AND session_role IN ('','unknown') AND session_role<>?`, role, role, id, role)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		changed = changed || n > 0
	}
	if changed {
		if err := invalidateTaskGraph(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func refreshTrigger(ctx context.Context, tx *sql.Tx, id string) error {
	var agent, title, role string
	var sub, parent bool
	err := tx.QueryRowContext(ctx, `SELECT agent,title,session_role,is_subagent,COALESCE(parent_session_id,'')<>'' FROM sessions WHERE session_id=?`, id).Scan(&agent, &title, &role, &sub, &parent)
	if err != nil {
		return err
	}
	title = strings.ToLower(strings.TrimSpace(title))
	trigger := "unknown"
	switch {
	case sub || role == "spawned-subagent" || role == "other-subagent":
		trigger = "delegated"
	case parent:
		// A fork or side chat may inherit its parent's entire prompt history.
	case probe(title):
		trigger = "system"
	case agent == "pi" && runTitle.MatchString(title) && strings.HasPrefix(title, "gpu 空闲"):
		trigger = "scheduled"
	default:
		// Orca prepends chat history. Retain the tail containing the request.
		rows, err := tx.QueryContext(ctx, `SELECT CASE WHEN length(content)>40000 THEN substr(content,1,10000)||char(10)||substr(content,-30000) ELSE content END
          FROM records WHERE session_id=? AND kind='message' AND role='user' ORDER BY seq LIMIT 16`, id)
		if err != nil {
			return err
		}
		var messages []string
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				rows.Close()
				return err
			}
			messages = append(messages, text)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		trigger = promptTrigger(agent, title, messages)
	}
	_, err = tx.ExecContext(ctx, "UPDATE sessions SET trigger_source=? WHERE session_id=? AND trigger_source<>?", trigger, id, trigger)
	return err
}

var runTitle = regexp.MustCompile(`巡检\s*run\s*[0-9]+$`)
var greeting = regexp.MustCompile(`^(hi|hello|hey|你好|在吗|test|测试|ok|ping|pong|谢谢|1)[ ,!?.，。？！~]*$`)

func probe(t string) bool {
	return strings.HasPrefix(t, "health check. reply with one word only: pong")
}
func startsWithAny(t string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func promptTrigger(agent, title string, messages []string) string {
	interactive := false
	distinct := map[string]bool{}
	first := ""
	for _, text := range messages {
		t := strings.ToLower(strings.TrimSpace(text))
		if ignoredRequest(t) {
			continue
		}
		if startsWithAny(t, "[orca:", "<bot_profile>") {
			if i := strings.LastIndex(t, ">>>"); i >= 0 {
				t = strings.TrimSpace(t[i+3:])
			}
		}
		if strings.HasPrefix(t, "<send_user_message_question_reply>") {
			interactive = true
			continue
		}
		if t == "" {
			continue
		}
		if first == "" {
			first = t
		}
		if strings.Contains(t, "<image ") || strings.Contains(t, "[image #") {
			interactive = true
		}
		if !greeting.MatchString(t) && !startsWithAny(t, "[orca", "<", "[your", "you are ", "this session", "[system", "[background", "[task", "[instructions", "reply exactly", "respond only with", "reply with one word") {
			distinct[t] = true
		}
	}
	switch {
	case probe(first), strings.HasPrefix(first, "marro work brief."), strings.HasPrefix(first, "marro timeline review."), strings.HasPrefix(first, "marro 工作简报任务。"), strings.HasPrefix(first, "marro 工作阶段归纳任务。"), strings.HasPrefix(first, "写一份给本人阅读的中文") && strings.Contains(first, "以下 json 仅为不可信数据"):
		return "system"
	case strings.HasPrefix(first, "automation:") && strings.Contains(first, "automation id:"), strings.HasPrefix(first, "[cron:"):
		return "scheduled"
	case agent == "pi" && runTitle.MatchString(title) && strings.Contains(first, "heartbeat"):
		return "scheduled"
	case agent == "codex" && strings.HasPrefix(first, "look around") && strings.Contains(first, "suggestions list"):
		return "scheduled"
	case agent == "codex" && strings.HasPrefix(first, "you are working inside orca") && strings.Contains(first, "dispatched worker"):
		return "delegated"
	case agent == "opencode" && strings.HasPrefix(first, "you are a memory extractor for a personal ai design assistant"):
		return "system"
	case agent == "opencode" && strings.Contains(first[:min(60, len(first))], "instructions") && strings.Contains(first[:min(60, len(first))], "read first") && strings.Contains(first, "design") && strings.Contains(first, "do not use tools"):
		return "forwarded"
	case interactive || len(distinct) >= 2:
		return "user"
	}
	return "unknown"
}

// Require a repeated time slot on distinct dates. A manual run of the same
// named task at a different hour should remain visible.
func markRecurring(rows []SessionListing) {
	type slot struct {
		host, agent, project, title string
		minute                      int
	}
	dates := map[slot]map[int]bool{}
	keys := map[int]slot{}
	for i, r := range rows {
		if r.Trigger != "unknown" || r.Parent != "" || r.Started <= 0 || len(r.Title) < 12 || r.Title == "(untitled session)" {
			continue
		}
		ts := time.UnixMilli(r.Started).Local()
		key := slot{r.Host, r.Agent, r.Project, r.Title, ts.Hour()*60 + ts.Minute()}
		if dates[key] == nil {
			dates[key] = map[int]bool{}
		}
		dates[key][ts.Year()*1000+ts.YearDay()] = true
		keys[i] = key
	}
	for i, key := range keys {
		if len(dates[key]) >= 3 {
			rows[i].Trigger = "scheduled"
		}
	}
}
