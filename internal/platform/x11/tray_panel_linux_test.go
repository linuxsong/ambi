//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"os"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
)

const xkB = 0x0062

type x11PanelTrayHandler struct {
	trayEvents
	anchors    []platform.TrayAnchor
	menuOpens  int
	onActiveAt func(platform.TrayAnchor)
	onMenuOpen func()
}

func (h *x11PanelTrayHandler) ActivatedAt(a platform.TrayAnchor) {
	h.anchors = append(h.anchors, a)
	h.activated++
	if h.onActiveAt != nil {
		h.onActiveAt(a)
	}
}

func (h *x11PanelTrayHandler) MenuOpening() {
	h.menuOpens++
	if h.onMenuOpen != nil {
		h.onMenuOpen()
	}
}

func TestX11TrayPanelMissingCoordinates(t *testing.T) {
	cursor := x11Point{2400, 130}
	queries := 0
	p := &plat{x: &xlibAPI{}, scale: 2, rr: &randrAPI{}, crtcsValid: true,
		crtcs: []crtcRate{{width: 1920, height: 1080, primary: true}, {x: 1920, width: 2560, height: 1440}}}
	p.x.queryPointer = func(_ uintptr, _ uint64, _, _ *uint64, rx, ry, _, _ *int32, _ *uint32) int32 {
		queries++
		*rx, *ry = cursor.x, cursor.y
		return 1
	}
	p.x.getGeometry = func(uintptr, uint64, *uint64, *int32, *int32, *uint32, *uint32, *uint32, *uint32) int32 {
		return 0
	}
	p.x.getWindowProperty = func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32 {
		return 1
	}
	tr := &x11Tray{p: p}
	panel := &trayPanel{window: &window{p: p}, owner: tr}
	tr.setPanel(panel)
	events := &x11PanelTrayHandler{}
	handler := &x11TrayHandler{inner: events, tray: tr}
	handler.ActivatedAtPoint(0, 0)
	if len(events.anchors) != 1 || !events.anchors[0].HasPoint || events.anchors[0].X != 1200 || events.anchors[0].Y != 65 {
		t.Fatalf("SNI fallback anchors = %+v", events.anchors)
	}
	cursor = x11Point{100, 200}
	if w, h, ok := panel.WorkAreaSize(&events.anchors[0]); !ok || w != 1280 || h != 720 || queries != 1 {
		t.Fatalf("work area = %v x %v, ok=%v, pointer queries=%d", w, h, ok, queries)
	}
	if d := panel.classifyDeactivateSuppress(); d != 0 {
		t.Fatalf("unrelated click armed suppression for %v", d)
	}
	cursor = x11Point{2402, 131}
	d := panel.classifyDeactivateSuppress()
	if d != x11SuppressIconWindow {
		t.Fatalf("repeat click suppress = %v, want %v", d, x11SuppressIconWindow)
	}
	panel.hidden = true
	panel.armOwnerSuppress(d)
	handler.ActivatedAtPoint(0, 0)
	if events.activated != 1 || !tr.suppressToggleUntil.IsZero() {
		t.Fatal("repeat click should consume suppression without reopening the panel")
	}
	handler.ActivatedAtPoint(0, 0)
	if events.activated != 2 {
		t.Fatal("next activation should reopen the panel")
	}
	in := panel.resolveAnchor(&platform.TrayAnchor{Gap: 10, FallbackEdge: platform.TrayEdgeBottom})
	if !in.hasPoint || in.pt != cursor || in.gap != 10 || in.fallbackEdge != platform.TrayEdgeBottom {
		t.Fatalf("gap-only anchor = %+v", in)
	}
}

