import Foundation

public struct SessionListing: Equatable, Decodable, Identifiable, Sendable {
    public let ID, Host, Agent, Title, Project, Branch, Model, Outcome, Parent: String
    public var Role, Trigger: String?
    public var Speed: String?
    public var Persistent: Bool?
    public var Cwd, RepoRoot: String?
    public var OriginHints, MatchedPrefixes, MatchedMessages: [String]?
    public let Subagent: Bool
    public let Hidden: Bool?
    public var HiddenByUsage, HiddenByPath: Bool?
    public let Started, Updated: Int64
    public let Days: [UsageDay]
    public let Context: [String:Int64]?
    public let Turns: Int?
    public var id: String { self.ID }
}

public struct UsageDay: Equatable, Decodable, Sendable {
    public let Date: String
    public let Events: Int64
    public let Tokens, Cache, Input, Output, CacheWrite, Reasoning: Int64?
    public let Categories, Tools, Skills, Commands: [String:Int64]?
}

public struct SessionUsage: Codable, Identifiable, Sendable {
    public let ID, Model, Provider, Date: String
    public let RecordID: String?
    public let TS: Int64
    public let Input, Output, CacheRead, CacheWrite, Reasoning, Total: Int64?
    public let UncachedInput, PlainOutput: Int64?
    public var Speed: String?
    public var EstimatedMultiplier: Double?
    public var id: String { self.ID }
}

public struct SessionWindowUsage: Equatable, Decodable, Sendable {
    public let tokens: Int64?
    public let costUSD: Double?
    public let events: Int64

    enum CodingKeys: String, CodingKey {
        case tokens
        case costUSD = "cost_usd"
        case events
    }

    public init(tokens: Int64? = nil, costUSD: Double? = nil, events: Int64 = 0) {
        self.tokens = tokens
        self.costUSD = costUSD
        self.events = events
    }
}

public enum ProjectUsageWindow: String, CaseIterable, Identifiable, Equatable, Sendable {
    case all = "all"
    case hour = "1h"
    case today = "1d"
    case week = "7d"
    case month = "30d"

    public var id: String { rawValue }
    public var title: String {
        switch self {
        case .all: L("全部")
        case .hour: L("近 1 小时")
        case .today: L("今天")
        case .week: L("7 天")
        case .month: L("30 天")
        }
    }
}

public enum ProjectSortOrder: String, CaseIterable, Identifiable, Equatable, Sendable {
    case recent
    case tokens
    case cost

    public var id: String { rawValue }
    public var title: String {
        switch self {
        case .recent: L("最近更新")
        case .tokens: L("Token 用量")
        case .cost: L("估算费用")
        }
    }
}

extension UnixSocketClient {
    public func sessionLibrary(visibility: SessionVisibility = .read()) async throws -> [SessionListing] {
        try await get([SessionListing].self, path: visibility.applying(to: "/v1/sessions"))
    }

    public func sessionWindowUsage(window: ProjectUsageWindow) async throws -> [String: SessionWindowUsage] {
        try await get([String: SessionWindowUsage].self, path: "/v1/sessions/usage?window=\(window.rawValue)")
    }

    public func usageEvents(id: String) async throws -> [SessionUsage] {
        let key = id.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? id
        return try await get([SessionUsage].self, path: "/v1/sessions/\(key)/analysis")
    }
}

// Mirrors the original context projection: each user message closes an
// observable prompt prefix. No inference about the provider's private context.
public struct ContextProjection: Sendable {
    public struct Turn: Identifiable, Sendable {
        public let id: Int
        public let tokens: Int64
        public let categories: [String: Int64]
    }
    public let turns: [Turn]
    public let tools: [String: Int]
    public let failed: Int
    public let files: Set<String>

    public static func category(_ record: SessionRecord) -> String? {
        switch record.Kind {
        case "system", "developer": return L("系统指令")
        case "context", "request": return L("注入上下文")
        case "tool_call", "reasoning": return L("助手")
        case "tool_result": return L("工具返回")
        case "message": return record.Role == "user" ? L("用户") : L("助手")
        case "skill": return L("技能")
        default: return nil
        }
    }

    public static func estimate(_ record: SessionRecord) -> Int64 {
        Int64((record.Content.utf8.count + 3) / 4)
    }

    public init(_ records: [SessionRecord]) {
        var turns = [Turn]()
        var categories = [String: Int64]()
        var tools = [String: Int]()
        var files = Set<String>()
        var failed = 0
        var total: Int64 = 0
        for (index, record) in records.enumerated() {
            if record.Kind == "tool_call" { tools[record.ToolName.isEmpty ? L("其他工具") : record.ToolName, default: 0] += 1 }
            if !record.FilePath.isEmpty { files.insert(record.FilePath) }
            if record.IsError { failed += 1 }
            guard let category = Self.category(record) else { continue }
            let count = Self.estimate(record)
            total += count
            categories[category, default: 0] += count
            if record.Kind == "message" && record.Role == "user" { turns.append(Turn(id: index, tokens: total, categories: categories)) }
        }
        self.turns = turns
        self.tools = tools
        self.files = files
        self.failed = failed
    }
}

public struct SessionRanking {
    public struct Row: Identifiable {
        public let id: String
        public let amount: Int64?
    }

    public let rows: [Row]
    public let total: Int64?

    public init(usage: [SessionUsage]) {
        let models = Dictionary(grouping: usage, by: \.Model)
        self.init(rows: models.map { name, events in
            let known = events.compactMap(\.Total)
            return Row(id: name, amount: known.isEmpty ? nil : known.reduce(0, +))
        })
    }

    public init(tools: [String: Int]) {
        self.init(rows: tools.map { Row(id: $0.key, amount: Int64($0.value)) })
    }

    private init(rows: [Row]) {
        self.rows = rows.sorted {
            if $0.amount == $1.amount { return $0.id < $1.id }
            return ($0.amount ?? -1) > ($1.amount ?? -1)
        }
        let known = rows.compactMap(\.amount)
        total = known.isEmpty ? nil : known.reduce(0, +)
    }
}
