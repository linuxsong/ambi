package main

import (
	"archive/zip"
	"bytes"
	"debug/elf"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatchNoticeHeadingOrAnnotated(t *testing.T) {
	want := []byte("Windows MinGW Runtime Toolchain")
	cases := []struct {
		name  string
		title string
		match bool
	}{
		{"exact", "Windows MinGW Runtime Toolchain", true},
		{"annotated", "Windows MinGW Runtime Toolchain (`accesskit.dll`, `D4741`)", true},
		{"annotated_plain", "Windows MinGW Runtime Toolchain (Windows)", true},
		{"similar_notes_suffix", "Windows MinGW Runtime Toolchain Notes", false},
		{"missing_space_before_paren", "Windows MinGW Runtime Toolchain(D4741)", false},
		{"unrelated", "Static Dependencies & Runtime Toolchain Audit", false},
		{"prefix_shorter_than_want", "Windows MinGW", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchNoticeHeadingOrAnnotated([]byte(tc.title), want); got != tc.match {
				t.Errorf("matchNoticeHeadingOrAnnotated(%q, %q) = %v, want %v", tc.title, want, got, tc.match)
			}
		})
	}
}

func TestOmitNoticeSubsection(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "annotated_trailing_subsection_in_target_section",
			in: "# Notices\n\n" +
				"## AccessKit\n\noverview\n\n" +
				"### Windows MinGW Runtime Toolchain (`accesskit.dll`, `D4741`)\n\nmingw body\n\n" +
				"## d3\n\nd3 body\n",
			want: "# Notices\n\n" +
				"## AccessKit\n\noverview\n\n" +
				"## d3\n\nd3 body\n",
		},
		{
			name: "removes_nested_h4_and_keeps_sibling_h3_and_notes",
			in: "# Notices\n\n" +
				"## AccessKit\n\noverview\n\n" +
				"### Windows MinGW Runtime Toolchain (`accesskit.dll`, `D4741`)\n\nmingw body\n\n" +
				"#### Nested ZPL Detail\n\nzpl detail\n\n" +
				"### Windows MinGW Runtime Toolchain Notes\n\nnotes body\n\n" +
				"### Linux Fork Notes\n\nlinux body\n\n" +
				"## wgpu-native\n\n" +
				"### Static Dependencies & Runtime Toolchain Audit (`D1323`)\n\nrust crates\n\n" +
				"### Windows MinGW Runtime Toolchain\n\nother section same heading\n",
			want: "# Notices\n\n" +
				"## AccessKit\n\noverview\n\n" +
				"### Windows MinGW Runtime Toolchain Notes\n\nnotes body\n\n" +
				"### Linux Fork Notes\n\nlinux body\n\n" +
				"## wgpu-native\n\n" +
				"### Static Dependencies & Runtime Toolchain Audit (`D1323`)\n\nrust crates\n\n" +
				"### Windows MinGW Runtime Toolchain\n\nother section same heading\n",
		},
		{
			name: "leading_section_without_h1_and_crlf",
			in: "## AccessKit\r\n\r\noverview\r\n\r\n" +
				"### Windows MinGW Runtime Toolchain\r\n\r\ndrop\r\n\r\n" +
				"## d3\r\n\r\nkeep\r\n",
			want: "## AccessKit\n\noverview\n\n## d3\n\nkeep\n",
		},
		{
			name: "section_or_subsection_absent_unchanged",
			in:   "# Notices\n\n## Taffy\n\ntaffy\n\n## AccessKit\n\noverview only\n",
			want: "# Notices\n\n## Taffy\n\ntaffy\n\n## AccessKit\n\noverview only\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(omitNoticeSubsection([]byte(tc.in), "AccessKit", "Windows MinGW Runtime Toolchain"))
			if got != tc.want {
				t.Errorf("omitNoticeSubsection mismatch:\ngot:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestOmitAccessKitMinGWSubsectionRealRootNoticesEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the host Go toolchain")
	}
	realLicense, err := os.ReadFile("../../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	realNotices, err := os.ReadFile("../../THIRD_PARTY_NOTICES.md")
	if err != nil {
		t.Fatal(err)
	}

	extractSection := func(doc []byte, heading string) []byte {
		norm := bytes.ReplaceAll(doc, []byte("\r\n"), []byte("\n"))
		_, after, ok := bytes.Cut(norm, []byte("\n## "+heading+"\n"))
		if !ok {
			return nil
		}
		section, _, _ := bytes.Cut(after, []byte("\n## "))
		return section
	}

	// Direct check against real THIRD_PARTY_NOTICES.md: stripping AccessKit's MinGW
	// subsection leaves wgpu-native's Static Dependencies & Runtime Toolchain Audit intact.
	prod := productionNotices(realNotices)
	stripped := omitNoticeSubsection(prod, "AccessKit", "Windows MinGW Runtime Toolchain")
	if hasWindowsToolchainNotice(stripped, "accesskit.dll") {
		t.Fatal("real THIRD_PARTY_NOTICES.md retained AccessKit MinGW notice after omitNoticeSubsection")
	}
	if !hasWindowsToolchainNotice(stripped, "wgpu_native.dll") {
		t.Fatal("omitNoticeSubsection damaged wgpu-native toolchain audit section")
	}
	for _, want := range []string{
		"## AccessKit",
		"Notice of Modifications (Apache-2.0 §4(b) — Linux Fork)",
		"linuxsong/accesskit-c",
		"## wgpu-native",
		"### Static Dependencies & Runtime Toolchain Audit",
		"pp-rs",
	} {
		if !bytes.Contains(stripped, []byte(want)) {
			t.Errorf("stripped real notices missing %q", want)
		}
	}
	for _, forbidden := range []string{"### Windows MinGW Runtime Toolchain", "accesskit.dll", "Mingw-w64 runtime failure"} {
		if bytes.Contains(stripped, []byte(forbidden)) {
			t.Errorf("stripped real notices unexpectedly retained %q", forbidden)
		}
	}
	akSection := extractSection(stripped, "AccessKit")
	if len(akSection) == 0 {
		t.Fatal("stripped real notices missing ## AccessKit section")
	}
	for _, forbidden := range []string{"msvcrt.dll", "accesskit.dll", "GCC-exception-3.1", "MinGW-w64", "ZPL-2.1", "Zope Public License (ZPL) Version 2.1"} {
		if bytes.Contains(akSection, []byte(forbidden)) {
			t.Errorf("stripped ## AccessKit section unexpectedly retained %q", forbidden)
		}
	}

	setupFixture := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("GOWORK", "off")
		t.Setenv("GOFLAGS", "")
		t.Setenv("GOENV", filepath.Join(t.TempDir(), "go.env"))
		files := map[string][]byte{
			"go.mod":                 []byte("module github.com/linuxsong/ambi\n\ngo 1.22\n"),
			"main.go":                []byte("package main\nfunc main() {}\n"),
			"LICENSE":                realLicense,
			"THIRD_PARTY_NOTICES.md": realNotices,
			"LICENSE.MIT":            []byte("wgpu MIT fixture"),
			"LICENSE.APACHE":         []byte("wgpu Apache fixture"),
			"LICENSE-MIT":            []byte("AccessKit MIT fixture"),
			"LICENSE-APACHE":         []byte("AccessKit Apache fixture"),
			"LICENSE.chromium":       []byte("AccessKit Chromium fixture"),
			"VERSION":                []byte("0.23.2+ambi.1\n"),
		}
		for name, data := range files {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	nonWindowsForbidden := []string{
		"### Windows MinGW Runtime Toolchain",
		"accesskit.dll",
		"msvcrt.dll",
		"GCC-exception-3.1",
		"MinGW-w64",
		"ZPL-2.1",
		"Zope Public License (ZPL) Version 2.1",
		"Copyright (c) 2009 - 2013 by the mingw-w64 project",
		"## wgpu-native",
		"wgpu_native.dll",
		"winpthreads",
		"pp-rs",
		"## Test-only material",
	}

	t.Run("linux_without_wgpu_with_accesskit", func(t *testing.T) {
		dir := setupFixture(t)
		akLib := filepath.Join(dir, "libaccesskit.so")
		writeTestELF(t, akLib, elf.ET_DYN, elf.EM_X86_64)
		s := spec{
			Target:       "linux/amd64",
			Exe:          "demo",
			Name:         "Demo",
			Version:      "1.0.0",
			WithoutWGPU:  true,
			AccessKit:    akLib,
			accessKitDir: dir,
			Deb:          true,
			Maintainer:   "Test <test@example.com>",
			Out:          t.TempDir(),
		}
		if err := s.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := buildBundle(s, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tgzRaw, err := os.ReadFile(out[0])
		if err != nil {
			t.Fatal(err)
		}
		tgzFiles := readTarGz(t, tgzRaw)
		notices := []byte(tgzFiles["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"])
		for _, want := range []string{
			"## Taffy",
			"## AccessKit",
			"Notice of Modifications (Apache-2.0 §4(b) — Linux Fork)",
			"AccessKit — LICENSE-MIT",
			"AccessKit — LICENSE-APACHE",
			"AccessKit — LICENSE.chromium",
		} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("linux tar.gz notices missing %q", want)
			}
		}
		for _, forbidden := range nonWindowsForbidden {
			if bytes.Contains(notices, []byte(forbidden)) {
				t.Errorf("linux tar.gz notices unexpectedly contain %q", forbidden)
			}
		}

		debRaw, err := os.ReadFile(out[1])
		if err != nil {
			t.Fatal(err)
		}
		debCopyright := []byte(readTarGz(t, readAr(t, debRaw)["data.tar.gz"])["./usr/share/doc/demo/copyright"])
		for _, forbidden := range nonWindowsForbidden {
			if bytes.Contains(debCopyright, []byte(forbidden)) {
				t.Errorf("linux .deb copyright unexpectedly contains %q", forbidden)
			}
		}
	})

	t.Run("linux_with_wgpu_and_accesskit_keeps_wgpu_audit", func(t *testing.T) {
		dir := setupFixture(t)
		wgpuLib := filepath.Join(dir, "libwgpu_native.so")
		akLib := filepath.Join(dir, "libaccesskit.so")
		writeTestELF(t, wgpuLib, elf.ET_DYN, elf.EM_X86_64)
		writeTestELF(t, akLib, elf.ET_DYN, elf.EM_X86_64)
		s := spec{
			Target:       "linux/amd64",
			Exe:          "demo",
			Name:         "Demo",
			Version:      "1.0.0",
			WGPU:         wgpuLib,
			wgpuDir:      dir,
			AccessKit:    akLib,
			accessKitDir: dir,
			Out:          t.TempDir(),
		}
		if err := s.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := buildBundle(s, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tgzRaw, err := os.ReadFile(out[0])
		if err != nil {
			t.Fatal(err)
		}
		notices := []byte(readTarGz(t, tgzRaw)["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"])
		for _, want := range []string{
			"## AccessKit",
			"## wgpu-native",
			"### Static Dependencies & Runtime Toolchain Audit",
			"pp-rs",
			"wgpu-native — LICENSE.MIT",
			"AccessKit — LICENSE-MIT",
		} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("linux with-wgpu notices missing %q", want)
			}
		}
		for _, forbidden := range []string{"### Windows MinGW Runtime Toolchain", "accesskit.dll", "Mingw-w64 runtime failure"} {
			if bytes.Contains(notices, []byte(forbidden)) {
				t.Errorf("linux with-wgpu notices unexpectedly contain %q", forbidden)
			}
		}
		linuxAKSection := extractSection(notices, "AccessKit")
		if len(linuxAKSection) == 0 {
			t.Fatal("linux with-wgpu notices missing ## AccessKit section")
		}
		for _, forbidden := range []string{"msvcrt.dll", "accesskit.dll", "GCC-exception-3.1", "MinGW-w64", "ZPL-2.1"} {
			if bytes.Contains(linuxAKSection, []byte(forbidden)) {
				t.Errorf("linux with-wgpu ## AccessKit section unexpectedly contains %q", forbidden)
			}
		}
	})

	t.Run("darwin_without_wgpu_with_explicit_accesskit", func(t *testing.T) {
		dir := setupFixture(t)
		akLib := filepath.Join(dir, "libaccesskit.dylib")
		if err := os.WriteFile(akLib, []byte("fake dylib"), 0o755); err != nil {
			t.Fatal(err)
		}
		s := spec{
			Target:       "darwin/arm64",
			Exe:          "demo",
			Name:         "Demo",
			ID:           "com.example.demo",
			Version:      "1.0.0",
			WithoutWGPU:  true,
			AccessKit:    akLib,
			accessKitDir: dir,
			MinMacOS:     "11.0",
			Out:          t.TempDir(),
		}
		if err := s.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := buildBundle(s, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		notices, err := os.ReadFile(filepath.Join(out[0], "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"## Taffy",
			"## AccessKit",
			"AccessKit — LICENSE-MIT",
			"AccessKit — LICENSE-APACHE",
			"AccessKit — LICENSE.chromium",
		} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("darwin notices missing %q", want)
			}
		}
		for _, forbidden := range nonWindowsForbidden {
			if bytes.Contains(notices, []byte(forbidden)) {
				t.Errorf("darwin notices unexpectedly contain %q", forbidden)
			}
		}
	})

	t.Run("windows_without_wgpu_with_accesskit_retains_mingw_subsection", func(t *testing.T) {
		dir := setupFixture(t)
		akDLL := filepath.Join(dir, "accesskit.dll")
		if err := os.WriteFile(akDLL, []byte("fake accesskit dll"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := spec{
			Target:          "windows/amd64",
			Exe:             "demo",
			Name:            "Demo",
			Version:         "1.0.0",
			WithoutWGPU:     true,
			WithoutWebView2: true,
			AccessKit:       akDLL,
			accessKitDir:    dir,
			Out:             t.TempDir(),
		}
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
		var notices []byte
		for _, f := range z.File {
			if f.Name == "demo/THIRD-PARTY-NOTICES.txt" {
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				notices, err = io.ReadAll(rc)
				rc.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		if len(notices) == 0 {
			t.Fatal("windows zip missing demo/THIRD-PARTY-NOTICES.txt")
		}
		for _, want := range []string{
			"## Taffy",
			"## AccessKit",
			"### Windows MinGW Runtime Toolchain (`accesskit.dll`, `D4741`)",
			"accesskit.dll",
			"msvcrt.dll",
			"GCC-exception-3.1",
			"MinGW-w64",
			"ZPL-2.1",
			"Zope Public License (ZPL) Version 2.1",
			"Copyright (c) 2009 - 2013 by the mingw-w64 project",
			"Disclaimer:",
			"AccessKit — LICENSE-MIT",
		} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("windows notices missing %q", want)
			}
		}
		if count := strings.Count(string(notices), "Zope Public License (ZPL) Version 2.1"); count != 1 {
			t.Errorf("windows notices duplicated ZPL-2.1 text: got %d occurrences, want 1", count)
		}
		for _, forbidden := range []string{"## wgpu-native", "wgpu_native.dll", "winpthreads", "pp-rs", "## Test-only material"} {
			if bytes.Contains(notices, []byte(forbidden)) {
				t.Errorf("windows notices unexpectedly contain %q", forbidden)
			}
		}
	})
}
