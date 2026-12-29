import Foundation

extension SessionRecord {
    public var isTool: Bool { Kind == "tool_call" || Kind == "tool_result" }

    public var traceError: Bool {
        if IsError || Kind == "error" { return true }
        guard Kind == "tool_result" else { return false }
        let prefix = Content.prefix(80).trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return prefix.hasPrefix("error:") || prefix.hasPrefix("error executing tool") || prefix.hasPrefix("错误：")
    }

    public var traceLabel: String {
        switch Kind {
        case "tool_call": return L("工具")
        case "tool_result": return L("返回")
        case "reasoning": return L("推理")
        case "error": return L("错误")
        case "system", "developer": return L("系统")
        case "message" where Role == "user": return L("用户")
        case "message" where Role == "assistant": return L("助手")
        case "boundary": return L("边界")
        default: return L("上下文")
        }
    }

    public var traceBody: String {
        if Kind == "tool_call" {
            if let ToolInput, !ToolInput.isEmpty { return ToolInput }
            if Content == ToolName { return "" }
        }
        return Content
    }

    public var lane: Int {
        if TimingScope == "tool" || isTool { return 0 }
        if TimingScope == "model" || Role == "assistant" || Kind == "reasoning" { return 1 }
        return 2
    }
}

public struct Trajectory: Sendable {
    public struct Row: Identifiable, Sendable {
        public let record: SessionRecord
        public let result: SessionRecord?
        public let turn: Int
        public let run: String?
        public let parent: String?
        public var id: String { record.id }
        public var failed: Bool { record.traceError || result?.traceError == true }
        public var turnStart = false
        public var runStart = false
        public var hidden = 0
        public var subcalls = 0
        public var hiddenErrors = 0
        public func includes(_ key: String) -> Bool { id == key || result?.id == key }

        func matches(_ words: [String]) -> Bool {
            guard !words.isEmpty else { return true }
            var fields = [L("第%@轮", turn)]
            for r in [record,result].compactMap({ $0 }) {
                fields += [r.id,r.EvidenceID,r.Kind,r.Role,r.traceLabel,r.ToolName,r.FilePath,r.Content]
                fields += [r.ToolInput,r.ActivityID,r.StepID,r.TurnID,r.CallID,r.ParentCallID].compactMap { $0 }
            }
            let text = fields.joined(separator: "\n").lowercased()
            return words.allSatisfy { text.contains($0) }
        }
    }

    public struct Filter: Sendable {
        public var query = ""
        public var errors = false
        public var kind = ""
        public var foldedTurns = Set<Int>()
        public var foldedRuns = Set<String>()
        public var foldChildren = false
        public var rangeIDs: Set<String>?
        public init() {}
    }

    public let rows: [Row]
    public let turns: Set<Int>
    public let runs: Set<String>
    public let boundaries: [Int:[SessionRecord]]
    public let hasChildren: Bool

    public init(_ records: [SessionRecord]) {
        // Keep the same ordinal as the prompt and usage charts, even for logs
        // that only provide a native turn ID on a subset of their records.
        var ordinal = 0
        var numbers = [Int]()
        var calls = [String:[Int]]()
        var auxiliary = [Int:[SessionRecord]]()
        let hasPrompts = records.contains { $0.Kind == "message" && $0.Role == "user" }
        var native: String?
        for (index,r) in records.enumerated() {
            if r.Kind == "message" && r.Role == "user" { ordinal += 1 }
            if !hasPrompts, let turn = r.TurnID, !turn.isEmpty, turn != native {
                ordinal += 1
                native = turn
            }
            numbers.append(ordinal)
            if r.isTool, let key = r.CallID, !key.isEmpty { calls[key,default:[]].append(index) }
            if r.Kind == "boundary" { auxiliary[ordinal,default:[]].append(r) }
        }
        var links = [Int:Int]()
        var parents = [String:Int]()
        for (key,indices) in calls {
            let starts = indices.filter { records[$0].Kind == "tool_call" }
            guard starts.count == 1 else { continue }
            let i = starts[0]
            parents[key] = i
            guard indices.count == 2, indices.first == i else { continue }
            let j = indices[1], a = records[i], b = records[j]
            guard numbers[i] == numbers[j],
                  a.TurnID == nil || b.TurnID == nil || a.TurnID == b.TurnID,
                  a.ActivityID == nil || b.ActivityID == nil || a.ActivityID == b.ActivityID else { continue }
            links[i] = j
        }
        let consumed = Set(links.values)
        var list = [Row]()
        for (i,r) in records.enumerated() where !consumed.contains(i) && r.Kind != "boundary" {
            var parent: String?
            if let key = r.ParentCallID, let p = parents[key], p < i, numbers[p] == numbers[i] {
                parent = records[p].id
            }
            var run: String?
            if r.isTool {
                run = r.id
                if let prior = list.last, prior.turn == numbers[i], prior.record.isTool,
                   r.ActivityID != nil || r.StepID != nil,
                   prior.record.ActivityID == r.ActivityID, prior.record.StepID == r.StepID,
                   prior.parent == parent {
                    run = prior.run
                }
            }
            list.append(Row(record:r,result:links[i].map { records[$0] },turn:numbers[i],run:run,parent:parent))
        }
        rows = list
        turns = Set(list.map(\.turn).filter { $0 > 0 })
        runs = Set(list.compactMap(\.run))
        boundaries = auxiliary
        hasChildren = list.contains { $0.parent != nil }
    }

