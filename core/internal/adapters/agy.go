package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	agyMaxDirs     = 50_000
	agyMaxHistory  = 8 << 20
	agyMaxFileSize = 64 << 20
)

var (
	agyNativeID         = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,256}$`)
	agyUserRequestRe    = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	agyT3UserRequestRe  = regexp.MustCompile(`(?is)<user_request>\s*(.*?)\s*</user_request>`)
	agyT3InstructionsRe = regexp.MustCompile(`(?is)<t3_code_instructions>.*?</t3_code_instructions>`)
	agyRuntimeInfoRe    = regexp.MustCompile(`(?is)<runtime_info>.*?</runtime_info>`)
	agyAttachedImageRe  = regexp.MustCompile(`(?im)^\s*\[Attached image [^\n]*\]\s*$`)
	agyWriteToolNames   = map[string]string{
		"write_file":                 "create",
		"write_to_file":              "create",
		"edit_file":                  "modify",
		"replace_file_content":       "modify",
		"multi_replace_file_content": "modify",
	}
)

// Agy reads Google Antigravity (agy CLI / App / IDE) sessions under
// $MARRO_AGY_HOME (default ~/.gemini/antigravity-cli, plus ~/.gemini/antigravity if present).
type Agy struct{ Root string }

func init() { Register(Agy{}) }

func (Agy) Agent() string { return "agy" }

func agyExpandPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		return home()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home(), path[2:])
	}
	return path
}

// Roots returns the candidate Antigravity app-data directories in priority order.
func (a Agy) Roots() []string {
	if a.Root != "" {
		return []string{agyExpandPath(a.Root)}
	}
	for _, variable := range []string{"MARRO_AGY_HOME", "ANTIGRAVITY_HOME"} {
		if root := strings.TrimSpace(os.Getenv(variable)); root != "" {
			return []string{agyExpandPath(root)}
		}
	}
	primary := filepath.Join(home(), ".gemini", "antigravity-cli")
	secondary := filepath.Join(home(), ".gemini", "antigravity")
	roots := []string{primary}
	if info, err := os.Stat(secondary); err == nil && info.IsDir() {
		roots = append(roots, secondary)
	}
	roots = append(roots, agyT3Roots(home())...)
	return roots
}

func agyT3Roots(homeDir string) []string {
	base := filepath.Join(homeDir, ".t3", "userdata", "providers", "antigravity")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		acpDir := filepath.Join(base, entry.Name(), "antigravity-acp")
		if info, err := os.Stat(acpDir); err == nil && info.IsDir() {
			out = append(out, acpDir)
		}
	}
	return out
}

func agyBrainRoot(appRoot string) string {
	brain := filepath.Join(appRoot, "brain")
	if info, err := os.Stat(brain); err == nil && info.IsDir() {
		return brain
	}
	return appRoot
}

func agyTranscriptPath(brainRoot, native string) string {
	if !agyValidNativeID(native) {
		return ""
	}
	logsDir := filepath.Join(brainRoot, native, ".system_generated", "logs")
	for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
		candidate := filepath.Join(logsDir, name)
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() && info.Size() <= agyMaxFileSize {
			return candidate
		}
	}
	return ""
}

func agyValidNativeID(id string) bool {
	return id != "" && id != "." && id != ".." && agyNativeID.MatchString(id)
}

// SourceFiles returns the backing transcript files for one Antigravity conversation.
func (a Agy) SourceFiles(native string) []string {
	if !agyValidNativeID(native) {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, appRoot := range a.Roots() {
		brain := agyBrainRoot(appRoot)
		logsDir := filepath.Join(brain, native, ".system_generated", "logs")
		for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			candidate := filepath.Join(logsDir, name)
			if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() && !seen[candidate] {
				seen[candidate] = true
				out = append(out, candidate)
			}
		}
	}
	return out
}

type agyMeta struct {
	title        string
	cwd          *string
	updatedAt    *time.Time
	agentName    string
	parentID     string
	nestingDepth int
	stepCount    int
}

func agyReadMetadata(appRoot string) map[string]agyMeta {
	meta := map[string]agyMeta{}
	agyReadSummariesDB(filepath.Join(appRoot, "conversation_summaries.db"), meta)
	agyReadHistory(filepath.Join(appRoot, "history.jsonl"), meta)
	return meta
}

func agyOpenReadOnlySQLite(path string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	queries := []string{
		"mode=ro&_pragma=busy_timeout(200)&_pragma=query_only(1)",
		"immutable=1&_pragma=query_only(1)",
	}
	var lastErr error
	for _, rawQuery := range queries {
		uri := (&url.URL{Scheme: "file", Path: uriPath, RawQuery: rawQuery}).String()
		db, err := sql.Open("sqlite", uri)
		if err != nil {
			lastErr = err
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		var one int
		err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
		cancel()
		if err == nil {
			return db, nil
		}
		db.Close()
		lastErr = err
	}
	return nil, lastErr
}

func agyReadSummariesDB(dbPath string, out map[string]agyMeta) {
	info, err := os.Stat(dbPath)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	db, err := agyOpenReadOnlySQLite(dbPath)
	if err != nil {
		return
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT conversation_id, title, preview, step_count, last_modified_time,
		       workspace_uris, agent_name, parent_conversation_id, nesting_depth
		FROM conversation_summaries
	`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, title, preview, workspaceURIs, agentName, parentID string
			stepCount, nestingDepth                                int
			lastModifiedRaw                                        any
		)
		if err := rows.Scan(&id, &title, &preview, &stepCount, &lastModifiedRaw, &workspaceURIs, &agentName, &parentID, &nestingDepth); err != nil {
			continue
		}
		id = strings.TrimSpace(id)
		if !agyValidNativeID(id) {
			continue
		}
		m := out[id]
		if t := strings.TrimSpace(title); t != "" {
			m.title = t
		} else if p := strings.TrimSpace(preview); p != "" && m.title == "" {
			m.title = firstLineTitle(p)
		}
		if cwd := agyParseWorkspaceURIs(workspaceURIs); cwd != nil {
			m.cwd = cwd
		}
		if ts := agyParseAnyTime(lastModifiedRaw); ts != nil {
			m.updatedAt = ts
		}
		if agentName != "" {
			m.agentName = agentName
		}
		if parentID != "" {
			m.parentID = strings.TrimSpace(parentID)
		}
		if nestingDepth > m.nestingDepth {
			m.nestingDepth = nestingDepth
		}
		if stepCount > 0 {
			m.stepCount = stepCount
		}
		out[id] = m
	}

	parentRows, err := tx.QueryContext(ctx, `SELECT conversation_id, parent_id FROM conversation_parents`)
	if err == nil {
		defer parentRows.Close()
		for parentRows.Next() {
			var cid, pid string
			if parentRows.Scan(&cid, &pid) == nil {
				cid, pid = strings.TrimSpace(cid), strings.TrimSpace(pid)
				if agyValidNativeID(cid) && pid != "" {
					m := out[cid]
					if m.parentID == "" {
						m.parentID = pid
					}
					out[cid] = m
				}
			}
		}
	}
}

