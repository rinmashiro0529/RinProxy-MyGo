# WP-06 · 连接事务、原生秘密输入、DPAPI 保险箱与 Bridge 验收

2026-11-28，WP-06 源码与生成绑定通过全部离线与本机 Windows 平台门禁。覆盖连接 4 阶段事务、串行凭据意图协调器（`hold / remember / discard / forget / rollback` 与 `tainted` 标记）、Windows DPAPI CurrentUser 保险箱、Win32 原生模态密码输入窗与一次性 `SecretHandle` 注册表、`ConnectionService` / `QuotaService` 桥接及 `mygo generate` 绑定生成。

本报告不代表真实线上 CPA 服务联调、完整桌面前端 UI（WP-08）或发布签名验收。

## 用户批准的冻结签名变更

1. `ConnectionService.PromptManagementKey(ctx, serverAddress string) (SecretInputResult, error)`（TS：`ConnectionService.promptManagementKey(serverAddress: string): Promise<SecretInputResult>`）
   - Go 侧先校验并规范化 `serverAddress`，在原生密码输入窗内展示规范化目标地址；一次性 `secretHandle` 绑定主窗口 `owner` + management 用途 + canonical `serverAddress` + TTL，消费一次即销毁；`Connect` 复核地址匹配，不匹配直接拒绝且**零网络请求**（满足 `ARCHITECTURE.md §2.1`）。
2. `QuotaService.CancelRefresh(ctx, epoch string, operationId string) error`（TS：`QuotaService.cancelRefresh(epoch: string, operationId: string): Promise<void>`）
   - 仅取消匹配当前 `epoch` 与正在运行刷新（手动或连接后自动刷新）的 `operationId`，过期或失配为无副作用 no-op（满足 `CONTRACTS.md:132 / INV-033`）。
3. 既有 `SystemService.health()` 与 `OperationsService.{cancel,getSnapshot,watch}` 签名保持不变。

## 文件清单

- Core：`internal/core/ports/connection.go`、`internal/core/connection/{session.go,credentials.go,session_test.go}`、`internal/core/app/workspace.go`
- Platform：`internal/platform/secret/{vault_windows.go,store_windows.go,vault_other.go}`、`internal/platform/input/{registry.go,dialog_windows.go,dialog_other.go}`
- Bridge 与组合根：`internal/bridge/workspace.go`、`cmd/app/{main.go,preferences.go}`
- 生成绑定：`frontend/src/bindings/system.ts`（SHA-256：`a5c024097c23e83811e31e06d4e12b72de2c6d4028c13629232576358e32454b`）
- 测试：`tests/bridge/workspace_test.go`、`tests/platform/{connection_windows_test.go,input_windows_test.go}`

## 环境与实测结果

- **云端构建与测试沙盒**：Docker Cloud Sandboxes `sbx v0.50.1`，`<cloud-sandbox>`（`<sandbox-id>`），目录 `/workspace/wp06`，设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。使用锁版 `/workspace/wp00.gkH8o4/bin/mygo` 与具备 TS 类型剥离（`process.features.typescript === "strip"`）的同版 Node `/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin/node`。
- **本机 Windows 真机验证**：仅运行交叉编译产物 `wp06-platform.test.exe`（云端与本机 SHA-256 均为 `61b3f531967559f2e0ea560039995526ba7ff831022bd4413ce1f4353964dda5`），仅使用 `t.TempDir()` 临时目录 vault、合成测试 key 与合成测试 HWND，不触碰真实用户凭据或线上服务；运行结束后立即清理临时 `.exe`。

