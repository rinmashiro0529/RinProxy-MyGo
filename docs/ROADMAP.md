# 可执行路线图：Windows 首发 → macOS / Android

本文是工作包授权边界和验收清单，**不是任务开工、平台支持或发布证明**。源基线 `33691651160feefb4df4cd1cd00ac1f507b7f2ee`。依赖用 WP 编号，INV 对应 [CONTRACTS §6](CONTRACTS.md)，M0 门见 [ARCHITECTURE §6](ARCHITECTURE.md)。目录均相对仓库根，包内测试随实现；跨仓项不因此获得写权限。

## 开工前需用户拍板

|决策 / 最晚门|建议与替代|不决定的影响|
|---|---|---|
|工具链/依赖与 M0 实验授权 / WP-00|并行安装/选择 Go 1.27+ 而非覆盖全局 1.26.2，记录固定 mygo 版本和复现环境。可用专用 Windows 测试机。|不安装依赖，不把草案当 Spike 结果。|
|QuotaMonitor 归属、协议与首发范围 / WP-17 前|推荐一个权威 Go 服务及维护人，同一服务保留 v1、新增协商 v2；可留源仓或独立仓，不把服务 vendoring 成客户端私有 fork。若暂不动服务，Windows 仅做 v1 能力/缓存/对账，不提供假注册。|不承诺非 Apple 完整远端订阅；若首发硬需 v2，发布门等待服务。|
|草稿持久化、默认值与删除范围 / WP-11 前|推荐用户显式启用，默认内存兼容源端；或首版仅内存，不建 draft schema。不记住凭据仍不等于不存聊天。|冻结该政策之前不落盘草稿，不把内存草稿列入 iOS 迁移。|
|iOS 导出器 PR 节奏、交换格式和冲突策略 / WP-16 前|推荐先评审逻辑包 v1/fixtures，再分别实现源导出和目标导入；冲突整批拒绝，serverIdentifier 可省略。可延期源 PR，清楚标记未打通。|仅导入合成包不能标“支持从 iOS 迁移”；真实样本需另行同意。|
|各端小组件、推送、自动更新与签名 / WP-19 前|推荐 Windows 首发托盘/紧凑窗/本地通知/深链，v2 先支持无推送；Widgets/WNS、WidgetKit/APNs、App Widget/FCM 后置按端批准。自动更新默认不开启，按分发渠道另定签名与回滚。|未验证能力标不可用；若首发必需某通道，则把相应真机/服务商门禁前移。|
|原生预览退路和真实环境 / WP-02、WP-21 前|MyGo 隔离不成立先试原生 Adapter；仍不成立建议仅源码+复制、显式修改里程碑，不降低安全要求。实服、账号、签名、推送、实例/成本由用户指定和授权。|未授权只做合成验证；无实机或发布凭据不得勾选发布门。|

## 验收和执行分层

- **G（Core 合成）**：锁定 fixture/假时钟/可暂停 transport/临时 DB，普通 `go test ./internal/core/...`，在支持 race 的主机另跑 `go test -race ./internal/core/...`；变更涉及 bridge/服务则增加对应包。race 本身需 CGO/平台编译器，**不与生产 `CGO_ENABLED=0` 设在同一条命令**。交叉编译验证生产 Core SDK，不证明宿主可运行。
- **F（Frontend 合成）**：目标脚本 `pnpm test`、`pnpm typecheck`，生成绑定 diff、slice reducer/无障碍/格式化/虚拟列表测试。只模拟网络不会覆盖系统 WebView、中文 IME 或通知权限。
- **D（桌面/设备）**：实际 host 记录 OS、runtime、构建版本、输入、预期/观察、日志摘要与失败项；M0 的 4 门均有反例。**R（真实环境）**：只用获准的限定 CPA/CAP/推理/监控实例与测试账号；签名、推送收件、真实 iOS 导出样本分开留证，不提交凭据/私人对话。
- **模型建议**：L=轻量模型，限扫描、向量枚举/机械映射；I=实现模型，负责边界已定的实现与单测；A=强推理模型，负责任务竞争、安全/跨进程一致性和最终验收。下表是未来建议，不是要求现在开子代理。允许并行只针对前置齐备、写集不重叠的包。

