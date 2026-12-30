# WP-10 · CAP 统计工作区前端桥接接线与合同回归验收

2026-11-28，基于源合同基线 `33691651160feefb4df4cd1cd00ac1f507b7f2ee` 与仓库 `HEAD`（`f139e6bc85e9623793c2c26d95d6c8c7af3f0dba`）上的 WP-09 冻结生成绑定 `frontend/src/bindings/system.ts`（`CAPService` 全部 8 个方法），完成 Phase 2 / WP-10 前端真实桥接接线、单调 `BigInt` 水位守卫 Store、月度服务端汇总与保留期防零保护、四资源独立失败保旧与精准重试、5,000 行精确 `UInt64` 虚拟请求明细表及第 8 套集成回归测试套件，并通过本机全量类型检查、8 套单元/集成测试、离线生产打包与静态安全扫描门禁。

本报告严格遵循 `INV-035`：前端合成测试（F 层）与静态离线构建通过**不代表**真实线上 CAP 插件实例兼容（R 层）或 Windows 真实 WebView2 宿主窗口端到端交互（D 层）已验收。

---

## 1. 写集隔离与冻结绑定核验

- **冻结生成绑定未修改**：`frontend/src/bindings/system.ts` 保持只读未触碰，实测 SHA-256 为 `361c0d71cba48f32872aaebfb1dea58c4f3adede5e3eacd8ccb18048401464e7`，与 WP-09 生成基线逐字节一致。
- **零新增/修改外部依赖与构建配置**：未修改 `frontend/package.json`、`frontend/pnpm-lock.yaml`、`frontend/vite.config.ts` 或 `frontend/src/test/setup.ts`。
- **并发写集零越界**：未触碰任何 Go 源码/测试（`cmd/`、`internal/`、`tests/`）、`testdata/`、`scripts/` 或其他工作包文档。

### 新增与修改文件清单

| 路径 | 类型 | 关键改动说明 |
| :--- | :--- | :--- |
| `frontend/src/lib/bridge-client.ts` | 修改 | 接入冻结的 `CAPService` 全部 8 个方法（`getSnapshot`、`setAccessMode`、`loadOverview`、`loadGroupsPage`、`loadRequestsPage`、`retryResource`、`cancelOperation`、`watch`），提供 `CAPBridgePort`、`hostCapAdapter` 与测试注入入口 `getCapBridgeClient` / `setCapBridgeClient`；退订时调用 `ch.close()`，非宿主环境显式回退离线预览。 |
| `frontend/src/lib/formatters.ts` | 修改 | 在 100% 保持既有签名兼容前提下，新增精确无损十进制校验 `formatExactUInt64Raw`、10 档 CAP 窗口范围配置 `CAP_RANGE_OPTIONS`（区分 `86400` 与 `days:1`）、`formatCapWindowSpan`、`formatCapQuerySummary`、保留期四态 `formatCapCoverage`、采样完整度与 6 类截断原因翻译 `formatCapCompleteness` / `describeCapTruncatedReason`、加权速度格式化 `formatCapTps` 及 `pluginUnavailable` 错误提示。 |
| `frontend/src/stores/cap-store.ts` | 新增 | 实现 `useCapStore`：基于 `evaluateReplaceableSnapshot`（`BigInt` 精确 `epoch` + `seq` 单调守卫）消费 `CAPService.watch` 完整快照；处理连接 `epoch` 轮转与 `setAccessMode` 基线替换；引用计数协调壳层与页面生命周期，确保重挂/断流恢复仅执行 `getSnapshot()` + `watch()`，绝不自动重发加载/翻页/重试命令。 |
| `frontend/src/layouts/app-shell.tsx` | 修改 | 最小改动接入 `useCapStore` 的 `startCapSync()` 生命周期订阅与 `syncConnectionEpoch()` 会话代际同步，保持既有五工作区导航、二级监控路由与壳层测试 100% 兼容。 |
| `frontend/src/components/charts/usage-trend-chart.tsx` | 修改 | 在保留既有合成 `UsageTrendBucket` 属性兼容基础上，新增支持真实 `CAPSnapshotDTO`（`modelSeries` / `series`）矢量绘图，仅在局部绘图副本内做 `Number` 近似转换，不污染 Store 精确十进制串，延续羊皮纸/曜石暖色盘。 |
| `frontend/src/components/virtual/virtual-requests-table.tsx` | 修改 | 新增 `mapCapItemsToRequestRows` 映射真实 `CAPRowDTO`，所有流水号与 Token 计数直接展示精确十进制原串并挂载 `data-exact-uint64` 属性，支持空页提示，同时 100% 保留默认 5,000 行合成压测与既有选择器行为。 |
| `frontend/src/features/usage/usage-workspace.tsx` | 修改 | 保留纯 Props `UsageWorkspaceView` 独立展示入口；将默认 `UsageWorkspace` 绑定至真实 `useCapStore`：覆盖非宿主诚实提示、未连接引导、10 档时间范围、访问模式切换（`anonymous` ↔ `managementKey`）、月度汇总（`months:*` 强制 `includeSample: false`、`monthlyModels` 聚合、`noOverlap` 防零提示、切回短窗零复用）、四资源独立状态与失败保旧、匿名 401/403 权限提示、缺失价目表、有界采样双 TPS 样本数及分组/请求精确十进制翻页。延续羊皮纸/曜石与 Liquid Glass 视觉，主界面零 `INV-*`/`ADR-*` 说教文案。 |
| `frontend/src/test/wp10-cap-workspace.test.tsx` | 新增 | 新增第 8 套 WP-10 专项集成与不变量回归测试套件（5 项综合测试用例）。 |
| `docs/verification/wp-10-cap-frontend.md` | 新增 | 本实测验收报告。 |

