import Foundation

/// Kept separate from style so existing icon and rolling-window preferences survive a metric switch.
public enum StatusMetric: String, Codable, Sendable {
    case tokens, cost

    public func value(snapshot: MenuBarSnapshot, hourly: Bool, live: Bool = false) -> String {
        switch self {
        case .tokens:
            let n = (hourly ? snapshot.hourTokens : snapshot.todayTokens) ?? 0
            return live || n >= 1_000_000_000_000 ? Self.liveTokens(n) : MarroFormat.tokens(n)
        case .cost:
            let usd = hourly ? snapshot.hourCostUSD : snapshot.todayCostUSD
            return live || (usd ?? 0) >= 10_000 ? Self.liveCost(usd) : MarroFormat.usd(usd)
        }
    }

    public func example(hourly: Bool, live: Bool = false) -> String {
        switch self {
        case .tokens:
            let n: Int64 = hourly ? 128_000 : 4_620_000
            return live ? Self.liveTokens(n) : MarroFormat.tokens(n)
        case .cost:
            let usd = hourly ? 0.42 : 16.80
            return live ? Self.liveCost(usd) : MarroFormat.usd(usd)
        }
    }

    static func liveTokens(_ tokens: Int64) -> String {
        switch tokens {
        case 1_000_000_000_000_000_000...: return "\(tokens / 1_000_000_000_000_000_000)E"
        case 1_000_000_000_000_000...: return "\(tokens / 1_000_000_000_000_000)P"
        case 1_000_000_000_000...: return "\(tokens / 1_000_000_000_000)T"
        case 1_000_000_000...: return "\(tokens / 1_000_000_000)B"
        case 1_000_000...: return "\(tokens / 1_000_000)M"
        case 1_000...: return "\(tokens / 1_000)K"
        default: return String(tokens)
        }
    }

    static func liveCost(_ amount: Double?) -> String {
        guard let amount else { return "—" }
        guard amount >= 10_000 else { return String(format: "$%.2f", amount) }
        var scaled = amount
        for unit in ["K", "M", "B", "T", "P", "E"] {
            scaled /= 1_000
            if scaled < 999.995 { return String(format: "$%.2f", scaled) + unit }
        }
        return String(format: "$%.2e", amount)
    }
}

/// One unit is 1K tokens or one cent. Only the displayed units expire.
/// Keep the remainder across expirations, but never across days or counter resets.
public struct LiveIncrement {
    public static let lifetime: TimeInterval = 10
    private var remainder: Double = 0
    private var units: Int64 = 0
    private var metric: StatusMetric?
    public private(set) var lastIncrease: TimeInterval?

    public init() {}

    // Daily totals include remote syncs without subtracting usage that rolls out of the hour.
    public mutating func update(metric: StatusMetric, from old: MenuBarSnapshot, to new: MenuBarSnapshot, at now: TimeInterval) {
        guard new.generatedAt > old.generatedAt else { return }
        if self.metric != metric {
            self = Self()
            self.metric = metric
        }
        guard old.generatedAt > 0, new.todayDate == old.todayDate,
              let tokens = new.todayTokens, tokens >= (old.todayTokens ?? 0) else {
            self = Self()
            return
        }
        let growth = tokens - (old.todayTokens ?? 0)
        switch metric {
        case .tokens:
            remainder += Double(growth) / 1000
        case .cost:
            guard let cost = new.todayCostUSD, old.todayCostUSD != nil || (old.todayTokens ?? 0) == 0,
                  cost >= (old.todayCostUSD ?? 0) else {
                self = Self()
                return
            }
            guard growth > 0 else { return }
            remainder += (cost - (old.todayCostUSD ?? 0)) * 100
        }
        // Dollar amounts arrive as floating-point values. Account for rounding
        // at an exact cent boundary without rounding sub-cent growth up.
        let whole = floor(remainder + 1e-9)
        guard whole >= 1, let added = Int64(exactly: whole) else { return }
        remainder = max(0, remainder - whole)
        if now - (lastIncrease ?? -.infinity) >= Self.lifetime {
            units = 0
        }
        units += added
        lastIncrease = now
    }

    public struct Display {
        public let text: String
    }

    public func display(at now: TimeInterval) -> Display? {
        guard let lastIncrease, let metric else { return nil }
        let age = now - lastIncrease
        guard age < Self.lifetime else { return nil }
        let amount = metric == .tokens ? StatusMetric.liveTokens(units * 1000) : StatusMetric.liveCost(Double(units) / 100)
        return Display(text: "+" + amount)
    }
}
