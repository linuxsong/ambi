//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11GeometrySizeHintsAndSetSize(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("requires a private X server without a window manager")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		s := p.scale

		// 1. Resizable window with Min only: pMinSize set, pMaxSize omitted.
		rMin := &recorder{}
		wMin := h.open(platform.WindowOptions{
			Title: "min-only", Width: 400, Height: 300,
			MinWidth: 200, MinHeight: 150, Resizable: true,
		}, rMin)
		if hints := longs(first(tx.property(wMin.id, 40))); len(hints) < 9 ||
			hints[0]&pMinSize == 0 || hints[0]&pMaxSize != 0 ||
			hints[5] != int64(physical(200, s)) || hints[6] != int64(physical(150, s)) {
			h.fatalf("min-only WM_NORMAL_HINTS = %v", hints)
		}
		h.do(func() {
			if st := wMin.State(); st != platform.WindowStateNormal {
				t.Errorf("initial State() = %v, want Normal", st)
			}
			if pl := wMin.Placement(); pl != "" {
				t.Errorf("Placement() = %q, want empty without EWMH workarea", pl)
			}
		})
		h.do(wMin.Close)

		// 2. Single-axis MaxWidth only: MaxHeight must be x11MaxSize (32767), not 0.
		wMaxW := h.open(platform.WindowOptions{
			Title: "max-w", Width: 500, Height: 300,
			MaxWidth: 700, Resizable: true,
		}, &recorder{})
		if hints := longs(first(tx.property(wMaxW.id, 40))); len(hints) < 9 ||
			hints[0]&pMaxSize == 0 || hints[7] != int64(physical(700, s)) || hints[8] != x11MaxSize {
			h.fatalf("single-axis MaxWidth WM_NORMAL_HINTS = %v", hints)
		}
		h.do(wMaxW.Close)

		// 3. Single-axis MaxHeight only + Max < Min raised to Min.
		wMaxH := h.open(platform.WindowOptions{
			Title: "max-h", Width: 300, Height: 300,
			MinWidth: 350, MinHeight: 250,
			MaxHeight: 200, // < MinHeight -> raised to 250; MaxWidth unset -> 32767
			Resizable: true,
		}, &recorder{})
		if hints := longs(first(tx.property(wMaxH.id, 40))); len(hints) < 9 ||
			hints[0]&(pMinSize|pMaxSize) != (pMinSize|pMaxSize) ||
			hints[5] != int64(physical(350, s)) || hints[6] != int64(physical(250, s)) ||
			hints[7] != x11MaxSize || hints[8] != int64(physical(250, s)) {
			h.fatalf("single-axis MaxHeight + Max<Min WM_NORMAL_HINTS = %v", hints)
		}
		// Initial size should have been clamped to MinWidth=350, MinHeight=250.
		if gw, gh := tx.size(wMaxH.id); gw != physical(350, s) || gh != physical(250, s) {
			h.fatalf("clamped initial size = %dx%d, want %dx%d", gw, gh, physical(350, s), physical(250, s))
		}
		h.do(wMaxH.Close)

		// 4. Dual-axis Max + SetSize clamps to [Min, Max], preserves top-left corner, updates NormalSize.
		rSet := &recorder{}
		wSet := h.open(platform.WindowOptions{
			Title: "setsize", Width: 400, Height: 300,
			MinWidth: 200, MinHeight: 150, MaxWidth: 600, MaxHeight: 500, Resizable: true,
		}, rSet)
		ox, oy := tx.origin(wSet.id)
		h.do(func() {
			wSet.SetSize(900, 100) // clamped to 600 x 150
		})
		h.waitFor("SetSize Resized", func() bool {
			lw, lh, _ := wSet.Size()
			return lw == 600 && lh == 150 && len(rSet.resized) > 0
		})
		nx, ny := tx.origin(wSet.id)
		if nx != ox || ny != oy {
			h.fatalf("SetSize moved top-left from (%d,%d) to (%d,%d)", ox, oy, nx, ny)
		}
		h.do(func() {
			nw, nh := wSet.NormalSize()
			if nw != 600 || nh != 150 {
				t.Errorf("NormalSize() = %vx%v, want 600x150", nw, nh)
			}
		})
		h.do(wSet.Close)

		// 5. FixedSize (!Resizable) updates min=max hints on SetSize, and SetSize works while Hidden.
		rFixed := &recorder{}
		var wFixed *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "fixed-hidden", Width: 300, Height: 200,
				MinWidth: 250, MaxWidth: 500, Hidden: true, Resizable: false,
				Placement: "darwin:v1 x=10 y=20 w=100 h=100",
			}, rFixed)
			if err != nil {
				t.Errorf("NewWindow: %v", err)
				return
			}
			wFixed = pw.(*window)
			if wFixed.placement.pending != "" || wFixed.Placement() != "" {
				t.Errorf("foreign placement kept on hidden X11 window: pending=%q placement=%q",
					wFixed.placement.pending, wFixed.Placement())
			}
			wFixed.SetSize(700, 260) // clamped to 500 x 260
			nw, nh := wFixed.NormalSize()
			if nw != 500 || nh != 260 {
				t.Errorf("hidden FixedSize NormalSize() = %vx%v, want 500x260", nw, nh)
			}
		})
		if wFixed == nil {
			h.fatalf("wFixed was not created")
		}
		if hints := longs(first(tx.property(wFixed.id, 40))); len(hints) < 9 ||
			hints[5] != int64(physical(500, s)) || hints[6] != int64(physical(260, s)) ||
			hints[7] != int64(physical(500, s)) || hints[8] != int64(physical(260, s)) {
			h.fatalf("FixedSize SetSize WM_NORMAL_HINTS = %v", hints)
		}
		h.do(wFixed.Activate)
		h.waitFor("hidden FixedSize mapped", func() bool { return wFixed.isMapped() })
		if gw, gh := tx.size(wFixed.id); gw != physical(500, s) || gh != physical(260, s) {
			h.fatalf("mapped hidden SetSize size = %dx%d, want %dx%d", gw, gh, physical(500, s), physical(260, s))
		}
		h.do(wFixed.Close)
	})
}

func TestX11GeometryStateWithoutEWMH(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("requires a private X server without an EWMH window manager")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx

		// 1. Initial Maximized maps as a plain window (no pre-map _NET_WM_STATE property write),
		// stays Normal across initial map and Hide+Activate when no EWMH WM exists.
		rMax := &recorder{}
		var wMax *window
		var preMapProp []byte
		var preMapTyp uint64
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "no-ewmh-max", Width: 400, Height: 300,
				Resizable: true, State: platform.WindowStateMaximized,
			}, rMax)
			if err != nil {
				t.Errorf("NewWindow: %v", err)
				return
			}
			wMax = pw.(*window)
			p.x.sync(p.dpy, 0)
			preMapProp, preMapTyp = tx.property(wMax.id, p.atoms.netWMState)
		})
		if wMax == nil {
			h.fatalf("wMax was not created")
		}
		if preMapTyp != 0 || len(preMapProp) != 0 {
			h.fatalf("initial Maximized wrote pre-map _NET_WM_STATE unexpectedly: %v (typ=%d)", longs(preMapProp), preMapTyp)
		}
		h.waitFor("no-ewmh MapNotify", func() bool { return wMax.isMapped() })
		if prop, typ := tx.property(wMax.id, p.atoms.netWMState); typ != 0 || len(prop) != 0 {
			h.fatalf("without EWMH WM, _NET_WM_STATE is non-empty: %v (typ=%d)", longs(prop), typ)
		}
		h.do(func() {
			if st := wMax.State(); st != platform.WindowStateNormal {
				t.Errorf("without EWMH WM, State() = %v, want Normal", st)
			}
			if rMax.stateChanges != 0 {
				t.Errorf("without EWMH WM, stateChanges = %d, want 0", rMax.stateChanges)
			}
			wMax.SetMaximized(true)
			wMax.SetFullScreen(true)
		})
		// Pump an event round-trip to ensure ignored requests emit no StateChanged.
		h.do(func() { p.x.sync(p.dpy, 0) })
		h.do(func() {
			if wMax.State() != platform.WindowStateNormal || rMax.stateChanges != 0 {
				t.Errorf("ignored requests mutated state=%v changes=%d", wMax.State(), rMax.stateChanges)
			}
			wMax.Hide()
		})
		h.waitFor("no-ewmh Hide unmaps", func() bool { return !wMax.isMapped() })
		h.do(wMax.Activate)
		h.waitFor("no-ewmh Activate remaps", func() bool { return wMax.isMapped() })
		h.do(func() {
			if wMax.State() != platform.WindowStateNormal || rMax.stateChanges != 0 {
				t.Errorf("without EWMH WM, Hide+Activate State()=%v changes=%d, want Normal/0", wMax.State(), rMax.stateChanges)
			}
		})
		if prop, typ := tx.property(wMax.id, p.atoms.netWMState); typ != 0 || len(prop) != 0 {
			h.fatalf("after Hide+Activate without EWMH WM, leftover _NET_WM_STATE = %v", longs(prop))
		}
		h.do(wMax.Close)

		// 2. ICCCM-only WM (no _NET_SUPPORTING_WM_CHECK) sets WM_STATE = IconicState (3).
		rICCCM := &recorder{}
		wICCCM := h.open(platform.WindowOptions{
			Title: "icccm-only", Width: 320, Height: 240, Resizable: true,
		}, rICCCM)
		setICCCM := func(state uint64) {
			vals := [2]uint64{state, 0}
			tx.x.changeProperty(tx.dpy, wICCCM.id, p.atoms.wmState, p.atoms.wmState, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&vals[0])), 2)
			tx.sync()
		}
		setICCCM(icccmIconicState)
		h.waitFor("ICCCM Minimized", func() bool { return wICCCM.State() == platform.WindowStateMinimized })
		if rICCCM.stateChanges != 1 {
			h.fatalf("ICCCM minimize stateChanges = %d, want 1", rICCCM.stateChanges)
		}
		setICCCM(1) // NormalState
		h.waitFor("ICCCM restored Normal", func() bool { return wICCCM.State() == platform.WindowStateNormal })
		if rICCCM.stateChanges != 2 {
			h.fatalf("ICCCM restore stateChanges = %d, want 2", rICCCM.stateChanges)
		}
		h.do(wICCCM.Close)

		// 3. Pure ICCCM WM (no EWMH) writes WM_STATE=NormalState while PropertyNotify is not yet pumped:
		// Hide() synchronously reads WM_STATE and enters x11MapWithdrawing without flipping wmManaged.
		wSyncICCCM := h.open(platform.WindowOptions{
			Title: "icccm-sync-hide", Width: 300, Height: 200, Resizable: true,
		}, &recorder{})
		h.waitFor("icccm-sync-hide mapped", func() bool { return wSyncICCCM.isMapped() })
		h.do(func() {
			if p.supportsEWMHState() || wSyncICCCM.mapping.wmManaged {
				t.Fatalf("unexpected EWMH/wmManaged before test: ewmh=%v wmManaged=%v",
					p.supportsEWMHState(), wSyncICCCM.mapping.wmManaged)
			}
			// Set WM_STATE=NormalState from the external test connection without pumping p's event loop yet.
			vals := [2]uint64{1, 0}
			tx.x.changeProperty(tx.dpy, wSyncICCCM.id, p.atoms.wmState, p.atoms.wmState, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&vals[0])), 2)
			tx.sync()

			wSyncICCCM.Hide()
			if wSyncICCCM.mapping.wmManaged {
				t.Fatal("Hide synchronously mutated wmManaged instead of keeping PropertyNotify-only invariant")
			}
			if wSyncICCCM.mapping.phase != x11MapWithdrawing || wSyncICCCM.mapping.withdrawDeadline.IsZero() {
				t.Fatalf("pure ICCCM Hide without pumped PropertyNotify skipped x11MapWithdrawing: phase=%v deadline=%v",
					wSyncICCCM.mapping.phase, wSyncICCCM.mapping.withdrawDeadline)
			}
			wSyncICCCM.Activate()
			if wSyncICCCM.mapping.phase != x11MapWithdrawing || wSyncICCCM.hidden || wSyncICCCM.isMapped() {
				t.Fatalf("Activate while withdrawing jumped phase=%v hidden=%v mapped=%v",
					wSyncICCCM.mapping.phase, wSyncICCCM.hidden, wSyncICCCM.isMapped())
			}
		})
		ackStart := time.Now()
		valsWithdrawn := [2]uint64{0, 0}
		tx.x.changeProperty(tx.dpy, wSyncICCCM.id, p.atoms.wmState, p.atoms.wmState, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&valsWithdrawn[0])), 2)
		tx.sync()
		h.waitFor("pure ICCCM WithdrawnState(0) completes withdraw well before 180ms timeout", func() bool {
			return wSyncICCCM.mapping.phase == x11MapMapped && wSyncICCCM.isMapped()
		})
		if elapsed := time.Since(ackStart); elapsed >= 90*time.Millisecond {
			h.fatalf("pure ICCCM WithdrawnState(0) took %v (>= 90ms), likely masked by 180ms timeout", elapsed)
		}
		h.do(wSyncICCCM.Close)
	})
}

