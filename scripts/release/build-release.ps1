[CmdletBinding()]
param(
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

function Add-PathIfPresent {
    param(
        [string]$Path,
        [string]$Label
    )
    if ([string]::IsNullOrWhiteSpace($Path)) {
        return
    }
    if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
        return
    }
    $resolved = [System.IO.Path]::GetFullPath($Path)
    $alreadyPresent = $false
    foreach ($item in @($env:PATH -split ';')) {
        if ([string]::Equals($item, $resolved, [System.StringComparison]::OrdinalIgnoreCase)) {
            $alreadyPresent = $true
            break
        }
    }
    if (-not $alreadyPresent) {
        $env:PATH = $resolved + ';' + $env:PATH
        Write-Output "[PATH] prepended $Label`: $resolved"
    }
}

if ([string]::IsNullOrWhiteSpace($Version)) {
    throw '-Version must not be empty.'
}
if ([string]::IsNullOrWhiteSpace($OutDir)) {
    throw '-OutDir must not be empty.'
}

$goBin = ''
try {
    $goEnvOutput = @(& go env GOPATH 2>$null)
    if ($LASTEXITCODE -eq 0 -and $goEnvOutput.Count -gt 0) {
        $goPath = ([string]$goEnvOutput[0]).Trim()
        if (-not [string]::IsNullOrWhiteSpace($goPath)) {
            $goBin = Join-Path $goPath 'bin'
        }
    }
}
catch {
    $goBin = ''
}
Add-PathIfPresent -Path $goBin -Label 'GOPATH bin'
Add-PathIfPresent -Path 'C:\Program Files (x86)\NSIS' -Label 'NSIS'
Add-PathIfPresent -Path 'C:\Program Files\NSIS' -Label 'NSIS'

$mygoCommand = Get-Command mygo -ErrorAction SilentlyContinue
if ($null -eq $mygoCommand) {
    throw 'mygo CLI was not found on PATH. Install or restore the mygo CLI matching go.mod, then rerun this script.'
}
$mygoPath = $mygoCommand.Source
if ([string]::IsNullOrWhiteSpace($mygoPath)) {
    throw "mygo CLI did not resolve to an executable path: $($mygoCommand.Name)"
}

$fetchPreviewScript = Join-Path $scriptDir 'fetch-webview2-loader.ps1'
if (-not (Test-Path -LiteralPath $fetchPreviewScript -PathType Leaf)) {
    throw "Preview asset fetch script is missing: $fetchPreviewScript"
}
Write-Output '[VERIFY] scripts/release/fetch-webview2-loader.ps1 -VerifyOnly'
& $fetchPreviewScript -VerifyOnly

$hadCgo = Test-Path 'Env:CGO_ENABLED'
$oldCgo = $env:CGO_ENABLED
$buildExitCode = 0
Push-Location $repoRoot
try {
    $env:CGO_ENABLED = '0'
    Write-Output '[BUILD] CGO_ENABLED=0 mygo build -platform windows/amd64'
    & $mygoPath build -platform windows/amd64
    $buildExitCode = $LASTEXITCODE
}
finally {
    if ($hadCgo) {
        $env:CGO_ENABLED = $oldCgo
    }
    else {
        Remove-Item -Path 'Env:CGO_ENABLED' -ErrorAction SilentlyContinue
    }
    Pop-Location
}
if ($buildExitCode -ne 0) {
    throw "mygo build failed with exit code $buildExitCode."
}

$targetDir = Join-Path (Join-Path $repoRoot 'build') 'windows-amd64'
$exePath = Join-Path $targetDir 'CPA Quota.exe'
$installerName = "cpa-quota-setup-$Version-amd64.exe"
$installerPath = Join-Path $targetDir $installerName
if (-not (Test-Path -LiteralPath $exePath -PathType Leaf)) {
    throw "Expected executable is missing after mygo build: $exePath"
}

