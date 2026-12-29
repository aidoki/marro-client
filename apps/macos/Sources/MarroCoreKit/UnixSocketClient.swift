import Foundation
import Darwin

public enum UnixSocketError: Error, LocalizedError {
    case invalidPath
    case socketCreateFailed(Int32)
    case connectFailed(Int32)
    case writeFailed(Int32)
    case readFailed(Int32)
    case invalidHTTPResponse
    case httpStatus(Int, String)

    public var errorDescription: String? {
        switch self {
        case .invalidPath:
            return L("数据目录路径过长，请使用较短的路径。")
        case .socketCreateFailed, .connectFailed:
            return L("无法连接本地服务，请稍后重试。若仍无法连接，请重新打开 Marro。")
        case .readFailed(EAGAIN), .writeFailed(EAGAIN), .httpStatus(408, _), .httpStatus(504, _):
            return L("等待本地服务响应超时，请稍后重试。")
        case .readFailed, .writeFailed:
            return L("与本地服务的连接已中断，请重试。")
        case .invalidHTTPResponse:
            return L("无法读取本地服务返回的内容，请重试。")
        case .httpStatus(400, _), .httpStatus(422, _):
            return L("请检查输入的内容后重试。")
        case .httpStatus(404, _):
            return L("未找到所需内容，请刷新后重试。")
        case .httpStatus(409, _), .httpStatus(429, _), .httpStatus(503, _):
            return L("本地服务正忙，请稍后重试。")
        case .httpStatus:
            return L("本地服务未能完成操作，请稍后重试。")
        }
    }
}

/// Pure POSIX AF_UNIX HTTP/1.1 client for zero-firewall-prompt local communication with Go Core.
public final class UnixSocketClient: @unchecked Sendable {
    public let socketPath: String
    public let timeoutSeconds: Int

    public init(socketPath: String = UnixSocketClient.defaultSocketPath(), timeoutSeconds: Int = 5) {
        self.socketPath = socketPath
        self.timeoutSeconds = timeoutSeconds
    }

    public static func defaultDataDir() -> String {
        if let env = ProcessInfo.processInfo.environment["MARRO_DATA_DIR"], !env.isEmpty {
            return env
        }
        return (NSHomeDirectory() as NSString).appendingPathComponent(".marro")
    }

    public static func defaultSocketPath() -> String {
        (defaultDataDir() as NSString).appendingPathComponent("run/core.sock")
    }

    public static func defaultSnapshotPath() -> String {
        (defaultDataDir() as NSString).appendingPathComponent("cache/menubar-snapshot.json")
    }

    public func request(method: String, path: String, body: Data? = nil) async throws -> Data {
        let (status, data) = try await requestRaw(method: method, path: path, body: body)
        guard (200..<300).contains(status) else {
            let msg = String(data: data, encoding: .utf8) ?? ""
            throw UnixSocketError.httpStatus(status, msg)
        }
        return data
    }

    public func requestRaw(method: String, path: String, body: Data? = nil) async throws -> (Int, Data) {
        try await withCheckedThrowingContinuation { cont in
            DispatchQueue.global(qos: .userInitiated).async {
                do {
                    let res = try self.performSyncRaw(method: method, path: path, body: body)
                    cont.resume(returning: res)
                } catch {
                    cont.resume(throwing: error)
                }
            }
        }
    }

    public func get<T: Decodable>(_ type: T.Type, path: String) async throws -> T {
        let data = try await request(method: "GET", path: path)
        return try JSONDecoder().decode(T.self, from: data)
    }

    public func postJSON<Body: Encodable, Res: Decodable>(_ body: Body, to path: String, responseType: Res.Type) async throws -> Res {
        let encoded = try JSONEncoder().encode(body)
        let data = try await request(method: "POST", path: path, body: encoded)
        return try JSONDecoder().decode(Res.self, from: data)
    }

    public func postVoid<Body: Encodable>(_ body: Body, to path: String) async throws {
        let encoded = try JSONEncoder().encode(body)
        _ = try await request(method: "POST", path: path, body: encoded)
    }

    public func putJSON<Body: Encodable>(_ body: Body, to path: String) async throws {
        let encoded = try JSONEncoder().encode(body)
        _ = try await request(method: "PUT", path: path, body: encoded)
    }

    // MARK: - High-level Marro Core IPC API

    public func fetchSnapshot() async throws -> MenuBarSnapshot {
        try await get(MenuBarSnapshot.self, path: "/v1/snapshot")
    }

    public func shareSummary(report: UsageReport, visibility: SessionVisibility = .read()) async throws -> String {
        struct Request: Encodable {
            let end: String
            let days: Int
            let host, agent: String?
            var visibility: SessionVisibility
        }
        struct Response: Decodable { let summary: String }
        var request = Request(end: report.endDate, days: report.days, host: report.hostFilter,
                              agent: report.agentFilter, visibility: visibility)
        if !visibility.enabled { request.visibility.minimum = 0 }
        let client = UnixSocketClient(socketPath: socketPath, timeoutSeconds: 115)
        let response = try await client.postJSON(request, to: "/v1/usage/summary", responseType: Response.self)
        return response.summary
    }

