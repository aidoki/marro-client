// Package providers runs the local agent CLIs used for briefings and reviews.
package providers

import (
	"context"
	"errors"
	"time"
)

type Provider struct {
	Model               string
	Timeout             time.Duration
	Command             *string
	executable          string
	agentEnvironment    []string
	piProviderExtension string
}

// Error is a provider failure with a stable llm.* code.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string { return e.Code }

func fail(code, detail string) *Error { return &Error{Code: code, Detail: detail} }

// ErrNotConfigured reports that no provider is available.
var ErrNotConfigured = fail("llm.not_configured", "")

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Completion is a finished model reply.
type Completion struct {
	Text        string
	Reasoning   string
	Model       string
	Usage       map[string]int
	ReportUsage *ReportUsage `json:"-"`
}

// Event is one streamed provider event.
type Event struct {
	Kind  string // lifecycle, reasoning_delta, text_delta, usage, complete
	Text  string
	Model string
	Usage map[string]int
}

func ctxError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fail("llm.timeout", "")
	}
	return fail("llm.cancelled", "")
}

func intUsage(v any) map[string]int {
	out := map[string]int{}
	m, _ := v.(map[string]any)
	for k, val := range m {
		if f, ok := val.(float64); ok && f == float64(int(f)) {
			out[k] = int(f)
		}
	}
	return out
}

func (p Provider) timeout() time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return 60 * time.Second
}

func (p Provider) Complete(ctx context.Context, msgs []Message) (Completion, error) {
	return p.streamAgent(ctx, msgs, func(Event) {})
}
