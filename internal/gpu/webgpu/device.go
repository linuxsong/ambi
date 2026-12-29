// Package webgpu defines the WebGPU operations used by ambi's renderer.
package webgpu

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/platform"
)

// Handles identify objects of one device. Zero is the absent handle.
type (
	Buffer            uint64
	Texture           uint64
	TextureView       uint64
	Sampler           uint64
	ShaderModule      uint64
	RenderPipeline    uint64
	BindGroupLayout   uint64
	PipelineLayout    uint64
	BindGroup         uint64
	CommandEncoder    uint64
	RenderPassEncoder uint64
	CommandBuffer     uint64
	Surface           uint64
)

// ErrNoAdapter indicates that no compatible adapter is available on the platform backend.
var ErrNoAdapter = errors.New("gpu: no usable GPU adapter")

// ErrSurfaceConfigRejected reports that a surface configuration change (such as
// switching color space) was rejected without poisoning the shared device.
// Backends returning this error without ErrSurfaceConfigRecoveryFailed guarantee
// the prior valid configuration remains active.
var ErrSurfaceConfigRejected = errors.New("gpu: surface configuration rejected")

// ErrSurfaceConfigRecoveryFailed reports that a surface configuration change
// failed and restoring the prior configuration also failed on a healthy device.
// The surface must be treated as needing deferred reconfiguration before the
// next render.
var ErrSurfaceConfigRecoveryFailed = fmt.Errorf("%w: restore failed", ErrSurfaceConfigRejected)

// AdapterType classifies an adapter's hardware or emulation kind.
type AdapterType uint8

const (
	AdapterTypeOther AdapterType = iota
	AdapterTypeDiscrete
	AdapterTypeIntegrated
	AdapterTypeVirtual
	AdapterTypeSoftware
)

// String returns the canonical lowercase adapter type name.
func (t AdapterType) String() string {
	switch t {
	case AdapterTypeDiscrete:
		return "discrete"
	case AdapterTypeIntegrated:
		return "integrated"
	case AdapterTypeVirtual:
		return "virtual"
	case AdapterTypeSoftware:
		return "software"
	default:
		return "other"
	}
}

// AdapterInfo describes the selected adapter.
type AdapterInfo struct {
	Name, Driver, Description string
	Backend                   Backend
	Type                      AdapterType
	Software                  bool
	Virtual                   bool
	VendorID, DeviceID        uint32
	MaxTextureDimension2D     uint32
	WGPUVersion               string
}

// RenderDevice is ambi's drawing and lifecycle subset of WebGPU. All calls run
// on the device's single owning thread (the UI thread in inline mode, or the
// dedicated OS-locked render thread in threaded mode). Creation returns a zero
// handle on immediate failure. Fault reports the first uncaptured error or
// device loss. Uploads consume their data before returning. ReleaseBuffer,
// ReleaseTexture, and ReleaseTextureView drop only the caller's handle
// ownership (callers must not issue further operations on released handles); if
// an object is still referenced by submitted command buffers or an active
// MapRead borrow, the backend must keep the underlying resource alive until
// those submissions and mappings complete. Close releases the device after the
// caller releases its objects.
type RenderDevice interface {
	AdapterInfo() AdapterInfo
	Fault() error
	DeviceLost() bool
	WaitIdle()
	Close()

	CreateBuffer(BufferDescriptor) Buffer
	CreateTexture(TextureDescriptor) Texture
	CreateTextureView(Texture) TextureView
	CreateSampler(SamplerDescriptor) Sampler
	CreateShaderModule(ShaderModuleDescriptor) ShaderModule
	CreateRenderPipeline(RenderPipelineDescriptor) RenderPipeline
	CreateBindGroupLayout(BindGroupLayoutDescriptor) BindGroupLayout
	CreatePipelineLayout(PipelineLayoutDescriptor) PipelineLayout
	CreateBindGroup(BindGroupDescriptor) BindGroup
	ReleaseBuffer(Buffer)
	ReleaseTexture(Texture)
	ReleaseTextureView(TextureView)
	ReleaseSampler(Sampler)
	ReleaseShaderModule(ShaderModule)
	ReleaseRenderPipeline(RenderPipeline)
	ReleaseBindGroupLayout(BindGroupLayout)
	ReleasePipelineLayout(PipelineLayout)
	ReleaseBindGroup(BindGroup)
	ReleaseCommandEncoder(CommandEncoder)
	ReleaseCommandBuffer(CommandBuffer)

	WriteBuffer(buffer Buffer, offset uint64, data []byte)
	WriteTexture(destination TextureCopy, data []byte, layout TextureDataLayout, size Extent3D)
	// A zero command buffer flushes earlier queue writes (D313).
	Submit(CommandBuffer)
	CreateCommandEncoder() CommandEncoder
	CopyTextureToTexture(encoder CommandEncoder, source, destination TextureCopy, size Extent3D)
	CopyTextureToBuffer(encoder CommandEncoder, source TextureCopy, destination BufferCopy, size Extent3D)
	BeginRenderPass(CommandEncoder, RenderPassDescriptor) RenderPassEncoder
	Finish(CommandEncoder) CommandBuffer
	SetPipeline(RenderPassEncoder, RenderPipeline)
	SetBindGroup(pass RenderPassEncoder, index uint32, group BindGroup)
	SetVertexBuffer(pass RenderPassEncoder, slot uint32, buffer Buffer, offset, size uint64)
	SetScissorRect(pass RenderPassEncoder, x, y, width, height uint32)
	Draw(pass RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32)
	EndRenderPass(RenderPassEncoder) // ends and releases the pass

	// MapRead holds the buffer until done returns, even if the caller releases
	// it earlier. It calls done exactly once on the device's owning thread
	// (the UI thread in inline mode, or the locked render thread in threaded
	// mode), with borrowed bytes on success or an error on device loss or
	// close. Callers must copy out of the borrowed slice inside done on that
	// owning thread; in threaded mode, higher layers deliver the copied result
	// asynchronously to the UI thread and must not block the render thread
	// waiting for UI callbacks. Desktop devices complete the callback before
	// MapRead returns; asynchronous backends implementing CallbackPumper may
	// enqueue the completion and deliver it during PollCallbacks on the owning
	// thread without blocking MapRead.
	MapRead(buffer Buffer, offset, size uint64, done func([]byte, error))
}

