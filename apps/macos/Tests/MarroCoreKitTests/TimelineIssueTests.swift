import Foundation
import Testing
@testable import MarroCoreKit

struct TimelineIssueTests {
    @Test func intervalFailureDetails() throws {
        let data = Data(#"{"CLI":"pi","Pending":1,"Waiting":0,"Failed":true,"Issues":[{"Project":"demo","CLI":"pi","Code":"llm.timeout","Start":1,"End":2,"At":1000,"RetryAt":181000,"Attempts":1}]}"#.utf8)
        let review = try JSONDecoder().decode(TimelineReview.self, from: data)
        let issue = try #require(review.issues?.first)
        #expect(issue.project == "demo")
        #expect(issue.reason == L("模型调用超时"))
        #expect(issue.retryAt - issue.at == 180000)
        #expect(issue.attempts == 1)
    }

    @Test func olderResponseStillDecodes() throws {
        let data = Data(#"{"CLI":"pi","Pending":1,"Waiting":0,"Failed":true}"#.utf8)
        let review = try JSONDecoder().decode(TimelineReview.self, from: data)
        #expect(review.failed && review.issues == nil)
    }
}
