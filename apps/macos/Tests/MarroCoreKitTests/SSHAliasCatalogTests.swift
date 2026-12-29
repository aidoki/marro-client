import Foundation
import Testing
@testable import MarroCoreKit

@Test func sshAliasCatalogReadsIncludesAndSkipsPatterns() throws {
    let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let ssh = home.appendingPathComponent(".ssh")
    let nested = ssh.appendingPathComponent("conf d")
    try FileManager.default.createDirectory(at: nested, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    try """
    Include "conf d/*.conf" ~/.ssh/extra
    hOST=Box second *.dev !test node? -flag # comment
    Include conditional
    Match exec "false"
      Include conditional
    Host *
      Include shared
    """.write(to: ssh.appendingPathComponent("config"), atomically: true, encoding: .utf8)
    try "Include config\nHost \"primary\" box".write(to: nested.appendingPathComponent("1.conf"), atomically: true, encoding: .utf8)
    for name in ["extra","conditional","shared"] {
        try "Host \(name)".write(to: ssh.appendingPathComponent(name), atomically: true, encoding: .utf8)
    }
    #expect(SSHAliasCatalog.read(home: home.path) == ["primary","box","extra","second","shared"])
}

@Test func sshAliasCatalogSkipsUnsafeSources() throws {
    let home = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let ssh = home.appendingPathComponent(".ssh")
    try FileManager.default.createDirectory(at: ssh, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: home) }
    let config = ssh.appendingPathComponent("config")
    try "Host untrusted".write(to: config, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o666], ofItemAtPath: config.path)
    #expect(SSHAliasCatalog.read(home: home.path).isEmpty)
    #expect(!SSHAliasCatalog.validAlias("-oProxyCommand=echo"))
}
