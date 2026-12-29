import AppKit
import MarroCoreKit

struct ShareQuota: Identifiable, Equatable, Sendable {
    let title: String
    let value: String
    var reset: String?
    var percent: Double?
    var id: String { title }
}

struct ShareInsight: Sendable {
    let title: String
    let detail: String
    var agent: String?
}

struct ShareUsage: Sendable {
    let start, end, tokens, agent: String
    var sessions: String?
    var analogyTokens: Int64?
    var daily: [Int64?]
    var dailyRangeNote: String? = nil
    var composition: [(String, Int64)]
    var hourly: [String: [Int64]]?
    var summary = ""
    var showCharts = true
    var insights: [ShareInsight] = []
}

struct ShareChoices: Decodable {
    struct Choice: Decodable, Identifiable {
        let id: String
        let label: String
        let art: String?
    }
    struct Format: Decodable, Identifiable {
        let id: String
        let label: String
        let width: Int
        let height: Int?
    }
    let formatLabel: String
    let formats: [Format]
    let styles: [Choice]
    let characters: [Choice]
}

struct ShareTheme: Decodable {
    let background, colors: [String]
    let ink, muted, accent, line, panel, font: String
}

// Adaptive formats size the bitmap from the visible sections before drawing.
struct ShareLayout {
    let width, height: Int
    let adaptive, wide, sideBySide: Bool
    let chartTop, detailTop, footerHeight: CGFloat

    init(_ format: ShareChoices.Format, usage: ShareUsage?, quotaCount: Int) {
        width = format.width
        wide = format.id == "landscape"
        sideBySide = format.id == "square" || format.id == "inline"
        adaptive = format.height == nil
        let charts = usage?.showCharts == true
        if let fixed = format.height {
            height = fixed
            chartTop = wide ? 88 : sideBySide ? 635 : 705
            detailTop = charts ? (wide ? 615 : sideBySide ? 810 : 1275) : (wide ? 95 : sideBySide ? 650 : 740)
            footerHeight = sideBySide || format.id == "portrait" ? 117 : 145
        } else {
            chartTop = usage == nil ? (sideBySide ? 246 : 325) : (sideBySide ? 383 : 450)
            detailTop = chartTop + (charts ? (sideBySide ? 161 : 564) : 0)
            footerHeight = 84
            let insights = usage?.insights.count ?? 0
            let rows = (quotaCount + 1) / 2
            let quotaHeight = rows * (sideBySide ? 92 : 134) + (rows > 0 && usage != nil ? 33 : 0)
            let insightHeight = insights == 0 ? 0 : (rows > 0 || sideBySide ? 86 : insights * 92)
            height = Int(detailTop + footerHeight) + quotaHeight + insightHeight
        }
    }
}

// Serialise bitmap work off the main actor. Only the finished PNG crosses back to SwiftUI.
actor ShareRenderer {
    nonisolated let choices: ShareChoices
    private let resources: URL
    private let themes: [String: ShareTheme]
    private let labels: [String: String]
    private let analogies: [TokenAnalogy]

    init(resources: URL, locale: String = "zh-CN") throws {
        self.resources = resources
        func load<T: Decodable>(_ file: String) throws -> T {
            try JSONDecoder().decode(T.self, from: Data(contentsOf: resources.appendingPathComponent(file + ".json")))
        }
        choices = try load("Share/choices-\(locale)")
        themes = try load("Share/themes")
        labels = try load("Share/labels-\(locale)")
        analogies = try load("token-analogies-\(locale)")
    }

    func render(usage: ShareUsage?, quotas: [ShareQuota] = [], style: String, character: String,
                analogy: Int, format: String = "original") throws -> Data {
        try Task.checkCancellation()
        guard let preset = choices.formats.first(where: { $0.id == format }),
              let theme = themes[style], usage != nil || !quotas.isEmpty, quotas.count <= 6 else { throw CocoaError(.fileWriteUnknown) }
        let size = ShareLayout(preset, usage: usage, quotaCount: quotas.count)
        guard let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size.width, pixelsHigh: size.height,
                    bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
                    bytesPerRow: 0, bitsPerPixel: 0),
              let graphics = NSGraphicsContext(bitmapImageRep: bitmap) else { throw CocoaError(.fileWriteUnknown) }
        let cg = graphics.cgContext
        cg.translateBy(x: 0, y: CGFloat(size.height))
        cg.scaleBy(x: 1, y: -1)
        NSGraphicsContext.saveGraphicsState()
        defer { NSGraphicsContext.restoreGraphicsState() }
        NSGraphicsContext.current = NSGraphicsContext(cgContext: cg, flipped: true)
        cg.interpolationQuality = .high
        let templateArt = choices.styles.first { $0.id == style }?.art
        let art = character == "auto" ? templateArt : (character == "none" ? nil : character)
        var comparison: String?
        if let tokens = usage?.analogyTokens {
            let pool = TokenAnalogy.candidates(from: analogies, tokens: tokens)
            if !pool.isEmpty { comparison = pool[analogy % pool.count].comparison(tokens: tokens) }
        }
        let canvas = ShareCanvas(cg: cg, theme: theme, labels: labels, resources: resources)
        try canvas.draw(size: size, usage: usage, quotas: quotas, style: style, art: art,
                        automatic: character == "auto", comparison: comparison)
        try Task.checkCancellation()
        guard let png = bitmap.representation(using: .png, properties: [:]) else { throw CocoaError(.fileWriteUnknown) }
        return png
    }
}

