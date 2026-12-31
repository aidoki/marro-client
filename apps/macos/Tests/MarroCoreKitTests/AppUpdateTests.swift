import CryptoKit
import Foundation
import Testing
@testable import MarroCoreKit

private let current = AppVersion("2.0.9")!
private let timestamp = "2026-12-30T18:00:00+08:00"
private let checksum = String(repeating: "a", count: 64)

private func manifest(_ channel: UpdateChannel = .stable, version: String = "2.0.12") -> String {
    let name = "Marro-\(version)-arm64.dmg"
    return """
        {"version":"\(version)","notes":"What's new","publishedAt":"\(timestamp)",
         "downloadPage":"\(channel.downloadPage.absoluteString)","historyUrl":"\(channel.historyURL.absoluteString)",
         "platforms":["darwin-arm64"],"assets":[
            {"platform":"darwin-arm64","filename":"\(name)","size":4,"sha256":"\(checksum)",
             "url":"https://downloads.marro.aidoki.com/marro-client/v\(version)/\(name)"},
            {"platform":null,"filename":"SHA256SUMS","size":9,"sha256":"\(checksum)","url":"unused"}]}
        """
}

private func history(_ versions: [String]) -> Data {
    let entries = versions.map { "{\"version\":\"\($0)\",\"publishedAt\":\"\(timestamp)\",\"notes\":\"Changes for \($0)\"}" }
    return Data("{\"schemaVersion\":1,\"releases\":[\(entries.joined(separator: ","))]}".utf8)
}

@Test func updateVersionsUseNumericComponentsAndNeverDowngrade() throws {
    #expect(current < AppVersion("2.0.10")!)
    #expect(AppVersion("2.9.99")! < AppVersion("2.10.0")!)
    #expect(AppVersion("10.0.0")! > current)
    for value in ["", "2", "2.0", "2.0.0.0", "2..0", "2.a.0.0", "2.00.3", "02.0.3", "2.0.0+1",
                  "2.1.0-beta", "-1.0.0", "2.0.0\n", "2.1.2/..", "999999999999999999999.0.0"] {
        #expect(AppVersion(value) == nil)
    }
    for version in ["2.0.8", "2.0.9"] {
        let result = try AppUpdate.parse(Data(manifest(version: version).utf8), channel: .stable, current: current)
        #expect(!result.available)
    }
}

@Test func updateManifestMatchesChannelPlatformAndExactArtifact() throws {
    let valid = manifest()
    let checked = try AppUpdate.parse(Data(valid.utf8), channel: .stable, current: current)
    #expect(checked.available)
    #expect(checked.downloadSize == 4)
    #expect(checked.latest.string == "2.0.12")
    #expect(checked.releases.first?.notes == "What's new")
    #expect(throws: UpdateError.invalidFeed) {
        try AppUpdate.parse(Data(valid.utf8), channel: .beta, current: current)
    }
    for (old, new) in [
        ("darwin-arm64", "darwin-x64"), ("2.0.12", "02.0.12"), (timestamp, "today"),
        ("marro-client/v2.0.12", "marro-client/v2.0.13"), ("Marro-2.0.12-arm64", "OtherApp-2.0.12-arm64"),
        ("https://downloads.", "http://downloads."), ("marro-client/", "other/../marro-client/"),
        ("arm64.dmg\"", "arm64.dmg?token=a\""), (checksum, checksum.uppercased()), (checksum, "1234"),
        ("\"size\":4", "\"size\":0"), ("\"size\":4", "\"size\":1073741825"),
        ("\"platform\":null,\"filename\":\"SHA256SUMS\"", "\"platform\":\"darwin-arm64\",\"filename\":\"another.dmg\"")
    ] {
        let invalid = Data(valid.replacingOccurrences(of: old, with: new).utf8)
        #expect(throws: UpdateError.invalidFeed) { try AppUpdate.parse(invalid, channel: .stable, current: current) }
    }
    let noPackage = Data(valid.replacingOccurrences(of: "\"platform\":\"darwin-arm64\"", with: "\"platform\":null").utf8)
    let manual = try AppUpdate.parse(noPackage, channel: .stable, current: current)
    #expect(manual.available && manual.downloadSize == nil)
}

