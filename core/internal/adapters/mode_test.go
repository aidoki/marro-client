package adapters

import (
	"strings"
	"testing"
	"time"
)

func TestCodexSpeedAtUsage(t *testing.T) {
	log := `{"type":"session_meta","payload":{"model_provider":"openai"}}
{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"s","thread_settings":{"service_tier":"priority","reasoning_effort":"persistent"}}}
{"type":"turn_context","payload":{"model":"gpt-6.3-astra"}}
{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"other","thread_settings":{"service_tier":"default"}}}
{"type":"token_usage_record","payload":{"thread_id":"s","response_id":"a","usage":{"input_tokens":10}}}
{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"default"}}}
{"type":"turn_context","payload":{"model":"gpt-6.2-sol","effort":"ultra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":15}}}}
{"type":"turn_context","payload":{"service_tier_for_turn":"ultrafast","effort":"high"}}
{"type":"token_usage_record","payload":{"response_id":"b","usage":{"input_tokens":3},"thread_token_usage":{"input_tokens":18}}}
{"type":"token_usage_record","payload":{"response_id":"c","usage":{"input_tokens":7,"service_tier":"default"},"thread_token_usage":{"input_tokens":25}}}
{"type":"turn_context","payload":{"effort":"high"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":28}}}}
{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"fast"}}}
{"type":"token_usage_record","payload":{"response_id":"d","usage":{"input_tokens":2},"thread_token_usage":{"input_tokens":30}}}
`
	want := []string{"fast", "standard", "ultrafast", "standard", "standard", "fast"}
	facts, base, err := CodexUsage(strings.NewReader(log), "s", time.Now(), nil)
	if err != nil || len(facts) != len(want) || base == nil {
		t.Fatalf("projection %+v, %v", facts, err)
	}
	for i, f := range facts {
		if f.Speed != want[i] || f.Persistent != (i == 0) {
			t.Fatalf("event %d: %+v", i, f)
		}
	}
	next, _, err := CodexUsage(strings.NewReader(`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":31}}}}`), "s", time.Now(), base)
	if err != nil || len(next) != 1 || next[0].Speed != "fast" || next[0].Persistent || *next[0].InputTokens != 1 {
		t.Fatalf("lost speed across append: %+v, %v", next, err)
	}
}

func TestClaudeSpeedIsPerMessage(t *testing.T) {
	log := `{"type":"assistant","message":{"id":"a","role":"assistant","usage":{"speed":"fast","service_tier":"standard","input_tokens":1}}}
{"type":"assistant","message":{"id":"b","role":"assistant","usage":{"speed":"standard","input_tokens":2}}}
{"type":"assistant","message":{"id":"c","role":"assistant","usage":{"service_tier":"priority","input_tokens":3}}}
`
	facts, err := RemoteUsage("claude", "s", []byte(log), time.Now())
	if err != nil || len(facts) != 3 || facts[0].Speed != "fast" || facts[1].Speed != "standard" || facts[2].Speed != "" {
		t.Fatalf("projection %+v, %v", facts, err)
	}
}
