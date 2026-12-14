package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestMultiLineTextScroll(t *testing.T) {
	for _, editor := range []bool{false, true} {
		name := "TextArea"
		if editor {
			name = "Editor"
		}
		t.Run(name, func(t *testing.T) {
			const id = "outer/field"
			long := strings.Repeat("A line of text.\n", 32)
			value, disabled := long, false
			root := newView(func(*Cx) Element {
				var field Element = TextArea("field", value).ReadOnly(true).Disabled(disabled).
					Width(190).Height(72).Shrink(0).OverflowXScroll()
				if editor {
					field = Editor("field", value).Disabled(disabled).
						Width(190).Height(72).Shrink(0).OverflowXScroll()
				}
				return Div().ID("outer").Column().Width(220).Height(160).OverflowYScroll().Child(
					field, Button("other", "Other"), Div().Height(500).Shrink(0),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
			if n := h.Find(id); n == nil || n.Role != "textfield" {
				t.Fatalf("field semantics: %+v", n)
			}
			h.do(func() { (&Cx{w: h.w, view: root}).FlashScrollbars(id) })
			h.Advance(100 * time.Millisecond)
			_, flash, _ := scrollbarSamples(h, id)
			if flash.vertical.opacity <= 0 || flash.horizontal.opacity != 0 {
				t.Fatalf("flash did not show only the vertical scrollbar: %+v", flash)
			}
			must(t, h.Scroll(id, 30))
			if got := placedScroll(h, id); got.Y != 30 || placedScroll(h, "outer").Y != 0 {
				t.Fatalf("wheel did not start in the unfocused text field: %v", got)
			}
			h.Focus(id)
			h.Focus("outer/other")
			if got := placedScroll(h, id); got.Y != 30 {
				t.Fatalf("focus changed text offset to %v", got)
			}
			var thumb Point
			h.do(func() { thumb = h.w.presented.windowThumb(h.w.presented.byID.get(id)).Center() })
			h.PressAt(thumb.X, thumb.Y)
			h.MoveAt(thumb.X, thumb.Y+12)
			h.ReleaseAt(thumb.X, thumb.Y+12)
			if got := placedScroll(h, id); got.Y <= 30 || h.Focused() != "outer/other" {
				t.Fatalf("thumb drag left offset %v and focus %q", got, h.Focused())
			}
			h.do(func() { (&Cx{w: h.w, view: root}).ScrollTo(id, float32(math.Inf(1)), ScrollOptions{}) })
			must(t, h.Scroll(id, 15))
			if got := placedScroll(h, "outer"); got.Y != 15 {
				t.Fatalf("boundary wheel did not reach outer container: %v", got)
			}
			update(h, root, func() { disabled = true })
			testScrollTo(h, root, id, 0, ScrollOptions{})
			must(t, h.Scroll(id, 15))
			if got := placedScroll(h, id); got.Y != 0 || placedScroll(h, "outer").Y != 30 {
				t.Fatalf("disabled field consumed the wheel: %v", got)
			}
			testScrollTo(h, root, id, 10, ScrollOptions{})
			if got := placedScroll(h, id); got.Y != 10 {
				t.Fatalf("programmatic scroll of disabled field: %v", got)
			}
			noErrors(t, h)
		})
	}
}

func TestMultiLineCaretScrollOrder(t *testing.T) {
	const id = "field"
	value := strings.Repeat("line\n", 40)
	scrollOnChange := false
	root := newView(func(*Cx) Element {
		return TextArea(id, value).Rows(3).Width(200).OnChange(func(cx *Cx, s string) {
			value = s
			if scrollOnChange {
				cx.ScrollTo(id, 0, ScrollOptions{})
			}
		})
	})
	h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 150, verifyIncremental: true})
	defer h.Close()
	h.Focus(id)
	if got := placedScroll(h, id); got.Y != 0 {
		t.Fatalf("focus revealed the initial insertion point: %v", got)
	}
	scrollOnChange = true
	h.Type("a")
	if got := placedScroll(h, id); got.Y != 0 {
		t.Fatalf("caret reveal displaced the later ScrollTo: %v", got)
	}
	scrollOnChange = false
	h.do(func() {
		(&Cx{w: h.w, view: root}).ScrollTo(id, 0, ScrollOptions{})
		h.w.textInput("b")
	})
	end := placedScroll(h, id)
	if end.Y == 0 {
		t.Fatal("typing failed to reveal the insertion point")
	}
	must(t, h.Scroll(id, -20))
	before := placedScroll(h, id)
	if before.Y >= end.Y || caretOf(h, id).caret != len(value) {
		t.Fatalf("wheel offset %v after %v, caret = %d", before, end, caretOf(h, id).caret)
	}
	update(h, root, func() { value += "\nmore" })
	if got := placedScroll(h, id); got != before {
		t.Fatalf("external replacement moved viewport from %v to %v", before, got)
	}
	h.do(func() {
		h.w.textInput("c")
		h.w.scrollEvent(platform.ScrollEvent{X: 50, Y: 25, DY: -10, Precise: true})
	})
	if got := placedScroll(h, id); got.Y != before.Y-10 {
		t.Fatalf("same-frame wheel did not cancel caret reveal: %v, from %v", got, before)
	}
	h.Type("d")
	if got := placedScroll(h, id); got.Y <= before.Y {
		t.Fatalf("typing did not return to the caret: %v", got)
	}
	update(h, root, func() { value = "short" })
	if got := placedScroll(h, id); got.Y != 0 {
		t.Fatalf("shorter replacement did not clamp: %v", got)
	}
	noErrors(t, h)
}

func TestMultiLinePlacedEditorText(t *testing.T) {
	const id = "host/editor"
	value := "first\nsecond\n"
	root := newView(func(*Cx) Element {
		return Div().ID("host").AlignItems(Start).ContentTransform(Transform{Scale: 1.5}).Child(
			Editor("editor", value).Rows(2).MaxRows(4).Width(160).
				LayoutDirection(LayoutDirectionRightToLeft).
				OnChange(func(_ *Cx, s string) { value = s }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 230, verifyIncremental: true})
	defer h.Close()
	h.Focus(id)
	var shortHeight float32
	h.do(func() {
		n := h.w.presented.byID.get(id)
		shortHeight = n.bounds.Height
		if n.scrollMax.Y != 0 {
			t.Errorf("three rows within MaxRows have range %g", n.scrollMax.Y)
		}
	})
	composition := strings.Repeat("a long composing phrase ", 14)
	h.do(func() { h.w.preeditInput(composition, len(composition)) })
	h.do(func() {
		w := h.w
		n := w.presented.byID.get(id)
		if n.scroll.Y <= 0 || n.scroll.Y > n.scrollMax.Y || n.caret.Intersect(n.paddingBox()).Empty() {
			t.Errorf("composition placement: offset %v of %v, caret %v", n.scroll, n.scrollMax, n.caret)
		}
		doc, _ := w.imeState()
		_, y, _, _, ok := w.imeRect(doc.SelEnd, doc.SelEnd)
		if !ok || !within(y, n.caret.Y, 1) {
			t.Errorf("IME geometry %g (ok %v), caret %v", y, ok, n.caret)
		}
	})
	h.do(func() { h.w.preeditInput("", 0) })
	long := strings.Repeat("another line\n", 32)
	update(h, root, func() { value = long })
	testScrollTo(h, root, id, 90, ScrollOptions{})
	h.do(func() {
		w := h.w
		n := w.presented.byID.get(id)
		track, ok := n.scrollbar(w.presented.visible(n))
		if !ok || track.X != n.paddingBox().X || n.bounds.Height <= shortHeight {
			t.Errorf("RTL editor track %v (ok %v), bounds %v, short height %g", track, ok, n.bounds, shortHeight)
		}
		wantRange := 33*w.states[id].area.blocks.LineHeight()/w.scale + n.style.padding[0] + n.style.padding[2] - n.viewport(w.scale).Height
		if !within(n.scrollMax.Y, wantRange, 0.001) {
			t.Errorf("scroll range with final empty row: %g, want %g", n.scrollMax.Y, wantRange)
		}
		doc, ok := (*platformHandler)(w).TextLines(id)
		if !ok || doc.LineCount() != 32 {
			t.Errorf("accessibility snapshot: %d rows (ok %v), want 32", doc.LineCount(), ok)
			return
		}
		first := doc.Line(0)
		if first.Y >= n.paddingBox().Y || len(first.ClusterX) != 0 {
			t.Errorf("offscreen first line lost its unclipped position or published per-character positions: %+v", first)
		}
	})
	noErrors(t, h)
}

func TestMultiLineScrollRejectedFrame(t *testing.T) {
	value := strings.Repeat("line\n", 20)
	reject := false
	root := newView(func(*Cx) Element {
		return Div().Column().Child(TextArea("area", value).Width(160).
			OnChange(func(_ *Cx, s string) { value = s }),
			Canvas(func(*Painter) {
				if reject {
					panic("reject multiline scroll")
				}
			}).Size(20))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 180, Height: 150, verifyIncremental: true})
	defer h.Close()
	h.Focus("area")
	var original *node
	h.do(func() {
		original = h.w.presented.byID.get("area")
		reject = true
		h.w.textInput("x")
	})
	h.do(func() {
		if got := h.w.presented.byID.get("area"); got != original || h.w.states["area"].scroll.Y != 0 {
			t.Error("rejected scroll changed the presented node or stored offset")
		}
	})
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "reject multiline scroll") {
		t.Fatalf("expected paint error, got %v", errs)
	}
	update(h, root, func() { reject = false })
	if got := placedScroll(h, "area"); got.Y == 0 || original.scroll.Y != 0 {
		t.Fatalf("retry offset %v, old frame offset %v", got, original.scroll)
	}
}

func TestMultiLineCaretRevealNeedsAcceptedText(t *testing.T) {
	const id = "field"
	value, accept := strings.Repeat("line\n", 40), false
	root := newView(func(*Cx) Element {
		return TextArea(id, value).Rows(3).Width(200).OnChange(func(_ *Cx, s string) {
			if accept {
				value = s
			}
		})
	})
	h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 150, verifyIncremental: true})
	defer h.Close()
	h.Focus(id)
	h.Type("x")
	if got := placedScroll(h, id); got.Y != 0 || caretOf(h, id).caret != len(value) {
		t.Fatalf("rejected edit revealed the insertion point: offset %v, caret %d", got, caretOf(h, id).caret)
	}
	accept = true
	h.Type("x")
	if got := placedScroll(h, id); got.Y == 0 {
		t.Fatal("accepted edit did not reveal the insertion point")
	}
	noErrors(t, h)
}

