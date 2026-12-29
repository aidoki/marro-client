import AppKit
import SwiftUI
import MarroCoreKit

@MainActor
final class QuickSearchPanelController: NSObject, NSWindowDelegate {
    private var panel: NSPanel?
    private let client: UnixSocketClient
    private let onOpenSession: (String) -> Void

    init(client: UnixSocketClient, onOpenSession: @escaping (String) -> Void) {
        self.client = client
        self.onOpenSession = onOpenSession
        super.init()
    }

    func toggle() {
        if let p = panel, p.isVisible {
            close()
        } else {
            show()
        }
    }

    func show() {
        if panel == nil {
            let size = NSSize(width: 640, height: 420)
            let p = NSPanel(
                contentRect: NSRect(origin: .zero, size: size),
                styleMask: [.titled, .closable, .resizable, .fullSizeContentView],
                backing: .buffered,
                defer: true
            )
            p.title = L("搜索会话")
            p.titlebarAppearsTransparent = true
            p.isFloatingPanel = true
            p.level = .floating
            p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
            p.isMovableByWindowBackground = true
            p.delegate = self

            let view = QuickSearchView(
                client: client,
                onOpenSession: { [weak self] sessionID in
                    self?.close()
                    self?.onOpenSession(sessionID)
                },
                onClose: { [weak self] in self?.close() }
            )
            // Keep the panel size independent of empty, loading and result views.
            let host = NSHostingController(rootView: view)
            host.sizingOptions = []
            p.contentViewController = host
            p.contentMinSize = NSSize(width: 400, height: 260)
            p.setContentSize(size)
            panel = p
        }

        if let p = panel {
            if let screen = NSScreen.main {
                let frame = screen.visibleFrame
                let x = frame.midX - p.frame.width / 2
                let y = frame.maxY - p.frame.height - 110
                p.setFrameOrigin(NSPoint(x: x, y: y))
            }
            p.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    func close() {
        panel?.delegate = nil
        panel?.orderOut(nil)
        panel?.contentViewController = nil
        panel = nil
    }

    func windowDidResignKey(_ notification: Notification) {
        close()
    }
}

private struct QuickSearchView: View {
    let client: UnixSocketClient
    let onOpenSession: (String) -> Void
    let onClose: () -> Void

    @State private var searchState = QuickSearchState()
    @State private var errorMsg: String?
    private enum CopyAction: Equatable {
        case handoff(String)
        case resume(String)
    }
    @State private var copied: CopyAction?
    @State private var searchTask: Task<Void, Never>?
    @State private var hosts: [HostInfo] = []
    @State private var host = ""
    @State private var agent = ""
    @State private var selectedID: String?
    @State private var includeHidden = false
    @AppStorage(SessionVisibility.key) private var visibility = Data()

    var body: some View {
        VStack(spacing: 0) {
            SessionSearchField(onChange: scheduleSearch, onMove: moveSelection, onSubmit: submit)
                .padding(.horizontal, 16)
                .padding(.vertical, 12)

            HStack {
                Picker(L("主机"), selection: $host) {
                    Text(L("全部主机")).tag("")
                    Text(L("本机")).tag("local")
                    ForEach(hosts) { h in
                        Text(h.label.isEmpty ? h.hostID : h.label).tag(h.hostID)
                    }
                }
                .onChange(of: host) { scheduleSearch(searchState.query) }
                Picker(L("工具"), selection: $agent) {
                    Text(L("全部工具")).tag("")
                    ForEach(["codex", "claude", "agy", "pi", "opencode"], id: \.self) { id in
                        Text(MarroFormat.agentDisplayName(id)).tag(id)
                    }
                }
                .onChange(of: agent) { scheduleSearch(searchState.query) }
                Spacer()
                Toggle(isOn:$includeHidden) { Image(systemName:includeHidden ? "eye" : "eye.slash") }
                    .toggleStyle(.button).help(L("包含已隐藏的会话"))
                    .onChange(of:includeHidden) { scheduleSearch(searchState.query) }
                    .onChange(of:visibility) { scheduleSearch(searchState.query) }
                if !searchState.hits.isEmpty {
                    Text(L("↑ ↓ 选择 · ↩ 打开")).foregroundStyle(.secondary).font(.caption)
                }
            }
            .labelsHidden()
            .controlSize(.small)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, 16)
            .padding(.bottom, 10)

            Divider()

            if let errorMsg {
                Text(errorMsg)
                    .font(.caption)
                    .foregroundStyle(.red)
                    .padding()
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else if searchState.query.isEmpty {
                ContentUnavailableView(L("搜索本机和远端会话"), systemImage: "magnifyingglass",
                                       description: Text("Codex · Claude Code · Antigravity · Pi · OpenCode"))
                    .frame(maxHeight: .infinity)
            } else {
                ScrollViewReader { proxy in
                    List(searchState.isSearching ? [] : searchState.hits, selection: $selectedID) { hit in
                        resultRow(hit).tag(hit.id)
                    }
                    .listStyle(.inset)
                    .overlay {
                        if searchState.isSearching {
                            ProgressView(L("搜索中…"))
                        } else if searchState.hits.isEmpty {
                            Text(L("未找到匹配记录"))
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                        }
                    }
                    .onChange(of: selectedID) { _, id in
                        if let id { proxy.scrollTo(id) }
                    }
                    .onKeyPress(.return) { submit(); return .handled }
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .task {
            if let snapshot = try? await client.fetchSnapshot() {
                hosts = snapshot.hosts.filter { $0.hostID != "local" }
            }
        }
        .onExitCommand(perform: onClose)
        .onDisappear { searchTask?.cancel() }
    }

    private func resultRow(_ hit: SearchHit) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                if let id = hit.nativeID, !id.isEmpty {
                    Text(highlighted(id))
                        .font(.system(.caption, design: .monospaced))
                        .lineLimit(1).truncationMode(.middle)
                        .help(id)
                }
                Spacer()
                Text("\(MarroFormat.agentDisplayName(hit.agent)) · \(hit.hostID == "local" ? L("本机") : hit.hostID)")
                    .font(.caption2)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(.quaternary, in: Capsule())
            }
            Text(highlighted(hit.title.isEmpty ? L("未命名会话") : hit.title))
                .font(.subheadline.weight(.semibold))
                .lineLimit(1)
            if let path = hit.projectPath {
                Label { Text(highlighted(path)).lineLimit(1).truncationMode(.middle) }
                    icon: { Image(systemName: "folder") }
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .help(path)
            }
            if hit.kind != "session", !hit.content.isEmpty {
                Text(highlighted(hit.content))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }
            HStack(spacing: 10) {
                if let ts = hit.ts {
                    Text(MarroFormat.shortTime(fromUnixMs: ts)).font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                if let command = hit.resumeCommand {
                    Button(copied == .resume(hit.sessionID) ? L("已复制") : L("复制恢复命令")) {
                        copy(command, action: .resume(hit.sessionID))
                    }
                    .buttonStyle(.borderless)
                    .font(.caption)
                    .help(command)
                }
                Button(copied == .handoff(hit.sessionID) ? L("已复制") : L("复制接续")) {
                    Task {
                        if let md = try? await client.fetchHandoff(sessionID: hit.sessionID) {
                            copy(md, action: .handoff(hit.sessionID))
                        }
                    }
                }
                .buttonStyle(.borderless)
                .font(.caption2)
                Button(L("打开会话")) {
                    onOpenSession(hit.sessionID)
                }
                .buttonStyle(.bordered)
                .controlSize(.mini)
            }
        }
        .padding(.vertical, 4)
        .contentShape(Rectangle())
        .onTapGesture(count: 2) { onOpenSession(hit.sessionID) }
    }

    private func highlighted(_ text: String) -> AttributedString {
        var result = AttributedString(text)
        for word in searchState.query.split(whereSeparator: \.isWhitespace) {
            if let range = result.range(of: String(word), options: .caseInsensitive) {
                result[range].inlinePresentationIntent = .stronglyEmphasized
                result[range].foregroundColor = .primary
            }
        }
        return result
    }

    private func submit() {
        guard let first = searchState.submittableSessionID else { return }
        onOpenSession(searchState.hits.first { $0.id == selectedID }?.sessionID ?? first)
    }

    private func moveSelection(_ offset: Int) {
        let hits = searchState.hits
        guard !hits.isEmpty else { return }
        let index = hits.firstIndex { $0.id == selectedID } ?? 0
        selectedID = hits[min(max(0, index + offset), hits.count - 1)].id
    }

    private func scheduleSearch(_ text: String) {
        searchTask?.cancel()
        selectedID = nil
        searchState.beginQuery(text)
        errorMsg = nil
        let targetQuery = searchState.query
        guard !targetQuery.isEmpty else { return }

        searchTask = Task {
            // Coalesce edits within one frame before starting non-cancellable socket I/O.
            try? await Task.sleep(nanoseconds: 16_000_000)
            guard !Task.isCancelled else { return }
            do {
                let res = try await client.searchSessions(query: targetQuery, host: host, agent: agent, includeHidden: includeHidden)
                guard !Task.isCancelled else { return }
                searchState.applyResults(res, forQuery: targetQuery)
                selectedID = res.first?.id
            } catch {
                guard !Task.isCancelled else { return }
                searchState.applyError(forQuery: targetQuery)
                errorMsg = error.localizedDescription
            }
        }
    }

    private func copy(_ text: String, action: CopyAction) {
        NSPasteboard.general.clearContents()
        guard NSPasteboard.general.setString(text, forType: .string) else { return }
        copied = action
        Task {
            try? await Task.sleep(nanoseconds: 1_200_000_000)
            if copied == action { copied = nil }
        }
    }
}

private struct SessionSearchField: NSViewRepresentable {
    let onChange: (String) -> Void
    let onMove: (Int) -> Void
    let onSubmit: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeNSView(context: Context) -> NSSearchField {
        let field = NSSearchField()
        field.placeholderString = L("搜索会话 ID、标题、项目或路径")
        field.controlSize = .large
        field.delegate = context.coordinator
        DispatchQueue.main.async { field.window?.makeFirstResponder(field) }
        return field
    }

    func updateNSView(_ field: NSSearchField, context: Context) {
        context.coordinator.parent = self
    }

    final class Coordinator: NSObject, NSSearchFieldDelegate {
        var parent: SessionSearchField
        init(_ parent: SessionSearchField) { self.parent = parent }

        func controlTextDidChange(_ notification: Notification) {
            if let field = notification.object as? NSSearchField {
                // Invalidate the old selection while the input method owns the text.
                let composing = (field.currentEditor() as? NSTextView)?.hasMarkedText() == true
                parent.onChange(composing ? "" : field.stringValue)
            }
        }

        func control(_ control: NSControl, textView: NSTextView, doCommandBy selector: Selector) -> Bool {
            guard !textView.hasMarkedText() else { return false }
            switch selector {
            case #selector(NSResponder.insertNewline(_:)): parent.onSubmit()
            case #selector(NSResponder.moveUp(_:)): parent.onMove(-1)
            case #selector(NSResponder.moveDown(_:)): parent.onMove(1)
            default: return false
            }
            return true
        }
    }
}
