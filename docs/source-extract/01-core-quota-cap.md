# 域 1 源事实提取：连接、网络与限流、账号与额度、CAP 用量统计、共享合同夹具

> 提取对象：`<local-ios-baseline-snapshot>`（`cpa-quota-baseline/ios-reference`，`main`，精确 SHA `33691651160feefb4df4cd1cd00ac1f507b7f2ee`）。  
> 提取方式：只读源码/测试/文档扫描。未运行测试、未访问真实 CPA/CAP、未读取其他无关本地工作区目录。下文所有路径均相对源快照根目录；行号为该快照中的实际行号。代码符号、字段名和端点保持原文。

## 1. 源基线元数据与覆盖范围

### 1.1 基线确认

- `git -C <snapshot> rev-parse HEAD` 实际输出：`33691651160feefb4df4cd1cd00ac1f507b7f2ee`。
- 顶层确认存在 `Sources/`、`Tests/`、`docs/`、`.git/`、`Package.swift` 等。
- 允许范围内文件数量（按文件系统枚举）：`Sources/CPAQuotaKit/` 31 个、`Sources/CPAQuotaUI/` 36 个、`Tests/CPAQuotaKitTests/` 54 个、`Tests/ContractFixtures/` 5 个、`docs/` 30 个。

### 1.2 本次实际读取或定向检索的文件清单（65 个）

**`Sources/CPAQuotaKit/`（23）**：`AccountIdentity.swift`、`CAPUsageAggregation.swift`、`CAPUsageAnalytics.swift`、`CAPUsageClient.swift`、`CAPUsageCosts.swift`、`CAPUsageRequestPage.swift`、`CAPUsageStats.swift`、`CAPUsageStore.swift`、`CAPUsageWindow.swift`、`ChatSecretStore.swift`、`CPAAPIKeyDiscovery.swift`、`CPAClient.swift`、`CPAClientAPIKey.swift`、`CPAError.swift`、`CPAModelCatalogClient.swift`、`CPAQuotaStore.swift`、`CPAServer.swift`、`CredentialStore.swift`、`HTTPTransport.swift`、`Models.swift`、`QuotaParsing.swift`、`QuotaRequestLimiter.swift`、`WireDecoding.swift`。

**`Sources/CPAQuotaUI/`（9）**：`AccountDetailSheetView.swift`、`AccountDiagnosticPresentation.swift`、`AccountsDiagnosticsTabView.swift`、`CAPUsageCoordinator.swift`、`CAPUsagePresentationModels.swift`、`CAPUsageTabView.swift`（定向检索）、`CPAQuotaSession.swift`、`ErrorPresentation.swift`、`QuotaPresentation.swift`。

**`Tests/CPAQuotaKitTests/`（25）**：`AccountDiagnosticPresentationTests.swift`、`CAPFrontendPresentationTests.swift`、`CAPUsageAggregationTests.swift`、`CAPUsageAnalyticsTests.swift`、`CAPUsageClientTests.swift`、`CAPUsageCoordinatorTests.swift`、`CAPUsageCostTests.swift`、`CAPUsageRequestPageTests.swift`、`CAPUsageResourceTests.swift`、`CAPUsageStatsTests.swift`、`CAPUsageStoreTests.swift`、`CAPUsageWindowTests.swift`、`CAPWorkspaceReliabilityTests.swift`、`CPAAPIKeyDiscoveryTests.swift`、`CPAClientTests.swift`、`CPAQuotaStoreTests.swift`、`CoreModelTests.swift`、`CredentialStoreTests.swift`、`HTTPTransportTests.swift`、`IntegrationPresentationRegressionTests.swift`（测试名索引）、`IntegrationSessionRegressionTests.swift`（测试名索引）、`MonitoringContractTests.swift`、`QuotaParsingTests.swift`、`ReviewRegressionTests.swift`（测试名索引）、`ScenarioTransport.swift`。

**`Tests/ContractFixtures/`（5）**：全部 5 个 JSON 文件，详见第 6 节。

**`docs/`（3）**：`CAP_USAGE_BACKEND.md`、`RELEASE_GATES.md`、`VERIFICATION.md`。

> 说明：`IntegrationSessionRegressionTests.swift`、`IntegrationPresentationRegressionTests.swift`、`ReviewRegressionTests.swift` 本次用于测试名/覆盖点索引；未逐行展开全部 887/320/252 行。其余列名文件为核心事实的完整或定向读取来源。

## 2. 连接管理、地址安全与事务（Connection & Auth）

### 2.1 URL 规范化与安全拒绝规则

`CPAServer` 是不可变值对象，`identifier == baseURL.absoluteString`（`Sources/CPAQuotaKit/CPAServer.swift:3-5`，符号 `CPAServer.identifier`）。

字符串入口 `CPAServer.init(baseURL: String)`：

- 先 `trimmingCharacters(in: .whitespacesAndNewlines)`；空白的去除只发生在首尾（`Sources/CPAQuotaKit/CPAServer.swift:7-12`）。
- 含反斜线 `\` 或无法构造 `URL` 即抛 `CPAError(.invalidServer)`（`Sources/CPAQuotaKit/CPAServer.swift:8-11`）。

URL 入口 `CPAServer.init(baseURL: URL)` 的安全 invariant（`Sources/CPAQuotaKit/CPAServer.swift:15-44`）：

- scheme 必须为 `https`（大小写不敏感），随后统一改写为小写 `https`（`Sources/CPAQuotaKit/CPAServer.swift:16-25`）。
- host 必须存在且非空；host 统一 lowercase（`Sources/CPAQuotaKit/CPAServer.swift:18,26`）。
- 禁止 userinfo：`components.user == nil && components.password == nil`；禁止 query 与 fragment（`Sources/CPAQuotaKit/CPAServer.swift:19-20`）。
- 原始绝对字符串不得包含反斜线（`Sources/CPAQuotaKit/CPAServer.swift:21`）。
- 端口若存在必须在 `1...65535`；端口 443 规范化删除（`Sources/CPAQuotaKit/CPAServer.swift:22,27`）。
- 路径使用 `percentEncodedPath`，先裁掉末尾 `/`；若末尾正好是 `/v0/management` 或 `/management.html`，只裁剪其中一个后缀一次，然后再次裁掉末尾 `/`（`Sources/CPAQuotaKit/CPAServer.swift:28-34`）。因此反代前缀可保留，例如 `/proxy`。
- 每个 path segment 先按 percent-encoding 解码；若解码后为 `.` 或 `..`、或仍含 `/` / `\`，拒绝。这会拒绝 `%2e%2e` 与编码斜线 `%2F` 伪装的段（`Sources/CPAQuotaKit/CPAServer.swift:35-40`）。
- 最终 `components.url` 失败也拒绝（`Sources/CPAQuotaKit/CPAServer.swift:41-43`）。
- Codable 解码会重新走同一验证，而不是信任持久化值（`Sources/CPAQuotaKit/CPAServer.swift:48-51`）。

对应测试：`serverCanonicalizationAndPrefix` 验证 `" HTTPS://CPA.EXAMPLE:443/proxy/v0/management/ "` 规范化为 `https://cpa.example/proxy`，且 `/proxy/management.html` 与同地址相等（`Tests/CPAQuotaKitTests/CoreModelTests.swift:7-13`）；`rejectsUnsafeServerAddresses` 覆盖 http/ftp/userinfo/query/fragment/file、`%2e%2e`、`%2F`、端口 0/65536（`Tests/CPAQuotaKitTests/CoreModelTests.swift:15-23`）；`decodingServerRevalidatesSecurityPolicy` 覆盖解码重验（`Tests/CPAQuotaKitTests/CoreModelTests.swift:25-31`）。

管理端点拼接：

- `endpoint(_:)` = `baseURL/v0/management/<path>`（`Sources/CPAQuotaKit/CPAServer.swift:53-56`）。
- `v8Endpoint(_:)` = `baseURL/v8/management/<path>`，注释说明新版 CLIProxyAPI 在 `/v8` 暴露管理资源（`Sources/CPAQuotaKit/CPAServer.swift:58-62`）。

### 2.2 管理 Key 与客户端 API Key 校验/脱敏

`ManagementKey`（`Sources/CPAQuotaKit/CPAServer.swift:65-79`）：

- 首尾空白裁剪；必须非空；UTF-8 字节数 `<= 4096`；不得包含 `CharacterSet.controlCharacters`（`Sources/CPAQuotaKit/CPAServer.swift:68-74`）。
- `description` 与 `debugDescription` 固定为 `<redacted management key>`，不泄露原值（`Sources/CPAQuotaKit/CPAServer.swift:77-78`）。
- 内部 `value` 仅用于 Authorization 等受控用途；它不是 public 对外属性（`Sources/CPAQuotaKit/CPAServer.swift:66`）。

测试 `managementKeyRedactsDescriptions` 断言裁剪、描述/反射不包含原文、空白/CRLF 控制字符/4097 字节均拒绝（`Tests/CPAQuotaKitTests/CoreModelTests.swift:33-41`）。

`CPAClientAPIKey` 是推理端点 key，不是管理 key：同样非空、UTF-8 `<=4096`、无控制字符；`exposedValue` 注释明确只能用于 `Authorization` header，不能日志或另行持久化；`hint` 只显示 `••••` 加最后 4 位（短 key 仅 `••••`）；描述同样 redacted（`Sources/CPAQuotaKit/CPAClientAPIKey.swift:3-27`）。

### 2.3 凭据存储生命周期

`CredentialStore` 公共协议只有 `load/save/remove`（`Sources/CPAQuotaKit/CredentialStore.swift:6-10`）。内部 `CredentialRecordStore` 允许带非 secret 绑定元数据的 versioned record，但注释明确不放宽 `ManagementKey` 的 4096 字节输入合同（`Sources/CPAQuotaKit/CredentialStore.swift:12-17`）。

`MemoryCredentialStore`：

- 以 `server.identifier` 隔离键值；`load` 重新用 `ManagementKey` 验证（`Sources/CPAQuotaKit/CredentialStore.swift:19-35`）。
- record 最大 `16_384` 字节，超过抛 `.secureStorageFailure`（`Sources/CPAQuotaKit/CredentialStore.swift:37-42`）。

Apple `KeychainCredentialStore`：

- service 默认 `CPAQuotaKit.ManagementCredentials`，account 为 `server.identifier`（`Sources/CPAQuotaKit/CredentialStore.swift:46-51,122-128`）。
- 读取仅取一条；结果必须是 Data 且 `<=16_384`；`errSecItemNotFound` 返回 nil，其它状态抛 `.secureStorageFailure` 并带 OSStatus（`Sources/CPAQuotaKit/CredentialStore.swift:62-80`）。
- 写入先 `SecItemUpdate`，不存在则 `SecItemAdd`；若并发下 duplicate，只重试 update 一次；其它错误原样分类为 `.secureStorageFailure`（`Sources/CPAQuotaKit/CredentialStore.swift:86-113`）。
- 保护级固定 `kSecAttrAccessibleWhenUnlockedThisDeviceOnly`；注释说明不显式设置 synchronizable，避免与 ThisDeviceOnly 组合（`Sources/CPAQuotaKit/CredentialStore.swift:130-145`）。
- `remove` 把 `errSecItemNotFound` 视为已成功移除（`Sources/CPAQuotaKit/CredentialStore.swift:115-120`）。
- 无 Security framework 的平台明确抛 `.secureStorageUnavailable`，注释禁止明文降级（`Sources/CPAQuotaKit/CredentialStore.swift:148-172`）。

