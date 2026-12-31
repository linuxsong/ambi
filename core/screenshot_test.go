package core

import (
	"errors"
	"image"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type captureOffscreenRasterizer struct {
	lastScene  *scene.Scene
	lastGlyphs any
	renderCnt  int
	closeCnt   int
}

func (c *captureOffscreenRasterizer) RenderImage(sceneVal any, glyphRasterizer any) (*image.RGBA, error) {
	sc, ok := sceneVal.(*scene.Scene)
	if !ok || sc == nil {
		return nil, errors.New("invalid scene")
	}
	c.lastScene = sc
	c.lastGlyphs = glyphRasterizer
	c.renderCnt++
	return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
}

func (c *captureOffscreenRasterizer) ReleaseImages([]uint64) {}

func (c *captureOffscreenRasterizer) Close() {
	c.closeCnt++
}

type valueOffscreenRasterizer struct {
	rendered *int
}

func (v valueOffscreenRasterizer) RenderImage(sceneVal any, _ any) (*image.RGBA, error) {
	sc := sceneVal.(*scene.Scene)
	if v.rendered != nil {
		*v.rendered++
	}
	return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
}

func (valueOffscreenRasterizer) ReleaseImages([]uint64) {}
func (valueOffscreenRasterizer) Close()                 {}

type funcOffscreenRasterizer func(any, any) (*image.RGBA, error)

func (f funcOffscreenRasterizer) RenderImage(s, g any) (*image.RGBA, error) { return f(s, g) }
func (funcOffscreenRasterizer) ReleaseImages([]uint64)                      {}
func (funcOffscreenRasterizer) Close()                                      {}

type sliceOffscreenRasterizer []byte

func (sliceOffscreenRasterizer) RenderImage(any, any) (*image.RGBA, error) { return nil, nil }
func (sliceOffscreenRasterizer) ReleaseImages([]uint64)                    {}
func (sliceOffscreenRasterizer) Close()                                    {}

type mapOffscreenRasterizer map[int]int

func (mapOffscreenRasterizer) RenderImage(any, any) (*image.RGBA, error) { return nil, nil }
func (mapOffscreenRasterizer) ReleaseImages([]uint64)                    {}
func (mapOffscreenRasterizer) Close()                                    {}

type chanOffscreenRasterizer chan struct{}

func (chanOffscreenRasterizer) RenderImage(any, any) (*image.RGBA, error) { return nil, nil }
func (chanOffscreenRasterizer) ReleaseImages([]uint64)                    {}
func (chanOffscreenRasterizer) Close()                                    {}

func assertScreenshotPanicsLifecycle(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected lifecyclePhaseError panic, got none")
		}
		if _, ok := r.(lifecyclePhaseError); !ok {
			t.Fatalf("expected lifecyclePhaseError, got %T (%v)", r, r)
		}
	}()
	fn()
}

