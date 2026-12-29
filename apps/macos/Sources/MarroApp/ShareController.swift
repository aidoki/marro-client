import AppKit
import SwiftUI
import UniformTypeIdentifiers
import MarroCoreKit

@MainActor
final class ShareController: NSObject, NSWindowDelegate {
    static let shared = ShareController()
    private var window: NSWindow?
    private var drafts = ShareDrafts()

    func show(client: UnixSocketClient, report: UsageReport? = nil, days: Int = 30) {
        let view = UsageShareView(client: client, initial: report, initialDays: days, drafts: drafts)
        let win = window ?? NSWindow(contentRect: NSRect(x: 0,y: 0,width: 745,height: 680),
            styleMask: [.titled,.closable,.resizable,.miniaturizable], backing: .buffered, defer: true)
        let host = NSHostingController(rootView: view)
        host.sizingOptions = []
        let size = win.contentLayoutRect.size
        win.contentViewController = host
        win.setContentSize(size)
        win.minSize = NSSize(width: 585,height: 500)
        win.isReleasedWhenClosed = false
        win.delegate = self
        win.title = L("分享")
        if window == nil { win.center() }
        window = win
        win.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func windowWillClose(_ notification: Notification) {
        window?.contentViewController = nil
        window = nil
        drafts = ShareDrafts()
    }
}

private struct UsageShareView: View {
    private enum ContentMode { case usage, quota, both }
    @ObservedObject private var accounts = ProviderAccounts.shared
    @State private var mode = ContentMode.usage
    @State private var selectedQuotas = Set<String>()
    @State private var showReset = false
    @State private var showSessions = true
    @State private var showAnalogy = true
    @State private var showCharts = true
    @State private var showInsights = true

    private var quotas: [ShareQuota] {
        accounts.visibleProviders.flatMap { provider in
            (accounts.readings[provider]?.metrics ?? []).map { metric in
                let reset = metric.reset.flatMap { timestamp -> String? in
                    guard timestamp > 0 else { return nil }
                    return Date(timeIntervalSince1970: timestamp).formatted(.dateTime.month().day().hour().minute()) + L(" 重置")
                }
                return ShareQuota(title: provider.name + " · " + metric.label, value: metric.display,
                                  reset: reset, percent: metric.unit == "%" ? metric.value : nil)
            }
        }
    }

    private var selection: [ShareQuota] {
        mode == .usage ? [] : quotas.filter { selectedQuotas.contains($0.id) }
    }

    @ViewBuilder private var quotaControls: some View {
        HStack {
            Text(L("选择本机额度（最多 6 项）")).font(.headline)
            Spacer()
            if accounts.busy.isEmpty {
                Button(L("刷新"), systemImage: "arrow.clockwise") { accounts.refresh(force: true) }
                    .labelStyle(.iconOnly)
            } else { ProgressView().controlSize(.small) }
        }
        if quotas.isEmpty && accounts.busy.isEmpty {
            Text(L("暂无可用额度，请检查本机账户。")).foregroundStyle(.secondary)
        }
        ForEach(quotas) { item in
            Toggle(item.title + "  " + item.value, isOn: Binding(
                get: { selectedQuotas.contains(item.id) },
                set: { if $0 { selectedQuotas.insert(item.id) } else { selectedQuotas.remove(item.id) } }
            )).disabled(selection.count >= 6 && !selectedQuotas.contains(item.id))
        }
        if selection.contains(where: { $0.reset != nil }) {
            Toggle(L("重置时间"), isOn: $showReset)
        }
    }

    let client: UnixSocketClient
    let initial: UsageReport?
    let initialDays: Int
    @State private var days: Int

    let drafts: ShareDrafts

    init(client: UnixSocketClient, initial: UsageReport?, initialDays: Int, drafts: ShareDrafts) {
        self.drafts = drafts
        self.client = client
        self.initial = initial
        self.initialDays = initialDays
        _days = State(initialValue: initialDays)
    }

