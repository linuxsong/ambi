// Package nativedeps is the single source of truth for external native runtime
// dependencies pinned by ambi (wgpu-native, AccessKit, and WebView2).
package nativedeps

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// ComponentWGPU identifies the wgpu-native WebGPU library dependency.
	ComponentWGPU = "wgpu"
	// ComponentAccessKit identifies the AccessKit desktop accessibility dependency.
	ComponentAccessKit = "accesskit"
	// ComponentWebView2 identifies the Microsoft WebView2 loader DLL dependency.
	ComponentWebView2 = "webview2"

	// FormatZip indicates a PKZIP archive (including .zip and NuGet .nupkg).
	FormatZip ArchiveFormat = "zip"
	// FormatTarGz indicates a gzip-compressed tar archive.
	FormatTarGz ArchiveFormat = "tar.gz"
)

// Package nativedeps internal manifest source check.

// ManifestSource contains the exact embedded Go source of manifest.go at build time
// for internal snapshot drift detection.
//
//go:embed manifest.go
var ManifestSource []byte

// ArchiveFormat names the container format used by a remote dependency archive.
type ArchiveFormat string

// Source identifies a downloadable file or archive pinned by URL and SHA-256.
type Source struct {
	URL    string
	SHA256 string
	Size   int64
	Format ArchiveFormat
}

// File describes one file installed into a component's target directory.
// Exactly one of ArchivePath, DownloadURL, or Content is non-empty.
type File struct {
	Path        string
	ArchivePath string
	DownloadURL string
	Content     string
	SHA256      string
	Size        int64
	Executable  bool
}

// Package describes the pinned dependency artifacts for one component and target.
type Package struct {
	Component     string
	Target        string
	Version       string
	InstallSubdir string
	PrimaryFile   string
	PrimarySHA256 string
	Optional      bool // when true, omitted unless explicitly named in -components
	Archive       Source
	Files         []File
}

