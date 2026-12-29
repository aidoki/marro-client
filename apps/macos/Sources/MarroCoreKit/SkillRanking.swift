import Foundation

public struct RankedSkill: Identifiable, Sendable {
    public let rank: Int
    public let source: String
    public let skillID: String
    public let name: String
    public let installs: Int
    public let change: Int?
    public let url: URL

    public var id: Int { rank }

    public func matches(_ query: String) -> Bool {
        query.isEmpty || name.localizedCaseInsensitiveContains(query)
            || source.localizedCaseInsensitiveContains(query) || skillID.localizedCaseInsensitiveContains(query)
    }
}

public enum SkillRanking: String, CaseIterable, Sendable {
    case all = "/", trending = "/trending", hot = "/hot"

    public var url: URL { URL(string: "https://www.skills.sh" + rawValue)! }

    private struct Entry: Decodable {
        let source: String
        let skillId: String
        let name: String
        let installs: Int
        let change: Int?
    }

    // Next.js can split the same JSON value across several flight chunks.
    // Decode the string literals without evaluating any JavaScript.
    public static func parse(_ data: Data) throws -> [RankedSkill] {
        let invalid = CocoaError(.fileReadCorruptFile)
        guard data.count <= 12_000_000, let html = String(data: data, encoding: .utf8) else { throw invalid }
        let script = try NSRegularExpression(
            pattern: #"<script\b[^>]*>\s*self\.__next_f\.push\((\[1\s*,.*?\])\)\s*;?\s*</script>"#,
            options: [.dotMatchesLineSeparators]
        )
        var payload = ""
        for match in script.matches(in: html, range: NSRange(html.startIndex..., in: html)) {
            guard let range = Range(match.range(at: 1), in: html),
                  let pair = try JSONSerialization.jsonObject(with: Data(html[range].utf8)) as? [Any],
                  pair.count == 2, let chunk = pair[1] as? String else { throw invalid }
            payload.append(chunk)
        }
        guard let key = payload.range(of: #""initialSkills"\s*:\s*\["#, options: .regularExpression)
        else { throw invalid }
        let array = payload[payload.index(before: key.upperBound)...].utf8
        var depth = 0, quoted = false, escaped = false
        for index in array.indices {
            let byte = array[index]
            if escaped { escaped = false; continue }
            if quoted && byte == 92 { escaped = true; continue }
            if byte == 34 { quoted.toggle(); continue }
            if quoted { continue }
            if byte == 91 { depth += 1 }
            if byte == 93 { depth -= 1 }
            guard depth == 0 else { continue }
            let rows = try JSONDecoder().decode([Entry].self, from: Data(array[...index]))
            guard (1...2000).contains(rows.count) else { throw invalid }
            return try rows.enumerated().map { offset, row in
                let parts = row.source.components(separatedBy: "/") + [row.skillId]
                guard row.installs >= 0, row.source.count <= 512,
                      (parts + [row.name]).allSatisfy({ (1...512).contains($0.count) &&
                          !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty &&
                          $0 != "." && $0 != ".." && !$0.contains("/") && !$0.contains("\\") })
                else { throw invalid }
                let destination = parts.reduce(Self.all.url) { $0.appending(component: $1) }
                return RankedSkill(rank: offset + 1, source: row.source, skillID: row.skillId,
                                   name: row.name, installs: row.installs, change: row.change, url: destination)
            }
        }
        throw invalid
    }
}