测试：`memoryStoreRoundTripsUpdatesAndRemoves`、`memoryStoreIsolatesServers`、`keychainStoreIsUnavailableWithoutSecurityFramework`（`Tests/CPAQuotaKitTests/CredentialStoreTests.swift:7-66`）。

聊天秘密（客户端 API key、搜索 key）走独立 `ChatSecretStore`：Apple Keychain service 默认 `CPAQuotaKit.ChatCredentials`，同样 16 KiB、WhenUnlockedThisDeviceOnly、无 Security 时拒绝降级（`Sources/CPAQuotaKit/ChatSecretStore.swift:6-145`）。

### 2.4 凭据事务与连接接受流程

`CPAQuotaSession` 的连接状态只有 `unconfigured / connecting(serverIdentifier:) / connected(server:isRememberedInKeychain:)`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:413-418`）。

凭据副作用由私有 `CredentialStoreCoordinator` 串行化：

- 注释：所有 credential side effect 都排在最新提交的 intent 后面；actor await 后必须重新检查版本（`Sources/CPAQuotaUI/CPAQuotaSession.swift:83-85`）。
- intent 类型：`hold / remember / discard / forget / rollback`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:51-58`）。
- `remember` 和 `discard` 都先加载未确认凭据、建立 `CredentialWriteBaseline`；取消时按 baseline rollback；`forget` 是明确的不可逆移除意图，不复用连接取消语义（`Sources/CPAQuotaUI/CPAQuotaSession.swift:196-285`）。
- `remember` 成功后会移除其它已确认服务器的凭据，仅保留当前 server（`Sources/CPAQuotaUI/CPAQuotaSession.swift:224-231,359-382`）。
- rollback 会恢复 baseline 中每台的 confirmed credential，并把无法确认一致性的 server 标为 tainted（`Sources/CPAQuotaUI/CPAQuotaSession.swift:321-357`）。
- 每次 await 后检查 `latestIntent?.version`，过期写入不会继续（例如 `Sources/CPAQuotaUI/CPAQuotaSession.swift:210-218,308-316,333-346`）。

连接提交 `connect(serverAddress:managementKeyInput:rememberInKeychain:)` 的真实顺序（`Sources/CPAQuotaUI/CPAQuotaSession.swift:876-1045`）：

1. 先清空管理 key draft、错误与 banner，再构造 `CPAServer` 和 `ManagementKey`；任一失败仅写 `connectionFormError`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:881-897`）。
2. 递增 `operationGeneration`，进入 `.connecting`，取消前一个 candidate store（`Sources/CPAQuotaUI/CPAQuotaSession.swift:899-907`）。
3. 若已有 savedServer 且不同，先注册旧 server 以便后续事务能恢复/清理（`Sources/CPAQuotaUI/CPAQuotaSession.swift:914-922`）。
4. 提交 `.hold(server:)` 凭据 intent（`Sources/CPAQuotaUI/CPAQuotaSession.swift:924-930`）。
5. 创建 `CPAClient`/`CPAQuotaStore` 为 pending candidate；调用 `newStore.loadInventory()`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:932-938`）。`loadInventory` 注释明确要求“先验证管理访问并发布权威账号列表；额度请求只在 session 接受连接后启动”（`Sources/CPAQuotaKit/CPAQuotaStore.swift:39-41`）。
6. inventory 有错时不接受连接，恢复旧 active auth state，错误留在连接表单（`Sources/CPAQuotaUI/CPAQuotaSession.swift:948-963`）。
7. inventory 成功后，先 `makeCAPUsageClient()` 准备 CAP client；注释要求“在接受凭据副作用前准备所有 connection-scoped clients，接受的 quota 与 CAP contexts 一起发布”（`Sources/CPAQuotaUI/CPAQuotaSession.swift:965-967`）。
8. 根据用户选择提交 `.remember` 或 `.discard`；外层取消会调用 `commitIntent.cancellation.cancel()`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:976-985`）。
9. 只有 generation 仍有效、task 未取消、outcome version 属于该 intent，且 `commitIntent.cancellation.accept()` 成功，才允许发布连接（`Sources/CPAQuotaUI/CPAQuotaSession.swift:987-1014`）。
10. 发布顺序：更新 saved server 偏好（remember 成功才保存；无错误且不保存则清空）、替换 `store/currentServer`、清空 pending 与 key draft、调用 `capUsageCoordinator.bind(client:)`、进入 `.connected`、关闭 sheet、finalize intent、取消 previousStore、最后 `refreshAcceptedStore`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:1016-1044`）。

取消/关闭：

- `submitConnectionDraft` 同步捕获 drafts 并立刻清空 key draft；dismiss 在 task 启动前也能取消该次提交（`Sources/CPAQuotaUI/CPAQuotaSession.swift:811-829`）。
- `cancelConnectionAttempt` 在首个 await 前清 key draft、恢复 server draft、递增 generation、释放 pending store/server，并提交 `.hold` 以协调凭据状态（`Sources/CPAQuotaUI/CPAQuotaSession.swift:848-874`）。
- `abandonConnect` 再递增 generation，按是否已有 cancelled commit intent 选择 `.rollback` 或 `.hold`（`Sources/CPAQuotaUI/CPAQuotaSession.swift:1064-1087`）。
- `forgetCurrentConnection` 先递增 generation 使在途工作失效，再提交 `.forget`；只有 outcome 对应当前 intent 才继续清理 chat secret、widget identity、store、CAP coordinator 与 auth state（`Sources/CPAQuotaUI/CPAQuotaSession.swift:1165-1233`）。

CAP/Chat 发布边界：

- CAP：`capUsageCoordinator.bind(client:)` 只在接受连接后执行；忘记/放弃/恢复失败时 `teardown()`（例如 `Sources/CPAQuotaUI/CPAQuotaSession.swift:760-761,1001-1044,1203-1232`）。
- Chat：`authState` 变化驱动 `reconcileChatWorkspaceBinding()`；`.connecting` 时保留已接受 chat workspace/active stream/ephemeral client key，只有 `.connected` 或 `.unconfigured` 才 rebind/unbind（`Sources/CPAQuotaUI/CPAQuotaSession.swift:423-456`）。未记住连接 `persistsKey=false`，注释说明 chat client key 仅内存保存（`Sources/CPAQuotaUI/CPAQuotaSession.swift:450-453`）。
- Chat bind 使用 `makeAPIKeyDiscovery(for:)`；该方法要求 generation、store 和 currentServer 在 await 后仍是同一连接，否则返回 nil（`Sources/CPAQuotaUI/CPAQuotaSession.swift:1112-1119`）。

相关回归测试名（索引自 `IntegrationSessionRegressionTests.swift`）：`cancellingInitialValidationDoesNotPersistOrReportConnected`、`callerTaskCancellationDuringRememberedCredentialSaveRemovesTheNewKey`、`forgettingDuringInitialValidationDiscardsLateConnectSuccess`、`supersededConnectionDoesNotOverwriteNewerSessionState`、`lateSaveFromSupersededConnectionDoesNotOverwriteNewerCredential`、`cancelledColdRestoreDoesNotLeaveAConnectedSession`、`explicitCancelDuringCredentialLoadPreservesStoredCredential`、`rememberFalseRemovalFailureIsVisibleAndReportsRealPersistence`、`cancellingSwitchDuringOldCredentialRemovalRestoresTheEntirePriorCredentialSet`、`dismissingCandidateDuringCredentialMutationRestoresPreviouslyAcceptedConnection`。

### 2.5 客户端 API key 发现

`CPAAPIKeyDiscovery.keys()`（`Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:27-39`）：

1. 先 `GET /v0/management/api-keys`，期待 `{"api-keys": [String] | null}` 或 bare array（`Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:6-10,73-95`）。
2. 仅当 v0 返回 `.endpointUnavailable`（404/501）时 fallback 到 `GET /v8/management/config/access/api-keys`（`Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:31-37`）。
3. v8 也 endpoint unavailable 则返回空数组，表示服务器未暴露 key list（`Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:35-37`）。
4. 解码忽略非字符串/非法/重复 key，不去 invent 新 key（`Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:87-94`）。

测试：`v0SuccessParsesDeduplicatesAndDropsInvalid`、`v0NullListReturnsEmpty`、两个 v8 fallback、`bothNotFoundReturnsEmpty`、401/403/429 映射（`Tests/CPAQuotaKitTests/CPAAPIKeyDiscoveryTests.swift:17-100`）。

## 3. HTTP 传输边界、限流与错误分类

### 3.1 传输边界

`URLSessionTransport` 默认：`timeout=75` 秒、`maximumResponseBytes=4_194_304`（4 MiB）；构造时 timeout 至少 0.1、上限至少 1（`Sources/CPAQuotaKit/HTTPTransport.swift:20-31`）。

`makeConfiguration()`（`Sources/CPAQuotaKit/HTTPTransport.swift:33-47`）：

- `URLSessionConfiguration.ephemeral`
- `timeoutIntervalForRequest` 与 `timeoutIntervalForResource` 都为 75 秒
- `requestCachePolicy = .reloadIgnoringLocalCacheData`
- `urlCache = nil`
- `httpCookieStorage = nil`
- `httpShouldSetCookies = false`
- `httpCookieAcceptPolicy = .never`
- `urlCredentialStorage = nil`

测试 `configurationDisablesSharedCookiesAndCaches` 与 `doesNotSendSharedCookies` 覆盖这些约束（`Tests/CPAQuotaKitTests/HTTPTransportTests.swift:180-213`）。

响应体限制：

- 收到响应时若 `Content-Length`/expected length 已声明且超过上限，立刻 `.responseTooLarge` 并取消（`Sources/CPAQuotaKit/HTTPTransport.swift:121-153`）。
- 流式接收时若累计 data 会超过上限，也 `.responseTooLarge` 并取消（`Sources/CPAQuotaKit/HTTPTransport.swift:155-169`）。
- 完成时再次检查 declared length（`Sources/CPAQuotaKit/HTTPTransport.swift:171-194`）。
- 非 HTTP response 或无 response 均 `.invalidResponse`（`Sources/CPAQuotaKit/HTTPTransport.swift:146-150,182-184`）。
- 测试：`rejectsOversizedDeclaredContentLength`、`rejectsBodyThatExceedsLimitWhileStreaming`（`Tests/CPAQuotaKitTests/HTTPTransportTests.swift:215-244`）。

重定向：`willPerformHTTPRedirection` 直接 `completionHandler(nil)`，不跟随（`Sources/CPAQuotaKit/HTTPTransport.swift:196-202`）；测试 `redirectHandlerRefusesToFollow`（`Tests/CPAQuotaKitTests/HTTPTransportTests.swift:359-383`）。随后 3xx 状态在 CPA 管理请求层映射为 `.redirectRefused`（`Sources/CPAQuotaKit/CPAClient.swift:497-505`）。

取消与错误清洗：

- `URLSessionTransport.send` 用 cancellation handler 调 `ResponseCollector.cancel()`；collector 保证 continuation 最多 resume 一次，完成/取消/超体积竞态不会重复恢复（`Sources/CPAQuotaKit/HTTPTransport.swift:49-66,69-80,204-228`）。
- `sanitize`：Cancellation/NSURLErrorCancelled -> Cancellation；timedOut -> `.timeout`；bad/unsupported URL、bad/parse response -> `.invalidResponse`；其它 URLError -> `.network`；非 URLError -> `.network`（`Sources/CPAQuotaKit/HTTPTransport.swift:249-265`）。
- 测试覆盖 timeout/network/cancel、预取消与忽略取消的 transport、未知错误描述不泄露 token/host（`Tests/CPAQuotaKitTests/HTTPTransportTests.swift:246-357`）。

