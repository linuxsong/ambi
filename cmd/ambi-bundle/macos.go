package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func macBundleDirName(s spec) (string, error) {
	if err := validatePathComponent("-exe", s.Exe, true); err != nil {
		return "", err
	}
	if err := validateDisplayName(s.Name); err != nil {
		return "", err
	}
	sanitized := strings.NewReplacer(
		":", "-",
		`"`, "-",
		"<", "-",
		">", "-",
		"|", "-",
		"?", "-",
		"*", "-",
	).Replace(s.Name)
	sanitized = strings.Trim(sanitized, ". ")
	if sanitized == "" || sanitized == "." || sanitized == ".." {
		sanitized = s.Exe
	}
	bundleName := sanitized + ".app"
	if err := validatePathComponent("macOS bundle directory", bundleName, true); err != nil {
		return "", err
	}
	return bundleName, nil
}

// bundleMacOS creates <Out>/<safe-bundle>.app from the built executable bin and
// signs it unless s.Sign is empty. Existing bundles are replaced atomically
// inside s.Out after staging succeeds.
func bundleMacOS(s spec, bin string) (string, error) {
	if s.WPE != "" {
		return "", errWPEBundlingDisabled
	}
	if err := validatePathComponent("-version", s.Version, false); err != nil {
		return "", err
	}
	if s.ID != "" {
		if err := validatePathComponent("-id", s.ID, false); err != nil {
			return "", err
		}
	}
	bundleName, err := macBundleDirName(s)
	if err != nil {
		return "", err
	}
	outRoot, err := os.OpenRoot(s.Out)
	if err != nil {
		return "", err
	}
	defer outRoot.Close()

	if err := ensureExistingMacBundleMatches(outRoot, bundleName, s.ID, filepath.Join(s.Out, bundleName), false); err != nil {
		return "", err
	}

	stagingParent, err := os.MkdirTemp(s.Out, ".ambi-bundle-stage-")
	if err != nil {
		return "", err
	}
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = os.RemoveAll(stagingParent)
		}
	}()
	stagingApp := filepath.Join(stagingParent, bundleName)
	if err := os.Mkdir(stagingApp, 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(stagingApp, 0o755); err != nil {
		return "", err
	}

	includeWGPU := s.includeWGPU()
	includeAccessKit := !s.WithoutAccessKit && s.AccessKit != ""
	contents := filepath.Join(stagingApp, "Contents")
	dirs := []string{"MacOS", "Resources"}
	if includeWGPU || includeAccessKit {
		dirs = append(dirs, "Frameworks")
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(contents, d), 0o755); err != nil {
			return "", err
		}
	}
	if err := copyFile(filepath.Join(contents, "MacOS", s.Exe), bin, 0o755); err != nil {
		return "", err
	}
	var lib string
	if includeWGPU {
		lib = filepath.Join(contents, "Frameworks", "libwgpu_native.dylib")
		if err := copyFile(lib, s.WGPU, 0o755); err != nil {
			return "", err
		}
	}
	var accessKit string
	if includeAccessKit {
		var err error
		accessKit, err = bundleAccessKit(contents, s.AccessKit, s.accessKitDir, s.accessKitSrc)
		if err != nil {
			return "", err
		}
	}
	resources := filepath.Join(contents, "Resources")
	if err := os.WriteFile(filepath.Join(resources, "LICENSE"), s.license, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(resources, "THIRD-PARTY-NOTICES.txt"), s.notices, 0o644); err != nil {
		return "", err
	}
	iconFile := ""
	if s.Icon != "" {
		data, err := macIcon(s.Icon)
		if err != nil {
			return "", err
		}
		iconFile = s.Exe + ".icns"
		if err := os.WriteFile(filepath.Join(contents, "Resources", iconFile), data, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), infoPlist(s, iconFile), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(contents, "PkgInfo"), []byte("APPL????"), 0o644); err != nil {
		return "", err
	}
	if s.Sign != "" {
		if runtime.GOOS != "darwin" {
			fmt.Fprintln(os.Stderr, "ambi-bundle: not on macOS; the bundle is not signed (pass -sign \"\" to silence)")
		} else {
			// Nested code first, then the bundle, which seals Info.plist and the
			// resources.
			var targets []string
			if lib != "" {
				targets = append(targets, lib)
			}
			if accessKit != "" {
				targets = append(targets, accessKit)
			}
			for _, target := range append(targets, stagingApp) {
				if err := codesign(s, target); err != nil {
					return "", err
				}
			}
			verify := exec.Command("codesign", codesignVerifyArgs(stagingApp)...) //nolint:noctx // Synchronous CLI step without caller context.
			if out, err := verify.CombinedOutput(); err != nil {
				return "", fmt.Errorf("codesign --verify: %v\n%s", err, out)
			}
		}
	}

	app := filepath.Join(s.Out, bundleName)
	if beforeMacBundleReplace != nil {
		beforeMacBundleReplace(outRoot, bundleName)
	}
	stagingRel := filepath.Join(filepath.Base(stagingParent), bundleName)
	fi, lerr := outRoot.Lstat(bundleName)
	if errors.Is(lerr, os.ErrNotExist) {
		return app, macBundleRenameFn(outRoot, stagingRel, bundleName)
	}
	if lerr != nil {
		return "", lerr
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", fmt.Errorf("refusing non-directory or symlink bundle destination %q", app)
	}
	// Isolate the existing bundle inside the 0700 private stagingParent before verifying
	// Info.plist so sibling entries cannot be swapped between verification and deletion.
	backupRel := filepath.Join(filepath.Base(stagingParent), ".ambi-backup")
	backupAbs := filepath.Join(s.Out, backupRel)
	if err := macBundleRenameFn(outRoot, bundleName, backupRel); err != nil {
		return "", err
	}
	if err := ensureExistingMacBundleMatches(outRoot, backupRel, s.ID, app, true); err != nil {
		if rbErr := macBundleRenameFn(outRoot, backupRel, bundleName); rbErr != nil {
			keepStaging = true
			return "", fmt.Errorf("%w; restore backup failed (%v; backup preserved at %q)", err, rbErr, backupAbs)
		}
		return "", err
	}
	if err := macBundleRenameFn(outRoot, stagingRel, bundleName); err != nil {
		if rbErr := macBundleRenameFn(outRoot, backupRel, bundleName); rbErr != nil {
			keepStaging = true
			return "", fmt.Errorf("replace bundle %q failed (%w); rollback failed (%v; backup preserved at %q)", app, err, rbErr, backupAbs)
		}
		return "", err
	}
	if err := outRoot.RemoveAll(backupRel); err != nil {
		return "", fmt.Errorf("remove backup %q after bundle replace: %w", backupRel, err)
	}
	return app, nil
}

