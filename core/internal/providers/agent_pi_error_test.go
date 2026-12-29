package providers

import "testing"

func TestPiMessageFailureCategories(t *testing.T) {
	for status, code := range map[string]string{"401:": "llm.auth", "402": "llm.http", "429:": "llm.rate_limit", "504": "llm.timeout", "400": "llm.http", "network": "llm.connection"} {
		msg := map[string]any{"content": []any{}, "stopReason": "error", "errorMessage": status + " private response"}
		s := piStream{}
		for _, err := range []error{s.readMessage(msg, "message_end"), s.readUpdate(map[string]any{"assistantMessageEvent": map[string]any{"type": "error", "error": msg}})} {
			e, ok := err.(*Error)
			if !ok || e.Code != code || (e.Detail != "" && e.Detail != "402") {
				t.Fatalf("%s: %v", status, err)
			}
		}
	}
}
