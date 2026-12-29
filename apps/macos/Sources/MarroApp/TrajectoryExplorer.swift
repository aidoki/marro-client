import SwiftUI
import MarroCoreKit

struct TrajectoryExplorer: View {
    let records: [SessionRecord]
    @Binding var focus: String?
    @State private var trace: Trajectory?
    @State private var timeline = TraceTimeline([],duration:false)
    @State private var durationAvailable = false
    @State private var filter = Trajectory.Filter()
    @State private var range: ClosedRange<Double>?
    @State private var selection: String?
    @State private var boundary: SessionRecord?
    @State private var search = ""

    private var filtering: Bool {
        filter.errors || !filter.kind.isEmpty || !filter.query.isEmpty || range != nil
    }

    var body: some View {
        Group {
            if let trace {
                ScrollViewReader { proxy in
                    VStack(spacing:6) {
                        controls(trace)
                        TrajectoryTimeline(timeline:timeline,selected:boundary?.id ?? selection,range:$range) { id in
                            reveal(id,trace,proxy)
                        }
                        Divider()
                        ledger(trace,proxy)
                    }
                    .onChange(of:range) { _,window in
                        filter.rangeIDs = window.map { timeline.intersecting($0) }
                        selection = nil
                        boundary = nil
                    }
                    .onAppear {
                        if let focus { reveal(focus,trace,proxy) }
                    }
                }
            } else {
                ProgressView(L("整理会话轨迹…")).frame(maxWidth:.infinity,maxHeight:.infinity)
            }
        }
        .task {
            let source = records
            let data = await Task.detached { (Trajectory(source),TraceTimeline(source,duration:true)) }.value
            guard !Task.isCancelled else { return }
            timeline = data.1
            durationAvailable = timeline.timed
            trace = data.0
        }
        .task(id:search) {
            if !search.isEmpty { try? await Task.sleep(for:.milliseconds(160)) }
            if !Task.isCancelled { filter.query = search.trimmingCharacters(in:.whitespacesAndNewlines) }
        }
    }

    private func controls(_ trace: Trajectory) -> some View {
        HStack(spacing:8) {
            Button(timeline.timed ? L("时长") : L("顺序"),systemImage:timeline.timed ? "clock" : "list.number") {
                range = nil
                timeline = TraceTimeline(records,duration:!timeline.timed)
            }.disabled(!durationAvailable)
                .help(durationAvailable ? L("切换实测时长和记录顺序") : L("缺少操作起止时间，按记录顺序显示"))
            Group {
                foldButton(L("轮次"),folded:!filter.foldedTurns.isEmpty) {
                    filter.foldedTurns = filter.foldedTurns.isEmpty ? trace.turns : []
                }.disabled(trace.turns.isEmpty)
                foldButton(L("调用"),folded:!filter.foldedRuns.isEmpty) {
                    filter.foldedRuns = filter.foldedRuns.isEmpty ? trace.runs : []
                }.disabled(trace.runs.isEmpty)
                foldButton(L("子调用"),folded:filter.foldChildren) { filter.foldChildren.toggle() }
                    .disabled(!trace.hasChildren)
            }.disabled(filtering)
            Spacer(minLength:0)
            TextField(L("搜索轨迹"),text:$search).textFieldStyle(.roundedBorder)
                .frame(minWidth:90,idealWidth:180,maxWidth:260)
            Menu {
                Toggle(L("仅错误"),isOn:$filter.errors)
                Picker(L("类型"),selection:$filter.kind) {
                    Text(L("全部类型")).tag("")
                    ForEach(Set(records.map(\.Kind)).sorted(),id:\.self) { kind in
                        Text(kind).tag(kind)
                    }
                }
            } label: {
                Image(systemName:filter.errors || !filter.kind.isEmpty ? "line.3.horizontal.decrease.circle.fill" : "line.3.horizontal.decrease.circle")
            }.menuStyle(.borderlessButton).fixedSize().help(L("筛选类型和错误"))
        }.controlSize(.small)
    }

    private func foldButton(_ title:String,folded:Bool,action:@escaping () -> Void) -> some View {
        Button(title,systemImage:folded ? "plus.square" : "minus.square",action:action)
            .help((folded ? L("展开全部") : L("折叠全部"))+title)
    }

