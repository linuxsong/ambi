package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// entry is one file of a Linux package: a regular file (Data) or, with
// Link set, a symbolic link. Name is slash-separated and relative.
type entry struct {
	Name string
	Mode int64
	Data []byte
	Link string
}

// packageLinux writes <exe>-<version>-linux-<arch>.tar.gz (a prefix tree:
// bin/, lib/, share/) and, with s.Deb, <pkg>_<version>_<arch>.deb.
func packageLinux(s spec, bin string) ([]string, error) {
	if err := validateLinuxSpec(s); err != nil {
		return nil, err
	}
	arch := strings.TrimPrefix(s.Target, "linux/")
	var machine elf.Machine
	switch arch {
	case "amd64":
		machine = elf.EM_X86_64
	case "arm64":
		machine = elf.EM_AARCH64
	default:
		return nil, fmt.Errorf("unsupported Linux target %q", s.Target)
	}
	exe, err := readLinuxELF(bin, machine)
	if err != nil {
		return nil, err
	}
	share, err := linuxShare(s)
	if err != nil {
		return nil, err
	}
	files := []entry{{Name: "bin/" + s.Exe, Mode: 0o755, Data: exe}}
	if s.includeWGPU() {
		lib, err := readLinuxELF(s.WGPU, machine)
		if err != nil {
			return nil, err
		}
		files = append(files, entry{Name: "lib/libwgpu_native.so", Mode: 0o644, Data: lib})
	}
	var extraLibData []entry
	if !s.WithoutAccessKit && s.AccessKit != "" {
		akLib, err := readLinuxELF(s.AccessKit, machine)
		if err != nil {
			return nil, err
		}
		files = append(files, entry{Name: "lib/libaccesskit.so", Mode: 0o644, Data: akLib})
		if versionData, ok, err := accessKitVersionBytes(s.AccessKit, s.accessKitDir, s.accessKitSrc); err != nil {
			return nil, err
		} else if ok {
			extraLibData = append(extraLibData, entry{Name: "lib/libaccesskit.so.VERSION", Mode: 0o644, Data: versionData})
		}
	}
	top := s.Exe + "-" + s.Version
	var version, libc string
	if s.Deb {
		version, err = debVersion(s.Version)
		if err != nil {
			return nil, err
		}
		libc, err = glibcDependency(files)
		if err != nil {
			return nil, err
		}
	}
	files = append(files, extraLibData...)
	docDir := "share/doc/" + s.Exe + "/"
	tree := append(slices.Concat(files, share),
		entry{Name: docDir + "LICENSE", Mode: 0o644, Data: s.license},
		entry{Name: docDir + "THIRD-PARTY-NOTICES.txt", Mode: 0o644, Data: s.notices})
	for i := range tree {
		tree[i].Name = top + "/" + tree[i].Name
	}
	tgzName := top + "-linux-" + arch + ".tar.gz"
	data, err := tarGz(tree, "")
	if err != nil {
		return nil, err
	}
	tgz, err := writeOutFileAtomic(s.Out, tgzName, data, 0o644)
	if err != nil {
		return nil, err
	}
	out := []string{tgz}
	if s.Deb {
		deb, err := debPackage(s, arch, version, libc, files, share)
		if err != nil {
			return nil, err
		}
		out = append(out, deb)
	}
	return out, nil
}

func validateLinuxSpec(s spec) error {
	if s.WPE != "" {
		return errWPEBundlingDisabled
	}
	if err := validatePathComponent("-exe", s.Exe, true); err != nil {
		return err
	}
	if strings.ContainsRune(s.Exe, '=') {
		return fmt.Errorf("bad -exe %q: '=' is not allowed", s.Exe)
	}
	if err := validatePathComponent("-version", s.Version, false); err != nil {
		return err
	}
	if s.ID != "" {
		if err := validatePathComponent("-id", s.ID, false); err != nil {
			return err
		}
	}
	if s.Deb {
		if _, err := debVersion(s.Version); err != nil {
			return err
		}
		if pkg := debName(s.Exe); !validDebianPackageName.MatchString(pkg) {
			return fmt.Errorf("invalid derived Debian package name %q from -exe %q", pkg, s.Exe)
		}
	}
	return nil
}