extension NSColor {
    convenience init(shareHex hex: String) {
        let n = UInt64(hex.dropFirst(), radix: 16) ?? 0
        let rgba = hex.count == 7 ? (n << 8) | 255 : n
        func channel(_ shift: Int) -> CGFloat { CGFloat((rgba >> shift) & 255) / 255 }
        self.init(srgbRed: channel(24), green: channel(16), blue: channel(8), alpha: channel(0))
    }
}

struct ShareCanvas {
    let cg: CGContext
    let theme: ShareTheme
    let labels: [String: String]
    let resources: URL

    func label(_ key: String) -> String { labels[key] ?? key }
    func section(_ x: CGFloat, _ y: CGFloat, _ scale: CGFloat, _ body: () throws -> Void) rethrows {
        cg.saveGState()
        defer { cg.restoreGState() }
        cg.translateBy(x: x, y: y)
        cg.scaleBy(x: scale, y: scale)
        try body()
    }

    func box(_ x: CGFloat, _ y: CGFloat, _ w: CGFloat, _ h: CGFloat, _ color: String,
             _ radius: CGFloat = 0, alpha: CGFloat = 1) {
        guard w > 0, h > 0 else { return }
        cg.setAlpha(alpha)
        cg.setFillColor(NSColor(shareHex: color).cgColor)
        let rect = CGRect(x: x, y: y, width: w, height: h)
        cg.addPath(CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil))
        cg.fillPath()
        cg.setAlpha(1)
    }

    func text(_ value: String, _ x: CGFloat, _ y: CGFloat, _ width: CGFloat, _ size: CGFloat,
              _ color: String, bold: Bool = false) {
        let weight: NSFont.Weight = bold ? .semibold : .regular
        let font: NSFont
        switch theme.font {
        case "monospace": font = .monospacedSystemFont(ofSize: size, weight: weight)
        case "Georgia": font = NSFont(name: bold ? "Georgia-Bold" : "Georgia", size: size) ?? .systemFont(ofSize: size, weight: weight)
        default: font = .systemFont(ofSize: size, weight: weight)
        }
        let line = NSAttributedString(string: value, attributes: [.font: font, .foregroundColor: NSColor(shareHex: color)])
        let scale = min(1, width / max(1, line.size().width))
        section(x, y + size * (1 - scale) / 2, scale) { line.draw(at: .zero) }
    }

    func mark(_ x: CGFloat, _ y: CGFloat, _ width: CGFloat) {
        section(x, y, width / 58) {
            cg.setLineCap(.round)
            cg.setLineJoin(.round)
            cg.setLineWidth(5)
            cg.setStrokeColor(NSColor(shareHex: theme.accent).cgColor)
            cg.addLines(between: [CGPoint(x: 2.5, y: 32), CGPoint(x: 2.5, y: 2.5), CGPoint(x: 16, y: 14.5),
                                  CGPoint(x: 29, y: 2.5), CGPoint(x: 42, y: 14.5), CGPoint(x: 55.5, y: 2.5), CGPoint(x: 55.5, y: 32)])
            cg.strokePath()
            box(26.5, 35, 5, 5, theme.accent, 2.5)
        }
    }

    func draw(size: ShareLayout, usage: ShareUsage?, quotas: [ShareQuota], style: String,
              art: String?, automatic: Bool, comparison: String?) throws {
        let w = CGFloat(size.width), h = CGFloat(size.height)
        let wide = size.wide, square = size.sideBySide
        let charts = usage?.showCharts == true
        let bounds = CGRect(x: 0, y: 0, width: w, height: h)
        NSGradient(colors: theme.background.map(NSColor.init(shareHex:)))?.draw(in: bounds, angle: 60)
        cg.setStrokeColor(NSColor(shareHex: theme.line).cgColor)
        cg.stroke(bounds.insetBy(dx: 32, dy: 32), width: 2)
        let copy = !automatic && ["whale", "openai", "claude"].contains(style) ? "classic" : style
        let headerScale: CGFloat = wide ? 0.79 : square ? 0.88 : 0.96
        let emptyDetails = quotas.isEmpty && (usage?.insights.isEmpty ?? true)
        let headerTop: CGFloat = !charts && !wide && emptyDetails ? (h - 640) / 2 : (wide ? 78 : 65)
        if size.adaptive {
            try compactHeader(usage, quotas, copy: copy, comparison: comparison, art: art,
                              automatic: automatic, sideBySide: square)
        } else {
            try section(wide ? 78 : (w - 1060 * headerScale) / 2, headerTop, headerScale) {
                mark(0, 0, 84)
                if let usage {
                    text(label("template.\(copy).headline"), 0, 93, 1020, 43, theme.ink, bold: true)
                    text("\(usage.start) — \(usage.end) · " + label("weekly.timezone"), 0, 157, 740, 25, theme.muted)
                    text(usage.tokens, -4, 215, 670, 120, theme.ink, bold: true)
                    text(label("weekly.tokens"), 0, 365, 670, 27, theme.accent)
                    let session = usage.sessions.map { $0 + " " + label("weekly.sessions") + " · " } ?? ""
                    text(session + usage.agent, 0, 430, 660, 28, theme.muted)
                    if let comparison {
                        text(comparison, 0, 500, 665, 32, theme.accent, bold: true)
                    }
                } else {
                    text(label("currentQuota"), 0, 235, 680, 82, theme.ink, bold: true)
                    if quotas.contains(where: { $0.percent != nil }) {
                        text(label("remainingQuota"), 0, 365, 675, 32, theme.accent)
                    }
                }
                try illustration(art, style: style, automatic: automatic, caption: usage != nil)
            }
        }
        if let usage, charts {
            if square {
                section(66, size.chartTop, 0.49) { trend(usage) }
                section(628, size.chartTop, 0.49) { breakdown(usage) }
            } else {
                let scale: CGFloat = wide ? 0.8 : 0.97
                section(wide ? 985 : 86, size.chartTop, scale) {
                    trend(usage)
                    section(0, 290, 1) { breakdown(usage) }
                }
            }
        }
        let top = size.detailTop
        let left: CGFloat = wide && !charts ? 980 : 78
        let bottom = h - size.footerHeight
        details(usage, quotas, in: CGRect(x: left, y: top, width: w - left - 78, height: bottom - top),
                inline: size.adaptive && square)
        if usage != nil && !size.adaptive { text(label("insight.basis"), 78, bottom + 9, w - 160, 18, theme.muted) }
        let footerY = h - (size.adaptive ? 67 : 73)
        mark(78, footerY, 37)
        text("/ " + (usage == nil ? "Marro" : label("template.\(copy).footer")), 132, footerY - 3, w - 230, 21, theme.accent, bold: true)
    }

    private func compactHeader(_ usage: ShareUsage?, _ quotas: [ShareQuota], copy: String, comparison: String?,
                               art: String?, automatic: Bool, sideBySide: Bool) throws {
        mark(78, 69, 60)
        if let usage {
            text(label("template.\(copy).headline"), 160, 61, 620, 38, theme.ink, bold: true)
            text("\(usage.start) — \(usage.end) · " + label("weekly.timezone"), 78, 122, 670, 23, theme.muted)
            let y: CGFloat = sideBySide ? 155 : 170
            text(usage.tokens, 74, y, 660, sideBySide ? 90 : 112, theme.ink, bold: true)
            let line = y + (sideBySide ? 110 : 140)
            let info = [label("weekly.tokens"), usage.sessions.map { $0 + " " + label("weekly.sessions") }, usage.agent]
            text(info.compactMap { $0 }.joined(separator: " · "), 78, line, 670, 26, theme.muted)
            if let comparison { text(comparison, 78, line + (sideBySide ? 45 : 57), 675, 30, theme.accent, bold: true) }
        } else {
            text(label("currentQuota"), 78, sideBySide ? 116 : 133, 690, sideBySide ? 52 : 70, theme.ink, bold: true)
            if quotas.contains(where: { $0.percent != nil }) {
                text(label("remainingQuota"), 78, sideBySide ? 184 : 228, 680, 25, theme.accent)
            }
        }
        let scale: CGFloat = usage == nil ? (sideBySide ? 0.43 : 0.62) : (sideBySide ? 0.67 : 0.8)
        try section(947 - 877 * scale, 55 - 172 * scale, scale) {
            try illustration(art, style: copy, automatic: automatic, caption: usage != nil)
        }
    }

    private func illustration(_ art: String?, style: String, automatic: Bool, caption: Bool) throws {
        guard let art else {
            if automatic { decorate(style) }
            return
        }
        guard let image = NSImage(contentsOf: resources.appendingPathComponent("Share/\(art).png")),
              image.isValid else { throw CocoaError(.fileReadCorruptFile) }
        let scale = 380 / max(image.size.width, image.size.height)
        let rect = CGRect(x: 877 - image.size.width * scale / 2, y: 362 - image.size.height * scale / 2,
                          width: image.size.width * scale, height: image.size.height * scale)
        image.draw(in: rect, from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
        if caption { text(label("character.\(art).caption"), 720, 580, 340, 22, theme.accent, bold: true) }
    }
}
