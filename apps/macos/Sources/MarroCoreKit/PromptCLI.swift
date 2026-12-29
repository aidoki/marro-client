import Foundation

public enum PromptCLI {
    public static let key = "toolbox.promptCommandTemplate"
    public static let placeholder = "{{PROMPT}}"
    public static let standard = "codex e -C /tmp --ephemeral -s read-only --skip-git-repo-check {{PROMPT}}"

    public enum TemplateError: LocalizedError {
        case missingCommand, placeholderCount, invalidCharacter, escapedPlaceholder

        public var errorDescription: String? {
            switch self {
            case .missingCommand: return L("请在 {{PROMPT}} 前填写 CLI 命令。")
            case .placeholderCount: return L("模板中需要且只能有一个 {{PROMPT}}。")
            case .invalidCharacter: return L("模板和正文不能包含空字符。")
            case .escapedPlaceholder: return L("请移除 {{PROMPT}} 前的转义反斜杠。")
            }
        }
    }

    /// The template belongs to the user. Only insert the prompt as a literal shell argument.
    public static func command(template: String, prompt: String) throws -> String {
        guard !template.utf8.contains(0), !prompt.utf8.contains(0) else { throw TemplateError.invalidCharacter }
        let source = template.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = source.components(separatedBy: placeholder)
        guard parts.count == 2 else { throw TemplateError.placeholderCount }
        var prefix = parts[0], suffix = parts[1]
        // Accept templates that already put quotes directly around the placeholder.
        if let quote = prefix.last, quote == "\"" || quote == "'", suffix.first == quote {
            prefix.removeLast()
            suffix.removeFirst()
        }
        guard !prefix.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { throw TemplateError.missingCommand }
        // Close and reopen a surrounding quoted argument, e.g. "Review: {{PROMPT}}".
        let boundary = try quoteBoundary(in: prefix)
        return prefix + boundary + quote(prompt) + boundary + suffix
    }

    private static func quoteBoundary(in prefix: String) throws -> String {
        var delimiter: Character?
        var chars = prefix.makeIterator()
        while let ch = chars.next() {
            if ch == "\\", delimiter != "'" {
                guard chars.next() != nil else { throw TemplateError.escapedPlaceholder }
            } else if ch == delimiter {
                delimiter = nil
            } else if delimiter == nil && (ch == "\"" || ch == "'") {
                delimiter = ch
            }
        }
        return delimiter.map(String.init) ?? ""
    }

    private static func quote(_ text: String) -> String {
        if text.rangeOfCharacter(from: CharacterSet(charactersIn: "\"\\$`!")) == nil {
            return "\"\(text)\""
        }
        return "'" + text.replacingOccurrences(of: "'", with: "'\"'\"'", options: .literal) + "'"
    }
}