> 状态口径：`已完成（合成/窄D）` 只表示已有 G/F 合成证据或限定范围的 Windows D 子集证据，不表示完整桌面验收或任何 R 层实服验收；`部分完成` 表示仅有子集证据或既定降级退路；`未开始` 表示当前仓库没有实现与验收记录。逐 INV 缺口以 [WP-20 回归矩阵](verification/wp-20-regression-matrix.md) 为准；WP-02 的 M0-3 渲染预览隔离按 ADR-006 延期，WP-16 仅有 Go 合成导入器（无前端 UI、无 iOS 导出器 PR）。

### Phase 0 · 证明薄壳可用，而非搭出展示页

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-00 锁工具链、最小主窗与生成绑定|工具链授权|根 Go/前端工具链清单及 lockfile、`cmd/app/`、`frontend/`、`scripts/`、`docs/verification/`|INV-034/035；D M0-1：开发热重载、生产启动、无 dev server、生成 TS 实际可调用；记录 Core 与 host 各自构建条件。|I 搭建，A 审锁版|已完成（合成/窄D）|
|WP-01 高频流/背压/取消原型|00|`internal/{bridge,core/app}/`、`frontend/src/{bindings,stores}/`、`tests/bridge/`、`docs/verification/`|INV-033；G+F+D M0-2，慢端/掉线/乱序/100 次取消，重订不重发，记录队列与资源回落。|A 设计，I 压测|已完成（合成/窄D）|
|WP-02 独立预览安全门|00|`internal/platform/preview/`、`hosts/windows/`、`tests/platform/`、`docs/verification/`|INV-024；D M0-3，同机对照主窗，验证 JS、IPC、外连/导航/存储均隔离；不通过走原生层再验。|A 主责，I 记录|部分完成|
|WP-03 本地能力样机与 M0 结论|00；结论等 01/02|`internal/{core/storage,platform}/`、`cmd/app/`、`tests/platform/`、`docs/{ADR.md,verification/}`|INV-002/025/032/035；D M0-4：WAL/FTS、DPAPI、托盘恢复、通知；四门分别列通过/失败/未测，修复后重跑。|I 验宿主，A 决定 go/no-go|已完成（合成/窄D）|

**出口：**四门有实测证据、锁定工具链和框架版本；平台原生退路未验证不能放行预览。有阻断则停在 M0，正式变更范围须重新批准。

### Phase 1 · Windows 安全连接、额度与账号诊断

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-04 共享 fixtures 与包依赖守卫|03|`testdata/contracts/v1/`、`scripts/`、`internal/core/domain/`、`tests/bridge/`|INV-007/009/010/027/034；G：五份逐字节/hash，缺向量失败；构造非法 import 被门禁拒绝。|L 校验，I 接线|已完成（合成/窄D）|
|WP-05 只读 HTTP、管理/资源/账号三级冷却|04|`internal/core/{transport,domain}/`|INV-001/004/005/006/007；G+race：取消与完成竞争、超过上限、共享 peak≤3、401 后第二调用无网络。|A 并发设计，I 实现|已完成（合成/窄D）|
|WP-06 连接事务、原生输入、保险箱|05|`internal/core/{connection,app}/`、`internal/platform/{secret,input}/`、`internal/bridge/`、`tests/platform/`|INV-001/002/003/019；G+race 延迟 save/remove、取消/替代/forget；D 用 Windows vault 验证 rollback 和不记住。|A 主责|已完成（合成/窄D）|
|WP-07 账号/三类额度 reader 与刷新|05|`internal/core/{quota,domain}/`、`testdata/quota/`|INV-007–012；G+race：精确数字、单位、cache≠stale、取消守恒、未知 provider 不造请求。|I，L 机械映射；A 审解析|已完成（合成/窄D）|
|WP-08 首个垂直闭环与诊断|06/07|`internal/{bridge,core/app}/`、`frontend/src/`、`tests/bridge/`|INV-002/003/011/012/032/033；F+D：未连接引导→连接→渐进列表/详情→切换失败保旧；读屏和视觉使用同一遮挡。|I，A 验收|已完成（合成/窄D）|

