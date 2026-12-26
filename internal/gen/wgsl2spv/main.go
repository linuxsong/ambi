// Command wgsl2spv extracts WGSL shader source and resource bindings from
// internal/gpu/pipeline.go (via Go AST) and invokes the locked offline
// naga 29.0.3 driver to emit deterministic single-entry SPIR-V assets for
// internal/gpu/vulkannative (and shared byte-for-byte with ADR-133 D3D11).
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const (
	outDigestRel = "internal/gpu/vulkannative/shader_digest_gen.go"
	outSPVRel    = "internal/gpu/vulkannative/shaders_spv_linux_gen.go"
)

func main() {
	rootDir := flag.String("root", ".", "repository root directory")
	checkOnly := flag.Bool("check", false, "verify generated files match disk without writing")
	withSpirvVal := flag.Bool("spirv-val", false, "with -check, validate disk SPIR-V modules with spirv-val --target-env vulkan1.2 (zero Rust)")
	withNaga := flag.Bool("naga", false, "with -check, also invoke offline naga_driver and spirv-val for byte-for-byte regeneration")
	flag.Parse()

	if err := runWithOptions(*rootDir, *checkOnly, *withSpirvVal, *withNaga, defaultToolRunner()); err != nil {
		fmt.Fprintf(os.Stderr, "wgsl2spv: %v\n", err)
		os.Exit(1)
	}
}

func runWithOptions(rootDir string, checkOnly, withSpirvVal, withNaga bool, runner toolRunner) error {
	if !checkOnly && (withSpirvVal || withNaga) {
		return errors.New("-spirv-val and -naga require -check")
	}
	ctx := context.Background()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open root %s: %w", rootDir, err)
	}
	defer func() { _ = root.Close() }()

	if checkOnly {
		modules, err := verifyDigestsAndMetadata(root)
		if err != nil {
			return err
		}
		if withSpirvVal {
			for _, m := range modules {
				if err := runner.runSpirvVal(ctx, m); err != nil {
					return err
				}
			}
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
	if err := writeRootFile(root, outDigestRel, assets.digestBytes); err != nil {
		return err
	}
	return writeRootFile(root, outSPVRel, assets.spvBytes)
}

func verifyDigestsAndMetadata(root *os.Root) ([]spvModule, error) {
	repo, err := extractFromFS(root.FS())
	if err != nil {
		return nil, err
	}
	gotDigest, err := root.ReadFile(outDigestRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", outDigestRel, err)
	}
	diskWGSL, diskSPIRV, err := parseGeneratedDigestFile(gotDigest)
	if err != nil {
		return nil, err
	}
	if diskWGSL != repo.wgslSHA256 {
		return nil, fmt.Errorf("%s ExpectedWGSLSHA256=%s != extracted %s; run go generate ./internal/gpu/vulkannative",
			outDigestRel, diskWGSL, repo.wgslSHA256)
	}

	gotSPV, err := root.ReadFile(outSPVRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", outSPVRel, err)
	}
	rawModules, err := parseGeneratedSPVFile(gotSPV)
	if err != nil {
		return nil, err
	}
	modules, err := validateModuleSet(repo.entries, rawModules)
	if err != nil {
		return nil, err
	}
	computedSPIRV := canonicalSPIRVSHA256(modules)
	if diskSPIRV != computedSPIRV {
		return nil, fmt.Errorf("%s ExpectedSPIRVSHA256=%s != recomputed %s; run go generate ./internal/gpu/vulkannative",
			outDigestRel, diskSPIRV, computedSPIRV)
	}

	wantDigest, err := renderDigestGoFile(repo.wgslSHA256, computedSPIRV)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(gotDigest, wantDigest) {
		return nil, fmt.Errorf("%s is out of date; run go generate ./internal/gpu/vulkannative", outDigestRel)
	}
	wantSPV, err := renderSPVGoFile(modules)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(gotSPV, wantSPV) {
		return nil, fmt.Errorf("%s is out of date; run go generate ./internal/gpu/vulkannative", outSPVRel)
	}
	return modules, nil
}

func verifyAssets(root *os.Root, assets *generatedAssets) error {
	pairs := []struct {
		rel  string
		want []byte
	}{
		{rel: outDigestRel, want: assets.digestBytes},
		{rel: outSPVRel, want: assets.spvBytes},
	}
	for _, pair := range pairs {
		got, err := root.ReadFile(pair.rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", pair.rel, err)
		}
		if !bytes.Equal(got, pair.want) {
			return fmt.Errorf("%s is out of date; run go generate ./internal/gpu/vulkannative", pair.rel)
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
