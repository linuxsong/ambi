package ui

import (
	"slices"
	"strings"
	"testing"
)

// frames returns how many frames the window has built.
func frames(h *Headless) uint64 {
	var g uint64
	h.do(func() { g = h.w.gen })
	return g
}

func TestSizeChangeFitsFirstFrame(t *testing.T) {
	var sizes []Size
	var fit Size
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("canvas").Grow(1).
				OnSizeChange(func(cx *Cx, s Size) { sizes = append(sizes, s); fit = s }).
				Child(Div().ID("fill").Width(fit.Width / 2).Height(fit.Height / 2)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if !slices.Equal(sizes, []Size{{400, 300}}) {
		t.Fatalf("sizes %v", sizes)
	}
	if b, _ := h.bounds("root/canvas/fill"); b.Width != 200 || b.Height != 150 {
		t.Fatalf("first frame fill %+v, want fitted", b)
	}
	if n := frames(h); n != 1 {
		t.Fatalf("%d frames, want the fitted one only", n)
	}

	h.Resize(500, 260, 1)
	noErrors(t, h)
	if !slices.Equal(sizes, []Size{{400, 300}, {500, 260}}) {
		t.Fatalf("after resize sizes %v", sizes)
	}
	if b, _ := h.bounds("root/canvas/fill"); b.Width != 250 || b.Height != 130 {
		t.Fatalf("resized fill %+v", b)
	}
	if n := frames(h); n != 2 {
		t.Fatalf("%d frames after resize, want 2", n)
	}

	// A frame that keeps the size, or only moves the element, reports nothing.
	update(h, v, func() {})
	noErrors(t, h)
	if len(sizes) != 2 {
		t.Fatalf("unchanged size reported: %v", sizes)
	}
}

func TestSizeChangeBoundedPasses(t *testing.T) {
	width := float32(100)
	var sizes []float32
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Div().ID("box").Width(width).Height(20).Shrink(0).
			OnSizeChange(func(cx *Cx, s Size) {
				sizes = append(sizes, s.Width)
				width = min(s.Width+10, 160)
			}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	// The first frame is shown after maxBuildPasses passes, its size
	// reported after it; the next frames go on until the size settles.
	if want := []float32{100, 110, 120, 130, 140, 150, 160}; !slices.Equal(sizes, want) {
		t.Fatalf("sizes %v, want %v", sizes, want)
	}
	if b, _ := h.bounds("root/box"); b.Width != 160 {
		t.Fatalf("box %+v", b)
	}
	if n := frames(h); n != 3 {
		t.Fatalf("%d frames, want 3", n)
	}
}

func TestSizeChangeReportsAgainWhenShownAgain(t *testing.T) {
	show := true
	calls := 0
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root")
		if show {
			root.Child(Div().ID("box").Width(50).Height(20).OnSizeChange(func(*Cx, Size) { calls++ }))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	update(h, v, func() { show = false })
	update(h, v, func() { show = true })
	noErrors(t, h)
	if calls != 2 {
		t.Fatalf("%d calls, want one per appearance", calls)
	}
}

func TestSizeChangeInReusedView(t *testing.T) {
	var sizes []Size
	child := newView(func(cx *Cx) Element {
		return Div().ID("canvas").Grow(1).OnSizeChange(func(cx *Cx, s Size) { sizes = append(sizes, s) })
	})
	header, label := float32(40), "a"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			Child(Div().ID("header").Height(header).Shrink(0).Child(Text(label))).
			Child(Div().ID("pane").Column().Grow(1).Child(Embed(child)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	// The child view is reused, its subtree shared: still watched.
	update(h, v, func() { label = "b" })
	noErrors(t, h)
	if !slices.Equal(sizes, []Size{{400, 260}}) {
		t.Fatalf("sizes %v", sizes)
	}
	update(h, v, func() { header = 100 })
	noErrors(t, h)
	if !slices.Equal(sizes, []Size{{400, 260}, {400, 200}}) {
		t.Fatalf("after the header grew sizes %v", sizes)
	}
}

// A view rebuilt by a path (D111) resizes a sibling subtree the path leaves
// untouched: its OnSizeChange element is reported before the frame shows.
func TestSizeChangeBesidePathRebuild(t *testing.T) {
	var sizes []Size
	var fit Size
	sideWidth := float32(100)
	side := newView(func(cx *Cx) Element { return Div().ID("side").Width(sideWidth).Shrink(0) })
	canvas := newView(func(cx *Cx) Element {
		return Div().ID("canvas").Grow(1).
			OnSizeChange(func(cx *Cx, s Size) { sizes = append(sizes, s); fit = s }).
			Child(Div().ID("fill").Width(fit.Width / 2).Height(10))
	})
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Child(Embed(side), Div().ID("pane").Row().Grow(1).Child(Embed(canvas)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if !slices.Equal(sizes, []Size{{300, 300}}) {
		t.Fatalf("sizes %v", sizes)
	}
	before, n := pathCountsOf(h), frames(h)
	update(h, side, func() { sideWidth = 200 })
	noErrors(t, h)
	if pathCountsOf(h).path == before.path {
		t.Fatal("the side view was not rebuilt by a path")
	}
	if !slices.Equal(sizes, []Size{{300, 300}, {200, 300}}) {
		t.Fatalf("after the side grew sizes %v", sizes)
	}
	if b, _ := h.bounds("root/pane/canvas/fill"); b.Width != 100 {
		t.Fatalf("fill %+v, want fitted in the same frame", b)
	}
	if got := frames(h); got != n+1 {
		t.Fatalf("%d frames, want 1 more", got-n)
	}
}

func TestSizeChangeNeedsID(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Child(Div().OnSizeChange(func(*Cx, Size) {}))
	})
	h := headless(t, v)
	errs := h.Errors()
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
		t.Fatalf("errors %v", errs)
	}
}

func TestSizeChangeCrossViewSameIDSameSize(t *testing.T) {
	var fitA, fitB Size
	var callsA, callsB int
	viewA := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120).
			OnSizeChange(func(_ *Cx, s Size) { callsA++; fitA = s }).
			Child(Div().ID("inner").Width(fitA.Width / 2).Height(10))
	})
	viewB := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120).
			OnSizeChange(func(_ *Cx, s Size) { callsB++; fitB = s }).
			Child(Div().ID("inner").Width(fitB.Width / 4).Height(10))
	})
	showB := false
	root := newView(func(cx *Cx) Element {
		if showB {
			return Div().ID("root").Child(Embed(viewB))
		}
		return Div().ID("root").Child(Embed(viewA))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if callsA != 1 || callsB != 0 || fitA != (Size{200, 120}) {
		t.Fatalf("initial: callsA=%d callsB=%d fitA=%+v", callsA, callsB, fitA)
	}
	if b, _ := h.bounds("root/shared/inner"); b.Width != 100 {
		t.Fatalf("initial inner width = %v, want 100", b.Width)
	}

	// Replace viewA with viewB using the same element ID and size without an empty gap frame.
	update(h, root, func() { showB = true })
	noErrors(t, h)
	if callsB != 1 || fitB != (Size{200, 120}) {
		t.Fatalf("after swap: callsB=%d fitB=%+v, want 1 report with 200x120", callsB, fitB)
	}
	if b, _ := h.bounds("root/shared/inner"); b.Width != 50 {
		t.Fatalf("after swap inner width = %v, want 50 on same frame", b.Width)
	}
	// Closing clears sizeOwners so retained references cannot leak.
	h.do(func() { h.w.closeRuntime() })
	h.do(func() {
		if h.w.sizeOwners != nil {
			t.Fatalf("closeRuntime left sizeOwners non-nil: %v", h.w.sizeOwners)
		}
	})
}

func TestSizeChangeOwnerDroppedOnReleaseAndRemount(t *testing.T) {
	callsA := 0
	viewA := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120).
			OnSizeChange(func(_ *Cx, _ Size) { callsA++ })
	})
	// viewB keeps w.states["root/shared"] alive via its ID without OnSizeChange.
	viewB := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120)
	})
	showB := false
	root := newView(func(cx *Cx) Element {
		if showB {
			return Div().ID("root").Child(Embed(viewB))
		}
		return Div().ID("root").Child(Embed(viewA))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if callsA != 1 {
		t.Fatalf("initial callsA = %d, want 1", callsA)
	}

	update(h, root, func() { showB = true })
	noErrors(t, h)
	h.do(func() {
		if h.w.states["root/shared"] == nil {
			t.Fatal("expected viewB to keep w.states[root/shared] alive")
		}
		if len(h.w.sizeOwners) != 0 {
			t.Fatalf("released viewA lingered in sizeOwners: %v", h.w.sizeOwners)
		}
	})

	// Remounting the exact same viewA pointer at the same size must report again.
	update(h, root, func() { showB = false })
	noErrors(t, h)
	if callsA != 2 {
		t.Fatalf("remounted callsA = %d, want 2", callsA)
	}
	h.do(func() {
		if h.w.sizeOwners["root/shared"] != viewA {
			t.Fatalf("sizeOwners[root/shared] = %v, want viewA", h.w.sizeOwners["root/shared"])
		}
	})
}

func TestSizeChangeRollbackDropsAddedViewOwner(t *testing.T) {
	var triggered Value[bool]
	pass0Calls := 0
	viewA := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120)
	})
	viewB := newView(func(cx *Cx) Element {
		return Div().ID("shared").Width(200).Height(120).
			OnSizeChange(func(_ *Cx, _ Size) {
				pass0Calls++
				triggered.Set(true)
			})
	})
	showB := false
	failArmed := false
	root := newView(func(cx *Cx) Element {
		el := Div().ID("root")
		if showB {
			el.Child(Embed(viewB))
		} else {
			el.Child(Embed(viewA))
		}
		if failArmed && triggered.Get(cx) {
			el.Child(Fail(errTestRollback))
		}
		return el
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)

	// Pass 0 mounts viewB and runs OnSizeChange (recording viewB as sizeOwner on the
	// existing state entry); Pass 1 fails and rolls back, releasing viewB.
	update(h, root, func() {
		showB = true
		failArmed = true
	})
	if pass0Calls != 1 {
		t.Fatalf("pass0Calls = %d, want 1", pass0Calls)
	}
	errs := h.Errors()
	if len(errs) == 0 {
		t.Fatal("expected Pass 1 rollback error")
	}
	errsBefore := len(errs)
	h.do(func() {
		if h.w.views[viewB] != nil {
			t.Fatal("rolled-back viewB remained in w.views")
		}
		if h.w.sizeOwners["root/shared"] == viewB || len(h.w.sizeOwners) != 0 {
			t.Fatalf("rolled-back viewB lingered in sizeOwners: %v", h.w.sizeOwners)
		}
	})

	// Recover cleanly without leaving stale owner entries or introducing new errors.
	update(h, root, func() { failArmed = false })
	if got := h.Errors(); len(got) != errsBefore {
		t.Fatalf("recovery introduced errors: %v", got[errsBefore:])
	}
	if pass0Calls < 2 {
		t.Fatalf("expected recovery OnSizeChange, got pass0Calls=%d", pass0Calls)
	}
	h.do(func() {
		if h.w.sizeOwners["root/shared"] != viewB {
			t.Fatalf("after recovery sizeOwners[root/shared] = %v, want viewB", h.w.sizeOwners["root/shared"])
		}
	})
}

var errTestRollback = errRollbackSentinel{}

type errRollbackSentinel struct{}

func (errRollbackSentinel) Error() string { return "pass1 rollback sentinel" }
