[CmdletBinding()]
param(
    [string]$Exe = 'build\windows-amd64\CPA Quota.exe',
    [ValidateRange(0.05, 240.0)]
    [double]$DurationMinutes = 30,
    [ValidateRange(2, 600)]
    [int]$SampleIntervalSeconds = 30,
    [string]$OutDir = 'build\d-layer\soak'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptDir '..\..'))
$launchScript = Join-Path $scriptDir 'launch.ps1'

function Resolve-RepoPath {
    param([string]$Path)
    if ([System.IO.Path]::IsPathRooted($Path)) {
        return [System.IO.Path]::GetFullPath($Path)
    }
    return [System.IO.Path]::GetFullPath((Join-Path $repoRoot $Path))
}

function Get-FreeLoopbackPort {
    for ($attempt = 0; $attempt -lt 32; $attempt++) {
        $listener = $null
        try {
            $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
            $listener.Start()
            return [int]([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
        }
        catch {
        }
        finally {
            if ($null -ne $listener) {
                $listener.Stop()
            }
        }
    }
    throw 'Unable to allocate a free loopback TCP port.'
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
    $matches = New-Object System.Collections.Generic.List[object]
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
            $matches.Add($row)
        }
    }
    return $matches.ToArray()
}

function Get-ObservedWebViewRows {
    param(
        [int]$RootId,
        [string]$ProfilePath
    )

    $result = New-Object System.Collections.Generic.List[object]
    $seen = @{}
    foreach ($row in @(Get-ProcessTreeRows -RootId $RootId)) {
        if ([string]$row.Name -eq 'msedgewebview2.exe' -and -not $seen.ContainsKey([int]$row.ProcessId)) {
            $seen[[int]$row.ProcessId] = $true
            $result.Add($row)
        }
    }
    foreach ($row in @(Get-ProfileWebViewRows -ProfilePath $ProfilePath)) {
        if (-not $seen.ContainsKey([int]$row.ProcessId)) {
            $seen[[int]$row.ProcessId] = $true
            $result.Add($row)
        }
    }
    return $result.ToArray()
}

