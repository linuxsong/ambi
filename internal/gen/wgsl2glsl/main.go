// Command wgsl2glsl extracts WGSL shader source and pipeline layouts from
// internal/gpu/pipeline.go (via Go AST) and invokes the locked offline
// naga 29.0.3 driver to emit deterministic WebGL2 GLSL ES 3.00 assets for
// internal/gpu/browser.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const (
	outJSRel = "internal/gpu/browser/js/webgl2_shaders_gen.mjs"
	outGoRel = "internal/gpu/browser/shaders_glsl300_gen.go"
)

func main() {
	rootDir := flag.String("root", ".", "repository root directory")
	checkOnly := flag.Bool("check", false, "verify generated files match disk without writing")
	withNaga := flag.Bool("naga", false, "with -check, also invoke offline naga_driver for byte-for-byte regeneration")
	flag.Parse()

	if err := runWithOptions(*rootDir, *checkOnly, *withNaga); err != nil {
		fmt.Fprintf(os.Stderr, "wgsl2glsl: %v\n", err)
		os.Exit(1)
	}
}

func run(rootDir string, checkOnly bool) error {
	return runWithOptions(rootDir, checkOnly, false)
}

func runWithOptions(rootDir string, checkOnly, withNaga bool) error {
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

	assets, err := generate(rootDir, root.FS())
	if err != nil {
		return err
	}
	if checkOnly {
		return verifyAssets(root, assets)
	}
	if err := writeRootFile(root, outJSRel, assets.jsBytes); err != nil {
		return err
	}
	return writeRootFile(root, outGoRel, assets.goBytes)
}

func verifyDigestsAndMetadata(root *os.Root) error {
	repo, err := extractFromFS(root.FS())
	if err != nil {
		return err
	}
	gotJS, err := root.ReadFile(outJSRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", outJSRel, err)
	}
	wantExport := fmt.Sprintf("export const EXPECTED_WGSL_SHA256 = %q;", repo.wgslSHA256)
	if !bytes.Contains(gotJS, []byte(wantExport)) {
		return fmt.Errorf("%s is out of date (EXPECTED_WGSL_SHA256 mismatch); run go generate ./internal/gpu/browser", outJSRel)
	}
	jsSum := sha256.Sum256(gotJS)
	wantGo, err := renderGoFile(repo.wgslSHA256, hex.EncodeToString(jsSum[:]))
	if err != nil {
		return err
	}
	gotGo, err := root.ReadFile(outGoRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", outGoRel, err)
	}
	if !bytes.Equal(gotGo, wantGo) {
		return fmt.Errorf("%s is out of date; run go generate ./internal/gpu/browser", outGoRel)
	}
	return verifyGeneratedProgramsMetadata(repo, gotJS)
}

func verifyAssets(root *os.Root, assets *generatedAssets) error {
	pairs := []struct {
		rel  string
		want []byte
	}{
		{rel: outJSRel, want: assets.jsBytes},
		{rel: outGoRel, want: assets.goBytes},
	}
	for _, pair := range pairs {
		got, err := root.ReadFile(pair.rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", pair.rel, err)
		}
		if !bytes.Equal(got, pair.want) {
			return fmt.Errorf("%s is out of date; run go generate ./internal/gpu/browser", pair.rel)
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
