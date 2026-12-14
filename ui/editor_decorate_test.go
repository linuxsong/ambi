package ui

import (
	"slices"
	"testing"
)

func TestDecorationSweepNested(t *testing.T) {
	const n = 4096
	ds := make([]Decoration, n)
	for i := range ds {
		ds[i] = Decorate(i, 2*n-i).TextColor(RGB(uint32(i))).FontWeight(Weight(100 + i%800)).
			Italic().Underline().Strikethrough()
	}
	got, reads := sweepDecorations(ds)
	// Two events per input, at most two winners per segment and one
	// expired entry per input per property, regardless of nesting depth.
	if reads > 2*n+2*len(got)+2*n {
		t.Fatalf("%d property reads for %d nested decorations", reads, n)
	}
	if len(got) != 2*n-1 || got[n-1] != ds[n-1] {
		t.Fatalf("got %d segments, want %d with the innermost decoration intact", len(got), 2*n-1)
	}
	for i, d := range ds[:n-1] {
		left, right := d, d
		left.end, right.start = d.start+1, d.end-1
		if got[i] != left || got[len(got)-1-i] != right {
			t.Fatalf("layer %d: got %+v and %+v, want %+v and %+v", i, got[i], got[len(got)-1-i], left, right)
		}
	}
}

func TestDecorationSweepUnsorted(t *testing.T) {
	red, blue, green := RGB(0xff0000), RGB(0x0000ff), RGB(0x00ff00)
	ds := []Decoration{
		Decorate(2, 12).TextColor(red).Bold(),
		Decorate(6, 10).TextColor(blue).FontWeight(Light).Underline(),
		Decorate(4, 8).Italic().Underline().FontWeight(Medium),
		Decorate(0, 7).TextColor(green).Strikethrough(),
		Decorate(8, 11).Strikethrough(),
		Decorate(12, 13),
	}
	want := []Decoration{
		Decorate(0, 2).TextColor(green).Strikethrough(),
		Decorate(2, 4).TextColor(green).Bold().Strikethrough(),
		Decorate(4, 6).TextColor(green).FontWeight(Medium).Italic().Underline().Strikethrough(),
		Decorate(6, 7).TextColor(green).FontWeight(Medium).Italic().Underline().Strikethrough(),
		Decorate(7, 8).TextColor(blue).FontWeight(Medium).Italic().Underline(),
		Decorate(8, 10).TextColor(blue).FontWeight(Light).Underline().Strikethrough(),
		Decorate(10, 11).TextColor(red).Bold().Strikethrough(),
		Decorate(11, 12).TextColor(red).Bold(),
		Decorate(12, 13),
	}
	if got := decorationSegments(ds); !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
