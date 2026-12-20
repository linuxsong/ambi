package ui

import (
	"errors"
	"image"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type hardenedPlatWindow struct {
	*scriptedWindow
	owner          *hardenedPlatform
	id             string
	log            *[]string
	logMu          *sync.Mutex
	holds          atomic.Int32
	destroyPending atomic.Bool
	finalized      atomic.Bool
	abandonedSeen  atomic.Bool
	closeCalls     atomic.Int32
}

var _ platform.DeferredDestroy = (*hardenedPlatWindow)(nil)

func (w *hardenedPlatWindow) record(ev string) {
	if w.log == nil || w.logMu == nil {
		return
	}
	w.logMu.Lock()
	*w.log = append(*w.log, ev)
	w.logMu.Unlock()
}

func (w *hardenedPlatWindow) Close() {
	w.closeCalls.Add(1)
	if w.closed.CompareAndSwap(false, true) {
		w.record("platClose:" + w.id)
		if w.h != nil {
			w.h.Closed()
		}
		w.destroyPending.Store(true)
		w.owner.trackPending(w)
		w.finalizeIfReady()
	}
}

func (w *hardenedPlatWindow) HoldDestroy() func() {
	if w.owner.shuttingDown.Load() || w.owner.renderAbandoned.Load() {
		return nil
	}
	w.holds.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			if w.holds.Add(-1) == 0 {
				w.record("releaseDestroy:" + w.id)
				w.owner.Post(w.finalizeIfReady)
			}
		})
	}
}

func (w *hardenedPlatWindow) finalizeIfReady() {
	if w.finalized.Load() || !w.destroyPending.Load() || w.holds.Load() != 0 {
		return
	}
	if w.owner.renderAbandoned.Load() {
		w.abandonedSeen.Store(true)
		return
	}
	if w.finalized.CompareAndSwap(false, true) {
		w.record("finalize:" + w.id)
	}
}

type hardenedPlatTrayPanel struct {
	*hardenedPlatWindow
	shown bool
}

func (tp *hardenedPlatTrayPanel) ShowAtTray(*platform.TrayAnchor) { tp.shown = true; tp.hidden = false }
func (tp *hardenedPlatTrayPanel) HidePanel()                      { tp.shown = false; tp.hidden = true }
func (tp *hardenedPlatTrayPanel) SetContentSize(w, h float32)     { tp.width, tp.height = w, h }

type hardenedPlatform struct {
	*scriptedPlatform
	mu               sync.Mutex
	shuttingDown     atomic.Bool
	dropPostedOnQuit bool
	postedDropped    atomic.Bool
	flushCalls       atomic.Int32
	shutdownHook     func()
	pending          []*hardenedPlatWindow
	created          []*hardenedPlatWindow
	log              []string
	logMu            sync.Mutex
}

var _ platform.ShutdownCoordinator = (*hardenedPlatform)(nil)

func (p *hardenedPlatform) SetShutdownHook(fn func()) {
	p.mu.Lock()
	p.shutdownHook = fn
	p.mu.Unlock()
}

