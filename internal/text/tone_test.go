package text

import "testing"

func TestGlyphToneLUTInvariants(t *testing.T) {
	for tone := range glyphToneCount {
		lut := &glyphToneLUTs[tone]
		if lut[0] != 0 || lut[255] != 255 {
			t.Fatalf("tone %d endpoints = (%d, %d), want (0, 255)", tone, lut[0], lut[255])
		}
		for a := range 256 {
			if tone == 0 && lut[a] != uint8(a) {
				t.Fatalf("tone 0 not identity at %d: got %d", a, lut[a])
			}
			if a > 0 && lut[a] < lut[a-1] {
				t.Fatalf("tone %d not monotonic at %d: %d < %d", tone, a, lut[a], lut[a-1])
			}
			if tone > 0 && lut[a] < glyphToneLUTs[tone-1][a] {
				t.Fatalf("tone %d < tone %d at %d: %d < %d", tone, tone-1, a, lut[a], glyphToneLUTs[tone-1][a])
			}
		}
	}
	// Tone 3 must strictly lift mid-range coverage (e.g. 128).
	if glyphToneLUTs[3][128] <= 128 {
		t.Fatalf("tone 3 did not lift mid gray 128: got %d", glyphToneLUTs[3][128])
	}

	orig := []byte{0, 16, 64, 128, 191, 255}
	id := append([]byte(nil), orig...)
	applyGlyphTone(id, 0)
	for i := range orig {
		if id[i] != orig[i] {
			t.Fatalf("applyGlyphTone(0) mutated index %d: %d -> %d", i, orig[i], id[i])
		}
	}
	bright := append([]byte(nil), orig...)
	applyGlyphTone(bright, 3)
	clamped := append([]byte(nil), orig...)
	applyGlyphTone(clamped, 99)
	for i := range orig {
		if bright[i] != glyphToneLUTs[3][orig[i]] {
			t.Fatalf("applyGlyphTone(3)[%d] = %d, want %d", i, bright[i], glyphToneLUTs[3][orig[i]])
		}
		if clamped[i] != bright[i] {
			t.Fatalf("applyGlyphTone(99) did not clamp to tone 3 at %d: %d != %d", i, clamped[i], bright[i])
		}
	}
}
