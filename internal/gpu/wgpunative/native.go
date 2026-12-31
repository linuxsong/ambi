//go:build !wasm && !android && !ios

package wgpunative

import "unsafe"

// Mirrors of the wgpu-native v29.0.1.1 C structures (webgpu.h / wgpu.h) for
// LP64 targets and Windows/amd64, which share the same layout. Field
// order, types and padding must match the header exactly; native_layout_test.go
// checks every size, offset and constant against values measured with clang.
// Only C mirrors belong in this file: TestNativeLayoutComplete fails for any
// struct or constant declared here that internal/gen/wgpunative does not measure.
//
// Pointer fields that may reference Go memory use typed or unsafe pointers so
// the garbage collector keeps the referents alive while a descriptor is live.
// Native handles, and addresses that wgpu-native writes back, are uintptr.

// stringView is WGPUStringView passed to wgpu-native.
type stringView struct {
	data   *byte
	length uintptr
}

// nativeStringView is WGPUStringView written by wgpu-native: callback
// arguments and output structs. Its data is a C address that can be a
// non-nil dangling value for an empty string (Rust's empty slice uses 0x1),
// so it is not a Go pointer: the runtime throws "invalid pointer found on
// stack" when it copies a stack holding such a pointer.
type nativeStringView struct {
	data   uintptr
	length uintptr
}

// strlen is WGPU_STRLEN: a stringView length meaning "NUL-terminated".
const strlen = ^uintptr(0)

// chainedStruct is WGPUChainedStruct.
type chainedStruct struct {
	next  unsafe.Pointer
	sType uint32
}

// requestAdapterOptions is WGPURequestAdapterOptions.
type requestAdapterOptions struct {
	nextInChain          unsafe.Pointer
	featureLevel         uint32
	powerPreference      uint32
	forceFallbackAdapter uint32
	backendType          uint32
	compatibleSurface    uintptr
}

// instanceEnumerateAdapterOptions is WGPUInstanceEnumerateAdapterOptions.
type instanceEnumerateAdapterOptions struct {
	nextInChain unsafe.Pointer
	backends    uint64
}

// wgpuLimits is WGPULimits.
type wgpuLimits struct {
	nextInChain                               unsafe.Pointer
	maxTextureDimension1D                     uint32
	maxTextureDimension2D                     uint32
	maxTextureDimension3D                     uint32
	maxTextureArrayLayers                     uint32
	maxBindGroups                             uint32
	maxBindGroupsPlusVertexBuffers            uint32
	maxBindingsPerBindGroup                   uint32
	maxDynamicUniformBuffersPerPipelineLayout uint32
	maxDynamicStorageBuffersPerPipelineLayout uint32
	maxSampledTexturesPerShaderStage          uint32
	maxSamplersPerShaderStage                 uint32
	maxStorageBuffersPerShaderStage           uint32
	maxStorageTexturesPerShaderStage          uint32
	maxUniformBuffersPerShaderStage           uint32
	maxUniformBufferBindingSize               uint64
	maxStorageBufferBindingSize               uint64
	minUniformBufferOffsetAlignment           uint32
	minStorageBufferOffsetAlignment           uint32
	maxVertexBuffers                          uint32
	maxBufferSize                             uint64
	maxVertexAttributes                       uint32
	maxVertexBufferArrayStride                uint32
	maxInterStageShaderVariables              uint32
	maxColorAttachments                       uint32
	maxColorAttachmentBytesPerSample          uint32
	maxComputeWorkgroupStorageSize            uint32
	maxComputeInvocationsPerWorkgroup         uint32
	maxComputeWorkgroupSizeX                  uint32
	maxComputeWorkgroupSizeY                  uint32
	maxComputeWorkgroupSizeZ                  uint32
	maxComputeWorkgroupsPerDimension          uint32
	maxImmediateSize                          uint32
}

// callbackInfo is WGPURequestAdapterCallbackInfo, WGPURequestDeviceCallbackInfo,
// WGPUBufferMapCallbackInfo and WGPUDeviceLostCallbackInfo, which share one
// layout.
type callbackInfo struct {
	nextInChain unsafe.Pointer
	mode        uint32
	callback    uintptr
	userdata1   uintptr
	userdata2   uintptr
}

