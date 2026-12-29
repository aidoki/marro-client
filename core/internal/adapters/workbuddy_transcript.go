package adapters

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	workBuddyRowLimit  = 100_000
	workBuddyLineLimit = 2 << 20
)

var (
	workBuddyCustom = map[string]bool{
		"custom-title": true, "ai-title": true, "file-history-snapshot": true, "summary": true,
		"topic": true, "goal-result": true, "goal-progress": true, "resend-fork-notice": true, "session-meta": true,
	}
	workBuddyTeammateXML      = regexp.MustCompile(`(?is)^\s*<teammate-message\b[^>]*>.*</teammate-message>\s*$`)
	workBuddyUserQuery        = regexp.MustCompile(`(?s)<user_query>(.*?)</user_query>`)
	workBuddyCompactReminder  = regexp.MustCompile(`(?i)^\s*<system-reminder\b[^>]*data-role=["']compact-summary`)
	workBuddyAssistantSummary = regexp.MustCompile(`(?is)^\s*<conversation_history_summary\b|^\s*<cb_summary\b.*<previous_(?:tool_call|user_message|assistant_message)\b.*</cb_summary>\s*$`)
	workBuddyUserSummary      = regexp.MustCompile(`(?is)^\s*<compact-request\b|^\s*Your task is to write a detailed and structured summary.*<conversation_history_summary\b|^(?:\s|\*)*Your ONLY output should be the\s+<conversation_history_summary>.*<conversation_history_summary\b|^(?:\s|\*)*Your task is to create a detailed summary of the conversation so far.*<conversation_history_summary\b|^\s*Please continue with the conversation based on the summarized context above\b|^\s*Please\s+summarize\s+the\s+conversation\s+above.*<(?:conversation_history_summary|cb_summary)\b`)
)

type workBuddyRow struct {
	line int
	data map[string]any
}

