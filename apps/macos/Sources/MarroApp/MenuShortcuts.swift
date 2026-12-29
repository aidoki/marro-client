import AppKit
import MarroCoreKit

@MainActor
final class MenuShortcuts: NSObject, ObservableObject {
    static let shared = MenuShortcuts()
    @Published private(set) var pinned = Set(UserDefaults.standard.stringArray(forKey: "prompt.pinned") ?? [])
    let prompts = NSMenu(title: L("常用 Prompt"))
    let panels = NSMenu(title: L("打开面板"))
    let usage = NSMenu(title: L("复制用量明细"))
    weak var workspace: WorkspaceWindowController?

    override init() {
        super.init()
        for tab in WorkspaceTab.allCases where ![.timeline, .briefings, .settings].contains(tab) {
            let item = panels.addItem(withTitle: L(tab.rawValue), action: #selector(openPanel), keyEquivalent: "")
            item.image = NSImage(systemSymbolName: tab.icon, accessibilityDescription: nil)
            item.representedObject = tab
            item.target = self
        }
        var library = ToolboxPrompts()
        try? library.load()
        update(library.items)
    }

    func updateUsage(title: String, rows: [String]) {
        usage.removeAllItems()
        usage.addItem(.sectionHeader(title: title))
        if rows.isEmpty {
            usage.addItem(withTitle: L("暂无用量明细"), action: nil, keyEquivalent: "")
        }
        for row in rows {
            let item = usage.addItem(withTitle: row, action: #selector(copyUsage), keyEquivalent: "")
            item.target = self
            item.representedObject = title + " · " + row
        }
    }

    @objc private func copyUsage(_ item: NSMenuItem) {
        guard let text = item.representedObject as? String else { return }
        NSPasteboard.general.clearContents()
        if !NSPasteboard.general.setString(text, forType: .string) { NSSound.beep() }
    }

    func toggle(_ prompt: ToolboxPrompt, in items: [ToolboxPrompt]) {
        if !pinned.insert(prompt.id).inserted { pinned.remove(prompt.id) }
        update(items)
    }

    func update(_ items: [ToolboxPrompt]) {
        pinned.formIntersection(items.map(\.id))
        UserDefaults.standard.set(Array(pinned), forKey: "prompt.pinned")
        prompts.removeAllItems()
        for prompt in items where pinned.contains(prompt.id) {
            for alternate in [false, true] {
                let mode = alternate ? prompt.copyMode.alternate : prompt.copyMode
                let prefix = mode == .cli ? L("复制 CLI · ") : (alternate ? L("复制正文 · ") : "")
                let item = prompts.addItem(withTitle: prefix + prompt.title, action: #selector(copyPrompt), keyEquivalent: "")
                item.image = NSImage(systemSymbolName: mode == .cli ? "terminal" : prompt.icon, accessibilityDescription: nil)
                item.representedObject = prompt
                item.target = self
                if alternate {
                    item.keyEquivalentModifierMask = .option
                    item.isAlternate = true
                } else {
                    item.toolTip = mode == .cli ? L("复制非交互式 CLI，按住 ⌥ 复制正文") : L("复制正文，按住 ⌥ 复制非交互式 CLI")
                }
            }
        }
        if prompts.items.isEmpty {
            prompts.addItem(withTitle: L("尚未选择 Prompt"), action: nil, keyEquivalent: "")
        }
        prompts.addItem(.separator())
        prompts.addItem(withTitle: L("选择菜单栏 Prompt…"), action: #selector(manage), keyEquivalent: "").target = self
    }

    @objc private func openPanel(_ sender: NSMenuItem) {
        if let tab = sender.representedObject as? WorkspaceTab { workspace?.open(tab: tab) }
    }
    @objc private func manage() { workspace?.open(tab: .toolbox, prompts: true) }

    @objc private func copyPrompt(_ sender: NSMenuItem) {
        guard let prompt = sender.representedObject as? ToolboxPrompt else { return }
        let template = UserDefaults.standard.string(forKey: PromptCLI.key) ?? PromptCLI.standard
        let text: String
        do { text = try prompt.clipboardText(template: template, mode: sender.isAlternate ? prompt.copyMode.alternate : nil) }
        catch { NSAlert(error: error).runModal(); return }
        NSPasteboard.general.clearContents()
        if !NSPasteboard.general.setString(text, forType: .string) { NSSound.beep() }
    }
}
