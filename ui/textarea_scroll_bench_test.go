package ui

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	textArea5000ID       = "document"
	textArea5000LinePair = "AAAA 11:42 READY task queued\nBBBB 11:43 INFO task finished\n"
)

func newTextArea5000Benchmark(b *testing.B, rows int) *Headless {
	value := strings.TrimSuffix(strings.Repeat(textArea5000LinePair, 2500), "\n")
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(TextArea(textArea5000ID, value).OnChange(func(_ *Cx, v string) { value = v }).Rows(rows).Width(560).
			Padding(0).FontSize(16).LineHeight(1.25))
	}), HeadlessOptions{Width: 640, Height: 400, Scale: 1})
	b.Cleanup(h.Close)
	h.Focus(textArea5000ID)
	const middle = 1250 * len(textArea5000LinePair)
	h.do(func() { h.w.selectText(middle, middle) })
	return h
}

func pressTextAreaBenchmarkKey(b *testing.B, h *Headless, key string) {
	if err := h.Press(key); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkTextArea5000Typing measures a burst of character input and
// backspaces near the middle of a document, keeping its line count fixed.
func BenchmarkTextArea5000Typing(b *testing.B) {
	h := newTextArea5000Benchmark(b, 14)
	pressTextAreaBenchmarkKey(b, h, "up")
	pressTextAreaBenchmarkKey(b, h, "down")
	const burst = "Processing task "
	length := 0
	deleting := false
	b.ReportAllocs()
	for b.Loop() {
		if deleting {
			pressTextAreaBenchmarkKey(b, h, "backspace")
			length--
			deleting = length != 0
		} else {
			h.Type(burst[length : length+1])
			length++
			deleting = length == len(burst)
		}
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkTextArea5000Scroll measures the scroll caused by moving the
// insertion point by one line. A one-row viewport makes both directions
// scroll on each key, including on the base revision.
func BenchmarkTextArea5000Scroll(b *testing.B) {
	h := newTextArea5000Benchmark(b, 1)
	pressTextAreaBenchmarkKey(b, h, "up")
	first := textAreaBenchmarkVisibleGlyph(b, h)
	pressTextAreaBenchmarkKey(b, h, "down")
	second := textAreaBenchmarkVisibleGlyph(b, h)
	pressTextAreaBenchmarkKey(b, h, "up")
	if first == second || textAreaBenchmarkVisibleGlyph(b, h) != first {
		b.Fatal("up/down did not scroll the visible text in both directions")
	}
	down := true
	b.ReportAllocs()
	for b.Loop() {
		key := "up"
		if down {
			key = "down"
		}
		pressTextAreaBenchmarkKey(b, h, key)
		down = !down
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// textAreaBenchmarkVisibleGlyph reads the first glyph with a baseline in
// the one-row viewport from the scene shared by both revisions.
func textAreaBenchmarkVisibleGlyph(b *testing.B, h *Headless) scene.GlyphKey {
	b.Helper()
	var key scene.GlyphKey
	var found bool
	h.do(func() {
		frame := h.w.presented
		viewport := frame.byID.get(textArea5000ID).paddingBox()
		for _, glyph := range frame.scene.Glyphs {
			if viewport.Contains(Point{X: glyph.X, Y: glyph.Y}) {
				key, found = glyph.Key, true
				return
			}
		}
	})
	if !found {
		b.Fatal("no visible glyph in the text area")
	}
	return key
}
