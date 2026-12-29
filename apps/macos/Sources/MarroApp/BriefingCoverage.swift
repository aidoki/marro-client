import SwiftUI
import MarroCoreKit

struct BriefingCoverage: View {
    let item: BriefingItem

    var body: some View {
        Group {
            if let usage = item.usage {
                if let breakdown = usage.tokenBreakdown {
                    DisclosureGroup(usage.summary) {
                        Text(breakdown).font(.caption).frame(maxWidth: .infinity, alignment: .leading)
                    }
                } else {
                    Text(usage.summary)
                }
            } else {
                Text(L("暂无模型用量记录"))
            }
        }.font(.callout).foregroundStyle(.secondary)
        if let summary = item.workCoverageSummary {
            DisclosureGroup(L("生成详情")) {
                Text(summary).textSelection(.enabled)
            }.font(.caption).foregroundStyle(.secondary)
        }
        if item.kind == "daily" || item.usesWorkReferences, item.originalHosts.allSatisfy({ $0.status == "ok" }),
           item.currentHosts.allSatisfy({ $0.status == "ok" }), (item.workCoverageSummary != nil || (item.omittedCount ?? 0) == 0) {
            if !item.originalHosts.isEmpty {
                DisclosureGroup(L("同步详情")) { details }.font(.caption).foregroundStyle(.secondary)
            }
        } else { details }
    }

    private var details: some View {
        VStack(alignment: .leading, spacing: 4) {
            let original = item.originalHosts
            let current = item.currentHosts
            if !original.isEmpty {
                Text(L("生成时的主机状态：%@", summary(original)))
            }
            if !current.isEmpty && summary(current) != summary(original) {
                Text(L("当前同步状态：%@", summary(current)))
            }
            if item.workCoverageSummary == nil, let count = item.omittedCount, count > 0 {
                Text(L("另有 %@ 个主题未纳入简报。", count))
            }
        }.font(.caption).foregroundStyle(.secondary)
    }

    private func summary(_ hosts: [HostInfo]) -> String {
        hosts.map { host in
            let status = switch host.status {
            case "ok": L("同步成功")
            case "offline": L("离线")
            case "syncing": L("正在采集")
            case "error": L("采集失败")
            default: L("等待首次同步")
            }
            return (host.label.isEmpty ? host.hostID : host.label) + " · " + status
        }.joined(separator: "    ")
    }
}

struct BriefingBody: View {
    let item: BriefingItem
    let client: UnixSocketClient
    let sources: [BriefingSource]
    let markdown: String
    @State private var selected: BriefingRecord?
    @State private var group: BriefingSource?

    var body: some View {
        let available = sources.filter { !$0.records.isEmpty }
        let numbers = Set(available.map(\.number))
        VStack(alignment: .leading, spacing: 12) {
            Text(item.linkedBody(sourceNumbers: numbers, body: markdown))
                .lineSpacing(5).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
                .environment(\.openURL, OpenURLAction { url in
                    guard url.scheme == "marro-evidence" else { return .systemAction }
                    guard let number = Int(url.lastPathComponent),
                          numbers.contains(number) else { return .discarded }
                    group = available.first { $0.number == number }
                    return .handled
                })
            if !available.isEmpty {
                let label = item.usesWorkReferences ? L("引用来源（%@）", available.count) : L("验证记录（%@）", available.count)
                PagedDisclosure(label: label, items: available) { source in
                    Button { group = source } label: {
                        HStack {
                            Text("[\(source.number)] \(source.topic)").lineLimit(1)
                            if source.records.count == 1, let record = source.records.first {
                                recordLabel(record)
                            } else {
                                Spacer(minLength: 4)
                                Text(L("查看 %@ 条记录", source.records.count)).fixedSize()
                            }
                        }
                    }.buttonStyle(.link).font(.callout).help(source.topic)
                }
            }
        }
        .sheet(item: $group) { source in
            if source.records.count == 1, let record = source.records.first {
                detail(record)
            } else {
                recordList(source)
            }
        }
    }

