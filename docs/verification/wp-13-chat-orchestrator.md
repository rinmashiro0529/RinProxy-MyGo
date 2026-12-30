# WP-13：聊天会话编排与 IPC 验证

2026-11-28。**指定门禁全部通过**：合成 Core/Bridge 测试、竞态检测、三目标依赖检查、Windows 交叉编译、可重复的 TypeScript 绑定生成。目标工作树基于 `f139e6bc85e9623793c2c26d95d6c8c7af3f0dba`。没有改写本机前端、暂存、提交、部署、连接真实推理服务、启动原生窗口或使用真实用户数据目录。

## 变更清单

| 仓库相对路径 | 改动 |
|---|---|
| `internal/core/connection/{session.go,credentials.go,inference.go,inference_test.go}` | 替换或忘记已接受会话时取消其生命周期。进程内发现方法在管理请求之前核对 epoch/revision，返回前再次检查会话身份。不把 client、签名器或密钥类型交给 Bridge。 |
| `internal/core/storage/conversation.go` | 新增 `AppendWithServer` / `ReplaceTailWithServer`，保留旧签名。CAS 检查、更新目的地、写入消息、生成新版本属于同一事务；写入无效消息时目的地和截断一起回滚。集成测试直接使用真实 SQLite 验证。 |
| `internal/core/chat/{orchestrator.go,generation.go,continuation.go,continuation_test.go}` | 管理绑定、opaque 选项、只读状态、每会话任务、一次性确认和标题。先检查完整历史，确认后仅按已存摘要读取保留的图片。搜索前提交占位和 attempt；串行提交 checkpoint/终态；待判定重复文本只在内存中保留。 |
| `internal/core/app/chat.go`、`internal/bridge/chat.go` | 投影摘要、消息、库、attempt 和十进制 usage。全部 21 个方法验证主窗口，只返回业务错误，不回传数据库路径、网络诊断或请求头。 |
| `cmd/app/main.go` | 注册锁版 SQLite 驱动、运行时打开 `paths.DataDir()`、装配第六个 Service。退出时先关闭会话任务再关闭数据库。保留五个旧 Service。 |
| `tests/bridge/chat_test.go`、本报告 | 通过实际 Bridge 方法、合成调用者、临时数据库、内存管理/搜索/推理传输验证。 |

WP-11 schema 没有变化：WP-13 最终输入和 WP-11 云端原件的 SHA-256 均为
`399e6908362ac46d7a489015b1efa8a34a4200cc72d2bb3a0f75b66c27d6b404`.
没有改动 `go.mod`、`go.sum`、WP-12/WP-14 冻结文件或本机绑定。

## 环境与门禁

复用 `<cloud-sandbox>`，ID `<sandbox-id>`，Linux x86_64，8 vCPU / 16 GiB。前后 `inspect` 均为 **running**。未停机、改规格、延期或创建新机器。`sbx version` 为 v0.50.1；`--cloud diagnose` 显示已认证、Cloud 可达，提示可更新和已有信任库覆盖；未修改 TLS 或本机 Go。

新建隔离目录 `/workspace/wp13`，以 WP-09/11/14 云端文件起步。最终上传本机当前的 `internal`、`cmd/app`、`tests/bridge`、`tests/migration`、`testdata`、`scripts/check-deps.sh`、模块文件和 `mygo.config.ts`，不包含用户数据、Git 元信息或本地前端目录。最终源码包解包前校验本地与云端 SHA 一致：`809d664e2cc35d75ed4744ecdca63323cdc1b36b868e33ab69d55969ea261203`。已检查差异，对未跟踪的 `conversation.go` 另与 WP-11 云端原件比对；涉及的 Go 文件 `gofmt -l` 无输出。

