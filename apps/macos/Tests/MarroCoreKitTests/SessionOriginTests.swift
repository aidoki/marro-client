import Foundation
import Testing
@testable import MarroCoreKit

struct SessionOriginTests {
    private func sample(_ source: String?, _ role: String? = nil, sub: Bool = false) throws -> SessionListing {
        var row = try JSONDecoder().decode(SessionListing.self, from: Data("""
        {"ID":"sample","Host":"local","Agent":"codex","Title":"test","Project":"","Branch":"","Model":"","Outcome":"","Parent":"parent","Subagent":\(sub),"Started":0,"Updated":0,"Days":[]}
        """.utf8))
        row.Trigger = source
        row.Role = role
        return row
    }

    @Test func defaultVisibilityAndMissingMetadata() throws {
        let filter = SessionOriginFilter()
        for source in SessionTrigger.allCases {
            let row = try sample(source.rawValue)
            #expect(filter.matches(row) == [.user, .forwarded, .unknown].contains(source))
        }
        let branch = try sample(nil)
        let legacy = try sample(nil, sub: true)
        #expect(branch.sessionRole == .unknown && filter.matches(branch))
        #expect(legacy.sessionRole == .other && !filter.matches(legacy))
    }

    @Test func rolesAndSourcesPersistIndependently() throws {
        let suite = UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        var filter = SessionOriginFilter.read(defaults)
        filter.roles = [.primary, .spawned]
        filter.sources = [.scheduled, .delegated]
        filter.save(defaults)
        let saved = SessionOriginFilter.read(defaults)
        #expect(filter == saved)
        let rows = try [sample("scheduled","primary"), sample("delegated","spawned-subagent"),
                        sample("delegated","other-subagent"), sample("user","primary")]
        #expect(rows.map(saved.matches) == [true,true,false,false])
    }
}
