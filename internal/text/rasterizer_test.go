package text

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/go-text/typesetting/font"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

type glyphBaseline struct {
	key  scene.GlyphKey
	mask *image.Alpha
	ox   int
	oy   int
	ok   bool
}

func assertRasterMatch(t *testing.T, prefix string, key scene.GlyphKey, gotM, wantM *image.Alpha, gotOX, gotOY, wantOX, wantOY int, gotOK, wantOK bool) {
	t.Helper()
	if gotOK != wantOK || gotOX != wantOX || gotOY != wantOY {
		t.Fatalf("%s key %+v metadata mismatch: got (ok=%v ox=%d oy=%d), want (ok=%v ox=%d oy=%d)",
			prefix, key, gotOK, gotOX, gotOY, wantOK, wantOX, wantOY)
	}
	if (gotM == nil) != (wantM == nil) {
		t.Fatalf("%s key %+v mask nil mismatch: got %v want %v", prefix, key, gotM == nil, wantM == nil)
	}
	if gotM != nil && (gotM.Bounds() != wantM.Bounds() || !bytes.Equal(gotM.Pix, wantM.Pix)) {
		t.Fatalf("%s key %+v pixel mismatch: got bounds %v len %d, want %v len %d",
			prefix, key, gotM.Bounds(), len(gotM.Pix), wantM.Bounds(), len(wantM.Pix))
	}
}

