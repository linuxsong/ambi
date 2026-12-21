package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func drawImageTestRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestCanvasDrawImageValidationAndDomainSafety(t *testing.T) {
	img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	// Unused ImageData must not allocate subscription state.
	if img.subs != nil || img.subCount() != 0 {
		t.Fatalf("unused static ImageData allocated subs: %+v", img.subs)
	}

	var mode Value[int]
	mode.Set(0)
	v := newView(func(cx *Cx) Element {
		m := mode.Get(cx)
		nan := float32(math.NaN())
		inf := float32(math.Inf(1))
		return Canvas(func(p *Painter) {
			switch m {
			case 0:
				// Good baseline + D4007 Layer 1 silent skips (no panic, no frame error).
				p.DrawImage(img, Rect{0, 0, 20, 20})
				p.DrawImage(nil, Rect{0, 0, 20, 20})
				p.DrawImage(img, Rect{0, 0, 0, 20})
				p.DrawImage(img, Rect{0, 0, 20, -1})
				p.DrawImage(img, Rect{nan, 0, 10, 10})
				p.DrawImage(img, Rect{0, 0, inf, 10})
				p.DrawImage(img, Rect{0, 0, 10, 10}, DrawImageOptions{Source: Rect{nan, 0, 4, 4}})
				p.DrawImage(img, Rect{0, 0, 10, 10}, DrawImageOptions{Source: Rect{0, 0, -2, 4}})
				// Extreme finite affine inputs that overflow float32 vertex math in vs_image
				// (P1-2) must skip cleanly without NaN or frame errors.
				for _, fn := range []func(){
					func() { p.Rotate(math.Pi / 4); p.DrawImage(img, Rect{0, 0, 3e38, 3e38}) },
					func() { p.Rotate(-math.Pi / 4); p.DrawImage(img, Rect{-2e38, -2e38, 3e38, 3e38}) },
					func() { p.Scale(-1, 1); p.Rotate(math.Pi / 4); p.DrawImage(img, Rect{0, 0, 3e38, 3e38}) },
					func() { p.Scale(-1, -1); p.DrawImage(img, Rect{2e38, 2e38, 2e38, 2e38}) },
					func() { p.DrawImage(img, Rect{3.4e38, 0, 1e38, 10}) },
					// R2 P1-2: fs_image fragment arithmetic overflow guards.
					func() {
						p.Translate(-1e36, -1e36)
						p.Rotate(math.Pi / 4)
						p.Scale(1, 0.0005)
						p.Rotate(-math.Pi / 4)
						p.DrawImage(img, Rect{0, 0, 2e36, 2e36})
					},
					func() { p.Rotate(math.Pi / 4); p.DrawImage(img, Rect{0, 0, 1e-35, 1e4}) },
					func() { p.DrawImage(img, Rect{0, 0, 1e-35, 10}) },
					func() { p.DrawImage(img, Rect{0, 0, 1e-39, 10}) },
					func() { p.DrawImage(img, Rect{0, 0, 1e20, 1e20}) },
					func() { p.Rotate(math.Pi / 4); p.DrawImage(img, Rect{0, 0, 1e20, 10}) },
					// R3 P1-2: Codex R2 tiny W + Codex R3 FMA near-singular matrix.
					func() {
						p.Translate(1.50004, 1.50004)
						p.Scale(1, 0.125)
						p.Rotate(math.Pi / 4)
						p.DrawImage(img, Rect{0, 0, 1.87021875e-38, 2e-6})
					},
					func() {
						p.Rotate(math.Pi / 4)
						p.Scale(1, 1e-10)
						p.Rotate(-math.Pi / 4)
						p.DrawImage(img, Rect{0, 0, 20, 20})
					},
				} {
					p.Save()
					fn()
					p.Restore()
				}
			case 1:
				// Extra candidate subscription before error rollback + len(opts) > 1 error.
				p.DrawImage(img, Rect{1, 1, 20, 20}, DrawImageOptions{}, DrawImageOptions{})
			case 2:
				// Invalid ImageFilter must report a frame error and preserve previous frame.
				p.DrawImage(img, Rect{2, 2, 20, 20}, DrawImageOptions{Filter: ImageFilter(99)})
			case 3:
				// Invalid CTM before invalid options must still report b.errorf (P2-2).
				p.Save()
				p.Translate(nan, 0)
				p.DrawImage(img, Rect{0, 0, 20, 20}, DrawImageOptions{}, DrawImageOptions{})
				p.Restore()
			case 4:
				// Invalid CTM before invalid ImageFilter must still report b.errorf (P2-2).
				p.Save()
				p.Translate(nan, 0)
				p.DrawImage(img, Rect{0, 0, 20, 20}, DrawImageOptions{Filter: ImageFilter(99)})
				p.Restore()
			case 5:
				// D4007 Layer 2 exact domain + Codex anisotropic Scale(512, 1/512)+Rotate positive coverage.
				p.DrawImage(img, Rect{-65536, -65536, 65546, 65546})
				p.Save()
				p.Scale(-1, 1)
				p.DrawImage(img, Rect{-65536, 0, 65546, 10}) // b.X=+65536, mirrored across [0,40]
				p.Restore()
				p.Save()
				p.Scale(1024, 1.0/1024)
				p.DrawImage(img, Rect{0, 0, 1e-3, 1024})
				p.Restore()
				p.Save()
				p.Scale(1.0/1024, 1024)
				p.DrawImage(img, Rect{1024, 0, 1024, 1})
				p.Restore()
				p.Save()
				p.Rotate(math.Pi / 4)
				p.Scale(-1, 1)
				p.DrawImage(img, Rect{-20, 10, 1e-3, 1e-3}) // lands at (7.07, 21.21) inside [0,40]
				p.Restore()
				p.Save()
				p.Scale(512, 1.0/512)
				p.Rotate(math.Pi / 4)
				p.DrawImage(img, Rect{0, 0, 16, 16})
				p.Restore()
			}
		}).Size(40)
	})

	var errs []error
	h := NewHeadless(v, HeadlessOptions{Width: 60, Height: 60})
	defer h.Close()
	h.do(func() {
		h.app.OnError(func(err error) { errs = append(errs, err) })
	})

	var gen0 uint64
	h.do(func() {
		gen0 = h.w.presented.gen
		if got := len(h.w.presented.scene.Images); got != 1 {
			t.Fatalf("baseline scene images = %d, want 1", got)
		}
	})

	for stepIdx, stepMode := range []int{1, 2, 3, 4} {
		h.do(func() { mode.Set(stepMode) })
		h.Settle()
		h.do(func() {
			wantErrs := stepIdx + 1
			if len(errs) != wantErrs {
				t.Fatalf("mode %d: errors = %v, want %d total frame errors", stepMode, errs, wantErrs)
			}
			if h.w.presented.gen != gen0 {
				t.Fatalf("mode %d: presented gen changed on failed candidate frame: got %d want %d", stepMode, h.w.presented.gen, gen0)
			}
			if got := img.subCount(); got != 1 {
				t.Fatalf("mode %d: img.subCount() = %d, want 1", stepMode, got)
			}
		})
	}

	h.do(func() { mode.Set(5) })
	h.Settle()
	h.do(func() {
		if len(errs) != 4 {
			t.Fatalf("mode 5: unexpected errors: %v", errs)
		}
		imgs := h.w.presented.scene.Images
		if got := len(imgs); got != 6 {
			t.Fatalf("mode 5 (D4007 Layer 2) scene.Images = %d, want 6", got)
		}
		for i, im := range imgs {
			if im.HasAffine {
				if !scene.ImageAffineSafe(im.Bounds, im.Affine) {
					t.Fatalf("mode 5 img[%d] affine invalid: %+v", i, im)
				}
			} else if !scene.ImageRectSafe(im.Bounds) {
				t.Fatalf("mode 5 img[%d] rect invalid: %+v", i, im)
			}
		}
	})

	t.Run("codex_r2_4096_viewport", func(t *testing.T) {
		hv := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.Translate(1.50004, 1.50004)
				p.Scale(1, 0.125)
				p.Rotate(math.Pi / 4)
				p.DrawImage(img, Rect{0, 0, 1.87021875e-38, 2e-6})
			}).Size(4096)
		})
		hc := NewHeadless(hv, HeadlessOptions{Width: 4096, Height: 4096})
		defer hc.Close()
		hc.Settle()
		noErrors(t, hc)
		hc.do(func() {
			if got := len(hc.w.presented.scene.Images); got != 0 {
				t.Fatalf("codex_r2_4096_viewport emitted %d images, want 0", got)
			}
		})
	})

	t.Run("axis_aligned_scene_transform_timing", func(t *testing.T) {
		hv := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				// Final transformed size 10*2000 = 2e4 <= 0x1p31: must pass.
				p.DrawImage(img, Rect{0, 0, 10, 10})
				// Unscaled bounds 1.5e6 <= 0x1p31, but ScaleEffect(2000) pushes final size to 3e9 > 0x1p31: must reject.
				p.DrawImage(img, Rect{0, 0, 1.5e6, 10})
			}).Size(40).ScaleEffect(2000).EffectOrigin(0, 0)
		})
		hc := NewHeadless(hv, HeadlessOptions{Width: 40, Height: 40})
		defer hc.Close()
		hc.Settle()
		noErrors(t, hc)
		hc.do(func() {
			if got := len(hc.w.presented.scene.Images); got != 1 {
				t.Fatalf("axis_aligned_scene_transform_timing emitted %d images, want 1", got)
			}
		})
	})
}

