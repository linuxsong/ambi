// Package webgputest provides a recording WebGPU device for renderer policy
// tests. It neither rasterizes nor requires a window or native library.
package webgputest

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Call records one method in UI-thread order. Handle is the receiver or new
// resource, Arguments are the other scalar arguments. Descriptor, when set,
// is a value snapshot of the WebGPU descriptor used by the call.
type Call struct {
	Method     string
	Handle     uint64
	Arguments  []uint64
	Descriptor any
	Data       []byte // snapshots the bytes of queue writes
}

type resource struct {
	kind                  string
	size                  uint64
	bufferUsage           webgpu.BufferUsage
	readData              []byte
	mapped                bool
	surface               webgpu.Surface // source of an acquired texture
	current               webgpu.Texture // outstanding acquired image
	configured, abandoned bool
	surfCfg               webgpu.SurfaceConfiguration

	texFormat  webgpu.TextureFormat
	texUsage   webgpu.TextureUsage
	texWidth   uint32
	texHeight  uint32
	texRetired bool
	viewTexRes *resource

	encFinished   bool
	encActivePass webgpu.RenderPassEncoder
	cmdSubmitted  bool

	passEncoder    webgpu.CommandEncoder
	passColorFmt   webgpu.TextureFormat
	passWidth      uint32
	passHeight     uint32
	passVertexBuf  webgpu.Buffer
	passVertexSize uint64

	pipeColorFormat webgpu.TextureFormat
	pipeArrayStride uint64
	pipeNeedsVertex bool

	bglKnown        bool
	bglCount        uint32
	bglEntries      [4]webgpu.BindGroupLayoutEntry
	bindGroupLayout webgpu.BindGroupLayout
	layoutCount     uint32
	layouts         [2]webgpu.BindGroupLayout
	pipelineLayout  webgpu.PipelineLayout
	boundPipeline   webgpu.RenderPipeline
	boundGroups     [2]webgpu.BindGroup
}

// Acquisition scripts CurrentTexture. Optimal and suboptimal always return a
// texture. WithTexture also supplies a discardable handle on other statuses.
type Acquisition struct {
	Status      webgpu.SurfaceStatus
	WithTexture bool
}

// Device is a serial recording device. Its zero value is ready to use. In strict mode it detects native-abort
// call sequences. Handle misuse and unexpected leaks are always violations.
// Fault injection latches Fault independently of validation errors, so tests
// can still detect a bad call made after an expected fault.
type Device struct {
	Strict bool
	// DiscardCalls skips retaining Calls history and copied write payloads while
	// keeping Strict validation and leak checks active.
	DiscardCalls                 bool
	MaxTextureDimension2D        uint32 // zero keeps default unspecified behavior
	FailCreation, FailSubmission int    // one-based absolute call numbers; zero disables injection
	Creations, Submissions       int
	Acquisitions                 []Acquisition
	PresentStatus                webgpu.SurfaceStatus // zero defaults to optimal
	SurfaceFormats               []webgpu.TextureFormat
	SurfaceColorSpaces           []webgpu.SurfaceColorSpace
	ConfigureSurfaceColorHook    func(webgpu.Surface, webgpu.SurfaceConfiguration) error
	DeferredReads                bool // complete mapped reads on Flush, loss or close
	Calls                        []Call
	Violations                   []error
	// Abandoned records the only resources exempt from the leak check: a surface
	// with its outstanding texture after loss or failed presentation.
	Abandoned map[webgpu.Surface]webgpu.Texture

	next                  uint64
	live                  map[uint64]*resource
	fault                 error
	lost, closing, closed bool
	pending               []pendingRead
}

var _ webgpu.Device = (*Device)(nil)

// New returns an empty recording device.
func New() *Device {
	return &Device{}
}

func (d *Device) record(method string, handle uint64, arguments ...uint64) {
	if d.DiscardCalls {
		return
	}
	d.Calls = append(d.Calls, Call{Method: method, Handle: handle, Arguments: arguments})
}

