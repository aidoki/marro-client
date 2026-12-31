import AppKit
import SwiftUI
import Charts
import MarroCoreKit

struct SessionDetailSheet: View {
    let client: UnixSocketClient
    let sessionID: String
    var initialRecordID: String? = nil
    @Environment(\.dismiss) private var dismiss
    @State private var detail: SessionDetailResponse?
    @State private var usage = [SessionUsage]()
    @State private var projection = ContextProjection([])
    @State private var failure: String?
    @State private var copied = false
    @State private var section = "insights"
    @State private var loadingUsage = true
    @State private var refresh = 0
    @State private var loaded = 0
    @State private var focus: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(detail?.session.Title ?? sessionID).font(.headline).lineLimit(1)
                        SessionModeLabels(speed: detail?.session.Speed, persistent: detail?.session.Persistent)
                    }
                    if let s = detail?.session {
                        Text([MarroFormat.agentDisplayName(s.Agent),s.HostID,s.Model,s.GitBranch].filter { !$0.isEmpty }.joined(separator: " · "))
                            .foregroundStyle(.secondary).font(.caption).lineLimit(1)
                    }
                }
                Spacer()
                Button(copied ? L("已复制") : L("复制接续上下文")) {
                    Task {
                        do {
                            let text = try await client.fetchHandoff(sessionID: sessionID)
                            NSPasteboard.general.clearContents()
                            NSPasteboard.general.setString(text, forType: .string)
                            copied = true
                        } catch { failure = error.localizedDescription }
                    }
                }
                Button(L("刷新"), systemImage: "arrow.clockwise") { refresh += 1 }.labelStyle(.iconOnly)
                Button(L("关闭")) { dismiss() }.keyboardShortcut(.cancelAction)
            }
            Picker(L("查看"), selection: $section) {
                Text(L("对话")).tag("chat")
                Text(L("上下文")).tag("context")
                Text(L("洞察")).tag("insights")
                Text(L("轨迹")).tag("trace")
            }.pickerStyle(.segmented).labelsHidden()
            if let failure { Text(failure).foregroundStyle(.red).textSelection(.enabled) }
            if let detail {
                let records = detail.records ?? []
                if detail.summarized == true {
                    Text(L("历史用量已按天汇总，无法查看逐次消耗。")).font(.caption).foregroundStyle(.secondary)
                }
                if detail.sourceUnavailable == true || records.contains(where: { $0.SourceUnavailable == true }) {
                    Label(L("部分原文暂不可用，请检查来源或远端连接后刷新。"), systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.secondary)
                }
                switch section {
                case "context":
                    ContextExplorer(records: records, projection: projection, jump: reveal)
                case "insights":
                    SessionInsights(session: detail.session, records: records, projection: projection, usage: usage, loadingUsage: loadingUsage, jump: reveal)
                case "trace":
                    TrajectoryExplorer(records: records, focus: $focus)
                        .id(loaded)
                default:
                    RecordReader(records: records.filter { ["message","tool_call","tool_result"].contains($0.Kind) })
                }
            } else if failure == nil {
                ProgressView(L("加载会话记录…")).frame(maxWidth: .infinity,maxHeight: .infinity)
            }
            Spacer(minLength: 0)
        }
        .padding()
        .frame(minWidth: 600, idealWidth: 830, maxWidth: .infinity, minHeight: 410, idealHeight: 600, maxHeight: .infinity)
        .task(id: refresh) {
            failure = nil
            do {
                let result = try await client.fetchSession(id: sessionID)
                let next = await Task.detached { ContextProjection(result.records ?? []) }.value
                try Task.checkCancellation()
                loaded = refresh
                projection = next
                if refresh == 0, let initialRecordID {
                    if let record = result.records?.first(where: { $0.id == initialRecordID }) {
                        reveal(record)
                    } else {
                        failure = L("找不到引用的原始记录。")
                    }
                }
                detail = result
                usage = []
                loadingUsage = true
                let events = try await client.usageEvents(id: sessionID)
                try Task.checkCancellation()
                usage = events
                loadingUsage = false
            } catch {
                if !Task.isCancelled { loadingUsage = false; failure = error.localizedDescription }
            }
        }
    }

    private func reveal(_ record: SessionRecord) {
        focus = record.id
        section = "trace"
    }
}

