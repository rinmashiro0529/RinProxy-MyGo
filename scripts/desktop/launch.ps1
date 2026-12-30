[CmdletBinding()]
param(
    [string]$Exe = 'build\windows-amd64-redesign\CPA Quota.exe',
    [ValidateSet('isolated', 'real')]
    [string]$Profile = 'isolated',
    [ValidateRange(0, 65535)]
    [int]$CdpPort = 0,
    [string]$ProfileDir = '',
    [ValidateRange(1, 300)]
    [int]$TimeoutSec = 20,
    [switch]$KeepRunning,
    [int]$StopPid = 0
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

function Get-ProcessRows {
    return @(Get-CimInstance Win32_Process | Select-Object ProcessId, ParentProcessId, Name, ExecutablePath, CommandLine)
}

function Get-ProcessTreeRows {
    param([int]$RootId)

    $rows = Get-ProcessRows
    $rowsById = @{}
    $childrenByParent = @{}
    foreach ($row in $rows) {
        $rowsById[[int]$row.ProcessId] = $row
        $parent = [int]$row.ParentProcessId
        if (-not $childrenByParent.ContainsKey($parent)) {
            $childrenByParent[$parent] = @()
        }
        $childrenByParent[$parent] += $row
    }

    $tree = New-Object System.Collections.Generic.List[object]
    $queue = New-Object System.Collections.Generic.Queue[int]
    $seen = @{}
    $queue.Enqueue($RootId)
    while ($queue.Count -gt 0) {
        $id = $queue.Dequeue()
        if ($seen.ContainsKey($id)) {
            continue
        }
        $seen[$id] = $true
        if ($id -ne $RootId -and $rowsById.ContainsKey($id)) {
            $tree.Add($rowsById[$id])
        }
        if ($childrenByParent.ContainsKey($id)) {
            foreach ($child in $childrenByParent[$id]) {
                $queue.Enqueue([int]$child.ProcessId)
            }
        }
    }
    return $tree.ToArray()
}

function Get-ProfileWebViewRows {
    param([string]$ProfilePath)

    if ([string]::IsNullOrWhiteSpace($ProfilePath)) {
        return @()
    }
    $needle = [System.IO.Path]::GetFullPath($ProfilePath).Replace('/', '\')
    $matches = @()
    foreach ($row in Get-ProcessRows) {
        if ([string]$row.Name -ine 'msedgewebview2.exe') {
            continue
        }
        $commandLine = [string]$row.CommandLine
        if ([string]::IsNullOrEmpty($commandLine)) {
            continue
        }
        $commandLine = $commandLine.Replace('/', '\')
        if ($commandLine.IndexOf($needle, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
            $matches += $row
        }
    }
    return $matches
}

function Get-AliveProcessCount {
    param([int[]]$Ids)

    $count = 0
    foreach ($id in ($Ids | Select-Object -Unique)) {
        if (Get-Process -Id $id -ErrorAction SilentlyContinue) {
            $count++
        }
    }
    return $count
}

function Test-TcpPortBindable {
    param([int]$Port)

    $listener = $null
    try {
        $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $Port)
        $listener.Start()
        return $true
    }
    catch {
        return $false
    }
    finally {
        if ($null -ne $listener) {
            $listener.Stop()
        }
    }
}

function Invoke-LoopbackJson {
    param(
        [string]$Url,
        [int]$TimeoutMilliseconds
    )

    $request = [System.Net.HttpWebRequest]::Create($Url)
    $request.Proxy = $null
    $request.Timeout = $TimeoutMilliseconds
    $request.ReadWriteTimeout = $TimeoutMilliseconds
    $response = $null
    try {
        $response = $request.GetResponse()
        $stream = $response.GetResponseStream()
        $reader = New-Object System.IO.StreamReader($stream)
        try {
            return $reader.ReadToEnd()
        }
        finally {
            $reader.Dispose()
        }
    }
    finally {
        if ($null -ne $response) {
            $response.Dispose()
        }
    }
}

function Stop-IsolatedProcessTree {
    param(
        [int]$RootId,
        [string]$ProfilePath,
        [int]$WaitMilliseconds = 8000
    )

    $deadline = [DateTime]::UtcNow.AddMilliseconds($WaitMilliseconds)
    do {
        $ids = New-Object System.Collections.Generic.List[int]
        $ids.Add($RootId)
        foreach ($row in @(Get-ProcessTreeRows -RootId $RootId)) {
            $ids.Add([int]$row.ProcessId)
        }
        foreach ($row in @(Get-ProfileWebViewRows -ProfilePath $ProfilePath)) {
            $ids.Add([int]$row.ProcessId)
        }

        $alive = @()
        foreach ($id in ($ids.ToArray() | Select-Object -Unique)) {
            $process = Get-Process -Id $id -ErrorAction SilentlyContinue
            if ($null -ne $process) {
                $alive += $process
            }
        }
        foreach ($process in $alive) {
            try {
                Stop-Process -Id $process.Id -Force -ErrorAction Stop
            }
            catch {
            }
        }
        if ($alive.Count -eq 0) {
            return 0
        }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)

    $remainingIds = New-Object System.Collections.Generic.List[int]
    $remainingIds.Add($RootId)
    foreach ($row in @(Get-ProcessTreeRows -RootId $RootId)) {
        $remainingIds.Add([int]$row.ProcessId)
    }
    foreach ($row in @(Get-ProfileWebViewRows -ProfilePath $ProfilePath)) {
        $remainingIds.Add([int]$row.ProcessId)
    }
    return Get-AliveProcessCount -Ids $remainingIds.ToArray()
}

if ($StopPid -lt 0) {
    throw '-StopPid must be zero or a positive process id.'
}
if ($Profile -eq 'real' -and $CdpPort -ne 0) {
    throw 'Refusing -Profile real with a non-zero -CdpPort: a real user profile must never expose a CDP debugging port.'
}
if ([string]::IsNullOrWhiteSpace($Exe)) {
    throw '-Exe must not be empty.'
}

$exePath = Resolve-RepoPath -Path $Exe

if ($StopPid -gt 0) {
    if ([string]::IsNullOrWhiteSpace($ProfileDir)) {
        throw '-StopPid requires the same -ProfileDir that was used for the isolated launch.'
    }
    if (-not (Test-Path -LiteralPath $exePath -PathType Leaf)) {
        throw "Executable not found: $exePath"
    }

    $profilePath = Resolve-RepoPath -Path $ProfileDir
    $rootRow = Get-CimInstance Win32_Process -Filter "ProcessId=$StopPid" -ErrorAction SilentlyContinue
    if ($null -ne $rootRow) {
        $actualExe = [string]$rootRow.ExecutablePath
        if ([string]::IsNullOrWhiteSpace($actualExe) -or [System.IO.Path]::GetFullPath($actualExe) -ine $exePath) {
            throw "Refusing to stop PID $StopPid because it is not the configured CPA Quota executable."
        }
    }

    $profileRows = @(Get-ProfileWebViewRows -ProfilePath $profilePath)
    if ($null -ne $rootRow -and $profileRows.Count -eq 0) {
        throw "Refusing to stop PID $StopPid because no descendant WebView2 process is tied to '$profilePath'."
    }
    if ($null -eq $rootRow -and $profileRows.Count -eq 0) {
        $alreadyStopped = [ordered]@{
            stoppedPid = $StopPid
            remainingProcessCount = 0
        }
        Write-Output ($alreadyStopped | ConvertTo-Json -Compress)
        exit 0
    }

    $remaining = Stop-IsolatedProcessTree -RootId $StopPid -ProfilePath $profilePath
    $stopped = [ordered]@{
        stoppedPid = $StopPid
        remainingProcessCount = $remaining
    }
    Write-Output ($stopped | ConvertTo-Json -Compress)
    if ($remaining -eq 0) {
        exit 0
    }
    exit 1
}

if (-not (Test-Path -LiteralPath $exePath -PathType Leaf)) {
    throw "Executable not found: $exePath"
}
if ($Profile -eq 'real' -and -not [string]::IsNullOrWhiteSpace($ProfileDir)) {
    throw '-ProfileDir is only valid with -Profile isolated.'
}

$effectiveCdpPort = 0
$profilePath = ''
if ($Profile -eq 'isolated') {
    $effectiveCdpPort = $CdpPort
    if ($effectiveCdpPort -eq 0) {
        $effectiveCdpPort = 9333
    }
    if ([string]::IsNullOrWhiteSpace($ProfileDir)) {
        $stamp = [DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss-fff') + 'Z'
        $ProfileDir = "build\d-layer\profile-$stamp"
    }
    $profilePath = Resolve-RepoPath -Path $ProfileDir
}

$existing = @(Get-CimInstance Win32_Process -Filter "Name='CPA Quota.exe'" -ErrorAction SilentlyContinue)
if ($existing.Count -gt 0) {
    $existingPids = ($existing | ForEach-Object { [string]$_.ProcessId }) -join ', '
    throw "CPA Quota.exe is already running (PID $existingPids). Quit it before launching an automation instance; this script never attaches to or stops a pre-existing instance."
}

if ($effectiveCdpPort -gt 0) {
    $listeners = [System.Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners()
    foreach ($listener in $listeners) {
        if ($listener.Port -eq $effectiveCdpPort) {
            throw "TCP port $effectiveCdpPort is already listening; refusing to mistake another CDP endpoint for this launch."
        }
    }
    if (-not (Test-TcpPortBindable -Port $effectiveCdpPort)) {
        throw "TCP port $effectiveCdpPort cannot bind on 127.0.0.1; it is in use or reserved by Windows. Choose another -CdpPort."
    }
}

$envNames = @('APPDATA', 'LOCALAPPDATA', 'WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS')
$originalEnv = @{}
foreach ($name in $envNames) {
    $item = Get-Item -Path "Env:$name" -ErrorAction SilentlyContinue
    if ($null -ne $item) {
        $originalEnv[$name] = $item.Value
    }
    else {
        $originalEnv[$name] = $null
    }
}

$startedPid = 0
$handedOff = $false
try {
    if ($Profile -eq 'isolated') {
        $roaming = Join-Path $profilePath 'roaming'
        $local = Join-Path $profilePath 'local'
        [void](New-Item -ItemType Directory -Force -Path $roaming)
        [void](New-Item -ItemType Directory -Force -Path $local)
        $env:APPDATA = $roaming
        $env:LOCALAPPDATA = $local
        $browserArgs = "--remote-debugging-port=$effectiveCdpPort --remote-debugging-address=127.0.0.1"
        if ($env:CPA_TEST_DISABLE_GPU -eq '1') {
            $browserArgs += ' --disable-gpu'
        }
        $env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS = $browserArgs
    }
    else {
        Remove-Item -Path 'Env:WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS' -ErrorAction SilentlyContinue
    }

    $process = Start-Process -FilePath $exePath -WorkingDirectory (Split-Path -Parent $exePath) -PassThru
    $startedPid = $process.Id

    $versionUrl = ''
    $version = $null
    if ($effectiveCdpPort -gt 0) {
        $versionUrl = "http://127.0.0.1:$effectiveCdpPort/json/version"
        $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSec)
        while ([DateTime]::UtcNow -lt $deadline) {
            $process.Refresh()
            if ($process.HasExited) {
                throw "CPA Quota exited before the CDP endpoint became ready (exit code $($process.ExitCode))."
            }
            try {
                $version = (Invoke-LoopbackJson -Url $versionUrl -TimeoutMilliseconds 900) | ConvertFrom-Json
                break
            }
            catch {
                Start-Sleep -Milliseconds 250
            }
        }
        if ($null -eq $version) {
            throw "Timed out after $TimeoutSec seconds waiting for $versionUrl."
        }
    }

    $result = [ordered]@{
        pid = $startedPid
        cdpPort = $effectiveCdpPort
        profileDir = $profilePath
        versionUrl = $versionUrl
    }
    $json = $result | ConvertTo-Json -Compress

    if ($KeepRunning) {
        $handedOff = $true
        Write-Output $json
    }
    else {
        $remaining = Stop-IsolatedProcessTree -RootId $startedPid -ProfilePath $profilePath
        if ($remaining -ne 0) {
            throw "Process tree cleanup incomplete; $remaining process(es) remain for PID $startedPid."
        }
        Write-Output $json
    }
}
catch {
    if ($startedPid -gt 0 -and -not $handedOff) {
        try {
            [void](Stop-IsolatedProcessTree -RootId $startedPid -ProfilePath $profilePath)
        }
        catch {
        }
    }
    throw
}
finally {
    foreach ($name in $envNames) {
        if ($null -eq $originalEnv[$name]) {
            Remove-Item -Path "Env:$name" -ErrorAction SilentlyContinue
        }
        else {
            Set-Item -Path "Env:$name" -Value $originalEnv[$name]
        }
    }
}
