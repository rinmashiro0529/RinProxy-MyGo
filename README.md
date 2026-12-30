# CPA Quota · MyGo

跨平台本机 `:8317` 零驻留 AI 聚合中转枢纽、远端 `/v8/management/*` 多节点联邦治理台与原位可穿透开发者 AI Studio。源基线为早期 iOS 参考实现的 `main` 快照 **`33691651160feefb4df4cd1cd00ac1f507b7f2ee`**；在保留核心安全、额度和 CAP 账务契约的基础上，`feat/nextgen` 演进为 `1A+` 单二进制混合架构（详见 [ADR](docs/ADR.md) `ADR-015`–`ADR-019` 与 [CONTRACTS](docs/CONTRACTS.md) `INV-053`–`INV-064`）。

**当前状态（分支 `feat/nextgen`）：** 已完成 Phase 1–Phase 4 全量架构重构、双 SQLite WAL 底座、`:8317` `Relay Edge`、`/v8/management/*` 联邦控制面、`Studio ⇄ Nexus` Design System 2.0 工作台、统一本地 `/mcp` Hub、四平台零降级 `SecretStore` 与三端 `--cpa-preview-helper` 13 项断网预览沙箱，以及全链路高 ROI 回归门禁（`windows/amd64` 真机实测 + `linux/amd64` 云端内核 `-race` 与 6 目标 `CGO_ENABLED=0` 交叉构建）。原 `QuotaMonitor v1` 已按 `4B` 战略裁决物理移除（保留 `INV-027`–`INV-031`、`ADR-007` 空号不重排）。

## 产品与技术栈

- **工作空间（`5A-Refined` + Design System 2.0）**：顶层收敛为 **`Studio` 工作 ⇄ `Nexus` 控制**（共享唯一互斥左轨；Nexus 4 舱完整保留 CAP 10 时间窗账务与游标日志），配备 `40px` 顶栏（三维拓扑胶囊 + `SetContentProtection` 直播隐私护盾）、`1120/1104px` 与 `1600/1584px` 响应式迟滞、`CenterStage` `68ch` 居中零折行与 `Omni-Inspector` 四级方向性推退栈；全站遵循 OKLCH 7 级海拔（暗色中性面 `C <= 0.005`）、零过冲曲线 `cubic-bezier(0.19, 1, 0.22, 1)`、16 品牌本地 SVG 精灵表与 `frontend/scripts/taste-gate.mjs` 14 条 AST/CSS 硬门禁。
- **进程拓扑与原生触点（`1A+`）**：唯一可执行文件（生产 `CGO_ENABLED=0`），内置桌面宿主、`--gateway` 无头模式、`--cpa-preview-helper` 预览沙箱与零污染 `cpa` CLI。经受控 `third_party/mygo-patch` 实现 `DisablePageFileDrop: true` 与主窗关闭 3s 后 STA 释放 `b.env` + `K32EmptyWorkingSet`（Windows 空闲 0 个 `msedgewebview2.exe`、私有工作集 `< 35 MB`）；提供 `mygo/ui` 默认取消 L3 确认框、原生秘密框、隐藏零轮询 `328px` `TrayFlyout`、`< 5ms` `Alt+Space` 指令窗与 `DrainUpdater` 优雅排空更新。
- **数据面、控制面与 `/mcp` Hub（Go 1.27+ Core）**：
  - 双 SQLite WAL：`<DataDir>/chat.db`（Schema v5 Message DAG + 5 张 `STRICT` `control_*` 表）与 `<DataDir>/telemetry.db`（`GroupCommitWriter` `4096` 反压、`noOverlap` 成本投影、`64 MiB/24h` 双遍脱敏 + `XChaCha20-Poly1305` AEAD `FlightRecorder` 及共享库安全事务级 `CryptoShred`）。
  - `:8317` `Relay Edge`：`16 MiB` `SlabBuffer` + `jsontext.Decoder` 扫描器、同构 Raw Passthrough / 异构 Translator、`PublishBarrier` 单预算重试（`MaxTotalAttempts=4`）、`2A` 64 分片 `CacheLinePad` `BudgetLedger`（`Tier 0/1` `fail_closed`）与 `MicroHold`/`LoopBreaker`。
  - `/v8/management/*` 联邦控制面：`1 Local + N Remote` `NodeRegistry`、Journal-First 幂等迁移、双车道协调器（`LaneInteractive=4`/`LaneBulk=2`）、回环 `DialContext` 防 `hosts` 劫持、`netguard` 离线容错防 Rebinding、10-Provider `subauth`、双独立证据 `Change Plan` 与同源只读 `EvaluateRouteDryRun`。
  - 统一本地 `/mcp` Hub：`@builtin/websearch`、`stdio` 进程树收割（`< 2s`）与 `Streamable HTTP`；三时钟物理分离（`2m` L3 / `330s` Studio 审批 / `<=15m` 写租约）、外部无头 `/mcp` `< 50 µs` 无锁快拒与宿主独占 `cpa mcp grant` 防混淆代理。
  - 依赖红线：`internal/core/...` 严禁直接或传递依赖 `mygo`、`internal/platform`、`third_party`、`golang.org/x/sys`、`CLIProxyAPI/v8` 或 `golang.org/x/crypto`（由 `scripts/check-deps` `--all-targets --strict` 校验）。
