package ipc

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"marro/core/internal/briefing"
)

func TestBriefingPromptRoutes(t *testing.T) {
	g := &briefing.Generator{SchedulePath: filepath.Join(t.TempDir(), "brief-schedule.json")}
	h := NewServer(nil, nil, g, nil, nil).Handler()
	send := func(method, kind, body string, status int) briefing.Prompt {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/v1/briefing-prompts/"+kind, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s got %d: %s", method, kind, w.Code, w.Body)
		}
		var p briefing.Prompt
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	before := send("GET", "weekly", "", 200)
	if before.DefaultText == "" || before.Text != before.DefaultText || before.Suffix == "" || before.Prefix == "" {
		t.Fatal(before)
	}
	send("PUT", "weekly", "{\"text\":\"我的周报\"}", 204)
	send("PUT", "weekly", "{\"text\":\"  \"}", 400)
	send("PUT", "custom", "{\"text\":\"bad\"}", 400)
	if p := send("GET", "weekly", "", 200); p.Text != "我的周报" || p.DefaultText != before.DefaultText {
		t.Fatal(p)
	}
	b, _ := json.Marshal(before)
	send("PUT", "weekly", string(b), 204)
	if p := send("GET", "weekly", "", 200); p != before {
		t.Fatal(p)
	}
}
