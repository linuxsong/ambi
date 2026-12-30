//go:build darwin && !ios && arm64

package darwin

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/testexcl"
)

type panelTrayHandler struct {
	trayRecorder
	anchors    []platform.TrayAnchor
	menuOpens  int
	onActiveAt func(anchor platform.TrayAnchor)
	onMenuOpen func()
}

func (h *panelTrayHandler) ActivatedAt(anchor platform.TrayAnchor) {
	h.anchors = append(h.anchors, anchor)
	h.activated++
	if h.onActiveAt != nil {
		h.onActiveAt(anchor)
	} else if h.onActivate != nil {
		h.onActivate()
	}
}

func (h *panelTrayHandler) MenuOpening() {
	h.menuOpens++
	if h.onMenuOpen != nil {
		h.onMenuOpen()
	}
}

func openTrayWithPanel(t *testing.T, opts platform.TrayPanelOptions, th *panelTrayHandler, rec *recorder) (*tray, *trayPanel) {
	t.Helper()
	var tr *tray
	var panel *trayPanel
	onMain(t, func() {
		pt, err := gui.NewTray(platform.TraySpec{
			Icon:     trayIcon(36, 36),
			Template: true,
			Tooltip:  "ambi panel",
			Menu:     testTrayMenu,
			Activate: true,
		}, th)
		if err != nil {
			panic(err)
		}
		tr = pt.(*tray)
		pp, err := gui.NewTrayPanel(tr, opts, rec)
		if err != nil {
			panic(err)
		}
		panel = pp.(*trayPanel)
	})
	t.Cleanup(func() {
		onMain(t, func() {
			if panel != nil {
				panel.Close()
			}
			if tr != nil {
				tr.Close()
			}
		})
	})
	return tr, panel
}

