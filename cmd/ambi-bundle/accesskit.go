package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

// accessKitBundlePolicy decouples default library bundling from build-time
// hard disabling so a target can omit AccessKit by default without injecting
// accesskit.disabledByBundle=1.
type accessKitBundlePolicy uint8

const (
	accessKitUnsupported accessKitBundlePolicy = iota
	accessKitBundleByDefault
	accessKitOmitAndDisableByDefault
	accessKitOmitAllowFallbackByDefault
)

var accessKitBundlePolicyForTarget = defaultAccessKitBundlePolicy

func defaultAccessKitBundlePolicy(target string) accessKitBundlePolicy {
	pkg, ok := nativedeps.Lookup(nativedeps.ComponentAccessKit, target)
	if !ok {
		return accessKitUnsupported
	}
	switch pkg.Target {
	case "darwin/arm64":
		return accessKitOmitAndDisableByDefault
	case "linux/amd64", "linux/arm64":
		// Stage 2B-1 keeps Linux bundling AccessKit by default.
		// ADR-135 Stage 2B-2 flips this single line to accessKitOmitAllowFallbackByDefault
		// together with nativedeps manifest Optional: true.
		return accessKitBundleByDefault
	case "windows/amd64":
		// Stage 4B-1 keeps Windows bundling AccessKit by default.
		// Stage 4B-2 flips this single line to accessKitOmitAllowFallbackByDefault
		// together with nativedeps manifest Optional: true.
		return accessKitBundleByDefault
	default:
		return accessKitUnsupported
	}
}

func applyAccessKitPolicy(s *spec) error {
	if s.WithoutAccessKit && s.AccessKit != "" {
		return errors.New("-without-accesskit conflicts with -accesskit")
	}
	switch accessKitBundlePolicyForTarget(s.Target) {
	case accessKitBundleByDefault:
		if s.WithoutAccessKit {
			return nil
		}
		libPath, err := accessKitSource(s.Target, s.AccessKit)
		if err != nil {
			return err
		}
		s.AccessKit = libPath
		return nil
	case accessKitOmitAndDisableByDefault:
		if s.AccessKit != "" {
			libPath, err := accessKitSource(s.Target, s.AccessKit)
			if err != nil {
				return err
			}
			s.AccessKit = libPath
			return nil
		}
		s.WithoutAccessKit = true
		return nil
	case accessKitOmitAllowFallbackByDefault:
		if s.AccessKit != "" {
			libPath, err := accessKitSource(s.Target, s.AccessKit)
			if err != nil {
				return err
			}
			s.AccessKit = libPath
			return nil
		}
		// Leave s.AccessKit empty and s.WithoutAccessKit false so archives and
		// notices omit AccessKit, ambient AMBI_ACCESSKIT_LIB / third_party are
		// ignored, and disabledByBundle=1 is NOT injected unless explicitly
		// requested via -without-accesskit.
		return nil
	default:
		if s.AccessKit != "" {
			return fmt.Errorf("-accesskit is not supported on target %s", s.Target)
		}
		s.WithoutAccessKit = true
		return nil
	}
}

func validateAccessKitEnvPath(target, libPath string) error {
	goos, _, _ := strings.Cut(target, "/")
	base := strings.ToLower(path.Base(strings.ReplaceAll(libPath, "\\", "/")))
	switch goos {
	case "darwin":
		if !strings.HasSuffix(base, ".dylib") {
			return fmt.Errorf("AMBI_ACCESSKIT_LIB %q does not match target %s: expected a .dylib library", libPath, target)
		}
	case "windows":
		if !strings.HasSuffix(base, ".dll") {
			return fmt.Errorf("AMBI_ACCESSKIT_LIB %q does not match target %s: expected a .dll library", libPath, target)
		}
	case "linux":
		hasSo := strings.HasSuffix(base, ".so") || strings.Contains(base, ".so.")
		if !hasSo || strings.HasSuffix(base, ".dylib") || strings.HasSuffix(base, ".dll") {
			return fmt.Errorf("AMBI_ACCESSKIT_LIB %q does not match target %s: expected a .so library", libPath, target)
		}
	}
	return nil
}

