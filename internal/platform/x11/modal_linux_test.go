//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"context"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestX11ModalValidationAndStateUnit(t *testing.T) {
	var transientCalls [][2]uint64
	var deleteCalls [][2]uint64
	var changeCalls []struct {
		win, prop, typ uint64
		vals           []uint64
	}
	var sentMsgs []struct {
		win, msg uint64
		data     [5]int64
	}
	var focusWin uint64
	var bellCalls int
	var wmSupported []uint64
	winWMStates := make(map[uint64][]uint64)
	var attrsMapState int32 = isViewableState

	const (
		rootID       = uint64(1)
		wmSupportWin = uint64(99)
	)
	a := atoms{
		netWMSupport:           10,
		netSupported:           11,
		netWMState:             12,
		netWMStateModal:        13,
		netWMStateSkipTaskbar:  14,
		netWMStateSkipPager:    15,
		netWMWindowType:        16,
		netWMWindowTypeDialog:  17,
		netWMWindowTypeUtility: 18,
		netWMMoveResize:        19,
		netFullscreen:          20,
		netMaximizedVert:       21,
		netMaximizedHorz:       22,
	}

	fakeX := &xlibAPI{
		setTransientForHint: func(_ uintptr, w, propWin uint64) int32 {
			transientCalls = append(transientCalls, [2]uint64{w, propWin})
			return 1
		},
		deleteProperty: func(_ uintptr, w, prop uint64) int32 {
			deleteCalls = append(deleteCalls, [2]uint64{w, prop})
			return 1
		},
		changeProperty: func(_ uintptr, w, prop, typ uint64, format, _ int32, data *byte, n int32) int32 {
			var vals []uint64
			if format == 32 && data != nil && n > 0 {
				vals = slices.Clone(unsafe.Slice((*uint64)(unsafe.Pointer(data)), n))
			}
			changeCalls = append(changeCalls, struct {
				win, prop, typ uint64
				vals           []uint64
			}{win: w, prop: prop, typ: typ, vals: vals})
			return 1
		},
		sendEvent: func(_ uintptr, _ uint64, _ int32, _ int64, ev *xEvent) int32 {
			m := eventAs[xClientMessageEvent](ev)
			sentMsgs = append(sentMsgs, struct {
				win, msg uint64
				data     [5]int64
			}{win: m.Window, msg: m.MessageType, data: m.Data})
			return 1
		},
		setInputFocus: func(_ uintptr, w uint64, _ int32, _ uint64) int32 {
			focusWin = w
			return 1
		},
		getWindowAttributes: func(_ uintptr, _ uint64, attrs *xWindowAttributes) int32 {
			attrs.MapState = attrsMapState
			return 1
		},
		queryTree: func(_ uintptr, _ uint64, root, par *uint64, children **uint64, n *uint32) int32 {
			*root = rootID
			*par = 0
			if len(wmSupported) == 0 {
				*children = nil
				*n = 0
				return 1
			}
			buf := make([]uint64, 1)
			buf[0] = wmSupportWin
			*children = &buf[0]
			*n = 1
			return 1
		},
		getWindowProperty: func(_ uintptr, w, prop uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, format *int32, nitems, after *uint64, data **byte) int32 {
			if len(wmSupported) == 0 {
				return 1
			}
			*actualType = reqType
			*format = 32
			*after = 0
			switch {
			case (w == rootID || w == wmSupportWin) && prop == a.netWMSupport:
				buf := make([]uint64, 1)
				buf[0] = wmSupportWin
				*nitems = 1
				*data = (*byte)(unsafe.Pointer(&buf[0]))
				return 0
			case w == rootID && prop == a.netSupported:
				buf := slices.Clone(wmSupported)
				*nitems = uint64(len(buf))
				*data = (*byte)(unsafe.Pointer(&buf[0]))
				return 0
			case prop == a.netWMState:
				st := winWMStates[w]
				if len(st) == 0 {
					return 1
				}
				buf := slices.Clone(st)
				*nitems = uint64(len(buf))
				*data = (*byte)(unsafe.Pointer(&buf[0]))
				return 0
			}
			return 1
		},
		free:  func(unsafe.Pointer) int32 { return 1 },
		bell:  func(_ uintptr, _ int32) int32 { bellCalls++; return 1 },
		flush: func(uintptr) int32 { return 1 },
	}

	p := &plat{x: fakeX, dpy: 1, root: rootID, atoms: a}
	otherPlat := &plat{}

	parent := &window{p: p, h: &recorder{}, id: 100, currentSize: x11Size{w: 600, h: 400}, normalGeom: x11Size{w: 600, h: 400}, mapping: x11MappingState{phase: x11MapMapped, wmManaged: true}, resizable: true, decoration: &windowDecoration{primaryHeld: true, moveResize: true}}
	closedParent := &window{p: p, id: 101, closed: true}
	panelWin := &window{p: p, id: 102, panel: &trayPanel{}}
	foreignParent := &window{p: otherPlat, id: 103}

	// Option validation cases.
	for _, tc := range []struct {
		name string
		opts platform.WindowOptions
		ok   bool
	}{
		{name: "invalid kind", opts: platform.WindowOptions{Kind: platform.WindowKind(99)}, ok: false},
		{name: "invalid modal", opts: platform.WindowOptions{Modal: platform.WindowModality(99)}, ok: false},
		{name: "window modal nil parent", opts: platform.WindowOptions{Modal: platform.WindowModalityWindow}, ok: false},
		{name: "closed parent", opts: platform.WindowOptions{Parent: closedParent}, ok: false},
		{name: "panel parent", opts: platform.WindowOptions{Parent: panelWin}, ok: false},
		{name: "foreign parent", opts: platform.WindowOptions{Parent: foreignParent}, ok: false},
		{name: "app modal nil parent", opts: platform.WindowOptions{Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication}, ok: true},
		{name: "window modal valid parent", opts: platform.WindowOptions{Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow}, ok: true},
	} {
		gotParent, err := validateWindowCreationOptions(p, tc.opts)
		if tc.ok && err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
		if tc.ok && tc.opts.Parent != nil && gotParent != parent {
			t.Fatalf("%s: returned parent = %v, want %v", tc.name, gotParent, parent)
		}
	}

	// Parent/child wiring and WM_TRANSIENT_FOR + static hints + detach on parent close.
	child := &window{p: p, h: &recorder{}, id: 200, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, mapping: x11MappingState{phase: x11MapMapped}}
	child.attachToParentModel(parent)
	child.applyWindowRoleHints()
	if !slices.Equal(transientCalls, [][2]uint64{{200, 100}}) {
		t.Fatalf("transientCalls = %v, want [[200 100]]", transientCalls)
	}
	if len(changeCalls) != 2 ||
		changeCalls[0].prop != a.netWMWindowType || !slices.Equal(changeCalls[0].vals, []uint64{a.netWMWindowTypeDialog}) ||
		changeCalls[1].prop != a.netWMState || !slices.Equal(changeCalls[1].vals, []uint64{a.netWMStateModal, a.netWMStateSkipTaskbar}) {
		t.Fatalf("changeCalls = %+v", changeCalls)
	}

	// Portal parent resolution contract.
	checkResolve := func(win platform.Window, wantPortal string, wantXID uint64, wantErr bool) {
		t.Helper()
		var got linuxdesktop.ParentWindowResult
		var gotErr error
		p.resolvePortalParentWindow(context.Background(), win, func(res linuxdesktop.ParentWindowResult, err error) {
			got, gotErr = res, err
		})
		if (gotErr != nil) != wantErr {
			t.Fatalf("resolve(%v) err = %v, wantErr=%v", win, gotErr, wantErr)
		}
		if got.PortalID != wantPortal || got.AttachX11ID != wantXID {
			t.Fatalf("resolve(%v) = %+v, want portal=%q xid=%d", win, got, wantPortal, wantXID)
		}
	}
	checkResolve(nil, "", 0, false)
	checkResolve(parent, "x11:64", 100, false)
	hiddenWin := &window{p: p, id: 205, hidden: true}
	checkResolve(hiddenWin, "", 0, false)
	checkResolve(closedParent, "", 0, true)
	checkResolve(panelWin, "", 0, true)
	checkResolve(foreignParent, "", 0, true)

	// Modal blocking and attention on parent.
	parent.SetModalBlocked(true)
	if !parent.modalBlocked {
		t.Fatal("parent.modalBlocked = false, want true")
	}
	if parent.decoration.primaryHeld || parent.decoration.moveResize {
		t.Fatalf("active decoration drag not canceled on SetModalBlocked(true): %+v", parent.decoration)
	}
	if len(sentMsgs) != 1 || sentMsgs[0].msg != a.netWMMoveResize || sentMsgs[0].data[2] != moveResizeCancel {
		t.Fatalf("expected moveResizeCancel message, got %+v", sentMsgs)
	}

	sentMsgs = nil
	wmSupported = []uint64{a.netWMState, a.netFullscreen, a.netMaximizedVert, a.netMaximizedHorz}
	parent.mapping.wmManaged = true
	parent.decoration.primaryHeld = true
	parent.BeginMove()
	parent.TitleBarGesture(platform.TitleBarDoubleClick, 10, 10)
	parent.ToggleMaximize()
	parent.SetMaximized(true)
	parent.SetFullScreen(true)
	if len(sentMsgs) != 0 {
		t.Fatalf("blocked parent emitted WM state/move messages: %+v", sentMsgs)
	}
	// Leaving fullscreen while blocked remains permitted.
	parent.observed.wmFullscreen = true
	winWMStates[parent.id] = []uint64{a.netFullscreen}
	parent.SetFullScreen(false)
	if len(sentMsgs) != 1 || sentMsgs[0].data[0] != netWMStateRemove || uint64(sentMsgs[0].data[1]) != a.netFullscreen {
		t.Fatalf("SetFullScreen(false) while blocked = %+v, want remove fullscreen", sentMsgs)
	}

	// Dialog & Utility CSD controls filter Minimize/Maximize while preserving Close,
	// and modal Regular windows omit Minimize while retaining Maximize and Close.
	p.titleBarSettings.Layout = "icon:minimize,maximize,close"
	csdDlg := &window{p: p, id: 201, kind: platform.WindowKindDialog, resizable: true, decoration: &windowDecoration{}}
	csdDlg.updateDecorationControls()
	left, right, _ := csdDlg.DrawnControls()
	for _, ctrl := range append(slices.Clone(left), right...) {
		if ctrl == platform.WindowControlMinimize || ctrl == platform.WindowControlMaximize {
			t.Fatalf("CSD dialog leaked %v (left=%v right=%v)", ctrl, left, right)
		}
	}
	if !slices.Equal(right, []platform.WindowControl{platform.WindowControlClose}) {
		t.Fatalf("CSD dialog right controls = %v, want [Close]", right)
	}
	csdModalReg := &window{p: p, id: 202, kind: platform.WindowKindRegular, modality: platform.WindowModalityApplication, resizable: true, decoration: &windowDecoration{}}
	csdModalReg.updateDecorationControls()
	_, regRight, _ := csdModalReg.DrawnControls()
	if !slices.Equal(regRight, []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose}) {
		t.Fatalf("CSD modal Regular right controls = %v, want [Maximize Close]", regRight)
	}

	// resizeEdgeAt returns 0 while modalBlocked and resumes when unblocked.
	p.scale = 1
	parent.observed.wmFullscreen = false
	parent.decoration.fullscreen = false
	if edge := parent.resizeEdgeAt(1, 1); edge != 0 {
		t.Fatalf("blocked parent resizeEdgeAt(1, 1) = %v, want 0", edge)
	}
	parent.SetModalBlocked(false)
	if edge := parent.resizeEdgeAt(1, 1); edge == 0 {
		t.Fatal("unblocked parent resizeEdgeAt(1, 1) = 0, want non-zero edge")
	}
	parent.SetModalBlocked(true)

	// resolvePortalParentWindow nil callback, canceled context, and shuttingDown guards.
	p.resolvePortalParentWindow(context.Background(), parent, nil)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var canceledErr error
	p.resolvePortalParentWindow(canceledCtx, parent, func(_ linuxdesktop.ParentWindowResult, err error) {
		canceledErr = err
	})
	if canceledErr != platform.ErrCanceled {
		t.Fatalf("resolvePortalParentWindow(canceled) err = %v, want ErrCanceled", canceledErr)
	}
	p.advanceLifecycle(lifecycleShuttingDown)
	var shutdownErr error
	p.resolvePortalParentWindow(context.Background(), parent, func(_ linuxdesktop.ParentWindowResult, err error) {
		shutdownErr = err
	})
	p.lifecycle.Store(uint32(lifecycleActive))
	if shutdownErr != platform.ErrCanceled {
		t.Fatalf("resolvePortalParentWindow(shuttingDown) err = %v, want ErrCanceled", shutdownErr)
	}

	parent.ModalAttention()
	if bellCalls != 1 {
		t.Fatalf("bellCalls = %d, want 1", bellCalls)
	}

	// Unmanaged focus fallback only when no WM is present and MapState == IsViewable.
	wmSupported = nil
	attrsMapState = 0 // IsUnmapped
	child.fallbackFocusIfUnmanaged()
	if focusWin != 0 {
		t.Fatalf("focus set on unmapped window: %d", focusWin)
	}
	attrsMapState = isViewableState
	child.fallbackFocusIfUnmanaged()
	if focusWin != child.id {
		t.Fatalf("focusWin = %d, want %d when unmanaged and viewable", focusWin, child.id)
	}
	focusWin = 0
	savedSupportAtom := p.atoms.netWMSupport
	p.atoms.netWMSupport = 0
	child.fallbackFocusIfUnmanaged()
	p.atoms.netWMSupport = savedSupportAtom
	if focusWin != 0 {
		t.Fatalf("focusWin = %d, want 0 when netWMSupport atom is 0", focusWin)
	}
	wmSupported = []uint64{a.netWMState}
	child.fallbackFocusIfUnmanaged()
	if focusWin != 0 {
		t.Fatalf("focusWin = %d, want 0 when EWMH WM is active", focusWin)
	}

	// Closing parent clears WM_TRANSIENT_FOR on live child.
	parent.retire()
	if child.parent != nil || len(parent.children) != 0 {
		t.Fatalf("parent/child not detached on retire: child.parent=%v len(children)=%d", child.parent, len(parent.children))
	}
	if !slices.Equal(deleteCalls, [][2]uint64{{200, xaWMTransientFor}}) {
		t.Fatalf("deleteCalls = %v, want [[200 %d]]", deleteCalls, xaWMTransientFor)
	}

	// ShutdownSafety: renderAbandoned skips native XDeleteProperty while still detaching model links.
	deleteCalls = nil
	p2 := &plat{x: fakeX, dpy: 1, root: rootID, atoms: a}
	p2.renderAbandoned.Store(true)
	parent2 := &window{p: p2, h: &recorder{}, id: 300}
	child2 := &window{p: p2, h: &recorder{}, id: 301}
	child2.attachToParentModel(parent2)
	parent2.retire()
	if child2.parent != nil || len(parent2.children) != 0 {
		t.Fatalf("ShutdownSafety retire did not detach model links: child2.parent=%v children=%d", child2.parent, len(parent2.children))
	}
	if len(deleteCalls) != 0 {
		t.Fatalf("ShutdownSafety retire emitted XDeleteProperty: %v", deleteCalls)
	}
}