func (p *hardenedPlatform) Run(ready func()) error {
	err := p.scriptedPlatform.Run(ready)
	p.mu.Lock()
	hook := p.shutdownHook
	p.shutdownHook = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func newHardenedPlatform() *hardenedPlatform {
	return &hardenedPlatform{
		scriptedPlatform: newScriptedPlatform(),
	}
}

func (p *hardenedPlatform) record(ev string) {
	p.logMu.Lock()
	p.log = append(p.log, ev)
	p.logMu.Unlock()
}

func (p *hardenedPlatform) snapshotLog() []string {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	return slices.Clone(p.log)
}

func (p *hardenedPlatform) trackPending(w *hardenedPlatWindow) {
	p.mu.Lock()
	if !slices.Contains(p.pending, w) {
		p.pending = append(p.pending, w)
	}
	p.mu.Unlock()
}

func (p *hardenedPlatform) Post(fn func()) {
	// Emulate Win32 / macOS stopping the loop and clearing / ignoring late
	// finalizer posts once Quit() has stopped dispatch.
	if p.dropPostedOnQuit && p.quitCalled.Load() {
		p.postedDropped.Store(true)
		return
	}
	p.scriptedPlatform.Post(fn)
}

func (p *hardenedPlatform) Quit() {
	// Capture whether any pending destroys would have stayed unfinalized if
	// FlushPendingDestroys had not run before Quit().
	if p.dropPostedOnQuit {
		p.scriptedPlatform.mu.Lock()
		p.scriptedPlatform.queue = nil
		p.scriptedPlatform.mu.Unlock()
	}
	p.record("platQuit")
	p.scriptedPlatform.Quit()
}

func (p *hardenedPlatform) FlushPendingDestroys() {
	p.flushCalls.Add(1)
	p.record("flushPendingDestroys")
	p.mu.Lock()
	pending := slices.Clone(p.pending)
	p.mu.Unlock()
	for _, w := range pending {
		w.finalizeIfReady()
	}
}

func (p *hardenedPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if p.shuttingDown.Load() || p.quitCalled.Load() {
		return nil, errors.New("hardenedPlatform: NewWindow rejected after quit")
	}
	id := p.nextTarget.Add(1)
	sw := &scriptedWindow{
		plat:   p.scriptedPlatform,
		h:      h,
		title:  opts.Title,
		width:  opts.Width,
		height: opts.Height,
		hidden: opts.Hidden,
		target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: id},
	}
	hw := &hardenedPlatWindow{
		scriptedWindow: sw,
		owner:          p,
		id:             opts.Title,
		log:            &p.log,
		logMu:          &p.logMu,
	}
	if hw.id == "" {
		hw.id = "win"
	}
	p.mu.Lock()
	p.created = append(p.created, hw)
	p.mu.Unlock()
	return hw, nil
}

func (p *hardenedPlatform) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	if p.shuttingDown.Load() || p.quitCalled.Load() {
		return nil, errors.New("hardenedPlatform: NewTray rejected after quit")
	}
	return p.scriptedPlatform.NewTray(spec, h)
}

func (p *hardenedPlatform) NewTrayPanel(_ platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if p.shuttingDown.Load() || p.quitCalled.Load() {
		return nil, errors.New("hardenedPlatform: NewTrayPanel rejected after quit")
	}
	id := p.nextTarget.Add(1)
	sw := &scriptedWindow{
		plat:   p.scriptedPlatform,
		h:      h,
		title:  "trayPanel",
		width:  opts.Width,
		height: opts.Height,
		hidden: true,
		target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: id},
	}
	hw := &hardenedPlatWindow{
		scriptedWindow: sw,
		owner:          p,
		id:             "trayPanel",
		log:            &p.log,
		logMu:          &p.logMu,
	}
	p.mu.Lock()
	p.created = append(p.created, hw)
	p.mu.Unlock()
	return &hardenedPlatTrayPanel{hardenedPlatWindow: hw}, nil
}

func (p *hardenedPlatform) shutdown() {
	p.shuttingDown.Store(true)
}