func TestWindowScreenshotLifecycleAndErrorPaths(t *testing.T) {
	// 1. Nil bridge handle safety.
	var nilHandle *appBridgeHandle
	if nilHandle.HasOffscreenRasterizerFactory() {
		t.Fatal("nil appBridgeHandle must report false")
	}
	nilHandle.SetOffscreenRasterizerFactory(nil)
	emptyHandle := &appBridgeHandle{}
	if emptyHandle.HasOffscreenRasterizerFactory() {
		t.Fatal("empty appBridgeHandle must report false")
	}
	emptyHandle.SetOffscreenRasterizerFactory(nil)

	// 2. Nil / closed Window and headlessCore guards.
	var nilWin *Window
	nilWin.closeScreenshot()
	if _, err := nilWin.screenshot(false); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("nil Window.screenshot err = %v, want errHeadlessClosed", err)
	}
	var nilHC *headlessCore
	if _, err := nilHC.Screenshot(false); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("nil headlessCore.Screenshot err = %v, want errHeadlessClosed", err)
	}

	app := NewApp()
	cfg := corebridge.AppBridge(app).(corebridge.OffscreenScreenshotConfig)
	if cfg.HasOffscreenRasterizerFactory() {
		t.Fatal("fresh App must not have offscreenRasterFactory")
	}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Root:   Div().Style(NewStyle().Width(64).Height(48).Background(RGB(0x112233)).Build()),
		Width:  64,
		Height: 48,
		Scale:  1,
	})

	// 3. No factory configured -> errNoScreenshotRenderer BEFORE redaction projection (P1-4).
	presented := hc.win.pipeline.render.presentedScene()
	presented.AddImage(scene.Image{
		Bounds:      scene.Rect{X: 0, Y: 0, W: 8, H: 8},
		Src:         image.NewRGBA(image.Rect(0, 0, 2, 2)),
		Key:         555,
		Opacity:     1,
		HostPrivate: true,
	})
	if _, err := hc.Screenshot(true); !errors.Is(err, errNoScreenshotRenderer) {
		t.Fatalf("without factory err = %v, want errNoScreenshotRenderer", err)
	}
	redAllocs := testing.AllocsPerRun(20, func() {
		_ = presented.Redacted()
	})
	if redAllocs < 3 {
		t.Fatalf("HostPrivate Redacted() expected >=3 allocs/op, got %v", redAllocs)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = hc.Screenshot(true)
	}); allocs >= redAllocs || allocs > 1 {
		t.Fatalf("missing-factory Screenshot(true) allocated %v allocs/op (Redacted=%v), want <=1 and < Redacted", allocs, redAllocs)
	}

	// 4. Factory returning untyped nil or any nillable typed-nil -> errNoScreenshotRenderer.
	nilFactories := []struct {
		name string
		fn   corebridge.OffscreenRasterizerFactory
	}{
		{"untyped_nil", func() corebridge.OffscreenRasterizer { return nil }},
		{"typed_nil_ptr", func() corebridge.OffscreenRasterizer { return (*captureOffscreenRasterizer)(nil) }},
		{"typed_nil_func", func() corebridge.OffscreenRasterizer { return funcOffscreenRasterizer(nil) }},
		{"typed_nil_slice", func() corebridge.OffscreenRasterizer { return sliceOffscreenRasterizer(nil) }},
		{"typed_nil_map", func() corebridge.OffscreenRasterizer { return mapOffscreenRasterizer(nil) }},
		{"typed_nil_chan", func() corebridge.OffscreenRasterizer { return chanOffscreenRasterizer(nil) }},
	}
	for _, tc := range nilFactories {
		cfg.SetOffscreenRasterizerFactory(tc.fn)
		if !cfg.HasOffscreenRasterizerFactory() {
			t.Fatalf("%s: expected HasOffscreenRasterizerFactory == true", tc.name)
		}
		if _, err := hc.Screenshot(false); !errors.Is(err, errNoScreenshotRenderer) {
			t.Fatalf("%s err = %v, want errNoScreenshotRenderer", tc.name, err)
		}
	}

	// 5. Valid value-receiver OffscreenRasterizer is accepted.
	valCalls := 0
	cfg.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		return valueOffscreenRasterizer{rendered: &valCalls}
	})
	imgVal, err := hc.Screenshot(false)
	if err != nil || imgVal.Bounds().Dx() != 64 || valCalls != 1 {
		t.Fatalf("value-receiver OffscreenRasterizer failed: img=%v err=%v calls=%d", imgVal, err, valCalls)
	}

	// 6. Replacing factory closes existing window rasterizer and lazily constructs the new one.
	var cap1 *captureOffscreenRasterizer
	cfg.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		cap1 = &captureOffscreenRasterizer{}
		return cap1
	})
	img1, err := hc.Screenshot(false)
	if err != nil || img1.Bounds().Dx() != 64 || cap1 == nil || cap1.renderCnt != 1 || cap1.lastGlyphs != hc.app.fonts.sys {
		t.Fatalf("capture screenshot failed: img=%v err=%v cap=%+v", img1, err, cap1)
	}
	if cap1.lastScene == nil || cap1.lastScene.HasHostPrivate() || len(cap1.lastScene.Images) != 0 {
		t.Fatalf("Screenshot(false) leaked HostPrivate image: hasHost=%v images=%d",
			cap1.lastScene.HasHostPrivate(), len(cap1.lastScene.Images))
	}
	// Second screenshot reuses cached per-window rasterizer and projects via single Redacted() pass.
	if _, err := hc.Screenshot(true); err != nil || cap1.renderCnt != 2 {
		t.Fatalf("second screenshot did not reuse rasterizer: err=%v cnt=%d", err, cap1.renderCnt)
	}
	if cap1.lastScene == nil || cap1.lastScene.HasHostPrivate() || len(cap1.lastScene.Images) != 0 {
		t.Fatalf("Screenshot(true) leaked HostPrivate image: hasHost=%v images=%d",
			cap1.lastScene.HasHostPrivate(), len(cap1.lastScene.Images))
	}
	var cap2 *captureOffscreenRasterizer
	cfg.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		cap2 = &captureOffscreenRasterizer{}
		return cap2
	})
	if cap1.closeCnt != 1 {
		t.Fatalf("replacing factory must close previous rasterizer, closeCnt=%d", cap1.closeCnt)
	}
	if _, err := hc.Screenshot(false); err != nil || cap2 == nil || cap2.renderCnt != 1 {
		t.Fatalf("rebuilt rasterizer failed: err=%v cap2=%+v", err, cap2)
	}

	// 7. No presented frame -> errNoPresentedFrame.
	prevCommitted := hc.win.pipeline.hasCommittedFrame
	prevPresented := hc.win.pipeline.render.hasPresented
	hc.win.pipeline.hasCommittedFrame = false
	hc.win.pipeline.render.hasPresented = false
	if _, err := hc.Screenshot(false); !errors.Is(err, errNoPresentedFrame) {
		t.Fatalf("unpresented err = %v, want errNoPresentedFrame", err)
	}
	hc.win.pipeline.hasCommittedFrame = prevCommitted
	hc.win.pipeline.render.hasPresented = prevPresented

	// 8. Window with w.app == nil and no cached rasterizer -> errNoScreenshotRenderer.
	savedApp := hc.win.app
	savedRas := hc.win.offscreenRaster
	hc.win.app = nil
	hc.win.offscreenRaster = nil
	if _, err := hc.win.screenshot(false); !errors.Is(err, errNoScreenshotRenderer) {
		t.Fatalf("w.app==nil err = %v, want errNoScreenshotRenderer", err)
	}
	hc.win.app = savedApp
	hc.win.offscreenRaster = savedRas

	// 9. Illegal phase guards: producingFrame and phasePaint panic with lifecyclePhaseError.
	hc.win.pipeline.producingFrame = true
	assertScreenshotPanicsLifecycle(t, func() { _, _ = hc.Screenshot(false) })
	hc.win.pipeline.producingFrame = false

	app.withPhase(phasePaint, func() {
		assertScreenshotPanicsLifecycle(t, func() { _, _ = hc.Screenshot(false) })
		assertScreenshotPanicsLifecycle(t, func() { cfg.SetOffscreenRasterizerFactory(nil) })
	})

	// 10. Close entry 1: headlessCore.closeInternal closes rasterizer and post-close returns errHeadlessClosed.
	hc.Close()
	if cap2.closeCnt != 1 {
		t.Fatalf("headlessCore.Close did not close screenshot rasterizer: closeCnt=%d", cap2.closeCnt)
	}
	if _, err := hc.Screenshot(false); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("post-close Screenshot err = %v, want errHeadlessClosed", err)
	}

	// 11. Close entry 2: App.closeApp on window with closeSelf == nil.
	capDirect := &captureOffscreenRasterizer{}
	directWin := &Window{
		app:             app,
		pipeline:        hc.win.pipeline,
		offscreenRaster: capDirect,
	}
	app.windows = append(app.windows, directWin)

	// 12. Close entry 3: App.finishCloseApp clears factory & closes any remaining window rasterizers.
	// First verify checkWriteAllowed still fires before !isAlive() after App close.
	app.closeApp()
	if capDirect.closeCnt != 1 {
		t.Fatalf("App.closeApp(closeSelf==nil) did not close rasterizer: closeCnt=%d", capDirect.closeCnt)
	}
	if cfg.HasOffscreenRasterizerFactory() {
		t.Fatal("closed App must report HasOffscreenRasterizerFactory == false")
	}
	// checkWriteAllowed must run before !isAlive() on closed App.
	app.withPhase(phaseBuild, func() {
		assertScreenshotPanicsLifecycle(t, func() { cfg.SetOffscreenRasterizerFactory(nil) })
	})
	// Idle SetOffscreenRasterizerFactory on closed App is a safe no-op.
	cfg.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer { return &captureOffscreenRasterizer{} })
	if cfg.HasOffscreenRasterizerFactory() {
		t.Fatal("SetOffscreenRasterizerFactory on closed App must remain no-op")
	}
	// Window attached to closed App (with w.closed == false) must return errHeadlessClosed.
	openWinOnClosedApp := &Window{app: app, pipeline: hc.win.pipeline}
	if _, err := openWinOnClosedApp.screenshot(false); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("closed-App window screenshot err = %v, want errHeadlessClosed", err)
	}

	// Exercise finishCloseApp window loop directly on a fresh App with a live window holding offscreenRaster.
	app2 := NewApp()
	capFinish := &captureOffscreenRasterizer{}
	app2.offscreenRasterFactory = func() corebridge.OffscreenRasterizer { return capFinish }
	app2.windows = append(app2.windows, &Window{app: app2, offscreenRaster: capFinish})
	app2.finishCloseApp(nil)
	if capFinish.closeCnt != 1 || app2.offscreenRasterFactory != nil {
		t.Fatalf("finishCloseApp did not release screenshot resources: closeCnt=%d factory=%v", capFinish.closeCnt, app2.offscreenRasterFactory)
	}
}