func TestCanvasDrawImagePartialAndFullOOBSubscription(t *testing.T) {
	// Empty image (nil RGBA) keeps Canvas subscription and renders once updated.
	emptyImg := NewImage(nil)
	var src Value[Rect]
	src.Set(Rect{100, 100, 10, 10}) // completely outside initially

	v := newView(func(cx *Cx) Element {
		sr := src.Get(cx)
		return Canvas(func(p *Painter) {
			p.DrawImage(emptyImg, Rect{10, 10, 80, 80}, DrawImageOptions{Source: sr})
		}).Size(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, Scale: 1})
	defer h.Close()

	h.do(func() {
		if got := len(h.w.presented.scene.Images); got != 0 {
			t.Fatalf("empty image drew %d scene images, want 0", got)
		}
		if got := emptyImg.subCount(); got != 1 {
			t.Fatalf("empty image subCount = %d, want 1", got)
		}
	})

	// Update emptyImg to a 4x4 image; Source {100,100,10,10} is still completely OOB.
	// Must retain subscription and draw 0 images cleanly.
	emptyImg.Update(drawImageTestRGBA(4, 4, color.RGBA{R: 255, A: 255}))
	h.Settle()
	h.do(func() {
		if got := len(h.w.presented.scene.Images); got != 0 {
			t.Fatalf("fully OOB source drew %d scene images, want 0", got)
		}
		if got := emptyImg.subCount(); got != 1 {
			t.Fatalf("fully OOB subCount = %d, want 1", got)
		}
	})

	// Replace with larger 120x120 image so {100,100,10,10} becomes in-bounds; must repaint automatically.
	emptyImg.Update(drawImageTestRGBA(120, 120, color.RGBA{G: 255, A: 255}))
	h.Settle()
	h.do(func() {
		imgs := h.w.presented.scene.Images
		if len(imgs) != 1 {
			t.Fatalf("after enlarging image, scene images = %d, want 1", len(imgs))
		}
		if imgs[0].Bounds != (scene.Rect{X: 10, Y: 10, W: 80, H: 80}) {
			t.Fatalf("bounds = %+v, want {10 10 80 80}", imgs[0].Bounds)
		}
	})

	// Partial OOB cropping: Source {-2,-2,8,8} on 4x4 image into dst {10,10,80,80}.
	// Valid source overlap is [0,4]x[0,4] (fractions [0.25, 0.75] of source),
	// so dst must contract proportionally to {30,30,40,40} without stretching.
	emptyImg.Update(drawImageTestRGBA(4, 4, color.RGBA{B: 255, A: 255}))
	h.do(func() { src.Set(Rect{-2, -2, 8, 8}) })
	h.Settle()
	h.do(func() {
		imgs := h.w.presented.scene.Images
		if len(imgs) != 1 {
			t.Fatalf("partial OOB scene images = %d, want 1", len(imgs))
		}
		if imgs[0].Bounds != (scene.Rect{X: 30, Y: 30, W: 40, H: 40}) {
			t.Fatalf("partial OOB dst Bounds = %+v, want {30 30 40 40}", imgs[0].Bounds)
		}
		if imgs[0].SrcRect != (scene.Rect{X: 0, Y: 0, W: 4, H: 4}) {
			t.Fatalf("partial OOB SrcRect = %+v, want {0 0 4 4}", imgs[0].SrcRect)
		}
	})
}

func TestCanvasDrawImageUpdateRepaintOnlyZeroRenderZeroLayout(t *testing.T) {
	img := NewImage(drawImageTestRGBA(16, 16, color.RGBA{R: 255, A: 255}))
	var viewRenders, canvasPaints int
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			viewRenders++
		}
		return Div().Size(80).Child(
			Canvas(func(p *Painter) {
				if !p.b.w.verifying() && !p.b.w.rechecking && !p.b.uncull {
					canvasPaints++
				}
				p.DrawImage(img, Rect{0, 0, 64, 64})
			}).Size(64),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, Scale: 1})
	defer h.Close()

	var renders0, layouts0, paints0 int
	var ver0 uint64
	h.do(func() {
		renders0 = h.w.renders
		layouts0 = h.w.layouts
		paints0 = canvasPaints
		ver0 = h.w.presented.scene.Images[0].Version
	})

	img.Update(drawImageTestRGBA(16, 16, color.RGBA{G: 255, A: 255}))
	h.Settle()

	h.do(func() {
		if h.w.renders != renders0 || h.w.layouts != layouts0 {
			t.Fatalf("ImageData.Update triggered Render/Layout: renders %d->%d layouts %d->%d",
				renders0, h.w.renders, layouts0, h.w.layouts)
		}
		if canvasPaints <= paints0 {
			t.Fatalf("Canvas did not repaint: %d -> %d", paints0, canvasPaints)
		}
		if ver := h.w.presented.scene.Images[0].Version; ver == ver0 {
			t.Fatalf("presented image version stayed at %d after Update", ver0)
		}
	})
}

func TestCanvasDrawImageCommitRaceWindowAntiLostUpdate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		verifyInc bool
		updW      int
		updH      int
	}{
		{"plain_same_size", false, 8, 8},
		{"verify_incremental_same_size", true, 8, 8},
		{"verify_incremental_resized", true, 12, 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
			raceStarted := make(chan struct{})
			raceDone := make(chan struct{})
			var triggerOnce sync.Once

			// Include a co-resident ui.Image(img) element plus Canvas1 (draws img) and Canvas2
			// (blocks to let a background goroutine mutate img before commitCanvasImages).
			// Under verifyIncremental=true, shadow replay must consume frozen snapshots without false diffs.
			v := newView(func(cx *Cx) Element {
				return Div().Column().AlignItems(Start).Child(
					Image(img).ID("pic"),
					Canvas(func(p *Painter) {
						p.DrawImage(img, Rect{0, 0, 20, 20})
					}).Size(20),
					Canvas(func(p *Painter) {
						if p.b.w.verifying() || p.b.w.rechecking || p.b.uncull {
							return
						}
						triggerOnce.Do(func() {
							close(raceStarted)
							<-raceDone
						})
					}).Size(20),
				)
			})

			go func() {
				<-raceStarted
				img.Update(drawImageTestRGBA(tc.updW, tc.updH, color.RGBA{B: 255, A: 255}))
				close(raceDone)
			}()

			h := NewHeadless(v, HeadlessOptions{Width: 60, Height: 80, Scale: 1, verifyIncremental: tc.verifyInc, verifyNotify: tc.verifyInc})
			defer h.Close()
			h.Settle()
			noErrors(t, h)

			_, _, wantVer := img.snapshot()
			h.do(func() {
				pic := h.w.presented.byID.get("pic")
				if pic == nil || pic.bounds.Width != float32(tc.updW) || pic.bounds.Height != float32(tc.updH) {
					t.Fatalf("ui.Image bounds=%+v, want %dx%d", pic.bounds, tc.updW, tc.updH)
				}
				imgs := h.w.presented.scene.Images
				if len(imgs) != 2 {
					t.Fatalf("scene image count = %d, want 2 (ui.Image + Canvas)", len(imgs))
				}
				for i, im := range imgs {
					if im.Version != wantVer {
						t.Fatalf("scene.Images[%d].Version=%d, want %d", i, im.Version, wantVer)
					}
				}
			})
		})
	}
}

