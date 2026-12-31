package adapters

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Codex reads Codex rollout JSONL under $MARRO_CODEX_HOME (default ~/.codex/sessions).
type Codex struct{}

func (Codex) Agent() string { return "codex" }

// Root is the Codex sessions directory.
func (Codex) Root() string {
	return nativeSessionRoot("MARRO_CODEX_HOME", "CODEX_HOME", "sessions", ".codex", "sessions")
}

// Home is the Codex home containing config.toml and state_5.sqlite.
func (c Codex) Home() string { return filepath.Dir(c.Root()) }

var (
	// Match the standard 19-character timestamp first so an all-numeric
	// UUID prefix stays part of the thread ID.
	codexFilename   = regexp.MustCompile(`^rollout-([0-9T\-]{19}|[0-9T\-]+)-([0-9a-fA-F\-]+)\.jsonl$`)
	codexInjection  = regexp.MustCompile(`^<(environment_context|user_instructions|permissions|tool_instructions|developer_instructions)\b`)
	agentsMdPattern = regexp.MustCompile(`(?i)^#\s+AGENTS\.md instructions for(\s|$)`)
)

var codexToolCalls = map[string]bool{"function_call": true, "custom_tool_call": true, "local_shell_call": true,
	"web_search_call": true, "mcp_tool_call": true, "computer_call": true, "tool_call": true}
var codexToolResults = map[string]bool{"function_call_output": true, "custom_tool_call_output": true,
	"local_shell_call_output": true, "web_search_call_output": true, "mcp_tool_call_output": true,
	"computer_call_output": true, "tool_result": true}
var codexReasoning = map[string]bool{"reasoning": true, "reasoning_text": true, "reasoning_summary": true, "summary": true}

// CodexNativeFromFilename extracts the thread id from a rollout file name.
func CodexNativeFromFilename(name string) string {
	if m := codexFilename.FindStringSubmatch(name); m != nil {
		return m[2]
	}
	return ""
}

// SourceFiles returns rollout files for one native id.
func (c Codex) SourceFiles(native string) []string {
	return findFiles(c.Root(), "rollout-*-"+escapeGlob(native)+".jsonl")
}

