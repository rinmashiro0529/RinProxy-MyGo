# WP-20 全量合同不变量回归证据矩阵与阶段缺口总表

编制日期：2026-11-29。编制方式：**静态核验与证据索引**。本文件按 `feat/completion` 当前 Git `HEAD` **`2acfea83fdff7dd29862b1d314424c4eff414042`** 重编；源合同基线仍为 `33691651160feefb4df4cd1cd00ac1f507b7f2ee`。本文件汇总既有验收报告、当前仓库测试文件、`testdata/` 向量、推理 key/模型持久化 commit `df40e27`、ADR-006 v2 预览 commits `0a221e7`/`2d0a004`/`2acfea8`、Windows 0.2.0 候选的已记录 D 层证据和 `wp-21-r-layer-results.md` 的 live R 层结果。本次重编实际重新执行了 `scripts/verify-fixtures.ps1`、Go 测试名静态核对、`CGO_ENABLED=0 go test -count=1 ./...`、`pnpm --dir frontend test` 与 `CGO_ENABLED=0 go test -v -count=1 -tags previewmatrix -timeout 5m ./internal/platform/preview/... ./tests/platform/...`（均退出 `0`）；本次**没有**重新运行 `go test -race`、前端 typecheck/build/lint、双次 `mygo generate`、`build-release.ps1`、桌面安装/卸载、浸泡或任何实服请求，这些只按各自已记录门禁引用，不重新签发给当前二进制。

## 1. 总览

### 1.1 证据分层口径

按 `docs/ROADMAP.md`：

- **G（Core 合成）**：锁定 fixture、假时钟、内存/合成 transport、临时 DB、普通与 race Go 测试。
- **F（Frontend 合成）**：`pnpm test` / `pnpm typecheck` / 离线构建与前端合成交互测试；包括 UI 对 Core 语义的投影、交互守卫和静态红线，不证明后端反例本身。
- **D（桌面/设备）**：实际 Windows 宿主或设备运行，必须限定 OS、runtime、输入与观察范围。
- **R（真实环境）**：获准真实 CPA/CAP/推理/搜索/监控实例、测试账号、签名、推送或真实迁移样本。

本表的红线口径：**交叉编译不计 D；内存 RoundTripper、合成 HTTP、mock Bridge、合成 fixture 不计 R；R06 失败和 R09 未测不得标 R。** “已达证据等级”表示该 INV 的**已覆盖部分**达到的最高合成/宿主/实服层，不表示整条语义已经完整关闭；括注的“限定”必须一并阅读。

### 1.2 当前证据等级分布（按 40 行 INV 统计，层间可重叠）

- **G：39/40 行**（INV-001–034、INV-036–040）至少有 Core/平台合成反例或门禁测试。INV-030 只覆盖桌面 observer 侧，INV-031 只覆盖 v1 桌面禁注册子集；INV-035 不计 G。
- **F：33/40 行**（INV-001–003、INV-005–006、INV-009–024、INV-027–034、INV-037–040）有当前 33 文件前端合成套件或其静态红线/投影证据。F 层只证明前端投影与交互守卫，不把后端、宿主或实服反例升级为通过。
- **D：9/40 行**（INV-002、INV-019、INV-024、INV-025、INV-026、INV-032、INV-033、INV-036、INV-040）有严格限定范围的 Windows 宿主证据。P5-3 安装/冒烟/卸载、preview 前旧构建 CDP 窗口/主题/滚动/单实例检查和 1 分钟浸泡是跨切面的宿主证据；只有当其直接触及某行语义时才计入该行。
- **R：9/40 行**（INV-001、INV-002、INV-012、INV-014、INV-015、INV-019、INV-020、INV-036、INV-038）有 R01–R05、R07、R08 中**真实覆盖到的窄子集**。这些 R 标记大多是正向真实链路或少量不变量相关观察，不关闭对应反例矩阵；R06 OpenAI 文本链因上游 HTTP 429 **失败**，R09 搜索与 QuotaMonitor 因未配置 **NOT_TESTED**，相关行一律不标 R。
- **INV-035 是元门禁**：只能通过报告边界声明与人工核查评估，不记入技术层 G/F/D/R 通过数。

### 1.3 测试文件与向量清点（本次静态核对）

- Go 测试文件：仓库内不计 `build/`、`node_modules/` 共 **63 个 `*_test.go`**；在忽略字符串字面量后静态枚举到 **208 个真实顶层 `func Test...`**。其中 `tests/live/r_layer_windows_test.go` 含 1 个 R 层专用入口，`internal/platform/preview/*matrix*_test.go` 与 `tests/platform/preview_matrix_windows_test.go` 共 2 个 previewmatrix 文件 / 5 个专用入口受 build tag 控制；不计这两项专用套件时，常规静态 inventory 为 **60 个文件 / 202 个顶层测试函数**。本次已实际运行常规 `go test`（退出 `0`）和 previewmatrix 套件（退出 `0`）；R 层入口未运行。
- 前端测试文件：`frontend/src/test/` 共 **33 个 `*.test.*`**。本次重新执行 Vitest 为 **33 个测试文件 / 196 项测试通过 / 0 todo**；新增或扩容的关键套件包括 `artifact-preview.test.tsx`、`conversation-organize.test.tsx`、`reply-versions.test.tsx`、`composer-attachments.test.tsx`、`message-queue.test.tsx`、`context-meter.test.tsx`、`quota-capsule.test.tsx`。
- 本次编制时重新执行 `powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify-fixtures.ps1`：退出码 `0`，5 份共享契约 fixtures 的大小与 SHA-256 均匹配 `MANIFEST.json`。

#### 冻结共享契约 fixtures（`testdata/contracts/v1/`）

| fixture | 大小 / SHA-256 | 静态内容计数 | 已验证消费者 |
|---|---|---|---|
| `cpa-envelope-v1.json` | 6,523 B / `82c48dc970b1b87eb912536977d17538419907dfb26a8a08efa6e7f53caaf207` | 28 个 envelope 向量 | `TestEnvelopeVectors`；[WP-05](wp-05-transport.md)、[WP-04](wp-04-fixtures.md) |
| `quota-parity-v1.json` | 1,396 B / `b851199c4afaf7e0bb1ee207067edef2ad9172c903b4804323ec03fe048848a3` | 4 个 parity 向量 | `TestSharedQuotaParity`；[WP-07](wp-07-quota.md)、[WP-04](wp-04-fixtures.md) |
| `monitoring-capabilities-v1.json` | 579 B / `2f3158c1da658317c4e9c6b8d85cb565cb97e9ac6c713697b6ca19ee6b744c64` | 1 份 capabilities wire 文档 | `TestGoldenCapabilities`、`TestMonitorObserverProjection`；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-04](wp-04-fixtures.md) |
| `monitoring-v1-session.json` | 795 B / `3c006eb9a28e963591cbd12b14bb9cc859718f6696d86a5b47491b8e7043dd93` | 1 份 session wire 文档 | `TestGoldenSession` 及 monitor client/control 测试；[WP-17](wp-17-monitor-v1.md)、[WP-04](wp-04-fixtures.md) |
| `monitoring-lifecycle-v1.json` | 14,324 B / `026e76e3ecd38fb25aaf52dc886bbea757f758fdbc356dbd01b2085a9ccc89e5` | 5 个 lifecycle cases，每 case 3 个有序 session 响应 | `TestGoldenLifecycle`、`TestMonitorObserverProjection`；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-04](wp-04-fixtures.md) |

