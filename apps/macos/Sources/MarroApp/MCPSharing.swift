import Combine
import Foundation
import MarroCoreKit

@MainActor
final class MCPSharing: ObservableObject {
    static let shared = MCPSharing()

    @Published var preferences = MCPPreferences.read() {
        didSet {
            guard preferences != oldValue else { return }
            preferences.save()
            publish()
            if oldValue.enabled != preferences.enabled || oldValue.providers != preferences.providers {
                watchProviders()
            }
        }
    }

    private weak var manager: CoreProcessManager?
    private var polls = [Task<Void, Never>]()
    private var observation: AnyCancellable?

    func start(_ core: CoreProcessManager) {
        manager = core
        observation = ProviderAccounts.shared.$readings.sink { [weak self] readings in
            self?.publish(readings)
        }
        watchProviders()
    }

    func stop() {
        polls.forEach { $0.cancel() }
        observation?.cancel()
        manager = nil
    }

    func publish(_ readings: [Provider: AccountReading]? = nil) {
        guard let manager else { return }
        var shared = [String: MCPQuota]()
        if preferences.enabled {
            let accounts = readings ?? ProviderAccounts.shared.readings
            for p in Provider.allCases where preferences.providers.contains(p.rawValue) {
                guard let reading = accounts[p], reading.error == nil,
                      let observed = reading.observedAt, let metrics = reading.metrics else { continue }
                shared[p.rawValue] = MCPQuota(observedAt: observed, metrics: metrics)
            }
        }
        manager.updateMCPGrant(preferences.grant(readings: shared))
    }

    // The existing account reader owns credentials, polling and deduplication.
    // A tool call never initiates a refresh or triggers a Keychain prompt.
    private func watchProviders() {
        polls.forEach { $0.cancel() }
        polls.removeAll()
        guard preferences.enabled else { return }
        for provider in Provider.allCases where preferences.providers.contains(provider.rawValue) {
            polls.append(Task { await ProviderAccounts.shared.watch(provider) })
        }
    }
}
