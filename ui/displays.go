package ui

import (
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

// DisplayInfo describes a connected physical or virtual display.
type DisplayInfo struct {
	// ID is a session-stable canonical identifier for this display.
	// The empty string is reserved for unknown window display ownership.
	ID string
	// Name is a human-readable display name (localized monitor name or connector/model).
	Name string
	// Primary reports whether this is the system's primary display (false on
	// compositors that do not designate one).
	Primary bool
	// Bounds is the display's full rectangle in logical pixels with a top-left
	// origin. When HasBounds is false (for example Wayland), X and Y are 0 and
	// Width/Height carry the logical size.
	Bounds    Rect
	HasBounds bool
	// WorkArea is the usable rectangle excluding persistent system UI in logical
	// pixels. When HasWorkArea is false, WorkArea equals Bounds.
	WorkArea    Rect
	HasWorkArea bool
	// Scale is the display's logical-to-physical pixel ratio (> 0 when known).
	Scale float32
	// RefreshRateHz is the display's nominal refresh rate in Hz (0 when unknown).
	RefreshRateHz float32
	// HDR reports whether extended dynamic range output is currently enabled.
	// Platforms that cannot reliably detect enabled HDR state report false.
	HDR bool
}

// windowEnvValues holds cold per-window reactive environment slots behind one
// pointer so windowRuntime stays compact and retained ReadSource handles
// observe zeroing when a window closes.
type windowEnvValues struct {
	display   Value[DisplayInfo]
	displayID string
}

func newWindowEnvValues(app *App) *windowEnvValues {
	env := new(windowEnvValues)
	if app != nil {
		bindPrefValue(&env.display, app.valueDomain(), DisplayInfo{})
	}
	return env
}

func cloneWindowEnv(src *windowEnvValues) *windowEnvValues {
	if src == nil {
		return nil
	}
	return &windowEnvValues{
		display:   Value[DisplayInfo]{value: src.display.value},
		displayID: src.displayID,
	}
}

func (w *windowRuntime) ensureEnv() *windowEnvValues {
	if w.env == nil {
		w.env = newWindowEnvValues(w.app)
	}
	return w.env
}

func (w *windowRuntime) closeWindowEnv() {
	if w == nil || w.env == nil {
		return
	}
	w.env.displayID = ""
	if w.env.display.value != (DisplayInfo{}) {
		w.env.display.value = DisplayInfo{}
		w.env.display.source.changedWithCause(causeWindowDisplay)
	}
}

func cloneDisplays(src []DisplayInfo) []DisplayInfo {
	if len(src) == 0 {
		return nil
	}
	out := make([]DisplayInfo, len(src))
	copy(out, src)
	return out
}

func uiToPlatformDisplays(src []DisplayInfo) []platform.DisplayInfo {
	if len(src) == 0 {
		return nil
	}
	out := make([]platform.DisplayInfo, len(src))
	for i, d := range src {
		out[i] = platform.DisplayInfo{
			ID:            d.ID,
			Name:          d.Name,
			Primary:       d.Primary,
			Bounds:        platform.Rect{X: d.Bounds.X, Y: d.Bounds.Y, W: d.Bounds.Width, H: d.Bounds.Height},
			HasBounds:     d.HasBounds,
			WorkArea:      platform.Rect{X: d.WorkArea.X, Y: d.WorkArea.Y, W: d.WorkArea.Width, H: d.WorkArea.Height},
			HasWorkArea:   d.HasWorkArea,
			Scale:         d.Scale,
			RefreshRateHz: d.RefreshRateHz,
			HDR:           d.HDR,
		}
	}
	return out
}

func platformToUIDisplays(raw []platform.DisplayInfo) []DisplayInfo {
	norm := platform.NormalizeDisplays(raw)
	if len(norm) == 0 {
		return nil
	}
	out := make([]DisplayInfo, len(norm))
	for i, d := range norm {
		out[i] = DisplayInfo{
			ID:            d.ID,
			Name:          d.Name,
			Primary:       d.Primary,
			Bounds:        Rect{X: d.Bounds.X, Y: d.Bounds.Y, Width: d.Bounds.W, Height: d.Bounds.H},
			HasBounds:     d.HasBounds,
			WorkArea:      Rect{X: d.WorkArea.X, Y: d.WorkArea.Y, Width: d.WorkArea.W, Height: d.WorkArea.H},
			HasWorkArea:   d.HasWorkArea,
			Scale:         d.Scale,
			RefreshRateHz: d.RefreshRateHz,
			HDR:           d.HDR,
		}
	}
	return out
}

func findDisplayByID(displays []DisplayInfo, id string) (DisplayInfo, bool) {
	if id == "" {
		return DisplayInfo{}, false
	}
	for _, d := range displays {
		if d.ID == id {
			return d, true
		}
	}
	return DisplayInfo{}, false
}

// Displays returns a copy of the latest connected display snapshot.
func (a *App) Displays() []DisplayInfo {
	if a == nil {
		return nil
	}
	return cloneDisplays(a.displays)
}

// OnDisplaysChange sets a UI-thread callback invoked with a copy of the updated
// display list when the topology or any display property changes (nil removes it).
// Closing windows from inside the callback is allowed.
func (a *App) OnDisplaysChange(fn func([]DisplayInfo)) {
	if a == nil || a.quitting {
		return
	}
	a.onDisplaysChange = fn
}

// Display returns the display currently hosting this window, or (DisplayInfo{}, false)
// when ownership is unknown or the window is closed.
func (w *Window) Display() (DisplayInfo, bool) {
	if w == nil || w.rt == nil || w.rt.closed {
		return DisplayInfo{}, false
	}
	d := w.rt.ensureEnv().display.value
	return d, d.ID != ""
}

// DisplaySource returns a read-only reactive source for the window's current
// display. It yields the zero DisplayInfo when ownership is unknown or after close.
func (w *Window) DisplaySource() ReadSource[DisplayInfo] {
	if w == nil || w.rt == nil || w.rt.detached {
		return readOnlyValue[DisplayInfo]{}
	}
	return readOnlyValue[DisplayInfo]{v: &w.rt.ensureEnv().display}
}

// Display returns the display currently hosting the reader's window and
// subscribes the caller to changes affecting that window.
func (cx *Cx) Display() (DisplayInfo, bool) {
	if cx == nil || cx.w == nil || cx.w.detached {
		return DisplayInfo{}, false
	}
	d := cx.w.ensureEnv().display.Get(cx)
	return d, d.ID != ""
}

func (a *App) displayActive() bool {
	return a != nil && !a.quitting && !a.inShutdown
}

func (a *App) displayPlatformActive() bool {
	return a.displayActive() && a.plat != nil
}

func (a *App) watchDisplays() {
	if !a.displayPlatformActive() {
		return
	}
	dm, ok := a.plat.(platform.DisplayManager)
	if !ok {
		return
	}
	a.displaysWatched = true
	// Install listener before taking the initial snapshot so changes during startup are not missed.
	dm.WatchDisplays(func() {
		defer a.leaveUIThread(a.enterUIThread())
		if idleProbeEnabled {
			idleProbeRecordExternal(idleExtSystemPref)
		}
		if !a.displayActive() {
			return
		}
		a.scheduleDisplayRefresh()
	})
	a.applyDisplays(platformToUIDisplays(dm.Displays()), false)
}

func (a *App) stopDisplayWatching() {
	if a == nil {
		return
	}
	a.displayRefreshPending = false
	a.displayRefreshQueued = false
	if !a.displaysWatched || a.plat == nil {
		return
	}
	a.displaysWatched = false
	if dm, ok := a.plat.(platform.DisplayManager); ok {
		dm.WatchDisplays(nil)
	}
}

func (w *windowRuntime) blocksDisplayCommit() bool {
	return w != nil && (w.producingFrame || w.building || w.inInputDispatch() || w.commitPhase != phaseIdle)
}

func (a *App) canCommitDisplayState() bool {
	if !a.displayActive() {
		return false
	}
	if a.values != nil && a.values.phase != valueAppIdle {
		return false
	}
	if computingDerived(a.values) {
		return false
	}
	busy := false
	a.eachRuntime(func(w *windowRuntime) {
		if w.blocksDisplayCommit() {
			busy = true
		}
	})
	if busy {
		return false
	}
	for _, w := range a.closingTrayPanels {
		if w.blocksDisplayCommit() {
			return false
		}
	}
	return true
}

func (a *App) scheduleDisplayRefresh() {
	if !a.displayActive() {
		return
	}
	if !a.canCommitDisplayState() {
		a.displayRefreshPending = true
		return
	}
	if a.displayRefreshQueued {
		a.displayRefreshPending = true
		return
	}
	a.displayRefreshPending = false
	a.syncDisplaysFromPlatform(true)
}

func (a *App) maybeSchedulePendingDisplayRefresh() {
	if a == nil || !a.displayRefreshPending || a.displayRefreshQueued || !a.canCommitDisplayState() {
		return
	}
	a.displayRefreshQueued = true
	a.post(a.flushPendingDisplayRefresh)
}

func (a *App) flushPendingDisplayRefresh() {
	if a == nil {
		return
	}
	a.displayRefreshQueued = false
	if !a.displayActive() {
		a.displayRefreshPending = false
		return
	}
	if !a.canCommitDisplayState() {
		a.displayRefreshPending = true
		return
	}
	a.displayRefreshPending = false
	a.syncDisplaysFromPlatform(true)
}

func (a *App) syncDisplaysFromPlatform(notify bool) {
	if !a.displayPlatformActive() {
		return
	}
	dm, ok := a.plat.(platform.DisplayManager)
	if !ok {
		return
	}
	a.applyDisplays(platformToUIDisplays(dm.Displays()), notify)
}

func (a *App) applyDisplays(next []DisplayInfo, notify bool) {
	if !a.displayActive() {
		return
	}
	changed := !slices.Equal(a.displays, next)
	a.displays = next

	wins := slices.Clone(a.windows)
	var dirty []*windowRuntime
	// Commit all window values before notifying any subscriber or app callback
	// so observers never see a torn topology snapshot.
	for _, w := range wins {
		if w.closed || w.detached {
			continue
		}
		if w.stageDisplayFromTopology(next) {
			dirty = append(dirty, w)
		}
	}
	for _, w := range dirty {
		if !w.closed {
			w.env.display.source.changedWithCause(causeWindowDisplay)
		}
	}
	if notify && changed && a.onDisplaysChange != nil && !a.quitting {
		a.onDisplaysChange(cloneDisplays(next))
	}
}

func (w *windowRuntime) stageDisplayFromTopology(displays []DisplayInfo) bool {
	env := w.ensureEnv()
	hasWindowDisplay := false
	if w.plat != nil {
		if wd, ok := w.plat.(platform.WindowDisplay); ok {
			env.displayID = wd.DisplayID()
			hasWindowDisplay = true
		}
	}
	info, ok := findDisplayByID(displays, env.displayID)
	if !ok && !hasWindowDisplay {
		env.displayID = ""
	}
	return w.stageWindowDisplay(info)
}

func (w *windowRuntime) stageWindowDisplay(next DisplayInfo) bool {
	env := w.ensureEnv()
	if d := w.app.valueDomain(); env.display.source.app.Load() == nil && d != nil {
		env.display.source.app.Store(d)
	}
	if env.display.value == next {
		return false
	}
	env.display.value = next
	return true
}

func (w *windowRuntime) commitWindowDisplay(next DisplayInfo) {
	if w.stageWindowDisplay(next) {
		w.env.display.source.changedWithCause(causeWindowDisplay)
	}
}

func (w *windowRuntime) initDisplayFromPlatform() {
	if w == nil || w.plat == nil || w.app == nil {
		return
	}
	wd, ok := w.plat.(platform.WindowDisplay)
	if !ok {
		return
	}
	id := wd.DisplayID()
	env := w.ensureEnv()
	env.displayID = id
	info, _ := findDisplayByID(w.app.displays, id)
	env.display.value = info
}

func (w *windowRuntime) handleDisplayChanged(displayID string) {
	if w == nil || w.closed || !w.app.displayActive() {
		return
	}
	env := w.ensureEnv()
	if !w.app.canCommitDisplayState() || w.app.displayRefreshPending || w.app.displayRefreshQueued {
		env.displayID = displayID
		w.app.scheduleDisplayRefresh()
		return
	}
	env.displayID = displayID
	if displayID == "" {
		w.commitWindowDisplay(DisplayInfo{})
		return
	}
	info, ok := findDisplayByID(w.app.displays, displayID)
	if !ok {
		if _, hasDM := w.app.plat.(platform.DisplayManager); hasDM {
			// Topology change may not have arrived yet; refresh snapshot atomically.
			w.app.scheduleDisplayRefresh()
			return
		}
		env.displayID = ""
		w.commitWindowDisplay(DisplayInfo{})
		return
	}
	w.commitWindowDisplay(info)
}

// SetDisplays simulates a host display topology update in headless tests,
// updates all live windows atomically, and settles pending frames.
func (h *Headless) SetDisplays(displays []DisplayInfo) {
	if h == nil || h.app == nil {
		return
	}
	norm := platformToUIDisplays(uiToPlatformDisplays(displays))
	h.do(func() {
		h.app.applyDisplays(norm, true)
	})
	h.Settle()
}

// SetWindowDisplay assigns the headless window to the matching display ID in
// App.Displays, or clears ownership to unknown for "" or unrecognized IDs,
// without altering window size, scale, or placement.
func (h *Headless) SetWindowDisplay(displayID string) {
	if h == nil || h.app == nil || h.w == nil {
		return
	}
	h.do(func() {
		if !h.app.displayActive() || h.w.closed {
			return
		}
		info, ok := findDisplayByID(h.app.displays, displayID)
		if !ok {
			h.w.ensureEnv().displayID = ""
			h.w.commitWindowDisplay(DisplayInfo{})
			return
		}
		h.w.ensureEnv().displayID = displayID
		h.w.commitWindowDisplay(info)
	})
	h.Settle()
}
