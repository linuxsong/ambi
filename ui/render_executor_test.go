package ui

import (
	"errors"
	"image"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type observingExecutor func(renderSubmission, *gpu.RenderTiming) renderReceipt

func (observingExecutor) render(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
	return inlineRenderExecutor{}.render(s, timing)
}

func (run observingExecutor) submit(s renderSubmission, timing *gpu.RenderTiming) bool {
	receipt := run(s, timing)
	s.window.applyRenderReceipt(receipt, s.ownFrame)
	return true
}

func (observingExecutor) pendingFull(*windowRuntime) bool                       { return false }
func (observingExecutor) hasFrameActive(*windowRuntime, uint64, int, int) bool  { return false }
func (observingExecutor) promoteSyncResize(*windowRuntime, uint64, int, int)    {}
func (observingExecutor) updateWindowSize(*windowRuntime, int, int)             {}
func (observingExecutor) revokeWindow(*windowRuntime)                           {}
func (observingExecutor) deferConfigure() bool                                  { return false }
func (observingExecutor) registerWindow(*windowRuntime, platform.SurfaceTarget) {}
func (observingExecutor) closeWindow(w *windowRuntime, releaseDestroy func()) {
	inlineRenderExecutor{}.closeWindow(w, releaseDestroy)
}
func (observingExecutor) recoverDevice([]windowTargetSnapshot) {}
func (observingExecutor) resetDevice()                         {}
func (observingExecutor) waitSyncResize(*windowRuntime, uint64, time.Duration) bool {
	return true
}
func (observingExecutor) stopWindowBounded(w *windowRuntime, _ time.Duration) bool {
	return inlineRenderExecutor{}.stopWindowBounded(w, 0)
}
func (observingExecutor) renderScreenshot(w *windowRuntime, sc *scene.Scene, done func(*image.RGBA, error)) {
	inlineRenderExecutor{}.renderScreenshot(w, sc, done)
}
func (observingExecutor) shutdown(onDone func()) {
	if onDone != nil {
		onDone()
	}
}
func (observingExecutor) shutdownStopped() bool { return true }

func TestInlineRenderFollowsCommitAndRetriesTheSameScene(t *testing.T) {
	label := "old"
	view := newView(func(*Cx) Element { return Text(label).ID("label") })
	h := headless(t, view)
	h.do(func() {
		w, probe := h.w, &occlusionFrameProbe{}
		w.plat, w.surface = probe, probe
		inline := w.app.executor
		defer func() {
			w.app.executor = inline
			w.stopOcclusionRetries()
			w.plat, w.surface = nil, nil
		}()
		var submissions []renderSubmission
		resolved := false
		before, rev := w.presented, w.semRev
		w.app.executor = observingExecutor(func(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
			submissions = append(submissions, s)
			node := w.presented.sem.Find("label")
			if w.presented == before || w.presented.gen != s.generation || w.semRev <= rev ||
				node == nil || node.Label != "new" || !resolved {
				t.Error("the executor entered before publication and waiter resolution")
			}
			return inline.(inlineRenderExecutor).render(s, timing)
		})
		w.addWaiter(&waiter{afterRev: rev, idle: true, afterGen: before.gen + 1, done: func(uint64, bool) {
			resolved = true
		}}, 0)
		label = "new"
		probe.nextError = errSkipped
		w.invalidate(view)
		w.produceFrame(true)
		committed := w.presented
		if !w.visualStale || w.needsFrame || len(submissions) != 1 {
			t.Fatal("a skipped draw must leave the new logical frame ready for visual retry")
		}
		w.applyRenderReceipt(renderReceipt{window: w, generation: before.gen}, false)
		w.applyRenderReceipt(renderReceipt{window: &windowRuntime{}, generation: committed.gen}, false)
		if !w.visualStale || w.visualGen == committed.gen {
			t.Fatal("an unrelated receipt acknowledged the frame")
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if w.presented != committed || w.visualStale || w.visualGen != committed.gen ||
			len(submissions) != 2 || submissions[0].scene != submissions[1].scene {
			t.Fatal("the replay did not accept the same scene without rebuilding")
		}
	})
	noErrors(t, h)
}

func BenchmarkInlineFrameHandoff(b *testing.B) {
	w := newApp(nil, nil).openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
	w.surface = &countingSurface{}
	w.produceFrame(true)
	f := w.presented
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w.visualStale = true
		w.visualGen = 0
		w.app.executor.submit(w.submission(f), nil)
	}
}

type presentationControllerProbe struct {
	occlusionFrameProbe
	events    []string
	nextFrame *probePresentFrame
	completed []bool
	configErr error
	hasNext   bool
	installed platform.PresentationFrame
}

type probePresentFrame struct {
	probe *presentationControllerProbe
	id    int
}

func (f *probePresentFrame) BeforePresent() {
	f.probe.events = append(f.probe.events, "before")
}

func (p *presentationControllerProbe) PreparePresent() platform.PresentationFrame {
	p.events = append(p.events, "prepare")
	return p.nextFrame
}

func (p *presentationControllerProbe) CompletePresent(frame platform.PresentationFrame, presented bool) {
	p.events = append(p.events, "complete")
	p.completed = append(p.completed, presented)
	if frame != p.nextFrame {
		p.events = append(p.events, "unexpected-frame")
	}
}

func (p *presentationControllerProbe) SetNextPresentation(frame platform.PresentationFrame) {
	p.installed = frame
	p.hasNext = frame != nil
	if frame != nil {
		p.events = append(p.events, "set")
	} else {
		p.events = append(p.events, "clear")
	}
}

func (p *presentationControllerProbe) Configure(width, height int) error {
	if p.configErr != nil {
		return p.configErr
	}
	return p.occlusionFrameProbe.Configure(width, height)
}

func (p *presentationControllerProbe) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	if p.nextError == nil && p.installed != nil {
		p.installed.BeforePresent()
	}
	return p.occlusionFrameProbe.Render(sc, r)
}