func writeOutFileAtomic(outDir, fileName string, data []byte, perm os.FileMode) (string, error) {
	if err := validatePathComponent("output file", fileName, true); err != nil {
		return "", err
	}
	outRoot, err := os.OpenRoot(outDir)
	if err != nil {
		return "", err
	}
	defer outRoot.Close()

	if fi, lerr := outRoot.Lstat(fileName); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to overwrite symlink %q", filepath.Join(outDir, fileName))
	} else if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
		return "", lerr
	}

	tmpName := ".ambi-bundle-tmp-" + randomStageSuffix()
	f, err := outRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	cleanup := func() {
		_ = f.Close()
		_ = outRoot.Remove(tmpName)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := f.Chmod(perm); err != nil {
		cleanup()
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = outRoot.Remove(tmpName)
		return "", err
	}
	if err := outRoot.Rename(tmpName, fileName); err != nil {
		_ = outRoot.Remove(tmpName)
		return "", err
	}
	return filepath.Join(outDir, fileName), nil
}

func readLinuxELF(path string, want elf.Machine) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	file, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if file.Machine != want {
		return nil, fmt.Errorf("%s: ELF machine %s, want %s", path, file.Machine, want)
	}
	return data, nil
}

// linuxShare returns the desktop entry and icon under share/.
func linuxShare(s spec) ([]entry, error) {
	if err := validateLinuxSpec(s); err != nil {
		return nil, err
	}
	desktop, err := desktopEntry(s)
	if err != nil {
		return nil, err
	}
	desktopBase := s.Exe
	if s.ID != "" {
		desktopBase = s.ID
	}
	out := []entry{{Name: "share/applications/" + desktopBase + ".desktop", Mode: 0o644, Data: desktop}}
	if s.Icon == "" {
		return out, nil
	}
	data, err := os.ReadFile(s.Icon)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(s.Icon)) {
	case ".png":
		size, err := pngSize(data)
		if err != nil {
			return nil, err
		}
		out = append(out, entry{Name: fmt.Sprintf("share/icons/hicolor/%dx%d/apps/%s.png", size, size, s.Exe), Mode: 0o644, Data: data})
	case ".svg":
		out = append(out, entry{Name: "share/icons/hicolor/scalable/apps/" + s.Exe + ".svg", Mode: 0o644, Data: data})
	default:
		return nil, fmt.Errorf("Linux icon %s: want .png or .svg", s.Icon)
	}
	return out, nil
}

// formatDesktopExecArg formats exe as a single program token in a Freedesktop
// Desktop Entry Exec line (percent signs doubled to %%; wrapped in double quotes
// with internal \, ", $, and ` backslash-escaped when containing spaces or any
// reserved Exec character).
func formatDesktopExecArg(exe string) (string, error) {
	if err := validatePathComponent("-exe", exe, true); err != nil {
		return "", err
	}
	arg := strings.ReplaceAll(exe, "%", "%%")
	const reserved = " \t\n\r\"'\\><~|&;$*?#" + "()`"
	if !strings.ContainsAny(arg, reserved) {
		return arg, nil
	}
	var b strings.Builder
	b.Grow(len(arg) + 4)
	b.WriteByte('"')
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if c == '"' || c == '`' || c == '$' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
	return b.String(), nil
}

