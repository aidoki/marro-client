package adapters

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"
)

// VisitOverviewRecords reads recorded content for aggregation. Codex archives
// use the same stream as live rollouts, without entering session discovery.
func VisitOverviewRecords(ctx context.Context, row Summary, visit func(Record)) error {
	switch row.Agent {
	case "codex", "pi", "claude":
		f, err := openUsageSource(row.SourcePath)
		if err != nil {
			return err
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
		for scanner.Scan() {
			if err := ctx.Err(); err != nil {
				return err
			}
			line, _ := decodeLine(scanner.Bytes())
			ts := ParseTime(line["timestamp"])
			switch row.Agent {
			case "codex":
				visitCodexOverview(line, ts, visit)
			case "claude":
				role, _ := line["type"].(string)
				switch role {
				case "system", "developer", "context", "user", "assistant":
					if role == "user" && line["isMeta"] == true {
						role = "context"
					}
					for _, r := range claudeRecords(asMap(line["message"])["content"], role, ts, "", nil, nil) {
						visit(r)
					}
				}
			case "pi":
				if line["type"] != "message" {
					continue
				}
				message := asMap(line["message"])
				role, _ := message["role"].(string)
				if role == "toolResult" {
					visit(Record{Kind: "tool_result", Content: piFlatten(message["content"]), CallID: boundedString(message, "toolCallId"), Timestamp: ts})
				} else {
					if role == "system" {
						visitToolDefinitions(message["toolsAdded"], ts, visit)
					}
					for _, r := range piRecords(message["content"], role, ts, "", nil, nil) {
						visit(r)
					}
				}
			}
		}
		return scanner.Err()
	default:
		var s *Session
		var err error
		if row.Agent == "agy" {
			// Discovery selected this transcript from the available roots. The
			// aggregate needs no metadata lookup for other conversations.
			info, statErr := os.Lstat(row.SourcePath)
			if statErr != nil || !info.Mode().IsRegular() || info.Size() > agyMaxFileSize {
				return ErrNotFound
			}
			s, err = (Agy{}).parseSession(strings.TrimPrefix(row.ID, "agy:"), row.SourcePath, agyMeta{})
		} else {
			s, err = Get(row.ID)
		}
		if err != nil {
			return err
		}
		for _, r := range s.Records {
			visit(r)
		}
		return nil
	}
}

func visitToolDefinitions(value any, ts *time.Time, visit func(Record)) {
	defs, _ := value.([]any)
	for _, def := range defs {
		data, err := json.Marshal(def)
		if err == nil {
			visit(Record{Kind: "tool_definition", Content: string(data), Timestamp: ts})
		}
	}
}

func visitCodexOverview(line map[string]any, ts *time.Time, visit func(Record)) {
	p := asMap(line["payload"])
	switch line["type"] {
	case "session_meta":
		if ts == nil {
			ts = ParseTime(p["timestamp"])
		}
		if text, ok := asMap(p["base_instructions"])["text"].(string); ok {
			visit(Record{Kind: "system", Content: text, Timestamp: ts})
		}
		visitToolDefinitions(p["dynamic_tools"], ts, visit)
	case "response_item":
		if p["type"] != "message" {
			if r := codexItem(p, "", ts, nil, nil, nil); r != nil {
				switch p["type"] {
				case "web_search_call", "computer_call", "local_shell_call":
					if r.ToolName == nil {
						name := strings.TrimSuffix(p["type"].(string), "_call")
						r.ToolName = &name
					}
					r.ToolInput = toolInput(p["action"])
				}
				visit(*r)
			}
			return
		}
		role, _ := p["role"].(string)
		blocks, ok := p["content"].([]any)
		if !ok {
			for _, r := range codexMessageRecords(p["content"], role, ts, "", nil, nil) {
				visit(r)
			}
			return
		}
		for _, block := range blocks {
			for _, r := range codexMessageRecords([]any{block}, role, ts, "", nil, nil) {
				// The browser projection replaces structural context with a label.
				// Estimate the recorded bytes while the block is available.
				if body, ok := asMap(block)["text"].(string); ok && (r.Kind == "developer" || r.Kind == "context") {
					r.Content = body
				}
				visit(r)
			}
		}
	}
}
