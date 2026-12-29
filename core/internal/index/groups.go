package index

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// Match supplied rules in the same snapshot as visibility. Neither prompt
// bodies nor fingerprints of private requests leave the index.
func (s *Store) GroupLibrary(ctx context.Context, f SessionFilter, prefixes, messages []string) ([]SessionListing, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := libraryRows(ctx, tx, f, true)
	if err != nil {
		return nil, err
	}
	if err := matchGroupRequests(ctx, tx, rows, prefixes, messages, true); err != nil {
		return nil, err
	}
	return rows, nil
}

func matchGroupRequests(ctx context.Context, tx *sql.Tx, rows []SessionListing, prefixes, messages []string, readMessages bool) error {
	for i := range rows {
		r := &rows[i]
		if r.Trigger == "scheduled" && len(r.OriginHints) == 0 {
			r.addHint("recurring")
		}
	}
	if !readMessages {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `SELECT substr(content,1,40000) FROM records WHERE session_id=? AND kind='message' AND role='user' ORDER BY seq LIMIT 16`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	normalized := make([]string, len(prefixes))
	for i, p := range prefixes {
		normalized[i] = strings.ToLower(strings.TrimSpace(p))
	}
	patterns := make([][]string, len(messages))
	for i, m := range messages {
		patterns[i] = strings.Split(strings.ToLower(strings.TrimSpace(m)), "*")
	}
	for i := range rows {
		r := &rows[i]
		// Forks and subagents can contain a copy of their parent's initial messages.
		if r.Parent != "" || r.Subagent || r.Role == "spawned-subagent" || r.Role == "other-subagent" {
			continue
		}
		inputs, err := stmt.QueryContext(ctx, r.ID)
		if err != nil {
			return err
		}
		var first string
		for inputs.Next() {
			var raw string
			if err := inputs.Scan(&raw); err != nil {
				inputs.Close()
				return err
			}
			first = r.groupRequest(raw, func(text string) {
				for n, parts := range patterns {
					if matchesMessage(text, parts) && !slices.Contains(r.MatchedMessages, messages[n]) {
						r.MatchedMessages = append(r.MatchedMessages, messages[n])
					}
				}
			})
			if first != "" {
				break
			}
		}
		if err := inputs.Close(); err != nil {
			return err
		}
		if err := inputs.Err(); err != nil {
			return err
		}
		for n, p := range normalized {
			if p != "" && strings.HasPrefix(first, p) {
				r.MatchedPrefixes = append(r.MatchedPrefixes, prefixes[n])
			}
		}
	}
	return nil
}

func ignoredRequest(t string) bool {
	return startsWithAny(t, "# agents.md", "<environment_context>", "<system-reminder>", "<turn_aborted>", "<user_instructions>", "<guardian_context_omission>", "[orca rules update:", "<ide_opened_file>", "<local-command-caveat>")
}

// The first fragment is anchored. Subsequent fragments must occur in order.
func matchesMessage(text string, parts []string) bool {
	rest, ok := strings.CutPrefix(text, parts[0])
	if !ok || parts[0] == "" {
		return false
	}
	for _, part := range parts[1:] {
		_, rest, ok = strings.Cut(rest, part)
		if !ok {
			return false
		}
	}
	return true
}

func (r *SessionListing) groupRequest(raw string, match func(string)) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	// A profile and an Orca context header may wrap one another.
	for depth := 0; depth < 4 && startsWithAny(t, "[orca:", "<bot_profile>"); depth++ {
		// Match the header separately so wildcards cannot reach quoted history.
		header, _, _ := strings.Cut(t, "\n")
		header, _, _ = strings.Cut(header, "<<<")
		if strings.HasPrefix(t, "<bot_profile>") {
			match("<bot_profile>")
			r.addHint("bot_profile")
			if _, tail, ok := strings.Cut(t, "</bot_profile>"); ok {
				t = strings.TrimSpace(tail)
				continue
			}
		} else {
			match(header)
			r.addHint("orca")
			if header, tail, ok := strings.Cut(t, "]\n"); ok && !strings.Contains(header, "<<<") {
				t = strings.TrimSpace(tail)
				continue
			}
		}
		// Do not infer a request from an unterminated block of quoted history.
		end := strings.LastIndex(t, ">>>")
		if end < 0 {
			return ""
		}
		t = strings.TrimSpace(t[end+3:])
	}
	if ignoredRequest(t) || startsWithAny(t, "<send_user_message_question_reply>", "[orca:", "<bot_profile>") {
		return ""
	}
	if t != "" {
		match(t)
	}
	if strings.HasPrefix(t, "you are working inside orca") && strings.Contains(t, "dispatched worker") {
		r.addHint("orca_worker")
	}
	return t
}

func (r *SessionListing) addHint(h string) {
	if !slices.Contains(r.OriginHints, h) {
		r.OriginHints = append(r.OriginHints, h)
	}
}
