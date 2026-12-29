package netimage_test

import (
	"fmt"
	"image/color"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/netimage"
)

type imageViewComp struct {
	id  string
	res *core.Resource[*core.ImageData]
}

func (c *imageViewComp) Build(cx *core.Cx) core.Element {
	snap := c.res.Get(cx)
	label := snap.Phase.String()
	var img *core.ImageData
	if snap.HasData && snap.Data != nil {
		w, h := snap.Data.Size()
		label = fmt.Sprintf("%s:%dx%d", snap.Phase.String(), w, h)
		img = snap.Data
	}
	return core.Column(
		core.Text(label).ID(c.id+"-status"),
		core.Canvas(func(p *core.Painter) {
			if img != nil {
				p.DrawImage(img, core.Rect{Width: 32, Height: 32})
			}
		}).Style(core.NewStyle().Width(32).Height(32).Build()),
	)
}

func TestResourceURLHeadlessLifecycleAndUnmountCancel(t *testing.T) {
	pngBytes := encodeTestPNG(t, 8, 6, color.RGBA{R: 40, G: 80, B: 120, A: 255})
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)

	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			started <- struct{}{}
			select {
			case <-gate:
				return okImageResponse(r, pngBytes, "max-age=600"), nil
			case <-r.Context().Done():
				canceled <- struct{}{}
				return nil, r.Context().Err()
			}
		}),
	})
	defer l.Close()

	// 1. Full lifecycle: Idle -> Loading -> Ready with Painter.DrawImage + VerifyIncremental.
	urlState := core.NewState("")
	root := core.Mount(func(ic *core.InitContext) *imageViewComp {
		c := &imageViewComp{id: "main"}
		c.res = l.ResourceURL(ic, func(rc core.ReadContext) (string, bool) {
			u := urlState.Get(rc)
			return u, u != ""
		}, netimage.WithVersion("v1"))
		return c
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()

	infoIdle, err := dev.Inspect(h, "main-status")
	if err != nil || infoIdle.Text == nil || infoIdle.Text.Content != "Idle" {
		t.Fatalf("initial status = %+v (err=%v), want Idle", infoIdle.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental(Idle) = %v", err)
	}

	h.Run(func(*core.App) {
		urlState.Set("https://cdn.example.com/hero.png")
	})
	<-started

	infoLoading, err := dev.Inspect(h, "main-status")
	if err != nil || infoLoading.Text == nil || infoLoading.Text.Content != "Loading" {
		t.Fatalf("loading status = %+v (err=%v), want Loading", infoLoading.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental(Loading) = %v", err)
	}

	close(gate)
	h.Settle()

	infoReady, err := dev.Inspect(h, "main-status")
	if err != nil || infoReady.Text == nil || infoReady.Text.Content != "Ready:8x6" {
		t.Fatalf("ready status = %+v (err=%v), want Ready:8x6", infoReady.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental(Ready) = %v", err)
	}

	// 2. Unmounting component while Resource load is in flight cancels the transport request cleanly.
	gate2 := make(chan struct{})
	defer close(gate2)
	started2 := make(chan struct{}, 2)
	canceled2 := make(chan struct{}, 2)
	l2 := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			started2 <- struct{}{}
			select {
			case <-gate2:
				return okImageResponse(r, pngBytes, "no-store"), nil
			case <-r.Context().Done():
				canceled2 <- struct{}{}
				return nil, r.Context().Err()
			}
		}),
	})
	defer l2.Close()

	mounted := core.NewState(true)
	unmountRoot := core.Func(func(cx *core.Cx) core.Element {
		if !mounted.Get(cx) {
			return core.Text("unmounted").ID("unmounted")
		}
		return core.Mount(func(ic *core.InitContext) *imageViewComp {
			c := &imageViewComp{id: "child"}
			c.res = l2.ResourceURL(ic, func(core.ReadContext) (string, bool) {
				return "https://cdn.example.com/unmount.png", true
			})
			return c
		})
	})

	h2 := dev.NewHeadless(unmountRoot, dev.WithVerifyIncremental(true))
	defer h2.Close()
	<-started2

	h2.Run(func(*core.App) {
		mounted.Set(false)
	})

	select {
	case <-canceled2:
	case <-time.After(2 * time.Second):
		t.Fatal("unmounting Resource component did not cancel in-flight load")
	}
	h2.Settle()
	if err := h2.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after unmount = %v", err)
	}
}

