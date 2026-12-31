import AppKit
import SwiftUI
import Combine
import MarroCoreKit

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private let reports = ReportNotifications()
    private let setup = SetupController()
    private var preferences = WorkPreferences.read() ?? WorkPreferences()
    private var statusItem: NSStatusItem!
    private let menuVisibility = MenuVisibility()
    private let client = UnixSocketClient()
    private let cache = SnapshotCache()
    private let coreManager = CoreProcessManager()
    private var fsEvents: FSEventsBridge?
    private var presence: PresenceMonitor?
    private var hotKey: GlobalHotKey?
    private var quickSearch: QuickSearchPanelController?
    private var workspace: WorkspaceWindowController?
    private var restartForLanguage = false
    private var signalSources: [DispatchSourceSignal] = []
    private var liveSeedTask: Task<Void, Never>?
    private var incrementTask: Task<Void, Never>?
    private var quotaTask: Task<Void, Never>?
    private var statusProvider: Provider?
    private var previousSnapshot: MenuBarSnapshot?
    private var increment = LiveIncrement()
    private let liveStart = ContinuousClock.now
    private var liveTime: TimeInterval {
        let elapsed = (ContinuousClock.now - liveStart).components
        return Double(elapsed.seconds) + Double(elapsed.attoseconds) / 1e18
    }
    private var reviewTask: Task<Void, Never>?
    private var readinessTask: Task<Void, Never>?
    private var settingsRequestedAtLaunch = CommandLine.arguments.contains("--show-settings")
    private var cancellables = Set<AnyCancellable>()

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        installSignalHandlers()

        // 1. Prepare saved preferences before starting collection.
        do {
            try WorkPreferences.syncPaths(SessionVisibility.read().paths)
            try BriefingGroups.sync()
        } catch {
            NSAlert(error: error).runModal()
            NSApp.terminate(nil)
            return
        }

        // 2. Start zero-wait in-memory snapshot cache watcher.
        cache.startWatching()

        // 3. Batch continuous writes by path before parsing. Live mode keeps the
        // bridge's shorter eight-second debounce and 20-second maximum wait.
        let ipcClient = client
        let bridge = FSEventsBridge(
            roots: [],
            debounceInterval: 15,
            maxWaitInterval: 30
        ) { paths, needsFullRescan in
            if needsFullRescan {
                // Local-only catch-up so slow/offline SSH hosts never block local FSEvents delivery.
                try await ipcClient.syncNow(scope: "local")
            } else if !paths.isEmpty {
                let res = try await ipcClient.notifyIngestPaths(paths)
                let retryable = (res.errors ?? []).filter { $0.retryable == true }.map(\.path)
                if !retryable.isEmpty {
                    throw FSEventsBridge.PartialDeliveryError(retryPaths: retryable, needsFullRescan: false)
                }
            }
        }
        self.fsEvents = bridge

        // Once Core IPC socket becomes ready, reconcile effective roots (GET /v1/roots) and run catch-up sync.
        self.readinessTask = Task { [weak self] in
            var delay: UInt64 = 100_000_000
            var ready = false
            while !Task.isCancelled {
                if let roots = try? await ipcClient.fetchEffectiveRoots() {
                    guard !Task.isCancelled else { return }
                    bridge.updateRoots(roots, rescanIfUnchanged: !ready)
                    if !ready {
                        let snap = try? await ipcClient.fetchSnapshot()
                        guard !Task.isCancelled else { return }
                        self?.didConnect(snap)
                        ready = true
                    }
                    // Discover new managed homes even when no window is open.
                    delay = 90_000_000_000
                } else {
                    ready = false
                    delay = min(2_000_000_000, delay * 2)
                }
                // Settings loads storage and source data on first appearance.
                // Keep startup errors accessible if Core cannot launch.
                if self?.settingsRequestedAtLaunch == true, ready || self?.coreManager.lastError != nil {
                    self?.openSettings()
                }
                try? await Task.sleep(nanoseconds: delay)
            }
        }
        NotificationCenter.default.addObserver(self, selector: #selector(refreshSourceRoots), name: .sessionSourcesChanged, object: nil)

        // 4. Forward lock/unlock/sleep/wake presence to Go Core.
        let pm = PresenceMonitor(client: client) { [weak self] in
            self?.cache.reloadFromDisk()
        }
        pm.start()
        self.presence = pm

        // 5. Prepare on-demand controllers (no NSWindow created at startup).
        let ws = WorkspaceWindowController(client: client, cache: cache, coreManager: coreManager) { [weak self] in
            self?.openSearch()
        }
        self.workspace = ws
        reports.open = { [weak ws] report in ws?.open(tab: .briefings, report: report) }
        reports.reading = { [weak ws] in ws?.visibleReportID }
        reports.start()
        MenuShortcuts.shared.workspace = ws
        self.quickSearch = QuickSearchPanelController(client: client) { sessionID in
            ws.open(tab: .timeline, sessionID: sessionID)
        }

        // 6. Register global hotkey ⇧⌘M for QuickSearch.
        self.hotKey = GlobalHotKey { [weak self] in
            self?.statusItem.menu?.cancelTracking()
            self?.quickSearch?.toggle()
        }

        // 7. Keep the standard responder-chain commands available in accessory windows.
        menuVisibility.shortcutAvailable = hotKey?.isRegistered == true
        installMainMenu()
        setupStatusItem()
        ProviderAccounts.shared.$readings
            .receive(on: DispatchQueue.main)
            .sink { [weak self] _ in
                guard let self, self.statusProvider != nil else { return }
                self.renderStatus(self.cache.snapshot, now: self.liveTime)
            }
            .store(in: &cancellables)
        NotificationCenter.default.addObserver(self, selector: #selector(showSetup), name: Notification.Name("MarroShowSetup"), object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(configureLive), name: Notification.Name("MarroLiveChanged"), object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(languageChanged), name: .marroLanguageChanged, object: nil)
        if !settingsRequestedAtLaunch && WorkPreferences.read() == nil {
            presentSetup(firstRun: true)
        }

        // Present the normal first-run setup before Core discovers folders.
        MCPSharing.shared.start(coreManager)
        coreManager.start()
        UpdateChecks.shared.schedule()
        if CommandLine.arguments.contains("--update-restored") { UpdateWindow.shared.show(restored: true) }
        reviewTask = Task.detached(priority: .background) {
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(180)) } catch { return }
                guard WorkPreferences.read()?.reviewsAutomatically == true else { continue }
                if let result = try? await ipcClient.timelineReview(day: Date(), generate: true, automatic: true), result.unchanged != true {
                    await MainActor.run { NotificationCenter.default.post(name: .reviewUpdated, object: nil) }
                }
            }
        }
        cache.$snapshot
            .receive(on: DispatchQueue.main)
            .sink { [weak self] snap in
                self?.reports.consume(snap.completedReports ?? [])
                self?.updateStatusButton(snap)
            }
            .store(in: &cancellables)
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if let front = sender.orderedWindows.first(where: { $0.isVisible && $0.canBecomeKey && !$0.isMiniaturized }) {
            front.makeKeyAndOrderFront(nil)
            sender.activate(ignoringOtherApps: true)
        } else if let minimized = sender.windows.first(where: { $0.isMiniaturized && $0.canBecomeKey }) {
            minimized.deminiaturize(nil)
            minimized.makeKeyAndOrderFront(nil)
            sender.activate(ignoringOtherApps: true)
        } else {
            workspace?.reopen()
        }
        return false
    }

    @objc private func refreshSourceRoots() {
        Task { [weak self, client] in
            if let roots = try? await client.fetchEffectiveRoots() {
                self?.fsEvents?.updateRoots(roots, rescanIfUnchanged: false)
            }
        }
    }

    @objc private func languageChanged() {
        guard !UpdateWindow.shared.installing else { return }
        restartForLanguage = true
        NSApp.terminate(nil)
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        UpdateWindow.shared.prepareToQuit()
    }

    func applicationWillTerminate(_ notification: Notification) {
        statusItem?.menu?.cancelTracking()
        UpdateChecks.shared.stop()
        reviewTask?.cancel()
        quotaTask?.cancel()
        readinessTask?.cancel()
        readinessTask = nil
        liveSeedTask?.cancel()
        incrementTask?.cancel()
        for src in signalSources { src.cancel() }
        signalSources.removeAll()
        fsEvents?.stop()
        presence?.stop()
        cache.stopWatching()
        MCPSharing.shared.stop()
        coreManager.stop()
        // Launch only after the old Core has released its socket.
        if restartForLanguage {
            let open = Process()
            open.executableURL = URL(fileURLWithPath: "/usr/bin/open")
            open.arguments = ["-n", Bundle.main.bundlePath, "--args", "--show-settings"]
            do { try open.run() } catch { NSAlert(error: error).runModal() }
        }
    }

    private func installSignalHandlers() {
        for sig in [SIGTERM, SIGINT] {
            signal(sig, SIG_IGN)
            let src = DispatchSource.makeSignalSource(signal: sig, queue: .main)
            src.setEventHandler {
                NSApp.terminate(nil)
            }
            src.resume()
            signalSources.append(src)
        }
    }

    private func installMainMenu() {
        let main = NSMenu()
        func submenu(_ title: String) -> NSMenu {
            let menu = NSMenu(title: title)
            main.addItem(withTitle: title, action: nil, keyEquivalent: "").submenu = menu
            return menu
        }
        let app = submenu("Marro")
        addUpdateItem(to: app)
        app.addItem(withTitle: L("设置…"), action: #selector(openSettings), keyEquivalent: ",").target = self
        app.addItem(withTitle: L("立即同步（本机与远端）"), action: #selector(syncNow), keyEquivalent: "r").target = self
        app.addItem(withTitle: L("退出 Marro"), action: #selector(quit), keyEquivalent: "q").target = self
        let edit = submenu(L("编辑"))
        edit.addItem(withTitle: L("撤销"), action: NSSelectorFromString("undo:"), keyEquivalent: "z")
        edit.addItem(withTitle: L("重做"), action: NSSelectorFromString("redo:"), keyEquivalent: "z")
            .keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: L("剪切"), action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: L("复制"), action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: L("粘贴"), action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: L("全选"), action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        let windows = submenu(L("窗口"))
        windows.addItem(withTitle: L("关闭"), action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        windows.addItem(withTitle: L("最小化"), action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        NSApp.mainMenu = main
        NSApp.windowsMenu = windows
    }

    private func setupStatusItem() {
        statusItem = NSStatusBar.system.statusItem(withLength: StatusArtwork.width(for: preferences))
        statusItem.button?.imagePosition = .imageOnly
        statusItem.button?.imageScaling = .scaleNone
        renderStatus(cache.snapshot, now: liveTime)

        let menu = NSMenu()
        menu.delegate = self
        let dashboard = NSHostingView(rootView: MenuBarPopoverView(
            cache: cache,
            visibility: menuVisibility,
            onQuickSearch: { [weak self] in self?.openSearch() },
            onRetrySync: { [weak self] in self?.syncNow() },
            onOpenBriefings: { [weak self] in
                self?.statusItem.menu?.cancelTracking()
                self?.openBriefings()
            },
            onOpenProvider: { [weak self] provider in
                self?.statusItem.menu?.cancelTracking()
                self?.workspace?.open(tab: .accounts, provider: provider)
            }
        ))
        dashboard.sizingOptions = []
        dashboard.frame.size = dashboardSize
        let summary = NSMenuItem()
        summary.view = dashboard
        menu.addItem(summary)
        menu.addItem(.separator())

        @discardableResult
        func add(_ title: String, _ action: Selector, key: String = "") -> NSMenuItem {
            let item = menu.addItem(withTitle: title, action: action, keyEquivalent: key)
            item.target = self
            return item
        }
        for submenu in [MenuShortcuts.shared.panels, MenuShortcuts.shared.prompts, MenuShortcuts.shared.usage] {
            menu.addItem(withTitle: submenu.title, action: nil, keyEquivalent: "").submenu = submenu
        }
        add(menuVisibility.shortcutAvailable ? L("搜索会话…") : L("搜索会话（⇧⌘M 不可用）…"), #selector(openSearch))
        add(L("工作时间线"), #selector(openTimeline))
        let briefings = add(L("工作简报"), #selector(openBriefings))
        cache.$snapshot
            .map(\.unreadMorning)
            .removeDuplicates()
            .sink { [weak briefings] unread in
                briefings?.badge = unread ? NSMenuItemBadge(string: L("晨报未读")) : nil
            }
            .store(in: &cancellables)
        add(L("分享…"), #selector(openShare))
        menu.addItem(.separator())
        let sync = add(L("立即同步（本机与远端）"), #selector(syncNow), key: "r")
        cache.$manualSync.sink { [weak sync] state in
            sync?.action = state == .running ? nil : #selector(AppDelegate.syncNow)
            switch state {
            case .running: sync?.title = L("正在同步…")
            case .failed: sync?.title = L("重试同步（本机与远端）")
            default: sync?.title = L("立即同步（本机与远端）")
            }
        }.store(in: &cancellables)
        addUpdateItem(to: menu)
        add(L("设置…"), #selector(openSettings), key: ",")
        add(L("退出 Marro"), #selector(quit), key: "q")
        statusItem.menu = menu
        dashboard.layoutSubtreeIfNeeded()
    }

    private var dashboardSize: NSSize {
        let screen = statusItem.button?.window?.screen ?? NSScreen.main
        // Reserve room for the native commands and separators.
        let available = (screen?.visibleFrame.height ?? 800) - 335
        let snap = cache.snapshot
        let hosts = max(1, snap.hosts.filter(\.enabled).count)
        let stripHeight: CGFloat
        if UserDefaults.standard.bool(forKey: "menu.providerQuota") {
            let count = ProviderAccounts.shared.visibleProviders.count
            stripHeight = count == 0 ? 0 : count <= 3 ? 60 : 120
        } else {
            stripHeight = (snap.agents?.count ?? 0) > 3 ? 120 : 60
        }
        let height = 380 + stripHeight + CGFloat(hosts) * 20
        return NSSize(width: 348, height: min(height, max(200, available)))
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.items.first?.view?.setFrameSize(dashboardSize)
    }

    func menuWillOpen(_ menu: NSMenu) {
        menuVisibility.session = UUID()
        if UserDefaults.standard.bool(forKey: "menu.providerQuota") {
            menuVisibility.quotaPointer.track(menu.items.first?.view)
        }
    }

    func menuDidClose(_ menu: NSMenu) {
        menuVisibility.quotaPointer.track(nil)
        menuVisibility.session = nil
        cache.dismissSyncConfirmation()
    }

    private func didConnect(_ snap: MenuBarSnapshot?) {
        if let snap, snap.generatedAt >= cache.snapshot.generatedAt { cache.apply(snap) }
        configureLive()
    }

    @objc private func configureLive() {
        let width = StatusArtwork.width(for: preferences)
        if !preferences.recentQuota, statusItem.length != width { statusItem.length = width }
        liveSeedTask?.cancel()
        incrementTask?.cancel()
        increment = LiveIncrement()
        previousSnapshot = nil
        updateStatusButton(cache.snapshot)
        guard let bridge = fsEvents else { return }
        bridge.setLive(preferences.live)
        guard preferences.live else { return }
        liveSeedTask = Task { [client] in
            guard let files = try? await client.activeLocalFiles(), !Task.isCancelled else { return }
            bridge.setLive(true, files: files)
        }
    }

    private func updateStatusButton(_ snap: MenuBarSnapshot) {
        let provider = preferences.recentQuota ? snap.localQuotaProvider.flatMap(Provider.init(rawValue:)) : nil
        if provider != statusProvider {
            quotaTask?.cancel()
            statusProvider = provider
            if let provider {
                quotaTask = Task { await ProviderAccounts.shared.watch(provider) }
            }
        }
        let now = liveTime
        if preferences.live, let previous = previousSnapshot {
            guard snap.generatedAt >= previous.generatedAt else { return }
            let last = increment.lastIncrease
            increment.update(metric: preferences.statusMetric, from: previous, to: snap, at: now)
            if last != increment.lastIncrease {
                incrementTask?.cancel()
                if let start = increment.lastIncrease, preferences.number, !preferences.recentQuota {
                    scheduleIncrementExpiry(start: start)
                }
            }
        }
        previousSnapshot = snap
        renderStatus(snap, now: now)
    }

    private func scheduleIncrementExpiry(start: TimeInterval) {
        incrementTask = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(LiveIncrement.lifetime)) } catch { return }
            guard let self, self.increment.lastIncrease == start, let snapshot = self.previousSnapshot else { return }
            self.renderStatus(snapshot, now: self.liveTime)
        }
    }

    private func renderStatus(_ snap: MenuBarSnapshot, now: TimeInterval) {
        guard let button = statusItem?.button else { return }
        if preferences.recentQuota {
            var image = snap.unreadMorning ? StatusArtwork.unreadIcon : StatusArtwork.icon
            var description = "Marro"
            if let provider = statusProvider, let reading = ProviderAccounts.shared.readings[provider],
               let metric = reading.menuMetric {
                image = StatusArtwork.quota(provider: provider.name, value: metric.menuDisplay, unread: snap.unreadMorning)
                description += " · " + L("最近本机会话") + " · " + provider.name
                if metric.unit == "%" { description += " · " + L("剩余额度") }
                for item in reading.metrics ?? [] {
                    description += "\n" + item.menuDescription
                }
            }
            if statusItem.length != image.size.width { statusItem.length = image.size.width }
            button.image = image
            if snap.unreadMorning { description += L(" · 晨报未读") }
            button.toolTip = description
            button.setAccessibilityLabel(description)
            return
        }
        let metric = preferences.statusMetric
        let live = preferences.live
        let value = metric.value(snapshot: snap, hourly: preferences.hourly, live: live)
        let change = live ? increment.display(at: now) : nil
        if preferences.number {
            let image = StatusArtwork.usage(value: value, width: StatusArtwork.width(for: preferences),
                                            icon: preferences.showIcon, unread: snap.unreadMorning, change: change)
            if statusItem.length != image.size.width { statusItem.length = image.size.width }
            button.image = image
        } else {
            button.image = snap.unreadMorning ? StatusArtwork.unreadIcon : StatusArtwork.icon
        }
        let period = preferences.hourly ? L("最近 60 分钟") : L("今日")
        let unit = metric == .cost ? L("估算费用（按已知价格）") : L("Token")
        let detail = metric == .tokens ? ((preferences.hourly ? snap.hourTokens : snap.todayTokens) ?? 0).formatted()
            : MarroFormat.usd(preferences.hourly ? snap.hourCostUSD : snap.todayCostUSD)
        let extra = change.map { L(" · 本机 ") + $0.text } ?? ""
        let description = L("Marro · 全部主机 · %@ %@ %@%@", period, unit, detail, extra) + (snap.unreadMorning ? L(" · 晨报未读") : "")
        if button.toolTip != description {
            button.toolTip = description
            button.setAccessibilityLabel(description)
        }
    }

    @objc private func openShare() { ShareController.shared.show(client: client) }
    @objc private func showSetup() {
        presentSetup(firstRun: false)
    }

    private func presentSetup(firstRun: Bool) {
        setup.show(firstRun: firstRun, shortcutAvailable: menuVisibility.shortcutAvailable) { [weak self] prefs in
            guard let self else { return }
            preferences = prefs
            NotificationCenter.default.post(name: Notification.Name("MarroSetupSaved"), object: nil)
            NotificationCenter.default.post(name: .reviewUpdated, object: nil)
            configureLive()
            if firstRun { workspace?.open(tab: .usage) }
        }
    }

    @objc private func openSearch() {
        statusItem.menu?.cancelTracking()
        quickSearch?.show()
    }

    @objc private func openTimeline() { workspace?.open(tab: .timeline) }
    @objc private func openBriefings() { workspace?.open(tab: .briefings) }
    private func addUpdateItem(to menu: NSMenu) {
        let item = menu.addItem(withTitle: L("检查更新…"), action: #selector(checkForUpdates), keyEquivalent: "")
        item.target = self
        UpdateChecks.shared.$availableVersion.sink { [weak item] version in
            item?.badge = version.map { NSMenuItemBadge(string: $0) }
        }.store(in: &cancellables)
    }

    @objc private func checkForUpdates() { UpdateWindow.shared.show() }

    @objc private func openSettings() {
        settingsRequestedAtLaunch = false
        workspace?.open(tab: .settings)
    }
    @objc private func quit() { NSApp.terminate(nil) }

    @objc private func syncNow() {
        Task { await cache.syncNow(using: client) }
    }
}
