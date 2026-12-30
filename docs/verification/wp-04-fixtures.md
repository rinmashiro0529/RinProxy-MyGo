# WP-04 共享契约 fixtures 核验记录

编制日期：2026-11-29。执行位置：本机 Windows（工作树 `<repo-root>`，分支 `feat/frontend-redesign`，`HEAD` = `485f4c50042c3a3d333bf375930960a7a4c190b2`）。本文件只记录本次实际执行的命令与观察到的输出；历史执行见文末“既有记录”。

证据等级：**G（Core 合成）**。fixtures 是锁定源 SHA 的合成向量，通过它们不代表任何真实 CPA、CAP 或 QuotaMonitor 服务已验收（INV-035）。

## 1. 来源与目录

- 源仓库 / 提交：`cpa-quota-baseline/ios-reference` @ `33691651160feefb4df4cd1cd00ac1f507b7f2ee`，源路径 `Tests/ContractFixtures/`。
- 目标目录：`testdata/contracts/v1/`，清单 `testdata/contracts/v1/MANIFEST.json`（记录源仓库、源提交，以及 5 个文件各自的 `source_path`、`size_bytes`、`sha256`）。
- 门禁脚本：`scripts/verify-fixtures.ps1`、`scripts/verify-fixtures.sh`。两者校验同一组条件：清单源仓库与源提交、恰好 5 条且文件名合法不重复、目录中无多余文件、每个文件的字节数和小写 SHA-256 与清单一致。

## 2. 门禁执行

### 2.1 PowerShell（Windows PowerShell 5.1.26100.9711）

命令（工作目录为仓库根目录）：

```text
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/verify-fixtures.ps1
```

退出码：`0`。原样输出：

```text
[OK] cpa-envelope-v1.json size=6523 sha256=82c48dc970b1b87eb912536977d17538419907dfb26a8a08efa6e7f53caaf207
[OK] monitoring-capabilities-v1.json size=579 sha256=2f3158c1da658317c4e9c6b8d85cb565cb97e9ac6c713697b6ca19ee6b744c64
[OK] monitoring-lifecycle-v1.json size=14324 sha256=026e76e3ecd38fb25aaf52dc886bbea757f758fdbc356dbd01b2085a9ccc89e5
[OK] monitoring-v1-session.json size=795 sha256=3c006eb9a28e963591cbd12b14bb9cc859718f6696d86a5b47491b8e7043dd93
[OK] quota-parity-v1.json size=1396 sha256=b851199c4afaf7e0bb1ee207067edef2ad9172c903b4804323ec03fe048848a3
[OK] all 5 contract fixtures match MANIFEST.json
```

### 2.2 Bash（Git Bash）

第一次执行 `bash scripts/verify-fixtures.sh`：退出码 `49`，无输出。原因是本机 `PATH` 中的 `python3` 解析到 `%LOCALAPPDATA%\Microsoft\WindowsApps\python3`（Microsoft Store 占位程序，单独执行 `python3 --version` 同样返回 `49`），脚本优先选用了它。这是本机环境问题，与 fixtures 内容无关；脚本未做任何修改。

第二次执行时仅对该次调用从 `PATH` 中去掉 `WindowsApps`，脚本回退到 `python`（Python 3.13.x）：

```text
PATH="$(echo "$PATH" | tr ':' '\n' | grep -v WindowsApps | paste -sd:)" bash scripts/verify-fixtures.sh
```

退出码：`0`。输出与 2.1 逐行一致：

```text
[OK] cpa-envelope-v1.json size=6523 sha256=82c48dc970b1b87eb912536977d17538419907dfb26a8a08efa6e7f53caaf207
[OK] monitoring-capabilities-v1.json size=579 sha256=2f3158c1da658317c4e9c6b8d85cb565cb97e9ac6c713697b6ca19ee6b744c64
[OK] monitoring-lifecycle-v1.json size=14324 sha256=026e76e3ecd38fb25aaf52dc886bbea757f758fdbc356dbd01b2085a9ccc89e5
[OK] monitoring-v1-session.json size=795 sha256=3c006eb9a28e963591cbd12b14bb9cc859718f6696d86a5b47491b8e7043dd93
[OK] quota-parity-v1.json size=1396 sha256=b851199c4afaf7e0bb1ee207067edef2ad9172c903b4804323ec03fe048848a3
[OK] all 5 contract fixtures match MANIFEST.json
```

