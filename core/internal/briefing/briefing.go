package briefing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/timeline"
)

// Coverage transparently reports which hosts were included and whether any host was offline.
type Coverage = index.Coverage

// Generator builds deterministic, read-only morning/daily/weekly briefings and session summaries.
// It works 100% offline with zero LLM configured; optional LLM enrichment can layer on top.
type Generator struct {
	SchedulePath string
	EstimateCost func(agent, model string, input, output, read, write int64) *float64
	summaryMu    sync.Mutex
	autoMu       sync.Mutex
	lastAuto     autoCheck
	requests     sync.Map
	store        *index.Store
	timeline     *timeline.Engine
}

// NewGenerator constructs a read-only briefing generator.
func NewGenerator(store *index.Store, tl *timeline.Engine) *Generator {
	return &Generator{store: store, timeline: tl}
}

// CanonicalWindow returns the deterministic local calendar time window [startMs, endMs]
// for a briefing kind so automatic and manual regenerations reuse the same briefing ID.
func CanonicalWindow(kind string, now time.Time) (int64, int64) {
	loc := now.Location()
	y, m, d := now.Date()
	startOfToday := time.Date(y, m, d, 0, 0, 0, 0, loc)
	endOfToday := startOfToday.AddDate(0, 0, 1).Add(-time.Millisecond)
	switch kind {
	case "morning":
		// Yesterday 00:00 through today 23:59:59.999 local covers yesterday's progress
		// plus overnight / away autonomous agent activity under one stable daily ID.
		return startOfToday.AddDate(0, 0, -1).UnixMilli(), endOfToday.UnixMilli()
	case "daily":
		return startOfToday.UnixMilli(), endOfToday.UnixMilli()
	case "weekly":
		offset := (int(now.Weekday()) + 6) % 7 // Monday = 0
		startOfWeek := startOfToday.AddDate(0, 0, -offset)
		endOfWeek := startOfWeek.AddDate(0, 0, 7).Add(-time.Millisecond)
		return startOfWeek.UnixMilli(), endOfWeek.UnixMilli()
	default:
		end := now.UnixMilli()
		return end - int64(24*time.Hour/time.Millisecond), end
	}
}

// EnsureAutoMorning idempotently creates or updates today's canonical morning briefing.
func (g *Generator) EnsureAutoMorning(ctx context.Context, now time.Time) (*index.BriefingRow, error) {
	if g.schedule().CLI != "" {
		return nil, nil
	}
	start, end := CanonicalWindow("morning", now)
	return g.Generate(ctx, "morning", start, end)
}

// EnsureAutoPeriodBriefings idempotently ensures today's daily and this week's weekly
// briefings exist whenever there is task activity in their respective canonical windows.
// Returns the number of briefings created or updated.
func (g *Generator) EnsureAutoPeriodBriefings(ctx context.Context, now time.Time) (int, error) {
	if g.schedule().CLI != "" {
		return 0, nil
	}
	if _, err := g.timeline.RebuildTasksIfNeeded(ctx); err != nil {
		return 0, err
	}
	updated := 0
	for _, kind := range []string{"daily", "weekly"} {
		start, end := CanonicalWindow(kind, now)
		tasks, err := g.timeline.ListTasksLimit(ctx, start, end, "", 1)
		if err != nil || len(tasks) == 0 {
			continue
		}
		briefID := fmt.Sprintf("%s:%d:%d", kind, start, end)
		prev, _ := g.store.GetBriefing(ctx, briefID)
		row, err := g.Generate(ctx, kind, start, end)
		if err != nil {
			continue
		}
		if prev == nil || prev.SourceRevision != row.SourceRevision || prev.GenerationStatus == "stale" {
			updated++
		}
	}
	return updated, nil
}

// Generate creates or idempotently refreshes one read-only briefing for [windowStart, windowEnd].
func (g *Generator) Generate(ctx context.Context, kind string, windowStart, windowEnd int64) (*index.BriefingRow, error) {
	return g.prepare(ctx, kind, windowStart, windowEnd, true)
}

func (g *Generator) prepare(ctx context.Context, kind string, windowStart, windowEnd int64, persist bool) (*index.BriefingRow, error) {
	if _, err := g.timeline.RebuildTasksIfNeeded(ctx); err != nil {
		return nil, err
	}
	tasks, err := g.timeline.ListTasks(ctx, windowStart, windowEnd, "")
	if err != nil {
		return nil, err
	}
	cov, err := g.store.Coverage(ctx)
	if err != nil {
		return nil, err
	}
	covJSON, _ := json.Marshal(cov)
	evJSON, _ := json.Marshal(tasks)
	rev := computeRevision(kind, windowStart, windowEnd, evJSON)

	briefID := fmt.Sprintf("%s:%d:%d", kind, windowStart, windowEnd)
	existing, err := g.store.GetBriefing(ctx, briefID)
	if err != nil {
		return nil, err
	}
	md := localOverview(windowStart, windowEnd, cov, tasks)
	if persist && existing != nil {
		switch existing.GenerationStatus {
		case "summarized", "empty", "failed", "local":
			return existing, nil
		case "structured", "ready":
			if existing.SourceRevision == rev && existing.Markdown == md {
				return existing, nil
			}
		}
	}
	now := time.Now().UnixMilli()
	createdAt := now
	if existing != nil && existing.CreatedAt > 0 {
		createdAt = existing.CreatedAt
	}
	row := index.BriefingRow{
		ID:                  briefID,
		Usage:               &index.BriefingUsage{},
		Kind:                kind,
		WindowStart:         windowStart,
		WindowEnd:           windowEnd,
		CoverageJSON:        string(covJSON),
		CurrentCoverageJSON: string(covJSON),
		EvidenceJSON:        string(evJSON),
		Markdown:            md,
		SourceRevision:      rev,
		GenerationStatus:    "structured",
		CreatedAt:           createdAt,
		UpdatedAt:           now,
	}
	if !persist {
		return &row, nil
	}
	if err := g.store.UpsertBriefing(ctx, row); err != nil {
		return nil, err
	}
	return &row, nil
}

