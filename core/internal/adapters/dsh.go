package adapters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const dshMaxSource = 32 << 20
const dshMaxLine = 4 << 20
const dshMaxFiles = 100_000

var dshGeneration = regexp.MustCompile(`^session(?:\.v([1-9][0-9]*))?\.jsonl(\.zstd)?$`)
var dshNativeID = regexp.MustCompile(`^[A-Za-z0-9_:.-]{1,512}$`)
var errDshSource = errors.New("DeepSeek Harness session source is unreadable")

var dshMetadata = strings.Fields(`
agent-preset/selected agent/inbox/spliced approval/asked approval/decided
approval/policy assistant/attempt command/done command/run compaction/end
compaction/prune compaction/start compaction/summary deliverables/presented
feedback/message-delete feedback/message-put feedback/record goal/change
hook/invoked hook/result image/offload job/registered job/settled llm/retry
llm/retry-started model/selection permission/preset plan/mode request/context
request/header sandbox/mode schedule/change session-log-deepseek/delivery-accepted
session/end-seed session/title session/title-llm-request step/end step/start
subagent/catalog subagent/descriptor subagent/model-selection-policy team/member
team/message/delivered team/message/queued team/task todo/write
tool-workflow/agent-end tool-workflow/agent-start tool-workflow/run-end
tool-workflow/run-start tool/ptc-dispatch tool/ptc-dispatch-start turn/end
turn/start web/deepseek-search-llm-request working-directory/change workspace/changes
`)

var dshSurface = map[string]string{
	"user/message": "user", "assistant/message": "assistant", "system/message": "system",
	"developer/message": "developer", "tool/result": "tool",
}

type DSH struct{ Root string }

func init() { Register(DSH{}) }

func (DSH) Agent() string { return "dsh" }

func (d DSH) rootPath() string {
	if d.Root != "" {
		return d.Root
	}
	root := envRoot("MARRO_DSH_HOME", ".dsh", "sessions")
	if rest, ok := strings.CutPrefix(root, "~/"); ok {
		return filepath.Join(home(), rest)
	}
	return root
}

func dshDirectoryName(id string) (string, bool) {
	if !dshNativeID.MatchString(id) || id == "." || id == ".." {
		return "", false
	}
	return strings.ReplaceAll(id, ":", "~003A"), true
}

type dshSource struct {
	path       string
	version    int
	compressed bool
}

func dshSources(root *os.Root, wanted string) ([]dshSource, error) {
	projects, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, errDshSource
	}
	seen := len(projects)
	out := []dshSource{}
	for _, project := range projects {
		if project.Type()&os.ModeSymlink != 0 || seen > dshMaxFiles {
			return nil, errDshSource
		}
		if !project.IsDir() {
			continue
		}
		sessions, err := fs.ReadDir(root.FS(), project.Name())
		if err != nil {
			return nil, errDshSource
		}
		seen += len(sessions)
		if seen > dshMaxFiles {
			return nil, errDshSource
		}
		for _, session := range sessions {
			if wanted != "" && session.Name() != wanted {
				continue
			}
			if session.Type()&os.ModeSymlink != 0 {
				return nil, errDshSource
			}
			if !session.IsDir() {
				continue
			}
			dir := filepath.Join(project.Name(), session.Name())
			entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
			if err != nil {
				return nil, errDshSource
			}
			seen += len(entries)
			if seen > dshMaxFiles {
				return nil, errDshSource
			}
			var latest dshSource
			duplicate := false
			for _, entry := range entries {
				match := dshGeneration.FindStringSubmatch(entry.Name())
				if match == nil {
					continue
				}
				if !entry.Type().IsRegular() {
					return nil, errDshSource
				}
				version := 0
				if match[1] != "" {
					version, err = strconv.Atoi(match[1])
					if err != nil {
						return nil, errDshSource
					}
				}
				if latest.path == "" || version > latest.version {
					latest = dshSource{path: filepath.Join(dir, entry.Name()), version: version, compressed: match[2] != ""}
					duplicate = false
				} else if version == latest.version {
					duplicate = true
				}
			}
			if duplicate {
				return nil, errDshSource
			}
			if latest.path != "" && latest.version != 0 {
				out = append(out, latest)
			}
		}
	}
	return out, nil
}

