import AppKit
import SwiftUI
import MarroCoreKit

struct WorkPreferences: Codable, Equatable {
    static let liveKey = "liveConsumption"
    var live: Bool { number && UserDefaults.standard.bool(forKey: Self.liveKey) }
    var start = "09:00"
    var end = "18:00"
    var days = [1, 2, 3, 4, 5]
    var weeklyDay = 5
    var weeklyTime = "17:30"
    var style = "both"
    var metric: StatusMetric?
    var cli = ""
    var enabledAt: Int64 = 0
    var dailyLimit: Int?
    var autoBackfill: Bool?
    // Older configurations implicitly opted in by selecting a tool.
    var autoTimeline: Bool? = false
    var reviewsAutomatically: Bool { !cli.isEmpty && autoTimeline != false }
    var excludedPaths: [SessionVisibility.Directory]?

    static var file: URL {
        URL(fileURLWithPath: UnixSocketClient.defaultDataDir()).appendingPathComponent("brief-schedule.json")
    }
    static func read() -> Self? {
        guard var prefs = try? JSONDecoder().decode(Self.self, from: Data(contentsOf: file)) else { return nil }
        if prefs.cli.isEmpty { prefs.autoTimeline = false }
        return prefs
    }
    static func syncPaths(_ paths: [SessionVisibility.Directory]) throws {
        guard var schedule = read(), (schedule.excludedPaths ?? []) != paths else { return }
        schedule.excludedPaths = paths
        try schedule.write()
    }

    mutating func save() throws {
        excludedPaths = SessionVisibility.read().paths
        var previous = Self.read()
        previous?.style = style
        previous?.metric = metric
        previous?.dailyLimit = dailyLimit
        previous?.autoBackfill = autoBackfill
        previous?.autoTimeline = autoTimeline
        previous?.excludedPaths = excludedPaths
        if previous != self { enabledAt = Int64(Date().timeIntervalSince1970 * 1000) }
        try write()
    }

    private func write() throws {
        try FileManager.default.createDirectory(at: Self.file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try JSONEncoder().encode(self).write(to: Self.file, options: .atomic)
    }
    var statusMetric: StatusMetric { metric ?? .tokens }
    var recentQuota: Bool { style == "recentQuota" }
    var showIcon: Bool { recentQuota || ["icon", "both", "bothHour"].contains(style) }
    var hourly: Bool { ["hour", "bothHour"].contains(style) }
    var number: Bool { style != "icon" && !recentQuota }
    @MainActor static let icon = StatusArtwork.icon
}

@MainActor
final class SetupController {
    private var window: NSWindow?
    func show(firstRun: Bool, shortcutAvailable: Bool, saved: @escaping (WorkPreferences) -> Void) {
        if window?.isVisible != true {
            let w = NSWindow(contentRect: .zero, styleMask: [.titled, .closable], backing: .buffered, defer: false)
            w.title = firstRun ? L("欢迎使用 Marro") : L("设置 Marro")
            w.isReleasedWhenClosed = false
            let noticeKey = "setup.folderNoticeShown"
            let showNotice = firstRun && !UserDefaults.standard.bool(forKey: noticeKey)
            w.contentView = NSHostingView(rootView: SetupView(firstRun: firstRun, showFolderNotice: showNotice, shortcutAvailable: shortcutAvailable) { [weak w] prefs in
                w?.close()
                saved(prefs)
            })
            w.center()
            window = w
            if showNotice { UserDefaults.standard.set(true, forKey: noticeKey) }
        }
        NSApp.activate(ignoringOtherApps: true)
        window?.makeKeyAndOrderFront(nil)
    }
}

struct SetupView: View {
    @State private var prefs = WorkPreferences.read() ?? WorkPreferences()
    @State var step = 0
    @State private var tools: [String]?
    @State private var issue = ""
    let firstRun: Bool
    var showFolderNotice = false
    var shortcutAvailable = true
    var saved: (WorkPreferences) -> Void
    private let weekdays = [L("一"),L("二"),L("三"),L("四"),L("五"),L("六"),L("日")]
    private let names = ["codex":"Codex", "claude":"Claude Code", "pi":"Pi", "opencode":"OpenCode"]

