import Foundation

public enum MarroFormat {
    /// Formats an optional token count honestly: nil is rendered as "—", never fabricated as 0.
    public static func tokens(_ count: Int64?) -> String {
        guard let count else { return "—" }
        let absVal = Double(abs(count))
        let sign = count < 0 ? "-" : ""
        if absVal >= 1_000_000_000 {
            return String(format: "%@%.2fB", sign, absVal / 1_000_000_000)
        }
        if absVal >= 1_000_000 {
            return String(format: "%@%.2fM", sign, absVal / 1_000_000)
        }
        if absVal >= 1_000 {
            return String(format: "%@%.1fK", sign, absVal / 1_000)
        }
        return "\(count)"
    }

    /// Formats an optional USD cost honestly: nil is rendered as "—", never fabricated as $0.00.
    public static func usd(_ amount: Double?) -> String {
        guard let amount else { return "—" }
        if amount < 0.01 && amount > 0 {
            return String(format: "$%.4f", amount)
        }
        return String(format: "$%.2f", amount)
    }

    public static func relativeTime(fromUnixMs ms: Int64?, now: Date = Date()) -> String {
        guard let ms, ms > 0 else { return L("未同步") }
        let date = Date(timeIntervalSince1970: TimeInterval(ms) / 1000.0)
        let delta = Int(now.timeIntervalSince(date))
        if delta < 10 { return L("刚刚") }
        if delta < 60 { return L("%@秒前", delta) }
        if delta < 3600 { return L("%@分钟前", delta / 60) }
        if delta < 86400 { return L("%@小时前", delta / 3600) }
        return shortTime(fromUnixMs: ms)
    }

    private static let shortFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.timeZone = .autoupdatingCurrent
        formatter.dateFormat = "MM-dd HH:mm"
        return formatter
    }()

    public static func shortTime(fromUnixMs ms: Int64) -> String {
        shortFormatter.string(from: Date(timeIntervalSince1970: TimeInterval(ms) / 1000.0))
    }

    public static func agentDisplayName(_ id: String) -> String {
        switch id.lowercased() {
        case "codex": return "Codex"
        case "claude": return "Claude Code"
        case "agy": return "Antigravity"
        case "opencode": return "OpenCode"
        case "dsh": return "DeepSeek"
        case "pi": return "Pi"
        case "workbuddy": return "WorkBuddy"
        default: return id.hasPrefix("custom-") ? String(id.dropFirst(7)) : id
        }
    }

    public static func statusLabel(_ status: String) -> String {
        switch status {
        case "verified", "test_passed", "passed": return L("测试通过")
        case "test_failed", "failed": return L("测试失败")
        case "test_recovered": return L("首次失败，重试通过")
        case "needs_retest": return L("修改后尚未复验")
        case "uncertain": return L("结果待确认")
        case "proposed": return L("已提出，尚未验证")
        case "attempted": return L("已尝试，尚未验证")
        case "committed": return L("已提交")
        case "deployed": return L("已部署")
        case "done": return L("已完成")
        case "blocked": return L("待处理")
        case "active": return L("进行中")
        case "unverified": return L("待验证")
        default: return status
        }
    }

    public static func briefingKindLabel(_ kind: String) -> String {
        switch kind {
        case "morning": return L("晨报")
        case "daily": return L("日报")
        case "weekly": return L("周报")
        case "summary": return L("总结")
        default: return kind
        }
    }
}

private func usageAmounts(_ tokens: Int64?, _ cost: Double?) -> String {
    let count = tokens.map { $0.formatted() + " Token" } ?? L("Token 用量未知")
    return count + " · " + (cost == nil ? L("费用未知") : MarroFormat.usd(cost))
}

public extension DailyPoint {
    var menuDetail: String {
        L("%@ · %@ · %@ 次会话", date, usageAmounts(tokens, costUSD), sessions)
    }
}

public extension HourlyPoint {
    static func day(_ readings: [Self]) -> [Self] {
        var day = (0..<24).map { Self(hour: $0) }
        for reading in readings where day.indices.contains(reading.hour) {
            day[reading.hour] = reading
        }
        return day
    }

    var timeLabel: String { String(format: "%02d:00", hour) }

    var menuDetail: String {
        [timeLabel, usageAmounts(tokens, costUSD), L("%@ 条用量", events)].joined(separator: " · ")
    }
}
