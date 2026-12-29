import Foundation

public enum ToolboxItem: String, CaseIterable, Identifiable, Sendable {
    case prompts, models, skills, analysis, arena, fingerprint, huggingFace, openRouter
    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .prompts: return L("常用 Prompt")
        case .models: return L("模型目录")
        case .skills: return L("Skills 榜单")
        case .analysis: return "Artificial Analysis"
        case .arena: return L("Arena 榜单")
        case .fingerprint: return L("模型指纹检测")
        case .huggingFace: return "Hugging Face"
        case .openRouter: return L("OpenRouter 排行")
        }
    }

    public var icon: String {
        switch self {
        case .prompts: return "text.bubble"
        case .models: return "square.stack.3d.up"
        case .skills: return "puzzlepiece.extension"
        case .analysis: return "chart.bar.xaxis"
        case .arena: return "trophy"
        case .fingerprint: return "touchid"
        case .huggingFace: return "cube"
        case .openRouter: return "chart.line.uptrend.xyaxis"
        }
    }

    public var url: URL? {
        switch self {
        case .prompts: return nil
        case .models: return URL(string: "https://models.dev/")
        case .skills: return URL(string: "https://www.skills.sh/")
        case .analysis: return URL(string: "https://artificialanalysis.ai/leaderboards/models")
        case .arena: return URL(string: "https://arena.ai/leaderboard")
        case .fingerprint: return URL(string: "https://lm.ikale.io/")
        case .huggingFace: return URL(string: "https://huggingface.co/models")
        case .openRouter: return URL(string: "https://openrouter.ai/rankings")
        }
    }
}

public struct ToolboxList: Equatable, Sendable {
    public private(set) var items: [ToolboxItem]
    public var selected: ToolboxItem?
    public var available: [ToolboxItem] { ToolboxItem.allCases.filter { !items.contains($0) } }
    public static let key = "toolbox.items.v1"

    public init(defaults: UserDefaults = .standard) {
        if let saved = defaults.stringArray(forKey: Self.key) {
            var seen = Set<ToolboxItem>()
            items = saved.compactMap(ToolboxItem.init(rawValue:)).filter { seen.insert($0).inserted }
        } else {
            items = [.prompts, .models, .skills, .analysis, .arena, .fingerprint]
        }
        selected = items.contains(.prompts) ? .prompts : items.first
    }

    public mutating func add(_ item: ToolboxItem) {
        if !items.contains(item) { items.append(item) }
        selected = item
    }

    public mutating func removeSelection() {
        guard let selected, let index = items.firstIndex(of: selected) else { return }
        items.remove(at: index)
        self.selected = items.isEmpty ? nil : items[min(index, items.count - 1)]
    }

    public func save(defaults: UserDefaults = .standard) {
        defaults.set(items.map(\.rawValue), forKey: Self.key)
    }
}

public struct ToolboxPrompt: Identifiable, Codable, Equatable, Sendable {
    public enum CopyMode: String, Codable, Sendable {
        case text, cli

        public var alternate: Self { self == .text ? .cli : .text }
    }

    public let id: String
    public var title: String
    public var category: String
    public let icon: String
    public var text: String
    public var summary: String?
    // Older saved prompts have neither a summary nor a copy preference.
    private var preferredCopy: CopyMode?

    public var copyMode: CopyMode {
        get { preferredCopy ?? .text }
        set { preferredCopy = newValue == .text ? nil : newValue }
    }

    public func clipboardText(template: String, mode: CopyMode? = nil) throws -> String {
        switch mode ?? copyMode {
        case .text: return text
        case .cli: return try PromptCLI.command(template: template, prompt: text)
        }
    }

    public init(title: String = "", category: String = "", text: String = "") {
        self.init(id: UUID().uuidString, title: title, category: category, icon: "text.bubble", text: text)
    }

    private init(id: String, title: String, category: String, icon: String, summary: String? = nil, text: String) {
        self.id = id
        self.title = title
        self.category = category
        self.icon = icon
        self.summary = summary
        self.text = text
    }

