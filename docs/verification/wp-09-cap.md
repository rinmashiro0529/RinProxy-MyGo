# WP-09 · CAP Core、桥接与绑定冻结

2026-11-28，WP-09 的离线 Go 门禁全部通过。源合同基线 `33691651160feefb4df4cd1cd00ac1f507b7f2ee`；目标是 `f139e6bc85e9623793c2c26d95d6c8c7af3f0dba` 上的工作树，未提交。证据等级为 G（合成传输、Core、Bridge 与生成绑定），不是实际 CAP 插件兼容声明或 WP-10 UI 验收。

## 环境与命令

复用了运行中的 `<cloud-sandbox>`，ID `<sandbox-id>`，独立目录 `/workspace/wp09`。8 vCPU、16 GiB、Linux x86_64、Go 1.27.3、gcc 15。`sbx v0.50.1` 的 `--cloud diagnose` 可达；提示新版 CLI 和已有 `SSL_CERT_FILE`，未修改配置。最终 `--cloud inspect` 为 `running`，未执行停机、扩容或延期。

云端使用 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。测试只注入合成响应，不连接真实服务。本机未安装或切换 Go 工具链。`/workspace/wp09/input.sha256` 通过 `sha256sum -c`：最终修改的 Go 源码、生成绑定、依赖守卫及三份 CAP JSON 与本机逐字节一致。