func TestX11GeometryMockEWMHStateAndOrdering(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("uses mock EWMH root properties")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		tx.wmSupportWindow(p, p.atoms.netWMState, p.atoms.netWMStateHidden,
			p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen)
		defer tx.clearWMSupport(p)

		// Standard window (no TitleBarOverlay) must also track _NET_WM_STATE and WM_STATE.
		r := &recorder{}
		w := h.open(platform.WindowOptions{
			Title: "std-ewmh", Width: 400, Height: 300,
			MinWidth: 200, MinHeight: 150, MaxWidth: 700, Resizable: true,
		}, r)
		valsNorm := [2]uint64{1, 0}
		tx.x.changeProperty(tx.dpy, w.id, p.atoms.wmState, p.atoms.wmState, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&valsNorm[0])), 2)
		tx.sync()
		h.waitFor("std-ewmh wmManaged", func() bool { return w.mapping.wmManaged })
		setNetWMState := func(atoms ...uint64) {
			if len(atoms) == 0 {
				tx.x.deleteProperty(tx.dpy, w.id, p.atoms.netWMState)
			} else {
				tx.x.changeProperty(tx.dpy, w.id, p.atoms.netWMState, xaAtom, 32,
					propModeReplace, (*byte)(unsafe.Pointer(&atoms[0])), int32(len(atoms)))
			}
			tx.sync()
		}

		// 1. Out-of-order ConfigureNotify arriving BEFORE PropertyNotify(_NET_WM_STATE)
		// in the same event batch must not clobber NormalSize.
		maxAtoms := [2]uint64{p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz}
		tx.x.resizeWindow(tx.dpy, w.id, physical(1024, p.scale), physical(740, p.scale))
		tx.x.changeProperty(tx.dpy, w.id, p.atoms.netWMState, xaAtom, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&maxAtoms[0])), 2)
		tx.sync()
		h.waitFor("Maximized on standard window (ConfigureNotify before _NET_WM_STATE)", func() bool {
			return w.State() == platform.WindowStateMaximized && len(r.resized) > 0
		})
		h.do(func() {
			if !w.Maximized() {
				t.Error("TitleBarWindow.Maximized() = false, want true")
			}
			nw, nh := w.NormalSize()
			if nw != 400 || nh != 300 {
				t.Errorf("NormalSize() after out-of-order ConfigureNotify + maximize = %vx%v, want 400x300", nw, nh)
			}
			// SetSize while Maximized is ignored and keeps NormalSize untouched.
			w.SetSize(500, 350)
			if nw2, nh2 := w.NormalSize(); nw2 != 400 || nh2 != 300 {
				t.Errorf("SetSize while maximized mutated NormalSize to %vx%v", nw2, nh2)
			}
		})

		// Fullscreen while maximized -> priority picks FullScreen; hints suspended.
		h.do(func() { w.SetFullScreen(true) })
		if hints := longs(first(tx.property(w.id, 40))); len(hints) >= 9 && hints[0]&pMaxSize != 0 {
			h.fatalf("SetFullScreen(true) did not suspend pMaxSize: %v", hints)
		}
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen)
		h.waitFor("FullScreen priority over Maximized", func() bool {
			return w.State() == platform.WindowStateFullScreen
		})
		h.do(func() {
			if w.Maximized() {
				t.Error("Maximized() while FullScreen = true, want false")
			}
		})

		// Standard window without decoration: Minimized while FullScreen -> clear FULLSCREEN
		// while still Minimized -> WM_NORMAL_HINTS restores pMaxSize before unminimize!
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen, p.atoms.netWMStateHidden)
		h.waitFor("Minimized priority over FullScreen", func() bool {
			return w.State() == platform.WindowStateMinimized
		})
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netWMStateHidden)
		h.waitFor("Minimized limits restored when FULLSCREEN cleared", func() bool {
			return w.State() == platform.WindowStateMinimized && !w.intent.fsRelaxed && !w.lastHints.suspendMax
		})
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 ||
			hints[7] != int64(physical(700, p.scale)) || hints[8] != x11MaxSize {
			h.fatalf("Exit FullScreen while Minimized did not restore pMaxSize: %v", hints)
		}
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen)
		h.waitFor("Unminimize back to FullScreen", func() bool {
			return w.State() == platform.WindowStateFullScreen
		})

		// Exit FullScreen restores Maximized and re-applies pMaxSize.
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("Exit FullScreen back to Maximized", func() bool {
			return w.State() == platform.WindowStateMaximized
		})
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 ||
			hints[7] != int64(physical(700, p.scale)) || hints[8] != x11MaxSize {
			h.fatalf("Exit FullScreen did not restore pMaxSize: %v", hints)
		}

		// Exit Maximized -> Normal.
		setNetWMState()
		tx.x.resizeWindow(tx.dpy, w.id, physical(400, p.scale), physical(300, p.scale))
		tx.sync()
		h.waitFor("Restore to Normal", func() bool {
			lw, _, _ := w.Size()
			return w.State() == platform.WindowStateNormal && lw == 400
		})

		// 2. Transitional flip-flops SetFullScreen(true)->(false) & SetMaximized(true)->(false).
		tx.x.selectInput(tx.dpy, tx.root, maskSubstructureNotify)
		drainClientMsgs := func() [][5]int64 {
			tx.sync()
			var out [][5]int64
			var ev xEvent
			for tx.x.checkTypedEvent(tx.dpy, evClientMessage, &ev) != 0 {
				m := eventAs[xClientMessageEvent](&ev)
				if m.Window == w.id && m.MessageType == p.atoms.netWMState {
					out = append(out, m.Data)
				}
			}
			return out
		}
		drainClientMsgs()
		h.do(func() {
			w.SetFullScreen(true)
			w.SetFullScreen(false)
			if w.intent.fsRelaxed || w.lastHints.suspendMax {
				t.Error("transitional SetFullScreen(true)->(false) left limits relaxed")
			}
		})
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 {
			h.fatalf("transitional SetFullScreen(false) did not restore pMaxSize: %v", hints)
		}
		msgs := drainClientMsgs()
		if len(msgs) != 2 || msgs[0][0] != netWMStateAdd || msgs[1][0] != netWMStateRemove ||
			uint64(msgs[0][1]) != p.atoms.netFullscreen || uint64(msgs[1][1]) != p.atoms.netFullscreen {
			h.fatalf("transitional SetFullScreen(true)->(false) ClientMessages = %+v", msgs)
		}
		h.do(func() {
			w.SetMaximized(true)
			w.SetMaximized(false)
		})
		msgs = drainClientMsgs()
		if len(msgs) != 2 || msgs[0][0] != netWMStateAdd || msgs[1][0] != netWMStateRemove {
			h.fatalf("transitional SetMaximized(true)->(false) ClientMessages = %+v", msgs)
		}

		// 3. Adjacent Hide()+Activate() with WM sending PropertyNotify(WM_STATE=Normal)
		// BEFORE MapNotify and clearing _NET_WM_STATE: must flush SetMaximized(true) and emit Resized.
		setNetWMState(p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		tx.x.resizeWindow(tx.dpy, w.id, physical(1024, p.scale), physical(740, p.scale))
		tx.sync()
		h.waitFor("Maximized 1024x740 before Hide+Activate", func() bool {
			lw, _, _ := w.Size()
			return w.State() == platform.WindowStateMaximized && lw == 1024
		})
		drainClientMsgs()
		resizesBefore := len(r.resized)
		h.do(func() {
			w.Hide()
			w.Activate()
			// Simulate WM finishing async unmanage (withdrawing WM_STATE + wiping _NET_WM_STATE)
			// and writing WM_STATE=Normal BEFORE our MapNotify is processed.
			tx.x.deleteProperty(tx.dpy, w.id, p.atoms.netWMState)
			var wEv xEvent
			wpe := eventAs[xPropertyEvent](&wEv)
			wpe.Type, wpe.Window, wpe.Atom, wpe.State = evPropertyNotify, w.id, p.atoms.wmState, 1
			w.handle(&wEv)
			vals := [2]uint64{1, 0}
			tx.x.changeProperty(tx.dpy, w.id, p.atoms.wmState, p.atoms.wmState, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&vals[0])), 2)
			tx.sync()
			var ev xEvent
			pe := eventAs[xPropertyEvent](&ev)
			pe.Type = evPropertyNotify
			pe.Window = w.id
			pe.Atom = p.atoms.wmState
			pe.State = 0
			w.handle(&ev)
			if !w.mapping.wmManaged {
				t.Error("mapping.wmManaged = false, want true after PropertyNotify(WM_STATE=Normal)")
			}
			p.x.sync(p.dpy, 0)
		})
		h.waitFor("Activate after Hide+Activate remaps to 400x300", func() bool {
			lw, lh, _ := w.Size()
			return w.isMapped() && w.mapping.wmManaged && lw == 400 && lh == 300 && len(r.resized) > resizesBefore
		})
		msgs = drainClientMsgs()
		if !slices.ContainsFunc(msgs, func(d [5]int64) bool {
			return d[0] == netWMStateAdd && uint64(d[1]) == p.atoms.netMaximizedVert && uint64(d[2]) == p.atoms.netMaximizedHorz
		}) {
			h.fatalf("Hide+Activate with early WM_STATE did not emit _NET_WM_STATE_ADD maximize: %+v", msgs)
		}
		h.do(w.Close)

		// 4. Partial EWMH WM (_NET_SUPPORTED advertises MAXIMIZED without FULLSCREEN):
		// initial FullScreen FixedSize window maps normally without pre-writing _NET_WM_STATE
		// or suspending limits, and omits unsupported netFullscreen after WM_STATE=Normal.
		tx.wmSupportWindow(p, p.atoms.netWMState, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		drainClientMsgs()
		var wPart *window
		var partPreProp []byte
		var partPreTyp uint64
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "partial-ewmh-fs", Width: 300, Height: 200,
				Resizable: false, State: platform.WindowStateFullScreen,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow: %v", err)
				return
			}
			wPart = pw.(*window)
			p.x.sync(p.dpy, 0)
			partPreProp, partPreTyp = tx.property(wPart.id, p.atoms.netWMState)
		})
		if wPart == nil {
			h.fatalf("wPart was not created")
		}
		if partPreTyp != 0 || len(partPreProp) != 0 {
			h.fatalf("partial-EWMH pre-map wrote _NET_WM_STATE unexpectedly: %v", longs(partPreProp))
		}
		h.waitFor("partial-EWMH MapNotify", func() bool { return wPart.isMapped() })
		valsPart := [2]uint64{1, 0}
		tx.x.changeProperty(tx.dpy, wPart.id, p.atoms.wmState, p.atoms.wmState, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&valsPart[0])), 2)
		tx.sync()
		h.waitFor("partial-EWMH wmManaged", func() bool { return wPart.mapping.wmManaged })
		if msgs := drainClientMsgs(); len(msgs) != 0 {
			h.fatalf("partial-EWMH emitted unsupported fullscreen ClientMessage: %+v", msgs)
		}
		h.do(func() {
			if wPart.State() != platform.WindowStateNormal {
				t.Errorf("partial-EWMH unsupported FullScreen State() = %v, want Normal", wPart.State())
			}
			if wPart.lastHints.suspendMax || wPart.intent.fsRelaxed {
				t.Error("partial-EWMH unsupported FullScreen left limits relaxed")
			}
			wPart.Close()
		})
	})
}

