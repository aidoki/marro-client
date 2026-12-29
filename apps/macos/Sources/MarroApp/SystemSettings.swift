import AppKit
import ServiceManagement
import SwiftUI
import MarroCoreKit

struct LoginItemToggle: View {
    @State private var status = SMAppService.mainApp.status
    @State private var failure: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Toggle(L("登录时自动启动 Marro"), isOn: Binding(
                get: { status == .enabled },
                set: update
            ))
            .disabled(status == .requiresApproval)
            if status == .requiresApproval {
                HStack {
                    Text(L("等待 macOS 批准，请在登录项中允许 Marro。"))
                    Spacer()
                    Button(L("前往登录项")) { SMAppService.openSystemSettingsLoginItems() }
                }.font(.callout)
            } else if let failure {
                Text(failure).font(.callout).foregroundStyle(.red)
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            let actual = SMAppService.mainApp.status
            if actual != status { failure = nil }
            status = actual
        }
    }

    private func update(_ enabled: Bool) {
        failure = nil
        do {
            if enabled { try SMAppService.mainApp.register() }
            else { try SMAppService.mainApp.unregister() }
        } catch {
            failure = L("无法更改登录项。%@", error.localizedDescription)
        }
        status = SMAppService.mainApp.status
    }
}

struct StorageSettings: View {
    let client: UnixSocketClient
    private struct Storage: Decodable {
        let compact: Bool
        let fullText: Bool
        let retention: String?
    }
    private enum Request {
        case load, retention(String), fullText(Bool)
    }

    @State private var storage: Storage?
    @State private var busy = false
    @State private var failure: (request: Request, message: String)?

    var body: some View {
        Section(L("存储管理")) {
            if let mode = storage?.retention {
                Picker(L("明细保留策略"), selection: Binding(
                    get: { mode }, set: { run(.retention($0)) }
                )) {
                    Text(L("精简 · 30 天 · 目标 100 MiB")).tag("light")
                    Text(L("标准 · 90 天 · 目标 200 MiB")).tag("standard")
                    Text(L("完整 · 不限期")).tag("full")
                }
                if case .retention = failure?.request { retry }
                Text(L("空闲时按会话汇总用量，超出容量时可能提前汇总。历史原文需从来源读取，切换模式无法恢复已汇总的逐次用量。"))
                    .font(.caption).foregroundStyle(.secondary)
            }
            if let storage, storage.compact {
                Toggle(L("索引本机新增会话正文"), isOn: Binding(
                    get: { storage.fullText }, set: { run(.fullText($0)) }
                ))
                if case .fullText = failure?.request { retry }
                Text(L("默认只搜索标题、项目和路径。开启后会增加磁盘用量，关闭会删除全文索引。"))
                    .font(.caption).foregroundStyle(.secondary)
            }
            if case .load = failure?.request { retry }
            if busy { ProgressView().controlSize(.small) }
        }
        .disabled(busy)
        .task { await perform(.load) }
    }

    @ViewBuilder private var retry: some View {
        if let failure {
            HStack {
                Text(failure.message).font(.callout).foregroundStyle(.red)
                Spacer()
                Button(L("重试")) { run(failure.request) }
            }
        }
    }

    private func run(_ request: Request) {
        Task { await perform(request) }
    }

    private func perform(_ request: Request) async {
        guard !busy else { return }
        failure = nil
        busy = true
        defer { busy = false }
        do {
            let body: Data?
            switch request {
            case .load: body = nil
            case .retention(let value): body = try JSONEncoder().encode(["retention": value])
            case .fullText(let value): body = try JSONEncoder().encode(["fullText": value])
            }
            let data = try await client.request(method: body == nil ? "GET" : "PUT", path: "/v1/storage", body: body)
            storage = try JSONDecoder().decode(Storage.self, from: data)
        } catch {
            failure = (request, error.localizedDescription)
        }
    }
}
