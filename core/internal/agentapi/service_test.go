package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/quota"
	"marro/core/internal/snapshot"
)

func fixture(t *testing.T, compact bool) (*Service, *grant) {
	t.Helper()
	open := index.Open
	if compact {
		open = index.OpenClient
	}
	store, err := open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	g := &grant{Enabled: true, Projects: []string{"/private/app", "/private/hidden", "/work/app"}, Search: true, Brief: true, Usage: true,
		Visibility: &index.SessionFilter{Minimum: 100, Paths: []index.SessionDirectory{{Host: "local", Path: "/private/hidden"}}}}
	return New(store, snapshot.NewBuilder(store, "")), g
}

func seed(t *testing.T, s *Service, id, host, project, title string, at, tokens int64, body ...string) {
	t.Helper()
	sess := index.SessionRow{SessionID: id, NativeID: "native-" + id, Agent: "codex", HostID: host, Cwd: project, RepoRoot: "/private/app",
		Title: title, StartedAt: at, UpdatedAt: at, SourcePath: "/private/logs/source-" + id}
	batch := index.IngestBatch{Sessions: []index.SessionRow{sess}}
	if tokens >= 0 {
		cost := float64(tokens) / 1000
		batch.UsageEvents = []index.UsageEventRow{{SessionID: id, UsageEventID: id + ":usage", HostID: host, Agent: "codex", Model: "known",
			TotalTokens: &tokens, DateLocal: time.Now().Format(time.DateOnly), RecordedCost: &cost, RecordedCurrency: "USD", TS: at}}
	}
	for i, text := range body {
		role, content, _ := strings.Cut(text, ":")
		kind := "message"
		if role == "tool" {
			kind = "tool_result"
		}
		batch.Records = append(batch.Records, index.RecordRow{SessionID: id, RecordID: id + "|" + string(rune('a'+i)), HostID: host, Kind: kind, Role: role, Seq: i, Content: content, TS: &at})
	}
	if err := s.store.IngestBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
}

func TestLocalScope(t *testing.T) {
	for _, compact := range []bool{true, false} {
		s, g := fixture(t, compact)
		ctx := t.Context()
		seed(t, s, "a", "local", "/private/app", "修复支付回调", 10, 100, "user:检查支付回调", "tool:tests passed", "assistant:已更新回调")
		seed(t, s, "b", "local", "/work/app", "支付对账", 15, 200)
		seed(t, s, "child", "local", "/private/app/nested", "支付", 20, 500)
		seed(t, s, "sibling", "local", "/private/app2", "支付", 25, 500)
		seed(t, s, "remote", "remote", "/private/app", "支付", 30, 500)
		seed(t, s, "hidden", "local", "/private/hidden", "支付", 35, 500)
		seed(t, s, "small", "local", "/private/app", "支付", 40, 99)
		hits, err := s.search(ctx, g, SearchInput{Query: "支付", Limit: 1})
		if err != nil || len(hits.Sessions) != 1 || hits.Sessions[0].Title != "支付对账" || !hits.More {
			t.Fatalf("search %+v %v", hits, err)
		}
		if _, err := s.search(ctx, g, SearchInput{Query: "支付", Project: "app"}); err != errInvalid {
			t.Fatal("ambiguous project", err)
		}
		hits, err = s.search(ctx, g, SearchInput{Query: "支付", Project: projectRef("local", "/private/app")})
		if err != nil || len(hits.Sessions) != 1 || hits.More {
			t.Fatal(hits, err)
		}
		ref := hits.Sessions[0].Ref
		brief, err := s.brief(ctx, g, BriefInput{ref})
		if err != nil || brief.Goal != "检查支付回调" || brief.LastResult != "已更新回调" || brief.Verification != "passed" {
			t.Fatalf("brief %+v %v", brief, err)
		}
		usage, err := s.usage(ctx, g, UsageInput{GroupBy: "project"})
		if err != nil || len(usage.Groups) != 2 || usage.Totals.Tokens == nil || *usage.Totals.Tokens != 300 ||
			usage.Totals.CostUSD == nil || *usage.Totals.CostUSD < 0.299 || *usage.Totals.CostUSD > 0.301 || usage.Totals.Estimated || usage.Totals.MissingCost {
			t.Fatal(usage, err)
		}
		if usage.Groups[0].ProjectRef == usage.Groups[1].ProjectRef {
			t.Fatal("lost project identity")
		}
		for _, v := range []any{hits, brief, usage} {
			encoded, _ := json.Marshal(v)
			if bytes.Contains(encoded, []byte("/private")) || bytes.Contains(encoded, []byte("native-")) {
				t.Fatal(string(encoded))
			}
		}
		g.Brief = false
		if _, err := s.brief(ctx, g, BriefInput{ref}); err != errDenied {
			t.Fatal("brief opt out", err)
		}
		g.Brief = true
		g.Projects = []string{"/work/app"}
		if _, err := s.brief(ctx, g, BriefInput{ref}); err != errNotFound {
			t.Fatal("project revocation", err)
		}
		g.Visibility.Paths = append(g.Visibility.Paths, index.SessionDirectory{Path: "/work"})
		if got, err := s.usage(ctx, g, UsageInput{}); err != nil || len(got.Groups) > 0 || got.Totals.Tokens != nil {
			t.Fatal("hidden usage", got, err)
		}
		g.Projects = nil
		if _, err := s.search(ctx, g, SearchInput{Query: "支付"}); err != errDenied {
			t.Fatal("empty scope", err)
		}
	}
}