function Get-ResidualRows {
    param(
        [int]$RootId,
        [string]$ProfilePath
    )

    $result = New-Object System.Collections.Generic.List[object]
    $seen = @{}
    foreach ($row in Get-ProcessRows) {
        $include = $false
        if ([string]$row.Name -eq 'CPA Quota.exe') {
            # launch.ps1 refuses to start when any CPA Quota.exe already exists,
            # so every match after the run is a residual process of this test.
            $include = $true
        }
        elseif ([string]$row.Name -eq 'msedgewebview2.exe') {
            $commandLine = ([string]$row.CommandLine).Replace('/', '\')
            $needle = [System.IO.Path]::GetFullPath($ProfilePath).Replace('/', '\')
            if (-not [string]::IsNullOrEmpty($commandLine) -and $commandLine.IndexOf($needle, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
                $include = $true
            }
        }
        if ($include -and -not $seen.ContainsKey([int]$row.ProcessId)) {
            $seen[[int]$row.ProcessId] = $true
            $result.Add($row)
        }
    }
    return $result.ToArray()
}

if ($null -eq ([System.Management.Automation.PSTypeName]'CPAQuotaSoakNative').Type) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class CPAQuotaSoakNative
{
    [DllImport("user32.dll", SetLastError = true)]
    public static extern uint GetGuiResources(IntPtr hProcess, uint uiFlags);
}
'@
}

function Get-GdiObjectCount {
    param([System.Diagnostics.Process]$Process)
    try {
        return [int][CPAQuotaSoakNative]::GetGuiResources($Process.Handle, 0)
    }
    catch {
        return -1
    }
}

function New-Sample {
    param(
        [int]$Index,
        [int]$RootId,
        [string]$ProfilePath
    )

    $ids = New-Object System.Collections.Generic.List[int]
    $ids.Add($RootId)
    foreach ($row in @(Get-ObservedWebViewRows -RootId $RootId -ProfilePath $ProfilePath)) {
        $ids.Add([int]$row.ProcessId)
    }

    $processes = New-Object System.Collections.Generic.List[object]
    $totalWorkingSet = 0L
    $totalHandles = 0L
    $totalGdi = 0L
    $gdiUnknownCount = 0
    $mainProcessCount = 0

    foreach ($id in @($ids.ToArray() | Select-Object -Unique)) {
        $process = Get-Process -Id $id -ErrorAction SilentlyContinue
        if ($null -eq $process) {
            continue
        }
        try {
            $process.Refresh()
            if ($process.HasExited) {
                continue
            }
            $isMain = ($id -eq $RootId)
            $workingSet = [int64]$process.WorkingSet64
            $handleCount = [int64]$process.HandleCount
            $gdiObjects = Get-GdiObjectCount -Process $process
            $role = 'webview'
            if ($isMain) {
                $role = 'main'
                $mainProcessCount++
            }
            $processes.Add([pscustomobject][ordered]@{
                pid = $id
                name = $process.ProcessName
                role = $role
                workingSet64 = $workingSet
                handleCount = $handleCount
                gdiObjects = $gdiObjects
            })
            $totalWorkingSet += $workingSet
            $totalHandles += $handleCount
            if ($gdiObjects -ge 0) {
                $totalGdi += $gdiObjects
            }
            else {
                $gdiUnknownCount++
            }
        }
        catch {
        }
    }

    return [ordered]@{
        index = $Index
        timestampUtc = [DateTime]::UtcNow.ToString('o')
        processes = $processes.ToArray()
        totals = [ordered]@{
            processCount = $processes.Count
            mainProcessCount = $mainProcessCount
            workingSet64 = $totalWorkingSet
            handleCount = $totalHandles
            gdiObjects = $totalGdi
            gdiUnknownCount = $gdiUnknownCount
        }
    }
}

function Invoke-LaunchScript {
    param([string[]]$ArgumentList)

    if ([string]::IsNullOrWhiteSpace($env:SystemRoot)) {
        throw 'SystemRoot is unavailable; this script requires Windows PowerShell.'
    }
    $powerShellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    if (-not (Test-Path -LiteralPath $powerShellExe -PathType Leaf)) {
        throw "Windows PowerShell executable not found: $powerShellExe"
    }
    $nativeArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $launchScript) + $ArgumentList
    $lines = @(& $powerShellExe @nativeArgs 2>&1 | ForEach-Object { [string]$_ })
    $exitCode = $LASTEXITCODE
    return [pscustomobject][ordered]@{
        exitCode = $exitCode
        output = ($lines -join "`n")
    }
}

function Get-LastJsonObject {
    param([string]$Output)

    $lines = $Output -split '\r?\n'
    for ($i = $lines.Count - 1; $i -ge 0; $i--) {
        $line = $lines[$i].Trim()
        if ($line.StartsWith('{') -and $line.EndsWith('}')) {
            try {
                return ($line | ConvertFrom-Json)
            }
            catch {
            }
        }
    }
    return $null
}

function Stop-Soakee {
    param(
        [string]$ExePath,
        [string]$ProfilePath,
        [int]$RootPid
    )

    $arguments = @(
        '-Exe', $ExePath,
        '-Profile', 'isolated',
        '-ProfileDir', $ProfilePath,
        '-StopPid', ([string]$RootPid)
    )
    $result = Invoke-LaunchScript -ArgumentList $arguments
    $json = Get-LastJsonObject -Output $result.output
    $remaining = $null
    if ($null -ne $json) {
        try {
            $remaining = [int]$json.remainingProcessCount
        }
        catch {
            $remaining = $null
        }
    }
    return [pscustomobject][ordered]@{
        exitCode = $result.exitCode
        remainingProcessCount = $remaining
        output = $result.output
    }
}

function Invoke-ExerciseStep {
    param(
        [string]$NodePath,
        [string]$HelperPath,
        [int]$Port,
        [int]$Step
    )

    $lines = @(& $NodePath $HelperPath $Port $Step 2>&1 | ForEach-Object { [string]$_ })
    $exitCode = $LASTEXITCODE
    $output = $lines -join "`n"
    $json = Get-LastJsonObject -Output $output
    $errorMessage = ''
    if ($exitCode -ne 0) {
        $errorMessage = "node exited with code $exitCode"
    }
    elseif ($null -eq $json) {
        $errorMessage = 'CDP exercise produced no JSON result'
    }

    $clickedWorkspace = $false
    $paletteOpened = $false
    $fixtureAvailable = $false
    $ok = $false
    if ($null -ne $json) {
        try { $ok = [bool]$json.ok } catch { $ok = $false }
        try { $clickedWorkspace = [bool]$json.clickedWorkspace } catch { $clickedWorkspace = $false }
        try { $paletteOpened = [bool]$json.paletteOpened } catch { $paletteOpened = $false }
        try { $fixtureAvailable = [bool]$json.scroll.fixtureAvailable } catch { $fixtureAvailable = $false }
    }
    $success = ($exitCode -eq 0 -and $ok -and $clickedWorkspace)
    if (-not $success -and [string]::IsNullOrWhiteSpace($errorMessage)) {
        $errorMessage = 'CDP exercise did not complete the required workspace action'
    }
    if ($output.Length -gt 800) {
        $output = $output.Substring(0, 800)
    }

    return [pscustomobject][ordered]@{
        step = $Step
        success = $success
        clickedWorkspace = $clickedWorkspace
        paletteOpened = $paletteOpened
        fixtureAvailable = $fixtureAvailable
        error = $errorMessage
        result = $json
        output = $output
    }
}

function Get-GrowthPercent {
    param(
        [double]$StartValue,
        [double]$EndValue
    )
    if ($StartValue -le 0) {
        if ($EndValue -le 0) {
            return 0.0
        }
        return 100.0
    }
    return (($EndValue - $StartValue) * 100.0 / $StartValue)
}

function Format-Percent {
    param($Value)
    if ($null -eq $Value) {
        return 'n/a'
    }
    return ('{0:N3}%' -f [double]$Value)
}

function Format-MiB {
    param($Value)
    if ($null -eq $Value) {
        return 'n/a'
    }
    return ('{0:N2} MiB' -f ([double]$Value / 1MB))
}

if ([string]::IsNullOrWhiteSpace($Exe)) {
    throw '-Exe must not be empty.'
}
if ([string]::IsNullOrWhiteSpace($OutDir)) {
    throw '-OutDir must not be empty.'
}
if (-not (Test-Path -LiteralPath $launchScript -PathType Leaf)) {
    throw "launch.ps1 not found: $launchScript"
}

$exePath = Resolve-RepoPath -Path $Exe
if (-not (Test-Path -LiteralPath $exePath -PathType Leaf)) {
    throw "Executable not found: $exePath"
}
$outPath = Resolve-RepoPath -Path $OutDir
[void](New-Item -ItemType Directory -Force -Path $outPath)

$nodeCommand = Get-Command node -ErrorAction SilentlyContinue
if ($null -eq $nodeCommand) {
    throw 'Node.js 22 or later is required for the CDP exercise, but node was not found on PATH.'
}
$nodePath = $nodeCommand.Source
if ([string]::IsNullOrWhiteSpace($nodePath)) {
    throw 'Node.js did not resolve to an executable path.'
}
$nodeVersionText = ([string](& $nodePath --version | Select-Object -First 1)).Trim()
$nodeMajor = 0
if ($nodeVersionText -match '^v(\d+)\.') {
    $nodeMajor = [int]$Matches[1]
}
if ($nodeMajor -lt 22) {
    throw "Node.js 22 or later is required for WebSocket CDP access; found '$nodeVersionText'."
}

$nodeHelperSource = @'
import http from 'node:http';
import { setTimeout as delay } from 'node:timers/promises';

function pages(port) {
  return new Promise((resolve, reject) => {
    const req = http.get({ host: '127.0.0.1', port, path: '/json/list', timeout: 3000 }, res => {
      let text = '';
      res.setEncoding('utf8').on('data', chunk => text += chunk).on('error', reject).on('end', () => {
        try {
          if (res.statusCode !== 200) throw Error(`CDP discovery: HTTP ${res.statusCode}`);
          resolve(JSON.parse(text).filter(t => t.type === 'page'));
        } catch (error) { reject(error); }
      });
    });
    req.on('timeout', () => req.destroy(Error('CDP discovery timeout'))).on('error', reject);
  });
}

async function connect(port) {
  let targets;
  const deadline = Date.now() + 10000;
  do {
    targets = await pages(port);
    if (targets.length) break;
    await delay(100);
  } while (Date.now() < deadline);
  if (!targets || targets.length !== 1) throw Error(`Expected one page; found ${targets ? targets.length : 0}`);
  const url = new URL(targets[0].webSocketDebuggerUrl);
  if (url.protocol !== 'ws:' || !['localhost', '127.0.0.1'].includes(url.hostname) || +url.port !== port) throw Error('Unexpected CDP endpoint');
  url.hostname = '127.0.0.1';
  const ws = new WebSocket(url);
  let sequence = 0;
  const pending = new Map();
  ws.onmessage = ({ data }) => {
    const { id, result, error } = JSON.parse(data);
    const settle = pending.get(id);
    if (settle) settle(error ? Error(error.message) : null, result);
  };
  ws.onclose = () => { for (const settle of pending.values()) settle(Error('CDP disconnected')); };
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => { ws.close(); reject(Error('WebSocket connect timeout')); }, 5000);
    ws.onopen = () => { clearTimeout(timer); resolve(); };
    ws.onerror = () => { clearTimeout(timer); reject(Error('WebSocket connection failed')); };
  });
  function send(method, params = {}) {
    return new Promise((resolve, reject) => {
      const id = ++sequence;
      const timer = setTimeout(() => settle(Error(`${method} timed out`)), 10000);
      function settle(error, value) {
        clearTimeout(timer);
        pending.delete(id);
        if (error) reject(error); else resolve(value);
      }
      pending.set(id, settle);
      try { ws.send(JSON.stringify({ id, method, params })); } catch (error) { settle(error); }
    });
  }
  async function evaluate(expression) {
    const { result, exceptionDetails } = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (exceptionDetails) throw Error(result.description ?? exceptionDetails.text);
    return result.value;
  }
  return {
    eval: evaluate,
    async waitFor(expr, timeoutMs = 4000) {
      const until = Date.now() + timeoutMs;
      do {
        const value = await evaluate(expr);
        if (value) return value;
        await delay(75);
      } while (Date.now() < until);
      throw Error(`Timeout waiting for ${expr}`);
    },
    send,
    close() { ws.close(); },
  };
}