func escapeGlob(s string) string {
	r := strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`, `\`, `\\`)
	return r.Replace(s)
}

type codexTitle struct {
	name, title string
}

// titles reads native thread metadata and the session index.
func (c Codex) titles() map[string]codexTitle {
	titles := map[string]codexTitle{}
	db := filepath.Join(c.Home(), "state_5.sqlite")
	if _, err := os.Stat(db); err == nil {
		if conn, err := sql.Open("sqlite", "file:"+db+"?mode=ro&_pragma=busy_timeout(2000)"); err == nil {
			rows, err := conn.Query(`SELECT id, COALESCE(name, ''), COALESCE(title, '') FROM threads`)
			if err != nil {
				rows, err = conn.Query(`SELECT id, '', COALESCE(title, '') FROM threads`)
			}
			if err == nil {
				for rows.Next() {
					var id, name, title string
					if rows.Scan(&id, &name, &title) == nil {
						titles[id] = codexTitle{name: strings.TrimSpace(name), title: strings.TrimSpace(title)}
					}
				}
				rows.Close()
			}
			conn.Close()
		}
	}
	if f, err := readSourceFile(filepath.Join(c.Home(), "session_index.jsonl")); err == nil {
		for _, line := range f.Lines {
			rec, _ := decodeLine(line)
			id, _ := rec["id"].(string)
			name, _ := rec["thread_name"].(string)
			if id != "" && strings.TrimSpace(name) != "" {
				entry := titles[id]
				entry.name = strings.TrimSpace(name)
				titles[id] = entry
			}
		}
	}
	return titles
}

func codexMeta(lines [][]byte) map[string]any {
	if len(lines) == 0 {
		return map[string]any{}
	}
	rec, _ := decodeLine(lines[0])
	if rec == nil || rec["type"] != "session_meta" {
		return map[string]any{}
	}
	if p := asMap(rec["payload"]); p != nil {
		return p
	}
	return map[string]any{}
}

// CodexHeaderRole reuses the rollout parser for indexes built before roles were stored.
func CodexHeaderRole(path string) string {
	line, _ := readFirstLine(path)
	return codexStructure(codexMeta([][]byte{line})).Role()
}

func codexStructure(meta map[string]any) Structure {
	var s Structure
	switch meta["thread_source"] {
	case "user":
		s.IsSubagent = ptr(false)
	case "subagent":
		s.IsSubagent = ptr(true)
	}
	if src := asMap(meta["source"]); src != nil {
		switch sub := src["subagent"].(type) {
		case string:
			s.IsSubagent = ptr(true)
			s.ProviderSubtype = sub
		case map[string]any:
			s.IsSubagent = ptr(true)
			if _, ok := sub["thread_spawn"]; ok {
				s.SpawnMechanism = "thread_spawn"
			} else if _, ok := sub["other"]; ok {
				s.SpawnMechanism = "other"
			}
			for k := range sub {
				s.ProviderSubtype = k
				break
			}
		}
	}
	if refs := CodexParentRefs(meta); len(refs) == 1 {
		s.ParentSessionID = ptr(canonicalRef(refs[0], "codex"))
	}
	return s
}

// CodexParentRefs returns distinct parent thread references in session metadata.
func CodexParentRefs(meta map[string]any) []string {
	seen := map[string]bool{}
	add := func(v any) {
		if s, ok := v.(string); ok && s != "" && len(s) <= 512 {
			seen[s] = true
		}
	}
	for _, key := range []string{"parent_thread_id", "parentThreadId", "parent_session_id", "parentSessionId", "forked_from_id"} {
		add(meta[key])
	}
	if src := asMap(meta["source"]); src != nil {
		if sub := asMap(src["subagent"]); sub != nil {
			if spawn := asMap(sub["thread_spawn"]); spawn != nil {
				add(spawn["parent_thread_id"])
			}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func canonicalRef(ref, agent string) string {
	if _, err := ParseID(ref); err == nil {
		return ref
	}
	return MakeID(agent, ref)
}

func codexFlatten(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, b := range c {
			block := asMap(b)
			t, _ := block["type"].(string)
			switch {
			case t == "input_text" || t == "output_text" || t == "text":
				if s := fmt.Sprint(block["text"]); s != "" && block["text"] != nil {
					parts = append(parts, s)
				}
			case t == "input_image":
				parts = append(parts, "[image]")
			case t != "" && strings.Contains(t, "tool"):
				parts = append(parts, "["+t+"]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func codexClassify(content any) (string, *string) {
	blocks, ok := content.([]any)
	if !ok {
		return "text", nil
	}
	var toolName *string
	tool, result, reasoning := false, false, false
	for _, b := range blocks {
		block := asMap(b)
		t, _ := block["type"].(string)
		if strings.HasPrefix(t, "tool_") {
			tool = true
			result = result || strings.Contains(t, "result")
			if toolName == nil {
				if n, ok := block["name"].(string); ok {
					toolName = &n
				} else if n, ok := block["tool"].(string); ok {
					toolName = &n
				}
			}
		}
		reasoning = reasoning || strings.HasPrefix(t, "reasoning")
	}
	switch {
	case tool && result:
		return "tool_result", toolName
	case tool:
		return "tool_use", toolName
	case reasoning:
		return "reasoning", nil
	}
	return "text", nil
}

func codexTitleNoise(text string) bool {
	s := strings.TrimLeft(text, " \t\r\n")
	return s == "" || codexInjection.MatchString(s) || agentsMdPattern.MatchString(s)
}

func codexStructuralContext(text string) (kind, label string, ok bool) {
	s := strings.ToLower(strings.TrimLeft(text, " \t\r\n"))
	switch {
	case strings.HasPrefix(s, "<environment_context"):
		return "context", "Environment context", true
	case strings.HasPrefix(s, "<permissions"):
		return "context", "Permissions context", true
	case strings.HasPrefix(s, "<user_instructions"):
		return "context", "User instructions", true
	case strings.HasPrefix(s, "<tool_instructions"):
		return "context", "Tool instructions", true
	case strings.HasPrefix(s, "<developer_instructions"):
		return "developer", "Developer instructions", true
	}
	return "", "", false
}

func codexText(m map[string]any, keys ...string) *string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			if (k == "name" || k == "tool_name" || k == "tool") && len(s) > 256 {
				s = s[:256]
			}
			return &s
		}
	}
	return nil
}

func codexSummaryText(v any) *string {
	switch t := v.(type) {
	case string:
		return &t
	case []any:
		var texts []string
		for _, item := range t {
			if s, ok := asMap(item)["text"].(string); ok {
				texts = append(texts, s)
			}
		}
		if joined := strings.Join(texts, "\n"); joined != "" {
			return &joined
		}
	}
	return nil
}

func codexUsage(v any) *Usage {
	m := asMap(v)
	if m == nil {
		return nil
	}
	u := &Usage{
		InputTokens: jsonCount(m["input_tokens"]), OutputTokens: jsonCount(m["output_tokens"]),
		CacheReadTokens: jsonCount(m["cached_input_tokens"]), CacheWriteTokens: jsonCount(m["cache_write_input_tokens"]),
		ReasoningTokens: jsonCount(m["reasoning_output_tokens"]),
	}
	if u.empty() {
		return nil
	}
	return u
}

// List summarizes every rollout file.
func (c Codex) List() ([]Summary, error) {
	titles := c.titles()
	var out []Summary
	branches := map[string]*string{}
	for _, path := range findFiles(c.Root(), "rollout-*.jsonl") {
		f, err := readSourceFile(path)
		if err != nil {
			continue
		}
		s := c.summarize(f, titles)
		if s == nil {
			continue
		}
		if s.Cwd != nil {
			b, ok := branches[*s.Cwd]
			if !ok {
				b = gitBranch(*s.Cwd)
				branches[*s.Cwd] = b
			}
			s.GitBranch = b
		}
		out = append(out, *s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func codexTurnModel(payload map[string]any) *string {
	if payload == nil {
		return nil
	}
	if m := trimmedBoundedString(payload, "model"); m != nil {
		return m
	}
	if collab := asMap(payload["collaboration_mode"]); collab != nil {
		if settings := asMap(collab["settings"]); settings != nil {
			if m := trimmedBoundedString(settings, "model"); m != nil {
				return m
			}
		}
	}
	return nil
}

func (c Codex) summarize(f *sourceFile, titles map[string]codexTitle) *Summary {
	if f.Size == 0 {
		return nil
	}
	meta := codexMeta(f.Lines)
	native, _ := meta["id"].(string)
	if native == "" {
		native = CodexNativeFromFilename(filepath.Base(f.Path))
	}
	if native == "" {
		return nil
	}
	title, found := titles[native].display(meta)
	model := trimmedBoundedString(meta, "model")
	count := 0
	for _, line := range f.Lines {
		rec, _ := decodeLine(line)
		if rec == nil {
			continue
		}
		payload := asMap(rec["payload"])
		if rec["type"] == "turn_context" {
			if m := codexTurnModel(payload); m != nil {
				model = m
			}
			continue
		}
		if model == nil && payload != nil {
			if m := trimmedBoundedString(payload, "model"); m != nil {
				model = m
			}
		}
		if rec["type"] != "response_item" {
			continue
		}
		if payload == nil || payload["type"] != "message" {
			continue
		}
		count++
		if found || payload["role"] != "user" {
			continue
		}
		content := codexFlatten(payload["content"])
		if codexTitleNoise(content) {
			continue
		}
		if t := firstLineTitle(content); t != "" {
			title = t
		}
		found = true
	}
	started := f.Ctime
	if t := ParseTime(meta["timestamp"]); t != nil {
		started = *t
	}
	s := &Summary{
		ID: MakeID("codex", native), Agent: "codex", Title: title,
		StartedAt: started, UpdatedAt: f.Mtime, MessageCount: ptr(count),
		Model: model, Structure: codexStructure(meta), SourcePath: f.Path,
	}
	if cwd, ok := meta["cwd"].(string); ok {
		s.Cwd = &cwd
	}
	if p, ok := meta["model_provider"].(string); ok {
		s.Provider = &p
	}
	return s
}

// Get reads one complete session.
func (c Codex) Get(native string) (*Session, error) {
	files := c.SourceFiles(native)
	if len(files) == 0 {
		return nil, ErrNotFound
	}
	f, err := readSourceFile(files[0])
	if err != nil {
		return nil, ErrNotFound
	}
	return c.parse(native, f), nil
}

func (c Codex) parse(native string, f *sourceFile) *Session {
	return parseCodex(native, f, c.titles())
}

func parseCodex(native string, f *sourceFile, titles map[string]codexTitle) *Session {
	sessionID := MakeID("codex", native)
	meta := codexMeta(f.Lines)
	title, titled := titles[native].display(meta)
	s := &Session{Summary: Summary{ID: sessionID, Agent: "codex", Structure: codexStructure(meta), SourcePath: f.Path}}
	if cwd, ok := meta["cwd"].(string); ok {
		s.Cwd = &cwd
	}
	if p, ok := meta["model_provider"].(string); ok {
		s.Provider = &p
	}
	s.Model = trimmedBoundedString(meta, "model")
	startLine := f.StartLine
	if startLine <= 0 {
		startLine = 1
	}
	var activeTurn map[string]string
	count := 0
	for i, line := range f.Lines {
		lineNo := startLine + i
		rec, ok := decodeLine(line)
		if !ok || (rec == nil && line != nil) {
			s.Malformed++
			continue
		}
		if rec == nil {
			continue
		}
		recID := fmt.Sprintf("%s:trajectory:line:%d", sessionID, lineNo)
		ts := ParseTime(rec["timestamp"])
		payload := asMap(rec["payload"])
		switch rec["type"] {
		case "session_meta":
			continue
		case "turn_context":
			if payload == nil {
				continue
			}
			if m := codexTurnModel(payload); m != nil {
				s.Model = m
			}
			activeTurn = codexTurnFields(payload)
			if turn := boundedString(payload, "turn_id", "turnId"); turn != nil {
				s.Records = append(s.Records, Record{ID: recID, Kind: "boundary", Role: "context", Label: "Turn",
					Content: "Turn", Timestamp: ts, NativeTurnID: turn, Collapsed: true})
			}
			continue
		case "token_usage_record":
			if payload == nil {
				continue
			}
			if s.Model == nil {
				if m := trimmedBoundedString(payload, "model"); m != nil {
					s.Model = m
				}
			}
			if u := codexUsage(payload["usage"]); u != nil {
				s.Records = append(s.Records, Record{ID: recID, Kind: "boundary", Role: "assistant", Label: "Token usage",
					Content: "Token usage", Usage: u, Timestamp: ts, NativeTurnID: boundedString(payload, "turn_id", "turnId"), Collapsed: true})
			}
			continue
		case "event_msg":
			if payload == nil {
				continue
			}
			if s.Model == nil {
				if m := trimmedBoundedString(payload, "model"); m != nil {
					s.Model = m
				}
			}
			if op := codexOperation(payload, recID, ts); op != nil {
				s.Records = append(s.Records, *op)
			}
			if payload["type"] != "token_count" {
				continue
			}
			if u := codexUsage(asMap(payload["info"])["last_token_usage"]); u != nil {
				s.Records = append(s.Records, Record{ID: recID, Kind: "boundary", Role: "assistant", Label: "Token usage",
					Content: "Token usage", Usage: u, Timestamp: ts, NativeTurnID: turnID(activeTurn), Collapsed: true})
			}
			continue
		case "response_item":
		default:
			continue
		}
		if payload == nil {
			s.Malformed++
			continue
		}
		if payload["type"] != "message" {
			turn := boundedString(payload, "turn_id", "turnId")
			if turn == nil {
				turn = turnID(activeTurn)
			}
			if r := codexItem(payload, recID, ts, turn, nil, nil); r != nil {
				s.Records = append(s.Records, *r)
			}
			continue
		}
		providerRole := "assistant"
		if r, ok := payload["role"].(string); ok && strings.TrimSpace(r) != "" {
			providerRole = r
		}
		raw := payload["content"]
		switch raw.(type) {
		case string, []any:
		default:
			s.Malformed++
			continue
		}
		kind, toolName := codexClassify(raw)
		content := codexFlatten(raw)
		count++
		role := providerRole
		if role == "developer" {
			role = "system"
		}
		cursor := fmt.Sprintf("line:%d", lineNo)
		evidence := MessageEvidenceID(sessionID, cursor)
		fields := map[string]string{}
		for k, v := range activeTurn {
			fields[k] = v
		}
		for k, v := range codexTurnFields(payload) {
			fields[k] = v
		}
		msg := Message{Role: role, Content: content, Timestamp: ts, Kind: kind, ToolName: toolName,
			EvidenceID: &evidence, SourcePath: &s.SourcePath, SourceCursor: &cursor}
		if len(fields) > 0 {
			msg.TurnMetadata = fields
		}
		msg.SourceRevision = ptr(MessageRevision(msg))
		s.Messages = append(s.Messages, msg)
		turn := boundedString(payload, "turn_id", "turnId")
		if turn == nil {
			turn = turnID(activeTurn)
		}
		records := codexMessageRecords(raw, providerRole, ts, evidence, turn, boundedString(payload, "step_id", "stepId"))
		for i := range records {
			if records[i].Kind != "message" {
				continue
			}
			if providerRole == "assistant" {
				recipient, channel := payload["recipient"], payload["channel"]
				if !(recipient == nil || recipient == "all" || recipient == "user") ||
					!(channel == nil || channel == "commentary" || channel == "final") {
					records[i].ConversationRole = "internal"
				}
			} else if providerRole == "user" {
				if _, _, ctx := codexStructuralContext(records[i].Content); ctx || agentsMdPattern.MatchString(strings.TrimLeft(records[i].Content, " \t\r\n")) {
					records[i].ConversationRole = "internal"
				}
			}
		}
		s.Records = append(s.Records, records...)
		if !titled && role == "user" && !codexTitleNoise(content) {
			titled = true
			if t := firstLineTitle(content); t != "" {
				title = t
			}
		}
	}
	s.Title = title
	s.MessageCount = ptr(count)
	s.StartedAt = f.Ctime
	if t := ParseTime(meta["timestamp"]); t != nil {
		s.StartedAt = *t
	}
	s.UpdatedAt = f.Mtime
	parent := (*string)(nil)
	if refs := CodexParentRefs(meta); len(refs) == 1 {
		parent = &refs[0]
		from := canonicalRef(refs[0], "codex")
		cursor := "line:1"
		s.Edges = []Edge{{EvidenceID: edgeEvidenceID(from, sessionID, "parent_child", cursor), FromSessionID: from,
			ToSessionID: sessionID, EdgeType: "parent_child", Confidence: "high", SourcePath: &s.SourcePath,
			SourceCursor: &cursor, Timestamp: ParseTime(meta["timestamp"])}}
	}
	s.Metadata = map[string]any{
		"file_path": f.Path, "cli_version": meta["cli_version"], "originator": meta["originator"],
		"parent_session_id": parent, "root_session_id": nil, "agent_type": nil,
	}
	return s
}

func (t codexTitle) display(meta map[string]any) (string, bool) {
	if t.name != "" {
		return t.name, true
	}
	if title, ok := meta["marro_title"].(string); ok && title != "" {
		return title, true
	}
	if t.title != "" {
		return t.title, true
	}
	return DefaultTitle, false
}

func codexTurnFields(payload map[string]any) map[string]string {
	fields := map[string]string{}
	for _, src := range []map[string]any{asMap(payload["internal_chat_message_metadata_passthrough"]), payload} {
		for _, key := range []string{"turn_id", "turnId", "lastTurnId", "last_turn_id"} {
			if v, ok := src[key].(string); ok && len(v) <= 512 {
				fields[key] = v
			}
		}
	}
	return fields
}

func turnID(fields map[string]string) *string {
	for _, key := range []string{"turn_id", "turnId"} {
		if v := fields[key]; v != "" {
			return &v
		}
	}
	return nil
}

func codexItem(p map[string]any, id string, ts *time.Time, turn, activity, evidence *string) *Record {
	t, _ := p["type"].(string)
	step := boundedString(p, "step_id", "stepId")
	if codexReasoning[t] {
		summary := codexSummaryText(p["summary"])
		text := summary
		if text == nil {
			text = codexText(p, "text")
		}
		if text == nil {
			if blocks, ok := p["content"].([]any); ok {
				var rt []any
				for _, b := range blocks {
					if asMap(b)["type"] == "reasoning_text" {
						rt = append(rt, b)
					}
				}
				text = codexSummaryText(rt)
			}
		}
		if text == nil {
			return nil
		}
		label := t
		if summary != nil {
			label = "summary"
		}
		return &Record{ID: id, Kind: "reasoning", Role: "assistant", Label: label, Content: *text, Timestamp: ts,
			ActivityID: activity, EvidenceID: evidence, NativeTurnID: turn, NativeStepID: step, Collapsed: true}
	}
	if !codexToolCalls[t] && !codexToolResults[t] {
		return nil
	}
	result := codexToolResults[t]
	if activity == nil && !result {
		activity = &id
	}
	name := codexText(p, "name", "tool_name", "tool")
	r := &Record{ID: id, Timestamp: ts, ActivityID: activity, ToolName: name, EvidenceID: evidence,
		NativeTurnID: turn, NativeStepID: step, CallID: boundedString(p, "call_id", "callId", "id"),
		ParentCallID: boundedString(p, "parent_call_id", "parentCallId")}
	if result {
		r.Kind, r.Role = "tool_result", "tool"
		r.Label = "Tool result"
		if name != nil {
			r.Label = *name + " result"
		}
		r.Content = "Tool result"
		if text := codexText(p, "output", "result", "text"); text != nil {
			r.Content = *text
		}
	} else {
		r.Kind, r.Role = "tool_call", "assistant"
		r.Label, r.Content = "Tool", "Tool call"
		if name != nil {
			r.Label, r.Content = *name, *name
		}
		if args, ok := p["arguments"]; ok {
			r.ToolInput = toolInput(args)
		} else {
			r.ToolInput = toolInput(p["input"])
		}
	}
	return r
}

func codexMessageRecords(content any, role string, ts *time.Time, evidence string, turn, step *string) []Record {
	if text, ok := content.(string); ok {
		kind := "message"
		if role == "system" || role == "developer" || role == "context" {
			kind = role
		}
		return []Record{{ID: evidence + ":block:0", Kind: kind, Role: role, Label: role, Content: text, Timestamp: ts,
			EvidenceID: &evidence, NativeTurnID: turn, NativeStepID: step, Collapsed: kind != "message"}}
	}
	blocks, _ := content.([]any)
	var activity *string
	if role == "assistant" {
		for _, b := range blocks {
			if t, _ := asMap(b)["type"].(string); codexToolCalls[t] {
				activity = &evidence
				break
			}
		}
	}
	var out []Record
	for i, b := range blocks {
		block := asMap(b)
		t, _ := block["type"].(string)
		if block == nil || t == "" {
			continue
		}
		id := fmt.Sprintf("%s:block:%d", evidence, i)
		bturn := boundedString(block, "turn_id", "turnId")
		if bturn == nil {
			bturn = turn
		}
		bstep := boundedString(block, "step_id", "stepId")
		if bstep == nil {
			bstep = step
		}
		switch {
		case t == "input_text" || t == "output_text" || t == "text":
			text, ok := block["text"].(string)
			if !ok {
				continue
			}
			kind, recRole, label, body := "message", role, role, text
			if role == "system" || role == "developer" || role == "context" {
				kind = role
			}
			if role == "user" && t == "input_text" {
				if k, l, ok := codexStructuralContext(text); ok {
					kind, recRole, label, body = k, k, l, l
				}
			}
			out = append(out, Record{ID: id, Kind: kind, Role: recRole, Label: label, Content: body, Timestamp: ts,
				ActivityID: activity, EvidenceID: &evidence, NativeTurnID: bturn, NativeStepID: bstep,
				Collapsed: kind == "system" || kind == "developer" || kind == "context"})
		case codexReasoning[t]:
			text := codexText(block, "text", "summary")
			if text == nil {
				continue
			}
			out = append(out, Record{ID: id, Kind: "reasoning", Role: "assistant", Label: t, Content: *text, Timestamp: ts,
				ActivityID: activity, EvidenceID: &evidence, NativeTurnID: bturn, NativeStepID: bstep, Collapsed: true})
		case codexToolCalls[t] || codexToolResults[t]:
			if r := codexItem(block, id, ts, bturn, activity, &evidence); r != nil {
				out = append(out, *r)
			}
		}
	}
	return out
}

func codexOperation(p map[string]any, id string, ts *time.Time) *Record {
	var opID *string
	var started, completed *time.Time
	label, scope := "", ""
	switch p["type"] {
	case "task_complete":
		opID = boundedString(p, "turn_id", "turnId")
		started, completed = epochOrISO(p["started_at"]), epochOrISO(p["completed_at"])
		label, scope = "Turn completed", "turn"
	case "item_completed":
		item := asMap(p["item"])
		if item == nil {
			return nil
		}
		opID = boundedString(item, "id")
		started, completed = millis(p["started_at_ms"]), millis(p["completed_at_ms"])
		label, scope = "Operation completed", "operation"
		if item["type"] == "CommandExecution" || item["type"] == "FileChange" {
			scope = "tool"
		}
	default:
		return nil
	}
	if opID == nil || started == nil || completed == nil || completed.Before(*started) {
		return nil
	}
	timing := &Timing{OperationID: *opID, Scope: scope, StartedAt: *started, CompletedAt: *completed}
	if off, ok := p["time_to_first_token_ms"].(float64); ok {
		ft := started.Add(time.Duration(off * float64(time.Millisecond)))
		if !ft.After(*completed) {
			timing.FirstTokenAt = &ft
		}
	}
	return &Record{ID: id, Kind: "boundary", Role: "assistant", Label: label, Content: label, Timestamp: ts,
		Timing: timing, NativeTurnID: boundedString(p, "turn_id", "turnId"), Collapsed: true}
}

func epochOrISO(v any) *time.Time {
	switch t := v.(type) {
	case string:
		return ParseTime(t)
	case float64:
		if t < 0 {
			return nil
		}
		sec := time.Unix(0, int64(t*float64(time.Second))).UTC()
		return &sec
	}
	return nil
}

func millis(v any) *time.Time {
	t, ok := v.(float64)
	if !ok || t < 0 {
		return nil
	}
	r := time.UnixMilli(int64(t)).UTC()
	return &r
}

func edgeEvidenceID(from, to, edgeType, cursor string) string {
	return to + ":session_edge:" + shortDigest(from+"\x00"+to+"\x00"+edgeType+"\x00"+cursor)
}