@Test func updateHistoryIncludesOnlyInterveningReleasesAndFallsBackToLatest() throws {
    let update = try AppUpdate.parse(Data(manifest(.beta).utf8), channel: .beta, current: current)
    var full = update
    full.includeHistory(history(["2.0.8", "2.0.10", "2.0.12", "2.1.0", "2.0.9", "2.0.11"]))
    #expect(full.releases.map(\.version.string) == ["2.0.12", "2.0.11", "2.0.10"])
    #expect(!full.partialNotes)
    for missing in [nil, Data(), history(["2.0.10"]), history(["2.0.12", "2.0.12"]), history(["bad", "2.0.12"])] {
        var fallback = update
        fallback.includeHistory(missing)
        #expect(fallback.partialNotes)
        #expect(fallback.releases.map(\.notes) == ["What's new"])
        #expect(fallback.asset == update.asset)
    }
}

// Exercise Foundation's real download and cancellation paths without contacting a release server.
private final class FeedFixture: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}

    override func startLoading() {
        let url = request.url!
        let data: Data
        switch url {
        case UpdateChannel.stable.latestURL: data = Data(manifest().utf8)
        case UpdateChannel.beta.latestURL: data = Data(manifest(.beta, version: "2.0.15").utf8)
        case UpdateChannel.stable.historyURL: data = history(["2.0.12", "2.0.11", "2.0.9"])
        case UpdateChannel.beta.historyURL: data = history(["2.0.15", "2.0.12"])
        case URL(string: "https://downloads.marro.aidoki.com/marro-client/v2.0.12/Marro-2.0.12-arm64.dmg")!:
            data = Data("test".utf8)
        default:
            client?.urlProtocol(self, didFailWithError: URLError(.badURL))
            return
        }
        let response = HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1",
                                       headerFields: ["Content-Length": String(data.count)])!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: data)
        client?.urlProtocolDidFinishLoading(self)
    }

    static func feed(using handler: URLProtocol.Type = FeedFixture.self) -> UpdateFeed {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [handler]
        return UpdateFeed(session: URLSession(configuration: config))
    }
}

private final class FailedFeed: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}
    override func startLoading() {
        let response = HTTPURLResponse(url: request.url!, statusCode: 503, httpVersion: "HTTP/1.1", headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data(manifest().utf8))
        client?.urlProtocolDidFinishLoading(self)
    }
}

@MainActor @Test func updateFailedOrCancelledCheckPreservesLastSuccessfulReminder() async throws {
    let domain = "UpdateChecks-" + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    let last = Date(timeIntervalSince1970: 12345)
    defaults.set(last, forKey: "updates.last.stable")
    defaults.set("2.0.10", forKey: "updates.latest.stable")
    let checks = UpdateChecks(defaults: defaults, feed: FeedFixture.feed(using: FailedFeed.self), version: current.string)
    defer { checks.stop() }
    checks.check(automatically: true)
    checks.setAutomatic(false)
    #expect(!checks.checking && checks.failure == nil)
    checks.check()
    for _ in 0..<200 where checks.checking { try await Task.sleep(for: .milliseconds(10)) }
    #expect(checks.failure == .unavailable && checks.result == nil)
    #expect(checks.availableVersion == "2.0.10" && checks.lastChecked == last)
    #expect(defaults.object(forKey: "updates.last.stable") as? Date == last)
}