### 3.2 共享并发预算与管理熔断

`CPAManagementRequestCoordinator`：

- 默认 `limit=3`，构造时钳制到 `1...3`（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:3-13`）。
- `withPermit` 先 acquire； operation 前后检查 cancellation 和 circuit；成功后 release（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:15-23`）。
- 若错误 `isManagementBlocking`（management 401/403 或 management-layer 429），写入 `blocked`；429 若无 retryAfter 则补 60 秒；若已有 429 且新错误不是 429，则替换，两个 429 保留更晚 deadline（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:24-49`；`isManagementBlocking` 定义见 `Sources/CPAQuotaKit/CPAError.swift:83-88`）。
- 熔断时清空所有排队 waiters 并让他们收到同一 circuit error（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:43-48`）。
- `check(at:)` 只在 blocked 是 429 且 deadline 已到的情况下清除；401/403 不会因时间或一次成功请求自动清除（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:70-76`）。
- `retryEligibility` 将未到期的 429 映射 `.coolingDown(until:)`，其它 blocked 映射 `.blocked(failure)`（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:52-64`）。

`CPAClient.refreshAll` 另有一层 worker pipeline：最多先启动 `min(3, accountIDs.count)` 个账号任务，完成一个补一个（`Sources/CPAQuotaKit/CPAClient.swift:307-353`）。因此“worker 上限”和“HTTP permit 上限”都实际为 3。测试 `directConcurrentCallsStillRespectTheThreeRequestLimit` 断言 peak concurrency `<=3`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:114-128`）。

熔断跨 CPA 管理面与 CAP 管理统计共享：测试 `usageFailureBlocksQuota`、`quotaFailureBlocksUsage`、`quotaUnauthorizedBlocksUsageWithoutSecondNetworkCall`、`usageUnauthorizedBlocksQuotaWithoutSecondNetworkCall` 均断言第二次不再发网络请求（`Tests/CPAQuotaKitTests/CAPUsageCoordinatorTests.swift:39-93`）。

### 3.3 管理请求状态映射与 `Retry-After`

`CPAClient.performRequest` 对所有管理端点统一：

- URL `server.endpoint(endpoint.rawValue)`，request timeout 75 秒。
- 无 body 时 GET，有 body 时 POST。
- Header：`Authorization: Bearer <key>`、`Accept: application/json`；有 body 再加 `Content-Type: application/json`（`Sources/CPAQuotaKit/CPAClient.swift:482-493`）。
- 非 2xx 映射：3xx `.redirectRefused`、401 `.managementUnauthorized`、403 `.managementForbidden`、404/501 `.endpointUnavailable`、429 `.rateLimited`、其它 `.requestRejected`；layer 固定 `.management`，statusCode 保留（`Sources/CPAQuotaKit/CPAClient.swift:497-506`）。
- `Retry-After` 用 `WireDate.retryAfter` 解析；仅 429 在缺失/不可解析时补 `now+60s`（`Sources/CPAQuotaKit/CPAClient.swift:507-509`）。

`WireDate.retryAfter` 支持：非负秒数延迟、HTTP-date（GMT 或显式 UTC alias）、包含 `T` 的 RFC3339；空/负/非法/无有效时区返回 nil（`Sources/CPAQuotaKit/WireDecoding.swift:279-288,368-415`）。测试 `parsesRetryAfter`、`validatesHTTPDateZones`（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:50-80`）。

### 3.4 账号级 429 与 `force` 的真实边界

账号级限流：

- `api-call` envelope 内上游 401/403 -> `.upstreamUnauthorized`；上游 429 -> `.rateLimited` 且 `layer=.upstream`；其它非 2xx -> `.upstreamFailure`（`Sources/CPAQuotaKit/WireDecoding.swift:525-542`）。
- `CPAClient.refreshQuota` 在请求前检查该账号 record 中的 `.rateLimited`：若 `retryAfter > now` 直接抛错，不发请求；即使 `force=true` 也一样（`Sources/CPAQuotaKit/CPAClient.swift:245-251`）。
- 若某次 `.rateLimited` 没有 retryAfter，客户端在记录错误时补 `now+60s`（`Sources/CPAQuotaKit/CPAClient.swift:290-295`）。
- `retryEligibility(for:)` 先返回共享管理层资格，再检查指定账号未到期 rate limit（`Sources/CPAQuotaKit/CPAClient.swift:199-208`）。

`force` 的真实边界：