func dshOpen(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errDshSource
	}
	return os.OpenRoot(path)
}

func (d DSH) List() ([]Summary, error) {
	root, err := dshOpen(d.rootPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	paths, err := dshSources(root, "")
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(paths))
	ids := map[string]bool{}
	for _, path := range paths {
		summary, _, err := readDshLog(root, path)
		if err != nil || ids[summary.ID] {
			return nil, errDshSource
		}
		ids[summary.ID] = true
		out = append(out, summary)
	}
	SortByTime(out)
	return out, nil
}

func (d DSH) Get(native string) (*Session, error) {
	name, valid := dshDirectoryName(native)
	if !valid {
		return nil, ErrInvalidID
	}
	root, err := dshOpen(d.rootPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	paths, err := dshSources(root, name)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, ErrNotFound
	}
	if len(paths) != 1 {
		return nil, errDshSource
	}
	summary, events, err := readDshLog(root, paths[0])
	if err != nil {
		return nil, err
	}
	session := &Session{Summary: summary, Metadata: map[string]any{}}
	if err := parseDshTranscript(session, events); err != nil {
		return nil, err
	}
	count := len(session.Messages)
	session.MessageCount = &count
	return session, nil
}

// SourceFiles is empty because DSH lifecycle is provider-owned and read-only.
func (DSH) SourceFiles(string) []string { return nil }

