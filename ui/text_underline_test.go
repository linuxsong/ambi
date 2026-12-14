package ui

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

var underlineTestInk = RGB(0x123456)

func underlineTestQuads(h *Headless, color Color) []scene.Rect {
	var rects []scene.Rect
	h.do(func() {
		ink := toSceneColor(color, 1)
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == ink {
				rects = append(rects, q.Bounds)
			}
		}
	})
	return rects
}

func TestTextUnderlinePerLine(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		truncated  bool
	}{
		{"wrapped", "One word and many more follow the first line", false},
		{"ellipsis", "One word and many more follow the first line", true},
		{"RTL ellipsis", "שלום עולם טקסט ארוך במיוחד לבדיקת קו תחתי", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newView(func(*Cx) Element {
				n := Text(tc.text).ID("text").Width(95).TextColor(underlineTestInk).Underline(UnderlineSolid)
				if tc.truncated {
					n.Truncate()
				}
				return Div().Padding(10).Column().Child(n)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 150, Scale: 1.25, verifyIncremental: true})
			t.Cleanup(h.Close)
			noErrors(t, h)
			rects := underlineTestQuads(h, underlineTestInk)
			h.do(func() {
				n, scale := h.w.presented.byID.get("text"), h.w.scale
				cb := n.contentBox()
				lines := n.para.Lines
				if !tc.truncated && len(lines) < 2 {
					t.Errorf("expected wrapping, got %d lines", len(lines))
				}
				if len(rects) != len(lines) {
					t.Errorf("got %d underlines for %d lines", len(rects), len(lines))
					return
				}
				ellipses := 0
				for i, line := range lines {
					left, right := float32(math.Inf(1)), float32(math.Inf(-1))
					var size float32
					for _, g := range line.Glyphs {
						if g.Cluster >= line.End {
							ellipses++
							continue
						}
						if size == 0 {
							size = g.Size
						}
						left, right = min(left, g.X), max(right, g.X+g.Advance)
					}
					x := cb.X*scale + lineOffset(n, cb.Width*scale, line.Width, line.RightToLeft)
					want := scene.Rect{X: x + left, Y: cb.Y*scale + line.Baseline + size*0.12,
						W: (x + right) - (x + left), H: max(1, size/14)}
					if got := rects[i]; !within(got.X, want.X, 0.001) || !within(got.W, want.W, 0.001) ||
						!within(got.Y, want.Y, 0.001) || !within(got.H, want.H, 0.001) {
						t.Errorf("line %d underline = %+v, want %+v", i, got, want)
					}
				}
				if tc.truncated != (ellipses > 0) {
					t.Errorf("ellipsis glyphs = %d, expected ellipsis = %t", ellipses, tc.truncated)
				}
			})
		})
	}

	t.Run("patterns", func(t *testing.T) {
		for _, tc := range []struct {
			style          UnderlineStyle
			width, spacing float32
		}{
			{UnderlineDotted, 2, 4},
			{UnderlineDashed, 6, 10},
		} {
			h := NewHeadless(newView(func(*Cx) Element {
				return Text("Make room for several marks").FontSize(20).TextColor(underlineTestInk).Underline(tc.style)
			}), HeadlessOptions{Scale: 1.25})
			t.Cleanup(h.Close)
			noErrors(t, h)
			rects := underlineTestQuads(h, underlineTestInk)
			if len(rects) < 3 {
				t.Fatalf("style %d drew %d marks", tc.style, len(rects))
			}
			a, b := rects[0], rects[1]
			if a.W != tc.width || a.H != 2 || b.X-a.X != tc.spacing || a.X != snapPx(a.X, 1) || a.Y != snapPx(a.Y, 1) {
				t.Errorf("style %d first marks = %+v and %+v", tc.style, a, b)
			}
		}
	})

	t.Run("rich priority", func(t *testing.T) {
		plain, explicit, link := RGB(0x164589), RGB(0x674523), RGB(0x298760)
		h := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("panel").Padding(10).Column().HoverStyle(func(s *Style) { s.Underline(UnderlineDashed) }).Child(
				Rich(Span("dashed ").TextColor(plain), Span("solid ").TextColor(explicit).Underline(),
					Span("link here").TextColor(link).Link(func(*Cx) {})).ID("rich").Underline(UnderlineDashed),
				Text("no inherited underline").TextColor(underlineTestInk),
			)
		}), HeadlessOptions{Width: 280, Height: 100, verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if len(underlineTestQuads(h, plain)) < 2 || len(underlineTestQuads(h, explicit)) != 1 || len(underlineTestQuads(h, link)) < 2 {
			t.Fatal("style did not draw dashes around the span's own solid underline")
		}
		if err := h.Hover("panel/rich/link0"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if len(underlineTestQuads(h, link)) != 1 || len(underlineTestQuads(h, underlineTestInk)) != 0 {
			t.Fatal("a hovered link should draw a single underline and leave sibling text unchanged")
		}
	})
}

func TestTextUnderlineHoverRepaintOnly(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("Selectable words wrap and get underlined").ID("value").Width(120).Selectable().
				TextColor(underlineTestInk).HoverStyle(func(s *Style) { s.Underline(UnderlineDashed) }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	var snapshot repaintFrameSnapshot
	var bounds Rect
	var layouts, renders int
	var beforeGen uint64
	h.do(func() {
		beforeGen = h.w.presented.gen
		snapshot = snapshotRepaintFrame(h.w.presented)
		bounds = h.w.presented.byID.get("value").bounds
		layouts, renders = h.w.layouts, h.w.renders
	})
	if err := h.Hover("value"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() {
		if got := h.w.presented.gen; got != beforeGen+1 {
			t.Errorf("entering hover presented generation %d, want %d", got, beforeGen+1)
		}
	})
	if len(underlineTestQuads(h, underlineTestInk)) == 0 {
		t.Error("hover produced no underlines")
	}
	h.LeaveWindow()
	assertStateRepaint(t, h, true)
	if len(underlineTestQuads(h, underlineTestInk)) != 0 {
		t.Error("underlines stayed after hover ended")
	}
	h.do(func() {
		f := h.w.presented
		if h.w.layouts != layouts || h.w.renders != renders || f.byID.get("value").bounds != bounds {
			t.Error("underline hover changed render or layout counts or text bounds")
		}
		if f.gen != beforeGen+2 {
			t.Errorf("leaving hover presented generation %d, want %d", f.gen, beforeGen+2)
		}
		assertRepaintSnapshot(t, snapshot)
	})
}

func TestTextUnderlineInkAtClipEdge(t *testing.T) {
	tr := Transform{Scale: 3}
	root := newView(func(*Cx) Element {
		return Div().SizeFull().Child(
			Div().ID("clip").Column().AlignItems(Start).Width(160).Height(80).Shrink(0).OverflowHidden().
				ContentTransform(tr).Child(Text("Hello world").ID("text").TextColor(underlineTestInk).Underline(UnderlineDotted)),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 225, Height: 145, ManualClock: true, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	marks := underlineTestQuads(h, underlineTestInk)
	if len(marks) == 0 {
		t.Fatal("initial underline is missing")
	}
	// Shift the zoomed decoration across the clip edge from a one-pixel
	// overlap to a fully culled node, with the uncull oracle enabled.
	for _, y := range []float32{80 - marks[0].Y - 1, 80 - marks[0].Y + 1, 240} {
		update(h, root, func() { tr.Y = y })
		noErrors(t, h)
		got := len(underlineTestQuads(h, underlineTestInk))
		if (y == 80-marks[0].Y-1) != (got > 0) {
			t.Errorf("offset %g drew %d underline marks", y, got)
		}
	}
}
