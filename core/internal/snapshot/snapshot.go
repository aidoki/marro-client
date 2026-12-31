package snapshot

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"marro/core/internal/index"
	"marro/core/internal/quota"
)

type ReportNotice struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	UpdatedAt int64  `json:"updatedAt"`
}

// MenuBarSnapshot is the compact precomputed payload read directly by Swift MenuBar (0ms IPC wait).
// Preserves all M1/M2 fields while adding rich 30-day token/cost/breakdown/daily/per-agent metrics.
type MenuBarSnapshot struct {
	CompletedReports     []ReportNotice         `json:"completed_reports,omitempty"`
	GeneratedAt          int64                  `json:"generated_at"`
	LocalToday           AgentTotals            `json:"local_today"`
	LocalQuotaProvider   string                 `json:"local_quota_provider,omitempty"`
	TodayDate            string                 `json:"today_date"`
	HourTokens           *int64                 `json:"hour_tokens"`
	HourCostUSD          *float64               `json:"hour_cost_usd"`
	TodayTokens          *int64                 `json:"today_tokens"`
	TodayCostUSD         *float64               `json:"today_cost_usd"`
	WeekTokens           *int64                 `json:"week_tokens"`
	WeekCostUSD          *float64               `json:"week_cost_usd"`
	ByAgentToday         map[string]AgentTotals `json:"by_agent_today"`
	Hosts                []index.Host           `json:"hosts"`
	UnreadMorning        bool                   `json:"unread_morning"`
	LatestBriefID        string                 `json:"latest_brief_id,omitempty"`
	LatestBriefUpdatedAt int64                  `json:"latest_brief_updated_at,omitempty"`

	// Rich 30-day tray usage fields (aligned with v1 TrayUsagePopover layout).
	PeriodDays     int            `json:"period_days,omitempty"`
	PeriodStart    string         `json:"period_start,omitempty"`
	PeriodEnd      string         `json:"period_end,omitempty"`
	PeriodTokens   *int64         `json:"period_tokens,omitempty"`
	PeriodCostUSD  *float64       `json:"period_cost_usd,omitempty"`
	PeriodSessions int64          `json:"period_sessions,omitempty"`
	PeriodProjects int64          `json:"period_projects,omitempty"`
	TodaySessions  int64          `json:"today_sessions,omitempty"`
	CurrentWeek    *WindowSummary `json:"current_week,omitempty"`
	PreviousWeek   *WindowSummary `json:"previous_week,omitempty"`
	TopModel       string                  `json:"top_model,omitempty"`
	TokenBreakdown TokenBreakdown          `json:"token_breakdown,omitempty"`
	Daily          []DailyPoint            `json:"daily,omitempty"`
	Agents         []AgentSummary          `json:"agents,omitempty"`
	Windows        map[string]PeriodWindow `json:"windows,omitempty"`
	TodayHourly    []HourlyPoint           `json:"today_hourly,omitempty"`
}

// HourlyPoint represents one local calendar hour (0..23) of today's activity.
type HourlyPoint struct {
	Hour    int      `json:"hour"`
	Tokens  *int64   `json:"tokens,omitempty"`
	CostUSD *float64 `json:"cost_usd,omitempty"`
	Events  int64    `json:"events"`
}

// PeriodWindow captures precomputed metrics for a selectable tray time window (1d, 7d, 30d).
type PeriodWindow struct {
	Days           int            `json:"days"`
	StartDate      string         `json:"start_date"`
	EndDate        string         `json:"end_date"`
	Tokens         *int64         `json:"tokens,omitempty"`
	CostUSD        *float64       `json:"cost_usd,omitempty"`
	Sessions       int64          `json:"sessions"`
	Projects       int64          `json:"projects"`
	TopModel       string         `json:"top_model,omitempty"`
	TokenBreakdown TokenBreakdown `json:"token_breakdown,omitempty"`
}

// AgentTotals aggregates recorded usage for one harness without fabricating zero when unknown.
type AgentTotals struct {
	Tokens       *int64   `json:"tokens"`
	CostUSD      *float64 `json:"cost_usd"`
	SessionCount int64    `json:"session_count"`
}

// WindowSummary captures tokens, estimated cost, and sessions over a calendar date range.
type WindowSummary struct {
	StartDate string   `json:"start_date"`
	EndDate   string   `json:"end_date"`
	Tokens    *int64   `json:"tokens"`
	CostUSD   *float64 `json:"cost_usd"`
	Sessions  int64    `json:"sessions"`
}

// TokenBreakdown splits total tokens into input, cache_read, cache_write, and output + cache savings.
type TokenBreakdown struct {
	Input      int64    `json:"input"`
	CacheRead  int64    `json:"cache_read"`
	CacheWrite int64    `json:"cache_write"`
	Output     int64    `json:"output"`
	Total      int64    `json:"total"`
	SavingsUSD *float64 `json:"savings_usd,omitempty"`
}

