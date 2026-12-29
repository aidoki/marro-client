package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/providers"
)

type Schedule struct {
	AutoBackfill                       bool
	AutoTimeline                       *bool
	ExcludedPaths                      []index.SessionDirectory
	DailyLimit                         *int
	Start, End, WeeklyTime, CLI, Style string
	Days                               []int
	WeeklyDay                          int
	EnabledAt                          int64
}

// Existing schedules enabled automatic timeline reviews by selecting a CLI.
func (s Schedule) automaticReviews() bool {
	return s.CLI != "" && (s.AutoTimeline == nil || *s.AutoTimeline)
}

func (g *Generator) schedule() Schedule {
	var s Schedule
	if g.SchedulePath == "" {
		return s
	}
	b, err := os.ReadFile(g.SchedulePath)
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Schedule{}
	}
	return s
}

func (g *Generator) HourlyStyle() bool {
	style := g.schedule().Style
	return style == "hour" || style == "bothHour"
}

func provider(id string) (*providers.Provider, error) {
	p, err := providers.Resolve(id)
	if err == nil && id == "pi" {
		p.UsePiBriefingProvider()
	}
	return p, err
}

func Tools() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ids := []string{"codex", "claude", "pi", "opencode"}
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			if p, err := provider(id); err != nil || p.ProbeBriefingAgent(ctx) != nil {
				ids[i] = ""
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(ids, func(id string) bool { return id == "" })
}

// Window boundaries use local civil time. A night shift belongs to its start day.
func (s Schedule) cutoff(kind string, now time.Time) time.Time {
	clock := s.End
	if kind == "weekly" {
		clock = s.WeeklyTime
	} else if kind == "morning" {
		clock = s.Start
	}
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return time.Time{}
	}
	candidate := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	for i := 0; i <= 7; i++ {
		day := candidate
		if kind == "daily" && s.End < s.Start {
			day = day.AddDate(0, 0, -1)
		}
		wd := (int(day.Weekday())+6)%7 + 1
		eligible := slices.Contains(s.Days, wd)
		if kind == "weekly" {
			eligible = wd == s.WeeklyDay
		}
		if eligible && !candidate.After(now) {
			return candidate
		}
		candidate = candidate.AddDate(0, 0, -1)
	}
	return time.Time{}
}

func (s Schedule) start(kind string, end time.Time) time.Time {
	if kind == "weekly" {
		return end.AddDate(0, 0, -7)
	}
	return s.cutoff("daily", end.Add(-time.Millisecond))
}

func (g *Generator) ManualWindow(kind string, now time.Time) (int64, int64) {
	s := g.schedule()
	if s.CLI == "" || kind == "summary" {
		return CanonicalWindow(kind, now)
	}
	previous := s.cutoff(kind, now)
	if kind == "morning" {
		if !previous.IsZero() {
			return s.start(kind, previous).UnixMilli(), previous.UnixMilli() - 1
		}
	}
	if previous.IsZero() {
		return CanonicalWindow(kind, now)
	}
	return previous.UnixMilli(), now.UnixMilli()
}

// Claim only the latest elapsed boundary after sleep. Never spend quota twice on restart.
func (g *Generator) RunDue(ctx context.Context, now time.Time, notify func()) {
	for _, kind := range []string{"morning", "daily", "weekly"} {
		s := g.schedule()
		if s.CLI == "" || s.EnabledAt <= 0 {
			return
		}
		end := s.cutoff(kind, now)
		if end.UnixMilli() < s.EnabledAt {
			continue
		}
		start := s.start(kind, end)
		if start.IsZero() || !start.Before(end) {
			continue
		}
		res, err := g.store.DB().ExecContext(ctx, `INSERT INTO engine_state(key,value) VALUES(?,?)
   ON CONFLICT(key) DO UPDATE SET value=excluded.value WHERE engine_state.value<excluded.value`, "brief:"+kind, end.UnixMilli())
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		id := fmt.Sprintf("%s:%d:%d", kind, start.UnixMilli(), end.UnixMilli()-1)
		if _, err := g.store.DB().ExecContext(ctx, "INSERT OR IGNORE INTO scheduled_reports(id) VALUES(?)", id); err != nil {
			continue
		}
		if row, err := g.summarizeWindow(ctx, kind, start.UnixMilli(), end.UnixMilli()-1, now, ""); err == nil && row != nil {
			notify()
		}
	}
	g.runBackfills(ctx, now, notify)
}

