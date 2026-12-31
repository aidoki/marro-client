import Foundation

public struct HostInfo: Codable, Identifiable, Equatable, Sendable {
    public var id: String { hostID }
    public let hostID: String
    public let label: String
    public let kind: String
    public let sshAlias: String?
    public let enabled: Bool
    public let status: String
    public let lastSyncAt: Int64?
    public let lastError: String?
    public let lastAttemptAt: Int64?
    public let filesScanned: Int?
    public let filesUpdated: Int?
    public let recordsAdded: Int?

    enum CodingKeys: String, CodingKey {
        case hostID = "host_id"
        case label, kind
        case sshAlias = "ssh_alias"
        case enabled, status
        case lastSyncAt = "last_sync_at"
        case lastError = "last_error"
        case lastAttemptAt = "last_attempt_at"
        case filesScanned = "files_scanned"
        case filesUpdated = "files_updated"
        case recordsAdded = "records_added"
    }
}

public struct AgentTotals: Codable, Equatable, Sendable {
    public let tokens: Int64?
    public let costUSD: Double?
    public let sessionCount: Int64

    enum CodingKeys: String, CodingKey {
        case tokens
        case costUSD = "cost_usd"
        case sessionCount = "session_count"
    }
}

public struct WindowSummary: Codable, Equatable, Sendable {
    public let startDate: String
    public let endDate: String
    public let tokens: Int64?
    public let costUSD: Double?
    public let sessions: Int64

    enum CodingKeys: String, CodingKey {
        case startDate = "start_date"
        case endDate = "end_date"
        case tokens
        case costUSD = "cost_usd"
        case sessions
    }
}

public struct TokenBreakdown: Codable, Equatable, Sendable {
    public let input: Int64
    public let cacheRead: Int64
    public let cacheWrite: Int64
    public let output: Int64
    public let total: Int64
    public let savingsUSD: Double?

    public static let empty = TokenBreakdown(input: 0, cacheRead: 0, cacheWrite: 0, output: 0, total: 0, savingsUSD: nil)

    enum CodingKeys: String, CodingKey {
        case input
        case cacheRead = "cache_read"
        case cacheWrite = "cache_write"
        case output, total
        case savingsUSD = "savings_usd"
    }
}

public struct DailyPoint: Codable, Identifiable, Equatable, Sendable {
    public var id: String { date }
    public let date: String
    public let tokens: Int64?
    public let costUSD: Double?
    public let sessions: Int64

    public func value(for metric: StatusMetric) -> Double? {
        metric == .cost ? costUSD : tokens.map(Double.init)
    }

    // A snapshot date already names a civil day. Keep parsing and weekday lookup in UTC.
    public var isWeekend: Bool {
        guard let day = try? Date.ISO8601FormatStyle().year().month().day().parse(date) else { return false }
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = .gmt
        let weekday = calendar.component(.weekday, from: day)
        return weekday == 1 || weekday == 7
    }

    enum CodingKeys: String, CodingKey {
        case date, tokens
        case costUSD = "cost_usd"
        case sessions
    }
}

public struct HourlyPoint: Codable, Identifiable, Equatable, Sendable {
    public var id: Int { hour }
    public let hour: Int
    public let tokens: Int64?
    public let costUSD: Double?
    public let events: Int64

    public init(hour: Int, tokens: Int64? = nil, costUSD: Double? = nil, events: Int64 = 0) {
        self.hour = hour
        self.tokens = tokens
        self.costUSD = costUSD
        self.events = events
    }

    enum CodingKeys: String, CodingKey {
        case hour, tokens
        case costUSD = "cost_usd"
        case events
    }
}

public struct PeriodWindow: Codable, Equatable, Sendable {
    public let days: Int
    public let startDate: String
    public let endDate: String
    public let tokens: Int64?
    public let costUSD: Double?
    public let sessions: Int64
    public let projects: Int64
    public let topModel: String?
    public let tokenBreakdown: TokenBreakdown?

