package agentapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"marro/core/internal/index"
	"marro/core/internal/outcome"
	"marro/core/internal/timeline"
)

type SearchInput struct {
	Query   string `json:"query" jsonschema:"Required keywords in the title or project name; may also match shared indexed text on this Mac. Maximum 200 characters."`
	Host    string `json:"host,omitempty" jsonschema:"Optional exact host ID from a result. Use local for this Mac. Omit to search all shared hosts."`
	Agent   string `json:"agent,omitempty" jsonschema:"Optional exact agent, e.g. codex, claude, agy, pi or opencode."`
	Project string `json:"project,omitempty" jsonschema:"Optional project_ref or unique short project name. No absolute paths."`
	Limit   int    `json:"limit,omitempty" jsonschema:"Number of sessions, 1 to 20. Defaults to 5."`
}

type SearchResult struct {
	Coverage string    `json:"coverage" jsonschema:"metadata_only or metadata_and_indexed_text. Only local results can match indexed text. Older text may not be indexed."`
	More     bool      `json:"more"`
	Sessions []Session `json:"sessions"`
}

type Session struct {
	Ref        string `json:"session_ref"`
	Host       string `json:"host" jsonschema:"Recording host ID. Only local results support get_session_brief."`
	Project    string `json:"project"`
	ProjectRef string `json:"project_ref"`
	Agent      string `json:"agent"`
	Title      string `json:"title"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

type BriefInput struct {
	SessionRef string `json:"session_ref" jsonschema:"The opaque session_ref returned by search_sessions."`
}

type BriefResult struct {
	Session      Session  `json:"session"`
	Goal         string   `json:"goal" jsonschema:"Latest available user intent, falling back to the session title."`
	LastResult   string   `json:"last_result,omitempty" jsonschema:"Short reported result in the latest turn, not an independent check."`
	Verification string   `json:"verification" jsonschema:"Last explicit test signal in the latest turn: passed, failed or unknown."`
	FollowUp     []string `json:"follow_up" jsonschema:"Explicit next steps or pending checks. Empty does not imply completion."`
	Coverage     string   `json:"coverage" jsonschema:"recent_indexed_facts, recent_facts_and_local_reply or metadata_only. Never a complete transcript."`
}

func projectRef(host, dir string) string {
	// Preserve references from local-only versions and keep identical paths distinct.
	if host != "local" {
		dir = host + "\x00" + dir
	}
	digest := sha256.Sum256([]byte(dir))
	return "p_" + hex.EncodeToString(digest[:8])
}

func (s *Service) scope(ctx context.Context, g *grant, host, project, agent string) (index.SharedScope, error) {
	var scope index.SharedScope
	if g.Visibility == nil {
		return scope, errDenied
	}
	if len(agent) > 64 || len(project) > 512 || strings.ContainsAny(project, "/\\") ||
		(host != "" && host != "local" && !validRemoteHost(host)) {
		return scope, errInvalid
	}
	scope = index.SharedScope{Visibility: *g.Visibility, Agent: agent}
	var candidates []index.SessionDirectory
	switch g.Scope {
	case "", "projects":
		if len(g.Projects) == 0 && (host == "local" || len(g.RemoteProjects) == 0) {
			return scope, errDenied
		}
		for _, dir := range g.Projects {
			candidates = append(candidates, index.SessionDirectory{Host: "local", Path: dir})
		}
		candidates = append(candidates, g.RemoteProjects...)
	case "hosts", "all":
		hosts := g.Hosts
		if g.Scope == "hosts" {
			if len(hosts) == 0 || (host == "local" && !slices.Contains(hosts, "local")) {
				return scope, errDenied
			}
			if host != "" && !slices.Contains(hosts, host) {
				return scope, errNotFound
			}
		}
		if host != "" {
			hosts = []string{host}
		}
		allHosts := g.Scope == "all" && host == ""
		var filter index.SessionFilter
		if project != "" {
			// Hidden projects must not affect resolution of a name or reference.
			filter = *g.Visibility
		} else {
			// Select applies visibility to the final read. Coverage must not
			// reveal whether this Mac has any sessions behind those filters.
			scope.FullText = g.FullText && (allHosts || slices.Contains(hosts, "local"))
		}
		var err error
		candidates, err = s.store.SharedDirectories(ctx, allHosts, hosts, filter)
		if err != nil {
			return scope, err
		}
	default:
		return scope, errDenied
	}
	for _, dir := range candidates {
		if (host != "" && dir.Host != host) || (dir.Host != "local" && !validRemoteHost(dir.Host)) || !validProject(dir.Path) {
			continue
		}
		if project == "" || project == projectRef(dir.Host, dir.Path) || project == publicText(path.Base(dir.Path)) {
			scope.Projects = append(scope.Projects, dir)
			if dir.Host == "local" {
				scope.FullText = g.FullText
			}
		}
	}
	if project != "" && len(scope.Projects) > 1 {
		return scope, errInvalid
	}
	if len(scope.Projects) == 0 && (project != "" || g.Scope == "" || g.Scope == "projects") {
		return scope, errNotFound
	}
	return scope, nil
}

var credential = regexp.MustCompile(`(?i)(?:api[_-]?key|password|token|secret|authorization)["']?\s*[:=].*`)

func publicText(text string) string {
	return strings.Join(strings.Fields(timeline.ReviewLabel(credential.ReplaceAllString(text, "…"))), " ")
}

func session(hit index.SharedMatch) Session {
	row := Session{Ref: hit.Ref, Host: hit.Host, Project: publicText(path.Base(hit.Project)), ProjectRef: projectRef(hit.Host, hit.Project),
		Agent: publicText(hit.Agent), Title: publicText(hit.Title)}
	if hit.UpdatedAt > 0 {
		row.UpdatedAt = time.UnixMilli(hit.UpdatedAt).UTC().Format(time.RFC3339)
	}
	return row
}

func (s *Service) search(ctx context.Context, g *grant, in SearchInput) (SearchResult, error) {
	out := SearchResult{Sessions: []Session{}, Coverage: "metadata_only"}
	if !g.Search {
		return out, errDenied
	}
	if in.Limit == 0 {
		in.Limit = 5
	}
	if in.Limit < 1 || in.Limit > 20 || strings.TrimSpace(in.Query) == "" || utf8.RuneCountInString(in.Query) > 200 ||
		len(strings.Fields(in.Query)) > 20 || strings.ContainsRune(in.Query, 0) {
		return out, errInvalid
	}
	scope, err := s.scope(ctx, g, in.Host, in.Project, in.Agent)
	if err != nil {
		return out, err
	}
	rows, body, err := s.store.SearchShared(ctx, scope, in.Query, in.Limit+1, publicText)
	if err != nil {
		return out, err
	}
	if body {
		out.Coverage = "metadata_and_indexed_text"
	}
	out.More = len(rows) > in.Limit
	for _, hit := range rows[:min(len(rows), in.Limit)] {
		out.Sessions = append(out.Sessions, session(hit))
	}
	return out, nil
}

var (
	validRef = regexp.MustCompile("^s_[0-9a-f]{24}$")
	nextStep = regexp.MustCompile("(?i)^[-*# ]*(?:todo|follow[- ]?up|next steps?|待办|待跟进|下一步)[* ]*[:：][* ]*(.+)$")
)

func (s *Service) brief(ctx context.Context, g *grant, in BriefInput) (BriefResult, error) {
	out := BriefResult{Coverage: "metadata_only", Verification: "unknown", FollowUp: []string{}}
	if !g.Search || !g.Brief {
		return out, errDenied
	}
	if !validRef.MatchString(in.SessionRef) {
		return out, errInvalid
	}
	scope, err := s.scope(ctx, g, "local", "", "")
	if err != nil {
		return out, err
	}
	header, reply, err := s.briefFacts(ctx, scope, in.SessionRef, &out)
	if err != nil {
		return out, err
	}
	// Compact storage keeps only the first line. Use a verified local reply
	// for explicit follow-ups without storing extra text in the index.
	if s.LocalReply != nil && len(reply.Digest) > 0 && reply.BodySize > len(reply.Content) {
		if verified := s.LocalReply(ctx, header, reply); verified != "" {
			reply.Content = verified
			out.Coverage = "recent_facts_and_local_reply"
		}
	}
	out.summarize(reply.Content)
	if out.Verification == "failed" {
		out.FollowUp = append(out.FollowUp, "Review the failed check.")
	}
	return out, nil
}

// Resolve the reference and read the latest turn in one snapshot. A separate
// indexed lookup avoids materializing the entire compact records view.
func (s *Service) briefFacts(ctx context.Context, scope index.SharedScope, ref string, out *BriefResult) (header index.SessionRow, reply index.RecordRow, err error) {
	tx, err := s.store.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return header, reply, err
	}
	defer tx.Rollback()
	allowed, args := scope.Select()
	var hit index.SharedMatch
	err = tx.QueryRowContext(ctx, `WITH allowed AS (`+allowed+`)
        SELECT session_id,native_id,session_ref,host_id,agent,title,project,updated_at
        FROM allowed WHERE session_ref=? AND host_id='local'`, append(args, ref)...).Scan(
		&header.SessionID, &header.NativeID, &hit.Ref, &hit.Host, &hit.Agent, &hit.Title, &hit.Project, &hit.UpdatedAt)
	if err == sql.ErrNoRows {
		return header, reply, errNotFound
	}
	if err != nil {
		return header, reply, err
	}
	header.HostID, header.Agent = hit.Host, hit.Agent
	out.Session = session(hit)
	out.Goal = out.Session.Title
	rows, err := tx.QueryContext(ctx, `SELECT record_id,kind,role,substr(content,1,2048),
        ts,COALESCE(source_path,''),digest,body_size FROM record_projection
        WHERE session_id=? AND host_id='local' ORDER BY seq DESC,rowid_id DESC LIMIT 128`, header.SessionID)
	if err != nil {
		return header, reply, err
	}
	defer rows.Close()
	for rows.Next() {
		var r index.RecordRow
		if err := rows.Scan(&r.RecordID, &r.Kind, &r.Role, &r.Content, &r.TS, &r.SourcePath, &r.Digest, &r.BodySize); err != nil {
			return header, reply, err
		}
		out.Coverage = "recent_indexed_facts"
		if r.Kind == "message" || r.Kind == "request" {
			if r.Role == "user" {
				if goal := publicText(r.Content); goal != "" {
					out.Goal = goal
				}
				break
			}
			if r.Role == "assistant" && reply.RecordID == "" && r.BodySize > 0 {
				header.SourcePath = r.SourcePath
				r.SessionID, r.HostID = header.SessionID, header.HostID
				reply = r
			}
		}
		if (r.Kind == "tool_result" || r.Kind == "error") && out.Verification == "unknown" {
			switch {
			case outcome.IsTestFailText(r.Content):
				out.Verification = "failed"
			case outcome.IsTestPassText(r.Content):
				out.Verification = "passed"
			}
		}
	}
	return header, reply, rows.Err()
}

func (out *BriefResult) summarize(text string) {
	inCode := false
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inCode = !inCode
			continue
		}
		if inCode || line == "" || strings.HasPrefix(line, "[tool:") || strings.HasPrefix(line, "|") {
			continue
		}
		if m := nextStep.FindStringSubmatch(line); len(m) > 0 {
			if step := publicText(m[1]); step != "" && len(out.FollowUp) < 3 {
				out.FollowUp = append(out.FollowUp, step)
			}
		} else if out.LastResult == "" {
			out.LastResult = publicText(line)
		}
	}
}