- `force=false` 且已有 `source == .live` 的 snapshot、`fetchedAt` 距 now 在 `[0, cacheLifetime)` 内、旧错误不是 management blocking 时，直接返回缓存（`Sources/CPAQuotaKit/CPAClient.swift:252-257`）。默认 cacheLifetime 为 60 秒（`Sources/CPAQuotaKit/CPAClient.swift:82-104`）。
- `force=true` 只绕过这个 live cache；它不能绕过 disabled、缺失 auth_index、共享管理熔断、账号级 429 cooling-down，也不会清除 circuit（`Sources/CPAQuotaKit/CPAClient.swift:230-257`）。
- 测试：`liveCacheAvoidsRepeatCallsAndForceBypassesIt`、`zeroCacheLifetimeRevalidatesEveryRead`、`retryAfterPreventsEvenForcedEarlyRetries`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:73-81,225-251`）；`explicitSuccessfulReloadDoesNotClearTheAuthorizationCircuit` 证明成功 load 也不清 401 circuit（`Tests/CPAQuotaKitTests/CPAClientTests.swift:209-223`）。

### 3.5 CAP 429 的隔离语义

CAP 资源认证显式分为 `.anonymous` 与 `.managementKey`（`Sources/CPAQuotaKit/CAPUsageClient.swift:22-25`）：

- `.anonymous` 不设置 Authorization；`.managementKey` 才设置当前管理 Bearer（`Sources/CPAQuotaKit/CAPUsageClient.swift:175-179`）。
- 匿名资源 429 记录到该 `CAPUsageClient` 自己的 `resourceRetryAt`：若 `Retry-After` 缺失或已过期，至少 `now+60s`；多次限制取更晚 deadline。冷却期间任何资源路径都直接抛 `.resourceRejected(statusCode:429,retryAt:)`，不会换路由绕过（`Sources/CPAQuotaKit/CAPUsageClient.swift:33-49,197-199`）。
- managementKey 资源 401/403/429 直接映射为 management-layer `CPAError`，进入共享管理 circuit（`Sources/CPAQuotaKit/CAPUsageClient.swift:188-196`）。
- 匿名资源 401/403 不升级为管理错误；最终只按非 200 变成 `.resourceRejected(statusCode:retryAt:nil)`。UI 文案明确“不自动切换认证方式或重发管理密钥”（`Sources/CPAQuotaKit/CAPUsageClient.swift:212-215`；`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:568-583`）。
- 测试：`anonymousRateLimitIsVisibleAndCannotBeBypassedByAnotherResource` 断言匿名 429 后 costs 不再发请求（`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:103-116`）；`managementCircuitRemainsClosedForEveryRegion` 断言 managementKey 模式下所有请求都带 Bearer 且 circuit 阻断重试（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:310-325`）；`firstReadKeepsSuccessfulRegionsAndRetryReadsOnlyFailure` 断言匿名请求一律无 Authorization（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:188-210`）。

### 3.6 完整错误枚举与可观察行为

`CPAError.Kind` 全枚举见 `Sources/CPAQuotaKit/CPAError.swift:3-25`；`Layer` 为 `.management/.upstream`（`Sources/CPAQuotaKit/CPAError.swift:27-30`）。`CPAError` 只保留 kind/layer/statusCode/retryAfter，不携带底层响应正文或任意错误文本（`Sources/CPAQuotaKit/CPAError.swift:32-42`）。`normalize` 将 Cancellation -> `.cancelled`、URLError timedOut -> `.timeout`、其它 URLError -> `.network`、未知 -> `.invalidResponse`（`Sources/CPAQuotaKit/CPAError.swift:69-80`）。测试 `errorsDoNotEchoSensitiveDetails` 断言敏感文本不进入 localizedDescription（`Tests/CPAQuotaKitTests/CoreModelTests.swift:91-97`）。

UI `ErrorPresentation` 映射（`Sources/CPAQuotaUI/ErrorPresentation.swift:27-218`）：

| kind | UI 标题/严重度 | 可观察状态变化与恢复语义 |
| --- | --- | --- |
| `invalidServer` | “服务地址格式无效” / warning | 不进 connecting；`preservesManagementKey=true`，非 management blocking（`Sources/CPAQuotaUI/ErrorPresentation.swift:37-46`） |
| `invalidManagementKey` | “管理密钥格式无效” / warning | 不进 connecting；`preservesManagementKey=false`（`Sources/CPAQuotaUI/ErrorPresentation.swift:47-55`） |
| `managementUnauthorized` | “CPA 管理密钥鉴权失败” / critical | 暂停后续排队查询；management blocking；不保留当前 key 为可信（`Sources/CPAQuotaUI/ErrorPresentation.swift:56-64`） |
| `managementForbidden` | “CPA 管理访问受限或暂时封禁” / critical | management blocking；要求显式更新/重连，不高频重试（`Sources/CPAQuotaUI/ErrorPresentation.swift:65-73`） |
| `endpointUnavailable` | “管理端点不可用” / warning | 非 blocking；通常只影响可选能力或该端点（`Sources/CPAQuotaUI/ErrorPresentation.swift:74-82`） |
| `requestRejected` | “额度查询请求被拒绝” / warning | 非 blocking；可稍后重刷（`Sources/CPAQuotaUI/ErrorPresentation.swift:83-91`） |
| `accountNotFound` | “未找到对应账号记录” / warning | 单账号错误；要求先重载清单（`Sources/CPAQuotaUI/ErrorPresentation.swift:92-100`） |
| `accountDisabled` | “账号已停用” / neutral | 不发起额度查询；保留上次 snapshot（`Sources/CPAQuotaUI/ErrorPresentation.swift:101-109`） |
| `unsupportedProvider` | “平台暂未支持” / neutral | 单账号不可用读取器，不影响其它账号（`Sources/CPAQuotaUI/ErrorPresentation.swift:110-118`） |
| `upstreamUnauthorized` | “单账号上游鉴权失效” / warning | 单账号上游错误，明确不影响管理 key/其它账号（`Sources/CPAQuotaUI/ErrorPresentation.swift:119-127`） |
| `upstreamFailure` | “上游平台响应异常” / warning | 单账号错误，可单账号重试（`Sources/CPAQuotaUI/ErrorPresentation.swift:128-136`） |
| `rateLimited` | “触发限流保护 (CPA 管理层/上游账号层)” / warning | management layer 才 blocking；显示严格遵守 Retry-After（`Sources/CPAQuotaUI/ErrorPresentation.swift:137-146`） |
| `network` | “安全网络连接失败” / warning | 非 blocking；不泄露底层细节（`Sources/CPAQuotaUI/ErrorPresentation.swift:147-155`） |
| `timeout` | “读取请求超时” / warning | 非 blocking；可手动刷新（`Sources/CPAQuotaUI/ErrorPresentation.swift:156-164`） |
| `cancelled` | “读取已取消” / neutral | 不代表额度耗尽/连接失效，已有快照不变（`Sources/CPAQuotaUI/ErrorPresentation.swift:165-173`） |
| `invalidResponse` | “响应数据结构不兼容” / warning | 非 blocking；提示版本/合同不匹配（`Sources/CPAQuotaUI/ErrorPresentation.swift:174-182`） |
| `responseTooLarge` | “响应体积超出安全上限” / warning | 已中止解析以保护内存（`Sources/CPAQuotaUI/ErrorPresentation.swift:183-191`） |
| `redirectRefused` | “已拒绝不安全的重定向” / critical | 非 blocking；要求直接配置最终 HTTPS 地址避免凭据泄漏（`Sources/CPAQuotaUI/ErrorPresentation.swift:192-200`） |
| `secureStorageUnavailable` | “系统安全存储不可用” / warning | 拒绝明文落盘，仅可内存临时会话（`Sources/CPAQuotaUI/ErrorPresentation.swift:201-209`） |
| `secureStorageFailure` | “Keychain 读写操作未完成” / warning | 要求确认设备解锁；不把失败写成已忘记/已保存（`Sources/CPAQuotaUI/ErrorPresentation.swift:210-218`） |

连接状态投影：`connectionStatus` 在 management 401/403 时返回 `.managementBlocked`，全局 rate limit 或未过期账号 rate limit 返回 `.rateLimited(layer:remainingSeconds:)`；冷却结束只恢复“可重试资格”，不当作已恢复证据（`Sources/CPAQuotaUI/CPAQuotaSession.swift:1286-1353`）。

## 4. 账号身份、清单与额度解析（Quota & Diagnostics）

### 4.1 管理与额度端点总表

| 方法/路径 | 请求体与 Header | 响应解包 | 源码/测试 |
| --- | --- | --- | --- |
| `GET /v0/management/auth-files` | 无 body；Bearer + Accept JSON | 根可为 array 或 object；object 必须有 `files` array；根可含 `observed_at`；响应头 `X-CPA-Version` 写入 `serverVersion` | `Sources/CPAQuotaKit/CPAClient.swift:75-80,118-150,482-512`；`Sources/CPAQuotaKit/WireDecoding.swift:464-487`；`Tests/CPAQuotaKitTests/CPAClientTests.swift:12-24` |
| `GET /v0/management/quota/providers` | 无 body；Bearer + Accept JSON | 根 array 或 object.providers；元素可为 string 或 object；object 读取 `provider` 与 `supported_providers`；结果 lowercase set | `Sources/CPAQuotaKit/CPAClient.swift:133-147,176-197`；`Sources/CPAQuotaKit/WireDecoding.swift:489-523`；`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:326-350` |
| `POST /v0/management/quota/fetch` | JSON `{"auth_index":"..."}`；Bearer + Accept/Content-Type JSON | 标准插件 quota body；若 HTTP 501 转 `.unsupportedProvider` | `Sources/CPAQuotaKit/CPAClient.swift:426-448`；`Tests/CPAQuotaKitTests/CPAClientTests.swift:34-53` |
| `POST /v0/management/api-call` | JSON `{"auth_index":"...","method":"GET","url":<上游固定 URL>,"header":{...}}` | 外层必须是 object 且有 100...599 的整数 `status_code/statusCode`；内层 body 必须是 JSON object/array 或可解析为 object/array 的字符串 | `Sources/CPAQuotaKit/CPAClient.swift:428-433,449-469`；`Sources/CPAQuotaKit/WireDecoding.swift:525-566` |
| `GET /v0/management/api-keys` | 无 body；Bearer + Accept JSON | `api-keys` array/null 或 bare array；非法/重复项丢弃 | `Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:27-39,73-95` |
| `GET /v8/management/config/access/api-keys` | 同上；仅 v0 endpoint unavailable 后 fallback | 同上 | `Sources/CPAQuotaKit/CPAAPIKeyDiscovery.swift:31-37` |
| `GET /v0/management/plugins/cap-token-usage-tracker/stats` | CAP 管理统计；query `range=custom,start,end`；始终 Bearer | `CAPUsageStats` | `Sources/CPAQuotaKit/CAPUsageClient.swift:220-267` |
| `GET /v0/resource/plugins/cap-token-usage-tracker/stats/initial` | CAP 资源；query `range=custom,start,end`；access 决定是否 Bearer | `CAPUsageInitialStats` | `Sources/CPAQuotaKit/CAPUsageClient.swift:71-73` |
| `GET /v0/resource/plugins/cap-token-usage-tracker/stats/trends` | 同上 | `CAPUsageTrends` | `Sources/CPAQuotaKit/CAPUsageClient.swift:75-77` |
| `GET /v0/resource/plugins/cap-token-usage-tracker/stats/groups?offset&limit` | 同上；`offset>=0`、`limit 1...500` | `CAPUsageGroups` | `Sources/CPAQuotaKit/CAPUsageClient.swift:79-84` |
| `GET /v0/resource/plugins/cap-token-usage-tracker/costs` | 同 initial/trends | `CAPUsageCosts` | `Sources/CPAQuotaKit/CAPUsageClient.swift:103-105` |
| `GET /v0/resource/plugins/cap-token-usage-tracker/requests?offset&limit` | 同 groups | `CAPUsageRequestPage` | `Sources/CPAQuotaKit/CAPUsageClient.swift:146-162` |

辅助但非管理面：`GET {baseURL}/v1/models` 使用 `CPAClientAPIKey`，注释明确这是 inference endpoint，不共享管理 limiter circuit（`Sources/CPAQuotaKit/CPAModelCatalogClient.swift:16-19,37-61`）。

`api-call` 内置上游模板（`Sources/CPAQuotaKit/CPAClient.swift:449-463`）：

- Codex：`url = "https://chatgpt.com/backend-api/wham/usage"`；header 固定含 `Authorization: Bearer $TOKEN$`、`Content-Type: application/json`、`User-Agent: codex_cli_rs/0.76.0 (Debian 13.0.0; x86_64) WindowsTerminal`；仅当 inventory 给出 `codexAccountID` 时加 `Chatgpt-Account-Id`。
- xAI：`url = "https://cli-chat-proxy.grok.com/v1/billing"`；header 只有 `Authorization: Bearer $TOKEN$`。
- 其它 provider 不构造代理请求，直接 `.unsupportedProvider`；客户端代码没有 reset/mutation 路径。

### 4.2 账号身份字段、去重与非法整数拒绝

`PayloadDecoder.inventory`（`Sources/CPAQuotaKit/WireDecoding.swift:464-487`）：

- 根 array 或 object.files；其它形状 `.invalidResponse`。
- 每个 entry 由 `makeEntry` 解析；最终 account id 重复即整个 inventory `.invalidResponse`（`Sources/CPAQuotaKit/WireDecoding.swift:478-485`）。

`makeEntry`（`Sources/CPAQuotaKit/WireDecoding.swift:588-625`）：

- `auth_index/authIndex/AuthIndex`、`name`、`id` 都走 `identityAt`；`id` 优先，其次 `name`，再 `auth_index` 作为 account id；三者都缺失/空则拒绝（`Sources/CPAQuotaKit/WireDecoding.swift:591-595`）。
- `identityAt` 只接受字符串或“可证明无损的整数表示”；number 若没有保留的 exact integer identity 就拒绝，不会回退到另一个字段；null 等同缺失（`Sources/CPAQuotaKit/WireDecoding.swift:121-133`）。
- 整数字段安全边界是 `±9_007_199_254_740_991`（±(2^53−1)），并且要求 NSNumber objCType 是整数类型且可由原始 stringValue 精确转 Int64；浮点/decimal/布尔/超界均拒绝（`Sources/CPAQuotaKit/WireDecoding.swift:52-61`）。
- provider 来自 `provider` 或 `type`，缺省 `"unknown"`；email/label/status 仅取非空 string（`Sources/CPAQuotaKit/WireDecoding.swift:596-603`）。
- `disabled/is_disabled/isDisabled` 使用 scalar bool；若缺失且 `status.lowercased()=="disabled"` 也视为 disabled；`unavailable` 系列缺省 false（`Sources/CPAQuotaKit/WireDecoding.swift:599-603`）。
- `supports_quota` 缺失时以是否存在非空 `quota_provider` 推断（`Sources/CPAQuotaKit/WireDecoding.swift:604-605`）。
- displayName 优先级：`label ?? email ?? name ?? identifier`（`Sources/CPAQuotaKit/WireDecoding.swift:611-616`）。
- Codex 嵌套身份从顶层 `id_token`，或 `metadata/attributes` 下的 `id_token`，或含 `chatgpt_account_id/plan_type` 的 metadata/attributes 读取；`chatgpt_account_id` 同样走严格 identity，plan 只取非空字符串（`Sources/CPAQuotaKit/WireDecoding.swift:607-610,627-638`）。

测试：`rejectsUnsafeNumericIdentityWithoutFallingBackToAnotherField` 覆盖 2^53、超界、小数、指数、布尔（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:102-113`）；`safeNumericIdentitiesRemainExact` 覆盖 0/1/42/±(2^53−1)（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:115-121`）；`largeStringIdentitiesRemainExact` 覆盖大数字字符串（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:123-129`）；`decodesInventory` 覆盖身份、disabled、email fallback、嵌套 id_token（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:131-232`）。

### 4.3 Codex 主动/被动额度解析

**主动 live Codex** `PayloadDecoder.codex`（`Sources/CPAQuotaKit/QuotaParsing.swift:3-39`）：

- 根必须 object；至少存在 `rate_limit`、`code_review_rate_limit`、非空 `additional_rate_limits` 或可识别 credits 之一，否则 `.invalidResponse`（`Sources/CPAQuotaKit/QuotaParsing.swift:8-14`）。
- `plan_type/planType` 取非空字符串（`Sources/CPAQuotaKit/QuotaParsing.swift:34`）。
- primary/review/additional 都走 `codexRateLimitWindows`；每个 rate limit 可含 `primary_window` 与 `secondary_window`（`Sources/CPAQuotaKit/QuotaParsing.swift:287-315`）。
- window 字段：`limit_window_seconds` -> `durationSeconds`；`used_percent` /100 -> `usedFraction`；`reset_at` 优先，缺失时 `reset_after_seconds` 相对本机 `now`；`allowed/limit_reached` 从父 rate_limit 传递到两个窗口（`Sources/CPAQuotaKit/QuotaParsing.swift:289-312`）。
- additional 的 id 由 `limit_name`/`metered_feature` slug + index 组成；重名不会冲突（`Sources/CPAQuotaKit/QuotaParsing.swift:317-330`）。
- credits 读取 `has_credits/unlimited/balance`，三者全缺才 nil；null credits 保持未知不是 false/zero（`Sources/CPAQuotaKit/QuotaParsing.swift:332-339`）。
- 测试 `decodesActiveWindows` 断言 5 个窗口、reset 优先 absolute epoch、code review/additional id、credits null balance 保持 nil（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:476-511`）。

**被动 passive Codex** `PassiveQuotaParser`/`CodexSignals`（`Sources/CPAQuotaKit/QuotaParsing.swift:169-285`）：

- 只有 provider lowercase 为 `codex` 才尝试 passive（`Sources/CPAQuotaKit/QuotaParsing.swift:169-172`）。
- 优先 entry 顶层 `quota`，且 `quota` 自己必须有 `observed_at`；不会用 inventory 根 `observed_at` 代替（`Sources/CPAQuotaKit/QuotaParsing.swift:173-178`；测试 `rootObservationIsNotQuotaObservation`，`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:234-245`）。
- 若无顶层 quota，扫描 `model_quotas` 各模型，选 observed_at 最新且能解析的 snapshot（`Sources/CPAQuotaKit/QuotaParsing.swift:180-195`；测试 `newestModelQuota`，`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:247-263`）。
- signals key 去首尾空白并 lowercase；仅 scalar 字符串化值参与（`Sources/CPAQuotaKit/QuotaParsing.swift:198-208`）。
- 读取 `x-codex-primary-*` 与 `x-codex-secondary-*`：`used-percent` /100，`window-minutes`*60，`reset-at` 是绝对 epoch，缺失时 `reset-after-seconds` 相对该 quota 的 observedAt（`Sources/CPAQuotaKit/QuotaParsing.swift:232-260`）。
- credits 只从 `x-codex-credits-has-credits`、`x-codex-credits-unlimited` 布尔文本解析；balance 不猜测，恒 nil（`Sources/CPAQuotaKit/QuotaParsing.swift:263-268`）。
- plan 优先 `x-codex-plan-type`，否则 account.plan（`Sources/CPAQuotaKit/QuotaParsing.swift:219-229`）。

