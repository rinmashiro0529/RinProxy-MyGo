# 客户端架构与验证门

本文件定义 `feat/nextgen` 的模块边界、状态所有权、双库架构、14 服务 IPC 契约与多平台验证矩阵。外部行为与不变量以 [CONTRACTS](CONTRACTS.md)（`INV-001`–`INV-064`）与 [ADR](ADR.md)（`ADR-001`–`ADR-019`）为准；源基线为 `33691651160feefb4df4cd1cd00ac1f507b7f2ee`。所有构建与运行证据严守 `INV-035` 真实性红线，见 §5 平台验证矩阵。

## 1. 所有者、依赖与目录蓝图

Core 拥有接受的连接、多节点联邦拓扑、本地 `:8317` `Relay Edge`、统一 `/mcp` Hub、任务及双 SQLite 持久状态；可信主窗口只持投影和未提交的界面输入。主窗关闭走 `OnWindowAllClosed` 销毁 WebView（3s 后 STA 释放 `b.env` + `K32EmptyWorkingSet` 保持 `< 35 MB` 零 WebView 托盘常驻），不会中断在途 `:8317` 外部长流或重复触发发送；非密纯文本草稿在销毁 WebView 前由宿主内存保活。显式退出与热更新经 `DrainUpdater` 排空在途长流后统一收尾。

```text
cmd/app/                         # 唯一可执行文件组合根：桌面宿主、--gateway、--cpa-preview-helper、cpa CLI、单用户 ACL mcp grant 控制通道
third_party/mygo-patch/          # 受控宿主补丁（3s STA b.env 释放 + DisablePageFileDrop: true）
internal/
  core/
    domain/                      # 身份/窗口/安全数值/错误/脱敏类型（无 I/O）
    ports/                       # Core 消费的 Clock、Vault、SDK/AEAD/进程管理窄接口
    transport/                   # 回环防劫持 DialContext、双车道 Coordinator（Interactive=4/Bulk=2）、403 局部隔离与 AuthHalfOpen
    connection/                  # candidate/accepted、1 Local + N Remote NodeRegistry、Journal-First 幂等迁移器
    quota/                       # /v8 清单与额度拉取、nodeLifetime 引用计数单飞、三类 reader
    cap/                         # UTC window、10 时间窗账务、分页、精确聚合与 noOverlap 投影
    chat/                        # 目录、推理计划、SSE/Responses、16ms ChatDeltaFrame、Arena、ForkFromTrace、Agent 工具循环
    websearch/                   # 搜索/抓取 provider 注册表、Exa 适配、Router、冷却与单生成去重
    netguard/                    # 公网目标、ExcludedNode{Hostname, CachedIPs} 离线容错与抗 DNS Rebinding
    cpaadmin/                    # /v8/management/* 硬切目录、ProbeServerV8、双独立证据 Change Plan、脱敏与写守卫
    gateway/                     # :8317 Relay Edge 数据面
      adapter_cpa/               # 上游 CPA 驱动适配
      budget/                    # 2A 64 分片 CacheLinePad 预算账本、Tier 0/1 fail_closed 防火墙
      cli_launcher/              # 零污染 CLI 启动器与孤儿临时目录清扫
      cooldown/                  # 可控时钟 MicroHold 与 LoopBreaker 熔断
      edge/                      # :8317 HTTP/SSE/WS 入口、PublishBarrier、RetryBudget(MaxTotalAttempts=4) 与 InFlightRegistry
      flight_recorder/           # 3B 64 MiB/24h 双遍脱敏 + XChaCha20-Poly1305 AEAD 黑匣子与共享库安全 CryptoShred
      passthrough/               # 同构字节跨度 Raw Passthrough
      scanner/                   # 16 MiB SlabBuffer + jsontext.Decoder SkipValue 扫描器
      translator/                # 异构 Discriminated-Union 协议转换器
    mcp/                         # 本地 /mcp Hub：@builtin/websearch、stdio L3 准入、Streamable HTTP、330s 审批与 <50µs 无锁门禁
    subauth/                     # 10-Provider 本机订阅认证与 SameAccountStore CanonicalSubjectID 防串号
    storage/                     # <DataDir>/chat.db WAL 池、Schema v5 Message DAG + 5 张 STRICT control_* 表、FTS5、附件与导入
    telemetry/                   # <DataDir>/telemetry.db WAL、GroupCommitWriter(4096 反压) 与 noOverlap 成本投影
    app/                         # Core 内部用例编排（Workspace、CPAAdmin、Fleet、Gateway、MCP、Chat、WebSearch、Desktop、Operations）
  bridge/                        # 向主窗绑定的 14 个 Service DTO、mainAccess 权限检查、流通道与错误映射
  platform/                      # 按平台编译的窄适配器（零反向渗透 Core）
    cpasdk/                      # CLIProxyAPI/v8 驱动适配（隔离 x/sys 传递依赖）
    desktop/                     # 托盘、0-WebView 原生 328px TrayFlyout 与 <5ms Alt+Space Launcher
    input/                       # mygo/ui 原生密码框与默认取消 L3 确认框、ADR-011 v2 64 MiB 附件池与 EvalSymlinks 黑名单
    paths/                       # 跨平台私有数据目录解析
    preview/                     # 三端 --cpa-preview-helper 13 项断网沙箱（Win/macOS/Linux）
    proc/                        # 跨平台孙进程树收割（Win Job Object / Unix PGID + Linux Pdeathsig）
    secret/                      # 四平台零降级 SecretStore（DPAPI / DataProtectionKeychain+AEAD / Linux KeyFile·Argon2id·libsecret+AEAD）
    updater/                     # DrainUpdater 优雅排空热更新
frontend/
  scripts/taste-gate.mjs         # Design System 2.0 14 条 TypeScript AST + CSS OKLCH 门禁
  src/
    bindings/                    # mygo generate 生成的 TS 客户端，禁止手改
    stores/                      # 按 (nodeId, streamKey) 分区的 BigInt 五元组流级水位与领域 slice
    layouts/                     # Studio ⇄ Nexus 单轨壳层、40px 顶栏、1120/1104px & 1600/1584px 迟滞布局
    features/{admin,chat,command,connection,inspector,nexus,onboarding,quota,settings,usage}/
    components/                  # 虚拟列表、CollapseGrid、16 品牌本地 SVG 精灵表、离线 Markdown/KaTeX/Shiki/ECharts
resources/windows-amd64/         # 锁定 SHA-256 的产品私有 preview/ 资产（WebView2Loader.dll + mermaid.min.js）
scripts/                         # check-deps、verify-fixtures、sbx-sync 与多目标构建脚本
testdata/contracts/v1/           # 锁定 SHA 的只读历史契约夹具归档
tests/{bridge,platform,migration}/ # 跨模块/宿主/迁移验收测试（包级测试随包同目录）
docs/{source-extract,verification}/ # 源证据与实测记录
```

