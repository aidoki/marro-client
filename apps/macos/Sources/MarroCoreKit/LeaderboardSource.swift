import Foundation

enum LeaderboardError: LocalizedError {
    case noModels, key, permission, rateLimit, incomplete, unavailable

    var errorDescription: String? {
        switch self {
        case .noModels: return L("这段时间没有记录到模型名称，未请求榜单。")
        case .key: return L("请检查你的 Artificial Analysis API 密钥。")
        case .permission: return L("当前密钥没有读取模型榜单的权限。")
        case .rateLimit: return L("榜单请求已达限额，请稍后再试。")
        case .incomplete: return L("榜单数据不完整或格式已变更，请稍后重试。")
        case .unavailable: return L("暂时无法获取榜单，请稍后重试。")
        }
    }
}

extension ModelBoard {
    /// Always fetch the same board regardless of the user's model names.
    public func load(models: [String], apiKey: String = "") async throws -> ModelRankings {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        let session = URLSession(configuration: configuration)
        defer { session.finishTasksAndInvalidate() }
        return try await load(models: models, apiKey: apiKey) { request in
            let (data, response) = try await session.data(for: request, delegate: NoRedirect())
            switch (response as? HTTPURLResponse)?.statusCode {
            case 200: return data
            case 401 where self == .intelligence: throw LeaderboardError.key
            case 403 where self == .intelligence: throw LeaderboardError.permission
            case 429: throw LeaderboardError.rateLimit
            case 500, 502, 503, 504: throw URLError(.badServerResponse)
            default: throw LeaderboardError.unavailable
            }
        }
    }

    private final class NoRedirect: NSObject, URLSessionTaskDelegate {
        // Never forward x-api-key to a redirect destination.
        func urlSession(_ session: URLSession, task: URLSessionTask,
                        willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest) async -> URLRequest? { nil }
    }

    typealias Fetch = @Sendable (URLRequest) async throws -> Data