func TestCrossHostSearch(t *testing.T) {
	for _, compact := range []bool{true, false} {
		s, g := fixture(t, compact)
		ctx := t.Context()
		g.Projects = []string{"/repo/app"}
		g.RemoteProjects = []index.SessionDirectory{
			{Host: "studio", Path: "/repo/app"}, {Host: "lab", Path: "/work/web"},
		}
		seed(t, s, "here", "local", "/repo/app", "支付问题", 10, 100)
		seed(t, s, "there", "studio", "/repo/app", "支付问题", 20, 200, "user:remote-only-secret")
		seed(t, s, "other", "lab", "/work/web", "支付回调", 30, 300)
		// These newer matches must not displace any shared result, even at the limit.
		seed(t, s, "wrong-host", "lab", "/repo/app", "支付", 40, 400)
		seed(t, s, "wrong-project", "studio", "/work/web", "支付", 50, 400)
		seed(t, s, "unshared", "elsewhere", "/repo/app", "支付", 60, 400)
		seed(t, s, "subdirectory", "studio", "/repo/app/sub", "支付", 70, 400)
		seed(t, s, "low", "studio", "/repo/app", "支付", 80, 99)
		seed(t, s, "archived", "studio", "/repo/app", "支付", 90, 400)
		if _, err := s.store.DB().ExecContext(ctx, `UPDATE sessions SET source_path='/archived_sessions/file.jsonl' WHERE session_id='archived'`); err != nil {
			t.Fatal(err)
		}
		find := func(in SearchInput, want ...string) SearchResult {
			t.Helper()
			hits, err := s.search(ctx, g, in)
			if err != nil || len(hits.Sessions) != len(want) {
				t.Fatalf("compact=%t input=%+v hits=%+v err=%v", compact, in, hits, err)
			}
			for i, host := range want {
				if hits.Sessions[i].Host != host {
					t.Fatalf("host %d: want %s, got %+v", i, host, hits.Sessions)
				}
			}
			return hits
		}
		query := SearchInput{Query: "支付"}
		hits := find(query, "lab", "studio", "local")
		remote, local := hits.Sessions[1], hits.Sessions[2]
		if remote.ProjectRef == local.ProjectRef || remote.Ref == local.Ref || remote.Project != local.Project {
			t.Fatal("host identity lost", hits)
		}
		raw, _ := json.Marshal(hits)
		for _, secret := range []string{"/repo", "/work", "native-", "elsewhere", "remote-only-secret"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("private search data", string(raw))
			}
		}
		if !find(SearchInput{Query: "支付", Limit: 2}, "lab", "studio").More {
			t.Fatal("missing next page indication")
		}
		find(SearchInput{Query: "app", Host: "studio", Agent: "codex", Project: "app"}, "studio")
		find(SearchInput{Query: "支付", Host: "local"}, "local")
		find(SearchInput{Query: "支付", Agent: "claude"})
		find(SearchInput{Query: "支付", Project: remote.ProjectRef}, "studio")
		if _, err := s.search(ctx, g, SearchInput{Query: "支付", Project: "app"}); err != errInvalid {
			t.Fatal("ambiguous short project", err)
		}
		for _, in := range []SearchInput{{Query: "支付", Host: "elsewhere"}, {Query: "支付", Host: "local", Project: remote.ProjectRef}} {
			if _, err := s.search(ctx, g, in); err != errNotFound {
				t.Fatal(in, err)
			}
		}
		if _, err := s.brief(ctx, g, BriefInput{remote.Ref}); err != errNotFound {
			t.Fatal("remote brief", err)
		}
		usage, err := s.usage(ctx, g, UsageInput{GroupBy: "project"})
		if err != nil || usage.Totals.Tokens == nil || *usage.Totals.Tokens != 100 || len(usage.Groups) != 1 || usage.Groups[0].ProjectRef != local.ProjectRef {
			t.Fatal("remote usage", usage, err)
		}
		g.Visibility.Paths = []index.SessionDirectory{{Host: "studio", Path: "/repo"}}
		find(query, "lab", "local")
		g.Visibility.Paths = []index.SessionDirectory{{Path: "/repo"}}
		find(query, "lab")
		g.Visibility.Paths = nil
		g.Projects = nil
		find(query, "lab", "studio")
		if _, err := s.usage(ctx, g, UsageInput{}); err != errDenied {
			t.Fatal("remote-only usage", err)
		}
		if _, err := s.brief(ctx, g, BriefInput{remote.Ref}); err != errDenied {
			t.Fatal("remote-only brief", err)
		}
		g.RemoteProjects = g.RemoteProjects[1:]
		find(query, "lab")
		if _, err := s.search(ctx, g, SearchInput{Query: "支付", Project: remote.ProjectRef}); err != errNotFound {
			t.Fatal("revoked remote project", err)
		}
	}
}