func TestResourceIsolatedHandlesAcrossComponents(t *testing.T) {
	pngBytes := encodeTestPNG(t, 6, 4, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var hits atomic.Int32
	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			return okImageResponse(r, pngBytes, "max-age=600"), nil
		}),
	})
	defer l.Close()

	var compA, compB *imageViewComp
	root := core.Func(func(*core.Cx) core.Element {
		return core.Column(
			core.Mount(func(ic *core.InitContext) *imageViewComp {
				c := &imageViewComp{id: "a"}
				c.res = l.Resource(ic, func(core.ReadContext) (netimage.Request, bool) {
					return netimage.Request{URL: "https://cdn.example.com/shared-res.png"}, true
				})
				compA = c
				return c
			}),
			core.Mount(func(ic *core.InitContext) *imageViewComp {
				c := &imageViewComp{id: "b"}
				c.res = l.Resource(ic, func(core.ReadContext) (netimage.Request, bool) {
					return netimage.Request{URL: "https://cdn.example.com/shared-res.png"}, true
				})
				compB = c
				return c
			}),
		)
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()
	h.Settle()

	var snapA, snapB core.ResourceSnapshot[*core.ImageData]
	h.Run(func(*core.App) {
		snapA = compA.res.Peek()
		snapB = compB.res.Peek()
	})
	if snapA.Phase != core.ResourceReady || snapB.Phase != core.ResourceReady {
		t.Fatalf("phases = (%v, %v), want Ready/Ready", snapA.Phase, snapB.Phase)
	}
	if snapA.Data == nil || snapB.Data == nil {
		t.Fatal("expected non-nil ImageData in both components")
	}
	if snapA.Data == snapB.Data {
		t.Fatalf("two components received identical *core.ImageData pointer %p", snapA.Data)
	}
	if hits.Load() != 1 {
		t.Fatalf("shared URL network hits = %d, want 1", hits.Load())
	}

	// Mutating component A's Resource to a replacement image leaves component B and Loader cache untouched.
	replacement := core.NewImage(nil)
	h.Run(func(*core.App) {
		compA.res.Mutate(replacement)
	})
	h.Settle()

	var postA, postB core.ResourceSnapshot[*core.ImageData]
	h.Run(func(*core.App) {
		postA = compA.res.Peek()
		postB = compB.res.Peek()
	})
	if postA.Data != replacement {
		t.Fatal("component A did not receive mutated replacement handle")
	}
	if w, ht := postB.Data.Size(); w != 6 || ht != 4 {
		t.Fatalf("component B image affected by A.Mutate: size = %dx%d, want 6x4", w, ht)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Mutate = %v", err)
	}

	// Package-level Resource/ResourceURL delegate cleanly (tested with idle source so 0 network calls).
	pkgRoot := core.Mount(func(ic *core.InitContext) *imageViewComp {
		c := &imageViewComp{id: "pkg"}
		c.res = netimage.ResourceURL(ic, func(core.ReadContext) (string, bool) {
			return "", false
		})
		_ = netimage.Resource(ic, func(core.ReadContext) (netimage.Request, bool) {
			return netimage.Request{}, false
		})
		return c
	})
	hPkg := dev.NewHeadless(pkgRoot, dev.WithVerifyIncremental(true))
	defer hPkg.Close()
	if err := hPkg.VerifyIncremental(); err != nil {
		t.Fatalf("package-level Resource VerifyIncremental = %v", err)
	}
}
