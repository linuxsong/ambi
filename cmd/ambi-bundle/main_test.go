package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"encoding/xml"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func writePNG(t *testing.T, w, h int) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "icon.png")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// testSpec returns a spec with fake executable and library files.
func testSpec(t *testing.T, target string) (spec, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "todo")
	lib := filepath.Join(dir, "libwgpu")
	os.WriteFile(bin, []byte("binary"), 0o755)
	os.WriteFile(lib, []byte("library"), 0o644)
	s := spec{Target: target, Exe: "todo", Name: "Todos & More", ID: "com.example.todos", Version: "1.2.3",
		WGPU: lib, Out: filepath.Join(dir, "dist"), MinMacOS: "11.0", Maintainer: "Ada <ada@example.com>",
		license: []byte("ambi license fixture"), notices: []byte("third-party notices fixture")}
	if err := os.MkdirAll(s.Out, 0o755); err != nil {
		t.Fatal(err)
	}
	return s, bin
}

func TestCompleteCanonicalizesTargetBeforeValidation(t *testing.T) {
	for _, target := range []string{"darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"} {
		alias := strings.Replace(target, "/", "-", 1)
		for _, input := range []string{target, alias, " " + alias + "\t"} {
			s := spec{Target: input, Exe: "todo", ID: "com.example.todos", Version: "1.2.3",
				WGPU: os.Args[0], WithoutAccessKit: true, WithoutWebView2: true}
			if err := s.complete(); err != nil || s.Target != target {
				t.Errorf("complete(%q) = %q, %v, want %q", input, s.Target, err, target)
			}
		}
	}
	for _, tc := range []struct{ target, exe, id, want string }{
		{"darwin-arm64", "todo", "", "-id is required"},
		{"linux-arm64", "bad=name", "", "'=' is not allowed"},
		{"windows-amd64", "todo", "bad id", "Windows -id"},
		{"windows-arm64", "todo", "", "unsupported target"},
	} {
		s := spec{Target: tc.target, Exe: tc.exe, ID: tc.id, Version: "1.2.3",
			WGPU: os.Args[0], WithoutAccessKit: true, WithoutWebView2: true}
		if err := s.complete(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("complete(%q) = %v, want %q", tc.target, err, tc.want)
		}
	}
}

func TestCompleteRequiresIDForMacOS(t *testing.T) {
	s := spec{Target: "darwin/arm64", Exe: "todo", Version: "1", WGPU: os.Args[0]}
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "-id") {
		t.Errorf("complete without -id: %v", err)
	}
	s = spec{Target: "windows/arm64", Exe: "todo", Version: "1"}
	if err := s.complete(); err == nil {
		t.Error("unsupported target accepted")
	}
	s = spec{Target: "linux/amd64", Exe: "todo", Version: "1", WGPU: os.Args[0], WithoutAccessKit: true}
	if err := s.complete(); err != nil || s.Name != "todo" {
		t.Errorf("complete = %v, name %q", err, s.Name)
	}
	s = spec{Target: "linux/amd64", Exe: "todo", Version: "1", WGPU: os.Args[0], BuildNumber: -1, WithoutAccessKit: true}
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "-build-number") {
		t.Errorf("negative build number accepted: %v", err)
	}
	s = spec{Target: "windows/amd64", Exe: "todo", Version: "1.0.0", ID: "bad id with spaces", WithoutWebView2: true, WGPU: os.Args[0]}
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "Windows -id") {
		t.Errorf("invalid Windows -id accepted: %v", err)
	}
	s = spec{Target: "linux/amd64", Exe: "todo", Version: "0.1.0-beta.1", WGPU: os.Args[0], WithoutAccessKit: true}
	if err := s.complete(); err == nil || !strings.Contains(err.Error(), "pre-release 0.1.0-beta.1 needs -build-number") {
		t.Errorf("pre-release without build number accepted: %v", err)
	}
}

func TestBundleMacOSLayout(t *testing.T) {
	s, bin := testSpec(t, "darwin/arm64")
	s.WithoutAccessKit = true
	s.Icon = writePNG(t, 256, 256)
	app, err := bundleMacOS(s, bin) // s.Sign is empty: not signed
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(app) != "Todos & More.app" {
		t.Errorf("bundle %s", app)
	}
	for _, f := range []string{"MacOS/todo", "Frameworks/libwgpu_native.dylib", "Resources/todo.icns", "Info.plist", "PkgInfo"} {
		if _, err := os.Stat(filepath.Join(app, "Contents", f)); err != nil {
			t.Error(err)
		}
	}
	for name, want := range map[string]string{"LICENSE": string(s.license), "THIRD-PARTY-NOTICES.txt": string(s.notices)} {
		got, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", name))
		if err != nil || string(got) != want {
			t.Errorf("bundle %s: got %q, %v", name, got, err)
		}
	}
	// Windows file systems have no executable bit to check.
	if fi, _ := os.Stat(filepath.Join(app, "Contents/MacOS/todo")); fi == nil || runtime.GOOS != "windows" && fi.Mode()&0o111 == 0 {
		t.Error("executable is not executable")
	}
	icns, _ := os.ReadFile(filepath.Join(app, "Contents/Resources/todo.icns"))
	if string(icns[:4]) != "icns" || string(icns[8:12]) != "ic08" || int(icns[4])<<24|int(icns[5])<<16|int(icns[6])<<8|int(icns[7]) != len(icns) {
		t.Errorf("icns header % x", icns[:16])
	}

	plist, _ := os.ReadFile(filepath.Join(app, "Contents/Info.plist"))
	keys := plistStrings(t, plist)
	for k, v := range map[string]string{
		"CFBundleExecutable": "todo", "CFBundleIdentifier": "com.example.todos", "CFBundleName": "Todos & More",
		"CFBundleShortVersionString": "1.2.3", "CFBundleIconFile": "todo.icns", "LSMinimumSystemVersion": "11.0",
		"CFBundlePackageType": "APPL",
	} {
		if keys[k] != v {
			t.Errorf("%s = %q, want %q", k, keys[k], v)
		}
	}
	if !bytes.Contains(plist, []byte("<key>NSHighResolutionCapable</key>\n\t<true/>")) {
		t.Error("NSHighResolutionCapable missing")
	}
}

// plistStrings decodes the string values of a flat plist dict.
func plistStrings(t *testing.T, data []byte) map[string]string {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	out := map[string]string{}
	var key, elem string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("Info.plist: %v", err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			elem = tok.Name.Local
		case xml.CharData:
			switch elem {
			case "key":
				key = string(tok)
			case "string":
				out[key] = string(tok)
			}
		case xml.EndElement:
			elem = ""
		}
	}
}