// DailyPoint represents one calendar day bar in the mini/full usage chart.
type DailyPoint struct {
	Date     string   `json:"date"`
	Tokens   *int64   `json:"tokens"`
	CostUSD  *float64 `json:"cost_usd"`
	Sessions int64    `json:"sessions"`
}

// AgentSummary captures per-agent 30d/today/weekly stats for the top agent tab bar.
type AgentSummary struct {
	Agent          string         `json:"agent"`
	Share          float64        `json:"share"`
	PeriodTokens   *int64         `json:"period_tokens"`
	PeriodCostUSD  *float64       `json:"period_cost_usd"`
	PeriodSessions int64          `json:"period_sessions"`
	PeriodProjects int64          `json:"period_projects"`
	TodayTokens    *int64         `json:"today_tokens"`
	TodayCostUSD   *float64       `json:"today_cost_usd"`
	TodaySessions  int64          `json:"today_sessions"`
	CurrentWeek    WindowSummary  `json:"current_week"`
	PreviousWeek   WindowSummary  `json:"previous_week"`
	TopModel       string                  `json:"top_model,omitempty"`
	TokenBreakdown TokenBreakdown          `json:"token_breakdown"`
	Daily          []DailyPoint            `json:"daily"`
	Windows        map[string]PeriodWindow `json:"windows,omitempty"`
	TodayHourly    []HourlyPoint           `json:"today_hourly,omitempty"`
}

// ModelRankItem aggregates tokens & cost for one model.
type ModelRankItem struct {
	Model    string           `json:"model"`
	Tokens   int64            `json:"tokens"`
	CostUSD  *float64         `json:"cost_usd"`
	Sessions int64            `json:"sessions"`
	Modes    []ModelModeUsage `json:"modes,omitempty"`
}

// ModelModeUsage partitions the model total. A session can span several
// speeds, so session counts belong only to the parent model.
type ModelModeUsage struct {
	Speed   string   `json:"speed"`
	Tokens  *int64   `json:"tokens"`
	CostUSD *float64 `json:"cost_usd"`
}

func (m *ModelRankItem) addMode(speed string, tokens *int64, cost *float64) {
	if tokens == nil && cost == nil {
		return
	}
	// Standard and unrecorded speed share the same representation in the index.
	if speed == "" || speed == "standard" {
		speed = "base"
	}
	i := slices.IndexFunc(m.Modes, func(mode ModelModeUsage) bool { return mode.Speed == speed })
	if i < 0 {
		i = len(m.Modes)
		m.Modes = append(m.Modes, ModelModeUsage{Speed: speed})
	}
	addTok(&m.Modes[i].Tokens, tokens)
	addCost(&m.Modes[i].CostUSD, cost)
}

// ProjectRankItem counts each active session once and sums its in-range usage.
type ProjectRankItem struct {
	Project  string   `json:"project"`
	Sessions int64    `json:"sessions"`
	Tokens   int64    `json:"tokens"`
	CostUSD  *float64 `json:"cost_usd"`
}

// UsageReport powers the native SwiftUI Usage Dashboard workspace tab (GET /v1/usage).
type UsageReport struct {
	TodayHourly    []HourlyPoint        `json:"today_hourly,omitempty"`
	Hourly         map[string][24]int64 `json:"hourly,omitempty"`
	Days           int                  `json:"days"`
	StartDate      string               `json:"start_date"`
	EndDate        string               `json:"end_date"`
	HostFilter     string               `json:"host_filter,omitempty"`
	AgentFilter    string               `json:"agent_filter,omitempty"`
	TotalTokens    *int64               `json:"total_tokens"`
	TotalCostUSD   *float64             `json:"total_cost_usd"`
	TotalSessions  int64                `json:"total_sessions"`
	TotalProjects  int64                `json:"total_projects"`
	TokenBreakdown TokenBreakdown       `json:"token_breakdown"`
	Daily          []DailyPoint         `json:"daily"`
	Models         []ModelRankItem      `json:"models"`
	Agents         []AgentSummary       `json:"agents"`
	Projects       []ProjectRankItem    `json:"projects"`
	Hosts          []index.Host         `json:"hosts"`
}

// Builder computes and atomically writes the menu bar snapshot file.
type Builder struct {
	writeMu sync.Mutex
	prices  atomic.Pointer[priceTable]
	store   *index.Store
	path    string
	loc     *time.Location
}

// NewBuilder constructs a snapshot writer targeting cachePath.
func NewBuilder(store *index.Store, cachePath string) *Builder {
	b := &Builder{store: store, path: cachePath, loc: time.Local}
	table := initialPrices(b.priceCache())
	b.prices.Store(&table)
	return b
}

