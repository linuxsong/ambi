//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

type pointerCancelSpy struct {
	platform.Handler
	pointers []platform.PointerEvent
}

func (s *pointerCancelSpy) Pointer(e platform.PointerEvent) {
	s.pointers = append(s.pointers, e)
}

func (s *pointerCancelSpy) VisibilityChanged(bool) {}

func TestDarwinOtherButtonMapping(t *testing.T) {
	cases := []struct {
		num  int64
		want platform.PointerButton
		ok   bool
	}{
		{0, platform.PointerButtonNone, false},
		{1, platform.PointerButtonNone, false},
		{2, platform.PointerButtonMiddle, true},
		{3, platform.PointerButtonBack, true},
		{4, platform.PointerButtonForward, true},
		{5, platform.PointerButtonNone, false},
		{-1, platform.PointerButtonNone, false},
	}
	for _, tc := range cases {
		got, ok := darwinOtherButton(tc.num)
		if ok != tc.ok || got != tc.want {
			t.Errorf("darwinOtherButton(%d) = (%v, %v), want (%v, %v)", tc.num, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDarwinPointerLifecycleResetAndCancel(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		spy := &pointerCancelSpy{}
		bar := &overlayTitleBar{area: platform.TitleBarArea{Height: 32}}
		w := &window{
			ready:    true,
			h:        spy,
			titleBar: bar,
			buttons:  platform.PointerButtonsPrimary | platform.PointerButtonsBack,
			ime:      imeState{mouse: true},
		}

		// cancelPointerStream resets state before invoking handler with a single whole-stream PointerCancel.
		w.cancelPointerStream()
		if w.buttons != 0 || w.ime.mouse || bar.mouseDown != 0 {
			mainFatalf("cancelPointerStream left buttons=%#x ime=%v mouseDown=%d", w.buttons, w.ime.mouse, bar.mouseDown)
		}
		if len(spy.pointers) != 1 || spy.pointers[0].Phase != platform.PointerCancel ||
			spy.pointers[0].Button != platform.PointerButtonNone || spy.pointers[0].Buttons != 0 || !spy.pointers[0].Primary {
			mainFatalf("cancelPointerStream events = %+v", spy.pointers)
		}
		// Calling again with no held buttons emits no duplicate cancel.
		w.cancelPointerStream()
		if len(spy.pointers) != 1 {
			mainFatalf("duplicate cancelPointerStream emitted %+v", spy.pointers)
		}

		// SetModalBlocked(true) resets pointer state.
		w.buttons = platform.PointerButtonsSecondary
		w.ime.mouse = true
		w.SetModalBlocked(true)
		if w.buttons != 0 || w.ime.mouse {
			mainFatalf("SetModalBlocked(true) left buttons=%#x ime=%v", w.buttons, w.ime.mouse)
		}
		w.SetModalBlocked(false)

		// finishHide resets pointer state.
		w.buttons = platform.PointerButtonsPrimary
		w.ime.mouse = true
		w.finishHide()
		if w.buttons != 0 || w.ime.mouse {
			mainFatalf("finishHide left buttons=%#x ime=%v", w.buttons, w.ime.mouse)
		}
		w.hidden = false

		// Hidden window resets state without emitting PointerCancel.
		w.hidden = true
		w.buttons = platform.PointerButtonsPrimary
		w.ime.mouse = true
		w.cancelPointerStream()
		if w.buttons != 0 || w.ime.mouse || len(spy.pointers) != 1 {
			mainFatalf("hidden cancelPointerStream left buttons=%#x ime=%v ptrs=%+v", w.buttons, w.ime.mouse, spy.pointers)
		}
		w.hidden = false

		// BeginMove clears only PointerButtonsPrimary while preserving other held buttons.
		var ev objc.ID
		withPool(func() {
			ev = send(send(class("NSObject"), "alloc"), "init")
		})
		bar.mouseDown = ev
		w.buttons = platform.PointerButtonsPrimary | platform.PointerButtonsSecondary
		w.BeginMove()
		if w.buttons != platform.PointerButtonsSecondary || bar.mouseDown != 0 {
			mainFatalf("BeginMove left buttons=%#x mouseDown=%d, want Secondary / 0", w.buttons, bar.mouseDown)
		}
	})
}