func collectRasterTestCorpus(t *testing.T, fs *FontSystem) (samples []struct {
	text  string
	style Style
}, baselines []glyphBaseline, colorQueries []Glyph, nonEmpty int) {
	t.Helper()
	samples = []struct {
		text  string
		style Style
	}{
		{text: "Hello, ambi! 0123456789 []{}", style: Style{Size: 12}},
		{text: "Hello, ambi! 0123456789 []{}", style: Style{Size: 16, Weight: 300}},
		{text: "Heavy Weight & Optical 28px", style: Style{Size: 28, Weight: WeightBold}},
		{text: "Italic & Synthetic Oblique", style: Style{Size: 16, Italic: true}},
		{text: "Monospace Glyph Probe 0xFF", style: Style{Size: 15, Mono: true}},
		{text: "中文排版测试：第一性原理与多线程渲染引擎", style: Style{Size: 16}},
		{text: "Emoji 😀🚀✨🎉🔥", style: Style{Size: 20}},
	}
	const runText = "Mixed Bold Italic 中文 😀"
	runs := []Run{
		{End: 5, Size: 16},
		{End: 10, Weight: WeightBold, Size: 16},
		{End: 17, Italic: true, Size: 16},
		{End: len("Mixed Bold Italic 中文 "), Size: 18},
		{End: len(runText), Size: 22},
	}

	keySet := map[scene.GlyphKey]struct{}{}
	var keys []scene.GlyphKey
	addKey := func(k scene.GlyphKey) {
		if _, seen := keySet[k]; !seen {
			keySet[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	collectPara := func(p *Paragraph) {
		for _, ln := range p.Lines {
			for _, g := range ln.Glyphs {
				if fs.ColorFormat(g.Face) == ColorBitmap {
					if cg, ok := fs.ColorGlyph(g.Face, g.ID, g.Size); ok && cg.Image != nil {
						colorQueries = append(colorQueries, g)
						continue
					}
				}
				if layers := fs.GlyphLayers(g.Face, g.ID); len(layers) != 0 {
					colorQueries = append(colorQueries, g)
					for _, layer := range layers {
						for sub := uint8(0); sub < scene.SubpixelPhases; sub++ {
							addKey(scene.GlyphKey{Face: g.Face, Glyph: uint32(layer.Glyph), Size: g.Size, SubX: sub})
						}
					}
					continue
				}
				for sub := uint8(0); sub < scene.SubpixelPhases; sub++ {
					addKey(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, SubX: sub})
				}
			}
		}
	}
	for _, sm := range samples {
		collectPara(fs.Layout(sm.text, sm.style, LayoutOptions{}))
	}
	collectPara(fs.LayoutRuns(runText, runs, Style{Size: 16}, LayoutOptions{}))
	addKey(IconGlyphKey(IconCheck, 20, false))
	addKey(IconGlyphKey(IconSearch, 18, true))
	addKey(CaptionGlyphKey(IconWindows10Close, 1.5))
	addKey(CaptionGlyphKey(IconGNOMERestore, 1.5))

	if len(keys) == 0 {
		t.Fatal("collected 0 glyph keys")
	}
	baselines = make([]glyphBaseline, 0, len(keys))
	for _, k := range keys {
		m, ox, oy, ok := fs.RasterizeGlyph(k)
		var mCopy *image.Alpha
		if m != nil {
			mCopy = image.NewAlpha(m.Bounds())
			copy(mCopy.Pix, m.Pix)
			nonEmpty++
		}
		baselines = append(baselines, glyphBaseline{key: k, mask: mCopy, ox: ox, oy: oy, ok: ok})
	}
	if nonEmpty == 0 {
		t.Fatal("serial baseline produced 0 non-empty glyph masks")
	}
	return samples, baselines, colorQueries, nonEmpty
}

func TestGlyphRasterizerMatchesFontSystem(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{name: "system", opts: Options{System: true}},
		{name: "bundled", opts: Options{System: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, err := NewFontSystem(tc.opts)
			if err != nil {
				t.Fatalf("NewFontSystem: %v", err)
			}
			_, baselines, _, _ := collectRasterTestCorpus(t, fs)

			// Register an unloaded face to verify GlyphRasterizer never loads files.
			fs.mu.Lock()
			unloaded := fs.register(&faceRec{family: "UnloadedProbe", path: "go:unloaded", data: goregular.TTF})
			unloadedID := unloaded.id
			fs.mu.Unlock()

			rast := fs.NewGlyphRasterizer()
			for _, base := range baselines {
				m, ox, oy, ok := rast.RasterizeGlyph(base.key)
				assertRasterMatch(t, tc.name, base.key, m, base.mask, ox, oy, base.ox, base.oy, ok, base.ok)
			}

			for _, edge := range []scene.GlyphKey{
				{Face: 0, Glyph: 1, Size: 14},
				{Face: 99999, Glyph: 1, Size: 14},
				{Face: unloadedID, Glyph: 3, Size: 16},
			} {
				m, ox, oy, ok := rast.RasterizeGlyph(edge)
				if m != nil || ox != 0 || oy != 0 || ok {
					t.Fatalf("edge key %+v: got (%v, %d, %d, %v), want nil/0/0/false", edge, m, ox, oy, ok)
				}
			}
			fs.mu.Lock()
			wasLoaded := unloaded.loaded
			fs.mu.Unlock()
			if wasLoaded {
				t.Fatal("GlyphRasterizer triggered font loading for an unloaded face")
			}
		})
	}
}

func TestGlyphRasterizerCOLRv0(t *testing.T) {
	face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := face.NominalGlyph('i')
	b, _ := face.NominalGlyph('W')
	colr, cpal := testColorTables(1, uint16(a), uint16(b))
	path := filepath.Join(t.TempDir(), "color.ttf")
	data := testColorFont(t, colr, cpal)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	fs := newGoFS(t)
	r := fs.register(&faceRec{path: path, color: ColorLayers})
	layers := fs.GlyphLayers(r.id, uint32(a))
	if len(layers) != 2 {
		t.Fatalf("layers %+v", layers)
	}

	rast := fs.NewGlyphRasterizer()
	for _, layer := range layers {
		for sub := uint8(0); sub < scene.SubpixelPhases; sub++ {
			k := scene.GlyphKey{Face: r.id, Glyph: uint32(layer.Glyph), Size: 32, SubX: sub}
			wantM, wantOX, wantOY, wantOK := fs.RasterizeGlyph(k)
			gotM, gotOX, gotOY, gotOK := rast.RasterizeGlyph(k)
			assertRasterMatch(t, "colrv0", k, gotM, wantM, gotOX, gotOY, wantOX, wantOY, gotOK, wantOK)
		}
	}
}

// mixedOutlineTables adds a competing representation of Go Regular's A.
// The one-pixel bitmap would clip almost all of the outline if used for ink.
func mixedOutlineTables(t *testing.T, kind string) map[string][]byte {
	t.Helper()
	face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := face.NominalGlyph('A')
	tabs := goRegularTablesMap(t)
	tabs["name"] = buildNameTable("Mixed Outline", "Mixed Outline", "Regular")
	be := binary.BigEndian
	if kind == "svg" {
		doc := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg"><path id="glyph%d" d="M0 0h1v1z"/></svg>`, a)
		svg := make([]byte, 24+len(doc))
		be.PutUint32(svg[2:], 10) // document list offset
		be.PutUint16(svg[10:], 1)
		be.PutUint16(svg[12:], uint16(a))
		be.PutUint16(svg[14:], uint16(a))
		be.PutUint32(svg[16:], 14) // document offset from list
		be.PutUint32(svg[20:], uint32(len(doc)))
		copy(svg[24:], doc)
		tabs["SVG "] = svg
		return tabs
	}
	loc := make([]byte, 80)
	be.PutUint16(loc, 2)
	be.PutUint32(loc[4:], 1) // one strike
	be.PutUint32(loc[8:], 56)
	be.PutUint32(loc[12:], 24)
	be.PutUint32(loc[16:], 1) // one index subtable
	be.PutUint16(loc[48:], uint16(a))
	be.PutUint16(loc[50:], uint16(a))
	copy(loc[52:], []byte{12, 12, 1, 1}) // 12 ppem, 1 bit, horizontal
	copy(loc[56:], loc[48:52])
	be.PutUint32(loc[60:], 8)
	be.PutUint16(loc[64:], 1) // index format 1
	be.PutUint16(loc[66:], 1) // small metrics, byte-aligned rows
	be.PutUint32(loc[68:], 4)
	be.PutUint32(loc[76:], 6)
	data := []byte{0, 2, 0, 0, 1, 1, 0, 1, 1, 0x80}
	if kind == "bdat" {
		tabs["bloc"], tabs["bdat"] = loc, data
	} else {
		tabs["EBLC"], tabs["EBDT"] = loc, data
	}
	return tabs
}

func TestGlyphRasterizerMixedOutline(t *testing.T) {
	fs := newGoFS(t)
	rast := fs.NewGlyphRasterizer()
	ref := fs.Layout("A", Style{Size: 17}, LayoutOptions{}).Lines[0].Glyphs[0]
	for _, kind := range []string{"bitmap", "bdat", "svg"} {
		tabs := mixedOutlineTables(t, kind)
		data := buildTestSFNT(tabs)
		raw, err := font.ParseTTF(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		g := raw.GlyphData(font.GID(ref.ID))
		_, bitmap := g.(font.GlyphBitmap)
		_, svg := g.(font.GlyphSVG)
		if kind == "svg" && !svg || kind != "svg" && !bitmap {
			t.Fatalf("%s fixture returned %T", kind, g)
		}
		for ext, blob := range map[string][]byte{"ttf": data, "woff": buildTestWOFF(t, tabs)} {
			path := filepath.Join(t.TempDir(), kind+"."+ext)
			if err := os.WriteFile(path, blob, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, r := range []*faceRec{{path: path}, {path: "mem:" + path, data: blob}} {
				fs.register(r)
				if fs.load(r) == nil {
					t.Fatal(r.err)
				}
				for _, size := range []float32{12, 17, 48} {
					for sub := range uint8(scene.SubpixelPhases) {
						key := scene.GlyphKey{Face: ref.Face, Glyph: ref.ID, Size: size, SubX: sub}
						want, x, y, ok := fs.RasterizeGlyph(key)
						if !ok || len(bytes.Trim(want.Pix, "\x00")) == 0 {
							t.Fatalf("reference has no ink: %+v", key)
						}
						key.Face = r.id
						got, ox, oy, ok := rast.RasterizeGlyph(key)
						assertRasterMatch(t, r.path, key, got, want, ox, oy, x, y, ok, true)
					}
				}
			}
		}
	}
}

func TestGlyphRasterizerDoesNotAcquireMutex(t *testing.T) {
	fs, err := NewFontSystem(Options{System: false})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	_, baselines, _, _ := collectRasterTestCorpus(t, fs)
	rast := fs.NewGlyphRasterizer()

	fs.mu.Lock()
	defer fs.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		for _, base := range baselines {
			m, ox, oy, ok := rast.RasterizeGlyph(base.key)
			if ok != base.ok || ox != base.ox || oy != base.oy {
				done <- os.ErrInvalid
				return
			}
			if (m == nil) != (base.mask == nil) || (m != nil && (m.Bounds() != base.mask.Bounds() || !bytes.Equal(m.Pix, base.mask.Pix))) {
				done <- os.ErrInvalid
				return
			}
		}
		// Also probe unknown/unloaded face and built-in icon keys while fs.mu is held.
		if _, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: 99999, Glyph: 1, Size: 14}); ok {
			done <- os.ErrInvalid
			return
		}
		if _, _, _, ok := rast.RasterizeGlyph(IconGlyphKey(IconPencil, 24, false)); !ok {
			done <- os.ErrInvalid
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("rasterization mismatch while fs.mu held: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("GlyphRasterizer.RasterizeGlyph deadlocked while fs.mu was held")
	}
}

func TestGlyphRasterizerConcurrentShaping(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{name: "system", opts: Options{System: true}},
		{name: "bundled", opts: Options{System: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, err := NewFontSystem(tc.opts)
			if err != nil {
				t.Fatalf("NewFontSystem(%+v): %v", tc.opts, err)
			}
			samples, baselines, colorQueries, nonEmpty := collectRasterTestCorpus(t, fs)

			// Create the rasterizer BEFORE concurrent shaping dynamically loads and
			// publishes new optical-size instances and fallback faces.
			rast := fs.NewGlyphRasterizer()

			const minDuration = 150 * time.Millisecond
			const minIters = 20
			dynamicKeys := make(chan scene.GlyphKey, 256)
			stop := make(chan struct{})
			var uiErr error
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer close(dynamicKeys)
				const dynText = "Optical Resize Probe 12345 αβγ 日本語"
				runText := "Dynamic Bold Italic"
				runs := []Run{{End: 7, Size: 14}, {End: 12, Weight: WeightBold, Size: 18}, {End: len(runText), Italic: true, Size: 14}}
				i := 0
				for {
					select {
					case <-stop:
						return
					default:
					}
					sm := samples[i%len(samples)]
					p := fs.Layout(sm.text, sm.style, LayoutOptions{MaxWidth: float32(180 + (i%5)*25), Wrap: true})
					if len(p.Lines) == 0 && len(sm.text) > 0 {
						uiErr = image.ErrFormat
						return
					}
					if i%3 == 0 {
						_ = fs.LayoutRuns(runText, runs, Style{Size: 16}, LayoutOptions{})
					}
					for _, cg := range colorQueries {
						_, _ = fs.ColorGlyph(cg.Face, cg.ID, cg.Size+float32(i%4))
					}
					// Trigger runtime optical-size instances / new face loads concurrently.
					dp := fs.Layout(dynText, Style{Size: float32(10 + (i % 19)), Weight: 600}, LayoutOptions{})
					for _, ln := range dp.Lines {
						for _, g := range ln.Glyphs {
							k := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, SubX: uint8(i) % scene.SubpixelPhases}
							select {
							case dynamicKeys <- k:
							default:
							}
						}
					}
					if i%8 == 0 {
						fs.NextFrame()
					}
					i++
				}
			}()

			start := time.Now()
			rasterIters := 0
			dynamicCount := 0
			for rasterIters < minIters || time.Since(start) < minDuration {
				for _, base := range baselines {
					m, ox, oy, ok := rast.RasterizeGlyph(base.key)
					if ok != base.ok || ox != base.ox || oy != base.oy ||
						(m == nil) != (base.mask == nil) ||
						(m != nil && (m.Bounds() != base.mask.Bounds() || !bytes.Equal(m.Pix, base.mask.Pix))) {
						close(stop)
						wg.Wait()
						t.Fatalf("iter %d key %+v mismatch against serial baseline", rasterIters, base.key)
					}
				}
			drainDyn:
				for range 32 {
					select {
					case dk, open := <-dynamicKeys:
						if !open {
							break drainDyn
						}
						_, _, _, _ = rast.RasterizeGlyph(dk)
						dynamicCount++
					default:
						break drainDyn
					}
				}
				rasterIters++
			}
			close(stop)
			for dk := range dynamicKeys {
				_, _, _, _ = rast.RasterizeGlyph(dk)
				dynamicCount++
			}
			wg.Wait()
			if uiErr != nil {
				t.Fatal(uiErr)
			}
			t.Logf("verified %d keys (%d non-empty masks, %d color queries, %d dynamic published keys) across %d lock-free iterations in %v: 100%% byte-identical",
				len(baselines), nonEmpty, len(colorQueries), dynamicCount, rasterIters, time.Since(start).Round(time.Millisecond))
		})
	}
}