func accessKitSource(target, explicitPath string) (string, error) {
	pkg, ok := nativedeps.Lookup(nativedeps.ComponentAccessKit, target)
	if !ok {
		return "", fmt.Errorf("AccessKit is not pinned for target %s", target)
	}
	libPath := explicitPath
	if libPath == "" {
		if envPath := os.Getenv("AMBI_ACCESSKIT_LIB"); envPath != "" {
			if err := validateAccessKitEnvPath(target, envPath); err != nil {
				return "", err
			}
			libPath = envPath
		}
	}
	if libPath == "" {
		if cwd, err := os.Getwd(); err == nil {
			libPath = nativedeps.FindInstalled(cwd, nativedeps.ComponentAccessKit, target, pkg.PrimaryFile)
		}
	}
	if libPath == "" {
		return "", fmt.Errorf("AccessKit library not found for %s: run %s, pass -accesskit <path>, or explicitly pass -without-accesskit",
			target, nativedeps.CLIHint(target, nativedeps.ComponentAccessKit))
	}
	if _, err := os.Stat(libPath); os.IsNotExist(err) {
		return "", fmt.Errorf("AccessKit library not found (path %q): run %s, pass -accesskit <path>, or explicitly pass -without-accesskit",
			libPath, nativedeps.CLIHint(target, nativedeps.ComponentAccessKit))
	} else if err != nil {
		return "", err
	}
	return libPath, nil
}

func accessKitVersionBytes(srcPath, sourceDir string, extraCandidates ...string) ([]byte, bool, error) {
	if sourceDir == "" {
		sourceDir = filepath.Dir(srcPath)
	}
	readNoSymlink := func(filePath string) ([]byte, bool, error) {
		root, err := os.OpenRoot(filepath.Dir(filePath))
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		defer root.Close()
		name := filepath.Base(filePath)
		fi, lerr := root.Lstat(name)
		if errors.Is(lerr, os.ErrNotExist) {
			return nil, false, nil
		}
		if lerr != nil {
			return nil, false, lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, false, fmt.Errorf("refusing symlink AccessKit version file %q", filePath)
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return nil, false, err
		}
		return data, true, nil
	}
	candidates := make([]string, 0, len(extraCandidates)+2)
	for _, p := range extraCandidates {
		if p != "" {
			candidates = append(candidates, p+".VERSION")
		}
	}
	candidates = append(candidates, srcPath+".VERSION", filepath.Join(sourceDir, "VERSION"))
	for _, candidate := range candidates {
		data, ok, err := readNoSymlink(candidate)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return data, true, nil
		}
	}
	return nil, false, nil
}

func bundleAccessKit(contents, src, sourceDir string, extraCandidates ...string) (string, error) {
	if sourceDir == "" {
		sourceDir = filepath.Dir(src)
	}
	dst := filepath.Join(contents, "Frameworks", "libaccesskit.dylib")
	if err := copyFile(dst, src, 0o755); err != nil {
		return "", err
	}
	resources := filepath.Join(contents, "Resources", "AccessKit")
	if versionData, ok, err := accessKitVersionBytes(src, sourceDir, extraCandidates...); err != nil {
		return "", err
	} else if ok {
		if err := os.MkdirAll(resources, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(resources, "VERSION"), versionData, 0o644); err != nil {
			return "", err
		}
	}
	srcRoot, err := os.OpenRoot(sourceDir)
	if err != nil {
		return "", err
	}
	defer srcRoot.Close()
	for _, license := range []string{"LICENSE-MIT", "LICENSE-APACHE", "LICENSE.chromium"} {
		fi, lerr := srcRoot.Lstat(license)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return "", lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing symlink AccessKit license file %q", filepath.Join(sourceDir, license))
		}
		data, err := srcRoot.ReadFile(license)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(resources, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(resources, license), data, 0o644); err != nil {
			return "", err
		}
	}
	return dst, nil
}