func TestDynamicSharingScopes(t *testing.T) {
	for _, compact := range []bool{true, false} {
		s, g := fixture(t, compact)
		ctx := t.Context()
		g.Projects = nil
		g.Scope = "hosts"
		g.Hosts = []string{"studio"}
		g.Visibility.Paths = []index.SessionDirectory{{Host: "studio", Path: "/blocked"}, {Path: "/global"}}
		find := func(in SearchInput, titles ...string) []Session {
			t.Helper()
			in.Query = "test"
			got, err := s.search(ctx, g, in)
			if err != nil || len(got.Sessions) != len(titles) {
				t.Fatalf("compact=%t scope=%s hits=%+v err=%v", compact, g.Scope, got, err)
			}
			for i, title := range titles {
				if got.Sessions[i].Title != title {
					t.Fatalf("want %v, got %+v", titles, got.Sessions)
				}
			}
			return got.Sessions
		}
		// Neither new projects nor newly indexed hosts require another grant frame.
		find(SearchInput{})
		seed(t, s, "one", "studio", "/proj/app", "test one", 10, 100)
		seed(t, s, "here", "local", "/proj/app", "test local", 20, 120, "user:local goal")
		find(SearchInput{}, "test one")
		seed(t, s, "two", "studio", "/proj/app/nested", "test two", 30, 110)
		seed(t, s, "elsewhere", "lab", "/proj/app", "test lab", 40, 200)
		seed(t, s, "private", "studio", "/blocked/nested", "test private", 50, 200)
		seed(t, s, "hidden", "lab", "/global/secret", "test global", 60, 200)
		seed(t, s, "small", "studio", "/proj/app", "test low", 70, 1)
		seed(t, s, "relative", "studio", "not-a-project", "test invalid", 80, 100)
		seed(t, s, "archive", "lab", "/archive", "test archive", 90, 100)
		if _, err := s.store.DB().ExecContext(ctx, `UPDATE sessions SET source_path='/archived_sessions/item.jsonl' WHERE session_id='archive'`); err != nil {
			t.Fatal(err)
		}
		find(SearchInput{}, "test two", "test one")
		find(SearchInput{Project: "nested"}, "test two")
		if _, err := s.search(ctx, g, SearchInput{Query: "test", Host: "lab"}); err != errNotFound {
			t.Fatal("unauthorized host", err)
		}
		if _, err := s.usage(ctx, g, UsageInput{}); err != errDenied {
			t.Fatal("remote-only usage", err)
		}
		g.Hosts = append(g.Hosts, "local")
		find(SearchInput{}, "test two", "test local", "test one")
		g.Hosts = nil
		if _, err := s.search(ctx, g, SearchInput{Query: "test"}); err != errDenied {
			t.Fatal("no hosts", err)
		}
		g.Scope = "all"
		found := find(SearchInput{}, "test lab", "test two", "test local", "test one")
		find(SearchInput{Host: "studio", Project: "app"}, "test one")
		find(SearchInput{Project: found[0].ProjectRef}, "test lab")
		if _, err := s.search(ctx, g, SearchInput{Query: "test", Project: "app"}); err != errInvalid {
			t.Fatal("ambiguous project", err)
		}
		seed(t, s, "future", "new-host", "/new/project", "test future", 100, 170)
		seed(t, s, "newLocal", "local", "/blocked/nested", "test local new", 110, 150)
		find(SearchInput{Limit: 2}, "test local new", "test future")
		find(SearchInput{Host: "local"}, "test local new", "test local")
		usage, err := s.usage(ctx, g, UsageInput{})
		if err != nil || usage.Totals.Tokens == nil || *usage.Totals.Tokens != 270 {
			t.Fatal("local usage", usage, err)
		}
		brief, err := s.brief(ctx, g, BriefInput{found[2].Ref})
		if err != nil || brief.Goal != "local goal" {
			t.Fatal("local brief", brief, err)
		}
		if _, err := s.brief(ctx, g, BriefInput{found[0].Ref}); err != errNotFound {
			t.Fatal("remote brief", err)
		}
		g.Scope, g.Projects = "projects", []string{"/blocked/nested"}
		find(SearchInput{}, "test local new")
		if _, err := s.brief(ctx, g, BriefInput{found[2].Ref}); err != errNotFound {
			t.Fatal("revoked brief", err)
		}
	}
}

