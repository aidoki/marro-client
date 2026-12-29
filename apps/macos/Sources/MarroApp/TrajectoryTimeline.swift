import SwiftUI
import Charts
import MarroCoreKit

struct TrajectoryTimeline: View {
    let timeline: TraceTimeline
    let selected: String?
    @Binding var range: ClosedRange<Double>?
    let jump: (String) -> Void
    @State private var draft: ClosedRange<Double>?
    private var domain: ClosedRange<Double> { range ?? timeline.domain }
    private let labels = [L("工具"),L("模型"),L("输入")]
    private let colors: [Color] = [.orange,.purple,.green]

    // For very long traces keep at most one mark per column, lane and error
    // state. Hit testing and range filtering always use all original records.
    private var bars: [TraceTimeline.Segment] {
        let step = (domain.upperBound-domain.lowerBound)/1200
        var used = Set<Int>()
        return timeline.segments.filter { s in
            guard s.span.overlaps(domain) else { return false }
            if s.span.upperBound-s.span.lowerBound > step || s.id == selected { return true }
            let bin = Int((s.span.lowerBound-domain.lowerBound)/step)
            return used.insert(bin*6+s.lane*2+(s.failed ? 1 : 0)).inserted
        }
    }

    var body: some View {
        let width = (domain.upperBound-domain.lowerBound)/650
        Chart {
            ForEach(bars) { s in
                let lo = max(s.span.lowerBound,domain.lowerBound)
                let hi = min(domain.upperBound,max(lo+width,s.span.upperBound))
                RectangleMark(xStart:.value(L("开始"),max(domain.lowerBound,min(lo,hi-width))),
                              xEnd:.value(L("结束"),hi),
                              yStart:.value(L("类型"),Double(s.lane)-0.33),
                              yEnd:.value(L("类型"),Double(s.lane)+0.33))
                    .foregroundStyle(s.failed ? Color.red : colors[s.lane])
                    .opacity(selected == nil || selected == s.id || s.failed ? 1 : 0.55)
                    .accessibilityLabel(s.failed ? L("%@ · 失败", labels[s.lane]) : labels[s.lane])
                if s.failed {
                    PointMark(x: .value(L("开始"), (lo + hi) / 2), y: .value(L("类型"), Double(s.lane)))
                        .symbol {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .font(.caption).foregroundStyle(.primary)
                        }
                        .accessibilityHidden(true)
                }
            }
            if let draft {
                RectangleMark(xStart:.value(L("起点"),draft.lowerBound),xEnd:.value(L("终点"),draft.upperBound))
                    .foregroundStyle(Color.accentColor.opacity(0.2))
            }
            if let selected, let active = timeline.segments.first(where:{ $0.id == selected }) {
                RuleMark(x:.value(L("当前记录"),active.span.lowerBound)).foregroundStyle(Color.accentColor)
            }
        }
        .chartXScale(domain:domain)
        .chartYScale(domain:(-0.5)...2.5)
        .chartXAxis(.hidden)
        .chartYAxis {
            AxisMarks(position:.leading,values:[0.0,1.0,2.0]) { value in
                AxisValueLabel { if let y = value.as(Double.self) { Text(labels[Int(y)]).font(.caption) } }
            }
        }
        .chartOverlay { proxy in
            GeometryReader { geo in
                if let plot = proxy.plotFrame {
                    let rect = geo[plot]
                    Rectangle().fill(.clear).contentShape(Rectangle())
                        .frame(width:rect.width,height:rect.height)
                        .offset(x:rect.minX,y:rect.minY)
                        .gesture(DragGesture(minimumDistance:0).onChanged { drag in
                            if abs(drag.translation.width)>4 { draft = interval(drag,rect.width) }
                        }.onEnded { drag in
                            defer { draft = nil }
                            if abs(drag.translation.width)>4 {
                                let window = interval(drag,rect.width)
                                if window.upperBound>window.lowerBound { range = window }
                            } else {
                                let x = interval(drag,rect.width).lowerBound
                                let lane = 2 - min(2,max(0,Int(drag.location.y*3/max(1,rect.height))))
                                if let hit = timeline.segments.last(where: { s in
                                    s.lane == lane && s.span.lowerBound <= x && max(s.span.lowerBound+width,s.span.upperBound) >= x
                                }) { jump(hit.id) }
                            }
                        })
                }
            }
        }
        .frame(height:48)
        .help(L("点选色块定位记录，拖选区间以放大并筛选。红色表示错误。"))
    }

    private func interval(_ drag: DragGesture.Value, _ width: CGFloat) -> ClosedRange<Double> {
        func x(_ point: CGFloat) -> Double {
            domain.lowerBound + min(1,max(0,point/max(1,width))) * (domain.upperBound-domain.lowerBound)
        }
        let a = x(drag.startLocation.x), b = x(drag.location.x)
        return min(a,b)...max(a,b)
    }
}