const (
	wgpuVersion        = "v29.0.1.1"
	wgpuVersionContent = wgpuVersion + "\n"
	wgpuVersionSHA     = "390263a8ff03ba3577a2d161b36b5bceb3efa9b668b9dd8aa225aa308aefd03a"
	wgpuVersionSize    = int64(len(wgpuVersionContent))

	wgpuUnixWebgpuHSHA  = "a483031c3fed05ea5dd1c74082a71676c46c5b2b820ccca10da515c033efc997"
	wgpuUnixWebgpuHSize = 259569
	wgpuUnixWgpuHSHA    = "7bd23656d394f620a804b1f174444ea17082b6d330a2fca0c0e6b1121ec4b284"
	wgpuUnixWgpuHSize   = 55926
	wgpuWinWebgpuHSHA   = "2516cf5a7bec4385bf76ecc550d45015c1e3df77962211f3cef3f57507b2f2c8"
	wgpuWinWebgpuHSize  = 266335
	wgpuWinWgpuHSHA     = "873faa1c1b63d48e4d866000fc51a163e85d0f7c6c01425c687d3f12d073ff74"
	wgpuWinWgpuHSize    = 57477

	wgpuLicenseMITURL  = "https://raw.githubusercontent.com/gfx-rs/wgpu-native/" + wgpuVersion + "/LICENSE.MIT"
	wgpuLicenseMITSHA  = "c7fea58d1cfe49634cd92e54fc10a9d871f4b275321a4cd8c09e449122caaeb4"
	wgpuLicenseMITSize = 1078
	wgpuLicenseApURL   = "https://raw.githubusercontent.com/gfx-rs/wgpu-native/" + wgpuVersion + "/LICENSE.APACHE"
	wgpuLicenseApSHA   = "a6cba85bc92e0cff7a450b1d873c0eaa2e9fc96bf472df0247a26bec77bf3ff9"
	wgpuLicenseApSize  = 10173

	accessKitUpstreamVersion        = "0.23.2"
	accessKitUpstreamVersionContent = accessKitUpstreamVersion + "\n"
	accessKitUpstreamVersionSHA     = "228e6f3bd9ed9041edbee63beef08708f3a7dea54b92583f6579c522e371bf05"
	accessKitUpstreamVersionSize    = int64(len(accessKitUpstreamVersionContent))
	accessKitUpstreamArchiveURL     = "https://github.com/AccessKit/accesskit-c/releases/download/" + accessKitUpstreamVersion + "/accesskit-c-" + accessKitUpstreamVersion + ".zip"
	accessKitUpstreamArchiveSHA     = "c7fa84f8f34fca909f662375737a54f98b17cf9eae51fffd94ab3d9f662e3681"
	accessKitUpstreamArchiveSize    = 68334175

	accessKitForkVersion        = "0.23.2+ambi.1"
	accessKitForkTag            = "atspi-teardown-v1"
	accessKitForkVersionContent = accessKitForkVersion + "\n"
	accessKitForkVersionSHA     = "55f694d269771baa1883286c7d97e7de258567e6a0af573e82e92c1d4c762708"
	accessKitForkVersionSize    = int64(len(accessKitForkVersionContent))

	accessKitMITSHA       = "23f18e03dc49df91622fe2a76176497404e46ced8a715d9d2b67a7446571cca3"
	accessKitMITSize      = 1023
	accessKitApacheSHA    = "62c7a1e35f56406896d7aa7ca52d0cc0d272ac022b5d2796e7d6905db8a3636a"
	accessKitApacheSize   = 9723
	accessKitChromiumSHA  = "845022e0c1db1abb41a6ba4cd3c4b674ec290f3359d9d3c78ae558d4c0ed9308"
	accessKitChromiumSize = 1559

	webView2Version     = "1.0.4314.35"
	webView2ArchiveURL  = "https://api.nuget.org/v3-flatcontainer/microsoft.web.webview2/" + webView2Version + "/microsoft.web.webview2." + webView2Version + ".nupkg"
	webView2ArchiveSHA  = "90778deb1b77e36292828b4b5833c9255c27533f40e0ddd55891ae718944edc4"
	webView2ArchiveSize = 9818548
	webView2LoaderSHA   = "d3fce90bdeecb08596e377dea6a316354dd8949e32ff09b89d51be00c14e21b6"
	webView2LoaderSize  = 194912
	webView2LicenseSHA  = "0af8f1b807512aae39c2ac1aa4d0cae65cabecb6fd554b8439a5162a0d6eca55"
	webView2LicenseSize = 1487
	webView2NoticeSHA   = "106423785c5b7eba0a8e61d1837f2132e9c828e20ad530f565d981c1df60dd90"
	webView2NoticeSize  = 3894
)

func wgpuPackage(target, archiveName, archiveSHA string, archiveSize int64, libArchivePath, libFileName, libSHA string, libSize int64, webgpuHSHA string, webgpuHSize int64, wgpuHSHA string, wgpuHSize int64, optional bool) Package {
	dir := strings.ReplaceAll(target, "/", "-")
	return Package{
		Component:     ComponentWGPU,
		Target:        target,
		Version:       wgpuVersion,
		InstallSubdir: filepath.ToSlash(filepath.Join(ComponentWGPU, dir)),
		PrimaryFile:   libFileName,
		PrimarySHA256: libSHA,
		Optional:      optional,
		Archive: Source{
			URL:    "https://github.com/gfx-rs/wgpu-native/releases/download/" + wgpuVersion + "/" + archiveName,
			SHA256: archiveSHA,
			Size:   archiveSize,
			Format: FormatZip,
		},
		Files: []File{
			{Path: libFileName, ArchivePath: libArchivePath, SHA256: libSHA, Size: libSize, Executable: true},
			{Path: "include/webgpu/webgpu.h", ArchivePath: "include/webgpu/webgpu.h", SHA256: webgpuHSHA, Size: webgpuHSize},
			{Path: "include/webgpu/wgpu.h", ArchivePath: "include/webgpu/wgpu.h", SHA256: wgpuHSHA, Size: wgpuHSize},
			{Path: "LICENSE.MIT", DownloadURL: wgpuLicenseMITURL, SHA256: wgpuLicenseMITSHA, Size: wgpuLicenseMITSize},
			{Path: "LICENSE.APACHE", DownloadURL: wgpuLicenseApURL, SHA256: wgpuLicenseApSHA, Size: wgpuLicenseApSize},
			{Path: "VERSION", Content: wgpuVersionContent, SHA256: wgpuVersionSHA, Size: wgpuVersionSize},
		},
	}
}

