//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const dxbcDigestPrefix = "ambi-dxbc-v1\n"

type bindingKind uint8

const (
	bindingBuffer bindingKind = iota + 1
	bindingTexture
	bindingSampler
)

type bindingExpectation struct {
	group         uint32
	binding       uint32
	kind          bindingKind
	stages        webgpu.ShaderStage
	minSize       uint64
	bufferType    webgpu.BufferBindingType
	textureSample webgpu.TextureSampleType
	samplerType   webgpu.SamplerBindingType
}

type pipelineExpectation struct {
	vertexEntry       string
	fragmentEntry     string
	attrCount         int
	stride            uint64
	minCBBytes        uint64
	usesInstanceIndex bool
	maxVertexEnd      uint32
	isAtlasCopy       bool
	bindings          []bindingExpectation
}

var (
	expectViewport = bindingExpectation{
		group: 0, binding: 0, kind: bindingBuffer,
		stages: webgpu.ShaderStageVertex, minSize: 16,
		bufferType: webgpu.BufferBindingUniform,
	}
	expectMaskTex = bindingExpectation{
		group: 0, binding: 1, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	expectUnfilterableTex = bindingExpectation{
		group: 1, binding: 0, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleUnfilterableFloat,
	}
	expectSampledTex = bindingExpectation{
		group: 1, binding: 0, kind: bindingTexture,
		stages:        webgpu.ShaderStageFragment,
		textureSample: webgpu.TextureSampleFloat,
	}
	expectFilteringSamp = bindingExpectation{
		group: 1, binding: 1, kind: bindingSampler,
		stages:      webgpu.ShaderStageFragment,
		samplerType: webgpu.SamplerBindingFiltering,
	}

	ambiPipelineExpectations = []pipelineExpectation{
		{vertexEntry: "vs_quad", fragmentEntry: "fs_quad", attrCount: 6, stride: 96, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex}},
		{vertexEntry: "vs_shadow", fragmentEntry: "fs_shadow", attrCount: 4, stride: 64, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex}},
		{vertexEntry: "vs_glyph", fragmentEntry: "fs_glyph", attrCount: 3, stride: 48, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex, expectUnfilterableTex}},
		{vertexEntry: "vs_grad_mask", fragmentEntry: "fs_grad_mask", attrCount: 5, stride: 80, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex, expectUnfilterableTex}},
		{vertexEntry: "vs_image", fragmentEntry: "fs_image", attrCount: 6, stride: 96, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex, expectSampledTex, expectFilteringSamp}},
		{vertexEntry: "vs_layer", fragmentEntry: "fs_layer", attrCount: 5, stride: 80, minCBBytes: 16, maxVertexEnd: 6, bindings: []bindingExpectation{expectViewport, expectMaskTex, expectSampledTex, expectFilteringSamp}},
		{vertexEntry: "vs_glyph", fragmentEntry: "fs_atlas", attrCount: 3, stride: 48, minCBBytes: 16, maxVertexEnd: 6, isAtlasCopy: true, bindings: []bindingExpectation{expectViewport, expectUnfilterableTex}},
	}
)

var (
	dxbcVerifyOnce sync.Once
	dxbcVerifyErr  error
)

func verifyEmbeddedDXBCDigest() error {
	dxbcVerifyOnce.Do(func() {
		keys := make([]string, 0, len(precompiledDXBCModules))
		blobs := make(map[string][]byte, len(precompiledDXBCModules))
		for i := range precompiledDXBCModules {
			m := &precompiledDXBCModules[i]
			data, err := fs.ReadFile(embeddedDXBCFS, m.file)
			if err != nil {
				dxbcVerifyErr = fmt.Errorf("d3d11native: read embedded %s: %w", m.file, err)
				return
			}
			k := m.stage + ":" + m.entry
			keys = append(keys, k)
			blobs[k] = data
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
		got := hex.EncodeToString(h.Sum(nil))
		if got != ExpectedDXBCSHA256 {
			dxbcVerifyErr = fmt.Errorf("d3d11native: embedded DXBC checksum mismatch: got %s, want %s", got, ExpectedDXBCSHA256)
		}
	})
	return dxbcVerifyErr
}

func lookupPipelineExpectation(vsEntry, fsEntry string) (pipelineExpectation, bool) {
	for i := range ambiPipelineExpectations {
		p := &ambiPipelineExpectations[i]
		if p.vertexEntry == vsEntry && p.fragmentEntry == fsEntry {
			return *p, true
		}
	}
	return pipelineExpectation{}, false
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

func lookupPrecompiledShader(wgslCode string) error {
	if err := verifyEmbeddedDXBCDigest(); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(wgslCode))
	sumHex := hex.EncodeToString(sum[:])
	if sumHex != ExpectedWGSLSHA256 {
		return fmt.Errorf("d3d11native: unsupported WGSL shader source (sha256=%s)", sumHex[:16])
	}
	return nil
}
