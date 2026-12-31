# CPA Quota 0.2.0 发布与打包说明

[English](en/RELEASE.md) | **简体中文** · [返回主页](../README.zh-CN.md)

本文面向 Windows `amd64` 发布产物，说明构建脚本、SHA-256 产物校验、安装版与便携版数据布局差异、代码签名接入、更新策略及数据库安全回滚步骤。

## 1. 发布产物构建与校验

在仓库根目录执行以下命令即可生成完整的 Windows `amd64` 发布包：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release\build-release.ps1
```

构建成功后，`build\release\` 目录将包含：

| 文件 | 说明 |
| --- | --- |
| `cpa-quota-setup-0.2.0-amd64.exe` | NSIS 每用户安装包（无需管理员权限） |
| `CPA-Quota-0.2.0-portable-amd64.zip` | 便携版压缩包，内含 `CPA Quota.exe`、预览沙箱资源与 `PORTABLE.md` |
| `SHA256SUMS.txt` | 上述发布产物的 SHA-256 校验和清单 |

`build-release.ps1` 会先校验预览沙箱运行时资源完整性，开启 `CGO_ENABLED=0` 编译桌面程序与安装包，并在生成 `SHA256SUMS.txt` 后自动用 `Get-FileHash` 逐行复核；脚本非零退出时切勿分发半成品。

### 手动校验命令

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

`cpa-quota-setup-0.2.0-amd64.exe` 为每用户（per-user）安装包，不请求管理员提权，默认安装路径为：

```text
%LOCALAPPDATA%\Programs\CPA Quota
```

安装版会自动创建开始菜单快捷方式，并在 Windows「设置 › 应用」中注册卸载项。执行卸载仅移除程序二进制与快捷方式，**不会删除本地聊天记录、遥测数据或凭据保险箱**。

### 便携版

便携版解压至任意普通目录后直接运行 `CPA Quota.exe` 即可，不写注册表卸载项，也不创建开始菜单快捷方式；删除解压目录仅移除程序文件本身。

### 两者共享同一用户数据目录

安装版与便携版并非隔离沙盒。在同一 Windows 系统用户下，两者共享以下私有配置与数据路径：

- `%APPDATA%\CPAQuota.ui.json`：界面主题与工作台布局偏好
- `%APPDATA%\CPAQuota.vault`：经 Windows DPAPI 加密保护的凭据保险箱（服务管理密钥、对话调用密钥与搜索密钥）
- `%APPDATA%\CPAQuota.connection.json`：旧版单节点连接偏好文件（首次启动幂等迁移至 `chat.db` `control_nodes` 后仅作兼容保留）
- `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\`：双 SQLite WAL 数据库（`chat.db` Schema v5 聊天与控制面库、`telemetry.db` 遥测与录制库）、附件与本机网关状态文件

因此在安装版与便携版之间切换无需重新导入数据。**在备份、迁移、卸载或执行数据库回滚前，请务必右键系统托盘图标并点击「退出 CPA Quota」彻底退出进程**：当系统托盘可用时，点击主窗口右上角关闭按钮仅释放 WebView2 界面并退入后台托盘驻留，不会终止后台进程。

## 3. 代码签名与自动更新策略

### 代码签名接入点

开源仓库默认构建产物**不包含代码签名**，仓库内绝不存储任何证书、私钥、密码或签名令牌。

`mygo.config.ts` 预留了 `windows.signCommand` 签名钩子注释。需要在自有发版机器上签名时：

1. 在本地受控发版环境中配置好 `signtool` 与硬件令牌 / 证书凭据。
2. 将签名命令写入本地环境变量 `CPA_QUOTA_WINDOWS_SIGN_COMMAND`（`mygo` 会将 `%1` 替换为待签名文件路径）：

   ```powershell
   $env:CPA_QUOTA_WINDOWS_SIGN_COMMAND = 'signtool sign /fd sha256 /tr http://timestamp.digicert.com /td sha256 /a %1'
   ```

3. 在本地取消 `mygo.config.ts` 中 `signCommand` 行的注释后执行 `build-release.ps1`。

请勿将包含真实证书路径、密码、Token 或硬件密钥 PIN 的改动提交进 Git 仓库。

### 自动更新状态

当前版本**未启用联网自动更新**：`mygo.config.ts` 未配置远程 `updates` 源，应用不会在后台静默检查或下载外部二进制，升级版本由用户手动下载安装包或便携包覆盖。

## 4. 数据库升级备份与安全回滚

应用在首次从早期 schema（如 v1）升级聊天数据库时，会在升级事务前于 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\` 自动生成带 UTC 时间戳的备份文件（例如 `chat.db.v1-backup-<UTC时间>.db`）。

由于旧版本程序会将高版本 schema 识别为不兼容的未来版本并拒绝打开，回滚旧版程序时需同步恢复对应备份库：

1. 右键系统托盘图标并点击「退出 CPA Quota」，在任务管理器中确认无正在运行的 `CPA Quota.exe` 进程。
2. 若使用安装版，通过「设置 › 应用」卸载新版本（用户数据会保留）。
3. 准备目标旧版本可执行文件。
4. 打开 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat`。
5. 将当前 `chat.db`（以及若存在的 `chat.db-wal`、`chat.db-shm`、`chat.db-journal`）整体**移动**到目录外的安全备份位置切勿直接删除——其中包含升级后新建或修改的对话与配置。
6. 将对应的 `chat.db.v1-backup-*.db` **复制**一份并重命名为同目录下的 `chat.db`（保留原始 `.v1-backup-*.db` 文件不动，以便随时重复演练或逆向恢复）。
7. 启动旧版程序，确认历史会话正常加载。

注意：回退至升级前备份库后，升级期间新产生的会话只会保留在第 5 步移出的高版本数据库文件中；若后续重新升级回新版，可将第 5 步保存的数据库文件移回恢复。

## 5. 发布范围与平台边界声明

遵循诚实披露原则，以下边界在当前 `0.2.0` 发布说明中予以明确：

- **断网预览沙箱平台门禁**：独立子进程 HTML / SVG / Mermaid 离线预览沙箱（`--cpa-preview-helper`）已在 `windows/amd64` 物理真机与 `linux/amd64` 内核通过逃逸矩阵验证并启用；在尚未完成真机逃逸矩阵验收的平台（如 `windows/arm64`）上，程序会通过 `Supported() == false` 自动隐藏实时渲染入口并安全降级为源码查看。
- **跨平台物理真机验收范围**：`scripts\release\build-release.ps1` 仅面向已在物理真机完整验收的 Windows `amd64` 生成安装包与便携包；`darwin/*`、`windows/arm64` 与 `linux/arm64` 虽已通过 `CGO_ENABLED=0` 交叉编译与静态依赖门禁，但在完成对应硬件真机验收前不发布预编译安装包。
- **移动端小组件、远程推送与静默更新**：桌面端不包含桌面小组件与远程推送服务；联网自动更新保持关闭，默认构建产物未附带第三方商业代码签名。