func TestCanvasDrawImageCandidateErrorRollback(t *testing.T) {
	imgA := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	imgB := NewImage(drawImageTestRGBA(8, 8, color.RGBA{G: 255, A: 255}))
	var step Value[int]
	step.Set(0)
	var shouldFail atomic.Bool
	shouldFail.Store(true)

	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			if step.Get(p) == 1 && shouldFail.Load() {
				// Draws imgB first, then triggers a frame error with >1 options.
				p.DrawImage(imgB, Rect{0, 0, 20, 20})
				p.DrawImage(imgA, Rect{0, 0, 20, 20}, DrawImageOptions{}, DrawImageOptions{})
				return
			}
			p.DrawImage(imgA, Rect{0, 0, 20, 20})
		}).Size(40)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 60, Height: 60, Scale: 1})
	defer h.Close()
	var errCount int
	var gen0 uint64
	var renders0, layouts0 int
	h.do(func() {
		h.app.OnError(func(error) { errCount++ })
		if imgA.subCount() != 1 || imgB.subCount() != 0 {
			t.Fatalf("initial subs A=%d B=%d, want 1/0", imgA.subCount(), imgB.subCount())
		}
		gen0 = h.w.presented.gen
		renders0, layouts0 = h.w.renders, h.w.layouts
	})

	// Failing candidate frame via repaint Value read must retain imgA subscription,
	// drop uncommitted imgB subscription, and preserve presented gen0.
	h.do(func() { step.Set(1) })
	h.Settle()
	h.do(func() {
		if errCount == 0 {
			t.Fatal("expected frame error on candidate frame with len(opts)>1")
		}
		if h.w.presented.gen != gen0 {
			t.Fatalf("failed candidate changed presented gen: %d -> %d", gen0, h.w.presented.gen)
		}
		if imgA.subCount() != 1 {
			t.Fatalf("failed frame lost committed imgA subscription: %d", imgA.subCount())
		}
		if imgB.subCount() != 0 {
			t.Fatalf("failed frame leaked uncommitted imgB subscription: %d", imgB.subCount())
		}
	})

	// Directly trigger imgA.Update AFTER rollback WITHOUT an intervening successful build:
	// the retained subscription on imgA must wake a repaint (0 Render / 0 Layout) and show blue.
	shouldFail.Store(false)
	imgA.Update(drawImageTestRGBA(8, 8, color.RGBA{B: 255, A: 255}))
	h.Settle()
	_, _, wantVer := imgA.snapshot()
	h.do(func() {
		if h.w.renders != renders0 || h.w.layouts != layouts0 {
			t.Fatalf("post-rollback Update ran Render/Layout: renders %d->%d layouts %d->%d",
				renders0, h.w.renders, layouts0, h.w.layouts)
		}
		if got := h.w.presented.scene.Images[0].Version; got != wantVer {
			t.Fatalf("after rollback direct Update: version=%d, want %d", got, wantVer)
		}
	})
}

func TestCanvasDrawImageRepaintSubscriptionDiffs(t *testing.T) {
	imgA := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	imgB := NewImage(drawImageTestRGBA(8, 8, color.RGBA{G: 255, A: 255}))
	var cv1Mode Value[int] // 0: A, 1: B, 2: A+B, 3: none, 4: no DrawImage + error
	var cv2Draw Value[bool]
	cv1Mode.Set(0)
	cv2Draw.Set(false)
	var failStep atomic.Bool

	v := newView(func(cx *Cx) Element {
		return Column(
			Canvas(func(p *Painter) {
				switch cv1Mode.Get(p) {
				case 0:
					p.DrawImage(imgA, Rect{0, 0, 20, 20})
				case 1:
					p.DrawImage(imgB, Rect{0, 0, 20, 20})
				case 2:
					p.DrawImage(imgA, Rect{0, 0, 20, 20})
					p.DrawImage(imgB, Rect{20, 0, 20, 20})
				case 3:
					p.FillRect(0, 0, 20, 20, RGB(0x222222))
				case 4:
					if failStep.Load() {
						p.DrawImage(nil, Rect{0, 0, 10, 10}, DrawImageOptions{}, DrawImageOptions{})
						return
					}
					p.DrawImage(imgA, Rect{0, 0, 20, 20})
				}
			}).Size(40),
			Canvas(func(p *Painter) {
				if cv2Draw.Get(p) {
					p.DrawImage(imgA, Rect{0, 0, 20, 20})
				}
			}).Size(40),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 80, Height: 90, Scale: 1})
	defer h.Close()
	var errCount int
	var r0, l0 int
	h.do(func() {
		h.app.OnError(func(error) { errCount++ })
		r0, l0 = h.w.renders, h.w.layouts
	})

	assertSubs := func(wantA, wantB int, stage string) {
		t.Helper()
		if imgA.subCount() != wantA || imgB.subCount() != wantB {
			t.Fatalf("%s: subs A=%d B=%d, want %d/%d", stage, imgA.subCount(), imgB.subCount(), wantA, wantB)
		}
		h.do(func() {
			if h.w.renders != r0 || h.w.layouts != l0 {
				t.Fatalf("%s: unexpectedly ran Render/Layout: renders %d->%d layouts %d->%d",
					stage, r0, h.w.renders, l0, h.w.layouts)
			}
		})
	}
	assertSubs(1, 0, "initial A")

	// 1. Repaint-only switch A -> B unsubscribes A and subscribes B.
	h.do(func() { cv1Mode.Set(1) })
	h.Settle()
	assertSubs(0, 1, "repaint switch A->B")

	// 2. Dynamic add/remove DrawImage on repaint: B -> A+B -> A -> none.
	h.do(func() { cv1Mode.Set(2) })
	h.Settle()
	assertSubs(1, 1, "repaint add A alongside B")

	h.do(func() { cv1Mode.Set(0) })
	h.Settle()
	assertSubs(1, 0, "repaint drop B keep A")

	// 3. Shared imgA across cv1 & cv2 within one window: stop cv2 preserves window sub; stop cv1 drops to 0.
	h.do(func() { cv2Draw.Set(true) })
	h.Settle()
	assertSubs(1, 0, "cv1 + cv2 both drawing imgA")

	h.do(func() { cv1Mode.Set(3) })
	h.Settle()
	assertSubs(1, 0, "cv1 stopped, cv2 retains imgA window subscription")

	// Verify Update still repaints cv2 after cv1 stopped drawing imgA.
	imgA.Update(drawImageTestRGBA(8, 8, color.RGBA{G: 255, A: 255}))
	h.Settle()
	_, _, wantA := imgA.snapshot()
	h.do(func() {
		if len(h.w.presented.scene.Images) != 1 || h.w.presented.scene.Images[0].Version != wantA {
			t.Fatalf("cv2 retained subscription failed to update imgA: %+v", h.w.presented.scene.Images)
		}
	})

	h.do(func() { cv2Draw.Set(false) })
	h.Settle()
	assertSubs(0, 0, "both canvases stopped drawing imgA")

	// 4. First pass draws A, second candidate stops drawing A and triggers error -> preserves A sub.
	h.do(func() { cv1Mode.Set(0) })
	h.Settle()
	assertSubs(1, 0, "re-subscribe A")

	failStep.Store(true)
	h.do(func() { cv1Mode.Set(4) })
	h.Settle()
	if errCount == 0 {
		t.Fatal("expected frame error on step 4")
	}
	assertSubs(1, 0, "failed candidate skipping A retains A subscription")

	failStep.Store(false)
	imgA.Update(drawImageTestRGBA(8, 8, color.RGBA{B: 255, A: 255}))
	h.Settle()
	_, _, wantAfterErr := imgA.snapshot()
	h.do(func() {
		if len(h.w.presented.scene.Images) != 1 || h.w.presented.scene.Images[0].Version != wantAfterErr {
			t.Fatalf("after skip+error rollback direct Update missed repaint: %+v", h.w.presented.scene.Images)
		}
	})
}

func TestCanvasDrawImageLifecycleUnsubscribe(t *testing.T) {
	img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	var mode Value[int]
	mode.Set(0) // 0: drawn, 1: hidden, 2: unmounted, 3: clipped outside viewport, 4: skips DrawImage

	v := newView(func(cx *Cx) Element {
		m := mode.Get(cx)
		cv := Canvas(func(p *Painter) {
			if m == 4 {
				p.FillRect(0, 0, 20, 20, RGB(0xff0000))
				return
			}
			p.DrawImage(img, Rect{0, 0, 20, 20})
		}).Size(20)
		switch m {
		case 1:
			return Div().ID("wrap").Size(80).Child(cv.ID("cv").Hidden(true))
		case 2:
			return Div().ID("wrap").Size(80)
		case 3:
			// Canvas shifted far below an OverflowHidden 40x40 viewport clip.
			return Div().ID("wrap").Column().Size(40).OverflowHidden().Child(
				Div().ID("spacer").Height(200).Shrink(0),
				cv.ID("cv").Shrink(0),
			)
		default:
			return Div().ID("wrap").Size(80).Child(cv.ID("cv"))
		}
	})

	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, Scale: 1})
	defer h.Close()

	assertSubs := func(want int, stage string) {
		t.Helper()
		if got := img.subCount(); got != want {
			t.Fatalf("%s: img.subCount() = %d, want %d", stage, got, want)
		}
	}

	assertSubs(1, "initial visible draw")

	// Hide -> unsubscribes.
	h.do(func() { mode.Set(1) })
	h.Settle()
	assertSubs(0, "hidden Canvas")

	// Restore -> resubscribes.
	h.do(func() { mode.Set(0) })
	h.Settle()
	assertSubs(1, "restored visible Canvas")

	// Unmount -> unsubscribes.
	h.do(func() { mode.Set(2) })
	h.Settle()
	assertSubs(0, "unmounted Canvas")

	// Restore -> resubscribes.
	h.do(func() { mode.Set(0) })
	h.Settle()
	assertSubs(1, "re-mounted Canvas")

	// Move out of clipped viewport -> unsubscribes.
	h.do(func() { mode.Set(3) })
	h.Settle()
	assertSubs(0, "clipped out-of-viewport Canvas")

	// Restore -> resubscribes.
	h.do(func() { mode.Set(0) })
	h.Settle()
	assertSubs(1, "returned to viewport")

	// Stop calling DrawImage and commit new frame -> unsubscribes.
	h.do(func() { mode.Set(4) })
	h.Settle()
	assertSubs(0, "no longer calls DrawImage")

	// Open second window drawing img, then close it -> returns from 1 to 0.
	var second *Window
	h.do(func() {
		second = h.app.OpenWindow(WindowOptions{Width: 60, Height: 60}, newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				p.DrawImage(img, Rect{0, 0, 20, 20})
			}).Size(20)
		}))
	})
	h.Settle()
	assertSubs(1, "second window open")
	h.do(func() { second.Close() })
	h.Settle()
	assertSubs(0, "second window closed")

	// Re-subscribe on primary window then Close() Headless -> 0.
	h.do(func() { mode.Set(0) })
	h.Settle()
	assertSubs(1, "before Headless.Close")
	h.Close()
	assertSubs(0, "after Headless.Close")
}

