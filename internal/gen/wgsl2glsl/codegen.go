package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/format"
	"io/fs"
	"slices"
	"strings"
)

type generatedAssets struct {
	wgslSHA256 string
	jsBytes    []byte
	goBytes    []byte
	programs   []compiledProgram
}

type uniformFieldMeta struct {
	Name   string `json:"name"`
	Offset int    `json:"offset"`
	Size   int    `json:"size"`
}

type uniformBlockMeta struct {
	Group        int                `json:"group"`
	Binding      int                `json:"binding"`
	BlockName    string             `json:"blockName"`
	BindingPoint int                `json:"bindingPoint"`
	MinByteSize  int                `json:"minByteSize"`
	Fields       []uniformFieldMeta `json:"fields"`
}

type samplerMeta struct {
	Group          int    `json:"group"`
	Binding        int    `json:"binding"`
	SamplerGroup   int    `json:"samplerGroup"`
	SamplerBinding int    `json:"samplerBinding"`
	UniformName    string `json:"uniformName"`
	TextureUnit    int    `json:"textureUnit"`
	NeedsSampler   bool   `json:"needsSampler"`
	Unfilterable   bool   `json:"unfilterable"`
}

type vertexAttribMeta struct {
	Location       int    `json:"location"`
	Name           string `json:"name"`
	WGSLName       string `json:"wgslName"`
	Components     int    `json:"components"`
	ScalarType     string `json:"scalarType"`
	Normalized     bool   `json:"normalized"`
	Offset         int    `json:"offset"`
	Stride         int    `json:"stride"`
	Divisor        int    `json:"divisor"`
	UsedInFragment bool   `json:"usedInFragment"`
}

type fragmentOutputMeta struct {
	Location int    `json:"location"`
	Name     string `json:"name"`
}

type compiledProgram struct {
	Key             string               `json:"key"`
	VertexEntry     string               `json:"vertexEntry"`
	FragmentEntry   string               `json:"fragmentEntry"`
	VertexGLSL      string               `json:"vertexGLSL"`
	FragmentGLSL    string               `json:"fragmentGLSL"`
	FBFlipUniform   string               `json:"fbFlipUniform"`
	UsesFragCoord   bool                 `json:"usesFragCoord"`
	Premultiplied   bool                 `json:"premultiplied"`
	UniformBlocks   []uniformBlockMeta   `json:"uniformBlocks"`
	Samplers        []samplerMeta        `json:"samplers"`
	VertexAttribs   []vertexAttribMeta   `json:"vertexAttribs"`
	FragmentOutputs []fragmentOutputMeta `json:"fragmentOutputs"`
}

func generate(fsys fs.FS) (*generatedAssets, error) {
	repo, err := extractFromFS(fsys)
	if err != nil {
		return nil, err
	}
	return compileRepo(repo)
}

func compileRepo(repo *extractedRepo) (*generatedAssets, error) {
	mod, err := parseModule(repo.shaderSource)
	if err != nil {
		return nil, err
	}
	rm, err := resolveModule(mod)
	if err != nil {
		return nil, err
	}
	cm, err := checkModule(rm)
	if err != nil {
		return nil, err
	}
	texUnits := assignGlobalTextureUnits(cm)
	programs := make([]compiledProgram, 0, len(repo.pipelines))
	seenKeys := make(map[string]bool, len(repo.pipelines))
	for _, ps := range repo.pipelines {
		key := ps.vertexEntry + ":" + ps.fragmentEntry
		if seenKeys[key] {
			return nil, fmt.Errorf("duplicate pipeline key %q", key)
		}
		seenKeys[key] = true
		prog, err := compilePipeline(cm, ps, texUnits)
		if err != nil {
			return nil, err
		}
		programs = append(programs, prog)
	}
	slices.SortFunc(programs, func(a, b compiledProgram) int {
		return strings.Compare(a.Key, b.Key)
	})
	jsBytes, err := renderJSMModule(repo.wgslSHA256, programs)
	if err != nil {
		return nil, err
	}
	jsSum := sha256.Sum256(jsBytes)
	goBytes, err := renderGoFile(repo.wgslSHA256, hex.EncodeToString(jsSum[:]))
	if err != nil {
		return nil, err
	}
	return &generatedAssets{
		wgslSHA256: repo.wgslSHA256,
		jsBytes:    jsBytes,
		goBytes:    goBytes,
		programs:   programs,
	}, nil
}

