//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowBufferSizeAndInterface(t *testing.T) {
	var _ platform.BufferSizer = (*window)(nil)
	var _ platform.BufferSizer = (*trayPanel)(nil)

	w := &window{width: 1201, height: 799, dpi: 120}
	if bw, bh := w.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
	w.minimized = true
	if bw, bh := w.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("minimized BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
	tp := &trayPanel{window: w}
	if bw, bh := tp.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("trayPanel.BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
}

func TestWindowCanDeliverSyncFrameAndResizeGuards(t *testing.T) {
	baseFrame := func() *window {
		return &window{p: &plat{}, frameRequested: true}
	}
	if !baseFrame().canDeliverSyncFrame() {
		t.Fatal("expected ready window with requested frame to allow sync frame")
	}
	visiblePanel := baseFrame()
	visiblePanel.panel = &trayPanel{window: visiblePanel}
	if !visiblePanel.canDeliverSyncFrame() {
		t.Fatal("expected visible tray panel with requested frame to allow sync frame")
	}
	if (*window)(nil).atUISafePointOutsideFrame() || (*window)(nil).canDeliverSyncFrame() || (*window)(nil).canDeliverSyncResize() {
		t.Fatal("nil window must not satisfy safe-point or sync frame guards")
	}
	if !baseFrame().atUISafePointOutsideFrame() {
		t.Fatal("expected ready window to satisfy atUISafePointOutsideFrame")
	}

	frameCases := []struct {
		name   string
		mutate func(w *window)
	}{
		{"nil_plat", func(w *window) { w.p = nil }},
		{"no_frame_requested", func(w *window) { w.frameRequested = false }},
		{"in_frame", func(w *window) { w.inFrame = true }},
		{"ui_busy", func(w *window) { w.p.uiBusy = 1 }},
		{"shutting_down", func(w *window) { w.p.shuttingDown = true }},
		{"dead_plat", func(w *window) { w.p.dead = true }},
		{"closed", func(w *window) { w.closed = true }},
		{"hidden_panel", func(w *window) { w.panel = &trayPanel{window: w}; w.hidden = true }},
	}
	for _, tc := range frameCases {
		t.Run("sync_frame/"+tc.name, func(t *testing.T) {
			w := baseFrame()
			tc.mutate(w)
			if w.canDeliverSyncFrame() {
				t.Fatalf("canDeliverSyncFrame() = true, want false for %s", tc.name)
			}
		})
	}

	baseResize := func() *window {
		return &window{p: &plat{}, inSizeMove: true, frameRequested: true}
	}
	if !baseResize().canDeliverSyncResize() {
		t.Fatal("expected active live-resize window with requested frame to allow SyncResize")
	}
	resizeCases := []struct {
		name   string
		mutate func(w *window)
	}{
		{"minimized", func(w *window) { w.minimized = true }},
		{"not_in_size_move", func(w *window) { w.inSizeMove = false }},
		{"nil_plat", func(w *window) { w.p = nil }},
		{"no_frame_requested", func(w *window) { w.frameRequested = false }},
		{"in_frame", func(w *window) { w.inFrame = true }},
		{"ui_busy", func(w *window) { w.p.uiBusy = 1 }},
		{"shutting_down", func(w *window) { w.p.shuttingDown = true }},
		{"dead_plat", func(w *window) { w.p.dead = true }},
		{"closed", func(w *window) { w.closed = true }},
		{"hidden_panel", func(w *window) { w.panel = &trayPanel{window: w}; w.hidden = true }},
	}
	for _, tc := range resizeCases {
		t.Run("sync_resize/"+tc.name, func(t *testing.T) {
			w := baseResize()
			tc.mutate(w)
			if w.canDeliverSyncResize() {
				t.Fatalf("canDeliverSyncResize() = true, want false for %s", tc.name)
			}
		})
	}
}

func TestWindowGeometryGatePredicates(t *testing.T) {
	cases := []struct {
		name        string
		phase       win32GeometryPhase
		pending     win32PendingGeometryAction
		initActive  bool
		wantInit    bool
		wantIdle    bool
		wantCanEmit bool
	}{
		{"idle_clear", win32PhaseIdle, win32PendingNone, false, false, true, true},
		{"idle_initializing", win32PhaseIdle, win32PendingNone, true, true, false, false},
		{"idle_pending_maximized", win32PhaseIdle, win32PendingMaximized, false, false, false, true},
		{"idle_pending_fullscreen", win32PhaseIdle, win32PendingFullScreen, false, false, false, true},
		{"idle_pending_reenter", win32PhaseIdle, win32PendingReenterFullScreen, false, false, false, true},
		{"entering_fullscreen", win32PhaseEnteringFullScreen, win32PendingNone, false, false, false, false},
		{"fullscreen_steady", win32PhaseFullScreen, win32PendingNone, false, false, false, true},
		{"fullscreen_initializing", win32PhaseFullScreen, win32PendingNone, true, true, false, false},
		{"exiting_fullscreen", win32PhaseExitingFullScreen, win32PendingNone, false, false, false, false},
		{"exiting_with_pending_reenter", win32PhaseExitingFullScreen, win32PendingReenterFullScreen, false, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &window{geomPhase: tc.phase, pendingGeom: tc.pending}
			if tc.initActive {
				w.geomInit.begin()
			}
			if got := w.isInitializingGeometry(); got != tc.wantInit {
				t.Errorf("isInitializingGeometry() = %v, want %v", got, tc.wantInit)
			}
			if got := w.isGeomIdle(); got != tc.wantIdle {
				t.Errorf("isGeomIdle() = %v, want %v", got, tc.wantIdle)
			}
			if got := w.canEmitGeometryCallback(); got != tc.wantCanEmit {
				t.Errorf("canEmitGeometryCallback() = %v, want %v", got, tc.wantCanEmit)
			}
		})
	}

	t.Run("abort_fullscreen_converges_when_closed", func(t *testing.T) {
		open := &window{
			geomPhase:    win32PhaseEnteringFullScreen,
			pendingGeom:  win32PendingReenterFullScreen,
			savedRestore: win32SavedRestore{style: wsOverlappedWindow},
		}
		if open.abortFullScreenIfClosed() {
			t.Fatal("abortFullScreenIfClosed() = true on live window")
		}
		if open.geomPhase != win32PhaseEnteringFullScreen || open.pendingGeom != win32PendingReenterFullScreen || open.savedRestore.style != wsOverlappedWindow {
			t.Fatalf("live window state mutated: phase=%v pending=%v style=%#x", open.geomPhase, open.pendingGeom, open.savedRestore.style)
		}

		open.closed = true
		if !open.abortFullScreenIfClosed() {
			t.Fatal("abortFullScreenIfClosed() = false on closed window")
		}
		if open.geomPhase != win32PhaseIdle || open.pendingGeom != win32PendingNone || open.savedRestore != (win32SavedRestore{}) {
			t.Fatalf("closed window state not converged: phase=%v pending=%v saved=%+v", open.geomPhase, open.pendingGeom, open.savedRestore)
		}
	})

	t.Run("hide_while_hidden_clears_pending_geometry_action", func(t *testing.T) {
		for _, pending := range []win32PendingGeometryAction{win32PendingMaximized, win32PendingFullScreen, win32PendingReenterFullScreen} {
			w := &window{hidden: true, pendingGeom: pending}
			w.Hide()
			if w.pendingGeom != win32PendingNone || !w.hidden {
				t.Fatalf("Hide() on hidden window with pending=%v left pending=%v hidden=%v", pending, w.pendingGeom, w.hidden)
			}
		}
		closed := &window{closed: true, hidden: true, pendingGeom: win32PendingMaximized}
		closed.Hide()
		if closed.pendingGeom != win32PendingMaximized {
			t.Fatalf("Hide() on closed window mutated pendingGeom to %v", closed.pendingGeom)
		}
	})

	t.Run("callback_suppression_blocks_geometry_reports", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*window)
		}{
			{"initializing_scope", func(w *window) { w.geomInit.begin() }},
			{"entering_fullscreen", func(w *window) { w.geomPhase = win32PhaseEnteringFullScreen }},
			{"exiting_fullscreen", func(w *window) { w.geomPhase = win32PhaseExitingFullScreen }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &recorder{}
				w := &window{
					p:                &plat{},
					h:                rec,
					ready:            true,
					dpi:              96,
					width:            640,
					height:           480,
					reported:         [3]float32{320, 240, 1},
					reportedState:    platform.WindowStateMaximized,
					titleBarHeight:   32,
					reportedTitleBar: win32TitleBarMaximized,
				}
				tc.mutate(w)
				w.reportStateIfChanged()
				w.reportSize()
				if w.reportTitleBarState() {
					t.Fatalf("reportTitleBarState() = true while suppressed (%s)", tc.name)
				}
				if len(rec.resized) != 0 || rec.stateChanges != 0 || rec.titleBarChanges != 0 {
					t.Fatalf("suppressed callbacks emitted under %s: resized=%d state=%d titleBar=%d",
						tc.name, len(rec.resized), rec.stateChanges, rec.titleBarChanges)
				}
				if w.reportedState != platform.WindowStateMaximized || w.reportedTitleBar != win32TitleBarMaximized || w.reported != ([3]float32{320, 240, 1}) {
					t.Fatalf("suppressed report mutated cached state under %s: state=%v bar=%v size=%v",
						tc.name, w.reportedState, w.reportedTitleBar, w.reported)
				}

				// Positive control: once suppression lifts, pending state, size, and titlebar diffs emit once.
				w.geomInit.cancel()
				w.geomPhase = win32PhaseIdle
				w.reportStateIfChanged()
				w.reportSize()
				if !w.reportTitleBarState() {
					t.Fatalf("reportTitleBarState() = false after unsuppressing (%s)", tc.name)
				}
				if w.reportTitleBarState() {
					t.Fatalf("second reportTitleBarState() was not idempotent (%s)", tc.name)
				}
				if len(rec.resized) != 1 || rec.stateChanges != 1 || rec.titleBarChanges != 1 {
					t.Fatalf("unsuppressed callbacks under %s: resized=%d state=%d titleBar=%d, want (1,1,1)",
						tc.name, len(rec.resized), rec.stateChanges, rec.titleBarChanges)
				}
				if w.reportedState != platform.WindowStateNormal || w.reportedTitleBar != win32TitleBarNormal {
					t.Fatalf("unsuppressed cached state under %s: state=%v bar=%v, want (Normal, Normal)",
						tc.name, w.reportedState, w.reportedTitleBar)
				}
			})
		}
	})

	t.Run("titlebar_state_fullscreen_precedence_and_idempotence", func(t *testing.T) {
		rec := &recorder{}
		w := &window{
			p:              &plat{},
			h:              rec,
			ready:          true,
			titleBarHeight: 32,
			geomPhase:      win32PhaseFullScreen,
			minimized:      true,
		}
		if got := w.currentTitleBarState(); got != win32TitleBarFullScreen {
			t.Fatalf("minimized fullscreen currentTitleBarState() = %v, want FullScreen", got)
		}
		if !w.reportTitleBarState() || w.reportedTitleBar != win32TitleBarFullScreen || rec.titleBarChanges != 1 {
			t.Fatalf("initial fullscreen titlebar report failed: bar=%v changes=%d", w.reportedTitleBar, rec.titleBarChanges)
		}
		if w.reportTitleBarState() || rec.titleBarChanges != 1 {
			t.Fatalf("duplicate fullscreen titlebar report emitted: changes=%d", rec.titleBarChanges)
		}
	})
}

func TestWindowDragThresholdUsesCurrentDPI(t *testing.T) {
	metric := func(index int, dpi uint32) int32 {
		switch dpi {
		case 96:
			if index == smCXDrag {
				return 5
			}
			return 4
		case 144:
			if index == smCYDrag {
				return 8
			}
			return 6
		case 192:
			return 10
		}
		return 0
	}
	a, b := &window{dpi: 96}, &window{dpi: 144}
	if a.dragThreshold(metric) != 5 || b.dragThreshold(metric) != 8/float32(1.5) {
		t.Fatal("windows did not use their own maximum drag metric")
	}
	a.dpi = 192
	if a.dragThreshold(metric)*a.scale() != 10 || b.dragThreshold(metric)*b.scale() != 8 {
		t.Fatal("monitor change did not preserve independent physical thresholds")
	}
	a.dpi = 0
	if a.dragThreshold(metric) != 5 {
		t.Fatal("missing DPI did not fall back to 96")
	}
	a.dpi = 120
	if a.dragThreshold(metric) != 4 {
		t.Fatal("missing metrics did not fall back to four logical pixels")
	}
}