导入方向：`cmd/app → bridge、platform、core/app、core/gateway`；`bridge → core/app`；`platform → core/ports 或 domain`；`core/app → 各领域、storage、telemetry`；领域只依赖其输入接口、domain 与共享 transport，storage/telemetry 只实现持久化接口，不反调业务。**`internal/core/...` 严禁直接或传递导入 `mygo`、`cmd`、`internal/bridge`、`internal/platform`、`third_party`、`golang.org/x/sys`、`CLIProxyAPI/v8` 或 `golang.org/x/crypto`**，由 `scripts/check-deps.{ps1,sh} --all-targets --strict` 在全目标 `GOOS/GOARCH` 上基于 `go list -deps -json` 强制门禁。注：`4B` 已物理移除客户端 `internal/core/monitor` 与 `internal/bridge/monitor.go`。前端业务仅调用生成客户端并须通过 `pnpm --dir frontend lint:design`（`taste-gate.mjs`）静态门禁。

## 2. Go Core 的五个状态所有者

### 2.1 连接：候选不是当前连接

一份 `accepted` 快照拥有 server、quota/CAP context、vault binding 与 chat credentialRevision。独立 `candidate{intentID, ctx}`；每次尝试/撤销递增候选版本，**只有发布/忘记**才切换 accepted epoch，不用点击“连接”打断旧聊天。credentialRevision 是推理凭据有效代次，即使 server/epoch 未变也可因换 key 而变。任何 await/I/O 返回后在所有者锁内比对期望版本，不持锁做网络或保险箱 I/O。

