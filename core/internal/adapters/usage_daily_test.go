package adapters

import (
	"os"
	"path/filepath"
	"testing"
)

func usageFixture(t *testing.T, records string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	if err := os.WriteFile(path, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodexDailyUsage(t *testing.T) {
	path := usageFixture(t, `{"timestamp":"2026-10-01T14:59:50Z","type":"token_usage_record","payload":{"response_id":"a","usage":{"input_tokens":30,"total_tokens":40}}}
{"timestamp":"2026-10-02T00:01:00+09:00","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"total_tokens":120}}}}
{"timestamp":"2026-10-03T03:00:00+08:00","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"total_tokens":120}}}}
{"timestamp":"2026-10-03T18:00:00Z","type":"token_usage_record","payload":{"response_id":"b","usage":{"input_tokens":15,"total_tokens":25},"thread_token_usage":{"input_tokens":115,"total_tokens":145}}}
{"timestamp":"2026-10-03T18:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"total_tokens":120}}}}
{"timestamp":"2026-10-03T18:00:10Z","type":"token_usage_record","payload":{"response_id":"b","usage":{"input_tokens":15,"total_tokens":25}}}
{"timestamp":"2026-10-04T23:55:00-07:00","type":"token_usage_record","payload":{"response_id":"c","usage":{"input_tokens":4,"total_tokens":5}}}`)
	u := ReadTokenUsage("codex", path, "s")
	for date, want := range map[string]int64{"2026-10-01": 40, "2026-10-02": 80, "2026-10-03": 25, "2026-10-04": 5} {
		day := u.Daily[date]
		if day.TotalTokens == nil || *day.TotalTokens != want {
			t.Fatalf("%s: got %+v, want %d tokens", date, day, want)
		}
	}
	if u.TotalTokens == nil || *u.TotalTokens != 150 {
		t.Fatalf("session total = %+v", u)
	}
}

func TestRevisedClaudeUsageAndUndatedRecords(t *testing.T) {
	path := usageFixture(t, `{"type":"assistant","timestamp":"2026-10-01T16:00:00Z","message":{"role":"assistant","id":"a","usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
{"type":"assistant","timestamp":"2026-10-01T16:00:01Z","message":{"role":"assistant","id":"a","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
{"type":"assistant","message":{"role":"assistant","id":"b","usage":{"input_tokens":20,"output_tokens":3,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`)
	u := ReadTokenUsage("claude", path, "s")
	day := u.Daily["2026-10-01"]
	if len(u.Daily) != 1 || day.TotalTokens == nil || *day.TotalTokens != 15 || u.TotalTokens == nil || *u.TotalTokens != 38 {
		t.Fatalf("incorrect dated usage: %+v", u)
	}
}

func TestPartialClaudeDailyCounters(t *testing.T) {
	path := usageFixture(t, `{"type":"assistant","timestamp":"2026-10-02T16:00:00Z","message":{"role":"assistant","id":"missing-cache","usage":{"input_tokens":20,"output_tokens":3}}}`)
	u := ReadTokenUsage("claude", path, "s")
	day := u.Daily["2026-10-02"]
	if u.Status != "partial" || u.TotalTokens != nil || day.TotalTokens != nil || day.InputTokens == nil || *day.InputTokens != 20 {
		t.Fatalf("missing native cache counters should preserve partial usage: %+v", u)
	}
}