| 最终命令（在 `/workspace/wp09`） | 退出码 | 结果 |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | `windows/amd64`、`darwin/arm64`、`linux/amd64` 通过，见 `final-deps.log` |
| `go test -v ./internal/core/cap/... ./internal/bridge/... ./tests/bridge/...` | 0 | 三包通过。最终复测与 `testdata/cap/*.json` 最终版对齐：`TestGoldenWindows` 48、`TestGoldenWire` 42、`TestGoldenSamples` 53，共 143 个具名 golden 子测试通过；另有传输、资源竞争、隐私与背压测试。 |
| `go test -race -count=1 ./internal/core/... ./internal/bridge/... ./tests/bridge/...` | 0 | 八个有测试的包均通过，无竞争报告；`ports`、`storage` 无包内测试。见 `final-race.log` |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/app/... ./internal/...` | 0 | Windows 后端交叉编译通过；不是 Windows 宿主运行测试 |
| 两次锁版 `mygo generate`；`cmp final-first.ts frontend/src/bindings/system.ts` | 0 / 0 / 0 | 两次都从不存在的目标文件开始，均报告 `Wrote`，输出逐字节一致 |

实际生成步骤：

```bash
cd /workspace/wp09
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PATH=/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin:/workspace/wp00.gkH8o4/bin:$PATH
# node --version: v22.22.1; node -p process.features.typescript: strip
mv frontend/src/bindings/system.ts pre-final.ts
mygo generate
mv frontend/src/bindings/system.ts final-first.ts
mygo generate
cmp final-first.ts frontend/src/bindings/system.ts
cmp pre-final.ts frontend/src/bindings/system.ts
sha256sum final-first.ts frontend/src/bindings/system.ts
```

用 `sbx --cloud cp` 下载绑定。云端两份、下载副本和本机 `frontend/src/bindings/system.ts` 的 SHA-256 均为 `361c0d71cba48f32872aaebfb1dea58c4f3adede5e3eacd8ccb18048401464e7`。从新文件仅去除新增的 `CAP*` interfaces 和 `CAPService` 对象后，剩余字节与 `git cat-file blob HEAD:frontend/src/bindings/system.ts` 完全相同；旧文件 SHA-256 为 `a5c024097c23e83811e31e06d4e12b72de2c6d4028c13629232576358e32454b`。

中间失败与处理：

- 第一条窗口 tracer 测试先因尚无 `NewWindow` / `Range` 构建失败；实现后同包通过。
- 依赖守卫首次退出 2：Windows `git archive` 的 CRLF 转换导致 Bash 在 `pipefail` 行报错，未执行依赖检查。将本机与 Git blob 一致的 LF 脚本原样重传；云端 SHA-256 `447df352d08b3f8327c97936d8f6aa06e48d9b9189a0201c3ac9e2eb5a6b4d4d`，复测通过。未修改仓库脚本。
- 新增 golden 消费测试首次把 standalone retention 输入声明成 `string`，数值反例在调用覆盖判定前被测试加载器拒绝。改用原始 JSON token，让无效数值文本进入日期判定而不解释成 epoch 秒；未改 fixture。三份 golden 最终全部通过。

## 合同证据

| INV | 断言与入口 |
|---|---|
| 005 / 006 | `TestSharedAdmissionAndManagementCircuit`：三个 CPA permit 满时，第 4 个匿名 CAP 请求取消且零传输；管理 stats 的 401 阻断后续请求。`TestScopedFailures`、`TestKeyedResourceSharesManagementBlock`：匿名 401/403 不熔断，404 映射 `pluginUnavailable`，429 缺失/过期 deadline 补一分钟，改资源不能绕过，管理 eligibility 不受匿名冷却污染；显式管理 401/403 不随时钟解封，管理 429 到期可重试。 |
| 013 | `TestRoutesModesAndLocalRejection`、`TestCAPReplacementCancelAndLatePages`：六个固定 GET 路由、反代前缀、UTC 窗口、匿名无头、明确管理 Bearer、分页本地拒绝；切模式/换 accepted 会话立即取消并清状态，迟到旧响应不发布。 |
| 014 | `TestCalendarSelectionAndRetention`、`TestGoldenWindows`、`TestCAPMonthReadPolicy`：UTC 分钟、闰年与非闰月钳位、旧编码/别名、1 天与 24 小时选择、保留期四态；`noOverlap` 不投影虚构的汇总数值。 |
| 015 | `TestWireRequiredAndNullable`、`TestUnsignedTokens`、`TestGoldenWire`：六类顶层/项必需字段、null、空对象和空数组、扁平字段；原始数字 token 校验、重复字段拒绝、`UInt64.max`、按列缺失/溢出。桥接测试还断言 `sequence`、tokens、ns 以精确十进制串出 IPC。 |
| 016 | `TestGoldenSamples`、`TestPageBudgetsAndCompleteness`：校验 echo、总数、条数与实际 body 上限；固定窗口、精确 offset 序列、10 页和 4/8 MiB 预留（含恰好 8 MiB）；漂移/重复/超总量/短页保留有效行并给出截断原因，null sequence 不假去重。 |
| 017 | `TestWeightedRatesAndPrecedence`、`TestIndependentSumsAndDimensions`、`TestGoldenSamples`：逐三元组分组、失败行 token、未知传播；普通 `openai` + `geminiexecutor` 用 output + reasoning，而显式 compat 优先；分开计数、时长加权得 31.25、无有效 TTFT 不给生成 TPS。 |
| 018 | `TestCAPMonthReadPolicy`：月概览只发 initial，服务端按模型名合并，不推导 TPS；短窗样本不挪用月结果。`TestCAPIndependentSnapshotsAndRetry`、`TestCAPLateGroupPageKeepsReplacement`：单区失败保成功旧窗；仅按失败区原窗口/offset/limit 重试，迟到旧组页不能覆盖新页。 |
| 033 | `TestCAPSlowSnapshotResync`：慢订阅只见最新完整快照，超时关闭，重挂从权威高水位读取。`TestCAPReplacementCancelAndLatePages`：同 seq 重读不产生请求，旧 epoch/旧 ID 取消无副作用，精确匹配才中止。 |
| 034 | 三目标依赖守卫通过。`TestCAPMainPageOnly` 对八个绑定入口验证非主窗口拒绝；`TestCAPReplacementCancelAndLatePages` 检查反射的合成管理密钥、原始 source/alias 和未知凭据字段均未进入 IPC。 |

## WP-10 绑定

直接从 `frontend/src/bindings/system.ts` 导入 `CAPService`；不从渲染器访问 CPA/CAP。签名为：

```ts
getSnapshot(): Promise<CAPWorkspaceSnapshot>
setAccessMode(mode: string): Promise<CAPWorkspaceSnapshot>
loadOverview(req: CAPQueryRequest): Promise<OperationReceipt>
loadGroupsPage(req: CAPPageRequest): Promise<OperationReceipt>
loadRequestsPage(req: CAPPageRequest): Promise<OperationReceipt>
retryResource(resource: string): Promise<OperationReceipt>
cancelOperation(epoch: string, operationId: string): Promise<void>
watch(ch: Channel<CAPWorkspaceSnapshot>): Promise<void>
```

- `CAPQueryRequest = {range: string, includeSample: boolean}`。IPC 范围用 `"1800"`、`"86400"`、`"604800"` 或 `"hours:N"` / `"days:N"` / `"months:N"`。Core 的持久化 range codec 对三个 legacy 选择仍写 JSON 裸整数。短窗并行读四区，groups 默认 offset 0 / limit 50，`includeSample:true` 才做有界采样。月窗忽略该标志，只请求 initial。
- `CAPPageRequest = {offset: string, limit: string}`。使用所选固定窗口，十进制非负整数，limit 为 1–500。模式仅 `"anonymous"`（每个 accepted 会话默认）或 `"managementKey"`；切换后以返回的新基线替换全部旧视图，不把旧结果并入。
- `CAPWorkspaceSnapshot` 含 `epoch`、`seq`、`accessMode`、`selectedRange`、`monthlyOverview` 及 `initial` / `trends` / `groups` / `costs` / `requestsPage` / `sampleSummary`。每区独立 `status`（`idle/loading/ready/failed`）、`operationId`、`snapshot`、`error`、`requestedQuery`。显示数据用 `snapshot.window` 和 `snapshot.query`；失败文案用 `requestedQuery`，不要把旧结果标成新窗。重试名是 `initial/trends/groups/costs/requests/sample`，不是 `requestsPage/sampleSummary`。
- 月视图读 `initial.snapshot.monthlyModels` 及 `coverage`；`noOverlap` 表示没有可用历史，不是零用量。短窗读 `sampleSummary.snapshot.summary/models`，两个 TPS 各有自己的样本数。`requestsPage.snapshot.items` 是手动请求的单页，不是全窗采样。`sampleSummary.snapshot.completeness` 为 `singlePage` / `offsetUnverified` / `truncated`；截断原因是 `duplicateSequence`、`totalDrift`、`exceedsTotal`、`shortPage`、`pageLimit` 或 `byteReserve`。这些标记均不保证冻结数据库快照。
- `CAPRowDTO` 的可选字段缺失表示未知；`"0"` 是已知零，缺少 TPS 不是零 TPS。计数、sequence、total、offset、limit、ns、epoch 和 seq 均用十进制字符串。表格直接显示原串，需比较时用 `BigInt`；只允许绘图副本近似。金额和派生 TPS 是 `number`。
- `OperationReceipt = {epoch, operationId}`。取消传原 receipt，过期 no-op。`watch` 传完整可替换快照，不是增量：按当前连接 epoch 接收，同 epoch 仅接受更高 seq。断线、重挂或背压关闭后 `getSnapshot` 重取基线再订阅，不重发 `loadOverview`、翻页或重试命令。管理 `stats` 是 Core 固定读路由，不是匿名资源的 fallback，也没有通用代理 IPC。

## 写集与未测项

- Core 新增 `internal/core/cap/{window,wire,client,aggregate,store}.go` 与 `{window,wire,client,aggregate,fixtures}_test.go`。连接仅改 `internal/core/connection/{session,credentials}.go`，在 accepted 会话绑定共享 coordinator、退休时关闭旧 CAP store；不导出 key、任意签名器或 URL。
- 新增 `internal/core/app/cap.go`、`internal/bridge/{cap.go,cap_test.go}`、`tests/bridge/cap_test.go`；`internal/bridge/workspace.go` 抽出既有快照发送循环的可测试入口，原服务签名不变。`cmd/app/main.go` 注册 CAPService，更新生成绑定及本报告。
- 三份 `testdata/cap/*.json` 由并行任务提供，本实现只读。未改依赖、平台代码或前端工作区。未运行 WP-10 UI、真机 WebView2、真实插件或生产凭据验证；合成主窗口上下文测试不代替这些门禁。
