package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

func windowsBuildFixture(t *testing.T) spec {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("cross-packaging needs the host Go toolchain")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOWORK", "off")
	for name, data := range map[string]string{
		"go.mod":          "module github.com/linuxsong/ambi\n\ngo 1.22\n",
		"main.go":         "package main\nfunc main() {}\n",
		"wgpu_native.dll": "wgpu fixture", "WebView2Loader.dll": "loader fixture",
		"accesskit.dll":          "accesskit fixture",
		"VERSION":                "0.23.2\n",
		"LICENSE":                "ambi license fixture",
		"THIRD_PARTY_NOTICES.md": "Third-party project fixture\n\n## Test-only material\n\nTest-only data fixture\n",
		"LICENSE.MIT":            "MIT fixture", "LICENSE.APACHE": "Apache fixture",
		"LICENSE-MIT":      "AccessKit MIT fixture",
		"LICENSE-APACHE":   "AccessKit Apache fixture",
		"LICENSE.chromium": "AccessKit Chromium fixture",
		"LICENSE.txt":      "SDK license fixture", "NOTICE.txt": "SDK notice fixture",
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return spec{Target: "windows/amd64", Exe: "demo", Name: "示例 App", Description: "A packaged app",
		Version: "1.2.3-rc.1+build.7", BuildNumber: 7, Icon: writePNG(t, 32, 32), WGPU: filepath.Join(dir, "wgpu_native.dll"),
		WebView2: filepath.Join(dir, "WebView2Loader.dll"), AccessKit: filepath.Join(dir, "accesskit.dll"),
		Out: t.TempDir(), wgpuDir: dir, accessKitDir: dir}
}

func TestWindowsCrossPackage(t *testing.T) {
	s := windowsBuildFixture(t)
	for _, flags := range []string{"-s -w", "", "-H=windows", "other.example/main=-s -w"} {
		out, err := buildBundle(s, ".", flags, t.TempDir())
		if err != nil {
			t.Fatalf("linker flags %q: %v", flags, err)
		}
		if len(out) != 1 || filepath.Base(out[0]) != "demo-1.2.3-rc.1+build.7-windows-amd64.zip" {
			t.Fatalf("outputs %q", out)
		}
		checkWindowsArchive(t, out[0], s, flags != "-s -w")
		if _, err := os.Stat(windowsObjectName); !os.IsNotExist(err) {
			t.Fatalf("temporary .syso after successful build: %v", err)
		}
	}
}

func TestWindowsBundleWithoutWebView2(t *testing.T) {
	s := windowsBuildFixture(t)
	// Verify the linked value in the stripped executable as well as the zip contents.
	dir := filepath.Join("internal", "platform", "win32")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "loader.go"), []byte(`package win32
var webView2DisabledByBundle string
var Sentinel = struct {
	Magic [16]byte
	Val *string
}{
	[16]byte{'A','M','B','I','_','W','V','_','S','E','N','T','I','N','E','L'},
	&webView2DisabledByBundle,
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("main.go", []byte(`package main
import "github.com/linuxsong/ambi/internal/platform/win32"
func main() { println(win32.Sentinel.Magic[:], *win32.Sentinel.Val) }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.WebView2); err != nil {
		t.Fatal(err)
	}
	s.WebView2 = ""
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "WebView2Loader.dll not found") {
		t.Fatalf("default bundle without the loader: %v", err)
	}
	s.WithoutWebView2 = true
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	out, err := buildBundle(s, ".", "-s -w", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(out[0])
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	exe, err := fs.ReadFile(z, "demo/demo.exe")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readPESentinelString(exe, []byte("AMBI_WV_SENTINEL")); err != nil || got != "1" {
		t.Fatalf("PE webView2DisabledByBundle = (%q, %v), want (\"1\", nil)", got, err)
	}
	if _, err := z.Open("demo/WebView2Loader.dll"); !os.IsNotExist(err) {
		t.Errorf("zip contains the omitted loader: %v", err)
	}
	file, err := z.Open("demo/THIRD-PARTY-NOTICES.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	notices, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(notices, []byte("MIT fixture")) || bytes.Contains(notices, []byte("Microsoft.Web.WebView2")) {
		t.Errorf("unexpected notices: %s", notices)
	}
}

func TestWindowsLDFlags(t *testing.T) {
	const disableWebView2 = "-X github.com/linuxsong/ambi/internal/platform/win32.webView2DisabledByBundle=1"
	withoutAK := spec{WithoutAccessKit: true}
	withoutBoth := spec{WithoutAccessKit: true, WithoutWebView2: true}
	cases := []struct {
		name string
		base string
		s    spec
		want []string
	}{
		{"empty-with-ak", "", spec{}, []string{"-H=windowsgui"}},
		{"empty-without-ak", "", withoutAK, []string{"-H=windowsgui " + accessKitDisabledLDFlag}},
		{"strip-with-ak", "-s -w", spec{}, []string{"-s -w -H=windowsgui"}},
		{"strip-without-ak", "-s -w", withoutAK, []string{"-s -w -H=windowsgui " + accessKitDisabledLDFlag}},
		{"override-console-without-ak", "-H=windows", withoutAK, []string{"-H=windows -H=windowsgui " + accessKitDisabledLDFlag}},
		{"pattern-with-ak", "other.example/main=-s -w", spec{}, []string{"-H=windowsgui", "other.example/main=-s -w -H=windowsgui"}},
		{"pattern-without-ak", "other.example/main=-s -w", withoutAK, []string{
			"-H=windowsgui " + accessKitDisabledLDFlag,
			"other.example/main=-s -w -H=windowsgui " + accessKitDisabledLDFlag,
		}},
		{"without-webview2", "-s -w", spec{WithoutWebView2: true}, []string{"-s -w -H=windowsgui " + disableWebView2}},
		{"pattern-without-both", "other.example/main=-s -w", withoutBoth, []string{
			"-H=windowsgui " + accessKitDisabledLDFlag + " " + disableWebView2,
			"other.example/main=-s -w -H=windowsgui " + accessKitDisabledLDFlag + " " + disableWebView2,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowsLDFlags(tc.base, tc.s); !slices.Equal(got, tc.want) {
				t.Fatalf("windowsLDFlags(%q) = %#v, want %#v", tc.base, got, tc.want)
			}
		})
	}
}