    private func ledger(_ trace: Trajectory,_ proxy: ScrollViewProxy) -> some View {
        let rows = trace.visible(filter)
        let selected = selection.flatMap { key in rows.first { $0.id == key } }
        return VStack(spacing:4) {
            List(rows,selection:$selection) { row in
                TraceLine(row:row,canFold:!filtering,turnFolded:filter.foldedTurns.contains(row.turn),
                          runFolded:row.run.map(filter.foldedRuns.contains) ?? false,
                          foldTurn:{ toggle(row.turn,in:&filter.foldedTurns) },
                          foldRun:{ if let run = row.run { toggle(run,in:&filter.foldedRuns) } })
                    .tag(row.id)
                    .listRowInsets(EdgeInsets(top:1,leading:2,bottom:1,trailing:4))
            }
            .listStyle(.plain).environment(\.defaultMinListRowHeight,27)
            .frame(minHeight:80)
            .overlay { if rows.isEmpty { Text(L("没有匹配的轨迹")).foregroundStyle(.secondary) } }
            .onChange(of:selection) { _,id in
                if id != nil { boundary = nil }
                focus = id
            }
            if let boundary {
                TraceInspector(record:boundary,result:nil,auxiliary:[]) { self.boundary = nil }
            } else if let selected {
                TraceInspector(record:selected.record,result:selected.result,auxiliary:trace.boundaries[selected.turn] ?? []) {
                    selection = nil
                }.id(selected.id)
            }
            HStack {
                Text(L("%@ 行 · %@ 轮", rows.count, trace.turns.count))
                if timeline.timed {
                    let window = range ?? timeline.domain
                    Text(L("已计时 %@/%@ · 跨度 %@", timeline.segments.count, records.count, durationText(window.upperBound-window.lowerBound)))
                }
                Spacer()
                if filtering {
                    Button(L("清除筛选")) {
                        search = ""
                        filter.query = ""
                        filter.errors = false
                        filter.kind = ""
                        range = nil
                    }
                }
                Button(L("首条")) { if let first = rows.first { proxy.scrollTo(first.id,anchor:.top) } }
                Button(L("末条")) { if let last = rows.last { proxy.scrollTo(last.id,anchor:.bottom) } }
            }.font(.caption).foregroundStyle(.secondary).controlSize(.small)
        }
    }

    private func reveal(_ id:String,_ trace:Trajectory,_ proxy:ScrollViewProxy) {
        if let row = trace.rows.first(where:{ $0.includes(id) }) {
            search = ""
            range = nil
            filter = Trajectory.Filter()
            boundary = nil
            selection = row.id
            DispatchQueue.main.async { proxy.scrollTo(row.id,anchor:.center) }
        } else if let item = records.first(where:{ $0.id == id && $0.Kind == "boundary" }) {
            selection = nil
            boundary = item
        }
    }

    private func toggle<T>(_ id:T,in values:inout Set<T>) {
        if !values.insert(id).inserted { values.remove(id) }
    }
}

private func durationText(_ ms:Double) -> String {
    if ms < 1000 { return "\(Int(ms)) ms" }
    return Duration.milliseconds(Int64(ms)).formatted(.units(allowed:[.hours,.minutes,.seconds],width:.abbreviated,fractionalPart:.show(length:1)))
}

private struct TraceLine: View {
    let row: Trajectory.Row
    let canFold,turnFolded,runFolded: Bool
    let foldTurn,foldRun: () -> Void

    private var color: Color {
        switch row.record.Kind {
        case "tool_call", "tool_result": return .orange
        case "message" where row.record.Role == "user": return .blue
        case "message" where row.record.Role == "assistant", "reasoning": return .purple
        case "error": return .red
        default:return .green
        }
    }

    private func preview(_ text:String) -> Text {
        Text(verbatim:String(text.prefix(240)).replacingOccurrences(of:"\n",with:" "))
    }

