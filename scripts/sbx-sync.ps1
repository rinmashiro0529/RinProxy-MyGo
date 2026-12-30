[CmdletBinding()]
param(
    [string]$SandboxName = 'cpa-dev-sandbox',
    [string]$RemoteDir = '/home/agent/workspace',
    [Parameter(Mandatory = $true)]
    [ValidateSet('push', 'pull-build', 'pull-bindings')]
    [string]$Action
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = Split-Path -Parent $scriptDir

if ([string]::IsNullOrWhiteSpace($SandboxName)) {
    throw 'SandboxName cannot be empty.'
}
if ([string]::IsNullOrWhiteSpace($RemoteDir)) {
    throw 'RemoteDir cannot be empty.'
}
if ($RemoteDir -eq '/' -or $RemoteDir -notmatch '^/[A-Za-z0-9._/-]+$' -or $RemoteDir -match '(^|/)\.\.(/|$)') {
    throw "RemoteDir '$RemoteDir' is not a safe absolute POSIX directory path."
}

$sbxCommand = Get-Command sbx -ErrorAction SilentlyContinue
if ($null -ne $sbxCommand) {
    $script:SbxPath = $sbxCommand.Source
}
else {
    $script:SbxPath = Join-Path $env:LOCALAPPDATA 'DockerSandboxes\bin\sbx.exe'
}
if (-not (Test-Path -LiteralPath $script:SbxPath -PathType Leaf)) {
    throw "sbx CLI was not found on PATH or at '$($script:SbxPath)'."
}

function Invoke-SbxCommand {
    param([string[]]$SbxArguments)

    $prevSslCertFile = $env:SSL_CERT_FILE
    $env:SSL_CERT_FILE = ''
    try {
        & $script:SbxPath @SbxArguments
        if ($LASTEXITCODE -ne 0) {
            throw "sbx command failed with exit code ${LASTEXITCODE}: sbx $($SbxArguments -join ' ')"
        }
    }
    finally {
        $env:SSL_CERT_FILE = $prevSslCertFile
    }
}

function Join-RemotePath {
    param(
        [string]$Base,
        [string]$Child
    )
    return $Base.TrimEnd('/') + '/' + $Child
}

function Get-TarPath {
    $tarCommand = Get-Command tar.exe -ErrorAction SilentlyContinue
    if ($null -eq $tarCommand) {
        $tarCommand = Get-Command tar -ErrorAction SilentlyContinue
    }
    if ($null -eq $tarCommand) {
        throw 'tar was not found on PATH; Windows 10+ bsdtar or compatible tar is required.'
    }
    return $tarCommand.Source
}

function New-WorkspaceArchive {
    param([string]$ArchivePath)

    $tarPath = Get-TarPath
    $tarArguments = @(
        '-czf', $ArchivePath,
        '-C', $repoRoot,
        '--exclude=./.git',
        '--exclude=./.git/*',
        '--exclude=node_modules',
        '--exclude=node_modules/*',
        '--exclude=*/node_modules',
        '--exclude=*/node_modules/*',
        '--exclude=./frontend/dist',
        '--exclude=./frontend/dist/*',
        '--exclude=./build',
        '--exclude=./build/*',
        '--exclude=.env*',
        '--exclude=*.pfx',
        '--exclude=*.key',
        '--exclude=*.db*',
        '--exclude=.cache',
        '--exclude=.cache/*',
        '--exclude=*/.cache',
        '--exclude=*/.cache/*',
        '--exclude=.pnpm-store',
        '--exclude=.pnpm-store/*',
        '--exclude=*/.pnpm-store',
        '--exclude=*/.pnpm-store/*',
        '--exclude=.turbo',
        '--exclude=.turbo/*',
        '--exclude=*/.turbo',
        '--exclude=*/.turbo/*',
        '--exclude=./.claude',
        '--exclude=./.claude/*',
        '--exclude=*/.claude',
        '--exclude=*/.claude/*',
        '--exclude=./.agents',
        '--exclude=./.agents/*',
        '--exclude=./.gemini',
        '--exclude=./.gemini/*',
        '--exclude=.npmrc',
        '--exclude=*/.npmrc',
        '--exclude=*.vault',
        '--exclude=*.log',
        '--exclude=*.dmp',
        '.'
    )

    & $tarPath @tarArguments
    if ($LASTEXITCODE -ne 0) {
        throw "tar archive creation failed with exit code $LASTEXITCODE."
    }
    if (-not (Test-Path -LiteralPath $ArchivePath -PathType Leaf) -or ((Get-Item -LiteralPath $ArchivePath).Length -le 0)) {
        throw "tar archive was not created or is empty: $ArchivePath"
    }
}

function Push-Workspace {
    $tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('cpa-mygo-sync-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tempRoot | Out-Null
    try {
        $archivePath = Join-Path $tempRoot 'workspace.tar.gz'
        Write-Output "[INFO] creating workspace archive from $repoRoot"
        New-WorkspaceArchive -ArchivePath $archivePath

        $remoteArchive = '/tmp/cpa-mygo-sync-' + [Guid]::NewGuid().ToString('N') + '.tar.gz'
        $remoteArchiveRef = "${SandboxName}:$remoteArchive"
        Write-Output "[INFO] uploading archive to $remoteArchiveRef"
        Invoke-SbxCommand @('--cloud', 'cp', $archivePath, $remoteArchiveRef)

        $remoteScript = 'mkdir -p __REMOTE_DIR__ && find __REMOTE_DIR__ -mindepth 1 -maxdepth 1 ! -name frontend -exec rm -rf {} + && if [ -d __REMOTE_DIR__/frontend ]; then find __REMOTE_DIR__/frontend -mindepth 1 -maxdepth 1 ! -name node_modules -exec rm -rf {} +; fi && tar -xzf __REMOTE_ARCHIVE__ -C __REMOTE_DIR__; rc=$?; rm -f __REMOTE_ARCHIVE__; exit $rc'
        $remoteScript = $remoteScript.Replace('__REMOTE_DIR__', $RemoteDir).Replace('__REMOTE_ARCHIVE__', $remoteArchive)
        Write-Output "[INFO] extracting archive in sandbox '$SandboxName' at $RemoteDir"
        Invoke-SbxCommand @('--cloud', 'exec', $SandboxName, 'sh', '-lc', $remoteScript)
        Write-Output '[OK] push completed; sandbox-side node_modules and cache directories were not included in the archive.'
    }
    finally {
        if (Test-Path -LiteralPath $tempRoot) {
            Remove-Item -LiteralPath $tempRoot -Recurse -Force
        }
    }
}

function Pull-RemoteDirectory {
    param(
        [string]$RemotePath,
        [string]$LocalParent,
        [string]$Description
    )

    New-Item -ItemType Directory -Force -Path $LocalParent | Out-Null
    $remoteRef = "${SandboxName}:$RemotePath"
    Write-Output "[INFO] pulling $Description from $remoteRef to $LocalParent"
    Invoke-SbxCommand @('--cloud', 'cp', $remoteRef, $LocalParent)
    Write-Output "[OK] $Description pull completed. sbx cp overlays files and does not delete local files absent in the sandbox."
}

switch ($Action) {
    'push' {
        Push-Workspace
    }
    'pull-bindings' {
        $remoteFile = Join-RemotePath -Base $RemoteDir -Child 'frontend/src/bindings/system.ts'
        $localBindingsDir = Join-Path (Join-Path (Join-Path $repoRoot 'frontend') 'src') 'bindings'
        New-Item -ItemType Directory -Force -Path $localBindingsDir | Out-Null
        $localFile = Join-Path $localBindingsDir 'system.ts'
        Write-Output "[INFO] pulling frontend bindings from ${SandboxName}:$remoteFile to $localFile"
        Invoke-SbxCommand @('--cloud', 'cp', "${SandboxName}:$remoteFile", $localFile)
        Write-Output "[OK] frontend bindings pull completed: $localFile"
    }
    'pull-build' {
        $remotePath = Join-RemotePath -Base $RemoteDir -Child 'build'
        Pull-RemoteDirectory -RemotePath $remotePath -LocalParent $repoRoot -Description 'build output'
    }
}

exit 0