    public var source: (author: String, url: URL, excerpt: Bool)? {
        let post: String
        switch id {
        case "pelican":
            return ("Simon Willison", URL(string: "https://simonwillison.net/2024/Oct/25/pelicans-on-a-bicycle/")!, false)
        case "clarify": post = "2104744961904394699"
        case "speedup", "invariants": post = "2126754224843473374"
        case "instructions": post = "2128595523787431957"
        case "prove-it", "elegant-rewrite", "fix-ci":
            return (L("Claude Code 团队"), URL(string: "https://support.claude.com/en/articles/14554000-claude-code-power-user-tips")!, false)
        case "deprecated-apis":
            return (L("Claude Code 团队"), URL(string: "https://code.claude.com/docs/en/common-workflows")!, false)
        default: return nil
        }
        return ("Lauren Tan", URL(string: "https://x.com/poteto/status/\(post)")!, id == "instructions")
    }

    public var original: Self? { Self.all.first { $0.id == id } }
    public var restoredContent: Self? {
        guard var restored = original else { return nil }
        restored.copyMode = copyMode
        return restored
    }
    public var isBuiltIn: Bool { original != nil }
    public var isValid: Bool {
        !title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
        !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    public static let all: [Self] = [
        .init(id: "pelican", title: L("鹈鹕测试"), category: L("模型评测"), icon: "bicycle",
              summary: L("用经典 SVG 绘图题比较模型的空间理解。"),
              text: "Generate an SVG of a pelican riding a bicycle"),
        .init(id: "handoff", title: L("Handoff 模板"), category: L("会话接续"), icon: "arrow.left.arrow.right",
              summary: L("换会话或换助手前，交代进度和下一步。"),
              text: L("请将当前任务整理成能直接交给下一位助手的交接单。写清目标、已确认的约束、关键文件和分支、已完成的修改及验证结果、未解决的问题。最后给出下一步可以直接执行的操作。请标记未经验证的推断，省略密钥和对话原文。")),
        .init(id: "project", title: L("读懂项目"), category: L("开发"), icon: "folder",
              summary: L("跟着一次请求熟悉陌生代码库。"),
              text: L("请从入口文件出发，沿一条典型请求梳理项目。列出关键模块、数据流和可运行的最小示例。每个结论给出对应的文件路径。先只读分析，列出仍需确认的问题。")),
        .init(id: "review", title: L("代码审查"), category: L("开发"), icon: "checklist",
              summary: L("合并前优先找可能影响用户的改动。"),
              text: L("审查当前改动，优先找会造成数据丢失、行为回退或权限越界的问题。按影响排序，逐项写明文件位置、触发条件、实际后果和最小验证方法。如果没有发现问题，请说明尚未覆盖的场景。")),
        .init(id: "debug", title: L("定位故障"), category: L("调试"), icon: "ladybug",
              summary: L("用小实验逐个排除故障原因。"),
              text: L("根据现有日志与代码整理最短复现步骤。列出最可能的三个原因，为每个原因设计一个能证伪它的小实验。先运行风险最低且区分度最高的实验，根据结果更新判断。")),
        .init(id: "compare", title: L("方案比较"), category: L("决策"), icon: "scale.3d",
              summary: L("对照成本、风险和回退难度做取舍。"),
              text: L("针对当前目标，给出两种可行方案。用相同标准比较实现成本、维护成本、失败模式和回退难度。给出推荐方案，说明什么证据会让你改变选择。")),
        .init(id: "compact", title: L("上下文压缩"), category: L("会话接续"), icon: "text.alignleft",
              summary: L("长对话快到上限时，提炼关键决定。"),
              text: L("请把当前对话压缩成一份不超过 300 字的工作备忘录。保留决策及依据、明确的偏好、待确认项与后续行动。删去已推翻的假设和重复尝试，保留复现所需的命令与路径。")),
        .init(id: "tests", title: L("测试设计"), category: L("开发"), icon: "testtube.2",
              summary: L("从用户操作出发，补齐边界和异常场景。"),
              text: L("从用户可观察到的行为出发，列出正常路径、边界值和失败恢复场景。每个场景写明初始状态、触发动作、预期结果，指出哪一项最适合作为本次改动的回归测试。")),
        .init(id: "clarify", title: L("需求复述"), category: L("规划"), icon: "bubble.left.and.bubble.right",
              summary: L("动手前，让助手复述目标和问题。"),
              text: "restate in your own words what you think my goals are and what the problem i'm trying to solve is"),
        .init(id: "speedup", title: L("百倍提速实验"), category: L("性能"), icon: "speedometer",
              summary: L("用激进目标寻找值得重做的慢路径。"),
              text: "make this 100x faster"),
        .init(id: "invariants", title: L("从故障提炼规则"), category: L("测试"), icon: "checkmark.shield",
              summary: L("让同类问题换一种输入也能被发现。"),
              text: "turn every bug we've ever fixed into a property test"),
        .init(id: "instructions", title: L("精简项目指令"), category: L("开发"), icon: "doc.text.magnifyingglass",
              summary: L("英文节选 · 检查项目中的助手指令。"),
              text: "Audit all unstructured agent-facing text in this repo (AGENTS.md, skills, cursor rules, architecture/spec markdown docs)"),
        .init(id: "prove-it", title: L("验证改动"), category: L("验证"), icon: "checkmark.seal",
              summary: L("助手说已完成时，让它拿出运行证据。"),
              text: "Prove to me this works."),
        .init(id: "elegant-rewrite", title: L("优雅重写"), category: L("重构"), icon: "wand.and.stars",
              summary: L("补丁越叠越多时，让助手重新实现。"),
              text: "Knowing everything you know now, scrap this and implement the elegant solution."),
        .init(id: "fix-ci", title: L("修复 CI 测试"), category: L("测试"), icon: "wrench.and.screwdriver",
              summary: L("让助手排查并修复 CI 中失败的测试。"),
              text: "go fix the failing CI tests"),
        .init(id: "deprecated-apis", title: L("排查废弃 API"), category: L("维护"), icon: "magnifyingglass",
              summary: L("升级依赖前，找出仍在使用的旧接口。"),
              text: "find deprecated API usage in our codebase")
    ]

    public static func matching(_ query: String, in prompts: [Self] = all) -> [Self] {
        let terms = query.split(whereSeparator: \.isWhitespace)
        return prompts.filter { item in
            let content = [item.title, item.category, item.summary ?? "", item.text, item.source?.author ?? ""].joined(separator: " ")
            return terms.allSatisfy { content.localizedCaseInsensitiveContains(String($0)) }
        }
    }
}

/// Only user templates and edits are stored. Restoring an original removes its override.
public struct ToolboxPrompts {
    private let file: URL
    private var saved: [ToolboxPrompt] = []