    @State private var report: UsageReport?
    @State private var renderer: ShareRenderer?
    @State private var format = "original"
    @State private var style = "classic"
    @State private var character = "auto"
    @State private var showSummary = false
    private var summary: String { report.map { drafts[$0] } ?? "" }
    @State private var summaryError: String?
    @State private var generation: UUID?
    private var shortPeriod: Bool { days == 1 || days == 7 }
    @State private var analogy = 0
    @State private var insights = [ShareInsight]()
    @State private var png: Data?
    @State private var image: NSImage?
    @State private var failure: String?
    @State private var revision = 0

    private var summaryControls: some View {
        VStack(alignment: .leading, spacing: 8) {
            Toggle(L("显示工作小结"), isOn: $showSummary)
            if showSummary {
                Text(L("点击生成会将筛选后的任务目标和结果摘要发送给简报模型，可能产生费用。分享前请核对内容。"))
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Button(summary.isEmpty ? L("AI 生成") : L("重新生成")) {
                        summaryError = nil
                        generation = UUID()
                    }.disabled(report == nil || generation != nil)
                    if generation != nil { ProgressView().controlSize(.small) }
                }
                if let report {
                    TextField(L("输入或编辑工作小结"), text: Binding(
                        get: { drafts[report] },
                        set: { drafts[report] = $0 }
                    ), axis: .vertical)
                    .lineLimit(2...4).disabled(generation != nil)
                }
                if let summaryError {
                    Text(summaryError).font(.caption).foregroundStyle(.red).fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .task(id: generation) {
            guard let generation, let report else { return }
            do {
                let draft = try await client.shareSummary(report: report)
                guard !Task.isCancelled, self.generation == generation else { return }
                drafts[report] = draft
            } catch {
                guard !Task.isCancelled, self.generation == generation else { return }
                struct Failure: Decodable { let user_message: String }
                if case UnixSocketError.httpStatus(_, let body) = error,
                   let failure = try? JSONDecoder().decode(Failure.self, from: Data(body.utf8)) {
                    summaryError = failure.user_message
                } else {
                    summaryError = error.localizedDescription
                }
            }
            self.generation = nil
        }
    }

    var body: some View {
        HStack(spacing: 18) {
            ZStack {
                if mode != .usage && selection.isEmpty {
                    ContentUnavailableView(L("请选择要分享的额度"), systemImage: "checklist")
                } else if let image { Image(nsImage:image).resizable().scaledToFit().shadow(radius: 4) }
                if let failure {
                    ContentUnavailableView(L("无法生成分享图"),systemImage:"exclamationmark.triangle",description:Text(failure))
                        .background(.regularMaterial)
                } else if png == nil && (mode == .usage || !selection.isEmpty) { ProgressView() }
            }.frame(maxWidth:.infinity,maxHeight:.infinity)
            Divider()
            VStack(alignment:.leading,spacing:14) {
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        Text(L("分享内容")).font(.headline)
                        Picker(L("分享内容"), selection: $mode) {
                            Text(L("用量")).tag(ContentMode.usage)
                            Text(L("当前额度")).tag(ContentMode.quota)
                            Text(L("两者")).tag(ContentMode.both)
                        }.pickerStyle(.segmented).labelsHidden()
                        if mode != .usage {
                            quotaControls
                            Divider()
                        }
                        if mode != .quota {
                            Picker(L("时间窗口"), selection: $days) {
                                Text(L("今天")).tag(1)
                                ForEach([7, 30, 90], id: \.self) { Text(L("近 %@ 天", $0)).tag($0) }
                                Text(L("全部")).tag(0)
                            }
                            if let report {
                                Text("\(report.startDate) – \(report.endDate)").foregroundStyle(.secondary)
                            }
                            Toggle(L("会话次数"), isOn: $showSessions)
                            Toggle(L("Token 类比"), isOn: $showAnalogy)
                            Toggle(L("用量图表"), isOn: $showCharts)
                            Toggle(L("洞察"), isOn: $showInsights)
                            if shortPeriod && showCharts { summaryControls }
                            Divider()
                        }
                        if let renderer {
                            Picker(renderer.choices.formatLabel, selection: $format) {
                                ForEach(renderer.choices.formats) { Text($0.label).tag($0.id) }
                            }
                            if let size = image?.representations.first {
                                Text("\(size.pixelsWide, format: .number.grouping(.never)) × \(size.pixelsHigh, format: .number.grouping(.never)) px")
                                    .font(.caption).foregroundStyle(.secondary)
                            }
                            Picker(L("风格"), selection:$style) {
                                ForEach(renderer.choices.styles) { Text($0.label).tag($0.id) }
                            }
                            Picker(L("角色"), selection:$character) {
                                ForEach(renderer.choices.characters) { Text($0.label).tag($0.id) }
                                if character == "doubao-egg" { Text(L("圆滚豆包（隐藏款）")).tag(character) }
                            }
                            Button(L("随机风格")) { shuffleStyle(renderer.choices) }
                            Button(L("随机角色")) { shuffleCharacter(renderer.choices) }
                            if mode != .quota && showAnalogy {
                                Button(L("换个 Token 类比")) { analogy += 1; redraw() }
                            }
                            if mode != .quota && showInsights {
                                Button(L("换一组洞察")) { shuffleInsights(); redraw() }
                            }
                            Button(L("全部随机"), systemImage:"shuffle") {
                                shuffleCharacter(renderer.choices)
                                shuffleStyle(renderer.choices)
                                analogy += 1
                                shuffleInsights()
                                redraw()
                            }
                        }
                    }.frame(maxWidth: .infinity, alignment: .leading).padding(4)
                }
                Text(L("图片在本机生成。导出前请检查预览中的隐私信息。"))
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal:false,vertical:true)
                Button(L("保存 PNG…"),systemImage:"square.and.arrow.down") { save() }
                    .buttonStyle(.borderedProminent).disabled(png == nil || generation != nil)
                    .keyboardShortcut("s", modifiers:.command)
            }.frame(width:245)
        }
        .padding(20)
        .task(id: mode) {
            if mode != .usage { await accounts.watch() }
        }
        .onChange(of: mode) {
            generation = nil
            redraw()
        }
        .onChange(of: selection) { redraw() }
        .onChange(of: showCharts) { generation = nil; redraw() }
        .onChange(of: showInsights) { redraw() }
        .onChange(of: showAnalogy) { redraw() }
        .onChange(of: showSessions) { redraw() }
        .onChange(of: showReset) { redraw() }
        .onChange(of: days) {
            generation = nil
            summaryError = nil
            report = nil
            image = nil
            redraw()
        }
        .onChange(of: showSummary) {
            generation = nil
            summaryError = nil
            image = nil
            redraw()
        }
        .onChange(of: summary) { redraw() }
        .onChange(of: format) { redraw() }
        .onChange(of: style) { redraw() }
        .onChange(of: character) { redraw() }
        .task(id: revision) { await renderPreview() }
    }

