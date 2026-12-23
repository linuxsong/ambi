//go:build !wasm && !android && !ios

package wgpunative

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestLoadOverrideIsExclusive(t *testing.T) {
	if _, err := libraryFileName(); err != nil {
		t.Skip(err)
	}
	missing := filepath.Join(t.TempDir(), "nope", "libwgpu_native.so")
	t.Setenv(LibraryEnv, missing)
	_, err := Load()
	if errors.Is(err, ErrLibraryNotFound) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load = %v, want a missing explicit path", err)
	}
	if !strings.Contains(err.Error(), missing) || strings.Contains(err.Error(), "third_party") {
		t.Fatalf("error should list only the override path:\n%v", err)
	}
}

func TestLoadRejectsNonLibrary(t *testing.T) {
	if _, err := libraryFileName(); err != nil {
		t.Skip(err)
	}
	bogus := filepath.Join(t.TempDir(), "libwgpu_native.so")
	if err := os.WriteFile(bogus, []byte("not a library"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(LibraryEnv, bogus)
	if _, err := Load(); err == nil || errors.Is(err, ErrLibraryNotFound) ||
		!strings.Contains(err.Error(), bogus) || !strings.Contains(err.Error(), "open library") {
		t.Fatalf("Load = %v", err)
	}
}

func TestLoadCandidatesMissingAndStatFailure(t *testing.T) {
	dir := t.TempDir()
	missing := []string{filepath.Join(dir, "one"), filepath.Join(dir, "two")}
	_, err := loadCandidates(missing, false, loadPath)
	if !errors.Is(err, ErrLibraryNotFound) || !strings.Contains(err.Error(), missing[0]) || !strings.Contains(err.Error(), missing[1]) {
		t.Fatalf("missing candidates = %v", err)
	}

	// A NUL forces a stat error even when the test runs as root.
	bad := filepath.Join(dir, "bad\x00name")
	_, err = loadCandidates(append(missing, bad), false, loadPath)
	var pathErr *os.PathError
	if errors.Is(err, ErrLibraryNotFound) || !errors.As(err, &pathErr) || pathErr.Path != bad {
		t.Fatalf("stat error = %v", err)
	}
}

func TestLoadCandidatesPreservesLoadFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "present")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(dir, "missing"), path}
	wrongVersion := checkVersion(0x1c000101)
	if wrongVersion == nil || !strings.Contains(wrongVersion.Error(), "0x1c000101") || !strings.Contains(wrongVersion.Error(), formatVersion(pinnedVersion)) {
		t.Fatalf("wrong version = %v", wrongVersion)
	}
	if err := checkVersion(pinnedVersion); err != nil {
		t.Fatal(err)
	}
	// Inject platform loader errors without requiring foreign binaries or a C compiler.
	for name, cause := range map[string]error{
		"wrong architecture": syscall.ENOEXEC,
		"permission denied":  os.ErrPermission,
		"missing dependency": os.ErrNotExist,
		"missing symbol":     errors.New("missing symbol wgpuGetVersion"),
		"wrong version":      wrongVersion,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadCandidates(paths, false, func(string) (*Library, error) { return nil, cause })
			if errors.Is(err, ErrLibraryNotFound) || !errors.Is(err, cause) || !strings.Contains(err.Error(), path) {
				t.Fatalf("load failure = %v, want %v at %s", err, cause, path)
			}
		})
	}
}

func TestSearchPathsWalkUp(t *testing.T) {
	paths := searchPaths("libwgpu_native.test")
	wd, _ := os.Getwd()
	want := filepath.Join(filepath.Dir(wd), "third_party", "wgpu", runtime.GOOS+"-"+runtime.GOARCH, "libwgpu_native.test")
	found := false
	for _, p := range paths {
		found = found || p == want
	}
	if !found {
		t.Fatalf("search paths %v do not include parent directory candidate %s", paths, want)
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		if paths[0] != filepath.Join(filepath.Dir(exe), "libwgpu_native.test") {
			t.Fatalf("first candidate %s is not next to the executable", paths[0])
		}
	}
}