private struct RecordReader: View {
    let records: [SessionRecord]
    @State private var query = ""
    @State private var kind = ""
    @State private var errorsOnly = false

    private var filtered: [SessionRecord] {
        records.filter { r in
            (kind.isEmpty || r.Kind == kind) && (!errorsOnly || r.IsError) &&
            (query.isEmpty || [r.ToolName, r.FilePath, r.Content, r.Role, r.RecordID].contains { $0.localizedCaseInsensitiveContains(query) })
        }
    }

    var body: some View {
        let visible = filtered
        VStack {
            HStack {
                TextField(L("查找内容、工具、路径或记录 ID"), text: $query).textFieldStyle(.roundedBorder)
                Picker(L("类型"), selection: $kind) {
                    Text(L("全部类型")).tag("")
                    ForEach(Set(records.map(\.Kind)).sorted(), id: \.self) { Text($0).tag($0) }
                }.labelsHidden().frame(width: 132)
                Toggle(L("仅错误"), isOn: $errorsOnly)
                Text(L("%@ 条", visible.count)).foregroundStyle(.secondary)
            }
            ScrollViewReader { proxy in
                List(visible) { item in
                    RecordView(record: item)
                }
                .overlay { if visible.isEmpty { ContentUnavailableView(L("暂无匹配记录"), systemImage: "text.bubble") } }
                HStack {
                    Button(L("首条")) { if let r = visible.first { proxy.scrollTo(r.id, anchor: .top) } }
                    Button(L("末条")) { if let r = visible.last { proxy.scrollTo(r.id, anchor: .bottom) } }
                    Spacer()
                }
            }
        }
    }
}

private struct RecordView: View {
    let record: SessionRecord
    @State private var expanded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack {
                Text("#\(record.Seq)").monospacedDigit()
                Text(record.Role == "user" ? L("用户") : record.Kind == "message" ? L("助手") : record.Kind == "tool_call" ? L("调用工具") : L("工具返回"))
                    .fontWeight(.semibold)
                if !record.ToolName.isEmpty { Text(record.ToolName) }
                if record.IsError { Label(L("错误"),systemImage: "exclamationmark.triangle").foregroundStyle(.red) }
                Spacer()
                if let ts = record.TS { Text(Date(timeIntervalSince1970: Double(ts)/1000), format: .dateTime.month().day().hour().minute().second()) }
            }.font(.caption).foregroundStyle(.secondary)
            if !record.FilePath.isEmpty { Text("\(record.ChangeKind) \(record.FilePath)").font(.caption).textSelection(.enabled) }
            if !record.Content.isEmpty {
                Text(verbatim: expanded ? record.Content : String(record.Content.prefix(1000)))
                    .font(record.Kind == "message" ? .body : .system(.callout, design: .monospaced))
                    .textSelection(.enabled)
                if record.Content.utf8.count > 1000 && record.Content.count > 1000 {
                    Button(expanded ? L("收起") : L("展开全文")) { expanded.toggle() }.buttonStyle(.link)
                }
            }
        }.padding(.vertical, 5).contextMenu {
            Button(L("复制全文")) { NSPasteboard.general.clearContents(); NSPasteboard.general.setString(record.Content, forType: .string) }
        }
    }
}

private struct ContextExplorer: View {
    let records: [SessionRecord]
    let projection: ContextProjection
    let jump: (SessionRecord) -> Void
    @State private var turnID: Int?
    @State private var category = ""