|步骤|外部效果及提交条件|失败、取消或被替代|
|---|---|---|
|输入、hold|原生输入收 secret；清草稿；规范地址/key；取消旧 candidate，登记当前所有相关 server 的安全凭据 baseline。|不改 accepted；原生输入句柄一次性且限目标/用途。|
|验证|候选只取 inventory 验证管理访问；准备同一 context 的 quota/CAP clients。|无提前 quota、无 CAP/Chat 换绑；旧 store/ephemeral key 仍可用。|
|串行凭据意图|记住：写新、清之前已确认服务器；不记住：discard；明确 forget 独立且非普通取消。vault 读写在同一个 intent 队列，每步复核版本。|只由协调器按 baseline 补偿已触及记录，不让过时补偿覆盖新意图；无法确认恢复标 tainted，显示真实保存状态，禁止静默 restore。|
|接受/发布|在同一线性化点复核 intent、未取消、凭据结果与版本；发布新的 epoch、quota/CAP/Chat 绑定和偏好；然后取消旧 store，启动额度刷新。|先取得接受权者获胜；之后的取消不能撤回已公开成功。忘记/换 key 取消相应任务并使旧结果无效。|

新端需处理 vault 与 SQLite 无跨存储事务：受保护 baseline/临时记录与非秘密 pending-intent 元数据分开；冷启动遇未 finalize 的意图先对账/补偿，否则要求重新认证，不凭“上次提交中”恢复连接。临时凭据不写 DB、日志或恢复 journal。新端若持久保存失败，必须让用户看到失败并显式选择仅内存，不静默更换安全策略。

### 2.2 传输：并发上限与错误作用域分开

同一 connection context 有 1 个 coordinator（3 permit）；CAP 匿名也借同一 permit，但其响应不写管理鉴权状态。FIFO 等待可取消，取得 permit 后与返回结果前查 ctx/circuit，所有出口释放一次；阻断广播给等待者，不再安排新的 worker。401/403 持续到新 coordinator；管理 429 存更晚 deadline，匿名 CAP 冷却按 resource client，内层 upstream 429 按 account；不要让成功完成的旧请求清空新错误。每个 account 单飞、整批最多 3 worker，管理阻断停止补位。推理、搜索、monitor 各有独立目标白名单/请求构造器，不挪用管理凭据或冷却桶。

标准 `net/http`，不跟重定向、不建 cookie jar 或共享缓存；错误只映射 allowlist。非流请求超时及 declared/actual body 双上限参见合同；用读取上限+1 判超限并关闭响应，不能只信 Content-Length。聊天是持续流，不把普通 4 MiB JSON 缓冲当 SSE 解析器：逐事件读取，行/事件 1 MiB、错误体 16 KiB、ctx 关闭底层 body；对持续流总输出、空闲时长和附件输入另设有界配额（新端具体配置经 M0 压测确认），达到预算应报告中断，不能伪造完成。

### 2.3 读模型：账号渐进刷新与 CAP 的独立状态

`loading → refreshing → completed | failed | cancelled`，inventoryOnly 可从 loading 直接 completed。单次 store 只有一个活跃 op；先发布权威清单，再发现可选 reader 并逐账号 publish。每次回调匹配 epoch/runID 并至多计入一次；维护 planned/processed/succeeded/failed/skipped 的集合而非可重复累加的计数器。单账号异常只改该行，禁用仍保旧 snapshot；终态把剩余 planned 纳入 skipped。诊断同步投影 reader、provider、last success、错误作用域及 fresh/stale，不修改上游账号。

CAP 对 overview、详情、管理统计、手动页分别持任务句柄。详情内 `initial/trends/groups/costs` 各有 `{snapshot+window+generatedAt,requestedQuery,isLoading,error,showingPrevious}`；同一 batch 按序最多一个详情请求在途；begin 保旧，accept 立刻只替换该资源，fail 保旧窗口，retry 复用失败时窗口及 offset/limit。四窗相同才组合展示，不称原子快照。新 generation/请求替换旧句柄；旧 defer 不能清新 loading。切 range 不隐式取数；切 access/连接清空投影。月度 initial 等待已有 details 或可取消，短期 overview 走有界样本。10×500、4/8 MiB 与不完整标志是服务合同，不交给虚拟表决定。

### 2.4 Chat：状态机由 Go 拥有，不由 WebView 拥有

