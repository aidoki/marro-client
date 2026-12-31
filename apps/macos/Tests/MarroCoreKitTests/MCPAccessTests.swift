import Foundation
import Testing
@testable import MarroCoreKit

@Test func mcpDefaultsScopeAndPersistence() throws {
    let domain = "MarroMCPTest." + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    var prefs = MCPPreferences.read(defaults)
    let disabled = Data("{\"enabled\":false}\n".utf8)
    #expect(prefs.grant(readings: [:]) == disabled)
    prefs.projects = ["/project"]
    prefs.providers = ["codex", "claude"]
    prefs.brief = true
    prefs.fullText = true
    prefs.enabled = true
    prefs.save(defaults)
    #expect(MCPPreferences.read(defaults) == prefs)
    var visibility = SessionVisibility()
    visibility.enabled = false
    visibility.paths = [try #require(.init(host: "local", path: "/blocked"))]
    let frame = prefs.grant(readings: ["zen": .init(observedAt: 999)], visibility: visibility)
    #expect(frame.last == 0x0a)
    let data = try #require(JSONSerialization.jsonObject(with: frame) as? [String: Any])
    #expect((data["projects"] as? [String]) == [])
    #expect(data["brief"] as? Bool == false)
    #expect(data["fullText"] as? Bool == false)
    let providers = try #require(data["providers"] as? [String: Any])
    #expect(Set(providers.keys) == ["codex", "claude"])
    let filter = try #require(data["visibility"] as? [String: Any])
    #expect(filter["minimum"] as? Int == 0)
    #expect((filter["paths"] as? [[String: String]])?.isEmpty == true)
    prefs.search = true
    let projectFrame = prefs.grant(readings: [:], visibility: visibility)
    let enabled = try #require(JSONSerialization.jsonObject(with: projectFrame) as? [String: Any])
    #expect(enabled["projects"] as? [String] == ["/project"])
    let scoped = try #require(enabled["visibility"] as? [String: Any])
    #expect((scoped["paths"] as? [[String: String]])?.first?["path"] == "/blocked")
    defaults.set(Data("broken visibility".utf8), forKey: SessionVisibility.key)
    let invalid = prefs.grant(readings: [:], defaults: defaults)
    let closed = try #require(JSONSerialization.jsonObject(with: invalid) as? [String: Any])
    #expect(closed["projects"] as? [String] == [])
    prefs.search = false
    #expect(!prefs.fullText && !prefs.brief)
    prefs.enabled = false
    #expect(prefs.grant(readings: ["codex": .init(observedAt: 999)]) == disabled)
    defaults.set(Data("malformed".utf8), forKey: MCPPreferences.key)
    #expect(!MCPPreferences.read(defaults).enabled)
}

@Test func mcpProjectsStayScopedToTheirRecordingHost() throws {
    typealias Directory = SessionVisibility.Directory
    let domain = "MarroMCPTest." + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    let legacy = #"{"enabled":true,"providers":[],"projects":["/repo"],"search":true,"fullText":true,"brief":true,"usage":true}"#
    defaults.set(Data(legacy.utf8), forKey: MCPPreferences.key)
    let local = try #require(Directory(host: "local", path: "/repo"))
    let remote = try #require(Directory(host: "studio", path: "/repo"))
    var prefs = MCPPreferences.read(defaults)
    #expect(prefs.enabled && prefs.search && prefs.fullText && prefs.brief && prefs.usage)
    #expect(prefs.scope.mode == .projects && prefs.scope.hosts.isEmpty)
    #expect(prefs.sharedProjects == [local])
    #expect(prefs.remoteProjectCount == 0)
    func listing(_ host: String, _ path: String, hidden: Bool = false) -> SessionListing {
        SessionListing(ID: host + path, Host: host, Agent: "codex", Title: "Test", Project: path, Branch: "",
                       Model: "", Outcome: "", Parent: "", Subagent: false, Hidden: hidden,
                       Started: 0, Updated: 1, Days: [], Context: nil, Turns: nil)
    }
    let choices = MCPPreferences.availableProjects(in: [
        listing("local", "/repo"), listing("studio", "/repo"), listing("studio", "/repo"),
        listing("lab", "/repo", hidden: true), listing("studio", "/other/../repo"), listing("", "/repo"),
        listing("studio", "relative"), listing("bad/host", "/repo")
    ])
    #expect(choices == [local, remote])
    prefs.sharedProjects.insert(remote)
    prefs.save(defaults)
    #expect(MCPPreferences.read(defaults) == prefs)
    #expect(prefs.projects == ["/repo"])
    #expect(prefs.remoteProjectCount == 1)
    var visibility = SessionVisibility()
    let allHosts = try #require(Directory(host: "", path: "/global"))
    visibility.paths = [remote, allHosts, try #require(Directory(host: "lab", path: "/other"))]
    struct Frame: Decodable {
        struct Filter: Decodable { let paths: [Directory] }
        let projects: [String]
        let remoteProjects: [Directory]
        let visibility: Filter
    }
    func frame(_ rules: SessionVisibility?) throws -> Frame {
        try JSONDecoder().decode(Frame.self, from: prefs.grant(readings: [:], visibility: rules))
    }
    let shared = try frame(visibility)
    #expect(shared.projects == ["/repo"])
    #expect(shared.remoteProjects == [remote])
    #expect(shared.visibility.paths == [remote, allHosts])
    #expect(try frame(nil).remoteProjects.isEmpty)
    prefs.sharedProjects.remove(local)
    #expect(try frame(visibility).projects.isEmpty)
    #expect(try frame(visibility).remoteProjects == [remote])
    prefs.search = false
    #expect(try frame(visibility).remoteProjects.isEmpty)
    prefs.search = true
    prefs.sharedProjects.remove(remote)
    #expect(prefs.sharedProjects.isEmpty)
    #expect(try frame(visibility).remoteProjects.isEmpty)
}

@Test func mcpScopeSwitchKeepsSelectionsButOnlyGrantsTheActiveMode() throws {
    typealias Directory = SessionVisibility.Directory
    struct Frame: Decodable {
        struct Filter: Decodable { let paths: [Directory] }
        let scope: MCPPreferences.Scope.Mode
        let hosts, projects: [String]
        let remoteProjects: [Directory]
        let visibility: Filter
    }
    let domain = "MarroMCPTest." + UUID().uuidString
    let defaults = try #require(UserDefaults(suiteName: domain))
    defer { defaults.removePersistentDomain(forName: domain) }
    var prefs = MCPPreferences()
    prefs.enabled = true
    prefs.search = true
    prefs.usage = true
    let local = try #require(Directory(host: "local", path: "/repo"))
    let remote = try #require(Directory(host: "studio", path: "/repo"))
    prefs.sharedProjects = [local, remote]
    let hidden = try #require(Directory(host: "lab", path: "/ignored"))
    let global = try #require(Directory(host: "", path: "/secret"))
    var visibility = SessionVisibility()
    visibility.paths = [hidden, global, remote]
    func frame(_ rules: SessionVisibility?) throws -> Frame {
        try JSONDecoder().decode(Frame.self, from: prefs.grant(readings: [:], visibility: rules))
    }
    let original = try frame(visibility)
    #expect(original.scope == .projects && original.hosts.isEmpty)
    prefs.scope.mode = .hosts
    let empty = try frame(visibility)
    #expect(empty.scope == .hosts && empty.hosts.isEmpty && empty.projects.isEmpty && empty.remoteProjects.isEmpty)
    prefs.scope.hosts = ["studio", "local"]
    let hosts = try frame(visibility)
    #expect(hosts.scope == .hosts && hosts.hosts == ["local", "studio"])
    #expect(hosts.projects.isEmpty && hosts.remoteProjects.isEmpty)
    #expect(hosts.visibility.paths == [global, remote])
    prefs.scope.mode = .all
    prefs.save(defaults)
    prefs = MCPPreferences.read(defaults)
    let all = try frame(visibility)
    #expect(all.scope == .all && all.hosts.isEmpty && all.projects.isEmpty && all.remoteProjects.isEmpty)
    #expect(all.visibility.paths == visibility.paths)
    let broken = try frame(nil)
    #expect(broken.scope == .projects && broken.hosts.isEmpty && broken.projects.isEmpty && broken.remoteProjects.isEmpty)
    prefs.scope.mode = .hosts
    #expect(try frame(visibility).hosts == hosts.hosts)
    prefs.scope.mode = .projects
    let restored = try frame(visibility)
    #expect(restored.projects == original.projects && restored.remoteProjects == original.remoteProjects)
    #expect(restored.hosts.isEmpty)
    prefs.search = false
    prefs.scope.mode = .hosts
    #expect(try frame(visibility).hosts == ["local"])
    prefs.usage = false
    prefs.scope.mode = .all
    let off = try frame(visibility)
    #expect(off.scope == .projects && off.projects.isEmpty && off.hosts.isEmpty)
}

@Test func mcpAgentPromptDescribesOneServerWithoutClientSpecificCommands() throws {
    let binary = "/Apps/Marro \"预览\" 100%/marro-core"
    for directory: String? in [nil, "", "/data/Work's \"MCP\"\narchive"] {
        let prompt = MCPClient.agentPrompt(executable: binary, dataDirectory: directory)
        let parts = prompt.components(separatedBy: "\n\n")
        try #require(parts.count == 3)
        let parameters = try #require(JSONSerialization.jsonObject(with: Data(parts[1].utf8)) as? [String: Any])
        #expect(parameters["name"] as? String == "marro")
        #expect(parameters["transport"] as? String == "stdio")
        #expect(parameters["command"] as? String == binary)
        #expect(parameters["args"] as? [String] == ["mcp"])
        if let directory, !directory.isEmpty {
            #expect(parameters["env"] as? [String: String] == ["MARRO_DATA_DIR": directory])
        } else {
            #expect(parameters["env"] == nil)
        }
        for tool in ["get_quota", "search_sessions", "get_session_brief", "get_usage"] {
            #expect(parts[2].contains(tool))
        }
        for specific in ["codex", "claude", "t3 code", "mcp add", "mcpServers"] {
            #expect(!prompt.localizedCaseInsensitiveContains(specific))
        }
    }
}

@Test func mcpCopyCommandsTreatPathsAsLiteralArguments() throws {
    let binary = "/Apps/Marro's Test $(echo oops)/marro-core"
    let directory = "/data/work 'MCP'"
    for client in [MCPClient.codex, .claude] {
        let command = client.configuration(executable: binary, dataDirectory: directory)
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/bin/sh")
        let pipe = Pipe()
        process.standardOutput = pipe
        process.arguments = ["-c", "set -- " + command + "\nprintf '%s\\n' \"$@\""]
        try process.run()
        process.waitUntilExit()
        let text = String(decoding: pipe.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        let args = text.split(separator: "\n").map(String.init)
        #expect(process.terminationStatus == 0)
        #expect(Array(args.suffix(5)) == ["--env", "MARRO_DATA_DIR=" + directory, "--", binary, "mcp"])
    }
    let json = MCPClient.json.configuration(executable: binary)
    let data = try #require(JSONSerialization.jsonObject(with: Data(json.utf8)) as? [String: [String: [String: Any]]])
    let server = try #require(data["mcpServers"]?["marro"])
    #expect(server["command"] as? String == binary)
    #expect(server["args"] as? [String] == ["mcp"])
    #expect(server["env"] == nil)
}

@Test @MainActor func mcpGrantsCrossParentPipeAndRevokeWhileRunning() async throws {
    guard let binary = ProcessInfo.processInfo.environment["MARRO_E2E_CORE_BIN"] else { return }
    let root = URL(fileURLWithPath: "/tmp/mcp-" + UUID().uuidString.prefix(8))
    let fm = FileManager.default
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: root) }
    // Run the actual manager and bundled command with a private home and fixture roots.
    let entry = root.appendingPathComponent("test-core")
    try fm.createSymbolicLink(at: root.appendingPathComponent("core"), withDestinationURL: URL(fileURLWithPath: binary))
    let script = """
    #!/bin/sh
    exec /usr/bin/env -i HOME="$3" PATH=/usr/bin:/bin MARRO_CLAUDE_HOME="$3/fake" "$3/core" "$@"
    """
    try script.write(to: entry, atomically: true, encoding: .utf8)
    try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: entry.path)
    try fm.createDirectory(at: root.appendingPathComponent("cache"), withIntermediateDirectories: false)
    try Data("{}".utf8).write(to: root.appendingPathComponent("cache/model-prices.json"))
    let manager = CoreProcessManager(binaryPath: entry.path, dataDir: root.path)
    let client = UnixSocketClient(socketPath: root.appendingPathComponent("run/core.sock").path)
    var prefs = MCPPreferences()
    prefs.enabled = true
    prefs.providers.insert("codex")
    prefs.search = true
    prefs.projects.insert("/repo/marro")
    var visibility = SessionVisibility()
    visibility.enabled = false
    let metric = try JSONDecoder().decode(MCPQuota.Metric.self, from: Data(
        #"{"label":"5h","value":0,"unit":"%","windowSeconds":18000}"#.utf8))
    let quota = MCPQuota(observedAt: Int64(Date().timeIntervalSince1970), metrics: [metric])
    func publish() {
        manager.updateMCPGrant(prefs.grant(readings: ["codex": quota], visibility: visibility))
    }
    func expectResponse(_ tool: String, _ status: Int, containing value: String = "", query: String = #"{"query":"hello"}"#) async throws {
        let deadline = Date().addingTimeInterval(6)
        let body = Data((tool == "search_sessions" ? query : "{}").utf8)
        while Date() < deadline {
            if let (code, response) = try? await client.requestRaw(method: "POST", path: "/v1/agent/" + tool, body: body),
               code == status, value.isEmpty || String(decoding: response, as: UTF8.self).contains(value) { return }
            try await Task.sleep(for: .milliseconds(100))
        }
        Issue.record("Expected \(tool) status \(status) and matching content")
    }
    publish()
    manager.start()
    defer { manager.stop() }
    try await expectResponse("get_quota", 200, containing: #""remaining":0"#)
    try await expectResponse("search_sessions", 200)
    try await expectResponse("get_usage", 403)
    let remote = try #require(SessionVisibility.Directory(host: "studio", path: "/repo/marro"))
    let query = #"{"query":"hello","host":"studio"}"#
    try await expectResponse("search_sessions", 404, query: query)
    prefs.sharedProjects.insert(remote)
    publish()
    try await expectResponse("search_sessions", 200, query: query)
    prefs.sharedProjects.remove(remote)
    publish()
    try await expectResponse("search_sessions", 404, query: query)
    prefs.providers.removeAll()
    prefs.usage = true
    publish()
    try await expectResponse("get_quota", 403)
    try await expectResponse("get_usage", 200)
    manager.stop()
    manager.start()
    try await expectResponse("get_usage", 200)
    try await expectResponse("get_quota", 403)
    prefs.enabled = false
    publish()
    try await expectResponse("search_sessions", 403)
    try await expectResponse("get_usage", 403)
}
