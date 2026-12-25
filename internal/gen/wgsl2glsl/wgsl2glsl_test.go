package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestExtractErrorsAndBGLValidation(t *testing.T) {
	if _, err := extractFromSources([]byte("package gpu\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "shaderSource") {
		t.Fatalf("missing shaderSource err = %v", err)
	}
	if _, err := extractFromSources([]byte("package gpu\nconst shaderSource = ``\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "ensureLayouts") {
		t.Fatalf("missing ensureLayouts err = %v", err)
	}

	cases := []struct {
		name    string
		entries string
		count   string
		wantErr string
	}{
		{
			name:    "entry_count_mismatch",
			count:   "2",
			entries: `{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},`,
			wantErr: "EntryCount=2 != len(Entries)=1",
		},
		{
			name:    "unknown_texture_sample_enum",
			count:   "1",
			entries: `{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleBogus},`,
			wantErr: "unsupported TextureSample enum",
		},
		{
			name:  "duplicate_binding",
			count: "2",
			entries: `{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},`,
			wantErr: "duplicate bind group layout entry binding=0",
		},
		{
			name:    "missing_binding",
			count:   "1",
			entries: `{Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},`,
			wantErr: "missing Binding",
		},
		{
			name:    "missing_visibility",
			count:   "1",
			entries: `{Binding: 0, Buffer: webgpu.BufferBindingUniform},`,
			wantErr: "missing non-zero Visibility",
		},
		{
			name:    "unsupported_visibility_stage",
			count:   "1",
			entries: `{Binding: 0, Visibility: webgpu.ShaderStageCompute, Buffer: webgpu.BufferBindingUniform},`,
			wantErr: "unsupported Visibility stage",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: ` + tc.count + `,
		Entries: [4]webgpu.BindGroupLayoutEntry{` + tc.entries + `},
	})
	return nil
}`
			if _, err := extractFromSources([]byte(src), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestInjectFBFlipAndAssertions(t *testing.T) {
	// Multi-return vertex shader (like vs_layer) must wrap main() so early return still flips Y and remaps Z.
	multiRetVS := "#version 300 es\nprecision highp float;\nprecision highp int;\nvoid main() {\n    if (true) {\n        gl_Position = vec4(1.0);\n        return;\n    }\n    gl_Position = vec4(2.0);\n    return;\n}\n"
	gotVS, err := injectVertexFBFlip(multiRetVS)
	if err != nil {
		t.Fatalf("injectVertexFBFlip failed: %v", err)
	}
	if !strings.Contains(gotVS, "uniform vec2 u_fb_flip;\n") ||
		!strings.Contains(gotVS, "void _ambi_vs_main() {") ||
		!strings.Contains(gotVS, "_ambi_vs_main();\n    gl_Position.y *= -u_fb_flip.x;\n    gl_Position.z = gl_Position.z * 2.0 - gl_Position.w;") {
		t.Fatalf("unexpected wrapped vertex GLSL:\n%s", gotVS)
	}
	if _, err := injectVertexFBFlip("precision highp int;\nvoid main() {\n    gl_Position = vec4(0.0);\n}\n"); err == nil {
		t.Fatal("expected missing header error")
	}
	if _, err := injectVertexFBFlip("#version 300 es\nprecision highp int;\nvoid main() {\n    return;\n}\n"); err == nil {
		t.Fatal("expected missing gl_Position error")
	}
	if _, err := injectVertexFBFlip("#version 300 es\nprecision highp int;\nvoid _ambi_vs_main() {}\nvoid main() {\n    gl_Position = vec4(0.0);\n}\n"); err == nil {
		t.Fatal("expected _ambi_vs_main collision error")
	}
	if _, err := injectVertexFBFlip("#version 300 es\nprecision highp int;\nuniform vec2 u_fb_flip;\nvoid main() {\n    gl_Position = vec4(0.0);\n}\n"); err == nil {
		t.Fatal("expected duplicate u_fb_flip error")
	}

	baseFS := "#version 300 es\nprecision highp float;\nprecision highp int;\nvoid main() {\n    vec4 p = gl_FragCoord;\n    return;\n}\n"
	gotFS, err := injectFragmentFBFlip(baseFS, true)
	if err != nil {
		t.Fatalf("injectFragmentFBFlip(true) failed: %v", err)
	}
	if !strings.Contains(gotFS, "uniform vec2 u_fb_flip;\n") || !strings.Contains(gotFS, fbFlipFragExpr) {
		t.Fatalf("unexpected injected fragment GLSL:\n%s", gotFS)
	}
	noPosFS := "#version 300 es\nprecision highp float;\nprecision highp int;\nvoid main() {\n    return;\n}\n"
	gotNoPos, err := injectFragmentFBFlip(noPosFS, false)
	if err != nil || gotNoPos != noPosFS {
		t.Fatalf("injectFragmentFBFlip(false) = %q, %v", gotNoPos, err)
	}
	// Dead gl_FragCoord inside entry input struct constructor must be replaced with vec4(0.0).
	deadCtorFS := "#version 300 es\nprecision highp int;\nvoid main() {\n    GlyphOut in_ = GlyphOut(gl_FragCoord, _vs2fs_location0);\n    return;\n}\n"
	cleanedFS, err := injectFragmentFBFlip(deadCtorFS, false)
	if err != nil {
		t.Fatalf("injectFragmentFBFlip(deadCtorFS, false) failed: %v", err)
	}
	if strings.Contains(cleanedFS, "gl_FragCoord") || !strings.Contains(cleanedFS, "GlyphOut(vec4(0.0), _vs2fs_location0)") {
		t.Fatalf("unexpected cleaned dead constructor GLSL:\n%s", cleanedFS)
	}
	// Bare gl_FragCoord when usesFragCoord=false must fail closed.
	if _, err := injectFragmentFBFlip("#version 300 es\nprecision highp int;\nvoid main() {\n    vec4 p = gl_FragCoord;\n}\n", false); err == nil {
		t.Fatal("expected error for bare gl_FragCoord when usesFragCoord=false")
	}
	if _, err := injectFragmentFBFlip("#version 300 es\nprecision highp int;\nuniform vec2 u_fb_flip;\n", false); err == nil {
		t.Fatal("expected error when non-fragCoord shader declares u_fb_flip")
	}
	if _, err := injectFragmentFBFlip("#version 300 es\nprecision highp int;\nvoid main() { vec4 a = gl_FragCoord + gl_FragCoord; }", true); err == nil {
		t.Fatal("expected error on multiple gl_FragCoord occurrences")
	}
	if _, err := injectFragmentFBFlip("#version 300 es\nvoid main() { vec4 a = gl_FragCoord; }", true); err == nil {
		t.Fatal("expected error on missing precision anchor")
	}
	if _, err := injectFragmentFBFlip("precision highp int;\n", false); err == nil {
		t.Fatal("expected missing #version 300 es error for fragment shader")
	}
}

func TestFindNagaDriverFlagsAndPath(t *testing.T) {
	t.Setenv("AMBI_NAGA_DRIVER_BIN", "")
	manifestPath := filepath.Join("..", "..", "..", filepath.FromSlash(nagaManifestRel))
	if runtime.GOOS == "js" {
		_, err := findNagaDriver(manifestPath)
		if err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
			t.Fatalf("expected js/wasm unavailable error, got %v", err)
		}
	} else {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable failed: %v", err)
		}
		t.Setenv("AMBI_CARGO", exe)
		spec, err := findNagaDriver(manifestPath)
		if err != nil {
			t.Fatalf("findNagaDriver failed: %v", err)
		}
		if !slices.Contains(spec.args, "--offline") || !slices.Contains(spec.args, "--locked") {
			t.Fatalf("expected --offline and --locked in args, got %v", spec.args)
		}
	}
	env := prependPathEnv([]string{"Path=C:\\bin"}, "C:\\rust\\bin")
	if !strings.HasPrefix(env[0], "Path=C:\\rust\\bin"+string(os.PathListSeparator)+"C:\\bin") {
		t.Fatalf("expected case-insensitive Path merge, got %v", env)
	}
}

func TestAssembleAssetsValidationAndPureGoCheck(t *testing.T) {
	baseVS := "#version 300 es\nprecision highp int;\nvoid main() {\n    gl_Position = vec4(0.0);\n    return;\n}\n"
	baseFS := "#version 300 es\nprecision highp int;\nvoid main() {\n    vec4 p = gl_FragCoord;\n    return;\n}\n"
	layout := pipelineLayoutSpec{
		label: "layout0",
		groups: []bglSpec{{
			entries: []bglEntrySpec{
				{binding: 0, hasBinding: true, visMask: visVertex, isUniformBuf: true},
				{binding: 1, hasBinding: true, visMask: visFragment, textureSample: "unfilterable-float"},
			},
		}},
	}
	ps := pipelineSpec{vertexEntry: "vs_t", fragmentEntry: "fs_t", strideBytes: 16, layout: layout}
	validNP := nagaProgram{
		Key:           "vs_t:fs_t",
		VertexEntry:   "vs_t",
		FragmentEntry: "fs_t",
		VertexGLSL:    baseVS,
		FragmentGLSL:  baseFS,
		UsesFragCoord: true,
		UniformBlocks: []nagaUniformBlock{{
			Group: 0, Binding: 0, BlockName: "VP_block_0Vertex", BindingPoint: 0, MinByteSize: 16,
			InVertex: true, InFragment: false,
			Fields: []uniformFieldMeta{{Name: "size", Offset: 0, Size: 8}},
		}},
		Samplers: []nagaSampler{{
			Group: 0, Binding: 1, SamplerGroup: -1, SamplerBinding: -1,
			UniformName: "_group_0_binding_1_fs", NeedsSampler: false,
			InVertex: false, InFragment: true,
		}},
		VertexAttribs:   []nagaVertexAttrib{{Location: 0, Name: "_p2vs_location0", WGSLName: "r", Components: 4, ScalarType: "f32", UsedInFragment: true}},
		FragmentOutputs: []fragmentOutputMeta{{Location: 0, Name: "_fs2p_location0"}},
	}
	assets, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": ps}, []nagaProgram{validNP})
	if err != nil {
		t.Fatalf("assembleAssets valid failed: %v", err)
	}
	if len(assets.programs) != 1 || !assets.programs[0].Samplers[0].Unfilterable || assets.programs[0].Samplers[0].TextureUnit != 0 {
		t.Fatalf("unexpected assembled program: %+v", assets.programs)
	}

	// Duplicate program key from naga_driver must fail closed.
	if _, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": ps, "a:b": ps}, []nagaProgram{validNP, validNP}); err == nil || !strings.Contains(err.Error(), "duplicate pipeline key") {
		t.Fatalf("expected duplicate naga key error, got %v", err)
	}

	// Explicit stage visibility checks (no strings.Contains heuristic).
	badFSVis := validNP
	badFSVis.UniformBlocks = []nagaUniformBlock{{Group: 0, Binding: 0, BlockName: "VP", InFragment: true}}
	if _, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": ps}, []nagaProgram{badFSVis}); err == nil || !strings.Contains(err.Error(), "without fragment visibility") {
		t.Fatalf("expected fragment visibility error, got %v", err)
	}
	badVSVis := validNP
	badVSVis.Samplers = []nagaSampler{{Group: 0, Binding: 1, UniformName: "tex", InVertex: true}}
	if _, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": ps}, []nagaProgram{badVSVis}); err == nil || !strings.Contains(err.Error(), "without vertex visibility") {
		t.Fatalf("expected vertex visibility error, got %v", err)
	}

	// Missing texture slot in layout.
	badTex := validNP
	badTex.Samplers = []nagaSampler{{Group: 0, Binding: 2, SamplerGroup: -1, SamplerBinding: -1, UniformName: "missing_tex", InFragment: true}}
	if _, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": ps}, []nagaProgram{badTex}); err == nil || !strings.Contains(err.Error(), "missing texture binding") {
		t.Fatalf("expected missing texture binding error, got %v", err)
	}

	// Stride mismatch.
	badStride := ps
	badStride.strideBytes = 32
	if _, err := assembleAssets("abc", map[string]pipelineSpec{"vs_t:fs_t": badStride}, []nagaProgram{validNP}); err == nil || !strings.Contains(err.Error(), "stride 32 != 1") {
		t.Fatalf("expected stride mismatch error, got %v", err)
	}

	// Duplicate pipeline key in compileRepo.
	dupRepo := &extractedRepo{pipelines: []pipelineSpec{ps, ps}}
	if _, err := compileRepo("unused", dupRepo); err == nil || !strings.Contains(err.Error(), "duplicate pipeline key") {
		t.Fatalf("expected duplicate pipeline key error, got %v", err)
	}

	// Pure-Go -check must never invoke cargo even when AMBI_CARGO points to a nonexistent path.
	t.Setenv("AMBI_NAGA_DRIVER_BIN", "")
	t.Setenv("AMBI_CARGO", filepath.Join(t.TempDir(), "nonexistent-cargo"))
	if err := run("../../..", true); err != nil {
		t.Fatalf("run(-check) must not invoke cargo: %v", err)
	}

	// Metadata drift check catches pipeline/BGL changes even when JS/Go hashes match each other.
	tmp := t.TempDir()
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range []string{"internal/gpu/pipeline.go", "internal/gpu/layer.go", outJSRel, outGoRel} {
		data, err := root.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Flip premultiplied flag inside generated JS metadata without changing WGSL digest.
	pipePath := filepath.Join(tmp, "internal", "gpu", "pipeline.go")
	pipeData, err := os.ReadFile(pipePath)
	if err != nil {
		t.Fatal(err)
	}
	mutatedPipe := strings.Replace(string(pipeData), `createPipeline(format, "vs_layer", "fs_layer", layerStride, true,`, `createPipeline(format, "vs_layer", "fs_layer", layerStride, false,`, 1)
	if mutatedPipe == string(pipeData) {
		t.Fatal("failed to mutate pipeline.go premultiplied flag for drift test")
	}
	if err := os.WriteFile(pipePath, []byte(mutatedPipe), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(tmp, true); err == nil || !strings.Contains(err.Error(), "premultiplied") {
		t.Fatalf("expected premultiplied metadata drift error, got %v", err)
	}
}