func TestTextPermissionAndIndexCoverage(t *testing.T) {
	s, g := fixture(t, true)
	ctx := t.Context()
	g.FullText = true
	seed(t, s, "original", "local", "/private/app", "原标题", 1, -1, "user:onlybody")
	search := func(q, coverage string, count int) {
		t.Helper()
		got, err := s.search(ctx, g, SearchInput{Query: q})
		if err != nil || got.Coverage != coverage || len(got.Sessions) != count {
			t.Fatalf("%s: %+v %v", q, got, err)
		}
		for _, hit := range got.Sessions {
			if strings.Contains(hit.Title, "onlybody") {
				t.Fatal("body in result")
			}
		}
	}
	search("原标题", "metadata_only", 1)
	search("onlybody", "metadata_only", 0)
	if err := s.store.SetFullText(ctx, true); err != nil {
		t.Fatal(err)
	}
	search("onlybody", "metadata_and_indexed_text", 0)
	seed(t, s, "new", "local", "/private/app", "新标题", 2, 100, "user:onlybody", "assistant:onlybody")
	seed(t, s, "hidden", "local", "/private/hidden", "隐藏", 3, 100, "user:onlybody")
	g.RemoteProjects = []index.SessionDirectory{{Host: "studio", Path: "/private/app"}}
	seed(t, s, "remote", "studio", "/private/app", "远端标题", 4, 100, "user:onlybody")
	if result, err := s.search(ctx, g, SearchInput{Host: "studio", Query: "onlybody"}); err != nil || result.Coverage != "metadata_only" || len(result.Sessions) != 0 {
		t.Fatal("remote body search", result, err)
	}
	search("onlybody", "metadata_and_indexed_text", 1)
	g.Scope, g.Projects, g.RemoteProjects = "all", nil, nil
	search("onlybody", "metadata_and_indexed_text", 1)
	g.Scope, g.Hosts = "hosts", []string{"studio"}
	search("onlybody", "metadata_only", 0)
	g.Hosts = append(g.Hosts, "local")
	search("onlybody", "metadata_and_indexed_text", 1)
	g.FullText = false
	for _, q := range []string{"onlybody", "source-original", "native-original", "/private/app"} {
		search(q, "metadata_only", 0)
	}
	g.FullText = true
	if err := s.store.SetFullText(ctx, false); err != nil {
		t.Fatal(err)
	}
	search("onlybody", "metadata_only", 0)
}

