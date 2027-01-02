package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func recoverPanic(fn func()) (panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	fn()
	return false
}

func TestCanvasAPIFullSetAndTransformStack(t *testing.T) {
	t.Run("five_verb_families_and_brushes", func(t *testing.T) {
		img := NewImage(makeTestRGBA(8, 8, 50))
		red := RGB(0xe02020)
		blue := RGB(0x2040e0)
		grad := LinearGradient(0, 0, 80, 40, Stop(0, red), Stop(1, blue))
		rgrad := RadialGradient(40, 40, 30, Stop(0, red), Stop(0.5, ColorAccent), Stop(1, blue))
		var nilColor *Color
		var nilGrad *Gradient

		var gotSize Size
		var gotBounds Rect
		var gotSX, gotSY float32
		var rotSX, rotSY float32
		var measW, measH float32
		var escaped *Painter

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               200,
			Scale:                2,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Canvas(func(p *Painter) {
				escaped = p
				gotSize = p.Size()
				gotBounds = p.Bounds()
				gotSX, gotSY = p.PixelScale()

				// Nil / typed-nil brushes must safely no-op.
				p.FillRect(0, 0, 10, 10, nil)
				p.FillRect(0, 0, 10, 10, nilColor)
				p.FillRect(0, 0, 10, 10, nilGrad)
				p.FillRoundedRect(0, 0, 10, 10, 4, nilColor)
				p.FillCircle(10, 10, 5, nilGrad)
				p.FillEllipse(10, 10, 5, 3, nil)
				p.FillPath(nil, red)
				p.FillPathEvenOdd(nil, red)
				p.StrokeRect(0, 0, 10, 10, Stroke{Width: 2}, nilColor)
				p.StrokeRoundedRect(0, 0, 10, 10, 3, Stroke{Width: 2}, nilGrad)
				p.StrokeCircle(10, 10, 5, Stroke{Width: 2}, nil)
				p.StrokeEllipse(10, 10, 5, 3, Stroke{Width: 2}, nilColor)
				p.StrokeLine(0, 0, 10, 10, Stroke{Width: 2}, nilGrad)
				p.StrokePath(nil, Stroke{Width: 2}, red)

				// Pointer brushes and value brushes across all five verb families.
				p.FillRect(2, 2, 20, 12, &red)
				p.FillRect(24, 2, 20, 12, &grad)
				p.FillRoundedRect(2, 18, 20, 12, 4, ColorAccent)
				p.FillRoundedRect(24, 18, 20, 12, 4, &grad)
				p.FillCircle(14, 46, 8, red)
				p.FillCircle(38, 46, 8, &rgrad)
				p.FillEllipse(14, 70, 10, 6, &blue)
				p.FillEllipse(38, 70, 10, 6, grad)
				p.FillEllipse(62, 70, 6, 6, red) // rx == ry circle fast path

				star := NewPath().MoveTo(70, 10).LineTo(90, 40).QuadTo(80, 50, 70, 40).CubicTo(65, 35, 62, 25, 60, 20).Arc(75, 25, 8, 0, math.Pi).Close()
				p.FillPath(star, red)
				p.FillPathEvenOdd(star, &grad)

				p.StrokeRect(100, 4, 24, 16, Stroke{Width: 2, Join: JoinRound}, red)
				p.StrokeRect(130, 4, 24, 16, Stroke{Width: 2, Dash: []float32{3, 2}}, &grad)
				p.StrokeRoundedRect(100, 26, 24, 16, 4, Stroke{Width: 2}, &blue)
				p.StrokeRoundedRect(130, 26, 24, 16, 4, Stroke{Width: 2}, grad)
				p.StrokeCircle(112, 56, 8, Stroke{Width: 2}, red)
				p.StrokeEllipse(142, 56, 10, 6, Stroke{Width: 2}, &rgrad)
				p.StrokeLine(100, 72, 140, 72, Stroke{Width: 2, Cap: CapRound}, red)
				p.StrokeLine(100, 78, 140, 88, Stroke{Width: 2, Cap: CapSquare}, &grad)
				p.StrokePath(star, Stroke{Width: 1.5, Cap: CapButt, Join: JoinBevel}, blue)

				p.ClipRect(4, 92, 60, 40, func() {
					p.DrawImage(img, Rect{X: 6, Y: 94, Width: 24, Height: 24})
					p.DrawImage(img, Rect{X: 34, Y: 94, Width: 24, Height: 24}, DrawImageOptions{
						Source: Rect{X: 1, Y: 1, Width: 6, Height: 6},
						Filter: FilterNearest,
					})
				})
				// Rotated image without non-axis-aligned clip hits drawImageAffine.
				p.Save()
				p.Translate(20, 145)
				p.Rotate(math.Pi / 6)
				p.DrawImage(img, Rect{X: 0, Y: 0, Width: 16, Height: 16})
				p.Restore()

				measW, measH = p.MeasureText("Hi", TextStyle{Size: 14})
				p.DrawText(80, 110, "Hi", TextStyle{Size: 14, Color: red})
				// Explicit transparent color must not inherit canvas text color.
				p.DrawText(80, 128, "Invisible", TextStyle{Size: 14, Color: RGBA(0xff0000, 0)})

				// Rotation-invariant PixelScale check.
				p.Save()
				p.Rotate(math.Pi / 3)
				p.Scale(3, 4)
				rotSX, rotSY = p.PixelScale()
				p.Restore()

				// Degenerate CTM returns zero Size/Bounds/PixelScale and skips drawing safely.
				p.Save()
				p.Scale(float32(math.NaN()), 1)
				if p.Size() != (Size{}) || p.Bounds() != (Rect{}) {
					t.Errorf("degenerate CTM must return zero Size/Bounds")
				}
				if sx, sy := p.PixelScale(); sx != 0 || sy != 0 {
					t.Errorf("degenerate CTM PixelScale = (%v,%v), want (0,0)", sx, sy)
				}
				p.FillRect(0, 0, 10, 10, red)
				p.Restore()

				p.Save()
				p.Translate(float32(math.Inf(1)), 0)
				if sx, sy := p.PixelScale(); sx != 0 || sy != 0 {
					t.Errorf("Inf translate PixelScale = (%v,%v), want (0,0)", sx, sy)
				}
				p.Restore()

				// Save/Restore stack: 8 inline -> 9..12 overflow -> 260 (> maxTransformDepth) + extra Restore.
				for range 260 {
					p.Save()
					p.Translate(1, 0)
				}
				for range 265 {
					p.Restore()
				}
			}).Style(NewStyle().Width(200).Height(160).Build()),
		})
		defer hc.Close()

		if gotSize != (Size{Width: 200, Height: 160}) || gotBounds != (Rect{Width: 200, Height: 160}) {
			t.Fatalf("Size=%+v Bounds=%+v, want 200x160 at (0,0)", gotSize, gotBounds)
		}
		if !approxF32(gotSX, 2, 1e-4) || !approxF32(gotSY, 2, 1e-4) {
			t.Fatalf("2x DPI PixelScale = (%v,%v), want (2,2)", gotSX, gotSY)
		}
		if !approxF32(rotSX, 6, 1e-3) || !approxF32(rotSY, 8, 1e-3) {
			t.Fatalf("rotated Scale(3,4) @ 2x PixelScale = (%v,%v), want (6,8)", rotSX, rotSY)
		}
		if !(measW > 0 && measH > 0) {
			t.Fatalf("MeasureText = (%v,%v), want positive", measW, measH)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}

		// Escaped *Painter must be inert, return zero values, and never bind State.
		if escaped == nil || escaped.live() {
			t.Fatal("escaped Painter must not remain live after paint")
		}
		if escaped.Size() != (Size{}) || escaped.Bounds() != (Rect{}) {
			t.Fatal("escaped Painter Size/Bounds must return zero")
		}
		if sx, sy := escaped.PixelScale(); sx != 0 || sy != 0 {
			t.Fatalf("escaped Painter PixelScale = (%v,%v), want (0,0)", sx, sy)
		}
		if !escaped.frameTime().IsZero() {
			t.Fatal("escaped Painter frameTime() must return zero")
		}
		unbound := NewState(42)
		if got := unbound.Get(escaped); got != 42 {
			t.Fatalf("unbound.Get(escaped) = %d, want 42", got)
		}
		if unbound.src.ownerApp != nil {
			t.Fatal("escaped Painter must not bind unbound State to App")
		}
		if !isNilReadContext(escaped) {
			t.Fatal("isNilReadContext(escaped) must be true")
		}
		escaped.FillRect(0, 0, 10, 10, red)
		escaped.Save()
		escaped.Restore()
	})

	t.Run("text_baseline_role_bold_and_border_clip_order", func(t *testing.T) {
		var ys [4]float32
		baselines := [4]TextBaseline{BaselineTop, BaselineMiddle, BaselineAlphabetic, BaselineBottom}
		for i, bl := range baselines {
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				Width:  200,
				Height: 120,
				Root: Canvas(func(p *Painter) {
					p.DrawText(20, 60, "Ag", TextStyle{Size: 20, Baseline: bl})
				}).Style(NewStyle().Width(200).Height(120).Build()),
			})
			sc := hc.win.pipeline.render.presentedScene()
			if len(sc.Glyphs) == 0 {
				hc.Close()
				t.Fatalf("baseline %d produced no glyphs", bl)
			}
			ys[i] = sc.Glyphs[0].Y
			hc.Close()
		}
		if TextBaseline(0) != BaselineAlphabetic {
			t.Fatal("zero TextBaseline must be BaselineAlphabetic")
		}
		// Top shifts glyphs downward (largest Y), Middle sits between Top and Bottom, Bottom shifts upward (smallest Y).
		if !(ys[0] > ys[1] && ys[1] > ys[3]) {
			t.Fatalf("unexpected baseline ordering Top=%v Middle=%v Alpha=%v Bottom=%v", ys[0], ys[1], ys[2], ys[3])
		}
		if !approxF32(ys[2], 60, 0.5) {
			t.Fatalf("BaselineAlphabetic glyph Y = %v, want ~60", ys[2])
		}

		// Role triplet overridden by finite positive Size and Bold=true; Bold=false keeps Role weight.
		var wRole, wRoleSized, wRoleBold, wMono float32
		hcRole := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 120,
			Root: Canvas(func(p *Painter) {
				wRole, _ = p.MeasureText("Hello", TextStyle{Role: TextRoleDisplay})
				wRoleSized, _ = p.MeasureText("Hello", TextStyle{Role: TextRoleDisplay, Size: 12})
				wRoleBold, _ = p.MeasureText("Hello", TextStyle{Role: TextRoleCaption, Bold: true})
				wMono, _ = p.MeasureText("Hello", TextStyle{Mono: true})
			}).Style(NewStyle().Width(300).Height(120).Build()),
		})
		defer hcRole.Close()
		if !(wRole > wRoleSized && wRoleSized > 0 && wRoleBold > 0 && wMono > 0) {
			t.Fatalf("unexpected text role widths: role=%v sized=%v bold=%v mono=%v", wRole, wRoleSized, wRoleBold, wMono)
		}

		// Canvas with Border(10) + OverflowHidden() paints within full border box (before flagClips push).
		hcClip := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  120,
			Height: 120,
			Root: Canvas(func(p *Painter) {
				// Draw inside top-left border strip (x=2, y=2), which would be clipped if flagClips ran first.
				p.FillRect(2, 2, 6, 6, RGB(0x00cc44))
			}).Style(NewStyle().Width(100).Height(100).Border(10, RGB(0x222222)).OverflowHidden().Build()),
		})
		defer hcClip.Close()
		sc := hcClip.win.pipeline.render.presentedScene()
		foundCanvasQuad := false
		for _, q := range sc.Quads {
			if q.Bounds == (scene.Rect{X: 2, Y: 2, W: 6, H: 6}) {
				foundCanvasQuad = true
			}
		}
		if !foundCanvasQuad {
			t.Fatalf("expected Canvas quad at (2,2,6,6) inside border box before OverflowHidden clip; quads=%+v", sc.Quads)
		}
	})

	t.Run("dpi_opacity_redaction_and_chain_methods", func(t *testing.T) {
		// Nil-receiver chain safety.
		var nilCanvas *CanvasElement
		if nilCanvas.Style(NewStyle().Build()).Paint(PaintBindings{}).ID("x").ScopeID("s").Key("k").
			GlobalKey(NewGlobalKey()).Ref(NewRef()).Private().Disabled(true).Focusable(true).
			OnClick(nil).OnDoubleClick(nil).OnPointer(nil).OnDrag(nil).OnContextMenu(nil).OnKeyDown(nil).
			Action(nil).On(ActionHandler{}) != nil {
			t.Fatal("nil CanvasElement chain must return nil")
		}

		// 2x DPI non-doubling & Opacity(0.5) non-double-attenuation.
		// Draw two overlapping rects so Scene.tryElideLayer keeps the outer opacity layer intact,
		// proving PaintNodeTx owns the 0.5 layer while Painter emits unattenuated alpha=1 primitives.
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  100,
			Height: 100,
			Scale:  2,
			Root: Canvas(func(p *Painter) {
				p.FillRect(5, 10, 20, 30, RGB(0xff0000))
				p.FillRect(10, 15, 20, 30, RGB(0x00ff00))
			}).ID("cv").ScopeID("sc").Key("k").Ref(NewRef()).Focusable(true).
				Style(NewStyle().Width(80).Height(80).Opacity(0.5).Build()),
		})
		defer hc.Close()
		sc := hc.win.pipeline.render.presentedScene()
		if len(sc.Quads) != 2 || sc.Quads[0].Bounds != (scene.Rect{X: 10, Y: 20, W: 40, H: 60}) {
			t.Fatalf("2x DPI quad bounds = %+v, want 2 quads with first (10,20,40,60)", sc.Quads)
		}
		if len(sc.Layers) != 1 || !approxF32(sc.Layers[0].Opacity, 0.5, 1e-4) {
			t.Fatalf("expected outer 0.5 opacity layer, got %+v", sc.Layers)
		}
		if !approxF32(sc.Quads[0].Fill.A, 1.0, 1e-4) || !approxF32(sc.Quads[1].Fill.A, 1.0, 1e-4) {
			t.Fatalf("Opacity(0.5) must not double-attenuate Canvas Quad fill alpha: got (%v, %v), want (1, 1)", sc.Quads[0].Fill.A, sc.Quads[1].Fill.A)
		}
		if kindTagName(kindCanvas) != "canvas" || defaultSemanticRole(kindCanvas) != RoleGroup {
			t.Fatalf("canvas metadata mismatch: tag=%q role=%q", kindTagName(kindCanvas), defaultSemanticRole(kindCanvas))
		}

		// flagRedacted inside failed ErrorBoundary fallback suppresses Canvas paint and clears sub.deps.
		sig := NewState(1)
		paintedInFallback := false
		hcRed := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  120,
			Height: 100,
			Root: ErrorBoundary(
				func(*Cx) Element { return Fail(errors.New("boom")) },
				func(error, func()) Element {
					return Canvas(func(p *Painter) {
						_ = sig.Get(p)
						paintedInFallback = true
						p.FillRect(0, 0, 20, 20, RGB(0xff0000))
					}).Private().Style(NewStyle().Width(60).Height(60).Build())
				},
			),
		})
		defer hcRed.Close()
		if paintedInFallback {
			t.Fatal("redacted Canvas in ErrorBoundary fallback must not execute paintFn")
		}
		if sig.src.subs.len() != 0 {
			t.Fatalf("redacted Canvas must have 0 reactive subscribers, got %d", sig.src.subs.len())
		}

		// Previously subscribed Canvas transitioning to flagRedacted clears existing sub.deps immediately.
		sigLive := NewState(1)
		hcLiveRed := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  120,
			Height: 100,
			Root: Canvas(func(p *Painter) {
				_ = sigLive.Get(p)
				p.FillRect(0, 0, 20, 20, RGB(0x22aa44))
			}).Style(NewStyle().Width(60).Height(60).Build()),
		})
		defer hcLiveRed.Close()
		if sigLive.src.subs.len() != 1 {
			t.Fatalf("expected 1 live sub before redaction, got %d", sigLive.src.subs.len())
		}
		rootNode := hcLiveRed.win.pipeline.tree.rootNode()
		rootNode.flags |= flagRedacted
		hcLiveRed.win.pipeline.tree.markDirty(rootNode, dirtyPaint)
		hcLiveRed.Frame()
		if sigLive.src.subs.len() != 0 {
			t.Fatalf("transition to flagRedacted must clear existing Canvas sub.deps, got %d", sigLive.src.subs.len())
		}
	})
}

