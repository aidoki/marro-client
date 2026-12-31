import Foundation

public struct SessionSource: Codable, Equatable, Identifiable, Sendable {
    public let id: String
    public let client: String
    public let format: String
    public let roots: [String]
    public let hostID: String?
    public let match: String?
    public let namespace: String?
    public let usage: String?
    public let fields: [String: String]?

    enum CodingKeys: String, CodingKey {
        case id, client, format, roots, match, namespace, usage, fields
        case hostID = "host_id"
    }

    public init(folder: URL, format: SourceFormat) {
        id = "folder." + UUID().uuidString.lowercased()
        client = format.name
        self.format = format.id
        roots = [folder.standardizedFileURL.path]
        hostID = nil
        match = nil
        namespace = nil
        usage = nil
        fields = nil
    }
}

public struct SourceCatalog: Codable, Equatable, Sendable {
    public let schema: Int
    public var sources: [SessionSource]

    /// Preserve unrelated bindings and allow updates by stable source ID.
    public func merging(_ additions: [SessionSource]) -> SourceCatalog {
        var next = self
        for source in additions {
            if let index = next.sources.firstIndex(where: { $0.id == source.id }) {
                next.sources[index] = source
            } else {
                next.sources.append(source)
            }
        }
        return next
    }
}

public struct SourceFormat: Decodable, Identifiable, Sendable {
    public let id: String
    public let name: String
}

public struct LocalSourcePath: Decodable, Sendable {
    public let client: String
    public let path: String
}

public struct SourceSettings: Decodable, Sendable {
    public let catalog: SourceCatalog
    public let previous: SourceCatalog?
    public let formats: [SourceFormat]
    public let defaultAgents: [String: String]
    public fileprivate(set) var localPaths: [LocalSourcePath]?
    public let problem: String?

    enum CodingKeys: String, CodingKey {
        case catalog, previous, formats, problem
        case defaultAgents = "default_agents"
        case localPaths = "local_paths"
    }
}

public struct SourcePreview: Decodable, Sendable {
    public let files, new, duplicates, replacements, withoutUsage, errors, unavailable, remote: Int
    enum CodingKeys: String, CodingKey {
        case files, new, duplicates, replacements, errors, unavailable, remote
        case withoutUsage = "without_usage"
    }
}

public extension UnixSocketClient {
    func sourceSettings() async throws -> SourceSettings {
        var settings = try await get(SourceSettings.self, path: "/v1/sources")
        // A separately installed Core may only expose unlabeled watch paths.
        if settings.localPaths == nil {
            settings.localPaths = try? await fetchEffectiveRoots().map { LocalSourcePath(client: "", path: $0) }
        }
        return settings
    }

    func validateSourceDocument(_ data: Data) async throws -> SourceCatalog {
        let response = try await request(method: "POST", path: "/v1/sources/validate", body: data)
        return try JSONDecoder().decode(SourceCatalog.self, from: response)
    }

    func previewSources(_ catalog: SourceCatalog) async throws -> SourcePreview {
        let preview = UnixSocketClient(socketPath: socketPath, timeoutSeconds: 120)
        return try await preview.postJSON(catalog, to: "/v1/sources/preview", responseType: SourcePreview.self)
    }

    func saveSources(_ catalog: SourceCatalog) async throws {
        try await putJSON(catalog, to: "/v1/sources")
    }
}