func waitTrayAnchored(t *testing.T, tr *tray) {
	t.Helper()
	waitTrayPlaced(t, tr)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var anchored bool
		onMain(t, func() { anchored = tr.anchor().Rect.W > 0 })
		if anchored {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	var diag string
	onMain(t, func() {
		btn := send(tr.item, "button")
		win := send(btn, "window")
		winFrame := msgRect(win, sel("frame"))
		screens, primaryH := queryAppKitScreens()
		diag = fmt.Sprintf("winFrame=%+v primaryH=%v anchor=%+v screens=%+v", winFrame, primaryH, tr.anchor(), screens)
	})
	t.Fatalf("timed out waiting for status item anchored in menu bar (%s)", diag)
}

func screenWorkAreaTopLeft(panel *trayPanel) platform.Rect {
	screens, primaryH := queryAppKitScreens()
	if len(screens) == 0 {
		return platform.Rect{}
	}
	sc := send(panel.nsWindow, "screen")
	if sc == 0 {
		return screens[0].visible
	}
	return appKitRectToTopLeft(msgRect(sc, sel("visibleFrame")), primaryH)
}

func TestGUITrayPanel(t *testing.T) {
	testexcl.Exclusive(t)
	requireVisibleGUI(t)

	t.Run("AnchorAndResize", func(t *testing.T) {
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 320, Height: 420}, th, rec)
		waitTrayAnchored(t, tr)

		onMain(t, func() {
			if !panel.hidden || sendBool(panel.nsWindow, "isVisible") {
				mainFatalf("new tray panel should start hidden")
			}
			if sendBool(panel.nsWindow, "canBecomeMainWindow") || !sendBool(panel.nsWindow, "canBecomeKeyWindow") {
				mainFatalf("panel window capabilities mismatch: canKey=%v canMain=%v",
					sendBool(panel.nsWindow, "canBecomeKeyWindow"), sendBool(panel.nsWindow, "canBecomeMainWindow"))
			}
			panel.ShowAtTray(nil)
		})
		waitFor(t, "panel key window", 3*time.Second, func() (ok bool) {
			onMain(t, func() {
				ok = sendBool(panel.nsWindow, "isVisible") && sendBool(panel.nsWindow, "isKeyWindow")
			})
			return ok
		})
		onMain(t, func() {
			if sendBool(panel.nsWindow, "isMainWindow") {
				t.Errorf("tray panel became main window")
			}
			_, primaryH := queryAppKitScreens()
			pf := appKitRectToTopLeft(msgRect(panel.nsWindow, sel("frame")), primaryH)
			wa := screenWorkAreaTopLeft(panel)
			if pf.X < wa.X-1 || pf.Y < wa.Y-1 || pf.X+pf.W > wa.X+wa.W+1 || pf.Y+pf.H > wa.Y+wa.H+1 {
				t.Errorf("panel frame %+v outside visible workArea %+v", pf, wa)
			}
			anchor := tr.anchor()
			if anchor.Rect.W > 0 && pf.Y+0.5 < anchor.Rect.Y+anchor.Rect.H {
				t.Errorf("panel Y=%v should sit below status bar anchor %+v", pf.Y, anchor.Rect)
			}

			rec.get(func() { rec.resized = nil })
			panel.SetContentSize(420, 500)
			w, h, _ := panel.Size()
			if math.Abs(float64(w-420)) > 0.5 || math.Abs(float64(h-500)) > 0.5 {
				t.Errorf("Size after SetContentSize = (%v, %v), want (420, 500)", w, h)
			}
			pf2 := appKitRectToTopLeft(msgRect(panel.nsWindow, sel("frame")), primaryH)
			if pf2.X < wa.X-1 || pf2.Y < wa.Y-1 || pf2.X+pf2.W > wa.X+wa.W+1 || pf2.Y+pf2.H > wa.Y+wa.H+1 {
				t.Errorf("resized panel %+v outside workArea %+v", pf2, wa)
			}

			panel.SetAppearance(platform.WindowAppearanceDark)
			darkName := goString(send(send(panel.nsWindow, "appearance"), "name"))
			panel.SetAppearance(platform.WindowAppearanceLight)
			lightName := goString(send(send(panel.nsWindow, "appearance"), "name"))
			if darkName == "" || lightName == "" || darkName == lightName {
				t.Errorf("appearance did not switch: dark=%q light=%q", darkName, lightName)
			}

			// WorkAreaSize and top-anchored FitContent resizing checks.
			ww, wh, ok := panel.WorkAreaSize(nil)
			if !ok || ww <= 0 || wh <= 0 {
				t.Errorf("WorkAreaSize(nil) = (%v, %v, %v), want positive work area", ww, wh, ok)
			}
			panel.SetContentSize(320, 260)
			pfGrow := appKitRectToTopLeft(msgRect(panel.nsWindow, sel("frame")), primaryH)
			panel.SetContentSize(320, 140)
			pfShrink := appKitRectToTopLeft(msgRect(panel.nsWindow, sel("frame")), primaryH)
			if math.Abs(float64(pfGrow.Y-pfShrink.Y)) > 1 ||
				math.Abs(float64(pfGrow.H-260)) > 0.5 ||
				math.Abs(float64(pfShrink.H-140)) > 0.5 {
				t.Errorf("top-anchored resize mismatch: grow=%+v shrink=%+v", pfGrow, pfShrink)
			}
			if pfGrow.X < wa.X-1 || pfGrow.Y < wa.Y-1 || pfGrow.X+pfGrow.W > wa.X+wa.W+1 || pfGrow.Y+pfGrow.H > wa.Y+wa.H+1 {
				t.Errorf("grow frame %+v outside workArea %+v", pfGrow, wa)
			}
		})
		onMain(t, func() { panel.HidePanel() })

		// Hidden pre-show SetContentSize should show directly at the fitted dimensions.
		onMain(t, func() {
			panel.SetContentSize(320, 180)
			panel.ShowAtTray(nil)
		})
		waitFor(t, "panel reopened after hidden SetContentSize", 3*time.Second, func() (ok bool) {
			onMain(t, func() {
				ok = sendBool(panel.nsWindow, "isVisible")
			})
			return ok
		})
		onMain(t, func() {
			_, primaryH := queryAppKitScreens()
			pf := appKitRectToTopLeft(msgRect(panel.nsWindow, sel("frame")), primaryH)
			if math.Abs(float64(pf.W-320)) > 0.5 || math.Abs(float64(pf.H-180)) > 0.5 {
				t.Errorf("hidden pre-show frame = %+v, want 320x180", pf)
			}
			panel.HidePanel()
		})
	})

	t.Run("GPURenderAndReopenLatencyAndHiddenZeroFrames", func(t *testing.T) {
		lib, err := wgpunative.Load()
		if errors.Is(err, wgpunative.ErrLibraryNotFound) {
			skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable: %w", err))
		}
		if err != nil {
			t.Fatal(err)
		}
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 320, Height: 420}, th, rec)
		waitTrayPlaced(t, tr)

		var (
			mu        sync.Mutex
			ctx       *gpu.Context
			surf      *gpu.Surface
			presented int
			attempts  int
			renderErr error
			sc        scene.Scene
			pw, ph    int
			reopenCh  chan time.Duration
			openStart time.Time
		)
		configure := func() {
			width, height, scale := panel.Size()
			pw, ph = int(math.Round(float64(width*scale))), int(math.Round(float64(height*scale)))
			if err := surf.Configure(pw, ph); err != nil {
				panic(err)
			}
		}
		onMain(t, func() {
			target := panel.Target()
			device, err := wgpunative.Open(lib, &target)
			if err != nil {
				panic(err)
			}
			if ctx, err = gpu.NewContext(device); err != nil {
				panic(err)
			}
			if surf, err = ctx.NewSurface(target); err != nil {
				panic(err)
			}
			configure()
			if send(panel.layer, "device") == 0 {
				panic("wgpu did not configure panel CAMetalLayer")
			}
		})
		t.Cleanup(func() {
			onMain(t, func() {
				if surf != nil {
					surf.Close()
				}
				if ctx != nil {
					if err := ctx.DeviceError(); err != nil {
						t.Errorf("gpu device error: %v", err)
					}
					ctx.Close()
				}
			})
		})

		rec.get(func() {
			rec.onFrame = func() {
				sc.Reset(pw, ph, scene.Color{R: 0.14, G: 0.16, B: 0.2, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 16, Y: 16, W: float32(pw) - 32, H: float32(ph) / 3},
					Fill:   scene.Color{R: 0.25, G: 0.65, B: 0.95, A: 1},
					Radii:  scene.UniformRadii(12),
				})
				err := surf.Render(&sc, nil)
				mu.Lock()
				attempts++
				if err == nil {
					presented++
				} else if !errors.Is(err, gpu.ErrSkipped) {
					renderErr = err
				}
				ch := reopenCh
				start := openStart
				if ch != nil && err == nil {
					reopenCh = nil
					mu.Unlock()
					ch <- time.Since(start)
					return
				}
				again := ch == nil && presented < 3 && attempts < 240 && renderErr == nil
				mu.Unlock()
				if again {
					panel.RequestFrame()
				}
			}
			rec.onResized = func() {
				configure()
				panel.RequestFrame()
			}
		})

		onMain(t, func() { panel.ShowAtTray(nil) })
		waitFor(t, "initial 3 panel GPU frames", 10*time.Second, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return presented >= 3 || attempts >= 240 || renderErr != nil
		})
		mu.Lock()
		p, rerr := presented, renderErr
		mu.Unlock()
		if rerr != nil {
			t.Fatalf("Render: %v", rerr)
		}
		if p < 3 {
			t.Fatalf("presented = %d, want >= 3", p)
		}

		latencies := make([]time.Duration, 0, 5)
		for i := range 5 {
			onMain(t, func() { panel.HidePanel() })
			time.Sleep(30 * time.Millisecond)
			ch := make(chan time.Duration, 1)
			mu.Lock()
			reopenCh = ch
			openStart = time.Now()
			mu.Unlock()
			onMain(t, func() { panel.ShowAtTray(nil) })
			select {
			case d := <-ch:
				latencies = append(latencies, d)
			case <-time.After(3 * time.Second):
				t.Fatalf("reopen #%d timed out waiting for rendered frame", i)
			}
		}
		sorted := slices.Clone(latencies)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		p50 := sorted[len(sorted)/2]
		maxD := sorted[len(sorted)-1]
		t.Logf("tray panel reopen latency (n=5): P50=%v Max=%v samples=%v", p50, maxD, latencies)
		if p50 > 100*time.Millisecond {
			t.Errorf("reopen P50 = %v, want <= 100ms", p50)
		}

		// Hidden zero-frames check for 200ms (even if RequestFrame is called while hidden).
		onMain(t, func() { panel.HidePanel() })
		var beforeFrames int
		rec.get(func() { beforeFrames = rec.frames })
		onMain(t, func() { panel.RequestFrame() })
		time.Sleep(200 * time.Millisecond)
		var afterFrames int
		rec.get(func() { afterFrames = rec.frames })
		onMain(t, func() {
			if delta := afterFrames - beforeFrames; delta != 0 {
				t.Errorf("rendered %d frames while hidden for 200ms, want 0", delta)
			}
			if !panel.linkPaused || panel.timer != 0 {
				t.Errorf("hidden frame schedulers active: linkPaused=%v timer=%#x", panel.linkPaused, panel.timer)
			}
		})
	})

	t.Run("SixLeftClickToggleAntiRace", func(t *testing.T) {
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 300, Height: 380}, th, rec)
		waitTrayPlaced(t, tr)

		rec.get(func() {
			rec.onFocus = func(focused bool) {
				if !focused && !panel.hidden {
					panel.HidePanel()
				}
			}
		})
		th.onActiveAt = func(anchor platform.TrayAnchor) {
			if panel.hidden {
				panel.ShowAtTray(&anchor)
			} else {
				panel.HidePanel()
			}
		}

		// Explicitly exercise the race where mouseDown on the status item causes
		// windowDidResignKey before the button action fires.
		onMain(t, func() {
			panel.ShowAtTray(nil)
			button := send(tr.item, "button")
			win := send(button, "window")
			frame := msgConvRect(button, sel("convertRect:toView:"), msgRect(button, sel("bounds")), 0)
			at := nsPoint{X: frame.Origin.X + frame.Size.W/2, Y: frame.Origin.Y + frame.Size.H/2}
			now := msgF64(send(class("NSProcessInfo"), "processInfo"), sel("systemUptime"))
			ev := send(class("NSEvent"), "mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
				uint64(evLeftDown), at, uint64(0), now, int64(send(win, "windowNumber")), objc.ID(0), int64(777), int64(1), float32(1))
			// Simulate resignKey finding the button click under currentEvent/mouseLocation.
			panel.HidePanel()
			tr.armSuppressToggle(ev)
			tr.clicked(ev)
			if !panel.hidden {
				mainFatalf("anti-race suppression failed to stop immediate reopen")
			}
		})

		var states []bool
		for range 6 {
			onMain(t, func() {
				clickTray(tr, evLeftDown, evLeftUp, 0)
				states = append(states, !panel.hidden && sendBool(panel.nsWindow, "isVisible"))
			})
			time.Sleep(15 * time.Millisecond)
		}
		want := []bool{true, false, true, false, true, false}
		if !slices.Equal(states, want) {
			t.Errorf("6x left click toggle states = %v, want %v", states, want)
		}
	})

	t.Run("RightClickClosesPanelBeforeMenu", func(t *testing.T) {
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 300, Height: 380}, th, rec)
		waitTrayAnchored(t, tr)

		cases := []struct {
			name            string
			down, up, flags uint64
		}{
			{"right click", evRightDown, evRightUp, 0},
			{"ctrl left click", evLeftDown, evLeftUp, flagControl},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var (
					mu       sync.Mutex
					events   []string
					menuDone bool
					stop     func()
				)
				addEv := func(s string) {
					mu.Lock()
					events = append(events, s)
					mu.Unlock()
				}
				th.onMenuOpen = func() {
					addEv("menu-opening")
					panel.HidePanel()
					if panel.hidden {
						addEv("panel-hidden")
					}
				}
				onMain(t, func() {
					panel.ShowAtTray(nil)
					stop = whenMenuOpens(tr.menu, func() {
						if panel.hidden && !sendBool(panel.nsWindow, "isVisible") {
							addEv("menu-tracking-while-hidden")
						} else {
							addEv("menu-tracking-while-visible")
						}
						send(tr.menu, "cancelTracking")
						mu.Lock()
						menuDone = true
						mu.Unlock()
					})
					clickTray(tr, tc.down, tc.up, tc.flags)
				})
				waitFor(t, tc.name+" menu opened and dismissed", 3*time.Second, func() (done bool) {
					mu.Lock()
					ready := menuDone
					mu.Unlock()
					if !ready {
						return false
					}
					onMain(t, func() { done = send(tr.item, "menu") == 0 })
					return done
				})
				onMain(t, func() {
					if stop != nil {
						stop()
					}
				})
				want := []string{"menu-opening", "panel-hidden", "menu-tracking-while-hidden"}
				mu.Lock()
				got := slices.Clone(events)
				mu.Unlock()
				if !slices.Equal(got, want) {
					t.Errorf("%s sequence = %v, want %v", tc.name, got, want)
				}
			})
		}
	})

	t.Run("MainWindowNonInterferenceAndBlurHide", func(t *testing.T) {
		mainRec := &recorder{}
		mainWin := openWindow(t, platform.WindowOptions{Title: "ambi main win", Width: 300, Height: 200}, mainRec)
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 300, Height: 360}, th, rec)
		waitTrayPlaced(t, tr)

		rec.get(func() {
			rec.onFocus = func(focused bool) {
				if !focused {
					panel.HidePanel()
				}
			}
		})

		onMain(t, func() { panel.ShowAtTray(nil) })
		waitFor(t, "panel focus over main window", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = sendBool(panel.nsWindow, "isKeyWindow") })
			return ok
		})
		onMain(t, func() {
			if mainWin.closed || !sendBool(mainWin.nsWindow, "isVisible") {
				t.Errorf("main window disrupted when panel opened")
			}
			if sendBool(mainWin.nsWindow, "isKeyWindow") {
				t.Errorf("main window remained key when panel took key focus")
			}
			// Clicking back to main window blurs the panel and auto-hides it.
			mainWin.Activate()
		})
		waitFor(t, "panel auto-hides on blur", 3*time.Second, func() (ok bool) {
			onMain(t, func() {
				ok = panel.hidden && !sendBool(panel.nsWindow, "isVisible")
			})
			return ok
		})
		onMain(t, func() {
			if mainWin.closed {
				t.Errorf("main window closed unexpectedly")
			}
		})
	})

	t.Run("DrawnIMEAndKeyboard", func(t *testing.T) {
		loadTextInputTest()
		th := &panelTrayHandler{}
		rec := &recorder{doc: &fakeDoc{text: "ab", caret: 2, x: 20, y: 40}}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 320, Height: 260}, th, rec)
		waitTrayPlaced(t, tr)

		onMain(t, func() {
			panel.ShowAtTray(nil)
			panel.SetTextInput(drawnInput("panel-search"))
		})
		waitFor(t, "panel ready for IME", 2*time.Second, func() (ok bool) {
			onMain(t, func() { ok = sendBool(panel.nsWindow, "isKeyWindow") })
			return ok
		})
		onMain(t, func() {
			rec.takeLog()
			rec.keys = nil
			ev := keyEvent(t, panel.window, evKeyDown, 125, "\uF701", 0, false)
			send(panel.view, "keyDown:", ev)
			if len(rec.keys) == 0 || rec.keys[0].Key != "down" {
				t.Errorf("panel keys = %+v, want down key event", rec.keys)
			}
			send(panel.view, "setMarkedText:selectedRange:replacementRange:", attributed("nihao"), nsRange{Location: 5}, noRange)
			var actual nsRange
			cand := tiFirstRect(panel.view, sel(selFirstRect), nsRange{Location: 2, Length: 0}, &actual)
			winFrame := msgRect(panel.nsWindow, sel("frame"))
			if cand.Origin.X < winFrame.Origin.X || cand.Origin.X > winFrame.Origin.X+winFrame.Size.W {
				t.Errorf("IME candidate rect %+v outside panel frame %+v", cand, winFrame)
			}
			send(panel.view, "insertText:replacementRange:", attributed("你好"), noRange)
			log := rec.takeLog()
			if !slices.Contains(log, "preedit:nihao@5") || !slices.Contains(log, "imecommit:你好") {
				t.Errorf("panel IME log = %v, want preedit:nihao@5 and imecommit:你好", log)
			}
		})
	})

	t.Run("FullScreenSpace", func(t *testing.T) {
		fsWin := openWindow(t, platform.WindowOptions{Title: "ambi fullscreen host", Width: 360, Height: 240, Resizable: true}, &recorder{})
		th := &panelTrayHandler{}
		rec := &recorder{}
		tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 300, Height: 340}, th, rec)
		waitTrayPlaced(t, tr)

		onMain(t, func() {
			const fullScreenPrimary = uint64(1 << 7)
			beh := uint64(send(fsWin.nsWindow, "collectionBehavior"))
			send(fsWin.nsWindow, "setCollectionBehavior:", beh|fullScreenPrimary)
			fsWin.Activate()
			send(fsWin.nsWindow, "toggleFullScreen:", objc.ID(0))
		})
		waitFor(t, "enter native fullscreen", 10*time.Second, func() (ok bool) {
			onMain(t, func() { ok = fsWin.inFullScreen() && !fsWin.isFullScreenTransition() })
			return ok
		})
		t.Cleanup(func() {
			var inFS bool
			onMain(t, func() {
				if !fsWin.closed && fsWin.inFullScreen() {
					inFS = true
					send(fsWin.nsWindow, "toggleFullScreen:", objc.ID(0))
				}
			})
			if inFS {
				waitFor(t, "exit native fullscreen", 10*time.Second, func() (ok bool) {
					onMain(t, func() { ok = fsWin.closed || (!fsWin.inFullScreen() && !fsWin.isFullScreenTransition()) })
					return ok
				})
			}
		})

		onMain(t, func() { panel.ShowAtTray(nil) })
		waitFor(t, "panel visible in fullscreen space", 3*time.Second, func() (ok bool) {
			onMain(t, func() {
				ok = sendBool(panel.nsWindow, "isVisible") &&
					sendBool(panel.nsWindow, "isOnActiveSpace") &&
					sendBool(panel.nsWindow, "isKeyWindow")
			})
			return ok
		})
		onMain(t, func() {
			if !fsWin.inFullScreen() {
				t.Errorf("opening tray panel exited host full screen")
			}
			panel.HidePanel()
		})
	})

	t.Run("BuiltInAccessibility", func(t *testing.T) {
		th := &panelTrayHandler{}
		rec := &recorder{}
		_, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 300, Height: 300}, th, rec)
		btn := &platform.AXNode{ID: "panel/ok", Role: "button", Label: "OK", X: 20, Y: 20, W: 80, H: 28,
			Checked: -1, Focused: true, Actions: []string{"press", "focus"}}
		root := &platform.AXNode{ID: "root", Role: "window", Label: "Panel", Checked: -1, Children: []*platform.AXNode{btn}}
		onMain(t, func() {
			panel.ShowAtTray(nil)
			publishAXNow(panel.window, root)
			checkAXElements(t, panel.window, root)
			el := panel.ax.nodes[axKey{id: "panel/ok"}].el
			if !sendBool(el, "accessibilityPerformPress") {
				t.Errorf("panel AX button did not accept press")
			}
		})
		onMain(t, func() {})
		onMain(t, func() {
			if !slices.Equal(rec.axActions, []string{"panel/ok:press"}) {
				t.Errorf("axActions = %v, want [panel/ok:press]", rec.axActions)
			}
		})
	})

	t.Run("TrayCloseLifecycle", func(t *testing.T) {
		th := &panelTrayHandler{}
		rec := &recorder{}
		pt, err := func() (platform.Tray, error) {
			var tOut platform.Tray
			var errOut error
			onMain(t, func() {
				tOut, errOut = gui.NewTray(platform.TraySpec{Icon: trayIcon(36, 36), Activate: true}, th)
			})
			return tOut, errOut
		}()
		if err != nil {
			t.Fatal(err)
		}
		tr := pt.(*tray)
		var panel *trayPanel
		onMain(t, func() {
			pp, err := gui.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 300, Height: 300}, rec)
			if err != nil {
				panic(err)
			}
			panel = pp.(*trayPanel)
			panel.ShowAtTray(nil)
			panel.Close()
			tr.Close()
		})
		onMain(t, func() {
			if rec.closed != 1 {
				t.Errorf("panel Closed count = %d, want 1", rec.closed)
			}
			if panel.owner != nil || tr.panel != nil || !tr.closed {
				t.Errorf("lifecycle links remained after close: panel.owner=%v tr.panel=%v tr.closed=%v",
					panel.owner, tr.panel, tr.closed)
			}
		})
	})
}

