# Install Marro

Use an Apple silicon Mac with macOS 15 or later. Open the [Marro disk image](https://marro.aidoki.com/?lang=en#download), drag Marro to Applications, eject the image and open Marro from Applications.

The first work schedule screen explains that macOS may ask to let Marro access session folders. Declining access can leave sessions and usage out of reports.

Choose **View Local Usage First** to open Usage with the defaults and leave the model off. Marro remembers that choice. You can also follow the three steps to choose work hours, menu bar appearance and a briefing tool. Revisit these options in **Settings → Work Schedule, Briefings & Menu Bar…**.

Press ⇧⌘M or click the magnifying glass in the workspace toolbar to search sessions. If the menu bar icon is hidden or the shortcut is unavailable, open Marro again from Applications in Finder to bring back the window.

To read sessions on other machines, add an [SSH source](../subsystems/native-ssh.md) in Settings.

## Update Marro

Choose **Check for Updates…** in the Marro menu or use the button next to the version in **Settings → General**. Review the release notes, save any edits and choose **Download and Install**. You can cancel during the download. After verification, Marro quits, replaces the app and restarts.

Marro checks the Stable channel daily by default. The menu, sidebar and settings show a new version when one is available. Marro waits for your approval before downloading the installer. In **Settings → General**, you can turn off automatic checks or switch to Beta. When you switch back to Stable, Marro waits for a newer version before offering an update.

**If the command is missing or Marro can’t replace the app**, quit Marro from its menu. [Download the latest disk image](https://marro.aidoki.com/?lang=en#download) and drag Marro to Applications to replace the previous copy. Releases 2.0.1 through 2.0.4 need this manual upgrade once.

[Sessions and usage](sessions.md) · [Build from source](../development.md)
