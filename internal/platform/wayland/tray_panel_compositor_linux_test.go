//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"
	"unsafe"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni/snitest"
)

type waylandPanelTrayHandler struct {
	activated    int
	anchors      []platform.TrayAnchor
	menuOpens    int
	menuSelects  []string
	onActiveAt   func(platform.TrayAnchor)
	onMenuOpen   func()
	onMenuSelect func(string)
}

func (h *waylandPanelTrayHandler) Activated() {
	h.activated++
}

func (h *waylandPanelTrayHandler) ActivatedAt(a platform.TrayAnchor) {
	h.anchors = append(h.anchors, a)
	h.activated++
	if h.onActiveAt != nil {
		h.onActiveAt(a)
	}
}

func (h *waylandPanelTrayHandler) MenuSelected(id string) {
	h.menuSelects = append(h.menuSelects, id)
	if h.onMenuSelect != nil {
		h.onMenuSelect(id)
	}
}

func (h *waylandPanelTrayHandler) MenuOpening() {
	h.menuOpens++
	if h.onMenuOpen != nil {
		h.onMenuOpen()
	}
}

type waylandPanelWindowHandler struct {
	window            *window
	frames            int
	contentLostFrames int
	resized           [][3]float32
	focus             []bool
	visibility        []bool
	closed            int
	onFrame           func()
	onResized         func()
	onFocus           func(bool)
}

func (h *waylandPanelWindowHandler) Frame(info platform.FrameInfo) {
	h.frames++
	if info.ContentLost {
		h.contentLostFrames++
	}
	if h.onFrame != nil {
		h.onFrame()
	}
}

func (h *waylandPanelWindowHandler) Resized(w, ht, s float32) {
	h.resized = append(h.resized, [3]float32{w, ht, s})
	if h.onResized != nil {
		h.onResized()
	}
}

func (h *waylandPanelWindowHandler) FocusChanged(f bool) {
	h.focus = append(h.focus, f)
	if h.onFocus != nil {
		h.onFocus(f)
	}
}

func (h *waylandPanelWindowHandler) VisibilityChanged(v bool) {
	h.visibility = append(h.visibility, v)
}

