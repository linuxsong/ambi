package main

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/pe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

const windowsObjectName = "ambi_bundle_windows_amd64.syso"

// Windows file names must also be usable when cross-packaging on Unix.
func checkWindowsNames(exe, version string) error {
	for _, name := range []string{exe, version} {
		if err := validatePathComponent("Windows file name", name, name == exe); err != nil {
			return fmt.Errorf("invalid Windows file name component %q: %w", name, err)
		}
		if strings.ContainsAny(name, `<>:"/\|?*`) || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
			strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return fmt.Errorf("invalid Windows file name component %q", name)
		}
	}
	return checkReservedWindowsDeviceName(exe)
}

func checkReservedWindowsDeviceName(name string) error {
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "NUL", "AUX", "PRN", "CONIN$", "CONOUT$":
		return fmt.Errorf("reserved Windows device name %q", name)
	}
	for _, prefix := range []string{"COM", "LPT"} {
		suffix, ok := strings.CutPrefix(base, prefix)
		digits := []rune(suffix)
		if ok && len(digits) == 1 && strings.ContainsRune("123456789¹²³", digits[0]) {
			return fmt.Errorf("reserved Windows device name %q", name)
		}
	}
	return nil
}

// buildWindows owns the resource object only between exclusive creation and
// the return from go build. Register for signals before that interval.
func buildWindows(s spec, pkg, bin, ldflags string, env []string, buildTagsArg string) (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if strings.HasSuffix(pkg, ".go") {
		return errors.New("a Windows bundle needs a main package directory or import path; go build of individual Go files excludes .syso resources")
	}
	dir, err := windowsMainDir(ctx, pkg, env, buildTagsArg)
	if err != nil {
		return err
	}
	obj, err := windowsResourceObject(s, "amd64")
	if err != nil {
		return err
	}
	f, err := createWindowsObject(dir)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(f.Name()); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove temporary resource object: %w", removeErr))
		}
	}()
	_, writeErr := f.Write(obj)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return goBuild(ctx, pkg, bin, env, buildTagsArg, windowsLDFlags(ldflags, s)...)
}

func windowsLDFlags(base string, s spec) []string {
	extra := "-H=windowsgui"
	if s.WithoutAccessKit {
		extra += " " + accessKitDisabledLDFlag
	}
	if s.WithoutWebView2 {
		extra += " -X github.com/linuxsong/ambi/internal/platform/win32.webView2DisabledByBundle=1"
	}
	return combineLDFlags(base, extra)
}

type listedPackage struct {
	ImportPath, Name, Dir string
	DepOnly               bool
	SysoFiles             []string
}

// windowsMainDir returns the directory of the single main package that pkg
// names. The linker accepts only one object with resources, so it rejects
// any other resource object that the target build links from the package or
// its dependencies. go list in the target environment applies the same file
// name constraints as go build.
func windowsMainDir(ctx context.Context, pkg string, env []string, buildTagsArg string) (string, error) {
	args := []string{"list", "-deps"}
	args = appendBuildTagsArg(args, buildTagsArg)
	args = append(args, "-json=ImportPath,Name,Dir,DepOnly,SysoFiles", pkg)
	list := exec.CommandContext(ctx, "go", args...)
	list.Env, list.Stderr = env, os.Stderr
	out, err := list.Output()
	if err != nil {
		return "", fmt.Errorf("go list %s: %w", pkg, err)
	}
	var pkgs []listedPackage
	var roots []string
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listedPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return "", fmt.Errorf("go list %s: %w", pkg, err)
		}
		pkgs = append(pkgs, p)
		if !p.DepOnly {
			roots = append(roots, fmt.Sprintf("%s (package %s)", p.ImportPath, p.Name))
		}
	}
	root := slices.IndexFunc(pkgs, func(p listedPackage) bool { return !p.DepOnly })
	if len(roots) != 1 || pkgs[root].Name != "main" || pkgs[root].Dir == "" {
		return "", fmt.Errorf("want one main package, got %s", strings.Join(roots, ", "))
	}
	for i, p := range pkgs {
		for _, name := range p.SysoFiles {
			if i == root && name == windowsObjectName {
				continue // createWindowsObject reports the collision
			}
			path := filepath.Join(p.Dir, name)
			found, err := hasWindowsResources(path)
			if err != nil {
				return "", err
			}
			if found {
				return "", fmt.Errorf("%s in package %s already contains Windows resources, and the linker accepts only one resource object; build from a copy without it", path, p.ImportPath)
			}
		}
	}
	return pkgs[root].Dir, nil
}

