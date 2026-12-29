import Foundation

public struct ToolboxDownload<Value: Sendable>: Sendable {
    public let value: Value
    public let fetchedAt: Date
    public let stale: Bool
}

/// Only public catalog requests. Validate a response before replacing the last usable copy.
public enum ToolboxSource {
    public static func data<Value: Sendable>(_ url: URL, refresh: Bool, maxAge: TimeInterval,
                                             parse: (Data) throws -> Value) async throws -> ToolboxDownload<Value> {
        let location = URL.cachesDirectory.appending(path: "com.aidoki.marro/Toolbox", directoryHint: .isDirectory)
        let file = location.appending(path: url.absoluteString.addingPercentEncoding(withAllowedCharacters: .alphanumerics)!)
        return try await load(file: file, refresh: refresh, maxAge: maxAge, parse: parse) {
            var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 20)
            request.httpShouldHandleCookies = false
            let (data, response) = try await URLSession.shared.data(for: request)
            guard let http = response as? HTTPURLResponse, http.statusCode == 200,
                  response.url?.scheme == "https", !data.isEmpty else { throw URLError(.badServerResponse) }
            return data
        }
    }

    static func load<Value: Sendable>(file: URL, refresh: Bool, maxAge: TimeInterval,
                                     parse: (Data) throws -> Value,
                                     fetch: () async throws -> Data) async throws -> ToolboxDownload<Value> {
        let modified = try? file.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate
        func cached(stale: Bool) -> ToolboxDownload<Value>? {
            guard let modified, let data = try? Data(contentsOf: file), let value = try? parse(data) else { return nil }
            return ToolboxDownload(value: value, fetchedAt: modified, stale: stale)
        }
        if !refresh, let modified, Date().timeIntervalSince(modified) < maxAge,
           let hit = cached(stale: false) { return hit }
        do {
            let data = try await fetch()
            try Task.checkCancellation()
            let value = try parse(data)
            try Task.checkCancellation()
            try? FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
            try? data.write(to: file, options: .atomic)
            return ToolboxDownload(value: value, fetchedAt: Date(), stale: false)
        } catch {
            try Task.checkCancellation()
            if let hit = cached(stale: true) { return hit }
            throw error
        }
    }
}