func TestCanvasSubTransactionsAndTwoUnsubscribeCategories(t *testing.T) {
	t.Run("sibling_panic_rollback_preserves_prior_deps", func(t *testing.T) {
		app := NewApp()
		sigA := NewState(1)
		sigNew := NewState(10)
		boom := NewState(false)
		paintCountA := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 120,
			Root: Column(
				Canvas(func(p *Painter) {
					paintCountA++
					if boom.Peek() {
						_ = sigNew.Get(p)
					} else {
						_ = sigA.Get(p)
					}
					p.FillRect(0, 0, 20, 20, RGB(0x112233))
				}).Style(NewStyle().Width(60).Height(40).Build()),
				Canvas(func(p *Painter) {
					if boom.Get(p) {
						panic("sibling-unhandled-boom")
					}
				}).Style(NewStyle().Width(60).Height(40).Build()),
			),
		})
		defer hc.Close()
		if sigA.src.subs.len() != 1 || sigNew.src.subs.len() != 0 {
			t.Fatalf("initial subs: sigA=%d sigNew=%d, want 1/0", sigA.src.subs.len(), sigNew.src.subs.len())
		}

		// Trigger failed frame (unswapped): Canvas A records sigNew, sibling panics without boundary.
		boom.Set(true)
		sigA.Set(2)
		if !recoverPanic(func() { hc.Frame() }) {
			t.Fatal("expected unhandled sibling Canvas panic")
		}
		// Rollback must preserve previous frame's sigA subscription and abort sigNew.
		if sigA.src.subs.len() != 1 || sigNew.src.subs.len() != 0 {
			t.Fatalf("after unswapped panic rollback: sigA=%d sigNew=%d, want 1/0", sigA.src.subs.len(), sigNew.src.subs.len())
		}
		boom.Set(false)
		hc.Frame()
		if paintCountA < 3 {
			t.Fatalf("expected Canvas A to repaint after recovery, count=%d", paintCountA)
		}
	})

	t.Run("error_boundary_rewind_keeps_outer_drops_inner", func(t *testing.T) {
		sigOuter := NewState(1)
		sigInner := NewState(1)
		failInner := NewState(true)
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				Canvas(func(p *Painter) {
					_ = sigOuter.Get(p)
					p.FillRect(0, 0, 20, 20, RGB(0x22aa22))
				}).Style(NewStyle().Width(60).Height(40).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Canvas(func(p *Painter) {
								_ = sigInner.Get(p)
								p.stillMoving()
								p.FillRect(0, 0, 20, 20, RGB(0xaa2222))
							}).Style(NewStyle().Width(60).Height(40).Build()),
							Canvas(func(p *Painter) {
								if failInner.Get(p) {
									panic("inner-boom")
								}
							}).Style(NewStyle().Width(60).Height(40).Build()),
						)
					},
					func(error, func()) Element {
						return Div().Style(NewStyle().Width(60).Height(40).Background(RGB(0x555555)).Build())
					},
				),
			),
		})
		defer hc.Close()
		if sigOuter.src.subs.len() != 1 || sigInner.src.subs.len() != 0 {
			t.Fatalf("boundary rewind subs: outer=%d inner=%d, want 1/0", sigOuter.src.subs.len(), sigInner.src.subs.len())
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("recovery frame lastVerifyErr = %v, want nil", hc.win.pipeline.lastVerifyErr)
		}
		// Non-window-root Phase 4a recovery intentionally marks the boundary dirty for a follow-up full layout frame.
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after boundary rewind: %v", err)
		}
	})

	t.Run("irreversible_unsubscribes_and_drawn_double_buffer", func(t *testing.T) {
		sig := NewState(1)
		mode := NewState("anim") // "anim" | "hidden" | "opacity0" | "nilfn" | "empty"
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				switch mode.Get(cx) {
				case "empty":
					return nil
				case "nilfn":
					return Canvas(nil).Style(NewStyle().Width(60).Height(60).Build())
				case "hidden":
					return Canvas(func(p *Painter) {
						_ = sig.Get(p)
						p.stillMoving()
					}).Style(NewStyle().Width(60).Height(60).Hidden(true).Build())
				case "opacity0":
					return Canvas(func(p *Painter) {
						_ = sig.Get(p)
						p.stillMoving()
					}).Style(NewStyle().Width(60).Height(60).Opacity(0).Build())
				default:
					return Canvas(func(p *Painter) {
						_ = sig.Get(p)
						p.stillMoving()
						p.FillRect(0, 0, 20, 20, RGB(0x336699))
					}).Style(NewStyle().Width(60).Height(60).Build())
				}
			}),
		})
		defer hc.Close()
		if !hc.Animating() || sig.src.subs.len() != 1 {
			t.Fatalf("expected Animating=true subs=1, got %v/%d", hc.Animating(), sig.src.subs.len())
		}

		// Transition to Hidden -> drawnCanvasIDs swap clears sub.deps & Animating()==false.
		mode.Set("hidden")
		hc.Frame()
		if hc.Animating() || sig.src.subs.len() != 0 {
			t.Fatalf("after hidden: Animating=%v subs=%d, want false/0", hc.Animating(), sig.src.subs.len())
		}

		// Back to anim, then Opacity(0).
		mode.Set("anim")
		hc.Frame()
		if !hc.Animating() || sig.src.subs.len() != 1 {
			t.Fatalf("re-enabled anim: Animating=%v subs=%d", hc.Animating(), sig.src.subs.len())
		}
		mode.Set("opacity0")
		hc.Frame()
		if hc.Animating() || sig.src.subs.len() != 0 {
			t.Fatalf("after opacity0: Animating=%v subs=%d, want false/0", hc.Animating(), sig.src.subs.len())
		}

		// Back to anim, then paintFn == nil (immediate irreversible unsubscribe).
		mode.Set("anim")
		hc.Frame()
		mode.Set("nilfn")
		hc.Frame()
		if hc.Animating() || sig.src.subs.len() != 0 {
			t.Fatalf("after paintFn=nil: Animating=%v subs=%d, want false/0", hc.Animating(), sig.src.subs.len())
		}

		// Back to anim, then nil Func result and true root == nil (clearEmptyCanvasState in both main and verifyOnly).
		mode.Set("anim")
		hc.Frame()
		mode.Set("empty")
		hc.Frame()
		if hc.Animating() || sig.src.subs.len() != 0 {
			t.Fatalf("after empty func root: Animating=%v subs=%d, want false/0", hc.Animating(), sig.src.subs.len())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after empty func root: %v", err)
		}
		hc.win.pipeline.rootEl = nil
		hc.win.pipeline.tree.rootSub.state = computedDirty
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after true nil root: %v", err)
		}
	})
}