func TestRasterSpecTableCrossPageAndConcurrent(t *testing.T) {
	var table rasterSpecTable

	// Edge & initial page cases.
	if table.get(0) != nil || table.get(1) != nil {
		t.Fatal("expected nil on empty table and zero id")
	}
	table.publish(0, &rasterFaceSpec{upem: 1000})
	if table.get(0) != nil {
		t.Fatal("zero id must not publish")
	}
	table.publish(1, nil)

	// Boundary IDs across rasterPageSize (=64):
	// id=64 -> page 0 slot 63 (max in page 0)
	// id=65 -> page 1 slot 0  (triggers growth)
	// id=128 -> page 1 slot 63 (max in page 1)
	// id=129 -> page 2 slot 0  (triggers second growth)
	boundaryIDs := []uint32{1, 64, 65, 128, 129, 257}
	specs := make(map[uint32]*rasterFaceSpec, len(boundaryIDs))
	for _, id := range boundaryIDs {
		sp := &rasterFaceSpec{upem: float64(id * 10)}
		specs[id] = sp
		table.publish(id, sp)
	}
	for _, id := range boundaryIDs {
		if got := table.get(id); got != specs[id] {
			t.Fatalf("get(%d) = %p, want %p", id, got, specs[id])
		}
	}
	if got := table.get(256); got != nil {
		t.Fatalf("unpublished id 256 returned %v", got)
	}
	if got := table.get(999); got != nil {
		t.Fatalf("out-of-range page id 999 returned %v", got)
	}

	// Concurrent publisher + lock-free readers across multiple page growths (-race).
	var concurrentTable rasterSpecTable
	const totalIDs = 400
	var wg sync.WaitGroup
	wg.Add(4)
	for range 3 {
		go func() {
			defer wg.Done()
			for step := range 200 {
				id := uint32((step*17)%totalIDs) + 1
				sp := concurrentTable.get(id)
				if sp != nil && sp.upem != float64(id) {
					t.Errorf("unexpected spec for id %d: %v", id, sp.upem)
				}
			}
		}()
	}
	go func() {
		defer wg.Done()
		for id := uint32(1); id <= totalIDs; id++ {
			concurrentTable.publish(id, &rasterFaceSpec{upem: float64(id)})
		}
	}()
	wg.Wait()
	for id := uint32(1); id <= totalIDs; id++ {
		if sp := concurrentTable.get(id); sp == nil || sp.upem != float64(id) {
			t.Fatalf("after concurrent publish get(%d) = %+v", id, sp)
		}
	}
}

