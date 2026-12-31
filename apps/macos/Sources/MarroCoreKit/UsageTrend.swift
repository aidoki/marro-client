import Foundation

/// The Today dashboard supplies local hours. All history can also span just one day.
public struct UsageTrend: Sendable {
    public struct Point: Identifiable, Sendable {
        public let id: String
        public let interval: String
        public let tokens: Int64?
        public let costUSD: Double?
        public let count: Int64
        public let isWeekend: Bool

        public func value(for metric: StatusMetric) -> Double? {
            metric == .cost ? costUSD : tokens.map(Double.init)
        }
    }

    public let isHourly: Bool
    public let points: [Point]

    public init(report: UsageReport) {
        isHourly = report.todayHourly != nil
        if let hours = report.todayHourly {
            points = HourlyPoint.day(hours).map { hour in
                let start = hour.timeLabel
                let end = String(format: "%02d:00", hour.hour + 1)
                return Point(id: start, interval: start + "–" + end, tokens: hour.tokens,
                             costUSD: hour.costUSD, count: hour.events, isWeekend: false)
            }
        } else {
            points = (report.daily ?? []).map { day in
                Point(id: day.date, interval: day.date, tokens: day.tokens,
                      costUSD: day.costUSD, count: day.sessions, isWeekend: day.isWeekend)
            }
        }
    }

    public var ticks: [String] {
        if isHourly {
            return stride(from: 0, to: 24, by: 3).map { points[$0].id }
        }
        let step = points.count <= 7 ? 1 : (points.count + 5) / 6
        return stride(from: step / 2, to: points.count, by: step).map { points[$0].id }
    }

    public func peak(_ metric: StatusMetric) -> Point? {
        points.compactMap { point in
            point.value(for: metric).map { (point, $0) }
        }.max { $0.1 < $1.1 }?.0
    }
}