func (h *waylandPanelWindowHandler) Pointer(platform.PointerEvent)     {}
func (h *waylandPanelWindowHandler) Scroll(platform.ScrollEvent)       {}
func (h *waylandPanelWindowHandler) Key(platform.KeyEvent) bool        { return false }
func (h *waylandPanelWindowHandler) Text(string)                       {}
func (h *waylandPanelWindowHandler) Preedit(platform.PreeditEvent)     {}
func (h *waylandPanelWindowHandler) IMECommit(platform.IMECommitEvent) {}
func (h *waylandPanelWindowHandler) TitleBarChanged()                  {}
func (h *waylandPanelWindowHandler) StateChanged()                     {}
func (h *waylandPanelWindowHandler) Moved()                            {}
func (h *waylandPanelWindowHandler) CloseRequested() bool              { return false }
func (h *waylandPanelWindowHandler) AXAction(string, string)           {}
func (h *waylandPanelWindowHandler) ReplaceText(int, int, string)      {}
func (h *waylandPanelWindowHandler) SelectText(int, int)               {}
func (h *waylandPanelWindowHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (h *waylandPanelWindowHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *waylandPanelWindowHandler) TextIndexAt(float32, float32) int { return -1 }
func (h *waylandPanelWindowHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *waylandPanelWindowHandler) Closed()               { h.closed++ }
func (h *waylandPanelWindowHandler) HostEvent(string, any) {}

func TestWaylandTrayPanel(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("needs a session bus: run under dbus-run-session")
	}
	w, err := snitest.Start()
	if err != nil {
		t.Skipf("no private session bus for fake StatusNotifierWatcher: %v", err)
	}
	defer w.Close()

	app := protocolClient(t)

	type activationCall struct {
		token   string
		surface uintptr
	}
	var activations []activationCall
	var decoModes []uint32
	trackedDecos := map[uintptr]bool{}
	var panel *trayPanel

	protocolCall(t, app, func() bool {
		native := *app.client
		send := native.marshal
		native.marshal = func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, a *uintptr) uintptr {
			if app.decorations != 0 && proxy == app.decorations && op == 1 {
				ret := send(proxy, op, iface, version, flags, a)
				if ret != 0 {
					trackedDecos[ret] = true
				}
				return ret
			}
			if trackedDecos[proxy] && op == 1 && a != nil {
				args := unsafe.Slice(a, 1)
				decoModes = append(decoModes, uint32(args[0]))
			}
			if app.activationManager != 0 && proxy == app.activationManager && op == 2 && a != nil {
				args := unsafe.Slice(a, 2)
				activations = append(activations, activationCall{
					token:   nativeString(args[0]),
					surface: args[1],
				})
			}
			return send(proxy, op, iface, version, flags, a)
		}
		app.client = &native
		return true
	})

	th := &waylandPanelTrayHandler{}
	var tr *waylandTray
	panelRec := &waylandPanelWindowHandler{}
	if err := protocolCall(t, app, func() error {
		pt, err := app.NewTray(platform.TraySpec{
			Tooltip:  "ambi wayland tray panel",
			Activate: true,
			Menu: []platform.MenuItem{
				{ID: "show", Title: "Show Main"},
				{ID: "quit", Title: "Quit", Key: "mod-q"},
			},
		}, th)
		if err != nil {
			return err
		}
		tr = pt.(*waylandTray)
		pp, err := app.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 320, Height: 420}, panelRec)
		if err != nil {
			return err
		}
		panel = pp.(*trayPanel)
		panelRec.window = panel.window
		return nil
	}); err != nil {
		t.Fatalf("NewTray/NewTrayPanel: %v", err)
	}

	itemName, ok := w.Registered(10 * time.Second)
	if !ok {
		t.Fatalf("SNI item did not register")
	}

	// 1. Initially hidden: 0 frames over 200ms and undecorated contract.
	protocolCall(t, app, func() bool {
		if !panel.hidden || panel.initialSent {
			t.Errorf("new panel should start hidden without initial commit")
		}
		if h := panel.StandardTitleBarHeight(); h != 0 {
			t.Errorf("StandardTitleBarHeight = %v, want 0", h)
		}
		l, r, _ := panel.DrawnControls()
		if len(l) != 0 || len(r) != 0 {
			t.Errorf("DrawnControls = (%v, %v), want empty", l, r)
		}
		if app.decorations != 0 && !slices.Contains(decoModes, 1) {
			t.Errorf("expected zxdg_toplevel_decoration_v1.set_mode(1) for tray panel, got modes %v", decoModes)
		}
		panel.RequestFrame()
		if !panel.nextFrame().IsZero() {
			t.Errorf("hidden panel nextFrame is non-zero")
		}
		return true
	})
	time.Sleep(200 * time.Millisecond)
	if frames := protocolCall(t, app, func() int { return panelRec.frames }); frames != 0 {
		t.Fatalf("rendered %d frames while initially hidden, want 0", frames)
	}

	// Present SHM buffer only when freshly configured and not occluded.
	// Remapping recreates the xdg_surface/xdg_toplevel role on hide/reopen so
	// both Sway and Weston deliver a new configure and ContentLost frame.
	presentForFrame := func() {
		if panel.hidden || panel.hasBuffer || panel.Occluded() || !panel.pacing.configured {
			return
		}
		pf := panel.PreparePresent()
		if pf == nil {
			return
		}
		pf.BeforePresent()
		mapProtocolWindow(panel.window)
		panel.CompletePresent(pf, true)
	}
	var openAt time.Time
	var reopenCh chan time.Duration
	protocolCall(t, app, func() bool {
		panelRec.onResized = func() { presentForFrame() }
		panelRec.onFrame = func() {
			presentForFrame()
			if reopenCh != nil && panel.hasBuffer && !panel.Occluded() && panel.pacing.configured {
				ch := reopenCh
				reopenCh = nil
				ch <- time.Since(openAt)
			}
		}
		th.onActiveAt = func(a platform.TrayAnchor) {
			if panel.hidden {
				panel.ShowAtTray(&a)
			} else {
				panel.HidePanel()
			}
		}
		return true
	})

	// 2. Inject ProvideXdgActivationToken + SNI Activate(300, 20) and verify configure, SHM present, activation.
	if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.ProvideXdgActivationToken", 0, "panel-tok-1").Err; err != nil {
		t.Fatalf("ProvideXdgActivationToken: %v", err)
	}
	if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(300), int32(20)).Err; err != nil {
		t.Fatalf("SNI Activate: %v", err)
	}
	awaitClient(t, app, "panel configured, presented SHM buffer, and rendered frame", func() bool {
		return !panel.hidden && panel.pacing.configured && !panel.Occluded() && panel.hasBuffer && panelRec.frames > 0
	})
	protocolCall(t, app, func() bool {
		if len(th.anchors) == 0 || !th.anchors[0].HasPoint || th.anchors[0].X != 300 || th.anchors[0].Y != 20 {
			t.Errorf("ActivatedAt anchors = %+v, want point (300,20)", th.anchors)
		}
		if app.activationManager != 0 {
			want := activationCall{token: "panel-tok-1", surface: panel.surface}
			if !slices.Contains(activations, want) {
				t.Errorf("xdg_activation_v1 calls = %+v, missing %+v", activations, want)
			}
		}
		return true
	})

	// 3. 5x hide/reopen cycle and 200ms hidden 0-frame invariant.
	latencies := make([]time.Duration, 0, 5)
	for i := range 5 {
		prevLost := protocolCall(t, app, func() int {
			lost := panelRec.contentLostFrames
			panel.HidePanel()
			return lost
		})
		awaitClient(t, app, "unmapSync completed after HidePanel", func() bool {
			return panel.hidden && !panel.hasBuffer && !panel.unmapPending() && panel.xdg == 0 && panel.top == 0
		})
		ch := make(chan time.Duration, 1)
		protocolCall(t, app, func() bool {
			reopenCh = ch
			openAt = time.Now()
			panel.ShowAtTray(nil)
			return true
		})
		select {
		case d := <-ch:
			latencies = append(latencies, d)
			awaitClient(t, app, "reopened panel delivered ContentLost frame", func() bool {
				return panel.xdg != 0 && panel.top != 0 && panel.pacing.configured && !panel.Occluded() && panelRec.contentLostFrames > prevLost
			})
		case <-time.After(5 * time.Second):
			state := protocolCall(t, app, func() string {
				return fmt.Sprintf("hidden=%v initialSent=%v unmapSync=%v unmapFeedback=%v hasBuffer=%v configured=%v suspended=%v stalled=%v pending=%v repaint=%v callback=%v cbDue=%v frames=%d",
					panel.hidden, panel.initialSent, panel.unmapSync, panel.unmapFeedback, panel.hasBuffer,
					panel.pacing.configured, panel.pacing.suspended, panel.pacing.stalled,
					panel.pacing.pending, panel.pacing.repaint, panel.callback, panel.pacing.callbackDue, panelRec.frames)
			})
			t.Fatalf("wayland tray panel reopen #%d timed out (%s)", i, state)
		}
	}
	sorted := slices.Clone(latencies)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	t.Logf("wayland tray panel reopen latency (n=5): P50=%v Max=%v samples=%v",
		sorted[len(sorted)/2], sorted[len(sorted)-1], latencies)

	framesBeforeHidden := protocolCall(t, app, func() int {
		panel.HidePanel()
		panel.RequestFrame()
		return panelRec.frames
	})
	awaitClient(t, app, "unmapSync after HidePanel", func() bool {
		return panel.hidden && !panel.unmapPending()
	})
	time.Sleep(200 * time.Millisecond)
	if delta := protocolCall(t, app, func() int { return panelRec.frames - framesBeforeHidden }); delta != 0 {
		t.Fatalf("rendered %d frames while hidden for 200ms, want 0", delta)
	}

	// 4. SetContentSize updates size and delivers Resized.
	protocolCall(t, app, func() bool {
		panel.ShowAtTray(nil)
		return true
	})
	awaitClient(t, app, "panel reopened before resize", func() bool {
		return !panel.hidden && panel.hasBuffer
	})
	protocolCall(t, app, func() bool {
		panelRec.resized = nil
		panel.SetContentSize(380, 460)
		lw, lh, _ := panel.Size()
		if lw != 380 || lh != 460 {
			t.Errorf("Size after SetContentSize = (%v, %v), want (380, 460)", lw, lh)
		}
		if len(panelRec.resized) == 0 {
			t.Errorf("Resized not delivered on SetContentSize")
		}
		return true
	})

	// 5. AboutToShow(0) closes open panel via MenuOpening without consuming XDG activation token.
	var menuOpenedToken, menuClickToken string
	var menuSeq []string
	protocolCall(t, app, func() bool {
		th.onMenuOpen = func() {
			menuSeq = append(menuSeq, "menu-opening")
			menuOpenedToken = app.trayToken
			panel.HidePanel()
			if panel.hidden {
				menuSeq = append(menuSeq, "panel-hidden")
			}
		}
		th.onMenuSelect = func(string) {
			menuClickToken = app.trayToken
		}
		return true
	})
	if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.ProvideXdgActivationToken", 0, "menu-keep-tok").Err; err != nil {
		t.Fatalf("ProvideXdgActivationToken menu-keep-tok: %v", err)
	}
	if err := w.Conn().Object(itemName, "/MenuBar").Call("com.canonical.dbusmenu.AboutToShow", 0, int32(0)).Err; err != nil {
		t.Fatalf("AboutToShow(0): %v", err)
	}
	awaitClient(t, app, "MenuOpening hid panel", func() bool {
		return panel.hidden && len(menuSeq) == 2
	})
	if !reflect.DeepEqual(menuSeq, []string{"menu-opening", "panel-hidden"}) || menuOpenedToken != "" {
		t.Fatalf("menu opening seq=%v tokenDuringMenuOpening=%q", menuSeq, menuOpenedToken)
	}
	// Verify "menu-keep-tok" is still intact for the actual menu click.
	if err := w.Conn().Object(itemName, "/MenuBar").Call("com.canonical.dbusmenu.Event", 0, int32(1), "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatalf("dbusmenu Event clicked: %v", err)
	}
	awaitClient(t, app, "MenuSelected delivered", func() bool {
		return slices.Equal(th.menuSelects, []string{"show"})
	})
	if menuClickToken != "menu-keep-tok" {
		t.Fatalf("token during MenuSelected = %q, want %q", menuClickToken, "menu-keep-tok")
	}
	awaitClient(t, app, "unmapSync before focus/toggle test", func() bool {
		return !panel.unmapPending()
	})

	// 6. Seat external leave anti-race suppression vs mainWin switch, plus 6x toggle alternation.
	mainHandler := &protocolWindowHandler{focus: make(chan bool, 16)}
	if err := protocolCall(t, app, func() error {
		mw, err := app.NewWindow(platform.WindowOptions{Title: "Main", Width: 260, Height: 160, Resizable: true}, mainHandler)
		if err == nil {
			mainHandler.window = mw.(*window)
		}
		return err
	}); err != nil {
		t.Fatalf("NewWindow mainWin: %v", err)
	}
	protocolCall(t, app, func() bool {
		panelRec.onFocus = func(f bool) {
			if !f {
				panel.HidePanel()
			}
		}
		panel.ShowAtTray(nil)
		var seat *inputSeat
		for _, s := range app.input.seats {
			if s.keyboard != 0 || seat == nil {
				seat = s
			}
		}
		if seat != nil {
			// Switching focus to mainWin (in-app) must NOT arm tray toggle suppression.
			seat.focus(panel.window)
			seat.focus(mainHandler.window)
			if !tr.suppressToggleUntil.IsZero() {
				t.Errorf("switching focus to in-app mainWin armed toggle suppression")
			}
			// Re-open panel and simulate external focus loss (seat.focus(nil)) -> arms suppression.
			panel.ShowAtTray(nil)
			seat.focus(panel.window)
			seat.focus(nil)
		} else {
			panel.HidePanel()
			panel.armOwnerSuppress(waylandSuppressToggleWindow)
		}
		return true
	})
	// Clear any unmapSync from the above before firing suppressed Activate.
	awaitClient(t, app, "unmapSync ready after blur hide", func() bool {
		return panel.hidden && !panel.unmapPending()
	})
	if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(300), int32(20)).Err; err != nil {
		t.Fatalf("suppressed Activate: %v", err)
	}
	awaitClient(t, app, "suppressed Activate processed", func() bool {
		return panel.hidden
	})
	// Check whether tr.suppressToggleUntil was cleared (or if suppressed within window, already consumed).
	if !protocolCall(t, app, func() bool { return panel.hidden }) {
		t.Fatalf("anti-race suppression failed: immediate SNI Activate reopened panel")
	}

	var toggleStates []bool
	for range 6 {
		before := th.activated
		if err := w.Conn().Object(itemName, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.Activate", 0, int32(300), int32(20)).Err; err != nil {
			t.Fatalf("toggle Activate: %v", err)
		}
		awaitClient(t, app, "tray toggle", func() bool { return th.activated > before })
		protocolCall(t, app, func() bool {
			toggleStates = append(toggleStates, !panel.hidden)
			return true
		})
		awaitClient(t, app, "panel ready for next toggle", func() bool {
			return panel.unmapSync == 0
		})
	}
	wantToggle := []bool{true, false, true, false, true, false}
	if !reflect.DeepEqual(toggleStates, wantToggle) {
		t.Errorf("6x SNI Activate toggle states = %v, want %v", toggleStates, wantToggle)
	}

	// 7. Lifecycle cleanup on Close.
	protocolCall(t, app, func() bool {
		panel.Close()
		tr.Close()
		if panelRec.closed != 1 {
			t.Errorf("panel Closed = %d, want 1", panelRec.closed)
		}
		if panel.owner != nil || tr.panel != nil || !tr.closed {
			t.Errorf("panel/tray links left open: panel.owner=%v tr.panel=%v tr.closed=%v",
				panel.owner, tr.panel, tr.closed)
		}
		return true
	})
}
