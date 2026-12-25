package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const expectedCurrentWGSLSHA256 = "c54eb004121702d114e527e40edc627eaa281dca7abb83914e46b00a89c644ff"

var staticImportRE = regexp.MustCompile(`(?m)^\s*import\b`)

// TestGeneratedDigestsInSyncPureGo verifies generated file digests without
// requiring Rust/cargo so pure-Go CI always runs this test with 0 SKIP.
func TestGeneratedDigestsInSyncPureGo(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	if err := verifyDigestsOnly(root); err != nil {
		t.Fatalf("verifyDigestsOnly failed: %v", err)
	}

	gotJS, err := root.ReadFile(outJSRel)
	if err != nil {
		t.Fatalf("read %s: %v", outJSRel, err)
	}
	jsText := string(gotJS)
	if strings.Contains(jsText, "EXPECTED_GLSL_SHA256") {
		t.Fatal("webgl2_shaders_gen.mjs must not export EXPECTED_GLSL_SHA256")
	}
	if staticImportRE.MatchString(jsText) {
		t.Fatal("webgl2_shaders_gen.mjs must have zero static external imports")
	}
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(jsText, escaped) {
			t.Fatalf("webgl2_shaders_gen.mjs must not HTML-escape %s", escaped)
		}
	}
	if !strings.Contains(jsText, `export const EXPECTED_WGSL_SHA256 = "`+expectedCurrentWGSLSHA256+`";`) {
		t.Fatal("webgl2_shaders_gen.mjs missing expected WGSL SHA-256 export")
	}
}

// TestNagaRegenerateDeterministicAndInSync invokes naga_driver twice when cargo
// (or AMBI_NAGA_DRIVER_BIN) is available and checks byte-for-byte identity with
// committed generated assets.
func TestNagaRegenerateDeterministicAndInSync(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("os/exec unavailable on js/wasm; pure-Go digest checks still ran")
	}
	const rootDir = "../../.."
	if _, err := findNagaDriver(filepath.Join(rootDir, nagaManifestRel)); err != nil {
		t.Skipf("naga driver unavailable (%v); pure-Go digest checks still ran", err)
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	first, err := generate(rootDir, root.FS())
	if err != nil {
		t.Fatalf("first generate failed: %v", err)
	}
	second, err := generate(rootDir, root.FS())
	if err != nil {
		t.Fatalf("second generate failed: %v", err)
	}

	if first.wgslSHA256 != expectedCurrentWGSLSHA256 {
		t.Fatalf("WGSL SHA-256 = %s, want %s", first.wgslSHA256, expectedCurrentWGSLSHA256)
	}
	if !bytes.Equal(first.jsBytes, second.jsBytes) {
		t.Fatal("non-deterministic JS output across runs")
	}
	if !bytes.Equal(first.goBytes, second.goBytes) {
		t.Fatal("non-deterministic Go output across runs")
	}

	if err := verifyAssets(root, first); err != nil {
		t.Fatalf("committed assets out of sync: %v", err)
	}
	if len(first.programs) != 7 {
		t.Fatalf("got %d programs, want 7", len(first.programs))
	}
	assertDerivedMetadata(t, first.programs)
}

func assertDerivedMetadata(t *testing.T, programs []compiledProgram) {
	t.Helper()
	byKey := make(map[string]compiledProgram, len(programs))
	for i := range programs {
		p := &programs[i]
		byKey[p.Key] = *p
	}
	atlas, ok := byKey["vs_glyph:fs_atlas"]
	if !ok {
		t.Fatal("missing vs_glyph:fs_atlas program")
	}
	if atlas.UsesFragCoord {
		t.Fatal("fs_atlas must have UsesFragCoord=false")
	}
	if strings.Contains(atlas.FragmentGLSL, "u_fb_flip") {
		t.Fatal("fs_atlas must not declare u_fb_flip")
	}
	if len(atlas.Samplers) != 1 || atlas.Samplers[0].NeedsSampler || !atlas.Samplers[0].Unfilterable || atlas.Samplers[0].TextureUnit != 1 {
		t.Fatalf("unexpected fs_atlas samplers: %+v", atlas.Samplers)
	}
	if !strings.Contains(atlas.FragmentGLSL, "min(max(") || !strings.Contains(atlas.FragmentGLSL, "textureSize(") {
		t.Fatalf("fs_atlas must clamp texelFetch coordinates via textureSize: %s", atlas.FragmentGLSL)
	}
	foundUnusedColor := false
	for _, a := range atlas.VertexAttribs {
		if a.WGSLName == "color" && !a.UsedInFragment {
			foundUnusedColor = true
		}
	}
	if !foundUnusedColor {
		t.Fatalf("expected vs_glyph:fs_atlas color attrib usedInFragment=false, got %+v", atlas.VertexAttribs)
	}

	for _, key := range []string{
		"vs_quad:fs_quad",
		"vs_glyph:fs_glyph",
		"vs_grad_mask:fs_grad_mask",
		"vs_shadow:fs_shadow",
		"vs_image:fs_image",
		"vs_layer:fs_layer",
	} {
		p, ok := byKey[key]
		if !ok {
			t.Fatalf("missing program %s", key)
		}
		if !p.UsesFragCoord {
			t.Fatalf("%s must have UsesFragCoord=true", key)
		}
		if !strings.Contains(p.FragmentGLSL, "uniform vec2 u_fb_flip;") {
			t.Fatalf("%s fragment shader missing u_fb_flip uniform", key)
		}
		if !strings.Contains(p.VertexGLSL, "uniform vec2 u_fb_flip;") {
			t.Fatalf("%s vertex shader missing u_fb_flip uniform", key)
		}
		if strings.Contains(p.VertexGLSL, "layout(binding") || strings.Contains(p.FragmentGLSL, "layout(binding") {
			t.Fatalf("%s must not emit GLSL layout(binding=...)", key)
		}
		for line := range strings.SplitSeq(p.VertexGLSL, "\n") {
			if strings.Contains(line, "layout(location") && strings.Contains(line, "out ") {
				t.Fatalf("%s must not emit layout(location) on vertex varyings: %q", key, line)
			}
		}
	}

	glyph := byKey["vs_glyph:fs_glyph"]
	for _, a := range glyph.VertexAttribs {
		if !a.UsedInFragment {
			t.Fatalf("expected vs_glyph:fs_glyph attrib %s usedInFragment=true", a.WGSLName)
		}
	}
}
