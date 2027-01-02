package webgpu

// WholeSize denotes the remaining bytes of a buffer.
const WholeSize = ^uint64(0)

type BufferUsage uint64

const (
	BufferUsageMapRead         BufferUsage = 0x01
	BufferUsageCopyDestination BufferUsage = 0x08
	BufferUsageVertex          BufferUsage = 0x20
	BufferUsageUniform         BufferUsage = 0x40
	BufferUsageStorage         BufferUsage = 0x80
)

type TextureUsage uint64

const (
	TextureUsageCopySource       TextureUsage = 0x01
	TextureUsageCopyDestination  TextureUsage = 0x02
	TextureUsageTextureBinding   TextureUsage = 0x04
	TextureUsageRenderAttachment TextureUsage = 0x10
)

type ColorWriteMask uint64

const ColorWriteAll ColorWriteMask = 0x0f

type ShaderStage uint64

const (
	ShaderStageVertex   ShaderStage = 0x01
	ShaderStageFragment ShaderStage = 0x02
)

type BufferBindingType uint8

const (
	BufferBindingNone BufferBindingType = iota
	BufferBindingUniform
	BufferBindingReadOnlyStorage
)

type TextureSampleType uint8

const (
	TextureSampleNone TextureSampleType = iota
	TextureSampleFloat
	TextureSampleUnfilterableFloat
)

type SamplerBindingType uint8

const (
	SamplerBindingNone SamplerBindingType = iota
	SamplerBindingFiltering
)

type TextureFormat uint32

const (
	TextureFormatUndefined TextureFormat = iota
	TextureFormatR8Unorm
	TextureFormatRGBA8Unorm
	TextureFormatBGRA8Unorm
	TextureFormatRGBA32Float
	TextureFormatRGBA16Float
)

type SurfaceStatus uint32

const (
	SurfaceStatusOptimal SurfaceStatus = iota + 1
	SurfaceStatusSuboptimal
	SurfaceStatusTimeout
	SurfaceStatusOutdated
	SurfaceStatusLost
	SurfaceStatusError
	SurfaceStatusOccluded SurfaceStatus = 0x30001
)

type AlphaMode uint8

const (
	AlphaModeAuto AlphaMode = iota
	AlphaModeOpaque
)

// SurfaceColorSpace identifies the presentation color space requested for a
// window surface. The zero value is managed sRGB.
type SurfaceColorSpace uint8

const (
	SurfaceColorSpaceSRGB SurfaceColorSpace = iota
	SurfaceColorSpaceDisplayP3
	SurfaceColorSpaceExtendedLinearSRGB
)

// IsValidSurfaceColorPair reports whether the format can encode the requested
// surface color space. Backends may support a subset of these pairs.
func IsValidSurfaceColorPair(format TextureFormat, cs SurfaceColorSpace) bool {
	switch format {
	case TextureFormatBGRA8Unorm, TextureFormatRGBA8Unorm:
		return cs == SurfaceColorSpaceSRGB || cs == SurfaceColorSpaceDisplayP3
	case TextureFormatRGBA16Float:
		return cs == SurfaceColorSpaceExtendedLinearSRGB
	default:
		return false
	}
}

// String returns the canonical lowercase surface color space name.
func (c SurfaceColorSpace) String() string {
	switch c {
	case SurfaceColorSpaceSRGB:
		return "srgb"
	case SurfaceColorSpaceDisplayP3:
		return "display-p3"
	case SurfaceColorSpaceExtendedLinearSRGB:
		return "extended-linear-srgb"
	default:
		return "unknown"
	}
}

type LoadOperation uint8

const LoadOperationClear LoadOperation = iota

type StoreOperation uint8

const StoreOperationStore StoreOperation = iota

type Backend uint32

// Backend IDs keep the adapter diagnostics printed by the desktop renderer.
const (
	BackendUndefined Backend = 0
	BackendD3D11     Backend = 3
	BackendD3D12     Backend = 4
	BackendMetal     Backend = 5
	BackendVulkan    Backend = 6
)

