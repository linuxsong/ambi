package inputinject

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
)

func TestMapping(t *testing.T) {
	for _, tc := range []struct {
		name          string
		r             Rect
		inFrame       bool
		width, height float64
		want          mapping
		x, y          float32
		sx, sy        float64
	}{
		{
			name: "client area at scale 1",
			r:    Rect{100, 50, 800, 600}, width: 800, height: 600,
			want: mapping{Rect{100, 50, 800, 600}, 1},
			x:    10.7, y: 20.2, sx: 111, sy: 70,
		},
		{
			name: "client area at scale 2",
			r:    Rect{-1600, 0, 1600, 1200}, width: 800, height: 600,
			want: mapping{Rect{-1600, 0, 1600, 1200}, 2},
			x:    0.75, y: 599.9, sx: -1599, sy: 1199, // 1199.8 rounds to the last row
		},
		{
			name: "client at 125 percent on a screen above and left",
			r:    Rect{-1250, -800, 1000, 750}, width: 800, height: 600,
			want: mapping{Rect{-1250, -800, 1000, 750}, 1.25},
			x:    10, y: 599.9, sx: -1238, sy: -51,
		},
		{
			name: "client at 150 percent with rounded height",
			r:    Rect{0, 0, 1200, 902}, width: 800, height: 601,
			want: mapping{Rect{0, 0, 1200, 902}, 1.5},
			x:    11, y: 550, sx: 17, sy: 825,
		},
		{
			name: "frame with a title bar",
			r:    Rect{40, 30, 800, 628}, inFrame: true, width: 800, height: 600,
			want: mapping{Rect{40, 58, 800, 600}, 1},
			x:    0, y: 0, sx: 40, sy: 58,
		},
		{
			name: "frame with a title bar at scale 1.5",
			r:    Rect{0, 0, 600, 480}, inFrame: true, width: 400, height: 300,
			want: mapping{Rect{0, 30, 600, 450}, 1.5},
			x:    10, y: 10, sx: 15, sy: 45,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := newMapping(tc.r, tc.inFrame, tc.width, tc.height)
			if err != nil {
				t.Fatal(err)
			}
			if m != tc.want {
				t.Fatalf("mapping = %+v, want %+v", m, tc.want)
			}
			if sx, sy := m.screen(tc.x, tc.y); sx != tc.sx || sy != tc.sy {
				t.Fatalf("screen(%g, %g) = %g, %g, want %g, %g", tc.x, tc.y, sx, sy, tc.sx, tc.sy)
			}
		})
	}
}

func TestMappingErrors(t *testing.T) {
	for _, tc := range []struct {
		name          string
		r             Rect
		inFrame       bool
		width, height float64
	}{
		{"zero logical size", Rect{0, 0, 800, 600}, false, 0, 600},
		{"empty window", Rect{0, 0, 0, 600}, false, 800, 600},
		{"stale height", Rect{0, 0, 1200, 750}, false, 800, 600},
		{"stale width", Rect{0, 0, 1198, 900}, false, 800, 600},
		{"content taller than the frame", Rect{0, 0, 800, 500}, true, 800, 600},
		{"NaN width", Rect{0, 0, math.NaN(), 600}, false, 800, 600},
		{"Inf origin", Rect{math.Inf(1), 0, 800, 600}, false, 800, 600},
		{"huge finite overflow NaN", Rect{0, 0, 1e200, 1e200}, false, 1e200, 1e200},
		{"infinite scale", Rect{0, 0, 1e308, 1e308}, true, 1e-308, 1},
		{"infinite scaleY", Rect{0, 0, 1, 1e308}, false, 1, 1e-308},
		{"infinite frame content height", Rect{0, 0, 1e308, 1e308}, true, 1, 1e308},
		{"infinite frame origin after shift", Rect{0, 1e308, 100, 1e308}, true, 100, 1},
		{"infinite aspect tolerance", Rect{0, 0, 1e308, 1e308}, false, 1e308, 1e308},
	} {
		if _, err := newMapping(tc.r, tc.inFrame, tc.width, tc.height); err == nil {
			t.Errorf("%s: no error", tc.name)
		}
	}
}

func TestKeys(t *testing.T) {
	for _, tc := range []struct {
		r    rune
		want Key
		name string
	}{
		{'a', 'a', "a"}, {'Q', 'q', "q"}, {'7', '7', "7"}, {' ', 0, "Key(0)"}, {'é', 0, "Key(0)"},
	} {
		if k := Char(tc.r); k != tc.want || k.String() != tc.name {
			t.Errorf("Char(%q) = %v (%d), want %s", tc.r, k, k, tc.name)
		}
	}
	if KeyTab.String() != "Tab" || KeyF10.String() != "F10" || keyNamed.String() != "Key(16)" {
		t.Errorf("names: %v %v %v", KeyTab, KeyF10, keyNamed)
	}
	for k := KeyTab; k < keyNamed; k++ {
		if Char(rune(k)) == k {
			t.Errorf("named key %v collides with a character key", k)
		}
	}
}