---

## 2. 本机门禁与静态安全扫描实测结果

工作目录：`<repo-root>`

| 验证项 | 执行命令 | 退出码 | 实测观察结果 |
| :--- | :--- | ---: | :--- |
| 严格类型与零未使用代码检查 | `pnpm --dir frontend exec tsc --noEmit --noUnusedLocals --noUnusedParameters` | `0` | 严格模式零类型错误、零未使用 import / 局部变量 / 参数 |
| 标准类型检查门禁 | `pnpm --dir frontend typecheck` | `0` | `tsc --noEmit` 通过 |
| 全量前端测试套件 | `pnpm --dir frontend test` | `0` | **8 个测试文件 / 25 项测试用例 100% PASS**（耗时 `7.64s`） |
| 生产离线构建门禁 | `pnpm --dir frontend build` | `0` | 转换 `3582` 个模块，生成离线产物 `frontend/dist/index.html`（`1.21 kB`，SHA-256 `379053b2458a83bd50b68df271b0c88377b243bbbb135f2dab8d98072caab1b2`） |
| 冻结生成绑定哈希核验 | `(Get-FileHash -Algorithm SHA256 'frontend/src/bindings/system.ts').Hash.ToLower()` | `0` | `361c0d71cba48f32872aaebfb1dea58c4f3adede5e3eacd8ccb18048401464e7`（未发生任何字节变更） |
| 静态安全红线扫描 | 扫描 `frontend/src/**/*.{ts,tsx}`（排除测试与生成绑定注释行）的 `type="password"`、`dangerouslySetInnerHTML`、`fetch(`、`new WebSocket`、`new EventSource`、`localStorage`、`sessionStorage` | `0` | **命中数为 `0`**（`REDLINE_COUNT=0`） |
| 生产产物离线 CSP 与外链核验 | 检查 `frontend/dist/index.html` 的 `Content-Security-Policy` 与 `http://` / `https://` | `0` | 保留完整离线严格 CSP（`default-src &#39;none&#39;; ... connect-src &#39;none&#39;; base-uri &#39;none&#39;; form-action &#39;none&#39;`），外部 URL 命中数为 **`0`**（`DIST_EXTERNAL_URLS=0`） |

---

## 3. 合同不变量（INV）与测试覆盖对照

