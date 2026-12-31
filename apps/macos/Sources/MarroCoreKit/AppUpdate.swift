import Foundation

public enum UpdateChannel: String, CaseIterable, Sendable {
    case stable, beta

    public var title: String { self == .stable ? L("稳定版") : L("Beta 版") }
    private var root: String { "https://downloads.marro.aidoki.com" + (self == .beta ? "/beta" : "") }
    var latestURL: URL { URL(string: root + "/latest.json")! }
    var historyURL: URL { URL(string: root + "/releases.json")! }
    public var downloadPage: URL {
        URL(string: self == .beta ? root + "/download" : "https://marro.aidoki.com/#download")!
    }
}

/// Both channels publish canonical three-part versions, including Beta releases.
public struct AppVersion: Comparable, Hashable, Sendable, Decodable {
    public let string: String
    private let numbers: [Int]

    public init?(_ string: String) {
        let numbers = string.split(separator: ".", omittingEmptySubsequences: false).compactMap { Int($0) }
        guard numbers.count == 3, numbers.allSatisfy({ $0 >= 0 }),
              numbers.map(String.init).joined(separator: ".") == string else { return nil }
        self.string = string
        self.numbers = numbers
    }

    public init(from decoder: Decoder) throws {
        guard let value = Self(try decoder.singleValueContainer().decode(String.self)) else { throw UpdateError.invalidFeed }
        self = value
    }

    public static func < (lhs: Self, rhs: Self) -> Bool { lhs.numbers.lexicographicallyPrecedes(rhs.numbers) }
}

public enum UpdateError: Error, LocalizedError {
    case unavailable, invalidFeed, changed, download, verification, incompatible, notWritable, install, restored

    public var errorDescription: String? {
        switch self {
        case .unavailable: return L("无法检查更新。请检查网络连接后重试。")
        case .invalidFeed: return L("无法确认发布信息。请稍后重试或前往官网下载。")
        case .changed: return L("发布信息已更改。请重新检查更新。")
        case .download: return L("下载未完成。请检查网络连接和可用磁盘空间后重试。")
        case .verification: return L("未能验证更新包，已停止安装。当前版本未更改。")
        case .incompatible: return L("这个版本与当前 Mac 不兼容。请到官网查看系统要求。")
        case .notWritable: return L("无法替换当前应用。请将 Marro 移到可写的「应用程序」文件夹后再试。")
        case .install: return L("无法安装更新。请稍后重试或从官网下载。")
        case .restored: return L("更新未完成，已重新打开原版本。")
        }
    }
}

public struct AppUpdate: Sendable {
    public struct Note: Decodable, Sendable {
        public let version: AppVersion
        public let notes: String
        public let publishedAt: String
    }

    struct Asset: Decodable, Equatable, Sendable {
        let platform: String?
        let filename: String
        let url: String
        let size: Int64
        let sha256: String
    }

    public let channel: UpdateChannel
    public let current: AppVersion
    public let latest: AppVersion
    public private(set) var releases: [Note]
    public private(set) var partialNotes = false
    let asset: Asset?
    public var available: Bool { latest > current }
    public var downloadSize: Int64? { asset?.size }

    static func parse(_ data: Data, channel: UpdateChannel, current: AppVersion) throws -> Self {
        struct Manifest: Decodable {
            let version: AppVersion
            let notes: String
            let publishedAt: String
            let downloadPage: String
            let historyUrl: String
            let platforms: [String]
            let assets: [Asset]
        }
        guard let manifest = try? JSONDecoder().decode(Manifest.self, from: data),
              manifest.downloadPage == channel.downloadPage.absoluteString,
              manifest.historyUrl == channel.historyURL.absoluteString,
              manifest.platforms.contains("darwin-arm64"), validDate(manifest.publishedAt) else {
            throw UpdateError.invalidFeed
        }
        let version = manifest.version
        let packages = manifest.assets.filter { $0.platform == "darwin-arm64" }
        if let package = packages.first {
            let name = "Marro-\(version.string)-arm64.dmg"
            guard packages.count == 1, package.filename == name,
                  package.url == "https://downloads.marro.aidoki.com/marro-client/v\(version.string)/\(name)",
                  (1...1_073_741_824).contains(package.size),
                  package.sha256.utf8.count == 64,
                  package.sha256.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }) else {
                throw UpdateError.invalidFeed
            }
        }
        let note = Note(version: version, notes: manifest.notes, publishedAt: manifest.publishedAt)
        return Self(channel: channel, current: current, latest: version, releases: [note], asset: packages.first)
    }

    private static func validDate(_ value: String) -> Bool {
        (try? Date.ISO8601FormatStyle(includingFractionalSeconds: value.contains(".")).parse(value)) != nil
    }

    mutating func includeHistory(_ data: Data?) {
        struct History: Decodable {
            let schemaVersion: Int
            let releases: [Note]
        }
        // Notes are informational. A missing or stale history never authorizes a different package.
        guard let data, let history = try? JSONDecoder().decode(History.self, from: data),
              history.schemaVersion == 1, history.releases.contains(where: { $0.version == latest }),
              Set(history.releases.map(\.version)).count == history.releases.count,
              history.releases.allSatisfy({ Self.validDate($0.publishedAt) }) else {
            partialNotes = true
            return
        }
        releases = history.releases.filter { $0.version > current && $0.version <= latest }
            .sorted { $0.version > $1.version }
    }
}