func accessKitUpstreamPackage(target, archiveLibPath, primaryFile, primarySHA string, primarySize int64, optional bool) Package {
	dir := strings.ReplaceAll(target, "/", "-")
	prefix := "accesskit-c-" + accessKitUpstreamVersion + "/"
	return Package{
		Component:     ComponentAccessKit,
		Target:        target,
		Version:       accessKitUpstreamVersion,
		InstallSubdir: filepath.ToSlash(filepath.Join(ComponentAccessKit, dir)),
		PrimaryFile:   primaryFile,
		PrimarySHA256: primarySHA,
		Optional:      optional,
		Archive: Source{
			URL:    accessKitUpstreamArchiveURL,
			SHA256: accessKitUpstreamArchiveSHA,
			Size:   accessKitUpstreamArchiveSize,
			Format: FormatZip,
		},
		Files: []File{
			{Path: primaryFile, ArchivePath: prefix + archiveLibPath, SHA256: primarySHA, Size: primarySize, Executable: true},
			{Path: "LICENSE-MIT", ArchivePath: prefix + "LICENSE-MIT", SHA256: accessKitMITSHA, Size: accessKitMITSize},
			{Path: "LICENSE-APACHE", ArchivePath: prefix + "LICENSE-APACHE", SHA256: accessKitApacheSHA, Size: accessKitApacheSize},
			{Path: "LICENSE.chromium", ArchivePath: prefix + "LICENSE.chromium", SHA256: accessKitChromiumSHA, Size: accessKitChromiumSize},
			{Path: "VERSION", Content: accessKitUpstreamVersionContent, SHA256: accessKitUpstreamVersionSHA, Size: accessKitUpstreamVersionSize},
		},
	}
}

func accessKitLinuxPackage(target, archiveName, archiveSHA string, archiveSize int64, libSHA string, libSize int64) Package {
	dir := strings.ReplaceAll(target, "/", "-")
	return Package{
		Component:     ComponentAccessKit,
		Target:        target,
		Version:       accessKitForkVersion,
		InstallSubdir: filepath.ToSlash(filepath.Join(ComponentAccessKit, dir)),
		PrimaryFile:   "libaccesskit.so",
		PrimarySHA256: libSHA,
		Archive: Source{
			URL:    "https://github.com/linuxsong/accesskit-c/releases/download/" + accessKitForkTag + "/" + archiveName,
			SHA256: archiveSHA,
			Size:   archiveSize,
			Format: FormatTarGz,
		},
		Files: []File{
			{Path: "libaccesskit.so", ArchivePath: "libaccesskit.so", SHA256: libSHA, Size: libSize, Executable: true},
			{Path: "LICENSE-MIT", ArchivePath: "LICENSE-MIT", SHA256: accessKitMITSHA, Size: accessKitMITSize},
			{Path: "LICENSE-APACHE", ArchivePath: "LICENSE-APACHE", SHA256: accessKitApacheSHA, Size: accessKitApacheSize},
			{Path: "LICENSE.chromium", ArchivePath: "LICENSE.chromium", SHA256: accessKitChromiumSHA, Size: accessKitChromiumSize},
			{Path: "VERSION", ArchivePath: "VERSION", SHA256: accessKitForkVersionSHA, Size: accessKitForkVersionSize},
		},
	}
}