`Send → Validate(confirm, revision, conversationVersion) → Commit(user+assistant streaming+attempt) → Search? → Plan → Stream → Finalize`。每会话一个任务，不同会话独立 context。OpenAI Chat Completions 与 Anthropic Messages 可达；Responses 不在生产图。正文/reasoning/usage 任一有效发布即关兼容重试门；零输出也须是可分类且计划变化的兼容错误，**总尝试 ≤6 含首次**。SSE 按协议终止事件判定，不以 EOF 或 UI channel 关闭为完成。服务拒绝、用户 stop、后台失效、断网、凭据切换是不同终态。Engine/Binding 对每次实际模型 HTTP 请求用单调时钟起止差独立测量 `Duration` / `TTFT`；TTFT 传感器与 `s.published` 重试屏障分离，重试链逐次计量，预搜索、工具执行与相邻重试间隔不并入任一请求。`core/app` 从持久化纳秒值计算 `ChatPerformance`，空样本 fail-closed。

Continuation 不启动第二条平行回复：绑定原触发 turn、原 partial、同一消息新 attempt；按字节跨块保留 pending replay，确认非重复后才追加，完全重复为失败。每约 2 s checkpoint 已确认内容，终态 await writer；对外成功必须在持久化成功后，写失败显式标 unsaved。标题任务在首次成功后异步，限定标题仍为 placeholder，生成输出去引号、截 30 字；checkpoint、标题与 hydration 都携带实体代次及任务 ID。删除先阻止新任务、取消旧任务、排空/失效旧写，事务成功才发 deleted。更新只允许带版本的 UPDATE，禁止后台 upsert 不存在的会话。

### 2.5 双 SQLite WAL 数据边界：DB 提交是可见性的分界

系统将业务状态与高频遥测物理分离为同目录下两座 SQLite WAL 数据库：

1. **`<DataDir>/chat.db`（Schema v5，控制与内容权威库）**：保持老版本物理路径不变，v4→v5 先 `VACUUM INTO` 生成 `chat.db.v4-backup-<UTC>.db` 再单事务升级——`messages` 扩展为 `parent_id` 树状 DAG（无损吸收 `reply_versions` 且维持主链/FTS5/附件引用一致），并新增 5 张 `STRICT` `control_*` 表（含 Journal-First 老连接迁移日记表 `control_migration_journal`、多节点拓扑、虚拟子密钥、路由规则与 MCP 配置）。采用 `NORMAL` WAL 1 写 N 读池；开启 `foreign_keys`，DB/FTS/摘要/引用同事务提交。
2. **`<DataDir>/telemetry.db`（Schema v1，高频遥测与黑匣子库）**：独立承担 `GroupCommitWriter`（`4096` 有界队列反压，锁库不阻塞在途 SSE 且账本守恒）、`telemetry_reservations` 单赢家结算键与 `telemetry_attempts/ledger` 明细、`noOverlap` 成本投影，以及 `3B` `64 MiB/24h`（单条 `≤2 MiB`）双遍脱敏 + `XChaCha20-Poly1305` AEAD `FlightRecorder`。`CryptoShred` 在同库事务内销毁旧 DEK 代际，**绝不截断共享 `telemetry.db` 或 `-wal`**，保障旧密文不可解且账本 100% 完好。

**附件提交协议（`ADR-011 v2`）。** 仅接受宿主原生 picker、宿主侧 `OnFileDrop`（`DisablePageFileDrop: true` 零路径入 WebView）及剪贴板捕获，读字节前经 `EvalSymlinks` 黑名单阻断 `<DataDir>` 与 Vault 目录（含 NTFS Junction/软链接，`0` 字节读取）；句柄池总上限 `64 MiB` 并支持发送排队 `pinned_queued` 续租。检查总量、类型与解码尺寸后写同卷 staging 算 SHA-256 并按哈希 rename，事务提交后发布消息；启动恢复清理过期 staging 与无引用孤儿。非密纯文本草稿在关主窗销毁 WebView 前保活于宿主内存（`HostWindowSession`）。

启动无活跃进程时在一个事务修复 streaming 消息及 attempt 为 interrupted/generationInterrupted，崩溃未结算预算项标 `interrupted_unsettled` 审计态而不冻结额度。导入包遵循 `ADR-009` 预检与同事务提交，不导入任何密钥。

### 2.6 联网搜索与 Agent 工具循环

组合根在 `cmd/app/main.go` 创建搜索专用 HTTP/2 `websearch.NewTransport()`、`CooldownTracker` 与 `websearch.Router`，把 Router 注入 chat Orchestrator；同一组合根还以 `input.NewSearch` 和 vault 创建 `app.WebSearchWorkspace`（`internal/core/app/websearch.go`），再经 `bridge.NewWebSearchService`（`internal/bridge/websearch.go`）暴露 `ListProviders/GetConfig/SaveConfig/PromptKey/SaveKey/ClearKey/TestProvider`。前端只接收 provider 状态、遮罩 hint、冷却时间、固定失败原因、可空费用与配置 revision，不接触明文密钥或供应商原始响应。