func TestPlatformQuitClosesChildrenBeforeParentsTraysAndFlushesDestroys(t *testing.T) {
	plat := newHardenedPlatform()
	plat.dropPostedOnQuit = true
	gpu := &scriptedGPUBackend{}

	icon := image.NewRGBA(image.Rect(0, 0, 16, 16))
	var (
		reentrantOpenInQuitClosed     bool
		reentrantOpenInClosedClosed   bool
		reentrantOpenInPanelClosed    bool
		reentrantNewTrayErr           error
		reentrantSetPanelErr          error
		parentWin, childWin, orphan   *Window
		tray                          *Tray
		allFinalizedBeforePlatQuitErr string
	)

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.OnQuit(func() {
			plat.record("onQuit")
			reentrantOpenInQuitClosed = app.OpenWindow(WindowOptions{Title: "esc-quit", Width: 100, Height: 80}, emptyView()).rt.closed
			_, reentrantNewTrayErr = app.NewTray(TrayOptions{Icon: icon})
		})

		parentWin = app.OpenWindow(WindowOptions{
			Title: "parent", Width: 300, Height: 200,
			OnClosed: func() {
				plat.record("onClosed:parent")
				reentrantOpenInClosedClosed = app.OpenWindow(WindowOptions{Title: "esc-closed", Width: 100, Height: 80}, emptyView()).rt.closed
			},
		}, emptyView())
		childWin = app.OpenWindow(WindowOptions{
			Title: "child", Width: 180, Height: 120, Parent: parentWin,
			OnClosed: func() { plat.record("onClosed:child") },
		}, emptyView())

		// Also verify a window closed shortly before Quit() whose finalizer
		// Post arrives when the loop is tearing down still finalizes before
		// plat.Quit drops the message queue.
		orphan = app.OpenWindow(WindowOptions{Title: "preclosed", Width: 150, Height: 100}, emptyView())

		var err error
		tray, err = app.NewTray(TrayOptions{
			Icon: icon,
			Panel: &TrayPanelOptions{
				Width: 200, Height: 160,
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						plat.record("trayPanelClosed")
						reentrantOpenInPanelClosed = app.OpenWindow(WindowOptions{Title: "esc-panel", Width: 100, Height: 80}, emptyView()).rt.closed
						reentrantSetPanelErr = tray.SetPanel(&TrayPanelOptions{Width: 100, Height: 100, Root: emptyView()})
					}
				},
			},
		})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		tray.OpenPanel()

		app.Post(func() {
			orphan.Close()
			app.Quit()
			for _, hw := range plat.created {
				if hw.id != "preclosed" && hw.finalized.Load() {
					t.Errorf("live window/panel %q finalized synchronously before executor drain", hw.id)
				}
			}
		})
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	plat.shutdown()

	log := plat.snapshotLog()
	idx := func(target string) int { return slices.Index(log, target) }
	if idx("onQuit") < 0 || idx("onClosed:child") < 0 || idx("onClosed:parent") < 0 ||
		idx("trayPanelClosed") < 0 || idx("flushPendingDestroys") < 0 || idx("platQuit") < 0 {
		t.Fatalf("incomplete quit lifecycle log: %v", log)
	}
	if idx("onClosed:child") >= idx("onClosed:parent") {
		t.Fatalf("parent closed before child in quit log: %v", log)
	}
	if idx("platClose:trayPanel") >= idx("platQuit") || idx("platClose:child") >= idx("platQuit") || idx("platClose:parent") >= idx("platQuit") {
		t.Fatalf("native window/panel Close ran after plat.Quit: %v", log)
	}
	if idx("flushPendingDestroys") >= idx("platQuit") {
		t.Fatalf("FlushPendingDestroys ran after plat.Quit: %v", log)
	}
	if !(reentrantOpenInQuitClosed && reentrantOpenInClosedClosed && reentrantOpenInPanelClosed) {
		t.Fatalf("reentrant OpenWindow escaped during quit callbacks: quit=%v closed=%v panel=%v",
			reentrantOpenInQuitClosed, reentrantOpenInClosedClosed, reentrantOpenInPanelClosed)
	}
	if reentrantNewTrayErr == nil || reentrantSetPanelErr == nil {
		t.Fatalf("reentrant tray creation/panel escaped: newTrayErr=%v setPanelErr=%v", reentrantNewTrayErr, reentrantSetPanelErr)
	}
	if len(plat.created) != 4 {
		t.Fatalf("expected exactly 4 native windows/panels created (no reentrant leaks), got %d", len(plat.created))
	}
	for _, hw := range plat.created {
		if !hw.closed.Load() || !hw.finalized.Load() || hw.holds.Load() != 0 {
			t.Fatalf("window %q leaked after Quit: closed=%v finalized=%v holds=%d (log=%v %s)",
				hw.id, hw.closed.Load(), hw.finalized.Load(), hw.holds.Load(), log, allFinalizedBeforePlatQuitErr)
		}
	}
	gpu.mu.Lock()
	resets := gpu.resets
	gpu.mu.Unlock()
	if resets != 1 {
		t.Fatalf("gpu.resets = %d, want 1", resets)
	}
	_ = childWin
}

