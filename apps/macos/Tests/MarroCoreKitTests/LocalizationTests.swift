import Foundation
import Testing
@testable import MarroCoreKit

@Test func languageOverrideIsAppSpecificAndRemovable() throws {
    let domain = "MarroLanguageTest." + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    func choice() -> AppLanguage { AppLanguage.current(in: defaults, domain: domain) }
    #expect(choice() == .system)
    defaults.set(["en-GB"], forKey: "AppleLanguages")
    #expect(choice() == .english)
    for language in [AppLanguage.simplifiedChinese, .english, .system] {
        language.save(to: defaults)
        #expect(choice() == language)
    }
    #expect(defaults.persistentDomain(forName: domain)?["AppleLanguages"] == nil)
}

@Test func englishCatalogCoversNativeStringsAndPreservesPlaceholders() throws {
    let mac = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()
    let url = mac.appending(path: "Localization/en.lproj/Localizable.strings")
    let dict = try PropertyListSerialization.propertyList(from: Data(contentsOf: url), format: nil)
    let entries = try #require(dict as? [String: String])
    for (key, value) in entries {
        #expect(!value.isEmpty)
        #expect(value.components(separatedBy: "%@").count == key.components(separatedBy: "%@").count)
        #expect(!value.replacingOccurrences(of: "%@", with: "").contains("%"))
    }
    let literal = try NSRegularExpression(pattern: #"\bL\("([^"\\]+)""#)
    for module in ["MarroApp", "MarroCoreKit"] {
        let dir = mac.appending(path: "Sources/" + module)
        for file in try FileManager.default.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil) where file.pathExtension == "swift" {
            let code = try String(contentsOf: file, encoding: .utf8) as NSString
            for match in literal.matches(in: code as String, range: NSRange(location: 0, length: code.length)) {
                let key = code.substring(with: match.range(at: 1))
                #expect(entries[key] != nil, "Missing English translation in \(file.lastPathComponent): \(key)")
            }
        }
    }
    #expect(entries["工作简报"] == "Briefings")
    #expect(entries["洞察"] == "Insights")
    #expect(entries["工具箱"] == "Toolbox")
    #expect(entries["每周"] == "Weekly")
    #expect(entries["5 小时"] == "5h")
}

@Test func englishBookCatalogRecognizesCopies() throws {
    let data = Data(#"[{"title":"Example","reference":1234,"basis":"sample","kind":"text","unit":"copies of"}]"#.utf8)
    let book = try #require(TokenAnalogy.catalog(from: data).first)
    #expect(book.title == "Example")
}

@Test func serviceFailuresKeepTechnicalDetailsOutOfMessages() {
    let failures: [UnixSocketError] = [
        .invalidPath, .socketCreateFailed(24), .connectFailed(61), .readFailed(54),
        .writeFailed(32), .invalidHTTPResponse, .httpStatus(500, "private response")
    ]
    for failure in failures {
        let text = failure.localizedDescription
        #expect(!text.isEmpty)
        for fragment in ["HTTP", "socket", "errno", "private response", "connect()", "read()", "write()"] {
            #expect(!text.contains(fragment))
        }
    }
    #expect(UnixSocketError.httpStatus(404, "").localizedDescription != UnixSocketError.httpStatus(500, "").localizedDescription)
}
