package e2e

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/inputinject"
)

// TestInjectPointer checks that injected pointer input reaches the input
// probe where it was aimed (D1170): a click presses the cell under it and
// focuses the text field, wheel notches and, on macOS, a touchpad gesture
// scroll the list, and the application sees the wheel within a logical
// pixel of the target. The hover subtest moves the pointer, which on macOS
// moves the real cursor, so there it needs AMBI_INJECT_CURSOR=1.
func TestInjectPointer(t *testing.T) {
	a := start(t, "internal/cmd/inputprobe")
	a.hello(t)
	d := a.injector(t)
	// SendInput and XTEST inject at screen coordinates, so whatever window
	// sits on top there takes the input (a File Explorer window an earlier
	// package's test left open, for one). macOS posts to the process and
	// stays unactivated: this test is what covers delivery without
	// activation there (D1170).
	if runtime.GOOS != "darwin" {
		mustInject(t, d.Activate())
	}
	t.Logf("content %+v scale %v", d.Content(), d.Scale())
	tree := a.observe(t).Tree
	node := func(t *testing.T, id string) (float32, float32) {
		t.Helper()
		n := tree.Find(id)
		if n == nil {
			t.Fatalf("no element %s", id)
		}
		return center(n)
	}
	label := func(t *testing.T, id string) string {
		t.Helper()
		n := a.observe(t).Tree.Find(id)
		if n == nil {
			t.Fatalf("no element %s", id)
		}
		return n.Label
	}
	near := func(t *testing.T, what, got string, x, y float32) {
		t.Helper()
		_, at, _ := strings.Cut(got, " at ")
		var gx, gy float32
		if _, err := fmt.Sscanf(at, "%f,%f", &gx, &gy); err != nil {
			t.Fatalf("%s: cannot read the position in %q", what, got)
		}
		if math.Abs(float64(gx-x)) > 1 || math.Abs(float64(gy-y)) > 1 {
			t.Errorf("%s at %.1f,%.1f arrived at %.1f,%.1f", what, x, y, gx, gy)
		}
	}
	settle := func() { time.Sleep(250 * time.Millisecond) }

	t.Run("click", func(t *testing.T) {
		for i, id := range []string{"c0-0", "c1-2", "c2-4", "c3-5"} {
			x, y := node(t, "probe/pad/"+id)
			mustInject(t, d.Click(x, y, inputinject.ButtonLeft))
			settle()
			if got, want := label(t, "probe/clicks"), fmt.Sprintf("clicks %d cell %s", i+1, id); got != want {
				t.Fatalf("click %s at %.1f,%.1f: app has %q, want %q", id, x, y, got, want)
			}
		}
	})

	t.Run("focus", func(t *testing.T) {
		x, y := node(t, "probe/field")
		mustInject(t, d.Click(x, y, inputinject.ButtonLeft))
		settle()
		if focus := a.observe(t).Focus; focus != "probe/field" {
			t.Fatalf("click on the field at %.1f,%.1f: focus %q", x, y, focus)
		}
	})

	x, y := node(t, "probe/list")
	t.Run("wheel", func(t *testing.T) {
		// A scroll container under the pointer takes the notches it can
		// scroll, and handlers further out see only what is left
		// (ui.OnWheel), so the probe reads the position over a pad cell and
		// the scrolling over the list.
		px, py := node(t, "probe/pad/c1-2")
		before := wheels(t, label(t, "probe/wheels"))
		mustInject(t, d.Wheel(px, py, 0, 1))
		settle()
		got := label(t, "probe/wheels")
		if n := wheels(t, got); n != before+1 {
			t.Fatalf("a wheel notch at %.1f,%.1f: app has %q, want %d wheels", px, py, got, before+1)
		}
		near(t, "wheel", got, px, py)
		scroll := label(t, "probe/scroll")
		mustInject(t, d.Wheel(x, y, 0, 3))
		settle()
		if label(t, "probe/scroll") == scroll {
			t.Fatalf("3 wheel notches at %.1f,%.1f did not scroll the list", x, y)
		}
	})

	t.Run("scroll", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("only macOS injects touchpad scrolling")
		}
		before := label(t, "probe/scroll")
		mustInject(t, d.Scroll(x, y, 0, 0, inputinject.PhaseBegin))
		for range 10 {
			mustInject(t, d.Scroll(x, y, 0, 20, inputinject.PhaseChange))
			time.Sleep(16 * time.Millisecond)
		}
		mustInject(t, d.Scroll(x, y, 0, 0, inputinject.PhaseEnd))
		settle()
		// The list takes the gesture's moves, but its WheelStart and
		// WheelEnd always reach the probe's handler (ui.OnWheel).
		got := label(t, "probe/wheels")
		near(t, "scroll", got, x, y)
		if !strings.Contains(got, "precise true") {
			t.Errorf("the gesture arrived as %q, want precise", got)
		}
		if label(t, "probe/scroll") == before {
			t.Fatalf("the gesture did not scroll the list (%s)", got)
		}
	})

	t.Run("hover", func(t *testing.T) {
		needCursor(t)
		for _, id := range []string{"c0-0", "c1-2", "c2-4", "c3-5"} {
			x, y := node(t, "probe/pad/"+id)
			mustInject(t, d.Move(x, y))
			settle()
			near(t, "move", label(t, "probe/moves"), x, y)
		}
	})
}

// wheels reads the count of wheel events from the probe's wheels label.
func wheels(t *testing.T, label string) int {
	t.Helper()
	var n int
	if _, err := fmt.Sscanf(label, "wheels %d", &n); err != nil {
		t.Fatalf("cannot read the wheel count in %q", label)
	}
	return n
}