func TestGUITrayPanelPeerHelper(t *testing.T) {
	if os.Getenv("AMBI_TRAY_PANEL_PEER") != "1" {
		t.Skip("helper subprocess for TestGUITrayPanelPeer")
	}
	requireVisibleGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi tray panel peer", Width: 240, Height: 140}, &recorder{})
	onMain(t, func() {
		w.Activate()
		activateApp(gui.nsApp)
	})
	waitFor(t, "peer frontmost", 5*time.Second, func() (ok bool) {
		onMain(t, func() { ok = frontmostPID() == os.Getpid() && sendBool(gui.nsApp, "isActive") })
		return ok
	})
	fmt.Println("PEER_READY")
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
	}
}

func TestGUITrayPanelPeer(t *testing.T) {
	requireVisibleGUI(t)
	loadTextInputTest()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	bgWin := openWindow(t, platform.WindowOptions{Title: "ambi bg main window", Width: 280, Height: 180}, &recorder{})
	th := &panelTrayHandler{}
	rec := &recorder{doc: &fakeDoc{text: "peer", caret: 4, x: 20, y: 40}}
	tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 320, Height: 300}, th, rec)
	waitTrayPlaced(t, tr)

	startPeer := func() (*exec.Cmd, func()) {
		cmd := exec.Command(exe, "-test.run=^TestGUITrayPanelPeerHelper$", "-test.v")
		cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=1", "AMBI_TRAY_PANEL_PEER=1",
			"AMBI_WGPU_LIB="+os.Getenv("AMBI_WGPU_LIB"),
			"AMBI_ACCESSKIT_LIB="+os.Getenv("AMBI_ACCESSKIT_LIB"))
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ready := make(chan bool, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				if sc.Text() == "PEER_READY" {
					ready <- true
					return
				}
			}
			ready <- false
		}()
		select {
		case ok := <-ready:
			if !ok {
				_ = stdin.Close()
				_ = cmd.Wait()
				t.Fatal("peer helper exited before PEER_READY")
			}
		case <-time.After(10 * time.Second):
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal("timed out waiting for peer helper")
		}
		var stopOnce sync.Once
		stop := func() {
			stopOnce.Do(func() {
				_ = stdin.Close()
				waitDone := make(chan error, 1)
				go func() { waitDone <- cmd.Wait() }()
				select {
				case <-waitDone:
				case <-time.After(2 * time.Second):
					_ = cmd.Process.Kill()
					<-waitDone
				}
			})
		}
		return cmd, stop
	}

	cmd, stopPeer := startPeer()
	defer stopPeer()

	waitFor(t, "peer owns foreground", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = frontmostPID() == cmd.Process.Pid && !sendBool(gui.nsApp, "isActive")
		})
		return ok
	})

	// 1. Default NonactivatingPanel + makeKeyAndOrderFront: when another app is frontmost.
	onMain(t, func() {
		panel.ShowAtTray(nil)
		panel.SetTextInput(drawnInput("peer-input"))
	})
	waitFor(t, "panel key window with peer frontmost", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = sendBool(panel.nsWindow, "isKeyWindow") })
		return ok
	})
	onMain(t, func() {
		activeAfterMakeKey := sendBool(gui.nsApp, "isActive")
		bgIsKey := sendBool(bgWin.nsWindow, "isKeyWindow")
		t.Logf("makeKeyAndOrderFront probe: frontmost=%d self=%d nsApp.isActive=%v panel.isKey=%v bgMain.isKey=%v",
			frontmostPID(), os.Getpid(), activeAfterMakeKey, sendBool(panel.nsWindow, "isKeyWindow"), bgIsKey)
		if bgIsKey {
			t.Errorf("background main window became key when tray panel opened")
		}
		rec.takeLog()
		rec.keys = nil
		ev := keyEvent(t, panel.window, evKeyDown, 125, "\uF701", 0, false)
		send(panel.view, "keyDown:", ev)
		send(panel.view, "setMarkedText:selectedRange:replacementRange:", attributed("py"), nsRange{Location: 2}, noRange)
		send(panel.view, "insertText:replacementRange:", attributed("拼"), noRange)
		if len(rec.keys) == 0 || rec.keys[0].Key != "down" {
			t.Errorf("panel keys when peer had foreground = %+v, want down", rec.keys)
		}
		log := rec.takeLog()
		if !slices.Contains(log, "preedit:py@2") || !slices.Contains(log, "imecommit:拼") {
			t.Errorf("peer IME log = %v, want preedit:py@2 and imecommit:拼", log)
		}
		panel.HidePanel()
	})
	stopPeer()

	// 2. Diagnostic comparison: re-activate a fresh peer and measure orderFront: vs makeKeyAndOrderFront:.
	cmd2, stopPeer2 := startPeer()
	defer stopPeer2()
	waitFor(t, "peer2 owns foreground", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = frontmostPID() == cmd2.Process.Pid && !sendBool(gui.nsApp, "isActive") })
		return ok
	})
	onMain(t, func() {
		panel.hidden = false
		send(panel.nsWindow, "orderFront:", objc.ID(0))
		orderFrontKey := sendBool(panel.nsWindow, "isKeyWindow")
		orderFrontActive := sendBool(gui.nsApp, "isActive")
		t.Logf("orderFront: probe (with peer frontmost): panel.isKey=%v nsApp.isActive=%v firstResponderIsView=%v",
			orderFrontKey, orderFrontActive, send(panel.nsWindow, "firstResponder") == panel.view)
		panel.SetTextInput(nil)
		panel.HidePanel()
	})
	stopPeer2()
	onMain(t, func() {
		bgWin.Activate()
		activateApp(gui.nsApp)
	})
	waitFor(t, "self active again", 5*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = frontmostPID() == os.Getpid() && sendBool(gui.nsApp, "isActive")
		})
		return ok
	})
}

