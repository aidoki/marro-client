import AppKit
import SwiftUI
import UniformTypeIdentifiers
import MarroCoreKit

enum WorkspaceTab: String, CaseIterable, Identifiable {
    case usage = "用量统计"
    case accounts = "用量与余额"
    case projects = "项目"
    case sessions = "会话"
    case smartGroups = "智能组"
    case insights = "洞察"
    case timeline = "时间线"
    case briefings = "简报"
    case toolbox = "工具箱"
    case settings = "设置"

    static let libraryTabs: [WorkspaceTab] = [.sessions, .projects, .smartGroups]
    var sidebarTab: WorkspaceTab { Self.libraryTabs.contains(self) ? .sessions : self }

    var id: String { rawValue }
    var icon: String {
        switch self {
        case .usage: return "chart.bar.xaxis"
        case .accounts: return "gauge.with.dots.needle.67percent"
        case .projects: return "folder"
        case .smartGroups: return "folder.badge.gearshape"
        case .sessions: return "bubble.left.and.bubble.right"
        case .insights: return "chart.xyaxis.line"
        case .timeline: return "clock.arrow.circlepath"
        case .briefings: return "doc.plaintext"
        case .toolbox: return "wrench.and.screwdriver"
        case .settings: return "gearshape"
        }
    }
}

@MainActor
private final class WorkspaceRouter: ObservableObject {
    let libraryCache = SessionLibraryCache()
    let usage = UsageBrowser()
    private(set) var insights = InsightsBrowser()
    private(set) var timeline = TimelineBrowser()
    @Published var selectedTab: WorkspaceTab {
        didSet {
            let scope = SessionVisibility.read()
            if insights.visibility != scope { insights = InsightsBrowser(visibility: scope) }
            if timeline.visibility != scope { timeline = TimelineBrowser(visibility: scope) }
        }
    }
    @Published var inspectedSessionID: String?
    @Published var groupDraft: SmartGroup?
    @Published var promptRequest = 0
    @Published var report: ReportNotice?
    @Published var readingID: String?
    @Published var provider: Provider?
    @Published var morningRequest = 0

    init(tab: WorkspaceTab, sessionID: String? = nil) {
        self.selectedTab = tab
        self.inspectedSessionID = sessionID
    }
}

/// Manages the on-demand main workspace window.
/// Window is NEVER created at app launch; closing it destroys the NSWindow and drops the SwiftUI tree
/// so idle memory returns immediately to menu-bar-only levels.
@MainActor
final class WorkspaceWindowController: NSObject, NSWindowDelegate {
    private static let frameName = "Marro.Workspace"
    private var window: NSWindow?
    private var router: WorkspaceRouter?
    private let client: UnixSocketClient
    private let cache: SnapshotCache
    private let coreManager: CoreProcessManager

    private let onQuickSearch: () -> Void

    init(client: UnixSocketClient, cache: SnapshotCache, coreManager: CoreProcessManager,
         onQuickSearch: @escaping () -> Void) {
        self.onQuickSearch = onQuickSearch
        self.client = client
        self.cache = cache
        self.coreManager = coreManager
        super.init()
    }

    var visibleReportID: String? {
        guard NSApp.isActive, window?.isKeyWindow == true, router?.selectedTab == .briefings else { return nil }
        return router?.readingID
    }

    func reopen() {
        guard let window else { open(tab: .usage); return }
        if NSApp.activationPolicy() != .regular {
            NSApp.setActivationPolicy(.regular)
        }
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func open(tab: WorkspaceTab, sessionID: String? = nil, prompts: Bool = false, report: ReportNotice? = nil, provider: Provider? = nil) {
        if window != nil, let router {
            router.report = report
            router.provider = provider
            if prompts { router.promptRequest += 1 }
            if tab == .briefings && report == nil && cache.snapshot.unreadMorning {
                router.morningRequest += 1
            }
            router.selectedTab = tab
            if let sessionID {
                router.inspectedSessionID = sessionID
            }
            reopen()
            return
        }

        let newRouter = WorkspaceRouter(tab: tab, sessionID: sessionID)
        newRouter.promptRequest = prompts ? 1 : 0
        newRouter.report = report
        newRouter.provider = provider
        let win = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 960, height: 660),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered,
            defer: true
        )
        win.title = "Marro"
        win.minSize = NSSize(width: 760, height: 520)
        win.isReleasedWhenClosed = false
        win.delegate = self
        let hosting = NSHostingController(
            rootView: WorkspaceRootView(
                client: client,
                cache: cache,
                coreManager: coreManager,
                router: newRouter,
                onQuickSearch: onQuickSearch
            )
        )
        hosting.sizingOptions = []
        win.contentViewController = hosting
        win.setContentSize(NSSize(width: 960, height: 660))
        let restored = win.setFrameUsingName(Self.frameName)
        let titleBar = win.frame.divided(atDistance: 24, from: .maxYEdge).slice
        if !restored || !NSScreen.screens.contains(where: { $0.visibleFrame.intersection(titleBar).width >= 80 }) {
            win.center()
        }
        win.setFrameAutosaveName(Self.frameName)
        self.router = newRouter
        self.window = win
        if NSApp.activationPolicy() != .regular {
            NSApp.setActivationPolicy(.regular)
        }
        win.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func windowWillClose(_ notification: Notification) {
        window?.saveFrame(usingName: Self.frameName)
        window?.setFrameAutosaveName("")
        window?.contentViewController = nil
        window = nil
        router = nil
        DispatchQueue.main.async { [weak self] in
            guard let self, self.window == nil else { return }
            if NSApp.activationPolicy() != .accessory {
                NSApp.setActivationPolicy(.accessory)
            }
        }
    }
}

private struct WorkspaceRootView: View {
    let client: UnixSocketClient
    @ObservedObject var cache: SnapshotCache
    @ObservedObject var coreManager: CoreProcessManager
    @ObservedObject var router: WorkspaceRouter
    let onQuickSearch: () -> Void
    @AppStorage("workspace.showsSidebar") private var showsSidebar = true