// uncapturedErrorCallbackInfo is WGPUUncapturedErrorCallbackInfo.
type uncapturedErrorCallbackInfo struct {
	nextInChain unsafe.Pointer
	callback    uintptr
	userdata1   uintptr
	userdata2   uintptr
}

// queueDescriptor is WGPUQueueDescriptor.
type queueDescriptor struct {
	nextInChain unsafe.Pointer
	label       stringView
}

// deviceDescriptor is WGPUDeviceDescriptor.
type deviceDescriptor struct {
	nextInChain                 unsafe.Pointer
	label                       stringView
	requiredFeatureCount        uintptr
	requiredFeatures            unsafe.Pointer
	requiredLimits              unsafe.Pointer
	defaultQueue                queueDescriptor
	deviceLostCallbackInfo      callbackInfo
	uncapturedErrorCallbackInfo uncapturedErrorCallbackInfo
}

// adapterInfo is WGPUAdapterInfo. Its string views are owned by wgpu and
// released with wgpuAdapterInfoFreeMembers.
type adapterInfo struct {
	nextInChain     unsafe.Pointer
	vendor          nativeStringView
	architecture    nativeStringView
	device          nativeStringView
	description     nativeStringView
	backendType     uint32
	adapterType     uint32
	vendorID        uint32
	deviceID        uint32
	subgroupMinSize uint32
	subgroupMaxSize uint32
}

// surfaceDescriptor is WGPUSurfaceDescriptor.
type surfaceDescriptor struct {
	nextInChain unsafe.Pointer
	label       stringView
}

// surfaceSourceMetalLayer is WGPUSurfaceSourceMetalLayer.
type surfaceSourceMetalLayer struct {
	chain chainedStruct
	layer uintptr
}

// surfaceSourceWaylandSurface is WGPUSurfaceSourceWaylandSurface.
type surfaceSourceWaylandSurface struct {
	chain            chainedStruct
	display, surface uintptr
}

// surfaceSourceXlibWindow is WGPUSurfaceSourceXlibWindow.
type surfaceSourceXlibWindow struct {
	chain   chainedStruct
	display uintptr
	window  uint64
}

// surfaceSourceWindowsHWND is WGPUSurfaceSourceWindowsHWND.
type surfaceSourceWindowsHWND struct {
	chain     chainedStruct
	hinstance uintptr
	hwnd      uintptr
}

// surfaceCapabilities is WGPUSurfaceCapabilities. Its arrays are owned by
// wgpu and released with wgpuSurfaceCapabilitiesFreeMembers. Output pointers
// use uintptr because Rust represents empty slices with non-nil dangling
// addresses (such as 0x4 for uint32), which crash the Go runtime if stored
// in a pointer field scanned by the GC.
type surfaceCapabilities struct {
	nextInChain      unsafe.Pointer
	usages           uint64
	formatCount      uintptr
	formats          uintptr
	presentModeCount uintptr
	presentModes     uintptr
	alphaModeCount   uintptr
	alphaModes       uintptr
}

// surfaceConfiguration is WGPUSurfaceConfiguration.
type surfaceConfiguration struct {
	nextInChain     unsafe.Pointer
	device          uintptr
	format          uint32
	usage           uint64
	width           uint32
	height          uint32
	viewFormatCount uintptr
	viewFormats     unsafe.Pointer
	alphaMode       uint32
	presentMode     uint32
}

// surfaceTexture is WGPUSurfaceTexture.
type surfaceTexture struct {
	nextInChain unsafe.Pointer
	texture     uintptr
	status      uint32
}

// bufferDescriptor is WGPUBufferDescriptor.
type bufferDescriptor struct {
	nextInChain      unsafe.Pointer
	label            stringView
	usage            uint64
	size             uint64
	mappedAtCreation uint32
}

// extent3D is WGPUExtent3D.
type extent3D struct {
	width, height, depthOrArrayLayers uint32
}

