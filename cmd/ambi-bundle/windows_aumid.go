package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

const maxWindowsAUMIDLen = 128

// checkWindowsID validates a Windows Application User Model ID / bundle ID.
// Windows caps AppUserModelIDs at 128 characters and unpackaged registry/manifest
// consumers reject spaces, slashes, quotes, reserved device names, and control
// characters.
func checkWindowsID(id string) error {
	if id == "" {
		return nil
	}
	if len(id) > maxWindowsAUMIDLen {
		return fmt.Errorf("-id %q exceeds Windows 128-character AUMID limit (%d)", id, len(id))
	}
	if strings.HasSuffix(id, ".") || strings.Contains(id, "..") {
		return fmt.Errorf("invalid Windows -id %q: empty segment", id)
	}
	for i, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("invalid Windows -id %q: whitespace or control characters are not allowed", id)
		}
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return fmt.Errorf("invalid Windows -id %q: must start with an ASCII letter or digit", id)
		}
		if isAlphaNum || r == '.' || r == '-' || r == '_' {
			continue
		}
		return fmt.Errorf("invalid Windows -id %q: unsupported character %q (use ASCII letters, digits, '.', '-', or '_')", id, r)
	}
	if err := checkReservedWindowsDeviceName(id); err != nil {
		return fmt.Errorf("invalid Windows -id %q: %w", id, err)
	}
	return nil
}

