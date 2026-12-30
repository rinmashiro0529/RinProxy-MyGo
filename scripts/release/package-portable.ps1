[CmdletBinding()]
param(
    [string]$ExePath = 'build\windows-amd64\CPA Quota.exe',
    [string]$Version = '0.2.0',
    [string]$OutDir = 'build\release'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptDir '..\..'))

function Resolve-RepoPath {
    param([string]$Path)
    if ([System.IO.Path]::IsPathRooted($Path)) {
        return [System.IO.Path]::GetFullPath($Path)
    }
    return [System.IO.Path]::GetFullPath((Join-Path $repoRoot $Path))
}

if ([string]::IsNullOrWhiteSpace($ExePath)) {
    throw '-ExePath must not be empty.'
}
if ([string]::IsNullOrWhiteSpace($Version)) {
    throw '-Version must not be empty.'
}
if ([string]::IsNullOrWhiteSpace($OutDir)) {
    throw '-OutDir must not be empty.'
}

$exeFullPath = Resolve-RepoPath -Path $ExePath
if (-not (Test-Path -LiteralPath $exeFullPath -PathType Leaf)) {
    throw "Executable not found: $exeFullPath"
}

$exeDir = Split-Path -Parent $exeFullPath
$exePreviewDir = Join-Path $exeDir 'preview'
$requiredPreviewFiles = @('WebView2Loader.dll', 'mermaid.min.js', 'MANIFEST.json')
foreach ($previewFileName in $requiredPreviewFiles) {
    $previewFilePath = Join-Path $exePreviewDir $previewFileName
    if (-not (Test-Path -LiteralPath $previewFilePath -PathType Leaf)) {
        throw "Required preview asset is missing next to the executable: $previewFilePath"
    }
}

$outFullPath = Resolve-RepoPath -Path $OutDir
[void](New-Item -ItemType Directory -Force -Path $outFullPath)

$zipName = "CPA-Quota-$Version-portable-amd64.zip"
$zipPath = Join-Path $outFullPath $zipName
$stageDir = Join-Path $outFullPath ('.portable-stage-' + [guid]::NewGuid().ToString('N'))
[void](New-Item -ItemType Directory -Force -Path $stageDir)

