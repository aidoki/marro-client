import Foundation
import Testing
@testable import MarroCoreKit

private func insightFixture() throws -> [SessionListing] {
    try JSONDecoder().decode([SessionListing].self, from: Data("""
    [
      {"ID":"one","Host":"local","Agent":"pi","Title":"Project Test","Project":"/work","Model":"m","Branch":"","Parent":"","Outcome":"","Subagent":false,"Started":1,"Updated":3,
       "Context":{"user":3,"tool":4},"Turns":2,
       "Days":[{"Date":"2026-12-01","Events":2,"Tokens":40,"Tools":{"read":4}},
               {"Date":"2026-12-22","Events":1,"Tokens":30,"Input":10,"Cache":5,"CacheWrite":2,"Output":9,"Reasoning":4,
                "Tools":{"read":1},"Skills":{"demo":1},"Commands":{"git":1},"Categories":{"assistant":10,"reasoning":2}}]},
      {"ID":"two","Host":"ssh","Agent":"codex","Title":"Another","Project":"/work","Model":"m","Branch":"","Parent":"","Outcome":"","Subagent":true,"Started":1,"Updated":4,
       "Context":{"user":20},"Turns":1,"Days":[{"Date":"2026-12-21","Events":1,"Tokens":0},{"Date":"","Events":1,"Tokens":18}]},
      {"ID":"three","Host":"local","Agent":"pi","Title":"Missing","Project":"","Model":"","Branch":"","Parent":"","Outcome":"","Subagent":false,"Started":1,"Updated":5,"Days":[]}
    ]
    """.utf8))
}

@Test func insightHeatmapIgnoresRangeButRespectsSearchAndScope() throws {
    let rows = try insightFixture()
    let now = try #require(ISO8601DateFormatter().date(from: "2026-12-22T23:30:00Z"))
    var f = InsightFilter()
    f.days = 1
    let today = InsightSummary(rows:rows,filter:f,now:now)
    #expect(today.tokens == 30 && today.events == 1)
    #expect(today.sessions.count == 2 && today.known == 1)
    #expect(today.recorded.values.reduce(0,+) == 30)
    #expect(today.context.values.reduce(0,+) == 7)
    #expect(today.tools == ["read":1] && today.skills == ["demo":1] && today.commands == ["git":1])
    #expect(today.categories == ["assistant":10,"reasoning":2])
    #expect(today.activity.count == 56 && today.activity.last?.id == "2026-12-22")
    #expect(today.activity.compactMap(\.tokens).reduce(0,+) == 70)
    #expect(today.undated == 1)
    f.day = "2026-12-01"
    let old = InsightSummary(rows:rows,filter:f,now:now)
    #expect(old.sessions.map(\.id) == ["one"] && old.tokens == 40 && old.tools["read"] == 4)
    f.excludedAgents = ["pi"]
    let excluded = InsightSummary(rows:rows,filter:f,now:now)
    #expect(excluded.tokens == nil && excluded.sessions.isEmpty)
    #expect(excluded.activity.compactMap(\.tokens) == [0])
    f.excludedAgents = []
    f.query = "another"
    f.host = "local"
    #expect(InsightSummary(rows:rows,filter:f,now:now).activity.compactMap(\.tokens).isEmpty)
}

@Test func insightSortingUnknownVersusZero() throws {
    let rows = try insightFixture()
    var f = InsightFilter()
    f.days = 0
    f.order = .context
    let all = InsightSummary(rows:rows,filter:f)
    #expect(all.sessions.map(\.id) == ["two","one","three"])
    #expect(all.tokens == 88 && all.events == 5)
    #expect(all.projects.count == 2)
    f.order = .tokens
    #expect(InsightSummary(rows:rows,filter:f).sessions.map(\.id) == ["one","two","three"])
    f.day = "2026-12-21"
    #expect(InsightSummary(rows:rows,filter:f).tokens == 0)
}