### 4.4 标准插件与 xAI 解析

**插件** `PayloadDecoder.pluginQuota`（`Sources/CPAQuotaKit/QuotaParsing.swift:41-117`）：

- `subscription` 中按 `plan/tierName/tier_name/tierId/tier_id` 顺序取第一个非空字符串作为 plan（`Sources/CPAQuotaKit/QuotaParsing.swift:47-51`）。
- `summary` 若非 null 必须是 array；每项 object 才处理。id 从 `key/id` 或 `summary-N`，重复时追加序号保证唯一；label 从 `label/name`，缺省 baseID；value 从 `value/val`，缺失保持 nil；unit/format/currency 原样非空字符串（`Sources/CPAQuotaKit/QuotaParsing.swift:53-72`）。
- `groups` 若非 null 必须是 array；group 的 `buckets` 若非 null 必须是 array。bucket 从 `remainingFraction/remaining_fraction` 读取 remaining，并转换成 `usedFraction = 1 - remaining`；reset 支持 `resetTime/reset_time/resetAt/reset_at`；title 优先 description，其次 window name，再 groupName；id 使用 group/window slug + 索引避免重复（`Sources/CPAQuotaKit/QuotaParsing.swift:74-102`）。
- `subscription/summary/groups` 至少一个可识别，否则 `.invalidResponse`；`summary:null` 与 `groups:null` 可容忍（`Sources/CPAQuotaKit/QuotaParsing.swift:104-117`）。
- 源码注释明确：插件合同没有确立 `serverTimeOffsetMs` 的符号，所以时间按服务端提供值使用，不做本地偏移修正（`Sources/CPAQuotaKit/QuotaParsing.swift:105`）。这是一处合同不确定点。
- 测试：`decodesSummaryOnly`、`convertsRemainingFraction`、`keepsMissingMetricValueUnknown`、ID 唯一、null collections、unknown shape（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:586-687`）。

**xAI** `PayloadDecoder.xai`（`Sources/CPAQuotaKit/QuotaParsing.swift:119-166`）：

- 根必须有 `config` object；`monthlyLimit/used/onDemandCap` 至少一个存在，否则 `.invalidResponse`（`Sources/CPAQuotaKit/QuotaParsing.swift:119-129`）。
- `billingPeriodEnd` 可位于 config 或 root（`Sources/CPAQuotaKit/QuotaParsing.swift:131-132`）。
- 只有 `monthlyLimit > 0` 且 `used` 存在时才生成 `monthly` window，`usedFraction = used / monthlyLimit`（`Sources/CPAQuotaKit/QuotaParsing.swift:134-142`）。
- 注释明确 xAI billing amounts 是 USD cents；三个指标分别除以 100，`format="currency"`、`currency="USD"`（`Sources/CPAQuotaKit/QuotaParsing.swift:144-153`）。
- 测试 `convertsCents` 断言 2000/500/1000 cents -> $20/$5/$10 且 monthly 25%（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:689-718`）。

### 4.5 `unknown / unlimited / zero`、时间与时效规则

- `QuotaWindow.usedFraction` 只接受 finite 且 `>=0`；负值/NaN 变 nil，但大于 1 的有限值保留，不从 1.5 推断为 1 或 0。`remainingFraction` 单独计算为 `max(0,min(1,1-used))`（`Sources/CPAQuotaKit/Models.swift:36-80`；测试 `missingAndInvalidFractionsStayUnknown`，`Tests/CPAQuotaKitTests/CoreModelTests.swift:43-56`）。
- `durationSeconds` 只接受 finite、>0 且能精确转换为 Int 的秒数；非法变 nil（`Sources/CPAQuotaKit/Models.swift:45-57`；测试 `invalidDurationsAndDecodedNegativeRatiosStayUnknown`，`Tests/CPAQuotaKitTests/CoreModelTests.swift:58-67`）。
- `QuotaMetric.value`、`QuotaCredits.balance` 只保留 finite 值；无穷/NaN 变 nil，不当作 0（`Sources/CPAQuotaKit/Models.swift:82-110`；测试 `unknownCreditsAndNonfiniteMetricsAreNotZero`，`Tests/CPAQuotaKitTests/CoreModelTests.swift:69-74`）。
- `CreditsPresentation` 区分：`unlimited==true` 显示“不限额”；balance 有值显示原单位数值；`hasCredits==true` 但无 balance 显示“余额数值未知”；`hasCredits==false` 显示“无额外额度”；全未知不显示（`Sources/CPAQuotaUI/QuotaPresentation.swift:222-248`）。
- `QuotaSnapshot.isStale` 默认 maximumAge 300 秒：passive 必须用 `observedAt`，live 用 `observedAt ?? fetchedAt`；无 timestamp、age 非 finite、未来超过 60 秒、或 age >=300 都 stale（`Sources/CPAQuotaKit/Models.swift:113-143`；测试 `passiveFreshnessUsesItsOwnObservation`，`Tests/CPAQuotaKitTests/CoreModelTests.swift:76-89`）。
- live cache 是另一条 60 秒规则，不等于 staleness 300 秒（`Sources/CPAQuotaKit/CPAClient.swift:252-257`）。
- inventory 合并时用 `newer` 比较 snapshot：优先 `observedAt`；live 无 observedAt 用 `fetchedAt`；passive 无 observedAt 视为 distantPast（`Sources/CPAQuotaKit/CPAClient.swift:418-424`）。
- UI freshness badge 明确区分 live/passive、fresh/stale/unknown；relative age 对未来超过 60 秒显示“时间偏移异常”（`Sources/CPAQuotaUI/QuotaPresentation.swift:372-414`）。

### 4.6 渐进刷新与 `QuotaOperation` 守恒规则

`QuotaOperation` 注释即合同（`Sources/CPAQuotaKit/CPAQuotaStore.swift:4-18`）：

- `planned` 包含 disabled accounts；loading 时若清单未知可为空。
- `processed` 只包含已回调的 enabled accounts，并分区为 `succeeded`/`failed`。
- `skipped` 包含 disabled accounts，以及取消/中止时未处理的账号。
- `completed` 仍可能包含账号级失败。
- phase：`loading / refreshing / completed / cancelled / failed`。

`CPAQuotaStore.performRun` 的关键守恒（`Sources/CPAQuotaKit/CPAQuotaStore.swift:101-187`）：

1. reload inventory 后先 publish 权威清单；`inventoryOnly` 直接 completed，不抓 quota。
2. 单账号 planned 只含该账号；整批 planned 为所有 records id。
3. `refreshLoadedAccounts` 不重读 inventory，但会显式 `discoverQuotaProviders` 并发布 `capabilityWarning`（`Sources/CPAQuotaKit/CPAQuotaStore.swift:43-46,136-141`）。
4. 每个账号回调 `apply` 时：disabled -> skipped；enabled 且 error nil -> processed+succeeded；enabled 有 error -> processed+failed（`Sources/CPAQuotaKit/CPAQuotaStore.swift:195-210`）。
5. 完成/失败/取消时都把 `planned - processed` 并入 `skipped`（`Sources/CPAQuotaKit/CPAQuotaStore.swift:172-185`）。
6. 启动新尝试不会清除旧 error；只有成功响应验证连接后才 `error=nil`，避免把“开始刷新”误当恢复（`Sources/CPAQuotaKit/CPAQuotaStore.swift:87-89,119,170`）。
7. store 同时只允许一个 operation；busy 时重复 load/refresh 直接返回（`Sources/CPAQuotaKit/CPAQuotaStore.swift:80-99`；测试 `repeatedLoadWhileBusyDoesNotStartAnotherRefresh`，`Tests/CPAQuotaKitTests/CPAQuotaStoreTests.swift:48-61`）。

