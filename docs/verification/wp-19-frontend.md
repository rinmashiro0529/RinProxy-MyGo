# WP-17 + WP-19：监控与活动二级页、桌面常驻共享投影与受控深链前端接线验收报告

2026-11-28。完成 Phase 4 / `WP-17` + `WP-19` 前端实现与合成验收：在只读消费冻结绑定 `frontend/src/bindings/system.ts` 的前提下，完整接线 `MonitorService` 全部 12 个 IPC 方法与 `DesktopService` 全部 5 个 IPC 方法，落地连接管理下的「监控与活动」二级页、双 `BigInt` 单调 `epoch`/`seq` 水位守卫、断线只读恢复、原生独立监控令牌采集与地址变更句柄作废、本地配置清除与远端停止严格分离、未确认会话清除阻断保护、`checkHealth` 存活性与授权分离、`platformSupportsV1Registration === false` 桌面端零 v1 注册按钮硬守卫、授权来源缓存快照读取、64 位无损 `revision`/`sequence` 会话对账/停止/刷新（`202` Pending 与 `429` `retryAt` 不改租约）、本机进程内存级脱敏共享投影开关（关闭即刻清空）、固定白名单分类 + 关联 UUID 本地通知测试（零自由文本输入）及 `AppShell` 受控深链零副作用导航。

严格遵循 `INV-035` 验收分层声明：本文记录的类型检查、10 套前端合成单元/集成测试与离线生产构建均属于 **F 层（Frontend 合成验证）** 通过，**不等同于** Windows WebView2 桌面宿主实窗交互、Explorer 重启托盘恢复、操作系统通知权限弹窗（D 层）或真实 QuotaMonitor / CPA 外部实例端到端验证（R 层）已通过。

---

## 1. 写集隔离与冻结边界核验

- **冻结生成绑定零改动**：`frontend/src/bindings/system.ts` 保持只读，SHA-256 实测为 **`d4d4016b13698b0c4dae8ab1b158585fb035c10a18b322185eeb5dc93110e9b8`**（与 WP-19 后端交付基线逐字节一致）。
- **构建与依赖锁文件零改动**：未修改 `frontend/package.json`、`frontend/pnpm-lock.yaml`、`frontend/vite.config.ts`。
- **并发写集零触碰**：未修改任何 Go 源码/测试（`cmd/`、`internal/`、`tests/`）、`testdata/`、`scripts/` 或其他 `docs/` 文件（含并发编写中的 `docs/verification/wp-20-regression-matrix.md`）。
- **既有测试契约硬保护**：连接管理主页面（`overview` 默认态）保持零密码框且 DOM `<input>` 数量严格为 `1`（仅 `#cpa-server-url-input`）；顶层导航保持严格 `5` 个工作区；监控二级页保留 `data-testid="connection-monitor-subpage"` 与 `<h1>` `"连接管理 / 监控与活动"`；界面表面零 `INV-*`/`ADR-*` 说教文案。

### 新增与修改文件清单

