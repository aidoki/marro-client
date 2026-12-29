import SwiftUI
import MarroCoreKit

struct ToolboxSkills: View {
    private struct Request: Equatable {
        var board = SkillRanking.all
        var reload = 0
    }
    @State private var request = Request()
    private var board: SkillRanking { request.board }
    @State private var query = ""
    @State private var loading = true
    @State private var failed = false
    @State private var rows: [RankedSkill] = []
    @State private var fetchedAt: Date?
    @State private var stale = false

    var body: some View {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let visible = term.isEmpty ? rows : rows.filter { $0.matches(term) }
        VStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 12) {
                VStack(alignment: .leading, spacing: 5) {
                    Text(L("skills.sh 是 Vercel 的智能体技能目录，按安装量和近期趋势排行。"))
                        .foregroundStyle(.secondary)
                    Label {
                        Text(L("安装前请检查来源、指令和脚本，自行判断技能是否安全。"))
                    } icon: {
                        Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    }
                }
                .font(.callout).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Picker(L("榜单"), selection: Binding(get: { board }, set: { request = Request(board: $0) })) {
                        Text(L("总榜")).tag(SkillRanking.all)
                        Text(L("24 小时趋势")).tag(SkillRanking.trending)
                        Text(L("热门")).tag(SkillRanking.hot)
                    }
                    .pickerStyle(.segmented).labelsHidden().fixedSize()
                    Spacer()
                    if loading { ProgressView().controlSize(.small) }
                    Button { request.reload += 1 } label: { Label(L("刷新"), systemImage: "arrow.clockwise") }
                        .labelStyle(.iconOnly).help(L("刷新当前榜单")).disabled(loading)
                }
                HStack {
                    TextField(L("搜索榜内技能、作者或仓库"), text: $query)
                        .textFieldStyle(.roundedBorder)
                    if !query.isEmpty {
                        Button(L("清除")) { query = "" }.buttonStyle(.link)
                    }
                }
                HStack {
                    Text(L("排名")).frame(width: 34, alignment: .trailing)
                    Text(L("技能 / 作者与仓库"))
                    Spacer()
                    Text(board == .hot ? L("1 小时安装 / 变化") : board == .trending ? L("24 小时安装") : L("累计安装"))
                }
                .font(.caption).foregroundStyle(.secondary).padding(.trailing, 22)
            }
            .padding(.horizontal, 16).padding(.top, 14).padding(.bottom, 8)
            Divider()
            ScrollView {
                LazyVStack(spacing: 0) {
                    ForEach(visible) { item in
                        Link(destination: item.url) {
                            HStack(spacing: 8) {
                                Text(item.rank.formatted()).monospacedDigit()
                                    .foregroundStyle(.secondary).frame(width: 34, alignment: .trailing)
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(verbatim: item.name).fontWeight(.medium)
                                    Text(verbatim: item.source).font(.caption).foregroundStyle(.secondary)
                                }
                                .lineLimit(1).truncationMode(.middle)
                                Spacer(minLength: 2)
                                VStack(alignment: .trailing, spacing: 3) {
                                    Text(item.installs.formatted())
                                    if board == .hot, let change = item.change {
                                        Text(change.formatted(.number.sign(strategy: .always())))
                                            .font(.caption).foregroundStyle(.secondary)
                                    }
                                }
                                .monospacedDigit().fixedSize()
                                Image(systemName: "arrow.up.right").font(.caption).foregroundStyle(.tertiary)
                            }
                            .padding(.vertical, 5).contentShape(Rectangle())
                        }
                        .buttonStyle(.plain).help(L("在 skills.sh 打开 ") + item.name)
                        .padding(.horizontal,16)
                        Divider()
                    }
                }
            }
            .id(board)
            .overlay {
                if visible.isEmpty && !loading {
                    if failed && rows.isEmpty {
                        ContentUnavailableView {
                            Label(L("暂时无法获取榜单"), systemImage: "exclamationmark.triangle")
                        } actions: {
                            Button(L("重试")) { request.reload += 1 }
                        }
                    } else {
                        ContentUnavailableView(L("榜内没有匹配的技能"), systemImage: "magnifyingglass")
                    }
                }
            }
            Divider()
            HStack {
                if !rows.isEmpty {
                    Text(term.isEmpty ? L("前 %@ 名", rows.count) : L("匹配 %@ / %@", visible.count, rows.count))
                } else if loading {
                    Text(L("正在获取榜单…"))
                }
                Spacer()
                if stale || failed { Text(rows.isEmpty ? L("加载失败") : L("刷新失败，显示缓存")) }
                if let fetchedAt {
                    Text(fetchedAt, format: .dateTime.month().day().hour().minute())
                }
            }
            .font(.caption).foregroundStyle(.secondary).padding(.horizontal, 16).padding(.vertical, 9)
        }
        .onChange(of: board) {
            rows = []
            fetchedAt = nil
            failed = false
            stale = false
            loading = true
        }
        .task(id: request) { await load() }
    }

    private func load() async {
        loading = true
        do {
            let page = try await ToolboxSource.data(board.url, refresh: request.reload > 0, maxAge: 900, parse: SkillRanking.parse)
            try Task.checkCancellation()
            rows = page.value
            fetchedAt = page.fetchedAt
            stale = page.stale
            failed = false
        } catch {
            guard !Task.isCancelled else { return }
            failed = true
        }
        loading = false
    }
}
