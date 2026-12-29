import AppKit
import SwiftUI
import UserNotifications
import MarroCoreKit

@MainActor
final class ReportNotifications: NSObject, UNUserNotificationCenterDelegate {
    static let enabledKey = "briefings.notifications"
    // Before this setting existed, the system authorization was the user's preference.
    private var enabled: Bool { UserDefaults.standard.object(forKey: Self.enabledKey) as? Bool ?? true }
    private var notices = ReportNoticeFilter()
    var reading: (() -> String?)?
    var open: ((ReportNotice) -> Void)?

    func start() {
        guard Bundle.main.bundleIdentifier != nil else { return }
        UNUserNotificationCenter.current().delegate = self
    }

    func consume(_ reports: [ReportNotice]) {
        let fresh = notices.take(reports, enabled: enabled, reading: reading?())
        guard !fresh.isEmpty, Bundle.main.bundleIdentifier != nil else { return }
        Task {
            let center = UNUserNotificationCenter.current()
            guard await center.notificationSettings().authorizationStatus == .authorized, enabled else { return }
            for report in fresh where reading?() != report.id {
                let content = UNMutableNotificationContent()
                content.title = L("%@已生成", MarroFormat.briefingKindLabel(report.kind))
                content.body = L("点按查看简报")
                content.sound = .default
                content.userInfo = ["report": try JSONEncoder().encode(report)]
                try await center.add(UNNotificationRequest(identifier: report.id, content: content, trigger: nil))
            }
        }
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        let id = notification.request.identifier
        return await MainActor.run {
            enabled && reading?() != id ? [.banner, .list, .sound] : []
        }
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        guard response.actionIdentifier == UNNotificationDefaultActionIdentifier,
              let data = response.notification.request.content.userInfo["report"] as? Data,
              let report = try? JSONDecoder().decode(ReportNotice.self, from: data) else { return }
        await MainActor.run { self.open?(report) }
    }
}

struct ReportNotificationToggle: View {
    @AppStorage(ReportNotifications.enabledKey) private var enabled = true
    @State private var permission: UNAuthorizationStatus?
    @State private var requesting = false
    @State private var errorText: String?

    var body: some View {
        Toggle(isOn: Binding(get: { enabled && permission == .authorized }, set: setEnabled)) {
            Text(L("简报生成时通知我"))
            if let errorText {
                Text(errorText).foregroundStyle(.red)
            } else if permission == .denied {
                Text(L("请在「系统设置 → 通知 → Marro」中允许通知。"))
            } else {
                Text(L("正在查看的简报会就地更新，不重复提醒。"))
            }
        }
        .disabled(permission == nil || permission == .denied || requesting)
        .task { await refresh() }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            Task { await refresh() }
        }
    }

    private func refresh() async {
        guard Bundle.main.bundleIdentifier != nil else { return }
        permission = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
    }

    private func setEnabled(_ value: Bool) {
        errorText = nil
        guard value && permission == .notDetermined else { enabled = value; return }
        requesting = true
        Task {
            defer { requesting = false }
            do {
                enabled = try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound])
            } catch {
                errorText = error.localizedDescription
            }
            await refresh()
        }
    }
}