const maxInfoPlistBytes = 1 << 20

var (
	beforeMacBundleReplace func(outRoot *os.Root, bundleName string)
	macBundleRenameFn      = func(r *os.Root, oldname, newname string) error { return r.Rename(oldname, newname) }
)

func ensureExistingMacBundleMatches(outRoot *os.Root, bundleRel, wantID, fullPath string, mustExist bool) error {
	fi, err := outRoot.Lstat(bundleRel)
	if errors.Is(err, os.ErrNotExist) && !mustExist {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("refusing non-directory or symlink bundle destination %q", fullPath)
	}
	existingID, err := readMacBundleIdentifier(outRoot, bundleRel)
	if err != nil {
		return fmt.Errorf("refusing to overwrite existing bundle %q without matching CFBundleIdentifier: %w", fullPath, err)
	}
	if existingID != wantID {
		return fmt.Errorf("refusing to overwrite existing bundle %q: CFBundleIdentifier %q != %q", fullPath, existingID, wantID)
	}
	return nil
}

func readMacBundleIdentifier(outRoot *os.Root, bundleName string) (string, error) {
	appRoot, err := outRoot.OpenRoot(bundleName)
	if err != nil {
		return "", err
	}
	defer appRoot.Close()

	cfi, err := appRoot.Lstat("Contents")
	if err != nil {
		return "", err
	}
	if cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
		return "", errors.New("Contents is not a real directory")
	}
	contentsRoot, err := appRoot.OpenRoot("Contents")
	if err != nil {
		return "", err
	}
	defer contentsRoot.Close()

	pfi, err := contentsRoot.Lstat("Info.plist")
	if err != nil {
		return "", err
	}
	if pfi.Mode()&os.ModeSymlink != 0 || !pfi.Mode().IsRegular() {
		return "", errors.New("Contents/Info.plist is not a regular file")
	}
	f, err := contentsRoot.Open("Info.plist")
	if err != nil {
		return "", err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxInfoPlistBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxInfoPlistBytes {
		return "", errors.New("Contents/Info.plist exceeds size limit")
	}

	dec := xml.NewDecoder(bytes.NewReader(data))
	var depth, rootPlists, rootDicts int
	var curKey, foundID, textTag string
	var seenID, expectKey bool
	var textBuf strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			if textTag != "" {
				textBuf.Write(t)
			}
		case xml.StartElement:
			if textTag != "" {
				return "", fmt.Errorf("unexpected nested element <%s> inside <%s>", t.Name.Local, textTag)
			}
			depth++
			if depth == 1 {
				if t.Name.Local != "plist" || rootPlists > 0 {
					return "", errors.New("Info.plist must have a single <plist> root")
				}
				rootPlists++
			} else if depth == 2 {
				if t.Name.Local != "dict" || rootDicts > 0 {
					return "", errors.New("Info.plist must have a single top-level <dict>")
				}
				rootDicts, expectKey = rootDicts+1, true
			} else if depth == 3 {
				if expectKey != (t.Name.Local == "key") {
					return "", fmt.Errorf("unexpected <%s> in Info.plist root dict (expectKey=%v)", t.Name.Local, expectKey)
				}
				if t.Name.Local == "key" || t.Name.Local == "string" {
					textTag = t.Name.Local
					textBuf.Reset()
				} else if curKey == "CFBundleIdentifier" {
					return "", fmt.Errorf("CFBundleIdentifier has non-string element %q", t.Name.Local)
				}
			}
		case xml.EndElement:
			if depth == 2 && !expectKey {
				return "", fmt.Errorf("dangling <key> %q without value in Info.plist", curKey)
			}
			if depth == 3 {
				if textTag == "key" {
					val := textBuf.String()
					if val == "CFBundleIdentifier" && seenID {
						return "", errors.New("duplicate CFBundleIdentifier in Info.plist")
					}
					curKey, expectKey = val, false
				} else {
					if textTag == "string" && curKey == "CFBundleIdentifier" {
						foundID, seenID = textBuf.String(), true
					}
					curKey, expectKey = "", true
				}
				textTag = ""
			}
			depth--
		}
	}
	if depth != 0 || rootPlists != 1 || rootDicts != 1 || !seenID || foundID == "" {
		return "", errors.New("missing or invalid CFBundleIdentifier in Contents/Info.plist")
	}
	return foundID, nil
}