// SurfaceDevice provides window surface creation, configuration, acquisition,
// and presentation for a RenderDevice.
//
// Submitting or configuring a surface after a fault can abort wgpu-native.
// Present returns Optimal or Suboptimal after presenting the frame, or
// Occluded, Timeout, or Outdated when the frame was not presented and the
// acquired texture can still be safely released by the caller. Lost, Error,
// and unknown statuses are fatal: the acquired texture cannot be safely
// discarded and must be abandoned together with its surface.
type SurfaceDevice interface {
	CreateSurface(platform.SurfaceTarget) (Surface, error)
	SurfaceCapabilities(Surface) SurfaceCapabilities
	ConfigureSurface(Surface, SurfaceConfiguration)
	UnconfigureSurface(Surface)
	CurrentTexture(Surface) (Texture, SurfaceStatus)
	Present(Surface) SurfaceStatus
	ReleaseSurface(Surface)
}

// SurfaceColorConfigurator is an optional extension implemented by
// SurfaceDevice backends that distinguish recoverable per-surface color or
// format rejection from fatal device faults.
type SurfaceColorConfigurator interface {
	ConfigureSurfaceColor(Surface, SurfaceConfiguration) error
}

// Device combines RenderDevice and SurfaceDevice for backends that provide both
// rendering and window surface presentation.
type Device interface {
	RenderDevice
	SurfaceDevice
}

// SubmissionTracker is an optional extension implemented by RenderDevice
// backends that execute command buffers asynchronously and report monotonic
// submission and completion sequence numbers.
type SubmissionTracker interface {
	MaxInFlight() int
	LastSubmittedSeq() uint64
	CompletedSeq() uint64
	// Wakeup returns a single-consumer buffered(1) channel signaled when
	// CompletedSeq advances, a MapRead completion awaits pumping via
	// CallbackPumper.PollCallbacks, a fault/loss occurs, or the device closes.
	// When multiple consumers share one device (for example multiple
	// ReadbackQueues on one Context), a single owner must drain Wakeup and fan
	// out rather than competing on reads from the same channel.
	Wakeup() <-chan struct{}
}

// DeviceEpochProvider is an optional extension implemented by RenderDevice
// backends that expose a monotonic device generation identifier so callers can
// reject completions belonging to a retired device.
type DeviceEpochProvider interface {
	Epoch() uint64
}

// CallbackPumper is an optional extension implemented by asynchronous
// RenderDevice backends whose completions (such as browser GPUBuffer.mapAsync
// callbacks) are queued externally and delivered on the device's single owning
// thread when pumped.
type CallbackPumper interface {
	PollCallbacks() int
}

// SyncMapReadSupport is an optional extension implemented by RenderDevice
// backends that report whether MapRead can invoke its callback synchronously
// before returning. Backends that do not implement this interface default to
// supporting synchronous MapRead.
type SyncMapReadSupport interface {
	SupportsSyncMapRead() bool
}
