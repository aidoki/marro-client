import AppKit
import MarroCoreKit
import SwiftUI
import UniformTypeIdentifiers

extension Notification.Name {
    static let sessionSourcesChanged = Notification.Name("MarroSessionSourcesChanged")
}

private struct SourceChange: Identifiable {
    let id = UUID()
    let current: SourceCatalog
    let next: SourceCatalog

    var additions: [SessionSource] { next.sources.filter { !current.sources.contains($0) } }
    var removals: [SessionSource] {
        current.sources.filter { old in !next.sources.contains { $0.id == old.id && $0.roots == old.roots } }
    }
}

private func sourceError(_ error: Error) -> String {
    if case UnixSocketError.httpStatus(400, let body) = error,
       let reason = try? JSONDecoder().decode([String: String].self, from: Data(body.utf8))["error"] {
        return L("请检查来源规则或目录。") + " " + reason
    }
    return error.localizedDescription
}

struct SessionSourceSettings: View {
    let client: UnixSocketClient
    @State private var expanded = false
    @State private var settings: SourceSettings?
    @State private var formatID = ""
    @State private var change: SourceChange?
    @State private var failure: String?

    var body: some View {
        DisclosureGroup(L("会话来源"), isExpanded: $expanded) {
            if let settings {
                if let problem = settings.problem {
                    DisclosureGroup(L("来源规则无效，已继续使用可用的规则。")) {
                        Text(verbatim: problem).textSelection(.enabled)
                    }.foregroundStyle(.orange)
                }
                if let paths = settings.localPaths, !paths.isEmpty {
                    LocalSourcePaths(paths: paths)
                }
                ForEach(settings.catalog.sources) { source in
                    HStack {
                        SourceDescription(source: source)
                        Spacer()
                        Button(L("移除…")) {
                            var next = settings.catalog
                            next.sources.removeAll { $0.id == source.id }
                            propose(next)
                        }
                    }
                }
                HStack {
                    Picker(L("会话格式"), selection: $formatID) {
                        ForEach(settings.formats) { Text(verbatim: $0.name).tag($0.id) }
                    }
                    Button(L("添加文件夹…")) { chooseFolder(settings) }
                        .disabled(formatID.isEmpty)
                    Button(L("导入规则…")) { importRules(settings) }
                }
                if let previous = settings.previous, previous != settings.catalog {
                    Button(L("恢复上一版规则…")) { propose(previous) }
                }
                Text(L("可为其他客户端选择已有的会话格式，或导入 JSON 规则。移除来源会停止采集，并保留历史统计。"))
                    .foregroundStyle(.secondary).font(.caption)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let failure {
                Text(verbatim: failure).font(.callout).foregroundStyle(.red).textSelection(.enabled)
                Button(L("重试")) { Task { await load() } }
            }
        }
        .task(id: expanded) { if expanded { await load() } }
        .sheet(item: $change) { change in
            SourceReview(client: client, change: change) {
                NotificationCenter.default.post(name: .sessionSourcesChanged, object: nil)
                self.change = nil
                await load()
            }
        }
    }

    private func load() async {
        do {
            let response = try await client.sourceSettings()
            settings = response
            if !response.formats.contains(where: { $0.id == formatID }) { formatID = response.formats.first?.id ?? "" }
            failure = nil
        } catch { failure = sourceError(error) }
    }

    private func propose(_ catalog: SourceCatalog) {
        guard let settings else { return }
        guard catalog != settings.catalog else {
            failure = L("这些规则已在使用中。")
            return
        }
        failure = nil
        change = SourceChange(current: settings.catalog, next: catalog)
    }

    private func chooseFolder(_ settings: SourceSettings) {
        guard let format = settings.formats.first(where: { $0.id == formatID }) else { return }
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.message = L("选择保存会话日志的文件夹。Marro 也会查找其中的子文件夹。")
        guard panel.runModal() == .OK, let url = panel.url else { return }
        propose(settings.catalog.merging([SessionSource(folder: url, format: format)]))
    }

    private func importRules(_ settings: SourceSettings) {
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.json]
        panel.message = L("选择来源规则。相同 ID 的规则会更新，其他来源保持不变。")
        guard panel.runModal() == .OK, let url = panel.url else { return }
        Task {
            do {
                let file = try FileHandle(forReadingFrom: url)
                defer { try? file.close() }
                let raw = try file.read(upToCount: 512 * 1024 + 1) ?? Data()
                let imported = try await client.validateSourceDocument(raw)
                propose(settings.catalog.merging(imported.sources))
            } catch { failure = sourceError(error) }
        }
    }
}

private struct LocalSourcePaths: View {
    let paths: [LocalSourcePath]

