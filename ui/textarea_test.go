package ui

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/text"
)

func TestTextAreaScrollHorizontalHangingSpaces(t *testing.T) {
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	const width = 60
	for _, prefix := range []string{"A", "א"} {
		s := prefix + strings.Repeat(" ", 40)
		blk := fs.NewBlocks(s, nil, text.Style{Size: 16}, text.LayoutOptions{MaxWidth: width})
		p, _, _ := blk.Paragraph(0)
		line := &p.Lines[0]
		if blk.LineCount() != 1 || line.Width >= width || line.RightToLeft != (prefix == "א") {
			t.Fatalf("%q: unexpected hanging-space layout: %+v", prefix, line)
		}
		var ed editState
		for _, caret := range []int{len(s), len(s) - 5, 0} {
			cx, _ := blk.Caret(caret, text.AffinityStrong, startShift(width))
			ed.keepCaretVisible(blk, caret, text.AffinityStrong, width)
			if x := cx - ed.scrollX; x < 0 || x > width {
				t.Errorf("%q at %d: caret x=%v outside viewport after scroll %v", prefix, caret, x, ed.scrollX)
			}
		}
		if ed.scrollX != 0 {
			t.Errorf("%q: returning to the start left scroll %v", prefix, ed.scrollX)
		}
	}
}