// readPESentinelString reads the linked Go string pointed to by the fixture's
// Sentinel struct (16-byte magic followed by *string) directly from the PE
// image sections, working even when -s -w and -trimpath strip symbols and
// -ldflags from Go build info.
func readPESentinelString(exeBytes []byte, magic []byte) (string, error) {
	f, err := pe.NewFile(bytes.NewReader(exeBytes))
	if err != nil {
		return "", err
	}
	defer f.Close()
	opt, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return "", fmt.Errorf("not a PE64 image")
	}
	imageBase := opt.ImageBase
	type secData struct {
		start uint64
		end   uint64
		data  []byte
	}
	secs := make([]secData, 0, len(f.Sections))
	for _, sec := range f.Sections {
		data, err := sec.Data()
		if err != nil {
			return "", err
		}
		start := imageBase + uint64(sec.VirtualAddress)
		span := max(uint64(sec.VirtualSize), uint64(len(data)))
		secs = append(secs, secData{start: start, end: start + span, data: data})
	}
	readVA := func(va uint64, n uint64) ([]byte, bool) {
		for _, s := range secs {
			if va >= s.start && va <= s.end && n <= s.end-va {
				off := va - s.start
				out := make([]byte, n)
				if off < uint64(len(s.data)) {
					copy(out, s.data[off:min(uint64(len(s.data)), off+n)])
				}
				return out, true
			}
		}
		return nil, false
	}
	for _, s := range secs {
		for off := 0; off+len(magic)+8 <= len(s.data); {
			idx := bytes.Index(s.data[off:], magic)
			if idx < 0 {
				break
			}
			pos := off + idx
			off = pos + 1
			if pos+len(magic)+8 > len(s.data) {
				break
			}
			strHeaderVA := binary.LittleEndian.Uint64(s.data[pos+len(magic) : pos+len(magic)+8])
			hdr, ok := readVA(strHeaderVA, 16)
			if !ok {
				continue
			}
			strPtr := binary.LittleEndian.Uint64(hdr[0:8])
			strLen := binary.LittleEndian.Uint64(hdr[8:16])
			if strLen == 0 {
				if strPtr != 0 {
					continue
				}
				return "", nil
			}
			if strLen > 256 {
				continue
			}
			raw, ok := readVA(strPtr, strLen)
			if !ok {
				continue
			}
			return string(raw), nil
		}
	}
	return "", fmt.Errorf("sentinel %q not found in PE sections", magic)
}

func TestWindowsBundleWithoutAccessKit(t *testing.T) {
	s := windowsBuildFixture(t)
	// Wire a minimal accesskit package in the fixture module with a linked
	// sentinel pointing to disabledByBundle so we can verify directly in the
	// final PE image (even under -s -w -trimpath) that -H=windowsgui and
	// -X github.com/linuxsong/ambi/internal/platform/accesskit.disabledByBundle=1
	// both took effect.
	akPkgDir := filepath.Join("internal", "platform", "accesskit")
	if err := os.MkdirAll(akPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinelMagic := []byte("AMBI_AK_SENTINEL")
	if err := os.WriteFile(filepath.Join(akPkgDir, "disabled.go"), []byte(
		"package accesskit\n"+
			"var disabledByBundle string\n"+
			"var Sentinel = struct {\n"+
			"\tMagic [16]byte\n"+
			"\tVal   *string\n"+
			"}{\n"+
			"\tMagic: [16]byte{'A','M','B','I','_','A','K','_','S','E','N','T','I','N','E','L'},\n"+
			"\tVal:   &disabledByBundle,\n"+
			"}\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("main.go", []byte(
		"package main\nimport (\n\t\"os\"\n\t\"github.com/linuxsong/ambi/internal/platform/accesskit\"\n)\nfunc main() {\n\tos.Stdout.Write(accesskit.Sentinel.Magic[:])\n\tos.Stdout.WriteString(*accesskit.Sentinel.Val)\n}\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	readZipFile := func(archive, name string) (map[string][]byte, []byte) {
		t.Helper()
		z, err := zip.OpenReader(archive)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		files := make(map[string][]byte)
		for _, f := range z.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			files[f.Name], err = io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
		return files, files[name]
	}

	// Control build with AccessKit enabled: disabledByBundle must remain "".
	ctrlOut, err := buildBundle(s, ".", "-s -w", t.TempDir())
	if err != nil {
		t.Fatalf("control Windows build with AccessKit: %v", err)
	}
	_, ctrlExe := readZipFile(ctrlOut[0], "demo/demo.exe")
	if got, err := readPESentinelString(ctrlExe, sentinelMagic); err != nil || got != "" {
		t.Fatalf("control PE disabledByBundle = (%q, %v), want (\"\", nil)", got, err)
	}

	if err := os.Remove(s.AccessKit); err != nil {
		t.Fatal(err)
	}
	s.AccessKit = ""
	s.accessKitDir = ""
	t.Setenv("AMBI_ACCESSKIT_LIB", "")
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "AccessKit library not found") {
		t.Fatalf("default Windows bundle without AccessKit: %v", err)
	}
	s.WithoutAccessKit = true
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	for _, flags := range []string{"-s -w", "", "-H=windows", "other.example/main=-s -w", "github.com/linuxsong/ambi=-s -w"} {
		out, err := buildBundle(s, ".", flags, t.TempDir())
		if err != nil {
			t.Fatalf("without-accesskit flags %q: %v", flags, err)
		}
		files, exeBytes := readZipFile(out[0], "demo/demo.exe")
		for _, forbidden := range []string{"demo/accesskit.dll", "demo/accesskit.dll.VERSION"} {
			if _, ok := files[forbidden]; ok {
				t.Errorf("flags %q: zip unexpectedly contains %s", flags, forbidden)
			}
		}
		if bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte("AccessKit — LICENSE-MIT")) {
			t.Errorf("flags %q: notices unexpectedly include AccessKit license", flags)
		}
		exe, err := pe.NewFile(bytes.NewReader(exeBytes))
		if err != nil {
			t.Fatal(err)
		}
		opt, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
		exe.Close()
		if !ok || exe.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || opt.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
			t.Fatalf("flags %q: expected amd64 GUI subsystem", flags)
		}
		if got, err := readPESentinelString(exeBytes, sentinelMagic); err != nil || got != "1" {
			t.Fatalf("flags %q: PE linked disabledByBundle = (%q, %v), want (\"1\", nil)", flags, got, err)
		}
	}
}

