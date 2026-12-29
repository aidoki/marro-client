import SwiftUI
import MarroCoreKit

extension GroupRule.Field {
    var label: String {
        switch self {
        case .agent: L("工具")
        case .host: L("主机")
        case .project: L("项目路径")
        case .directory: L("目录及子目录")
        case .exactDirectory: L("目录完全匹配")
        case .title: L("标题包含")
        case .titlePrefix: L("标题开头")
        case .request: L("首条请求开头")
        case .role: L("会话类型")
        case .trigger: L("发起方式")
        case .hint: L("来源线索")
        case .message: L("消息开头")
        }
    }

    func display(_ value: String) -> String {
        switch self {
        case .agent: return MarroFormat.agentDisplayName(value)
        case .role: return SessionRole(rawValue: value)?.title ?? value
        case .trigger: return SessionTrigger(rawValue: value)?.title ?? value
        case .hint:
            switch value {
            case "bot_profile": return L("Bot 配置模板")
            case "recurring": return L("周期推断")
            case "schedule_template": return L("定时任务模板")
            default: return value
            }
        default: return value
        }
    }
}

private extension SmartGroup {
    func reason(_ row: SessionListing) -> String {
        if included.contains(row.ID) { return L("手动加入") }
        var reasons = rules.filter { !$0.exclude && $0.matches(row) }.map {
            $0.field.label + " · " + $0.field.display($0.term)
        }
        for hint in row.OriginHints ?? [] where ["recurring", "schedule_template"].contains(hint) {
            if !rules.contains(where: { $0.field == .hint && $0.value == hint }) {
                reasons.append(GroupRule.Field.hint.display(hint))
            }
        }
        return reasons.joined(separator: "  +  ")
    }
}

@Observable final class SmartGroupBrowser {
    var initialized = false
    var groups = [SmartGroup]()
    var selected: UUID?
    var editing: SmartGroup?
    var index = SessionListIndex([])
    var rows: [SessionListing] { index.rows }
    var members = [UUID: [SessionListIndex.Item]]()
    var failure: String?
    var loading = true
    var hasData = false
    var refresh = 0
    var lastRefresh = 0
    var query = ""
}

struct SmartGroupControls: View {
    let browser: SmartGroupBrowser

    var body: some View {
        Button(L("新建智能组"), systemImage: "plus") { browser.editing = SmartGroup() }.disabled(!browser.hasData)
        if browser.hasData, let failure = browser.failure {
            Label(L("刷新失败，显示缓存"), systemImage: "exclamationmark.triangle")
                .font(.caption).foregroundStyle(.secondary).help(failure)
        } else if browser.loading && browser.hasData {
            ProgressView().controlSize(.small)
        }
        Button(L("刷新"), systemImage: "arrow.clockwise") { browser.refresh += 1 }
            .labelStyle(.iconOnly).disabled(browser.loading)
    }
}

