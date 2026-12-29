import Foundation
import Testing
@testable import MarroCoreKit

@Test func toolboxRestoresListAndDefaultsToPromptsIfPresent() throws {
    let domain = "ToolboxTest." + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName:domain))
    defer { defaults.removePersistentDomain(forName:domain) }
    var list = ToolboxList(defaults:defaults)
    #expect(list.selected == .prompts)
    #expect(list.items == [.prompts, .models, .skills, .analysis, .arena, .fingerprint])
    list.add(.openRouter)
    list.add(.openRouter)
    #expect(!list.available.contains(.openRouter))
    #expect(list.items.count == 7)
    list.save(defaults:defaults)
    #expect(ToolboxList(defaults:defaults).selected == .prompts)
    list.removeSelection()
    #expect(list.selected == .fingerprint)
    for _ in 0..<6 { list.removeSelection() }
    list.save(defaults:defaults)
    var empty = ToolboxList(defaults:defaults)
    #expect(empty.selected == nil && empty.available == ToolboxItem.allCases)
    empty.add(.models)
    empty.add(.prompts)
    empty.save(defaults:defaults)
    #expect(ToolboxList(defaults:defaults).selected == .prompts)
    defaults.set(["unknown","arena","arena"],forKey:ToolboxList.key)
    #expect(ToolboxList(defaults:defaults).items == [.arena])
}

@Test func toolboxFindsCompletePrompts() {
    #expect(ToolboxPrompt.matching("handoff 交接").first?.title == "Handoff 模板")
    #expect(ToolboxPrompt.matching("鹈鹕 SVG").first?.title == "鹈鹕测试")
    #expect(ToolboxPrompt.matching("   ").count == ToolboxPrompt.all.count)
    #expect(ToolboxPrompt.matching("not-a-prompt").isEmpty)
    #expect(ToolboxItem.allCases.filter { $0 != .prompts }.allSatisfy { $0.url?.scheme == "https" })
}

@Test func toolboxOnlyCachesValidatedResponses() async throws {
    let directory = FileManager.default.temporaryDirectory.appending(path:UUID().uuidString)
    let file = directory.appending(path:"board")
    defer { try? FileManager.default.removeItem(at:directory) }
    func number(_ data:Data) throws -> Int { try JSONDecoder().decode(Int.self,from:data) }
    let fresh = try await ToolboxSource.load(file:file,refresh:false,maxAge:60,parse:number) { Data("42".utf8) }
    #expect(!fresh.stale && fresh.value == 42)
    let cached = try await ToolboxSource.load(file:file,refresh:false,maxAge:60,parse:number) { Data("0".utf8) }
    #expect(!cached.stale && cached.value == 42)
    let fallback = try await ToolboxSource.load(file:file,refresh:true,maxAge:60,parse:number) { Data("<html>".utf8) }
    #expect(fallback.stale && fallback.value == 42)
    let offline = try await ToolboxSource.load(file:file,refresh:false,maxAge:0,parse:number) { throw URLError(.notConnectedToInternet) }
    #expect(offline.stale && offline.value == 42)
}

