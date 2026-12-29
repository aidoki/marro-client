import AppKit

// The hourly report can contain 30 days even when only today or one week is visible.
struct ShareActivity {
    struct Day {
        let date: String
        let hours: [Int64]
        var total: Int64 { hours.reduce(0, +) }
    }
    let rows: [Day]
    let peak: Int64
    let peakIndex: Int
    let best: Day
    let crossed: Int?
    let hourRecord: Bool

    init?(usage: ShareUsage) {
        guard let hourly = usage.hourly,
              let end = try? Date.ISO8601FormatStyle().year().month().day().parse(usage.end) else { return nil }
        let format = Date.ISO8601FormatStyle().year().month().day()
        let history = (0..<30).reversed().map { offset -> Day in
            let date = end.addingTimeInterval(-86400 * Double(offset)).formatted(format)
            let values = hourly[date] ?? []
            return Day(date: date, hours: (0..<24).map { $0 < values.count ? values[$0] : 0 })
        }
        let days = Array(history.suffix(max(1, usage.daily.count)))
        rows = days
        let counts = days.flatMap(\.hours)
        let maxHour = counts.max() ?? 0
        peak = maxHour
        let index = counts.firstIndex(of: maxHour) ?? 0
        peakIndex = index
        let priorPeak = history.prefix { $0.date < days[index / 24].date }.flatMap(\.hours).max() ?? 0
        hourRecord = priorPeak > 0 && maxHour > priorPeak
        guard let busiest = days.max(by: { $0.total < $1.total }) else { return nil }
        best = busiest
        let previous = history.prefix { $0.date < busiest.date }.map(\.total).max() ?? 0
        var running: Int64 = 0
        crossed = previous > 0 ? busiest.hours.firstIndex { running += $0; return running > previous } : nil
    }

    func stamp(_ date: String, _ hour: Int) -> String {
        (rows.count == 1 ? "" : String(date.suffix(5)) + " · ") + String(format: "%02d:00–%02d:00", hour, hour + 1)
    }
}

extension ShareCanvas {
    func trend(_ usage: ShareUsage) {
        if let activity = ShareActivity(usage: usage) {
            let single = activity.rows.count == 1
            let i = activity.peakIndex
            let time = activity.stamp(activity.rows[i / 24].date, i % 24)
            let heading = activity.peak == 0 ? label("story.noHours") :
                label(activity.hourRecord ? "story.hourRecord" : "story.hour").replacingOccurrences(of: "{{time}}", with: time)
            text(heading, 0, 0, 736, 30, theme.ink, bold: true)
            if activity.peak > 0 { text(activity.peak.formatted() + " Token", 755, 3, 290, 24, theme.accent, bold: true) }
            for (row, day) in activity.rows.enumerated() {
                if !single { text(String(day.date.suffix(5)), 0, 69 + CGFloat(row) * 24, 66, 17, theme.muted) }
                for (hour, count) in day.hours.enumerated() {
                    let x = CGFloat(single ? (hour % 12) * 87 : 75 + hour * 40)
                    let y = CGFloat(single ? 70 + (hour / 12) * 91 : 70 + row * 24)
                    if single || (row == 0 && hour % 3 == 0) {
                        text(String(format: "%02d", hour), x, y - 23, 40, 17, theme.muted)
                    }
                    let w: CGFloat = single ? 79 : 35, h: CGFloat = single ? 54 : 19
                    let alpha = 0.22 + 0.78 * sqrt(CGFloat(count) / CGFloat(max(1, activity.peak)))
                    box(x, y, w, h, count > 0 ? theme.accent : theme.line, 4, alpha: count > 0 ? alpha : 1)
                    if count > 0 && row * 24 + hour == i {
                        cg.setStrokeColor(NSColor(shareHex: theme.ink).cgColor)
                        cg.stroke(CGRect(x: x, y: y, width: w, height: h), width: 2)
                    }
                }
            }
            text(label("story.map"), 0, 244, 1040, 19, theme.muted)
        } else {
            let maximum = CGFloat(max(1, usage.daily.compactMap { $0 }.max() ?? 0))
            let step = 1040 / CGFloat(max(1, usage.daily.count))
            for (i, value) in usage.daily.enumerated() {
                guard let value else { continue }
                let x = CGFloat(i) * step
                if value == 0 {
                    let dot = min(6, step * 0.8)
                    box(x + max(0, (step * 0.66 - dot) / 2), 210 - dot, dot, dot, theme.accent, dot / 2)
                } else {
                    let h = max(2, 207 * CGFloat(value) / maximum)
                    box(x, 210 - h, step * 0.66, h, theme.accent, min(5, step * 0.2))
                }
            }
            box(0, 212, 1040, 2, theme.line)
            var caption = label("dailyTokens")
            if let range = usage.dailyRangeNote { caption += " · " + range }
            if usage.daily.contains(0) || usage.daily.contains(nil) { caption += " · " + label("dailyMarkers") }
            text(caption, 0, 229, 1040, 23, theme.muted)
        }
    }