// windowsAUMIDInstallerScript renders a self-contained PowerShell script that
// registers the app's AUMID in both a Start Menu shortcut (.lnk
// System.AppUserModel.ID property) and HKCU\Software\Classes\AppUserModelId\<id>
// so unpackaged zips receive Windows 10/11 Action Center toast notifications
// and taskbar grouping (ADR-077 / ADR-079).
//
// DisplayName and ExeName are passed strictly as UTF-8 Base64 data payloads so
// arbitrary Unicode punctuation (such as U+2018/U+2019 smart quotes) cannot
// alter PowerShell string delimiters, and the Start Menu shortcut file name is
// derived solely from the validated AppID.
func windowsAUMIDInstallerScript(s spec) ([]byte, error) {
	if s.ID == "" {
		return nil, errors.New("cannot generate AUMID installer script without -id")
	}
	if err := checkWindowsID(s.ID); err != nil {
		return nil, err
	}
	if err := validatePathComponent("-exe", s.Exe, true); err != nil {
		return nil, err
	}
	if err := checkWindowsNames(s.Exe, "1.0.0"); err != nil {
		return nil, err
	}
	displayName := s.Name
	if displayName == "" {
		displayName = s.Exe
	}
	displayNameB64 := base64.StdEncoding.EncodeToString([]byte(displayName))
	exeNameB64 := base64.StdEncoding.EncodeToString([]byte(s.Exe + ".exe"))
	idHash := sha256.Sum256([]byte(strings.ToLower(s.ID)))
	lockFileName := "aumid-" + hex.EncodeToString(idHash[:8]) + ".lock"

	script := fmt.Sprintf(`param(
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'
$AppID = '%s'
if ($AppID -cnotmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\z' -or $AppID.EndsWith('.') -or $AppID -match '\.\.') {
    throw "Invalid AppUserModelID: $AppID"
}
$IdBase = (($AppID -split '\.', 2)[0]).TrimEnd(' ').ToUpperInvariant()
if ($IdBase -in @('CON', 'NUL', 'AUX', 'PRN', 'CONIN$', 'CONOUT$') -or $IdBase -match '^(COM|LPT)[1-9\u00B9\u00B2\u00B3]\z') {
    throw "Reserved Windows device name in AppUserModelID: $AppID"
}
$DisplayName = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('%s'))
$ExeName = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('%s'))
if ([string]::IsNullOrWhiteSpace($ExeName) -or $ExeName.IndexOfAny([char[]]@('\', '/', ':')) -ge 0 -or $ExeName.Contains('..') -or ([System.IO.Path]::GetFileName($ExeName) -ne $ExeName)) {
    throw "Invalid executable name"
}

$RootDir = [System.IO.Path]::GetFullPath($PSScriptRoot)
$ExePath = [System.IO.Path]::GetFullPath((Join-Path $RootDir $ExeName))
$ExpectedRootPrefix = $RootDir.TrimEnd('\', '/') + [System.IO.Path]::DirectorySeparatorChar
if (-not $ExePath.StartsWith($ExpectedRootPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw "Executable path escapes application directory: $ExePath"
}

$ProgramsDir = [System.IO.Path]::GetFullPath([Environment]::GetFolderPath('Programs'))
if ([string]::IsNullOrWhiteSpace($ProgramsDir)) {
    throw "Start Menu Programs directory could not be resolved"
}
$ShortcutName = "$AppID.lnk"
$ShortcutPath = [System.IO.Path]::GetFullPath((Join-Path $ProgramsDir $ShortcutName))
$NormalizedProgramsDir = $ProgramsDir.TrimEnd('\', '/')
if (-not [string]::Equals([System.IO.Path]::GetDirectoryName($ShortcutPath), $NormalizedProgramsDir, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw "Shortcut path escapes Start Menu Programs directory: $ShortcutPath"
}

$RegBase = 'HKCU:\Software\Classes\AppUserModelId'
$RegPath = Join-Path $RegBase $AppID
if (-not $RegPath.StartsWith(($RegBase + '\'), [System.StringComparison]::OrdinalIgnoreCase) -or -not [string]::Equals((Split-Path -Path $RegPath -Parent), $RegBase, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw "Registry path escapes AppUserModelId root: $RegPath"
}

function Initialize-AmbiShellLinkAumid {
    if (-not ('AmbiShellLinkAumid' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class AmbiShellLinkAumid {
    [StructLayout(LayoutKind.Sequential, Pack = 4)]
    private struct PropertyKey {
        public Guid Fmtid;
        public uint Pid;
    }

    [StructLayout(LayoutKind.Explicit, Size = 24)]
    private struct PropVariant : IDisposable {
        [FieldOffset(0)] public ushort vt;
        [FieldOffset(8)] public IntPtr pwszVal;
        [FieldOffset(16)] public IntPtr pad;
        public void Dispose() {
            PropVariantClear(ref this);
        }
    }

    [DllImport("ole32.dll")]
    private static extern int PropVariantClear(ref PropVariant pvar);

    [ComImport, Guid("00021401-0000-0000-C000-000000000046")]
    private class ShellLink {}

    [ComImport, InterfaceType(ComInterfaceType.InterfaceIsIUnknown), Guid("0000010b-0000-0000-C000-000000000046")]
    private interface IPersistFile {
        void GetClassID(out Guid pClassID);
        [PreserveSig] int IsDirty();
        void Load([MarshalAs(UnmanagedType.LPWStr)] string pszFileName, uint dwMode);
        void Save([MarshalAs(UnmanagedType.LPWStr)] string pszFileName, [MarshalAs(UnmanagedType.Bool)] bool fRemember);
        void SaveCompleted([MarshalAs(UnmanagedType.LPWStr)] string pszFileName);
        void GetCurFile([MarshalAs(UnmanagedType.LPWStr)] out string ppszFileName);
    }

    [ComImport, InterfaceType(ComInterfaceType.InterfaceIsIUnknown), Guid("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99")]
    private interface IPropertyStore {
        [PreserveSig] uint GetCount(out uint cProps);
        [PreserveSig] uint GetAt(uint iProp, out PropertyKey pkey);
        [PreserveSig] uint GetValue(ref PropertyKey key, out PropVariant pv);
        [PreserveSig] uint SetValue(ref PropertyKey key, ref PropVariant pv);
        [PreserveSig] uint Commit();
    }

    public static void SetAumid(string shortcutPath, string aumid) {
        var link = (IPersistFile)new ShellLink();
        link.Load(shortcutPath, 2); // STGM_READWRITE
        var store = (IPropertyStore)link;
        var key = new PropertyKey { Fmtid = new Guid("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"), Pid = 5 };
        var pv = new PropVariant { vt = 31, pwszVal = Marshal.StringToCoTaskMemUni(aumid) }; // VT_LPWSTR
        try {
            Marshal.ThrowExceptionForHR((int)store.SetValue(ref key, ref pv));
            Marshal.ThrowExceptionForHR((int)store.Commit());
        } finally {
            pv.Dispose();
        }
        link.Save(shortcutPath, true);
    }

    public static string GetAumid(string shortcutPath) {
        var link = (IPersistFile)new ShellLink();
        link.Load(shortcutPath, 0); // STGM_READ
        var store = (IPropertyStore)link;
        var key = new PropertyKey { Fmtid = new Guid("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"), Pid = 5 };
        var pv = new PropVariant();
        uint hr = store.GetValue(ref key, out pv);
        try {
            if (hr != 0 || pv.vt != 31 || pv.pwszVal == IntPtr.Zero) {
                return string.Empty;
            }
            return Marshal.PtrToStringUni(pv.pwszVal) ?? string.Empty;
        } finally {
            pv.Dispose();
        }
    }
}
'@
    }
}

function Test-AmbiOwnedExePath([string]$Candidate) {
    if ([string]::IsNullOrWhiteSpace($Candidate)) {
        return $false
    }
    try {
        $Full = [System.IO.Path]::GetFullPath($Candidate.Trim())
    } catch {
        return $false
    }
    return [string]::Equals($Full, $ExePath, [System.StringComparison]::OrdinalIgnoreCase) -and
        $Full.StartsWith($ExpectedRootPrefix, [System.StringComparison]::OrdinalIgnoreCase)
}

$LockDir = [Environment]::GetFolderPath('LocalApplicationData')
if ([string]::IsNullOrWhiteSpace($LockDir)) { throw "LocalApplicationData directory could not be resolved" }
$LockDir = [System.IO.Path]::GetFullPath((Join-Path $LockDir 'ambi-bundle'))
$Null = [System.IO.Directory]::CreateDirectory($LockDir)
if ((Get-Item -LiteralPath $LockDir -Force).Attributes -band [System.IO.FileAttributes]::ReparsePoint) { throw "Refusing reparse point lock directory: $LockDir" }
$LockPath = [System.IO.Path]::GetFullPath((Join-Path $LockDir '%s'))
$LockStream, $LockDeadline = $null, ([DateTime]::UtcNow.AddSeconds(30))
while ($null -eq $LockStream) {
    try { $LockStream = [System.IO.File]::Open($LockPath, [System.IO.FileMode]::OpenOrCreate, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None) }
    catch [System.IO.IOException] { if ([DateTime]::UtcNow -ge $LockDeadline) { throw "Timed out waiting for AUMID lock: $LockPath" }; Start-Sleep -Milliseconds 50 }
}
try {
    if ($Uninstall) {
        $ShortcutExists = Test-Path -LiteralPath $ShortcutPath
        $OwnShortcut = -not $ShortcutExists
        if ($ShortcutExists) {
            $ShortcutItem = Get-Item -LiteralPath $ShortcutPath -Force
            if (($ShortcutItem.Attributes -band [System.IO.FileAttributes]::Directory) -or ($ShortcutItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint)) {
                throw "Refusing to remove non-regular shortcut target: $ShortcutPath"
            }
            Initialize-AmbiShellLinkAumid
            $ExistingShortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($ShortcutPath)
            $OwnShortcut = (Test-AmbiOwnedExePath $ExistingShortcut.TargetPath) -and [string]::Equals([AmbiShellLinkAumid]::GetAumid($ShortcutPath), $AppID, [System.StringComparison]::Ordinal)
        }
        $RegExists = Test-Path -LiteralPath $RegPath
        $OwnReg = -not $RegExists
        if ($RegExists) {
            $RegProps = Get-ItemProperty -LiteralPath $RegPath -ErrorAction SilentlyContinue
            if ($RegProps -and $RegProps.PSObject.Properties['IconUri'] -and -not [string]::IsNullOrWhiteSpace($RegProps.IconUri)) {
                $OwnReg = Test-AmbiOwnedExePath ($RegProps.IconUri -replace ',[^,]*$', '')
            }
        }
        if ($OwnShortcut -and $OwnReg) {
            if ($ShortcutExists) { Remove-Item -LiteralPath $ShortcutPath -Force }
            if ($RegExists) { Remove-Item -LiteralPath $RegPath -Recurse -Force }
        } else {
            Write-Warning "AppUserModelId registration belongs to another installation or could not be verified; preserving shortcut and registry entries."
        }
        return
    }
    if (-not (Test-Path -LiteralPath $ExePath -PathType Leaf)) { throw "Executable not found: $ExePath" }
    New-Item -Path $RegPath -Force | Out-Null
    New-ItemProperty -Path $RegPath -Name 'DisplayName' -Value $DisplayName -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $RegPath -Name 'IconUri' -Value "$ExePath,0" -PropertyType String -Force | Out-Null
    $Shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($ShortcutPath)
    $Shortcut.TargetPath = $ExePath
    $Shortcut.WorkingDirectory = $RootDir
    $Shortcut.IconLocation = "$ExePath,0"
    $Shortcut.Save()
    Initialize-AmbiShellLinkAumid
    [AmbiShellLinkAumid]::SetAumid($ShortcutPath, $AppID)
} finally {
    if ($null -ne $LockStream) { $LockStream.Dispose() }
}
`, s.ID, displayNameB64, exeNameB64, lockFileName)
	return []byte(script), nil
}