func assignGlobalTextureUnits(cm *checkedModule) map[[2]int]int {
	var keys [][2]int
	for _, g := range cm.mod.globals {
		if cm.globalTypes[g].kind == tyTexture2D {
			keys = append(keys, [2]int{g.group, g.binding})
		}
	}
	slices.SortFunc(keys, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	units := make(map[[2]int]int, len(keys))
	for i, k := range keys {
		units[k] = i
	}
	return units
}

func compilePipeline(cm *checkedModule, ps pipelineSpec, texUnits map[[2]int]int) (compiledProgram, error) {
	sa, err := analyzePipeline(cm, ps)
	if err != nil {
		return compiledProgram{}, err
	}
	vertGLSL, err := emitVertexGLSL(cm, sa)
	if err != nil {
		return compiledProgram{}, err
	}
	fragGLSL, err := emitFragmentGLSL(cm, sa)
	if err != nil {
		return compiledProgram{}, err
	}
	blocks, err := buildUniformBlocksMeta(cm, ps, sa)
	if err != nil {
		return compiledProgram{}, err
	}
	samplers, err := buildSamplersMeta(cm, ps, sa, texUnits)
	if err != nil {
		return compiledProgram{}, err
	}
	attribs := make([]vertexAttribMeta, len(sa.vsInParams))
	for i, p := range sa.vsInParams {
		loc := sa.vsInLocations[i]
		attribs[i] = vertexAttribMeta{
			Location:       loc,
			Name:           sa.attrGLSL[loc],
			WGSLName:       p.name,
			Components:     4,
			ScalarType:     "f32",
			Normalized:     false,
			Offset:         loc * 16,
			Stride:         int(ps.strideBytes),
			Divisor:        1,
			UsedInFragment: sa.usedInFragment[loc],
		}
	}
	return compiledProgram{
		Key:             ps.vertexEntry + ":" + ps.fragmentEntry,
		VertexEntry:     ps.vertexEntry,
		FragmentEntry:   ps.fragmentEntry,
		VertexGLSL:      vertGLSL,
		FragmentGLSL:    fragGLSL,
		FBFlipUniform:   "u_fb_flip",
		UsesFragCoord:   sa.usesFragCoord,
		Premultiplied:   ps.premultiplied,
		UniformBlocks:   blocks,
		Samplers:        samplers,
		VertexAttribs:   attribs,
		FragmentOutputs: []fragmentOutputMeta{{Location: 0, Name: "_ambi_frag_color"}},
	}, nil
}

func buildUniformBlocksMeta(cm *checkedModule, ps pipelineSpec, sa *stageAnalysis) ([]uniformBlockMeta, error) {
	used := mergeGlobalSets(sa.vsReach, sa.fsReach)
	var out []uniformBlockMeta
	point := 0
	for _, g := range used {
		gt := cm.globalTypes[g]
		if g.addrSpace != "uniform" || gt.kind != tyStruct {
			continue
		}
		fields, byteSize, err := computeStd140Layout(cm, gt.structDecl)
		if err != nil {
			return nil, err
		}
		if entry := findBGLEntry(ps.layout, g.group, g.binding); entry == nil || !entry.isUniformBuf {
			return nil, fmt.Errorf("uniform %s missing from layout %s", g.name, ps.layout.label)
		}
		out = append(out, uniformBlockMeta{
			Group:        g.group,
			Binding:      g.binding,
			BlockName:    cm.res.uniformBlockNames[g],
			BindingPoint: point,
			MinByteSize:  byteSize,
			Fields:       fields,
		})
		point++
	}
	return out, nil
}

func computeStd140Layout(cm *checkedModule, sd *structDecl) ([]uniformFieldMeta, int, error) {
	fields := make([]uniformFieldMeta, 0, len(sd.fields))
	offset := 0
	for _, f := range sd.fields {
		ft := cm.fieldTypes[sd][f.name]
		size, align, err := std140SizeAlign(ft)
		if err != nil {
			return nil, 0, err
		}
		if rem := offset % align; rem != 0 {
			offset += align - rem
		}
		fields = append(fields, uniformFieldMeta{Name: cm.res.fieldGLSL[sd][f.name], Offset: offset, Size: size})
		offset += size
	}
	if rem := offset % 16; rem != 0 {
		offset += 16 - rem
	}
	return fields, offset, nil
}

func std140SizeAlign(t *wgslType) (size, align int, err error) {
	switch t.kind {
	case tyF32, tyI32, tyU32:
		return 4, 4, nil
	case tyVec:
		if t.elem.kind == tyBool {
			return 0, 0, fmt.Errorf("unsupported std140 uniform field type %s", t)
		}
		if t.vecLen == 2 {
			return 8, 8, nil
		}
		return t.vecLen * 4, 16, nil
	default:
		return 0, 0, fmt.Errorf("unsupported std140 uniform field type %s", t)
	}
}

func buildSamplersMeta(cm *checkedModule, ps pipelineSpec, sa *stageAnalysis, texUnits map[[2]int]int) ([]samplerMeta, error) {
	used := mergeGlobalSets(sa.vsReach, sa.fsReach)
	texSamplers, err := mergeTexSamplers(sa.vsReach, sa.fsReach)
	if err != nil {
		return nil, err
	}
	var out []samplerMeta
	for _, g := range used {
		if cm.globalTypes[g].kind != tyTexture2D {
			continue
		}
		entry := findBGLEntry(ps.layout, g.group, g.binding)
		if entry == nil || entry.textureSample == "" {
			return nil, fmt.Errorf("texture %s (@group(%d) @binding(%d)) missing texture binding in layout %s", g.name, g.group, g.binding, ps.layout.label)
		}
		sampGlobal, needsSampler := texSamplers[g]
		sampGroup, sampBinding := -1, -1
		if needsSampler {
			sampEntry := findBGLEntry(ps.layout, sampGlobal.group, sampGlobal.binding)
			if sampEntry == nil || !sampEntry.isSampler {
				return nil, fmt.Errorf("sampler %q (@group(%d) @binding(%d)) missing from layout %s", sampGlobal.name, sampGlobal.group, sampGlobal.binding, ps.layout.label)
			}
			sampGroup, sampBinding = sampGlobal.group, sampGlobal.binding
		}
		out = append(out, samplerMeta{
			Group:          g.group,
			Binding:        g.binding,
			SamplerGroup:   sampGroup,
			SamplerBinding: sampBinding,
			UniformName:    cm.res.texUniformNames[g],
			TextureUnit:    texUnits[[2]int{g.group, g.binding}],
			NeedsSampler:   needsSampler,
			Unfilterable:   entry.textureSample == "unfilterable-float",
		})
	}
	slices.SortFunc(out, func(a, b samplerMeta) int {
		if a.Group != b.Group {
			return a.Group - b.Group
		}
		return a.Binding - b.Binding
	})
	return out, nil
}

func mergeTexSamplers(a, b *stageReach) (map[*globalVarDecl]*globalVarDecl, error) {
	out := make(map[*globalVarDecl]*globalVarDecl, len(a.texSamplers)+len(b.texSamplers))
	for _, src := range []map[*globalVarDecl]*globalVarDecl{a.texSamplers, b.texSamplers} {
		for tex, samp := range src {
			if prev, exists := out[tex]; exists && prev != samp {
				return nil, fmt.Errorf("texture %q sampled with conflicting samplers %q and %q", tex.name, prev.name, samp.name)
			}
			out[tex] = samp
		}
	}
	return out, nil
}

func mergeGlobalSets(a, b *stageReach) []*globalVarDecl {
	set := make(map[*globalVarDecl]bool, len(a.globals)+len(b.globals))
	for k := range a.globals {
		set[k] = true
	}
	for k := range b.globals {
		set[k] = true
	}
	out := make([]*globalVarDecl, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b *globalVarDecl) int {
		return strings.Compare(a.name, b.name)
	})
	return out
}

