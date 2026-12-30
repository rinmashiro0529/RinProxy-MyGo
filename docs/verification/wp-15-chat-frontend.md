# WP-15：桌面 AI 聊天工作区、ChatService 全量桥接与本地富内容安全验收报告

2026-11-28。完成 Phase 3 / `WP-15` 前端实现与合成验收：完整接线 `ChatService` 全部 21 个 IPC 方法，落地会话管理、客户端推理密钥发现与脱敏候选绑定、模型刷新与 7 档推理强度切换、跨服务重放与截断确认弹窗、流式全量快照 `BigInt` 水位守卫与单消息切片隔离、上滑阅读焦点保护、续写与 `continuationAddedNothing` 失败反馈、历史 `attempts` 与六维十进制 `usage` 折叠面板、三态联网搜索与安全引用卡片、记忆/技能/全局设定抽屉，以及已闭合 HTML 代码块的静态源码+一键复制安全边界（`ADR-006`）。

严格遵循 `INV-035` 验收分层声明：本文记录的前端类型检查、9 套合成单元/集成测试与离线生产构建均属于 **F 层（Frontend 合成验证）** 通过，**不等同于** Windows WebView2 桌面宿主实窗交互（D 层）或真实 CPA / 推理 / 搜索服务实例端到端验证（R 层）已通过。

---

## 1. 写集隔离与冻结边界核验

- **冻结生成绑定零改动**：`frontend/src/bindings/system.ts` 保持只读，SHA-256 实测为 `448de71524320188ce466d7a0e4d95f401e238fca3f584ea5fa97fe7a67007c0`。
- **构建与依赖锁文件零改动**：未修改 `frontend/package.json`、`frontend/pnpm-lock.yaml`、`frontend/vite.config.ts`。
- **并发后端写集零触碰**：未触碰任何 Go 源码/测试（`cmd/`、`internal/`、`tests/`）、`testdata/`、`scripts/` 或其他文档。
- **既有原型兼容**：完整保留 `frontend/src/stores/chat-spike-store.ts`，非 MyGo 宿主预览态诚实显示 `未连接桌面宿主运行时` 横幅并继续提供离线流式演练，既有 8 套测试文件（25 项用例）100% 原样通过。

### 新增与修改文件清单

