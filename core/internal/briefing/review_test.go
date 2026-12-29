package briefing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

func seedReview(t *testing.T, g *Generator, id, root string, base int64, records ...index.RecordRow) {
	t.Helper()
	for i := range records {
		r := &records[i]
		ts := base + int64(i)*1000
		r.TS = &ts
		r.Seq = i
		r.SessionID = id
		r.HostID = "local"
		r.RecordID = fmt.Sprintf("%s-%d", id, i)
	}
	err := g.store.IngestBatch(t.Context(), index.IngestBatch{
		Sessions: []index.SessionRow{{SessionID: id, HostID: "local", NativeID: id, Agent: "pi", RepoRoot: root, Cwd: root, Title: "[Orca: wrapper]", StartedAt: base, UpdatedAt: *records[len(records)-1].TS}}, Records: records})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.timeline.RebuildTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func request(s string) index.RecordRow {
	return index.RecordRow{Kind: "message", Role: "user", Content: s}
}
func result(s string) index.RecordRow {
	return index.RecordRow{Kind: "tool_result", Role: "tool", Content: s}
}

func TestReviewNoiseAndBoundaries(t *testing.T) {
	g, _ := scheduledGenerator(t)
	base := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "mixed", "/repo", base,
		request("Health check. Reply PONG"), result("PONG"),
		request("[Orca: wrapper]\n[Image #1] 修复解析器"), index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "Edit", FilePath: "/repo/main.go"},
		result("1 passed"), request("修改缓存"), index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "write_file"}, result("1 failed"))
	seedReview(t, g, "routine", "/other", base, request("<<<\nOrca: ·「GPU 空闲 5 小时巡检 run 307」 35m ago last reply: ok"), result("1 passed"))
	seedReview(t, g, "probe", "/other", base, request("GPU 空闲 5 小时巡检 run 12"), index.RecordRow{Kind: "error", Role: "tool", Content: "unreachable"})
	seedReview(t, g, "retry", "/repo", base+time.Hour.Milliseconds(), request("修复解析器"), result("2 passed"))
	seedReview(t, g, "cancel", "/repo", base, request("尝试导出"), result("the user cancelled"))
	seedReview(t, g, "secret", "/hidden", base, request("其他项目"), result("3 passed"))
	r, err := g.Review(t.Context(), base, base+7200000, index.SessionFilter{Paths: []index.SessionDirectory{{Path: "/hidden"}}}, false, false, at(21, 12, 0))
	if err != nil || len(r.Folded) != 3 || len(r.Phases) != 4 {
		t.Fatalf("%+v %v", r, err)
	}
	if r.Phases[0].Title != "修复解析器" || r.Phases[0].Status != "verified" || r.Phases[1].Title != "修改缓存" || r.Phases[1].Status != "blocked" || r.Phases[2].Status != "verified" || r.Phases[3].Status != "blocked" {
		t.Fatalf("%+v", r.Phases)
	}
}