    var body: some View {
        let r = row.record
        HStack(spacing:7) {
            HStack(spacing:1) {
                if row.turnStart {
                    Button { foldTurn() } label: {
                        Text((turnFolded && canFold ? "▸" : "")+L("第%@轮", row.turn))
                    }.disabled(!canFold).help(L("展开或折叠本轮"))
                } else if row.failed || row.hiddenErrors>0 {
                    Circle().fill(.red).frame(width:5,height:5)
                } else if r.Kind == "message" {
                    Circle().fill(.secondary.opacity(0.5)).frame(width:5,height:5)
                }
            }.frame(width:45).font(.caption2).foregroundStyle(.secondary)
            if row.parent != nil {
                Image(systemName:"arrow.turn.down.right").foregroundStyle(.secondary)
            }
            Text(r.traceLabel).foregroundStyle(color).font(.caption.weight(.medium))
                .padding(.horizontal,6).padding(.vertical,2)
                .background(color.opacity(0.12),in:RoundedRectangle(cornerRadius:4))
            if row.runStart {
                Button { foldRun() } label: {
                    Image(systemName:canFold && runFolded ? "chevron.right" : "chevron.down").font(.caption2)
                }.disabled(!canFold).foregroundStyle(.secondary).help(L("展开或折叠这组工具调用"))
            }
            if runFolded && canFold {
                Text(L("工具记录 · %@ 行", row.hidden+1)).foregroundStyle(.secondary)
            } else if r.isTool {
                if !r.ToolName.isEmpty { Text(r.ToolName).font(.system(.callout,design:.monospaced)).layoutPriority(1) }
                if !r.traceBody.isEmpty {
                    preview(r.traceBody).foregroundStyle(r.traceError ? Color.red : Color.secondary)
                        .font(.system(.callout,design:.monospaced))
                }
                if let result = row.result {
                    Image(systemName:"arrow.right").font(.caption2).foregroundStyle(.tertiary)
                    preview(result.Content).foregroundStyle(result.traceError ? Color.red : Color.secondary)
                        .font(.system(.callout,design:.monospaced))
                        .frame(maxWidth:.infinity,alignment:.leading)
                }
            } else {
                preview(r.Content).foregroundStyle(r.traceError ? Color.red : Color.primary)
            }
            Spacer(minLength:0)
            if row.hidden>0 && !(runFolded && canFold) {
                Text(row.subcalls>0 ? L("+%@ 子调用", row.hidden) : L("+%@ 行", row.hidden)).foregroundStyle(.secondary)
            }
            if row.hiddenErrors>0 { Text(L("%@ 错误", row.hiddenErrors)).foregroundStyle(.red) }
        }.lineLimit(1).buttonStyle(.plain).contentShape(Rectangle())
    }
}

private struct TraceInspector: View {
    let record: SessionRecord
    let result: SessionRecord?
    let auxiliary: [SessionRecord]
    let close: () -> Void

    var body: some View {
        Divider()
        HStack {
            Text("#\(record.Seq)  \(record.traceLabel)  \(record.ToolName)").fontWeight(.medium).lineLimit(1)
            if let ts = record.TS { Text(MarroFormat.shortTime(fromUnixMs:ts)) }
            if let start = record.StartMS,let end = record.EndMS { Text(durationText(Double(end-start))) }
            Spacer()
            Button(L("复制")) {
                let text = [record.traceBody,result?.Content].compactMap { $0 }.joined(separator:"\n")
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(text,forType:.string)
            }
            Button(L("收起详情"),systemImage:"xmark.circle",action:close).labelStyle(.iconOnly)
        }.font(.caption).controlSize(.small)
        ScrollView {
            VStack(alignment:.leading,spacing:6) {
                if !record.FilePath.isEmpty { Text(record.FilePath) }
                if !record.traceBody.isEmpty { Text(verbatim:record.traceBody) }
                else if record.Kind == "tool_call" { Text(L("未记录调用参数")).foregroundStyle(.secondary) }
                if let result {
                    Divider()
                    Text(L("返回 · #%@", result.Seq)).font(.caption.bold())
                    Text(verbatim:result.Content).foregroundStyle(result.traceError ? Color.red : Color.primary)
                }
                if !auxiliary.isEmpty {
                    DisclosureGroup(L("本轮边界记录（%@）", auxiliary.count)) {
                        ForEach(auxiliary) { item in Text(verbatim:item.Content) }
                    }
                }
                Text(record.id).foregroundStyle(.secondary).font(.caption2)
            }.frame(maxWidth:.infinity,alignment:.leading).font(.system(.callout,design:.monospaced)).textSelection(.enabled)
        }.frame(minHeight:54,idealHeight:105,maxHeight:140)
    }
}