func TestGlyphSubpixelPhasesMatrix(t *testing.T) {
	var nilFS *FontSystem
	var nilGR *GlyphRasterizer
	for _, face := range []uint32{CaptionIconFace, gnomeCaptionIconFace} {
		if nilFS.GlyphSubpixelPhases(face) || nilGR.GlyphSubpixelPhases(face) {
			t.Fatalf("nil receiver must report false for fixed caption icon face %#x", face)
		}
	}
	if !nilFS.GlyphSubpixelPhases(IconFace) || !nilGR.GlyphSubpixelPhases(IconFace) || !nilFS.GlyphSubpixelPhases(1) || !nilGR.GlyphSubpixelPhases(1) {
		t.Fatal("nil receiver must report true for non-caption faces")
	}

	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	gr := fs.NewGlyphRasterizer()
	defer gr.Close()

	// Before any web glyph epoch is published, hasWeb fast path returns true for
	// SFNT/IconFace/unknown and false for fixed-bitmap caption icons.
	if fs.rasterSpecs.hasWeb.Load() {
		t.Fatal("hasWeb must start false")
	}
	// Register Go Regular explicitly so this test does not depend on bundled
	// Go fonts (which are omitted under -tags ambi_web_no_gofont).
	fams, err := fs.RegisterFont(goregular.TTF)
	if err != nil || len(fams) == 0 {
		t.Fatalf("RegisterFont(goregular): fams=%v err=%v", fams, err)
	}
	sfntFace := fs.Layout("A", Style{Size: 16, Family: FormatFamilies(fams...)}, LayoutOptions{}).Lines[0].Glyphs[0].Face
	checkAll := func(label string, face uint32, want bool) {
		t.Helper()
		if got := fs.GlyphSubpixelPhases(face); got != want {
			t.Errorf("%s: FontSystem.GlyphSubpixelPhases(%d) = %v, want %v", label, face, got, want)
		}
		if got := gr.GlyphSubpixelPhases(face); got != want {
			t.Errorf("%s: GlyphRasterizer.GlyphSubpixelPhases(%d) = %v, want %v", label, face, got, want)
		}
	}
	checkAll("pre_web_sfnt", sfntFace, true)
	checkAll("pre_web_icon", IconFace, true)
	checkAll("pre_web_caption", CaptionIconFace, false)
	checkAll("pre_web_gnome_caption", gnomeCaptionIconFace, false)
	checkAll("pre_web_zero", 0, true)
	checkAll("pre_web_unknown", 999999, true)

	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if req.ColorMode == webglyph.ColorModeColor {
				return makeColorResult(4, 4, [4]byte{1, 2, 3, 255}, 0, 4, 8, len(req.ClusterStarts))
			}
			return makeMonoResult(4, 4, 0x80, 0, 4, 8, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)
	monoEntry, monoRes := fs.ResolveWebGlyph(makeWebRequest("中", 16))
	colorEntry, colorRes := fs.ResolveWebGlyph(makeColorWebRequest("😀", 16))
	if monoRes.Status != webglyph.StatusReady || colorRes.Status != webglyph.StatusReady {
		t.Fatalf("web glyph resolve failed: mono=%+v color=%+v", monoRes, colorRes)
	}
	if !fs.rasterSpecs.hasWeb.Load() {
		t.Fatal("hasWeb must be true after publishing a web glyph epoch")
	}

	checkAll("post_web_sfnt", sfntFace, true)
	checkAll("post_web_icon", IconFace, true)
	checkAll("post_web_mono", monoEntry.Face, false)
	checkAll("post_web_color", colorEntry.Face, false)
	checkAll("post_web_caption", CaptionIconFace, false)
	checkAll("post_web_gnome_caption", gnomeCaptionIconFace, false)
	checkAll("post_web_unknown", 999999, true)

	// Evict a cold web epoch and verify retired web face keeps returning false.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = 2
	fs.webGlyph.mu.Unlock()
	evictEntry, evictRes := fs.ResolveWebGlyph(makeWebRequest("退", 24))
	if evictRes.Status != webglyph.StatusReady || evictEntry.Face <= colorEntry.Face {
		t.Fatalf("evicting web resolve = (%+v, %+v)", evictEntry, evictRes)
	}
	checkAll("retired_web_mono", monoEntry.Face, false)
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = defaultMaxWebGlyphEpochs
	fs.webGlyph.mu.Unlock()

	// Concurrent reads + dynamic epoch publication + Close under -race.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 3 {
		wg.Go(func() {
			localGR := fs.NewGlyphRasterizer()
			defer localGR.Close()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = fs.GlyphSubpixelPhases(sfntFace)
				_ = fs.GlyphSubpixelPhases(monoEntry.Face)
				_ = fs.GlyphSubpixelPhases(CaptionIconFace)
				_ = localGR.GlyphSubpixelPhases(sfntFace)
				_ = localGR.GlyphSubpixelPhases(monoEntry.Face)
				_ = localGR.GlyphSubpixelPhases(gnomeCaptionIconFace)
			}
		})
	}
	for sz := float32(12); sz <= 36; sz += 2 {
		_, _ = fs.ResolveWebGlyph(makeWebRequest("文", sz))
	}
	fs.Close()
	close(stop)
	wg.Wait()

	// After Close, fixed caption icons remain false and detached web faces degrade safely to true.
	checkAll("post_close_caption", CaptionIconFace, false)
	checkAll("post_close_gnome_caption", gnomeCaptionIconFace, false)
	checkAll("post_close_web", monoEntry.Face, true)
	checkAll("post_close_sfnt", sfntFace, true)

	gr.Close()
	if gr.GlyphSubpixelPhases(CaptionIconFace) || gr.GlyphSubpixelPhases(gnomeCaptionIconFace) {
		t.Fatal("closed GlyphRasterizer must still report false for caption icons")
	}
	if !gr.GlyphSubpixelPhases(monoEntry.Face) || !gr.GlyphSubpixelPhases(IconFace) {
		t.Fatal("closed GlyphRasterizer must safely report true for non-caption faces")
	}
}