    enum CodingKeys: String, CodingKey {
        case days
        case startDate = "start_date"
        case endDate = "end_date"
        case tokens
        case costUSD = "cost_usd"
        case sessions, projects
        case topModel = "top_model"
        case tokenBreakdown = "token_breakdown"
    }
}

public struct AgentSummary: Codable, Identifiable, Equatable, Sendable {
    public var id: String { agent }
    public let agent: String
    public let share: Double
    public let periodTokens: Int64?
    public let periodCostUSD: Double?
    public let periodSessions: Int64
    public let periodProjects: Int64
    public let todayTokens: Int64?
    public let todayCostUSD: Double?
    public let todaySessions: Int64
    public let currentWeek: WindowSummary?
    public let previousWeek: WindowSummary?
    public let topModel: String?
    public let tokenBreakdown: TokenBreakdown?
    public let daily: [DailyPoint]?
    public var windows: [String: PeriodWindow]? = nil
    public var todayHourly: [HourlyPoint]? = nil

    enum CodingKeys: String, CodingKey {
        case agent, share
        case periodTokens = "period_tokens"
        case periodCostUSD = "period_cost_usd"
        case periodSessions = "period_sessions"
        case periodProjects = "period_projects"
        case todayTokens = "today_tokens"
        case todayCostUSD = "today_cost_usd"
        case todaySessions = "today_sessions"
        case currentWeek = "current_week"
        case previousWeek = "previous_week"
        case topModel = "top_model"
        case tokenBreakdown = "token_breakdown"
        case daily, windows
        case todayHourly = "today_hourly"
    }
}

public struct ModelRankItem: Codable, Identifiable, Equatable, Sendable {
    public var id: String { model }
    public let model: String
    public let tokens: Int64
    public let costUSD: Double?
    public let sessions: Int64
    public let modes: [ModelModeUsage]?

    enum CodingKeys: String, CodingKey {
        case model, tokens
        case costUSD = "cost_usd"
        case sessions, modes
    }
}

public struct ModelModeUsage: Codable, Identifiable, Equatable, Sendable {
    public var id: String { speed }
    public let speed: String
    public let tokens: Int64?
    public let costUSD: Double?

    enum CodingKeys: String, CodingKey {
        case speed, tokens
        case costUSD = "cost_usd"
    }
}

public struct ProjectRankItem: Codable, Identifiable, Equatable, Sendable {
    public var id: String { project }
    public let project: String
    public let sessions: Int64
    public let tokens: Int64
    public let costUSD: Double?

    enum CodingKeys: String, CodingKey {
        case project, sessions, tokens
        case costUSD = "cost_usd"
    }
}

public struct UsageReport: Codable, Equatable, Sendable {
    public let days: Int
    public let startDate: String
    public let endDate: String
    public let todayHourly: [HourlyPoint]?
    public let hourly: [String:[Int64]]?
    public let hostFilter: String?
    public let agentFilter: String?
    public let totalTokens: Int64?
    public let totalCostUSD: Double?
    public let totalSessions: Int64
    public let totalProjects: Int64
    public let tokenBreakdown: TokenBreakdown
    public let daily: [DailyPoint]?
    public let models: [ModelRankItem]?
    public let agents: [AgentSummary]?
    public let projects: [ProjectRankItem]?
    public let hosts: [HostInfo]?

    /// The all-time totals can start before Core's bounded series of calendar days.
    public var dailyRangeNote: String? {
        guard let daily, let first = daily.first, let last = daily.last else { return nil }
        if last.date != endDate { return "\(first.date) – \(last.date)" }
        return first.date == startDate ? nil : L("近 %@ 天", daily.count)
    }

    public func dailyPeak(_ metric: StatusMetric) -> DailyPoint? {
        daily?.compactMap { point in
            point.value(for: metric).map { (point, $0) }
        }.max { $0.1 < $1.1 }?.0
    }

