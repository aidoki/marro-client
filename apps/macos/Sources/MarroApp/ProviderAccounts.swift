import SwiftUI
import Security
import MarroCoreKit

enum Provider: String, CaseIterable, Identifiable {
    case codex, claude, agy, go, zen, deepseek
    var id: String { rawValue }
    var name: String {
        switch self {
        case .codex: "Codex"
        case .claude: "Claude"
        case .agy: "Antigravity"
        case .go: "OpenCode Go"
        case .zen: "OpenCode Zen"
        case .deepseek: "DeepSeek"
        }
    }
    var environment: String? {
        switch self {
        case .go: "OPENCODE_GO_API_KEY"
        case .zen: "OPENCODE_ZEN_API_KEY"
        case .deepseek: "DEEPSEEK_API_KEY"
        default: nil
        }
    }
    var image: String {
        switch self {
        case .agy: "antigravity"
        case .go, .zen: "opencode"
        default: rawValue
        }
    }

    @ViewBuilder func logo(_ size: CGFloat) -> some View {
        if let image = NSImage(named: image) {
            Image(nsImage: image).renderingMode(.original).resizable().scaledToFit().frame(width: size, height: size)
        } else {
            Image(systemName: "cpu")
                .foregroundStyle(.blue).frame(width: size, height: size)
        }
    }
}

struct AccountReading: Decodable {
    typealias Metric = MCPQuota.Metric
    let source: String
    var observedAt: Int64?
    var error: String?
    var metrics: [Metric]?
    var diagnostics: [String]?
    var needsAuthorization: Bool?

    var menuMetric: Metric? {
        guard error == nil, let metrics else { return nil }
        return metrics.filter { $0.unit == "%" }.min { $0.value < $1.value } ?? metrics.first
    }

    // Keep both periods tied to the model group selected by the tightest limit.
    func antigravityWindows(for primary: Metric) -> (hourly: Metric, weekly: Metric)? {
        guard let metrics, let separator = primary.label.range(of: " · ", options: .backwards) else { return nil }
        let prefix = primary.label[..<separator.upperBound]
        guard let hourly = metrics.first(where: { $0.label == prefix + L("5 小时") && $0.unit == "%" }),
              let weekly = metrics.first(where: { $0.label == prefix + L("每周") && $0.unit == "%" }) else { return nil }
        return (hourly, weekly)
    }
}

extension MCPQuota.Metric {
    // Both the bar and the marker measure the remaining share.
    func pacedRemaining(at now: TimeInterval) -> Double? {
        guard unit == "%", let reset, let windowSeconds, windowSeconds > 0,
              reset > now, reset - now <= windowSeconds else { return nil }
        return (reset - now) / windowSeconds
    }

    func timeUntilReset(at now: TimeInterval) -> String? {
        guard unit == "%", let reset, reset > now else { return nil }
        let seconds = (reset - now).rounded(.up)
        let units: Set<Duration.UnitsFormatStyle.Unit> = seconds >= 86400
            ? [.days, .hours] : seconds >= 60 ? [.hours, .minutes] : [.seconds]
        return Duration.seconds(seconds).formatted(.units(
            allowed: units, width: .narrow, fractionalPart: .hide(rounded: .down)
        ).locale(Locale(identifier: MarroLanguage.catalog)))
    }

    var menuDescription: String {
        let summary = label + " · " + display
        guard let reset, let remaining = timeUntilReset(at: Date.now.timeIntervalSince1970) else { return summary }
        let date = Date(timeIntervalSince1970: reset)
        return summary + " · " + remaining + " · " + date.formatted(.dateTime.month().day().hour().minute()) + L(" 重置")
    }

    var menuAmount: String {
        if abs(value) < 10_000 { return value.formatted(.number.precision(.fractionLength(0...2))) }
        return value.formatted(.number.notation(.compactName).precision(.significantDigits(3)))
    }

    var menuDisplay: String {
        guard abs(value) >= 10_000 else { return display }
        switch unit {
        case "USD": return "$" + menuAmount
        case "CNY": return "¥" + menuAmount
        default: return menuAmount + " " + unit
        }
    }