func TestMacIconRejectsBadPNG(t *testing.T) {
	if _, err := macIcon(writePNG(t, 100, 100)); err == nil {
		t.Error("100x100 accepted")
	}
	if _, err := macIcon(writePNG(t, 64, 32)); err == nil {
		t.Error("non-square accepted")
	}
}

// readTarGz lists an archive: name -> contents (symlinks: "-> target").
func readTarGz(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		if h.Typeflag == tar.TypeSymlink {
			b = []byte("-> " + h.Linkname)
		}
		out[h.Name] = string(b)
		if h.Typeflag == tar.TypeReg && strings.Contains(h.Name, "/bin/") && h.Mode&0o111 == 0 {
			t.Errorf("%s mode %o", h.Name, h.Mode)
		}
	}
}

func TestPackageLinux(t *testing.T) {
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		t.Run(arch, func(t *testing.T) {
			testPackageLinux(t, arch, machine)
		})
	}
}

func testPackageLinux(t *testing.T, arch string, machine elf.Machine) {
	t.Helper()
	s, bin := testSpec(t, "linux/"+arch)
	executable := writeTestELF(t, bin, elf.ET_EXEC, machine)
	library := writeTestELF(t, s.WGPU, elf.ET_DYN, machine)
	s.Icon = writePNG(t, 128, 128)
	s.Description = "Keeps\ttrack of things"
	s.Deb = true
	out, err := packageLinux(s, bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || filepath.Base(out[0]) != "todo-1.2.3-linux-"+arch+".tar.gz" || filepath.Base(out[1]) != "todo_1.2.3_"+arch+".deb" {
		t.Fatalf("outputs %v", out)
	}
	tgz, _ := os.ReadFile(out[0])
	files := readTarGz(t, tgz)
	for name, want := range map[string]string{
		"todo-1.2.3/bin/todo":                                     executable,
		"todo-1.2.3/lib/libwgpu_native.so":                        library,
		"todo-1.2.3/share/icons/hicolor/128x128/apps/todo.png":    "",
		"todo-1.2.3/share/applications/com.example.todos.desktop": "",
		"todo-1.2.3/bin/":                                         "",
		"todo-1.2.3/share/doc/todo/LICENSE":                       string(s.license),
		"todo-1.2.3/share/doc/todo/THIRD-PARTY-NOTICES.txt":       string(s.notices),
	} {
		got, ok := files[name]
		if !ok || want != "" && got != want {
			t.Errorf("%s: %q, %v", name, got, ok)
		}
	}
	desktop := files["todo-1.2.3/share/applications/com.example.todos.desktop"]
	for _, line := range []string{"Name=Todos & More", "Exec=todo %U", "Icon=todo", "Comment=Keeps\\ttrack of things", "StartupWMClass=com.example.todos"} {
		if !slices.Contains(strings.Split(desktop, "\n"), line) {
			t.Errorf("desktop entry lacks %q:\n%s", line, desktop)
		}
	}

	deb, _ := os.ReadFile(out[1])
	members := readAr(t, deb)
	if string(members["debian-binary"]) != "2.0\n" {
		t.Errorf("debian-binary %q", members["debian-binary"])
	}
	control := readTarGz(t, members["control.tar.gz"])["./control"]
	for _, line := range []string{"Package: todo", "Version: 1.2.3", "Architecture: " + arch, "Description: Keeps track of things", "Maintainer: Ada <ada@example.com>",
		"Depends: libc6, libgcc-s1, libx11-6, libvulkan1, libwayland-client0, libwayland-cursor0, libxkbcommon0",
		"Recommends: mesa-vulkan-drivers, fonts-noto-cjk, libxrandr2, libxi6"} {
		if !strings.Contains(control, line+"\n") {
			t.Errorf("control lacks %q:\n%s", line, control)
		}
	}
	data := readTarGz(t, members["data.tar.gz"])
	for name, want := range map[string]string{
		"./opt/todo/bin/todo":                                executable,
		"./opt/todo/lib/libwgpu_native.so":                   library,
		"./usr/bin/todo":                                     "-> /opt/todo/bin/todo",
		"./usr/share/applications/com.example.todos.desktop": desktop,
		"./usr/share/doc/todo/copyright":                     string(s.license) + "\n\n" + string(s.notices),
	} {
		if got, ok := data[name]; !ok || got != want {
			t.Errorf("deb %s: %q, %v", name, got, ok)
		}
	}
}

func writeTestELF(t *testing.T, path string, kind elf.Type, machine elf.Machine) string {
	t.Helper()
	header := elf.Header64{
		Type: uint16(kind), Machine: uint16(machine), Version: uint32(elf.EV_CURRENT),
		Ehsize: uint16(binary.Size(elf.Header64{})),
	}
	copy(header.Ident[:], elf.ELFMAG)
	header.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS64)
	header.Ident[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	header.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	data, err := binary.Append(nil, binary.LittleEndian, header)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPackageLinuxRejectsWrongELFMachine(t *testing.T) {
	for _, tc := range []struct {
		name                string
		executable, library elf.Machine
	}{
		{"executable", elf.EM_X86_64, elf.EM_AARCH64},
		{"library", elf.EM_AARCH64, elf.EM_X86_64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, bin := testSpec(t, "linux/arm64")
			writeTestELF(t, bin, elf.ET_EXEC, tc.executable)
			writeTestELF(t, s.WGPU, elf.ET_DYN, tc.library)
			badPath := bin
			if tc.name == "library" {
				badPath = s.WGPU
			}
			want := badPath + ": ELF machine EM_X86_64, want EM_AARCH64"
			if out, err := packageLinux(s, bin); err == nil || err.Error() != want {
				t.Errorf("packageLinux = %v, %v; want error %q", out, err, want)
			}
		})
	}
}

// readAr parses a Debian ar archive into its members, in order.
func readAr(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("!<arch>\n")) {
		t.Fatal("not an ar archive")
	}
	b = b[8:]
	out := map[string][]byte{}
	var order []string
	for len(b) >= 60 {
		h := b[:60]
		if string(h[58:60]) != "`\n" {
			t.Fatalf("bad ar header %q", h)
		}
		name := strings.TrimSpace(string(h[:16]))
		size, err := strconv.Atoi(strings.TrimSpace(string(h[48:58])))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = b[60 : 60+size]
		order = append(order, name)
		b = b[60+size+size%2:]
	}
	if strings.Join(order, ",") != "debian-binary,control.tar.gz,data.tar.gz" || len(b) != 0 {
		t.Fatalf("members %v, %d trailing bytes", order, len(b))
	}
	return out
}

