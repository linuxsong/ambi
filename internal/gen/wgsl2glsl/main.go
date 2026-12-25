// Command wgsl2glsl is an offline, deterministic Go-AST-driven transpiler
// targeting the controlled WGSL subset used by internal/gpu/pipeline.go and
// generating WebGL2 GLSL ES 3.00 assets for internal/gpu/browser.
//
// Controlled WGSL subset contract (fail-closed outside these rules):
//   - Symbols: first-class single-binding resolution forbids nested lexical
//     shadowing, duplicate same-block declarations, duplicate parameters,
//     calling stage entry points, direct/indirect recursion, shadowing the
//     18 supported WGSL built-ins or keywords, and user identifiers starting
//     with '_', "gl_", "w_", "u_", "a_loc", "_v_loc", or "_ambi_", ending
//     with '_', or containing "__". Sibling/non-overlapping local blocks may
//     reuse names. GLSL-only reserved identifiers (in, half, step, distance)
//     are mapped safely to w_*.
//   - Types & literals: pure bottom-up inference without hint propagation.
//     Only single-leaf literals (or unary -literal) may be concretized by an
//     immediate typed context; implicit integer-to-f32 concretization and
//     binary operations on two abstract integers are rejected. Module consts
//     require an explicit concrete scalar type and a single literal initializer.
//     Integer literals and consts are checked to 32-bit bounds; float literals
//     must fit in finite IEEE-754 float32 range. Unary '-' rejects u32. Arrays
//     must be non-nested with length 1..256. Signed i32 '/' and '%' require a
//     positive compile-time constant divisor and reject negative constant
//     dividends; callers must ensure runtime dividends are non-negative so
//     semantics match GLSL ES 3.00 identically. Unsigned u32 '/' and '%'
//     reject compile-time zero divisors. Non-void functions require definite
//     returns on all paths, and break statements are restricted to for loops.
//   - Assignments: lvalues must root at a mutable var and may only assign the
//     var itself, a top-level struct field, a local array element, or a
//     vector swizzle without duplicate components.
//   - Structs & interfaces: each struct has exactly one mutually exclusive
//     role (uniform, stageIO, or value), must form a DAG, and uniform structs
//     forbid attributes and whole-value usage. Stage IO structs require one
//     vec4<f32> @builtin(position) field and unique non-negative @location
//     varyings (integers require @interpolate(flat); bool/array/struct are
//     rejected). Fragment entries must return @location(0) vec4<f32> and may
//     read only x/y components of @builtin(position).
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
