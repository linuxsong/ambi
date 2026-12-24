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

func TestGeneratedFilesInSyncAndDeterministic(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	first, err := generate(root.FS())
	if err != nil {
		t.Fatalf("first generate failed: %v", err)
	}
	second, err := generate(root.FS())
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

	gotJS, err := root.ReadFile(outJSRel)
	if err != nil {
		t.Fatalf("read %s: %v", outJSRel, err)
	}
	if !bytes.Equal(gotJS, first.jsBytes) {
		t.Fatalf("%s is out of sync; run go generate ./internal/gpu/browser", outJSRel)
	}
	gotGo, err := root.ReadFile(outGoRel)
	if err != nil {
		t.Fatalf("read %s: %v", outGoRel, err)
	}
	if !bytes.Equal(gotGo, first.goBytes) {
		t.Fatalf("%s is out of sync; run go generate ./internal/gpu/browser", outGoRel)
	}

	jsText := string(first.jsBytes)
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
	if strings.Contains(atlas.FragmentGLSL, "u_mask_tex") {
		t.Fatal("fs_atlas must prune unreachable u_mask_tex")
	}
	if len(atlas.Samplers) != 1 || atlas.Samplers[0].UniformName != "u_tex" || atlas.Samplers[0].NeedsSampler || !atlas.Samplers[0].Unfilterable || atlas.Samplers[0].TextureUnit != 1 {
		t.Fatalf("unexpected fs_atlas samplers: %+v", atlas.Samplers)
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

	layer := byKey["vs_layer:fs_layer"]
	if !strings.Contains(layer.FragmentGLSL, "!(sw > 0.0)") {
		t.Fatal("fs_layer must preserve !(sw > 0.0) NaN guard verbatim")
	}
	if !strings.Contains(layer.VertexGLSL, "floatBitsToUint(") || !strings.Contains(layer.VertexGLSL, "uintBitsToFloat(") {
		t.Fatal("vs_layer must translate bitcast<u32>/bitcast<f32>")
	}
	if !strings.Contains(layer.VertexGLSL, "0x7f800000u") {
		t.Fatal("vs_layer must preserve 0x7f800000u")
	}
	if !strings.Contains(layer.VertexGLSL, "2.3283064365386963e-10") {
		t.Fatal("vs_layer must translate 0x1p-32 hex-float to scientific notation")
	}
}
