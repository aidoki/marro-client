import Foundation
import Testing
@testable import MarroCoreKit

private actor Requests {
    private(set) var count = 0

    func next() -> Int {
        defer { count += 1 }
        return count
    }
}

private func arenaPage(_ name: String, rank: Int, offset: Int, total: Int,
                       date: String = "2026-12-23", score: String = #""rating":1450.25"#) -> Data {
    Data("""
        {"num_rows_total":\(total),"partial":false,"rows":[{"row_idx":\(offset),
         "row":{"category":"overall","model_name":"\(name)","rank":\(rank),\(score),
                "leaderboard_publish_date":"\(date)"}}]}
        """.utf8)
}

@Test func arenaUsesPublicSnapshotWithoutSendingLocalNamesOrKeys() async throws {
    let models = ["openai/gpt-5.4", "gpt-5.4-high", "local/private-id", "gpt-5.4", "(unknown)", " "]
    let requests = Requests()
    let result = try await ModelBoard.text.load(models: models, apiKey: "never-send") { request in
        let calls = await requests.next()
        let url = try #require(request.url)
        #expect(url.scheme == "https" && url.host == "datasets-server.huggingface.co")
        #expect(url.path == "/filter")
        #expect(request.httpMethod == "GET" && request.httpBody == nil)
        #expect(request.value(forHTTPHeaderField: "x-api-key") == nil)
        let params = try #require(URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems)
        #expect(Dictionary(uniqueKeysWithValues: params.map { ($0.name, $0.value ?? "") }) == [
            "dataset": "lmarena-ai/leaderboard-dataset", "config": "text_style_control", "split": "latest",
            "where": #""category"='overall'"#, "offset": String(calls), "length": "100"
        ])
        let names = ["GPT-5.4 mini", "GPT-5.4 (High)", "GPT-5.4", "GPT-5.4"]
        return arenaPage(names[calls], rank: [1, 47, 67, 88][calls], offset: calls, total: names.count)
    }
    #expect(await requests.count == 4)
    #expect(result.rankedCount == 4 && result.modelCount == 4)
    #expect(result.matches.map(\.rank) == [47, 67, 88])
    #expect(result.matches[0].localModels == ["gpt-5.4", "gpt-5.4-high", "openai/gpt-5.4"])
    #expect(result.matches[1].localModels == ["gpt-5.4", "openai/gpt-5.4"])
    #expect(result.unmatched == ["local/private-id"])
    #expect(result.edition == "2026-12-23")
}

