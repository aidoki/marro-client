import SwiftUI
import MarroCoreKit

struct MCPSettings: View {
    let client: UnixSocketClient
    var hostIDs: [String] = []
    @ObservedObject private var sharing = MCPSharing.shared
    @State private var showing = false

    var body: some View {
        Section {
            Toggle(L("允许本机 Agent 只读查询"), isOn: $sharing.preferences.enabled)
            HStack {
                Button(L("管理共享与接入…")) { showing = true }
                Spacer()
                Text(sharing.summary).foregroundStyle(.secondary)
            }
            HStack(spacing: 12) {
                Text(L("复制后粘贴到你想接入的 Agent 对话中。提示词包含本机路径。"))
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                Spacer()
                MCPCopyButton(title: L("复制给 Agent"), content: MCPConnection.agentPrompt)
            }
        } header: {
            Text("Agent MCP")
        } footer: {
            Text(L("所有接入的本机 Agent 共用这些权限。返回的标题和摘要可能包含对话内容，并被 Agent 发送给模型。关闭后立即停止共享，保留已选范围。"))
                .fixedSize(horizontal: false, vertical: true)
        }
        .sheet(isPresented: $showing) { MCPSetupSheet(client: client, hostIDs: hostIDs) }
    }
}

private extension MCPSharing {
    var summary: String {
        if !preferences.enabled { return L("未启用") }
        let providers = preferences.providers.count
        let accounts = providers == 0 ? L("尚未共享任何数据") : L("已共享 %@ 个服务商", providers)
        guard preferences.search || preferences.usage else { return accounts }
        switch preferences.scope.mode {
        case .projects:
            let local = preferences.projects.count
            let remote = preferences.search ? preferences.remoteProjectCount : 0
            guard local + remote > 0 else { return accounts }
            return L("服务商 %@ · 本机项目 %@ · 远端项目 %@", providers, local, remote)
        case .hosts:
            let hosts = preferences.scope.hosts
            guard !hosts.isEmpty, preferences.search || hosts.contains("local") else { return accounts }
            if preferences.search { return L("服务商 %@ · 已选 %@ 台主机的所有项目", providers, hosts.count) }
            return L("服务商 %@ · 本机所有项目", providers)
        case .all:
            return preferences.search ? L("服务商 %@ · 全部主机的所有项目", providers) : L("服务商 %@ · 本机所有项目", providers)
        }
    }
}

