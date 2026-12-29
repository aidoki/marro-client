import Foundation

/// Shared with the share cards.
public struct TokenAnalogy: Decodable {
    public let title: String
    private let basis: String
    private let reference: Double
    private enum Kind: String, Decodable { case text, quantity }
    private let kind: Kind
    private let unit: String?

    public static func catalog(from data: Data) throws -> [Self] {
        try JSONDecoder().decode([Self].self, from: data)
    }

    public static func candidates(from catalog: [Self], tokens: Int64) -> [Self] {
        guard tokens > 0 else { return [] }
        let total = Double(tokens)
        let readable = catalog.filter { (0.1...100).contains(total / $0.reference) }
        if !readable.isEmpty { return readable }
        let nearest = catalog.min { abs(log10(total / $0.reference)) < abs(log10(total / $1.reference)) }
        return nearest.map { [$0] } ?? []
    }

    public var isQuantity: Bool { kind == .quantity }

    public var detail: String {
        if isQuantity {
            return L("数量参考基准：%@。%@ 只比较数目，不代表文本量。", reference.formatted(), basis)
        }
        return L("参考基准：%@ Token。%@ 不同版本和模型的分词会有差异，仅作文本量类比。", reference.formatted(), basis)
    }

    public func comparison(tokens: Int64) -> String {
        let ratio = Double(tokens) / reference
        let format = FloatingPointFormatStyle<Double>.number.precision(.fractionLength(0...1))
        let amount = ratio < 0.1 ? L("不足 0.1") : ratio.formatted(ratio >= 10_000 ? format.notation(.compactName) : format)
        if isQuantity {
            return L("Token 数量约为%@的 %@ 倍", title, amount)
        }
        return L("消耗的 Token 约相当于 %@ %@《%@》", amount, unit ?? "", title)
    }
}
