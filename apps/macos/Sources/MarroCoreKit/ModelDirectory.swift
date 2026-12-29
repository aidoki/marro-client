import Foundation

/// One canonical models.dev entry. Offers stay separate because the two
/// homepage minima may come from different providers.
public struct DirectoryModel: Identifiable, Sendable {
    public struct Offer: Identifiable, Sendable {
        public let id, provider: String
        public let input, output, cacheRead, cacheWrite: Double?
    }
    public let id, name, description, updated, released: String
    public let context, outputLimit: Int?
    public let inputs, outputs, capabilities: [String]
    public let offers: [Offer]
    public let lowestInput, lowestOutput: Double?
    private let keywords: String

    public func matches(_ query: String) -> Bool {
        query.lowercased().split(whereSeparator: \.isWhitespace).allSatisfy { keywords.contains($0) }
    }

    private struct Limits: Decodable { let context, output: Int? }
    private struct Modalities: Decodable { let input, output: [String]? }
    private struct Rates: Decodable { let input, output, cacheRead, cacheWrite: Double? }
    private struct Entry: Decodable {
        let name, description, family, lastUpdated, releaseDate: String?
        let reasoning, toolCall, openWeights: Bool?
        let modalities: Modalities?
        let limit: Limits?
        let cost: Rates?
    }
    private struct Listing: Decodable {
        let canonicalModelId, status: String?
        let cost: Rates?
    }
    private struct Provider: Decodable {
        let name: String?
        let models: [String: Listing]
    }
    private struct Directory: Decodable {
        let models: [String: Entry]
        let providers: [String: Provider]
    }

    private static let labels = ["text":L("文本"), "image":L("图像"), "audio":L("音频"), "video":L("视频"), "pdf":"PDF"]
    private static let aliases = [
        "alibaba":"通义千问 阿里", "qwen":"通义千问 阿里", "zhipuai":"智谱", "moonshotai":"月之暗面",
        "google":"谷歌", "deepseek":"深度求索", "bytedance":"字节跳动 豆包", "minimax":"稀宇科技",
        "baidu":"百度 文心", "tencent":"腾讯 混元", "xiaomi":"小米"
    ]

    private init(id: String, entry: Entry, offers: [Offer]) {
        self.id = id
        name = entry.name ?? id
        description = entry.description ?? ""
        updated = entry.lastUpdated ?? ""
        released = entry.releaseDate ?? ""
        context = entry.limit?.context
        outputLimit = entry.limit?.output
        inputs = (entry.modalities?.input ?? []).map { Self.labels[$0] ?? $0 }
        outputs = (entry.modalities?.output ?? []).map { Self.labels[$0] ?? $0 }
        var tags: [String] = []
        if entry.reasoning == true { tags.append(L("推理")) }
        if entry.toolCall == true { tags.append(L("工具调用")) }
        if entry.openWeights == true { tags.append(L("开放权重")) }
        capabilities = tags
        self.offers = offers
        lowestInput = (offers.compactMap(\.input) + [entry.cost?.input].compactMap { $0 }).filter { $0 >= 0 }.min()
        lowestOutput = (offers.compactMap(\.output) + [entry.cost?.output].compactMap { $0 }).filter { $0 >= 0 }.min()
        let vendor = String(id.prefix(while: { $0 != "/" }))
        var search = [id, name, entry.family ?? "", Self.aliases[vendor] ?? ""]
        search += inputs + outputs + tags
        search += offers.map { $0.id + " " + $0.provider }
        keywords = search.joined(separator: " ").lowercased()
    }

    public static func parse(_ data: Data) throws -> [Self] {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let directory = try decoder.decode(Directory.self, from: data)
        guard !directory.models.isEmpty, !directory.providers.isEmpty else { throw CocoaError(.fileReadCorruptFile) }
        let canonical = Set(directory.models.keys.map { $0.lowercased() })
        var all: [String: [Offer]] = [:]
        for (vendor, provider) in directory.providers {
            for (model, row) in provider.models where row.status != "alpha" {
                let qualified = vendor + "/" + model
                let keys = [row.canonicalModelId ?? "", model, qualified].map { $0.lowercased() }
                guard let key = keys.first(where: canonical.contains), let rate = row.cost else { continue }
                func valid(_ v: Double?) -> Double? { v.flatMap { $0 >= 0 ? $0 : nil } }
                let offer = Offer(id: qualified, provider: provider.name ?? vendor, input: valid(rate.input),
                                  output: valid(rate.output), cacheRead: valid(rate.cacheRead), cacheWrite: valid(rate.cacheWrite))
                if offer.input != nil || offer.output != nil { all[key, default: []].append(offer) }
            }
        }
        return directory.models.map { id, entry in
            let key = id.lowercased()
            let offers = (all[key] ?? []).sorted { lhs, rhs in
                let owner = lhs.id.lowercased() == key
                if owner != (rhs.id.lowercased() == key) { return owner }
                return lhs.id < rhs.id
            }
            return Self(id: id, entry: entry, offers: offers)
        }.sorted {
            if $0.updated != $1.updated { return $0.updated > $1.updated }
            if $0.released != $1.released { return $0.released > $1.released }
            if $0.name != $1.name { return $0.name < $1.name }
            return $0.id < $1.id
        }
    }
}
