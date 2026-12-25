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

func TestControlledSubsetPositiveFeatures(t *testing.T) {
	wgsl := `
/* nested /* block */ comment */
const UNUSED_CONST: f32 = 3.5;
const USED_INT: i32 = 2;
const MIN_I32: i32 = -2147483648;
const MAX_U32: u32 = 4294967295u;
const ARR_LEN: i32 = 2;
struct UnusedStruct { a: f32 };
struct Out {
	@builtin(position) pos: vec4<f32>,
	@location(0) @interpolate(flat) flat_v: vec4<f32>,
	@location(1) v: vec2<f32>,
	@location(2) @interpolate(flat) flat_i: i32,
};
fn unused_helper() -> f32 { return UNUSED_CONST; }
fn pair_helper(x: f32, y: f32) -> f32 { return x + y; }
@vertex
fn vs_t(@builtin(vertex_index) vi: u32, @location(0) rect: vec4<f32>,) -> Out {
	var o: Out;
	var arr = array<f32, ARR_LEN>(1.0, 2.0,);
	let u: u32 = 1u;
	let i: i32 = 0i;
	let hex_i: i32 = 0xff;
	let neg_neg = -(-rect.x);
	let zero_v = vec4<f32>();
	let zero_f = f32();
	let vi_plus = f32(vi + 1);
	let expl_f = f32(1u) + f32(1i);
	let rel_eq = false == 1i < 2i;
	let flt_unary = exp(1.0) + sqrt(4.0) + floor(2.0);
	let b = bitcast<f32>(bitcast<i32>(rect.x));
	let b2 = bitcast<i32>(rect.x);
	let b3 = bitcast<u32>(i);
	let b4 = bitcast<i32>(u);
	let half = arr[u] + arr[i] + b + f32(b2 + i32(b3) + b4 + hex_i + MIN_I32) + f32(MAX_U32) + neg_neg + zero_v.x + zero_f + vi_plus + expl_f + flt_unary;
	let c = vec2<f32>(half, 0.0) < vec2<f32>(1.0, 2.0);
	let c2 = vec2<f32>(half, 0.0) <= vec2<f32>(1.0, 2.0);
	let c3 = vec2<f32>(half, 0.0) > vec2<f32>(1.0, 2.0);
	let c4 = vec2<f32>(half, 0.0) >= vec2<f32>(1.0, 2.0);
	let c5 = vec2<f32>(half, 0.0) == vec2<f32>(1.0, 2.0);
	let c6 = vec2<f32>(half, 0.0) != vec2<f32>(1.0, 2.0);
	let ok = rel_eq && (all(c) || any(c2) || all(c3) || all(c4) || all(c5) || all(c6));
	let m = USED_INT % 2;
	if (ok && m == 0) {
		let sibling = 1.0;
		o.v = vec2<f32>(sibling, 0.0);
	} else if (m == 1) {
		let sibling = 2.0;
		o.v = vec2<f32>(0.0, sibling);
	} else {
		o.v = vec2<f32>(0.0, 0.0);
	}
	var sw = vec2<f32>(1.0, 2.0);
	sw.xy = vec2<f32>(3.0, 4.0);
	var a = 0.0;
	var bswap = 0.0;
	for (var step: i32 = 0; step < 4; step += 1) {
		let na = bswap;
		let nb = a;
		a = na;
		bswap = nb;
		if (step == 0) { a = rect.x; }
	}
	let distance = pair_helper(sw.x, a + bswap);
	o.pos = vec4<f32>(f32(vi) + distance, 0.0, 0.0, 1.0);
	o.flat_v = rect;
	o.flat_i = 0;
	return o;
}
@fragment
fn fs_t(in: Out) -> @location(0) vec4<f32> {
	let mx = mix(0.0, 1.0, 0.5);
	return mix(in.flat_v, vec4<f32>(in.v, mx + f32(in.flat_i), 1.0), sign(in.v.x));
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
		{p.VertexGLSL, "const int MIN_I32 = -2147483648;"},
		{p.VertexGLSL, "const uint MAX_U32 = 4294967295u;"},
		{p.VertexGLSL, "int hex_i = 255;"},
		{p.VertexGLSL, "float neg_neg = -(-rect.x);"},
		{p.VertexGLSL, "vec4 zero_v = vec4(0.0);"},
		{p.VertexGLSL, "float zero_f = 0.0;"},
		{p.VertexGLSL, "float vi_plus = float(vi + 1u);"},
		{p.VertexGLSL, "bool rel_eq = false == 1 < 2;"},
		{p.VertexGLSL, "exp(1.0) + sqrt(4.0) + floor(2.0)"},
		{p.VertexGLSL, "float w_half ="},
		{p.VertexGLSL, "int w_step = 0;"},
		{p.VertexGLSL, "float w_distance ="},
		{p.VertexGLSL, "arr[min(u, uint(1))]"},
		{p.VertexGLSL, "arr[clamp(i, 0, 1)]"},
		{p.VertexGLSL, "intBitsToFloat(floatBitsToInt("},
		{p.VertexGLSL, "lessThan("},
		{p.VertexGLSL, "lessThanEqual("},
		{p.VertexGLSL, "greaterThan("},
		{p.VertexGLSL, "greaterThanEqual("},
		{p.VertexGLSL, "equal("},
		{p.VertexGLSL, "notEqual("},
		{p.VertexGLSL, "Out o = Out(vec4(0.0), vec4(0.0), vec2(0.0), 0);"},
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

func TestTexelFetchUnwrapAndExplicitSampler(t *testing.T) {
	wgsl := `
@group(0) @binding(0) var t: texture_2d<f32>;
@group(0) @binding(1) var s_unused: sampler;
@group(0) @binding(2) var s_real: sampler;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
	let coord = vec2<i32>(0, 0);
	return textureLoad(t, coord, 0) + textureSampleLevel(t, s_real, vec2<f32>(0.5), 0.0);
}`
	entries := `
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		{Binding: 2, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},`
	assets, err := compileTestWGSLWithSamplerLayout(t, wgsl, entries, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	p := assets.programs[0]
	if strings.Contains(p.FragmentGLSL, "ivec2(coord)") {
		t.Fatalf("ivec2 coord must not be redundantly wrapped:\n%s", p.FragmentGLSL)
	}
	if !strings.Contains(p.FragmentGLSL, "texelFetch(u_t, clamp(coord,") {
		t.Fatalf("expected unwrapped clamp(coord, ...):\n%s", p.FragmentGLSL)
	}
	if len(p.Samplers) != 1 || p.Samplers[0].SamplerGroup != 0 || p.Samplers[0].SamplerBinding != 2 || !p.Samplers[0].NeedsSampler {
		t.Fatalf("expected samplerBinding=2 from call site, got %+v", p.Samplers)
	}
}

func TestFailClosedRejections(t *testing.T) {
	cases := []struct {
		name    string
		wgsl    string
		withTex bool
		wantErr string
	}{
		// --- Symbol hygiene, shadowing, builtins, recursion, entry calls ---
		{
			name: "nested_shadow_local_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
	let x = 1.0;
	if (r.x > 0.0) { let x = 2.0; }
	var o: Out; o.pos = r + vec4<f32>(x); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "shadows or redeclares",
		},
		{
			name: "for_body_shadows_init_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	for (var i = 0; i < 2; i += 1) { let vi = 7u; }
	var o: Out; o.pos = r + vec4<f32>(f32(vi)); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "shadows or redeclares",
		},
		{
			name: "same_block_redeclaration_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
	let x = 1.0;
	let x = 2.0;
	var o: Out; o.pos = r + vec4<f32>(x); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "shadows or redeclares",
		},
		{
			name: "duplicate_param_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>, @location(1) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "shadows or redeclares",
		},
		{
			name: "shadow_supported_wgsl_builtin_forbidden",
			wgsl: `