@Test func updateDownloadRechecksTheReviewedAssetAndRequiresANewerVersion() async throws {
    let feed = FeedFixture.feed()
    let good = try await feed.check(channel: .stable, current: current)
    #expect(good.releases.map(\.version.string) == ["2.0.12", "2.0.11"])
    let file = try await feed.download(good) { _ in }
    defer { try? FileManager.default.removeItem(at: file) }
    #expect(try Data(contentsOf: file) == Data("test".utf8))
    let modified = manifest().replacingOccurrences(of: checksum, with: String(repeating: "b", count: 64))
    for source in [manifest(version: "2.0.11"), modified] {
        let stale = try AppUpdate.parse(Data(source.utf8), channel: .stable, current: current)
        await #expect(throws: UpdateError.changed) { _ = try await feed.download(stale) { _ in } }
    }
    let older = try await feed.check(channel: .stable, current: AppVersion("2.0.15")!)
    await #expect(throws: UpdateError.invalidFeed) { _ = try await feed.download(older) { _ in } }
}

@MainActor @Test func updateChecksRespectPreferencesAndChannelChanges() async throws {
    let domain = "UpdateChecks-" + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    let checks = UpdateChecks(defaults: defaults, feed: FeedFixture.feed(), version: current.string)
    defer { checks.stop() }
    #expect(checks.automatic && checks.channel == .stable)
    let now = Date()
    #expect(UpdateChecks.delay(since: nil, now: now) == 0)
    #expect(UpdateChecks.delay(since: now, now: now) == 86_400)
    #expect(UpdateChecks.delay(since: now.addingTimeInterval(-86_399), now: now) == 1)
    #expect(UpdateChecks.delay(since: now.addingTimeInterval(-86_400), now: now) == 0)
    #expect(UpdateChecks.delay(since: now.addingTimeInterval(20), now: now) == 0)
    checks.schedule()
    for _ in 0..<200 where checks.result == nil { try await Task.sleep(for: .milliseconds(10)) }
    #expect(checks.availableVersion == "2.0.12")
    #expect(checks.lastChecked != nil)
    checks.setAutomatic(false)
    checks.check()
    checks.select(.beta)
    for _ in 0..<200 where checks.checking { try await Task.sleep(for: .milliseconds(10)) }
    #expect(checks.availableVersion == "2.0.15")
    #expect(checks.result?.channel == .beta)
    let nextLaunch = UpdateChecks(defaults: defaults, feed: FeedFixture.feed(), version: "2.0.13")
    defer { nextLaunch.stop() }
    #expect(nextLaunch.availableVersion == "2.0.15" && nextLaunch.channel == .beta)
    #expect(!nextLaunch.automatic)
    nextLaunch.select(.stable)
    #expect(nextLaunch.availableVersion == nil && nextLaunch.lastChecked != nil)
    for _ in 0..<200 where nextLaunch.checking { try await Task.sleep(for: .milliseconds(10)) }
    #expect(nextLaunch.result?.available == false)
    #expect(nextLaunch.availableVersion == nil)
    let fresh = UpdateChecks(defaults: defaults, feed: FeedFixture.feed(), version: "2.0.15")
    fresh.schedule()
    defer { fresh.stop() }
    await Task.yield()
    #expect(fresh.availableVersion == nil && !fresh.checking && fresh.result == nil)
}

private func writeBundle(_ url: URL, version: AppVersion, minimum: String = "15.0") throws {
    let contents = url.appending(path: "Contents")
    try FileManager.default.createDirectory(at: contents, withIntermediateDirectories: true)
    let info = ["CFBundleIdentifier": "com.aidoki.marro", "CFBundleExecutable": "Marro",
                "CFBundleShortVersionString": version.string, "LSMinimumSystemVersion": minimum]
    try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0)
        .write(to: contents.appending(path: "Info.plist"))
}

private func withInstallation(_ test: (UpdateInstaller) async throws -> Void) async throws {
    let root = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let target = root.appending(path: "Marro.app")
    try writeBundle(target, version: current)
    try await test(UpdateInstaller(target: target, current: current, version: AppVersion("2.0.12")!))
}

