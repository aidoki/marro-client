import SwiftUI
import MarroCoreKit

struct BriefingPromptEditor: View {
    let client: UnixSocketClient
    let kind: String
    @Environment(\.dismiss) private var dismiss
    @State private var prompt: Prompt?
    @State private var draft = ""
    @State private var preview = false
    @State private var saving = false
    @State private var failure: String?

    private struct Prompt: Decodable {
        let text, defaultText, prefix, suffix: String
    }

    private var path: String { "/v1/briefing-prompts/\(kind)" }
    private var text: String { draft.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var label: String { MarroFormat.briefingKindLabel(kind) }

    private var sendingNotice: String {
        switch kind {
        case "morning": L("生成晨报时，所选工具会收到提示词、工作主题和状态，可能分多次发送并产生费用。请勿填写密钥。")
        case "daily", "weekly": L("所选工具会收到提示词、工作目标、操作和结果摘要，可能分多次发送并产生费用。请勿填写密钥。")
        default: L("生成总结时，所选工具会收到提示词和最多 60 个工作主题及其状态，可能产生费用。请勿填写密钥。")
        }
    }

    private var example: String {
        if kind == "daily" || kind == "weekly" {
            return MarroLanguage.english
                ? #"[{"work":"W1","project":"P1","groups":["G1","G2"],"goal":"Search filters","actions":["Edit file"],"claim":"test_passed","refs":["E1"],"outcomes":["passed"]}]"#
                : #"[{"work":"W1","project":"P1","groups":["G1","G2"],"goal":"搜索筛选","actions":["编辑文件"],"claim":"test_passed","refs":["E1"],"outcomes":["passed"]}]"#
        }
        return MarroLanguage.english ? #"[{"Title":"Fix duplicate search results","Status":"verified"}]"# : #"[{"Title":"修复搜索结果重复的问题","Status":"verified"}]"#
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("\(label) Prompt").font(.title2.bold())
                Spacer()
                Picker(L("显示方式"), selection: $preview) {
                    Text(L("编辑")).tag(false)
                    Text(L("完整提示词示例")).tag(true)
                }.pickerStyle(.segmented).labelsHidden().fixedSize().disabled(prompt == nil)
            }
            if let prompt {
                Text(preview ? L("以下示例包含写作要求和示例记录，不会调用模型。") : L("自定义%@的重点、语言和格式。保存后从下次生成起生效，已有简报保持不变。", label))
                    .foregroundStyle(.secondary)
                Group {
                    if preview {
                        ScrollView {
                            Text(verbatim: prompt.prefix + text + prompt.suffix + "\n" + example)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .textSelection(.enabled)
                        }.padding(5)
                    } else {
                        TextEditor(text: $draft)
                            .accessibilityLabel(L("%@写作要求", label))
                            .autocorrectionDisabled()
                    }
                }
                .font(.body).lineSpacing(4).padding(8)
                .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(.separator))
                Text(sendingNotice)
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            } else if failure == nil {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                Spacer()
            }
            if let failure {
                Text(failure).foregroundStyle(.red).lineLimit(3).help(failure)
            }
            HStack {
                if let prompt {
                    Button(L("恢复默认")) { draft = prompt.defaultText }
                        .disabled(text == prompt.defaultText)
                } else if failure != nil {
                    Button(L("重试")) { Task { await load() } }
                }
                Spacer()
                Button(L("取消")) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(L("保存")) { Task { await save() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(prompt == nil || text.isEmpty || text == prompt?.text)
            }
        }
        .padding(20).frame(width: 536, height: 410)
        .disabled(saving)
        .task { await load() }
    }

    private func load() async {
        failure = nil
        do {
            let value = try await client.get(Prompt.self, path: path)
            draft = value.text
            prompt = value
        } catch { failure = L("读取失败，%@", error.localizedDescription) }
    }

    private func save() async {
        saving = true
        defer { saving = false }
        do {
            try await client.putJSON(["text": text], to: path)
            dismiss()
        } catch { failure = L("保存失败，%@", error.localizedDescription) }
    }
}
