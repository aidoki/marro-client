// Offline verification with synthetic data. Pass an optional output directory to keep samples.
import AppKit

@main
struct VerifyShareRendering {
    @MainActor static func main() async throws {
        let resources = URL(fileURLWithPath: CommandLine.arguments[1])
        let output = CommandLine.arguments[2]
        if !output.isEmpty { try FileManager.default.createDirectory(atPath: output, withIntermediateDirectories: true) }
        let renderer = try ShareRenderer(resources: resources)
        var data = ShareUsage(start: "2026-11-22", end: "2026-12-21", tokens: "688.82M", agent: "Codex",
                              sessions: "206", analogyTokens: 688820000, daily: (1...30).map { Int64($0 * 31 % 47) },
                              composition: [("输入", 200), ("缓存读取", 440), ("缓存写入", 61), ("输出", 50)],
                              insights: [ShareInsight(title: "用量最高的工具", detail: "Codex", agent: "codex"),
                                         ShareInsight(title: "最常用模型", detail: "GPT-5.4"),
                                         ShareInsight(title: "活跃天数", detail: "30 / 30")])
        let quotas = [
            ShareQuota(title: "Codex · 5 小时", value: "38%", reset: "12月25日 15:00 重置", percent: 38),
            ShareQuota(title: "Codex · 每周", value: "62%", reset: "12月27日 18:00 重置", percent: 62),
            ShareQuota(title: "Claude · 5 小时", value: "90%", reset: "12月25日 16:00 重置", percent: 90),
            ShareQuota(title: "Claude · 每周", value: "0%", percent: 0),
            ShareQuota(title: "OpenCode Zen · 账户余额", value: "$42.50"),
            ShareQuota(title: "DeepSeek · 账户余额", value: "¥75.00")
        ]
        func check(_ png: Data, _ name: String, _ w: Int, _ h: Int) throws {
            guard let bitmap = NSBitmapImageRep(data: png), bitmap.pixelsWide == w, bitmap.pixelsHigh == h,
                  bitmap.colorAt(x: 10, y: 10) != bitmap.colorAt(x: w - 10, y: h - 10) else {
                throw CocoaError(.fileReadCorruptFile)
            }
            if !output.isEmpty { try png.write(to: URL(fileURLWithPath: output).appendingPathComponent(name + ".png")) }
            print(name, w, h)
        }
        for format in renderer.choices.formats {
            for mode in ["usage", "quota", "both"] {
                let png = try await renderer.render(usage: mode == "quota" ? nil : data, quotas: mode == "usage" ? [] : quotas,
                    style: mode == "usage" ? "whale" : "classic", character: mode == "usage" ? "auto" : "claude",
                    analogy: 2, format: format.id)
                let heights = ["compact": [1374, 811, 1619], "inline": [714, 606, 1023]]
                let index = mode == "usage" ? 0 : mode == "quota" ? 1 : 2
                let expected = format.height ?? heights[format.id]![index]
                try check(png, mode + "-" + format.id, format.width, expected)
            }
        }
        let styles = renderer.choices.styles.map { ($0.id, "auto") }
        let characters = (renderer.choices.characters.map(\.id) + ["doubao-egg"]).map { ("office", $0) }
        for (style, character) in styles + characters {
            let png = try await renderer.render(usage: data, style: style, character: character, analogy: 2)
            try check(png, style + "-" + character, 1200, 1900)
        }
        data.daily = Array(repeating: 1, count: 7)
        data.hourly = ["2026-12-20": Array(repeating: 10, count: 24), "2026-12-21": (0..<24).map(Int64.init)]
        data.summary = "完成了分享图片的原生绘制，并检查了多种格式下的图表与额度排版。"
        let story = ShareActivity(usage: data)
        precondition(story?.hourRecord == true && story?.crossed == 22 && story?.peakIndex == 167)
        for days in [7, 1] {
            data.daily = Array(data.daily.suffix(days))
            let png = try await renderer.render(usage: data, quotas: quotas, style: "relaxed", character: "auto", analogy: 1, format: "square")
            try check(png, "hours-\(days)", 1200, 1200)
        }
        let english = try ShareRenderer(resources: resources, locale: "en-US")
        var history = ShareUsage(start: "2025-12-27", end: "2026-12-26", tokens: "44.55M", agent: "Codex",
                                 daily: (0..<180).map { Int64(($0 + 1) * 1220) },
                                 composition: [("Input", 12_000_000), ("Cache reads", 26_000_000),
                                               ("Cache writes", 3_000_000), ("Output", 3_552_693)])
        history.daily[3] = nil
        history.daily[4] = 0
        history.insights = [
            ShareInsight(title: "Last 180 days · Peak daily usage", detail: "2026-12-26 · 219.6K Token"),
            ShareInsight(title: "Last 180 days · Active days", detail: "178 days"),
            ShareInsight(title: "Top tool", detail: "Codex", agent: "codex")
        ]
        let full = try await english.render(usage: history, style: "classic", character: "none", analogy: 0)
        history.dailyRangeNote = "Last 180 days"
        let scoped = try await english.render(usage: history, style: "classic", character: "none", analogy: 0)
        precondition(full != scoped, "The trend must display its actual scope")
        try check(scoped, "history", 1200, 1900)
        history.daily[4] = nil
        let missing = try await english.render(usage: history, style: "classic", character: "none", analogy: 0)
        precondition(missing != scoped, "Zero usage must look different from missing data outside the heatmap")
        data.sessions = nil
        data.analogyTokens = nil
        data.showCharts = false
        data.insights = []
        for (format, height) in [("compact", 534), ("inline", 467)] {
            let card = try await english.render(usage: data, style: "classic", character: "none", analogy: 0, format: format)
            try check(card, "minimal-" + format, 1200, height)
        }
        let png = try await english.render(usage: data, quotas: Array(quotas.prefix(1)), style: "classic", character: "none", analogy: 0)
        try check(png, "minimal", 1200, 1900)
    }
}
