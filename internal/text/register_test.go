package text

import (
	"encoding/binary"
	"errors"
	"io"
	iofs "io/fs"
	"slices"
	"sync/atomic"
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

type barrierFS struct {
	base    fstest.MapFS
	entered chan struct{}
	release chan struct{}
	armed   atomic.Bool
}

func (b *barrierFS) Open(name string) (iofs.File, error) {
	f, err := b.base.Open(name)
	if err != nil {
		return nil, err
	}
	if dir, ok := f.(iofs.ReadDirFile); ok {
		return dir, nil
	}
	ra, ok := f.(io.ReaderAt)
	if !ok {
		return f, nil
	}
	return &barrierFile{File: f, ra: ra, parent: b}, nil
}

func (b *barrierFS) ReadDir(name string) ([]iofs.DirEntry, error) {
	return b.base.ReadDir(name)
}

type barrierFile struct {
	iofs.File
	ra     io.ReaderAt
	parent *barrierFS
}

func (f *barrierFile) ReadAt(p []byte, off int64) (int, error) {
	if f.parent.armed.CompareAndSwap(true, false) {
		close(f.parent.entered)
		<-f.parent.release
	}
	return f.ra.ReadAt(p, off)
}

func (f *barrierFile) Read(p []byte) (int, error) {
	if f.parent.armed.CompareAndSwap(true, false) {
		close(f.parent.entered)
		<-f.parent.release
	}
	return f.File.Read(p)
}

func TestFontSystemCloseDuringUnlockedIO(t *testing.T) {
	const name = "BarrierFont"
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: name, weight: 400})

	// Case 1: Close while FontSystem.load is unlocked inside readSourceLocked.
	t.Run("readSourceLocked", func(t *testing.T) {
		bfs := &barrierFS{
			base:    fstest.MapFS{"barrier.ttf": &fstest.MapFile{Data: data, ModTime: time.Unix(10, 0)}},
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		fs := newGoFS(t)
		if _, err := fs.RegisterFontFS(bfs, "barrier.ttf"); err != nil {
			t.Fatal(err)
		}
		bfs.armed.Store(true)
		done := make(chan *Paragraph, 1)
		go func() {
			done <- fs.Layout("Hello", Style{Size: 16, Family: name}, LayoutOptions{})
		}()
		<-bfs.entered
		fs.Close()
		close(bfs.release)
		if p := <-done; p == nil {
			t.Fatal("Layout returned nil after concurrent Close")
		}
	})

	// Case 1b: Close while chain() is unlocked inside readSourceLocked across
	// FontSerif, system family resolution, and bold fallback paths.
	for _, tc := range []struct {
		name   string
		family string
		weight Weight
	}{
		{"chainSerif", FormatFamilies(name, FontSerif), WeightRegular},
		{"chainSystemFamily", FormatFamilies(name, "ProbeMissingSysFamily"), WeightRegular},
		{"chainBoldFallback", FormatFamilies(name, FontSansSerif), WeightBold},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bfs := &barrierFS{
				base:    fstest.MapFS{"chain.ttf": &fstest.MapFile{Data: data, ModTime: time.Unix(10, 0)}},
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}
			fs, err := NewFontSystem(Options{System: true})
			if err != nil {
				t.Fatal(err)
			}
			var lookupCalls atomic.Int32
			fs.mu.Lock()
			fs.lookupSysFamily = func(string) ([]sysFontCandidate, bool) {
				lookupCalls.Add(1)
				return nil, true
			}
			serifBefore := fs.serifDiscovered
			fs.mu.Unlock()
			if _, err := fs.RegisterFontFS(bfs, "chain.ttf"); err != nil {
				t.Fatal(err)
			}
			bfs.armed.Store(true)
			done := make(chan *Paragraph, 1)
			go func() {
				done <- fs.Layout("Hello", Style{Size: 16, Family: tc.family, Weight: tc.weight}, LayoutOptions{})
			}()
			<-bfs.entered
			fs.Close()
			close(bfs.release)
			if p := <-done; p == nil {
				t.Fatal("Layout returned nil after concurrent Close")
			}
			fs.mu.Lock()
			if fs.recs != nil || fs.chains != nil || fs.sysFamilies != nil || fs.colorTable.pages.Load() != nil {
				fs.mu.Unlock()
				t.Fatalf("closed FontSystem mutated or resurrected maps/tables: recs=%v chains=%v sysFamilies=%v colorTable=%v",
					fs.recs != nil, fs.chains != nil, fs.sysFamilies != nil, fs.colorTable.pages.Load() != nil)
			}
			if fs.serifDiscovered != serifBefore {
				fs.mu.Unlock()
				t.Fatalf("ensureSerif ran after concurrent Close: before=%v after=%v", serifBefore, fs.serifDiscovered)
			}
			fs.mu.Unlock()
			if n := lookupCalls.Load(); n != 0 {
				t.Fatalf("lookupSysFamily called %d times after concurrent Close, want 0", n)
			}
		})
	}

	// Case 2: Close while registerAppFont is unlocked inside sameBlobLocked.
	t.Run("sameBlobLocked", func(t *testing.T) {
		fs := newGoFS(t)
		oldBFS := &barrierFS{
			base:    fstest.MapFS{"old.ttf": &fstest.MapFile{Data: data, ModTime: time.Unix(10, 0)}},
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		if _, err := fs.RegisterFontFS(oldBFS, "old.ttf"); err != nil {
			t.Fatal(err)
		}
		newFS := fstest.MapFS{"new.ttf": &fstest.MapFile{Data: slices.Clone(data), ModTime: time.Unix(20, 0)}}
		oldBFS.armed.Store(true)
		errCh := make(chan error, 1)
		go func() {
			_, err := fs.RegisterFontFS(newFS, "new.ttf")
			errCh <- err
		}()
		<-oldBFS.entered
		fs.Close()
		close(oldBFS.release)
		if err := <-errCh; !errors.Is(err, errFontSystemClosed) {
			t.Fatalf("RegisterFontFS after concurrent Close = %v, want errFontSystemClosed", err)
		}
	})

	// Case 3: Close while NewBlocks is unlocked inside readSourceLocked.
	t.Run("NewBlocks", func(t *testing.T) {
		bfs := &barrierFS{
			base:    fstest.MapFS{"blk.ttf": &fstest.MapFile{Data: data, ModTime: time.Unix(10, 0)}},
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		fs := newGoFS(t)
		if _, err := fs.RegisterFontFS(bfs, "blk.ttf"); err != nil {
			t.Fatal(err)
		}
		bfs.armed.Store(true)
		done := make(chan *Blocks, 1)
		go func() {
			done <- fs.NewBlocks("Hello\nWorld", nil, Style{Size: 16, Family: name}, LayoutOptions{})
		}()
		<-bfs.entered
		fs.Close()
		close(bfs.release)
		b := <-done
		if b == nil || b.Paragraphs() < 1 {
			t.Fatal("NewBlocks returned invalid Blocks after concurrent Close")
		}
		// Ensure all mutating and read methods stay safe after Close.
		_ = b.LineHeight()
		_ = b.Baseline()
		_ = b.EmptyRightToLeft()
		b.Update("X", nil, 0, len(b.Text()), 1)
		b.SetOptions(LayoutOptions{MaxWidth: 100})
		b.SetStyle(Style{Size: 20})
		b.Reset("Y", nil, Style{Size: 12}, LayoutOptions{})
		if _, _, _, ok := b.ExtractEditSpan(0, 0); ok {
			t.Fatal("ExtractEditSpan succeeded after Close")
		}
	})

	// Case 4: Direct post-Close calls across public FontSystem entry points.
	t.Run("afterClose", func(t *testing.T) {
		fs := newGoFS(t)
		fs.Close()
		if m := fs.Metrics(Style{Size: 16}); m != (Metrics{}) {
			t.Fatalf("Metrics after Close = %+v", m)
		}
		if p := fs.Layout("Hello", Style{Size: 16}, LayoutOptions{}); p == nil {
			t.Fatal("Layout after Close returned nil")
		}
		if p := fs.LayoutRuns("Hello", []Run{{End: 5, Weight: WeightBold}}, Style{Size: 16}, LayoutOptions{}); p == nil {
			t.Fatal("LayoutRuns after Close returned nil")
		}
		fs.NextFrame()
		if _, err := fs.RegisterFont(data); !errors.Is(err, errFontSystemClosed) {
			t.Fatalf("RegisterFont after Close = %v, want errFontSystemClosed", err)
		}
		if _, ok := fs.ColorGlyph(1, 1, 16); ok {
			t.Fatal("ColorGlyph succeeded after Close")
		}
		if layers := fs.GlyphLayers(1, 1); layers != nil {
			t.Fatalf("GlyphLayers after Close = %+v", layers)
		}
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: 1, Glyph: 1, Size: 16}); ok {
			t.Fatal("RasterizeGlyph succeeded after Close")
		}
	})

	// Case 5: Direct defense-in-depth checks on internal helpers after Close.
	t.Run("closedDefenseInDepth", func(t *testing.T) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		fs.Close()
		probe := &faceRec{family: "P", path: "p.ttf"}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		fs.ensureSerif()
		if got := fs.resolveSystemFamily("Missing"); got != nil {
			t.Fatalf("resolveSystemFamily after Close = %v, want nil", got)
		}
		if fs.mapsRune(probe, 'a') {
			t.Fatal("mapsRune after Close returned true")
		}
		if cm := fs.coverage(probe); cm != nil {
			t.Fatalf("coverage after Close = %v, want nil", cm)
		}
		if got := fs.register(probe); got != probe || probe.id != 0 {
			t.Fatalf("register after Close mutated probe: got=%p id=%d", got, probe.id)
		}
		if got := fs.obliqueTwin(probe); got != probe || probe.obliqueTwin != nil {
			t.Fatalf("obliqueTwin after Close mutated probe")
		}
		if got := fs.boldTwin(probe); got != probe || probe.boldTwin != nil {
			t.Fatalf("boldTwin after Close mutated probe")
		}
		if fs.recs != nil || fs.sysFamilies != nil || fs.cmaps != nil || fs.colorTable.pages.Load() != nil {
			t.Fatalf("closed helpers resurrected state: recs=%v sysFamilies=%v cmaps=%v colorTable=%v",
				fs.recs != nil, fs.sysFamilies != nil, fs.cmaps != nil, fs.colorTable.pages.Load() != nil)
		}
	})
}
