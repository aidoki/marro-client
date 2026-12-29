import Foundation
import AppKit

/// Tracks macOS screen lock/unlock and system sleep/wake notifications and forwards them
/// to Go Core via POST /v1/presence so Morning Brief bounds "away from this device" accurately
/// and SSH polling pauses during sleep / wakes immediately on return.
@MainActor
public final class PresenceMonitor {
    private nonisolated let client: UnixSocketClient
    private let onWake: (() -> Void)?
    private var wsObservers: [NSObjectProtocol] = []
    private var distObservers: [NSObjectProtocol] = []

    public init(client: UnixSocketClient, onWake: (() -> Void)? = nil) {
        self.client = client
        self.onWake = onWake
    }

    public func start() {
        stop()
        let wsCenter = NSWorkspace.shared.notificationCenter
        let distCenter = DistributedNotificationCenter.default()

        wsObservers.append(wsCenter.addObserver(forName: NSWorkspace.willSleepNotification, object: nil, queue: .main) { [weak self] _ in
            self?.emit("sleep")
        })
        wsObservers.append(wsCenter.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: .main) { [weak self] _ in
            self?.emit("wake")
            Task { @MainActor in self?.onWake?() }
        })
        wsObservers.append(wsCenter.addObserver(forName: NSWorkspace.screensDidSleepNotification, object: nil, queue: .main) { [weak self] _ in
            self?.emit("lock")
        })
        wsObservers.append(wsCenter.addObserver(forName: NSWorkspace.screensDidWakeNotification, object: nil, queue: .main) { [weak self] _ in
            self?.emit("unlock")
            Task { @MainActor in self?.onWake?() }
        })

        distObservers.append(distCenter.addObserver(forName: NSNotification.Name("com.apple.screenIsLocked"), object: nil, queue: .main) { [weak self] _ in
            self?.emit("lock")
        })
        distObservers.append(distCenter.addObserver(forName: NSNotification.Name("com.apple.screenIsUnlocked"), object: nil, queue: .main) { [weak self] _ in
            self?.emit("unlock")
            Task { @MainActor in self?.onWake?() }
        })
    }

    public func stop() {
        let wsCenter = NSWorkspace.shared.notificationCenter
        for obs in wsObservers { wsCenter.removeObserver(obs) }
        wsObservers.removeAll()

        let distCenter = DistributedNotificationCenter.default()
        for obs in distObservers { distCenter.removeObserver(obs) }
        distObservers.removeAll()
    }

    private nonisolated func emit(_ event: String) {
        let client = self.client
        Task.detached(priority: .utility) {
            try? await client.sendPresence(event: event)
        }
    }
}
