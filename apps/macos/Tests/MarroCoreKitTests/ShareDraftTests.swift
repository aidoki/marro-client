import Foundation
import Testing
@testable import MarroCoreKit

@Test func shareDraftsStayWithTheirDatesAndFiltersInOneWindow() throws {
    func report(_ start: String, _ host: String = "local", _ agent: String = "pi") throws -> UsageReport {
        let data = Data("""
        {
          "days": \(start == "2026-12-26" ? 1 : 7), "start_date": "\(start)", "end_date": "2026-12-26",
          "agent_filter": "\(agent)", "host_filter": "\(host)", "total_sessions": 5, "total_projects": 1,
          "token_breakdown": {"input":120, "cache_read":0, "cache_write":0, "output":0, "total":120}
        }
        """.utf8)
        return try JSONDecoder().decode(UsageReport.self, from: data)
    }
    let drafts = ShareDrafts()
    let today = try report("2026-12-26")
    let week = try report("2026-12-20")
    drafts[today] = "校验本机界面"
    #expect(drafts[week].isEmpty)
    drafts[week] = "完成一周的工作"
    let reloaded = try report("2026-12-26")
    #expect(drafts[reloaded] == "校验本机界面")
    let remote = try report("2026-12-26", "remote")
    let anotherTool = try report("2026-12-26", "local", "codex")
    #expect(drafts[remote].isEmpty)
    #expect(drafts[anotherTool].isEmpty)
    #expect(ShareDrafts()[today].isEmpty)
}
