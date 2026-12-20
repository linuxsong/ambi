//go:build darwin && arm64 && !ios

package metalnative

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type parsedMSLSlot struct {
	paramName string
	kind      bindingKind
	index     uint32
}

type parsedMSLEntry struct {
	stage      webgpu.ShaderStage
	name       string
	hasStageIn bool
	slots      []parsedMSLSlot
}

var (
	mslEntryHeaderRE = regexp.MustCompile(`(?m)^(vertex|fragment)\s+[A-Za-z0-9_:]+\s+([A-Za-z0-9_]+)\s*\(([\s\S]*?)\)\s*\{`)
	mslSlotAttrRE    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s+\[\[(buffer|texture|sampler)\((\d+)\)\]\]`)
	mslCornerArrayRE = regexp.MustCompile(`struct\s+type_6\s*\{\s*metal::float2\s+inner\[(\d+)\]\s*;\s*\}`)
	mslCornerFuncRE  = regexp.MustCompile(`(?s)metal::float2\s+corner\s*\([^)]*\)\s*\{(.*?)\n\}`)
)

func parseMSLEntryPoints(t *testing.T, src string) map[string]parsedMSLEntry {
	t.Helper()
	matches := mslEntryHeaderRE.FindAllStringSubmatch(src, -1)
	if len(matches) == 0 {
		t.Fatal("failed to parse any vertex/fragment entry points from shader_ambi.metal")
	}
	entries := make(map[string]parsedMSLEntry, len(matches))
	for _, m := range matches {
		stage := webgpu.ShaderStageVertex
		if m[1] == "fragment" {
			stage = webgpu.ShaderStageFragment
		}
		name := m[2]
		params := m[3]
		entry := parsedMSLEntry{
			stage:      stage,
			name:       name,
			hasStageIn: strings.Contains(params, "[[stage_in]]"),
		}
		for _, sm := range mslSlotAttrRE.FindAllStringSubmatch(params, -1) {
			idx, err := strconv.ParseUint(sm[3], 10, 32)
			if err != nil {
				t.Fatalf("entry %s: parse slot index %q: %v", name, sm[3], err)
			}
			var kind bindingKind
			switch sm[2] {
			case "buffer":
				kind = bindingBuffer
			case "texture":
				kind = bindingTexture
			case "sampler":
				kind = bindingSampler
			default:
				t.Fatalf("entry %s: unexpected attribute kind %q", name, sm[2])
			}
			entry.slots = append(entry.slots, parsedMSLSlot{
				paramName: sm[1],
				kind:      kind,
				index:     uint32(idx),
			})
		}
		if _, dup := entries[name]; dup {
			t.Fatalf("duplicate MSL entry point %q", name)
		}
		entries[name] = entry
	}
	return entries
}

func TestMSLBindingsMatchResolveAmbiBindings(t *testing.T) {
	ambiSpecOnce.Do(initAmbiSpec)
	if ambiSpecErr != nil {
		t.Fatalf("initAmbiSpec failed: %v", ambiSpecErr)
	}

	entries := parseMSLEntryPoints(t, ambiMSLSource)

	wantVertex := []string{"vs_glyph", "vs_grad_mask", "vs_image", "vs_layer", "vs_quad", "vs_shadow"}
	wantFragment := []string{"fs_atlas", "fs_glyph", "fs_grad_mask", "fs_image", "fs_layer", "fs_quad", "fs_shadow"}
	var gotVertex, gotFragment []string
	for _, e := range entries {
		if e.stage == webgpu.ShaderStageVertex {
			gotVertex = append(gotVertex, e.name)
		} else {
			gotFragment = append(gotFragment, e.name)
		}
	}
	slices.Sort(gotVertex)
	slices.Sort(gotFragment)
	if !slices.Equal(gotVertex, wantVertex) {
		t.Fatalf("MSL vertex entries = %v, want %v", gotVertex, wantVertex)
	}
	if !slices.Equal(gotFragment, wantFragment) {
		t.Fatalf("MSL fragment entries = %v, want %v", gotFragment, wantFragment)
	}

	wantViewport := metalBindingTarget{
		group: 0, binding: 0, kind: bindingBuffer, index: 0,
		stages: webgpu.ShaderStageVertex, minSize: 16,
		bufferType: webgpu.BufferBindingUniform,
	}
	wantMaskTex := metalBindingTarget{
		group: 0, binding: 1, kind: bindingTexture, index: 0,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	wantGlyphTex := metalBindingTarget{
		group: 1, binding: 0, kind: bindingTexture, index: 1,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	wantImageTex := metalBindingTarget{
		group: 1, binding: 0, kind: bindingTexture, index: 1,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleFloat,
	}
	wantImageSamp := metalBindingTarget{
		group: 1, binding: 1, kind: bindingSampler, index: 0,
		stages:      webgpu.ShaderStageFragment,
		samplerType: webgpu.SamplerBindingFiltering,
	}

	type groupBindingKey struct {
		group   uint32
		binding uint32
	}
	wantParamNames := map[groupBindingKey]string{
		{group: 0, binding: 0}: "viewport",
		{group: 0, binding: 1}: "mask_tex",
		{group: 1, binding: 0}: "tex",
		{group: 1, binding: 1}: "samp",
	}

	pipelines := []struct {
		vs   string
		fs   string
		want []metalBindingTarget
	}{
		{vs: "vs_quad", fs: "fs_quad", want: []metalBindingTarget{wantViewport, wantMaskTex}},
		{vs: "vs_shadow", fs: "fs_shadow", want: []metalBindingTarget{wantViewport, wantMaskTex}},
		{vs: "vs_glyph", fs: "fs_glyph", want: []metalBindingTarget{wantViewport, wantMaskTex, wantGlyphTex}},
		{vs: "vs_grad_mask", fs: "fs_grad_mask", want: []metalBindingTarget{wantViewport, wantMaskTex, wantGlyphTex}},
		{vs: "vs_glyph", fs: "fs_atlas", want: []metalBindingTarget{wantViewport, wantGlyphTex}},
		{vs: "vs_image", fs: "fs_image", want: []metalBindingTarget{wantViewport, wantMaskTex, wantImageTex, wantImageSamp}},
		{vs: "vs_layer", fs: "fs_layer", want: []metalBindingTarget{wantViewport, wantMaskTex, wantImageTex, wantImageSamp}},
	}

	type stageSlotKey struct {
		stage webgpu.ShaderStage
		kind  bindingKind
		index uint32
	}

	sortTargets := func(in []metalBindingTarget) []metalBindingTarget {
		out := slices.Clone(in)
		slices.SortFunc(out, func(a, b metalBindingTarget) int {
			if a.group != b.group {
				return int(a.group) - int(b.group)
			}
			return int(a.binding) - int(b.binding)
		})
		return out
	}

	for _, tc := range pipelines {
		vsName, fsName := tc.vs, tc.fs
		t.Run(vsName+"_"+fsName, func(t *testing.T) {
			vsEntry, ok := entries[vsName]
			if !ok || vsEntry.stage != webgpu.ShaderStageVertex {
				t.Fatalf("missing vertex entry %q in MSL", vsName)
			}
			fsEntry, ok := entries[fsName]
			if !ok || fsEntry.stage != webgpu.ShaderStageFragment {
				t.Fatalf("missing fragment entry %q in MSL", fsName)
			}

			// Verify vertexBufferIndex never collides with any uniform/storage buffer slot in the vertex shader.
			if vsEntry.hasStageIn {
				for _, s := range vsEntry.slots {
					if s.kind == bindingBuffer && s.index == ambiSpecVal.vertexBufferIndex {
						t.Fatalf("%s vertexBufferIndex=%d collides with [[buffer(%d)]]", vsName, ambiSpecVal.vertexBufferIndex, s.index)
					}
				}
			}

			mslSlots := make(map[stageSlotKey]string)
			for _, s := range vsEntry.slots {
				k := stageSlotKey{stage: webgpu.ShaderStageVertex, kind: s.kind, index: s.index}
				if _, dup := mslSlots[k]; dup {
					t.Fatalf("%s has duplicate MSL slot %+v", vsName, k)
				}
				mslSlots[k] = s.paramName
			}
			for _, s := range fsEntry.slots {
				k := stageSlotKey{stage: webgpu.ShaderStageFragment, kind: s.kind, index: s.index}
				if _, dup := mslSlots[k]; dup {
					t.Fatalf("%s has duplicate MSL slot %+v", fsName, k)
				}
				mslSlots[k] = s.paramName
			}

			targets, ok := resolveAmbiBindings(vsName, fsName)
			if !ok {
				t.Fatalf("resolveAmbiBindings(%q, %q) returned ok=false", vsName, fsName)
			}

			// Exact full-field golden comparison after canonical (group, binding) sorting.
			gotSorted := sortTargets(targets)
			wantSorted := sortTargets(tc.want)
			if !slices.Equal(gotSorted, wantSorted) {
				t.Fatalf("resolveAmbiBindings(%q, %q)\n got: %+v\nwant: %+v", vsName, fsName, gotSorted, wantSorted)
			}

			goSlots := make(map[stageSlotKey]bool)
			for _, target := range targets {
				if target.stages == 0 {
					t.Fatalf("target %+v has empty stage visibility", target)
				}
				wantName, hasParamName := wantParamNames[groupBindingKey{group: target.group, binding: target.binding}]
				if !hasParamName {
					t.Fatalf("no expected MSL parameter name mapped for @group(%d) @binding(%d)", target.group, target.binding)
				}
				for _, st := range []webgpu.ShaderStage{webgpu.ShaderStageVertex, webgpu.ShaderStageFragment} {
					if target.stages&st == 0 {
						continue
					}
					k := stageSlotKey{stage: st, kind: target.kind, index: target.index}
					if goSlots[k] {
						t.Fatalf("resolveAmbiBindings(%q, %q) collides on Metal slot %+v", vsName, fsName, k)
					}
					goSlots[k] = true
					gotParam, present := mslSlots[k]
					if !present {
						t.Fatalf("resolveAmbiBindings(%q, %q) declares slot %+v absent from shader_ambi.metal", vsName, fsName, k)
					}
					if gotParam != wantName {
						t.Fatalf("(%s, %s) @group(%d) @binding(%d) mapped to MSL param %q, want %q",
							vsName, fsName, target.group, target.binding, gotParam, wantName)
					}
				}
			}

			for k := range mslSlots {
				if !goSlots[k] {
					t.Fatalf("shader_ambi.metal entry (%s, %s) requires slot %+v missing from resolveAmbiBindings", vsName, fsName, k)
				}
			}
		})
	}

	if _, ok := resolveAmbiBindings("vs_quad", "fs_unknown"); ok {
		t.Fatal("resolveAmbiBindings unexpectedly accepted unknown entry pair")
	}
}

func TestMSLCornerBoundsProtectionAndDrawValidation(t *testing.T) {
	ambiSpecOnce.Do(initAmbiSpec)
	if ambiSpecErr != nil {
		t.Fatalf("initAmbiSpec failed: %v", ambiSpecErr)
	}

	arrMatch := mslCornerArrayRE.FindStringSubmatch(ambiMSLSource)
	if len(arrMatch) != 2 {
		t.Fatal("failed to locate corner lookup array struct type_6 in shader_ambi.metal")
	}
	cornerLen, err := strconv.ParseUint(arrMatch[1], 10, 32)
	if err != nil || cornerLen != 6 {
		t.Fatalf("shader_ambi.metal corner table length = %q (err=%v), want 6", arrMatch[1], err)
	}

	fnMatch := mslCornerFuncRE.FindStringSubmatch(ambiMSLSource)
	if len(fnMatch) != 2 {
		t.Fatal("failed to locate corner() function body in shader_ambi.metal")
	}
	body := fnMatch[1]
	hasMSLClamp := strings.Contains(body, "metal::min(") || strings.Contains(body, "metal::clamp(") || strings.Contains(body, "%")
	if !hasMSLClamp {
		// Because offline-generated shader_ambi.metal indexes c.inner[i_1] without
		// MSL bounds clamping, Device.Draw must enforce maxVertexEnd <= cornerLen.
		if ambiSpecVal.maxVertexEnd == 0 || uint64(ambiSpecVal.maxVertexEnd) > cornerLen {
			t.Fatalf("corner() lacks MSL bounds check and ambiSpecVal.maxVertexEnd=%d does not guard length %d",
				ambiSpecVal.maxVertexEnd, cornerLen)
		}
	}

	// Verify runtime Draw enforcement on an actual embedded shader_ambi.metal pipeline.
	const aliasWGSL = "// alias for embedded ambiSpecVal corner-bounds Draw test"
	registerTestShader(t, aliasWGSL, ambiSpecVal)

	cases := []struct {
		name        string
		vertexCount uint32
		firstVertex uint32
		wantFault   bool
	}{
		{name: "ExactLimit6Passes", vertexCount: 6, firstVertex: 0, wantFault: false},
		{name: "ZeroVertexCountNoopPasses", vertexCount: 0, firstVertex: 10, wantFault: false},
		{name: "VertexCount7Rejected", vertexCount: 7, firstVertex: 0, wantFault: true},
		{name: "FirstVertexPlusCount7Rejected", vertexCount: 3, firstVertex: 4, wantFault: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()

			sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: aliasWGSL})
			defer dev.ReleaseShaderModule(sm)

			bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
				EntryCount: 2,
				Entries: [4]webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
					{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
				},
			})
			defer dev.ReleaseBindGroupLayout(bgl0)
			pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
				BindGroupLayoutCount: 1,
				BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl0},
			})
			defer dev.ReleasePipelineLayout(pl)

			pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
				Layout: pl, Module: sm, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
				ArrayStride: 96,
				Attributes: []webgpu.VertexAttribute{
					{Offset: 0, ShaderLocation: 0},
					{Offset: 16, ShaderLocation: 1},
					{Offset: 32, ShaderLocation: 2},
					{Offset: 48, ShaderLocation: 3},
					{Offset: 64, ShaderLocation: 4},
					{Offset: 80, ShaderLocation: 5},
				},
				Format:       webgpu.TextureFormatRGBA8Unorm,
				SourceFactor: webgpu.BlendFactorSourceAlpha,
				WriteMask:    webgpu.ColorWriteAll,
			})
			defer dev.ReleaseRenderPipeline(pipe)

			ubuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
			defer dev.ReleaseBuffer(ubuf)
			vbuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 96})
			defer dev.ReleaseBuffer(vbuf)
			maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageTextureBinding,
				Size:   webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA32Float,
			})
			defer dev.ReleaseTexture(maskTex)
			maskView := dev.CreateTextureView(maskTex)
			defer dev.ReleaseTextureView(maskView)
			bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
				Layout:     bgl0,
				EntryCount: 2,
				Entries: [4]webgpu.BindGroupEntry{
					{Binding: 0, Buffer: ubuf, Size: 16},
					{Binding: 1, TextureView: maskView},
				},
			})
			defer dev.ReleaseBindGroup(bg0)

			rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment,
				Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer dev.ReleaseTexture(rtTex)
			rtView := dev.CreateTextureView(rtTex)
			defer dev.ReleaseTextureView(rtView)

			enc := dev.CreateCommandEncoder()
			rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
				ColorAttachment: webgpu.RenderPassColorAttachment{
					View:           rtView,
					LoadOperation:  webgpu.LoadOperationClear,
					StoreOperation: webgpu.StoreOperationStore,
				},
			})
			dev.SetPipeline(rp, pipe)
			dev.SetBindGroup(rp, 0, bg0)
			dev.SetVertexBuffer(rp, 0, vbuf, 0, 96)
			dev.Draw(rp, tc.vertexCount, 1, tc.firstVertex, 0)
			dev.EndRenderPass(rp)
			cb := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			if cb != 0 {
				dev.Submit(cb)
				dev.ReleaseCommandBuffer(cb)
			}
			dev.WaitIdle()

			gotErr := dev.Fault()
			if tc.wantFault {
				if st, ok := webgpu.StageOf(gotErr); !ok || st != webgpu.StageDevice {
					t.Fatalf("want StageDevice fault for vertexRange [%d,+%d), got (%v, %v, err=%v)",
						tc.firstVertex, tc.vertexCount, st, ok, gotErr)
				}
				if !strings.Contains(gotErr.Error(), fmt.Sprintf("limit %d", cornerLen)) {
					t.Fatalf("unexpected fault message: %v", gotErr)
				}
			} else if gotErr != nil {
				t.Fatalf("unexpected fault: %v", gotErr)
			}
		})
	}
}