func readDshLog(root *os.Root, source dshSource) (Summary, []map[string]any, error) {
	var summary Summary
	if source.version != 4 {
		return summary, nil, errDshSource
	}
	info, err := root.Lstat(source.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > dshMaxSource {
		return summary, nil, errDshSource
	}
	file, err := root.Open(source.path)
	if err != nil {
		return summary, nil, errDshSource
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return summary, nil, errDshSource
	}
	var reader io.Reader = io.LimitReader(file, dshMaxSource+1)
	if source.compressed {
		decoder, err := zstd.NewReader(reader, zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(32<<20), zstd.WithDecoderMaxMemory(32<<20))
		if err != nil {
			return summary, nil, errDshSource
		}
		defer decoder.Close()
		reader = decoder
	}
	raw, err := io.ReadAll(io.LimitReader(reader, dshMaxSource+1))
	if err != nil || len(raw) == 0 || len(raw) > dshMaxSource || raw[len(raw)-1] != '\n' {
		return summary, nil, errDshSource
	}
	after, err := root.Lstat(source.path)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() ||
		!info.ModTime().Equal(after.ModTime()) || !birthTime(info).Equal(birthTime(after)) {
		return summary, nil, errDshSource
	}
	lines := bytes.Split(raw[:len(raw)-1], []byte{'\n'})
	if len(lines) > dshMaxFiles+1 || len(lines[0]) > dshMaxLine {
		return summary, nil, errDshSource
	}
	header, ok := decodeLine(lines[0])
	native, _ := header["id"].(string)
	name, valid := dshDirectoryName(native)
	_, seeded := header["isSeeded"].(bool)
	started := dshTime(header["createdAt"])
	if !ok || header["type"] != "session" || header["version"] != float64(4) ||
		!valid || name != filepath.Base(filepath.Dir(source.path)) || !seeded || started == nil {
		return summary, nil, errDshSource
	}
	summary = Summary{ID: MakeID("dsh", native), Agent: "dsh", Title: DefaultTitle, Cwd: dshText(header["cwd"]),
		StartedAt: *started, UpdatedAt: *started, SourcePath: filepath.Join(root.Name(), source.path)}
	if parent := dshText(header["parentSession"]); parent != nil {
		if _, valid := dshDirectoryName(*parent); valid {
			id := MakeID("dsh", *parent)
			summary.Structure.ParentSessionID = &id
		}
	}
	if origin, present := header["origin"]; present {
		if origin != "subagent" {
			return summary, nil, errDshSource
		}
		value := true
		summary.Structure.IsSubagent = &value
	}
	if depth, present := header["delegationDepth"]; present {
		number, valid := dshNumber(depth)
		if !valid {
			return summary, nil, errDshSource
		}
		if _, parent := header["parentSession"]; !parent && number == 0 && summary.Structure.IsSubagent == nil {
			value := false
			summary.Structure.IsSubagent = &value
		}
	}
	events := make([]map[string]any, 0, len(lines)-1)
	for i, line := range lines[1:] {
		if len(line) > dshMaxLine {
			return summary, nil, errDshSource
		}
		event, ok := decodeLine(line)
		when := dshTime(event["time"])
		if !ok || event["seq"] != float64(i) || when == nil {
			return summary, nil, errDshSource
		}
		if when.After(summary.UpdatedAt) {
			summary.UpdatedAt = *when
		}
		data, _ := event["data"].(map[string]any)
		switch event["type"] {
		case "session/title":
			if title := dshText(data["title"]); title != nil {
				summary.Title = *title
			}
		case "request/header":
			header, _ := data["header"].(map[string]any)
			config, _ := header["config"].(map[string]any)
			if provider := dshText(config["provider"]); provider != nil {
				summary.Provider = provider
			}
			if model := dshText(config["model"]); model != nil {
				summary.Model = model
			}
		}
		events = append(events, event)
	}
	return summary, events, nil
}

func dshNumber(raw any) (int64, bool) {
	value, ok := raw.(float64)
	return int64(value), ok && value >= 0 && value <= 9_007_199_254_740_991 && value == float64(int64(value))
}

func dshTime(raw any) *time.Time {
	value, ok := dshNumber(raw)
	if !ok {
		return nil
	}
	when := time.UnixMilli(value).UTC()
	if when.Year() > 9999 {
		return nil
	}
	return &when
}

func dshText(raw any) *string {
	value, ok := raw.(string)
	if !ok || strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

type dshCall struct {
	name, input string
	started     *time.Time
}

type dshEntry struct {
	role, kind, content string
	toolName, callID    *string
}

func parseDshTranscript(session *Session, events []map[string]any) error {
	calls := map[string]dshCall{}
	stepStarts := map[string]time.Time{}
	var turn, step string
	for seq, event := range events {
		kind, _ := event["type"].(string)
		role, visible := dshSurface[kind]
		metadata := slices.Contains(dshMetadata, kind)
		if !metadata && !visible && kind != "tool/call" {
			if event["ignorable"] == true {
				continue
			}
			return errDshSource
		}
		data, ok := event["data"].(map[string]any)
		when := dshTime(event["time"])
		if !ok || when == nil {
			return errDshSource
		}
		eventTurn, err := dshPosition(data, "turn")
		if err != nil {
			return err
		}
		eventStep, err := dshPosition(data, "step")
		if err != nil {
			return err
		}
		if kind == "turn/start" {
			turn, step = eventTurn, ""
		}
		if kind == "step/start" {
			step = eventStep
		}
		if eventTurn == "" {
			eventTurn = turn
		}
		if eventStep == "" {
			eventStep = step
		}
		stepID := eventTurn + ":" + eventStep
		if kind == "step/start" {
			stepStarts[stepID] = *when
		}
		if metadata {
			continue
		}
		var entries []dshEntry
		var timing *Timing
		if kind == "tool/call" {
			id, name := dshText(data["callId"]), dshText(data["name"])
			input, ok := dshToolInput(data["arguments"])
			if id == nil || len(*id) > 512 || name == nil || !ok {
				return errDshSource
			}
			prior, exists := calls[*id]
			if exists && (prior.started != nil || prior.name != *name || prior.input != input) {
				return errDshSource
			}
			calls[*id] = dshCall{*name, input, when}
			if !exists {
				entries = []dshEntry{{"assistant", "tool_call", input, name, id}}
			}
		} else {
			if change, ok := event["surfaceOp"].(map[string]any); ok && change["op"] == "replace" {
				continue
			}
			if event["surfaceOp"] != "append" {
				return errDshSource
			}
			message := data
			if role == "user" {
				source, _ := data["source"].(map[string]any)
				sourceKind := dshText(source["kind"])
				if sourceKind == nil {
					return errDshSource
				}
				if *sourceKind != "user" {
					continue
				}
			} else {
				message, _ = data["message"].(map[string]any)
			}
			if message["role"] != role {
				return errDshSource
			}
			entries, err = dshMessageEntries(role, message, calls)
			if err != nil {
				return err
			}
			if role == "tool" {
				call := calls[*entries[0].callID]
				if call.started != nil && !call.started.After(*when) {
					timing = &Timing{OperationID: *entries[0].callID, Scope: "tool", StartedAt: *call.started, CompletedAt: *when}
				}
			}
			if role == "assistant" {
				if start, ok := stepStarts[stepID]; ok && !start.After(*when) {
					timing = &Timing{OperationID: stepID, Scope: "model", StartedAt: start, CompletedAt: *when}
				}
			}
		}
		for i, entry := range entries {
			cursor := fmt.Sprintf("seq:%d:block:%d", seq, i)
			id := MessageEvidenceID(session.ID, cursor)
			message := Message{Role: entry.role, Kind: entry.kind, Content: entry.content,
				Timestamp: when, ToolName: entry.toolName, EvidenceID: &id, SourceCursor: &cursor, SourcePath: &session.SourcePath}
			revision := MessageRevision(message)
			message.SourceRevision = &revision
			session.Messages = append(session.Messages, message)
			record := Record{ID: id, EvidenceID: &id, Kind: "message", Role: entry.role, Label: entry.kind,
				Content: entry.content, Timestamp: when, CallID: entry.callID, ToolName: entry.toolName,
				NativeTurnID: strPtr(eventTurn), NativeStepID: nil}
			if eventStep != "" {
				record.NativeStepID = &stepID
			}
			switch entry.kind {
			case "thinking":
				record.Kind, record.Collapsed = "reasoning", true
			case "tool_call":
				record.Kind, record.ToolInput = "tool_call", &entry.content
			case "tool_result":
				record.Kind, record.Collapsed = "tool_result", true
			default:
				if entry.role == "system" || entry.role == "developer" {
					record.Kind = entry.role
				}
			}
			if entry.toolName != nil {
				record.Label = *entry.toolName
			}
			if i == 0 {
				record.Timing = timing
				if role == "assistant" {
					record.Usage = dshUsage(data)
				}
			}
			session.Records = append(session.Records, record)
		}
	}
	return nil
}

func dshPosition(data map[string]any, name string) (string, error) {
	if data[name] == nil {
		return "", nil
	}
	if number, ok := dshNumber(data[name]); ok && number > 0 {
		return strconv.FormatInt(number, 10), nil
	}
	return "", errDshSource
}

func dshToolInput(value any) (string, bool) {
	if value == nil {
		return "", false
	}
	if text, ok := value.(string); ok {
		return text, true
	}
	data, err := json.Marshal(value)
	return string(data), err == nil
}

func dshMessageEntries(role string, message map[string]any, calls map[string]dshCall) ([]dshEntry, error) {
	blocks, ok := message["content"].([]any)
	if !ok {
		return nil, errDshSource
	}
	entries := []dshEntry{}
	var callID, name *string
	if role == "tool" {
		callID = dshText(message["toolCallId"])
		if callID == nil || len(*callID) > 512 {
			return nil, errDshSource
		}
		if call, ok := calls[*callID]; ok {
			name = &call.name
		}
	}
	for _, block := range blocks {
		fields, ok := block.(map[string]any)
		if !ok {
			return nil, errDshSource
		}
		switch fields["type"] {
		case "text", "reasoning":
			content, ok := fields["text"].(string)
			if !ok {
				return nil, errDshSource
			}
			kind := "text"
			if role == "tool" {
				kind = "tool_result"
			} else if fields["type"] == "reasoning" {
				kind = "thinking"
			}
			if content != "" || role == "tool" {
				entries = append(entries, dshEntry{role, kind, content, name, callID})
			}
		case "tool-call":
			id, tool := dshText(fields["id"]), dshText(fields["name"])
			input, ok := dshToolInput(fields["arguments"])
			if role != "assistant" || id == nil || len(*id) > 512 || tool == nil || !ok {
				return nil, errDshSource
			}
			if _, seen := calls[*id]; seen {
				return nil, errDshSource
			}
			calls[*id] = dshCall{*tool, input, nil}
			entries = append(entries, dshEntry{role, "tool_call", input, tool, id})
		case "tool-addition", "tool-removal":
			tool := dshText(fields["toolName"])
			if role != "developer" || tool == nil {
				return nil, errDshSource
			}
			if _, full := fields["tool"]; full {
				return nil, errDshSource
			}
			content, _ := json.Marshal(map[string]any{"type": fields["type"], "toolName": *tool})
			entries = append(entries, dshEntry{role, "text", string(content), nil, nil})
		default:
			return nil, errDshSource
		}
	}
	if role == "tool" {
		parts := make([]string, 0, len(entries))
		for _, item := range entries {
			parts = append(parts, item.content)
		}
		return []dshEntry{{role, "tool_result", strings.Join(parts, "\n"), name, callID}}, nil
	}
	return entries, nil
}

func dshUsage(data map[string]any) *Usage {
	raw := asMap(data["usage"])
	usage := &Usage{InputTokens: jsonCount(raw["inputTokens"]), OutputTokens: jsonCount(raw["outputTokens"]),
		CacheReadTokens: jsonCount(raw["cacheReadTokens"]), CacheWriteTokens: jsonCount(raw["cacheWriteTokens"])}
	if usage.empty() {
		return nil
	}
	return usage
}

func readDshTokenUsage(path, native string, collect func([]usageSample)) TokenUsage {
	empty := TokenUsage{Method: "deduplicated", Status: "unavailable"}
	dir, file := filepath.Base(filepath.Dir(path)), filepath.Base(path)
	name, valid := dshDirectoryName(native)
	if !valid || dir != name || (file != "session.v4.jsonl" && file != "session.v4.jsonl.zstd") {
		return empty
	}
	root, err := dshOpen(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		return empty
	}
	defer root.Close()
	summary, events, err := readDshLog(root, dshSource{path: filepath.Join(dir, file), version: 4, compressed: strings.HasSuffix(file, ".zstd")})
	if err != nil || summary.ID != MakeID("dsh", native) {
		return empty
	}

	var samples []usageSample
	var provider, model *string
	var updated *time.Time
	for _, event := range events {
		data := asMap(event["data"])
		switch event["type"] {
		case "session/end-seed":
			// A fork copies events from its parent up to the inherited marker.
			if data["inherited"] == true {
				samples, updated = nil, nil
			}
		case "request/header", "model/selection":
			config := data
			if event["type"] == "request/header" {
				config = asMap(asMap(data["header"])["config"])
			}
			if v := dshText(config["model"]); v != nil {
				model = v
			}
			if v := dshText(config["provider"]); v != nil {
				provider = v
			}
		case "assistant/message":
			if event["surfaceOp"] != "append" {
				continue
			}
			raw := asMap(data["usage"])
			s := usageSample{total: jsonCount(raw["totalTokens"]), at: dshTime(event["time"]), model: model, provider: provider}
			if u := dshUsage(data); u != nil {
				s.in, s.out, s.cacheRead, s.cacheWrite = u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens
				if s.total == nil && s.in != nil && s.out != nil {
					total := *s.in + *s.out
					for _, cache := range []*int64{s.cacheRead, s.cacheWrite} {
						if cache != nil {
							total += *cache
						}
					}
					s.total = &total
				}
			} else if s.total == nil {
				continue
			}
			updated = s.at
			samples = append(samples, s)
		}
	}
	if collect != nil {
		collect(samples)
	}
	u := summarizeTokenUsage("dsh", samples, nil, updated, false)
	u.Daily = dailyTokenUsage("dsh", samples)
	return u
}