func TestMultiLineScrollbarCursor(t *testing.T) {
	const id = "field"
	root := newView(func(*Cx) Element {
		return TextArea(id, strings.Repeat("line\n", 40)).Rows(3).Width(200)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 150})
	defer h.Close()
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	var thumb, text Point
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(id)
		thumb, text = f.windowThumb(n).Center(), f.window(n).rect(n.paddingBox()).Center()
	})
	for _, step := range []struct {
		at   Point
		want platform.Cursor
	}{{text, platform.CursorText}, {thumb, platform.CursorDefault}, {text, platform.CursorText}} {
		var got platform.Cursor
		h.do(func() {
			h.w.pointer(pe(pMove, step.at))
			got = fw.cursors[len(fw.cursors)-1]
		})
		if got != step.want {
			t.Fatalf("pointer at %v: cursor %v, want %v", step.at, got, step.want)
		}
	}
	noErrors(t, h)
}
func TestMultiLinePaging(t *testing.T) {
	original := macTextKeys
	defer func() { macTextKeys = original }()
	for _, mac := range []bool{false, true} {
		name := "WindowsAndLinux"
		if mac {
			name = "macOS"
		}
		t.Run(name, func(t *testing.T) {
			macTextKeys = mac
			const id = "outer/area"
			line := "one row of text\n"
			value := strings.Repeat(line, 100)
			root := newView(func(*Cx) Element {
				return Div().ID("outer").Column().Height(150).OverflowYScroll().Child(
					TextArea("area", value).Width(180).Height(98).Shrink(0),
					Div().Height(400).Shrink(0))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 210, Height: 175, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Focus(id)
			h.do(func() { h.w.selectText(2, 2) })
			must(t, h.Press("pagedown"))
			h.Advance(time.Second)
			if got := placedScroll(h, id); got.Y < 70 || got.Y > 100 {
				t.Fatalf("PageDown offset %v, want about one page", got)
			}
			c := caretOf(h, id)
			if mac {
				if c.caret != 2 || c.anchor != 2 {
					t.Fatalf("plain PageDown moved the macOS caret: %+v", c)
				}
				must(t, h.Press("home"))
				h.Advance(time.Second)
				if placedScroll(h, id).Y != 0 || caretOf(h, id).caret != 2 {
					t.Fatal("macOS Home did not return to the top without moving the caret")
				}
				must(t, h.Press("alt-pagedown"))
				c = caretOf(h, id)
			}
			if c.caret <= len(line) || c.caret%len(line) != 2 || c.anchor != c.caret {
				t.Fatalf("moving PageDown did not move the caret by visual lines at the same x: %+v", c)
			}
			must(t, h.Press("shift-pageup"))
			if selected := caretOf(h, id); selected.anchor != c.caret || selected.caret != 2 {
				t.Fatalf("Shift+PageUp selection %+v after %+v", selected, c)
			}
			if mac {
				must(t, h.Press("end"))
				h.Advance(time.Second)
				if after := caretOf(h, id); after.caret != 2 || after.anchor != c.caret {
					t.Fatalf("macOS End moved the selection: %+v", after)
				}
				must(t, h.Press("shift-end"))
				if after := caretOf(h, id); after.caret != len(value) || after.anchor != c.caret {
					t.Fatalf("macOS Shift+End did not extend the selection: %+v", after)
				}
			} else {
				h.do(func() { h.w.selectText(len(value), len(value)) })
			}
			testScrollTo(h, root, id, float32(math.Inf(1)), ScrollOptions{})
			atEnd := placedScroll(h, id)
			must(t, h.Press("pagedown"))
			h.Advance(time.Second)
			if placedScroll(h, id) != atEnd || placedScroll(h, "outer").Y != 0 {
				t.Fatal("PageDown at the end changed the viewport or moved its ancestor")
			}
			noErrors(t, h)
		})
	}
}

func TestMultiLineDragSelectionAutoScroll(t *testing.T) {
	const id = "outer/area"
	const line = "one row of text\n"
	value := strings.Repeat(line, 100)
	root := newView(func(*Cx) Element {
		return Div().ID("outer").Column().Height(140).OverflowYScroll().Child(
			TextArea("area", value).Width(180).Height(83).Shrink(0),
			Div().Height(500).Shrink(0))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	box := contentOf(h, id)
	x, top := box.X+12, box.Y+4
	bottom := box.Y + box.Height + 10
	h.PressAt(x, top)
	original := caretOf(h, id)
	h.MoveAt(x, bottom+8)
	if p := placedScroll(h, id); p.Y != 0 {
		t.Fatalf("first out-of-bounds move jumped immediately to %v", p)
	}
	h.Advance(40 * time.Millisecond)
	slow := placedScroll(h, id).Y
	if slow <= 0 {
		t.Fatal("the clock did not scroll during a stationary drag")
	}
	h.MoveAt(x, bottom+50)
	h.Advance(40 * time.Millisecond)
	fast := placedScroll(h, id).Y
	if fast-slow <= slow || fast-slow > 36.01 {
		t.Fatalf("scroll increments %g and %g, want a faster second tick up to 36px", slow, fast-slow)
	}
	if c := caretOf(h, id); c.anchor != original.anchor || c.caret <= original.caret ||
		placedScroll(h, "outer").Y != 0 {
		t.Fatalf("selection after scroll %+v, anchor started at %+v", c, original)
	} else if view := paddingOf(h, id); c.y < view.Y || c.y >= view.Y+view.Height {
		t.Fatalf("selection ends at y %g outside the viewport %+v", c.y, view)
	}
	h.ReleaseAt(x, bottom+50)
	h.Advance(time.Second)
	if placedScroll(h, id).Y != fast {
		t.Fatal("scroll continued after release")
	}
	h.PressAt(x, top)
	h.MoveAt(x, box.Y-40)
	h.Advance(40 * time.Millisecond)
	cancelAt := placedScroll(h, id).Y
	if cancelAt >= fast {
		t.Fatal("upward drag did not scroll in the other direction")
	}
	must(t, h.Press("escape"))
	h.Advance(time.Second)
	if placedScroll(h, id).Y != cancelAt {
		t.Fatal("scroll continued after cancelling the drag")
	}
	// A double-click drag keeps extending by words while the clock scrolls.
	h.Focus(id)
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: x, Y: top, Button: platform.PointerButtonPrimary, Clicks: 2})
	})
	h.MoveAt(x, bottom+50)
	h.Advance(40 * time.Millisecond)
	if c := caretOf(h, id); placedScroll(h, id).Y <= cancelAt || c.caret%len(line) != len("one") {
		t.Fatalf("word drag ended at %+v, want the end of a word", c)
	}
	h.ReleaseAt(x, bottom+50)
	noErrors(t, h)
}

