//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.PresentationBinder = (*PresentationBinder)(nil)

// PresentationBinder implements platform.PresentationBinder for one Win32
// D3D11 surface. It is a comparable pointer type suitable for storage in
// platform.SurfaceTarget.Binder and delivers RawPresentFeedback samples only
// after device locks and surface wait groups have been released.
type PresentationBinder struct {
	pending  atomic.Uint64
	acquired atomic.Uint64
	onRaw    func(RawPresentFeedback)
}

// NewPresentationBinder constructs a PresentationBinder that forwards raw
// DXGI presentation timing samples to onRaw.
func NewPresentationBinder(onRaw func(RawPresentFeedback)) *PresentationBinder {
	return &PresentationBinder{onRaw: onRaw}
}

// PrepareAcquire records submitID for the immediately following CurrentTexture
// call. Passing zero clears any unconsumed pending binding.
func (b *PresentationBinder) PrepareAcquire(submitID uint64) {
	if b == nil {
		return
	}
	b.pending.Store(submitID)
}

// CancelAcquire clears submitID from pending or acquired state without
// disturbing a newer submission installed concurrently.
func (b *PresentationBinder) CancelAcquire(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	b.pending.CompareAndSwap(submitID, 0)
	b.acquired.CompareAndSwap(submitID, 0)
}

func (b *PresentationBinder) takePendingAndMarkAcquired() uint64 {
	if b == nil {
		return 0
	}
	id := b.pending.Swap(0)
	if id != 0 {
		b.acquired.Store(id)
	}
	return id
}

func (b *PresentationBinder) clearAcquired(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	b.acquired.CompareAndSwap(submitID, 0)
}

func (b *PresentationBinder) takeAcquired(submitID uint64) uint64 {
	if b == nil || submitID == 0 {
		return 0
	}
	if b.acquired.CompareAndSwap(submitID, 0) {
		return submitID
	}
	return 0
}

func (b *PresentationBinder) emit(samples []RawPresentFeedback) {
	if b == nil || b.onRaw == nil || len(samples) == 0 {
		return
	}
	for i := range samples {
		b.onRaw(samples[i])
	}
}
