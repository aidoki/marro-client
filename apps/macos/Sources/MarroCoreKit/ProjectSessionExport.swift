import Foundation

public struct ProjectSessionExport: Identifiable, Sendable {
    public enum Format: String, CaseIterable, Sendable {
        case both = "Markdown + JSON"
        case markdown = "Markdown"
        case json = "JSON"
    }

    public let id = UUID()
    public let host, path: String
    public let visible, all: [SessionListing]

    public init(host: String, path: String, visible: [SessionListing], library: [SessionListing]) {
        self.host = host
        self.path = path
        self.all = library.filter { $0.Host == host && $0.Project == path }
        self.visible = visible.filter { $0.Host == host && $0.Project == path }
    }

    public func export(to directory: URL, format: Format, includeAll: Bool, client: UnixSocketClient,
                       progress: @MainActor @Sendable (Int) -> Void) async throws -> URL {
        let reader = UnixSocketClient(socketPath: client.socketPath, timeoutSeconds: max(30, client.timeoutSeconds))
        return try await write(to: directory, format: format, includeAll: includeAll, read: { id in
            let detail = try await reader.fetchSession(id: id)
            try Task.checkCancellation()
            return (detail, try await reader.usageEvents(id: id))
        }, progress: progress)
    }

    private struct Document: Encodable {
        let session: SessionHeader
        let parent, role, trigger: String
        let records: [SessionRecord]
        let usage: [SessionUsage]
    }

    private struct Entry: Encodable {
        let id, title, agent: String
        let records: Int
        let tokens: Int64?
        let markdown, json: String?
    }

    private struct Manifest: Encodable {
        let version = 1
        let host, project, exportedAt, scope: String
        let sessions: [Entry]
    }

    enum Failure: LocalizedError {
        case empty, changed
        var errorDescription: String? {
            switch self {
            case .empty: L("没有可导出的会话。")
            case .changed: L("会话所属项目已变更，请刷新列表后重试。")
            }
        }
    }

    // Stage beside the destination so a failed or cancelled job never publishes a partial project.
    func write(to directory: URL, format: Format, includeAll: Bool,
               read: (String) async throws -> (SessionDetailResponse, [SessionUsage]),
               progress: @MainActor @Sendable (Int) -> Void) async throws -> URL {
        let rows = includeAll ? all : visible
        guard !rows.isEmpty else { throw Failure.empty }
        let fm = FileManager.default
        let staging = directory.appendingPathComponent(".marro-\(UUID().uuidString)", isDirectory: true)
        try fm.createDirectory(at: staging, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        defer { try? fm.removeItem(at: staging) }

        let now = Date()
        let iso = ISO8601DateFormatter()
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]
        var entries = [Entry]()
        for (offset, row) in rows.enumerated() {
            try Task.checkCancellation()
            let (detail, usage) = try await read(row.ID)
            try Task.checkCancellation()
            let header = detail.session
            let records = detail.records ?? []
            guard header.SessionID == row.ID, header.HostID == host,
                  (header.Cwd.isEmpty ? header.RepoRoot : header.Cwd) == path,
                  records.allSatisfy({ $0.SessionID == row.ID && $0.HostID == host }) else { throw Failure.changed }
            let doc = Document(session: header, parent: row.Parent, role: row.sessionRole.rawValue,
                               trigger: row.triggerSource.rawValue, records: records, usage: usage)
            let amounts = usage.compactMap(\.Total)
            let stem = String(format: "%04d", offset + 1)
            let entry = Entry(id: row.ID, title: header.Title.isEmpty ? row.ID : header.Title, agent: header.Agent,
                              records: records.count, tokens: amounts.isEmpty ? nil : amounts.reduce(0, +),
                              markdown: format == .json ? nil : stem + ".md", json: format == .markdown ? nil : stem + ".json")
            if let file = entry.json {
                try encoder.encode(doc).write(to: staging.appendingPathComponent(file), options: .withoutOverwriting)
            }
            if let file = entry.markdown {
                let text = try markdown(doc, entry: entry, iso: iso)
                try Data(text.utf8).write(to: staging.appendingPathComponent(file), options: .withoutOverwriting)
            }
            entries.append(entry)
            await progress(entries.count)
        }
        try Task.checkCancellation()
        let stamp = iso.string(from: now)
        let manifest = Manifest(host: host, project: path, exportedAt: stamp, scope: includeAll ? "all" : "filtered", sessions: entries)
        if format != .markdown {
            try encoder.encode(manifest).write(to: staging.appendingPathComponent("index.json"), options: .withoutOverwriting)
        }
        if format != .json {
            var text = L("# 项目会话\n\n%@ · %@\n\n%@ 个会话 · %@\n\n", Self.inline(host), Self.inline(path.isEmpty ? L("未记录工作目录") : path), entries.count, stamp)
            for entry in entries {
                guard let file = entry.markdown else { continue }
                text += L("- [%@](%@) · %@ · %@ 条记录", Self.inline(entry.title), file, Self.inline(entry.agent), entry.records)
                if let tokens = entry.tokens { text += " · \(tokens) Token" }
                if let json = entry.json { text += " · [JSON](\(json))" }
                text += "\n"
            }
            try Data(text.utf8).write(to: staging.appendingPathComponent("index.md"), options: .withoutOverwriting)
        }
        let component = (path as NSString).lastPathComponent
        let safe = component.unicodeScalars.filter { CharacterSet.alphanumerics.contains($0) || "-_".unicodeScalars.contains($0) }.prefix(40)
        let name = safe.isEmpty ? "Sessions" : String(String.UnicodeScalarView(safe))
        let base = "Marro-\(name)-\(stamp.replacingOccurrences(of: ":", with: ""))"
        var target = directory.appendingPathComponent(base, isDirectory: true)
        if fm.fileExists(atPath: target.path) {
            target = directory.appendingPathComponent(base + "-" + UUID().uuidString.prefix(6), isDirectory: true)
        }
        try Task.checkCancellation()
        try fm.moveItem(at: staging, to: target)
        return target
    }