struct MCPSetupSheet: View {
    let client: UnixSocketClient
    var hostIDs: [String] = []
    @Environment(\.dismiss) private var dismiss
    @ObservedObject private var sharing = MCPSharing.shared
    private enum Page { case access, projects, connection }
    @State private var page: Page = .access

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("Agent MCP").font(.title2.bold())
                Spacer()
                Toggle(L("启用 MCP"), isOn: $sharing.preferences.enabled).toggleStyle(.switch)
            }.padding(.horizontal, 20).padding(.vertical, 14)
            Picker(L("接入设置"), selection: $page) {
                Text(L("共享内容")).tag(Page.access)
                Text(L("主机与项目")).tag(Page.projects)
                Text(L("接入配置")).tag(Page.connection)
            }.labelsHidden().pickerStyle(.segmented).padding(.horizontal, 20).padding(.bottom, 12)
            Divider()
            Group {
                switch page {
                case .access: access
                case .projects:
                    MCPProjects(client: client, hostIDs: hostIDs, scope: $sharing.preferences.scope,
                                selected: $sharing.preferences.sharedProjects)
                case .connection: MCPConnection()
                }
            }.frame(maxWidth: .infinity, maxHeight: .infinity)
            Divider()
            HStack {
                Text(sharing.summary).foregroundStyle(.secondary)
                Spacer()
                Button(L("完成")) { dismiss() }.keyboardShortcut(.defaultAction)
            }.padding(.horizontal, 20).padding(.vertical, 12)
        }
        .frame(width: 600, height: 600)
    }

    private var access: some View {
        Form {
            Section {
                LazyVGrid(columns: [GridItem(.flexible(), alignment: .leading),
                                    GridItem(.flexible(), alignment: .leading)], spacing: 10) {
                    ForEach(Provider.allCases) { provider in
                        Toggle(provider.name, isOn: $sharing.preferences.providers.contains(provider.rawValue))
                            .toggleStyle(.checkbox)
                    }
                }.padding(.vertical, 4)
            } header: {
                Text(L("账户额度与余额"))
            } footer: {
                Text(L("按现有账户设置每 5 分钟检查勾选的服务商。共享剩余额度、余额、积分和重置时间，不共享密钥。"))
            }
            Section {
                VStack(alignment: .leading, spacing: 10) {
                    Toggle(L("搜索会话标题和项目名"), isOn: $sharing.preferences.search)
                    VStack(alignment: .leading, spacing: 10) {
                        Toggle(L("允许匹配本机已索引的正文"), isOn: $sharing.preferences.fullText)
                        Toggle(L("读取本机会话摘要和待办"), isOn: $sharing.preferences.brief)
                    }
                    .padding(.leading, 20)
                    .disabled(!sharing.preferences.search)
                    Toggle(L("查看本机 Token 用量和费用汇总"), isOn: $sharing.preferences.usage)
                    Button(L("设置共享范围…")) { page = .projects }
                }.toggleStyle(.checkbox).padding(.vertical, 4)
            } header: {
                Text(L("项目数据"))
            } footer: {
                Text(L("仅共享所选项目的可见会话。远端只搜索已同步的标题和项目名，结果包含主机 ID。本机正文匹配不返回命中段落，摘要可分享最近的请求、回复和待办摘录。"))
            }
        }.formStyle(.grouped)
    }
}

private extension Binding {
    func contains<Element: Hashable>(_ item: Element) -> Binding<Bool> where Value == Set<Element> {
        Binding<Bool>(
            get: { wrappedValue.contains(item) },
            set: { selected in
                if selected { wrappedValue.insert(item) } else { wrappedValue.remove(item) }
            }
        )
    }
}

