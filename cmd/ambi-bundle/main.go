// Command ambi-bundle packages an ambi application with its wgpu-native
// library for distribution:
//
//   - darwin/arm64: Name.app with the executable in Contents/MacOS, the
//     libraries in Contents/Frameworks, Info.plist and an optional icon,
//     code signed (ad hoc by default). Uses built-in NSAccessibility by
//     default; pass -accesskit <path> to bundle AccessKit explicitly.
//   - linux/amd64 and linux/arm64: a tar.gz with bin/, lib/ and share/ (desktop entry and
//     icon), and with -deb also a Debian package installing to /opt/<name>.
//   - windows/amd64: a zip with the GUI executable, wgpu-native, AccessKit,
//     the optional WebView2 loader and their license notices. Pass
//     -without-accesskit to omit AccessKit and disable the UIA bridge.
//
// The wgpu loader looks next to the executable, then in ../Frameworks
// (macOS) or ../lib (Linux), so the packaged program needs no
// AMBI_WGPU_LIB. Examples:
//
//	go run ./cmd/ambi-bundle -name Todos -id com.example.todos ./examples/todo
//	go run ./cmd/ambi-bundle -target linux/amd64 -name Todos -icon todo.png -deb ./examples/todo
//	go run ./cmd/ambi-bundle -target windows/amd64 -name Todos -icon todo.png ./examples/todo
//
// Developer ID signing: -sign "Developer ID Application: Name (TEAMID)"
// enables the hardened runtime and a secure timestamp; notarize the result
// with xcrun notarytool and staple it (see docs/GUIDE.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

// spec describes one package.
type spec struct {
	Target          string // GOOS/GOARCH
	Exe             string // executable file name
	Name            string // display name
	ID              string // bundle identifier (reverse DNS)
	Version         string
	BuildNumber     int // optional 0..65535 fourth version component (macOS CFBundleVersion / Windows FileVersion)
	Description     string
	Icon            string // optional PNG, ICNS (macOS) or SVG (Linux)
	WGPU            string // libwgpu_native path
	wgpuDir         string // original library directory, for its notices
	WebView2        string // Windows WebView2Loader.dll path
	webView2Dir     string // original library directory, for its notices
	WithoutWebView2 bool   // Windows: the application does not use WebView
	Out             string // output directory
	MinMacOS        string
	Sign            string // codesign identity; "" = do not sign
	Entitlements    string
	Deb             bool
	Maintainer      string

	AccessKit        string // AccessKit shared library path (macOS / Linux / Windows)
	accessKitSrc     string // original AccessKit path before staging, for sidecar .VERSION lookup
	accessKitDir     string // original AccessKit directory, for VERSION and notices
	WithoutAccessKit bool   // omit AccessKit (macOS: built-in NSAccessibility; Linux/Windows: disable AccessKit bridge)
	WPE              string // optional Linux WPE WebKit 2.54.3+ runtime directory (lib/ and libexec/wpe-webkit-2.0/)

	license, notices []byte
}

func main() {
	var s spec
	ldflags := flag.String("ldflags", "-s -w", "go build -ldflags (Windows always uses the GUI subsystem)")
	flag.StringVar(&s.Target, "target", runtime.GOOS+"/"+runtime.GOARCH, "darwin/arm64, linux/amd64, linux/arm64 or windows/amd64")
	flag.StringVar(&s.Name, "name", "", "display name (default: the executable name)")
	flag.StringVar(&s.Exe, "exe", "", "executable name (default: last element of the package path)")
	flag.StringVar(&s.ID, "id", "", "bundle identifier, e.g. com.example.todos (required for macOS; sets Windows AUMID / manifest identity when provided)")
	flag.StringVar(&s.Version, "version", "0.1.0", "package version (Windows: 1-4 numeric components; optional -prerelease or +metadata)")
	flag.IntVar(&s.BuildNumber, "build-number", 0, "optional build number (0..65535; macOS CFBundleVersion, Windows 4th FileVersion component)")
	flag.StringVar(&s.Description, "description", "", "one-line description (Linux desktop entry/Debian package, Windows file description)")
	flag.StringVar(&s.Icon, "icon", "", "icon: square PNG (Windows scales to 16-256 px), ICNS (macOS) or SVG (Linux)")
	flag.StringVar(&s.WGPU, "wgpu", "", "libwgpu_native path (default: $AMBI_WGPU_LIB, else third_party/wgpu/<os>-<arch>/ in . or a parent)")
	flag.StringVar(&s.AccessKit, "accesskit", "", "AccessKit library path (macOS: opt-in only; Linux/Windows default: $AMBI_ACCESSKIT_LIB, else third_party/accesskit/<os>-<arch>/ in . or a parent)")
	flag.BoolVar(&s.WithoutAccessKit, "without-accesskit", false, "omit AccessKit (default on macOS; Linux/Windows: disable AccessKit bridge)")
	flag.BoolVar(&s.WithoutWebView2, "without-webview2", false, "Windows: omit WebView2Loader.dll for an application without WebView")
	flag.StringVar(&s.WebView2, "webview2", "", "Windows WebView2Loader.dll (default: third_party/webview2/windows-amd64/ in . or a parent)")
	flag.StringVar(&s.WPE, "wpe", "", "linux: disabled in v0.1.0-alpha.1 (experimental WPE WebKit runtime bundling is deferred)")
	flag.StringVar(&s.Out, "o", "dist", "output directory")
	flag.StringVar(&s.MinMacOS, "min-macos", "11.0", "LSMinimumSystemVersion")
	flag.StringVar(&s.Sign, "sign", "-", `macOS codesign identity: "-" ad hoc, a Developer ID identity, or "" for no signing`)
	flag.StringVar(&s.Entitlements, "entitlements", "", "entitlements plist for codesign")
	flag.BoolVar(&s.Deb, "deb", false, "linux: also build a .deb")
	flag.StringVar(&s.Maintainer, "maintainer", "unknown <unknown@example.com>", "linux: Debian Maintainer field")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: ambi-bundle [flags] <main package>")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	pkg := flag.Arg(0)
	if s.Exe == "" {
		s.Exe = path.Base(filepath.ToSlash(filepath.Clean(pkg)))
	}
	out, err := run(s, pkg, *ldflags)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ambi-bundle:", err)
		os.Exit(1)
	}
	for _, p := range out {
		fmt.Println(p)
	}
}