func TestX11CenterOverParentPhaseGuards(t *testing.T) {
	var moved [][2]int32
	fakeX := &xlibAPI{
		translateCoordinates: func(_ uintptr, _, _ uint64, _, _ int32, dx, dy *int32, _ *uint64) int32 {
			*dx, *dy = 400, 300
			return 1
		},
		moveWindow: func(_ uintptr, _ uint64, x, y int32) int32 {
			moved = append(moved, [2]int32{x, y})
			return 1
		},
	}
	p := &plat{x: fakeX, dpy: 1, root: 1, scale: 1}

	newPair := func(parentPhase x11MapPhase, hintActive bool, hintX, hintY int32, hidden bool, state platform.WindowState) (*window, *window) {
		parent := &window{
			p:           p,
			id:          10,
			currentSize: x11Size{w: 600, h: 400},
			mapping:     x11MappingState{phase: parentPhase},
			placement:   x11PlacementState{hintActive: hintActive, hintX: hintX, hintY: hintY},
			hidden:      hidden,
			state:       state,
		}
		child := &window{
			p:           p,
			id:          20,
			currentSize: x11Size{w: 200, h: 100},
		}
		child.attachToParentModel(parent)
		return parent, child
	}

	// 1. Mapped parent centers over outerOrigin().
	moved = nil
	_, cMapped := newPair(x11MapMapped, false, 0, 0, false, platform.WindowStateNormal)
	if _, ok := cMapped.centerOverParentBeforeMap(platform.FrameInsets{}); !ok || !cMapped.placement.hintActive ||
		cMapped.placement.hintX != 600 || cMapped.placement.hintY != 450 || len(moved) != 1 {
		t.Fatalf("mapped parent center failed: hint=(%v,%d,%d) moved=%v",
			cMapped.placement.hintActive, cMapped.placement.hintX, cMapped.placement.hintY, moved)
	}

	// 2. Same-frame parent in x11MapMapping without hintActive must NOT center over bogus (0,0).
	moved = nil
	_, cMappingNoHint := newPair(x11MapMapping, false, 0, 0, false, platform.WindowStateNormal)
	if _, ok := cMappingNoHint.centerOverParentBeforeMap(platform.FrameInsets{}); ok || cMappingNoHint.placement.hintActive || len(moved) != 0 {
		t.Fatalf("unmapped x11MapMapping without hint unexpectedly centered: ok=%v hint=%v moved=%v",
			ok, cMappingNoHint.placement.hintActive, moved)
	}

	// 3. Restoring parent in x11MapMapping WITH hintActive centers over restored hint coordinates.
	moved = nil
	parentRestore, cMappingHint := newPair(x11MapMapping, true, 500, 200, false, platform.WindowStateNormal)
	parentRestore.placement.saved = encodeX11Placement(x11SavedPlacement{
		x: 500, y: 200, w: 600, h: 400,
		frame:   platform.FrameInsets{Left: 10, Right: 10, Top: 30, Bottom: 10},
		monitor: x11Rect{x: 0, y: 0, width: 1920, height: 1080},
		scale:   1,
	})
	if _, ok := cMappingHint.centerOverParentBeforeMap(platform.FrameInsets{}); !ok || !cMappingHint.placement.hintActive ||
		cMappingHint.placement.hintX != 710 || cMappingHint.placement.hintY != 370 || len(moved) != 1 {
		t.Fatalf("restoring parent with hint failed: hint=(%v,%d,%d) moved=%v",
			cMappingHint.placement.hintActive, cMappingHint.placement.hintX, cMappingHint.placement.hintY, moved)
	}

	// 4. Withdrawing, hidden, or minimized parent skips centering cleanly.
	for _, tc := range []struct {
		name   string
		phase  x11MapPhase
		hint   bool
		hidden bool
		state  platform.WindowState
	}{
		{name: "withdrawing", phase: x11MapWithdrawing, hint: true, state: platform.WindowStateNormal},
		{name: "hidden", phase: x11MapHidden, hint: true, hidden: true, state: platform.WindowStateNormal},
		{name: "minimized", phase: x11MapMapped, state: platform.WindowStateMinimized},
	} {
		moved = nil
		_, c := newPair(tc.phase, tc.hint, 500, 200, tc.hidden, tc.state)
		if _, ok := c.centerOverParentBeforeMap(platform.FrameInsets{}); ok || c.placement.hintActive || len(moved) != 0 {
			t.Fatalf("%s parent unexpectedly centered: ok=%v hint=%v moved=%v", tc.name, ok, c.placement.hintActive, moved)
		}
	}
}

