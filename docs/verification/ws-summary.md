# 联网搜索与 Agent 工具循环里程碑汇总（ws-summary）

- 分支：`feat/websearch-agent`
- 基线：`main` `14624f7`
- 汇总时间：2026-11-30
- 证据口径：本文件只记录仓库中可追溯的 commit、文档与本次实际执行的命令；未执行或未被证据覆盖的项目明确标为未运行/未完成，不用合成测试冒充实服验收。

## 1. 里程碑与 commit 对照

|阶段 / commit|架构里程碑|可追溯证据|
|---|---|---|
|Stage A — `62ae814 feat(websearch): complete Stage A multi-provider core, Exa v2, native key input, and settings UI`|新建 `internal/core/websearch` 多 Provider 框架；五家 v1 搜索适配器；Exa v2 `highlights`、recency、细粒度 `Reason`、可空 `CostMicros`；`input.NewSearch` 独立原生输入桶；`WebSearchService`；搜索专用 HTTP/2 Transport。同一 commit 也首次加入 `docs/verification/ws-00-spike.md`。|`internal/core/websearch/conformance_test.go` 的 `TestConformance`、`TestRegistryOrderAndMetadata`、`TestNewTransport`；`adapter_exa_test.go` 的 `TestExaHighlightsFixture`、`TestExaCostDollars`、`TestExaErrorTagsAndPrivacy`；`internal/platform/input/registry_test.go` 的 `TestPurposeBucketsAreIsolated` 等。|
|Stage B — `c1f965e feat(websearch): complete Stage B isolated Schema v3, netguard, Exa /contents, Router, and WebSection UI`|抽离 `internal/core/netguard`；新增 Exa `/contents` 与无密钥 `corefetch`；Router 单生成单飞、按 key revision 冷却与 16 次请求硬上限；Schema v3 `websearch_config`、`tool_steps_json`、`last_input_tokens`；独立联网设置页与 v1 投影兼容。|`internal/core/netguard/netguard_test.go`；`fetch_core_test.go` 的 `TestCoreFetchLocalWire`；`fetch_exa_test.go`；`router_test.go`；`internal/core/storage/migrate_test.go` 的 `TestNewV3`、`TestMigrateV2ToV3`；`websearch_config_test.go`；`tests/migration/exchange_test.go` 的 `TestV1ProjectionWithLocalV3Metadata`。|
|Stage C0 — 报告随 `62ae814` 入库（报告本身记录 2026-11-30 01:20 +08:00 实测）|最小实网探针验证 Exa `/search`/`/contents` 延迟与费用，并验证 Messages (`claude-sonnet-4-6`) 与 Chat Completions (`gpt-5.6-sol`) 在显式思考档下完成“tool call → tool result 回填 → 带引用答案”两轮。|详见 [ws-00-spike.md](ws-00-spike.md)：Exa 总费用 `$0.020`；Messages usage `618/108 → 800/38`；Chat Completions usage `366/24 → 440/28`；两条路由最终均含 `[1]` 引用。该报告是限定模型/限定 CPA/单次探针证据，不是全路由兼容声明。|
|Stage C1 — `aad0e0c feat(chat): implement Stage C1 dual-protocol tool calling and opaque continuations`|引擎拆分首轮输入与同生成内续轮；`RoundContinuation` 内存能力；Messages 签名 thinking/redacted/tool_use 原序回传；Chat Completions tool_calls 拼合；tool delta 关闭重试门与完整批次授权分离；独立 tools compatibility fixture。|`internal/core/chat/tools_engine_test.go` 的 `TestToolRoundsReplayOnlyConfirmedTranscript`、`TestToolDeltaClosesRetryGateWithoutAuthorizing`、`TestToolBatchSeal`、`TestToolContinuationNeverRetriesOrCachesARejection`、`TestToolCompatibility`、`TestToolContinuationPinsResolvedRouteAndFinishesWithoutTools`、`TestToolContinuationScopeAndResults`、`TestNoToolsWireGolden`；`testdata/chat/anthropic-tools.sse`、`testdata/chat/openai-tools.sse`、`testdata/chat/tools-compatibility.json`。|
|Stage C2 — `9a60fb0 feat(chat): implement Stage C2 agent tool loop, dual-layer ledger, and live step bindings`|按需 Agent 工具循环；仅 `web_search`/`web_fetch(sourceId)`；用户 URL 预登记来源表；单生成去重；轮次/请求/并发/时间/字符预算；预留无工具收尾轮；停止/删除/换绑定撤权；续写禁用工具并重建已提交来源摘要；累计 `usage` 与末轮 `lastInputTokens` 双视图；live 步骤绑定。|`internal/core/chat/agent_test.go` 的 `TestAgentTranslationDoesNotPresearch`、`TestAgentLocalSkillRefusesModelInitiatedDisclosure`、`TestAgentSearchReadAndCite`、`TestAgentDeclaredURLsLimitsAndInvalidArguments`、`TestAgentToolsUnsupportedQuickFallback`、`TestAgentSixteenProviderRequestsReserveFinalRound`、`TestAgentParallelCompletionDoesNotAllocateIDsOutOfOrder`、`TestAgentBoundedToolContentAndDiskExcerpt`、`TestAgentContinuationAndVersionSwitch`；`tests/bridge/chat_test.go` 的 `TestChatAgentToolEventsAndRevocation`。|
|Stage C3 — Wave 4 收尾 commit（前端时间线闭环与契约文档同步）|新增 `ToolSteps` 步骤时间线（流式展开 + `aria-live="polite"` + 终态折叠摘要）；修复 `chat-store` 纯步骤帧重绘与避免多余读库；`MessageDetailsCard` 展示可空费用三态；`ContextMeter` 优先采用 `lastInputTokens`；`Composer` 联网胶囊显示模式；同步 ADR-013、INV-041–INV-044、`ARCHITECTURE` 与 `ROADMAP`。|`frontend/src/test/tool-steps.test.tsx`、`frontend/src/test/context-meter.test.tsx`、`frontend/src/test/web-section.test.tsx`、`frontend/src/test/websearch-key-management.test.tsx`；全量前端与后端终验收门禁均通过。|

