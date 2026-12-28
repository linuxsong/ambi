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
			env:      newWindowEnvValues(app, WindowInsets{}, 2),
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

	t.Run("resize_early_return_when_effect_closes_window", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)

		builds := 0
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
		buildsBefore := builds

		// Resize commits scale=2, Effect closes window, Resize must return early without panicking or running Frame.
		hc.Resize(300, 200, 2)
		if !closedInEffect || !hc.isClosed() {
			t.Fatalf("expected Effect to close window during Resize: closedInEffect=%v closed=%v", closedInEffect, hc.isClosed())
		}
		if builds != buildsBefore {
			t.Fatalf("Resize ran Frame after Effect closed window: builds %d -> %d", buildsBefore, builds)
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
