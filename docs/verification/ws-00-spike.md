# Stage C0 最小两轮实网探测报告（ws-00-spike）

- 执行时间：2026-11-30 01:20 (+08:00)
- 基线分支：`feat/websearch-agent`（基于 `main` `14624f7`）
- 执行方式：临时目录 `%TEMP%\cpa-websearch-spike` 独立 Go overlay 只读探针（`roVault` / `roPrefs`，零本地写入、零敏感报文落盘）
- 实测总耗时：`15.72s`；Exa 实测总费用：`$0.020`

---

## 1. Exa `/search` 与 `/contents` 实测

| 场景 | 端点 / 模式 | HTTP | 耗时 | 返回条数 / URL 状态 | 内容长度（runes） | 费用（USD） |
| --- | --- | --- | --- | --- | --- | --- |
| 英文技术查询（首次建连） | `/search` (`type=auto`, `highlights.maxCharacters=1200`) | 200 | 2,772 ms | 5 条 | 5,993 | `$0.007000` |
| 中文时效查询（复用连接） | `/search` (`type=auto`, `highlights.maxCharacters=1200`) | 200 | 1,012 ms | 5 条 | 5,997 | `$0.007000` |
| 英文技术查询（极速缓存） | `/search` (`type=lite`, `highlights.maxCharacters=1200`) | 200 | 377 ms | 5 条 | 5,999 | `$0.004000` |
| 单页重点抽取 | `/contents` (`highlights`, `maxCharacters=8000`) | 200 | 614 ms | 1 条 (`success`) | 7,990 | `$0.001000` |
| 单页正文抽取 | `/contents` (`text`, `maxCharacters=8000`) | 200 | 258 ms | 1 条 (`success`) | 8,000 | `$0.001000` |

### 结论
1. **HTTP/2 + keep-alive 连接复用收益显著**：首次建连 2.77 s，复用连接后 `/search auto` 仅 **1.01 s**，`/contents text` 仅 **258 ms**，远优于预期预算，完全验证了 RD2 专用 HTTP/2 `http.Transport` 的必要性。
2. **Exa `/contents` 足以覆盖首版主力网页阅读**（614 ms / 258 ms，`$0.001`/页），支持按规划先以 Exa 原生阅读交付首版，MCP 留作 Stage D 按需扩展。
3. `costDollars.total` 在 `/search` 与 `/contents` 均稳定返回，可安全映射为 `*int64` `CostMicros`。

---

## 2. CPA 双路由 + 显式思考档完整两轮 Tool Calling 实测

- 已发现模型总数：`68`
- 抽样主力模型：
  - **Messages 路由**：`claude-sonnet-4-6`（显式 `thinking: { type: "enabled", budget_tokens: 1024 }`, `max_tokens: 2048`）
  - **Chat Completions 路由**：`gpt-5.6-sol`（显式 `reasoning_effort: "low"`, `stream_options: { include_usage: true }`）

| 路由 / 模型 | 轮次 | HTTP | 耗时 | 停止原因 | 关键协议观测 | Usage (`in` / `out`) | 最终引用 `[1]` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Messages (`claude-sonnet-4-6`) | Round 1 | 200 | 2,841 ms | `tool_use` | `blocks=3`, `thinking=true`, **`signature=true`**, `redacted=false`, `tool_use_id_present=true` | `618` / `108` | — |
| Messages (`claude-sonnet-4-6`) | Round 2 | 200 | 2,260 ms | `end_turn` | 原序回传 `thinking`+`signature`+`tool_use` + `tool_result` 被上游完整接受 | `800` / `38` | `true`（154 runes） |
| Chat Completions (`gpt-5.6-sol`) | Round 1 | 200 | 1,994 ms | `tool_calls` | `calls=1`, `reasoning_runes=0` | `366` / `24` | — |
| Chat Completions (`gpt-5.6-sol`) | Round 2 | 200 | 2,435 ms | `stop` | 回传 `assistant.tool_calls` + `role=tool` 被上游完整接受 | `440` / `28` | `true`（108 runes） |

### 关键架构结论（直接指导 Wave 3 引擎重构）
1. **双路由均通过完整两轮实测**：Messages 与 Chat Completions 在本机 CPA 上均支持显式思考档 + `tools` + 第二轮 `tool_result` 回填并正常产出带 `[1]` 引用的答案，两条路由在 Stage C 均可点亮 `agent` 模式。
2. **Messages 必须原序保存并回传 `thinking` + `signature` 块**：实测确认 Round 1 返回了 3 个 block 且包含 `thinking` 与 `signature`，不可用 UI 展示的 `reasoning` 纯文本替代，必须按 RD6 存入引擎不透明续轮态（`Continuation`）原样回传。
3. **双视图 Usage 必要性再次确认**：Round 1 与 Round 2 的 `input_tokens` 分别为 `618 → 800`（Messages）与 `366 → 440`（Chat Completions）；累计输入用于费用统计（`1,418` / `806`），末轮输入（`800` / `440`）专供 `ContextMeter` 上下文环显示。