| 路径 | 类型 | 关键改动说明 |
| :--- | :--- | :--- |
| `frontend/src/lib/bridge-client.ts` | 修改 | 新增 `ChatEffort`、`ChatBridgePort`、`hostChatAdapter`（接入 `ChatService` 全部 21 个方法，退订调用 `ch.close()`）以及 `getChatBridgeClient` / `setChatBridgeClient` / `resetChatBridgeClient` 测试注入入口。 |
| `frontend/src/stores/chat-store.ts` | 新增 | 实现 `useChatStore`：管理会话列表、搜索过滤、当前会话及单消息引用保持投影、`InferenceState`、7 档推理强度、实时 `ChatEvent` 全量替换快照（`BigInt` 单调 `epoch` + `seq` 水位守卫）、断线/缺 `seq`/`resyncRequired` 纯只读恢复（`listSummaries` + `readConversation` + `getSnapshot`，零模型重发）、`Decision` 确认流与 `ChatLibrary` 管理。 |
| `frontend/src/features/chat/chat-conversation-sidebar.tsx` | 新增 | 会话侧栏：新建对话（支持 `webSearch` 开关与本对话专属设定）、`searchConversations` 全文搜索、内联重命名（`rename`）与二次确认删除弹窗（`delete`）。 |
| `frontend/src/features/chat/chat-inference-bar.tsx` | 新增 | 顶栏推理控制：推理密钥状态徽章、手动触发 `discoverInferenceKeys`、多候选脱敏 `hint` 选择器（仅提交 opaque `optionId`）、`refreshModels`、模型切换与 7 档推理强度选择（`selectModel`）及设定库入口。 |
| `frontend/src/features/chat/chat-host-message-row.tsx` | 新增 | `React.memo` 单消息切片组件（仅订阅 `messagesById[messageId]`，保留 `data-render-count`）：暖赤陶用户气泡与内联编辑重发、无外框助手排版、档位降级/剥离徽章（`requested / applied / omitted`）、三态联网搜索与安全 `<web_source>` 引用卡片、折叠思考块、`continuationAddedNothing` 等失败横幅、尾部续写按钮（严格对齐 `continuable` 规则）、重新生成与历史 `attempts` + 六维精确十进制 `usage` 折叠面板。 |
| `frontend/src/features/chat/chat-confirmation-dialog.tsx` | 新增 | 跨服务重放与尾部截断确认模态框：在用户确认前零修改、零请求，清晰展示原服务（空值标未知来源）、目标新服务、历史消息数、历史图片数及 `truncate` 删尾条数，确认时仅向 `confirm` 提交原 `confirmationId`。 |
| `frontend/src/features/chat/chat-library-sheet.tsx` | 新增 | 记忆、技能与全局设定右侧滑出 `Sheet`：编辑全局规则、默认搜索 Provider（`tavily` / `brave` / `exa` / `serper` / `serpAPI`）、记忆总开关、记忆条目（新增/置顶 `pinned`/启停/删除）与自定义斜杠技能，提交 `updateLibrary` 时完整保留全部未编辑项原字段（含 `id` 与 `createdAt`）。 |
| `frontend/src/features/chat/chat-workspace.tsx` | 修改 | 按宿主可用性切换真实 `HostChatWorkspaceView` 与离线演练 `OfflinePreviewSpikeWorkspace`；挂载/卸载自动管理 `startChatSync` 生命周期；`ChatComposer` 同步融合库内启用自定义技能与 4 项内置默认技能，完整保留 WebView2 CJK IME 守卫与上滑不抢底 + Liquid Glass「回到底部」胶囊。 |
| `frontend/src/components/markdown/code-block.tsx` | 修改 | 对已闭合的 `html` / `htm` 围栏代码块提供 `仅源码展示与复制` 徽章、静态安全提示条与一键复制，不挂载任何 `<iframe>` 或执行脚本；保持未闭合流式围栏提示不变。 |
| `frontend/src/layouts/app-shell.tsx` | 修改 | 同步连接 `epoch`、`credentialRevision` 与连接状态至 `useChatStore.syncConnectionState`（失效过期确认并只读刷新 `getInferenceState`）。 |
| `frontend/src/test/wp15-chat-workspace.test.tsx` | 新增 | 新增第 9 套 WP-15 专项集成测试套件（6 项综合测试），全覆盖会话 CRUD、多选推理 key 脱敏绑定、跨服+截断零预改确认流、全量快照替换、上滑保护、精确停止、续写 `continuationAddedNothing`、`attempts` 折叠、搜索三态、断线零重发、设定库无损保存与闭合 HTML 源码安全边界。 |
| `docs/verification/wp-15-chat-frontend.md` | 新增 | 本验证报告。 |

---

## 2. INV 合同与反例覆盖映射