func TestPlatformTerminateDirectShutdownClosesOpenWindowsAndFlushesDestroys(t *testing.T) {
	plat := newHardenedPlatform()
	gpu := &scriptedGPUBackend{}

	var (
		reentrantOpenInShutdownClosed bool
		reentrantNewTrayErr           error
		reentrantSetPanelErr          error
		tray                          *Tray
	)
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		p := app.OpenWindow(WindowOptions{
			Title: "term-parent", Width: 260, Height: 180,
			OnClosed: func() {
				plat.record("onClosed:term-parent")
				reentrantOpenInShutdownClosed = app.OpenWindow(WindowOptions{Title: "esc-shutdown", Width: 100, Height: 80}, emptyView()).rt.closed
				_, reentrantNewTrayErr = app.NewTray(TrayOptions{Icon: image.NewRGBA(image.Rect(0, 0, 8, 8))})
				reentrantSetPanelErr = tray.SetPanel(&TrayPanelOptions{Width: 100, Height: 100, Root: emptyView()})
			},
		}, emptyView())
		app.OpenWindow(WindowOptions{
			Title: "term-child", Width: 160, Height: 100, Parent: p,
			OnClosed: func() { plat.record("onClosed:term-child") },
		}, emptyView())

		var err error
		tray, err = app.NewTray(TrayOptions{
			Icon: image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Panel: &TrayPanelOptions{
				Width: 160, Height: 120, Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						plat.record("trayPanelClosed")
					}
				},
			},
		})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		tray.OpenPanel()

		app.Post(func() {
			// Simulate macOS Terminate / OS logout jumping straight to AppHandler.Terminate().
			plat.appHandler.Terminate()
		})
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	log := plat.snapshotLog()
	if slices.Index(log, "onClosed:term-child") >= slices.Index(log, "onClosed:term-parent") {
		t.Fatalf("Terminate shutdown closed parent before child: %v", log)
	}
	if !reentrantOpenInShutdownClosed || reentrantNewTrayErr == nil || reentrantSetPanelErr == nil {
		t.Fatalf("shutdown reentrancy guards failed: open=%v trayErr=%v panelErr=%v",
			reentrantOpenInShutdownClosed, reentrantNewTrayErr, reentrantSetPanelErr)
	}
	for _, hw := range plat.created {
		if !hw.closed.Load() || !hw.finalized.Load() {
			t.Fatalf("Terminate left unfinalized %q: closed=%v finalized=%v", hw.id, hw.closed.Load(), hw.finalized.Load())
		}
	}
	gpu.mu.Lock()
	resets := gpu.resets
	gpu.mu.Unlock()
	if resets != 1 {
		t.Fatalf("Terminate gpu.resets = %d, want 1", resets)
	}
}

func TestPlatformShutdownAbandonsWedgedRenderThreadInsteadOfFreeingHeldHandles(t *testing.T) {
	plat := newHardenedPlatform()
	surfEntered := make(chan struct{})
	surfRelease := make(chan struct{})
	var enterOnce sync.Once
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			return &scriptedSurface{
				renderFn: func() error {
					enterOnce.Do(func() { close(surfEntered) })
					<-surfRelease
					return nil
				},
			}, nil
		},
	}

	app := newApp(plat, testFonts(t))
	app.gpu = gpu
	exec := newThreadedRenderExecutor(app, gpu)
	var clockStep atomic.Int64
	exec.nowFn = func() time.Time {
		return time.Unix(1000, 0).Add(time.Duration(clockStep.Add(1)) * 5 * time.Second)
	}
	app.executor = exec
	w := app.OpenWindow(WindowOptions{Title: "wedged", Width: 240, Height: 160}, emptyView())
	if len(plat.created) != 1 {
		t.Fatalf("created = %d, want 1", len(plat.created))
	}
	hw := plat.created[0]

	w.rt.produceFrame(true)
	select {
	case <-surfEntered:
	case <-time.After(2 * time.Second):
		close(surfRelease)
		t.Fatal("render thread never entered blocking surface.Render")
	}

	// Force shutdown while the render thread is blocked inside Render() and
	// HoldDestroy() is held. Shutdown must mark renderAbandoned and keep the
	// native handle intact instead of racing with the wedged GPU thread.
	app.shutdown()
	if !plat.renderAbandoned.Load() {
		close(surfRelease)
		t.Fatal("shutdown did not invoke MarkRenderThreadAbandoned on timed-out render thread")
	}
	if hw.finalized.Load() {
		close(surfRelease)
		t.Fatal("held native handle was freed while render thread was wedged")
	}
	close(surfRelease)
	if exec.done != nil {
		<-exec.done
	}
	// Even after the wedged GPU thread eventually releases HoldDestroy,
	// FlushPendingDestroys must preserve native handle integrity under renderAbandoned.
	plat.drain()
	plat.FlushPendingDestroys()
	if hw.finalized.Load() {
		t.Fatal("abandoned window finalized native handle after MarkRenderThreadAbandoned")
	}
}

