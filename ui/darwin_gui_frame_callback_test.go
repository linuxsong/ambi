//go:build darwin && !ios && arm64

package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/testexcl"
	"github.com/linuxsong/ambi/internal/text"
	"github.com/linuxsong/ambi/internal/uibridge"
)

const darwinOnNextFrameChildEnv = "AMBI_DARWIN_ON_NEXT_FRAME_GUI_CHILD"

func maybeRunDarwinGUIOnNextFrameChild() {
	if os.Getenv(darwinOnNextFrameChildEnv) != "1" {
		return
	}
	if err := runDarwinGUIOnNextFrameChild(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runDarwinGUIOnNextFrameChild() error {
	if uibridge.IdleProbeAvailable() {
		if err := uibridge.IdleProbeSetActive(true); err != nil {
			return fmt.Errorf("IdleProbeSetActive: %w", err)
		}
		defer func() { _ = uibridge.IdleProbeSetActive(false) }()
	}

	plat, err := newPlatform()
	if err != nil {
		return fmt.Errorf("newPlatform: %w", err)
	}
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		return fmt.Errorf("NewFontSystem: %w", err)
	}
	app := newApp(plat, fonts)
	app.gpu = newGPUBackend()
	if app.gpu == nil {
		return ErrNoRenderer
	}
	app.executor = selectRenderExecutor(app, true)

	var (
		errMu   sync.Mutex
		appErrs []error
		win     *Window
		hdl     atomic.Pointer[Handle]
	)
	app.OnError(func(e error) {
		errMu.Lock()
		appErrs = append(appErrs, e)
		errMu.Unlock()
	})

	var (
		canvasVal      Value[float32]
		canvasPaints   atomic.Int64
		lastDrawnWidth atomic.Uint32
	)
	canvasVal.Set(24)

	view := newView(func(cx *Cx) Element {
		hdl.Store(cx.Handle())
		return Div().ID("root").Column().Size(240).Background(RGB(0xf0f4f8)).
			Child(Canvas(func(p *Painter) {
				if !p.b.w.verifying() {
					canvasPaints.Add(1)
				}
				w := canvasVal.Get(p)
				if !p.b.w.verifying() {
					lastDrawnWidth.Store(uint32(w))
				}
				p.FillRect(0, 0, w, 16, RGB(0x2563eb))
			}).Width(160).Height(24))
	})

	waitUI := func(what string, timeout time.Duration, cond func() bool) error {
		deadline := time.Now().Add(timeout)
		for {
			res := make(chan bool, 1)
			plat.Post(func() {
				res <- cond()
			})
			select {
			case ok := <-res:
				if ok {
					return nil
				}
			case <-time.After(2 * time.Second):
				return fmt.Errorf("UI post stalled waiting for %s", what)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	waitSettled := func(what string) error {
		if err := waitUI(what+" (first present & visible)", 5*time.Second, func() bool {
			return win != nil && win.rt != nil && win.rt.visualGen >= 1 && !win.rt.visualStale &&
				!win.rt.platHidden && !win.rt.occluded() && !win.rt.needsFrame
		}); err != nil {
			return err
		}
		if !uibridge.IdleProbeAvailable() {
			time.Sleep(80 * time.Millisecond)
			return nil
		}
		snapProbe := func() (uibridge.IdleProbeSnapshot, error) {
			s, err := uibridge.IdleProbeSnapshotNow()
			if err != nil {
				return uibridge.IdleProbeSnapshot{}, fmt.Errorf("%s: IdleProbeSnapshotNow: %w", what, err)
			}
			return s, nil
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			st, err := uibridge.IdleProbeQueryAppState(ctx, app)
			cancel()
			if err != nil {
				return fmt.Errorf("%s: query idle state: %w", what, err)
			}
			if st.Settled && st.VisibleUnoccluded {
				base, err := snapProbe()
				if err != nil {
					return err
				}
				time.Sleep(80 * time.Millisecond)
				next, err := snapProbe()
				if err != nil {
					return err
				}
				if next.CountersEqual(base) {
					return nil
				}
				continue
			}
			time.Sleep(10 * time.Millisecond)
		}
		return fmt.Errorf("timed out settling real macOS window for %s", what)
	}

	phaseErr := make(chan error, 1)
	done := make(chan struct{})

	runErr := plat.Run(func() {
		app.watchSystemPreferences()
		app.watchScrollbarPreference()
		app.watchLocale()
		win = app.OpenWindow(WindowOptions{Title: "ADR-112 OnNextFrame macOS", Width: 320, Height: 240}, view)
		go func() {
			defer close(done)
			defer plat.Post(app.Quit)

			if err := waitSettled("initial presentation"); err != nil {
				phaseErr <- err
				return
			}
			h := hdl.Load()
			if h == nil {
				phaseErr <- fmt.Errorf("view handle not captured")
				return
			}

			// Phase 1: Single non-invalidating OnNextFrame triggers once via real CADisplayLink
			// without producing a visual frame or leaving recurring display-link frames running.
			type uiSnap struct {
				gen, renders, layouts int
				visualGen             uint64
			}
			snapUI := func() uiSnap {
				ch := make(chan uiSnap, 1)
				plat.Post(func() {
					ch <- uiSnap{
						gen:       int(win.rt.presented.gen),
						renders:   win.rt.renders,
						layouts:   win.rt.layouts,
						visualGen: win.rt.visualGen,
					}
				})
				return <-ch
			}
			beforeSingleUI := snapUI()
			paintsBeforeSingle := canvasPaints.Load()
			var beforeSingleProbe uibridge.IdleProbeSnapshot
			if uibridge.IdleProbeAvailable() {
				var err error
				beforeSingleProbe, err = uibridge.IdleProbeSnapshotNow()
				if err != nil {
					phaseErr <- fmt.Errorf("IdleProbeSnapshotNow before single: %w", err)
					return
				}
			}

			singleDone := make(chan time.Time, 1)
			h.OnNextFrame(func(ft time.Time) {
				singleDone <- ft
			})
			var singleTime time.Time
			select {
			case singleTime = <-singleDone:
			case <-time.After(3 * time.Second):
				phaseErr <- fmt.Errorf("single OnNextFrame did not fire on real macOS CADisplayLink")
				return
			}
			if singleTime.IsZero() {
				phaseErr <- fmt.Errorf("single OnNextFrame received zero frameTime")
				return
			}
			if err := waitSettled("after single no-op OnNextFrame"); err != nil {
				phaseErr <- err
				return
			}
			afterSingleUI := snapUI()
			if afterSingleUI != beforeSingleUI || canvasPaints.Load() != paintsBeforeSingle {
				phaseErr <- fmt.Errorf("single no-op OnNextFrame produced visual work: before=%+v after=%+v paints=%d->%d",
					beforeSingleUI, afterSingleUI, paintsBeforeSingle, canvasPaints.Load())
				return
			}
			if uibridge.IdleProbeAvailable() {
				afterSingleProbe, err := uibridge.IdleProbeSnapshotNow()
				if err != nil {
					phaseErr <- fmt.Errorf("IdleProbeSnapshotNow after single: %w", err)
					return
				}
				d := uibridge.DiffIdleProbeSnapshots(beforeSingleProbe, afterSingleProbe)
				if d.PlatformFrameCallbacks != 1 || d.FrameRequests != 1 || d.ProduceFrames != 0 || d.WSIPresents != 0 {
					phaseErr <- fmt.Errorf("single no-op OnNextFrame idle probe delta = %+v, want PlatformFrameCallbacks=1 FrameRequests=1 ProduceFrames=0 WSIPresents=0", d)
					return
				}
			}

			// Phase 2: 10 consecutive ticks via renewal; tick 6 updates Canvas Value to 96
			// in-frame with zero extra Render/Layout, stopping after tick 10.
			beforeChainUI := snapUI()
			paintsBeforeChain := canvasPaints.Load()
			var (
				chainMu      sync.Mutex
				chainTimes   []time.Time
				chainCount   atomic.Int32
				tick7Width   uint32
				tick7Gen     uint64
				tick7Renders int
				tick7Layouts int
			)
			chainDone := make(chan struct{})
			var tick func(time.Time)
			tick = func(ft time.Time) {
				chainMu.Lock()
				chainTimes = append(chainTimes, ft)
				chainMu.Unlock()
				n := chainCount.Add(1)
				if n == 6 {
					canvasVal.Set(96)
				}
				if n == 7 {
					tick7Width = lastDrawnWidth.Load()
					tick7Gen = win.rt.presented.gen
					tick7Renders = win.rt.renders
					tick7Layouts = win.rt.layouts
				}
				if n < 10 {
					h.OnNextFrame(tick)
				} else {
					close(chainDone)
				}
			}
			h.OnNextFrame(tick)
			select {
			case <-chainDone:
			case <-time.After(5 * time.Second):
				phaseErr <- fmt.Errorf("10-tick OnNextFrame chain did not finish (got %d ticks)", chainCount.Load())
				return
			}
			if tick7Width != 96 || tick7Gen != uint64(beforeChainUI.gen)+1 || tick7Renders != beforeChainUI.renders || tick7Layouts != beforeChainUI.layouts {
				phaseErr <- fmt.Errorf("tick 6 update did not apply in same frame by tick 7: width=%v gen=%d (want %d) renders=%d->%d layouts=%d->%d",
					tick7Width, tick7Gen, beforeChainUI.gen+1, beforeChainUI.renders, tick7Renders, beforeChainUI.layouts, tick7Layouts)
				return
			}
			if err := waitUI("tick 6 canvas value presented", 3*time.Second, func() bool {
				return win.rt.visualGen >= beforeChainUI.visualGen+1 && !win.rt.visualStale && lastDrawnWidth.Load() == 96
			}); err != nil {
				phaseErr <- err
				return
			}
			if err := waitSettled("after 10-tick chain"); err != nil {
				phaseErr <- err
				return
			}

			chainMu.Lock()
			timesCopy := append([]time.Time(nil), chainTimes...)
			chainMu.Unlock()
			if len(timesCopy) != 10 {
				phaseErr <- fmt.Errorf("10-tick chain recorded %d times, want 10", len(timesCopy))
				return
			}
			for i := 1; i < len(timesCopy); i++ {
				if timesCopy[i].Before(timesCopy[i-1]) {
					phaseErr <- fmt.Errorf("chain frameTime went backwards at %d: %v < %v", i, timesCopy[i], timesCopy[i-1])
					return
				}
			}
			if !timesCopy[9].After(timesCopy[0]) {
				phaseErr <- fmt.Errorf("10-tick chain frameTime did not advance: t0=%v t9=%v", timesCopy[0], timesCopy[9])
				return
			}
			afterChainUI := snapUI()
			if afterChainUI.renders != beforeChainUI.renders || afterChainUI.layouts != beforeChainUI.layouts {
				phaseErr <- fmt.Errorf("10-tick Canvas Value update triggered Render/Layout: before=%+v after=%+v", beforeChainUI, afterChainUI)
				return
			}
			if gotPaints := canvasPaints.Load(); gotPaints != paintsBeforeChain+1 {
				phaseErr <- fmt.Errorf("10-tick chain canvas paints = %d, want %d (+1 from tick 6)", gotPaints, paintsBeforeChain+1)
				return
			}

			// Phase 3: 400ms quiet window after stopping renewal -> zero callbacks, zero renders, zero frames.
			genIdle := afterChainUI.visualGen
			var idleStart uibridge.IdleProbeSnapshot
			if uibridge.IdleProbeAvailable() {
				var err error
				idleStart, err = uibridge.IdleProbeSnapshotNow()
				if err != nil {
					phaseErr <- fmt.Errorf("IdleProbeSnapshotNow idle start: %w", err)
					return
				}
			}
			time.Sleep(400 * time.Millisecond)
			endUI := snapUI()
			if got := chainCount.Load(); got != 10 {
				phaseErr <- fmt.Errorf("callback count grew during 400ms idle window: %d, want 10", got)
				return
			}
			if endUI.visualGen != genIdle {
				phaseErr <- fmt.Errorf("visualGen grew during 400ms idle window: %d -> %d", genIdle, endUI.visualGen)
				return
			}
			if uibridge.IdleProbeAvailable() {
				idleEnd, err := uibridge.IdleProbeSnapshotNow()
				if err != nil {
					phaseErr <- fmt.Errorf("IdleProbeSnapshotNow idle end: %w", err)
					return
				}
				idleDelta := uibridge.DiffIdleProbeSnapshots(idleStart, idleEnd)
				if idleDelta.PlatformFrameCallbacks != 0 || idleDelta.FrameRequests != 0 ||
					idleDelta.TimerWakeups != 0 || idleDelta.ProduceFrames != 0 || idleDelta.WSIPresents != 0 {
					phaseErr <- fmt.Errorf("macOS window not idle after stopping OnNextFrame (400ms): %+v", idleDelta)
					return
				}
			}

			plat.Post(func() { win.Close() })
			phaseErr <- nil
		}()
	})
	<-done
	app.beginQuit()
	app.shutdown()

	select {
	case err := <-phaseErr:
		if err != nil {
			return err
		}
	default:
	}
	if runErr != nil {
		return fmt.Errorf("plat.Run: %w", runErr)
	}
	errMu.Lock()
	errsCopy := append([]error(nil), appErrs...)
	errMu.Unlock()
	if len(errsCopy) > 0 {
		return fmt.Errorf("app reported errors: %v", errsCopy)
	}
	return nil
}

// TestDarwinGUIOnNextFrame verifies Handle.OnNextFrame against a real macOS
// NSWindow, Metal/wgpu-native renderer, and CADisplayLink frame loop.
func TestDarwinGUIOnNextFrame(t *testing.T) {
	testexcl.Exclusive(t)
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run real macOS GUI tests")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, darwinOnNextFrameChildEnv+"=") {
			env = append(env, kv)
		}
	}
	env = append(env, darwinOnNextFrameChildEnv+"=1")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("macOS OnNextFrame GUI child failed: %v\n%s", err, out)
	}
}
