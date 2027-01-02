package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
)

const ambiModule = "github.com/linuxsong/ambi"

// collectNotices uses build metadata for the linked modules and Go's
// target-specific package list for their module, replacement, or vendor roots.
func collectNotices(s *spec, bin, pkg string, env []string, buildTagsArg string) error {
	metadata, err := exec.Command("go", "version", "-m", "-json", bin).Output()
	if err != nil {
		return fmt.Errorf("go version -m %s: %w", bin, err)
	}
	var build debug.BuildInfo
	if err := json.Unmarshal(metadata, &build); err != nil {
		return fmt.Errorf("read Go build metadata for %s: %w", bin, err)
	}
	roots, err := moduleRoots(pkg, env, buildTagsArg)
	if err != nil {
		return err
	}
	ambi, ok := roots[ambiModule]
	if !ok {
		return fmt.Errorf("cannot locate the linked ambi module in %s", pkg)
	}
	ambiRoot, err := os.OpenRoot(ambi)
	if err != nil {
		return fmt.Errorf("open ambi module %q: %w", ambi, err)
	}
	defer ambiRoot.Close()

	s.license, err = ambiRoot.ReadFile("LICENSE")
	if err != nil {
		return fmt.Errorf("read ambi license: %w", err)
	}
	source, err := readAmbiNotices(ambiRoot, build.Deps)
	if err != nil {
		return fmt.Errorf("read ambi third-party notices: %w", err)
	}
	includeWGPU := s.includeWGPU()
	includeAccessKit := s.AccessKit != "" && !s.WithoutAccessKit
	base := productionNotices(source)
	if !includeWGPU {
		base = omitNoticeSection(base, "wgpu-native")
	}
	if !includeAccessKit {
		base = omitNoticeSection(base, "AccessKit")
	} else if !strings.HasPrefix(s.Target, "windows/") {
		base = omitNoticeSubsection(base, "AccessKit", "Windows MinGW Runtime Toolchain")
	}
	var notices bytes.Buffer
	if trimmed := bytes.TrimSpace(base); len(trimmed) > 0 {
		notices.Write(trimmed)
		notices.WriteString("\n\n")
	}
	for _, module := range build.Deps {
		if module.Path == ambiModule {
			continue // The ambi license has its own file.
		}
		root, ok := roots[module.Path]
		if !ok {
			return fmt.Errorf("cannot locate linked Go module %s %s", module.Path, module.Version)
		}
		label := strings.TrimSpace(module.Path + " " + module.Version)
		if module.Replace != nil {
			label += " => " + strings.TrimSpace(module.Replace.Path+" "+module.Replace.Version)
		}
		files, err := os.ReadDir(root)
		if err != nil {
			return fmt.Errorf("read Go module %s: %w", label, err)
		}
		found := false
		for _, file := range files {
			if file.IsDir() {
				continue
			}
			name := strings.ToUpper(file.Name())
			base, _, _ := strings.Cut(name, ".")
			base, _, _ = strings.Cut(base, "-")
			switch base {
			case "LICENSE", "LICENCE", "COPYING", "UNLICENSE":
				found = true
			case "NOTICE", "COPYRIGHT", "PATENTS":
			default:
				continue
			}
			if err := appendNotice(&notices, label, root, file.Name()); err != nil {
				return err
			}
		}
		if !found {
			return fmt.Errorf("linked Go module %s has no license file in %q", label, root)
		}
	}
	if includeWGPU {
		wgpuNoticeDir := noticeSourceDir(s.wgpuDir, s.WGPU)
		if err := appendNotice(&notices, "wgpu-native", wgpuNoticeDir, "LICENSE.MIT", "LICENSE.APACHE"); err != nil {
			return err
		}
	}
	if s.Target == "windows/amd64" {
		if includeWGPU && !hasWindowsToolchainNotice(base, "wgpu_native.dll") {
			notices.WriteString(windowsToolchainNotice)
			notices.WriteString("\n")
		}
		if s.WebView2 != "" {
			webView2NoticeDir := noticeSourceDir(s.webView2Dir, s.WebView2)
			if err := appendNotice(&notices, "Microsoft.Web.WebView2", webView2NoticeDir, "LICENSE.txt", "NOTICE.txt"); err != nil {
				return err
			}
		}
	}
	if includeAccessKit {
		accessKitNoticeDir := noticeSourceDir(s.accessKitDir, s.AccessKit)
		if err := appendNotice(&notices, "AccessKit", accessKitNoticeDir, "LICENSE-MIT", "LICENSE-APACHE", "LICENSE.chromium"); err != nil {
			return err
		}
		if s.Target == "windows/amd64" && !hasWindowsToolchainNotice(base, "accesskit.dll") {
			notices.WriteString(windowsAccessKitToolchainNotice)
			notices.WriteString("\n")
		}
	}
	if s.WPE != "" {
		return errWPEBundlingDisabled
	}
	s.notices = notices.Bytes()
	return nil
}

