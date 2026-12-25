package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"
)

const expectedCurrentWGSLSHA256 = "c54eb004121702d114e527e40edc627eaa281dca7abb83914e46b00a89c644ff"

var staticImportRE = regexp.MustCompile(`(?m)^\s*import\b`)

// TestGeneratedDigestsInSyncPureGo verifies generated file digests and
// pipeline/BGL metadata consistency against internal/gpu/pipeline.go without
// invoking Rust/cargo so pure-Go CI always runs with zero Rust dependency.
func TestGeneratedDigestsInSyncPureGo(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	if err := verifyDigestsAndMetadata(root); err != nil {
		t.Fatalf("verifyDigestsAndMetadata failed: %v", err)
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

// TestNagaRegenerateDeterministicAndInSync is opt-in (AMBI_NAGA_TESTS=1 or
// AMBI_NAGA_DRIVER_BIN set) so CI runners with cargo installed but without a
// pre-populated offline naga 29.0.3 cache stay green. When opted in, missing
// cargo or cache fails closed via t.Fatalf.
func TestNagaRegenerateDeterministicAndInSync(t *testing.T) {
	if os.Getenv("AMBI_NAGA_TESTS") != "1" && os.Getenv("AMBI_NAGA_DRIVER_BIN") == "" {
		t.Skip("set AMBI_NAGA_TESTS=1 to run offline naga regeneration check")
	}
	const rootDir = "../../.."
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
	if strings.Contains(atlas.FragmentGLSL, "gl_FragCoord") {
		t.Fatal("fs_atlas must not reference dead gl_FragCoord after cleanup")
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

	layer := byKey["vs_layer:fs_layer"]
	if !strings.Contains(layer.VertexGLSL, "void _ambi_vs_main() {") || !strings.Contains(layer.VertexGLSL, "_ambi_vs_main();\n    gl_Position.y *= -u_fb_flip.x;") {
		t.Fatalf("vs_layer must wrap main() in single-exit _ambi_vs_main() for u_fb_flip:\n%s", layer.VertexGLSL)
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
		if !strings.Contains(p.VertexGLSL, "void _ambi_vs_main() {") || !strings.Contains(p.VertexGLSL, "uniform vec2 u_fb_flip;") {
			t.Fatalf("%s vertex shader missing single-exit u_fb_flip wrapper", key)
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
