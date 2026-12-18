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
	group   uint32
	binding uint32
	kind    bindingKind
	index   uint32
	stages  webgpu.ShaderStage
}

type shaderModuleSpec struct {
	msl               string
	bindings          []metalBindingTarget
	vertexBufferIndex uint32
	required          func(vertexEntry, fragmentEntry string) ([][]webgpu.BindGroupLayoutEntry, bool)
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
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex},
			{group: 0, binding: 1, kind: bindingTexture, index: 0, stages: webgpu.ShaderStageFragment},
			{group: 1, binding: 0, kind: bindingTexture, index: 1, stages: webgpu.ShaderStageFragment},
			{group: 1, binding: 1, kind: bindingSampler, index: 0, stages: webgpu.ShaderStageFragment},
		},
		required: requiredAmbiLayout,
	}
}

func requiredAmbiLayout(vertexEntry, fragmentEntry string) ([][]webgpu.BindGroupLayoutEntry, bool) {
	g0Full := []webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
	}
	g0Viewport := []webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
	}
	g1Tex := []webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
	}
	g1TexSamp := []webgpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
		{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
	}
	switch {
	case (vertexEntry == "vs_quad" && fragmentEntry == "fs_quad") ||
		(vertexEntry == "vs_shadow" && fragmentEntry == "fs_shadow"):
		return [][]webgpu.BindGroupLayoutEntry{g0Full}, true
	case vertexEntry == "vs_glyph" && fragmentEntry == "fs_glyph":
		return [][]webgpu.BindGroupLayoutEntry{g0Full, g1Tex}, true
	case vertexEntry == "vs_glyph" && fragmentEntry == "fs_atlas":
		return [][]webgpu.BindGroupLayoutEntry{g0Viewport, g1Tex}, true
	case (vertexEntry == "vs_image" && fragmentEntry == "fs_image") ||
		(vertexEntry == "vs_layer" && fragmentEntry == "fs_layer"):
		return [][]webgpu.BindGroupLayoutEntry{g0Full, g1TexSamp}, true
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
