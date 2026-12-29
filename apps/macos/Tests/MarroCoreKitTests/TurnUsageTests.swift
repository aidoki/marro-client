import Testing
@testable import MarroCoreKit

private func row(_ id: String, _ ts: Int64?, _ role: String = "assistant", _ kind: String = "message",
                 evidence: String = "") -> SessionRecord {
    SessionRecord(RecordID: id, EvidenceID: evidence, SessionID: "opencode:s", HostID: "local",
                  Seq: 42, Kind: kind, Role: role, ToolName: "", Content: kind == "boundary" ? "Token usage" : "x",
                  TS: ts, IsError: false, FilePath: "", ChangeKind: "")
}

private func event(_ ts: Int64, _ tokens: Int64?, link: String? = nil, id: String = "") -> SessionUsage {
    SessionUsage(ID: id, Model: "", Provider: "", Date: "", RecordID: link, TS: ts, Input: nil,
                 Output: nil, CacheRead: nil, CacheWrite: nil, Reasoning: nil, Total: tokens,
                 UncachedInput: nil, PlainOutput: nil)
}

@Test func turnUsageMatchesPromptIndicesAndPreservesTotals() {
    let records = [row("pre", 1, "system", "system"), row("u", 10, "user"),
                   row("a", 12, "assistant", "tool_call"), row("b", 20, "assistant", "boundary"),
                   row("u2", 20, "user"), row("a2", 30), row("u3", 40, "user")]
    let usage = [event(30, 3, link: "a"), event(20, 4), event(23, 8), event(30, nil),
                 event(1, 2), event(30, 1, link: "missing"), event(51, 7), event(0, nil)]
    let chart = TurnUsageProjection(usage: usage, records: records, turns: ContextProjection(records).turns)
    #expect(chart.buckets.map(\.id) == [1, 2, 3])
    #expect(chart.buckets.map(\.recordIndex) == [1, 4, 6])
    #expect(chart.buckets.map(\.tokens) == [7, 8, nil])
    #expect(chart.buckets.map(\.count) == [2, 2, 0])
    #expect(chart.buckets[1].unknown == 1)
    #expect(chart.unmatched.count == 4)
    #expect(chart.unmatched.tokens == 10)
    #expect(chart.unmatched.unknown == 1)
}

@Test func turnUsageKeepsAmbiguousTimesSeparateAndUsesOpenCodeIDs() {
    let records = [row("u", 10, "user"), row("s|a:part:p", 12, evidence: "opencode:s:message:message:m"),
                   row("u2", 12, "user"), row("u3", nil, "user"), row("a", 30)]
    let usage = [event(12, 100), event(15, 50), event(0, 2, id: "opencode:s:id:0:m"),
                 event(30, 3, id: "opencode:s:id:1:p"), event(30, 0)]
    let chart = TurnUsageProjection(usage: usage, records: records, turns: ContextProjection(records).turns)
    #expect(chart.buckets.map(\.tokens) == [5, nil, 0])
    #expect(chart.unmatched.tokens == 150)
    #expect(TurnUsageProjection(usage: usage, records: [], turns: []).unmatched.count == usage.count)
}