// Build computes the current MenuBarSnapshot from pre-aggregated SQLite tables (~3ms).
func (b *Builder) Build(ctx context.Context) (*MenuBarSnapshot, error) {
	now := time.Now().In(b.loc)
	today := now.Format(time.DateOnly)
	const periodDays = 30
	periodStartTime := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).AddDate(0, 0, -(periodDays - 1))
	periodStart := periodStartTime.Format(time.DateOnly)
	weekStart := now.AddDate(0, 0, -6).Format(time.DateOnly)

	// Calendar current week (Mon..Sun) and previous week (prev Mon..prev Sun)
	offsetToMon := (int(now.Weekday()) + 6) % 7
	curWeekStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).AddDate(0, 0, -offsetToMon)
	curWeekEnd := curWeekStart.AddDate(0, 0, 6)
	prevWeekStart := curWeekStart.AddDate(0, 0, -7)
	prevWeekEnd := curWeekStart.AddDate(0, 0, -1)

	curWeekStartStr := curWeekStart.Format(time.DateOnly)
	curWeekEndStr := curWeekEnd.Format(time.DateOnly)
	prevWeekStartStr := prevWeekStart.Format(time.DateOnly)
	prevWeekEndStr := prevWeekEnd.Format(time.DateOnly)

	queryStart := periodStart
	if prevWeekStartStr < queryStart {
		queryStart = prevWeekStartStr
	}

	rows, err := b.store.ListDailyUsage(ctx, queryStart)
	if err != nil {
		return nil, err
	}
	hosts, err := b.store.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	briefs, err := b.store.ListReports(ctx, "morning", 1)
	if err != nil {
		return nil, err
	}

	// Count distinct sessions and projects in the 30-day, 7-day, and 1-day windows (overall + per agent).
	periodStartMs := periodStartTime.UnixMilli()
	weekStartTime := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).AddDate(0, 0, -6)
	weekStartMs := weekStartTime.UnixMilli()
	todayStartMs := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc).UnixMilli()
	stats := b.querySessionProjectStats(ctx, periodStartMs, weekStartMs, todayStartMs)

	prices := b.prices.Load()
	hour, hourCost, err := b.hourUsage(ctx, now, *prices)
	if err != nil {
		return nil, err
	}
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, b.loc)
	agentHourly := make(map[string][]HourlyPoint)
	overallHourly, err := b.todayHourly(ctx, todayStart, *prices, "", "", agentHourly)
	if err != nil {
		return nil, err
	}
	agent, provider, err := b.store.LatestLocalSessionProvider(ctx)
	if err != nil {
		return nil, err
	}
	snap := &MenuBarSnapshot{
		LocalQuotaProvider: quota.SessionProvider(agent, provider),
		HourTokens:         &hour,
		HourCostUSD:        hourCost,
		GeneratedAt:        now.UnixMilli(),
		TodayDate:          today,
		ByAgentToday:       map[string]AgentTotals{},
		Hosts:              hosts,
		PeriodDays:         periodDays,
		PeriodStart:        periodStart,
		PeriodEnd:          today,
		PeriodSessions:     stats.sess30,
		PeriodProjects:     stats.proj30,
		TodaySessions:      stats.sess1,
	}
	notices, err := b.store.DB().QueryContext(ctx, "SELECT id,kind,updated_at FROM briefings WHERE generation_status='summarized' ORDER BY updated_at DESC LIMIT 16")
	if err != nil {
		return nil, err
	}
	defer notices.Close()
	for notices.Next() {
		var n ReportNotice
		if err := notices.Scan(&n.ID, &n.Kind, &n.UpdatedAt); err != nil {
			return nil, err
		}
		snap.CompletedReports = append(snap.CompletedReports, n)
	}
	if err := notices.Err(); err != nil {
		return nil, err
	}
	if len(briefs) > 0 && briefs[0].GenerationStatus == "summarized" {
		snap.LatestBriefID = briefs[0].ID
		snap.LatestBriefUpdatedAt = briefs[0].UpdatedAt
		// The Mac applies its local read receipt to this candidate.
		snap.UnreadMorning = briefs[0].WindowEnd >= todayStartMs && briefs[0].UpdatedAt >= todayStartMs
	}

	// Build 30-day calendar slot array.
	dayDates := make([]string, periodDays)
	dayIdx := make(map[string]int, periodDays)
	for i := 0; i < periodDays; i++ {
		d := periodStartTime.AddDate(0, 0, i).Format(time.DateOnly)
		dayDates[i] = d
		dayIdx[d] = i
	}

	curWeek := WindowSummary{StartDate: curWeekStartStr, EndDate: curWeekEndStr}
	prevWeek := WindowSummary{StartDate: prevWeekStartStr, EndDate: prevWeekEndStr}
	overallDaily := make([]DailyPoint, periodDays)
	for i, d := range dayDates {
		overallDaily[i].Date = d
	}
	overallModels := map[string]int64{}
	overallModels7 := map[string]int64{}
	overallModels1 := map[string]int64{}
	win1 := PeriodWindow{Days: 1, StartDate: today, EndDate: today, Sessions: stats.sess1, Projects: stats.proj1}
	win7 := PeriodWindow{Days: 7, StartDate: weekStart, EndDate: today, Sessions: stats.sess7, Projects: stats.proj7}
	win30 := PeriodWindow{Days: periodDays, StartDate: periodStart, EndDate: today, Sessions: stats.sess30, Projects: stats.proj30}

	type agentAcc struct {
		summary AgentSummary
		models  map[string]int64
		models7 map[string]int64
		models1 map[string]int64
		win1    PeriodWindow
		win7    PeriodWindow
		win30   PeriodWindow
	}
	agentMap := map[string]*agentAcc{}
	getAgent := func(agent string) *agentAcc {
		if a, ok := agentMap[agent]; ok {
			return a
		}
		daily := make([]DailyPoint, periodDays)
		for i, d := range dayDates {
			daily[i].Date = d
		}
		a := &agentAcc{
			summary: AgentSummary{
				Agent:          agent,
				PeriodSessions: stats.agentSess30[agent],
				PeriodProjects: stats.agentProj30[agent],
				TodaySessions:  stats.agentSess1[agent],
				CurrentWeek:    WindowSummary{StartDate: curWeekStartStr, EndDate: curWeekEndStr},
				PreviousWeek:   WindowSummary{StartDate: prevWeekStartStr, EndDate: prevWeekEndStr},
				Daily:          daily,
			},
			models:  map[string]int64{},
			models7: map[string]int64{},
			models1: map[string]int64{},
			win1:    PeriodWindow{Days: 1, StartDate: today, EndDate: today, Sessions: stats.agentSess1[agent], Projects: stats.agentProj1[agent]},
			win7:    PeriodWindow{Days: 7, StartDate: weekStart, EndDate: today, Sessions: stats.agentSess7[agent], Projects: stats.agentProj7[agent]},
			win30:   PeriodWindow{Days: periodDays, StartDate: periodStart, EndDate: today, Sessions: stats.agentSess30[agent], Projects: stats.agentProj30[agent]},
		}
		agentMap[agent] = a
		return a
	}

	for agent := range stats.agentSess30 {
		getAgent(agent)
	}
	for _, r := range rows {
		rowTok := sumRowTokens(r)
		inTok, outTok, crTok, cwTok := valOr0(r.InputTokens), valOr0(r.OutputTokens), valOr0(r.CacheReadTokens), valOr0(r.CacheWriteTokens)
		rowCost, rowSavings := prices.estimateRowCost(r.Agent, r.Model, r.CostMultiplier, r.EstimatedCostUSD, inTok, outTok, crTok, cwTok)
		nonCachedIn := inTok
		if r.Agent == "codex" {
			nonCachedIn = inTok - crTok - cwTok
			if nonCachedIn < 0 {
				nonCachedIn = 0
			}
		}

		ag := getAgent(r.Agent)

		// Rolling 7d (legacy WeekTokens/WeekCostUSD compatibility + 7d window).
		if r.Date >= weekStart && r.Date <= today {
			addTok(&snap.WeekTokens, rowTok)
			addCost(&snap.WeekCostUSD, rowCost)
			addPeriodRow(&win7, overallModels7, r.Model, rowTok, rowCost, nonCachedIn, crTok, cwTok, outTok, rowSavings)
			addPeriodRow(&ag.win7, ag.models7, r.Model, rowTok, rowCost, nonCachedIn, crTok, cwTok, outTok, rowSavings)
		}
		// Today totals (1d window).
		if r.Date == today {
			addTok(&snap.TodayTokens, rowTok)
			addCost(&snap.TodayCostUSD, rowCost)
			addPeriodRow(&win1, overallModels1, r.Model, rowTok, rowCost, nonCachedIn, crTok, cwTok, outTok, rowSavings)
			addPeriodRow(&ag.win1, ag.models1, r.Model, rowTok, rowCost, nonCachedIn, crTok, cwTok, outTok, rowSavings)
			// Keep the local breakdown separate from the all-host totals.
			if r.HostID == "local" {
				addTok(&snap.LocalToday.Tokens, rowTok)
				addCost(&snap.LocalToday.CostUSD, rowCost)
				snap.LocalToday.SessionCount += r.SessionCount
			}
			at := snap.ByAgentToday[r.Agent]
			addTok(&at.Tokens, rowTok)
			addCost(&at.CostUSD, rowCost)
			at.SessionCount += r.SessionCount
			snap.ByAgentToday[r.Agent] = at

			addTok(&ag.summary.TodayTokens, rowTok)
			addCost(&ag.summary.TodayCostUSD, rowCost)
		}
		// Calendar current week / previous week.
		if r.Date >= curWeekStartStr && r.Date <= curWeekEndStr {
			addTok(&curWeek.Tokens, rowTok)
			addCost(&curWeek.CostUSD, rowCost)
			curWeek.Sessions += r.SessionCount
			addTok(&ag.summary.CurrentWeek.Tokens, rowTok)
			addCost(&ag.summary.CurrentWeek.CostUSD, rowCost)
			ag.summary.CurrentWeek.Sessions += r.SessionCount
		}
		if r.Date >= prevWeekStartStr && r.Date <= prevWeekEndStr {
			addTok(&prevWeek.Tokens, rowTok)
			addCost(&prevWeek.CostUSD, rowCost)
			prevWeek.Sessions += r.SessionCount
			addTok(&ag.summary.PreviousWeek.Tokens, rowTok)
			addCost(&ag.summary.PreviousWeek.CostUSD, rowCost)
			ag.summary.PreviousWeek.Sessions += r.SessionCount
		}
		// 30-day period metrics, breakdown, daily bars, and top model.
		if idx, ok := dayIdx[r.Date]; ok {
			addTok(&snap.PeriodTokens, rowTok)
			addCost(&snap.PeriodCostUSD, rowCost)
			addTok(&overallDaily[idx].Tokens, rowTok)
			addCost(&overallDaily[idx].CostUSD, rowCost)
			overallDaily[idx].Sessions += r.SessionCount

			addTok(&ag.summary.PeriodTokens, rowTok)
			addCost(&ag.summary.PeriodCostUSD, rowCost)
			addTok(&ag.summary.Daily[idx].Tokens, rowTok)
			addCost(&ag.summary.Daily[idx].CostUSD, rowCost)
			ag.summary.Daily[idx].Sessions += r.SessionCount

			tokVal := valOr0(rowTok)
			snap.TokenBreakdown.Input += nonCachedIn
			snap.TokenBreakdown.CacheRead += crTok
			snap.TokenBreakdown.CacheWrite += cwTok
			snap.TokenBreakdown.Output += outTok
			snap.TokenBreakdown.Total += tokVal
			addCost(&snap.TokenBreakdown.SavingsUSD, rowSavings)

			ag.summary.TokenBreakdown.Input += nonCachedIn
			ag.summary.TokenBreakdown.CacheRead += crTok
			ag.summary.TokenBreakdown.CacheWrite += cwTok
			ag.summary.TokenBreakdown.Output += outTok
			ag.summary.TokenBreakdown.Total += tokVal
			addCost(&ag.summary.TokenBreakdown.SavingsUSD, rowSavings)

			if r.Model != "" && tokVal > 0 {
				overallModels[r.Model] += tokVal
				ag.models[r.Model] += tokVal
			}
		}
	}

	snap.CurrentWeek = &curWeek
	snap.PreviousWeek = &prevWeek
	snap.Daily = overallDaily
	snap.TodayHourly = overallHourly
	snap.TopModel = topMapKey(overallModels)
	win1.TopModel = topMapKey(overallModels1)
	win7.TopModel = topMapKey(overallModels7)
	win30.Tokens = snap.PeriodTokens
	win30.CostUSD = snap.PeriodCostUSD
	win30.TopModel = snap.TopModel
	win30.TokenBreakdown = snap.TokenBreakdown
	snap.Windows = map[string]PeriodWindow{
		"1":  win1,
		"7":  win7,
		"30": win30,
	}

	// Build sorted agent list with share ratio.
	totalPeriodTok := valOr0(snap.PeriodTokens)
	agents := make([]AgentSummary, 0, len(agentMap))
	for _, a := range agentMap {
		a.summary.TopModel = topMapKey(a.models)
		a.win1.TopModel = topMapKey(a.models1)
		a.win7.TopModel = topMapKey(a.models7)
		a.win30.Tokens = a.summary.PeriodTokens
		a.win30.CostUSD = a.summary.PeriodCostUSD
		a.win30.TopModel = a.summary.TopModel
		a.win30.TokenBreakdown = a.summary.TokenBreakdown
		a.summary.Windows = map[string]PeriodWindow{
			"1":  a.win1,
			"7":  a.win7,
			"30": a.win30,
		}
		a.summary.TodayHourly = agentHourly[a.summary.Agent]
		if a.summary.TodayHourly == nil {
			a.summary.TodayHourly = emptyHours()
		}
		if totalPeriodTok > 0 && a.summary.PeriodTokens != nil {
			a.summary.Share = float64(*a.summary.PeriodTokens) / float64(totalPeriodTok)
		}
		agents = append(agents, a.summary)
	}
	sort.Slice(agents, func(i, j int) bool {
		ti, tj := valOr0(agents[i].PeriodTokens), valOr0(agents[j].PeriodTokens)
		if ti != tj {
			return ti > tj
		}
		return agents[i].Agent < agents[j].Agent
	})
	snap.Agents = agents
	return snap, nil
}

