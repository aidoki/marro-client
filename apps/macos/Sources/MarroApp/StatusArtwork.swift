import AppKit
import MarroCoreKit

// An NSImage template lets the system status button handle tint, highlighting,
// menu tracking and screen scale in exactly the same way as an icon-only item.
enum StatusArtwork {
    static let icon = template(width: 18, height: 22) { drawIcon(unread: false) }
    static let unreadIcon = template(width: 18, height: 22) { drawIcon(unread: true) }

    private static func template(width: CGFloat, height: CGFloat, draw: @escaping () -> Void) -> NSImage {
        let image = NSImage(size: NSSize(width: width, height: height), flipped: true) { _ in
            draw()
            return true
        }
        image.isTemplate = true
        return image
    }

    private static func drawIcon(unread: Bool) {
        if unread {
            NSColor.black.setFill()
            NSBezierPath(ovalIn: NSRect(x: 15, y: 0.25, width: 3, height: 3)).fill()
        }
        NSGraphicsContext.saveGraphicsState()
        defer { NSGraphicsContext.restoreGraphicsState() }
        NSGraphicsContext.current?.cgContext.translateBy(x: 0, y: 3.5)
        let path = NSBezierPath()
        path.move(to: .init(x: 1.7, y: 11.8))
        path.line(to: .init(x: 1.7, y: 3.3))
        path.curve(to: .init(x: 3.3, y: 2.5), controlPoint1: .init(x: 1.7, y: 2.2), controlPoint2: .init(x: 2.5, y: 1.8))
        path.line(to: .init(x: 8.1, y: 6.45))
        path.curve(to: .init(x: 9.9, y: 6.45), controlPoint1: .init(x: 8.7, y: 6.95), controlPoint2: .init(x: 9.3, y: 6.95))
        path.line(to: .init(x: 14.7, y: 2.5))
        path.curve(to: .init(x: 16.3, y: 3.3), controlPoint1: .init(x: 15.5, y: 1.8), controlPoint2: .init(x: 16.3, y: 2.2))
        path.line(to: .init(x: 16.3, y: 11.8))
        path.lineCapStyle = .round
        path.lineJoinStyle = .round
        path.lineWidth = 2.45
        NSColor.black.set()
        path.stroke()
        for x in [5.25, 10.25] {
            NSBezierPath(ovalIn: NSRect(x: x, y: 11.3, width: 2.5, height: 2.5)).fill()
        }
    }

    // Reserve the column before the first snapshot. AppKit adds its own margins.
    static func width(for preferences: WorkPreferences) -> CGFloat {
        guard preferences.number else { return icon.size.width }
        let column: CGFloat = preferences.statusMetric == .cost ? 62 : (preferences.live ? 40 : 62)
        return (preferences.showIcon ? 22 : 0) + column
    }

    static func usage(value: String, width: CGFloat, icon: Bool, unread: Bool,
                      change: LiveIncrement.Display?) -> NSImage {
        columnImage(value: value, width: width, icon: icon, unread: unread,
                    caption: change?.text)
    }

    static func quota(provider: String, value: String, unread: Bool) -> NSImage {
        columnImage(value: value, width: 98, icon: true, unread: unread,
                    caption: provider)
    }

    private static func columnImage(value: String, width: CGFloat, icon: Bool, unread: Bool,
                                    caption: String?) -> NSImage {
        let leading: CGFloat = icon ? 22 : 0
        let column = width - leading
        let small = NSFont.monospacedDigitSystemFont(ofSize: 10, weight: .semibold)
        let main = stride(from: caption == nil ? 13 : 12, through: 10, by: -1).lazy
            .map { NSFont.monospacedDigitSystemFont(ofSize: CGFloat($0), weight: .medium) }
            .first { value.size(withAttributes: [.font: $0]).width <= column } ?? small
        let requiredWidth = max(value.size(withAttributes: [.font: main]).width,
                                caption?.size(withAttributes: [.font: small]).width ?? 0)
        let actual = max(column, ceil(requiredWidth))
        return template(width: leading + actual, height: 22) {
            if icon { drawIcon(unread: unread) }
            func label(_ text: String, font: NSFont, center: CGFloat) {
                let attrs: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: NSColor.black]
                let size = text.size(withAttributes: attrs)
                let origin = NSPoint(x: leading + (actual - size.width) / 2, y: center - size.height / 2)
                text.draw(at: origin, withAttributes: attrs)
            }
            label(value, font: main, center: caption == nil ? 11 : 16)
            if let caption {
                label(caption, font: small, center: 5)
            }
        }
    }
}
