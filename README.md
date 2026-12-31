# Marro for macOS

**English** · [简体中文](README.zh-CN.md) · [marro.aidoki.com](https://marro.aidoki.com/)

Marro is a menu bar app for Apple silicon Macs running macOS 15 or later. Browse AI coding sessions, inspect token usage and local account quotas, review work by project and export selected statistics as PNG cards.

## Get started

[Download Marro for macOS](https://marro.aidoki.com/?lang=en#download). Open the disk image, drag Marro into Applications and launch it.

Click the menu bar icon to open a panel or choose Share. On first launch, you can set your work hours and choose a tool for briefings. You can browse local sessions without configuring a model.

- [Installation](docs/guides/install.md)
- [Sessions, quotas, briefings, sharing and storage](docs/guides/sessions.md)
- [Connect a local agent to query quotas, sessions, briefs and usage over MCP](docs/guides/mcp.md)
- [Remote session collection over SSH](docs/subsystems/native-ssh.md)

## A quick tour

These screenshots use sample data from five projects.

### Usage

Select **7d** to compare daily token counts and see which models and projects used the most tokens. Here, Atlas leads with 6.14 million tokens across 19 sessions.

![Seven days of token usage with a daily bar chart and rankings by model and project](docs/screenshots/usage-en.png)

### Insights

Search for **Atlas** to see which tools ran most often and what share of the estimated token count came from tool calls. Select a day on the heatmap to narrow the results.

![Insights in dark mode showing the token breakdown, tool calls and activity heatmap for Atlas](docs/screenshots/insights-en.png)

### Briefings

Open the morning briefing and click a numbered reference to check the record behind an update. Filter by project before copying the briefing as Markdown.

![A morning briefing with project filters and numbered references for Atlas, Harbor and Field Notes](docs/screenshots/briefings-en.png)

## Build

Install Xcode or Command Line Tools and the [pinned Go toolchain](mise.toml). Run `make app` for `apps/macos/dist/Marro.app`, `make dmg` for a disk image, or `make check` for the Go, Swift and share rendering tests. See [development](docs/development.md) and [documentation](docs/README.md).

## License

You can use the official Marro Client app for free on personal and work devices under the [Marro Terms of Service](https://marro.aidoki.com/terms?lang=en). AIDoki reserves all rights to its source code and artwork. See the [license notice](LICENSE) and [third-party notices](apps/macos/Resources/THIRD_PARTY_NOTICES.txt).
