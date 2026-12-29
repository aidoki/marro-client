import SwiftUI
import MarroCoreKit

struct ToolboxRankings: View {
    let client: UnixSocketClient
    @State var board: ModelBoard
    @State private var days = 7
    @State private var apiKey = ""
    @State private var result: ModelRankings?
    @State private var failure: String?
    @State private var pending: Task<Void, Never>?

    var body: some View {
        GroupBox {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label(L("近期模型排名"), systemImage: "chart.bar.xaxis").font(.headline)
                    Spacer()
                    if pending != nil {
                        ProgressView().controlSize(.small)
                        Button(L("取消"), action: cancel)
                    } else {
                        Button(result == nil ? L("查询榜单") : L("刷新"), action: load)
                            .buttonStyle(.borderedProminent)
                            .disabled(board == .intelligence && apiKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                }
                controls
                Text(L("模型名和用量留在本机。同一模型的不同推理档位会分别列出。"))
                    .font(.callout).foregroundStyle(.secondary)
                if let failure {
                    Label(failure, systemImage: "info.circle").foregroundStyle(.secondary)
                }
                if let result {
                    Divider()
                    rankings(result)
                }
                source.font(.caption)
            }.padding(6)
        }
        .onChange(of: days, clear)
        .onChange(of: board, clear)
        .onChange(of: apiKey, clear)
        .onDisappear {
            cancel()
            apiKey = ""
            clear()
        }
    }

    @ViewBuilder private var controls: some View {
        HStack {
            Picker(L("选择时间范围"), selection: $days) {
                Text(L("7 天")).tag(7)
                Text(L("30 天")).tag(30)
            }.pickerStyle(.segmented).labelsHidden().fixedSize()
            if board != .intelligence {
                Picker(L("榜单"), selection: $board) {
                    Text(L("文本（风格控制）")).tag(ModelBoard.text)
                    Text(L("网页开发")).tag(ModelBoard.webDev)
                    Text("Agent").tag(ModelBoard.agent)
                }.labelsHidden().fixedSize()
            }
        }.disabled(pending != nil)
        if board == .intelligence {
            HStack {
                SecureField(L("API 密钥"), text: $apiKey)
                    .textFieldStyle(.roundedBorder)
                    .disabled(pending != nil)
                Link(L("获取密钥"), destination: URL(string: "https://artificialanalysis.ai/api-key-management-redirect")!)
                Link(L("使用条款"), destination: URL(string: "https://artificialanalysiscdn.com/legal/ProDataPlatformTerms.pdf")!)
            }
            Text(L("仅供本人内部使用。密钥只发给 Artificial Analysis，Marro 不保存。"))
                .font(.callout).foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var source: some View {
        if board == .intelligence {
            Link("Source: Artificial Analysis (artificialanalysis.ai)", destination: URL(string: "https://artificialanalysis.ai/")!)
        } else {
            HStack {
                Link("Arena Leaderboard Dataset", destination: URL(string: "https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset")!)
                Link("CC BY 4.0", destination: URL(string: "https://creativecommons.org/licenses/by/4.0/")!)
            }
        }
    }

    @ViewBuilder private func rankings(_ data: ModelRankings) -> some View {
        Text(L("已匹配 %@ / %@ 个近期模型", data.modelCount - data.unmatched.count, data.modelCount))
            .font(.headline)
        Text(board == .intelligence
             ? L("Marro 按智能指数 %@ 在本机为 %@ 个有评分的条目排序，同分并列。", data.edition, data.rankedCount)
             : L("%@ 发布 · 从 %@ 个条目中筛选，保留 Arena 原排名。", data.edition, data.rankedCount))
            .font(.callout).foregroundStyle(.secondary)
        if !data.matches.isEmpty {
            Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 7) {
                GridRow {
                    Text(L("排名")).gridColumnAlignment(.trailing)
                    Text(L("模型")).frame(maxWidth: .infinity, alignment: .leading)
                    if board != .intelligence {
                        Text(board == .agent ? "IPS" : L("评分")).gridColumnAlignment(.trailing)
                    }
                }.font(.caption).foregroundStyle(.secondary)
                ForEach(data.matches.indices, id: \.self) { index in
                    let row = data.matches[index]
                    GridRow(alignment: .firstTextBaseline) {
                        Text(String(row.rank)).monospacedDigit()
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: row.name).fontWeight(.medium)
                            Text(verbatim: row.localModels.joined(separator: " · "))
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        if let score = row.arenaScore {
                            Text(score, format: .number.precision(.fractionLength(board == .agent ? 3 : 1)))
                                .monospacedDigit()
                        }
                    }
                }
            }
        }
        if !data.unmatched.isEmpty {
            Text(L("未匹配 · %@", data.unmatched.joined(separator: MarroLanguage.english ? ", " : "、")))
                .font(.callout).foregroundStyle(.secondary)
        }
    }

    private func clear() {
        result = nil
        failure = nil
    }

    private func cancel() {
        pending?.cancel()
        pending = nil
    }

    private func load() {
        guard pending == nil else { return }
        clear()
        pending = Task {
            do {
                let usage = try await client.fetchUsage(days: days, allModels: true)
                try Task.checkCancellation()
                let rankings = try await board.load(models: usage.models?.map(\.model) ?? [], apiKey: apiKey)
                guard !Task.isCancelled else { return }
                result = rankings
            } catch {
                guard !Task.isCancelled else { return }
                failure = error.localizedDescription
            }
            pending = nil
        }
    }
}
