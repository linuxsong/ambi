//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type bindingKind uint8

const (
	bindingBuffer bindingKind = iota + 1
	bindingTexture
	bindingSampler
)

type vkBindingTarget struct {
	group         uint32
	binding       uint32
	kind          bindingKind
	stages        webgpu.ShaderStage
	minSize       uint64
	bufferType    webgpu.BufferBindingType
	textureSample webgpu.TextureSampleType
	samplerType   webgpu.SamplerBindingType
}

type shaderModuleSpec struct {
	// maxVertexEnd bounds firstVertex + vertexCount when non-zero (e.g., 6 for
	// embedded shaders whose corner() lookup indexes a 6-element table).
	maxVertexEnd    uint32
	bindings        []vkBindingTarget
	resolveBindings func(vertexEntry, fragmentEntry string) ([]vkBindingTarget, bool)
	resolveSPIRV    func(stage webgpu.ShaderStage, entry string) ([]uint32, bool)
}

func (s *shaderModuleSpec) activeBindings(vertexEntry, fragmentEntry string) ([]vkBindingTarget, bool) {
	if s.resolveBindings != nil {
		return s.resolveBindings(vertexEntry, fragmentEntry)
	}
	return s.bindings, true
}

func (s *shaderModuleSpec) spirvWords(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
	if s.resolveSPIRV != nil {
		return s.resolveSPIRV(stage, entry)
	}
	return nil, false
}

var (
	ambiSpecOnce sync.Once
	ambiSpecErr  error
	ambiSpecVal  shaderModuleSpec

	testShaderMu sync.RWMutex
	testShaders  map[[32]byte]shaderModuleSpec
)

func initAmbiSpec() {
	if got := embeddedSPIRVSHA256(); got != ExpectedSPIRVSHA256 {
		ambiSpecErr = fmt.Errorf("vulkannative: embedded SPIR-V checksum mismatch: got %s, want %s", got, ExpectedSPIRVSHA256)
		return
	}
	ambiSpecVal = shaderModuleSpec{
		maxVertexEnd:    6,
		resolveBindings: resolveAmbiBindings,
		resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
			for i := range precompiledSPIRVModules {
				m := &precompiledSPIRVModules[i]
				if m.stage == stage && m.entry == entry {
					return m.words, true
				}
			}
			return nil, false
		},
	}
}

func resolveAmbiBindings(vertexEntry, fragmentEntry string) ([]vkBindingTarget, bool) {
	viewport := vkBindingTarget{
		group: 0, binding: 0, kind: bindingBuffer,
		stages: webgpu.ShaderStageVertex, minSize: 16,
		bufferType: webgpu.BufferBindingUniform,
	}
	maskTex := vkBindingTarget{
		group: 0, binding: 1, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	glyphTex := vkBindingTarget{
		group: 1, binding: 0, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	imageTex := vkBindingTarget{
		group: 1, binding: 0, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleFloat,
	}
	imageSamp := vkBindingTarget{
		group: 1, binding: 1, kind: bindingSampler,
		stages:      webgpu.ShaderStageFragment,
		samplerType: webgpu.SamplerBindingFiltering,
	}

	switch {
	case (vertexEntry == "vs_quad" && fragmentEntry == "fs_quad") ||
		(vertexEntry == "vs_shadow" && fragmentEntry == "fs_shadow"):
		return []vkBindingTarget{viewport, maskTex}, true
	case (vertexEntry == "vs_glyph" && fragmentEntry == "fs_glyph") ||
		(vertexEntry == "vs_grad_mask" && fragmentEntry == "fs_grad_mask"):
		return []vkBindingTarget{viewport, maskTex, glyphTex}, true
	case vertexEntry == "vs_glyph" && fragmentEntry == "fs_atlas":
		return []vkBindingTarget{viewport, glyphTex}, true
	case (vertexEntry == "vs_image" && fragmentEntry == "fs_image") ||
		(vertexEntry == "vs_layer" && fragmentEntry == "fs_layer"):
		return []vkBindingTarget{viewport, maskTex, imageTex, imageSamp}, true
	default:
		return nil, false
	}
}

func layoutEntryKind(e webgpu.BindGroupLayoutEntry) bindingKind {
	switch {
	case e.Buffer != webgpu.BufferBindingNone:
		return bindingBuffer
	case e.TextureSample != webgpu.TextureSampleNone:
		return bindingTexture
	case e.Sampler != webgpu.SamplerBindingNone:
		return bindingSampler
	default:
		return 0
	}
}

func lookupPrecompiledShader(wgslCode string) (shaderModuleSpec, error) {
	ambiSpecOnce.Do(initAmbiSpec)
	if ambiSpecErr != nil {
		return shaderModuleSpec{}, ambiSpecErr
	}
	sum := sha256.Sum256([]byte(wgslCode))
	sumHex := hex.EncodeToString(sum[:])
	if sumHex == ExpectedWGSLSHA256 {
		return ambiSpecVal, nil
	}
	testShaderMu.RLock()
	spec, ok := testShaders[sum]
	testShaderMu.RUnlock()
	if ok {
		return spec, nil
	}
	return shaderModuleSpec{}, fmt.Errorf("vulkannative: unsupported WGSL shader source (sha256=%s)", sumHex[:16])
}
