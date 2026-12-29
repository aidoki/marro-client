import Foundation
import Testing
@testable import MarroCoreKit

struct ProjectSessionExportTests {
    private func listing(_ id: String, host: String = "ssh", path: String = "/repo", hidden: Bool = false) -> SessionListing {
        SessionListing(ID: id, Host: host, Agent: "codex", Title: "同一个标题", Project: path, Branch: "main",
                       Model: "m", Outcome: "done", Parent: "", Role: "primary", Trigger: hidden ? "scheduled" : "unknown",
                       Subagent: false, Hidden: hidden, Started: 1000, Updated: 2000, Days: [], Context: nil, Turns: nil)
    }

    private var plan: ProjectSessionExport {
        let rows = [listing("a"), listing("b", host: "local"), listing("c", path: "/repo/sub"), listing("d", hidden: true)]
        return ProjectSessionExport(host: "ssh", path: "/repo", visible: Array(rows.prefix(3)), library: rows)
    }

    private func read(_ id: String) -> (SessionDetailResponse, [SessionUsage]) {
        let header = SessionHeader(SessionID: id, HostID: "ssh", Agent: "codex", NativeID: id, Title: "../[同一个标题](url)",
                                   Cwd: "", RepoRoot: "/repo", GitBranch: "main", Provider: "p", Model: "m",
                                   StartedAt: 1000, UpdatedAt: 2000, LastOutcome: "done", InputTokens: 11,
                                   OutputTokens: 4, CacheReadTokens: nil, CacheWriteTokens: nil, EstimatedCostUSD: nil)
        let record = SessionRecord(RecordID: "r", EvidenceID: "", SessionID: id, HostID: "ssh", Seq: 0,
                                   Kind: "tool_call", Role: "assistant", ToolName: "write", Content: "```\n正文\n```",
                                   TS: 1000, IsError: false, FilePath: "", ChangeKind: "", ToolInput: "参数")
        let usage = SessionUsage(ID: "u", Model: "m", Provider: "p", Date: "", RecordID: "r", TS: 1000, Input: 11,
                                 Output: 4, CacheRead: nil, CacheWrite: nil, Reasoning: nil, Total: 15,
                                 UncachedInput: nil, PlainOutput: nil)
        return (SessionDetailResponse(session: header, records: id == "a" ? [record] : nil), [usage])
    }

    private func temporaryDirectory() throws -> URL {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        return directory
    }

    @Test func exportScopesFormatsAndRepeatedNames() async throws {
        let fm = FileManager.default
        let root = try temporaryDirectory()
        defer { try? fm.removeItem(at: root) }
        #expect(plan.visible.map(\.ID) == ["a"])
        #expect(plan.all.map(\.ID) == ["a", "d"])
        let first = try await plan.write(to: root, format: .both, includeAll: false, read: read, progress: { _ in })
        #expect(try fm.contentsOfDirectory(atPath: first.path).sorted() == ["0001.json","0001.md","index.json","index.md"])
        let content = try String(contentsOf: first.appendingPathComponent("0001.md"), encoding: .utf8)
        #expect(content.contains("````text\n```\n正文\n```\n参数\n````"))
        #expect(content.contains("tokens: 15"))
        let data = try Data(contentsOf: first.appendingPathComponent("0001.json"))
        let decoded = try JSONDecoder().decode(SessionDetailResponse.self, from: data)
        #expect(decoded.records == read("a").0.records)
        let second = try await plan.write(to: root, format: .json, includeAll: true, read: read, progress: { _ in })
        #expect(first != second)
        #expect(try fm.contentsOfDirectory(atPath: second.path).sorted() == ["0001.json","0002.json","index.json"])
        let hidden = try String(contentsOf: second.appendingPathComponent("0002.json"), encoding: .utf8)
        #expect(hidden.contains("scheduled"))
        let third = try await plan.write(to: root, format: .markdown, includeAll: true, read: read, progress: { _ in })
        #expect(try fm.contentsOfDirectory(atPath: third.path).sorted() == ["0001.md","0002.md","index.md"])
        #expect(try Data(contentsOf: first.appendingPathComponent("0001.json")) == data)
    }

    @Test func failedOrCancelledExportLeavesNoPartialProject() async throws {
        let fm = FileManager.default
        let root = try temporaryDirectory()
        defer { try? fm.removeItem(at: root) }
        await #expect(throws: ProjectSessionExport.Failure.self) {
            try await plan.write(to: root, format: .both, includeAll: true, read: { _ in read("a") }, progress: { _ in })
        }
        let task = Task {
            try await plan.write(to: root, format: .both, includeAll: true, read: read, progress: { _ in
                withUnsafeCurrentTask { $0?.cancel() }
            })
        }
        await #expect(throws: CancellationError.self) { try await task.value }
        #expect(try fm.contentsOfDirectory(atPath: root.path).isEmpty)
    }
}