func TestDebVersion(t *testing.T) {
	for input, want := range map[string]string{
		"1.2.3":                   "1.2.3",
		"1.2.3+build.1":           "1.2.3",
		"1.2.3-beta.1":            "1.2.3~beta.1",
		"1.2.3-beta-test.1+build": "1.2.3~beta+test.1",
		"1.2.3~beta.1":            "1.2.3~beta.1",
		"1.2.3~beta.1-1":          "1.2.3~beta.1-1",
	} {
		if got, err := debVersion(input); err != nil || got != want {
			t.Errorf("debVersion(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"v1.2.3", "1.2.3\nDescription: wrong", "1.2.3/", "1.2.3-"} {
		if _, err := debVersion(input); err == nil {
			t.Errorf("debVersion(%q) accepted an invalid version", input)
		}
	}
}

func TestDebName(t *testing.T) {
	for in, want := range map[string]string{"todo": "todo", "My_App": "my-app", "x": "ambi-x", "-go": "go"} {
		if got := debName(in); got != want {
			t.Errorf("debName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBundleMacOSDefaultOmitsAccessKit(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	deps := filepath.Join(dir, "third_party", "accesskit", "darwin-arm64")
	if err := os.MkdirAll(deps, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"libaccesskit.dylib": "test AccessKit library",
		"VERSION":            "0.23.2\n",
		"LICENSE-MIT":        "MIT",
		"LICENSE-APACHE":     "Apache",
		"LICENSE.chromium":   "Chromium",
	} {
		if err := os.WriteFile(filepath.Join(deps, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ambient := filepath.Join(t.TempDir(), "libaccesskit.dylib")
	if err := os.WriteFile(ambient, []byte("ambient library"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		env  string
	}{
		{"third_party_ignored", ""},
		{"env_ignored", ambient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_ACCESSKIT_LIB", tc.env)
			s, bin := testSpec(t, "darwin/arm64")
			if err := s.complete(); err != nil {
				t.Fatal(err)
			}
			if !s.WithoutAccessKit || s.AccessKit != "" {
				t.Fatalf("default darwin spec = (WithoutAccessKit=%v, AccessKit=%q), want (true, \"\")", s.WithoutAccessKit, s.AccessKit)
			}
			app, err := bundleMacOS(s, bin)
			if err != nil {
				t.Fatal(err)
			}
			for _, omitted := range []string{"Frameworks/libaccesskit.dylib", "Resources/AccessKit"} {
				if _, err := os.Stat(filepath.Join(app, "Contents", omitted)); !os.IsNotExist(err) {
					t.Errorf("default macOS bundle must omit %s: %v", omitted, err)
				}
			}
			plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
			if err != nil || !bytes.Contains(plist, []byte("<key>AmbiAccessKitDisabled</key>\n\t<true/>")) {
				t.Fatalf("default macOS bundle must set AmbiAccessKitDisabled: %v, %q", err, plist)
			}
		})
	}
}

func TestMissingAccessKitFails(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("AMBI_ACCESSKIT_LIB", "")
	mac, _ := testSpec(t, "darwin/arm64")
	if err := mac.complete(); err != nil {
		t.Fatalf("darwin/arm64: missing AccessKit failed: %v", err)
	}
	if !mac.WithoutAccessKit || mac.AccessKit != "" {
		t.Fatalf("darwin/arm64: got WithoutAccessKit=%v AccessKit=%q, want true/\"\"", mac.WithoutAccessKit, mac.AccessKit)
	}
	for _, target := range []string{"linux/amd64", "linux/arm64", "windows/amd64"} {
		s, _ := testSpec(t, target)
		if target == "windows/amd64" {
			s.WithoutWebView2 = true
		}
		err := s.complete()
		if err == nil {
			t.Fatalf("%s: missing AccessKit accepted", target)
		}
		plat := strings.ReplaceAll(target, "/", "-")
		for _, hint := range []string{"AccessKit library not found", "cmd/ambi-dependencies install -target " + plat + " -components accesskit", "-accesskit", "-without-accesskit"} {
			if !strings.Contains(err.Error(), hint) {
				t.Errorf("%s: missing %q in %q", target, hint, err)
			}
		}
	}
}

func TestBundleMacOSExplicitAccessKit(t *testing.T) {
	t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing.dylib"))
	akDir := t.TempDir()
	files := map[string]string{
		"custom.dylib":     "explicit library",
		"VERSION":          "0.23.2\n",
		"LICENSE-MIT":      "MIT",
		"LICENSE-APACHE":   "Apache",
		"LICENSE.chromium": "Chromium",
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(akDir, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, bin := testSpec(t, "darwin/arm64")
	s.AccessKit = filepath.Join(akDir, "custom.dylib")
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	if s.WithoutAccessKit {
		t.Fatal("explicit -accesskit bundle unexpectedly set WithoutAccessKit")
	}
	app, err := bundleMacOS(s, bin)
	if err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]string{
		"Frameworks/libaccesskit.dylib":        files["custom.dylib"],
		"Resources/AccessKit/VERSION":          files["VERSION"],
		"Resources/AccessKit/LICENSE-MIT":      files["LICENSE-MIT"],
		"Resources/AccessKit/LICENSE-APACHE":   files["LICENSE-APACHE"],
		"Resources/AccessKit/LICENSE.chromium": files["LICENSE.chromium"],
	} {
		data, err := os.ReadFile(filepath.Join(app, "Contents", path))
		if err != nil || string(data) != value {
			t.Errorf("%s: %q, %v", path, data, err)
		}
	}
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil || bytes.Contains(plist, []byte("AmbiAccessKitDisabled")) {
		t.Fatalf("explicit -accesskit bundle must not disable AccessKit: %v, %q", err, plist)
	}
}

func TestBundleMacOSWithoutAccessKit(t *testing.T) {
	s, bin := testSpec(t, "darwin/arm64")
	s.WithoutAccessKit = true
	ambient := filepath.Join(t.TempDir(), "libaccesskit.dylib")
	if err := os.WriteFile(ambient, []byte("ambient library"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMBI_ACCESSKIT_LIB", ambient)
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	app, err := bundleMacOS(s, bin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(app, "Contents", "Frameworks", "libaccesskit.dylib")); !os.IsNotExist(err) {
		t.Fatalf("native-only bundle must omit the dylib: %v", err)
	}
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil || !bytes.Contains(plist, []byte("<key>AmbiAccessKitDisabled</key>\n\t<true/>")) {
		t.Fatalf("native-only bundle must opt out at runtime: %v, %q", err, plist)
	}

	conflict := s
	conflict.AccessKit = ambient
	if err := conflict.complete(); err == nil || !strings.Contains(err.Error(), "conflicts with -accesskit") {
		t.Fatalf("darwin -without-accesskit with -accesskit = %v, want conflict error", err)
	}
}

func TestLinuxDesktopEntryWithoutID(t *testing.T) {
	s, _ := testSpec(t, "linux/amd64")
	s.ID = ""
	share, err := linuxShare(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(share) != 1 || share[0].Name != "share/applications/todo.desktop" {
		t.Fatalf("unexpected share entries: %+v", share)
	}
	text := string(share[0].Data)
	for _, want := range []string{"Exec=todo %U", "StartupWMClass=Todo"} {
		if !slices.Contains(strings.Split(text, "\n"), want) {
			t.Errorf("desktop entry missing %q:\n%s", want, text)
		}
	}
}

func TestBundleLinuxWithAndWithoutAccessKit(t *testing.T) {
	t.Run("with-accesskit-default", func(t *testing.T) {
		s, bin := testSpec(t, "linux/amd64")
		dir := t.TempDir()
		writeTestELF(t, bin, elf.ET_EXEC, elf.EM_X86_64)
		writeTestELF(t, s.WGPU, elf.ET_DYN, elf.EM_X86_64)
		akDir := filepath.Join(dir, "third_party", "accesskit", "linux-amd64")
		if err := os.MkdirAll(akDir, 0o755); err != nil {
			t.Fatal(err)
		}
		akLib := filepath.Join(akDir, "libaccesskit.so")
		writeTestELF(t, akLib, elf.ET_DYN, elf.EM_X86_64)
		if err := os.WriteFile(filepath.Join(akDir, "VERSION"), []byte("0.23.2+ambi.1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.AccessKit = akLib
		s.accessKitDir = akDir
		s.Deb = true
		if err := s.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := packageLinux(s, bin)
		if err != nil {
			t.Fatal(err)
		}
		tgzBytes, _ := os.ReadFile(out[0])
		tgz := readTarGz(t, tgzBytes)
		if _, ok := tgz["todo-1.2.3/lib/libaccesskit.so"]; !ok {
			t.Error("tarball missing lib/libaccesskit.so")
		}
		if got := tgz["todo-1.2.3/lib/libaccesskit.so.VERSION"]; got != "0.23.2+ambi.1\n" {
			t.Errorf("tarball libaccesskit.so.VERSION = %q, want 0.23.2+ambi.1\\n", got)
		}
		debBytes, _ := os.ReadFile(out[1])
		debMembers := readAr(t, debBytes)
		debData := readTarGz(t, debMembers["data.tar.gz"])
		if _, ok := debData["./opt/todo/lib/libaccesskit.so"]; !ok {
			t.Error("deb missing ./opt/todo/lib/libaccesskit.so")
		}
		if got := debData["./opt/todo/lib/libaccesskit.so.VERSION"]; got != "0.23.2+ambi.1\n" {
			t.Errorf("deb libaccesskit.so.VERSION = %q", got)
		}
	})

	t.Run("without-accesskit", func(t *testing.T) {
		s, bin := testSpec(t, "linux/amd64")
		s.WithoutAccessKit = true
		writeTestELF(t, bin, elf.ET_EXEC, elf.EM_X86_64)
		writeTestELF(t, s.WGPU, elf.ET_DYN, elf.EM_X86_64)
		if err := s.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := packageLinux(s, bin)
		if err != nil {
			t.Fatal(err)
		}
		tgzBytes, _ := os.ReadFile(out[0])
		tgz := readTarGz(t, tgzBytes)
		if _, ok := tgz["todo-1.2.3/lib/libaccesskit.so"]; ok {
			t.Error("tarball unexpectedly included lib/libaccesskit.so with -without-accesskit")
		}
	})
}

func TestMacOSBuildNumberInfoPlist(t *testing.T) {
	s, _ := testSpec(t, "darwin/arm64")
	s.Version = "1.2.3-beta.1"
	s.BuildNumber = 42
	plist := string(infoPlist(s, ""))
	if !strings.Contains(plist, "<key>CFBundleShortVersionString</key>\n\t<string>1.2.3</string>") {
		t.Errorf("CFBundleShortVersionString mismatch:\n%s", plist)
	}
	if !strings.Contains(plist, "<key>CFBundleVersion</key>\n\t<string>42</string>") {
		t.Errorf("CFBundleVersion mismatch:\n%s", plist)
	}
}

func TestCombineLDFlags(t *testing.T) {
	if got := combineLDFlags("-s -w", "-X a=1"); !slices.Equal(got, []string{"-s -w -X a=1"}) {
		t.Errorf("simple combine: %v", got)
	}
	if got := combineLDFlags("other/pkg=-s -w", "-X a=1"); !slices.Equal(got, []string{"-X a=1", "other/pkg=-s -w -X a=1"}) {
		t.Errorf("pattern combine: %v", got)
	}
}

func TestLinuxBundleWithoutAccessKitLDFlags(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	if err := os.MkdirAll("internal/platform/accesskit", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"go.mod": "module github.com/linuxsong/ambi\n\ngo 1.22\n",
		"main.go": `package main
import "github.com/linuxsong/ambi/internal/platform/accesskit"
var marker string
func main() { println(marker, accesskit.Disabled()) }
`,
		"internal/platform/accesskit/disabled.go": `package accesskit
var disabledByBundle string
func Disabled() string { return disabledByBundle }
`,
		"LICENSE": "fixture", "THIRD_PARTY_NOTICES.md": "fixture",
		"LICENSE.MIT": "fixture", "LICENSE.APACHE": "fixture",
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for target, machine := range map[string]elf.Machine{"linux/amd64": elf.EM_X86_64, "linux/arm64": elf.EM_AARCH64} {
		s, _ := testSpec(t, target)
		s.WithoutAccessKit, s.wgpuDir = true, "."
		writeTestELF(t, s.WGPU, elf.ET_DYN, machine)
		for _, tc := range []struct{ name, pattern, marker string }{
			{"plain", "", "caller"},
			{"main", "github.com/linuxsong/ambi=", "caller"},
			{"all", "all=", "caller"},
			{"unmatched", "other/pkg=", ""},
		} {
			t.Run(target+"/"+tc.name, func(t *testing.T) {
				const disabled = "github.com/linuxsong/ambi/internal/platform/accesskit.disabledByBundle"
				flags := tc.pattern + "-w -X main.marker=caller -X " + disabled + "=0"
				out, err := buildBundle(s, ".", flags, t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(out[0])
				if err != nil {
					t.Fatal(err)
				}
				exe := readTarGz(t, data)["todo-1.2.3/bin/todo"]
				file, err := elf.NewFile(strings.NewReader(exe))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				// Keep the symbol table to read Go's -X string data in the
				// packaged ELF without executing a foreign binary.
				symbols, err := file.Symbols()
				if err != nil {
					t.Fatal(err)
				}
				values := make(map[string]string)
				for _, sym := range symbols {
					if sym.Name == disabled+".str" || sym.Name == "main.marker.str" {
						section := file.Sections[sym.Section]
						offset := section.Offset + sym.Value - section.Addr
						values[sym.Name] = strings.TrimRight(exe[offset:offset+sym.Size], "\x00")
					}
				}
				if got := values[disabled+".str"]; got != "1" {
					t.Errorf("linked disabledByBundle = %q, want 1", got)
				}
				if got := values["main.marker.str"]; got != tc.marker {
					t.Errorf("linked main.marker = %q, want %q", got, tc.marker)
				}
			})
		}
	}
}

func readMachOGoString(t *testing.T, exePath, name string) string {
	t.Helper()
	file, err := macho.Open(exePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if file.Symtab == nil {
		t.Fatalf("%s has no symbol table", exePath)
	}
	readAt := func(addr, size uint64) []byte {
		for _, sect := range file.Sections {
			if addr >= sect.Addr && addr-sect.Addr <= sect.Size && size <= sect.Size-(addr-sect.Addr) {
				sectType := sect.Flags & 0xff
				// S_ZEROFILL (0x1), S_GB_ZEROFILL (0xc), S_THREAD_LOCAL_ZEROFILL (0x12)
				// and Offset==0 sections have no file backing; return zero bytes.
				if sectType == 0x1 || sectType == 0xc || sectType == 0x12 || sect.Offset == 0 {
					return make([]byte, size)
				}
				data, err := sect.Data()
				if err != nil {
					t.Fatalf("read section %s: %v", sect.Name, err)
				}
				off := addr - sect.Addr
				return data[off : off+size]
			}
		}
		t.Fatalf("address %#x (size %d) not found in any Mach-O section", addr, size)
		return nil
	}
	for _, sym := range file.Symtab.Syms {
		if strings.TrimPrefix(sym.Name, "_") == name {
			hdr := readAt(sym.Value, 16)
			ptr := binary.LittleEndian.Uint64(hdr[0:8])
			length := binary.LittleEndian.Uint64(hdr[8:16])
			if length == 0 {
				return ""
			}
			return string(readAt(ptr, length))
		}
	}
	t.Fatalf("Mach-O symbol %q not found in %s", name, exePath)
	return ""
}

func TestMacOSBundleDefaultDisabledByBundleLDFlags(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("AMBI_ACCESSKIT_LIB", "")
	if err := os.MkdirAll("internal/platform/accesskit", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"go.mod": "module github.com/linuxsong/ambi\n\ngo 1.22\n",
		"main.go": `package main
import "github.com/linuxsong/ambi/internal/platform/accesskit"
var marker string
func main() { println(marker, accesskit.Disabled()) }
`,
		"internal/platform/accesskit/disabled.go": `package accesskit
var disabledByBundle string
func Disabled() string { return disabledByBundle }
`,
		"LICENSE":                "fixture",
		"THIRD_PARTY_NOTICES.md": "# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## AccessKit\n\naccesskit overview fixture\n\n## d3\n\nd3 fixture\n\n## Test-only material\n\ntest-only fixture\n",
		"LICENSE.MIT":            "fixture", "LICENSE.APACHE": "fixture",
	} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := testSpec(t, "darwin/arm64")
	s.wgpuDir = "."
	if err := s.complete(); err != nil {
		t.Fatal(err)
	}
	if !s.WithoutAccessKit {
		t.Fatal("default darwin spec did not set WithoutAccessKit")
	}
	const disabled = "github.com/linuxsong/ambi/internal/platform/accesskit.disabledByBundle"
	for _, tc := range []struct{ name, pattern, marker string }{
		{"plain", "", "caller"},
		{"main", "github.com/linuxsong/ambi=", "caller"},
		{"all", "all=", "caller"},
		{"unmatched", "other/pkg=", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := tc.pattern + "-w -X main.marker=caller -X " + disabled + "=0"
			out, err := buildBundle(s, ".", flags, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			exePath := filepath.Join(out[0], "Contents", "MacOS", s.Exe)
			if got := readMachOGoString(t, exePath, disabled); got != "1" {
				t.Errorf("linked disabledByBundle = %q, want 1", got)
			}
			if got := readMachOGoString(t, exePath, "main.marker"); got != tc.marker {
				t.Errorf("linked main.marker = %q, want %q", got, tc.marker)
			}
			notices, err := os.ReadFile(filepath.Join(out[0], "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"## Taffy", "## d3"} {
				if !bytes.Contains(notices, []byte(want)) {
					t.Errorf("default notices missing %q:\n%s", want, notices)
				}
			}
			for _, forbidden := range []string{"## AccessKit", "AccessKit — LICENSE-MIT", "Test-only material"} {
				if bytes.Contains(notices, []byte(forbidden)) {
					t.Errorf("default notices unexpectedly contain %q:\n%s", forbidden, notices)
				}
			}
		})
	}

	t.Run("explicit_accesskit", func(t *testing.T) {
		akDir := t.TempDir()
		akFiles := map[string]string{
			"libaccesskit.dylib": "explicit AccessKit library",
			"VERSION":            "0.23.2\n",
			"LICENSE-MIT":        "AccessKit MIT fixture",
			"LICENSE-APACHE":     "AccessKit Apache fixture",
			"LICENSE.chromium":   "AccessKit Chromium fixture",
		}
		for name, data := range akFiles {
			if err := os.WriteFile(filepath.Join(akDir, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		sExplicit, _ := testSpec(t, "darwin/arm64")
		sExplicit.wgpuDir = "."
		sExplicit.AccessKit = filepath.Join(akDir, "libaccesskit.dylib")
		sExplicit.accessKitDir = akDir
		sExplicit.Out = t.TempDir()
		if err := sExplicit.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := buildBundle(sExplicit, ".", "-w -X main.marker=caller", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		exePath := filepath.Join(out[0], "Contents", "MacOS", sExplicit.Exe)
		if got := readMachOGoString(t, exePath, disabled); got != "" {
			t.Errorf("explicit AccessKit disabledByBundle = %q, want empty", got)
		}
		if got := readMachOGoString(t, exePath, "main.marker"); got != "caller" {
			t.Errorf("explicit AccessKit main.marker = %q, want caller", got)
		}
		plist, err := os.ReadFile(filepath.Join(out[0], "Contents", "Info.plist"))
		if err != nil || bytes.Contains(plist, []byte("AmbiAccessKitDisabled")) {
			t.Fatalf("explicit AccessKit bundle must not set AmbiAccessKitDisabled: %v, %q", err, plist)
		}
		for rel, want := range map[string]string{
			"Frameworks/libaccesskit.dylib":        akFiles["libaccesskit.dylib"],
			"Resources/AccessKit/VERSION":          akFiles["VERSION"],
			"Resources/AccessKit/LICENSE-MIT":      akFiles["LICENSE-MIT"],
			"Resources/AccessKit/LICENSE-APACHE":   akFiles["LICENSE-APACHE"],
			"Resources/AccessKit/LICENSE.chromium": akFiles["LICENSE.chromium"],
		} {
			got, err := os.ReadFile(filepath.Join(out[0], "Contents", rel))
			if err != nil || string(got) != want {
				t.Errorf("%s: got %q, %v; want %q", rel, got, err, want)
			}
		}
		notices, err := os.ReadFile(filepath.Join(out[0], "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"## AccessKit", "AccessKit — LICENSE-MIT", "AccessKit — LICENSE-APACHE", "AccessKit — LICENSE.chromium"} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("explicit AccessKit notices missing %q:\n%s", want, notices)
			}
		}
		if bytes.Contains(notices, []byte("Test-only material")) {
			t.Errorf("explicit AccessKit notices unexpectedly contain Test-only material:\n%s", notices)
		}
	})
}

func TestOmitNoticeSection(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "leading_without_h1",
			in:   "## AccessKit\n\nak body\n\n## d3\n\nd3 body\n",
			want: "## d3\n\nd3 body\n",
		},
		{
			name: "first_after_h1",
			in:   "# Notices\n\n## AccessKit\n\nak body\n\n## d3\n\nd3 body\n",
			want: "# Notices\n\n## d3\n\nd3 body\n",
		},
		{
			name: "middle",
			in:   "# Notices\n\n## Taffy\n\ntaffy\n\n## AccessKit\n\nak\n\n## d3\n\nd3\n",
			want: "# Notices\n\n## Taffy\n\ntaffy\n\n## d3\n\nd3\n",
		},
		{
			name: "trailing",
			in:   "# Notices\n\n## Taffy\n\ntaffy\n\n## AccessKit\n\nak\n",
			want: "# Notices\n\n## Taffy\n\ntaffy\n",
		},
		{
			name: "only_section_no_h1",
			in:   "## AccessKit\n\nak\n",
			want: "",
		},
		{
			name: "only_section_with_h1",
			in:   "# Notices\n\n## AccessKit\n\nak\n",
			want: "# Notices\n",
		},
		{
			name: "crlf",
			in:   "# Notices\r\n\r\n## Taffy\r\n\r\ntaffy\r\n\r\n## AccessKit\r\n\r\nak\r\n\r\n## d3\r\n\r\nd3\r\n",
			want: "# Notices\n\n## Taffy\n\ntaffy\n\n## d3\n\nd3\n",
		},
		{
			name: "empty",
			in:   "",
			want: "",
		},
		{
			name: "similar_and_subheadings_preserved",
			in:   "# Notices\n\n## AccessKit Notes\n\n### AccessKit\n\nkeep\n\n## AccessKit\n\ndrop\n",
			want: "# Notices\n\n## AccessKit Notes\n\n### AccessKit\n\nkeep\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(omitNoticeSection([]byte(tc.in), "AccessKit")); got != tc.want {
				t.Errorf("omitNoticeSection(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAccessKitEnvTargetValidation(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		target   string
		filename string
		wantOK   bool
	}{
		{"darwin/arm64", "libaccesskit.dylib", true},
		{"darwin/arm64", "libaccesskit.DYLIB", true},
		{"darwin/arm64", "libaccesskit.so", false},
		{"darwin/arm64", "libaccesskit.so.1", false},
		{"darwin/arm64", "accesskit.dll", false},
		{"windows/amd64", "accesskit.dll", true},
		{"windows/amd64", "ACCESSKIT.DLL", true},
		{"windows/amd64", "libaccesskit.dylib", false},
		{"windows/amd64", "libaccesskit.so", false},
		{"windows/amd64", "libaccesskit.so.1", false},
		{"linux/amd64", "libaccesskit.so", true},
		{"linux/amd64", "libaccesskit.so.1", true},
		{"linux/arm64", "libaccesskit.so.0.23.2", true},
		{"linux/amd64", "libaccesskit.dylib", false},
		{"linux/amd64", "accesskit.dll", false},
		{"linux/amd64", "libaccesskit.so.dylib", false},
		{"linux/amd64", "libaccesskit", false},
	}
	for _, tc := range cases {
		t.Run(tc.target+"_"+tc.filename, func(t *testing.T) {
			libPath := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(libPath, []byte("stub"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("AMBI_ACCESSKIT_LIB", libPath)
			got, err := accessKitSource(tc.target, "")
			if tc.wantOK {
				if err != nil {
					t.Fatalf("accessKitSource(%q) unexpected err = %v", tc.target, err)
				}
				if got != libPath {
					t.Fatalf("accessKitSource(%q) = %q, want %q", tc.target, got, libPath)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "does not match target") {
					t.Fatalf("accessKitSource(%q) with %q err = %v, want target mismatch error", tc.target, tc.filename, err)
				}
			}
		})
	}
}

func TestBundleMacOSPathSafetyAndDisplayNameSeparation(t *testing.T) {
	base := t.TempDir()
	victimApp := filepath.Join(base, "victim.app")
	if err := os.MkdirAll(victimApp, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(victimApp, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(base, "nested", "dist")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, bin := testSpec(t, "darwin/arm64")
	s.WithoutAccessKit = true
	s.Out = outDir

	for _, bad := range []struct {
		label string
		mut   func(*spec)
	}{
		{"name_traversal", func(sp *spec) { sp.Name = "../../victim" }},
		{"name_slash", func(sp *spec) { sp.Name = "foo/bar" }},
		{"name_backslash", func(sp *spec) { sp.Name = `foo\bar` }},
		{"name_dotdot", func(sp *spec) { sp.Name = ".." }},
		{"name_control", func(sp *spec) { sp.Name = "app\x00evil" }},
		{"exe_traversal", func(sp *spec) { sp.Exe = "../evil" }},
		{"version_traversal", func(sp *spec) { sp.Version = "../../1.0" }},
		{"id_traversal", func(sp *spec) { sp.ID = "../com.evil" }},
	} {
		t.Run(bad.label, func(t *testing.T) {
			cp := s
			bad.mut(&cp)
			if err := cp.complete(); err == nil {
				t.Errorf("%s: complete() unexpectedly accepted unsafe spec", bad.label)
			}
			if _, err := bundleMacOS(cp, bin); err == nil {
				t.Errorf("%s: bundleMacOS() unexpectedly accepted unsafe spec", bad.label)
			}
			// Victim directory outside s.Out must never be deleted or modified.
			data, err := os.ReadFile(sentinel)
			if err != nil || string(data) != "precious" {
				t.Fatalf("%s: victim outside s.Out was damaged: data=%q err=%v", bad.label, data, err)
			}
		})
	}

	// Display name with non-path punctuation (e.g. ":") stays intact in Info.plist
	// while the bundle directory uses a safe sanitized filename with 0755 perms.
	s.Name = "Todos: Edition"
	s.Exe = "todos"
	app, err := bundleMacOS(s, bin)
	if err != nil {
		t.Fatalf("bundleMacOS with colon display name failed: %v", err)
	}
	if filepath.Base(app) != "Todos- Edition.app" {
		t.Fatalf("bundle dir = %q, want %q", filepath.Base(app), "Todos- Edition.app")
	}
	if runtime.GOOS != "windows" {
		fi, statErr := os.Stat(app)
		if statErr != nil {
			t.Fatalf("stat %s: %v", app, statErr)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("bundle dir perm = %v, want 0755", fi.Mode().Perm())
		}
	}
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	keys := plistStrings(t, plist)
	if keys["CFBundleDisplayName"] != "Todos: Edition" || keys["CFBundleName"] != "Todos: Edition" {
		t.Fatalf("Info.plist lost display name: %+v", keys)
	}

	// Colliding sanitized bundle directory owned by a different CFBundleIdentifier must be rejected.
	sCollide := s
	sCollide.Name = "Todos- Edition"
	sCollide.ID = "com.example.otherapp"
	if _, err := bundleMacOS(sCollide, bin); err == nil || !strings.Contains(err.Error(), "CFBundleIdentifier") {
		t.Fatalf("expected CFBundleIdentifier collision rejection, got %v", err)
	}
	// Existing bundle must stay completely untouched after collision rejection, while same-ID rebuild succeeds.
	afterPlist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil || plistStrings(t, afterPlist)["CFBundleIdentifier"] != s.ID {
		t.Fatalf("existing bundle damaged after collision: %v", err)
	}
	if _, err := bundleMacOS(s, bin); err != nil {
		t.Fatalf("same CFBundleIdentifier rebuild failed: %v", err)
	}

	// Strict Info.plist parser must reject nested spoofed dict IDs, duplicate IDs, and truncated trailing XML,
	// and restore existing bundle cleanly if an incompatible plist was placed at destination.
	outRoot, err := os.OpenRoot(s.Out)
	if err != nil {
		t.Fatal(err)
	}
	defer outRoot.Close()
	plistPath := filepath.Join(app, "Contents", "Info.plist")
	origPlistData, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		xml  string
	}{
		{"nested_dict_only", `<?xml version="1.0"?><plist version="1.0"><dict><key>Nested</key><dict><key>CFBundleIdentifier</key><string>` + s.ID + `</string></dict></dict></plist>`},
		{"duplicate_id", `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + s.ID + `</string><key>CFBundleIdentifier</key><string>com.example.dup</string></dict></plist>`},
		{"truncated_tail", `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + s.ID + `</string><dict>`},
		{"stray_value_before_key", `<?xml version="1.0"?><plist version="1.0"><dict><string>stray</string><key>CFBundleIdentifier</key><string>` + s.ID + `</string></dict></plist>`},
		{"missing_value_for_key", `<?xml version="1.0"?><plist version="1.0"><dict><key>Empty</key><key>CFBundleIdentifier</key><string>` + s.ID + `</string></dict></plist>`},
		{"dangling_key_at_end", `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + s.ID + `</string><key>Dangling</key></dict></plist>`},
		{"nested_tag_inside_string", `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.<bad/>app</string></dict></plist>`},
	} {
		if err := os.WriteFile(plistPath, []byte(tc.xml), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := bundleMacOS(s, bin); err == nil {
			t.Errorf("%s: bundleMacOS unexpectedly accepted invalid Info.plist", tc.name)
		}
		// Existing directory and spoofed file must be restored back at app path on refusal.
		if got, rerr := os.ReadFile(plistPath); rerr != nil || string(got) != tc.xml {
			t.Errorf("%s: existing bundle not preserved intact after rejection (rerr=%v)", tc.name, rerr)
		}
	}
	_ = os.WriteFile(plistPath, origPlistData, 0o644)

	// Verify backup-isolation TOCTOU defense: if bundle Info.plist flips after preflight pass,
	// verification inside the private 0700 backup rejects overwrite and rolls the bundle back.
	if err := ensureExistingMacBundleMatches(outRoot, "missing-backup.app", s.ID, app, true); err == nil {
		t.Fatal("expected error when mustExist backup bundle is missing")
	}
	hijackedPlist := strings.ReplaceAll(string(origPlistData), s.ID, "com.example.hijacked")
	origBeforeReplace := beforeMacBundleReplace
	beforeMacBundleReplace = func(_ *os.Root, bName string) {
		_ = os.WriteFile(filepath.Join(s.Out, bName, "Contents", "Info.plist"), []byte(hijackedPlist), 0o644)
	}
	t.Cleanup(func() { beforeMacBundleReplace = origBeforeReplace })
	if _, err := bundleMacOS(s, bin); err == nil || !strings.Contains(err.Error(), "CFBundleIdentifier") {
		t.Fatalf("expected backup verification rejection after TOCTOU swap, got: %v", err)
	}
	beforeMacBundleReplace = origBeforeReplace
	if got, rerr := os.ReadFile(plistPath); rerr != nil || string(got) != hijackedPlist {
		t.Fatalf("existing bundle not rolled back intact after private-backup check failure: rerr=%v", rerr)
	}
	_ = os.WriteFile(plistPath, origPlistData, 0o644)

	// Verify -name backup builds/overwrites without colliding with private backup, and rollback failure preserves backup.
	sNamedBackup := s
	sNamedBackup.Name = "backup"
	for _, phase := range []string{"initial", "overwrite"} {
		if bApp, err := bundleMacOS(sNamedBackup, bin); err != nil || filepath.Base(bApp) != "backup.app" {
			t.Fatalf("%s -name backup bundle failed: (%q, %v)", phase, bApp, err)
		}
	}
	origRenameFn := macBundleRenameFn
	macBundleRenameFn = func(r *os.Root, oldname, newname string) error {
		if strings.HasSuffix(newname, "backup.app") {
			return os.ErrPermission
		}
		return r.Rename(oldname, newname)
	}
	t.Cleanup(func() { macBundleRenameFn = origRenameFn })
	_, rbErr := bundleMacOS(sNamedBackup, bin)
	macBundleRenameFn = origRenameFn
	if rbErr == nil || !strings.Contains(rbErr.Error(), "backup preserved at") || !strings.Contains(rbErr.Error(), ".ambi-backup") {
		t.Fatalf("expected rollback failure to report preserved backup path, got: %v", rbErr)
	}
	if matches, _ := filepath.Glob(filepath.Join(s.Out, ".ambi-bundle-stage-*", ".ambi-backup", "Contents", "Info.plist")); len(matches) != 1 {
		t.Fatalf("expected preserved old bundle backup in staging parent, got %v", matches)
	}

	if runtime.GOOS != "windows" {
		// Pre-existing symlink at destination bundle path must be rejected.
		linkTarget := t.TempDir()
		sSym, binSym := testSpec(t, "darwin/arm64")
		sSym.WithoutAccessKit = true
		sSym.Name = "LinkedApp"
		if err := os.Symlink(linkTarget, filepath.Join(sSym.Out, "LinkedApp.app")); err != nil {
			t.Fatal(err)
		}
		if _, err := bundleMacOS(sSym, binSym); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink bundle destination rejection, got %v", err)
		}
	}
}

func TestPackageLinuxPathSafetyAndDesktopExecEscaping(t *testing.T) {
	t.Run("rejects_traversal_and_control_chars", func(t *testing.T) {
		base := t.TempDir()
		outDir := filepath.Join(base, "dist")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		s, bin := testSpec(t, "linux/amd64")
		s.WithoutAccessKit = true
		s.Out = outDir
		writeTestELF(t, bin, elf.ET_EXEC, elf.EM_X86_64)
		writeTestELF(t, s.WGPU, elf.ET_DYN, elf.EM_X86_64)

		for _, bad := range []struct {
			label string
			mut   func(*spec)
		}{
			{"exe_dotdot", func(sp *spec) { sp.Exe = "../evil" }},
			{"exe_slash", func(sp *spec) { sp.Exe = "a/b" }},
			{"exe_equals", func(sp *spec) { sp.Exe = "foo=bar" }},
			{"exe_control", func(sp *spec) { sp.Exe = "todo\nExec=evil" }},
			{"version_dotdot", func(sp *spec) { sp.Version = "../../1.0" }},
			{"version_slash", func(sp *spec) { sp.Version = "1.0/../../pwn" }},
			{"id_dotdot", func(sp *spec) { sp.ID = "../evil" }},
			{"id_slash", func(sp *spec) { sp.ID = "a/b" }},
		} {
			t.Run(bad.label, func(t *testing.T) {
				cp := s
				bad.mut(&cp)
				if _, err := packageLinux(cp, bin); err == nil {
					t.Errorf("%s: packageLinux unexpectedly accepted unsafe field", bad.label)
				}
				if _, err := linuxShare(cp); err == nil {
					t.Errorf("%s: linuxShare unexpectedly accepted unsafe field", bad.label)
				}
			})
		}

		// Degenerate exe producing invalid Debian package name must be rejected before writing tarball.
		badDebOut := filepath.Join(base, "bad-deb-out")
		if err := os.MkdirAll(badDebOut, 0o755); err != nil {
			t.Fatal(err)
		}
		sBadDeb := s
		sBadDeb.Exe = "---"
		sBadDeb.Deb = true
		sBadDeb.Out = badDebOut
		if _, err := packageLinux(sBadDeb, bin); err == nil {
			t.Fatal("expected rejection for degenerate debName")
		}
		if entries, _ := os.ReadDir(badDebOut); len(entries) != 0 {
			t.Fatalf("failed Debian validation still emitted files before aborting: %v", entries)
		}

		// Valid Debian names ending with '+', '-', or '.' (Debian Policy §5.6.1) must be accepted.
		for _, validExe := range []string{"editor++", "my-app-", "my.app."} {
			wantDeb := strings.ToLower(validExe)
			if got := debName(validExe); got != wantDeb || !validDebianPackageName.MatchString(got) {
				t.Fatalf("debName(%q) = %q, valid=%v", validExe, got, validDebianPackageName.MatchString(got))
			}
		}
		sPlus := s
		sPlus.Exe = "editor++"
		sPlus.Deb = true
		sPlus.Out = t.TempDir()
		if outs, err := packageLinux(sPlus, bin); err != nil || len(outs) != 2 {
			t.Fatalf("valid Debian package ending with '+' failed: (%v, %v)", outs, err)
		}
	})

	t.Run("desktop_exec_spec_escaping", func(t *testing.T) {
		cases := []struct {
			exe      string
			wantLine string
		}{
			{"todo", "Exec=todo %U"},
			{"my app", `Exec="my app" %U`},
			{"app%100", "Exec=app%%100 %U"},
			{"my %app", `Exec="my %%app" %U`},
			{`app"$x`, `Exec="app\\"\\$x" %U`},
			{"app&demo", `Exec="app&demo" %U`},
		}
		for _, tc := range cases {
			s, _ := testSpec(t, "linux/amd64")
			s.Exe = tc.exe
			s.ID = "com.example.app"
			share, err := linuxShare(s)
			if err != nil {
				t.Fatalf("exe %q: linuxShare failed: %v", tc.exe, err)
			}
			desktop := string(share[0].Data)
			if !slices.Contains(strings.Split(desktop, "\n"), tc.wantLine) {
				t.Errorf("exe %q: desktop missing %q:\n%s", tc.exe, tc.wantLine, desktop)
			}
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("rejects_symlink_output_target", func(t *testing.T) {
			s, bin := testSpec(t, "linux/amd64")
			s.WithoutAccessKit = true
			writeTestELF(t, bin, elf.ET_EXEC, elf.EM_X86_64)
			writeTestELF(t, s.WGPU, elf.ET_DYN, elf.EM_X86_64)
			outsideFile := filepath.Join(t.TempDir(), "outside.tar.gz")
			_ = os.WriteFile(outsideFile, []byte("keep"), 0o644)
			tgzTarget := filepath.Join(s.Out, "todo-1.2.3-linux-amd64.tar.gz")
			if err := os.Symlink(outsideFile, tgzTarget); err != nil {
				t.Fatal(err)
			}
			if _, err := packageLinux(s, bin); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("expected symlink rejection on tar.gz output, got %v", err)
			}
			got, _ := os.ReadFile(outsideFile)
			if string(got) != "keep" {
				t.Fatalf("outside file overwritten via symlink: %q", got)
			}
		})
	}
}