    public func visible(_ filter: Filter) -> [Row] {
        let words = filter.query.lowercased().split(whereSeparator: \.isWhitespace).map(String.init)
        let expand = !words.isEmpty || filter.errors || !filter.kind.isEmpty || filter.rangeIDs != nil
        var output = [Row]()
        var turnHead = [Int:Int]()
        var runHead = [String:Int]()
        var positions = [String:Int]()
        for var row in rows {
            if filter.errors && !row.failed { continue }
            if !filter.kind.isEmpty && row.record.Kind != filter.kind && row.result?.Kind != filter.kind { continue }
            if let keys = filter.rangeIDs, !keys.contains(row.id) && !(row.result.map { keys.contains($0.id) } ?? false) { continue }
            guard row.matches(words) else { continue }
            if !expand {
                var target: Int?
                if filter.foldedTurns.contains(row.turn) { target = turnHead[row.turn] }
                if target == nil, filter.foldChildren, let parent = row.parent, let p = positions[parent] {
                    target = p
                    output[p].subcalls += 1
                }
                if target == nil, let run = row.run, filter.foldedRuns.contains(run) { target = runHead[run] }
                if let p = target {
                    output[p].hidden += 1
                    if row.failed { output[p].hiddenErrors += 1 }
                    positions[row.id] = p
                    continue
                }
            }
            if row.turn > 0 && turnHead[row.turn] == nil {
                row.turnStart = true
                turnHead[row.turn] = output.count
            }
            if let run = row.run, runHead[run] == nil {
                row.runStart = true
                runHead[run] = output.count
            }
            positions[row.id] = output.count
            output.append(row)
        }
        return output
    }
}

public struct TraceTimeline: Sendable {
    public struct Segment: Identifiable, Sendable {
        public let id: String
        public let lane: Int
        public let failed: Bool
        public let span: ClosedRange<Double>
    }
    public let timed: Bool
    public let segments: [Segment]
    public let domain: ClosedRange<Double>

    public init(_ records: [SessionRecord], duration: Bool) {
        let recorded = records.compactMap { r -> Segment? in
            guard let a = r.StartMS, let b = r.EndMS, b >= a else { return nil }
            return Segment(id:r.id,lane:r.lane,failed:r.traceError,span:Double(a)...Double(b))
        }
        timed = duration && !recorded.isEmpty
        if timed {
            segments = recorded
            let start = recorded.map { $0.span.lowerBound }.min() ?? 0
            let end = recorded.map { $0.span.upperBound }.max() ?? start
            domain = start...max(start+1,end)
        } else {
            segments = records.enumerated().map { i,r in
                Segment(id:r.id,lane:r.lane,failed:r.traceError,span:Double(i)...Double(i+1))
            }
            domain = 0...Double(max(records.count,1))
        }
    }

    public func intersecting(_ range: ClosedRange<Double>) -> Set<String> {
        Set(segments.compactMap { segment in
            let s = segment.span
            let matches = s.lowerBound == s.upperBound ? range.contains(s.lowerBound)
                : s.lowerBound < range.upperBound && s.upperBound > range.lowerBound
            return matches ? segment.id : nil
        })
    }
}
