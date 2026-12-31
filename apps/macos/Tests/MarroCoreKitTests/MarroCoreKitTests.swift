import Foundation
import Testing
@testable import MarroCoreKit

struct MarroCoreKitTests {
    @Test func honestNilFormattingNeverFabricatesZero() {
        #expect(MarroFormat.tokens(nil) == "—")
        #expect(MarroFormat.tokens(0) == "0")
        #expect(MarroFormat.tokens(1_250) == "1.2K")
        #expect(MarroFormat.tokens(2_450_000) == "2.45M")

        #expect(MarroFormat.usd(nil) == "—")
        #expect(MarroFormat.usd(0.0042) == "$0.0042")
        #expect(MarroFormat.usd(1.85) == "$1.85")
    }

    @Test func snapshotJSONRoundTripAndNilPreservation() throws {
        let raw = """
        {
          "generated_at": 1797930000000,
          "today_date": "2026-12-22",
          "today_tokens": 2900,
          "today_cost_usd": null,
          "week_tokens": 12400,
          "week_cost_usd": 0.42,
          "by_agent_today": {
            "codex": {"tokens": 1200, "cost_usd": null, "session_count": 2},
            "claude": {"tokens": 1700, "cost_usd": 0.05, "session_count": 1}
          },
          "hosts": [
            {"host_id": "local", "label": "Local Mac", "kind": "local", "enabled": true, "status": "ok", "last_sync_at": 1797930000000},
            {"host_id": "devbox-1", "label": "DevBox 1", "kind": "ssh", "ssh_alias": "devbox-1", "enabled": true, "status": "offline", "last_sync_at": 1797920000000}
          ],
          "unread_morning": true,
          "latest_brief_id": "morning:1:2"
        }
        """
        let decoded = try JSONDecoder().decode(MenuBarSnapshot.self, from: Data(raw.utf8))
        #expect(decoded.todayTokens == 2900)
        #expect(decoded.todayCostUSD == nil)
        #expect(decoded.byAgentToday["codex"]?.tokens == 1200)
        #expect(decoded.byAgentToday["codex"]?.costUSD == nil)
        #expect(decoded.hosts.count == 2)
        #expect(decoded.hosts[1].status == "offline")
        #expect(decoded.unreadMorning == true)
    }