func agyReadHistory(path string, out map[string]agyMeta) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > agyMaxHistory {
		return
	}
	f, err := readSourceFile(path)
	if err != nil {
		return
	}
	for _, line := range f.Lines {
		row, ok := decodeLine(line)
		if !ok || row == nil {
			continue
		}
		cid, _ := row["conversationId"].(string)
		cid = strings.TrimSpace(cid)
		if !agyValidNativeID(cid) {
			continue
		}
		m := out[cid]
		if m.cwd == nil {
			if ws, _ := row["workspace"].(string); strings.TrimSpace(ws) != "" {
				m.cwd = strPtr(strings.TrimSpace(ws))
			}
		}
		if m.title == "" {
			if display, _ := row["display"].(string); strings.TrimSpace(display) != "" && !strings.HasPrefix(strings.TrimSpace(display), "/") {
				m.title = firstLineTitle(display)
			}
		}
		out[cid] = m
	}
}

func agyParseWorkspaceURIs(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var uris []string
	if err := json.Unmarshal([]byte(raw), &uris); err != nil {
		uris = []string{raw}
	}
	for _, item := range uris {
		if path := agyFileURIToPath(item); path != "" {
			return &path
		}
	}
	return nil
}

func agyFileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	path := u.Path
	if u.Host != "" && u.Host != "localhost" {
		path = "//" + u.Host + path
	}
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}