// BuildUsageReport includes today in the requested number of local calendar days. Zero selects all history.
func (b *Builder) BuildUsageReport(ctx context.Context, days int, hostFilter, agentFilter string) (*UsageReport, error) {
	return b.buildUsageReport(ctx, days, hostFilter, agentFilter, time.Now().In(b.loc))
}

func (b *Builder) buildUsageReport(ctx context.Context, days int, hostFilter, agentFilter string, now time.Time) (*UsageReport, error) {
	// Bucket local calendar dates on a uniform scale. A daylight-saving
	// transition can otherwise make a range of six dates last less than five days.
	todayDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	today := todayDate.Format(time.DateOnly)
	if days < 0 {
		days = 30
	}
	startDate := "1970-01-01"
	var startTime time.Time
	if days > 0 {
		startTime = todayDate.AddDate(0, 0, -(days - 1))
		startDate = startTime.Format(time.DateOnly)
	}
	rows, err := b.store.ListDailyUsage(ctx, startDate)
	if err != nil {
		return nil, err
	}
	hosts, err := b.store.ListHosts(ctx)
	if err != nil {
		return nil, err
	}

	// Determine effective start date when days == 0 ("all").
	if days == 0 {
		earliest := today
		for _, r := range rows {
			if (hostFilter == "" || r.HostID == hostFilter) && (agentFilter == "" || r.Agent == agentFilter) {
				if r.Date != "" && r.Date < earliest {
					earliest = r.Date
				}
			}
		}
		parsed, perr := time.Parse(time.DateOnly, earliest)
		if perr != nil {
			parsed = todayDate.AddDate(0, 0, -29)
		}
		startTime = parsed
		startDate = parsed.Format(time.DateOnly)
		days = max(1, int(todayDate.Sub(startTime)/(24*time.Hour))+1)
		if days > 180 {
			// Cap chart slots to last 180 days for crisp rendering while keeping totals across all rows.
			startTime = todayDate.AddDate(0, 0, -179)
			days = 180
		}
	}

	daily := make([]DailyPoint, days)
	dayIdx := make(map[string]int, days)
	for i := 0; i < days; i++ {
		d := startTime.AddDate(0, 0, i).Format(time.DateOnly)
		daily[i].Date = d
		dayIdx[d] = i
	}

	rep := &UsageReport{
		Days:        days,
		StartDate:   startDate,
		EndDate:     today,
		HostFilter:  hostFilter,
		AgentFilter: agentFilter,
		Daily:       daily,
		Hosts:       hosts,
	}

	modelMap := map[string]*ModelRankItem{}
	agentMap := map[string]*AgentSummary{}
	prices := b.prices.Load()

	for _, r := range rows {
		if r.Date > today {
			continue
		}
		if hostFilter != "" && r.HostID != hostFilter {
			continue
		}
		if agentFilter != "" && r.Agent != agentFilter {
			continue
		}
		rowTok := sumRowTokens(r)
		inTok, outTok, crTok, cwTok := valOr0(r.InputTokens), valOr0(r.OutputTokens), valOr0(r.CacheReadTokens), valOr0(r.CacheWriteTokens)
		rowCost, rowSavings := prices.estimateRowCost(r.Agent, r.Model, r.CostMultiplier, r.EstimatedCostUSD, inTok, outTok, crTok, cwTok)
		nonCachedIn := inTok
		if r.Agent == "codex" {
			nonCachedIn = inTok - crTok - cwTok
			if nonCachedIn < 0 {
				nonCachedIn = 0
			}
		}

		addTok(&rep.TotalTokens, rowTok)
		addCost(&rep.TotalCostUSD, rowCost)
		rep.TotalSessions += r.SessionCount

		tokVal := valOr0(rowTok)
		rep.TokenBreakdown.Input += nonCachedIn
		rep.TokenBreakdown.CacheRead += crTok
		rep.TokenBreakdown.CacheWrite += cwTok
		rep.TokenBreakdown.Output += outTok
		rep.TokenBreakdown.Total += tokVal
		addCost(&rep.TokenBreakdown.SavingsUSD, rowSavings)

		if idx, ok := dayIdx[r.Date]; ok {
			addTok(&rep.Daily[idx].Tokens, rowTok)
			addCost(&rep.Daily[idx].CostUSD, rowCost)
			rep.Daily[idx].Sessions += r.SessionCount
		}

		mName := r.Model
		if mName == "" {
			mName = "(unknown)"
		}
		mi, ok := modelMap[mName]
		if !ok {
			mi = &ModelRankItem{Model: mName}
			modelMap[mName] = mi
		}
		mi.Tokens += tokVal
		addCost(&mi.CostUSD, rowCost)
		mi.Sessions += r.SessionCount
		mi.addMode(r.Speed, rowTok, rowCost)

		ag, ok := agentMap[r.Agent]
		if !ok {
			ag = &AgentSummary{Agent: r.Agent}
			agentMap[r.Agent] = ag
		}
		addTok(&ag.PeriodTokens, rowTok)
		addCost(&ag.PeriodCostUSD, rowCost)
		ag.PeriodSessions += r.SessionCount
	}

	for _, mi := range modelMap {
		if len(mi.Modes) < 2 {
			mi.Modes = nil
		} else {
			sort.Slice(mi.Modes, func(i, j int) bool { return mi.Modes[i].Speed < mi.Modes[j].Speed })
		}
		rep.Models = append(rep.Models, *mi)
	}
	sort.Slice(rep.Models, func(i, j int) bool { return rep.Models[i].Tokens > rep.Models[j].Tokens })

	totalTok := valOr0(rep.TotalTokens)
	for _, ag := range agentMap {
		if totalTok > 0 && ag.PeriodTokens != nil {
			ag.Share = float64(*ag.PeriodTokens) / float64(totalTok)
		}
		rep.Agents = append(rep.Agents, *ag)
	}
	sort.Slice(rep.Agents, func(i, j int) bool { return valOr0(rep.Agents[i].PeriodTokens) > valOr0(rep.Agents[j].PeriodTokens) })

	// Keep active sessions even when the client has not recorded usage.
	startMs := int64(0)
	if startDate != "1970-01-01" {
		if t, err := time.ParseInLocation(time.DateOnly, startDate, b.loc); err == nil {
			startMs = t.UnixMilli()
		}
	}
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, b.loc)
	if err := b.addTopProjects(ctx, rep, *prices, startMs, tomorrow.UnixMilli()); err != nil {
		return nil, err
	}
	return rep, nil
}

