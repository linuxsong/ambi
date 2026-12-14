//go:build darwin && !ios && arm64

package darwin

import (
	"image"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestWebViewSnapshotReentry(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		for _, mode := range []platform.HostMode{platform.HostLive, platform.HostHidden} {
			// An open dialog makes takeSnapshot post a deferred failure, so
			// both completions can be driven here without opening WebKit.
			a := &app{}
			h := &webHost{
				w:        &window{app: a, scale: 2},
				view:     1,
				spec:     platform.HostSpec{Mode: platform.HostSnapshot, Occlude: platform.Rect{W: 20, H: 10}},
				requests: map[uint64]webRequest{1: {kind: webRequestConfirm}},
			}
			h.refreshSnapshot()
			reenter := func() {
				h.spec.Mode = mode
				h.refreshSnapshot()
				h.spec.Mode = platform.HostSnapshot
				h.refreshSnapshot()
			}
			reenter()
			if len(a.queue) != 2 {
				t.Errorf("exit via %v: got %d captures, want 2 for the same crop", mode, len(a.queue))
				continue
			}
			a.queue[0]()
			if h.ready {
				t.Errorf("exit via %v: stale completion marked new capture ready", mode)
			}
			a.queue[1]()
			if !h.ready {
				t.Errorf("exit via %v: current completion ignored", mode)
			}
			reenter()
			if len(a.queue) != 3 || h.ready {
				t.Errorf("exit via %v: failed capture blocked retry", mode)
			}
		}
	})
}

func TestWebViewSnapshotTextureProbe(t *testing.T) {
	requireVisibleGUI(t)
	if os.Getenv("AMBI_WEBVIEW_TEXTURE_PROBE") != "1" {
		t.Skip("set AMBI_WEBVIEW_TEXTURE_PROBE=1 for 500 live WebKit captures")
	}
	p := openProbeWindow(t, 0, 300, 220)
	s := p.spec
	s.Mode = platform.HostSnapshot
	const key, captures = 1, 500
	var sc scene.Scene
	var h *webHost
	var before, stats gpu.Stats
	var cacheBytes uint64
	onMain(t, func() {
		h = p.w.webHosts[s.ID]
		before = p.ctx.Stats()
	})
	start := time.Now()
	for i := range captures {
		// A changed crop requests a fresh capture without changing its
		// size, image identity or the WKWebView that produced it.
		s.Occlude = platform.Rect{X: s.Rect.X + 20 + float32(i%2)*4, Y: s.Rect.Y + 10, W: 90, H: 75}
		onMain(t, func() { p.w.SyncHosts([]platform.HostSpec{s}) })
		waitFor(t, "fresh snapshot", 5*time.Second, func() bool {
			var ready bool
			onMain(t, func() { ready = h.ready && h.capture == h.captureRect(s) })
			return ready
		})
		var size uint64
		onMain(t, func() {
			if p.w.webHosts[s.ID] != h || h.snapshot.Pixels == nil {
				panic("expected a fresh snapshot from the same host")
			}
			pixels := h.snapshot.Pixels.(*image.RGBA)
			size = uint64(pixels.Bounds().Dx() * pixels.Bounds().Dy() * 4)
			sc.Reset(p.pw, p.ph, scene.Color{A: 1})
			sc.AddImage(scene.Image{
				Bounds: scene.Rect{X: s.Occlude.X * p.scale, Y: s.Occlude.Y * p.scale, W: s.Occlude.W * p.scale, H: s.Occlude.H * p.scale},
				Src:    pixels, Key: key, Version: uint64(i + 1), Opacity: 1,
			})
			end := p.w.BeginHostFrame([]platform.HostSpec{s})
			err := p.surface.Render(&sc, nil)
			end(err == nil)
			if err != nil {
				panic(err)
			}
			stats = p.ctx.Stats()
		})
		if i == 0 {
			cacheBytes = size
		}
		if stats.ImagesCached != 1 || stats.ImageCacheBytes != cacheBytes || size != cacheBytes || stats.ImageUploads-before.ImageUploads != uint64(i+1) {
			t.Fatalf("capture %d: stats %+v, want one texture (%d bytes) and %d uploads", i+1, stats, cacheBytes, i+1)
		}
	}
	t.Logf("%d WebKit captures/presentations in %s; uploads=%d textures=%d bytes=%d", captures, time.Since(start).Round(time.Millisecond),
		stats.ImageUploads-before.ImageUploads, stats.ImagesCached, stats.ImageCacheBytes)
	onMain(t, func() {
		p.w.SyncHosts(nil)
		sc.Reset(p.pw, p.ph, scene.Color{A: 1})
		if err := p.surface.Render(&sc, nil); err != nil {
			panic(err)
		}
		p.ctx.ReleaseImages([]uint64{key})
		stats = p.ctx.Stats()
	})
	if stats.ImagesCached != 0 || stats.ImageCacheBytes != 0 {
		t.Fatalf("destroy left a snapshot texture in cache: %+v", stats)
	}
}
