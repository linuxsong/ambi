//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func currentTitleBarButtons(w *window) (group nsRect) {
	for i := range 3 {
		button := send(w.nsWindow, "standardWindowButton:", uint64(i))
		frame := msgConvRect(w.view, sel("convertRect:fromView:"), msgRect(button, sel("frame")), send(button, "superview"))
		group = unionTitleBarRects(group, frame)
	}
	return group
}

func TestGUIOverlayTitleBarGeometry(t *testing.T) {
	requireGUI(t)
	var standard float32
	for _, test := range []struct {
		name   string
		height platform.TitleBarHeightOption
		custom float32
	}{
		{name: "Standard"},
		{name: "Tall", height: platform.TitleBarHeightTall},
		{name: "clamp to Standard", height: platform.TitleBarHeightTall, custom: 1},
		{name: "custom", custom: 112},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := openWindow(t, platform.WindowOptions{
				Title: "ambi overlay geometry", Width: 500, Height: 300, Hidden: true, Resizable: true,
				TitleBar: platform.TitleBarOverlay, TitleBarHeight: test.height, TitleBarCustomHeight: test.custom,
			}, &recorder{})
			var area platform.TitleBarArea
			var group nsRect
			var width, height, naturalHeight float32
			var rtl bool
			onMain(t, func() {
				width, height, _ = w.Size()
				area = w.TitleBarArea()
				frame := msgRect(w.nsWindow, sel("frame"))
				layout := msgRect(w.nsWindow, sel("contentLayoutRect"))
				naturalHeight = float32(frame.Size.H - layout.Size.H)
				group = currentTitleBarButtons(w)
				rtl = send(w.nsWindow, "windowTitlebarLayoutDirection") == layoutRightToLeft
			})
			if width != 500 || height != 300 || naturalHeight <= 0 || !approx(area.Height, max(naturalHeight, test.custom)) {
				t.Fatalf("size %.1fx%.1f, title bar %+v, AppKit height %.1f", width, height, area, naturalHeight)
			}
			if group.Size.W <= 0 || group.Size.H <= 0 || group.Origin.Y < 0 || group.Origin.Y+group.Size.H > float64(area.Height) {
				t.Fatalf("native group %+v is outside title bar %+v", group, area)
			}
			if rtl {
				if area.LeftInset != 0 || !approx(area.RightInset, width-float32(group.Origin.X)) {
					t.Errorf("right-to-left title bar %+v does not match group %+v", area, group)
				}
			} else if !approx(area.LeftInset, float32(group.Origin.X+group.Size.W)) || area.RightInset != 0 {
				t.Errorf("title bar %+v does not match group %+v", area, group)
			}
			switch test.name {
			case "Standard":
				standard = area.Height
			case "Tall":
				if area.Height <= standard {
					t.Errorf("Tall height %.1f did not exceed Standard height %.1f", area.Height, standard)
				}
			case "clamp to Standard":
				if !approx(area.Height, standard) {
					t.Errorf("custom height = %.1f, want Standard height %.1f", area.Height, standard)
				}
			}
			if test.custom > 0 && !approx(float32(group.Origin.Y+group.Size.H/2), area.Height/2) {
				t.Errorf("group %+v is not centered in a %.1f pt title bar", group, area.Height)
			}
		})
	}
}

func TestGUIOverlayTitleBarPlacement(t *testing.T) {
	requireVisibleGUI(t)
	t.Run("custom height", func(t *testing.T) {
		testGUIOverlayTitleBarPlacement(t, platform.TitleBarHeightStandard, 110)
	})
	t.Run("Tall", func(t *testing.T) {
		testGUIOverlayTitleBarPlacement(t, platform.TitleBarHeightTall, 0)
	})
}

