import SwiftUI
import MarroCoreKit

private typealias ProjectKey = SessionListIndex.ProjectKey
private typealias Listing = SessionListIndex.Item

func knownSum(_ numbers: [Int64?]) -> Int64? {
    let known = numbers.compactMap { $0 }
    return known.isEmpty ? nil : known.reduce(0,+)
}

struct LibraryTabPicker: View {
    @Binding var tab: WorkspaceTab

    var body: some View {
        Picker(L("会话视图"), selection: $tab) {
            ForEach(WorkspaceTab.libraryTabs) { item in
                Text(L(item.rawValue)).tag(item)
            }
        }
        .pickerStyle(.segmented)
        .labelsHidden()
        .fixedSize()
    }
}

struct SessionLibraryView: View {
    @Binding var tab: WorkspaceTab
    let client: UnixSocketClient
    let libraryCache: SessionLibraryCache
    let hosts: [HostInfo]
    @Binding var pending: SmartGroup?
    let open: (String) -> Void
    @State private var smart = SmartGroupBrowser()
    @State private var projection = SessionListProjection([])
    private var rows: [SessionListing] { projection.index.rows }
    @State private var lastRefresh = 0
    @State private var loading = true
    @State private var hasData = false
    @State private var failure: String?
    @State private var query = ""
    @State private var host = ""
    @State private var agent = ""
    @State private var selectedProject: ProjectKey?
    @State private var exportPlan: ProjectSessionExport?
    @AppStorage(SessionVisibility.key) private var visibilityData: Data?
    @State private var visibility = SessionVisibility.read()
    @State private var excludeLowUsage = true
    @State private var excludePaths = true
    @State private var showFilters = false
    @State private var manageRules = false
    @AppStorage("hideSmartGroupSessions") private var hideGrouped = false
    @State private var groupedIDs: Set<String>?
    @State private var byTokens = false
    @State private var projectWindow: ProjectUsageWindow = .all
    @State private var activeWindow: ProjectUsageWindow = .all
    @State private var projectSort: ProjectSortOrder = .recent
    @State private var windowUsageCache: [ProjectUsageWindow: [String: SessionWindowUsage]] = [:]
    @State private var lastWindowRefresh = 0
    @State private var loadingWindowUsage = false
    @State private var refresh = 0

    @State private var origin = SessionOriginFilter.read()

    private var hidingGroups: Bool { tab == .sessions && hideGrouped }
    private var ready: Bool { hasData && (!hidingGroups || groupedIDs != nil) }
    private var project: ProjectKey? { tab == .projects ? selectedProject : nil }
    private var activeWindowUsage: [String: SessionWindowUsage]? {
        tab == .projects ? windowUsageCache[activeWindow] : nil
    }

    private var results: SessionListIndex.Results {
        var filter = SessionListIndex.Filter()
        filter.host = host
        filter.agent = agent
        filter.query = query
        filter.origin = origin
        filter.project = project
        filter.excludeLowUsage = excludeLowUsage
        filter.excludePaths = excludePaths
        if hidingGroups, let groupedIDs { filter.groupedIDs = groupedIDs }
        filter.byTokens = byTokens
        if tab == .projects {
            filter.windowUsage = windowUsageCache[activeWindow]
            filter.restrictToWindow = activeWindow != .all && filter.windowUsage != nil
            filter.projectSort = projectSort
        }
        return projection.results(filter)
    }

