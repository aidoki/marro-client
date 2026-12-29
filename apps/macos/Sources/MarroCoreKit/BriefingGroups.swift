import Darwin
import Foundation

/// Core reads this private snapshot even when no workspace window is open.
public struct BriefingGroups: Codable {
    private static let key = "sessionSmartGroups.v1"
    public let groups: [SmartGroup]
    public let visibility: SessionVisibility

    public static func read(_ defaults: UserDefaults = .standard) -> [SmartGroup] {
        guard let data = defaults.data(forKey: key),
              let groups = try? JSONDecoder().decode([SmartGroup].self, from: data)
        else { return SmartGroup.presets }
        return groups
    }

    public static func sync(groups: [SmartGroup]? = nil, visibility: SessionVisibility? = nil,
                            defaults: UserDefaults = .standard,
                            directory: URL = URL(fileURLWithPath: UnixSocketClient.defaultDataDir())) throws {
        let snapshot = Self(groups: groups ?? read(defaults), visibility: visibility ?? .read(defaults))
        let encoder = JSONEncoder()
        let settings = try encoder.encode(snapshot.groups)
        let data = try encoder.encode(snapshot)
        let file = directory.appendingPathComponent("brief-groups.json")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
                                                attributes: [.posixPermissions: 0o700])
        // Rules can contain request prefixes. Keep the temporary file private from creation.
        let temporary = directory.appendingPathComponent(".brief-groups-\(UUID().uuidString)")
        let descriptor = Darwin.open(temporary.path, O_WRONLY | O_CREAT | O_EXCL, 0o600)
        guard descriptor >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
        defer { try? FileManager.default.removeItem(at: temporary) }
        let handle = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        try handle.write(contentsOf: data)
        try handle.close()
        guard Darwin.rename(temporary.path, file.path) == 0 else {
            throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
        }
        defaults.set(settings, forKey: key)
    }
}