    public func fetchUsage(days: Int = 30, host: String? = nil, agent: String? = nil,
                           share: Bool = false, allModels: Bool = false) async throws -> UsageReport {
        var parts = ["days=\(days)"]
        if let host, !host.isEmpty { parts.append("host=\(urlEncode(host))") }
        if let agent, !agent.isEmpty { parts.append("agent=\(urlEncode(agent))") }
        if share { parts.append("share=1") }
        if allModels { parts.append("models=all") }
        return try await get(UsageReport.self, path: "/v1/usage?\(parts.joined(separator: "&"))")
    }

    public func fetchTimeline(fromMs: Int64? = nil, toMs: Int64? = nil, host: String? = nil, visibility: SessionVisibility? = nil) async throws -> [TaskItem] {
        var parts: [String] = []
        if let fromMs { parts.append("from=\(fromMs)") }
        if let toMs { parts.append("to=\(toMs)") }
        if let host, !host.isEmpty { parts.append("host=\(urlEncode(host))") }
        let query = parts.isEmpty ? "" : "?" + parts.joined(separator: "&")
        let url = "/v1/timeline\(query)"
        let res = try await get(TimelineResponse.self, path: visibility?.applying(to: url) ?? url)
        return res.tasks ?? []
    }

    public func search(query: String, host: String? = nil, agent: String? = nil, limit: Int = 30) async throws -> [SearchHit] {
        var parts = ["q=\(urlEncode(query))", "limit=\(limit)"]
        if let host, !host.isEmpty { parts.append("host=\(urlEncode(host))") }
        if let agent, !agent.isEmpty { parts.append("agent=\(urlEncode(agent))") }
        let res = try await get(SearchResponse.self, path: "/v1/search?\(parts.joined(separator: "&"))")
        return res.hits ?? []
    }

    public func fetchSession(id: String) async throws -> SessionDetailResponse {
        try await get(SessionDetailResponse.self, path: "/v1/sessions/\(urlPathSegmentEncode(id))")
    }

    public func fetchHandoff(sessionID: String) async throws -> String {
        let res = try await get(HandoffResponse.self, path: "/v1/sessions/\(urlPathSegmentEncode(sessionID))/handoff")
        return res.markdown
    }

    public func fetchBriefing(id: String) async throws -> BriefingItem {
        try await get(BriefingItem.self, path: "/v1/briefings/\(urlPathSegmentEncode(id))")
    }

    public func fetchBriefings(kind: String? = nil, limit: Int = 20) async throws -> [BriefingItem] {
        var parts = ["limit=\(limit)"]
        if let kind, !kind.isEmpty { parts.append("kind=\(urlEncode(kind))") }
        let res = try await get(BriefingsResponse.self, path: "/v1/briefings?reports=1&\(parts.joined(separator: "&"))")
        return res.briefings ?? []
    }

    public func generateBriefing(kind: String, windowStart: Int64? = nil, windowEnd: Int64? = nil) async throws -> BriefingItem {
        struct Req: Encodable {
            let kind: String
            let window_start: Int64?
            let window_end: Int64?
        }
        return try await postJSON(
            Req(kind: kind, window_start: windowStart, window_end: windowEnd),
            to: "/v1/briefings/generate",
            responseType: BriefingItem.self
        )
    }

    public func sendPresence(event: String) async throws {
        struct Req: Encodable {
            let event: String
            let ts: Int64
        }
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        try await postVoid(Req(event: event, ts: nowMs), to: "/v1/presence")
    }

    @discardableResult
    public func notifyIngestPaths(_ paths: [String]) async throws -> IngestNotifyResponse {
        struct Req: Encodable { let paths: [String] }
        let encoded = try JSONEncoder().encode(Req(paths: paths))
        let (status, data) = try await requestRaw(method: "POST", path: "/v1/ingest/notify", body: encoded)
        if status == 200 || status == 207 || status == 422 {
            return try JSONDecoder().decode(IngestNotifyResponse.self, from: data)
        }
        let msg = String(data: data, encoding: .utf8) ?? ""
        throw UnixSocketError.httpStatus(status, msg)
    }

    public func activeLocalFiles() async throws -> [String] {
        try await get([String].self, path: "/v1/roots/active")
    }

    public func fetchEffectiveRoots() async throws -> [String] {
        let res = try await get(RootsResponse.self, path: "/v1/roots")
        return res.roots
    }

    public func syncNow(scope: String? = nil) async throws {
        let query = (scope.map { !$0.isEmpty ? "?scope=\(urlEncode($0))" : "" }) ?? ""
        _ = try await request(method: "POST", path: "/v1/sync/now\(query)", body: Data("{}".utf8))
    }

    public func syncHost(_ id: String) async throws {
        _ = try await request(method: "POST", path: "/v1/sync/now?host=\(urlEncode(id))")
    }

    public func fetchConfig() async throws -> DaemonConfig {
        try await get(DaemonConfig.self, path: "/v1/config")
    }

    public func saveConfig(_ config: DaemonConfig) async throws {
        try await putJSON(config, to: "/v1/config")
    }

