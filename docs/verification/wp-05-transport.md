# WP-05 · Core 领域模型与受限传输验收

2026-11-28，**指定的四项离线门禁全部通过**。本次验收的是 Core 基础层，不是实服连通、宿主保险箱或完整的 inventory/reader 流程。

## 环境与复现

Docker Cloud Sandboxes CLI v0.50.1，`<cloud-sandbox>`，ID `<sandbox-id>`，8 vCPU / 16 GiB，Linux x86_64、Go 1.27.3、`/usr/bin/gcc`。首次 `diagnose` 报 Cloud API unreachable，但 `ls`、`inspect`、自动恢复、文件传输及 `exec` 成功；复测曾出现 Docker Hub refresh lock 超时警告，不影响命令结果。未改变 TLS 配置或本机 Go。

在新的 `/workspace/wp05` 放入 `go.mod`、`go.sum`、整个 `internal/core`、`scripts/check-deps.sh` 和只读 envelope fixture。云端 fixture SHA-256：`82c48dc970b1b87eb912536977d17538419907dfb26a8a08efa6e7f53caaf207`。无远程业务请求，HTTP 由内存 RoundTripper 模拟；未上传全仓、平台数据或凭据。

在该目录设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local` 后执行：

| 命令 | 退出码 | 观察结果 |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | windows/amd64、darwin/arm64、linux/amd64 三目标通过 |
| `go test -v ./internal/core/domain/... ./internal/core/transport/...` | 0 | 16 个顶层测试（domain 3、transport 13），另有 34 个子测试，其中 envelope **28/28**；日志 `/workspace/wp05/wp05-tests.log` |
| `go test -race ./internal/core/...` | 0 | app、domain、transport 通过；ports、storage 无包内测试。最终轮 app 命中首轮缓存 |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/...` | 0 | 包交叉构建成功；不是 Windows EXE 或真机运行 |
| `go test -race -count=10 ./internal/core/transport/...` | 0 | 传输包十轮重复运行通过，无 race 报告 |
| `go vet ./internal/core/domain/... ./internal/core/ports/... ./internal/core/transport/...` | 0 | 无诊断 |

本地成果为三个包的源码与测试，无二进制需下载。最后 `inspect` 为 **running**，`on_timeout=stop`；按接力要求未停止或续期。

## 已验证的合同边界

| INV | WP-05 断言 |
|---|---|
| 001 | 反代前缀、443、单次剥离管理后缀、v0/v8 路由；直接构造与 JSON 恢复都拒绝点段、编码分隔符、userinfo、query/fragment、非法端口 |
| 002（领域部分） | 两种 key 均按 UTF-8 字节限长、拒控制字符，默认格式、Go 格式和 JSON 脱敏；短 key 不暴露后缀。未测原生输入/保险箱接线 |
| 004 | 单跳传输不跟 3xx、不回送 Cookie；匿名去掉 Authorization（含非规范大小写）；声明超限零读取，无长度/虚假小长度只读到 4 MiB + 1；刚好 4 MiB 成功；超时/取消关闭一次，取消与超限竞争不发布响应 |
| 005 | 管理、匿名 CAP、账号共 3 permit；排队 FIFO、撤销不占名额；401/403 拒绝等待者，迟到成功或 429 都不解封；推进 48h 无效，新的 coordinator 可用 |
| 006 | 管理全局、匿名 CAP 客户端跨路径、upstream 账号各自记录冷却；较晚 deadline 获胜；到期再允许；调用者修改返回 deadline 不改变内部状态；传输层无 force 旁路 |
| 007（传输部分） | 外层状态与内层错误分开；遍历原始 28 向量，比较解包 body 或 kind/layer/status/retryAt；内层 403 不触发管理熔断。v8 发现退路和固定 provider 请求模板归调用方后续集成验收 |
| 008（字段部分） | 原始 JSON 整数 token 的安全边界、双向越界、浮点/指数/bool 拒绝、字符串大数保持精度。清单优先级和重复最终 ID 归 WP-07 整批测试 |
| 034（Go 部分） | 三目标 Core 依赖守卫通过；domain 无直接 I/O 实现依赖。未测试前端或宿主 |

## 给 WP-06 / WP-07 的接入点

- `domain.NewCPAServer(string) (CPAServer, error)`；`Identifier()` 作为存储绑定，`ManagementEndpoint(path)` / `V8ManagementEndpoint(path)` 只用于固定路由。`NewManagementKey`、`NewCPAClientAPIKey` 的值通过 `SetBearer(HeaderSetter) error` 装配请求，无明文 getter，`Hint()` 只属推理 key。
- `ports.Clock` 提供 `NowUTC() time.Time` 和 `NewTimer(time.Duration) Timer`。`ports.SecretStore` 的 `Get/Put/Delete` 接受类型化 `Namespace` 和绑定 ID，记录为 `[]byte`，使用 `ErrNotFound/ErrDecryptFailed/ErrStorageUnavailable`。平台适配层需要显式映射自身错误；本包未改动平台实现。
- `transport.NewClient(http.RoundTripper, ports.Clock) *Client` 实现 `ports.HTTPDoer.Do(*http.Request, domain.Layer) (ports.HTTPResponse, error)`。请求携带 context；`domain.Management` 为鉴权管理请求，`domain.CAPResource` 为匿名请求。此端口仅供 Core 内部可信路由构造器使用，不是 bridge 通用代理。
- 一个连接只建一个 `transport.NewManagementCoordinator(ports.Clock)`。`WithPermit(context.Context, Scope, func() error) error` 包住**请求和解包**，返回 `UnwrapAPICallEnvelope([]byte, time.Time) (json.RawMessage, error)` 的错误才能登记账号冷却。传 `Scope{}`（管理）、`AccountScope(id)`（非空最终账号 ID）或为同一匿名 CAP 客户端保留一个 `NewAnonymousCAPScope()`（不能每条路由新建）。`Check(Scope) error` 用于查询资格，不代替 `WithPermit`。缓存/force 在上层，不得绕过此入口。
- `domain.ParseIdentityToken(json.RawMessage) (string,error)` 校验单个非 null 字段；调用方处理缺失、null、优先级和清单去重。共享值类型为 `AccountIdentity`、`QuotaWindow`、`QuotaMetric`、`QuotaCredits`、`QuotaSnapshot`、`QuotaAccountRecord`、`QuotaOperation`，缺失数值和时间用指针，操作分区用 `AccountSet`。`*domain.CPAError` 仅含 `Kind/Layer/StatusCode/RetryAt`。
