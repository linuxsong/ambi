package main

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func TestMotionPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1000, ManualClock: true})
	defer w.Close()
	const pg = "gallery/page/motion/"
	must(t, w.Click("gallery/nav/motion"))
	must(t, w.Click(pg+"run"))
	must(t, w.Scroll("gallery/page", 240))
	must(t, w.Click(pg+"timed"))
	must(t, w.Click(pg+"stagger"))
	if w.Find(pg+"cards/c11") == nil || w.Find(pg+"panel-area/panel") == nil {
		t.Fatal("cards or panel missing")
	}
	if !w.Animating() {
		t.Fatal("not animating")
	}
	w.Advance(5 * time.Second)
	if w.Animating() {
		t.Fatal("still animating after five seconds")
	}
	must(t, w.Click(pg+"stagger"))
	must(t, w.Click(pg+"timed"))
	if w.Find(pg+"cards/c0") != nil || w.Find(pg+"panel-area/panel") != nil {
		t.Fatal("cards or panel left after hiding")
	}
	w.Advance(time.Second)
	if w.Animating() {
		t.Fatal("still animating after the exits")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestMotionSmoothList(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1000, ManualClock: true})
	defer w.Close()
	const demo = "gallery/page/motion/smooth/"
	must(t, w.Click("gallery/nav/motion"))
	must(t, w.Scroll("gallery/page", 2400))
	must(t, w.Click(demo+"middle"))
	w.Advance(40 * time.Millisecond)
	if w.Find(demo+"rows/500") != nil {
		t.Fatal("the list jumped before its smooth request completed")
	}
	w.Advance(time.Second)
	if n := w.Find(demo + "settled"); w.Find(demo+"rows/500") == nil || n == nil || n.Label != "Reached row 500" {
		t.Fatal("row 500 was not revealed and reported as reached")
	}
	w.Run(func(app *ui.App) { app.SetReducedMotionOverride(true) })
	must(t, w.Click(demo+"bottom"))
	if n := w.Find(demo + "settled"); w.Find(demo+"rows/3000") == nil || n == nil || n.Label != "Reached bottom" {
		t.Fatal("the bottom did not appear immediately in reduced motion")
	}
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestMotionOverlayScrollbars(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1000, ManualClock: true})
	defer w.Close()
	const card = "gallery/page/motion/scrollbars/"
	must(t, w.Click("gallery/nav/motion"))
	must(t, w.Scroll("gallery/page", 4000))
	visibleInViewport := func(id string) bool {
		target, viewport := w.Find(card+"viewport/"+id), w.Find(card+"viewport")
		if target == nil || viewport == nil {
			return false
		}
		t, v := target.Bounds, viewport.Bounds
		return t[0] >= v[0] && t[0]+t[2] <= v[0]+v[2] &&
			t[1] >= v[1] && t[1]+t[3] <= v[1]+v[3]
	}
	if w.Find(card+"viewport/nested") == nil || !visibleInViewport("near") || visibleInViewport("far") {
		t.Fatal("nested scroller or initial two-axis geometry missing")
	}
	for _, axis := range []struct{ id, label string }{{"x", "Horizontal"}, {"y", "Vertical"}} {
		for _, mode := range []string{"Hidden", "Visible", "Automatic"} {
			id := card + "scrollbar-" + axis.id
			must(t, w.Click(id))
			if n := w.Find(id); n == nil || n.Label != axis.label+" scrollbar: "+mode {
				t.Fatalf("%s scrollbar did not switch to %s", axis.label, mode)
			}
		}
	}
	must(t, w.Click(card+"flash"))
	must(t, w.Click(card+"show-end"))
	w.Advance(time.Second)
	if !visibleInViewport("far") || visibleInViewport("near") {
		t.Fatal("programmatic reveal did not scroll both axes to the far corner")
	}
	must(t, w.Click(card+"show-start"))
	w.Advance(time.Second)
	if !visibleInViewport("near") || visibleInViewport("far") {
		t.Fatal("programmatic reveal did not return to the near corner")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestMotionAnimatedValues(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1000, ManualClock: true})
	defer w.Close()
	const pg = "gallery/page/motion/values/"
	must(t, w.Click("gallery/nav/motion"))
	label := func(id string) string {
		t.Helper()
		n := w.Find(pg + id)
		if n == nil {
			t.Fatalf("%s missing", id)
		}
		return n.Label
	}
	if w.Animating() || label("status") != "Idle" {
		t.Fatalf("page starts animating or with status %q", label("status"))
	}

	// Each step waits out the clicked button's own color transition.
	must(t, w.Click(pg+"load"))
	w.Advance(300 * time.Millisecond)
	if !w.Animating() || label("status") != "Loading…" {
		t.Fatalf("load: animating %v status %q", w.Animating(), label("status"))
	}
	w.Advance(2 * time.Second)
	if w.Animating() || label("status") != "Done: OnSettled ran" || label("load") != "Reset" {
		t.Fatalf("loaded: animating %v status %q button %q", w.Animating(), label("status"), label("load"))
	}
	must(t, w.Click(pg+"load"))
	w.Advance(300 * time.Millisecond)
	if w.Animating() || label("status") != "Idle" {
		t.Fatalf("reset: animating %v status %q", w.Animating(), label("status"))
	}

	rest := w.Find(pg + "code").Bounds[0]
	must(t, w.Click(pg+"shake"))
	w.Advance(100 * time.Millisecond)
	if !w.Animating() || w.Find(pg + "code").Bounds[0] == rest {
		t.Fatal("shake did not move the box")
	}
	w.Advance(time.Second)
	if w.Animating() || w.Find(pg + "code").Bounds[0] != rest {
		t.Fatal("shake did not settle where it started")
	}

	must(t, w.Click(pg+"blink"))
	w.Advance(5 * time.Second)
	if !w.Animating() || label("blink") != "Stop" {
		t.Fatal("loop stopped by itself")
	}
	must(t, w.Click(pg+"blink"))
	w.Advance(300 * time.Millisecond)
	if w.Animating() {
		t.Fatal("loop still runs after Stop")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// Headless without a manual clock reduces motion and reads the live time
// in event handlers, as apps do: the ring completes at once and its
// OnSettled still runs (D1464).
func TestMotionAnimatedValuesReducedMotion(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1000})
	defer w.Close()
	const status = "gallery/page/motion/values/status"
	must(t, w.Click("gallery/nav/motion"))
	must(t, w.Click("gallery/page/motion/values/load"))
	label := ""
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if n := w.Find(status); n != nil {
			if label = n.Label; label == "Done: OnSettled ran" {
				break
			}
		}
	}
	if label != "Done: OnSettled ran" {
		t.Fatalf("status %q", label)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
