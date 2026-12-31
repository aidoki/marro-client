import Charts
import SwiftUI
import MarroCoreKit

struct UsageTrendChart: View {
    let trend: UsageTrend
    let rangeNote: String?
    let metric: StatusMetric
    @State private var selection: String?

    private var points: [UsageTrend.Point] { trend.points }
    private var title: String { trend.isHourly ? L("分时趋势") : L("每日趋势") }
    private var axis: String { trend.isHourly ? L("小时") : L("日期") }
    private var unit: String { metric == .cost ? "USD" : "Token" }

    private func value(_ point: UsageTrend.Point) -> String {
        if metric == .cost { return point.costUSD == nil ? L("费用未知") : MarroFormat.usd(point.costUSD) }
        return point.tokens.map { $0.formatted() + " Token" } ?? L("Token 用量未知")
    }

    private func detail(_ point: UsageTrend.Point) -> String {
        if trend.isHourly { return value(point) + " · " + L("%@ 条用量", point.count) }
        return L("%@ · %@ 次会话", value(point), point.count)
    }

    var body: some View {
        let ticks = trend.ticks
        let peak = trend.peak(metric)
        let selected = points.first { $0.id == selection }
        let readout = selected.map { $0.interval + " · " + detail($0) }
        let ceiling = max(peak?.value(for: metric) ?? 0, metric == .cost ? 0.01 : 1)
        // Keep the true scale and mark positive values below one point in the plot.
        let low = ceiling / 100
        let needsKey = points.contains { ($0.value(for: metric) ?? 0) < low }
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Text(title).font(.headline)
                if let rangeNote { Text(rangeNote).foregroundStyle(.secondary) }
                if !trend.isHourly { WeekendLegend() }
                Spacer(minLength: 0)
                if let readout {
                    Text(readout).monospacedDigit().multilineTextAlignment(.trailing)
                } else if let peak {
                    let amount = metric == .cost ? MarroFormat.usd(peak.costUSD) : MarroFormat.tokens(peak.tokens) + " Token"
                    let label = trend.isHourly ? peak.interval : String(peak.id.suffix(5))
                    Text(L("峰值：%@", "\(label) · \(amount)")).monospacedDigit()
                }
            }
            .font(.callout)
            Chart(points) { point in
                if point.isWeekend {
                    RectangleMark(x: .value(axis, point.id),
                                  yStart: .value(unit, 0.0), yEnd: .value(unit, ceiling), width: .ratio(1))
                        .foregroundStyle(WeekendLegend.tint)
                        .accessibilityHidden(true)
                }
                if let number = point.value(for: metric) {
                    BarMark(x: .value(axis, point.id), y: .value(unit, number),
                            width: points.count == 1 ? .fixed(48) : .ratio(0.75))
                        .foregroundStyle(Color.accentColor)
                        .accessibilityLabel(point.interval)
                        .accessibilityValue(detail(point))
                    if number == 0 {
                        PointMark(x: .value(axis, point.id), y: .value(unit, 0.0))
                            .symbolSize(14).accessibilityHidden(true)
                    } else if number < low {
                        PointMark(x: .value(axis, point.id), y: .value(unit, number))
                            .symbol {
                                Rectangle().fill(Color.accentColor)
                                    .frame(width: min(8, 320 / CGFloat(points.count)), height: 2)
                                    .offset(y: -1)
                            }
                            .accessibilityHidden(true)
                    }
                }
                if point.id == selection {
                    RuleMark(x: .value(axis, point.id))
                        .foregroundStyle(.primary).accessibilityHidden(true)
                }
            }
            .chartXScale(domain: points.map(\.id))
            .chartYScale(domain: 0...ceiling)
            .chartXAxis {
                AxisMarks(values: ticks) { tick in
                    // Charts may enumerate every category even with explicit axis values.
                    if let key = tick.as(String.self), ticks.contains(key) {
                        AxisValueLabel { Text(trend.isHourly ? key : String(key.suffix(5))) }
                    }
                }
            }
            .chartYAxis {
                AxisMarks(position: .leading, values: .automatic(desiredCount: 3)) { tick in
                    if let n = tick.as(Double.self), metric == .cost || n.rounded() == n {
                        AxisGridLine()
                        AxisValueLabel { Text(metric == .cost ? MarroFormat.usd(n) : MarroFormat.tokens(Int64(n))) }
                    }
                }
            }
            .chartXSelection(value: $selection)
            .frame(height: 124)
            .chartNavigation(move)
            .onKeyPress(.escape) {
                guard selection != nil else { return .ignored }
                selection = nil
                return .handled
            }
            .accessibilityLabel(title)
            .accessibilityValue(readout ?? peak.map { L("峰值：%@", $0.interval + " · " + value($0)) } ?? L("无用量记录"))
            .accessibilityHint(trend.isHourly ? L("使用左右方向键逐小时查看，按 Esc 返回峰值。")
                                             : L("使用左右方向键逐日查看，按 Esc 返回峰值。"))
            if needsKey {
                Text(L("短线表示微量，圆点表示零，空白表示无读数。")).font(.caption).foregroundStyle(.secondary)
            }
        }
        .padding(14)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
    }

    private func move(_ delta: Int) {
        guard !points.isEmpty else { return }
        let current = points.firstIndex { $0.id == selection } ?? (delta > 0 ? -1 : points.count)
        selection = points[min(points.count - 1, max(0, current + delta))].id
    }
}

extension View {
    func chartNavigation(_ move: @escaping (Int) -> Void) -> some View {
        focusable()
            .onKeyPress(.leftArrow) { move(-1); return .handled }
            .onKeyPress(.rightArrow) { move(1); return .handled }
            .accessibilityAdjustableAction { direction in
                switch direction {
                case .increment: move(1)
                case .decrement: move(-1)
                @unknown default: break
                }
            }
    }
}