var catalog = []Package{
	wgpuPackage(
		"darwin/arm64",
		"wgpu-macos-aarch64-release.zip",
		"a5797a37b1adf720bcd5dcffb291edbbd5b7b14be0a3874c28e6393a655a7a3e",
		13733288,
		"lib/libwgpu_native.dylib",
		"libwgpu_native.dylib",
		"e72e8f1777dd0315bfee91c6b7e7b105234d5c1cc1621db4cf92ffee2ac2ae32",
		6933424,
		wgpuUnixWebgpuHSHA,
		wgpuUnixWebgpuHSize,
		wgpuUnixWgpuHSHA,
		wgpuUnixWgpuHSize,
		false,
	),
	wgpuPackage(
		"linux/amd64",
		"wgpu-linux-x86_64-release.zip",
		"95a4d90c071005a98d03eab348beaa6b07e16eb00d1dcdb9f8348f75eb97ec5a",
		15962605,
		"lib/libwgpu_native.so",
		"libwgpu_native.so",
		"be0d8270dd9d78e1039eeb413ee21be8a89776a752e56d6b0f57eefbbc2d749c",
		9330952,
		wgpuUnixWebgpuHSHA,
		wgpuUnixWebgpuHSize,
		wgpuUnixWgpuHSHA,
		wgpuUnixWgpuHSize,
		false,
	),
	wgpuPackage(
		"linux/arm64",
		"wgpu-linux-aarch64-release.zip",
		"015fcdf1dbae82e614a783cc38017e5399ae0927a889fe9b69c9b664bc61b47a",
		15755874,
		"lib/libwgpu_native.so",
		"libwgpu_native.so",
		"51d8a711c9a687f824712c42a206800b69f14eff8667a88f2f86936cdef0ebd0",
		9498288,
		wgpuUnixWebgpuHSHA,
		wgpuUnixWebgpuHSize,
		wgpuUnixWgpuHSHA,
		wgpuUnixWgpuHSize,
		false,
	),
	wgpuPackage(
		"windows/amd64",
		"wgpu-windows-x86_64-gnu-release.zip",
		"d471e3614733c1d4ddd61bfd19868356477d0d37bf531bf8c6cb64a7f579bd2a",
		15532029,
		"lib/wgpu_native.dll",
		"wgpu_native.dll",
		"61da1bec4f888a20253d42b535f2952c51d8e9fd24efbc687318c2d20d139262",
		13919443,
		wgpuWinWebgpuHSHA,
		wgpuWinWebgpuHSize,
		wgpuWinWgpuHSHA,
		wgpuWinWgpuHSize,
		false,
	),
	accessKitUpstreamPackage(
		"darwin/arm64",
		"lib/macos/arm64/shared/libaccesskit.dylib",
		"libaccesskit.dylib",
		"6132a11b9766584ec10c7d0d7c8a08f003434a9ecba1856281ede4954b2b1a8e",
		843744,
		true,
	),
	accessKitLinuxPackage(
		"linux/amd64",
		"accesskit-c-0.23.2-ambi.1-linux-amd64.tar.gz",
		"a58d540f7c50b95cade3c55404aa2e07c7515465fe0b2e223dddedf2625e7194",
		889699,
		"962817ece3ff5e79a86b5bf7075bfcfa0d6956efb033a1f432cc5c6cdeddacee",
		2116768,
	),
	accessKitLinuxPackage(
		"linux/arm64",
		"accesskit-c-0.23.2-ambi.1-linux-arm64.tar.gz",
		"2d5ea91d0eacd34545d9e8d5129c24053dd050e945d4db4335eb8062f9684483",
		863160,
		"d3d2f8fc4c92cfa25351a3c51ad84532550a1a592e5ed0689ba902422f600946",
		1709944,
	),
	accessKitUpstreamPackage(
		"windows/amd64",
		"lib/windows/x86_64/mingw/shared/accesskit.dll",
		"accesskit.dll",
		"a8b43bd4952c64aae879536c231683cfe849bff334cb4550b0f2d70125f3d56d",
		5231809,
		false,
	),
	{
		Component:     ComponentWebView2,
		Target:        "windows/amd64",
		Version:       webView2Version,
		InstallSubdir: ComponentWebView2 + "/windows-amd64",
		PrimaryFile:   "WebView2Loader.dll",
		PrimarySHA256: webView2LoaderSHA,
		Archive: Source{
			URL:    webView2ArchiveURL,
			SHA256: webView2ArchiveSHA,
			Size:   webView2ArchiveSize,
			Format: FormatZip,
		},
		Files: []File{
			{Path: "WebView2Loader.dll", ArchivePath: "runtimes/win-x64/native/WebView2Loader.dll", SHA256: webView2LoaderSHA, Size: webView2LoaderSize, Executable: true},
			{Path: "LICENSE.txt", ArchivePath: "LICENSE.txt", SHA256: webView2LicenseSHA, Size: webView2LicenseSize},
			{Path: "NOTICE.txt", ArchivePath: "NOTICE.txt", SHA256: webView2NoticeSHA, Size: webView2NoticeSize},
		},
	},
}