    var display: String {
        switch unit {
        case "%": return value > 0 && value < 1 ? "<1%" : String(format: "%.0f%%", value)
        case "USD": return String(format: "$%.2f", value)
        case "CNY": return String(format: "¥%.2f", value)
        default: return value.formatted(.number.precision(.fractionLength(0...2))) + " " + unit
        }
    }
}

@MainActor
final class ProviderAccounts: ObservableObject {
    static let shared = ProviderAccounts()
    @Published var readings = [Provider: AccountReading]()
    @Published var busy = Set<Provider>()
    var visibleProviders: [Provider] {
        Provider.allCases.filter { readings[$0]?.menuMetric != nil }
    }
    private var checked = [Provider: Date]()
    private var changedWhileReading = Set<Provider>()

    func credentialChanged(_ p: Provider) {
        readings[p] = nil
        if busy.contains(p) { changedWhileReading.insert(p) }
        else { refresh(p, force: true) }
    }

    func refresh(_ only: Provider? = nil, force: Bool = false, authorize: Bool = false) {
        let path = CoreProcessManager.resolveBinaryPath()
        for p in only.map({ [$0] }) ?? Provider.allCases {
            if !force, let last = checked[p], Date().timeIntervalSince(last) < 300 { continue }
            guard busy.insert(p).inserted else { continue }
            checked[p] = Date()
            Task {
                let result = await Task.detached(priority: .utility) { Self.read(p, path: path, interactive: authorize && only == p) }.value
                busy.remove(p)
                if changedWhileReading.remove(p) != nil { refresh(p, force: true) }
                else { readings[p] = result }
            }
        }
    }

    nonisolated private static func read(_ p: Provider, path: String, interactive: Bool) -> AccountReading {
        let key: Data
        do {
            key = p.environment == nil ? Data() : try AccountStorage.access(p.rawValue, interactive: interactive)
        } catch {
            let status = OSStatus((error as NSError).code)
            if [errSecInteractionNotAllowed, errSecAuthFailed, errSecUserCanceled].contains(status) {
                return AccountReading(source: L("钥匙串"), error: L("请授权 Marro Keys 读取此账户的密钥"), needsAuthorization: true)
            }
            return AccountReading(source: L("钥匙串"), error: L("无法访问钥匙串，请解锁后重试。"), diagnostics: ["OSStatus \(status)"])
        }
        let process = Process(), input = Pipe(), output = Pipe()
        // A configured key may only go to the bundled quota executable.
        if !key.isEmpty, let executable = Bundle.main.executableURL {
            process.executableURL = executable.deletingLastPathComponent().appendingPathComponent("marro-core")
        } else {
            process.executableURL = URL(fileURLWithPath: path)
        }
        process.arguments = ["quota", p.rawValue]
        process.environment = MarroLanguage.coreEnvironment
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
            try input.fileHandleForWriting.write(contentsOf: key)
            try input.fileHandleForWriting.close()
            let data = output.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            return try JSONDecoder().decode(AccountReading.self, from: data)
        } catch {
            return AccountReading(source: "", error: L("无法读取结果，请重试"))
        }
    }

    func watch(_ only: Provider? = nil) async {
        while !Task.isCancelled {
            refresh(only)
            let delay = only.flatMap { checked[$0] }?.addingTimeInterval(300).timeIntervalSinceNow ?? 300
            do { try await Task.sleep(for: .seconds(max(1, delay))) } catch { return }
        }
    }
}

// NSMenu tracks the pointer in its own run loop and can skip SwiftUI hover events.
@MainActor @Observable final class QuotaPointer {
    @ObservationIgnored var frames: [Provider: CGRect] = [:]
    @ObservationIgnored private var timer: Timer?
    private(set) var hovered: Provider?
    private(set) var now = Date.now.timeIntervalSince1970