func TestPlatformEarlyLoopExitHookRunsShutdownBeforePlatformTeardownAndPreservesHoldDestroy(t *testing.T) {
	plat := newHardenedPlatform()
	gpu := &scriptedGPUBackend{}

	var quitCalls, closedCalls int
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnQuit(func() {
			quitCalls++
			plat.record("onQuit")
		})
		app.OpenWindow(WindowOptions{
			Title: "early", Width: 240, Height: 160,
			OnClosed: func() {
				closedCalls++
				plat.record("onClosed:early")
			},
		}, emptyView())

		// Stop platform loop directly without calling App.Quit() while !plat.shuttingDown.
		app.Post(func() {
			plat.scriptedPlatform.Quit()
		})
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if quitCalls != 1 || closedCalls != 1 {
		t.Fatalf("unexpected counts: quit=%d closed=%d", quitCalls, closedCalls)
	}
	if len(plat.created) != 1 || !plat.created[0].closed.Load() || !plat.created[0].finalized.Load() {
		t.Fatalf("early loop exit failed to close/finalize window via shutdownHook: %+v", plat.created)
	}
	log := plat.snapshotLog()
	idxRelease := slices.Index(log, "releaseDestroy:early")
	idxFlush := slices.Index(log, "flushPendingDestroys")
	idxFinalize := slices.Index(log, "finalize:early")
	if idxRelease < 0 || idxFlush < 0 || idxFinalize < 0 || idxRelease >= idxFlush || idxFlush >= idxFinalize {
		t.Fatalf("expected releaseDestroy -> flushPendingDestroys -> finalize inside shutdownHook, log=%v", log)
	}
	if plat.flushCalls.Load() != 1 {
		t.Fatalf("expected idempotent single FlushPendingDestroys call across hook+Run return, got %d", plat.flushCalls.Load())
	}
}

func TestPlatformLastPrimaryWindowCloseQuitsOnceAndClosesUtilityFirst(t *testing.T) {
	plat := newHardenedPlatform()
	gpu := &scriptedGPUBackend{}

	var onQuitCalls, utilClosedCalls int
	var openInUtilClosedRejected bool
	var primary *Window
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.SetQuitOnLastWindowClosed(true)
		app.OnQuit(func() {
			onQuitCalls++
		})
		primary = app.OpenWindow(WindowOptions{Title: "primary", Width: 200, Height: 150}, emptyView())
		app.OpenWindow(WindowOptions{
			Title: "util", Kind: WindowKindUtility, Width: 150, Height: 100,
			OnClosed: func() {
				utilClosedCalls++
				openInUtilClosedRejected = app.OpenWindow(WindowOptions{Title: "esc", Width: 100, Height: 80}, emptyView()).rt.closed
				app.Quit()
			},
		}, emptyView())

		app.Post(func() {
			primary.Close()
		})
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if onQuitCalls != 1 || utilClosedCalls != 1 || !openInUtilClosedRejected {
		t.Fatalf("counts/guard mismatch: onQuit=%d utilClosed=%d rejected=%v", onQuitCalls, utilClosedCalls, openInUtilClosedRejected)
	}
	if len(plat.created) != 2 {
		t.Fatalf("expected 2 created windows (escape blocked), got %d", len(plat.created))
	}
	gpu.mu.Lock()
	resets := gpu.resets
	gpu.mu.Unlock()
	if resets != 1 {
		t.Fatalf("gpu.resets = %d, want 1", resets)
	}
}

