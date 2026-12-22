package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"slices"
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
