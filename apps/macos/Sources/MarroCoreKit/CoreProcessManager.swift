import Foundation
import Darwin

/// Supervises the bundled or sibling Go Core daemon (`marro daemon -external-watcher`)
/// with graceful SIGTERM shutdown on app termination and bounded crash restart backoff.
/// Backoff delay only resets after the daemon stays healthy for `stableRunThreshold`.
@MainActor
public final class CoreProcessManager: ObservableObject {
    @Published public private(set) var isRunning = false
    @Published public private(set) var lastError: String?
    @Published public private(set) var diagnostic: String?

    private let binaryPath: String
    private let dataDir: String
    private let useExternalWatcher: Bool
    private let initialRestartDelay: TimeInterval
    private let maxRestartDelay: TimeInterval
    private let stableRunThreshold: TimeInterval
    private let onRestartScheduled: ((TimeInterval) -> Void)?

    private var process: Process?
    private var parentExitPipe: Pipe?
    private let controlQueue = DispatchQueue(label: "Marro.CoreControl")
    private var mcpGrant: Data?
    private var pendingRestartWork: DispatchWorkItem?
    private var lastStartedAt: Date?
    private var stopping = false
    private var restartDelay: TimeInterval

    public init(
        binaryPath: String? = nil,
        dataDir: String = UnixSocketClient.defaultDataDir(),
        useExternalWatcher: Bool = true,
        initialRestartDelay: TimeInterval = 1.0,
        maxRestartDelay: TimeInterval = 15.0,
        stableRunThreshold: TimeInterval = 5.0,
        onRestartScheduled: ((TimeInterval) -> Void)? = nil
    ) {
        self.binaryPath = binaryPath ?? CoreProcessManager.resolveBinaryPath()
        self.dataDir = dataDir
        self.useExternalWatcher = useExternalWatcher
        self.initialRestartDelay = initialRestartDelay
        self.maxRestartDelay = maxRestartDelay
        self.stableRunThreshold = stableRunThreshold
        self.onRestartScheduled = onRestartScheduled
        self.restartDelay = initialRestartDelay
    }

    public static func resolveBinaryPath() -> String {
        if let env = ProcessInfo.processInfo.environment["MARRO_CORE_BIN"], !env.isEmpty {
            return env
        }
        if let exeURL = Bundle.main.executableURL {
            let sibling = exeURL.deletingLastPathComponent().appendingPathComponent("marro-core").path
            if FileManager.default.isExecutableFile(atPath: sibling) {
                return sibling
            }
        }
        for candidate in ["/usr/local/bin/marro-core", (NSHomeDirectory() as NSString).appendingPathComponent(".local/bin/marro-core")] {
            if FileManager.default.isExecutableFile(atPath: candidate) {
                return candidate
            }
        }
        return "marro-core"
    }

    /// The inherited stdin pipe is private to the supervising app. Replay
    /// the latest grant on restart and serialize frames off the main thread.
    public func updateMCPGrant(_ grant: Data) {
        guard grant != mcpGrant else { return }
        mcpGrant = grant
        sendGrant()
    }

    private func sendGrant() {
        guard let writer = parentExitPipe?.fileHandleForWriting, let frame = mcpGrant else { return }
        controlQueue.async {
            do { try writer.write(contentsOf: frame) }
            catch { try? writer.close() } // EOF revokes access and ends the old daemon.
        }
    }

    public func start() {
        stopping = false
        pendingRestartWork?.cancel()
        pendingRestartWork = nil
        guard process == nil else { return }
        guard FileManager.default.isExecutableFile(atPath: binaryPath) else {
            lastError = L("缺少本地服务组件，请重新安装 Marro。")
            diagnostic = L("找不到组件：%@", (binaryPath as NSString).lastPathComponent)
            isRunning = false
            return
        }

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: binaryPath)
        var args = ["daemon", "-data-dir", dataDir, "-exit-on-stdin-eof"]
        if useExternalWatcher {
            args.append("-external-watcher")
        }
        proc.arguments = args
        proc.environment = MarroLanguage.coreEnvironment
        let pipe = Pipe()
        _ = fcntl(pipe.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
        proc.standardInput = pipe
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice

        let startedAt = Date()
        proc.terminationHandler = { [weak self] terminated in
            Task { @MainActor in
                guard let self, self.process === terminated else { return }
                self.process = nil
                self.parentExitPipe = nil
                self.isRunning = false
                if !self.stopping {
                    self.lastError = L("本地服务意外停止，正在重新启动。")
                    self.diagnostic = L("退出状态：%@", terminated.terminationStatus)
                    let uptime = Date().timeIntervalSince(startedAt)
                    if uptime >= self.stableRunThreshold {
                        self.restartDelay = self.initialRestartDelay
                    }
                    let delay = self.restartDelay
                    self.restartDelay = min(self.restartDelay * 2.0, self.maxRestartDelay)
                    self.onRestartScheduled?(delay)
                    let work = DispatchWorkItem { [weak self] in
                        guard let self, !self.stopping else { return }
                        self.pendingRestartWork = nil
                        self.start()
                    }
                    self.pendingRestartWork = work
                    DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
                }
            }
        }

        do {
            try proc.run()
            self.lastStartedAt = startedAt
            self.parentExitPipe = pipe
            sendGrant()
            self.process = proc
            self.isRunning = true
            self.lastError = nil
            self.diagnostic = nil
        } catch {
            self.lastError = L("无法启动本地服务，请重新打开 Marro。")
            let failure = error as NSError
            self.diagnostic = "\(failure.domain) \(failure.code)"
            self.isRunning = false
        }
    }

    public func stop() {
        stopping = true
        pendingRestartWork?.cancel()
        pendingRestartWork = nil
        if let writer = parentExitPipe?.fileHandleForWriting {
            controlQueue.async { try? writer.close() }
        }
        parentExitPipe = nil
        guard let proc = process else { return }
        if proc.isRunning {
            proc.terminate()
            let deadline = Date().addingTimeInterval(2.0)
            while proc.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.05)
            }
            if proc.isRunning {
                kill(proc.processIdentifier, SIGKILL)
            }
        }
        process = nil
        isRunning = false
    }
}
