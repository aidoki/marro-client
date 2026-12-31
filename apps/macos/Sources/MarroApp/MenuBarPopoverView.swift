import SwiftUI
import AppKit
import MarroCoreKit

@MainActor @Observable final class MenuVisibility {
    let quotaPointer = QuotaPointer()
    var session: UUID?
    var shortcutAvailable = true
}

struct WeekendLegend: View {
    static let tint = Color.orange.opacity(0.22)

    var body: some View {
        HStack(spacing: 4) {
            RoundedRectangle(cornerRadius: 2).fill(Self.tint).frame(width: 9, height: 9)
            Text(L("周末")).font(.caption2).foregroundStyle(.secondary)
        }
    }
}

struct MenuBarPopoverView: View {
    @ObservedObject var cache: SnapshotCache
    let visibility: MenuVisibility
    let onQuickSearch: () -> Void
    let onRetrySync: () -> Void
    let onOpenBriefings: () -> Void
    let onOpenProvider: (Provider) -> Void

    @AppStorage("menu.providerQuota") private var providerQuota = false
    @AppStorage("menu.periodDays") private var periodDays: Int = 30
    @State private var selectedAgent: String = "" // "" = 总览
    @State private var hoveredDate: String?
    @State private var hoveredHour: Int?
    @State private var hoveringBriefing = false

    private var activeDays: Int { [1, 7, 30].contains(periodDays) ? periodDays : 30 }

    private static let agentAccents: [String: Color] = [
        "codex": Color(red: 0.18, green: 0.63, blue: 0.52),
        "claude": Color(red: 0.85, green: 0.47, blue: 0.34),
        "agy": Color(red: 0.31, green: 0.55, blue: 0.97),
        "opencode": Color(red: 0.31, green: 0.55, blue: 0.97),
        "dsh": Color(red: 0.43, green: 0.49, blue: 0.97),
        "pi": Color(red: 0.60, green: 0.44, blue: 0.91),
        "workbuddy": Color(red: 0.83, green: 0.61, blue: 0.24),
    ]

