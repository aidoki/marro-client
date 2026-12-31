// Package adapters reads provider-owned Agent session data into a normalized,
// provider-neutral model. Readers never modify provider files; mutation is
// limited to the explicit lifecycle helpers.
package adapters

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

// ErrNotFound reports a session that does not exist on this machine.
var ErrNotFound = errors.New("session not found")

// ErrInvalidID reports a malformed session id.
var ErrInvalidID = errors.New("invalid session id")

// ErrRemote reports a host-qualified id; remote sources are not served here.
var ErrRemote = errors.New("remote sessions are not supported")

// Agents with session adapters, plus Marro-owned sessions.
var idAgents = `(claude|codex|opencode|pi|workbuddy|dsh|agy|marro|custom-[a-z0-9][a-z0-9._-]{0,63})`

var (
	idPattern     = regexp.MustCompile(`^` + idAgents + `:[A-Za-z0-9_\-:.]+$`)
	hostIDPattern = regexp.MustCompile(`^` + idAgents + `:host=([A-Za-z0-9_.\-]+):[A-Za-z0-9_\-:.]+$`)
)

// ID is a parsed canonical session id.
type ID struct {
	Agent  string
	Host   string
	Native string
}

// ParseID splits "<agent>:<native>" or "<agent>:host=<host>:<native>".
func ParseID(id string) (ID, error) {
	if m := hostIDPattern.FindStringSubmatch(id); m != nil {
		native := strings.SplitN(id, ":host="+m[2]+":", 2)[1]
		return ID{Agent: m[1], Host: m[2], Native: native}, nil
	}
	if m := idPattern.FindStringSubmatch(id); m != nil {
		return ID{Agent: m[1], Native: id[len(m[1])+1:]}, nil
	}
	return ID{}, ErrInvalidID
}

// MakeID returns the canonical local session id.
func MakeID(agent, native string) string { return agent + ":" + native }

// Usage is provider-recorded token facts for one record; nil means unknown.
type Usage struct {
	InputTokens      *int64 `json:"input_tokens"`
	OutputTokens     *int64 `json:"output_tokens"`
	CacheReadTokens  *int64 `json:"cache_read_tokens"`
	CacheWriteTokens *int64 `json:"cache_write_tokens"`
	ReasoningTokens  *int64 `json:"reasoning_tokens"`
}

func (u *Usage) empty() bool {
	return u.InputTokens == nil && u.OutputTokens == nil && u.CacheReadTokens == nil &&
		u.CacheWriteTokens == nil && u.ReasoningTokens == nil
}

