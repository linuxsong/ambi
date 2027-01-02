package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type scaleTestComp struct {
	build func(*Cx) Element
}

func (c *scaleTestComp) Build(cx *Cx) Element {
	if c.build != nil {
		return c.build(cx)
	}
	return Div()
}

func TestWindowScaleSourceResizeCloseAndOracleVerifyScale(t *testing.T) {
	t.Run("initial_scale_before_first_frame_and_resize_presync_with_oracle", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)

		// Pre-first-frame check: newWindowEnvValues seeds scale=2 so Window.Scale(),
		// ScaleSource().Peek(), and offline Cx.WindowScale() all read 2.0 before any Frame runs.
		preWin := &Window{
			app:      app,
			pipeline: &framePipeline{viewScale: 2},
			env:      newWindowEnvValues(app, WindowInsets{}, 2, false),
		}
		if preWin.Scale() != 2 || preWin.ScaleSource().Peek() != 2 {
			t.Fatalf("pre-frame scale=%v peek=%v, want 2/2", preWin.Scale(), preWin.ScaleSource().Peek())
		}
		if got := (&Cx{app: app, win: preWin, offline: &offlineNodeCtx{}}).WindowScale(); got != 2 {
			t.Fatalf("pre-frame offline Cx.WindowScale() = %v, want 2", got)
		}
		if preWin.envScaleHasSubscribers() {
			t.Fatal("pre-frame Peek/offline read must not subscribe")
		}

		var observed []float32
		var effectScales []float32
		firstBuildChecked := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  300,
			Height: 200,
			Scale:  2,
			Root: Mount(func(ic *InitContext) *scaleTestComp {
				Effect(ic, func(cx *Cx) func() {
					effectScales = append(effectScales, cx.win.ScaleSource().Get(cx))
					return nil
				})
				return &scaleTestComp{
					build: func(cx *Cx) Element {
						if !firstBuildChecked && !cx.app.isVerifyReadOnly() {
							firstBuildChecked = true
							// During first build: Window.Scale() and offline Cx.WindowScale()
							// already report 2.0 with zero subscribers (Peek is forbidden in Build).
							if got := cx.win.Scale(); got != 2 {
								t.Errorf("first-build Window.Scale() = %v, want 2", got)
							}
							offCx := &Cx{app: app, win: cx.win, offline: &offlineNodeCtx{}}
							if got := offCx.WindowScale(); got != 2 {
								t.Errorf("first-build offline Cx.WindowScale() = %v, want 2", got)
							}
							if cx.win.envScaleHasSubscribers() {
								t.Error("offline read must not register ScaleSource subscribers")
							}
						}
						sc := cx.WindowScale()
						if !cx.app.isVerifyReadOnly() {
							observed = append(observed, sc)
						}
						return Text("scale").ID("scale-txt")
					},
				}
			}),
		})
		t.Cleanup(hc.Close)

		if !firstBuildChecked {
			t.Fatal("first build check did not execute")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial VerifyIncremental: %v", err)
		}
		if len(observed) != 1 || observed[0] != 2 {
			t.Fatalf("initial observed scales = %v, want [2]", observed)
		}
		if len(effectScales) != 1 || effectScales[0] != 2 {
			t.Fatalf("initial effect scales = %v, want [2]", effectScales)
		}
		if !hc.win.envScaleHasSubscribers() {
			t.Fatal("expected live Cx.WindowScale() to subscribe to env.scale")
		}

		// Resize pre-syncs commitWindowScale BEFORE hc.Frame(), triggering subscribed Effect and re-render.
		hc.Resize(400, 300, 3)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-Resize VerifyIncremental: %v", err)
		}
		if hc.win.Scale() != 3 || hc.win.ScaleSource().Peek() != 3 {
			t.Fatalf("after Resize scale=%v peek=%v, want 3/3", hc.win.Scale(), hc.win.ScaleSource().Peek())
		}
		if len(effectScales) != 2 || effectScales[1] != 3 {
			t.Fatalf("effectScales after Resize = %v, want [2 3]", effectScales)
		}
		if len(observed) != 2 || observed[1] != 3 {
			t.Fatalf("observed component scales after Resize = %v, want [2 3]", observed)
		}
	})

	t.Run("resize_early_return_when_effect_closes_window_sync_posthook", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.postHook = app.drainPost

		builds := 0
		closedInEffect := false
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Mount(func(*InitContext) *scaleTestComp {
				return &scaleTestComp{
					build: func(cx *Cx) Element {
						_ = cx.WindowScale()
						if !cx.app.isVerifyReadOnly() {
							builds++
						}
						return Div()
					},
				}
			}),
		})
		defer hc.Close()
		scaleSrc := hc.win.ScaleSource()
		unboundSlot := &componentSlot{}
		effH := Effect(newCx(app).withScope(unboundSlot), func(cx *Cx) func() {
			if scaleSrc.Get(cx) == 2 && !closedInEffect {
				closedInEffect = true
				hc.Close()
			}
			return nil
		})
		unboundSlot.commitMount(newCx(app))
		defer effH.Dispose()
		buildsBefore := builds

		hc.Resize(300, 200, 2)
		if !closedInEffect || !hc.isClosed() {
			t.Fatalf("expected unbound Effect to close window during Resize: closedInEffect=%v closed=%v", closedInEffect, hc.isClosed())
		}
		if builds != buildsBefore {
			t.Fatalf("Resize ran Frame after unbound Effect closed window: builds %d -> %d", buildsBefore, builds)
		}
	})

	t.Run("resize_early_return_when_effect_closes_window_no_posthook", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)

		builds := 0
		closedInEffect := false
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Mount(func(*InitContext) *scaleTestComp {
				return &scaleTestComp{
					build: func(cx *Cx) Element {
						_ = cx.WindowScale()
						if !cx.app.isVerifyReadOnly() {
							builds++
						}
						return Div()
					},
				}
			}),
		})
		defer hc.Close()
		scaleSrc := hc.win.ScaleSource()
		unboundSlot := &componentSlot{}
		effH := Effect(newCx(app).withScope(unboundSlot), func(cx *Cx) func() {
			if scaleSrc.Get(cx) == 2 && !closedInEffect {
				closedInEffect = true
				hc.Close()
			}
			return nil
		})
		unboundSlot.commitMount(newCx(app))
		defer effH.Dispose()
		buildsBefore := builds

		hc.Resize(300, 200, 2)
		if !closedInEffect || !hc.isClosed() {
			t.Fatalf("expected unbound Effect to close window before Frame: closedInEffect=%v closed=%v", closedInEffect, hc.isClosed())
		}
		if builds != buildsBefore {
			t.Fatalf("Resize ran Frame after unbound Effect closed window: builds %d -> %d", buildsBefore, builds)
		}
	})

	t.Run("resize_mounted_effect_closes_window_after_commit", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)

		builds := 0
		seenScale := float32(0)
		closedInEffect := false
		var hc *headlessCore
		hc = newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Mount(func(ic *InitContext) *scaleTestComp {
				Effect(ic, func(cx *Cx) func() {
					sc := cx.win.ScaleSource().Get(cx)
					if sc == 2 && !closedInEffect {
						closedInEffect = true
						hc.Close()
					}
					return nil
				})
				return &scaleTestComp{
					build: func(cx *Cx) Element {
						sc := cx.WindowScale()
						if !cx.app.isVerifyReadOnly() {
							seenScale = sc
							builds++
						}
						return Div()
					},
				}
			}),
		})
		defer hc.Close()
		buildsBefore := builds

		// Mounted Effect waits for the commit barrier so Build observes scale=2 first, then Effect closes window safely.
		hc.Resize(300, 200, 2)
		if !closedInEffect || !hc.isClosed() {
			t.Fatalf("expected mounted Effect to close window after Resize commit: closedInEffect=%v closed=%v", closedInEffect, hc.isClosed())
		}
		if seenScale != 2 || builds != buildsBefore+1 {
			t.Fatalf("expected Build to commit scale=2 before mounted Effect closes window: seenScale=%v builds=%d->%d", seenScale, buildsBefore, builds)
		}
	})

	t.Run("bare_window_nil_closed_and_cross_window_close_notification", func(t *testing.T) {
		// Nil window ScaleSource & commitWindowScale.
		var nilWin *Window
		nilSrc := nilWin.ScaleSource()
		if nilSrc.Peek() != 1 || nilSrc.Get(nil) != 1 {
			t.Fatalf("nil Window ScaleSource = %v/%v, want 1/1", nilSrc.Peek(), nilSrc.Get(nil))
		}
		nilWin.commitWindowScale(2)

		// Bare w.app == nil commitWindowScale + same-value no-op.
		bare := &Window{}
		bare.commitWindowScale(2.5)
		if got := bare.ScaleSource().Peek(); got != 2.5 {
			t.Fatalf("bare Window ScaleSource().Peek() = %v, want 2.5", got)
		}
		bare.commitWindowScale(2.5) // no-op

		// Cross-window subscriber to wA.ScaleSource() receives 1.0 when wA closes while app stays open.
		app := NewApp()
		t.Cleanup(app.closeApp)
		hcA := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  2,
			Root:   Div(),
		})
		defer hcA.Close()

		var seenB []float32
		hcB := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				v := hcA.win.ScaleSource().Get(cx)
				if !cx.app.isVerifyReadOnly() {
					seenB = append(seenB, v)
				}
				return Div()
			}),
		})
		t.Cleanup(hcB.Close)
		if len(seenB) != 1 || seenB[0] != 2 {
			t.Fatalf("initial cross-window seenB = %v, want [2]", seenB)
		}

		hcA.Close()
		if hcA.win.ScaleSource().Peek() != 1 || hcA.win.ScaleSource().Get(nil) != 1 {
			t.Fatalf("closed window ScaleSource = %v/%v, want 1/1",
				hcA.win.ScaleSource().Peek(), hcA.win.ScaleSource().Get(nil))
		}
		hcA.win.commitWindowScale(3) // closed no-op
		hcB.Frame()
		if len(seenB) != 2 || seenB[1] != 1 {
			t.Fatalf("cross-window subscriber did not observe 1.0 on wA close: seenB=%v", seenB)
		}
	})

	t.Run("cx_window_scale_five_step_order_and_cold_verify_readonly", func(t *testing.T) {
		// Nil Cx -> 1.
		if got := (*Cx)(nil).WindowScale(); got != 1 {
			t.Fatalf("nil Cx.WindowScale() = %v, want 1", got)
		}

		app := NewApp()
		t.Cleanup(app.closeApp)

		// Step 1: Closed window ALWAYS returns 1 even if verifyArena has verifyScale=3.
		verifyTree := newTreeStore(app)
		verifyTree.arena.isVerifyArena = true
		verifyTree.verifyScale = 3
		closedWin := &Window{app: app, closed: true}
		closedVerifyCx := &Cx{app: app, win: closedWin, tree: verifyTree}
		if got := closedVerifyCx.WindowScale(); got != 1 {
			t.Fatalf("step 1 closed+verify Cx.WindowScale() = %v, want 1", got)
		}

		// Step 2: Live window in Oracle verifyArena returns verifyScale (3), ignoring live win scale (2).
		livePipe := &framePipeline{viewScale: 2}
		coldLiveWin := &Window{app: app, pipeline: livePipe}
		oracleCx := &Cx{app: app, win: coldLiveWin, tree: verifyTree}
		if got := oracleCx.WindowScale(); got != 3 {
			t.Fatalf("step 2 verifyArena Cx.WindowScale() = %v, want 3", got)
		}
		if coldLiveWin.env != nil {
			t.Fatal("step 2 verifyArena must not allocate win.env")
		}

		// Step 3: Windowless Cx -> 1.
		winlessCx := &Cx{app: app}
		if got := winlessCx.WindowScale(); got != 1 {
			t.Fatalf("step 3 windowless Cx.WindowScale() = %v, want 1", got)
		}

		// Step 4a: Offline Cx on cold live window reads real live scale with 0 env alloc / 0 subs.
		offColdCx := &Cx{app: app, win: coldLiveWin, offline: &offlineNodeCtx{}}
		if got := offColdCx.WindowScale(); got != 2 {
			t.Fatalf("step 4a offline cold live Cx.WindowScale() = %v, want 2", got)
		}
		if coldLiveWin.env != nil {
			t.Fatal("step 4a offline read must not allocate win.env")
		}

		// Step 4b: VerifyReadOnly on cold live window (env == nil) reads real live scale with 0 env alloc.
		roCx := &Cx{app: app, win: coldLiveWin}
		app.withPhase(phaseVerifyReadOnly, func() {
			if got := roCx.WindowScale(); got != 2 {
				t.Fatalf("step 4b cold verifyReadOnly Cx.WindowScale() = %v, want 2", got)
			}
		})
		if coldLiveWin.env != nil {
			t.Fatal("step 4b cold verifyReadOnly must not allocate win.env")
		}

		// Step 5: Live Cx on cold live window allocates env seeded with pipeline.viewScale (2) and returns 2.
		liveCx := &Cx{app: app, win: coldLiveWin}
		if got := liveCx.WindowScale(); got != 2 {
			t.Fatalf("step 5 live Cx.WindowScale() = %v, want 2", got)
		}
		if coldLiveWin.env == nil || coldLiveWin.env.scale.value != 2 {
			t.Fatalf("step 5 did not seed win.env.scale=2: env=%+v", coldLiveWin.env)
		}
	})
}