    var body: some View {
        let snap = cache.snapshot
        let viewData = activeData(for: snap)

        VStack(spacing: 0) {
            // 1. Agent selection
            if providerQuota {
                ProviderStrip(pointer: visibility.quotaPointer, open: onOpenProvider)
                    .onChange(of: visibility.session) {
                        if visibility.session != nil { ProviderAccounts.shared.refresh() }
                    }
            } else {
                agentTabStrip(snap: snap)
                Divider()
            }

            ScrollView(.vertical, showsIndicators: false) {
                VStack(alignment: .leading, spacing: 10) {
                    // 2. Header + QuickSearch
                    headerRow(snap: snap, view: viewData)
                    syncFeedback(snap)
                    TokenComparison(tokens: viewData.periodTokens, days: viewData.periodDays, menuSession: visibility.session)
                    Divider()

                    // 3. 2x2 Key Metrics Grid (Tokens, Est. Cost, Sessions / Projects, Briefing)
                    metricsGrid(snap: snap, view: viewData)

                    // 4. Token Type Breakdown Bar + Legend + Cache Savings
                    if viewData.breakdown.total > 0 {
                        tokenBreakdownSection(viewData.breakdown)
                    }

                    // 5. Daily 30-day Mini Bar Chart (interactive hover readout)
                    if !viewData.daily.isEmpty {
                        dailyChartSection(view: viewData)
                    }

                    // 6. Hourly Heatmap (1d) or Recent Windows (7d / 30d) + Top Model
                    if activeDays == 1 {
                        hourlyHeatmapSection(view: viewData)
                    } else {
                        recentWindowsSection(snap: snap, view: viewData)
                    }

                    // 7. Enabled Host Coverage Strip (Local Mac + SSH remotes)
                    hostCoverageSection(snap: snap)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
            }
            .modifier(MenuScrollEdges())
            .frame(maxHeight: .infinity)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .onChange(of: viewData.details, initial: true) { _, details in
            MenuShortcuts.shared.updateUsage(title: details.title, rows: details.rows)
        }
        .onChange(of: periodDays) { _, _ in
            hoveredDate = nil
            hoveredHour = nil
        }
    }

    // MARK: - View Data Projection (Overview vs Single Agent)

    private struct Details: Equatable {
        let title: String
        let days: [DailyPoint]
        let hours: [HourlyPoint]
        var rows: [String] { hours.isEmpty ? days.map(\.menuDetail) : hours.map(\.menuDetail) }
    }

    private struct ActiveViewData {
        let title: String
        let accent: Color
        let periodDays: Int
        let periodStart: String
        let periodEnd: String
        let periodTokens: Int64?
        let periodCostUSD: Double?
        let periodSessions: Int64
        let periodProjects: Int64
        let todayTokens: Int64?
        let todayCostUSD: Double?
        let todaySessions: Int64
        let currentWeek: WindowSummary?
        let previousWeek: WindowSummary?
        let topModel: String?
        let breakdown: TokenBreakdown
        let daily: [DailyPoint]
        let todayHourly: [HourlyPoint]

        var details: Details {
            let range = todayHourly.isEmpty ? L("近 %@ 天", periodDays) : periodEnd
            return Details(title: title + " · " + range, days: daily, hours: todayHourly)
        }
    }

    private func activeData(for snap: MenuBarSnapshot) -> ActiveViewData {
        let days = activeDays
        let agents = snap.agents ?? []
        if !providerQuota, !selectedAgent.isEmpty, let ag = agents.first(where: { $0.agent == selectedAgent }) {
            let allDaily = ag.daily ?? []
            let slicedDaily = days == 1 ? [] : Array(allDaily.suffix(days))
            let win = ag.windows?[String(days)]
            return ActiveViewData(
                title: MarroFormat.agentDisplayName(ag.agent),
                accent: Self.agentAccents[ag.agent] ?? .accentColor,
                periodDays: win?.days ?? days,
                periodStart: win?.startDate ?? (days == 1 ? snap.todayDate : (slicedDaily.first?.date ?? snap.periodStart ?? "")),
                periodEnd: win?.endDate ?? snap.periodEnd ?? snap.todayDate,
                periodTokens: win != nil ? win?.tokens : fallbackTokens(days: days, today: ag.todayTokens, period: ag.periodTokens, daily: slicedDaily),
                periodCostUSD: win != nil ? win?.costUSD : fallbackCost(days: days, today: ag.todayCostUSD, period: ag.periodCostUSD, daily: slicedDaily),
                periodSessions: win?.sessions ?? (days == 1 ? ag.todaySessions : ag.periodSessions),
                periodProjects: win?.projects ?? ag.periodProjects,
                todayTokens: ag.todayTokens,
                todayCostUSD: ag.todayCostUSD,
                todaySessions: ag.todaySessions,
                currentWeek: ag.currentWeek,
                previousWeek: ag.previousWeek,
                topModel: win != nil ? win?.topModel : ag.topModel,
                breakdown: win?.tokenBreakdown ?? (days == 30 ? (ag.tokenBreakdown ?? .empty) : .empty),
                daily: slicedDaily,
                todayHourly: days == 1 ? HourlyPoint.day(ag.todayHourly ?? []) : []
            )
        }
        let allDaily = snap.daily ?? []
        let slicedDaily = days == 1 ? [] : Array(allDaily.suffix(days))
        let win = snap.windows?[String(days)]
        return ActiveViewData(
            title: L("总览"),
            accent: Color.accentColor,
            periodDays: win?.days ?? days,
            periodStart: win?.startDate ?? (days == 1 ? snap.todayDate : (slicedDaily.first?.date ?? snap.periodStart ?? "")),
            periodEnd: win?.endDate ?? snap.periodEnd ?? snap.todayDate,
            periodTokens: win != nil ? win?.tokens : fallbackTokens(days: days, today: snap.todayTokens, period: snap.periodTokens ?? snap.weekTokens, daily: slicedDaily),
            periodCostUSD: win != nil ? win?.costUSD : fallbackCost(days: days, today: snap.todayCostUSD, period: snap.periodCostUSD ?? snap.weekCostUSD, daily: slicedDaily),
            periodSessions: win?.sessions ?? (days == 1 ? (snap.todaySessions ?? 0) : (snap.periodSessions ?? 0)),
            periodProjects: win?.projects ?? (snap.periodProjects ?? 0),
            todayTokens: snap.todayTokens,
            todayCostUSD: snap.todayCostUSD,
            todaySessions: snap.todaySessions ?? 0,
            currentWeek: snap.currentWeek,
            previousWeek: snap.previousWeek,
            topModel: win != nil ? win?.topModel : snap.topModel,
            breakdown: win?.tokenBreakdown ?? (days == 30 ? (snap.tokenBreakdown ?? .empty) : .empty),
            daily: slicedDaily,
            todayHourly: days == 1 ? HourlyPoint.day(snap.todayHourly ?? []) : []
        )
    }

    private func fallbackTokens(days: Int, today: Int64?, period: Int64?, daily: [DailyPoint]) -> Int64? {
        if days == 1 { return today }
        if days == 30 { return period }
        let vals = daily.compactMap(\.tokens)
        return vals.isEmpty ? nil : vals.reduce(0, +)
    }

    private func fallbackCost(days: Int, today: Double?, period: Double?, daily: [DailyPoint]) -> Double? {
        if days == 1 { return today }
        if days == 30 { return period }
        let vals = daily.compactMap(\.costUSD)
        return vals.isEmpty ? nil : vals.reduce(0, +)
    }

    private func windowTokens(windows: [String: PeriodWindow]?, today: Int64?, period: Int64?, daily: [DailyPoint]?) -> Int64 {
        let days = activeDays
        if let win = windows?[String(days)] {
            return win.tokens ?? 0
        }
        let sliced = days == 1 ? [] : Array((daily ?? []).suffix(days))
        return fallbackTokens(days: days, today: today, period: period, daily: sliced) ?? 0
    }

    // MARK: - Sections

    private func agentTabStrip(snap: MenuBarSnapshot) -> some View {
        let agents = snap.agents ?? []
        let totalTokens = windowTokens(windows: snap.windows, today: snap.todayTokens, period: snap.periodTokens, daily: snap.daily)
        let columns = Array(repeating: GridItem(.flexible(), spacing: 4), count: agents.count > 3 ? 3 : 4)
        return LazyVGrid(columns: columns, spacing: 4) {
            agentTabButton(
                id: "",
                label: L("总览"),
                icon: "house.fill",
                share: totalTokens > 0 ? 1.0 : 0.0,
                accent: .accentColor
            )
            ForEach(agents) { ag in
                let agTokens = windowTokens(windows: ag.windows, today: ag.todayTokens, period: ag.periodTokens, daily: ag.daily)
                let share = totalTokens > 0 ? Double(agTokens) / Double(totalTokens) : 0.0
                agentTabButton(
                    id: ag.agent,
                    label: shortAgentName(ag.agent),
                    icon: agentIcon(ag.agent),
                    share: share,
                    accent: Self.agentAccents[ag.agent] ?? .accentColor
                )
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
    }

    private func agentTabButton(id: String, label: String, icon: String, share: Double, accent: Color) -> some View {
        let isSelected = selectedAgent == id
        return Toggle(isOn: Binding(
            get: { selectedAgent == id },
            set: { _ in
                selectedAgent = id
                hoveredDate = nil
                hoveredHour = nil
            }
        )) {
            VStack(spacing: 3) {
                if !id.isEmpty, let image = NSImage(named: id == "agy" ? "antigravity" : id) {
                    Image(nsImage: image).renderingMode(.original).resizable().scaledToFit()
                        .frame(width: 18, height: 18)
                } else if id == "pi" {
                    Text("π").font(.system(size: 17, weight: .semibold, design: .serif)).frame(height: 18)
                } else {
                    Image(systemName: icon).font(.system(size: 13, weight: .medium)).frame(height: 18)
                }
                Text(label)
                    .font(.system(size: 10.5, weight: .medium))
                    .lineLimit(1)
                GeometryReader { geo in
                    ZStack(alignment: .leading) {
                        Capsule()
                            .fill(isSelected ? Color.white.opacity(0.28) : Color.primary.opacity(0.12))
                        Capsule()
                            .fill(isSelected ? Color.white.opacity(0.95) : accent)
                            .frame(width: max(0, geo.size.width * CGFloat(min(1, max(0, share)))))
                    }
                }
                .frame(width: 40, height: 2.5)
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 3)
        }
        .toggleStyle(.button)
    }

    @ViewBuilder private func syncFeedback(_ snapshot: MenuBarSnapshot) -> some View {
        switch cache.manualSync {
        case .idle: EmptyView()
        case .running:
            HStack {
                ProgressView().controlSize(.small)
                Text(L("正在同步…"))
            }
        case .failed(let reason):
            VStack(alignment: .leading, spacing: 4) {
                HStack {
                    Label(L("手动同步失败"), systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.orange)
                    Spacer()
                    Button(L("重试"), action: onRetrySync).controlSize(.small)
                }
                Text(reason).fixedSize(horizontal: false, vertical: true)
                if snapshot.generatedAt > 0 {
                    Text(L("当前显示 %@ 的数据", MarroFormat.shortTime(fromUnixMs: snapshot.generatedAt)))
                        .foregroundStyle(.secondary)
                }
            }.font(.callout)
        case .completed:
            let hosts = snapshot.hosts.filter(\.enabled)
            let failed = hosts.filter { $0.status == "offline" || $0.status == "error" }
            if !failed.isEmpty {
                Label(L("有 %@ 台主机未同步，请查看主机状态。", failed.count), systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.orange)
            } else if hosts.contains(where: { $0.status == "syncing" }) {
                Text(L("正在同步…"))
            } else {
                Label(L("同步完成"), systemImage: "checkmark.circle")
            }
        }
    }

    private func headerRow(snap: MenuBarSnapshot, view: ActiveViewData) -> some View {
        return HStack(alignment: .center, spacing: 6) {
            VStack(alignment: .leading, spacing: 2) {
                Text(view.title)
                    .font(.system(size: 15, weight: .semibold))
                Text(snap.generatedAt > 0 ? L("更新于 %@", MarroFormat.relativeTime(fromUnixMs: snap.generatedAt)) : L("等待同步…"))
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Picker(L("时间窗口"), selection: $periodDays) {
                Text(L("1 天")).tag(1)
                Text(L("7 天")).tag(7)
                Text(L("30 天")).tag(30)
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .controlSize(.small)
            .fixedSize(horizontal: true, vertical: false)

            Button(L("搜索"), systemImage: "magnifyingglass", action: onQuickSearch)
                .labelStyle(.iconOnly)
                .controlSize(.small)
                .help(visibility.shortcutAvailable ? L("跨端秒搜 (⇧⌘M)") : L("⇧⌘M 不可用，请从 Marro 菜单选择「搜索会话」。"))
        }
    }

    private func metricsGrid(snap: MenuBarSnapshot, view: ActiveViewData) -> some View {
        let isSingleDay = view.periodDays == 1
        let tokens = metricCell(
            label: isSingleDay ? L("今日 Token") : L("近 %@ 天 Token", view.periodDays),
            value: MarroFormat.tokens(view.periodTokens),
            sub: isSingleDay ? shortMD(view.periodEnd) : L("今日 %@", MarroFormat.tokens(view.todayTokens))
        )
        let cost = metricCell(
            label: isSingleDay ? L("今日估算费用") : L("近 %@ 天估算费用", view.periodDays),
            value: MarroFormat.usd(view.periodCostUSD),
            sub: isSingleDay ? L("按已知价格估算") : (view.todayCostUSD != nil ? L("今日 %@", MarroFormat.usd(view.todayCostUSD)) : L("按已知价格估算"))
        )
        return LazyVGrid(columns: [GridItem(.flexible(), spacing: 10), GridItem(.flexible(), spacing: 10)], alignment: .leading, spacing: 10) {
            tokens
            cost
            metricCell(
                label: L("已更新会话 / 项目"),
                value: "\(view.periodSessions) / \(view.periodProjects)",
                sub: isSingleDay ? L("今日更新") : L("今日更新 %@ 个", view.todaySessions)
            )
            briefingCell(snap: snap)
        }
    }

    private func metricCell(label: String, value: String, sub: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .lineLimit(1)
            Text(value)
                .font(.system(size: 16, weight: .bold, design: .rounded))
                .monospacedDigit()
                .foregroundStyle(.primary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
            Text(sub)
                .font(.system(size: 10.5))
                .foregroundStyle(.secondary)
                .lineLimit(1)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .background(Color(nsColor: .controlBackgroundColor).opacity(0.32), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color(nsColor: .separatorColor).opacity(0.45), lineWidth: 0.6))
    }

    private func briefingCell(snap: MenuBarSnapshot) -> some View {
        let unread = snap.unreadMorning
        let sub: String = {
            if unread {
                return L("上次下班后动态")
            }
            if let ts = snap.latestBriefUpdatedAt, ts > 0 {
                return L("更新于 %@", MarroFormat.relativeTime(fromUnixMs: ts))
            }
            return L("查看工作动态")
        }()
        let bgColor: Color = unread
            ? Color.orange.opacity(hoveringBriefing ? 0.16 : 0.09)
            : Color(nsColor: .controlBackgroundColor).opacity(hoveringBriefing ? 0.55 : 0.32)
        let borderColor: Color = unread
            ? Color.orange.opacity(hoveringBriefing ? 0.65 : 0.45)
            : (hoveringBriefing ? Color.accentColor.opacity(0.5) : Color(nsColor: .separatorColor).opacity(0.45))

        return Button(action: onOpenBriefings) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Image(systemName: unread ? "sun.max.fill" : "doc.plaintext")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(unread ? Color.orange : Color.accentColor)
                    Text(L("工作简报"))
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                    Spacer(minLength: 2)
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(.tertiary)
                }
                Text(unread ? L("晨报已就绪") : L("查看简报"))
                    .font(.system(size: 15, weight: .bold, design: .rounded))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
                Text(sub)
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(bgColor, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(borderColor, lineWidth: 0.6))
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .onHover { hoveringBriefing = $0 }
        .help(L("查看上次下班至本次上班的工作动态"))
    }

    private func tokenBreakdownSection(_ b: TokenBreakdown) -> some View {
        let segments: [(String, Int64, Color)] = [
            (L("输入"), b.input, Color(red: 0.45, green: 0.54, blue: 0.73)),
            (L("缓存读取"), b.cacheRead, Color(red: 0.16, green: 0.64, blue: 0.51)),
            (L("缓存写入"), b.cacheWrite, Color(red: 0.68, green: 0.53, blue: 0.86)),
            (L("输出"), b.output, Color(red: 0.31, green: 0.55, blue: 0.97)),
        ].filter { $0.1 > 0 }
        let denom = max(1, segments.reduce(Int64(0)) { $0 + $1.1 })

        return VStack(alignment: .leading, spacing: 5) {
            HStack {
                Text(L("Token 构成"))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                if let sav = b.savingsUSD, sav >= 0.01 {
                    Text(L("缓存节省 %@", MarroFormat.usd(sav)))
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(Color(red: 0.14, green: 0.58, blue: 0.46))
                }
            }
            GeometryReader { geo in
                HStack(spacing: 1.5) {
                    ForEach(segments, id: \.0) { seg in
                        let w = max(3, geo.size.width * CGFloat(Double(seg.1) / Double(denom)))
                        Rectangle()
                            .fill(seg.2)
                            .frame(width: w)
                    }
                }
                .clipShape(Capsule())
            }
            .frame(height: 6.5)

            ViewThatFits(in: .horizontal) {
                HStack(spacing: 10) { legend(segments) }.fixedSize()
                LazyVGrid(columns: [GridItem(.flexible(), alignment: .leading),
                                    GridItem(.flexible(), alignment: .leading)], spacing: 4) {
                    legend(segments)
                }
            }
        }
    }

    private func legend(_ segments: [(String, Int64, Color)]) -> some View {
        ForEach(segments, id: \.0) { seg in
            HStack(spacing: 4) {
                RoundedRectangle(cornerRadius: 1.5).fill(seg.2).frame(width: 6.5, height: 6.5)
                Text("\(seg.0) \(MarroFormat.tokens(seg.1))")
                    .font(.system(size: 10))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .lineLimit(1)
            }
        }
    }

    private func dailyChartSection(view: ActiveViewData) -> some View {
        let highest = view.daily.filter { $0.tokens != nil }.max { ($0.tokens ?? 0) < ($1.tokens ?? 0) }
        let peak = Double(highest?.tokens ?? 0)
        let hovered = view.daily.first { $0.date == hoveredDate }
        let showingPeak = hovered == nil && highest != nil
        let readout: String = {
            guard let item = hovered ?? highest else { return L("Token 用量未知") }
            let text = shortMD(item.date) + " · " + MarroFormat.tokens(item.tokens)
            return showingPeak ? L("峰值：%@", text) : text
        }()

        return VStack(alignment: .leading, spacing: 5) {
            HStack {
                Text(L("%@ 天 · Token", view.daily.count))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                WeekendLegend()
                Spacer()
                Text(readout)
                    .font(.system(size: 11, weight: .semibold))
                    .monospacedDigit()
                    .foregroundStyle(showingPeak ? .secondary : .primary)
            }

            HStack(alignment: .bottom, spacing: 0) {
                ForEach(view.daily) { pt in
                    let raw = Double(pt.tokens ?? 0)
                    let ratio = peak > 0 ? raw / peak : 0
                    let barH: CGFloat = raw > 0 ? max(4, CGFloat(ratio) * 52) : 0
                    let isHovered = hoveredDate == pt.date
                    VStack(spacing: 0) {
                        Spacer(minLength: 0)
                        RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                            .fill(view.accent.opacity(isHovered ? 1.0 : 0.72))
                            .frame(height: barH)
                    }
                    .frame(maxWidth: .infinity, maxHeight: 54)
                    .padding(.horizontal, 1)
                    .background(pt.isWeekend ? WeekendLegend.tint : Color.clear)
                    .contentShape(Rectangle())
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(pt.menuDetail)
                    .help(pt.menuDetail)
                    .onHover { inside in
                        hoveredDate = inside ? pt.date : (hoveredDate == pt.date ? nil : hoveredDate)
                    }
                }
            }
            .frame(height: 54)
            .padding(.bottom, 2)
            .overlay(alignment: .bottom) {
                Divider()
            }
        }
    }

    private func hourlyHeatmapSection(view: ActiveViewData) -> some View {
        let hours = view.todayHourly
        let maxTokens = hours.compactMap(\.tokens).max() ?? 0
        let maxEvents = hours.map(\.events).max() ?? 0
        let hovered = hoveredHour.flatMap { h in hours.first(where: { $0.hour == h }) }

        func level(for pt: HourlyPoint) -> Int {
            if maxTokens > 0 {
                let tok = pt.tokens ?? 0
                guard tok > 0 else { return 0 }
                return min(4, max(1, Int(ceil(Double(tok) * 4.0 / Double(maxTokens)))))
            }
            guard maxEvents > 0, pt.events > 0 else { return 0 }
            return min(4, max(1, Int(ceil(Double(pt.events) * 4.0 / Double(maxEvents)))))
        }

        func shade(_ lv: Int) -> Color {
            lv == 0 ? Color.secondary.opacity(0.12) : view.accent.opacity(Double(lv) / 4.0)
        }

        let highest = hours.max { lhs, rhs in
            maxTokens > 0 ? (lhs.tokens ?? 0) < (rhs.tokens ?? 0) : lhs.events < rhs.events
        }

        func summary(_ pt: HourlyPoint) -> String {
            let amount = maxTokens > 0 ? MarroFormat.tokens(pt.tokens) : L("%@ 条用量", pt.events)
            let cost = pt.costUSD.map { " · " + MarroFormat.usd($0) } ?? ""
            return pt.timeLabel + " · " + amount + cost
        }

        func heatmapRow(range: Range<Int>, startLabel: String, endLabel: String) -> some View {
            HStack(spacing: 4) {
                Text(startLabel)
                    .font(.system(size: 10).monospacedDigit())
                    .foregroundStyle(.secondary)
                    .frame(width: 15, alignment: .leading)
                HStack(spacing: 3) {
                    ForEach(range, id: \.self) { h in
                        let pt = hours[h]
                        let isHovered = hoveredHour == h
                        RoundedRectangle(cornerRadius: 3.5, style: .continuous)
                            .fill(shade(level(for: pt)))
                            .frame(maxWidth: .infinity)
                            .frame(height: 18)
                            .overlay {
                                if isHovered {
                                    RoundedRectangle(cornerRadius: 3.5, style: .continuous)
                                        .stroke(Color.primary, lineWidth: 1.2)
                                }
                            }
                            .contentShape(Rectangle())
                            .onHover { inside in
                                hoveredHour = inside ? h : (hoveredHour == h ? nil : hoveredHour)
                            }
                            .accessibilityElement(children: .ignore)
                            .accessibilityLabel(pt.menuDetail)
                            .help(pt.menuDetail)
                    }
                }
                Text(endLabel)
                    .font(.system(size: 10).monospacedDigit())
                    .foregroundStyle(.secondary)
                    .frame(width: 15, alignment: .trailing)
            }
        }

        return VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 4) {
                Text(maxTokens > 0 ? L("今日分时 · Token") : L("今日分时 · 记录数"))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                if let h = hovered {
                    Text(summary(h))
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(.primary)
                } else if let highest, maxTokens > 0 || maxEvents > 0 {
                    Text(L("峰值：%@", summary(highest)))
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(.secondary)
                } else {
                    HStack(spacing: 3) {
                        Text(L("少"))
                        ForEach(0...4, id: \.self) { lv in
                            RoundedRectangle(cornerRadius: 2).fill(shade(lv)).frame(width: 8, height: 8)
                        }
                        Text(L("多"))
                    }
                    .font(.system(size: 10))
                    .foregroundStyle(.secondary)
                }
            }

            VStack(spacing: 4) {
                heatmapRow(range: 0..<12, startLabel: "00", endLabel: "11")
                heatmapRow(range: 12..<24, startLabel: "12", endLabel: "23")
            }

            if let top = view.topModel, !top.isEmpty {
                Text(L("主要模型：%@", top))
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
    }

    private func recentWindowsSection(snap: MenuBarSnapshot, view: ActiveViewData) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(L("近期窗口"))
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(.secondary)

            windowRow(
                title: L("今日"),
                dates: shortMD(snap.todayDate),
                tokens: view.todayTokens,
                cost: view.todayCostUSD
            )
            if let cw = view.currentWeek {
                windowRow(
                    title: L("本周"),
                    dates: shortRange(cw.startDate, cw.endDate),
                    tokens: cw.tokens,
                    cost: cw.costUSD
                )
            }
            if let pw = view.previousWeek {
                windowRow(
                    title: L("上周"),
                    dates: shortRange(pw.startDate, pw.endDate),
                    tokens: pw.tokens,
                    cost: pw.costUSD
                )
            }
            if let top = view.topModel, !top.isEmpty {
                Text(L("主要模型：%@", top))
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
    }

    private func windowRow(title: String, dates: String, tokens: Int64?, cost: Double?) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(title)
                .font(.system(size: 12, weight: .semibold))
            Text(dates)
                .font(.system(size: 10.5))
                .foregroundStyle(.secondary)
            Spacer()
            Text(windowSummaryText(tokens: tokens, cost: cost))
                .font(.system(size: 12, weight: .semibold))
                .monospacedDigit()
        }
    }

    private func windowSummaryText(tokens: Int64?, cost: Double?) -> String {
        switch (cost, tokens) {
        case let (c?, t?): return "\(MarroFormat.usd(c)) · \(MarroFormat.tokens(t))"
        case let (c?, nil): return MarroFormat.usd(c)
        case let (nil, t?): return MarroFormat.tokens(t)
        case (nil, nil): return "—"
        }
    }

    private func hostCoverageSection(snap: MenuBarSnapshot) -> some View {
        let activeHosts = snap.hosts.filter(\.enabled)
        return VStack(alignment: .leading, spacing: 4) {
            Text(L("主机同步状态"))
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(.secondary)
            ForEach(activeHosts, id: \.hostID) { (host: HostInfo) in
                HStack(spacing: 6) {
                    Circle()
                        .fill(hostColor(host.status))
                        .frame(width: 6.5, height: 6.5)
                    Text(host.label)
                        .font(.system(size: 11.5))
                        .lineLimit(1)
                    Spacer()
                    Text(hostStatusText(host))
                        .font(.system(size: 11))
                        .foregroundStyle(host.status == "ok" ? Color.secondary : Color.orange)
                }
            }
        }
    }

    // MARK: - Helpers

    private func shortAgentName(_ id: String) -> String {
        switch id {
        case "codex": return "Codex"
        case "claude": return "Claude"
        case "agy": return "Agy"
        case "opencode": return "OpenCode"
        case "workbuddy": return "WorkBuddy"
        case "dsh": return "DSH"
        case "pi": return "Pi"
        default: return id
        }
    }

    private func agentIcon(_ id: String) -> String {
        switch id {
        case "codex": return "terminal.fill"
        case "claude": return "sparkles"
        case "agy": return "paperplane.fill"
        default: return "cpu"
        }
    }

    private func shortMD(_ iso: String) -> String {
        let parts = iso.split(separator: "-")
        if parts.count == 3 { return "\(parts[1])/\(parts[2])" }
        return iso
    }

    private func shortRange(_ start: String, _ end: String) -> String {
        guard !start.isEmpty, !end.isEmpty else { return "—" }
        return "\(shortMD(start)) – \(shortMD(end))"
    }

    private func hostColor(_ status: String) -> Color {
        switch status {
        case "ok": return .green
        case "offline": return .orange
        case "error": return .red
        default: return .gray
        }
    }

    private func hostStatusText(_ host: HostInfo) -> String {
        switch host.status {
        case "ok": return MarroFormat.relativeTime(fromUnixMs: host.lastSyncAt)
        case "offline": return L("离线 · %@", MarroFormat.relativeTime(fromUnixMs: host.lastSyncAt))
        case "syncing": return L("采集中")
        case "error": return L("采集失败")
        default: return L("同步中")
        }
    }
}

struct TokenComparison: View {
    let tokens: Int64?
    var days: Int? = nil
    var menuSession: UUID? = nil
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.appearsActive) private var windowActive
    @State private var hovered = false
    @AccessibilityFocusState private var focused: Bool
    private static let catalog: [TokenAnalogy] = {
        guard let url = Bundle.main.url(forResource: "token-analogies-" + MarroLanguage.catalog, withExtension: "json"),
              let data = try? Data(contentsOf: url) else { return [] }
        return (try? TokenAnalogy.catalog(from: data)) ?? []
    }()
    @State private var seed = Double.random(in: 0..<1)
    @State private var step = 0

    private func advance() {
        withAnimation(reduceMotion ? nil : .easeInOut(duration: 0.28)) {
            step += 1
        }
    }

    var body: some View {
        let candidates = TokenAnalogy.candidates(from: Self.catalog, tokens: tokens ?? 0)
        if let tokens, !candidates.isEmpty {
            let start = Int(seed * Double(candidates.count))
            let current = candidates[(start + step) % candidates.count]
            let comparison = current.comparison(tokens: tokens)
            let visible = days == nil ? windowActive : menuSession != nil
            let rotate = visible && !hovered && !focused && !reduceMotion && candidates.count > 1
            let period = days.map { $0 == 1 ? L("今日") : L("近 %@ 天", $0) }
            Button(action: advance) {
                HStack(spacing: 8) {
                    Image(systemName: current.isQuantity ? "number" : "book")
                    VStack(alignment: .leading, spacing: 1) {
                        if let period {
                            Text(period).font(.system(size: 10))
                        }
                        // Reserve one line so the moving pages never change the menu layout.
                        Text(comparison)
                            .lineLimit(1)
                            .hidden()
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .overlay(alignment: .leading) {
                                ZStack(alignment: .leading) {
                                    Text(comparison)
                                        .lineLimit(1)
                                        .id(current.title)
                                        .transition(.asymmetric(insertion: .move(edge: .bottom), removal: .move(edge: .top)))
                                }
                            }
                            .clipped()
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .font(.caption)
            .foregroundStyle(.secondary)
            .accessibilityLabel(Text([period, comparison].compactMap { $0 }.joined(separator: " · ")))
            .accessibilityHint(Text(L("换个 Token 类比")))
            .help(L("换个 Token 类比") + "\n" + comparison + "\n" + current.detail)
            .onHover { hovered = $0 }
            .accessibilityFocused($focused)
            .onChange(of: menuSession) { _, session in
                hovered = false
                if session != nil { step += 1 }
            }
            .task(id: rotate) {
                guard rotate else { return }
                while !Task.isCancelled {
                    do { try await Task.sleep(for: .seconds(5)) } catch { return }
                    advance()
                }
            }
        }
    }
}

private struct MenuScrollEdges: ViewModifier {
    @State private var edges: Edge.Set = []

    func body(content: Content) -> some View {
        content
            .onScrollGeometryChange(for: Edge.Set.self) { geometry in
                var hidden: Edge.Set = []
                if geometry.visibleRect.minY > 0 { hidden.insert(.top) }
                if geometry.visibleRect.maxY < geometry.contentSize.height { hidden.insert(.bottom) }
                return hidden
            } action: { _, hidden in
                edges = hidden
            }
            .mask {
                VStack(spacing: 0) {
                    if edges.contains(.top) { fade(from: .top, to: .bottom) }
                    Color.black
                    if edges.contains(.bottom) { fade(from: .bottom, to: .top) }
                }
            }
    }

    private func fade(from start: UnitPoint, to end: UnitPoint) -> some View {
        LinearGradient(colors: [.clear, .black], startPoint: start, endPoint: end)
            .frame(height: 20)
    }
}
