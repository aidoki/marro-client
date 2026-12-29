import Foundation
import Testing
@testable import MarroCoreKit

@Test func lateBriefingEvidenceKeepsTheOriginalCoverageAndRecordTargets() throws {
    func json(_ value: Any) throws -> String {
        String(decoding: try JSONSerialization.data(withJSONObject: value), as: UTF8.self)
    }
    func coverage(_ status: String) throws -> String {
        try json(["hosts": [["host_id": "dev", "label": "Dev", "kind": "ssh", "enabled": true, "status": status]]])
    }
    let records: [[String: Any]] = [
        ["record_id": "r1", "session_id": "s1", "host_id": "dev", "ts": 1, "status": "failed"],
        ["record_id": "r2", "session_id": "s2", "host_id": "dev", "ts": 2, "status": "passed"]
    ]
    let task: [String: Any] = ["task_id": "t", "title": "Pay", "host_id": "dev", "status": "done",
                               "started_at": 1, "updated_at": 2, "evidence_json": try json(records)]
    let report: [String: Any] = [
        "id": "morning:1:2", "kind": "morning", "window_start": 1, "window_end": 2,
        "coverage_json": try coverage("offline"), "current_coverage_json": try coverage("ok"),
        "evidence_json": try json([task]), "freshness": "new_evidence", "omitted_count": 5,
        "markdown": "Test", "source_revision": "rev", "generation_status": "summarized",
        "created_at": 1, "updated_at": 2
    ]
    let item = try JSONDecoder().decode(BriefingItem.self, from: JSONSerialization.data(withJSONObject: report))
    #expect(item.freshness == "new_evidence")
    #expect(item.omittedCount == 5)
    #expect(item.originalHosts.first?.status == "offline")
    #expect(item.currentHosts.first?.status == "ok")
    let evidence = try #require(item.decodedTasks.first).briefingRecords
    #expect(evidence.map(\.recordID) == ["r1", "r2"])
    #expect(evidence.map(\.sessionID) == ["s1", "s2"])
}

@Test func dailySourcesKeepTaskNumbersAndExportOnlyCitedTopics() throws {
    func json(_ value: Any) throws -> String {
        String(decoding: try JSONSerialization.data(withJSONObject: value), as: UTF8.self)
    }
    func task(_ name: String, _ ids: [String]) throws -> [String: Any] {
        let records: [[String: Any]] = ids.map { ["record_id": $0, "session_id": "private-session", "host_id": "private-host", "ts": 10, "status": "failed"] }
        return ["task_id": name, "title": name, "host_id": "private-host", "status": "blocked",
                "started_at": 1, "updated_at": 2, "evidence_json": try json(records)]
    }
    var report: [String: Any] = [
        "id": "daily:1:2", "kind": "daily", "window_start": 1, "window_end": 2,
        "coverage_json": "{}", "body_source": "local", "generation_status": "local", "fallback_reason": "cli_error",
        "evidence_json": try json([task("签名", ["r1", "r2"]), task("研究", []), task("搜索", ["r3"])]),
        "markdown": "签名待确认 [1]，搜索继续推进 [3]。见 [1]", "source_revision": "rev", "created_at": 1, "updated_at": 2
    ]
    func read() throws -> BriefingItem {
        try JSONDecoder().decode(BriefingItem.self, from: JSONSerialization.data(withJSONObject: report))
    }
    let current = try read()
    #expect(current.hasReadableBody)
    #expect(current.bodySource == "local")
    #expect(current.fallbackReason == "cli_error")
    #expect(current.sources.map(\.number) == [1, 2, 3])
    #expect(current.sources.first?.records.map(\.recordID) == ["r1", "r2"])
    #expect(current.sources.last?.records.first?.recordID == "r3")
    let shared = current.shareMarkdown
    #expect(shared.contains(current.markdown))
    #expect(shared.contains("[1] 签名"))
    #expect(shared.contains("[3] 搜索"))
    #expect(!shared.contains("研究"))
    #expect(!shared.contains("private-"))
    report["kind"] = "weekly"
    var weeklyTask = try task("签名", ["r1", "r2"])
    weeklyTask["report_label"] = "客户端 · 测试组"
    report["evidence_json"] = try json([weeklyTask, task("研究", []), task("搜索", ["r3"])])
    let weekly = try read()
    #expect(weekly.hasReadableBody && weekly.usesWorkReferences)
    #expect(weekly.shareMarkdown.contains("[1] 客户端 · 测试组 · 签名"))
    #expect(weekly.sources.first?.records.count == 2)
    report["body_source"] = nil
    report["generation_status"] = "summarized"
    let old = try read()
    #expect(old.sources.map { $0.records.first?.recordID } == ["r1","r2","r3"])
    #expect(old.shareMarkdown == old.markdown)
}

