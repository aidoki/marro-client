import Foundation
import Testing
@testable import MarroCoreKit

struct SmartGroupTests {
    func sample(_ path: String, hints: [String] = [], trigger: String = "scheduled", hidden: Bool = false) -> SessionListing {
        SessionListing(ID: "id", Host: "remote", Agent: "pi", Title: "巡检 Run 12", Project: path, Branch: "", Model: "", Outcome: "", Parent: "", Role: "primary", Trigger: trigger, OriginHints: hints, Subagent: false, Hidden: hidden, Started: 0, Updated: 1, Days: [], Context: nil, Turns: nil)
    }

    @Test func legacyRulesBecomeEditableConditions() throws {
        func decode(_ field: String, _ value: String) throws -> GroupRule {
            let raw = #"{"id":"90332363-F1AA-4232-AEA0-93D4BC630977","field":"\#(field)","value":"\#(value)","exclude":true}"#
            return try JSONDecoder().decode(GroupRule.self, from: Data(raw.utf8))
        }
        let directory = try decode("orcaDirectory", "")
        #expect(directory.field == .directory && directory.term == "~/.orca/bots")
        #expect(directory.matches(sample("/Users/demo/.orca/bots/a")))
        let header = try decode("hint", "orca")
        let worker = try decode("hint", "orca_worker")
        #expect(header.field == .message && header.term == "[Orca:")
        #expect(worker.field == .message && worker.term == "You are working inside Orca*dispatched worker")
        #expect(header.exclude && worker.exclude && directory.exclude)
        var row = sample("/custom")
        row.MatchedMessages = [worker.term]
        #expect(worker.matches(row) && !header.matches(row))
        let query = GroupSearch([SmartGroup("test", rules: [worker, header, header])])
        #expect(query.messages == [worker.term, header.term].sorted() && query.prefixes.isEmpty)
        #expect(!GroupRule(.message, "*").valid)
        #expect(!GroupRule(.message, String(repeating: "a", count: 101)).valid)
        #expect(SmartGroup.presets.count == 2)
    }

    @Test func directoryBoundariesAndHostScope() {
        let group = SmartGroup("ops", rules: [.init(.directory, "~/work/service/"), .init(.host, "remote")])
        #expect(group.matches(sample("/home/user/work/service/lib")))
        #expect(!group.matches(sample("/home/user/work/service-new")))
        #expect(!GroupRule(.exactDirectory, "/repo").matches(sample("/repo/lib")))
        #expect(!GroupRule(.host, "local").matches(sample("/repo")))
        var row = sample("/other")
        row.RepoRoot = "/Users/user/work/service"
        #expect(group.matches(row))
    }

    @Test func matchModesAndOverrides() throws {
        var g = SmartGroup("ops", rules: [.init(.titlePrefix,"巡检"), .init(.agent, "codex")])
        let row = sample("/ops")
        #expect(!g.matches(row))
        g.any = true
        #expect(g.matches(row))
        g.rules.append(.init(.trigger, "scheduled", exclude: true))
        #expect(!g.matches(row))
        g.included.insert(row.ID)
        #expect(g.matches(row))
        #expect(!g.matches(sample("/ops",hidden: true)))
        g.excluded.insert(row.ID)
        #expect(!g.matches(row))
        g.excluded.removeAll()
        g.paused = true
        #expect(!g.matches(row))
        let stored = try JSONEncoder().encode(g)
        #expect(try JSONDecoder().decode(SmartGroup.self,from: stored) == g)
        let copy = g.duplicate()
        #expect(copy.id != g.id && copy.matches(row))
    }

    @Test func requestMatchUsesOnlySubmittedTerms() {
        var row = sample("/ops")
        let g = SmartGroup("prefix", rules: [.init(.request, "  Review ")])
        #expect(!g.matches(row))
        row.MatchedPrefixes = ["Review"]
        #expect(g.matches(row))
        #expect(GroupSearch([g,g]).prefixes == ["Review"])
        #expect(!GroupRule(.request, String(repeating:"试",count:101)).valid)
        #expect(!SmartGroup("empty",rules: []).matches(row))
        #expect(!SmartGroup("empty",rules: [.init(.agent, "pi", exclude: true)]).valid)
    }
}
