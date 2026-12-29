import Foundation

public struct BriefingFilter: Hashable, Sendable {
    public var hosts: Set<String>
    public var projects: Set<String>

    public init(hosts: Set<String> = [], projects: Set<String> = []) {
        self.hosts = hosts
        self.projects = projects
    }

    public var active: Bool { !hosts.isEmpty || !projects.isEmpty }

    public func matches(_ task: TaskItem) -> Bool {
        (hosts.isEmpty || hosts.contains(task.hostID)) &&
        (projects.isEmpty || projects.contains(task.repoRoot ?? ""))
    }
}

/// Filter the saved snapshot without renumbering its citations. Daily and weekly
/// reports number tasks, while morning and legacy reports number individual records.
public struct BriefingSelection {
    public let hosts: [String]
    public let projects: [String]
    public let sources: [BriefingSource]
    public let related: [TaskItem]
    public let markdown: String

    public init(_ item: BriefingItem, filter: BriefingFilter) {
        let tasks = item.decodedTasks
        hosts = Set(tasks.map(\.hostID)).sorted()
        projects = Set(tasks.map { $0.repoRoot ?? "" }).sorted { $0.localizedStandardCompare($1) == .orderedAscending }
        let all = item.sources(for: tasks)
        sources = filter.active ? all.filter { filter.matches(tasks[$0.taskIndex]) } : all
        related = tasks.enumerated().compactMap { index, task in
            guard filter.matches(task), !task.sessionIDs.isEmpty,
                  !item.usesWorkReferences || all[index].records.isEmpty else { return nil }
            return task
        }
        let numbers = Set(sources.map(\.number))
        let allSelected = (filter.hosts.isEmpty || filter.hosts.isSuperset(of: hosts)) &&
            (filter.projects.isEmpty || filter.projects.isSuperset(of: projects))
        markdown = allSelected ? item.markdown : Self.select(item.markdown, numbers: numbers)
    }

    private static func select(_ body: String, numbers: Set<Int>) -> String {
        var result: [String] = []
        var heading: String?
        for line in body.components(separatedBy: .newlines) {
            if line.hasPrefix("**") && line.hasSuffix("**") {
                heading = line
                continue
            }
            // A cross-project overview cannot be attributed to a single project.
            let refs = line.matches(of: #/\[([1-9][0-9]*)\]/#).compactMap { Int($0.1) }
            guard !refs.isEmpty, refs.allSatisfy(numbers.contains) else { continue }
            if let title = heading {
                if !result.isEmpty { result.append("") }
                result.append(title)
                heading = nil
            }
            result.append(line)
        }
        return result.joined(separator: "\n")
    }
}