    var body: some View {
        DisclosureGroup {
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 3) {
                ForEach(Array(paths.enumerated()), id: \.element.path) { index, source in
                    let first = index == 0 || paths[index - 1].client != source.client
                    GridRow {
                        Text(verbatim: first ? source.client : "")
                            .fontWeight(.medium)
                            .frame(maxWidth: 100, alignment: .leading)
                            .fixedSize(horizontal: true, vertical: false)
                            .help(source.client)
                        Text(verbatim: (source.path as NSString).abbreviatingWithTildeInPath)
                            .foregroundStyle(.primary.opacity(0.8))
                            .truncationMode(.middle)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .textSelection(.enabled)
                            .help(source.path)
                            .accessibilityLabel(Text(verbatim: source.path))
                        CopyPathButton(path: source.path)
                            .controlSize(.small)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    .padding(.top, first && index > 0 ? 4 : 0)
                }
            }
            .font(.callout)
            .lineLimit(1)
            .padding(.leading, 12)
            .padding(.top, 4)
            .padding(.bottom, 10)
            .overlay(alignment: .bottom) { Divider() }
            .padding(.bottom, 6)
        } label: {
            HStack {
                Text(L("本机采集路径"))
                Text(paths.count.formatted()).foregroundStyle(.secondary).monospacedDigit()
            }
        }
    }
}

private struct SourceDescription: View {
    let source: SessionSource

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(verbatim: [source.client, source.format, source.match].compactMap { $0 }.joined(separator: " · "))
                .fontWeight(.medium)
            ForEach(source.roots, id: \.self) { root in
                Text(verbatim: (source.hostID.map { "\($0) · " } ?? "") + root)
                    .foregroundStyle(.secondary).font(.callout).textSelection(.enabled)
            }
        }
    }
}

private struct SourceReview: View {
    let client: UnixSocketClient
    let change: SourceChange
    let didApply: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var preview: SourcePreview?
    @State private var busy = false
    @State private var failure: String?

    private var needsPreview: Bool { !change.additions.isEmpty && preview == nil }
    private var includesLocal: Bool { change.additions.contains { $0.hostID == nil } }
    private var includesRemote: Bool { change.additions.contains { $0.hostID != nil } }

    private var folders: some View {
        VStack(alignment: .leading, spacing: 10) {
            if !change.additions.isEmpty {
                Text(L("添加或更新")).font(.headline)
                ForEach(change.additions) { SourceDescription(source: $0) }
            }
            if !change.removals.isEmpty {
                Text(L("停止采集并保留历史统计")).font(.headline)
                ForEach(change.removals) { SourceDescription(source: $0) }
            }
        }.frame(maxWidth: .infinity, alignment: .leading)
    }

    private func metric(_ title: String, _ count: Int) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.caption).foregroundStyle(.secondary)
            Text(count.formatted()).font(.title3.monospacedDigit())
        }.frame(maxWidth: .infinity, alignment: .leading)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text(L("确认会话来源")).font(.title2.bold())
            if includesLocal {
                Text(L("预览会读取新增或变更的本机文件夹及其子文件夹，不会写入统计。"))
                    .fixedSize(horizontal: false, vertical: true)
            }
            if includesRemote {
                Text(L("预览不会连接远端主机。应用后，只有通过 SSH 直读文件时才会使用这些远端规则。"))
                    .fixedSize(horizontal: false, vertical: true)
            }
            ViewThatFits(in: .vertical) {
                folders.fixedSize(horizontal: false, vertical: true)
                ScrollView { folders }
            }.frame(maxHeight: 200)
            if let preview {
                Divider()
                if includesLocal {
                    Text(L("本机预览")).font(.headline)
                    HStack(alignment: .top, spacing: 8) {
                        metric(L("文件"), preview.files)
                        metric(L("新增会话"), preview.new)
                        metric(L("重复"), preview.duplicates)
                        metric(L("替换"), preview.replacements)
                        metric(L("缺少用量"), preview.withoutUsage)
                    }
                    if preview.errors > 0 || preview.unavailable > 0 {
                        Text(L("无法识别 %@ 个文件，无法访问 %@ 个目录。已有统计会保留。", preview.errors, preview.unavailable))
                            .foregroundStyle(.orange)
                    }
                }
                if preview.remote > 0 {
                    Text(L("%@ 个远端目录未预览。", preview.remote)).foregroundStyle(.secondary)
                }
            }
            if let failure {
                Text(verbatim: failure).foregroundStyle(.red).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            }
            HStack {
                if busy { ProgressView().controlSize(.small) }
                Spacer()
                Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(needsPreview ? (includesLocal ? L("预览") : L("检查规则")) : L("应用规则")) { Task { await perform() } }
                    .keyboardShortcut(.defaultAction)
            }.disabled(busy)
        }
        .padding(24)
        .frame(width: 510)
        .interactiveDismissDisabled(busy)
    }

    private func perform() async {
        busy = true
        failure = nil
        defer { busy = false }
        do {
            if needsPreview {
                preview = try await client.previewSources(change.next)
            } else {
                guard try await client.sourceSettings().catalog == change.current else {
                    failure = L("规则已更改，请取消后重新打开设置。")
                    return
                }
                try await client.saveSources(change.next)
                await didApply()
            }
        } catch { failure = sourceError(error) }
    }
}
