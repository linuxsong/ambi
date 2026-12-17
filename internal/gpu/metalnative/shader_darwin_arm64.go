//go:build darwin && arm64 && !ios

package metalnative

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

//go:embed shader_ambi.metal
var ambiMSLSource string

const (
	ambiWGSLSHA256 = "780c4572fc0a3060b16038c5d8cc80c141398ac824adcf4efe75b16aac377efe"
	ambiMSLSHA256  = "5f16272426a217284aeac28ffed3053d5c2a5f660a8de67a3411961829a4acac"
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
	inferred          func(vertexEntry, fragmentEntry string) ([][]webgpu.BindGroupLayoutEntry, bool)
}

var (
	ambiSpecOnce sync.Once
	ambiSpecErr  error
	ambiSpecVal  shaderModuleSpec

	testShaderMu sync.RWMutex
	testShaders  map[[32]byte]shaderModuleSpec
)

func initAmbiSpec() {
	sum := sha256.Sum256([]byte(ambiMSLSource))
	got := hex.EncodeToString(sum[:])
	if got != ambiMSLSHA256 {
		ambiSpecErr = fmt.Errorf("gpu: embedded shader checksum mismatch: got %s, want %s", got, ambiMSLSHA256)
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
		inferred: inferAmbiLayout,
	}
}

func inferAmbiLayout(vertexEntry, fragmentEntry string) ([][]webgpu.BindGroupLayoutEntry, bool) {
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

func lookupPrecompiledShader(wgslCode string) (shaderModuleSpec, error) {
	ambiSpecOnce.Do(initAmbiSpec)
	if ambiSpecErr != nil {
		return shaderModuleSpec{}, ambiSpecErr
	}
	sum := sha256.Sum256([]byte(wgslCode))
	sumHex := hex.EncodeToString(sum[:])
	if sumHex == ambiWGSLSHA256 {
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