func TestExecutablePathsPackaged(t *testing.T) {
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	// A macOS bundle: Name.app/Contents/MacOS/app, library in Contents/Frameworks.
	got := executablePaths(filepath.FromSlash("/Applications/Todo.app/Contents/MacOS/todo"), "darwin", "libwgpu_native.dylib")
	if want := filepath.FromSlash("/Applications/Todo.app/Contents/Frameworks/libwgpu_native.dylib"); got[1] != want {
		t.Errorf("darwin: %v", got)
	}
	// A Linux package: /usr/bin/app -> /opt/app/bin/app, library in /opt/app/lib.
	exe := filepath.Join(dir, "opt", "app", "bin", "app")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	// Windows: only next to the executable.
	got = executablePaths(exe, "windows", "wgpu_native.dll")
	if want := filepath.Join(dir, "opt", "app", "bin", "wgpu_native.dll"); len(got) != 1 || got[0] != want {
		t.Errorf("windows: %v, want [%s]", got, want)
	}
	if runtime.GOOS == "windows" {
		// Symlink resolution is host-specific; the Linux layout is covered on Unix hosts.
		return
	}
	link := filepath.Join(dir, "app")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	got = executablePaths(link, "linux", "libwgpu_native.so")
	want := []string{filepath.Join(dir, "opt", "app", "bin", "libwgpu_native.so"), filepath.Join(dir, "opt", "app", "lib", "libwgpu_native.so")}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("linux: %v, want %v", got, want)
	}
}

func copyTestFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func TestLoadFindsThirdParty(t *testing.T) {
	origLib := os.Getenv(LibraryEnv)
	var origAbs string
	if origLib != "" {
		abs, err := filepath.Abs(origLib)
		if err != nil {
			t.Fatal(err)
		}
		origAbs = abs
	}
	t.Setenv(LibraryEnv, "")
	lib, err := Load()
	if errors.Is(err, ErrLibraryNotFound) && origAbs != "" {
		if _, statErr := os.Stat(origAbs); statErr == nil {
			libName, nameErr := libraryFileName()
			if nameErr != nil {
				t.Fatal(nameErr)
			}
			relSuffix := filepath.Join("third_party", "wgpu", runtime.GOOS+"-"+runtime.GOARCH, libName)
			if root, ok := strings.CutSuffix(filepath.Clean(origAbs), string(filepath.Separator)+relSuffix); ok {
				if root == "" || root == filepath.VolumeName(origAbs) {
					root += string(filepath.Separator)
				}
				t.Chdir(root)
			} else {
				tmp := t.TempDir()
				dst := filepath.Join(tmp, relSuffix)
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(origAbs, dst); err != nil {
					if runtime.GOOS == "windows" {
						// Windows LoadLibraryEx maps a loaded DLL for the process lifetime and never
						// unloads it; use os.MkdirTemp with best-effort cleanup so t.TempDir() does
						// not fail with Access is denied on copied DLLs.
						copyDir, mkErr := os.MkdirTemp("", "ambi-wgpu-test-*") //nolint:usetesting // DLL mapped by LoadLibraryEx stays locked, so t.TempDir() cleanup fails on Windows.
						if mkErr != nil {
							t.Fatal(mkErr)
						}
						t.Cleanup(func() { _ = os.RemoveAll(copyDir) })
						tmp = copyDir
						dst = filepath.Join(tmp, relSuffix)
						if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
							t.Fatal(err)
						}
					}
					if err := copyTestFile(origAbs, dst); err != nil {
						t.Fatal(err)
					}
				}
				sub := filepath.Join(tmp, "a", "b")
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				t.Chdir(sub)
			}
			lib, err = Load()
		}
	}
	if errors.Is(err, ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native not installed (run scripts/fetch-wgpu.sh): %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
	again, err := Load()
	if err != nil || again != lib {
		t.Fatalf("second Load = %p, %v; want cached %p", again, err, lib)
	}
	if lib.version != pinnedVersion {
		t.Fatalf("version %#x", lib.version)
	}
}
