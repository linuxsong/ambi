param(
    [string]$EmitCandidate = "",
    [switch]$Check,
    [switch]$Update
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

if ([string]::IsNullOrEmpty($EmitCandidate) -and -not $Check -and -not $Update) {
    throw "Specify at least one of -EmitCandidate <path>, -Check, or -Update"
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$snapshotPath = Join-Path $scriptDir "abi_oracle_snapshot.json"
$cSrc = Join-Path $scriptDir "d3d11_abi_oracle.c"
$cppSrc = Join-Path $scriptDir "dcomp_abi_oracle.cpp"

function Find-VcVarsAll {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} "Microsoft Visual Studio\Installer\vswhere.exe"
    if (Test-Path $vswhere) {
        $installPath = & $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | Select-Object -First 1
        if ($installPath) {
            $cand = Join-Path $installPath "VC\Auxiliary\Build\vcvarsall.bat"
            if (Test-Path $cand) {
                return $cand
            }
        }
    }
    foreach ($root in @("C:\Program Files\Microsoft Visual Studio", "C:\Program Files (x86)\Microsoft Visual Studio")) {
        if (-not (Test-Path $root)) { continue }
        $found = Get-ChildItem -Path $root -Filter "vcvarsall.bat" -Recurse -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($found) {
            return $found.FullName
        }
    }
    throw "Could not locate vcvarsall.bat via vswhere.exe or standard Visual Studio directories"
}

function Invoke-CmdChecked([string]$CommandLine) {
    $out = & cmd.exe /d /s /c "$CommandLine" 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "Command failed (exit $LASTEXITCODE): $CommandLine`n$($out -join "`n")"
    }
    return $out
}

function ConvertTo-SortedOrderedMap($Obj) {
    $result = [ordered]@{}
    $props = $Obj.PSObject.Properties | Sort-Object Name
    foreach ($p in $props) {
        $result[$p.Name] = $p.Value
    }
    return $result
}

function Assert-JsonEqual([string]$Label, $Got, $Want) {
    if ($null -eq $Got -and $null -eq $Want) { return }
    if ($null -eq $Got -or $null -eq $Want) {
        throw "$Label mismatch: got '$Got' want '$Want'"
    }
    if ($Got -is [System.Management.Automation.PSCustomObject] -and $Want -is [System.Management.Automation.PSCustomObject]) {
        $gotNames = @($Got.PSObject.Properties.Name | Sort-Object)
        $wantNames = @($Want.PSObject.Properties.Name | Sort-Object)
        if (($gotNames -join ",") -ne ($wantNames -join ",")) {
            throw "$Label keys mismatch: got [$($gotNames -join ', ')] want [$($wantNames -join ', ')]"
        }
        foreach ($n in $wantNames) {
            Assert-JsonEqual "$Label.$n" $Got.$n $Want.$n
        }
        return
    }
    if ("$Got" -cne "$Want") {
        throw "$Label mismatch: got '$Got' want '$Want'"
    }
}

$vcVars = Find-VcVarsAll
$workDir = Join-Path ([System.IO.Path]::GetTempPath()) ("d3d11-abi-oracle-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $workDir | Out-Null

try {
    $d3dExe = Join-Path $workDir "d3d11_abi_oracle.exe"
    $dcompExe = Join-Path $workDir "dcomp_abi_oracle.exe"
    $d3dX64Obj = Join-Path $workDir "d3d11_abi_oracle_x64.obj"
    $dcompX64Obj = Join-Path $workDir "dcomp_abi_oracle_x64.obj"
    $d3dArmObj = Join-Path $workDir "d3d11_abi_oracle_arm64.obj"
    $dcompArmObj = Join-Path $workDir "dcomp_abi_oracle_arm64.obj"

    Write-Host "Using vcvarsall: $vcVars"

    # Build and run x64 oracles with explicit library links (no INITGUID) and /Fo into $workDir.
    $x64Cmd = "`"$vcVars`" x64 >nul && cl.exe /nologo /W4 /std:c11 `"$cSrc`" /Fo:`"$d3dX64Obj`" /Fe:`"$d3dExe`" /link dxguid.lib uuid.lib && cl.exe /nologo /W4 /std:c++17 /EHsc `"$cppSrc`" /Fo:`"$dcompX64Obj`" /Fe:`"$dcompExe`" /link dcomp.lib uuid.lib"
    Invoke-CmdChecked $x64Cmd | Write-Host

    # Cross-compile for ARM64 (/c only) to enforce all static_assert and signature checks.
    $arm64Cmd = "`"$vcVars`" amd64_arm64 >nul && cl.exe /nologo /W4 /std:c11 /c `"$cSrc`" /Fo:`"$d3dArmObj`" && cl.exe /nologo /W4 /std:c++17 /EHsc /c `"$cppSrc`" /Fo:`"$dcompArmObj`""
    Invoke-CmdChecked $arm64Cmd | Write-Host

    $envInfoRaw = Invoke-CmdChecked "`"$vcVars`" x64 >nul && set VCToolsVersion && set WindowsSDKVersion"
    $msvcVersion = ""
    $sdkVersion = ""
    foreach ($line in $envInfoRaw) {
        if ($line -match '^VCToolsVersion=(.+)$') { $msvcVersion = $Matches[1].Trim() }
        if ($line -match '^WindowsSDKVersion=(.+)$') { $sdkVersion = $Matches[1].Trim().TrimEnd('\') }
    }
    if ([string]::IsNullOrWhiteSpace($msvcVersion)) {
        throw "Failed to detect non-empty VCToolsVersion from vcvarsall environment"
    }
    if ([string]::IsNullOrWhiteSpace($sdkVersion)) {
        throw "Failed to detect non-empty WindowsSDKVersion from vcvarsall environment"
    }

    $d3dJson = (& $d3dExe | Out-String) | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) { throw "d3d11_abi_oracle.exe failed with exit $LASTEXITCODE" }
    $dcompJson = (& $dcompExe | Out-String) | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) { throw "dcomp_abi_oracle.exe failed with exit $LASTEXITCODE" }

    $slots = @{}
    foreach ($p in $d3dJson.slots.PSObject.Properties) { $slots[$p.Name] = [int]$p.Value }
    foreach ($p in $dcompJson.slots.PSObject.Properties) { $slots[$p.Name] = [int]$p.Value }
    $orderedSlots = [ordered]@{}
    foreach ($k in ($slots.Keys | Sort-Object)) { $orderedSlots[$k] = $slots[$k] }

    $orderedStructs = [ordered]@{}
    foreach ($k in ($d3dJson.structs.PSObject.Properties.Name | Sort-Object)) {
        $st = $d3dJson.structs.$k
        $orderedStructs[$k] = [ordered]@{
            size    = [int]$st.size
            offsets = (ConvertTo-SortedOrderedMap $st.offsets)
        }
    }

    $iids = @{}
    foreach ($p in $d3dJson.iids.PSObject.Properties) { $iids[$p.Name] = "$($p.Value)".ToLowerInvariant() }
    foreach ($p in $dcompJson.iids.PSObject.Properties) { $iids[$p.Name] = "$($p.Value)".ToLowerInvariant() }
    $orderedIIDs = [ordered]@{}
    foreach ($k in ($iids.Keys | Sort-Object)) { $orderedIIDs[$k] = $iids[$k] }

    $orderedConstants = [ordered]@{}
    foreach ($k in ($d3dJson.constants.PSObject.Properties.Name | Sort-Object)) {
        $orderedConstants[$k] = [uint64]$d3dJson.constants.$k
    }

    $candidate = [ordered]@{
        schema_version = 1
        oracle_status  = "msvc_verified"
        msvc_version   = $msvcVersion
        sdk_version    = $sdkVersion
        pointer_size   = [int]$d3dJson.pointer_size
        slots          = $orderedSlots
        structs        = $orderedStructs
        iids           = $orderedIIDs
        constants      = $orderedConstants
    }

    $candidateJsonText = ($candidate | ConvertTo-Json -Depth 10) + "`n"

    if (-not [string]::IsNullOrEmpty($EmitCandidate)) {
        $candFull = [System.IO.Path]::GetFullPath($EmitCandidate)
        $candParent = Split-Path -Parent $candFull
        if ($candParent -and -not (Test-Path $candParent)) {
            New-Item -ItemType Directory -Path $candParent | Out-Null
        }
        [System.IO.File]::WriteAllText($candFull, $candidateJsonText, [System.Text.UTF8Encoding]::new($false))
        Write-Host "Wrote ABI oracle candidate to $candFull"
    }

    if ($Update) {
        [System.IO.File]::WriteAllText($snapshotPath, $candidateJsonText, [System.Text.UTF8Encoding]::new($false))
        Write-Host "Updated ABI oracle snapshot at $snapshotPath"
    }

    if ($Check) {
        if (-not (Test-Path $snapshotPath)) {
            throw "Missing snapshot file: $snapshotPath"
        }
        $snap = (Get-Content -Raw -Path $snapshotPath) | ConvertFrom-Json
        if ($snap.oracle_status -cne "msvc_verified") {
            throw "Snapshot oracle_status is '$($snap.oracle_status)'; must be 'msvc_verified'"
        }
        if ([string]::IsNullOrWhiteSpace($snap.msvc_version)) {
            throw "Snapshot msvc_version must be non-empty"
        }
        if ([string]::IsNullOrWhiteSpace($snap.sdk_version)) {
            throw "Snapshot sdk_version must be non-empty"
        }
        $candObj = $candidateJsonText | ConvertFrom-Json
        Assert-JsonEqual "schema_version" $candObj.schema_version $snap.schema_version
        Assert-JsonEqual "pointer_size" $candObj.pointer_size $snap.pointer_size
        Assert-JsonEqual "slots" $candObj.slots $snap.slots
        Assert-JsonEqual "structs" $candObj.structs $snap.structs
        Assert-JsonEqual "iids" $candObj.iids $snap.iids
        Assert-JsonEqual "constants" $candObj.constants $snap.constants
        Write-Host "ABI oracle snapshot verified against MSVC x64 + amd64_arm64 ($msvcVersion / SDK $sdkVersion)"
    }
}
finally {
    if (Test-Path $workDir) {
        Remove-Item -Recurse -Force $workDir -ErrorAction SilentlyContinue
    }
}