`websearch_config` 是 Schema v3 引入、当前 v4 沿用的独立单行表；`WebSearchWorkspace.SaveConfig` 做能力链校验和十进制 revision CAS，storage 层只做该行的事务写入。它与 `SaveLibrary` 的 `settings/memories/skills` 写者没有共享事务边界，因此保存联网配置不会创建 `settings` 行，也不会覆盖 Library 草稿。`messages/reply_versions.tool_steps_json` 只保存终态步骤摘要（fetch 仅 host，search 仅查询摘要），`last_input_tokens` 只表示末轮模型请求输入。

`quick` 数据流为：提交 user+streaming 占位 → 按 searchChain 创建单生成 `websearch.Session` → 至多一次预搜索及受控 fallback → 将 `<web_source id="N">` 摘要注入 prompt → 正常 SSE。`agent` 数据流为：首轮请求带 `web_search/web_fetch` 两个工具与用户 URL 预登记来源表 → 引擎仅在完整合法 tool 批次后返回内存 `RoundContinuation` → 编排层按声明顺序合并工具结果、更新回复级来源表并把结果回填下一轮 → 达到轮次/请求/内容预算或模型停止调用后，以无 tools 收尾。`/translate` 与 `/polish` 标记本地文本处理，即使模型主动要求联网也只返回本地拒绝工具结果。

`RoundContinuation` 不进入公开 DTO，不含渲染器可重放的凭据；Messages 路线保留签名 `thinking`/`redacted_thinking`/`tool_use` 原序块，Chat Completions 路线保留 `tool_calls` 与必要的 `reasoning_content`。续轮请求从该密封 transcript 追加 `tool_result` 或 `role=tool`，不重复首轮用户 turn/图片，不参与跨服务器确认。工具执行最多 2 并发，单生成 provider 请求硬上限 16；`web_fetch` 先将 `sourceId` 解析到来源表 URL，再由 Router 经 `netguard` 校验。停止、删除会话或换绑定使 generation 授权立即失效，迟到 provider/model 结果不得写库，也不会发送收尾轮。

## 3. `:8317` `Relay Edge`、`/v8` 联邦控制面与本地 `/mcp` Hub（`4B` 已退役 `QuotaMonitor v1`）

> 原客户端 `core/monitor`（`QuotaMonitor v1`）已按 `4B` 裁决物理移除（见 `ADR-007`、`INV-027`~`INV-031`）。

1. **本地 `:8317` `Relay Edge` 数据面（`ADR-016`）**：入口经 `16 MiB` `SlabBuffer` + `jsontext.Decoder` `SkipValue()` 扫描器识别路由与签名，同构走 Raw Passthrough、异构走 Discriminated-Union Translator；统一 `PublishBarrier` 与 `RetryBudget{MaxTotalAttempts: 4}` 杜绝首字节发布后重放；`2A` 64 分片 `CacheLinePad` `BudgetLedger` 执行热路径零磁盘 I/O 原子预扣及 `Tier 0/1` `fail_closed` 隔离；`3B` AEAD `FlightRecorder` 记录脱敏加密载荷并支持同库事务粉碎；`cpa` CLI 子命令零污染启动并自动清理死亡 PID 孤儿临时目录。
2. **`1 Local + N Remote` `/v8` 联邦控制面（`ADR-017`）**：`NodeRegistry` 统一管理本地网关节点与远端 `/v8/management/*` 节点（单节点独立 `credentialRevision` 与双车道 `Interactive=4/Bulk=2` 协调器），旧 `/v0` 服仅单次只读探测返回 `ErrLegacyV0UpgradeRequired`；`Change Plan` 采用 `RuntimeEvidence × PersistedEvidence` 双独立证据校验，配合同源只读 `EvaluateRouteDryRun` 与 10-Provider `subauth`（`SameAccountStore` `CanonicalSubjectID` 防串号）。
3. **统一本地 `/mcp` Hub（`ADR-019`）**：汇聚 `@builtin/websearch`、`internal/platform/proc` 托管的 `stdio` Server（L3 命令准入 + `< 2s` 孙进程树收割）与 `netguard` 保护的 `Streamable HTTP` Server；物理隔离三套时钟（`2m` L3 确认句柄 / `330s` Studio 非模态审批等待不扣减 `120s` 工具执行计时 / `<=15m` 写工具租约）；外部无头 `/mcp` 走无锁原子快照 `< 50 µs`（0 堆分配）快拒；`cpa mcp grant` 经单用户 ACL 通道校验 peer PID/SID 后由宿主独占拉起默认取消的原生 L3 确认框。