async function pressCtrlK(client) {
  const common = {
    key: 'k',
    code: 'KeyK',
    modifiers: 2,
    windowsVirtualKeyCode: 75,
    nativeVirtualKeyCode: 75,
  };
  await client.send('Input.dispatchKeyEvent', { type: 'keyDown', ...common });
  await client.send('Input.dispatchKeyEvent', { type: 'keyUp', ...common });
}

const port = Number(process.argv[2]);
const step = Number(process.argv[3] ?? '0');
if (!Number.isInteger(port) || port <= 0 || port > 65535) throw Error(`Invalid CDP port: ${process.argv[2]}`);
if (!Number.isInteger(step) || step < 0) throw Error(`Invalid exercise step: ${process.argv[3]}`);

const client = await connect(port);
try {
  try {
    await client.waitFor('document.readyState === "interactive" || document.readyState === "complete"', 3000);
  } catch {
  }

  const onboardingDismissed = await client.eval(`(() => {
    const button = document.querySelector('[data-testid="onboarding-later-btn"]');
    if (!button) return false;
    button.click();
    return true;
  })()`);
  if (onboardingDismissed) await delay(180);

  const labels = ['对话', '额度', '用量', '设置'];
  const workspace = labels[step % labels.length];
  const clickResult = await client.eval(`(() => {
    const wanted = ${JSON.stringify(workspace)};
    const normalize = value => (value || '').replace(/\s+/g, '').trim();
    const scoped = [...document.querySelectorAll('nav[aria-label="主工作区导航"] button')];
    const buttons = scoped.length ? scoped : [...document.querySelectorAll('nav button')];
    const target = buttons.find(button => normalize(button.textContent) === wanted)
      ?? buttons.find(button => normalize(button.textContent).includes(wanted));
    if (target) target.click();
    const active = document.querySelector('nav [aria-current="page"]');
    return {
      clicked: Boolean(target),
      activeLabel: active ? (active.textContent || '').trim() : null,
      buttonCount: buttons.length,
    };
  })()`);
  await delay(180);

  await pressCtrlK(client);
  await delay(180);
  let paletteOpened = await client.eval(`Boolean(document.querySelector('[data-testid="command-palette"]'))`);
  let paletteFallbackUsed = false;
  if (!paletteOpened) {
    paletteFallbackUsed = true;
    await client.eval(`window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true, bubbles: true, cancelable: true }))`);
    await delay(160);
    paletteOpened = await client.eval(`Boolean(document.querySelector('[data-testid="command-palette"]'))`);
  }
  let paletteClosed = !paletteOpened;
  if (paletteOpened) {
    await pressCtrlK(client);
    await delay(120);
    paletteClosed = !(await client.eval(`Boolean(document.querySelector('[data-testid="command-palette"]'))`));
    if (!paletteClosed) {
      await client.eval(`window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true, bubbles: true, cancelable: true }))`);
      await delay(120);
      paletteClosed = !(await client.eval(`Boolean(document.querySelector('[data-testid="command-palette"]'))`));
    }
  }

  const phase = ((step % 6) + 1) / 6;
  const scrollResult = await client.eval(`(() => {
    const phase = ${phase.toFixed(4)};
    const scrollable = element => Boolean(element)
      && element.scrollHeight > element.clientHeight + 24
      && /(auto|scroll)/.test(getComputedStyle(element).overflowY);
    const preferred = document.querySelector('[data-testid="virtual-scroll-viewport"]');
    let target = scrollable(preferred) ? preferred : null;
    if (!target) {
      const candidates = [...document.querySelectorAll('main *, [role="main"] *, body *')]
        .filter(scrollable)
        .sort((a, b) => (b.scrollHeight - b.clientHeight) - (a.scrollHeight - a.clientHeight));
      target = candidates[0] ?? null;
    }
    if (!target) {
      return {
        scrolled: false,
        fixtureAvailable: Boolean(preferred),
        mountedRows: null,
        scrollTop: 0,
        scrollHeight: 0,
        clientHeight: 0,
      };
    }
    const max = Math.max(0, target.scrollHeight - target.clientHeight);
    target.scrollTop = Math.round(max * phase);
    target.dispatchEvent(new Event('scroll', { bubbles: true }));
    const mounted = document.querySelector('[data-testid="virtual-mounted-count"]');
    return {
      scrolled: true,
      fixtureAvailable: Boolean(preferred),
      mountedRows: mounted ? mounted.textContent : null,
      scrollTop: target.scrollTop,
      scrollHeight: target.scrollHeight,
      clientHeight: target.clientHeight,
    };
  })()`);

  const result = {
    ok: true,
    step,
    workspace,
    onboardingDismissed,
    clickedWorkspace: Boolean(clickResult && clickResult.clicked),
    activeLabel: clickResult ? clickResult.activeLabel : null,
    buttonCount: clickResult ? clickResult.buttonCount : 0,
    paletteOpened,
    paletteClosed,
    paletteFallbackUsed,
    scroll: scrollResult,
  };
  console.log(JSON.stringify(result));
}
finally {
  client.close();
}
'@
$helperPath = Join-Path $outPath 'soak-cdp-exercise.mjs'
Set-Content -LiteralPath $helperPath -Value $nodeHelperSource -Encoding utf8

