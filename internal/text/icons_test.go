package text

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestIconsRasterize(t *testing.T) {
	if got := int(iconCount - 1); got != 126 {
		t.Fatalf("built-in icon count = %d, want 126", got)
	}
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for ic := IconCheck; ic < iconCount; ic++ {
		for _, size := range []float32{12, 16, 24, 32} {
			m, ox, oy, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(ic), Size: size})
			if !ok || ox != 0 || oy != 0 {
				t.Fatalf("icon %d size %v: ok=%v offset %d,%d", ic, size, ok, ox, oy)
			}
			ink, solid := 0, 0
			for _, a := range m.Pix {
				if a > 0 {
					ink++
				}
				// A 1 px stroke at 12 and 16 px covers no pixel fully
				// unless it runs along a pixel row or column, so solid
				// means alpha >= 200 as in TestIconsSeverityDistinguishable.
				if a >= 200 {
					solid++
				}
			}
			// Some ink, solid stroke cores, and far from filling the square.
			if ink == 0 || solid == 0 || ink > len(m.Pix)*2/3 {
				t.Errorf("icon %d size %v: %d inked, %d solid of %d", ic, size, ink, solid, len(m.Pix))
			}
		}
	}
	// The search icon's ring has a hole.
	m, _, _, _ := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(IconSearch), Size: 48})
	if a := m.AlphaAt(22, 22).A; a != 0 {
		t.Errorf("search ring center alpha %d", a)
	}
	if a := m.AlphaAt(22, 6).A; a != 255 {
		t.Errorf("search ring stroke alpha %d", a)
	}
	// Severity icons have distinct silhouettes and separated inner marks.
	info, _, _, _ := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(IconInfo), Size: 48})
	if info.AlphaAt(24, 4).A != 255 || info.AlphaAt(24, 16).A != 255 || info.AlphaAt(24, 28).A != 255 ||
		info.AlphaAt(24, 20).A != 0 || info.AlphaAt(12, 24).A != 0 {
		t.Errorf("info icon shape mismatch: ring=%d dot=%d stem=%d gap=%d interior=%d",
			info.AlphaAt(24, 4).A, info.AlphaAt(24, 16).A, info.AlphaAt(24, 28).A,
			info.AlphaAt(24, 20).A, info.AlphaAt(12, 24).A)
	}
	warn, _, _, _ := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(IconTriangleExclamationPoint), Size: 48})
	if warn.AlphaAt(24, 40).A != 255 || warn.AlphaAt(24, 24).A != 255 || warn.AlphaAt(24, 34).A != 255 ||
		warn.AlphaAt(24, 31).A != 0 || warn.AlphaAt(4, 8).A != 0 {
		t.Errorf("warning icon shape mismatch: base=%d stem=%d dot=%d gap=%d corner=%d",
			warn.AlphaAt(24, 40).A, warn.AlphaAt(24, 24).A, warn.AlphaAt(24, 34).A,
			warn.AlphaAt(24, 31).A, warn.AlphaAt(4, 8).A)
	}
	errIcon, _, _, _ := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(IconOctagonX), Size: 48})
	if errIcon.AlphaAt(24, 4).A != 255 || errIcon.AlphaAt(24, 24).A != 255 ||
		errIcon.AlphaAt(24, 12).A != 0 || errIcon.AlphaAt(4, 4).A != 0 {
		t.Errorf("error icon shape mismatch: border=%d cross=%d gap=%d corner=%d",
			errIcon.AlphaAt(24, 4).A, errIcon.AlphaAt(24, 24).A,
			errIcon.AlphaAt(24, 12).A, errIcon.AlphaAt(4, 4).A)
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(iconCount), Size: 16}); ok {
		t.Error("unknown icon rasterized")
	}
}