type sessionProjectStats struct {
	sess30, proj30 int64
	sess7, proj7   int64
	sess1, proj1   int64
	agentSess30    map[string]int64
	agentProj30    map[string]int64
	agentSess7     map[string]int64
	agentProj7     map[string]int64
	agentSess1     map[string]int64
	agentProj1     map[string]int64
}

func addPeriodRow(w *PeriodWindow, models map[string]int64, model string, rowTok *int64, rowCost *float64, nonCachedIn, crTok, cwTok, outTok int64, rowSavings *float64) {
	addTok(&w.Tokens, rowTok)
	addCost(&w.CostUSD, rowCost)
	tokVal := valOr0(rowTok)
	w.TokenBreakdown.Input += nonCachedIn
	w.TokenBreakdown.CacheRead += crTok
	w.TokenBreakdown.CacheWrite += cwTok
	w.TokenBreakdown.Output += outTok
	w.TokenBreakdown.Total += tokVal
	addCost(&w.TokenBreakdown.SavingsUSD, rowSavings)
	if model != "" && tokVal > 0 {
		models[model] += tokVal
	}
}

func (b *Builder) querySessionProjectStats(ctx context.Context, periodStartMs, weekStartMs, todayStartMs int64) sessionProjectStats {
	s := sessionProjectStats{
		agentSess30: map[string]int64{},
		agentProj30: map[string]int64{},
		agentSess7:  map[string]int64{},
		agentProj7:  map[string]int64{},
		agentSess1:  map[string]int64{},
		agentProj1:  map[string]int64{},
	}

	_ = b.store.DB().QueryRowContext(ctx, `
SELECT COUNT(*),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')),
       COUNT(*) FILTER (WHERE updated_at >= ?),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')) FILTER (WHERE updated_at >= ?),
       COUNT(*) FILTER (WHERE updated_at >= ?),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')) FILTER (WHERE updated_at >= ?)
FROM sessions WHERE updated_at >= ?`, weekStartMs, weekStartMs, todayStartMs, todayStartMs, periodStartMs).Scan(
		&s.sess30, &s.proj30, &s.sess7, &s.proj7, &s.sess1, &s.proj1,
	)

	rows, err := b.store.DB().QueryContext(ctx, `
SELECT agent,
       COUNT(*) FILTER (WHERE updated_at >= ?),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')) FILTER (WHERE updated_at >= ?),
       COUNT(*) FILTER (WHERE updated_at >= ?),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')) FILTER (WHERE updated_at >= ?),
       COUNT(*) FILTER (WHERE updated_at >= ?),
       COUNT(DISTINCT NULLIF(COALESCE(repo_root, cwd, ''), '')) FILTER (WHERE updated_at >= ?)
FROM sessions GROUP BY agent`, periodStartMs, periodStartMs, weekStartMs, weekStartMs, todayStartMs, todayStartMs)
	if err != nil {
		return s
	}
	defer rows.Close()
	for rows.Next() {
		var ag string
		var s30, p30, s7, p7, s1, p1 int64
		if rows.Scan(&ag, &s30, &p30, &s7, &p7, &s1, &p1) == nil {
			s.agentSess30[ag] = s30
			s.agentProj30[ag] = p30
			s.agentSess7[ag] = s7
			s.agentProj7[ag] = p7
			s.agentSess1[ag] = s1
			s.agentProj1[ag] = p1
		}
	}
	return s
}