    var body: some View {
        VStack(spacing: 0) {
            HStack(alignment: .top, spacing: 16) {
                Image(systemName: ["calendar", "menubar.rectangle", "doc.text"][step])
                    .font(.system(size: 32, weight: .medium))
                    .foregroundStyle(.tint)
                    .frame(width: 48, height: 48)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 6) {
                    Text(L("第 %@ 步，共 3 步", step + 1)).font(.subheadline).foregroundStyle(.secondary)
                    Text([L("安排你的工作时间"), L("菜单栏显示什么？"), L("选择简报工具")][step]).font(.title.bold())
                    Text([L("Marro 按项目整理本机的 AI 编程会话。设置工作时间后，简报会按这台 Mac 的本地时间划分工作日。"),
                          shortcutAvailable ? L("点击菜单栏中的 Marro 查看用量、余额和会话。按 ⇧⌘M 可随时搜索会话。") : L("⇧⌘M 不可用，请从 Marro 菜单选择「搜索会话」。"),
                          L("无需模型也能查看会话和用量。以后可以在设置中更改。")][step])
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                    if step == 0 && showFolderNotice {
                        Text(L("为查找会话，macOS 可能会询问是否允许 Marro 访问相关文件夹。"))
                            .font(.callout).foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }.frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 24).padding(.top, 20)
            Form {
                switch step {
                case 0: schedule
                case 1: appearance
                default: toolsSection
                }
            }.formStyle(.grouped).scrollContentBackground(.hidden)
            if step == 2 && !prefs.cli.isEmpty { modelNotice }
            if !issue.isEmpty { Text(issue).foregroundStyle(.red).padding(.bottom, 6) }
            Divider()
            HStack {
                if firstRun && step == 0 {
                    Button(L("先查看本机用量")) { finish(WorkPreferences()) }
                } else if step > 0 {
                    Button(L("上一步")) { issue = ""; step -= 1 }
                }
                Spacer()
                Button(actionTitle) {
                    if step < 2 { step += 1; return }
                    finish(prefs)
                }
                .keyboardShortcut(.defaultAction)
                .disabled(prefs.days.isEmpty || prefs.start == prefs.end ||
                          (step == 2 && !prefs.cli.isEmpty && tools?.contains(prefs.cli) != true))
            }.padding(16)
        }.frame(width: 560, height: 576)
        .task(id: step) {
            if step == 2 && tools == nil { await detect() }
        }
    }

    private func finish(_ preferences: WorkPreferences) {
        var value = preferences
        do {
            try value.save()
            saved(value)
        } catch {
            issue = error.localizedDescription
        }
    }

    private var actionTitle: String {
        if step < 2 { return L("继续") }
        if !prefs.cli.isEmpty && prefs.dailyLimit == 0 { return firstRun ? L("保存并打开面板") : L("保存") }
        if firstRun { return prefs.cli.isEmpty ? L("完成并打开面板") : L("启用简报并打开面板") }
        return prefs.cli.isEmpty ? L("完成设置") : L("保存并启用简报")
    }

    private func clock(_ path: WritableKeyPath<WorkPreferences, String>) -> Binding<Date> {
        Binding(get: {
            let parts = prefs[keyPath: path].split(separator: ":").compactMap { Int($0) }
            return Calendar.current.date(bySettingHour: parts[0], minute: parts[1], second: 0, of: Date()) ?? Date()
        }, set: { date in
            let c = Calendar.current.dateComponents([.hour, .minute], from: date)
            prefs[keyPath: path] = String(format: "%02d:%02d", c.hour!, c.minute!)
        })
    }

    @ViewBuilder private var schedule: some View {
        Section {
            LabeledContent(L("工作日")) {
                ForEach(1...7, id: \.self) { day in
                    Toggle(weekdays[day-1], isOn: Binding(get: { prefs.days.contains(day) }, set: { on in
                        if on { prefs.days.append(day); prefs.days.sort() }
                        else { prefs.days.removeAll { $0 == day } }
                    })).toggleStyle(.button).accessibilityLabel((MarroLanguage.english ? "" : "周") + weekdays[day-1])
                }
            }
            DatePicker(L("上班 · 晨报"), selection: clock(\.start), displayedComponents: .hourAndMinute)
            DatePicker(prefs.end < prefs.start ? L("次日下班 · 日报") : L("下班 · 日报"), selection: clock(\.end), displayedComponents: .hourAndMinute)
            if prefs.days.isEmpty || prefs.start == prefs.end {
                Text(L("至少选择一个工作日，且上下班时间需不同。")).foregroundStyle(.red)
            }
        }
        Section {
            Picker(L("周报日期"), selection: $prefs.weeklyDay) {
                ForEach(1...7, id: \.self) { Text((MarroLanguage.english ? "" : "周") + weekdays[$0-1]).tag($0) }
            }
            DatePicker(L("周报截止时间"), selection: clock(\.weeklyTime), displayedComponents: .hourAndMinute)
        } footer: { Text(L("日报和周报从上次截止统计到本次截止，晨报汇总上次下班后的动态。")) }
    }