// String returns the human-readable backend name.
func (b Backend) String() string {
	switch b {
	case BackendD3D11:
		return "D3D11"
	case BackendD3D12:
		return "D3D12"
	case BackendMetal:
		return "Metal"
	case BackendVulkan:
		return "Vulkan"
	default:
		return "unknown"
	}
}

type BlendFactor uint8

const (
	BlendFactorOne BlendFactor = iota
	BlendFactorSourceAlpha
	BlendFactorOneMinusSourceAlpha
)

type BufferDescriptor struct {
	Label string
	Usage BufferUsage
	Size  uint64
}

type Extent3D struct{ Width, Height, DepthOrArrayLayers uint32 }

type Origin3D struct{ X, Y, Z uint32 }

// TextureDescriptor describes a single-sampled 2D texture with one mip level.
type TextureDescriptor struct {
	Label  string
	Usage  TextureUsage
	Size   Extent3D
	Format TextureFormat
}

// SamplerDescriptor describes a clamp-to-edge sampler with nearest mip filtering
// and linear (default) or nearest texel filtering.
type SamplerDescriptor struct {
	Label   string
	Nearest bool
}

type ShaderModuleDescriptor struct{ Label, Code string }

// RenderPipelineDescriptor describes a triangle-list pipeline with one
// instanced vertex buffer of Float32x4 attributes and additive blending.
// Alpha uses One and OneMinusSourceAlpha. Color uses SourceFactor and
// OneMinusSourceAlpha. Layout must be a valid non-zero PipelineLayout.
// When ArrayStride is zero and Attributes is empty, no vertex buffer is bound.
type RenderPipelineDescriptor struct {
	Label                      string
	Layout                     PipelineLayout
	Module                     ShaderModule
	VertexEntry, FragmentEntry string
	ArrayStride                uint64
	Attributes                 []VertexAttribute
	Format                     TextureFormat
	SourceFactor               BlendFactor
	WriteMask                  ColorWriteMask
}

type BindGroupLayoutEntry struct {
	Binding       uint32
	Visibility    ShaderStage
	Buffer        BufferBindingType
	TextureSample TextureSampleType
	Sampler       SamplerBindingType
}

type BindGroupLayoutDescriptor struct {
	Label      string
	EntryCount uint32
	Entries    [4]BindGroupLayoutEntry
}

type PipelineLayoutDescriptor struct {
	Label                string
	BindGroupLayoutCount uint32
	BindGroupLayouts     [2]BindGroupLayout
}

type VertexAttribute struct {
	Offset         uint64
	ShaderLocation uint32
}

type BindGroupDescriptor struct {
	Label      string
	Layout     BindGroupLayout
	EntryCount uint32
	Entries    [4]BindGroupEntry
}

type BindGroupEntry struct {
	Binding      uint32
	Buffer       Buffer
	Offset, Size uint64
	TextureView  TextureView
	Sampler      Sampler
}

type Color struct{ Red, Green, Blue, Alpha float64 }

type RenderPassDescriptor struct {
	Label           string
	ColorAttachment RenderPassColorAttachment
}

type RenderPassColorAttachment struct {
	View           TextureView
	LoadOperation  LoadOperation
	StoreOperation StoreOperation
	ClearValue     Color
}

type TextureCopy struct {
	Texture Texture
	Origin  Origin3D
}

type TextureDataLayout struct {
	Offset                    uint64
	BytesPerRow, RowsPerImage uint32
}

type BufferCopy struct {
	Buffer Buffer
	Layout TextureDataLayout
}

type SurfaceCapabilities struct {
	// A nil Formats slice indicates a failed capabilities query.
	Formats    []TextureFormat
	AlphaModes []AlphaMode
	// ColorSpaces lists supported presentation color spaces. An empty slice
	// means the backend only accepts the zero value (SurfaceColorSpaceSRGB).
	ColorSpaces []SurfaceColorSpace
}

// SurfaceConfiguration uses FIFO presentation.
type SurfaceConfiguration struct {
	Format        TextureFormat
	Usage         TextureUsage
	Width, Height uint32
	AlphaMode     AlphaMode
	ColorSpace    SurfaceColorSpace
}