// origin3D is WGPUOrigin3D.
type origin3D struct {
	x, y, z uint32
}

// textureDescriptor is WGPUTextureDescriptor.
type textureDescriptor struct {
	nextInChain     unsafe.Pointer
	label           stringView
	usage           uint64
	dimension       uint32
	size            extent3D
	format          uint32
	mipLevelCount   uint32
	sampleCount     uint32
	viewFormatCount uintptr
	viewFormats     unsafe.Pointer
}

// samplerDescriptor is WGPUSamplerDescriptor.
type samplerDescriptor struct {
	nextInChain   unsafe.Pointer
	label         stringView
	addressModeU  uint32
	addressModeV  uint32
	addressModeW  uint32
	magFilter     uint32
	minFilter     uint32
	mipmapFilter  uint32
	lodMinClamp   float32
	lodMaxClamp   float32
	compare       uint32
	maxAnisotropy uint16
}

// shaderModuleDescriptor is WGPUShaderModuleDescriptor.
type shaderModuleDescriptor struct {
	nextInChain unsafe.Pointer
	label       stringView
}

// shaderSourceWGSL is WGPUShaderSourceWGSL.
type shaderSourceWGSL struct {
	chain chainedStruct
	code  stringView
}

// vertexAttribute is WGPUVertexAttribute.
type vertexAttribute struct {
	nextInChain    unsafe.Pointer
	format         uint32
	offset         uint64
	shaderLocation uint32
}

// vertexBufferLayout is WGPUVertexBufferLayout.
type vertexBufferLayout struct {
	nextInChain    unsafe.Pointer
	stepMode       uint32
	arrayStride    uint64
	attributeCount uintptr
	attributes     *vertexAttribute
}

// vertexState is WGPUVertexState.
type vertexState struct {
	nextInChain   unsafe.Pointer
	module        uintptr
	entryPoint    stringView
	constantCount uintptr
	constants     unsafe.Pointer
	bufferCount   uintptr
	buffers       *vertexBufferLayout
}

// primitiveState is WGPUPrimitiveState.
type primitiveState struct {
	nextInChain      unsafe.Pointer
	topology         uint32
	stripIndexFormat uint32
	frontFace        uint32
	cullMode         uint32
	unclippedDepth   uint32
}

// multisampleState is WGPUMultisampleState.
type multisampleState struct {
	nextInChain            unsafe.Pointer
	count                  uint32
	mask                   uint32
	alphaToCoverageEnabled uint32
}

// blendComponent is WGPUBlendComponent.
type blendComponent struct {
	operation, srcFactor, dstFactor uint32
}

// blendState is WGPUBlendState.
type blendState struct {
	color, alpha blendComponent
}

// colorTargetState is WGPUColorTargetState.
type colorTargetState struct {
	nextInChain unsafe.Pointer
	format      uint32
	blend       *blendState
	writeMask   uint64
}

// fragmentState is WGPUFragmentState.
type fragmentState struct {
	nextInChain   unsafe.Pointer
	module        uintptr
	entryPoint    stringView
	constantCount uintptr
	constants     unsafe.Pointer
	targetCount   uintptr
	targets       *colorTargetState
}

// renderPipelineDescriptor is WGPURenderPipelineDescriptor.
type renderPipelineDescriptor struct {
	nextInChain  unsafe.Pointer
	label        stringView
	layout       uintptr
	vertex       vertexState
	primitive    primitiveState
	depthStencil unsafe.Pointer
	multisample  multisampleState
	fragment     *fragmentState
}

// bufferBindingLayout is WGPUBufferBindingLayout.
type bufferBindingLayout struct {
	nextInChain      unsafe.Pointer
	bindingType      uint32
	hasDynamicOffset uint32
	minBindingSize   uint64
}

// samplerBindingLayout is WGPUSamplerBindingLayout.
type samplerBindingLayout struct {
	nextInChain unsafe.Pointer
	bindingType uint32
}

