# 原生 macOS 应用的本地签名

运行 `bash apps/macos/build-app.sh` 构建原生菜单栏应用。脚本先签名内置的 `marro-core`，再签名 `Marro.app`，最后对应用包和证书身份做校验。

## 指定证书

在已解锁的钥匙串中准备具有代码签名用途的证书与对应私钥。用 `security find-identity -p codesigning` 查看证书指纹。自签名证书可用于本地测试。请保留同一把签名私钥，不要将它提交到项目。

- 单次构建可设置 `MARRO_SIGNING_IDENTITY`，值为证书的 40 位十六进制 SHA-1 指纹。
- 持久配置可将同一指纹单独写入 `~/Library/Application Support/Marro/Signing/identity`。环境变量优先。
- 使用本地配置时，若同目录有可执行文件 `sign`，脚本会将应用包的绝对路径传给它，并校验结果。这个入口可用于在图形登录会话中调用签名工具。签名程序需要签署内置的 `com.aidoki.marro.core` 和外层的 `com.aidoki.marro`。
- 未配置签名目录或环境变量时，本地构建默认使用临时签名。已配置但无法读取指纹、无法完成签名或校验未通过时，构建失败。

## 验证更新

用 `codesign --verify --deep --strict Marro.app` 校验完整性。比较更新前后 `codesign -d -r- Marro.app` 输出的指定要求。对于本地自签名证书，应当使用相同的应用标识和证书指纹。首次切换签名身份时，系统可能要求重新确认访问已有的钥匙串条目。

本地签名不提供面向公众分发的 Apple 公证。请参阅 [Apple 代码签名说明](https://developer.apple.com/library/archive/technotes/tn2206/) 和 [macOS 分发签名指南](https://developer.apple.com/documentation/xcode/creating-distribution-signed-code-for-the-mac/)。

## 钥匙串与更新

本地自签名构建即使签名要求相同，主程序变化也可能让登录钥匙串重新要求授权。固定签名构建将钥匙串读写放入单独编译的 `MarroKeys.xpc`，保持它的版本独立于应用版本。服务和应用会检查对端的应用标识和签名证书。外部签名程序需在签署外层应用之前签署 `com.aidoki.marro.keys` 服务。

验证更新时，还应比较两次构建的 `codesign -dvvv Marro.app/Contents/XPCServices/MarroKeys.xpc` 输出中的 `CDHash`。普通界面和 Core 更新应保持这一值不变。修改服务、证书或编译工具链可能需要重新授权。临时签名构建直接在进程内访问钥匙串。

后台刷新禁用钥匙串交互。旧条目需要授权时，用户在「用量与余额」点「授权读取」，由 macOS 确认。保留每个服务商的原钥匙串条目和系统访问控制。