@Test func updateRejectsUnsignedImageEvenWithMatchingChecksumAndCleansUp() async throws {
    try await withInstallation { job in
        let content = Data("test".utf8)
        let file = job.target.deletingLastPathComponent().appending(path: "test.dmg")
        let hash = SHA256.hash(data: content).map { String(format: "%02x", $0) }.joined()
        for digest in [checksum, hash] {
            try content.write(to: file)
            let asset = AppUpdate.Asset(platform: "darwin-arm64", filename: "Marro-2.0.12-arm64.dmg",
                                        url: "", size: Int64(content.count), sha256: digest)
            #expect(throws: UpdateError.verification) { try job.stage(file: file, asset: asset) }
            #expect(!FileManager.default.fileExists(atPath: job.directory.path))
            #expect(UpdateInstaller.directoryID(job.target) == job.original)
        }
        try writeBundle(job.candidate, version: job.version)
        #expect(throws: UpdateError.verification) { try job.verifyCandidate(at: job.candidate) }
        for minimum in ["999.0", "15.x.0", "15..0", "15.-1", "14.0.0.1"] {
            try writeBundle(job.candidate, version: job.version, minimum: minimum)
            #expect(throws: UpdateError.incompatible) { try UpdateInstaller.bundleVersion(at: job.candidate) }
        }
        #expect(throws: UpdateError.changed) {
            try UpdateInstaller(target: job.target, current: current, version: current)
        }
        let link = job.directory.appending(path: "Link.app")
        try FileManager.default.createSymbolicLink(at: link, withDestinationURL: job.target)
        #expect(throws: UpdateError.changed) {
            try UpdateInstaller(target: link, current: current, version: job.version)
        }
    }
}

@Test func updateSwapsAtomicallyAndRestoresTheOriginalOnFailure() async throws {
    enum Scenario { case success, missing, failedVerification, failedLaunch }
    for scenario in [Scenario.success, .missing, .failedVerification, .failedLaunch] {
        try await withInstallation { job in
            if scenario != .missing { try writeBundle(job.candidate, version: job.version) }
            let replacement = UpdateInstaller.directoryID(job.candidate)
            var launches = [Bool]()
            do {
                // Use synthetic bundles to exercise the filesystem transaction separately from signing.
                try await job.replace(verify: { url in
                    #expect(try UpdateInstaller.bundleVersion(at: url) == job.version)
                    if url == job.target && scenario == .failedVerification { throw UpdateError.verification }
                }) { restored in
                    launches.append(restored)
                    #expect(UpdateInstaller.directoryID(job.target) == (restored ? job.original : replacement))
                    #expect(UpdateInstaller.directoryID(job.candidate) == (restored ? replacement : job.original))
                    return restored || scenario != .failedLaunch
                }
                #expect(scenario == .success)
            } catch UpdateError.restored {
                #expect(scenario != .success)
            }
            #expect(launches == (scenario == .success ? [false] : scenario == .failedLaunch ? [false, true] : [true]))
            #expect(try UpdateInstaller.bundleVersion(at: job.target) == (scenario == .success ? job.version : current))
            #expect(!FileManager.default.fileExists(atPath: job.directory.path))
        }
    }
}

@Test func updateNeverOverwritesAnInterveningReplacement() async throws {
    try await withInstallation { job in
        try writeBundle(job.candidate, version: job.version)
        let moved = job.directory.appending(path: "Moved.app")
        try FileManager.default.moveItem(at: job.target, to: moved)
        try writeBundle(job.target, version: current)
        let replacement = UpdateInstaller.directoryID(job.target)
        await #expect(throws: UpdateError.changed) {
            try await job.replace(verify: job.verifyCandidate) { _ in
                Issue.record("Unexpected launch")
                return false
            }
        }
        #expect(UpdateInstaller.directoryID(job.target) == replacement)
        #expect(UpdateInstaller.directoryID(moved) == job.original)
    }
}