func TestDriverNeedsLocate(t *testing.T) {
	d := &Driver{b: nopBackend{}}
	if err := d.Click(1, 1, ButtonLeft); err == nil {
		t.Fatal("pointer input before Locate succeeded")
	}
	if err := d.Locate(400, 300); err != nil {
		t.Fatal(err)
	}
	if err := d.Drag(0, 0, 10, 10, 2, 0); err != nil {
		t.Fatal(err)
	}
	if len(d.held) != 0 {
		t.Fatalf("buttons still held after Drag: %v", d.held)
	}
}

type geometryBackend struct {
	nopBackend
	rect Rect
	err  error
}

func (b *geometryBackend) content() (Rect, bool, error) { return b.rect, false, b.err }

func TestFailedLocateDiscardsMapping(t *testing.T) {
	b := &geometryBackend{}
	d := &Driver{b: b}
	for _, failure := range []error{nil, ErrNoWindow} {
		b.rect, b.err = Rect{0, 0, 1200, 900}, nil
		if err := d.Locate(800, 600); err != nil {
			t.Fatal(err)
		}
		b.rect.Height, b.err = 750, failure
		if err := d.Locate(800, 600); err == nil || failure != nil && !errors.Is(err, failure) {
			t.Fatalf("Locate with content error %v: %v", failure, err)
		}
		if d.Content() != (Rect{}) || d.Scale() != 0 || d.Click(10, 550, ButtonLeft) == nil {
			t.Fatal("failed Locate left the old mapping usable")
		}
	}
}

func TestOpenMissingWindow(t *testing.T) {
	_, err := Open(-1, "no such window", 0)
	if !errors.Is(err, ErrNoWindow) && !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("Open of a missing window: %v", err)
	}
}

// failingBackend fails every move after the first okMoves and records the
// button events it receives.
type failingBackend struct {
	nopBackend
	okMoves int
	failUps int
	buttons []string
	closed  bool
}

var errMove = errors.New("move failed")
var errButtonUp = errors.New("release failed")

func (b *failingBackend) move(float64, float64, []Button, bool) error {
	if b.okMoves == 0 {
		return errMove
	}
	b.okMoves--
	return nil
}

func (b *failingBackend) button(x, y float64, btn Button, down bool) error {
	b.buttons = append(b.buttons, fmt.Sprintf("%v %v at %g,%g", btn, down, x, y))
	if !down && b.failUps > 0 {
		b.failUps--
		return errButtonUp
	}
	return nil
}

func (b *failingBackend) close() { b.closed = true }

func TestHeldButtonsReleasedOnErrors(t *testing.T) {
	open := func(okMoves int) (*Driver, *failingBackend) {
		b := &failingBackend{okMoves: okMoves}
		d := &Driver{b: b}
		if err := d.Locate(800, 600); err != nil {
			t.Fatal(err)
		}
		return d, b
	}
	check := func(name string, d *Driver, b *failingBackend, want ...string) {
		t.Helper()
		if len(d.held) != 0 {
			t.Errorf("%s: buttons still held: %v", name, d.held)
		}
		if !slices.Equal(b.buttons, want) {
			t.Errorf("%s: button events %q, want %q", name, b.buttons, want)
		}
	}

	// Moves to (10, 10), the press and the first step (20, 20) succeed.
	d, b := open(3)
	if err := d.Drag(10, 10, 50, 50, 4, 0); !errors.Is(err, errMove) {
		t.Fatalf("Drag with a failing move: %v", err)
	}
	check("Drag", d, b, "0 true at 10,10", "0 false at 20,20")

	d, b = open(1)
	if err := d.Press(10, 10, ButtonLeft); err != nil {
		t.Fatal(err)
	}
	if err := d.Release(30, 30, ButtonLeft); !errors.Is(err, errMove) {
		t.Fatalf("Release with a failing move: %v", err)
	}
	check("Release", d, b, "0 true at 10,10", "0 false at 10,10")

	d, b = open(2)
	if err := d.Press(10, 10, ButtonLeft); err != nil {
		t.Fatal(err)
	}
	if err := d.Press(15, 15, ButtonRight); err != nil {
		t.Fatal(err)
	}
	d.Close()
	check("Close", d, b, "0 true at 10,10", "1 true at 15,15", "1 false at 15,15", "0 false at 15,15")
	if !b.closed {
		t.Error("Close did not close the backend")
	}
}

type nopBackend struct{}

func (nopBackend) content() (Rect, bool, error)                { return Rect{0, 0, 800, 600}, false, nil }
func (nopBackend) activate() error                             { return nil }
func (nopBackend) move(float64, float64, []Button, bool) error { return nil }
func (nopBackend) button(float64, float64, Button, bool) error { return nil }
func (nopBackend) wheel(float64, float64, int, int) error      { return nil }
func (nopBackend) scroll(float64, float64, float64, float64, Phase) error {
	return nil
}
func (nopBackend) key(Key, Mods, bool) error { return nil }
func (nopBackend) text(rune) error           { return nil }
func (nopBackend) close()                    {}