func TestCanvasOrthogonalCheckOnlyAndActiveOverlay(t *testing.T) {
	t.Run("active_overlay_check_only_clean_and_dirty_and_skipPaint", func(t *testing.T) {
		raw := NewState(0)
		parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
		ovColor := NewState(RGB(0x112233))
		canvasPaints := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Div(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Column(
							Div().Style(NewStyle().Width(80).Height(20).Build()).Paint(PaintBindings{Background: ovColor}),
							Canvas(func(p *Painter) {
								canvasPaints++
								if parity.Get(p) == 0 {
									p.FillRect(0, 0, 20, 20, RGB(0x228822))
								} else {
									p.FillRect(0, 0, 20, 20, RGB(0x882222))
								}
							}).Style(NewStyle().Width(60).Height(40).Build()),
						)
					},
				}),
			).Style(NewStyle().Width(200).Height(160).Build()),
		})
		defer hc.Close()
		paints0 := hc.Counters().Paints
		if canvasPaints != 1 {
			t.Fatalf("initial canvasPaints = %d, want 1", canvasPaints)
		}

		// Same-value Computed update -> check-only resolves clean -> 0 Paints++, 0 ovDirty, Oracle clean.
		raw.Set(2)
		hc.Frame()
		if hc.Counters().Paints != paints0 || canvasPaints != 1 {
			t.Fatalf("clean check-only repainted: paints %d->%d canvasPaints=%d", paints0, hc.Counters().Paints, canvasPaints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after clean overlay check-only: %v", err)
		}

		// Changed Computed value -> active overlay check-only pre-scan detects dirty (resolveCanvasCheckSubsTx returns true)
		// and repaints without leaving subDirtyOverlay.
		raw.Set(3)
		hc.Frame()
		if hc.Counters().Paints != paints0+1 || canvasPaints != 2 {
			t.Fatalf("dirty check-only paint mismatch: paints %d->%d canvasPaints=%d", paints0, hc.Counters().Paints, canvasPaints)
		}
		if root := hc.win.pipeline.tree.rootNode(); root.dirty&subDirtyOverlay != 0 {
			t.Fatalf("subDirtyOverlay leaked after overlay check-only repaint: dirty=0x%x", root.dirty)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after dirty overlay check-only: %v", err)
		}

		// Verify skipPaint frame leaves ovDirtySubPaint visible to hasFrameWork() and hasUnsettledFrameWork().
		raw.Set(4)
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if !hc.win.pipeline.hasOverlaySubPaintDirty() || !hc.win.pipeline.hasUnsettledFrameWork() || !hc.win.pipeline.hasFrameWork() {
			t.Fatal("skipPaint must preserve ovDirtySubPaint visibility to hasFrameWork/hasUnsettledFrameWork")
		}
		hc.Frame()
		if hc.Counters().Paints != paints0+2 || canvasPaints != 3 {
			t.Fatalf("post-skipPaint dirty check-only mismatch: paints %d->%d canvasPaints=%d", paints0+1, hc.Counters().Paints, canvasPaints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after skipPaint follow-up: %v", err)
		}

		// Normal overlay PaintBindings dirtyPaint still works orthogonally.
		paints1 := hc.Counters().Paints
		ovColor.Set(RGB(0x556677))
		hc.Frame()
		if hc.Counters().Paints != paints1+1 {
			t.Fatalf("ordinary overlay dirtyPaint did not repaint: %d -> %d", paints1, hc.Counters().Paints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after ordinary overlay dirtyPaint: %v", err)
		}
	})

	t.Run("prescan_pruning_and_pendingCheckPanic_with_oracle", func(t *testing.T) {
		errBoom := errors.New("computed-check-panic")
		trigger := NewState(false)
		hiddenTrigger := NewState(false)

		panicComp := NewComputed(func(rc ReadContext) int {
			if trigger.Get(rc) {
				panic(errBoom)
			}
			return 1
		})
		hiddenPanicComp := NewComputed(func(rc ReadContext) int {
			if hiddenTrigger.Get(rc) {
				panic("hidden-should-not-prescan")
			}
			return 2
		})

		var caughtErr error
		hideClipped := NewState(false)
		zeroOpacity := NewState(false)
		pushOffscreen := NewState(false)
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				// Hidden Canvas must not trigger prescan panic.
				Func(func(cx *Cx) Element {
					st := NewStyle().Width(40).Height(20)
					if hideClipped.Get(cx) {
						st = st.Hidden(true)
					}
					return Canvas(func(p *Painter) {
						_ = hiddenPanicComp.Get(p)
						p.FillRect(0, 0, 10, 10, RGB(0x333333))
					}).Style(st.Build())
				}),
				// Opacity(0) Canvas must be pruned by walkCanvasCheckSubtree without triggering panic.
				Func(func(cx *Cx) Element {
					st := NewStyle().Width(40).Height(20)
					if zeroOpacity.Get(cx) {
						st = st.Opacity(0)
					}
					return Canvas(func(p *Painter) {
						_ = hiddenPanicComp.Get(p)
						p.FillRect(0, 0, 10, 10, RGB(0x333333))
					}).Style(st.Build())
				}),
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(p *Painter) {
							_ = panicComp.Get(p)
							p.FillRect(0, 0, 30, 30, RGB(0x224488))
						}).Style(NewStyle().Width(60).Height(40).Build())
					},
					func(err error, _ func()) Element {
						caughtErr = err
						return Div().Style(NewStyle().Width(60).Height(40).Background(RGB(0xaa4400)).Build())
					},
				),
				// Out-of-viewport Canvas must be pruned by viewport intersection check in walkCanvasCheckSubtree.
				Func(func(cx *Cx) Element {
					mt := float32(0)
					if pushOffscreen.Get(cx) {
						mt = 300
					}
					return Canvas(func(p *Painter) {
						_ = hiddenPanicComp.Get(p)
						p.FillRect(0, 0, 10, 10, RGB(0x333333))
					}).Style(NewStyle().Width(40).Height(20).MarginTop(mt).Build())
				}),
			),
		})
		defer hc.Close()

		// Make Hidden, Opacity(0), and off-viewport Canvases invisible, then make hiddenPanicComp stale; prescan must prune all three.
		// Keep a clean subDirtyCanvasCheck path on the still-subscribed offscreen/opacity0 nodes via markDirty to verify pruning directly.
		hideClipped.Set(true)
		zeroOpacity.Set(true)
		pushOffscreen.Set(true)
		hc.Frame()
		hiddenTrigger.Set(true)
		// Also mark dirty on the pruned Canvas leaves directly so walkCanvasCheckSubtree executes effOpacity<=0 and viewport-empty returns.
		rootCol := hc.win.pipeline.tree.rootNode()
		if len(rootCol.children) < 4 || len(rootCol.children[1].children) == 0 || len(rootCol.children[3].children) == 0 {
			t.Fatalf("unexpected Column child tree structure for pruning test: rootChildren=%d", len(rootCol.children))
		}
		hc.win.pipeline.tree.markDirty(rootCol.children[1].children[0], subDirtyCanvasCheck)
		hc.win.pipeline.tree.markDirty(rootCol.children[3].children[0], subDirtyCanvasCheck)
		hc.Frame()

		// Now trigger panicComp on visible Canvas -> prescan catches pendingCheckPanic -> step 6 rethrows -> ErrorBoundary catches original error chain.
		trigger.Set(true)
		hc.Frame()
		if !errors.Is(caughtErr, errBoom) {
			t.Fatalf("ErrorBoundary caught err = %v, want errors.Is(_, errBoom)", caughtErr)
		}
		if hc.win.pipeline.pendingCheckPanic != nil {
			t.Fatal("pendingCheckPanic must be cleared after runPaintPhaseTx")
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("pendingCheckPanic recovery frame lastVerifyErr = %v, want nil", hc.win.pipeline.lastVerifyErr)
		}
		// Settle the follow-up layout frame scheduled by non-window-root Phase 4a boundary recovery.
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after pendingCheckPanic recovery: %v", err)
		}
	})
}

