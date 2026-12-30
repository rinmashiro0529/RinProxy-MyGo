[CmdletBinding()]
param(
    [switch]$VerifyOnly
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if ($PSVersionTable.PSVersion.Major -lt 6) {
    [System.Net.ServicePointManager]::SecurityProtocol = [System.Net.SecurityProtocolType]::Tls12
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptDir '..\..'))
$previewDir = Join-Path $repoRoot 'resources\windows-amd64\preview'
$webview2DllPath = Join-Path $previewDir 'WebView2Loader.dll'
$mermaidPath = Join-Path $previewDir 'mermaid.min.js'
$manifestPath = Join-Path $previewDir 'MANIFEST.json'

$script:WebView2Package = 'Microsoft.Web.WebView2'
$script:WebView2Version = '1.0.4370.26'
$script:WebView2Url = 'https://api.nuget.org/v3-flatcontainer/microsoft.web.webview2/1.0.4370.26/microsoft.web.webview2.1.0.4370.26.nupkg'
$script:WebView2Entry = 'runtimes/win-x64/native/WebView2Loader.dll'
$script:WebView2RelativePath = 'preview/WebView2Loader.dll'
$script:WebView2ExpectedSha256 = '37996d81f0f3a13e93549f74f722fce25d70b00e93e4a470c34b75d7231bfd1d'
$script:WebView2RequiredExport = 'CreateCoreWebView2EnvironmentWithOptions'

$script:MermaidPackage = 'mermaid'
$script:MermaidVersion = '12.4.0'
$script:MermaidUrl = 'https://registry.npmjs.org/mermaid/-/mermaid-12.4.0.tgz'
$script:MermaidEntry = 'package/dist/mermaid.min.js'
$script:MermaidRelativePath = 'preview/mermaid.min.js'
$script:MermaidExpectedSha256 = 'c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094'