`CPAClient.refreshAll` 的管理阻断规则：任何 record error `isManagementBlocking` 即 cancel group 并抛出；非阻断账号错误只保留在该账号 record（`Sources/CPAQuotaKit/CPAClient.swift:327-345,363-381`）。测试 `oneAccountFailureDoesNotBecomeAGlobalConnectionError`（`Tests/CPAQuotaKitTests/CPAQuotaStoreTests.swift:24-32`）与 `managementAuthorizationFailureStopsSchedulingMoreAccounts`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:178-188`）。

### 4.7 账号诊断工作区只读信息项与隐私屏蔽

诊断列表 `AccountsDiagnosticsTabView` 提供：

- 服务健康：账号读取未完成/正在检查/可选能力告警/正常（`Sources/CPAQuotaUI/AccountsDiagnosticsTabView.swift:105-120`）。
- 全局连接错误与可选能力告警（`Sources/CPAQuotaUI/AccountsDiagnosticsTabView.swift:44-55`）。
- 每个账号：displayName、email、provider、状态 label；可展开“读取与服务详情”：`auth_index`、服务报告 `status`、readerDescription（`Sources/CPAQuotaUI/AccountsDiagnosticsTabView.swift:80-95,122-159`）。
- 搜索范围是 displayName/email/provider/authIndex 的展示值（`Sources/CPAQuotaUI/AccountsDiagnosticsTabView.swift:15-27`）。

详情 sheet 额外显示：

- 邮箱、平台、套餐、小组件别名与编号说明、状态（`Sources/CPAQuotaUI/AccountDetailSheetView.swift:29-57`）。
- 数据时效：来源（主动查询/被动观察）、本机 `fetchedAt`、上游 `observedAt`、是否保留上次成功快照（`Sources/CPAQuotaUI/AccountDetailSheetView.swift:58-73`）。
- 额度窗口、上游摘要指标、credits；三者全无则明确“上游未提供额度数值”（`Sources/CPAQuotaUI/AccountDetailSheetView.swift:75-119`）。
- 本次查询状态与 error.kind；管理阻断时提供“前往连接设置”（`Sources/CPAQuotaUI/AccountDetailSheetView.swift:131-159`）。
- 刷新按钮对 disabled 或 busy 禁用（`Sources/CPAQuotaUI/AccountDetailSheetView.swift:172-180`）。

`AccountDiagnosticPresentation` 的状态语义（`Sources/CPAQuotaUI/AccountDiagnosticPresentation.swift:14-52`）：

- disabled 永远显示“已停用”/neutral，不把旧错误升级成 critical。
- unavailable 显示“当前不可用”/warning。
- 有 error 时按 ErrorPresentation；否则“已启用”/neutral。
- readerDescription 不把声明能力当作实际路由：`unsupportedProvider` 优先；supportsPluginQuota 只写“账号声明支持”；Codex/xAI 写内置读取器但“服务端发现的插件能力优先”；未知 provider 明确“不 invent 内置读取器”。测试：`unrecognizedProviderDoesNotClaimAnExistingBuiltInReader`、`declaredPluginDoesNotOverrideAnActualUnsupportedResult`、`disabledAccountIsNotPresentedAsCriticalBecauseOfAnOlderError`（`Tests/CPAQuotaKitTests/AccountDiagnosticPresentationTests.swift:8-36`）。

隐私屏蔽：

- `maskEmail` 空值显示“未提供邮箱标识”；非空按 free text 处理，避免非标准邮箱绕过遮挡（`Sources/CPAQuotaUI/QuotaPresentation.swift:425-432`）。
- `maskEmails` 用 regex 逐段匹配 local part + `@/＠`，支持 Unicode 与 malformed/repeated @；local 长度 0-1 -> `***`，2 -> 首字符+`***`，更长 -> 前 2 + `***` + 尾 1；regex 构造失败且含 @ 时整体显示“邮箱标识已隐藏”（`Sources/CPAQuotaUI/QuotaPresentation.swift:434-459`）。
- CAP source/alias 等诊断 metadata 也走同一遮挡，且 accessibility text 与视觉一致（`Sources/CPAQuotaUI/CAPUsagePresentationModels.swift:234-239`；测试 `metadataPrivacyMasksEachEmailWithoutChangingStoredIdentity`，`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:382-388`；`visualAndAccessibilityStringsShareTheSameMaskedValues`，`Tests/CPAQuotaKitTests/AccountDiagnosticPresentationTests.swift:36-41`）。

## 5. CAP 用量统计（CAP Usage）

### 5.1 路由、query 与认证模式

CAP 资源 base 为 `server.baseURL/v0/resource/plugins/cap-token-usage-tracker/<path>`，保留 CPA 反代前缀（`Sources/CPAQuotaKit/CAPUsageClient.swift:164-167`）。所有资源 query 都固定：

- `range=custom`
- `start=ISO8601(window.start)`
- `end=ISO8601(window.end)`

再加上资源自己的 `offset/limit`（`Sources/CPAQuotaKit/CAPUsageClient.swift:170-174`）。测试确认 `/prefix` 被保留且匿名请求无 Authorization（`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:127-139`）。

管理统计 base 为 `server.endpoint("plugins/cap-token-usage-tracker/stats")`，即 `/v0/management/plugins/cap-token-usage-tracker/stats`，始终管理 Bearer（`Sources/CPAQuotaKit/CAPUsageClient.swift:220-233`；测试 `managementRequestUsesFixedWindowAndBearer`，`Tests/CPAQuotaKitTests/CAPUsageClientTests.swift:91-105`）。

认证禁止静默升级：

- `.anonymous` 不加 Authorization；`.managementKey` 显式加；文档明确匿名失败后不会自动改用管理密钥，也不读取调用方原始 API key（`docs/CAP_USAGE_BACKEND.md:14-17`）。
- UI 访问方式 picker 文案同样说明“失败时不会自动附加管理密钥；管理统计始终使用管理权限；切换方式会清除原资源快照”（`Sources/CPAQuotaUI/CAPUsageTabView.swift:138-149`）。
- `CAPUsageWorkspaceCoordinator.resourceAccess` didSet 只有在模式变化时重建 store；重建会清空请求页与所有 presentation，不迁移旧数据（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:34-39,99-116`）。测试 `summaryUsesWeightedSamplesAndFailureRetainsItsOriginalWindow` 末尾断言切换后 overview/request/initial/trends/groups/costs presentations 全部清空（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:390-416`）。

### 5.2 时间窗口枚举、编码与月回退

`CAPUsageRange`（`Sources/CPAQuotaKit/CAPUsageWindow.swift:48-128`）：

- legacy cases：`last30Minutes` 1800 秒、`last24Hours` 86400 秒、`last7Days` 604800 秒。
- bounded rolling：`hours` 1...24、`days` 1...7。
- calendar：`months` 1...12，UTC Gregorian calendar months，无固定 duration。
- `init(hours:24)` 归一为 `.last24Hours`；`init(days:7)` 归一为 `.last7Days`，保持旧选择/序列化 canonical（`Sources/CPAQuotaKit/CAPUsageWindow.swift:83-97,99-105`）。
- 相等/hash 使用 representation：legacySeconds 或 bounded(unit,count)（`Sources/CPAQuotaKit/CAPUsageWindow.swift:107-127`）。

Codable（`Sources/CPAQuotaKit/CAPUsageWindow.swift:130-173`）：

- legacy 三个值编码为裸整数 `1800/86400/604800`；只有这三个整数字面量可读，其它秒数拒绝。
- 新范围编码为 `"hours:N" / "days:N" / "months:N"`；未知单位、malformed、越界都拒绝。
- 直接构造 `.hours(24)` 或 `.days(7)` 与 legacy alias 具有相同 representation，编码仍落回 legacy 秒数；但 `.days(1) != .last24Hours`，不会仅按 duration 合并菜单单位（测试 `boundaryAliasesMatchThePickerAndSerializeAsLegacySeconds`，`Tests/CPAQuotaKitTests/CAPUsageWindowTests.swift:82-102`）。

`CAPUsageWindow`（`Sources/CPAQuotaKit/CAPUsageWindow.swift:175-209`）：

- end = `floor(now.timeIntervalSince1970/60)*60`，即上一个完整 UTC 分钟边界。
- hour/day/legacy 起点 = end 减固定 rolling duration。
- months 起点 = end 按 UTC Gregorian calendar 减 N 个整月；目标月无对应日期时 clamp 到该月最后一天，但保留 end 的 clock time；设备时区只影响展示，不改变绝对范围（`Sources/CPAQuotaKit/CAPUsageWindow.swift:179-208`）。
- 测试覆盖 Mar 31 -> Feb 28/29、12 个月跨年、minute floor、越界拒绝（`Tests/CPAQuotaKitTests/CAPUsageWindowTests.swift:118-174`）。

### 5.3 `retained_since` 覆盖率判定

`CAPUsagePresentation.retentionCoverage`（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:385-408`）：

- 缺失、空字符串、无法解析、非 finite -> `.unknown`。
- `retainedStart >= window.end` -> `.noOverlap`。
- `window.start < retainedStart < window.end` -> `.partial(availableStart: retainedStart)`。
- `retainedStart <= window.start` -> `.covered`。

文案明确：unknown 不能证明所选范围有数据；noOverlap 不能据此认定该时段没有用量；partial 不能视为全窗口统计；covered 仍受迟到写入、分页、响应预算影响（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:410-438`）。测试 `retentionCannotPromoteUnavailableHistoryToCompleteStatistics`、`retentionCoverageSeparatesUnknownNoOverlapPartialAndCovered`、`monthlyRetentionBannerNamesLimitsWithoutFillingZeros`（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:204-246`）。

### 5.4 Wire DTO 字段与 `UInt64` 精度边界

`CAPUsageCounters`（`Sources/CPAQuotaKit/CAPUsageStats.swift:3-17`）全部 optional `UInt64`：`requests/failedRequests/inputTokens/outputTokens/reasoningTokens/cachedTokens/cacheReadTokens/cacheCreationTokens/totalTokens/totalLatencyNs/totalTtftNs/latencySamples/ttftSamples`。缺失保持 nil，不是 0（测试 `missingCounterIsNotAZeroCounter`，`Tests/CPAQuotaKitTests/CAPUsageStatsTests.swift:23-30`）。

`CAPUsageStatRow`（`Sources/CPAQuotaKit/CAPUsageAnalytics.swift:3-53`）：

- optional 维度：`provider/model/hour/executorType/alias/source/authType/serviceTier/reasoningEffort/averageLatencyNs/averageTtftNs`。
- `counters` 从同一 JSON object 扁平解码，不是 nested required object（`Sources/CPAQuotaKit/CAPUsageAnalytics.swift:17-36`）。

DTO 必需/可空：

| DTO | 必需字段 | 可空/可选字段 |
| --- | --- | --- |
| `CAPUsageInitialStats` | `schemaVersion generatedAt range lastUsed bucketSeconds summary models series sources` | `retainedSince`（`Sources/CPAQuotaKit/CAPUsageAnalytics.swift:55-66`；测试 `initialStatsAcceptsOmittedRetentionMetadata`，`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:60-67`） |
| `CAPUsageTrends` | `schemaVersion generatedAt range bucketSeconds modelSeries` | 无额外 optional 顶层字段（`Sources/CPAQuotaKit/CAPUsageAnalytics.swift:68-74`） |
| `CAPUsageGroups` | `schemaVersion generatedAt range total items` | 无（`Sources/CPAQuotaKit/CAPUsageAnalytics.swift:76-82`） |
| `CAPUsageStats`（管理） | `summary` | `schemaVersion/generatedAt/range/retainedSince/lastUsed/groups/series/modelSeries/sources` 全 optional（`Sources/CPAQuotaKit/CAPUsageStats.swift:19-30`） |
| `CAPUsageCosts` | `schemaVersion generatedAt range currency estimateBasis priceBookRevision summary models series missingPrices` | 顶层无 optional；`CAPUsageCostAmounts` 内字段全 optional，`CAPUsageCostItem.hour` optional（`Sources/CPAQuotaKit/CAPUsageCosts.swift:3-47`） |
| `CAPUsageCostItem` | `provider model`；`amounts` 由同一 object 扁平解码 | `hour`；amounts 内字段全 optional（`Sources/CPAQuotaKit/CAPUsageCosts.swift:20-34`） |
| `CAPUsageMissingPrice` | `provider model requests` | 无（`Sources/CPAQuotaKit/CAPUsageCosts.swift:14-18`） |
| `CAPUsageRequestPage` | `total offset limit items` | `generatedAt range priceBookRevision`（`Sources/CPAQuotaKit/CAPUsageRequestPage.swift:14-35`） |
| `CAPUsageRequest` | 无；全部字段 optional | `sequence/time/result/stream/model/provider/executorType/alias/source/authType/serviceTier/reasoningEffort/failed/failureStatus/requests/failedRequests/inputTokens/outputTokens/reasoningTokens/cachedTokens/cacheReadTokens/cacheCreationTokens/totalTokens/latencyNs/ttftNs/generationNs/tps/endToEndTps/cacheHit`（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:3-33`） |

`UInt64` 边界：

- CAP sequence/counters 按 `UInt64` 合同解码，不受账号身份 ±(2^53−1) 限制；文档也明确这一点（`docs/CAP_USAGE_BACKEND.md:51`）。
- 解码实际插件请求测试确认 sequence、input/output/total/generationNs 等 snake_case UInt64 被保留（`Tests/CPAQuotaKitTests/CAPUsageRequestPageTests.swift:7-28`）。
- UI chart 将 UInt64 显式转 Double 仅用于绘图；测试覆盖 2^53 与 `UInt64.max` 的转换，注释说明 Double 会 round，但数据表保留 exact integer（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:132-148`）。
- 聚合求和用 `addingReportingOverflow`；任一字段缺失或溢出，该字段合计为 nil，不降级为错误数字（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:67-87`）。

### 5.5 自动分页算法与完整性标记

`loadWindowRequests`（`Sources/CPAQuotaKit/CAPUsageClient.swift:107-144`）：

- 固定每页 `limit=500`，最多 10 页，因此最多 5000 条。
- 每页前 `Task.checkCancellation`。
- 累计字节 `bytes` 若已 `>4_194_304`，停止并 `.truncated`：这相当于在为下一未知大小页预留整个 4 MiB 单响应预算后才允许继续；总预算是 `8_388_608`（8 MiB）。
- 每次实际响应还要求 `result.bytes <= 8_388_608 - bytes`，否则 `.truncated`。
- `fetchResource` 另要求单个 resource body `<=4_194_304`，超出 `.invalidResponse`（`Sources/CPAQuotaKit/CAPUsageClient.swift:216`）。
- `fetchRequestPage` 要求 `total>=0`、响应 echo 的 offset/limit 与请求一致、`items.count <= limit`，否则 `.invalidResponse`（`Sources/CPAQuotaKit/CAPUsageClient.swift:151-162`）。
- 用非 nil `sequence` 去重；重复 sequence、total 相对第一页漂移、`offset + items.count > total` 都 `.truncated`（`Sources/CPAQuotaKit/CAPUsageClient.swift:124-135`）。nil sequence 不参与去重。
- `offset + items.count == total` 时结束：第一页即结束为 `.singlePage`，多页结束为 `.offsetUnverified`（`Sources/CPAQuotaKit/CAPUsageClient.swift:136-138`）。
- 未到 total 但当前页少于 500、或 10 页耗尽，都 `.truncated`（`Sources/CPAQuotaKit/CAPUsageClient.swift:139-144`）。

测试覆盖：10 页/5000 行、duplicate/changingTotal、byte budget、oversized single response、两页 `.offsetUnverified`（`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:69-125`）。UI 文案明确 `singlePage` 不保证迟到写入，`offsetUnverified` 不是冻结快照，`truncated` 不可视为全窗口完整统计（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:475-495`）。

