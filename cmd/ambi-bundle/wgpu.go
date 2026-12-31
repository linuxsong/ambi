package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

const maxBundleDepBytes = 256 * 1024 * 1024

func randomStageSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func stageVerifiedFileIntoRoot(srcPath string, dstRoot *os.Root, dstName, wantSHA256 string, wantSize int64, perm os.FileMode, component, version, target string) (string, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer in.Close()

	fi, err := in.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("stage %s %q: not a regular file", component, srcPath)
	}
	if fi.Size() > maxBundleDepBytes {
		return "", fmt.Errorf("stage %s %q: size %d exceeds max %d", component, srcPath, fi.Size(), maxBundleDepBytes)
	}
	if err := stageVerifiedReaderIntoRoot(in, dstRoot, dstName, wantSHA256, wantSize, perm, component, version, target, fmt.Sprintf("at %q", srcPath)); err != nil {
		return "", err
	}
	return filepath.Join(dstRoot.Name(), dstName), nil
}

func stageVerifiedRootMember(srcRoot *os.Root, srcName string, dstRoot *os.Root, dstName, wantSHA256 string, wantSize int64, perm os.FileMode, component, version, target string) error {
	fi, err := srcRoot.Lstat(srcName)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s for %s: refusing symlink sidecar file %q", component, version, target, srcName)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s %s for %s: sidecar %q is not a regular file", component, version, target, srcName)
	}
	if fi.Size() > maxBundleDepBytes {
		return fmt.Errorf("%s %s for %s: sidecar %q exceeds max size", component, version, target, srcName)
	}
	in, err := srcRoot.Open(srcName)
	if err != nil {
		return err
	}
	defer in.Close()
	return stageVerifiedReaderIntoRoot(in, dstRoot, dstName, wantSHA256, wantSize, perm, component, version, target, fmt.Sprintf("file %q", srcName))
}

func stageVerifiedReaderIntoRoot(in io.Reader, dstRoot *os.Root, dstName, wantSHA256 string, wantSize int64, perm os.FileMode, component, version, target, subject string) error {
	tmpName := ".tmp-" + dstName + "-" + randomStageSuffix()
	out, err := dstRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = out.Close()
		_ = dstRoot.Remove(tmpName)
	}

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, maxBundleDepBytes+1))
	if err != nil {
		cleanup()
		return fmt.Errorf("stage %s %s: %w", component, subject, err)
	}
	if n > maxBundleDepBytes {
		cleanup()
		return fmt.Errorf("stage %s %s: exceeded max size %d", component, subject, maxBundleDepBytes)
	}
	if err := out.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if err := out.Close(); err != nil {
		_ = dstRoot.Remove(tmpName)
		return err
	}
	got := fmt.Sprintf("%x", hash.Sum(nil))
	if !strings.EqualFold(got, wantSHA256) {
		_ = dstRoot.Remove(tmpName)
		return fmt.Errorf("%s %s for %s %s: SHA-256 mismatch: expected %s, got %s; run %s",
			component, version, target, subject, wantSHA256, got, nativedeps.CLIHint(target, component))
	}
	if wantSize > 0 && n != wantSize {
		_ = dstRoot.Remove(tmpName)
		return fmt.Errorf("%s %s for %s %s: size mismatch: expected %d, got %d; run %s",
			component, version, target, subject, wantSize, n, nativedeps.CLIHint(target, component))
	}
	if err := dstRoot.Rename(tmpName, dstName); err != nil {
		_ = dstRoot.Remove(tmpName)
		return err
	}
	return nil
}

var lookupPinnedPackage = nativedeps.Lookup

// stagePinnedBundleComponent snapshots and verifies the pinned primary binary
// together with all distribution license notices and version sidecar metadata
// into an isolated component staging directory inside dir, eliminating TOCTOU
// and ensuring licenses and VERSION match the pinned manifest.
func stagePinnedBundleComponent(component, target, srcPath, dir string) (stagedLib, stagedDir string, err error) {
	pkg, ok := lookupPinnedPackage(component, target)
	if !ok {
		return "", "", fmt.Errorf("no pinned %s dependency for target %s", component, target)
	}
	compDir := filepath.Join(dir, component)
	if err := os.MkdirAll(compDir, 0o755); err != nil {
		return "", "", err
	}
	compRoot, err := os.OpenRoot(compDir)
	if err != nil {
		return "", "", err
	}
	defer compRoot.Close()

	srcDir := filepath.Dir(srcPath)
	srcBase := filepath.Base(srcPath)
	srcDirRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return "", "", err
	}
	defer srcDirRoot.Close()

	for _, f := range pkg.Files {
		if f.Path == pkg.PrimaryFile {
			stagedLib, err = stageVerifiedFileIntoRoot(srcPath, compRoot, pkg.PrimaryFile, f.SHA256, f.Size, 0o755, component, pkg.Version, target)
			if err != nil {
				return "", "", err
			}
			continue
		}
		if !shouldStageBundleSidecar(component, f.Path) {
			continue
		}
		srcName := f.Path
		if component == nativedeps.ComponentAccessKit && f.Path == "VERSION" {
			srcName = srcBase + ".VERSION"
			if _, err := srcDirRoot.Lstat(srcName); errors.Is(err, os.ErrNotExist) {
				srcName = f.Path
			} else if err != nil {
				return "", "", err
			}
		}
		if err := stageVerifiedRootMember(srcDirRoot, srcName, compRoot, f.Path, f.SHA256, f.Size, 0o644, component, pkg.Version, target); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", "", fmt.Errorf("%s %s for %s missing required sidecar %q next to %q; run %s",
					component, pkg.Version, target, f.Path, srcPath, nativedeps.CLIHint(target, component))
			}
			return "", "", err
		}
	}
	return stagedLib, compDir, nil
}