| 路径 | 类型 | 关键改动说明 |
| :--- | :--- | :--- |
| `frontend/src/lib/bridge-client.ts` | 修改 | 新增 `MonitorBridgePort`（12 方法）、`DesktopNotificationCategory`、`DesktopBridgePort`（5 方法）、`hostMonitorAdapter` 与 `hostDesktopAdapter`（退订关闭 `Channel`，非 MyGo 宿主优雅退化），以及 `get/set/resetMonitorBridgeClient`、`get/set/resetDesktopBridgeClient` 测试注入入口。 |
| `frontend/src/stores/monitor-desktop-store.ts` | 新增 | 实现 `useMonitorDesktopStore`：`MonitorWorkspaceSnapshot`（`epoch` + `seq`）与 `DesktopStateDTO`（`seq`）双 `BigInt` 单调水位守卫；断线仅调用 `getSnapshot()` / `getState()` 只读恢复、绝不重发命令；原生监控令牌一次性句柄绑定与地址修改立作废；`refreshSession` `202` Pending 与 `429` `retryAt` 回执状态分离（不篡改会话租约）；`pendingNavigation` 去重排队与消费。 |
| `frontend/src/features/connection/monitor-subpage.tsx` | 新增 | 实现连接管理下「监控与活动」二级页：独立监控地址与原生令牌配置、本地清除与远端停止边界说明及 `reconcile_or_stop_before_clearing_local_config` 阻断告警、`/healthz` 存活探测免责声明、`platformSupportsV1Registration === false` 桌面端禁用 v1 注册说明（零创建按钮）、授权来源与 `capacity.*` 容量估算、`readSourceQuota` 缓存读数、小写 UUID 会话登记、64 位十进制 `revision`/`sequence` 对账列表及 `reconcileSession` / `stopSession` / `refreshSession` 操作。 |
| `frontend/src/features/connection/desktop-integration-card.tsx` | 新增 | 实现桌面集成控制卡：系统托盘与本地通知可用性及权限徽章（`unknown` / `denied` / `unavailable`，不推定为已授权）、进程内存级脱敏共享投影开关（关闭即刻清空为 `null`）、固定分类（`monitor` / `quota`）+ 自动生成小写关联 UUID 本地通知测试（零自由文本输入框）及受控深链校验入口。 |
| `frontend/src/features/connection/connection-workspace.tsx` | 修改 | 将 `activeSubView === "monitor"` 分支切换为挂载 `<MonitorSubpage />`，清理旧本地演示态开关，保持连接主页默认态 DOM 结构与单输入框契约不变。 |
| `frontend/src/layouts/app-shell.tsx` | 修改 | 挂载 `DesktopService` 同步订阅（`startDesktopSync`），监听并消费 `pendingNavigationEvent`，将合法深链目标纯导航同步至对应顶层工作区或 `连接管理 / 监控与活动` 二级页（零网络/凭据/租约副作用）。 |
| `frontend/src/test/wp19-monitor-desktop.test.tsx` | 新增 | 新增第 10 套专项集成测试套件（4 项综合端到端合成测试），全覆盖离线宿主退化、零密码框与主页单 `<input>` 守卫、监控令牌地址变更作废、未确认会话阻断本地清除、`checkHealth` 不等于授权、`can_create_session: true` 下零 v1 创建按钮、`readSourceQuota`、`202`/`429` 刷新语义、`UInt64` 精确版本轴、共享关闭即清空、固定分类通知 `notificationDenied`、深链零副作用导航与重复参数拒绝、大整数乱序帧丢弃及断线只读恢复。 |
| `docs/verification/wp-19-frontend.md` | 新增 | 本前端接线实测验证报告。 |

---

## 2. INV 合同与反例覆盖映射