func TestCanvasScrollViewCheckOnlyPreScanAndOracle(t *testing.T) {
	rawTop := NewState(0)
	topParity := NewComputed(func(rc ReadContext) int { return rawTop.Get(rc) % 2 })
	rawBot := NewState(0)
	botParity := NewComputed(func(rc ReadContext) int { return rawBot.Get(rc) % 2 })
	ctrl := NewScrollController()
	paintsTop, paintsBot, paintsZeroClip := 0, 0, 0

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                220,
		Height:               140,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			Div().ID("scroll-btn").Style(NewStyle().Width(40).Height(20).Build()).OnClick(func(cx *Cx) {
				ctrl.ScrollToY(cx, 200, ScrollOptions{})
			}),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Canvas(func(p *Painter) {
						paintsTop++
						col := RGB(0x228844)
						if topParity.Get(p) != 0 {
							col = RGB(0x884422)
						}
						p.FillRect(0, 0, 40, 40, col)
					}).Style(NewStyle().Width(160).Height(80).Build()),
					Div().Style(NewStyle().Width(160).Height(140).Build()),
					Canvas(func(p *Painter) {
						paintsBot++
						col := RGB(0x224488)
						if botParity.Get(p) != 0 {
							col = RGB(0x882266)
						}
						p.FillRect(0, 0, 40, 40, col)
					}).Style(NewStyle().Width(160).Height(80).Build()),
				).Style(NewStyle().Width(160).Build()),
			}).Style(NewStyle().Width(180).Height(100).Build()),
			// Zero-inner-area clipped container to cover childViewportForCanvasCheck visInner.Empty() branch.
			Div(
				Canvas(func(p *Painter) {
					paintsZeroClip++
					p.FillRect(0, 0, 10, 10, RGB(0x333333))
				}).Style(NewStyle().Width(20).Height(20).Build()),
			).ID("zero-clip").Style(NewStyle().Width(10).Height(10).Border(6, RGB(0x444444)).OverflowHidden().Build()),
		).Style(NewStyle().Width(220).Height(140).Build()),
	})
	defer hc.Close()

	if paintsTop != 1 || paintsBot != 0 || paintsZeroClip != 0 {
		t.Fatalf("initial scroll+canvas paints = (top=%d, bot=%d, zeroClip=%d), want (1, 0, 0)", paintsTop, paintsBot, paintsZeroClip)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental failed: %v", err)
	}

	// 1. Pre-scroll check-only same-value Computed update: 0 Paints, Oracle clean.
	paints0 := hc.Counters().Paints
	rawTop.Set(2)
	hc.Frame()
	if hc.Counters().Paints != paints0 || paintsTop != 1 || paintsBot != 0 {
		t.Fatalf("pre-scroll clean check-only repainted: paints %d->%d top=%d bot=%d", paints0, hc.Counters().Paints, paintsTop, paintsBot)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("pre-scroll clean check-only VerifyIncremental failed: %v", err)
	}

	// 2. Pre-scroll check-only dirty Computed update on top visible Canvas: repaints top only.
	rawTop.Set(3)
	hc.Frame()
	if hc.Counters().Paints != paints0+1 || paintsTop != 2 || paintsBot != 0 {
		t.Fatalf("pre-scroll dirty check-only mismatch: paints %d->%d top=%d bot=%d", paints0, hc.Counters().Paints, paintsTop, paintsBot)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("pre-scroll dirty check-only VerifyIncremental failed: %v", err)
	}

	// 3. Scroll down y=200 so top Canvas leaves viewport and bottom Canvas enters viewport.
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 10, Y: 10}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	hc.Frame()
	if paintsBot != 1 {
		t.Fatalf("bottom Canvas did not paint after scrolling into viewport: paintsBot=%d", paintsBot)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-scroll VerifyIncremental failed: %v", err)
	}

	// 4. Post-scroll (snapY != 0) check-only same-value Computed update on bottom Canvas:
	// hits childViewportForCanvasCheck scroll shift branch and resolves clean (0 Paints).
	paints1 := hc.Counters().Paints
	rawBot.Set(2)
	hc.Frame()
	if hc.Counters().Paints != paints1 || paintsBot != 1 || paintsTop != 2 {
		t.Fatalf("post-scroll clean check-only repainted: paints %d->%d top=%d bot=%d", paints1, hc.Counters().Paints, paintsTop, paintsBot)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-scroll clean check-only VerifyIncremental failed: %v", err)
	}

	// 5. Post-scroll (snapY != 0) check-only dirty Computed update on bottom Canvas:
	// childViewportForCanvasCheck shifts viewport so bottom Canvas is NOT pruned and repaints; top stays pruned.
	rawBot.Set(3)
	hc.Frame()
	if hc.Counters().Paints != paints1+1 || paintsBot != 2 || paintsTop != 2 {
		t.Fatalf("post-scroll dirty check-only mismatch: paints %d->%d top=%d bot=%d", paints1, hc.Counters().Paints, paintsTop, paintsBot)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-scroll dirty check-only VerifyIncremental failed: %v", err)
	}

	// 6. Zero-inner-area clipped container check-only mark: hits childViewportForCanvasCheck visInner.Empty() -> 0 Paints.
	zeroClipNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "zero-clip")
	if zeroClipNode == nil || len(zeroClipNode.children) == 0 {
		t.Fatalf("zero-clip container or its Canvas child not found")
	}
	paints2 := hc.Counters().Paints
	hc.win.pipeline.tree.markDirty(zeroClipNode.children[0], subDirtyCanvasCheck)
	hc.Frame()
	if hc.Counters().Paints != paints2 || paintsZeroClip != 0 {
		t.Fatalf("zero-clip container check-only must not repaint: paints %d->%d zeroClip=%d", paints2, hc.Counters().Paints, paintsZeroClip)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("zero-clip check-only VerifyIncremental failed: %v", err)
	}
}

