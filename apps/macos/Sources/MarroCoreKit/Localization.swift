import Foundation

public enum AppLanguage: String, CaseIterable {
    case system
    case simplifiedChinese = "zh-Hans"
    case english = "en"

    public static func current(in defaults: UserDefaults = .standard,
                               domain: String? = Bundle.main.bundleIdentifier) -> Self {
        // A normal defaults lookup also returns the global language list.
        guard let domain,
              let languages = defaults.persistentDomain(forName: domain)?["AppleLanguages"] as? [String],
              let language = languages.first else { return .system }
        return allCases.first { language == $0.rawValue || language.hasPrefix($0.rawValue + "-") } ?? .system
    }

    public func save(to defaults: UserDefaults = .standard) {
        if self == .system {
            defaults.removeObject(forKey: "AppleLanguages")
        } else {
            defaults.set([rawValue], forKey: "AppleLanguages")
        }
    }
}

/// Use the app language selected by macOS, independently of the user's region.
public enum MarroLanguage {
    public static let english = Bundle.main.localizations.contains("zh-Hans")
        && Bundle.main.preferredLocalizations.first == "en"

    public static let catalog = english ? "en-US" : "zh-CN"

    public static var coreEnvironment: [String: String] {
        var env = ProcessInfo.processInfo.environment
        env["MARRO_LANGUAGE"] = english ? "en" : "zh-Hans"
        return env
    }
}

/// All substitutions are strings. Only static catalog keys go through localization.
public func L(_ key: String, _ values: Any...) -> String {
    let localized = Bundle.main.localizedString(forKey: key, value: nil, table: nil)
    guard !values.isEmpty else { return localized }
    return String(format: localized, arguments: values.map { String(describing: $0) })
}
