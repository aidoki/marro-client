import Foundation
import Combine

/// A version seen in the reader or while muted must not appear later as a new alert.
public struct ReportNoticeFilter {
    private let launchedAt: Int64
    private var seen = Set<ReportNotice>()

    public init(launchedAt: Int64 = Int64(Date().timeIntervalSince1970 * 1000)) {
        self.launchedAt = launchedAt
    }

    public mutating func take(_ reports: [ReportNotice], enabled: Bool, reading: String?) -> [ReportNotice] {
        reports.reversed().filter {
            guard $0.updatedAt >= launchedAt, seen.insert($0).inserted else { return false }
            return enabled && $0.id != reading
        }
    }
}

extension MenuBarSnapshot {
    // A regenerated report reuses its ID.
    fileprivate var morningVersion: String? {
        guard let latestBriefID, let latestBriefUpdatedAt else { return nil }
        return "\(latestBriefID)@\(latestBriefUpdatedAt)"
    }

    public func isUnreadMorning(_ item: BriefingItem) -> Bool {
        unreadMorning && item.kind == "morning" && item.generationStatus == "summarized"
            && item.id == latestBriefID && item.updatedAt == latestBriefUpdatedAt
    }
}

/// Maintains the precomputed MenuBarSnapshot in memory by watching ~/.marro/cache/menubar-snapshot.json.
/// Clicking the menu bar icon reads straight from memory with 0ms IPC wait and 0 disk I/O.
@MainActor
public final class SnapshotCache: ObservableObject {
    @Published public private(set) var snapshot: MenuBarSnapshot = .empty
    @Published public private(set) var hasLoaded: Bool = false
    public enum ManualSync: Equatable {
        case idle, running, completed, failed(String)
    }
    @Published public private(set) var manualSync: ManualSync = .idle

    public let filePath: String
    private let dirPath: String
    private var dirFD: Int32 = -1
    nonisolated(unsafe) private var dirSource: DispatchSourceFileSystemObject?
    nonisolated(unsafe) private var fallbackTimer: Timer?
    private var lastModTime: Date?
    private let defaults: UserDefaults
    private static let readKey = "lastReadMorningVersion"

    public init(filePath: String = UnixSocketClient.defaultSnapshotPath(), defaults: UserDefaults = .standard) {
        self.defaults = defaults
        self.filePath = filePath
        self.dirPath = (filePath as NSString).deletingLastPathComponent
        reloadFromDisk()
    }

    deinit {
        fallbackTimer?.invalidate()
        dirSource?.cancel()
    }

    /// Starts watching the cache directory so atomic temp+rename writes from Go Core reload immediately.
    public func startWatching() {
        stopWatching()
        try? FileManager.default.createDirectory(atPath: dirPath, withIntermediateDirectories: true)
        reloadFromDisk()

        let fd = open(dirPath, O_EVTONLY)
        if fd >= 0 {
            dirFD = fd
            let source = DispatchSource.makeFileSystemObjectSource(
                fileDescriptor: fd,
                eventMask: [.write, .rename, .attrib],
                queue: DispatchQueue.global(qos: .utility)
            )
            source.setEventHandler { [weak self] in
                Task { @MainActor in
                    self?.reloadFromDisk()
                }
            }
            source.setCancelHandler { [fd] in
                close(fd)
            }
            dirSource = source
            source.resume()
        }

        // Lightweight safety fallback every 30s in case directory was recreated.
        fallbackTimer = Timer.scheduledTimer(withTimeInterval: 30, repeats: true) { [weak self] _ in
            Task { @MainActor in
                self?.reloadFromDisk()
            }
        }
    }

    public func stopWatching() {
        fallbackTimer?.invalidate()
        fallbackTimer = nil
        if let src = dirSource {
            src.cancel()
            dirSource = nil
            dirFD = -1
        }
    }

    @discardableResult
    public func reloadFromDisk() -> Bool {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: filePath),
              let mod = attrs[.modificationDate] as? Date else {
            return false
        }
        if let lastModTime, lastModTime == mod, hasLoaded {
            return false
        }
        guard let data = try? Data(contentsOf: URL(fileURLWithPath: filePath)),
              let decoded = try? JSONDecoder().decode(MenuBarSnapshot.self, from: data) else {
            return false
        }
        self.lastModTime = mod
        apply(decoded)
        return true
    }

    public func syncNow(using client: UnixSocketClient) async {
        guard manualSync != .running else { return }
        manualSync = .running
        do {
            try await client.syncNow()
            let fresh = try await client.fetchSnapshot()
            if fresh.generatedAt >= snapshot.generatedAt { apply(fresh) }
            manualSync = .completed
        } catch {
            manualSync = .failed(error.localizedDescription)
        }
    }

    public func dismissSyncConfirmation() {
        if manualSync == .completed { manualSync = .idle }
    }

    /// Disk refreshes and explicit syncs must honor the same local read receipt.
    public func apply(_ next: MenuBarSnapshot) {
        var resolved = next
        if next.unreadMorning, let version = next.morningVersion, defaults.string(forKey: Self.readKey) == version {
            resolved.unreadMorning = false
        }
        self.snapshot = resolved
        self.hasLoaded = true
    }

    public func markMorningRead(_ item: BriefingItem) {
        guard snapshot.isUnreadMorning(item), let version = snapshot.morningVersion else { return }
        defaults.set(version, forKey: Self.readKey)
        snapshot.unreadMorning = false
    }
}
