package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testHelperEnv = "AMBI_WGSL2METAL_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(testHelperEnv) {
	case "fail":
		_, _ = fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "empty":
		os.Exit(0)
	case "ok":
		fmt.Print("// language: metal2.3\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func makeFakeRepoRoot(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range []string{"internal/gpu/pipeline.go", outMSLRel, outDigestRel} {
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
	return tmp
}

func loadRealRepoAndMSL(t *testing.T) (*extractedRepo, []byte) {
	t.Helper()
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	repo, err := extractFromFS(root.FS())
	if err != nil {
		t.Fatal(err)
	}
	msl, err := root.ReadFile(outMSLRel)
	if err != nil {
		t.Fatal(err)
	}
	return repo, msl
}

func TestWGSL2MetalExtractErrors(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name:    "parse_error",
			src:     "package gpu\nfunc (",
			wantErr: "parse pipeline.go",
		},
		{
			name:    "missing_shader_source",
			src:     "package gpu\n",
			wantErr: "shaderSource not found",
		},
		{
			name:    "non_string_shader_source",
			src:     "package gpu\nconst shaderSource = 123\n",
			wantErr: "not a string literal",
		},
		{
			name:    "missing_ensure_layouts",
			src:     "package gpu\nconst shaderSource = ``\n",
			wantErr: "ensureLayouts function not found",
		},
		{
			name: "bgl_entry_count_mismatch",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	return nil
}`,
			wantErr: "EntryCount=2 != len(Entries)=1",
		},
		{
			name: "bgl_missing_kind",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingNone},
		},
	})
	return nil
}`,
			wantErr: "must specify exactly 1 resource kind, got 0",
		},
		{
			name: "bgl_two_kinds",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	return nil
}`,
			wantErr: "must specify exactly 1 resource kind, got 2",
		},
		{
			name: "bgl_duplicate_binding",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		},
	})
	return nil
}`,
			wantErr: "duplicate bind group layout entry binding=0",
		},
		{
			name: "bgl_unknown_buffer_enum",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingMystery},
		},
	})
	return nil
}`,
			wantErr: "unsupported Buffer binding enum",
		},
		{
			name: "bgl_unknown_texture_enum",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleMystery},
		},
	})
	return nil
}`,
			wantErr: "unsupported TextureSample enum",
		},
		{
			name: "bgl_unknown_sampler_enum",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingMystery},
		},
	})
	return nil
}`,
			wantErr: "unsupported Sampler binding enum",
		},
		{
			name: "bgl_missing_visibility",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Buffer: webgpu.BufferBindingUniform},
		},
	})
	return nil
}`,
			wantErr: "missing non-zero Visibility",
		},
		{
			name: "pl_count_mismatch",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 2,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}`,
			wantErr: "BindGroupLayoutCount=2 != len(BindGroupLayouts)=1",
		},
		{
			name: "missing_entries",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex | webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
		},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}
func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_quad", "fs_quad", quadStride, false, c.layout0)
	return p, nil
}
func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	return c.createPipeline(format, "vs_glyph", "fs_atlas", glyphStride, false, c.layout0), nil
}`,
			wantErr: "want 6 + 7 = 13",
		},
		{
			name: "create_pipeline_wrong_arity",
			src: `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}
func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_quad", "fs_quad", quadStride)
	return p, nil
}
func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) { return 0, nil }`,
			wantErr: "expected 6 args",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := extractFromSource([]byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("extractFromSource(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}

	_, err := uniqueBindings([]pipelineSpec{
		{layout: pipelineLayoutSpec{groups: []bglSpec{{entries: []bglEntrySpec{{binding: 0, kind: resourceBuffer}}}}}},
		{layout: pipelineLayoutSpec{groups: []bglSpec{{entries: []bglEntrySpec{{binding: 0, kind: resourceTexture}}}}}},
	})
	if err == nil || !strings.Contains(err.Error(), "conflicting resource kind") {
		t.Fatalf("expected conflicting resource kind error, got %v", err)
	}
	if _, err := uniqueBindings(nil); err == nil || !strings.Contains(err.Error(), "no resource bindings") {
		t.Fatalf("expected empty bindings error, got %v", err)
	}
}

func TestResolveMetalBindingsErrors(t *testing.T) {
	base := []bindingSpec{
		{group: 0, binding: 0, kind: resourceBuffer},
		{group: 0, binding: 1, kind: resourceTexture},
	}
	if _, _, err := resolveMetalBindings(nil, metalBindingTable); err == nil || !strings.Contains(err.Error(), "no bindings") {
		t.Fatalf("empty bindings err = %v", err)
	}
	if _, _, err := resolveMetalBindings([]bindingSpec{{group: 2, binding: 0, kind: resourceBuffer}}, metalBindingTable); err == nil || !strings.Contains(err.Error(), "unmapped WGSL binding") {
		t.Fatalf("unmapped binding err = %v", err)
	}
	if _, _, err := resolveMetalBindings([]bindingSpec{{group: 0, binding: 0, kind: resourceTexture}}, metalBindingTable); err == nil || !strings.Contains(err.Error(), "kind mismatch") {
		t.Fatalf("kind mismatch err = %v", err)
	}
	reservedTable := map[bindingPair]metalSlot{
		{group: 0, binding: 0}: {kind: resourceBuffer, index: 1},
	}
	if _, _, err := resolveMetalBindings(base[:1], reservedTable); err == nil || !strings.Contains(err.Error(), "reserved instance buffer") {
		t.Fatalf("reserved buffer(1) err = %v", err)
	}
	dupSlotTable := map[bindingPair]metalSlot{
		{group: 0, binding: 0}: {kind: resourceBuffer, index: 0},
		{group: 0, binding: 1}: {kind: resourceBuffer, index: 0},
	}
	if _, _, err := resolveMetalBindings([]bindingSpec{
		{group: 0, binding: 0, kind: resourceBuffer},
		{group: 0, binding: 1, kind: resourceBuffer},
	}, dupSlotTable); err == nil || !strings.Contains(err.Error(), "duplicate Metal slot") {
		t.Fatalf("duplicate Metal slot err = %v", err)
	}
	resolved, _, err := resolveMetalBindings([]bindingSpec{
		{group: 1, binding: 1, kind: resourceSampler},
		{group: 0, binding: 0, kind: resourceBuffer},
	}, metalBindingTable)
	if err != nil {
		t.Fatalf("resolveMetalBindings valid failed: %v", err)
	}
	if got := formatBindingsArg(resolved); got != "0:0=buffer:0,1:1=sampler:0" {
		t.Fatalf("formatBindingsArg = %q", got)
	}
}

func TestValidateMSLStructureErrors(t *testing.T) {
	repo, msl := loadRealRepoAndMSL(t)
	src := string(msl)

	if err := validateMSLStructure(repo, msl, metalBindingTable); err != nil {
		t.Fatalf("real shader_ambi.metal failed validation: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(string) string
		wantErr string
	}{
		{
			name:    "bad_header",
			mutate:  func(s string) string { return strings.Replace(s, mslHeaderLine, "// language: metal2.4", 1) },
			wantErr: "MSL first line",
		},
		{
			name:    "no_entries",
			mutate:  func(string) string { return mslHeaderLine + "\n// empty\n" },
			wantErr: "no vertex/fragment entry points",
		},
		{
			name:    "duplicate_entry",
			mutate:  func(s string) string { return s + "\nfragment void fs_quad() {}\n" },
			wantErr: `duplicate MSL entry point "fs_quad"`,
		},
		{
			name:    "missing_entry",
			mutate:  func(s string) string { return strings.Replace(s, "fs_atlas(", "fs_renamed(", 1) },
			wantErr: `missing fragment entry point "fs_atlas"`,
		},
		{
			name: "stage_mismatch",
			mutate: func(s string) string {
				return strings.Replace(s, "fragment fs_atlasOutput fs_atlas(", "vertex fs_atlasOutput fs_atlas(", 1)
			},
			wantErr: `entry point "fs_atlas" has stage vertex, want fragment`,
		},
		{
			name:    "entry_count_mismatch",
			mutate:  func(s string) string { return s + "\nfragment void fs_extra() {}\n" },
			wantErr: "MSL entry point count = 14, want 13",
		},
		{
			name: "reserved_buffer1_collision",
			mutate: func(s string) string {
				return strings.Replace(s, "viewport [[buffer(0)]]", "viewport [[buffer(1)]]", 1)
			},
			wantErr: "reserved [[buffer(1)]]",
		},
		{
			name: "duplicate_slot_in_entry",
			mutate: func(s string) string {
				return strings.Replace(s, "mask_tex [[texture(0)]]\n, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]", "mask_tex [[texture(0)]]\n, metal::texture2d<float, metal::access::sample> tex [[texture(0)]]", 1)
			},
			wantErr: "duplicate MSL slot texture(0)",
		},
		{
			name: "missing_expected_slot",
			mutate: func(s string) string {
				return strings.Replace(s, "metal::sampler samp [[sampler(0)]]", "metal::sampler samp", 1)
			},
			wantErr: "missing expected MSL slot fragment sampler(0)",
		},
		{
			name: "unexpected_slot_index",
			mutate: func(s string) string {
				return strings.Replace(s, "metal::sampler samp [[sampler(0)]]", "metal::sampler samp [[sampler(2)]]", 1)
			},
			wantErr: "missing expected MSL slot fragment sampler(0)",
		},
		{
			name: "unexpected_extra_slot",
			mutate: func(s string) string {
				return strings.Replace(s, "constant Viewport& viewport [[buffer(0)]]", "constant Viewport& viewport [[buffer(0)]]\n, constant Viewport& extra [[buffer(2)]]", 1)
			},
			wantErr: "unexpected MSL slot vertex buffer(2)",
		},
		{
			name: "missing_corner_fn",
			mutate: func(s string) string {
				return strings.Replace(s, "metal::float2 corner(", "metal::float2 bad_corner(", 1)
			},
			wantErr: "missing corner() lookup function",
		},
		{
			name:    "corner_decl_unrecognized",
			mutate:  func(s string) string { return strings.Replace(s, "type_6 c = type_6 {{", "type_6 c = other {{", 1) },
			wantErr: "corner() lookup table declaration not recognized",
		},
		{
			name:    "corner_struct_missing",
			mutate:  func(s string) string { return strings.Replace(s, "struct type_6 {", "struct type_missing {", 1) },
			wantErr: `corner() table struct "type_6" missing`,
		},
		{
			name: "corner_len_wrong",
			mutate: func(s string) string {
				return strings.Replace(s, "metal::float2 inner[6];", "metal::float2 inner[5];", 1)
			},
			wantErr: "corner() table length = 5, want 6",
		},
		{
			name: "unterminated_block_comment",
			mutate: func(s string) string {
				return s + "\n/* unterminated\n"
			},
			wantErr: "unterminated block comment",
		},
		{
			name: "duplicate_corner_fn",
			mutate: func(s string) string {
				return s + "\nmetal::float2 corner(uint i) {\n    return metal::float2(0.0);\n}\n"
			},
			wantErr: "duplicate corner() lookup function",
		},
		{
			name: "duplicate_struct_name",
			mutate: func(s string) string {
				return s + "\nstruct type_6 {\n    metal::float2 inner[6];\n};\n"
			},
			wantErr: `duplicate struct "type_6"`,
		},
		{
			name: "missing_vertex_stage_in",
			mutate: func(s string) string {
				return strings.Replace(s, "vs_quadInput varyings [[stage_in]]", "vs_quadInput varyings", 1)
			},
			wantErr: `vertex entry point "vs_quad" missing [[stage_in]]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mut := tc.mutate(src)
			if mut == src {
				t.Fatalf("mutation %s made no change", tc.name)
			}
			if err := validateMSLStructure(repo, []byte(mut), metalBindingTable); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateMSLStructure(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}

	t.Run("comment_decoys_and_whitespace_variants_pass", func(t *testing.T) {
		// Append // [[buffer(1)]] to a real entry parameter line so validation
		// must fail if line comments are not stripped.
		decoy := strings.Replace(src,
			", constant Viewport& viewport [[buffer(0)]]",
			", constant Viewport& viewport [[buffer(0)]] // [[buffer(1)]]", 1)
		// Single-line block comment between tokens must collapse to a space.
		decoy = strings.Replace(decoy, "vertex vs_quadOutput vs_quad(", "vertex/*c*/vs_quadOutput vs_quad(", 1)
		decoy += `
/*
fragment void fs_fake() {}
metal::float2 corner(uint i) {
    return metal::float2(0.0);
}
struct type_6 { metal::float2 inner[9]; };
*/
constant char decoy_quote[] = "a /* b \" // c \\";
constant char decoy_char = '\'';
vertex void vs_forward_decl(uint i); // forward decl with semicolon must not swallow next declaration
// trailing comment without newline`
		withSpaces := strings.ReplaceAll(decoy, "[[buffer(0)]]", "[[ buffer ( 0 ) ]]")
		withSpaces = strings.ReplaceAll(withSpaces, "[[texture(0)]]", "[[ texture ( 0 ) ]]")
		withSpaces = strings.ReplaceAll(withSpaces, "[[sampler(0)]]", "[[ sampler ( 0 ) ]]")
		withSpaces = strings.ReplaceAll(withSpaces, "[[stage_in]]", "[[ stage_in ]]")
		if err := validateMSLStructure(repo, []byte(withSpaces), metalBindingTable); err != nil {
			t.Fatalf("comment decoys / whitespace variants unexpectedly rejected: %v", err)
		}
	})

	t.Run("strip_msl_comments_lexical_edges", func(t *testing.T) {
		got, err := stripMSLComments("vertex/*c*/Ret\nconst char* s = \"a /* b \\\" // c \\\\\"; // drop\nconst char q = '\\'';\n// eof")
		if err != nil {
			t.Fatalf("stripMSLComments failed: %v", err)
		}
		want := "vertex Ret\nconst char* s = \"a /* b \\\" // c \\\\\"; \nconst char q = '\\'';\n"
		if got != want {
			t.Fatalf("stripMSLComments:\n got: %q\nwant: %q", got, want)
		}
	})

	t.Run("forward_decl_does_not_swallow_next_entry", func(t *testing.T) {
		mut := strings.Replace(src,
			"vertex vs_quadOutput vs_quad(",
			"vertex vs_quadOutput vs_decl_only(int x);\nvertex vs_quadOutput vs_quad(", 1)
		if err := validateMSLStructure(repo, []byte(mut), metalBindingTable); err != nil {
			t.Fatalf("forward declaration should not swallow vs_quad: %v", err)
		}
	})

	t.Run("block_comment_before_extra_entry_rejected", func(t *testing.T) {
		mut := src + "\n/* doc */ fragment void fs_extra() {}\n"
		if err := validateMSLStructure(repo, []byte(mut), metalBindingTable); err == nil || !strings.Contains(err.Error(), "MSL entry point count = 14, want 13") {
			t.Fatalf("expected leading block-commented extra entry rejection, got %v", err)
		}
	})

	if _, err := assembleAssets(repo, []byte(mslHeaderLine+"\r\n"), metalBindingTable); err == nil || !strings.Contains(err.Error(), "CRLF") {
		t.Fatalf("expected CRLF rejection from assembleAssets, got %v", err)
	}
	if err := validateMSLStructure(repo, msl, map[bindingPair]metalSlot{}); err == nil || !strings.Contains(err.Error(), "unmapped WGSL binding") {
		t.Fatalf("expected unmapped binding error from validateMSLStructure, got %v", err)
	}
}

func TestRunWithOptionsAndDriftErrors(t *testing.T) {
	t.Run("cli_flags_and_positional_args", func(t *testing.T) {
		if err := runCLI([]string{"-h"}, defaultToolRunner()); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp for -h, got %v", err)
		}
		if err := runCLI([]string{"-unknown-flag"}, defaultToolRunner()); err == nil {
			t.Fatal("expected parse error for unknown flag")
		}
		if err := runCLI([]string{"-check", "extra-arg"}, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "unexpected positional argument") {
			t.Fatalf("expected unexpected positional argument error, got %v", err)
		}
		if err := runCLI([]string{"-root", "../../..", "-check"}, defaultToolRunner()); err != nil {
			t.Fatalf("runCLI -check failed: %v", err)
		}
	})

	t.Run("write_root_file_errors_and_cleanup", func(t *testing.T) {
		tmp := t.TempDir()
		root, err := os.OpenRoot(tmp)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()

		if err := writeRootFile(root, "missing-dir/target.metal", []byte("x")); err == nil || !strings.Contains(err.Error(), "create temp") {
			t.Fatalf("expected create temp error for missing parent dir, got %v", err)
		}

		dirTarget := filepath.Join(tmp, "existing-dir")
		if err := os.Mkdir(dirTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeRootFile(root, "existing-dir", []byte("x")); err == nil || !strings.Contains(err.Error(), "rename") {
			t.Fatalf("expected rename error when target is a directory, got %v", err)
		}
		entries, err := os.ReadDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.Contains(e.Name(), ".tmp-") {
				t.Fatalf("leftover temp file after failed rename: %s", e.Name())
			}
		}
	})

	t.Run("invalid_flag_combination", func(t *testing.T) {
		if err := runWithOptions(".", false, true, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "requires -check") {
			t.Fatalf("expected -naga without -check error, got %v", err)
		}
	})

	t.Run("missing_root_dir", func(t *testing.T) {
		if err := runWithOptions(filepath.Join(t.TempDir(), "does-not-exist"), true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "open root") {
			t.Fatalf("expected open root error, got %v", err)
		}
	})

	t.Run("digest_crlf_and_content_drift", func(t *testing.T) {
		tmp := makeFakeRepoRoot(t)
		pipePath := filepath.Join(tmp, "internal", "gpu", "pipeline.go")
		pipeData, err := os.ReadFile(pipePath)
		if err != nil {
			t.Fatal(err)
		}
		mutPipe := strings.Replace(string(pipeData), "const NEAR_PLANE: f32 = 0.001;", "const NEAR_PLANE: f32 = 0.002;", 1)
		if err := os.WriteFile(pipePath, []byte(mutPipe), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "ExpectedWGSLSHA256") {
			t.Fatalf("expected WGSL digest mismatch, got %v", err)
		}
		if err := os.WriteFile(pipePath, pipeData, 0o644); err != nil {
			t.Fatal(err)
		}

		mslPath := filepath.Join(tmp, outMSLRel)
		mslData, err := os.ReadFile(mslPath)
		if err != nil {
			t.Fatal(err)
		}
		crlfMSL := bytes.ReplaceAll(mslData, []byte("\n"), []byte("\r\n"))
		if err := os.WriteFile(mslPath, crlfMSL, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "CRLF") {
			t.Fatalf("expected CRLF rejection, got %v", err)
		}
		if err := os.WriteFile(mslPath, mslData, 0o644); err != nil {
			t.Fatal(err)
		}

		digestPath := filepath.Join(tmp, outDigestRel)
		digestData, err := os.ReadFile(digestPath)
		if err != nil {
			t.Fatal(err)
		}
		const marker = `ExpectedMSLSHA256 = "`
		idx := bytes.Index(digestData, []byte(marker))
		if idx < 0 {
			t.Fatal("ExpectedMSLSHA256 marker missing")
		}
		pos := idx + len(marker)
		repl := "0"
		if digestData[pos] == '0' {
			repl = "1"
		}
		mutDigest := string(digestData[:pos]) + repl + string(digestData[pos+1:])
		if err := os.WriteFile(digestPath, []byte(mutDigest), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "ExpectedMSLSHA256") {
			t.Fatalf("expected MSL digest mismatch, got %v", err)
		}

		if err := os.WriteFile(digestPath, []byte("package metalnative\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "missing ExpectedWGSLSHA256") {
			t.Fatalf("expected missing digest consts error, got %v", err)
		}

		if err := os.WriteFile(digestPath, append(digestData, []byte("\n// tampered\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "is out of date") {
			t.Fatalf("expected digest format/header mismatch, got %v", err)
		}

		// Matching ExpectedMSLSHA256 with structurally invalid MSL must still fail in verifyDigestsAndMetadata.
		badMSL := strings.Replace(string(mslData), "metal::float2 inner[6];", "metal::float2 inner[5];", 1)
		badSum := sha256.Sum256([]byte(badMSL))
		repo, err := extractFromSource(pipeData)
		if err != nil {
			t.Fatal(err)
		}
		badDigest, err := renderDigestGoFile(repo.wgslSHA256, hex.EncodeToString(badSum[:]))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mslPath, []byte(badMSL), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(digestPath, badDigest, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("expected validation failed after matching digest, got %v", err)
		}
	})

	t.Run("injected_runner_generate_and_check_roundtrip", func(t *testing.T) {
		tmp := makeFakeRepoRoot(t)
		_, realMSL := loadRealRepoAndMSL(t)

		failRunner := toolRunner{
			runNaga: func(context.Context, string, string, []resolvedBinding, []stageEntry) ([]byte, error) {
				return nil, errors.New("fake naga exit 1")
			},
		}
		if err := runWithOptions(tmp, true, true, failRunner); err == nil || !strings.Contains(err.Error(), "fake naga exit 1") {
			t.Fatalf("expected naga failure, got %v", err)
		}

		tamperedMSL := append(bytes.Clone(realMSL), []byte("\n// extra comment\n")...)
		driftRunner := toolRunner{
			runNaga: func(context.Context, string, string, []resolvedBinding, []stageEntry) ([]byte, error) {
				return tamperedMSL, nil
			},
		}
		if err := runWithOptions(tmp, true, true, driftRunner); err == nil || !strings.Contains(err.Error(), "is out of date") {
			t.Fatalf("expected verifyAssets mismatch, got %v", err)
		}

		// Write mode updates disk files atomically without leaving .tmp-* leftovers.
		if err := runWithOptions(tmp, false, false, driftRunner); err != nil {
			t.Fatalf("write mode failed: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(tmp, "internal", "gpu", "metalnative"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.Contains(e.Name(), ".tmp-") {
				t.Fatalf("leftover temp file after atomic write: %s", e.Name())
			}
		}
		if err := runWithOptions(tmp, true, true, driftRunner); err != nil {
			t.Fatalf("check -naga after write mode failed: %v", err)
		}
	})
}

func TestFindNagaDriverAndSubprocessErrors(t *testing.T) {
	t.Setenv("AMBI_WGSL2METAL_DRIVER_BIN", "")
	manifestPath := filepath.Join("..", "..", "..", filepath.FromSlash(nagaManifestRel))
	if runtime.GOOS == "js" {
		if _, err := findNagaDriver(manifestPath); err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
			t.Fatalf("expected js/wasm error from findNagaDriver, got %v", err)
		}
		if _, err := findCargoBin(); err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
			t.Fatalf("expected js/wasm error from findCargoBin, got %v", err)
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	dir := t.TempDir()

	t.Setenv("AMBI_CARGO", exe)
	spec, err := findNagaDriver(manifestPath)
	if err != nil {
		t.Fatalf("findNagaDriver failed: %v", err)
	}
	if !slices.Contains(spec.args, "--offline") || !slices.Contains(spec.args, "--locked") {
		t.Fatalf("expected --offline and --locked in args, got %v", spec.args)
	}

	t.Setenv("AMBI_CARGO", filepath.Join(dir, "missing-cargo"))
	if _, err := findCargoBin(); err == nil || !strings.Contains(err.Error(), "AMBI_CARGO") {
		t.Fatalf("expected missing AMBI_CARGO error, got %v", err)
	}

	if _, err := findNagaDriver(filepath.Join(dir, "missing-Cargo.toml")); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing manifest error, got %v", err)
	}

	t.Setenv("AMBI_WGSL2METAL_DRIVER_BIN", dir)
	if _, err := findNagaDriver(manifestPath); err == nil {
		t.Fatal("expected directory AMBI_WGSL2METAL_DRIVER_BIN error")
	}

	t.Setenv("AMBI_WGSL2METAL_DRIVER_BIN", exe)
	t.Setenv(testHelperEnv, "fail")
	if _, err := runNagaDriver(t.Context(), "unused", "", []resolvedBinding{{group: 0, binding: 0, slot: metalSlot{kind: resourceBuffer, index: 0}}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected non-zero driver error, got %v", err)
	}
	t.Setenv(testHelperEnv, "empty")
	if _, err := runNagaDriver(t.Context(), "unused", "", []resolvedBinding{{group: 0, binding: 0, slot: metalSlot{kind: resourceBuffer, index: 0}}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "empty MSL output") {
		t.Fatalf("expected empty output error, got %v", err)
	}
	t.Setenv(testHelperEnv, "ok")
	gotOK, err := runNagaDriver(t.Context(), "unused", "", []resolvedBinding{{group: 0, binding: 0, slot: metalSlot{kind: resourceBuffer, index: 0}}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}})
	if err != nil || string(gotOK) != "// language: metal2.3\n" {
		t.Fatalf("runNagaDriver ok = (%q, %v), want (%q, nil)", string(gotOK), err, "// language: metal2.3\n")
	}
	t.Setenv(testHelperEnv, "")

	env := prependPathEnv([]string{"Path=C:\\bin"}, "C:\\rust\\bin")
	if !strings.HasPrefix(env[0], "Path=C:\\rust\\bin"+string(os.PathListSeparator)+"C:\\bin") {
		t.Fatalf("expected case-insensitive Path merge, got %v", env)
	}
	if envNoPath := prependPathEnv(nil, "/rust/bin"); len(envNoPath) != 1 || envNoPath[0] != "PATH=/rust/bin" {
		t.Fatalf("unexpected PATH append result: %v", envNoPath)
	}

	t.Setenv("AMBI_WGSL2METAL_TARGET_DIR", "/tmp/custom-wgsl2metal-target")
	if got := defaultNagaTargetDir(); got != "/tmp/custom-wgsl2metal-target" {
		t.Fatalf("defaultNagaTargetDir = %q", got)
	}
	t.Setenv("AMBI_WGSL2METAL_TARGET_DIR", "")
	if got := defaultNagaTargetDir(); !strings.Contains(got, "wgsl2metal-naga-target") {
		t.Fatalf("defaultNagaTargetDir fallback = %q", got)
	}
}