func agyParseAnyTime(v any) *time.Time {
	switch t := v.(type) {
	case time.Time:
		utc := t.UTC()
		return &utc
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return nil
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05-07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			if parsed, err := time.Parse(layout, s); err == nil {
				utc := parsed.UTC()
				return &utc
			}
		}
	case int64:
		if t > 1e12 {
			utc := time.UnixMilli(t).UTC()
			return &utc
		}
		if t > 0 {
			utc := time.Unix(t, 0).UTC()
			return &utc
		}
	case float64:
		if t > 1e12 {
			utc := time.UnixMilli(int64(t)).UTC()
			return &utc
		}
		if t > 0 {
			utc := time.Unix(int64(t), 0).UTC()
			return &utc
		}
	}
	return nil
}

func agyAppRootFromSourcePath(sourcePath string) string {
	clean := filepath.Clean(strings.TrimSpace(sourcePath))
	if clean == "" || clean == "." {
		return ""
	}
	// Expected layout: <appRoot>/brain/<native>/.system_generated/logs/<file>
	dir := clean
	for range 6 {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		if filepath.Base(dir) == "brain" {
			return parent
		}
		dir = parent
	}
	return ""
}

func agyReadSessionMeta(sourcePath, native string) agyMeta {
	if !agyValidNativeID(native) {
		return agyMeta{}
	}
	appRoot := agyAppRootFromSourcePath(sourcePath)
	if appRoot == "" {
		return agyMeta{}
	}
	var m agyMeta
	dbPath := filepath.Join(appRoot, "conversation_summaries.db")
	if info, err := os.Stat(dbPath); err == nil && info.Mode().IsRegular() {
		if db, err := agyOpenReadOnlySQLite(dbPath); err == nil {
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			var (
				title, preview, workspaceURIs, agentName, parentID string
				stepCount, nestingDepth                            int
				lastModifiedRaw                                    any
			)
			err := db.QueryRowContext(ctx, `
				SELECT title, preview, step_count, last_modified_time,
				       workspace_uris, agent_name, parent_conversation_id, nesting_depth
				FROM conversation_summaries
				WHERE conversation_id = ?
			`, native).Scan(&title, &preview, &stepCount, &lastModifiedRaw, &workspaceURIs, &agentName, &parentID, &nestingDepth)
			if err == nil {
				if t := strings.TrimSpace(title); t != "" {
					m.title = t
				} else if p := strings.TrimSpace(preview); p != "" {
					m.title = firstLineTitle(p)
				}
				if cwd := agyParseWorkspaceURIs(workspaceURIs); cwd != nil {
					m.cwd = cwd
				}
				if ts := agyParseAnyTime(lastModifiedRaw); ts != nil {
					m.updatedAt = ts
				}
				m.agentName = agentName
				m.parentID = strings.TrimSpace(parentID)
				m.nestingDepth = nestingDepth
				m.stepCount = stepCount
			}
			if m.parentID == "" {
				var pid string
				if db.QueryRowContext(ctx, `SELECT parent_id FROM conversation_parents WHERE conversation_id = ?`, native).Scan(&pid) == nil {
					m.parentID = strings.TrimSpace(pid)
				}
			}
		}
	}
	return m
}

func agyIsNoisyTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	return low == "" ||
		strings.Contains(low, "t3 code instructions") ||
		strings.Contains(low, "t3_code_instructions")
}