type inlineDetachedPanelPlat struct {
	*hardenedPlatform
	onPanelPlatClose func()
}

type inlineDetachedPanelWin struct {
	*hardenedPlatTrayPanel
	parentPlat *inlineDetachedPanelPlat
}

func (w *inlineDetachedPanelWin) Close() {
	if w.parentPlat != nil && w.parentPlat.onPanelPlatClose != nil {
		fn := w.parentPlat.onPanelPlatClose
		w.parentPlat.onPanelPlatClose = nil
		fn()
	}
	w.hardenedPlatTrayPanel.Close()
}

func (p *inlineDetachedPanelPlat) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	base, err := p.hardenedPlatform.NewTrayPanel(tr, opts, h)
	if err != nil {
		return nil, err
	}
	return &inlineDetachedPanelWin{
		hardenedPlatTrayPanel: base.(*hardenedPlatTrayPanel),
		parentPlat:            p,
	}, nil
}

func TestPlatformInlineGPUResetWaitsForDetachedDestroyingTrayPanel(t *testing.T) {
	plat := &inlineDetachedPanelPlat{hardenedPlatform: newHardenedPlatform()}
	gpu := &scriptedGPUBackend{}

	app := newApp(plat, testFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	app.gpu = gpu
	app.executor = inlineRenderExecutor{}

	win := app.OpenWindow(WindowOptions{Title: "main", Width: 200, Height: 160}, emptyView())
	icon := image.NewRGBA(image.Rect(0, 0, 8, 8))
	tr, err := app.NewTray(TrayOptions{
		Icon:  icon,
		Panel: &TrayPanelOptions{Width: 160, Height: 120, Root: emptyView()},
	})
	if err != nil {
		t.Fatalf("NewTray: %v", err)
	}
	tr.OpenPanel()
	panelRT := tr.panel.rt
	if panelRT == nil || panelRT.surface == nil {
		t.Fatal("tray panel did not open an inline surface")
	}

	var resetsWhilePanelClosing int
	plat.onPanelPlatClose = func() {
		// While tr.SetPanel(nil) has already detached tr.panel, panelRT's surface is
		// still open; closing the last regular window must NOT reset inline gpu yet.
		win.Close()
		gpu.mu.Lock()
		resetsWhilePanelClosing = gpu.resets
		gpu.mu.Unlock()
	}

	if err := tr.SetPanel(nil); err != nil {
		t.Fatalf("SetPanel(nil): %v", err)
	}
	if resetsWhilePanelClosing != 0 {
		t.Fatalf("inline gpu.reset() ran %d times while detached trayPanel surface was still closing", resetsWhilePanelClosing)
	}
	gpu.mu.Lock()
	resetsAfter := gpu.resets
	gpu.mu.Unlock()
	if resetsAfter != 1 {
		t.Fatalf("gpu.resets after panel surface finished closing = %d, want 1", resetsAfter)
	}
}

func TestPlatformShutdownSnapshotSkipsAlreadyClosedParent(t *testing.T) {
	gpu := &scriptedGPUBackend{}
	plat := newHardenedPlatform()
	app := newApp(plat, testFonts(t))
	app.gpu = gpu
	app.executor = inlineRenderExecutor{}

	var parentClosedCalls, childClosedCalls int
	parent := app.OpenWindow(WindowOptions{
		Title: "parent", Width: 240, Height: 180,
		OnClosed: func() { parentClosedCalls++ },
	}, emptyView())
	app.OpenWindow(WindowOptions{
		Title: "child", Width: 140, Height: 100, Parent: parent,
		OnClosed: func() {
			childClosedCalls++
			parent.Close()
		},
	}, emptyView())

	// Directly invoke App.shutdown() (as Headless App.Quit() does) and verify
	// closing parent inside child's OnClosed does not trigger duplicate parent OnClosed.
	app.shutdown()
	app.shutdown() // verify App.shutdown reentrancy guard too
	if childClosedCalls != 1 || parentClosedCalls != 1 {
		t.Fatalf("OnClosed calls mismatch: child=%d parent=%d, want 1/1", childClosedCalls, parentClosedCalls)
	}
}

type adr108SingleItemPlatform struct {
	*hardenedPlatform
}

func (adr108SingleItemPlatform) SingleItemPostQueue() bool { return true }

func TestPlatformADR108PostCommitCloseQuitTrayFitContentAndWaiterTermination(t *testing.T) {
	plat := &adr108SingleItemPlatform{hardenedPlatform: newHardenedPlatform()}
	plat.dropPostedOnQuit = true
	gpu := &scriptedGPUBackend{}

	icon := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var (
		gotApp          *App
		win             *Window
		tr              *Tray
		panelRT         *windowRuntime
		panelPlat       *hardenedPlatTrayPanel
		winClosed       int
		postCommitRan   bool
		waiterResolved  atomic.Bool
		scrollCommitted bool
	)
	contentH := float32(140)
	childH := float32(400)
	panelView := newView(func(cx *Cx) Element {
		sc := Div().ID("sc").Column().Width(200).Height(100).OverflowYScroll().
			OnScroll(func(cx *Cx, _ ScrollInfo) {
				if !scrollCommitted {
					return
				}
				postCommitRan = true
				win.Close()
				gotApp.Quit()
			}).
			Child(Div().Height(childH).Shrink(0))
		return Div().ID("root").Column().Height(contentH).Child(sc)
	})

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		gotApp = app
		app.OnError(func(error) {})
		win = app.OpenWindow(WindowOptions{
			Title: "main", Width: 240, Height: 180,
			OnClosed: func() { winClosed++ },
		}, emptyView())

		var trayErr error
		tr, trayErr = app.NewTray(TrayOptions{
			Icon: icon,
			Panel: &TrayPanelOptions{
				Width:      240,
				Height:     140,
				FitContent: true,
				Root:       panelView,
			},
		})
		if trayErr != nil {
			t.Fatalf("NewTray: %v", trayErr)
		}
		tr.OpenPanel()
		if tr.panel == nil || tr.panel.rt == nil {
			t.Fatal("tray panel did not initialize runtime")
		}
		panelRT = tr.panel.rt
		panelPlat = panelRT.plat.(*hardenedPlatTrayPanel)
		panelRT.produceFrame(true)

		panelRT.addWaiter(&waiter{
			afterRev: 0,
			idle:     true,
			done:     func(uint64, bool) { waiterResolved.Store(true) },
		}, 0)

		// Queue FitContent size update + scroll clamp post-commit callback that
		// closes the sibling window and triggers Quit() from inside drainPostCommit().
		contentH = 190
		childH = 500
		scrollCommitted = true
		panelRT.invalidate(panelView)
		panelRT.produceFrame(true)
	})
	if err != nil {
		t.Fatalf("runWithPlatform failed: %v", err)
	}
	if !postCommitRan || winClosed != 1 {
		t.Fatalf("post-commit Close/Quit did not run cleanly: postCommitRan=%v winClosed=%d", postCommitRan, winClosed)
	}
	if !waiterResolved.Load() {
		t.Fatal("pending tray panel waiter did not terminate during post-commit Close/Quit")
	}
	if !gotApp.inShutdown || len(gotApp.settledQueue) != 0 || gotApp.settledHead != 0 {
		t.Fatalf("App shutdown/settledQueue state invalid: inShutdown=%v len=%d head=%d",
			gotApp.inShutdown, len(gotApp.settledQueue), gotApp.settledHead)
	}
	if panelRT == nil || !panelRT.closed || panelPlat == nil || panelPlat.height != 190 || tr.panel != nil {
		t.Fatalf("panel fit/teardown mismatch: closed=%v fitH=%v tr.panel=%v",
			panelRT != nil && panelRT.closed, panelPlat != nil && panelPlat.height == 190, tr.panel)
	}
	if len(plat.created) != 2 {
		t.Fatalf("created window count = %d, want 2", len(plat.created))
	}
	for _, hw := range plat.created {
		if !hw.finalized.Load() {
			t.Fatalf("window %s left unfinalized after ADR-108 post-commit Quit", hw.id)
		}
	}
	if plat.postedDropped.Load() {
		t.Fatal("pending destroy finalizer arrived after plat.Quit instead of flushing beforehand")
	}
}
