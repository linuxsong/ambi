package text

import (
	"encoding/binary"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestRegisterFontFSModTimeIdentity(t *testing.T) {
	const name = "TouchProbe"
	const path = "probe.ttf"
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: name, weight: 400})
	file := &fstest.MapFile{Data: data, ModTime: time.Unix(100, 0)}
	files := fstest.MapFS{path: file}
	fs := newGoFS(t)
	defer fs.Close()
	register := func() *Paragraph {
		t.Helper()
		if names, err := fs.RegisterFontFS(files, path); err != nil || !slices.Equal(names, []string{name}) {
			t.Fatalf("register = %v, %v", names, err)
		}
		return fs.Layout("A", Style{Size: 20, Family: name}, LayoutOptions{})
	}
	first := register()
	old := first.Lines[0].Glyphs[0]
	gen, id, faces, recs := fs.Generation(), fs.nextAppID, len(fs.faces), len(fs.recs)
	for range 3 {
		file.ModTime = file.ModTime.Add(time.Second)
		file.Data = slices.Clone(data)
		if p := register(); p != first || fs.Generation() != gen || fs.nextAppID != id ||
			len(fs.faces) != faces || len(fs.recs) != recs {
			t.Fatalf("touch changed layout or identity: gen %d, app ID %d, faces %d, records %d",
				fs.Generation(), fs.nextAppID, len(fs.faces), len(fs.recs))
		}
	}
	if _, err := fs.RegisterFont(data); err != nil || fs.Generation() != gen {
		t.Fatalf("byte registration after touch: gen %d, err %v", fs.Generation(), err)
	}

	// Change an advance outside all three fingerprint windows and the
	// metadata digest. Reopening the same path cannot recover the old bytes.
	changed := slices.Clone(data)
	for i := range int(binary.BigEndian.Uint16(data[4:])) {
		entry := data[12+16*i:]
		if string(entry[:4]) == "hmtx" {
			off := int(binary.BigEndian.Uint32(entry[8:])) + 4*int(old.ID)
			changed[off] ^= 1
			break
		}
	}
	if slices.Equal(changed, data) || fingerprintFontBytes(changed) != fingerprintFontBytes(data) {
		t.Fatal("expected a distinct font in the same fingerprint bucket")
	}
	file.Data, file.ModTime = changed, file.ModTime.Add(time.Second)
	next := register().Lines[0].Glyphs[0]
	if next.Face == old.Face || next.Advance == old.Advance || fs.Generation() != gen+1 {
		t.Fatalf("replacement: face %d -> %d, advance %v -> %v, gen %d", old.Face, next.Face, old.Advance, next.Advance, fs.Generation())
	}
	key := scene.GlyphKey{Face: old.Face, Glyph: old.ID, Size: old.Size}
	if mask, _, _, ok := fs.NewGlyphRasterizer().RasterizeGlyph(key); !ok || mask == nil {
		t.Fatal("published glyph no longer rasterizes after replacement")
	}

	// Before first use there is no trusted digest of the previous file.
	// Even a collision must install the new version, then reuse it on touch.
	cold := newGoFS(t)
	defer cold.Close()
	if _, err := cold.RegisterFontFS(files, path); err != nil {
		t.Fatal(err)
	}
	before := cold.Generation()
	for range 2 {
		file.Data, file.ModTime = data, file.ModTime.Add(time.Second)
		if _, err := cold.RegisterFontFS(files, path); err != nil || cold.Generation() != before+1 {
			t.Fatalf("unloaded overwrite followed by touch: gen %d, err %v", cold.Generation(), err)
		}
	}
}