    var body: some View {
        let turns = projection.turns
        if let turn = turns.first(where: { $0.id == turnID }) ?? turns.last {
            HSplitView {
                List(turns, selection: Binding(get: { turn.id }, set: { turnID = $0; category = "" })) { point in
                    VStack(alignment: .leading) {
                        Text(records[point.id].Content).lineLimit(2)
                        Text(L("#%@ · 约 %@ Token", records[point.id].Seq, MarroFormat.tokens(point.tokens))).font(.caption).foregroundStyle(.secondary)
                    }.padding(.vertical, 3).tag(point.id)
                }.frame(minWidth: 155, idealWidth: 215, maxWidth: 270)
                VStack(alignment: .leading,spacing: 8) {
                    Text(L("截至所选提问 · 约 %@ Token", MarroFormat.tokens(turn.tokens))).font(.headline)
                    Text(L("按已记录内容每 4 个 UTF-8 字节估算 1 Token，不代表模型实际窗口占用。")).font(.caption).foregroundStyle(.secondary)
                    ForEach(turn.categories.keys.sorted(),id: \.self) { key in
                        let count = turn.categories[key] ?? 0
                        HStack {
                            Text(key).frame(width: 70,alignment: .leading)
                            ProgressView(value: Double(count),total: Double(max(turn.tokens,1)))
                            Text(MarroFormat.tokens(count)).monospacedDigit().frame(width: 64,alignment: .trailing)
                        }.font(.caption)
                    }
                    Picker(L("上下文条目"),selection: $category) {
                        Text(L("全部类别")).tag("")
                        ForEach(turn.categories.keys.sorted(),id: \.self) { Text($0).tag($0) }
                    }
                    List(records.prefix(turn.id + 1).filter { r in
                        guard let key = ContextProjection.category(r) else { return false }
                        return category.isEmpty || key == category
                    }) { r in
                        Button { jump(r) } label: {
                            HStack {
                                Text("#\(r.Seq) · \(ContextProjection.category(r) ?? r.Kind)").foregroundStyle(.secondary)
                                Text(r.Content).lineLimit(1)
                                Spacer()
                                Text(MarroFormat.tokens(ContextProjection.estimate(r)))
                            }.contentShape(Rectangle())
                        }.buttonStyle(.plain)
                    }
                }.padding(.leading, 10)
            }
        } else {
            ContentUnavailableView(L("没有可识别的提问边界"),systemImage: "text.bubble", description: Text(L("可在轨迹中查看原始记录。")))
        }
    }
}

private struct SessionInsights: View {
    let session: SessionHeader
    let records: [SessionRecord]
    let projection: ContextProjection
    let usage: [SessionUsage]
    let loadingUsage: Bool
    let jump: (SessionRecord) -> Void

