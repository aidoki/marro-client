import Foundation

public struct SessionVisibility: Equatable, Codable, Sendable {
    public struct Directory: Hashable, Codable, Sendable {
        public let host: String
        public let path: String

        public init?(host: String, path input: String) {
            var path = input.trimmingCharacters(in: .whitespacesAndNewlines)
            if host == "local" && (path == "~" || path.hasPrefix("~/")) {
                path = (path as NSString).expandingTildeInPath
            }
            guard path.hasPrefix("/") else { return nil }
            var parts = [Substring]()
            for component in path.split(separator: "/") {
                switch component {
                case ".": continue
                case "..": _ = parts.popLast()
                default: parts.append(component)
                }
            }
            self.host = host
            self.path = "/" + parts.joined(separator: "/")
        }
    }

    public static let key = "sessionVisibility.v1"
    public var enabled = true
    public var minimum = 10_000
    public var paths = [Directory]()
    public init() {}

    public static func read(_ defaults: UserDefaults = .standard) -> Self {
        stored(defaults) ?? Self()
    }

    /// An unreadable saved filter must never broaden agent access.
    static func stored(_ defaults: UserDefaults) -> Self? {
        guard let value = defaults.object(forKey: key) else { return Self() }
        guard let data = value as? Data else { return nil }
        return try? JSONDecoder().decode(Self.self, from: data)
    }

    public func save(_ defaults: UserDefaults = .standard) {
        defaults.set(try? JSONEncoder().encode(self), forKey: Self.key)
    }

    func applying(to url: String) throws -> String {
        guard enabled || !paths.isEmpty else { return url }
        var applied = self
        if !enabled { applied.minimum = 0 }
        let data = try JSONEncoder().encode(applied)
        let json = String(decoding: data, as: UTF8.self)
        let encoded = json.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? ""
        return url + (url.contains("?") ? "&" : "?") + "visibility=" + encoded
    }
}