// desktopEntry returns the freedesktop.org desktop entry. StartupWMClass
// matches the WM_CLASS class the X11 platform sets (the capitalized
// executable name).
func desktopEntry(s spec) ([]byte, error) {
	execArg, err := formatDesktopExecArg(s.Exe)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	field := func(key, value string) {
		// Values are one line; escape characters the format reserves.
		value = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`).Replace(value)
		fmt.Fprintf(&b, "%s=%s\n", key, value)
	}
	b.WriteString("[Desktop Entry]\n")
	field("Type", "Application")
	field("Version", "1.0")
	field("Name", s.Name)
	if s.Description != "" {
		field("Comment", s.Description)
	}
	field("Exec", execArg+" %U")
	if s.Icon != "" {
		field("Icon", s.Exe)
	}
	field("Terminal", "false")
	field("Categories", "Utility;")
	wmClass := s.ID
	if wmClass == "" {
		r, n := utf8.DecodeRuneInString(s.Exe)
		wmClass = string(unicode.ToUpper(r)) + s.Exe[n:]
	}
	field("StartupWMClass", wmClass)
	return []byte(b.String()), nil
}

func validateArchiveEntryName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return fmt.Errorf("invalid archive entry name %q", name)
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("invalid archive entry name %q", name)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.IndexFunc(seg, unicode.IsControl) >= 0 {
			return fmt.Errorf("invalid archive entry segment %q in %q", seg, name)
		}
	}
	return nil
}

// tarGz writes entries (and their parent directories) as a gzip tar
// archive; names get prefix ("./" for Debian archives).
func tarGz(entries []entry, prefix string) ([]byte, error) {
	now := time.Now().Truncate(time.Second)
	dirs := map[string]bool{}
	for _, e := range entries {
		if err := validateArchiveEntryName(e.Name); err != nil {
			return nil, err
		}
		for d := path.Dir(e.Name); d != "." && d != "/"; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	all := append([]entry(nil), entries...)
	for d := range dirs {
		all = append(all, entry{Name: d + "/", Mode: 0o755})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	if prefix != "" {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: prefix, Mode: 0o755, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
			return nil, err
		}
	}
	for _, e := range all {
		h := &tar.Header{Name: prefix + e.Name, Mode: e.Mode, ModTime: now, Uname: "root", Gname: "root"}
		switch {
		case strings.HasSuffix(e.Name, "/"):
			h.Typeflag = tar.TypeDir
		case e.Link != "":
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, e.Link, 0o777
		default:
			h.Typeflag, h.Size = tar.TypeReg, int64(len(e.Data))
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(e.Data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// debName returns a valid Debian package name for the executable name.
func debName(exe string) string {
	b := []byte(strings.ToLower(exe))
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
			b[i] = '-'
		}
	}
	name := strings.TrimLeft(string(b), "+-.")
	if name == "" {
		return ""
	}
	if len(name) < 2 {
		name = "ambi-" + name
	}
	return name
}

var semanticVersion = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)(?:-([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*))?(?:\+[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*)?$`)
var debianVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9.+~]*(?:-[A-Za-z0-9.+~]+)*$`)

func debVersion(version string) (string, error) {
	if parts := semanticVersion.FindStringSubmatch(version); parts != nil {
		version = parts[1]
		if parts[2] != "" {
			// '+' is allowed in a Debian native version and cannot occur
			// in a SemVer prerelease identifier.
			version += "~" + strings.ReplaceAll(parts[2], "-", "+")
		}
	}
	if !debianVersion.MatchString(version) {
		return "", fmt.Errorf("invalid Debian version %q", version)
	}
	return version, nil
}

// parseGLIBCVersionNumbers parses dot-separated pure ASCII decimal segments.
func parseGLIBCVersionNumbers(version string) ([]int, bool) {
	if version == "" {
		return nil, false
	}
	parts := strings.Split(version, ".")
	numbers := make([]int, len(parts))
	for i, part := range parts {
		if part == "" {
			return nil, false
		}
		for j := 0; j < len(part); j++ {
			if part[j] < '0' || part[j] > '9' {
				return nil, false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		numbers[i] = n
	}
	return numbers, true
}

func updateHighestGLIBC(fileName string, symbols []elf.Symbol, highest []int, minimum string) ([]int, string, error) {
	for _, symbol := range symbols {
		version, ok := strings.CutPrefix(symbol.Version, "GLIBC_")
		if !ok || symbol.Section != elf.SHN_UNDEF {
			continue
		}
		numbers, valid := parseGLIBCVersionNumbers(version)
		if !valid {
			return nil, "", fmt.Errorf("%s: cannot determine Debian libc6 dependency for %s@%s", fileName, symbol.Name, symbol.Version)
		}
		if slices.Compare(numbers, highest) > 0 {
			highest, minimum = numbers, version
		}
	}
	return highest, minimum, nil
}

// glibcDependency reads imported symbol versions from the exact ELF bytes
// going into the package, including versions attached to weak imports.
func glibcDependency(files []entry) (string, error) {
	var highest []int
	var minimum string
	for _, file := range files {
		ef, err := elf.NewFile(bytes.NewReader(file.Data))
		if err != nil {
			return "", fmt.Errorf("%s: %w", file.Name, err)
		}
		symbols, err := ef.DynamicSymbols()
		if errors.Is(err, elf.ErrNoSymbols) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("%s: read ELF dynamic symbols: %w", file.Name, err)
		}
		highest, minimum, err = updateHighestGLIBC(file.Name, symbols, highest, minimum)
		if err != nil {
			return "", err
		}
	}
	if minimum == "" {
		return "libc6", nil
	}
	return "libc6 (>= " + minimum + ")", nil
}

var validDebianPackageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)

// debPackage writes a Debian binary package: the program in /opt/<pkg>
// (bin/ and lib/, as in the tarball), a /usr/bin symlink, and the desktop
// entry and icon in /usr/share.
func debPackage(s spec, arch, version, libc string, files, share []entry) (string, error) {
	if err := validateLinuxSpec(s); err != nil {
		return "", err
	}
	pkg := debName(s.Exe)
	if !validDebianPackageName.MatchString(pkg) {
		return "", fmt.Errorf("invalid derived Debian package name %q from -exe %q", pkg, s.Exe)
	}
	var data []entry
	size := 0
	for _, e := range files {
		e.Name = "opt/" + pkg + "/" + e.Name
		data = append(data, e)
		size += len(e.Data)
	}
	for _, e := range share {
		e.Name = "usr/" + e.Name
		data = append(data, e)
		size += len(e.Data)
	}
	copyright := bytes.Join([][]byte{s.license, s.notices}, []byte("\n\n"))
	data = append(data, entry{Name: "usr/share/doc/" + pkg + "/copyright", Mode: 0o644, Data: copyright})
	size += len(copyright)
	data = append(data, entry{Name: "usr/bin/" + s.Exe, Link: "/opt/" + pkg + "/bin/" + s.Exe})
	summary := s.Description
	if summary == "" {
		summary = s.Name
	}
	depends := []string{libc}
	if s.includeWGPU() || (!s.WithoutAccessKit && s.AccessKit != "") {
		depends = append(depends, "libgcc-s1")
	}
	depends = append(depends, "libx11-6", "libvulkan1", "libwayland-client0", "libwayland-cursor0", "libxkbcommon0")
	control := fmt.Sprintf(`Package: %s
