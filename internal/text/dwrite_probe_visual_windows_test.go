//go:build windows && dwrite_probe

package text

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/vector"
	"golang.org/x/sys/windows"
)

type probeBoundSummary struct {
	Label      string  `json:"label"`
	Texture    string  `json:"texture"`
	Samples    int     `json:"samples"`
	DLeftMin   int     `json:"d_left_min"`
	DLeftMax   int     `json:"d_left_max"`
	DLeftP99   int     `json:"d_left_p99"`
	DRightMin  int     `json:"d_right_min"`
	DRightMax  int     `json:"d_right_max"`
	DRightP99  int     `json:"d_right_p99"`
	DTopMin    int     `json:"d_top_min"`
	DTopMax    int     `json:"d_top_max"`
	DTopP99    int     `json:"d_top_p99"`
	DBottomMin int     `json:"d_bottom_min"`
	DBottomMax int     `json:"d_bottom_max"`
	DBottomP99 int     `json:"d_bottom_p99"`
	VertGT1    int     `json:"vert_gt_1px"`
	VertGT2    int     `json:"vert_gt_2px"`
	HorizGT1   int     `json:"horiz_gt_1px"`
	HorizGT2   int     `json:"horiz_gt_2px"`
	DesignDiff float64 `json:"max_design_extents_diff_fu"`
}

type probeCoverageRow struct {
	DPI      int     `json:"dpi_pct"`
	Theme    string  `json:"theme"`
	Font     string  `json:"font"`
	Size     float64 `json:"size"`
	Col1Sum  int64   `json:"col1_vector_cov"`
	Col2Sum  int64   `json:"col2_a1x1_raw_cov"`
	Col3Sum  int64   `json:"col3_ct3x1_avg_cov"`
	Col4Sum  int64   `json:"col4_dual_gamma_cov"`
	PNGFile  string  `json:"png_file"`
	NotDefCt int     `json:"notdef_count"`
}

type probeVisualReport struct {
	Arch       string              `json:"arch"`
	WinBuild   uint32              `json:"win_build"`
	Timestamp  string              `json:"timestamp"`
	Gamma      float64             `json:"gamma"`
	Bounds     []probeBoundSummary `json:"bounds"`
	Coverage   []probeCoverageRow  `json:"coverage"`
	ZoomFiles  []string            `json:"zoom_files"`
	MonoChosen string              `json:"mono_chosen"`
}

type probeBoundAcc struct {
	dLeft, dRight, dTop, dBottom []int
	vertGT1, vertGT2             int
	horizGT1, horizGT2           int
	maxDesignDiff                float64
}

func (a *probeBoundAcc) add(ub box, hb dwRect) {
	// Positive delta means hinted mask extends OUTSIDE unhinted glyph box.
	dl := ub.x0 - int(hb.left)
	dr := int(hb.right) - ub.x1
	dt := ub.y0 - int(hb.top)
	db := int(hb.bottom) - ub.y1
	a.dLeft = append(a.dLeft, dl)
	a.dRight = append(a.dRight, dr)
	a.dTop = append(a.dTop, dt)
	a.dBottom = append(a.dBottom, db)
	if dt > 1 || db > 1 {
		a.vertGT1++
	}
	if dt > 2 || db > 2 {
		a.vertGT2++
	}
	if dl > 1 || dr > 1 {
		a.horizGT1++
	}
	if dl > 2 || dr > 2 {
		a.horizGT2++
	}
}