    private func display(_ result: [SessionListing]) {
        if result != rows { projection = SessionListProjection(result) }
        hasData = true
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                LibraryTabPicker(tab: $tab)
                Spacer()
                if tab == .smartGroups {
                    SmartGroupControls(browser: smart)
                } else {
                    controls
                }
            }
            if tab == .smartGroups {
                SmartGroupsView(client: client, libraryCache: libraryCache, pending: $pending, open: open, browser: smart)
            } else {
                library
            }
        }
        .padding(16)
        .sheet(item: $exportPlan) { plan in
            ProjectExportSheet(plan: plan, client: client)
        }
        .onChange(of: hidingGroups) { _, enabled in if !enabled { groupedIDs = nil } }
        .onChange(of: origin) { _, value in value.save() }
        .onChange(of: visibilityData) {
            visibility = SessionVisibility.read()
            excludeLowUsage = true
            excludePaths = true
            refresh += 1
        }
        .sheet(isPresented: $manageRules) {
            VStack {
                Form { SessionVisibilitySettings(client: client, hosts: hosts) }
                    .formStyle(.grouped)
                HStack {
                    Spacer()
                    Button(L("完成")) { manageRules = false }.keyboardShortcut(.defaultAction)
                }.padding()
            }.frame(width: 580, height: 480)
        }
        .onChange(of: host) { selectedProject = nil }
    }

    @ViewBuilder private var controls: some View {
        Picker(L("主机"), selection: $host) {
            Text(L("所有主机")).tag("")
            ForEach(projection.index.hosts, id: \.self) { Text($0).tag($0) }
        }
        .labelsHidden().frame(maxWidth: 145)
        Picker(L("工具"), selection: $agent) {
            Text(L("所有工具")).tag("")
            ForEach(projection.index.agents, id: \.self) { Text(MarroFormat.agentDisplayName($0)).tag($0) }
        }
        .labelsHidden().frame(maxWidth: 140)
        if ready, let failure {
            Label(L("刷新失败，显示缓存"), systemImage: "exclamationmark.triangle")
                .font(.caption).foregroundStyle(.secondary).help(failure)
        } else if loading && ready {
            ProgressView().controlSize(.small)
        }
        Button(L("刷新"), systemImage: "arrow.clockwise") { refresh += 1 }
            .labelStyle(.iconOnly).disabled(loading)
    }

    private var library: some View {
        VStack(alignment: .leading, spacing: 10) {
            if let project {
                HStack {
                    Button(L("返回项目"), systemImage: "chevron.backward") { selectedProject = nil }
                    Text(project.title).font(.headline).lineLimit(1)
                }
            }
            HStack {
                TextField(L("筛选标题、目录、分支、模型或会话 ID"), text: $query)
                    .textFieldStyle(.roundedBorder)
                let count = ready ? results.hiddenCount : 0
                Button { showFilters.toggle() } label: {
                    Label(count > 0 ? L("筛选 · 已隐藏 %@ 个会话", count.formatted()) : L("筛选"),
                          systemImage: "line.3.horizontal.decrease.circle")
                }
                .fixedSize()
                .popover(isPresented: $showFilters, arrowEdge: .bottom) {
                    SessionFilterPanel(filter: $origin, visibility: visibility,
                                       excludeLowUsage: $excludeLowUsage, excludePaths: $excludePaths,
                                       hideGrouped: tab == .sessions ? $hideGrouped : nil) {
                        showFilters = false
                        manageRules = true
                    }
                }
            }
            if !ready, let failure {
                ContentUnavailableView(L("无法读取会话"), systemImage: "exclamationmark.triangle", description: Text(failure))
            } else if !ready {
                ProgressView(L("正在读取会话…")).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                content(results)
            }
        }
        .task(id: "\(tab.id)-\(refresh)-\(hidingGroups)") {
            let manual = lastRefresh != refresh
            lastRefresh = refresh
            loading = !hasData || hidingGroups
            failure = nil
            let visibility = self.visibility
            do {
                let result = try await libraryCache.load(visibility: visibility, prefixes: nil, refresh: manual, onStale: { cached in
                    display(cached)
                    loading = true
                }) { [client] in
                    try await client.sessionLibrary(visibility: visibility)
                }
                try Task.checkCancellation()
                if hidingGroups {
                    let ids = try await loadGroupedIDs(visibility)
                    try Task.checkCancellation()
                    groupedIDs = ids
                }
                display(result)
            } catch {
                if Task.isCancelled { return }
                failure = error.localizedDescription
            }
            loading = false
        }
        .task(id: "\(tab == .projects)-\(projectWindow.rawValue)-\(refresh)") {
            guard tab == .projects else { return }
            let manual = lastWindowRefresh != refresh
            if manual {
                lastWindowRefresh = refresh
                windowUsageCache.removeAll()
            }
            let target = projectWindow
            if target != .hour, windowUsageCache[target] != nil {
                activeWindow = target
                return
            }
            if target == .all {
                activeWindow = .all
            }
            loadingWindowUsage = true
            defer { loadingWindowUsage = false }
            do {
                let usage = try await client.sessionWindowUsage(window: target)
                try Task.checkCancellation()
                windowUsageCache[target] = usage
                activeWindow = target
            } catch {
                if Task.isCancelled { return }
            }
        }
    }

    private func loadGroupedIDs(_ visibility: SessionVisibility) async throws -> Set<String> {
        let groups = BriefingGroups.read().filter { !$0.paused }
        guard !groups.isEmpty else { return [] }
        let search = GroupSearch(groups)
        // The ordinary library includes hidden rows but lacks message and repository matches.
        let members = try await libraryCache.load(visibility: visibility, prefixes: search.prefixes,
                                                  messages: search.messages, refresh: false) { [client] in
            try await client.groupedSessions(prefixes: search.prefixes, messages: search.messages, visibility: visibility)
        }
        return SmartGroup.memberIDs(in: members, groups: groups)
    }

    private func createGroup(_ group: SmartGroup) {
        pending = group
        tab = .smartGroups
    }

    private func prepareExport(_ project: ProjectKey, _ values: [Listing]) {
        exportPlan = ProjectSessionExport(host: project.host, path: project.path, visible: values.map(\.session), library: rows)
    }

    private func projectSummary(projects: Int, sessions: Int, tokens: Int64?, costUSD: Double?) -> String {
        if let costUSD {
            return L("%@ 个项目 · %@ 个会话 · %@ Token · %@", projects, sessions, MarroFormat.tokens(tokens), MarroFormat.usd(costUSD))
        }
        if tokens != nil {
            return L("%@ 个项目 · %@ 个会话 · %@ Token", projects, sessions, MarroFormat.tokens(tokens))
        }
        return L("%@ 个项目 · %@ 个会话", projects, sessions)
    }

    private func projectMetrics(_ project: SessionListIndex.Project) -> String {
        if activeWindowUsage != nil {
            return L("%@ 会话 · %@ Token · %@", project.sessions.count, MarroFormat.tokens(project.tokens), MarroFormat.usd(project.costUSD))
        }
        return L("%@ 会话 · %@ Token", project.sessions.count, MarroFormat.tokens(project.tokens))
    }

    @ViewBuilder private func content(_ result: SessionListIndex.Results) -> some View {
        if tab == .projects && selectedProject == nil {
            let projects = result.projects
            HStack {
                Text(projectSummary(projects: projects.count, sessions: result.sessions.count,
                                    tokens: result.tokens, costUSD: result.costUSD))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                if loadingWindowUsage {
                    ProgressView().controlSize(.small)
                }
                Spacer()
                Picker(L("时间窗口"), selection: $projectWindow) {
                    ForEach(ProjectUsageWindow.allCases) { item in
                        Text(item.title).tag(item)
                    }
                }.frame(width: 155)
                Picker(L("排序"), selection: $projectSort) {
                    ForEach(ProjectSortOrder.allCases) { item in
                        Text(item.title).tag(item)
                    }
                }.frame(width: 155)
            }
            LibraryRows(projects) { project in
                Button {
                    selectedProject = project.id
                    query = ""
                } label: {
                    HStack {
                        Image(systemName: "folder").foregroundStyle(.tint)
                        VStack(alignment: .leading, spacing: 4) {
                            Text(project.id.title).font(.headline)
                            Text("\(project.id.host) · \(project.id.path)").font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                        }
                        Spacer()
                        VStack(alignment: .trailing) {
                            Text(projectMetrics(project))
                            Text(MarroFormat.relativeTime(fromUnixMs: project.sessions.first?.session.Updated)).foregroundStyle(.secondary)
                        }.font(.caption).monospacedDigit()
                        Image(systemName: "chevron.forward").foregroundStyle(.secondary)
                    }
                    .padding(.vertical, 5).contentShape(Rectangle())
                }.buttonStyle(.plain)
                .contextMenu {
                    if !project.id.path.isEmpty && project.sessions.contains(where: { $0.session.Hidden != true }) {
                        Button(L("以此目录创建智能组")) {
                            createGroup(.directory(host: project.id.host, path: project.id.path))
                        }
                    }
                    Button(L("导出项目会话…"), systemImage: "square.and.arrow.up") {
                        prepareExport(project.id, project.sessions)
                    }
                }
            }
            .overlay { if projects.isEmpty { ContentUnavailableView(L("没有匹配的项目"), systemImage: "folder") } }
        } else {
            sessions(result)
        }
    }

    private func sessions(_ result: SessionListIndex.Results) -> some View {
        let visible = result.sessions
        return VStack(spacing: 8) {
            HStack {
                Text(L("%@ 个会话 · %@ Token", visible.count, MarroFormat.tokens(result.tokens)))
                    .foregroundStyle(.secondary)
                Spacer()
                if let project {
                    Button(L("导出会话…"), systemImage: "square.and.arrow.up") {
                        prepareExport(project, visible)
                    }
                    .fixedSize()
                }
                Picker(L("排序"), selection: $byTokens) {
                    Text(L("最近更新")).tag(false)
                    Text(L("Token 用量")).tag(true)
                }.frame(width: 160)
            }
            LibraryRows(visible) { item in
                Button { open(item.id) } label: {
                    let tokens = activeWindowUsage?[item.id]?.tokens ?? item.tokens
                    SessionListRow(session: item.session, tokens: tokens)
                }.buttonStyle(.plain)
                .contextMenu {
                    if item.session.Hidden != true && !item.session.Project.isEmpty {
                        Button(L("以此目录创建智能组")) {
                            createGroup(.directory(host: item.session.Host, path: item.session.Project))
                        }
                    }
                }
            }
            .overlay { if visible.isEmpty { ContentUnavailableView(L("没有匹配的会话"), systemImage: "bubble.left") } }
        }
    }
}