func agyOuterRequest(raw string) string {
	s := strings.TrimSpace(raw)
	if m := agyUserRequestRe.FindStringSubmatch(s); len(m) == 2 {
		if cleaned := strings.TrimSpace(m[1]); cleaned != "" {
			s = cleaned
		}
	}
	return s
}
func agyCleanUserContent(raw string) string {
	s := agyOuterRequest(raw)
	if m := agyT3UserRequestRe.FindStringSubmatch(s); len(m) == 2 {
		if cleaned := strings.TrimSpace(m[1]); cleaned != "" {
			s = cleaned
		}
	} else {
		s = agyT3InstructionsRe.ReplaceAllString(s, "")
		s = agyRuntimeInfoRe.ReplaceAllString(s, "")
	}
	s = strings.TrimSpace(s)
	if stripped := strings.TrimSpace(agyAttachedImageRe.ReplaceAllString(s, "")); stripped != "" {
		s = stripped
	}
	return s
}

func agyProviderForModel(model string) *string {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case lower == "":
		return nil
	case strings.HasPrefix(lower, "gemini"):
		return ptr("google")
	case strings.HasPrefix(lower, "claude"):
		return ptr("anthropic")
	case strings.HasPrefix(lower, "gpt"), strings.HasPrefix(lower, "o1"), strings.HasPrefix(lower, "o3"), strings.HasPrefix(lower, "o4"):
		return ptr("openai")
	default:
		return nil
	}
}

func agySample(row map[string]any, at *time.Time) *usageSample {
	in := jsonCount(row["input_tokens"])
	out := jsonCount(row["output_tokens"])
	cacheRead := jsonCount(row["cache_read_tokens"])
	cacheWrite := jsonCount(row["cache_write_tokens"])
	reasoning := jsonCount(row["reasoning_tokens"])
	s := nonEmpty(&usageSample{
		in:         in,
		out:        out,
		cacheRead:  cacheRead,
		cacheWrite: cacheWrite,
		reasoning:  reasoning,
		at:         at,
	})
	if s != nil && s.in != nil && s.out != nil {
		total := *s.in + *s.out
		if s.cacheRead != nil {
			total += *s.cacheRead
		}
		if s.cacheWrite != nil {
			total += *s.cacheWrite
		}
		s.total = ptr(total)
	}
	return s
}

func agyStepKey(v any) string {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return "step-" + strconv.FormatInt(int64(f), 10)
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return "step-" + strings.TrimSpace(s)
	}
	return ""
}

func agyUnquoteArg(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var unquoted string
		if json.Unmarshal([]byte(s), &unquoted) == nil {
			return strings.TrimSpace(unquoted)
		}
	}
	return s
}

func agyNormalizeToolArgs(raw any) any {
	m, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	clean := make(map[string]any, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok && len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			var unquoted string
			if json.Unmarshal([]byte(s), &unquoted) == nil {
				clean[k] = unquoted
				continue
			}
		}
		clean[k] = v
	}
	return clean
}

func agyStructure(meta agyMeta) Structure {
	sub := meta.parentID != "" || meta.nestingDepth > 0
	s := Structure{IsSubagent: &sub, ProviderSubtype: meta.agentName}
	if meta.parentID != "" {
		s.ParentSessionID = ptr(MakeID("agy", meta.parentID))
		s.SpawnMechanism = "other"
	}
	return s
}

// AgyPendingCall carries an unmatched Antigravity tool_call across incremental parse batches
// so a subsequent GENERIC tool_result line links to its originating call_id and tool_name.
type AgyPendingCall struct {
	CallID   string `json:"call_id"`
	ToolName string `json:"tool_name"`
}

func (a Agy) parseSession(native, path string, meta agyMeta) (*Session, error) {
	f, err := readSourceFile(path)
	if err != nil {
		return nil, err
	}
	sess, _ := a.parseSessionFile(native, f, meta, nil)
	return sess, nil
}