function Get-Sha256Hex {
    param([string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Read-UInt16LE {
    param(
        [byte[]]$Bytes,
        [int]$Offset
    )
    if ($Offset -lt 0 -or ($Offset + 2) -gt $Bytes.Length) {
        throw "UInt16 read outside file bounds at offset $Offset."
    }
    return [System.BitConverter]::ToUInt16($Bytes, $Offset)
}

function Read-UInt32LE {
    param(
        [byte[]]$Bytes,
        [int]$Offset
    )
    if ($Offset -lt 0 -or ($Offset + 4) -gt $Bytes.Length) {
        throw "UInt32 read outside file bounds at offset $Offset."
    }
    return [System.BitConverter]::ToUInt32($Bytes, $Offset)
}

function Read-NullTerminatedAscii {
    param(
        [byte[]]$Bytes,
        [int]$Offset
    )
    if ($Offset -lt 0 -or $Offset -ge $Bytes.Length) {
        throw "ASCII string read outside file bounds at offset $Offset."
    }
    $end = $Offset
    while ($end -lt $Bytes.Length -and $Bytes[$end] -ne 0) {
        $end++
    }
    if ($end -ge $Bytes.Length) {
        throw "Unterminated ASCII string at offset $Offset."
    }
    return [System.Text.Encoding]::ASCII.GetString($Bytes, $Offset, $end - $Offset)
}

function Convert-RvaToFileOffset {
    param(
        [uint64]$Rva,
        [object[]]$Sections,
        [int]$FileLength
    )
    foreach ($section in $Sections) {
        $virtualAddress = [uint64]$section.VirtualAddress
        $virtualSize = [uint64]$section.VirtualSize
        $rawSize = [uint64]$section.SizeOfRawData
        $span = $virtualSize
        if ($rawSize -gt $span) {
            $span = $rawSize
        }
        if ($span -eq 0) {
            continue
        }
        if ($Rva -ge $virtualAddress -and $Rva -lt ($virtualAddress + $span)) {
            $fileOffset = [uint64]$section.PointerToRawData + ($Rva - $virtualAddress)
            if ($fileOffset -ge [uint64]$FileLength) {
                throw "RVA 0x$($Rva.ToString('X8')) maps outside file bounds."
            }
            return [int]$fileOffset
        }
    }
    throw "RVA 0x$($Rva.ToString('X8')) does not map to any PE section."
}

function Get-PeExportInfo {
    param([string]$Path)

    $bytes = [System.IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 64) {
        throw "File is too small to be a PE binary: $Path"
    }
    if ($bytes[0] -ne 0x4D -or $bytes[1] -ne 0x5A) {
        throw "Missing MZ header: $Path"
    }

    $peOffset = [int](Read-UInt32LE -Bytes $bytes -Offset 0x3C)
    if ($peOffset -lt 0 -or ($peOffset + 24) -gt $bytes.Length) {
        throw "PE header offset outside file bounds: 0x$($peOffset.ToString('X8'))"
    }
    if ($bytes[$peOffset] -ne 0x50 -or $bytes[$peOffset + 1] -ne 0x45 -or $bytes[$peOffset + 2] -ne 0 -or $bytes[$peOffset + 3] -ne 0) {
        throw "Missing PE signature: $Path"
    }

    $machine = Read-UInt16LE -Bytes $bytes -Offset ($peOffset + 4)
    $numberOfSections = [int](Read-UInt16LE -Bytes $bytes -Offset ($peOffset + 6))
    $sizeOfOptionalHeader = [int](Read-UInt16LE -Bytes $bytes -Offset ($peOffset + 20))
    $optionalHeaderOffset = $peOffset + 24
    if (($optionalHeaderOffset + $sizeOfOptionalHeader) -gt $bytes.Length) {
        throw "PE optional header outside file bounds: $Path"
    }

    $optionalMagic = Read-UInt16LE -Bytes $bytes -Offset $optionalHeaderOffset
    if ($optionalMagic -eq 0x10B) {
        $dataDirectoryOffset = $optionalHeaderOffset + 96
    }
    elseif ($optionalMagic -eq 0x20B) {
        $dataDirectoryOffset = $optionalHeaderOffset + 112
    }
    else {
        throw "Unsupported PE optional header magic: 0x$($optionalMagic.ToString('X4'))"
    }
    if (($dataDirectoryOffset + 8) -gt $bytes.Length) {
        throw "PE export data directory outside file bounds: $Path"
    }

    $exportDirectoryRva = [uint64](Read-UInt32LE -Bytes $bytes -Offset $dataDirectoryOffset)
    $exportDirectorySize = [uint64](Read-UInt32LE -Bytes $bytes -Offset ($dataDirectoryOffset + 4))
    if ($exportDirectoryRva -eq 0 -or $exportDirectorySize -eq 0) {
        throw "PE file has no export directory: $Path"
    }

    $sectionTableOffset = $optionalHeaderOffset + $sizeOfOptionalHeader
    if (($sectionTableOffset + ($numberOfSections * 40)) -gt $bytes.Length) {
        throw "PE section table outside file bounds: $Path"
    }

    $sections = @()
    for ($index = 0; $index -lt $numberOfSections; $index++) {
        $sectionOffset = $sectionTableOffset + ($index * 40)
        $sections += [pscustomobject]@{
            VirtualSize      = Read-UInt32LE -Bytes $bytes -Offset ($sectionOffset + 8)
            VirtualAddress   = Read-UInt32LE -Bytes $bytes -Offset ($sectionOffset + 12)
            SizeOfRawData    = Read-UInt32LE -Bytes $bytes -Offset ($sectionOffset + 16)
            PointerToRawData = Read-UInt32LE -Bytes $bytes -Offset ($sectionOffset + 20)
        }
    }

    $exportOffset = Convert-RvaToFileOffset -Rva $exportDirectoryRva -Sections $sections -FileLength $bytes.Length
    if (($exportOffset + 40) -gt $bytes.Length) {
        throw "PE export directory outside file bounds: $Path"
    }

    $numberOfNames = [int](Read-UInt32LE -Bytes $bytes -Offset ($exportOffset + 24))
    if ($numberOfNames -lt 0 -or $numberOfNames -gt 100000) {
        throw "Unreasonable PE export name count: $numberOfNames"
    }
    $addressOfNamesRva = [uint64](Read-UInt32LE -Bytes $bytes -Offset ($exportOffset + 32))
    $addressOfNamesOffset = Convert-RvaToFileOffset -Rva $addressOfNamesRva -Sections $sections -FileLength $bytes.Length
    if (($addressOfNamesOffset + ($numberOfNames * 4)) -gt $bytes.Length) {
        throw "PE export name pointer table outside file bounds: $Path"
    }

    $names = New-Object System.Collections.ArrayList
    for ($index = 0; $index -lt $numberOfNames; $index++) {
        $nameRva = [uint64](Read-UInt32LE -Bytes $bytes -Offset ($addressOfNamesOffset + ($index * 4)))
        $nameOffset = Convert-RvaToFileOffset -Rva $nameRva -Sections $sections -FileLength $bytes.Length
        [void]$names.Add((Read-NullTerminatedAscii -Bytes $bytes -Offset $nameOffset))
    }

    return [pscustomobject]@{
        Machine     = $machine
        MachineHex  = '0x' + $machine.ToString('X4')
        ExportCount = $names.Count
        ExportNames = @($names)
    }
}

function Write-OptionalLlvmReadobjConfirmation {
    param([string]$Path)

    $llvmCommand = Get-Command llvm-readobj -ErrorAction SilentlyContinue
    if ($null -eq $llvmCommand) {
        return
    }
    try {
        $llvmOutput = @(& $llvmCommand.Source --coff-exports $Path 2>&1)
        $llvmExitCode = $LASTEXITCODE
        if ($llvmExitCode -ne 0) {
            Write-Output "[WARN] llvm-readobj exited with code $llvmExitCode; built-in PE parser result remains authoritative."
            return
        }
        $matchingLine = $llvmOutput | Where-Object { $_.ToString().IndexOf($script:WebView2RequiredExport, [System.StringComparison]::Ordinal) -ge 0 } | Select-Object -First 1
        if ($null -ne $matchingLine) {
            Write-Output "[OK] llvm-readobj export confirmation: $($matchingLine.ToString().Trim())"
        }
        else {
            Write-Output '[WARN] llvm-readobj output did not show the required export; built-in PE parser result remains authoritative.'
        }
    }
    catch {
        Write-Output "[WARN] llvm-readobj confirmation failed: $($_.Exception.Message)"
    }
}

function Assert-WebView2Loader {
    param([string]$Path)

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "WebView2Loader.dll is missing: $Path"
    }
    $item = Get-Item -LiteralPath $Path
    if ($item.Length -le 0) {
        throw "WebView2Loader.dll is empty: $Path"
    }

    $peInfo = Get-PeExportInfo -Path $Path
    if ($peInfo.Machine -ne 0x8664) {
        throw "WebView2Loader.dll PE machine mismatch: expected 0x8664 (AMD64), got $($peInfo.MachineHex)."
    }
    if (-not @($peInfo.ExportNames).Contains($script:WebView2RequiredExport)) {
        throw "WebView2Loader.dll does not export $($script:WebView2RequiredExport)."
    }

    $signature = Get-AuthenticodeSignature -LiteralPath $Path
    if ($signature.Status.ToString() -ne 'Valid') {
        throw "WebView2Loader.dll Authenticode signature is not valid. Status: $($signature.Status)"
    }
    $subject = ''
    if ($null -ne $signature.SignerCertificate) {
        $subject = [string]$signature.SignerCertificate.Subject
    }
    if ($subject.IndexOf('Microsoft Corporation', [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
        throw "WebView2Loader.dll signer subject does not contain Microsoft Corporation: $subject"
    }

    $sha256 = Get-Sha256Hex -Path $Path
    if ($sha256 -ne $script:WebView2ExpectedSha256) {
        throw "WebView2Loader.dll SHA-256 mismatch: expected $($script:WebView2ExpectedSha256), got $sha256."
    }

    return [pscustomobject]@{
        Path                  = $item.FullName
        SizeBytes             = $item.Length
        Sha256                = $sha256
        Machine               = $peInfo.MachineHex
        AuthenticodeStatus    = $signature.Status.ToString()
        AuthenticodeSubject   = $subject
        RequiredExport        = $script:WebView2RequiredExport
        RequiredExportPresent = $true
        ExportCount           = $peInfo.ExportCount
    }
}

function Assert-MermaidAsset {
    param([string]$Path)

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "mermaid.min.js is missing: $Path"
    }
    $item = Get-Item -LiteralPath $Path
    if ($item.Length -le 0) {
        throw "mermaid.min.js is empty: $Path"
    }
    $hasMermaidFeature = Select-String -LiteralPath $Path -Pattern 'mermaid' -SimpleMatch -Quiet
    if (-not $hasMermaidFeature) {
        throw "mermaid.min.js does not contain the expected mermaid feature marker: $Path"
    }

    $sha256 = Get-Sha256Hex -Path $Path
    if ($sha256 -ne $script:MermaidExpectedSha256) {
        throw "mermaid.min.js SHA-256 mismatch: expected $($script:MermaidExpectedSha256), got $sha256."
    }

    return [pscustomobject]@{
        Path              = $item.FullName
        SizeBytes         = $item.Length
        Sha256            = $sha256
        MermaidFeatureHit = $true
    }
}

function Get-ManifestPropertyValue {
    param(
        [object]$Object,
        [string]$Name,
        [string]$Owner
    )
    if ($null -eq $Object) {
        throw "MANIFEST.json is missing section $Owner."
    }
    $property = $Object.PSObject.Properties[$Name]
    if ($null -eq $property) {
        throw "MANIFEST.json is missing property $Owner.$Name."
    }
    return $property.Value
}

function Assert-ManifestField {
    param(
        [object]$Section,
        [string]$SectionName,
        [string]$Name,
        [object]$Expected
    )
    $actual = Get-ManifestPropertyValue -Object $Section -Name $Name -Owner $SectionName
    if ([string]$actual -ne [string]$Expected) {
        throw "MANIFEST.json field mismatch for ${SectionName}.${Name}: expected $Expected, got $actual."
    }
}

function Assert-PreviewManifest {
    param(
        [string]$Path,
        [object]$WebView2Info,
        [object]$MermaidInfo
    )

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "MANIFEST.json is missing: $Path"
    }
    try {
        $manifest = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 | ConvertFrom-Json
    }
    catch {
        throw "MANIFEST.json is not valid JSON: $($_.Exception.Message)"
    }

    $webview2Section = Get-ManifestPropertyValue -Object $manifest -Name 'webview2' -Owner 'root'
    $mermaidSection = Get-ManifestPropertyValue -Object $manifest -Name 'mermaid' -Owner 'root'

    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'package' -Expected $script:WebView2Package
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'version' -Expected $script:WebView2Version
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'url' -Expected $script:WebView2Url
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'entry' -Expected $script:WebView2Entry
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'relativePath' -Expected $script:WebView2RelativePath
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'sizeBytes' -Expected $WebView2Info.SizeBytes
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'sha256' -Expected $WebView2Info.Sha256
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'authenticodeSubject' -Expected $WebView2Info.AuthenticodeSubject
    Assert-ManifestField -Section $webview2Section -SectionName 'webview2' -Name 'requiredExport' -Expected $script:WebView2RequiredExport

    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'package' -Expected $script:MermaidPackage
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'version' -Expected $script:MermaidVersion
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'url' -Expected $script:MermaidUrl
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'entry' -Expected $script:MermaidEntry
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'relativePath' -Expected $script:MermaidRelativePath
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'sizeBytes' -Expected $MermaidInfo.SizeBytes
    Assert-ManifestField -Section $mermaidSection -SectionName 'mermaid' -Name 'sha256' -Expected $MermaidInfo.Sha256
}

function Write-PreviewManifest {
    param(
        [string]$Path,
        [object]$WebView2Info,
        [object]$MermaidInfo
    )

    $manifest = [ordered]@{
        webview2 = [ordered]@{
            package             = $script:WebView2Package
            version             = $script:WebView2Version
            url                 = $script:WebView2Url
            entry               = $script:WebView2Entry
            relativePath        = $script:WebView2RelativePath
            sizeBytes           = $WebView2Info.SizeBytes
            sha256              = $WebView2Info.Sha256
            authenticodeSubject = $WebView2Info.AuthenticodeSubject
            requiredExport      = $script:WebView2RequiredExport
        }
        mermaid = [ordered]@{
            package      = $script:MermaidPackage
            version      = $script:MermaidVersion
            url          = $script:MermaidUrl
            entry        = $script:MermaidEntry
            relativePath = $script:MermaidRelativePath
            sizeBytes    = $MermaidInfo.SizeBytes
            sha256       = $MermaidInfo.Sha256
        }
    }
    Set-Content -LiteralPath $Path -Value ($manifest | ConvertTo-Json -Depth 5) -Encoding utf8
}

function Save-WebView2Loader {
    param(
        [string]$DestinationPath,
        [string]$TempRoot
    )

    $nupkgPath = Join-Path $TempRoot 'microsoft.web.webview2.nupkg'
    $extractedDllPath = Join-Path $TempRoot 'WebView2Loader.dll'

    Write-Output "[DL] $($script:WebView2Package) $($script:WebView2Version)"
    Invoke-WebRequest -Uri $script:WebView2Url -OutFile $nupkgPath -UseBasicParsing

    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $archive = [System.IO.Compression.ZipFile]::OpenRead($nupkgPath)
    try {
        $entry = $archive.GetEntry($script:WebView2Entry)
        if ($null -eq $entry) {
            throw "NuGet package does not contain expected entry $($script:WebView2Entry)."
        }
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $extractedDllPath, $true)
    }
    finally {
        $archive.Dispose()
    }

    [void](Assert-WebView2Loader -Path $extractedDllPath)
    Copy-Item -LiteralPath $extractedDllPath -Destination $DestinationPath -Force
    Write-Output "[OK] WebView2Loader.dll staged: $DestinationPath"
}

function Save-MermaidAsset {
    param(
        [string]$DestinationPath,
        [string]$TempRoot
    )

    $tgzPath = Join-Path $TempRoot 'mermaid.tgz'
    $extractRoot = Join-Path $TempRoot 'mermaid-extract'
    [void](New-Item -ItemType Directory -Force -Path $extractRoot)

    Write-Output "[DL] $($script:MermaidPackage) $($script:MermaidVersion)"
    Invoke-WebRequest -Uri $script:MermaidUrl -OutFile $tgzPath -UseBasicParsing

    $systemTarPath = Join-Path $env:SystemRoot 'System32\tar.exe'
    if (Test-Path -LiteralPath $systemTarPath -PathType Leaf) {
        $tarPath = $systemTarPath
    }
    else {
        $tarCommand = Get-Command tar.exe -ErrorAction SilentlyContinue
        if ($null -eq $tarCommand) {
            throw 'Windows built-in tar.exe was not found.'
        }
        $tarPath = $tarCommand.Source
    }

    $tarOutput = @(& $tarPath -xzf $tgzPath -C $extractRoot $script:MermaidEntry 2>&1)
    $tarExitCode = $LASTEXITCODE
    if ($tarExitCode -ne 0) {
        throw "tar.exe failed with exit code ${tarExitCode}: $($tarOutput -join [Environment]::NewLine)"
    }

    $extractedMermaidPath = Join-Path $extractRoot ($script:MermaidEntry -replace '/', '\')
    if (-not (Test-Path -LiteralPath $extractedMermaidPath -PathType Leaf)) {
        throw "tar.exe did not extract expected entry $($script:MermaidEntry)."
    }

    [void](Assert-MermaidAsset -Path $extractedMermaidPath)
    Copy-Item -LiteralPath $extractedMermaidPath -Destination $DestinationPath -Force
    Write-Output "[OK] mermaid.min.js staged: $DestinationPath"
}

if (-not $VerifyOnly) {
    [void](New-Item -ItemType Directory -Force -Path $previewDir)
    $tempRoot = Join-Path $previewDir ('.fetch-tmp-' + [guid]::NewGuid().ToString('N'))
    [void](New-Item -ItemType Directory -Force -Path $tempRoot)
    try {
        Save-WebView2Loader -DestinationPath $webview2DllPath -TempRoot $tempRoot
        Save-MermaidAsset -DestinationPath $mermaidPath -TempRoot $tempRoot
    }
    finally {
        if (Test-Path -LiteralPath $tempRoot) {
            Remove-Item -LiteralPath $tempRoot -Recurse -Force
        }
    }
}

$webview2Info = Assert-WebView2Loader -Path $webview2DllPath
$mermaidInfo = Assert-MermaidAsset -Path $mermaidPath
Write-OptionalLlvmReadobjConfirmation -Path $webview2DllPath
if (-not $VerifyOnly) {
    Write-PreviewManifest -Path $manifestPath -WebView2Info $webview2Info -MermaidInfo $mermaidInfo
    Write-Output "[OK] manifest written: $manifestPath"
}
Assert-PreviewManifest -Path $manifestPath -WebView2Info $webview2Info -MermaidInfo $mermaidInfo

Write-Output "[OK] WebView2Loader.dll: $($webview2Info.SizeBytes) bytes, sha256=$($webview2Info.Sha256), machine=$($webview2Info.Machine), signature=$($webview2Info.AuthenticodeStatus), export=$($webview2Info.RequiredExport)"
Write-Output "[OK] mermaid.min.js: $($mermaidInfo.SizeBytes) bytes, sha256=$($mermaidInfo.Sha256)"
Write-Output "[OK] MANIFEST.json verified: $manifestPath"
