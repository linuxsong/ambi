//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type geomCompositorHandler struct {
	protocolWindowHandler
	stateChanges int
	resizes      int
}

func (h *geomCompositorHandler) Resized(_, _, _ float32) {
	h.resizes++
	w := h.window
	if w == nil || w.hidden || !w.pacing.configured {
		return
	}
	if !w.hasBuffer || w.hasPendingAck() || h.width != w.width || h.height != w.height {
		h.width, h.height = w.width, w.height
		mapProtocolWindow(w)
	}
}

func (h *geomCompositorHandler) StateChanged() {
	h.stateChanges++
	w := h.window
	if w != nil && !w.hidden && w.pacing.configured && (w.hasPendingAck() || !w.hasBuffer) {
		h.width, h.height = w.width, w.height
		mapProtocolWindow(w)
	}
}

func openGeomCompositorWindow(t *testing.T, p *Platform, opts platform.WindowOptions) (*geomCompositorHandler, *window) {
	t.Helper()
	h := &geomCompositorHandler{
		protocolWindowHandler: protocolWindowHandler{focus: make(chan bool, 16)},
	}
	if err := protocolCall(t, p, func() error {
		pw, err := p.NewWindow(opts, h)
		if err == nil {
			h.window = pw.(*window)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !opts.Hidden {
		awaitClient(t, p, "window did not receive initial configure and buffer", func() bool {
			return h.window.pacing.configured && h.window.hasBuffer
		})
	}
	return h, h.window
}

func TestWaylandCompositorGeometry(t *testing.T) {
	p := protocolClient(t)
	isSway := os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR") == "sway"

	// 1. Resizable window with MaxWidth/MaxHeight limits: SetSize, FullScreen
	// (suspending limits to cover output), exit FullScreen restoring NormalSize,
	// and Hide/Activate remap behavior.
	h, w := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "geom-compositor", Width: 500, Height: 350,
		MinWidth: 250, MinHeight: 180, MaxWidth: 700, MaxHeight: 500,
		Resizable: true,
	})
	info := protocolCall(t, p, func() [2]any {
		return [2]any{w.current.csd, w.StandardTitleBarHeight()}
	})
	t.Logf("compositor=%q csd=%v bar=%.0f",
		os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR"), info[0], info[1])

	if isSway {
		// Sway sends the initial pre-map configure without tiled edges and
		// assigns the window into the tiling tree after the first buffer commit.
		// Wait for that post-map tiled configure before checking SetSize.
		awaitClient(t, p, "sway tiled configure after initial map", func() bool {
			return w.current.tiled == (xdgTiledLeft | xdgTiledRight | xdgTiledTop | xdgTiledBottom)
		})
		// In Sway tiling mode, SetSize is ignored without spurious Resized; FullScreen works.
		protocolCall(t, p, func() bool {
			resizesBefore := h.resizes
			wBefore, hBefore := w.width, w.height
			w.SetSize(420, 280)
			if h.resizes != resizesBefore || w.width != wBefore || w.height != hBefore {
				t.Errorf("sway tiled SetSize mutated geometry: resizes %d->%d size %dx%d->%dx%d",
					resizesBefore, h.resizes, wBefore, hBefore, w.width, w.height)
			}
			if w.State() != platform.WindowStateNormal {
				t.Errorf("sway tiled State() = %v, want Normal", w.State())
			}
			return true
		})
	} else {
		// Weston floating mode: SetSize updates size clamped to [Min, Max], SetMaximized and FullScreen work.
		protocolCall(t, p, func() bool {
			w.SetSize(900, 420) // clamped to 700x420
			return true
		})
		awaitClient(t, p, "SetSize clamped to 700x420", func() bool {
			nw, nh := w.NormalSize()
			return nw == 700 && nh == 420
		})

		protocolCall(t, p, func() bool {
			w.SetMaximized(true)
			return true
		})
		awaitClient(t, p, "Weston maximized state", func() bool {
			return w.State() == platform.WindowStateMaximized && w.Maximized()
		})
		if ns := protocolCall(t, p, func() [2]float32 {
			nw, nh := w.NormalSize()
			return [2]float32{nw, nh}
		}); ns[0] != 700 || ns[1] != 420 {
			t.Fatalf("Weston Maximized NormalSize = %vx%v, want 700x420", ns[0], ns[1])
		}

		// Hide from Maximized keeps Maximized and remaps Maximized on Activate.
		if st := protocolCall(t, p, func() platform.WindowState {
			w.Hide()
			return w.State()
		}); st != platform.WindowStateMaximized {
			t.Fatalf("Weston Hide from Maximized State() = %v, want Maximized", st)
		}
		// Wait briefly for unmap round-trip before Activate.
		awaitClient(t, p, "Weston unmapSync", func() bool { return !w.unmapPending() })
		protocolCall(t, p, func() bool {
			w.Activate()
			return true
		})
		awaitClient(t, p, "Weston remap preserves Maximized", func() bool {
			return w.pacing.configured && w.hasBuffer && w.State() == platform.WindowStateMaximized
		})

		protocolCall(t, p, func() bool {
			w.SetMaximized(false)
			return true
		})
		awaitClient(t, p, "Weston unmaximize to Normal", func() bool {
			return w.State() == platform.WindowStateNormal
		})
	}

	// FullScreen transition on both Weston and Sway (covering 1280x800 headless output).
	protocolCall(t, p, func() bool {
		w.SetFullScreen(true)
		return true
	})
	awaitClient(t, p, "compositor entered FullScreen", func() bool {
		lw, lh, _ := w.Size()
		return w.State() == platform.WindowStateFullScreen && lw >= 1200 && lh >= 700
	})
	// CSD title bar is hidden in FullScreen.
	if bar := protocolCall(t, p, func() float32 { return w.StandardTitleBarHeight() }); bar != 0 {
		t.Fatalf("CSD StandardTitleBarHeight in FullScreen = %v, want 0", bar)
	}

	// Exit FullScreen back to Normal.
	protocolCall(t, p, func() bool {
		w.SetFullScreen(false)
		return true
	})
	awaitClient(t, p, "compositor exited FullScreen", func() bool {
		return w.State() == platform.WindowStateNormal
	})

	// Hide from FullScreen exits fullscreen and remaps as Normal.
	protocolCall(t, p, func() bool {
		w.SetFullScreen(true)
		return true
	})
	awaitClient(t, p, "compositor re-entered FullScreen before Hide", func() bool {
		return w.State() == platform.WindowStateFullScreen
	})
	protocolCall(t, p, func() bool {
		w.Hide()
		if w.State() != platform.WindowStateNormal {
			t.Errorf("Hide from FullScreen State() = %v, want Normal", w.State())
		}
		return true
	})
	awaitClient(t, p, "unmapSync finished after FullScreen Hide", func() bool { return !w.unmapPending() })
	protocolCall(t, p, func() bool {
		w.Activate()
		return true
	})
	awaitClient(t, p, "remap after FullScreen Hide stays Normal", func() bool {
		return w.pacing.configured && w.hasBuffer && w.State() == platform.WindowStateNormal
	})
	protocolCall(t, p, func() bool { w.Close(); return true })

	// 2. Initial State: WindowStateFullScreen before initial commit (also with FixedSize).
	_, wInitFS := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "init-fs", Width: 400, Height: 300,
		Resizable: false, State: platform.WindowStateFullScreen,
	})
	awaitClient(t, p, "initial FullScreen before first commit accepted", func() bool {
		lw, lh, _ := wInitFS.Size()
		return wInitFS.State() == platform.WindowStateFullScreen && lw >= 1200 && lh >= 700
	})
	protocolCall(t, p, func() bool { wInitFS.Close(); return true })

	// 3. Hidden: true + initial WindowStateFullScreen applies on first Activate.
	_, wHiddenFS := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "hidden-init-fs", Width: 400, Height: 300,
		Resizable: true, Hidden: true, State: platform.WindowStateFullScreen,
	})
	if st := protocolCall(t, p, func() platform.WindowState { return wHiddenFS.State() }); st != platform.WindowStateNormal {
		t.Fatalf("Hidden initial State() = %v, want Normal", st)
	}
	time.Sleep(30 * time.Millisecond)
	protocolCall(t, p, func() bool {
		wHiddenFS.Activate()
		return true
	})
	awaitClient(t, p, "Hidden initial FullScreen entered on Activate", func() bool {
		return wHiddenFS.State() == platform.WindowStateFullScreen
	})
	protocolCall(t, p, func() bool { wHiddenFS.Close(); return true })
}
