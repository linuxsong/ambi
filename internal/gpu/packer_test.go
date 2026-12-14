//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"testing"
)

func TestShelfPackerNoOverlap(t *testing.T) {
	p := newShelfPacker(64, 64)
	var placed []image.Rectangle
	sizes := [][2]int{{10, 12}, {5, 5}, {20, 12}, {7, 3}, {30, 30}, {12, 11}, {3, 12}, {9, 9}, {9, 9}, {9, 9}}
	for _, s := range sizes {
		x, y, ok := p.alloc(s[0], s[1])
		if !ok {
			t.Fatalf("alloc %v failed", s)
		}
		r := image.Rect(x, y, x+s[0], y+s[1])
		if !r.In(image.Rect(0, 0, 64, 64)) {
			t.Fatalf("alloc %v -> %v outside the area", s, r)
		}
		for _, o := range placed {
			if r.Overlaps(o) {
				t.Fatalf("alloc %v -> %v overlaps %v", s, r, o)
			}
		}
		placed = append(placed, r)
	}
}

func TestShelfPackerFullAndGrow(t *testing.T) {
	p := newShelfPacker(16, 16)
	if _, _, ok := p.alloc(17, 1); ok {
		t.Fatal("rectangle wider than the area was accepted")
	}
	if _, _, ok := p.alloc(0, 4); ok {
		t.Fatal("empty rectangle was accepted")
	}
	var first [2]int
	n := 0
	for {
		x, y, ok := p.alloc(8, 8)
		if !ok {
			break
		}
		if n == 0 {
			first = [2]int{x, y}
		}
		n++
	}
	if n != 4 {
		t.Fatalf("16x16 area holds %d 8x8 cells, want 4", n)
	}
	p.grow(32, 32)
	// Existing shelves extend to the new width, and new shelves fit below.
	for i := 0; i < 12; i++ {
		x, y, ok := p.alloc(8, 8)
		if !ok {
			t.Fatalf("alloc %d after grow failed", i)
		}
		if x < 16 && y < 16 {
			t.Fatalf("alloc after grow reused occupied space at %d,%d", x, y)
		}
	}
	if _, _, ok := p.alloc(8, 8); ok {
		t.Fatal("32x32 area accepted a 17th 8x8 cell")
	}
	p.reset()
	if x, y, ok := p.alloc(8, 8); !ok || [2]int{x, y} != first {
		t.Fatalf("after reset alloc = %d,%d,%v, want %v", x, y, ok, first)
	}
}

func TestShelfPackerAvoidsWastingTallShelves(t *testing.T) {
	p := newShelfPacker(64, 64)
	p.alloc(4, 40) // tall shelf at y=0
	if _, y, _ := p.alloc(4, 4); y == 0 {
		t.Fatal("short rectangle placed on the tall shelf while space remains below")
	}
	// Fill every short shelf and the space below; then the tall shelf is
	// used rather than failing.
	if _, _, ok := p.alloc(60, 4); !ok {
		t.Fatal("alloc 60x4 failed")
	}
	for {
		if _, _, ok := p.alloc(64, 4); !ok {
			break
		}
	}
	if _, y, ok := p.alloc(4, 4); !ok || y != 0 {
		t.Fatalf("alloc = y %d ok %v, want the tall shelf", y, ok)
	}
}