### 5.6 逐模型聚合 key、unknown 保持与速度公式

`CAPUsageAggregation.byModel` 的 key 是三元组 `(provider, model, stream)`，nil 也是独立维度；排序按 provider、model、stream（unknown < false < true 的自定义顺序）（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:51-66`）。测试 `modelGroupsKeepProviderAndStreamSeparate`（`Tests/CPAQuotaKitTests/CAPUsageAggregationTests.swift:59-67`）。

计数规则（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:67-87`）：

- `requests` 总是样本数组 count。
- `failedRequests` 只有所有样本都有 `failed` 字段时才统计 true 数，否则 nil。
- token/latency 合计要求该字段在所有样本中非 nil 且不溢出，否则 nil。
- latency/ttft samples 也要求所有样本字段存在；只数 >0 的样本。

速度公式（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:89-137`）：

- 严格加权生成 TPS：`sum(effectiveOutput) * 1e9 / sum(latencyNs - ttftNs)`；只对 `failed==false`、`outputTokens` 存在、`latencyNs>0`、`ttftNs>0` 且 `latencyNs>ttftNs` 的样本计入 generation。
- 端到端速度：`sum(effectiveOutput) * 1e9 / sum(latencyNs)`；不要求 ttft，但仍要求 success/output/latency 与有效口径。
- 无效/未知口径保守跳过，不用插件兼容字段猜测。

`effectiveOutput` 判定优先级（`Sources/CPAQuotaKit/CAPUsageAggregation.swift:99-120`）：

1. `included`：executor 是 `openaicompatexecutor`、provider 是 `openai-compatibility` 或 prefix `openai-compatible-`、或 provider+executor 合并文本含 `claude/anthropic` -> output 已包含 reasoning，直接使用 output。
2. `separate`：合并文本含 `gemini/aistudio/antigravity/vertex/interaction` -> 必须有 reasoningTokens，effective = output + reasoning。
3. `knownIncluded`：合并文本含 `openai/codex/xai/grok/kimi/qwen/deepseek/openrouter`，或 reasoningTokens == 0 -> effective = output。
4. 否则跳过。

测试覆盖优先级冲突：openai+geminiexecutor 按 openai included 不 double count；gemini+openaiexecutor 同理；gemini+openaicompatexecutor 优先 compat；anthropic+geminiexecutor 优先 anthropic；unknown+reasoning>0 不算速度；unknown+reasoning=0 可算（`Tests/CPAQuotaKitTests/CAPUsageAggregationTests.swift:7-32,69-102`）。`generationRateWeightsDurationAndExcludesMissingTTFT` 验证 100/2s + 900/30s 的加权结果 31.25 token/s，样本 2/3（`Tests/CPAQuotaKitTests/CAPUsageAggregationTests.swift:104-113`）。

### 5.7 月度服务端汇总 vs 短范围样本统计

- `refreshModelOverview` 只调用 `store.refreshInitialStats(window:)`，注释明确：不扫描 request pages、不 fallback 到其它 credential、不与 request-sample overview 混用（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:163-183`）。
- `CAPUsageStore.refreshInitialStats` 若当前 details batch 在途，先等待其完成；取消/替代会使本次等待失效，再只读取 `.initial` 一个资源（`Sources/CPAQuotaKit/CAPUsageStore.swift:119-134`）。测试 `monthOverviewWaitsForDetailsAndDoesNotResumeAfterCancellation`（`Tests/CPAQuotaKitTests/CAPWorkspaceReliabilityTests.swift:120-156`）。
- 月度 UI 只显示 `stats/initial` 服务端汇总：按模型名合并、无 provider 维度、不从汇总均值推导 TPS；`noOverlap` 时甚至不显示计数，而显示“没有可用历史”（`Sources/CPAQuotaUI/CAPUsageTabView.swift:230-285`）。
- 测试 `monthOverviewReadsOnlyInitialAndNeverScansRequestPages` 断言只请求 `/stats/initial`，不请求 `/requests`/trends/groups/costs；失败保留上一月度窗口（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:314-345`）。
- 测试 `returningToHourRangesNeverDisplaysMonthDataAsSamples` 断言切回小时范围后 sample overview 走 `/requests`，月度 initial 保留自己的窗口，不冒充样本（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:347-373`）。

### 5.8 四类 CAP 资源的独立状态、窗口保留、失败重试与取消竞争

`CAPUsageStore` 对 `initial/trends/groups/costs` 各有独立 `CAPUsageResourceState`：`snapshot`、`requestedQuery`、`error`、`isLoading`、`isShowingPreviousResult`（`Sources/CPAQuotaKit/CAPUsageStore.swift:20-69,71-90`）。

状态转换：

- `begin`：记录本次 requestedQuery，清 error，loading=true；若已有 snapshot 则 `isShowingPreviousResult=true`（`Sources/CPAQuotaKit/CAPUsageStore.swift:51-56`）。
- `accept`：替换 snapshot+query，清 error，loading=false，不再是 previous result（`Sources/CPAQuotaKit/CAPUsageStore.swift:58-63`）。
- `fail`：只写该资源 error，loading=false；snapshot 保留旧值（`Sources/CPAQuotaKit/CAPUsageStore.swift:65-68`）。
- `details` 是兼容视图：只有四类 snapshot 都存在且 window 完全相同才组合；它不代表跨端点原子数据库快照（`Sources/CPAQuotaKit/CAPUsageStore.swift:78-90,260-268`）。

读取编排（`Sources/CPAQuotaKit/CAPUsageStore.swift:162-224`）：

- 每轮 `loadDetails` 先 `cancelDetails()`，生成新 token，按 reads 顺序逐个资源顺序读取；注释说明保持最多一个详情端点在途并复用共享 permit。
- 一个资源成功立即 accept 并 `publishCoherentDetails`；不等其它资源。
- 单资源失败只 fail 该资源，循环仍按 reads 继续后续资源（除非任务取消/代际变化）。
- `refreshGroupPage` 只读 `.groups`；`retryDetailResource` 必须已有 error 且复用该资源 `requestedQuery`；`retryFailedDetails` 只重试当前失败资源，分别保留原窗口与 group offset/limit（`Sources/CPAQuotaKit/CAPUsageStore.swift:107-153`）。

测试证实：