$samples = New-Object System.Collections.Generic.List[object]
$exerciseEvents = New-Object System.Collections.Generic.List[object]
$failureReasons = New-Object System.Collections.Generic.List[string]
$launchInfo = $null
$stopResult = $null
$fatalError = ''
$startedUtc = [DateTime]::UtcNow
$endedUtc = $startedUtc
$rootPid = 0
$cdpPort = 0
$profilePath = ''

try {
    $cdpPort = Get-FreeLoopbackPort
    $stamp = $startedUtc.ToString('yyyyMMdd-HHmmss-fff') + 'Z'
    $profilePath = Join-Path $outPath "profile-$stamp"
    $launchArguments = @(
        '-Exe', $exePath,
        '-Profile', 'isolated',
        '-CdpPort', ([string]$cdpPort),
        '-ProfileDir', $profilePath,
        '-KeepRunning'
    )
    $launchResult = Invoke-LaunchScript -ArgumentList $launchArguments
    if ($launchResult.exitCode -ne 0) {
        throw "launch.ps1 failed with exit code $($launchResult.exitCode): $($launchResult.output)"
    }
    $launchJson = Get-LastJsonObject -Output $launchResult.output
    if ($null -eq $launchJson) {
        throw "launch.ps1 produced no JSON result: $($launchResult.output)"
    }
    $rootPid = [int]$launchJson.pid
    $launchInfo = [pscustomobject][ordered]@{
        pid = $rootPid
        cdpPort = [int]$launchJson.cdpPort
        profileDir = [string]$launchJson.profileDir
        versionUrl = [string]$launchJson.versionUrl
    }
    if ($launchInfo.cdpPort -ne $cdpPort) {
        throw "launch.ps1 returned CDP port $($launchInfo.cdpPort), expected $cdpPort."
    }

    # The measured soak starts only after launch.ps1 reports the CDP endpoint.
    # Run one warm-up exercise first so initialization, onboarding dismissal and
    # the first workspace render do not masquerade as memory growth.
    $startedUtc = [DateTime]::UtcNow
    $deadline = $startedUtc.AddMinutes($DurationMinutes)
    $warmupExercise = Invoke-ExerciseStep -NodePath $nodePath -HelperPath $helperPath -Port $cdpPort -Step 0
    $exerciseEvents.Add($warmupExercise)

    $sampleIndex = 0
    $firstSample = New-Sample -Index $sampleIndex -RootId $rootPid -ProfilePath $profilePath
    $samples.Add($firstSample)
    $sampleIndex++
    $exerciseStep = 1
    $mainExitRecorded = $false

    while ([DateTime]::UtcNow -lt $deadline) {
        if (-not (Get-Process -Id $rootPid -ErrorAction SilentlyContinue)) {
            if (-not $mainExitRecorded) {
                $failureReasons.Add('main CPA Quota.exe process exited before the requested soak duration completed')
                $mainExitRecorded = $true
            }
            break
        }

        $exercise = Invoke-ExerciseStep -NodePath $nodePath -HelperPath $helperPath -Port $cdpPort -Step $exerciseStep
        $exerciseEvents.Add($exercise)
        $exerciseStep++

        $nextSampleTime = $startedUtc.AddSeconds($SampleIntervalSeconds * $sampleIndex)
        if ($nextSampleTime -gt $deadline) {
            $nextSampleTime = $deadline
        }
        $sleepMs = [Math]::Max(0.0, ($nextSampleTime - [DateTime]::UtcNow).TotalMilliseconds)
        if ($sleepMs -gt 0) {
            Start-Sleep -Milliseconds ([int][Math]::Ceiling($sleepMs))
        }

        if (-not (Get-Process -Id $rootPid -ErrorAction SilentlyContinue)) {
            if (-not $mainExitRecorded) {
                $failureReasons.Add('main CPA Quota.exe process exited before the requested soak duration completed')
                $mainExitRecorded = $true
            }
            break
        }
        $sample = New-Sample -Index $sampleIndex -RootId $rootPid -ProfilePath $profilePath
        $samples.Add($sample)
        $sampleIndex++
    }
}
catch {
    $fatalError = $_.Exception.Message
    $failureReasons.Add("fatal error: $fatalError")
}
finally {
    if ($null -ne $launchInfo -and $rootPid -gt 0) {
        try {
            $stopResult = Stop-Soakee -ExePath $exePath -ProfilePath $profilePath -RootPid $rootPid
        }
        catch {
            $failureReasons.Add("stop error: $($_.Exception.Message)")
        }
    }
    $endedUtc = [DateTime]::UtcNow
}