    func breakdown(_ usage: ShareUsage) {
        text(label("tokenTypes"), 0, 0, 500, 28, theme.ink, bold: true)
        let total = CGFloat(max(1, usage.composition.reduce(Int64(0)) { $0 + $1.1 }))
        var angle = -CGFloat.pi / 2
        cg.setLineWidth(28)
        cg.setStrokeColor(NSColor(shareHex: theme.line).cgColor)
        cg.strokeEllipse(in: CGRect(x: 21, y: 78, width: 130, height: 130))
        for (i, item) in usage.composition.enumerated() {
            let fraction = CGFloat(item.1) / total
            let color = theme.colors[i % theme.colors.count]
            let next = angle + 2 * .pi * fraction
            if fraction > 0 {
                cg.setStrokeColor(NSColor(shareHex: color).cgColor)
                cg.addArc(center: CGPoint(x: 86, y: 143), radius: 65, startAngle: angle, endAngle: next, clockwise: false)
                cg.strokePath()
            }
            text("\(item.0)  \(Int((fraction * 100).rounded()))%", 200, 54 + CGFloat(i) * 46, 330, 24, color)
            angle = next
        }
        if let activity = ShareActivity(usage: usage) {
            let active = activity.rows.flatMap(\.hours).filter { $0 > 0 }.count
            text(label("story.active"), 555, 0, 485, 28, theme.ink, bold: true)
            text("\(active) / \(activity.rows.count * 24)", 555, 44, 485, 42, theme.accent, bold: true)
            if let hour = activity.crossed {
                let time = activity.stamp(activity.best.date, hour)
                text(label("story.dayRecord").replacingOccurrences(of: "{{time}}", with: time), 555, 104, 485, 23, theme.ink)
            } else if activity.peak > 0 && activity.rows.count > 1 {
                text(label("story.day").replacingOccurrences(of: "{{date}}", with: String(activity.best.date.suffix(5))), 555, 104, 485, 23, theme.ink)
            }
            if !usage.summary.isEmpty {
                text(label("story.focus"), 555, 146, 485, 21, theme.muted)
                let count = max(18, (usage.summary.count + 2) / 3)
                var rest = usage.summary[...]
                for row in 0..<3 where !rest.isEmpty {
                    text(String(rest.prefix(count)), 555, CGFloat(174 + row * 31), 485, 24, theme.accent, bold: true)
                    rest = rest.dropFirst(count)
                }
            } else if activity.peak > 0 {
                let sum = activity.rows.reduce(Int64(0)) { $0 + $1.total }
                text(label("story.peak"), 555, 157, 485, 21, theme.muted)
                text(String(format: "%.1f%%", Double(activity.peak) * 100 / Double(sum)), 555, 192, 485, 34, theme.accent, bold: true)
            }
        } else {
            text(label("shareHeatmap"), 555, 0, 485, 28, theme.ink, bold: true)
            let days = usage.daily.suffix(91)
            let maximum = CGFloat(max(1, days.compactMap { $0 }.max() ?? 0))
            for (i, value) in days.enumerated() {
                let color = value == nil ? theme.panel : value == 0 ? theme.line : theme.accent
                let fraction = CGFloat(value ?? 0) / maximum
                box(CGFloat(555 + (i % 13) * 36), CGFloat(46 + (i / 13) * 27), 29, 21, color, 4,
                    alpha: fraction > 0 ? 0.25 + 0.75 * fraction : 1)
            }
            text(label("shareHeatmapNote"), 555, 236, 485, 19, theme.muted)
        }
    }
}