func TestInlineRenderPresentationController(t *testing.T) {
	view := newView(func(*Cx) Element { return Div() })
	h := headless(t, view)
	h.do(func() {
		w := h.w
		probe := &presentationControllerProbe{}
		probe.nextFrame = &probePresentFrame{probe: probe, id: 1}
		w.plat, w.surface = probe, probe
		defer func() {
			w.plat, w.surface = nil, nil
		}()

		w.invalidate(view)
		w.produceFrame(true)
		want := []string{"prepare", "set", "before", "clear", "complete"}
		if !slices.Equal(probe.events, want) || !slices.Equal(probe.completed, []bool{true}) || probe.hasNext {
			t.Fatalf("successful present events=%v completed=%v hasNext=%v", probe.events, probe.completed, probe.hasNext)
		}

		// Skipped present must clear nextPresent and report presented=false.
		probe.events, probe.completed = nil, nil
		probe.nextError = errSkipped
		w.invalidate(view)
		w.produceFrame(true)
		wantSkip := []string{"prepare", "set", "clear", "complete"}
		if !slices.Equal(probe.events, wantSkip) || !slices.Equal(probe.completed, []bool{false}) || probe.hasNext {
			t.Fatalf("skipped present events=%v completed=%v hasNext=%v", probe.events, probe.completed, probe.hasNext)
		}

		// Configure failure before PreparePresent must not call PreparePresent or CompletePresent.
		probe.events, probe.completed = nil, nil
		probe.configErr = errors.New("configure failed")
		w.surfaceConfigPending = true
		receipt := inlineRenderExecutor{}.render(w.submission(w.presented), nil)
		if receipt.err == nil || len(probe.events) != 0 || len(probe.completed) != 0 {
			t.Fatalf("configure error err=%v events=%v completed=%v", receipt.err, probe.events, probe.completed)
		}
	})
}
