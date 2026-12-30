package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedHLSLManifestAndRepoSync(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatalf("findRepoRoot: %v", err)
	}
	if err := checkHLSLSync(root); err != nil {
		t.Fatalf("checkHLSLSync: %v", err)
	}

	if runtime.GOOS == "js" {
		if _, err := findSpirvCross(); err == nil {
			t.Fatal("expected findSpirvCross error on js/wasm")
		}
		if _, err := transpileSPVToHLSL(context.Background(), "spirv-cross", stageVertex, "vs_quad", nil); err == nil {
			t.Fatal("expected transpileSPVToHLSL error on js/wasm")
		}
		return
	}

	if os.Getenv("AMBI_SPIRV_CROSS_TESTS") != "1" {
		return
	}
	bin, err := findSpirvCross()
	if err != nil {
		t.Fatalf("findSpirvCross: %v", err)
	}
	_, sources, err := loadEmbeddedHLSLManifest()
	if err != nil {
		t.Fatalf("loadEmbeddedHLSLManifest: %v", err)
	}
	repo, err := extractSPVFromRepo(os.DirFS(root))
	if err != nil {
		t.Fatalf("extractSPVFromRepo: %v", err)
	}
	for _, mod := range repo.modules {
		got, err := transpileSPVToHLSL(context.Background(), bin, mod.Stage, mod.Entry, mod.Words)
		if err != nil {
			t.Fatalf("transpileSPVToHLSL(%s): %v", mod.canonicalKey(), err)
		}
		want := sources[mod.canonicalKey()]
		if got != want {
			t.Fatalf("%s HLSL drifted from committed asset (len got=%d want=%d)", mod.canonicalKey(), len(got), len(want))
		}
	}
}

func TestValidateHLSLSM50Cases(t *testing.T) {
	validVS := `
// Comment mentioning SV_InstanceID and nagaSamplerHeap should be ignored.
cbuffer Viewport : register(b0) { float2 size; };
uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param) {
    return uint2(0, 0);
}
struct SPIRV_Cross_Input {
    float4 a0 : TEXCOORD0;
    float4 a1 : TEXCOORD1;
    float4 a2 : TEXCOORD2;
    uint vi : SV_VertexID;
};
float4 main(SPIRV_Cross_Input i) : SV_Position { return i.a0; }
`
	if err := validateHLSLSM50(stageVertex, "vs_glyph", validVS); err != nil {
		t.Fatalf("valid vs_glyph (with function param Texture2D and comment) rejected: %v", err)
	}

	cases := []struct {
		name    string
		stage   string
		entry   string
		hlsl    string
		wantErr string
	}{
		{
			name:    "register_space_lower",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "register(b0)", "register(b0, space1)", 1),
			wantErr: "register space",
		},
		{
			name:    "register_space_upper_whitespace",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "register(b0)", "REGISTER ( b0 , SPACE 2 )", 1),
			wantErr: "register space",
		},
		{
			name:    "naga_sampler_heap_case_insensitive",
			stage:   stageFragment,
			entry:   "fs_image",
			hlsl:    "Texture2D<float4> t0 : register(t0); Texture2D<float4> t1 : register(t1); SamplerState NAGASAMPLERHEAP[2048] : register(s1); float4 main() : SV_Target0 { return 0; }",
			wantErr: "nagaSamplerHeap",
		},
		{
			name:    "sampler_array",
			stage:   stageFragment,
			entry:   "fs_image",
			hlsl:    "Texture2D<float4> t0 : register(t0); Texture2D<float4> t1 : register(t1); SamplerState s[4] : register(s1); float4 main() : SV_Target0 { return 0; }",
			wantErr: "SamplerState array",
		},
		{
			name:    "sv_instance_id_case_insensitive",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "SV_VertexID", "sv_instanceid", 1),
			wantErr: "SV_InstanceID",
		},
		{
			name:    "missing_main",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "main(", "vert_entry(", 1),
			wantErr: "missing entry point main(",
		},
		{
			name:    "unbound_indented_sampler",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    validVS + "\n  SamplerState hidden;\n",
			wantErr: "missing register binding",
		},
		{
			name:    "unbound_cbuffer",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    validVS + "\ncbuffer Unbound { float4 v; };\n",
			wantErr: "missing register binding",
		},
		{
			name:    "wrong_register_set",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "register(b0)", "register(b1)", 1),
			wantErr: "register set mismatch",
		},
		{
			name:    "missing_cross_input_struct",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "SPIRV_Cross_Input", "OtherInput", 2),
			wantErr: "missing SPIRV_Cross_Input struct",
		},
		{
			name:    "wrong_vs_attr_count",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "float4 a2 : TEXCOORD2;", "", 1),
			wantErr: "TEXCOORD inputs, want",
		},
		{
			name:    "gap_in_vs_texcoord_indices",
			stage:   stageVertex,
			entry:   "vs_glyph",
			hlsl:    strings.Replace(validVS, "TEXCOORD2", "TEXCOORD3", 1),
			wantErr: "vertex input semantics",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHLSLSM50(tc.stage, tc.entry, tc.hlsl)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err=%v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestExtractSPVFromRepoTamperedDigest(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatalf("findRepoRoot: %v", err)
	}
	realFS := os.DirFS(root)
	digestBytes, err := fs.ReadFile(realFS, spvDigestFileRel)
	if err != nil {
		t.Fatalf("read digest: %v", err)
	}
	spvBytes, err := fs.ReadFile(realFS, spvSourceFileRel)
	if err != nil {
		t.Fatalf("read spv: %v", err)
	}
	const marker = "ExpectedSPIRVSHA256 = \""
	idx := bytes.Index(digestBytes, []byte(marker))
	if idx < 0 || idx+len(marker) >= len(digestBytes) {
		t.Fatalf("missing ExpectedSPIRVSHA256 in %s", spvDigestFileRel)
	}
	tamperedBytes := append([]byte(nil), digestBytes...)
	pos := idx + len(marker)
	if tamperedBytes[pos] == '0' {
		tamperedBytes[pos] = '1'
	} else {
		tamperedBytes[pos] = '0'
	}
	tampered := string(tamperedBytes)
	memFS := fstest.MapFS{
		spvDigestFileRel: &fstest.MapFile{Data: []byte(tampered)},
		spvSourceFileRel: &fstest.MapFile{Data: spvBytes},
	}
	_, err = extractSPVFromRepo(memFS)
	if err == nil || !strings.Contains(err.Error(), "SPIR-V SHA-256 mismatch") {
		t.Fatalf("got err=%v, want SPIR-V SHA-256 mismatch", err)
	}
}
