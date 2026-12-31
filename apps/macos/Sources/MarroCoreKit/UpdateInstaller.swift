import CryptoKit
import Darwin
import Foundation
import Security

/// A signed, verified update staged beside the installed application on its own volume.
public struct UpdateInstaller: Sendable {
    public enum Progress: Equatable, Sendable {
        case downloading(Double), verifying, installing
    }

    let target: URL
    let current: AppVersion
    let version: AppVersion
    let id: UUID
    let original: String
    var directory: URL { target.deletingLastPathComponent().appending(path: ".marro-update-" + id.uuidString) }
    var candidate: URL { directory.appending(path: "Marro.app") }

    init(target: URL, current: AppVersion, version: AppVersion, id: UUID = UUID()) throws {
        // Bundle and Launch Services may report /tmp and /private/tmp for the same directory.
        guard let original = Self.directoryID(target), let path = realpath(target.path, nil) else {
            throw UpdateError.changed
        }
        defer { free(path) }
        self.target = URL(fileURLWithPath: String(cString: path), isDirectory: true)
        self.current = current
        self.version = version
        self.id = id
        guard current < version, self.target.pathExtension == "app",
              Self.directoryID(self.target) == original,
              try Self.bundleVersion(at: self.target) == current else { throw UpdateError.changed }
        self.original = original
    }

    static func directoryID(_ url: URL) -> String? {
        var info = stat()
        guard lstat(url.path, &info) == 0, info.st_mode & S_IFMT == S_IFDIR else { return nil }
        return "\(info.st_dev):\(info.st_ino)"
    }

    private static func hasNoLinks(_ url: URL) -> Bool {
        let fd = open(url.path, O_EVTONLY | O_NOFOLLOW_ANY)
        guard fd >= 0 else { return false }
        close(fd)
        return true
    }

