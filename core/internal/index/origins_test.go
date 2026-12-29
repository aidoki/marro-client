package index

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTriggerEvidence(t *testing.T) {
	for _, c := range []struct {
		agent, title, want string
		prompts            []string
	}{
		{"codex", "", "delegated", []string{"# AGENTS.md instructions", "<environment_context>", "[Orca: other chats <<<old>>> You are working inside Orca, a multi-agent IDE. You are a dispatched worker."}},
		{"codex", "", "scheduled", []string{"[Orca: other chats <<<old>>> Look around and prepare a suggestions list"}},
		{"codex", "", "unknown", []string{"[Orca: other chats <<<Look around suggestions list>>> 一个请求"}},
		{"codex", "", "scheduled", []string{"Automation: cleanup\nAutomation ID: cleanup"}},
		{"pi", "每日巡检 run 12", "scheduled", []string{"heartbeat"}},
		{"pi", "每日巡检 run 12", "unknown", []string{"查看上一次的结果"}},
		{"pi", "", "system", []string{"Marro 工作阶段归纳任务。只输出 JSON 对象"}},
		{"claude", "", "system", []string{"Health check. Reply with one word only: PONG, then 101"}},
		{"opencode", "", "system", []string{"You are a memory extractor for a personal AI design assistant"}},
		{"opencode", "", "forwarded", []string{"Instructions (read first). Design workflow, do not use tools."}},
		{"claude", "", "unknown", []string{"hi", "hello", "<system-reminder> hi"}},
		{"codex", "", "user", []string{"[Image #1] 这里的按钮太小了"}},
		{"codex", "", "user", []string{"整理笔记", "<send_user_message_question_reply>"}},
		{"pi", "", "user", []string{"整理笔记", "请补一段结论"}},
		{"pi", "", "unknown", []string{"整理笔记", "整理笔记"}},
	} {
		if got := promptTrigger(c.agent, c.title, c.prompts); got != c.want {
			t.Errorf("%s %v got %s want %s", c.agent, c.prompts, got, c.want)
		}
	}
}

func TestRecurringSlotPreservesManualRunAndBranch(t *testing.T) {
	start := time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local)
	rows := make([]SessionListing, 7)
	for i := range rows {
		rows[i] = SessionListing{Started: start.AddDate(0, 0, i).UnixMilli(), Host: "local", Project: "/repo", Agent: "opencode", Title: "Morning headlines", Trigger: "unknown"}
	}
	rows[3].Started += 60000
	rows[4].Parent = "fork"
	rows[5].Host = "remote"
	rows[6].Trigger = "user"
	markRecurring(rows[:2])
	if rows[0].Trigger != "unknown" {
		t.Fatal("two occurrences are insufficient")
	}
	markRecurring(rows)
	for i, r := range rows {
		if (r.Trigger == "scheduled") != (i < 3) {
			t.Errorf("row %d: %+v", i, r)
		}
	}
}

func TestOriginMigrationAndAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB().Exec(`ALTER TABLE sessions DROP COLUMN session_role;
      ALTER TABLE sessions DROP COLUMN trigger_source;
      INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at,is_subagent,parent_session_id) VALUES
      ('a','local','pi','a','GPU 空闲 5 小时巡检 run 123',1,2,0,NULL),
      ('b','local','codex','b','fork',1,2,0,'p'),
      ('c','ssh','codex','c','task',1,2,1,'p');
      INSERT INTO records(record_id,session_id,host_id,seq,kind,role,content) VALUES ('1','b','local',1,'message','user','Look around suggestions list');
      INSERT INTO usage_events(usage_event_id,session_id,host_id,agent,ts,date_local,total_tokens) VALUES('u','a','local','pi',1,'2026-12-23',321)`)
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err := s.RestoreRoles(ctx, map[string]string{"b": "primary", "c": "spawned-subagent"}); err != nil {
		t.Fatal(err)
	}
	if err := s.IngestBatch(ctx, IngestBatch{Sessions: []SessionRow{{SessionID: "c", HostID: "ssh", Agent: "codex", NativeID: "c", Role: "unknown"}}}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.SessionLibrary(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("library: %+v %v", rows, err)
	}
	if rows[0].Role != "primary" || rows[0].Trigger != "scheduled" || *rows[0].Days[0].Tokens != 321 ||
		rows[1].Role != "primary" || rows[1].Trigger != "unknown" || rows[2].Role != "spawned-subagent" || rows[2].Trigger != "delegated" {
		t.Fatal(rows)
	}
	if err := migrateSessionOrigins(s.db); err != nil {
		t.Fatal(err)
	}
	if row, err := s.GetSession(ctx, "c"); err != nil || row.Role != "spawned-subagent" {
		t.Fatalf("repeat migration %+v %v", row, err)
	}
}
