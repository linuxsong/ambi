package text

import (
	"image"
	"runtime"
	"testing"
)

func testFaceByID(fs *FontSystem, id uint32) *faceRec {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if id == 0 || int(id) > len(fs.faces) {
		return nil
	}
	return fs.faces[id-1]
}

func rectWidth(m *image.Alpha) int {
	if m == nil {
		return 0
	}
	return m.Rect.Dx()
}

func TestBundledGoFontsAndSynthesis(t *testing.T) {
	fs := newGoFS(t)
	if runtime.GOOS == "js" {
		if len(fs.goSans) != 1 || len(fs.goSansI) != 0 || len(fs.goMono) != 1 || len(fs.goMonoI) != 0 {
			t.Fatalf("js GoFonts = sans:%d sansI:%d mono:%d monoI:%d, want 1/0/1/0",
				len(fs.goSans), len(fs.goSansI), len(fs.goMono), len(fs.goMonoI))
		}
	} else {
		if len(fs.goSans) != 2 || len(fs.goSansI) != 2 || len(fs.goMono) != 2 || len(fs.goMonoI) != 2 {
			t.Fatalf("non-js GoFonts = sans:%d sansI:%d mono:%d monoI:%d, want 2/2/2/2",
				len(fs.goSans), len(fs.goSansI), len(fs.goMono), len(fs.goMonoI))
		}
	}

	for _, mono := range []bool{false, true} {
		wantPath := "go:Go"
		if mono {
			wantPath = "go:Go Mono"
		}
		seen := make(map[uint32]bool, 4)
		var regMaskW int
		for _, tc := range []struct {
			name   string
			weight Weight
			italic bool
		}{
			{"regular", WeightRegular, false},
			{"bold", WeightBold, false},
			{"italic", WeightRegular, true},
			{"bold_italic", WeightBold, true},
		} {
			st := Style{Size: 20, Weight: tc.weight, Italic: tc.italic, Mono: mono}
			p := fs.Layout("H", st, LayoutOptions{})
			if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
				t.Fatalf("mono=%v %s: unexpected layout %+v", mono, tc.name, p)
			}
			g := p.Lines[0].Glyphs[0]
			if seen[g.Face] {
				t.Fatalf("mono=%v %s: reused face ID %d", mono, tc.name, g.Face)
			}
			seen[g.Face] = true

			mask, _, _, ok := fs.RasterizeGlyph(sceneKey(g, 20))
			if !ok || mask == nil || mask.Rect.Empty() {
				t.Fatalf("mono=%v %s: glyph failed to rasterize (ok=%v)", mono, tc.name, ok)
			}
			if tc.name == "regular" {
				regMaskW = mask.Rect.Dx()
			}
			if runtime.GOOS == "js" {
				rec := testFaceByID(fs, g.Face)
				wantBold := tc.weight >= WeightSemiBold
				if rec == nil || rec.path != wantPath || rec.oblique != tc.italic || rec.syntheticBold != wantBold {
					t.Fatalf("mono=%v %s: face %+v, want path=%q oblique=%v synthBold=%v",
						mono, tc.name, rec, wantPath, tc.italic, wantBold)
				}
				if tc.name == "bold" && mask.Rect.Dx() <= regMaskW {
					t.Fatalf("mono=%v bold mask width %d <= regular %d", mono, mask.Rect.Dx(), regMaskW)
				}
			}
		}
	}
}
