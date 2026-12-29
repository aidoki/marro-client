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
