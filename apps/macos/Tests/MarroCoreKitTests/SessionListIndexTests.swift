import Foundation
import Testing
@testable import MarroCoreKit

struct SessionListIndexTests {
    private func row(_ id: String, host: String = "local", tokens: Int? = nil,
                     hidden: Bool = false, trigger: String = "user") throws -> SessionListing {
        let data = """
        {"ID":"\(id)","Title":"\(id)","Host":"\(host)","Agent":"pi","Project":"/repo",
        "Branch":"","Model":"","Outcome":"","Parent":"","Started":0,"Updated":1,"Subagent":false,
        "Trigger":"\(trigger)","Hidden":\(hidden),"HiddenByUsage":\(hidden),"Days":[{"Date":"day","Events":1,"Tokens":\(tokens.map(String.init) ?? "null")}]}
        """
        return try JSONDecoder().decode(SessionListing.self, from: Data(data.utf8))
    }

    @Test func switchingProjectAndFiltersKeepsOrderAndUnknownTotals() throws {
        let view = try SessionListProjection([row("first"), row("other", host: "remote"),
                                             row("third", tokens: 10), row("hidden", hidden: true),
                                             row("job", trigger: "scheduled")])
        var filter = SessionListIndex.Filter()
        let initial = view.results(filter)
        #expect(initial.hiddenCount == 2)
        #expect(initial.projects.map(\.id.host) == ["local", "remote"])
        #expect(initial.projects.map(\.tokens) == [10, nil])
        filter.byTokens = true
        #expect(view.results(filter).sessions.first?.id == "third")
        #expect(view.results(filter).projects.first?.sessions.first?.id == "first")
        filter.project = initial.projects[1].id
        #expect(view.results(filter).sessions.map(\.id) == ["other"])
        filter.project = nil
        filter.excludeLowUsage = false
        filter.query = "HIDDEN"
        #expect(view.results(filter).sessions.map(\.id) == ["hidden"])
        #expect(view.results(.init()).sessions.map(\.id) == ["first","other","third"])
    }

    @Test func hidingGroupedSessionsUsesActiveMembershipBeforeCounting() throws {
        var message = try row("message", tokens: 8)
        message.MatchedMessages = ["Check"]
        let rows = try [message, row("manual", tokens: 4), row("excluded", tokens: 3),
                        row("paused", tokens: 2), row("job", trigger: "scheduled"), row("hidden", hidden: true)]
        var group = SmartGroup("inbox", rules: [.init(.message, "Check"), .init(.title, "excluded")])
        group.any = true
        group.included = ["manual", "hidden"]
        group.excluded = ["excluded"]
        var paused = SmartGroup("paused", rules: [.init(.title, "paused")])
        paused.paused = true
        let scheduled = SmartGroup("jobs", rules: [.init(.trigger, "scheduled")])
        let view = SessionListProjection(rows)
        var filter = SessionListIndex.Filter()
        filter.groupedIDs = SmartGroup.memberIDs(in: rows, groups: [group, group.duplicate(), paused, scheduled])
        #expect(filter.groupedIDs == ["manual", "message", "job"])
        let result = view.results(filter)
        #expect(result.sessions.map(\.id) == ["excluded", "paused"])
        #expect(result.tokens == 5 && result.hiddenCount == 4)
        filter.excludeLowUsage = false
        filter.query = "hidden"
        #expect(view.results(filter).sessions.map(\.id) == ["hidden"])
        #expect(view.results(.init()).sessions.count == 4)
        #expect(view.results(.init()).hiddenCount == 2)
    }

    @Test func countsOverlappingRulesOnceWithinSearchScope() throws {
        var both = try row("match-both", hidden: true, trigger: "scheduled")
        both.HiddenByPath = true
        var path = try row("match-path")
        path.HiddenByPath = true
        let view = try SessionListProjection([both, path, row("match-low", hidden: true),
                                              row("other", hidden: true), row("match-away", host: "remote", hidden: true)])
        var filter = SessionListIndex.Filter()
        filter.host = "local"
        filter.query = "match"
        #expect(view.results(filter).hiddenCount == 3)
        filter.excludePaths = false
        #expect(view.results(filter).sessions.map(\.id) == ["match-path"])
        filter.excludePaths = true
        filter.excludeLowUsage = false
        #expect(view.results(filter).sessions.map(\.id) == ["match-low"])
        filter.excludePaths = false
        #expect(view.results(filter).hiddenCount == 1)
        filter.origin.sources = Set(SessionTrigger.allCases)
        #expect(view.results(filter).hiddenCount == 0)
        #expect(view.results(filter).sessions.count == 3)
    }

    @Test func smartMembersAndProjectionReleaseTheirSnapshot() throws {
        weak var retained: SessionListIndex?
        do {
            let view = try SessionListProjection([row("a"), row("b", hidden: true)])
            retained = view.index
            _ = view.results(.init())
            let group = SmartGroup.directory(host: "local", path: "/repo")
            #expect(view.index.members(of: group).map(\.id) == ["a"])
        }
        #expect(retained == nil)
    }

    @Test func projectWindowUsageFiltersAndSortsByTokensAndCost() throws {
        let rows = try [
            row("recent-small", host: "h1", tokens: 100),
            row("older-costly", host: "h2", tokens: 50),
            row("older-tokens", host: "h3", tokens: 500),
            row("outside-window", host: "h4", tokens: 9999)
        ]
        let view = SessionListProjection(rows)
        var filter = SessionListIndex.Filter()
        filter.windowUsage = [
            "recent-small": SessionWindowUsage(tokens: 100, costUSD: 0.2, events: 1),
            "older-costly": SessionWindowUsage(tokens: 50, costUSD: 2.5, events: 1),
            "older-tokens": SessionWindowUsage(tokens: 500, costUSD: nil, events: 1)
        ]
        filter.restrictToWindow = true

        let byRecent = view.results(filter)
        #expect(byRecent.projects.map(\.id.host) == ["h1", "h2", "h3"])
        #expect(byRecent.tokens == 650)
        #expect(byRecent.costUSD == 2.7)
        #expect(byRecent.hiddenCount == 0)

        filter.projectSort = .tokens
        #expect(view.results(filter).projects.map(\.id.host) == ["h3", "h1", "h2"])

        filter.projectSort = .cost
        #expect(view.results(filter).projects.map(\.id.host) == ["h2", "h1", "h3"])
    }
}