**出口：**合成管理错误不会越权，三类额度与诊断可用；只有获准做 R 后才登记已兼容某个真实 CPA 实例。06/07 可在确定共享类型后分开实施。

### Phase 2 · CAP 统计：失败不遮住其它资源

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-09 CAP decoder、窗口/预算/聚合/四资源状态|05/08|`internal/core/cap/`、`testdata/cap/`|INV-005/006/013–018；G+race：UTC 闰月、4/8 MiB、10 页漂移、UInt64 溢出、TPS 冲突、retry 原 offset。|L 列 DTO，A 审统计，I 实现|已完成（合成/窄D）|
|WP-10 CAP 工作区、趋势/费用/明细|09|`internal/bridge/`、`frontend/src/{features/usage,stores,components,bindings}/`|INV-013–018/033；F+D：5000 行虚拟表，UInt64 精确表格，月视图网络计数只有 initial，展示旧窗、截断与 retention。|I；A 验收|已完成（合成/窄D）|

**出口：**界面既区分汇总与样本，也区分缺数据与真正的零；R 单列插件版本、路由权限及时间范围，不能由 mock 签发兼容声明。

### Phase 3 · 本地数据与 AI 对话

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-11 SQLite 单写者、附件、恢复与草稿政策|03/04，schema/草稿授权|`internal/core/storage/`、`internal/platform/paths/`、`tests/migration/`|INV-022/025/026；G+race+D：在 rename/commit/GC 各点中断，重启保引用、终态、摘要与 FTS；坏附件隔离。启用草稿方案才测跨重启恢复。|A 设计事务，I 注入故障|已完成（合成/窄D）|
|WP-12 双协议引擎与满/断流判定|05/06|`internal/core/chat/`、`testdata/chat/`|INV-019/020/021；G+race：两种 SSE、文本伪终止、reasoning/usage 后零重试、未输出最多 6 次总尝试；无 Responses 路径。|A 主责，I 构造帧|已完成（合成/窄D）|
|WP-13 会话编排/续写/删除/标题/凭据确认|11/12|`internal/core/{chat,app,storage}/`、`internal/bridge/`|INV-019/021/022/025/033；G+race：换 key 后确认无效、删除竞态、2 s checkpoint、截断确认和停止，续写无字不报成功。|A 主责|已完成（合成/窄D）|
|WP-14 记忆/技能/五搜索 provider 与 prompt|11/12|`internal/core/chat/`、`testdata/chat/`|INV-002/004/023；G：60k 整 turn、最近两条含图 user 消息、各 provider 请求结构、无 key/异常退化、诊断不含 URL 密钥。|I；L 做 fixture，A 审隐私|已完成（合成/窄D）|
|WP-15 桌面聊天工作区与本地富内容|02/13/14|`frontend/src/`、`assets/`、`internal/{bridge,platform/preview}/`|INV-020–025/033；F+D：离线公式与语法、长流用户上滑不抢焦点、编辑/重生确认、预览重跑隔离矩阵，普通 Markdown 不外连。|I，A 验输出安全|已完成（合成/窄D）|
|WP-16 迁移格式、预检和跨端对账|11/13；导出 PR 决策|`internal/core/storage/`、`tests/migration/`、`testdata/migration/`、`frontend/src/features/chat/`、`docs/verification/`；源端 PR 单独授权|INV-025/026；G+F：旧 inline/外置、截断包、路径/重复 ID、幂等及回滚。R：用已发布 iOS exporter 实际包比条数、关系、哈希，缺源端只能标合成通过。|A 格式与兼容，I 实现|部分完成|