    enum CodingKeys: String, CodingKey {
        case days
        case startDate = "start_date"
        case endDate = "end_date"
        case todayHourly = "today_hourly"
        case hostFilter = "host_filter"
        case agentFilter = "agent_filter"
        case totalTokens = "total_tokens"
        case totalCostUSD = "total_cost_usd"
        case totalSessions = "total_sessions"
        case totalProjects = "total_projects"
        case tokenBreakdown = "token_breakdown"
        case hourly, daily, models, agents, projects, hosts
    }
}

public struct ReportNotice: Codable, Hashable, Sendable {
    public let id: String
    public let kind: String
    public let updatedAt: Int64
}

public struct MenuBarSnapshot: Codable, Equatable, Sendable {
    public let generatedAt: Int64
    public let todayDate: String
    public var localToday: AgentTotals? = nil
    public var localQuotaProvider: String? = nil
    public var hourTokens: Int64? = nil
    public var hourCostUSD: Double? = nil
    public let todayTokens: Int64?
    public let todayCostUSD: Double?
    public let weekTokens: Int64?
    public let weekCostUSD: Double?
    public let byAgentToday: [String: AgentTotals]
    public let hosts: [HostInfo]
    public internal(set) var unreadMorning: Bool
    public var completedReports: [ReportNotice]? = nil
    public let latestBriefID: String?
    public var latestBriefUpdatedAt: Int64? = nil

    public let periodDays: Int?
    public let periodStart: String?
    public let periodEnd: String?
    public let periodTokens: Int64?
    public let periodCostUSD: Double?
    public let periodSessions: Int64?
    public let periodProjects: Int64?
    public let todaySessions: Int64?
    public let currentWeek: WindowSummary?
    public let previousWeek: WindowSummary?
    public let topModel: String?
    public let tokenBreakdown: TokenBreakdown?
    public let daily: [DailyPoint]?
    public let agents: [AgentSummary]?
    public var windows: [String: PeriodWindow]? = nil
    public var todayHourly: [HourlyPoint]? = nil

    enum CodingKeys: String, CodingKey {
        case generatedAt = "generated_at"
        case todayDate = "today_date"
        case localToday = "local_today"
        case localQuotaProvider = "local_quota_provider"
        case hourTokens = "hour_tokens"
        case hourCostUSD = "hour_cost_usd"
        case todayTokens = "today_tokens"
        case todayCostUSD = "today_cost_usd"
        case weekTokens = "week_tokens"
        case weekCostUSD = "week_cost_usd"
        case byAgentToday = "by_agent_today"
        case hosts
        case unreadMorning = "unread_morning"
        case completedReports = "completed_reports"
        case latestBriefID = "latest_brief_id"
        case latestBriefUpdatedAt = "latest_brief_updated_at"
        case periodDays = "period_days"
        case periodStart = "period_start"
        case periodEnd = "period_end"
        case periodTokens = "period_tokens"
        case periodCostUSD = "period_cost_usd"
        case periodSessions = "period_sessions"
        case periodProjects = "period_projects"
        case todaySessions = "today_sessions"
        case currentWeek = "current_week"
        case previousWeek = "previous_week"
        case topModel = "top_model"
        case tokenBreakdown = "token_breakdown"
        case daily, agents, windows
        case todayHourly = "today_hourly"
    }

    public static let empty = MenuBarSnapshot(
        generatedAt: 0,
        todayDate: "",
        todayTokens: nil,
        todayCostUSD: nil,
        weekTokens: nil,
        weekCostUSD: nil,
        byAgentToday: [:],
        hosts: [],
        unreadMorning: false,
        latestBriefID: nil,
        periodDays: 30,
        periodStart: nil,
        periodEnd: nil,
        periodTokens: nil,
        periodCostUSD: nil,
        periodSessions: nil,
        periodProjects: nil,
        todaySessions: nil,
        currentWeek: nil,
        previousWeek: nil,
        topModel: nil,
        tokenBreakdown: nil,
        daily: nil,
        agents: nil
    )
}