func TestX11GeometryWithWM(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") != "1" {
		t.Skip("requires a real EWMH window manager on the private X server (scripts/linux/x11-test.sh)")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx

		// 1. Standard window with single-axis MaxWidth=520: Openbox respects MaxWidth,
		// SetSize keeps top-left, SetMaximized / SetFullScreen / Minimize / Hide work end-to-end.
		r := &recorder{}
		w := h.open(platform.WindowOptions{
			Title: "wm-geom", Width: 360, Height: 240,
			MinWidth: 200, MinHeight: 160, MaxWidth: 520,
			Resizable: true,
		}, r)
		h.waitFor("WM finishes initial map", func() bool {
			return len(first(tx.property(w.id, p.atoms.wmState))) > 0 && w.isMapped()
		})
		// Wait until WM settles initial ConfigureNotify/reparent.
		tx.sync()
		h.do(func() {
			if w.State() != platform.WindowStateNormal {
				t.Errorf("initial State() = %v, want Normal", w.State())
			}
			w.SetSize(440, 300)
		})
		h.waitFor("WM SetSize(440, 300)", func() bool {
			lw, lh, _ := w.Size()
			return lw == 440 && lh == 300
		})
		h.do(func() {
			nw, nh := w.NormalSize()
			if nw != 440 || nh != 300 {
				t.Errorf("NormalSize() = %vx%v, want 440x300", nw, nh)
			}
			w.SetMaximized(true)
		})
		h.waitFor("WM Maximized", func() bool { return w.State() == platform.WindowStateMaximized })
		h.do(func() {
			nw, nh := w.NormalSize()
			if nw != 440 || nh != 300 {
				t.Errorf("Maximized NormalSize() = %vx%v, want 440x300", nw, nh)
			}
			// Maximized height can grow beyond 300 since MaxHeight=0 (x11MaxSize=32767).
			_, lh, _ := w.Size()
			if lh <= 300 {
				t.Errorf("single-axis MaxWidth maximized height = %v, want > 300", lh)
			}
			// Idempotent SetMaximized(true) triggers no extra StateChanged.
			before := r.stateChanges
			w.SetMaximized(true)
			if r.stateChanges != before {
				t.Errorf("idempotent SetMaximized changed stateChanges %d -> %d", before, r.stateChanges)
			}
			// Enter FullScreen from Maximized: suspends MaxWidth=520 so window covers full 1024x768 screen.
			w.SetFullScreen(true)
		})
		h.waitFor("WM FullScreen from Maximized", func() bool {
			lw, lh, _ := w.Size()
			return w.State() == platform.WindowStateFullScreen && lw >= 1000 && lh >= 700
		})
		h.do(func() { w.SetFullScreen(false) })
		h.waitFor("WM exit FullScreen back to Maximized", func() bool {
			return w.State() == platform.WindowStateMaximized
		})
		// Restore Normal -> size returns to 440x300 and pMaxSize is restored.
		h.do(func() { w.SetMaximized(false) })
		h.waitFor("WM unmaximize to Normal 440x300", func() bool {
			lw, lh, _ := w.Size()
			return w.State() == platform.WindowStateNormal && lw == 440 && lh == 300
		})
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 ||
			hints[7] != int64(physical(520, p.scale)) || hints[8] != x11MaxSize {
			h.fatalf("post-fullscreen WM_NORMAL_HINTS = %v", hints)
		}

		// Minimize -> Minimized, Activate -> restores Normal.
		h.do(func() { w.Minimize() })
		h.waitFor("WM Minimized", func() bool { return w.State() == platform.WindowStateMinimized })
		h.do(func() { w.Activate() })
		h.waitFor("WM Activate from Minimized", func() bool { return w.State() == platform.WindowStateNormal && w.isMapped() })

		// Hide from Maximized preserves Maximized while hidden and restores Maximized on Activate.
		h.do(func() { w.SetMaximized(true) })
		h.waitFor("WM Maximized before Hide", func() bool { return w.State() == platform.WindowStateMaximized })
		h.do(func() {
			w.Hide()
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("State() after Hide from Maximized = %v, want Maximized", w.State())
			}
		})
		h.waitFor("WM UnmapNotify on Hide", func() bool { return !w.isMapped() })
		h.do(func() {
			if w.State() != platform.WindowStateMaximized {
				t.Errorf("State() while hidden after Maximized = %v, want Maximized", w.State())
			}
			w.Activate()
		})
		h.waitFor("WM remapped Maximized after Hide+Activate", func() bool {
			return w.isMapped() && w.State() == platform.WindowStateMaximized
		})
		h.do(func() {
			nw, nh := w.NormalSize()
			if nw != 440 || nh != 300 {
				t.Errorf("NormalSize() after Hide+Activate from Maximized = %vx%v, want 440x300", nw, nh)
			}
		})

		// Hide from FullScreen exits fullscreen to Normal, and Activate yields Normal at NormalSize.
		h.do(func() { w.SetFullScreen(true) })
		h.waitFor("WM FullScreen before Hide", func() bool { return w.State() == platform.WindowStateFullScreen })
		h.do(func() {
			w.Hide()
			if w.State() != platform.WindowStateNormal {
				t.Errorf("State() after Hide from FullScreen = %v, want Normal", w.State())
			}
		})
		h.waitFor("WM UnmapNotify after FullScreen Hide", func() bool { return !w.isMapped() })
		h.do(func() { w.Activate() })
		h.waitFor("WM remapped Normal after FullScreen Hide+Activate", func() bool {
			lw, lh, _ := w.Size()
			return w.isMapped() && w.State() == platform.WindowStateNormal && lw == 440 && lh == 300
		})
		h.do(w.Close)

		// 2. Initial State: Maximized (visible) and Hidden: true + initial FullScreen -> Activate.
		wInitMax := h.open(platform.WindowOptions{
			Title: "init-max", Width: 320, Height: 220,
			Resizable: true, State: platform.WindowStateMaximized,
		}, &recorder{})
		h.waitFor("initial State: Maximized", func() bool {
			return wInitMax.State() == platform.WindowStateMaximized
		})
		h.do(func() {
			nw, nh := wInitMax.NormalSize()
			if nw != 320 || nh != 220 {
				t.Errorf("init-max NormalSize() = %vx%v, want 320x220", nw, nh)
			}
		})
		h.do(wInitMax.Close)

		// FixedSize + Hidden + initial FullScreen: hidden reports Normal, first Activate enters FullScreen full screen.
		var wFixedFS *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "fixed-hidden-fs", Width: 300, Height: 200,
				Resizable: false, Hidden: true, State: platform.WindowStateFullScreen,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow: %v", err)
				return
			}
			wFixedFS = pw.(*window)
			if wFixedFS.State() != platform.WindowStateNormal {
				t.Errorf("hidden initial State() = %v, want Normal", wFixedFS.State())
			}
			wFixedFS.Activate()
		})
		if wFixedFS == nil {
			h.fatalf("wFixedFS was not created")
		}
		h.waitFor("FixedSize hidden initial FullScreen covers screen", func() bool {
			lw, lh, _ := wFixedFS.Size()
			return wFixedFS.isMapped() && wFixedFS.State() == platform.WindowStateFullScreen && lw >= 1000 && lh >= 700
		})
		h.do(func() { wFixedFS.SetFullScreen(false) })
		h.waitFor("FixedSize exits FullScreen back to 300x200", func() bool {
			lw, lh, _ := wFixedFS.Size()
			return wFixedFS.State() == platform.WindowStateNormal && lw == 300 && lh == 200
		})
		h.do(wFixedFS.Close)

		// 3. EWMH WM placement capture, move event, save/restore without frame drift,
		//    and clamping on oversized or out-of-bounds placement.
		rPl := &recorder{}
		wPl := h.open(platform.WindowOptions{
			Title: "wm-placement", Width: 320, Height: 220,
			MinWidth: 200, MinHeight: 160, Resizable: true,
		}, rPl)
		var initialPl string
		var initDec x11SavedPlacement
		h.waitFor("WM initial placement encoded", func() bool {
			if len(first(tx.property(wPl.id, p.atoms.wmState))) == 0 || !wPl.isMapped() {
				return false
			}
			initialPl = wPl.Placement()
			var ok bool
			initDec, ok = decodeX11Placement(initialPl)
			return ok
		})
		tx.sync()
		moveX, moveY := int32(120), int32(110)
		if initDec.x < 220 {
			moveX = 320
		}
		tx.x.moveWindow(tx.dpy, wPl.id, moveX, moveY)
		tx.sync()
		var movedPlStr string
		var movedPl x11SavedPlacement
		h.waitFor("WM move updates Moved() and Placement()", func() bool {
			movedPlStr = wPl.Placement()
			var ok bool
			movedPl, ok = decodeX11Placement(movedPlStr)
			return rPl.moves > 0 && ok && movedPlStr != initialPl
		})
		h.do(wPl.Close)

		// Re-open with saved placement + Maximized state -> normal size/position survive unmaximize.
		wRestored := h.open(platform.WindowOptions{
			Title: "wm-restored", Width: 320, Height: 220,
			MinWidth: 200, MinHeight: 160, Resizable: true,
			State: platform.WindowStateMaximized, Placement: movedPlStr,
		}, &recorder{})
		h.waitFor("restored window enters Maximized", func() bool {
			return wRestored.State() == platform.WindowStateMaximized
		})
		h.do(func() { wRestored.SetMaximized(false) })
		h.waitFor("restored window unmaximizes to Normal with preserved outer origin", func() bool {
			return wRestored.State() == platform.WindowStateNormal && wRestored.Placement() != ""
		})
		tx.sync()
		h.do(func() {
			got, ok := decodeX11Placement(wRestored.Placement())
			if !ok {
				t.Errorf("restored Placement() decode failed: %q", wRestored.Placement())
				return
			}
			if got.w != movedPl.w || got.h != movedPl.h {
				t.Errorf("restored size = %dx%d, want %dx%d", got.w, got.h, movedPl.w, movedPl.h)
			}
			dx := got.x - movedPl.x
			dy := got.y - movedPl.y
			if dx < -2 || dx > 2 || dy < -2 || dy > 2 {
				t.Errorf("restored outer origin = (%d,%d), want near (%d,%d) without frame drift",
					got.x, got.y, movedPl.x, movedPl.y)
			}
		})
		h.do(wRestored.Close)

		// Oversized window + out-of-bounds placement gets clamped into current workarea.
		oobPl := encodeX11Placement(x11SavedPlacement{
			x:       99999,
			y:       99999,
			w:       400,
			h:       300,
			frame:   movedPl.frame,
			output:  movedPl.output,
			monitor: movedPl.monitor,
			scale:   movedPl.scale,
		})
		wClamp := h.open(platform.WindowOptions{
			Title: "wm-clamp", Width: 4000, Height: 3000,
			MinWidth: 200, MinHeight: 150, Resizable: true,
			Placement: oobPl,
		}, &recorder{})
		h.waitFor("clamped window mapped inside workarea", func() bool {
			return wClamp.isMapped() && len(first(tx.property(wClamp.id, p.atoms.wmState))) > 0
		})
		tx.sync()
		h.do(func() {
			lw, lh, _ := wClamp.Size()
			if lw >= 4000 || lh >= 3000 {
				t.Errorf("oversized window not clamped to workarea: %vx%v", lw, lh)
			}
			got, ok := decodeX11Placement(wClamp.Placement())
			if !ok {
				t.Errorf("clamped Placement() invalid: %q", wClamp.Placement())
				return
			}
			if got.x > movedPl.monitor.x+movedPl.monitor.width || got.y > movedPl.monitor.y+movedPl.monitor.height {
				t.Errorf("clamped outer origin out of display: %+v vs %+v", got, movedPl.monitor)
			}
		})
		h.do(wClamp.Close)

		// MinWidth/MinHeight > WorkArea shrinks WM_NORMAL_HINTS PMinSize and keeps all 4 outer edges
		// (root origin + client size + _NET_FRAME_EXTENTS) inside WorkArea for both saved and unsaved SSD windows.
		for _, tc := range []struct {
			name string
			pl   string
		}{
			{name: "saved placement", pl: movedPlStr},
			{name: "no placement", pl: ""},
		} {
			wHugeMin := h.open(platform.WindowOptions{
				Title: "wm-huge-min-" + tc.name, Width: 500, Height: 400,
				MinWidth: 4000, MinHeight: 3000, Resizable: true,
				Placement: tc.pl,
			}, &recorder{})
			h.waitFor("huge-min ("+tc.name+") mapped inside workarea", func() bool {
				return wHugeMin.isMapped() && len(first(tx.property(wHugeMin.id, p.atoms.wmState))) > 0 &&
					len(longs(first(tx.property(wHugeMin.id, p.atoms.netFrameExtents)))) == 4
			})
			tx.sync()
			h.do(func() {
				lw, lh, _ := wHugeMin.Size()
				if lw >= 4000 || lh >= 3000 {
					t.Errorf("%s: MinWidth > WorkArea not clamped: %vx%v", tc.name, lw, lh)
				}
				displays := p.queryDisplays()
				if len(displays) == 0 {
					t.Errorf("%s: expected active EWMH workarea", tc.name)
					return
				}
				var cx, cy int32
				var child uint64
				if p.x.translateCoordinates(p.dpy, wHugeMin.id, p.root, 0, 0, &cx, &cy, &child) == 0 {
					t.Errorf("%s: translateCoordinates failed", tc.name)
					return
				}
				ext, extOK := wHugeMin.frameExtents()
				if !extOK {
					t.Errorf("%s: expected valid _NET_FRAME_EXTENTS", tc.name)
					return
				}
				outerR := x11Rect{
					x:      cx - int32(ext.Left),
					y:      cy - int32(ext.Top),
					width:  int32(wHugeMin.currentSize.w) + int32(ext.Left+ext.Right),
					height: int32(wHugeMin.currentSize.h) + int32(ext.Top+ext.Bottom),
				}
				work := displays[x11PickBestDisplayIndex(outerR, displays)].work
				if outerR.x < work.x || outerR.y < work.y ||
					outerR.x+outerR.width > work.x+work.width ||
					outerR.y+outerR.height > work.y+work.height {
					t.Errorf("%s: outer rect %+v overflowed workarea %+v (cx=%d cy=%d ext=%+v)",
						tc.name, outerR, work, cx, cy, ext)
				}
				hints := longs(first(tx.property(wHugeMin.id, 40)))
				if len(hints) < 7 || hints[0]&pMinSize == 0 ||
					hints[5] > int64(work.width-int32(ext.Left+ext.Right)) ||
					hints[6] > int64(work.height-int32(ext.Top+ext.Bottom)) {
					t.Errorf("%s: invalid/overflowed WM_NORMAL_HINTS PMinSize = %v vs work %+v ext %+v",
						tc.name, hints, work, ext)
				}
			})
			h.do(wHugeMin.Close)
		}

		// 7. Parent/child Dialog centering and EWMH modal/utility hints under Openbox WM.
		wOwner := h.open(platform.WindowOptions{
			Title: "wm-modal-owner", Width: 560, Height: 380, Resizable: true,
		}, &recorder{})
		h.waitFor("WM modal owner mapped", func() bool {
			return len(first(tx.property(wOwner.id, p.atoms.wmState))) > 0 && wOwner.isMapped()
		})
		tx.sync()
		var ownerOuter x11Rect
		h.do(func() {
			po, ok := wOwner.outerOrigin()
			if !ok {
				t.Fatal("wOwner outerOrigin() failed")
			}
			ext, _ := wOwner.frameExtents()
			ownerOuter = x11Rect{
				x:      po.x,
				y:      po.y,
				width:  int32(wOwner.currentSize.w) + int32(ext.Left+ext.Right),
				height: int32(wOwner.currentSize.h) + int32(ext.Top+ext.Bottom),
			}
		})
		wModalDlg := h.open(platform.WindowOptions{
			Title: "wm-modal-dlg", Width: 280, Height: 180, Resizable: true,
			Parent: wOwner, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
			TitleBar: platform.TitleBarOverlay,
		}, &recorder{})
		h.waitFor("WM modal dialog mapped", func() bool {
			return len(first(tx.property(wModalDlg.id, p.atoms.wmState))) > 0 && wModalDlg.isMapped()
		})
		tx.sync()
		h.do(func() {
			if tf := p.property32(wModalDlg.id, xaWMTransientFor, xaWindow); !slices.Equal(tf, []uint64{wOwner.id}) {
				t.Errorf("WM dialog WM_TRANSIENT_FOR = %v, want [%d]", tf, wOwner.id)
			}
			if wt := p.property32(wModalDlg.id, p.atoms.netWMWindowType, xaAtom); !slices.Equal(wt, []uint64{p.atoms.netWMWindowTypeDialog}) {
				t.Errorf("WM dialog _NET_WM_WINDOW_TYPE = %v, want [%d]", wt, p.atoms.netWMWindowTypeDialog)
			}
			if st := p.property32(wModalDlg.id, p.atoms.netWMState, xaAtom); !slices.Contains(st, p.atoms.netWMStateModal) || !slices.Contains(st, p.atoms.netWMStateSkipTaskbar) {
				t.Errorf("WM dialog _NET_WM_STATE = %v, want MODAL and SKIP_TASKBAR", st)
			}
			left, right, _ := wModalDlg.DrawnControls()
			for _, ctrl := range append(slices.Clone(left), right...) {
				if ctrl == platform.WindowControlMinimize || ctrl == platform.WindowControlMaximize {
					t.Errorf("WM dialog DrawnControls leaked %v (left=%v right=%v)", ctrl, left, right)
				}
			}
			if !slices.Contains(left, platform.WindowControlClose) && !slices.Contains(right, platform.WindowControlClose) {
				t.Errorf("WM dialog DrawnControls missing Close (left=%v right=%v)", left, right)
			}
			do, ok := wModalDlg.outerOrigin()
			if !ok {
				t.Fatal("wModalDlg outerOrigin() failed")
			}
			dExt, _ := wModalDlg.frameExtents()
			dlgCX := do.x + (int32(wModalDlg.currentSize.w)+int32(dExt.Left+dExt.Right))/2
			dlgCY := do.y + (int32(wModalDlg.currentSize.h)+int32(dExt.Top+dExt.Bottom))/2
			ownCX := ownerOuter.x + ownerOuter.width/2
			ownCY := ownerOuter.y + ownerOuter.height/2
			// Account for SSD top/bottom frame delta vs pre-map hint.
			if math.Abs(float64(dlgCX-ownCX)) > 32 || math.Abs(float64(dlgCY-ownCY)) > 48 {
				t.Errorf("WM modal dialog not centered over owner: dlgCenter=(%d,%d) ownerCenter=(%d,%d) ext=%+v",
					dlgCX, dlgCY, ownCX, ownCY, dExt)
			}
			wModalDlg.Close()
			wOwner.Close()
		})
	})
}