// These results are action buttons. Only the smart group sidebar needs List selection.
struct LibraryRows<Data: RandomAccessCollection, Row: View>: View where Data.Element: Identifiable {
    let data: Data
    let row: (Data.Element) -> Row

    init(_ data: Data, @ViewBuilder row: @escaping (Data.Element) -> Row) {
        self.data = data
        self.row = row
    }

    var body: some View {
        ScrollView {
            LazyVStack(spacing: 0) {
                ForEach(data) { item in
                    VStack(spacing: 0) {
                        row(item).padding(.vertical, 3)
                        Divider()
                    }
                }
            }
            .padding(.horizontal, 10)
        }
        .background(.background)
    }
}

struct SessionListRow: View {
    let session: SessionListing
    let tokens: Int64?
    var body: some View {
        let s = session
        HStack {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(s.Title.isEmpty ? s.ID : s.Title).font(.headline).lineLimit(1)
                    SessionModeLabels(speed: s.Speed, persistent: s.Persistent)
                }
                Text([s.triggerSource.title, s.sessionRole.title, s.Host, MarroFormat.agentDisplayName(s.Agent), s.Model, s.Branch].filter { !$0.isEmpty }.joined(separator: " · "))
                    .lineLimit(1)
                if !s.Project.isEmpty { Text(s.Project).lineLimit(1).truncationMode(.middle).foregroundStyle(.secondary) }
            }
            Spacer()
            VStack(alignment: .trailing, spacing: 4) {
                Text("\(MarroFormat.tokens(tokens)) Token").monospacedDigit()
                Text(MarroFormat.shortTime(fromUnixMs: s.Updated)).foregroundStyle(.secondary)
            }.fixedSize()
            Image(systemName: "chevron.forward").foregroundStyle(.secondary)
        }.font(.caption).padding(.vertical, 4).contentShape(Rectangle())
    }
}

