import Charts
import SwiftUI
import MarroCoreKit

struct DailyUsageChart: View {
    let report: UsageReport
    let metric: StatusMetric
    @State private var selection: String?

    private var daily: [DailyPoint] { report.daily ?? [] }
    private var unit: String { metric == .cost ? "USD" : "Token" }

    private func value(_ point: DailyPoint) -> String {
        if metric == .cost { return point.costUSD == nil ? L("费用未知") : MarroFormat.usd(point.costUSD) }
        return point.tokens.map { $0.formatted() + " Token" } ?? L("Token 用量未知")
    }

    private var ticks: [String] {
        let step = daily.count <= 7 ? 1 : (daily.count + 5) / 6
        return stride(from: step / 2, to: daily.count, by: step).map { daily[$0].date }
    }

    var body: some View {
        let peak = report.dailyPeak(metric)
        let selected = daily.first { $0.date == selection }
        let ceiling = max(peak?.value(for: metric) ?? 0, metric == .cost ? 0.01 : 1)
        // Keep the true scale and mark positive values below one point in the plot.
        let low = ceiling / 100
        let needsKey = daily.contains { ($0.value(for: metric) ?? 0) < low }
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Text(L("每日趋势")).font(.headline)
                if let note = report.dailyRangeNote { Text(note).foregroundStyle(.secondary) }
                WeekendLegend()
                Spacer(minLength: 0)
                if let selected {
                    Text(L("%@ · %@ · %@ 次会话", selected.date, value(selected), selected.sessions))
                        .monospacedDigit().multilineTextAlignment(.trailing)
                } else if let peak {
                    let amount = metric == .cost ? MarroFormat.usd(peak.costUSD) : MarroFormat.tokens(peak.tokens) + " Token"
                    Text(L("峰值：%@", "\(peak.date.suffix(5)) · \(amount)")).monospacedDigit()
                }
            }
            .font(.callout)
            Chart(daily) { point in
                if point.isWeekend {
                    RectangleMark(x: .value(L("日期"), point.date),
                                  yStart: .value(unit, 0.0), yEnd: .value(unit, ceiling), width: .ratio(1))
                        .foregroundStyle(WeekendLegend.tint)
                        .accessibilityHidden(true)
                }
                if let number = point.value(for: metric) {
                    BarMark(x: .value(L("日期"), point.date), y: .value(unit, number), width: .ratio(0.75))
                        .foregroundStyle(Color.accentColor)
                        .accessibilityLabel(point.date)
                        .accessibilityValue(L("%@ · %@ 次会话", value(point), point.sessions))
                    if number == 0 {
                        PointMark(x: .value(L("日期"), point.date), y: .value(unit, 0.0))
                            .symbolSize(14).accessibilityHidden(true)
                    } else if number < low {
                        PointMark(x: .value(L("日期"), point.date), y: .value(unit, number))
                            .symbol {
                                Rectangle().fill(Color.accentColor)
                                    .frame(width: min(8, 320 / CGFloat(daily.count)), height: 2)
                                    .offset(y: -1)
                            }
                            .accessibilityHidden(true)
                    }
                }
                if point.date == selection {
                    RuleMark(x: .value(L("日期"), point.date))
                        .foregroundStyle(.primary).accessibilityHidden(true)
                }
            }
            .chartXScale(domain: daily.map(\.date))
            .chartYScale(domain: 0...ceiling)
            .chartXAxis {
                AxisMarks(values: ticks) { tick in
                    AxisValueLabel {
                        if let date = tick.as(String.self) { Text(String(date.suffix(5))) }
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
            .accessibilityLabel(L("每日趋势"))
            .accessibilityValue(selected.map { L("%@ · %@ · %@ 次会话", $0.date, value($0), $0.sessions) }
                ?? peak.map { L("峰值：%@", $0.date + " · " + value($0)) } ?? L("无用量记录"))
            .accessibilityHint(L("使用左右方向键逐日查看，按 Esc 返回峰值。"))
            if needsKey {
                Text(L("短线表示微量，圆点表示零，空白表示无读数。")).font(.caption).foregroundStyle(.secondary)
            }
        }
        .padding(14)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
        .onChange(of: report.startDate) { selection = nil }
    }

    private func move(_ delta: Int) {
        guard !daily.isEmpty else { return }
        let current = daily.firstIndex { $0.date == selection } ?? (delta > 0 ? -1 : daily.count)
        selection = daily[min(daily.count - 1, max(0, current + delta))].date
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