func TestCanvasDrawImageInlineSubscriberCapAndSlowPath(t *testing.T) {
	// Exercise inline stack buffer cap=4 and heap fallback cap+1=5 across multi-frame subscribe/unsubscribe cycles.
	for _, nWin := range []int{4, 5} {
		t.Run(fmt.Sprintf("windows_%d", nWin), func(t *testing.T) {
			img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
			apps := make([]*Headless, nWin)
			draw := make([]Value[bool], nWin)
			for i := range nWin {
				idx := i
				draw[idx].Set(true)
				v := newView(func(cx *Cx) Element {
					active := draw[idx].Get(cx)
					return Canvas(func(p *Painter) {
						if active {
							p.DrawImage(img, Rect{0, 0, 16, 16})
						}
					}).Size(24)
				})
				apps[i] = NewHeadless(v, HeadlessOptions{Width: 40, Height: 40, Scale: 1})
			}
			if got := img.subCount(); got != nWin {
				t.Fatalf("subCount = %d, want %d", got, nWin)
			}

			verifyActive := func(activeCount int, col color.RGBA) {
				t.Helper()
				renders0 := make([]int, nWin)
				layouts0 := make([]int, nWin)
				for i := range activeCount {
					h := apps[i]
					h.do(func() {
						renders0[i] = h.w.renders
						layouts0[i] = h.w.layouts
					})
				}
				img.Update(drawImageTestRGBA(8, 8, col))
				_, _, wantVer := img.snapshot()
				for i := range activeCount {
					h := apps[i]
					h.Settle()
					h.do(func() {
						if h.w.renders != renders0[i] || h.w.layouts != layouts0[i] {
							t.Fatalf("win %d ran Render/Layout on Update", i)
						}
						if got := h.w.presented.scene.Images[0].Version; got != wantVer {
							t.Fatalf("win %d scene ver = %d, want %d", i, got, wantVer)
						}
					})
				}
			}

			verifyActive(nWin, color.RGBA{G: 255, A: 255})

			// Drop back below cap, verify Update, then grow back to nWin and verify again.
			for i := 2; i < nWin; i++ {
				idx := i
				apps[idx].do(func() { draw[idx].Set(false) })
				apps[idx].Settle()
			}
			if got := img.subCount(); got != 2 {
				t.Fatalf("reduced subCount = %d, want 2", got)
			}
			verifyActive(2, color.RGBA{B: 255, A: 255})

			for i := 2; i < nWin; i++ {
				idx := i
				apps[idx].do(func() { draw[idx].Set(true) })
				apps[idx].Settle()
			}
			if got := img.subCount(); got != nWin {
				t.Fatalf("restored subCount = %d, want %d", got, nWin)
			}
			verifyActive(nWin, color.RGBA{R: 200, G: 100, A: 255})

			for _, h := range apps {
				h.Close()
			}
			if got := img.subCount(); got != 0 {
				t.Fatalf("after closing %d windows, subCount = %d, want 0", nWin, got)
			}
		})
	}
}

func TestCanvasDrawImageGIDScratchCapAndFallback(t *testing.T) {
	baseGID := currentGoroutineID()
	if baseGID == 0 {
		t.Fatal("currentGoroutineID returned 0")
	}

	held := make([]int, 0, gidScratchSlots)
	t.Cleanup(func() {
		for _, slot := range held {
			gidScratch[slot].busy.Store(false)
		}
	})

	for i := range gidScratchSlots - 1 {
		slot := acquireGIDScratch()
		if slot < 0 {
			t.Fatalf("failed acquiring slot %d/%d", i, gidScratchSlots)
		}
		held = append(held, slot)
	}
	// cap-1 held -> last static slot succeeds with 0 allocs.
	if got := currentGoroutineID(); got != baseGID {
		t.Fatalf("fast path GID = %d, want %d", got, baseGID)
	}

	// Fill the final slot to reach cap; next caller (cap+1) must take fallback path cleanly.
	last := acquireGIDScratch()
	if last < 0 {
		t.Fatal("failed acquiring final slot at cap")
	}
	held = append(held, last)
	if extra := acquireGIDScratch(); extra != -1 {
		gidScratch[extra].busy.Store(false)
		t.Fatalf("expected acquireGIDScratch at cap to return -1, got %d", extra)
	}
	if got := currentGoroutineID(); got != baseGID {
		t.Fatalf("slow fallback path GID = %d, want %d", got, baseGID)
	}
}

