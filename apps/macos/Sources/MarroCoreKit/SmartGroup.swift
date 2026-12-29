import Foundation

public struct GroupRule: Codable, Equatable, Identifiable, Sendable {
    public enum Field: String, Codable, CaseIterable, Sendable {
        case agent, host, project, directory, exactDirectory, title, titlePrefix, request, message, role, trigger, hint
    }

    public var id = UUID()
    public var field: Field
    public var value: String
    public var exclude: Bool

    public init(_ field: Field = .title, _ value: String = "", exclude: Bool = false) {
        self.field = field
        self.value = value
        self.exclude = exclude
    }

    public init(from decoder: Decoder) throws {
        let data = try decoder.container(keyedBy: CodingKeys.self)
        id = try data.decode(UUID.self, forKey: .id)
        exclude = try data.decode(Bool.self, forKey: .exclude)
        value = try data.decode(String.self, forKey: .value)
        // Keep each legacy condition atomic, including exclusions and match-any groups.
        switch (try data.decode(String.self, forKey: .field), value.trimmingCharacters(in: .whitespacesAndNewlines)) {
        case ("orcaDirectory", _): field = .directory; value = "~/.orca/bots"
        case ("hint", "orca"): field = .message; value = "[Orca:"
        case ("hint", "orca_worker"): field = .message; value = "You are working inside Orca*dispatched worker"
        default: field = try data.decode(Field.self, forKey: .field)
        }
    }

    public var term: String { value.trimmingCharacters(in: .whitespacesAndNewlines) }
    public var valid: Bool {
        switch field {
        case .message: return !term.isEmpty && !term.hasPrefix("*") && term.unicodeScalars.count <= 100
        case .directory, .exactDirectory: return term.hasPrefix("/") || term.hasPrefix("~/")
        case .request: return !term.isEmpty && term.unicodeScalars.count <= 100
        default: return !term.isEmpty
        }
    }

    // Expand ~ against the source machine's path, never the viewer's home.
    private func matchesPath(_ path: String) -> Bool {
        guard path.hasPrefix("/") else { return false }
        let target = term
        var parts = path.split(separator: "/")[...]
        if target.hasPrefix("~/") {
            guard parts.count >= 2, parts.first == "Users" || parts.first == "home" else { return false }
            parts = parts.dropFirst(2)
        }
        let expected = target.split(separator: "/").dropFirst(target.hasPrefix("~/") ? 1 : 0)
        return field == .exactDirectory ? parts.elementsEqual(expected) : parts.starts(with: expected)
    }

    public func matches(_ row: SessionListing) -> Bool {
        guard valid, row.Hidden != true else { return false }
        switch field {
        case .agent: return row.Agent == term
        case .host: return row.Host == term
        case .project: return row.Project == term
        case .directory, .exactDirectory:
            return [row.Cwd, row.RepoRoot, row.Project].compactMap { $0 }.contains(where: matchesPath)
        case .title: return row.Title.localizedCaseInsensitiveContains(term)
        case .titlePrefix: return row.Title.lowercased().hasPrefix(term.lowercased())
        case .message: return row.MatchedMessages?.contains(term) == true
        case .request: return row.MatchedPrefixes?.contains(term) == true
        case .role: return row.sessionRole.rawValue == term
        case .trigger: return row.triggerSource.rawValue == term
        case .hint: return row.OriginHints?.contains(term) == true
        }
    }
}

public struct SmartGroup: Codable, Equatable, Identifiable, Sendable {
    public var id = UUID()
    public var name: String
    public var rules: [GroupRule]
    public var any = false
    public var paused = false
    public var included = Set<String>()
    public var excluded = Set<String>()

    public init(_ name: String = "", rules: [GroupRule] = [GroupRule()]) {
        self.name = name
        self.rules = rules
    }

    public static func directory(host: String, path: String) -> SmartGroup {
        SmartGroup((path as NSString).lastPathComponent, rules: [.init(.host, host), .init(.directory, path)])
    }

    public static var presets: [SmartGroup] {
        [SmartGroup(L("Bot 配置线索"), rules: [.init(.hint,"bot_profile")]),
         SmartGroup(L("定时任务"), rules: [.init(.trigger,"scheduled")])]
    }

    public var valid: Bool {
        !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
        rules.allSatisfy(\.valid) && (rules.contains { !$0.exclude } || !included.isEmpty)
    }

    public func matches(_ row: SessionListing) -> Bool {
        guard !paused, row.Hidden != true, !excluded.contains(row.ID) else { return false }
        if included.contains(row.ID) { return true }
        var hit = false
        for rule in rules {
            let match = rule.matches(row)
            if rule.exclude {
                if match { return false }
            } else if match {
                hit = true
            } else if !any { return false }
        }
        return hit
    }

    public static func memberIDs(in rows: [SessionListing], groups: [SmartGroup]) -> Set<String> {
        Set(rows.lazy.filter { row in groups.contains { $0.matches(row) } }.map(\.ID))
    }

    public func duplicate() -> SmartGroup {
        var result = self
        result.id = UUID()
        result.name = L("%@ 副本", name)
        result.paused = false
        return result
    }
}

public struct GroupSearch: Equatable, Sendable {
    public let prefixes: [String]
    public let messages: [String]
    public var count: Int { prefixes.count + messages.count }

    public init(_ groups: [SmartGroup]) {
        let rules = groups.filter { !$0.paused }.flatMap(\.rules).filter(\.valid)
        prefixes = Set(rules.filter { $0.field == .request }.map(\.term)).sorted()
        messages = Set(rules.filter { $0.field == .message }.map(\.term)).sorted()
    }

    public func isSubset(of other: GroupSearch) -> Bool {
        Set(prefixes).isSubset(of: other.prefixes) && Set(messages).isSubset(of: other.messages)
    }
}

extension UnixSocketClient {
    public func groupedSessions(prefixes: [String], messages: [String] = [], visibility: SessionVisibility = .read()) async throws -> [SessionListing] {
        try await postJSON(["prefixes": prefixes, "messages": messages], to: visibility.applying(to: "/v1/sessions?groups=1"),
                           responseType: [SessionListing].self).filter { $0.Hidden != true }
    }
}
