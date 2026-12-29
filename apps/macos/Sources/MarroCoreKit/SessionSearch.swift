import Foundation

extension UnixSocketClient {
    public func searchSessions(query: String, host: String, agent: String, includeHidden: Bool = false) async throws -> [SearchHit] {
        var parts = URLComponents()
        parts.queryItems = [
            URLQueryItem(name: "group", value: "session"),
            URLQueryItem(name: "limit", value: "30"),
            URLQueryItem(name: "q", value: query),
            URLQueryItem(name: "host", value: host),
            URLQueryItem(name: "agent", value: agent),
        ]
        let encoded = (parts.percentEncodedQuery ?? "").replacingOccurrences(of: "+", with: "%2B")
        let url = "/v1/search?\(encoded)"
        return try await get(SearchResponse.self, path: includeHidden ? url : SessionVisibility.read().applying(to: url)).hits ?? []
    }
}

extension SearchHit {
    public var projectPath: String? {
        [repoRoot, cwd].compactMap { $0 }.first { !$0.isEmpty }
    }

    public var resumeCommand: String? {
        // IDs can originate from filenames on remote hosts. Only copy a single safe argument.
        guard let id = nativeID, id.wholeMatch(of: #/[A-Za-z0-9_][A-Za-z0-9_.:-]*/#) != nil else { return nil }
        switch agent {
        case "codex": return "codex resume \(id)"
        case "claude": return "claude --resume \(id)"
        case "agy": return "agy --resume \(id)"
        case "pi": return "pi --session \(id)"
        case "opencode": return "opencode --session \(id)"
        default: return nil
        }
    }
}
