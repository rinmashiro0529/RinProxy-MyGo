# RinProxy · MyGo (`CPA Quota`)

[English](README.md) | **简体中文**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg)
![React](https://img.shields.io/badge/React-19-61DAFB.svg)
![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-4B5563.svg)

基于纯 Go（生产 `CGO_ENABLED=0`）、[MyGo](https://github.com/egoist/mygo) 与 React 19 构建的单二进制桌面级 **AI 对话工作台**、**本机 `:8317` AI 聚合代理网关** 与 **多账号额度及服务控制台**。

---

## 核心能力

### 1. 双模式桌面工作台（`对话 ⇄ 控制台`）

- **对话工作台（`对话`）**
  - **低抖动流式输出与可控思考块**：基于 16 ms 帧合并的 `WatchDelta` 增量流与前缀冻结离线 Markdown（内置本地 KaTeX 公式与 Shiki 代码高亮）；长思考（`think`）默认限高内滚自动跟底，收起时自动卸载重型 DOM 并即时回收虚拟列表高度。
  - **双模型对比（`双模型对比`）**：复用当前已绑定的对话服务连接并发请求两个模型，支持按提供商分组检索模型、双栏独立调节思考强度（`自动` / `关闭` / `最低` 至 `超高`），并可一键采纳任一回复继续单聊。
  - **联网搜索与断网沙箱预览**：内置 5 家搜索服务商（快速 / 深度检索模式）、零宿主机路径暴露的图片粘贴与拖拽暂存池，以及独立子进程 HTML / SVG / Mermaid 离线预览沙箱（`--cpa-preview-helper`，默认阻断一切外网连接）。
- **控制台（`控制台` —— 4 个一级页面 + 右侧统一 `详情面板`）**
  - **额度与账号（`额度与账号`）**：实时查看多账号额度消耗节奏、5 小时 / 周度重置窗口、429 冷却倒计时与多平台账号接入状态。
  - **用量与日志（`用量与日志`）**：多时间窗 Token 与费用趋势分析（ECharts 交互图表 + 模型明细）、游标分页调用日志，以及可选的 `XChaCha20-Poly1305` 本地加密请求录制（支持一键密码学销毁）。
  - **本机代理（`本机代理`）**：内置兼容 OpenAI / Anthropic 协议的本机回环网关（默认 `127.0.0.1:8317`，Windows 下若遇 WinNAT 端口保留自动回退至 `127.0.0.1:18317`），提供一键复制客户端接入配置、带速率与预算上限的虚拟密钥、模型路由干跑测试，以及统一本地 `/mcp` 工具权限治理（默认只读，需经原生弹窗确认才开放 15 分钟临时写权限）。
  - **服务管理（`服务管理`）**：统一管理 `1 台本机 + N 台远端` `/v8/management/*` CPA 服务节点，内置只读安全锁、上游提供商路由检视与经确认的配置变更闭环。

### 2. 单二进制多角色形态与低占用托盘驻留

- **单一可执行文件，四种运行角色**：桌面客户端（`CPA Quota`）、无头本机代理网关（`--gateway` / `cpa gateway`）、断网预览沙箱辅助进程（`--cpa-preview-helper`）以及零环境变量污染的 CLI 启动器（`cpa status`、`cpa claude`、`cpa codex`、`cpa gemini`、`cpa opencode`、`cpa run`）。
- **`< 35 MB` 零 WebView2 后台驻留**：托盘可用时，关闭主窗口 3 秒后自动释放全部 WebView2 进程（Windows 空闲时 `0` 个 `msedgewebview2.exe`，私有工作集 `< 35 MB`），同时保持本机代理、原生 `328px` 托盘状态面板与 `Alt+Space` 快捷面板毫秒级唤醒；右键托盘选择「退出 CPA Quota」即可安全排空并彻底退出进程。
- **原生凭据隔离**：服务管理密钥、对话调用密钥与联网搜索密钥均通过原生 `mygo/ui` 安全窗口采集，绝不经过 WebView 网页输入框或 `localStorage`，统一存入操作系统凭据保险箱（Windows DPAPI / macOS Keychain / Linux Secret Service + Argon2id 硬件绑定回退）。

---

## 快速上手与源码构建

### 环境要求

- **Go** `1.27+`（生产构建启用 `CGO_ENABLED=0`）
- **Node.js** `>= 22.18.0` 与 **pnpm** `12+`
- **MyGo CLI**（`v0.10.0`，与 `go.mod` 及 `./third_party/mygo-patch` 对应）
- **系统 WebView 运行时**：Windows 10/11 需 WebView2（Windows 11 已预装），Linux 需 WebKitGTK，macOS 使用系统 WKWebView

### 1. 安装依赖与运行门禁测试

```bash
# 安装前端依赖
pnpm --dir frontend install

# 运行前端设计系统与平实文案门禁（15 条 AST + OKLCH 规则）、类型检查与单元测试
pnpm --dir frontend lint:design
pnpm --dir frontend typecheck
pnpm --dir frontend test

# 运行 Go 全部测试套件
go test ./cmd/... ./internal/... ./tests/...
```

在 Windows PowerShell 下可运行跨平台依赖红线与契约快照校验：

```powershell
.\scripts\check-deps.ps1 -AllTargets -Strict
.\scripts\verify-fixtures.ps1
```

*（Linux / macOS 下对应执行 `./scripts/check-deps.sh --all-targets --strict` 与 `./scripts/verify-fixtures.sh`。）*

### 2. 本地开发联调

```bash
mygo dev
```

### 3. 编译桌面应用与发布产物

```bash
# 打包前端静态资源并编译独立桌面可执行文件至 build/
pnpm --dir frontend build
CGO_ENABLED=0 mygo build
```

如需构建完整的 Windows `amd64` 发行包（NSIS 每用户安装包 + 便携版 `.zip` + 自动复核的 `SHA256SUMS.txt`），请参阅 [发布与打包说明](docs/RELEASE.md)：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release\build-release.ps1
```

### 4. 无头代理与 CLI 用法

编译后的同一二进制无需启动桌面窗口即可作为无头本机代理和命令行工具启动器使用：

```bash
# 启动无头本机回环代理网关（默认监听 127.0.0.1:8317）
cpa gateway --addr 127.0.0.1:8317

# 查看本机代理运行状态与监听地址
cpa status

# 查看、开启、关闭或一键密码学销毁本地加密请求录制
cpa flight-recorder <status|on|off|shred>

# 在不污染全局配置的前提下，将本地 AI 编程工具接入本机代理启动
cpa claude
cpa codex
cpa gemini
cpa opencode
```

---

## 架构与工程约束速览

- **双 SQLite WAL 本地数据库（`modernc.org/sqlite` 纯 Go 实现）**：
  - `<DataDir>/chat.db`（Schema v5）：消息有向无环图（DAG）、多版本回复切换、双模型对比同源分组（`arena_group_id`）、离线全文检索及 5 张 `STRICT` `control_*` 控制面表。
  - `<DataDir>/telemetry.db`：`GroupCommitWriter`（`4096` 队列反压）、`noOverlap` 精确成本投影、双遍敏感字段脱敏，以及 `XChaCha20-Poly1305` AEAD 加密请求录制。
- **高吞吐本机回环网关（Relay Edge）**：
  - `16 MiB` `SlabBuffer` + 流式 `jsontext.Decoder` 扫描器、同构上游零拷贝透传（Raw Passthrough）/ 异构协议自动转换、`PublishBarrier` 单预算重试（`MaxTotalAttempts=4`）与 64 分片缓存行对齐 `BudgetLedger`（`Tier 0/1` 硬上限 `fail_closed`）。
- **核心层零平台耦合红线**：
  - `internal/core/...` 严禁直接或传递依赖 `mygo`、`internal/platform`、`third_party`、`golang.org/x/sys`、`CLIProxyAPI/v8` 或 `golang.org/x/crypto`，由 `scripts/check-deps` 跨三平台强制校验。
- **14 个强类型 IPC 服务（`mygo.Bind`）**：
  - 绑定 `Preview`、`System`、`Operations`、`Connection`、`Quota`、`CAP`、`CPAAdmin`、`Chat`、`WebSearch`、`Desktop`、`Preferences`、`Gateway`、`Fleet`、`MCP`，前端通过五元组 `BigInt` `StreamWatermarkEnvelope` 保障跨节点流状态严格单调。

---

## 平台验证矩阵（`INV-035` 真实性披露）

我们严格区分「物理真机 / 内核运行验证」与「交叉编译 + 静态门禁验证」，未在对应硬件运行的能力绝不虚标为已验收：

| 目标平台 | 验证级别 | 已实测通过项 | 未运行项与诚实边界 |
| --- | --- | --- | --- |
| `windows/amd64` | **物理真机实测通过** | Win32 DPAPI Journal-First 幂等凭据迁移；关主窗 `0` 个 `msedgewebview2.exe` 且空闲内存 `< 35 MB`；NTFS Junction/符号链接 `0` 字节拦截与宿主机拖拽附件池；原生 `mygo/ui` 确认/密钥框与零轮询托盘面板；WebView2 13 项预览沙箱逃逸矩阵（`0` 回环逃逸）；孙进程树收割（`21.8 ms`）；回环 TCP 对端 PID/SID 防混淆代理校验。 | 外部发布 Authenticode 代码签名与安装包长时浸泡测试待正式签名发版阶段执行。 |
| `linux/amd64` | **Linux 内核实测通过** | 全仓 Go 包 `CGO_ENABLED=1 go test -race` 全绿；Unix 凭据库权限（`0600`/`0644`/符号链接防护/Argon2id）全绿；`CLONE_NEWUSER\|CLONE_NEWNET` 预览沙箱断网隔离实测 `ENETUNREACH`（`host accepted=0`）；进程组收割（`4.75 ms`）；无头 `/mcp` 快拒（`p99 < 50 µs`）；前端 `taste-gate` + `vitest` + `vite build` 及 6 目标 `CGO_ENABLED=0` 构建全绿。 | Linux 物理桌面环境下的 WebKitWebView 视觉交互尚未在物理桌面运行。 |
| `windows/arm64` | **交叉编译 + 静态依赖门禁** | `CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。 | **未在 ARM64 Windows 物理真机运行**；预览沙箱在完成真机 13 项逃逸矩阵验证前保持 `Supported() == false` 安全关闭。 |
| `darwin/arm64`、`darwin/amd64` | **交叉编译 + 静态依赖门禁** | `CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。 | **未在 macOS 物理真机运行**；原生 GUI、Keychain 与 `WKContentRuleList` 预览沙箱待 macOS 物理真机验收。 |
| `linux/arm64` | **交叉编译 + 静态依赖门禁** | `CGO_ENABLED=0` 生产交叉编译与 `check-deps --all-targets --strict` 通过。 | **未在 ARM64 Linux 物理真机运行**；ARM64 内核 `unshare` 沙箱与桌面运行待物理真机验收。 |

---

## 文档阅读导航

| 主题 | 文档路径 | 语种 |
| --- | --- | --- |
| 发布产物、安装版与便携版数据目录、签名接入与安全回滚 | [docs/RELEASE.md](docs/RELEASE.md) · [docs/en/RELEASE.md](docs/en/RELEASE.md) | 简体中文 & English |
| 目录蓝图、双 SQLite 边界、14 服务 IPC 契约与平台矩阵 | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 简体中文 |
| 架构决策记录（`ADR-001`–`ADR-019`） | [docs/ADR.md](docs/ADR.md) | 简体中文 |
| 业务合同、协议细节、`/mcp` 权限治理与不变量（`INV-001`–`INV-064`） | [docs/CONTRACTS.md](docs/CONTRACTS.md) | 简体中文 |
| Phase 0–5 工程路线图与历史工作包依赖关系 | [docs/ROADMAP.md](docs/ROADMAP.md) | 简体中文 |
| 源基线参考规范与历史阶段验收归档 | [docs/source-extract/01-core-quota-cap.md](docs/source-extract/01-core-quota-cap.md) · [docs/source-extract/02-chat-monitor-platform.md](docs/source-extract/02-chat-monitor-platform.md) · `docs/verification/` | 简体中文（历史归档） |

---

## 开源许可

本项目基于 [MIT License](LICENSE) 开源发布。
