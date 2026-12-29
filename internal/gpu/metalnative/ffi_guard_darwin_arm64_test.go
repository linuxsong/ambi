//go:build darwin && arm64 && !ios

package metalnative

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestMetalNativeCompletionCallbacksGuardFFIPanics(t *testing.T) {
	t.Run("CmdBufCompleted", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		d := &Device{
			id:      id,
			epoch:   id,
			closeCh: make(chan struct{}),
		}
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		gate := func(uint64, uint64, uint64, <-chan struct{}) {
			panic("metal-cmdbuf-ffi-boom")
		}
		testCompletionGate.Store(&gate)
		defer testCompletionGate.Store(nil)

		blk := &completionBlockLiteral{devID: id, epoch: id, seq: 1}
		onCmdBufCompleted(blk, 0)
		d.activeHandlers.Wait()

		if !g.Tripped() || g.Fatal().Value != "metal-cmdbuf-ffi-boom" {
			t.Fatalf("onCmdBufCompleted guard fatal = %#v, want metal-cmdbuf-ffi-boom", g.Fatal())
		}
	})

	t.Run("PresentCmdBufCompleted", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		d := &Device{
			id:      id,
			epoch:   id,
			rt:      &mtlRuntime{},
			closeCh: make(chan struct{}),
		}
		d.present.init(2)
		d.present.pending = append(d.present.pending, pendingPresent{seq: 7})
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		testSurfaceHooks.Store(&surfaceTestHooks{
			beforePresentFinish: func() {
				panic("metal-present-ffi-boom")
			},
		})
		defer testSurfaceHooks.Store(nil)

		blk := &completionBlockLiteral{devID: id, epoch: id, seq: 7}
		onPresentCmdBufCompleted(blk, 0)
		d.activeHandlers.Wait()

		if !g.Tripped() || g.Fatal().Value != "metal-present-ffi-boom" {
			t.Fatalf("onPresentCmdBufCompleted guard fatal = %#v, want metal-present-ffi-boom", g.Fatal())
		}
		d.present.mu.Lock()
		busy := d.present.busyLocked()
		d.present.mu.Unlock()
		if busy {
			t.Fatal("presentTracker remained busy after recovered panic")
		}
	})
}
