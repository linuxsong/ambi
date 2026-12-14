//go:build windows

package win32

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestWebViewLoaderDisabledByBundle(t *testing.T) {
	old := webView2DisabledByBundle
	t.Cleanup(func() { webView2DisabledByBundle = old })
	webView2DisabledByBundle = "1"
	// A disabled bundle must bypass even a present, broken development DLL.
	dir := t.TempDir()
	t.Chdir(dir)
	dev := filepath.Join("third_party", "webview2", "windows-amd64")
	if err := os.MkdirAll(dev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dev, webViewLoaderName), []byte("not a DLL"), 0o600); err != nil {
		t.Fatal(err)
	}
	if loader, err := findWebViewLoader(); loader != nil || err != platform.ErrUnsupported {
		t.Fatalf("disabled loader = (%v, %v), want (nil, ErrUnsupported)", loader, err)
	}
}

func TestWebViewLoaderReleasesMissingExport(t *testing.T) {
	// A private copy lets us observe the module lifetime without other users.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	dll, err := os.ReadFile(filepath.Join(system, "version.dll"))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	const name = "ambi-test-missing-exports.dll"
	if err := os.WriteFile(name, dll, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openWebViewLoader(name); !errors.Is(err, windows.ERROR_PROC_NOT_FOUND) {
		t.Fatalf("loading relative path: %v, want missing export", err)
	}
	var module windows.Handle
	err = windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, windows.StringToUTF16Ptr(name), &module)
	if !errors.Is(err, windows.ERROR_MOD_NOT_FOUND) {
		t.Fatalf("rejected module still loaded: handle=%v, err=%v", module, err)
	}
}

func TestWebViewLoaderCandidateFailures(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad\x00name")
	bogus := filepath.Join(dir, webViewLoaderName)
	if err := os.WriteFile(bogus, []byte("not a DLL"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadWebViewCandidates([]string{filepath.Join(dir, "missing"), bad, bogus})
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != bad ||
		!errors.Is(err, windows.ERROR_BAD_EXE_FORMAT) || !strings.Contains(err.Error(), bogus) {
		t.Fatalf("loader errors = %v, want both stat and DLL load errors", err)
	}
	if errors.Is(err, platform.ErrUnsupported) || strings.Contains(err.Error(), "ambi-dependencies install") {
		t.Fatalf("failed candidates reported as missing: %v", err)
	}
}

func TestWebViewLoaderMissing(t *testing.T) {
	const child = "AMBI_TEST_WEBVIEW_LOADER_MISSING"
	if os.Getenv(child) == "1" {
		if (&window{}).SupportsHost(platform.HostWebView) {
			t.Fatal("SupportsHost reports WebView2 with no loader")
		}
		if _, err := loadWebView2(); !errors.Is(err, platform.ErrUnsupported) ||
			!strings.Contains(err.Error(), "WebView2Loader.dll not found") {
			t.Fatalf("missing loader: %v", err)
		}
		return
	}
	// Isolate both lookup roots even if the VM runner staged the loader.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copy := filepath.Join(dir, "no-loader.exe")
	if err := os.WriteFile(copy, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(copy, "-test.run=^TestWebViewLoaderMissing$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("subprocess: %v\n%s", err, out)
	}
}