    func load(models: [String], apiKey: String, fetch: Fetch) async throws -> ModelRankings {
        let names = Set(models.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) })
            .subtracting(["", "(unknown)", "unknown"]).sorted()
        guard !names.isEmpty else { throw LeaderboardError.noModels }
        do {
            let board: (entries: [ModelRankings.Entry], edition: String)
            switch self {
            case .intelligence: board = try await Self.analysis(apiKey, fetch: fetch)
            case .text: board = try await Self.arena("text_style_control", fetch: fetch)
            case .webDev: board = try await Self.arena("webdev", fetch: fetch)
            case .agent: board = try await Self.arena("agent", fetch: fetch)
            }
            try Task.checkCancellation()
            return ModelRankings(models: names, entries: board.entries, edition: board.edition)
        } catch is DecodingError {
            throw LeaderboardError.incomplete
        } catch is URLError {
            try Task.checkCancellation()
            throw LeaderboardError.unavailable
        }
    }

    private struct ArenaPage: Decodable {
        struct Row: Decodable {
            struct Record: Decodable {
                let category, model_name, leaderboard_publish_date: String
                let rank: Int
                let rating, score: Double?
            }
            let row_idx: Int
            let row: Record
        }
        let num_rows_total: Int
        let partial: Bool
        let rows: [Row]
    }

    private static func arena(_ config: String, fetch: Fetch) async throws -> ([ModelRankings.Entry], String) {
        let limit = 100
        @Sendable func read(_ offset: Int) async throws -> ArenaPage {
            try Task.checkCancellation()
            let url = URL(string: "https://datasets-server.huggingface.co/filter")!.appending(queryItems: [
                .init(name: "dataset", value: "lmarena-ai/leaderboard-dataset"),
                .init(name: "config", value: config),
                .init(name: "split", value: "latest"),
                .init(name: "where", value: "\"category\"='overall'"),
                .init(name: "offset", value: String(offset)),
                .init(name: "length", value: String(limit))
            ])
            let request = URLRequest(url: url, timeoutInterval: 25)
            let data: Data
            do {
                data = try await fetch(request)
            } catch let error as URLError where [.badServerResponse, .timedOut, .networkConnectionLost].contains(error.code) {
                // Retry only the affected public page, once. Never retry a key or rate-limit error.
                try Task.checkCancellation()
                data = try await fetch(request)
            }
            let page = try JSONDecoder().decode(ArenaPage.self, from: data)
            guard !page.partial, !page.rows.isEmpty, (1...5000).contains(page.num_rows_total)
            else { throw LeaderboardError.incomplete }
            return page
        }

        let first = try await read(0)
        guard let date = first.rows.first?.row.leaderboard_publish_date, !date.isEmpty
        else { throw LeaderboardError.incomplete }
        var entries = [ModelRankings.Entry]()
        func append(_ page: ArenaPage) throws {
            guard page.num_rows_total == first.num_rows_total else { throw LeaderboardError.incomplete }
            for row in page.rows {
                let record = row.row
                guard row.row_idx == entries.count, record.category == "overall", record.rank > 0,
                      !record.model_name.isEmpty, date == record.leaderboard_publish_date,
                      let score = config == "agent" ? record.score : record.rating
                else { throw LeaderboardError.incomplete }
                entries.append(.init(rank: record.rank, name: record.model_name, arenaScore: score))
            }
        }
        try append(first)
        // Read at most two pages at once and validate them in offset order.
        while entries.count < first.num_rows_total {
            let offset = entries.count
            async let next = read(offset)
            async let following = offset + limit < first.num_rows_total ? read(offset + limit) : nil
            try await append(next)
            if let page = try await following { try append(page) }
        }
        guard entries.count == first.num_rows_total else { throw LeaderboardError.incomplete }
        return (entries.sorted { $0.rank < $1.rank }, date)
    }

    private struct AnalysisPage: Decodable {
        struct Pagination: Decodable {
            let page, page_size, total_pages: Int
            let has_more: Bool
        }
        struct Model: Decodable {
            struct Evaluations: Decodable { let artificial_analysis_intelligence_index: Double? }
            let id, name, slug: String
            let evaluations: Evaluations
        }
        let intelligence_index_version: Double
        let pagination: Pagination
        let data: [Model]
    }

    private static func analysis(_ key: String, fetch: Fetch) async throws -> ([ModelRankings.Entry], String) {
        let key = key.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !key.isEmpty, key.utf8.allSatisfy({ (33...126).contains($0) }) else { throw LeaderboardError.key }
        var ids = Set<String>()
        var scores = [(model: AnalysisPage.Model, value: Double)]()
        var version: Double?
        var total: Int?
        var number = 1
        while true {
            try Task.checkCancellation()
            let url = URL(string: "https://artificialanalysis.ai/api/v2/language/models/free?page=\(number)")!
            var request = URLRequest(url: url, timeoutInterval: 25)
            request.setValue(key, forHTTPHeaderField: "x-api-key")
            let data = try await fetch(request)
            let page = try JSONDecoder().decode(AnalysisPage.self, from: data)
            let meta = page.pagination
            guard meta.page == number, (number...50).contains(meta.total_pages),
                  meta.has_more == (number < meta.total_pages), !page.data.isEmpty,
                  page.data.count <= meta.page_size, !meta.has_more || page.data.count == meta.page_size,
                  total == nil || total == meta.total_pages,
                  version == nil || version == page.intelligence_index_version
            else { throw LeaderboardError.incomplete }
            total = meta.total_pages
            version = page.intelligence_index_version
            for model in page.data {
                guard !model.name.isEmpty, ids.insert(model.id).inserted else { throw LeaderboardError.incomplete }
                if let score = model.evaluations.artificial_analysis_intelligence_index {
                    scores.append((model, score))
                }
            }
            number += 1
            if !meta.has_more { break }
        }
        guard let version, !scores.isEmpty else { throw LeaderboardError.incomplete }
        // The API supplies scores, not ranks. Rank the complete scored set before filtering.
        scores.sort { $0.value == $1.value ? $0.model.name < $1.model.name : $0.value > $1.value }
        var rank = 0
        let entries = scores.enumerated().map { index, item in
            if index == 0 || item.value != scores[index - 1].value { rank = index + 1 }
            return ModelRankings.Entry(rank: rank, name: item.model.name, slug: item.model.slug)
        }
        return (entries, "v\(version)")
    }
}
