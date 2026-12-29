import Testing
@testable import MarroCoreKit

private func traceRecord(_ n:Int,_ kind:String = "message",_ key:String? = nil,
                         activity:String? = nil,parent:String? = nil,body:String = "") -> SessionRecord {
    var record = SessionRecord(RecordID:String(n),EvidenceID:"",SessionID:"s",HostID:"local",Seq:n,
                               Kind:kind,Role:kind == "message" ? "user" : "tool",ToolName:key == nil ? "" : "bash",
                               Content:body,TS:Int64(n),IsError:false,FilePath:"",ChangeKind:"")
    record.CallID = key
    record.ParentCallID = parent
    record.ActivityID = activity
    record.ToolInput = kind == "tool_call" ? "grep" : nil
    return record
}

@Test func traceLinksConcurrentCallsInOrderAndSearchIncludesResults() {
    let t = Trajectory([traceRecord(0,"system"),traceRecord(1),traceRecord(2,"tool_call","a",activity:"A"),
                        traceRecord(3,"tool_call","b",activity:"A"),traceRecord(4,"tool_result","b",body:"Error: missing"),
                        traceRecord(5,"tool_result","a"),traceRecord(6,"boundary"),traceRecord(7)])
    #expect(t.rows.map(\.id) == ["0","1","2","3","7"])
    #expect(t.rows[2].result?.id == "5")
    #expect(t.rows[3].result?.id == "4")
    #expect(t.boundaries[1]?.count == 1)
    #expect(t.turns == [1,2])
    var f = Trajectory.Filter()
    f.foldedRuns = t.runs
    #expect(t.visible(f)[2].hiddenErrors == 1)
    f.foldedTurns = t.turns
    #expect(t.visible(f).map(\.id) == ["0","1","7"])
    f.query = "Bash grep Missing"
    #expect(t.visible(f).map(\.id) == ["3"])
    f.query = ""
    f.rangeIDs = ["5"]
    #expect(t.visible(f).map(\.id) == ["2"])
}

@Test func traceNeverLinksDuplicateReversedCrossTurnOrMismatchedActivity() {
    let records = [traceRecord(0),traceRecord(1,"tool_call","a"),traceRecord(2,"tool_result","a"),
                   traceRecord(3,"tool_call","a"),traceRecord(4,"tool_result","b"),traceRecord(5,"tool_call","b"),
                   traceRecord(6,"tool_call","c"),traceRecord(7),traceRecord(8,"tool_result","c"),
                   traceRecord(9,"tool_call","d",activity:"x"),traceRecord(10,"tool_result","d",activity:"y")]
    #expect(Trajectory(records).rows.count == records.count)
}

@Test func traceFoldsNestedCallsOnlyForKnownParentsAndNeverInventsSpans() {
    var records = [traceRecord(0),traceRecord(1,"tool_call","a"),traceRecord(2,"tool_call","b",parent:"a"),
                   traceRecord(3,"tool_call","c",parent:"b"),traceRecord(4,"tool_call","d",parent:"missing")]
    let t = Trajectory(records)
    var f = Trajectory.Filter()
    f.foldChildren = true
    #expect(t.visible(f).map(\.id) == ["0","1","4"])
    #expect(t.visible(f)[1].subcalls == 2)
    let seq = TraceTimeline(records,duration:true)
    #expect(!seq.timed)
    #expect(seq.intersecting(1...2) == ["1"])
    records[2].StartMS = 10
    records[2].EndMS = 85
    records[3].StartMS = 90
    records[3].EndMS = 60
    let recorded = TraceTimeline(records,duration:true)
    #expect(recorded.timed)
    #expect(recorded.segments.map(\.id) == ["2"])
    #expect(recorded.domain == 10...85)
}
