//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const webViewLoaderName = "WebView2Loader.dll"

type webViewLoader struct {
	create  uintptr
	version string
}

// Set by ambi-bundle -without-webview2 via -ldflags -X.
var webView2DisabledByBundle string

var loadWebView2 = sync.OnceValues(findWebViewLoader)

func findWebViewLoader() (*webViewLoader, error) {
	if webView2DisabledByBundle == "1" || runtime.GOARCH != "amd64" {
		return nil, platform.ErrUnsupported
	}
	return loadWebViewCandidates(webViewLoaderPaths())
}

func loadWebViewCandidates(paths []string) (*webViewLoader, error) {
	if len(paths) == 0 {
		return nil, errors.New("win32: no WebView2 loader search paths")
	}
	var attempts []error
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				attempts = append(attempts, err)
			}
			continue
		}
		loader, err := openWebViewLoader(path)
		if err == nil {
			return loader, nil
		}
		attempts = append(attempts, fmt.Errorf("%s: %w", path, err))
	}
	if err := errors.Join(attempts...); err != nil {
		return nil, fmt.Errorf("win32: WebView2: %w", err)
	}
	return nil, fmt.Errorf("%w: %s not found; run go run github.com/linuxsong/ambi/cmd/ambi-dependencies install -target windows-amd64 -components webview2", platform.ErrUnsupported, webViewLoaderName)
}

func webViewLoaderPaths() []string {
	var paths []string
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		paths = append(paths, filepath.Join(filepath.Dir(exe), webViewLoaderName))
	}
	if dir, err := os.Getwd(); err == nil {
		for {
			paths = append(paths, filepath.Join(dir, "third_party", "webview2", "windows-amd64", webViewLoaderName))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return paths
}

func openWebViewLoader(path string) (loader *webViewLoader, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.LoadLibraryEx(abs, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
	if err != nil {
		return nil, err
	}
	// Only the accepted loader stays resident for the lifetime of the process.
	defer func() {
		if loader == nil {
			windows.FreeLibrary(h)
		}
	}()
	const createName = "CreateCoreWebView2EnvironmentWithOptions"
	const versionName = "GetAvailableCoreWebView2BrowserVersionString"
	create, err := windows.GetProcAddress(h, createName)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", createName, err)
	}
	version, err := windows.GetProcAddress(h, versionName)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", versionName, err)
	}
	var value uintptr
	hr := callWebViewLoader(version, 0, uintptr(unsafe.Pointer(&value)))
	text := taskString(value)
	if failed(hr) {
		return nil, hresultError(versionName, hr)
	}
	if text == "" {
		return nil, errors.New("WebView2 Runtime not found")
	}
	return &webViewLoader{create: create, version: text}, nil
}

// Keep pointer arguments stable across callbacks, as in call.
//
//go:uintptrescapes
func callWebViewLoader(proc uintptr, args ...uintptr) uint32 {
	hr, _, _ := syscall.SyscallN(proc, args...)
	return uint32(hr)
}