    private func sidebarRow(_ tab: WorkspaceTab) -> some View {
        let selected = router.selectedTab.sidebarTab == tab
        return HStack(spacing: 8) {
            Image(systemName: tab.icon)
                .fontWeight(.medium)
                .frame(width: 18)
                .accessibilityHidden(true)
            Text(L(tab.rawValue))
                .fontWeight(selected ? .semibold : .regular)
                .lineLimit(2)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.leading, 10)
        .padding(.trailing, 6)
        .padding(.vertical, 7)
        .foregroundStyle(selected ? Color.accentColor : Color.primary)
        .background(RoundedRectangle(cornerRadius: 7).fill(selected ? Color.accentColor.opacity(0.16) : .clear))
        .padding(.vertical, 2)
        .frame(maxHeight: .infinity)
        // Cover the system highlight across the full selection while List owns focus and selection.
        .background(Color(nsColor: .controlBackgroundColor))
        .listRowInsets(EdgeInsets(top: 0, leading: -6, bottom: 0, trailing: -6))
        .tag(tab)
    }

    var body: some View {
        HSplitView {
            if showsSidebar {
                VStack(spacing: 0) {
                    List(selection: Binding<WorkspaceTab?>(
                        get: { router.selectedTab.sidebarTab },
                        set: { tab in
                            guard let tab, tab != router.selectedTab.sidebarTab else { return }
                            router.report = nil
                            router.provider = nil
                            router.promptRequest = 0
                            router.groupDraft = nil
                            router.selectedTab = tab
                        }
                    )) {
                        ForEach(WorkspaceTab.allCases.filter { $0.sidebarTab == $0 }) { tab in
                            sidebarRow(tab)
                        }
                    }
                    .listStyle(.sidebar)
                    .scrollContentBackground(.hidden)
                    Divider().padding(.horizontal, 10).padding(.vertical, 4)
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 5) {
                            Circle()
                                .fill(coreManager.isRunning ? Color.green : Color.orange)
                                .frame(width: 6, height: 6)
                            Text(coreManager.isRunning ? L("本地服务运行中") : L("本地服务未连接"))
                        }
                        .foregroundStyle(.secondary)
                        let enabledHosts = cache.snapshot.hosts.filter(\.enabled).count
                        if enabledHosts > 0 {
                            Text(L("已配置 %@ 台主机", enabledHosts)).foregroundStyle(.tertiary)
                        }
                    }
                    .font(.caption2)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 18).padding(.bottom, 14)
                }
                .frame(minWidth: 176, maxWidth: 210)
                .background(Color(nsColor: .controlBackgroundColor))
                .layoutPriority(-1)
            }

            Group {
                switch router.selectedTab {
                case .accounts:
                    AccountsPage(focus: router.provider)
                case .usage:
                    UsageWorkspaceView(client: client, cache: cache, browser: router.usage)
                case .insights:
                    SessionInsightsPage(client: client, browser: router.insights) { router.inspectedSessionID = $0 }
                case .smartGroups, .projects, .sessions:
                    SessionLibraryView(tab: $router.selectedTab, client: client, libraryCache: router.libraryCache,
                                       hosts: cache.snapshot.hosts, pending: $router.groupDraft) { router.inspectedSessionID = $0 }
                case .timeline:
                    TimelineWorkspaceView(client: client, browser: router.timeline, onSelectSession: { router.inspectedSessionID = $0 })
                case .briefings:
                    BriefingsReaderView(
                        client: client,
                        cache: cache,
                        morningRequest: router.morningRequest,
                        requestedReport: router.report,
                        selectedID: $router.readingID,
                        onSelectSession: { router.inspectedSessionID = $0 }
                    ).id(router.report)
                case .toolbox:
                    ToolboxPage(client: client, promptRequest: router.promptRequest)
                case .settings:
                    SettingsWorkspaceView(client: client, coreManager: coreManager, cache: cache)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Color(nsColor: .windowBackgroundColor))
            .onReceive(NotificationCenter.default.publisher(for: .reviewUpdated)) { _ in
                router.timeline.reviewUpdated()
            }
            .sheet(item: Binding(
                get: { router.inspectedSessionID.map(IdentifiedString.init) },
                set: { router.inspectedSessionID = $0?.value }
            )) { item in
                SessionDetailSheet(client: client, sessionID: item.value)
            }
        }
        .toolbar {
            ToolbarItem(placement: .navigation) {
                Button(L("切换侧边栏"), systemImage: "sidebar.left") { showsSidebar.toggle() }
                    .keyboardShortcut("s", modifiers: [.control, .command])
                    .help(L("切换侧边栏"))
            }
            ToolbarItem(placement: .primaryAction) {
                Button(L("搜索会话"), systemImage: "magnifyingglass", action: onQuickSearch)
                    .help(L("搜索会话"))
            }
        }
    }
}

private struct IdentifiedString: Identifiable {
    let value: String
    var id: String { value }
}

// MARK: - Token Usage Dashboard View

private struct UsageScope: Equatable {
    var days = 30
    var host = ""
    var agent = ""
}

@MainActor @Observable private final class UsageBrowser {
    var scope = UsageScope()
    var mode = "tokens"
    let reports = RecentPages<UsageScope, PageSnapshot<UsageReport>> { PageSnapshot() }
}

private struct UsageWorkspaceView: View {
    let client: UnixSocketClient
    @ObservedObject var cache: SnapshotCache

    @Bindable var browser: UsageBrowser
    @State private var previous: UsageReport?
    private var page: PageSnapshot<UsageReport> { browser.reports.page(for: browser.scope) }
    private var report: UsageReport? { page.value ?? previous }
    private var matchesSelection: Bool { page.value != nil }
    private var loading: Bool { page.loading || (page.value == nil && page.failure == nil) }
    private var failed: Bool { page.failure != nil }
    private var shareableReport: UsageReport? { !loading && !failed ? page.value : nil }

    @ViewBuilder private var usageControls: some View {
        Text(L("用量统计")).font(.headline).fixedSize()
        Spacer(minLength: 0)
        Picker(L("周期"), selection: $browser.scope.days) {
            Text(L("今天")).tag(1)
            Text(L("7 天")).tag(7)
            Text(L("30 天")).tag(30)
            Text(L("全部")).tag(0)
        }
        .pickerStyle(.segmented)
        .labelsHidden()
        .fixedSize()

        Picker(L("维度"), selection: $browser.mode) {
            Text(L("Token")).tag("tokens")
            Text(L("费用")).tag("cost")
        }
        .pickerStyle(.segmented)
        .labelsHidden()
        .fixedSize()
    }