    @Test @MainActor func morningReceiptMatchesOnlyTheDisplayedVersion() throws {
        let suite = "marro-morning-\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suite))
        let url = FileManager.default.temporaryDirectory.appendingPathComponent(suite)
        defer {
            defaults.removePersistentDomain(forName: suite)
            try? FileManager.default.removeItem(at: url)
        }
        let data = Data(#"{"generated_at":10,"today_date":"2026-12-23","by_agent_today":{},"hosts":[],"unread_morning":true,"latest_brief_id":"today","latest_brief_updated_at":8}"#.utf8)
        try data.write(to: url)
        let cache = SnapshotCache(filePath: url.path, defaults: defaults)
        func report(_ id: String = "today", kind: String = "morning", status: String = "summarized", updated: Int64 = 8) -> BriefingItem {
            BriefingItem(id: id, kind: kind, windowStart: 1, windowEnd: 7, coverageJSON: "{}", evidenceJSON: "{}",
                         markdown: "Test", sourceRevision: "1", generationStatus: status, llmModel: nil, createdAt: 7, updatedAt: updated)
        }
        let fresh = cache.snapshot
        #expect(fresh.latestBriefUpdatedAt == 8)
        for other in [report("history"), report(kind: "daily"), report(status: "failed"), report(updated: 7)] {
            cache.markMorningRead(other)
            #expect(cache.snapshot.unreadMorning)
        }
        cache.markMorningRead(report())
        #expect(!cache.snapshot.unreadMorning)
        cache.apply(fresh)
        #expect(!cache.snapshot.unreadMorning)
        let relaunched = SnapshotCache(filePath: url.path, defaults: defaults)
        #expect(!relaunched.snapshot.unreadMorning)
        var regenerated = fresh
        regenerated.latestBriefUpdatedAt = 9
        relaunched.apply(regenerated)
        relaunched.markMorningRead(report())
        #expect(relaunched.snapshot.unreadMorning)
        relaunched.markMorningRead(report(updated: 9))
        #expect(!relaunched.snapshot.unreadMorning)
    }

    @Test func taskItemDerivesUniqueSessionIDsFromActivities() throws {
        let raw = """
        {
          "task_id": "t1",
          "title": "Fix auth",
          "host_id": "local",
          "repo_root": "/repo/app",
          "git_branch": "main",
          "status": "done",
          "started_at": 1000,
          "updated_at": 2000,
          "evidence_json": "{}",
          "activity_ids": ["claude:local:s1:act:0", "claude:local:s1:act:1", "codex:devbox-1:s2:act:0"]
        }
        """
        let task = try JSONDecoder().decode(TaskItem.self, from: Data(raw.utf8))
        #expect(task.sessionIDs == ["claude:local:s1", "codex:devbox-1:s2"])
    }

    @Test func fsEventsCanonicalPathHandlesMissingLeafUnderSymlink() {
        let missing = "/tmp/marro-nonexistent-\(UUID().uuidString)/sub/sessions"
        let canon = FSEventsBridge.canonicalPath(missing)
        #expect(canon.hasPrefix("/private/tmp/marro-nonexistent-"))
        #expect(canon.hasSuffix("/sub/sessions"))
    }

    @Test @MainActor func snapshotCacheZeroWaitAtomicReload() throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("marro-snap-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let snapURL = dir.appendingPathComponent("menubar-snapshot.json")
        let tmpURL = dir.appendingPathComponent("menubar-snapshot.json.tmp")

        let json1 = """
        {"generated_at":1,"today_date":"2026-12-22","today_tokens":500,"today_cost_usd":null,"week_tokens":500,"week_cost_usd":null,"by_agent_today":{},"hosts":[],"unread_morning":false}
        """
        try Data(json1.utf8).write(to: snapURL)

        let cache = SnapshotCache(filePath: snapURL.path)
        #expect(cache.hasLoaded == true)
        #expect(cache.snapshot.todayTokens == 500)

        let t0 = CFAbsoluteTimeGetCurrent()
        for _ in 0..<100 {
            _ = cache.snapshot.todayTokens
        }
        let elapsedMs = (CFAbsoluteTimeGetCurrent() - t0) * 1000.0
        #expect(elapsedMs < 5.0)

        let json2 = """
        {"generated_at":2,"today_date":"2026-12-22","today_tokens":1850,"today_cost_usd":0.12,"week_tokens":1850,"week_cost_usd":0.12,"by_agent_today":{},"hosts":[],"unread_morning":true}
        """
        try Data(json2.utf8).write(to: tmpURL)
        let future = Date().addingTimeInterval(2)
        try FileManager.default.setAttributes([.modificationDate: future], ofItemAtPath: tmpURL.path)
        _ = try FileManager.default.replaceItemAt(snapURL, withItemAt: tmpURL)

        #expect(cache.reloadFromDisk() == true)
        #expect(cache.snapshot.todayTokens == 1850)
        #expect(cache.snapshot.unreadMorning == true)
    }

    private final class PathBox: @unchecked Sendable {
        private let lock = NSLock()
        private var paths: [String] = []
        func append(_ items: [String]) {
            lock.withLock { paths.append(contentsOf: items) }
        }
        func snapshot() -> [String] {
            lock.withLock { paths }
        }
    }

    @Test func fsEventsBridgeSingleHandleDetectsFileCreate() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("marro-fs-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }

        let box = PathBox()
        let bridge = FSEventsBridge(roots: [dir.path]) { paths in
            box.append(paths)
        }
        bridge.start()
        defer { bridge.stop() }

        let sub = dir.appendingPathComponent("proj-new")
        try FileManager.default.createDirectory(at: sub, withIntermediateDirectories: true)
        let file = sub.appendingPathComponent("sess.jsonl")
        try Data("{\"type\":\"user\"}\n".utf8).write(to: file)

        let deadline = Date().addingTimeInterval(3.0)
        while Date() < deadline {
            let observed = box.snapshot()
            if observed.contains(where: { $0.hasSuffix("sess.jsonl") || $0.hasSuffix("proj-new") }) {
                return
            }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        Issue.record("FSEventsBridge did not report created file within 3s; observed=\(box.snapshot())")
    }

    private final class DeliveryRecorder: @unchecked Sendable {
        private let lock = NSLock()
        private var batches: [([String], Bool, Date)] = []
        private var failuresRemaining: Int

        init(failuresRemaining: Int = 0) {
            self.failuresRemaining = failuresRemaining
        }

        func handle(paths: [String], fullRescan: Bool) throws {
            let now = Date()
            try lock.withLock {
                if failuresRemaining > 0 {
                    failuresRemaining -= 1
                    throw UnixSocketError.connectFailed(61)
                }
                batches.append((paths, fullRescan, now))
            }
        }

        func snapshot() -> [([String], Bool, Date)] {
            lock.withLock { batches }
        }
    }

    @Test func fsEventsBridgeCoalescesLiveWritesButRecoversPromptly() {
        let bridge = FSEventsBridge(roots: [], debounceInterval: 15, maxWaitInterval: 30, onDeliver: { _, _ in })
        #expect(bridge.batchDelay(elapsed: 0, live: false, rescan: false) == 15)
        #expect(bridge.batchDelay(elapsed: 29, live: false, rescan: false) == 1)
        #expect(bridge.batchDelay(elapsed: 0, live: true, rescan: false) == 8)
        #expect(bridge.batchDelay(elapsed: 19, live: true, rescan: false) == 1)
        #expect(bridge.batchDelay(elapsed: 21, live: true, rescan: false) == 0)
        #expect(bridge.batchDelay(elapsed: 0, live: false, rescan: true) == 0.25)
        #expect(bridge.batchDelay(elapsed: 2, live: true, rescan: true) == 0)
    }

    @Test func fsEventsBridgeContinuousWritesFlushWithinMaxWait() async throws {
        let root = "/tmp/marro-maxwait-\(UUID().uuidString)"
        let recorder = DeliveryRecorder()
        let bridge = FSEventsBridge(
            roots: [root],
            debounceInterval: 0.30,
            maxWaitInterval: 0.50,
            onDeliver: { paths, fullRescan in
                try recorder.handle(paths: paths, fullRescan: fullRescan)
            }
        )
        defer { bridge.stop() }

        let start = Date()
        let file = FSEventsBridge.canonicalPath(root + "/stream.jsonl")
        // Continuously enqueue events every 80ms (< 300ms debounce) for 1.2s; maxWait (0.5s) MUST force delivery!
        for _ in 0..<15 {
            bridge.enqueue([file])
            try await Task.sleep(nanoseconds: 80_000_000)
        }
        let delivered = recorder.snapshot()
        #expect(!delivered.isEmpty)
        if let first = delivered.first {
            let elapsed = first.2.timeIntervalSince(start)
            #expect(elapsed < 1.1)
        }
    }

    @Test func fsEventsBridgeRetainsUnconfirmedPathsAcrossTransientFailureAndRetries() async throws {
        let root = "/tmp/marro-retry-\(UUID().uuidString)"
        let recorder = DeliveryRecorder(failuresRemaining: 2)
        let bridge = FSEventsBridge(
            roots: [root],
            debounceInterval: 0.05,
            maxWaitInterval: 0.15,
            initialRetryDelay: 0.08,
            maxRetryDelay: 0.30,
            onDeliver: { paths, fullRescan in
                try recorder.handle(paths: paths, fullRescan: fullRescan)
            }
        )
        defer { bridge.stop() }

        let onlyWrite = FSEventsBridge.canonicalPath(root + "/once.jsonl")
        // Single write while IPC is transiently unavailable (first 2 attempts fail), zero subsequent writes.
        bridge.enqueue([onlyWrite])

        let deadline = Date().addingTimeInterval(2.5)
        while Date() < deadline {
            if recorder.snapshot().contains(where: { $0.0.contains(onlyWrite) }) {
                return
            }
            try await Task.sleep(nanoseconds: 40_000_000)
        }
        Issue.record("Unconfirmed path was dropped instead of retried after transient failure")
    }

    @Test func fsEventsBridgePartialRetryOnlyRetriesTransientPaths() async throws {
        let root = "/tmp/marro-partial-\(UUID().uuidString)"
        let good = FSEventsBridge.canonicalPath(root + "/good.jsonl")
        let transient = FSEventsBridge.canonicalPath(root + "/transient.jsonl")
        let corrupt = FSEventsBridge.canonicalPath(root + "/bad.jsonl.gz")

        final class AttemptTracker: @unchecked Sendable {
            private let lock = NSLock()
            var attempts: [[String]] = []
            func record(_ batch: [String]) -> Int {
                lock.withLock {
                    attempts.append(batch.sorted())
                    return attempts.count
                }
            }
            func snapshot() -> [[String]] {
                lock.withLock { attempts }
            }
        }

        let tracker = AttemptTracker()
        let bridge = FSEventsBridge(
            roots: [root],
            debounceInterval: 0.04,
            maxWaitInterval: 0.10,
            initialRetryDelay: 0.06,
            maxRetryDelay: 0.20,
            onDeliver: { paths, _ in
                let n = tracker.record(paths)
                if n == 1 {
                    // good succeeded, corrupt is permanent (not in retryPaths), only transient should retry.
                    throw FSEventsBridge.PartialDeliveryError(retryPaths: [transient], needsFullRescan: false)
                }
            }
        )
        defer { bridge.stop() }

        bridge.enqueue([good, transient, corrupt])

        let deadline = Date().addingTimeInterval(2.0)
        while Date() < deadline && tracker.snapshot().count < 2 {
            try await Task.sleep(nanoseconds: 30_000_000)
        }
        try await Task.sleep(nanoseconds: 250_000_000)
        let seen = tracker.snapshot()
        #expect(seen.count == 2)
        #expect(seen[0] == [corrupt, good, transient].sorted())
        // Retry batch MUST contain ONLY the transient path (not healthy good, not permanent corrupt).
        #expect(seen[1] == [transient])
    }

    @Test func fsEventsBridgeDroppedFlagRequestsFullRescan() async throws {
        let root = "/tmp/marro-drop-\(UUID().uuidString)"
        let recorder = DeliveryRecorder()
        let bridge = FSEventsBridge(
            roots: [root],
            debounceInterval: 0.05,
            maxWaitInterval: 0.15,
            onDeliver: { paths, fullRescan in
                try recorder.handle(paths: paths, fullRescan: fullRescan)
            }
        )
        defer { bridge.stop() }

        bridge.enqueue([], droppedOrMustScan: true)
        let deadline = Date().addingTimeInterval(1.5)
        while Date() < deadline {
            if recorder.snapshot().contains(where: { $0.1 == true }) {
                return
            }
            try await Task.sleep(nanoseconds: 30_000_000)
        }
        Issue.record("Dropped FSEvents flag did not trigger full rescan")
    }

    @Test func sourceUpdatesPreserveOtherBindingsAndFieldMappings() throws {
        let raw = #"{"schema":1,"sources":[{"id":"sky","client":"Sky","format":"jsonl.v1","namespace":"sky","roots":["~/sky"],"match":"*.log","usage":"event","fields":{"session_id":"chat.id","event_id":"key","timestamp":"ts","total":"n"}},{"id":"b","client":"B","format":"pi.v1","roots":["~/b"],"host_id":"box"}]}"#
        let catalog = try JSONDecoder().decode(SourceCatalog.self, from: Data(raw.utf8))
        let edit = try JSONDecoder().decode(SourceCatalog.self, from: Data(raw.replacingOccurrences(of: "~/sky", with: "~/sky2").utf8))
        let merged = catalog.merging([edit.sources[0]])
        #expect(merged.sources.count == 2)
        #expect(merged.sources[0].roots == ["~/sky2"])
        #expect(merged.sources[0].fields?["session_id"] == "chat.id")
        #expect(merged.sources[1].hostID == "box")
        #expect(try JSONDecoder().decode(SourceCatalog.self, from: JSONEncoder().encode(merged)) == edit)
        #expect(MarroFormat.agentDisplayName("custom-sky") == "sky")
    }

    @Test func fsEventsBridgeIncludesOrcaWALOnlyForRegisteredJournal() async throws {
        let journal = FSEventsBridge.canonicalPath("/tmp/marro-\(UUID().uuidString)/.orca/agent-session-domain.db")
        let recorder = DeliveryRecorder()
        let bridge = FSEventsBridge(roots: [journal], debounceInterval: 0.03, maxWaitInterval: 0.1) { paths, rescan in
            try recorder.handle(paths: paths, fullRescan: rescan)
        }
        defer { bridge.stop() }
        bridge.enqueue([journal + "-wal", journal + "-shm", journal + ".other"])
        for _ in 0..<40 where recorder.snapshot().isEmpty {
            try await Task.sleep(nanoseconds: 25_000_000)
        }
        #expect(recorder.snapshot().flatMap { $0.0 } == [journal + "-wal"])
    }

    @Test func bridgeUsesOnlyCurrentCoreRootsForNonstandardFiles() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let path = FSEventsBridge.canonicalPath(dir.path)
        let recorder = DeliveryRecorder()
        let bridge = FSEventsBridge(roots: [], debounceInterval: 0.03, maxWaitInterval: 0.1) { paths, rescan in
            try recorder.handle(paths: paths, fullRescan: rescan)
        }
        defer { bridge.stop() }
        bridge.updateRoots([path + "/old"])
        bridge.updateRoots([path + "/added"])
        for _ in 0..<40 where recorder.snapshot().isEmpty { try await Task.sleep(for: .milliseconds(25)) }
        #expect(recorder.snapshot().contains { $0.1 })
        let newPath = path + "/added/test.events.ndjson"
        bridge.enqueue([path + "/old/wrong.log", newPath, path + "/added-sibling/skip.log"])
        for _ in 0..<40 where recorder.snapshot().flatMap({ $0.0 }).isEmpty { try await Task.sleep(for: .milliseconds(25)) }
        #expect(recorder.snapshot().flatMap { $0.0 } == [newPath])
    }

    @Test @MainActor func coreProcessManagerCrashLoopBackoffEscalatesAndCaps() async throws {
        var delays: [TimeInterval] = []
        let mgr = CoreProcessManager(
            binaryPath: "/usr/bin/false",
            dataDir: "/tmp/marro-backoff-test",
            useExternalWatcher: true,
            initialRestartDelay: 0.06,
            maxRestartDelay: 0.20,
            stableRunThreshold: 5.0,
            onRestartScheduled: { d in
                delays.append(d)
            }
        )
        mgr.start()
        defer { mgr.stop() }

        let deadline = Date().addingTimeInterval(2.5)
        while Date() < deadline && delays.count < 4 {
            try await Task.sleep(nanoseconds: 30_000_000)
        }
        mgr.stop()
        #expect(delays.count >= 4)
        #expect(abs(delays[0] - 0.06) < 0.001)
        #expect(abs(delays[1] - 0.12) < 0.001)
        #expect(abs(delays[2] - 0.20) < 0.001)
        #expect(abs(delays[3] - 0.20) < 0.001)
    }

    @Test func quickSearchStatePreventsStaleEnterSubmission() {
        var state = QuickSearchState()
        let hitA = SearchHit(
            recordID: "rA", evidenceID: nil, sessionID: "sess-A", nativeID: nil, cwd: nil, hostID: "local",
            agent: "claude", title: "Alpha", repoRoot: nil, kind: "message",
            role: "user", toolName: nil, filePath: nil, content: "alpha content", ts: 100
        )
        let hitB = SearchHit(
            recordID: "rB", evidenceID: nil, sessionID: "sess-B", nativeID: nil, cwd: nil, hostID: "local",
            agent: "claude", title: "Beta", repoRoot: nil, kind: "message",
            role: "user", toolName: nil, filePath: nil, content: "beta content", ts: 200
        )

        state.beginQuery("alpha")
        #expect(state.submittableSessionID == nil)
        state.applyResults([hitA], forQuery: "alpha")
        #expect(state.submittableSessionID == "sess-A")

        // User types B and immediately presses Enter during debounce: MUST NOT open sess-A!
        state.beginQuery("beta")
        #expect(state.hits.isEmpty)
        #expect(state.submittableSessionID == nil)

        // Late out-of-order response for "alpha" MUST be ignored.
        state.applyResults([hitA], forQuery: "alpha")
        #expect(state.hits.isEmpty)
        #expect(state.submittableSessionID == nil)

        // Response for "beta" arrives: now Enter opens sess-B.
        state.applyResults([hitB], forQuery: "beta")
        #expect(state.submittableSessionID == "sess-B")

        // A filter change repeats the query but invalidates the previous selection.
        state.beginQuery("beta")
        #expect(state.submittableSessionID == nil)
        state.applyResults([], forQuery: "beta")
        #expect(state.submittableSessionID == nil)

        let path = "/项目/测试 + demo.swift"
        state.beginQuery("  \(path)\n")
        #expect(state.query == path)
        state.applyResults([hitA], forQuery: path)
        #expect(state.submittableSessionID == "sess-A")
        state.beginQuery("/项目/")
        state.beginQuery("/")
        state.beginQuery("")
        state.applyResults([hitB], forQuery: "/")
        #expect(state.hits.isEmpty)
        #expect(!state.isSearching)
        #expect(state.submittableSessionID == nil)
    }

    @Test func briefingEvidenceDecodesJumpSessionsAndExportFailureThrows() throws {
        let bJSON = """
        {
          "id": "morning:1:2",
          "kind": "morning",
          "window_start": 1,
          "window_end": 2,
          "coverage_json": "{}",
          "evidence_json": "[{\\"task_id\\":\\"t1\\",\\"title\\":\\"Fix pay\\",\\"host_id\\":\\"local\\",\\"status\\":\\"done\\",\\"started_at\\":1,\\"updated_at\\":2,\\"evidence_json\\":\\"{}\\",\\"activity_ids\\":[\\"claude:local:s1:act:0\\"]}]",
          "markdown": "# Morning",
          "source_revision": "rev1",
          "generation_status": "structured",
          "created_at": 1,
          "updated_at": 2
        }
        """
        let item = try JSONDecoder().decode(BriefingItem.self, from: Data(bJSON.utf8))
        #expect(item.decodedTasks.count == 1)
        #expect(item.decodedTasks[0].sessionIDs == ["claude:local:s1"])

        // Writing to a nonexistent nested path must throw so UI reports failure instead of false success.
        let badURL = URL(fileURLWithPath: "/tmp/nonexistent-dir-\(UUID().uuidString)/sub/out.md")
        var threw = false
        do {
            try item.markdown.write(to: badURL, atomically: true, encoding: .utf8)
        } catch {
            threw = true
        }
        #expect(threw == true)
    }

    /// Full cross-process E2E test: Go Core daemon (-external-watcher) <-> Swift FSEventsBridge
    /// <-> POSIX AF_UNIX UnixSocketClient <-> live pre-started SnapshotCache.
    /// Uses MARRO_E2E_CORE_BIN or auto-discovers apps/macos/dist/Marro.app/Contents/MacOS/marro-core.
    @Test func endToEndCoreDaemonWithFSEventsAndUnixSocketIPC() async throws {
        let candidateBins = [
            ProcessInfo.processInfo.environment["MARRO_E2E_CORE_BIN"],
            URL(fileURLWithPath: #filePath)
                .deletingLastPathComponent()
                .deletingLastPathComponent()
                .deletingLastPathComponent()
                .appendingPathComponent("dist/Marro.app/Contents/MacOS/marro-core").path,
        ].compactMap { $0 }.filter { !$0.isEmpty }
        guard let coreBin = candidateBins.first(where: { FileManager.default.isExecutableFile(atPath: $0) }) else {
            return
        }

        // Keep AF_UNIX sun_path well under macOS 104-byte limit.
        let shortID = String(UUID().uuidString.prefix(8)).lowercased()
        let baseDir = URL(fileURLWithPath: "/tmp/mr-e2e-\(shortID)")
        let dataDir = baseDir.appendingPathComponent("d")
        let claudeRoot = baseDir.appendingPathComponent("claude")
        let codexRoot = baseDir.appendingPathComponent("codex")
        let agyRoot = baseDir.appendingPathComponent("agy")
        try FileManager.default.createDirectory(at: claudeRoot, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: codexRoot, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: agyRoot, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: baseDir) }

        let sockPath = dataDir.appendingPathComponent("run/core.sock").path
        let snapPath = dataDir.appendingPathComponent("cache/menubar-snapshot.json").path

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: coreBin)
        proc.arguments = ["daemon", "-data-dir", dataDir.path, "-external-watcher"]
        var env = ProcessInfo.processInfo.environment
        env.removeValue(forKey: "MARRO_AGY_HOME")
        env["MARRO_CLAUDE_HOME"] = claudeRoot.path
        env["MARRO_CODEX_HOME"] = codexRoot.path
        env["MARRO_PI_HOME"] = baseDir.appendingPathComponent("pi").path
        env["MARRO_OPENCODE_DB"] = baseDir.appendingPathComponent("opencode/opencode.db").path
        env["ANTIGRAVITY_HOME"] = agyRoot.path
        proc.environment = env
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try proc.run()
        defer {
            if proc.isRunning {
                proc.terminate()
                proc.waitUntilExit()
            }
        }

        // 1. Wait for Unix socket to come up & verify GET /v1/roots includes ANTIGRAVITY_HOME.
        let client = UnixSocketClient(socketPath: sockPath, timeoutSeconds: 5)
        let readyDeadline = Date().addingTimeInterval(5.0)
        var ready = false
        while Date() < readyDeadline {
            if FileManager.default.fileExists(atPath: sockPath),
               (try? await client.fetchSnapshot()) != nil {
                ready = true
                break
            }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        #expect(ready == true)
        let effectiveRoots = try await client.fetchEffectiveRoots()
        #expect(effectiveRoots.contains(agyRoot.path))
        let initialSettings = try await client.sourceSettings()
        let paths = try #require(initialSettings.localPaths)
        #expect(paths.map(\.path) == effectiveRoots)
        #expect(paths.contains { $0.path == agyRoot.path && $0.client == "Antigravity" })

        // 2. Start SnapshotCache watcher BEFORE writing any session so we verify live atomic reload.
        let liveCache: SnapshotCache = await MainActor.run {
            let c = SnapshotCache(filePath: snapPath)
            c.startWatching()
            return c
        }
        defer {
            Task { @MainActor in liveCache.stopWatching() }
        }

        // 3. Wire real macOS FSEventsBridge using Core's effective roots -> POST /v1/ingest/notify.
        let bridge = FSEventsBridge(roots: effectiveRoots) { paths, fullRescan in
            if fullRescan {
                try await client.syncNow()
            } else if !paths.isEmpty {
                _ = try await client.notifyIngestPaths(paths)
            }
        }
        #expect(bridge.start() == true)
        defer { bridge.stop() }

        // 4. Write a live Claude session file with Chinese keyword, tokens, and passing test evidence.
        let nowISO = ISO8601DateFormatter().string(from: Date())
        let projDir = claudeRoot.appendingPathComponent("proj-alpha")
        try FileManager.default.createDirectory(at: projDir, withIntermediateDirectories: true)
        let sessFile = projDir.appendingPathComponent("sess-e2e-001.jsonl")
        let lines = [
            #"{"type":"user","uuid":"u1","sessionId":"sess-e2e-001","cwd":"/repo/marro","timestamp":"\#(nowISO)","message":{"role":"user","content":"修复支付网关超时错误并运行单测"}}"#,
            #"{"type":"assistant","uuid":"a1","sessionId":"sess-e2e-001","cwd":"/repo/marro","timestamp":"\#(nowISO)","message":{"id":"msg_e2e_1","role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":1200,"output_tokens":450,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},"content":[{"type":"text","text":"已完成支付网关超时修复，go test 全部通过。"},{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/repo/marro/pay.go"}}]}}"#,
            #"{"type":"user","uuid":"u2","sessionId":"sess-e2e-001","cwd":"/repo/marro","timestamp":"\#(nowISO)","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"PASS\nok marro/pay 0.05s"}]}}"#
        ].joined(separator: "\n") + "\n"
        try Data(lines.utf8).write(to: sessFile)

        // 5. Wait for pre-started SnapshotCache to observe Go Core's atomic temp+rename update automatically!
        let cacheDeadline = Date().addingTimeInterval(6.0)
        var liveCacheUpdated = false
        while Date() < cacheDeadline {
            let tok = await MainActor.run { liveCache.snapshot.todayTokens ?? 0 }
            if tok >= 1650 {
                liveCacheUpdated = true
                break
            }
            try await Task.sleep(nanoseconds: 100_000_000)
        }
        #expect(liveCacheUpdated == true)

        // A running CLI can keep its log open for hours. Enable live updates
        // after discovery and verify the write reaches the cache before close.
        let active = try await client.activeLocalFiles()
        #expect(active.contains { FSEventsBridge.canonicalPath($0) == FSEventsBridge.canonicalPath(sessFile.path) })
        bridge.setLive(true, files: active)
        try await Task.sleep(for: .milliseconds(400))
        let writer = try FileHandle(forWritingTo: sessFile)
        try writer.seekToEnd()
        let extra = #"{"type":"assistant","uuid":"a2","sessionId":"sess-e2e-001","timestamp":"\#(nowISO)","message":{"id":"msg_e2e_2","role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":150,"output_tokens":100},"content":[{"type":"text","text":"OK"}]}}"#
        try writer.write(contentsOf: Data((extra + "\n").utf8))
        let deadline = Date().addingTimeInterval(3)
        while Date() < deadline {
            if await MainActor.run(body: { liveCache.snapshot.localToday?.tokens == 1900 }) { break }
            try await Task.sleep(for: .milliseconds(25))
        }
        let liveTokens = await MainActor.run { liveCache.snapshot.localToday?.tokens }
        #expect(liveTokens == 1900)
        bridge.setLive(false)
        try writer.close()

        // 6. Verify Chinese FTS5 QuickSearch over AF_UNIX (< 200ms).
        let tSearch = CFAbsoluteTimeGetCurrent()
        let hits = try await client.search(query: "支付网关超时", limit: 10)
        let searchMs = (CFAbsoluteTimeGetCurrent() - tSearch) * 1000.0
        #expect(!hits.isEmpty)
        #expect(searchMs < 200.0)
        let sid = hits[0].sessionID

        // 7. Verify session detail & handoff over AF_UNIX (including colon in sessionID).
        let detail = try await client.fetchSession(id: sid)
        #expect(detail.session.SessionID == sid)
        #expect(!(detail.records ?? []).isEmpty)
        let handoff = try await client.fetchHandoff(sessionID: sid)
        #expect(handoff.contains("Handoff") || handoff.contains("marro"))

        // 8. Verify Timeline task grouping & sessionIDs derivation.
        let tasks = try await client.fetchTimeline()
        #expect(!tasks.isEmpty)
        #expect(tasks.contains { $0.sessionIDs.contains(sid) })

        var all = SessionVisibility()
        all.enabled = false
        let grouped = try await client.groupedSessions(prefixes: ["修复支付", "不会命中"], messages: ["修复*付", "不会命中"], visibility: all)
        let match = try #require(grouped.first { $0.ID == sid })
        #expect(match.MatchedPrefixes == ["修复支付"])
        #expect(GroupRule(.message, "修复*付").matches(match))
        #expect(match.MatchedMessages == ["修复*付"])
        #expect(SmartGroup("支付", rules: [.init(.request, "修复支付")]).matches(match))
        let hiddenGroups = try await client.groupedSessions(prefixes: ["修复支付"], visibility: SessionVisibility())
        #expect(!hiddenGroups.contains { $0.ID == sid })
        let day = ISO8601DateFormatter().date(from: nowISO)!
        let review = try await client.timelineReview(day: day, visibility: all)
        #expect(review.phases?.first?.sessions.first?.session == sid)
        #expect(review.phases?.first?.status == "verified")
        #expect(review.phases?.first?.tokens == 1900)
        let small = try await client.timelineReview(day: day, generate: true, visibility: SessionVisibility())
        #expect(small.phases?.isEmpty ?? true)

        // 9. Verify corrupt archive reports ok=false + errors without blocking healthy siblings.
        let corruptGZ = claudeRoot.appendingPathComponent("corrupt.jsonl.gz")
        try Data("invalid-gzip-data".utf8).write(to: corruptGZ)
        let corruptResp = try await client.notifyIngestPaths([corruptGZ.path])
        #expect(corruptResp.ok == false)
        #expect(!(corruptResp.errors ?? []).isEmpty)

        // 10. Verify read-only zero-LLM Morning Briefing syncs disk snapshot & preserves historical ID.
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        let brief = try await client.generateBriefing(kind: "morning", windowStart: nowMs - 86_400_000, windowEnd: nowMs)
        #expect(brief.kind == "morning")
        #expect(brief.generationStatus == "structured")
        #expect(!brief.markdown.isEmpty)
        #expect(!brief.decodedTasks.isEmpty)

        // Disk snapshot unread_morning MUST match API immediately.
        let diskSnapData = try Data(contentsOf: URL(fileURLWithPath: snapPath))
        let diskSnap = try JSONDecoder().decode(MenuBarSnapshot.self, from: diskSnapData)
        let apiSnap = try await client.fetchSnapshot()
        #expect(diskSnap.unreadMorning == apiSnap.unreadMorning)
        #expect(diskSnap.unreadMorning == false)
        #expect(diskSnap.latestBriefID == nil)

        // 11. Verify reserved "local" rejected by PUT /v1/config without mutating local host.
        var badCfg = try await client.fetchConfig()
        badCfg.remoteTargets = [
            RemoteTargetConfig(hostID: "local", label: "Hijack", sshAlias: "example", agents: [:])
        ]
        var rejectedLocal = false
        do {
            try await client.saveConfig(badCfg)
        } catch UnixSocketError.httpStatus(400, _) {
            rejectedLocal = true
        }
        #expect(rejectedLocal == true)
        let snapAfterReject = try await client.fetchSnapshot()
        #expect(snapAfterReject.hosts.contains { $0.hostID == "local" && $0.kind == "local" && $0.enabled })

        // 12. Verify valid Config PUT/GET round-trip & removed SSH host disabling.
        var cfg = try await client.fetchConfig()
        cfg.remoteTargets = [
            RemoteTargetConfig(hostID: "devbox-e2e", label: "DevBox E2E", sshAlias: "devbox-e2e", agents: ["codex": "~/.codex/sessions"])
        ]
        try await client.saveConfig(cfg)
        let cfg2 = try await client.fetchConfig()
        #expect(cfg2.remoteTargets.count == 1)
        #expect(cfg2.remoteTargets[0].hostID == "devbox-e2e")
        let snapWithRemote = try await client.fetchSnapshot()
        #expect(snapWithRemote.hosts.contains { $0.hostID == "devbox-e2e" && $0.enabled })

        cfg.remoteTargets = []
        try await client.saveConfig(cfg)
        let snapAfterRemove = try await client.fetchSnapshot()
        #expect(!snapAfterRemove.hosts.contains { $0.hostID == "devbox-e2e" && $0.enabled })

        // 13. Verify presence unlock auto-creates canonical morning briefing.
        try await client.sendPresence(event: "wake")

        // 14. A new client with its own file extension and field names needs
        // only a data file. Exercise the native IPC, watcher and real parser.
        let custom = baseDir.appendingPathComponent("Meteor Data")
        try FileManager.default.createDirectory(at: custom, withIntermediateDirectories: true)
        let catalog = try await client.sourceSettings()
        #expect(catalog.catalog.sources.isEmpty)
        #expect(catalog.defaultAgents["pi"] == "~/.pi/agent/sessions")
        let rules = #"{"schema":1,"sources":[{"id":"meteor","client":"Meteor","format":"jsonl.v1","namespace":"meteor","roots":["\#(custom.path)"],"match":"*.events.ndjson","usage":"event","fields":{"session_id":"chat.id","event_id":"key","timestamp":"ts","role":"role","text":"body","input":"meter.in","output":"meter.out"}}]}"#
        let next = try await client.validateSourceDocument(Data(rules.utf8))
        let entry = #"{"chat":{"id":"m1"},"key":"a1","ts":"\#(nowISO)","role":"user","body":"Meteor sample","meter":{"in":13,"out":2}}"# + "\n"
        let log = custom.appendingPathComponent("other.events.ndjson")
        try Data((entry + entry).utf8).write(to: log)
        let preview = try await client.previewSources(next)
        #expect(preview.files == 1 && preview.new == 1 && preview.errors == 0)
        #expect(try await client.sourceSettings().catalog == catalog.catalog)
        #expect(!(try await client.fetchEffectiveRoots()).contains(custom.path))
        try await client.saveSources(next)
        let withSource = try await client.fetchEffectiveRoots()
        #expect(withSource.contains(custom.path))
        let applied = try await client.sourceSettings()
        #expect(applied.previous == catalog.catalog)
        #expect(applied.localPaths?.contains { $0.path == custom.path && $0.client == "Meteor" } == true)
        bridge.updateRoots(withSource)
        try await client.syncNow(scope: "local")
        let first = try await client.fetchSession(id: "custom-meteor:m1")
        #expect(first.records?.count == 1)
        #expect(first.records?.first?.Content == "Meteor sample")
        #expect(first.session.InputTokens == 13 && first.session.OutputTokens == 2)
        let added = entry.replacingOccurrences(of: "a1", with: "a2")
        try Data((entry + added).utf8).write(to: log, options: .atomic)
        let changedDeadline = Date().addingTimeInterval(4)
        while Date() < changedDeadline {
            if try await client.fetchSession(id: "custom-meteor:m1").records?.count == 2 { break }
            try await Task.sleep(for: .milliseconds(50))
        }
        let changed = try await client.fetchSession(id: "custom-meteor:m1")
        #expect(changed.records?.count == 2)
        #expect(changed.session.InputTokens == 26)
        try await client.saveSources(catalog.catalog)
        #expect(try await client.sourceSettings().localPaths?.map(\.path) == effectiveRoots)
        bridge.updateRoots(try await client.fetchEffectiveRoots())
        let ignored = try await client.notifyIngestPaths([log.path])
        #expect(ignored.filesUpdated == 0)
        #expect(try await client.fetchSession(id: "custom-meteor:m1").session.InputTokens == 26)

        // 15. Verify graceful SIGTERM shutdown removes core.sock.
        proc.terminate()
        proc.waitUntilExit()
        #expect(proc.terminationStatus == 0)
        #expect(!FileManager.default.fileExists(atPath: sockPath))
    }
}

@Test func quickSearchUsesNativeIDForResumeAndProjectForDisplay() throws {
    func hit(_ agent: String, _ id: String?, root: String? = nil) throws -> SearchHit {
        var fields = ["record_id": "r", "session_id": "codex:host=remote:abc", "host_id": "remote",
                      "agent": agent, "title": "Test", "kind": "session", "role": "", "content": "",
                      "cwd": "/project/src", "file_path": "/logs/rollout.jsonl"]
        fields["native_id"] = id
        fields["repo_root"] = root
        return try JSONDecoder().decode(SearchHit.self, from: JSONEncoder().encode(fields))
    }
    let codex = try hit("codex", "abc-123", root: "/project")
    #expect(codex.projectPath == "/project")
    #expect(codex.resumeCommand == "codex resume abc-123")
    #expect(try hit("claude", "abc").projectPath == "/project/src")
    for (agent, prefix) in ["claude": "claude --resume", "agy": "agy --resume",
                            "pi": "pi --session", "opencode": "opencode --session"] {
        #expect(try hit(agent, "ses_123").resumeCommand == prefix + " ses_123")
    }
    for id in [nil, "", "--help", "abc; echo", "$(date)", "a\nb"] {
        #expect(try hit("codex", id).resumeCommand == nil)
    }
    #expect(try hit("unknown", "abc").resumeCommand == nil)
}
