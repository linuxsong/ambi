package ui

import (
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type webSnapshotTextureSurface struct {
	images    map[uint64]scene.Image
	nextError error
}

func (*webSnapshotTextureSurface) Configure(int, int) error { return nil }
func (*webSnapshotTextureSurface) Close()                   {}
func (s *webSnapshotTextureSurface) Render(sc *scene.Scene, _ scene.GlyphRasterizer) error {
	for _, im := range sc.Images {
		if im.Host {
			s.images[im.Key] = im
		}
	}
	err := s.nextError
	s.nextError = nil
	return err
}

func (s *webSnapshotTextureSurface) releaseImages(keys []uint64) {
	for _, key := range keys {
		delete(s.images, key)
	}
}

func TestWebViewSnapshotTextureLifecycle(t *testing.T) {
	present, covered := true, true
	v := newView(func(*Cx) Element {
		d := Div().ID("root").Size(200)
		if present {
			d.Child(WebView("wv").Width(160).Height(120))
		}
		if covered {
			d.Child(Anchored(Div().Size(30).Background(RGB(0x223344))).Position(10, 10))
		}
		return d
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	pixels := liveRepaintPixels(40, 30, 20)
	native := &incrementalHostWindow{snapshot: platform.HostImage{Pixels: pixels}}
	surface := &webSnapshotTextureSurface{images: make(map[uint64]scene.Image)}
	h.do(func() {
		w := h.w
		w.plat, w.surface = native, surface
		defer func() { w.plat, w.surface = nil, nil }()
		w.markDirty()
		w.produceFrame(true)
		if len(w.presented.scene.Images) != 1 {
			t.Errorf("initial snapshot frame has %d images, want one", len(w.presented.scene.Images))
			return
		}
		old := w.presented.scene.Images[0]
		snapshot := func() {
			w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
			w.produceFrame(true)
		}
		pixels.SetRGBA(0, 0, color.RGBA{R: 70, A: 255})
		snapshot()
		current := surface.images[old.Key]
		if len(surface.images) != 1 || current.Version <= old.Version || current.Src.RGBAAt(0, 0).R != 70 {
			t.Errorf("refresh did not update the one snapshot texture: %+v", surface.images)
		}
		if got := old.Src.RGBAAt(0, 0).R; got != 20 {
			t.Errorf("the platform's recycled buffer changed an old frame's pixels: %d", got)
		}
		covered = false
		w.invalidate(v)
		w.produceFrame(true)
		if len(surface.images) != 1 || len(w.presented.scene.Images) != 1 {
			t.Error("transition to Live discarded the fallback snapshot")
		}
		native.snapshot = platform.HostImage{}
		surface.nextError = errSkipped
		snapshot()
		if len(surface.images) != 0 {
			t.Errorf("clearing the native snapshot retained textures after the next attempt: %+v", surface.images)
		}
		snapshot()
		covered = true
		native.snapshot.Pixels = pixels
		w.invalidate(v)
		w.produceFrame(true)
		if got := surface.images[old.Key]; len(surface.images) != 1 || got.Version <= current.Version {
			t.Errorf("returning to Snapshot did not reuse the snapshot identity: %+v", surface.images)
		}
		present = false
		w.invalidate(v)
		w.produceFrame(true)
		if len(surface.images) != 0 {
			t.Errorf("removing the host retained snapshot textures: %+v", surface.images)
		}
	})
	noErrors(t, h)
}

func TestImageDataCopiesHaveDistinctVersions(t *testing.T) {
	a := NewImage(liveRepaintPixels(1, 1, 20))
	b := *a
	a.Update(liveRepaintPixels(1, 1, 30))
	b.Update(liveRepaintPixels(1, 1, 40))
	if a.key != b.key || a.version == b.version {
		t.Fatalf("copies have keys %d/%d and versions %d/%d", a.key, b.key, a.version, b.version)
	}
}