    @ViewBuilder private var filtersAndActions: some View {
        Picker(L("主机"), selection: $browser.scope.host) {
            Text(L("全部主机")).tag("")
            ForEach(cache.snapshot.hosts.filter(\.enabled), id: \.hostID) { h in
                Text(h.label).tag(h.hostID)
            }
        }
        .labelsHidden()
        .frame(minWidth: 100, idealWidth: 100, maxWidth: 120)

        if let agents = cache.snapshot.agents ?? report?.agents, !agents.isEmpty {
            Picker(L("工具"), selection: $browser.scope.agent) {
                Text(L("全部工具")).tag("")
                ForEach(agents) { ag in
                    Text(MarroFormat.agentDisplayName(ag.agent)).tag(ag.agent)
                }
            }
            .labelsHidden()
            .frame(minWidth: 100, idealWidth: 100, maxWidth: 120)
        }

        Button(L("分享"), systemImage: "square.and.arrow.up") {
            guard let shareableReport else { return }
            ShareController.shared.show(client: client, report: shareableReport, days: browser.scope.days)
        }
        .labelStyle(.iconOnly)
        .controlSize(.small)
        .disabled(shareableReport == nil)
        .help(L("分享"))

        Button {
            Task { await load(force: true) }
        } label: {
            Image(systemName: "arrow.clockwise")
        }
        .accessibilityLabel(L("刷新"))
        .help(L("刷新"))
        .controlSize(.small)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) {
                    usageControls
                    filtersAndActions
                }
                VStack(spacing: 10) {
                    HStack(spacing: 10) { usageControls }
                    HStack(spacing: 10) {
                        Spacer(minLength: 0)
                        filtersAndActions
                    }
                }
            }
            .padding()

            Divider()

            if failed || (report != nil && !matchesSelection) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(failed ? L("用量刷新失败，请重试。") : L("正在更新筛选结果…"))
                    if let report {
                        let host = cache.snapshot.hosts.first { $0.hostID == report.hostFilter }
                        let agent = report.agentFilter.map { MarroFormat.agentDisplayName($0) }
                        Text(L("下方为上次成功加载的数据 · %@ · %@",
                               host?.label ?? report.hostFilter ?? L("全部主机"), agent ?? L("全部工具")))
                    }
                }
                .font(.callout)
                .padding()
            }

            if loading && report == nil {
                ProgressView(L("加载用量统计…"))
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let rep = report {
                ScrollView {
                    VStack(alignment: .leading, spacing: 18) {
                        if let host = cache.snapshot.hosts.first(where: { $0.hostID == rep.hostFilter && $0.kind == "ssh" }) {
                            RemoteStatus(host: host)
                        }
                        if rep.totalSessions == 0 && rep.totalTokens == nil && !loading && matchesSelection {
                            Text(L("当前筛选范围内暂无用量，可切换到“全部”查看历史记录。"))
                                .foregroundStyle(.secondary)
                        }
                        // 4 Summary Cards
                        HStack(alignment: .top, spacing: 12) {
                            usageCard(title: L("总 Token"), value: MarroFormat.tokens(rep.totalTokens),
                                      sub: rep.startDate == rep.endDate ? rep.startDate : "\(rep.startDate) – \(rep.endDate)")
                            usageCard(title: L("估算费用"), value: MarroFormat.usd(rep.totalCostUSD), sub: rep.tokenBreakdown.savingsUSD.map { L("缓存节省 %@", MarroFormat.usd($0)) } ?? L("按已知价格估算"))
                            usageCard(title: L("会话次数"), value: rep.totalSessions.formatted(), sub: L("按日期和模型累计"))
                                .help(L("同一会话在不同日期或使用多个模型时会分别计次。菜单栏按更新过的会话计数。"))
                            usageCard(title: L("项目数"), value: "\(rep.totalProjects)", sub: L("活跃代码库"))
                        }

                        TokenComparison(tokens: rep.totalTokens)

                        // Usage trend
                        if browser.mode == "cost" && rep.totalCostUSD == nil && rep.totalTokens != nil {
                            Text(L("缺少匹配的模型价格，暂时无法估算费用")).foregroundStyle(.secondary)
                        } else if rep.totalTokens != nil || rep.totalCostUSD != nil {
                            let trend = UsageTrend(report: rep)
                            if !trend.points.isEmpty {
                                UsageTrendChart(trend: trend, rangeNote: rep.dailyRangeNote,
                                                metric: browser.mode == "cost" ? .cost : .tokens)
                                    .id(rep.startDate)
                            }
                        }

                        // Breakdown + Model & Project Rankings
                        HStack(alignment: .top, spacing: 14) {
                            rankingCard(
                                title: L("模型分布"),
                                rows: (rep.models ?? []).map { m in
                                    (m.model, "\(MarroFormat.tokens(m.tokens)) · \(MarroFormat.usd(m.costUSD))", Double(m.tokens))
                                }
                            )
                            rankingCard(
                                title: L("项目分布"),
                                rows: (rep.projects ?? []).map { p in
                                    ((p.project as NSString).lastPathComponent, L("%@ 会话 · %@", p.sessions, MarroFormat.tokens(p.tokens)), Double(p.tokens))
                                }
                            )
                        }
                    }
                    .padding(20)
                }
            }
        }
        .task(id: browser.scope) {
            await load()
        }
        .onChange(of: cache.snapshot) { old, new in
            let changed = old.todayDate != new.todayDate || old.daily != new.daily || old.todayHourly != new.todayHourly ||
                old.agents != new.agents || old.byAgentToday != new.byAgentToday ||
                old.periodCostUSD != new.periodCostUSD || old.periodTokens != new.periodTokens
            if changed {
                browser.reports.forEach { $0.invalidate() }
                Task { await load() }
            } else if old.generatedAt != new.generatedAt {
                // Historical backfills can leave today's totals unchanged.
                Task { await load(maxAge: .seconds(60)) }
            }
        }
    }

    private func usageCard(title: String, value: String, sub: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.caption).foregroundStyle(.secondary)
            Text(value).font(.system(.title2, design: .rounded).weight(.bold)).monospacedDigit()
                .lineLimit(1).minimumScaleFactor(0.78)
            ViewThatFits(in: .horizontal) {
                Text(sub).fixedSize()
                Text(sub.replacingOccurrences(of: " – ", with: "\n")).fixedSize(horizontal: false, vertical: true)
            }
            .font(.caption)
            .foregroundStyle(.secondary)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
    }

    private func rankingCard(title: String, rows: [(String, String, Double)]) -> some View {
        let peak = rows.map(\.2).max() ?? 1
        return VStack(alignment: .leading, spacing: 8) {
            Text(title).font(.headline)
            if rows.isEmpty {
                Text(L("暂无数据")).font(.caption).foregroundStyle(.secondary)
            } else {
                ForEach(Array(rows.prefix(8).enumerated()), id: \.offset) { _, row in
                    VStack(alignment: .leading, spacing: 3) {
                        HStack {
                            Text(row.0).font(.caption.weight(.medium)).lineLimit(1)
                            Spacer()
                            Text(row.1).font(.caption2.monospacedDigit()).foregroundStyle(.secondary)
                                .lineLimit(1).layoutPriority(1)
                        }
                        GeometryReader { geo in
                            RoundedRectangle(cornerRadius: 2)
                                .fill(Color.accentColor.opacity(0.75))
                                .frame(width: max(4, geo.size.width * CGFloat(peak > 0 ? row.2 / peak : 0)))
                        }
                        .frame(height: 4)
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
    }

    private func load(force: Bool = false, maxAge: Duration = .seconds(5)) async {
        let scope = browser.scope
        let source = page
        await source.load(force: force, maxAge: maxAge) { [client] in
            try await client.fetchUsage(days: scope.days, host: scope.host, agent: scope.agent)
        }
        if !Task.isCancelled, scope == browser.scope, let value = source.value, previous != value { previous = value }
    }
}

// MARK: - Timeline View

private struct TimelineWorkspaceView: View {
    let client: UnixSocketClient
    @Bindable var browser: TimelineBrowser
    let onSelectSession: (String) -> Void
    private var source: PageSnapshot<[TaskItem]> { browser.tasks }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(L("工作时间线"))
                    .font(.title2.weight(.semibold))
                Picker(L("显示方式"), selection: $browser.review) {
                    Text(L("智能回顾")).tag(true)
                    Text(L("原始记录")).tag(false)
                }
                .pickerStyle(.segmented).labelsHidden().fixedSize()
                Spacer()
                Button {
                    if browser.review { browser.refresh += 1 }
                    else { Task { await load(force: true) } }
                } label: {
                    Label(L("刷新"), systemImage: "arrow.clockwise")
                }
                .controlSize(.small)
            }
            .padding()

            Divider()

            if browser.review {
                TimelineReviewView(client: client, browser: browser, onSelectSession: onSelectSession)
            } else {
                if let message = source.failure {
                    Text(message).foregroundStyle(.orange).padding()
                }
                if let tasks = source.value {
                    if tasks.isEmpty {
                        Text(L("暂无已归类任务记录"))
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else {
                        ScrollView {
                            LazyVStack(spacing: 0) {
                                ForEach(tasks) { task in
                                    VStack(spacing: 0) {
                                        TaskRowCard(task: task, client: client, onSelectSession: onSelectSession)
                                            .padding(.vertical, 8)
                                        Divider()
                                    }
                                }
                            }
                            .scrollTargetLayout()
                            .padding(.horizontal, 16)
                        }
                        .scrollPosition(id: $browser.taskPosition, anchor: .top)
                    }
                } else if source.failure == nil {
                    ProgressView(L("加载任务时间线…"))
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
        }
        .task(id: browser.review) { if !browser.review { await load() } }
    }

    private func load(force: Bool = false) async {
        let scope = browser.visibility
        await source.load(force: force) { [client] in try await client.fetchTimeline(visibility: scope) }
    }
}

private struct TaskRowCard: View {
    let task: TaskItem
    let client: UnixSocketClient
    let onSelectSession: (String) -> Void
    @State private var copied = false

    var body: some View {
        let ev = task.decodedEvidence
        let primarySession = task.sessionIDs.first
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(task.title)
                    .font(.headline)
                    .lineLimit(1)
                Spacer()
                Text(MarroFormat.statusLabel(task.status))
                    .font(.caption2.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2)
                    .background(statusColor(task.status).opacity(0.16), in: Capsule())
                    .foregroundStyle(statusColor(task.status))
            }

            HStack(spacing: 8) {
                Text(task.hostID)
                if let repo = task.repoRoot, !repo.isEmpty {
                    Text((repo as NSString).lastPathComponent)
                }
                if let branch = task.gitBranch, !branch.isEmpty {
                    Text("(\(branch))")
                }
                Spacer()
                Text(MarroFormat.shortTime(fromUnixMs: task.updatedAt))
            }
            .font(.caption)
            .foregroundStyle(.secondary)

            HStack(spacing: 12) {
                if let ev {
                    if let ft = ev.finalTest, ft != "none", !ft.isEmpty {
                        Label(L("测试: %@", ft), systemImage: ft == "passed" ? "checkmark.circle" : "xmark.circle")
                            .font(.caption2)
                            .foregroundStyle(ft == "passed" ? .green : .red)
                    }
                    if let files = ev.files, !files.isEmpty {
                        Label(L("%@ 文件", files.count), systemImage: "doc")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    if let commits = ev.commits, !commits.isEmpty {
                        Label(L("%@ 提交", commits.count), systemImage: "arrow.triangle.branch")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                }
                Spacer()
                if task.sessionIDs.count == 1, let sid = primarySession {
                    Button(copied ? L("已复制接续") : L("复制接续")) {
                        copyHandoff(sid)
                    }
                    .buttonStyle(.borderless)
                    .font(.caption2)

                    Button(L("查看会话")) {
                        onSelectSession(sid)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                } else if task.sessionIDs.count > 1 {
                    if let sid = primarySession {
                        Button(copied ? L("已复制接续") : L("复制接续")) {
                            copyHandoff(sid)
                        }
                        .buttonStyle(.borderless)
                        .font(.caption2)
                    }
                    Menu(L("查看会话(%@)", task.sessionIDs.count)) {
                        ForEach(Array(task.sessionIDs.enumerated()), id: \.element) { idx, sid in
                            Button(L("会话 %@：%@", idx + 1, shortSessionLabel(sid))) {
                                onSelectSession(sid)
                            }
                        }
                    }
                    .controlSize(.mini)
                }
            }
        }
    }

    private func copyHandoff(_ sid: String) {
        Task {
            if let md = try? await client.fetchHandoff(sessionID: sid) {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(md, forType: .string)
                copied = true
                try? await Task.sleep(nanoseconds: 1_200_000_000)
                copied = false
            }
        }
    }

    private func shortSessionLabel(_ sid: String) -> String {
        if sid.count <= 36 { return sid }
        return String(sid.prefix(24)) + "…" + String(sid.suffix(10))
    }

    private func statusColor(_ s: String) -> Color {
        switch s {
        case "done": return .green
        case "blocked": return .red
        case "active": return .blue
        default: return .secondary
        }
    }
}

// MARK: - Read-Only Briefings Viewer (Zero Editor)

private struct BriefingsReaderView: View {
    let client: UnixSocketClient
    @ObservedObject var cache: SnapshotCache
    let morningRequest: Int
    let requestedReport: ReportNotice?
    @Binding var selectedID: String?
    let onSelectSession: (String) -> Void
    @Environment(\.appearsActive) private var appearsActive

    @State private var selectedKind = "morning"
    @State private var reportFilter = BriefingFilter()
    @State private var briefings: [BriefingItem] = []
    @State private var loading = false
    @State private var copied = false
    @State private var statusMsg: String?
    @State private var errorMsg: String?

    @State private var preferences = WorkPreferences.read() ?? WorkPreferences()
    @State private var generating = false
    @State private var editingPrompt = false
    private var cli: String { preferences.cli }
    private var localWorkReport: Bool { ["daily", "weekly"].contains(selectedKind) && cli.isEmpty }
    private var canGenerate: Bool { !cli.isEmpty || localWorkReport }
    private var label: String { MarroFormat.briefingKindLabel(selectedKind) }

    private let kinds = ["morning", "daily", "weekly", "summary"]

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 6) {
                Picker(L("简报类型"), selection: $selectedKind) {
                    ForEach(kinds, id: \.self) { k in
                        Text(MarroFormat.briefingKindLabel(k)).tag(k)
                    }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .fixedSize()
                .onChange(of: selectedKind) { _, _ in
                    selectedID = nil
                    briefings = []
                    statusMsg = nil
                    errorMsg = nil
                    Task { await load(preserveSelection: false) }
                }

                ViewThatFits(in: .horizontal) {
                    reportControls(compactActions: false).labelStyle(.titleOnly)
                    reportControls(compactActions: true).labelStyle(.titleOnly)
                    reportControls(compactActions: true).labelStyle(.iconOnly)
                }
            }
            .disabled(loading || currentBriefing?.freshness == "updating")
            .padding()
            Divider()

            if let errorMsg { Text(errorMsg).foregroundStyle(.red).padding() }
            if generating || currentBriefing?.freshness == "updating" {
                ProgressView(L("正在更新简报…")).controlSize(.small).padding(8)
            } else if let item = currentBriefing, item.freshness == "new_evidence" || item.freshness == "failed" {
                HStack {
                    Label(item.freshness == "failed" ? L("上次更新失败，已保留原简报。") : L("有新的工作记录，可更新简报。"),
                          systemImage: "exclamationmark.triangle")
                    if !cli.isEmpty || (localWorkReport && item.bodySource == "local") {
                        Button(L("更新简报")) { Task { await regenerate(target: item) } }
                            .disabled(loading)
                    }
                }.padding(8)
            }
            if generating && currentBriefing == nil {
                Spacer()
            } else if loading && briefings.isEmpty {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let current = currentBriefing, current.hasReadableBody {
                report(current)
                    .onChange(of: appearsActive && selectedKind == "morning" && cache.snapshot.isUnreadMorning(current),
                              initial: true) { _, visible in
                        if visible { cache.markMorningRead(current) }
                    }
            } else {
                placeholder.frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .onChange(of: currentBriefing?.id) { _, _ in reportFilter = BriefingFilter() }
        .onChange(of: reportFilter) { _, _ in copied = false; statusMsg = nil }
        .sheet(isPresented: $editingPrompt) {
            BriefingPromptEditor(client: client, kind: selectedKind)
        }
        .onReceive(NotificationCenter.default.publisher(for: Notification.Name("MarroSetupSaved"))) { _ in
            preferences = WorkPreferences.read() ?? WorkPreferences()
        }
        .task {
            if let requestedReport, requestedReport.kind != selectedKind {
                selectedKind = requestedReport.kind
            } else { await load(preserveSelection: false) }
        }
        .onChange(of: morningRequest) { _, _ in
            guard !generating else { return }
            if selectedKind != "morning" {
                selectedKind = "morning"
            } else {
                selectedID = nil
                if !loading { Task { await load(preserveSelection: false) } }
            }
        }
        .onChange(of: cache.snapshot.generatedAt) { _, _ in
            if !loading { Task { await load(preserveSelection: true) } }
        }
    }

    private func reportControls(compactActions: Bool) -> some View {
        HStack(spacing: 6) {
            Button("Prompt", systemImage: "square.and.pencil") { editingPrompt = true }
                .controlSize(.small)
                .help(L("查看和编辑%@的生成提示词", label))
            Spacer(minLength: 0)

            if briefings.count > 1 {
                Menu {
                    ForEach(briefings) { b in
                        Button(period(b)) {
                            selectedID = b.id
                            statusMsg = nil
                            errorMsg = nil
                        }
                    }
                } label: {
                    Label(L("历史(%@)", briefings.count), systemImage: "clock")
                }
                .controlSize(.small)
            }

            if let current = currentBriefing, current.hasReadableBody {
                if compactActions {
                    reportActions(current).labelStyle(.iconOnly)
                } else {
                    reportActions(current)
                }
                if canGenerate && (selectedID != briefings.first?.id || selectedKind != "morning" || !isToday(current)) {
                    generateButton
                }
            } else if currentBriefing != nil && canGenerate {
                generateButton
            }
        }
    }

    private func reportActions(_ current: BriefingItem) -> some View {
        HStack(spacing: 10) {
            Button(copied ? L("已复制") : L("复制 Markdown"), systemImage: copied ? "checkmark" : "doc.on.doc") {
                guard let text = visibleMarkdown(current) else { return }
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(text, forType: .string)
                copied = true
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.2) { copied = false }
            }
            .help(L("复制 Markdown"))
            Button(L("导出 .md"), systemImage: "square.and.arrow.up") {
                exportMarkdown(current)
            }
            .help(L("导出 .md"))
            if canGenerate && (!localWorkReport || current.bodySource == "local") {
                Button(!localWorkReport && current.bodySource == "local" ? L("重试总结") : L("重新生成"), systemImage: "arrow.clockwise") { Task { await regenerate(target: current) } }
                    .help(L("重新总结当前显示的时间段"))
            }
        }
        .controlSize(.small)
    }

    private func isToday(_ item: BriefingItem) -> Bool {
        Calendar.current.isDateInToday(Date(timeIntervalSince1970: Double(item.windowEnd) / 1000))
    }

    private var generateButton: some View {
        Button {
            Task { await regenerate(target: nil) }
        } label: {
            Label(localWorkReport ? L("生成本地概览") : L("生成本期"), systemImage: "sparkles")
        }.buttonStyle(.borderedProminent).controlSize(.small).help(L("生成本期"))
    }

    private var scheduleHint: String {
        switch selectedKind {
        case "morning": return L("工作日 %@ 自动汇总上次下班以来的动态。", preferences.start)
        case "daily": return L("工作日 %@ 自动汇总上次下班以来的进展。", preferences.end)
        case "weekly": return (MarroLanguage.english ? "Every " : "每周") + ([L("一"),L("二"),L("三"),L("四"),L("五"),L("六"),L("日")][preferences.weeklyDay - 1]) + L(" %@ 自动汇总本周进展。", preferences.weeklyTime)
        default: return L("汇总最近 24 小时的工作。")
        }
    }

    private var placeholder: some View {
        let failed = currentBriefing?.generationStatus == "failed"
        let empty = currentBriefing?.generationStatus == "empty"
        let pending = currentBriefing?.freshness == "new_evidence"
        return ContentUnavailableView {
            Label(pending ? label : failed ? L("总结未生成") : empty ? L("这段时间没有可总结的工作") : L("还没有%@", label),
                  systemImage: failed ? "exclamationmark.triangle" : selectedKind == "morning" ? "sunrise" : "doc.text")
        } description: {
            if let item = currentBriefing {
                Text(period(item))
                BriefingCoverage(item: item)
            }
            if localWorkReport {
                Text(L("根据本机已有记录整理，不调用模型。"))
            } else if cli.isEmpty {
                Text(L("在设置中选择命令行工具，启用模型总结。"))
            } else if failed {
                Text(L("请检查 %@ 的登录状态、网络和额度，再重试。", cli))
            } else if pending {
                Text(L("更新后可查看新增的工作记录。"))
            } else if empty {
                Text(L("已跳过日常探活和巡检，未调用模型。"))
            } else {
                Text(scheduleHint + L("也可以现在用 %@ 生成。", cli == "pi" ? "Pi" : cli))
            }
        } actions: {
            if localWorkReport && currentBriefing == nil { generateButton }
            if cli.isEmpty {
                Button(L("选择简报工具…")) {
                    NotificationCenter.default.post(name: Notification.Name("MarroShowSetup"), object: nil)
                }
            } else if !empty && !pending {
                Button(failed ? L("重试总结") : L("生成%@", label)) {
                    Task { await regenerate(target: currentBriefing) }
                }.buttonStyle(.borderedProminent)
            }
        }
    }

    private func period(_ item: BriefingItem) -> String {
        // Scheduled windows end one millisecond before the displayed cutoff.
        let end = item.windowEnd % 60_000 == 59_999 ? item.windowEnd + 1 : item.windowEnd
        return "\(MarroFormat.shortTime(fromUnixMs: item.windowStart)) – \(MarroFormat.shortTime(fromUnixMs: end))"
    }

    private func report(_ current: BriefingItem) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Text(label).font(.title.bold())
                HStack {
                    Text(period(current))
                    Text("·")
                    if current.kind == "daily" || current.usesWorkReferences {
                        Text(current.sourceLabel)
                        if current.bodySource != "local", let model = current.llmModel { Text(model) }
                    } else {
                        Text(current.llmModel ?? L("模型总结"))
                    }
                    if let statusMsg { Text(statusMsg).foregroundStyle(.green) }
                }.foregroundStyle(.secondary).font(.callout)
                if let explanation = explanation(current) {
                    Text(explanation).font(.callout).foregroundStyle(.secondary)
                }
                BriefingCoverage(item: current)
                let selection = BriefingSelection(current, filter: reportFilter)
                if !selection.hosts.isEmpty {
                    BriefingFilters(selection: selection, hosts: current.originalHosts, filter: $reportFilter)
                }
                if selection.markdown.isEmpty {
                    Text(L("没有符合筛选条件的正文条目")).foregroundStyle(.secondary)
                }
                BriefingBody(item: current, client: client, sources: selection.sources, markdown: selection.markdown)
                    .id(reportFilter)
                let evidenceTasks = selection.related
                if !evidenceTasks.isEmpty {
                    Divider()
                    PagedDisclosure(label: L("相关任务（%@）", evidenceTasks.count), items: evidenceTasks) { task in
                        if task.sessionIDs.count == 1, let sid = task.sessionIDs.first {
                            Button {
                                onSelectSession(sid)
                            } label: {
                                evidenceRowLabel(task: task, sessionCount: 1)
                            }
                            .buttonStyle(.plain)
                        } else if task.sessionIDs.count > 1 {
                            Menu {
                                ForEach(Array(task.sessionIDs.enumerated()), id: \.element) { idx, sid in
                                    Button(L("会话 %@：%@", idx + 1, sid)) {
                                        onSelectSession(sid)
                                    }
                                }
                            } label: {
                                evidenceRowLabel(task: task, sessionCount: task.sessionIDs.count)
                            }
                            .menuStyle(.borderlessButton)
                        }
                    }.id(reportFilter)
                }
            }.padding(24)
        }.id(current.id)
    }

    private func explanation(_ item: BriefingItem) -> String? {
        guard item.usesWorkReferences else { return nil }
        switch item.fallbackReason {
        case "coverage": return L("已根据本机记录补充遗漏的工作和待跟进事项。")
        case "invalid_items": return L("部分内容无法核实，已根据本机记录补充。")
        case "invalid_output": return L("模型回复无法核实，以下内容来自本机记录。")
        case "cli_error": return L("模型调用失败，以下内容来自本机记录。")
        case "prompt_budget": return L("内容过长，无法由模型总结。以下内容根据本机记录整理。")
        case "quota": return L("已达自动简报每日模型调用上限，以下内容来自本机记录。")
        case "batch_quota": return L("已达每日调用上限，其余内容根据本机记录补充。")
        case "batch_error": return L("模型未能完成全部总结，已根据本机记录补充。")
        case "disabled": return L("未启用模型，以下内容来自本机记录。")
        default: return nil
        }
    }

    private func evidenceRowLabel(task: TaskItem, sessionCount: Int) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "arrow.up.right.square")
                .font(.caption)
            Text(task.title)
                .font(.caption.weight(.medium))
                .lineLimit(1)
            Text("· \(task.hostID)")
                .font(.caption2)
                .foregroundStyle(.secondary)
            if sessionCount > 1 {
                Text(L("(%@ 会话)", sessionCount))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Text(MarroFormat.statusLabel(task.status))
                .font(.caption2)
                .foregroundStyle(.secondary)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 5)
        .background(.quaternary.opacity(0.45), in: RoundedRectangle(cornerRadius: 6))
    }

    private var currentBriefing: BriefingItem? {
        if let selectedID, let found = briefings.first(where: { $0.id == selectedID }) {
            return found
        }
        return briefings.first
    }

    private func load(preserveSelection: Bool) async {
        loading = true
        let kind = selectedKind
        do {
            var list = try await client.fetchBriefings(kind: kind, limit: 10)
            let target = preserveSelection ? selectedID : (requestedReport?.kind == kind ? requestedReport?.id : nil)
            if let target, !list.contains(where: { $0.id == target }) {
                list.append(try await client.fetchBriefing(id: target))
            }
            guard kind == selectedKind else { return }
            briefings = list
            if let target { selectedID = target }
            else {
                selectedID = list.first?.id
            }
            if !preserveSelection { errorMsg = nil }
        } catch {
            guard kind == selectedKind else { return }
            errorMsg = L("加载失败：%@", error.localizedDescription)
        }
        loading = false
    }

    private func regenerate(target: BriefingItem?) async {
        guard !loading, !generating, canGenerate, currentBriefing?.freshness != "updating" else { return }
        generating = true
        defer { generating = false }
        loading = true
        statusMsg = nil
        errorMsg = nil
        do {
            // Preserve the exact historical window & ID when regenerating an existing briefing;
            // pass nil window when creating a brand-new briefing so Core uses its canonical calendar window.
            // Work reports may run several sequential CLI calls before returning.
            let timeout = ["daily", "weekly"].contains(selectedKind) ? 900 : 150
            let item = try await UnixSocketClient(socketPath: client.socketPath, timeoutSeconds: timeout).generateBriefing(
                kind: selectedKind,
                windowStart: target?.windowStart,
                windowEnd: target?.windowEnd
            )
            guard item.generationStatus != "structured" else {
                errorMsg = L("未启用模型总结，请检查简报设置。")
                loading = false
                return
            }
            if let idx = briefings.firstIndex(where: { $0.id == item.id }) {
                briefings[idx] = item
            } else {
                briefings.insert(item, at: 0)
            }
            selectedID = item.id
            statusMsg = item.generationStatus == "summarized" ? L("已生成") : nil
        } catch {
            errorMsg = L("生成失败：%@", error.localizedDescription)
        }
        await load(preserveSelection: true)
    }

    private func visibleMarkdown(_ item: BriefingItem) -> String? {
        guard reportFilter.active else { return item.shareMarkdown }
        let body = BriefingSelection(item, filter: reportFilter).markdown
        guard !body.isEmpty else {
            statusMsg = L("没有符合筛选条件的正文条目")
            return nil
        }
        return item.shareMarkdown(for: body)
    }

    private func exportMarkdown(_ item: BriefingItem) {
        guard let text = visibleMarkdown(item) else { return }
        let panel = NSSavePanel()
        panel.allowedContentTypes = [.plainText]
        panel.nameFieldStringValue = "marro-\(item.kind)-\(MarroFormat.shortTime(fromUnixMs: item.updatedAt).replacingOccurrences(of: " ", with: "_").replacingOccurrences(of: ":", with: "")).md"
        if panel.runModal() == .OK, let url = panel.url {
            do {
                try text.write(to: url, atomically: true, encoding: .utf8)
                errorMsg = nil
                statusMsg = L("已导出 %@", url.lastPathComponent)
            } catch {
                statusMsg = nil
                errorMsg = L("导出失败：%@", error.localizedDescription)
            }
        }
    }
}