// hasWindowsResources reports whether an object has a section that the Go
// linker treats as resources. The linker parses objects with debug/pe too,
// so one that does not parse cannot add resources; its error stays with go build.
func hasWindowsResources(name string) (bool, error) {
	f, err := os.Open(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	obj, err := pe.NewFile(f)
	if err != nil {
		return false, nil
	}
	for _, section := range obj.Sections {
		if section.Name == ".rsrc" || strings.HasPrefix(section.Name, ".rsrc$") {
			return true, nil
		}
	}
	return false, nil
}

func createWindowsObject(dir string) (*os.File, error) {
	name := filepath.Join(dir, windowsObjectName)
	collision := fmt.Errorf("%s already exists: another bundle may be building, or it is left over from an interrupted build; remove it only after confirming no build is using it", name)
	if _, err := os.Lstat(name); err == nil {
		return nil, collision
	}
	// Respect a read-only source tree (including the module cache) even
	// when a privileged build could override its permission bits.
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0222 == 0 {
		return nil, fmt.Errorf("main package directory %s is read-only; build from a writable checkout", dir)
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil, collision
	}
	if err != nil {
		return nil, fmt.Errorf("create temporary resource object in %s (use a writable checkout): %w", dir, err)
	}
	return f, nil
}

// windowsToolchainNotice provides fallback static runtime and MinGW/GCC
// attribution for Windows wgpu_native.dll bundles when a caller supplies an
// abbreviated THIRD_PARTY_NOTICES.md.
const windowsToolchainNotice = `wgpu_native.dll (v29.0.1.1, x86_64-pc-windows-gnu) statically links:
- Rust dependencies (pp-rs BSD-3-Clause, zerocopy BSD-2-Clause OR Apache-2.0 OR MIT,
  libloading ISC, foldhash/bytemuck/glow/raw-window-handle Zlib, unicode-ident Unicode-3.0,
  libm MIT with musl/CORE-MATH/Sun/ARM notices, codespan-reporting/glutin_wgl_sys/spirv Apache-2.0,
  hexf-parse CC0-1.0, ordered-float MIT, and wgpu-core/wgpu-hal/wgpu-types/naga/windows-* MIT OR Apache-2.0).
- Rust standard library panic/backtrace components (addr2line, gimli, memchr, object, rustc-demangle; MIT OR Apache-2.0).
- GCC libgcc/libgcc_eh runtime support (__chkstk_ms, SEH unwind; GPL-3.0-or-later WITH GCC-exception-3.1,
  https://www.gnu.org/licenses/gcc-exception-3.1.html).
- MinGW-w64 CRT/TLS startup runtime (ZPL-2.1 / public-domain; dynamically links Windows UCRT).
- winpthreads audit: wgpu_native.dll v29.0.1.1 neither imports libwinpthread-1.dll nor links winpthreads symbols.
`

// windowsAccessKitToolchainNotice provides fallback MinGW/GCC runtime
// attribution for Windows accesskit.dll bundles when a caller supplies an
// abbreviated THIRD_PARTY_NOTICES.md.
const windowsAccessKitToolchainNotice = `accesskit.dll (0.23.2, x86_64-pc-windows-gnu / MinGW) dynamically links msvcrt.dll and statically links:
- GCC libgcc/libgcc_eh runtime support (___chkstk_ms, _GCC_specific_handler, _Unwind_RaiseException;
  GPL-3.0-or-later WITH GCC-exception-3.1, https://www.gnu.org/licenses/gcc-exception-3.1.html).
- MinGW-w64 CRT/TLS startup runtime (Mingw-w64 runtime failure; ZPL-2.1 / public-domain,
  https://opensource.org/license/zpl-2-1, https://sourceforge.net/p/mingw-w64/mingw-w64/ci/master/tree/COPYING).

MinGW-w64 runtime (ZPL-2.1 — https://opensource.org/license/zpl-2-1):
Zope Public License (ZPL) Version 2.1

Copyright (c) 2009 - 2013 by the mingw-w64 project

A copyright notice accompanies this license document that identifies the
copyright holders.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions in source code must retain the accompanying copyright
   notice, this list of conditions, and the following disclaimer.
2. Redistributions in binary form must reproduce the accompanying
   copyright notice, this list of conditions, and the following disclaimer
   in the documentation and/or other materials provided with the distribution.
3. Names of the copyright holders must not be used to endorse or promote
   products derived from this software without prior written permission from
   the copyright holders.
4. The right to distribute this software or to use it for any purpose does
   not give you the right to use Servicemarks (sm) or Trademarks (tm) of the
   copyright holders. Use of them is covered by separate agreement with the
   copyright holders.
5. If any files are modified, you must cause the modified files to carry
   prominent notices stating that you changed the files and the date of any
   change.

Disclaimer: THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS ` + "``AS IS''" + ` AND ANY
EXPRESSED OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDERS BE LIABLE FOR ANY DIRECT,
INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING,
BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF
LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE
OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF
ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
`

// packageWindows publishes the zip only after all executable, DLL, license,
// third-party static/runtime notice, and optional AUMID installer entries and
// the central directory have been written.
func packageWindows(s spec, bin string) (string, error) {
	if err := checkWindowsNames(s.Exe, s.Version); err != nil {
		return "", err
	}
	if err := checkWindowsID(s.ID); err != nil {
		return "", err
	}
	zipName := s.Exe + "-" + s.Version + "-windows-amd64.zip"
	if err := validatePathComponent("Windows zip output", zipName, true); err != nil {
		return "", err
	}
	outRoot, err := os.OpenRoot(s.Out)
	if err != nil {
		return "", err
	}
	defer outRoot.Close()
	if fi, lerr := outRoot.Lstat(zipName); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing to overwrite symlink %q", filepath.Join(s.Out, zipName))
	} else if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
		return "", lerr
	}

	tmpName := ".ambi-bundle-" + randomStageSuffix() + ".zip"
	tmp, err := outRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = outRoot.Remove(tmpName)
	}
	z := zip.NewWriter(tmp)
	create := func(name string) (io.Writer, error) {
		// 1980-01-01 is the earliest valid DOS date.
		return z.CreateHeader(&zip.FileHeader{Name: s.Exe + "/" + name, Method: zip.Deflate, ModifiedDate: 1<<5 | 1})
	}
	type archiveFile struct{ name, src string }
	files := []archiveFile{{s.Exe + ".exe", bin}}
	if s.includeWGPU() {
		files = append(files, archiveFile{"wgpu_native.dll", s.WGPU})
	}
	if !s.WithoutAccessKit && s.AccessKit != "" {
		files = append(files, archiveFile{"accesskit.dll", s.AccessKit})
	}
	if s.WebView2 != "" {
		files = append(files, archiveFile{"WebView2Loader.dll", s.WebView2})
	}
	for _, file := range files {
		dst, err := create(file.name)
		if err != nil {
			cleanup()
			return "", err
		}
		src, err := os.Open(file.src)
		if err != nil {
			cleanup()
			return "", err
		}
		n, err := io.Copy(dst, src)
		src.Close()
		if err != nil {
			cleanup()
			return "", err
		}
		if n == 0 {
			cleanup()
			return "", fmt.Errorf("empty distribution file %q (%s)", file.name, file.src)
		}
	}
	type document struct {
		name string
		data []byte
	}
	documents := []document{
		{"LICENSE", s.license},
		{"THIRD-PARTY-NOTICES.txt", s.notices},
	}
	if !s.WithoutAccessKit && s.AccessKit != "" {
		versionData, ok, err := accessKitVersionBytes(s.AccessKit, s.accessKitDir, s.accessKitSrc)
		if err != nil {
			cleanup()
			return "", err
		}
		if ok {
			if strings.TrimSpace(string(versionData)) == "" {
				cleanup()
				return "", fmt.Errorf("empty AccessKit version metadata for %q", s.AccessKit)
			}
			documents = append(documents, document{"accesskit.dll.VERSION", versionData})
		}
	}
	if s.ID != "" {
		aumidScript, err := windowsAUMIDInstallerScript(s)
		if err != nil {
			cleanup()
			return "", err
		}
		documents = append(documents, document{"install-aumid.ps1", aumidScript})
	}
	for _, doc := range documents {
		dst, err := create(doc.name)
		if err != nil {
			cleanup()
			return "", err
		}
		if _, err := dst.Write(doc.data); err != nil {
			cleanup()
			return "", err
		}
	}
	if err := z.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = outRoot.Remove(tmpName)
		return "", err
	}
	if err := outRoot.Rename(tmpName, zipName); err != nil {
		_ = outRoot.Remove(tmpName)
		return "", err
	}
	return filepath.Join(s.Out, zipName), nil
}