// TestIconsBaselineFingerprints locks the pixel hashes of the original 20
// built-in icons across 1x (16px), 1.5x (24px) and 2x (32px) scales so icon
// additions and arc/quad support cannot regress existing icons.
func TestIconsBaselineFingerprints(t *testing.T) {
	want := []struct {
		icon Icon
		hash string
	}{
		{IconCheck, "933e5310257a834b"},
		{IconChevronDown, "7386bf0eb74a0b81"},
		{IconChevronUp, "8e83e483d0cc1e1e"},
		{IconChevronLeft, "21d00b71e4abed95"},
		{IconChevronRight, "7efccb2837e33ba7"},
		{IconX, "4d7b776366ba3fa4"},
		{IconPlus, "133c897b29590d22"},
		{IconMinus, "c311685a0a130099"},
		{IconSearch, "993ace342e668c9e"},
		{IconTrash, "d505c17760835a84"},
		{IconPencil, "9732c81b482472d5"},
		{IconGripVertical, "65f033edc98fed14"},
		{IconEllipsis, "db7698516e68b9af"},
		{IconMenu, "a50b6a0800f7ec83"},
		{IconFolder, "542a7f2567b44ddf"},
		{IconFile, "ee52f1ac06db5f1f"},
		{IconCalendar, "5ab507e68db01c2f"},
		{IconInfo, "b48d4677ea9caa1b"},
		{IconTriangleExclamationPoint, "20f2fdbcb2aad032"},
		{IconOctagonX, "ea612e228d6fcf9e"},
	}
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range want {
		h := sha256.New()
		for _, size := range []float32{16, 24, 32} {
			m, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: IconFace, Glyph: uint32(tc.icon), Size: size})
			if !ok {
				t.Fatalf("icon %d size %v failed to rasterize", tc.icon, size)
			}
			h.Write(m.Pix)
		}
		if got := hex.EncodeToString(h.Sum(nil))[:16]; got != tc.hash {
			t.Errorf("baseline icon %d fingerprint = %s, want %s", tc.icon, got, tc.hash)
		}
	}
}

// TestIconsDistinctFingerprints checks that all 126 built-in icons produce
// non-empty coverage and pairwise distinct pixel masks at 1x (16px), 1.5x
// (24px), and 2x (32px).
func TestIconsDistinctFingerprints(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []float32{16, 24, 32} {
		seen := make(map[[32]byte]Icon, iconCount)
		for ic := IconCheck; ic < iconCount; ic++ {
			m, ox, oy, ok := fs.RasterizeGlyph(IconGlyphKey(ic, size, false))
			if !ok || ox != 0 || oy != 0 {
				t.Fatalf("icon %d size %v: ok=%v offset=%d,%d", ic, size, ok, ox, oy)
			}
			ink := 0
			for _, a := range m.Pix {
				if a > 0 {
					ink++
				}
			}
			if ink == 0 {
				t.Errorf("icon %d size %v has empty mask", ic, size)
			}
			sum := sha256.Sum256(m.Pix)
			if prev, dup := seen[sum]; dup {
				t.Errorf("size %v: icon %d has identical mask to icon %d", size, ic, prev)
			}
			seen[sum] = ic
		}
	}
}

func TestMirroredIconRasters(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	pairs := []struct {
		name        string
		right, left Icon
	}{
		{"chevron", IconChevronRight, IconChevronLeft},
		{"arrow", IconArrowRight, IconArrowLeft},
		{"chevrons", IconChevronsRight, IconChevronsLeft},
		{"redo-undo", IconRedo2, IconUndo2},
	}
	diff := func(a, b []uint8) int {
		total := 0
		for i, x := range a {
			lo, hi := min(x, b[i]), max(x, b[i])
			total += int(hi - lo)
		}
		return total
	}
	for _, tc := range pairs {
		for _, phase := range []uint8{0, 1, 3} {
			right := IconGlyphKey(tc.right, 24, false)
			left := IconGlyphKey(tc.left, 24, false)
			mirrored := IconGlyphKey(tc.right, 24, true)
			right.SubX, left.SubX, mirrored.SubX = phase, phase, phase
			r, _, _, rok := fs.RasterizeGlyph(right)
			l, _, _, lok := fs.RasterizeGlyph(left)
			m, _, _, mok := fs.RasterizeGlyph(mirrored)
			if !rok || !lok || !mok || r.Bounds() != m.Bounds() || l.Bounds() != m.Bounds() {
				t.Fatalf("%s phase %d: invalid masks", tc.name, phase)
			}
			if mirrorError, originalError := diff(m.Pix, l.Pix), diff(m.Pix, r.Pix); mirrorError > 100 || originalError < 1000 {
				t.Errorf("%s phase %d: mirrored raster differs from left by %d and right by %d", tc.name, phase, mirrorError, originalError)
			}
		}
	}
}

