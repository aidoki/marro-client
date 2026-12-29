import Foundation
import Testing
@testable import MarroCoreKit

@Test func directorySeparatesLowestPricesFromAuthorOffer() throws {
    let data = Data("""
    {"models":{"google/demo":{"name":"Demo","last_updated":"2026-08","tool_call":true,
    "limit":{"context":5000},"modalities":{"input":["image"]}},"other/test":{"name":"Other","last_updated":"2026-09"}},
    "providers":{"another":{"models":{"custom":{"canonical_model_id":"google/demo","cost":{"input":0,"output":9}}}},
    "google":{"name":"Google","models":{"demo":{"cost":{"input":2,"output":4,"cache_read":0.5}},
    "beta":{"canonical_model_id":"google/demo","status":"alpha","cost":{"output":0}}}}}}
    """.utf8)
    let entries = try DirectoryModel.parse(data)
    #expect(entries.map(\.id) == ["other/test","google/demo"])
    #expect(entries[0].lowestInput == nil)
    let model = entries[1]
    #expect(model.matches("谷歌 图像 工具调用"))
    #expect(model.matches("ANOTHER/custom"))
    #expect(model.context == 5000)
    #expect(model.offers.count == 2)
    #expect(model.offers.first?.id == "google/demo")
    #expect(model.offers.first?.input == 2)
    #expect(model.offers.first?.cacheRead == 0.5)
    #expect(model.lowestInput == 0)
    #expect(model.lowestOutput == 4)
}

@Test func directoryRejectsEmptyProviderList() {
    #expect(throws: (any Error).self) {
        try DirectoryModel.parse(Data(#"{"models":{"demo":{}},"providers":{}}"#.utf8))
    }
}