/// Only version metadata is fetched during a check. Never forward a redirect, a cookie or an account credential.
public final class UpdateFeed: Sendable {
    private let session: URLSession

    public init() {
        let config = URLSessionConfiguration.ephemeral
        config.urlCredentialStorage = nil
        config.httpCookieStorage = nil
        config.urlCache = nil
        config.timeoutIntervalForResource = 600
        session = URLSession(configuration: config)
    }

    init(session: URLSession) { self.session = session }

    deinit { session.finishTasksAndInvalidate() }

    public func check(channel: UpdateChannel, current: AppVersion) async throws -> AppUpdate {
        var update = try await latest(channel: channel, current: current)
        if update.available {
            let history = try? await metadata(channel.historyURL, limit: 1 << 20)
            try Task.checkCancellation()
            update.includeHistory(history)
        }
        return update
    }

    private func latest(channel: UpdateChannel, current: AppVersion) async throws -> AppUpdate {
        let data = try await metadata(channel.latestURL, limit: 256 << 10)
        return try AppUpdate.parse(data, channel: channel, current: current)
    }

    private func metadata(_ url: URL, limit: Int) async throws -> Data {
        let file = try await fetch(url, limit: Int64(limit), json: true, progress: nil)
        defer { try? FileManager.default.removeItem(at: file) }
        return try Data(contentsOf: file)
    }

    func download(_ update: AppUpdate, progress: @escaping @Sendable (Double) -> Void) async throws -> URL {
        guard update.available, let asset = update.asset, let url = URL(string: asset.url) else { throw UpdateError.invalidFeed }
        let fresh = try await latest(channel: update.channel, current: update.current)
        guard fresh.latest == update.latest, fresh.asset == asset else { throw UpdateError.changed }
        try Task.checkCancellation()
        return try await fetch(url, limit: asset.size, json: false, progress: progress)
    }

    private func fetch(_ url: URL, limit: Int64, json: Bool,
                       progress: (@Sendable (Double) -> Void)?) async throws -> URL {
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: json ? 15 : 60)
        request.setValue("Marro Update", forHTTPHeaderField: "User-Agent")
        request.setValue(json ? "application/json" : "application/x-apple-diskimage", forHTTPHeaderField: "Accept")
        let delegate = Transfer(limit: limit, progress: progress)
        do {
            let (file, response) = try await session.download(for: request, delegate: delegate)
            guard (response as? HTTPURLResponse)?.statusCode == 200, response.url == url,
                  let size = try? file.resourceValues(forKeys: [.fileSizeKey]).fileSize,
                  size > 0, json ? size <= limit : size == limit else {
                try? FileManager.default.removeItem(at: file)
                throw UpdateError.invalidFeed
            }
            return file
        } catch {
            try Task.checkCancellation()
            throw json ? UpdateError.unavailable : UpdateError.download
        }
    }

    private final class Transfer: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
        let limit: Int64
        let progress: (@Sendable (Double) -> Void)?
        // Assigned once, synchronously at task creation. The async download API owns
        // the file completion handler and doesn't send didWriteData to a task delegate.
        private var observation: NSKeyValueObservation?

        init(limit: Int64, progress: (@Sendable (Double) -> Void)?) {
            self.limit = limit
            self.progress = progress
        }

        func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
            completionHandler(nil)
        }

        func urlSession(_ session: URLSession, didCreateTask task: URLSessionTask) {
            observation = task.observe(\.countOfBytesReceived, options: [.new]) { [limit, progress] task, _ in
                let received = task.countOfBytesReceived
                guard task.countOfBytesExpectedToReceive <= limit, received <= limit else {
                    task.cancel()
                    return
                }
                progress?(Double(received) / Double(limit))
            }
        }
    }
}
