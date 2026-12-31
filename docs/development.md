# Develop Marro on macOS

The product targets Apple silicon and macOS 15+. The Swift package in [apps/macos](../apps/macos/Package.swift) owns the SwiftUI and AppKit interface. It launches the bundled Go [Core](../core/cmd/marro/main.go) and reads local data over a Unix socket. The [SSH reader](subsystems/native-ssh.md) can use an existing Core or read source files directly.

Install Xcode or Command Line Tools with Swift 6 and the Go version in [mise.toml](../mise.toml). Run commands from the repository root.

| Command | Result |
| --- | --- |
| `make app` | Build Core and Swift in release mode, copy bundled resources, sign and verify Marro.app |
| `make dmg` | Build the app and create a verified disk image in apps/macos/dist |
| `make verify` | Check the app version, signature, linked SDK, minimum macOS version and bundled rendering resources |
| `mise run app:build` | Build and verify the app and disk image |
| `make check` | Go vet and tests, Swift tests and offline PNG rendering |
| `make check-fast` | Go vet, Swift build and string catalog validation |

Use `make app verify` for visual checks. AppKit uses the linked SDK to select control styles and sizes. The packaged executable should record the active macOS SDK in `LC_BUILD_VERSION.sdk` and the deployment target in `minos`.

Set the marketing version in [VERSION](../VERSION). The bundle build number lives in [build-app.sh](../apps/macos/build-app.sh). Settings → General shows both values from the running app’s Info.plist. See [local signing](guides/macos-signing.zh-CN.md) for the optional Keychain service. Build tasks leave the installed application and user data untouched.

The [app updater](subsystems/app-updates.md) accepts signed and notarized release images from the Marro download service. A local verification build alone does not create a distributable update.

The native share renderer uses bundled JSON catalogs, PNG artwork and macOS fonts. [Verification](subsystems/usage-sharing.md) accepts synthetic input and needs no account access.