$resourcePreviewDir = Join-Path $repoRoot 'resources\windows-amd64\preview'
$targetPreviewDir = Join-Path $targetDir 'preview'
$requiredPreviewFiles = @('WebView2Loader.dll', 'mermaid.min.js', 'MANIFEST.json')
foreach ($previewFileName in $requiredPreviewFiles) {
    $sourcePreviewPath = Join-Path $resourcePreviewDir $previewFileName
    $targetPreviewPath = Join-Path $targetPreviewDir $previewFileName
    if (-not (Test-Path -LiteralPath $sourcePreviewPath -PathType Leaf)) {
        throw "Required preview resource is missing: $sourcePreviewPath"
    }
    if (-not (Test-Path -LiteralPath $targetPreviewPath -PathType Leaf)) {
        throw "mygo build did not copy required preview asset: $targetPreviewPath"
    }
    $sourcePreviewHash = (Get-FileHash -LiteralPath $sourcePreviewPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $targetPreviewHash = (Get-FileHash -LiteralPath $targetPreviewPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($sourcePreviewHash -ne $targetPreviewHash) {
        throw "Copied preview asset hash mismatch for ${previewFileName}: source $sourcePreviewHash, target $targetPreviewHash"
    }
}
Write-Output '[OK] preview assets copied to build/windows-amd64/preview'

if (-not (Test-Path -LiteralPath $installerPath -PathType Leaf)) {
    throw "Expected installer is missing after mygo build: $installerPath"
}

$releaseDir = Resolve-RepoPath -Path $OutDir
[void](New-Item -ItemType Directory -Force -Path $releaseDir)
$releaseInstallerPath = Join-Path $releaseDir $installerName
Copy-Item -LiteralPath $installerPath -Destination $releaseInstallerPath -Force

$packageScript = Join-Path $scriptDir 'package-portable.ps1'
if (-not (Test-Path -LiteralPath $packageScript -PathType Leaf)) {
    throw "Portable packaging script is missing: $packageScript"
}
& $packageScript -ExePath $exePath -Version $Version -OutDir $releaseDir

$zipName = "CPA-Quota-$Version-portable-amd64.zip"
$zipPath = Join-Path $releaseDir $zipName
if (-not (Test-Path -LiteralPath $zipPath -PathType Leaf)) {
    throw "Expected portable package is missing: $zipPath"
}

$artifactPaths = @($releaseInstallerPath, $zipPath)
$sumLines = @()
foreach ($artifactPath in $artifactPaths) {
    $hash = (Get-FileHash -LiteralPath $artifactPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $sumLines += "$hash  $(Split-Path -Leaf $artifactPath)"
}
$sumsPath = Join-Path $releaseDir 'SHA256SUMS.txt'
Set-Content -LiteralPath $sumsPath -Value $sumLines -Encoding utf8

$verifiedCount = 0
foreach ($line in Get-Content -LiteralPath $sumsPath) {
    if ([string]::IsNullOrWhiteSpace($line)) {
        continue
    }
    if ($line -notmatch '^([0-9a-f]{64})  ([^\\/]+)$') {
        throw "SHA256SUMS.txt contains a malformed line: $line"
    }
    $expectedHash = $Matches[1]
    $artifactName = $Matches[2]
    $artifactPath = Join-Path $releaseDir $artifactName
    if (-not (Test-Path -LiteralPath $artifactPath -PathType Leaf)) {
        throw "SHA256SUMS.txt names a missing artifact: $artifactName"
    }
    $actualHash = (Get-FileHash -LiteralPath $artifactPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualHash -ne $expectedHash) {
        throw "SHA256 mismatch for ${artifactName}: expected $expectedHash, got $actualHash"
    }
    $verifiedCount++
}
if ($verifiedCount -ne $artifactPaths.Count) {
    throw "SHA256SUMS.txt verified $verifiedCount artifact(s), expected $($artifactPaths.Count)."
}

Write-Output "[OK] installer: $releaseInstallerPath"
Write-Output "[OK] portable: $zipPath"
Write-Output "[OK] hashes verified: $sumsPath"
