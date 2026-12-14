//go:build darwin && !ios && arm64

package darwin

import (
	"sync/atomic"
	"testing"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarwinShutdownSafetyFinalizeKeepsNativeHandles(t *testing.T) {
	a := &app{}
	var ss platform.ShutdownSafety = a
	ss.MarkRenderThreadAbandoned()
	if !a.renderAbandoned.Load() {
		t.Fatal("MarkRenderThreadAbandoned did not mark app renderAbandoned")
	}

	const (
		fakeView          objc.ID = 0x101
		fakeDelegate      objc.ID = 0x102
		fakeLayer         objc.ID = 0x103
		fakeLayerDelegate objc.ID = 0x104
		fakeNSWindow      objc.ID = 0x105
	)
	var occlusion atomic.Uint64
	metalLayerOcclusions.Store(fakeLayerDelegate, &occlusion)
	defer metalLayerOcclusions.Delete(fakeLayerDelegate)

	w := &window{
		app:            a,
		view:           fakeView,
		delegate:       fakeDelegate,
		layer:          fakeLayer,
		layerDelegate:  fakeLayerDelegate,
		nsWindow:       fakeNSWindow,
		destroyPending: true,
	}
	viewWindows[fakeView] = w
	delegateWindows[fakeDelegate] = w
	defer func() {
		delete(viewWindows, fakeView)
		delete(delegateWindows, fakeDelegate)
	}()

	w.finalize()

	if !w.destroyed {
		t.Fatal("finalize did not mark window destroyed while renderAbandoned")
	}
	if _, ok := viewWindows[fakeView]; ok {
		t.Fatal("finalize did not remove view from viewWindows")
	}
	if _, ok := delegateWindows[fakeDelegate]; ok {
		t.Fatal("finalize did not remove delegate from delegateWindows")
	}
	if w.layer != fakeLayer || w.layerDelegate != fakeLayerDelegate || w.nsWindow != fakeNSWindow {
		t.Fatalf("finalize unexpectedly cleared native handles while renderAbandoned: layer=%v layerDelegate=%v nsWindow=%v",
			w.layer, w.layerDelegate, w.nsWindow)
	}
	if _, ok := metalLayerOcclusions.Load(fakeLayerDelegate); !ok {
		t.Fatal("finalize deleted metalLayerOcclusions entry while renderAbandoned")
	}
}