共享契约侧的可计数逻辑单位为 **39 个**（28 envelope 向量 + 4 quota parity 向量 + 1 份 capabilities 文档 + 1 份 session 文档 + 5 个 lifecycle cases）；其中 lifecycle 的 5 cases 共含 15 个有序 session 响应。该计数与下文离线合成向量分开统计，不混作同一类证据。

#### 离线合成向量清单

| 域 | 文件 / 目录 | 数量 | 主要消费者 |
|---|---|---:|---|
| connection | `testdata/connection/server-urls-v1.json` | 26 cases | `TestFixtureServerURLs` |
| quota | `inventory-identity-v1.json`、`parsers-and-windows-v1.json`、`staleness-and-cache-v1.json` | 16 + 21 + 19 = 56 cases | `TestFixtureInventoryIdentity`、`TestFixtureParsersAndWindows`、`TestFixtureStalenessAndCache` |
| CAP | `windows-and-retention-v1.json`、`wire-and-uint64-v1.json`、`sampling-and-aggregation-v1.json` | 48 + 42 + 53 = 143 cases | `TestGoldenWindows`、`TestGoldenWire`、`TestGoldenSamples` |
| chat | `compatibility.json`、`search-providers-v1.json` | 8 + 5 = 13 条结构化向量 | `TestCompatibilityVectors`、`TestSearchProviderVectors` |
| chat stream | `openai.sse`、`anthropic.sse` | 2 份 SSE 流文档（不按 case 数计入结构化向量） | `TestStreamFixturesAndPartialEOF` |
| chat export | `export-v1.md` | 1 份 Markdown golden 文档（不计入结构化向量） | `TestMarkdownGolden` |
| migration | `valid/`、`inline/`、`external/`、`truncated/`、`bad-hash/`、`traversal/`、`excluded-field/`、`duplicate-id/`、`conflict/` | 9 个静态包目录 | `TestExchangePreflightAndReplay`、`TestExchangeRejectsMalformedRecords`、`TestExchangeExternalPathsAndBudgets` 等 |

**可计数静态合成输入合计：238 条结构化向量 + 9 个迁移包目录 = 247 个计数单位；另有 2 份 SSE 流文档和 1 份 Markdown golden。** `tests/migration/` 在 `t.TempDir()` 动态派生的符号链接、预算、损坏、并发与取消负例不计入静态向量数。当前仓库没有 `testdata/monitor/`；监控合同向量目前全部来自 5 份共享 fixtures。

### 1.4 当前 Windows D 层证据清单（窄口径）

1. **历史窄范围宿主证据仍然有效但不得扩大**：Windows DPAPI 临时 vault（`TestWP06DPAPI`）、Win32 原生密码对话框（`TestWP06NativeDialog`）、Windows NTFS 子进程崩溃/异常退出测试（`TestQueueAndRollback`、`TestUncleanExit`、`TestRejectCorrupt`）、M0-2 WebView2 合成高频流/背压/取消、M0-4 托盘恢复与固定文案通知 API 请求。详见各行引用的 WP-00–WP-19 报告。
2. **P5-3 `/S` 安装、隔离冒烟、卸载**：`wp-21-windows-release.md` 记录 0.2.0 安装包 `/S` 安装退出 `0`，程序目录、开始菜单快捷方式与 HKCU 卸载项存在；安装后的 EXE 以隔离 profile 冒烟退出 `0`；`/S` 卸载退出 `0`，程序目录/快捷方式/卸载项移除，用户 `Chat`、vault 与连接偏好文件保留。这是发布形态 D 层证据，不自动证明任何业务 INV。
3. **P6-3 隔离回滚演练**：0.2.0 在隔离副本中自动创建 `chat.db.v1-backup-*.db` 并升级到 v2；旧版 `7ad0887` 对 v2 库按未来版本拒绝，退出 `1`，且 v2 库 SHA-256 不变；复制 v1 备份恢复后旧版可打开。这只计入 INV-036 的 Windows 宿主子集，不证明物理断电或逐字节聊天等价。
4. **0.2.0 自动化 CDP D 层 8/9（preview 前旧构建）**：`build/d-layer-020/report.json` 记录 `initial-window`（外层 DIP `1200×800`）、`minimum-clamp`（请求 `600×400` 后钳到 `720×520`）、`compact-layout`（`800×540`）、三主题截图、6/6 深链目标、应用内 Toast 可见约 `3971 ms`、聊天滚动贴底和单实例共 8 项 PASS；`keyboard` 项失败，因为后台 shell 调 `SendInput` 被 Windows 前台拒绝（`Foreground denied`），不能计为 OS 级快捷键通过。先前前台 P1-2 运行中 `Ctrl+K` 单项通过也不能替代完整 7 快捷键矩阵。宿主第三方图形覆盖层 Hook 导致 WebView2 GPU 初始化崩溃的风险，在测试 harness 中通过 `CPA_TEST_DISABLE_GPU=1` 规避；该变量只限隔离测试启动脚本，不是产品行为变更。**该报告对应 ADR-006 v2 之前的候选二进制，不能签发给包含 preview 资产的当前构建。**
5. **推理 key 与模型偏好持久化**：commit `df40e27` 的 Windows 实测中，双 Core 临时 vault 冷启动通过 `TestInferenceRestartRestoresSelectedKeyAndModel`（single/multiple）验证重启后推理 key 0 次人工重输、模型目录读取 1 次、生成 0 次且自动恢复非首项模型与 effort；`TestInferenceCatalogFailurePolicy`、`TestLateCatalogCannotPublishAfterSwitch`、`TestInferenceVaultAvailability` 覆盖坏目录保留好 key、迟到目录不得污染已切换 server、临时连接不持久化。它们是 INV-002/INV-019 的 Windows DPAPI/会话隔离子集，不替代完整跨 server stale-confirm 重放。
6. **ADR-006 v2 交互式预览门禁**：`adr-006-preview-matrix.md` 记录 previewmatrix 命令退出 `0`；`TestNativeControllerReadback` 原生读回 InPrivate、脚本仅限隔离预览、零 WebMessage/宿主对象与 `_22` ALL 注册成功；`TestPreviewIsolationMatrix` 12/12 子场景 PASS，覆盖 HTML Canvas 像素、SVG 宽高与外链阻断、Mermaid `strict:2`、`offline` `403:403:403`、公网反 SSRF正负对照、导航/弹窗/下载/权限拒绝、helper/browser 退出与临时目录清理。`TestPreviewUnauthorized`、`TestPreviewAuthorized`、`TestPreviewUnavailable` 与 `TestArtifactIndex`、`TestArtifactTitles`、`TestReadArtifactScope` 证明 IPC 授权和 Core 权威重读。
7. **浸泡**：0.2.0 仅有 1 分钟隔离 smoke soak（working set、句柄、GDI 增长均在阈值内，退出无残留）；完整 30 分钟隔离浸泡和 15 分钟 R 层浸泡未运行，不计任何 INV 完成。preview 12 场景的进程退出/UDF 清理是单场景生命周期证据，不代替长时浸泡。

### 1.5 R 层 live 结果摘录（严格按 `wp-21-r-layer-results.md`）