    private var usageParts: [String:Int64] {
        var parts: [String:Int64] = [:]
        parts["input"] = knownSum(usage.map(\.UncachedInput))
        parts["cache"] = knownSum(usage.map(\.CacheRead))
        parts["write"] = knownSum(usage.map(\.CacheWrite))
        parts["output"] = knownSum(usage.map(\.PlainOutput))
        parts["reasoning"] = knownSum(usage.map(\.Reasoning))
        if let total = knownSum(usage.map(\.Total)), total > parts.values.reduce(0,+) {
            parts["unknown"] = total - parts.values.reduce(0,+)
        }
        return parts
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                let path = session.Cwd.isEmpty ? session.RepoRoot : session.Cwd
                VStack(alignment: .leading, spacing: 6) {
                    if !path.isEmpty {
                        InsightPath(path: path)
                    }
                    HStack(spacing: 14) {
                        Label("\(MarroFormat.shortTime(fromUnixMs: session.StartedAt)) – \(MarroFormat.shortTime(fromUnixMs: session.UpdatedAt))", systemImage: "clock")
                        Label(L("%@ 次提问", projection.turns.count), systemImage: "bubble.left")
                        Label(L("%@ 条错误", projection.failed), systemImage: "exclamationmark.triangle")
                            .foregroundStyle(projection.failed > 0 ? Color.orange : Color.secondary)
                    }
                    .font(.caption).foregroundStyle(.secondary).monospacedDigit()
                }
                if !usage.isEmpty {
                    InsightList(ranking: SessionRanking(usage: usage), usageCount: usage.count)
                } else if loadingUsage {
                    ProgressView(L("加载模型用量…")).controlSize(.small)
                } else {
                    Text(L("会话未记录用量")).foregroundStyle(.secondary)
                }
                if !projection.tools.isEmpty {
                    InsightList(ranking: SessionRanking(tools: projection.tools))
                } else {
                    Label(L("未记录工具调用"), systemImage: "wrench.and.screwdriver").foregroundStyle(.secondary)
                }
                if !usage.isEmpty {
                    GroupBox(L("实际用量分项")) {
                        InsightRing(counts: usageParts, estimated: false).padding(12)
                    }
                    TurnUsageChart(usage: usage, records: records, turns: projection.turns, jump: jump)
                    DisclosureGroup(L("逐条用量")) {
                        LazyVStack {
                            ForEach(usage) { event in
                                HStack {
                                    Text(MarroFormat.shortTime(fromUnixMs: event.TS))
                                    Text(event.Model).lineLimit(1)
                                    SessionModeLabels(speed: event.Speed, multiplier: event.EstimatedMultiplier)
                                    Spacer()
                                    Text(L("输入 %@ · 输出 %@ · 缓存 %@", MarroFormat.tokens(event.Input), MarroFormat.tokens(event.Output), MarroFormat.tokens(event.CacheRead)))
                                }.font(.caption)
                            }
                        }
                    }
                }
                if let last = projection.turns.last {
                    Text(L("上下文增长 · 最后一次提问约 %@ Token", MarroFormat.tokens(last.tokens))).font(.headline)
                    TurnBreakdown(turns:projection.turns) { jump(records[$0]) }
                }
                if !projection.files.isEmpty {
                    DisclosureGroup(L("涉及文件（%@）", projection.files.count)) {
                        LazyVStack(spacing: 6) {
                            ForEach(projection.files.sorted(), id: \.self) { path in
                                InsightPath(path: path, isFile: true)
                            }
                        }
                    }
                }
                if projection.failed > 0 {
                    Text(L("错误记录")).font(.headline)
                    ForEach(records.filter(\.IsError)) { r in
                        Button("#\(r.Seq)  \(r.Content.prefix(100))") { jump(r) }.lineLimit(1)
                    }
                }
            }.frame(maxWidth: .infinity,alignment: .leading).padding(5)
        }
    }
}

private struct TurnBreakdown: View {
    let turns: [ContextProjection.Turn]
    let reveal: (Int) -> Void
    @State private var delta = false
    @State private var selected: Int?
    @State private var page = 0

    private func count(_ i: Int, _ name: String) -> Int64 {
        let old = delta && i > 0 ? turns[i-1].categories[name] ?? 0 : 0
        return max(0,(turns[i].categories[name] ?? 0) - old)
    }

    var body: some View {
        let end = max(1,turns.count - page * 60)
        let start = max(0,end - 60)
        let current = min(end-1,max(start,selected ?? (end-1)))
        VStack(alignment:.leading,spacing: 10) {
            HStack {
                Picker(L("上下文变化"), selection:$delta) {
                    Text(L("累计")).tag(false)
                    Text(L("增量")).tag(true)
                }.pickerStyle(.segmented).labelsHidden().frame(width:130)
                Spacer()
                if turns.count > 60 {
                    Button(L("较早")) { page += 1; selected = nil }.disabled(start == 0)
                    Button(L("较晚")) { page -= 1; selected = nil }.disabled(page == 0)
                }
                Button(L("第 %@ 次提问 · 查看轨迹", current+1)) { reveal(turns[current].id) }
            }
            Chart {
                ForEach(start..<end,id: \.self) { i in
                    ForEach(InsightPart.context) { part in
                        let n = count(i,part.name)
                        if n > 0 {
                            BarMark(x:.value(L("提问"),i+1),y:.value(part.name,n))
                                .foregroundStyle(part.color)
                                .opacity(selected == nil || current == i ? 1 : 0.45)
                        }
                    }
                }
            }
            .chartXSelection(value: Binding<Int?>(get: { selected.map { $0 + 1 } },set: { if let number = $0 { selected = number-1 } }))
            .frame(height: 130)
            HStack {
                ForEach(InsightPart.context) { part in
                    let n = count(current,part.name)
                    if n > 0 {
                        Circle().fill(part.color).frame(width:7,height:7)
                        Text(part.name + " " + MarroFormat.tokens(n)).font(.caption)
                    }
                }
            }
        }
    }
}
