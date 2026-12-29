//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.PresentationBinder = (*PresentationBinder)(nil)

// PresentationBinder implements platform.PresentationBinder for one Win32
// D3D11 surface. It is a comparable pointer type suitable for storage in
// platform.SurfaceTarget.Binder and delivers RawPresentFeedback samples only
// after device locks and surface wait groups have been released.
// Lock order: d.mu -> PresentationBinder.mu; onRaw is never called under mu.
type PresentationBinder struct {
	mu       sync.Mutex
	pending  uint64
	acquired uint64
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
	b.mu.Lock()
	b.pending = submitID
	b.mu.Unlock()
}

// CancelAcquire clears submitID from pending or acquired state without
// disturbing a newer submission installed concurrently.
func (b *PresentationBinder) CancelAcquire(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	b.mu.Lock()
	if b.pending == submitID {
		b.pending = 0
	}
	if b.acquired == submitID {
		b.acquired = 0
	}
	b.mu.Unlock()
}

func (b *PresentationBinder) takePendingAndMarkAcquired() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	id := b.pending
	b.pending = 0
	if id != 0 {
		b.acquired = id
	}
	b.mu.Unlock()
	return id
}

func (b *PresentationBinder) clearAcquired(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	b.mu.Lock()
	if b.acquired == submitID {
		b.acquired = 0
	}
	b.mu.Unlock()
}

func (b *PresentationBinder) takeAcquired(submitID uint64) uint64 {
	if b == nil || submitID == 0 {
		return 0
	}
	b.mu.Lock()
	if b.acquired == submitID {
		b.acquired = 0
		b.mu.Unlock()
		return submitID
	}
	b.mu.Unlock()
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