func TestX11TrayPanel(t *testing.T) {
	requireX11(t)
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("needs a session bus: run under dbus-run-session")
	}
	w, err := snitest.Start()
	if err != nil {
		t.Skipf("no private session bus for a fake StatusNotifierWatcher: %v", err)
	}
	defer w.Close()

	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		mainRec := &recorder{}
		mainWin := h.open(platform.WindowOptions{Title: "ambi x11 tray main", Width: 260, Height: 160}, mainRec)
		if os.Getenv("AMBI_X11_TEST_WM") == "" {
			tx.setFocus(tx.dpy, mainWin.id, 2 /* RevertToParent */, 0)
			tx.sync()
		} else {
			h.do(func() { mainWin.Activate() })
		}

		th := &x11PanelTrayHandler{}
		var tr *x11Tray
		var panel *trayPanel
		panelRec := &recorder{}
		var setupErr error
		h.do(func() {
			pt, err := p.NewTray(platform.TraySpec{
				Tooltip:  "ambi x11 tray panel",
				Activate: true,
				Menu: []platform.MenuItem{
					{ID: "show", Title: "Show Main"},
					{ID: "quit", Title: "Quit", Key: "mod-q"},
				},
			}, th)
			if err != nil {
				setupErr = err
				return
			}
			tr = pt.(*x11Tray)
			// Exercise the compositor snapshot even under a bare X server.
			composited := p.composited
			p.composited = true
			pp, err := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 320, Height: 420}, panelRec)
			p.composited = composited
			if err != nil {
				setupErr = err
				return
			}
			panel = pp.(*trayPanel)
			if !panel.occlusion.composited {
				t.Error("tray panel did not inherit the compositor state")
			}
			panel.occlusion.composited = composited
		})
		if setupErr != nil {
			h.fatalf("NewTray/NewTrayPanel: %v", setupErr)
		}

		itemName, ok := w.Registered(20 * time.Second)
		if !ok {
			h.fatalf("tray SNI item did not register")
		}

		// 1. Verify initial hidden state and 0 frames over 200ms even if RequestFrame is called.
		h.do(func() {
			if !panel.hidden || panel.isMapped() {
				t.Errorf("new panel should start hidden/unmapped: hidden=%v mapped=%v", panel.hidden, panel.isMapped())
			}
			panel.RequestFrame()
		})
		time.Sleep(200 * time.Millisecond)
		h.do(func() {
			if panelRec.frames != 0 {
				t.Errorf("rendered %d frames while initially hidden, want 0", panelRec.frames)
			}
		})

		// 2. Verify X11 decoration and EWMH utility/skip/above properties.
		motifBytes, _ := tx.property(panel.id, p.atoms.motifWMHints)
		if len(motifBytes) < 16 {
			t.Errorf("_MOTIF_WM_HINTS missing (len=%d)", len(motifBytes))
		} else {
			hints := unsafe.Slice((*uint64)(unsafe.Pointer(&motifBytes[0])), len(motifBytes)/8)
			if hints[0]&(1<<1) == 0 || hints[2] != 0 {
				t.Errorf("_MOTIF_WM_HINTS = %v, want flags&(1<<1)!=0 and decorations=0", hints)
			}
		}
		if wtype := p.property32(panel.id, p.atoms.netWMWindowType, xaAtom); !slices.Contains(wtype, p.atoms.netWMWindowTypeUtility) {
			t.Errorf("_NET_WM_WINDOW_TYPE = %v, missing UTILITY (%d)", wtype, p.atoms.netWMWindowTypeUtility)
		}
		if state := p.property32(panel.id, p.atoms.netWMState, xaAtom); !slices.Contains(state, p.atoms.netWMStateSkipTaskbar) ||
			!slices.Contains(state, p.atoms.netWMStateSkipPager) || !slices.Contains(state, p.atoms.netWMStateAbove) {
			t.Errorf("_NET_WM_STATE = %v, want SKIP_TASKBAR/SKIP_PAGER/ABOVE", state)
		}

		// 3. A host without coordinates must anchor at the X11 pointer.
		th.onActiveAt = func(a platform.TrayAnchor) {
			if panel.hidden {
				panel.ShowAtTray(&a)
			} else {
				panel.HidePanel()
			}
		}
		tx.motion(640, 20)
		if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(0), int32(0)).Err; err != nil {
			h.fatalf("SNI Activate: %v", err)
		}
		h.waitFor("panel mapped and focused", func() bool {
			return !panel.hidden && panel.isMapped() && panel.focused
		})
		h.do(func() {
			if len(th.anchors) == 0 || !th.anchors[0].HasPoint || th.anchors[0].X != 640/p.scale || th.anchors[0].Y != 20/p.scale {
				t.Errorf("Activate(0, 0) did not use the X11 pointer: %+v", th.anchors)
			}
			ox, oy := tx.origin(panel.id)
			gw, gh := tx.size(panel.id)
			rootW, rootH := p.trayRootGeometry()
			if ox < 0 || oy < 0 || ox+int32(gw) > rootW || oy+int32(gh) > rootH {
				t.Errorf("panel (%d,%d %dx%d) out of root %dx%d", ox, oy, gw, gh, rootW, rootH)
			}
			panelRec.keys = nil
		})
		tx.tap(xkB)
		h.waitFor("panel keyboard press+release", func() bool {
			return len(panelRec.keys) >= 2
		})
		h.do(func() {
			if panelRec.keys[0].Key != "b" || !panelRec.keys[0].Down || panelRec.keys[1].Down {
				t.Errorf("unexpected panel keys: %+v", panelRec.keys)
			}
		})

		// 4. SetContentSize while visible updates size and delivers Resized.
		h.do(func() {
			panelRec.resized = nil
			panel.SetContentSize(360, 440)
			lw, lh, _ := panel.Size()
			if lw != 360 || lh != 440 {
				t.Errorf("Size after SetContentSize = (%v, %v), want (360, 440)", lw, lh)
			}
			if len(panelRec.resized) == 0 {
				t.Errorf("Resized not delivered on SetContentSize")
			}
		})

		// 5. Switch focus to mainWin (simulating external blur auto-hide) and verify 0 frames when hidden.
		h.do(func() {
			panelRec.focus = nil
			if os.Getenv("AMBI_X11_TEST_WM") != "" {
				mainWin.Activate()
			}
		})
		if os.Getenv("AMBI_X11_TEST_WM") == "" {
			tx.setFocus(tx.dpy, mainWin.id, 2 /* RevertToParent */, 0)
			tx.sync()
		}
		h.waitFor("panel focus out", func() bool {
			return !panel.focused && slices.Contains(panelRec.focus, false)
		})
		var framesAfterHide int
		h.do(func() {
			panel.HidePanel()
			framesAfterHide = panelRec.frames
			panel.RequestFrame()
			if mainWin.closed || !mainWin.isMapped() {
				t.Errorf("mainWin disrupted while hiding tray panel")
			}
		})
		time.Sleep(200 * time.Millisecond)
		h.do(func() {
			if delta := panelRec.frames - framesAfterHide; delta != 0 {
				t.Errorf("rendered %d frames while hidden for 200ms, want 0", delta)
			}
		})

		// 6. Anti-race suppression (clicking tray icon while blur closes panel) + 6x toggle alternation.
		h.do(func() {
			panel.ShowAtTray(nil)
			panel.HidePanel()
			panel.armOwnerSuppress(x11SuppressIconWindow)
		})
		if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(960), int32(20)).Err; err != nil {
			h.fatalf("suppressed Activate: %v", err)
		}
		h.do(func() {}) // drain UI posts
		var antiRaceHidden bool
		h.do(func() { antiRaceHidden = panel.hidden })
		if !antiRaceHidden {
			h.fatalf("anti-race suppression failed: immediate SNI Activate reopened panel")
		}

		var toggleStates []bool
		for range 6 {
			before := th.activated
			if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(960), int32(20)).Err; err != nil {
				h.fatalf("toggle Activate: %v", err)
			}
			h.waitFor("tray toggle", func() bool { return th.activated > before })
			h.do(func() {
				toggleStates = append(toggleStates, !panel.hidden)
			})
		}
		wantToggle := []bool{true, false, true, false, true, false}
		if !reflect.DeepEqual(toggleStates, wantToggle) {
			t.Errorf("6x SNI Activate toggle states = %v, want %v", toggleStates, wantToggle)
		}

		// 7. dbusmenu AboutToShow(0) closes an open panel via MenuOpening().
		var seq []string
		th.onMenuOpen = func() {
			seq = append(seq, "menu-opening")
			panel.HidePanel()
			if panel.hidden {
				seq = append(seq, "panel-hidden")
			}
		}
		h.do(func() { panel.ShowAtTray(nil) })
		h.waitFor("panel open before menu", func() bool { return !panel.hidden && panel.isMapped() })
		if err := w.Conn().Object(itemName, "/MenuBar").Call("com.canonical.dbusmenu.AboutToShow", 0, int32(0)).Err; err != nil {
			h.fatalf("AboutToShow(0): %v", err)
		}
		h.waitFor("panel closed by MenuOpening", func() bool { return panel.hidden && len(seq) == 2 })
		if !reflect.DeepEqual(seq, []string{"menu-opening", "panel-hidden"}) {
			t.Errorf("menu opening sequence = %v", seq)
		}

		// 8. Lifecycle cleanup on Close.
		var panelWindowID uint64
		h.do(func() {
			panelWindowID = panel.id
			panel.Close()
			tr.Close()
			if panelRec.closed != 1 {
				t.Errorf("panel Closed = %d, want 1", panelRec.closed)
			}
			if panel.owner != nil || tr.panel != nil || !tr.closed {
				t.Errorf("panel/tray links not cleaned up: owner=%v tr.panel=%v tr.closed=%v",
					panel.owner, tr.panel, tr.closed)
			}
		})
		if tx.exists(panelWindowID) {
			t.Errorf("panel X window still exists in root tree after Close")
		}
	})
}