Version: %s
Architecture: %s
Maintainer: %s
Installed-Size: %d
Depends: %s
Recommends: mesa-vulkan-drivers, fonts-noto-cjk, libxrandr2, libxi6
Section: misc
Priority: optional
Description: %s
`, pkg, version, arch, oneLine(s.Maintainer), (size+1023)/1024, strings.Join(depends, ", "), oneLine(summary))
	controlTar, err := tarGz([]entry{{Name: "control", Mode: 0o644, Data: []byte(control)}}, "./")
	if err != nil {
		return "", err
	}
	dataTar, err := tarGz(data, "./")
	if err != nil {
		return "", err
	}
	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	now := time.Now().Unix()
	for _, m := range []struct {
		name string
		data []byte
	}{
		{"debian-binary", []byte("2.0\n")},
		{"control.tar.gz", controlTar},
		{"data.tar.gz", dataTar},
	} {
		fmt.Fprintf(&ar, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, now, 0, 0, 0o100644, len(m.data))
		ar.Write(m.data)
		if len(m.data)%2 == 1 {
			ar.WriteByte('\n')
		}
	}
	debName := fmt.Sprintf("%s_%s_%s.deb", pkg, version, arch)
	return writeOutFileAtomic(s.Out, debName, ar.Bytes(), 0o644)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
