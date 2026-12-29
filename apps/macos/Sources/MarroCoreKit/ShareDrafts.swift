import Observation

/// Ephemeral edits belong to one share window and to exactly the data being shared.
@Observable public final class ShareDrafts {
    private struct Scope: Hashable {
        let start, end: String
        let host, agent: String?

        init(_ report: UsageReport) {
            start = report.startDate
            end = report.endDate
            host = report.hostFilter
            agent = report.agentFilter
        }
    }

    private var text: [Scope: String] = [:]

    public init() {}

    public subscript(report: UsageReport) -> String {
        get { text[Scope(report)] ?? "" }
        set { text[Scope(report)] = newValue.isEmpty ? nil : newValue }
    }
}