    func track(_ dashboard: NSView?) {
        timer?.invalidate()
        timer = nil
        hovered = nil
        guard let dashboard else { return }
        let tick = Timer(timeInterval: 0.06, repeats: true) { [weak self, weak dashboard] _ in
            MainActor.assumeIsolated {
                guard let self, let dashboard, let window = dashboard.window else { return }
                let point = dashboard.convert(window.mouseLocationOutsideOfEventStream, from: nil)
                let hit = self.frames.first { $0.value.contains(point) }?.key
                if hit != nil {
                    let now = Date.now.timeIntervalSince1970.rounded(.down)
                    if now != self.now { self.now = now }
                }
                if hit != self.hovered { self.hovered = hit }
            }
        }
        RunLoop.main.add(tick, forMode: .eventTracking)
        timer = tick
    }
}

private struct QuotaBar: View {
    let metric: AccountReading.Metric

    var body: some View {
        ProgressView(value: metric.value, total: 100)
            .tint(metric.value < 15 ? .orange : .green)
            .overlay {
                TimelineView(.everyMinute) { _ in
                    // The minute boundary can precede a newly started window.
                    if let fraction = metric.pacedRemaining(at: Date.now.timeIntervalSince1970) {
                        GeometryReader { geometry in
                            let width = geometry.size.width
                            // Keep the line inside the rounded ends of the track.
                            let x = min(max(width * fraction, 1.5), width - 1.5)
                            Rectangle().fill(.primary.opacity(0.46))
                                .frame(width: 1.5, height: 5)
                                .position(x: x, y: geometry.size.height / 2)
                        }
                    }
                }
                .allowsHitTesting(false)
            }
    }
}

struct ProviderStrip: View {
    let pointer: QuotaPointer
    private var hovered: Provider? { pointer.hovered }
    @ObservedObject private var accounts = ProviderAccounts.shared
    let open: (Provider) -> Void

    var body: some View {
        let providers = accounts.visibleProviders
        let columns = providers.count == 4 ? 2 : 3
        VStack(spacing: 0) {
            if !providers.isEmpty {
                VStack(spacing: 4) {
                    ForEach(Array(stride(from: 0, to: providers.count, by: columns)), id: \.self) { start in
                        let row = providers.dropFirst(start).prefix(columns)
                        HStack(spacing: 4) {
                            ForEach(row) { p in
                                if let reading = accounts.readings[p], let metric = reading.menuMetric {
                                    card(p, metric, reading, wide: row.count <= 2)
                                }
                            }
                        }
                        .fixedSize(horizontal: false, vertical: true)
                    }
                }
                .padding(.horizontal, 8).padding(.vertical, 6)
                Divider()
            }
        }
        .onChange(of: providers) { pointer.frames = pointer.frames.filter { providers.contains($0.key) } }
        .task { await accounts.watch() }
    }

    private func card(_ p: Provider, _ metric: AccountReading.Metric, _ reading: AccountReading, wide: Bool) -> some View {
        Button { open(p) } label: {
            VStack(spacing: 3) {
                HStack(spacing: 4) {
                    p.logo(13)
                    Text(p.name).font(.system(size: 10, weight: .medium))
                }
                VStack(spacing: 1) {
                    if p == .go, let periods = reading.metrics {
                        ForEach(periods, id: \.label) { period in
                            periodRow(period, showReset: hovered == p, wide: wide)
                        }
                    } else if p == .agy, let pair = reading.antigravityWindows(for: metric) {
                        periodRow(pair.hourly, showReset: hovered == p, wide: wide)
                        periodRow(pair.weekly, showReset: hovered == p, wide: wide)
                    } else if metric.unit == "%" {
                        periodRow(metric, showReset: hovered == p, wide: wide)
                        if p == .codex, let credits = reading.metrics?.first(where: { $0.unit != "%" }) {
                            HStack(spacing: 4) {
                                Text(L("积分")).font(.system(size: 10)).foregroundStyle(.secondary)
                                Spacer(minLength: 0)
                                Text(credits.menuAmount)
                                    .font(.system(size: 11, weight: .semibold)).monospacedDigit()
                            }
                            .frame(maxWidth: 126).frame(height: 14)
                        }
                    } else {
                        Text(metric.menuDisplay).font(.system(size: 13, weight: .semibold)).monospacedDigit()
                            .minimumScaleFactor(10.0 / 13)
                        Text(metric.label).font(.system(size: 10)).foregroundStyle(.secondary)
                    }
                }
                .frame(maxHeight: .infinity)
            }.lineLimit(1)
                .frame(maxWidth: .infinity, minHeight: 48, maxHeight: .infinity)
        }
        .help(reading.metrics?.map(\.menuDescription).joined(separator: "\n") ?? p.name)
        .accessibilityValue(reading.metrics?.map(\.menuDescription).joined(separator: "\n") ?? p.name)
        .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { frame in
            pointer.frames[p] = frame
        }
    }