func hasWindowsToolchainNotice(notices []byte, libName string) bool {
	// Scope checks to individual "## " sections so a notice from another
	// bundled DLL or an abbreviated attribution without full ZPL-2.1 terms
	// and copyright cannot mask a missing notice for libName.
	notices = bytes.ReplaceAll(notices, []byte("\r\n"), []byte("\n"))
	if bytes.HasPrefix(notices, []byte("## ")) {
		notices = notices[len("## "):]
	}
	for section := range bytes.SplitSeq(notices, []byte("\n## ")) {
		if bytes.Contains(section, []byte(libName)) &&
			bytes.Contains(section, []byte("GCC-exception-3.1")) &&
			bytes.Contains(section, []byte("Zope Public License (ZPL) Version 2.1")) &&
			bytes.Contains(section, []byte("Copyright (c) 2009 - 2013 by the mingw-w64 project")) &&
			bytes.Contains(section, []byte("Disclaimer:")) {
			return true
		}
	}
	return false
}

func noticeSourceDir(preferred, filePath string) string {
	if preferred != "" {
		return preferred
	}
	return filepath.Dir(filePath)
}

func readAmbiNotices(root *os.Root, modules []*debug.Module) ([]byte, error) {
	const name = "THIRD_PARTY_NOTICES.md"
	data, err := root.ReadFile(name)
	if !errors.Is(err, os.ErrNotExist) {
		return data, err
	}
	// Go's vendor tree copies LICENSE but omits THIRD_PARTY_NOTICES.md.
	// Retrieve the notice from the exact version recorded in the binary.
	for _, m := range modules {
		if m.Path != ambiModule {
			continue
		}
		if m.Replace != nil {
			m = m.Replace
		}
		if m.Version == "" {
			break
		}
		cmd := exec.Command("go", "mod", "download", "-json", m.Path+"@"+m.Version)
		cmd.Stderr = os.Stderr
		out, downloadErr := cmd.Output()
		if downloadErr != nil {
			return nil, fmt.Errorf("go mod download %s@%s: %w", m.Path, m.Version, downloadErr)
		}
		var module struct{ Dir string }
		if err := json.Unmarshal(out, &module); err != nil {
			return nil, err
		}
		modRoot, openErr := os.OpenRoot(module.Dir)
		if openErr != nil {
			return nil, openErr
		}
		data, readErr := modRoot.ReadFile(name)
		_ = modRoot.Close()
		return data, readErr
	}
	return nil, err
}

func productionNotices(source []byte) []byte {
	source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	if production, _, ok := bytes.Cut(source, []byte("\n## Test-only material\n")); ok {
		return production
	}
	// Earlier ambi versions kept standalone entries for the test data.
	sections := bytes.Split(source, []byte("\n## "))
	kept := sections[:1]
	for _, section := range sections[1:] {
		title, _, _ := bytes.Cut(section, []byte("\n"))
		if !bytes.HasSuffix(title, []byte("(test fonts)")) && !bytes.HasSuffix(title, []byte("(test data)")) {
			kept = append(kept, section)
		}
	}
	return bytes.Join(kept, []byte("\n## "))
}