## 4. Bridge（14 个绑定服务）与 `Studio ⇄ Nexus` 前端

`internal/bridge` 通过 `mygo.Bind` 仅向可信本地主窗暴露以下 **14 个业务 Service**（全量核验 `mainAccess` 主窗 caller 与非零 HWND，不暴露 SQL、磁盘路径读接口或任意 HTTP 透传）：

|#|Service|核心职责与隔离边界|
|---|---|---|
|1|`Preview`|`ADR-006 v3` 隔离预览生命周期、停靠/独立窗控制与原生导出（Core 权威重读 active artifact）|
|2|`System`|只读运行时健康摘要（`Health`）|
|3|`Operations`|通用异步操作快照、取消与有序帧订阅（`GetSnapshot`/`Cancel`/`Watch`）|
|4|`Connection`|候选与已接受连接状态机、原生管理密钥输入句柄（`PromptManagementKey`/`Connect`/`ForgetConnection`）|
|5|`Quota`|`/v8` 账号清单与额度刷新、诊断投影（`nodeLifetime` 引用计数单飞）|
|6|`CAP`|CAP 10 时间窗账务概览、明细分页、`noOverlap` 投影与单资源重试|
|7|`CPAAdmin`|`/v8/management/*` 联邦节点管控、双证据 `Change Plan`、L3 原生确认写入与 27+40 金丝雀零泄露脱敏|
|8|`Chat`|消息 DAG、SSE/Responses、`16ms` `ChatDeltaFrame`/`GetLiveSnapshot`、并发 `Arena`、`ForkFromTrace`、`ADR-011 v2` 附件池与宿主内存草稿|
|9|`WebSearch`|多 Provider 联网链、独立 `NewSearch` 密钥桶与单生成去重测试|
|10|`Desktop`|外链原生确认、`SetPrivacyShield`（联动 `SetContentProtection`）、深链导航与托盘状态投影|
|11|`Preferences`|`CPAQuota.ui.json` 白名单外观偏好原子读写（≤64 KiB，严禁写入凭据/地址）|
|12|`Gateway`|`:8317` `Relay Edge` 状态、虚拟子密钥与 `2A` 预算、路由泳道、`EvaluateRouteDryRun` 与 `3B` 黑匣子粉碎|
|13|`Fleet`|`1 Local + N Remote` 多节点视图、跨节点 `Change Plan` 与 L3 受控凭据按引用分发|
|14|`MCP`|`/mcp` Hub 上游注册（`stdio` L3 准入 / HTTP `netguard`）、`mcp_auth` 密钥、`330s` Studio 审批与写租约吊销|

1. Core 登记操作再返回 receipt；相同用户意图只绑定一次，点击连发由对应 use case 去重/拒 busy。查询可重做，有副作用命令不因超时自动重送。
2. 前端状态按 `(nodeId, streamKey)` 分区维护 **`BigInt` 五元组 `StreamWatermarkEnvelope`**（支持 `> 2^53` 精确序数）；可替换快照允许跳号，连续 `16ms` `ChatDeltaFrame` 严格检缺并触发单飞内存权威 `GetLiveSnapshot` `resync`，**绝不重新执行原生成命令**。
3. 慢端队列有硬上限，连续文本在 `16ms` 帧窗内合并不静默丢字；溢出标 `resyncRequired` 或关闭订阅读快照；终态由 Core 权威查询，不依赖广播必达。
4. `Cancel(epoch,id)` → registry 校验 → cancel context → 队列/permit/SSE reader 退出 → Core 提交最终状态。关主窗销毁 WebView 仅释放前端订阅与渲染内存，不把 channel EOF 误判为模型 EOF。