func workBuddyText(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func firstWorkBuddyText(values ...any) string {
	for _, value := range values {
		if text := workBuddyText(value); text != "" {
			return text
		}
	}
	return ""
}

func (r workBuddyRow) typ() string              { return workBuddyText(r.data["type"]) }
func (r workBuddyRow) id() string               { return workBuddyText(r.data["id"]) }
func (r workBuddyRow) role() string             { return workBuddyText(r.data["role"]) }
func (r workBuddyRow) provider() map[string]any { return asMap(r.data["providerData"]) }
func (r workBuddyRow) parent() string           { return workBuddyText(r.data["parentId"]) }
func (r workBuddyRow) logicalParent() string    { return workBuddyText(r.data["logicalParentId"]) }
func (r workBuddyRow) custom() bool             { return workBuddyCustom[r.typ()] }

func (r workBuddyRow) compact() bool {
	_, hasType := r.provider()["compactType"].(string)
	return r.provider()["isCompactInternal"] == true || hasType
}

func (r workBuddyRow) teammate() bool {
	_, hasSender := asMap(r.provider()["teammateMessage"])["from"].(string)
	return hasSender || workBuddyTeammateXML.MatchString(workBuddyContent(r.data["content"]))
}

func (r workBuddyRow) guidance() bool {
	if r.typ() != "message" || r.role() != "user" {
		return false
	}
	update := asMap(r.data["update"])
	identity := firstWorkBuddyText(update["messageId"], r.data["messageId"], r.data["id"])
	candidate, found := r.provider()["clientMeta"]
	if !found {
		for _, node := range []map[string]any{update, r.data} {
			meta := asMap(node["_meta"])
			if meta == nil {
				meta = node
			}
			if candidate, found = meta["codebuddy.ai/steerClientMeta"]; found {
				break
			}
		}
	}
	origin := asMap(asMap(candidate)["codebuddy.ai"])
	return origin["queueOrigin"] == "steer" && (workBuddyText(origin["queueItemId"]) != "" || identity != "")
}

func (r workBuddyRow) realUser() bool {
	return r.typ() == "message" && r.role() == "user" && r.provider()["skipRun"] != true &&
		r.provider()["isMeta"] != true && !r.compact() && !r.teammate() && !r.guidance()
}

func (r workBuddyRow) request() string {
	p := r.provider()
	id := firstWorkBuddyText(p["conversationRequestId"], p["requestId"], r.data["conversationRequestId"], r.data["requestId"])
	if id == firstWorkBuddyText(p["traceId"], r.data["traceId"]) || len(id) > 512 {
		return ""
	}
	return id
}

func workBuddyContent(value any) string {
	switch node := value.(type) {
	case string:
		return node
	case []any:
		var chunks []string
		for _, item := range node {
			if text := workBuddyContent(item); text != "" {
				chunks = append(chunks, text)
			}
		}
		return strings.Join(chunks, "\n")
	case map[string]any:
		switch node["type"] {
		case "text", "input_text", "output_text", "reasoning_text":
			text, _ := node["text"].(string)
			return text
		case "image", "input_image", "image_url":
			return "[Image attachment]"
		case "file", "input_file", "resource":
			return "[File attachment]"
		}
	}
	return ""
}

func workBuddyPreviousFork(rows []workBuddyRow, end int) *workBuddyRow {
	for i := end - 1; i >= 0; i-- {
		row := &rows[i]
		if row.typ() == "resend-fork-notice" {
			return row
		}
		if !row.custom() && !row.teammate() {
			break
		}
	}
	return nil
}

func workBuddyActiveHistory(rows []workBuddyRow) []workBuddyRow {
	byID := make(map[string]workBuddyRow, len(rows))
	for _, row := range rows {
		if id := row.id(); id != "" {
			byID[id] = row
		}
	}
	reaches := func(start, target string) bool {
		seen := map[string]bool{}
		for start != "" && !seen[start] {
			if start == target {
				return true
			}
			seen[start] = true
			start = byID[start].parent()
		}
		return false
	}
	recovered := make([]workBuddyRow, 0, len(rows))
	for i, row := range rows {
		id, parent := row.id(), row.parent()
		_, hasParent := byID[parent]
		compact := row.role() == "user" && row.compact()
		if id != "" && (!hasParent || parent == id || (compact && reaches(parent, id))) &&
			row.logicalParent() == "" && (compact || row.teammate()) {
			for j := i - 1; j >= 0; j-- {
				previous := rows[j]
				p := previous.id()
				if p == "" || p == id || previous.custom() || reaches(p, id) {
					continue
				}
				row.data = maps.Clone(row.data)
				if compact {
					delete(row.data, "parentId")
					row.data["logicalParentId"] = p
				} else {
					row.data["parentId"] = p
				}
				break
			}
		}
		recovered = append(recovered, row)
	}
	rows = recovered
	parents := map[string]bool{}
	branched := false
	for _, row := range rows {
		if row.typ() == "resend-fork-notice" || row.provider()["contentFilterNotice"] == true {
			branched = true
		}
		if parent := row.parent(); parent != "" && row.realUser() {
			branched = branched || parents[parent]
			parents[parent] = true
		}
	}
	if !branched {
		return slices.DeleteFunc(rows, func(row workBuddyRow) bool { return row.custom() })
	}
	target := ""
	if fork := workBuddyPreviousFork(rows, len(rows)); fork != nil {
		target = fork.parent()
	} else {
		for i := len(rows) - 1; i >= 0; i-- {
			if !rows[i].custom() && rows[i].id() != "" {
				target = rows[i].id()
				break
			}
		}
	}
	var selected []workBuddyRow
	for i := len(rows) - 1; i >= 0 && target != ""; i-- {
		if rows[i].id() != target {
			continue
		}
		selected = append(selected, rows[i])
		for i > 0 && rows[i-1].id() == target {
			i--
			selected = append(selected, rows[i])
		}
		row := rows[i]
		target = firstWorkBuddyText(row.parent(), row.logicalParent())
		if row.realUser() {
			if fork := workBuddyPreviousFork(rows, i); fork != nil {
				target = fork.parent()
			}
		}
	}
	slices.Reverse(selected)
	return slices.DeleteFunc(selected, func(row workBuddyRow) bool { return row.custom() })
}

func workBuddyPublicToolValue(value any) any {
	switch node := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for key, item := range node {
			if key != "__codebuddyLocal" {
				out[key] = workBuddyPublicToolValue(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = workBuddyPublicToolValue(item)
		}
		return out
	default:
		return value
	}
}

func workBuddyToolResult(kind string) bool {
	return kind == "function_call_result" || kind == "function_call_output"
}

func workBuddyToolBody(value any) string {
	input := toolInput(workBuddyPublicToolValue(value))
	if input == nil {
		return ""
	}
	return *input
}

func parseWorkBuddyTranscript(out *Session, lines [][]byte) error {
	count := len(lines)
	if count > 0 && len(lines[count-1]) == 0 {
		count--
	}
	if count > workBuddyRowLimit {
		return ErrWorkBuddySourceLimit
	}
	rows := make([]workBuddyRow, 0, count)
	warnings := []string{}
	for i, line := range lines[:count] {
		if len(line) > workBuddyLineLimit {
			return ErrWorkBuddySourceLimit
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		data, valid := decodeLine(line)
		if !valid {
			if i == count-1 && count == len(lines) && !bytes.HasSuffix(line, []byte{'\r'}) {
				warnings = append(warnings, "WorkBuddy has an unfinished trailing record.")
				continue
			}
			return ErrWorkBuddySource
		}
		if _, valid := data["type"].(string); !valid {
			return ErrWorkBuddySource
		}
		rows = append(rows, workBuddyRow{line: i + 1, data: data})
	}
	unknown := projectWorkBuddyRows(out, workBuddyActiveHistory(rows))
	if unknown {
		if len(out.Messages) == 0 {
			return ErrWorkBuddySource
		}
		warnings = append(warnings, "Some WorkBuddy record types are unsupported.")
	}
	if len(warnings) > 0 {
		out.Metadata["source_warnings"] = warnings
	}
	return nil
}

type workBuddyKey struct {
	kind, identity string
}

type workBuddyUpsertKey struct {
	kind, id, call string
}

func projectWorkBuddyRows(out *Session, rows []workBuddyRow) bool {
	upserts := map[workBuddyUpsertKey]workBuddyRow{}
	for _, row := range rows {
		if workBuddyToolResult(row.typ()) && row.id() != "" {
			upserts[workBuddyUpsertKey{row.typ(), row.id(), workBuddyText(row.data["callId"])}] = row
		}
	}
	seen := map[workBuddyUpsertKey]bool{}
	chunks, calls := map[workBuddyKey]int{}, map[workBuddyKey]int{}
	request := ""
	unknown := false
	for _, row := range rows {
		kind := row.typ()
		if workBuddyToolResult(kind) && row.id() != "" {
			key := workBuddyUpsertKey{kind, row.id(), workBuddyText(row.data["callId"])}
			if seen[key] {
				continue
			}
			seen[key], row = true, upserts[key]
		}
		if row.compact() || (kind == "message" && ((row.role() == "user" && row.provider()["isMeta"] == true) || row.teammate())) {
			clear(chunks)
			continue
		}
		explicit, guidance := row.request(), row.guidance()
		if guidance {
			clear(chunks)
		}
		if row.realUser() || (explicit != "" && explicit != request) {
			clear(chunks)
			clear(calls)
			request = explicit
		} else if explicit != "" {
			request = explicit
		}
		message, record, identity, supported := workBuddyFact(out, row, guidance, request)
		if !supported {
			unknown = true
			continue
		}
		if message == nil {
			continue
		}
		if message.Role == "assistant" && (kind == "message" || kind == "reasoning") && identity != "" {
			key := workBuddyKey{message.Kind, identity}
			if i, ok := chunks[key]; ok {
				out.Messages[i].Content += message.Content
				out.Records[i].Content += record.Content
				continue
			}
			chunks[key] = len(out.Messages)
		}
		if record.CallID != nil {
			key := workBuddyKey{message.Kind, *record.CallID}
			if i, ok := calls[key]; ok {
				out.Messages[i], out.Records[i] = *message, *record
				continue
			}
			calls[key] = len(out.Messages)
		}
		out.Messages = append(out.Messages, *message)
		out.Records = append(out.Records, *record)
	}
	for i := range out.Messages {
		out.Messages[i].SourceRevision = ptr(MessageRevision(out.Messages[i]))
	}
	return unknown
}

func workBuddyFact(out *Session, row workBuddyRow, guidance bool, request string) (*Message, *Record, string, bool) {
	data, provider := row.data, row.provider()
	kind := row.typ()
	role, body, fact, messageKind := row.role(), "", "", ""
	var name, callID string
	switch {
	case kind == "message" && slices.Contains([]string{"user", "assistant", "system", "developer"}, role):
		body, fact, messageKind = workBuddyContent(data["content"]), "message", "text"
		if role == "user" {
			if match := workBuddyUserQuery.FindStringSubmatch(body); len(match) > 1 {
				body = match[1]
			}
		}
		if guidance {
			fact = "context"
		} else if role == "system" || role == "developer" {
			fact = role
		}
	case kind == "reasoning":
		role, body, fact, messageKind = "assistant", workBuddyContent(data["rawContent"]), "reasoning", "thinking"
	case kind == "function_call":
		role, body, fact, messageKind = "assistant", workBuddyToolBody(data["arguments"]), "tool_call", "tool_call"
		name, callID = workBuddyText(data["name"]), firstWorkBuddyText(data["callId"], data["id"])
	case workBuddyToolResult(kind):
		role, body, fact, messageKind = "tool", workBuddyToolBody(data["output"]), "tool_result", "tool_result"
		callID = firstWorkBuddyText(data["callId"], data["id"])
	default:
		return nil, nil, "", false
	}
	if (body == "" && (kind == "message" || kind == "reasoning")) ||
		workBuddyCompactReminder.MatchString(body) || (role == "assistant" && workBuddyAssistantSummary.MatchString(body)) ||
		(role == "user" && workBuddyUserSummary.MatchString(body)) {
		return nil, nil, "", true
	}
	identity := firstWorkBuddyText(provider["messageId"], data["id"])
	if kind == "reasoning" || role == "assistant" {
		identity = firstWorkBuddyText(provider["entryId"], data["id"], provider["messageId"])
	}
	cursor := fmt.Sprintf("line:%d", row.line)
	evidence := MessageEvidenceID(out.ID, cursor)
	message := &Message{
		Role: role, Kind: messageKind, Content: body, Timestamp: workBuddyTime(data["timestamp"]),
		ToolName: strPtr(name), EvidenceID: &evidence, SourcePath: &out.SourcePath, SourceCursor: &cursor,
	}
	label := firstWorkBuddyText(name, strings.ReplaceAll(messageKind, "_", " "))
	if guidance {
		label = "Queued guidance"
	}
	record := &Record{
		ID: evidence, EvidenceID: &evidence, Kind: fact, Role: role, Label: label, Content: body, Timestamp: message.Timestamp,
		ToolName: message.ToolName, NativeTurnID: strPtr(request), Collapsed: messageKind == "thinking" || messageKind == "tool_result",
	}
	if callID != "" && len(callID) <= 512 {
		record.CallID = &callID
	}
	if kind == "function_call" && body != "" {
		record.ToolInput = &body
	}
	if guidance {
		record.ConversationRole = "user"
	}
	return message, record, identity, true
}
