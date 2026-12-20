//go:build darwin && arm64 && !ios

package metalnative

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

type metalBindingTarget struct {
	group         uint32
	binding       uint32
	kind          bindingKind
	index         uint32
	stages        webgpu.ShaderStage
	minSize       uint64
	bufferType    webgpu.BufferBindingType
	textureSample webgpu.TextureSampleType
	samplerType   webgpu.SamplerBindingType
}

type shaderModuleSpec struct {
	msl               string
	vertexBufferIndex uint32
	// maxVertexEnd bounds firstVertex + vertexCount when non-zero (e.g., 6 for
	// embedded shaders whose corner() lookup indexes a 6-element table without
	// explicit MSL bounds clamping).
	maxVertexEnd    uint32
	bindings        []metalBindingTarget
	resolveBindings func(vertexEntry, fragmentEntry string) ([]metalBindingTarget, bool)
}

func (s *shaderModuleSpec) activeBindings(vertexEntry, fragmentEntry string) ([]metalBindingTarget, bool) {
	if s.resolveBindings != nil {
		return s.resolveBindings(vertexEntry, fragmentEntry)
	}
	return s.bindings, true
}

var (
	ambiSpecOnce sync.Once
	ambiSpecErr  error
	ambiSpecVal  shaderModuleSpec

	testShaderMu sync.RWMutex
	testShaders  map[[32]byte]shaderModuleSpec
)

func initAmbiSpec() {
	if got := EmbeddedMSLSHA256(); got != ExpectedMSLSHA256 {
		ambiSpecErr = fmt.Errorf("gpu: embedded shader checksum mismatch: got %s, want %s", got, ExpectedMSLSHA256)
		return
	}
	ambiSpecVal = shaderModuleSpec{
		msl:               ambiMSLSource,
		vertexBufferIndex: 1,
		maxVertexEnd:      6,
		resolveBindings:   resolveAmbiBindings,
	}
}

func resolveAmbiBindings(vertexEntry, fragmentEntry string) ([]metalBindingTarget, bool) {
	viewport := metalBindingTarget{
		group: 0, binding: 0, kind: bindingBuffer, index: 0,
		stages: webgpu.ShaderStageVertex, minSize: 16,
		bufferType: webgpu.BufferBindingUniform,
	}
	maskTex := metalBindingTarget{
		group: 0, binding: 1, kind: bindingTexture, index: 0,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	glyphTex := metalBindingTarget{
		group: 1, binding: 0, kind: bindingTexture, index: 1,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	imageTex := metalBindingTarget{
		group: 1, binding: 0, kind: bindingTexture, index: 1,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleFloat,
	}
	imageSamp := metalBindingTarget{
		group: 1, binding: 1, kind: bindingSampler, index: 0,
		stages:      webgpu.ShaderStageFragment,
		samplerType: webgpu.SamplerBindingFiltering,
	}

	switch {
	case (vertexEntry == "vs_quad" && fragmentEntry == "fs_quad") ||
		(vertexEntry == "vs_shadow" && fragmentEntry == "fs_shadow"):
		return []metalBindingTarget{viewport, maskTex}, true
	case (vertexEntry == "vs_glyph" && fragmentEntry == "fs_glyph") ||
		(vertexEntry == "vs_grad_mask" && fragmentEntry == "fs_grad_mask"):
		return []metalBindingTarget{viewport, maskTex, glyphTex}, true
	case vertexEntry == "vs_glyph" && fragmentEntry == "fs_atlas":
		return []metalBindingTarget{viewport, glyphTex}, true
	case (vertexEntry == "vs_image" && fragmentEntry == "fs_image") ||
		(vertexEntry == "vs_layer" && fragmentEntry == "fs_layer"):
		return []metalBindingTarget{viewport, maskTex, imageTex, imageSamp}, true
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
	if spec, ok := testShaders[sum]; ok {
		testShaderMu.RUnlock()
		return spec, nil
	}
	testShaderMu.RUnlock()
	return shaderModuleSpec{}, fmt.Errorf("gpu: unsupported WGSL shader source (sha256=%s)", sumHex[:16])
}
