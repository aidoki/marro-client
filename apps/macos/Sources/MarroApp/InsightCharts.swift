import SwiftUI
import Charts
import MarroCoreKit

// Preserve the category order and palette from OverviewStatistics.
struct InsightPart: Identifiable {
    let id: String
    let name: String
    let color: Color
    init(_ id: String, _ name: String, _ color: Color) {
        self.id = id; self.name = name; self.color = color
    }
    static let categories = [
        Self("system", L("系统提示词"), Color(red: 0.41, green: 0.36, blue: 1)),
        Self("tools", L("工具定义"), .orange),
        Self("user", L("用户消息"), .green),
        Self("inject", L("注入内容"), .purple),
        Self("skill", L("技能注入"), Color(red: 1, green: 0.44, blue: 0)),
        Self("tool", L("工具调用"), .teal),
        Self("reasoning", L("模型思考"), .indigo),
        Self("assistant", L("模型回复"), .pink)
    ]
    static let context = categories.filter { $0.id != "reasoning" }.map { item in
        switch item.id {
        case "tool": return Self(item.id, L("工具返回"), item.color)
        case "assistant": return Self(item.id, L("助手"), item.color)
        default: return item
        }
    }
    static let usage = [
        Self("input",L("未缓存输入"),.blue), Self("cache",L("缓存读取"),.teal),
        Self("write",L("缓存写入"),.orange), Self("output",L("输出正文"),.purple),
        Self("reasoning",L("推理"),.indigo), Self("unknown",L("未细分"),.gray)
    ]
}

struct InsightRing: View {
    let counts: [String:Int64]
    let estimated: Bool
    @State private var hover: String?
    private var parts: [InsightPart] {
        estimated ? InsightPart.categories : InsightPart.usage.filter { $0.id != "unknown" || counts[$0.id] != nil }
    }

    var body: some View {
        let total = counts.values.reduce(0,+)
        HStack(spacing: 16) {
            ZStack {
                if total > 0 {
                    Chart(parts) { item in
                        if let n = counts[item.id], n > 0 {
                            SectorMark(angle: .value(item.name, n), innerRadius: .ratio(0.72), angularInset: 0.8)
                                .cornerRadius(2).foregroundStyle(item.color)
                                .opacity(hover == nil || hover == item.id ? 1 : 0.26)
                        }
                    }.chartLegend(.hidden)
                } else {
                    Circle().strokeBorder(.quaternary, lineWidth: 12)
                }
                VStack(spacing: 2) {
                    Text(counts.isEmpty ? "—" : MarroFormat.tokens(hover.flatMap { counts[$0] } ?? total))
                        .font(.title3.bold()).monospacedDigit()
                    Text(parts.first { $0.id == hover }?.name ?? (estimated ? L("估算总量") : L("分项合计")))
                        .font(.caption).foregroundStyle(.secondary)
                }
            }.aspectRatio(1,contentMode:.fit).frame(minWidth: 108, maxWidth: 158)
            VStack(spacing: 6) {
                ForEach(parts) { item in
                    let n = counts[item.id]
                    HStack(spacing: 5) {
                        Circle().fill(item.color).frame(width: 7,height: 7)
                        Text(item.name)
                        Spacer(minLength: 3)
                        if let n, total > 0 {
                            let pct = Double(n) / Double(total)
                            Text(pct > 0 && pct < 0.001 ? "<0.1%" : pct.formatted(.percent.precision(.fractionLength(1))))
                                .foregroundStyle(.secondary)
                        }
                        Text(MarroFormat.tokens(n)).frame(minWidth: 52, alignment: .trailing)
                    }.font(.caption).monospacedDigit().lineLimit(1)
                        .contentShape(Rectangle())
                        .onHover { hover = $0 && (n ?? 0) > 0 ? item.id : nil }
                        .help(n.map { $0.formatted() + " Token" } ?? L("未记录"))
                }
            }.frame(minWidth: 158)
        }.frame(maxWidth: .infinity)
    }
}