func TestX11GeometryRound2Fixes(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("uses mock EWMH root properties")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		tx.wmSupportWindow(p, p.atoms.netWMState, p.atoms.netWMStateHidden,
			p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen)
		defer tx.clearWMSupport(p)

		tx.x.selectInput(tx.dpy, tx.root, maskSubstructureNotify)
		drainClientMsgs := func(winID uint64) [][5]int64 {
			tx.sync()
			var out [][5]int64
			var ev xEvent
			for tx.x.checkTypedEvent(tx.dpy, evClientMessage, &ev) != 0 {
				m := eventAs[xClientMessageEvent](&ev)
				if m.Window == winID && m.MessageType == p.atoms.netWMState {
					out = append(out, m.Data)
				}
			}
			return out
		}
		setProp := func(winID uint64, atoms ...uint64) {
			if len(atoms) == 0 {
				tx.x.deleteProperty(tx.dpy, winID, p.atoms.netWMState)
			} else {
				tx.x.changeProperty(tx.dpy, winID, p.atoms.netWMState, xaAtom, 32,
					propModeReplace, (*byte)(unsafe.Pointer(&atoms[0])), int32(len(atoms)))
			}
			tx.sync()
		}
		setWMStateNormal := func(winID uint64) {
			vals := [2]uint64{1, 0}
			tx.x.changeProperty(tx.dpy, winID, p.atoms.wmState, p.atoms.wmState, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&vals[0])), 2)
			tx.sync()
		}

		// 1. Out-of-order stale confirms: Normal -> SetFullScreen(true) -> SetFullScreen(false) ->
		// stale WM FULLSCREEN confirm -> SetFullScreen(true) re-sends _NET_WM_STATE_ADD fullscreen,
		// and empty confirm keeps intent.fsRelaxed while fsDir == 1.
		w := h.open(platform.WindowOptions{
			Title: "x11-r2-flip", Width: 400, Height: 300, MaxWidth: 700, Resizable: true,
		}, &recorder{})
		setWMStateNormal(w.id)
		h.waitFor("w wmManaged", func() bool { return w.mapping.wmManaged })
		drainClientMsgs(w.id)
		h.do(func() {
			w.SetFullScreen(true)
			w.SetFullScreen(false) // intent.fsDir = -1
		})
		drainClientMsgs(w.id)
		setProp(w.id, p.atoms.netFullscreen)
		h.waitFor("stale FS confirm delivers property", func() bool { return w.observed.wmFullscreen })
		h.do(func() {
			if w.intent.fsDir != -1 {
				t.Errorf("stale FS confirm cleared intent.fsDir = %d, want -1", w.intent.fsDir)
			}
			w.SetFullScreen(true) // must emit ADD again because fsDir == -1 even while wmFullscreen == true
			if w.intent.fsDir != 1 || !w.intent.fsRelaxed {
				t.Errorf("SetFullScreen(true) after stale confirm: fsDir=%d fsRelaxed=%v",
					w.intent.fsDir, w.intent.fsRelaxed)
			}
		})
		msgs := drainClientMsgs(w.id)
		if len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netFullscreen {
			h.fatalf("re-SetFullScreen(true) ClientMessages = %+v, want single ADD fullscreen", msgs)
		}
		// Intermediate empty _NET_WM_STATE while fsDir==1 must NOT clear fsRelaxed.
		setProp(w.id)
		h.waitFor("intermediate Normal clears wmFullscreen", func() bool { return !w.observed.wmFullscreen })
		h.do(func() {
			if !w.intent.fsRelaxed || w.intent.fsDir != 1 {
				t.Errorf("intermediate Normal broke fsRelaxed=%v fsDir=%d", w.intent.fsRelaxed, w.intent.fsDir)
			}
		})
		setProp(w.id, p.atoms.netFullscreen)
		h.waitFor("final FS confirm clears fsDir", func() bool { return w.observed.wmFullscreen && w.intent.fsDir == 0 })

		// Exit FS cleanly then verify SetMaximized stale confirm flip-flop too.
		h.do(func() { w.SetFullScreen(false) })
		setProp(w.id)
		h.waitFor("Normal before max flip-flop", func() bool { return w.State() == platform.WindowStateNormal && w.intent.fsDir == 0 })
		drainClientMsgs(w.id)
		h.do(func() {
			w.SetMaximized(true)
			w.SetMaximized(false) // intent.maxDir = -1
		})
		drainClientMsgs(w.id)
		setProp(w.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("stale Max confirm", func() bool { return w.observed.wmMaximized })
		h.do(func() {
			if w.intent.maxDir != -1 {
				t.Errorf("stale Max confirm cleared intent.maxDir = %d, want -1", w.intent.maxDir)
			}
			w.SetMaximized(true) // must emit ADD again because maxDir == -1 even while wmMaximized == true
		})
		msgs = drainClientMsgs(w.id)
		if len(msgs) != 1 || msgs[0][0] != netWMStateAdd ||
			uint64(msgs[0][1]) != p.atoms.netMaximizedVert || uint64(msgs[0][2]) != p.atoms.netMaximizedHorz {
			h.fatalf("re-SetMaximized(true) ClientMessages = %+v", msgs)
		}
		h.do(w.Close)

		// 2. FixedSize FullScreen -> false -> true -> stale empty -> confirm FullScreen preserves relaxed hints.
		wFixFS := h.open(platform.WindowOptions{
			Title: "x11-r2-fixfs", Width: 360, Height: 240, Resizable: false,
		}, &recorder{})
		setWMStateNormal(wFixFS.id)
		h.waitFor("wFixFS wmManaged", func() bool { return wFixFS.mapping.wmManaged })
		h.do(func() { wFixFS.SetFullScreen(true) })
		setProp(wFixFS.id, p.atoms.netFullscreen)
		h.waitFor("FixedSize FullScreen settled", func() bool { return wFixFS.State() == platform.WindowStateFullScreen && wFixFS.intent.fsDir == 0 })
		h.do(func() {
			wFixFS.SetFullScreen(false)
			wFixFS.SetFullScreen(true) // intent.fsDir = 1
		})
		setProp(wFixFS.id) // stale Normal from intermediate false
		h.waitFor("FixedSize stale Normal processed", func() bool { return !wFixFS.observed.wmFullscreen })
		h.do(func() {
			if !wFixFS.intent.fsRelaxed || wFixFS.intent.fsDir != 1 {
				t.Errorf("FixedSize stale Normal dropped fsRelaxed=%v fsDir=%d", wFixFS.intent.fsRelaxed, wFixFS.intent.fsDir)
			}
		})
		if hints := longs(first(tx.property(wFixFS.id, 40))); len(hints) >= 9 && hints[0]&pMaxSize != 0 {
			h.fatalf("FixedSize stale Normal restored pMaxSize while fsDir==1: %v", hints)
		}
		setProp(wFixFS.id, p.atoms.netFullscreen)
		h.waitFor("FixedSize FullScreen re-confirmed", func() bool { return wFixFS.observed.wmFullscreen && wFixFS.intent.fsDir == 0 })
		h.do(wFixFS.Close)

		// 3. Hidden:true + initial State:FullScreen FixedSize window rejected on first Activate():
		// maps as plain FixedSize until WM_STATE=Normal, emits 1 fullscreen ADD + timeout restores FixedSize hints.
		var wInitRej *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "x11-r2-init-rej", Width: 300, Height: 200,
				Resizable: false, Hidden: true, State: platform.WindowStateFullScreen,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow: %v", err)
				return
			}
			wInitRej = pw.(*window)
			wInitRej.Activate()
		})
		if wInitRej == nil {
			h.fatalf("wInitRej was not created")
		}
		h.waitFor("wInitRej first MapNotify", func() bool { return wInitRej.isMapped() })
		drainClientMsgs(wInitRej.id)
		setProp(wInitRej.id)          // empty _NET_WM_STATE
		setWMStateNormal(wInitRej.id) // WM manages window -> triggers 1 initial ADD fullscreen + fsDeadline
		h.waitFor("wInitRej initial fullscreen request armed", func() bool {
			return wInitRej.mapping.wmManaged && wInitRej.intent.fsRelaxed && !wInitRej.intent.fsDeadline.IsZero()
		})
		if msgs := drainClientMsgs(wInitRej.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netFullscreen {
			h.fatalf("wInitRej post-WM_STATE ClientMessages = %+v, want 1 ADD fullscreen", msgs)
		}
		h.waitFor("rejected initial FullScreen timeout restores FixedSize limits", func() bool {
			return !wInitRej.intent.fsRelaxed && !wInitRej.lastHints.suspendMax
		})
		h.do(func() {
			if wInitRej.State() != platform.WindowStateNormal || wInitRej.intent.fsDir != 1 {
				t.Errorf("rejected initial FullScreen state=%v fsDir=%d", wInitRej.State(), wInitRej.intent.fsDir)
			}
		})
		s := p.scale
		if hints := longs(first(tx.property(wInitRej.id, 40))); len(hints) < 9 ||
			hints[0]&pMaxSize == 0 ||
			hints[5] != int64(physical(300, s)) || hints[6] != int64(physical(200, s)) ||
			hints[7] != int64(physical(300, s)) || hints[8] != int64(physical(200, s)) {
			h.fatalf("rejected initial FullScreen WM_NORMAL_HINTS = %v", hints)
		}
		h.do(wInitRej.Close)

		// 4. Same-batch SetSize(500, 350) followed by SetSize(400, 300) back to current size
		// before ConfigureNotify must not short-circuit on stale currentSize.
		wBatch := h.open(platform.WindowOptions{
			Title: "x11-r2-batch-resize", Width: 400, Height: 300, Resizable: false,
		}, &recorder{})
		expW, expH := physical(400, s), physical(300, s)
		h.waitFor("wBatch initial 400x300 settled", func() bool {
			return wBatch.isMapped() && wBatch.currentSize.w == expW && wBatch.currentSize.h == expH
		})
		h.do(func() {
			wBatch.SetSize(500, 350)
			wBatch.SetSize(400, 300) // must revert resizeWindow & hints instead of returning early
			wBatch.SetSize(400, 300) // idempotent while pendingResize.target == expW x expH
			if wBatch.pendingResize.target != (x11Size{w: expW, h: expH}) {
				t.Errorf("pendingResize.target = %+v, want %dx%d", wBatch.pendingResize.target, expW, expH)
			}
		})
		h.waitFor("wBatch settles back to 400x300", func() bool {
			lw, lh, _ := wBatch.Size()
			return wBatch.pendingResize.target == (x11Size{}) && lw == 400 && lh == 300
		})
		if gw, gh := tx.size(wBatch.id); gw != expW || gh != expH {
			h.fatalf("X window final geometry = %dx%d, want %dx%d", gw, gh, expW, expH)
		}
		if hints := longs(first(tx.property(wBatch.id, 40))); len(hints) < 9 ||
			hints[5] != int64(expW) || hints[6] != int64(expH) ||
			hints[7] != int64(expW) || hints[8] != int64(expH) {
			h.fatalf("batch SetSize revert WM_NORMAL_HINTS = %v", hints)
		}
		h.do(func() {
			wBatch.SetSize(460, 320)
			wBatch.Hide()
			if wBatch.pendingResize.target != (x11Size{}) {
				t.Errorf("Hide left pendingResize.target=%+v", wBatch.pendingResize.target)
			}
			wBatch.Close()
		})
	})
}

