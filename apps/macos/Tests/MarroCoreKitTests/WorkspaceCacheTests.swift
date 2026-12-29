import Foundation
import Testing
@testable import MarroCoreKit

@MainActor
struct WorkspaceCacheTests {
    @Test func onlyThreeMostRecentlyVisitedScopesSurvive() {
        let pages = RecentPages<Int, PageSnapshot<Int>> { PageSnapshot() }
        let first = pages.page(for: 1)
        weak var second = pages.page(for: 2)
        _ = pages.page(for: 3)
        #expect(first === pages.page(for: 1))
        _ = pages.page(for: 4)
        #expect(second == nil)
        #expect(first === pages.page(for: 1))
    }

    @Test func cachedEmptyResultSurvivesFailureAndRetry() async {
        enum Failure: Error { case offline }
        let page = PageSnapshot<[Int]>()
        await page.load { [] }
        await page.load { [1] }
        #expect(page.value == [])
        await page.load(force: true) { [] }
        #expect(page.revision == 1)
        await page.load(force: true) { throw Failure.offline }
        #expect(page.failure != nil && page.value == [])
        await page.load { [2] }
        #expect(page.failure == nil && page.value == [2] && page.revision == 2)
    }

    @Test func joiningAndInvalidatingInFlightReads() async {
        let page = PageSnapshot<Int>()
        await page.load { 1 }
        let first = Task { await page.load(force: true) {
            try await Task.sleep(for: .milliseconds(50))
            return 2
        } }
        while !page.loading { await Task.yield() }
        #expect(page.value == 1)
        await page.load(force: true) { 99 }
        await first.value
        #expect(page.value == 2)
        let late = Task { await page.load(force: true) {
            try? await Task.sleep(for: .seconds(1))
            return 3
        } }
        while !page.loading { await Task.yield() }
        page.invalidate()
        await page.load { 4 }
        await late.value
        #expect(page.value == 4 && !page.loading)
    }
}

@Test @MainActor func manualSyncKeepsLastGoodSnapshotWhenCoreIsOffline() async {
    let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let cache = SnapshotCache(filePath: directory.appendingPathComponent("snapshot.json").path)
    var previous = MenuBarSnapshot.empty
    previous.hourTokens = 1234
    cache.apply(previous)

    let client = UnixSocketClient(socketPath: "/tmp/\(UUID().uuidString).sock")
    await cache.syncNow(using: client)
    #expect(cache.snapshot == previous)
    guard case .failed(let message) = cache.manualSync else {
        Issue.record("Expected a retryable sync error")
        return
    }
    #expect(!message.isEmpty)
    #expect(!message.contains(client.socketPath))
}
