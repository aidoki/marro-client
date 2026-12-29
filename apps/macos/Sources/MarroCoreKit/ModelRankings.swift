import Foundation

public enum ModelBoard: Sendable {
    case intelligence, text, webDev, agent
}

public struct ModelRankings: Sendable {
    public struct Match: Sendable {
        public let rank: Int
        public let name: String
        public let arenaScore: Double?
        public let localModels: [String]
    }

    public let matches: [Match]
    public let unmatched: [String]
    public let modelCount: Int
    public let rankedCount: Int
    /// Arena publication date or Artificial Analysis Intelligence Index version.
    public let edition: String

    struct Entry {
        let rank: Int
        let name: String
        var arenaScore: Double?
        var slug: String?
    }

    // Match whole identifiers. Only a benchmark entry can introduce aliases for
    // its published variants, so a local "mini" or "high" never matches by prefix.
    private static func key(_ name: String) -> String {
        name.lowercased().split { !$0.isLetter && !$0.isNumber }.joined(separator: "-")
    }

    private static func aliases(_ entry: Entry) -> Set<String> {
        var keys = Set([key(entry.name)])
        if let slug = entry.slug { keys.insert(key(slug)) }
        if let parenthesis = entry.name.firstIndex(of: "("), entry.name.hasSuffix(")") {
            let base = String(entry.name[..<parenthesis])
            keys.insert(key(base))
            // Arena labels can include both an effort and a release date.
            for option in entry.name[parenthesis...].dropFirst().dropLast().split(separator: ",") {
                keys.insert(key(base + " " + option))
            }
        }
        return keys
    }

    init(models: [String], entries: [Entry], edition: String) {
        let identifiers = Dictionary(grouping: models) { model in
            Self.key(String(model.split(separator: "/").last ?? ""))
        }
        var matched = Set<String>()
        matches = entries.compactMap { entry in
            let names = Self.aliases(entry).flatMap { identifiers[$0] ?? [] }.sorted()
            guard !names.isEmpty else { return nil }
            matched.formUnion(names)
            return Match(rank: entry.rank, name: entry.name, arenaScore: entry.arenaScore, localModels: names)
        }
        unmatched = models.filter { !matched.contains($0) }
        modelCount = models.count
        rankedCount = entries.count
        self.edition = edition
    }
}