// All returns a copy of all pinned native dependency descriptors.
func All() []Package {
	out := make([]Package, len(catalog))
	for i, p := range catalog {
		out[i] = clonePackage(p)
	}
	return out
}

// Lookup returns the pinned dependency descriptor for component and target
// ("darwin/arm64", "linux/amd64", "linux/arm64", or "windows/amd64").
func Lookup(component, target string) (Package, bool) {
	norm, err := NormalizeTarget(target)
	if err != nil {
		return Package{}, false
	}
	for _, p := range catalog {
		if p.Component == component && p.Target == norm {
			return clonePackage(p), true
		}
	}
	return Package{}, false
}

// ForTarget returns all pinned dependencies required on target, preserving
// catalog order.
func ForTarget(target string) ([]Package, error) {
	norm, err := NormalizeTarget(target)
	if err != nil {
		return nil, err
	}
	var out []Package
	for _, p := range catalog {
		if p.Target == norm && !p.Optional {
			out = append(out, clonePackage(p))
		}
	}
	return out, nil
}

// Targets returns the supported target triples in deterministic order.
func Targets() []string {
	return []string{"darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"}
}

// Components returns the supported component names in deterministic order.
func Components() []string {
	return []string{ComponentWGPU, ComponentAccessKit, ComponentWebView2}
}

// NormalizeTarget canonicalizes values like "darwin-arm64" or "linux/amd64" to
// "goos/goarch" and rejects unsupported platforms.
func NormalizeTarget(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("empty target")
	}
	if !strings.Contains(s, "/") {
		s = strings.Replace(s, "-", "/", 1)
	}
	if slices.Contains(Targets(), s) {
		return s, nil
	}
	return "", fmt.Errorf("unsupported native dependency target %q (want one of %s)", raw, strings.Join(Targets(), ", "))
}

// CLIHint returns the standard command to install dependencies for target.
func CLIHint(target string, components ...string) string {
	base := "go run github.com/linuxsong/ambi/cmd/ambi-dependencies install"
	if target != "" {
		base += " -target " + strings.ReplaceAll(target, "/", "-")
	}
	if len(components) > 0 {
		base += " -components " + strings.Join(components, ",")
	}
	return base
}

// InstallDir returns the installation directory under root for p.
func InstallDir(root string, p Package) string {
	return filepath.Join(root, "third_party", filepath.FromSlash(p.InstallSubdir))
}

// FindInstalled walks from startDir up to filesystem root looking for
// third_party/<InstallSubdir>/<fileName> matching (component, target).
func FindInstalled(startDir, component, target, fileName string) string {
	pkg, ok := Lookup(component, target)
	if !ok {
		return ""
	}
	if fileName == "" {
		fileName = pkg.PrimaryFile
	}
	rel := filepath.Join("third_party", filepath.FromSlash(pkg.InstallSubdir), filepath.FromSlash(fileName))
	dir := startDir
	for dir != "" {
		candidate := filepath.Join(dir, rel)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}

// VerifyReader verifies r matches wantSHA256 and, when wantSize > 0, has exact byte length wantSize.
func VerifyReader(r io.Reader, wantSHA256 string, wantSize int64) (int64, error) {
	h := sha256.New()
	reader := r
	if wantSize > 0 {
		reader = io.LimitReader(r, wantSize+1)
	}
	n, err := io.Copy(h, reader)
	if err != nil {
		return n, err
	}
	if wantSize > 0 && n != wantSize {
		if n > wantSize {
			return n, fmt.Errorf("size mismatch: expected %d bytes, exceeded limit (> %d bytes)", wantSize, wantSize)
		}
		return n, fmt.Errorf("size mismatch: expected %d bytes, got %d bytes", wantSize, n)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantSHA256) {
		return n, fmt.Errorf("SHA-256 mismatch: expected %s, got %s", wantSHA256, got)
	}
	return n, nil
}

// SHA256File returns the lowercase hex SHA-256 digest of the file at path.
func SHA256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFile hashes path and verifies that it matches wantSHA256.
func VerifyFile(path, wantSHA256 string) error {
	return VerifyFileExact(path, wantSHA256, 0)
}

// VerifyFileExact hashes path and verifies that it matches wantSHA256 and,
// when wantSize > 0, has exact byte size wantSize.
func VerifyFileExact(path, wantSHA256 string, wantSize int64) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err = f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", path)
	}
	if wantSize > 0 && fi.Size() != wantSize {
		return fmt.Errorf("size mismatch at %q: expected %d bytes, got %d bytes", path, wantSize, fi.Size())
	}
	if _, err := VerifyReader(f, wantSHA256, wantSize); err != nil {
		return fmt.Errorf("at %q: %w", path, err)
	}
	return nil
}

