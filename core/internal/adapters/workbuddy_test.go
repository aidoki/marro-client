package adapters

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkBuddyCurrentAccountAndTranscript(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "workbuddy-desktop.info")
	writeAccount := func(uid string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"account": map[string]string{"uid": uid, "enterpriseId": ""},
			"auth":    map[string]string{"accessToken": "fixture-secret-do-not-read"},
		})
		if err := os.WriteFile(auth, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeAccount("owner")
	t.Setenv("MARRO_WORKBUDDY_HOME", dir)
	t.Setenv("MARRO_WORKBUDDY_AUTH_FILE", auth)
	db, err := sql.Open("sqlite", filepath.Join(dir, "workbuddy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT, user_id TEXT, title TEXT,
		custom_title TEXT, status TEXT, created_at, updated_at, model TEXT, deleted_at, transport TEXT);
		PRAGMA journal_mode=WAL;
		INSERT INTO sessions VALUES
		('owner', '/work/project', 'owner', 'Native title', 'Custom title', 'archived', 1760000000000, 1760000001000, 'model', NULL, 'local'),
		('other', '/work/project', 'other', 'Other account', NULL, 'Completed', 1760000000000, 1760000001000, NULL, NULL, 'local'),
		('cloud', '/work/project', 'owner', 'Cloud', NULL, 'Completed', 1760000000000, 1760000001000, NULL, NULL, 'remote'),
		('deleted', '/work/project', 'owner', 'Deleted', NULL, 'Completed', 1760000000000, 1760000001000, NULL, 1, 'local'),
		('legacy', '/work/project', NULL, 'Legacy', NULL, 'Completed', 1760000000000, 1760000001000, NULL, NULL, 'local');`); err != nil {
		t.Fatal(err)
	}
	w := WorkBuddy{}
	items, err := w.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "workbuddy:owner" || items[0].Title != "Custom title" ||
		items[0].Structure.Role() != "primary" || items[0].ProviderArchived == nil || !*items[0].ProviderArchived {
		t.Fatalf("unexpected WorkBuddy index projection: %#v", items)
	}
	if _, err := w.Get("owner"); !errors.Is(err, ErrWorkBuddySource) {
		t.Fatalf("indexed missing transcript: %v", err)
	}
	if _, err := w.Get("other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other-account transcript lookup: %v", err)
	}
	project := filepath.Join(dir, "user-owner-personal", "projects", "work-project")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(project, "owner.acp-session.json")
	if err := os.WriteFile(alias, []byte(`{"acpSessionId":"native-id"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	transcript := strings.Join([]string{
		`{"type":"message","id":"u0","role":"user","content":"first"}`,
		`{"type":"message","id":"a0","parentId":"u0","role":"assistant","content":"first answer"}`,
		`{"type":"message","id":"old","parentId":"a0","role":"user","content":"abandoned branch"}`,
		`{"type":"resend-fork-notice","id":"notice","parentId":"a0"}`,
		`{"type":"message","id":"u1","parentId":"old","role":"user","content":"<user_query>new question</user_query>","providerData":{"requestId":"request-2"}}`,
		`{"type":"function_call","id":"c","parentId":"u1","callId":"call","name":"read","arguments":{"path":"README.md","__codebuddyLocal":{"plaintext":"fixture-secret-do-not-read"}}}`,
		`{"type":"function_call_result","id":"r","parentId":"c","callId":"call","output":"partial"}`,
		`{"type":"function_call_result","id":"r","parentId":"c","callId":"call","output":"complete"}`,
		`{"type":"message","id":"g","parentId":"r","role":"user","content":"queued guidance","providerData":{"clientMeta":{"codebuddy.ai":{"queueOrigin":"steer"}}}}`,
		`{"type":"message","id":"a1","parentId":"g","role":"assistant","content":"final "}`,
		`{"type":"message","id":"a1","parentId":"g","role":"assistant","content":"answer"}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(project, "native-id.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := w.Get("owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 7 || session.Messages[2].Content != "new question" ||
		session.Messages[4].Content != "complete" || session.Messages[6].Content != "final answer" ||
		session.Records[5].Kind != "context" || session.Records[5].NativeTurnID == nil || *session.Records[5].NativeTurnID != "request-2" ||
		session.Records[3].CallID == nil || session.Records[4].CallID == nil || *session.Records[3].CallID != *session.Records[4].CallID {
		t.Fatalf("unexpected WorkBuddy replay")
	}
	raw, _ := json.Marshal(session)
	if strings.Contains(string(raw), "fixture-secret-do-not-read") || strings.Contains(string(raw), "abandoned branch") {
		t.Fatal("WorkBuddy projection included provider-private or inactive history")
	}
	if err := os.WriteFile(alias, []byte(`{"acpSessionId":"../outside"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Get("owner"); !errors.Is(err, ErrWorkBuddySource) {
		t.Fatalf("unsafe alias: %v", err)
	}
	writeAccount("other")
	if _, err := w.Get("owner"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("previous account still accessible: %v", err)
	}
	if err := os.WriteFile(auth+".logged-out", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.List(); !errors.Is(err, ErrWorkBuddySource) {
		t.Fatalf("logged-out index: %v", err)
	}
}
