import Foundation

public struct TurnUsageProjection: Sendable {
    public struct Bucket: Identifiable, Sendable {
        public let id: Int
        public let recordIndex: Int
        public private(set) var tokens: Int64?
        public private(set) var count = 0
        public private(set) var unknown = 0

        fileprivate mutating func add(_ event: SessionUsage) {
            count += 1
            if let total = event.Total { tokens = (tokens ?? 0) + total }
            else { unknown += 1 }
        }
    }

    public private(set) var buckets: [Bucket]
    public private(set) var unmatched = Bucket(id: 0, recordIndex: -1)

    public init(usage: [SessionUsage], records: [SessionRecord], turns: [ContextProjection.Turn]) {
        buckets = turns.enumerated().map { Bucket(id: $0.offset + 1, recordIndex: $0.element.id) }
        // -1 represents conflicting evidence or material before the first prompt.
        func merge(_ a: Int, _ b: Int) -> Int { a == b ? a : -1 }
        var byID = [String: Int]()
        var bySource = [String: Int]()
        var byTime = [Int64: Int]()
        var byMarker = [Int64: Int]()
        var starts = [Int64]()
        var current = -1
        var ordered = true
        var latest: Int64 = 0
        for (i, record) in records.enumerated() {
            let ts = record.TS ?? 0
            if current + 1 < turns.count, turns[current + 1].id == i {
                current += 1
                if ts <= (starts.last ?? 0) { ordered = false }
                starts.append(ts)
            }
            if !record.RecordID.isEmpty { byID[record.RecordID] = current }
            if record.SessionID.hasPrefix("opencode:") {
                let prefix = record.SessionID + ":id:"
                if let id = record.EvidenceID.components(separatedBy: ":message:message:").last,
                   id != record.EvidenceID {
                    let key = prefix + "0:" + id
                    bySource[key] = merge(bySource[key] ?? current, current)
                }
                if let part = record.RecordID.components(separatedBy: ":part:").last, part != record.RecordID {
                    let key = prefix + "1:" + part
                    bySource[key] = merge(bySource[key] ?? current, current)
                }
            }
            guard ts > 0 else { continue }
            latest = max(ts, latest)
            byTime[ts] = merge(byTime[ts] ?? current, current)
            if record.Kind == "boundary", record.Content == "Token usage" {
                byMarker[ts] = merge(byMarker[ts] ?? current, current)
            }
        }

        func resolve(_ event: SessionUsage) -> Int {
            if let id = event.RecordID, !id.isEmpty { return byID[id] ?? -1 }
            if let index = bySource[event.ID] { return index }
            let ts = event.TS
            if let index = byMarker[ts] ?? byTime[ts] { return index }
            // Missing event timestamps can be replaced by file mtime during
            // ingestion. Never extend a turn beyond the observed timeline.
            guard ordered, ts > 0, ts <= latest else { return -1 }
            var low = 0, high = starts.count
            while low < high {
                let mid = (low + high) / 2
                if starts[mid] <= ts { low = mid + 1 } else { high = mid }
            }
            return low - 1
        }
        for event in usage {
            let index = resolve(event)
            if index >= 0 { buckets[index].add(event) }
            else { unmatched.add(event) }
        }
    }
}