// TestMultiLineDragSelectionAutoScrollInScrolledContainer checks the edge
// auto-scroll of a field inside a scrolled container, whose geometry is in
// the container's content space rather than the window's (ADR-096).
func TestMultiLineDragSelectionAutoScrollInScrolledContainer(t *testing.T) {
	const id = "outer/area"
	value := strings.Repeat("one row of text\n", 100)
	root := newView(func(*Cx) Element {
		return Div().ID("outer").Column().Height(140).OverflowYScroll().Child(
			Div().Height(40).Shrink(0),
			TextArea("area", value).Width(180).Height(83).Shrink(0),
			Div().Height(500).Shrink(0))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	testScrollTo(h, root, "outer", 30, ScrollOptions{})
	var box Rect
	h.do(func() {
		n := h.w.presented.byID.get(id)
		box = h.w.presented.window(n).rect(n.contentBox())
	})
	if placedScroll(h, "outer").Y != 30 || box.Y != contentOf(h, id).Y-30 {
		t.Fatalf("fixture: field content %v in the window, %v in its space", box, contentOf(h, id))
	}
	x, top, below := box.X+12, box.Y+4, box.Y+box.Height+18
	h.PressAt(x, top)
	original := caretOf(h, id)
	h.MoveAt(x, below)
	h.Advance(40 * time.Millisecond)
	if got := placedScroll(h, id); got.Y <= 0 || placedScroll(h, "outer").Y != 30 {
		t.Fatalf("drag below the field scrolled it to %v and the container to %v", got, placedScroll(h, "outer"))
	}
	if c := caretOf(h, id); c.anchor != original.anchor || c.caret <= original.caret {
		t.Fatalf("selection after scroll %+v, anchor started at %+v", c, original)
	} else if view := paddingOf(h, id); c.y < view.Y || c.y >= view.Y+view.Height {
		t.Fatalf("selection ends at y %g outside the viewport %+v", c.y, view)
	}
	h.ReleaseAt(x, below)
	noErrors(t, h)
}

// TestMultiLineScrollAXLinesShiftedOnce checks that a scrolled multi-line
// field is not described as a plain scroll container (ADR-096 stage 1): its
// text lines are in its space less its offset, so a platform transform on
// the field would move them by the offset a second time.
func TestMultiLineScrollAXLinesShiftedOnce(t *testing.T) {
	const id = "area"
	root := newView(func(*Cx) Element {
		return Div().Child(TextArea("area", strings.Repeat("A line of text.\n", 40)).Width(190).Height(80).Shrink(0))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 160})
	defer h.Close()
	must(t, h.Scroll(id, 40))
	h.Focus(id)
	if got := placedScroll(h, id); got.Y != 40 {
		t.Fatalf("fixture: field scrolled to %v", got)
	}
	content := contentOf(h, id)
	p := &axWindow{}
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.markDirty()
		w.produceFrame(true)
		n := w.presented.byID.get(id)
		ax := findAX(w.presented.ax, id)
		if ax == nil || ax.Scroller || ax.ShiftX != 0 || ax.ShiftY != 0 || ax.Y != n.bounds.Y {
			t.Fatalf("scrolled field's accessibility node %+v, bounds %v", ax, n.bounds)
		}
		s, ok := (*platformHandler)(w).TextLines("")
		if !ok {
			t.Fatal("no text lines for the focused field")
		}
		for i := range s.LineCount() {
			l := s.Line(i)
			if l.Y+l.Height <= content.Y {
				continue
			}
			if i == 0 || l.Y > content.Y {
				t.Errorf("first visible line %d at y %g, want the line across the content top %g", i, l.Y, content.Y)
			}
			return
		}
		t.Error("no visible text line")
	})
}