private struct MCPProjects: View {
    let client: UnixSocketClient
    let hostIDs: [String]
    @Binding var scope: MCPPreferences.Scope
    @Binding var selected: Set<SessionVisibility.Directory>
    @State private var available = Set<SessionVisibility.Directory>()
    @State private var host = ""
    @State private var query = ""
    @State private var loading = false
    @State private var error: String?
    @State private var revision = 0

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Picker(L("共享范围"), selection: $scope.mode) {
                Text(L("仅指定项目")).tag(MCPPreferences.Scope.Mode.projects)
                Text(L("指定主机的所有项目")).tag(MCPPreferences.Scope.Mode.hosts)
                Text(L("全部主机的所有项目")).tag(MCPPreferences.Scope.Mode.all)
            }.pickerStyle(.radioGroup)
            Divider()
            if scope.mode == .projects {
                projectList
            } else {
                hostList
            }
            if let error { Text(error).foregroundStyle(.red) }
        }
        .padding(20)
        .task(id: revision) {
            loading = true
            error = nil
            do {
                let rows = try await client.sessionLibrary()
                try Task.checkCancellation()
                available = MCPPreferences.availableProjects(in: rows)
            } catch {
                if !Task.isCancelled { self.error = error.localizedDescription }
            }
            loading = false
        }
    }

    private var refresh: some View {
        Button(L("刷新"), systemImage: "arrow.clockwise") { revision += 1 }
            .labelStyle(.iconOnly).help(L("刷新")).disabled(loading)
    }

    private var hostList: some View {
        let all = scope.mode == .all
        let counts = Dictionary(grouping: available, by: \.host).mapValues(\.count)
        var ids = Set(hostIDs.filter(MCPPreferences.validHost)).union(counts.keys)
        if !all { ids.formUnion(scope.hosts) }
        let hosts = ["local"] + ids.subtracting(["local"]).sorted()
        return VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(all ? L("自动包含现在和将来新增的主机与项目。隐藏的会话仍会排除。")
                         : L("自动包含已勾选主机的新增项目。新增主机需单独勾选。"))
                    .fixedSize(horizontal: false, vertical: true)
                Spacer()
                refresh
            }
            List(hosts, id: \.self) { id in
                let label = Label(id == "local" ? L("本机") : id, systemImage: id == "local" ? "desktopcomputer" : "network")
                HStack {
                    if all {
                        label
                    } else {
                        Toggle(isOn: $scope.hosts.contains(id)) { label }.toggleStyle(.checkbox)
                    }
                    Spacer()
                    if !loading && error == nil {
                        Text(L("可见项目 %@", counts[id, default: 0])).foregroundStyle(.secondary)
                    }
                }.padding(.vertical, 4)
            }
            .listStyle(.bordered)
            if !all && scope.hosts.isEmpty {
                Text(L("尚未选择主机，当前不共享项目数据。")).foregroundStyle(.secondary)
            }
            Text(L("远端仅搜索已同步的标题和项目名。正文匹配、摘要和用量仅限本机。"))
                .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        }
    }

    private var projectList: some View {
        let selection = selected
        let all = available.union(selection)
        let hosts = Set(all.map(\.host)).subtracting(["local"]).sorted()
        let directories = all.filter {
            (host.isEmpty || $0.host == host) && (query.isEmpty || $0.path.localizedCaseInsensitiveContains(query))
        }.sorted {
            if $0.host == $1.host { return $0.path < $1.path }
            return $0.host == "local" || ($1.host != "local" && $0.host < $1.host)
        }
        let checked = directories.count { selection.contains($0) }
        return VStack(alignment: .leading, spacing: 10) {
            Text(L("按主机和工作目录分别授权，不包含子目录。远端项目仅用于搜索已同步的标题和项目名，不会发起 SSH 连接。"))
                .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            HStack {
                Picker(L("主机"), selection: $host) {
                    Text(L("全部主机")).tag("")
                    Text(L("本机")).tag("local")
                    ForEach(hosts, id: \.self) { Text($0).tag($0) }
                }.labelsHidden().frame(maxWidth: 145)
                TextField(L("搜索项目或路径"), text: $query).textFieldStyle(.roundedBorder)
                refresh
                Button(L("选取本机文件夹…")) { chooseFolder() }
                    .disabled(!host.isEmpty && host != "local")
            }
            List(directories, id: \.self) { dir in
                Toggle(isOn: $selected.contains(dir)) {
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text((dir.path as NSString).lastPathComponent).lineLimit(1)
                            Text(dir.path).font(.caption).foregroundStyle(.secondary)
                                .lineLimit(1).truncationMode(.middle)
                        }
                        Spacer()
                        Label(dir.host == "local" ? L("本机") : dir.host,
                              systemImage: dir.host == "local" ? "desktopcomputer" : "network")
                            .font(.callout).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                            .frame(maxWidth: 190, alignment: .trailing).layoutPriority(1)
                    }
                }.toggleStyle(.checkbox).padding(.vertical, 2).help("\(dir.host) · \(dir.path)")
            }
            .listStyle(.bordered)
            .overlay {
                if loading { ProgressView().controlSize(.small) }
                else if directories.isEmpty {
                    Text(query.isEmpty ? L("暂无可见的项目") : L("没有匹配的项目")).foregroundStyle(.secondary)
                }
            }
            HStack {
                Text(L("当前列表已选 %@ / %@", checked, directories.count)).foregroundStyle(.secondary)
                Spacer()
                if !host.isEmpty {
                    Button(L("全选当前列表")) { selected.formUnion(directories) }
                        .disabled(checked == directories.count)
                }
                Button(L("取消当前列表选择")) { selected.subtract(directories) }.disabled(checked == 0)
            }
        }
        .onChange(of: hosts) {
            if !host.isEmpty && host != "local" && !hosts.contains(host) { host = "" }
        }
    }

    private func chooseFolder() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = true
        panel.prompt = L("选择目录")
        if panel.runModal() == .OK {
            selected.formUnion(panel.urls.compactMap { SessionVisibility.Directory(host: "local", path: $0.path) })
            query = ""
        }
    }
}