func TestGlyphRasterizerSparseHighFaceIDStates(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	lowFams, err := fs.RegisterFont(goregular.TTF)
	if err != nil || len(lowFams) == 0 {
		t.Fatalf("RegisterFont(goregular): fams=%v err=%v", lowFams, err)
	}
	lowGlyph := fs.Layout("A", Style{Size: 16, Family: FormatFamilies(lowFams...)}, LayoutOptions{}).Lines[0].Glyphs[0]
	if lowGlyph.Face == 0 || lowGlyph.Face > rasterDenseStateLimit {
		t.Fatalf("low SFNT face = %d, want in [1, %d]", lowGlyph.Face, rasterDenseStateLimit)
	}

	// Push monotonic faceID past rasterDenseStateLimit via rolling web epochs.
	fs.SetWebGlyphProvider(&fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(4, 4, 0x80, 0, 4, 8, len(req.ClusterStarts))
		},
	})
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = 2
	fs.webGlyph.maxGIDPerEpoch = 1
	fs.webGlyph.mu.Unlock()
	for i := range rasterDenseStateLimit + 40 {
		ent, res := fs.ResolveWebGlyph(makeWebRequest(fmt.Sprintf("w%d", i), 16))
		if res.Status != webglyph.StatusReady || ent.Face == 0 {
			t.Fatalf("web epoch %d resolve = (%+v, %+v)", i, ent, res)
		}
	}

	// Register a distinct SFNT face after the web churn so its faceID > rasterDenseStateLimit.
	tabs := goRegularTablesMap(t)
	tabs["name"] = buildNameTable("Sparse HighID", "Sparse HighID", "Regular")
	highFams, err := fs.RegisterFont(buildTestSFNT(tabs))
	if err != nil || len(highFams) == 0 {
		t.Fatalf("RegisterFont(highID): fams=%v err=%v", highFams, err)
	}
	highGlyph := fs.Layout("A", Style{Size: 16, Family: FormatFamilies(highFams...)}, LayoutOptions{}).Lines[0].Glyphs[0]
	if highGlyph.Face <= rasterDenseStateLimit {
		t.Fatalf("high SFNT face = %d, want > %d", highGlyph.Face, rasterDenseStateLimit)
	}

	gr := fs.NewGlyphRasterizer()
	defer gr.Close()

	highKey := scene.GlyphKey{Face: highGlyph.Face, Glyph: highGlyph.ID, Size: 16}
	wantM, wantOX, wantOY, wantOK := fs.RasterizeGlyph(highKey)
	if !wantOK || wantM == nil {
		t.Fatalf("FontSystem.RasterizeGlyph(%+v) failed", highKey)
	}
	// Rasterize twice to exercise both sparse map creation and reuse paths.
	for pass := range 2 {
		gotM, gotOX, gotOY, gotOK := gr.RasterizeGlyph(highKey)
		assertRasterMatch(t, fmt.Sprintf("high_id_pass_%d", pass), highKey, gotM, wantM, gotOX, gotOY, wantOX, wantOY, gotOK, wantOK)
	}
	if len(gr.states) != 0 {
		t.Fatalf("dense GlyphRasterizer.states grew to %d for high SFNT face %d, want 0", len(gr.states), highGlyph.Face)
	}
	if len(gr.highStates) != 1 {
		t.Fatalf("sparse GlyphRasterizer.highStates len = %d, want 1", len(gr.highStates))
	}

	// Low-ID SFNT face still uses the dense slice alongside highStates.
	lowKey := scene.GlyphKey{Face: lowGlyph.Face, Glyph: lowGlyph.ID, Size: 16}
	wantLowM, wantLowOX, wantLowOY, wantLowOK := fs.RasterizeGlyph(lowKey)
	gotLowM, gotLowOX, gotLowOY, gotLowOK := gr.RasterizeGlyph(lowKey)
	assertRasterMatch(t, "low_id", lowKey, gotLowM, wantLowM, gotLowOX, gotLowOY, wantLowOX, wantLowOY, gotLowOK, wantLowOK)
	if len(gr.states) != int(lowGlyph.Face) || len(gr.highStates) != 1 {
		t.Fatalf("states=%d highStates=%d, want %d and 1", len(gr.states), len(gr.highStates), lowGlyph.Face)
	}

	// After FontSystem.Close, rasterSpecs is cleared so GlyphRasterizer falls back
	// to stateFor for both dense and sparse retained states and GlyphToneBuckets.
	fs.Close()
	if _, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: rasterDenseStateLimit + 999, Glyph: 1, Size: 16}); ok {
		t.Fatal("unknown high face ID succeeded after FontSystem.Close")
	}
	if _, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: rasterDenseStateLimit, Glyph: 1, Size: 16}); ok {
		t.Fatal("unpopulated dense face ID succeeded after FontSystem.Close")
	}
	// Exercise stateFor lookup on retained high/low states across FontSystem.Close.
	_, _, _, _ = gr.RasterizeGlyph(highKey)
	_, _, _, _ = gr.RasterizeGlyph(lowKey)

	// Exercise GlyphToneBuckets fallback through stateFor across both dense and sparse tiers.
	gr.toneBuckets = true
	if gr.GlyphToneBuckets(highGlyph.Face) || gr.GlyphToneBuckets(lowGlyph.Face) ||
		gr.GlyphToneBuckets(rasterDenseStateLimit) || gr.GlyphToneBuckets(rasterDenseStateLimit+999) {
		t.Fatal("GlyphToneBuckets unexpectedly returned true without dw/ftSpec")
	}
	gr.highStates[highGlyph.Face].ftSpec = &ftFaceSpec{}
	gr.states[lowGlyph.Face-1].ftSpec = &ftFaceSpec{}
	if !gr.GlyphToneBuckets(highGlyph.Face) {
		t.Fatal("GlyphToneBuckets missed sparse highStates ftSpec")
	}
	if !gr.GlyphToneBuckets(lowGlyph.Face) {
		t.Fatal("GlyphToneBuckets missed dense states ftSpec")
	}
	gr.highStates[highGlyph.Face].ftSpec = nil
	gr.states[lowGlyph.Face-1].ftSpec = nil

	gr.Close()
	if gr.states != nil || gr.highStates != nil {
		t.Fatalf("Close did not release states/highStates: states=%v highStates=%v", gr.states != nil, gr.highStates != nil)
	}
}
