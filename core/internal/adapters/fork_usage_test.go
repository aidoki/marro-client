package adapters

import "testing"

func TestCodexForkRemovesInheritedCounters(t *testing.T) {
	// Redacted rollout: the first checkpoint includes 6,123,904 tokens from the parent.
	path := usageFixture(t, `{"type":"session_meta","payload":{"id":"child","forked_from_id":"parent","history_base":{"thread_id":"parent","end_ordinal_exclusive":883},"timestamp":"2026-12-21T10:39:00.056Z"}}
{"type":"session_meta","payload":{"id":"parent","timestamp":"2026-12-20T12:00:00Z"}}
{"type":"event_msg","timestamp":"2026-12-20T13:00:00Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":60,"output_tokens":40,"total_tokens":100}}}}
{"type":"token_usage_record","timestamp":"2026-12-21T10:39:31.977Z","payload":{"thread_id":"child","response_id":"r1","usage":{"input_tokens":96478,"cached_input_tokens":7296,"output_tokens":113,"reasoning_output_tokens":0,"total_tokens":96591},"thread_token_usage":{"input_tokens":6192655,"cached_input_tokens":5947454,"output_tokens":27840,"reasoning_output_tokens":423,"total_tokens":6220495}}}
{"type":"event_msg","timestamp":"2026-12-21T10:39:32.158Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":6192655,"cached_input_tokens":5947454,"output_tokens":27840,"reasoning_output_tokens":423,"total_tokens":6220495},"last_token_usage":{"input_tokens":96478,"cached_input_tokens":7296,"output_tokens":113,"reasoning_output_tokens":0,"total_tokens":96591}}}}
{"type":"token_usage_record","timestamp":"2026-12-22T01:39:38.990Z","payload":{"thread_id":"child","response_id":"r2","usage":{"input_tokens":99000,"output_tokens":77,"total_tokens":99077},"thread_token_usage":{"input_tokens":6291655,"cached_input_tokens":5947454,"output_tokens":27917,"reasoning_output_tokens":423,"total_tokens":6319572}}}
`)
	u := ReadTokenUsage("codex", path, "child")
	if u.TotalTokens == nil || *u.TotalTokens != 195668 || len(u.Daily) != 2 || *u.CacheReadTokens != 7296 || *u.ReasoningTokens != 0 {
		t.Fatalf("fork totals: %+v", u)
	}
	groups := ReadPricedUsage("codex", path, "child")
	if len(groups) != 2 || *groups[0].TotalTokens != 96591 || *groups[1].TotalTokens != 99077 {
		t.Fatalf("priced groups: %+v", groups)
	}
}

func TestCodexEventForkAndIndependentChild(t *testing.T) {
	for _, tc := range []struct {
		meta string
		want int64
	}{
		{`"forked_from_id":"parent"`, 15},
		{`"parent_thread_id":"parent"`, 115},
	} {
		path := usageFixture(t, `{"type":"session_meta","payload":{"id":"child",`+tc.meta+`}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":110,"total_tokens":110},"last_token_usage":{"input_tokens":10,"total_tokens":10}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":115,"total_tokens":115},"last_token_usage":{"input_tokens":5,"total_tokens":5}}}}`)
		u := ReadTokenUsage("codex", path, "child")
		if u.TotalTokens == nil || *u.TotalTokens != tc.want {
			t.Errorf("%s: want %d, got %v", tc.meta, tc.want, *u.TotalTokens)
		}
	}
}

func TestPiAndClaudeForkCopies(t *testing.T) {
	pi := usageFixture(t, `{"type":"session","timestamp":"2026-12-22T09:00:00Z","parentSession":"/tmp/2026-12-21_abc.jsonl"}
{"type":"message","id":"old","timestamp":"2026-12-21T21:00:00Z","message":{"role":"assistant","usage":{"input":80,"totalTokens":80}}}
{"type":"message","id":"new","timestamp":"2026-12-22T09:01:00Z","message":{"role":"assistant","usage":{"input":4,"totalTokens":4}}}
{"type":"branch_summary","id":"s","timestamp":"2026-12-22T09:02:00Z","usage":{"input":2,"totalTokens":2}}
`)
	u := ReadTokenUsage("pi", pi, "child")
	if u.TotalTokens == nil || *u.TotalTokens != 6 {
		t.Fatalf("Pi inherited usage %+v", u)
	}
	claude := usageFixture(t, `{"type":"assistant","sessionId":"parent","message":{"role":"assistant","id":"old","usage":{"input_tokens":80,"output_tokens":10}}}
{"type":"user","sessionId":"child","forkedFrom":{"sessionId":"parent"}}
{"type":"assistant","sessionId":"child","message":{"role":"assistant","id":"new","usage":{"input_tokens":4,"output_tokens":1}}}
`)
	u = ReadTokenUsage("claude", claude, "child")
	if u.InputTokens == nil || *u.InputTokens != 4 {
		t.Fatalf("Claude inherited usage %+v", u)
	}
}
