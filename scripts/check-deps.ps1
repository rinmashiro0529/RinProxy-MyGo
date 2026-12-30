[CmdletBinding()]
param(
    [switch]$AllTargets,
    [switch]$Strict,
    [string[]]$Targets
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = Split-Path -Parent $scriptDir
$goModPath = Join-Path $repoRoot 'go.mod'
$corePath = Join-Path (Join-Path $repoRoot 'internal') 'core'

$violations = New-Object System.Collections.Generic.List[string]
$violationKeys = @{}
$targetErrors = New-Object System.Collections.Generic.List[string]
$targetErrorKeys = @{}

function Add-Violation {
    param(
        [string]$Target,
        [string]$Key,
        [string]$Message
    )
    $compoundKey = "$Target|$Key"
    if (-not $script:violationKeys.ContainsKey($compoundKey)) {
        $script:violationKeys[$compoundKey] = $true
        $script:violations.Add("[$Target] $Message")
    }
}

function Add-TargetError {
    param(
        [string]$Target,
        [string]$Message
    )
    $compoundKey = "$Target|$Message"
    if (-not $script:targetErrorKeys.ContainsKey($compoundKey)) {
        $script:targetErrorKeys[$compoundKey] = $true
        $script:targetErrors.Add("[$Target] $Message")
    }
}

function Split-TargetValues {
    param([string[]]$Values)

    $result = New-Object System.Collections.Generic.List[string]
    $seen = @{}
    foreach ($value in $Values) {
        if ($null -eq $value) {
            continue
        }
        foreach ($part in ([string]$value -split '[,;\s]+')) {
            if (-not [string]::IsNullOrWhiteSpace($part) -and -not $seen.ContainsKey($part)) {
                $seen[$part] = $true
                $result.Add($part)
            }
        }
    }
    return $result.ToArray()
}

function Invoke-NativeProcess {
    param(
        [string]$FileName,
        [string]$Arguments,
        [string]$WorkingDirectory,
        [hashtable]$Environment
    )

    $startInfo = New-Object System.Diagnostics.ProcessStartInfo
    $startInfo.FileName = $FileName
    $startInfo.Arguments = $Arguments
    $startInfo.WorkingDirectory = $WorkingDirectory
    $startInfo.UseShellExecute = $false
    $startInfo.RedirectStandardOutput = $true
    $startInfo.RedirectStandardError = $true
    $startInfo.CreateNoWindow = $true

    if ($null -ne $Environment) {
        foreach ($key in $Environment.Keys) {
            if ($null -ne $Environment[$key]) {
                $startInfo.EnvironmentVariables[$key] = [string]$Environment[$key]
            }
        }
    }

    $process = New-Object System.Diagnostics.Process
    $process.StartInfo = $startInfo
    try {
        if (-not $process.Start()) {
            throw "failed to start process: $FileName"
        }
        $stdoutTask = $process.StandardOutput.ReadToEndAsync()
        $stderrTask = $process.StandardError.ReadToEndAsync()
        $process.WaitForExit()

        return [pscustomobject]@{
            ExitCode = $process.ExitCode
            Stdout = $stdoutTask.Result
            Stderr = $stderrTask.Result
        }
    }
    finally {
        $process.Dispose()
    }
}

function Split-JsonDocuments {
    param([string]$Text)

    $documents = New-Object System.Collections.Generic.List[string]
    $depth = 0
    $start = -1
    $inString = $false
    $escaped = $false

    for ($i = 0; $i -lt $Text.Length; $i++) {
        $ch = $Text[$i]
        if ($inString) {
            if ($escaped) {
                $escaped = $false
            }
            elseif ($ch -eq [char]92) {
                $escaped = $true
            }
            elseif ($ch -eq [char]34) {
                $inString = $false
            }
            continue
        }

        if ($ch -eq [char]34) {
            $inString = $true
            continue
        }
        if ($ch -eq [char]123) {
            if ($depth -eq 0) {
                $start = $i
            }
            $depth++
            continue
        }
        if ($ch -eq [char]125) {
            if ($depth -gt 0) {
                $depth--
            }
            if ($depth -eq 0 -and $start -ge 0) {
                $documents.Add($Text.Substring($start, $i - $start + 1))
                $start = -1
            }
        }
    }

    if ($inString -or $depth -ne 0) {
        throw 'unterminated JSON document stream'
    }
    return $documents.ToArray()
}

function Get-PackageProperty {
    param(
        $Package,
        [string]$Name
    )
    $property = $Package.PSObject.Properties[$Name]
    if ($null -eq $property) {
        return $null
    }
    return $property.Value
}

function Get-StringArray {
    param($Value)

    if ($null -eq $Value) {
        return @()
    }
    return @($Value | ForEach-Object { [string]$_ })
}

function Get-PackageDependencies {
    param($Package)

    $result = New-Object System.Collections.Generic.List[string]
    $seen = @{}
    foreach ($field in @('Imports', 'TestImports')) {
        foreach ($dependency in (Get-StringArray (Get-PackageProperty $Package $field))) {
            if (-not [string]::IsNullOrWhiteSpace($dependency) -and -not $seen.ContainsKey($dependency)) {
                $seen[$dependency] = $true
                $result.Add($dependency)
            }
        }
    }
    return $result.ToArray()
}

function Test-ForbiddenCoreImport {
    param([string]$ImportPath)

    if ($ImportPath -eq 'github.com/egoist/mygo' -or $ImportPath.StartsWith('github.com/egoist/mygo/')) {
        return 'MyGo host framework must not be imported by Core'
    }
    if ($ImportPath -match '(^|/)cmd(/|$)') {
        return 'cmd composition-root packages must not be imported by Core'
    }
    if ($ImportPath -match '(^|/)internal/bridge(/|$)') {
        return 'internal/bridge must not be imported by Core'
    }
    if ($ImportPath -match '(^|/)internal/platform(/|$)') {
        return 'internal/platform must not be imported by Core'
    }
    if ($ImportPath -eq 'golang.org/x/sys' -or $ImportPath.StartsWith('golang.org/x/sys/')) {
        return 'golang.org/x/sys is reserved for platform adapters'
    }
    if ($ImportPath -match '(^|/)hosts(/|$)') {
        return 'OS-private host modules must not be imported by Core'
    }
    if ($ImportPath -match '(^|/)third_party(/|$)') {
        return 'third_party host patch modules must not be imported by Core'
    }
    return $null
}

function Test-DomainIoImport {
    param([string]$ImportPath)

    if ($ImportPath -eq 'net' -or $ImportPath -match '^net/(http|rpc|smtp)(/|$)') {
        return 'network implementation package'
    }
    if ($ImportPath -eq 'database/sql' -or $ImportPath.StartsWith('database/sql/')) {
        return 'database implementation package'
    }
    if ($ImportPath -eq 'modernc.org/sqlite' -or $ImportPath.StartsWith('modernc.org/sqlite/')) {
        return 'SQLite implementation package'
    }
    if ($ImportPath -eq 'os' -or $ImportPath.StartsWith('os/')) {
        return 'operating-system I/O package'
    }
    if ($ImportPath -eq 'io' -or $ImportPath.StartsWith('io/')) {
        return 'I/O package'
    }
    if ($ImportPath -eq 'bufio') {
        return 'buffered I/O package'
    }
    return $null
}

function Find-ForbiddenReachable {
    param(
        [hashtable]$PackageMap,
        [string[]]$Roots,
        [ValidateSet('Core', 'Domain')][string]$Mode
    )

    $found = New-Object System.Collections.Generic.List[object]
    $foundKeys = @{}
    $visited = @{}
    $parent = @{}
    $queue = New-Object System.Collections.Generic.Queue[string]

    foreach ($root in $Roots) {
        if (-not [string]::IsNullOrWhiteSpace($root) -and -not $visited.ContainsKey($root)) {
            $visited[$root] = $true
            $queue.Enqueue($root)
        }
    }

    while ($queue.Count -gt 0) {
        $current = $queue.Dequeue()
        if (-not $PackageMap.ContainsKey($current)) {
            continue
        }
        $package = $PackageMap[$current]
        foreach ($dependency in (Get-PackageDependencies $package)) {
            if (-not $visited.ContainsKey($dependency)) {
                $visited[$dependency] = $true
                $parent[$dependency] = $current
                if ($PackageMap.ContainsKey($dependency)) {
                    $queue.Enqueue($dependency)
                }
            }

            if ($Mode -eq 'Core') {
                $reason = Test-ForbiddenCoreImport $dependency
            }
            else {
                $reason = Test-DomainIoImport $dependency
            }
            if ($null -eq $reason -or $foundKeys.ContainsKey($dependency)) {
                continue
            }

            $chainList = New-Object System.Collections.Generic.List[string]
            $cursor = $dependency
            $chainList.Insert(0, $cursor)
            $guard = 0
            while ($parent.ContainsKey($cursor) -and $guard -lt 200) {
                $cursor = $parent[$cursor]
                $chainList.Insert(0, $cursor)
                $guard++
            }

            $foundKeys[$dependency] = $true
            $found.Add([pscustomobject]@{
                Dependency = $dependency
                Reason = $reason
                Chain = ($chainList.ToArray() -join ' -> ')
            })
        }
    }

    return $found.ToArray()
}

if (-not (Test-Path -LiteralPath $goModPath -PathType Leaf) -or -not (Test-Path -LiteralPath $corePath -PathType Container)) {
    Write-Output '[SKIP] go.mod or internal/core does not exist yet; dependency gate is not applicable.'
    if ($Strict) {
        Write-Output '[FAIL] strict mode requires go.mod and internal/core to exist.'
        exit 2
    }
    exit 0
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Output '[ERROR] Go toolchain was not found on PATH; cannot run go list.'
    exit 2
}

$targetList = @()
if ($AllTargets) {
    $targetList = @('windows/amd64', 'darwin/arm64', 'linux/amd64')
}
elseif ($null -ne $Targets -and $Targets.Count -gt 0) {
    $targetList = @(Split-TargetValues $Targets)
}
elseif (-not [string]::IsNullOrWhiteSpace($env:CHECK_DEPS_TARGETS)) {
    $targetList = @(Split-TargetValues @($env:CHECK_DEPS_TARGETS))
}
elseif (-not [string]::IsNullOrWhiteSpace($env:GOOS) -and -not [string]::IsNullOrWhiteSpace($env:GOARCH)) {
    $targetList = @("$($env:GOOS)/$($env:GOARCH)")
}
else {
    try {
        $goEnv = Invoke-NativeProcess -FileName 'go' -Arguments 'env GOOS GOARCH' -WorkingDirectory $repoRoot -Environment @{}
    }
    catch {
        Write-Output "[ERROR] failed to run 'go env GOOS GOARCH': $($_.Exception.Message)"
        exit 2
    }
    if ($goEnv.ExitCode -ne 0) {
        Write-Output "[ERROR] 'go env GOOS GOARCH' exited $($goEnv.ExitCode): $($goEnv.Stderr.Trim())"
        exit 2
    }
    $goEnvLines = @($goEnv.Stdout -split "`r?`n" | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($goEnvLines.Count -lt 2) {
        Write-Output "[ERROR] unable to determine current GOOS/GOARCH from go env output: $($goEnv.Stdout.Trim())"
        exit 2
    }
    $targetList = @("$($goEnvLines[0].Trim())/$($goEnvLines[1].Trim())")
}

if ($targetList.Count -eq 0) {
    Write-Output '[ERROR] no GOOS/GOARCH target was selected.'
    exit 2
}
foreach ($target in $targetList) {
    if ($target -notmatch '^[^/\s]+/[^/\s]+$') {
        Write-Output "[ERROR] invalid GOOS/GOARCH target '$target'; expected form 'goos/goarch'."
        exit 2
    }
}

try {
    $moduleResult = Invoke-NativeProcess -FileName 'go' -Arguments 'list -m' -WorkingDirectory $repoRoot -Environment @{}
}
catch {
    Write-Output "[ERROR] failed to run 'go list -m': $($_.Exception.Message)"
    exit 2
}
if ($moduleResult.ExitCode -ne 0) {
    Write-Output "[ERROR] 'go list -m' exited $($moduleResult.ExitCode): $($moduleResult.Stderr.Trim())"
    exit 2
}
$modulePath = ([string](@($moduleResult.Stdout -split "`r?`n")[0])).Trim()
if ([string]::IsNullOrWhiteSpace($modulePath)) {
    Write-Output "[ERROR] unable to determine Go module path from 'go list -m'."
    exit 2
}

$corePrefix = "$modulePath/internal/core"
$domainPrefix = "$modulePath/internal/core/domain"

foreach ($target in $targetList) {
    Write-Output "[INFO] checking ./internal/core/... for $target"
    $parts = $target -split '/'
    $environment = @{
        GOOS = $parts[0]
        GOARCH = $parts[1]
    }

    try {
        $listResult = Invoke-NativeProcess -FileName 'go' -Arguments 'list -deps -json ./internal/core/...' -WorkingDirectory $repoRoot -Environment $environment
    }
    catch {
        Add-TargetError $target "failed to run go list: $($_.Exception.Message)"
        continue
    }
    if ($listResult.ExitCode -ne 0) {
        $stderr = $listResult.Stderr.Trim()
        Add-TargetError $target "go list exited $($listResult.ExitCode): $stderr"
        continue
    }

    try {
        $jsonDocuments = @(Split-JsonDocuments $listResult.Stdout)
        $packages = New-Object System.Collections.Generic.List[object]
        foreach ($document in $jsonDocuments) {
            $packages.Add((ConvertFrom-Json -InputObject $document))
        }
    }
    catch {
        Add-TargetError $target "failed to parse go list JSON stream: $($_.Exception.Message)"
        continue
    }

    if ($packages.Count -eq 0) {
        Add-TargetError $target 'go list returned no packages for ./internal/core/...'
        continue
    }

    $packageMap = @{}
    foreach ($package in $packages) {
        $importPath = [string](Get-PackageProperty $package 'ImportPath')
        if (-not [string]::IsNullOrWhiteSpace($importPath) -and -not $packageMap.ContainsKey($importPath)) {
            $packageMap[$importPath] = $package
        }
    }

    $corePackagePaths = @($packageMap.Keys | Where-Object { $_ -eq $corePrefix -or $_.StartsWith("$corePrefix/") } | Sort-Object)
    if ($corePackagePaths.Count -eq 0) {
        Add-TargetError $target "no packages matched module prefix '$corePrefix'"
        continue
    }

    $imageImports = @('golang.org/x/image/draw', 'golang.org/x/image/webp', 'golang.org/x/image/bmp')
    foreach ($root in $corePackagePaths) {
        foreach ($dep in (Get-PackageDependencies $packageMap[$root])) {
            if ($dep.StartsWith('golang.org/x/image/') -and $dep -notin $imageImports) {
                Add-Violation $target "image:${root}:$dep" "unapproved image dependency $root -> $dep"
            }
        }
    }
    $coreFindings = @(Find-ForbiddenReachable -PackageMap $packageMap -Roots $corePackagePaths -Mode 'Core')
    foreach ($finding in $coreFindings) {
        Add-Violation $target "core:$($finding.Dependency)" "internal/core reaches forbidden dependency '$($finding.Dependency)' ($($finding.Reason)); chain: $($finding.Chain)"
    }

    $domainPackagePaths = @($corePackagePaths | Where-Object { $_ -eq $domainPrefix -or $_.StartsWith("$domainPrefix/") })
    if ($domainPackagePaths.Count -eq 0) {
        Write-Output "[INFO] no internal/core/domain packages found for $target; domain I/O check not applicable yet"
    }
    else {
        foreach ($domainPackagePath in $domainPackagePaths) {
            $domainPackage = $packageMap[$domainPackagePath]
            foreach ($field in @('Imports', 'TestImports')) {
                foreach ($dependency in (Get-StringArray (Get-PackageProperty $domainPackage $field))) {
                    $reason = Test-DomainIoImport $dependency
                    if ($null -ne $reason) {
                        Add-Violation $target "domain:${domainPackagePath}:$dependency" "internal/core/domain package '$domainPackagePath' directly imports forbidden I/O, network, or database dependency '$dependency' via $field ($reason)"
                    }
                }
            }
        }
    }
}

foreach ($violation in $violations) {
    Write-Output "[FAIL] $violation"
}
foreach ($targetError in $targetErrors) {
    Write-Output "[ERROR] $targetError"
}

if ($targetErrors.Count -gt 0) {
    Write-Output "[ERROR] dependency gate could not complete for $($targetErrors.Count) target error(s)"
    exit 2
}
if ($violations.Count -gt 0) {
    Write-Output "[FAIL] dependency gate found $($violations.Count) violation(s)"
    exit 1
}

Write-Output "[OK] dependency gate passed for $($targetList.Count) target(s): $($targetList -join ', ')"
exit 0