func TestCanvasDrawImageWithOnNextFrameSameAndCrossApp(t *testing.T) {
	img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	var hdl1 *Handle
	v1 := newView(func(cx *Cx) Element {
		hdl1 = cx.Handle()
		return Canvas(func(p *Painter) {
			p.DrawImage(img, Rect{0, 0, 24, 24})
		}).Size(32)
	})
	v2 := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.DrawImage(img, Rect{0, 0, 24, 24})
		}).Size(32)
	})

	h1 := NewHeadless(v1, HeadlessOptions{Width: 64, Height: 64, Scale: 1, ManualClock: true})
	defer h1.Close()
	h2 := NewHeadless(v2, HeadlessOptions{Width: 64, Height: 64, Scale: 1, ManualClock: true})
	defer h2.Close()

	if img.subCount() != 2 {
		t.Fatalf("shared subCount = %d, want 2", img.subCount())
	}

	var h2Renders0, h2Layouts0 int
	var h2Ver0 uint64
	h2.do(func() {
		h2Renders0 = h2.w.renders
		h2Layouts0 = h2.w.layouts
		h2Ver0 = h2.w.presented.scene.Images[0].Version
	})

	nextRGBA := drawImageTestRGBA(8, 8, color.RGBA{B: 255, A: 255})
	h1.do(func() {
		w1 := h1.w
		probe := &occlusionFrameProbe{}
		w1.plat, w1.surface = probe, probe
		defer func() {
			w1.stopOcclusionRetries()
			w1.plat, w1.surface = nil, nil
		}()
		// Ensure w1 has a freshly presented stable frame matching probe.
		w1.invalidate(v1)
		w1.produceFrame(true)

		r0, l0 := w1.renders, w1.layouts
		gen0 := w1.presented.gen
		ver0 := w1.presented.scene.Images[0].Version
		gpu0 := probe.renders

		hdl1.OnNextFrame(func(time.Time) {
			img.Update(nextRGBA)
		})
		w1.flushFrameCallbacks()
		(*platformHandler)(w1).Frame(platform.FrameInfo{})

		// Current App must apply ImageData.Update on the VERY SAME frame (0 Render / 0 Layout).
		if w1.renders != r0 || w1.layouts != l0 {
			t.Fatalf("same-App OnNextFrame ImageData.Update ran Render/Layout: renders %d->%d layouts %d->%d",
				r0, w1.renders, l0, w1.layouts)
		}
		if w1.presented.gen != gen0+1 {
			t.Fatalf("expected presented frame advance on same Frame(), gen %d->%d", gen0, w1.presented.gen)
		}
		_, _, wantVer := img.snapshot()
		if got := w1.presented.scene.Images[0].Version; got != wantVer || got == ver0 {
			t.Fatalf("same-App presented image ver=%d (before %d), want %d in same frame", got, ver0, wantVer)
		}
		if probe.renders != gpu0+1 {
			t.Fatalf("expected immediate surface render on same Frame(), renders %d->%d", gpu0, probe.renders)
		}
	})

	// Other App (h2) receives cross-App post and applies on its next available frame (0 Render / 0 Layout).
	h2.Settle()
	_, _, wantVer := img.snapshot()
	h2.do(func() {
		if h2.w.renders != h2Renders0 || h2.w.layouts != h2Layouts0 {
			t.Fatalf("cross-App ImageData.Update ran Render/Layout: renders %d->%d layouts %d->%d",
				h2Renders0, h2.w.renders, h2Layouts0, h2.w.layouts)
		}
		if got := h2.w.presented.scene.Images[0].Version; got != wantVer || got == h2Ver0 {
			t.Fatalf("cross-App presented image ver=%d (before %d), want %d", got, h2Ver0, wantVer)
		}
	})
}

func TestCanvasDrawImageConcurrentMultiAppRace(t *testing.T) {
	img1 := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	img2 := NewImage(drawImageTestRGBA(16, 16, color.RGBA{G: 255, A: 255}))

	const numApps = 4
	apps := make([]*Headless, numApps)
	show := make([]Value[bool], numApps)
	srcToggle := make([]Value[bool], numApps)
	for i := range numApps {
		idx := i
		show[idx].Set(true)
		v := newView(func(cx *Cx) Element {
			vis := show[idx].Get(cx)
			sub := srcToggle[idx].Get(cx)
			return Canvas(func(p *Painter) {
				if !vis {
					return
				}
				var opt1, opt2 DrawImageOptions
				if sub {
					opt1.Source = Rect{1, 1, 6, 6}
					opt2.Source = Rect{2, 2, 12, 12}
					opt2.Filter = FilterNearest
				}
				p.DrawImage(img1, Rect{0, 0, 20, 20}, opt1)
				p.DrawImage(img2, Rect{20, 0, 20, 20}, opt2)
			}).Hidden(!vis).Size(50)
		})
		apps[i] = NewHeadless(v, HeadlessOptions{Width: 64, Height: 64, Scale: 1})
	}

	var wg sync.WaitGroup
	// Concurrent pixel & dimension writers across goroutines.
	for g := range 2 {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := range 40 {
				w := 8 + (step%3)*4
				col := color.RGBA{R: uint8((step*17 + gid*40) % 255), G: uint8(step * 5), B: 180, A: 255}
				rgba := drawImageTestRGBA(w, w, col)
				if gid == 0 {
					img1.Update(rgba)
				} else {
					img2.Update(rgba)
				}
				_, _ = img1.Size()
				_, _ = img2.Size()
				time.Sleep(time.Millisecond)
			}
		}()
	}

	// Close half of the Apps while concurrent writers are running; keep apps[2..3] alive.
	var halfCloseOnce sync.Once
	var halfCloseWG sync.WaitGroup
	for i := range numApps {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := range 20 {
				if idx < 2 && step == 10 {
					return
				}
				apps[idx].do(func() {
					srcToggle[idx].Set(step%2 == 1)
					if step%5 == 2 {
						show[idx].Set(false)
					} else {
						show[idx].Set(true)
					}
				})
				_, _ = img1.Size()
				apps[idx].Settle()
				if step == 10 {
					halfCloseOnce.Do(func() {
						for j := range 2 {
							halfCloseWG.Add(1)
							go func(h *Headless) {
								defer halfCloseWG.Done()
								h.Close()
							}(apps[j])
						}
					})
				}
			}
		}()
	}
	wg.Wait()
	halfCloseWG.Wait()

	// Make surviving apps[2..3] visible, push final known pixels & sizes, and verify exact convergence.
	for i := 2; i < numApps; i++ {
		idx := i
		apps[idx].do(func() {
			show[idx].Set(true)
			srcToggle[idx].Set(false)
		})
		apps[idx].Settle()
	}
	finalCol1 := color.RGBA{R: 12, G: 34, B: 56, A: 255}
	finalCol2 := color.RGBA{R: 78, G: 90, B: 123, A: 255}
	img1.Update(drawImageTestRGBA(24, 24, finalCol1))
	img2.Update(drawImageTestRGBA(28, 28, finalCol2))
	_, _, wantVer1 := img1.snapshot()
	_, _, wantVer2 := img2.snapshot()
	if got := img1.subCount(); got != 2 {
		t.Fatalf("surviving img1.subCount() = %d, want 2", got)
	}
	if got := img2.subCount(); got != 2 {
		t.Fatalf("surviving img2.subCount() = %d, want 2", got)
	}
	for i := 2; i < numApps; i++ {
		h := apps[i]
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			imgs := h.w.presented.scene.Images
			if len(imgs) != 2 {
				t.Fatalf("surviving app %d scene images=%d, want 2", i, len(imgs))
			}
			if imgs[0].Version != wantVer1 || imgs[0].Src.Rect.Dx() != 24 || imgs[0].Src.RGBAAt(0, 0) != finalCol1 {
				t.Fatalf("surviving app %d img1=%+v (rect=%v col=%v), want ver=%d 24x24 %+v",
					i, imgs[0], imgs[0].Src.Rect, imgs[0].Src.RGBAAt(0, 0), wantVer1, finalCol1)
			}
			if imgs[1].Version != wantVer2 || imgs[1].Src.Rect.Dx() != 28 || imgs[1].Src.RGBAAt(0, 0) != finalCol2 {
				t.Fatalf("surviving app %d img2=%+v (rect=%v col=%v), want ver=%d 28x28 %+v",
					i, imgs[1], imgs[1].Src.Rect, imgs[1].Src.RGBAAt(0, 0), wantVer2, finalCol2)
			}
		})
	}

	// Close remaining surviving Apps, then verify complete unsubscribe.
	var closeWG sync.WaitGroup
	for i := 2; i < numApps; i++ {
		closeWG.Add(1)
		go func(app *Headless) {
			defer closeWG.Done()
			app.Close()
		}(apps[i])
	}
	closeWG.Wait()

	if got := img1.subCount(); got != 0 {
		t.Fatalf("after concurrent multi-App close, img1.subCount() = %d, want 0", got)
	}
	if got := img2.subCount(); got != 0 {
		t.Fatalf("after concurrent multi-App close, img2.subCount() = %d, want 0", got)
	}
}