func TestWindowScreenshotHostPrivateAndPaintRollback(t *testing.T) {
	// 1. HostPrivate stripping on Screenshot(false) and full redaction on Screenshot(true),
	// without mutating presentedScene.
	app := NewApp()
	defer app.closeApp()
	var capRas *captureOffscreenRasterizer
	corebridge.AppBridge(app).(corebridge.OffscreenScreenshotConfig).SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		capRas = &captureOffscreenRasterizer{}
		return capRas
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Div().Style(NewStyle().Width(120).Height(80).Background(RGB(0xffffff)).Build()).Child(
			Text("secret-token").Private().Style(NewStyle().TextColor(RGB(0xff0000)).Build()),
		),
		Width:  120,
		Height: 80,
		Scale:  1,
	})
	defer hc.Close()

	// Inject a HostPrivate image into the presented scene (simulating M1.8a native host snapshot).
	presented := hc.win.pipeline.render.presentedScene()
	presented.AddImage(scene.Image{
		Bounds:      scene.Rect{X: 10, Y: 40, W: 30, H: 20},
		Src:         image.NewRGBA(image.Rect(0, 0, 4, 4)),
		Key:         77,
		Version:     1,
		Opacity:     1,
		HostPrivate: true,
	})
	if !presented.HasHostPrivate() {
		t.Fatal("expected presented scene to retain HostPrivate")
	}

	if _, err := hc.Screenshot(false); err != nil {
		t.Fatalf("Screenshot(false): %v", err)
	}
	if capRas.lastScene.HasHostPrivate() || len(capRas.lastScene.Images) != 0 {
		t.Fatalf("Screenshot(false) leaked HostPrivate image: host=%v imgs=%d", capRas.lastScene.HasHostPrivate(), len(capRas.lastScene.Images))
	}
	if len(capRas.lastScene.Glyphs) == 0 {
		t.Fatal("Screenshot(false) must keep regular Private text glyphs for local developer screenshot")
	}

	if _, err := hc.Screenshot(true); err != nil {
		t.Fatalf("Screenshot(true): %v", err)
	}
	if capRas.lastScene.HasHostPrivate() || len(capRas.lastScene.Images) != 0 || len(capRas.lastScene.Glyphs) != 0 {
		t.Fatalf("Screenshot(true) leaked private content: host=%v imgs=%d glyphs=%d",
			capRas.lastScene.HasHostPrivate(), len(capRas.lastScene.Images), len(capRas.lastScene.Glyphs))
	}
	// Original presentedScene must stay untouched.
	if !presented.HasHostPrivate() || len(presented.Images) != 1 || len(presented.Glyphs) == 0 {
		t.Fatal("Screenshot mutated presentedScene in place")
	}

	// 2. ErrorBoundary rollback after panic inside Private Canvas callback restores PrivateDepth() == 0.
	hcPanic := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			ErrorBoundary(
				func(*Cx) Element {
					return Canvas(func(p *Painter) {
						panic("canvas-private-boom")
					}).Private().Style(NewStyle().Width(80).Height(40).Build())
				},
				func(error, func()) Element {
					return Div().Style(NewStyle().Width(80).Height(20).Background(RGB(0x00aa00)).Build())
				},
			),
			Div().Style(NewStyle().Width(80).Height(20).Background(RGB(0x0000ff)).Build()),
		).Style(NewStyle().Width(100).Height(80).Build()),
		Width:                100,
		Height:               80,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcPanic.Close()
	scPanic := hcPanic.win.pipeline.render.presentedScene()
	if scPanic.PrivateDepth() != 0 {
		t.Fatalf("ErrorBoundary panic leaked PrivateDepth = %d, want 0", scPanic.PrivateDepth())
	}
	if scPanic.HasRedaction() {
		t.Fatal("rolled-back Private panic must not leave redaction state on public fallback and sibling")
	}
	if len(scPanic.Quads) < 2 {
		t.Fatalf("expected fallback and sibling public quads intact, got %d", len(scPanic.Quads))
	}
}