func TestGUITrayPanelAccessKit(t *testing.T) {
	requireVisibleGUIAccessKit(t)
	th := &panelTrayHandler{}
	rec := &recorder{}
	tr, panel := openTrayWithPanel(t, platform.TrayPanelOptions{Width: 320, Height: 260}, th, rec)
	waitTrayPlaced(t, tr)

	var expectedFrame nsRect
	btn := &platform.AXNode{ID: "ak-btn", Role: "button", Label: "Connect", Checked: -1,
		X: 16, Y: 20, W: 90, H: 28, Actions: []string{"press"}}
	root := &platform.AXNode{ID: "root", Role: "window", Label: "Tray Panel", Checked: -1,
		W: 320, H: 260, Children: []*platform.AXNode{btn}}
	onMain(t, func() {
		if panel.accessKit == nil {
			mainFatalf("panel accessKit adapter was not initialized")
		}
		panel.ShowAtTray(nil)
		panel.SetAccessibility(root)
		vp := nsRect{Origin: nsPoint{X: 16, Y: 20}, Size: nsSize{W: 90, H: 28}}
		expectedFrame = msgRectToRect(panel.nsWindow, sel("convertRectToScreen:"),
			msgConvRect(panel.view, sel("convertRect:toView:"), vp, 0))
	})
	exerciseAccessKitFocus(t, panel.window)
	onMain(t, func() {
		b := axElementWithRole(panel.view, "AXButton")
		if b == 0 {
			mainFatalf("AccessKit button missing on tray panel")
		}
		if got := goString(send(b, "accessibilityTitle")); got != "Connect" {
			t.Errorf("button title = %q, want Connect", got)
		}
		if got := msgRect(b, sel("accessibilityFrame")); got != expectedFrame {
			t.Errorf("button frame = %+v, want %+v", got, expectedFrame)
		}
		if !sendBool(b, "accessibilityPerformPress") {
			t.Errorf("AccessKit panel button press returned false")
		}
	})
	onMain(t, func() {})
	onMain(t, func() {
		if !slices.Equal(rec.axActions, []string{"ak-btn:press"}) {
			t.Errorf("axActions = %v, want [ak-btn:press]", rec.axActions)
		}
	})
}
