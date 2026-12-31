import Foundation

/// Only these fields of a successful reading are sent to Core. No key,
/// account, credential source or provider diagnostic is part of this type.
public struct MCPQuota: Codable, Sendable {
    public struct Metric: Codable, Sendable {
        public let label: String
        public let value: Double
        public let unit: String
        public var reset: TimeInterval?
        public var windowSeconds: TimeInterval?
    }

    public let observedAt: Int64
    public let metrics: [Metric]

    public init(observedAt: Int64 = 0, metrics: [Metric] = []) {
        self.observedAt = observedAt
        self.metrics = metrics
    }
}

public struct MCPPreferences: Codable, Equatable, Sendable {
    public struct Scope: Codable, Equatable, Sendable {
        public enum Mode: String, Codable, Sendable { case projects, hosts, all }
        public var mode: Mode = .projects
        public var hosts = Set<String>()
    }

    static let key = "agentMCP.v1"
    public var enabled = false
    public var providers = Set<String>()
    // Keep the original path-only selection local when opening older preferences.
    public var projects = Set<String>()
    private var remoteProjects: Set<SessionVisibility.Directory>?
    private var savedScope: Scope?
    public var search = false {
        didSet {
            if !search { fullText = false; brief = false }
        }
    }
    public var fullText = false
    public var brief = false
    public var usage = false

    public init() {}

    // A missing scope in older settings must never imply access to more projects.
    public var scope: Scope {
        get { savedScope ?? Scope() }
        set { savedScope = newValue }
    }

    public var remoteProjectCount: Int { remoteProjects?.count ?? 0 }

    public var sharedProjects: Set<SessionVisibility.Directory> {
        get {
            let local = projects.compactMap { SessionVisibility.Directory(host: "local", path: $0) }
            return (remoteProjects ?? []).union(local)
        }
        set {
            projects = Set(newValue.filter { $0.host == "local" }.map(\.path))
            let remote = newValue.filter { $0.host != "local" }
            remoteProjects = remote.isEmpty ? nil : remote
        }
    }

    private static let invalidHostCharacters = CharacterSet.controlCharacters.union(.init(charactersIn: "/\\"))

    public static func validHost(_ id: String) -> Bool {
        id == "local" || (!id.isEmpty && id.utf8.count <= 255 && id == id.trimmingCharacters(in: .whitespacesAndNewlines)
            && id.caseInsensitiveCompare("local") != .orderedSame && id.rangeOfCharacter(from: invalidHostCharacters) == nil)
    }

    public static func availableProjects(in rows: [SessionListing]) -> Set<SessionVisibility.Directory> {
        return Set(rows.compactMap { row in
            guard row.Hidden != true, validHost(row.Host),
                  let dir = SessionVisibility.Directory(host: row.Host, path: row.Project),
                  dir.path == row.Project else { return nil }
            return dir
        })
    }

    public static func read(_ defaults: UserDefaults = .standard) -> Self {
        guard let data = defaults.data(forKey: key),
              let settings = try? JSONDecoder().decode(Self.self, from: data) else { return Self() }
        return settings
    }

    public func save(_ defaults: UserDefaults = .standard) {
        defaults.set(try? JSONEncoder().encode(self), forKey: Self.key)
    }

    private struct Grant: Encodable {
        struct Visibility: Encodable {
            let minimum: Int
            let paths: [SessionVisibility.Directory]
        }
        let enabled: Bool
        let providers: [String: MCPQuota]
        let scope: Scope.Mode
        let hosts: [String]
        let projects: [String]
        let remoteProjects: [SessionVisibility.Directory]
        let search, fullText, brief, usage: Bool
        let visibility: Visibility
    }

    /// One complete snapshot per line. Disabling never sends the previous scope.
    public func grant(readings: [String: MCPQuota], defaults: UserDefaults = .standard) -> Data {
        grant(readings: readings, visibility: SessionVisibility.stored(defaults))
    }

    func grant(readings: [String: MCPQuota], visibility: SessionVisibility?) -> Data {
        let disabled = Data("{\"enabled\":false}\n".utf8)
        guard enabled else { return disabled }
        var samples = [String: MCPQuota]()
        for provider in providers { samples[provider] = readings[provider] ?? MCPQuota() }
        let shareProjects = visibility != nil && (search || usage)
        let mode = shareProjects ? scope.mode : .projects
        let exact = shareProjects && mode == .projects
        let selectedHosts = mode == .hosts ? scope.hosts.filter { search || $0 == "local" }.sorted() : []
        let remote = exact && search ? (remoteProjects ?? []).sorted {
            ($0.host, $0.path) < ($1.host, $1.path)
        } : []
        let hosts = Set(remote.map(\.host)).union(selectedHosts).union(["local", ""])
        let filter = visibility ?? SessionVisibility()
        let rules = Grant.Visibility(minimum: filter.enabled ? filter.minimum : 0,
                                     paths: shareProjects ? filter.paths.filter { mode == .all || hosts.contains($0.host) } : [])
        let access = Grant(enabled: true, providers: samples, scope: mode, hosts: selectedHosts,
                           projects: exact ? projects.sorted() : [], remoteProjects: remote,
                           search: search, fullText: search && fullText, brief: search && brief, usage: usage,
                           visibility: rules)
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        guard var data = try? encoder.encode(access), data.count < 1 << 20 else { return disabled }
        data.append(0x0A)
        return data
    }
}

public enum MCPClient: String, CaseIterable, Sendable {
    case codex = "Codex"
    case claude = "Claude Code"
    case json = "JSON"

    /// Describe a single local server without assuming a client's configuration format.
    public static func agentPrompt(executable: String, dataDirectory: String? = nil) -> String {
        var parameters = server(executable, dataDirectory)
        parameters["name"] = "marro"
        parameters["transport"] = "stdio"
        return [
            L("请用当前客户端支持的方式添加 Marro 本机只读 MCP 服务，保留其他服务。若已有同名服务，请核对参数，遇到冲突先告诉我。"),
            jsonText(parameters),
            L("配置后请只列出工具，确认能发现 get_quota、search_sessions、get_session_brief 和 get_usage，不要查询我的数据。如需重启或新开会话，请告诉我。")
        ].joined(separator: "\n\n")
    }

    private static func server(_ executable: String, _ dataDirectory: String?) -> [String: Any] {
        var server: [String: Any] = ["command": executable, "args": ["mcp"]]
        if let dataDirectory, !dataDirectory.isEmpty { server["env"] = ["MARRO_DATA_DIR": dataDirectory] }
        return server
    }

    private static func jsonText(_ object: [String: Any]) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: object,
                options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]) else { return "" }
        return String(decoding: data, as: UTF8.self)
    }

    public func configuration(executable: String, dataDirectory: String? = nil) -> String {
        if self == .json {
            return Self.jsonText(["mcpServers": ["marro": Self.server(executable, dataDirectory)]])
        }
        let env = dataDirectory.flatMap { $0.isEmpty ? nil : $0 }
        func quote(_ s: String) -> String {
            "'" + s.replacingOccurrences(of: "'", with: "'\\''") + "'"
        }
        let prefix = self == .codex ? "codex mcp add marro" : "claude mcp add --transport stdio --scope local marro"
        let directory = env.map { " --env " + quote("MARRO_DATA_DIR=" + $0) } ?? ""
        return prefix + directory + " -- " + quote(executable) + " mcp"
    }
}