    private func periodRow(_ metric: AccountReading.Metric, showReset: Bool, wide: Bool) -> some View {
        let label = metric.label.components(separatedBy: " · ").last ?? metric.label
        return HStack(spacing: 2) {
            Text(label).font(.system(size: 10)).foregroundStyle(.secondary)
                .frame(width: showReset && !MarroLanguage.english ? 30 : 39, alignment: .leading)
            if showReset {
                if let reset = metric.reset, let remaining = metric.timeUntilReset(at: pointer.now) {
                    let date = Date(timeIntervalSince1970: reset)
                    Text(remaining).font(.system(size: 10, weight: .semibold)).monospacedDigit()
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if wide {
                        Text(date.formatted(.verbatim(
                            "\(month: .twoDigits)/\(day: .twoDigits) \(hour: .twoDigits(clock: .twentyFourHour, hourCycle: .zeroBased)):\(minute: .twoDigits)",
                            timeZone: .autoupdatingCurrent, calendar: Calendar(identifier: .gregorian)
                        )))
                        .font(.system(size: 10)).monospacedDigit().foregroundStyle(.secondary)
                        .fixedSize()
                    }
                } else {
                    Text("—").foregroundStyle(.secondary)
                }
            } else {
                QuotaBar(metric: metric).controlSize(.mini)
                    .frame(minWidth: 14, maxWidth: 54)
                Text(metric.display).font(.system(size: 11, weight: .semibold)).monospacedDigit()
                    .frame(width: 34, alignment: .trailing)
            }
        }.frame(height: 14)
    }
}

