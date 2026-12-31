# Marro for macOS

[English](README.md) · **简体中文** · [marro.aidoki.com](https://marro.aidoki.com/)

Marro 是适用于 Apple 芯片 Mac 的菜单栏应用。查看 AI 编程工具的会话、用量和本机账户额度，按项目回顾工作，或把选中的统计导出为分享图。需要 macOS 15 或更高版本。

## 使用

[下载 macOS 版 Marro](https://marro.aidoki.com/?lang=zh#download)。打开磁盘映像，把 Marro 拖到「应用程序」后启动。

点菜单栏图标打开面板，或选择「分享…」。首次启动可设置工作时间和简报工具。无需配置模型即可浏览本机记录。

- [安装和首次启动](docs/guides/install.zh-CN.md)
- [会话、额度、简报、分享与存储管理](docs/guides/sessions.zh-CN.md)
- [通过 MCP 让本机 Agent 查额度、搜会话、读摘要和汇总用量](docs/guides/mcp.zh-CN.md)
- [使用 SSH 读取远端会话](docs/subsystems/native-ssh.md)

## 界面导览

以下截图均使用演示数据。

### 用量统计

选择「7 天」查看每日趋势，对比各个模型和项目的 Token 用量。图中用量最高的是 Atlas，19 次会话共消耗约 614 万个 Token。

![近 7 天的 Token 用量，包含每日趋势柱状图、模型分布和项目分布](docs/screenshots/usage-zh.png)

### 洞察

搜索「Atlas」，查看哪些工具调用最频繁，以及工具调用占估算 Token 总量的比例。点击热力图中的日期，即可筛选当天的记录。

![深色模式下的 Atlas 项目洞察，展示 Token 构成、工具调用次数和活动热力图](docs/screenshots/insights-zh.png)

### 简报

打开晨报，点击正文里的引用编号，查看对应的工作记录。还可以先按项目筛选，再把筛选后的内容复制为 Markdown。

![晨报中的项目筛选器，以及 Atlas、Harbor 和 Field Notes 三个项目的进展和引用编号](docs/screenshots/briefings-zh.png)

## 本地构建

准备 Xcode 或 Command Line Tools，以及 [项目指定的 Go 版本](mise.toml)。运行 `make app` 生成 `apps/macos/dist/Marro.app`，运行 `make dmg` 打包磁盘映像。运行 `make check` 验证 Go Core、Swift 和原生分享图片。详见[开发说明](docs/development.md)和[本地签名](docs/guides/macos-signing.zh-CN.md)。

## 使用许可

按照 [Marro 服务条款](https://marro.aidoki.com/terms?lang=zh)，个人和组织成员均可在个人或工作设备上免费使用官方客户端。AIDoki 保留其源码和美术素材的所有权利。详见[许可声明](LICENSE)和[第三方声明](apps/macos/Resources/THIRD_PARTY_NOTICES.txt)。
