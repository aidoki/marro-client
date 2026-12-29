import AppKit

extension ShareCanvas {
    func details(_ usage: ShareUsage?, _ quotas: [ShareQuota], in rect: CGRect, inline: Bool) {
        let insights = usage?.insights ?? []
        let wide = rect.width > 1400
        let stacked = quotas.isEmpty && !wide && !inline
        let insightHeight = insights.isEmpty ? 0 : (quotas.isEmpty ? rect.height : min(125, rect.height * 0.29))
        var y = rect.minY
        if !quotas.isEmpty {
            let heading = usage == nil ? 0.0 : CGFloat(33)
            let note = quotas.contains { $0.percent != nil } ? " · " + label("remainingQuota") : ""
            y += heading
            let columns = quotas.count == 1 ? 1 : wide ? 3 : 2
            let rows = (quotas.count + columns - 1) / columns
            let step = (rect.width + 14) / CGFloat(columns)
            let height = min(340, (rect.maxY - y - insightHeight) / CGFloat(rows))
            let spare = rect.maxY - y - insightHeight - height * CGFloat(rows)
            y += max(0, spare * 0.35)
            if usage != nil { text(label("currentQuota") + note, rect.minX, y - heading, rect.width, 22, theme.ink, bold: true) }
            for (i, item) in quotas.enumerated() {
                let x = rect.minX + CGFloat(i % columns) * step
                let top = y + CGFloat(i / columns) * height
                quota(item, in: CGRect(x: x, y: top, width: step - 14, height: height - 7))
            }
            y += height * CGFloat(rows)
        }
        let count = CGFloat(max(1, insights.count))
        let w = stacked ? rect.width : (rect.width + 14) / count - 14
        let h = stacked ? min(165, insightHeight / count) : insightHeight
        for (i, item) in insights.enumerated() {
            let x = rect.minX + (stacked ? 0 : CGFloat(i) * (w + 14))
            let top = y + (stacked ? CGFloat(i) * h : 0)
            if quotas.isEmpty { box(x, top, w, h - 9, theme.panel, 14) }
            let icon = item.agent.flatMap { agent -> NSImage? in
                let file = ["codex":"codex", "claude":"claude", "agy":"antigravity", "opencode":"opencode", "dsh":"dsh"][agent]
                return file.flatMap { NSImage(contentsOf: resources.appendingPathComponent($0 + ".png")) }
            }
            let inset: CGFloat = quotas.isEmpty ? 24 : 0
            let room = w - 2 * inset - (icon == nil ? 0 : 52)
            if stacked && h < 95 {
                text(item.title, x + inset, top + h/2 - 18, 340, 22, theme.muted)
                text(item.detail, x + inset + 360, top + h/2 - 21, room - 360, 27, theme.accent, bold: true)
            } else {
                text(item.title, x + inset, top + h * 0.26 - 10, room, h < 80 ? 18 : 23, theme.muted)
                text(item.detail, x + inset, top + h * 0.63 - 14, room, h < 80 ? 23 : 31, theme.accent, bold: true)
            }
            icon?.draw(in: CGRect(x: x + w - inset - 42, y: top + h/2 - 23, width: 40, height: 40),
                       from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
        }
    }

    private func quota(_ item: ShareQuota, in r: CGRect) {
        let x = r.minX, y = r.minY, w = r.width, h = r.height
        box(x, y, w, h, theme.panel, min(14, h / 5))
        if h < 70 {
            text(item.title, x + 10, r.midY - 13, w * 0.45, 19, theme.ink, bold: true)
            text(item.value, x + w * 0.49, r.midY - 14, w * 0.15, 21, theme.accent, bold: true)
            if let reset = item.reset { text(reset, x + w * 0.66, r.midY - 12, w * 0.32, 17, theme.muted) }
        } else {
            let large = h >= 138
            text(item.title, x + 18, y + h * 0.12, large ? w - 36 : w * 0.6, large ? 29 : 23, theme.ink, bold: true)
            let size = large ? min(82, h * 0.31) : 26
            text(item.value, large ? x + 18 : x + w * 0.67, y + h * (large ? 0.36 : 0.1),
                 large ? w - 36 : w * 0.33 - 18, size, theme.accent, bold: true)
            if let reset = item.reset { text(reset, x + 18, r.maxY - 35, w - 36, 20, theme.muted) }
        }
        if let percent = item.percent {
            box(x, r.maxY - 4, w, 4, theme.line)
            box(x, r.maxY - 4, w * CGFloat(percent) / 100, 4, theme.accent)
        }
    }

    func decorate(_ style: String) {
        section(882, 355, 1) {
            func dot(_ x: CGFloat, _ y: CGFloat, _ r: CGFloat, _ color: String) {
                box(x-r, y-r, r*2, r*2, color, r)
            }
            cg.setStrokeColor(NSColor(shareHex: theme.accent).cgColor)
            cg.setLineWidth(4)
            switch style {
            case "bright":
                dot(0, 0, 130, theme.accent)
                dot(0, 0, 80, "#ff8877")
                cg.rotate(by: -0.3)
                box(-155, -20, 310, 40, "#fff35f", 20)
            case "office":
                cg.rotate(by: -0.12)
                box(-105, -90, 210, 180, theme.panel, 4)
                cg.stroke(CGRect(x: -93, y: -78, width: 186, height: 156))
                text("AI", -23, -52, 110, 34, theme.accent, bold: true)
                text("ON DUTY", -53, 0, 140, 24, theme.accent, bold: true)
            case "scifi":
                for r in [60, 95, 130] {
                    cg.addArc(center: .zero, radius: CGFloat(r), startAngle: -2.6, endAngle: 1.8, clockwise: false)
                    cg.strokePath()
                }
                box(-160, 0, 320, 3, theme.accent)
                box(0, -160, 3, 320, theme.accent)
            case "relaxed":
                cg.move(to: CGPoint(x: -80, y: 145))
                cg.addQuadCurve(to: CGPoint(x: 75, y: -110), control: CGPoint(x: -20, y: -10))
                cg.strokePath()
                for i in 0..<5 {
                    section(CGFloat(-42 + i * 20), CGFloat(70 - i * 32), 1) {
                        cg.rotate(by: i % 2 == 0 ? -0.7 : 0.6)
                        box(-38, -16, 76, 32, "#a9ba91", 16)
                    }
                }
            case "cute":
                for x: CGFloat in [-55, 55] { dot(x, -70, 37, "#bca5db") }
                dot(0, 0, 100, "#d7c5ed")
                for x: CGFloat in [-32, 32] { dot(x, -5, 8, theme.ink); dot(x * 1.75, 22, 16, "#f2a9c9") }
                cg.addArc(center: CGPoint(x: 0, y: 19), radius: 15, startAngle: 0, endAngle: .pi, clockwise: false)
                cg.strokePath()
            default: break
            }
        }
    }
}
