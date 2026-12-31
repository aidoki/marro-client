package adapters

import (
	"fmt"
	"strings"
	"time"

	"marro/core/internal/source"
)

func fieldValue(row map[string]any, path string) any {
	if path == "" {
		return nil
	}
	var value any = row
	for _, name := range strings.Split(path, ".") {
		value = asMap(value)[name]
	}
	return value
}

func mappedTime(v any) *time.Time {
	if n := jsonCount(v); n != nil && *n > 0 {
		if *n < 1e11 {
			return ptr(time.Unix(*n, 0).UTC())
		}
		if *n < 1e14 {
			return ptr(time.UnixMilli(*n).UTC())
		}
	}
	return ParseTime(v)
}

func fieldID(v any) string {
	if n := jsonCount(v); n != nil {
		return fmt.Sprint(*n)
	}
	s, _ := v.(string)
	if len(s) > 256 || strings.ContainsAny(s, "|\x00\r\n") {
		return ""
	}
	return strings.TrimSpace(s)
}

// ParseMapped reads a single session per JSONL file. It only materializes
// explicitly mapped fields. The caller never commits a partial projection
// after a malformed identity, incomplete counter or unsupported reset.
func ParseMapped(rule *source.Definition, path string, lines [][]byte) (*Session, []UsageFact, error) {
	f := rule.Fields
	s := &Session{Summary: Summary{Agent: rule.Agent(), SourcePath: path, Structure: Structure{IsSubagent: ptr(false)}}}
	var samples []usageSample
	counts := map[string]int{}
	messages := map[string]int{}
	for n, line := range lines {
		row, ok := decodeLine(line)
		if !ok {
			return nil, nil, fmt.Errorf("invalid JSON object at line %d", n+1)
		}
		if row == nil {
			continue
		}
		get := func(key string) any { return fieldValue(row, f[key]) }
		text := func(key string) string { v, _ := get(key).(string); return v }
		if v := get("session_id"); v != nil {
			id := MakeID(s.Agent, fieldID(v))
			if parsed, err := ParseID(id); err != nil || parsed.Host != "" || (s.ID != "" && s.ID != id) {
				return nil, nil, fmt.Errorf("invalid or multiple session IDs at line %d", n+1)
			}
			s.ID = id
		}
		if v := text("title"); v != "" {
			s.Title = firstLineTitle(v)
		}
		if v := text("cwd"); v != "" {
			s.Cwd = ptr(v)
		}
		if v := text("model"); v != "" {
			s.Model = ptr(v)
		}
		if v := text("provider"); v != "" {
			s.Provider = ptr(v)
		}
		role, body := text("role"), text("text")
		message := (role == "user" || role == "assistant") && strings.TrimSpace(body) != ""
		in, out, total := get("input"), get("output"), get("total")
		counter := in != nil || out != nil || total != nil
		if !message && !counter {
			continue
		}
		key := fieldID(get("event_id"))
		at := mappedTime(get("timestamp"))
		if s.ID == "" || key == "" || at == nil || at.UnixMilli() <= 0 {
			return nil, nil, fmt.Errorf("missing session, event ID or timestamp at line %d", n+1)
		}
		if s.StartedAt.IsZero() || at.Before(s.StartedAt) {
			s.StartedAt = *at
		}
		if at.After(s.UpdatedAt) {
			s.UpdatedAt = *at
		}
		if message {
			cursor := "event:" + key
			evidence := MessageEvidenceID(s.ID, cursor)
			i, seen := messages[key]
			if !seen {
				i = len(s.Messages)
				messages[key] = i
				s.Records = append(s.Records, Record{})
				s.Messages = append(s.Messages, Message{})
			}
			s.Records[i] = Record{ID: evidence, EvidenceID: &evidence, Kind: "message", Label: role, Role: role, Content: body, Timestamp: at}
			s.Messages[i] = Message{Role: role, Kind: "text", Content: body, Timestamp: at, EvidenceID: &evidence, SourcePath: &s.SourcePath, SourceCursor: &cursor}
		}
		if counter {
			u := usageSample{id: key, in: jsonCount(in), out: jsonCount(out), total: jsonCount(total), at: at, model: s.Model, provider: s.Provider}
			if (f["input"] != "" && u.in == nil) || (f["output"] != "" && u.out == nil) || (f["total"] != "" && u.total == nil) {
				return nil, nil, fmt.Errorf("invalid token counter at line %d", n+1)
			}
			if u.total == nil && u.in != nil && u.out != nil {
				u.total = ptr(*u.in + *u.out)
			}
			if i, ok := counts[key]; ok {
				samples[i] = u
			} else {
				counts[key] = len(samples)
				samples = append(samples, u)
			}
		}
	}
	if s.ID == "" || (len(s.Messages) == 0 && len(samples) == 0) {
		return nil, nil, fmt.Errorf("no matching session events")
	}
	if s.Title == "" {
		s.Title = DefaultTitle
		for _, m := range s.Messages {
			if m.Role == "user" {
				s.Title = firstLineTitle(m.Content)
				break
			}
		}
	}
	s.MessageCount = ptr(len(s.Messages))
	if rule.Usage == "cumulative" {
		var prev usageSample
		deltas := samples[:0]
		for i, v := range samples {
			delta := subtractUsage(v, prev)
			if hasNegativeUsage(delta) {
				return nil, nil, fmt.Errorf("cumulative token counter decreased")
			}
			prev = v
			if i > 0 && !positiveUsage(delta) {
				continue
			}
			delta.id = v.id
			deltas = append(deltas, delta)
		}
		samples = deltas
	}
	facts, err := usageFacts(s.Agent, s.UpdatedAt, func(collect func([]usageSample)) (TokenUsage, error) {
		collect(samples)
		return TokenUsage{}, nil
	})
	return s, facts, err
}