// Timing is the exact endpoints of one provider operation.
type Timing struct {
	OperationID  string     `json:"operation_id"`
	Scope        string     `json:"scope"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  time.Time  `json:"completed_at"`
	FirstTokenAt *time.Time `json:"first_token_at"`
}

// Record is one whitelisted trajectory fact in source order.
type Record struct {
	ID           string
	Kind         string // message, reasoning, tool_call, tool_result, system, developer, context, request, error, boundary
	Role         string
	Label        string
	Content      string
	Timestamp    *time.Time
	Timing       *Timing
	Usage        *Usage
	ActivityID   *string
	ToolName     *string
	ToolInput    *string
	ToolSchema   *string
	EvidenceID   *string
	NativeTurnID *string
	NativeStepID *string
	CallID       *string
	ParentCallID *string
	Collapsed    bool

	// ConversationRole overrides visibility: "internal" hides the record from
	// the conversation projection.
	ConversationRole string
}

// Message is one displayed transcript entry.
type Message struct {
	Role           string            `json:"role"`
	Content        string            `json:"content"`
	Timestamp      *time.Time        `json:"timestamp"`
	Kind           string            `json:"kind"`
	ToolName       *string           `json:"tool_name"`
	EvidenceID     *string           `json:"evidence_id"`
	SourceRevision *string           `json:"source_revision"`
	SourcePath     *string           `json:"source_path"`
	SourceCursor   *string           `json:"source_cursor"`
	TurnMetadata   map[string]string `json:"turn_metadata"`
}

// FileTouch is a file reference derived from session tool use.
type FileTouch struct {
	SessionID    string     `json:"session_id"`
	EvidenceID   string     `json:"evidence_id"`
	CallID       string     `json:"call_id,omitempty"`
	Path         string     `json:"path"`
	OldPath      *string    `json:"old_path"`
	ChangeKind   string     `json:"change_kind"`
	Confidence   string     `json:"confidence"`
	SourcePath   *string    `json:"source_path"`
	SourceCursor *string    `json:"source_cursor"`
	Timestamp    *time.Time `json:"timestamp"`
}

// Edge is a relationship between sessions.
type Edge struct {
	EvidenceID    string     `json:"evidence_id"`
	FromSessionID string     `json:"from_session_id"`
	ToSessionID   string     `json:"to_session_id"`
	EdgeType      string     `json:"edge_type"`
	Confidence    string     `json:"confidence"`
	SourcePath    *string    `json:"source_path"`
	SourceCursor  *string    `json:"source_cursor"`
	Timestamp     *time.Time `json:"timestamp"`
}

// Structure is provider evidence used to classify the session role.
type Structure struct {
	ParentSessionID *string
	IsSubagent      *bool
	SpawnMechanism  string // thread_spawn, other
	ProviderSubtype string
}

// Role classifies a session from structural evidence.
func (s Structure) Role() string {
	switch {
	case s.SpawnMechanism == "thread_spawn":
		return "spawned-subagent"
	case (s.IsSubagent != nil && *s.IsSubagent) || s.SpawnMechanism == "other":
		return "other-subagent"
	case s.IsSubagent != nil:
		return "primary"
	}
	return "unknown"
}

// Summary is list-view metadata for one session.
type Summary struct {
	ID               string
	Agent            string
	Title            string
	Cwd              *string
	StartedAt        time.Time
	UpdatedAt        time.Time
	MessageCount     *int
	Provider         *string
	Model            *string
	GitBranch        *string
	ProviderArchived *bool
	Structure        Structure
	// SourcePath is the provider file backing the session, when file-based.
	SourcePath string
}

// Session is a full transcript.
type Session struct {
	Summary
	Messages    []Message
	Records     []Record
	FileTouches []FileTouch
	Edges       []Edge
	Metadata    map[string]any
	Malformed   int
}

// DefaultTitle is used when no title can be derived.
const DefaultTitle = "(untitled session)"

// MessageEvidenceID returns the stable evidence id of a message.
func MessageEvidenceID(sessionID, cursor string) string {
	return sessionID + ":message:" + cursor
}

// MessageRevision binds a message identity to its normalized body.
func MessageRevision(m Message) string {
	payload := map[string]any{
		"role": m.Role, "content": m.Content, "kind": m.Kind,
		"tool_name": m.ToolName, "evidence_id": m.EvidenceID, "timestamp": nil,
	}
	if m.Timestamp != nil {
		payload["timestamp"] = FormatTime(*m.Timestamp)
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FormatTime renders RFC 3339 with microseconds when present, like the
// reference implementation's ISO output.
func FormatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.999999Z07:00")
}

// ParseTime preserves the recorded offset so daily reports use the source calendar.
func ParseTime(v any) *time.Time {
	s, ok := v.(string)
	if !ok || s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// boundedString returns the first non-empty string value of keys up to 512 bytes.
func boundedString(m map[string]any, keys ...string) *string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && s != "" && len(s) <= 512 {
			return &s
		}
	}
	return nil
}

func trimmedBoundedString(m map[string]any, keys ...string) *string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok {
			s = strings.TrimSpace(s)
			if s != "" && len(s) <= 512 {
				return &s
			}
		}
	}
	return nil
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// toolInput serializes the selected call input only.
func toolInput(v any) *string {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return &t
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	s := string(data)
	return &s
}

func firstLineTitle(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if r := []rune(line); len(r) > 80 {
		line = string(r[:80])
	}
	return strings.TrimSpace(line)
}

// jsonCount returns a non-negative integer token count from a JSON number.
func jsonCount(v any) *int64 {
	f, ok := v.(float64)
	if !ok || f < 0 || f != float64(int64(f)) || f > 9007199254740991 {
		return nil
	}
	n := int64(f)
	return &n
}

func shortDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}
