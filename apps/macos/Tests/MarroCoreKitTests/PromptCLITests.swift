import Foundation
import Testing
@testable import MarroCoreKit

@Test func promptCommandUsesEditableTemplate() throws {
    let text = "解释一下帕累托最优"
    #expect(try PromptCLI.command(template: PromptCLI.standard, prompt: text) ==
            #"codex e -C /tmp --ephemeral -s read-only --skip-git-repo-check "解释一下帕累托最优""#)
    #expect(try PromptCLI.command(template: "pi -p  {{PROMPT}} --no-session\n", prompt: text) ==
            #"pi -p  "解释一下帕累托最优" --no-session"#)
    for invalid in ["", "{{PROMPT}}", "codex e", "run {{PROMPT}} {{PROMPT}}", "pi -p \0{{PROMPT}}", "pi \\{{PROMPT}}"] {
        #expect(throws: PromptCLI.TemplateError.self) { try PromptCLI.command(template: invalid, prompt: text) }
    }
}

@Test func promptCommandKeepsBodyLiteralInBothMacShells() throws {
    let prompts = [
        "第一行\n  第二行\n", "don't panic", #"双引号 "quoted" $HOME `echo no` $(echo no) ' \ ! ; {{PROMPT}}"#,
        "引号'单引号\n\"); echo test; #", "a\\b", "👋🏽中文"
    ]
    for shell in ["/bin/zsh", "/bin/bash"] {
        for token in ["{{PROMPT}}", "\"{{PROMPT}}\"", "'{{PROMPT}}'", "\"read {{PROMPT}} now\"", "'read {{PROMPT}} now'"] {
            for prompt in prompts {
                let command = try PromptCLI.command(template: "printf '<%s>' \(token)", prompt: prompt)
                let process = Process()
                process.executableURL = URL(fileURLWithPath: shell)
                process.arguments = ["-c", command]
                let output = Pipe()
                process.standardOutput = output
                try process.run()
                let data = output.fileHandleForReading.readDataToEndOfFile()
                process.waitUntilExit()
                #expect(process.terminationStatus == 0)
                let expected = token.contains("read ") ? "read \(prompt) now" : prompt
                #expect(String(decoding: data, as: UTF8.self) == "<\(expected)>")
            }
        }
    }
}