// RefreshStale automatically regenerates any briefing marked 'stale' after late remote backfill.
func (g *Generator) RefreshStale(ctx context.Context) (int, error) {
	rows, err := g.store.DB().QueryContext(ctx, `
SELECT id, kind, window_start, window_end FROM briefings WHERE generation_status = 'stale'
`)
	if err != nil {
		return 0, err
	}
	type staleItem struct {
		id, kind   string
		start, end int64
	}
	var items []staleItem
	for rows.Next() {
		var it staleItem
		if rows.Scan(&it.id, &it.kind, &it.start, &it.end) == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	refreshed, checkErr := g.checkReports(ctx)
	for _, it := range items {
		if _, err := g.Generate(ctx, it.kind, it.start, it.end); err == nil {
			refreshed++
		}
	}
	return refreshed, checkErr
}

// BuildHandoff produces a compact, paste-ready context snippet for resuming one session across harnesses.
func (g *Generator) BuildHandoff(ctx context.Context, sessionID string) (string, error) {
	sess, err := g.store.GetSession(ctx, sessionID)
	if err != nil || sess == nil {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	records, err := g.store.ListSessionRecords(ctx, sessionID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Handoff Context: %s\n", sess.Title)
	fmt.Fprintf(&b, "- Source: `%s` on `%s`\n", sess.Agent, sess.HostID)
	if sess.RepoRoot != "" {
		fmt.Fprintf(&b, "- Repo: `%s`", sess.RepoRoot)
		if sess.GitBranch != "" {
			fmt.Fprintf(&b, " (branch: `%s`)", sess.GitBranch)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "- Latest Status: `%s`\n\n", sess.LastOutcome)

	start := max(0, len(records)-8)
	b.WriteString("## Recent Key Evidence\n")
	for _, r := range records[start:] {
		line := strings.TrimSpace(r.Content)
		if idx := strings.IndexByte(line, '\n'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if len([]rune(line)) > 180 {
			line = string([]rune(line)[:180]) + "…"
		}
		if line == "" {
			continue
		}
		fmt.Fprintf(&b, "- [%s/%s] %s\n", r.Kind, r.Role, line)
	}
	return b.String(), nil
}

// Local activity metadata is never an AI report. Leave conversation titles in evidence only.
func localOverview(windowStart, windowEnd int64, cov Coverage, tasks []index.TaskRow) string {
	var b strings.Builder
	b.WriteString(i18n.Text("本地活动统计 · 未生成模型总结\n\n", "Local activity · No AI summary\n\n"))
	// Coverage header (never hides offline hosts).
	var hostNames []string
	for _, h := range cov.Hosts {
		if !h.Enabled {
			continue
		}
		if h.Status == "ok" {
			hostNames = append(hostNames, h.Label)
		} else {
			cutoff := i18n.Text("未知", "Unknown")
			if h.LastSyncAt != nil {
				cutoff = time.UnixMilli(*h.LastSyncAt).Format("01-02 15:04")
			}
			status := map[string]string{"offline": i18n.Text("离线", "Offline"), "syncing": i18n.Text("同步中", "Syncing"), "error": i18n.Text("采集异常", "Sync error")}[h.Status]
			if status == "" {
				status = i18n.Text("待同步", "Pending sync")
			}
			hostNames = append(hostNames, fmt.Sprintf(i18n.Text("%s（%s，截至 %s）", "%s (%s, as of %s)"), h.Label, status, cutoff))
		}
	}
	fmt.Fprintf(&b, i18n.Text("> 覆盖范围：%s · 时间窗口：%s – %s\n\n", "> Hosts: %s · Period: %s – %s\n\n"),
		strings.Join(hostNames, " / "),
		time.UnixMilli(windowStart).Format("01-02 15:04"),
		time.UnixMilli(windowEnd).Format("01-02 15:04"),
	)

	if len(tasks) == 0 {
		b.WriteString(i18n.Text("该时间窗口内暂无新的工作记录。\n", "No new work in this period.\n"))
		return b.String()
	}

	topics := reportTopics(tasks)
	blocked := 0
	for _, topic := range topics {
		if topic.Status == "blocked" {
			blocked++
		}
	}
	fmt.Fprintf(&b, i18n.Text("筛选后有 %d 个工作主题，%d 个出现异常。", "Work topics: %d · Issues: %d"), len(topics), blocked)
	return b.String()
}

func computeRevision(kind string, start, end int64, evJSON []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%d|", kind, start, end)
	h.Write(evJSON)
	return hex.EncodeToString(h.Sum(nil)[:12])
}
