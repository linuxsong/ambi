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

// stagePinnedDependency copies src into dir, verifies its SHA-256 digest and
// pinned size against internal/nativedeps, and returns the private staged copy
// path. Packaging only reads the staged copy so reinstalling libraries
// concurrently cannot mutate the final bundle.
func stagePinnedDependency(component, target, srcPath, dir string) (string, error) {
	pkg, ok := lookupPinnedPackage(component, target)
	if !ok {
		return "", fmt.Errorf("no pinned %s dependency for target %s", component, target)
	}
	var primarySize int64
	for _, f := range pkg.Files {
		if f.Path == pkg.PrimaryFile {
			primarySize = f.Size
			break
		}
	}
	dstRoot, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer dstRoot.Close()
	return stageVerifiedFileIntoRoot(srcPath, dstRoot, component+"-"+randomStageSuffix(), pkg.PrimarySHA256, primarySize, 0o755, component, pkg.Version, target)
}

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