func TestPaintNodePrivateAccurateFootprints(t *testing.T) {
	// 1. shadowMaskExtentRect: scale=0.5 minimum sigma vs negative-spread collapsed shadow.
	if _, ok := shadowMaskExtentRect(Rect{X: 10, Y: 10, Width: 20, Height: 20}, BoxShadow{Spread: -15, Blur: 4}, 1); ok {
		t.Fatal("negative-spread collapsed shadow must return ok=false")
	}
	shRect, ok := shadowMaskExtentRect(Rect{X: 10, Y: 10, Width: 20, Height: 20}, BoxShadow{Blur: 0, Spread: 0}, 0.5)
	if !ok || shRect.Width <= 20 || shRect.Height <= 20 {
		t.Fatalf("scale=0.5 zero-blur shadowMaskExtentRect = (%+v, %v), want expanded by 3*(0.2/0.5)=1.2", shRect, ok)
	}
	// unionGlyphInkBounds nil fonts guard.
	inRect := Rect{X: 1, Y: 2, Width: 3, Height: 4}
	if got, hit := unionGlyphInkBounds(nil, []text.Glyph{{ID: 1}}, 0, 0, 1, inRect); hit || got != inRect {
		t.Fatalf("nil fonts unionGlyphInkBounds = (%+v, %v), want unchanged false", got, hit)
	}
	// textUnderlineSpan with non-positive / NaN fontSize falls back to defaultFontSize.
	uy0, ut0 := textUnderlineSpan(20, 0)
	uyNaN, utNaN := textUnderlineSpan(20, float32(math.NaN()))
	uyDef, utDef := textUnderlineSpan(20, defaultFontSize)
	if uy0 != uyDef || ut0 != utDef || uyNaN != uyDef || utNaN != utDef {
		t.Fatalf("textUnderlineSpan normalization mismatch: zero=(%v,%v) nan=(%v,%v) def=(%v,%v)",
			uy0, ut0, uyNaN, utNaN, uyDef, utDef)
	}
	// emitPrivateRichRedact skips empty clip intersection cleanly.
	var emptyClipScene scene.Scene
	emptyClipScene.Reset(50, 50, scene.Color{A: 1})
	emitPrivateRichRedact(&emptyClipScene, Rect{X: 100, Y: 100, Width: 20, Height: 10})
	if emptyClipScene.HasRedaction() {
		t.Fatal("emitPrivateRichRedact must skip empty clip intersection")
	}

	// 2. Transparent large Private container must NOT emit a full-container box mask;
	// private box with rounded radii, shadow, focus ring, Canvas, Text (incl. underline + spaces),
	// EditableText, and nested Rich inside Private ancestor all emit accurate first-class masks.
	edState := NewTextFieldState("secret-input")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().Width(320).Height(290).Background(RGB(0xffffff)).Build()).Child(
			Column(
				// Transparent large Private container holding small private text only.
				Div().Private().Style(NewStyle().Width(300).Height(40).Build()).Child(
					Text("pin").Style(NewStyle().TextColor(RGB(0xff0000)).Underline(UnderlineSolid).Build()),
				),
				// Space-only Private text exercises !hitGlyphBounds fallback branch.
				Text("   ").Private().Style(NewStyle().Width(60).Height(20).TextColor(RGB(0x111111)).Build()),
				// Private rounded box with shadow, nonuniform border, and focusable ring.
				Div().Private().Focusable(true).ID("priv-focus-box").Style(NewStyle().
					Width(80).Height(30).
					Background(RGB(0x223344)).
					BorderTopWidth(1).BorderRightWidth(2).BorderBottomWidth(1).BorderLeftWidth(2).BorderColor(RGB(0x556677)).
					Radius(8).
					Shadow(BoxShadow{Blur: 6, Spread: 2, Color: RGBA(0x000000, 0.5)}).
					Build()),
				// Private box with uniform border.
				Div().Private().Style(NewStyle().Width(40).Height(16).Border(2, RGB(0x445566)).Build()),
				// Private Canvas with actual paint work.
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 40, 20, RGB(0xff00ff))
				}).Private().Style(NewStyle().Width(40).Height(20).Build()),
				// Private EditableText.
				EditableText(EditableTextSpec{State: edState}).Private().Style(NewStyle().Width(120).Height(28).Build()),
				// Explicit Private Rich and ancestor-inherited Private Rich.
				Div().Private().Style(NewStyle().Width(180).Height(28).Build()).Child(
					Rich(Span("bold-rich").Bold().Italic().Underline(UnderlineSolid).Strikethrough().TextColor(RGB(0x0088ff))).
						Private().Style(NewStyle().Width(160).Build()),
				),
				// Scrollable container hosting private child verifies privacy propagation through scroll path.
				ScrollView(ScrollViewSpec{
					Child: Text("scrolled-priv").Private().Style(NewStyle().TextColor(RGB(0xcc0000)).Build()),
				}).Style(NewStyle().Width(120).Height(22).Build()),
			).Style(NewStyle().Width(300).Height(280).Gap(4).Build()),
		),
		Width:                320,
		Height:               290,
		Scale:                0.5,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	// Tab to focus the private box so its rounded focus ring + mask are emitted.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	hc.Frame()

	sc := hc.win.pipeline.render.presentedScene()
	if sc.PrivateDepth() != 0 || !sc.HasRedaction() {
		t.Fatalf("unexpected scene privacy state: depth=%d has=%v", sc.PrivateDepth(), sc.HasRedaction())
	}
	red := sc.Redacted()
	if len(red.Glyphs) != 0 || len(red.Shadows) != 0 || len(red.Masks) != 0 || len(red.GradMasks) != 0 {
		t.Fatalf("Redacted leaked private primitives: glyphs=%d shadows=%d masks=%d gradMasks=%d",
			len(red.Glyphs), len(red.Shadows), len(red.Masks), len(red.GradMasks))
	}

	// Verify transparent 300x40 container (150x20 physical at scale=0.5) did NOT emit a 150px-wide black mask,
	// while rounded box mask (radii=4 at scale=0.5) and expanded focus-ring mask exist.
	sawRoundedBoxMask := false
	sawExpandedRingMask := false
	for _, q := range red.Quads {
		if q.Fill != (scene.Color{A: 1}) {
			continue
		}
		if q.Bounds.W >= 145 && q.Bounds.H >= 18 && q.Bounds.Y < 25 {
			t.Fatalf("transparent Private container falsely emitted full-container black mask: %+v", q)
		}
		if q.Radii == scene.UniformRadii(4) {
			sawRoundedBoxMask = true
		}
		if q.Radii == scene.UniformRadii((8+focusRingWidth)*0.5) {
			sawExpandedRingMask = true
		}
	}
	if !sawRoundedBoxMask || !sawExpandedRingMask {
		t.Fatalf("expected rounded box mask (%v) and expanded focus ring mask (%v)", sawRoundedBoxMask, sawExpandedRingMask)
	}

	// 3. P1-3: private fault modal shell Close button keeps flagPrivate while exempting itself
	// from privacy redaction (paintFaultEscapeCloseChromeTx passes exemptPrivacy=true).
	crashFault := NewState(false)
	plainBox := NewStyle().Width(80).Height(30).Background(RGB(0xdd2222)).Build()
	hcFault := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div().Private().Child(
			Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(cx *Cx) Element {
							if crashFault.Get(cx) {
								panic("trigger-private-fault-modal")
							}
							return Div().Style(plainBox)
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(100).Height(40).Background(RGB(0xeeeeee)).Build())
						},
					)
				},
			}),
		),
		Width:                240,
		Height:               160,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcFault.Close()
	crashFault.Set(true)
	hcFault.Frame()
	if !hcFault.ModalActive() {
		t.Fatal("expected private fault modal active")
	}
	_, closeBtn := activeFaultEscapeCloseNode(hcFault.win.pipeline.tree)
	if closeBtn == nil || closeBtn.flags&flagPrivate == 0 || closeBtn.flags&flagRedacted != 0 {
		t.Fatalf("closeBtn flags = 0x%x, want flagPrivate preserved and flagRedacted clear", closeBtn.flags)
	}
	scFault := hcFault.win.pipeline.render.presentedScene()
	if scFault.PrivateDepth() != 0 {
		t.Fatalf("fault modal leaked PrivateDepth = %d, want 0", scFault.PrivateDepth())
	}
	redFault := scFault.Redacted()
	if len(redFault.Glyphs) == 0 {
		t.Fatal("private fault modal shell Close button text glyphs were wrongly redacted")
	}
}

