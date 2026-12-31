import MarroCoreKit
import SwiftUI

struct UsageRankingCard: View {
    private struct Row: Identifiable {
        let id: String
        let title: String
        let tokens: Int64
        let costUSD: Double?
        var sessions: Int64?
        var modes: [ModelModeUsage] = []
    }

    private let title: String
    private let rows: [Row]
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var expanded: Set<String> = []

    init(models: [ModelRankItem]) {
        title = L("模型分布")
        rows = models.prefix(8).map { model in
            Row(id: model.id, title: model.model, tokens: model.tokens, costUSD: model.costUSD, modes: model.modes ?? [])
        }
    }

    init(projects: [ProjectRankItem]) {
        title = L("项目分布")
        rows = projects.prefix(8).map { project in
            Row(id: project.id, title: (project.project as NSString).lastPathComponent, tokens: project.tokens,
                costUSD: project.costUSD, sessions: project.sessions)
        }
    }

    var body: some View {
        let peak = max(1, rows.map(\.tokens).max() ?? 0)
        Grid(alignment: .trailing, horizontalSpacing: 8, verticalSpacing: 0) {
            GridRow(alignment: .firstTextBaseline) {
                Text(title).font(.headline).fixedSize().foregroundStyle(.primary).gridColumnAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !rows.isEmpty {
                    if rows.first?.sessions != nil { Text(L("会话")).fixedSize() }
                    Text(L("Token"))
                    Text(L("费用"))
                }
            }
            .font(.caption2)
            .foregroundStyle(.secondary)
            if rows.isEmpty {
                Text(L("暂无数据")).font(.caption).foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 8)
            }
            ForEach(rows) { row in
                let mixed = row.modes.count > 1
                let open = expanded.contains(row.id)
                GridRow(alignment: .firstTextBaseline) {
                    if mixed {
                        Button { toggle(row.id) } label: {
                            HStack(spacing: 4) {
                                Text(row.title).minimumScaleFactor(0.9).truncationMode(.middle)
                                Image(systemName: open ? "chevron.down" : "chevron.right")
                                    .font(.system(size: 9, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                    .frame(width: 8)
                                    .accessibilityHidden(true)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .help(row.title + " · " + L("按速度查看 Token 和费用"))
                        .accessibilityValue(open ? L("已展开") : L("已折叠"))
                    } else {
                        Text(row.title).minimumScaleFactor(0.9).truncationMode(.middle).help(row.title)
                    }
                    Group {
                        if let sessions = row.sessions { Text(sessions.formatted()) }
                        Text(MarroFormat.tokens(row.tokens))
                        Text(MarroFormat.usd(row.costUSD))
                    }
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(.primary.opacity(0.8))
                    .fixedSize()
                }
                .font(.caption.weight(.medium))
                .lineLimit(1)
                .padding(.top, 8)
                .padding(.bottom, 3)
                .contentShape(Rectangle())
                .onTapGesture { if mixed { toggle(row.id) } }

                if mixed && open {
                    ForEach(row.modes) { mode in
                        GridRow(alignment: .firstTextBaseline) {
                            modeLabel(mode.speed).padding(.leading, 10)
                            Text(MarroFormat.tokens(mode.tokens)).fixedSize()
                            Text(MarroFormat.usd(mode.costUSD)).fixedSize()
                        }
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(.secondary)
                        .padding(.bottom, 4)
                        .accessibilityElement(children: .combine)
                    }
                }

                GeometryReader { geo in
                    RoundedRectangle(cornerRadius: 2)
                        .fill(Color.accentColor.opacity(0.75))
                        .frame(width: max(4, geo.size.width * CGFloat(row.tokens) / CGFloat(peak)))
                }
                .frame(height: 4)
                .gridCellUnsizedAxes(.horizontal)
                .contentShape(Rectangle())
                .onTapGesture { toggle(row.id) }
                .allowsHitTesting(mixed)
                .accessibilityHidden(true)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 10))
    }

    private func toggle(_ id: String) {
        withAnimation(reduceMotion ? nil : .snappy) { expanded.formSymmetricDifference([id]) }
    }

    @ViewBuilder private func modeLabel(_ speed: String) -> some View {
        switch speed {
        case "base":
            Text(L("基础档")).help(L("包括标准模式和未记录速度的用量。"))
        case "fast", "ultrafast":
            Text(speed == "fast" ? "Fast" : "Ultrafast").foregroundStyle(.blue)
        default:
            Text(speed)
        }
    }
}
