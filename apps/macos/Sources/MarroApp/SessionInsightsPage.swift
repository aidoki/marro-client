import SwiftUI
import MarroCoreKit

@MainActor @Observable final class InsightsBrowser {
    struct Selection: Equatable {
        let filter: InsightFilter
        let includeHidden: Bool
        let revision: Int
        let utcDay: Int
    }

    let visibility: SessionVisibility
    let source = PageSnapshot<[SessionListing]>()
    var filter = InsightFilter()
    var hosts = [String]()
    var agents = [String]()
    var summary: InsightSummary?
    var rendered: Selection?
    var limit = 40
    var rank = "tool"
    var rankExpanded = false
    var estimated = true
    var includeHidden = false
    var position = ScrollPosition()

    init(visibility: SessionVisibility = .read()) { self.visibility = visibility }

    var selection: Selection {
        Selection(filter: filter, includeHidden: includeHidden, revision: source.revision,
                  utcDay: Int(Date().timeIntervalSince1970 / 86400))
    }

    func summarize(_ target: Selection) async {
        guard let rows = source.value, target != rendered else { return }
        if rendered?.revision != target.revision {
            hosts = Set(rows.map(\.Host)).sorted()
            agents = Set(rows.map(\.Agent)).sorted()
            if !hosts.contains(filter.host) { filter.host = "" }
            if agents.allSatisfy(filter.excludedAgents.contains) { filter.excludedAgents = [] }
        }
        guard target == selection else { return }
        let next = await Task.detached {
            InsightSummary(rows: target.includeHidden ? rows : rows.filter { $0.Hidden != true }, filter: target.filter)
        }.value
        guard !Task.isCancelled, target == selection else { return }
        if rendered?.filter != target.filter || rendered?.includeHidden != target.includeHidden {
            limit = 40
            position = ScrollPosition()
        }
        summary = next
        rendered = target
    }
}

struct SessionInsightsPage: View {
    let client: UnixSocketClient
    @Bindable var browser: InsightsBrowser
    let open: (String) -> Void
    private var loading: Bool { browser.source.loading }

