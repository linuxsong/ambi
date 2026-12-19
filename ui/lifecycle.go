package ui

import (
	"errors"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

// Application lifecycle: quit policy, quit requests and reopening (ADR-011).

// SetQuitOnLastWindowClosed sets whether the application quits when its
// last window closes (default true). Hidden windows are open windows. Set
// it to false for an application that keeps running without windows, for
// example in the tray, or with
// SetQuitOnLastWindowClosed(runtime.GOOS != "darwin") for the macOS
// convention; it should then reopen a window in OnActivation.
func (a *App) SetQuitOnLastWindowClosed(quit bool) { a.quitOnLast = quit }

// OnQuitRequest sets the function asked when the user asks the application
// to quit (macOS: Cmd-Q, the Dock's Quit) or RequestQuit is called.
// Returning false keeps the application running, for example to ask for
// confirmation first and then call Quit. It is not asked on logout or
// shutdown, nor by Quit.
func (a *App) OnQuitRequest(fn func() bool) { a.onQuitRequest = fn }

// OnQuit sets the function run once when the application quits, whatever
// the reason (Quit, the last window closing, logout), before the windows
// close. The event loop has stopped by then: it must finish its work
// before returning, quickly (on macOS logout the process exits right
// after it). Asynchronous work such as saving through a WebView belongs
// before Quit, for example in OnQuitRequest.
func (a *App) OnQuit(fn func()) { a.onQuit = fn }

// RequestQuit quits as Cmd-Q does: OnQuitRequest is asked first.
func (a *App) RequestQuit() {
	if a == nil {
		return
	}
	if !a.checkCanMutateLifecycle("App.RequestQuit") {
		return
	}
	if a.closingOrFatal() {
		return
	}
	if a.onQuitRequest != nil {
		ok := a.onQuitRequest()
		a.invalidateRoots()
		if !ok {
			return
		}
	}
	a.Quit()
}

// Quit quits without asking OnQuitRequest: OnQuit runs, then Run returns
// after the windows are closed (pending Agent waits end) and GPU resources
// released. A Headless application closes its windows at once.
func (a *App) Quit() {
	if a == nil {
		return
	}
	if !a.checkCanMutateLifecycle("App.Quit") {
		return
	}
	if a.closingOrFatal() {
		return
	}
	a.executeQuit()
}

type lifecyclePhaseError string

func (e lifecyclePhaseError) Error() string { return string(e) }

// checkCanMutateLifecycle enforces the same pure-phase boundary as Value.Set
// and ModelNotifier writes: mutating window, app, or tray lifecycle is
// forbidden during frame build/paint and Derived computation, and silently
// ignored during read-only verification reruns (valueAppCheck).
func (a *App) checkCanMutateLifecycle(op string) bool {
	var d *valueDomain
	if a != nil {
		d = a.values
	}
	if computingDerived(d) {
		panic(lifecyclePhaseError("ui: " + op + " during Derived computation"))
	}
	if d != nil {
		switch d.phase {
		case valueAppCheck:
			return false
		case valueAppFrame:
			panic(lifecyclePhaseError("ui: " + op + " during build or paint"))
		}
	} else if valueChecks.Load() != 0 && inValueCheck() {
		return false
	}
	return true
}

func (a *App) executeQuit() {
	a.beginQuit()
	if a.gpuState == gpuStateFatal || a.inShutdown {
		return
	}
	if a.plat != nil {
		a.closeOpenTraysAndWindowsForQuit()
		if a.executor != nil && a.executor.deferConfigure() {
			if !a.shutdownPending {
				a.shutdownPending = true
				a.executor.shutdown(func() {
					a.flushPlatformDestroys()
					a.finishProfile()
					a.plat.Quit()
				})
			}
			return
		}
		if frameMetricsEnabled {
			a.finishProfile()
		}
		if len(a.windows) == 0 && !a.hasLiveTrayPanel() {
			a.resetInlineGPUForShutdown()
		}
		a.flushPlatformDestroys()
		a.plat.Quit()
		return
	}
	a.shutdown()
}

func (a *App) closingOrFatal() bool {
	return a == nil || a.quitting || a.inShutdown || a.gpuState == gpuStateFatal
}

func (a *App) resetInlineGPUForShutdown() {
	if a == nil || a.gpu == nil || (a.executor != nil && a.executor.deferConfigure()) {
		return
	}
	gpu := a.gpu
	a.gpu = nil
	gpu.reset()
}

func (a *App) closeOpenTraysAndWindowsForQuit() {
	for _, t := range slices.Clone(a.trays) {
		if t != nil {
			t.closeInternal()
		}
	}
	for len(a.windows) > 0 {
		progressed := false
		for _, w := range a.postOrderWindows(a.windows) {
			if w == nil || w.closed || w.closing {
				continue
			}
			progressed = true
			if w.handle != nil {
				w.closeTree()
			} else {
				w.closeRuntime()
			}
		}
		if !progressed {
			break
		}
	}
}

func (a *App) flushPlatformDestroys() {
	if a == nil || a.plat == nil {
		return
	}
	if flusher, ok := a.plat.(interface{ FlushPendingDestroys() }); ok {
		flusher.FlushPendingDestroys()
	}
}

// quitFatal ends the event loop after triggerFatalGPU has already closed
// windows, run bounded executor shutdown, and dismissed any fatal dialog.
// Unlike Quit, it always calls plat.Quit synchronously even if a wedged render
// thread timed out during executor.shutdown(nil), preventing permanent hangs.
func (a *App) quitFatal() {
	a.beginQuit()
	if a.plat != nil {
		if frameMetricsEnabled {
			a.finishProfile()
		}
		if a.executor != nil && !a.executor.shutdownStopped() {
			if ss, ok := a.plat.(platform.ShutdownSafety); ok {
				ss.MarkRenderThreadAbandoned()
			}
		}
		if len(a.windows) == 0 && !a.hasLiveTrayPanel() {
			a.resetInlineGPUForShutdown()
		}
		a.shutdownPending = true
		a.plat.Quit()
		return
	}
	a.shutdown()
}

// beginQuit runs OnQuit once when the application begins shutting down.
func (a *App) beginQuit() {
	if a.quitting {
		return
	}
	a.quitting = true
	a.stopDisplayWatching()
	if a.onQuit != nil {
		a.onQuit()
	}
}

// reopen handles the platform's reopen event; false leaves it to the system.
func (a *App) reopen(hasVisibleWindows bool) bool {
	if a.onActivation == nil && a.setupDone {
		return false
	}
	return a.deliverActivation(ActivationEvent{
		Kind:              ActivationReopen,
		HasVisibleWindows: hasVisibleWindows,
	})
}

// invalidateRoots re-renders the root views after an application callback
// without a context may have changed what they show.
func (a *App) invalidateRoots() {
	a.eachRuntime(func(w *windowRuntime) {
		w.afterHandler(w.root, causeApp, "")
	})
}

// appEvents adapts an App to platform.AppHandler.
type appEvents App

func (h *appEvents) QuitRequested() {
	a := (*App)(h)
	defer a.leaveUIThread(a.enterUIThread())
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	a.RequestQuit()
}

// Terminate quits at once: on macOS logout the process exits when it
// returns, so the windows are closed here rather than after Run.
func (h *appEvents) Terminate() {
	a := (*App)(h)
	defer a.leaveUIThread(a.enterUIThread())
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	a.beginQuit()
	a.shutdown()
	if a.plat != nil {
		a.plat.Quit()
	}
}

func (h *appEvents) Reopen(hasVisibleWindows bool) bool {
	a := (*App)(h)
	defer a.leaveUIThread(a.enterUIThread())
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	return a.reopen(hasVisibleWindows)
}

func (h *appEvents) TrayAvailableChanged(available bool) {
	a := (*App)(h)
	defer a.leaveUIThread(a.enterUIThread())
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	a.trayAvailableChanged(available)
}

// appContext returns the runtime behind the context of application-level
// handlers run while no window is open. It is detached and stays closed,
// so window operations on that context do nothing, as they do for a
// closed window; Cx.Window returns nil.
func (a *App) appContext() *windowRuntime {
	if a.appRT == nil {
		w := newWindowRuntime(a, "", WindowOptions{}, nil)
		w.closed, w.detached, w.handle = true, true, nil
		a.appRT = w
	}
	return a.appRT
}

// dispatchApp runs the application-level handler of call without a window.
func (a *App) dispatchApp(call ActionCall) error {
	return a.appContext().dispatch(nil, call)
}

// errNoWindow reports a window operation in a context without a window.
var errNoWindow = errors.New("ui: no window: the context belongs to an application-level handler run while no window is open")
