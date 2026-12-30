# Quota / Connection 离线合成测试向量

本目录与 `testdata/connection/` 中的 4 个 JSON 文件是 Phase 1 核心单元测试的离线 golden fixtures。它们只使用合成账号、`synthetic-*` 标识和 `.example` / `.test` 域名，不访问真实服务；读取这些文件时不得修改 `testdata/contracts/v1/` 中锁定的上游 fixtures。

## 共同结构

每个 JSON 文件都是 UTF-8 object，顶层字段为：

- `schemaVersion`：fixture schema 版本，当前为 `1`。
- `fixture`：稳定 fixture 名称。
- `description`：覆盖范围说明。
- `invariants`：对应 `docs/CONTRACTS.md` §6 的 `INV-*` 编号。
- `sourceAnchors`：可追溯的文档锚点。
- `cases`：测试向量数组。每个 case 都有稳定 `id`、`input` 与 `expect`；`expect.outcome` 或布尔期望值必须逐项断言，而不是只验证 JSON 能解码。

涉及账号 identity 的 JSON number 必须保留原始词法或至少使用精确 JSON number 表示（例如 Go 的 `json.Decoder.UseNumber` / `json.RawMessage`）。禁止先经过 `float64` 或 JavaScript `Number` 再判断安全整数。

## 文件与覆盖范围

### `../connection/server-urls-v1.json`

- 覆盖：`INV-001`；`docs/source-extract/01-core-quota-cap.md` §2.1。
- case 形状：`input` 为原始服务器地址字符串；正例 `expect.canonical/serverIdentifier` 是规范化 base URL，反例为 `outcome=reject`、`error=invalidServer` 与稳定 `reason`。
- 重点：HTTPS/host 小写、默认 `:443` 省略、合法显式端口、反代前缀保留、末尾 `/v0/management` 或 `/management.html` 只剥一次，以及 userinfo/query/fragment/反斜线/点段/编码斜线/非法端口/空 host 的拒绝。

### `inventory-identity-v1.json`

- 覆盖：`INV-008`；`docs/source-extract/01-core-quota-cap.md` §4.2。
- case 形状：`input` 是 `GET /v0/management/auth-files` 的完整 payload；`expect.accounts[]` 使用文件中声明的 `expectedAccountSchema`。
- 重点：数组根与 `{files:[...]}` 根、空列表合法、账号 ID 优先级 `id ?? name ?? auth_index/authIndex/AuthIndex`、安全整数边界 `±9007199254740991`、大数字字符串精确保留、非法 number/bool/缺失身份/重复最终 ID 拒整批、Codex `codexAccountID` 提取、`disabled` 与 `unavailable` 分离、显示名 `label ?? email ?? name ?? id`。
- 注意：数值 `9007199254740992`、`42.0`、`4.2e1` 的反例依赖原始 JSON number 类型/词义；消费端不能把它们先转成二进制浮点后再测试。

### `parsers-and-windows-v1.json`

- 覆盖：`INV-009`、`INV-010`；`docs/source-extract/01-core-quota-cap.md` §4.3、§4.4、§4.5。
- case 形状：`parser` 为 `codex-active` / `codex-passive` / `plugin` / `xai`；`context.nowUnix` 提供确定性时钟；`expect` 使用文件内 `outputSchema` 描述的逻辑 window/metric/credits 投影。
- 重点：Codex 主/副窗按 payload 位置独立，不由时长推断；`code_review_rate_limit` 与 `additional_rate_limits` 不占常规双窗槽（additional 条目使用嵌套 `rate_limit`，其逻辑 index 采用源实现标识中的 1-based 序号）；`used_percent` 的 0、58、125、负值、缺失语义；`reset_at` 优先于相对 reset；credits 的 missing/null/false/unlimited 区分；passive 不借根 `observed_at` 且 `model_quotas` 选最新可解析观测；插件 summary/groups 与 `usedFraction = 1 - remainingFraction`；xAI 必须有 `config`、cents÷100、`monthlyLimit <= 0` 不生成比例。
- `remainingFraction` 是由 `usedFraction` 派生的期望辅助值：finite used 可大于 1，仅 remaining 钳制 `[0,1]`；unknown used 时 remaining 也必须 unknown (`null`)。

### `staleness-and-cache-v1.json`

- 覆盖：`INV-011`；`docs/source-extract/01-core-quota-cap.md` §3.4、§4.5。
- case 形状：`suite` 为 `isStale` 或 `liveCache`；输入显式包含 `nowUnix`、时间戳、缓存寿命、`force`、旧错误与账号冷却截止，输出为布尔 cache/stale 判定及原因。
- 重点：passive freshness 只用自身 `observedAt`，live 用 `observedAt ?? fetchedAt`；未来 60s 边界、age 299/300s 边界、passive 缺时间必 stale；live cache 只在 `0 <= now - fetchedAt < 60s`、source=live、无管理阻断错误且 `force=false` 时命中，60s 与 clock rollback 不命中；账号冷却不因新鲜缓存或 `force` 被绕过，`force=true` 只绕过 live cache 本身。

## 使用约束

- 这些文件是合成向量，不是上游逐字节 fixtures；上游锁定 fixtures 仍唯一存放在 `testdata/contracts/v1/`。
- 修改本目录向量时同步更新本 README 与相应核心单元测试；不要因为实现红测试而直接改 golden 来消红，先核对 `INV-*` 与源锚点。