type stubX11PlatformTray struct {
	platform.Tray
	closed int
}

func (s *stubX11PlatformTray) Close() { s.closed++ }

type x11FocusLossSpyHandler struct {
	platform.Handler
	onFocus func(bool)
}

func (h *x11FocusLossSpyHandler) FocusChanged(focused bool) {
	if h.onFocus != nil {
		h.onFocus(focused)
	}
}

func TestX11TrayRelinkAndFanInStaleEdge(t *testing.T) {
	t1 := &x11Tray{Tray: &stubX11PlatformTray{}}
	t2 := &x11Tray{Tray: &stubX11PlatformTray{}}
	p1 := &trayPanel{window: &window{hidden: true}}
	p2 := &trayPanel{window: &window{hidden: true}}

	relinkPanel(t1, p1)
	gen1 := p1.relinkGen
	if p1.owner != t1 || t1.livePanel() != p1 || gen1 == 0 {
		t.Fatalf("initial relink failed: owner=%v live=%v gen=%d", p1.owner, t1.livePanel(), gen1)
	}
	relinkPanel(t1, p1)
	if p1.relinkGen != gen1 {
		t.Fatalf("idempotent relink bumped relinkGen from %d to %d", gen1, p1.relinkGen)
	}
	relinkPanel(t1, p2)
	if p1.owner != nil || p1.relinkGen <= gen1 || p2.owner != t1 || t1.livePanel() != p2 {
		t.Fatalf("replace relink wrong: p1.owner=%v p2.owner=%v t1.live=%v", p1.owner, p2.owner, t1.livePanel())
	}
	relinkPanel(t2, p2)
	if t1.livePanel() != nil || p2.owner != t2 || t2.livePanel() != p2 {
		t.Fatalf("relink to t2 wrong: t1.live=%v p2.owner=%v t2.live=%v", t1.livePanel(), p2.owner, t2.livePanel())
	}

	// White-box fan-in stale edge: T1.panel == P && T2.panel == P && P.owner == T2.
	t1.panel = p2
	t1.Close()
	if p2.owner != t2 || t2.livePanel() != p2 || t1.panel != nil {
		t.Fatalf("T1.Close corrupted T2 ownership: p2.owner=%v t2.live=%v t1.panel=%v", p2.owner, t2.livePanel(), t1.panel)
	}
	t2.Close()
	if p2.owner != nil || t2.panel != nil {
		t.Fatalf("T2.Close left dangling edge: p2.owner=%v t2.panel=%v", p2.owner, t2.panel)
	}

	// Stale mirror cache self-heals on livePanel() and shouldSuppressToggle treats it as hidden.
	t3 := &x11Tray{Tray: &stubX11PlatformTray{}, panel: p1, suppressToggleUntil: time.Now().Add(time.Second)}
	p1.hidden = false
	p1.owner = nil
	if !t3.shouldSuppressToggle(time.Now()) {
		t.Fatal("shouldSuppressToggle did not treat stale mirror edge as hidden")
	}
	if t3.panel != nil {
		t.Fatal("livePanel did not lazily clear stale mirror cache")
	}

	// window.retire() detaches panel and removes window before synchronous drag-leave callback.
	p := &plat{windows: make(map[uint64]*window)}
	t4 := &x11Tray{Tray: &stubX11PlatformTray{}, p: p}
	var sawOwnerNil, sawRemoved bool
	h4 := &x11LifecycleSpyHandler{
		onDrag: func(platform.ExternalDragEvent) {
			sawOwnerNil = t4.panel == nil
			_, exists := p.windows[99]
			sawRemoved = !exists
		},
	}
	w4 := &window{p: p, id: 99, h: h4}
	w4.xdnd.active = true
	tp4 := &trayPanel{window: w4}
	w4.panel = tp4
	p.windows[99] = w4
	p.order = []*window{w4}
	relinkPanel(t4, tp4)
	w4.retire()
	if !sawOwnerNil || !sawRemoved || tp4.owner != nil || t4.panel != nil {
		t.Fatalf("retire ordering wrong: ownerNil=%v removed=%v owner=%v panel=%v", sawOwnerNil, sawRemoved, tp4.owner, t4.panel)
	}
}

