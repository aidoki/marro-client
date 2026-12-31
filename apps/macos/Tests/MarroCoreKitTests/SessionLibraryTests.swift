import Foundation
import Testing
@testable import MarroCoreKit

@Test func sessionModeLabelsAndUsageRatesAreOptional() throws {
    let decoder = JSONDecoder()
    let session = #"{"ID":"s","Host":"local","Agent":"codex","Title":"","Project":"","Branch":"","Model":"","Outcome":"","Parent":"","Subagent":false,"Started":0,"Updated":0,"Days":[],"Speed":"fast","Persistent":true}"#
    let row = try decoder.decode(SessionListing.self, from: Data(session.utf8))
    #expect(row.Speed == "fast")
    #expect(row.Persistent == true)
    let usage = #"{"ID":"u","Model":"gpt-5.5","Provider":"","Date":"","TS":0,"Speed":"fast","EstimatedMultiplier":2.5}"#
    let event = try decoder.decode(SessionUsage.self, from: Data(usage.utf8))
    #expect(event.Speed == "fast")
    #expect(event.EstimatedMultiplier == 2.5)
    let old = #"{"ID":"u","Model":"","Provider":"","Date":"","TS":0}"#
    let legacy = try decoder.decode(SessionUsage.self, from: Data(old.utf8))
    #expect(legacy.Speed == nil)
    #expect(legacy.EstimatedMultiplier == nil)
}

@Test func contextPrefixesCountUTF8BytesAndExcludeBoundaries() {
    func item(_ seq: Int, _ kind: String, _ role: String, _ content: String) -> SessionRecord {
        SessionRecord(RecordID: String(seq), EvidenceID: "", SessionID: "s", HostID: "local",
                      Seq: seq, Kind: kind, Role: role, ToolName: kind == "tool_call" ? "Read" : "",
                      Content: content, TS: nil, IsError: kind == "tool_result", FilePath: "", ChangeKind: "")
    }
    let projection = ContextProjection([
        item(0, "system", "system", "abcd"),
        item(1, "message", "user", "你好"),
        item(2, "boundary", "assistant", "ignored"),
        item(3, "tool_call", "assistant", "a"),
        item(4, "tool_result", "tool", "b"),
        item(5, "message", "user", "c"),
        item(6, "message", "assistant", "after the final request"),
    ])
    #expect(projection.turns.map(\.id) == [1, 5])
    #expect(projection.turns.map(\.tokens) == [3, 6])
    #expect(projection.turns.last?.categories["用户"] == 3)
    #expect(projection.failed == 1)
    #expect(projection.tools["Read"] == 1)
}

@Test func sessionRankingsPreserveUnknownAmountsAndResolveTiesByName() {
    func event(_ model: String, _ total: Int64?) -> SessionUsage {
        SessionUsage(ID: UUID().uuidString, Model: model, Provider: "", Date: "", RecordID: nil, TS: 0,
                     Input: nil, Output: nil, CacheRead: nil, CacheWrite: nil, Reasoning: nil,
                     Total: total, UncachedInput: nil, PlainOutput: nil)
    }
    let models = SessionRanking(usage: [event("", nil), event("a", 4), event("z", 3), event("b", 0), event("z", 2)])
    #expect(models.rows.map(\.id) == ["z", "a", "b", ""])
    #expect(models.rows.map(\.amount) == [5, 4, 0, nil])
    #expect(models.total == 9)
    #expect(SessionRanking(usage: [event("a", nil)]).total == nil)
    let tools = SessionRanking(tools: ["write": 1, "bash": 1, "read": 8])
    #expect(tools.rows.map(\.id) == ["read", "bash", "write"])
    #expect(tools.total == 10)
}