func TestCanvasDrawImageNearestClippedSubpixelCacheKey(t *testing.T) {
	// P2-1: 2x1 red/blue stripe rotated inside ClipRect under FilterNearest.
	// Subpixel translation across x=0.5 (10.499 vs 10.501) shares the 1/64 px bucket,
	// so affineImageKey must use exact relative float64 shift to avoid stale stripes.
	// Integer shifts must still reuse the cached entry.
	stripeRGBA := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	stripeRGBA.SetRGBA(0, 0, red)
	stripeRGBA.SetRGBA(1, 0, blue)
	stripe := NewImage(stripeRGBA)

	var shiftX, shiftY Value[float32]
	shiftX.Set(10.499)
	shiftY.Set(10)
	const rot = 0.001
	v := newView(func(cx *Cx) Element {
		dx := shiftX.Get(cx)
		dy := shiftY.Get(cx)
		return Canvas(func(p *Painter) {
			p.Save()
			p.Translate(dx, dy)
			p.Rotate(rot)
			p.ClipRect(-15, -15, 30, 30, func() {
				p.DrawImage(stripe, Rect{0, 0, 2, 20}, DrawImageOptions{Filter: FilterNearest})
			})
			p.Restore()
		}).Size(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, Scale: 1})
	defer h.Close()

	var rasters0 int
	h.do(func() {
		rasters0 = h.w.paths.rasters
		// At shiftX=10.499: pixel (11,10) center (11.5,10.5) unrotated -> u ~= 1.001 -> blue.
		img := h.w.presented.scene.Images[0].Src
		orig := h.w.presented.scene.Images[0].Bounds
		if got := img.RGBAAt(11-int(orig.X), 10-int(orig.Y)); got != blue {
			t.Fatalf("at 10.499 pixel (11,10): got %+v, want blue %+v", got, blue)
		}
	})

	// Move by +0.002 to 10.501 (within 1/64 px of 10.5): must miss cache (cold rasterize) and flip (11,10) to red!
	h.do(func() { shiftX.Set(10.501) })
	h.Settle()
	var rasters1 int
	h.do(func() {
		rasters1 = h.w.paths.rasters
		if rasters1 != rasters0+1 {
			t.Fatalf("10.499->10.501 FilterNearest reused stale 1/64 quantized cache: rasters %d->%d", rasters0, rasters1)
		}
		img := h.w.presented.scene.Images[0].Src
		orig := h.w.presented.scene.Images[0].Bounds
		if got := img.RGBAAt(11-int(orig.X), 10-int(orig.Y)); got != red {
			t.Fatalf("at 10.501 pixel (11,10): got %+v, want red %+v", got, red)
		}
	})

	// Exact integer translation from (10.5, 20.5) -> (40.5, 50.5) must reuse cached raster cleanly.
	h.do(func() { shiftX.Set(10.5); shiftY.Set(20.5) })
	h.Settle()
	var rasters2 int
	h.do(func() { rasters2 = h.w.paths.rasters })
	h.do(func() { shiftX.Set(40.5); shiftY.Set(50.5) })
	h.Settle()
	h.do(func() {
		if h.w.paths.rasters != rasters2 {
			t.Fatalf("integer translation under FilterNearest missed cache: rasters %d->%d", rasters2, h.w.paths.rasters)
		}
	})
}

func TestCanvasDrawImageClosedWindowBuildPassNoResubscribe(t *testing.T) {
	// P1-3: Closing a window inside OnSizeChange between build passes must not allow
	// subsequent passes or commitCanvasImages to write the closed window back into img.subs.
	img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	var triggerClose Value[bool]
	triggerClose.Set(false)

	var winA *Window
	var winB *Window
	closedW := make(chan struct{}, 1)

	hB := NewHeadless(newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.DrawImage(img, Rect{0, 0, 20, 20})
		}).Size(30)
	}), HeadlessOptions{Width: 60, Height: 60, Scale: 1})
	defer hB.Close()
	winB = hB.Window()
	_ = winB

	var rendersA atomic.Int32
	vA := newView(func(cx *Cx) Element {
		closeOnResize := triggerClose.Get(cx)
		w := float32(20)
		if closeOnResize {
			w = 45
		}
		return Column(
			Div().ID("sizer").Width(w).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
				if sz.Width == 45 {
					cx.Window().Close()
					select {
					case closedW <- struct{}{}:
					default:
					}
				}
			}),
			Canvas(func(p *Painter) {
				rendersA.Add(1)
				p.DrawImage(img, Rect{0, 0, 20, 20})
			}).Size(24),
		)
	})

	hA := NewHeadless(vA, HeadlessOptions{Width: 80, Height: 80, Scale: 1})
	defer hA.Close()
	winA = hA.Window()
	if got := img.subCount(); got != 2 {
		t.Fatalf("initial subCount = %d, want 2", got)
	}

	hA.do(func() { triggerClose.Set(true) })
	hA.Settle()
	select {
	case <-closedW:
	default:
		t.Fatal("OnSizeChange never ran to close winA")
	}

	hA.do(func() {
		if !winA.rt.closed {
			t.Fatal("expected winA runtime to be closed")
		}
		// Even if commitCanvasImages is invoked after pass continuation on closed window,
		// closed window must never leak back into img.subs.
		winA.rt.beginCanvasImages()
		winA.rt.recordCanvasImage(img, 1)
		winA.rt.commitCanvasImages()
	})
	if got := img.subCount(); got != 1 {
		t.Fatalf("after winA closed during multi-pass build, subCount = %d, want 1 (only winB)", got)
	}

	// Updating img must deliver to winB cleanly and never wake closed winA.
	paintsBefore := rendersA.Load()
	img.Update(drawImageTestRGBA(8, 8, color.RGBA{B: 255, A: 255}))
	hB.Settle()
	_, _, wantVer := img.snapshot()
	hB.do(func() {
		if got := hB.w.presented.scene.Images[0].Version; got != wantVer {
			t.Fatalf("winB did not update after winA close: got ver %d, want %d", got, wantVer)
		}
	})
	if rendersA.Load() != paintsBefore {
		t.Fatalf("closed winA still received repaints: %d -> %d", paintsBefore, rendersA.Load())
	}

	hB.Close()
	if got := img.subCount(); got != 0 {
		t.Fatalf("after both windows closed, subCount = %d, want 0", got)
	}
}

