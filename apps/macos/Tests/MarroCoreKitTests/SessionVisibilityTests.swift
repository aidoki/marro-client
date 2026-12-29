import Foundation
import Testing
@testable import MarroCoreKit

@Test func sessionVisibilityDefaultsAndPathPersistence() throws {
    let name = "MarroFilterTest." + UUID().uuidString
    let store = try #require(UserDefaults(suiteName:name))
    defer { store.removePersistentDomain(forName:name) }
    var settings = SessionVisibility.read(store)
    #expect(settings.enabled && settings.minimum == 10_000 && settings.paths.isEmpty)
    #expect(SessionVisibility.Directory(host:"ssh",path:"~/test") == nil)
    #expect(SessionVisibility.Directory(host:"local",path:"relative") == nil)
    let rule = try #require(SessionVisibility.Directory(host:"ssh",path:" /项目/dir/../a+b#%&_// "))
    #expect(rule.path == "/项目/a+b#%&_")
    settings.enabled = false
    settings.minimum = 42
    settings.paths.append(rule)
    settings.save(store)
    #expect(SessionVisibility.read(store) == settings)
    let path = try settings.applying(to:"/v1/search?q=hello")
    let query = try #require(URLComponents(string:path)?.queryItems)
    #expect(query.first?.value == "hello")
    let json = try #require(query.last?.value)
    let applied = try JSONDecoder().decode(SessionVisibility.self,from:Data(json.utf8))
    #expect(applied.minimum == 0 && applied.paths == [rule])
    settings.paths = []
    #expect(try settings.applying(to:"/v1/sessions") == "/v1/sessions")
}