| 合同 / INV | 覆盖测试与断言验证点 | 结果 |
| :--- | :--- | :--- |
| `INV-013` | `wp10-cap-workspace.test.tsx`：匿名资源返回 HTTP 401 时仅在该分项展示权限受限说明，绝不自动切换至 `managementKey`；手动切换 `setAccessMode("managementKey")` 后彻底清空旧匿名投影，迟到的旧模式帧被拦截不回填。 | PASS |
| `INV-014` | `wp10-cap-workspace.test.tsx`：提供全部 10 档范围（`1800`、`hours:1`、`hours:6`、`86400`、`days:1`、`604800`、`months:1/3/6/12`），`86400`（24 小时）与 `days:1`（1 天）独立可选；`coverage === "noOverlap"`（即使携带合成零字段）显式提示「当前窗口超出服务保留期，无可用历史数据」，零渲染任何 `0` 用量数值。 | PASS |
| `INV-015` | `wp10-cap-workspace.test.tsx` + `virtual-table-and-formatters.test.tsx`：`UInt64.max`（`18446744073709551615`）在月度表、分组表、缺失价目表与 5,000 行虚拟请求明细表中原样无损展示并挂载 `data-exact-uint64="18446744073709551615"`，无 `18446744073709552000` 浮点舍入；缺失字段显示「未知」，已知零显示 `0` / `$0.00`。 | PASS |
| `INV-016` | `wp10-cap-workspace.test.tsx`：`sampleSummary` 明确区分 `singlePage`、`offsetUnverified` 与 `truncated`，完整翻译全部 6 类截断原因（`duplicateSequence`、`totalDrift`、`exceedsTotal`、`shortPage`、`pageLimit`、`byteReserve`）。 | PASS |
| `INV-017` | `wp10-cap-workspace.test.tsx`：分别展示端到端加权速度（如 `31.25 tok/s` 及 `endToEndSampleCount`）与生成加权速度（及 `generationSampleCount`）；无有效 TTFT 样本时生成速度显示「未知」而非 `0.00 tok/s`。 | PASS |
| `INV-018` | `wp10-cap-workspace.test.tsx`：选择 `months:1` 仅触发 1 次 `loadOverview({ range: "months:1", includeSample: false })`，零 `loadRequestsPage` / `loadGroupsPage`；切回 `days:1` 绝不复用月度模型聚合表；`costs` 换窗失败保留原 24h 窗口费用与缺失价目并标注「保留原窗口结果」，其余三区正常展示 7d 新窗，点击重试精确调用 `retryResource("costs")`（另覆盖 `"groups"` / `"requests"` / `"sample"` 精准重试及十进制字符串翻页）。 | PASS |
| `INV-033` | `wp10-cap-workspace.test.tsx`：使用高于 `2^53 - 1` 的 `epoch = "9007199254740993"` 验证相邻旧 `epoch`（`9007199254740992`）与同 `epoch` 重复/更小 `seq` 快照被 `BigInt` 水位守卫精确丢弃；`cancelOperation(epoch, operationId)` 精确传参；卸载关闭 `watch` 通道，重挂与服务端断流仅通过 `getSnapshot()` + `watch()` 恢复，零重发加载/翻页/重试命令。 | PASS |
| `INV-034` / `INV-035` | 静态安全红线扫描零外链请求/零 Web Storage/零密码框；非 MyGo 宿主运行时诚实提示 `未连接桌面宿主运行时`，不伪造已连接实时统计数据。 | PASS |

---

## 4. 未运行项与后续桌面联调说明（D / R 层）

1. **Windows 真实 WebView2 宿主窗口联调（D 层）**：本轮在本地完成前端合成层（F 层）测试与离线静态构建，尚未在编译后的 Windows 宿主 `CPA Quota.exe` 内执行 WebView2 实窗交互巡检。
2. **真实外部 CAP 插件兼容性验证（R 层）**：按任务约束未连接任何真实外部 CPA / CAP 服务，真实插件版本、路由权限与保留期窗口需在获准的 R 门禁阶段独立验证。