public struct TestEvidenceItem: Codable, Equatable, Sendable {
    public let recordID: String
    public let status: String
    public let summary: String
    public let ts: Int64

    enum CodingKeys: String, CodingKey {
        case recordID = "record_id"
        case status, summary, ts
    }
}

public struct TaskEvidence: Codable, Equatable, Sendable {
    public let tests: [TestEvidenceItem]?
    public let files: [String]?
    public let commits: [String]?
    public let agentNotes: [String]?
    public let finalTest: String?

    enum CodingKeys: String, CodingKey {
        case tests, files, commits
        case agentNotes = "agent_notes"
        case finalTest = "final_test"
    }
}

public struct TaskItem: Codable, Identifiable, Equatable, Sendable {
    public var id: String { taskID }
    public let taskID: String
    public let title: String
    public let hostID: String
    public let repoRoot: String?
    public let gitBranch: String?
    public let status: String
    public let startedAt: Int64
    public let updatedAt: Int64
    public let evidenceJSON: String
    public let activityIDs: [String]?
    public var reportLabel: String?

    enum CodingKeys: String, CodingKey {
        case taskID = "task_id"
        case title
        case hostID = "host_id"
        case repoRoot = "repo_root"
        case gitBranch = "git_branch"
        case status
        case startedAt = "started_at"
        case updatedAt = "updated_at"
        case evidenceJSON = "evidence_json"
        case activityIDs = "activity_ids"
        case reportLabel = "report_label"
    }

    public var decodedEvidence: TaskEvidence? {
        guard let data = evidenceJSON.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(TaskEvidence.self, from: data)
    }

    /// Unique session IDs derived from activity IDs (`<sessionID>:act:<N>`).
    public var sessionIDs: [String] {
        guard let activityIDs else { return [] }
        var out: [String] = []
        var seen = Set<String>()
        for aid in activityIDs {
            let sid: String
            if let range = aid.range(of: ":act:", options: .backwards) {
                sid = String(aid[..<range.lowerBound])
            } else {
                sid = aid
            }
            if !sid.isEmpty && !seen.contains(sid) {
                seen.insert(sid)
                out.append(sid)
            }
        }
        return out
    }
}

public struct TimelineResponse: Codable, Sendable {
    public let tasks: [TaskItem]?
}

public struct SearchHit: Codable, Identifiable, Equatable, Sendable {
    public var id: String { recordID }
    public let recordID: String
    public let evidenceID: String?
    public let sessionID: String
    public let nativeID: String?
    public let cwd: String?
    public let hostID: String
    public let agent: String
    public let title: String
    public let repoRoot: String?
    public let kind: String
    public let role: String
    public let toolName: String?
    public let filePath: String?
    public let content: String
    public let ts: Int64?

    enum CodingKeys: String, CodingKey {
        case recordID = "record_id"
        case evidenceID = "evidence_id"
        case sessionID = "session_id"
        case nativeID = "native_id", cwd
        case hostID = "host_id"
        case agent, title
        case repoRoot = "repo_root"
        case kind, role
        case toolName = "tool_name"
        case filePath = "file_path"
        case content, ts
    }
}

public struct SearchResponse: Codable, Sendable {
    public let hits: [SearchHit]?
}

public struct SessionHeader: Codable, Equatable, Sendable {
    public let SessionID: String
    public let HostID: String
    public let Agent: String
    public let NativeID: String
    public let Title: String
    public let Cwd: String
    public let RepoRoot: String
    public let GitBranch: String
    public let Provider: String
    public let Model: String
    public var Speed: String?
    public var Persistent: Bool?
    public let StartedAt: Int64
    public let UpdatedAt: Int64
    public let LastOutcome: String
    public let InputTokens: Int64?
    public let OutputTokens: Int64?
    public let CacheReadTokens: Int64?
    public let CacheWriteTokens: Int64?
    public let EstimatedCostUSD: Double?
}