## 3. fixture 与消费测试对照

消费者通过在 `internal/**`、`tests/**` 的 `*.go` 中搜索 fixture 文件名和 `testdata/contracts/v1` 路径确定，并逐个核对所在的顶层 `func Test...`。`monitoring-capabilities-v1` 另有一条间接路径：`internal/core/monitor/fixtures_test.go:131-139` 的测试辅助方法 `harness.discover()` 会把该 fixture 作为 `GET /v1/capabilities` 的响应排入队列，下表把调用 `discover()` 的测试也计为消费者。

| fixture | 大小 | SHA-256 | 消费测试（文件:函数起始行） |
|---|---:|---|---|
| `cpa-envelope-v1.json` | 6,523 B | `82c48dc970b1b87eb912536977d17538419907dfb26a8a08efa6e7f53caaf207` | `TestEnvelopeVectors`（`internal/core/transport/envelope_test.go:22`；断言恰好 28 个向量后逐个比较） |
| `quota-parity-v1.json` | 1,396 B | `b851199c4afaf7e0bb1ee207067edef2ad9172c903b4804323ec03fe048848a3` | `TestSharedQuotaParity`（`internal/core/quota/parsers_test.go:25`；断言恰好 4 个向量，按 provider 分派解析） |
| `monitoring-capabilities-v1.json` | 579 B | `2f3158c1da658317c4e9c6b8d85cb565cb97e9ac6c713697b6ca19ee6b744c64` | `internal/core/monitor/fixtures_test.go`：`TestGoldenCapabilities`（:150）、`TestGoldenSession`（:179）、`TestGoldenLifecycle`（:211）；`internal/core/monitor/client_test.go`：`TestHealthAndWireFailuresDoNotAuthorize`（:69，另在 :83 直接读取并注入泄漏串）、`TestControlledOperations`（:243）、`TestIndependentAxesFailClosed`（:292）、`TestSourceCacheAndAuthorization`（:357）、`TestPayloadAndCapacityBounds`（:409）、`TestGrantAndBindingChanges`（:496）、`TestTerminalWithNoRepresentableNewContent`（:526）、`TestConcurrentReconciliation`（:569）；`tests/bridge/monitor_test.go`：`TestMonitorObserverProjection`（:229） |
| `monitoring-v1-session.json` | 795 B | `3c006eb9a28e963591cbd12b14bb9cc859718f6696d86a5b47491b8e7043dd93` | `internal/core/monitor/fixtures_test.go`：`TestGoldenSession`（:179）；`internal/core/monitor/client_test.go`：`TestRestartReplayForgetAndTombstone`（:171）、`TestControlledOperations`（:243）、`TestIndependentAxesFailClosed`（:292）、`TestSourceCacheAndAuthorization`（:357）、`TestPayloadAndCapacityBounds`（:409）、`TestDeliveryIsNotDeviceEvidence`（:466）、`TestGrantAndBindingChanges`（:496）、`TestTerminalWithNoRepresentableNewContent`（:526）、`TestPrivateProviderFailuresAreNotTokenCommands`（:544）、`TestConcurrentReconciliation`（:569）；`tests/bridge/monitor_test.go`：`TestMonitorObserverProjection`（:229） |
| `monitoring-lifecycle-v1.json` | 14,324 B | `026e76e3ecd38fb25aaf52dc886bbea757f758fdbc356dbd01b2085a9ccc89e5` | `TestGoldenLifecycle`（`internal/core/monitor/fixtures_test.go:211`；按 `expiry`、`explicit_stop`、`configuration_changed`、`grant_revoked`、`expiry_before_first_snapshot` 5 个 case 逐步回放 active → terminal → replay）；`TestMonitorObserverProjection`（`tests/bridge/monitor_test.go:229`；取 `grant_revoked` case 的终态响应） |

覆盖边界：