func TestScenesEqualPrivacyMismatch(t *testing.T) {
	makeBase := func() *scene.Scene {
		var s scene.Scene
		s.Reset(64, 64, scene.Color{A: 1})
		s.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 10, H: 10}, Fill: scene.Color{R: 1, A: 1}})
		return &s
	}

	// Identical scenes pass.
	a, b := makeBase(), makeBase()
	if err := scenesEqual(a, b); err != nil {
		t.Fatalf("identical scenes failed: %v", err)
	}

	// Non-zero PrivateDepth rejected.
	aOpen := makeBase()
	aOpen.BeginPrivate()
	if err := scenesEqual(aOpen, makeBase()); err == nil {
		t.Fatal("expected mismatch for non-zero PrivateDepth")
	}

	// HasHostPrivate mismatch rejected.
	aHost := makeBase()
	aHost.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 8, H: 8}, Src: image.NewRGBA(image.Rect(0, 0, 2, 2)), Opacity: 1, HostPrivate: true})
	bPubImg := makeBase()
	bPubImg.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 8, H: 8}, Src: image.NewRGBA(image.Rect(0, 0, 2, 2)), Opacity: 1, HostPrivate: false})
	if err := scenesEqual(aHost, bPubImg); err == nil {
		t.Fatal("expected mismatch for HasHostPrivate")
	}

	// Same Cmds shape with different per-command privacy tag rejected.
	aPriv := makeBase()
	aPriv.BeginPrivate()
	aPriv.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 5, Y: 10, Color: scene.Color{A: 1}})
	aPriv.EndPrivate()
	bPub := makeBase()
	bPub.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: 5, Y: 10, Color: scene.Color{A: 1}})
	if err := scenesEqual(aPriv, bPub); err == nil {
		t.Fatal("expected mismatch for CmdPrivacyEqual difference")
	}
	// Same Cmds shape with HasRedaction equal (both have private cmds) but different tag positions.
	aMask := makeBase()
	aMask.AddPrivateMask(scene.Rect{X: 10, Y: 10, W: 10, H: 10})
	bPrivQuad := makeBase()
	bPrivQuad.BeginPrivate()
	bPrivQuad.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 10, H: 10}, Fill: scene.Color{}})
	bPrivQuad.EndPrivate()
	if err := scenesEqual(aMask, bPrivQuad); err == nil {
		t.Fatal("expected mismatch for cmdPrivateMask vs cmdPrivateContent with equal HasRedaction")
	}
}

