# WP-08 · 首个垂直闭环与账号诊断前端接线验收

2026-11-28，WP-08 前端源码与测试通过本机与云端沙盒（`/workspace/wp08`）全部前端合成（F 层）与静态离线构建门禁。完成基于冻结生成绑定 `frontend/src/bindings/system.ts`（`ConnectionService` + `QuotaService`）的工作区强类型桥接适配层、单调 `epoch` + `seq` 水位守卫 Store、连接管理工作区、额度总览与详情工作区、只读账号诊断工作区及 `AppShell` 顶栏实时状态同步。

本报告严格遵循 `INV-035`：前端合成单测与静态打包通过**不代表**真实线上 CPA 实例兼容（R 层）或 Windows 真实 WebView2 宿主窗口端到端交互（D 层）已验收。

---

## 1. 写集隔离与冻结绑定校验

- **冻结生成绑定未修改**：`frontend/src/bindings/system.ts` 本机与云端 SHA-256 均为 `a5c024097c23e83811e31e06d4e12b72de2c6d4028c13629232576358e32454b`。
- **零新增/升级依赖**：`frontend/package.json` 与 `frontend/pnpm-lock.yaml` 零改动，云端 `--frozen-lockfile --offline` 离线复用 `332` 个包（下载数为 `0`）。
- **零触碰后端与脚本**：未修改任何 Go 源码/测试（`internal/`、`cmd/`、`tests/`）、`testdata/`、`scripts/` 或其他文档。

### 新增与修改文件清单

| 路径 | 类型 | 关键改动说明 |
| :--- | :--- | :--- |
| `frontend/src/lib/bridge-client.ts` | 修改 | 接入冻结的 `ConnectionService` 与 `QuotaService`，提供 `ConnectionBridgePort`、`QuotaBridgePort`、`WorkspaceBridgeClient` 及单测注入入口；非 MyGo 环境显式标识 `未连接桌面宿主运行时`，并在 `watch` 退订时调用 `ch.close()` 释放通道。 |
| `frontend/src/lib/formatters.ts` | 修改 | 新增 `windowDtoToReading`、`formatWindowResetLabel`、`formatCreditsSummary`（严格区分缺失 `null`、未知 `hasCredits === null`、无额度 `false`、不限额 `unlimited === true` 与数值余额）、`formatMetricValue`、`describeErrorCode`、`formatErrorDTO`。 |
| `frontend/src/stores/operation-guard.ts` | 修改 | 在保留既有流式帧游标守卫基础上，基于 `parseUInt64Exact` 新增可替换快照单调水位守卫 `evaluateReplaceableSnapshot`（精确 `BigInt` 校验，拦截非法 `UInt64`、旧 `epoch` 及同 `epoch` 下重复/乱序 `seq`）。 |
| `frontend/src/stores/workspace-store.ts` | 新增 | 实现 `useWorkspaceStore`：管理初始化 `restoreSaved()`、`ConnectionService.watch` / `QuotaService.watch` 生命周期订阅与卸载释放、原生密钥一次性 `handleId` 暂存与修改地址即刻作废、连接/取消/忘记、全局/单账号刷新与精确取消、账号详情与诊断同步。 |
| `frontend/src/layouts/app-shell.tsx` | 修改 | 根壳层挂载/卸载统一管理工作区实时订阅（切页不丢失状态），顶栏与侧栏同步真实连接状态（`unconfigured` / `connecting` / `connected`）、`tainted` 标记与当前 `epoch`。 |
| `frontend/src/features/connection/connection-workspace.tsx` | 修改 | 严格零明文密钥输入框（`INV-002`）；接入 `promptManagementKey`、修改地址作废旧 `handleId`、`remember` 开关、`connect`（提交即销毁前端句柄）、`cancelConnect(intentId)`、切换服务器失败保旧提示（`INV-003`）、`tainted` 告警、`restoreSaved()` 失败提示与重新输入入口、带显式二次确认对话框的 `forgetConnection()`。 |
| `frontend/src/features/quota/quota-workspace.tsx` | 修改 | 未连接态展示引导卡片与跳转「连接配置」快捷入口；已连接态绑定 `QuotaWorkspaceSnapshot`，支持手动/强制刷新、渐进计数与精确 `cancelRefresh(epoch, operationId)`、`capabilityWarning`/`lastError` 横幅、双窗进度卡、单账号强制刷新，以及点击调用 `getAccountDetail(accountId)` 的完整详情面板（`windows`、`metrics`、`credits` 全 5 态、时间戳与脱敏错误）。 |
| `frontend/src/features/accounts/accounts-workspace.tsx` | 修改 | 绑定 `QuotaService.getDiagnostics()` 展示只读账号诊断表；严格落实 `INV-032`：所有 `displayName`、`email`、`provider`、`reader`、`status` 的视觉文本、`aria-label` 与 `title` 完全使用同一份来自 Go Core 的已遮挡字符串。 |
| `frontend/src/test/navigation-shell.test.tsx` | 修改 | 对齐 WP-08 非宿主环境真实未连接引导行为（零伪造默认账号），并继续验证五工作区导航、二级监控路由、详情返回栈跨页保留及浅/深色主题切换。 |
| `frontend/src/test/wp08-vertical-slice.test.tsx` | 新增 | 新增 WP-08 全闭环前端合成测试套件（5 项集成与不变量回归用例）。 |
| `docs/verification/wp-08-frontend.md` | 新增 | 本验证报告。 |

---

## 2. 云端沙盒与本机门禁实测结果

### 2.1 云端沙盒环境（`<cloud-sandbox>` · `<sandbox-id>`）