func TestChordRollback(t *testing.T) {
	const all = ModShift | ModControl | ModAlt
	injectErr, cleanupErr := errors.New("injection failed"), errors.New("release failed")
	for _, tc := range []struct {
		name           string
		held           Mods
		down           bool
		accepted       int
		failRelease    Mods
		batch, cleanup []Mods
		wantHeld       Mods
	}{
		{"first press", 0, true, 0, 0, []Mods{ModShift, ModControl, ModAlt, 0}, nil, 0},
		{"modifier", ModShift, true, 1, 0, []Mods{ModControl, ModAlt, 0}, []Mods{ModControl}, ModShift},
		{"main press", ModShift, true, 2, 0, []Mods{ModControl, ModAlt, 0}, []Mods{ModAlt, ModControl}, ModShift},
		{"rollback failure", 0, true, 3, ModControl, []Mods{ModShift, ModControl, ModAlt, 0}, []Mods{ModAlt, ModControl, ModShift}, ModControl},
		{"main release", all, false, 0, 0, []Mods{0, ModAlt, ModControl, ModShift}, []Mods{0, ModAlt, ModControl, ModShift}, 0},
		{"partial release", all, false, 2, ModControl, []Mods{0, ModAlt, ModControl, ModShift}, []Mods{ModControl, ModShift}, ModControl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := tc.held
			first := true
			var cleanup []Mods
			send := func(keys []Mods, down bool) (int, error) {
				if first {
					first = false
					if down != tc.down || !slices.Equal(keys, tc.batch) {
						t.Fatalf("sent %v down=%t, want %v down=%t", keys, down, tc.batch, tc.down)
					}
					return tc.accepted, injectErr
				}
				if down || len(keys) != 1 {
					t.Fatalf("cleanup sent %v down=%t", keys, down)
				}
				cleanup = append(cleanup, keys[0])
				if tc.failRelease != 0 && keys[0] == tc.failRelease {
					return 0, cleanupErr
				}
				return 1, nil
			}
			err := chord(&held, all, tc.down, send)
			if !errors.Is(err, injectErr) || errors.Is(err, cleanupErr) != (tc.failRelease != 0) {
				t.Errorf("error = %v", err)
			}
			if !slices.Equal(cleanup, tc.cleanup) || held != tc.wantHeld {
				t.Errorf("released %v, held %v; want %v, %v", cleanup, held, tc.cleanup, tc.wantHeld)
			}
			if tc.failRelease != 0 {
				releaseModifiers(&held, func(keys []Mods, down bool) (int, error) {
					if down || !slices.Equal(keys, []Mods{tc.failRelease}) {
						t.Fatalf("unexpected retry %v down=%t", keys, down)
					}
					return 1, nil
				})
				if held != 0 {
					t.Fatalf("still held after retry: %v", held)
				}
			}
		})
	}
}

func TestButtonReleaseRetryAndClose(t *testing.T) {
	for _, failures := range []int{1, 2, 4} {
		b := &failingBackend{okMoves: 3, failUps: failures}
		d := &Driver{b: b}
		if err := d.Locate(800, 600); err != nil {
			t.Fatal(err)
		}
		if err := d.Press(1, 2, ButtonRight); err != nil {
			t.Fatal(err)
		}
		if err := d.Click(3, 4, ButtonLeft); !errors.Is(err, errButtonUp) {
			t.Fatalf("click error = %v", err)
		}
		if slices.Contains(d.held, ButtonLeft) != (failures > 1) {
			t.Fatalf("after %d failures held = %v", failures, d.held)
		}
		d.Close()
		want := []string{"1 true at 1,2", "0 true at 3,4"}
		for range min(failures+1, 4) {
			want = append(want, "0 false at 3,4")
		}
		want = append(want, "1 false at 3,4")
		if !b.closed || len(d.held) != 0 || !slices.Equal(b.buttons, want) {
			t.Fatalf("after %d failures: closed %t, held %v, events %q", failures, b.closed, d.held, b.buttons)
		}
	}
}

type trackingMoveBackend struct {
	nopBackend
	moves int
}

func (b *trackingMoveBackend) move(float64, float64, []Button, bool) error {
	b.moves++
	return nil
}

func TestDriverRejectsInvalidButtonAndPhaseBeforeMove(t *testing.T) {
	b := &trackingMoveBackend{}
	d := &Driver{b: b}
	if err := d.Locate(800, 600); err != nil {
		t.Fatal(err)
	}
	if err := d.Press(10, 20, ButtonMiddle+1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Press invalid button err = %v, want ErrUnsupported", err)
	}
	if err := d.Release(10, 20, ButtonMiddle+1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Release invalid button err = %v, want ErrUnsupported", err)
	}
	if err := d.Scroll(10, 20, 0, 1, PhaseMomentumEnd+1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Scroll invalid phase err = %v, want ErrUnsupported", err)
	}
	if b.moves != 0 {
		t.Fatalf("invalid input moved pointer %d times", b.moves)
	}
}
