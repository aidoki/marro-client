import Foundation
import Testing
@testable import MarroCoreKit

@Test func tokenAnalogiesFollowUsageScaleAndKeepNonBookReferences() throws {
    let data = Data(#"""
    [
      {"title":"红楼梦","kind":"text","unit":"本","basis":"853,000 字","reference":1279500},
      {"title":"静夜思","kind":"text","unit":"首","basis":"20 字","reference":30},
      {"title":"龟兔赛跑","kind":"text","unit":"篇","basis":"121 字","reference":182},
      {"title":"藏书一万册的图书馆","kind":"text","unit":"座","basis":"模型","reference":1000000000},
      {"title":"地球人口","kind":"quantity","basis":"估算","reference":8200000000},
      {"title":"一立方米沙子的沙粒数","kind":"quantity","basis":"模型","reference":9200000000}
    ]
    """#.utf8)
    let catalog = try TokenAnalogy.catalog(from: data)
    func candidates(_ tokens: Int64) -> [TokenAnalogy] {
        TokenAnalogy.candidates(from: catalog, tokens: tokens)
    }
    #expect(candidates(0).isEmpty)
    #expect(candidates(1).map(\.title) == ["静夜思"])
    #expect(candidates(3).first?.comparison(tokens: 3) == "消耗的 Token 约相当于 0.1 首《静夜思》")
    #expect(candidates(3_000).map(\.title) == ["静夜思", "龟兔赛跑"])
    #expect(candidates(3_001).map(\.title) == ["龟兔赛跑"])
    #expect(candidates(127_950_000).first?.comparison(tokens: 127_950_000) == "消耗的 Token 约相当于 100 本《红楼梦》")
    let large = candidates(7_016_856_000)
    #expect(large.map(\.title) == ["藏书一万册的图书馆", "地球人口", "一立方米沙子的沙粒数"])
    let population = try #require(large.first { $0.title == "地球人口" })
    #expect(population.comparison(tokens: 7_016_856_000) == "Token 数量约为地球人口的 0.9 倍")
    #expect(candidates(.max).map(\.title) == ["一立方米沙子的沙粒数"])
}
