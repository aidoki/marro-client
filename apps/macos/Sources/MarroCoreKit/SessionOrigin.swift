import Foundation

public enum SessionRole: String, CaseIterable, Codable, Sendable {
    case primary
    case spawned = "spawned-subagent"
    case other = "other-subagent"
    case unknown

    public var title: String {
        switch self {
        case .primary: L("主会话")
        case .spawned: L("派生子会话")
        case .other: L("其他子会话")
        case .unknown: L("类型未知")
        }
    }
}

public enum SessionTrigger: String, CaseIterable, Codable, Sendable {
    case user, forwarded, unknown, delegated, scheduled, system

    public static let background: Set<Self> = [.delegated, .scheduled, .system]
    public static let foreground = Set(allCases).subtracting(background)

    public var title: String {
        switch self {
        case .user: L("手动发起")
        case .forwarded: L("应用转发")
        case .unknown: L("来源未知")
        case .delegated: L("Agent 委派")
        case .scheduled: L("定时任务")
        case .system: L("系统辅助")
        }
    }
}

extension SessionListing {
    public var sessionRole: SessionRole {
        Role.flatMap(SessionRole.init(rawValue:)) ?? (Subagent ? .other : .unknown)
    }

    public var triggerSource: SessionTrigger {
        Trigger.flatMap(SessionTrigger.init(rawValue:)) ?? (Subagent ? .delegated : .unknown)
    }
}

// Shared by the project and session browsers, independent of usage and path rules.
public struct SessionOriginFilter: Equatable, Codable, Sendable {
    public var roles = Set(SessionRole.allCases)
    public var sources = SessionTrigger.foreground

    public init() {}

    public func matches(_ row: SessionListing) -> Bool {
        roles.contains(row.sessionRole) && sources.contains(row.triggerSource)
    }

    private static let key = "sessionOriginFilter.v1"

    public static func read(_ defaults: UserDefaults = .standard) -> Self {
        guard let data = defaults.data(forKey: key),
              let value = try? JSONDecoder().decode(Self.self, from: data),
              !value.roles.isEmpty, !value.sources.isEmpty else { return Self() }
        return value
    }

    public func save(_ defaults: UserDefaults = .standard) {
        defaults.set(try? JSONEncoder().encode(self), forKey: Self.key)
    }
}