**`5A-Refined` 工作台与 Design System 2.0。** 前端收敛为 `Studio 工作 ⇄ Nexus 控制` 唯一互斥左轨（Nexus 4 舱完整保留 CAP 10 时间窗账务与日志），配 `40px` 顶栏（三维拓扑胶囊 + `••••@••••` 隐私护盾）、`1120/1104px` 与 `1600/1584px` 迟滞防抖、`CenterStage` `68ch` 居中零折行跳变与 `Omni-Inspector` 四级方向性推退栈；全站遵循 OKLCH 7 级海拔（暗色 `C <= 0.005`）、零过冲曲线 `cubic-bezier(0.19, 1, 0.22, 1)`、本地 16 品牌 SVG 精灵表与 14 规则 `taste-gate.mjs` 静态门禁。输入区严守中文 IME `isComposing/229` 防误发、高频流与右舱开合期间 `<textarea>` 零重挂，以及上滚 `followTail=false` 锚点稳定。

## 5. 平台窄接口与验证矩阵（`INV-035` 严守真实性）

### 5.1 跨平台窄接口适配

|接口/能力|Windows (`amd64`/`arm64`)|macOS (`arm64`/`amd64`)|Linux (`amd64`/`arm64`)|不可用/违规时|
|---|---|---|---|---|
|SecretStore (`Vault`)|DPAPI CurrentUser + 单用户不可继承 DACL + 防重解析点|`purego` `DataProtectionKeychain` (`ThisDeviceOnly` + `mlock`) + `XChaCha20-Poly1305` AEAD（未签名开发构走 `Argon2id`）|`CPA_VAULT_KEY_FILE` (`0400/0600`) → `Argon2id` → `purego` `libsecret` + `XChaCha20-Poly1305` AEAD|严格 Fail-Closed 返回 `ports.ErrStorageUnavailable`（永不回退明文；已删除 `vault_other.go`）|
|Preview (`--cpa-preview-helper`)|`KILL_ON_JOB_CLOSE` Job Object + STA + InPrivate + `_22` + `--proxy-server="socks5://127.0.0.1:9" --proxy-bypass-list="<-loopback>"`（`arm64` 保持 `windowsARM64MatrixVerified=false`）|`kqueue EVFILT_PROC` + 无桥非持久 `WKWebView` + 首帧前同步 `WKContentRuleList`|单线程首行 `unshare(CLONE_NEWUSER\|CLONE_NEWNET)`（不拉起 `lo`）+ Ephemeral `WebKitWebView`|`Supported() == false` 退回 Shiki 离线源码 + 复制|
|Process Tree (`proc`)|Job Object (`KILL_ON_JOB_CLOSE`，无 `BREAKAWAY_OK`)|`Setpgid` + `-pgid` 进程组收割|`Setpgid` + `-pgid` + `Pdeathsig: SIGKILL`|拒绝启动未受控子进程|
|Resident & Native UI|0-WebView 托盘（3s STA `b.env` 释放 + `K32EmptyWorkingSet`）、`mygo/ui` `328px` `TrayFlyout`、`<5ms` `Alt+Space` 指令窗、默认取消 L3 确认框|菜单栏、`mygo/ui` 原生确认/秘密框与托盘触点|桌面托盘 / `--gateway` 无头服务模式|无图形桌面时 `cpa mcp grant` 100% 拒绝提权|

### 5.2 平台验证矩阵（按实际执行证据分栏，严禁以交叉编译代真机）