struct SmartGroupsView: View {
    let client: UnixSocketClient
    let libraryCache: SessionLibraryCache
    @Binding var pending: SmartGroup?
    let open: (String) -> Void
    @Bindable var browser: SmartGroupBrowser
    @State private var deleting: SmartGroup?
    private var active: SmartGroup? { browser.groups.first { $0.id == browser.selected } }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(L("包含自动发起的会话，遵循隐藏设置。目录只用于筛选，不能确认 Bot 身份。"))
                .font(.callout).foregroundStyle(.secondary)
            if browser.loading && !browser.hasData {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let failure = browser.failure, !browser.hasData {
                ContentUnavailableView(L("无法读取会话"), systemImage: "exclamationmark.triangle", description: Text(failure))
            } else {
                HSplitView {
                    List(selection: $browser.selected) {
                        ForEach(browser.groups) { group in
                            HStack {
                                Image(systemName: group.paused ? "pause.circle" : "folder.badge.gearshape")
                                Text(group.name).lineLimit(1)
                                Spacer()
                                Text(String(browser.members[group.id]?.count ?? 0)).monospacedDigit().foregroundStyle(.secondary)
                            }.padding(.vertical, 4).tag(group.id)
                            .contextMenu { actions(group) }
                        }
                    }.frame(minWidth: 158, idealWidth: 195, maxWidth: 275)
                    if let group = active {
                        detail(group).padding(.leading, 10).frame(minWidth: 350)
                    } else {
                        ContentUnavailableView(L("选择或新建智能组"), systemImage: "folder.badge.plus")
                    }
                }
            }
        }
        .onChange(of: browser.selected) { browser.query = "" }
        .task(id: browser.refresh) {
            if !browser.initialized {
                browser.initialized = true
                browser.groups = BriefingGroups.read()
                browser.selected = browser.groups.first?.id
            }
            browser.loading = !browser.hasData
            let manual = browser.lastRefresh != browser.refresh
            browser.lastRefresh = browser.refresh
            browser.failure = nil
            do {
                let visibility = SessionVisibility.read()
                let search = GroupSearch(browser.groups)
                let result = try await libraryCache.load(visibility: visibility, prefixes: search.prefixes, messages: search.messages, refresh: manual, onStale: { cached in
                    browser.loading = true
                    updateRows(cached)
                    browser.hasData = true
                }) { [client] in
                    try await client.groupedSessions(prefixes: search.prefixes, messages: search.messages, visibility: visibility)
                }
                try Task.checkCancellation()
                if search == GroupSearch(browser.groups) {
                    updateRows(result)
                    browser.hasData = true
                }
            } catch {
                if Task.isCancelled { return }
                browser.failure = error.localizedDescription
            }
            browser.loading = false
            if browser.hasData, let draft = pending {
                pending = nil
                browser.editing = draft
            }
        }
        .sheet(item: $browser.editing) { draft in
            SmartGroupEditor(client: client, initial: draft, groups: browser.groups, rows: browser.rows) { group, preview in
                guard replace(group, preview: preview) else { return }
                browser.selected = group.id
                browser.query = ""
                browser.editing = nil
            }
        }
        .alert(L("删除智能组？"), isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), presenting: deleting) { group in
            Button(L("删除"), role: .destructive) {
                guard commit(browser.groups.filter { $0.id != group.id }) else { return }
                if browser.selected == group.id || browser.selected == nil { browser.selected = browser.groups.first?.id }
            }
            Button(L("取消"), role: .cancel) {}
        } message: { group in Text(L("仅删除“%@”的分组规则，保留所有会话。", group.name)) }
    }

    private func updateRows(_ result: [SessionListing], rulesChanged: Bool = false) {
        if browser.rows != result {
            browser.index = SessionListIndex(result)
        } else if !rulesChanged {
            return
        }
        browser.members = browser.groups.reduce(into: [:]) { $0[$1.id] = browser.index.members(of: $1) }
    }

    private func commit(_ next: [SmartGroup], preview: [SessionListing]? = nil) -> Bool {
        do {
            try BriefingGroups.sync(groups: next)
            let needsPreview = !GroupSearch(next).isSubset(of: GroupSearch(browser.groups))
            browser.groups = next
            updateRows(needsPreview ? (preview ?? browser.rows) : browser.rows, rulesChanged: true)
            return true
        } catch {
            NSAlert(error: error).runModal()
            return false
        }
    }

    @discardableResult private func replace(_ group: SmartGroup, preview: [SessionListing]? = nil) -> Bool {
        var next = browser.groups
        if let i = next.firstIndex(where: { $0.id == group.id }) { next[i] = group }
        else { next.append(group) }
        return commit(next, preview: preview)
    }

    @ViewBuilder private func actions(_ group: SmartGroup) -> some View {
        Button(L("编辑规则…")) { browser.editing = group }
        Button(L("复制智能组")) { browser.editing = group.duplicate() }
        Button(group.paused ? L("恢复分组") : L("暂停分组")) {
            var next = group
            next.paused.toggle()
            if replace(next), !next.paused { browser.refresh += 1 }
        }
        Divider()
        Button(L("删除智能组…"), role: .destructive) { deleting = group }
    }

    private func detail(_ group: SmartGroup) -> some View {
        let all = browser.members[group.id] ?? []
        let matches = browser.query.isEmpty ? all : all.filter { [$0.session.Title, $0.session.Host, $0.session.Project, $0.session.Agent].joined(separator: " ").localizedCaseInsensitiveContains(browser.query) }
        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(group.name).font(.headline).lineLimit(1)
                Spacer()
                Button(L("编辑规则…")) { browser.editing = group }
                Menu { actions(group) } label: { Image(systemName: "ellipsis.circle") }
                    .menuStyle(.borderlessButton).fixedSize()
            }
            TextField(L("筛选组内会话"), text: $browser.query).textFieldStyle(.roundedBorder)
            Text(L("%@ 个项目 · %@ 个会话", Set(matches.map(\.project)).count, matches.count) + " · " +
                 MarroFormat.tokens(knownSum(matches.map(\.tokens))) + " Token")
                .foregroundStyle(.secondary)
            LibraryRows(matches) { item in
                let row = item.session
                Button { open(row.ID) } label: {
                    VStack(alignment: .leading, spacing: 2) {
                        SessionListRow(session: row, tokens: item.tokens)
                        Text(group.reason(row)).font(.caption).foregroundStyle(.secondary).lineLimit(1).help(group.reason(row))
                    }.contentShape(Rectangle())
                }.buttonStyle(.plain)
                .contextMenu {
                    Button(L("从组中排除")) {
                        var next = group
                        next.included.remove(row.ID)
                        next.excluded.insert(row.ID)
                        replace(next)
                    }
                    if !row.Project.isEmpty {
                        Button(L("以此目录创建智能组")) {
                            browser.editing = .directory(host: row.Host, path: row.Project)
                        }
                    }
                }
            }.id(group.id).overlay {
                if matches.isEmpty {
                    ContentUnavailableView(group.paused ? L("分组已暂停") : L("没有匹配的会话"), systemImage: "folder")
                }
            }
        }
    }
}

