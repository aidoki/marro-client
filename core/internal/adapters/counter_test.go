package adapters

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodexBaselineForkAndLateCost(t *testing.T) {
	now := time.Now()
	first := `{"type":"session_meta","payload":{"model":"m","forked_from_id":"parent"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":90},"last_token_usage":{"total_tokens":10}}}}
`
	next := `{"type":"turn_context","payload":{"model":"next"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":110}}}}
`
	a, state, err := CodexUsage(strings.NewReader(first), "x", now, nil)
	if err != nil || state == nil {
		t.Fatal(err)
	}
	b, _, err := CodexUsage(strings.NewReader(next), "x", now, state)
	full, _ := RemoteUsage("codex", "x", []byte(first+next), now)
	if err != nil || len(full) != 2 || !reflect.DeepEqual(append(a, b...), full) {
		t.Fatal("fork mismatch", err)
	}
	_, state, err = CodexUsage(strings.NewReader(next), "x", now, nil)
	if err != nil {
		t.Fatal(err)
	}
	cost := `{"type":"token_usage_record","payload":{"thread_token_usage":{"total_tokens":120,"cost_usd":1.0}}}`
	if _, _, err = CodexUsage(strings.NewReader(cost), "x", now, state); !errors.Is(err, ErrReprice) {
		t.Fatal("late cumulative cost needs replay", err)
	}
	pending := `{"type":"token_usage_record","payload":{"response_id":"r","usage":{"total_tokens":3}}}`
	if _, state, err = CodexUsage(strings.NewReader(pending), "x", now, nil); err != nil || state != nil {
		t.Fatal("unsettled response cached", err)
	}
}