func testGUIOverlayTitleBarPlacement(t *testing.T, height platform.TitleBarHeightOption, customHeight float32) {
	t.Helper()
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{
		Title: "ambi overlay placement", Width: 520, Height: 340, Resizable: true,
		TitleBar: platform.TitleBarOverlay, PlaceWindowControls: true,
		TitleBarHeight: height, TitleBarCustomHeight: customHeight,
	}, rec)
	var left, right, placed platform.Rect
	var placedY float64
	const placedX = 190
	onMain(t, func() {
		left, right = w.NativeControlBounds()
		group := left
		if group.Empty() {
			group = right
		}
		placed = platform.Rect{X: placedX, Y: 160, W: group.W, H: group.H}
		placedY = float64(w.TitleBarArea().Height - group.H)
		if left.Empty() {
			w.PlaceControls(platform.Rect{}, placed)
		} else {
			w.PlaceControls(placed, platform.Rect{})
		}
	})
	if left.Empty() == right.Empty() {
		t.Fatalf("expected controls on one side, got %+v and %+v", left, right)
	}

	checkPlaced := func(label string) {
		t.Helper()
		var group nsRect
		var area platform.TitleBarArea
		var closeHit bool
		var hitDesc string
		var firstMiss string
		start := time.Now()
		deadline := start.Add(2 * time.Second)
		attempts := 0
		for {
			attempts++
			onMain(t, func() {
				group, area = currentTitleBarButtons(w), w.TitleBarArea()
				closeButton := send(w.nsWindow, "standardWindowButton:", uint64(0))
				closeFrame := msgRect(closeButton, sel("frame"))
				center := nsPoint{X: closeFrame.Origin.X + closeFrame.Size.W/2, Y: closeFrame.Origin.Y + closeFrame.Size.H/2}
				root := send(w.view, "superview")
				point := msgConvPoint(send(closeButton, "superview"), sel("convertPoint:toView:"), center, send(root, "superview"))
				hit := send(root, "hitTest:", point)
				closeHit = hit == closeButton
				if !closeHit {
					hitCls := "<nil>"
					if hit != 0 {
						hitCls = goString(send(hit, "className"))
					}
					var chain []string
					for v := closeButton; v != 0; v = send(v, "superview") {
						vf := msgRect(v, sel("frame"))
						chain = append(chain, fmt.Sprintf("%s(%.0f,%.0f %.0fx%.0f hidden=%v)",
							goString(send(v, "className")), vf.Origin.X, vf.Origin.Y, vf.Size.W, vf.Size.H, sendBool(v, "isHidden")))
						if v == root {
							break
						}
					}
					hitDesc = fmt.Sprintf("hit=%s point=(%.1f,%.1f) chain=[%s]", hitCls, point.X, point.Y, strings.Join(chain, " -> "))
					if firstMiss == "" {
						firstMiss = hitDesc
					}
				}
			})
			if approx(float32(group.Origin.X), placedX) &&
				approx(float32(group.Origin.Y), float32(placedY)) &&
				area.LeftInset == 0 && area.RightInset == 0 &&
				closeHit {
				if firstMiss != "" {
					t.Logf("%s: close hit test settled after %d attempts (%v); first miss: %s", label, attempts, time.Since(start), firstMiss)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: area %+v and native group %+v, close hit test=%v (%s)", label, area, group, closeHit, hitDesc)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	checkPlaced("AppKit controls at the placed and clamped rect")
	onMain(t, func() { send(w.nsWindow, "setContentSize:", nsSize{W: 610, H: 380}) })
	checkPlaced("placement after resize")
	onMain(t, func() { w.SetAppearance(platform.WindowAppearanceLight) })
	checkPlaced("placement in Aqua")
	onMain(t, func() { w.SetAppearance(platform.WindowAppearanceDark) })
	checkPlaced("placement in Dark Aqua")

	enterFullScreen(t, w)
	var area platform.TitleBarArea
	onMain(t, func() {
		area = w.TitleBarArea()
		w.Minimize()
		w.ToggleMaximize()
	})
	if area != (platform.TitleBarArea{}) {
		t.Errorf("full-screen area %+v, want zero", area)
	}
	if state := stateOf(t, w); !state.fullScreen || state.miniaturized || state.transition {
		t.Errorf("window operation changed full-screen state: %+v", state)
	}
	leaveFullScreen(t, w)
	checkPlaced("placement after leaving full screen")
	var changes int
	rec.get(func() { changes = rec.titleBarChanges })
	if changes < 2 {
		t.Errorf("got %d title bar changes, want at least two across full-screen transitions", changes)
	}

	var restored nsRect
	var natural platform.Rect
	onMain(t, func() {
		left, right := w.NativeControlBounds()
		natural = left
		if natural.Empty() {
			natural = right
		}
		w.PlaceControls(platform.Rect{}, platform.Rect{})
		restored = currentTitleBarButtons(w)
	})
	if !approx(float32(restored.Origin.X), natural.X) || !approx(float32(restored.Origin.Y), natural.Y) {
		t.Errorf("restored group %+v, want natural group %+v", restored, natural)
	}
}

func TestGUIOverlayTitleBarPointer(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{
		Title: "ambi overlay input", Width: 480, Height: 300, Resizable: true,
		TitleBar: platform.TitleBarOverlay, TitleBarHeight: platform.TitleBarHeightTall,
	}, rec)
	var originalRetained, released bool
	onMain(t, func() {
		down := mouseEvent(w, evLeftDown, 240, 12, 0, 1)
		postToWindow(w, down)
		postToWindow(w, mouseEvent(w, evLeftDragged, 252, 14, 0, 0))
		originalRetained = w.titleBar.mouseDown == down
		postToWindow(w, mouseEvent(w, evLeftUp, 252, 14, 0, 1))
		released = w.titleBar.mouseDown == 0
		postToWindow(w, mouseEvent(w, evLeftDown, 240, 12, 0, 2))
		postToWindow(w, mouseEvent(w, evLeftUp, 240, 12, 0, 2))
	})
	if !originalRetained || !released {
		t.Errorf("press event retained=%v released=%v", originalRetained, released)
	}
	rec.get(func() {
		downs := []int{}
		for _, event := range rec.pointers {
			if event.Phase == platform.PointerDown {
				downs = append(downs, event.Clicks)
			}
		}
		if len(downs) != 2 || downs[0] != 1 || downs[1] != 2 {
			t.Errorf("content presses in overlay title bar: %v", downs)
		}
	})
}

func TestGUIWindowMinimizeAndZoom(t *testing.T) {
	requireVisibleGUI(t)
	w := openWindow(t, platform.WindowOptions{
		Title: "ambi minimize and zoom", Width: 460, Height: 320, Resizable: true, Hidden: true,
	}, &recorder{})
	var hidden, zoomed, minimized bool
	onMain(t, func() {
		w.ToggleMaximize()
		w.Minimize()
		hidden = !sendBool(w.nsWindow, "isVisible")
		zoomed = w.Maximized()
		minimized = sendBool(w.nsWindow, "isMiniaturized")
		w.Activate()
	})
	if !hidden || zoomed || minimized {
		t.Errorf("hidden window state changed: hidden=%v zoomed=%v minimized=%v", hidden, zoomed, minimized)
	}
	checkZoom := func(want bool) {
		t.Helper()
		var fullscreen bool
		waitFor(t, "zoom state", 2*time.Second, func() bool {
			onMain(t, func() { zoomed, fullscreen = w.Maximized(), w.inFullScreen() })
			return zoomed == want
		})
		if fullscreen {
			t.Error("zoom entered full screen")
		}
	}
	onMain(t, w.ToggleMaximize)
	checkZoom(true)
	onMain(t, w.ToggleMaximize)
	checkZoom(false)
	onMain(t, w.Minimize)
	waitState(t, w, "miniaturized", 2*time.Second, func(s windowState) bool { return s.miniaturized })
	onMain(t, func() { w.Minimize(); w.ToggleMaximize() })
	if !stateOf(t, w).miniaturized {
		t.Error("window operation restored a miniaturized window")
	}
	onMain(t, w.Activate)
	waitState(t, w, "restored", 2*time.Second, func(s windowState) bool { return !s.miniaturized })

	fixed := openWindow(t, platform.WindowOptions{Title: "ambi fixed", Width: 300, Height: 240}, &recorder{})
	var before, after nsRect
	onMain(t, func() {
		before = msgRect(fixed.nsWindow, sel("frame"))
		fixed.ToggleMaximize()
		after = msgRect(fixed.nsWindow, sel("frame"))
	})
	if after != before {
		t.Errorf("fixed-size window changed frame from %+v to %+v", before, after)
	}
}
