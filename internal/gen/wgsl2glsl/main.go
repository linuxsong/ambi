package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
)

const (
	outJSRel = "internal/gpu/browser/js/webgl2_shaders_gen.mjs"
	outGoRel = "internal/gpu/browser/shaders_glsl300_gen.go"
)

func main() {
	rootDir := flag.String("root", ".", "repository root directory")
	checkOnly := flag.Bool("check", false, "verify generated files match disk without writing")
	flag.Parse()

	if err := run(*rootDir, *checkOnly); err != nil {
		fmt.Fprintf(os.Stderr, "wgsl2glsl: %v\n", err)
		os.Exit(1)
	}
}

func run(rootDir string, checkOnly bool) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open root %s: %w", rootDir, err)
	}
	defer func() { _ = root.Close() }()

	assets, err := generate(root.FS())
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
