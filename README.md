# RinProxy · MyGo (`CPA Quota`)

**English** | [简体中文](README.zh-CN.md)

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg)
![React](https://img.shields.io/badge/React-19-61DAFB.svg)
![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-4B5563.svg)

A single-binary desktop **AI Chat Workbench**, **Local `:8317` AI API Proxy**, and **Multi-Account Quota & Server Console** built with pure Go (`CGO_ENABLED=0`), [MyGo](https://github.com/egoist/mygo), and React 19.

---

## Highlights

### 1. Dual-Mode Desktop Workbench (`Chat ⇄ Console`)

- **Chat Workbench (`对话`)**
  - **Low-Jitter Streaming & Bounded Reasoning**: 16 ms coalesced incremental `WatchDelta` streaming with prefix-cached offline Markdown (KaTeX + Shiki), bounded auto-scrolling reasoning (`think`) blocks, and full DOM unmount height recovery on collapse.
  - **Side-by-Side Model Comparison (`双模型对比`)**: Run two models concurrently on the active service connection with searchable grouped model pickers, per-lane reasoning effort (`Auto`, `Off`, `Minimal` to `XHigh`), and one-click adoption into single-chat.
  - **Web Search & Isolated Artifact Preview**: 5-provider web search (`Quick` and `Agent` modes), zero-path host image paste/drop staging, and an out-of-process offline HTML/SVG/Mermaid preview sandbox (`--cpa-preview-helper`) with network egress blocked by default.
- **Console (`控制台` — 4 Focused Views + Unified Details Panel)**
  - **Quotas & Accounts (`额度与账号`)**: Real-time multi-account quota pace, 5-hour / weekly reset windows, 429 cooldown tracking, and multi-provider credential management.
  - **Usage & Logs (`用量与日志`)**: Multi-window token & cost analytics (interactive ECharts trends and model breakdowns), cursor-paginated request logs, and optional `XChaCha20-Poly1305` AEAD local request recording (`FlightRecorder`) with one-click cryptographic shredding.
  - **Local Proxy (`本机代理`)**: Embedded loopback OpenAI/Anthropic-compatible API proxy (`127.0.0.1:8317`, automatically falling back to `127.0.0.1:18317` on Windows if WinNAT reserves `:8317`), one-click client snippets, scoped virtual keys with rate/budget caps, route dry-run testing, and unified local `/mcp` Hub governance (read-only by default; explicit 15-minute temporary write leases).
  - **Server Management (`服务管理`)**: Manage `1 Local + N Remote` `/v8/management/*` CPA servers with a read-only safety lock, provider routing inspection, and native-confirmed configuration changes.

### 2. Single-Binary Runtime & Zero-Bloat Tray Footprint

- **One Binary, Four Roles**: Desktop GUI (`CPA Quota`), Headless Proxy (`--gateway` / `cpa gateway`), Artifact Preview Helper (`--cpa-preview-helper`), and zero-pollution CLI launcher (`cpa status`, `cpa claude`, `cpa codex`, `cpa gemini`, `cpa opencode`, `cpa run`).
- **`< 35 MB` Idle Resident Memory**: Closing the main window releases the WebView2 runtime after 3 seconds (`0` lingering `msedgewebview2.exe` processes on Windows) while keeping the loopback proxy, native `328px` tray dashboard, and `Alt+Space` quick launcher instant-on.
- **Native Secret Hygiene**: Management keys, dialogue inference keys, and search API keys never enter WebView `<input>` fields or `localStorage`. All secrets are collected through native `mygo/ui` dialogs and stored in OS credential vaults (Windows DPAPI, macOS Keychain, or Linux Secret Service with hardware-bound Argon2id fallback).

---

## Quick Start & Build from Source

### Prerequisites

- **Go** `1.27+` (`CGO_ENABLED=0` for production builds)
- **Node.js** `>= 22.18.0` and **pnpm** `12+`
- **MyGo CLI** (`v0.10.0`, matching `go.mod` / `./third_party/mygo-patch`)
- **Platform WebView Runtime**: WebView2 on Windows 10/11 (pre-installed on Windows 11), WebKitGTK on Linux, WKWebView on macOS

### 1. Install Frontend Dependencies & Run Verification Gates

```bash
# Install frontend workspace dependencies
pnpm --dir frontend install

# Run design-system & terminology gate (15 AST + OKLCH rules), TypeScript check, and unit tests
pnpm --dir frontend lint:design
pnpm --dir frontend typecheck
pnpm --dir frontend test

# Run Go architecture boundary checks and test suites
go test ./cmd/... ./internal/... ./tests/...
```

On Windows PowerShell, you can also run the cross-target dependency and contract fixture gates directly:

```powershell
.\scripts\check-deps.ps1 -AllTargets -Strict
.\scripts\verify-fixtures.ps1
```

*(On Linux / macOS: `./scripts/check-deps.sh --all-targets --strict` and `./scripts/verify-fixtures.sh`.)*

### 2. Development Mode

```bash
mygo dev
```

### 3. Build Desktop Application / Release Package

```bash
# Build frontend static bundle and compile standalone desktop executable into build/
pnpm --dir frontend build
CGO_ENABLED=0 mygo build
```

For a full Windows `amd64` release bundle (NSIS per-user installer + portable `.zip` + verified `SHA256SUMS.txt`), see [Release & Packaging Guide](docs/en/RELEASE.md):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release\build-release.ps1
```

### 4. Headless Proxy & CLI Usage

The compiled executable also runs as a headless local API gateway and CLI tool launcher without opening a GUI window:

```bash
# Start headless loopback API proxy (defaults to 127.0.0.1:8317)
cpa gateway --addr 127.0.0.1:8317

# Check local gateway health and active listener status
cpa status

# Inspect, enable, disable, or cryptographically shred local request recording
cpa flight-recorder <status|on|off|shred>

# Launch coding CLI tools wired to the local proxy with an isolated session environment
cpa claude
cpa codex
cpa gemini
cpa opencode
```

---

## Architecture Overview

- **Dual SQLite WAL Storage (`modernc.org/sqlite`, pure Go)**:
  - `<DataDir>/chat.db` (Schema v5): Message DAG, multi-version replies, side-by-side comparison lineage (`arena_group_id`), full-text search, and `STRICT` `control_*` tables.
  - `<DataDir>/telemetry.db`: `GroupCommitWriter` (`4096` backpressure queue), non-overlapping cost projection, two-pass secret scrubbing, and `XChaCha20-Poly1305` encrypted `FlightRecorder` payloads.
- **High-Throughput Loopback Relay Edge**:
  - `16 MiB` `SlabBuffer` + streaming `jsontext.Decoder`, zero-copy Raw Passthrough for homogeneous upstreams, protocol translation for heterogeneous upstreams, `PublishBarrier` bounded retry (`MaxTotalAttempts=4`), and 64-shard cache-line-padded `BudgetLedger` (`fail_closed` on Tier 0/1 hard caps).
- **Strict Core Isolation**:
  - `internal/core/...` is forbidden from importing `mygo`, `internal/platform`, `third_party`, `golang.org/x/sys`, `CLIProxyAPI/v8`, or `golang.org/x/crypto`—enforced on `windows/amd64`, `darwin/arm64`, and `linux/amd64` by `scripts/check-deps`.
- **14 Typed IPC Services (`mygo.Bind`)**:
  - `Preview`, `System`, `Operations`, `Connection`, `Quota`, `CAP`, `CPAAdmin`, `Chat`, `WebSearch`, `Desktop`, `Preferences`, `Gateway`, `Fleet`, and `MCP`, paired with 5-tuple `BigInt` `StreamWatermarkEnvelope` synchronization in Zustand.

---

## Platform Verification Matrix (`INV-035` Honest Disclosure)

We strictly distinguish between physical runtime verification and cross-compilation / static gate verification:

| Target Platform | Verification Tier | Verified in Real Runtime / CI | Not Yet Run on Physical Hardware |
| --- | --- | --- | --- |
| `windows/amd64` | **Physical Hardware Verified** | Win32 DPAPI Journal-First migration; `< 35 MB` zero-WebView2 tray residency; NTFS junction/symlink `0`-byte block & host drop staging; native `mygo/ui` confirm/secret dialogs & zero-polling tray flyout; 13-vector WebView2 preview escape matrix (`0` loopback escapes); process-tree reaping (`21.8 ms`); loopback TCP peer PID/SID `/mcp` grant verification. | External Authenticode signing and long-haul installer soak tests are deferred to signed release distribution. |
| `linux/amd64` | **Linux Kernel Runtime Verified** | Full Go workspace `CGO_ENABLED=1 go test -race`; Unix vault permissions (`0600`/`0644`/symlink/Argon2id); `CLONE_NEWUSER\|CLONE_NEWNET` preview sandbox isolation (`ENETUNREACH`, `host accepted=0`); process-group reaping (`4.75 ms`); headless `/mcp` fast-reject (`p99 < 50 µs`); frontend `taste-gate` + `vitest` + `vite build` + 6-target `CGO_ENABLED=0` builds. | Interactive physical Linux desktop WebKitWebView visual QA. |
| `windows/arm64` | **Cross-Compiled + Static Gates** | `CGO_ENABLED=0` production cross-build and `check-deps --all-targets --strict` passed. | **Not yet run on physical ARM64 Windows hardware**; preview sandbox stays gated off (`Supported() == false`) until the 13-vector escape matrix is physically verified on ARM64. |
| `darwin/arm64`, `darwin/amd64` | **Cross-Compiled + Static Gates** | `CGO_ENABLED=0` production cross-build and `check-deps --all-targets --strict` passed. | **Not yet run on physical macOS hardware**; native GUI, Keychain, and `WKContentRuleList` preview sandbox await physical macOS verification. |
| `linux/arm64` | **Cross-Compiled + Static Gates** | `CGO_ENABLED=0` production cross-build and `check-deps --all-targets --strict` passed. | **Not yet run on physical ARM64 Linux hardware**; ARM64 `unshare` namespace sandbox and desktop GUI await physical verification. |

---

## Documentation

| Topic | Document | Language |
| --- | --- | --- |
| Release artifacts, installer vs. portable data layout, code signing & rollback | [docs/en/RELEASE.md](docs/en/RELEASE.md) · [docs/RELEASE.md](docs/RELEASE.md) | English & 简体中文 |
| Directory blueprint, dual-SQLite boundaries, 14-service IPC & platform matrix | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 简体中文 *(Engineering Reference)* |
| Architectural Decision Records (`ADR-001`–`ADR-019`) | [docs/ADR.md](docs/ADR.md) | 简体中文 *(Engineering Reference)* |
| Domain contracts, wire protocols, `/mcp` Hub & invariants (`INV-001`–`INV-064`) | [docs/CONTRACTS.md](docs/CONTRACTS.md) | 简体中文 *(Engineering Reference)* |
| Phase 0–5 engineering roadmap & work-package dependency graph | [docs/ROADMAP.md](docs/ROADMAP.md) | 简体中文 *(Engineering Reference)* |
| Baseline reference specifications & historical verification records | [docs/source-extract/](docs/source-extract/01-core-quota-cap.md) · `docs/verification/` | 简体中文 *(Historical Archive)* |

---

## License

Released under the [MIT License](LICENSE).
