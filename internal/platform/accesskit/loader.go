//go:build !wasm && !android && !ios

package accesskit

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const libraryEnv = "AMBI_ACCESSKIT_LIB"
const upstreamVersion = "0.23.2"

func pinnedVersion() string {
	if runtime.GOOS == "linux" {
		return upstreamVersion + "+ambi.1"
	}
	return upstreamVersion
}

// Library owns a loaded accesskit-c library and its bound symbols. Successfully
// loaded libraries stay open for the lifetime of the process.
type Library struct {
	handle   uintptr
	common   procedures
	platform platformProcedures
}

var libraries struct {
	sync.Mutex
	byPath map[string]*Library
}

var loggedVersionFailures sync.Map

// disabledByBundle is set via -ldflags -X by ambi-bundle when packaged with -without-accesskit.
var disabledByBundle string

// ErrDisabled indicates that AccessKit was intentionally disabled at bundle time.
var ErrDisabled = errors.New("accesskit disabled at bundle time")

// DisabledByBundle reports whether the executable was packaged with -without-accesskit.
func DisabledByBundle() bool {
	return disabledByBundle == "1"
}

// Load returns the first usable pinned library. AMBI_ACCESSKIT_LIB, if
// specified, is the sole candidate. Otherwise it checks beside the executable,
// in the packaged-app library directory, then in third_party/accesskit in
// the current directory or its parents.
func Load() (*Library, error) {
	if DisabledByBundle() {
		return nil, ErrDisabled
	}
	name, err := libraryName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	var paths []string
	if override := os.Getenv(libraryEnv); override != "" {
		paths = []string{override}
	} else {
		exe, _ := os.Executable()
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		cwd, _ := os.Getwd()
		paths = searchPaths(exe, cwd, runtime.GOOS, runtime.GOARCH, name)
	}
	var tried, badVersions []string
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			tried = append(tried, path+": "+err.Error())
			continue
		}
		if err := checkVersion(path); err != nil {
			problem := path + ": " + err.Error()
			tried = append(tried, problem)
			badVersions = append(badVersions, problem)
			continue
		}
		lib, err := loadPath(path)
		if err != nil {
			tried = append(tried, path+": "+err.Error())
			continue
		}
		for _, problem := range badVersions {
			if _, logged := loggedVersionFailures.LoadOrStore(problem, true); !logged {
				log.Printf("ambi: skipping AccessKit library %s", problem)
			}
		}
		return lib, nil
	}
	// The platform logs this once when falling back to its own backend.
	return nil, fmt.Errorf("accesskit-c %s unavailable; set %s or run go run github.com/linuxsong/ambi/cmd/ambi-dependencies install -components accesskit; tried:\n  %s",
		pinnedVersion(), libraryEnv, strings.Join(tried, "\n  "))
}

func libraryName(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "libaccesskit.dylib", nil
	case "linux/amd64", "linux/arm64":
		return "libaccesskit.so", nil
	case "windows/amd64", "windows/arm64":
		return "accesskit.dll", nil
	}
	return "", fmt.Errorf("no pinned AccessKit build for %s/%s", goos, goarch)
}

func searchPaths(exe, cwd, goos, goarch, name string) []string {
	var paths []string
	if exe != "" {
		dir := filepath.Dir(exe)
		paths = append(paths, filepath.Join(dir, name))
		switch goos {
		case "darwin":
			paths = append(paths, filepath.Join(dir, "..", "Frameworks", name))
		case "linux":
			paths = append(paths, filepath.Join(dir, "..", "lib", name))
		}
	}
	for dir := cwd; dir != ""; dir = filepath.Dir(dir) {
		paths = append(paths, filepath.Join(dir, "third_party", "accesskit", goos+"-"+goarch, name))
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return paths
}

func checkVersion(path string) error {
	dir := filepath.Dir(path)
	files := []string{path + ".VERSION", filepath.Join(dir, "VERSION")}
	if filepath.Base(dir) == "Frameworks" {
		// macOS signing expects code in Frameworks and metadata in Resources.
		files = append(files, filepath.Join(dir, "..", "Resources", "AccessKit", "VERSION"))
	}
	for _, metadata := range files {
		data, err := os.ReadFile(metadata)
		if errors.Is(err, os.ErrNotExist) {
			continue // an explicit raw library may have no version metadata
		}
		if err != nil {
			return err
		}
		if version := strings.TrimSpace(string(data)); version != pinnedVersion() {
			return fmt.Errorf("%s has version %q, need %s", metadata, version, pinnedVersion())
		}
		return nil
	}
	return nil
}

func loadPath(path string) (*Library, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	libraries.Lock()
	defer libraries.Unlock()
	if lib := libraries.byPath[absolute]; lib != nil {
		return lib, nil
	}
	handle, err := openLibrary(absolute)
	if err != nil {
		return nil, err
	}
	lib := &Library{handle: handle}
	for _, binding := range append(lib.common.table(), lib.platform.table()...) {
		if err := bindSymbol(handle, binding); err != nil {
			// No symbol has been called, so this rejected library can close.
			closeLibrary(handle)
			return nil, fmt.Errorf("missing symbol %s: %w", binding.name, err)
		}
	}
	for _, binding := range lib.platform.optionalTable() {
		// Optional extension symbols (e.g. future fork hooks) degrade cleanly
		// when absent from the pinned upstream release.
		_ = bindSymbol(handle, binding)
	}
	if libraries.byPath == nil {
		libraries.byPath = make(map[string]*Library)
	}
	libraries.byPath[absolute] = lib
	return lib, nil
}
