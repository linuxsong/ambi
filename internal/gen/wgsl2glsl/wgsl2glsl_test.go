package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minimalQuadPipelineGo = `package gpu

type testInstance struct {
	rect [4]float32
}

const testStride = uint64(unsafe.Sizeof(testInstance{}))

const shaderSource = %s

func (c *Context) ensureLayouts() error {
	var g0, l0 webgpu.BindGroupLayout
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0",
		BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}

func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0)
	return p, nil
}

func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	return 0, nil
}
`

func compileTestWGSL(t *testing.T, wgsl string) (*generatedAssets, error) {
	t.Helper()
	pipeSrc := "`" + wgsl + "`"
	if strings.Contains(wgsl, "`") {
		t.Fatal("test wgsl must not contain backtick")
	}
	repo, err := extractFromSources([]byte(strings.Replace(minimalQuadPipelineGo, "%s", pipeSrc, 1)), []byte("package gpu\n"))
	if err != nil {
		return nil, err
	}
	return compileRepo(repo)
}

func compileTestWGSLWithTex(t *testing.T, wgsl string) (*generatedAssets, error) {
	t.Helper()
	src := `package gpu

type testInstance struct {
	rect [4]float32
}

const testStride = uint64(unsafe.Sizeof(testInstance{}))

const shaderSource = ` + "`" + wgsl + "`" + `

func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0",
		BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}

func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0)
	return p, nil
}

func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	return 0, nil
}
`
	repo, err := extractFromSources([]byte(src), []byte("package gpu\n"))
	if err != nil {
		return nil, err
	}
	return compileRepo(repo)
}

func compileTestWGSLWithSamplerLayout(t *testing.T, wgsl, entries string, entryCount int) (*generatedAssets, error) {
	t.Helper()
	src := `package gpu

type testInstance struct {
	rect [4]float32
}

const testStride = uint64(unsafe.Sizeof(testInstance{}))

const shaderSource = ` + "`" + wgsl + "`" + `

func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: ` + string(rune('0'+entryCount)) + `,
		Entries: [4]webgpu.BindGroupLayoutEntry{` + entries + `},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0",
		BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}

func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0)
	return p, nil
}

func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	return 0, nil
}
`
	repo, err := extractFromSources([]byte(src), []byte("package gpu\n"))
	if err != nil {
		return nil, err
	}
	return compileRepo(repo)
}