// VerifyDirectory verifies every file listed in p exists under dir without
// traversing symbolic links, has the expected size (when pinned), and matches
// its pinned SHA-256 digest.
func VerifyDirectory(p Package, dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%s (%s): %w", p.Component, p.Target, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s (%s): refusing symlink directory %q", p.Component, p.Target, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s (%s): %q is not a directory", p.Component, p.Target, dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("%s (%s): %w", p.Component, p.Target, err)
	}
	defer root.Close()
	return VerifyRootDirectory(p, root)
}

// VerifyInstalled verifies p under rootDir/third_party/<InstallSubdir>,
// ensuring no directory along the path is a symbolic link.
func VerifyInstalled(rootDir string, p Package) error {
	wsRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("%s (%s): %w", p.Component, p.Target, err)
	}
	defer wsRoot.Close()

	rel := path.Join("third_party", path.Clean(filepath.ToSlash(p.InstallSubdir)))
	cur := wsRoot
	closeCur := func() {
		if cur != nil && cur != wsRoot {
			_ = cur.Close()
		}
	}
	for _, seg := range strings.Split(rel, "/") {
		fi, lerr := cur.Lstat(seg)
		if lerr != nil {
			closeCur()
			return fmt.Errorf("%s (%s): %w", p.Component, p.Target, lerr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			closeCur()
			return fmt.Errorf("%s (%s): refusing symlink directory %q", p.Component, p.Target, seg)
		}
		if !fi.IsDir() {
			closeCur()
			return fmt.Errorf("%s (%s): %q is not a directory", p.Component, p.Target, seg)
		}
		next, oerr := cur.OpenRoot(seg)
		if oerr != nil {
			closeCur()
			return fmt.Errorf("%s (%s): %w", p.Component, p.Target, oerr)
		}
		closeCur()
		cur = next
	}
	defer closeCur()
	return VerifyRootDirectory(p, cur)
}

// VerifyRootDirectory verifies every file listed in p exists inside root
// without traversing symbolic links, has the expected size (when pinned), and
// matches its pinned SHA-256 digest.
func VerifyRootDirectory(p Package, root *os.Root) error {
	for _, f := range p.Files {
		if err := verifyFileInRoot(root, f); err != nil {
			return fmt.Errorf("%s (%s) file %q: %w", p.Component, p.Target, f.Path, err)
		}
	}
	return nil
}

func verifyFileInRoot(root *os.Root, f File) error {
	rel := path.Clean(filepath.ToSlash(f.Path))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") || strings.Contains(f.Path, "\\") {
		return fmt.Errorf("invalid relative path %q", f.Path)
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid path segment %q in %q", part, f.Path)
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		fi, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symbolic link at %q", cur)
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return fmt.Errorf("%q is not a directory", cur)
		}
		if i == len(parts)-1 && !fi.Mode().IsRegular() {
			return fmt.Errorf("%q is not a regular file", cur)
		}
	}
	file, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", rel)
	}
	if f.Size > 0 && fi.Size() != f.Size {
		return fmt.Errorf("size mismatch: expected %d bytes, got %d bytes", f.Size, fi.Size())
	}
	_, err = VerifyReader(file, f.SHA256, f.Size)
	return err
}

