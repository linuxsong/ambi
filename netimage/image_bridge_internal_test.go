package netimage

import (
	"image"
	"runtime"
	"testing"
)

func TestBuildImageDataCanonicalGuard(t *testing.T) {
	// 1. Canonical exact-capacity *image.RGBA transfers zero-copy into core.NewImageFromRGBA.
	const dim = 512 // 512 * 512 * 4 = 1 MiB pixel buffer
	rgba := image.NewRGBA(image.Rect(0, 0, dim, dim))

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := buildImageData(rgba)
	runtime.ReadMemStats(&after)

	if got == nil {
		t.Fatal("buildImageData returned nil")
	}
	w, h := got.Size()
	if w != dim || h != dim {
		t.Fatalf("Size() = (%d, %d), want (%d, %d)", w, h, dim, dim)
	}
	// Codex P1-6: verify zero full-image pixel allocation (1 MiB image must allocate << 1 MiB).
	if allocDelta := after.TotalAlloc - before.TotalAlloc; allocDelta >= 256<<10 {
		t.Fatalf("buildImageData allocated %d bytes for %d-byte pixel buffer (expected zero-copy)", allocDelta, len(rgba.Pix))
	}

	// 2. All non-canonical inputs panic deterministically.
	panicCases := []struct {
		name string
		in   *image.RGBA
	}{
		{"nil", nil},
		{
			"non_zero_min",
			&image.RGBA{Pix: make([]byte, 16), Stride: 8, Rect: image.Rect(1, 1, 3, 3)},
		},
		{
			"empty_bounds",
			&image.RGBA{Pix: nil, Stride: 0, Rect: image.Rect(0, 0, 0, 0)},
		},
		{
			"non_canonical_stride",
			&image.RGBA{Pix: make([]byte, 32), Stride: 16, Rect: image.Rect(0, 0, 2, 2)},
		},
		{
			"short_pix_len",
			&image.RGBA{Pix: make([]byte, 12), Stride: 8, Rect: image.Rect(0, 0, 2, 2)},
		},
		{
			"excess_pix_cap",
			&image.RGBA{Pix: make([]byte, 16, 32), Stride: 8, Rect: image.Rect(0, 0, 2, 2)},
		},
	}

	for _, tc := range panicCases {
		t.Run(tc.name, func(t *testing.T) {
			var panicked bool
			func() {
				defer func() { panicked = recover() != nil }()
				_ = buildImageData(tc.in)
			}()
			if !panicked {
				t.Fatalf("buildImageData(%s) did not panic", tc.name)
			}
		})
	}
}

func TestCloneImageDataHandleIsolation(t *testing.T) {
	if got := cloneImageDataHandle(nil); got != nil {
		t.Fatalf("cloneImageDataHandle(nil) = %v, want nil", got)
	}

	canonical := buildImageData(image.NewRGBA(image.Rect(0, 0, 4, 3)))
	h1 := cloneImageDataHandle(canonical)
	h2 := cloneImageDataHandle(canonical)

	if h1 == nil || h2 == nil {
		t.Fatal("cloneImageDataHandle returned nil")
	}
	if h1 == canonical || h2 == canonical || h1 == h2 {
		t.Fatalf("handles must be distinct pointers: canonical=%p h1=%p h2=%p", canonical, h1, h2)
	}
	w1, ht1 := h1.Size()
	w2, ht2 := h2.Size()
	if w1 != 4 || ht1 != 3 || w2 != 4 || ht2 != 3 {
		t.Fatalf("sizes = (%dx%d, %dx%d), want 4x3", w1, ht1, w2, ht2)
	}
}
