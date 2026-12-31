import AppKit
import SwiftUI
import MarroCoreKit

@MainActor
final class UpdateWindow: NSObject, ObservableObject, NSWindowDelegate {
    static let shared = UpdateWindow()
    @Published private(set) var progress: UpdateInstaller.Progress?
    @Published private(set) var failure: UpdateError?
    private var window: NSWindow?
    private var task: Task<Void, Never>?
    var installing: Bool { progress == .installing }

    func show(restored: Bool = false) {
        if window == nil {
            failure = restored ? .restored : nil
            if !restored && task == nil { UpdateChecks.shared.check() }
            let win = NSWindow(contentRect: .zero, styleMask: [.titled, .closable, .miniaturizable], backing: .buffered, defer: false)
            win.title = L("Marro 更新")
            win.isReleasedWhenClosed = false
            win.delegate = self
            win.contentView = NSHostingView(rootView: UpdateView(controller: self))
            win.center()
            window = win
        }
        if window?.isMiniaturized == true { window?.deminiaturize(nil) }
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func select(_ channel: UpdateChannel) {
        guard task == nil else { return }
        failure = nil
        UpdateChecks.shared.select(channel)
    }

    func retry() {
        failure = nil
        UpdateChecks.shared.check()
    }

    func install(_ update: AppUpdate) {
        guard task == nil, update.available, update.channel == UpdateChecks.shared.channel else { return }
        UpdateChecks.shared.stop()
        progress = .downloading(0)
        task = Task {
            do {
                let job = try await UpdateInstaller.prepare(update) { step in
                    Task { @MainActor in
                        guard case let .downloading(previous) = self.progress else { return }
                        if case let .downloading(next) = step, next <= previous { return }
                        self.progress = step
                    }
                }
                do {
                    try Task.checkCancellation()
                    progress = .installing
                    try await job.handOff()
                } catch {
                    job.discard()
                    throw error
                }
                task = nil
                NSApp.terminate(nil)
                return
            } catch {
                if !Task.isCancelled { failure = error as? UpdateError ?? .install }
            }
            progress = nil
            task = nil
            UpdateChecks.shared.schedule()
        }
    }

    func prepareToQuit() -> NSApplication.TerminateReply {
        guard let task else { return .terminateNow }
        guard !installing else { return .terminateCancel }
        task.cancel()
        Task {
            await task.value
            NSApp.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    func cancel() { if !installing { task?.cancel() } }
    func close() { window?.performClose(nil) }
    func windowShouldClose(_ sender: NSWindow) -> Bool { !installing }

    func windowWillClose(_ notification: Notification) {
        cancel()
        window?.contentView = nil
        window = nil
    }
}

struct UpdateSettings: View {
    @ObservedObject private var checks = UpdateChecks.shared
    @ObservedObject private var controller = UpdateWindow.shared
    let version: String

    var body: some View {
        LabeledContent(L("Marro 版本")) {
            Text(verbatim: version).textSelection(.enabled)
            Button(checks.availableVersion.map { L("查看更新 %@", $0) } ?? L("检查更新…")) { controller.show() }
        }
        Toggle(isOn: Binding(get: { checks.automatic }, set: checks.setAutomatic)) {
            Text(L("自动检查更新"))
            Text(L("每天检查一次，确认后才会下载并安装。"))
                .font(.caption).foregroundStyle(.secondary)
        }.disabled(controller.progress != nil)
        Picker(selection: Binding(get: { checks.channel }, set: controller.select)) {
            ForEach(UpdateChannel.allCases, id: \.self) { Text($0.title).tag($0) }
        } label: {
            Text(L("更新频道"))
            if checks.channel == .beta {
                Text(L("可提前体验新功能，可能遇到尚未修复的问题。")).font(.caption).foregroundStyle(.secondary)
            } else if let date = checks.lastChecked {
                Text(L("上次检查：%@", date.formatted(date: .abbreviated, time: .shortened)))
                    .font(.caption).foregroundStyle(.secondary)
            }
        }.disabled(controller.progress != nil)
    }
}

struct UpdateNotice: View {
    @ObservedObject private var checks = UpdateChecks.shared
    var body: some View {
        if let version = checks.availableVersion {
            Button { UpdateWindow.shared.show() } label: {
                Label(L("查看更新 %@", version), systemImage: "arrow.down.circle")
            }
            .buttonStyle(.link)
            .padding(.horizontal, 10).padding(.vertical, 4)
        }
    }
}

private struct UpdateView: View {
    @ObservedObject var controller: UpdateWindow
    @ObservedObject private var checks = UpdateChecks.shared
    private var error: UpdateError? { controller.failure ?? checks.failure }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 16) {
                Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 64, height: 64)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 5) {
                    Text(title).font(.title2.weight(.semibold))
                    if let error {
                        Text(error.localizedDescription).fixedSize(horizontal: false, vertical: true)
                    } else if let result = checks.result {
                        Text(L("当前版本 %@ · %@", result.current.string, checks.channel.title)).foregroundStyle(.secondary)
                    } else {
                        Text(checks.channel.title).foregroundStyle(.secondary)
                    }
                }
                Spacer(minLength: 0)
                if checks.checking && error == nil { ProgressView().controlSize(.small) }
            }
            if let progress = controller.progress {
                progressView(progress)
            } else if error == nil, let update = checks.result, update.available {
                releaseNotes(update)
            }
            HStack {
                if error != nil || (checks.result?.available == true && controller.progress == nil) {
                    Link(L("前往官网下载"), destination: checks.channel.downloadPage)
                }
                Spacer()
                actions
            }
        }
        .padding(20).frame(width: 500).fixedSize(horizontal: false, vertical: true)
    }

    private var title: String {
        if let error {
            if error == .restored { return L("已恢复原版本") }
            return controller.failure == nil ? L("无法检查更新") : L("更新未完成")
        }
        if let progress = controller.progress {
            switch progress {
            case .downloading: return L("正在下载更新…")
            case .verifying: return L("正在验证更新…")
            case .installing: return L("正在安装并重启 Marro…")
            }
        }
        guard let update = checks.result else { return L("正在检查更新…") }
        if update.available { return L("Marro %@ 可用", update.latest.string) }
        if update.latest < update.current { return L("当前版本已领先于此频道") }
        return L("Marro 已是最新版本")
    }

    @ViewBuilder private func progressView(_ progress: UpdateInstaller.Progress) -> some View {
        if case let .downloading(fraction) = progress {
            ProgressView(value: fraction) { Text(fraction, format: .percent).monospacedDigit() }
        } else {
            ProgressView().progressViewStyle(.linear)
        }
    }

    @ViewBuilder private func releaseNotes(_ update: AppUpdate) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                ForEach(update.releases, id: \.version) { release in
                    VStack(alignment: .leading, spacing: 6) {
                        if update.releases.count > 1 {
                            Text(verbatim: release.version.string).font(.headline)
                        }
                        Text(verbatim: release.notes.isEmpty ? L("此版本没有提供更新说明。") : release.notes)
                            .textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                    }
                }
                if update.partialNotes {
                    Text(L("未能获取完整的更新记录，仅显示最新版本的说明。")).foregroundStyle(.secondary)
                }
            }.frame(maxWidth: .infinity, alignment: .leading).padding(12)
        }
        .frame(height: 280)
        .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(.quaternary))
        if let size = update.downloadSize {
            Text(L("下载 %@ 并验证后，Marro 会自动安装并重启。", ByteCountFormatter.string(fromByteCount: size, countStyle: .file)))
                .foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var actions: some View {
        if controller.progress != nil {
            Button(L("取消"), action: controller.cancel).keyboardShortcut(.cancelAction).disabled(controller.installing)
        } else if error != nil {
            Button(L("关闭"), action: controller.close).keyboardShortcut(.cancelAction)
            Button(L("重试"), action: controller.retry).keyboardShortcut(.defaultAction)
        } else if let update = checks.result, update.available {
            Button(L("稍后"), action: controller.close).keyboardShortcut(.cancelAction)
            if update.downloadSize != nil {
                Button(L("下载并安装")) { controller.install(update) }.keyboardShortcut(.defaultAction)
            }
        } else {
            Button(L("关闭"), action: controller.close).keyboardShortcut(.defaultAction)
        }
    }
}
