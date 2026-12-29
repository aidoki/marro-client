import Foundation
import Observation

/// The owning window retains a bounded number of selections, never their views.
@MainActor
public final class RecentPages<Key: Equatable, Page> {
    private var entries: [(Key, Page)] = []
    private let capacity: Int
    private let make: () -> Page

    public init(capacity: Int = 3, make: @escaping () -> Page) {
        precondition(capacity > 0)
        self.capacity = capacity
        self.make = make
    }

    public func page(for key: Key) -> Page {
        if let i = entries.firstIndex(where: { $0.0 == key }) {
            let entry = entries.remove(at: i)
            entries.append(entry)
            return entry.1
        }
        if entries.count == capacity { entries.removeFirst() }
        let page = make()
        entries.append((key, page))
        return page
    }

    public func forEach(_ visit: (Page) -> Void) {
        for (_, page) in entries { visit(page) }
    }
}

@MainActor @Observable
public final class PageSnapshot<Value: Equatable & Sendable> {
    public private(set) var value: Value?
    public private(set) var failure: String?
    public private(set) var loading = false
    public private(set) var revision = 0
    @ObservationIgnored private var updated: ContinuousClock.Instant?
    @ObservationIgnored private var pending: Task<Void, Never>?

    public init() {}

    public func invalidate() {
        updated = nil
        pending?.cancel()
        pending = nil
        loading = false
    }

    public func load(force: Bool = false, maxAge: Duration = .seconds(5),
                     fetch: @escaping @Sendable () async throws -> Value) async {
        if let pending { await pending.value; return }
        if !force, let updated, updated.duration(to: .now) < maxAge { return }
        loading = true
        failure = nil
        // Keep a single read alive if navigation cancels a view's waiter.
        let task = Task { [previous = value] in
            do {
                let next = try await fetch()
                let changed = await Task.detached { previous != next }.value
                guard !Task.isCancelled else { return }
                if changed {
                    value = next
                    revision += 1
                }
                updated = .now
            } catch {
                guard !Task.isCancelled else { return }
                updated = nil
                failure = error.localizedDescription
            }
            loading = false
            pending = nil
        }
        pending = task
        await task.value
    }
}