func (d *Device) violation(format string, arguments ...any) {
	err := fmt.Errorf("webgputest: "+format, arguments...)
	d.Violations = append(d.Violations, err)
	d.InjectFault(err)
}

// InjectFault reports the first uncaptured error. Existing resources can
// still be discarded and released after a validation fault.
func (d *Device) InjectFault(err error) {
	if d.fault == nil {
		d.fault = err
	}
}

// LoseDevice fails outstanding reads and marks acquired textures unsafe to discard.
func (d *Device) LoseDevice() {
	d.lost = true
	d.InjectFault(errors.New("webgputest: device lost"))
	for id, r := range d.live {
		if r.current != 0 {
			d.abandon(webgpu.Surface(id), r)
		}
	}
	d.Flush()
}

func (d *Device) abandon(surface webgpu.Surface, r *resource) {
	if d.Abandoned == nil {
		d.Abandoned = make(map[webgpu.Surface]webgpu.Texture)
	}
	r.abandoned = true
	d.Abandoned[surface] = r.current
}

func (d *Device) AdapterInfo() webgpu.AdapterInfo {
	d.record("AdapterInfo", 0)
	return webgpu.AdapterInfo{Name: "webgputest", MaxTextureDimension2D: d.MaxTextureDimension2D}
}

func (d *Device) Fault() error { d.record("Fault", 0); return d.fault }

func (d *Device) DeviceLost() bool { d.record("DeviceLost", 0); return d.lost }

func (d *Device) WaitIdle() { d.record("WaitIdle", 0) }

func (d *Device) allocate(kind string) uint64 {
	if d.live == nil {
		d.live = make(map[uint64]*resource)
	}
	d.next++
	d.live[d.next] = &resource{kind: kind}
	return d.next
}

// create counts API calls that return a newly owned handle. An injected
// validation failure returns an owned error object and records a fault, as
// native Finish does for an invalid encoding.
func (d *Device) create(method, kind string, descriptor any, arguments ...uint64) uint64 {
	d.Creations++
	var handle uint64
	switch {
	case d.closed || d.closing:
		d.violation("%s after Close", method)
	default:
		handle = d.allocate(kind)
		if d.Creations == d.FailCreation {
			d.InjectFault(fmt.Errorf("webgputest: injected %s failure", method))
		}
	}
	d.record(method, handle, arguments...)
	if !d.DiscardCalls {
		d.Calls[len(d.Calls)-1].Descriptor = descriptor
	}
	return handle
}

func (d *Device) require(handle uint64, kind string) *resource {
	r := d.live[handle]
	if r == nil || r.kind != kind || d.closed {
		d.violation("invalid or released %s handle %d", kind, handle)
		return nil
	}
	if d.Strict && (r.abandoned || (r.surface != 0 && d.Abandoned[r.surface] == webgpu.Texture(handle))) {
		d.violation("use of abandoned %s handle %d", kind, handle)
		return nil
	}
	return r
}

func (d *Device) isViewRetired(v *resource) bool {
	return v.texRetired || (v.viewTexRes != nil && v.viewTexRes.texRetired)
}

func (d *Device) release(handle uint64, kind string) {
	d.record("Release"+kind, handle)
	if d.require(handle, kind) != nil {
		delete(d.live, handle)
	}
}

// Close completes every pending read with an error and checks all remaining
// caller-owned handles. Errors are reported in ascending handle order.
func (d *Device) Close() {
	if d.closed || d.closing {
		return
	}
	d.record("Close", 0)
	d.closing = true
	d.Flush()
	d.closed = true
	for _, id := range slices.Sorted(maps.Keys(d.live)) {
		r := d.live[id]
		if r.abandoned || (r.surface != 0 && d.Abandoned[r.surface] == webgpu.Texture(id)) {
			continue
		}
		d.violation("leaked %s handle %d", r.kind, id)
	}
}