// MirrorURL rewrites rawURL when mirrorBase is non-empty into
// "<mirrorBase>/<component>/<version>/<basename>", preserving query-free names.
func MirrorURL(rawURL, mirrorBase, component, version string) (string, error) {
	if mirrorBase == "" {
		return rawURL, nil
	}
	base, err := url.Parse(strings.TrimRight(mirrorBase, "/"))
	if err != nil {
		return "", fmt.Errorf("invalid mirror URL %q: %w", RedactURL(mirrorBase), sanitizeURLParseReason(err))
	}
	if base.Scheme != "https" && base.Scheme != "http" {
		return "", fmt.Errorf("mirror URL %q must use http or https scheme", RedactURL(mirrorBase))
	}
	if base.Scheme == "http" && !isLoopbackHost(base.Hostname()) {
		return "", fmt.Errorf("mirror URL %q uses insecure http on non-loopback host", RedactURL(mirrorBase))
	}
	src, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid source URL %q: %w", RedactURL(rawURL), sanitizeURLParseReason(err))
	}
	name := path.Base(src.Path)
	if name == "" || name == "." || name == "/" {
		return "", fmt.Errorf("cannot derive file name from %q", RedactURL(rawURL))
	}
	joined, err := url.JoinPath(base.String(), component, version, name)
	if err != nil {
		return "", sanitizeURLParseReason(err)
	}
	return joined, nil
}

// RedactURL strips userinfo, the entire query string, and fragments from rawURL
// so CDN tokens, credentials, and signed parameters are never emitted in logs
// or error messages. Unparseable URLs collapse to a fixed placeholder.
func RedactURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "<invalid-url>"
	}
	u.User = nil
	u.ForceQuery = false
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	if u.Opaque != "" && strings.Contains(u.Opaque, "@") {
		u.Opaque = "<redacted>"
	}
	return u.String()
}

// SanitizeError scrubs embedded credentials, queries, fragments, and unsafe
// redirect/parse locations from *url.Error values and wrapped error messages
// while preserving unwrap chains.
func SanitizeError(err error, extraURLs ...string) error {
	if err == nil {
		return nil
	}
	switch e := err.(type) {
	case *url.Error:
		redactedURL := RedactURL(e.URL)
		if redactedURL == "" && e.URL != "" {
			redactedURL = "<redacted>"
		}
		sanitizedErr := SanitizeError(e.Err, extraURLs...)
		if e.Op == "parse" {
			return &url.Error{
				Op:  e.Op,
				URL: redactedURL,
				Err: sanitizeURLParseReason(sanitizedErr),
			}
		}
		return &url.Error{
			Op:  e.Op,
			URL: redactedURL,
			Err: sanitizedErr,
		}
	case interface{ Unwrap() []error }:
		errs := e.Unwrap()
		out := make([]error, len(errs))
		changed := false
		msg := err.Error()
		for i, sub := range errs {
			out[i] = SanitizeError(sub, extraURLs...)
			if out[i] != sub {
				changed = true
				if sub != nil && out[i] != nil {
					msg = strings.ReplaceAll(msg, sub.Error(), out[i].Error())
				}
			}
		}
		redactedMsg := redactMessageURLs(msg, nil, nil, extraURLs)
		if !changed && redactedMsg == err.Error() {
			return err
		}
		return &sanitizedMultiWrapError{msg: redactedMsg, errs: out}
	case interface{ Unwrap() error }:
		inner := e.Unwrap()
		sanitizedInner := SanitizeError(inner, extraURLs...)
		msg := redactMessageURLs(err.Error(), inner, sanitizedInner, extraURLs)
		if sanitizedInner == inner && msg == err.Error() {
			return err
		}
		return &sanitizedWrapError{msg: msg, err: sanitizedInner}
	default:
		msg := redactMessageURLs(err.Error(), nil, nil, extraURLs)
		if msg == err.Error() {
			return err
		}
		return errors.New(msg)
	}
}

func sanitizeURLParseReason(err error) error {
	if err == nil {
		return nil
	}
	var escErr url.EscapeError
	if errors.As(err, &escErr) {
		return errors.New("invalid URL escape")
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid port"):
		return errors.New("invalid URL port")
	case strings.Contains(msg, "control character"):
		return errors.New("invalid URL control character")
	case strings.Contains(msg, "missing protocol scheme"):
		return errors.New("missing protocol scheme")
	default:
		return errors.New("invalid URL syntax")
	}
}

