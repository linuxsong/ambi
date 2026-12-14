package ui

import (
	"strings"
	"testing"
)

// Glyphs of lines scrolled out of a clipping box are not added to the scene.
func TestGlyphsOutsideClipAreCulled(t *testing.T) {
	long := strings.Repeat("line of text\n", 500)
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().Child(Div().ID("box").Height(100).OverflowYScroll().Child(Text(long)))
	}), HeadlessOptions{})
	defer h.Close()
	var n int
	h.do(func() { n = len(h.w.presented.scene.Glyphs) })
	// About 100px of 14-16px lines plus the cull margin: far below 500*10.
	if n == 0 || n > 150 {
		t.Fatalf("scene has %d glyphs, want only the visible lines'", n)
	}
	if err := h.Scroll("box", 3000); err != nil {
		t.Fatal(err)
	}
	h.do(func() { n = len(h.w.presented.scene.Glyphs) })
	if n == 0 || n > 150 {
		t.Fatalf("after scrolling: %d glyphs", n)
	}
}