if ($null -eq $launchInfo) {
    throw "Soak did not start; no report was written. $fatalError"
}

$residualRows = @(Get-ResidualRows -RootId $rootPid -ProfilePath $profilePath)
$residualCount = $residualRows.Count
if ($residualCount -ne 0) {
    $failureReasons.Add("residual process count is $residualCount, expected 0")
}
if ($null -ne $stopResult -and $stopResult.exitCode -ne 0) {
    $failureReasons.Add("launch.ps1 -StopPid exited with code $($stopResult.exitCode)")
}
if ($samples.Count -lt 2) {
    $failureReasons.Add("only $($samples.Count) sample(s) were captured; at least baseline and final samples are required")
}

$startWorkingSet = $null
$endWorkingSet = $null
$startHandles = $null
$endHandles = $null
$startGdi = $null
$endGdi = $null
$workingSetGrowth = $null
$handleGrowth = $null
$gdiGrowth = $null
if ($samples.Count -gt 0) {
    $firstTotals = $samples[0]['totals']
    $lastTotals = $samples[$samples.Count - 1]['totals']
    $startWorkingSet = [int64]$firstTotals['workingSet64']
    $endWorkingSet = [int64]$lastTotals['workingSet64']
    $startHandles = [int64]$firstTotals['handleCount']
    $endHandles = [int64]$lastTotals['handleCount']
    $startGdi = [int64]$firstTotals['gdiObjects']
    $endGdi = [int64]$lastTotals['gdiObjects']
    $workingSetGrowth = [Math]::Round((Get-GrowthPercent -StartValue $startWorkingSet -EndValue $endWorkingSet), 3)
    $handleGrowth = [Math]::Round((Get-GrowthPercent -StartValue $startHandles -EndValue $endHandles), 3)
    $gdiGrowth = [Math]::Round((Get-GrowthPercent -StartValue $startGdi -EndValue $endGdi), 3)
}

