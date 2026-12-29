import Darwin
import Foundation

/// Only discover literal aliases. OpenSSH resolves connection settings when syncing.
public struct SSHAliasCatalog {
    private let home: String
    private var visited = Set<String>()
    private var seen = Set<String>()
    private var aliases: [String] = []

    public static func read(home: String = NSHomeDirectory()) -> [String] {
        var catalog = Self(home: home)
        catalog.parse(home + "/.ssh/config", depth: 0)
        return catalog.aliases
    }

    public static func validAlias(_ alias: String) -> Bool {
        !alias.isEmpty && alias.utf8.count <= 255 && !alias.hasPrefix("-") &&
        alias.utf8.allSatisfy { (48...57).contains($0) || (65...90).contains($0) ||
            (97...122).contains($0) || $0 == 46 || $0 == 95 || $0 == 45 }
    }

    // Match the legacy target_registry limits and skip conditional includes.
    private mutating func parse(_ path: String, depth: Int) {
        guard depth <= 16, visited.count < 256, visited.insert(path).inserted else { return }
        let fd = open(path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
        guard fd >= 0 else { return }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? handle.close() }
        var info = stat()
        guard fstat(fd, &info) == 0, (info.st_mode & S_IFMT) == S_IFREG,
              info.st_uid == geteuid(), info.st_mode & 0o022 == 0, info.st_size <= 1_048_576,
              let data = try? handle.read(upToCount: 1_048_577), data.count <= 1_048_576,
              let text = String(data: data, encoding: .utf8) else { return }

        var universal = true
        for line in text.split(whereSeparator: \.isNewline) {
            let parts = Self.words(line)
            guard let key = parts.first?.lowercased(), parts.count > 1 else { continue }
            let values = parts.dropFirst()
            switch key {
            case "host":
                universal = values.count == 1 && values.first == "*"
                for alias in values where Self.validAlias(alias) && seen.insert(alias.lowercased()).inserted {
                    aliases.append(alias)
                }
            case "match":
                universal = values.count == 1 && values.first?.lowercased() == "all"
            case "include" where universal:
                for pattern in values {
                    let full = pattern.hasPrefix("~/") ? home + pattern.dropFirst() :
                        (pattern.hasPrefix("/") ? pattern : home + "/.ssh/" + pattern)
                    var paths = glob_t()
                    defer { globfree(&paths) }
                    guard glob(full, 0, nil, &paths) == 0 else { continue }
                    for i in 0..<min(paths.gl_pathc, 256) {
                        parse(String(cString: paths.gl_pathv[i]!), depth: depth + 1)
                    }
                }
            default: break
            }
        }
    }

    private static func words(_ line: Substring) -> [String] {
        var words: [String] = []
        var token = ""
        var quote: Character?
        var escaped = false
        for c in line {
            if escaped { token.append(c); escaped = false; continue }
            if c == "\\" { escaped = true; continue }
            if let delimiter = quote {
                if c == delimiter { quote = nil } else { token.append(c) }
            } else if c == "#" { break }
            else if c == "\"" || c == "'" { quote = c }
            else if c.isWhitespace || (c == "=" && words.count < 2) {
                if !token.isEmpty { words.append(token); token = "" }
            } else { token.append(c) }
        }
        guard quote == nil, !escaped else { return [] }
        if !token.isEmpty { words.append(token) }
        return words
    }
}