    private func load(force: Bool = false) async {
        let visibility = browser.visibility
        await browser.source.load(force: force) { [client] in
            try await client.sessionInsights(visibility: visibility)
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            controls
            Divider()
            if let failure = browser.source.failure, browser.summary == nil {
                ContentUnavailableView(L("无法读取洞察"),systemImage:"exclamationmark.triangle",description:Text(failure))
            } else if let summary = browser.summary, browser.includeHidden || browser.rendered?.includeHidden != true {
                GeometryReader { frame in
                    ScrollView {
                        dashboard(summary, wide: frame.size.width >= 710)
                            .padding(16)
                    }.scrollPosition($browser.position)
                }
            } else {
                ProgressView(L("正在汇总会话记录…")).frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .task { await load() }
        .task(id: browser.selection) { await browser.summarize(browser.selection) }
    }

    private var controls: some View {
        VStack(spacing: 12) {
            HStack(spacing: 10) {
                Text(L("洞察")).font(.title2.bold()).fixedSize()
                Spacer()
                Picker(L("日期范围"), selection: $browser.filter.days) {
                    Text(L("今天")).tag(1)
                    Text(L("7 天")).tag(7)
                    Text(L("30 天")).tag(30)
                    Text(L("全部")).tag(0)
                }.labelsHidden().pickerStyle(.segmented).fixedSize()
                Picker(L("主机"), selection: $browser.filter.host) {
                    Text(L("所有主机")).tag("")
                    ForEach(browser.hosts,id: \.self) { Text($0).tag($0) }
                }.labelsHidden().frame(maxWidth: 135)
                Button(L("刷新"),systemImage:"arrow.clockwise") { Task { await load(force: true) } }
                    .labelStyle(.iconOnly).disabled(loading).help(L("刷新洞察"))
            }
            HStack(spacing: 8) {
                ScrollView(.horizontal,showsIndicators:false) {
                    HStack(spacing: 6) {
                        ForEach(browser.agents, id: \.self) { id in
                            Toggle(isOn: Binding(get: { !browser.filter.excludedAgents.contains(id) }, set: { included in
                                if included { browser.filter.excludedAgents.remove(id) }
                                else { browser.filter.excludedAgents.insert(id) }
                            })) {
                                HStack(spacing: 4) {
                                    if let image = NSImage(named: id == "agy" ? "antigravity" : id) {
                                        Image(nsImage: image).resizable().scaledToFit().frame(width: 13,height: 13)
                                    }
                                    Text(MarroFormat.agentDisplayName(id))
                                }
                            }
                            .toggleStyle(.button).controlSize(.small)
                            .disabled(browser.agents.filter { !browser.filter.excludedAgents.contains($0) } == [id])
                        }
                    }.padding(.vertical, 2)
                }.fixedSize(horizontal:false,vertical:true)
                HiddenSessionsToggle(rows: browser.source.value ?? [], show: $browser.includeHidden)
                TextField(L("搜索会话、项目或模型"),text:$browser.filter.query)
                    .textFieldStyle(.roundedBorder).frame(minWidth:145,maxWidth:180)
            }
            if let day = browser.filter.day {
                HStack {
                    Text(L("仅查看 %@ · UTC", day)).font(.callout.weight(.medium))
                    Spacer()
                    Button(L("恢复时间范围")) { browser.filter.day = nil }.buttonStyle(.link)
                }
            }
        }.padding(16)
        .onChange(of: browser.filter.days) { browser.filter.day = nil }
        .onChange(of: browser.filter.host) { browser.filter.day = nil }
        .onChange(of: browser.filter.excludedAgents) { browser.filter.day = nil }
    }

    private func dashboard(_ data: InsightSummary, wide: Bool) -> some View {
        let pair = wide ? AnyLayout(HStackLayout(alignment: .top,spacing: 12)) : AnyLayout(VStackLayout(spacing: 12))
        return VStack(alignment:.leading,spacing:12) {
            HStack {
                metric(L("当前会话"),data.sessions.count.formatted())
                Divider()
                metric(L("已记录 Token"), MarroFormat.tokens(data.tokens))
                Divider()
                metric(L("缓存读取"),MarroFormat.tokens(data.recorded["cache"]))
                Divider()
                metric(L("用量记录"),data.events.formatted())
            }.fixedSize(horizontal:false,vertical:true)
            HStack {
                Text(L("%@ / %@ 场会话有用量记录 · 按来源会话汇总", data.known, data.sessions.count))
                if data.undated > 0 { Text(L("另有 %@ 条用量缺少日期", data.undated)) }
                Spacer()
                if let failure = browser.source.failure {
                    Text(L("刷新失败，显示缓存")).foregroundStyle(.orange).help(failure)
                }
                if loading { ProgressView().controlSize(.small) }
            }.font(.caption).foregroundStyle(.secondary)
            pair {
                GroupBox {
                    VStack(alignment:.leading,spacing: 10) {
                        HStack {
                            Text(L("Token 构成")).font(.headline)
                            Spacer()
                            Picker(L("构成口径"),selection:$browser.estimated) {
                                Text(L("内容类型")).tag(true)
                                Text(L("实际用量")).tag(false)
                            }.labelsHidden().pickerStyle(.segmented).frame(width:154).controlSize(.small)
                        }
                        InsightRing(counts: browser.estimated ? data.categories : data.recorded, estimated: browser.estimated)
                        Text(browser.estimated ? L("按可见记录的 UTF-8 字节数估算，缺失项显示 —") : L("按来源标记拆分缓存与推理，分项合计可能与总量不同"))
                            .font(.caption).foregroundStyle(.secondary)
                    }.frame(minHeight:218,alignment:.topLeading).padding(6)
                }.frame(maxWidth:.infinity)
                GroupBox {
                    InsightRankings(summary: data, rank: $browser.rank, expanded: $browser.rankExpanded)
                        .padding(6).frame(maxWidth:.infinity, minHeight: 218, alignment:.top)
                }.frame(maxWidth:.infinity)
            }
            pair {
                GroupBox {
                    InsightCalendar(activity:data.activity, day:$browser.filter.day).padding(6)
                }.frame(maxWidth:.infinity)
                GroupBox {
                    latest(data).padding(6).frame(maxWidth:.infinity,minHeight:211,alignment:.topLeading)
                }.frame(maxWidth:.infinity)
            }
            HStack {
                Text(L("会话明细")).font(.headline)
                Spacer()
                Picker(L("排序"), selection: $browser.filter.order) {
                    ForEach(InsightFilter.Sort.allCases, id: \.self) { Text(L($0.rawValue)).tag($0) }
                }.frame(width: 180).controlSize(.small)
            }
            LazyVGrid(columns:[GridItem(.adaptive(minimum: 251),spacing:12)],spacing:12) {
                ForEach(data.sessions.prefix(browser.limit)) { session in
                    Button { open(session.id) } label: { InsightSessionCard(session:session) }
                        .buttonStyle(.plain)
                }
            }
            if data.sessions.isEmpty {
                Text(L("没有匹配的会话")).foregroundStyle(.secondary)
            } else if data.sessions.count > browser.limit {
                Button(L("加载更多会话")) { browser.limit += 40 }.frame(maxWidth:.infinity)
            }
        }
    }

    private func metric(_ title: String,_ value: String) -> some View {
        VStack(alignment:.leading,spacing:5) {
            Text(title).font(.callout).foregroundStyle(.secondary)
            Text(value).font(.title2.bold()).monospacedDigit()
        }.frame(maxWidth:.infinity,alignment:.leading)
    }

    private func latest(_ data: InsightSummary) -> some View {
        VStack(alignment:.leading,spacing: 10) {
            HStack {
                Text(L("最新上下文组成")).font(.headline)
                Spacer()
                Text(data.context.isEmpty ? "—" : "≈" + MarroFormat.tokens(data.context.values.reduce(0,+)))
                    .monospacedDigit().font(.headline)
            }
            ContextStrip(values:data.context).frame(height:11)
            LazyVGrid(columns:[GridItem(.flexible()),GridItem(.flexible())],spacing: 8) {
                ForEach(InsightPart.context) { part in
                    HStack(spacing: 5) {
                        Circle().fill(part.color).frame(width:7,height:7)
                        Text(part.name)
                        Spacer()
                        Text(MarroFormat.tokens(data.context[part.id])).monospacedDigit()
                    }.font(.caption)
                }
            }
            Text(L("汇总 %@ 场会话最后一次提问时的可见内容。此估算值与累计 Token 用量分开计算。", data.contexts))
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal:false,vertical:true)
        }
    }
}

private struct InsightSessionCard: View {
    let session: InsightSummary.Session
    var body: some View {
        let row = session.row
        GroupBox {
            VStack(alignment:.leading,spacing: 8) {
                HStack {
                    Text(row.Title.isEmpty ? row.ID : row.Title).font(.headline).lineLimit(1)
                    Spacer()
                    Image(systemName:"chevron.forward").foregroundStyle(.tertiary)
                }
                HStack(spacing: 6) {
                    Text(MarroFormat.agentDisplayName(row.Agent) + " · " + row.Host)
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    SessionModeLabels(speed: row.Speed, persistent: row.Persistent)
                }
                HStack {
                    LabeledContent(L("Token"),value:MarroFormat.tokens(session.tokens))
                    Divider()
                    LabeledContent(L("上下文"),value:session.context.map { "≈" + MarroFormat.tokens($0) } ?? "—")
                }.font(.callout).monospacedDigit().fixedSize(horizontal:false,vertical:true)
                ContextStrip(values:row.Context ?? [:]).frame(height: 6)
                HStack {
                    Text(session.context == nil ? L("缺少上下文") : L("可见内容估算"))
                    Spacer()
                    Text(L("%@ 次提问", row.Turns ?? 0))
                }.font(.caption).foregroundStyle(.secondary)
            }.padding(5).contentShape(Rectangle())
        }.help(row.Title)
    }
}
