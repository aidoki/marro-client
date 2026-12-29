import SwiftUI
import MarroCoreKit

struct ProjectExportSheet: View {
    let plan: ProjectSessionExport
    let client: UnixSocketClient
    @Environment(\.dismiss) private var dismiss
    @State private var includeAll = false
    @State private var format = ProjectSessionExport.Format.both
    @State private var job: Task<Void, Never>?
    @State private var completed = 0
    @State private var output: URL?
    @State private var failure: String?

    private var count: Int { includeAll ? plan.all.count : plan.visible.count }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 12) {
                Image(systemName: "folder").font(.title).foregroundStyle(.tint)
                VStack(alignment: .leading, spacing: 4) {
                    Text(L("导出项目会话")).font(.title2.bold())
                    Text("\(plan.host) · \(plan.path.isEmpty ? L("未记录工作目录") : plan.path)")
                        .font(.callout).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                        .help(plan.path)
                }
            }
            Divider()
            if let output {
                Label(L("已导出 %@ 个会话", count), systemImage: "checkmark.circle.fill").foregroundStyle(.green)
                Text(output.path).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                HStack {
                    Button(L("在访达中显示")) { NSWorkspace.shared.activateFileViewerSelecting([output]) }
                    Spacer()
                    Button(L("完成")) { dismiss() }.keyboardShortcut(.defaultAction)
                }
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    Text(L("导出范围")).font(.headline)
                    Picker(L("导出范围"), selection: $includeAll) {
                        Text(L("当前筛选结果（%@）", plan.visible.count)).tag(false)
                        Text(L("项目全部会话（%@）", plan.all.count)).tag(true)
                    }
                    .labelsHidden().pickerStyle(.radioGroup).disabled(job != nil)
                    if includeAll && plan.all.count > plan.visible.count {
                        Text(L("将包含当前筛选外的 %@ 个会话，可能含后台或隐藏记录。", plan.all.count - plan.visible.count))
                            .font(.callout).foregroundStyle(.orange)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
                VStack(alignment: .leading, spacing: 8) {
                    Text(L("文件格式")).font(.headline)
                    Picker(L("文件格式"), selection: $format) {
                        ForEach(ProjectSessionExport.Format.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                    }
                    .labelsHidden().pickerStyle(.segmented).disabled(job != nil)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    Text(L("将在新文件夹中按会话分别保存文件，并生成项目索引。"))
                        .font(.callout).foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Divider()
                Label(L("已同步的对话、工具记录和用量可能含敏感信息，请在分享前检查。"), systemImage: "lock.shield")
                    .font(.callout).foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                if let failure {
                    Text(failure).foregroundStyle(.red).fixedSize(horizontal: false, vertical: true)
                }
                HStack {
                    if let job {
                        ProgressView(value: Double(completed), total: Double(count))
                        Text("\(completed) / \(count)").monospacedDigit()
                        Button(L("停止导出")) { job.cancel() }.keyboardShortcut(.cancelAction)
                    } else {
                        Spacer()
                        Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                        Button(L("选择文件夹并导出…")) { chooseDestination() }
                            .disabled(count == 0).keyboardShortcut(.defaultAction)
                    }
                }
            }
        }
        .padding(24).frame(width: 448)
        .interactiveDismissDisabled(job != nil)
        .onDisappear { job?.cancel() }
    }

    private func chooseDestination() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.canCreateDirectories = true
        panel.prompt = L("导出")
        panel.message = L("选择保存位置，将为这 %@ 个会话新建一个文件夹。", count)
        guard panel.runModal() == .OK, let directory = panel.url else { return }
        completed = 0
        failure = nil
        job = Task {
            defer { job = nil }
            do {
                output = try await plan.export(to: directory, format: format, includeAll: includeAll, client: client) {
                    completed = $0
                }
            } catch is CancellationError {
                completed = 0
            } catch {
                failure = L("导出失败。%@", error.localizedDescription)
            }
        }
    }
}