- **IPC 与前端**：`mygo.Bind` 绑定 **14 个业务 Service**（`Preview`、`System`、`Operations`、`Connection`、`Quota`、`CAP`、`CPAAdmin`、`Chat`、`WebSearch`、`Desktop`、`Preferences`、`Gateway`、`Fleet`、`MCP`），TS 客户端由 `mygo generate` 幂等生成；前端基于 React 19、TypeScript、Vite、Tailwind CSS v4、Zustand（`BigInt` 五元组 `StreamWatermarkEnvelope` + `16ms` `ChatDeltaFrame`）、本地 KaTeX / Shiki / ECharts 与 `@tanstack/react-virtual`。

## 平台验证矩阵（`INV-035` 真实性披露）

|目标平台|验证级别|已实测通过项|未运行项与诚实门禁|
|---|---|---|---|
|`windows/amd64`|**物理真机实测通过**|Win32 DPAPI Journal-First 幂等迁移（`T11`）；关主窗 0 `msedgewebview2.exe` 且空闲私有工作集 `0.72 MB`（`< 35 MB`，`T20a`）；NTFS Junction/符号链接 `0` 字节拦截与附件池（`U17`）；`mygo/ui` L3 确认框与隐藏零轮询托盘（`U18a`/`U18b`）；真实 WebView2 13 项预览逃逸矩阵（`WebSocketLoopbackGateway` `TCPStateNew=0 && HTTPUpgradeHits=0`）；`T17` 孙进程树收割 `21.8ms`；`T19` `GetExtendedTcpTable` peer PID/SID 防混淆代理。|外部发布代码签名与安装包长时浸泡待发版阶段另行执行。|
|`linux/amd64`|**云端 Linux 内核实测通过**|全仓 Go 包 `CGO_ENABLED=1 go test -race` 全绿；`vault_unix_test.go`（`0600`/`0644`/symlink/`Argon2id`）与 `kek_linux_pure_test.go` 全绿；`helper_linux_test.go` `CLONE_NEWUSER\|CLONE_NEWNET` 实测 `ENETUNREACH`（`host accepted=0`）；`T17` 进程组收割 `4.75ms`；`T18` 无头 `/mcp` 快拒 `p99 < 50 µs`；前端 `taste-gate` + `vitest` + `vite build` 与 6 目标 `CGO_ENABLED=0` `mygo build` 全绿。|Linux 物理桌面 WebKitWebView 渲染交互未在物理桌面运行。|
|`windows/arm64`|**交叉编译 + 静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**；预览沙箱经 `windowsARM64MatrixVerified = false` 保持 `Supported() == false`，直至完成真机 13 项逃逸矩阵验证。|
|`darwin/arm64`、`darwin/amd64`|**交叉编译 + 静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**；原生 GUI、Keychain 与 `WKContentRuleList` 运行时待 macOS 物理真机验收。|
|`linux/arm64`|**交叉编译 + 静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**；ARM64 内核 `unshare` 与桌面运行待物理真机验收。|

## 阅读顺序

|要回答的问题|文档|
|---|---|
|为什么这样选？何时换方案？|[架构决策记录](docs/ADR.md) — `ADR-001`–`ADR-019`（含 `ADR-006 v3`、`ADR-011 v2`、`ADR-007` 废弃记录）|
|任务在哪里运行？谁能写状态？|[架构与 IPC](docs/ARCHITECTURE.md) — 目录蓝图、双 SQLite 边界、14 服务 IPC 契约与平台验证矩阵|
|什么结果算正确？|[业务合同与不变量](docs/CONTRACTS.md) — 协议、双库、`/mcp` Hub 与 `INV-001`–`INV-064` 必测反例|
|从哪里开工？哪些需要批准？|[Phase 0–5 路线图](docs/ROADMAP.md) — 历史工作包、依赖、验收等级与决策项|
|依据的源行为在哪里？|[连接、额度、CAP](docs/source-extract/01-core-quota-cap.md) · [聊天、存储、监控与平台](docs/source-extract/02-chat-monitor-platform.md) — 锁定 SHA 的只读提取件，不是实服验收报告|