try {
    $stagedExePath = Join-Path $stageDir 'CPA Quota.exe'
    Copy-Item -LiteralPath $exeFullPath -Destination $stagedExePath -Force

    $stagedPreviewDir = Join-Path $stageDir 'preview'
    [void](New-Item -ItemType Directory -Force -Path $stagedPreviewDir)
    foreach ($previewFileName in $requiredPreviewFiles) {
        Copy-Item -LiteralPath (Join-Path $exePreviewDir $previewFileName) -Destination (Join-Path $stagedPreviewDir $previewFileName) -Force
    }

    $portableText = @'
# CPA Quota 便携版（Windows amd64）

## 使用方式

1. 将本 zip 解压到一个独立目录。
2. 运行目录中的 `CPA Quota.exe`。

便携版不写入“设置 › 应用”卸载项，也不创建开始菜单快捷方式；删除解压目录即可移除程序文件。

## 隔离预览资源

请保留与 `CPA Quota.exe` 同目录的 `preview/` 子目录。其中的 `WebView2Loader.dll`、`mermaid.min.js` 与 `MANIFEST.json` 用于启用 HTML / SVG / Mermaid 隔离预览；删除该目录后预览能力会不可用。

## 与安装版共用数据目录

便携版和 NSIS 安装版共用同一个 Windows 用户下的数据目录，二者不是彼此隔离的环境：

- `%APPDATA%\CPAQuota.connection.json`：CPA 服务连接偏好
- `%APPDATA%\CPAQuota.ui.json`：界面偏好
- `%APPDATA%\CPAQuota.vault`：密钥保管数据
- `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\`：聊天 SQLite 数据库与附件

因此，仅复制便携版程序目录不会带走聊天记录、连接配置或密钥。备份、迁移、卸载或回滚前，必须先按下一节完全退出应用。

## 常驻托盘与完全退出

当系统托盘可用时，关闭主窗口只会隐藏窗口，CPA Quota 会继续常驻托盘。真正退出请右键托盘图标并选择 `Quit CPA Quota`。如果当前系统没有可用托盘，关闭窗口会按普通桌面应用方式退出。

升级、卸载、备份或回滚前必须先从托盘完全退出，确保聊天数据库的 WAL 文件已经归并且没有进程占用。

## 回滚到旧版

`0.2.0` 首次启动会把聊天库从 schema v1 自动升级到 v2，并在 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\` 保留形如 `chat.db.v1-backup-<UTC时间>.db` 的 v1 备份。旧版 v1 会把 v2 数据库视为未来版本并拒绝打开。安全回滚步骤：

1. 从托盘完全退出所有 CPA Quota 实例。
2. 卸载或移除 `0.2.0`，恢复先前的 `7ad0887` 构建。
3. 打开 `%LOCALAPPDATA%\CPAQuotaMyGo\Chat`。
4. 将当前 `chat.db`、以及存在时的 `chat.db-wal`、`chat.db-shm`、`chat.db-journal` 移到目录外的安全位置；不要删除它们，其中保存着升级到 v2 后新产生的数据。
5. 将需要回滚的 `chat.db.v1-backup-*.db` 复制为同目录下的 `chat.db`；保留原备份文件，不要直接移动或覆盖它。
6. 启动旧版确认聊天库可以打开。

注意：升级到 v2 之后新产生或修改的聊天数据不会出现在 v1 备份中；回滚前请确认已经接受这一点。
'@
    $portablePath = Join-Path $stageDir 'PORTABLE.md'
    Set-Content -LiteralPath $portablePath -Value $portableText -Encoding utf8

    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zipEntries = @(
        [pscustomobject]@{ SourcePath = $stagedExePath; EntryName = 'CPA Quota.exe' },
        [pscustomobject]@{ SourcePath = $portablePath; EntryName = 'PORTABLE.md' },
        [pscustomobject]@{ SourcePath = Join-Path $stagedPreviewDir 'MANIFEST.json'; EntryName = 'preview/MANIFEST.json' },
        [pscustomobject]@{ SourcePath = Join-Path $stagedPreviewDir 'WebView2Loader.dll'; EntryName = 'preview/WebView2Loader.dll' },
        [pscustomobject]@{ SourcePath = Join-Path $stagedPreviewDir 'mermaid.min.js'; EntryName = 'preview/mermaid.min.js' }
    )

    $zipFileStream = $null
    $zipArchive = $null
    try {
        $zipFileStream = [System.IO.File]::Open($zipPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
        $zipArchive = New-Object System.IO.Compression.ZipArchive($zipFileStream, [System.IO.Compression.ZipArchiveMode]::Create)
        foreach ($zipEntry in $zipEntries) {
            [void][System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zipArchive, $zipEntry.SourcePath, $zipEntry.EntryName, [System.IO.Compression.CompressionLevel]::Optimal)
        }
    }
    finally {
        if ($null -ne $zipArchive) {
            $zipArchive.Dispose()
        }
        if ($null -ne $zipFileStream) {
            $zipFileStream.Dispose()
        }
    }
}
finally {
    if (Test-Path -LiteralPath $stageDir) {
        Remove-Item -LiteralPath $stageDir -Recurse -Force
    }
}

if (-not (Test-Path -LiteralPath $zipPath -PathType Leaf)) {
    throw "Portable package was not created: $zipPath"
}

Add-Type -AssemblyName System.IO.Compression.FileSystem
$archive = [System.IO.Compression.ZipFile]::OpenRead($zipPath)
try {
    $entryNames = @($archive.Entries | ForEach-Object { $_.FullName })
}
finally {
    $archive.Dispose()
}
$expectedNames = @(
    'CPA Quota.exe',
    'PORTABLE.md',
    'preview/MANIFEST.json',
    'preview/WebView2Loader.dll',
    'preview/mermaid.min.js'
)
$entriesMatch = ($entryNames.Count -eq $expectedNames.Count)
if ($entriesMatch) {
    for ($index = 0; $index -lt $expectedNames.Count; $index++) {
        if ($entryNames[$index] -cne $expectedNames[$index]) {
            $entriesMatch = $false
            break
        }
    }
}
if (-not $entriesMatch) {
    throw "Portable package entries mismatch: expected '$($expectedNames -join ', ')', got '$($entryNames -join ', ')'"
}

$zipItem = Get-Item -LiteralPath $zipPath
Write-Output "[OK] portable package: $($zipItem.FullName) ($($zipItem.Length) bytes)"
