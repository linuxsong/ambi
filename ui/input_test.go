package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestModalLightDismissAndEscapeStayInScope(t *testing.T) {
	var outer, inner Ref
	dialog, popup := true, true
	background, activations := 0, 0
	v := newView(func(*Cx) Element {
		root := Div().Child(Button("outside", "Outside").Ref(&outer),
			Popover("back").Label("Background").Trigger(&outer).
				Content(Text("Background")).OnDismiss(func(*Cx) { background++ }))
		if dialog {
			body := Column(Button("trigger", "More").Ref(&inner))
			if popup {
				body.Child(Popover("front").Label("Foreground").Trigger(&inner).FocusOnOpen(true).
					Content(Button("run", "Run").OnClick(func(*Cx) { activations++ })).
					OnDismiss(func(*Cx) { popup = false }))
			}
			root.Child(Dialog("dialog").Content(body).Cancel("Close", func(*Cx) { dialog = false }))
		}
		return root
	})
	h := headless(t, v)
	const id = "dialog/body/front/run"
	h.Focus(id)
	h.do(func() {
		n := h.w.presented.byID.get(id)
		if n == nil || h.w.pressDismissesLayer(n, elementCenter(t, h.w, id)) {
			t.Error("press inside the active popover would dismiss a layer")
		}
	})
	must(t, h.Press("enter"))
	must(t, h.Press("space"))
	must(t, h.Click(id))
	h.do(func() { (*platformHandler)(h.w).AXAction(id, "press") })
	if activations != 4 || !popup || background != 0 {
		t.Fatalf("inside: activations=%d popup=%v background=%d", activations, popup, background)
	}
	must(t, h.Press("escape"))
	if popup || !dialog || background != 0 {
		t.Fatalf("first Escape: popup=%v dialog=%v background=%d", popup, dialog, background)
	}
	update(h, v, func() { popup = true })
	h.ClickAt(2, 2)
	if popup || !dialog || background != 0 {
		t.Fatalf("outside: popup=%v dialog=%v background=%d", popup, dialog, background)
	}
	must(t, h.Press("escape"))
	if dialog || background != 0 {
		t.Fatalf("second Escape: dialog=%v background=%d", dialog, background)
	}
	must(t, h.Click("outside"))
	if background != 1 {
		t.Fatalf("after modal close: background=%d", background)
	}
	noErrors(t, h)
}

func TestCaptureLeftReleaseWhileWebViewOwnsRight(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	clicks := 0
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Row().Child(
			Div().ID("button").Size(80).OnClick(func(*Cx) { clicks++ }),
			WebView("web").Width(100).Height(80),
		)
	}), HeadlessOptions{Width: 240, Height: 100, compositedHost: cw})
	defer h.Close()

	h.PressAt(20, 20)
	h.do(func() {
		w := h.w
		right := platform.PointerEvent{Phase: platform.PointerDown, X: 120, Y: 20, Button: platform.PointerButtonSecondary}
		w.pointer(right)
		if cap := h.w.activeCaptureID(); cap != "button" || h.w.activeHostCaptureID() != "web" {
			t.Errorf("captures = %q, %q", cap, h.w.activeHostCaptureID())
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 20, Y: 20, Button: platform.PointerButtonPrimary})
		if cap := h.w.activeCaptureID(); cap != "" || h.w.activeHostCaptureID() != "web" || clicks != 1 || len(cw.pointers) != 1 {
			t.Errorf("left up: captures %q, %q, clicks %d, host %v", cap, h.w.activeHostCaptureID(), clicks, cw.pointers)
		}
		right.Phase = platform.PointerUp
		w.pointer(right)
		if cap := h.w.activeHostCaptureID(); cap != "" || len(cw.pointers) != 2 || cw.pointers[1].ev.Button != platform.PointerButtonSecondary || cw.pointers[1].ev.Phase != platform.PointerUp {
			t.Errorf("right up: host capture %q, host %v", cap, cw.pointers)
		}
	})
	noErrors(t, h)
}

func TestDismissOpeningWindowModalCancelsPress(t *testing.T) {
	var modal *Window
	var clicks, starts int
	h := headless(t, newView(func(*Cx) Element {
		root := Div().Child(Div().ID("target").Size(80).
			OnClick(func(*Cx) { clicks++ }).
			OnDrag(func(_ *Cx, e DragEvent) {
				if e.Phase == DragStart {
					starts++
				}
			}))
		if modal == nil {
			root.Child(Anchored(Div().Size(40)).Position(160, 20).OnDismiss(func(cx *Cx) {
				modal = cx.App().OpenWindow(WindowOptions{Parent: cx.Window(), Modal: WindowModalityWindow}, emptyView())
			}))
		}
		return root
	}))
	h.PressAt(20, 20)
	if modal == nil || !h.Blocked() {
		t.Fatal("dismissal did not block the parent")
	}
	h.do(func() {
		if cap := h.w.activeCaptureID(); cap != "" || starts != 0 {
			t.Errorf("blocked press: capture %q, drag starts %d", cap, starts)
		}
		modal.Close()
	})
	h.ReleaseAt(20, 20)
	if clicks != 0 {
		t.Fatal("release after the dialog closed activated the target")
	}
	noErrors(t, h)
}

func TestPreeditCaretFollowsSanitizedPrefix(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return TextField("field", "") }))
	h.Focus("field")
	const raw = "a\r\n\x00你bcd"
	h.do(func() {
		for _, tc := range []struct{ offset, want int }{
			{-1, 0}, {1, 1}, {2, 2}, {3, 2}, {4, 2}, {5, 2}, {7, 5}, {8, 6}, {100, 8},
		} {
			h.w.preeditInput(raw, tc.offset)
			if h.w.preedit != "a 你bcd" || h.w.preeditCaret != tc.want {
				t.Errorf("raw byte %d: preedit %q, caret %d, want %d", tc.offset, h.w.preedit, h.w.preeditCaret, tc.want)
			}
		}
	})
	noErrors(t, h)
}

func TestWebViewRoundedContentHit(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Child(WebView("web").Absolute().Left(20).Top(30).
			Width(120).Height(100).Border(4, RGB(0x112233)).Radius(32))
	}), HeadlessOptions{Width: 200, Height: 160, compositedHost: cw})
	defer h.Close()
	check := func(x, y float32, want bool) {
		t.Helper()
		h.ClickAt(x, y)
		h.do(func() {
			h.w.scrollEvent(platform.ScrollEvent{X: x, Y: y, DY: 10})
			if (len(cw.pointers) > 0) != want || (len(cw.scrolls) > 0) != want {
				t.Errorf("(%g, %g): host pointers %v, scrolls %v, want hit %v", x, y, cw.pointers, cw.scrolls, want)
			}
			cw.resetForwarded()
		})
	}
	check(25, 35, false)
	check(135, 125, false)
	check(53, 35, true)
	noErrors(t, h)
}