**出口：**完整消息/中断/续写与本地数据可用；迁移、草稿状态按实际决议标识。11/12 可并行；13/14 共享 chat 写集须分文件或串行合并，不重复实现引擎。

### Phase 3a · 多 Provider 联网搜索与按需 Agent 工具循环

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-25 Stage A：多 Provider 框架、Exa v2 搜索、原生搜索密钥录入与专用 HTTP/2 Transport|WP-14；密钥改动授权|`internal/core/websearch/`、`internal/core/chat/search.go`、`internal/platform/input/registry.go`、`internal/core/app/websearch.go`、`internal/bridge/websearch.go`、`cmd/app/main.go`、搜索设置 UI|`internal/core/websearch` 五家 conformance、Exa v2 highlights/费用/recency、`input.NewSearch` 跨桶隔离、专用 Transport；合成 G+F。|I 实现，A 验收|已完成|
|WP-26 Stage B：`netguard` 解耦、Exa `/contents`、单生成代际 Router、隔离式增量 Schema v3 与独立联网设置页|WP-25；schema v3 授权|`internal/core/netguard/`、`internal/core/websearch/fetch_core.go`、`fetch_exa.go`、`router.go`、`cooldown.go`、`internal/core/storage/` v3 相关文件、联网设置 UI、迁移测试|公网/CPA 排除、固定 IP 拨号、Exa contents、单生成单飞/冷却/预算、`websearch_config` 与 `SaveLibrary` 隔离、v1 投影兼容；合成 G+F。|I 实现，A 验收|已完成|
|WP-27 Stage C：Stage C0 双路由实测、引擎双协议不透明续轮重构、Agent 按需工具循环与前端步骤时间线闭环|WP-25/26；C0 实网费用授权|Stage C0 临时探针与 `docs/verification/ws-00-spike.md`；`internal/core/chat/engine.go`、`sse.go`、`policy.go`、`agent.go`、`generation.go`、`orchestrator.go`、`continuation.go`、`internal/core/app/chat.go`、`tests/bridge/chat_test.go`、前端工具步骤/双视图用量|C0 限定 R 层双路由两轮证据；G：tool batch seal、续轮签名块、quick fallback、预算收尾、Stop/删除/换绑定竞态、续写/版本切换。前端时间线闭环处于收尾。|A 主责，I 实现|实施中/收尾|
|WP-28 Stage D：受限 HTTP MCP、可选 stdio 托管与可选 SearXNG 适配器|WP-27 真实缺口；逐项独立授权|待定；若引入 MCP SDK/stdio 托管须先单独评审依赖、Windows Job Object、回退与配置导入|未立项、未实现、无验收证据；不得用 Stage A–C 文档宣称已支持 MCP。|待定|未启动/按需独立立项|

**出口：**WP-25/26 的 synthetic 门禁已存在并可复跑；WP-27 只有完成前端闭环与全量门禁后才能标完成。Exa 实测只证明限定 C0 场景，不证明所有 CPA 路由、所有模型或 Stage D 能力。

