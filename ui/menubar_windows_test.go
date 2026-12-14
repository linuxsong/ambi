//go:build windows && amd64

package ui

import (
	"math"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/inputinject"
	"golang.org/x/sys/windows"
)

func TestMenuBarWin32InWindow(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows and send them input")
	}
	t.Setenv("AMBI_AGENT", "")
	for _, tc := range []struct {
		name    string
		overlay bool
	}{{"NoMenuBar", false}, {"Overlay", true}} {
		t.Run(tc.name, func(t *testing.T) { testMenuBarWin32InWindow(t, tc.overlay) })
	}
}

func testMenuBarWin32InWindow(t *testing.T, overlay bool) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	getMenu := user32.NewProc("GetMenu")
	foregroundWindow := user32.NewProc("GetForegroundWindow")
	clientToScreen := user32.NewProc("ClientToScreen")
	sendMessage := user32.NewProc("SendMessageW")
	type screenPoint struct{ x, y int32 }
	const (
		mouseLeftDown  = inputinject.MouseLeftDown
		mouseLeftUp    = inputinject.MouseLeftUp
		mouseRightDown = inputinject.MouseRightDown
		mouseRightUp   = inputinject.MouseRightUp
		keyAlt         = inputinject.VKMenu
		keyF10         = 0x79
		keyLeft        = inputinject.VKLeft
		keyRight       = inputinject.VKRight
		keyDown        = inputinject.VKDown
		keyEnter       = inputinject.VKReturn
		wmNCHitTest    = 0x0084
		htClient       = 1
		htCaption      = 2
		htMaxButton    = 9
		htClose        = 20

		fileMenu    = "menubar/menu0/menu"
		submenu     = fileMenu + "/recent/menu"
		captions    = "window-controls/window-controls-right/"
		contextID   = "caption-context"
		contextItem = contextID + "/menu/item0"
	)
	inject := func(input ...inputinject.Input) {
		if err := inputinject.Send(input...); err != nil {
			t.Error(err)
		}
	}

	err := Run(AppOptions{}, func(a *App) {
		a.OnError(func(err error) { t.Error(err) })
		must(t, a.SetMenus(Menu{Title: "File", Items: []MenuItem{
			{Title: "Open", Action: menuTestCopy},
			{Title: "Recent", ID: "recent", Items: []MenuItem{{Title: "Choose", Action: menuBarTestChoose}}},
		}}))
		var selectedFrom string
		contextSelections := 0
		view := func() View {
			return newView(func(cx *Cx) Element {
				bar := Div().Row().Height(max(40, cx.TitleBarArea().Height)).AlignItems(Center).Child(
					MenuBar(), Div().ID("after").Width(10).Height(10).Focusable().
						On(menuBarTestChoose.Handle(func(cx *Cx) error {
							selectedFrom = cx.FocusedID()
							return nil
						})),
				)
				if overlay {
					bar.Child(
						Tabs("tabs", "one").Width(140).Tab("one", "First").OnSelect(func(*Cx, string) {}),
						Div().ID(contextID).Size(24).MovesWindow().ContextMenu(func(*Cx) []MenuItem {
							return []MenuItem{{Title: "Overlay command", OnSelect: func(*Cx) { contextSelections++ }}}
						}),
					)
				}
				return Div().Column().Child(bar)
			})
		}
		native := a.OpenWindow(WindowOptions{Title: "Native menu", Width: 460, Height: 200}, view()).rt
		opts := WindowOptions{Title: "Drawn menu", Width: 460, Height: 200}
		if overlay {
			opts.TitleBar = TitleBarOverlay
			opts.TitleBarHeight = TitleBarHeightTall
		} else {
			opts.NoMenuBar = true
		}
		drawn := a.OpenWindow(opts, view()).rt
		if native.plat == nil || drawn.plat == nil {
			a.Quit()
			return
		}
		nativeHandle, drawnHandle := native.plat.Target().Win32Window, drawn.plat.Target().Win32Window
		drawn.handle.Activate()

		toScreen := func(p Point) (screenPoint, bool) {
			scale := float64(drawn.presented.scale)
			point := screenPoint{int32(math.Round(float64(p.X) * scale)), int32(math.Round(float64(p.Y) * scale))}
			ok, _, err := clientToScreen.Call(drawnHandle, uintptr(unsafe.Pointer(&point)))
			if ok == 0 {
				t.Errorf("ClientToScreen: %v", err)
			}
			return point, ok != 0
		}
		hitTest := func(p Point) uintptr {
			point, ok := toScreen(p)
			if !ok {
				return 0
			}
			lParam := uintptr(uint16(point.x)) | uintptr(uint16(point.y))<<16
			hit, _, _ := sendMessage.Call(drawnHandle, wmNCHitTest, 0, lParam)
			return hit
		}
		go func() {
			defer a.Post(a.Quit)
			wait := func(timeout time.Duration, probe func() bool) bool {
				deadline := time.NewTimer(timeout)
				defer deadline.Stop()
				for {
					checked := make(chan bool, 1)
					a.Post(func() { checked <- probe() })
					select {
					case <-deadline.C:
						return false
					case ok := <-checked:
						if ok {
							return true
						}
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			click := func(id string, wantHit uintptr, down, up uint32) bool {
				var pos screenPoint
				found := false
				if !wait(5*time.Second, func() bool {
					node := drawn.presented.byID.get(id)
					if node == nil || node.bounds.Intersect(node.clip).Empty() {
						return false
					}
					p := node.bounds.Intersect(node.clip).Center()
					if hit := hitTest(p); hit != wantHit {
						t.Errorf("WM_NCHITTEST on %q = %d, want %d", id, hit, wantHit)
						return true
					}
					pos, found = toScreen(p)
					return true
				}) {
					t.Errorf("timed out finding %q to click", id)
				}
				if !found {
					return false
				}
				if _, err := inputinject.MoveTo(pos.x, pos.y); err != nil {
					t.Errorf("moving to %q: %v", id, err)
					return false
				}
				if err := inputinject.Send(inputinject.MouseInput(down, 0), inputinject.MouseInput(up, 0)); err != nil {
					t.Errorf("clicking %q: %v", id, err)
					return false
				}
				return true
			}
			if !wait(5*time.Second, func() bool {
				if native.presented == nil || drawn.presented == nil {
					return false
				}
				hMenu, _, _ := getMenu.Call(nativeHandle)
				hDrawnMenu, _, _ := getMenu.Call(drawnHandle)
				if hMenu == 0 || hDrawnMenu != 0 {
					t.Errorf("HMENU handles: native %#x, drawn %#x", hMenu, hDrawnMenu)
				}
				nativeAfter := native.presented.byID.get("after")
				if native.presented.sem.Find("menubar") != nil || nativeAfter == nil || nativeAfter.bounds.X != 0 {
					t.Error("MenuBar occupied space or exposed semantics beside the native menu")
				}
				drawnAfter := drawn.presented.byID.get("after")
				if drawn.presented.sem.Find("menubar/menu0") == nil || drawnAfter == nil || drawnAfter.bounds.X <= 0 {
					t.Error("MenuBar did not occupy space and expose its File menu in the drawn menu window")
				}
				if overlay {
					frame := drawn.presented
					tab := frame.byID.get("tabs/one")
					close := frame.byID.get(captions + "close")
					if tab == nil || close == nil || frame.titleBarHeight <= 0 {
						t.Errorf("overlay geometry missing: tab=%v close=%v height=%g", tab != nil, close != nil, frame.titleBarHeight)
					} else {
						for _, tc := range []struct {
							name string
							p    Point
							want uintptr
						}{
							{"blank title bar", Point{frame.width - drawn.titleBar.report.RightInset - 12, frame.titleBarHeight / 2}, htCaption},
							{"tab", tab.bounds.Center(), htClient},
							{"close button", close.bounds.Center(), htClose},
						} {
							if got := hitTest(tc.p); got != tc.want {
								t.Errorf("WM_NCHITTEST on %s = %d, want %d", tc.name, got, tc.want)
							}
						}
					}
				}
				return true
			}) {
				t.Error("both windows did not present a frame")
				return
			}
			foreground := func() bool {
				hwnd, _, _ := foregroundWindow.Call()
				return drawn.winActive.value && hwnd == drawnHandle
			}
			if !wait(time.Second, foreground) {
				// Alt releases the foreground lock if the VM console still owns it.
				inject(inputinject.KeyInput(keyAlt, true))
				a.Post(drawn.handle.Activate)
				focused := wait(5*time.Second, foreground)
				inject(inputinject.KeyInput(keyAlt, false))
				if !focused {
					t.Error("drawn menu window did not get keyboard focus")
					return
				}
			}
			if overlay {
				for _, label := range []string{"Restore", "Maximize"} {
					if !click(captions+"maximize", htMaxButton, mouseLeftDown, mouseLeftUp) {
						return
					}
					// Keep the pointer still after each click while the
					// changing non-client boundary and next frame settle.
					if !wait(5*time.Second, func() bool {
						n := drawn.presented.sem.Find(captions + "maximize")
						return n != nil && n.Label == label
					}) {
						t.Errorf("caption click did not present a %q button", label)
						return
					}
				}
				if !click(contextID, htCaption, mouseRightDown, mouseRightUp) ||
					!click(contextItem, htClient, mouseLeftDown, mouseLeftUp) {
					return
				}
				if !wait(5*time.Second, func() bool {
					return contextSelections == 1 && drawn.presented.sem.Find(contextItem) == nil
				}) {
					t.Error("right-clicking the drag region did not open its application context menu and dispatch the choice")
					return
				}
				a.Post(func() { drawn.setFocus("after", true) })
				if !wait(5*time.Second, func() bool { return drawn.focus == "after" }) {
					t.Error("overlay content did not get focus")
					return
				}
				pressAlt := func() {
					inject(inputinject.KeyInput(keyAlt, true), inputinject.KeyInput(keyAlt, false))
				}
				pressAlt()
				if !wait(5*time.Second, func() bool {
					return drawn.focus == "menubar/menu0" && drawn.presented.sem.Find("menubar/menu0/menu") == nil
				}) {
					t.Error("standalone Alt did not focus the overlay window's File title")
					return
				}
				pressAlt()
				if !wait(5*time.Second, func() bool { return drawn.focus == "after" }) {
					t.Error("standalone Alt did not restore the overlay window's previous focus")
					return
				}
			}
			a.Post(func() { drawn.setFocus("after", true) })
			if !wait(5*time.Second, func() bool { return drawn.focus == "after" }) {
				t.Error("drawn window content did not get focus")
				return
			}
			// KeyInput marks the arrows extended, as a keyboard sends them.
			press := func(key uint16) {
				inject(inputinject.KeyInput(key, true), inputinject.KeyInput(key, false))
			}
			press(keyF10)
			if !wait(5*time.Second, func() bool { return drawn.presented.sem.Find(fileMenu) != nil }) {
				t.Error("F10 did not open the drawn menu window's File menu")
				return
			}
			press(keyDown)
			if !wait(5*time.Second, func() bool {
				n := drawn.presented.sem.Find(fileMenu + "/recent")
				return n != nil && n.Selected
			}) {
				t.Error("Down did not highlight Recent")
				return
			}
			for _, step := range []struct {
				key  uint16
				open bool
			}{{keyRight, true}, {keyLeft, false}, {keyRight, true}} {
				press(step.key)
				if !wait(5*time.Second, func() bool {
					return (drawn.presented.sem.Find(submenu) != nil) == step.open
				}) {
					t.Errorf("key %#x did not set submenu open to %v", step.key, step.open)
					return
				}
			}
			press(keyEnter)
			if !wait(5*time.Second, func() bool {
				return selectedFrom == "after" && drawn.menuBarFocus == nil &&
					drawn.focus == "after" && drawn.presented.sem.Find(fileMenu) == nil
			}) {
				t.Error("submenu selection did not dispatch and return focus to drawn window content")
			}
		}()
	})
	if err != nil {
		t.Fatal(err)
	}
}
