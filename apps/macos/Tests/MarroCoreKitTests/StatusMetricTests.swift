import Foundation
import Testing
@testable import MarroCoreKit

@Test func statusMetricKeepsCostAndTokenWindowsSeparate() throws {
    let data = Data(#"{"generated_at":0,"today_date":"2026-12-22","today_cost_usd":4.5,"hour_cost_usd":0.0012,"today_tokens":4000,"hour_tokens":100,"by_agent_today":{},"hosts":[],"unread_morning":false}"#.utf8)
    let snapshot = try JSONDecoder().decode(MenuBarSnapshot.self, from: data)
    #expect(StatusMetric.tokens.value(snapshot: snapshot, hourly: false) == "4.0K")
    #expect(StatusMetric.tokens.value(snapshot: snapshot, hourly: true) == "100")
    #expect(StatusMetric.cost.value(snapshot: snapshot, hourly: false) == "$4.50")
    #expect(StatusMetric.cost.value(snapshot: snapshot, hourly: true) == "$0.0012")
    var unknown = MenuBarSnapshot.empty
    #expect(StatusMetric.cost.value(snapshot: unknown, hourly: true) == "—")
    #expect(StatusMetric.cost.value(snapshot: unknown, hourly: false) == "—")
    unknown.hourCostUSD = 0
    #expect(StatusMetric.cost.value(snapshot: unknown, hourly: true) == "$0.00")
}

@Test func liveTotalsStayCombinedAndCompact() throws {
    let data = Data(#"{"generated_at":1,"today_date":"2026-12-22","today_cost_usd":139.2358036,"hour_cost_usd":27.359496,"today_tokens":289319138,"hour_tokens":47585380,"by_agent_today":{},"hosts":[],"unread_morning":false}"#.utf8)
    var first = try JSONDecoder().decode(MenuBarSnapshot.self, from: data)
    first.localToday = AgentTotals(tokens: 123, costUSD: 0.25, sessionCount: 1)
    #expect(StatusMetric.tokens.value(snapshot: first, hourly: false, live: true) == "289M")
    #expect(StatusMetric.tokens.value(snapshot: first, hourly: true, live: true) == "47M")
    #expect(StatusMetric.cost.value(snapshot: first, hourly: true, live: true) == "$27.36")
    #expect(StatusMetric.cost.value(snapshot: first, hourly: false, live: true) == "$139.24")
    #expect(StatusMetric.liveTokens(999) == "999")
    #expect(StatusMetric.liveTokens(1_000) == "1K")
    #expect(StatusMetric.liveTokens(999_999) == "999K")
    #expect(StatusMetric.liveTokens(4_620_000) == "4M")
    #expect(StatusMetric.liveTokens(2_345_000_000) == "2B")
    #expect(StatusMetric.liveCost(0.0017) == "$0.00")
    #expect(StatusMetric.liveCost(nil) == "—")
    var second = try liveSnapshot(2, 123, 0.25)
    second.hourTokens = 2500
    var live = LiveIncrement()
    live.update(metric: .tokens, from: first, to: second, at: 1)
    #expect(live.display(at: 2) == nil)
    #expect(StatusMetric.cost.value(snapshot: second, hourly: true, live: true) == "—")
}

private func liveSnapshot(_ time: Int, _ tokens: Int64, _ cost: Double?, day: String = "2026-12-23") throws -> MenuBarSnapshot {
    let json = #"{"generated_at":\#(time),"today_date":"\#(day)","today_tokens":\#(tokens),"today_cost_usd":\#(cost.map { String($0) } ?? "null"),"by_agent_today":{},"hosts":[],"unread_morning":false}"#
    var snap = try JSONDecoder().decode(MenuBarSnapshot.self, from: Data(json.utf8))
    snap.localToday = AgentTotals(tokens: tokens, costUSD: cost, sessionCount: 1)
    return snap
}

@Test func liveCountsRemoteAndMixedGrowthOnce() throws {
    let base = try liveSnapshot(1, 1000, 0.01)
    var remote = try liveSnapshot(2, 4000, 0.06)
    remote.localToday = base.localToday
    var mixed = try liveSnapshot(3, 7000, 0.11)
    mixed.localToday = AgentTotals(tokens: 2000, costUSD: 0.03, sessionCount: 1)
    var unchanged = try liveSnapshot(4, 7000, 0.11)
    unchanged.localToday = mixed.localToday
    unchanged.hourTokens = 0
    unchanged.hourCostUSD = 0
    for metric in [StatusMetric.tokens, .cost] {
        var live = LiveIncrement()
        live.update(metric: metric, from: base, to: remote, at: 1)
        #expect(live.display(at: 2)?.text == (metric == .tokens ? "+3K" : "+$0.05"))
        live.update(metric: metric, from: remote, to: mixed, at: 3)
        live.update(metric: metric, from: mixed, to: unchanged, at: 4)
        #expect(live.display(at: 5)?.text == (metric == .tokens ? "+6K" : "+$0.10"))
        #expect(live.lastIncrease == 3)
        #expect(live.display(at: 3)?.text != nil)
        #expect(live.display(at: 13) == nil)
    }
}

@Test func liveThresholdsStackBeforeExpiryAndKeepRemainders() throws {
    let base = try liveSnapshot(1, 300, 16.80)
    let small = try liveSnapshot(2, 900, 16.806)
    let first = try liveSnapshot(3, 1300, 16.81)
    let more = try liveSnapshot(4, 3550, 16.8325)
    let next = try liveSnapshot(5, 4300, 16.84)
    for metric in [StatusMetric.tokens, .cost] {
        var live = LiveIncrement()
        live.update(metric: metric, from: base, to: small, at: 1)
        #expect(live.lastIncrease == nil)
        live.update(metric: metric, from: small, to: first, at: 2)
        let single = metric == .tokens ? "+1K" : "+$0.01"
        #expect(live.display(at: 2.5)?.text == single)
        #expect(live.display(at: 10)?.text == single)
        #expect(live.display(at: 11)?.text == single)
        live.update(metric: metric, from: first, to: more, at: 11)
        #expect(live.display(at: 11)?.text == (metric == .tokens ? "+3K" : "+$0.03"))
        live.update(metric: metric, from: first, to: first, at: 14)
        #expect(live.lastIncrease == 11)
        #expect(live.display(at: 21) == nil)
        live.update(metric: metric, from: more, to: next, at: 22)
        #expect(live.display(at: 23)?.text == single)
    }
}

@Test func liveResetsAndPriceChangesAreNotConsumption() throws {
    let base = try liveSnapshot(1, 3000, 1.00)
    let correction = try liveSnapshot(2, 3000, 2.10)
    let added = try liveSnapshot(3, 4600, 2.116)
    let reset = try liveSnapshot(4, 100, 0.05)
    let small = try liveSnapshot(5, 500, 0.054)
    let tomorrow = try liveSnapshot(6, 5000, 1.00, day: "2026-12-24")
    for metric in [StatusMetric.tokens, .cost] {
        var live = LiveIncrement()
        live.update(metric: metric, from: .empty, to: base, at: 0)
        live.update(metric: metric, from: base, to: correction, at: 1)
        #expect(live.lastIncrease == nil)
        live.update(metric: metric, from: correction, to: added, at: 2)
        #expect(live.lastIncrease == 2)
        live.update(metric: metric, from: added, to: reset, at: 3)
        live.update(metric: metric, from: reset, to: small, at: 4)
        #expect(live.display(at: 4.5) == nil)
        live.update(metric: metric, from: small, to: tomorrow, at: 5)
        #expect(live.display(at: 6) == nil)
    }
    var unpriced = LiveIncrement()
    unpriced.update(metric: .cost, from: try liveSnapshot(1, 100, nil), to: correction, at: 1)
    #expect(unpriced.lastIncrease == nil)
}

@Test func statusValuesStayCompactAtLargeMagnitudes() {
    var snap = MenuBarSnapshot.empty
    snap.hourTokens = 1_000_000_000_000
    snap.hourCostUSD = 12_345.67
    for live in [false, true] {
        #expect(StatusMetric.tokens.value(snapshot: snap, hourly: true, live: live) == "1T")
        #expect(StatusMetric.cost.value(snapshot: snap, hourly: true, live: live) == "$12.35K")
    }
    #expect(StatusMetric.liveTokens(.max) == "9E")
    #expect(StatusMetric.liveCost(9999.99) == "$9999.99")
    #expect(StatusMetric.liveCost(999_999) == "$1.00M")
    #expect(MarroFormat.usd(snap.hourCostUSD) == "$12345.67")
}
