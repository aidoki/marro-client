import AppKit
import SwiftUI
import MarroCoreKit

struct PromptLibrary: View {
    @ObservedObject private var shortcuts = MenuShortcuts.shared
    @State private var library = ToolboxPrompts()
    @State private var query = ""
    @State private var reading: ToolboxPrompt?
    @State private var editing: ToolboxPrompt?
    @State private var removal: ToolboxPrompt?
    @State private var configuringCLI = false
    @AppStorage(PromptCLI.key) private var template = PromptCLI.standard
    @State private var loadError: String?
    @State private var actionError: String?

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text(ToolboxItem.prompts.title).font(.title2.bold()).fixedSize()
                Spacer(minLength: 0)
                TextField(L("搜索 Prompt"), text: $query)
                    .textFieldStyle(.roundedBorder).frame(maxWidth: 195)
                Button(L("CLI 复制模板"), systemImage: "terminal") { configuringCLI = true }
                    .labelStyle(.iconOnly).help(L("设置非交互式 CLI 复制模板"))
                Button(L("新建"), systemImage: "plus") {
                    editing = ToolboxPrompt()
                }
                .keyboardShortcut("n", modifiers: .command)
                .disabled(loadError != nil)
                .help(L("新建 Prompt (⌘N)"))
            }
            .padding(.horizontal, 16).frame(height: 54)
            Divider()
            if let loadError {
                ContentUnavailableView {
                    Label(L("无法读取 Prompt"), systemImage: "exclamationmark.triangle")
                } description: {
                    Text(loadError)
                } actions: {
                    Button(L("重试"), action: load)
                }
            } else {
                grid
            }
        }
        .onAppear(perform: load)
        .sheet(isPresented: $configuringCLI) {
            PromptCommandEditor(draft: template, sample: L("解释一下帕累托最优")) { template = $0 }
        }
        .sheet(item: $editing) { prompt in
            PromptEditor(draft: prompt, creating: prompt.title.isEmpty) { draft in
                try library.save(draft)
                shortcuts.update(library.items)
                if ToolboxPrompt.matching(query, in: library.items).allSatisfy({ $0.id != draft.id }) {
                    query = ""
                }
            }
        }
        .sheet(item: $reading) { prompt in
            VStack(alignment: .leading, spacing: 16) {
                Label(prompt.title, systemImage: prompt.icon).font(.title2.bold()).lineLimit(2)
                ScrollView {
                    VStack(alignment: .leading, spacing: 10) {
                        PromptSource(prompt: prompt)
                        if let summary = prompt.summary {
                            Text(verbatim: summary).foregroundStyle(.secondary)
                            Divider()
                        }
                        Text(verbatim: prompt.text).textSelection(.enabled).lineSpacing(4)
                    }.frame(maxWidth: .infinity, alignment: .leading)
                }.frame(minHeight: 120, maxHeight: 280)
                HStack {
                    Button(L("编辑"), systemImage: "pencil") { edit(prompt) }
                    Spacer()
                    Button(L("关闭")) { reading = nil }.keyboardShortcut(.cancelAction)
                    PromptCopyMenu(prompt: prompt, template: $template).keyboardShortcut(.defaultAction)
                }
            }.padding(20).frame(width: 470)
        }
        .alert(removal?.isBuiltIn == true ? L("恢复内置原文？") : L("删除 Prompt？"),
               isPresented: Binding(get: { removal != nil }, set: { if !$0 { removal = nil } }),
               presenting: removal) { prompt in
            Button(L("取消"), role: .cancel) {}
            Button(prompt.isBuiltIn ? L("恢复原文") : L("删除"), role: .destructive) {
                do {
                    if let original = prompt.restoredContent {
                        try library.save(original)
                    } else {
                        try library.delete(prompt)
                    }
                    shortcuts.update(library.items)
                } catch { actionError = error.localizedDescription }
            }
        } message: { prompt in
            Text(prompt.isBuiltIn ? L("恢复「%@」的内置内容，保留默认复制方式。", prompt.title) : L("将从本机删除「%@」。此操作无法撤销。", prompt.title))
        }
        .alert(L("无法更新 Prompt"), isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
            Button(L("好"), role: .cancel) {}
        } message: { Text(actionError ?? "") }
    }

    private var grid: some View {
        let prompts = ToolboxPrompt.matching(query, in: library.items)
        return GeometryReader { geometry in
            let count = geometry.size.width >= 825 ? 3 : geometry.size.width >= 470 ? 2 : 1
            ScrollView {
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 12), count: count), spacing: 12) {
                    ForEach(prompts) { prompt in
                        GroupBox {
                            VStack(alignment: .leading, spacing: 9) {
                                HStack(spacing: 6) {
                                    Button { reading = prompt } label: {
                                        HStack(spacing: 6) {
                                            Image(systemName: prompt.icon).foregroundStyle(.tint)
                                            Text(verbatim: prompt.title).font(.headline).lineLimit(1)
                                        }
                                    }.buttonStyle(.plain).help(prompt.title)
                                    Spacer(minLength: 0)
                                    Button { shortcuts.toggle(prompt, in: library.items) } label: {
                                        Image(systemName: shortcuts.pinned.contains(prompt.id) ? "pin.fill" : "pin")
                                    }
                                    .buttonStyle(.borderless)
                                    .help(shortcuts.pinned.contains(prompt.id) ? L("从菜单栏移除") : L("在菜单栏显示"))
                                    Menu { actions(prompt) } label: {
                                        Label(L("管理 Prompt"), systemImage: "ellipsis.circle")
                                    }
                                    .menuStyle(.borderlessButton).menuIndicator(.hidden)
                                    .labelStyle(.iconOnly).fixedSize().help(L("管理 Prompt"))
                                }
                                Button { reading = prompt } label: {
                                    VStack(alignment: .leading, spacing: 2) {
                                        if let summary = prompt.summary {
                                            Text(verbatim: summary).lineLimit(1).help(summary)
                                        }
                                        Text(verbatim: prompt.text)
                                            .foregroundStyle(.secondary)
                                            .lineLimit(prompt.summary == nil ? 3 : 2, reservesSpace: true)
                                    }
                                    .font(.callout)
                                    .multilineTextAlignment(.leading)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .contentShape(Rectangle())
                                }.buttonStyle(.plain).help(L("查看完整 Prompt"))
                                HStack {
                                    if prompt.source != nil {
                                        PromptSource(prompt: prompt, compact: true)
                                    } else {
                                        Text(verbatim: prompt.category).font(.caption).foregroundStyle(.secondary)
                                            .lineLimit(1).help(prompt.category)
                                    }
                                    Spacer(minLength: 2)
                                    Button(L("全文")) { reading = prompt }.buttonStyle(.link).fixedSize()
                                    PromptCopyMenu(prompt: prompt, template: $template).fixedSize()
                                }.controlSize(.small)
                            }
                            .padding(8)
                        }
                        .contextMenu { actions(prompt) }
                    }
                }.padding(14)
            }
            .overlay {
                if prompts.isEmpty { ContentUnavailableView.search(text: query) }
            }
        }
    }

    @ViewBuilder private func actions(_ prompt: ToolboxPrompt) -> some View {
        Button(shortcuts.pinned.contains(prompt.id) ? L("从菜单栏移除") : L("在菜单栏显示"), systemImage: "menubar.rectangle") {
            shortcuts.toggle(prompt, in: library.items)
        }
        Button(L("编辑…"), systemImage: "pencil") { edit(prompt) }
        if let original = prompt.restoredContent {
            Button(L("恢复内置原文…"), systemImage: "arrow.counterclockwise") { removal = prompt }
                .disabled(original == prompt)
        } else {
            Button(L("删除…"), systemImage: "trash", role: .destructive) { removal = prompt }
        }
    }

    private func load() {
        do {
            try library.load()
            loadError = nil
        } catch { loadError = error.localizedDescription }
    }

    private func edit(_ prompt: ToolboxPrompt) {
        reading = nil
        editing = prompt
    }
}

