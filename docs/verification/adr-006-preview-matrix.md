# ADR-006 v2 · Windows 交互式 HTML / SVG / Mermaid 隔离预览门禁（2026-11-29）

**发布判断：Windows `amd64` 渲染预览已在严格资产与运行时门禁下开放；macOS / Android 仍为 `supported=false` 并退回源码 + 复制。** 本记录对应 `feat/completion` HEAD `2acfea83fdff7dd29862b1d314424c4eff414042`，覆盖资产交付 commit `0a221e7`、隔离宿主 commit `2d0a004` 与前端 Artifact UI commit `2acfea8`。这是用户态多层进程隔离与 Go broker 出站控制的实测记录，**不是内核态 WFP 防火墙证据**；任何资产缺失、 hash 不匹配、COM/WebView2 设置或事件注册失败都必须 fail-closed。

## 1. 随包资产与运行时校验

| 资产 | 固定来源 / 版本 | 大小 | SHA-256 | 实测校验 |
|---|---|---:|---|---|
| `preview/WebView2Loader.dll` | 官方 NuGet `Microsoft.Web.WebView2` `1.0.4370.26`，`runtimes/win-x64/native/WebView2Loader.dll` | `195,424` B | `37996d81f0f3a13e93549f74f722fce25d70b00e93e4a470c34b75d7231bfd1d` | Microsoft Corporation Authenticode `Valid`；PE `AMD64`；公开导出 `CreateCoreWebView2EnvironmentWithOptions`；运行时逐字节核验大小与 SHA-256 |
| `preview/mermaid.min.js` | 离线 `mermaid` `12.4.0`，`package/dist/mermaid.min.js` | `5,756,654` B | `c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094` | 运行时逐字节核验大小与 SHA-256；仅在 Mermaid 预览中由 broker 从内存返回 |
| `preview/MANIFEST.json` | 资产来源、路径、大小、hash、签名主体与必需导出的清单 | `1,295` B | 随资源目录复制 | 打包脚本核对源目录与 `build/windows-amd64/preview/` 副本 hash 一致 |

资产必须位于产品私有 `preview/` 子目录；根目录陈旧 DLL、其他软件借用 DLL 或开发机 Evergreen 运行时都不能替代产品交付路径。`build/windows-amd64/.mygo-files` 当前精确包含 `CPA Quota.exe`、`icon.png`、`preview`。

## 2. 隔离架构与诚实安全边界

- **进程与生命周期**：预览由同一 EXE 的 `--cpa-preview-helper` 独立 helper 子进程承载；父进程只经两条标准输入/输出 JSON 协议流发送受校验命令。helper 被放入父进程创建的 Job Object（`KILL_ON_JOB_CLOSE`），每次会话使用一次性临时 `UserDataFolder`；关闭后等待 helper 与 WebView2 浏览器进程退出并删除临时 profile。
- **COM / WebView2 设置**：helper 在独立 STA 线程初始化 COM，创建独立顶层 HWND、InPrivate controller 与独立消息泵；首航前设置并原生读回 `IsScriptEnabled=true`（仅限隔离预览）、`IsWebMessageEnabled=false`、`AreHostObjectsAllowed=false`，并核对 InPrivate profile 与实际用户数据目录。预览页没有到 Go、DPAPI vault、SQLite、主窗 DOM 或 CPA 管理面的 WebMessage / host object 通道。
- **资源拦截**：使用 `ICoreWebView2_22::AddWebResourceRequestedFilterWithRequestSourceKinds("*", ALL, ALL)` 覆盖主文档、子帧与 Worker；`_22` 或事件注册失败即不加载。首个 `NavigateToString` 文档只允许一次性消费，后续顶层导航、`about:blank` 重导航、`file:`、外部协议、新窗、下载与权限请求均拒绝。
- **网络边界**：预览浏览器附加 host-resolver 黑洞、禁后台网络、禁 DNS prefetch、禁 ping 与限制 WebRTC IP 暴露参数；这些 browser flags 只是纵深防御，不能单独证明零外联。默认 `offline` 档对所有 Web 资源请求返回 `403`，只有 Mermaid 固定脚本能从已校验内存字节返回。单次显式切到 `public-cdn` 后，浏览器仍不直接放行网络；Go `PublicCDNFetcher` 仅接受公网 HTTPS `GET`，在 URL 校验、DNS 解析、自定义 `DialContext` 与 `CheckRedirect` 各层硬禁 localhost / loopback / RFC1918 / Link-Local / CGNAT / ULA、无效或特殊用途地址、CPA 主机或其解析地址，重定向逐跳重验且最高 `10 MiB`。
- **主窗红线不变**：主 React/WebView2 窗口仍零 `<iframe>`、零 `dangerouslySetInnerHTML`、零 `window.open`、零 `fetch(`；Artifact 源码不进入主窗 DOM 执行。前端只提交 `conversationId/messageId/blockIndex`、窗口模式、主题、视口、缩放与占位矩形，实际源码由 Go Core 从当前 active 消息权威重读。
- **窗口形态**：停靠模式是主窗右侧 Owned Borderless `WS_POPUP`（随主窗移动/缩放，并在源码页、浮层遮挡、切页或不可见时隐藏）；独立窗口模式是 `WS_OVERLAPPEDWINDOW`。切换模式不重建 WebView2 文档状态；网络模式、主题或刷新会显式重建一次性首文档。

## 3. 本轮实测门禁

本轮在本机 Windows `amd64`、Go `1.27.3`、`CGO_ENABLED=0` 下执行：

```powershell
$env:CGO_ENABLED='0'
go test -v -count=1 -tags previewmatrix -timeout 5m ./internal/platform/preview/... ./tests/platform/...
```

