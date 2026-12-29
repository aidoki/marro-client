import AppKit
import SwiftUI
import MarroCoreKit

struct ToolboxGuide {
    let headline: String
    let introduction: String
    private(set) var board: ModelBoard?
    private(set) var quickCheckCommand: String?
    let action: String
    let steps: [(String,String)]
    let links: [(String,String)]
    let note: String

    init?(_ item: ToolboxItem) {
        switch item {
        case .analysis:
            board = .intelligence
            headline = L("对比模型能力、速度和价格")
            introduction = L("Artificial Analysis 是独立的 AI 评测平台。智能指数综合编程、科学和知识工作等多项测试，榜单还列出价格和速度，方便权衡效果与成本。")
            action = L("打开模型榜单")
            steps = [
                (L("选评测维度"),L("先看与你的任务相关的评测，例如写代码或推理。记录模型版本与推理档位。")),
                (L("对比响应速度"),L("交互式任务关注首个 Token 的等待时间，长文生成还要看每秒输出量。")),
                (L("核算成本"),L("选两三个候选模型，在「模型目录」查输入和输出单价，再用同一组任务试跑。"))
            ]
            links = [(L("模型对比"),"https://artificialanalysis.ai/models")]
            note = L("同名模型在不同供应商上的速度和价格可能不同。")
        case .arena:
            board = .text
            headline = L("按任务查看用户偏好")
            introduction = L("Arena 由加州大学伯克利分校的研究人员发起。用户盲选同一问题下更喜欢的回答，榜单按任务汇总这些两两对比的投票。")
            action = L("打开 Arena 总榜")
            steps = [
                (L("选分榜"),L("日常问答看文本，前端开发看网页开发，图像生成看文生图。")),
                (L("核对版本"),L("区分正式版和预览版，留意模型名后的推理档位。")),
                (L("比较可信度"),L("一起看评分、投票数量和置信区间。差距很小时，用自己的任务再比较一次。"))
            ]
            links = [(L("文本"),"https://arena.ai/leaderboard/chat/text"),
                     (L("网页开发"),"https://arena.ai/leaderboard/code/webdev"),
                     (L("文生图"),"https://arena.ai/leaderboard/text-to-image")]
            note = L("用户偏好会受回答风格影响。涉及事实或代码时，还需要独立验证结果。")
        case .fingerprint:
            headline = L("接口背后是哪款模型？")
            introduction = L("模型随机选数时，往往偏爱某些数字、区间和尾数。Dubias 把这些偏好与参考库比对，帮你核对接口声称使用的模型。")
            quickCheckCommand = "npx lmfpd@latest --codex-cli -m gpt-6.2-sol -e low"
            action = L("在 Dubias 网页手动检测")
            steps = [
                (L("复制提示词"),L("选择手动模式，无需 API 密钥。")),
                (L("采集数字"),L("在新对话中发送提示词，把约 300 个数字的完整回复粘回检测页。")),
                (L("比对结果"),L("新开几次对话重复采样，看最相近的模型是否一致。"))
            ]
            links = [(L("项目说明"),"https://github.com/Ikaleio/dubias")]
            note = L("参考库可能缺少真实模型，排名第一也不能证明模型身份。只粘贴数字。")
        case .huggingFace:
            headline = L("查找可下载的模型")
            introduction = L("Hugging Face 汇集模型权重、模型卡和使用示例，可按任务与运行框架筛选。")
            action = L("浏览模型库")
            steps = [
                (L("选择任务"),L("从文本生成、向量检索或图像分类等任务开始，缩小列表。")),
                (L("检查运行条件"),L("核对参数量、量化格式、所需内存以及支持的推理框架。")),
                (L("阅读模型卡"),L("查看许可证、训练数据说明、已知限制与示例输入。"))
            ]
            links = [(L("模型卡说明"),"https://huggingface.co/docs/hub/model-cards")]
            note = L("同一模型的不同版本可能有不同的许可证和运行要求。")
        case .openRouter:
            headline = L("了解模型的实际使用趋势")
            introduction = L("OpenRouter 按平台上的用量展示热门模型，适合了解近期有哪些模型被更多应用采用。")
            action = L("打开用量排行")
            steps = [
                (L("选择时间范围"),L("比较短期和长期用量，区分近期热度和持续使用。")),
                (L("查看模型详情"),L("打开候选模型，核对上下文窗口、价格和可用供应商。")),
                (L("验证实际效果"),L("用同一条常用 Prompt 对比输出，记录延迟与费用。"))
            ]
            links = [(L("模型列表"),"https://openrouter.ai/models")]
            note = L("用量也受价格和平台覆盖范围影响。模型质量可结合 Arena 和独立评测判断。")
        default: return nil
        }
    }
}

