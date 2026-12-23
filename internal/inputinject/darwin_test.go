//go:build darwin && !ios && (amd64 || arm64)

package inputinject

import (
	"errors"
	"testing"
	"time"
)

func TestMacClickState(t *testing.T) {
	const interval = 250 * time.Millisecond
	var clicks macClicks
	now := time.Unix(1, 0)
	for i, tc := range []struct {
		gap    time.Duration
		at     cgPoint
		button Button
		want   int64
	}{
		{0, cgPoint{-10, 30}, ButtonLeft, 1},
		{interval, cgPoint{-6, 26}, ButtonLeft, 2},
		{time.Millisecond, cgPoint{-6, 26}, ButtonLeft, 3},
		{interval + 1, cgPoint{-6, 26}, ButtonLeft, 1},
		{time.Millisecond, cgPoint{-6, 31}, ButtonLeft, 1},
		{time.Millisecond, cgPoint{-6, 31}, ButtonRight, 1},
		{time.Millisecond, cgPoint{-6, 31}, ButtonRight, 2},
	} {
		now = now.Add(tc.gap)
		for _, down := range []bool{true, false} {
			if got := clicks.state(tc.at, tc.button, down, now, interval); got != tc.want {
				t.Errorf("click %d down=%v: state %d, want %d", i, down, got, tc.want)
			}
		}
	}
}

func TestMacScrollPixels(t *testing.T) {
	var w macWindow
	for _, phases := range [][3]Phase{{PhaseBegin, PhaseChange, PhaseEnd}, {PhaseMomentumBegin, PhaseMomentum, PhaseMomentumEnd}} {
		w.scrollPixels(0.4, -0.4, PhaseNone)
		w.scrollPixels(0, 0, phases[0])
		var sx, sy int32
		for i := 1; i <= 4; i++ {
			x, y := w.scrollPixels(0.4, -0.4, phases[1])
			sx, sy = sx+x, sy+y
			if sx != int32((i*4+5)/10) || sy != -sx {
				t.Fatalf("phase %d after %d updates: %d,%d", phases[1], i, sx, sy)
			}
		}
		if x, y := w.scrollPixels(0, 0, phases[2]); x != 0 || y != 0 || w.scrollRemainder != (cgPoint{}) {
			t.Fatalf("end: %d,%d remainder %+v", x, y, w.scrollRemainder)
		}
	}
	w.scrollPixels(0.5, -0.5, PhaseBegin)
	if x, y := w.scrollPixels(0, 0, PhaseEnd); x != 0 || y != 0 {
		t.Fatalf("zero delta moved %d,%d", x, y)
	}
}

func TestMacRejectsInvalidButtonAndPhase(t *testing.T) {
	prev := mac.setWindowLoc
	mac.setWindowLoc = func(uintptr, cgPoint) {}
	t.Cleanup(func() { mac.setWindowLoc = prev })

	w := macWindow{id: 1, scrollRemainder: cgPoint{0.25, -0.25}}
	if err := w.scroll(10, 20, 1, 2, PhaseMomentumEnd+1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("scroll invalid phase err = %v, want ErrUnsupported", err)
	}
	if w.scrollRemainder != (cgPoint{0.25, -0.25}) {
		t.Fatalf("invalid scroll corrupted remainder: %+v", w.scrollRemainder)
	}
	if err := w.button(10, 20, ButtonMiddle+1, true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("button invalid err = %v, want ErrUnsupported", err)
	}
	if err := w.move(10, 20, []Button{ButtonMiddle + 1}, false); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("move invalid held button err = %v, want ErrUnsupported", err)
	}
}
