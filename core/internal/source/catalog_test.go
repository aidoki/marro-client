package source

import (
	"os"
	"strings"
	"testing"
)

func TestDocumentedCatalog(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/examples/session-sources.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(raw, "/home/test")
	if err != nil || len(c.Sources) != 1 {
		t.Fatalf("parse example: %v", err)
	}
	d := c.Sources[0]
	if d.Agent() != "custom-meteor" || d.Revision() == "" || d.Match != "*.events.ndjson" {
		t.Fatalf("%+v", d)
	}
	for before, after := range map[string]string{"Meteor": "Other", "~/.meteor/history": "/mount/traces", "meteor.events": "other.logs", "metrics.all": "metrics.total"} {
		next, err := Parse([]byte(strings.Replace(string(raw), before, after, 1)), "/home/test")
		if err != nil {
			t.Fatal(err)
		}
		if (next.Sources[0].Revision() != d.Revision()) != (before == "metrics.all") {
			t.Fatalf("unexpected parser revision on %q", before)
		}
	}
	for _, s := range Builtin.Sources {
		if s.Revision() != "" {
			t.Fatalf("legacy reader would replay on upgrade: %s", s.ID)
		}
	}
}

func TestRejectUnsafeOrAmbiguousRules(t *testing.T) {
	const valid = `{"schema":1,"sources":[{"id":"sample","client":"Sample","format":"jsonl.v1","namespace":"demo","match":"*.log","roots":["~/telemetry"],"usage":"event","fields":{"session_id":"sid","event_id":"eid","timestamp":"time","total":"meter.total"}}]}`
	for _, change := range [][2]string{
		{`"schema":1`, `"schema":2`}, {`"sample"`, `"codex.sessions"`}, {`"sample"`, `"x/../abc"`},
		{`"client"`, `"command":"sh","client"`}, {`"client"`, `"sql":"SELECT 1","client"`},
		{`"client"`, `"host_id":"../remote","client"`}, {`"namespace":"demo"`, `"namespace":"host=x"`},
		{"jsonl.v1", "native.v2"}, {"jsonl.v1", "codex.orca.v1"}, {"jsonl.v1", "pi.v1"},
		{"*.log", "*/sub.log"}, {"*.log", "*.json"}, {"*.log", "$(date).log"}, {"meter.total", "$..sum()"},
		{`"total"`, `"unknown"`}, {`"event"`, `"merge"`}, {`"eid"`, `""`},
		{"~/telemetry", "~"}, {"~/telemetry", "/"}, {"~/telemetry", "/home/test"}, {"~/telemetry", "/home"},
		{"~/telemetry", "~/../tmp"}, {"~/telemetry", "../logs"}, {"~/telemetry", "~/bad\\npath"},
		{`"~/telemetry"`, `"~/telemetry","/home/test/telemetry/wip"`},
	} {
		bad := strings.Replace(valid, change[0], change[1], 1)
		if _, err := Parse([]byte(bad), "/home/test"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{valid + valid, strings.Repeat(" ", MaxBytes) + valid, `{"schema":1}`} {
		if _, err := Parse([]byte(bad), "/home/test"); err == nil {
			t.Fatal("accepted invalid document")
		}
	}
}

func TestSourcesAreHostScoped(t *testing.T) {
	c, err := Parse([]byte(`{"schema":1,"sources":[{"id":"a","client":"A","format":"pi.v1","roots":["~/logs"]},{"id":"b","client":"B","format":"pi.v1","roots":["~/logs"],"host_id":"box"}]}`), "/home/test")
	if err != nil || len(c.Sources) != 2 || c.Sources[0].Agent() != "pi" || c.Sources[1].Agent() != "pi" {
		t.Fatalf("%+v %v", c, err)
	}
	local := Catalog{Sources: c.Sources[:1]}
	remote := Catalog{Sources: []Definition{c.Sources[1]}}
	remote.Sources[0].Client = "Updated"
	if c.ChangedRemoteRoots(&local) != 1 || c.ChangedRemoteRoots(&remote) != 0 || local.ChangedRemoteRoots(&c) != 0 {
		t.Fatal("only new remote folders or parsers should trigger an SSH poll")
	}
}