private struct PromptSource: View {
    let prompt: ToolboxPrompt
    var compact = false

    var body: some View {
        if let source = prompt.source {
            let edited = prompt.original?.text != prompt.text
            let prefix = edited ? L("改编自 ") : (source.excerpt ? L("英文节选 · ") : L("来源 · "))
            let title = prefix + source.author + " ↗"
            Link(compact ? source.author + " ↗" : title, destination: source.url)
                .font(.caption).lineLimit(1).help(title).accessibilityLabel(title)
        }
    }
}

private struct PromptCopyMenu: View {
    let prompt: ToolboxPrompt
    @Binding var template: String
    @State private var configuring = false
    @State private var copied: String?
    @State private var error: String?
    private var usesCLI: Bool { prompt.copyMode == .cli }

    var body: some View {
        Menu {
            Button(L("复制正文"), systemImage: "doc.on.doc") { copy(.text) }.keyboardShortcut(nil)
            Button(L("复制非交互式 CLI"), systemImage: "terminal") { copy(.cli) }.keyboardShortcut(nil)
            Divider()
            Button(L("设置 CLI 复制模板…"), systemImage: "slider.horizontal.3") { configuring = true }
                .keyboardShortcut(nil)
        } label: {
            Label(copied ?? (usesCLI ? L("复制 CLI") : L("复制")), systemImage: copied == nil ? (usesCLI ? "terminal" : "doc.on.doc") : "checkmark")
        } primaryAction: {
            copy(prompt.copyMode)
        }
        .menuStyle(.button)
        .help(usesCLI ? L("点按复制非交互式 CLI，默认方式可在编辑中更改") : L("点按复制正文，默认方式可在编辑中更改"))
        .sheet(isPresented: $configuring) {
            PromptCommandEditor(draft: template, sample: prompt.text) { template = $0 }
        }
        .alert(L("无法复制"), isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Button(L("好"), role: .cancel) {}
        } message: { Text(error ?? "") }
        .task(id: copied) {
            guard copied != nil else { return }
            try? await Task.sleep(for: .seconds(1.6))
            if !Task.isCancelled { copied = nil }
        }
    }

