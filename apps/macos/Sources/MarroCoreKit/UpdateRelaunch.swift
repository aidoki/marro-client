import AppKit
import Darwin
import Foundation

extension UpdateInstaller {
    public static let handoffArgument = "--finish-marro-update"

    /// Start the already signed, installed executable in a short-lived mode without creating a second UI or Core.
    public func handOff() async throws {
        guard Self.directoryID(target) == original, let executable = Bundle.main.executableURL else {
            throw UpdateError.changed
        }
        let helper = Process()
        let pipe = Pipe()
        helper.executableURL = executable
        helper.arguments = [Self.handoffArgument, id.uuidString, version.string, original]
        helper.standardInput = FileHandle.nullDevice
        helper.standardOutput = pipe
        helper.standardError = FileHandle.nullDevice
        try helper.run()
        // Never quit the working copy until the other process has accepted the staged update.
        let reader = pipe.fileHandleForReading
        defer { try? reader.close() }
        var item = pollfd(fd: reader.fileDescriptor, events: Int16(POLLIN), revents: 0)
        guard poll(&item, 1, 30_000) > 0, try reader.read(upToCount: 1) == Data([1]) else {
            if helper.isRunning { helper.terminate() }
            throw UpdateError.install
        }
    }

    @MainActor public static func finishAndExit() -> Never {
        Task { @MainActor in
            do {
                let args = CommandLine.arguments
                let parent = getppid()
                let target = Bundle.main.bundleURL
                guard args.count == 5, let id = UUID(uuidString: args[2]), let version = AppVersion(args[3]),
                      parent > 1, let parentURL = NSRunningApplication(processIdentifier: parent)?.bundleURL,
                      directoryID(parentURL) == directoryID(target)
                else { throw UpdateError.install }
                let job = try Self(target: target, current: bundleVersion(at: target), version: version, id: id)
                guard job.original == args[4], !job.anotherInstance(except: parent) else { throw UpdateError.changed }
                try job.verifyCandidate(at: job.candidate)
                try FileHandle.standardOutput.write(contentsOf: Data([1]))
                try? FileHandle.standardOutput.close()
                // Normal app termination releases the global shortcut and stops the old Core first.
                for _ in 0..<300 {
                    if getppid() != parent { break }
                    try await Task.sleep(for: .milliseconds(100))
                }
                guard getppid() != parent, !job.anotherInstance(except: parent) else {
                    job.discard()
                    throw UpdateError.install
                }
                try await job.replace(verify: job.verifyCandidate) { restored in await job.reopen(restored: restored) }
                exit(0)
            } catch { exit(1) }
        }
        RunLoop.main.run()
        exit(1)
    }

    @MainActor private func anotherInstance(except parent: pid_t) -> Bool {
        NSRunningApplication.runningApplications(withBundleIdentifier: "com.aidoki.marro").contains {
            $0.processIdentifier != getpid() && $0.processIdentifier != parent && $0.bundleURL.flatMap(Self.directoryID) == original
        }
    }

    /// The old bundle remains at candidate until the new app has launched. Never swap back
    /// over a third party's intervening change or delete a backup that could not be restored.
    func replace(verify: (URL) throws -> Void, launch: (_ restored: Bool) async -> Bool) async throws {
        guard Self.directoryID(target) == original, try Self.bundleVersion(at: target) == current else {
            throw UpdateError.changed
        }
        let replacement = Self.directoryID(candidate)
        let exchange = {
            renamex_np(self.target.path, self.candidate.path, UInt32(RENAME_SWAP | RENAME_NOFOLLOW_ANY)) == 0
        }
        var swapped = false
        do {
            guard let replacement else { throw UpdateError.changed }
            try verify(candidate)
            guard Self.directoryID(target) == original, Self.directoryID(candidate) == replacement else {
                throw UpdateError.changed
            }
            guard exchange() else { throw UpdateError.notWritable }
            swapped = true
            try verify(target)
            guard await launch(false) else { throw UpdateError.install }
        } catch {
            if swapped {
                guard let replacement, Self.directoryID(target) == replacement, Self.directoryID(candidate) == original,
                      exchange() else { throw UpdateError.install }
            }
            guard Self.directoryID(target) == original, await launch(true) else { throw UpdateError.install }
            discard()
            throw UpdateError.restored
        }
        discard()
    }

    @MainActor private func reopen(restored: Bool) async -> Bool {
        let config = NSWorkspace.OpenConfiguration()
        config.createsNewApplicationInstance = true
        config.arguments = [restored ? "--update-restored" : "--show-settings"]
        let environment = ProcessInfo.processInfo.environment
        if environment["MARRO_DATA_DIR"] != nil {
            config.environment = environment.filter { ["MARRO_DATA_DIR", "HOME", "CFFIXED_USER_HOME", "TMPDIR"].contains($0.key) }
        }
        guard let app = try? await NSWorkspace.shared.openApplication(at: target, configuration: config),
              app.bundleURL.flatMap(Self.directoryID) == Self.directoryID(target) else { return false }
        // Treat an immediate exit as a failed launch. Never replace a bundle underneath a live instance.
        try? await Task.sleep(for: .seconds(3))
        return !app.isTerminated
    }
}
