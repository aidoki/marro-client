package adapters

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Pi reads pi-mono JSONL under $MARRO_PI_HOME (default ~/.pi/agent/sessions).
type Pi struct{}

func init() { Register(Pi{}) }

func (Pi) Agent() string { return "pi" }

// Root is the Pi sessions directory.
func (Pi) Root() string {
	return nativeSessionRoot("MARRO_PI_HOME", "PI_CODING_AGENT_DIR", "sessions", ".pi", "agent", "sessions")
}

var piFilename = regexp.MustCompile(`^([0-9TZ:.\-]+)_([0-9a-f\-]+)\.jsonl$`)

var (
	piToolUse    = map[string]bool{"tool_use": true, "toolCall": true}
	piToolResult = map[string]bool{"tool_result": true, "toolResult": true}
	piReasoning  = map[string]bool{"thinking": true, "reasoning": true}
)

// SourceFiles returns the transcript files of one native id.
func (p Pi) SourceFiles(native string) []string {
	var out []string
	for _, root := range p.Roots() {
		for _, path := range findFiles(root, "*.jsonl") {
			if strings.HasSuffix(filepath.Base(path), "_"+native+".jsonl") {
				out = append(out, path)
			} else if IsOMP(path) && IsOMPTranscript(path) && OMPWorkerParent(path) != "" && OMPHeaderID(path) == native {
				out = append(out, path)
			}
		}
	}
	return out
}

func OMPHeaderID(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	var lines [][]byte
	for len(lines) < 2 && s.Scan() {
		lines = append(lines, []byte(s.Text()))
	}
	return PiSessionID(lines)
}

func PiSessionID(lines [][]byte) string {
	id, _ := piMeta(lines)["id"].(string)
	return id
}

func piMeta(lines [][]byte) map[string]any {
	if len(lines) == 0 {
		return map[string]any{}
	}
	rec, _ := decodeLine(lines[0])
	// OMP reserves a fixed-width title row in front of the session header.
	if rec["type"] == "title" && len(lines) > 1 {
		rec, _ = decodeLine(lines[1])
	}
	if rec == nil || rec["type"] != "session" {
		return map[string]any{}
	}
	return rec
}

func piSessionTitle(rec map[string]any) string {
	switch rec["type"] {
	case "session_info":
		return firstNonEmpty(rec, "name")
	case "title", "title_change":
		return firstNonEmpty(rec, "title")
	}
	return ""
}

func piStructure(meta map[string]any, path string) Structure {
	sub := meta["isSubagent"] == true
	s := Structure{IsSubagent: &sub}
	if path, ok := meta["parentSession"].(string); ok && path != "" {
		if m := piFilename.FindStringSubmatch(filepath.Base(path)); m != nil {
			s.ParentSessionID = ptr(MakeID("pi", m[2]))
		}
	}
	if parent := OMPWorkerParent(path); parent != "" && (IsOMP(path) || !piFilename.MatchString(filepath.Base(path))) {
		s.ParentSessionID, s.IsSubagent = ptr(MakeID("pi", parent)), ptr(true)
	}
	for _, k := range []string{"agentType", "agent_type"} {
		if v, ok := meta[k].(string); ok && v != "" {
			s.ProviderSubtype = v
			break
		}
	}
	return s
}