type panicOnCloseRasterizer struct {
	closeCalled int
}

func (*panicOnCloseRasterizer) RenderImage(any, any) (*image.RGBA, error) {
	return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
}

func (*panicOnCloseRasterizer) ReleaseImages([]uint64) {}

func (p *panicOnCloseRasterizer) Close() {
	p.closeCalled++
	panic("close-screenshot-boom")
}

func TestPrivateElevationShadowMaskAndCloseScreenshotPanicMerge(t *testing.T) {
	// 1. Elevation-derived shadow on a Private node emits both scene.Shadows and a
	// private shadow mask covering shadowMaskExtentRect, and Redacted removes the shadow.
	app := NewApp()
	dark := DarkTheme()
	app.SetTheme(dark)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Div().Style(NewStyle().Width(200).Height(160).Build()).Child(
			Div().Private().ID("priv-elev").Style(NewStyle().
				Absolute().Left(40).Top(30).Width(80).Height(50).
				Elevation(ElevationModal).
				Build()),
		),
		Width:                200,
		Height:               160,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	sc := hc.win.pipeline.render.presentedScene()
	if len(sc.Shadows) != 1 {
		t.Fatalf("Private ElevationModal scene shadows = %d, want 1", len(sc.Shadows))
	}
	wantShadowMask, ok := shadowMaskExtentRect(Rect{X: 40, Y: 30, Width: 80, Height: 50}, elevationDarkShadow(ElevationModal), 1)
	if !ok {
		t.Fatal("expected valid ElevationModal shadow mask extent")
	}
	red := sc.Redacted()
	if len(red.Shadows) != 0 {
		t.Fatalf("Redacted Private ElevationModal leaked %d shadows", len(red.Shadows))
	}
	sawShadowMask := false
	for _, q := range red.Quads {
		if q.Fill == (scene.Color{A: 1}) && q.Bounds.W >= wantShadowMask.Width && q.Bounds.H >= wantShadowMask.Height {
			sawShadowMask = true
		}
	}
	if !sawShadowMask {
		t.Fatalf("Redacted Private ElevationModal missing shadow privacy mask covering %+v; quads=%+v", wantShadowMask, red.Quads)
	}

	// Switching to HighContrast drops Elevation shadow cleanly under VerifyIncremental.
	hcTheme := LightTheme()
	hcTheme.HighContrast = true
	app.SetTheme(hcTheme)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("HighContrast VerifyIncremental failed: %v", err)
	}
	if len(hc.win.pipeline.render.presentedScene().Shadows) != 0 {
		t.Fatal("HighContrast Private ElevationModal must emit 0 shadows")
	}

	// 2. headlessCore.Close routes win.closeScreenshot() through callRecover+mergePanic.
	panicRas := &panicOnCloseRasterizer{}
	hc.win.offscreenRaster = panicRas
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		hc.Close()
	}()
	if panicRas.closeCalled != 1 {
		t.Fatalf("closeScreenshot call count = %d, want 1", panicRas.closeCalled)
	}
	if recovered != "close-screenshot-boom" {
		t.Fatalf("Close recovered panic = %v, want close-screenshot-boom", recovered)
	}
	if !hc.closed || !hc.win.closed || hc.win.offscreenRaster != nil {
		t.Fatalf("window close did not complete after closeScreenshot panic: closed=%v/%v ras=%v",
			hc.closed, hc.win.closed, hc.win.offscreenRaster)
	}
}