func TestWindowScaleR1SilentCloseVersionBumpResizeDirtyAndEdgeGuards(t *testing.T) {
	t.Run("U_P1_3_clearEnvValuesSilent_bumps_version_for_inactive_Computed_and_ReadTracker", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		hcA := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  2,
			Root:   Div(),
		})
		defer hcA.Close()
		hcA.win.commitWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 12, Bottom: 8},
			Keyboard: EdgeInsets{Bottom: 240},
		})

		scaleSrc := hcA.win.ScaleSource()
		safeSrc := hcA.win.SafeAreaInsetsSource()
		kbSrc := hcA.win.KeyboardInsetsSource()

		// Inactive Computed and ReadTracker readers on scale, safeArea, and keyboard.
		scaleComp := NewComputed(func(rc ReadContext) float32 { return scaleSrc.Get(rc) })
		safeComp := NewComputed(func(rc ReadContext) EdgeInsets { return safeSrc.Get(rc) })
		kbComp := NewComputed(func(rc ReadContext) EdgeInsets { return kbSrc.Get(rc) })
		scaleTr := NewReadTracker()
		scaleTr.Track(nil, func(rc ReadContext) { _ = scaleSrc.Get(rc) })
		safeTr := NewReadTracker()
		safeTr.Track(nil, func(rc ReadContext) { _ = safeSrc.Get(rc) })
		kbTr := NewReadTracker()
		kbTr.Track(nil, func(rc ReadContext) { _ = kbSrc.Get(rc) })

		if scaleComp.Peek() != 2 || safeComp.Peek().Top != 12 || kbComp.Peek().Bottom != 240 {
			t.Fatalf("pre-close Peek mismatch: scale=%v safe=%+v kb=%+v", scaleComp.Peek(), safeComp.Peek(), kbComp.Peek())
		}
		vScale0, vSafe0, vKB0 := scaleTr.Version(nil), safeTr.Version(nil), kbTr.Version(nil)

		// Live cross-window reader on hcB observing scaleComp via Get(cx).
		var seenB []float32
		hcB := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 120,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				v := scaleSrc.Get(cx)
				if !cx.app.isVerifyReadOnly() {
					seenB = append(seenB, v)
				}
				return Div()
			}),
		})
		t.Cleanup(hcB.Close)
		if len(seenB) != 1 || seenB[0] != 2 {
			t.Fatalf("hcB initial scale = %v, want [2]", seenB)
		}

		hcA.Close()
		if scaleComp.Peek() != 1 || safeComp.Peek() != (EdgeInsets{}) || kbComp.Peek() != (EdgeInsets{}) {
			t.Fatalf("post-close inactive Computed.Peek() stayed stale: scale=%v safe=%+v kb=%+v",
				scaleComp.Peek(), safeComp.Peek(), kbComp.Peek())
		}
		if scaleTr.Version(nil) <= vScale0 || safeTr.Version(nil) <= vSafe0 || kbTr.Version(nil) <= vKB0 {
			t.Fatalf("post-close inactive ReadTracker versions did not bump: scale %d->%d safe %d->%d kb %d->%d",
				vScale0, scaleTr.Version(nil), vSafe0, safeTr.Version(nil), vKB0, kbTr.Version(nil))
		}
		hcB.Frame()
		if len(seenB) != 2 || seenB[1] != 1 {
			t.Fatalf("hcB did not observe 1.0 after hcA close: %v", seenB)
		}
	})

	t.Run("U_P2_2_resize_marks_dirty_before_commitWindowScale_effect_panic", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.postHook = app.drainPost
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 150,
			Scale:  1,
			Root:   Text("Resize scale").ID("rsz-txt"),
		})
		t.Cleanup(hc.Close)
		panicOnce := true
		eff := Effect(&Cx{app: app, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if hc.win.ScaleSource().Get(cx) == 2 && panicOnce {
				panicOnce = false
				panic("resize-scale-effect-boom")
			}
			return nil
		})
		defer eff.Dispose()
		app.drainPost()

		pv := expectPanic(t, "Resize ScaleSource Effect panic", func() {
			hc.Resize(300, 220, 2)
		})
		if pv != "resize-scale-effect-boom" {
			t.Fatalf("panic = %v, want resize-scale-effect-boom", pv)
		}
		p := hc.win.pipeline
		root := p.tree.rootNode()
		if root.dirty&(dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary) == 0 ||
			!p.tree.sem.dirty || !p.render.visualStale || !hc.win.cursor.dirty {
			t.Fatalf("Resize did not mark dirty before commitWindowScale panic: rootDirty=%v sem=%v visual=%v cursor=%v",
				root.dirty, p.tree.sem.dirty, p.render.visualStale, hc.win.cursor.dirty)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-panic Resize Frame VerifyIncremental: %v", err)
		}
		if p.lastWidth != 300 || p.lastHeight != 220 || p.lastScale != 2 {
			t.Fatalf("post-panic Resize did not commit 300x220@2: got %gx%g@%g", p.lastWidth, p.lastHeight, p.lastScale)
		}

		// Resize early-returns cleanly when a scale Effect closes the window during commitWindowScale.
		appClose := NewApp()
		t.Cleanup(appClose.closeApp)
		appClose.postHook = appClose.drainPost
		hcClose := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appClose,
			Width:  160,
			Height: 100,
			Scale:  1,
			Root:   Div(),
		})
		defer hcClose.Close()
		closeEff := Effect(&Cx{app: appClose, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if hcClose.win.ScaleSource().Get(cx) > 1 {
				hcClose.Close()
			}
			return nil
		})
		defer closeEff.Dispose()
		appClose.drainPost()
		hcClose.Resize(200, 120, 2)
		if !hcClose.isClosed() {
			t.Fatal("expected Resize scale Effect to close window cleanly")
		}
	})

	t.Run("U_P2_4_closed_noop_build_phase_before_closed_and_scale1_cross_window_unsubscribe", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 100,
			Scale:  1,
			Root:   Div(),
		})
		defer hc1.Close()

		// Scale: 1 cross-window subscriber + unsubscribe on hc1 close.
		reads := 0
		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 100,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				if got := hc1.win.ScaleSource().Get(cx); got != 1 {
					t.Errorf("scale1 cross-window Get = %v, want 1", got)
				}
				if !cx.app.isVerifyReadOnly() {
					reads++
				}
				return Div()
			}),
		})
		t.Cleanup(hc2.Close)
		if hc1.win.env.scale.src.subs.len() != 1 {
			t.Fatalf("expected 1 subscriber on hc1 scale, got %d", hc1.win.env.scale.src.subs.len())
		}
		hc1.Close()
		// Closed-window no-ops.
		hc1.Resize(320, 240, 2)
		hc1.win.invalidateTextLayoutForPreferencesDirty()
		// hc1.Close() notified scale subscribers even at Scale=1 so hc2 rebuilds and drops old dep.
		hc2.Frame()
		if hc1.win.env.scale.src.subs.len() != 0 {
			t.Fatalf("scale=1 cross-window subscriber did not unsubscribe after hc1 close: subs=%d", hc1.win.env.scale.src.subs.len())
		}
		if reads != 2 {
			t.Fatalf("expected 2 reads on hc2, got %d", reads)
		}

		// Build-phase panic occurs BEFORE closed check on closed window ScaleSource & closed App writers.
		closedSrc := hc1.win.ScaleSource()
		app.withPhase(phaseBuild, func() {
			pv1 := expectPanic(t, "closed ScaleSource.Peek during phaseBuild", func() {
				_ = closedSrc.Peek()
			})
			if _, ok := pv1.(lifecyclePhaseError); !ok {
				t.Fatalf("ScaleSource.Peek panic = %#v, want lifecyclePhaseError", pv1)
			}
			pv2 := expectPanic(t, "closed ScaleSource.Get(nil) during phaseBuild", func() {
				_ = closedSrc.Get(nil)
			})
			if _, ok := pv2.(lifecyclePhaseError); !ok {
				t.Fatalf("ScaleSource.Get(nil) panic = %#v, want lifecyclePhaseError", pv2)
			}
		})
	})
}