// TestMultiLineWheelGestureLatch checks that a multi-line field hands on
// what a trackpad gesture leaves at its boundary by the rules of a Div
// scroll container (ADR-047 §3.2 #1, D150 decision 3): per axis, on to
// outer scroll containers but never to an OnWheel handler once the gesture
// has scrolled, while a handler that takes a gesture keeps it. A disabled
// field passes the whole gesture outwards.
func TestMultiLineWheelGestureLatch(t *testing.T) {
	for _, kind := range []string{"Div", "TextArea", "Editor"} {
		t.Run(kind, func(t *testing.T) {
			const field, outer = "frame/outer/field", "frame/outer"
			long := strings.Repeat("A line of text.\n", 32)
			var calls []string
			consume, disabled := false, false
			root := newView(func(*Cx) Element {
				var f Element
				switch kind {
				case "Div":
					f = Div().ID("field").Column().Width(190).Height(72).Shrink(0).OverflowYScroll().
						Child(Div().Height(500).Shrink(0))
				case "TextArea":
					f = TextArea("field", long).ReadOnly(true).Disabled(disabled).Width(190).Height(72).Shrink(0)
				default:
					f = Editor("field", long).Disabled(disabled).Width(190).Height(72).Shrink(0)
				}
				return Div().ID("frame").Width(240).Height(180).OnWheel(func(_ *Cx, e WheelEvent) bool {
					calls = append(calls, fmt.Sprintf("%s %g", [...]string{"move", "start", "end"}[e.Phase], e.DeltaY))
					return consume
				}).Child(Div().ID("outer").Column().Width(220).Height(160).OverflowYScroll().Child(
					Div().Height(40).Shrink(0), f, Div().Height(80).Shrink(0)))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 180, verifyIncremental: true})
			defer h.Close()
			step := func(dy float32, phase platform.ScrollPhase) {
				t.Helper()
				wheelAt(t, h, field, 95, 36, platform.ScrollEvent{DY: dy, Precise: true, Phase: phase})
			}
			take := func() []string { s := calls; calls = nil; return s }
			fieldEnd, outerEnd := scrollEndOf(h, field), scrollEndOf(h, outer)
			if fieldEnd < 100 || fieldEnd > 1000 || outerEnd != 32 {
				t.Fatalf("scroll ranges: field %v, outer %v", fieldEnd, outerEnd)
			}

			// The field scrolls to its end; the rest of the gesture and its
			// momentum go on to the outer container, not to the handler.
			step(0, platform.ScrollBegin)
			step(10, platform.ScrollUpdate)
			consume = true
			step(1000, platform.ScrollUpdate)
			if got := placedScroll(h, field); got.Y != fieldEnd || placedScroll(h, outer).Y != 0 {
				t.Fatalf("the step that reached the end went on: field %v, outer %v", got, placedScroll(h, outer))
			}
			step(20, platform.ScrollUpdate)
			step(0, platform.ScrollEnd)
			step(30, platform.ScrollMomentum)
			step(5, platform.ScrollMomentum) // both at their ends
			step(0, platform.ScrollMomentumEnd)
			wantCalls(t, "gesture that scrolled the field", take(), "start 0", "end 0", "end 0")
			if got := placedScroll(h, outer); got.Y != outerEnd {
				t.Fatalf("outer scroll = %v, want %v", got, outerEnd)
			}

			// With both at their ends a new gesture reaches the handler,
			// which keeps it even back the way the field could scroll.
			consume = false
			step(0, platform.ScrollBegin)
			consume = true
			step(10, platform.ScrollUpdate)
			step(-20, platform.ScrollUpdate)
			step(0, platform.ScrollEnd)
			wantCalls(t, "gesture from the ends", take(), "start 0", "move 10", "move -20", "end 0")
			if got := placedScroll(h, field); got.Y != fieldEnd {
				t.Fatalf("a gesture the handler took scrolled the field to %v", got)
			}
			if kind == "Div" {
				noErrors(t, h)
				return
			}

			// A disabled field neither scrolls nor stops the gesture: the
			// outer container scrolls and keeps it from the handler, and at
			// its end the handler takes it.
			update(h, root, func() { disabled = true })
			testScrollTo(h, root, field, 20, ScrollOptions{})
			consume = false
			step(0, platform.ScrollBegin)
			consume = true
			step(-10, platform.ScrollUpdate)
			step(4, platform.ScrollUpdate)
			step(0, platform.ScrollEnd)
			wantCalls(t, "gesture over the disabled field", take(), "start 0", "end 0")
			if got := placedScroll(h, outer); got.Y != outerEnd-6 || placedScroll(h, field).Y != 20 {
				t.Fatalf("disabled gesture: outer %v, field %v", got, placedScroll(h, field))
			}
			testScrollTo(h, root, outer, float32(math.Inf(1)), ScrollOptions{})
			consume = false
			step(0, platform.ScrollBegin)
			consume = true
			step(10, platform.ScrollUpdate)
			step(-20, platform.ScrollUpdate)
			step(0, platform.ScrollEnd)
			wantCalls(t, "disabled gesture from the outer end", take(), "start 0", "move 10", "move -20", "end 0")
			if got := placedScroll(h, field); got.Y != 20 || placedScroll(h, outer).Y != outerEnd {
				t.Fatalf("a gesture the handler took scrolled the field to %v, outer to %v", got, placedScroll(h, outer))
			}
			noErrors(t, h)
		})
	}
}

