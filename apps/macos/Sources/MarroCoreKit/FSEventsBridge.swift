import Foundation
import CoreServices
import Darwin

/// Native macOS FSEventStream recursive file watcher.
/// Uses a SINGLE kernel stream handle for all configured harness roots (0 kqueue FD explosion),
/// enforces bounded max-wait flush under continuous writes, retains unconfirmed paths across
/// transient IPC failures with exponential backoff, and triggers catch-up rescan on dropped events.
public final class FSEventsBridge: @unchecked Sendable {
    public typealias DeliveryHandler = @Sendable (_ paths: [String], _ needsFullRescan: Bool) async throws -> Void

    /// Thrown by a DeliveryHandler when only a subset of paths failed transiently
    /// (e.g. SQLite lock/busy) while healthy siblings succeeded and permanent corrupt files should not retry.
    public struct PartialDeliveryError: Error, Sendable {
        public let retryPaths: [String]
        public let needsFullRescan: Bool

        public init(retryPaths: [String], needsFullRescan: Bool = false) {
            self.retryPaths = retryPaths
            self.needsFullRescan = needsFullRescan
        }
    }

    private var roots: [String]
    private let debounceInterval: TimeInterval
    private let maxWaitInterval: TimeInterval
    private let initialRetryDelay: TimeInterval
    private let maxRetryDelay: TimeInterval
    private let maxPathRetries: Int
    private let onDeliver: DeliveryHandler
    private let queue = DispatchQueue(label: "com.aidoki.marro.fsevents", qos: .utility)

    private let liveWatches = LiveFileWatches()
    private var live = false
    private var streamRef: FSEventStreamRef?
    private var pendingPaths = Set<String>()
    private var pathRetryCounts: [String: Int] = [:]
    private var pendingFullRescan = false
    private var firstDirtyAt: Date?
    private var flushItem: DispatchWorkItem?
    private var inFlight = false
    private var retryDelay: TimeInterval
    private var stopped = false
    private let lock = NSLock()

    public init(
        roots: [String],
        debounceInterval: TimeInterval = 0.25,
        maxWaitInterval: TimeInterval = 0.9,
        initialRetryDelay: TimeInterval = 0.2,
        maxRetryDelay: TimeInterval = 3.0,
        maxPathRetries: Int = 12,
        onDeliver: @escaping DeliveryHandler
    ) {
        self.roots = Self.normalizeRoots(roots)
        self.debounceInterval = debounceInterval
        self.maxWaitInterval = maxWaitInterval
        self.initialRetryDelay = initialRetryDelay
        self.maxRetryDelay = maxRetryDelay
        self.maxPathRetries = maxPathRetries
        self.retryDelay = initialRetryDelay
        self.onDeliver = onDeliver
    }

    public convenience init(
        roots: [String],
        debounceInterval: TimeInterval = 0.25,
        maxWaitInterval: TimeInterval = 0.9,
        onPathsChanged: @escaping @Sendable ([String]) -> Void
    ) {
        self.init(
            roots: roots,
            debounceInterval: debounceInterval,
            maxWaitInterval: maxWaitInterval,
            onDeliver: { paths, _ in
                if !paths.isEmpty {
                    onPathsChanged(paths)
                }
            }
        )
    }

    deinit {
        stop()
    }