    private func renderPreview() async {
        do {
            guard mode == .usage || !selection.isEmpty else { return }
            if mode != .quota && report == nil {
                if !shortPeriod, days == initialDays, let initial {
                    report = initial
                } else {
                    let next = try await client.fetchUsage(days: days, host: initial?.hostFilter, agent: initial?.agentFilter, share: shortPeriod)
                    try Task.checkCancellation()
                    report = next
                }
                shuffleInsights()
            }
            guard let resources = Bundle.main.resourceURL else { return }
            if renderer == nil { renderer = try ShareRenderer(resources: resources, locale: MarroLanguage.catalog) }
            guard let renderer else { return }
            let usage = mode == .quota ? nil : report.map(card)
            let quotas = selection.map { item in
                ShareQuota(title: item.title, value: item.value, reset: showReset ? item.reset : nil, percent: item.percent)
            }
            let output = try await renderer.render(usage: usage, quotas: quotas, style: style, character: character,
                                                   analogy: analogy, format: format)
            guard !Task.isCancelled else { return }
            guard let result = NSImage(data:output) else { throw CocoaError(.fileReadCorruptFile) }
            image = result
            png = output
        } catch {
            if !Task.isCancelled { failure = error.localizedDescription }
        }
    }

    private func redraw() { image = nil; png = nil; failure = nil; revision += 1 }