if ($null -ne $workingSetGrowth -and $workingSetGrowth -gt 30.0) {
    $failureReasons.Add(("working-set growth {0:N3}% exceeds the 30% threshold" -f $workingSetGrowth))
}
if ($null -ne $handleGrowth -and $handleGrowth -gt 20.0) {
    $failureReasons.Add(("handle growth {0:N3}% exceeds the 20% threshold" -f $handleGrowth))
}

$exerciseAttempts = $exerciseEvents.Count
$exerciseSuccesses = 0
$fixtureRounds = 0
$paletteRounds = 0
foreach ($event in $exerciseEvents) {
    if ($event.success) {
        $exerciseSuccesses++
    }
    if ($event.fixtureAvailable) {
        $fixtureRounds++
    }
    if ($event.paletteOpened) {
        $paletteRounds++
    }
}
if ($exerciseAttempts -eq 0 -or $exerciseSuccesses -eq 0) {
    $failureReasons.Add('the CDP UI exercise never completed a successful workspace cycle')
}
if ($paletteRounds -eq 0) {
    $failureReasons.Add('the command palette never opened during the CDP UI exercise')
}

$pass = ($failureReasons.Count -eq 0)
$fileStamp = $startedUtc.ToString('yyyyMMdd-HHmmss') + 'Z'
$jsonPath = Join-Path $outPath "soak-$fileStamp.json"
$markdownPath = Join-Path $outPath "soak-$fileStamp.md"