|目标平台|当前验证级别|已实际执行并观察通过的证据|未运行项与显式门禁说明|
|---|---|---|---|
|`windows/amd64`|**物理真机实测通过**|Win32 DPAPI Journal-First 幂等迁移（`T11`）；关主窗后 `0` 个 `msedgewebview2.exe` 且空闲私有工作集 `0.72 MB`（`< 35 MB`，`T20a`）；NTFS Junction/符号链接 `0` 字节拦截与附件池（`U17`）；`mygo/ui` 默认取消 L3 框与隐藏零轮询托盘（`U18a`/`U18b`）；真实 WebView2 13 项预览逃逸矩阵（含 `WebSocketLoopbackGateway` `TCPStateNew=0 && HTTPUpgradeHits=0`）；`stdio` 孙进程树收割实测 `21.8ms`（`T17`）；`GetExtendedTcpTable` peer PID/SID 校验防混淆代理（`T19`）。|代码签名签发与面向外部发布的安装器浸泡仍需发布阶段单独执行。|
|`linux/amd64`|**云端 Linux 内核实测通过**|全仓 Go 包 `CGO_ENABLED=1 go test -race` 全绿；`vault_unix_test.go`（`0600`/`0644`/symlink/`Argon2id` 门禁）与 `kek_linux_pure_test.go` 全绿；`helper_linux_test.go` 实测 `CLONE_NEWUSER\|CLONE_NEWNET` `ENETUNREACH`（`host accepted=0`）；`T17` 进程组收割实测 `4.75ms`；`T18` 无头 `/mcp` 快拒基准 `p99 < 50 µs`；前端 `taste-gate` + `vitest` + `vite build` 全绿；六目标 `CGO_ENABLED=0` `mygo build` 与 `check-deps --all-targets --strict` 全绿。|Linux 图形桌面 WebKitWebView 渲染壳交互未在物理桌面发行版运行。|
|`windows/arm64`|**仅交叉编译与静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译通过；`scripts/check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**（无物理 ARM64 Windows 硬件）；预览沙箱在源码中通过 `windowsARM64MatrixVerified = false` 诚实保持 `Supported() == false`，直至完成真机 13 项逃逸矩阵并锁定 ARM64 `WebView2Loader.dll` 摘要。|
|`darwin/arm64`、`darwin/amd64`|**仅交叉编译与静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译通过；`scripts/check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**（无物理 macOS 真机）；`DataProtectionKeychain`、`WKContentRuleList` 与 GUI 生命周期待真机实测验收。|
|`linux/arm64`|**仅交叉编译与静态依赖门禁**|`CGO_ENABLED=0` 生产交叉编译通过；`scripts/check-deps --all-targets --strict` 通过。|**未在对应物理真机运行**（无物理 ARM64 Linux 真机）；内核 `unshare` 与图形交互待 ARM64 实机验收。|

共享默认关闭；开时输出 opaque UUID、“账号 N”、固定 provider/window/unit、读数、时间与状态，上限沿用 64 项/65536 B；关时写空，失败记待清除并在可用时重试。不传 URL、auth_index、email、原始错误/账号 ID。通知固定文案+UUID，深链只接白名单路径（无 userinfo/端口/fragment/额外参数）。

## 6. M0：四项硬门（计划，不是结果）

|门|实验与通过证据|失败分支|
|---|---|---|
|M0-1 工具链/宿主|先配置 Go 1.27+（当前给定 1.26.2），记录 Go、Node、pnpm、mygo tag/commit、Windows/WebView2 版本。最小绑定生成→TS typecheck→dev 热重载→生产构建，禁 CGO 的 Core 独立编译；Windows 发布物在无开发服务器时启动并调用绑定；说明所需 WebView2 runtime，非“无任何前置”。|工具链/宿主不能构建则停止业务接壳；区分 Core 与宿主各自 CGO 需求，重开 ADR-002。|
|M0-2 流与取消|建议固定合成负载为 100 帧/s×60 s，逐帧编号；正常、慢消费者、断订阅、换 epoch、重复取消各跑，记录最大队列/内存与 goroutine 基线。重订后文本逐字等于生产者、终态一次、无二次模型请求，100 次取消后资源回稳；记录机器与观察期限。|合并/有界队列或 snapshot 修正后重跑；不得改无限队列或静默丢字。|
|M0-3 静态预览隔离|独立窗与可信主窗对照：无敏脚本标记不变、桥探针不可用且宿主计数为零、受控本地观测器未收到导航/子资源/DNS 请求；检查脚本/iframe/CSS/图片、外部 scheme、文件选择、开窗及持久状态。主窗绑定仍正常，关闭重开不共享存储。记录配置、计数、观察盲区。|无法观测或任一失败均不放行此实现；改平台原生无桥 WebView 重测，源码+复制仅是安全降级，不将隔离项记作已通过。|
|M0-4 本地闭环|真实 Windows：纯 Go 驱动启 WAL/FTS 并写读检索、重启恢复；DPAPI 写读/锁定或损坏时拒绝降级，原生输入/日志检查。托盘在 Explorer 重启后恢复，后台固定文案通知可导航，权限拒绝有明确状态。|逐项记录被阻塞的适配器/OS 版本，修复重测；不得用内存 fake 或只看构建代替宿主证据。|

四门均取得对应证据才进入正常业务开发；若产品选择删减能力，须先重开 ADR 和首发门槛，不能把删减称为原实验成功。macOS/Android 移植须在各自 host 重跑相关门，并另验钥匙串/Keystore、打包、生命周期、输入法与预览，Windows 结果不可外推。