func projectCount(_ rows: [SessionListing]) -> Int {
    Set(rows.map { [$0.Host, $0.Project] }).count
}

private struct SmartGroupEditor: View {
    let client: UnixSocketClient
    let groups: [SmartGroup]
    let save: (SmartGroup, [SessionListing]) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var draft: SmartGroup
    @State private var rows: [SessionListing]
    @State private var loaded: GroupSearch
    @State private var failure: String?
    @State private var search = ""
    @State private var showAll = false
    @State private var retry = 0

    init(client: UnixSocketClient, initial: SmartGroup, groups: [SmartGroup], rows: [SessionListing],
         save: @escaping (SmartGroup, [SessionListing]) -> Void) {
        self.client = client
        self.groups = groups
        self.save = save
        self._draft = State(initialValue: initial)
        self._rows = State(initialValue: rows)
        self._loaded = State(initialValue: GroupSearch(groups))
    }

    private var preview: SmartGroup {
        var value = draft
        value.paused = false
        return value
    }
    private struct EditorTask: Equatable { let retry: Int; let query: GroupSearch }
    private var query: GroupSearch { GroupSearch(groups.filter { $0.id != draft.id } + [preview]) }
    private var ready: Bool { query.isSubset(of: loaded) }
    private var duplicate: Bool {
        groups.contains { $0.id != draft.id && $0.name.localizedCaseInsensitiveCompare(draft.name.trimmingCharacters(in: .whitespacesAndNewlines)) == .orderedSame }
    }

