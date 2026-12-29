import Foundation

public struct BriefingSource: Identifiable, Sendable {
    public var id: Int { number }
    public let number: Int
    let taskIndex: Int
    public let topic: String
    public let records: [BriefingRecord]
}

extension BriefingItem {
    public var hasReadableBody: Bool {
        generationStatus == "summarized" || (["daily", "weekly"].contains(kind) && generationStatus == "local")
    }

    public var usesWorkReferences: Bool {
        ["daily", "weekly"].contains(kind) && !(bodySource ?? "").isEmpty
    }

    public var workCoverageSummary: String? {
        guard usesWorkReferences, let coverage = workCoverage else { return nil }
        let counts = L("共 %@ 项工作，已发送给模型 %@ 项", coverage.total, coverage.modelItems)
        guard kind == "weekly" else { return counts }
        return counts + " · " + L("参考了 %@ 份日报，另有 %@ 个时段根据本机记录整理", coverage.reusedDays, coverage.rebuiltSlices)
    }

    public var sources: [BriefingSource] { sources(for: decodedTasks) }

    /// Keep empty work items in the sequence. A missing record must never shift later links.
    public func sources(for tasks: [TaskItem]) -> [BriefingSource] {
        if usesWorkReferences {
            return tasks.enumerated().map { index, task in
                BriefingSource(number: index + 1, taskIndex: index, topic: [task.reportLabel, task.title].compactMap { $0 }.joined(separator: " · "), records: task.briefingRecords)
            }
        }
        var result = [BriefingSource]()
        for (index, task) in tasks.enumerated() {
            for record in task.briefingRecords {
                result.append(BriefingSource(number: result.count + 1, taskIndex: index, topic: task.title, records: [record]))
            }
        }
        return result
    }

    public var sourceLabel: String {
        switch bodySource {
        case "model": L("模型归纳")
        case "partial": L("部分本地整理")
        case "local": L("本地工作概览")
        default: L("来源未知")
        }
    }

    public func linkedBody(sourceNumbers: Set<Int>, body: String? = nil) -> AttributedString {
        let markdown = body ?? self.markdown
        var text = (try? AttributedString(markdown: markdown, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))) ?? AttributedString(markdown)
        let visible = String(text.characters)
        for match in visible.matches(of: #/\[([1-9][0-9]*)\]/#) {
            guard let number = Int(match.1), sourceNumbers.contains(number),
                  let range = Range(match.range, in: text) else { continue }
            text[range].link = URL(string: "marro-evidence://record/\(number)")
        }
        return text
    }

    public var shareMarkdown: String { shareMarkdown(for: markdown) }

    public func shareMarkdown(for markdown: String) -> String {
        guard usesWorkReferences else { return usage.map { $0.summary + "\n\n" + markdown } ?? markdown }
        let tasks = decodedTasks
        let cited = Set(markdown.matches(of: #/\[([1-9][0-9]*)\]/#).compactMap { Int($0.1) })
        let index = cited.sorted().compactMap { number -> String? in
            guard number <= tasks.count else { return nil }
            let task = tasks[number - 1]
            guard !task.briefingRecords.isEmpty else { return nil }
            let topic = [task.reportLabel, task.title].compactMap { $0 }.joined(separator: " · ")
            let title = topic.split(whereSeparator: \.isWhitespace).joined(separator: " ")
            return "- [\(number)] \(String(title.prefix(60)))"
        }
        let body = ["**\(sourceLabel)**", usage?.summary, markdown].compactMap { $0 }.joined(separator: "\n\n")
        return index.isEmpty ? body : body + "\n\n### " + L("引用来源") + "\n\n" + index.joined(separator: "\n")
    }
}
