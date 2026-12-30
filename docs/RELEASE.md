# CPA Quota 0.2.0 发布说明

本文面向 Windows amd64 发布产物，说明产物校验、安装版与便携版差异、签名接入、自动更新状态和安全回滚步骤。

## 1. 发布产物

发布构建由以下命令生成：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release\build-release.ps1
```

成功后 `build\release\` 应包含：

| 文件 | 说明 |
| --- | --- |
| `cpa-quota-setup-0.2.0-amd64.exe` | NSIS 安装包（每用户安装） |
| `CPA-Quota-0.2.0-portable-amd64.zip` | 便携版 zip，内含 `CPA Quota.exe` 与 `PORTABLE.md` |
| `SHA256SUMS.txt` | 两个发布文件的 SHA-256 校验和 |

`build-release.ps1` 在写出 `SHA256SUMS.txt` 后会用 `Get-FileHash` 重新校验每一行；脚本未成功退出时不要使用半成品。

### 校验命令

在 `build\release\` 目录中，Git Bash / WSL / MSYS 环境可执行：

```bash
sha256sum -c SHA256SUMS.txt
```

Windows PowerShell 可执行：

```powershell
Get-Content .\SHA256SUMS.txt | ForEach-Object {
  $expected, $name = $_ -split '\s{2}', 2
  $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath ".\$name").Hash.ToLowerInvariant()
  if ($actual -ne $expected) { throw "$name SHA-256 mismatch" }
}
```

## 2. 安装版与便携版

### 安装版

`cpa-quota-setup-0.2.0-amd64.exe` 是每用户安装包，不要求管理员权限，默认安装到：

```text
%LOCALAPPDATA%\Programs\CPA Quota
```

安装版会创建开始菜单快捷方式，并在“设置 › 应用”中提供卸载入口。卸载会移除程序目录和快捷方式，但**不会删除用户数据**。

### 便携版

便携版解压后直接运行 `CPA Quota.exe`，不注册卸载项，也不创建开始菜单快捷方式；删除解压目录只会移除程序文件。

### 两者共用用户数据

安装版和便携版不是隔离环境。同一 Windows 用户下，两者共用：

- `%APPDATA%\CPAQuota.connection.json`：CPA 服务连接偏好
- `%APPDATA%\CPAQuota.ui.json`：界面偏好
- `%APPDATA%\CPAQuota.vault`：密钥保管数据
- `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\`：聊天 SQLite 数据库与附件

因此，在两种形态之间切换不会复制或重置数据。备份、迁移、卸载或回滚前，必须从托盘菜单选择 `Quit CPA Quota` 完全退出；当托盘可用时，关闭主窗口只会隐藏窗口，不会结束进程。

## 3. 签名与自动更新

### 代码签名

`0.2.0` 默认**不签名**。仓库不保存证书、私钥、密码或签名令牌。

`mygo.config.ts` 中保留了注释掉的 `windows.signCommand` 接入点。需要签名时：

1. 在构建机器本地准备签名工具与凭据。
2. 将完整签名命令写入环境变量 `CPA_QUOTA_WINDOWS_SIGN_COMMAND`，命令中用 `%1` 表示待签名文件，例如：

   ```powershell
   $env:CPA_QUOTA_WINDOWS_SIGN_COMMAND = 'signtool sign /fd sha256 /tr http://timestamp.digicert.com /td sha256 /a %1'
   ```

3. 在 `mygo.config.ts` 中取消 `signCommand` 行的注释，再运行发布构建。

不要把实际证书路径、密码、Token 或硬件密钥 PIN 提交到仓库。

### 自动更新

当前发布形态**不启用自动更新**：`mygo.config.ts` 没有配置 `updates`，发布脚本也不会上传更新源或生成更新发布渠道。后续版本需要用户手动下载并安装新产物。

## 4. 安全回滚

`0.2.0` 首次启动会把聊天库从 schema v1 自动升级到 v2。升级前会在 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\` 生成形如以下名称的 v1 备份：

```text
chat.db.v1-backup-<UTC时间>.db
```

旧版 v1 会把 v2 数据库视为“未来版本”并拒绝打开，因此不能只回退程序而不处理数据库。推荐回滚步骤：

1. 从托盘菜单选择 `Quit CPA Quota`，确认没有残留的 `CPA Quota.exe` 进程。
2. 通过“设置 › 应用”卸载 `0.2.0`；卸载不会删除上述用户数据。
3. 恢复先前的 `7ad0887` 构建（使用已保留的旧产物，或从受控源码环境重新构建）。
4. 打开 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat`。
5. 将当前 `chat.db` 以及存在时的 `chat.db-wal`、`chat.db-shm`、`chat.db-journal` 移到目录外的安全位置。不要删除它们：其中包含升级到 v2 后新产生或修改的数据。
6. 把要回滚的 `chat.db.v1-backup-*.db` **复制**为同目录下的 `chat.db`。保留原备份文件，不要直接移动或覆盖它。
7. 启动旧版，确认聊天库可以打开。

注意：回滚到 v1 备份意味着升级到 v2 之后新产生或修改的聊天数据不会出现在旧版中；这些数据只保留在第 5 步移出的 v2 数据库文件中。完成回滚演练后，如需继续使用 `0.2.0`，应逆向恢复 v2 数据库，或在明确接受数据取舍后重新升级。

## 5. 当前不支持或明确延后的能力

以下内容不在 `0.2.0` 发布承诺内，不得在发布材料中写成已支持：

- **HTML 隔离渲染预览**：ADR-006 的隔离加载门禁未完全通过前不开放入口；当前没有 HTML 隔离预览能力。
- **iOS 导出器 PR**：不提交外部 iOS 客户端导出器 PR，也不做真实 iOS 样本对账。
- **QuotaMonitor v2**：不实现 WP-18 的 QuotaMonitor v2。
- **macOS / Android 宿主**：本发布只覆盖 Windows amd64。
- **小组件与远程推送**：任何平台的小组件、远程推送均不在本版本范围内。
- **自动更新与代码签名**：自动更新保持关闭；默认产物未签名，仅保留上述签名接入点。