func probeSliceStats(vals []int) (lo, hi, p99 int) {
	if len(vals) == 0 {
		return 0, 0, 0
	}
	s := slices.Clone(vals)
	slices.Sort(s)
	lo = s[0]
	hi = s[len(s)-1]
	idx := int(math.Ceil(0.99*float64(len(s)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(s) {
		idx = len(s) - 1
	}
	p99 = s[idx]
	return
}

func (a *probeBoundAcc) summarize(label, tex string) probeBoundSummary {
	lMin, lMax, lP99 := probeSliceStats(a.dLeft)
	rMin, rMax, rP99 := probeSliceStats(a.dRight)
	tMin, tMax, tP99 := probeSliceStats(a.dTop)
	bMin, bMax, bP99 := probeSliceStats(a.dBottom)
	return probeBoundSummary{
		Label: label, Texture: tex, Samples: len(a.dLeft),
		DLeftMin: lMin, DLeftMax: lMax, DLeftP99: lP99,
		DRightMin: rMin, DRightMax: rMax, DRightP99: rP99,
		DTopMin: tMin, DTopMax: tMax, DTopP99: tP99,
		DBottomMin: bMin, DBottomMax: bMax, DBottomP99: bP99,
		VertGT1: a.vertGT1, VertGT2: a.vertGT2,
		HorizGT1: a.horizGT1, HorizGT2: a.horizGT2,
		DesignDiff: a.maxDesignDiff,
	}
}

// blendNonSRGB mimics internal/gpu/pipeline.go's fs_glyph + BlendFactorSourceAlpha
// on a non-sRGB RGBA8/BGRA8 render target.
func probeBlendNonSRGB(dst *image.RGBA, x, y int, fg color.RGBA, cov byte) {
	if cov == 0 || !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	a := (float32(fg.A) / 255.0) * (float32(cov) / 255.0)
	inv := 1.0 - a
	off := dst.PixOffset(x, y)
	dst.Pix[off+0] = uint8(math.Round(float64(float32(fg.R)*a + float32(dst.Pix[off+0])*inv)))
	dst.Pix[off+1] = uint8(math.Round(float64(float32(fg.G)*a + float32(dst.Pix[off+1])*inv)))
	dst.Pix[off+2] = uint8(math.Round(float64(float32(fg.B)*a + float32(dst.Pix[off+2])*inv)))
	dst.Pix[off+3] = 255
}

func probeBuildDualGammaLUTs(gamma float64) (darkFG, lightFG [256]byte) {
	invG := 1.0 / gamma
	for i := range 256 {
		c := float64(i) / 255.0
		darkFG[i] = byte(math.Round((1.0 - math.Pow(1.0-c, invG)) * 255.0))
		lightFG[i] = byte(math.Round(math.Pow(c, invG) * 255.0))
	}
	return
}

func probeRasterizeVectorMask(face *font.Face, upem, physSize, shift float64, gid font.GID) (mask []byte, ox, oy, w, h int, ok bool) {
	ext, ok := face.GlyphExtents(gid)
	if !ok {
		return nil, 0, 0, 0, 0, false
	}
	b, ok := glyphBoxFromExtents(ext, upem, false, false, physSize, shift)
	if !ok {
		return nil, 0, 0, 0, 0, false
	}
	w, h = b.x1-b.x0, b.y1-b.y0
	if w <= 0 || h <= 0 || w > maxMask || h > maxMask {
		return nil, 0, 0, 0, 0, false
	}
	outline, ok := face.GlyphDataOutline(gid)
	if !ok || len(outline.Segments) == 0 {
		return nil, 0, 0, 0, 0, false
	}
	s := float32(physSize / upem)
	fOx, dy := float32(shift)-float32(b.x0), float32(b.y0)
	pt := func(p ot.SegmentPoint) (float32, float32) { return p.X*s + fOx, -p.Y*s - dy }
	z := vector.NewRasterizer(w, h)
	open := false
	for _, seg := range outline.Segments {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				z.ClosePath()
			}
			z.MoveTo(pt(seg.Args[0]))
			open = true
		case ot.SegmentOpLineTo:
			z.LineTo(pt(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			z.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			z.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if open {
		z.ClosePath()
	}
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	z.Draw(img, img.Bounds(), image.Opaque, image.Point{})
	return img.Pix, b.x0, b.y0, w, h, true
}

func probeDrawLabel(dst *image.RGBA, labelFont *font.Face, labelUpem float64, x, baselineY int, size float64, fg color.RGBA, text string) {
	hb := harfbuzz.NewFont(labelFont)
	upemI := int32(labelUpem)
	hb.XScale = upemI << 6
	hb.YScale = hb.XScale
	buf := harfbuzz.NewBuffer()
	rs := []rune(text)
	buf.AddRunes(rs, 0, len(rs))
	buf.Props.Direction = harfbuzz.LeftToRight
	buf.Props.Script = language.Latin
	buf.Shape(hb, nil)

	k := size / labelUpem
	pen := 0.0
	for i, g := range buf.Info {
		pos := buf.Pos[i]
		px := float64(x) + pen + float64(pos.XOffset)*k/64.0
		py := float64(baselineY) - float64(pos.YOffset)*k/64.0
		ix := int(math.Floor(px))
		shift := px - float64(ix)
		mask, ox, oy, w, h, ok := probeRasterizeVectorMask(labelFont, labelUpem, size, shift, g.Glyph)
		if ok {
			for my := range h {
				for mx := range w {
					probeBlendNonSRGB(dst, ix+ox+mx, int(math.Round(py))+oy+my, fg, mask[my*w+mx])
				}
			}
		}
		pen += float64(pos.XAdvance) * k / 64.0
	}
}

func probeShapeLine(face *font.Face, upem float64, text string, script language.Script) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition, int) {
	hb := harfbuzz.NewFont(face)
	upemI := int32(upem)
	hb.XScale = upemI << 6
	hb.YScale = hb.XScale
	buf := harfbuzz.NewBuffer()
	rs := []rune(text)
	buf.AddRunes(rs, 0, len(rs))
	buf.Props.Direction = harfbuzz.LeftToRight
	buf.Props.Script = script
	buf.Shape(hb, nil)
	notdef := 0
	for _, g := range buf.Info {
		if g.Glyph == 0 {
			notdef++
		}
	}
	return buf.Info, buf.Pos, notdef
}

func probeMeasureLineWidth(pos []harfbuzz.GlyphPosition, upem, physSize float64) float64 {
	k := physSize / upem
	w := 0.0
	for _, p := range pos {
		w += float64(p.XAdvance) * k / 64.0
	}
	return w
}

func probeFillRect(dst *image.RGBA, r image.Rectangle, c color.RGBA) {
	draw.Draw(dst, r.Intersect(dst.Bounds()), &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func probeUpscaleNearest(src *image.RGBA, crop image.Rectangle, factor int) *image.RGBA {
	crop = crop.Intersect(src.Bounds())
	out := image.NewRGBA(image.Rect(0, 0, crop.Dx()*factor, crop.Dy()*factor))
	for y := range crop.Dy() {
		for x := range crop.Dx() {
			c := src.RGBAAt(crop.Min.X+x, crop.Min.Y+y)
			for dy := range factor {
				for dx := range factor {
					out.SetRGBA(x*factor+dx, y*factor+dy, c)
				}
			}
		}
	}
	return out
}

func probeSavePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func probeWriteVisualArtifact(t *testing.T, rep probeVisualReport) {
	t.Helper()
	dir := os.Getenv("AMBI_VM_ARTIFACTS")
	if dir == "" {
		return
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Logf("marshal visual report: %v", err)
		return
	}
	p := filepath.Join(dir, fmt.Sprintf("dwrite_probe_visual_%s.json", runtime.GOARCH))
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Logf("write %s: %v", p, err)
	}
}

func TestDWriteProbeVisualAndBounds(t *testing.T) {
	const gamma = 1.8
	darkLUT, lightLUT := probeBuildDualGammaLUTs(gamma)

	var rep probeVisualReport
	rep.Arch = runtime.GOARCH
	rep.WinBuild = windows.RtlGetVersion().BuildNumber
	rep.Timestamp = time.Now().Format(time.RFC3339)
	rep.Gamma = gamma

	factory, factory2, err := newProbeFactory()
	if err != nil {
		t.Fatalf("DirectWrite factory init failed: %v", err)
	}
	defer probeComRelease(factory)
	defer probeComRelease(factory2)

	// Load embedded Go Regular for crisp annotation labels.
	labelLoaders, err := ot.NewLoaders(ot.NewSlicedResource(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	labelFT, err := font.NewFont(labelLoaders[0])
	if err != nil {
		t.Fatal(err)
	}
	labelFace := font.NewFace(labelFT)
	labelUpem := float64(labelFT.Upem())

	type fontHandle struct {
		label  string
		file   string
		path   string
		idx    int
		dwFace uintptr
		ft     *font.Font
		face   *font.Face
		upem   float64
	}
	openHandle := func(label, file, family string) (*fontHandle, error) {
		path, idx, ok := probeFindCoreFont(file, family)
		if !ok {
			return nil, fmt.Errorf("%s not found", file)
		}
		dwFace, err := probeOpenFontFile(factory, path, idx)
		if err != nil {
			return nil, err
		}
		f, err := os.Open(path)
		if err != nil {
			probeComRelease(dwFace)
			return nil, err
		}
		ft, _, err := parseSFNTFile(f, path, idx, false)
		f.Close()
		if err != nil {
			probeComRelease(dwFace)
			return nil, err
		}
		upem := float64(ft.Upem())
		if upem <= 0 {
			upem = 1000
		}
		return &fontHandle{
			label: label, file: file, path: path, idx: idx,
			dwFace: dwFace, ft: ft, face: font.NewFace(ft), upem: upem,
		}, nil
	}

	msyh, err := openHandle("msyh", "msyh.ttc", "Microsoft YaHei UI")
	if err != nil {
		t.Fatalf("open msyh.ttc: %v", err)
	}
	defer probeComRelease(msyh.dwFace)

	mono, err := openHandle("mono", "CascadiaMono.ttf", "")
	if err != nil {
		mono, err = openHandle("mono", "consola.ttf", "")
		if err != nil {
			t.Fatalf("open mono font: %v", err)
		}
	}
	defer probeComRelease(mono.dwFace)
	rep.MonoChosen = mono.file

	var extraHandles []*fontHandle
	for _, spec := range []struct {
		label, file, family string
	}{
		{"SegUIVar", "SegUIVar.ttf", ""},
		{"segoeui", "segoeui.ttf", ""},
		{"consola", "consola.ttf", ""},
	} {
		if spec.file == mono.file {
			continue
		}
		if h, err := openHandle(spec.label, spec.file, spec.family); err == nil {
			extraHandles = append(extraHandles, h)
			defer probeComRelease(h.dwFace)
		}
	}

	dpis := []struct {
		pct   int
		scale float64
	}{
		{100, 1.0},
		{125, 1.25},
		{150, 1.5},
		{200, 2.0},
	}
	sizes := []float64{12, 13, 14}
	phases := []float64{0.0, 0.25, 0.50, 0.75}

	// --- 1. Hinted vs Unhinted bounding box deviation statistics ---
	const commonCJK = "的一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得经十三之进着等部度家电力里如水化高自二理起小物现实加量都两体制机当使点从业本去把性好应开它合还因由其些然前外天政四日那社义事平形相全表间样与关各重新线内数正心反你明看原又么利比或但质气第向道命此变条只没结解问意建月公无系军很情者最立代想已通并提直题党程展五果料象员革位入常文总次品式活设及管特件长求老头基资边流路级少图山统接知较将组见计别她手角期根论运农指几九区强放决西被干做必战先回则任取据处队南给色光门即保治北造百规热领七海口东导器压志世金增争济阶油思术极交受联什认六共权收证改清己美再采转更单风切打白教速花带安场身车例真务具万每目至达走积示议声报斗完类八离华名确才科张信马节话米整空元况今集温传土许步群广石记需段研界拉林律叫且究观越织装影算低持音众书布复容儿须际商非验连断深难近矿千周委素技备半办青省列习响约支般史感劳便团往酸历市克何除消构府称太准精值号率族维划选标写存候毛亲快效斯院查江型眼王按格养易置派层片始却专状育厂京识适属圆包火住调满县局照参红细引听该铁价严龙飞，。！：；？"
	boundHandles := append([]*fontHandle{msyh, mono}, extraHandles...)
	for _, h := range boundHandles {
		var runes []rune
		for r := rune('!'); r <= '~'; r++ {
			runes = append(runes, r)
		}
		if h == msyh {
			runes = append(runes, []rune(commonCJK)...)
		}
		var gids []font.GID
		seenGID := make(map[font.GID]bool, len(runes))
		for _, r := range runes {
			if g, ok := h.ft.Cmap.Lookup(r); ok && !seenGID[g] {
				seenGID[g] = true
				gids = append(gids, g)
			}
		}
		var accA, accCT probeBoundAcc
		for _, gid := range gids {
			dwExt, dwOK := probeDesignExtents(h.dwFace, gid)
			goExt, goOK := h.face.GlyphExtents(gid)
			if dwOK && goOK {
				for _, d := range []float64{
					math.Abs(float64(dwExt.XBearing - goExt.XBearing)),
					math.Abs(float64(dwExt.YBearing - goExt.YBearing)),
					math.Abs(float64(dwExt.Width - goExt.Width)),
					math.Abs(float64(dwExt.Height - goExt.Height)),
				} {
					if d > accA.maxDesignDiff {
						accA.maxDesignDiff = d
						accCT.maxDesignDiff = d
					}
				}
			}
			if !dwOK {
				continue
			}
			for _, dpi := range dpis {
				for _, sz := range sizes {
					phys := sz * dpi.scale
					for _, shift := range phases {
						ub, ok := glyphBoxFromExtents(dwExt, h.upem, false, false, phys, shift)
						if !ok {
							continue
						}
						if _, hbA, _, _, err := probeRasterizeGlyph(factory2, h.dwFace, gid, float32(phys),
							dwAntialiasModeGrayscale, dwTextureAliased1x1, float32(shift), 0); err == nil && hbA.right > hbA.left && hbA.bottom > hbA.top {
							accA.add(ub, hbA)
						}
						if _, hbCT, _, _, err := probeRasterizeGlyph(factory2, h.dwFace, gid, float32(phys),
							dwAntialiasModeClearType, dwTextureClearType3x1, float32(shift), 0); err == nil && hbCT.right > hbCT.left && hbCT.bottom > hbCT.top {
							accCT.add(ub, hbCT)
						}
					}
				}
			}
		}
		sA := accA.summarize(h.file, "ALIASED_1x1")
		sCT := accCT.summarize(h.file, "CLEARTYPE_3x1")
		rep.Bounds = append(rep.Bounds, sA, sCT)
		t.Logf("BOUNDS %-16s %-13s n=%d dL[%d,%d,p99=%d] dR[%d,%d,p99=%d] dT[%d,%d,p99=%d] dB[%d,%d,p99=%d] v>1=%d v>2=%d h>1=%d h>2=%d designDiff=%.2f",
			sA.Label, sA.Texture, sA.Samples,
			sA.DLeftMin, sA.DLeftMax, sA.DLeftP99,
			sA.DRightMin, sA.DRightMax, sA.DRightP99,
			sA.DTopMin, sA.DTopMax, sA.DTopP99,
			sA.DBottomMin, sA.DBottomMax, sA.DBottomP99,
			sA.VertGT1, sA.VertGT2, sA.HorizGT1, sA.HorizGT2, sA.DesignDiff)
		t.Logf("BOUNDS %-16s %-13s n=%d dL[%d,%d,p99=%d] dR[%d,%d,p99=%d] dT[%d,%d,p99=%d] dB[%d,%d,p99=%d] v>1=%d v>2=%d h>1=%d h>2=%d",
			sCT.Label, sCT.Texture, sCT.Samples,
			sCT.DLeftMin, sCT.DLeftMax, sCT.DLeftP99,
			sCT.DRightMin, sCT.DRightMax, sCT.DRightP99,
			sCT.DTopMin, sCT.DTopMax, sCT.DTopP99,
			sCT.DBottomMin, sCT.DBottomMax, sCT.DBottomP99,
			sCT.VertGT1, sCT.VertGT2, sCT.HorizGT1, sCT.HorizGT2)
	}

	// --- 2. Side-by-side 4-column visual comparison PNGs ---
	artDir := os.Getenv("AMBI_VM_ARTIFACTS")
	if artDir != "" {
		if err := os.MkdirAll(artDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", artDir, err)
		}
	}

	themes := []struct {
		name    string
		bg, fg  color.RGBA
		sep     color.RGBA
		labelFG color.RGBA
		lightFG bool
	}{
		{"light", color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}, color.RGBA{0x11, 0x11, 0x11, 0xFF}, color.RGBA{0xD8, 0xD8, 0xD8, 0xFF}, color.RGBA{0x44, 0x44, 0x44, 0xFF}, false},
		{"dark", color.RGBA{0x1E, 0x1E, 0x1E, 0xFF}, color.RGBA{0xF0, 0xF0, 0xF0, 0xFF}, color.RGBA{0x40, 0x40, 0x40, 0xFF}, color.RGBA{0xB8, 0xB8, 0xB8, 0xFF}, true},
	}
	tracks := []struct {
		name   string
		handle *fontHandle
		text   string
		script language.Script
	}{
		{"msyh", msyh, "设置 Settings 微软雅黑 清晰锐度 Hamburgefonstiv 0O1lI", language.Han},
		{"mono", mono, "func render(x, y float32) bool { return x >= 0 && y != 1.0 } // 0O1lI", language.Latin},
	}

	colTitles := [4]string{
		"1. Go vector baseline",
		"2. DW A1x1 GRAYSCALE (Q1=A)",
		"3. DW CT3x1 avg->A8 (Q1=B)",
		"4. DW A1x1 DualGamma 1.8 (Q2)",
	}

	for _, dpi := range dpis {
		for _, theme := range themes {
			lut := &darkLUT
			if theme.lightFG {
				lut = &lightLUT
			}
			var zoomPanels []*image.RGBA
			for _, tr := range tracks {
				info, pos, notdef := probeShapeLine(tr.handle.face, tr.handle.upem, tr.text, tr.script)
				if notdef > 0 {
					t.Logf("visual %s: %d .notdef glyphs in %q", tr.name, notdef, tr.text)
				}
				maxW := probeMeasureLineWidth(pos, tr.handle.upem, 14.0*dpi.scale)
				padX := int(math.Ceil(14 * dpi.scale))
				colW := int(math.Ceil(maxW)) + padX*2
				if colW < int(240*dpi.scale) {
					colW = int(240 * dpi.scale)
				}
				headerH := int(math.Ceil(44 * dpi.scale))
				rowH := int(math.Ceil(38 * dpi.scale))
				imgW := colW * 4
				imgH := headerH + rowH*len(sizes)
				canvas := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
				probeFillRect(canvas, canvas.Bounds(), theme.bg)

				titleSize := 13 * dpi.scale
				colTitleSize := 11 * dpi.scale
				title := fmt.Sprintf("%s | %d%% DPI (scale %.2f) | %s bg=#%02X%02X%02X fg=#%02X%02X%02X | %s | arch=%s",
					tr.name, dpi.pct, dpi.scale, theme.name,
					theme.bg.R, theme.bg.G, theme.bg.B,
					theme.fg.R, theme.fg.G, theme.fg.B,
					tr.handle.file, runtime.GOARCH)
				probeDrawLabel(canvas, labelFace, labelUpem, padX, int(math.Ceil(18*dpi.scale)), titleSize, theme.labelFG, title)
				for c := range 4 {
					cx := c * colW
					if c > 0 {
						probeFillRect(canvas, image.Rect(cx, int(24*dpi.scale), cx+1, imgH), theme.sep)
					}
					probeDrawLabel(canvas, labelFace, labelUpem, cx+padX, int(math.Ceil(36*dpi.scale)), colTitleSize, theme.labelFG, colTitles[c])
				}
				probeFillRect(canvas, image.Rect(0, headerH-1, imgW, headerH), theme.sep)

				for ri, sz := range sizes {
					phys := sz * dpi.scale
					rowTop := headerH + ri*rowH
					baselineY := rowTop + int(math.Round(rowBaseline(float64(rowH), phys)))
					if ri > 0 {
						probeFillRect(canvas, image.Rect(0, rowTop, imgW, rowTop+1), theme.sep)
					}
					sizeTag := fmt.Sprintf("%.0fpx", sz)
					k := phys / tr.handle.upem
					var covSum [4]int64
					pen := 0.0
					for gi, g := range info {
						p := pos[gi]
						gx := pen + float64(p.XOffset)*k/64.0
						gy := float64(baselineY) - float64(p.YOffset)*k/64.0
						baseX := int(math.Floor(gx))
						frac := gx - float64(baseX)
						phase := int(math.Floor(frac * 4))
						shift := float64(phase) / 4.0
						baseY := int(math.Round(gy))

						// Col 1: Pure Go x/image/vector baseline.
						if m, ox, oy, w, h, ok := probeRasterizeVectorMask(tr.handle.face, tr.handle.upem, phys, shift, g.Glyph); ok {
							x0 := padX + baseX + ox
							y0 := baseY + oy
							for my := range h {
								for mx := range w {
									cov := m[my*w+mx]
									covSum[0] += int64(cov)
									probeBlendNonSRGB(canvas, x0+mx, y0+my, theme.fg, cov)
								}
							}
						}

						// Col 2 & Col 4: DirectWrite NATURAL_SYMMETRIC + GRAYSCALE + ALIASED_1x1.
						if mA, bA, _, _, err := probeRasterizeGlyph(factory2, tr.handle.dwFace, g.Glyph, float32(phys),
							dwAntialiasModeGrayscale, dwTextureAliased1x1, float32(shift), 0); err == nil && len(mA) > 0 {
							w, h := int(bA.right-bA.left), int(bA.bottom-bA.top)
							x2 := colW + padX + baseX + int(bA.left)
							x4 := colW*3 + padX + baseX + int(bA.left)
							y0 := baseY + int(bA.top)
							for my := range h {
								for mx := range w {
									cov := mA[my*w+mx]
									lutCov := lut[cov]
									covSum[1] += int64(cov)
									covSum[3] += int64(lutCov)
									probeBlendNonSRGB(canvas, x2+mx, y0+my, theme.fg, cov)
									probeBlendNonSRGB(canvas, x4+mx, y0+my, theme.fg, lutCov)
								}
							}
						}

						// Col 3: DirectWrite NATURAL_SYMMETRIC + CLEARTYPE + CLEARTYPE_3x1 avg->A8.
						if mCT, bCT, _, _, err := probeRasterizeGlyph(factory2, tr.handle.dwFace, g.Glyph, float32(phys),
							dwAntialiasModeClearType, dwTextureClearType3x1, float32(shift), 0); err == nil && len(mCT) > 0 {
							w, h := int(bCT.right-bCT.left), int(bCT.bottom-bCT.top)
							x3 := colW*2 + padX + baseX + int(bCT.left)
							y0 := baseY + int(bCT.top)
							for my := range h {
								for mx := range w {
									cov := mCT[my*w+mx]
									covSum[2] += int64(cov)
									probeBlendNonSRGB(canvas, x3+mx, y0+my, theme.fg, cov)
								}
							}
						}

						pen += float64(p.XAdvance) * k / 64.0
					}
					for c := range 4 {
						probeDrawLabel(canvas, labelFace, labelUpem, c*colW+2, rowTop+int(math.Ceil(11*dpi.scale)), 9*dpi.scale, theme.labelFG, sizeTag)
					}
					fname := fmt.Sprintf("%s_compare_%dpct_%s_%s.png", runtime.GOARCH, dpi.pct, theme.name, tr.name)
					rep.Coverage = append(rep.Coverage, probeCoverageRow{
						DPI: dpi.pct, Theme: theme.name, Font: tr.name, Size: sz,
						Col1Sum: covSum[0], Col2Sum: covSum[1], Col3Sum: covSum[2], Col4Sum: covSum[3],
						PNGFile: fname, NotDefCt: notdef,
					})
				}

				if artDir != "" {
					fname := fmt.Sprintf("%s_compare_%dpct_%s_%s.png", runtime.GOARCH, dpi.pct, theme.name, tr.name)
					probeSavePNG(t, filepath.Join(artDir, fname), canvas)
				}

				// Prepare 4x nearest-neighbor zoomed crop strip for 100% DPI inspection.
				if dpi.pct == 100 && artDir != "" {
					cropW := min(170, colW)
					strip := image.NewRGBA(image.Rect(0, 0, cropW*4, imgH-headerH))
					probeFillRect(strip, strip.Bounds(), theme.bg)
					for c := range 4 {
						srcRect := image.Rect(c*colW, headerH, c*colW+cropW, imgH)
						dstRect := image.Rect(c*cropW, 0, (c+1)*cropW, imgH-headerH)
						draw.Draw(strip, dstRect, canvas, srcRect.Min, draw.Src)
					}
					zoomed := probeUpscaleNearest(strip, strip.Bounds(), 4)
					zoomPanels = append(zoomPanels, zoomed)
				}
			}

			if dpi.pct == 100 && artDir != "" && len(zoomPanels) == 2 {
				zw := max(zoomPanels[0].Bounds().Dx(), zoomPanels[1].Bounds().Dx())
				zh := zoomPanels[0].Bounds().Dy() + 16 + zoomPanels[1].Bounds().Dy()
				sheet := image.NewRGBA(image.Rect(0, 0, zw, zh))
				probeFillRect(sheet, sheet.Bounds(), theme.bg)
				draw.Draw(sheet, zoomPanels[0].Bounds(), zoomPanels[0], image.Point{}, draw.Src)
				yOff := zoomPanels[0].Bounds().Dy() + 16
				probeFillRect(sheet, image.Rect(0, yOff-8, zw, yOff-6), theme.sep)
				draw.Draw(sheet, image.Rect(0, yOff, zoomPanels[1].Bounds().Dx(), yOff+zoomPanels[1].Bounds().Dy()), zoomPanels[1], image.Point{}, draw.Src)
				zname := fmt.Sprintf("%s_zoom_100pct_%s_4x.png", runtime.GOARCH, theme.name)
				probeSavePNG(t, filepath.Join(artDir, zname), sheet)
				rep.ZoomFiles = append(rep.ZoomFiles, zname)

				// Gamma sweep sheet (1.0 / 1.3 / 1.5 / 1.8) at 100% DPI for Q2 calibration.
				gammas := [4]float64{1.0, 1.3, 1.5, 1.8}
				var luts [4][256]byte
				for gi, g := range gammas {
					dLUT, lLUT := probeBuildDualGammaLUTs(g)
					if theme.lightFG {
						luts[gi] = lLUT
					} else {
						luts[gi] = dLUT
					}
				}
				const gPad = 14
				const gHdr = 42
				const gRow = 38
				gColW := 380
				gH := gHdr + gRow*len(sizes)*len(tracks)
				gsheet := image.NewRGBA(image.Rect(0, 0, gColW*4, gH))
				probeFillRect(gsheet, gsheet.Bounds(), theme.bg)
				probeDrawLabel(gsheet, labelFace, labelUpem, gPad, 16, 13, theme.labelFG,
					fmt.Sprintf("DW A1x1 Gamma Sweep | 100%% DPI | %s | arch=%s", theme.name, runtime.GOARCH))
				for c, g := range gammas {
					if c > 0 {
						probeFillRect(gsheet, image.Rect(c*gColW, 22, c*gColW+1, gH), theme.sep)
					}
					probeDrawLabel(gsheet, labelFace, labelUpem, c*gColW+gPad, 34, 11, theme.labelFG, fmt.Sprintf("gamma = %.1f", g))
				}
				probeFillRect(gsheet, image.Rect(0, gHdr-1, gColW*4, gHdr), theme.sep)
				rIdx := 0
				for _, tr := range tracks {
					shortText := tr.text
					if tr.name == "msyh" {
						shortText = "设置 Settings 微软雅黑 清晰锐度 0O1lI"
					} else {
						shortText = "func render(x, y float32) bool // 0O1lI"
					}
					info, pos, _ := probeShapeLine(tr.handle.face, tr.handle.upem, shortText, tr.script)
					for _, sz := range sizes {
						rTop := gHdr + rIdx*gRow
						if rIdx > 0 {
							probeFillRect(gsheet, image.Rect(0, rTop, gColW*4, rTop+1), theme.sep)
						}
						bY := rTop + int(math.Round(rowBaseline(float64(gRow), sz)))
						k := sz / tr.handle.upem
						pen := 0.0
						for gi, g := range info {
							p := pos[gi]
							gx := pen + float64(p.XOffset)*k/64.0
							baseX := int(math.Floor(gx))
							shift := float64(int(math.Floor((gx-float64(baseX))*4))) / 4.0
							if mA, bA, _, _, err := probeRasterizeGlyph(factory2, tr.handle.dwFace, g.Glyph, float32(sz),
								dwAntialiasModeGrayscale, dwTextureAliased1x1, float32(shift), 0); err == nil && len(mA) > 0 {
								w, h := int(bA.right-bA.left), int(bA.bottom-bA.top)
								for c := range 4 {
									x0 := c*gColW + gPad + baseX + int(bA.left)
									y0 := bY + int(bA.top)
									for my := range h {
										for mx := range w {
											probeBlendNonSRGB(gsheet, x0+mx, y0+my, theme.fg, luts[c][mA[my*w+mx]])
										}
									}
								}
							}
							pen += float64(p.XAdvance) * k / 64.0
						}
						for c := range 4 {
							probeDrawLabel(gsheet, labelFace, labelUpem, c*gColW+3, rTop+10, 9, theme.labelFG, fmt.Sprintf("%s %.0fpx", tr.name, sz))
						}
						rIdx++
					}
				}
				gname := fmt.Sprintf("%s_gamma_sweep_100pct_%s.png", runtime.GOARCH, theme.name)
				probeSavePNG(t, filepath.Join(artDir, gname), gsheet)
				rep.ZoomFiles = append(rep.ZoomFiles, gname)
			}
		}
	}

	probeWriteVisualArtifact(t, rep)
	t.Logf("visual matrix complete: %d rows, %d zoom sheets, mono=%s", len(rep.Coverage), len(rep.ZoomFiles), rep.MonoChosen)
}

func rowBaseline(rowH, phys float64) float64 {
	return rowH*0.58 + phys*0.28
}
