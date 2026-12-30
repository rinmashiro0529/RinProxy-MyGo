# WP-07 · 清单与额度刷新验收

2026-11-28，最终源码通过四项指定离线门禁。覆盖 CPA 固定管理路由、身份校验、三类主动 reader、被动观测、双窗投影、缓存与渐进刷新。不代表实服兼容、凭据持久化、WP-06 事务或原生 UI 验收。

## 环境与实测

Docker CLI `sbx v0.50.1`，运行中的 `<cloud-sandbox>`（`<sandbox-id>`），8 vCPU、16 GiB、Linux x86_64、Go 1.27.3、gcc。`diagnose` 可达；仅提示 CLI 有新版、环境已覆盖 TLS trust store，未修改配置。

使用新目录 `/workspace/wp07`，选择传输 `go.mod`、`go.sum`、Core 包的 Go 文件、`scripts/check-deps.sh` 及验收所需的两个共享 JSON；没有上传全仓或用户凭据。`quota-parity-v1.json` 云端 SHA-256 `b851199c4afaf7e0bb1ee207067edef2ad9172c903b4804323ec03fe048848a3`。在该目录设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`，合成 HTTP 由内存 RoundTripper 返回，不启动监听器、不连接真实业务端点。

| 命令 | 最终退出码 | 观察结果 |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | windows/amd64、darwin/arm64、linux/amd64 全通过 |
| `go test -v ./internal/core/quota/...` | 0 | 17 个顶层、11 个子测试；共享原始 fixture **4/4**，另 7 个发现状态子测试。日志 `/workspace/wp07/quota-final.log` |
| `go test -race ./internal/core/...` | 0 | quota、app、domain、transport 通过，无 race 报告；末轮后三包复用首轮缓存；ports、storage 无包内测试 |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/...` | 0 | Core 包交叉编译；非 Windows 真机运行 |
| `go test -race -count=50 ./internal/core/quota/...` | 0 | 最终版本重复 50 轮通过 |
| `go vet ./internal/core/quota/...` | 0 | 无诊断 |

一次最终复测遭遇云端控制连接 `unexpected EOF`（CLI 125），未把它计为测试结果。复核沙盒 running、无遗留 Go 进程、旧日志无新增测试、最终三个更新文件本机与云端 SHA-256 相同后重跑；上表均来自成功的最后一轮。结果已通过 CLI 读取；源码在本机，无二进制需下载。最终 inspect：**running**，`on_timeout=stop`，未停机。

## 回归断言

- **INV-007**：v0 key discovery 仅 endpointUnavailable 回退 v8；403 不请求 v8，provider 404/501 无告警，503 只是告警。plugin 优先且 501 不回退，未知 reader 零请求。固定 Codex/xAI method/URL/header 在内存传输断言；内层 403 不熔断管理，账号 429 不影响其他账号。
- **INV-008–010**：ID 原始数字语法/精度与整批去重；被动用 quota 自有时间、取最新可解析模型观测；共享 fixture 验证 Codex 125% 仍独立、插件仅 summary、xAI 美分换算、插件缺 ratio。另测负/缺值、绝对 reset 优先、credits 三态、同长 review/additional 排除、双窗优先级、xAI 零分母。
- **INV-011–012**：缓存年龄 `[0,60s)` 与 stale 边界 `[-60s,300s)` 独立；更新的被动观测淘汰较旧 live 缓存。三账号受控阻塞，释放第三个即发布并补位，前两个无需完成。验证单飞的 waiter 取消、身份绑定变更不串读、busy 无第二批、管理 401 不补位、取消/局部失败保旧、快照副本无别名及两个集合分区等式。
- **INV-032（诊断子集）、034**：遮挡含全角/重复 @ 的文字、隐藏 authIndex，不更改底层 ID；disabled 优先，unsupported 实测结果优先于声明。三目标依赖门禁通过；不涉及共享开关、深链或通知。

## 冻结接口 / WP-06 接入顺序

```go
// 每个候选连接新建 coordinator；与同连接 CAP 共用。clock 可为 nil（系统时钟）。
client := quota.NewCPAClient(server, managementKey, httpDoer, coordinator, clock)
store := quota.NewQuotaStore(client)
err := store.LoadInventory(ctx) // 仅 auth-files；成功允许 Loaded=true 且 Accounts 为空
// 仅当 WP-06 自己的 generation / 凭据事务接受该候选后：
err = store.RefreshAll(ctx, false)
```

`httpDoer` 传 WP-05 的 `transport.NewClient(...)`（验证外层状态）；`coordinator` 不可为 nil。`CPAClient.LoadInventory(ctx) (Inventory,error)` 提供 `Accounts/ObservedAt/ServerVersion`。`DiscoverProviders(ctx) (map[string]bool,*domain.CPAError,error)` 的第二项是非阻断告警；`DiscoverClientAPIKeys(ctx) ([]domain.CPAClientAPIKey,error)` 的结果只供受信 Core 使用，不能直接作为 IPC DTO。`FetchAccountQuota(ctx, record, providers, force) (*domain.QuotaSnapshot,error)` 返回独立快照；同绑定同 reader 的同账号调用共享 flight，任一等待者取消会取消 flight。

`QuotaStore.LoadInventory` 显式重读权威清单；`RefreshAll(ctx,force)` / `RefreshAccount(ctx,id,force)` 刷新已载入的账号（未载入先读清单）。三个入口均同步返回 `error`；忙时返回 `quota.ErrBusy`，不代表另一操作已成功，候选阶段不能据此接受连接。账号级失败读 record.LastError，全局阻断由方法返回。`Snapshot() State` 是独立副本；`Watch() (State,<-chan struct{})` 原子取得状态和失效通知，通知关闭后重新 Watch，不重发请求。取消交给调用方 context；发布接受新连接和代际检查仍由 WP-06 负责。
