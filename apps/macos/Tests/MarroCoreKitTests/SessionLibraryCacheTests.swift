import Testing
@testable import MarroCoreKit

@MainActor
struct SessionLibraryCacheTests {
    @Test func switchingViewsReusesOnlyCompatibleResults() async throws {
        let cache = SessionLibraryCache()
        var visibility = SessionVisibility()
        var calls = 0
        func visit(_ prefixes: [String]? = nil, refresh: Bool = false) async throws {
            _ = try await cache.load(visibility: visibility, prefixes: prefixes, refresh: refresh) {
                calls += 1
                return []
            }
        }
        try await visit()
        try await visit()
        try await visit([])
        try await visit()
        try await visit([])
        #expect(calls == 2)
        try await visit(["new"])
        visibility.minimum += 1
        try await visit(["new"])
        try await visit()
        #expect(calls == 5)
        try await visit(refresh: true)
        try await visit(["new"])
        #expect(calls == 7)
    }

    @Test func overlappingVisitsShareOneRead() async throws {
        let cache = SessionLibraryCache()
        var calls = 0
        func visit() async throws {
            _ = try await cache.load(visibility: .init(), prefixes: nil, refresh: false) {
                calls += 1
                await Task.yield()
                return []
            }
        }
        let first = Task { try await visit() }
        try await visit()
        try await first.value
        #expect(calls == 1)
    }

    @Test func expiredAndFailedReadsAreRetried() async throws {
        enum Failure: Error { case offline }
        var calls = 0
        for cache in [SessionLibraryCache(), SessionLibraryCache(lifetime: .zero)] {
            var fail = true
            for _ in 0..<3 {
                do {
                    _ = try await cache.load(visibility: .init(), prefixes: nil, refresh: false) {
                        calls += 1
                        if fail { throw Failure.offline }
                        return []
                    }
                } catch Failure.offline {
                    fail = false
                }
            }
        }
        #expect(calls == 5)
    }

    @Test func staleRowsAppearBeforeRefreshAndSurviveFailure() async throws {
        enum Failure: Error { case offline }
        let cache = SessionLibraryCache(lifetime: .zero)
        let old = SmartGroupTests().sample("/old")
        let new = SmartGroupTests().sample("/new")
        _ = try await cache.load(visibility: .init(), prefixes: [], refresh: false) { [old] }
        var shown = [String]()
        do {
            _ = try await cache.load(visibility: .init(), prefixes: [], refresh: true, onStale: {
                shown.append(contentsOf: $0.map(\.Project))
            }) {
                #expect(shown == ["/old"])
                throw Failure.offline
            }
            Issue.record("Expected refresh error")
        } catch Failure.offline {}
        let result = try await cache.load(visibility: .init(), prefixes: [], refresh: false, onStale: {
            shown.append(contentsOf: $0.map(\.Project))
        }) { [new] }
        #expect(shown == ["/old", "/old"])
        #expect(result.first?.Project == "/new")
        var changed = SessionVisibility()
        changed.minimum += 1
        _ = try await cache.load(visibility: changed, prefixes: [], refresh: false, onStale: { _ in
            Issue.record("Reused rows across visibility settings")
        }) { [] }
        _ = try await cache.load(visibility: changed, prefixes: ["other"], refresh: false, onStale: { _ in
            Issue.record("Reused rows across prefix sets")
        }) { [] }
    }

    @Test func lateReadCannotRestorePreviousVisibility() async throws {
        let cache = SessionLibraryCache()
        var changed = SessionVisibility()
        changed.minimum += 1
        let current = SmartGroupTests().sample("/current")
        do {
            _ = try await cache.load(visibility: .init(), prefixes: nil, refresh: false) {
                _ = try await cache.load(visibility: changed, prefixes: nil, refresh: false) { [current] }
                return []
            }
            Issue.record("Obsolete result reached the view")
        } catch is CancellationError {}
        let rows = try await cache.load(visibility: changed, prefixes: nil, refresh: false) {
            Issue.record("Late read replaced the current snapshot")
            return []
        }
        #expect(rows.first?.Project == "/current")
    }
}