    /// Mirrors the source directory priorities used by Go Core before IPC is ready.
    public static func defaultHarnessRoots(env: [String: String] = ProcessInfo.processInfo.environment) -> [String] {
        let home = env["HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? NSHomeDirectory()
        var out: [String] = []

        let codex: String
        if let v = env["MARRO_CODEX_HOME"], !v.isEmpty {
            codex = v
        } else if let v = env["CODEX_HOME"], !v.isEmpty {
            codex = (v as NSString).appendingPathComponent("sessions")
        } else {
            codex = (home as NSString).appendingPathComponent(".codex/sessions")
        }

        let claude: String
        if let v = env["MARRO_CLAUDE_HOME"], !v.isEmpty {
            claude = v
        } else if let v = env["CLAUDE_CONFIG_DIR"], !v.isEmpty {
            claude = (v as NSString).appendingPathComponent("projects")
        } else {
            claude = (home as NSString).appendingPathComponent(".claude/projects")
        }

        let pi: String
        if let v = env["MARRO_PI_HOME"], !v.isEmpty {
            pi = v
        } else if let v = env["PI_CODING_AGENT_DIR"], !v.isEmpty {
            pi = (v as NSString).appendingPathComponent("sessions")
        } else {
            pi = (home as NSString).appendingPathComponent(".pi/agent/sessions")
        }

        // Watch the containing directory so both the database and its WAL are covered.
        let openCode: String
        if let v = env["MARRO_OPENCODE_DB"], !v.isEmpty {
            openCode = (v as NSString).deletingLastPathComponent
        } else if let v = env["XDG_DATA_HOME"], !v.isEmpty {
            openCode = (v as NSString).appendingPathComponent("opencode")
        } else {
            openCode = (home as NSString).appendingPathComponent(".local/share/opencode")
        }
        out.append(contentsOf: [codex, claude, pi, openCode])

        // Antigravity root priority: MARRO_AGY_HOME -> ANTIGRAVITY_HOME -> default primary (+ optional secondary).
        if let v = env["MARRO_AGY_HOME"]?.trimmingCharacters(in: .whitespacesAndNewlines), !v.isEmpty {
            out.append(v)
        } else if let v = env["ANTIGRAVITY_HOME"]?.trimmingCharacters(in: .whitespacesAndNewlines), !v.isEmpty {
            out.append(v)
        } else {
            let agyPrimary = (home as NSString).appendingPathComponent(".gemini/antigravity-cli")
            let agySecondary = (home as NSString).appendingPathComponent(".gemini/antigravity")
            out.append(agyPrimary)
            if FileManager.default.fileExists(atPath: agySecondary) {
                out.append(agySecondary)
            }
            let t3Providers = (home as NSString).appendingPathComponent(".t3/userdata/providers/antigravity")
            var isT3Dir: ObjCBool = false
            if FileManager.default.fileExists(atPath: t3Providers, isDirectory: &isT3Dir), isT3Dir.boolValue {
                out.append(t3Providers)
            }
        }
        return out
    }

    @discardableResult
    public func start() -> Bool {
        stopStreamOnly()
        lock.lock()
        stopped = false
        let currentRoots = roots
        lock.unlock()

        var watchPaths: [String] = []
        var seen = Set<String>()
        for root in currentRoots {
            let target = nearestExistingDir(for: root)
            if !target.isEmpty && !seen.contains(target) {
                seen.insert(target)
                watchPaths.append(target)
            }
        }
        guard !watchPaths.isEmpty else {
            requestCatchupRescan()
            return false
        }

        var context = FSEventStreamContext(
            version: 0,
            info: Unmanaged.passUnretained(self).toOpaque(),
            retain: nil,
            release: nil,
            copyDescription: nil
        )
        let flags = FSEventStreamCreateFlags(
            kFSEventStreamCreateFlagFileEvents |
            kFSEventStreamCreateFlagNoDefer |
            kFSEventStreamCreateFlagUseCFTypes
        )
        guard let stream = FSEventStreamCreate(
            kCFAllocatorDefault,
            { _, clientInfo, numEvents, eventPaths, eventFlags, _ in
                guard let clientInfo else { return }
                let bridge = Unmanaged<FSEventsBridge>.fromOpaque(clientInfo).takeUnretainedValue()
                let cfArray = Unmanaged<CFArray>.fromOpaque(eventPaths).takeUnretainedValue()
                var changed: [String] = []
                var droppedOrMustScan = false
                let rescanMask = FSEventStreamEventFlags(
                    kFSEventStreamEventFlagMustScanSubDirs |
                    kFSEventStreamEventFlagUserDropped |
                    kFSEventStreamEventFlagKernelDropped |
                    kFSEventStreamEventFlagRootChanged
                )
                for i in 0..<numEvents {
                    if (eventFlags[i] & rescanMask) != 0 {
                        droppedOrMustScan = true
                    }
                    if let raw = CFArrayGetValueAtIndex(cfArray, i) {
                        let path = Unmanaged<CFString>.fromOpaque(raw).takeUnretainedValue() as String
                        changed.append(path)
                    }
                }
                bridge.enqueue(changed, droppedOrMustScan: droppedOrMustScan)
            },
            &context,
            watchPaths as CFArray,
            FSEventStreamEventId(kFSEventStreamEventIdSinceNow),
            0.15,
            flags
        ) else {
            requestCatchupRescan()
            return false
        }
        FSEventStreamSetDispatchQueue(stream, queue)
        let started = FSEventStreamStart(stream)
        if !started {
            FSEventStreamInvalidate(stream)
            FSEventStreamRelease(stream)
            requestCatchupRescan()
            return false
        }
        streamRef = stream
        return true
    }

    /// Replaces watched roots (e.g. after querying Core's GET /v1/roots) and triggers a catch-up rescan.
    public func updateRoots(_ newRoots: [String]) {
        let normalized = Self.normalizeRoots(newRoots)
        lock.lock()
        let changed = Set(normalized) != Set(roots)
        if changed {
            roots = normalized
        }
        lock.unlock()
        if changed {
            _ = start()
        }
        requestCatchupRescan()
    }

    /// Marks that a catch-up rescan is needed (e.g. after IPC becomes ready or events were dropped).
    public func requestCatchupRescan() {
        lock.lock()
        guard !stopped else {
            lock.unlock()
            return
        }
        pendingFullRescan = true
        if firstDirtyAt == nil {
            firstDirtyAt = Date()
        }
        scheduleFlushLocked(delayOverride: nil)
        lock.unlock()
    }

    public func setLive(_ enabled: Bool, files: [String] = []) {
        lock.lock()
        live = enabled
        lock.unlock()
        if !enabled {
            queue.async { [liveWatches] in liveWatches.stop() }
        } else if !files.isEmpty {
            // Most recently written first from Core. Recheck the cursors once
            // to cover the gap between enabling watches and opening each file.
            enqueue(Array(files.prefix(16).reversed()))
        }
    }

    public func stop() {
        lock.lock()
        stopped = true
        live = false
        queue.async { [liveWatches] in liveWatches.stop() }
        flushItem?.cancel()
        flushItem = nil
        pendingPaths.removeAll()
        pathRetryCounts.removeAll()
        pendingFullRescan = false
        firstDirtyAt = nil
        lock.unlock()

        stopStreamOnly()
    }

    private func stopStreamOnly() {
        if let stream = streamRef {
            FSEventStreamStop(stream)
            FSEventStreamInvalidate(stream)
            FSEventStreamRelease(stream)
            streamRef = nil
        }
    }

    /// Exposed internally for deterministic testing of drop/max-wait/retry behavior without waiting on OS FSEvents.
    internal func enqueue(_ paths: [String], droppedOrMustScan: Bool = false) {
        lock.lock()
        guard !stopped else {
            lock.unlock()
            return
        }
        let currentRoots = roots
        let relevant = paths.filter { path in
            currentRoots.contains { root in
                path == root || path.hasPrefix(root + "/")
            }
        }
        guard !relevant.isEmpty || droppedOrMustScan else {
            lock.unlock()
            return
        }
        if live {
            queue.async { [weak self] in
                guard let self, self.lock.withLock({ self.live && !self.stopped }) else { return }
                for path in relevant {
                    self.liveWatches.observe(path, queue: self.queue) { [weak self] in self?.enqueue([$0]) }
                }
            }
        }
        for p in relevant {
            pendingPaths.insert(p)
            // Fresh file change resets retry budget for that path.
            pathRetryCounts[p] = 0
        }
        if droppedOrMustScan {
            pendingFullRescan = true
        }
        if firstDirtyAt == nil {
            firstDirtyAt = Date()
        }
        scheduleFlushLocked(delayOverride: nil)
        lock.unlock()
    }

    // Startup and dropped-event recovery should not wait for a quiet transcript.
    func batchDelay(elapsed: TimeInterval, live: Bool, rescan: Bool) -> TimeInterval {
        let maxWait = min(maxWaitInterval, rescan ? 1 : live ? 20 : maxWaitInterval)
        let debounce = min(debounceInterval, rescan ? 0.25 : live ? 8 : debounceInterval)
        return min(debounce, max(0, maxWait - elapsed))
    }

    private func scheduleFlushLocked(delayOverride: TimeInterval?) {
        guard !stopped, !inFlight else { return }
        let delay: TimeInterval
        if let delayOverride {
            delay = max(0.01, delayOverride)
        } else {
            let elapsed = firstDirtyAt.map { Date().timeIntervalSince($0) } ?? 0
            delay = batchDelay(elapsed: elapsed, live: live, rescan: pendingFullRescan)
        }
        flushItem?.cancel()
        let work = DispatchWorkItem { [weak self] in
            self?.beginFlush()
        }
        flushItem = work
        queue.asyncAfter(deadline: .now() + delay, execute: work)
    }

    private func beginFlush() {
        lock.lock()
        guard !stopped, !inFlight else {
            lock.unlock()
            return
        }
        let batch = Array(pendingPaths)
        let fullRescan = pendingFullRescan
        guard !batch.isEmpty || fullRescan else {
            firstDirtyAt = nil
            flushItem = nil
            lock.unlock()
            return
        }
        pendingPaths.removeAll()
        pathRetryCounts.removeAll()
        pendingFullRescan = false
        firstDirtyAt = nil
        flushItem = nil
        inFlight = true
        lock.unlock()

        Task.detached(priority: .utility) { [weak self] in
            guard let self else { return }
            do {
                try await self.onDeliver(batch, fullRescan)
                self.finishFlush(succeeded: true, deliveredPaths: batch, failedPaths: [], failedRescan: false, countAgainstPathBudget: false)
            } catch let partial as PartialDeliveryError {
                let retrySet = Set(partial.retryPaths)
                let succeededPaths = batch.filter { !retrySet.contains($0) }
                self.finishFlush(
                    succeeded: false,
                    deliveredPaths: succeededPaths,
                    failedPaths: partial.retryPaths,
                    failedRescan: partial.needsFullRescan,
                    countAgainstPathBudget: true
                )
            } catch {
                // Transport/socket errors (e.g. Core restarting) retry with capped backoff without consuming per-file retry budget.
                self.finishFlush(succeeded: false, deliveredPaths: [], failedPaths: batch, failedRescan: fullRescan, countAgainstPathBudget: false)
            }
        }
    }

    private func finishFlush(succeeded: Bool, deliveredPaths: [String], failedPaths: [String], failedRescan: Bool, countAgainstPathBudget: Bool) {
        lock.lock()
        inFlight = false
        guard !stopped else {
            lock.unlock()
            return
        }
        for p in deliveredPaths {
            pathRetryCounts.removeValue(forKey: p)
        }
        if succeeded {
            retryDelay = initialRetryDelay
            if !pendingPaths.isEmpty || pendingFullRescan {
                if firstDirtyAt == nil {
                    firstDirtyAt = Date()
                }
                scheduleFlushLocked(delayOverride: nil)
            }
        } else {
            var requeuedAny = false
            for p in failedPaths {
                if countAgainstPathBudget {
                    let nextCount = (pathRetryCounts[p] ?? 0) + 1
                    if nextCount <= maxPathRetries {
                        pathRetryCounts[p] = nextCount
                        pendingPaths.insert(p)
                        requeuedAny = true
                    } else {
                        pathRetryCounts.removeValue(forKey: p)
                    }
                } else {
                    pendingPaths.insert(p)
                    requeuedAny = true
                }
            }
            if failedRescan {
                pendingFullRescan = true
                requeuedAny = true
            }
            if requeuedAny || !pendingPaths.isEmpty || pendingFullRescan {
                if firstDirtyAt == nil {
                    firstDirtyAt = Date()
                }
                let delay = retryDelay
                retryDelay = min(retryDelay * 2.0, maxRetryDelay)
                scheduleFlushLocked(delayOverride: delay)
            } else {
                retryDelay = initialRetryDelay
            }
        }
        lock.unlock()
    }

    private static func normalizeRoots(_ rawRoots: [String]) -> [String] {
        var expanded: [String] = []
        var seen = Set<String>()
        for raw in rawRoots {
            let exp = ((raw as NSString).expandingTildeInPath as NSString).standardizingPath
            let canon = canonicalPath(exp)
            for candidate in [exp, canon] where !candidate.isEmpty && !seen.contains(candidate) {
                seen.insert(candidate)
                expanded.append(candidate)
            }
        }
        return expanded
    }

    private func nearestExistingDir(for path: String) -> String {
        var cur = FSEventsBridge.canonicalPath(path)
        var isDir: ObjCBool = false
        while !cur.isEmpty && cur != "/" {
            if FileManager.default.fileExists(atPath: cur, isDirectory: &isDir), isDir.boolValue {
                return cur
            }
            let parent = (cur as NSString).deletingLastPathComponent
            if parent == cur { break }
            cur = parent
        }
        return ""
    }

    /// Resolves symlinks via POSIX realpath() on the longest existing ancestor and appends any
    /// not-yet-created tail components. Unlike URL.resolvingSymlinksInPath() (which strips /private),
    /// realpath() matches macOS FSEventStream's exact kernel paths (/private/var, /private/tmp, etc.).
    public static func canonicalPath(_ path: String) -> String {
        let std = (path as NSString).standardizingPath
        if let resolved = posixRealpath(std) {
            return resolved
        }
        var tail: [String] = []
        var cur = std
        while !cur.isEmpty && cur != "/" {
            let name = (cur as NSString).lastPathComponent
            let parent = (cur as NSString).deletingLastPathComponent
            if parent == cur { break }
            tail.insert(name, at: 0)
            cur = parent
            if let resolved = posixRealpath(cur) {
                return tail.reduce(resolved) { ($0 as NSString).appendingPathComponent($1) }
            }
        }
        return std
    }

    private static func posixRealpath(_ path: String) -> String? {
        guard let cstr = Darwin.realpath(path, nil) else { return nil }
        defer { free(cstr) }
        return String(cString: cstr)
    }
}