| Check | 结果 | 本矩阵采用方式 |
|---|---|---|
| R01 real chat schema | PASS（post-upgrade state） | 只作 INV-036 的真实 v2 状态与自动备份存在性证据；本次没有执行或回放 1→2 升级，也不证明逐字节 transcript 等价。 |
| R02 connection restore | PASS | 只作 INV-001/002 的真实连接恢复、DPAPI-backed session 与管理清单 HTTP 成功子集。 |
| R03 quota, diagnostics, cancel | PASS | 只作 INV-012 的真实刷新完成、取消、两个分区等式与诊断计数证据；2 个账号失败不代表所有账号成功。 |
| R04 CAP overview | PASS | 只作 INV-014/015 的 `86400` 与 `months:1` 真实 overview、请求窗口与 wire 解析正向子集；未检查每个子页或 requests 扫描计数。 |
| R05 inference binding and catalog | PASS | 只作 INV-019 的真实绑定与 52-model catalog 正向子集；未测试跨 server、未知来源或 key rotation 确认失效。 |
| R06 OpenAI text lifecycle | **FAIL** | 首次短文本发送得到上游 **HTTP 429**；停止、续写、重生、版本切换、Markdown 导出、置顶与文件夹均未执行。**不为任何 OpenAI 文本链或回复版本行标 R。** |
| R07 Anthropic text streaming | PASS | 只作 INV-020 的 Anthropic Messages 真实流式 completed、非空正文与非零 usage 正向子集；未测试 partial EOF/interrupted 反例。 |
| R08 image input | PASS | 只作 INV-038 的真实视觉模型链路、EXIF-free JPEG/缩略图、单附件引用与外置字节一致子集；输入是合成红色 PNG，且未经过真实用户文件选择框。 |
| R09 search and QuotaMonitor | **NOT_TESTED** | 搜索与 QuotaMonitor 均未配置；相关行一律不标 R。 |

## 2. INV-001–INV-040 全量回归证据矩阵