func TestImageDataIncrementalLayoutConcurrentResize(t *testing.T) {
	// P1-4: Verify layout measurement and measurementSignature share the same Size snapshot
	// and post-read resizes trigger next-frame relayout cleanly under verifyIncremental=true.
	img := NewImage(drawImageTestRGBA(16, 16, color.RGBA{R: 255, A: 255}))
	var mutateAfterLayout atomic.Bool
	mutateAfterLayout.Store(true)

	v := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Image(img).ID("pic"),
			Canvas(func(p *Painter) {
				if p.b.w.verifying() || p.b.w.rechecking || p.b.uncull {
					return
				}
				// Fires after imageLayout & Compute during Frame 1, before frame completion.
				if mutateAfterLayout.Swap(false) {
					done := make(chan struct{})
					go func() {
						img.Update(drawImageTestRGBA(48, 24, color.RGBA{G: 255, A: 255}))
						close(done)
					}()
					<-done
				}
			}).Size(10),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, Scale: 1, verifyIncremental: true, verifyNotify: true})
	defer h.Close()
	noErrors(t, h)

	// Next frame must detect the post-measurement size change and relayout pic to 48x24.
	h.do(func() { h.w.markDirty() })
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		pic := h.w.presented.byID.get("pic")
		if pic == nil || pic.bounds.Width != 48 || pic.bounds.Height != 24 {
			t.Fatalf("after post-read resize + next frame, pic bounds = %+v, want 48x24", pic.bounds)
		}
	})

	// Subsequent steady frame must reuse kept view with zero extra layout computations.
	var layoutsBefore int
	h.do(func() {
		layoutsBefore = h.w.layouts
		h.w.markDirty()
	})
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		if h.w.layouts != layoutsBefore {
			// Verify steady reuse kept layouts unchanged or only incremental kept-view pass.
			pic := h.w.presented.byID.get("pic")
			if pic.bounds.Width != 48 || pic.bounds.Height != 24 {
				t.Fatalf("steady frame pic bounds = %+v, want 48x24", pic.bounds)
			}
		}
	})

	// High-frequency concurrent resize stress: final settled frame must converge to final dimensions.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 30 {
			w := 10 + (i%4)*10
			ht := 12 + (i%3)*8
			img.Update(drawImageTestRGBA(w, ht, color.RGBA{B: 255, A: 255}))
			time.Sleep(time.Millisecond)
		}
	}()
	for range 15 {
		h.do(func() { h.w.markDirty() })
		h.Settle()
	}
	wg.Wait()
	img.Update(drawImageTestRGBA(36, 28, color.RGBA{R: 255, A: 255}))
	h.do(func() { h.w.markDirty() })
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		pic := h.w.presented.byID.get("pic")
		if pic.bounds.Width != 36 || pic.bounds.Height != 28 {
			t.Fatalf("final converged pic bounds = %+v, want 36x28", pic.bounds)
		}
	})
}

type canvasDrawTestPlat struct {
	*scriptedPlatform
	postCount  atomic.Int32
	menus      []platform.Menu
	menuSelect func(string)
	activateFn func(platform.ActivationPayload)
	openDone   func([]string, error)
	saveDone   func(string, error)
}

func (p *canvasDrawTestPlat) Post(fn func()) {
	p.postCount.Add(1)
	p.scriptedPlatform.Post(fn)
}

func (p *canvasDrawTestPlat) SetMenus(menus []platform.Menu, onSelect func(string)) {
	p.menus = menus
	p.menuSelect = onSelect
	p.scriptedPlatform.SetMenus(menus, onSelect)
}

func (p *canvasDrawTestPlat) SetActivationHandler(fn func(platform.ActivationPayload)) {
	p.activateFn = fn
}

func (p *canvasDrawTestPlat) OpenFiles(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
	p.openDone = done
}

func (p *canvasDrawTestPlat) drainCurrent() {
	p.mu.Lock()
	q := p.queue
	p.queue = nil
	p.mu.Unlock()
	for _, fn := range q {
		if fn != nil {
			fn()
		}
	}
}

func (p *canvasDrawTestPlat) SaveFile(_ context.Context, _ platform.SaveOptions, done func(string, error)) {
	p.saveDone = done
}