@Test func toolboxPromptsSurviveRenameAndProtectDefaults() throws {
    let dir = URL.temporaryDirectory.appending(path: UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let file = dir.appending(path: "prompts.json")
    var library = ToolboxPrompts(file: file)
    try library.load()
    let initial = library.items
    #expect(Set(initial.map(\.id)).count == initial.count)
    let original = try #require(initial.first)
    var custom = ToolboxPrompt(title: original.title, text: "    code\n\nsecond line\n")
    try library.save(custom)
    #expect(library.items.count == initial.count + 1)
    #expect(library.items.first?.category == "自定义")
    custom.title = "  改名  "
    custom.category = "文档"
    try library.save(custom)
    var edited = original
    edited.title = "自定义的内置模板"
    edited.text = "新正文"
    try library.save(edited)
    try library.delete(edited)

    var reopened = ToolboxPrompts(file: file)
    try reopened.load()
    #expect(reopened.items.count == initial.count + 1)
    #expect(reopened.items.first?.text == custom.text)
    #expect(ToolboxPrompt.matching("文档 改名 second", in: reopened.items).first?.title == "改名")
    #expect(reopened.items.contains(edited))
    #expect(edited.original == original)
    try reopened.save(original)
    try reopened.delete(custom)
    try library.load()
    #expect(library.items == initial)
    #expect(!(ToolboxPrompt(title:"  ", text:"body").isValid))
    #expect(!(ToolboxPrompt(title:"title", text:"\n  ").isValid))
    try library.save(ToolboxPrompt(title:"title", text:"\n  "))
    #expect(library.items == initial)
}

@Test func promptCopyDefaultsSurviveEditingAndRestore() throws {
    let dir = URL.temporaryDirectory.appending(path: UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let file = dir.appending(path: "prompts.json")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    let legacy = #"[{"id":"handoff","title":"自定义交接","category":"接续","icon":"arrow.left.arrow.right","text":"保留我的正文"}]"#
    try Data(legacy.utf8).write(to: file)
    var library = ToolboxPrompts(file: file)
    try library.load()
    var handoff = try #require(library.items.first { $0.id == "handoff" })
    #expect(handoff.summary == nil)
    #expect(handoff.copyMode == .text)
    #expect(try handoff.clipboardText(template: "") == "保留我的正文")
    handoff.summary = "  仅预览，切勿复制  "
    handoff.copyMode = .cli
    try library.save(handoff)
    try library.load()
    let loaded = try #require(ToolboxPrompt.matching("仅预览 交接", in: library.items).first)
    #expect(loaded.summary == "仅预览，切勿复制")
    #expect(loaded.copyMode == .cli)
    #expect(try loaded.clipboardText(template: "codex e {{PROMPT}}") == "codex e \"保留我的正文\"")
    #expect(try loaded.clipboardText(template: "", mode: loaded.copyMode.alternate) == loaded.text)
    #expect(throws: PromptCLI.TemplateError.self) { try loaded.clipboardText(template: "codex") }
    let restored = try #require(loaded.restoredContent)
    try library.save(restored)
    try library.load()
    let original = try #require(library.items.first { $0.id == "handoff" })
    #expect(original.copyMode == .cli)
    #expect(original.text == handoff.original?.text)
    #expect(original.summary == handoff.original?.summary)
    #expect(library.items.filter { $0.copyMode == .cli }.count == 1)
}

@Test func customPromptSummaryIsOptionalAndNeverCopied() throws {
    let dir = URL.temporaryDirectory.appending(path: UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    var library = ToolboxPrompts(file: dir.appending(path: "prompts.json"))
    var prompt = ToolboxPrompt(title: "问候", text: "hello")
    prompt.summary = "   "
    try library.save(prompt)
    try library.load()
    let custom = try #require(library.items.first)
    #expect(custom.summary == nil)
    #expect(custom.copyMode == .text)
    #expect(try custom.clipboardText(template: "pi -p {{PROMPT}}", mode: custom.copyMode.alternate) == "pi -p \"hello\"")
    let pelican = try #require(ToolboxPrompt.matching("鹈鹕 空间").first)
    #expect(try pelican.clipboardText(template: "") == pelican.text)
    #expect(ToolboxPrompt.all.first { $0.id == "handoff" }?.copyMode == .text)
}

@Test func attributedPresetsKeepOriginalLanguageAndCopyOnlyThePrompt() throws {
    let sourced = ToolboxPrompt.all.filter { $0.source != nil }
    let claudeIDs: Set<String> = ["prove-it", "elegant-rewrite", "fix-ci", "deprecated-apis"]
    #expect(Set(sourced.map(\.id)) == claudeIDs.union(["pelican", "clarify", "speedup", "invariants", "instructions"]))
    let team = ToolboxPrompt.matching("Claude Code 团队")
    #expect(Set(team.map(\.id)) == claudeIDs)
    for prompt in team {
        let host = prompt.id == "deprecated-apis" ? "code.claude.com" : "support.claude.com"
        #expect(prompt.source?.url.host == host)
        #expect(prompt.copyMode == .text)
        #expect(prompt.summary?.isEmpty == false)
    }
    #expect(ToolboxPrompt.matching("Lauren Tan").count == 4)
    #expect(ToolboxPrompt.matching("Simon Willison").first?.id == "pelican")
    for prompt in sourced {
        #expect(prompt.source?.url.scheme == "https")
        #expect(prompt.source?.excerpt == (prompt.id == "instructions"))
        #expect(prompt.text.utf8.allSatisfy { $0 < 128 })
        #expect(try prompt.clipboardText(template: "") == prompt.text)
        #expect(try prompt.clipboardText(template: "pi -p {{PROMPT}}", mode: .cli) == "pi -p \"\(prompt.text)\"")
    }
}