func TestX11GeometryHardenedStateMachine(t *testing.T) {
	if os.Getenv("AMBI_X11_TEST_WM") == "1" {
		t.Skip("uses mock EWMH root properties")
	}
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		tx.wmSupportWindow(p, p.atoms.netWMState, p.atoms.netWMStateHidden,
			p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz, p.atoms.netFullscreen)
		defer tx.clearWMSupport(p)

		tx.x.selectInput(tx.dpy, tx.root, maskSubstructureNotify)
		drainClientMsgs := func(winID uint64) [][5]int64 {
			tx.sync()
			var out [][5]int64
			var ev xEvent
			for tx.x.checkTypedEvent(tx.dpy, evClientMessage, &ev) != 0 {
				m := eventAs[xClientMessageEvent](&ev)
				if m.Window == winID && m.MessageType == p.atoms.netWMState {
					out = append(out, m.Data)
				}
			}
			return out
		}
		setProp := func(winID uint64, atoms ...uint64) {
			if len(atoms) == 0 {
				tx.x.deleteProperty(tx.dpy, winID, p.atoms.netWMState)
			} else {
				tx.x.changeProperty(tx.dpy, winID, p.atoms.netWMState, xaAtom, 32,
					propModeReplace, (*byte)(unsafe.Pointer(&atoms[0])), int32(len(atoms)))
			}
			tx.sync()
		}
		setWMStateNormal := func(winID uint64) {
			vals := [2]uint64{1, 0}
			tx.x.changeProperty(tx.dpy, winID, p.atoms.wmState, p.atoms.wmState, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&vals[0])), 2)
			tx.sync()
		}

		// 1. Cross-batch reordering (enter & exit):
		// Batch 1 delivers ConfigureNotify(900x620) before Batch 2 delivers _NET_WM_STATE=MAXIMIZED.
		// Candidate normal geometry must be invalidated without polluting NormalSize.
		w := h.open(platform.WindowOptions{
			Title: "x11-hardened", Width: 400, Height: 300,
			MinWidth: 200, MinHeight: 150, MaxWidth: 700, Resizable: true,
		}, &recorder{})
		setWMStateNormal(w.id)
		h.waitFor("w wmManaged", func() bool { return w.mapping.wmManaged })
		tx.x.resizeWindow(tx.dpy, w.id, physical(900, p.scale), physical(620, p.scale))
		tx.sync()
		h.waitFor("batch 1 ConfigureNotify stages normalCandidate", func() bool {
			return w.currentSize.w == physical(900, p.scale) && w.normalCandidate.active
		})
		// Batch 2 arrives before 20ms grace expires.
		setProp(w.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("batch 2 MAXIMIZED invalidates normalCandidate", func() bool {
			return w.State() == platform.WindowStateMaximized && !w.normalCandidate.active
		})
		time.Sleep(x11NormalCandidateGrace + 15*time.Millisecond)
		h.do(func() {
			nw, nh := w.NormalSize()
			if nw != 400 || nh != 300 {
				t.Errorf("cross-batch enter polluted NormalSize to %vx%v, want 400x300", nw, nh)
			}
		})

		// Reverse cross-batch exit: Batch 1 clears _NET_WM_STATE while 900x620, Batch 2 resizes to 400x300.
		setProp(w.id)
		h.waitFor("batch 1 exit to Normal keeps NormalSize=400x300", func() bool {
			return w.State() == platform.WindowStateNormal
		})
		h.do(func() {
			nw, nh := w.NormalSize()
			if nw != 400 || nh != 300 {
				t.Errorf("exit batch 1 corrupted NormalSize = %vx%v", nw, nh)
			}
		})
		tx.x.resizeWindow(tx.dpy, w.id, physical(400, p.scale), physical(300, p.scale))
		tx.sync()
		h.waitFor("exit batch 2 settles 400x300", func() bool {
			lw, _, _ := w.Size()
			return lw == 400 && !w.normalCandidate.active
		})

		// 2. User drag resize (< 20ms) immediately followed by SetMaximized(true) commits normalCandidate
		// via prepareStateTransition before locking Maximized.
		tx.x.resizeWindow(tx.dpy, w.id, physical(640, p.scale), physical(420, p.scale))
		tx.sync()
		h.waitFor("external drag 640x420 stages candidate", func() bool {
			return w.currentSize.w == physical(640, p.scale) && w.normalCandidate.active
		})
		h.do(func() {
			w.SetMaximized(true)
			nw, nh := w.NormalSize()
			if nw != 640 || nh != 420 || w.normalCandidate.active {
				t.Errorf("prepareStateTransition failed to commit dragged NormalSize: %vx%v active=%v",
					nw, nh, w.normalCandidate.active)
			}
		})
		setProp(w.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("maximized after quick drag", func() bool { return w.State() == platform.WindowStateMaximized })
		setProp(w.id)
		tx.x.resizeWindow(tx.dpy, w.id, physical(640, p.scale), physical(420, p.scale))
		tx.sync()
		h.waitFor("restored after quick drag maximize", func() bool {
			lw, _, _ := w.Size()
			return w.State() == platform.WindowStateNormal && lw == 640
		})

		// 3. WM-initiated state transitions automatically toggle limits hints without API calls.
		setProp(w.id, p.atoms.netFullscreen)
		h.waitFor("WM-initiated fullscreen", func() bool { return w.State() == platform.WindowStateFullScreen })
		if hints := longs(first(tx.property(w.id, 40))); len(hints) >= 9 && hints[0]&pMaxSize != 0 {
			h.fatalf("WM-initiated fullscreen did not suspend pMaxSize: %v", hints)
		}
		setProp(w.id)
		h.waitFor("WM-initiated fullscreen exit", func() bool { return w.State() == platform.WindowStateNormal })
		if hints := longs(first(tx.property(w.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 {
			h.fatalf("WM-initiated fullscreen exit did not restore pMaxSize: %v", hints)
		}
		h.do(w.Close)

		// 4. Silent fullscreen rejection timeout restores hints while keeping fsDir=1, allows retry,
		// handles late WM acceptance, and still sends REMOVE on SetFullScreen(false).
		wTO := h.open(platform.WindowOptions{
			Title: "x11-fs-timeout", Width: 320, Height: 220, Resizable: false,
		}, &recorder{})
		setWMStateNormal(wTO.id)
		h.waitFor("wTO wmManaged", func() bool { return wTO.mapping.wmManaged })
		drainClientMsgs(wTO.id)
		h.do(func() { wTO.SetFullScreen(true) })
		if hints := longs(first(tx.property(wTO.id, 40))); len(hints) >= 9 && hints[0]&pMaxSize != 0 {
			h.fatalf("SetFullScreen did not relax FixedSize hints: %v", hints)
		}
		drainClientMsgs(wTO.id)
		h.waitFor("fullscreen rejection timeout restores FixedSize hints", func() bool {
			return !wTO.intent.fsRelaxed && !wTO.lastHints.suspendMax && wTO.intent.fsDir == 1
		})
		if hints := longs(first(tx.property(wTO.id, 40))); len(hints) < 9 || hints[0]&pMaxSize == 0 {
			h.fatalf("fullscreen timeout did not restore pMaxSize hints: %v", hints)
		}
		// Timeout ended enter debouncing so a retry sends ADD again.
		h.do(func() { wTO.SetFullScreen(true) })
		if msgs := drainClientMsgs(wTO.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netFullscreen {
			h.fatalf("retry after fullscreen timeout ClientMessages = %+v", msgs)
		}
		// Expire again, then test late acceptance -> hints relax -> SetFullScreen(false) emits REMOVE!
		h.waitFor("second fullscreen rejection timeout", func() bool { return !wTO.intent.fsRelaxed && wTO.intent.fsDir == 1 })
		setProp(wTO.id, p.atoms.netFullscreen)
		h.waitFor("late fullscreen acceptance relaxes hints again", func() bool {
			return wTO.State() == platform.WindowStateFullScreen && wTO.lastHints.suspendMax
		})
		drainClientMsgs(wTO.id)
		h.do(func() { wTO.SetFullScreen(false) })
		if msgs := drainClientMsgs(wTO.id); len(msgs) != 1 || msgs[0][0] != netWMStateRemove || uint64(msgs[0][1]) != p.atoms.netFullscreen {
			h.fatalf("SetFullScreen(false) after late acceptance ClientMessages = %+v", msgs)
		}
		h.do(wTO.Close)

		// 5. Plain initial mapping waits for BOTH MapNotify and fresh PropertyNotify(WM_STATE)
		// in either arrival order and emits the EWMH initial request once.
		var wOrderA *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "order-a", Width: 300, Height: 200, Resizable: true, State: platform.WindowStateMaximized,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow order-a: %v", err)
				return
			}
			wOrderA = pw.(*window)
		})
		h.waitFor("order-a MapNotify", func() bool { return wOrderA.isMapped() })
		if msgs := drainClientMsgs(wOrderA.id); len(msgs) != 0 {
			h.fatalf("order-a emitted ClientMessage before WM_STATE: %+v", msgs)
		}
		setWMStateNormal(wOrderA.id)
		h.waitFor("order-a WM_STATE flushes 1 initial maximize", func() bool { return wOrderA.mapping.wmManaged })
		if msgs := drainClientMsgs(wOrderA.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("order-a post-WM_STATE ClientMessages = %+v, want single ADD maximize", msgs)
		}
		// Order B (Hide -> Activate): residual WM_STATE on property before MapNotify without PropertyNotify does NOT flush;
		// only fresh PropertyNotify(WM_STATE) flush on MapNotify -> 1 request.
		h.do(func() {
			setProp(wOrderA.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		})
		h.waitFor("order-a settled Maximized", func() bool { return wOrderA.State() == platform.WindowStateMaximized })
		h.do(wOrderA.Hide)
		h.waitFor("order-a Hide unmaps", func() bool { return !wOrderA.isMapped() })
		setProp(wOrderA.id) // simulate WM withdrawing previous _NET_WM_STATE while leaving stale WM_STATE property
		drainClientMsgs(wOrderA.id)
		h.do(wOrderA.Activate)
		h.waitFor("order-a Activate MapNotify", func() bool { return wOrderA.isMapped() })
		if wOrderA.mapping.wmManaged {
			t.Fatal("residual pre-hide WM_STATE wrongly set wmManaged on Activate")
		}
		if msgs := drainClientMsgs(wOrderA.id); len(msgs) != 0 {
			h.fatalf("Activate emitted EWMH request without fresh WM_STATE: %+v", msgs)
		}
		setWMStateNormal(wOrderA.id)
		h.waitFor("order-a fresh WM_STATE after Activate", func() bool { return wOrderA.mapping.wmManaged })
		if msgs := drainClientMsgs(wOrderA.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("order-a remap ClientMessages = %+v, want single ADD maximize", msgs)
		}
		h.do(wOrderA.Close)

		// 6. P1-5: Calling SetMaximized / SetFullScreen in the MapNotify -> WM_STATE gap queues intent
		// until PropertyNotify(WM_STATE=Normal) arrives under EWMH.
		var wGap *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "x11-gap", Width: 340, Height: 240, Resizable: true,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow x11-gap: %v", err)
				return
			}
			wGap = pw.(*window)
		})
		h.waitFor("x11-gap MapNotify without WM_STATE", func() bool { return wGap.isMapped() && !wGap.mapping.wmManaged })
		h.do(func() {
			wGap.SetMaximized(true)
			if wGap.mapping.pendingMax != 1 {
				t.Errorf("gap SetMaximized pendingMax = %d, want 1", wGap.mapping.pendingMax)
			}
		})
		if msgs := drainClientMsgs(wGap.id); len(msgs) != 0 {
			h.fatalf("gap SetMaximized emitted prematurely before WM_STATE: %+v", msgs)
		}
		setWMStateNormal(wGap.id)
		h.waitFor("x11-gap wmManaged flushes pendingMax", func() bool { return wGap.mapping.wmManaged })
		if msgs := drainClientMsgs(wGap.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("x11-gap post-WM_STATE ClientMessages = %+v, want 1 ADD maximize", msgs)
		}
		h.do(wGap.Close)

		var wGapFS *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "x11-gap-fs", Width: 340, Height: 240, MaxWidth: 500, Resizable: true,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow x11-gap-fs: %v", err)
				return
			}
			wGapFS = pw.(*window)
		})
		h.waitFor("x11-gap-fs MapNotify without WM_STATE", func() bool { return wGapFS.isMapped() && !wGapFS.mapping.wmManaged })
		h.do(func() {
			wGapFS.SetFullScreen(true)
			if wGapFS.mapping.pendingFS != 1 {
				t.Errorf("gap SetFullScreen pendingFS = %d, want 1", wGapFS.mapping.pendingFS)
			}
		})
		if msgs := drainClientMsgs(wGapFS.id); len(msgs) != 0 {
			h.fatalf("gap SetFullScreen emitted prematurely before WM_STATE: %+v", msgs)
		}
		setWMStateNormal(wGapFS.id)
		h.waitFor("x11-gap-fs wmManaged flushes pendingFS", func() bool { return wGapFS.mapping.wmManaged })
		if msgs := drainClientMsgs(wGapFS.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netFullscreen {
			h.fatalf("x11-gap-fs post-WM_STATE ClientMessages = %+v, want 1 ADD fullscreen", msgs)
		}
		h.do(wGapFS.Close)

		// 7. Design A (XNextRequest + mapSerial): stale MapNotify / PropertyNotify(WM_STATE) with nonzero
		// Serial < mapSerial after fast Hide -> Activate must NOT flush pendingState or mark wmManaged.
		var wSer *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "x11-serial", Width: 300, Height: 200, Resizable: true,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow x11-serial: %v", err)
				return
			}
			wSer = pw.(*window)
		})
		h.waitFor("x11-serial initial MapNotify", func() bool { return wSer.isMapped() })
		setWMStateNormal(wSer.id)
		h.waitFor("x11-serial initial wmManaged", func() bool { return wSer.mapping.wmManaged })
		setProp(wSer.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("x11-serial Maximized", func() bool { return wSer.State() == platform.WindowStateMaximized })
		h.do(func() {
			wSer.Hide()
			tx.x.deleteProperty(tx.dpy, wSer.id, p.atoms.netWMState)
			tx.x.deleteProperty(tx.dpy, wSer.id, p.atoms.wmState)
			tx.sync()
			wSer.Activate()
			// Simulate WM finishing withdraw before mapWithSerial starts the new mapping generation.
			var wdEv xEvent
			wpe := eventAs[xPropertyEvent](&wdEv)
			wpe.Type, wpe.Window, wpe.Atom, wpe.State = evPropertyNotify, wSer.id, p.atoms.wmState, 1
			wSer.handle(&wdEv)
			curSerial := wSer.mapping.mapSerial
			if curSerial == 0 {
				t.Fatal("mapWithSerial left mapSerial == 0")
			}
			// Inject stale pre-map events with Serial < curSerial while mapping.phase == x11MapMapping.
			var staleMap, staleProp xEvent
			ma := staleMap.any()
			ma.Type, ma.Window, ma.Serial = evMapNotify, wSer.id, curSerial-1
			wSer.handle(&staleMap)
			pe := eventAs[xPropertyEvent](&staleProp)
			pe.Type, pe.Window, pe.Atom, pe.State, pe.Serial = evPropertyNotify, wSer.id, p.atoms.wmState, 0, curSerial-1
			wSer.handle(&staleProp)
			if wSer.isMapped() || wSer.mapping.wmManaged {
				t.Fatalf("stale Serial=%d(<%d) mutated mapped=%v wmManaged=%v", curSerial-1, curSerial, wSer.isMapped(), wSer.mapping.wmManaged)
			}
		})
		h.waitFor("x11-serial real MapNotify", func() bool { return wSer.isMapped() })
		drainClientMsgs(wSer.id)
		setWMStateNormal(wSer.id)
		h.waitFor("x11-serial current WM_STATE", func() bool { return wSer.mapping.wmManaged })
		if msgs := drainClientMsgs(wSer.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("x11-serial current WM_STATE ClientMessages = %+v, want 1 ADD maximize", msgs)
		}
		h.do(wSer.Close)

		// 8. P1-1 + P1-2: pendingResize preserves target across unmapped ConfigureNotify, avoids
		// same-batch misattribution, clears stale target on timeout, and notifies Resized on normalCandidate commit.
		// A: Unmapped ConfigureNotify must not consume pendingResize early before pumpEvents.
		wPR := h.open(platform.WindowOptions{
			Title: "x11-pending-resize", Width: 300, Height: 200, Resizable: false,
		}, &recorder{})
		h.do(func() {
			expTarget := x11Size{w: physical(420, p.scale), h: physical(320, p.scale)}
			wPR.mapping.phase = x11MapMapping
			wPR.pendingResize = x11PendingResize{target: expTarget, deadline: time.Now().Add(x11PendingResizeTimeout)}
			var cfg xEvent
			ce := eventAs[xConfigureEvent](&cfg)
			ce.Type, ce.xAnyEvent.Window, ce.Window = evConfigureNotify, wPR.id, wPR.id
			ce.Width, ce.Height = int32(expTarget.w), int32(expTarget.h)
			wPR.handle(&cfg)
			if wPR.pendingResize.target != expTarget {
				t.Errorf("evConfigureNotify consumed pendingResize early: %+v", wPR.pendingResize)
			}
			// Restore clean state matching actual X window size before C.
			wPR.mapping.phase = x11MapMapped
			wPR.pendingResize = x11PendingResize{}
			wPR.currentSize = wPR.normalGeom
			wPR.resizePending = false
		})
		// C: Simulate WM rejecting SetSize(520,380) by forcing size back to 300x200 in the same round-trip;
		// pendingResize expires after 200ms and restores FixedSize WM_NORMAL_HINTS to 300x200.
		h.do(func() {
			wPR.SetSize(520, 380)
			if wPR.pendingResize.target == (x11Size{}) {
				t.Fatal("SetSize(520,380) did not arm pendingResize")
			}
			tx.x.resizeWindow(tx.dpy, wPR.id, physical(300, p.scale), physical(200, p.scale))
			tx.sync()
		})
		h.waitFor("rejected SetSize pendingResize expires", func() bool {
			return wPR.pendingResize.target == (x11Size{}) && wPR.currentSize.w == physical(300, p.scale)
		})
		if hints := longs(first(tx.property(wPR.id, 40))); len(hints) < 9 ||
			hints[5] != int64(physical(300, p.scale)) || hints[7] != int64(physical(300, p.scale)) {
			h.fatalf("expired pendingResize did not restore FixedSize hints to 300x200: %v", hints)
		}
		h.do(wPR.Close)

		// B: Same-batch ConfigureNotify(360,240) immediately overwritten by ConfigureNotify(500,340)
		// must NOT misattribute 360x240 as committed NormalSize before batch end.
		wBatchOW := h.open(platform.WindowOptions{
			Title: "x11-batch-overwrite", Width: 400, Height: 300, Resizable: true,
		}, &recorder{})
		h.do(func() {
			wBatchOW.SetSize(360, 240)
			tx.x.resizeWindow(tx.dpy, wBatchOW.id, physical(500, p.scale), physical(340, p.scale))
			tx.sync()
		})
		h.waitFor("batch overwrite sees 500x340", func() bool {
			return wBatchOW.currentSize.w == physical(500, p.scale)
		})
		h.do(func() {
			if nw, nh := wBatchOW.NormalSize(); nw != 400 || nh != 300 {
				t.Errorf("same-batch overwrite corrupted NormalSize to %vx%v, want 400x300", nw, nh)
			}
			wBatchOW.Close()
		})

		// P1-2: tryCommitNormalCandidate triggers h.Resized when normalCandidate commits after 20ms grace,
		// AND P1-4: maximize timeout keeps maxDir=1 without blocking future normalCandidate commits.
		rNotify := &recorder{}
		wN := h.open(platform.WindowOptions{
			Title: "x11-cand-notify", Width: 400, Height: 300, Resizable: true,
		}, rNotify)
		setWMStateNormal(wN.id)
		h.waitFor("wN wmManaged", func() bool { return wN.mapping.wmManaged })
		h.do(func() { wN.SetMaximized(true) }) // WM does not answer -> 200ms timeout
		h.waitFor("maximize timeout clears maxDeadline while keeping maxDir=1", func() bool {
			return wN.intent.maxDir == 1 && wN.intent.maxDeadline.IsZero()
		})
		var beforeResizes int
		h.do(func() { beforeResizes = len(rNotify.resized) })
		tx.x.resizeWindow(tx.dpy, wN.id, physical(555, p.scale), physical(415, p.scale))
		tx.sync()
		h.waitFor("wN candidate commits NormalSize and notifies Resized", func() bool {
			nw, nh := wN.NormalSize()
			return !wN.normalCandidate.active && nw == 555 && nh == 415 && len(rNotify.resized) >= beforeResizes+2
		})
		// P2-1: After maximize timeout, ToggleMaximize uses observed state (!wmMaximized -> ADD) instead of timed-out maxDir.
		drainClientMsgs(wN.id)
		h.do(wN.ToggleMaximize)
		if msgs := drainClientMsgs(wN.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("ToggleMaximize after maximize timeout ClientMessages = %+v, want ADD", msgs)
		}
		h.do(func() { wN.SetMaximized(false) })
		if msgs := drainClientMsgs(wN.id); len(msgs) != 1 || msgs[0][0] != netWMStateRemove || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("SetMaximized(false) after timed-out enter omitted REMOVE: %+v", msgs)
		}

		// 9. P1-3: WM iconify delivering UnmapNotify BEFORE PropertyNotify(WM_STATE=Iconic / _NET_WM_STATE_HIDDEN)
		// must still reconcile and publish WindowStateMinimized.
		var unmapEv xEvent
		ua := unmapEv.any()
		ua.Type, ua.Window = evUnmapNotify, wN.id
		h.do(func() { wN.handle(&unmapEv) })
		if wN.isMapped() {
			t.Fatal("evUnmapNotify did not transition mapping.phase out of Mapped")
		}
		valsIconic := [2]uint64{icccmIconicState, 0}
		tx.x.changeProperty(tx.dpy, wN.id, p.atoms.wmState, p.atoms.wmState, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&valsIconic[0])), 2)
		setProp(wN.id, p.atoms.netWMStateHidden)
		h.waitFor("UnmapNotify before WM_STATE=Iconic reconciles Minimized", func() bool {
			return wN.State() == platform.WindowStateMinimized
		})
		h.do(wN.Close)

		// 10. D2572 x11MapWithdrawing:
		// A: Authoritative WM_STATE=WithdrawnState (0) completes withdraw well before 180ms and triggers delayed Activate() map.
		wWD := h.open(platform.WindowOptions{
			Title: "x11-withdraw-auth", Width: 320, Height: 220, Resizable: true,
		}, &recorder{})
		setWMStateNormal(wWD.id)
		h.waitFor("wWD wmManaged", func() bool { return wWD.mapping.wmManaged })
		setProp(wWD.id, p.atoms.netMaximizedVert, p.atoms.netMaximizedHorz)
		h.waitFor("wWD Maximized before Hide", func() bool { return wWD.State() == platform.WindowStateMaximized })
		var wdStart time.Time
		var wdDeadline time.Time
		h.do(func() {
			wdStart = time.Now()
			wWD.Hide()
			wdDeadline = wWD.mapping.withdrawDeadline
			if wWD.mapping.phase != x11MapWithdrawing || wdDeadline.IsZero() {
				t.Fatalf("Hide on managed window did not enter x11MapWithdrawing: phase=%v deadline=%v",
					wWD.mapping.phase, wdDeadline)
			}
			wWD.Activate()
			if wWD.hidden || wWD.mapping.phase != x11MapWithdrawing || wWD.isMapped() {
				t.Fatalf("Activate while withdrawing must keep x11MapWithdrawing until WM_STATE confirms: hidden=%v phase=%v",
					wWD.hidden, wWD.mapping.phase)
			}
			// Inject stale Normal WM_STATE + MapNotify while still withdrawing: must NOT jump to Mapped/Managed.
			var staleProp, staleMap xEvent
			spe := eventAs[xPropertyEvent](&staleProp)
			spe.Type, spe.Window, spe.Atom, spe.State = evPropertyNotify, wWD.id, p.atoms.wmState, 0
			wWD.handle(&staleProp)
			sma := staleMap.any()
			sma.Type, sma.Window = evMapNotify, wWD.id
			wWD.handle(&staleMap)
			if wWD.mapping.phase != x11MapWithdrawing || wWD.mapping.wmManaged {
				t.Fatalf("stale events broke x11MapWithdrawing: phase=%v wmManaged=%v",
					wWD.mapping.phase, wWD.mapping.wmManaged)
			}
		})
		// Deliver authoritative WithdrawnState (0) -> must confirm well below x11WithdrawTimeout (180ms), not timeout fallback.
		setProp(wWD.id) // clear old _NET_WM_STATE
		ackSent := time.Now()
		valsWithdrawn := [2]uint64{0, 0}
		tx.x.changeProperty(tx.dpy, wWD.id, p.atoms.wmState, p.atoms.wmState, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&valsWithdrawn[0])), 2)
		tx.sync()
		h.waitFor("WithdrawnState(0) completes withdraw and remaps", func() bool {
			return wWD.mapping.phase == x11MapMapped && wWD.isMapped()
		})
		if totalElapsed, ackElapsed := time.Since(wdStart), time.Since(ackSent); totalElapsed >= 90*time.Millisecond ||
			ackElapsed >= 60*time.Millisecond || !time.Now().Before(wdDeadline) {
			h.fatalf("WithdrawnState(0) settled too slowly (masked by 180ms timeout?): total=%v ack=%v rem=%v",
				totalElapsed, ackElapsed, time.Until(wdDeadline))
		}
		drainClientMsgs(wWD.id)
		setWMStateNormal(wWD.id)
		h.waitFor("wWD post-withdraw wmManaged", func() bool { return wWD.mapping.wmManaged })
		if msgs := drainClientMsgs(wWD.id); len(msgs) != 1 || msgs[0][0] != netWMStateAdd || uint64(msgs[0][1]) != p.atoms.netMaximizedVert {
			h.fatalf("wWD post-withdraw ClientMessages = %+v, want 1 ADD maximize", msgs)
		}
		h.do(wWD.Close)

		// B: Lightweight WM that never clears WM_STATE after Hide -> idle event loop nextTimeout() / expireTimeouts()
		// wakes and releases Activate() remap at 180ms without high-frequency Post polling.
		wLight := h.open(platform.WindowOptions{
			Title: "x11-withdraw-timeout", Width: 320, Height: 220, Resizable: true,
		}, &recorder{})
		setWMStateNormal(wLight.id)
		h.waitFor("wLight wmManaged", func() bool { return wLight.mapping.wmManaged })
		h.do(func() {
			wLight.Hide()
			if wLight.mapping.phase != x11MapWithdrawing {
				t.Fatalf("wLight Hide phase = %v, want x11MapWithdrawing", wLight.mapping.phase)
			}
			wLight.Activate()
			if wLight.mapping.phase != x11MapWithdrawing || wLight.hidden {
				t.Fatalf("wLight Activate phase=%v hidden=%v", wLight.mapping.phase, wLight.hidden)
			}
			due := wLight.nextTimeout(time.Now())
			if due.IsZero() || !due.Equal(wLight.mapping.withdrawDeadline) {
				t.Fatalf("wLight nextTimeout = %v, want withdrawDeadline %v", due, wLight.mapping.withdrawDeadline)
			}
			wLight.expireTimeouts(wLight.mapping.withdrawDeadline.Add(-time.Millisecond))
			if wLight.mapping.phase != x11MapWithdrawing || wLight.isMapped() {
				t.Fatalf("wLight expireTimeouts before deadline released early: phase=%v mapped=%v",
					wLight.mapping.phase, wLight.isMapped())
			}
		})
		// Before 180ms: stays withdrawing. Then sleep past 180ms with ZERO Post polling: runPosted() runs BEFORE
		// expireTimeouts() inside p.iterate(), so a single h.do observing Mapping/Mapped proves the idle poll loop woke itself.
		time.Sleep(40 * time.Millisecond)
		h.do(func() {
			if wLight.mapping.phase != x11MapWithdrawing {
				t.Errorf("wLight exited x11MapWithdrawing early before bounded timeout: phase=%v", wLight.mapping.phase)
			}
		})
		time.Sleep(x11WithdrawTimeout + 30*time.Millisecond)
		h.do(func() {
			if wLight.mapping.phase == x11MapWithdrawing || !wLight.mapping.withdrawDeadline.IsZero() {
				t.Fatalf("idle event loop did not fire withdraw timeout via nextTimeout/expireTimeouts: phase=%v deadline=%v",
					wLight.mapping.phase, wLight.mapping.withdrawDeadline)
			}
		})
		h.waitFor("wLight MapNotify settles after idle timeout map", func() bool {
			return wLight.mapping.phase == x11MapMapped && wLight.isMapped()
		})
		h.do(wLight.Close)

		// C: R2 placement/hints passthrough, frameExtents missing vs zero, first _NET_FRAME_EXTENTS
		// shrink for unsaved oversized windows, finishActivateMap reentrancy, and NaN/Inf sanitization.
		var rootAttrs xWindowAttributes
		if p.x.getWindowAttributes != nil {
			p.x.getWindowAttributes(p.dpy, tx.root, &rootAttrs)
		}
		wa := [4]uint64{0, 0, uint64(max(int32(800), rootAttrs.Width)), uint64(max(int32(600), rootAttrs.Height))}
		if wa[2] > 1000 {
			wa[2] = 1000
		}
		if wa[3] > 700 {
			wa[3] = 700
		}
		tx.x.changeProperty(tx.dpy, tx.root, p.atoms.netWorkarea, xaCardinal, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&wa[0])), 4)
		defer tx.x.deleteProperty(tx.dpy, tx.root, p.atoms.netWorkarea)
		tx.sync()

		// 1. Missing vs zero _NET_FRAME_EXTENTS and saved.frame fallback before map.
		displays := p.queryDisplays()
		if len(displays) == 0 {
			h.fatalf("expected mock _NET_WORKAREA displays")
		}
		work := displays[0].work
		savedFrame := platform.FrameInsets{Left: 5, Right: 5, Top: 30, Bottom: 10}
		monRect := displays[0].bounds
		if monRect.empty() {
			monRect = work
		}
		plWithFrame := encodeX11Placement(x11SavedPlacement{
			x: work.x + 20, y: work.y + 20, w: 400, h: 300,
			frame: savedFrame, output: displays[0].name, monitor: monRect, scale: p.scale,
		})
		wPreHint := openHiddenWindow(h, platform.WindowOptions{
			Title: "x11-r2-premap-frame", Width: 500, Height: 400,
			MinWidth: 4000, MinHeight: 3000, Resizable: true, Hidden: true, Placement: plWithFrame,
		}, &recorder{})
		h.do(func() {
			if _, ok := wPreHint.frameExtents(); ok {
				t.Errorf("missing _NET_FRAME_EXTENTS reported ok=true")
			}
			hints := longs(first(tx.property(wPreHint.id, 40)))
			wantMinW := int64(work.width - int32(savedFrame.Left+savedFrame.Right))
			wantMinH := int64(work.height - int32(savedFrame.Top+savedFrame.Bottom))
			if len(hints) < 7 || hints[0]&pMinSize == 0 || hints[5] != wantMinW || hints[6] != wantMinH {
				t.Errorf("pre-map PMinSize with saved.frame fallback = %v, want (%d,%d)", hints, wantMinW, wantMinH)
			}
			zeroExt := [4]uint64{0, 0, 0, 0}
			tx.x.changeProperty(tx.dpy, wPreHint.id, p.atoms.netFrameExtents, xaCardinal, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&zeroExt[0])), 4)
		})
		h.waitFor("zero _NET_FRAME_EXTENTS accepted as ok=true and updates hints", func() bool {
			ext, ok := wPreHint.frameExtents()
			hints := longs(first(tx.property(wPreHint.id, 40)))
			return ok && ext == (platform.FrameInsets{}) && len(hints) >= 7 &&
				hints[5] == int64(work.width) && hints[6] == int64(work.height)
		})
		h.do(wPreHint.Close)

		// 2. Unsaved oversized SSD window receives initial _NET_FRAME_EXTENTS -> shrinks client via resizeWindow + PMinSize.
		rShrink := &recorder{}
		wOversize := h.open(platform.WindowOptions{
			Title: "x11-r2-unsaved-shrink", Width: 500, Height: 400,
			MinWidth: 4000, MinHeight: 3000, Resizable: true,
		}, rShrink)
		h.waitFor("wOversize initial MapNotify", func() bool {
			return wOversize.isMapped() && wOversize.currentSize.w == uint32(work.width) && wOversize.currentSize.h == uint32(work.height)
		})
		var rBefore int
		h.do(func() { rBefore = len(rShrink.resized) })
		extVals := [4]uint64{4, 4, 26, 6}
		tx.x.changeProperty(tx.dpy, wOversize.id, p.atoms.netFrameExtents, xaCardinal, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&extVals[0])), 4)
		tx.sync()
		h.waitFor("initial _NET_FRAME_EXTENTS actively shrinks oversized window and hints", func() bool {
			hints := longs(first(tx.property(wOversize.id, 40)))
			return wOversize.currentSize.w == uint32(work.width-8) &&
				wOversize.currentSize.h == uint32(work.height-32) &&
				len(hints) >= 7 && hints[5] == int64(work.width-8) && hints[6] == int64(work.height-32) &&
				len(rShrink.resized) > rBefore
		})
		if gw, gh := tx.size(wOversize.id); gw != uint32(work.width-8) || gh != uint32(work.height-32) {
			h.fatalf("X server client size = %dx%d, want %dx%d", gw, gh, work.width-8, work.height-32)
		}
		h.do(wOversize.Close)

		// 2b. Pre-map _NET_FRAME_EXTENTS already present before first MapNotify does NOT lock frameFitted early
		// on pre-map PropertyNotify and shrinks immediately at the first MapNotify inside the same UI pass,
		// while keeping Placement() empty before MapNotify completes.
		rPreExt := &recorder{}
		extValsPre := [4]uint64{4, 4, 26, 6}
		wPreExt := openHiddenWindow(h, platform.WindowOptions{
			Title: "x11-r3-premap-extents", Width: 500, Height: 400,
			MinWidth: 4000, MinHeight: 3000, Resizable: true, Hidden: true,
		}, rPreExt)
		// Drain initial ConfigureNotify(work.width, work.height) before activating so only MapNotify emits Resized.
		h.do(func() { p.x.sync(p.dpy, 0) })
		var preMapErr string
		h.do(func() {
			wPreExt.Activate()
			if wPreExt.Placement() != "" || len(rPreExt.resized) != 0 {
				preMapErr = fmt.Sprintf("pre-MapNotify Activate leaked Placement=%q or Resized=%d",
					wPreExt.Placement(), len(rPreExt.resized))
				return
			}
			tx.x.changeProperty(tx.dpy, wPreExt.id, p.atoms.netFrameExtents, xaCardinal, 32,
				propModeReplace, (*byte)(unsafe.Pointer(&extValsPre[0])), 4)
			tx.sync()
			// Dispatch PropertyNotify(_NET_FRAME_EXTENTS) while still x11MapMapping (pre-MapNotify).
			var extProp xEvent
			pe := eventAs[xPropertyEvent](&extProp)
			pe.Type, pe.Window, pe.Atom, pe.State = evPropertyNotify, wPreExt.id, p.atoms.netFrameExtents, 0
			wPreExt.handle(&extProp)
			if wPreExt.placement.frameFitted || wPreExt.currentSize.w != uint32(work.width) || wPreExt.currentSize.h != uint32(work.height) ||
				len(rPreExt.resized) != 0 || wPreExt.Placement() != "" {
				preMapErr = fmt.Sprintf("pre-MapNotify PropertyNotify prematurely fitted/resized: fitted=%v size=%+v resized=%d pl=%q",
					wPreExt.placement.frameFitted, wPreExt.currentSize, len(rPreExt.resized), wPreExt.Placement())
				return
			}
			// Dispatch the first MapNotify directly inside the same h.do pass and verify immediate fit.
			var mapEv xEvent
			me := mapEv.any()
			me.Type, me.Window, me.Serial = evMapNotify, wPreExt.id, wPreExt.mapping.mapSerial
			wPreExt.handle(&mapEv)
			if !wPreExt.isMapped() || !wPreExt.placement.frameFitted ||
				wPreExt.currentSize.w != uint32(work.width-8) || wPreExt.currentSize.h != uint32(work.height-32) ||
				len(rPreExt.resized) != 1 || wPreExt.Placement() == "" {
				preMapErr = fmt.Sprintf("first MapNotify did not immediately fit oversized window: mapped=%v fitted=%v size=%+v resized=%d pl=%q",
					wPreExt.isMapped(), wPreExt.placement.frameFitted, wPreExt.currentSize, len(rPreExt.resized), wPreExt.Placement())
			}
		})
		if preMapErr != "" {
			h.fatalf("%s", preMapErr)
		}
		h.waitFor("pre-MapNotify _NET_FRAME_EXTENTS hints synced to X server after MapNotify", func() bool {
			hints := longs(first(tx.property(wPreExt.id, 40)))
			return len(hints) >= 7 && hints[5] == int64(work.width-8) && hints[6] == int64(work.height-32)
		})
		if gw, gh := tx.size(wPreExt.id); gw != uint32(work.width-8) || gh != uint32(work.height-32) {
			h.fatalf("pre-MapNotify extents X server size = %dx%d, want %dx%d", gw, gh, work.width-8, work.height-32)
		}
		h.do(wPreExt.Close)

		// 2c. Close() inside fitOversizedNormalToFrame() synchronous Resized exits cleanly without
		// calling reconcileHintsWith on the destroyed XID (P1-4).
		rFitClose := &x11ResizedReentryRecorder{recorder: &recorder{}}
		var wFitClose *window
		var fitCloseXID uint64
		rFitClose.onResized = func() {
			if wFitClose != nil && !wFitClose.closed {
				wFitClose.Close()
			}
		}
		wFitClose = h.open(platform.WindowOptions{
			Title: "x11-r3-fit-close", Width: 500, Height: 400,
			MinWidth: 4000, MinHeight: 3000, Resizable: true,
		}, rFitClose)
		h.waitFor("wFitClose initial MapNotify", func() bool {
			fitCloseXID = wFitClose.id
			return wFitClose.isMapped() && fitCloseXID != 0
		})
		tx.x.changeProperty(tx.dpy, fitCloseXID, p.atoms.netFrameExtents, xaCardinal, 32,
			propModeReplace, (*byte)(unsafe.Pointer(&extValsPre[0])), 4)
		tx.sync()
		h.waitFor("fitOversizedNormalToFrame Resized reentrant Close completes cleanly", func() bool {
			return wFitClose.closed && wFitClose.destroyed
		})

		// 3. Reentrant Hide(), Close(), and Hide()+Activate() inside finishActivateMap Resized abort stale map cleanly,
		// preserve pending placement & empty Placement() on first-show abort, and freeze saved Placement after Stage 2 Hide.
		for _, mode := range []string{"hide", "close", "reopen"} {
			recR := &x11ResizedReentryRecorder{recorder: &recorder{}}
			var wRe *window
			blockHide := true
			recR.onResized = func() {
				if wRe == nil {
					return
				}
				switch mode {
				case "hide":
					if blockHide {
						wRe.Hide()
					}
				case "close":
					wRe.Close()
				case "reopen":
					if recR.reentered {
						return
					}
					recR.reentered = true
					wRe.Hide()
					wRe.Activate()
				}
			}
			var reErr string
			h.do(func() {
				pw, err := p.NewWindow(platform.WindowOptions{
					Title: "x11-r2-reenter-" + mode, Width: 300, Height: 220, Resizable: true, Hidden: true,
					Placement: plWithFrame, // triggers sizeChanged in finishActivateMap -> Resized!
				}, recR)
				if err != nil {
					reErr = fmt.Sprintf("NewWindow(%s): %v", mode, err)
					return
				}
				wRe = pw.(*window)
				// Force sizeChanged=true in finishActivateMap so h.Resized runs synchronously.
				wRe.normalGeom = x11Size{w: 5000, h: 5000}
				wRe.currentSize = x11Size{w: 5000, h: 5000}
				wRe.Activate()
				switch mode {
				case "hide":
					if !wRe.hidden || wRe.mapping.phase == x11MapMapping || slices.Contains(recR.visibility, true) ||
						wRe.Placement() != "" || wRe.placement.pending != plWithFrame {
						t.Errorf("mode=hide failed: hidden=%v phase=%v vis=%v pl=%q pending=%q",
							wRe.hidden, wRe.mapping.phase, recR.visibility, wRe.Placement(), wRe.placement.pending)
					}
					// Retrying Activate after clearing Hide completes mapping and freezes placement on Stage 2 Hide().
					blockHide = false
					wRe.Activate()
				case "close":
					if !wRe.closed || slices.Contains(recR.visibility, true) || wRe.Placement() != "" {
						t.Errorf("mode=close failed: closed=%v vis=%v pl=%q", wRe.closed, recR.visibility, wRe.Placement())
					}
				case "reopen":
					if wRe.hidden || wRe.mapping.phase != x11MapWithdrawing {
						t.Errorf("mode=reopen allowed stale finishActivateMap overwrite: hidden=%v phase=%v", wRe.hidden, wRe.mapping.phase)
					}
					wRe.Close()
				}
			})
			if reErr != "" {
				h.fatalf("%s", reErr)
			}
			if mode == "hide" {
				h.waitFor("retried Activate after aborted first-show completes map", func() bool {
					return wRe.isMapped() && wRe.Placement() != "" && wRe.placement.pending == ""
				})
				var shownPl string
				h.do(func() {
					shownPl = wRe.Placement()
					wRe.Hide()
					if wRe.Placement() != shownPl || shownPl == "" {
						t.Errorf("stage-2 Hide Placement() = %q, want frozen %q", wRe.Placement(), shownPl)
					}
					wRe.Close()
				})
			}
		}

		// 4. NaN / +Inf sanitization in NewWindow and SetSize.
		wNaN := h.open(platform.WindowOptions{
			Title: "x11-r2-nan", Width: float32(math.NaN()), Height: float32(math.Inf(1)), Resizable: true,
		}, &recorder{})
		h.do(func() {
			lw, lh, _ := wNaN.Size()
			if lw != 800 || lh != 600 {
				t.Errorf("NewWindow(NaN, +Inf) = %vx%v, want 800x600", lw, lh)
			}
			wNaN.SetSize(float32(math.NaN()), float32(math.Inf(1)))
			lw2, lh2, _ := wNaN.Size()
			if lw2 != 800 || lh2 != 600 {
				t.Errorf("SetSize(NaN, +Inf) mutated size to %vx%v", lw2, lh2)
			}
		})
		h.do(wNaN.Close)
	})
}