private struct MCPConnection: View {
    @State private var client: MCPClient?

    static var agentPrompt: String {
        MCPClient.agentPrompt(executable: CoreProcessManager.resolveBinaryPath(),
                              dataDirectory: ProcessInfo.processInfo.environment["MARRO_DATA_DIR"])
    }

    private var config: String {
        guard let client else { return Self.agentPrompt }
        return client.configuration(executable: CoreProcessManager.resolveBinaryPath(),
                                    dataDirectory: ProcessInfo.processInfo.environment["MARRO_DATA_DIR"])
    }

    var body: some View {
        let content = config
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Picker(L("接入方式"), selection: $client) {
                    Text(L("让 Agent 自动配置")).tag(nil as MCPClient?)
                    Section(L("手动配置")) {
                        ForEach(MCPClient.allCases, id: \.self) { item in Text(item.rawValue).tag(Optional(item)) }
                    }
                }.fixedSize()
                Spacer()
                MCPCopyButton(title: copyTitle, content: content)
                    .buttonStyle(.borderedProminent).id(client)
            }
            Text(instructions).fixedSize(horizontal: false, vertical: true)
            GroupBox {
                ScrollView {
                    Text(verbatim: content).font(client == nil ? .body : .system(.callout, design: .monospaced))
                        .textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading).padding(8)
                }.id(client)
            }
            DisclosureGroup(L("接入后可以这样问")) {
                VStack(alignment: .leading, spacing: 6) {
                    Text(L("用 Marro 查一下已共享账户的剩余额度和重置时间。"))
                    Text(L("在所有已共享的主机上搜索讨论支付回调的会话，标明来源主机。"))
                    Text(L("用 Marro 按项目汇总最近 7 天的 Token 和费用。"))
                }.font(.callout).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
            }
            .fixedSize(horizontal: false, vertical: true)
            Text(L("使用时请保持 Marro 运行。只给信任的客户端接入，已返回的数据无法收回。"))
                .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        }.padding(20)
    }

    private var copyTitle: String {
        guard let client else { return L("复制给 Agent") }
        return client == .json ? L("复制配置") : L("复制命令")
    }

    private var instructions: String {
        switch client {
        case nil: L("复制后粘贴到你想接入的 Agent 对话中。提示词包含本机路径。")
        case .codex: L("在终端运行命令，将 Marro 添加到 Codex 的用户配置。然后开启新会话。")
        case .claude: L("在项目目录中运行命令，仅为当前项目接入 Claude Code。然后开启新会话。")
        case .json: L("将下方的 marro 条目合并到客户端的 mcpServers 配置中，保留其他服务。")
        }
    }
}

private struct MCPCopyButton: View {
    let title: String
    let content: String
    @State private var copied: Bool?

    var body: some View {
        Button(copied == true ? L("已复制") : title, systemImage: copied == true ? "checkmark" : "doc.on.doc") {
            NSPasteboard.general.clearContents()
            copied = NSPasteboard.general.setString(content, forType: .string)
        }
        .task(id: copied) {
            guard copied != nil else { return }
            do { try await Task.sleep(for: .seconds(2)) } catch { return }
            copied = nil
        }
        if copied == false {
            Text(L("写入剪贴板失败，请重试。")).font(.callout).foregroundStyle(.red)
        }
    }
}
