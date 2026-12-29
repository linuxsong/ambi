//go:build !wasm && !android && !ios

package wgpunative

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// LibraryEnv names the environment variable that overrides the library
// search with one explicit file path.
const LibraryEnv = "AMBI_WGPU_LIB"

// pinnedVersion is wgpuGetVersion() of wgpu-native v29.0.1.1. The bindings
// mirror that exact ABI, so any other build is rejected.
const pinnedVersion uint32 = 0x1d000101

// Library is a loaded wgpu-native shared library with every function this
// package uses bound exactly once. A Library is never unloaded: native
// callbacks and handles may outlive any Go owner.
type Library struct {
	path            string
	handle          uintptr
	version         uint32
	fn              procs
	deviceGetLimits func(uintptr, *wgpuLimits) uint32
}

// Path returns the file the library was loaded from.
func (l *Library) Path() string { return l.path }

// VersionString returns the dotted wgpu-native version string (e.g. "v29.0.1.1").
func (l *Library) VersionString() string {
	if l == nil {
		return ""
	}
	return formatVersion(l.version)
}

func formatVersion(v uint32) string {
	return fmt.Sprintf("v%d.%d.%d.%d", (v>>24)&0xff, (v>>16)&0xff, (v>>8)&0xff, v&0xff)
}

var libraries struct {
	sync.Mutex
	byPath map[string]*Library
}

// Load finds, opens and binds wgpu-native. Search order:
//
//  1. $AMBI_WGPU_LIB, if set; it is then the only candidate, so a broken
//     override fails loudly instead of silently picking another build.
//  2. libwgpu_native.{dylib,so} or wgpu_native.dll next to the running
//     executable (symlinks resolved), then in the packaged-app location
//     relative to it: ../Frameworks on macOS (Name.app/Contents/MacOS/exe)
//     and ../lib on Linux (prefix/bin/exe). Windows has only the first.
//  3. third_party/wgpu/<goos>-<goarch>/<library file> in the current
//     working directory or any of its parents.
//
// The first candidate that loads and reports the pinned version wins. The
// result is cached per path, so repeated calls are cheap and share bindings.
func Load() (*Library, error) {
	name, err := libraryFileName()
	if err != nil {
		return nil, webgpu.WrapStage(webgpu.StageLibrary, err)
	}
	override := os.Getenv(LibraryEnv)
	var candidates []string
	if override != "" {
		candidates = []string{override}
	} else {
		candidates = searchPaths(name)
	}
	lib, err := loadCandidates(candidates, override != "", loadPath)
	if err != nil {
		return nil, webgpu.WrapStage(webgpu.StageLibrary, err)
	}
	configureWGPULog(lib)
	return lib, nil
}

func loadCandidates(candidates []string, explicit bool, load func(string) (*Library, error)) (*Library, error) {
	if len(candidates) == 0 {
		return nil, errors.New("gpu: no wgpu-native search paths")
	}
	var failures []error
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			if explicit || !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, err)
			}
			continue
		}
		// Even a not-exist error here can refer to a dependency of an installed library.
		lib, err := load(p)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", p, err))
			continue
		}
		return lib, nil
	}
	if err := errors.Join(failures...); err != nil {
		return nil, fmt.Errorf("gpu: load wgpu-native: %w", err)
	}
	return nil, fmt.Errorf("%w; set %s or run go run github.com/linuxsong/ambi/cmd/ambi-dependencies install -components wgpu; tried:\n  %s",
		ErrLibraryNotFound, LibraryEnv, strings.Join(candidates, "\n  "))
}

// ErrLibraryNotFound is wrapped by Load only when all default candidates are absent.
var ErrLibraryNotFound = errors.New("gpu: wgpu-native v29.0.1.1 library not found")

func libraryFileName() (string, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "libwgpu_native.dylib", nil
	case "linux/amd64", "linux/arm64":
		return "libwgpu_native.so", nil
	case "windows/amd64":
		return "wgpu_native.dll", nil
	}
	return "", fmt.Errorf("gpu: unsupported platform %s/%s", runtime.GOOS, runtime.GOARCH)
}

func searchPaths(name string) []string {
	var out []string
	if exe, err := os.Executable(); err == nil {
		out = append(out, executablePaths(exe, runtime.GOOS, name)...)
	}
	if dir, err := os.Getwd(); err == nil {
		rel := filepath.Join("third_party", "wgpu", runtime.GOOS+"-"+runtime.GOARCH, name)
		for {
			out = append(out, filepath.Join(dir, rel))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return out
}

// executablePaths returns the candidates relative to the executable exe:
// its directory and the platform's package library directory. Windows
// applications keep their DLLs next to the executable.
func executablePaths(exe, goos, name string) []string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real // e.g. /usr/bin/app -> /opt/app/bin/app
	}
	dir := filepath.Dir(exe)
	if goos == "windows" {
		return []string{filepath.Join(dir, name)}
	}
	lib := "lib"
	if goos == "darwin" {
		lib = "Frameworks"
	}
	return []string{filepath.Join(dir, name), filepath.Join(dir, "..", lib, name)}
}

func loadPath(path string) (*Library, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	libraries.Lock()
	defer libraries.Unlock()
	if lib := libraries.byPath[abs]; lib != nil {
		return lib, nil
	}
	handle, err := openLibrary(abs)
	if err != nil {
		return nil, fmt.Errorf("open library: %w", err)
	}
	lib := &Library{path: abs, handle: handle}
	for _, e := range lib.fn.table() {
		sym, err := librarySymbol(handle, e.name)
		if err != nil {
			// Unloading is safe here: nothing has been called yet.
			closeLibrary(handle)
			return nil, fmt.Errorf("missing symbol %s: %w", e.name, err)
		}
		if !lib.fn.bindSyscallN(e.name, sym) {
			purego.RegisterFunc(e.fn, sym)
		}
	}
	lib.version = lib.fn.getVersion()
	if err := checkVersion(lib.version); err != nil {
		closeLibrary(handle)
		return nil, err
	}
	limitsSym, err := librarySymbol(handle, "wgpuDeviceGetLimits")
	if err != nil {
		closeLibrary(handle)
		return nil, fmt.Errorf("missing symbol wgpuDeviceGetLimits: %w", err)
	}
	purego.RegisterFunc(&lib.deviceGetLimits, limitsSym)
	if libraries.byPath == nil {
		libraries.byPath = map[string]*Library{}
	}
	libraries.byPath[abs] = lib
	return lib, nil
}

func checkVersion(version uint32) error {
	if version != pinnedVersion {
		return fmt.Errorf("wgpu-native version 0x%08x, need %s (0x%08x)", version, formatVersion(pinnedVersion), pinnedVersion)
	}
	return nil
}
