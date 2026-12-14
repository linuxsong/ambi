//go:build darwin && !ios && arm64

package text

import (
	"os"
	"testing"
)

type ctBenchTarget struct {
	name string
	ct   *ctFace
}

func resolveCoreTextBenchTargets(b *testing.B) []ctBenchTarget {
	b.Helper()
	if !coreTextAvailable() {
		b.Skip("CoreText is not available")
	}
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		b.Fatal(err)
	}
	defer fs.Close()

	var targets []ctBenchTarget
	addRec := func(name string, r *faceRec) {
		if r == nil || r.path == "" {
			return
		}
		ct, err := newCTFace(r.path, r.index, r.variable, r.wght, r.opszValue(), r.oblique)
		if err != nil {
			b.Fatalf("newCTFace(%s): %v", name, err)
		}
		targets = append(targets, ctBenchTarget{name: name, ct: ct})
	}

	// 1. System UI font (SFNS.ttf)
	addRec("SFNS", fs.sans.pick(WeightRegular))

	// 2. CJK fallback (.PingFang UI SC)
	if p := fs.Layout("中文", Style{Size: 16}, LayoutOptions{}); len(p.Lines) > 0 && len(p.Lines[0].Glyphs) > 0 {
		g := p.Lines[0].Glyphs[0]
		addRec("PingFang", fs.faces[g.Face-1])
	}

	// 3. Arabic fallback (.SF Arabic)
	if p := fs.Layout("العربية", Style{Size: 16}, LayoutOptions{}); len(p.Lines) > 0 && len(p.Lines[0].Glyphs) > 0 {
		g := p.Lines[0].Glyphs[0]
		addRec("SFArabic", fs.faces[g.Face-1])
	}

	// 4. Color emoji (.Apple Color Emoji UI, 13-subtable morx)
	if len(fs.emoji) > 0 {
		addRec("AppleColorEmoji", fs.emoji[0])
	}

	// 5. Classic multi-face system TTC (HelveticaNeue.ttc)
	const helvPath = "/System/Library/Fonts/HelveticaNeue.ttc"
	if _, err := os.Stat(helvPath); err == nil {
		if ct, err := newCTFace(helvPath, 0, false, 0, textOpticalSize, false); err == nil {
			targets = append(targets, ctBenchTarget{name: "HelveticaNeue", ct: ct})
		}
	}

	b.Cleanup(func() {
		for _, t := range targets {
			t.ct.close()
		}
	})
	return targets
}

// BenchmarkCoreTextShapingFontCold measures the cold parse cost of ctFace.shapingFont
// across real macOS system fonts (SFNS, PingFang, SFArabic, AppleColorEmoji, HelveticaNeue),
// per ADR-053 §7.2 step 1.
func BenchmarkCoreTextShapingFontCold(b *testing.B) {
	targets := resolveCoreTextBenchTargets(b)
	for _, tgt := range targets {
		b.Run(tgt.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				ft, err := tgt.ct.shapingFont()
				if err != nil || ft == nil {
					b.Fatalf("shapingFont(%s): %v", tgt.name, err)
				}
			}
		})
	}
}

// BenchmarkCoreTextFallbackColdShape measures end-to-end first-time fallback
// font resolution, loading, and shaping on a fresh FontSystem for CJK, Arabic,
// and Emoji text (ADR-053 §4).
func BenchmarkCoreTextFallbackColdShape(b *testing.B) {
	if !coreTextAvailable() {
		b.Skip("CoreText is not available")
	}
	cases := []struct {
		name string
		text string
	}{
		{"CJK", "中文"},
		{"Arabic", "العربية"},
		{"Emoji", "😀👍🏽👨\u200d👩\u200d👧"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				fs, err := NewFontSystem(Options{System: true})
				if err != nil {
					b.Fatal(err)
				}
				_ = fs.Layout("ASCII", Style{Size: 16}, LayoutOptions{})
				b.StartTimer()

				p := fs.Layout(tc.text, Style{Size: 16}, LayoutOptions{})

				b.StopTimer()
				fs.Close()
				if len(p.Lines) == 0 || len(p.Lines[0].Glyphs) == 0 {
					b.Fatalf("empty layout for %q", tc.text)
				}
			}
		})
	}
}