func BenchmarkIconBuiltInRasterize(b *testing.B) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		size float32
	}{
		{"1x", 16},
		{"1.5x", 24},
		{"2x", 32},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for ic := IconCheck; ic < iconCount; ic++ {
					if _, _, _, ok := fs.RasterizeGlyph(IconGlyphKey(ic, tc.size, false)); !ok {
						b.Fatalf("icon %d size %v failed", ic, tc.size)
					}
				}
			}
		})
	}
}

func TestIconsSeverityDistinguishable(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	icons := []struct {
		name string
		icon Icon
	}{
		{"IconInfo", IconInfo},
		{"IconCheck", IconCheck},
		{"IconTriangleExclamationPoint", IconTriangleExclamationPoint},
		{"IconOctagonX", IconOctagonX},
	}
	for _, size := range []float32{16, 32} {
		dim := int(size) + 1
		masks := make([][]uint8, len(icons))
		for i, tc := range icons {
			m, ox, oy, ok := fs.RasterizeGlyph(IconGlyphKey(tc.icon, size, false))
			if !ok || ox != 0 || oy != 0 || m.Rect.Dx() != dim || m.Rect.Dy() != dim {
				t.Fatalf("%s size %v: ok=%v offset=%d,%d bounds=%v", tc.name, size, ok, ox, oy, m.Rect)
			}
			ink, solid := 0, 0
			for _, a := range m.Pix {
				if a > 0 {
					ink++
				}
				if a >= 200 {
					solid++
				}
			}
			ratio := float64(ink) / float64(len(m.Pix))
			if ratio < 0.06 || ratio > 0.55 || solid == 0 {
				t.Errorf("%s size %v: inkRatio=%.3f solid=%d (want ink in [0.06,0.55] and solid>0)", tc.name, size, ratio, solid)
			}
			if size == 32 {
				for x := range dim {
					if m.AlphaAt(x, 0).A == 255 || m.AlphaAt(x, dim-1).A == 255 {
						t.Errorf("%s size 32 clipped vertically at x=%d (top=%d bottom=%d)", tc.name, x, m.AlphaAt(x, 0).A, m.AlphaAt(x, dim-1).A)
						break
					}
				}
				for y := range dim {
					if m.AlphaAt(0, y).A == 255 || m.AlphaAt(dim-1, y).A == 255 {
						t.Errorf("%s size 32 clipped horizontally at y=%d (left=%d right=%d)", tc.name, y, m.AlphaAt(0, y).A, m.AlphaAt(dim-1, y).A)
						break
					}
				}
			}
			masks[i] = m.Pix
		}
		minFullDist := 0.25
		if size == 32 {
			minFullDist = 0.35
		}
		for i := range icons {
			for j := i + 1; j < len(icons); j++ {
				diffSum, unionCount := 0, 0
				a, b := masks[i], masks[j]
				for k := range a {
					if a[k] > 0 || b[k] > 0 {
						unionCount++
					}
					if a[k] > b[k] {
						diffSum += int(a[k] - b[k])
					} else {
						diffSum += int(b[k] - a[k])
					}
				}
				dist := float64(diffSum) / (255.0 * float64(unionCount))
				if dist < minFullDist {
					t.Errorf("size %v: %s vs %s alpha Jaccard distance = %.3f < %.2f", size, icons[i].name, icons[j].name, dist, minFullDist)
				}
			}
		}
		// Inner symbol region (excluding shared outer circle/octagon ring): Info stem+dot vs Error cross.
		lo := int(math.Ceil(float64(size) * 7.5 / 24.0))
		hi := int(math.Floor(float64(size) * 16.5 / 24.0))
		innerDiff, innerUnion := 0, 0
		infoMask, errMask := masks[0], masks[3]
		for y := lo; y <= hi; y++ {
			for x := lo; x <= hi; x++ {
				k := y*dim + x
				a, b := infoMask[k], errMask[k]
				if a > 0 || b > 0 {
					innerUnion++
				}
				if a > b {
					innerDiff += int(a - b)
				} else {
					innerDiff += int(b - a)
				}
			}
		}
		if innerUnion == 0 || float64(innerDiff)/(255.0*float64(innerUnion)) < 0.50 {
			t.Errorf("size %v: IconInfo vs IconOctagonX center region (%d..%d) distance = %.3f (union=%d), want >= 0.50",
				size, lo, hi, float64(innerDiff)/(255.0*float64(max(1, innerUnion))), innerUnion)
		}
	}
}