### Phase 4 · 监控、桌面集成与 Windows 首发门

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-17 v1 能力、缓存、幂等/终态对账客户端|04/06/11，服务归属决策|`internal/core/monitor/`、`internal/bridge/`、`frontend/src/features/connection/`|INV-027–031；G+F：session/capabilities/lifecycle fixtures、202/429/507、forget≠stop，无 Apple 活动时不注册。|A 对账设计，I 实现|已完成（合成/窄D）|
|WP-18 v2 协商与无推送订阅|17；服务 owner 批准协议与服务改动|本仓 `internal/core/monitor/`、`testdata/monitor/`、`tests/bridge/`；服务端只在另授权的权威仓、单独发布|INV-027–031；G：旧 v1 客户端对照、无 binding 创建、binding CAS、撤权与回放；R 对实际已部署 v2 验证。未部署时不可标可用。|A 主责协议，I 客户端|未开始|
|WP-19 Windows 常驻/脱敏投影/深链|08/15/17，能力分期决策|`internal/platform/{desktop,paths}/`、`hosts/windows/`、`cmd/app/`、`frontend/src/layouts/`|INV-024/030/032；F+D：多屏 DPI/IME、托盘恢复、拒通知、深链只导航、关闭共享清空。签名更新另行授权。|I，A 审信任边界|已完成（合成/窄D）|
|WP-20 集成与回归演练|10/15/16/17/19；要求 v2 则加 18|`tests/{bridge,platform,migration}/`、`scripts/`、`docs/verification/`|INV-001–035；G+race/F/D：干净构建/升级恢复、反复 cancel/rebind、5000 行与长流同机，核对每个 INV 有测试和证据等级。|L 汇索引，I 复现，A 判门|已完成（合成/窄D）|
|WP-21 Windows 首发验收与交付|20；真实实例/签名/发布授权|`hosts/windows/`、`scripts/`、`README.md`、`docs/verification/`|INV-002/024/027/031/035；R+D：指定 CPA/CAP 与双推理协议、用户批准的监控能力及迁移范围；干净 Windows 安装/更新或回退，列已测 OS/不支持能力。实际发布须再授权。|A 验收，人工持凭据签发|未开始|

**出口：**Windows 首发必须有业务合成和真实桌面证据；无法取得实服/签名等门槛时只可交候选。v2、iOS 导出、远推若延期须有用户批准的功能清单，不把“不支持”标成“通过”。

### Phase 5 · macOS / Android 移植与通道扩展

|包 / 目标|前置|允许改动|覆盖 / 验收|执行|状态|
|---|---|---|---|---|---|
|WP-22 macOS 宿主与发布候选|21|`hosts/macos/`、`internal/platform/` 的 darwin Adapter、`frontend/src/layouts/`、`tests/platform/`|INV-002/024/025/032/035；G+F+D 在 macOS 测 Keychain 锁定、WKWebView隔离、菜单栏、通知、睡眠恢复；R 签名/公证与真实连接。|I 移植，A 审宿主|未开始|
|WP-23 Android 宿主与移动体验|21|`hosts/android/`、`internal/platform/` 的 android Adapter、`frontend/src/layouts/`、`tests/platform/`|INV-002/020/024/025/032/035；G+F+D：Kotlin/Gradle 构建 APK/AAB，真机 Keystore、系统返回/IME/旋转、进程被杀后恢复、预览隔离；R 测实际安装包/渠道。|I 移植，A 审生命周期|未开始|
|WP-24 按端扩展原生小组件/远推|18 + 对应 19/22/23，分别授权|对应 `hosts/`、`internal/platform/`、`internal/core/monitor/`、`tests/platform/`；投递服务另仓审批|INV-028–032/035；G 验脱敏/权限/退避；D+R 分通道实测 WNS/Widgets、APNs/WidgetKit、FCM/App Widget 的失效/撤销/收到/展示。无已测通道则保留前台读取。|A 审协议与授权，I 按端实施|未开始|

**出口：**22/23 可分别做能力验收、分别发布；若共享 layouts 同改需协调合并。每端保留独立的不支持清单；APK/AAB 构建、macOS 公证、服务端投递成功均不等同于对应设备已显示内容。

## 失败处理与证据归档

每包记录源 SHA、目标提交、平台与版本、命令/输入、实际结果和未测原因；以 INV 编号关联测试名。合成测试不连接用户实例，诊断不收集秘密。并发/权限/数据损坏反例失败即阻断相应阶段；先收回功能开关、隔离失效 Adapter 或保留旧版本，不能清空用户库作为修复。涉及 schema 的回退从验证过的一致性备份恢复，不让旧二进制直接写新格式。生产部署、签名、远程变更和费用不在本文授权内。