- `firstReadKeepsSuccessfulRegionsAndRetryReadsOnlyFailure`：任一资源 401/403/404/503 不影响其它 3 个，retry 只发该资源（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:188-210`）。
- `timeoutDoesNotHideOtherResources`：超时只让该资源 `.network`，其它成功（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:212-226`）。
- `failedRefreshKeepsOnlyThatResourcesOriginalWindowAndGeneration`：新窗口中成功资源更新，失败 costs 保留旧窗口/旧 generatedAt，`requestedQuery` 是新窗口，`details` 仍只在窗口一致时组合（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:247-270`）。
- `failedGroupRetryUsesAttemptedOffsetAndPreservesOtherRegions`：groups retry 使用失败时 offset=50（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:272-293`）。
- `changingRangeKeepsPublishedWindowsAndRetryUsesTheFailedQuery`：切换 range 不发请求；retry 仍用失败窗口（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:141-167`）。

取消竞争：

- coordinator 的 `cancelAll` 递增 generation、取消 overview/details/management/requestPage 四类任务并调用 store 的 cancel 方法（`Sources/CPAQuotaUI/CAPUsageCoordinator.swift:118-136`）。
- `CAPUsageStore.cancelDetails` 换 generation、cancel detailsTask 并清 loading；`cancelOverview` 同样处理 overview pagination task（`Sources/CPAQuotaKit/CAPUsageStore.swift:155-160,270-275`）。
- 每个发布点都检查 task cancellation、coordinator generation、requestID 和 store identity（例如 overview `Sources/CPAQuotaUI/CAPUsageCoordinator.swift:138-161`，details `Sources/CPAQuotaUI/CAPUsageCoordinator.swift:218-251`）。
- `CAPWorkspaceReliabilityTests` 覆盖：旧 completion 不能移除 replacement cancellation handle、旧 cancellation 不能结束 replacement loading、外层取消传播到底层、重绑连接/切换认证/新一页竞争时 late result 不覆盖新状态（`Tests/CPAQuotaKitTests/CAPWorkspaceReliabilityTests.swift:158-249,336-448`）。

## 6. 共享 Contract Fixtures 与关键回归测试索引

### 6.1 `Tests/ContractFixtures/` 全部文件

| 路径 | 字节数 | 用途与核心结构 |
| --- | ---: | --- |
| `Tests/ContractFixtures/cpa-envelope-v1.json` | 6523 | 28 个 `api-call` envelope 向量。顶层 array；每项 `{name,now,envelope,expected}`。覆盖 `status_code/statusCode` 大小写与字符串/整数/指数/小数/布尔/null/缺失、100...599 边界、fractional 不截断、`header/headers` alias、Retry-After scalar/array/HTTP-date/RFC3339/无有效值、primitive/null body 拒绝（`Tests/ContractFixtures/cpa-envelope-v1.json:1-170`）。 |
| `Tests/ContractFixtures/quota-parity-v1.json` | 1396 | 4 个跨语言 quota parity 向量。顶层 array；每项 `{name,provider,body,expected_*}`。覆盖 Codex 超 100% primary 独立、plugin summary-only 不是 0%、xAI percent/cents、plugin 缺失 ratio 不推断 zero/unlimited（`Tests/ContractFixtures/quota-parity-v1.json:1-34`）。 |
| `Tests/ContractFixtures/monitoring-v1-session.json` | 795 | 单个 monitoring v1 session。字段：`version/id/source_id/account_ids/activity_id/starts_at/expires_at/next_refresh_at/status/revision/delivery_state/snapshot`；snapshot 内含 version/sequence/phase/generated_at/expires_at/accounts，账号含安全 label、provider、window、remaining_fraction、observed_at、status（`Tests/ContractFixtures/monitoring-v1-session.json:1-32`）。 |
| `Tests/ContractFixtures/monitoring-capabilities-v1.json` | 579 | monitoring capabilities：version/generated_at/sources/capacity。source 含 account id、safe_id、label、provider、window_id/window_label；capacity 含 limit/used/remaining/warning_at/status/can_create_session/can_record_cancellation（`Tests/ContractFixtures/monitoring-capabilities-v1.json:1-28`）。 |
| `Tests/ContractFixtures/monitoring-lifecycle-v1.json` | 14324 | object `{version,cases}`；每个 case 有 `name` 与多个按生命周期排列的 `sessions`，用于验证 active->terminal 转换及 terminal 之后 late active response 不得复活（开头示例见 `Tests/ContractFixtures/monitoring-lifecycle-v1.json:1-90`）。 |

fixture bundle 机制：`ContractFixtures.bundle` 要求从 test bundle resources 取，而不是从源码树临时路径取；`sharedFixturesAreBundledRatherThanReadFromTheSourceTree` 至少检查 `monitoring-v1-session.json` 与 `quota-parity-v1.json`（`Tests/CPAQuotaKitTests/MonitoringContractTests.swift:10-28,49-56`）。

### 6.2 跨语言移植必须带走的关键测试与核心断言

**共享合同/解析**

1. `sharedCPAEnvelopeVectorsMatchNativeUnwrapping`（`Tests/CPAQuotaKitTests/MonitoringContractTests.swift:58-85`）：所有 `cpa-envelope-v1` 向量；成功仅 2xx 且 body 非空；非法 envelope 必须 `.invalidResponse`；上游拒绝必须有 `.upstream` layer/status，429 必须有 `.rateLimited` 与期望 retryAfter。
2. `sharedQuotaVectorsMatchNativeParserSemantics`（`Tests/CPAQuotaKitTests/MonitoringContractTests.swift:131-161`）：4 个 quota parity 向量；Codex 125% primary remaining=0 且 secondary 独立；xAI cents/percentage；plugin summary 与 unknown ratio。
3. `rejectsUnsafeNumericIdentityWithoutFallingBackToAnotherField` / `safeNumericIdentitiesRemainExact` / `largeStringIdentitiesRemainExact`（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:102-129`）：账号身份安全整数边界与字符串大整数。
4. `decodesInventory` / `rootObservationIsNotQuotaObservation` / `newestModelQuota`（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:131-263`）：inventory 形状、passive observedAt 不与根时间混淆、model_quotas 选最新。
5. `decodesActiveWindows` / `keepsNullCreditsUnknown` / `convertsRemainingFraction` / `convertsCents`（`Tests/CPAQuotaKitTests/QuotaParsingTests.swift:476-728`）：三种 quota parser 的核心单位与 unknown 语义。

**连接/网络/限流**

6. `serverCanonicalizationAndPrefix` 与 `rejectsUnsafeServerAddresses`（`Tests/CPAQuotaKitTests/CoreModelTests.swift:7-23`）：URL 规范化、反代前缀、安全拒绝。
7. `configurationDisablesSharedCookiesAndCaches`、`doesNotSendSharedCookies`、`rejectsOversizedDeclaredContentLength`、`rejectsBodyThatExceedsLimitWhileStreaming`、`redirectHandlerRefusesToFollow`、`unknownErrorsDoNotLeakTheirDescription`（`Tests/CPAQuotaKitTests/HTTPTransportTests.swift:180-383`）：传输安全边界。
8. `usesFixedReadOnlyCodexTemplateAndServerTokenSubstitution`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:12-32`）：api-call 固定 POST、GET、上游 URL、`Bearer $TOKEN$`、Codex account id header，且不访问 reset。
9. `liveCacheAvoidsRepeatCallsAndForceBypassesIt` 与 `retryAfterPreventsEvenForcedEarlyRetries`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:73-81,234-251`）：force 的真实边界。
10. `directConcurrentCallsStillRespectTheThreeRequestLimit`、`managementAuthorizationFailureStopsSchedulingMoreAccounts`、`explicitSuccessfulReloadDoesNotClearTheAuthorizationCircuit`（`Tests/CPAQuotaKitTests/CPAClientTests.swift:114-128,178-223`）：并发 3、熔断排队停止、成功不清 circuit。
11. `usageFailureBlocksQuota` / `quotaFailureBlocksUsage` / unauthorized 变体（`Tests/CPAQuotaKitTests/CAPUsageCoordinatorTests.swift:39-93`）：CPA 与 CAP 管理统计共享 circuit。

**CAP 合同**

12. `thirtyMinutesEndsAtPreviousUTCMInute`、`codableKeepsLegacySecondsReadableAndRoundTripsNewRanges`、`calendarMonthsSubtractWholeUTCMonthsFromTheMinuteEnd`（`Tests/CPAQuotaKitTests/CAPUsageWindowTests.swift:9-174`）：窗口截断、编码兼容、UTC 月回退。
13. `automaticCollectionStopsAtTenPagesAndFiveThousandRows`、`paginationChangesNeverClaimCompleteness`、`cumulativeBudgetReservesRoomBeforeAnotherUnknownSizePage`、`oversizedIndividualResponseIsRejected`、`boundedPaginationKeepsOneWindowAndMarksOffsetUnverified`（`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:69-125`）：分页预算与完整性。
14. `anonymousRateLimitIsVisibleAndCannotBeBypassedByAnotherResource` 与 `managementCircuitRemainsClosedForEveryRegion`（`Tests/CPAQuotaKitTests/CAPUsageResourceTests.swift:103-116`；`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:310-325`）：匿名资源冷却与管理 circuit 隔离/共享语义。
15. `tokenAccountingFollowsTheUpstreamPrecedence`、`modelCountersIncludePartialFailureUsageButNotItsSpeed`、`unknownReasoningAccountingDoesNotGuessSpeed`、`missingTTFTStillProvidesEndToEndSpeed`、`generationRateWeightsDurationAndExcludesMissingTTFT`（`Tests/CPAQuotaKitTests/CAPUsageAggregationTests.swift:7-113`）：effectiveOutput 优先级与加权 TPS。
16. `firstReadKeepsSuccessfulRegionsAndRetryReadsOnlyFailure`、`timeoutDoesNotHideOtherResources`、`failedRefreshKeepsOnlyThatResourcesOriginalWindowAndGeneration`、`failedGroupRetryUsesAttemptedOffsetAndPreservesOtherRegions`（`Tests/CPAQuotaKitTests/CAPUsageAnalyticsTests.swift:188-293`）：四资源独立状态与重试查询守恒。
17. `monthOverviewReadsOnlyInitialAndNeverScansRequestPages`、`returningToHourRangesNeverDisplaysMonthDataAsSamples`（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:314-373`）：月度服务端汇总与样本统计互不混入。
18. `metadataPrivacyMasksEachEmailWithoutChangingStoredIdentity`（`Tests/CPAQuotaKitTests/CAPFrontendPresentationTests.swift:382-388`）：CAP 诊断 metadata 邮箱遮挡。

**连接事务/取消竞争**

19. `cancellingInitialValidationDoesNotPersistOrReportConnected`、`forgettingDuringInitialValidationDiscardsLateConnectSuccess`、`supersededConnectionDoesNotOverwriteNewerSessionState`、`cancellingSwitchDuringOldCredentialRemovalRestoresTheEntirePriorCredentialSet`（`IntegrationSessionRegressionTests.swift` 索引）：连接事务关键回归。
20. `failedCandidateAfterPublicationKeepsCAPBoundToTheAcceptedConnection`、`rebindingCannotPublishThePreviousConnectionsLateResult`、`groupPageCancellationRebindAndModeChangeRejectLateResults`（`Tests/CPAQuotaKitTests/CAPWorkspaceReliabilityTests.swift:213-249,396-448`）：CAP 绑定、重绑与 late result 隔离。

## 7. 当前可达 vs 不可达、已知源端缺陷/冲突

### 7.1 可达且由源码直接确认

- 只读管理面：`auth-files`、provider discovery、quota fetch、api-call proxy、API key list discovery、CAP 管理统计均在代码中存在并有合成传输测试。
- CAP 资源面 5 个 endpoint + request pagination 均存在；匿名/管理 key 是显式模式，代码没有静默升级路径。
- 传输、并发、circuit、cooldown、取消和 generation 隔离在源码与合成测试中均有对应不变量。

### 7.2 不可达/不能由本快照证明

- 本次扫描未连接真实 CPA/CAP；`docs/CAP_USAGE_BACKEND.md:3` 明确公开协议参考固定上游 commit，不代表用户实例安装版本，“尚未连接真实部署”。文档中 `aggregate.go` 等外部链接内容本次未联网读取，不能当作本快照事实。
- `docs/CAP_USAGE_BACKEND.md:34` 虽引用固定上游 `usageRangeFromQuery/presetUsageRange` 证据，但同段明确“不代表用户实例已完成兼容性验收”。
- `docs/VERIFICATION.md` 是 2026-10-25 历史记录，自己声明“测试结果不代表当前提交”（`docs/VERIFICATION.md:1-4`）。其中 106 tests、实服 4 账号验收、旧缺陷修复记录不能证明当前 SHA 的测试状态或当前服务可达性。
- `docs/RELEASE_GATES.md` 定义的是候选验收要求，不表示已通过；且记录 2026-11-08 时 `main` 服务端保护仍未配置完成，需要人工门禁（`docs/RELEASE_GATES.md:1-30`）。
- iOS 17 真机/旧系统、Keychain 实机、CAP 5000 条性能、反代权限等仍属发布门禁要求的实机/部署验收项，不是源码可证明事实（`docs/RELEASE_GATES.md:40-55`）。

### 7.3 观察到的源端不确定点/文档差异

1. **插件时间偏移合同不确定**：`Sources/CPAQuotaKit/QuotaParsing.swift:105` 注释明确“插件合同没有确立 `serverTimeOffsetMs` 的符号，所以时间按提供值使用”。跨语言移植不应擅自发明偏移方向。
2. **历史验证文档与当前 SHA 不可直接等同**：`VERIFICATION.md` 的 106 项测试/实服验收是历史基线；当前快照包含后续 CAP/前端测试，数量明显已演进。报告未运行 `swift test`，因此本文件不断言当前测试通过。
3. **`details` 兼容视图易被误读**：源码与文档一致强调四资源 window 相同只是兼容组合，不是跨端点原子快照（`Sources/CPAQuotaKit/CAPUsageStore.swift:78-80,260-268`；`docs/CAP_USAGE_BACKEND.md:77`）。移植时应优先使用四个独立 state，而不是以 `details` 作为唯一事实源。
4. **CAP 管理统计 DTO 比资源 DTO 宽松**：`CAPUsageStats` 顶层除 `summary` 外均 optional（`Sources/CPAQuotaKit/CAPUsageStats.swift:19-30`），而 `CAPUsageInitialStats/Trends/Groups/Costs` 多个顶层字段为必需。不要把资源 DTO 的必需性回推到管理统计。
5. **nil sequence 不去重**：自动分页只对非 nil `sequence` 检测重复（`Sources/CPAQuotaKit/CAPUsageClient.swift:126-131`）；若上游省略 sequence，代码不会用其它字段去重。这不是文档显式强调的缺陷，但移植时必须保持或 consciously 改变。
6. **管理 401/403 circuit 在 coordinator 生命周期内不会自动恢复**：`check` 只清除到期的 429（`Sources/CPAQuotaKit/QuotaRequestLimiter.swift:70-76`）。这符合“显式重连/新 coordinator”语义，但任何移植若实现自动恢复都会偏离源行为。
7. **endpointUnavailable 在 provider discovery 中不是告警**：inventory 内发现 provider 时，404/501 被解释为旧服务端无能力并返回空 providers、warning=nil；其它非 management-blocking 错误才成为 `capabilityWarning`（`Sources/CPAQuotaKit/CPAClient.swift:133-147,176-197`）。这与“所有端点不可用都显示错误”的直觉不同，需按源实现。
8. **xAI 实服覆盖有限**：历史文档明确 xAI 只有结构 fixture，实服账号 disabled 未查询；其它未实现平台返回 unsupportedProvider（`docs/VERIFICATION.md:83-85`）。当前扫描未见新的实服证据。

---

提取完成时间：2026-11-28。未执行构建、测试或网络验证；本文是源码事实快照，不是当前服务可用性或测试通过证明。


