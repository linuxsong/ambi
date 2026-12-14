package main

import (
	"bytes"
	"debug/pe"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestWindowsResourceObject(t *testing.T) {
	s := spec{Icon: writePNG(t, 24, 24), Name: "记录 🐈", Description: "Notes & lists", Version: "1.2.3-beta.1+2"}
	object, err := windowsResourceObject(s, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	again, err := windowsResourceObject(s, "amd64")
	if err != nil || !bytes.Equal(object, again) {
		t.Fatalf("second encoding differs: %v", err)
	}
	f, err := pe.NewFile(bytes.NewReader(object))
	if err != nil {
		t.Fatal(err)
	}
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || f.TimeDateStamp != 0 || f.NumberOfSections != 1 || f.SizeOfOptionalHeader != 0 {
		t.Fatalf("COFF header: %+v", f.FileHeader)
	}
	section := f.Section(".rsrc")
	if section == nil || len(f.Symbols) != 1 || f.Symbols[0].Name != ".rsrc" || f.Symbols[0].SectionNumber != 1 || f.Symbols[0].Value != 0 {
		t.Fatalf("missing resource section or section symbol: %v", f.Symbols)
	}
	if section.Characteristics&(pe.IMAGE_SCN_MEM_READ|pe.IMAGE_SCN_CNT_INITIALIZED_DATA) != pe.IMAGE_SCN_MEM_READ|pe.IMAGE_SCN_CNT_INITIALIZED_DATA {
		t.Errorf("section flags %#x", section.Characteristics)
	}
	aux, err := f.COFFSymbolReadSectionDefAux(0)
	if err != nil || aux.Size != section.Size || aux.NumRelocs != 11 {
		t.Fatalf("section symbol: %+v, %v", aux, err)
	}
	data, err := section.Data()
	if err != nil {
		t.Fatal(err)
	}
	offsets := assertWindowsResources(t, data, 0, s)
	if len(section.Relocs) != len(offsets) {
		t.Fatalf("got %d relocations for %d data entries", len(section.Relocs), len(offsets))
	}
	for i, r := range section.Relocs {
		if r.Type != 3 || r.SymbolTableIndex != 0 || r.VirtualAddress != offsets[i] {
			t.Errorf("relocation %d: %+v, want ADDR32NB to the section at offset %d", i, r, offsets[i])
		}
	}
}

type resourceKey struct{ kind, id uint32 }

// assertWindowsResources checks the resource tree in both a COFF object
// (rva = 0) and a linked executable, and returns the offsets of its RVAs.
func assertWindowsResources(t *testing.T, data []byte, rva uint32, s spec) []uint32 {
	t.Helper()
	items := make(map[resourceKey][]byte)
	var offsets []uint32
	read := func(off, n uint32) []byte {
		t.Helper()
		if uint64(off)+uint64(n) > uint64(len(data)) {
			t.Fatalf("resource range %#x+%#x exceeds %#x", off, n, len(data))
		}
		return data[off : off+n]
	}
	table := func(off uint32, subdirs bool, visit func(id, offset uint32)) {
		t.Helper()
		header := read(off, 16)
		if littleEndian.Uint16(header[12:]) != 0 {
			t.Fatal("unexpected named entries")
		}
		var previous uint32
		for i := range uint32(littleEndian.Uint16(header[14:])) {
			e := read(off+16+8*i, 8)
			id, target := littleEndian.Uint32(e), littleEndian.Uint32(e[4:])
			if i > 0 && id <= previous || (target>>31 != 0) != subdirs {
				t.Fatalf("invalid resource directory entry %#x / %#x", id, target)
			}
			previous = id
			visit(id, target&0x7fffffff)
		}
	}
	table(0, true, func(kind, names uint32) {
		table(names, true, func(id, languages uint32) {
			table(languages, false, func(lang, leaf uint32) {
				if lang != 0 {
					t.Errorf("resource %d/%d language %#x", kind, id, lang)
				}
				entry := read(leaf, 16)
				address := littleEndian.Uint32(entry)
				if address < rva || (address-rva)%4 != 0 {
					t.Fatalf("invalid resource RVA %#x (section RVA %#x)", address, rva)
				}
				items[resourceKey{kind, id}] = read(address-rva, littleEndian.Uint32(entry[4:]))
				offsets = append(offsets, leaf)
			})
		})
	})
	want := 2
	if s.Icon != "" {
		want = 11
		assertIconGroup(t, items)
	}
	if len(items) != want {
		t.Fatalf("got %d resources, want %d", len(items), want)
	}
	assertVersionInfo(t, items[resourceKey{16, 1}], s)
	assertManifest(t, items[resourceKey{24, 1}], s)
	return offsets
}

func assertIconGroup(t *testing.T, items map[resourceKey][]byte) {
	t.Helper()
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	group := items[resourceKey{14, 1}]
	if len(group) != 6+14*len(sizes) || littleEndian.Uint16(group) != 0 || littleEndian.Uint16(group[2:]) != 1 || int(littleEndian.Uint16(group[4:])) != len(sizes) {
		t.Fatalf("invalid GRPICONDIR, %d bytes", len(group))
	}
	for i, size := range sizes {
		e := group[6+14*i:]
		id := littleEndian.Uint16(e[12:])
		icon := items[resourceKey{3, uint32(id)}]
		if id != uint16(i+1) || e[0] != byte(size) || e[1] != byte(size) || littleEndian.Uint16(e[4:]) != 1 || littleEndian.Uint16(e[6:]) != 32 || len(icon) != int(littleEndian.Uint32(e[8:])) {
			t.Fatalf("invalid group entry for %d px: %x (%d icon bytes)", size, e[:14], len(icon))
		}
		if size == 256 {
			img, err := png.Decode(bytes.NewReader(icon))
			if err != nil || img.Bounds() != image.Rect(0, 0, 256, 256) || icon[24] != 8 || icon[25] != 6 {
				t.Errorf("256 px resource is not an 8-bit RGBA PNG: %v", err)
			}
			continue
		}
		if len(icon) != 40+4*size*size+4*((size+31)/32)*size || littleEndian.Uint32(icon) != 40 ||
			littleEndian.Uint32(icon[4:]) != uint32(size) || littleEndian.Uint32(icon[8:]) != uint32(size*2) ||
			littleEndian.Uint16(icon[12:]) != 1 || littleEndian.Uint16(icon[14:]) != 32 || littleEndian.Uint32(icon[16:]) != 0 {
			t.Errorf("invalid %d px icon DIB", size)
		}
	}
}

func TestIconDIBPixels(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	img.SetNRGBA(0, 19, color.NRGBA{R: 0xcc, G: 0xbb, B: 0xaa, A: 0x80})
	dib := iconDIB(img)
	if !bytes.Equal(dib[40:44], []byte{0xaa, 0xbb, 0xcc, 0x80}) {
		t.Errorf("bottom-left BGRA %x", dib[40:44])
	}
	mask := dib[40+4*20*20:]
	if !bytes.Equal(mask[:8], []byte{0x7f, 0xff, 0xf0, 0, 0xff, 0xff, 0xf0, 0}) {
		t.Errorf("first two 20-bit AND rows %x", mask[:8])
	}
}

func assertManifest(t *testing.T, manifest []byte, s spec) {
	t.Helper()
	var m struct {
		XMLName  xml.Name `xml:"urn:schemas-microsoft-com:asm.v1 assembly"`
		Identity struct {
			Type    string `xml:"type,attr"`
			Name    string `xml:"name,attr"`
			Version string `xml:"version,attr"`
		} `xml:"assemblyIdentity"`
		Dependency struct {
			Name    string `xml:"name,attr"`
			Version string `xml:"version,attr"`
			Token   string `xml:"publicKeyToken,attr"`
		} `xml:"dependency>dependentAssembly>assemblyIdentity"`
		OS struct {
			XMLName xml.Name
			ID      string `xml:"Id,attr"`
		} `xml:"compatibility>application>supportedOS"`
		DPI struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:"application>windowsSettings>dpiAwareness"`
	}
	if err := xml.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	wantName := s.ID
	if wantName == "" {
		wantName = "Ambi.Application"
	}
	quads, _, err := versionQuads(s.Version, s.BuildNumber)
	if err != nil {
		t.Fatal(err)
	}
	wantVersion := fmt.Sprintf("%d.%d.%d.%d", quads[0], quads[1], quads[2], quads[3])
	if m.Identity.Type != "win32" || m.Identity.Name != wantName || m.Identity.Version != wantVersion ||
		m.Dependency.Name != "Microsoft.Windows.Common-Controls" || m.Dependency.Version != "6.0.0.0" || m.Dependency.Token != "6595b64144ccf1df" ||
		m.OS.ID != "{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}" || m.OS.XMLName.Space != "urn:schemas-microsoft-com:compatibility.v1" ||
		m.DPI.Value != "PerMonitorV2, PerMonitor" || m.DPI.XMLName.Space != "http://schemas.microsoft.com/SMI/2016/WindowsSettings" ||
		bytes.Contains(manifest, []byte("activeCodePage")) || bytes.Contains(manifest, []byte("longPathAware")) {
		t.Fatalf("unexpected manifest: %s", manifest)
	}
}

type versionNode struct {
	key      string
	value    []byte
	children map[string]versionNode
}

func readUTF16(t *testing.T, data []byte) (string, int) {
	t.Helper()
	var units []uint16
	for i := 0; i+1 < len(data); i += 2 {
		unit := littleEndian.Uint16(data[i:])
		if unit == 0 {
			return string(utf16.Decode(units)), i + 2
		}
		units = append(units, unit)
	}
	t.Fatal("unterminated UTF-16 version field")
	return "", 0
}

func readVersionBlock(t *testing.T, data []byte) (n versionNode, used int) {
	t.Helper()
	if len(data) < 6 {
		t.Fatal("short version block")
	}
	length := int(littleEndian.Uint16(data))
	if length < 6 || length > len(data) {
		t.Fatalf("invalid version block length %d/%d", length, len(data))
	}
	b := data[:length]
	n.key, used = readUTF16(t, b[6:])
	pos := (6 + used + 3) &^ 3
	valueSize := int(littleEndian.Uint16(b[2:]))
	if littleEndian.Uint16(b[4:]) == 1 {
		valueSize *= 2
	}
	if pos+valueSize > len(b) {
		t.Fatalf("short version value for %q", n.key)
	}
	n.value = b[pos : pos+valueSize]
	n.children = make(map[string]versionNode)
	for pos = (pos + valueSize + 3) &^ 3; pos < len(b); {
		child, size := readVersionBlock(t, b[pos:])
		n.children[child.key] = child
		pos += (size + 3) &^ 3
	}
	return n, length
}

func assertVersionInfo(t *testing.T, data []byte, s spec) {
	t.Helper()
	root, size := readVersionBlock(t, data)
	v := root.value
	if size != len(data) || root.key != "VS_VERSION_INFO" || len(v) != 52 || littleEndian.Uint32(v) != 0xfeef04bd || littleEndian.Uint32(v[4:]) != 0x10000 {
		t.Fatalf("invalid VS_FIXEDFILEINFO: %x", v)
	}
	quads, prerelease, err := versionQuads(s.Version, s.BuildNumber)
	if err != nil {
		t.Fatal(err)
	}
	ms := uint32(quads[0])<<16 | uint32(quads[1])
	ls := uint32(quads[2])<<16 | uint32(quads[3])
	var wantFlags uint32
	if prerelease {
		wantFlags = vsFFPrerelease
	}
	if littleEndian.Uint32(v[8:]) != ms || littleEndian.Uint32(v[12:]) != ls || littleEndian.Uint32(v[16:]) != ms || littleEndian.Uint32(v[20:]) != ls || littleEndian.Uint32(v[28:]) != wantFlags || littleEndian.Uint32(v[32:]) != 0x40004 || littleEndian.Uint32(v[36:]) != 1 {
		t.Errorf("unexpected fixed file/product versions, flags, OS or type: %x", v)
	}
	wantInternal := s.Exe
	if s.ID != "" {
		wantInternal = s.ID
	}
	var wantOrig string
	if s.Exe != "" {
		wantOrig = s.Exe + ".exe"
	}
	table := root.children["StringFileInfo"].children["040904B0"]
	for key, want := range map[string]string{"ProductName": s.Name, "FileDescription": s.Description, "ProductVersion": s.Version, "FileVersion": s.Version,
		"CompanyName": "", "InternalName": wantInternal, "LegalCopyright": "", "OriginalFilename": wantOrig} {
		field := table.children[key]
		if got, n := readUTF16(t, field.value); got != want || n != len(field.value) {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := root.children["VarFileInfo"].children["Translation"].value; !bytes.Equal(got, []byte{9, 4, 0xb0, 4}) {
		t.Errorf("translation %x", got)
	}
}

func TestFixedVersion(t *testing.T) {
	for _, c := range []struct {
		text   string
		ms, ls uint32
	}{
		{"1", 1 << 16, 0}, {"1.2.3", 1<<16 | 2, 3 << 16}, {"1.2.3-rc.1+build", 1<<16 | 2, 3 << 16}, {"0.0.7+dev", 0, 7 << 16}, {"65535.4.3.65535", 0xffff0004, 0x0003ffff},
	} {
		if ms, ls, err := fixedVersion(c.text); err != nil || ms != c.ms || ls != c.ls {
			t.Errorf("%s = %x:%x, %v", c.text, ms, ls, err)
		}
	}
	for _, bad := range []string{"", "v1", "-1", ".1", "1.", "1..2", "1.2.3.4.5", "65536", "1beta"} {
		if _, _, err := fixedVersion(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := versionResource(spec{Version: "1", Name: strings.Repeat("x", 1<<16)}); err == nil {
		t.Error("accepted oversized version resource")
	}
}

func TestWindowsResourcesWithoutIcon(t *testing.T) {
	s := spec{Version: "0.1.0"}
	obj, err := windowsResourceObject(s, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	f, err := pe.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatal(err)
	}
	data, err := f.Section(".rsrc").Data()
	if err != nil {
		t.Fatal(err)
	}
	assertWindowsResources(t, data, 0, s)
	for _, path := range []string{"icon.svg", "icon.icns", writePNG(t, 64, 32)} {
		s.Icon = path
		if _, err := windowsResourceObject(s, "amd64"); err == nil || !strings.Contains(err.Error(), "square") {
			t.Errorf("icon %q: %v", path, err)
		}
	}
}

func TestWindowsVersionBuildNumberPrereleaseAndID(t *testing.T) {
	s := spec{
		Target:      "windows/amd64",
		Exe:         "demo",
		Name:        "Demo App",
		ID:          "com.example.demo",
		Version:     "1.2.3-rc.1",
		BuildNumber: 77,
		Description: "Release candidate build",
	}
	obj, err := windowsResourceObject(s, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	f, err := pe.NewFile(bytes.NewReader(obj))
	if err != nil {
		t.Fatal(err)
	}
	data, err := f.Section(".rsrc").Data()
	if err != nil {
		t.Fatal(err)
	}
	assertWindowsResources(t, data, 0, s)

	// Conflicting 4-part version + -build-number must fail.
	s.Version = "1.2.3.4"
	if _, err := windowsResourceObject(s, "amd64"); err == nil {
		t.Fatal("expected error when 4-part -version conflicts with -build-number")
	}
}
