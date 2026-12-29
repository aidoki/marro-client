import Foundation

/// One workspace window owns two snapshots. An empty prefix list still asks
/// for smart group hints, whereas nil means the ordinary library.
@MainActor
public final class SessionLibraryCache {
    private final class Entry {
        let prefixes: [String]?
        let messages: [String]
        var rows: [SessionListing]?
        var updated: ContinuousClock.Instant?
        var pending: Task<[SessionListing], Error>?

        init(_ prefixes: [String]?, messages: [String] = []) {
            self.prefixes = prefixes
            self.messages = messages
        }
    }

    private var visibility: SessionVisibility?
    private var library = Entry(nil)
    private var groups = Entry([])
    private let lifetime: Duration

    public init(lifetime: Duration = .seconds(5)) {
        self.lifetime = lifetime
    }

    public func load(visibility: SessionVisibility, prefixes: [String]?, messages: [String] = [], refresh: Bool,
                     onStale: ([SessionListing]) -> Void = { _ in },
                     fetch: @escaping @MainActor () async throws -> [SessionListing]) async throws -> [SessionListing] {
        if self.visibility != visibility {
            self.visibility = visibility
            library = Entry(nil)
            groups = Entry([])
        }
        if let prefixes, groups.prefixes != prefixes || groups.messages != messages {
            groups = Entry(prefixes, messages: messages)
        }
        let entry = prefixes == nil ? library : groups
        if refresh {
            library.updated = nil
            groups.updated = nil
        }
        if let rows = entry.rows {
            if let updated = entry.updated, updated.duration(to: .now) < lifetime { return rows }
            onStale(rows)
        }

        // A disappearing tab cancels its waiter, not the shared read.
        let task = entry.pending ?? Task {
            defer { entry.pending = nil }
            let rows = try await fetch()
            entry.updated = .now
            if let existing = entry.rows, existing == rows { return existing }
            entry.rows = rows
            return rows
        }
        entry.pending = task
        let result = try await task.value
        guard entry === (prefixes == nil ? library : groups) else { throw CancellationError() }
        return result
    }
}