func TestBriefUsesLatestTurnAndLimitsContent(t *testing.T) {
	s, g := fixture(t, false)
	ctx := t.Context()
	seed(t, s, "brief", "local", "/private/app", "任务 token=titleSecret", 1, -1,
		"user:不要复用旧结论", "tool:tests passed", "assistant:之前已通过",
		"user:检查 /private/dir/account 的 password=userSecret", "tool:tests failed private-output",
		"assistant:构建失败 api_key=replySecret\n下一步：修复依赖\nsecret=privateSecret")
	hits, err := s.search(ctx, g, SearchInput{Query: "任务"})
	if err != nil || len(hits.Sessions) != 1 {
		t.Fatal(hits, err)
	}
	if found, err := s.search(ctx, g, SearchInput{Query: "titleSecret"}); err != nil || len(found.Sessions) != 0 {
		t.Fatal("redacted title was searchable", found, err)
	}
	b, err := s.brief(ctx, g, BriefInput{hits.Sessions[0].Ref})
	if err != nil || b.Verification != "failed" || len(b.FollowUp) != 2 || b.FollowUp[0] != "修复依赖" {
		t.Fatal(b, err)
	}
	data, _ := json.Marshal(b)
	for _, secret := range []string{"Secret", "/private/", "private-output", "之前已通过"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("unexpected content", secret)
		}
	}
	seed(t, s, "last", "local", "/private/app", "未回答", 20, 100, "tool:tests passed", "assistant:已通过", "user:再试一下")
	hits, err = s.search(ctx, g, SearchInput{Query: "未回答"})
	if err != nil || len(hits.Sessions) != 1 {
		t.Fatal(hits, err)
	}
	b, err = s.brief(ctx, g, BriefInput{hits.Sessions[0].Ref})
	if err != nil || b.LastResult != "" || b.Verification != "unknown" {
		t.Fatal(b, err)
	}
}

func TestCompactBriefVerifiesOnlyTheSharedLocalReply(t *testing.T) {
	s, g := fixture(t, true)
	ctx := t.Context()
	root := t.TempDir()
	file := filepath.Join(root, "chat.jsonl")
	const log = `{"type":"user","uuid":"u","sessionId":"chat","cwd":"/private/app","timestamp":"2026-12-20T10:00:00Z","message":{"role":"user","content":"支付网关"}}
{"type":"assistant","uuid":"a","sessionId":"chat","cwd":"/private/app","timestamp":"2026-12-20T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"已修复回调。\n下一步：验证沙箱回调\nAuthorization: Bearer do-not-share"}]}}
`
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(log)
	c := ingest.NewCollector(s.store, []ingest.SourceRoot{{HostID: "local", Agent: "claude", Root: root}})
	if _, err := c.SyncAll(ctx); err != nil {
		t.Fatal(err)
	}
	p := ingest.NewSSHPuller(s.store, c, t.TempDir(), nil)
	reads := 0
	s.LocalReply = func(ctx context.Context, h index.SessionRow, r index.RecordRow) string {
		reads++
		if strings.Contains(r.Content, "沙箱") {
			t.Fatal("extra source text persisted in compact storage")
		}
		return p.LocalReply(ctx, h, r)
	}
	found, err := s.search(ctx, g, SearchInput{Query: "支付"})
	if err != nil || len(found.Sessions) != 1 {
		t.Fatal(found, err)
	}
	ref := BriefInput{found.Sessions[0].Ref}
	g.Brief = false
	if _, err := s.brief(ctx, g, ref); err != errDenied || reads != 0 {
		t.Fatal("read without brief permission", err, reads)
	}
	g.Brief = true
	b, err := s.brief(ctx, g, ref)
	if err != nil || b.Coverage != "recent_facts_and_local_reply" || b.LastResult != "已修复回调。" ||
		!reflect.DeepEqual(b.FollowUp, []string{"验证沙箱回调"}) || reads != 1 {
		t.Fatal(b, err, reads)
	}
	write(strings.Replace(log, "沙箱", "危险", 1))
	b, err = s.brief(ctx, g, ref)
	if err != nil || b.Coverage != "recent_indexed_facts" || len(b.FollowUp) != 0 || b.LastResult != "已修复回调。" {
		t.Fatal("accepted changed content", b, err)
	}
	g.Projects = []string{"/work/app"}
	if _, err := s.brief(ctx, g, ref); err != errNotFound || reads != 2 {
		t.Fatal("read outside scope", err, reads)
	}
}