struct GuidePage: View {
    let guide: ToolboxGuide
    let url: URL
    let client: UnixSocketClient

    var body: some View {
        ScrollView {
            VStack(alignment:.leading, spacing:16) {
                Text(guide.headline).font(.title3.bold())
                Text(guide.introduction).foregroundStyle(.secondary).lineSpacing(3)
                if let board = guide.board {
                    ToolboxRankings(client: client, board: board)
                }
                if let command = guide.quickCheckCommand {
                    FingerprintQuickCheck(command: command)
                }
                Link(destination:url) {
                    Label(guide.action,systemImage:"arrow.up.right.square")
                }.buttonStyle(.borderedProminent)
                Divider()
                ForEach(guide.steps.indices, id:\.self) { i in
                    HStack(alignment:.top,spacing:12) {
                        Image(systemName:"\(i+1).circle.fill").font(.title2).foregroundStyle(.tint)
                        VStack(alignment:.leading,spacing:5) {
                            Text(guide.steps[i].0).font(.headline)
                            Text(guide.steps[i].1).foregroundStyle(.secondary).lineSpacing(3)
                        }
                    }
                }
                Divider()
                HStack(spacing:12) {
                    ForEach(guide.links.indices, id:\.self) { i in
                        if let destination = URL(string:guide.links[i].1) {
                            Link(destination:destination) {
                                Label(guide.links[i].0,systemImage:"arrow.up.right")
                            }.buttonStyle(.bordered)
                        }
                    }
                }
                Label(guide.note,systemImage:"info.circle").font(.callout).foregroundStyle(.secondary)
            }
            .fixedSize(horizontal:false,vertical:true)
            .frame(maxWidth:680,alignment:.leading)
            .frame(maxWidth:.infinity,alignment:.leading)
            .padding(20)
        }
    }
}

private struct FingerprintQuickCheck: View {
    let command: String
    @State private var copied = false
    @State private var copyFailed = false

    private var instructions: URL {
        MarroLanguage.english
            ? URL(string: "https://lm.ikale.io/docs/en/cli/#codex-cli")!
            : URL(string: "https://lm.ikale.io/docs/cli/#codex-cli")!
    }

    var body: some View {
        GroupBox {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label(L("快速检测 · Codex CLI"), systemImage: "terminal").font(.headline)
                    Spacer()
                    Link(destination: instructions) {
                        Label(L("CLI 说明"), systemImage: "arrow.up.right")
                    }.buttonStyle(.link)
                }
                Text(L("需要 Node.js 22 或更高版本。登录本机 Codex CLI 后，复制命令到终端运行。"))
                    .foregroundStyle(.secondary).lineSpacing(3)
                HStack(spacing: 6) {
                    Text(verbatim: command)
                        .font(.system(.callout, design: .monospaced))
                        .textSelection(.enabled)
                        .layoutPriority(1)
                    Spacer(minLength: 0)
                    ViewThatFits(in: .horizontal) {
                        copyButton
                        copyButton.labelStyle(.iconOnly)
                    }
                    .buttonStyle(.borderedProminent)
                    .help(copied ? L("已复制") : L("复制命令"))
                }
                Text(L("运行时会消耗 Codex 订阅额度，无需填写 API 密钥或接口地址。"))
                    .font(.callout).foregroundStyle(.secondary)
            }.padding(6)
        }
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(1.6))
            if !Task.isCancelled { copied = false }
        }
        .alert(L("无法复制"), isPresented: $copyFailed) {
            Button(L("好"), role: .cancel) {}
        } message: {
            Text(L("写入剪贴板失败，请重试。"))
        }
    }

    private var copyButton: some View {
        Button(copied ? L("已复制") : L("复制命令"), systemImage: copied ? "checkmark" : "doc.on.doc") {
            let board = NSPasteboard.general
            board.clearContents()
            copied = board.setString(command, forType: .string)
            copyFailed = !copied
        }
    }
}