type x11ResizedReentryRecorder struct {
	*recorder
	onResized func()
	reentered bool
}

func (r *x11ResizedReentryRecorder) Resized(w, h, s float32) {
	r.recorder.Resized(w, h, s)
	if r.onResized != nil {
		r.onResized()
	}
}

func TestX11FitOversizedNormalWithPendingExitIntents(t *testing.T) {
	const (
		rootID               uint64 = 1
		wmSupportWinID       uint64 = 2
		winID                uint64 = 3
		atomNetWMSupport     uint64 = 101
		atomNetSupported     uint64 = 102
		atomNetWMState       uint64 = 103
		atomNetWMStateHidden uint64 = 104
		atomNetMaxVert       uint64 = 105
		atomNetMaxHorz       uint64 = 106
		atomNetFullscreen    uint64 = 107
		atomNetWorkarea      uint64 = 108
		atomNetCurDesktop    uint64 = 109
		atomNetFrameExtents  uint64 = 110
		atomWMState          uint64 = 111
	)
	wmCheckVals := []uint64{wmSupportWinID}
	supportedVals := []uint64{atomNetWMState, atomNetWMStateHidden, atomNetMaxVert, atomNetMaxHorz, atomNetFullscreen}
	workVals := []uint64{0, 30, 800, 570}
	curDesktopVals := []uint64{0}
	frameExtVals := []uint64{4, 4, 26, 6}
	rootChild := wmSupportWinID

	tests := []struct {
		name         string
		queue        func(w *window)
		wantFitted   bool
		wantSize     x11Size
		wantResized  int
		wantPendingM int8
		wantPendingF int8
	}{
		{
			name:         "SetMaximized(false) queued during mapping does not suppress first-map frame fit",
			queue:        func(w *window) { w.SetMaximized(false) },
			wantFitted:   true,
			wantSize:     x11Size{w: 792, h: 538},
			wantResized:  1,
			wantPendingM: -1,
		},
		{
			name:         "SetFullScreen(false) queued during mapping does not suppress first-map frame fit",
			queue:        func(w *window) { w.SetFullScreen(false) },
			wantFitted:   true,
			wantSize:     x11Size{w: 792, h: 538},
			wantResized:  1,
			wantPendingF: -1,
		},
		{
			name:         "SetMaximized(true) queued during mapping still defers normal frame fit",
			queue:        func(w *window) { w.SetMaximized(true) },
			wantFitted:   false,
			wantSize:     x11Size{w: 800, h: 570},
			wantResized:  0,
			wantPendingM: 1,
		},
		{
			name:         "SetFullScreen(true) queued during mapping still defers normal frame fit",
			queue:        func(w *window) { w.SetFullScreen(true) },
			wantFitted:   false,
			wantSize:     x11Size{w: 800, h: 570},
			wantResized:  0,
			wantPendingF: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var resizedCalls []x11Size
			api := &xlibAPI{
				queryTree: func(_ uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32 {
					*root, *parent = rootID, 0
					if w == rootID {
						*children = &rootChild
						*n = 1
					} else {
						*children = nil
						*n = 0
					}
					return 1
				},
				getWindowProperty: func(_ uintptr, w, prop uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
					*after = 0
					*actualFormat = 32
					*actualType = reqType
					var vals []uint64
					switch {
					case (w == rootID || w == wmSupportWinID) && prop == atomNetWMSupport && reqType == xaWindow:
						vals = wmCheckVals
					case w == rootID && prop == atomNetSupported && reqType == xaAtom:
						vals = supportedVals
					case w == rootID && prop == atomNetWorkarea && reqType == xaCardinal:
						vals = workVals
					case w == rootID && prop == atomNetCurDesktop && reqType == xaCardinal:
						vals = curDesktopVals
					case w == winID && prop == atomNetFrameExtents && reqType == xaCardinal:
						vals = frameExtVals
					}
					if len(vals) == 0 {
						*nitems = 0
						*data = nil
						return 0
					}
					*nitems = uint64(len(vals))
					*data = (*byte)(unsafe.Pointer(&vals[0]))
					return 0
				},
				free:             func(unsafe.Pointer) int32 { return 0 },
				setWMNormalHints: func(uintptr, uint64, *xSizeHints) {},
				resizeWindow: func(_ uintptr, _ uint64, width, height uint32) int32 {
					resizedCalls = append(resizedCalls, x11Size{w: width, h: height})
					return 1
				},
				flush: func(uintptr) int32 { return 1 },
				translateCoordinates: func(_ uintptr, _, _ uint64, _, _ int32, dx, dy *int32, child *uint64) int32 {
					*dx, *dy, *child = 10, 40, 0
					return 1
				},
			}
			p := &plat{
				x:          api,
				dpy:        1,
				root:       rootID,
				scale:      1,
				crtcs:      []crtcRate{{outputName: "HDMI-1", primary: true, width: 1000, height: 800}},
				crtcsValid: true,
				atoms: atoms{
					netWMSupport:      atomNetWMSupport,
					netSupported:      atomNetSupported,
					netWMState:        atomNetWMState,
					netWMStateHidden:  atomNetWMStateHidden,
					netMaximizedVert:  atomNetMaxVert,
					netMaximizedHorz:  atomNetMaxHorz,
					netFullscreen:     atomNetFullscreen,
					netWorkarea:       atomNetWorkarea,
					netCurrentDesktop: atomNetCurDesktop,
					netFrameExtents:   atomNetFrameExtents,
					wmState:           atomWMState,
				},
				windows: make(map[uint64]*window),
			}
			rec := &recorder{}
			w := &window{
				p:           p,
				h:           rec,
				id:          winID,
				currentSize: x11Size{w: 800, h: 570},
				normalGeom:  x11Size{w: 800, h: 570},
				minWidth:    4000,
				minHeight:   3000,
				resizable:   true,
				state:       platform.WindowStateNormal,
				mapping:     x11MappingState{phase: x11MapMapping, mapSerial: 42},
			}
			p.windows[winID] = w

			// Pre-map _NET_FRAME_EXTENTS arrival must not lock frameFitted before MapNotify.
			var extEv xEvent
			pe := eventAs[xPropertyEvent](&extEv)
			pe.Type, pe.Window, pe.Atom, pe.State = evPropertyNotify, winID, atomNetFrameExtents, 0
			w.handle(&extEv)
			if w.placement.frameFitted || len(resizedCalls) != 0 || len(rec.resized) != 0 {
				t.Fatalf("pre-MapNotify PropertyNotify prematurely fitted: fitted=%v xresize=%v cb=%v",
					w.placement.frameFitted, resizedCalls, rec.resized)
			}

			tc.queue(w)
			if w.mapping.pendingMax != tc.wantPendingM || w.mapping.pendingFS != tc.wantPendingF {
				t.Fatalf("queued intents = (%d, %d), want (%d, %d)",
					w.mapping.pendingMax, w.mapping.pendingFS, tc.wantPendingM, tc.wantPendingF)
			}

			var mapEv xEvent
			me := mapEv.any()
			me.Type, me.Window, me.Serial = evMapNotify, winID, 42
			w.handle(&mapEv)

			if !w.isMapped() || w.placement.frameFitted != tc.wantFitted ||
				w.currentSize != tc.wantSize || w.normalGeom != tc.wantSize ||
				len(resizedCalls) != tc.wantResized || len(rec.resized) != tc.wantResized ||
				w.State() != platform.WindowStateNormal {
				t.Fatalf("after first MapNotify: mapped=%v fitted=%v cur=%+v norm=%+v xresize=%v cb=%v state=%v",
					w.isMapped(), w.placement.frameFitted, w.currentSize, w.normalGeom, resizedCalls, rec.resized, w.State())
			}
		})
	}
}

