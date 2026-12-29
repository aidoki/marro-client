import Foundation

/// Row references remain tied to their snapshot even during a List transition.
public final class SessionListIndex {
    public struct Item: Identifiable {
        fileprivate let source: SessionListIndex
        fileprivate let offset: Int
        public var session: SessionListing { source.rows[offset] }
        public var id: String { source.rows[offset].ID }
        public var tokens: Int64? { source.totals[offset] }
        public var project: ProjectKey { ProjectKey(host: session.Host, path: session.Project) }
    }

    public struct ProjectKey: Hashable {
        public let host, path: String
        public var title: String { path.isEmpty ? L("未记录工作目录") : (path as NSString).lastPathComponent }
    }

    public struct Project: Identifiable {
        public let id: ProjectKey
        public let sessions: [Item]
        public let tokens: Int64?
    }

    public struct Filter: Equatable {
        public var query = "", host = "", agent = ""
        public var excludeLowUsage = true, excludePaths = true
        public var groupedIDs = Set<String>()
        public var origin = SessionOriginFilter()
        public var project: ProjectKey?
        public var byTokens = false
        public init() {}

        fileprivate func excludesByRule(_ row: SessionListing) -> Bool {
            // Older cores only report the combined flag. Keep those rows hidden until both rules are off.
            if row.HiddenByUsage == nil && row.HiddenByPath == nil {
                return row.Hidden == true && (excludeLowUsage || excludePaths)
            }
            return (excludeLowUsage && row.HiddenByUsage == true) || (excludePaths && row.HiddenByPath == true)
        }
    }

    public struct Results {
        public let sessions: [Item]
        public let projects: [Project]
        public let hiddenCount: Int
        public let tokens: Int64?
    }

    public let rows: [SessionListing]
    public let hosts, agents: [String]
    private let totals: [Int64?]

    public init(_ rows: [SessionListing]) {
        self.rows = rows
        hosts = Set(rows.map(\.Host)).sorted()
        agents = Set(rows.map(\.Agent)).sorted()
        totals = rows.map { row in
            let values = row.Days.compactMap(\.Tokens)
            return values.isEmpty ? nil : values.reduce(0, +)
        }
    }

    public func members(of group: SmartGroup) -> [Item] {
        rows.indices.compactMap { group.matches(rows[$0]) ? Item(source: self, offset: $0) : nil }
    }

    public func results(_ filter: Filter) -> Results {
        let term = filter.query.trimmingCharacters(in: .whitespacesAndNewlines)
        var hiddenCount = 0
        var items = rows.indices.compactMap { i -> Item? in
            let row = rows[i]
            guard filter.host.isEmpty || row.Host == filter.host,
                  filter.agent.isEmpty || row.Agent == filter.agent else { return nil }
            let item = Item(source: self, offset: i)
            if let project = filter.project, item.project != project { return nil }
            if !term.isEmpty && ![row.Title,row.Project,row.Model,row.Branch,row.ID,row.Host,row.Agent]
                .contains(where: { $0.localizedCaseInsensitiveContains(term) }) { return nil }
            if filter.groupedIDs.contains(row.ID) || !filter.origin.matches(row)
                || filter.excludesByRule(row) {
                hiddenCount += 1
                return nil
            }
            return item
        }
        func total(_ items: [Item]) -> Int64? {
            let values = items.compactMap(\.tokens)
            return values.isEmpty ? nil : values.reduce(0, +)
        }
        // Core supplies newest first. Keep project order independent of token sorting.
        let projects = Dictionary(grouping: items, by: \.project).map {
            Project(id: $0.key, sessions: $0.value, tokens: total($0.value))
        }.sorted { $0.sessions[0].offset < $1.sessions[0].offset }
        if filter.byTokens { items.sort { ($0.tokens ?? -1) > ($1.tokens ?? -1) } }
        return Results(sessions: items, projects: projects, hiddenCount: hiddenCount, tokens: total(items))
    }
}

/// Keep just the current filter result outside the index to avoid a reference cycle.
public final class SessionListProjection {
    public let index: SessionListIndex
    private var last: (SessionListIndex.Filter, SessionListIndex.Results)?

    public init(_ rows: [SessionListing]) { index = SessionListIndex(rows) }

    public func results(_ filter: SessionListIndex.Filter) -> SessionListIndex.Results {
        if let last, last.0 == filter { return last.1 }
        let result = index.results(filter)
        last = (filter, result)
        return result
    }
}