fn min(a: f32, b: f32) -> f32 { return a; }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot shadow supported WGSL builtin",
		},
		{
			name: "shadow_wgsl_keyword_type_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let f32 = 1.0; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "uses reserved WGSL keyword or type",
		},
		{
			name: "reserved_prefix_u_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let u_t = 1.0; var o: Out; o.pos = r + vec4<f32>(u_t); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "uses reserved prefix \"u_\"",
		},
		{
			name: "reserved_prefix_w_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let w_step = 1.0; var o: Out; o.pos = r + vec4<f32>(w_step); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "uses reserved prefix \"w_\"",
		},
		{
			name: "reserved_prefix_ambi_forbidden",
			wgsl: `
fn _ambi_entry_vs_t() -> f32 { return 1.0; }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "uses reserved prefix",
		},
		{
			name: "trailing_underscore_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let bad_ = 1.0; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "must not end with '_'",
		},
		{
			name: "forbidden_double_underscore",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let bad__name = 1.0; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "must not contain '__'",
		},
		{
			name:    "synthetic_uniform_collision",
			withTex: true,
			wgsl: `
@group(0) @binding(0) var fb_flip: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(fb_flip, vec2<i32>(0, 0), 0); }`,
			wantErr: "GLSL name collision on \"u_fb_flip\"",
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
			wantErr: "GLSL name collision on \"ViewportBlock\"",
		},
		{
			name: "top_level_cross_kind_collision",
			wgsl: `