func (a Agy) parseSessionFile(native string, f *sourceFile, meta agyMeta, initialPending []AgyPendingCall) (*Session, []AgyPendingCall) {
	path := f.Path
	id := MakeID("agy", native)
	sess := &Session{
		Summary: Summary{
			ID:         id,
			Agent:      "agy",
			Title:      DefaultTitle,
			Cwd:        meta.cwd,
			StartedAt:  f.Ctime,
			UpdatedAt:  f.Mtime,
			Structure:  agyStructure(meta),
			SourcePath: path,
		},
		Metadata: map[string]any{"source_file": path},
	}
	if meta.title != "" {
		sess.Title = meta.title
	}
	if meta.updatedAt != nil && meta.updatedAt.After(sess.UpdatedAt) {
		sess.UpdatedAt = *meta.updatedAt
	}

	pendingCalls := append([]AgyPendingCall(nil), initialPending...)
	var firstTime, lastTime *time.Time
	var lastModel string
	var firstUserTitle string

	startLine := f.StartLine
	if startLine <= 0 {
		startLine = 1
	}

	for lineIdx, line := range f.Lines {
		absLine := startLine + lineIdx
		blockIdx := 0
		nextRecordID := func(prefix string) string {
			idx := blockIdx
			blockIdx++
			return fmt.Sprintf("%s:line:%d:%s:%d", id, absLine, prefix, idx)
		}

		row, ok := decodeLine(line)
		if !ok {
			sess.Malformed++
			continue
		}
		if row == nil {
			continue
		}
		ts := ParseTime(row["created_at"])
		if ts == nil {
			ts = ParseTime(row["timestamp"])
		}
		if ts != nil {
			if firstTime == nil || ts.Before(*firstTime) {
				firstTime = ts
			}
			if lastTime == nil || ts.After(*lastTime) {
				lastTime = ts
			}
		}
		cursor := fmt.Sprintf("line:%d", absLine)
		stepType, _ := row["type"].(string)
		source, _ := row["source"].(string)
		status, _ := row["status"].(string)
		content, _ := row["content"].(string)
		stepID := agyStepKey(row["step_index"])
		var stepPtr *string
		if stepID != "" {
			stepPtr = &stepID
		}

		switch {
		case stepType == "USER_INPUT" || source == "USER_EXPLICIT":
			clean := agyCleanUserContent(content)
			userID := nextRecordID("user")
			if f.matchLegacy != nil {
				if outer := agyOuterRequest(content); outer != clean && f.matchLegacy(userID, outer) {
					clean = outer
				}
			}
			if clean == "" {
				continue
			}
			if firstUserTitle == "" {
				firstUserTitle = firstLineTitle(clean)
			}
			evID := MessageEvidenceID(id, cursor)
			msg := Message{
				Role: "user", Content: clean, Timestamp: ts, Kind: "text",
				EvidenceID: &evID, SourcePath: &path, SourceCursor: &cursor,
			}
			msg.SourceRevision = ptr(MessageRevision(msg))
			sess.Messages = append(sess.Messages, msg)
			sess.Records = append(sess.Records, Record{
				ID: userID, Kind: "message", Role: "user", Label: "user",
				Content: clean, Timestamp: ts, EvidenceID: &evID, NativeStepID: stepPtr,
			})

		case stepType == "SYSTEM_MESSAGE" || source == "SYSTEM":
			if strings.TrimSpace(content) == "" {
				continue
			}
			sess.Records = append(sess.Records, Record{
				ID: nextRecordID("system"), Kind: "system", Role: "system", Label: "system",
				Content: content, Timestamp: ts, NativeStepID: stepPtr,
				ConversationRole: "internal", Collapsed: true,
			})

		case stepType == "PLANNER_RESPONSE":
			if model, _ := row["model"].(string); strings.TrimSpace(model) != "" {
				lastModel = strings.TrimSpace(model)
			}
			var usage *Usage
			if u := (&Usage{
				InputTokens:      jsonCount(row["input_tokens"]),
				OutputTokens:     jsonCount(row["output_tokens"]),
				CacheReadTokens:  jsonCount(row["cache_read_tokens"]),
				CacheWriteTokens: jsonCount(row["cache_write_tokens"]),
				ReasoningTokens:  jsonCount(row["reasoning_tokens"]),
			}); !u.empty() {
				usage = u
			}
			usageAttached := false

			lineEvidence := MessageEvidenceID(id, cursor)
			if thinking, _ := row["thinking"].(string); strings.TrimSpace(thinking) != "" {
				sess.Records = append(sess.Records, Record{
					ID: nextRecordID("reasoning"), Kind: "reasoning", Role: "assistant", Label: "thinking",
					Content: strings.TrimSpace(thinking), Timestamp: ts, EvidenceID: &lineEvidence, NativeStepID: stepPtr,
					Collapsed: true,
				})
			}

			if strings.TrimSpace(content) != "" {
				evID := lineEvidence
				msg := Message{
					Role: "assistant", Content: content, Timestamp: ts, Kind: "text",
					EvidenceID: &evID, SourcePath: &path, SourceCursor: &cursor,
				}
				msg.SourceRevision = ptr(MessageRevision(msg))
				sess.Messages = append(sess.Messages, msg)
				sess.Records = append(sess.Records, Record{
					ID: nextRecordID("assistant"), Kind: "message", Role: "assistant", Label: "assistant",
					Content: content, Timestamp: ts, Usage: usage, EvidenceID: &evID, NativeStepID: stepPtr,
				})
				usageAttached = true
			}

			if rawCalls, ok := row["tool_calls"].([]any); ok {
				for callIdx, item := range rawCalls {
					callMap := asMap(item)
					if callMap == nil {
						continue
					}
					name, _ := callMap["name"].(string)
					if name == "" {
						name = "unknown"
					}
					callID := fmt.Sprintf("%s-call-%d", stepID, callIdx)
					if stepID == "" {
						callID = fmt.Sprintf("line-%d-call-%d", absLine, callIdx)
					}
					pendingCalls = append(pendingCalls, AgyPendingCall{CallID: callID, ToolName: name})
					args := agyNormalizeToolArgs(callMap["args"])
					inStr := toolInput(args)
					callCursor := fmt.Sprintf("%s:call:%d", cursor, callIdx)
					evID := lineEvidence

					var recUsage *Usage
					if !usageAttached {
						recUsage = usage
						usageAttached = true
					}
					sess.Records = append(sess.Records, Record{
						ID: nextRecordID("tool_call"), Kind: "tool_call", Role: "assistant", Label: name,
						Content: "[tool: " + name + "]", Timestamp: ts, Usage: recUsage,
						ToolName: &name, ToolInput: inStr, EvidenceID: &evID,
						NativeStepID: stepPtr, CallID: &callID,
					})
					msg := Message{
						Role: "assistant", Content: "[tool: " + name + "]", Timestamp: ts,
						Kind: "tool_use", ToolName: &name, EvidenceID: &evID,
						SourcePath: &path, SourceCursor: &callCursor,
					}
					msg.SourceRevision = ptr(MessageRevision(msg))
					sess.Messages = append(sess.Messages, msg)

					if changeKind, ok := agyWriteToolNames[name]; ok {
						if argsMap := asMap(args); argsMap != nil {
							for _, key := range []string{"Path", "TargetFile", "AbsolutePath", "path"} {
								if target := agyUnquoteArg(argsMap[key]); target != "" {
									sess.FileTouches = append(sess.FileTouches, FileTouch{
										SessionID: id, EvidenceID: evID, CallID: callID, Path: target,
										ChangeKind: changeKind, Confidence: "high",
										SourcePath: &path, SourceCursor: &callCursor, Timestamp: ts,
									})
									break
								}
							}
						}
					}
				}
			}

		case stepType == "GENERIC" || len(pendingCalls) > 0 && source == "MODEL":
			var callIDPtr, toolNamePtr *string
			if len(pendingCalls) > 0 {
				next := pendingCalls[0]
				pendingCalls = pendingCalls[1:]
				callIDPtr = ptr(next.CallID)
				toolNamePtr = ptr(next.ToolName)
			}
			evID := MessageEvidenceID(id, cursor)
			msg := Message{
				Role: "tool", Content: content, Timestamp: ts, Kind: "tool_result",
				ToolName: toolNamePtr, EvidenceID: &evID, SourcePath: &path, SourceCursor: &cursor,
			}
			msg.SourceRevision = ptr(MessageRevision(msg))
			sess.Messages = append(sess.Messages, msg)
			label := "tool_result"
			if toolNamePtr != nil {
				label = *toolNamePtr
			}
			sess.Records = append(sess.Records, Record{
				ID: nextRecordID("tool_result"), Kind: "tool_result", Role: "tool", Label: label,
				Content: content, Timestamp: ts, ToolName: toolNamePtr, EvidenceID: &evID,
				NativeStepID: stepPtr, CallID: callIDPtr, Collapsed: true,
			})

		default:
			if strings.TrimSpace(content) == "" {
				continue
			}
			kind := "context"
			if status == "ERROR" || strings.Contains(strings.ToUpper(stepType), "ERROR") {
				kind = "error"
			}
			sess.Records = append(sess.Records, Record{
				ID: nextRecordID(kind), Kind: kind, Role: strings.ToLower(source), Label: stepType,
				Content: content, Timestamp: ts, NativeStepID: stepPtr, Collapsed: kind == "context",
			})
		}
	}

	if (sess.Title == DefaultTitle || agyIsNoisyTitle(sess.Title)) && firstUserTitle != "" {
		sess.Title = firstUserTitle
	}
	if firstTime != nil {
		sess.StartedAt = *firstTime
	}
	if lastTime != nil && lastTime.After(sess.UpdatedAt) {
		sess.UpdatedAt = *lastTime
	}
	if sess.UpdatedAt.Before(sess.StartedAt) {
		sess.UpdatedAt = sess.StartedAt
	}
	if lastModel != "" {
		sess.Model = &lastModel
		sess.Provider = agyProviderForModel(lastModel)
	}
	if sess.Cwd != nil {
		sess.GitBranch = gitBranch(*sess.Cwd)
	}
	count := len(sess.Messages)
	sess.MessageCount = &count
	return sess, pendingCalls
}