// run builds pkg and packages it; it returns the created paths.
func run(s spec, pkg, ldflags string) ([]string, error) {
	if err := s.complete(); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "ambi-bundle")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	s.WGPU, s.wgpuDir, err = stagePinnedBundleComponent(nativedeps.ComponentWGPU, s.Target, s.WGPU, tmp)
	if err != nil {
		return nil, err
	}
	if s.AccessKit != "" {
		s.AccessKit, s.accessKitDir, err = stagePinnedBundleComponent(nativedeps.ComponentAccessKit, s.Target, s.AccessKit, tmp)
		if err != nil {
			return nil, err
		}
		s.accessKitSrc = ""
	}
	if s.Target == "windows/amd64" && s.WebView2 != "" {
		s.WebView2, s.webView2Dir, err = stagePinnedBundleComponent(nativedeps.ComponentWebView2, s.Target, s.WebView2, tmp)
		if err != nil {
			return nil, err
		}
	}
	return buildBundle(s, pkg, ldflags, tmp)
}

const accessKitDisabledLDFlag = "-X github.com/linuxsong/ambi/internal/platform/accesskit.disabledByBundle=1"

// buildBundle builds and packages using the resolved inputs. The caller owns tmp.
func buildBundle(s spec, pkg, ldflags, tmp string) ([]string, error) {
	if s.WPE != "" {
		return nil, errWPEBundlingDisabled
	}
	if err := validatePathComponent("-exe", s.Exe, true); err != nil {
		return nil, err
	}
	if err := validatePathComponent("-version", s.Version, false); err != nil {
		return nil, err
	}
	if s.ID != "" {
		if err := validatePathComponent("-id", s.ID, false); err != nil {
			return nil, err
		}
	}
	bin := filepath.Join(tmp, s.Exe)
	goos, goarch, _ := strings.Cut(s.Target, "/")
	env := append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	var err error
	if goos == "windows" {
		err = buildWindows(s, pkg, bin, ldflags, env)
	} else {
		var extra string
		if s.WithoutAccessKit {
			extra = accessKitDisabledLDFlag
		}
		err = goBuild(context.Background(), pkg, bin, env, combineLDFlags(ldflags, extra)...)
	}
	if err != nil {
		return nil, err
	}
	if err := collectNotices(&s, bin, pkg, env); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Out, 0o755); err != nil {
		return nil, err
	}
	if goos == "windows" {
		archive, err := packageWindows(s, bin)
		if err != nil {
			return nil, err
		}
		return []string{archive}, nil
	}
	if goos == "darwin" {
		app, err := bundleMacOS(s, bin)
		if err != nil {
			return nil, err
		}
		return []string{app}, nil
	}
	return packageLinux(s, bin)
}

func goBuild(ctx context.Context, pkg, bin string, env []string, linkerFlags ...string) error {
	args := []string{"build", "-trimpath", "-o", bin}
	for _, flags := range linkerFlags {
		args = append(args, "-ldflags", flags)
	}
	cmd := exec.CommandContext(ctx, "go", append(args, pkg)...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build %s: %w", pkg, err)
	}
	return ctx.Err()
}

// Go uses only the last -ldflags argument matching a package. Append required
// flags to the caller's argument and keep an unqualified fallback in case
// the caller's pattern does not match the main package.
func combineLDFlags(base, extra string) []string {
	if extra == "" {
		return []string{base}
	}
	base = strings.TrimSpace(base)
	if base == "" {
		return []string{extra}
	}
	if !strings.HasPrefix(base, "-") && strings.Contains(base, "=") {
		return []string{extra, base + " " + extra}
	}
	return []string{base + " " + extra}
}