| INV | 关联工作包 | 核心反例摘要 | 已验证测试名 / 报告出处 | 已达证据等级（G / F / D / R） | 尚未覆盖的 D / R 或待决项 |
|---|---|---|---|---|---|
| INV-001 | WP-04 / WP-05 / WP-06 | 保存地址带编码斜线或点段，恢复也拒绝；合法反代前缀保留。 | `TestFixtureServerURLs`（26 向量）、`TestCPAServer`、`TestValidationBoundaries`、`TestRestoreRefusesPendingAndInvalid`；前端 `visual-design-system.test.tsx`、`onboarding.test.tsx` 规范化预览；[WP-05](wp-05-transport.md)、[WP-06](wp-06-connection.md)、[R 层结果](wp-21-r-layer-results.md) R02 | G+F+R（R 限定：一个已保存合法连接真实恢复且管理清单加载成功） | 未用真实反代前缀、编码斜线、点段或恶意恢复样本做 R；最终 EXE 中“用户输入→规范化→连接→恢复”的完整人工闭环未签发。 |
| INV-002 | WP-03 / WP-06 / WP-08 / WP-14 / WP-17 / WP-19 | 保险箱锁定/写失败或临时连接：不明文落盘、不假报已保存，发现的 key 不过 IPC。 | `TestCredentialBoundary`、`TestCancelDuringRemoval`、`TestValidationBoundaries`、`TestRestoreRefusesPendingAndInvalid`、`TestHandleAndIPC`、`TestSearchUnavailableNeverSends`、`TestMonitorRejectedCredentialNeverCommits`；`TestInferenceVaultAvailability`、`TestInferenceRestartRestoresSelectedKeyAndModel`；前端 `wp08-vertical-slice.test.tsx`、`onboarding.test.tsx`、`wp19-monitor-desktop.test.tsx` 零明文/句柄失效断言；Windows `TestWP06DPAPI`、`TestWP06NativeDialog`；[WP-03](wp-03-m0-4.md)、[WP-06](wp-06-connection.md)、[WP-19](wp-19-frontend.md)、R02 | G+F+D+R（D 限定：Windows DPAPI 临时 vault、Win32 原生对话框与推理 key/模型冷启动恢复实跑；R 限定：生产 loader 与 DPAPI-backed session 真实恢复） | 未覆盖安装态用户 profile ACL、其他登录用户/锁屏/轮换、完整 IPC 与日志链路真实秘密、macOS Keychain/Android Keystore；未用真实凭据做泄漏面审计。推理 key/模型恢复的 R 层真实重启尚未做。 |
| INV-003 | WP-06 / WP-08 | 切 B 时取消且已删 A 旧凭据：恢复整个 baseline；迟到 B 不覆盖 C，无候选额度请求。 | `TestCancelDuringRemoval`、`TestValidationBoundaries`、`TestExactRefreshCancel`；前端 `wp08-vertical-slice.test.tsx`、`onboarding.test.tsx` 保留旧连接/旧额度；[WP-06](wp-06-connection.md)、[WP-08](wp-08-frontend.md)、[frontend-redesign](frontend-redesign.md) | G+F | 未在最终 Windows WebView2 宿主中做人工切换/取消/迟到响应巡检；无真实服务竞态 R。 |
| INV-004 | WP-05 / WP-14 / WP-17 | 跨 host 302、虚假小 Content-Length 或无长度超限、取消竞态：不转发/中止且只完成一次。 | `TestSingleHopAndNoCookies`、`TestBoundedRead`、`TestCancelOrTimeoutClosesOnce`、`TestCancelAtSizeLimit`、`TestSearchResponseBudget`、`TestSearchCancellationClosesOnce`、`TestBoundedAndCancelled`；[WP-05](wp-05-transport.md)、[WP-14](wp-14-prompt-search.md)、[WP-17](wp-17-monitor-v1.md) | G | 全部网络证据为内存/loopback 合成；未覆盖真实代理、TLS、操作系统网络栈与实服重定向行为。 |
| INV-005 | WP-05 / WP-09 / WP-10 | 管理与 CAP 并发第 4 请求排队；401 后等待推进或另一次成功均不自动解封。 | `TestSharedFIFOAndQueueCancellation`、`TestPermanentAuthCircuit`、`TestSharedAdmissionAndManagementCircuit`；前端 `wp10-cap-workspace.test.tsx` management circuit 冷却期不自动加载；[WP-05](wp-05-transport.md)、[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md) | G+F（F 限定：冷却/熔断投影与自动加载抑制） | 无真实服务并发时序、连接池/代理/HTTP2 行为证据；最终宿主并发资源回落未测。 |
| INV-006 | WP-05 / WP-07 / WP-09 / WP-10 | 匿名 CAP 429 后改资源、账号 429 后 force、管理 429 后改 Tab：不提前重试，不污染其它作用域。 | `TestScopedCooldowns`、`TestLaterDeadlineWins`、`TestActualCacheAndScopedCooldown`、`TestScopedFailures`、`TestKeyedResourceSharesManagementBlock`；前端 `wp10-cap-workspace.test.tsx` cooldown 到期前零自动请求；[WP-05](wp-05-transport.md)、[WP-07](wp-07-quota.md)、[WP-09](wp-09-cap.md) | G+F（F 限定：冷却投影与自动加载抑制） | 未用真实 429/Retry-After、真实时钟漂移或实服多账号验证；无 R。 |
| INV-007 | WP-04 / WP-05 / WP-07 | v0 key discovery 403 不试 v8；未知 provider 不构造 api-call；内层 403 不作管理熔断。 | `TestEnvelopeVectors`（28/28）、`TestDiscoveryPolicy`、`TestFetchRouting`；[WP-05](wp-05-transport.md)、[WP-07](wp-07-quota.md) | G | 未验证真实 CPA v0/v8 路由、插件声明与 reader 能力；R02/R05 的正常发现与目录成功不覆盖这些反例。 |
| INV-008 | WP-05 / WP-07 | 有效 name 搭配数值 `id=2^53`/指数或重复 ID 拒整批；同值大数字串保持精确。 | `TestExactIdentity`、`TestFixtureInventoryIdentity`（16 向量）、`TestInventoryIdentity`；[WP-05](wp-05-transport.md)、[WP-07](wp-07-quota.md) | G | 未覆盖真实 `auth-files` 多样 payload、实服大 ID/重复 ID；R02 的正常清单不证明恶意/边界 ID 反例。 |
| INV-009 | WP-04 / WP-07 / WP-08 | Codex primary=125%、缺 credits、passive 仅根有时间：不污染 secondary、不补 0/不限额、不借时间。 | `TestSharedQuotaParity`（共享 4 向量）、`TestFixtureParsersAndWindows`（21 向量）、`TestPassiveObservation`；前端 `virtual-table-and-formatters.test.tsx`、`quota-sort.test.ts`、`context-meter.test.tsx`、`wp08-vertical-slice.test.tsx`；[WP-07](wp-07-quota.md)、[WP-08](wp-08-frontend.md) | G+F | 未连接真实 Codex 账号的 125%/credits/passive 边界样本；R03 的正常/失败计数不关闭解析反例。 |
| INV-010 | WP-04 / WP-07 / WP-08 | 插件 summary-only、xAI 500 cents、分母零：未知 ratio、5 USD、不生成 monthly 比例。 | `TestSharedQuotaParity`、`TestFixtureParsersAndWindows`、`TestParserEdges`；前端 `virtual-table-and-formatters.test.tsx`、`visual-design-system.test.tsx`、`wp08-vertical-slice.test.tsx`；[WP-07](wp-07-quota.md)、[WP-08](wp-08-frontend.md) | G+F | 未连接真实插件/xAI 计费接口；金额、ratio 与 unknown 的真实服务兼容性未签发。 |
| INV-011 | WP-07 / WP-08 | live 60 s 不再命中缓存但未必 stale；passive 未来 61 s 为 stale；刷新失败保留旧快照。 | `TestFixtureStalenessAndCache`（19 向量）、`TestFreshnessAndCache`、`TestActualCacheAndScopedCooldown`、`TestNewerPassiveInvalidatesLiveCache`、`TestStoreCancelKeepsOldSnapshots`；前端 `wp08-vertical-slice.test.tsx`；[WP-07](wp-07-quota.md)、[WP-08](wp-08-frontend.md) | G+F | R03 未检查 cache/stale 或失败保旧快照；未覆盖真实时钟偏移、系统休眠/唤醒、最终桌面长时间运行。 |
| INV-012 | WP-07 / WP-08 | 含 disabled、已失败、未调度时取消整批：两个分区等式仍成立；busy 不开第二批。 | `TestStoreProgressiveAndConservation`、`TestStoreManagementBlockStopsScheduling`、`TestStoreCancelKeepsOldSnapshots`、`TestSingleAccountAndEmptyCandidate`；前端 `wp08-vertical-slice.test.tsx` 渐进计数；[WP-07](wp-07-quota.md)、[WP-08](wp-08-frontend.md)、R03 | G+F+R（R 限定：真实刷新 4 planned / 4 processed / 2 succeeded / 2 failed，第二次取消 4 skipped，两个分区等式成立） | 未在最终宿主做大量账号/长时间刷新与真实取消竞态；真实部分失败是否保留每账号正确旧快照未逐项核验。 |
| INV-013 | WP-09 / WP-10 | 匿名资源 401 不补 Bearer；切 access 后旧页迟到不能回填。 | `TestRoutesModesAndLocalRejection`、`TestCAPReplacementCancelAndLatePages`；前端 `wp10-cap-workspace.test.tsx`；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md) | G+F | 未验证真实插件匿名/management 权限差异；R04 未切 access、未制造迟到页；未做 WebView2 实机迟到响应巡检。 |
| INV-014 | WP-09 / WP-10 | 3 月 31 日减一月跨闰日得到 UTC 2 月末同一时分；无 retention 不显示全窗口零。 | `TestCalendarSelectionAndRetention`、`TestGoldenWindows`（48 向量）、`TestCAPMonthReadPolicy`；前端 `wp10-cap-workspace.test.tsx` 月视图 `includeSample=false` 与 `noOverlap`；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md)、R04 | G+F+R（R 限定：真实 `86400` 与 `months:1` overview 对请求窗口返回 ready） | 未验证月末/闰日真实服务边界、retention 缺口或 noOverlap 实服样本；未检查子页。 |
| INV-015 | WP-09 / WP-10 | 管理 stats 仅 summary 合法、initial 缺 summary 非法；`UInt64.max` 跨 IPC 往返不舍入，缺/溢出合计未知。 | `TestWireRequiredAndNullable`、`TestUnsignedTokens`、`TestGoldenWire`（42 向量）；前端 `virtual-table-and-formatters.test.tsx`、`wp10-cap-workspace.test.tsx` exact UInt64；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md)、R04 | G+F+R（R 限定：真实 CAP overview wire 可解析并投影；未遇到 UInt64.max 或缺/溢出反例） | 未在最终 Windows EXE 的完整 IPC 链路人工核对超大整数；真实 CAP wire 版本演进与负例未验。 |
| INV-016 | WP-09 / WP-10 | 第二页漂移/重复、余量不足为 truncated；稳定多页仅 offsetUnverified；空 sequence 不假去重。 | `TestGoldenSamples`（sampling 向量）、`TestPageBudgetsAndCompleteness`；前端 `wp10-cap-workspace.test.tsx`；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md) | G+F | R04 只检查 overview，未验证真实插件 total 漂移、网络截断、多页采样或大页面；桌面长时间翻页资源占用未测。 |
| INV-017 | WP-09 / WP-10 | 缺 TTFT 只入端到端；explicit compat 与 Gemini 混合取 included；`100/2s + 900/30s` 得 31.25 而非算术平均。 | `TestWeightedRatesAndPrecedence`、`TestIndependentSumsAndDimensions`、`TestGoldenSamples`（aggregation 向量）；前端 `wp10-cap-workspace.test.tsx`；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md) | G+F | 未覆盖真实 provider/executor 命名分布与真实流式计量；实服采样 R 未做。 |
| INV-018 | WP-09 / WP-10 | 月视图不扫 requests；costs 换窗失败保原窗；groups 重试原 offset，切页迟到结果无效。 | `TestCAPMonthReadPolicy`、`TestCAPIndependentSnapshotsAndRetry`、`TestCAPLateGroupPageKeepsReplacement`；前端 `wp10-cap-workspace.test.tsx`；[WP-09](wp-09-cap.md)、[WP-10](wp-10-cap-frontend.md) | G+F | R04 未统计真实 requests 端点调用，也未覆盖 costs/groups 子页失败模式；最终桌面交互/网络计数巡检未做。 |
| INV-019 | WP-12 / WP-13 / WP-15 | 跨 server 或未知来源的非空历史，确认后换 key：旧确认不可用、零请求。 | `TestCrossServerConfirmation`、`TestConfirmationAfterHistoryPruning`、`TestLateCatalogNeverPublished`、`TestDiscoveryBoundToAcceptedSession`、`TestChatCrossServerRestartAndKeyChange`、`TestChatUnknownOriginImageCountsAndStaleVersion`；`TestInferenceCatalogFailurePolicy`、`TestLateCatalogCannotPublishAfterSwitch`、`TestInferenceRestartRestoresSelectedKeyAndModel`；前端 `wp15-chat-workspace.test.tsx`、`shortcuts.test.tsx`；[WP-12](wp-12-chat-engine.md)、[WP-13](wp-13-chat-orchestrator.md)、[WP-15](wp-15-chat-frontend.md)、R05 | G+F+D+R（D 限定：Windows DPAPI 双 Core 冷启动自动恢复推理 key/模型，以及迟到目录不得污染已切换 server；R 限定：真实 session 绑定并读取 52-model catalog；未做跨 server/key rotation 实服反例） | 未做最终桌面宿主中真实 key 轮换/目录刷新/确认弹窗闭环；R05 不证明旧确认失效或零请求；模型偏好自动恢复的实服重启链路未验。 |
| INV-020 | WP-12 / WP-15 | 正文中有 `message_stop` 但无终止事件、EOF 无 `[DONE]`：interrupted，绝不作 complete。 | `TestStreamFixturesAndPartialEOF`、`TestOversizeCannotComplete`、`TestCancelClosesAndKeepsPartial`；前端 `wp15-chat-workspace.test.tsx`、`assistant-message.test.tsx`、`a11y-names.test.tsx` 服从 Core 终态；[WP-12](wp-12-chat-engine.md)、[WP-15](wp-15-chat-frontend.md)、R07 | G+F+R（R 限定：真实 Anthropic Messages 流 completed、非空正文、非零 usage） | 未在实服制造 partial EOF、反向代理缓冲、TLS 断流或无终止事件；OpenAI 文本链 R06 因 HTTP 429 失败，不能补标。 |
| INV-021 | WP-12 / WP-13 / WP-15 | 已发正文/reasoning/有效 usage 后遇兼容错无第二请求；连续零输出拒绝总请求 ≤6。 | `TestRetryBarrier`、`TestCompatibilityVectors`（8 向量）、`TestMaximumAttemptsIncludesFirst`、`TestNeverDowngradeNonReasoning`、`TestEndpointProbeAndOriginal401`、`TestChatTerminalPersistsOrderedAttemptsAndUsage`；前端 `wp15-chat-workspace.test.tsx`；[WP-12](wp-12-chat-engine.md)、[WP-13](wp-13-chat-orchestrator.md)、[WP-15](wp-15-chat-frontend.md) | G+F | **R06 FAIL**：真实 OpenAI 首次短文本为上游 HTTP 429，后续链路未执行；未验证真实 provider 错误族、计费/限流、档位支持与降档结果。 |
| INV-022 | WP-11 / WP-13 / WP-15 | 续写分块先重复后新增只追加新增；全重复不报成功；迟到标题/checkpoint 不复活删除记录。 | `TestVersionsRefuseLateWrites`、`TestChatCheckpointStopAndContinuation`、`TestReplayUsesRawSubstantialFullTargets`、`TestContinuationPinsQuestionAndExcerpt`、`TestContinuationFailureWhitelist`、`TestChatTitleCASAndWatchIsolation`；前端 `wp15-chat-workspace.test.tsx`；[WP-11](wp-11-storage.md)、[WP-13](wp-13-chat-orchestrator.md)、[WP-15](wp-15-chat-frontend.md) | G+F | R06 在 HTTP 429 后未执行停止/续写/重生；未做“真实模型长流 + 进程异常退出 + 宿主重启 + UI 续写”端到端 D/R；物理断电未测。 |
| INV-023 | WP-14 / WP-15 | 历史超预算、第三旧含图 turn、搜索结果中有命令：整 turn 裁剪、旧图不重发、来源不作系统规则。 | `TestInstructionOrderAndEmptySections`、`TestSkillLibraryAndDisplayText`、`TestHistoryKeepsOnlyWholeSuffix`、`TestProjectionPreservesOriginalConfirmationAndImages`、`TestExternalSourcesNeverBecomeInstructions`、`TestSearchProviderVectors`（5 provider 向量）；前端 `wp15-chat-workspace.test.tsx`；[WP-14](wp-14-prompt-search.md)、[WP-15](wp-15-chat-frontend.md) | G+F | **R09 NOT_TESTED**：搜索未配置；R08 单张图不验证“最近两条含图 user 消息”重发预算；未验证真实搜索 provider 或模型实际遵循 prompt。 |
| INV-024 | WP-02 / WP-15 / WP-19 / P4 | 未闭合 fence、非白名单类型、跨会话/错误索引、资产缺失或隔离门禁失败：不开放；开放时脚本只在独立 helper，零桥接，默认离线，公网仅反 SSRF broker。 | `TestArtifactIndex`、`TestArtifactTitles`、`TestReadArtifactScope`；`TestPreviewUnauthorized`、`TestPreviewAuthorized`、`TestPreviewUnavailable`；`TestBrokerDenyBeforeDial`、`TestBrokerRebinding`、`TestBrokerTLSAndRedirect`；前端 `offline-markdown.test.tsx`、`wp15-chat-workspace.test.tsx`、`artifact-preview.test.tsx`；M0-3 原生矩阵见 [wp-02-m0-3.md](wp-02-m0-3.md)；ADR-006 见 [ADR.md](../ADR.md) 与 [adr-006-preview-matrix.md](adr-006-preview-matrix.md) | G+F+D（D 限定：Windows previewmatrix 退出 `0`，12/12 真实 WebView2 场景通过；非 Windows 仍不支持） | 未做内核态 WFP/eBPF 证据、主动恶意 exploit 样本、service worker/WebSocket 持久性专项、长时浸泡或非 Windows 平台；预览页允许脚本是设计前提，安全边界仍是用户态进程/网络隔离。 |
| INV-025 | WP-03 / WP-11 / WP-13 / WP-16 | 断电停在 streaming、附件 finalize 后 DB 未提交：恢复 interrupted、不自动重发；仅回收无引用文件。 | `TestDeathAtMediaBoundaries`、`TestRecoveryRollbackAndFTSRepair`、`TestBadBlobIsIsolated`、`TestTailReplacementAndRecordFidelity`、`TestChatDeletedAndConflictedTasksNeverReplay`；[WP-03](wp-03-m0-4.md)、[WP-11](wp-11-storage.md)、[WP-13](wp-13-chat-orchestrator.md)、[WP-16](wp-16-migration.md) | G+D（D 限定：Windows NTFS 临时目录中的子进程崩溃/异常退出测试） | 不是物理断电、存储介质/fsync 保证、安装态 ACL 或性能 benchmark；未做完整应用流式生成中崩溃后的桌面人工恢复验收。 |
| INV-026 | WP-11 / WP-16 | 导入 `../`、未知版本、坏 hash、ID 冲突或秘密记录：不覆盖/不半导入；草稿不冒充源已落盘。 | `TestInsertRecordsRollbackAndLibrary`、`TestFutureVersionUntouched`、`TestFutureWALNotCheckpointed`、`TestExchangePreflightAndReplay`、`TestExchangeRejectsMalformedRecords`、`TestExchangeExternalPathsAndBudgets`、`TestExchangeConflictsPreserveEntireStore`、`TestExchangeRollbackAfterFinalize`、`TestExchangeRechecksSelectionAndLocalRecords`、`TestExchangeConcurrentReplay`、`TestExchangeMixedReplayAndSharedBlob`；[WP-11](wp-11-storage.md)、[WP-16](wp-16-migration.md) | G+D（D 限定：仅 WP-11 阶段 Windows NTFS storage/migration 子集；完整 WP-16 exchange 仅 Linux 合成 G） | **WP-16 仅合成包就绪**：无真实 iOS 导出器 PR、无真实样本比对、无前端 consent/native picker/宿主执行链；不能宣称“支持从 iOS 迁移”。 |
| INV-027 | WP-17 / WP-19 | 未知 create 结果重启后按原 UUID 对账；同 ID 重放不续租；未知 DELETE 后迟到注册永拒。 | `TestRestartReplayForgetAndTombstone`、`TestControlledOperations`、`TestGoldenLifecycle`、`TestMonitorDurableStop`、`TestMonitorNeverPublishesUncommittedStopReceipt`、`TestMonitorFileIndependentAndFailClosed`；前端 `wp19-monitor-desktop.test.tsx` 本地清除与远端停止分离；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-19 前端](wp-19-frontend.md) | G+F（F 限定：本地清除阻断/对账入口投影，不证明服务端墓碑反例） | **R09 NOT_TESTED**：QuotaMonitor 未配置；真实重启后网络不确定、服务 owner/容量/墓碑行为未在 R 环境签发。 |
| INV-028 | WP-17 / WP-19 | capabilities 可建后并发占满最终仍 507；refresh 202 不能标已采集，429 不改租约。 | `TestGoldenCapabilities`、`TestControlledOperations`、`TestPayloadAndCapacityBounds`、`TestMonitorObserverProjection`；前端 `wp19-monitor-desktop.test.tsx` 202/429 语义与容量提示；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-19 前端](wp-19-frontend.md) | G+F | 未验证真实服务并发容量竞争、429/Retry-After 与采集管线；202 的真实投递/采集结果未知。 |
| INV-029 | WP-17 / WP-19 | 撤权后旧快照、终态后迟到 active 或 seq 溢出：不泄漏/不复活/不回绕。 | `TestIndependentAxesFailClosed`、`TestTerminalWithNoRepresentableNewContent`、`TestGrantAndBindingChanges`、`TestSourceCacheAndAuthorization`、`TestConcurrentReconciliation`、`TestGoldenLifecycle`、`TestMonitorObserverProjection`；前端 `wp19-monitor-desktop.test.tsx` exact UInt64 revision/sequence 与乱序丢弃；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md) | G+F | 未验证真实授权撤销、配置变更、服务端 sequence/revision 生成策略；实服 R 未做。 |
| INV-030 | WP-17 / WP-19 / 未来 WP-24 | APNs 410 重启后仍拒原 token；provider JWT 过期不废设备 token；sent 不证明设备收到。 | `TestDeliveryIsNotDeviceEvidence`、`TestPrivateProviderFailuresAreNotTokenCommands`；前端 `wp19-monitor-desktop.test.tsx` 对 `sent` / `submitted` 的“不代表设备已展示”提示；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-19 前端](wp-19-frontend.md) | G+F（均仅桌面 observer 侧投影/隐私反例） | 服务端 APNs 410/BadDeviceToken/ExpiredProviderToken 持久处理、provider JWT 更新、真实 APNs 推送、设备收到/展示全部未测；Windows 非 Apple 远推也没有任何证据。 |
| INV-031 | WP-17 / WP-18 / WP-19 | 无 Apple token 的桌面端不伪造 v1 注册；v2 无 binding 可建订阅，解绑不停止租约。 | `TestNoDesktopRegistrationAndStrictIntent`、`TestEveryDesktopAndMonitorMethodRequiresMainCaller`；前端 `wp19-monitor-desktop.test.tsx` 在 `can_create_session=true` 且桌面不支持时仍零创建按钮；[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[WP-19 前端](wp-19-frontend.md) | G+F（G/F 均仅 v1 桌面禁注册子集） | **WP-18 未实现**：v2 能力协商、无 binding 订阅、binding CAS、解绑不停止租约、旧客户端对照、服务 owner 批准与部署均待决；不能宣称非 Apple 完整远端订阅。 |
| INV-032 | WP-03 / WP-08 / WP-19 / P1 | 关共享、带邮箱/地址的原记录、重复深链 query：清/拒绝；深链不启动租约，通知只带固定文案+UUID。 | `TestDiagnosticMask`、前端 `wp08-vertical-slice.test.tsx` 诊断遮挡一致性、`wp19-monitor-desktop.test.tsx` 共享/通知/深链、`TestDesktopOnlyNavigatesAndPublishesCounts`、`TestColdLinkDoesNotStartMonitorRecovery`、`TestLoadingPendingMonitorJournalDoesNotChangeCredential`；[WP-03](wp-03-m0-4.md)、[WP-08](wp-08-frontend.md)、[WP-19](wp-19-desktop-monitor.md)、[wp-21 release](wp-21-windows-release.md) S9 | G+F+D（D 限定：M0-4 Windows 托盘合成恢复与固定文案通知 API 请求，以及 0.2.0 CDP 6/6 深链导航；应用内 Toast 不是系统通知展示证据） | 未做最终 EXE 的多屏 DPI/IME、系统通知权限拒绝/人工可见/点击、深链 OS 注册后冷启动、紧凑窗/共享真实展示、真实 Explorer 重启；后台 SendInput 快捷键矩阵未通过。 |
| INV-033 | WP-01 / WP-08 / WP-09 / WP-10 / WP-13 / WP-15 / WP-19 | 慢订阅溢出、重挂载、同 seq 重投：snapshot 对齐而非重复追加/发请求；旧 cancel 不结束新 op。 | `TestOverflowAndSnapshotWatchRace`、`TestEpochAnd100ConcurrentCancels`、`TestPacedWorkload`（WP-01 显式 `M0_PACED=1`）、`TestUnacknowledgedSendReleasesBridge`、`TestCAPSlowSnapshotResync`、`TestChatCheckpointStopAndContinuation`；前端 `operation-guard-and-store.test.ts`、`wp08-vertical-slice.test.tsx`、`wp10-cap-workspace.test.tsx`、`wp15-chat-workspace.test.tsx`、`wp19-monitor-desktop.test.tsx`；[WP-01](wp-01-m0-2.md)、[WP-09](wp-09-cap.md)、[WP-13](wp-13-chat-orchestrator.md)、[WP-15](wp-15-chat-frontend.md) | G+F+D（D 限定：M0-2 Windows WebView2 合成高频流/背压/取消；0.2.0 CDP 滚动/单实例只是宿主支持证据） | 未做最终整包 EXE 中连接/额度/CAP/聊天/监控多服务并发长流；未验证真实模型 SSE 乱序、实服网络抖动、系统资源回落或长时间运行。 |
| INV-034 | WP-00 / WP-03–WP-19 / completion | core 间接 import 壳或平台、渲染器直接请求 CPA：依赖门禁失败；展示层不能拥有业务凭据。 | `scripts/check-deps.sh --all-targets --strict` 多报告通过；`TestCAPMainPageOnly`、`TestEveryChatMethodRejectsForeignPage`、`TestEveryDesktopAndMonitorMethodRequiresMainCaller`、`TestNoCallerGetsNoRegistryAccess`；前端红线扫描与 `wp19-monitor-desktop.test.tsx` 零外部请求/Web Storage；[WP-00](wp-00-m0-1.md)、[WP-03](wp-03-m0-4.md)、[completion-baseline](completion-baseline.md) | G+F | 依赖守卫是静态/合成层证据；未在最终签名包中做运行时模块/导出面审计，也无 CI 持续门禁证据。跨目标 `go list`/编译不是宿主运行。 |
| INV-035 | 全部工作包 / WP-20 / WP-21 | 仅交叉编译、dry-run 或合成 fixtures：不得标注真机/推送/实服已通过。 | 各验收报告的边界声明：[m0-summary.md](m0-summary.md)、[WP-08](wp-08-frontend.md)、[WP-10](wp-10-cap-frontend.md)、[WP-15](wp-15-chat-frontend.md)、[WP-16](wp-16-migration.md)、[WP-17](wp-17-monitor-v1.md)、[WP-19](wp-19-desktop-monitor.md)、[frontend-redesign](frontend-redesign.md)、[wp-21 release](wp-21-windows-release.md)、[R 层结果](wp-21-r-layer-results.md)；本矩阵再次逐条限定 | 无技术层（元门禁，人工文档核查；不记为 G/F/D/R） | 无法由自动化测试完全证明“未夸大”；WP-21 发布前仍需人工复核所有用户可见文案、报告、README/release notes 与功能开关，确保 R06 失败、R09 未测、预览仅限 Windows 用户态隔离、iOS 迁移与监控 v2 缺口不写成通过。 |
| INV-036 | P2 / WP-21 | v1 首次打开先 `VACUUM INTO` 生成同目录 v1 备份；v1→v2 单事务提交，注入失败仍为 v1；未来版本拒绝且不改动；升级前后 FTS 命中一致。 | `TestMigrateV1ToV2`、`TestMigrateRollbackOnFailure`、`TestFutureVersionUntouched`、`TestFutureWALNotCheckpointed`；P6-3 隔离回滚演练见 [wp-21 release](wp-21-windows-release.md) S5；R01 见 [R 层结果](wp-21-r-layer-results.md) | G+D+R（D 限定：隔离副本 v1→v2、旧版拒绝 v2 且 SHA-256 不变、备份恢复；R 限定：真实库 post-upgrade v2 状态、计数与 v1 备份聚合一致） | R01 没有执行或回放 1→2 升级，也不证明逐字节 transcript 等价；未做物理断电/介质故障/大库性能 benchmark；用户人工确认真实库内容未做。 |
| INV-037 | P2 / WP-21 | 重新生成先无损归档同一用户消息下终态助手回复；只有尾部终态且非生成中可切换，早期版本只读；提示词/FTS 只用 active 版本，编辑截断清理版本与孤儿附件。 | `TestReplyVersionsRoundTrip`、`TestConversationOrganization`、`TestRegenerateSelectThenSendUsesOnlySelectedVersion`、`TestChatOrganizationDuringGeneration`、`TestUpdateSettingsIsVersionedAndLeavesTranscript`、`TestChatUpdateSettingsAppliesToNextRequestOnly`；前端 `reply-versions.test.tsx`、`conversation-organize.test.tsx` | G+F | **R06 FAIL** 使真实重生、版本切换、置顶/文件夹链未执行；未做最终 WebView2 人工版本切换/键盘 IME 巡检。 |
| INV-038 | P3 / WP-21 | 图片只能经宿主原生 picker 进入；渲染器零 file input/拖放/路径/字节；超限、伪造、损坏、解码炸弹、句柄过期/重放/跨窗口/跨会话/跨 epoch 均拒绝且零推理请求；接受图重编码为无 EXIF JPEG 并外置持久化。 | `TestImageSanitization`、`TestImagesCancelWaitingForSlot`、`TestImageBatchAtomicScopeAndExpiry`、`TestImageCommandsAndNativeExport`；前端 `composer-attachments.test.tsx`；R08 见 [R 层结果](wp-21-r-layer-results.md) | G+F+R（R 限定：合成红色 PNG 经生产 sanitize/registry，真实视觉模型识别，主 JPEG/缩略图无 EXIF，外置字节一致） | 未做真实用户文件选择框、真实带 EXIF 照片、拖放攻击或最终 EXE 原生 picker 人工验收；R08 直接登记 sanitized bytes，不证明完整宿主 picker 链路。 |
| INV-039 | P3 / WP-21 | 渲染器不直接导航、不调 `window.open`；仅 http/https 且 host/长度/字符合法才进确认；拒绝/取消/错误零 `OpenExternal`；确认框默认取消且同时至多一个。 | `TestExternalLinks`、`TestExternalLinkRequiresPositiveNativeConfirmation`；前端 `offline-markdown.test.tsx` 零可导航 `<a>`、点击走 `DesktopBridgePort.openExternalLink` 且无 `window.open`；[wp-21 release](wp-21-windows-release.md) S7 | G+F | 未做最终 Windows EXE 中真实原生确认框、系统浏览器启动、恶意 URL 手工矩阵或 OS 级 click 验收；无 R。 |
| INV-040 | P4 / WP-21 | HTML/SVG/Mermaid 预览入口是发布门禁而非编译开关：产品私有资产、独立隔离控制器、零桥接、`_22` 全来源拦截、反 SSRF broker 与完整正负逃逸矩阵 100% 通过才开放；任一缺失/失败/未运行则只显示源码+复制。 | `TestPreviewPreflightSTA`、`TestPreviewPreflightProductLoader`、`TestPreviewIsolationMatrix`；`TestNativeControllerReadback`、`TestBrokerDenyBeforeDial`、`TestBrokerRebinding`、`TestBrokerTLSAndRedirect`；`TestArtifactIndex`、`TestArtifactTitles`、`TestReadArtifactScope`；`TestPreviewUnauthorized`、`TestPreviewAuthorized`、`TestPreviewUnavailable`；[adr-006-preview-matrix.md](adr-006-preview-matrix.md)；前端 `artifact-preview.test.tsx`、`offline-markdown.test.tsx`、`wp15-chat-workspace.test.tsx`；[wp-21 release](wp-21-windows-release.md) S8 | G+F+D（D 限定：Windows previewmatrix 退出 `0`，12/12 真实 WebView2 场景通过；非 Windows 不支持） | 未做内核态 WFP/eBPF 证据、主动恶意 exploit 样本、service worker/WebSocket 持久性专项、长时浸泡、安装后新版 `/S` 与便携包 preview 冒烟重测；macOS/Android 仍 `supported=false`。 |

## 3. 阶段缺口与文档/证据风险

1. **R 层仍是部分而非空，但不能夸大。** 当前仅有 R01–R05、R07、R08 的窄子集；R06 OpenAI 文本链失败，R09 搜索与 QuotaMonitor 未测。任何“实服全链路已验收”的说法都违反 INV-035。
2. **最终 Windows 0.2.0 preview 构建仍待人工签发。** 自动 G/F 门与 `build-release.ps1` 已通过并生成包含 `preview/` 资产的新安装包/便携包；但旧候选的 `/S` 安装/卸载、隔离回滚、8/9 CDP、1 分钟 soak 与部分 R 层结果不能自动签发新二进制。微软拼音 IME、多屏 DPI、系统通知显示/点击/权限、托盘人工操作、完整交互快捷键、完整 30 分钟浸泡、15 分钟 R 层浸泡和新版安装后 preview 冒烟均未闭环。
3. **ADR-006 v2 仅在 Windows `amd64` 开放。** 当前合规状态是：Windows 资产/进程/网络/生命周期门禁全部通过时可交互预览；不得把 STA 预检、CSP、源码展示、前端静态扫描或 browser flags 单独写成隔离通过，也不得把用户态隔离夸大为内核态 WFP。macOS/Android 与非门禁环境仍仅源码+复制。
4. **WP-16 仅是格式/导入器就绪。** 没有 iOS 导出器 PR、真实导出包、条数/关系/哈希对账或用户同意流程；发布文案不能说“已支持 iOS 迁移”。
5. **WP-17/WP-18 边界。** Windows 当前仅有 v1 capabilities/授权缓存/对账与控制 observer 的合成客户端证据；没有 v2 服务 owner、协议批准、部署或非 Apple 远推。R09 对监控实服为 NOT_TESTED。
6. **M0 未关闭项仍是发布风险。** M0-1 同窗热重载未闭环；M0-3 已否决 `mygo` 高层第二窗，但 ADR-006 v2 双进程宿主是后续独立实现；M0-4 通知显示/权限/点击、真实 Explorer 重启与完整凭据链路未闭环。这些可在缩减范围被用户明确批准后改变发布范围，但不能静默降级。
7. **WP-04 文档缺口已修正。** `docs/CONTRACTS.md` §6 与 [wp-04-fixtures.md](wp-04-fixtures.md) 现在一致记录 fixture 导入、脚本门禁和 Go 消费测试；但 TS 侧仍无 fixture 消费者，监控服务端不在本仓库。
8. **D 层均为窄范围。** 可合法标 D 的行已在 §1.2 列出；P5-3、CDP 窗口/主题/滚动/单实例与 soak 不得扩展为完整安装包、多屏/IME/通知/视觉/性能/物理断电验收。

## 4. WP-21（Windows 首发验收门）待人工/获准环境补齐清单

按发布阻断优先级排序；以下每一项都需要用户授权、真机人工签发或外部 owner 决策，不能由本矩阵或合成测试替代。

### P0 — 不补则只能交付候选，不能首发

1. **人工 GUI 验收清单**：按 [wp-21-manual-checklist.md](wp-21-manual-checklist.md) 填写微软拼音 IME、125%/150% DPI 与跨屏拖动、系统通知实际弹出/点击/权限拒绝、托盘隐藏/恢复/退出/Explorer 重启、视觉 sanity。执行方不得代填。
2. **完整交互快捷键与 OS 级输入**：后台 shell 的 `SendInput` 前台拒绝使 0.2.0 CDP `keyboard` 项未通过；需在前台人工或受控自动化环境重跑 7 个快捷键及 Esc 行为。
3. **OpenAI 文本链 R06 重测**：在上游无 429 的获准窗口重跑短文本完成、停止、续写、重新生成、版本切换、Markdown 导出、置顶与文件夹链；失败或未测均不得标 R。
4. **长时间稳定性**：补 30 分钟隔离 soak 与 15 分钟真实 profile R 层 soak，记录内存/句柄/GDI/进程残留；1 分钟 smoke 不能替代。
5. **发布签名/分发决策**：0.2.0 默认未签名、无自动更新；若首发承诺签名或更新渠道，需另行授权并实机验证。

### P1 — 若首发文案或功能清单包含，则必须先补；否则必须显式列为不支持

6. **新版安装/便携包 preview 冒烟与决策复核**：ADR-006 v2 矩阵已通过，但当前二进制尚未做新版 `/S` 安装卸载后 preview 冒烟、便携包解包冒烟、长时 preview 浸泡或人工视觉验收；若首发文案包含交互预览，必须先补这些当前二进制证据，否则只可按“候选构建中门禁通过”描述。
7. **iOS 导出器 PR 与真实迁移 R 门禁**：需源端导出器独立 PR、版本化逻辑包实现、真实或获授权样本；按 counts/relations/digests/history 对账。
8. **QuotaMonitor v2 服务 owner、协议与部署决策**：未部署 v2 时 Windows 只能标 v1 observer 受限能力；不得宣传完整远端订阅。
9. **搜索与 QuotaMonitor live R 层**：R09 当前因未配置 NOT_TESTED；若首发包含搜索或监控，需要配置获准测试凭据/实例后重测。
10. **非 Apple 远推/小组件通道路径**：Windows WNS/Widgets、后续 macOS APNs/WidgetKit、Android FCM/App Widget 分别需要服务商、权限、凭据与真机/设备展示证据；当前无任何此类证据。

### P2 — 发布质量与运营补强

11. **真实 picker/外链/视觉图片链路人工矩阵**：原生图片选择框、真实带 EXIF 图片、拖放拒绝、外链确认框与系统浏览器行为需在最终 EXE 中人工验收。
12. **发布文案与隐私审计**：人工核对 README、release notes、UI 文案、诊断导出与日志，确认不泄露秘密、不夸大能力、不把“不支持/未验证/失败”写成“通过”。

## 5. 本矩阵本次做了 / 未做的事

本次做了：

- 读取并对照 `docs/CONTRACTS.md` §6 的 INV-001–INV-040、`wp-21-r-layer-results.md`、`adr-006-preview-matrix.md`、`frontend-redesign.md`、`wp-04-fixtures.md` 与当前测试文件 inventory。
- 重新执行 `scripts/verify-fixtures.ps1`，退出码 `0`，5/5 fixtures 与 `MANIFEST.json` 匹配。
- 重新执行 `CGO_ENABLED=0 go test -count=1 ./...`、前端 Vitest（33 files / 196 tests passed）与 previewmatrix 套件，均退出 `0`。
- 用脚本静态核对本矩阵与 `docs/CONTRACTS.md` 中引用的每个 Go `Test...` 名称均能在仓库 `*_test.go` 的真实顶层测试函数中找到：**167/167 存在，0 个伪造或缺失名称**；矩阵仍为连续 INV-001–INV-040 共 40 行，按证据列重新计数为 **G 39/40、F 33/40、D 9/40、R 9/40**。

本次未做：

- 未重新运行 `go test -race`、前端 typecheck/build/lint、双次 `mygo generate`、`build-release.ps1`、桌面宿主程序、安装/卸载或任何实服请求；这些只索引实现提交与发布记录中的既有门禁。
- 未修改代码、测试、脚本或 `testdata/`；未执行 `git add/commit/push`。
- 未补跑 R06、R09、完整 30 分钟 soak、人工 GUI checklist、新版 `/S` 安装后 preview 冒烟或长时 preview 浸泡；这些仍是 WP-21 待补项。