// List returns every local Antigravity session summary, newest first.
func (a Agy) List() ([]Summary, error) {
	byID := map[string]Summary{}
	for _, appRoot := range a.Roots() {
		brain := agyBrainRoot(appRoot)
		entries, err := os.ReadDir(brain)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			continue
		}
		metaByID := agyReadMetadata(appRoot)
		seen := 0
		for _, entry := range entries {
			seen++
			if seen > agyMaxDirs {
				break
			}
			if entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			native := entry.Name()
			if !agyValidNativeID(native) {
				continue
			}
			transcript := agyTranscriptPath(brain, native)
			if transcript == "" {
				continue
			}
			sess, err := a.parseSession(native, transcript, metaByID[native])
			if err != nil {
				continue
			}
			if prev, exists := byID[sess.ID]; !exists || sess.UpdatedAt.After(prev.UpdatedAt) {
				byID[sess.ID] = sess.Summary
			}
		}
	}
	out := make([]Summary, 0, len(byID))
	for _, summary := range byID {
		out = append(out, summary)
	}
	SortByTime(out)
	return out, nil
}

// Get returns one full Antigravity session or ErrNotFound.
func (a Agy) Get(native string) (*Session, error) {
	if !agyValidNativeID(native) {
		return nil, ErrNotFound
	}
	var best *Session
	for _, appRoot := range a.Roots() {
		brain := agyBrainRoot(appRoot)
		transcript := agyTranscriptPath(brain, native)
		if transcript == "" {
			continue
		}
		metaByID := agyReadMetadata(appRoot)
		sess, err := a.parseSession(native, transcript, metaByID[native])
		if err != nil {
			continue
		}
		if best == nil || sess.UpdatedAt.After(best.UpdatedAt) {
			best = sess
		}
	}
	if best == nil {
		return nil, ErrNotFound
	}
	return best, nil
}