public struct SessionRecord: Codable, Identifiable, Equatable, Sendable {
    public var SourceUnavailable: Bool?
    public var id: String { RecordID }
    public let RecordID: String
    public let EvidenceID: String
    public let SessionID: String
    public let HostID: String
    public let Seq: Int
    public let Kind: String
    public let Role: String
    public let ToolName: String
    public let Content: String
    public let TS: Int64?
    public let IsError: Bool
    public let FilePath: String
    public let ChangeKind: String
    public var CallID, ParentCallID, ToolInput, ActivityID, StepID, TurnID, TimingScope: String?
    public var StartMS, EndMS: Int64?
}

public struct SessionDetailResponse: Codable, Sendable {
    public var summarized: Bool?
    public var sourceUnavailable: Bool?
    public let session: SessionHeader
    public let records: [SessionRecord]?
}

public struct HandoffResponse: Codable, Sendable {
    public let sessionID: String
    public let markdown: String

    enum CodingKeys: String, CodingKey {
        case sessionID = "session_id"
        case markdown
    }
}

public struct BriefingRecord: Decodable, Identifiable, Sendable {
    public var id: String { recordID }
    public let recordID, sessionID, hostID, status: String
    public let action: String?
    public let ts: Int64

    enum CodingKeys: String, CodingKey {
        case recordID = "record_id", sessionID = "session_id", hostID = "host_id"
        case status, ts, action
    }
}

extension TaskItem {
    public var briefingRecords: [BriefingRecord] {
        (try? JSONDecoder().decode([BriefingRecord].self, from: Data(evidenceJSON.utf8))) ?? []
    }
}

public struct WorkCoverage: Codable, Equatable, Sendable {
    public let total: Int
    public let modelItems: Int
    public let reusedDays: Int
    public let rebuiltSlices: Int

    enum CodingKeys: String, CodingKey {
        case total
        case modelItems = "model_items"
        case reusedDays = "reused_days"
        case rebuiltSlices = "rebuilt_slices"
    }
}

public struct BriefingItem: Codable, Identifiable, Equatable, Sendable {
    public let id: String
    public let kind: String
    public let windowStart: Int64
    public let windowEnd: Int64
    public let coverageJSON: String
    public var bodySource: String?
    public var fallbackReason: String?
    public var freshness: String?
    public var currentCoverageJSON: String?
    public var omittedCount: Int?
    public var workCoverage: WorkCoverage?
    public var usage: BriefingUsage?

    private struct Coverage: Decodable { let hosts: [HostInfo] }
    private func hosts(_ json: String) -> [HostInfo] {
        (try? JSONDecoder().decode(Coverage.self, from: Data(json.utf8)))?.hosts.filter(\.enabled) ?? []
    }
    public var originalHosts: [HostInfo] { hosts(coverageJSON) }
    public var currentHosts: [HostInfo] { hosts(currentCoverageJSON ?? "") }
    public let evidenceJSON: String
    public let markdown: String
    public let sourceRevision: String
    public let generationStatus: String
    public let llmModel: String?
    public let createdAt: Int64
    public let updatedAt: Int64

    enum CodingKeys: String, CodingKey {
        case id, kind
        case windowStart = "window_start"
        case windowEnd = "window_end"
        case coverageJSON = "coverage_json"
        case bodySource = "body_source"
        case fallbackReason = "fallback_reason"
        case freshness
        case currentCoverageJSON = "current_coverage_json"
        case omittedCount = "omitted_count"
        case workCoverage = "work_coverage"
        case usage
        case evidenceJSON = "evidence_json"
        case markdown
        case sourceRevision = "source_revision"
        case generationStatus = "generation_status"
        case llmModel = "llm_model"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    /// Decodes the read-only task evidence snapshot embedded in this briefing so users can jump back to original sessions.
    public var decodedTasks: [TaskItem] {
        guard let data = evidenceJSON.data(using: .utf8),
              let items = try? JSONDecoder().decode([TaskItem].self, from: data) else {
            return []
        }
        return items
    }
}

public struct IngestFileError: Codable, Equatable, Sendable {
    public let path: String
    public let error: String
    public let retryable: Bool?