func TestWindowsBundleRejectsEmptyAccessKitFileOrVersion(t *testing.T) {
	t.Run("empty-dll", func(t *testing.T) {
		s := windowsBuildFixture(t)
		if err := os.WriteFile(s.AccessKit, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := buildBundle(s, ".", "-s -w", t.TempDir()); err == nil || !strings.Contains(err.Error(), "empty distribution file") {
			t.Fatalf("expected empty distribution file error, got %v", err)
		}
	})
	t.Run("empty-version", func(t *testing.T) {
		s := windowsBuildFixture(t)
		if err := os.WriteFile(filepath.Join(s.accessKitDir, "VERSION"), []byte("   \n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := buildBundle(s, ".", "-s -w", t.TempDir()); err == nil || !strings.Contains(err.Error(), "empty AccessKit version") {
			t.Fatalf("expected empty version error, got %v", err)
		}
	})
	t.Run("staged-sidecar-version", func(t *testing.T) {
		s := windowsBuildFixture(t)
		if err := os.Remove(filepath.Join(s.accessKitDir, "VERSION")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.AccessKit+".VERSION", []byte("0.23.2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Simulate stagePinnedBundleComponent relocating s.AccessKit into a temp path while preserving accessKitSrc.
		staged := filepath.Join(t.TempDir(), "accesskit-staged")
		if err := os.WriteFile(staged, []byte("accesskit fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.accessKitSrc = s.AccessKit
		s.AccessKit = staged
		out, err := buildBundle(s, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		checkWindowsArchive(t, out[0], s, false)
	})
}

func checkWindowsArchive(t *testing.T, name string, s spec, debugInfo bool) {
	t.Helper()
	z, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var names []string
	files := make(map[string][]byte)
	for _, f := range z.File {
		names = append(names, f.Name)
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(names)
	want := []string{
		"demo/LICENSE",
		"demo/THIRD-PARTY-NOTICES.txt",
		"demo/WebView2Loader.dll",
		"demo/accesskit.dll",
		"demo/accesskit.dll.VERSION",
		"demo/demo.exe",
		"demo/wgpu_native.dll",
	}
	if !slices.Equal(names, want) || string(files["demo/LICENSE"]) != "ambi license fixture" ||
		string(files["demo/WebView2Loader.dll"]) != "loader fixture" ||
		string(files["demo/accesskit.dll"]) != "accesskit fixture" ||
		string(files["demo/accesskit.dll.VERSION"]) != "0.23.2\n" ||
		string(files["demo/wgpu_native.dll"]) != "wgpu fixture" {
		t.Fatalf("wrong distribution files: %v", names)
	}
	notices := files["demo/THIRD-PARTY-NOTICES.txt"]
	if bytes.Contains(notices, []byte("Test-only data fixture")) {
		t.Error("third-party notices include test-only data")
	}
	for _, notice := range []string{
		"Third-party project fixture",
		"MIT fixture",
		"Apache fixture",
		"AccessKit MIT fixture",
		"AccessKit Apache fixture",
		"AccessKit Chromium fixture",
		"SDK license fixture",
		"SDK notice fixture",
	} {
		if !bytes.Contains(notices, []byte(notice)) {
			t.Errorf("third-party notices missing %q", notice)
		}
	}
	exe, err := pe.NewFile(bytes.NewReader(files["demo/demo.exe"]))
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	opt, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || exe.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || opt.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatal("expected an amd64 Windows GUI executable")
	}
	if _, err := exe.DWARF(); (err == nil) != debugInfo {
		t.Fatalf("want debug information %t, DWARF error %v", debugInfo, err)
	}
	section := exe.Section(".rsrc")
	if section == nil || opt.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].VirtualAddress != section.VirtualAddress {
		t.Fatal("linked executable has no resource directory")
	}
	data, err := section.Data()
	if err != nil {
		t.Fatal(err)
	}
	assertWindowsResources(t, data, section.VirtualAddress, s)
}

func TestWindowsObjectOwnership(t *testing.T) {
	s := windowsBuildFixture(t)
	if err := os.WriteFile(windowsObjectName, []byte("owned by caller"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := buildBundle(s, ".", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("build with an existing %s: %v", windowsObjectName, err)
	}
	if data, err := os.ReadFile(windowsObjectName); err != nil || string(data) != "owned by caller" {
		t.Fatalf("changed existing %s", windowsObjectName)
	}
	if err := os.Remove(windowsObjectName); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(".", 0o555); err != nil {
			t.Fatal(err)
		}
		_, err := buildBundle(s, ".", "", t.TempDir())
		if restoreErr := os.Chmod(".", 0o755); restoreErr != nil {
			t.Fatal(restoreErr)
		}
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("read-only package: %v", err)
		}
	}
	if err := os.WriteFile("main.go", []byte("package main\nfunc main() { missing() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := buildBundle(s, ".", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "go build") {
		t.Fatalf("expected a compile error: %v", err)
	}
	if _, err := os.Stat(windowsObjectName); !os.IsNotExist(err) {
		t.Fatalf("temporary .syso after build failure: %v", err)
	}
}

func TestWindowsResourceConflicts(t *testing.T) {
	s := windowsBuildFixture(t)
	data, fixups := resourceSection([]resourceGroup{{kind: rtManifest, items: [][]byte{[]byte("<assembly/>")}}})
	resources := resourceCOFF(resourceMachines["amd64"], data, fixups)
	// Renaming the section and its symbol leaves an object without resources.
	plain := bytes.ReplaceAll(resourceCOFF(resourceMachines["amd64"], []byte("data"), nil), []byte(".rsrc\x00\x00\x00"), []byte(".rdata\x00\x00"))
	if err := os.Mkdir("dep", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"main.go":                      "package main\nimport _ \"github.com/linuxsong/ambi/dep\"\nfunc main() {}\n",
		filepath.Join("dep", "dep.go"): "package dep\n",
	} {
		if err := os.WriteFile(name, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		object string
		data   []byte
		want   string // empty when the build links
	}{
		{"app.syso", resources, "already contains Windows resources"},
		{filepath.Join("dep", "dep.syso"), resources, "package github.com/linuxsong/ambi/dep"},
		{"app_windows_arm64.syso", resources, ""}, // not part of a windows/amd64 build
		{"code.syso", plain, ""},
	} {
		if err := os.WriteFile(tc.object, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := buildBundle(s, ".", "", t.TempDir())
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("build with %s: %v", tc.object, err)
		}
		if err := os.Remove(tc.object); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWindowsAUMIDAndID(t *testing.T) {
	s := windowsBuildFixture(t)
	s.ID = "com.example.demo"
	s.Name = "Bob's Demo"
	s.Version = "1.2.3-rc.1"
	s.BuildNumber = 12
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	out, err := buildBundle(s, ".", "-s -w", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(out[0])
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()

	files := make(map[string][]byte)
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], err = io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
	}

	// Verify PE resources carry -id, -build-number, and VS_FF_PRERELEASE.
	exe, err := pe.NewFile(bytes.NewReader(files["demo/demo.exe"]))
	if err != nil {
		t.Fatal(err)
	}
	rsrc, err := exe.Section(".rsrc").Data()
	if err != nil {
		t.Fatal(err)
	}
	assertWindowsResources(t, rsrc, exe.Section(".rsrc").VirtualAddress, s)

	// Verify Windows AUMID installer script (.lnk System.AppUserModel.ID + HKCU)
	// passes DisplayName and ExeName strictly as UTF-8 Base64 payloads and
	// derives the shortcut filename from validated $AppID.
	script := string(files["demo/install-aumid.ps1"])
	wantDisplayB64 := base64.StdEncoding.EncodeToString([]byte(s.Name))
	wantExeB64 := base64.StdEncoding.EncodeToString([]byte(s.Exe + ".exe"))
	for _, want := range []string{
		"$AppID = 'com.example.demo'",
		"FromBase64String('" + wantDisplayB64 + "')",
		"FromBase64String('" + wantExeB64 + "')",
		`$ShortcutName = "$AppID.lnk"`,
		"GetDirectoryName($ShortcutPath)",
		"ReparsePoint",
		`HKCU:\Software\Classes\AppUserModelId`,
		"9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3",
		"[StructLayout(LayoutKind.Explicit, Size = 24)]",
		"[FieldOffset(16)] public IntPtr pad;",
		"if (-not ('AmbiShellLinkAumid' -as [type])) {",
		"[MarshalAs(UnmanagedType.Bool)] bool fRemember",
		"[PreserveSig] uint GetCount(out uint cProps);",
		"[PreserveSig] uint GetAt(uint iProp, out PropertyKey pkey);",
		"[PreserveSig] uint GetValue(ref PropertyKey key, out PropVariant pv);",
		"[PreserveSig] uint SetValue(ref PropertyKey key, ref PropVariant pv);",
		"[PreserveSig] uint Commit();",
		"[switch]$Uninstall",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install-aumid.ps1 missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "Bob''s Demo") {
		t.Fatalf("install-aumid.ps1 still embeds raw single-quote escaped display name:\n%s", script)
	}

	// Fallback toolchain notice must always be present even with a fixture THIRD_PARTY_NOTICES.md.
	notices := string(files["demo/THIRD-PARTY-NOTICES.txt"])
	for _, want := range []string{"GCC-exception-3.1", "ZPL-2.1", "winpthreads", "pp-rs"} {
		if !strings.Contains(notices, want) {
			t.Errorf("Windows THIRD-PARTY-NOTICES.txt missing %q", want)
		}
	}
}

func TestWindowsAUMIDPowerShellInjectionDefense(t *testing.T) {
	// Include Unicode smart single quotes (U+2018..U+201B), ASCII quotes,
	// PowerShell subexpressions, backticks, semicolons, and path traversal.
	evilDisplay := "App\u2018\u2019\u201a\u201b'\"`; Start-Process calc; $(whoami) ../../evil"
	s := spec{
		Target: "windows/amd64",
		Exe:    "demo",
		Name:   evilDisplay,
		ID:     "com.example.safe_app",
	}
	scriptBytes, err := windowsAUMIDInstallerScript(s)
	if err != nil {
		t.Fatalf("windowsAUMIDInstallerScript failed: %v", err)
	}
	script := string(scriptBytes)

	for _, forbidden := range []string{
		"Start-Process",
		"$(whoami)",
		"../../evil",
		"\u2018",
		"\u2019",
		"\u201a",
		"\u201b",
	} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("script leaked raw payload fragment %q:\n%s", forbidden, script)
		}
	}
	if !strings.Contains(script, `$ShortcutName = "$AppID.lnk"`) {
		t.Fatalf("shortcut name must derive from $AppID, got:\n%s", script)
	}

	// Verify Base64 payload decodes back to the exact original Unicode display name.
	re := regexp.MustCompile(`FromBase64String\('([A-Za-z0-9+/=]+)'\)`)
	matches := re.FindAllStringSubmatch(script, -1)
	if len(matches) < 2 {
		t.Fatalf("expected 2 Base64 payloads (DisplayName, ExeName), got %d", len(matches))
	}
	decodedDisplay, err := base64.StdEncoding.DecodeString(matches[0][1])
	if err != nil || string(decodedDisplay) != evilDisplay {
		t.Fatalf("decoded DisplayName = (%q, %v), want %q", decodedDisplay, err, evilDisplay)
	}
	decodedExe, err := base64.StdEncoding.DecodeString(matches[1][1])
	if err != nil || string(decodedExe) != "demo.exe" {
		t.Fatalf("decoded ExeName = (%q, %v), want %q", decodedExe, err, "demo.exe")
	}

	// Reserved Windows device names and leading non-alphanumeric IDs must be rejected symmetrically in Go and PowerShell.
	for _, badID := range []string{"NUL", "con.app", "COM1.demo", "../evil", "_example.app", "-example.app", "com.example.", "com..example"} {
		badSpec := s
		badSpec.ID = badID
		if _, err := windowsAUMIDInstallerScript(badSpec); err == nil {
			t.Errorf("expected rejection for unsafe Windows -id %q", badID)
		}
		if err := checkWindowsID(badID); err == nil {
			t.Errorf("checkWindowsID(%q) unexpectedly succeeded", badID)
		}
	}

	// Uninstall must hold per-user cross-session file lock and verify both shortcut and HKCU ownership before deleting either.
	for _, requiredOwnershipToken := range []string{
		`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\z`,
		"Reserved Windows device name in AppUserModelID",
		"GetFolderPath('LocalApplicationData')",
		"ambi-bundle",
		"aumid-",
		"[System.IO.File]::Open($LockPath, [System.IO.FileMode]::OpenOrCreate, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)",
		"GetAumid(",
		"Test-AmbiOwnedExePath",
		"$ExistingShortcut.TargetPath",
		"$RegProps.IconUri",
		"$OwnShortcut -and $OwnReg",
	} {
		if !strings.Contains(script, requiredOwnershipToken) {
			t.Errorf("uninstall script missing ownership guard %q", requiredOwnershipToken)
		}
	}
}

func TestBundleSidecarLicenseAndVersionVerification(t *testing.T) {
	sumHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}

	wgpuBin := []byte("wgpu-test-lib")
	mitBytes := []byte("wgpu-mit-license-exact")
	apacheBytes := []byte("wgpu-apache-license-exact")
	akBin := []byte("accesskit-test-lib")
	akMIT := []byte("ak-mit-exact")
	akApache := []byte("ak-apache-exact")
	akChromium := []byte("ak-chromium-exact")
	akVersion := []byte("0.23.2+ambi.1\n")

	origLookup := lookupPinnedPackage
	lookupPinnedPackage = func(component, target string) (nativedeps.Package, bool) {
		if component == nativedeps.ComponentWGPU {
			return nativedeps.Package{
				Component:     nativedeps.ComponentWGPU,
				Target:        target,
				Version:       "v29.0.1.1",
				PrimaryFile:   "libwgpu_native.so",
				PrimarySHA256: sumHex(wgpuBin),
				Files: []nativedeps.File{
					{Path: "libwgpu_native.so", SHA256: sumHex(wgpuBin), Size: int64(len(wgpuBin)), Executable: true},
					{Path: "LICENSE.MIT", SHA256: sumHex(mitBytes), Size: int64(len(mitBytes))},
					{Path: "LICENSE.APACHE", SHA256: sumHex(apacheBytes), Size: int64(len(apacheBytes))},
				},
			}, true
		}
		if component == nativedeps.ComponentAccessKit {
			return nativedeps.Package{
				Component:     nativedeps.ComponentAccessKit,
				Target:        target,
				Version:       "0.23.2+ambi.1",
				PrimaryFile:   "libaccesskit.so",
				PrimarySHA256: sumHex(akBin),
				Files: []nativedeps.File{
					{Path: "libaccesskit.so", SHA256: sumHex(akBin), Size: int64(len(akBin)), Executable: true},
					{Path: "LICENSE-MIT", SHA256: sumHex(akMIT), Size: int64(len(akMIT))},
					{Path: "LICENSE-APACHE", SHA256: sumHex(akApache), Size: int64(len(akApache))},
					{Path: "LICENSE.chromium", SHA256: sumHex(akChromium), Size: int64(len(akChromium))},
					{Path: "VERSION", SHA256: sumHex(akVersion), Size: int64(len(akVersion))},
				},
			}, true
		}
		return origLookup(component, target)
	}
	t.Cleanup(func() { lookupPinnedPackage = origLookup })

	t.Run("stages_and_snapshots_valid_sidecars_and_isolated_from_post_tamper", func(t *testing.T) {
		srcDir := t.TempDir()
		wgpuPath := filepath.Join(srcDir, "libwgpu_native.so")
		_ = os.WriteFile(wgpuPath, wgpuBin, 0o755)
		_ = os.WriteFile(filepath.Join(srcDir, "LICENSE.MIT"), mitBytes, 0o644)
		_ = os.WriteFile(filepath.Join(srcDir, "LICENSE.APACHE"), apacheBytes, 0o644)

		stageDir := t.TempDir()
		stagedLib, stagedDir, err := stagePinnedBundleComponent(nativedeps.ComponentWGPU, "linux/amd64", wgpuPath, stageDir)
		if err != nil {
			t.Fatalf("stagePinnedBundleComponent(wgpu) failed: %v", err)
		}
		// Tamper original files after staging; private snapshot must stay intact.
		_ = os.WriteFile(filepath.Join(srcDir, "LICENSE.MIT"), []byte("tampered"), 0o644)
		gotMIT, err := os.ReadFile(filepath.Join(stagedDir, "LICENSE.MIT"))
		if err != nil || !bytes.Equal(gotMIT, mitBytes) {
			t.Fatalf("staged LICENSE.MIT affected or missing: (%q, %v)", gotMIT, err)
		}
		gotLib, err := os.ReadFile(stagedLib)
		if err != nil || !bytes.Equal(gotLib, wgpuBin) {
			t.Fatalf("staged lib mismatch: (%q, %v)", gotLib, err)
		}

		// AccessKit with <lib>.VERSION sidecar also snapshots cleanly.
		akDir := t.TempDir()
		akPath := filepath.Join(akDir, "custom_ak.so")
		_ = os.WriteFile(akPath, akBin, 0o755)
		_ = os.WriteFile(filepath.Join(akDir, "LICENSE-MIT"), akMIT, 0o644)
		_ = os.WriteFile(filepath.Join(akDir, "LICENSE-APACHE"), akApache, 0o644)
		_ = os.WriteFile(filepath.Join(akDir, "LICENSE.chromium"), akChromium, 0o644)
		_ = os.WriteFile(akPath+".VERSION", akVersion, 0o644)

		_, akStagedDir, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", akPath, stageDir)
		if err != nil {
			t.Fatalf("stagePinnedBundleComponent(accesskit) failed: %v", err)
		}
		gotVer, err := os.ReadFile(filepath.Join(akStagedDir, "VERSION"))
		if err != nil || !bytes.Equal(gotVer, akVersion) {
			t.Fatalf("staged AccessKit VERSION = (%q, %v), want %q", gotVer, err, akVersion)
		}

		// When both files exist, only the library-specific version is authoritative.
		dirVersion := filepath.Join(akDir, "VERSION")
		wrong := []byte("0.99.9\n")
		if err := os.WriteFile(dirVersion, wrong, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", akPath, t.TempDir()); err != nil {
			t.Fatalf("valid library version overridden by directory version: %v", err)
		}
		if err := os.WriteFile(dirVersion, akVersion, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(akPath+".VERSION", wrong, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", akPath, t.TempDir()); err == nil ||
			!strings.Contains(err.Error(), "custom_ak.so.VERSION") || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("invalid library version with valid directory version: %v", err)
		}
	})

	t.Run("rejects_tampered_missing_or_symlink_sidecar_license_or_version", func(t *testing.T) {
		setupAK := func(t *testing.T) (string, string) {
			t.Helper()
			dir := t.TempDir()
			lib := filepath.Join(dir, "libaccesskit.so")
			_ = os.WriteFile(lib, akBin, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "LICENSE-MIT"), akMIT, 0o644)
			_ = os.WriteFile(filepath.Join(dir, "LICENSE-APACHE"), akApache, 0o644)
			_ = os.WriteFile(filepath.Join(dir, "LICENSE.chromium"), akChromium, 0o644)
			_ = os.WriteFile(filepath.Join(dir, "VERSION"), akVersion, 0o644)
			return dir, lib
		}

		// Tampered license text.
		dir1, lib1 := setupAK(t)
		_ = os.WriteFile(filepath.Join(dir1, "LICENSE-MIT"), []byte("tampered-mit"), 0o644)
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", lib1, t.TempDir()); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("expected SHA-256 mismatch for tampered license, got %v", err)
		}

		// Tampered VERSION.
		dir2, lib2 := setupAK(t)
		_ = os.WriteFile(filepath.Join(dir2, "VERSION"), []byte("0.99.9\n"), 0o644)
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", lib2, t.TempDir()); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("expected SHA-256 mismatch for tampered VERSION, got %v", err)
		}

		// Missing VERSION.
		dir3, lib3 := setupAK(t)
		_ = os.Remove(filepath.Join(dir3, "VERSION"))
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", lib3, t.TempDir()); err == nil || !strings.Contains(err.Error(), "missing required sidecar") {
			t.Fatalf("expected missing required sidecar error for VERSION, got %v", err)
		}

		if runtime.GOOS != "windows" {
			// Symlink license pointing outside source dir.
			dir4, lib4 := setupAK(t)
			outside := filepath.Join(t.TempDir(), "ext-mit")
			_ = os.WriteFile(outside, akMIT, 0o644)
			_ = os.Remove(filepath.Join(dir4, "LICENSE-MIT"))
			if err := os.Symlink(outside, filepath.Join(dir4, "LICENSE-MIT")); err != nil {
				t.Fatal(err)
			}
			if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, "linux/amd64", lib4, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected symlink sidecar rejection, got %v", err)
			}
		}
	})
}

func TestBundleRealNoticesCompleteness(t *testing.T) {
	// Read the real repository LICENSE and THIRD_PARTY_NOTICES.md and verify the
	// full verbatim production license/notice text (derived independently of the
	// production trimming helper, including D1323 wgpu_native.dll audit and
	// Apache-2.0 §4(b) AccessKit disclosure) lands verbatim inside the packaged
	// Windows zip archive through the end-to-end run() snapshot path.
	realLicense, err := os.ReadFile("../../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	rawNotices, err := os.ReadFile("../../THIRD_PARTY_NOTICES.md")
	if err != nil {
		t.Fatal(err)
	}
	normalizedRaw := strings.ReplaceAll(string(rawNotices), "\r\n", "\n")
	beforeTestOnly, _, hasMarker := strings.Cut(normalizedRaw, "\n## Test-only material\n")
	if !hasMarker {
		t.Fatal("repository THIRD_PARTY_NOTICES.md missing expected '## Test-only material' marker")
	}
	wantProdNotices := strings.TrimSpace(beforeTestOnly)
	if strings.Contains(wantProdNotices, "Noto Sans Arabic") || strings.Contains(wantProdNotices, "BidiCharacterTest") {
		t.Fatal("independent production notices slice unexpectedly contained test-only notices")
	}

	s := windowsBuildFixture(t)
	s.ID = "com.example.realnotices"
	// Replace fixture LICENSE and THIRD_PARTY_NOTICES.md with the real repository texts.
	if err := os.WriteFile("LICENSE", realLicense, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("THIRD_PARTY_NOTICES.md", rawNotices, 0o644); err != nil {
		t.Fatal(err)
	}

	sumHex := func(data []byte) string {
		h := sha256.Sum256(data)
		return hex.EncodeToString(h[:])
	}
	mustRead := func(name string) []byte {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wgpuBin := mustRead("wgpu_native.dll")
	wgpuMIT := mustRead("LICENSE.MIT")
	wgpuApache := mustRead("LICENSE.APACHE")
	wvBin := mustRead("WebView2Loader.dll")
	wvLic := mustRead("LICENSE.txt")
	wvNotice := mustRead("NOTICE.txt")
	akBin := mustRead("accesskit.dll")
	akMIT := mustRead("LICENSE-MIT")
	akApache := mustRead("LICENSE-APACHE")
	akChrom := mustRead("LICENSE.chromium")
	akVer := mustRead("VERSION")

	origLookup := lookupPinnedPackage
	lookupPinnedPackage = func(component, target string) (nativedeps.Package, bool) {
		switch component {
		case nativedeps.ComponentWGPU:
			return nativedeps.Package{
				Component:     nativedeps.ComponentWGPU,
				Target:        target,
				Version:       "v29.0.1.1",
				PrimaryFile:   "wgpu_native.dll",
				PrimarySHA256: sumHex(wgpuBin),
				Files: []nativedeps.File{
					{Path: "wgpu_native.dll", SHA256: sumHex(wgpuBin), Size: int64(len(wgpuBin)), Executable: true},
					{Path: "LICENSE.MIT", SHA256: sumHex(wgpuMIT), Size: int64(len(wgpuMIT))},
					{Path: "LICENSE.APACHE", SHA256: sumHex(wgpuApache), Size: int64(len(wgpuApache))},
				},
			}, true
		case nativedeps.ComponentWebView2:
			return nativedeps.Package{
				Component:     nativedeps.ComponentWebView2,
				Target:        target,
				Version:       "1.0.3240.44",
				PrimaryFile:   "WebView2Loader.dll",
				PrimarySHA256: sumHex(wvBin),
				Files: []nativedeps.File{
					{Path: "WebView2Loader.dll", SHA256: sumHex(wvBin), Size: int64(len(wvBin)), Executable: true},
					{Path: "LICENSE.txt", SHA256: sumHex(wvLic), Size: int64(len(wvLic))},
					{Path: "NOTICE.txt", SHA256: sumHex(wvNotice), Size: int64(len(wvNotice))},
				},
			}, true
		case nativedeps.ComponentAccessKit:
			return nativedeps.Package{
				Component:     nativedeps.ComponentAccessKit,
				Target:        target,
				Version:       "0.23.2+ambi.1",
				PrimaryFile:   "accesskit.dll",
				PrimarySHA256: sumHex(akBin),
				Files: []nativedeps.File{
					{Path: "accesskit.dll", SHA256: sumHex(akBin), Size: int64(len(akBin)), Executable: true},
					{Path: "LICENSE-MIT", SHA256: sumHex(akMIT), Size: int64(len(akMIT))},
					{Path: "LICENSE-APACHE", SHA256: sumHex(akApache), Size: int64(len(akApache))},
					{Path: "LICENSE.chromium", SHA256: sumHex(akChrom), Size: int64(len(akChrom))},
					{Path: "VERSION", SHA256: sumHex(akVer), Size: int64(len(akVer))},
				},
			}, true
		default:
			return origLookup(component, target)
		}
	}
	t.Cleanup(func() { lookupPinnedPackage = origLookup })

	out, err := run(s, ".", "-s -w")
	if err != nil {
		t.Fatalf("end-to-end run() with real notices failed: %v", err)
	}
	z, err := zip.OpenReader(out[0])
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()

	files := make(map[string]string)
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(b)
	}

	if gotLic := files["demo/LICENSE"]; gotLic != string(realLicense) {
		t.Fatalf("archived demo/LICENSE does not match repository LICENSE verbatim")
	}
	archivedNotices := files["demo/THIRD-PARTY-NOTICES.txt"]
	if !strings.Contains(archivedNotices, wantProdNotices) {
		t.Fatalf("archived THIRD-PARTY-NOTICES.txt does not contain verbatim production notices")
	}
	for _, keySection := range []string{
		"wgpu-native",
		"AccessKit",
		"Apache-2.0",
	} {
		if !strings.Contains(archivedNotices, keySection) {
			t.Errorf("archived THIRD-PARTY-NOTICES.txt missing expected section %q", keySection)
		}
	}
	if strings.Contains(archivedNotices, "Noto Sans Arabic") || strings.Contains(archivedNotices, "BidiCharacterTest") || strings.Contains(archivedNotices, "## Test-only material") {
		t.Fatal("archived THIRD-PARTY-NOTICES.txt leaked test-only material")
	}
	for _, expectedBlock := range []string{
		"wgpu-native — LICENSE.MIT\n\nMIT fixture",
		"wgpu-native — LICENSE.APACHE\n\nApache fixture",
		"Microsoft.Web.WebView2 — LICENSE.txt\n\nSDK license fixture",
		"Microsoft.Web.WebView2 — NOTICE.txt\n\nSDK notice fixture",
		"AccessKit — LICENSE-MIT\n\nAccessKit MIT fixture",
		"AccessKit — LICENSE-APACHE\n\nAccessKit Apache fixture",
		"AccessKit — LICENSE.chromium\n\nAccessKit Chromium fixture",
	} {
		if !strings.Contains(archivedNotices, expectedBlock) {
			t.Errorf("archived THIRD-PARTY-NOTICES.txt missing full component notice block %q", expectedBlock)
		}
	}
}

func TestAccessKitBundlePolicyDecoupledFromOptional(t *testing.T) {
	t.Run("default_policies_per_target", func(t *testing.T) {
		cases := []struct {
			target string
			want   accessKitBundlePolicy
		}{
			{"darwin/arm64", accessKitOmitAndDisableByDefault},
			{"darwin-arm64", accessKitOmitAndDisableByDefault},
			{"linux/amd64", accessKitBundleByDefault},
			{"linux/arm64", accessKitBundleByDefault},
			{"windows/amd64", accessKitBundleByDefault},
			{"windows-amd64", accessKitBundleByDefault},
			{"windows/arm64", accessKitUnsupported},
			{"plan9/amd64", accessKitUnsupported},
		}
		for _, tc := range cases {
			if got := defaultAccessKitBundlePolicy(tc.target); got != tc.want {
				t.Errorf("defaultAccessKitBundlePolicy(%q) = %v, want %v", tc.target, got, tc.want)
			}
		}
	})

	t.Run("unsupported_policy_behavior", func(t *testing.T) {
		orig := accessKitBundlePolicyForTarget
		accessKitBundlePolicyForTarget = func(string) accessKitBundlePolicy { return accessKitUnsupported }
		t.Cleanup(func() { accessKitBundlePolicyForTarget = orig })

		s := windowsBuildFixture(t)
		s.AccessKit = ""
		if err := applyAccessKitPolicy(&s); err != nil {
			t.Fatalf("unsupported default policy error: %v", err)
		}
		if !s.WithoutAccessKit || s.AccessKit != "" {
			t.Fatalf("unsupported default got (WithoutAccessKit=%v, AccessKit=%q), want (true, \"\")", s.WithoutAccessKit, s.AccessKit)
		}

		sExplicit := windowsBuildFixture(t)
		if err := applyAccessKitPolicy(&sExplicit); err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("unsupported explicit -accesskit got %v, want not supported error", err)
		}

		sConflict := windowsBuildFixture(t)
		sConflict.WithoutAccessKit = true
		if err := applyAccessKitPolicy(&sConflict); err == nil || !strings.Contains(err.Error(), "conflicts with -accesskit") {
			t.Fatalf("conflict got %v, want conflict error", err)
		}
	})

	t.Run("omit_allow_fallback_windows_end_to_end", func(t *testing.T) {
		orig := accessKitBundlePolicyForTarget
		accessKitBundlePolicyForTarget = func(target string) accessKitBundlePolicy {
			if target == "windows/amd64" {
				return accessKitOmitAllowFallbackByDefault
			}
			return orig(target)
		}
		t.Cleanup(func() { accessKitBundlePolicyForTarget = orig })

		s := windowsBuildFixture(t)
		if err := os.WriteFile("THIRD_PARTY_NOTICES.md", []byte(
			"# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## AccessKit\n\naccesskit overview fixture\n\n## Test-only material\n\nTest-only data fixture\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		akPkgDir := filepath.Join("internal", "platform", "accesskit")
		if err := os.MkdirAll(akPkgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinelMagic := []byte("AMBI_AK_SENTINEL")
		if err := os.WriteFile(filepath.Join(akPkgDir, "disabled.go"), []byte(
			"package accesskit\n"+
				"var disabledByBundle string\n"+
				"var Sentinel = struct {\n"+
				"\tMagic [16]byte\n"+
				"\tVal   *string\n"+
				"}{\n"+
				"\tMagic: [16]byte{'A','M','B','I','_','A','K','_','S','E','N','T','I','N','E','L'},\n"+
				"\tVal:   &disabledByBundle,\n"+
				"}\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("main.go", []byte(
			"package main\nimport (\n\t\"os\"\n\t\"github.com/linuxsong/ambi/internal/platform/accesskit\"\n)\nfunc main() {\n\tos.Stdout.Write(accesskit.Sentinel.Magic[:])\n\tos.Stdout.WriteString(*accesskit.Sentinel.Val)\n}\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}

		// Place both a third_party DLL and ambient AMBI_ACCESSKIT_LIB (including a mismatched suffix)
		// to prove default omit-allow-fallback ignores both without failing or bundling them.
		tpDir := filepath.Join("third_party", "accesskit", "windows-amd64")
		if err := os.MkdirAll(tpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tpDir, "accesskit.dll"), []byte("third-party ambient"), 0o644); err != nil {
			t.Fatal(err)
		}
		readZip := func(archive string) map[string][]byte {
			t.Helper()
			z, err := zip.OpenReader(archive)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			files := make(map[string][]byte)
			for _, f := range z.File {
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				files[f.Name], err = io.ReadAll(rc)
				rc.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			return files
		}

		for _, tc := range []struct {
			name string
			env  string
		}{
			{"ignores_third_party", ""},
			{"ignores_valid_env_dll", s.AccessKit},
			{"ignores_mismatched_env_so", filepath.Join(t.TempDir(), "wrong.so")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("AMBI_ACCESSKIT_LIB", tc.env)
				defSpec := s
				defSpec.AccessKit = ""
				defSpec.accessKitDir = ""
				if err := defSpec.complete(); err != nil {
					t.Fatalf("complete() failed: %v", err)
				}
				if defSpec.WithoutAccessKit || defSpec.AccessKit != "" {
					t.Fatalf("complete() = (WithoutAccessKit=%v, AccessKit=%q), want (false, \"\")",
						defSpec.WithoutAccessKit, defSpec.AccessKit)
				}
				out, err := buildBundle(defSpec, ".", "-s -w", t.TempDir())
				if err != nil {
					t.Fatalf("buildBundle() failed: %v", err)
				}
				files := readZip(out[0])
				for _, forbidden := range []string{"demo/accesskit.dll", "demo/accesskit.dll.VERSION"} {
					if _, ok := files[forbidden]; ok {
						t.Errorf("zip unexpectedly contains %s", forbidden)
					}
				}
				if !bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte("## Taffy")) {
					t.Errorf("notices missing unrelated ## Taffy section")
				}
				for _, forbidden := range []string{"## AccessKit", "AccessKit — LICENSE-MIT"} {
					if bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte(forbidden)) {
						t.Errorf("notices unexpectedly include %q", forbidden)
					}
				}
				if got, err := readPESentinelString(files["demo/demo.exe"], sentinelMagic); err != nil || got != "" {
					t.Fatalf("PE disabledByBundle = (%q, %v), want (\"\", nil)", got, err)
				}
			})
		}

		// Explicit -accesskit bundles the DLL, VERSION, notices, and keeps disabledByBundle empty.
		t.Run("explicit_accesskit_bundles", func(t *testing.T) {
			t.Setenv("AMBI_ACCESSKIT_LIB", "")
			expSpec := s
			if err := expSpec.complete(); err != nil {
				t.Fatalf("complete() failed: %v", err)
			}
			if expSpec.WithoutAccessKit || expSpec.AccessKit == "" {
				t.Fatalf("explicit -accesskit got (WithoutAccessKit=%v, AccessKit=%q)",
					expSpec.WithoutAccessKit, expSpec.AccessKit)
			}
			out, err := buildBundle(expSpec, ".", "-s -w", t.TempDir())
			if err != nil {
				t.Fatalf("buildBundle() failed: %v", err)
			}
			files := readZip(out[0])
			for _, required := range []string{"demo/accesskit.dll", "demo/accesskit.dll.VERSION"} {
				if _, ok := files[required]; !ok {
					t.Errorf("zip missing %s", required)
				}
			}
			for _, required := range []string{"## AccessKit", "AccessKit — LICENSE-MIT"} {
				if !bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte(required)) {
					t.Errorf("notices missing %q", required)
				}
			}
			if got, err := readPESentinelString(files["demo/demo.exe"], sentinelMagic); err != nil || got != "" {
				t.Fatalf("explicit PE disabledByBundle = (%q, %v), want (\"\", nil)", got, err)
			}
		})

		// Explicit -without-accesskit omits the DLL and injects disabledByBundle=1.
		t.Run("explicit_without_accesskit_disables", func(t *testing.T) {
			t.Setenv("AMBI_ACCESSKIT_LIB", s.AccessKit)
			offSpec := s
			offSpec.AccessKit = ""
			offSpec.accessKitDir = ""
			offSpec.WithoutAccessKit = true
			if err := offSpec.complete(); err != nil {
				t.Fatalf("complete() failed: %v", err)
			}
			out, err := buildBundle(offSpec, ".", "-s -w", t.TempDir())
			if err != nil {
				t.Fatalf("buildBundle() failed: %v", err)
			}
			files := readZip(out[0])
			for _, forbidden := range []string{"demo/accesskit.dll", "demo/accesskit.dll.VERSION"} {
				if _, ok := files[forbidden]; ok {
					t.Errorf("zip unexpectedly contains %s", forbidden)
				}
			}
			for _, forbidden := range []string{"## AccessKit", "AccessKit — LICENSE-MIT"} {
				if bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte(forbidden)) {
					t.Errorf("notices unexpectedly include %q", forbidden)
				}
			}
			if got, err := readPESentinelString(files["demo/demo.exe"], sentinelMagic); err != nil || got != "1" {
				t.Fatalf("explicit -without-accesskit PE disabledByBundle = (%q, %v), want (\"1\", nil)", got, err)
			}
		})

		// Explicit -accesskit with missing path returns an error instead of silently omitting.
		t.Run("explicit_accesskit_missing_errors", func(t *testing.T) {
			missSpec := s
			missSpec.AccessKit = filepath.Join(t.TempDir(), "missing.dll")
			if err := missSpec.complete(); err == nil || !strings.Contains(err.Error(), "AccessKit library not found") {
				t.Fatalf("missing explicit -accesskit got %v, want not found error", err)
			}
		})
	})

	t.Run("omit_and_disable_missing_explicit_errors", func(t *testing.T) {
		orig := accessKitBundlePolicyForTarget
		accessKitBundlePolicyForTarget = func(string) accessKitBundlePolicy { return accessKitOmitAndDisableByDefault }
		t.Cleanup(func() { accessKitBundlePolicyForTarget = orig })

		s := windowsBuildFixture(t)
		s.Target = "darwin/arm64"
		s.AccessKit = filepath.Join(t.TempDir(), "missing.dylib")
		if err := applyAccessKitPolicy(&s); err == nil || !strings.Contains(err.Error(), "AccessKit library not found") {
			t.Fatalf("missing explicit macOS -accesskit got %v, want not found error", err)
		}
	})
}