// TestMultiLineCaretRevealTriggers checks each event of ADR-047 §3.2 #3
// that scrolls the insertion point into view, and those that do not. Focus
// leaves the caret at the end of the text and the view at the top, then
// the field is scrolled to the middle of its first line: the event must move it (to the
// end, or to the top line a pointer put the caret on) or leave it.
func TestMultiLineCaretRevealTriggers(t *testing.T) {
	const textArea, editor = 1, 2
	type env struct {
		h   *Headless
		set func(string)
		at  Point // on the half-hidden top line
	}
	key := func(k string) func(env) {
		return func(e env) { must(t, e.h.Press(k)) }
	}
	rows := []struct {
		name   string
		kinds  int
		prep   func(env)
		act    func(env)
		reveal bool
	}{
		{name: "type", act: func(e env) { e.h.Type("t") }, reveal: true},
		{name: "backspace", act: key("backspace"), reveal: true},
		{name: "delete", prep: key("left"), act: key("delete"), reveal: true},
		{name: "word delete", act: key(map[Modifiers]string{ModAlt: "alt", ModCtrl: "ctrl"}[wordMod()] + "-backspace"), reveal: true},
		{name: "cut", prep: key("shift-left"), act: key("mod-x"), reveal: true},
		{name: "paste", prep: func(e env) { must(t, e.h.SetClipboardData(DataPackage{Text: "p"})) }, act: key("mod-v"), reveal: true},
		{name: "undo", prep: func(e env) { e.h.Type("u") }, act: key("mod-z"), reveal: true},
		{name: "redo", prep: func(e env) { e.h.Type("u"); must(t, e.h.Press("mod-z")) }, act: key("mod-shift-z"), reveal: true},
		{name: "enter", kinds: textArea, act: key("enter"), reveal: true},
		{name: "left", act: key("left"), reveal: true},
		{name: "up", act: key("up"), reveal: true},
		{name: "shift-up", act: key("shift-up"), reveal: true},
		{name: "composition", act: func(e env) { e.h.do(func() { e.h.w.preeditInput("ka", 2) }) }, reveal: true},
		{name: "pointer", act: func(e env) { e.h.ClickAt(e.at.X, e.at.Y) }, reveal: true},
		{name: "context menu focus", prep: func(e env) { e.h.Focus("other") }, act: func(e env) {
			for _, k := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
				e.h.do(func() {
					e.h.w.pointer(platform.PointerEvent{Phase: k, X: e.at.X, Y: e.at.Y, Clicks: 1, Button: platform.PointerButtonSecondary})
				})
			}
			if f := e.h.Focused(); f != "field/menu" {
				t.Fatalf("focus on %q, want the field's menu", f)
			}
			// Closing the menu returns focus to the field, which then paints its caret.
			key("escape")(e)
		}, reveal: true},
		{name: "completion", kinds: editor, prep: func(e env) {
			e.h.Type("gr")
			if rows := rowsOf(e.h, "field"); len(rows) != 1 {
				t.Fatalf("completion rows %v", rows)
			}
		}, act: key("enter"), reveal: true},

		{name: "focus", prep: func(e env) { e.h.Focus("other") }, act: func(e env) { e.h.Focus("field") }},
		{name: "blur", act: func(e env) { e.h.Focus("other") }},
		{name: "select all", act: key("mod-a")},
		{name: "copy", prep: key("mod-a"), act: key("mod-c")},
		{name: "right at the end", act: key("right")},
		{name: "external replacement", act: func(e env) { e.set(strings.Repeat("line\n", 50)) }},
		{name: "focus leaves before the frame", act: func(e env) {
			// A request made while focused is dropped once focus is
			// outside the field's ID when the frame resolves it.
			e.h.do(func() {
				w := e.h.w
				n := w.presented.byID.get("field")
				ed := w.fieldEdit(n)
				ed.move(len(ed.text), false)
				w.requestAreaCaret(n, ed, 0)
				if !w.setFocus("other", false) {
					t.Fatal("focus did not move")
				}
			})
		}},
	}
	for _, kind := range []int{textArea, editor} {
		for _, r := range rows {
			if r.kinds != 0 && r.kinds != kind {
				continue
			}
			name := "TextArea/"
			if kind == editor {
				name = "Editor/"
			}
			t.Run(name+r.name, func(t *testing.T) {
				const id = "field"
				value := strings.Repeat("line\n", 40)
				root := newView(func(*Cx) Element {
					onChange := func(_ *Cx, s string) { value = s }
					var f Element = TextArea(id, value).Rows(3).Width(200).OnChange(onChange)
					if kind == editor {
						f = Editor(id, value).MaxRows(3).Width(200).OnChange(onChange).
							Complete(func(_ *Cx, r *CompletionRequest) {
								from := strings.LastIndexByte(r.Text[:r.Caret], '\n') + 1
								if from == r.Caret {
									r.Show(nil)
									return
								}
								r.Show(FilterCompletions(r.Text[from:r.Caret], []Completion{{Label: "group", From: from, To: r.Caret}}))
							})
					}
					return Div().Column().Child(f, Button("other", "Other"))
				})
				h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 150, verifyIncremental: true})
				defer h.Close()
				e := env{h: h, set: func(s string) { update(h, root, func() { value = s }) }}
				h.Focus(id)
				if got := placedScroll(h, id); got.Y != 0 || caretOf(h, id).caret != len(value) {
					t.Fatalf("focus: offset %v, caret %d", got, caretOf(h, id).caret)
				}
				if r.prep != nil {
					r.prep(e)
				}
				var start float32
				h.do(func() {
					n := h.w.presented.byID.get(id)
					start = n.style.padding[0] + h.w.states[id].area.blocks.LineHeight()/h.w.scale/2
				})
				testScrollTo(h, root, id, start, ScrollOptions{})
				if got := placedScroll(h, id); got.Y != start {
					t.Fatalf("ScrollTo left offset %v", got)
				}
				box := paddingOf(h, id)
				e.at = Point{box.X + 20, box.Y + 2}
				r.act(e)
				got := placedScroll(h, id).Y
				switch {
				case !r.reveal && got != start:
					t.Fatalf("offset moved from %g to %g", start, got)
				case r.reveal && got == start:
					t.Fatal("the insertion point was not revealed")
				case r.reveal && h.Focused() != id:
					t.Fatalf("focus on %q", h.Focused())
				}
				if r.reveal {
					// The revealed caret is painted inside the view.
					h.do(func() {
						n := h.w.presented.byID.get(id)
						if n.caret.Empty() || n.caret.Intersect(n.paddingBox()) != n.caret {
							t.Errorf("caret %v outside %v", n.caret, n.paddingBox())
						}
					})
				}
				noErrors(t, h)
			})
		}
	}
}

// scrollEndOf returns the largest vertical offset of scroll container id.
func scrollEndOf(h *Headless, id string) (y float32) {
	h.do(func() { y = h.w.presented.byID.get(id).clampScroll(Point{0, float32(math.Inf(1))}).Y })
	return y
}

func paddingOf(h *Headless, id string) (r Rect) {
	h.do(func() { r = h.w.presented.byID.get(id).paddingBox() })
	return r
}
