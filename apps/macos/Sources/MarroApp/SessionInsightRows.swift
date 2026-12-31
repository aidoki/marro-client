import AppKit
import SwiftUI
import MarroCoreKit

struct InsightPath: View {
    let path: String
    var isFile = false

    var body: some View {
        HStack(spacing: 7) {
            Image(systemName: isFile ? "doc" : "folder.fill")
                .foregroundStyle(isFile ? Color.secondary : Color.accentColor)
            let leaf = (path as NSString).lastPathComponent
            HStack(spacing: 0) {
                if let range = path.range(of: leaf, options: .backwards), range.lowerBound > path.startIndex {
                    Text(verbatim: String(path[..<range.lowerBound]))
                        .foregroundStyle(.secondary).truncationMode(.middle)
                }
                Text(verbatim: leaf).fontWeight(.medium).truncationMode(.middle).layoutPriority(1)
            }
            .font(.callout).lineLimit(1).textSelection(.enabled).help(path)
            Spacer(minLength: 0)
            CopyPathButton(path: path)
        }
    }
}

struct CopyPathButton: View {
    let path: String
    @State private var copied = false

    var body: some View {
        let label = copied ? L("已复制") : L("复制完整路径")
        Button(label, systemImage: copied ? "checkmark" : "doc.on.doc") {
            NSPasteboard.general.clearContents()
            copied = NSPasteboard.general.setString(path, forType: .string)
        }
        .buttonStyle(.borderless).labelStyle(.iconOnly)
        .help(label)
        .accessibilityValue(Text(verbatim: path))
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(1.5))
            if !Task.isCancelled { copied = false }
        }
    }
}

struct InsightList: View {
    let ranking: SessionRanking
    var usageCount: Int? = nil
    @State private var expanded = false

    private var isModel: Bool { usageCount != nil }
    private var limit: Int { isModel ? 3 : 5 }
    private var summary: String {
        if let usageCount {
            return L("%@ 条记录 · %@ Token", usageCount.formatted(), MarroFormat.tokens(ranking.total))
        }
        return L("%@ 种工具 · %@ 次调用", ranking.rows.count, (ranking.total ?? 0).formatted())
    }

    var body: some View {
        GroupBox {
            VStack(spacing: 0) {
                HStack {
                    Image(systemName: isModel ? "cpu" : "wrench.and.screwdriver")
                        .foregroundStyle(isModel ? Color.blue : Color.orange)
                    Text(isModel ? L("模型用量") : L("工具调用")).font(.headline)
                    Spacer()
                    Text(summary).font(.caption).foregroundStyle(.secondary)
                }.padding(.vertical, 6)
                ForEach(ranking.rows.prefix(expanded ? ranking.rows.count : limit)) { row in
                    Divider()
                    HStack(spacing: 10) {
                        Text(verbatim: row.id.isEmpty ? L("未知模型") : row.id)
                            .lineLimit(1).truncationMode(.middle)
                            .textSelection(.enabled).help(row.id)
                        Spacer(minLength: 0)
                        if let n = row.amount, let total = ranking.total, total > 0 {
                            let share = Double(n) / Double(total)
                            ProgressView(value: share).controlSize(.small).frame(width: 86)
                                .accessibilityHidden(true)
                            Text(share > 0 && share < 0.001 ? "<0.1%" : share.formatted(.percent.precision(.fractionLength(1))))
                                .font(.caption).foregroundStyle(.secondary)
                                .frame(width: 52, alignment: .trailing)
                        }
                        Text(isModel ? MarroFormat.tokens(row.amount) : L("%@ 次", (row.amount ?? 0).formatted()))
                            .fontWeight(.medium).frame(width: 72, alignment: .trailing)
                            .help(row.amount.map { $0.formatted() + (isModel ? " Token" : L(" 次")) } ?? L("未记录"))
                    }
                    .font(.callout).monospacedDigit().padding(.vertical, 6)
                }
                if ranking.rows.count > limit {
                    Divider()
                    Button(expanded ? L("收起") : L("查看全部 %@ 项", ranking.rows.count)) { expanded.toggle() }
                        .buttonStyle(.link).font(.callout).padding(.top, 6)
                }
            }
            .padding(.horizontal, 6)
        }
    }
}