@Test func largeWeeklyBriefingLinksAcrossPagesAndExportsOnlyCitedWork() throws {
    let tasks: [[String: Any]] = (1...700).map { number in
        ["task_id": "t\(number)", "title": "工作 \(number)", "host_id": "dev", "status": "done",
         "started_at": 1, "updated_at": 2,
         "evidence_json": #"[{"record_id":"r\#(number)","session_id":"s","host_id":"dev","ts":1,"status":"passed"}]"#]
    }
    let report: [String: Any] = [
        "id": "weekly:1:2", "kind": "weekly", "window_start": 1, "window_end": 2,
        "coverage_json": "{}", "body_source": "partial", "generation_status": "summarized",
        "work_coverage": ["total": 700, "model_items": 87, "reused_days": 5, "rebuilt_slices": 2],
        "evidence_json": String(decoding: try JSONSerialization.data(withJSONObject: tasks), as: UTF8.self),
        "markdown": "**🚀 进度** [700]、[1] 和 [700]，无效 [0] [701]。", "source_revision": "rev", "created_at": 1, "updated_at": 2
    ]
    let item = try JSONDecoder().decode(BriefingItem.self, from: JSONSerialization.data(withJSONObject: report))
    let sources = item.sources
    #expect(sources.count == 700)
    #expect(sources.last?.records.first?.recordID == "r700")
    let text = item.linkedBody(sourceNumbers: Set(sources.map(\.number)))
    #expect(text.runs.compactMap { $0.link?.lastPathComponent } == ["700", "1", "700"])
    let coverage = try #require(item.workCoverageSummary)
    #expect(coverage.contains("700") && coverage.contains("87"))
    #expect(coverage.contains("5") && coverage.contains("2"))
    let shared = item.shareMarkdown
    #expect(!shared.contains(coverage))
    #expect(shared.contains("[1] 工作 1"))
    #expect(shared.components(separatedBy: "[700] 工作 700").count == 2)
    #expect(!shared.contains("工作 699"))
}

@Test func briefingUsageShowsAllCallsAndExportsEachKind() throws {
    let usage: [String: Any] = [
        "calls": 3, "token_calls": 3, "cost_calls": 3, "estimated_calls": 1,
        "input_tokens": 1_200, "output_tokens": 201, "cache_read_tokens": 400,
        "cache_write_tokens": 50, "cost_usd": 0.000012
    ]
    for kind in ["daily", "weekly", "morning", "summary"] {
        let report: [String: Any] = [
            "id": "\(kind):1:2", "kind": kind, "window_start": 1, "window_end": 2,
            "coverage_json": "{}", "body_source": "model", "generation_status": "summarized",
            "evidence_json": "[]", "usage": usage, "markdown": "Body", "source_revision": "rev",
            "created_at": 1, "updated_at": 2
        ]
        let item = try JSONDecoder().decode(BriefingItem.self, from: JSONSerialization.data(withJSONObject: report))
        let value = try #require(item.usage)
        #expect(value.summary.contains(L("模型调用 %@ 次", 3)))
        #expect(value.summary.contains(L("%@ Token", 1851.formatted())))
        #expect(value.summary.contains(L("费用 %@（含估算）", "$0.000012")))
        #expect(value.tokenBreakdown?.contains(L("缓存读取 %@", 400)) == true)
        #expect(value.tokenBreakdown?.contains(L("缓存写入 %@", 50)) == true)
        #expect(item.shareMarkdown.contains(item.markdown))
        #expect(item.shareMarkdown.components(separatedBy: value.summary).count == 2)
    }
}

@Test func briefingUsageSeparatesUnknownPartialAndFreeCosts() {
    func usage(calls: Int, tokens: Int, costs: Int, estimated: Int = 0, amount: Double = 0) -> BriefingUsage {
        BriefingUsage(calls: calls, tokenCalls: tokens, costCalls: costs, estimatedCalls: estimated,
                      inputTokens: tokens * 50, outputTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0, costUSD: amount)
    }
    let local = usage(calls: 0, tokens: 0, costs: 0)
    #expect(local.summary == L("未调用模型 · 0 Token · $0.00"))
    let missing = usage(calls: 1, tokens: 0, costs: 0)
    #expect(missing.summary.contains(L("Token 用量未知")))
    #expect(missing.summary.contains(L("费用未知")))
    #expect(!missing.summary.contains("$"))
    #expect(missing.tokenBreakdown == nil)
    let free = usage(calls: 2, tokens: 2, costs: 2)
    #expect(free.summary.contains(L("费用 %@", "$0.00")))
    let partial = usage(calls: 3, tokens: 2, costs: 1, estimated: 1, amount: 0.0000002)
    #expect(partial.summary.contains(L("%@（仅 %@/%@ 次）", L("%@ Token", 100), 2, 3)))
    #expect(partial.summary.contains(L("%@（仅 %@/%@ 次）", L("估算费用 %@", L("不足 $0.000001")), 1, 3)))
}

@Test func briefingFilterPreservesSparseCitationsAndProjectBoundaries() throws {
    func json(_ object: Any) throws -> String {
        String(decoding: try JSONSerialization.data(withJSONObject: object), as: UTF8.self)
    }
    func task(_ name: String, _ host: String, _ path: String, _ records: [String]) throws -> [String: Any] {
        ["task_id": name, "title": name, "repo_root": path, "host_id": host, "status": "done",
         "started_at": 1, "updated_at": 2, "evidence_json": try json(records.map {
            ["record_id": $0, "session_id": "s", "host_id": host, "ts": 1, "status": "passed"] as [String: Any]
         })]
    }
    var raw: [String: Any] = [
        "id": "m", "kind": "morning", "window_start": 1, "window_end": 2, "coverage_json": "{}",
        "generation_status": "summarized", "source_revision": "r", "created_at": 1, "updated_at": 2,
        "evidence_json": try json([task("A", "mac", "/a/app", ["r1","r2"]), task("B", "mini", "/a/app", ["r3"]), task("C", "mini", "/b/app", ["r4"])]),
        "markdown": "跨项目 [1] [4]\n\n**甲**\n- A [1] [2]\n- B [3]\n\n**乙**\n- C [4]"]
    func item() throws -> BriefingItem { try JSONDecoder().decode(BriefingItem.self, from: JSONSerialization.data(withJSONObject: raw)) }
    let morning = try item()
    let filter = BriefingFilter(hosts: ["mini"], projects: ["/a/app"])
    let picked = BriefingSelection(morning, filter: filter)
    #expect(picked.markdown == "**甲**\n- B [3]")
    #expect(picked.sources.map(\.number) == [3])
    #expect(picked.sources.first?.records.first?.recordID == "r3")
    #expect(BriefingSelection(morning, filter: .init(hosts: ["mac"], projects: ["/b/app"])).markdown.isEmpty)
    #expect(BriefingSelection(morning, filter: .init()).markdown == morning.markdown)
    var multiple = filter
    multiple.hosts.insert("mac")
    #expect(BriefingSelection(morning, filter: multiple).sources.map(\.number) == [1, 2, 3])
    multiple.projects.insert("/b/app")
    #expect(BriefingSelection(morning, filter: multiple).markdown == morning.markdown)
    multiple.hosts.remove("mac")
    #expect(BriefingSelection(morning, filter: multiple).sources.map(\.number) == [3, 4])
    multiple.projects.removeAll()
    #expect(BriefingSelection(morning, filter: multiple).sources.map(\.number) == [3, 4])
    multiple.hosts.removeAll()
    #expect(!multiple.active)
    for kind in ["daily", "weekly"] {
        raw["kind"] = kind
        raw["body_source"] = "partial"
        raw["markdown"] = "**甲**\n- A [1]\n- B [2]\n\n**乙**\n- C [3]"
        let report = try item()
        let selection = BriefingSelection(report, filter: filter)
        #expect(selection.markdown == "**甲**\n- B [2]")
        #expect(selection.sources.map(\.number) == [2])
        #expect(!report.shareMarkdown(for: selection.markdown).contains("[1]"))
    }
}

@Test func visibleAndMutedBriefingsAreNotReplayedOnLaterSnapshots() {
    var notices = ReportNoticeFilter(launchedAt: 100)
    let previous = ReportNotice(id: "yesterday", kind: "daily", updatedAt: 80)
    let visible = ReportNotice(id: "today", kind: "daily", updatedAt: 101)
    let other = ReportNotice(id: "week", kind: "weekly", updatedAt: 102)
    let first = notices.take([other, visible, previous], enabled: true, reading: visible.id)
    #expect(first == [other])
    let newer = ReportNotice(id: "today", kind: "daily", updatedAt: 103)
    let muted = notices.take([newer], enabled: false, reading: nil)
    #expect(muted.isEmpty)
    let repeated = notices.take([newer, other, visible], enabled: true, reading: nil)
    #expect(repeated.isEmpty)
    let updated = ReportNotice(id: "today", kind: "daily", updatedAt: 104)
    let delivered = notices.take([updated], enabled: true, reading: nil)
    #expect(delivered == [updated])
}
