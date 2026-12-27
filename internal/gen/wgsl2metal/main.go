// Command wgsl2metal extracts WGSL shader source, entry points, and resource
// bindings from internal/gpu/pipeline.go (via Go AST) and invokes the locked
// offline naga 29.0.3 driver to emit deterministic MSL 2.3 assets for
// internal/gpu/metalnative.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const (
	outMSLRel    = "internal/gpu/metalnative/shader_ambi.metal"
	outDigestRel = "internal/gpu/metalnative/shader_digest.go"
)

func main() {
	rootDir := flag.String("root", ".", "repository root directory")
	checkOnly := flag.Bool("check", false, "verify generated files match disk without writing")
	withNaga := flag.Bool("naga", false, "with -check, also invoke offline naga_driver for byte-for-byte regeneration")
	flag.Parse()

	if err := runWithOptions(*rootDir, *checkOnly, *withNaga, defaultToolRunner()); err != nil {
		fmt.Fprintf(os.Stderr, "wgsl2metal: %v\n", err)
		os.Exit(1)
	}
}

func runWithOptions(rootDir string, checkOnly, withNaga bool, runner toolRunner) error {
	if !checkOnly && withNaga {
		return errors.New("-naga requires -check")
	}
	ctx := context.Background()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open root %s: %w", rootDir, err)
	}
	defer func() { _ = root.Close() }()

	if checkOnly {
		if err := verifyDigestsAndMetadata(root); err != nil {
			return err
		}
		if !withNaga {
			return nil
		}
	}

	assets, err := generateWithRunner(ctx, rootDir, root.FS(), runner)
	if err != nil {
		return err
	}
	if checkOnly {
		return verifyAssets(root, assets)
	}
	if err := writeRootFile(root, outMSLRel, assets.mslBytes); err != nil {
		return err
	}
	return writeRootFile(root, outDigestRel, assets.digestBytes)
}

func verifyDigestsAndMetadata(root *os.Root) error {
	repo, err := extractFromFS(root.FS())
	if err != nil {
		return err
	}
	gotDigest, err := root.ReadFile(outDigestRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", outDigestRel, err)
	}
	diskWGSL, diskMSL, err := parseGeneratedDigestFile(gotDigest)
	if err != nil {
		return err
	}
	if diskWGSL != repo.wgslSHA256 {
		return fmt.Errorf("%s ExpectedWGSLSHA256=%s != extracted %s; run go generate ./internal/gpu/metalnative",
			outDigestRel, diskWGSL, repo.wgslSHA256)
	}

	gotMSL, err := root.ReadFile(outMSLRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", outMSLRel, err)
	}
	if bytes.IndexByte(gotMSL, '\r') >= 0 {
		return fmt.Errorf("%s contains CRLF line endings; expected LF", outMSLRel)
	}
	sum := sha256.Sum256(gotMSL)
	computedMSL := hex.EncodeToString(sum[:])
	if diskMSL != computedMSL {
		return fmt.Errorf("%s ExpectedMSLSHA256=%s != recomputed %s; run go generate ./internal/gpu/metalnative",
			outDigestRel, diskMSL, computedMSL)
	}

	if err := validateMSLStructure(repo, gotMSL, metalBindingTable); err != nil {
		return fmt.Errorf("%s validation failed: %w", outMSLRel, err)
	}

	wantDigest, err := renderDigestGoFile(repo.wgslSHA256, computedMSL)
	if err != nil {
		return err
	}
	if !bytes.Equal(gotDigest, wantDigest) {
		return fmt.Errorf("%s is out of date; run go generate ./internal/gpu/metalnative", outDigestRel)
	}
	return nil
}

func verifyAssets(root *os.Root, assets *generatedAssets) error {
	pairs := []struct {
		rel  string
		want []byte
	}{
		{rel: outMSLRel, want: assets.mslBytes},
		{rel: outDigestRel, want: assets.digestBytes},
	}
	for _, pair := range pairs {
		got, err := root.ReadFile(pair.rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", pair.rel, err)
		}
		if !bytes.Equal(got, pair.want) {
			return fmt.Errorf("%s is out of date; run go generate ./internal/gpu/metalnative", pair.rel)
		}
	}
	return nil
}

func writeRootFile(root *os.Root, rel string, data []byte) error {
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", rel, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", rel, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", rel, err)
	}
	return nil
}

func manifestAbsPath(rootDir string) string {
	return filepath.Join(rootDir, nagaManifestRel)
}
