package adapters

import (
	"strings"
	"testing"

	"marro/core/internal/source"
)

func TestMappedFormat(t *testing.T) {
	rule := &source.Definition{Format: source.JSONL, Namespace: "example", Usage: "cumulative", Fields: map[string]string{"session_id": "session.id", "event_id": "rid", "timestamp": "ts", "role": "speaker", "text": "body", "input": "u.in", "output": "u.out"}}
	parse := func(events string) (*Session, []UsageFact, error) {
		lines, _, err := SplitCompleteJSONLLines([]byte(events+"\n"), false)
		if err != nil {
			t.Fatal(err)
		}
		return ParseMapped(rule, "x.log", lines)
	}
	const header = `{"session":{"id":"a"}}
`
	const a = `{"rid":"m0","ts":1795302200,"speaker":"user","body":"hello"}
{"rid":1,"ts":"2026-11-21T19:04:00Z","speaker":"assistant","body":"draft","u":{"in":4,"out":2}}
{"rid":1,"ts":"2026-11-21T19:04:00Z","speaker":"assistant","body":"final","u":{"in":4,"out":4}}
{"rid":2,"ts":1795302300000,"u":{"in":4,"out":4}}
{"rid":3,"ts":1795302300001,"u":{"in":5,"out":6}}`
	s, facts, err := parse(header + a)
	if err != nil || len(facts) != 2 || *facts[0].TotalTokens != 8 || *facts[1].TotalTokens != 3 || s.Title != "hello" || len(s.Records) != 2 || s.Messages[1].Content != "final" {
		t.Fatalf("rows=%+v facts=%+v %v", s, facts, err)
	}
	if facts[1].DedupKey != "id:3" || facts[1].Timestamp.UnixMilli() != 1795302300001 {
		t.Fatalf("%+v", facts[1])
	}
	for _, id := range []string{s.ID, MakeHostID(s.Agent, "box", "a")} {
		if got, err := ParseID(id); err != nil || got.Agent != "custom-example" || got.Native != "a" {
			t.Fatalf("%s %v", id, err)
		}
	}
	if _, err := ParseID("other:xyz"); err == nil {
		t.Fatal("arbitrary agent enabled")
	}
	for _, bad := range []string{a, header + `not JSON`, header + `{}`, header + a + "\n" + `{"session":{"id":"b"}}`,
		strings.Replace(header+a, `"out":6`, `"out":0`, 1),
		strings.Replace(header+a, `"out":6`, `"out":-1`, 1),
		strings.Replace(header+a, `"out":6`, `"out":0.5`, 1),
		strings.Replace(header+a, `"out":6`, `"out":null`, 1),
		strings.Replace(header+a, `"rid":"m0",`, "", 1),
		strings.Replace(header+a, `"id":"a"`, `"id":"host=other:abc"`, 1),
		strings.Replace(header+a, `"ts":1795302200`, `"ts":"?"`, 1),
	} {
		if _, _, err := parse(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	_, none, err := parse(header + `{"rid":"a","ts":1795302200,"speaker":"user","body":"no token data"}`)
	if err != nil || len(none) != 0 {
		t.Fatalf("missing usage: %+v, %v", none, err)
	}
	_, zero, err := parse(header + `{"rid":"a","ts":1795302200,"u":{"in":0,"out":0}}`)
	if err != nil || len(zero) != 1 || zero[0].TotalTokens == nil || *zero[0].TotalTokens != 0 {
		t.Fatalf("measured zero: %+v, %v", zero, err)
	}
}