// textureBindingLayout is WGPUTextureBindingLayout.
type textureBindingLayout struct {
	nextInChain   unsafe.Pointer
	sampleType    uint32
	viewDimension uint32
	multisampled  uint32
}

// storageTextureBindingLayout is WGPUStorageTextureBindingLayout.
type storageTextureBindingLayout struct {
	nextInChain   unsafe.Pointer
	access        uint32
	format        uint32
	viewDimension uint32
}

// bindGroupLayoutEntry is WGPUBindGroupLayoutEntry.
type bindGroupLayoutEntry struct {
	nextInChain      unsafe.Pointer
	binding          uint32
	visibility       uint64
	bindingArraySize uint32
	buffer           bufferBindingLayout
	sampler          samplerBindingLayout
	texture          textureBindingLayout
	storageTexture   storageTextureBindingLayout
}

// bindGroupLayoutDescriptor is WGPUBindGroupLayoutDescriptor.
type bindGroupLayoutDescriptor struct {
	nextInChain unsafe.Pointer
	label       stringView
	entryCount  uintptr
	entries     *bindGroupLayoutEntry
}

// pipelineLayoutDescriptor is WGPUPipelineLayoutDescriptor.
type pipelineLayoutDescriptor struct {
	nextInChain          unsafe.Pointer
	label                stringView
	bindGroupLayoutCount uintptr
	bindGroupLayouts     *uintptr
	immediateSize        uint32
}

// bindGroupEntry is WGPUBindGroupEntry.
type bindGroupEntry struct {
	nextInChain unsafe.Pointer
	binding     uint32
	buffer      uintptr
	offset      uint64
	size        uint64
	sampler     uintptr
	textureView uintptr
}

// bindGroupDescriptor is WGPUBindGroupDescriptor.
type bindGroupDescriptor struct {
	nextInChain unsafe.Pointer
	label       stringView
	layout      uintptr
	entryCount  uintptr
	entries     *bindGroupEntry
}

// wgpuColor is WGPUColor.
type wgpuColor struct {
	r, g, b, a float64
}

// renderPassColorAttachment is WGPURenderPassColorAttachment.
type renderPassColorAttachment struct {
	nextInChain   unsafe.Pointer
	view          uintptr
	depthSlice    uint32
	resolveTarget uintptr
	loadOp        uint32
	storeOp       uint32
	clearValue    wgpuColor
}

// renderPassDescriptor is WGPURenderPassDescriptor.
type renderPassDescriptor struct {
	nextInChain            unsafe.Pointer
	label                  stringView
	colorAttachmentCount   uintptr
	colorAttachments       *renderPassColorAttachment
	depthStencilAttachment unsafe.Pointer
	occlusionQuerySet      uintptr
	timestampWrites        unsafe.Pointer
}

// texelCopyTextureInfo is WGPUTexelCopyTextureInfo.
type texelCopyTextureInfo struct {
	texture  uintptr
	mipLevel uint32
	origin   origin3D
	aspect   uint32
}

// texelCopyBufferLayout is WGPUTexelCopyBufferLayout.
type texelCopyBufferLayout struct {
	offset       uint64
	bytesPerRow  uint32
	rowsPerImage uint32
}

// texelCopyBufferInfo is WGPUTexelCopyBufferInfo.
type texelCopyBufferInfo struct {
	layout texelCopyBufferLayout
	buffer uintptr
}