struct foo { x: f32 };
const foo: f32 = 1.0;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "GLSL name collision on \"foo\"",
		},
		{
			name: "call_stage_entry_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return fs_t(in); }`,
			wantErr: "cannot call stage entry function",
		},
		{
			name: "indirect_recursion_forbidden",
			wgsl: `
fn fa(x: f32) -> f32 { return fb(x); }
fn fb(x: f32) -> f32 { return fa(x); }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(fa(1.0)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "recursive call",
		},
		// --- Bottom-up types, literals, consts, 32-bit bounds, arrays ---
		{
			name: "two_abstract_int_binary_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = f32(1 / 2); var o: Out; o.pos = r + vec4<f32>(x); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "two abstract integers",
		},
		{
			name: "implicit_int_to_f32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x: f32 = 1; var o: Out; o.pos = r + vec4<f32>(x); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot assign abstract-int to f32",
		},
		{
			name: "implicit_hex_int_to_f32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x: f32 = 0xff; var o: Out; o.pos = r + vec4<f32>(x); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot assign abstract-int to f32",
		},
		{
			name: "exp_abstract_int_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = exp(1); var o: Out; o.pos = r + vec4<f32>(x); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "exp expects float scalar or vector",
		},
		{
			name: "mix_abstract_int_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = mix(0, 1, 0.5); var o: Out; o.pos = r + vec4<f32>(x); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "mix expects float scalar or vector",
		},
		{
			name: "const_missing_explicit_type",
			wgsl: `
const K = 1;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "requires an explicit concrete scalar type",
		},
		{
			name: "const_binary_expr_forbidden",
			wgsl: `
const K: u32 = 1u + 2u;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "initializer must be a single literal",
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
			wantErr: "initializer must be a single literal",
		},
		{
			name: "const_calls_user_func_forbidden",
			wgsl: `
fn helper() -> f32 { return 1.0; }
const BAD: f32 = helper();
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "initializer must be a single literal",
		},
		{
			name: "i32_overflow_forbidden",
			wgsl: `
const BAD: i32 = 2147483648;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "overflows 32-bit signed range",
		},
		{
			name: "u32_overflow_forbidden",
			wgsl: `
const BAD: u32 = 0x100000000u;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "overflows 32-bit unsigned range",
		},
		{
			name: "unary_minus_u32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = -1u; var o: Out; o.pos = r + vec4<f32>(f32(x)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unary - unsupported for u32",
		},
		{
			name: "array_length_exceeds_max",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var a: array<f32, 257>; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "in 1..256",
		},
		{
			name: "array_of_arrays_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var m: array<array<f32, 2>, 2>; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "arrays of arrays are not supported",
		},
		// --- Mutability, lvalues, taint analysis ---
		{
			name: "assign_to_let_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = 1.0; x = 2.0; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot assign to immutable symbol",
		},
		{
			name: "assign_duplicate_swizzle_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var v = vec2<f32>(1.0); v.xx = vec2<f32>(2.0); var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "duplicate components",
		},
		{
			name: "assign_nested_array_member_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out;
	var arr = array<vec2<f32>, 2>(vec2<f32>(1.0), vec2<f32>(2.0));
	arr[vi].x = 1.0;
	o.pos = r; o.x = arr[0].x; return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "assignment target must be a var, top-level struct field, or local array element",
		},
		{
			name: "flat_tainted_array_index_write",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out;
	var arr = array<f32, 2>(1.0, 2.0);
	arr[vi] = 1.0;
	o.pos = r; o.x = arr[0]; return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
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
	o.x = 3.0; return o;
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
		x = x + 1.0; i = i + 1;
		if (vi == 0u) { break; }
		if (i >= 10) { break; }
	}
	o.x = x; return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		{
			name: "flat_indirect_helper_vertex_index",
			wgsl: `
fn helper(k: u32) -> f32 { return f32(k); }
struct Out { @builtin(position) pos: vec4<f32>, @location(0) @interpolate(flat) x: f32 };
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
	var o: Out; o.pos = r; o.x = helper(vi); return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.x); }`,
			wantErr: "depends on vertex_index",
		},
		// --- Struct roles, DAG cycles, varying rules, uniform misuse ---
		{
			name: "struct_role_conflict_uniform_and_stageio",
			wgsl: `
struct Both { @builtin(position) pos: vec4<f32> };
@group(0) @binding(0) var<uniform> vp: Both;
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Both { var o: Both; o.pos = r; return o; }
@fragment fn fs_t(in: Both) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot serve both roles",
		},
		{
			name: "uniform_struct_field_attr_forbidden",
			wgsl: `
struct Viewport { @align(16) size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(viewport.size, 0.0, 0.0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot carry attributes",
		},
		{
			name: "uniform_whole_value_copy_forbidden",
			wgsl: `
struct Viewport { size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let vp = viewport; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot be stored in local",
		},
		{
			name: "uniform_bool_vec_std140_rejected",
			wgsl: `
struct Viewport { flags: vec2<bool>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r + vec4<f32>(viewport.pad, 0.0, 0.0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unsupported std140 uniform field type vec2<bool>",
		},
		{
			name: "cyclic_struct_dependency_forbidden",
			wgsl: `
struct A { b: B };
struct B { a: A };
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cyclic struct dependency",
		},
		{
			name: "value_struct_field_attr_forbidden",
			wgsl: `
struct Val { @location(0) x: f32 };
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "cannot carry attributes",
		},
		{
			name: "int_varying_requires_flat",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) idx: i32 };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; o.idx = 0; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "requires @interpolate(flat)",
		},
		{
			name: "bool_varying_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32>, @location(0) flag: bool };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; o.flag = true; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "unsupported varying type bool",
		},
		// --- Fragment / Vertex / Texture / Lexer / Parser checks ---
		{
			name: "fragment_reads_pos_z",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(in.pos.z); }`,
			wantErr: "reading @builtin(position).z is forbidden",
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
			name: "vertex_index_must_be_u32",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@builtin(vertex_index) vi: i32, @location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "must be u32",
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
			name: "handle_func_param_forbidden",
			wgsl: `
fn bad(t: texture_2d<f32>) -> f32 { return 0.0; }
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "not supported as a function parameter",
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
			name: "abs_u32_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = abs(1u); var o: Out; o.pos = r + vec4<f32>(f32(x)); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "abs unsupported for u32",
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
			wantErr: "unsupported or undefined function \"pow\"",
		},
		{
			name: "float_modulo_forbidden",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = vec4<f32>(r.x % 2.0); return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "requires concrete integer operands",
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
			name:    "unsupported_global_storage",
			wgsl:    `@group(0) @binding(0) var<storage> x: vec4<f32>;`,
			wantErr: "unsupported global address space \"storage\"",
		},
		{
			name: "missing_hex_float_exponent",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let x = 0x1.2; var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }`,
			wantErr: "missing exponent",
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

	// Texture binding mismatched against a uniform buffer BGL slot must fail closed.
	wrongSlot := `
@group(0) @binding(0) var t: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { var o: Out; o.pos = r; return o; }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(t, vec2<i32>(0, 0), 0); }`
	if _, err := compileTestWGSL(t, wrongSlot); err == nil || !strings.Contains(err.Error(), "missing texture binding in layout") {
		t.Fatalf("expected missing texture binding error, got %v", err)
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