func TestX11OuterOriginNilGuardsAndMapNotify(t *testing.T) {
	cases := []struct {
		name string
		w    *window
	}{
		{name: "nil plat", w: &window{}},
		{name: "nil xlibAPI", w: &window{p: &plat{}}},
		{name: "nil translateCoordinates", w: &window{p: &plat{x: &xlibAPI{}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if pt, ok := tc.w.outerOrigin(); ok || pt != (x11Point{}) {
				t.Fatalf("outerOrigin() = (%+v, %v), want zero and false", pt, ok)
			}
		})
	}

	// Simulate minimal mock (as in TestX11WindowOcclusionEventsAndWake) dispatching evMapNotify
	// without translateCoordinates populated.
	api := &xlibAPI{
		getWindowProperty: func(_ uintptr, _, _ uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
			*after = 0
			*actualFormat = 32
			*actualType = reqType
			*nitems = 0
			*data = nil
			return 0
		},
		free: func(unsafe.Pointer) int32 { return 0 },
	}
	p := &plat{x: api, dpy: 1, windows: make(map[uint64]*window)}
	w := &window{p: p, id: 99, h: &recorder{}}
	p.windows[w.id] = w

	var mapEv xEvent
	a := mapEv.any()
	a.Type = evMapNotify
	a.Window = w.id
	w.handle(&mapEv)

	if !w.isMapped() || w.Placement() != "" {
		t.Fatalf("after MapNotify with nil translateCoordinates: mapped=%v placement=%q, want true and empty",
			w.isMapped(), w.Placement())
	}
}

func TestX11FitOversizedNormalPreservesNormalGeomOnFullscreenExit(t *testing.T) {
	const (
		rootID              uint64 = 1
		wmSupportWinID      uint64 = 2
		winID               uint64 = 3
		atomNetWMSupport    uint64 = 101
		atomNetSupported    uint64 = 102
		atomNetWMState      uint64 = 103
		atomNetFullscreen   uint64 = 104
		atomNetWorkarea     uint64 = 105
		atomNetCurDesktop   uint64 = 106
		atomNetFrameExtents uint64 = 107
	)
	wmCheckVals := []uint64{wmSupportWinID}
	supportedVals := []uint64{atomNetWMState, atomNetFullscreen}
	workVals := []uint64{0, 0, 1024, 768}
	curDesktopVals := []uint64{0}
	rootChild := wmSupportWinID

	newMockPlat := func(netStateVals, frameExtVals *[]uint64, hintCalls *[]xSizeHints, resizedCalls *[]x11Size) *plat {
		api := &xlibAPI{
			queryTree: func(_ uintptr, w uint64, root, parent *uint64, children **uint64, n *uint32) int32 {
				*root, *parent = rootID, 0
				if w == rootID {
					*children = &rootChild
					*n = 1
				} else {
					*children = nil
					*n = 0
				}
				return 1
			},
			getWindowProperty: func(_ uintptr, w, prop uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
				*after = 0
				*actualFormat = 32
				*actualType = reqType
				var vals []uint64
				switch {
				case (w == rootID || w == wmSupportWinID) && prop == atomNetWMSupport && reqType == xaWindow:
					vals = wmCheckVals
				case w == rootID && prop == atomNetSupported && reqType == xaAtom:
					vals = supportedVals
				case w == rootID && prop == atomNetWorkarea && reqType == xaCardinal:
					vals = workVals
				case w == rootID && prop == atomNetCurDesktop && reqType == xaCardinal:
					vals = curDesktopVals
				case w == winID && prop == atomNetWMState && reqType == xaAtom:
					vals = *netStateVals
				case w == winID && prop == atomNetFrameExtents && reqType == xaCardinal:
					vals = *frameExtVals
				}
				if len(vals) == 0 {
					*nitems = 0
					*data = nil
					return 0
				}
				*nitems = uint64(len(vals))
				*data = (*byte)(unsafe.Pointer(&vals[0]))
				return 0
			},
			free:             func(unsafe.Pointer) int32 { return 0 },
			setWMNormalHints: func(_ uintptr, _ uint64, hints *xSizeHints) { *hintCalls = append(*hintCalls, *hints) },
			resizeWindow: func(_ uintptr, _ uint64, width, height uint32) int32 {
				*resizedCalls = append(*resizedCalls, x11Size{w: width, h: height})
				return 1
			},
			flush: func(uintptr) int32 { return 1 },
			translateCoordinates: func(_ uintptr, _, _ uint64, _, _ int32, dx, dy *int32, child *uint64) int32 {
				*dx, *dy, *child = 10, 40, 0
				return 1
			},
		}
		return &plat{
			x:          api,
			dpy:        1,
			root:       rootID,
			scale:      1,
			crtcs:      []crtcRate{{outputName: "HDMI-1", primary: true, width: 1024, height: 768}},
			crtcsValid: true,
			atoms: atoms{
				netWMSupport:      atomNetWMSupport,
				netSupported:      atomNetSupported,
				netWMState:        atomNetWMState,
				netFullscreen:     atomNetFullscreen,
				netWorkarea:       atomNetWorkarea,
				netCurrentDesktop: atomNetCurDesktop,
				netFrameExtents:   atomNetFrameExtents,
			},
			windows: make(map[uint64]*window),
		}
	}

	t.Run("fixed-size fullscreen exit preserves 300x200 normalGeom before ConfigureNotify arrives", func(t *testing.T) {
		netStateVals := []uint64{atomNetFullscreen}
		frameExtVals := []uint64{0, 0, 0, 0}
		var hintCalls []xSizeHints
		var resizedCalls []x11Size
		p := newMockPlat(&netStateVals, &frameExtVals, &hintCalls, &resizedCalls)
		rec := &recorder{}
		w := &window{
			p:           p,
			h:           rec,
			id:          winID,
			currentSize: x11Size{w: 1024, h: 768},
			normalGeom:  x11Size{w: 300, h: 200},
			minWidth:    300,
			minHeight:   200,
			maxWidth:    300,
			maxHeight:   200,
			resizable:   false,
			state:       platform.WindowStateFullScreen,
			mapping:     x11MappingState{phase: x11MapMapped, wmManaged: true},
			observed:    x11ObservedWM{wmFullscreen: true},
			intent:      x11StateIntent{fsDir: -1, fsDeadline: time.Now().Add(x11FullscreenTimeout)},
			lastHints:   x11HintState{suspendMax: true},
		}
		p.windows[winID] = w

		// 1. Openbox clears _NET_WM_STATE_FULLSCREEN before ConfigureNotify(300x200), restoring 300x200 hints once.
		netStateVals = nil
		var wmStateEv xEvent
		we := eventAs[xPropertyEvent](&wmStateEv)
		we.Type, we.Window, we.Atom, we.State = evPropertyNotify, winID, atomNetWMState, 0
		w.handle(&wmStateEv)
		if w.State() != platform.WindowStateNormal || !w.isActiveNormal() ||
			len(hintCalls) != 1 || hintCalls[0].MinWidth != 300 || hintCalls[0].MinHeight != 200 ||
			hintCalls[0].MaxWidth != 300 || hintCalls[0].MaxHeight != 200 {
			t.Fatalf("after clearing _NET_WM_STATE_FULLSCREEN: state=%v activeNormal=%v hints=%+v",
				w.State(), w.isActiveNormal(), hintCalls)
		}

		// Stale (0,0,0,0) fullscreen _NET_FRAME_EXTENTS notification must not consume frameFitted.
		var extEv xEvent
		pe := eventAs[xPropertyEvent](&extEv)
		pe.Type, pe.Window, pe.Atom, pe.State = evPropertyNotify, winID, atomNetFrameExtents, 0
		w.handle(&extEv)
		if w.placement.frameFitted {
			t.Fatalf("zero fullscreen residual _NET_FRAME_EXTENTS consumed frameFitted")
		}

		// 2. Openbox restores normal frame extents [1,1,24,1] while w.currentSize is still 1024x768.
		frameExtVals = []uint64{1, 1, 24, 1}
		w.handle(&extEv)

		if w.normalGeom != (x11Size{w: 300, h: 200}) {
			t.Fatalf("normalGeom overwritten to %+v, want 300x200", w.normalGeom)
		}
		if w.currentSize != (x11Size{w: 1024, h: 768}) {
			t.Fatalf("currentSize mutated to %+v before ConfigureNotify", w.currentSize)
		}
		if len(hintCalls) != 1 || w.lastHints.minW != 300 || w.lastHints.maxW != 300 || w.lastHints.maxH != 200 {
			t.Fatalf("WM_NORMAL_HINTS unexpectedly rewritten to oversized limits: calls=%+v lastHints=%+v", hintCalls, w.lastHints)
		}
		if len(resizedCalls) != 0 || len(rec.resized) != 0 {
			t.Fatalf("unexpected resize issued: xresize=%v cb=%v", resizedCalls, rec.resized)
		}
		if !w.placement.frameFitted {
			t.Fatalf("expected frameFitted=true after non-zero normal extents check")
		}

		// 3. Subsequent ConfigureNotify(300x200) settles currentSize cleanly back to 300x200.
		var cfgEv xEvent
		ce := eventAs[xConfigureEvent](&cfgEv)
		ce.Type, ce.Window, ce.Width, ce.Height = evConfigureNotify, winID, 300, 200
		w.handle(&cfgEv)
		if w.currentSize != (x11Size{w: 300, h: 200}) || w.normalGeom != (x11Size{w: 300, h: 200}) {
			t.Fatalf("after ConfigureNotify(300x200): cur=%+v norm=%+v", w.currentSize, w.normalGeom)
		}
	})

	t.Run("zero fullscreen residual extents do not block subsequent normal shrink", func(t *testing.T) {
		var netStateVals []uint64
		frameExtVals := []uint64{0, 0, 0, 0}
		var hintCalls []xSizeHints
		var resizedCalls []x11Size
		p := newMockPlat(&netStateVals, &frameExtVals, &hintCalls, &resizedCalls)
		rec := &recorder{}
		w := &window{
			p:           p,
			h:           rec,
			id:          winID,
			currentSize: x11Size{w: 1024, h: 768},
			normalGeom:  x11Size{w: 1024, h: 768},
			minWidth:    4000,
			minHeight:   3000,
			resizable:   true,
			state:       platform.WindowStateNormal,
			mapping:     x11MappingState{phase: x11MapMapped, wmManaged: true},
		}
		p.windows[winID] = w

		var extEv xEvent
		pe := eventAs[xPropertyEvent](&extEv)
		pe.Type, pe.Window, pe.Atom, pe.State = evPropertyNotify, winID, atomNetFrameExtents, 0
		w.handle(&extEv)
		if w.placement.frameFitted || len(resizedCalls) != 0 {
			t.Fatalf("zero _NET_FRAME_EXTENTS fitted early: fitted=%v resized=%v", w.placement.frameFitted, resizedCalls)
		}

		frameExtVals = []uint64{4, 4, 26, 6}
		w.handle(&extEv)
		want := x11Size{w: 1016, h: 736}
		if !w.placement.frameFitted || w.normalGeom != want || w.currentSize != want ||
			len(resizedCalls) != 1 || resizedCalls[0] != want || len(rec.resized) != 1 {
			t.Fatalf("subsequent non-zero extents did not shrink: fitted=%v norm=%+v cur=%+v xresize=%v cb=%v",
				w.placement.frameFitted, w.normalGeom, w.currentSize, resizedCalls, rec.resized)
		}
	})

	t.Run("zero normalGeom falls back to currentSize", func(t *testing.T) {
		var netStateVals []uint64
		frameExtVals := []uint64{4, 4, 26, 6}
		var hintCalls []xSizeHints
		var resizedCalls []x11Size
		p := newMockPlat(&netStateVals, &frameExtVals, &hintCalls, &resizedCalls)
		rec := &recorder{}
		w := &window{
			p:           p,
			h:           rec,
			id:          winID,
			currentSize: x11Size{w: 1024, h: 768},
			normalGeom:  x11Size{},
			minWidth:    4000,
			minHeight:   3000,
			resizable:   true,
			state:       platform.WindowStateNormal,
			mapping:     x11MappingState{phase: x11MapMapped, wmManaged: true},
		}
		p.windows[winID] = w

		var extEv xEvent
		pe := eventAs[xPropertyEvent](&extEv)
		pe.Type, pe.Window, pe.Atom, pe.State = evPropertyNotify, winID, atomNetFrameExtents, 0
		w.handle(&extEv)
		want := x11Size{w: 1016, h: 736}
		if !w.placement.frameFitted || w.normalGeom != want || w.currentSize != want ||
			len(resizedCalls) != 1 || resizedCalls[0] != want {
			t.Fatalf("zero normalGeom fallback failed: fitted=%v norm=%+v cur=%+v xresize=%v",
				w.placement.frameFitted, w.normalGeom, w.currentSize, resizedCalls)
		}
	})
}
