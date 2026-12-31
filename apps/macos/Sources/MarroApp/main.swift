import AppKit
import MarroCoreKit

MainActor.assumeIsolated {
    if CommandLine.arguments.dropFirst().first == UpdateInstaller.handoffArgument {
        UpdateInstaller.finishAndExit()
    }
    let app = NSApplication.shared
    let delegate = AppDelegate()
    app.delegate = delegate
    app.run()
}
