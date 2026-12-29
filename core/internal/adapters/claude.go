package adapters

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Claude reads Claude Code JSONL under $MARRO_CLAUDE_HOME (default ~/.claude/projects).
type Claude struct{}

func (Claude) Agent() string { return "claude" }

// Root is the Claude projects directory.
func (Claude) Root() string {
	return nativeSessionRoot("MARRO_CLAUDE_HOME", "CLAUDE_CONFIG_DIR", "projects", ".claude", "projects")
}

// SourceFiles returns the transcript files for one native id.
func (c Claude) SourceFiles(native string) []string {
	return findFiles(c.Root(), escapeGlob(native)+".jsonl")
}

var claudeWriteTools = map[string]string{"write": "created_or_modified", "edit": "modified", "multiedit": "modified", "notebookedit": "modified"}

func claudeFlatten(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, b := range c {
			block := asMap(b)
			switch block["type"] {
			case "text":
				if s, ok := block["text"].(string); ok && s != "" {
					parts = append(parts, s)
				}
			case "tool_use":
				name, ok := block["name"].(string)
				if !ok {
					name = "unknown"
				}
				parts = append(parts, "[tool: "+name+"]")
			case "tool_result":
				parts = append(parts, "[tool result]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func claudeClassify(content any) (string, *string) {
	blocks, ok := content.([]any)
	if !ok {
		return "text", nil
	}
	types := map[string]bool{}
	var first *string
	for _, b := range blocks {
		block := asMap(b)
		t, _ := block["type"].(string)
		types[t] = true
		if t == "tool_use" && first == nil {
			if n, ok := block["name"].(string); ok {
				first = &n
			}
		}
	}
	switch {
	case types["tool_use"]:
		return "tool_use", first
	case types["tool_result"]:
		return "tool_result", nil
	case types["thinking"]:
		return "reasoning", nil
	}
	return "text", nil
}

func claudeCommandNoise(text string) bool {
	s := strings.TrimLeft(text, " \t\r\n")
	return strings.HasPrefix(s, "<local-command-") || strings.HasPrefix(s, "<command-")
}

func claudeTitleNoise(text string) bool {
	s := strings.TrimLeft(text, " \t\r\n")
	return claudeCommandNoise(text) || strings.HasPrefix(s, "[tool") || s == ""
}

func claudeCursor(rec map[string]any, line int) string {
	if u, ok := rec["uuid"].(string); ok && u != "" && len(u) <= 512 {
		return "uuid:" + u
	}
	return fmt.Sprintf("line:%d", line)
}

func claudeUsage(v any) *Usage {
	m := asMap(v)
	if m == nil {
		return nil
	}
	u := &Usage{InputTokens: jsonCount(m["input_tokens"]), OutputTokens: jsonCount(m["output_tokens"]),
		CacheReadTokens: jsonCount(m["cache_read_input_tokens"]), CacheWriteTokens: jsonCount(m["cache_creation_input_tokens"])}
	if u.empty() {
		return nil
	}
	return u
}

func claudeStructure(lines [][]byte) Structure {
	sub := false
	s := Structure{IsSubagent: &sub}
	parents := map[string]bool{}
	for _, line := range lines {
		rec, _ := decodeLine(line)
		if rec == nil {
			continue
		}
		if fork := asMap(rec["forkedFrom"]); fork != nil {
			if p, ok := fork["sessionId"].(string); ok && p != "" {
				parents[p] = true
				s.ParentSessionID = ptr(MakeID("claude", p))
			}
		}
		if rec["isSidechain"] == true {
			sub = true
		}
		if t, ok := rec["agentId"].(string); ok && t != "" {
			s.ProviderSubtype = t
		} else if t, ok := rec["agentType"].(string); ok && t != "" {
			s.ProviderSubtype = t
		}
	}
	if len(parents) > 1 {
		s.ParentSessionID = nil
	}
	return s
}

// List summarizes every transcript file.
func (c Claude) List() ([]Summary, error) {
	var out []Summary
	for _, path := range findFiles(c.Root(), "*.jsonl") {
		f, err := readSourceFile(path)
		if err != nil {
			continue
		}
		if s := c.summarize(f); s != nil {
			out = append(out, *s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func claudeApplyModel(provider, model **string, rec, msg map[string]any) {
	for _, src := range []map[string]any{rec, msg} {
		if src == nil {
			continue
		}
		if v := trimmedBoundedString(src, "provider"); v != nil {
			*provider = v
		}
		if v := trimmedBoundedString(src, "model"); v != nil && !strings.EqualFold(*v, "<synthetic>") {
			*model = v
		}
	}
}

func (c Claude) summarize(f *sourceFile) *Summary {
	if f.Size == 0 {
		return nil
	}
	var cwd, provider, model *string
	native := ""
	title := DefaultTitle
	named := false
	count := 0
	for _, line := range f.Lines {
		rec, _ := decodeLine(line)
		if rec == nil {
			continue
		}
		if native == "" {
			native, _ = rec["sessionId"].(string)
		}
		if cwd == nil {
			if v, ok := rec["cwd"].(string); ok {
				cwd = &v
			}
		}
		if rec["type"] == "custom-title" && rec["sessionId"] == native {
			if name, ok := rec["customTitle"].(string); ok && strings.TrimSpace(name) != "" {
				title, named = name, true
			}
		}
		msg := asMap(rec["message"])
		if rec["type"] == "assistant" {
			claudeApplyModel(&provider, &model, rec, msg)
		}
		if (rec["type"] != "user" && rec["type"] != "assistant") || rec["isMeta"] == true {
			continue
		}
		if msg == nil {
			continue
		}
		content := claudeFlatten(msg["content"])
		if claudeCommandNoise(content) {
			continue
		}
		count++
		if !named && title == DefaultTitle && rec["type"] == "user" && !claudeTitleNoise(content) {
			if t := firstLineTitle(content); t != "" {
				title = t
			}
		}
	}
	if native == "" {
		native = strings.TrimSuffix(filepath.Base(f.Path), ".jsonl")
	}
	if _, err := ParseID(MakeID("claude", native)); err != nil {
		return nil
	}
	return &Summary{ID: MakeID("claude", native), Agent: "claude", Title: title, Cwd: cwd,
		Provider: provider, Model: model,
		StartedAt: earliest(f.Ctime, f.Mtime), UpdatedAt: f.Mtime, MessageCount: ptr(count),
		Structure: claudeStructure(f.Lines), SourcePath: f.Path}
}

// Get reads one complete session.
func (c Claude) Get(native string) (*Session, error) {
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

func (c Claude) parse(native string, f *sourceFile) *Session {
	sessionID := MakeID("claude", native)
	s := &Session{Summary: Summary{ID: sessionID, Agent: "claude", Title: DefaultTitle, SourcePath: f.Path,
		StartedAt: earliest(f.Ctime, f.Mtime), UpdatedAt: f.Mtime, Structure: claudeStructure(f.Lines)}}
	startLine := f.StartLine
	if startLine <= 0 {
		startLine = 1
	}
	count := 0
	titled := false
	for i, line := range f.Lines {
		lineNo := startLine + i
		rec, ok := decodeLine(line)
		if !ok {
			s.Malformed++
			continue
		}
		if rec == nil {
			continue
		}
		if s.Cwd == nil {
			if v, ok := rec["cwd"].(string); ok {
				s.Cwd = &v
			}
		}
		recType, _ := rec["type"].(string)
		switch recType {
		case "custom-title":
			if name, ok := rec["customTitle"].(string); ok && strings.TrimSpace(name) != "" && rec["sessionId"] == native {
				s.Title, titled = name, true
			}
			continue
		case "user", "assistant", "system", "developer", "context":
		default:
			continue
		}
		if recType == "system" && rec["subtype"] == "turn_duration" {
			continue
		}
		msg := asMap(rec["message"])
		if recType == "assistant" {
			claudeApplyModel(&s.Provider, &s.Model, rec, msg)
		}
		cursor := claudeCursor(rec, lineNo)
		evidence := MessageEvidenceID(sessionID, cursor)
		turn := claudeProviderID(rec, msg, "turn_id", "turnId")
		step := claudeProviderID(rec, msg, "step_id", "stepId")
		ts := ParseTime(rec["timestamp"])
		if recType != "user" && recType != "assistant" {
			if msg == nil {
				s.Malformed++
				continue
			}
			records := claudeRecords(msg["content"], recType, ts, evidence, turn, step)
			if u := claudeUsage(msg["usage"]); len(records) > 0 && u != nil {
				records[0].Usage = u
			}
			s.Records = append(s.Records, records...)
			continue
		}
		count++
		if rec["isMeta"] == true {
			continue
		}
		if msg == nil {
			s.Malformed++
			continue
		}
		role := recType
		if r, ok := msg["role"].(string); ok && strings.TrimSpace(r) != "" {
			role = r
		}
		raw := msg["content"]
		switch raw.(type) {
		case string, []any:
		default:
			s.Malformed++
			continue
		}
		kind, toolName := claudeClassify(raw)
		content := claudeFlatten(raw)
		if claudeCommandNoise(content) {
			continue
		}
		s.FileTouches = append(s.FileTouches, claudeFileTouches(raw, sessionID, f.Path, cursor, ts)...)
		m := Message{Role: role, Content: content, Timestamp: ts, Kind: kind, ToolName: toolName,
			EvidenceID: &evidence, SourcePath: &s.SourcePath, SourceCursor: ptr(cursor)}
		if strings.HasPrefix(cursor, "uuid:") {
			m.SourceRevision = ptr(MessageRevision(m))
		}
		s.Messages = append(s.Messages, m)
		records := claudeRecords(raw, role, ts, evidence, turn, step)
		if u := claudeUsage(msg["usage"]); len(records) > 0 && u != nil {
			records[0].Usage = u
		}
		s.Records = append(s.Records, records...)
		if !titled && role == "user" && !claudeTitleNoise(content) {
			titled = true
			if t := firstLineTitle(content); t != "" {
				s.Title = t
			}
		}
	}
	s.MessageCount = ptr(count)
	s.Metadata = map[string]any{"file_path": f.Path}
	return s
}

func claudeProviderID(primary, secondary map[string]any, keys ...string) *string {
	if v := boundedString(primary, keys...); v != nil {
		return v
	}
	return boundedString(secondary, keys...)
}

func claudeRecords(content any, role string, ts *time.Time, evidence string, turn, step *string) []Record {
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
			if asMap(b)["type"] == "tool_use" {
				activity = &evidence
				break
			}
		}
	}
	var out []Record
	for i, b := range blocks {
		block := asMap(b)
		t, _ := block["type"].(string)
		if t == "" {
			continue
		}
		r := Record{ID: fmt.Sprintf("%s:block:%d", evidence, i), Timestamp: ts, ActivityID: activity, EvidenceID: &evidence,
			NativeTurnID: turn, NativeStepID: step}
		if bt := boundedString(block, "turn_id", "turnId"); bt != nil {
			r.NativeTurnID = bt
		}
		if bs := boundedString(block, "step_id", "stepId"); bs != nil {
			r.NativeStepID = bs
		}
		switch t {
		case "text":
			text, ok := block["text"].(string)
			if !ok {
				continue
			}
			r.Kind = "message"
			if role == "system" || role == "developer" || role == "context" {
				r.Kind = role
			}
			r.Role, r.Label, r.Content, r.Collapsed = role, role, text, r.Kind != "message"
		case "thinking", "reasoning", "summary":
			text := codexText(block, "thinking", "text", "summary")
			if text == nil {
				continue
			}
			r.Kind, r.Role, r.Label, r.Content, r.Collapsed = "reasoning", "assistant", t, *text, true
		case "tool_use":
			name := codexText(block, "name")
			r.Kind, r.Role = "tool_call", "assistant"
			r.Label, r.Content = "Tool call", "Tool call"
			if name != nil {
				r.Label, r.Content = *name, *name
			}
			r.ToolName, r.ToolInput = name, toolInput(block["input"])
			r.CallID = boundedString(block, "id", "call_id", "callId")
			r.ParentCallID = boundedString(block, "parent_tool_use_id", "parentToolUseId", "parent_call_id", "parentCallId")
		case "tool_result":
			r.Kind, r.Role, r.Label = "tool_result", "tool", "Tool result"
			r.Content = claudeToolResult(block["content"])
			r.ToolName = codexText(block, "tool_name", "name")
			r.CallID = boundedString(block, "tool_use_id", "toolUseId", "call_id", "callId")
			r.ParentCallID = boundedString(block, "parent_tool_use_id", "parentToolUseId", "parent_call_id", "parentCallId")
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

func claudeToolResult(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var texts []string
		for _, b := range t {
			block := asMap(b)
			if s, ok := block["text"].(string); ok && block["type"] == "text" {
				texts = append(texts, s)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return "Tool result"
}

func claudeFileTouches(content any, sessionID, sourcePath, cursor string, ts *time.Time) []FileTouch {
	blocks, _ := content.([]any)
	var out []FileTouch
	seen := map[string]bool{}
	for _, b := range blocks {
		block := asMap(b)
		if block["type"] != "tool_use" {
			continue
		}
		name, _ := block["name"].(string)
		kind, ok := claudeWriteTools[strings.ToLower(name)]
		input := asMap(block["input"])
		if !ok || input == nil {
			continue
		}
		path := firstNonEmpty(input, "file_path", "path", "target_path", "notebook_path")
		if path == "" {
			continue
		}
		callID := ""
		if cid := boundedString(block, "id", "call_id", "callId"); cid != nil {
			callID = *cid
		}
		old := strPtr(firstNonEmpty(input, "old_path", "source_path"))
		key := callID + "\x00" + path + "\x00" + kind + "\x00" + firstNonEmpty(input, "old_path", "source_path")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, FileTouch{SessionID: sessionID,
			EvidenceID: sessionID + ":file_touch:" + shortDigest(key+"\x00"+cursor),
			CallID:     callID,
			Path:       path, OldPath: old, ChangeKind: kind, Confidence: "high", SourcePath: &sourcePath,
			SourceCursor: ptr(cursor), Timestamp: ts})
	}
	return out
}

func firstNonEmpty(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