func TestLexerAndParserFeaturesAndErrors(t *testing.T) {
	wgsl := `
/* nested /* block */ comment */
const UNUSED_CONST: f32 = 3.5;
const BASE_INT: i32 = 1;
const USED_INT: i32 = BASE_INT + 1;
struct UnusedStruct { a: f32 };
struct Out {
	@builtin(position) pos: vec4<f32>,
	@location(0) @interpolate(flat) flat_v: vec4<f32>,
	@location(1) v: vec2<f32>,
};
fn unused_helper() -> f32 { return UNUSED_CONST; }
@vertex
fn vs_t(@builtin(vertex_index) vi: u32, @location(0) rect: vec4<f32>,) -> Out {
	var o: Out;
	var arr = array<f32, 2>(1.0, 2.0,);
	let u: u32 = 1u;
	let i: i32 = 0i;
	let hex_i = 0xff;
	let neg_neg = -(-rect.x);
	let zero_v = vec4<f32>();
	let zero_f = f32();
	let rel_eq = false == 1 < 2;
	let flt_unary = exp(1) + sqrt(4) + floor(2);
	let b = bitcast<f32>(bitcast<i32>(rect.x));
	let b2 = bitcast<i32>(rect.x);
	let b3 = bitcast<u32>(i);
	let b4 = bitcast<i32>(u);
	let half = arr[u] + arr[i] + b + f32(b2 + i32(b3) + b4 + hex_i) + neg_neg + zero_v.x + zero_f + flt_unary;
	let c = vec2<f32>(half, 0.0) < vec2<f32>(1.0, 2.0);
	let c2 = vec2<f32>(half, 0.0) <= vec2<f32>(1.0, 2.0);
	let c3 = vec2<f32>(half, 0.0) > vec2<f32>(1.0, 2.0);
	let c4 = vec2<f32>(half, 0.0) >= vec2<f32>(1.0, 2.0);
	let c5 = vec2<f32>(half, 0.0) == vec2<f32>(1.0, 2.0);
	let c6 = vec2<f32>(half, 0.0) != vec2<f32>(1.0, 2.0);
	let ok = rel_eq && (all(c) || any(c2) || all(c3) || all(c4) || all(c5) || all(c6));
	let m = USED_INT % 2;
	if (ok && m == 0) {
		o.v = vec2<f32>(1.0, 0.0);
	} else if (m == 1) {
		o.v = vec2<f32>(0.0, 1.0);
	} else {
		o.v = vec2<f32>(0.0, 0.0);
	}
	o.pos = vec4<f32>(f32(vi), 0.0, 0.0, 1.0);
	o.flat_v = rect;
	return o;
}
@fragment
fn fs_t(in: Out) -> @location(0) vec4<f32> {
	let mx = mix(0, 1, 0.5);
	let s = mix(in.flat_v, vec4<f32>(in.v, mx, 1.0), sign(in.v.x));
	return s;
}
`
	assets, err := compileTestWGSL(t, wgsl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	p := assets.programs[0]
	checks := []struct {
		haystack string
		want     string
	}{
		{p.VertexGLSL, "const int BASE_INT = 1;\nconst int USED_INT = BASE_INT + 1;"},
		{p.VertexGLSL, "int hex_i = 255;"},
		{p.VertexGLSL, "float neg_neg = -(-rect.x);"},
		{p.VertexGLSL, "vec4 zero_v = vec4(0.0);"},
		{p.VertexGLSL, "float zero_f = 0.0;"},
		{p.VertexGLSL, "bool rel_eq = false == 1 < 2;"},
		{p.VertexGLSL, "exp(1.0) + sqrt(4.0) + floor(2.0)"},
		{p.VertexGLSL, "float w_half ="},
		{p.VertexGLSL, "arr[min(u, uint(1))]"},
		{p.VertexGLSL, "arr[clamp(i, 0, 1)]"},
		{p.VertexGLSL, "intBitsToFloat(floatBitsToInt("},
		{p.VertexGLSL, "lessThan("},
		{p.VertexGLSL, "lessThanEqual("},
		{p.VertexGLSL, "greaterThan("},
		{p.VertexGLSL, "greaterThanEqual("},
		{p.VertexGLSL, "equal("},
		{p.VertexGLSL, "notEqual("},
		{p.VertexGLSL, "Out o = Out(vec4(0.0), vec4(0.0), vec2(0.0));"},
		{p.VertexGLSL, "uint(gl_VertexID)"},
		{p.FragmentGLSL, "mix(0.0, 1.0, 0.5)"},
		{p.FragmentGLSL, "sign("},
		{p.FragmentGLSL, "Out w_in"},
		{p.FragmentGLSL, "_in.pos = vec4(0.0);"},
	}
	for _, tc := range checks {
		if !strings.Contains(tc.haystack, tc.want) {
			t.Errorf("missing %q in GLSL:\n%s", tc.want, tc.haystack)
		}
	}
	for _, pruned := range []string{"unused_helper", "UnusedStruct", "UNUSED_CONST"} {
		if strings.Contains(p.VertexGLSL, pruned) || strings.Contains(p.FragmentGLSL, pruned) {
			t.Errorf("expected unreachable symbol %q to be pruned", pruned)
		}
	}
}

func TestShadowedConstNotPulledAndTexelFetchUnwrap(t *testing.T) {
	wgsl := `
const shadow_me: f32 = 9.0;
const K: u32 = 1 + 2;
fn sin(x: f32) -> f32 { return x; }
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	let shadow_me = 1.0;
	let hf: f32 = 0xff;
	let hf2 = f32(0x10);
	var a = 0.0;
	var b = 0.0;
	for (var i = 0; i < 4; i += 1) {
		let na = b;
		let nb = a;
		a = na;
		b = nb;
		let vi = 7u;
		if (i == 0) { a = f32(vi); }
	}
	var o: Out;
	o.pos = r + vec4<f32>(sin(shadow_me) + hf + hf2 + f32(K) + a + b + f32(vi));
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
	let coord = vec2<i32>(0, 0);
	return textureLoad(t, coord, 0);
}`
	assets, err := compileTestWGSLWithTex(t, wgsl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	p := assets.programs[0]
	if strings.Contains(p.VertexGLSL, "const float shadow_me") {
		t.Fatalf("shadowed const should not be emitted:\n%s", p.VertexGLSL)
	}
	for _, want := range []string{
		"const uint K = 1u + 2u;",
		"float w_sin(float x)",
		"float hf = 255.0;",
		"float hf2 = float(16.0);",
		"w_sin(shadow_me)",
	} {
		if !strings.Contains(p.VertexGLSL, want) {
			t.Fatalf("missing %q in VertexGLSL:\n%s", want, p.VertexGLSL)
		}
	}
	if strings.Contains(p.FragmentGLSL, "ivec2(coord)") {
		t.Fatalf("ivec2 coord must not be redundantly wrapped:\n%s", p.FragmentGLSL)
	}
	if !strings.Contains(p.FragmentGLSL, "texelFetch(u_t, clamp(coord,") {
		t.Fatalf("expected unwrapped clamp(coord, ...):\n%s", p.FragmentGLSL)
	}
}

func TestExplicitSamplerBindingSelection(t *testing.T) {
	wgsl := `
@group(0) @binding(0) var t: texture_2d<f32>;
@group(0) @binding(1) var s_unused: sampler;
@group(0) @binding(2) var s_real: sampler;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
	return textureSampleLevel(t, s_real, vec2<f32>(0.5), 0.0);
}`
	entries := `
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		{Binding: 2, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},`
	assets, err := compileTestWGSLWithSamplerLayout(t, wgsl, entries, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	s := assets.programs[0].Samplers
	if len(s) != 1 || s[0].SamplerGroup != 0 || s[0].SamplerBinding != 2 || !s[0].NeedsSampler {
		t.Fatalf("expected samplerBinding=2 from call site, got %+v", s)
	}
}

func TestFailClosedRejections(t *testing.T) {
	cases := []struct {
		name    string
		wgsl    string
		withTex bool
		wantErr string
	}{
		{
			name: "flat_direct_vertex_index",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; o.x = f32(vi); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_control_dep_if_vertex_index",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; if (vi == 0u) { o.x = 1.0; } return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_early_return_vertex_index",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; if (vi == 0u) { return o; } o.x = 2.0; return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_nested_if_for_tainted_return",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r;
	if (r.x > 0.0) {
		for (var i = 0; i < 4; i += 1) {
			if (vi == 0u) { return o; }
		}
	}
	o.x = 3.0;
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_loop_carried_tainted_break",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; var x = 0.0; var i = 0;
	for (;;) {
		x = x + 1.0;
		i = i + 1;
		if (vi == 0u) { break; }
		if (i >= 10) { break; }
	}
	o.x = x;
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_indirect_helper_vertex_index",
			wgsl: `
fn h(k: u32) -> f32 { return f32(k); }
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; o.x = h(vi); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "fragment_reads_pos_z",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.pos.z); }`,
			wantErr: "reading @builtin(position).z is forbidden",
		},
		{
			name: "fragment_reads_whole_pos",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return in.pos; }`,
			wantErr: "using @builtin(position) as a whole vec4 is forbidden",
		},
		{
			name: "fragment_aliases_input_struct",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { let copy = in; return copy.pos; }`,
			wantErr: "passing or aliasing fragment input struct",
		},
		{
			name: "fragment_wrong_return_location",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(1) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "must declare @location(0)",
		},
		{
			name: "noncontiguous_vertex_location",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(2) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "contiguous 0..0",
		},
		{
			name: "handle_func_param_forbidden",
			wgsl: `
fn bad(t: texture_2d<f32>) -> f32 { return 0.0; }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "handle type texture_2d<f32> is not supported",
		},
		{
			name: "cyclic_const_dependency",
			wgsl: `
const A: i32 = B + 1;
const B: i32 = A + 1;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(f32(A)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cyclic const dependency",
		},
		{
			name:    "textureLoad_nonzero_lod",
			withTex: true,
			wgsl: `
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(t, vec2<i32>(0, 0), 1); }`,
			wantErr: "lod == 0",
		},
		{
			name:    "textureLoad_const_nonzero_lod",
			withTex: true,
			wgsl: `
const LOD: i32 = 1;
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(t, vec2<i32>(0, 0), LOD); }`,
			wantErr: "lod == 0",
		},
		{
			name: "abs_u32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let u: u32 = abs(1u); var o: Out; o.pos = r + vec4<f32>(f32(u)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "abs unsupported for u32",
		},
		{
			name: "sqrt_i32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x: i32 = 4i; let s = sqrt(x); var o: Out; o.pos = r + vec4<f32>(s); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "sqrt expects float scalar or vector",
		},
		{
			name: "mix_i32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let m = mix(1i, 2i, 0.5); var o: Out; o.pos = r + vec4<f32>(f32(m)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "mix expects float scalar or vector",
		},
		{
			name: "compound_assign_type_mismatch",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var f = 1.0; f += vec2<f32>(1.0); var o: Out; o.pos = r + vec4<f32>(f); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "compound assignment +=",
		},
		{
			name: "unsupported_stmt_switch",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { switch (1) { } var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unsupported statement keyword \"switch\"",
		},
		{
			name: "unsupported_builtin_pow",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = vec4<f32>(pow(r.x, 2.0)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unsupported builtin function \"pow\"",
		},
		{
			name: "float_modulo_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = vec4<f32>(r.x % 2.0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "requires integer operands",
		},
		{
			name: "rename_collision_cross_scope",
			wgsl: `
const w_step: f32 = 5.0;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let step = 1.0; var o: Out; o.pos = r + vec4<f32>(step + w_step); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "rename collision",
		},
		{
			name:    "synthetic_uniform_collision",
			withTex: true,
			wgsl: `
@group(0) @binding(0) var fb_flip: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(fb_flip, vec2<i32>(0, 0), 0); }`,
			wantErr: "collides with",
		},
		{
			name:    "user_const_collides_with_u_tex",
			withTex: true,
			wgsl: `
const u_t: f32 = 1.0;
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(u_t); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(t, vec2<i32>(0, 0), 0); }`,
			wantErr: "collides with",
		},
		{
			name:    "local_collides_with_u_tex",
			withTex: true,
			wgsl: `
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let u_t = 1.0; var o: Out; o.pos = r + vec4<f32>(u_t); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(t, vec2<i32>(0, 0), 0); }`,
			wantErr: "rename collision",
		},
		{
			name: "user_struct_collides_with_uniform_block",
			wgsl: `
struct Viewport { size: vec2<f32>, pad: vec2<f32> };
struct ViewportBlock { x: f32 };
@group(0) @binding(0) var<uniform> viewport: Viewport;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(viewport.size, 0.0, 0.0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "collides with",
		},
		{
			name: "user_fn_collides_with_entry_wrapper",
			wgsl: `
fn _ambi_entry_vs_t() -> f32 { return 1.0; }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(_ambi_entry_vs_t()); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "collides with",
		},
		{
			name: "top_level_cross_kind_collision",
			wgsl: `
struct foo { x: f32 };
const foo: f32 = 1.0;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "rename collision",
		},
		{
			name: "flat_shadow_does_not_hide_outer_vi",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out;
	o.pos = r;
	for (var i = 0; i < 2; i += 1) {
		let vi = 7u;
		o.x = f32(vi);
	}
	o.x = f32(vi);
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_tainted_array_index_write",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out;
	var arr = array<f32, 2>(1.0, 2.0);
	arr[vi] = 1.0;
	o.pos = r;
	o.x = arr[0];
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_tainted_array_member_index_write",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out;
	var arr = array<vec2<f32>, 2>(vec2<f32>(1.0), vec2<f32>(2.0));
	arr[vi].x = 1.0;
	o.pos = r;
	o.x = arr[0].x;
	return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "const_references_global_forbidden",
			wgsl: `
struct Viewport { size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;
const BAD: f32 = viewport.size.x;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot reference global",
		},
		{
			name: "const_calls_user_func_forbidden",
			wgsl: `
fn helper() -> f32 { return 1.0; }
const BAD: f32 = helper();
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot call user function",
		},
		{
			name: "array_of_arrays_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var m: array<array<f32, 2>, 2>; var o: Out; o.pos = r + vec4<f32>(m[0][0]); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "arrays of arrays are not supported",
		},
		{
			name: "handle_in_struct_forbidden",
			wgsl: `
struct Bad { t: texture_2d<f32> };
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "not supported in struct field",
		},
		{
			name: "vertex_index_must_be_u32",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@builtin(vertex_index) vi: i32, @location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(f32(vi)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "must be u32",
		},
		{
			name: "synthetic_attr_collision",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let a_loc0 = 1.0; var o: Out; o.pos = r + vec4<f32>(a_loc0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "rename collision",
		},
		{
			name: "forbidden_double_underscore",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let bad__name = 1.0; var o: Out; o.pos = r + vec4<f32>(bad__name); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "forbidden in GLSL ES 3.00",
		},
		{
			name: "stride_mismatch",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) a: vec4<f32>, @location(1) b: vec4<f32>) -> Out { var o: Out; o.pos = a + b; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "stride 16 != 2 vertex attributes * 16",
		},
		{
			name:    "unterminated_block_comment",
			wgsl:    `/* oops`,
			wantErr: "unterminated block comment",
		},
		{
			name: "unsupported_operator",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = 1 | 2; var o: Out; o.pos = r + vec4<f32>(f32(x)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unsupported token \"|\"",
		},
		{
			name: "missing_hex_float_exponent",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = 0x1.2; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "missing exponent",
		},
		{
			name:    "unsupported_global_storage",
			wgsl:    `@group(0) @binding(0) var<storage> x: vec4<f32>;`,
			wantErr: "unsupported global address space \"storage\"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.withTex {
				_, err = compileTestWGSLWithTex(t, tc.wgsl)
			} else {
				_, err = compileTestWGSL(t, tc.wgsl)
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestExtractErrorsAndDuplicatePipelineKey(t *testing.T) {
	if _, err := extractFromSources([]byte("package gpu\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "shaderSource") {
		t.Fatalf("missing shaderSource err = %v", err)
	}
	if _, err := extractFromSources([]byte("package gpu\nconst shaderSource = ``\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "ensureLayouts") {
		t.Fatalf("missing ensureLayouts err = %v", err)
	}
	dupPipe := strings.Replace(minimalQuadPipelineGo, "return 0, nil", `return c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0), nil`, 1)
	dupWGSL := "`struct Out { @builtin(position) pos: vec4<f32> }; @vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; } @fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`"
	repo, err := extractFromSources([]byte(strings.Replace(dupPipe, "%s", dupWGSL, 1)), []byte("package gpu\n"))
	if err != nil {
		t.Fatalf("extract dupPipe failed: %v", err)
	}
	if _, err := compileRepo(repo); err == nil || !strings.Contains(err.Error(), "duplicate pipeline key") {
		t.Fatalf("expected duplicate pipeline key error, got %v", err)
	}

	badBGL := `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	return nil
}`
	if _, err := extractFromSources([]byte(badBGL), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "EntryCount=2 != len(Entries)=1") {
		t.Fatalf("expected EntryCount mismatch error, got %v", err)
	}

	badEnum := `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleBogus},
		},
	})
	return nil
}`
	if _, err := extractFromSources([]byte(badEnum), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "unsupported TextureSample enum") {
		t.Fatalf("expected unknown TextureSample enum error, got %v", err)
	}
}

func TestRunAndVerifyAssets(t *testing.T) {
	if err := run("../../..", true); err != nil {
		t.Fatalf("run(-check) on repo failed: %v", err)
	}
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
	if err := run(tmp, false); err != nil {
		t.Fatalf("run(write) on temp repo failed: %v", err)
	}
	if err := run(tmp, true); err != nil {
		t.Fatalf("run(-check) after write failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, outJSRel), []byte("drifted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(tmp, true); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatalf("expected out of date error on drift, got %v", err)
	}
}