| INV | 前端实现与测试断言覆盖 |
| :--- | :--- |
| `INV-002` | 连接主页与监控二级页均保持零密码输入框；`promptBridgeToken` 仅在内存中暂存一次性句柄并在界面展示脱敏 `hint`，原始 `handleId` 绝不写入可见 DOM；修改监控地址立作废旧句柄；提交 `configure` 前立即消费清空内存句柄。 |
| `INV-027` | 显式区分「清除本地监控配置」与「停止远端会话」；存在 `unknown` / `active` / `stopRequested` 会话时后端返回 `reconcile_or_stop_before_clearing_local_config`，前端清晰告警并保留本地绑定与会话对账入口，直至远端停止或对账终态确认后方可清除。 |
| `INV-028` | `checkHealth` 明确标注仅证明进程存活性、不代表已授权；`capacity.*` 明确标注为时点估算而非名额预留；`refreshSession` 返回 `pending: true`（HTTP 202）标注“已受理，不等同于已采集或已投递”，返回 `retryAt`（HTTP 429）展示冷却截止时间，两者均不修改会话租约状态或修订号。 |
| `INV-029` | 会话 `revision`（验证 `9007199254740993` = $2^{53}+1$）与内容 `sequence`（验证 `18446744073709551615` = `UInt64.max`）全程按十进制字符串与 `BigInt` 校验展示，零 `Number` 精度丢失；`cp.snapshot === null` 时即使序号非零也不伪造读数。 |
| `INV-030` | 原样投影 `deliveryState`，对 `sent` / `ended` 显式提示仅代表推送通道受理、不等同于终端设备已收到或已展示；桌面通知 `submitted` 同样明确标注不等同于系统已弹窗或用户已见。 |
| `INV-031` | 依据 `platformSupportsV1Registration === false` 显式提示 Windows 桌面端不支持依赖 Apple 活动与推送令牌的 v1 注册；即使 `capacity.can_create_session === true`，界面也绝不渲染或启用任何 v1 创建订阅按钮。 |
| `INV-032` | 脱敏共享默认关闭，开启仅展示 `accountCount` 与固定匿名标签 `Accounts (identities hidden)`，关闭后立即可证清空投影显示（`null`）；通知测试区域零 `<input>`/`<textarea>` 自由文本输入，仅限 `monitor`/`quota` 下拉与合法小写 UUID；深链重复 query（如 `workspace=quotas&workspace=chat`）被拒绝并告警，合法深链仅切页导航、零自动命令副作用。 |
| `INV-033` / `INV-034` | `MonitorService.watch` 与 `DesktopService.watch` 均经 `BigInt` 水位守卫丢弃过期 `epoch` 或重复/乱序 `seq`（含超过 $2^{53}$ 的 `9007199254740992 < 9007199254740993` 反例）；流关闭仅只读调用 `getSnapshot()` / `getState()` 恢复，零命令重放；前端源码零外部请求与 Web Storage。 |

---

## 3. 本机全量门禁实测结果

执行目录：`<repo-root>`

| 门禁项 | 执行命令 | 退出码 | 实测结果 |
| :--- | :--- | ---: | :--- |
| 严格类型与零未使用检查 | `pnpm --dir frontend exec tsc --noEmit --noUnusedLocals --noUnusedParameters` | `0` | 零类型错误、零未使用导入/局部变量/参数 |
| 标准类型检查 | `pnpm --dir frontend typecheck` | `0` | `tsc --noEmit` 通过 |
| 全量前端单元与集成测试 | `pnpm --dir frontend test` | `0` | **10 个测试文件 / 35 项测试用例 100% PASS**（含既有 9 套 31 项 + 新增 `wp19-monitor-desktop.test.tsx` 4 项综合集成测试） |
| 离线生产打包 | `pnpm --dir frontend build` | `0` | 转换 `3591` 个模块，产出 `frontend/dist/index.html`（`1.21 kB`，SHA-256 `b9f99c6f38c5e1b9c5c773591c1f5461c1574722a3a4098d9872c7cf01c2e1ed`） |
| 静态安全红线扫描 | PowerShell `Select-String` 扫描 `frontend/src/**/*.{ts,tsx}`（排除测试与生成绑定）中的 `fetch(`、`new WebSocket`、`WebSocket(`、`localStorage`、`sessionStorage`、`dangerouslySetInnerHTML`、`type="password"`、`<iframe` | `0` | **命中数 `0`**（`REDLINE_COUNT=0`） |
| 冻结绑定哈希核验 | `(Get-FileHash -Algorithm SHA256 'frontend/src/bindings/system.ts').Hash.ToLower()` | `0` | **`d4d4016b13698b0c4dae8ab1b158585fb035c10a18b322185eeb5dc93110e9b8`**（未改动） |
| 生产产物离线 CSP 与外链核验 | 检查 `frontend/dist/index.html` 的 `Content-Security-Policy` Meta 与 `http://` / `https://` | `0` | 完整保留严格离线 CSP（`default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'none'; base-uri 'none'; form-action 'none'`），外链 URL 数为 **`0`**（`DIST_EXTERNAL_URLS=0`） |