    @ViewBuilder private var appearance: some View {
        Section(L("预览 · 示例用量")) {
            HStack(spacing: 5) {
                Spacer()
                if prefs.recentQuota {
                    Image(nsImage: StatusArtwork.quota(provider: "Codex", value: "71%", unread: false))
                } else if prefs.showIcon {
                    Image(nsImage: WorkPreferences.icon)
                }
                if prefs.number {
                    Text(prefs.statusMetric.example(hourly: prefs.hourly, live: prefs.live)).font(.headline.monospacedDigit())
                }
                Spacer()
            }.frame(height: 22)
        }
        Section {
            if prefs.recentQuota {
                Text(L("显示剩余比例最低的额度或账户余额。无法识别服务商或查不到额度时，只显示 Marro 图标。"))
                    .font(.callout).foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                Picker(L("显示指标"), selection: Binding(get: { prefs.statusMetric }, set: { prefs.metric = $0 })) {
                    Text(L("Token")).tag(StatusMetric.tokens)
                    Text(L("估算费用（USD）")).tag(StatusMetric.cost)
                }
                .pickerStyle(.segmented)
            }
            let metric = prefs.statusMetric == .cost ? L("费用") : L("Token")
            Picker(L("菜单栏样式"), selection: $prefs.style) {
                Text(L("仅 Marro 图标")).tag("icon")
                Text(L("今日 %@", metric)).tag("today")
                Text(L("最近 60 分钟 %@", metric)).tag("hour")
                Text(L("图标和今日 %@", metric)).tag("both")
                Text(L("图标和最近 60 分钟 %@", metric)).tag("bothHour")
                Text(L("图标和最近本机会话的服务商额度")).tag("recentQuota")
            }.pickerStyle(.radioGroup).labelsHidden()
        }
    }

    @ViewBuilder private var toolsSection: some View {
        Section {
            Picker(L("简报工具"), selection: $prefs.cli) {
                Text(L("暂不启用自动总结")).tag("")
                ForEach(tools ?? [], id: \.self) { Text(names[$0] ?? $0).tag($0) }
                if !prefs.cli.isEmpty && tools?.contains(prefs.cli) != true {
                    Text("\(prefs.cli) · \(tools == nil ? L("待验证") : L("当前不可用"))")
                        .tag(prefs.cli).disabled(true)
                }
            }.pickerStyle(.menu)
            HStack {
                if let tools {
                    Text(tools.isEmpty ? L("未检测到可用的 CLI") : L("检测到 %@ 个可用工具", tools.count))
                        .foregroundStyle(.secondary)
                    Spacer()
                    Button(L("重新检测")) { Task { await detect() } }
                } else {
                    ProgressView().controlSize(.small)
                    Text(L("正在检测兼容性…"))
                }
            }
        }
        if !prefs.cli.isEmpty {
            Section {
                Picker(L("自动简报每日模型调用上限"), selection: $prefs.dailyLimit) {
                    Text(L("不限")).tag(Int?.none)
                    ForEach(0...10, id: \.self) { n in Text(String(n)).tag(Optional(n)) }
                }
                Toggle(L("自动将新同步的记录补入定时简报"), isOn: Binding(
                    get: { prefs.autoBackfill ?? false },
                    set: { prefs.autoBackfill = $0 }
                )).disabled(prefs.dailyLimit == 0)
                Toggle(L("自动归纳时间线（阶段停止更新 15 分钟后）"), isOn: Binding(
                    get: { prefs.reviewsAutomatically },
                    set: { prefs.autoTimeline = $0 }
                ))
            } footer: {
                Text(L("定时简报和补录共用上限，每次尝试都计入。设为 0 可暂停自动简报。手动生成和时间线不计入上限。"))
                    .fixedSize(horizontal: false, vertical: true)
                if prefs.autoBackfill == true && prefs.dailyLimit != 0 {
                    Text(L("新记录同步完成约 2 分钟后更新，与定时生成共用每日调用上限。"))
                }
            }
        }
    }

    private var modelNotice: some View {
        let title = switch (prefs.dailyLimit == 0, prefs.reviewsAutomatically) {
        case (true, true): L("自动简报已暂停，时间线仍会自动归纳")
        case (true, false): L("简报和时间线仅在手动生成时调用模型")
        case (false, true): L("简报和时间线都会自动调用模型")
        case (false, false): L("简报按计划调用模型，时间线仅手动归纳")
        }
        return VStack(alignment: .leading, spacing: 5) {
            Label(title, systemImage: "info.circle").font(.headline)
            Text(L("%@ 可能将本机和远端的任务短标题、操作统计和验证结果发送给配置的模型服务，并消耗额度。不发送完整会话。选择「暂不启用自动总结」可关闭两项功能。", names[prefs.cli] ?? prefs.cli))
                .font(.callout).fixedSize(horizontal: false, vertical: true)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 20).padding(.bottom, 12)
    }

    private func detect() async {
        tools = nil
        let path = CoreProcessManager.resolveBinaryPath()
        tools = await Task.detached {
            let p = Process(), pipe = Pipe()
            p.executableURL = URL(fileURLWithPath: path)
            p.arguments = ["brief-tools"]
            p.standardOutput = pipe
            p.standardError = FileHandle.nullDevice
            do {
                try p.run()
                let data = pipe.fileHandleForReading.readDataToEndOfFile()
                p.waitUntilExit()
                return try JSONDecoder().decode([String].self, from: data)
            } catch { return [String]() }
        }.value
    }
}
