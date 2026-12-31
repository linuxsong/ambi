package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strconv"
)

const (
	stageVertex   = "vertex"
	stageFragment = "fragment"

	spvDigestFileRel = "internal/gpu/vulkannative/shader_digest_gen.go"
	spvSourceFileRel = "internal/gpu/vulkannative/shaders_spv_linux_gen.go"
	spvDigestPrefix  = "ambi-spv-v1\n"

	dxbcDigestPrefix = "ambi-dxbc-v1\n"

	hlslOutDirRel    = "internal/gen/wgsl2dxbc/testdata/hlsl_sm50"
	hlslManifestRel  = "internal/gen/wgsl2dxbc/testdata/hlsl_manifest.json"
	dxbcManifestRel  = "internal/gen/wgsl2dxbc/testdata/dxbc_manifest.json"
	dxbcOutDirRel    = "internal/gpu/d3d11native/dxbc"
	dxbcDigestGenRel = "internal/gpu/d3d11native/shader_digest_gen.go"
	dxbcEmbedGenRel  = "internal/gpu/d3d11native/shaders_dxbc_gen.go"
)

type resourceKind string

const (
	resKindCBuffer resourceKind = "cbuffer"
	resKindTexture resourceKind = "texture"
	resKindSampler resourceKind = "sampler"
)

// expectedResource describes one exact resource binding from WGSL (set, binding)
// to HLSL/DXBC SM 5.0 flat register slot.
type expectedResource struct {
	Set        uint32       `json:"set"`
	Binding    uint32       `json:"binding"`
	Role       string       `json:"role"`
	Kind       resourceKind `json:"kind"`
	Register   string       `json:"register"` // e.g. "b0", "t1", "t0", "s1"
	BindPoint  uint32       `json:"bind_point"`
	MinCBBytes uint32       `json:"min_cb_bytes,omitempty"`
}

type moduleContract struct {
	Stage     string
	Entry     string
	AttrCount int // vertex shader vec4<f32> input attribute count (locations 0..AttrCount-1)
	Resources []expectedResource
}

func (c moduleContract) canonicalKey() string {
	return c.Stage + ":" + c.Entry
}

func (c moduleContract) hlslFileName() string {
	return c.Stage + "_" + c.Entry + ".hlsl"
}

func (c moduleContract) dxbcFileName() string {
	return c.Stage + "_" + c.Entry + ".dxbc"
}

func (c moduleContract) expectedRegisters() []string {
	regs := make([]string, len(c.Resources))
	for i, r := range c.Resources {
		regs[i] = r.Register
	}
	slices.Sort(regs)
	return regs
}

type pipelineLinkSpec struct {
	Name          string
	VertexEntry   string
	FragmentEntry string
}

var (
	resViewport = expectedResource{
		Set: 0, Binding: 0, Role: "viewport", Kind: resKindCBuffer,
		Register: "b0", BindPoint: 0, MinCBBytes: 16,
	}
	resMaskTex = expectedResource{
		Set: 0, Binding: 1, Role: "mask_tex", Kind: resKindTexture,
		Register: "t1", BindPoint: 1,
	}
	resTex = expectedResource{
		Set: 1, Binding: 0, Role: "tex", Kind: resKindTexture,
		Register: "t0", BindPoint: 0,
	}
	resSamp = expectedResource{
		Set: 1, Binding: 1, Role: "samp", Kind: resKindSampler,
		Register: "s1", BindPoint: 1,
	}
)

var expectedModuleContracts = map[string]moduleContract{
	"vertex:vs_quad": {
		Stage: stageVertex, Entry: "vs_quad", AttrCount: 6,
		Resources: []expectedResource{resViewport},
	},
	"vertex:vs_shadow": {
		Stage: stageVertex, Entry: "vs_shadow", AttrCount: 4,
		Resources: []expectedResource{resViewport},
	},
	"vertex:vs_glyph": {
		Stage: stageVertex, Entry: "vs_glyph", AttrCount: 3,
		Resources: []expectedResource{resViewport},
	},
	"vertex:vs_grad_mask": {
		Stage: stageVertex, Entry: "vs_grad_mask", AttrCount: 5,
		Resources: []expectedResource{resViewport},
	},
	"vertex:vs_image": {
		Stage: stageVertex, Entry: "vs_image", AttrCount: 9,
		Resources: []expectedResource{resViewport},
	},
	"vertex:vs_layer": {
		Stage: stageVertex, Entry: "vs_layer", AttrCount: 5,
		Resources: []expectedResource{resViewport},
	},
	"fragment:fs_atlas": {
		Stage: stageFragment, Entry: "fs_atlas",
		Resources: []expectedResource{resTex},
	},
	"fragment:fs_quad": {
		Stage: stageFragment, Entry: "fs_quad",
		Resources: []expectedResource{resMaskTex},
	},
	"fragment:fs_shadow": {
		Stage: stageFragment, Entry: "fs_shadow",
		Resources: []expectedResource{resMaskTex},
	},
	"fragment:fs_glyph": {
		Stage: stageFragment, Entry: "fs_glyph",
		Resources: []expectedResource{resMaskTex, resTex},
	},
	"fragment:fs_grad_mask": {
		Stage: stageFragment, Entry: "fs_grad_mask",
		Resources: []expectedResource{resMaskTex, resTex},
	},
	"fragment:fs_image": {
		Stage: stageFragment, Entry: "fs_image",
		Resources: []expectedResource{resMaskTex, resTex, resSamp},
	},
	"fragment:fs_layer": {
		Stage: stageFragment, Entry: "fs_layer",
		Resources: []expectedResource{resMaskTex, resTex, resSamp},
	},
}

