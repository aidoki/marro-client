import Foundation

extension UnixSocketClient {
    public func sessionInsights(visibility: SessionVisibility = .read()) async throws -> [SessionListing] {
        let reader = UnixSocketClient(socketPath: socketPath, timeoutSeconds: 60)
        return try await reader.get([SessionListing].self, path: visibility.applying(to: "/v1/insights"))
    }
}

public struct InsightFilter: Hashable, Sendable {
    public enum Sort: String, CaseIterable, Sendable {
        case recent = "最近活动", tokens = "已记录 Token", context = "最新上下文"
    }
    public var host = ""
    public var excludedAgents = Set<String>()
    public var query = ""
    public var days = 30
    public var day: String?
    public var order = Sort.recent
    public init() {}
}

public struct InsightSummary: Sendable {
    public struct Activity: Identifiable, Sendable {
        public let id: String
        public var tokens: Int64?
        public var events: Int64 = 0
    }

    public struct Session: Identifiable, Sendable {
        public let row: SessionListing
        public let tokens, context: Int64?
        public var id: String { row.ID }
    }

    public private(set) var sessions = [Session]()
    public private(set) var activity = [Activity]()
    public private(set) var tokens: Int64?
    public private(set) var events: Int64 = 0
    public private(set) var known = 0
    public private(set) var contexts = 0
    public private(set) var undated: Int64 = 0
    public private(set) var categories = [String:Int64]()
    public private(set) var recorded = [String:Int64]()
    public private(set) var context = [String:Int64]()
    public private(set) var tools = [String:Int64]()
    public private(set) var skills = [String:Int64]()
    public private(set) var commands = [String:Int64]()
    public private(set) var projects = [String:Int64]()

    public init(rows: [SessionListing], filter: InsightFilter, now: Date = Date()) {
        // The legacy calendar is UTC and always shows eight weeks, even in the 7-day scope.
        let format = DateFormatter()
        format.locale = Locale(identifier: "en_US_POSIX")
        format.timeZone = TimeZone(secondsFromGMT: 0)
        format.dateFormat = "yyyy-MM-dd"
        activity = (0..<56).map { Activity(id: format.string(from: now.addingTimeInterval(Double($0-55)*86400))) }
        let indexes = Dictionary(uniqueKeysWithValues: activity.indices.map { (activity[$0].id, $0) })
        let lower = activity[56 - min(max(1,filter.days),56)].id
        let term = filter.query.trimmingCharacters(in: .whitespacesAndNewlines)
        for row in rows {
            guard filter.host.isEmpty || row.Host == filter.host,
                  !filter.excludedAgents.contains(row.Agent) else { continue }
            if !term.isEmpty && ![row.Title,row.Agent,row.ID,row.Project,row.Model,row.Host,row.Branch]
                .contains(where: { $0.localizedCaseInsensitiveContains(term) }) { continue }

            var sessionTokens: Int64?
            var included = filter.day == nil && !row.Days.contains { !$0.Date.isEmpty }
            for point in row.Days {
                if let index = indexes[point.Date] {
                    activity[index].events += point.Events
                    if let n = point.Tokens { activity[index].tokens = (activity[index].tokens ?? 0) + n }
                }
                if point.Date.isEmpty { undated += point.Events }
                if let day = filter.day {
                    guard point.Date == day else { continue }
                } else if filter.days > 0 && point.Date < lower { continue }
                included = true
                events += point.Events
                if let n = point.Tokens {
                    tokens = (tokens ?? 0) + n
                    sessionTokens = (sessionTokens ?? 0) + n
                }
                for (key,value) in [("input",point.Input), ("cache",point.Cache), ("write",point.CacheWrite),
                                    ("output",point.Output), ("reasoning",point.Reasoning)] {
                    if let value { recorded[key,default:0] += value }
                }
                if let counts = point.Categories { categories.merge(counts, uniquingKeysWith: +) }
                if let counts = point.Tools { tools.merge(counts, uniquingKeysWith: +) }
                if let counts = point.Commands { commands.merge(counts, uniquingKeysWith: +) }
                if let counts = point.Skills { skills.merge(counts, uniquingKeysWith: +) }
            }
            guard included else { continue }
            if let n = sessionTokens {
                known += 1
                let project = row.Project.isEmpty ? L("未记录工作目录") : row.Project
                projects[row.Host + " · " + project, default: 0] += n
            }
            var estimate: Int64?
            if let parts = row.Context, !parts.isEmpty {
                contexts += 1
                context.merge(parts, uniquingKeysWith: +)
                estimate = parts.values.reduce(0,+)
            }
            sessions.append(Session(row: row, tokens: sessionTokens, context: estimate))
        }
        // Keep missing measurements distinct from a recorded zero.
        if let tokens, !recorded.isEmpty {
            let rest = tokens - recorded.values.reduce(0,+)
            if rest > 0 { recorded["unknown"] = rest }
        }
        let key: (Session) -> Int64
        switch filter.order {
        case .recent: key = { $0.row.Updated }
        case .tokens: key = { $0.tokens ?? -1 }
        case .context: key = { $0.context ?? -1 }
        }
        sessions.sort {
            let a = key($0), b = key($1)
            return a == b ? $0.id < $1.id : a > b
        }
    }
}
