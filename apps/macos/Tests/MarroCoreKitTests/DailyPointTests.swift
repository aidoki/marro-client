import Foundation
import Testing
@testable import MarroCoreKit

@Test func trendWeekendUsesCalendarDatesEvenWithNoUsage() {
    func weekend(_ date: String) -> Bool {
        DailyPoint(date: date, tokens: nil, costUSD: nil, sessions: 0).isWeekend
    }
    #expect(!weekend("2026-12-18"))
    #expect(weekend("2026-12-19"))
    #expect(weekend("2026-12-20"))
    #expect(!weekend("2026-12-21"))
    #expect(weekend("2027-01-02"))
    #expect(!weekend("unknown"))
}

@Test func usageDistinguishesRecentTrendFromAllTimeTotals() throws {
    let data = Data(#"""
    {
      "days": 2, "start_date": "2025-12-27", "end_date": "2026-12-26",
      "total_tokens": 2500123, "total_sessions": 3, "total_projects": 1,
      "token_breakdown": {"input":2500123, "cache_read":0, "cache_write":0, "output":0, "total":2500123},
      "daily": [
        {"date":"2026-12-25", "tokens":123, "sessions":1},
        {"date":"2026-12-26", "tokens":0, "cost_usd":0, "sessions":1}
      ]
    }
    """#.utf8)
    let report = try JSONDecoder().decode(UsageReport.self, from: data)
    #expect(report.dailyRangeNote == L("近 %@ 天", 2))
    #expect(report.dailyPeak(.tokens)?.date == "2026-12-25")
    #expect(report.dailyPeak(.cost)?.date == "2026-12-26")
    let complete = String(decoding: data, as: UTF8.self).replacingOccurrences(of: "2025-12-27", with: "2026-12-25")
    let full = try JSONDecoder().decode(UsageReport.self, from: Data(complete.utf8))
    #expect(full.dailyRangeNote == nil)
}

@Test func menuDetailsRetainUnknownValuesAndHourPositions() throws {
    let sparse = [
        HourlyPoint(hour: 18, tokens: 1_234_567, costUSD: 0, events: 7),
        HourlyPoint(hour: 3, tokens: 0, costUSD: nil, events: 1)
    ]
    let hours = HourlyPoint.day(sparse)
    #expect(hours.map(\.hour) == Array(0..<24))
    #expect(hours[3].menuDetail.contains("0 Token"))
    #expect(hours[3].menuDetail.contains(L("费用未知")))
    #expect(hours[4].menuDetail.contains(L("Token 用量未知")))
    #expect(hours[18].menuDetail.contains("18:00"))
    #expect(hours[18].menuDetail.contains(Int64(1_234_567).formatted()))
    #expect(hours[18].menuDetail.contains(MarroFormat.usd(0)))
    #expect(hours[18].menuDetail.contains(L("%@ 条用量", 7)))
    let day = DailyPoint(date: "2026-12-26", tokens: nil, costUSD: nil, sessions: 2)
    #expect(day.menuDetail == L("%@ · %@ · %@ 次会话", day.date, L("Token 用量未知") + " · " + L("费用未知"), 2))
}

@Test func todayTrendPreservesHourPositionsAndIndependentMetricPeaks() throws {
    let data = Data(#"""
    {
      "days": 1, "start_date": "2026-12-26", "end_date": "2026-12-26",
      "total_tokens": 300, "total_cost_usd": 1.25, "total_sessions": 2, "total_projects": 1,
      "token_breakdown": {"input":300, "cache_read":0, "cache_write":0, "output":0, "total":300},
      "daily": [{"date":"2026-12-26","tokens":300,"cost_usd":1.25,"sessions":2}],
      "today_hourly": [
        {"hour":23,"tokens":200,"cost_usd":0.25,"events":4},
        {"hour":0,"tokens":100,"cost_usd":1,"events":2},
        {"hour":8,"tokens":0,"events":1}
      ]
    }
    """#.utf8)
    let report = try JSONDecoder().decode(UsageReport.self, from: data)
    let trend = UsageTrend(report: report)
    #expect(trend.isHourly)
    #expect(trend.points.count == 24)
    #expect(trend.points.allSatisfy { !$0.isWeekend })
    #expect(trend.ticks == ["00:00","03:00","06:00","09:00","12:00","15:00","18:00","21:00"])
    #expect(trend.peak(.tokens)?.interval == "23:00–24:00")
    #expect(trend.peak(.tokens)?.count == 4)
    #expect(trend.peak(.cost)?.interval == "00:00–01:00")
    #expect(trend.points[7].value(for: .tokens) == nil)
    #expect(trend.points[8].value(for: .tokens) == 0)
    #expect(trend.points[8].value(for: .cost) == nil)
    #expect(report.dailyPeak(.tokens)?.tokens == 300)
}

@Test func oneDayOfHistoryWithoutHourlyDetailKeepsDailyTrend() throws {
    let data = Data(#"""
    {
      "days": 1, "start_date": "2026-12-26", "end_date": "2026-12-26",
      "total_sessions": 2, "total_projects": 1,
      "token_breakdown": {"input":12, "cache_read":0, "cache_write":0, "output":0, "total":12},
      "daily": [{"date":"2026-12-26","tokens":12,"sessions":2}]
    }
    """#.utf8)
    let trend = UsageTrend(report: try JSONDecoder().decode(UsageReport.self, from: data))
    #expect(!trend.isHourly)
    #expect(trend.ticks == ["2026-12-26"])
    #expect(trend.peak(.tokens)?.count == 2)
    #expect(trend.peak(.tokens)?.isWeekend == true)
    #expect(trend.peak(.cost) == nil)
}

@Test func modelModesDecodeOldReportsAndPreserveUnknownCosts() throws {
    let data = Data(#"""
    [
      {"model":"old","tokens":24,"cost_usd":1.25,"sessions":1},
      {"model":"mixed","tokens":42,"cost_usd":0,"sessions":1,"modes":[
        {"speed":"base","tokens":12,"cost_usd":0},
        {"speed":"fast","tokens":30,"cost_usd":null},
        {"speed":"ultrafast","tokens":null,"cost_usd":0}
      ]}
    ]
    """#.utf8)
    let models = try JSONDecoder().decode([ModelRankItem].self, from: data)
    #expect(models.first?.modes == nil)
    let modes = try #require(models.last?.modes)
    #expect(modes.map(\.id) == ["base", "fast", "ultrafast"])
    #expect(modes.compactMap(\.tokens).reduce(0, +) == models.last?.tokens)
    #expect(MarroFormat.usd(modes[0].costUSD) == "$0.00")
    #expect(MarroFormat.usd(modes[1].costUSD) == "—")
    #expect(MarroFormat.tokens(modes[2].tokens) == "—")
}

@Test func projectRankingAcceptsLegacyMissingAndRecordedCosts() throws {
    let data = Data(#"""
    [
      {"project":"/a","sessions":1,"tokens":100},
      {"project":"/b","sessions":1,"tokens":100,"cost_usd":null},
      {"project":"/c","sessions":3,"tokens":300,"cost_usd":0},
      {"project":"/d","sessions":1,"tokens":500,"cost_usd":2.125}
    ]
    """#.utf8)
    let projects = try JSONDecoder().decode([ProjectRankItem].self, from: data)
    #expect(projects.map(\.costUSD) == [nil, nil, 0, 2.125])
    #expect(projects.map(\.sessions) == [1, 1, 3, 1])
}