$residualJsonRows = @()
foreach ($row in $residualRows) {
    $residualJsonRows += [pscustomobject][ordered]@{
        pid = [int]$row.ProcessId
        parentPid = [int]$row.ParentProcessId
        name = [string]$row.Name
        executablePath = [string]$row.ExecutablePath
    }
}

$report = [ordered]@{
    schemaVersion = 1
    startedUtc = $startedUtc.ToString('o')
    endedUtc = $endedUtc.ToString('o')
    durationMinutesRequested = $DurationMinutes
    sampleIntervalSeconds = $SampleIntervalSeconds
    exe = $exePath
    pid = $rootPid
    cdpPort = $cdpPort
    profileDir = $profilePath
    launch = $launchInfo
    stop = $stopResult
    thresholds = [ordered]@{
        workingSetGrowthPercentMax = 30.0
        handleGrowthPercentMax = 20.0
    }
    growth = [ordered]@{
        workingSet64Start = $startWorkingSet
        workingSet64End = $endWorkingSet
        workingSetGrowthPercent = $workingSetGrowth
        handleCountStart = $startHandles
        handleCountEnd = $endHandles
        handleGrowthPercent = $handleGrowth
        gdiObjectsStart = $startGdi
        gdiObjectsEnd = $endGdi
        gdiGrowthPercent = $gdiGrowth
    }
    exercise = [ordered]@{
        attempts = $exerciseAttempts
        successfulWorkspaceCycles = $exerciseSuccesses
        paletteOpenedRounds = $paletteRounds
        fixtureAvailableRounds = $fixtureRounds
        fixtureNote = 'fixtureAvailableRounds=0 means the production executable did not expose preview fixtures; generic scrollable regions were used instead.'
        events = $exerciseEvents.ToArray()
    }
    samples = $samples.ToArray()
    residual = [ordered]@{
        count = $residualCount
        processes = $residualJsonRows
    }
    failures = $failureReasons.ToArray()
    pass = $pass
}
$reportJson = $report | ConvertTo-Json -Depth 12
Set-Content -LiteralPath $jsonPath -Value $reportJson -Encoding utf8

