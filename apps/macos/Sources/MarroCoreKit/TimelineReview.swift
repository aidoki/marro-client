import Foundation

public struct TimelineReview: Decodable, Equatable, Sendable {
    public let phases: [Phase]?
    public let folded: [Step]?
    public let cli: String
    public let automatic: Bool?
    public let pending, waiting: Int
    public let failed: Bool
    public let unchanged: Bool?
    public let issues: [Issue]?

    public struct Issue: Decodable, Equatable, Sendable {
        public let project, cli, code: String
        public let start, end, at, retryAt: Int64
        public let attempts: Int
        enum CodingKeys: String, CodingKey {
            case project = "Project", cli = "CLI", code = "Code", start = "Start", end = "End"
            case at = "At", retryAt = "RetryAt", attempts = "Attempts"
        }

        public var reason: String {
            switch code {
            case "llm.timeout": L("模型调用超时")
            case "llm.connection": L("连接或工具调用中断")
            case "llm.auth": L("身份验证失败，请检查登录状态")
            case "llm.rate_limit": L("服务限流，请稍后重试")
            case "llm.http": L("模型服务拒绝请求，请检查模型设置")
            case "llm.quota": L("模型服务额度不足")
            case "llm.parse": L("无法读取工具回复")
            case "llm.unsupported_tool_call": L("模型尝试调用不支持的工具")
            case "llm.cancelled": L("调用已取消")
            case "llm.not_configured", "unavailable": L("归纳工具不可用，请检查设置")
            case "invalid_json", "invalid_partition": L("无法使用这次生成的结果，请重试。")
            case "unknown": L("旧记录未保存失败原因")
            default: L("归纳工具调用失败")
            }
        }
    }

    enum CodingKeys: String, CodingKey {
        case automatic = "Automatic", unchanged = "Unchanged", phases = "Phases", folded = "Folded", cli = "CLI", pending = "Pending", waiting = "Waiting", failed = "Failed", issues = "Issues"
    }

    public struct Phase: Decodable, Equatable, Sendable, Identifiable {
        public let title, summary, status: String
        public let start, end, tokens: Int64
        public let ai: Bool
        public let steps: [Step]
        public var id: String { steps.first?.id ?? title }
        public var sessions: [Step] {
            var seen = Set<String>()
            return steps.filter { seen.insert($0.session).inserted }
        }
        enum CodingKeys: String, CodingKey {
            case title = "Title", summary = "Summary", status = "Status", start = "Start", end = "End"
            case tokens = "Tokens", ai = "AI", steps = "Steps"
        }
    }

    public struct Step: Decodable, Equatable, Sendable, Identifiable {
        public let activity, session, host, agent, project, intent, test: String
        public let start, end, tokens: Int64
        public let seq, tools, commits: Int
        public let files: [String]?
        public let failed: Bool
        public var id: String { "\(activity)-\(seq)" }
        public var source: String { MarroFormat.agentDisplayName(agent) + " · " + (host == "local" ? L("本机") : host) }
        enum CodingKeys: String, CodingKey {
            case activity = "Activity", session = "Session", host = "Host", agent = "Agent", project = "Project"
            case intent = "Intent", test = "Test", start = "Start", end = "End", tokens = "Tokens", tools = "Tools"
            case seq = "Seq", commits = "Commits", files = "Files", failed = "Failed"
        }
    }
}

extension UnixSocketClient {
    public func timelineReview(day: Date, generate: Bool = false, automatic: Bool = false,
                               visibility: SessionVisibility = .read()) async throws -> TimelineReview {
        let calendar = Calendar.current
        let start = calendar.startOfDay(for: day)
        let from = automatic ? calendar.date(byAdding: .day, value: -1, to: start)! : start
        let until = calendar.date(byAdding: .day, value: 1, to: start)!
        let url = "/v1/timeline/review?from=\(Int64(from.timeIntervalSince1970) * 1000)&to=\(Int64(until.timeIntervalSince1970) * 1000 - 1)&auto=\(automatic ? 1 : 0)"
        let path = try visibility.applying(to: automatic ? url + "&skipUnchanged=1" : url)
        if generate {
            let client = UnixSocketClient(socketPath: socketPath, timeoutSeconds: 115)
            return try await client.postJSON([String: String](), to: path, responseType: TimelineReview.self)
        }
        return try await get(TimelineReview.self, path: path)
    }
}