func TestX11ParentChildDialogUtilityAndModalHints(t *testing.T) {
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx

		rParent := &recorder{}
		parent := h.open(platform.WindowOptions{
			Title: "parent", Width: 600, Height: 420, Resizable: true,
		}, rParent)
		h.waitFor("parent mapped", func() bool { return parent.isMapped() })

		// 1. Owned Dialog with WindowModalityWindow and TitleBarOverlay CSD.
		rDlg := &recorder{}
		dlg := h.open(platform.WindowOptions{
			Title: "modal-dlg", Width: 320, Height: 200, Resizable: true,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
			TitleBar: platform.TitleBarOverlay,
		}, rDlg)
		h.waitFor("dialog mapped", func() bool { return dlg.isMapped() })

		h.do(func() {
			if tf := p.property32(dlg.id, xaWMTransientFor, xaWindow); !slices.Equal(tf, []uint64{parent.id}) {
				t.Errorf("dialog WM_TRANSIENT_FOR = %v, want [%d]", tf, parent.id)
			}
			if wt := p.property32(dlg.id, p.atoms.netWMWindowType, xaAtom); !slices.Equal(wt, []uint64{p.atoms.netWMWindowTypeDialog}) {
				t.Errorf("dialog _NET_WM_WINDOW_TYPE = %v, want [%d]", wt, p.atoms.netWMWindowTypeDialog)
			}
			if wt := p.property32(parent.id, p.atoms.netWMWindowType, xaAtom); len(wt) != 0 {
				t.Errorf("regular parent _NET_WM_WINDOW_TYPE = %v, want empty", wt)
			}
			st := p.property32(dlg.id, p.atoms.netWMState, xaAtom)
			if !slices.Contains(st, p.atoms.netWMStateModal) || !slices.Contains(st, p.atoms.netWMStateSkipTaskbar) ||
				slices.Contains(st, p.atoms.netWMStateSkipPager) || slices.Contains(st, p.atoms.netWMStateAbove) {
				t.Errorf("dialog _NET_WM_STATE = %v, want MODAL+SKIP_TASKBAR without SKIP_PAGER/ABOVE", st)
			}

			// CSD chrome (enabled when WM advertises _NET_WM_MOVERESIZE) removes Minimize/Maximize while retaining Close.
			if dlg.decoration != nil {
				left, right, _ := dlg.DrawnControls()
				for _, ctrl := range append(slices.Clone(left), right...) {
					if ctrl == platform.WindowControlMinimize || ctrl == platform.WindowControlMaximize {
						t.Errorf("dialog DrawnControls() leaked %v (left=%v right=%v)", ctrl, left, right)
					}
				}
				if !slices.Contains(left, platform.WindowControlClose) && !slices.Contains(right, platform.WindowControlClose) {
					t.Errorf("dialog DrawnControls() missing Close (left=%v right=%v)", left, right)
				}
			}

			// Child without explicit Placement gets initial centering position hints before map.
			if dlg.needsInitialCenter {
				t.Error("visible dialog did not clear needsInitialCenter after initial map")
			}

			// Modal blocked prevents Minimize/SetMaximized/SetFullScreen and ModalAttention rings cleanly.
			parent.SetModalBlocked(true)
			parent.Minimize()
			parent.ToggleMaximize()
			parent.SetMaximized(true)
			parent.ModalAttention()
			if parent.State() != platform.WindowStateNormal {
				t.Errorf("blocked parent State() = %v, want Normal", parent.State())
			}

			// Portal ParentWindow hook resolves exact hex XID only for live visible parents.
			var gotRes linuxdesktop.ParentWindowResult
			var gotErr error
			p.Services.ResolveParentWindow(context.Background(), parent, func(res linuxdesktop.ParentWindowResult, err error) {
				gotRes, gotErr = res, err
			})
			if gotErr != nil || gotRes.PortalID != linuxdesktop.FormatX11ParentWindow(parent.id) || gotRes.AttachX11ID != parent.id {
				t.Errorf("ResolveParentWindow(parent) = %+v, err=%v", gotRes, gotErr)
			}
			parent.SetModalBlocked(false)
		})

		// 2. Utility child with WindowKindUtility + SKIP_TASKBAR + SKIP_PAGER.
		util := h.open(platform.WindowOptions{
			Title: "tool", Width: 220, Height: 160,
			Parent: parent, Kind: platform.WindowKindUtility,
		}, &recorder{})
		h.waitFor("utility mapped", func() bool { return util.isMapped() })
		h.do(func() {
			if tf := p.property32(util.id, xaWMTransientFor, xaWindow); !slices.Equal(tf, []uint64{parent.id}) {
				t.Errorf("utility WM_TRANSIENT_FOR = %v, want [%d]", tf, parent.id)
			}
			if wt := p.property32(util.id, p.atoms.netWMWindowType, xaAtom); !slices.Equal(wt, []uint64{p.atoms.netWMWindowTypeUtility}) {
				t.Errorf("utility _NET_WM_WINDOW_TYPE = %v, want [%d]", wt, p.atoms.netWMWindowTypeUtility)
			}
			st := p.property32(util.id, p.atoms.netWMState, xaAtom)
			if slices.Contains(st, p.atoms.netWMStateModal) || !slices.Contains(st, p.atoms.netWMStateSkipTaskbar) ||
				!slices.Contains(st, p.atoms.netWMStateSkipPager) || slices.Contains(st, p.atoms.netWMStateAbove) {
				t.Errorf("utility _NET_WM_STATE = %v, want SKIP_TASKBAR+SKIP_PAGER without MODAL/ABOVE", st)
			}
		})

		// 3. Standalone app-modal Dialog (Parent == nil) has DIALOG + MODAL, no TRANSIENT_FOR or SKIP_TASKBAR.
		appModal := h.open(platform.WindowOptions{
			Title: "app-modal", Width: 280, Height: 180,
			Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		h.waitFor("appModal mapped", func() bool { return appModal.isMapped() })
		h.do(func() {
			if tf := p.property32(appModal.id, xaWMTransientFor, xaWindow); len(tf) != 0 {
				t.Errorf("standalone dialog WM_TRANSIENT_FOR = %v, want empty", tf)
			}
			st := p.property32(appModal.id, p.atoms.netWMState, xaAtom)
			if !slices.Contains(st, p.atoms.netWMStateModal) || slices.Contains(st, p.atoms.netWMStateSkipTaskbar) {
				t.Errorf("standalone app-modal _NET_WM_STATE = %v, want MODAL without SKIP_TASKBAR", st)
			}
		})

		// 4. Hidden modal child retains hints across Hide -> Activate without losing WM_TRANSIENT_FOR.
		var hidDlg *window
		h.do(func() {
			pw, err := p.NewWindow(platform.WindowOptions{
				Title: "hidden-dlg", Width: 240, Height: 140,
				Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
				Hidden: true,
			}, &recorder{})
			if err != nil {
				t.Errorf("NewWindow(hidden-dlg): %v", err)
				return
			}
			hidDlg = pw.(*window)
			if !hidDlg.needsInitialCenter {
				t.Error("hidden child cleared needsInitialCenter prematurely")
			}
			hidDlg.Activate()
		})
		h.waitFor("hidden dialog mapped", func() bool { return hidDlg.isMapped() })
		h.do(func() {
			if hidDlg.needsInitialCenter {
				t.Error("hidden dialog kept needsInitialCenter after Activate")
			}
			if tf := p.property32(hidDlg.id, xaWMTransientFor, xaWindow); !slices.Equal(tf, []uint64{parent.id}) {
				t.Errorf("activated dialog WM_TRANSIENT_FOR = %v, want [%d]", tf, parent.id)
			}
			hidDlg.Hide()
			// Delete property manually to confirm finishActivateMap restores it upon next Activate.
			p.x.deleteProperty(p.dpy, hidDlg.id, p.atoms.netWMState)
		})
		h.waitFor("hidden dialog withdrawn", func() bool { return hidDlg.mapping.phase == x11MapHidden })
		h.do(hidDlg.Activate)
		h.waitFor("re-activated dialog mapped", func() bool { return hidDlg.isMapped() })
		h.do(func() {
			st := p.property32(hidDlg.id, p.atoms.netWMState, xaAtom)
			if !slices.Contains(st, p.atoms.netWMStateModal) {
				t.Errorf("re-activated dialog _NET_WM_STATE missing MODAL: %v", st)
			}
		})

		// 5. Closing parent while live child stays open deletes child's WM_TRANSIENT_FOR.
		h.do(parent.Close)
		tx.sync()
		h.do(func() {
			if tf := p.property32(dlg.id, xaWMTransientFor, xaWindow); len(tf) != 0 {
				t.Errorf("child WM_TRANSIENT_FOR survived parent Close: %v", tf)
			}
			dlg.Close()
			util.Close()
			appModal.Close()
			hidDlg.Close()
		})
	})
}