struct ContextStrip: View {
    let values: [String:Int64]
    var body: some View {
        let total = values.values.reduce(0,+)
        GeometryReader { proxy in
            HStack(spacing: 0) {
                ForEach(InsightPart.context) { item in
                    if let n = values[item.id], n > 0 {
                        Rectangle().fill(item.color)
                            .frame(width: proxy.size.width * CGFloat(n) / CGFloat(max(1,total)))
                            .help(L("%@ · 约 %@ Token", item.name, n.formatted()))
                    }
                }
            }
        }.background(.quaternary).clipShape(Capsule())
    }
}

struct InsightRankings: View {
    let summary: InsightSummary
    @Binding var rank: String
    @Binding var expanded: Bool
    private var counts: [String:Int64] {
        switch rank {
        case "command": return summary.commands
        case "skill": return summary.skills
        case "project": return summary.projects
        default: return summary.tools
        }
    }
    var body: some View {
        let entries = counts.sorted { $0.value != $1.value ? $0.value > $1.value : $0.key < $1.key }
        let unit = rank == "project" ? "Token" : L("次")
        VStack(alignment: .leading, spacing: 7) {
            Picker(L("排行"), selection: $rank) {
                Text(L("工具调用")).tag("tool")
                Text(L("命令")).tag("command")
                Text(L("技能")).tag("skill")
                Text(L("项目")).tag("project")
            }.labelsHidden().pickerStyle(.segmented).onChange(of: rank) { expanded = false }
            HStack {
                Text(L("%@ 种 · 合计 %@ %@", entries.count, counts.values.reduce(0,+).formatted(), unit))
                Spacer()
                if entries.count > 5 {
                    Button(expanded ? L("收起") : L("查看全部")) { expanded.toggle() }.buttonStyle(.link)
                }
            }.foregroundStyle(.secondary).font(.caption)
            if let first = entries.first {
                ForEach(Array(entries.prefix(expanded ? entries.count : 5).enumerated()),id: \.element.key) { index, entry in
                    VStack(alignment: .leading,spacing: 3) {
                        HStack {
                            Text(entry.key).lineLimit(1).truncationMode(.middle).help(entry.key)
                            Spacer()
                            Text(rank == "project" ? MarroFormat.tokens(entry.value) : entry.value.formatted())
                                .monospacedDigit()
                        }.font(.callout)
                        Chart {
                            BarMark(x: .value(L("次数或 Token"),entry.value))
                                .foregroundStyle([Color.orange,.purple,.green,.blue,.teal,.indigo][index % 6])
                                .cornerRadius(2)
                        }.chartXScale(domain: 0...max(1,first.value))
                            .chartXAxis(.hidden).chartYAxis(.hidden).frame(height:6)
                    }
                }
            } else {
                Text(L("没有可识别的%@记录", ["tool":L("工具"),"project":L("项目"),"skill":L("技能"),"command":L("命令")][rank] ?? rank)).foregroundStyle(.secondary)
                    .frame(maxWidth:.infinity, minHeight:100)
            }
            if rank == "command" || rank == "skill" {
                Text(L("仅统计能从已记录参数中识别的名称。")).font(.caption).foregroundStyle(.secondary)
            }
            Spacer(minLength: 0)
        }
    }
}

struct InsightCalendar: View {
    let activity: [InsightSummary.Activity]
    @Binding var day: String?
    @State private var hovered: String?

    private func toggle(_ date: String) { day = day == date ? nil : date }