var expectedPipelines = []pipelineLinkSpec{
	{Name: "quad", VertexEntry: "vs_quad", FragmentEntry: "fs_quad"},
	{Name: "shadow", VertexEntry: "vs_shadow", FragmentEntry: "fs_shadow"},
	{Name: "glyph", VertexEntry: "vs_glyph", FragmentEntry: "fs_glyph"},
	{Name: "gradMask", VertexEntry: "vs_grad_mask", FragmentEntry: "fs_grad_mask"},
	{Name: "image", VertexEntry: "vs_image", FragmentEntry: "fs_image"},
	{Name: "layer", VertexEntry: "vs_layer", FragmentEntry: "fs_layer"},
	{Name: "atlasCopy", VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas"},
}

func sortedModuleContracts() []moduleContract {
	out := make([]moduleContract, 0, len(expectedModuleContracts))
	for _, c := range expectedModuleContracts {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b moduleContract) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	return out
}

type reflectedBinding struct {
	Set         uint32       `json:"set"`
	Binding     uint32       `json:"binding"`
	Role        string       `json:"role"`
	Kind        resourceKind `json:"kind"`
	Register    string       `json:"register"`
	BindPoint   uint32       `json:"bind_point"`
	ReflectName string       `json:"reflect_name"`
	MinCBBytes  uint32       `json:"min_cb_bytes,omitempty"`
}

type hlslModuleSpec struct {
	Stage      string             `json:"stage"`
	Entry      string             `json:"entry"`
	File       string             `json:"file"`
	SHA256     string             `json:"sha256"`
	Registers  []string           `json:"registers"`
	AttrCount  int                `json:"attr_count,omitempty"`
	Bindings   []reflectedBinding `json:"bindings"`
	ReflectRaw string             `json:"reflect_sha256"`
}

type hlslManifest struct {
	SchemaVersion       int              `json:"schema_version"`
	ExpectedWGSLSHA256  string           `json:"expected_wgsl_sha256"`
	ExpectedSPIRVSHA256 string           `json:"expected_spirv_sha256"`
	SpirvCrossRevision  string           `json:"spirv_cross_revision"`
	SpirvCrossBinarySHA string           `json:"spirv_cross_binary_sha256"`
	ReflectArgs         []string         `json:"reflect_args"`
	HLSLArgs            []string         `json:"hlsl_args"`
	Modules             []hlslModuleSpec `json:"modules"`
}

type dxbcModuleSpec struct {
	Stage         string   `json:"stage"`
	Entry         string   `json:"entry"`
	File          string   `json:"file"`
	Bytes         int      `json:"bytes"`
	SHA256        string   `json:"sha256"`
	Registers     []string `json:"registers"`
	AttrCount     int      `json:"attr_count,omitempty"`
	Deterministic bool     `json:"deterministic"`
	DisasmChecked bool     `json:"disasm_checked"`
}

type dxbcBuildReport struct {
	SchemaVersion       int              `json:"schema_version"`
	ExpectedWGSLSHA256  string           `json:"expected_wgsl_sha256"`
	ExpectedSPIRVSHA256 string           `json:"expected_spirv_sha256"`
	ExpectedDXBCSHA256  string           `json:"expected_dxbc_sha256"`
	CompilerDLLPath     string           `json:"compiler_dll_path"`
	CompilerDLLVersion  string           `json:"compiler_dll_version"`
	CompilerDLLSHA256   string           `json:"compiler_dll_sha256"`
	CompileOptFlags     uint32           `json:"compile_opt_flags"`
	StripFlags          uint32           `json:"strip_flags"`
	Modules             []dxbcModuleSpec `json:"modules"`
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func canonicalSPIRVSHA256(modules []spvModule) string {
	sorted := slices.Clone(modules)
	slices.SortFunc(sorted, func(a, b spvModule) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	h := sha256.New()
	_, _ = h.Write([]byte(spvDigestPrefix))
	var wordBuf [4]byte
	for _, m := range sorted {
		_, _ = h.Write([]byte(m.Stage))
		_, _ = h.Write([]byte{':'})
		_, _ = h.Write([]byte(m.Entry))
		_, _ = h.Write([]byte{'\n'})
		_, _ = h.Write([]byte(strconv.Itoa(len(m.Words))))
		_, _ = h.Write([]byte{'\n'})
		for _, w := range m.Words {
			binary.LittleEndian.PutUint32(wordBuf[:], w)
			_, _ = h.Write(wordBuf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalDXBCSHA256(blobs map[string][]byte) string {
	keys := make([]string, 0, len(blobs))
	for k := range blobs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	_, _ = h.Write([]byte(dxbcDigestPrefix))
	for _, k := range keys {
		data := blobs[k]
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{'\n'})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{'\n'})
		_, _ = h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))
}
