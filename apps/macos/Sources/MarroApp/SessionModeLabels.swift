import SwiftUI
import MarroCoreKit

struct SessionModeLabels: View {
    let speed: String?
    var persistent: Bool? = nil
    var multiplier: Double? = nil

    var body: some View {
        if speed == "fast" || speed == "ultrafast" {
            let title = speed == "fast" ? "Fast" : "Ultrafast"
            let factor = multiplier.map { " ×" + $0.formatted() } ?? ""
            badge(title + factor, symbol: "bolt.fill", color: .blue)
                .help(L("会话标签跟随最近一次用量。费用按每条记录的档位估算，优先采用服务商返回的金额。"))
        }
        if persistent == true {
            badge("Persistent", symbol: "infinity", color: .purple)
                .help(L("持续模式可能使用更多 Token，估算费用不另加倍率。"))
        }
    }

    private func badge(_ text: String, symbol: String, color: Color) -> some View {
        Label(text, systemImage: symbol)
            .labelStyle(.titleAndIcon)
            .font(.caption.weight(.medium))
            .foregroundStyle(color)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(color.opacity(0.1), in: Capsule())
            .fixedSize()
    }
}