func TestUsageWindowsAndCoverage(t *testing.T) {
	s, g := fixture(t, true)
	g.Search = false
	ctx := t.Context()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "model-prices.json"), []byte(`{"test":{"input":3,"output":10,"cache_read":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s.snapshot = snapshot.NewBuilder(s.store, filepath.Join(dir, "snapshot.json"))
	now := time.Now()
	seed(t, s, "local", "local", "/private/app", "费用", now.UnixMilli(), -1)
	input, output, read, inclusive, recorded := int64(100), int64(20), int64(40), true, 1.0
	events := []index.UsageEventRow{
		{Model: "test", InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, InputIncludesCache: &inclusive},
		{Model: "test", InputTokens: &input, RecordedCost: &recorded, RecordedCurrency: "USD"},
		{Model: "unpriced", RecordedCost: &recorded, RecordedCurrency: "CNY"},
		{Model: "old", TotalTokens: &input},
	}
	for i := range events {
		e := &events[i]
		e.SessionID, e.HostID, e.Agent = "local", "local", "codex"
		e.UsageEventID = "local:" + string(rune('a'+i))
		when := now
		if e.Model == "old" {
			when = now.AddDate(0, 0, -7)
		}
		e.TS, e.DateLocal = when.UnixMilli(), when.Format(time.DateOnly)
	}
	if err := s.store.IngestBatch(ctx, index.IngestBatch{UsageEvents: events}); err != nil {
		t.Fatal(err)
	}
	report, err := s.usage(ctx, g, UsageInput{GroupBy: "model"})
	total := report.Totals
	if err != nil || report.Window != "7d" || len(report.Groups) != 2 || report.Groups[0].Name != "test" ||
		total.Tokens == nil || *total.Tokens != 220 || !total.MissingCost || !total.MissingTokens ||
		!total.Estimated || total.CostUSD == nil || math.Abs(*total.CostUSD-1.00042) > 1e-9 {
		t.Fatal(report, err)
	}
	all, err := s.usage(ctx, g, UsageInput{Window: "all", Agent: "codex"})
	if err != nil || all.Totals.Tokens == nil || *all.Totals.Tokens != 320 || len(all.Groups) != 1 {
		t.Fatal(all, err)
	}
	if empty, err := s.usage(ctx, g, UsageInput{Window: "30d", Agent: "claude"}); err != nil || len(empty.Groups) != 0 {
		t.Fatal(empty, err)
	}
}

func TestQuotaFreshnessAndUnits(t *testing.T) {
	now := time.Unix(1900000000, 0)
	reading := sample{ObservedAt: now.Unix() - 60, Metrics: []quota.Metric{
		{Label: "5h", Unit: "%", Value: 0, Reset: now.Unix() + 60, WindowSeconds: 18000},
		{Label: "Week", Unit: "%", Value: 23, Reset: now.Unix() - 1},
		{Label: "积分", Unit: "积分", Value: 64},
	}}
	a := reading.account("codex", now)
	if a.Status != "partial" || len(a.Metrics) != 2 || a.Metrics[0].Remaining != 0 || a.Metrics[1].Unit != "credits" || a.Metrics[0].ResetAt == "" {
		t.Fatal(a)
	}
	reading.ObservedAt = now.Unix() - 600
	if a := reading.account("codex", now); a.Status != "stale" || len(a.Metrics) != 0 {
		t.Fatal(a)
	}
	if a := reading.account("claude", now); a.Status != "partial" {
		t.Fatal(a)
	}
	if a := reading.account("claude", now.Add(20*time.Minute)); a.Status != "stale" || len(a.Metrics) != 0 {
		t.Fatal(a)
	}
	g := &grant{Providers: map[string]sample{"zen": {}, "go": {}}}
	s := new(Service)
	if _, err := s.quota(t.Context(), g, QuotaInput{Provider: "codex"}); err != errDenied {
		t.Fatal(err)
	}
	got, err := s.quota(t.Context(), g, QuotaInput{})
	if err != nil || len(got.Accounts) != 2 || got.Accounts[0].Provider != "go" || got.Accounts[1].Status != "unavailable" {
		t.Fatal(got, err)
	}
}

func TestGrantLifecycleAndMalformedRequests(t *testing.T) {
	s, g := fixture(t, true)
	mux := http.NewServeMux()
	s.Register(mux)
	check := func(tool, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", Prefix+tool, strings.NewReader(body)))
		if w.Code != want || want != 200 && w.Body.Len() != 0 {
			t.Fatal(tool, w.Code, w.Body.String())
		}
	}
	search := `{"query":"x"}`
	check("search_sessions", search, 403)
	raw, _ := json.Marshal(g)
	s.update(raw)
	check("search_sessions", search, 200)
	check("get_quota", "{}", 403)
	check("search_sessions", `{"query":"x","host":"remote"}`, 404)
	check("search_sessions", `{"query":"x","host":"local"}`, 200)
	check("search_sessions", `{"query":"x","host":"../work"}`, 400)
	check("search_sessions", `{"query":"x","limit":100}`, 400)
	check("search_sessions", `{"query":"x","visibility":{}}`, 400)
	check("search_sessions", `{"query":"x","scope":"all"}`, 400)
	check("search_sessions", `{"query":"x","hosts":["studio"]}`, 400)
	check("search_sessions", "{}", 400)
	check("get_usage", `{"window":"forever"}`, 400)
	check("get_usage", `{"group_by":"directory"}`, 400)
	check("get_usage", "null", 400)
	check("get_usage", strings.Repeat(" ", 8193), 400)
	for _, bad := range []string{"{", `{"enabled":false}`, `{"enabled":true,"anything":1}`,
		`{"enabled":true,"search":true,"scope":"unknown","visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"scope":"all","projects":["/repo"],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"scope":"all","hosts":["studio"],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"scope":"hosts","hosts":[""],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"scope":"hosts","hosts":["local"],"remoteProjects":[{"host":"studio","path":"/repo"}],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"hosts":["local"],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"scope":"all","visibility":null}`,
		`{"enabled":true,"search":true,"projects":["/demo"],"remoteProjects":[{"host":"","path":"/repo"}],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"projects":["/demo"],"remoteProjects":[{"host":"local","path":"/repo"}],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"projects":["/demo"],"remoteProjects":[{"host":"lab","path":"/repo/../other"}],"visibility":{"minimum":0,"paths":[]}}`,
		`{"enabled":true,"search":true,"projects":["/private/app"]}`,
		`{"enabled":true,"search":true,"projects":["/private/app"],"visibility":{"paths":[]}}`,
		`{"enabled":true,"search":true,"projects":["/private/app"],"visibility":{"minimum":0}}`,
	} {
		s.update(raw)
		s.update([]byte(bad))
		check("search_sessions", search, 403)
	}
	s.ReadGrants(bytes.NewReader(raw))
	check("search_sessions", search, 403)
	handle(mux, s, "in_flight", func(_ context.Context, _ *grant, in SearchInput) (SearchResult, error) {
		s.update(nil)
		return SearchResult{Coverage: "old value"}, nil
	})
	s.update(raw)
	if !reflect.DeepEqual(s.current.Load(), g) {
		t.Fatal("wrong active grant")
	}
	check("in_flight", search, 403)
}