| 门禁命令 | 退出码 | 观察结果 |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | `windows/amd64`、`darwin/arm64`、`linux/amd64` 全部通过，`internal/core/...` 零禁用依赖 |
| `go test -v ./internal/core/connection/... ./internal/bridge/... ./tests/bridge/...` | 0 | `TestCancelDuringRemoval/{rollback,taint}`、`TestValidationBoundaries/{failed,superseded,forgotten}`、`TestExactRefreshCancel`、`TestRestoreRefusesPendingAndInvalid`、`TestUnacknowledgedSendReleasesBridge`、`TestNoCallerGetsNoRegistryAccess`、`TestHandleAndIPC` 全部 PASS |
| `go test -race -count=1 ./internal/core/... ./internal/bridge/... ./tests/bridge/...` | 0 | 含 82 条 Phase 1 离线测试向量在内，全部 8 个有测试包（`app`, `connection`, `domain`, `quota`, `transport`, `bridge`, `tests/bridge`）零竞态通过 |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/app/... ./internal/...` | 0 | Windows 完整后端与平台适配交叉编译通过 |
| 连续两次 `mygo generate` + `cmp` | 0 | 两次生成逐字节一致（`cmp` 退出 0），云端与本机 `frontend/src/bindings/system.ts` SHA-256 一致：`a5c024097c23e83811e31e06d4e12b72de2c6d4028c13629232576358e32454b` |
| 本机 Windows `wp06-platform.test.exe -test.v -test.run=TestWP06 -test.count=1` | 0 | `TestWP06DPAPI`（0.01s PASS：真实 DPAPI 加密落盘、切换失败完整回滚、字节篡改返回 `ErrDecryptFailed` 且不覆盖损坏密文）；`TestWP06NativeDialog`（0.17s PASS：真实 Win32 模态密码框显示规范化目标地址、`ES_PASSWORD` 掩码、确认与取消路径均通过） |

- **未运行项说明**：云端 `/workspace/wp06` 未安装 `frontend/node_modules`，因此本轮未在该目录跑 `pnpm --dir frontend typecheck`；将在 WP-08 前端接线阶段随前端工作区统一执行 `pnpm typecheck`、`pnpm test` 与 `pnpm build`。

## 冻结给 WP-08 的 TypeScript 绑定摘要（`frontend/src/bindings/system.ts`）

### `ConnectionService`
- `getSnapshot(): Promise<ConnectionSnapshot>` — `{ state, epoch, credentialRevision, seq, serverAddress, candidateAddress, intentId, isRememberedInVault, lastAttempt, lastError, tainted }`
- `promptManagementKey(serverAddress: string): Promise<SecretInputResult>` — 弹出原生密码窗，返回 `{ cancelled, handleId, hint }`（无明文）
- `connect(req: ConnectRequest): Promise<ConnectionReceipt>` — 入参 `{ serverAddress, secretHandleId, remember }`，返回 `{ epoch, operationId, intentId }`
- `cancelConnect(intentId: string): Promise<void>`
- `forgetConnection(): Promise<void>`
- `restoreSaved(): Promise<ConnectionSnapshot>`
- `watch(ch: Channel<ConnectionEvent>): Promise<void>` — 推送可替换完整快照，含 `{ version, epoch, operationId, seq, kind, payload: ConnectionSnapshot }`

### `QuotaService`
- `getSnapshot(): Promise<QuotaWorkspaceSnapshot>` — `{ epoch, seq, loaded, accounts: AccountDetailDTO[], operation: QuotaOperationDTO, capabilityWarning, lastError }`
- `refreshAll(force: boolean): Promise<OperationReceipt>` — 返回 `{ epoch, operationId }`
- `refreshAccount(accountId: string, force: boolean): Promise<OperationReceipt>` — `accountId` 为每 epoch 脱敏派生别名，返回 `{ epoch, operationId }`
- `cancelRefresh(epoch: string, operationId: string): Promise<void>` — 按 `epoch` + `operationId` 精确取消
- `getAccountDetail(accountId: string): Promise<AccountDetailDTO>` — 含 `fiveHour` / `sevenDay` 双窗投影、`windows`、`metrics`、`credits`、`isStale` 等
- `getDiagnostics(): Promise<DiagnosticsSnapshotDTO>` — 含 `{ epoch, accounts: DiagnosticDTO[] }`，邮箱与标识已在 Go Core 侧统一脱敏遮挡
- `watch(ch: Channel<QuotaWorkspaceSnapshot>): Promise<void>`