func TestX11PanelFocusLossTokenFourCases(t *testing.T) {
	newHarness := func() (*x11Tray, *x11Tray, *window, *trayPanel, *x11FocusLossSpyHandler) {
		p := &plat{
			scale:   1,
			windows: make(map[uint64]*window),
			x: &xlibAPI{
				queryPointer: func(_ uintptr, _ uint64, _, _ *uint64, rx, ry, _, _ *int32, _ *uint32) int32 {
					*rx, *ry = 100, 100
					return 1
				},
				getGeometry: func(uintptr, uint64, *uint64, *int32, *int32, *uint32, *uint32, *uint32, *uint32) int32 {
					return 0
				},
				getWindowProperty: func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32 {
					return 1
				},
			},
		}
		t1 := &x11Tray{Tray: &stubX11PlatformTray{}, p: p}
		t2 := &x11Tray{Tray: &stubX11PlatformTray{}, p: p}
		h := &x11FocusLossSpyHandler{}
		w := &window{p: p, focused: true, h: h}
		tp := &trayPanel{
			window:        w,
			hasLastAnchor: true,
			lastAnchor:    x11AnchorInput{hasPoint: true, pt: x11Point{x: 100, y: 100}},
		}
		w.panel = tp
		relinkPanel(t1, tp)
		return t1, t2, w, tp, h
	}

	ev := &xFocusChangeEvent{Type: evFocusOut}

	t.Run("initially-hidden-returns-zero-token", func(t *testing.T) {
		t1, _, w, _, _ := newHarness()
		w.hidden = true
		w.focusChange(ev)
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("initially hidden panel armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("reentrant-close-in-focus-callback", func(t *testing.T) {
		t1, _, w, tp, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				w.closed = true
				relinkPanel(nil, tp)
			}
		}
		w.focusChange(ev)
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("closed panel armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("reentrant-relink-to-t2", func(t *testing.T) {
		t1, t2, w, tp, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				relinkPanel(t2, tp)
			}
		}
		w.focusChange(ev)
		if !t1.suppressToggleUntil.IsZero() || !t2.suppressToggleUntil.IsZero() {
			t.Fatalf("relinked panel armed suppression: t1=%v t2=%v", t1.suppressToggleUntil, t2.suppressToggleUntil)
		}
	})

	t.Run("reentrant-detach-reattach-same-owner-aba", func(t *testing.T) {
		t1, _, w, tp, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
				relinkPanel(nil, tp)
				relinkPanel(t1, tp)
			}
		}
		w.focusChange(ev)
		if !t1.suppressToggleUntil.IsZero() {
			t.Fatalf("ABA relink armed suppression: %v", t1.suppressToggleUntil)
		}
	})

	t.Run("normal-hide-arms-owner", func(t *testing.T) {
		t1, _, w, _, h := newHarness()
		h.onFocus = func(f bool) {
			if !f {
				w.hidden = true
			}
		}
		w.focusChange(ev)
		if t1.suppressToggleUntil.IsZero() {
			t.Fatal("normal FocusOut hide did not arm suppression")
		}
	})
}