func TestX11ResolvePlacementAndPendingParentCenterAnchor(t *testing.T) {
	savedFrame := encodeX11Placement(x11SavedPlacement{
		x:       100,
		y:       80,
		w:       600,
		h:       400,
		frame:   platform.FrameInsets{Left: 2, Right: 2, Top: 20, Bottom: 2},
		monitor: x11Rect{x: 0, y: 0, width: 1920, height: 1080},
		scale:   1,
	})
	pendingFrame := encodeX11Placement(x11SavedPlacement{
		x:       120,
		y:       90,
		w:       640,
		h:       480,
		frame:   platform.FrameInsets{Left: 6, Right: 6, Top: 32, Bottom: 8},
		monitor: x11Rect{x: 0, y: 0, width: 1920, height: 1080},
		scale:   1,
	})

	if raw, parsed, ok := resolveX11Placement(pendingFrame, savedFrame); !ok || raw != pendingFrame || parsed.frame.Top != 32 {
		t.Fatalf("expected valid pending to win: ok=%v raw=%q frame=%+v", ok, raw, parsed.frame)
	}
	if raw, parsed, ok := resolveX11Placement("corrupt", savedFrame); !ok || raw != savedFrame || parsed.frame.Top != 20 {
		t.Fatalf("expected invalid pending to fall back to saved: ok=%v raw=%q frame=%+v", ok, raw, parsed.frame)
	}
	if raw, _, ok := resolveX11Placement("corrupt", ""); ok || raw != "" {
		t.Fatalf("expected invalid/empty pair to fail: ok=%v raw=%q", ok, raw)
	}

	// parentCenterAnchor reads parent.placement.pending frame extents when
	// frameExtents() is unavailable and placement.saved is still empty.
	p := &plat{
		x: &xlibAPI{
			getWindowProperty: func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32 {
				return 1
			},
		},
	}
	parent := &window{
		p:           p,
		currentSize: x11Size{w: 640, h: 480},
		mapping:     x11MappingState{phase: x11MapMapping},
		placement: x11PlacementState{
			hintActive: true,
			hintX:      120,
			hintY:      90,
			pending:    pendingFrame,
		},
	}
	child := &window{p: p, parent: parent}
	rect, ok := child.parentCenterAnchor()
	if !ok {
		t.Fatal("parentCenterAnchor returned false with pending placement")
	}
	want := x11Rect{x: 120, y: 90, width: 640 + 12, height: 480 + 40}
	if rect != want {
		t.Fatalf("parentCenterAnchor = %+v, want %+v", rect, want)
	}
}