func shouldStageBundleSidecar(component, relPath string) bool {
	if strings.HasPrefix(relPath, "include/") {
		return false
	}
	switch component {
	case nativedeps.ComponentWGPU:
		return relPath == "LICENSE.MIT" || relPath == "LICENSE.APACHE"
	case nativedeps.ComponentWebView2:
		return relPath == "LICENSE.txt" || relPath == "NOTICE.txt"
	case nativedeps.ComponentAccessKit:
		return relPath == "VERSION" || relPath == "LICENSE-MIT" || relPath == "LICENSE-APACHE" || relPath == "LICENSE.chromium"
	default:
		return false
	}
}

type bundleTargetSpec struct {
	nativeGPUTag string
}

var supportedBundleTargets = map[string]bundleTargetSpec{
	"darwin/arm64":  {nativeGPUTag: "ambi_metal_native"},
	"linux/amd64":   {nativeGPUTag: "ambi_vulkan_native"},
	"linux/arm64":   {nativeGPUTag: "ambi_vulkan_native"},
	"windows/amd64": {nativeGPUTag: "ambi_d3d11_native"},
}

func normalizeBundleTarget(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if !strings.Contains(s, "/") {
		s = strings.Replace(s, "-", "/", 1)
	}
	if _, ok := supportedBundleTargets[s]; !ok {
		return "", false
	}
	return s, true
}

// wgpuBundlePolicy decouples default wgpu-native library bundling from
// manifest presence and build-time backend selection tags.
type wgpuBundlePolicy uint8

const (
	wgpuUnsupported wgpuBundlePolicy = iota
	wgpuBundleByDefault
	wgpuOmitByDefault
)

const wgpuLegacyBuildTag = "ambi_wgpu_legacy"

var wgpuBundlePolicyForTarget = defaultWGPUBundlePolicy

func defaultWGPUBundlePolicy(target string) wgpuBundlePolicy {
	norm, ok := normalizeBundleTarget(target)
	if !ok {
		return wgpuUnsupported
	}
	if _, pinned := nativedeps.Lookup(nativedeps.ComponentWGPU, norm); !pinned {
		return wgpuUnsupported
	}
	switch norm {
	case "darwin/arm64":
		// Stage 0B keeps macOS bundling wgpu-native by default.
		// ADR-139 Stage 1 flips this single line to wgpuOmitByDefault
		// together with nativedeps manifest Optional: true.
		return wgpuBundleByDefault
	case "linux/amd64", "linux/arm64":
		// Stage 0B keeps Linux bundling wgpu-native by default.
		// ADR-139 Stage 3 flips this single line to wgpuOmitByDefault
		// together with nativedeps manifest Optional: true.
		return wgpuBundleByDefault
	case "windows/amd64":
		// Stage 0B keeps Windows bundling wgpu-native by default.
		// ADR-139 Stage 2 flips this single line to wgpuOmitByDefault
		// together with nativedeps manifest Optional: true.
		return wgpuBundleByDefault
	default:
		return wgpuUnsupported
	}
}

func (s spec) includeWGPU() bool {
	return s.WGPU != "" && !s.WithoutWGPU
}

func applyWGPUPolicy(s *spec) error {
	if s.WithoutWGPU && s.WGPU != "" {
		return errors.New("-without-wgpu conflicts with -wgpu")
	}
	s.buildTags = nil
	switch wgpuBundlePolicyForTarget(s.Target) {
	case wgpuBundleByDefault:
		if s.WithoutWGPU {
			s.WGPU = ""
			if targetSpec, ok := supportedBundleTargets[s.Target]; ok && targetSpec.nativeGPUTag != "" {
				s.buildTags = []string{targetSpec.nativeGPUTag}
			}
			return nil
		}
		libPath, err := wgpuSource(s.Target, s.WGPU)
		if err != nil {
			return err
		}
		s.WGPU = libPath
		return nil
	case wgpuOmitByDefault:
		if s.WGPU != "" {
			libPath, err := wgpuSource(s.Target, s.WGPU)
			if err != nil {
				return err
			}
			s.WGPU = libPath
			s.buildTags = []string{wgpuLegacyBuildTag}
			return nil
		}
		// Ignore ambient AMBI_WGPU_LIB and third_party/wgpu when wgpu is
		// omitted by default.
		return nil
	default:
		if s.WGPU != "" {
			return fmt.Errorf("-wgpu is not supported on target %s", s.Target)
		}
		s.WithoutWGPU = true
		return nil
	}
}

func wgpuSource(target, explicit string) (string, error) {
	pkg, ok := nativedeps.Lookup(nativedeps.ComponentWGPU, target)
	if !ok {
		return "", fmt.Errorf("wgpu-native is not pinned for target %s", target)
	}
	libPath := explicit
	if libPath == "" || libPath == "auto" {
		libPath = findWGPU(target, pkg.PrimaryFile)
	}
	if libPath == "" {
		return "", fmt.Errorf("%s not found: pass -wgpu, set AMBI_WGPU_LIB or run %s",
			pkg.PrimaryFile, nativedeps.CLIHint(target, nativedeps.ComponentWGPU))
	}
	if _, err := os.Stat(libPath); err != nil {
		return "", err
	}
	return libPath, nil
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

func appendBuildTagsArg(args, tags []string) []string {
	if len(tags) == 0 {
		return args
	}
	return append(args, "-tags", strings.Join(tags, ","))
}
