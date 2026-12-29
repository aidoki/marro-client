package adapters

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setupAgyFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	convID := "a9e3976f-049d-440f-912c-f4bc1fafb5cf"
	subID := "sub-1111-2222-3333-444444444444"

	// Create conversation_summaries.db
	dbPath := filepath.Join(root, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE conversation_summaries (
			conversation_id text PRIMARY KEY,
			title text NOT NULL DEFAULT "",
			preview text NOT NULL DEFAULT "",
			step_count integer NOT NULL DEFAULT 0,
			last_modified_time datetime NOT NULL,
			workspace_uris text NOT NULL,
			status text NOT NULL DEFAULT "",
			source text NOT NULL DEFAULT "",
			project_id text NOT NULL DEFAULT "",
			agent_name text NOT NULL DEFAULT "",
			parent_conversation_id text NOT NULL DEFAULT "",
			nesting_depth integer NOT NULL DEFAULT 0
		);
		INSERT INTO conversation_summaries (
			conversation_id, title, preview, step_count, last_modified_time,
			workspace_uris, agent_name, parent_conversation_id, nesting_depth
		) VALUES
			(?, 'Inspect project', 'Inspect project', 4, '2026-11-23 03:28:18.000000+00:00',
			 '["file:///workspace/demo"]', '', '', 0),
			(?, 'Subagent search', 'Subagent search', 2, '2026-11-23 03:29:00.000000+00:00',
			 '["file:///workspace/demo"]', 'research', ?, 1);
	`, convID, subID, convID)
	if err != nil {
		t.Fatal(err)
	}

	// Primary conversation transcript_full.jsonl
	logsDir := filepath.Join(root, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-23T03:24:01Z","content":"<USER_REQUEST>\nUnderstand this repository\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nNow\n</ADDITIONAL_METADATA>"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-23T03:24:02Z","model":"gemini-4-neon-high","input_tokens":1000,"cache_read_tokens":200,"output_tokens":50,"thinking":"Inspecting files first.","tool_calls":[{"name":"write_file","args":{"Path":"\"/workspace/demo/hello.txt\"","Content":"\"hi\""}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-23T03:24:03Z","content":"Wrote /workspace/demo/hello.txt"}
{"step_index":3,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-11-23T03:24:04Z","content":"Internal reminder"}
{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-23T03:24:05Z","model":"gemini-4-neon-high","input_tokens":500,"cache_read_tokens":1200,"output_tokens":150,"content":"Done writing hello.txt."}
`
	if err := os.WriteFile(filepath.Join(logsDir, "transcript_full.jsonl"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}

	// Subagent fallback transcript.jsonl (no transcript_full.jsonl)
	subLogsDir := filepath.Join(root, "brain", subID, ".system_generated", "logs")
	if err := os.MkdirAll(subLogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subTranscript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-23T03:28:30Z","content":"Search for adapters"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-23T03:28:35Z","model":"gemini-3-flash","input_tokens":300,"cache_read_tokens":0,"output_tokens":80,"content":"Found adapters."}
`
	if err := os.WriteFile(filepath.Join(subLogsDir, "transcript.jsonl"), []byte(subTranscript), 0o644); err != nil {
		t.Fatal(err)
	}

	return root, convID
}

func TestAgyListGetAndUsage(t *testing.T) {
	root, convID := setupAgyFixture(t)
	adapter := Agy{Root: root}

	summaries, err := adapter.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(summaries))
	}

	// Subagent is newer so appears first
	if summaries[0].Structure.Role() != "other-subagent" {
		t.Fatalf("expected subagent role, got %q", summaries[0].Structure.Role())
	}
	if summaries[0].Structure.ParentSessionID == nil || *summaries[0].Structure.ParentSessionID != "agy:"+convID {
		t.Fatalf("unexpected parent session id: %v", summaries[0].Structure.ParentSessionID)
	}

	primary := summaries[1]
	if primary.ID != "agy:"+convID || primary.Agent != "agy" {
		t.Fatalf("unexpected primary summary: %+v", primary)
	}
	if primary.Title != "Inspect project" {
		t.Fatalf("expected title from DB, got %q", primary.Title)
	}
	if primary.Cwd == nil || *primary.Cwd != filepath.FromSlash("/workspace/demo") {
		t.Fatalf("unexpected cwd: %v", primary.Cwd)
	}
	if primary.Model == nil || *primary.Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected model: %v", primary.Model)
	}
	if primary.Provider == nil || *primary.Provider != "google" {
		t.Fatalf("unexpected provider: %v", primary.Provider)
	}

	sess, err := adapter.Get(convID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if len(sess.Messages) != 4 {
		t.Fatalf("expected 4 messages (user, tool_use, tool_result, assistant), got %d", len(sess.Messages))
	}
	if sess.Messages[0].Content != "Understand this repository" {
		t.Fatalf("expected cleaned user content, got %q", sess.Messages[0].Content)
	}
	if len(sess.FileTouches) != 1 || sess.FileTouches[0].Path != "/workspace/demo/hello.txt" {
		t.Fatalf("unexpected file touches: %+v", sess.FileTouches)
	}

	// Verify call/result linking
	var callID, resultCallID string
	for _, rec := range sess.Records {
		if rec.Kind == "tool_call" && rec.CallID != nil {
			callID = *rec.CallID
		}
		if rec.Kind == "tool_result" && rec.CallID != nil {
			resultCallID = *rec.CallID
		}
	}
	if callID == "" || callID != resultCallID {
		t.Fatalf("expected linked tool call/result, got call=%q result=%q", callID, resultCallID)
	}

	// Verify token usage aggregation
	usage := ReadTokenUsage("agy", sess.SourcePath, convID)
	if usage.Status != "recorded" {
		t.Fatalf("expected recorded token usage, got %+v", usage)
	}
	if usage.InputTokens == nil || *usage.InputTokens != 1500 {
		t.Fatalf("expected 1500 input tokens, got %v", usage.InputTokens)
	}
	if usage.CacheReadTokens == nil || *usage.CacheReadTokens != 1400 {
		t.Fatalf("expected 1400 cache read tokens, got %v", usage.CacheReadTokens)
	}
	if usage.OutputTokens == nil || *usage.OutputTokens != 200 {
		t.Fatalf("expected 200 output tokens, got %v", usage.OutputTokens)
	}
	if usage.TotalTokens == nil || *usage.TotalTokens != 3100 {
		t.Fatalf("expected 3100 total tokens, got %v", usage.TotalTokens)
	}
	if usage.InputIncludesCache == nil || *usage.InputIncludesCache {
		t.Fatalf("expected InputIncludesCache=false, got %v", usage.InputIncludesCache)
	}

	// Verify ParseID accepts agy
	parsed, err := ParseID("agy:" + convID)
	if err != nil || parsed.Agent != "agy" || parsed.Native != convID {
		t.Fatalf("ParseID failed: %+v, %v", parsed, err)
	}

	// Missing session returns ErrNotFound
	if _, err := adapter.Get("nonexistent"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// Missing root returns empty list without error
	empty, err := (Agy{Root: filepath.Join(root, "does-not-exist")}).List()
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty list for missing root, got %v, %v", empty, err)
	}
}

func TestAgyRootsDiscoversT3CodeProviders(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("MARRO_AGY_HOME", "")
	t.Setenv("ANTIGRAVITY_HOME", "")

	acpA := filepath.Join(fakeHome, ".t3", "userdata", "providers", "antigravity", "aaa", "antigravity-acp")
	acpB := filepath.Join(fakeHome, ".t3", "userdata", "providers", "antigravity", "bbb", "antigravity-acp")
	other := filepath.Join(fakeHome, ".t3", "userdata", "providers", "antigravity", "ccc", "config")
	for _, dir := range []string{acpA, acpB, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	roots := (Agy{}).Roots()
	want := []string{
		filepath.Join(fakeHome, ".gemini", "antigravity-cli"),
		acpA,
		acpB,
	}
	if len(roots) != len(want) {
		t.Fatalf("got roots %v, want %v", roots, want)
	}
	for i := range want {
		if roots[i] != want[i] {
			t.Fatalf("roots[%d] = %q, want %q", i, roots[i], want[i])
		}
	}
}

func TestAgyUnwrapsT3CodePromptAndLoadsIncrementalMeta(t *testing.T) {
	root, convID := setupAgyFixture(t)
	dbPath := filepath.Join(root, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE conversation_summaries SET title = 'Review T3 code instructions session instructions' WHERE conversation_id = ?`, convID); err != nil {
		t.Fatal(err)
	}
	db.Close()

	wrapped := "<USER_REQUEST>\n<t3_code_instructions>\n## T3 Code interaction mode\n" +
		"long instructions...\n</t3_code_instructions>\n\n<user_request>\n修复时间线总结指向性\n\n[Attached image \"a.png\" is saved at: /tmp/a.png]\n</user_request><runtime_info>info</runtime_info>\n</USER_REQUEST>"
	if got := agyCleanUserContent(wrapped); got != "修复时间线总结指向性" {
		t.Fatalf("agyCleanUserContent = %q, want %q", got, "修复时间线总结指向性")
	}

	transcriptPath := filepath.Join(root, "brain", convID, ".system_generated", "logs", "transcript_full.jsonl")
	line := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-23T03:24:01Z","content":"<USER_REQUEST>\n<t3_code_instructions>\nrules\n</t3_code_instructions>\n\n<user_request>\n修复时间线总结指向性\n</user_request><runtime_info>x</runtime_info>\n</USER_REQUEST>"}`
	now := time.Now()
	sess, _, err := ParseSessionLinesWithState("agy", convID, transcriptPath, [][]byte{[]byte(line)}, 1, nil, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Cwd == nil || *sess.Cwd != filepath.FromSlash("/workspace/demo") {
		t.Fatalf("expected cwd from conversation_summaries.db, got %v", sess.Cwd)
	}
	if sess.Title != "修复时间线总结指向性" {
		t.Fatalf("expected unwrapped user title over noisy T3 title, got %q", sess.Title)
	}
}

func TestAgyHistoryMatchesOnlyVerifiedOuterRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	const body = "older <user_request>new</user_request>"
	if err := os.WriteFile(path, []byte(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-23T03:28:30Z","content":"<USER_REQUEST>`+body+`</USER_REQUEST>"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"new", body} {
		s, err := ReadMatchingTrajectory("agy", "a", path, func(id, b string) bool { return id == "agy:a:line:1:user:0" && b == expected })
		if err != nil || len(s.Records) != 1 || s.Records[0].Content != expected {
			t.Fatal("wrong representation", err)
		}
	}
}
