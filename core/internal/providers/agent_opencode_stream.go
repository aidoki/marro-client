package providers

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var openCodeSessionID = regexp.MustCompile(`^ses_[A-Za-z0-9]+$`)

type openCodeStream struct {
	v2        bool
	model     string
	emit      func(Event)
	sessionID string
	text      strings.Builder
	usage     map[string]int
	report    *ReportUsage
	finished  bool
}

type openCodeTokens struct {
	Input      *int `json:"input"`
	Output     *int `json:"output"`
	CacheRead  *int `json:"cache_read"`
	CacheWrite *int `json:"cache_write"`
	Total      *int `json:"total"`
	Reasoning  *int `json:"reasoning"`
	Cache      struct {
		Read  *int `json:"read"`
		Write *int `json:"write"`
	} `json:"cache"`
}

func (tokens openCodeTokens) reportUsage(cost any) *ReportUsage {
	read, write := tokens.Cache.Read, tokens.Cache.Write
	if read == nil {
		read = tokens.CacheRead
	}
	if write == nil {
		write = tokens.CacheWrite
	}
	u := reportUsage(tokens.Input, tokens.Output, read, write, cost)
	// Some exports separate reasoning. Include it only when the native total
	// confirms it is additional to output.
	if u.TokensKnown && tokens.Total != nil && tokens.Reasoning != nil && *tokens.Reasoning > 0 &&
		int64(*tokens.Total) == u.Input+u.Output+u.CacheRead+u.CacheWrite+int64(*tokens.Reasoning) {
		u.Output += int64(*tokens.Reasoning)
	}
	return u
}

func (tokens openCodeTokens) usage(v2 bool) map[string]int {
	usage := map[string]int{}
	if tokens.CacheRead != nil && *tokens.CacheRead >= 0 {
		usage["cached_input_tokens"] = *tokens.CacheRead
	}
	if tokens.Cache.Read != nil && *tokens.Cache.Read >= 0 {
		usage["cached_input_tokens"] = *tokens.Cache.Read
	}
	if tokens.Input != nil && *tokens.Input >= 0 {
		usage["prompt_tokens"] = *tokens.Input
		if v2 {
			for _, cached := range []*int{tokens.Cache.Read, tokens.Cache.Write} {
				if cached != nil && *cached >= 0 {
					usage["prompt_tokens"] += *cached
				}
			}
		}
	}
	if tokens.Output != nil && *tokens.Output >= 0 {
		usage["completion_tokens"] = *tokens.Output
	}
	if prompt, present := usage["prompt_tokens"]; present {
		if completion, present := usage["completion_tokens"]; present {
			usage["total_tokens"] = prompt + completion
		}
	}
	return usage
}

func (s *openCodeStream) read(line []byte) error {
	if len(bytes.TrimSpace(line)) == 0 {
		return nil
	}
	var event struct {
		Type      string `json:"type"`
		SessionID string `json:"sessionID"`
		Part      *struct {
			Type   string         `json:"type"`
			Text   *string        `json:"text"`
			Reason string         `json:"reason"`
			Cost   any            `json:"cost"`
			Tokens openCodeTokens `json:"tokens"`
		} `json:"part"`
	}
	if json.Unmarshal(line, &event) != nil {
		return fail("llm.parse", "OpenCode returned invalid structured output.")
	}
	if s.v2 {
		if !openCodeSessionID.MatchString(event.SessionID) || (s.sessionID != "" && s.sessionID != event.SessionID) {
			return fail("llm.parse", "OpenCode returned an invalid session binding.")
		}
		s.sessionID = event.SessionID
	}
	switch event.Type {
	case "error":
		return fail("llm.connection", "OpenCode model request failed; check its login and configuration.")
	case "tool_use":
		return fail("llm.unsupported_tool_call", "OpenCode attempted a disabled tool integration.")
	}
	if s.finished || event.Part == nil {
		return fail("llm.parse", "OpenCode returned an unexpected response part.")
	}
	switch {
	case event.Type == "step_start" && event.Part.Type == "step-start":
		return nil
	case event.Type == "step_finish" && event.Part.Type == "step-finish":
		if event.Part.Reason != "stop" || strings.TrimSpace(s.text.String()) == "" {
			return fail("llm.connection", "OpenCode model request did not finish successfully.")
		}
		s.usage = event.Part.Tokens.usage(false)
		s.report = event.Part.Tokens.reportUsage(event.Part.Cost)
		s.finished = true
		return nil
	case (event.Type == "text" || event.Type == "reasoning") && event.Part.Type == event.Type && event.Part.Text != nil:
		if event.Type == "text" {
			s.text.WriteString(*event.Part.Text)
		}
		if s.emit != nil {
			s.emit(Event{Kind: event.Type + "_delta", Text: *event.Part.Text, Model: s.model})
		}
		return nil
	default:
		return fail("llm.parse", "OpenCode returned an unsupported stream event.")
	}
}

func (s *openCodeStream) verifyExport(data []byte) error {
	type message struct {
		Type   string          `json:"type"`
		Finish string          `json:"finish"`
		Cost   any             `json:"cost"`
		Error  json.RawMessage `json:"error"`
		Time   struct {
			Completed *int64 `json:"completed"`
		} `json:"time"`
		Content []struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		} `json:"content"`
		Tokens openCodeTokens `json:"tokens"`
	}
	var exported struct {
		Info struct {
			ID      string `json:"id"`
			Outcome string `json:"outcome"`
		} `json:"info"`
		Messages []message `json:"messages"`
	}
	if json.Unmarshal(data, &exported) != nil || exported.Info.ID != s.sessionID || exported.Info.Outcome != "succeeded" {
		return fail("llm.parse", "OpenCode returned an invalid session export.")
	}
	var assistant *message
	for _, item := range exported.Messages {
		if item.Type != "assistant" {
			continue
		}
		if assistant != nil {
			return fail("llm.parse", "OpenCode returned multiple assistant messages.")
		}
		assistant = &item
	}
	if assistant == nil || assistant.Finish != "stop" || assistant.Time.Completed == nil ||
		(len(assistant.Error) > 0 && !bytes.Equal(assistant.Error, []byte("null"))) {
		return fail("llm.parse", "OpenCode returned no completed assistant response.")
	}
	var text strings.Builder
	for _, part := range assistant.Content {
		switch part.Type {
		case "reasoning":
		case "text":
			if part.Text == nil {
				return fail("llm.parse", "OpenCode returned an invalid text part.")
			}
			text.WriteString(*part.Text)
		default:
			return fail("llm.unsupported_tool_call", "OpenCode attempted a disabled tool integration.")
		}
	}
	if strings.TrimSpace(text.String()) == "" || text.String() != s.text.String() {
		return fail("llm.parse", "OpenCode stream did not match the completed session.")
	}
	s.usage = assistant.Tokens.usage(true)
	s.report = assistant.Tokens.reportUsage(assistant.Cost)
	s.finished = true
	return nil
}
