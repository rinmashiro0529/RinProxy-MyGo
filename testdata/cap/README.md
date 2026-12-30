# CAP 统计离线合成测试向量

本目录中的 3 个 JSON 文件是 Phase 2 / CAP 统计（WP-09）核心单元测试的离线 golden fixtures。它们只使用 `synthetic-*` 标识、`.invalid` / `.test` 风格合成命名与手工构造时间戳，不包含真实用户地址、凭据或对话数据，也不访问真实服务。读取这些文件时不得修改 `testdata/contracts/v1/` 中锁定的上游 fixtures。

## 共同结构

每个 JSON 文件都是 UTF-8 object，顶层字段为：

- `schemaVersion`：fixture schema 版本，当前为 `1`。
- `fixture`：稳定 fixture 名称。
- `description`：覆盖范围说明。
- `invariants`：对应 `docs/CONTRACTS.md` §6 的 `INV-*` 编号。
- `sourceAnchors`：可追溯的文档锚点。
- `decodingRequirements`：消费端必须遵守的解码、精度和重放规则。
- `caseSchemas`：各 `suite` 的输入/期望形状。
- `cases`：测试向量数组。每个 case 都有稳定唯一 `id`、`input` 与精确 `expect`；消费者必须逐项断言，而不是只验证 JSON 能解码。

CAP wire payload 使用源端 snake_case 键；fixture 的逻辑投影使用领域 camelCase 键。所有预期 `UInt64` 值都用十进制字符串表示，禁止经过 JavaScript `Number` 或二进制浮点后再比较。

## 文件与覆盖范围

### `windows-and-retention-v1.json`

- fixture：`cap.windows-and-retention.v1`；48 cases。
- 覆盖：`INV-014`；`docs/CONTRACTS.md` §2；`docs/source-extract/01-core-quota-cap.md` §5.2、§5.3。
- suite：
  - `rangeCoding`：`input.encoded` 是待解码的精确 JSON scalar；正例断言 `representation`、`canonicalEncoding`、`durationSeconds` 与 `isCalendarMonthRange`，反例断言 `error=invalidRange` 和稳定 `reason`。
  - `windowComputation`：`input.now + input.range` 精确映射到 UTC `start/end`。
  - `retentionCoverage`：固定窗口加可缺 `retainedSince` 精确映射到 `unknown/noOverlap/partial/covered`；`partial` 含精确 `availableStart`。
- 重点：UTC 整分钟向下取整（秒/纳秒截断、非 UTC offset 先转绝对 instant）、裸整数仅 `1800/86400/604800`、`hours:1..24`、`days:1..7`、`months:1..12` 边界与越界、`hours:24`/`days:7` 归一为 legacy 编码、`days:1` 与 24h 不合并、UTC 公历月回退月末钳位且保留时分、`retained_since` 四态边界。`unknown` 和 `noOverlap` 都不得被渲染成零用量。

### `wire-and-uint64-v1.json`

- fixture：`cap.wire-and-uint64.v1`；42 cases。
- 覆盖：`INV-015`；`docs/CONTRACTS.md` §2；`docs/source-extract/01-core-quota-cap.md` §5.4。
- suite：
  - `wireDTO`：`response` 指明六类响应之一（`managementStats/initial/trends/groups/costs/requests`），`input` 是精确 wire payload；正例带逻辑投影，反例带必需字段路径。
  - `uint64Wire`：`input.object` 是含 UInt64 位置的 request-like wire object；正例断言十进制字符串，反例断言非法 token。
  - `counterSum`：对 additive counter 列做列级 nullable UInt64 求和；缺项/null/溢出只使该列为 `null`。
- 重点：管理 `stats` 仅 `summary` 合法；`initial` 缺 `summary`、`models=null` 拒绝；`trends/groups/costs` 必需字段缺失或 null 拒绝；cost item 缺 `provider/model`、missing price 缺 `requests` 拒绝；`requests` 缺 `total/offset/limit/items` 拒绝但 item 全字段可缺；`0`、`2^53-1`、`2^53+1`、`2^64-1` 精确往返；`-1`、`2^64`、`1.5`、`42.0`、`1e5`、布尔和字符串 token 拒绝。
- 注意：`uint64-reject-exponent-1e5` 的原始 JSON number token 是 `1e5`。消费端如果使用会先把数字规范化成 `100000.0` 的通用 JSON 库，必须用保留词法的 decoder 或等价机制判断 UInt64 token 合法性。

### `sampling-and-aggregation-v1.json`

- fixture：`cap.sampling-and-aggregation.v1`；53 cases（15 个 `sampling`、38 个 `aggregation`）。
- 覆盖：`INV-016`、`INV-017`；`docs/CONTRACTS.md` §2；`docs/source-extract/01-core-quota-cap.md` §5.5、§5.6。
- `sampling` suite：
  - 输入固定同一原始 window、`limit=500`、`maxPages=10`、单响应 `4194304` B、累计 `8388608` B，并在请求下一页前为未知页预留整个单页预算。
  - `pages[]` 是按请求顺序排列的合成响应脚本；`wireBytes` 是权威传输字节数。fixture 内 JSON 为可读格式，不代表线上响应的字节排版；消费者可以补齐/合成 transport body 到 `wireBytes`。
  - `expect.requestedOffsets` 是允许发生的精确 offset 序列；脚本中后续页面不得被请求。非 null sequence 在期望中用十进制字符串；null sequence 不参与去重。
  - 覆盖：`total=0` 与单页完成、稳定多页 `offsetUnverified`、第二页 total 漂移、非空 sequence 重复、累计样本超过 total、未达 total 的短页、10 页上限、字节预留停止、null sequence 不假去重、echo offset/limit 不匹配、`total<0`、`len(items)>limit`、单响应超 4 MiB。
- `aggregation` suite：
  - `input.requests` 使用 snake_case wire 键。`expect.groups[].key=(provider,model,stream)`；`groupComparison=ordered` 时顺序精确，`multiset` 时按组 multiset 精确比较（避免 nil 与空字符串排序 tie 未定义）。
  - `counters` 含全部 CAPUsageCounters 键，UInt64 为十进制字符串或 `null`；`requests` 是行数，`failedRequests` 只有所有行 `failed` 已知时才计数。
  - TPS 用精确有理数表示：`tokens` 与 `nanoseconds` 是权威值；`decimal` 仅在十进制展开有限时给出，否则为 `null`。
  - `speedDecisions[]` 对每一行给出命中的规则、有效 token、是否计入端到端/生成 TPS，便于定位优先级错误。
  - 覆盖：nil 维度与空字符串/false 分组、排序、失败计数未知但 token 仍计入、Rule 1 compat/Claude/Anthropic、Rule 2 Gemini 家族与普通 `openai + geminiexecutor` 冲突反例及 reasoning null 跳过、Rule 3 已知 provider 与 reasoning=0、未知 provider 跳过、`100/2s + 900/30s` 加权端到端 TPS `31.25`、生成 TPS 权重、TTFT missing/zero/equal/greater 只入端到端。

## 使用约束

- 这些文件是合成向量，不是上游逐字节 fixtures；上游锁定 fixtures 仍唯一存放在 `testdata/contracts/v1/`。
- 修改本目录向量时同步更新本 README 与相应核心单元测试；不要因为实现红测试而直接改 golden 来消红，先核对 `INV-*` 与源锚点。
- 验证 JSON 语法、case `id` 唯一性和基本 schema 后，还应运行 `powershell -ExecutionPolicy Bypass -File scripts/verify-fixtures.ps1`，确认未破坏 shared contract fixtures。