    private static func inline(_ text: String) -> String {
        var result = text.components(separatedBy: .newlines).joined(separator: " ")
        for token in ["\\", "[", "]", "<", ">", "*", "_", "`"] {
            result = result.replacingOccurrences(of: token, with: "\\" + token)
        }
        return result
    }

    // Preserve the legacy Markdown front matter, timestamps and variable-length tool fences.
    private func markdown(_ doc: Document, entry: Entry, iso: ISO8601DateFormatter) throws -> String {
        let s = doc.session
        func time(_ ms: Int64) -> String { iso.string(from: Date(timeIntervalSince1970: Double(ms) / 1000)) }
        let fields = [("id", s.SessionID), ("agent", s.Agent), ("host", host), ("cwd", path),
                      ("provider", s.Provider), ("model", s.Model), ("branch", s.GitBranch),
                      ("role", doc.role), ("trigger", doc.trigger), ("parent", doc.parent)]
        let encoder = JSONEncoder()
        encoder.outputFormatting = .withoutEscapingSlashes
        var text = "---\n"
        for (key, value) in fields {
            text += "\(key): \(String(decoding: try encoder.encode(value), as: UTF8.self))\n"
        }
        text += "started_at: \(time(s.StartedAt))\nupdated_at: \(time(s.UpdatedAt))\nrecord_count: \(entry.records)\n"
        if let tokens = entry.tokens { text += "tokens: \(tokens)\n" }
        text += L("---\n\n# %@\n\n[返回项目索引](index.md)\n", Self.inline(entry.title))
        if doc.records.isEmpty { text += L("\n没有已索引的对话记录。\n") }
        for record in doc.records {
            try Task.checkCancellation()
            let parts = [record.Role, record.Kind == "message" ? "" : record.Kind, record.ToolName,
                         record.IsError ? L("错误") : "", record.TS.map(time) ?? ""]
            text += "\n## " + parts.filter { !$0.isEmpty }.map(Self.inline).joined(separator: " · ") + "\n\n"
            switch record.Kind {
            case "tool_call", "tool_result":
                var body = record.Content
                if let input = record.ToolInput, !input.isEmpty, input != body { body += "\n" + input }
                var length = 3
                if body.contains("```") {
                    var run = 0
                    for byte in body.utf8 {
                        run = byte == 96 ? run + 1 : 0
                        length = max(length, run + 1)
                    }
                }
                let fence = String(repeating: "`", count: length)
                text += fence + "text\n" + body + "\n" + fence + "\n"
            case "reasoning":
                text += "> " + record.Content.replacingOccurrences(of: "\n", with: "\n> ") + "\n"
            default:
                text += record.Content + "\n"
            }
        }
        return text
    }
}