// Enum and flag values from webgpu.h / wgpu.h used by this package.
const (
	sTypeShaderSourceWGSL            = 0x02
	sTypeSurfaceSourceMetalLayer     = 0x04
	sTypeSurfaceSourceWindowsHWND    = 0x05
	sTypeSurfaceSourceXlibWindow     = 0x06
	sTypeSurfaceSourceWaylandSurface = 0x07

	callbackModeAllowProcessEvents = 0x02
	callbackModeAllowSpontaneous   = 0x03

	featureLevelCore        = 0x02
	powerPreferenceLowPower = 0x01

	backendUndefined = 0x00
	backendD3D12     = 0x04
	backendMetal     = 0x05
	backendVulkan    = 0x06

	instanceBackendAll    = 0x00
	instanceBackendVulkan = 1 << 0
	instanceBackendMetal  = 1 << 2
	instanceBackendDX12   = 1 << 3

	adapterTypeDiscreteGPU   = 0x01
	adapterTypeIntegratedGPU = 0x02
	adapterTypeCPU           = 0x03
	adapterTypeUnknown       = 0x04

	logLevelOff   = 0x00
	logLevelError = 0x01
	logLevelWarn  = 0x02
	logLevelInfo  = 0x03
	logLevelDebug = 0x04
	logLevelTrace = 0x05

	requestStatusSuccess = 0x01 // RequestAdapter, RequestDevice, MapAsync
	statusSuccess        = 0x01 // WGPUStatus
	errorTypeNoError     = 0x01

	formatR8Unorm     = 0x01
	formatRGBA8Unorm  = 0x16
	formatBGRA8Unorm  = 0x1B
	formatRGBA16Float = 0x28
	formatRGBA32Float = 0x29

	textureUsageCopySrc          = 0x01
	textureUsageCopyDst          = 0x02
	textureUsageTextureBinding   = 0x04
	textureUsageRenderAttachment = 0x10

	bufferUsageMapRead  = 0x01
	bufferUsageCopyDst  = 0x08
	bufferUsageVertex   = 0x20
	bufferUsageUniform  = 0x40
	bufferUsageStorage  = 0x80
	mapModeRead         = 0x01
	textureDimension2D  = 0x02
	textureAspectAll    = 0x01
	depthSliceUndefined = ^uint32(0)
	wholeSize           = ^uint64(0)

	loadOpClear  = 0x02
	storeOpStore = 0x01

	addressModeClampToEdge  = 0x01
	filterModeNearest       = 0x01
	filterModeLinear        = 0x02
	mipmapFilterModeNearest = 0x01

	vertexFormatFloat32x4   = 0x1F
	vertexStepModeInstance  = 0x02
	topologyTriangleList    = 0x04
	frontFaceCCW            = 0x01
	cullModeNone            = 0x01
	blendOpAdd              = 0x01
	blendFactorOne          = 0x02
	blendFactorSrcAlpha     = 0x05
	blendFactorOneMinusSrcA = 0x06
	colorWriteMaskAll       = 0x0F

	shaderStageVertex                  = 0x01
	shaderStageFragment                = 0x02
	bufferBindingTypeUniform           = 0x02
	bufferBindingTypeReadOnlyStorage   = 0x04
	textureSampleTypeFloat             = 0x02
	textureSampleTypeUnfilterableFloat = 0x03
	textureViewDimension2D             = 0x02
	samplerBindingTypeFiltering        = 0x02

	presentModeFifo         = 0x01
	alphaModeAuto           = 0x00
	alphaModeOpaque         = 0x01
	surfaceStatusOptimal    = 0x01
	surfaceStatusSuboptimal = 0x02
	surfaceStatusTimeout    = 0x03
	surfaceStatusOutdated   = 0x04
	surfaceStatusLost       = 0x05
	surfaceStatusError      = 0x06
	surfaceStatusOccluded   = 0x00030001 // wgpu-native extension (Metal)
)

// String copies a borrowed native string view into a Go string. An empty
// view is not dereferenced, whatever its data address.
func (s nativeStringView) String() string {
	if s.data == 0 || s.length == 0 {
		return ""
	}
	data := *(*unsafe.Pointer)(unsafe.Pointer(&s.data))
	n := s.length
	if n == strlen {
		n = 0
		for *(*byte)(unsafe.Add(data, n)) != 0 && n < 1<<16 {
			n++
		}
	}
	if n > 1<<16 {
		n = 1 << 16
	}
	return string(unsafe.Slice((*byte)(data), n))
}

// goString returns a stringView borrowing s's bytes. The caller must keep the
// returned value (or s) alive until the native call returns.
func goString(s string) stringView {
	if s == "" {
		return stringView{}
	}
	return stringView{data: unsafe.StringData(s), length: uintptr(len(s))}
}