func findBGLEntry(pl pipelineLayoutSpec, group, binding int) *bglEntrySpec {
	if group < 0 || group >= len(pl.groups) {
		return nil
	}
	for i := range pl.groups[group].entries {
		if pl.groups[group].entries[i].binding == binding {
			return &pl.groups[group].entries[i]
		}
	}
	return nil
}

const sha256JSImpl = `const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

export function sha256Hex(utf8String) {
  const bytes = new TextEncoder().encode(utf8String);
  const len = bytes.length;
  const paddedLen = Math.ceil((len + 9) / 64) * 64;
  const padded = new Uint8Array(paddedLen);
  padded.set(bytes);
  padded[len] = 0x80;
  const bitLenHi = Math.floor((len * 8) / 0x100000000);
  const bitLenLo = (len * 8) >>> 0;
  const view = new DataView(padded.buffer);
  view.setUint32(paddedLen - 8, bitLenHi, false);
  view.setUint32(paddedLen - 4, bitLenLo, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);
  const rotr = (v, n) => (v >>> n) | (v << (32 - n));

  for (let off = 0; off < paddedLen; off += 64) {
    for (let i = 0; i < 16; i++) {
      w[i] = view.getUint32(off + i * 4, false);
    }
    for (let i = 16; i < 64; i++) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let a = h0, b = h1, c = h2, d = h3, e = h4, f = h5, g = h6, h = h7;
    for (let i = 0; i < 64; i++) {
      const S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;
      h = g; g = f; f = e; e = (d + temp1) >>> 0;
      d = c; c = b; b = a; a = (temp1 + temp2) >>> 0;
    }
    h0 = (h0 + a) >>> 0; h1 = (h1 + b) >>> 0; h2 = (h2 + c) >>> 0; h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0; h5 = (h5 + f) >>> 0; h6 = (h6 + g) >>> 0; h7 = (h7 + h) >>> 0;
  }
  return [h0, h1, h2, h3, h4, h5, h6, h7].map((x) => x.toString(16).padStart(8, "0")).join("");
}
`