    public init(path: String, error: String, retryable: Bool? = nil) {
        self.path = path
        self.error = error
        self.retryable = retryable
    }
}

public struct IngestNotifyResponse: Codable, Equatable, Sendable {
    public let ok: Bool
    public let filesScanned: Int?
    public let filesUpdated: Int?
    public let errors: [IngestFileError]?

    enum CodingKeys: String, CodingKey {
        case ok
        case filesScanned = "files_scanned"
        case filesUpdated = "files_updated"
        case errors
    }
}

public struct RootsResponse: Codable, Equatable, Sendable {
    public let roots: [String]
}

/// Query-bound QuickSearch state machine that prevents stale results from a previous query
/// from being submitted on Enter while a new query is typing or debouncing.
public struct QuickSearchState: Equatable, Sendable {
    public private(set) var query: String = ""
    public private(set) var resultsQuery: String = ""
    public private(set) var hits: [SearchHit] = []
    public private(set) var isSearching: Bool = false

    public init() {}

    public mutating func beginQuery(_ raw: String) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        query = trimmed
        if trimmed.isEmpty {
            resultsQuery = ""
            hits = []
            isSearching = false
            return
        }
        if trimmed != resultsQuery {
            hits = []
        }
        isSearching = true
    }

    public mutating func applyResults(_ newHits: [SearchHit], forQuery q: String) {
        guard q == query else { return }
        resultsQuery = q
        hits = newHits
        isSearching = false
    }

    public mutating func applyError(forQuery q: String) {
        guard q == query else { return }
        hits = []
        isSearching = false
    }

    /// Only allows Enter submission when results match the exact current query and no search is in flight.
    public var submittableSessionID: String? {
        guard !isSearching, !query.isEmpty, resultsQuery == query else { return nil }
        return hits.first?.sessionID
    }
}

public struct BriefingsResponse: Codable, Sendable {
    public let briefings: [BriefingItem]?
}

public struct RemoteTargetConfig: Codable, Identifiable, Equatable, Sendable {
    public var id: String { hostID }
    public var hostID: String
    public var label: String
    public var sshAlias: String
    public var agents: [String: String]
    public var discoverSources: Bool?

    public init(hostID: String, label: String, sshAlias: String, agents: [String: String], discoverSources: Bool? = nil) {
        self.hostID = hostID
        self.label = label
        self.sshAlias = sshAlias
        self.agents = agents
        self.discoverSources = discoverSources
    }

    enum CodingKeys: String, CodingKey {
        case hostID = "host_id"
        case label
        case sshAlias = "ssh_alias"
        case discoverSources = "discover_sources"
        case agents
    }
}

public struct DaemonConfig: Codable, Equatable, Sendable {
    public var remoteTargets: [RemoteTargetConfig]
    public var remotePollSeconds: Int
    public var reconcileSeconds: Int

    public init(remoteTargets: [RemoteTargetConfig] = [], remotePollSeconds: Int = 120, reconcileSeconds: Int = 300) {
        self.remoteTargets = remoteTargets
        self.remotePollSeconds = remotePollSeconds
        self.reconcileSeconds = reconcileSeconds
    }

    enum CodingKeys: String, CodingKey {
        case remoteTargets = "remote_targets"
        case remotePollSeconds = "remote_poll_seconds"
        case reconcileSeconds = "reconcile_seconds"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.remoteTargets = try c.decodeIfPresent([RemoteTargetConfig].self, forKey: .remoteTargets) ?? []
        self.remotePollSeconds = try c.decodeIfPresent(Int.self, forKey: .remotePollSeconds) ?? 120
        self.reconcileSeconds = try c.decodeIfPresent(Int.self, forKey: .reconcileSeconds) ?? 300
    }
}