func validatePathComponent(field, value string, allowSpace bool) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("bad %s %q: must not be empty", field, value)
	}
	if value == "." || value == ".." || strings.Contains(value, "..") {
		return fmt.Errorf("bad %s %q: path traversal is not allowed", field, value)
	}
	if strings.ContainsAny(value, `/\`) {
		return fmt.Errorf("bad %s %q: path separators are not allowed", field, value)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("bad %s %q: control characters are not allowed", field, value)
		}
		if !allowSpace && unicode.IsSpace(r) {
			return fmt.Errorf("bad %s %q: whitespace is not allowed", field, value)
		}
	}
	return nil
}

func validateDisplayName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("bad -name %q: must not be empty", name)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("bad -name %q: path traversal or separators are not allowed", name)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("bad -name %q: control characters are not allowed", name)
	}
	return nil
}

// complete validates s and fills in defaults.
func (s *spec) complete() error {
	if s.WPE != "" {
		return errWPEBundlingDisabled
	}
	wgpuPkg, ok := nativedeps.Lookup(nativedeps.ComponentWGPU, s.Target)
	if !ok {
		return fmt.Errorf("unsupported target %q (want darwin/arm64, linux/amd64, linux/arm64 or windows/amd64)", s.Target)
	}
	s.Target = wgpuPkg.Target
	libName := wgpuPkg.PrimaryFile
	if s.Target == "darwin/arm64" && s.ID == "" {
		return errors.New("-id is required for macOS bundles (e.g. com.example.app)")
	}
	if s.BuildNumber < 0 || s.BuildNumber > 65535 {
		return fmt.Errorf("invalid -build-number %d: want 0..65535", s.BuildNumber)
	}
	if err := validatePathComponent("-exe", s.Exe, true); err != nil {
		return fmt.Errorf("bad executable name %q: %w", s.Exe, err)
	}
	if s.Name == "" {
		s.Name = s.Exe
	}
	if err := validateDisplayName(s.Name); err != nil {
		return err
	}
	if err := validatePathComponent("-version", s.Version, false); err != nil {
		return err
	}
	if s.ID != "" && s.Target != "windows/amd64" {
		if err := validatePathComponent("-id", s.ID, false); err != nil {
			return err
		}
	}
	if hasPrereleaseTag(s.Version) && s.BuildNumber == 0 {
		return fmt.Errorf("pre-release %s needs -build-number (e.g. 1); later builds need higher numbers", s.Version)
	}
	if strings.HasPrefix(s.Target, "linux/") {
		if err := validateLinuxSpec(*s); err != nil {
			return err
		}
	}
	if s.Target == "windows/amd64" {
		if err := checkWindowsNames(s.Exe, s.Version); err != nil {
			return err
		}
		if err := checkWindowsID(s.ID); err != nil {
			return err
		}
		if s.WithoutWebView2 {
			if s.WebView2 != "" {
				return errors.New("-without-webview2 conflicts with -webview2")
			}
		} else {
			if s.WebView2 == "" {
				if cwd, err := os.Getwd(); err == nil {
					s.WebView2 = nativedeps.FindInstalled(cwd, nativedeps.ComponentWebView2, s.Target, "WebView2Loader.dll")
				}
			}
			if s.WebView2 == "" {
				return fmt.Errorf("WebView2Loader.dll not found: run %s or pass -webview2",
					nativedeps.CLIHint(s.Target, nativedeps.ComponentWebView2))
			}
			if _, err := os.Stat(s.WebView2); err != nil {
				return err
			}
		}
	}
	if s.WithoutAccessKit && s.AccessKit != "" {
		return errors.New("-without-accesskit conflicts with -accesskit")
	}
	if supportsAccessKitByDefault(s.Target) {
		if !s.WithoutAccessKit {
			var err error
			s.AccessKit, err = accessKitSource(s.Target, s.AccessKit)
			if err != nil {
				return err
			}
		}
	} else if s.AccessKit != "" {
		if _, ok := nativedeps.Lookup(nativedeps.ComponentAccessKit, s.Target); !ok {
			return fmt.Errorf("-accesskit is not supported on target %s", s.Target)
		}
		var err error
		s.AccessKit, err = accessKitSource(s.Target, s.AccessKit)
		if err != nil {
			return err
		}
	} else {
		s.WithoutAccessKit = true
	}
	if s.WGPU == "" {
		s.WGPU = findWGPU(s.Target, libName)
	}
	if s.WGPU == "" {
		return fmt.Errorf("%s not found: pass -wgpu, set AMBI_WGPU_LIB or run %s",
			libName, nativedeps.CLIHint(s.Target, nativedeps.ComponentWGPU))
	}
	if _, err := os.Stat(s.WGPU); err != nil {
		return err
	}
	return nil
}

// findWGPU returns $AMBI_WGPU_LIB when its base name matches the target's library,
// else third_party/wgpu/<os>-<arch>/<lib> in the working directory or a
// parent ("" when there is none).
func findWGPU(target, lib string) string {
	if p := os.Getenv("AMBI_WGPU_LIB"); p != "" && filepath.Base(p) == lib {
		return p
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return nativedeps.FindInstalled(cwd, nativedeps.ComponentWGPU, target, lib)
}

// copyFile copies src to dst with mode perm.
func copyFile(dst, src string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
