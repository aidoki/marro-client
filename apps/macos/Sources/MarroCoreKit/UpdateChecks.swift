import Foundation
import Combine

/// The menu, workspace and update window share one check and one per-channel reminder.
@MainActor
public final class UpdateChecks: ObservableObject {
    public static let shared = UpdateChecks()
    @Published public private(set) var channel: UpdateChannel
    @Published public private(set) var automatic: Bool
    @Published public private(set) var availableVersion: String?
    @Published public private(set) var lastChecked: Date?
    @Published public private(set) var checking = false
    @Published public private(set) var result: AppUpdate?
    @Published public private(set) var failure: UpdateError?

    private let defaults: UserDefaults
    private let current: AppVersion?
    private let feed: UpdateFeed
    private var pending: Task<Void, Never>?
    private var scheduled: Task<Void, Never>?
    private var background = false

    init(defaults: UserDefaults = .standard, feed: UpdateFeed = UpdateFeed(),
         version: String? = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String) {
        self.defaults = defaults
        self.feed = feed
        current = version.flatMap(AppVersion.init)
        channel = defaults.string(forKey: "updates.channel").flatMap(UpdateChannel.init) ?? .stable
        automatic = defaults.object(forKey: "updates.automatic") as? Bool ?? true
        loadChannel()
    }

    private var lastKey: String { "updates.last." + channel.rawValue }
    private var latestKey: String { "updates.latest." + channel.rawValue }

    private func loadChannel() {
        lastChecked = defaults.object(forKey: lastKey) as? Date
        if let current, let latest = defaults.string(forKey: latestKey).flatMap(AppVersion.init), latest > current {
            availableVersion = latest.string
        } else {
            availableVersion = nil
        }
    }

    public func select(_ channel: UpdateChannel) {
        guard channel != self.channel else { return }
        stop()
        self.channel = channel
        defaults.set(channel.rawValue, forKey: "updates.channel")
        loadChannel()
        check()
    }

    public func setAutomatic(_ value: Bool) {
        automatic = value
        defaults.set(value, forKey: "updates.automatic")
        if !value && background { stop() }
        schedule()
    }

    static func delay(since last: Date?, now: Date) -> TimeInterval {
        guard let last, last <= now else { return 0 }
        return max(0, 86_400 - now.timeIntervalSince(last))
    }

    public func schedule() {
        scheduled?.cancel()
        guard automatic, current != nil, !checking else { return }
        let delay = failure == nil ? Self.delay(since: lastChecked, now: Date()) : 3600
        scheduled = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(delay)) } catch { return }
            self?.check(automatically: true)
        }
    }

    public func check(automatically: Bool = false) {
        if checking {
            if !automatically { background = false }
            return
        }
        scheduled?.cancel()
        result = nil
        guard let current else {
            failure = .invalidFeed
            return
        }
        failure = nil
        background = automatically
        checking = true
        pending = Task { [channel, feed] in
            do {
                let update = try await feed.check(channel: channel, current: current)
                try Task.checkCancellation()
                result = update
                availableVersion = update.available ? update.latest.string : nil
                lastChecked = Date()
                defaults.set(lastChecked, forKey: lastKey)
                defaults.set(update.latest.string, forKey: latestKey)
            } catch {
                guard !Task.isCancelled else { return }
                failure = error as? UpdateError ?? .unavailable
            }
            checking = false
            background = false
            schedule()
        }
    }

    public func stop() {
        pending?.cancel()
        scheduled?.cancel()
        checking = false
        background = false
    }
}