struct AccountsPage: View {
    var focus: Provider?
    @ObservedObject private var accounts = ProviderAccounts.shared
    @AppStorage("menu.providerQuota") private var providerQuota = false
    @State private var editing: Provider?

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text(L("用量与余额")).font(.title2.bold())
                Spacer()
                Toggle(L("菜单栏显示额度"), isOn: $providerQuota).toggleStyle(.switch).controlSize(.small)
                Button(L("刷新"), systemImage: "arrow.clockwise") { accounts.refresh(force: true) }
                    .disabled(!accounts.busy.isEmpty)
            }.padding(.horizontal, 18).frame(height: 54)
            Divider()
            ScrollViewReader { scroll in
                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        Text(L("本机账户  ·  百分比为剩余额度  ·  每 5 分钟刷新"))
                            .font(.callout).foregroundStyle(.secondary)
                        Text(L("细线表示匀速使用时应剩的额度。进度条未到细线，说明消耗偏快。"))
                            .font(.callout).foregroundStyle(.secondary)
                        ForEach(Provider.allCases) { p in card(p).id(p) }
                    }.padding(18)
                }
                .onChange(of: focus, initial: true) {
                    if let focus { scroll.scrollTo(focus, anchor: .top) }
                }
            }
        }
        .task { await accounts.watch() }
        .sheet(item: $editing) { p in
            KeyEditor(provider: p, saved: accounts.readings[p]?.source == L("钥匙串")) {
                accounts.credentialChanged(p)
            }
        }
    }

    private func card(_ p: Provider) -> some View {
        let reading = accounts.readings[p]
        let loading = accounts.busy.contains(p)
        return GroupBox {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    p.logo(20)
                    Text(p.name).font(.headline)
                    Text(reading?.source ?? "").font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    Spacer()
                    if loading { ProgressView().controlSize(.small) }
                    if reading?.needsAuthorization == true {
                        Button(L("授权读取…")) { accounts.refresh(p, force: true, authorize: true) }
                            .disabled(loading)
                            .help(L("仅在此操作后由系统确认读取权限。后台查询不会要求输入密码。"))
                    }
                    if p.environment != nil {
                        Button(L("配置密钥…")) { editing = p }.disabled(loading)
                    }
                    Button(L("刷新"), systemImage: "arrow.clockwise") { accounts.refresh(p, force: true) }
                        .labelStyle(.iconOnly).disabled(loading)
                }.controlSize(.small)
                if let error = reading?.error {
                    VStack(alignment: .leading, spacing: 5) {
                        Text(error).font(.callout)
                        if let details = reading?.diagnostics, !details.isEmpty {
                            DisclosureGroup(L("诊断详情")) {
                                Text(verbatim: details.joined(separator: "\n"))
                                    .font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary)
                            }
                        }
                    }
                    .fixedSize(horizontal: false, vertical: true)
                    .textSelection(.enabled)
                }
                ForEach(Array((reading?.metrics ?? []).enumerated()), id: \.offset) { _, metric in
                    HStack {
                        Text(metric.label).font(.callout)
                        Spacer()
                        if let reset = metric.reset {
                            Text(Date(timeIntervalSince1970: reset).formatted(.dateTime.month().day().hour().minute()) + L(" 重置"))
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        if metric.unit == "%" {
                            QuotaBar(metric: metric)
                                .frame(width: 96).controlSize(.small)
                        }
                        Text(metric.display).font(.body.weight(.semibold)).monospacedDigit()
                            .frame(minWidth: 45, alignment: .trailing)
                    }
                }
                if p == .claude, reading?.error != nil {
                    DisclosureGroup(L("接入 Claude Code 状态栏")) {
                        Text(L("登录 Claude Code 后，在 settings.json 的 statusLine.command 原命令前加上下列管道。继续使用 Claude 时即可读取额度，只缓存比例和重置时间。"))
                        Text("'/Applications/Marro.app/Contents/MacOS/marro-core' claude-status | ")
                            .font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                    }.font(.caption).foregroundStyle(.secondary)
                }
            }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
        }
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(focus == p ? Color.accentColor : .clear))
    }
}

private struct KeyEditor: View {
    let provider: Provider
    let saved: Bool
    let refresh: () -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var key = ""
    @State private var saving = false
    @State private var error: String?
    private var trimmed: String { key.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(provider.name + " API Key").font(.title2.bold())
            Text(L("密钥保存在本机钥匙串，优先于环境变量和 OpenCode 配置。仅用于查询该服务商的账户。"))
            SecureField(saved ? L("输入新密钥以替换") : "API Key", text: $key)
            Text(L("环境变量  ") + (provider.environment ?? "")).font(.callout).textSelection(.enabled)
            if provider != .deepseek {
                Text(L("也可使用 OPENCODE_READ_KEY 或 OPENCODE_API_KEY。控制台查询需要 billing:read 权限。"))
                    .foregroundStyle(.secondary).font(.caption)
            }
            if let error { Text(error).foregroundStyle(.red) }
            HStack {
                if saved { Button(L("移除密钥"), role: .destructive) { save("") } }
                Spacer()
                Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("保存并刷新")) { save(trimmed) }
                    .disabled(trimmed.isEmpty || trimmed.utf8.count > 4096).keyboardShortcut(.defaultAction)
            }
        }.padding(20).frame(width: 410)
        .disabled(saving).interactiveDismissDisabled(saving)
    }

    private func save(_ value: String) {
        let account = provider.rawValue
        saving = true
        Task {
            defer { saving = false }
            do {
                _ = try await Task.detached {
                    try AccountStorage.access(account, value: Data(value.utf8), interactive: true)
                }.value
                refresh()
                dismiss()
            } catch { self.error = error.localizedDescription }
        }
    }
}
