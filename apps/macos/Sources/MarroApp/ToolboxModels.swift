import SwiftUI
import MarroCoreKit

struct ToolboxModels: View {
    @State private var models: [DirectoryModel] = []
    @State private var query = ""
    @State private var selected: DirectoryModel?
    @State private var updated: Date?
    @State private var stale = false
    @State private var loading = true
    @State private var issue: String?
    @State private var revision = 0

    var body: some View {
        let visible = query.isEmpty ? models : models.filter { $0.matches(query) }
        VStack(alignment: .leading, spacing: 10) {
            Text(L("Models.dev 是开源模型数据库，可按供应商比较模型能力、上下文窗口和 Token 价格。"))
                .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            HStack(spacing: 8) {
                TextField(L("搜索模型名称、ID、供应商或能力"), text: $query)
                    .textFieldStyle(.roundedBorder)
                if !query.isEmpty {
                    Button(L("清除"), systemImage: "xmark.circle.fill") { query = "" }
                        .labelStyle(.iconOnly).buttonStyle(.borderless)
                }
                Button(L("刷新"), systemImage: "arrow.clockwise") { revision += 1 }
                    .disabled(loading)
            }
            HStack {
                Text(L("%@ 个模型", visible.count))
                Spacer()
                if loading { ProgressView().controlSize(.small) }
                if let updated {
                    if stale { Text(L("离线缓存")).foregroundStyle(.orange) }
                    Text(L("更新于 %@", updated.formatted(date: .abbreviated, time: .shortened)))
                }
            }.font(.caption).foregroundStyle(.secondary)
            if let issue {
                Label(issue, systemImage: "exclamationmark.triangle").font(.callout).foregroundStyle(.orange)
            }
            if models.isEmpty && loading {
                ProgressView(L("正在获取模型目录…")).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if visible.isEmpty {
                ContentUnavailableView(models.isEmpty ? L("暂无模型数据") : L("没有匹配的模型"),
                                       systemImage: "magnifyingglass",
                                       description: Text(models.isEmpty ? L("请稍后刷新目录。") : L("试试模型 ID、图像或推理。")))
            } else {
                ScrollView {
                    LazyVStack(spacing: 0) {
                        ForEach(visible) { model in
                            Button { selected = model } label: {
                                ModelDirectoryRow(model: model)
                            }
                            .buttonStyle(.plain)
                            .contextMenu {
                                Button(L("复制模型 ID")) { copyModelID(model.id) }
                            }
                            Divider()
                        }
                    }
                }
                Text(L("价格为每百万 Token 的美元报价。输入和输出的最低价可能来自不同供应商。"))
                    .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
        }
        .padding(14)
        .sheet(item: $selected) { ModelDirectoryDetail(model: $0) }
        .task(id: revision) {
            loading = true
            issue = nil
            do {
                let url = URL(string: "https://models.dev/catalog.json?type=all")!
                let result = try await ToolboxSource.data(url, refresh: revision > 0, maxAge: 86400, parse: DirectoryModel.parse)
                try Task.checkCancellation()
                models = result.value
                updated = result.fetchedAt
                stale = result.stale
            } catch {
                if Task.isCancelled { return }
                issue = models.isEmpty ? L("暂时无法读取 models.dev 目录。") : L("刷新失败，继续使用上次的目录。")
            }
            loading = false
        }
    }
}

private func copyModelID(_ id: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(id, forType: .string)
}

private func price(_ value: Double?) -> String {
    guard let value else { return "—" }
    return "$" + value.formatted(.number.precision(.fractionLength(0...8)))
}

private struct ModelDirectoryRow: View {
    let model: DirectoryModel
    var body: some View {
        HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 4) {
                Text(model.name).font(.headline).lineLimit(1)
                Text(model.id).font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 14) { context; rates }
                    VStack(alignment: .leading, spacing: 3) { context; rates }
                }.font(.caption).monospacedDigit()
            }
            Spacer(minLength: 0)
            Image(systemName: "chevron.forward").foregroundStyle(.tertiary)
        }
        .padding(.vertical, 6).contentShape(Rectangle())
    }

    private var context: some View {
        Text(L("上下文 %@", model.context?.formatted() ?? "—")).foregroundStyle(.secondary)
    }

    private var rates: some View {
        Text(L("输入 %@   输出 %@", price(model.lowestInput), price(model.lowestOutput)))
    }
}

private struct ModelDirectoryDetail: View {
    let model: DirectoryModel
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(model.name).font(.title2.bold())
                Spacer()
                Button(L("完成")) { dismiss() }.keyboardShortcut(.cancelAction)
            }
            HStack {
                Text(model.id).font(.system(.callout, design: .monospaced)).textSelection(.enabled)
                Button(L("复制 ID"), systemImage: "doc.on.doc") { copyModelID(model.id) }
                    .labelStyle(.iconOnly).buttonStyle(.borderless).help(L("复制模型 ID"))
            }
            Divider()
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 10) {
                    if !model.description.isEmpty {
                        Text(model.description).textSelection(.enabled).foregroundStyle(.secondary)
                    }
                    LabeledContent(L("上下文窗口"), value: model.context?.formatted() ?? "—")
                    LabeledContent(L("最大输出"), value: model.outputLimit?.formatted() ?? "—")
                    if !model.inputs.isEmpty { LabeledContent(L("输入格式"), value: model.inputs.joined(separator: "、")) }
                    if !model.outputs.isEmpty { LabeledContent(L("输出格式"), value: model.outputs.joined(separator: "、")) }
                    if !model.capabilities.isEmpty { LabeledContent(L("能力"), value: model.capabilities.joined(separator: "、")) }
                    if !model.released.isEmpty { LabeledContent(L("发布日期"), value: model.released) }
                    if !model.updated.isEmpty { LabeledContent(L("模型更新日期"), value: model.updated) }
                    Divider()
                    Text(L("供应商报价")).font(.headline)
                    Text(L("美元 / 百万 Token · 基础单价，不含长上下文等分档费率"))
                        .font(.caption).foregroundStyle(.secondary)
                    if model.offers.isEmpty { Text(L("未公布价格")).foregroundStyle(.secondary) }
                    ForEach(model.offers) { offer in
                        VStack(alignment: .leading, spacing: 4) {
                            Text(offer.provider).fontWeight(.medium)
                            Text(offer.id).font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
                            HStack {
                                Text(L("输入 %@", price(offer.input)))
                                Text(L("输出 %@", price(offer.output)))
                                Text(L("缓存读取 %@", price(offer.cacheRead)))
                                Text(L("缓存写入 %@", price(offer.cacheWrite)))
                            }.font(.callout).monospacedDigit()
                        }
                        Divider()
                    }
                }.padding(.trailing, 10)
            }
        }
        .padding(18)
        .frame(width: 530, height: 480)
    }
}