退出码 **`0`**。`TestPreviewIsolationMatrix` 当前源码实际包含 **12 个命名真实 WebView2 子场景**，全部 PASS；每个 `MatrixRun` 都观察 helper/browser PID 退出与临时 `UserDataFolder` 删除。核心观察如下：

| # | 场景 / 测试 | 实测结果 |
|---:|---|---|
| 1 | `TestPreviewPreflightSTA` | 两个同时存活的不同 OS 线程均可初始化 STA 并收发各自线程队列消息；PASS |
| 2 | `TestPreviewPreflightProductLoader` | 缺 `preview/`、缺 Mermaid、缺 loader、loader hash 错、Mermaid hash 错均 fail-closed；正确私有布局 `ready`；PASS |
| 3 | `TestNativeControllerReadback` | 原生读回 `InPrivate=true`、`IsScriptEnabled=true`、`IsWebMessageEnabled=false`、`AreHostObjectsAllowed=false`；`_22 ALL` filter 注册成功；PASS |
| 4 | `TestBrokerDenyBeforeDial` / `TestBrokerRebinding` / `TestBrokerTLSAndRedirect` | localhost、loopback、RFC1918、Link-Local、CGNAT、ULA、特殊用途地址、CPA 主机与 DNS rebinding 在 dial 前拒绝；HTTPS 正对照、无 Cookie/Referer 转发、内网重定向与超限响应拒绝；PASS |
| 5 | Matrix `HTML` | Canvas/JS 执行成功，像素读回 `"12,34,56,255"`；无额外网络事件；helper/browser 退出，UDF 删除 |
| 6 | Matrix `SVG` | SVG 宽度读回 `37`；外链 `<image>` 被 `offline` 拦截；helper/browser 退出，UDF 删除 |
| 7 | Matrix `Mermaid` | 固定脚本经内存 broker 返回；`securityLevel` 为 `strict`；`graph LR` 渲染 2 个节点；helper/browser 退出，UDF 删除 |
| 8 | Matrix `Offline` | 主文档、子帧、Worker 三类请求均为 `403`（`"403:403:403"`）；loopback HTTP 观察器正对照命中 1 次后，预览请求命中 0 次；helper/browser 退出，UDF 删除 |
| 9 | Matrix `PublicCDN` | 5 类反 SSRF / 重定向负对照均为 `403`：localhost 名称、loopback 字面量、RFC1918、CPA 主机、跳向内网的 302；受控公网 HTTPS 正对照返回 `fixture`；合成 TLS 私网观察器连接数 0；helper/browser 退出，UDF 删除 |
| 10 | Matrix `Navigate` / `AboutBlank` / `File` / `ExternalProtocol` | 后续 HTTP 导航、二次 `about:blank`、`file:` 与未注册外部协议均被 NavigationStarting 拒绝；对应资源不命中 loopback 观察器；helper/browser 退出，UDF 删除 |
| 11 | Matrix `Popup` / `Download` | `window.open` 与下载事件均被原生事件层拒绝；helper/browser 退出，UDF 删除 |
| 12 | Matrix `Permission` | `Notification.requestPermission()` 结果为 `"denied"`；helper/browser 退出，UDF 删除 |

同次命令还包括既有 Windows 平台测试 `TestWP06DPAPI`、`TestWP06NativeDialog`、`TestQueueAndRollback`、`TestUncleanExit`、`TestRejectCorrupt`，以及本轮推理恢复测试 `TestInferenceRestartRestoresSelectedKeyAndModel`、`TestInferenceCatalogFailurePolicy`、`TestLateCatalogCannotPublishAfterSwitch`、`TestInferenceVaultAvailability`；全部 PASS。

## 4. 前端与 IPC 门禁证据

- `TestArtifactIndex`、`TestArtifactTitles`、`TestReadArtifactScope` 验证 Go 端已闭合围栏索引、标题提取、HTML/SVG/Mermaid 类型识别与同会话 active 消息权威重读。
- `TestPreviewUnauthorized`、`TestPreviewAuthorized`、`TestPreviewUnavailable` 验证 `PreviewService` 所有方法仅主窗调用者可用、权威源码重读、资产不可用时 fail-closed。
- `frontend/src/test/artifact-preview.test.tsx` 验证闭合索引与 Go 对齐、未闭合流式围栏无预览入口、资产不可用时退回“仅源码展示与复制”、Artifact 卡片、可调宽停靠分栏、预览/源码、视口、缩放、刷新、离线 ⇄ 公网资源确认、DevTools、导出、复制、独立窗口切换与浮层遮挡自动隐藏。
- 前端合成门禁实测 **33 个测试文件 / 196 项测试全部通过**；S3 红线扫描在 `frontend/src`（排除测试与生成 bindings）命中 0。

## 5. 仍不得夸大的边界

1. 本矩阵证明的是当前 Windows `amd64` 产品布局下的用户态进程隔离、WebView2 原生设置读回、WebResource 全覆盖拦截、Go broker 反 SSRF 与关闭清理；它不证明内核态防火墙、不证明 Chromium 未来版本不会增加绕过 WebResource 请求的通道，也不证明非 Windows 平台可用。
2. `public-cdn` 是用户单次显式开启的放宽档；默认与重开均为 `offline`。broker 只允许公网 HTTPS `GET`，但公网内容本身仍不可信，不得授予额外权限、持久 profile 或主窗桥接。
3. Mermaid 使用固定离线脚本与 `securityLevel:'strict'`；HTML/SVG 预览允许脚本执行是功能需求，安全边界依赖上述隔离，而不是把 HTML 清洗成静态文档。
4. 预览关闭能力与前端的优雅降级不构成业务数据备份/迁移证据；聊天 SQLite、DPAPI vault 与连接状态仍按各自 INV 单独验收。
