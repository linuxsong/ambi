package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type testGLIBCSym struct {
	name    string
	version string
}

// writeTestELFWithGLIBC builds a minimal little-endian ELF64 binary with
// .shstrtab, .dynstr, .dynsym, .gnu.version, and .gnu.version_r sections so
// debug/elf can parse imported symbol versions end-to-end.
func writeTestELFWithGLIBC(syms []testGLIBCSym) []byte {
	var shstr bytes.Buffer
	addSHStr := func(s string) uint32 {
		off := uint32(shstr.Len())
		shstr.WriteString(s)
		shstr.WriteByte(0)
		return off
	}
	addSHStr("")
	shNameDynStr := addSHStr(".dynstr")
	shNameDynSym := addSHStr(".dynsym")
	shNameVersym := addSHStr(".gnu.version")
	shNameVerneed := addSHStr(".gnu.version_r")
	shNameSHStr := addSHStr(".shstrtab")

	var dynstr bytes.Buffer
	addDynStr := func(s string) uint32 {
		off := uint32(dynstr.Len())
		dynstr.WriteString(s)
		dynstr.WriteByte(0)
		return off
	}
	addDynStr("")

	var dynsym bytes.Buffer
	var versym bytes.Buffer
	// Entry 0 in .dynsym must be the zeroed SHN_UNDEF entry and entry 0 in .gnu.version must be 0.
	dynsym.Write(make([]byte, 24))
	_ = binary.Write(&versym, binary.LittleEndian, uint16(0))

	verIndex := make(map[string]uint16)
	var verNames []string
	for _, sym := range syms {
		var vidx uint16
		if sym.version != "" {
			var ok bool
			vidx, ok = verIndex[sym.version]
			if !ok {
				vidx = uint16(len(verNames) + 2)
				verIndex[sym.version] = vidx
				verNames = append(verNames, sym.version)
			}
		}
		var ent [24]byte
		binary.LittleEndian.PutUint32(ent[0:4], addDynStr(sym.name))
		ent[4] = elf.ST_INFO(elf.STB_GLOBAL, elf.STT_FUNC)
		binary.LittleEndian.PutUint16(ent[6:8], uint16(elf.SHN_UNDEF))
		dynsym.Write(ent[:])
		_ = binary.Write(&versym, binary.LittleEndian, vidx)
	}

	var verneed bytes.Buffer
	verneedInfo := uint32(0)
	if len(verNames) > 0 {
		verneedInfo = 1
		fileNameOff := addDynStr("libc.so.6")
		var vn [16]byte
		binary.LittleEndian.PutUint16(vn[0:2], 1) // vn_version
		binary.LittleEndian.PutUint16(vn[2:4], uint16(len(verNames)))
		binary.LittleEndian.PutUint32(vn[4:8], fileNameOff)
		binary.LittleEndian.PutUint32(vn[8:12], 16) // vn_aux
		binary.LittleEndian.PutUint32(vn[12:16], 0) // vn_next
		verneed.Write(vn[:])
		for i, name := range verNames {
			var vna [16]byte
			binary.LittleEndian.PutUint32(vna[0:4], 0) // vna_hash
			binary.LittleEndian.PutUint16(vna[4:6], 0) // vna_flags
			binary.LittleEndian.PutUint16(vna[6:8], verIndex[name])
			binary.LittleEndian.PutUint32(vna[8:12], addDynStr(name))
			if i+1 < len(verNames) {
				binary.LittleEndian.PutUint32(vna[12:16], 16)
			}
			verneed.Write(vna[:])
		}
	}

	// Build section payloads sequentially starting immediately after the 64-byte ELF header.
	type secData struct {
		name    uint32
		typ     elf.SectionType
		flags   elf.SectionFlag
		link    uint32
		info    uint32
		align   uint64
		entsize uint64
		data    []byte
		offset  uint64
	}
	sections := []secData{
		{}, // SHT_NULL
		{name: shNameDynStr, typ: elf.SHT_STRTAB, flags: elf.SHF_ALLOC, align: 1, data: dynstr.Bytes()},
		{name: shNameDynSym, typ: elf.SHT_DYNSYM, flags: elf.SHF_ALLOC, link: 1, info: 1, align: 8, entsize: 24, data: dynsym.Bytes()},
		{name: shNameVersym, typ: elf.SHT_GNU_VERSYM, flags: elf.SHF_ALLOC, link: 2, align: 2, entsize: 2, data: versym.Bytes()},
		{name: shNameVerneed, typ: elf.SHT_GNU_VERNEED, flags: elf.SHF_ALLOC, link: 1, info: verneedInfo, align: 8, data: verneed.Bytes()},
		{name: shNameSHStr, typ: elf.SHT_STRTAB, align: 1, data: shstr.Bytes()},
	}

	var buf bytes.Buffer
	buf.Write(make([]byte, 64))
	for i := 1; i < len(sections); i++ {
		if pad := (8 - (buf.Len() % 8)) % 8; pad > 0 {
			buf.Write(make([]byte, pad))
		}
		sections[i].offset = uint64(buf.Len())
		buf.Write(sections[i].data)
	}
	if pad := (8 - (buf.Len() % 8)) % 8; pad > 0 {
		buf.Write(make([]byte, pad))
	}
	shoff := uint64(buf.Len())
	for _, s := range sections {
		var sh [64]byte
		binary.LittleEndian.PutUint32(sh[0:4], s.name)
		binary.LittleEndian.PutUint32(sh[4:8], uint32(s.typ))
		binary.LittleEndian.PutUint64(sh[8:16], uint64(s.flags))
		binary.LittleEndian.PutUint64(sh[24:32], s.offset)
		binary.LittleEndian.PutUint64(sh[32:40], uint64(len(s.data)))
		binary.LittleEndian.PutUint32(sh[40:44], s.link)
		binary.LittleEndian.PutUint32(sh[44:48], s.info)
		binary.LittleEndian.PutUint64(sh[48:56], s.align)
		binary.LittleEndian.PutUint64(sh[56:64], s.entsize)
		buf.Write(sh[:])
	}

	out := buf.Bytes()
	copy(out[0:4], elf.ELFMAG)
	out[4] = byte(elf.ELFCLASS64)
	out[5] = byte(elf.ELFDATA2LSB)
	out[6] = byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(out[16:18], uint16(elf.ET_DYN))
	binary.LittleEndian.PutUint16(out[18:20], uint16(elf.EM_X86_64))
	binary.LittleEndian.PutUint32(out[20:24], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint64(out[40:48], shoff)
	binary.LittleEndian.PutUint16(out[52:54], 64)
	binary.LittleEndian.PutUint16(out[58:60], 64)
	binary.LittleEndian.PutUint16(out[60:62], uint16(len(sections)))
	binary.LittleEndian.PutUint16(out[62:64], uint16(len(sections)-1))
	return out
}

func TestUpdateHighestGLIBC(t *testing.T) {
	for _, tc := range []struct {
		name        string
		symbols     []elf.Symbol
		initHighest []int
		initMin     string
		wantHighest []int
		wantMin     string
		wantErr     bool
	}{
		{
			name: "picks_highest_multi_segment",
			symbols: []elf.Symbol{
				{Name: "a", Version: "GLIBC_2.9", Section: elf.SHN_UNDEF},
				{Name: "b", Version: "GLIBC_2.34", Section: elf.SHN_UNDEF},
				{Name: "c", Version: "GLIBC_2.17.1", Section: elf.SHN_UNDEF},
				{Name: "defined_ignored", Version: "GLIBC_2.99", Section: 1},
				{Name: "other_ignored", Version: "GCC_4.0", Section: elf.SHN_UNDEF},
			},
			wantHighest: []int{2, 34},
			wantMin:     "2.34",
		},
		{
			name: "preserves_existing_higher",
			symbols: []elf.Symbol{
				{Name: "a", Version: "GLIBC_2.17", Section: elf.SHN_UNDEF},
			},
			initHighest: []int{2, 35},
			initMin:     "2.35",
			wantHighest: []int{2, 35},
			wantMin:     "2.35",
		},
		{
			name:    "rejects_glibc_private",
			symbols: []elf.Symbol{{Name: "_dl_sym", Version: "GLIBC_PRIVATE", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
		{
			name:    "rejects_empty_version",
			symbols: []elf.Symbol{{Name: "f", Version: "GLIBC_", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
		{
			name:    "rejects_empty_segment",
			symbols: []elf.Symbol{{Name: "f", Version: "GLIBC_2..3", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
		{
			name:    "rejects_plus_sign",
			symbols: []elf.Symbol{{Name: "f", Version: "GLIBC_+2.1", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
		{
			name:    "rejects_minus_sign",
			symbols: []elf.Symbol{{Name: "f", Version: "GLIBC_-1.0", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
		{
			name:    "rejects_overflow_segment",
			symbols: []elf.Symbol{{Name: "f", Version: "GLIBC_9999999999999999999999999", Section: elf.SHN_UNDEF}},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotHighest, gotMin, err := updateHighestGLIBC("bin/demo", tc.symbols, tc.initHighest, tc.initMin)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got highest=%v min=%q", gotHighest, gotMin)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(gotHighest, tc.wantHighest) || gotMin != tc.wantMin {
				t.Fatalf("got (%v, %q), want (%v, %q)", gotHighest, gotMin, tc.wantHighest, tc.wantMin)
			}
		})
	}
}

func TestGLIBCDependencyEndToEnd(t *testing.T) {
	withGLIBC := writeTestELFWithGLIBC([]testGLIBCSym{
		{name: "pthread_create", version: "GLIBC_2.2.5"},
		{name: "dlsym", version: "GLIBC_2.34"},
		{name: "memcpy", version: "GLIBC_2.14"},
	})
	got, err := glibcDependency([]entry{{Name: "bin/demo", Data: withGLIBC}})
	if err != nil || got != "libc6 (>= 2.34)" {
		t.Fatalf("glibcDependency(withGLIBC) = (%q, %v), want (%q, nil)", got, err, "libc6 (>= 2.34)")
	}

	// Minimal ELF64 with no .dynsym section yields bare "libc6".
	var bare [64]byte
	copy(bare[0:4], elf.ELFMAG)
	bare[4] = byte(elf.ELFCLASS64)
	bare[5] = byte(elf.ELFDATA2LSB)
	bare[6] = byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(bare[16:18], uint16(elf.ET_EXEC))
	binary.LittleEndian.PutUint16(bare[18:20], uint16(elf.EM_X86_64))
	binary.LittleEndian.PutUint32(bare[20:24], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint16(bare[52:54], 64)
	gotBare, err := glibcDependency([]entry{{Name: "bin/static", Data: bare[:]}})
	if err != nil || gotBare != "libc6" {
		t.Fatalf("glibcDependency(bare) = (%q, %v), want (%q, nil)", gotBare, err, "libc6")
	}

	withPrivate := writeTestELFWithGLIBC([]testGLIBCSym{
		{name: "_dl_find_object", version: "GLIBC_PRIVATE"},
	})
	if _, err := glibcDependency([]entry{{Name: "bin/priv", Data: withPrivate}}); err == nil || !strings.Contains(err.Error(), "GLIBC_PRIVATE") {
		t.Fatalf("expected GLIBC_PRIVATE error, got %v", err)
	}
}

func TestCodesignArgsEndOfOptions(t *testing.T) {
	signAdHoc := codesignSignArgs(spec{Sign: "-"}, "-leading.app")
	wantAdHoc := []string{"--force", "--sign", "-", "--timestamp=none", "--", "-leading.app"}
	if !slices.Equal(signAdHoc, wantAdHoc) {
		t.Fatalf("codesignSignArgs(adhoc) = %v, want %v", signAdHoc, wantAdHoc)
	}

	signDev := codesignSignArgs(spec{Sign: "Developer ID", Entitlements: "ent.plist"}, "-leading.app")
	wantDev := []string{"--force", "--sign", "Developer ID", "--options", "runtime", "--timestamp", "--entitlements", "ent.plist", "--", "-leading.app"}
	if !slices.Equal(signDev, wantDev) {
		t.Fatalf("codesignSignArgs(dev) = %v, want %v", signDev, wantDev)
	}

	verifyArgs := codesignVerifyArgs("-leading.app")
	wantVerify := []string{"--verify", "--strict", "--deep", "--", "-leading.app"}
	if !slices.Equal(verifyArgs, wantVerify) {
		t.Fatalf("codesignVerifyArgs = %v, want %v", verifyArgs, wantVerify)
	}
}

func linuxBuildFixture(t *testing.T) spec {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("cross-packaging needs the host Go toolchain")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOWORK", "off")
	fakeSO := writeTestELFWithGLIBC([]testGLIBCSym{{name: "memcpy", version: "GLIBC_2.14"}})
	for name, data := range map[string][]byte{
		"go.mod":                 []byte("module github.com/linuxsong/ambi\n\ngo 1.22\n"),
		"main.go":                []byte("package main\nfunc main() {}\n"),
		"libwgpu_native.so":      fakeSO,
		"libaccesskit.so":        fakeSO,
		"VERSION":                []byte("0.23.2+ambi.1\n"),
		"LICENSE":                []byte("ambi license fixture"),
		"THIRD_PARTY_NOTICES.md": []byte("# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## AccessKit\n\naccesskit overview fixture\n\n## Test-only material\n\nTest-only data fixture\n"),
		"LICENSE.MIT":            []byte("MIT fixture"),
		"LICENSE.APACHE":         []byte("Apache fixture"),
		"LICENSE-MIT":            []byte("AccessKit MIT fixture"),
		"LICENSE-APACHE":         []byte("AccessKit Apache fixture"),
		"LICENSE.chromium":       []byte("AccessKit Chromium fixture"),
	} {
		if err := os.WriteFile(name, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return spec{
		Target:       "linux/amd64",
		Exe:          "demo",
		Name:         "Demo App",
		Description:  "A packaged Linux app",
		Version:      "1.2.3-rc.1+build.7",
		BuildNumber:  7,
		Icon:         writePNG(t, 32, 32),
		WGPU:         filepath.Join(dir, "libwgpu_native.so"),
		AccessKit:    filepath.Join(dir, "libaccesskit.so"),
		Out:          t.TempDir(),
		Deb:          true,
		Maintainer:   "Test <test@example.com>",
		wgpuDir:      dir,
		accessKitDir: dir,
	}
}

func readELFSentinelString(exeBytes, magic []byte) (string, error) {
	f, err := elf.NewFile(bytes.NewReader(exeBytes))
	if err != nil {
		return "", err
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.ByteOrder != binary.LittleEndian {
		return "", fmt.Errorf("expected little-endian ELF64, got class=%v order=%v", f.Class, f.ByteOrder)
	}
	type secData struct {
		start uint64
		end   uint64
		data  []byte
	}
	var secs []secData
	for _, sec := range f.Sections {
		if sec.Flags&elf.SHF_ALLOC == 0 || sec.Size == 0 {
			continue
		}
		var data []byte
		if sec.Type != elf.SHT_NOBITS {
			data, err = sec.Data()
			if err != nil {
				return "", err
			}
		}
		secs = append(secs, secData{start: sec.Addr, end: sec.Addr + sec.Size, data: data})
	}
	readVA := func(va, n uint64) ([]byte, bool) {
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
	return "", fmt.Errorf("sentinel %q not found in ELF sections", magic)
}

func readTarGzEntries(t *testing.T, gzBytes []byte) map[string][]byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	files := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			files[hdr.Name] = data
		}
	}
}

func readDebEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(raw, []byte(magic)) {
		t.Fatalf("%s: missing Debian ar magic", path)
	}
	pos := len(magic)
	for pos < len(raw) {
		if pos+60 > len(raw) {
			t.Fatalf("%s: truncated ar header at %d", path, pos)
		}
		hdr := raw[pos : pos+60]
		pos += 60
		name := strings.TrimRight(string(hdr[0:16]), " /")
		size, err := strconv.Atoi(strings.TrimSpace(string(hdr[48:58])))
		if err != nil || size < 0 || pos+size > len(raw) {
			t.Fatalf("%s: invalid ar member %q size=%q err=%v", path, name, hdr[48:58], err)
		}
		payload := raw[pos : pos+size]
		pos += size
		if size%2 == 1 {
			pos++
		}
		if name == "data.tar.gz" {
			return readTarGzEntries(t, payload)
		}
	}
	t.Fatalf("%s: missing data.tar.gz", path)
	return nil
}

func TestAccessKitBundlePolicyOmitAllowFallbackLinuxEndToEnd(t *testing.T) {
	orig := accessKitBundlePolicyForTarget
	accessKitBundlePolicyForTarget = func(target string) accessKitBundlePolicy {
		if target == "linux/amd64" {
			return accessKitOmitAllowFallbackByDefault
		}
		return orig(target)
	}
	t.Cleanup(func() { accessKitBundlePolicyForTarget = orig })

	s := linuxBuildFixture(t)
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

	// Place an ambient third_party libaccesskit.so so default omit-allow-fallback
	// proves it ignores both third_party and AMBI_ACCESSKIT_LIB.
	tpDir := filepath.Join("third_party", "accesskit", "linux-amd64")
	if err := os.MkdirAll(tpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tpDir, "libaccesskit.so"), []byte("ambient"), 0o644); err != nil {
		t.Fatal(err)
	}

	buildAndRead := func(t *testing.T, bs spec) (tgzFiles, debFiles map[string][]byte) {
		t.Helper()
		out, err := buildBundle(bs, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("buildBundle() failed: %v", err)
		}
		if len(out) != 2 || filepath.Base(out[0]) != "demo-1.2.3-rc.1+build.7-linux-amd64.tar.gz" ||
			filepath.Base(out[1]) != "demo_1.2.3~rc.1_amd64.deb" {
			t.Fatalf("unexpected outputs: %q", out)
		}
		tgzRaw, err := os.ReadFile(out[0])
		if err != nil {
			t.Fatal(err)
		}
		return readTarGzEntries(t, tgzRaw), readDebEntries(t, out[1])
	}

	const (
		tgzPrefix     = "demo-1.2.3-rc.1+build.7/"
		debPrefix     = "./opt/demo/"
		tgzNoticesKey = tgzPrefix + "share/doc/demo/THIRD-PARTY-NOTICES.txt"
		debNoticesKey = "./usr/share/doc/demo/copyright"
	)

	assertOmitted := func(t *testing.T, tgzFiles, debFiles map[string][]byte, wantDisabled string) {
		t.Helper()
		for _, p := range []string{tgzPrefix + "lib/libaccesskit.so", tgzPrefix + "lib/libaccesskit.so.VERSION"} {
			if _, ok := tgzFiles[p]; ok {
				t.Errorf("tar.gz unexpectedly contains %s", p)
			}
		}
		for _, p := range []string{debPrefix + "lib/libaccesskit.so", debPrefix + "lib/libaccesskit.so.VERSION"} {
			if _, ok := debFiles[p]; ok {
				t.Errorf(".deb unexpectedly contains %s", p)
			}
		}
		for label, noticeBytes := range map[string][]byte{"tar.gz": tgzFiles[tgzNoticesKey], ".deb": debFiles[debNoticesKey]} {
			if !bytes.Contains(noticeBytes, []byte("## Taffy")) {
				t.Errorf("%s notices missing unrelated ## Taffy section", label)
			}
			for _, forbidden := range []string{"## AccessKit", "AccessKit — LICENSE-MIT"} {
				if bytes.Contains(noticeBytes, []byte(forbidden)) {
					t.Errorf("%s notices unexpectedly include %q", label, forbidden)
				}
			}
		}
		for label, exe := range map[string][]byte{"tar.gz": tgzFiles[tgzPrefix+"bin/demo"], ".deb": debFiles[debPrefix+"bin/demo"]} {
			if got, err := readELFSentinelString(exe, sentinelMagic); err != nil || got != wantDisabled {
				t.Fatalf("%s ELF disabledByBundle = (%q, %v), want (%q, nil)", label, got, err, wantDisabled)
			}
		}
	}

	// 1. Default omits libaccesskit.so/.VERSION/## AccessKit, ignores ambient
	// third_party and AMBI_ACCESSKIT_LIB, and leaves disabledByBundle empty.
	for _, tc := range []struct {
		name string
		env  string
	}{
		{"ignores_third_party", ""},
		{"ignores_valid_env_so", s.AccessKit},
		{"ignores_mismatched_env_dll", filepath.Join(t.TempDir(), "wrong.dll")},
	} {
		t.Run("default_"+tc.name, func(t *testing.T) {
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
			tgzFiles, debFiles := buildAndRead(t, defSpec)
			assertOmitted(t, tgzFiles, debFiles, "")
		})
	}

	// 2. Explicit -accesskit bundles libaccesskit.so/.VERSION/notices and keeps disabledByBundle empty.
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
		tgzFiles, debFiles := buildAndRead(t, expSpec)
		for _, p := range []string{tgzPrefix + "lib/libaccesskit.so", tgzPrefix + "lib/libaccesskit.so.VERSION"} {
			if _, ok := tgzFiles[p]; !ok {
				t.Errorf("tar.gz missing %s", p)
			}
		}
		for _, p := range []string{debPrefix + "lib/libaccesskit.so", debPrefix + "lib/libaccesskit.so.VERSION"} {
			if _, ok := debFiles[p]; !ok {
				t.Errorf(".deb missing %s", p)
			}
		}
		for label, noticeBytes := range map[string][]byte{"tar.gz": tgzFiles[tgzNoticesKey], ".deb": debFiles[debNoticesKey]} {
			for _, required := range []string{"## AccessKit", "AccessKit — LICENSE-MIT"} {
				if !bytes.Contains(noticeBytes, []byte(required)) {
					t.Errorf("%s notices missing %q", label, required)
				}
			}
		}
		for label, exe := range map[string][]byte{"tar.gz": tgzFiles[tgzPrefix+"bin/demo"], ".deb": debFiles[debPrefix+"bin/demo"]} {
			if got, err := readELFSentinelString(exe, sentinelMagic); err != nil || got != "" {
				t.Fatalf("%s explicit ELF disabledByBundle = (%q, %v), want (\"\", nil)", label, got, err)
			}
		}
	})

	// 3. Explicit -without-accesskit omits AccessKit and injects disabledByBundle=1.
	t.Run("explicit_without_accesskit_disables", func(t *testing.T) {
		t.Setenv("AMBI_ACCESSKIT_LIB", s.AccessKit)
		offSpec := s
		offSpec.AccessKit = ""
		offSpec.accessKitDir = ""
		offSpec.WithoutAccessKit = true
		if err := offSpec.complete(); err != nil {
			t.Fatalf("complete() failed: %v", err)
		}
		tgzFiles, debFiles := buildAndRead(t, offSpec)
		assertOmitted(t, tgzFiles, debFiles, "1")
	})

	// 4. Explicit -accesskit pointing at a missing path fails closed.
	t.Run("explicit_accesskit_missing_errors", func(t *testing.T) {
		missSpec := s
		missSpec.AccessKit = filepath.Join(t.TempDir(), "missing.so")
		if err := missSpec.complete(); err == nil || !strings.Contains(err.Error(), "AccessKit library not found") {
			t.Fatalf("missing explicit -accesskit got %v, want not found error", err)
		}
	})
}