func TestReviewBatchCacheAndBriefReuse(t *testing.T) {
	g, home := scheduledGenerator(t)
	ctx := t.Context()
	now := at(21, 10, 0)
	start := now.UnixMilli()
	seedReview(t, g, "test-one", "/private-root", start, request("修复解析 api_key=secret-value"), result("1 failed"))
	seedReview(t, g, "test-two", "/private-root", start+4000, request("重新验证 /private-root/filename"), result("1 passed"))
	// Use the existing offline provider fixture with a deterministic JSON reply.
	path := filepath.Join(home, "pi")
	script, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := json.Marshal(`{"0":[{"IDs":[0,1],"Title":"修复解析","Summary":"重试后测试通过"}]}`)
	if err = os.WriteFile(path, []byte(strings.Replace(string(script), `"fake summary"`, string(answer), 1)), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(at time.Time, post bool) Review {
		r, err := g.Review(ctx, start, start+3600000, index.SessionFilter{}, post, true, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run(now.Add(10*time.Minute), true); r.Waiting != 1 || r.Pending != 0 {
		t.Fatal(r)
	}
	if r := run(now.Add(time.Hour), false); r.Pending != 1 {
		t.Fatal(r)
	}
	if _, err = os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
		t.Fatal("premature CLI call")
	}
	for range 2 {
		r := run(now.Add(time.Hour), true)
		if len(r.Phases) != 1 || !r.Phases[0].AI || r.Phases[0].Status != "verified" || r.Pending != 0 || len(r.Phases[0].Steps) != 2 {
			t.Fatal(r)
		}
	}
	topics, err := g.reviewTopics(ctx, start, start+3600000, nil)
	if err != nil || len(topics) != 1 || !strings.Contains(topics[0].Title, "重试后测试通过") || len(topics[0].ActivityIDs) != 2 {
		t.Fatalf("%+v %v", topics, err)
	}
	data, err := os.ReadFile(filepath.Join(home, "prompts"))
	if err != nil || strings.Count(string(data), "Marro 工作阶段") != 1 || strings.Contains(string(data), "private-root") || strings.Contains(string(data), "secret-value") || strings.Contains(string(data), "test-one") {
		t.Fatalf("%s %v", data, err)
	}
	// A late correction changes the fingerprint without altering the clock.
	if _, err = g.store.DB().Exec("UPDATE records SET content='2 failed' WHERE record_id='test-two-1'"); err != nil {
		t.Fatal(err)
	}
	if r := run(now.Add(time.Hour), false); r.Pending != 1 || r.Phases[0].AI || r.Phases[0].Status != "blocked" {
		t.Fatal(r)
	}
}

func TestReviewFailureDoesNotLoop(t *testing.T) {
	g, home := scheduledGenerator(t)
	now := at(21, 11, 0)
	start := now.Add(-time.Hour).UnixMilli()
	seedReview(t, g, "one", "/repo", start, request("处理任务"), result("1 failed"))
	for _, automatic := range []bool{true, true, false} {
		r, err := g.Review(t.Context(), start, now.UnixMilli(), index.SessionFilter{}, true, automatic, now)
		if err != nil || !r.Failed || r.Phases[0].AI || r.Phases[0].Status != "blocked" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(home, "prompts"))
	if strings.Count(string(data), "Marro 工作阶段") != 2 {
		t.Fatal("unexpected retry count")
	}
	for _, ids := range [][]int{{}, {0}, {1, 1}, {0, 2}, {-1, 1}} {
		if validNotes([]annotation{{IDs: ids, Title: "Test", Summary: "Test"}}, 2) {
			t.Fatal(ids)
		}
	}
}

func TestReviewDayAndProjectIsolation(t *testing.T) {
	midnight := time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local).UnixMilli()
	var steps []timeline.ReviewStep
	for _, s := range []struct {
		offset int64
		root   string
	}{{-10, "/repo"}, {0, "/repo"}, {1, "/another/repo"}} {
		steps = append(steps, timeline.ReviewStep{Root: s.root, Start: midnight + s.offset, End: midnight + s.offset, Intent: "同一个问题"})
	}
	if len(segments(steps)) != 3 {
		t.Fatal("different calendars or roots merged")
	}
}

func TestCoverageDistinguishesInFlightSyncFromOffline(t *testing.T) {
	g, _ := scheduledGenerator(t)
	for _, status := range []string{"syncing", "offline", "error", "ok"} {
		if err := g.store.UpsertHost(t.Context(), index.Host{HostID: "remote", Label: "Remote", Enabled: true, Kind: "ssh", Status: status}); err != nil {
			t.Fatal(err)
		}
		if err := g.store.SetHostStatus(t.Context(), "remote", status, "", nil); err != nil {
			t.Fatal(err)
		}
		b, err := g.Generate(t.Context(), "morning", 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		var c Coverage
		if json.Unmarshal([]byte(b.CoverageJSON), &c) != nil || (len(c.OfflineHosts) > 0) != (status == "offline") || strings.Contains(b.Markdown, "离线") != (status == "offline") {
			t.Fatal(status, b.Markdown)
		}
	}
}

func TestBriefingProbeNeedsAvailablePiModel(t *testing.T) {
	_, home := scheduledGenerator(t)
	path := filepath.Join(home, "pi")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".pi", "agent")
	if err = os.MkdirAll(filepath.Join(dir, "extensions"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"extensions/pi-custom-provider.ts": "// test",
		"settings.json":                    `{"defaultProvider":"custom","defaultModel":"test"}`,
		"custom_providers.json":            `{"providers":[{"id":"cache-id","prefix":"custom"}]}`,
	} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		models string
		want   int
	}{{"[]", 0}, {`[{"provider":"custom","id":"test"}]`, 1}} {
		probe := `case "$*" in
 *"rpc"*"--no-tools --no-extensions"*"-e $HOME/.pi/agent/extensions/pi-custom-provider.ts"*)
 echo '{"type":"response","command":"get_state","success":true,"data":{"model":{"provider":"custom","id":"test"}}}'
 echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":` + tc.models + `}}'
 exit 0;;`
		script := strings.Replace(string(original), `case "$*" in`, probe, 1)
		if err = os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if got := Tools(); len(got) != tc.want {
			t.Fatal(got)
		}
	}
	if _, err = os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
		t.Fatal("probe invoked a completion")
	}
	if p, err := provider("pi"); err != nil || p.Model != "custom/test" {
		t.Fatal("default model missing")
	}
	if err = os.WriteFile(filepath.Join(dir, "custom_providers.json"), []byte(`{"providers":[{"id":"custom","enabled":false}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := provider("pi"); err != nil || p.Model != "" {
		t.Fatal("disabled extension used")
	}
}

func TestReviewRetryPersistsAndClears(t *testing.T) {
	g, home := scheduledGenerator(t)
	now := at(21, 11, 0)
	start := now.Add(-time.Hour).UnixMilli()
	seedReview(t, g, "one", "/repo", start, request("处理任务"), result("1 passed"))
	fail := filepath.Join(home, "fail")
	if err := os.WriteFile(fail, nil, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(when time.Time, generate, auto bool) Review {
		r, err := g.Review(t.Context(), start, when.UnixMilli(), index.SessionFilter{}, generate, auto, when)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run(now, true, true)
	if len(r.Issues) != 1 {
		t.Fatal(r)
	}
	f := r.Issues[0]
	if f.Code != "llm.connection" || f.Project != "repo" || f.Start != start || f.End < start || f.At < now.UnixMilli() || f.RetryAt-f.At != 180000 || f.Attempts != 1 {
		t.Fatal(f)
	}
	g = NewGenerator(g.store, timeline.NewEngine(g.store))
	g.SchedulePath = filepath.Join(home, "schedule.json")
	due := time.UnixMilli(f.RetryAt)
	if run(due.Add(-time.Millisecond), true, true).Issues[0] != f || run(due, false, false).Issues[0] != f {
		t.Fatal("premature retry")
	}
	second := run(due, true, true).Issues[0]
	if second.Attempts != 2 || second.RetryAt-second.At != 540000 {
		t.Fatal(second)
	}
	third := run(time.UnixMilli(second.RetryAt), true, true).Issues[0]
	if third.Attempts != 3 || third.RetryAt != 0 || run(now.Add(time.Hour), true, true).Issues[0] != third {
		t.Fatal(third)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	dailyReply(t, home, `{"0":[{"IDs":[0],"Title":"处理任务","Summary":"已运行测试"}]}`)
	for _, generate := range []bool{true, false} {
		r = run(now.Add(time.Hour), generate, false)
		if r.Failed || len(r.Issues) != 0 || !r.Phases[0].AI {
			t.Fatal(r)
		}
	}
	data, _ := os.ReadFile(filepath.Join(home, "prompts"))
	if strings.Count(string(data), "Marro 工作阶段") != 4 {
		t.Fatal("unexpected calls")
	}
}

func TestReviewPartialAndOldFailure(t *testing.T) {
	g, home := scheduledGenerator(t)
	now := at(21, 11, 0)
	start := now.Add(-time.Hour).UnixMilli()
	seedReview(t, g, "one", "/first", start, request("检查构建"), result("1 passed"))
	seedReview(t, g, "two", "/second", start+5000, request("处理测试"), result("1 passed"))
	dailyReply(t, home, `{"0":[{"IDs":[0],"Title":"处理测试","Summary":"已运行测试"}],"1":[{"IDs":[2],"Title":"检查构建","Summary":"不正确的分组"}]}`)
	run := func() Review {
		r, err := g.Review(t.Context(), start, now.UnixMilli(), index.SessionFilter{}, true, true, now)
		if err != nil || len(r.Issues) != 1 || !r.Phases[0].AI || r.Phases[1].AI || r.Issues[0].Project != "first" {
			t.Fatal(r, err)
		}
		return r
	}
	if f := run().Issues[0]; f.Code != "invalid_partition" || f.RetryAt != 0 {
		t.Fatal(f)
	}
	if _, err := g.store.DB().Exec("UPDATE review_cache SET phase='null' WHERE json_type(phase)='object'"); err != nil {
		t.Fatal(err)
	}
	if f := run().Issues[0]; f.Code != "unknown" || f.At != 0 || f.RetryAt != 0 {
		t.Fatal(f)
	}
}

func TestReviewRetryCodes(t *testing.T) {
	now := time.Now()
	for _, code := range []string{"llm.timeout", "llm.connection", "llm.auth", "llm.rate_limit", "invalid_json", "invalid_partition"} {
		b := segment{end: now.Add(-time.Hour).UnixMilli()}
		b.recordFailure(code, "pi", now)
		if (b.failure.RetryAt > 0) != (code == "llm.timeout" || code == "llm.connection") {
			t.Fatal(code)
		}
		b.recordFailure(code, "pi", now.Add(23*time.Hour))
		if b.failure.RetryAt != 0 {
			t.Fatal("outside automatic window")
		}
	}
}

func TestReviewUnwrapsT3PromptAndBuildsConcreteFacts(t *testing.T) {
	g, _ := scheduledGenerator(t)
	base := at(21, 14, 0).UnixMilli()
	longT3 := "<t3_code_instructions>\n" + strings.Repeat("instruction line\n", 300) + "</t3_code_instructions>\n\n<user_request>\n修复工作时间线总结指向性\n\n[Attached image \"img.png\" is saved at: /tmp/img.png]\n</user_request><runtime_info>meta</runtime_info>"
	seedReview(t, g, "t3-session", "/repo/marro-client", base,
		request(longT3),
		index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "replace_file_content", FilePath: "/repo/marro-client/core/internal/timeline/review.go"},
		result("[main 1a2b3c4] Improve timeline review specificity\n 1 file changed"),
		index.RecordRow{Role: "assistant", Kind: "message", Content: "已完成时间线总结和 T3 Prompt 解包修复。"},
	)
	r, err := g.Review(t.Context(), base, base+3600000, index.SessionFilter{}, false, false, at(21, 15, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Phases) != 1 {
		t.Fatalf("expected 1 phase, got %+v", r.Phases)
	}
	p := r.Phases[0]
	if p.Title != "修复工作时间线总结指向性" {
		t.Fatalf("unexpected phase title: %q", p.Title)
	}
	for _, want := range []string{"review.go", "Improve timeline review specificity", "已完成时间线总结和 T3 Prompt 解包修复"} {
		if !strings.Contains(p.Summary, want) {
			t.Fatalf("expected summary %q to contain %q", p.Summary, want)
		}
	}
}

func TestAutoReviewSkipsUntilChangedOrDue(t *testing.T) {
	g, _ := scheduledGenerator(t)
	now := at(21, 10, 0)
	from := now.UnixMilli()
	poll := func(when time.Time, skip bool) {
		t.Helper()
		r, err := g.AutoReview(t.Context(), from, from+3600000, index.SessionFilter{}, when)
		if err != nil || r.Unchanged != skip {
			t.Fatalf("skip=%v err=%v", r.Unchanged, err)
		}
	}
	poll(now, false)
	poll(now, true)
	seedReview(t, g, "one", "/sample", from, request("修复解析"), result("1 failed"))
	poll(now, false)
	poll(now.Add(3*time.Minute), true)
	poll(now.Add(16*time.Minute), false)
}

func TestAutoReviewOptOutKeepsManualGeneration(t *testing.T) {
	g, home := scheduledGenerator(t)
	now := at(21, 11, 0)
	from, to := now.Add(-time.Hour).UnixMilli(), now.UnixMilli()
	seedReview(t, g, "one", "/demo", from, request("整理示例数据"), result("1 passed"))
	save := func(enabled bool) {
		t.Helper()
		data := fmt.Sprintf(`{"cli":"pi","dailyLimit":0,"autoTimeline":%t}`, enabled)
		if err := os.WriteFile(g.SchedulePath, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(false)
	filter := index.SessionFilter{}
	if r, err := g.AutoReview(t.Context(), from, to, filter, now); err != nil || !r.Unchanged {
		t.Fatalf("disabled background poll: unchanged=%v err=%v", r.Unchanged, err)
	}
	if _, err := g.Review(t.Context(), from, to, filter, true, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "prompts")); !os.IsNotExist(err) {
		t.Fatal("disabled timeline review sent a prompt")
	}
	manual, err := g.Review(t.Context(), from, to, filter, true, false, now)
	if err != nil || manual.CLI != "pi" {
		t.Fatalf("manual review unavailable: %v", err)
	}
	checkPrompts := func(want int) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(home, "prompts"))
		if err != nil || strings.Count(string(data), "Marro 工作阶段") != want {
			t.Fatalf("expected %d timeline requests, err=%v", want, err)
		}
	}
	checkPrompts(1)
	seedReview(t, g, "two", "/other", from+60000, request("检查示例项目"), result("2 passed"))
	save(true)
	if _, err := g.AutoReview(t.Context(), from, to, filter, now); err != nil {
		t.Fatal(err)
	}
	checkPrompts(2)
}