- 工作目录：`/workspace/wp08`（独立新建，验证完成后保持沙盒 `running` 未停机）
- 工具链：`/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin/node` (`v22.22.1`)、`pnpm 12.5.1`、`TypeScript 5.9.3`、`Vitest 5.1.0`、`Vite 7.3.8`

执行命令：

```bash
export PATH=/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin:$PATH
cd /workspace/wp08
pnpm --dir frontend install --frozen-lockfile --offline
pnpm --dir frontend typecheck
pnpm --dir frontend test
pnpm --dir frontend build
sha256sum frontend/src/bindings/system.ts frontend/dist/index.html
```

| 门禁命令 | 退出码 | 实测观察结果 |
| :--- | ---: | :--- |
| `pnpm --dir frontend install --frozen-lockfile --offline` | `0` | 离线复用本地 CAS Store 中全部 `332` 个包（`downloaded 0`），耗时 `453ms` |
| `pnpm --dir frontend typecheck` (`tsc --noEmit`) | `0` | 严格模式零类型错误通过 |
| `pnpm --dir frontend test` (`vitest run`) | `0` | **6 个测试文件 / 16 项测试用例全部通过**（耗时 `4.29s`） |
| `pnpm --dir frontend build` (`pnpm typecheck && vite build`) | `0` | 转换 `3145` 个模块，生成离线产物 `frontend/dist/index.html`（`1.15 kB`，SHA-256 `354fa0e0a139d72a2444585ba16cf5842477b5f6a4be827ad5f04377c09855f2`） |
| `sha256sum frontend/src/bindings/system.ts` | `0` | `a5c024097c23e83811e31e06d4e12b72de2c6d4028c13629232576358e32454b`（与冻结基线逐字节一致） |

### 2.2 本机 Windows 对照验证与安全静态扫描

- 本机 `<repo-root>` 执行 `pnpm --dir frontend typecheck`、`pnpm --dir frontend test`（6 文件 / 16 项通过）、`pnpm --dir frontend build` 退出码均为 **`0`**，产物分包哈希（`index-XOtcyo0U.js`、`index-x9gOH4bp.css`）与云端完全一致。
- `frontend/dist/index.html` CSP 保持：`default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'none'; base-uri 'none'; form-action 'none'`。
- 扫描 `frontend/src/` 运行时代码（排除注释与测试）：`input[type="password"]`、`dangerouslySetInnerHTML`、`fetch(`、`WebSocket`、`EventSource`、`localStorage`、`sessionStorage` 命中数均为 **`0`**。

---

## 3. 合同不变量（INV）与测试覆盖对照

| 合同 / INV | 覆盖测试文件与断言内容 | 结果 |
| :--- | :--- | :--- |
| `INV-002` | `wp08-vertical-slice.test.tsx`：连接页 DOM 零密码框/明文管理 Key 输入元素（仅单一 URL 输入框）；原生窗口取消不落句柄，成功仅展示 `hint` 而不渲染原始 `handleId`；修改 `serverAddress` 立即作废旧 `handleId`；提交 `connect` 立即消费清理句柄。 | PASS |
| `INV-003` | `wp08-vertical-slice.test.tsx`：候选连接中展示 `candidateAddress` 且支持 `cancelConnect(intentId)`；切换新服务器鉴权失败展示脱敏错误并明确提示保留旧连接与旧额度列表；`tainted` 与 `restoreSaved()` 的 `decrypt_failed` / `storage_unavailable` / `pending` 均显式告警并提供重新输入入口；二次确认后执行 `forgetConnection()`。 | PASS |
| `INV-009` / `INV-010` / `INV-011` | `wp08-vertical-slice.test.tsx` + `virtual-table-and-formatters.test.tsx`：Codex `125%` 超额显示且余量钳制 `0%`；`getAccountDetail` 完整呈现 `windows`、`metrics`（严格区分 `$5.00` 与 `null -> 未知`）及 `credits` 全 5 态（缺失 `null`、未知 `hasCredits: null`、无额度 `false`、无限 `unlimited: true`、数值余额）。 | PASS |
| `INV-012` | `wp08-vertical-slice.test.tsx`：渐进刷新实时展示 `phase`、`processed / planned`、`succeeded`、`failed`、`skipped` 分区计数及非阻断 `capabilityWarning`。 | PASS |
| `INV-032` | `wp08-vertical-slice.test.tsx`：账号诊断页逐单元格断言 `textContent === getAttribute("aria-label") === getAttribute("title")`，严格使用 Go Core 统一遮挡文本，不拼接或泄露原始身份。 | PASS |
| `INV-033` | `wp08-vertical-slice.test.tsx` + `operation-guard-and-store.test.ts`：`9007199254740993`（$2^{53}+1$）与相邻 `9007199254740992` 跨 `epoch` 快照精确拦截，同 `epoch` 重复/乱序 `seq` 丢弃不回退；`cancelRefresh(epoch, operationId)` 精确传参；卸载组件关闭双 `Channel`。 | PASS |

---

## 4. 未运行项与待主会话验收的桌面宿主联调项（D / R 层）

1. **Windows 真实 WebView2 宿主端到端联调（D 门禁）**：本轮完成前端合成层（F 层）与离线静态构建，尚未启动编译后的 Windows 宿主 `CPA Quota.exe` 在真实 WebView2 主窗中点击触发 Win32 原生模态密码窗（`ES_PASSWORD`）→ DPAPI 保险箱写入/重启 `restoreSaved()` → 本地 Mock/受控 CPA 端到端可视化联调。
2. **真实外部 CPA 实例兼容性验收（R 门禁）**：按任务边界严禁连接真实外部 CPA 服务，实服兼容留待后续获准的 R 门禁阶段独立执行。
