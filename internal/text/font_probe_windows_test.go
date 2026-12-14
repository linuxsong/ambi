package text

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"github.com/go-text/typesetting/language"
	"golang.org/x/sys/windows"
)

// Inventory the guest files before the rendering tests, so a renamed or
// optional system font can be identified from the VM log.
func TestWindowsFontProbe(t *testing.T) {
	dirs := windowsFontDirs()
	entries, err := os.ReadDir(dirs[0])
	if err != nil {
		t.Skipf("system font inventory: %v", err)
	}
	var names []string
	for _, ent := range entries {
		if !ent.IsDir() {
			names = append(names, ent.Name())
		}
	}
	t.Logf("%s: %v", dirs[0], names)
	if os.Getenv("AMBI_VM_SCREENSHOTS") != "" && windows.RtlGetVersion().BuildNumber >= 22000 {
		if _, ok := dirFinder(dirs)("SegUIVar.ttf"); !ok {
			t.Error("Windows 11 VM is missing SegUIVar.ttf")
		}
	}
	find := dirFinder(dirs)
	for _, group := range [][]candidate{windowsFonts.sans[:2], windowsFonts.mono[:2], windowsFonts.scripts,
		windowsFonts.emoji, {{file("KhmerUI.ttf"), file("KhmerUIB.ttf"), file("Laoui.ttf"), file("Laouib.ttf")}}} {
		seen := make(map[string]bool)
		for _, c := range group {
			for _, ff := range c {
				if seen[ff.name] {
					continue
				}
				seen[ff.name] = true
				if path, ok := find(ff.name); ok {
					probeWindowsFont(t, path)
				} else {
					t.Logf("%s: absent", ff.name)
				}
			}
		}
	}
}

func probeWindowsFont(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	loaders, err := ot.NewLoaders(f)
	if err != nil {
		t.Fatal(err)
	}
	for i, ld := range loaders {
		probeWindowsFace(t, filepath.Base(path), i, ld)
	}
}

func probeWindowsFace(t *testing.T, name string, index int, ld *ot.Loader) {
	t.Helper()
	desc, _ := font.Describe(ld, nil)
	raw, err := ld.RawTable(ot.MustNewTag("cmap"))
	if err != nil {
		t.Fatal(err)
	}
	tbl, _, err := tables.ParseCmap(raw)
	if err != nil {
		t.Fatal(err)
	}
	cmap, _, err := font.ProcessCmap(tbl, 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for it := cmap.Iter(); it.Next(); {
		r, gid := it.Char()
		if gid != 0 {
			counts[language.LookupScript(r).String()]++
		}
	}
	t.Logf("%s[%d]: family %q aspect %+v cmap scripts %v", name, index, desc.Family, desc.Aspect, counts)
	if raw, err := ld.RawTable(tagFvar); err == nil {
		fv, _, err := tables.ParseFvar(raw)
		if err != nil {
			t.Fatal(err)
		}
		rawName, _ := ld.RawTable(ot.MustNewTag("name"))
		names, _, _ := tables.ParseName(rawName)
		for _, a := range fv.Axis {
			t.Logf("  %s min=%g default=%g max=%g", a.Tag, a.Minimum, a.Default, a.Maximum)
		}
		for _, inst := range fv.Instances {
			t.Logf("  named instance %q %v", names.Name(tables.NameID(inst.SubfamilyNameID)), inst.Coordinates)
		}
	}
	if raw, err := ld.RawTable(tagCOLR); err == nil && len(raw) >= 14 {
		be := binary.BigEndian
		t.Logf("  COLR v%d %d bytes, v0 bases=%d layers=%d", be.Uint16(raw), len(raw), be.Uint16(raw[2:]), be.Uint16(raw[12:]))
	}
}

func TestWindowsFontCosts(t *testing.T) {
	find := dirFinder(windowsFontDirs())
	if _, ok := find("seguiemj.ttf"); !ok {
		t.Skip("Segoe UI Emoji is not installed")
	}
	before := windowsFonts
	before.sans, before.mono = before.sans[1:], before.mono[1:]
	before.scripts, before.emoji = nil, nil
	var discovery [2][]time.Duration
	for range 10 {
		for i, pf := range []platformFonts{before, windowsFonts} {
			fs := newGoFS(t)
			start := time.Now()
			fs.discoverWith(pf, find)
			discovery[i] = append(discovery[i], time.Since(start))
		}
	}
	for _, times := range discovery {
		slices.Sort(times)
	}
	t.Logf("system discovery median before=%s after=%s", discovery[0][5], discovery[1][5])

	start := time.Now()
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("NewFontSystem: %s", time.Since(start))
	// Warm up sans shaping and the same style before measuring the first emoji.
	style := Style{Size: 32}
	fs.Layout("a", style, LayoutOptions{})
	var base, painted, live runtime.MemStats
	// A character no face covers reads character maps only (D1345).
	warm := map[*faceRec]bool{}
	for _, r := range fs.faces {
		warm[r] = r.loaded
	}
	runtime.GC()
	runtime.ReadMemStats(&base)
	fs.Layout("\U0010FFFD", style, LayoutOptions{})
	runtime.GC()
	runtime.ReadMemStats(&live)
	t.Logf("uncovered character: retained=%d bytes", int64(live.HeapAlloc)-int64(base.HeapAlloc))
	for _, r := range fs.faces {
		if r.loaded && !warm[r] && r.data == nil {
			t.Errorf("uncovered character loaded %s", r.path)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&base)
	p := fs.Layout("😀", style, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
		t.Fatalf("unexpected emoji layout %+v", p)
	}
	e := p.Lines[0].Glyphs[0]
	layers := fs.GlyphLayers(e.Face, e.ID)
	if len(layers) == 0 {
		t.Fatal("no COLRv0 layers")
	}
	for _, layer := range layers {
		key := sceneKey(e, style.Size)
		key.Glyph = uint32(layer.Glyph)
		fs.RasterizeGlyph(key)
	}
	runtime.ReadMemStats(&painted)
	runtime.GC()
	runtime.ReadMemStats(&live)
	runtime.KeepAlive(fs)
	allocated := int64(painted.TotalAlloc - base.TotalAlloc)
	retained := int64(live.HeapAlloc) - int64(base.HeapAlloc)
	t.Logf("first emoji: layers=%d, allocated=%d bytes, retained=%d bytes, temporary≈%d bytes",
		len(layers), allocated, retained, allocated-retained)
}