func TestCanvasOracleZeroDoubleInvokeAndAll10Ops(t *testing.T) {
	t.Run("zero_double_invoke_all_10_ops_and_theme_mutation", func(t *testing.T) {
		img := NewImage(makeTestRGBA(8, 8, 90))
		raw := NewState(0)
		parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
		useDark := NewState(false)
		moving := NewState(true)
		paintCalls := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               200,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				th := LightTheme()
				if useDark.Get(cx) {
					th = DarkTheme()
				}
				return WithTheme(th,
					Canvas(func(p *Painter) {
						paintCalls++
						_ = parity.Get(p)
						_ = p.frameTime()
						if moving.Get(p) {
							p.stillMoving()
						}
						// 1. Quad
						p.FillRect(4, 4, 24, 16, ColorAccent)
						// 2. Image
						p.DrawImage(img, Rect{X: 32, Y: 4, Width: 16, Height: 16})
						// 3. Mask (curved path)
						tri := NewPath().MoveTo(60, 4).LineTo(84, 20).LineTo(60, 20).Close()
						p.FillPath(tri, RGB(0x228833))
						// 4. GradMask (2-stop linear gradient path)
						g2 := LinearGradient(90, 4, 120, 24, Stop(0, RGB(0xff0000)), Stop(1, RGB(0x0000ff)))
						p.FillPath(NewPath().MoveTo(90, 4).LineTo(120, 4).LineTo(120, 24).LineTo(90, 24).Close(), g2)
						// 5,6. PushClip + PopClip + Glyphs
						p.ClipRect(4, 30, 140, 60, func() {
							p.DrawText(8, 50, "Plain", TextStyle{Size: 14})
							// 7,8,9. PushLayer + PopLayer + rotated nested DrawText (tests emitGlyphs independent copy)
							p.Save()
							p.Translate(60, 50)
							p.Rotate(0.3)
							p.DrawText(0, 0, "Rot1", TextStyle{Size: 13})
							p.Rotate(0.2)
							p.DrawText(0, 16, "Rot2", TextStyle{Size: 13})
							p.Restore()
						})
						// 10. SetTransform recording & replay path (restored immediately to Identity).
						p.setCanvasTransform(scene.Transform{Scale: 1, X: 2, Y: 0})
						p.FillRect(4, 100, 12, 12, RGB(0x445566))
						p.setCanvasTransform(scene.Identity)
					}).Style(NewStyle().Width(200).Height(160).Opacity(0.5).Build()),
				)
			}),
		})
		defer hc.Close()
		if paintCalls != 1 {
			t.Fatalf("frame 1 paintCalls = %d, want 1 (Oracle must never double-invoke paintFn)", paintCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 1 VerifyIncremental failed: %v", err)
		}
		if paintCalls != 1 {
			t.Fatalf("VerifyIncremental double-invoked paintFn: paintCalls = %d, want 1", paintCalls)
		}

		// Frame 2: clean check-only 0-Paint frame (committedCanvas replay).
		raw.Set(2)
		hc.Frame()
		if paintCalls != 1 {
			t.Fatalf("clean check-only frame paintCalls = %d, want 1", paintCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("clean check-only VerifyIncremental failed: %v", err)
		}

		// Frame 3: Advance clock while animating (stillMoving + replaceCanvasMoving reuse).
		hc.Advance(16 * time.Millisecond)
		if paintCalls != 2 {
			t.Fatalf("animation advance paintCalls = %d, want 2", paintCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("animation VerifyIncremental failed: %v", err)
		}

		// Frame 4: WithTheme switch changes canvasPaintInputSig.theme and settles animation (stops stillMoving at t=16ms while still reading frameTime).
		moving.Set(false)
		useDark.Set(true)
		hc.Frame()
		if paintCalls != 3 {
			t.Fatalf("theme switch paintCalls = %d, want 3", paintCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("theme switch VerifyIncremental failed: %v", err)
		}

		// Frame 5 (DE-1): advance clock to t=32ms after animation settled (stillMoving == false, frameTime was read at t=16ms),
		// then trigger a clean check-only 0-Paint frame via same-value Computed update.
		// Oracle must report 0 false positives (Errors empty, VerifyIncremental == nil).
		hc.Advance(16 * time.Millisecond)
		raw.Set(4)
		hc.Frame()
		if paintCalls != 3 {
			t.Fatalf("settled animation 0-Paint frame repainted: paintCalls=%d, want 3", paintCalls)
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("settled animation 0-Paint frame produced errors: %v", errs)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("DE-1 settled animation 0-Paint VerifyIncremental failed: %v", err)
		}

		// Verify canvasPaintInputSig detects in-place *Theme mutation (value snapshot, not bare pointer).
		thCopy := *LightTheme()
		n := hc.win.pipeline.tree.rootNode()
		sig1 := makeCanvasPaintInputSig(n, scene.Rect{W: 100, H: 100}, scene.Identity, canvasTextStyle{}, 1, &thCopy)
		thCopy.Accent = RGB(0x123456)
		sig2 := makeCanvasPaintInputSig(n, scene.Rect{W: 100, H: 100}, scene.Identity, canvasTextStyle{}, 1, &thCopy)
		if sig1.equals(sig2) {
			t.Fatal("canvasPaintInputSig must snapshot Theme by value to detect in-place Theme mutation")
		}
	})

	t.Run("committed_canvas_dynamic_input_drift_detection", func(t *testing.T) {
		sig := NewState(1)
		img := NewImageBuffer(makeTestRGBA(4, 4, 1))
		paintCalls := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Canvas(func(p *Painter) {
				paintCalls++
				_ = sig.Get(p)
				_ = p.frameTime()
				p.DrawImageBuffer(img, Rect{X: 0, Y: 0, Width: 20, Height: 20})
			}).Style(NewStyle().Width(80).Height(80).Build()),
		})
		defer hc.Close()
		if paintCalls != 1 {
			t.Fatalf("initial paintCalls = %d, want 1", paintCalls)
		}
		pipe := hc.win.pipeline
		var onlyPath string
		var rec *canvasSceneRecording
		for k, v := range pipe.committedCanvasTape {
			onlyPath, rec = k, v
		}
		if rec == nil || len(rec.deps) != 1 || len(rec.images) != 1 || rec.now.IsZero() {
			t.Fatalf("unexpected committedCanvasTape entry: %+v", rec)
		}

		// 1. Reactive dep version drift detected read-only without re-invoking paintFn.
		origDepVer := rec.deps[0].version
		rec.deps[0].version = origDepVer + 99
		err := hc.VerifyIncremental()
		rec.deps[0].version = origDepVer
		if err == nil {
			t.Fatal("expected committed canvas reactive dep drift mismatch")
		}
		if paintCalls != 1 {
			t.Fatalf("dep drift check must not re-invoke paintFn: paintCalls=%d", paintCalls)
		}

		// 2. DE-2: ImageBuffer deliveredVer drift (UI received newer version without repainting Canvas) detected read-only.
		entry := pipe.canvasImages.committed[img]
		origDelivered := entry.deliveredVer
		entry.deliveredVer = origDelivered + 1
		pipe.canvasImages.committed[img] = entry
		err = hc.VerifyIncremental()
		entry.deliveredVer = origDelivered
		pipe.canvasImages.committed[img] = entry
		if err == nil {
			t.Fatal("expected committed canvas ImageBuffer drift mismatch")
		}

		// 3. DE-1: Frame clock drift detected read-only when stillMoving == true && rec.now != p.now.
		origNow := rec.now
		origMoving := rec.stillMoving
		rec.stillMoving = true
		rec.now = origNow.Add(time.Second)
		err = hc.VerifyIncremental()
		rec.now = origNow
		rec.stillMoving = origMoving
		if err == nil {
			t.Fatal("expected committed canvas clock drift mismatch when stillMoving is true")
		}

		// 4. Extra unconsumed committedCanvas entry detected when tape == nil.
		pipe.committedCanvasTape[onlyPath+"/ghost"] = rec
		err = hc.VerifyIncremental()
		delete(pipe.committedCanvasTape, onlyPath+"/ghost")
		if err == nil {
			t.Fatal("expected unconsumed committedCanvas entry mismatch with nil tape")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after restore failed: %v", err)
		}
		if paintCalls != 1 {
			t.Fatalf("all dynamic drift checks must never re-invoke paintFn: paintCalls=%d", paintCalls)
		}
	})

	t.Run("verify_incremental_false_with_visible_canvas_returns_diagnostic_error", func(t *testing.T) {
		paintCalls := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Canvas(func(p *Painter) {
						paintCalls++
						p.FillRect(0, 0, 20, 20, RGB(0x1144aa))
					}).Style(NewStyle().Width(80).Height(80).Build())
				},
				func(error, func()) Element {
					return Div().Style(NewStyle().Width(80).Height(80).Build())
				},
			),
		})
		defer hc.Close()
		err := hc.VerifyIncremental()
		if err == nil {
			t.Fatal("VerifyIncremental with VerifyIncremental=false and visible Canvas must return error")
		}
		if _, ok := errors.AsType[oracleCanvasRecordingDisabledError](err); !ok {
			t.Fatalf("expected oracleCanvasRecordingDisabledError, got %T: %v", err, err)
		}
		if paintCalls != 1 {
			t.Fatalf("paintCalls = %d, want 1", paintCalls)
		}
	})
}

func TestPainterTextColorLiveInheritedThemeAndInactiveGuard(t *testing.T) {
	t.Parallel()

	// Zero-value and nil Painter return zero ResolvedColor cleanly.
	var nilPainter *Painter
	if got := nilPainter.TextColor(); got != (ResolvedColor{}) {
		t.Fatalf("nil Painter.TextColor() = %+v, want zero", got)
	}
	if got := (&Painter{}).TextColor(); got != (ResolvedColor{}) {
		t.Fatalf("inactive Painter.TextColor() = %+v, want zero", got)
	}

	var (
		gotDefault     ResolvedColor
		gotOverride    ResolvedColor
		gotInvalidCTM  ResolvedColor
		retainedCanvas *Painter
	)
	overrideColor := NewState(ColorAccentText)
	app := NewApp()
	light := LightTheme()
	app.SetTheme(light)

	root := Column(
		Canvas(func(p *Painter) {
			gotDefault = p.TextColor()
			retainedCanvas = p
			p.Save()
			p.Scale(float32(math.NaN()), 1) // invalidates CTM -> p.ready() == false
			gotInvalidCTM = p.TextColor()
			p.Restore()
		}).Style(NewStyle().Size(40).Build()),
		Func(func(cx *Cx) Element {
			c := overrideColor.Get(cx)
			return Div().Style(NewStyle().TextColor(c).Build()).Child(
				Canvas(func(p *Painter) {
					gotOverride = p.TextColor()
				}).Style(NewStyle().Size(40).Build()),
			)
		}),
	)

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Root:                 root,
		Width:                160,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	if gotDefault != light.Text.Resolve(light) {
		t.Fatalf("Light default Painter.TextColor() = %+v, want %+v", gotDefault, light.Text.Resolve(light))
	}
	if gotOverride != light.AccentText.Resolve(light) {
		t.Fatalf("Light overridden Painter.TextColor() = %+v, want %+v", gotOverride, light.AccentText.Resolve(light))
	}
	if gotInvalidCTM != (ResolvedColor{}) {
		t.Fatalf("invalid CTM Painter.TextColor() = %+v, want zero", gotInvalidCTM)
	}
	// Stale retained Painter after paint callback exits must return zero.
	if retainedCanvas == nil || retainedCanvas.TextColor() != (ResolvedColor{}) {
		t.Fatalf("stale Painter.TextColor() = %+v, want zero", retainedCanvas.TextColor())
	}

	// Theme switch updates inherited default and semantic override text color.
	dark := DarkTheme()
	app.SetTheme(dark)
	overrideColor.Set(ColorDanger)
	hc.Frame()

	if gotDefault != dark.Text.Resolve(dark) {
		t.Fatalf("Dark default Painter.TextColor() = %+v, want %+v", gotDefault, dark.Text.Resolve(dark))
	}
	if gotOverride != dark.Danger.Resolve(dark) {
		t.Fatalf("Dark overridden Painter.TextColor() = %+v, want %+v", gotOverride, dark.Danger.Resolve(dark))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Painter.TextColor theme switch: %v", err)
	}
}