Go 1.27.3、锁版 Node v22.22.1。以下命令在 `/workspace/wp13` 使用 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local` 和 `set -euo pipefail` 执行。

| 命令 | 退出码 | 实测结果 |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | `deps.log`：windows/amd64、darwin/arm64、linux/amd64 均通过。 |
| `go test -v ./internal/core/connection/... ./internal/core/storage/... ./internal/core/chat/... ./internal/bridge/... ./tests/bridge/...` | 0 | `tests.log` 共 268 行，五个包均通过。 |
| `go test -race -count=1 ./internal/core/... ./internal/bridge/... ./tests/bridge/... ./tests/migration/...` | 0 | `race.log`：11 个包通过，`ports` 无测试；未报告竞态。含 SQLite 重启和迁移回归。 |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/app/... ./internal/...` | 0 | `windows.log` 为空；仅交叉编译，不代表 Windows 宿主运行通过。 |
| 两次 `mygo generate`；`cmp first-final.ts frontend/src/bindings/system.ts` | 0 / 0 / 0 | 两次均报告 `Wrote`，两份输出均为 14,175 字节、SHA 一致。 |
| `python3 verify-legacy.py` | 0 | `/workspace/wp09/final-first.ts` 中原有的 31 个 interface/service 声明块逐字节保留，包含五个 Service 对象。见 `signatures.log`。 |

生成命令（`preliminary.ts` 来自本次云端预生成）：

```bash
cd /workspace/wp13
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PATH=/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin:/workspace/wp00.gkH8o4/bin:$PATH
export XDG_DATA_HOME=/workspace/wp13/isolated-data XDG_CONFIG_HOME=/workspace/wp13/isolated-config
command -v node mygo
node --version
mv frontend/src/bindings/system.ts preliminary.ts
mygo generate
mv frontend/src/bindings/system.ts first-final.ts
mygo generate
cmp first-final.ts frontend/src/bindings/system.ts
sha256sum first-final.ts frontend/src/bindings/system.ts
python3 verify-legacy.py | tee signatures.log
```

**云端冻结产物：** `/workspace/wp13/frontend/src/bindings/system.ts`，SHA-256 `448de71524320188ce466d7a0e4d95f401e238fca3f584ea5fa97fe7a67007c0`。未下载或覆盖本机 `frontend/src/bindings/system.ts`；检查时本机仍是 WP-09 的 `361c0d71cba48f32872aaebfb1dea58c4f3adede5e3eacd8ccb18048401464e7`。WP-10 收尾后由主任务整合。

中间异常：先写的发现测试因 `DiscoverClientAPIKeys undefined` 编译失败，实现后通过。目录准备和局部测试启动各有一次 `sbx exec` 返回 `unexpected EOF`，检查沙盒和目录/进程状态后重试；未把断线调用计作门禁通过。本机 PowerShell 无 `rg`，使用原生文件检查。辅助镜像 `<source-mirror>` 没有冻结 SHA 对象；本报告的行为依据是约定的合同、源提取件和交接报告。

## INV 覆盖

| INV | 反例与断言 |
|---|---|
| 019 | `TestDiscoveryBoundToAcceptedSession` 拒绝错误 revision 和换服后迟到的发现结果。`TestChatCrossServerRestartAndKeyChange` 断言唯一自动选、多选不自动选、实际用第二把 key 发往 B，旧确认和错误会话 ID 均被拒。A → 确认发往 B → 完成 → 关库重开 → 切回 A，仍需确认，显示四条历史消息，预览阶段零推理、零会话修改。`TestChatUnknownOriginImageCountsAndStaleVersion` 验证未知来源、一张旧图和并发改名使确认失效。 |
| 021 | `TestChatTerminalPersistsOrderedAttemptsAndUsage`：先遇 422，再收到文本、reasoning、usage 后 EOF。首 attempt 失败、usage 为零；末 attempt 为 interrupted，六项计数分别为 8/13/3/21/5/0，部分输出保留，EOF 不冒充成功。既有 WP-12 禁止可见输出后重试及六次上限测试也已运行。 |
| 022 | `TestChatCombinedTruncationProofAndAtomicRollback` 检查四条历史的组合预览、无效目标和过期确认不截断、无效 entry 同时回滚来源及尾部、确认后不发送删除的 turn。`TestChatCheckpointStopAndContinuation` 检查两次串行 checkpoint、精确停止、旧 stop 不影响续写、待判定前缀不落盘、全重复为失败、仅追加新后缀，旧 attempt 不变、总量 5 → 7 → 10。`TestReplayUsesRawSubstantialFullTargets`、`TestContinuationPinsQuestionAndExcerpt`、`TestContinuationFailureWhitelist` 覆盖显著性双阈值、禁止归一化、首尾裁剪、固定触发 turn 和白名单。`TestChatTitleCASAndWatchIsolation` 验证自动标题、手动改名优先、删除取消迟到标题。 |
| 025 | `TestChatDeletedAndConflictedTasksNeverReplay` 验证正常删除、其他写者删除、其他写者更新版本三种情况：旧流停止、无复活、不刷新版本重放。`TestChatSearchFailureChecksOwnershipBeforeInference` 验证占位先于搜索提交，搜索失败仍可无搜索回答，但搜索期间 stop/delete/rebind 后零推理请求。既有进程崩溃/恢复迁移测试参加了 `-race`。 |
| 033 | `TestChatCheckpointStopAndContinuation` 验证忙时拒绝、迟到取消不影响新任务。重复读快照不发请求、不追加输出。`Watch` 复用有界全量快照发送器，其慢端和超时行为由 `TestCAPSlowSnapshotResync`、`TestUnacknowledgedSendReleasesBridge` 覆盖。 |
| 034 | `TestEveryChatMethodRejectsForeignPage` 遍历所有绑定方法，无主窗口调用者时均在访问业务对象之前拒绝；跨服测试检查 DTO 序列化结果不含合成密钥。未提供路径读取、签名器或裸 binding。三目标依赖检查通过。 |
| 035 | 合成调用者和内存传输，不推导真实服务兼容、计费、前端体验、宿主生命周期、物理断电或真机运行结论。 |

