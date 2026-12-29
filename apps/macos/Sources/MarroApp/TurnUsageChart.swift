import Charts
import SwiftUI
import MarroCoreKit

struct TurnUsageChart: View {
    let usage: [SessionUsage]
    let records: [SessionRecord]
    let turns: [ContextProjection.Turn]
    let jump: (SessionRecord) -> Void

    var body: some View {
        TurnBars(projection: TurnUsageProjection(usage: usage, records: records, turns: turns)) {
            jump(records[$0])
        }
    }
}

private struct TurnBars: View {
    let projection: TurnUsageProjection
    let reveal: (Int) -> Void
    @State private var page = 0
    @State private var selection: Int?
    private let pageSize = 30

    private func summary(_ bucket: TurnUsageProjection.Bucket) -> String {
        guard bucket.count > 0 else { return L("无用量记录") }
        let known = bucket.tokens.map { $0.formatted() + " Token" } ?? ""
        let unknown = bucket.unknown > 0 ? L("%@ 条总量未知", bucket.unknown) : ""
        return [known, unknown].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    var body: some View {
        let all = projection.buckets
        let end = max(0, all.count - page * pageSize)
        let start = max(0, end - pageSize)
        let visible = all[start..<end]
        VStack(alignment: .leading, spacing: 8) {
            if !visible.isEmpty {
                let selected = min(end, max(start + 1, selection ?? end))
                let bucket = all[selected - 1]
                HStack {
                    Text(L("每轮 Token 用量")).font(.headline)
                    Spacer()
                    if all.count > pageSize {
                        Text("\(start + 1)–\(end) / \(all.count)").monospacedDigit()
                        Button(L("较早")) { page += 1; selection = nil }.disabled(start == 0)
                        Button(L("较晚")) { page -= 1; selection = nil }.disabled(page == 0)
                    }
                }
                Chart(visible) { item in
                    BarMark(x: .value(L("轮次"), item.id), y: .value("Token", item.tokens ?? 0))
                        .foregroundStyle(Color.accentColor)
                        .opacity(item.id == selected ? 1 : 0.55)
                        .accessibilityValue(summary(item))
                }
                .chartXScale(domain: Double(start) + 0.5 ... Double(end) + 0.5)
                .chartXAxis {
                    AxisMarks(values: Array(stride(from: start + 1, through: end, by: max(1, (visible.count + 9) / 10)))) {
                        AxisTick()
                        AxisValueLabel()
                    }
                }
                .chartYAxis {
                    AxisMarks(values: .automatic(desiredCount: 4)) { value in
                        if value.as(Int.self) != nil {
                            AxisGridLine()
                            AxisValueLabel()
                        }
                    }
                }
                .chartGesture { proxy in
                    SpatialTapGesture().onEnded { tap in
                        if let x = proxy.value(atX: tap.location.x, as: Double.self) {
                            selection = Int(x.rounded())
                        }
                    }
                }
                .frame(height: 135)
                .chartNavigation { delta in
                    selection = min(end, max(start + 1, selected + delta))
                }
                .accessibilityLabel(L("每轮 Token 用量"))
                .accessibilityValue(L("第 %@ 轮 · ", selected) + summary(bucket))
                .accessibilityHint(L("使用左右方向键逐轮查看。"))
                HStack {
                    Text(L("第 %@ 轮 · ", selected) + summary(bucket)).monospacedDigit()
                    Spacer()
                    Button(L("查看该轮轨迹")) { reveal(bucket.recordIndex) }
                }
            }
            if projection.unmatched.count > 0 {
                Text(L("未归属 %@ 条 · ", projection.unmatched.count) + summary(projection.unmatched))
                    .foregroundStyle(.secondary)
            }
        }
    }
}