    // MARK: - Low-level POSIX Socket HTTP/1.1

    public func performSync(method: String, path: String, body: Data? = nil) throws -> Data {
        let (status, data) = try performSyncRaw(method: method, path: path, body: body)
        guard (200..<300).contains(status) else {
            let msg = String(data: data, encoding: .utf8) ?? ""
            throw UnixSocketError.httpStatus(status, msg)
        }
        return data
    }

    public func performSyncRaw(method: String, path: String, body: Data? = nil) throws -> (Int, Data) {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        if fd < 0 {
            throw UnixSocketError.socketCreateFailed(errno)
        }
        defer { close(fd) }

        var tv = timeval(tv_sec: timeoutSeconds, tv_usec: 0)
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let pathBytes = socketPath.utf8CString
        let maxLen = MemoryLayout.size(ofValue: addr.sun_path)
        guard pathBytes.count <= maxLen else {
            throw UnixSocketError.invalidPath
        }
        withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
            ptr.withMemoryRebound(to: CChar.self, capacity: maxLen) { dst in
                for i in 0..<pathBytes.count {
                    dst[i] = pathBytes[i]
                }
            }
        }
        let addrLen = socklen_t(MemoryLayout<sockaddr_un>.size)
        let connRes = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                connect(fd, sa, addrLen)
            }
        }
        if connRes < 0 {
            throw UnixSocketError.connectFailed(errno)
        }

        let payload = body ?? Data()
        var header = "\(method) \(path) HTTP/1.1\r\nHost: unix\r\nConnection: close\r\n"
        if !payload.isEmpty {
            header += "Content-Type: application/json\r\nContent-Length: \(payload.count)\r\n"
        }
        header += "\r\n"

        var wire = Data(header.utf8)
        wire.append(payload)

        try wire.withUnsafeBytes { rawBuf in
            guard let base = rawBuf.baseAddress else { return }
            var sent = 0
            while sent < wire.count {
                let n = Darwin.write(fd, base.advanced(by: sent), wire.count - sent)
                if n <= 0 {
                    throw UnixSocketError.writeFailed(errno)
                }
                sent += n
            }
        }

        var response = Data()
        var buf = [UInt8](repeating: 0, count: 16_384)
        while true {
            let n = Darwin.read(fd, &buf, buf.count)
            if n > 0 {
                response.append(buf, count: n)
            } else if n == 0 {
                break
            } else {
                throw UnixSocketError.readFailed(errno)
            }
        }

        return try parseHTTPResponseRaw(response)
    }

    private func parseHTTPResponseRaw(_ raw: Data) throws -> (Int, Data) {
        let sep = Data("\r\n\r\n".utf8)
        guard let range = raw.range(of: sep) else {
            throw UnixSocketError.invalidHTTPResponse
        }
        let headerData = raw[..<range.lowerBound]
        let bodyData = Data(raw[range.upperBound...])
        guard let headerStr = String(data: headerData, encoding: .utf8) else {
            throw UnixSocketError.invalidHTTPResponse
        }
        let lines = headerStr.components(separatedBy: "\r\n")
        guard let statusLine = lines.first else {
            throw UnixSocketError.invalidHTTPResponse
        }
        let statusParts = statusLine.split(separator: " ")
        guard statusParts.count >= 2, let statusCode = Int(statusParts[1]) else {
            throw UnixSocketError.invalidHTTPResponse
        }

        let isChunked = lines.contains { $0.lowercased().hasPrefix("transfer-encoding:") && $0.lowercased().contains("chunked") }
        let decodedBody = isChunked ? decodeChunked(bodyData) : bodyData
        return (statusCode, decodedBody)
    }

    private func decodeChunked(_ data: Data) -> Data {
        var result = Data()
        var offset = data.startIndex
        let crlf = Data("\r\n".utf8)
        while offset < data.endIndex {
            guard let lineEnd = data.range(of: crlf, in: offset..<data.endIndex) else { break }
            let sizeStr = String(data: data[offset..<lineEnd.lowerBound], encoding: .utf8)?
                .split(separator: ";").first?
                .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            guard let chunkSize = Int(sizeStr, radix: 16), chunkSize > 0 else { break }
            let chunkStart = lineEnd.upperBound
            let chunkEnd = min(chunkStart + chunkSize, data.endIndex)
            result.append(data[chunkStart..<chunkEnd])
            offset = min(chunkEnd + 2, data.endIndex)
        }
        return result
    }

    private static let queryValueAllowed: CharacterSet = {
        var set = CharacterSet.alphanumerics
        set.insert(charactersIn: "-._~")
        return set
    }()

    private static let pathSegmentAllowed: CharacterSet = {
        var set = CharacterSet.alphanumerics
        set.insert(charactersIn: "-._~:")
        return set
    }()

    private func urlEncode(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: Self.queryValueAllowed) ?? s
    }

    private func urlPathSegmentEncode(_ s: String) -> String {
        s.addingPercentEncoding(withAllowedCharacters: Self.pathSegmentAllowed) ?? s
    }
}