    static func bundleVersion(at url: URL) throws -> AppVersion {
        // Read from disk: Bundle caches Info.plist even after an application is replaced.
        guard let data = try? Data(contentsOf: url.appending(path: "Contents/Info.plist")),
              let info = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any],
              info["CFBundleIdentifier"] as? String == "com.aidoki.marro",
              info["CFBundleExecutable"] as? String == "Marro",
              let value = info["CFBundleShortVersionString"] as? String, let version = AppVersion(value),
              let minimum = info["LSMinimumSystemVersion"] as? String else { throw UpdateError.verification }
        let components = minimum.split(separator: ".", omittingEmptySubsequences: false).compactMap { Int($0) }
        guard (2...3).contains(components.count), components[0] > 0, components.allSatisfy({ $0 >= 0 }),
              components.map(String.init).joined(separator: ".") == minimum,
              ProcessInfo.processInfo.isOperatingSystemAtLeast(
            .init(majorVersion: components[0], minorVersion: components[1],
                  patchVersion: components.count == 3 ? components[2] : 0)) else { throw UpdateError.incompatible }
        return version
    }

    public static func prepare(_ update: AppUpdate, progress: @escaping @Sendable (Progress) -> Void) async throws -> Self {
        guard let asset = update.asset else { throw UpdateError.invalidFeed }
        let installer = try Self(target: Bundle.main.bundleURL, current: update.current, version: update.latest)
        let volume = try installer.target.resourceValues(forKeys: [.volumeIsReadOnlyKey, .volumeIsLocalKey])
        guard volume.volumeIsLocal == true, volume.volumeIsReadOnly == false,
              FileManager.default.isWritableFile(atPath: installer.target.deletingLastPathComponent().path)
        else { throw UpdateError.notWritable }
        progress(.downloading(0))
        let file = try await UpdateFeed().download(update) { progress(.downloading($0)) }
        defer { try? FileManager.default.removeItem(at: file) }
        try Task.checkCancellation()
        progress(.verifying)
        try installer.stage(file: file, asset: asset)
        return installer
    }

    func stage(file: URL, asset: AppUpdate.Asset) throws {
        let files = FileManager.default
        guard mkdir(directory.path, 0o700) == 0 else { throw UpdateError.notWritable }
        do {
            let image = directory.appending(path: asset.filename)
            try files.moveItem(at: file, to: image)
            try Self.verifyImage(image, asset: asset)
            try Task.checkCancellation()
            try copyFromImage(image)
            try files.removeItem(at: image)
            try Task.checkCancellation()
            try verifyCandidate(at: candidate)
            try Task.checkCancellation()
        } catch {
            discard()
            throw error
        }
    }

    public func discard() {
        try? FileManager.default.removeItem(at: directory)
    }

    private static func digest(_ data: Data) -> String {
        SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    static func verifyImage(_ image: URL, asset: AppUpdate.Asset) throws {
        let content = try Data(contentsOf: image, options: .mappedIfSafe)
        guard content.count == asset.size, digest(content) == asset.sha256 else { throw UpdateError.verification }
        try verifySignature(image, identifier: image.deletingPathExtension().lastPathComponent)
    }

    func verifyCandidate(at url: URL) throws {
        guard Self.directoryID(url) != nil, try Self.bundleVersion(at: url) == version else { throw UpdateError.verification }
        try Self.verifySignature(url, identifier: "com.aidoki.marro")
        try Self.verifySignature(url.appending(path: "Contents/MacOS/marro-core"), identifier: "com.aidoki.marro.core")
        try Self.verifySignature(url.appending(path: "Contents/XPCServices/MarroKeys.xpc"), identifier: "com.aidoki.marro.keys")
    }

    // Pin Marro's public Developer ID team across certificate renewals. A checksum
    // served alongside a download is not proof of who published the software.
    private static let publisher = "283f38e7a8c59dd5d69e71a1280c69e8cd0903845a0227999f1ee84fbbdd1450"
    static func verifySignature(_ url: URL, identifier: String) throws {
        let rule = "anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] " +
            "and certificate leaf[field.1.2.840.113635.100.6.1.13] and notarized"
        let flags = SecCSFlags(rawValue: kSecCSStrictValidate | kSecCSCheckAllArchitectures |
            kSecCSCheckNestedCode | kSecCSRestrictSymlinks | kSecCSAllowNetworkAccess)
        let attributes = [kSecCodeAttributeArchitecture: "arm64"] as CFDictionary
        var requirement: SecRequirement?
        var code: SecStaticCode?
        var info: CFDictionary?
        guard hasNoLinks(url),
              SecRequirementCreateWithString(rule as CFString, [], &requirement) == errSecSuccess, let requirement,
              SecStaticCodeCreateWithPathAndAttributes(url as CFURL, [], attributes, &code) == errSecSuccess, let code,
              SecStaticCodeCheckValidity(code, flags, requirement) == errSecSuccess,
              SecCodeCopySigningInformation(code, SecCSFlags(rawValue: kSecCSSigningInformation), &info) == errSecSuccess,
              let signing = info as? [String: Any], signing[kSecCodeInfoIdentifier as String] as? String == identifier,
              let team = signing[kSecCodeInfoTeamIdentifier as String] as? String,
              digest(Data(team.utf8)) == publisher else { throw UpdateError.verification }
    }

    private func copyFromImage(_ image: URL) throws {
        // Mount outside the staging tree so even a failed eject never triggers recursive removal of a volume.
        let scratch = FileManager.default.temporaryDirectory
            .appending(path: "marro-disk-" + id.uuidString)
        guard mkdir(scratch.path, 0o700) == 0 else { throw UpdateError.install }
        let mount = scratch.appending(path: "volume")
        defer { rmdir(mount.path); rmdir(scratch.path) }
        let attach, detach: [String]
        if #available(macOS 27, *) {
            attach = ["/usr/sbin/diskutil", "image", "attach", "--readOnly", "--nobrowse", "--mountPoint", mount.path, image.path]
            detach = ["/usr/sbin/diskutil", "eject", mount.path]
        } else {
            attach = ["/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount.path, image.path]
            detach = ["/usr/bin/hdiutil", "detach", mount.path]
        }
        do {
            try Self.run(attach)
            try Task.checkCancellation()
            let volume = try mount.resourceValues(forKeys: [.volumeIsReadOnlyKey, .isVolumeKey])
            let source = mount.appending(path: "Marro.app")
            guard volume.volumeIsReadOnly == true, volume.isVolume == true,
                  Self.directoryID(source) != nil else { throw UpdateError.verification }
            try FileManager.default.copyItem(at: source, to: candidate)
            try Self.run(detach)
        } catch {
            if (try? mount.resourceValues(forKeys: [.isVolumeKey]).isVolume) == true {
                try? Self.run(detach)
            }
            throw error
        }
    }

    private static func run(_ command: [String]) throws {
        let tool = Process()
        tool.executableURL = URL(fileURLWithPath: command[0])
        tool.arguments = Array(command.dropFirst())
        tool.standardInput = FileHandle.nullDevice
        tool.standardOutput = FileHandle.nullDevice
        tool.standardError = FileHandle.nullDevice
        let finished = DispatchSemaphore(value: 0)
        tool.terminationHandler = { _ in finished.signal() }
        try tool.run()
        guard finished.wait(timeout: .now() + 120) == .success, tool.terminationStatus == 0 else {
            if tool.isRunning { tool.terminate() }
            throw UpdateError.install
        }
    }
}
