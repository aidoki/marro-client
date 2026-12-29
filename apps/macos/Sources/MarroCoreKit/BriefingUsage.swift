import Foundation

/// Aggregate for this generation. Input excludes cache reads and writes.
public struct BriefingUsage: Codable, Equatable, Sendable {
    public let calls, tokenCalls, costCalls, estimatedCalls: Int
    public let inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens: Int
    public let costUSD: Double

    enum CodingKeys: String, CodingKey {
        case calls
        case tokenCalls = "token_calls", costCalls = "cost_calls", estimatedCalls = "estimated_calls"
        case inputTokens = "input_tokens", outputTokens = "output_tokens"
        case cacheReadTokens = "cache_read_tokens", cacheWriteTokens = "cache_write_tokens"
        case costUSD = "cost_usd"
    }

    public var summary: String {
        guard calls > 0 else { return L("未调用模型 · 0 Token · $0.00") }
        let total = inputTokens + outputTokens + cacheReadTokens + cacheWriteTokens
        let tokens = tokenCalls == 0 ? L("Token 用量未知") : covered(L("%@ Token", total.formatted()), tokenCalls)
        return [L("模型调用 %@ 次", calls), tokens, costLabel].joined(separator: " · ")
    }

    public var tokenBreakdown: String? {
        guard tokenCalls > 0 else { return nil }
        return [
            L("输入 %@", inputTokens.formatted()), L("输出 %@", outputTokens.formatted()),
            L("缓存读取 %@", cacheReadTokens.formatted()), L("缓存写入 %@", cacheWriteTokens.formatted())
        ].joined(separator: " · ")
    }

    private func covered(_ value: String, _ known: Int) -> String {
        known == calls ? value : L("%@（仅 %@/%@ 次）", value, known, calls)
    }

    private var costLabel: String {
        guard costCalls > 0 else { return L("费用未知") }
        let amount = costUSD > 0 && costUSD < 0.000001
            ? L("不足 $0.000001")
            : "$" + costUSD.formatted(.number.locale(Locale(identifier: "en_US")).precision(.fractionLength(2...6)))
        let value = if estimatedCalls == 0 {
            L("费用 %@", amount)
        } else if estimatedCalls == costCalls {
            L("估算费用 %@", amount)
        } else {
            L("费用 %@（含估算）", amount)
        }
        return covered(value, costCalls)
    }
}