    private func copy(_ mode: ToolboxPrompt.CopyMode) {
        let text: String
        do { text = try prompt.clipboardText(template: template, mode: mode) }
        catch { self.error = error.localizedDescription; return }
        NSPasteboard.general.clearContents()
        if NSPasteboard.general.setString(text, forType: .string) {
            copied = mode == .cli ? L("已复制 CLI") : L("已复制")
        } else {
            error = L("写入剪贴板失败，请重试。")
        }
    }
}

private struct PromptCommandEditor: View {
    @Environment(\.dismiss) private var dismiss
    @State var draft: String
    let sample: String
    let save: (String) -> Void

    var body: some View {
        let preview = Result { try PromptCLI.command(template: draft, prompt: sample) }
        VStack(alignment: .leading, spacing: 14) {
            Label(L("CLI 复制模板"), systemImage: "terminal").font(.title2.bold())
            Text(L("所有常用 Prompt 共用此模板。用 {{PROMPT}} 表示正文，复制时自动加引号并转义。"))
                .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            TextField("pi -p {{PROMPT}}", text: $draft, axis: .vertical)
                .font(.system(.body, design: .monospaced))
                .autocorrectionDisabled()
                .lineLimit(3...6).textFieldStyle(.roundedBorder)
            Text(L("命令预览")).font(.headline)
            ScrollView {
                Group {
                    switch preview {
                    case .success(let command): Text(verbatim: command).textSelection(.enabled)
                    case .failure(let error): Text(error.localizedDescription).foregroundStyle(.red)
                    }
                }.font(.system(.callout, design: .monospaced))
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(height: 82).padding(10)
            .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
            Text(L("只复制到剪贴板，不会运行命令。")).font(.caption).foregroundStyle(.secondary)
            HStack {
                Button(L("恢复默认")) { draft = PromptCLI.standard }
                    .disabled(draft == PromptCLI.standard)
                Spacer()
                Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("保存")) {
                    save(draft.trimmingCharacters(in: .whitespacesAndNewlines))
                    dismiss()
                }
                .keyboardShortcut(.defaultAction).disabled((try? preview.get()) == nil)
            }
        }
        .padding(20).frame(width: 500)
    }
}

struct PromptEditor: View {
    @Environment(\.dismiss) private var dismiss
    @State var draft: ToolboxPrompt
    let creating: Bool
    let save: (ToolboxPrompt) throws -> Void
    @State private var errorMessage: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(creating ? L("新建 Prompt") : L("编辑 Prompt")).font(.title2.bold())
            Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 10) {
                GridRow {
                    Text(L("标题"))
                    TextField(L("给 Prompt 起个名字"), text: $draft.title)
                }
                GridRow {
                    Text(L("分类"))
                    TextField(L("自定义（可选）"), text: $draft.category)
                }
                GridRow {
                    Text(L("简介"))
                    TextField(L("用途或背景（可选，不会复制）"), text: Binding(
                        get: { draft.summary ?? "" }, set: { draft.summary = $0 }
                    ))
                }
                GridRow {
                    Text(L("默认复制"))
                    Picker(L("默认复制"), selection: $draft.copyMode) {
                        Text(L("原文")).tag(ToolboxPrompt.CopyMode.text)
                        Text(L("非交互式 CLI")).tag(ToolboxPrompt.CopyMode.cli)
                    }
                    .pickerStyle(.segmented).labelsHidden().fixedSize()
                }
            }.textFieldStyle(.roundedBorder)
            VStack(alignment: .leading, spacing: 6) {
                HStack { Text(L("正文")); Spacer(); PromptSource(prompt: draft) }
                TextEditor(text: $draft.text)
                    .font(.body)
                    .padding(6)
                    .frame(height: 200)
                    .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
                    .overlay(RoundedRectangle(cornerRadius: 6).stroke(.separator))
            }
            if let errorMessage { Text(errorMessage).foregroundStyle(.red) }
            HStack {
                if draft.isBuiltIn {
                    Text(L("内置模板，可随时恢复原文")).font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Button(L("取消"), role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("保存")) {
                    do {
                        try save(draft)
                        dismiss()
                    } catch { errorMessage = error.localizedDescription }
                }
                .keyboardShortcut(.defaultAction).disabled(!draft.isValid)
            }
        }
        .padding(20).frame(width: 490)
    }
}
