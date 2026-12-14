package main

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const wpePrimarySONAME = "libWPEWebKit-2.0.so.1"

var errWPEBundlingDisabled = errors.New("-wpe runtime bundling is disabled in v0.1.0-alpha.1 (experimental; deferred until pinned sources, per-file digests, Bubblewrap sandbox, and distro package integration are completed)")

const wpeLGPLNotice = `WPE WebKit (WPEPlatform 2.54.3+) — LGPL-2.1-or-later / BSD-2-Clause

This package bundles a dynamically loaded WPE WebKit runtime under lib/ and
libexec/wpe-webkit-2.0/. The application loads libWPEWebKit-2.0.so.1 at runtime
via dlopen (and honors AMBI_WPE_LIB), allowing end users to replace or relink
the bundled WPE WebKit shared library in accordance with LGPL-2.1 section 6.

Corresponding WPE WebKit source code and build configuration (including any
WEBKIT_EXEC_PATH relocation patch applied for non-Developer builds) are
published via scripts/linux/build-wpe-runtime.sh and the project repository.
`

// validateWPEDir is gated off in v0.1.0-alpha.1. All public and bundler entry
// points reject -wpe until pinned upstream sources, per-file digests, and
// sandbox integration are completed.
func validateWPEDir(_ string) error {
	return errWPEBundlingDisabled
}

// collectLinuxWPE is gated off in v0.1.0-alpha.1.
func collectLinuxWPE(_ string, _ elf.Machine) (elfEntries, auxEntries []entry, err error) {
	return nil, nil, errWPEBundlingDisabled
}

// validateWPEDirLayout verifies that dir has the expected WPE runtime layout.
// Retained for internal layout validation tests while -wpe bundling is gated.
func validateWPEDirLayout(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("-wpe %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("-wpe %s: expected a directory containing lib/ and libexec/wpe-webkit-2.0/", dir)
	}
	required := []string{
		filepath.Join("lib", wpePrimarySONAME),
		filepath.Join("libexec", "wpe-webkit-2.0", "WPEWebProcess"),
		filepath.Join("libexec", "wpe-webkit-2.0", "WPENetworkProcess"),
	}
	for _, rel := range required {
		fi, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			return fmt.Errorf("-wpe %s: missing %s (%w)", dir, rel, err)
		}
		if fi.IsDir() {
			return fmt.Errorf("-wpe %s: %s must be a file, not a directory", dir, rel)
		}
	}
	return nil
}

// collectLinuxWPETree walks a staged WPE runtime directory (lib/ and
// libexec/wpe-webkit-2.0/) and splits entries into ELF binaries/libraries and
// non-ELF entries (symlinks and data files).
func collectLinuxWPETree(dir string, machine elf.Machine) (elfEntries, auxEntries []entry, err error) {
	if err := validateWPEDirLayout(dir); err != nil {
		return nil, nil, err
	}
	walkSubtree := func(relRoot string, execMode bool) error {
		cur := dir
		for _, part := range strings.Split(relRoot, "/") {
			cur = filepath.Join(cur, part)
			fi, lerr := os.Lstat(cur)
			if lerr != nil {
				return lerr
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("-wpe %s: directory symlink is not allowed", part)
			}
			if !fi.IsDir() {
				return fmt.Errorf("-wpe %s: expected directory", part)
			}
		}
		absRoot := filepath.Join(dir, filepath.FromSlash(relRoot))
		return filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			name := path.Clean(filepath.ToSlash(rel))
			if strings.HasPrefix(name, "..") {
				return fmt.Errorf("-wpe: invalid path %q", rel)
			}
			switch name {
			case "lib/libwgpu_native.so", "lib/libaccesskit.so", "lib/libaccesskit.so.VERSION":
				return fmt.Errorf("-wpe %s: conflicts with core runtime library", name)
			}
			typ := d.Type()
			if typ&os.ModeSymlink != 0 {
				target, err := os.Readlink(p)
				if err != nil {
					return err
				}
				slashTarget := filepath.ToSlash(target)
				if filepath.IsAbs(target) || strings.HasPrefix(slashTarget, "/") || target == "" {
					return fmt.Errorf("-wpe %s: absolute symlink target %q is not relocatable", name, target)
				}
				resolved := path.Clean(path.Join(path.Dir(name), slashTarget))
				if resolved == ".." || strings.HasPrefix(resolved, "../") {
					return fmt.Errorf("-wpe %s: symlink target %q escapes package root", name, target)
				}
				auxEntries = append(auxEntries, entry{Name: name, Mode: 0o777, Link: slashTarget})
				return nil
			}
			if !typ.IsRegular() {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			mode := int64(0o644)
			if execMode {
				mode = 0o755
			} else if fi, statErr := d.Info(); statErr == nil && fi.Mode()&0o111 != 0 {
				mode = 0o755
			}
			if bytes.HasPrefix(data, []byte{0x7f, 'E', 'L', 'F'}) {
				ef, err := elf.NewFile(bytes.NewReader(data))
				if err != nil {
					return fmt.Errorf("-wpe %s: %w", name, err)
				}
				if ef.Machine != machine {
					return fmt.Errorf("-wpe %s: ELF machine %s, want %s", name, ef.Machine, machine)
				}
				elfEntries = append(elfEntries, entry{Name: name, Mode: mode, Data: data})
				return nil
			}
			auxEntries = append(auxEntries, entry{Name: name, Mode: mode, Data: data})
			return nil
		})
	}
	if err := walkSubtree("lib", false); err != nil {
		return nil, nil, err
	}
	if err := walkSubtree("libexec/wpe-webkit-2.0", true); err != nil {
		return nil, nil, err
	}
	if len(elfEntries) == 0 {
		return nil, nil, errors.New("-wpe: no ELF libraries or helpers found")
	}
	return elfEntries, auxEntries, nil
}

func appendWPENotices(out *bytes.Buffer, dir string) error {
	out.WriteString(wpeLGPLNotice)
	out.WriteString("\n")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range []string{"COPYING.LIB", "LICENSE", "LICENSE.LGPL", "NOTICE", "PATCHES.md"} {
		fi, lerr := root.Lstat(name)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return fmt.Errorf("read WPE distribution notice %s: %w", name, lerr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("WPE distribution notice %s: symbolic links are not allowed", name)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read WPE distribution notice %s: %w", name, err)
		}
		fmt.Fprintf(out, "WPE WebKit — %s\n\n", name)
		out.Write(bytes.TrimSpace(data))
		out.WriteString("\n\n")
	}
	return nil
}