    private func recordList(_ source: BriefingSource) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text("[\(source.number)] \(source.topic)").font(.headline).lineLimit(2)
                Spacer()
                Button(L("关闭")) { group = nil }.keyboardShortcut(.cancelAction)
            }
            List(source.records) { record in
                Button { selected = record } label: {
                    HStack {
                        if let action = record.action { Text(action).lineLimit(1) }
                        recordLabel(record)
                    }
                }.buttonStyle(.link)
            }
        }
        .padding().frame(width: 480, height: 300)
        .sheet(item: $selected) { record in detail(record) }
    }

    private func detail(_ record: BriefingRecord) -> some View {
        SessionDetailSheet(client: client, sessionID: record.sessionID, initialRecordID: record.recordID)
    }

    @ViewBuilder private func recordLabel(_ record: BriefingRecord) -> some View {
        Text(record.status == "blocked" ? L("执行异常") : MarroFormat.statusLabel(record.status)).fixedSize()
        Spacer(minLength: 4)
        Text("\(record.hostID) · \(MarroFormat.shortTime(fromUnixMs: record.ts))")
            .font(.caption).foregroundStyle(.secondary)
    }
}

struct PagedDisclosure<Item: Identifiable, Row: View>: View {
    let label: String
    let items: [Item]
    @ViewBuilder let row: (Item) -> Row
    @State private var page = 0
    private let size = 25

    var body: some View {
        let last = max(0, items.count - 1) / size
        let current = min(page, last)
        DisclosureGroup(label) {
            if last > 0 {
                HStack {
                    Button(L("上一页")) { page = current - 1 }.disabled(current == 0)
                    Text("\(current + 1) / \(last + 1)").monospacedDigit()
                    Button(L("下一页")) { page = current + 1 }.disabled(current == last)
                }.controlSize(.small)
            }
            ForEach(items.dropFirst(current * size).prefix(size), content: row)
        }
    }
}

struct BriefingFilters: View {
    let selection: BriefingSelection
    let hosts: [HostInfo]
    @Binding var filter: BriefingFilter

    var body: some View {
        HStack(spacing: 10) {
            Text(L("机器"))
            BriefingMultiSelect(all: L("全部机器"), options: selection.hosts, selected: $filter.hosts) { id in
                let label = hosts.first { $0.hostID == id }?.label ?? ""
                return label.isEmpty ? id : label
            }
            Text(L("项目"))
            BriefingMultiSelect(all: L("全部项目"), options: selection.projects, selected: $filter.projects, name: projectName)
            if filter.active {
                Button(L("清除筛选")) { filter = BriefingFilter() }
            }
        }
        .controlSize(.small)
    }

    private func projectName(_ root: String) -> String {
        guard !root.isEmpty else { return L("未归属项目") }
        let name = (root as NSString).lastPathComponent
        if selection.projects.contains(where: { $0 != root && ($0 as NSString).lastPathComponent == name }) {
            return (root as NSString).abbreviatingWithTildeInPath
        }
        return root.contains("/.orca/bots/") ? "Orca Bot · " + name : name
    }
}

private struct BriefingMultiSelect: View {
    let all: String
    let options: [String]
    @Binding var selected: Set<String>
    let name: (String) -> String
    @State private var showing = false

    private var title: String {
        guard let first = selected.first else { return all }
        return selected.count == 1 ? name(first) : L("已选 %@ 项", selected.count)
    }

    var body: some View {
        Button { showing.toggle() } label: {
            HStack {
                Text(title).lineLimit(1).truncationMode(.middle)
                Image(systemName: "chevron.down").font(.caption2)
            }
        }
        .popover(isPresented: $showing) {
            VStack(alignment: .leading, spacing: 10) {
                Button(all) { selected.removeAll() }
                    .disabled(selected.isEmpty)
                Divider()
                ViewThatFits(in: .vertical) {
                    choices
                    ScrollView { choices }
                }
                .frame(maxHeight: 300)
            }
            .frame(width: 260)
            .padding(12)
            .controlSize(.regular)
        }
    }

    private var choices: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(options, id: \.self) { value in
                Toggle(name(value), isOn: Binding(
                    get: { selected.contains(value) },
                    set: { enabled in
                        if enabled { selected.insert(value) }
                        else { selected.remove(value) }
                    }
                ))
                .toggleStyle(.checkbox)
                .lineLimit(1)
                .truncationMode(.middle)
                .help(name(value))
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .fixedSize(horizontal: false, vertical: true)
    }
}