    private func shuffleStyle(_ choices: ShareChoices) {
        style = choices.styles.filter { $0.id != style }.randomElement()?.id ?? style
    }

    private func shuffleCharacter(_ choices: ShareChoices) {
        let current = character == "auto" ? choices.styles.first(where: { $0.id == style })?.art : character
        let options = choices.characters.filter { !["auto","none"].contains($0.id) && $0.id != current }
        character = Int.random(in: 0..<20) == 0 ? "doubao-egg" : options.randomElement()?.id ?? character
    }

    private func shuffleInsights() {
        guard let report else { return }
        var pool = [ShareInsight]()
        if let model = report.models?.first, model.tokens > 0, model.model != "(unknown)" {
            pool.append(ShareInsight(title: L("用量最高的模型"), detail: model.model))
        }
        if let favorite = report.agents?.first, (favorite.periodTokens ?? 0) > 0 {
            pool.append(ShareInsight(title: L("用量最高的工具"), detail: MarroFormat.agentDisplayName(favorite.agent), agent: favorite.agent))
        }
        if let peak = report.dailyPeak(.tokens), let tokens = peak.tokens, tokens > 0 {
            let scope = report.dailyRangeNote.map { $0 + " · " } ?? ""
            let active = report.daily?.count { ($0.tokens ?? 0) > 0 } ?? 0
            pool.append(ShareInsight(title: scope + L("单日用量峰值"), detail: "\(peak.date) · \(MarroFormat.tokens(tokens)) Token"))
            pool.append(ShareInsight(title: scope + L("有使用记录的天数"), detail: L("%@ 天", active)))
        }
        insights = Array(pool.shuffled().prefix(3))
    }

    private func card(_ report: UsageReport) -> ShareUsage {
        let parts = report.tokenBreakdown
        let agent = report.agentFilter.flatMap { $0.isEmpty ? nil : MarroFormat.agentDisplayName($0) } ?? L("全部工具")
        let summaryText = shortPeriod && showCharts && showSummary
            ? summary.split(whereSeparator: { $0.isWhitespace }).joined(separator: " ") : ""
        return ShareUsage(start: report.startDate, end: report.endDate,
                          tokens: MarroFormat.tokens(report.totalTokens), agent: agent,
                          sessions: showSessions ? report.totalSessions.formatted() : nil,
                          analogyTokens: showAnalogy ? report.totalTokens : nil,
                          daily: (report.daily ?? []).map(\.tokens),
                          dailyRangeNote: report.dailyRangeNote,
                          composition: [(L("输入"), parts.input), (L("缓存读取"), parts.cacheRead),
                                        (L("缓存写入"), parts.cacheWrite), (L("输出"), parts.output)],
                          hourly: shortPeriod ? report.hourly ?? [:] : nil,
                          summary: summaryText, showCharts: showCharts, insights: showInsights ? insights : [])
    }

    private func save() {
        guard let png else { return }
        let panel = NSSavePanel()
        panel.allowedContentTypes = [.png]
        let suffix = format == "original" ? "" : "-\(format)"
        let scope = mode == .quota ? "quota" : [report?.startDate, report?.endDate].compactMap { $0 }.joined(separator: "-")
        panel.nameFieldStringValue = "Marro-\(scope)\(suffix).png"
        guard panel.runModal() == .OK, let url = panel.url else { return }
        do { try png.write(to:url,options:.atomic) }
        catch { NSAlert(error:error).runModal() }
    }
}