func piFlatten(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, b := range c {
			block := asMap(b)
			t, _ := block["type"].(string)
			switch {
			case t == "text":
				if s, ok := block["text"].(string); ok && s != "" {
					parts = append(parts, s)
				}
			case piToolUse[t]:
				name, ok := block["name"].(string)
				if !ok {
					name = "unknown"
				}
				parts = append(parts, "[tool: "+name+"]")
			case piToolResult[t]:
				text := firstNonEmpty(block, "output", "result")
				if text != "" {
					parts = append(parts, "[tool result]\n"+text)
				} else {
					parts = append(parts, "[tool result]")
				}
			case piReasoning[t]:
				text := firstNonEmpty(block, "thinking", "text")
				if text != "" {
					parts = append(parts, "[reasoning]\n"+text)
				} else {
					parts = append(parts, "[reasoning]")
				}
			case t != "":
				parts = append(parts, "["+t+"]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func piClassify(content any) (string, *string) {
	blocks, ok := content.([]any)
	if !ok {
		return "text", nil
	}
	var name *string
	use, result, reasoning := false, false, false
	for _, b := range blocks {
		block := asMap(b)
		t, _ := block["type"].(string)
		if piToolUse[t] {
			use = true
			if n, ok := block["name"].(string); ok && name == nil {
				name = &n
			}
		}
		result = result || piToolResult[t]
		reasoning = reasoning || piReasoning[t]
	}
	switch {
	case use:
		return "tool_use", name
	case result:
		return "tool_result", nil
	case reasoning:
		return "reasoning", nil
	}
	return "text", nil
}

func piTitleNoise(text string) bool {
	s := strings.TrimLeft(text, " \t\r\n")
	return strings.HasPrefix(s, "[tool") || s == ""
}

func piReasoningTokens(m map[string]any) *int64 {
	if n := jsonCount(m["reasoning"]); n != nil {
		return n
	}
	return jsonCount(m["reasoningTokens"])
}

func piUsage(v any) *Usage {
	m := asMap(v)
	if m == nil {
		return nil
	}
	u := &Usage{InputTokens: jsonCount(m["input"]), OutputTokens: jsonCount(m["output"]),
		CacheReadTokens: jsonCount(m["cacheRead"]), CacheWriteTokens: jsonCount(m["cacheWrite"]),
		ReasoningTokens: piReasoningTokens(m)}
	if u.empty() {
		return nil
	}
	return u
}

func piApplyModel(provider, model **string, src map[string]any, keys ...string) {
	if src == nil {
		return
	}
	if v := trimmedBoundedString(src, "provider"); v != nil {
		*provider = v
	}
	if v := trimmedBoundedString(src, keys...); v != nil {
		*model = v
	}
}

// List summarizes every transcript file.
func (p Pi) List() ([]Summary, error) {
	var out []Summary
	var files []string
	for _, root := range p.Roots() {
		files = append(files, findFiles(root, "*.jsonl")...)
	}
	seen := map[string]bool{}
	for _, path := range files {
		if IsOMP(path) && !IsOMPTranscript(path) {
			continue
		}
		f, err := readSourceFile(path)
		if err != nil || f.Size == 0 {
			continue
		}
		meta := piMeta(f.Lines)
		native, _ := meta["id"].(string)
		if native == "" && !IsOMP(path) {
			if m := piFilename.FindStringSubmatch(filepath.Base(path)); m != nil {
				native = m[2]
			}
		}
		if native == "" || seen[native] {
			continue
		}
		s := Summary{ID: MakeID("pi", native), Agent: "pi", Title: DefaultTitle, StartedAt: f.Ctime, UpdatedAt: f.Mtime,
			Structure: piStructure(meta, path), SourcePath: path}
		if t := ParseTime(meta["timestamp"]); t != nil {
			s.StartedAt = *t
		}
		if cwd, ok := meta["cwd"].(string); ok {
			s.Cwd = &cwd
		}
		piApplyModel(&s.Provider, &s.Model, meta, "model", "modelId")
		count, titled := 0, false
		for _, line := range f.Lines {
			rec, _ := decodeLine(line)
			if rec == nil {
				continue
			}
			if name := piSessionTitle(rec); strings.TrimSpace(name) != "" {
				s.Title, titled = name, true
				continue
			}
			if rec["type"] == "model_change" {
				piApplyModel(&s.Provider, &s.Model, rec, "modelId", "model")
				continue
			}
			if rec["type"] != "message" {
				continue
			}
			inner := asMap(rec["message"])
			if inner == nil {
				continue
			}
			piApplyModel(&s.Provider, &s.Model, inner, "model", "modelId")
			count++
			role, _ := inner["role"].(string)
			content := piFlatten(inner["content"])
			if !titled && role == "user" && strings.TrimSpace(content) != "" && !piTitleNoise(content) {
				if t := firstLineTitle(content); t != "" {
					s.Title = t
				}
				titled = true
			}
		}
		if IsOMP(path) && count == 0 {
			continue
		}
		seen[native] = true
		s.MessageCount = ptr(count)
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// Get reads one full session.
func (p Pi) Get(native string) (*Session, error) {
	files := p.SourceFiles(native)
	if len(files) == 0 {
		return nil, ErrNotFound
	}
	f, err := readSourceFile(files[0])
	if err != nil {
		return nil, ErrNotFound
	}
	return p.parse(native, f), nil
}

func (Pi) parse(native string, f *sourceFile) *Session {
	startLine := max(1, f.StartLine)
	sessionID := MakeID("pi", native)
	meta := piMeta(f.Lines)
	s := &Session{Summary: Summary{ID: sessionID, Agent: "pi", Title: DefaultTitle, StartedAt: f.Ctime, UpdatedAt: f.Mtime,
		Structure: piStructure(meta, f.Path), SourcePath: f.Path}}
	if t := ParseTime(meta["timestamp"]); t != nil {
		s.StartedAt = *t
	}
	if cwd, ok := meta["cwd"].(string); ok {
		s.Cwd = &cwd
	}
	piApplyModel(&s.Provider, &s.Model, meta, "model", "modelId")
	schemas := map[string]string{}
	count, titled := 0, false
	for i, line := range f.Lines {
		rec, ok := decodeLine(line)
		if !ok {
			s.Malformed++
			continue
		}
		if rec == nil {
			continue
		}
		switch rec["type"] {
		case "session_info", "title", "title_change":
			if name := piSessionTitle(rec); strings.TrimSpace(name) != "" {
				s.Title, titled = name, true
			}
			continue
		case "model_change":
			piApplyModel(&s.Provider, &s.Model, rec, "modelId", "model")
			continue
		case "message":
		default:
			continue
		}
		inner := asMap(rec["message"])
		if inner == nil {
			s.Malformed++
			continue
		}
		piApplyModel(&s.Provider, &s.Model, inner, "model", "modelId")
		role := "assistant"
		if r, ok := inner["role"].(string); ok && strings.TrimSpace(r) != "" {
			role = r
		}
		if role == "system" {
			if defs, ok := inner["toolsAdded"].([]any); ok {
				for _, d := range defs {
					def := asMap(d)
					name, _ := def["name"].(string)
					if name != "" && asMap(def["parameters"]) != nil {
						schemas[name] = *toolInput(def["parameters"])
					}
				}
			}
			if removed, ok := inner["toolsRemoved"].([]any); ok {
				for _, n := range removed {
					if name, ok := n.(string); ok {
						delete(schemas, name)
					}
				}
			}
		}
		raw := inner["content"]
		switch raw.(type) {
		case string, []any:
		default:
			s.Malformed++
			continue
		}
		kind, toolName := piClassify(raw)
		content := piFlatten(raw)
		if role == "toolResult" {
			role, kind = "tool", "tool_result"
			toolName = codexText(inner, "toolName")
			raw = []any{map[string]any{"type": "tool_result", "toolCallId": inner["toolCallId"], "name": inner["toolName"], "output": content}}
		}
		if content == "" && role == "assistant" {
			if e, ok := inner["errorMessage"].(string); ok && e != "" {
				content = "[error] " + e
			}
		}
		count++
		ts := ParseTime(rec["timestamp"])
		cursor := fmt.Sprintf("line:%d", startLine+i)
		evidence := MessageEvidenceID(sessionID, cursor)
		m := Message{Role: role, Content: content, Timestamp: ts, Kind: kind, ToolName: toolName, EvidenceID: &evidence,
			SourcePath: &s.SourcePath, SourceCursor: ptr(cursor)}
		m.SourceRevision = ptr(MessageRevision(m))
		s.Messages = append(s.Messages, m)
		records := piRecords(raw, role, ts, evidence, claudeProviderID(rec, inner, "turnId", "turn_id"),
			claudeProviderID(rec, inner, "stepId", "step_id"))
		for j := range records {
			if records[j].Kind == "tool_call" && records[j].ToolName != nil {
				if schema, ok := schemas[*records[j].ToolName]; ok {
					records[j].ToolSchema = &schema
				}
			}
		}
		if u := piUsage(inner["usage"]); role == "assistant" && u != nil && len(records) > 0 {
			records[0].Usage = u
		}
		s.Records = append(s.Records, records...)
		if !titled && role == "user" && strings.TrimSpace(content) != "" && !piTitleNoise(content) {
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

func piRecords(content any, role string, ts *time.Time, evidence string, turn, step *string) []Record {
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
			if t, _ := asMap(b)["type"].(string); piToolUse[t] {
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
		if v := boundedString(block, "turnId", "turn_id"); v != nil {
			r.NativeTurnID = v
		}
		if v := boundedString(block, "stepId", "step_id"); v != nil {
			r.NativeStepID = v
		}
		switch {
		case t == "text":
			text, ok := block["text"].(string)
			if !ok {
				continue
			}
			r.Kind = "message"
			if role == "system" || role == "developer" || role == "context" {
				r.Kind = role
			}
			r.Role, r.Label, r.Content, r.Collapsed = role, role, text, r.Kind != "message"
		case piReasoning[t] || t == "summary":
			text := codexText(block, "thinking", "text", "summary")
			if text == nil {
				continue
			}
			r.Kind, r.Role, r.Label, r.Content, r.Collapsed = "reasoning", "assistant", t, *text, true
		case piToolUse[t]:
			name := codexText(block, "name", "tool")
			r.Kind, r.Role, r.Label, r.Content = "tool_call", "assistant", "Tool call", "Tool call"
			if name != nil {
				r.Label, r.Content = *name, *name
			}
			r.ToolName, r.ToolInput = name, toolInput(block["arguments"])
			r.CallID = boundedString(block, "id", "callId", "call_id")
			r.ParentCallID = boundedString(block, "parentCallId", "parent_call_id")
		case piToolResult[t]:
			r.Kind, r.Role, r.Label, r.Content = "tool_result", "tool", "Tool result", "Tool result"
			if text := codexText(block, "output", "result", "text"); text != nil {
				r.Content = *text
			}
			r.ToolName = codexText(block, "name", "tool")
			r.CallID = boundedString(block, "toolCallId", "tool_call_id", "callId", "call_id")
			r.ParentCallID = boundedString(block, "parentCallId", "parent_call_id")
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}
