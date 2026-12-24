package main

import (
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
	pipe := c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0)
	return pipe, nil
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
	pipe := c.createPipeline(format, "vs_t", "fs_t", testStride, false, c.layout0)
	return pipe, nil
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
const USED_INT: i32 = 2;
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
	let b = bitcast<f32>(bitcast<i32>(rect.x));
	let b2 = bitcast<i32>(rect.x);
	let b3 = bitcast<u32>(i);
	let b4 = bitcast<i32>(u);
	let half = arr[u] + arr[i] + b + f32(b2 + i32(b3) + b4);
	let c = vec2<f32>(half, 0.0) < vec2<f32>(1.0, 2.0);
	let c2 = vec2<f32>(half, 0.0) <= vec2<f32>(1.0, 2.0);
	let c3 = vec2<f32>(half, 0.0) > vec2<f32>(1.0, 2.0);
	let c4 = vec2<f32>(half, 0.0) >= vec2<f32>(1.0, 2.0);
	let c5 = vec2<f32>(half, 0.0) == vec2<f32>(1.0, 2.0);
	let c6 = vec2<f32>(half, 0.0) != vec2<f32>(1.0, 2.0);
	let ok = all(c) || any(c2) || all(c3) || all(c4) || all(c5) || all(c6);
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
	return mix(in.flat_v, vec4<f32>(in.v, 0.0, 1.0), sign(in.v.x));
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
		{p.FragmentGLSL, "mix("},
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
			name: "rename_collision",
			wgsl: `
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { let step = 1.0; let w_step = 2.0; var o: Out; o.pos = r + vec4<f32>(step + w_step); return o; }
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
			name: "unterminated_block_comment",
			wgsl: `/* oops`,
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
			name: "unsupported_global_storage",
			wgsl: `@group(0) @binding(0) var<storage> x: vec4<f32>;`,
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

func TestExtractErrors(t *testing.T) {
	if _, err := extractFromSources([]byte("package gpu\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "shaderSource") {
		t.Fatalf("missing shaderSource err = %v", err)
	}
	if _, err := extractFromSources([]byte("package gpu\nconst shaderSource = ``\n"), []byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "ensureLayouts") {
		t.Fatalf("missing ensureLayouts err = %v", err)
	}
}
