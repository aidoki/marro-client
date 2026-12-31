# macOS app updates

The [Marro menu and Settings → General](../guides/install.md#update-marro) share the same update check. The menu, sidebar and settings show the newest known version without opening a window in the background.

## Checks and privacy

[UpdateChecks](../../apps/macos/Sources/MarroCoreKit/UpdateChecks.swift) defaults to Stable and checks on launch if due, then every 24 hours while Marro runs. It saves the last successful check and version separately for each channel. A failed check keeps the previous reminder and schedules another attempt in an hour. Turning off automatic checks leaves manual checks available. Selecting a different channel immediately checks that channel. The installed marketing version must be strictly lower than the offered version, even when switching channels.

[UpdateFeed](../../apps/macos/Sources/MarroCoreKit/AppUpdate.swift) makes HTTPS requests to `downloads.marro.aidoki.com` with an ephemeral URL session. It sends no account credentials, device identifier, session data or installed version. The host sees ordinary network request information, including the IP address and requested channel. Marro rejects redirects. macOS may contact Apple when verifying signed software.

| Channel | Latest release | Release history |
| --- | --- | --- |
| Stable | `/latest.json` | `/releases.json` |
| Beta | `/beta/latest.json` | `/beta/releases.json` |

The latest manifest is limited to 256 KiB. Both channels use three numeric version components and the `darwin-arm64` platform. For a newer release, Marro loads up to 1 MiB of schema 1 history and displays the intervening notes as plain text. If this history is missing or invalid, it shows the latest manifest’s notes. History cannot select an installer.

## Release and installation requirements

1. The user chooses **Download and Install**. Marro fetches the manifest again and checks that the reviewed version, URL, size, name and SHA-256 still match. The sole macOS asset must be `/marro-client/v<version>/Marro-<version>-arm64.dmg` on the download host, at most 1 GiB.
2. [UpdateInstaller](../../apps/macos/Sources/MarroCoreKit/UpdateInstaller.swift) checks the byte count and SHA-256, then verifies the image’s Developer ID signature and notarization before mounting it read-only. The image signing identifier must be its filename without `.dmg`. Marro copies `Marro.app` to a private directory beside the installed app and ejects the image.
3. The app must support this Mac and match the release version. Marro verifies the app, Core and MarroKeys signatures and notarization with identifiers `com.aidoki.marro`, `com.aidoki.marro.core` and `com.aidoki.marro.keys`. All four signatures must match the pinned Marro Developer ID team. The pin is the SHA-256 of the UTF-8 team identifier without a trailing newline. Renewing a certificate in the same team keeps the pin valid. Changing teams requires a migration plan before distribution.
4. The signed app starts a [short-lived installer process](../../apps/macos/Sources/MarroCoreKit/UpdateRelaunch.swift). Once it accepts the prepared copy, Marro quits normally and stops Core. The installer checks the destination identity, swaps the two directories atomically, verifies the installed copy and asks Launch Services to reopen it. If verification or launch fails, or the new process exits within three seconds, it attempts to restore and reopen the original. An unexpected change to either directory stops rollback to avoid overwriting another copy.

Installation needs a writable local volume and permission to replace the app. Marro does not request administrator privileges. Users running from a mounted disk image, a managed folder or a release without the update command can [upgrade manually](../guides/install.md#update-marro). Rollback covers the app bundle only. Updates must keep stored data compatible with the preceding release.