## 2. 终验收全量门禁实跑记录（2026-11-30 04:16 +08:00）

| 门禁命令 | 退出码 | 观察结果 |
| --- | ---: | --- |
| `go vet ./internal/core/... ./internal/bridge/... ./internal/platform/input/... ./cmd/... ./tests/...` | `0` | 零错误（注：`go vet ./...` 在 `main` 原有未改动文件 `internal/platform/preview/com_windows_amd64.go:29` 有既有 `unsafe.Pointer` 提示） |
| `go test -race -count=1 ./internal/... ./cmd/... ./tests/bridge/... ./tests/migration/... ./tests/platform/...` | `0` | 全部 22 个含测试包 `ok`（含 `chat`、`storage`、`websearch`、`netguard`、`tests/bridge`、`tests/migration`、`tests/platform`） |
| `& ".\scripts\check-deps.ps1" -Strict -AllTargets` | `0` | `windows/amd64`、`darwin/arm64`、`linux/amd64` 三目标全通过 |
| `$env:CGO_ENABLED="0"; go build ./...` | `0` | 全仓库纯 Go 编译通过 |
| 隔离临时 AppData 下 `mygo generate` + `git diff -- frontend/src/bindings/system.ts` | `0` | `frontend/src/bindings/system.ts is up to date`（零漂移） |
| `pnpm --dir frontend lint:design` | `0` | 全部 8 项设计 token 门禁 `PASS`（所有零容忍项均为 `0`） |
| `pnpm --dir frontend typecheck` | `0` | `tsc --noEmit` 零错误 |
| `pnpm --dir frontend test` | `0` | `36 passed (36)` 测试文件，`265 passed (265)` 用例全部通过 |
| `pnpm --dir frontend build` | `0` | Vite 生产构建通过 |
| 源码 6 条安全红线扫描（`frontend/src` 排除 `test/`、`bindings/`、`dev/`） | `0` | `REDLINE_TOTAL_HITS=0`（零 `password`/`file` input、零 `<iframe>`、零 `dangerouslySetInnerHTML`、零 `window.open`、零 `fetch(`） |

## 3. 未运行 / 未立项事项

1. `tests/live/r_layer_windows_test.go` 仍硬编码 v2 校验，未在 v3 真库运行；因此没有 v3 真库 R 层证据。
2. Windows 桌面可执行文件与安装包编译（`scripts/release/build-release.ps1`）及真机目视巡检未在本分支执行，待合并前或用户测试时按需运行。
3. Stage D（受限 HTTP MCP、可选 stdio 托管、可选 SearXNG 适配器）未启动、未立项、未实现；原草案中的 MCP stdio 子进程治理 INV-045 不是已落地合同。
4. 没有任何证据表明所有 CPA 路由或所有模型都支持 tools；当前实网证据只覆盖 [ws-00-spike.md](ws-00-spike.md) 中列明的两条抽样主力路线。