    private var ruleHelp: String {
        if draft.rules.contains(where: { $0.field == .message }) {
            return L("消息从开头匹配，* 可跳过任意内容。最多 100 个字符，请勿填写密钥。")
        }
        if draft.rules.contains(where: { $0.field == .request }) {
            return L("首条有效请求最多匹配 100 个字符。条件保存在本机，请勿填写密钥。")
        }
        return L("路径可用 / 或 ~/ 开头。排除条件优先于自动匹配，手动选择优先于规则。")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(L("智能组规则")).font(.title2.bold())
            TextField(L("组名"), text: $draft.name).textFieldStyle(.roundedBorder)
            HStack {
                Picker(L("匹配方式"), selection: $draft.any) {
                    Text(L("满足全部条件")).tag(false)
                    Text(L("满足任一条件")).tag(true)
                }.fixedSize()
                Spacer()
                Button(L("添加条件"), systemImage: "plus") { draft.rules.append(GroupRule()) }
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach($draft.rules) { $rule in
                        RuleControls(rule: $rule, rows: rows) { draft.rules.removeAll { $0.id == rule.id } }
                    }
                }.padding(4)
            }.frame(height: 128)
            Text(ruleHelp).font(.caption).foregroundStyle(.secondary)
            Divider()
            if query.count > 256 {
                Text(L("最多支持 256 个不同的消息和请求条件。"))
                Spacer()
            } else if ready {
                results(preview)
            } else if let failure {
                Text(failure).foregroundStyle(.red)
                Button(L("重试")) { retry += 1 }
                Spacer()
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            HStack {
                if duplicate { Text(L("组名已存在")).foregroundStyle(.red) }
                else if !draft.rules.allSatisfy(\.valid) { Text(L("请填写完整的条件")).foregroundStyle(.secondary) }
                else if !draft.valid && !draft.name.isEmpty { Text(L("请添加匹配条件或手动加入会话")).foregroundStyle(.secondary) }
                else if draft.paused { Text(L("预览恢复后的匹配结果")) }
                Spacer()
                Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("保存")) {
                    draft.name = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
                    save(draft, rows)
                }.keyboardShortcut(.defaultAction).disabled(query.count > 256 || !ready || !draft.valid || duplicate)
            }
        }
        .padding(20).frame(width: 680, height: 566)
        .task(id: EditorTask(retry: retry, query: query)) {
            failure = nil
            guard !ready, query.count <= 256 else { return }
            let request = query
            do {
                try await Task.sleep(for: .milliseconds(350))
                let next = try await client.groupedSessions(prefixes: request.prefixes, messages: request.messages)
                try Task.checkCancellation()
                rows = next
                loaded = request
            } catch {
                if !Task.isCancelled { failure = error.localizedDescription }
            }
        }
    }

    private func results(_ group: SmartGroup) -> some View {
        let matched = rows.filter(group.matches)
        let others = groups.filter { $0.id != group.id && !$0.paused }
        let overlap = matched.count { row in others.contains { $0.matches(row) } }
        let visible = (showAll ? rows : matched).filter { search.isEmpty || ($0.Title + " " + $0.Project).localizedCaseInsensitiveContains(search) }
        let counts = Dictionary(grouping: matched, by: \.triggerSource)
        return VStack(alignment: .leading, spacing: 6) {
            Text(L("%@ 个项目 · %@ 个会话", projectCount(matched), matched.count) + " · " + L("与其他组重叠 %@ 个", overlap)).font(.headline)
            Text(SessionTrigger.allCases.compactMap { t in counts[t].map { t.title + " " + String($0.count) } }.joined(separator: " · "))
                .font(.caption).foregroundStyle(.secondary)
            HStack {
                TextField(L("筛选标题或项目"), text: $search).textFieldStyle(.roundedBorder)
                Toggle(L("显示全部以手动调整"), isOn: $showAll)
            }
            List(visible) { row in
                HStack {
                    VStack(alignment: .leading) {
                        Text(row.Title.isEmpty ? row.ID : row.Title).lineLimit(1)
                        Text([row.Host, row.Agent, row.triggerSource.title, group.reason(row)].filter { !$0.isEmpty }.joined(separator: " · "))
                            .lineLimit(1).font(.caption).foregroundStyle(.secondary)
                    }.help(row.Project)
                    Spacer()
                    Picker(L("手动调整"), selection: Binding(get: {
                        group.excluded.contains(row.ID) ? 2 : group.included.contains(row.ID) ? 1 : 0
                    }, set: { value in
                        draft.included.remove(row.ID)
                        draft.excluded.remove(row.ID)
                        if value == 1 { draft.included.insert(row.ID) }
                        if value == 2 { draft.excluded.insert(row.ID) }
                    })) {
                        Text(L("按规则")).tag(0)
                        Text(L("手动加入")).tag(1)
                        Text(L("排除")).tag(2)
                    }.labelsHidden().frame(width: 105)
                }
            }.overlay { if visible.isEmpty { Text(L("没有匹配的会话")).foregroundStyle(.secondary) } }
        }
    }
}

private struct RuleControls: View {
    @Binding var rule: GroupRule
    let rows: [SessionListing]
    let remove: () -> Void

    private var choices: [String]? {
        switch rule.field {
        case .trigger: SessionTrigger.allCases.map(\.rawValue)
        case .role: SessionRole.allCases.map(\.rawValue)
        case .hint: ["bot_profile", "recurring", "schedule_template"]
        case .host: Set(rows.map(\.Host)).sorted()
        case .agent: Set(rows.map(\.Agent)).sorted()
        default: nil
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            Picker(L("条件类型"), selection: $rule.exclude) {
                Text(L("匹配")).tag(false)
                Text(L("排除")).tag(true)
            }.labelsHidden().fixedSize()
            Picker(L("字段"), selection: Binding(get: { rule.field }, set: { rule.field = $0; rule.value = "" })) {
                ForEach(GroupRule.Field.allCases, id: \.self) { field in Text(field.label).tag(field) }
            }.labelsHidden().fixedSize()
            if let values = choices {
                Picker(L("条件值"), selection: $rule.value) {
                    Text(L("请选择")).tag("")
                    ForEach(values + (rule.value.isEmpty || values.contains(rule.value) ? [] : [rule.value]), id: \.self) {
                        Text(rule.field.display($0)).tag($0)
                    }
                }.labelsHidden().frame(maxWidth: .infinity, alignment: .leading)
            } else {
                TextField(rule.field.label, text: $rule.value).textFieldStyle(.roundedBorder)
                if [.project, .directory, .exactDirectory].contains(rule.field) {
                    Menu {
                        ForEach(Set(rows.map(\.Project).filter { !$0.isEmpty }).sorted(), id: \.self) { path in
                            Button(path) { rule.value = path }
                        }
                    } label: { Image(systemName: "folder") }.menuStyle(.borderlessButton).fixedSize()
                }
            }
            Button(L("移除条件"), systemImage: "minus.circle", action: remove).labelStyle(.iconOnly).buttonStyle(.plain)
        }.frame(maxWidth: .infinity, alignment: .leading)
    }
}