func (g *Generator) Summarize(ctx context.Context, kind string, start, end int64) (*index.BriefingRow, error) {
	return g.summarizeWindow(ctx, kind, start, end, time.Time{}, "")
}

func (g *Generator) summarizeWindow(ctx context.Context, kind string, start, end int64, scheduled time.Time, revision string) (*index.BriefingRow, error) {
	type request struct {
		done chan struct{}
		row  *index.BriefingRow
		err  error
	}
	key := fmt.Sprintf("%s:%d:%d", kind, start, end)
	req := &request{done: make(chan struct{})}
	if existing, busy := g.requests.LoadOrStore(key, req); busy {
		running := existing.(*request)
		select {
		case <-running.done:
			return running.row, running.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer g.requests.Delete(key)
	defer close(req.done)
	g.summaryMu.Lock()
	defer g.summaryMu.Unlock()
	req.row, req.err = g.summarize(ctx, kind, start, end, scheduled, revision)
	return req.row, req.err
}

func (g *Generator) summarize(ctx context.Context, kind string, start, end int64, scheduled time.Time, revision string) (*index.BriefingRow, error) {
	s := g.schedule()
	if !scheduled.IsZero() && (s.CLI == "" || s.EnabledAt <= 0 || end+1 < s.EnabledAt || revision != "" && !s.AutoBackfill) {
		return nil, nil
	}
	if s.CLI == "" && !workReport(kind) {
		return g.Generate(ctx, kind, start, end)
	}
	var raw []byte
	var excluded []index.SessionDirectory
	if workReport(kind) {
		var err error
		raw, excluded, err = g.groupSettings()
		if err != nil {
			return nil, err
		}
	}
	row, tasks, err := g.prepareScopedReport(ctx, kind, start, end, false, excluded, true)
	if err != nil {
		return nil, err
	}
	old, err := g.store.GetBriefing(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if revision != "" && (old == nil || old.Freshness != "new_evidence" || row.SourceRevision != revision) {
		return nil, nil
	}
	if len(tasks) == 0 {
		if old != nil && old.GenerationStatus == "summarized" {
			return nil, errors.New(i18n.Text("没有可总结的新活动，已保留上次结果", "No new activity. Previous report kept."))
		}
		row.GenerationStatus = "empty"
		return g.saveReport(ctx, row)
	}
	template, err := g.ReportPrompt(kind)
	if err != nil {
		return nil, err
	}
	p, providerErr := provider(s.CLI)
	var prompt string
	var facts []dailyFact
	started := time.Now()
	var budget promptBudget
	var batches []morningBatch
	accepted := 0
	if workReport(kind) {
		facts, err = g.classifyWork(ctx, row, tasks, raw, excluded)
		if err != nil {
			return nil, err
		}
		defer func() {
			log.Printf("%s report source=%s inputs=%d accepted=%d reason=%s elapsed_ms=%d calls=%d", kind, row.BodySource, len(facts), accepted, row.FallbackReason, time.Since(started).Milliseconds(), row.Usage.Calls)
		}()
		if s.CLI == "" {
			return g.localDaily(ctx, row, old, facts, "disabled")
		}
		budget = modelBudget(ctx, p)
		prompt, row.OmittedCount = renderDaily(template, facts, budget)
		if prompt == "" {
			return g.localDaily(ctx, row, old, facts, "prompt_budget")
		}
	} else if kind == "morning" {
		budget = modelBudget(ctx, p)
		batches = morningBatches(template, numberTopics(tasks), budget)
		if len(batches) == 0 {
			if old == nil || old.GenerationStatus != "summarized" {
				row.GenerationStatus = "failed"
				row.FallbackReason = "prompt_budget"
				row.OmittedCount = len(tasks)
				return g.saveReport(ctx, row)
			}
			return nil, errors.New(i18n.Text("晨报提示词或单条主题超出模型输入预算", "The morning prompt or individual topics exceed the model input budget."))
		}
		prompt = batches[0].prompt
		row.OmittedCount = len(tasks) - len(batches[0].topics)
	} else {
		prompt = template.render(tasks)
	}
	if !scheduled.IsZero() {
		model := ""
		if providerErr == nil {
			model = p.Model
		}
		ok, err := g.claimReport(ctx, s, scheduled, row, model, prompt)
		if errors.Is(err, errReportLimit) {
			if workReport(kind) && revision == "" {
				return g.localDaily(ctx, row, old, facts, "quota")
			}
			return nil, nil
		}
		if !ok || err != nil {
			return nil, err
		}
	}
	if old != nil {
		if _, err = g.store.DB().ExecContext(ctx, "UPDATE briefings SET freshness='updating' WHERE id=?", row.ID); err != nil {
			return nil, err
		}
		defer func() {
			// Cancellation must leave the previous report readable and retryable.
			_, _ = g.store.DB().ExecContext(context.WithoutCancel(ctx), "UPDATE briefings SET freshness='failed' WHERE id=? AND freshness='updating'", row.ID)
		}()
	}
	var result providers.Completion
	call := g.reportCaller(ctx, p, s, scheduled, row)
	err = providerErr
	if err == nil {
		if row.WorkCoverage != nil {
			row.WorkCoverage.ModelItems = len(facts) - row.OmittedCount
		}
		result, err = call(prompt)
	}
	if workReport(kind) {
		if err != nil || strings.TrimSpace(result.Text) == "" {
			return g.localDaily(ctx, row, old, facts, "cli_error")
		}
		output := layeredReport(template, budget, facts, result.Text, row, call)
		accepted = output.accepted
		if output.source == "local" {
			return g.localDaily(ctx, row, old, facts, output.reason)
		}
		row.BodySource, row.FallbackReason = output.source, output.reason
		row.Markdown = output.body
		row.GenerationStatus = "summarized"
		row.LLMModel = strings.TrimSpace(s.CLI + " " + result.Model)
	} else if err != nil || strings.TrimSpace(result.Text) == "" {
		if old != nil && old.GenerationStatus == "summarized" {
			return nil, fmt.Errorf(i18n.Text("总结未生成，已保留上次结果，请检查 %s 登录和额度", "Previous report kept. Check %s login and quota."), s.CLI)
		}
		row.GenerationStatus = "failed"
		row.LLMModel = s.CLI
	} else {
		row.GenerationStatus = "summarized"
		row.LLMModel = strings.TrimSpace(s.CLI + " " + result.Model)
		if kind == "morning" {
			row.Markdown = finishMorning(template, budget, batches, result.Text, row, call)
			g.groupMorning(ctx, row, tasks)
		} else {
			row.Markdown = checkedSummary(result.Text, tasks)
		}
	}
	row.UpdatedAt = time.Now().UnixMilli()
	return g.saveReport(ctx, row)
}

// A failed refresh must not replace the previous report or its citation map.
func (g *Generator) localDaily(ctx context.Context, row, old *index.BriefingRow, facts []dailyFact, reason string) (*index.BriefingRow, error) {
	row.FallbackReason = reason
	row.BodySource = "local"
	if old != nil && old.GenerationStatus == "summarized" {
		if _, err := g.store.DB().ExecContext(context.WithoutCancel(ctx), `UPDATE briefings SET freshness='failed',fallback_reason=? WHERE id=?`, reason, old.ID); err != nil {
			return nil, err
		}
		return nil, errors.New(i18n.Text("简报未能更新，已保留上次结果。", "Report update failed. The previous report was kept."))
	}
	row.GenerationStatus = "local"
	row.Markdown = compileDaily("", facts).body
	row.UpdatedAt = time.Now().UnixMilli()
	return g.saveReport(ctx, row)
}