func renderJSMModule(wgslSHA256 string, programs []compiledProgram) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Code generated by internal/gen/wgsl2glsl; DO NOT EDIT.\n")
	b.WriteString("// Zero static external imports.\n")
	b.WriteString("// 5A-2 contract:\n")
	b.WriteString("// 1. Default Framebuffer (Canvas): u_fb_flip = (-1.0, fbHeight); Offscreen FBO: u_fb_flip = (1.0, 0.0).\n")
	b.WriteString("// 2. FBO Y-flip reverses triangle winding; keep gl.disable(gl.CULL_FACE).\n")
	b.WriteString("// 3. unfilterable: true textures (RGBA32F mask_tex, R8 tex) require NEAREST + CLAMP_TO_EDGE.\n\n")
	fmt.Fprintf(&b, "export const EXPECTED_WGSL_SHA256 = %q;\n\n", wgslSHA256)
	b.WriteString(sha256JSImpl)
	b.WriteString("\nexport const PROGRAMS = Object.freeze({\n")
	for i := range programs {
		p := &programs[i]
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("  ", "  ")
		if err := enc.Encode(p); err != nil {
			return nil, fmt.Errorf("marshal program %s: %w", p.Key, err)
		}
		fmt.Fprintf(&b, "  %q: deepFreeze(%s),\n", p.Key, strings.TrimSuffix(buf.String(), "\n"))
	}
	b.WriteString("});\n\n")
	b.WriteString("function deepFreeze(value) {\n")
	b.WriteString("  if (value && typeof value === \"object\") {\n")
	b.WriteString("    Object.freeze(value);\n")
	b.WriteString("    for (const v of Object.values(value)) {\n")
	b.WriteString("      deepFreeze(v);\n")
	b.WriteString("    }\n")
	b.WriteString("  }\n")
	b.WriteString("  return value;\n")
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

func renderGoFile(wgslSHA256, jsSHA256 string) ([]byte, error) {
	raw := fmt.Sprintf(`// Code generated by internal/gen/wgsl2glsl; DO NOT EDIT.

package browser

import _ "embed"

// WebGL2ShadersJS holds the generated ES module containing GLSL ES 3.00 shaders,
// pipeline reflection metadata, and a pure-JS FIPS 180-4 SHA-256 helper.
//
//go:embed js/webgl2_shaders_gen.mjs
var WebGL2ShadersJS string

const (
	// ExpectedWGSLSHA256 is the exact SHA-256 digest of internal/gpu's WGSL
	// shaderSource used to generate WebGL2ShadersJS.
	ExpectedWGSLSHA256 = %q

	// ExpectedWebGL2ShadersJSSHA256 is the exact SHA-256 digest of WebGL2ShadersJS.
	ExpectedWebGL2ShadersJSSHA256 = %q
)
`, wgslSHA256, jsSHA256)
	formatted, err := format.Source([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("format generated go file: %w", err)
	}
	return formatted, nil
}