// #25: TestCanvasNonOracleDelayAndOracleCommittedTapeDrift verifies escaped Painter safety
// after resetAfterPaint(), non-Oracle Canvas Delay wake, Oracle verifyCanvasDelayWakes,
// root->nil clearEmptyCanvasState both branches, rewindCanvasPaintTx delayLogLen rollback,
// and committed canvas tape drift detection for delayWakeAt, motionMode, and motionEpoch.
func TestCanvasNonOracleDelayAndOracleCommittedTapeDrift(t *testing.T) {
	t.Parallel()

	t.Run("escaped_painter_inert_and_non_oracle_canvas_delay_wakes_on_due", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		var escaped *Painter
		var lastVal float32 = -1
		draws := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                160,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(60*time.Millisecond).Ease(Linear))
				return Canvas(func(p *Painter) {
					escaped = p
					draws++
					lastVal = anim.Value(p)
					p.FillRect(0, 0, 20, 20, RGB(0x2266aa))
				}).Style(NewStyle().Width(60).Height(40).Build())
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Escaped Painter after resetAfterPaint() must be completely inert and zero-panic.
		if escaped == nil {
			t.Fatal("expected captured Painter")
		}
		if v := anim.Value(escaped); v != 100 {
			t.Fatalf("escaped Painter anim.Value = %v, want fallback targetRaw 100", v)
		}
		if anim.Animating(escaped) {
			t.Fatal("escaped Painter anim.Animating must return false")
		}
		escaped.wakeAt(time.Now().Add(time.Second))
		_ = escaped.motionMode()
		_ = escaped.motionEpoch()

		if hc.Animating() {
			t.Fatal("non-Oracle Canvas in pure Delay must report Animating() == false")
		}
		if !hasDedicatedDelayTimer(hc.win) {
			t.Fatal("non-Oracle Canvas in pure Delay must arm dedicated AnimDelayWake timer")
		}
		if lastVal != 0 {
			t.Fatalf("during delay lastVal = %v, want 0", lastVal)
		}

		// Advance past 60ms delay into interpolation (t=110ms => ~50).
		hc.Advance(110 * time.Millisecond)
		if !hc.Animating() {
			t.Fatal("expected Animating() == true after non-Oracle Canvas delay expired")
		}
		if lastVal <= 20 || lastVal >= 80 {
			t.Fatalf("non-Oracle Canvas mid-interpolation lastVal = %v, want ~50", lastVal)
		}
	})

	t.Run("oracle_verifyCanvasDelayWakes_clearEmpty_rewind_and_committed_tape_drift", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		failSecond := NewState(false)
		hc := newTestCore(t, Func(func(cx *Cx) Element {
			anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(80*time.Millisecond).Ease(Linear))
			return Column(
				Canvas(func(p *Painter) {
					_ = anim.Value(p)
					p.FillRect(0, 0, 20, 20, RGB(0x3377bb))
				}).Style(NewStyle().Width(40).Height(20).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(p *Painter) {
							_ = anim.Value(p)
							if failSecond.Get(p) {
								panic(errors.New("canvas paint panic to trigger rewindCanvasPaintTx"))
							}
							p.FillRect(0, 0, 20, 20, RGB(0xbb3333))
						}).Style(NewStyle().Width(40).Height(20).Build())
					},
					func(_ error, _ func()) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build())
					},
				),
			)
		}), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		// Trigger rewindCanvasPaintTx (including delayLogLen rewind) via ErrorBoundary catch in paint.
		failSecond.Set(true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Verify committed canvas tape drift checks for delayWakeAt, motionMode, and motionEpoch.
		pipe := hc.pipeline()
		t0 := pipe.now
		baseRec := &canvasSceneRecording{
			now:         t0,
			delayWakeAt: t0.Add(50 * time.Millisecond),
			motionMode:  platform.MotionFull,
			motionEpoch: pipe.effectiveMotionEpoch(),
		}
		pipe.oracle = &frameOracleRun{vrc: &verifyReadContext{app: hc.app, now: t0}}
		defer func() { pipe.oracle = nil }()

		// delayWakeAt reached -> panic mismatch
		pipe.now = t0.Add(50 * time.Millisecond)
		if !recoverPanic(func() { pipe.verifyCommittedCanvasDynamicInputs("/c", baseRec) }) {
			t.Fatal("expected mismatch panic when committed canvas delayWakeAt reached")
		}
		pipe.now = t0

		// motionMode drifted -> panic mismatch
		badMode := *baseRec
		badMode.motionMode = platform.MotionWithoutMovement
		if !recoverPanic(func() { pipe.verifyCommittedCanvasDynamicInputs("/c", &badMode) }) {
			t.Fatal("expected mismatch panic when committed canvas motionMode drifted")
		}

		// motionEpoch drifted -> panic mismatch
		badEpoch := *baseRec
		badEpoch.motionEpoch.movementVersion++
		if !recoverPanic(func() { pipe.verifyCommittedCanvasDynamicInputs("/c", &badEpoch) }) {
			t.Fatal("expected mismatch panic when committed canvas motionEpoch drifted")
		}
		pipe.oracle = nil

		// True root -> nil exercises clearEmptyCanvasState in BOTH main and verifyOnly.
		pipe.rootEl = nil
		pipe.tree.rootSub.state = computedDirty
		hc.Frame()
		assertVerifyClean(t, hc)
		if len(pipe.tree.anim.delayWakes) != 0 {
			t.Fatalf("root->nil must clear canvas delayWakes, got %+v", pipe.tree.anim.delayWakes)
		}
	})
}

func TestPainterCanRecordAnimClockSymmetry(t *testing.T) {
	t.Parallel()
	app := NewApp()
	now := time.Unix(100, 0)
	wake := now.Add(50 * time.Millisecond)

	var nilP *Painter
	nilP.stillMoving()
	nilP.wakeAt(wake)
	if got := nilP.frameTime(); !got.IsZero() {
		t.Fatalf("nil Painter.frameTime() = %v, want zero", got)
	}

	dummyPipe := &framePipeline{}
	dummyNode := &RenderNode{}
	for _, tc := range []struct {
		name string
		p    *Painter
	}{
		{name: "not_live", p: &Painter{app: app, readTarget: &readRecorder{}, now: now}},
		{name: "nil_readTarget", p: &Painter{app: app, pipe: dummyPipe, node: dummyNode, sc: &scene.Scene{}, now: now}},
		{name: "nil_app", p: &Painter{pipe: dummyPipe, node: dummyNode, sc: &scene.Scene{}, readTarget: &readRecorder{}, now: now}},
	} {
		rec := &canvasSceneRecording{}
		tc.p.rec = rec
		gotNow := tc.p.frameTime()
		if tc.p.live() {
			if !gotNow.Equal(now) {
				t.Fatalf("%s: frameTime() = %v, want %v", tc.name, gotNow, now)
			}
		} else if !gotNow.IsZero() {
			t.Fatalf("%s: frameTime() = %v, want zero", tc.name, gotNow)
		}
		tc.p.stillMoving()
		tc.p.wakeAt(wake)
		if tc.p.readTarget != nil && (tc.p.readTarget.stillMoving || !tc.p.readTarget.delayWakeAt.IsZero()) {
			t.Fatalf("%s: readTarget mutated unexpectedly: %+v", tc.name, tc.p.readTarget)
		}
		if !rec.now.IsZero() || !rec.delayWakeAt.IsZero() {
			t.Fatalf("%s: recording mutated unexpectedly: %+v", tc.name, rec)
		}
	}

	roTarget := &readRecorder{}
	roRec := &canvasSceneRecording{}
	roP := &Painter{app: app, pipe: dummyPipe, node: dummyNode, sc: &scene.Scene{}, readTarget: roTarget, rec: roRec, now: now}
	app.withPhase(phaseVerifyReadOnly, func() {
		if got := roP.frameTime(); !got.Equal(now) {
			t.Fatalf("VerifyReadOnly frameTime() = %v, want %v", got, now)
		}
		roP.stillMoving()
		roP.wakeAt(wake)
	})
	if roTarget.stillMoving || !roTarget.delayWakeAt.IsZero() || !roRec.now.IsZero() || !roRec.delayWakeAt.IsZero() {
		t.Fatalf("VerifyReadOnly must block both stillMoving and wakeAt: target=%+v rec=%+v", roTarget, roRec)
	}

	okTarget := &readRecorder{}
	okRec := &canvasSceneRecording{}
	okP := &Painter{app: app, pipe: dummyPipe, node: dummyNode, sc: &scene.Scene{}, readTarget: okTarget, rec: okRec, now: now}
	if got := okP.frameTime(); !got.Equal(now) || !okRec.now.Equal(now) {
		t.Fatalf("live Painter.frameTime() = %v (rec.now=%v), want %v", got, okRec.now, now)
	}
	okRec.now = time.Time{}
	okP.stillMoving()
	okP.wakeAt(wake)
	if !okTarget.stillMoving || !okTarget.delayWakeAt.Equal(wake) || !okRec.now.Equal(now) || !okRec.delayWakeAt.Equal(wake) {
		t.Fatalf("live Painter failed to record anim clock symmetrically: target=%+v rec=%+v", okTarget, okRec)
	}
}