private struct SessionFilterPanel: View {
    @Binding var filter: SessionOriginFilter
    let visibility: SessionVisibility
    @Binding var excludeLowUsage: Bool
    @Binding var excludePaths: Bool
    let hideGrouped: Binding<Bool>?
    let manageRules: () -> Void

    private var sourceTitle: String {
        switch filter.sources {
        case SessionTrigger.foreground: L("排除自动发起")
        case SessionTrigger.background: L("仅看自动发起")
        case Set(SessionTrigger.allCases): L("全部")
        default: filter.sources.count == 1 ? filter.sources.first!.title : L("已选 %@ 项", filter.sources.count)
        }
    }

    private var roleTitle: String {
        if filter.roles.count == SessionRole.allCases.count { return L("全部") }
        return filter.roles.count == 1 ? filter.roles.first!.title : L("已选 %@ 项", filter.roles.count)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(L("筛选会话")).font(.headline)
            HStack {
                Text(L("发起方式")).frame(width: 100, alignment: .leading)
                Menu {
                    Button(L("全部发起方式")) { filter.sources = Set(SessionTrigger.allCases) }
                    Button(L("排除自动发起")) { filter.sources = SessionTrigger.foreground }
                    Button(L("仅看自动发起")) { filter.sources = SessionTrigger.background }
                    Button(L("仅看手动发起")) { filter.sources = [.user] }
                    Divider()
                    ForEach(SessionTrigger.allCases, id: \.self) { source in
                        option(source.title, source, $filter.sources)
                    }
                } label: {
                    Text(sourceTitle).frame(maxWidth: .infinity, alignment: .leading)
                }.frame(width: 210, alignment: .leading)
            }
            Text(L("自动发起包括 Agent 委派、定时任务和系统辅助。"))
                .font(.caption).foregroundStyle(.secondary)
            HStack {
                Text(L("会话类型")).frame(width: 100, alignment: .leading)
                Menu {
                    Button(L("全部类型")) { filter.roles = Set(SessionRole.allCases) }
                    Button(L("仅主会话")) { filter.roles = [.primary] }
                    Divider()
                    ForEach(SessionRole.allCases, id: \.self) { role in
                        option(role.title, role, $filter.roles)
                    }
                } label: {
                    Text(roleTitle).frame(maxWidth: .infinity, alignment: .leading)
                }.frame(width: 210, alignment: .leading)
            }
            if let hideGrouped {
                Toggle(L("排除已加入智能组的会话"), isOn: hideGrouped)
                    .help(L("隐藏属于任一启用中智能组的会话，包括手动加入的会话。"))
            }
            Divider()
            Text(L("以下两项仅临时调整当前列表，不会修改过滤规则。"))
                .font(.caption).foregroundStyle(.secondary)
            Toggle(visibility.enabled ? L("排除低于 %@ Token 的会话", visibility.minimum.formatted()) : L("低用量过滤未启用"),
                   isOn: visibility.enabled ? $excludeLowUsage : .constant(false))
                .disabled(!visibility.enabled)
            Toggle(visibility.paths.isEmpty ? L("尚未指定要排除的目录") : L("排除指定目录下的会话"),
                   isOn: visibility.paths.isEmpty ? .constant(false) : $excludePaths)
                .disabled(visibility.paths.isEmpty)
            Divider()
            HStack {
                Button(L("管理过滤规则…"), action: manageRules).buttonStyle(.link)
                Spacer()
                Button(L("重置筛选")) { reset(showAll: false) }
                Button(L("显示全部")) { reset(showAll: true) }
            }
        }
        .toggleStyle(.checkbox)
        .padding(16)
        .frame(width: 400)
        .fixedSize(horizontal: false, vertical: true)
    }

    private func reset(showAll: Bool) {
        filter = SessionOriginFilter()
        if showAll { filter.sources = Set(SessionTrigger.allCases) }
        hideGrouped?.wrappedValue = false
        excludeLowUsage = !showAll
        excludePaths = !showAll
    }

    private func option<T: Hashable>(_ title: String, _ value: T, _ selected: Binding<Set<T>>) -> some View {
        let checked = selected.wrappedValue.contains(value)
        return Toggle(title, isOn: Binding(get: { checked }, set: { enabled in
            if enabled { selected.wrappedValue.insert(value) }
            else { selected.wrappedValue.remove(value) }
        }))
        .disabled(checked && selected.wrappedValue.count == 1)
    }
}