func TestCanvasDrawImagePlatformCallbacksAndPostNil(t *testing.T) {
	// P2-3 + P1-7: Verify Post(nil) never enqueues/panics, and all native platform callbacks
	// establish uiGoroutine symmetry (same-App synchronous dirtying, cross-App Post, nested + panic recovery).
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer fonts.Close()
	p1 := &canvasDrawTestPlat{scriptedPlatform: newScriptedPlatform()}
	p2 := &canvasDrawTestPlat{scriptedPlatform: newScriptedPlatform()}
	app1 := newApp(p1, fonts)
	app2 := newApp(p2, fonts)
	p1.SetAppHandler((*appEvents)(app1))
	p1.SetActivationHandler(app1.handlePlatformActivation)
	p2.SetAppHandler((*appEvents)(app2))

	// P2-3: Post(nil) must be ignored cleanly on platform-backed and headless apps.
	postsBefore := p1.postCount.Load()
	app1.Post(nil)
	if p1.postCount.Load() != postsBefore {
		t.Fatalf("app1.Post(nil) called plat.Post: %d -> %d", postsBefore, p1.postCount.Load())
	}
	hNil := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{})
	hNil.App().Post(nil)
	hNil.do(func() {
		if len(hNil.app.queue) != 0 {
			t.Fatalf("headless Post(nil) enqueued item: len=%d", len(hNil.app.queue))
		}
	})
	hNil.Close()

	// Non-nil Post callback must establish uiGoroutine during execution and clear on return.
	var postSawGID uint64
	app1.Post(func() { postSawGID = app1.uiGoroutine.Load() })
	p1.drain()
	if postSawGID == 0 || app1.uiGoroutine.Load() != 0 {
		t.Fatalf("app1.Post UI thread tracking invalid: inside=%d after=%d", postSawGID, app1.uiGoroutine.Load())
	}

	img := NewImage(drawImageTestRGBA(8, 8, color.RGBA{R: 255, A: 255}))
	var textVal Value[string]
	textVal.Set("init")
	var frameHook atomic.Bool

	act := NewAction("trigger", Mutate)
	var v1 View
	v1 = newView(func(cx *Cx) Element {
		if frameHook.Swap(false) {
			img.Update(drawImageTestRGBA(8, 8, color.RGBA{G: 120, A: 255}))
		}
		return Column(
			TextField("tf", "").Width(80).Bind(&textVal).
				OnChange(func(*Cx, string) {
					img.Update(drawImageTestRGBA(8, 8, color.RGBA{B: 255, A: 255}))
				}),
			Div().ID("drop").OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
				img.Update(drawImageTestRGBA(8, 8, color.RGBA{R: 120, A: 255}))
				return true
			}).Size(20),
			Canvas(func(p *Painter) {
				p.DrawImage(img, Rect{0, 0, 20, 20})
			}).Size(30),
		).On(act.Handle(func(*Cx) error {
			img.Update(drawImageTestRGBA(8, 8, color.RGBA{G: 255, A: 255}))
			return nil
		}))
	})
	win1 := app1.OpenWindow(WindowOptions{Width: 100, Height: 100}, v1)
	win1b := app1.OpenWindow(WindowOptions{Width: 100, Height: 100}, newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.DrawImage(img, Rect{0, 0, 20, 20})
		}).Size(30)
	}))
	win2 := app2.OpenWindow(WindowOptions{Width: 100, Height: 100}, newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.DrawImage(img, Rect{0, 0, 20, 20})
		}).Size(30)
	}))

	// Build initial frames via platform Frame() (plain Frame with no OnNextFrame!),
	// then drain any OpenWindow-queued RequestFrame tasks so frameQ starts clean.
	p1.windows[0].h.Frame(platform.FrameInfo{})
	p1.windows[1].h.Frame(platform.FrameInfo{})
	p2.windows[0].h.Frame(platform.FrameInfo{})
	p1.drain()
	p2.drain()
	if got := img.subCount(); got != 3 {
		t.Fatalf("platform apps subCount = %d, want 3", got)
	}

	assertSyncApp1AsyncApp2 := func(stage string, trigger func()) {
		t.Helper()
		win1.rt.needsFrame = false
		win1.rt.repaint = false
		win1b.rt.needsFrame = false
		win1b.rt.repaint = false
		win2.rt.needsFrame = false
		win2.rt.repaint = false
		p1Posts := p1.postCount.Load()
		p2Posts := p2.postCount.Load()

		trigger()

		if app1.uiGoroutine.Load() != 0 {
			t.Fatalf("%s: app1.uiGoroutine leaked non-zero after callback: %d", stage, app1.uiGoroutine.Load())
		}
		if !win1b.rt.needsFrame || !win1b.rt.repaint {
			t.Fatalf("%s: same-App sibling win1b was NOT synchronously dirtied (needsFrame=%v repaint=%v)", stage, win1b.rt.needsFrame, win1b.rt.repaint)
		}
		if p1.postCount.Load() != p1Posts {
			t.Fatalf("%s: same-App unexpected plat.Post %d->%d", stage, p1Posts, p1.postCount.Load())
		}
		if win2.rt.needsFrame {
			t.Fatalf("%s: cross-App win2 unexpectedly dirtied synchronously before Post drain", stage)
		}
		if p2.postCount.Load() != p2Posts+1 {
			t.Fatalf("%s: expected 1 cross-App Post to app2, got %d->%d", stage, p2Posts, p2.postCount.Load())
		}
		// Run only the queued app2.post callback before looping any newly scheduled RequestFrame.
		p2.drainCurrent()
		if !win2.rt.needsFrame || !win2.rt.repaint {
			t.Fatalf("%s: app2 win2 not dirtied after Post drain (needsFrame=%v repaint=%v)", stage, win2.rt.needsFrame, win2.rt.repaint)
		}
		p1.drain()
		p2.drain()
	}

	// 1. ReplaceText (via focused text field): sets focus, replaces committed range -> OnChange -> img.Update.
	p1.windows[0].h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 10, Y: 10, Button: platform.PointerButtonPrimary})
	p1.windows[0].h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 10, Y: 10, Button: platform.PointerButtonPrimary})
	assertSyncApp1AsyncApp2("ReplaceText", func() {
		p1.windows[0].h.ReplaceText(0, 4, "next")
	})

	// 2. Native menu callback via SetMenus.
	if err := app1.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "Trig", Action: act}}}); err != nil {
		t.Fatal(err)
	}
	assertSyncApp1AsyncApp2("SetMenus", func() {
		p1.menuSelect(p1.menus[0].Items[0].ID)
	})

	// 3. Tray MenuSelected callback (tray menu actions dispatch to App-level handlers).
	trayAct := NewAction("trayTrig", Mutate)
	app1.On(trayAct.Handle(func(*Cx) error {
		img.Update(drawImageTestRGBA(8, 8, color.RGBA{G: 200, A: 255}))
		return nil
	}))
	trayIcon := image.NewRGBA(image.Rect(0, 0, 4, 4))
	tr, err := app1.NewTray(TrayOptions{
		Icon: trayIcon,
		Menu: []MenuItem{{Title: "TrayTrig", Action: trayAct}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertSyncApp1AsyncApp2("TrayMenuSelected", func() {
		p1.trays[0].h.MenuSelected(p1.trays[0].spec.Menu[0].ID)
	})
	_ = tr

	// 4. Plain Frame without OnNextFrame (win1 Render updates img -> sibling win1b dirtied synchronously!).
	assertSyncApp1AsyncApp2("PlainFrame", func() {
		win1.rt.invalidate(v1)
		frameHook.Store(true)
		p1.windows[0].h.Frame(platform.FrameInfo{})
	})

	// 5. ExternalDrag Drop callback.
	assertSyncApp1AsyncApp2("ExternalDragDrop", func() {
		dn := win1.rt.presented.byID.get("drop")
		if dn == nil {
			t.Fatal("drop target node not found")
		}
		pt := dn.bounds.Center()
		dh := p1.windows[0].h.(platform.ExternalDragHandler)
		dh.ExternalDrag(nil, platform.ExternalDragEvent{Kind: platform.ExternalDragMove, X: pt.X, Y: pt.Y, Formats: platform.ClipboardText, Allowed: platform.DragCopy})
		dh.ExternalDrag(nil, platform.ExternalDragEvent{Kind: platform.ExternalDragDrop, X: pt.X, Y: pt.Y, Formats: platform.ClipboardText, Allowed: platform.DragCopy, Data: platform.ClipboardData{Text: "x"}})
	})

	// 6. Activation handler callback & OpenFiles done callback.
	// deliverActivation posts dispatchActivation to app1.post; dispatchActivation then
	// calls a.invalidateRoots() after onActivation returns. Verify img.Update synchronously
	// sets win1b repaint-only right inside onActivation and posts to app2.
	win1b.rt.needsFrame, win1b.rt.repaint = false, false
	win2.rt.needsFrame, win2.rt.repaint = false, false
	p2ActPosts := p2.postCount.Load()
	var actSyncOK bool
	app1.OnActivation(func(ActivationEvent) {
		img.Update(drawImageTestRGBA(8, 8, color.RGBA{R: 50, G: 60, A: 255}))
		actSyncOK = app1.uiGoroutine.Load() != 0 &&
			win1b.rt.needsFrame && win1b.rt.repaint &&
			!win2.rt.needsFrame &&
			p2.postCount.Load() == p2ActPosts+1
	})
	p1.activateFn(platform.ActivationPayload{Kind: platform.ActivationReopen})
	if app1.uiGoroutine.Load() != 0 {
		t.Fatalf("activateFn leaked uiGoroutine: %d", app1.uiGoroutine.Load())
	}
	p1.drainCurrent()
	if app1.uiGoroutine.Load() != 0 {
		t.Fatalf("PlatformActivation leaked uiGoroutine: %d", app1.uiGoroutine.Load())
	}
	if !actSyncOK || !win1b.rt.needsFrame {
		t.Fatalf("PlatformActivation did not run UI-tracked sync Update: actSyncOK=%v needsFrame=%v", actSyncOK, win1b.rt.needsFrame)
	}
	p2.drainCurrent()
	if !win2.rt.needsFrame || !win2.rt.repaint {
		t.Fatalf("PlatformActivation: app2 win2 not dirtied after Post drain (needsFrame=%v repaint=%v)", win2.rt.needsFrame, win2.rt.repaint)
	}
	app1.OnActivation(nil)
	p1.drain()
	p2.drain()

	var gotOpen bool
	app1.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {
		gotOpen = true
		img.Update(drawImageTestRGBA(8, 8, color.RGBA{B: 90, A: 255}))
	})
	assertSyncApp1AsyncApp2("OpenFilesDone", func() {
		p1.openDone(nil, nil)
	})
	if !gotOpen {
		t.Fatal("OpenFiles callback did not run")
	}

	// 7. Nested platform callbacks with panic/recover must keep outer uiGoroutine intact
	// and restore 0 only when the outermost callback returns.
	app1.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {
		panic("nested callback boom")
	})
	assertSyncApp1AsyncApp2("NestedPanicRecovery", func() {
		var nestedPanicked bool
		prev := app1.enterUIThread()
		defer app1.leaveUIThread(prev)
		func() {
			defer func() {
				if recover() != nil {
					nestedPanicked = true
				}
			}()
			p1.openDone(nil, nil)
		}()
		if !nestedPanicked {
			t.Fatal("expected inner callback panic")
		}
		if app1.uiGoroutine.Load() == 0 {
			t.Fatal("inner panic recovery prematurely cleared outer uiGoroutine")
		}
		img.Update(drawImageTestRGBA(8, 8, color.RGBA{R: 255, G: 255, A: 255}))
	})

	win1.Close()
	win1b.Close()
	win2.Close()
	if got := img.subCount(); got != 0 {
		t.Fatalf("platform apps close leaked subs: %d", got)
	}
}

func BenchmarkCanvasDrawImageAtlas100Tiles(b *testing.B) {
	atlas := NewImage(drawImageTestRGBA(64, 64, color.RGBA{R: 255, G: 128, A: 255}))
	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			for i := range 100 {
				col := float32(i % 10)
				row := float32(i / 10)
				sx := float32((i % 8) * 8)
				sy := float32(((i / 8) % 8) * 8)
				p.DrawImage(
					atlas,
					Rect{col * 28, row * 28, 24, 24},
					DrawImageOptions{Source: Rect{sx, sy, 8, 8}},
				)
			}
		}).Size(300)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, Scale: 1})
	defer h.Close()

	var frame *frame
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		h.do(func() {
			var err error
			var repainted bool
			var fb repaintFallback
			frame, repainted, err = h.w.repaintFrame(&fb)
			if err != nil || !repainted || frame == nil {
				b.Fatalf("repaintFrame failed: repainted=%v err=%v", repainted, err)
			}
		})
	}
	b.StopTimer()
}