func TestCommittedCanvasStaticAndSettledMotionModeToggleOracleClean(t *testing.T) {
	t.Parallel()
	var anim Animated[float32]
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			Canvas(func(p *Painter) {
				p.FillRect(0, 0, 40, 20, testRGB(0.2, 0.4, 0.8))
			}).Style(NewStyle().Width(40).Height(20).Build()),
			Canvas(func(p *Painter) {
				w := anim.Value(p)
				p.FillRect(0, 0, 10+w, 20, testRGB(0.8, 0.3, 0.2))
			}).Style(NewStyle().Width(80).Height(20).Build()),
		),
		Width:                200,
		Height:               120,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	hc.Settle()
	assertVerifyClean(t, hc)

	hc.win.Run(func(cx *Cx) {
		anim.AnimateTo(cx, 30, Timing{}.Duration(100*time.Millisecond).Ease(Linear))
	})
	hc.Frame()
	hc.Advance(120 * time.Millisecond)
	assertVerifyClean(t, hc)

	hc.app.setMotionMode(platform.MotionWithoutMovement)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after setMotionMode(WithoutMovement) failed: %v", err)
	}
	hc.app.setMotionMode(platform.MotionFull)
	hc.Frame()
	assertVerifyClean(t, hc)
}

func TestCanvasDrawImageAndBufferContracts(t *testing.T) {
	t.Parallel()

	app := NewApp()
	imm := NewImageFromRGBA(makeTestRGBA(8, 8, 44))
	buf := NewImageBuffer(makeTestRGBA(8, 8, 77))
	immPaintCalls := 0
	bufPaintCalls := 0
	hcImm := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                120,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Canvas(func(p *Painter) {
			immPaintCalls++
			p.DrawImage(imm, Rect{Width: 30, Height: 30})
			p.DrawImage(nil, Rect{Width: 10, Height: 10})
			p.DrawImage(imm, Rect{Width: 10, Height: 10}, DrawImageOptions{}, DrawImageOptions{})
			p.DrawImage(imm, Rect{Width: 10, Height: 10}, DrawImageOptions{Filter: ImageFilter(9)})
		}).Style(NewStyle().Width(50).Height(50).Build()),
	})
	defer hcImm.Close()
	hcBuf := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                120,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Canvas(func(p *Painter) {
			bufPaintCalls++
			p.DrawImageBuffer(buf, Rect{Width: 30, Height: 30})
			p.DrawImageBuffer(nil, Rect{Width: 10, Height: 10})
		}).Style(NewStyle().Width(50).Height(50).Build()),
	})
	defer hcBuf.Close()

	// Immutable DrawImage creates zero subscriptions and does not record into committedCanvasTape.images.
	if len(hcImm.win.pipeline.canvasImages.committed) != 0 {
		t.Fatalf("immutable window canvasImages.committed len = %d, want 0", len(hcImm.win.pipeline.canvasImages.committed))
	}
	for _, rec := range hcImm.win.pipeline.committedCanvasTape {
		if len(rec.images) != 0 {
			t.Fatalf("immutable Canvas recorded %d image subscriptions, want 0", len(rec.images))
		}
	}
	if len(hcImm.win.errLedger.entries) != 2 {
		t.Fatalf("expected 2 ErrInvalidInput entries from DrawImage invalid opts, got %d", len(hcImm.win.errLedger.entries))
	}
	if len(hcBuf.win.pipeline.canvasImages.committed) != 1 || buf.subCount() != 1 {
		t.Fatalf("ImageBuffer subscription mismatch: committed=%d subCount=%d, want 1/1", len(hcBuf.win.pipeline.canvasImages.committed), buf.subCount())
	}

	// Updating ImageBuffer triggers repaint only on hcBuf, leaving hcImm completely clean.
	buf.Update(makeTestRGBA(8, 8, 88))
	hcImm.Frame()
	hcBuf.Frame()
	if immPaintCalls != 1 {
		t.Fatalf("immutable Canvas repainted unexpectedly: immPaintCalls=%d, want 1", immPaintCalls)
	}
	if bufPaintCalls != 2 {
		t.Fatalf("ImageBuffer Canvas did not repaint after Update: bufPaintCalls=%d, want 2", bufPaintCalls)
	}
	if err := hcImm.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental on immutable Canvas failed: %v", err)
	}
	if err := hcBuf.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental on ImageBuffer Canvas failed: %v", err)
	}

	// Inactive painter calls are safe no-ops.
	var inactive Painter
	inactive.DrawImage(imm, Rect{Width: 10, Height: 10})
	inactive.DrawImageBuffer(buf, Rect{Width: 10, Height: 10})
}

func TestAnimationTimePublicPrimitive(t *testing.T) {
	t.Parallel()

	// Nil interface and all 4 typed-nil FrameClock implementations return zero time cleanly.
	if got := AnimationTime(nil); !got.IsZero() {
		t.Fatalf("AnimationTime(nil) = %v, want zero", got)
	}
	var nilPainter *Painter
	var nilCx *Cx
	var nilPaintCtx *paintReadCtx
	var nilVerifyCtx *verifyReadContext
	for _, fc := range []FrameClock{nilPainter, nilCx, nilPaintCtx, nilVerifyCtx} {
		if got := AnimationTime(fc); !got.IsZero() {
			t.Fatalf("AnimationTime(%T(nil)) = %v, want zero", fc, got)
		}
	}

	animate := NewState(true)
	var gotTimes []time.Time
	var eventTime time.Time
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                120,
		Height:               120,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			Canvas(func(p *Painter) {
				if animate.Get(p) {
					gotTimes = append(gotTimes, AnimationTime(p))
				}
			}).Style(NewStyle().Width(60).Height(40).Build()),
			Div().Style(NewStyle().Width(60).Height(40).Build()).OnClick(func(cx *Cx) {
				eventTime = AnimationTime(cx)
			}),
		),
	})
	defer hc.Close()

	if !hc.Animating() {
		t.Fatal("Canvas calling AnimationTime(p) must mark window Animating()")
	}
	if len(gotTimes) != 1 || gotTimes[0].IsZero() {
		t.Fatalf("unexpected initial AnimationTime samples: %v", gotTimes)
	}
	hc.Advance(16 * time.Millisecond)
	hc.Frame()
	if len(gotTimes) != 2 || !gotTimes[1].After(gotTimes[0]) {
		t.Fatalf("AnimationTime did not advance across animated frame: %v", gotTimes)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental while animating failed: %v", err)
	}

	// Stopping AnimationTime calls transitions Animating() back to false.
	animate.Set(false)
	hc.Frame()
	if hc.Animating() {
		t.Fatal("window must stop Animating() once AnimationTime is no longer called")
	}

	// Event Cx calling AnimationTime returns a timestamp without starting continuous animation.
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 10, Y: 55}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 55}})
	if eventTime.IsZero() {
		t.Fatal("AnimationTime(eventCx) returned zero time")
	}
	if hc.Animating() {
		t.Fatal("AnimationTime(eventCx) must not enable window Animating()")
	}

	// Forbidden lifecycle phases (OnUnmount / App.Close -> phaseDisposing, Resource.MutateInPlace -> phaseMutatingInPlace)
	// must reject AnimationTime on a captured *Cx with lifecyclePhaseError{op: "AnimationTime"}.
	showChild := NewState(true)
	var capturedCx *Cx
	var rootRes, childRes *Resource[int]
	unmountChecked := false
	closeUnmountChecked := false
	closeApp := NewApp()
	hcPhase := newTestHeadless(t, corebridge.HeadlessConfig{
		App:         closeApp,
		Width:       80,
		Height:      80,
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			var child Element
			if showChild.Get(cx) {
				child = Mount(func(ic *InitContext) *mountHookComp {
					childRes = NewResource(
						ic,
						func(ReadContext) (int, bool) { return 0, false },
						func(ResourceContext, int) (int, error) { return 0, nil },
						WithDispose(func(int) {
							unmountChecked = true
							assertLifecycleOpPhase(t, "AnimationTime", phaseDisposing.String(), func() {
								_ = AnimationTime(capturedCx)
							})
						}),
					)
					return &mountHookComp{}
				})
			}
			return Column(
				Mount(func(ic *InitContext) *mountHookComp {
					rootRes = NewResource(
						ic,
						func(ReadContext) (int, bool) { return 0, false },
						func(ResourceContext, int) (int, error) { return 0, nil },
						WithDispose(func(int) {
							closeUnmountChecked = true
							assertLifecycleOpPhase(t, "AnimationTime", phaseDisposing.String(), func() {
								_ = AnimationTime(capturedCx)
							})
						}),
					)
					return &mountHookComp{}
				}),
				child,
			)
		}),
	})
	hcPhase.win.Run(func(cx *Cx) { capturedCx = cx })
	if capturedCx == nil || rootRes == nil || childRes == nil {
		t.Fatal("failed to capture *Cx or *Resource for AnimationTime phase guard test")
	}

	rootRes.Mutate(7)
	childRes.Mutate(9)
	mutateChecked := false
	rootRes.MutateInPlace(func(*int) {
		mutateChecked = true
		assertLifecycleOpPhase(t, "AnimationTime", phaseMutatingInPlace.String(), func() {
			_ = AnimationTime(capturedCx)
		})
	})
	if !mutateChecked {
		t.Fatal("Resource.MutateInPlace callback did not run")
	}

	showChild.Set(false)
	hcPhase.Frame()
	if !unmountChecked {
		t.Fatal("OnUnmount resource WithDispose callback did not run")
	}

	closeApp.closeApp()
	if !closeUnmountChecked {
		t.Fatal("App.Close resource WithDispose callback did not run")
	}
	hcPhase.Close()
}

