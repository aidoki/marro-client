package index

import (
	"strings"
	"testing"
)

func TestOverviewProjectionOnlyLiteralNames(t *testing.T) {
	for _, tc := range []struct{ name, body, command, skill string }{
		{"Skill", `{"skill":"office","args":"private"}`, "", "office"},
		{"functions.load_skill", `{"name":"review"}`, "", "review"},
		{"shell", `{"command":["/usr/bin/python3","private"]}`, "python3", ""},
		{"bash", `{"command":"\"C:\\Program Files\\Google Chrome.exe\" private"}`, "Google Chrome.exe", ""},
		{"bash", `{"command":"$expanded private"}`, "", ""},
		{"bash", `{"command":"TOKEN=private"}`, "", ""},
		{"bash", "bash", "", ""},
		{"bash", "[tool: bash]", "", ""},
		{"Read", `{"file_path":"C:\\skills\\design\\SKILL.md"}`, "", "design"},
		{"functions.exec_command", `{"cmd":"LANG=C /usr/bin/git add private"}`, "git", ""},
		{"read_file", `{"path":"/tmp/private/file"}`, "", ""},
		{"skill", `{"name":"../../private"}`, "", ""},
	} {
		command, skill := overviewNames("tool_call", "assistant", tc.name, tc.body)
		if command != tc.command || skill != tc.skill {
			t.Errorf("%s got %q %q, want %q %q", tc.name, command, skill, tc.command, tc.skill)
		}
	}
	const xmlSkill = "<skill>\n<name>office</name>\n<instructions>x < y</instructions>\n</skill>"
	for _, tc := range []struct{ kind, role, want string }{
		{"system", "", "system"}, {"developer", "", "system"}, {"context", "", "inject"}, {"request", "", "inject"},
		{"message", "assistant", "assistant"}, {"message", "user", "user"}, {"reasoning", "assistant", "reasoning"},
		{"tool_definition", "", "tools"}, {"tool_call", "assistant", "tool"}, {"tool_result", "tool", "tool"}, {"boundary", "user", ""},
	} {
		if got := overviewCategory(tc.kind, tc.role, ""); got != tc.want {
			t.Errorf("%s %s got %q, want %q", tc.kind, tc.role, got, tc.want)
		}
		_, skill := overviewNames(tc.kind, tc.role, "", xmlSkill)
		if (skill == "office") != (tc.want == "user" || tc.want == "inject") {
			t.Errorf("%s %s skill=%s", tc.kind, tc.role, skill)
		}
	}
}

func TestRecordOverviewSafeProjectionAndReplacement(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := t.Context()
	input, schema, call := `{"cmd":"git show private"}`, `{"name":"private"}`, "private-id"
	fact := ProjectOverview("tool_call", "exec_command", &input, &schema, &call)
	result := ProjectOverview("tool_result", "", nil, nil, &call)
	if fact.CallID == "" || strings.Contains(fact.CallID, "private") || result.CallID != fact.CallID || fact.ToolTokens != (len("exec_command")+len(input)+3)/4 || fact.SchemaTokens != (len(schema)+3)/4 {
		t.Fatalf("unexpected projection %+v", fact)
	}
	batch := IngestBatch{Sessions: []SessionRow{{SessionID: "s", HostID: "local", Agent: "codex"}}, Records: []RecordRow{{SessionID: "s", RecordID: "r", HostID: "local", Kind: "tool_call", Overview: fact}}}
	if err := store.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	var command string
	if err := store.DB().QueryRow("SELECT command FROM record_overview WHERE record_id='r'").Scan(&command); err != nil || command != "git" {
		t.Fatalf("saved command %q err %v", command, err)
	}
	batch.Records = nil
	batch.ReplaceSessionData = true
	if err := store.IngestBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.DB().QueryRow("SELECT count(*) FROM record_overview").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale projections %d err %v", n, err)
	}
}
