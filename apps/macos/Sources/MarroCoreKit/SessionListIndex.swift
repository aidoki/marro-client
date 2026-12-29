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
        public let costUSD: Double?
    }

    public struct Filter: Equatable {
        public var query = "", host = "", agent = ""
        public var excludeLowUsage = true, excludePaths = true
        public var groupedIDs = Set<String>()
        public var origin = SessionOriginFilter()
        public var project: ProjectKey?
        public var byTokens = false
        public var windowUsage: [String: SessionWindowUsage]?
        public var restrictToWindow = false
        public var projectSort: ProjectSortOrder = .recent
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
        public let costUSD: Double?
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
            if filter.restrictToWindow, let windowUsage = filter.windowUsage, windowUsage[row.ID] == nil { return nil }
            if !term.isEmpty && ![row.Title,row.Project,row.Model,row.Branch,row.ID,row.Host,row.Agent]
                .contains(where: { $0.localizedCaseInsensitiveContains(term) }) { return nil }
            if filter.groupedIDs.contains(row.ID) || !filter.origin.matches(row)
                || filter.excludesByRule(row) {
                hiddenCount += 1
                return nil
            }
            return item
        }
        func itemTokens(_ item: Item) -> Int64? {
            if let windowUsage = filter.windowUsage {
                return windowUsage[item.id]?.tokens
            }
            return item.tokens
        }
        func totalTokens(_ items: [Item]) -> Int64? {
            let values = items.compactMap(itemTokens)
            return values.isEmpty ? nil : values.reduce(0, +)
        }
        func totalCost(_ items: [Item]) -> Double? {
            guard let windowUsage = filter.windowUsage else { return nil }
            let values = items.compactMap { windowUsage[$0.id]?.costUSD }
            return values.isEmpty ? nil : values.reduce(0, +)
        }
        // Core supplies newest first. Project order follows projectSort independently of session token sorting.
        let projects = Dictionary(grouping: items, by: \.project).map {
            Project(id: $0.key, sessions: $0.value, tokens: totalTokens($0.value), costUSD: totalCost($0.value))
        }.sorted { lhs, rhs in
            switch filter.projectSort {
            case .recent:
                return lhs.sessions[0].offset < rhs.sessions[0].offset
            case .tokens:
                let lt = lhs.tokens ?? -1, rt = rhs.tokens ?? -1
                return lt != rt ? lt > rt : lhs.sessions[0].offset < rhs.sessions[0].offset
            case .cost:
                let lc = lhs.costUSD ?? -1, rc = rhs.costUSD ?? -1
                return lc != rc ? lc > rc : lhs.sessions[0].offset < rhs.sessions[0].offset
            }
        }
        if filter.byTokens { items.sort { (itemTokens($0) ?? -1) > (itemTokens($1) ?? -1) } }
        return Results(sessions: items, projects: projects, hiddenCount: hiddenCount,
                       tokens: totalTokens(items), costUSD: totalCost(items))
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