func TestAnimationTimeHeadlessManualClockContract(t *testing.T) {
	t.Parallel()

	t.Run("no_manual_clock_headless_stationary", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		var cxCalls, paintRCCalls, painterCalls, eventCalls int
		var badNonZero string
		recordZero := func(tag string, got time.Time) {
			if !got.IsZero() && badNonZero == "" {
				badNonZero = tag + "=" + got.String()
			}
		}

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                120,
			Height:               120,
			ManualClock:          false,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				got := AnimationTime(cx)
				recordZero("cx", got)
				if !IsVerifyReadOnly(cx) {
					cxCalls++
				}
				return Column(
					Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{
						Style: func(fc FrameClock, _ *PaintStyleBuilder) {
							got := AnimationTime(fc)
							recordZero("paintReadCtx", got)
							if !IsVerifyReadOnly(fc) {
								paintRCCalls++
							}
						},
					}),
					Canvas(func(p *Painter) {
						got := AnimationTime(p)
						recordZero("painter", got)
						painterCalls++
						p.FillRect(0, 0, 20, 20, RGB(0x224466))
					}).Style(NewStyle().Width(60).Height(30).Build()),
					Div().Style(NewStyle().Width(60).Height(30).Build()).OnClick(func(ecx *Cx) {
						got := AnimationTime(ecx)
						recordZero("eventCx", got)
						eventCalls++
					}),
				)
			}),
		})
		defer hc.Close()

		if hc.Animating() {
			t.Fatal("headless window without ManualClock must report Animating() == false")
		}
		if badNonZero != "" {
			t.Fatalf("AnimationTime returned non-zero in headless without ManualClock: %s", badNonZero)
		}
		if cxCalls == 0 || paintRCCalls == 0 || painterCalls == 0 {
			t.Fatalf("expected all FrameClock sites to run: cx=%d paintRC=%d painter=%d", cxCalls, paintRCCalls, painterCalls)
		}

		// Trigger event Cx + second frame + incremental Oracle verification.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 10, Y: 75}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 75}})
		if eventCalls != 1 || badNonZero != "" || hc.Animating() {
			t.Fatalf("eventCx in non-ManualClock headless: calls=%d bad=%q animating=%v", eventCalls, badNonZero, hc.Animating())
		}
		tick.Set(1)
		hc.Frame()
		if hc.Animating() || badNonZero != "" {
			t.Fatalf("second frame in non-ManualClock headless: animating=%v bad=%q", hc.Animating(), badNonZero)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental in non-ManualClock headless: %v", err)
		}

		// Direct coverage for verifyReadContext, inactive Painter, and nil framePipeline helper.
		sampleNow := time.Unix(1700000000, 123456789)
		if got := AnimationTime(&verifyReadContext{app: hc.app, now: sampleNow, noAnimClock: true}); !got.IsZero() {
			t.Fatalf("AnimationTime(verifyReadContext{noAnimClock: true}) = %v, want zero", got)
		}
		if got := AnimationTime(&verifyReadContext{app: hc.app, now: sampleNow, noAnimClock: false}); !got.Equal(sampleNow) {
			t.Fatalf("AnimationTime(verifyReadContext{noAnimClock: false}) = %v, want %v", got, sampleNow)
		}
		if got := AnimationTime(&Painter{}); !got.IsZero() {
			t.Fatalf("AnimationTime(inactive Painter) = %v, want zero", got)
		}
		var nilPipe *framePipeline
		if !nilPipe.hasAnimationClock() {
			t.Fatal("nil framePipeline must default hasAnimationClock() == true")
		}

		// Phase guard still executes before hasAnimationClock() check on non-ManualClock headless windows.
		var capturedCx *Cx
		var dispRes *Resource[int]
		var disposeChecked bool
		disposeApp := NewApp()
		hcDisp := newTestHeadless(t, corebridge.HeadlessConfig{
			App:         disposeApp,
			Width:       64,
			Height:      64,
			ManualClock: false,
			Root: Mount(func(ic *InitContext) *mountHookComp {
				dispRes = NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (int, error) { return 0, nil },
					WithDispose(func(int) {
						disposeChecked = true
						assertLifecycleOpPhase(t, "AnimationTime", phaseDisposing.String(), func() {
							_ = AnimationTime(capturedCx)
						})
					}),
				)
				return &mountHookComp{}
			}),
		})
		hcDisp.win.Run(func(cx *Cx) { capturedCx = cx })
		dispRes.Mutate(1)
		disposeApp.closeApp()
		hcDisp.Close()
		if !disposeChecked {
			t.Fatal("non-ManualClock disposing phase guard did not execute")
		}
	})

	t.Run("manual_clock_headless_animates_all_clocks", func(t *testing.T) {
		t.Parallel()
		var cxTime, paintRCTime, painterTime time.Time
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                120,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				tCx := AnimationTime(cx)
				if !IsVerifyReadOnly(cx) {
					cxTime = tCx
				}
				return Column(
					Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{
						Style: func(fc FrameClock, _ *PaintStyleBuilder) {
							tRC := AnimationTime(fc)
							if !IsVerifyReadOnly(fc) {
								paintRCTime = tRC
							}
						},
					}),
					Canvas(func(p *Painter) {
						painterTime = AnimationTime(p)
						p.FillRect(0, 0, 20, 20, RGB(0x226644))
					}).Style(NewStyle().Width(60).Height(30).Build()),
				)
			}),
		})
		defer hc.Close()

		if !hc.Animating() {
			t.Fatal("ManualClock headless window calling AnimationTime must report Animating() == true")
		}
		if cxTime.IsZero() || !cxTime.Equal(paintRCTime) || !cxTime.Equal(painterTime) {
			t.Fatalf("initial ManualClock AnimationTime mismatch: cx=%v paintRC=%v painter=%v", cxTime, paintRCTime, painterTime)
		}
		t0 := cxTime
		hc.Advance(25 * time.Millisecond)
		hc.Frame()
		if !hc.Animating() {
			t.Fatal("ManualClock headless window must stay Animating() == true after Advance")
		}
		if !cxTime.After(t0) || !cxTime.Equal(paintRCTime) || !cxTime.Equal(painterTime) {
			t.Fatalf("advanced ManualClock AnimationTime mismatch: t0=%v cx=%v paintRC=%v painter=%v", t0, cxTime, paintRCTime, painterTime)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental with ManualClock AnimationTime: %v", err)
		}
	})
}

func TestAnimationTimeCxZeroAllocs(t *testing.T) {
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:       64,
		Height:      64,
		ManualClock: true,
		Root:        Div(),
	})
	defer hc.Close()
	cx := &Cx{app: hc.app, win: hc.win, now: hc.win.pipeline.now}
	if got := AnimationTime(cx); got.IsZero() {
		t.Fatal("AnimationTime(cx) returned zero time")
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = AnimationTime(cx)
	})
	if allocs != 0 {
		t.Fatalf("AnimationTime(cx) allocated %v allocs/op, want 0", allocs)
	}
}

func TestPainterLayoutDirectionLiveAndInactive(t *testing.T) {
	t.Parallel()

	var nilPainter *Painter
	if got := nilPainter.LayoutDirection(); got != LayoutDirectionLeftToRight {
		t.Fatalf("nil Painter.LayoutDirection() = %v, want LTR", got)
	}
	if got := (&Painter{}).LayoutDirection(); got != LayoutDirectionLeftToRight {
		t.Fatalf("inactive Painter.LayoutDirection() = %v, want LTR", got)
	}

	var gotLTR, gotRTL, gotInvalidCTM LayoutDirection
	var retained *Painter
	dirState := NewState(LayoutDirectionRightToLeft)

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                160,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			Canvas(func(p *Painter) {
				gotLTR = p.LayoutDirection()
				retained = p
				p.Save()
				p.Scale(float32(math.NaN()), 1)
				gotInvalidCTM = p.LayoutDirection()
				p.Restore()
			}).Style(NewStyle().Size(40).Build()),
			Func(func(cx *Cx) Element {
				return Div().Style(NewStyle().LayoutDirection(dirState.Get(cx)).Build()).Child(
					Canvas(func(p *Painter) {
						gotRTL = p.LayoutDirection()
					}).Style(NewStyle().Size(40).Build()),
				)
			}),
		),
	})
	defer hc.Close()

	if gotLTR != LayoutDirectionLeftToRight {
		t.Fatalf("default LayoutDirection() = %v, want LTR", gotLTR)
	}
	if gotRTL != LayoutDirectionRightToLeft {
		t.Fatalf("RTL inherited LayoutDirection() = %v, want RTL", gotRTL)
	}
	if gotInvalidCTM != LayoutDirectionLeftToRight {
		t.Fatalf("invalid CTM LayoutDirection() = %v, want LTR", gotInvalidCTM)
	}
	if retained == nil || retained.LayoutDirection() != LayoutDirectionLeftToRight {
		t.Fatalf("stale Painter.LayoutDirection() = %v, want LTR", retained.LayoutDirection())
	}

	dirState.Set(LayoutDirectionLeftToRight)
	hc.Frame()
	if gotRTL != LayoutDirectionLeftToRight {
		t.Fatalf("switched LayoutDirection() = %v, want LTR", gotRTL)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after LayoutDirection switch failed: %v", err)
	}
}
