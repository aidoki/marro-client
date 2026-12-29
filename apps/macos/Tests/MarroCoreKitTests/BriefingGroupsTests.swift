import Foundation
import Testing
@testable import MarroCoreKit

struct BriefingGroupsTests {
    @Test func firstLaunchAndSavedGroupsMatchReportConfiguration() throws {
        let key = UUID().uuidString
        let defaults = UserDefaults(suiteName: key)!
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(key)
        defer {
            defaults.removePersistentDomain(forName: key)
            try? FileManager.default.removeItem(at: directory)
        }
        let file = directory.appendingPathComponent("brief-groups.json")
        func snapshot() throws -> BriefingGroups {
            try JSONDecoder().decode(BriefingGroups.self, from: Data(contentsOf: file))
        }
        try BriefingGroups.sync(defaults: defaults, directory: directory)
        let initial = try snapshot()
        #expect(initial.groups.map(\.name) == SmartGroup.presets.map(\.name))
        #expect(initial.groups == BriefingGroups.read(defaults))
        let oldFile = try FileHandle(forReadingFrom: file)
        defer { try? oldFile.close() }
        var custom = SmartGroup("项目巡检", rules: [.init(.request, "检查日志"), .init(.host, "remote")])
        custom.excluded.insert("remote:session1")
        custom.included.insert("remote:session2")
        custom.paused = true
        defaults.set(try JSONEncoder().encode([custom]), forKey: "sessionSmartGroups.v1")
        var visibility = SessionVisibility()
        visibility.enabled = false
        visibility.paths = [try #require(.init(host: "remote", path: "/hidden"))]
        visibility.save(defaults)
        try BriefingGroups.sync(defaults: defaults, directory: directory)
        let saved = try snapshot()
        #expect(saved.groups == [custom])
        #expect(saved.visibility == visibility)
        visibility.enabled = true
        visibility.minimum = 500
        try BriefingGroups.sync(visibility: visibility, defaults: defaults, directory: directory)
        #expect(try snapshot().visibility == visibility)
        #expect(try snapshot().groups == [custom])
        let original = try #require(try oldFile.readToEnd())
        let old = try JSONDecoder().decode(BriefingGroups.self, from: original)
        #expect(old.groups == initial.groups)
        let attrs = try FileManager.default.attributesOfItem(atPath: file.path)
        #expect(attrs[.posixPermissions] as? Int == 0o600)
        try BriefingGroups.sync(groups: [], defaults: defaults, directory: directory)
        try BriefingGroups.sync(defaults: defaults, directory: directory)
        #expect(try snapshot().groups.isEmpty)
        #expect(BriefingGroups.read(defaults).isEmpty)
        #expect(throws: (any Error).self) {
            try BriefingGroups.sync(groups: [custom], defaults: defaults, directory: file)
        }
        #expect(BriefingGroups.read(defaults).isEmpty)
        #expect(try snapshot().groups.isEmpty)
    }
}