$verdictText = '未通过'
if ($pass) {
    $verdictText = '通过'
}
$failureLines = @()
if ($failureReasons.Count -eq 0) {
    $failureLines += '- 无'
}
else {
    foreach ($reason in $failureReasons) {
        $failureLines += "- $reason"
    }
}
$summaryLines = @(
    '# CPA Quota 浸泡测试报告',
    '',
    "- 开始（UTC）：$($startedUtc.ToString('o'))",
    "- 结束（UTC）：$($endedUtc.ToString('o'))",
    "- 请求时长：$DurationMinutes 分钟；采样间隔：$SampleIntervalSeconds 秒",
    ('- 可执行文件：`' + $exePath + '`'),
    "- 主进程 PID：$rootPid；CDP 端口：$cdpPort",
    "- 结论：**$verdictText**",
    "- 样本数：$($samples.Count)；残留进程数：$residualCount",
    "- UI 锻炼：$exerciseSuccesses/$exerciseAttempts 轮成功；命令面板打开 $paletteRounds 轮；预览夹具命中 $fixtureRounds 轮（0 表示生产构建未启用夹具，已退化为通用滚动区域）",
    '',
    '## 资源增长',
    '',
    '| 指标 | 基线 | 结束 | 增长 | 阈值 |',
    '| --- | ---: | ---: | ---: | ---: |',
    "| 工作集 | $(Format-MiB $startWorkingSet) | $(Format-MiB $endWorkingSet) | $(Format-Percent $workingSetGrowth) | ≤ 30% |",
    "| 句柄数 | $startHandles | $endHandles | $(Format-Percent $handleGrowth) | ≤ 20% |",
    "| GDI 对象 | $startGdi | $endGdi | $(Format-Percent $gdiGrowth) | 记录项，无阈值 |",
    '',
    '## 失败项',
    '',
    ($failureLines -join "`n"),
    '',
    '## 产物',
    '',
    ('- JSON：`' + $jsonPath + '`'),
    ('- 本摘要：`' + $markdownPath + '`'),
    ('- CDP 锻炼辅助脚本：`' + $helperPath + '`'),
    ('- 隔离 profile：`' + $profilePath + '`')
)
Set-Content -LiteralPath $markdownPath -Value $summaryLines -Encoding utf8

Write-Output "[SOAK] verdict=$verdictText samples=$($samples.Count) residual=$residualCount workingSetGrowth=$(Format-Percent $workingSetGrowth) handleGrowth=$(Format-Percent $handleGrowth)"
Write-Output "[SOAK] json=$jsonPath"
Write-Output "[SOAK] summary=$markdownPath"

if ($pass) {
    exit 0
}
exit 1