type sanitizedWrapError struct {
	msg string
	err error
}

func (e *sanitizedWrapError) Error() string { return e.msg }
func (e *sanitizedWrapError) Unwrap() error { return e.err }

type sanitizedMultiWrapError struct {
	msg  string
	errs []error
}

func (e *sanitizedMultiWrapError) Error() string   { return e.msg }
func (e *sanitizedMultiWrapError) Unwrap() []error { return e.errs }

func redactMessageURLs(msg string, origInner, sanitizedInner error, extraURLs []string) string {
	if origInner != nil && sanitizedInner != nil && origInner != sanitizedInner {
		msg = strings.ReplaceAll(msg, origInner.Error(), sanitizedInner.Error())
	}
	const locPrefix = "failed to parse Location header "
	if idx := strings.Index(msg, locPrefix); idx >= 0 {
		return msg[:idx] + "failed to parse redirect Location header (<redacted>)"
	}
	for _, raw := range extraURLs {
		if raw == "" {
			continue
		}
		redacted := RedactURL(raw)
		if redacted != raw {
			msg = strings.ReplaceAll(msg, raw, redacted)
		}
	}
	msg = redactInlineHTTPURLs(msg)
	return redactQuotedURLTokens(msg)
}

func redactQuotedURLTokens(msg string) string {
	var b strings.Builder
	i := 0
	changed := false
	for i < len(msg) {
		qStart := strings.IndexByte(msg[i:], '"')
		if qStart < 0 {
			b.WriteString(msg[i:])
			break
		}
		qStart += i
		qEndRel := strings.IndexByte(msg[qStart+1:], '"')
		if qEndRel < 0 {
			b.WriteString(msg[i:])
			break
		}
		qEnd := qStart + 1 + qEndRel
		token := msg[qStart+1 : qEnd]
		if looksLikeRedactedCandidate(token) {
			redacted := RedactURL(token)
			if redacted != token {
				changed = true
				b.WriteString(msg[i : qStart+1])
				b.WriteString(redacted)
				b.WriteByte('"')
				i = qEnd + 1
				continue
			}
		}
		b.WriteString(msg[i : qEnd+1])
		i = qEnd + 1
	}
	if !changed {
		return msg
	}
	return b.String()
}

func looksLikeRedactedCandidate(token string) bool {
	if strings.Contains(token, "://") {
		return true
	}
	if strings.ContainsAny(token, "?#") && (strings.HasPrefix(token, "/") || strings.Contains(token, "/")) {
		return true
	}
	return false
}

// indexHTTPSchemeFold locates a lowercase ASCII scheme prefix in s without
// lowercasing the whole string, preserving exact UTF-8 byte offsets.
func indexHTTPSchemeFold(s, scheme string) int {
	if len(scheme) == 0 || len(s) < len(scheme) {
		return -1
	}
	limit := len(s) - len(scheme)
	for i := 0; i <= limit; i++ {
		matched := true
		for j := 0; j < len(scheme); j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != scheme[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func redactInlineHTTPURLs(msg string) string {
	for _, scheme := range []string{"https://", "http://"} {
		offset := 0
		for {
			idx := indexHTTPSchemeFold(msg[offset:], scheme)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(scheme)
			for end < len(msg) {
				b := msg[end]
				if b <= ' ' || b == '"' || b == '\'' || b == ')' || b == '>' || b == ']' {
					break
				}
				end++
			}
			candidate := msg[start:end]
			redacted := RedactURL(candidate)
			if redacted != candidate {
				msg = msg[:start] + redacted + msg[end:]
			}
			// Advance by at most the scheme width (and never past the replacement)
			// so nested same-scheme URLs and shortened forms are still inspected.
			step := max(1, min(len(scheme), len(redacted)))
			offset = min(start+step, len(msg))
		}
	}
	return msg
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func clonePackage(p Package) Package {
	files := make([]File, len(p.Files))
	copy(files, p.Files)
	p.Files = files
	return p
}