func codesignSignArgs(s spec, path string) []string {
	args := []string{"--force", "--sign", s.Sign}
	if s.Sign == "-" {
		args = append(args, "--timestamp=none")
	} else {
		args = append(args, "--options", "runtime", "--timestamp")
	}
	if s.Entitlements != "" && strings.HasSuffix(path, ".app") {
		args = append(args, "--entitlements", s.Entitlements)
	}
	return append(args, "--", path)
}

func codesignVerifyArgs(path string) []string {
	return []string{"--verify", "--strict", "--deep", "--", path}
}

// codesign signs path ad hoc ("-") or with a Developer ID identity, which
// also enables the hardened runtime and a secure timestamp (both required
// for notarization).
func codesign(s spec, path string) error {
	cmd := exec.Command("codesign", codesignSignArgs(s, path)...) //nolint:noctx // Synchronous CLI step without caller context.
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("codesign %s: %v\n%s", path, err, out)
	}
	return nil
}

// infoPlist returns the bundle's Info.plist.
func infoPlist(s spec, iconFile string) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	str := func(key, value string) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", key, xmlEscape(value))
	}
	str("CFBundleDevelopmentRegion", "en")
	str("CFBundleDisplayName", s.Name)
	str("CFBundleExecutable", s.Exe)
	if iconFile != "" {
		str("CFBundleIconFile", iconFile)
	}
	str("CFBundleIdentifier", s.ID)
	str("CFBundleInfoDictionaryVersion", "6.0")
	str("CFBundleName", s.Name)
	shortVersion, bundleVersion := macBundleVersions(s.Version, s.BuildNumber)
	str("CFBundlePackageType", "APPL")
	str("CFBundleShortVersionString", shortVersion)
	str("CFBundleVersion", bundleVersion)
	str("LSMinimumSystemVersion", s.MinMacOS)
	b.WriteString("\t<key>NSHighResolutionCapable</key>\n\t<true/>\n")
	if s.WithoutAccessKit {
		b.WriteString("\t<key>AmbiAccessKitDisabled</key>\n\t<true/>\n")
	}
	str("NSPrincipalClass", "NSApplication")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

func macBundleVersions(version string, buildNumber int) (shortVersion, bundleVersion string) {
	if buildNumber <= 0 {
		return version, version
	}
	short := version
	if i := strings.IndexAny(short, "-+~"); i >= 0 {
		short = short[:i]
	}
	if short == "" {
		short = version
	}
	return short, strconv.Itoa(buildNumber)
}

func xmlEscape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// macIcon returns .icns data: an .icns file as is, or a square PNG wrapped
// in an icon family with one PNG-encoded element (supported since 10.7).
func macIcon(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".icns":
		if !bytes.HasPrefix(data, []byte("icns")) {
			return nil, fmt.Errorf("%s is not an icns file", path)
		}
		return data, nil
	case ".png":
		return pngToICNS(data)
	}
	return nil, fmt.Errorf("macOS icon %s: want .png or .icns", path)
}

// icnsTypes maps PNG sizes to icon family element types.
var icnsTypes = map[int]string{
	16: "icp4", 32: "icp5", 64: "icp6", 128: "ic07", 256: "ic08", 512: "ic09", 1024: "ic10",
}

func pngToICNS(data []byte) ([]byte, error) {
	size, err := pngSize(data)
	if err != nil {
		return nil, err
	}
	typ, ok := icnsTypes[size]
	if !ok {
		return nil, fmt.Errorf("icon is %dx%d; want a square PNG of 16, 32, 64, 128, 256, 512 or 1024 pixels", size, size)
	}
	var b bytes.Buffer
	b.WriteString("icns")
	binary.Write(&b, binary.BigEndian, uint32(8+8+len(data)))
	b.WriteString(typ)
	binary.Write(&b, binary.BigEndian, uint32(8+len(data)))
	b.Write(data)
	return b.Bytes(), nil
}

// pngSize returns the side of a square PNG.
func pngSize(data []byte) (int, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, fmt.Errorf("icon: %w", err)
	}
	if cfg.Width != cfg.Height {
		return 0, fmt.Errorf("icon is %dx%d; want a square PNG", cfg.Width, cfg.Height)
	}
	return cfg.Width, nil
}