func (b *Builder) addTopProjects(ctx context.Context, rep *UsageReport, prices priceTable, startMs, endMs int64) error {
	// Group the selected facts before pricing. A session can contribute several
	// models and rates, but only its first group contributes to the session count.
	rows, err := b.store.DB().QueryContext(ctx, `
WITH scoped AS (
    SELECT session_id, COALESCE(model,'') AS model, cost_multiplier,
           `+index.EventTokensSQL+` AS tok, `+index.RecordedUSDSQL+` AS usd,
           input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
    FROM usage_events
    WHERE date_local BETWEEN ? AND ? AND (? = '' OR host_id = ?) AND (? = '' OR agent = ?)
), rates AS (
    SELECT session_id, model, cost_multiplier, ROW_NUMBER() OVER (PARTITION BY session_id) AS n,
           SUM(tok) AS tokens, SUM(usd) AS charge, SUM(input_tokens) AS i, SUM(output_tokens) AS o,
           SUM(cache_read_tokens) AS r, SUM(cache_write_tokens) AS w
    FROM scoped GROUP BY session_id, model, cost_multiplier, usd IS NULL
)
SELECT COALESCE(NULLIF(s.repo_root,''),NULLIF(s.cwd,''),'(unknown)') AS project,
       s.agent, COALESCE(g.model,''), COALESCE(g.cost_multiplier,1),
       SUM(COALESCE(g.n,1)=1), COALESCE(SUM(g.tokens),0), SUM(g.charge),
       COALESCE(SUM(g.i),0), COALESCE(SUM(g.o),0), COALESCE(SUM(g.r),0), COALESCE(SUM(g.w),0)
FROM sessions s LEFT JOIN rates g USING(session_id)
WHERE (g.session_id IS NOT NULL OR (s.updated_at >= ? AND s.updated_at < ?))
  AND (? = '' OR s.host_id = ?) AND (? = '' OR s.agent = ?)
GROUP BY project, s.agent, g.model, g.cost_multiplier, g.charge IS NULL`,
		rep.StartDate, rep.EndDate, rep.HostFilter, rep.HostFilter, rep.AgentFilter, rep.AgentFilter,
		startMs, endMs, rep.HostFilter, rep.HostFilter, rep.AgentFilter, rep.AgentFilter)
	if err != nil {
		return err
	}
	defer rows.Close()
	projects := map[string]*ProjectRankItem{}
	for rows.Next() {
		var project, agent, model string
		var multiplier float64
		var recorded *float64
		var sessions, tokens, input, output, read, write int64
		if err := rows.Scan(&project, &agent, &model, &multiplier, &sessions, &tokens, &recorded,
			&input, &output, &read, &write); err != nil {
			return err
		}
		item := projects[project]
		if item == nil {
			item = &ProjectRankItem{Project: project}
			projects[project] = item
		}
		item.Sessions += sessions
		item.Tokens += tokens
		cost, _ := prices.estimateRowCost(agent, model, multiplier, recorded, input, output, read, write)
		addCost(&item.CostUSD, cost)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range projects {
		if p.Project != "(unknown)" {
			rep.TotalProjects++
		}
		rep.Projects = append(rep.Projects, *p)
	}
	sort.Slice(rep.Projects, func(i, j int) bool {
		a, b := rep.Projects[i], rep.Projects[j]
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		if a.Sessions != b.Sessions {
			return a.Sessions > b.Sessions
		}
		return a.Project < b.Project
	})
	rep.Projects = rep.Projects[:min(12, len(rep.Projects))]
	return nil
}

// WriteAtomic writes the precomputed snapshot via temp-file + rename so readers never see partial JSON.
func (b *Builder) WriteAtomic(ctx context.Context) (*MenuBarSnapshot, error) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	snap, err := b.Build(ctx)
	if err != nil {
		return nil, err
	}
	if b.path == "" {
		return snap, nil
	}
	if err := os.MkdirAll(filepath.Dir(b.path), 0o755); err != nil {
		return nil, err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	tmp := b.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, b.path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return snap, nil
}

func addTok(dst **int64, v *int64) {
	if v == nil {
		return
	}
	if *dst == nil {
		n := *v
		*dst = &n
		return
	}
	**dst += *v
}

func addCost(dst **float64, v *float64) {
	if v == nil {
		return
	}
	if *dst == nil {
		f := *v
		*dst = &f
		return
	}
	**dst += *v
}

func valOr0(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func topMapKey(m map[string]int64) string {
	bestKey := ""
	bestVal := int64(0)
	for k, v := range m {
		if v > bestVal || (v == bestVal && k < bestKey) {
			bestKey = k
			bestVal = v
		}
	}
	return bestKey
}

func sumRowTokens(r index.DailyUsageRow) *int64 {
	// Prefer precomputed total_tokens from usage_daily, which already respects input_includes_cache.
	if r.TotalTokens != nil {
		v := *r.TotalTokens
		return &v
	}
	fields := []*int64{r.InputTokens, r.OutputTokens}
	if r.Agent != "codex" {
		fields = append(fields, r.CacheReadTokens, r.CacheWriteTokens)
	}
	var total int64
	has := false
	for _, p := range fields {
		if p != nil {
			total += *p
			has = true
		}
	}
	if !has {
		return nil
	}
	return &total
}
