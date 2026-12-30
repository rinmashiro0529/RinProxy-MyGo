[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$expectedRepository = 'cpa-quota-baseline/ios-reference'
$expectedCommit = '33691651160feefb4df4cd1cd00ac1f507b7f2ee'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = Split-Path -Parent $scriptDir
$fixtureDir = Join-Path (Join-Path (Join-Path $repoRoot 'testdata') 'contracts') 'v1'
$manifestPath = Join-Path $fixtureDir 'MANIFEST.json'

$errors = New-Object System.Collections.Generic.List[string]

function Add-Error {
    param([string]$Message)
    $script:errors.Add($Message)
    Write-Output "[FAIL] $Message"
}

if (-not (Test-Path -LiteralPath $fixtureDir -PathType Container)) {
    Add-Error "fixture directory is missing: $fixtureDir"
    exit 1
}
if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    Add-Error "manifest is missing: $manifestPath"
    exit 1
}

try {
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
}
catch {
    Add-Error "manifest is not valid JSON: $($_.Exception.Message)"
    exit 1
}

if ($manifest.source_repository -ne $expectedRepository) {
    Add-Error "manifest source_repository mismatch: expected '$expectedRepository', got '$($manifest.source_repository)'"
}
if ($manifest.source_commit_sha -ne $expectedCommit) {
    Add-Error "manifest source_commit_sha mismatch: expected '$expectedCommit', got '$($manifest.source_commit_sha)'"
}

$entries = @()
if ($null -ne $manifest.fixtures) {
    $entries = @($manifest.fixtures)
}
if ($entries.Count -ne 5) {
    Add-Error "manifest must contain exactly 5 fixtures, got $($entries.Count)"
}

$expected = @{}
foreach ($entry in $entries) {
    $name = [string]$entry.name
    if ([string]::IsNullOrWhiteSpace($name)) {
        Add-Error 'manifest contains a fixture with an empty name'
        continue
    }
    if ($name.Contains('/') -or $name.Contains('\') -or $name -ne [System.IO.Path]::GetFileName($name)) {
        Add-Error "fixture name is not a plain file name: '$name'"
        continue
    }
    if ($expected.ContainsKey($name)) {
        Add-Error "manifest contains duplicate fixture name: '$name'"
        continue
    }

    $sizeText = [string]$entry.size_bytes
    $size = 0L
    if (-not [int64]::TryParse($sizeText, [ref]$size) -or $size -lt 0) {
        Add-Error "fixture '$name' has invalid size_bytes: '$sizeText'"
        continue
    }

    $sha256 = [string]$entry.sha256
    if ($sha256 -notmatch '^[0-9a-f]{64}$') {
        Add-Error "fixture '$name' has invalid lowercase sha256: '$sha256'"
        continue
    }
    if ([string]::IsNullOrWhiteSpace([string]$entry.source_path)) {
        Add-Error "fixture '$name' has an empty source_path"
        continue
    }

    $expected[$name] = [pscustomobject]@{
        Size = $size
        Sha256 = $sha256
    }
}

foreach ($item in Get-ChildItem -LiteralPath $fixtureDir -Force) {
    if ($item.Name -eq 'MANIFEST.json') {
        continue
    }
    if (-not $expected.ContainsKey($item.Name)) {
        $kind = if ($item.PSIsContainer) { 'directory' } else { 'file' }
        Add-Error "unexpected extra $kind in fixture directory: $($item.Name)"
    }
}

foreach ($name in ($expected.Keys | Sort-Object)) {
    $path = Join-Path $fixtureDir $name
    $expectedItem = $expected[$name]
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        Add-Error "fixture is missing or is not a regular file: $name"
        continue
    }

    $file = Get-Item -LiteralPath $path
    $sizeMatches = ($file.Length -eq $expectedItem.Size)
    if (-not $sizeMatches) {
        Add-Error "fixture '$name' size mismatch: expected $($expectedItem.Size) bytes, got $($file.Length) bytes"
    }

    $actualHash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
    $hashMatches = ($actualHash -eq $expectedItem.Sha256)
    if (-not $hashMatches) {
        Add-Error "fixture '$name' sha256 mismatch: expected $($expectedItem.Sha256), got $actualHash"
    }

    if ($sizeMatches -and $hashMatches) {
        Write-Output "[OK] $name size=$($file.Length) sha256=$actualHash"
    }
}

if ($errors.Count -gt 0) {
    Write-Output "[FAIL] contract fixture verification failed with $($errors.Count) error(s)"
    exit 1
}

Write-Output "[OK] all $($expected.Count) contract fixtures match MANIFEST.json"
exit 0