    var body: some View {
        let peak = max(1,activity.map(\.events).max() ?? 0)
        let trend = Array(activity.suffix(7))
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(L("活动热力图")).font(.headline)
                Text(L("近 56 天 · UTC")).font(.caption).foregroundStyle(.secondary)
                Spacer()
                if day != nil { Button(L("清除日期")) { day = nil }.buttonStyle(.link) }
            }
            HStack(alignment: .top, spacing: 16) {
                VStack(spacing: 4) {
                    Grid(horizontalSpacing: 1, verticalSpacing: 1) {
                        ForEach(0..<7, id: \.self) { row in
                            GridRow {
                                ForEach(0..<8,id: \.self) { column in
                                    cell(activity[column*7+row], peak: peak)
                                }
                            }
                        }
                    }
                    HStack {
                        Text(activity.first?.id.suffix(5) ?? "")
                        Spacer()
                        Text(activity.last?.id.suffix(5) ?? "")
                    }.font(.caption2).foregroundStyle(.secondary).frame(width: 167)
                }
                VStack(alignment: .leading,spacing: 6) {
                    Text(L("近 7 天 Token")).font(.callout.weight(.medium))
                    Chart(trend) { point in
                        BarMark(x: .value(L("日期"), point.id), y: .value("Token", point.tokens ?? 0))
                            .foregroundStyle(Color.accentColor)
                            .opacity(day == nil || day == point.id ? 1 : 0.35)
                            .cornerRadius(3)
                    }
                    .chartXAxis {
                        AxisMarks(values: trend.map(\.id)) { value in
                            AxisValueLabel { Text(value.as(String.self)?.suffix(2) ?? "") }
                        }
                    }
                    .chartYAxis(.hidden)
                    .chartOverlay { proxy in
                        GeometryReader { geometry in
                            if let frame = proxy.plotFrame {
                                let bounds = geometry[frame]
                                Rectangle().fill(.clear).contentShape(Rectangle())
                                    .onContinuousHover { phase in
                                        if case .active(let p) = phase, bounds.contains(p) {
                                            hovered = proxy.value(atX:p.x - bounds.minX, as:String.self)
                                        } else { hovered = nil }
                                    }
                                    .onTapGesture { p in
                                        if let id = proxy.value(atX:p.x - bounds.minX, as:String.self) { toggle(id) }
                                    }
                            }
                        }
                    }
                    .frame(height: 117)
                }
            }
            if let point = activity.first(where: { $0.id == (hovered ?? day) }) {
                Text(L("%@ · %@ 条用量 · %@ Token", point.id, point.events, MarroFormat.tokens(point.tokens)))
                    .monospacedDigit().font(.caption)
            } else {
                HStack(spacing: 4) {
                    Text(L("少"))
                    ForEach(0...4,id: \.self) { i in
                        RoundedRectangle(cornerRadius: 2).fill(shade(i)).frame(width: 11,height: 11)
                    }
                    Text(L("多"))
                    Spacer()
                    Text(L("按用量记录数着色，点选日期筛选"))
                }.font(.caption2).foregroundStyle(.secondary)
            }
        }
    }

    private func shade(_ level: Int) -> Color {
        level == 0 ? .secondary.opacity(0.12) : .accentColor.opacity(Double(level)/4)
    }

    private func cell(_ item: InsightSummary.Activity, peak: Int64) -> some View {
        let level = Int(ceil(Double(item.events)*4/Double(peak)))
        let label = L("%@ · %@ 条用量 · %@ Token", item.id, item.events, MarroFormat.tokens(item.tokens))
        return Button { toggle(item.id) } label: {
            RoundedRectangle(cornerRadius: 3)
                .fill(shade(level)).frame(width:17,height:17)
                .overlay {
                    if item.id == day || item.id == hovered {
                        RoundedRectangle(cornerRadius: 4).stroke(Color.primary,lineWidth: 1.5).padding(-1)
                    }
                }
                .frame(width: 20, height: 20)
                .contentShape(Rectangle())
        }.buttonStyle(.plain).accessibilityLabel(label).help(label)
            .accessibilityAddTraits(item.id == day ? .isSelected : [])
            .onHover { hovered = $0 ? item.id : nil }
    }
}