- `frontend/src/**` 中没有读取这 5 份 fixture 的测试；`docs/CONTRACTS.md` §6 设想的 TS 消费者目前不存在，前端相关断言来自各自的合成数据。
- QuotaMonitor v1 服务端不在本仓库，“监控服务端”侧的 fixture 消费没有证据；上表的监控消费者全部是 Windows 桌面客户端 / observer 侧。

## 4. 消费测试执行

为确认上表中的测试当前确实存在并通过，本次在本机（`go version go1.27.3 windows/amd64`）运行了这些测试。只是定向运行，不是 `go test ./...` 全量回归。

```text
go test -count=1 -run 'TestEnvelopeVectors$' ./internal/core/transport
ok  	cpa-quota-mygo/internal/core/transport	0.011s

go test -count=1 -run 'TestSharedQuotaParity$' ./internal/core/quota
ok  	cpa-quota-mygo/internal/core/quota	0.010s
```

monitor 包使用 `-v` 运行上表列出的 14 个测试，输出经 `grep -E '^(--- |ok|FAIL|PASS)'` 过滤（省略了子测试与 `=== RUN` 行）：

```text
go test -count=1 -run '^(TestGoldenCapabilities|TestGoldenSession|TestGoldenLifecycle|TestHealthAndWireFailuresDoNotAuthorize|TestRestartReplayForgetAndTombstone|TestControlledOperations|TestIndependentAxesFailClosed|TestSourceCacheAndAuthorization|TestPayloadAndCapacityBounds|TestDeliveryIsNotDeviceEvidence|TestGrantAndBindingChanges|TestTerminalWithNoRepresentableNewContent|TestPrivateProviderFailuresAreNotTokenCommands|TestConcurrentReconciliation)$' -v ./internal/core/monitor
--- PASS: TestHealthAndWireFailuresDoNotAuthorize (0.00s)
--- PASS: TestRestartReplayForgetAndTombstone (0.00s)
--- PASS: TestControlledOperations (0.00s)
--- PASS: TestIndependentAxesFailClosed (0.00s)
--- PASS: TestSourceCacheAndAuthorization (0.00s)
--- PASS: TestPayloadAndCapacityBounds (0.00s)
--- PASS: TestDeliveryIsNotDeviceEvidence (0.00s)
--- PASS: TestGrantAndBindingChanges (0.00s)
--- PASS: TestTerminalWithNoRepresentableNewContent (0.00s)
--- PASS: TestPrivateProviderFailuresAreNotTokenCommands (0.00s)
--- PASS: TestConcurrentReconciliation (0.00s)
--- PASS: TestGoldenCapabilities (0.00s)
--- PASS: TestGoldenSession (0.00s)
--- PASS: TestGoldenLifecycle (0.00s)
PASS
ok  	cpa-quota-mygo/internal/core/monitor	0.019s
```

```text
go test -count=1 -run 'TestMonitorObserverProjection$' -v ./tests/bridge
go: downloading golang.org/x/net v0.59.0
=== RUN   TestMonitorObserverProjection
--- PASS: TestMonitorObserverProjection (0.00s)
PASS
ok  	cpa-quota-mygo/tests/bridge	0.020s
```

以上 4 条 `go test` 均退出 `0`。

## 5. 既有记录（未在本次复跑）

以下报告在各自的云端沙盒中记录过 `bash scripts/verify-fixtures.sh` 退出 `0`，本次只引用，不重新签发：

- [WP-16](wp-16-migration.md)（`fixtures-final.log`）
- [WP-17](wp-17-monitor-v1.md)（`final-fixtures.log`）
- [WP-19 后端](wp-19-desktop-monitor.md)（`final-fixtures.log`）
- [前端重做阶段 F](frontend-redesign.md)

## 6. 未运行项

- 未运行 `go test ./...` 全量或 `-race`；本次只定向运行了 fixture 消费测试。
- 未在 Linux / macOS 主机上运行 `verify-fixtures.sh`，本次两个脚本都只在本机 Windows 上执行。
- 未与源基线仓库的 checkout 逐字节比对；本次以 `MANIFEST.json` 中记录的大小和哈希为准（按 §6 合同，测试也不读取源 checkout）。