## WP-15：ChatService 接入

以下为**生成的实际方法名**及异步 `bind` 解包后的结果类型。`Scope = {conversationId, version}`；`Command = {scope, messageId, text}`。新消息用 `messageId: ""`；续写和重生成传助手消息 ID，编辑传用户消息 ID。

```ts
createConversation(webSearch: boolean, systemPrompt: string): ChatSummary
listSummaries(): ChatSummary[]
readConversation(conversationId: string): ChatConversation
rename(scope: Scope, title: string): string
delete(scope: Scope): void
searchConversations(query: string): string[]
getLibrary(): ChatLibrary
updateLibrary(library: ChatLibrary): void
getInferenceState(): InferenceState
discoverInferenceKeys(): KeyChoices
selectInferenceKey(optionId: string): void
refreshModels(): Model[]
selectModel(modelId: string, effort: string): void
send(cmd: Command): Decision
editAndResend(cmd: Command): Decision
regenerate(cmd: Command): Decision
continue(cmd: Command): Decision
confirm(conversationId: string, confirmationId: string): Decision
stopGeneration(epoch: string, operationId: string): void
getSnapshot(): ChatEvent
watch(ch: Channel<ChatEvent>): void
```

- 仅在用户发起操作时发现 key；唯一候选直接绑定，多候选显示 `hint` 并只提交 `optionId`。之后刷新/选择模型。重新挂载用 `getInferenceState()`，不要再次发现或重绑。
- 写入携带最近读取的会话版本。`Decision.confirmationId` 非空、`operationId` 为空表示**尚未修改或发送**。展示原/新服务（原地址空表示未知）、消息/图片数及 `truncate` 删尾条数。只把 token 交给 `confirm`，不能从展示字段重造确认。
- `operationId` 非空表示占位已提交。停止使用该回执的 epoch/ID。最终读取 `ChatMessage.state/failure`；即使收到 `[DONE]`，`continuationAddedNothing` 仍是失败。续写作用于尾部助手消息，保留原 ID 和历史 attempts。
- `ChatEvent` 是可替换的**工作区快照**，外层 `operationId` 属于快照流，`payload` 是当前全部 `Live` 条目，每项携带自己的生成回执。文本、reasoning 和 usage 整体替换，不叠加。任务消失、断线、缺 seq 或通道超时时，读 `listSummaries()`、`readConversation()` 和 `getSnapshot()`，不重发命令。epoch、seq、version、六项 usage 均为十进制字符串。
- `updateLibrary` 全量替换库，应保留未编辑项；新增项 ID 可空。联网搜索在创建会话时启用，使用库中的 provider；区分 `searchFailed`、`searchNotConfigured`、`searchCompleted`。仅重放已验证的持久图片，本服务不新增原生选图器或暴露文件路径。