type closeRecordAgentHook struct {
	closingCnt int
}

func (*closeRecordAgentHook) OnWindowAdded(any)    {}
func (*closeRecordAgentHook) OnWindowRemoved(any)  {}
func (*closeRecordAgentHook) OnResolveWaiters(any) {}
func (h *closeRecordAgentHook) OnAppClosing()      { h.closingCnt++ }

func TestBridgeCloseScreenshotPanicMerge(t *testing.T) {
	// 1. SetOffscreenRasterizerFactory: first window Close() panics -> second window's
	// old rasterizer is still closed before rethrowing the panic.
	t.Run("SetOffscreenRasterizerFactory", func(t *testing.T) {
		app := NewApp()
		ras1 := &panicOnCloseRasterizer{}
		ras2 := &captureOffscreenRasterizer{}
		w1 := &Window{app: app, offscreenRaster: ras1}
		w2 := &Window{app: app, offscreenRaster: ras2}
		app.windows = append(app.windows, w1, w2)

		cfg := corebridge.AppBridge(app).(corebridge.OffscreenScreenshotConfig)
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			cfg.SetOffscreenRasterizerFactory(nil)
		}()
		if recovered != "close-screenshot-boom" {
			t.Fatalf("recovered panic = %v, want close-screenshot-boom", recovered)
		}
		if ras1.closeCalled != 1 || w1.offscreenRaster != nil {
			t.Fatalf("w1 rasterizer not closed: closeCalled=%d ras=%v", ras1.closeCalled, w1.offscreenRaster)
		}
		if ras2.closeCnt != 1 || w2.offscreenRaster != nil {
			t.Fatalf("w2 rasterizer leaked after w1 panic: closeCnt=%d ras=%v", ras2.closeCnt, w2.offscreenRaster)
		}
	})

	// 2. App.closeApp: w1.closeSelf throws firstPanic + w2(closeSelf==nil) closeScreenshot panics
	// -> timers close, lifeState reaches appClosed, closedCh closes, OnAppClosing runs, firstPanic preserved.
	t.Run("CloseApp", func(t *testing.T) {
		app := NewApp()
		hook := &closeRecordAgentHook{}
		if _, err := corebridge.AppBridge(app).AttachAgentHook(hook); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}
		ras2 := &panicOnCloseRasterizer{}
		w1 := &Window{
			app:       app,
			closeSelf: func() { panic("w1-first-panic") },
		}
		w2 := &Window{
			app:             app,
			offscreenRaster: ras2,
		}
		app.windows = append(app.windows, w1, w2)

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			app.closeApp()
		}()
		if recovered != "w1-first-panic" {
			t.Fatalf("closeApp recovered = %v, want preserved w1-first-panic", recovered)
		}
		if ras2.closeCalled != 1 || w2.offscreenRaster != nil {
			t.Fatalf("w2 closeScreenshot did not run: closeCalled=%d ras=%v", ras2.closeCalled, w2.offscreenRaster)
		}
		if !w2.timers.closed {
			t.Fatal("w2 timers were not closed after closeScreenshot panic")
		}
		if app.lifeState != appClosed {
			t.Fatalf("app.lifeState = %v, want appClosed", app.lifeState)
		}
		select {
		case <-app.closedCh:
		default:
			t.Fatal("app.closedCh was not closed")
		}
		if hook.closingCnt != 1 {
			t.Fatalf("OnAppClosing count = %d, want 1", hook.closingCnt)
		}
	})

	// 3. App.finishCloseApp(firstPanic): non-nil firstPanic + w1 closeScreenshot panics
	// -> w2 rasterizer closed, clipboard closed, OnAppClosing runs, firstPanic preserved.
	t.Run("FinishCloseApp", func(t *testing.T) {
		app := NewApp()
		hook := &closeRecordAgentHook{}
		if _, err := corebridge.AppBridge(app).AttachAgentHook(hook); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}
		app.clipboard.changeSubs = append(app.clipboard.changeSubs, clipChangeSub{id: 1})
		ras1 := &panicOnCloseRasterizer{}
		ras2 := &captureOffscreenRasterizer{}
		w1 := &Window{app: app, offscreenRaster: ras1}
		w2 := &Window{app: app, offscreenRaster: ras2}
		app.windows = append(app.windows, w1, w2)

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			app.finishCloseApp("seed-first-panic")
		}()
		if recovered != "seed-first-panic" {
			t.Fatalf("finishCloseApp recovered = %v, want preserved seed-first-panic", recovered)
		}
		if ras1.closeCalled != 1 || w1.offscreenRaster != nil {
			t.Fatalf("w1 closeScreenshot did not run: closeCalled=%d ras=%v", ras1.closeCalled, w1.offscreenRaster)
		}
		if ras2.closeCnt != 1 || w2.offscreenRaster != nil {
			t.Fatalf("w2 closeScreenshot skipped after w1 panic: closeCnt=%d ras=%v", ras2.closeCnt, w2.offscreenRaster)
		}
		if len(app.clipboard.changeSubs) != 0 {
			t.Fatalf("app.clipboard.closeAll did not run: changeSubs=%d", len(app.clipboard.changeSubs))
		}
		if hook.closingCnt != 1 {
			t.Fatalf("OnAppClosing count = %d, want 1", hook.closingCnt)
		}
	})
}