func filterNoticeBlocks(source, marker []byte, fn func(block []byte) ([]byte, bool)) []byte {
	source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	leading := bytes.HasPrefix(source, marker)
	if leading {
		source = append([]byte("\n"), source...)
	}
	sep := make([]byte, 1+len(marker))
	sep[0] = '\n'
	copy(sep[1:], marker)
	blocks := bytes.Split(source, sep)
	kept := make([][]byte, 0, len(blocks))
	kept = append(kept, blocks[0])
	for _, block := range blocks[1:] {
		if updated, keep := fn(block); keep {
			kept = append(kept, updated)
		}
	}
	out := bytes.Join(kept, sep)
	if leading {
		out = bytes.TrimPrefix(out, []byte("\n"))
	}
	return out
}

func matchNoticeHeadingOrAnnotated(title, want []byte) bool {
	rest, ok := bytes.CutPrefix(title, want)
	if !ok {
		return false
	}
	return len(rest) == 0 || bytes.HasPrefix(rest, []byte(" ("))
}

func omitNoticeSection(source []byte, heading string) []byte {
	want := []byte(heading)
	return filterNoticeBlocks(source, []byte("## "), func(section []byte) ([]byte, bool) {
		title, _, _ := bytes.Cut(section, []byte("\n"))
		if bytes.Equal(bytes.TrimSpace(title), want) {
			return nil, false
		}
		return section, true
	})
}

func omitNoticeSubsection(source []byte, sectionHeading, subsectionPrefix string) []byte {
	wantSection := []byte(sectionHeading)
	wantSub := []byte(subsectionPrefix)
	return filterNoticeBlocks(source, []byte("## "), func(section []byte) ([]byte, bool) {
		title, _, _ := bytes.Cut(section, []byte("\n"))
		if !bytes.Equal(bytes.TrimSpace(title), wantSection) {
			return section, true
		}
		filtered := filterNoticeBlocks(section, []byte("### "), func(sub []byte) ([]byte, bool) {
			subTitle, _, _ := bytes.Cut(sub, []byte("\n"))
			if matchNoticeHeadingOrAnnotated(bytes.TrimSpace(subTitle), wantSub) {
				return nil, false
			}
			return sub, true
		})
		return filtered, true
	})
}

func moduleRoots(pkg string, env []string, buildTagsArg string) (map[string]string, error) {
	args := []string{"list", "-deps"}
	args = appendBuildTagsArg(args, buildTagsArg)
	args = append(args, "-json=ImportPath,Dir,Module", pkg)
	cmd := exec.CommandContext(context.Background(), "go", args...)
	cmd.Env, cmd.Stderr = env, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w", pkg, err)
	}
	roots := make(map[string]string)
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p struct {
			ImportPath, Dir string
			Module          *struct{ Path, Dir string }
		}
		if err := dec.Decode(&p); err == io.EOF {
			return roots, nil
		} else if err != nil {
			return nil, fmt.Errorf("read Go package list for %s: %w", pkg, err)
		}
		if p.Module == nil || roots[p.Module.Path] != "" {
			continue
		}
		root := p.Module.Dir
		if root == "" {
			// Vendored packages report their own directories but not the
			// module directory. Remove the package suffix, if any.
			suffix := strings.TrimPrefix(p.ImportPath, p.Module.Path)
			root = strings.TrimSuffix(p.Dir, filepath.FromSlash(suffix))
		}
		roots[p.Module.Path] = root
	}
}

func appendNotice(out *bytes.Buffer, label, dir string, names ...string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("read %s distribution notice: %w", label, err)
	}
	defer root.Close()
	for _, name := range names {
		fi, lerr := root.Lstat(name)
		if lerr != nil {
			return fmt.Errorf("read %s distribution notice: %w", label, lerr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("read %s distribution notice %q: symbolic links are not allowed", label, name)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read %s distribution notice: %w", label, err)
		}
		fmt.Fprintf(out, "%s — %s\n\n", label, name)
		out.Write(data)
		out.WriteString("\n\n")
	}
	return nil
}