    public init(file: URL = URL(fileURLWithPath: UnixSocketClient.defaultDataDir()).appending(path: "toolbox-prompts.json")) {
        self.file = file
    }

    public var items: [ToolboxPrompt] {
        saved.filter { !$0.isBuiltIn } + ToolboxPrompt.all.map { original in
            saved.first { $0.id == original.id } ?? original
        }
    }

    public mutating func load() throws {
        do {
            saved = try JSONDecoder().decode([ToolboxPrompt].self, from: Data(contentsOf: file))
        } catch CocoaError.fileReadNoSuchFile {
            saved = []
        }
    }

    public mutating func save(_ draft: ToolboxPrompt) throws {
        guard draft.isValid else { return }
        var prompt = draft
        prompt.title = prompt.title.trimmingCharacters(in: .whitespacesAndNewlines)
        prompt.category = prompt.category.trimmingCharacters(in: .whitespacesAndNewlines)
        prompt.summary = prompt.summary?.trimmingCharacters(in: .whitespacesAndNewlines)
        if prompt.summary?.isEmpty == true { prompt.summary = nil }
        if prompt.category.isEmpty { prompt.category = L("自定义") }
        var next = saved
        if let index = next.firstIndex(where: { $0.id == prompt.id }) {
            next[index] = prompt
        } else {
            next.insert(prompt, at: 0)
        }
        try persist(next.filter { $0 != $0.original })
    }

    public mutating func delete(_ prompt: ToolboxPrompt) throws {
        guard !prompt.isBuiltIn else { return }
        try persist(saved.filter { $0.id != prompt.id })
    }

    private mutating func persist(_ next: [ToolboxPrompt]) throws {
        try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try JSONEncoder().encode(next).write(to: file, options: .atomic)
        saved = next
    }
}
