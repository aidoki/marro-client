import SwiftUI
import MarroCoreKit

struct HiddenSessionsToggle: View {
    let rows: [SessionListing]
    @Binding var show: Bool

    var body: some View {
        let count = rows.count { $0.Hidden == true }
        if count > 0 {
            Toggle(isOn:$show) {
                Label(show ? L("已显示 %@ 个会话", count.formatted()) : L("已隐藏 %@ 个会话", count.formatted()),
                      systemImage: show ? "eye" : "eye.slash")
            }
            .toggleStyle(.button).controlSize(.small).fixedSize()
            .help(L("临时显示或隐藏按用量或路径过滤的会话"))
        }
    }
}

struct SessionVisibilitySettings: View {
    let client: UnixSocketClient
    let hosts: [HostInfo]
    @State private var preferences = SessionVisibility.read()
    @State private var host = ""
    @State private var path = ""
    @State private var directories = [String:Set<String>]()
    @State private var preview = ""
    @State private var error: String?

    private var rule: SessionVisibility.Directory? { .init(host:host,path:path) }

    private func title(_ id: String) -> String {
        if id.isEmpty { return L("所有主机") }
        if id == "local" { return L("本机") }
        if let label = hosts.first(where:{ $0.hostID == id })?.label, !label.isEmpty { return label }
        return id
    }

    var body: some View {
        Section {
            Toggle(L("隐藏低用量会话"), isOn:$preferences.enabled)
            if preferences.enabled {
                LabeledContent(L("隐藏累计用量低于")) {
                    TextField(L("Token 数"),value:Binding(get:{ preferences.minimum },set:{ preferences.minimum = max(1,$0) }),
                              format:.number.grouping(.never))
                        .labelsHidden().multilineTextAlignment(.trailing).frame(width:95).textFieldStyle(.roundedBorder)
                    Text(L("Token"))
                }
            }
            ForEach(preferences.paths,id:\.self) { item in
                HStack {
                    Text(title(item.host)).foregroundStyle(.secondary)
                    Text(item.path).lineLimit(1).truncationMode(.middle).help(item.path).textSelection(.enabled)
                    Spacer()
                    Button(L("移除隐藏规则"),systemImage:"trash") { preferences.paths.removeAll { $0 == item } }
                        .buttonStyle(.borderless).labelStyle(.iconOnly).help(L("移除规则并恢复显示"))
                }
            }
            VStack(alignment:.leading,spacing:8) {
                HStack {
                    Text(L("隐藏工作目录及其子目录"))
                    Spacer()
                    Picker(L("适用主机"),selection:$host) {
                        Text(L("所有主机")).tag("")
                        Text(L("本机")).tag("local")
                        ForEach(Set(hosts.map(\.hostID)+directories.keys).subtracting(["local",""]).sorted(),id:\.self) { id in
                            Text(title(id)).tag(id)
                        }
                    }.labelsHidden().frame(maxWidth:155)
                }
                HStack {
                    TextField(L("工作目录"),text:$path,prompt:Text(L("输入绝对路径"))).labelsHidden().textFieldStyle(.roundedBorder)
                        .onSubmit { add() }
                    Menu(L("选择目录")) {
                        Button(L("选取本机文件夹…")) { chooseFolder() }.disabled(!host.isEmpty && host != "local")
                        let choices = host.isEmpty ? Set(directories.values.flatMap { $0 }) : directories[host] ?? []
                        if !choices.isEmpty {
                            Divider()
                            ForEach(choices.sorted(),id:\.self) { item in Button(item) { path = item; error = nil } }
                        }
                    }.fixedSize()
                    Button(L("添加")) { add() }.disabled(path.trimmingCharacters(in:.whitespacesAndNewlines).isEmpty)
                }
                if let error { Text(error).font(.caption).foregroundStyle(.red) }
            }.padding(.vertical,4)
        } header: {
            HStack {
                Text(L("会话过滤"))
                Spacer()
                Text(preview).font(.caption).foregroundStyle(.secondary)
            }
        } footer: {
            Text(L("隐藏目录也会从新生成的简报中排除。选择主机并输入 / 可排除整台主机。低用量会话仍可纳入日报和周报，但不标注智能组。隐藏不删除记录，不影响总用量和费用。"))
                .fixedSize(horizontal:false,vertical:true)
        }
        .onChange(of: preferences) { _, next in
            let previous = SessionVisibility.read()
            guard previous != next else { return }
            do {
                if previous.paths != next.paths { try WorkPreferences.syncPaths(next.paths) }
                try BriefingGroups.sync(visibility: next)
                next.save()
                MCPSharing.shared.publish()
                error = nil
            } catch {
                preferences = previous
                self.error = error.localizedDescription
                if previous.paths != next.paths {
                    do { try WorkPreferences.syncPaths(previous.paths) }
                    catch { self.error = error.localizedDescription }
                }
            }
        }
        .task(id:preferences) {
            let rules = preferences
            do {
                try await Task.sleep(for:.milliseconds(200))
                let rows = try await client.sessionLibrary(visibility:rules)
                try Task.checkCancellation()
                preview = L("已隐藏 %@ / %@", rows.count { $0.Hidden == true }, rows.count)
                var paths = [String:Set<String>]()
                for row in rows where row.Project.hasPrefix("/") { paths[row.Host,default:[]].insert(row.Project) }
                directories = paths
            } catch { if !Task.isCancelled { preview = L("暂时无法统计") } }
        }
    }

    private func add() {
        guard let rule else { error = L("请输入以 / 开头的完整工作目录。"); return }
        guard !preferences.paths.contains(rule) else { error = L("已添加这条规则。"); return }
        preferences.paths.append(rule)
        path = ""
        error = nil
    }

    private func chooseFolder() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.prompt = L("选择目录")
        if panel.runModal() == .OK, let url = panel.url { path = url.path; error = nil }
    }
}