@Test func arenaKeepsDatesEffortsAndVersionsDistinct() async throws {
    let result = try await ModelBoard.webDev.load(models: [
        "claude-sonnet-4-5", "anthropic/claude-sonnet-4-5-20250929", "claude-sonnet-4-5-20250101",
        "claude-sonnet-4-5-low", "claude-sonnet-4-50", "claude-sonnet-45"
    ], apiKey: "") { request in
        #expect(request.url?.query?.contains("config=webdev") == true)
        return arenaPage("Claude Sonnet 4.5 (High, 32K, 20250929)", rank: 55, offset: 0, total: 1)
    }
    #expect(result.matches.first?.localModels == ["anthropic/claude-sonnet-4-5-20250929", "claude-sonnet-4-5"])
    #expect(result.unmatched.count == 4)
    let agent = try await ModelBoard.agent.load(models: ["gemini-4-neon-xhigh"], apiKey: "") { request in
        #expect(request.url?.query?.contains("config=agent") == true)
        return arenaPage("Gemini 4 Neon (xHigh)", rank: 37, offset: 0, total: 1, score: #""score":-0.045"#)
    }
    #expect(agent.matches.first?.arenaScore == -0.045)
}

@Test func arenaRejectsPartialOrMixedSnapshots() async {
    for last in [
        arenaPage("Beta", rank: 2, offset: 1, total: 2, date: "2026-12-24"),
        arenaPage("Beta", rank: 2, offset: 0, total: 2),
        arenaPage("Beta", rank: 2, offset: 1, total: 3),
        Data(#"{"num_rows_total":2,"partial":true,"rows":[]}"#.utf8),
        Data(#"{"num_rows_total":2,"partial":false,"rows":[]}"#.utf8),
        Data("<html>Not a leaderboard</html>".utf8)
    ] {
        let requests = Requests()
        await #expect(throws: LeaderboardError.incomplete) {
            _ = try await ModelBoard.text.load(models: ["alpha"], apiKey: "") { _ in
                await requests.next() == 0 ? arenaPage("Alpha", rank: 1, offset: 0, total: 2) : last
            }
        }
        #expect(await requests.count == 2)
    }
}

private let firstAnalysis = Data("""
    {"intelligence_index_version":5.1,"pagination":{"page":1,"page_size":2,"total_pages":2,"has_more":true},
     "data":[{"id":"a","name":"Example (High)","slug":"example-high","evaluations":{"artificial_analysis_intelligence_index":33.5}},
             {"id":"b","name":"No index","slug":"missing","evaluations":{"artificial_analysis_intelligence_index":null}}]}
    """.utf8)
private let lastAnalysis = Data("""
    {"intelligence_index_version":5.1,"pagination":{"page":2,"page_size":2,"total_pages":2,"has_more":false},
     "data":[{"id":"c","name":"Other","slug":"other","evaluations":{"artificial_analysis_intelligence_index":45}},
             {"id":"d","name":"Variant","slug":"example-low","evaluations":{"artificial_analysis_intelligence_index":33.5}}]}
    """.utf8)

@Test func intelligenceUsesAllScoredPagesBeforeFilteringAndKeepsTies() async throws {
    let requests = Requests()
    let result = try await ModelBoard.intelligence.load(models: ["example", "vendor/example-low", "missing"], apiKey: " sample-key ") { request in
        let calls = await requests.next() + 1
        #expect(request.url?.absoluteString == "https://artificialanalysis.ai/api/v2/language/models/free?page=\(calls)")
        #expect(request.value(forHTTPHeaderField: "x-api-key") == "sample-key")
        #expect(request.httpMethod == "GET" && request.httpBody == nil)
        return calls == 1 ? firstAnalysis : lastAnalysis
    }
    #expect(await requests.count == 2)
    #expect(result.rankedCount == 3 && result.modelCount == 3)
    #expect(result.matches.map(\.rank) == [2, 2])
    #expect(result.matches.map(\.name) == ["Example (High)", "Variant"])
    #expect(result.matches.allSatisfy { $0.arenaScore == nil })
    #expect(result.unmatched == ["missing"])
    #expect(result.edition == "v5.1")
}

@Test func intelligenceRejectsChangingIndexVersionsAndDuplicatePages() async {
    let page = String(decoding: lastAnalysis, as: UTF8.self)
    for last in [firstAnalysis, Data(page.replacingOccurrences(of: "5.1", with: "5.2").utf8),
                 Data(page.replacingOccurrences(of: #""id":"d""#, with: #""id":"a""#).utf8)] {
        let requests = Requests()
        await #expect(throws: LeaderboardError.incomplete) {
            _ = try await ModelBoard.intelligence.load(models: ["example"], apiKey: "test") { _ in
                await requests.next() == 0 ? firstAnalysis : last
            }
        }
        #expect(await requests.count == 2)
    }
}

@Test func intelligenceRejectsShortIntermediatePages() async {
    let shortPage = String(decoding: firstAnalysis, as: UTF8.self)
        .replacingOccurrences(of: #""page_size":2"#, with: #""page_size":3"#)
    let requests = Requests()
    await #expect(throws: LeaderboardError.incomplete) {
        _ = try await ModelBoard.intelligence.load(models: ["example"], apiKey: "test") { _ in
            await requests.next() == 0 ? Data(shortPage.utf8) : lastAnalysis
        }
    }
    #expect(await requests.count == 1)
}

@Test func rankingsStopWhenCancelledOrOffline() async {
    let task = Task {
        try await ModelBoard.text.load(models: ["alpha"], apiKey: "") { request in
            #expect(request.url?.query?.contains("offset=0") == true)
            withUnsafeCurrentTask { $0?.cancel() }
            return arenaPage("Alpha", rank: 1, offset: 0, total: 2)
        }
    }
    await #expect(throws: CancellationError.self) { _ = try await task.value }
    await #expect(throws: LeaderboardError.unavailable) {
        _ = try await ModelBoard.intelligence.load(models: ["example"], apiKey: "test") { _ in
            throw URLError(.notConnectedToInternet)
        }
    }
}

@Test func rankingsSkipRequestsForEmptyUsageOrInvalidKeys() async {
    let noRequest: ModelBoard.Fetch = { _ in
        Issue.record("Unexpected outbound request")
        return Data()
    }
    await #expect(throws: LeaderboardError.noModels) {
        _ = try await ModelBoard.text.load(models: ["", "(unknown)", "unknown", "  "], apiKey: "", fetch: noRequest)
    }
    for key in ["", " \n", "abc\r\nother-header"] {
        await #expect(throws: LeaderboardError.key) {
            _ = try await ModelBoard.intelligence.load(models: ["example"], apiKey: key, fetch: noRequest)
        }
    }
}

@Test func arenaFetchesCompletePagesAndRetriesOnlyTransientFailures() async throws {
    let requests = [Requests(), Requests(), Requests()]
    let result = try await ModelBoard.text.load(models: ["model-201", "model-1", "model-101"], apiKey: "") { request in
        let url = try #require(request.url)
        let components = try #require(URLComponents(url: url, resolvingAgainstBaseURL: false))
        let offset = try #require(components.queryItems?.first { $0.name == "offset" }?.value.flatMap(Int.init))
        let attempt = await requests[offset / 100].next()
        if offset == 100 && attempt == 0 { throw URLError(.badServerResponse) }
        let rows = (offset..<min(offset + 100, 201)).map { i in
            """
            {"row_idx":\(i),"row":{"category":"overall","model_name":"Model \(i+1)","rank":\(i+1),
              "rating":1200,"leaderboard_publish_date":"2026-12-23"}}
            """
        }
        return Data("""
            {"num_rows_total":201,"partial":false,"rows":[\(rows.joined(separator: ","))]}
            """.utf8)
    }
    #expect(result.matches.map(\.rank) == [1, 101, 201])
    #expect(await requests[0].count == 1)
    #expect(await requests[1].count == 2)
    #expect(await requests[2].count == 1)
}

@Test func rankingsLimitRetriesToPublicTransientErrors() async {
    let timeout = Requests()
    await #expect(throws: LeaderboardError.unavailable) {
        _ = try await ModelBoard.agent.load(models: ["example"], apiKey: "") { _ in
            _ = await timeout.next()
            throw URLError(.timedOut)
        }
    }
    #expect(await timeout.count == 2)
    let limited = Requests()
    await #expect(throws: LeaderboardError.rateLimit) {
        _ = try await ModelBoard.agent.load(models: ["example"], apiKey: "") { _ in
            _ = await limited.next()
            throw LeaderboardError.rateLimit
        }
    }
    #expect(await limited.count == 1)
    let keyed = Requests()
    await #expect(throws: LeaderboardError.unavailable) {
        _ = try await ModelBoard.intelligence.load(models: ["example"], apiKey: "test") { _ in
            _ = await keyed.next()
            throw URLError(.badServerResponse)
        }
    }
    #expect(await keyed.count == 1)
}