| INV | 前端实现与测试断言覆盖 |
| :--- | :--- |
| `INV-019` | 挂载仅调 `getInferenceState()`，绝不自动发现或重绑密钥；多选候选仅展示脱敏 `hint`、仅提交 opaque `optionId`；非空历史跨服或未知原服务发送/编辑时先弹确认框且零状态修改，确认仅提交原 `confirmationId`；连接 `epoch` / `credentialRevision` 变更或后端返回 `invalidConfirmation` 时自动作废旧确认、零模型请求。 |
| `INV-020` | 流式消息状态完全服从 Core 持久化终态（`streaming` / `completed` / `stopped` / `interrupted` / `failed`），前端绝不凭文本内容自行将流标为 `completed`。 |
| `INV-021` | 支持 `automatic / off / low / medium / high / xhigh / max` 7 档切换，助手回复头部与折叠区清晰区分 `requested / applied / omitted` 降级或剥离结果及 HTTP 状态码，六维 `TokenCounts` 全程以精确十进制字符串展示（覆盖 `UInt64.max = 18446744073709551615`）。 |
| `INV-022` | 编辑与重生成在确认前不截断本地消息列表；停止严格传当前回执 `(epoch, operationId)`；仅尾部合规状态助手消息开放「继续生成」，显式呈现 `continuationAddedNothing` 失败横幅而非伪报成功。 |
| `INV-023` | 创建会话可选开启 `webSearch`，清晰区分 `searchCompleted`（纯文本标题/摘要/URL + 复制链接，零外跳 `<a>`、零远程拉图）、`searchNotConfigured` 与 `searchFailed`（明确提示退化为无联网搜索回答）；`ChatComposer` `/` 胶囊同步读取自定义技能与 4 项内置技能。 |
| `INV-024` | 严格执行 `ADR-006` 源码退路：未闭合围栏标 `未闭合流式围栏 · 仅源码展示`，已闭合 `html` 围栏标 `仅源码展示与复制` 并提供一键复制，零 `<iframe>`、零 `<script>`、零 `dangerouslySetInnerHTML`、拦截外链图片。 |
| `INV-025` / `INV-033` | `ChatEvent` 按 `BigInt` 单调 `epoch` + `seq` 水位守卫整体替换 `text` / `reasoning` / `usage`（绝不拼接叠加）；历史静态消息切片保持 `data-render-count === "1"`；跳号缺 `seq`、`resyncRequired` 与 `watch` 断线仅调用 `listSummaries` + `readConversation` + `getSnapshot` 恢复，零重发模型请求。 |
| `INV-034` | 仅通过只读导入 `src/bindings/system.ts` 经 `bridge-client.ts` 调用 IPC，零 `fetch(` / `WebSocket` / `localStorage` / `input[type="password"]`。 |

---

## 3. 本机全量门禁实测结果

执行目录：`<repo-root>`

| 门禁项 | 执行命令 | 退出码 | 实测结果 |
| :--- | :--- | ---: | :--- |
| 严格类型与零未使用检查 | `pnpm --dir frontend exec tsc --noEmit --noUnusedLocals --noUnusedParameters` | `0` | 零类型错误、零未使用局部变量或参数 |
| 标准类型检查 | `pnpm --dir frontend typecheck` | `0` | `tsc --noEmit` 通过 |
| 全量前端单元与集成测试 | `pnpm --dir frontend test` | `0` | **9 个测试文件 / 31 项测试用例 100% PASS**（含既有 8 套 25 项 + 新增 `wp15-chat-workspace.test.tsx` 6 项） |
| 离线生产打包 | `pnpm --dir frontend build` | `0` | 转换 `3588` 个模块，产出 `frontend/dist/index.html`（`1.21 kB`，SHA-256 `0e6eac212cd24dd0a5413b910b72845918b44387bd00dd63f4c7e57fd115530c`） |
| 静态安全红线扫描 | PowerShell 扫描 `frontend/src/**/*.{ts,tsx}`（排除测试与生成绑定）中的 `fetch(`、`new WebSocket`、`localStorage`、`sessionStorage`、`dangerouslySetInnerHTML`、`type="password"`、`<iframe` | `0` | **命中数 `0`**（`REDLINE_COUNT=0`） |
| 冻结绑定哈希核验 | `(Get-FileHash -Algorithm SHA256 'frontend/src/bindings/system.ts').Hash.ToLower()` | `0` | `448de71524320188ce466d7a0e4d95f401e238fca3f584ea5fa97fe7a67007c0`（与冻结基线逐字节一致） |
| 生产产物离线 CSP 与外链核验 | 检查 `frontend/dist/index.html` 的 `Content-Security-Policy` Meta 与 `http://` / `https://` | `0` | 完整保留严格离线 CSP（`default-src 'none'; script-src 'self'; ... connect-src 'none'; base-uri 'none'; form-action 'none'`），外链 URL 数为 **`0`**（`DIST_EXTERNAL_URLS=0`） |