// MARK: - Session Detail Sheet

private struct RemoteStatus: View {
    let host: HostInfo?

    private var state: (String, String, Color) {
        switch host?.status {
        case "ok":
            if host?.filesScanned == 0 { return (L("连接正常，未找到会话文件"), "folder.badge.questionmark", .orange) }
            return (L("同步成功"), "checkmark.circle.fill", .green)
        case "syncing": return (L("正在采集"), "arrow.triangle.2.circlepath", .accentColor)
        case "offline": return (L("SSH 连接失败"), "wifi.exclamationmark", .orange)
        case "error": return (L("采集失败"), "exclamationmark.triangle.fill", .red)
        default: return (L("等待首次同步"), "clock", .secondary)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Label(state.0, systemImage: state.1).foregroundStyle(state.2)
            if let host {
                Text(L("最近尝试 %@    最近成功 %@", host.lastAttemptAt.map(MarroFormat.shortTime) ?? "—", host.lastSyncAt.map(MarroFormat.shortTime) ?? "—"))
                    .foregroundStyle(.secondary)
                if host.lastAttemptAt != nil {
                    Text(L("已扫描 %@ 个文件 · 更新 %@ 个 · 写入 %@ 条记录", host.filesScanned ?? 0, host.filesUpdated ?? 0, host.recordsAdded ?? 0))
                        .monospacedDigit()
                }
                if let error = host.lastError, !error.isEmpty {
                    DisclosureGroup(L("诊断详情")) {
                        Text(verbatim: error).textSelection(.enabled)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
        }
        .font(.callout)
    }
}

// MARK: - Settings

private struct SettingsWorkspaceView: View {
    private static let appVersion: String = {
        let bundle = Bundle.main
        guard let version = bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
              !version.isEmpty else { return "—" }
        guard let build = bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String,
              !build.isEmpty else { return version }
        return "\(version) (\(build))"
    }()

    let client: UnixSocketClient
    @ObservedObject var coreManager: CoreProcessManager
    @ObservedObject var cache: SnapshotCache
    @State private var config = DaemonConfig()
    @State private var newHostID = ""
    @State private var newSSHAlias = ""
    @State private var aliases: [String] = []
    @State private var selectedAlias = ""
    @State private var saving = false
    @State private var configLoaded = false

    private var alias: String {
        if aliases.isEmpty || selectedAlias == "*" {
            return newSSHAlias.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return selectedAlias
    }
    @AppStorage(WorkPreferences.liveKey) private var liveConsumption = false
    @AppStorage("menu.providerQuota") private var providerQuota = false
    @State private var hostErrors: [String: String] = [:]
    @State private var saveNotice: String?
    @State private var saveError: String?

    var body: some View {
        Form {
            StorageSettings(client: client)
            Section(L("通用")) {
                LabeledContent(L("Marro 版本"), value: Self.appVersion)
                    .textSelection(.enabled)
                LanguagePicker()
                ReportNotificationToggle()
                LoginItemToggle()
                Button(L("工作时间、简报与菜单栏…")) {
                    NotificationCenter.default.post(name: Notification.Name("MarroShowSetup"), object: nil)
                }
                Picker(L("菜单栏顶部卡片"), selection: $providerQuota) {
                    Text(L("按工具显示 Token 消耗")).tag(false)
                    Text(L("按服务商显示额度")).tag(true)
                }
                Toggle(isOn: $liveConsumption) {
                    Text(L("菜单栏实时消耗"))
                    Text(L("所有主机的总用量每增加 1K Token 或 $0.01，菜单栏会显示最近的消耗。10 秒内没有新的增量时自动收起。仅显示图标时不可用。"))
                        .font(.caption).foregroundStyle(.secondary)
                }
                .onChange(of: liveConsumption) {
                    NotificationCenter.default.post(name: Notification.Name("MarroLiveChanged"), object: nil)
                }
                LabeledContent(L("本地服务"), value: coreManager.isRunning ? L("运行中") : (coreManager.lastError ?? L("未启动")))
                if let diagnostic = coreManager.diagnostic {
                    DisclosureGroup(L("诊断详情")) {
                        Text(verbatim: diagnostic).textSelection(.enabled)
                    }
                }
                LabeledContent(L("数据目录"), value: UnixSocketClient.defaultDataDir())
            }

            MCPSettings(client: client, hostIDs: config.remoteTargets.map(\.hostID))
            SessionVisibilitySettings(client: client, hosts: cache.snapshot.hosts)

            Section(L("远端主机（SSH 只读访问）")) {
                ForEach(config.remoteTargets) { target in
                    VStack(alignment: .leading, spacing: 6) {
                        HStack {
                            Text(target.label.isEmpty ? target.hostID : target.label).fontWeight(.medium)
                            if target.sshAlias != target.label {
                                Text(target.sshAlias).foregroundStyle(.secondary)
                            }
                            Spacer()
                            syncButton(target.hostID)
                            Button(L("删除"), systemImage: "trash", role: .destructive) {
                                var next = config
                                next.remoteTargets.removeAll { $0.hostID == target.hostID }
                                Task { await save(next) }
                            }
                            .labelStyle(.iconOnly)
                            .buttonStyle(.borderless)
                        }
                        if let error = hostErrors[target.hostID] {
                            Text(error).font(.callout).foregroundStyle(.red)
                        }
                        RemoteStatus(host: cache.snapshot.hosts.first { $0.hostID == target.hostID })
                        DisclosureGroup(L("采集路径")) {
                            ForEach(target.agents.keys.sorted(), id: \.self) { key in
                                LabeledContent(MarroFormat.agentDisplayName(key), value: target.agents[key] ?? "")
                            }
                        }
                        .font(.caption)
                    }
                    .padding(.vertical, 4)
                }

            }
            .disabled(saving)

            Section(L("添加远端")) {
                if !aliases.isEmpty {
                    Picker(L("SSH 别名"), selection: $selectedAlias) {
                        Text(L("从 ~/.ssh/config 选择")).tag("")
                        ForEach(aliases, id: \.self) { name in
                            Text(name).tag(name)
                        }
                        Divider()
                        Text(L("手动输入…")).tag("*")
                    }
                }
                if aliases.isEmpty || selectedAlias == "*" {
                    TextField(L("SSH 别名"), text: $newSSHAlias, prompt: Text(L("例如 devbox")))
                }
                HStack {
                    TextField(L("主机 ID"), text: $newHostID, prompt: Text(alias.isEmpty ? L("默认使用 SSH 别名") : alias))
                    Button(L("添加")) {
                        let customID = newHostID.trimmingCharacters(in: .whitespacesAndNewlines)
                        let id = customID.isEmpty ? alias : customID
                        guard SSHAliasCatalog.validAlias(alias) else {
                            saveNotice = nil
                            saveError = L("请输入具体的 SSH 别名或主机名")
                            return
                        }
                        if id.caseInsensitiveCompare("local") == .orderedSame {
                            saveNotice = nil
                            saveError = L("local 为本机保留标识，不可用作远端 Host ID")
                            return
                        }
                        if config.remoteTargets.contains(where: { $0.hostID.caseInsensitiveCompare(id) == .orderedSame }) {
                            saveNotice = nil
                            saveError = L("已存在相同的 Host ID：%@", id)
                            return
                        }
                        let candidate = RemoteTargetConfig(
                            hostID: id,
                            label: id,
                            sshAlias: alias,
                            agents: [
                                "codex": "~/.codex/sessions",
                                "claude": "~/.claude/projects",
                                "agy": "~/.gemini/antigravity-cli",
                                "pi": "~/.pi/agent/sessions",
                                "opencode": "~/.local/share/opencode/opencode.db",
                            ],
                            discoverSources: true
                        )
                        var next = config
                        next.remoteTargets.append(candidate)
                        Task { await save(next, clearInputsOnSuccess: true) }
                    }
                    .disabled(alias.isEmpty || !configLoaded || saving)
                }
                if let saveNotice {
                    Text(saveNotice).font(.caption).foregroundStyle(.green)
                }
                if let saveError {
                    Text(saveError).font(.caption).foregroundStyle(.red)
                }
            }
        }
        .formStyle(.grouped)
        .padding()
        .task {
            aliases = await Task.detached(priority: .utility) { SSHAliasCatalog.read() }.value
            do {
                config = try await client.fetchConfig()
                configLoaded = true
                cache.reloadFromDisk()
            }
            catch { saveError = L("无法读取配置：") + error.localizedDescription }
        }
    }

    private func syncButton(_ id: String) -> some View {
        let running = cache.snapshot.hosts.first { $0.hostID == id }?.status == "syncing"
        return Button(running ? L("采集中…") : L("立即同步")) {
            hostErrors[id] = nil
            Task {
                do { try await client.syncHost(id) }
                catch { hostErrors[id] = error.localizedDescription }
            }
        }
        .disabled(running)
    }

    private func save(_ nextConfig: DaemonConfig? = nil, clearInputsOnSuccess: Bool = false) async {
        guard !saving else { return }
        saving = true
        defer { saving = false }
        let toSave = nextConfig ?? config
        do {
            try await client.saveConfig(toSave)
            config = toSave
            if clearInputsOnSuccess {
                newHostID = ""
                newSSHAlias = ""
                selectedAlias = ""
            }
            saveError = nil
            saveNotice = L("已保存并生效")
        } catch {
            saveNotice = nil
            saveError = L("保存失败：%@", error.localizedDescription)
        }
    }
}
