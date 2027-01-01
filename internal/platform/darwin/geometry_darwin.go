//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"math"
	"slices"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.GeometryWindow = (*window)(nil)
var _ platform.WindowDisplay = (*window)(nil)

const (
	collectionFullScreenPrimary = uint64(1 << 7) // NSWindowCollectionBehaviorFullScreenPrimary
	collectionFullScreenNone    = uint64(1 << 9) // NSWindowCollectionBehaviorFullScreenNone
	nsDisplayGamutP3            = uint64(2)
)

func (w *window) canMaximize() bool {
	return w.resizable && w.kind != platform.WindowKindDialog && w.kind != platform.WindowKindUtility && !w.actsAsNativeSheet()
}

func (w *window) canFullScreen() bool {
	return w.resizable && w.kind != platform.WindowKindDialog && w.kind != platform.WindowKindUtility && !w.actsAsNativeSheet()
}

func (w *window) isFullScreenTransition() bool {
	return w.phase.isFullScreenTransition()
}

func (w *window) isInitializingGeometry() bool {
	return w.firstShow.isActive()
}

func (w *window) isApplyingZoom() bool {
	return w.applyingTarget.valid
}

func (w *window) isGeomIdle() bool {
	return w.phase == phaseIdle && !w.isInitializingGeometry() && !w.isApplyingZoom()
}

func (w *window) canEmitMovedCallback() bool {
	return !w.isFullScreenTransition() && !w.isApplyingZoom() && !w.isInitializingGeometry()
}

func (w *window) isHidePending() bool {
	return w.pendingAction == pendingHide
}

// applySizeLimits configures NSWindow contentMinSize and coupled contentMaxSize.
// When only one maximum axis is configured, the other uses macMaxContentExtent
// (FLT_MAX) so AppKit does not lock the unconstrained axis to 0.
func (w *window) applySizeLimits() {
	w.applySizeLimitsOnScreen(-1)
}

func (w *window) applySizeLimitsOnScreen(screenIdx int) {
	if w.closed || w.panel != nil || w.nsWindow == 0 {
		return
	}
	if w.minWidth > 0 || w.minHeight > 0 {
		minW, minH := float32(w.minWidth), float32(w.minHeight)
		var winScreen objc.ID
		if screenIdx < 0 {
			winScreen = send(w.nsWindow, "screen")
		}
		displays, _, curIdx := w.displaysForScreen(winScreen)
		idx := screenIdx
		if idx < 0 || idx >= len(displays) {
			idx = curIdx
		}
		if idx < 0 {
			idx = platform.PickDisplayForRect(platform.Rect{}, displays, true)
		}
		if idx >= 0 && idx < len(displays) {
			minW, minH = platform.ClampMinToWorkArea(minW, minH, displays[idx].WorkArea, displays[idx].HasWorkArea, w.frameInsets())
		}
		send(w.nsWindow, "setContentMinSize:", nsSize{W: float64(minW), H: float64(minH)})
	}
	maxW, maxH, constrained := macContentMaxSize(w.maxWidth, w.maxHeight)
	if constrained {
		send(w.nsWindow, "setContentMaxSize:", nsSize{W: maxW, H: maxH})
	} else if w.beforeFullScreenFrame.valid {
		// Ensure unconstrained windows retain FLT_MAX bounds across full screen exit.
		send(w.nsWindow, "setContentMaxSize:", nsSize{W: macMaxContentExtent, H: macMaxContentExtent})
	}
}

// temporarilyRelaxMaxSize lifts contentMaxSize before entering native full
// screen so MaxWidth/MaxHeight do not prevent filling the target display.
func (w *window) temporarilyRelaxMaxSize() {
	if w.closed || w.panel != nil || w.nsWindow == 0 {
		return
	}
	if w.maxWidth > 0 || w.maxHeight > 0 {
		send(w.nsWindow, "setContentMaxSize:", nsSize{W: macMaxContentExtent, H: macMaxContentExtent})
	}
}

func (w *window) currentState() platform.WindowState {
	if w.panel != nil {
		return platform.WindowStateNormal
	}
	if w.closed {
		return w.reportedState
	}
	return macStateFromPhase(
		sendBool(w.nsWindow, "isMiniaturized"),
		w.phase,
		w.restoreFrame.valid,
	)
}

func (w *window) captureNormalSize() {
	if w.closed || w.panel != nil || !w.isGeomIdle() || w.restoreFrame.valid || sendBool(w.nsWindow, "isMiniaturized") {
		return
	}
	width, height, _ := w.measure()
	if width > 0 && height > 0 {
		w.normalWidth, w.normalHeight = width, height
	}
}

func (w *window) reportStateIfChanged() {
	if !w.live() || w.panel != nil {
		return
	}
	st := w.currentState()
	if st == w.reportedState {
		return
	}
	w.reportedState = st
	w.h.StateChanged()
}

func (w *window) standardMaximizeFrame(curFrame nsRect) nsRect {
	screen := send(w.nsWindow, "screen")
	if screen == 0 {
		screen = send(class("NSScreen"), "mainScreen")
	}
	visibleFrame := curFrame
	if screen != 0 {
		visibleFrame = msgRect(screen, sel("visibleFrame"))
	}
	maxContent := msgRectToRect(w.nsWindow, sel("contentRectForFrameRect:"), visibleFrame)
	cw, ch := platform.ClampContentSize(
		float32(maxContent.Size.W), float32(maxContent.Size.H),
		float32(w.minWidth), float32(w.minHeight),
		float32(w.maxWidth), float32(w.maxHeight),
	)
	outer := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
		nsRect{Size: nsSize{W: float64(cw), H: float64(ch)}})
	return macClampedZoomFrame(curFrame, visibleFrame, outer.Size)
}

func (w *window) syncAfterControlledGeometry(reportResize bool) {
	if w.closed || w.view == 0 {
		return
	}
	width, height, scale := w.measure()
	w.syncLayer(width, height, scale)
	if !w.ready {
		return
	}
	if w.panel == nil && w.isGeomIdle() && !w.restoreFrame.valid && !sendBool(w.nsWindow, "isMiniaturized") && width > 0 && height > 0 {
		w.normalWidth, w.normalHeight = width, height
	}
	w.refreshPlacement()
	w.queueDisplayOwnershipSync()
	w.reportStateIfChanged()
	if w.closed {
		return
	}
	w.notifyTitleBarAndResize(width, height, scale, reportResize)
}

func (w *window) notifyTitleBarAndResize(width, height, scale float64, reportResize bool) bool {
	w.updateTitleBar()
	w.scheduleTitleBarUpdate() // AppKit can lay out the title bar again after this callback.
	if !reportResize || w.closed || (width == w.width && height == w.height && scale == w.scale) {
		return false
	}
	w.width, w.height, w.scale = width, height, scale
	w.h.Resized(float32(width), float32(height), float32(scale))
	if w.closed {
		return false
	}
	w.refreshAXFrames()
	if w.accessKit != nil {
		w.scheduleAccessKitUpdate()
	}
	return true
}

// applyDirectionalMaximized is the unified directional entry point for all
// maximize/unmaximize transitions (SetMaximized, ToggleMaximize, initial
// maximize before ready, overlay double-click, and delegated windowShouldZoom).
func (w *window) applyDirectionalMaximized(wantMax bool, overrideRestore optionalRect) {
	if w.closed || w.panel != nil || !w.canMaximize() || w.isApplyingZoom() {
		return
	}
	curFrame := msgRect(w.nsWindow, sel("frame"))
	stdFrame := w.standardMaximizeFrame(curFrame)
	nativeZoomed := sendBool(w.nsWindow, "isZoomed")
	mode, targetFrame, nextRestore := macPlanDirectionalMaximize(
		wantMax, nativeZoomed, w.hidden, curFrame, stdFrame, w.restoreFrame,
	)
	if wantMax && overrideRestore.valid {
		nextRestore = overrideRestore
	}
	if mode == zoomModeNone {
		return
	}
	if wantMax && !overrideRestore.valid {
		w.captureNormalSize()
		w.refreshPlacement()
	}

	// Clear applyingTarget before updating restoreFrame or notifying observers so
	// syncAfterControlledGeometry observes the post-zoom idle state.
	func() {
		w.applyingTarget = optionalRect{rect: targetFrame, valid: true}
		defer func() { w.applyingTarget = optionalRect{} }()

		switch mode {
		case zoomModeNative:
			withPool(func() { send(w.nsWindow, "zoom:", objc.ID(0)) })
			if !w.closed {
				after := msgRect(w.nsWindow, sel("frame"))
				if (wantMax && !macSizesApproxEqual(after.Size, targetFrame.Size)) ||
					(!wantMax && !macRectsApproxEqual(after, targetFrame)) {
					msgSetFrame(w.nsWindow, sel("setFrame:display:"), targetFrame, !w.hidden)
				}
			}
		case zoomModeDirectFrame:
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), targetFrame, !w.hidden)
		case zoomModeInPlace:
			// Establish or clear maximized semantics without altering the frame.
		case zoomModeNone:
			// Filtered before entering this closure.
		}
	}()
	if !w.closed {
		w.restoreFrame = nextRestore
		w.syncAfterControlledGeometry(true)
	}
}

// SetSize implements platform.GeometryWindow: resizes a Normal window in logical
// content pixels, clamped to [Min, Max], keeping its visual top-left corner fixed.
func (w *window) SetSize(width, height float32) {
	assertMain("Window.SetSize")
	if w.closed || w.panel != nil || !w.isGeomIdle() || w.currentState() != platform.WindowStateNormal {
		return
	}
	if !isFinitePos32(width) || !isFinitePos32(height) {
		return
	}
	cw, ch := platform.ClampContentSize(
		width, height,
		float32(w.minWidth), float32(w.minHeight),
		float32(w.maxWidth), float32(w.maxHeight),
	)
	if cw <= 0 || ch <= 0 {
		return
	}
	withPool(func() {
		curFrame := msgRect(w.nsWindow, sel("frame"))
		desiredFrame := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
			nsRect{Size: nsSize{W: float64(cw), H: float64(ch)}})
		target := macFrameKeepingTopLeft(curFrame, desiredFrame.Size)
		if target != curFrame {
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), target, !w.hidden)
		}
	})
	if !w.closed {
		w.syncAfterControlledGeometry(true)
	}
}

// NormalSize implements platform.GeometryWindow.
func (w *window) NormalSize() (width, height float32) {
	assertMain("Window.NormalSize")
	if w.panel != nil {
		return float32(w.width), float32(w.height)
	}
	return float32(w.normalWidth), float32(w.normalHeight)
}

// State implements platform.GeometryWindow.
func (w *window) State() platform.WindowState {
	assertMain("Window.State")
	return w.currentState()
}

// SetMaximized implements platform.GeometryWindow.
func (w *window) SetMaximized(maximized bool) {
	assertMain("Window.SetMaximized")
	if !w.live() || w.panel != nil || w.hidden || w.modalBlocked || w.actsAsNativeSheet() || sendBool(w.nsWindow, "isMiniaturized") {
		return
	}
	if w.isApplyingZoom() {
		return
	}
	switch w.phase {
	case phaseEnteringFullScreen, phaseExitingFullScreen, phaseRestoringAfterExit:
		if maximized {
			if w.canMaximize() {
				w.pendingAction = pendingMaximize
			}
		} else {
			w.pendingAction = pendingUnmaximize
		}
		return
	case phaseFullScreen:
		if !maximized || !w.canMaximize() {
			return
		}
		w.pendingAction = pendingMaximize
		withPool(func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
		return
	}
	w.pendingAction = pendingNone
	w.applyDirectionalMaximized(maximized, optionalRect{})
}

// SetFullScreen implements platform.GeometryWindow.
func (w *window) SetFullScreen(fullScreen bool) {
	assertMain("Window.SetFullScreen")
	if !w.live() || w.panel != nil || w.hidden || (fullScreen && w.modalBlocked) || w.actsAsNativeSheet() || sendBool(w.nsWindow, "isMiniaturized") {
		if w.live() && w.panel == nil && !w.hidden && !w.isFullScreenTransition() {
			if w.isGeomIdle() && w.pendingAction == pendingEnterFullScreen {
				w.pendingAction = pendingNone
			}
			w.reconcileAttachmentTree()
		}
		return
	}
	if w.isApplyingZoom() {
		return
	}
	switch w.phase {
	case phaseEnteringFullScreen, phaseExitingFullScreen, phaseRestoringAfterExit:
		if fullScreen {
			if w.canFullScreen() {
				w.pendingAction = pendingEnterFullScreen
			}
		} else {
			w.pendingAction = pendingExitFullScreen
		}
		return
	case phaseFullScreen:
		if fullScreen {
			w.pendingAction = pendingNone
			return
		}
		w.pendingAction = pendingNone
		withPool(func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
		return
	}
	if !fullScreen || !w.canFullScreen() {
		w.pendingAction = pendingNone
		return
	}
	w.pendingAction = pendingNone
	w.captureNormalSize()
	w.refreshPlacement()
	w.beforeFullScreenFrame = optionalRect{rect: msgRect(w.nsWindow, sel("frame")), valid: true}
	w.temporarilyRelaxMaxSize()
	withPool(func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
	if !w.closed && w.isGeomIdle() && !w.inFullScreen() {
		w.applySizeLimits()
		w.beforeFullScreenFrame = optionalRect{}
	}
}

// Placement implements platform.GeometryWindow.
func (w *window) Placement() string {
	assertMain("Window.Placement")
	if w.panel != nil || !w.hasPlacement {
		return ""
	}
	return encodeMacPlacement(w.placement)
}

type displaySnapshot struct {
	valid    bool
	primaryH float64
	displays []platform.DisplayInfo
	byCGID   map[uint32]int
}

func macScreenNumber(s objc.ID) (uint32, bool) {
	if s == 0 {
		return 0, false
	}
	desc := send(s, "deviceDescription")
	if desc == 0 {
		return 0, false
	}
	key := nsKeyScreenNumber
	if key == 0 {
		key = nsString("NSScreenNumber")
	}
	num := send(desc, "objectForKey:", key)
	if num == 0 {
		return 0, false
	}
	cgID := uint32(send(num, "unsignedIntValue"))
	if cgID == 0 {
		return 0, false
	}
	return cgID, true
}

func macScreenUUID(displayID uint32) string {
	if displayID == 0 {
		return ""
	}
	if cgDisplayCreateUUIDFromDisplayID != nil && cfUUIDCreateString != nil && cfReleaseDisplay != nil {
		if uuid := cgDisplayCreateUUIDFromDisplayID(displayID); uuid != 0 {
			defer cfReleaseDisplay(uuid)
			if str := cfUUIDCreateString(0, uuid); str != 0 {
				defer cfReleaseDisplay(str)
				if s := goString(objc.ID(str)); s != "" {
					return s
				}
			}
		}
	}
	return fmt.Sprintf("cg:%d", displayID)
}

func macScreenDisplayID(s objc.ID) string {
	cgID, ok := macScreenNumber(s)
	if !ok {
		return ""
	}
	return macScreenUUID(cgID)
}

func resolveMacDisplayColorCapabilities(canP3 bool, potentialHeadroom, currentHeadroom float64) (gamut platform.ColorGamut, hdr bool, headroom float32) {
	potentialHeadroom = sanitizeMacDisplayHeadroom(potentialHeadroom)
	currentHeadroom = sanitizeMacDisplayHeadroom(currentHeadroom)
	gamut = platform.ColorGamutSRGB
	if canP3 {
		gamut = platform.ColorGamutDisplayP3
	}
	hdr = potentialHeadroom > 1 || currentHeadroom > 1
	return gamut, hdr, float32(currentHeadroom)
}

func sanitizeMacDisplayHeadroom(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 1 || value > math.MaxFloat32 {
		return 1
	}
	return value
}

func macDisplayInfoFromScreen(s objc.ID, id string, primaryH float64, primary bool) platform.DisplayInfo {
	bounds := appKitRectToTopLeft(msgRect(s, sel("frame")), primaryH)
	work := appKitRectToTopLeft(msgRect(s, sel("visibleFrame")), primaryH)
	scale := float32(msgF64(s, sel("backingScaleFactor")))
	if scale <= 0 {
		scale = 1
	}
	var hz float32
	if sendBool(s, "respondsToSelector:", sel("maximumFramesPerSecond")) {
		if fps := int64(send(s, "maximumFramesPerSecond")); fps > 0 {
			hz = float32(fps)
		}
	}
	canP3 := sendBool(s, "canRepresentDisplayGamut:", nsDisplayGamutP3)
	var potentialHeadroom, currentHeadroom float64
	if sendBool(s, "respondsToSelector:", sel("maximumPotentialExtendedDynamicRangeColorComponentValue")) {
		potentialHeadroom = msgF64(s, sel("maximumPotentialExtendedDynamicRangeColorComponentValue"))
	}
	if sendBool(s, "respondsToSelector:", sel("maximumExtendedDynamicRangeColorComponentValue")) {
		currentHeadroom = msgF64(s, sel("maximumExtendedDynamicRangeColorComponentValue"))
	}
	gamut, hdr, headroom := resolveMacDisplayColorCapabilities(canP3, potentialHeadroom, currentHeadroom)
	return platform.DisplayInfo{
		ID:            id,
		Name:          goString(send(s, "localizedName")),
		Primary:       primary,
		Bounds:        bounds,
		HasBounds:     !bounds.Empty(),
		WorkArea:      work,
		HasWorkArea:   !work.Empty(),
		Scale:         scale,
		RefreshRateHz: hz,
		HDR:           hdr,
		ColorGamut:    gamut,
		HDRHeadroom:   headroom,
		SDRWhiteNits:  0,
	}
}

func displayIndexByID(displays []platform.DisplayInfo, id string) int {
	if id == "" {
		return -1
	}
	for i, d := range displays {
		if d.ID == id {
			return i
		}
	}
	return -1
}

func buildDisplayCGIDIndex(displays []platform.DisplayInfo, idToCGID map[string]uint32) map[uint32]int {
	if len(displays) == 0 || len(idToCGID) == 0 {
		return nil
	}
	byCGID := make(map[uint32]int, len(displays))
	for i, d := range displays {
		if cgID, ok := idToCGID[d.ID]; ok && cgID != 0 {
			byCGID[cgID] = i
		}
	}
	return byCGID
}

func enumerateMacDisplays() (displays []platform.DisplayInfo, primaryH float64, byCGID map[uint32]int) {
	withPool(func() {
		nsScreens := send(class("NSScreen"), "screens")
		count := int(send(nsScreens, "count"))
		if count <= 0 {
			return
		}
		first := send(nsScreens, "objectAtIndex:", uint64(0))
		primaryH = msgRect(first, sel("frame")).Size.H
		if primaryH <= 0 {
			return
		}
		raw := make([]platform.DisplayInfo, 0, count)
		idToCGID := make(map[string]uint32, count)
		for i := 0; i < count; i++ {
			s := send(nsScreens, "objectAtIndex:", uint64(i))
			cgID, ok := macScreenNumber(s)
			var id string
			if ok {
				id = macScreenUUID(cgID)
				if _, exists := idToCGID[id]; !exists {
					idToCGID[id] = cgID
				}
			}
			raw = append(raw, macDisplayInfoFromScreen(s, id, primaryH, i == 0))
		}
		displays = platform.NormalizeDisplays(raw)
		// Build the CGDirectDisplayID index only after NormalizeDisplays finalizes order and filtering.
		byCGID = buildDisplayCGIDIndex(displays, idToCGID)
	})
	if len(displays) == 0 || primaryH <= 0 {
		return nil, 0, nil
	}
	return displays, primaryH, byCGID
}

func queryMacDisplays(matchScreen objc.ID) (displays []platform.DisplayInfo, primaryH float64, matchedIdx int) {
	var byCGID map[uint32]int
	displays, primaryH, byCGID = enumerateMacDisplays()
	matchedIdx = -1
	if matchScreen != 0 {
		withPool(func() {
			if cgID, ok := macScreenNumber(matchScreen); ok {
				if idx, hit := byCGID[cgID]; hit {
					matchedIdx = idx
				}
			}
		})
	}
	return displays, primaryH, matchedIdx
}

func (a *app) observeDisplayChanges() {
	if a.delegate == 0 {
		return
	}
	if a.screenObserverActive {
		return
	}
	withPool(func() {
		nc := send(class("NSNotificationCenter"), "defaultCenter")
		if nc != 0 {
			send(nc, "addObserver:selector:name:object:", a.delegate, sel("screenParametersDidChange:"),
				nsString("NSApplicationDidChangeScreenParametersNotification"), objc.ID(0))
			send(nc, "addObserver:selector:name:object:", a.delegate, sel("screenParametersDidChange:"),
				nsString("NSScreenColorSpaceDidChangeNotification"), objc.ID(0))
			a.screenObserverActive = true
		}
	})
}

func (a *app) unobserveDisplayChanges() {
	if a.delegate == 0 {
		return
	}
	if !a.screenObserverActive {
		return
	}
	a.screenObserverActive = false
	withPool(func() {
		nc := send(class("NSNotificationCenter"), "defaultCenter")
		if nc != 0 {
			send(nc, "removeObserver:name:object:", a.delegate,
				nsString("NSApplicationDidChangeScreenParametersNotification"), objc.ID(0))
			send(nc, "removeObserver:name:object:", a.delegate,
				nsString("NSScreenColorSpaceDidChangeNotification"), objc.ID(0))
		}
	})
}

func (a *app) invalidateDisplayCache() {
	if a == nil {
		return
	}
	a.displayCache = displaySnapshot{}
}

func (a *app) refreshDisplayCache() bool {
	if a == nil {
		return false
	}
	fn := a.enumerateDisplays
	if fn == nil {
		fn = enumerateMacDisplays
	}
	displays, primaryH, byCGID := fn()
	if len(displays) == 0 || primaryH <= 0 {
		a.invalidateDisplayCache()
		return false
	}
	a.displayCache = displaySnapshot{
		valid:    true,
		primaryH: primaryH,
		displays: displays,
		byCGID:   byCGID,
	}
	return true
}

func (a *app) cachedDisplaysForCGID(cgID uint32) (displays []platform.DisplayInfo, primaryH float64, idx int) {
	if a == nil {
		return nil, 0, -1
	}
	refreshed := false
	if !a.displayCache.valid {
		refreshed = true
		if !a.refreshDisplayCache() {
			return nil, 0, -1
		}
	}
	if cgID == 0 {
		return a.displayCache.displays, a.displayCache.primaryH, -1
	}
	if hitIdx, hit := a.displayCache.byCGID[cgID]; hit {
		return a.displayCache.displays, a.displayCache.primaryH, hitIdx
	}
	if !refreshed && a.refreshDisplayCache() {
		if hitIdx, hit := a.displayCache.byCGID[cgID]; hit {
			return a.displayCache.displays, a.displayCache.primaryH, hitIdx
		}
		return a.displayCache.displays, a.displayCache.primaryH, -1
	}
	if !a.displayCache.valid {
		return nil, 0, -1
	}
	return a.displayCache.displays, a.displayCache.primaryH, -1
}

func (a *app) cachedDisplayIDForCGID(cgID uint32) string {
	if cgID == 0 {
		return ""
	}
	displays, _, idx := a.cachedDisplaysForCGID(cgID)
	if idx >= 0 && idx < len(displays) {
		return displays[idx].ID
	}
	return macScreenUUID(cgID)
}

func (w *window) displaysForScreen(screen objc.ID) (displays []platform.DisplayInfo, primaryH float64, idx int) {
	if w.app == nil {
		return queryMacDisplays(screen)
	}
	var cgID uint32
	if screen != 0 {
		withPool(func() {
			cgID, _ = macScreenNumber(screen)
		})
	}
	return w.app.cachedDisplaysForCGID(cgID)
}

func (w *window) displayIDForScreen(screen objc.ID) string {
	if screen == 0 {
		return ""
	}
	var cgID uint32
	var ok bool
	withPool(func() {
		cgID, ok = macScreenNumber(screen)
	})
	if !ok {
		return ""
	}
	if w.app == nil {
		return macScreenUUID(cgID)
	}
	return w.app.cachedDisplayIDForCGID(cgID)
}

func (w *window) hasRegularNSWindow() bool {
	return !w.closed && w.panel == nil && w.nsWindow != 0
}

// Displays implements platform.DisplayManager using NSScreen.
func (a *app) Displays() []platform.DisplayInfo {
	assertMain("Displays")
	if !a.refreshDisplayCache() {
		return nil
	}
	return slices.Clone(a.displayCache.displays)
}

// WatchDisplays implements platform.DisplayManager. Passing nil clears the
// callback while keeping the process-wide screen-parameter observer active.
func (a *app) WatchDisplays(changed func()) {
	assertMain("WatchDisplays")
	a.displaysChanged = changed
}

func (a *app) handleScreenParametersChanged() {
	a.invalidateDisplayCache()
	if a.shuttingDown {
		return
	}
	hasWatcher := a.displaysChanged != nil
	for _, w := range slices.Clone(a.windows) {
		if !w.live() || !w.hasRegularNSWindow() {
			continue
		}
		if hasWatcher {
			w.refreshDisplayOwnership(false)
		} else {
			w.queueDisplayOwnershipSync()
		}
	}
	if hasWatcher {
		a.displaysChanged()
	}
}

// DisplayID implements platform.WindowDisplay.
func (w *window) DisplayID() string {
	assertMain("Window.DisplayID")
	if w.closed || w.panel != nil {
		return ""
	}
	return w.lastDisplayID
}

func (w *window) resolveCurrentDisplayID() string {
	if !w.hasRegularNSWindow() {
		return ""
	}
	var s objc.ID
	withPool(func() {
		s = send(w.nsWindow, "screen")
	})
	if s != 0 {
		if id := w.displayIDForScreen(s); id != "" {
			return id
		}
	}
	if w.lastDisplayID == "" || (!w.hidden && !sendBool(w.nsWindow, "isMiniaturized")) {
		return ""
	}
	displays, _, _ := w.displaysForScreen(0)
	if displayIndexByID(displays, w.lastDisplayID) >= 0 {
		return w.lastDisplayID
	}
	return ""
}

func (w *window) refreshDisplayOwnership(notify bool) {
	if !w.hasRegularNSWindow() {
		return
	}
	nextID := w.resolveCurrentDisplayID()
	if nextID == w.lastDisplayID {
		return
	}
	w.lastDisplayID = nextID
	if !notify || !w.ready {
		return
	}
	if dh, ok := w.h.(platform.DisplayHandler); ok {
		dh.DisplayChanged(nextID)
	}
}

func (w *window) queueDisplayOwnershipSync() {
	if !w.live() || !w.hasRegularNSWindow() || w.app == nil || w.app.shuttingDown || w.displaySyncQueued {
		return
	}
	w.displaySyncQueued = true
	w.app.Post(w.flushDisplayOwnershipSync)
}

func (w *window) flushDisplayOwnershipSync() {
	if w == nil {
		return
	}
	w.displaySyncQueued = false
	if !w.live() || !w.hasRegularNSWindow() || w.app == nil || w.app.shuttingDown {
		return
	}
	w.refreshDisplayOwnership(true)
}

func (w *window) handleScreenChanged() {
	if !w.live() || w.panel != nil {
		return
	}
	w.pendingResetPrediction = true
	if w.isFullScreenTransition() || w.isInitializingGeometry() {
		return
	}
	if w.phase != phaseFullScreen {
		w.applySizeLimits()
	}
	w.refreshPlacement()
	w.queueDisplayOwnershipSync()
}

func (w *window) handleWindowMoved() {
	w.refreshAXFrames()
	w.invalidateWebIME()
	if !w.live() || w.panel != nil || !w.canEmitMovedCallback() {
		return
	}
	if sendBool(w.nsWindow, "isMiniaturized") {
		return
	}
	w.refreshPlacement()
	w.queueDisplayOwnershipSync()
	w.h.Moved()
}

func (w *window) frameInsets() platform.FrameInsets {
	if w.nsWindow == 0 {
		return platform.FrameInsets{}
	}
	var insets platform.FrameInsets
	withPool(func() {
		sample := nsRect{Size: nsSize{W: 200, H: 200}}
		outer := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"), sample)
		insets = macFrameInsets(outer, sample)
	})
	return insets
}

func (w *window) applyRestorePlacementBeforeShow(placementStr string, keepExistingPosition bool) {
	if w.closed || w.panel != nil || w.nsWindow == 0 {
		return
	}
	displays, primaryH, _ := w.displaysForScreen(0)
	insets := w.frameInsets()
	clamped := macResolveRestorePlacement(
		placementStr,
		float32(w.normalWidth), float32(w.normalHeight),
		float32(w.minWidth), float32(w.minHeight),
		float32(w.maxWidth), float32(w.maxHeight),
		insets, displays,
	)
	prevW, prevH := w.normalWidth, w.normalHeight
	if clamped.ContentWidth > 0 && clamped.ContentHeight > 0 {
		w.normalWidth = float64(clamped.ContentWidth)
		w.normalHeight = float64(clamped.ContentHeight)
	}
	withPool(func() {
		w.applySizeLimitsOnScreen(clamped.DisplayIndex)
		if clamped.HasPosition && primaryH > 0 {
			outerTopLeft := platform.Rect{
				X: clamped.X,
				Y: clamped.Y,
				W: clamped.ContentWidth + insets.Left + insets.Right,
				H: clamped.ContentHeight + insets.Top + insets.Bottom,
			}
			target := topLeftRectToAppKit(outerTopLeft, primaryH)
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), target, false)
			return
		}
		if keepExistingPosition {
			if math.Abs(w.normalWidth-prevW) > 0.5 || math.Abs(w.normalHeight-prevH) > 0.5 {
				curFrame := msgRect(w.nsWindow, sel("frame"))
				desired := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
					nsRect{Size: nsSize{W: w.normalWidth, H: w.normalHeight}})
				msgSetFrame(w.nsWindow, sel("setFrame:display:"), macFrameKeepingTopLeft(curFrame, desired.Size), false)
			}
			return
		}
		desired := msgRectToRect(w.nsWindow, sel("frameRectForContentRect:"),
			nsRect{Size: nsSize{W: w.normalWidth, H: w.normalHeight}})
		if target, ok := w.parentCenterTargetFrame(desired.Size); ok {
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), target, false)
			pinDiagnosticScreen(w.nsWindow)
			return
		}
		msgSetFrame(w.nsWindow, sel("setFrame:display:"), desired, false)
		send(w.nsWindow, "center")
		pinDiagnosticScreen(w.nsWindow)
	})
}

func (w *window) normalFrameForPlacement() (nsRect, bool) {
	if w.closed || w.panel != nil || w.nsWindow == 0 {
		return nsRect{}, false
	}
	if w.restoreFrame.valid {
		return w.restoreFrame.rect, true
	}
	if w.beforeFullScreenFrame.valid {
		return w.beforeFullScreenFrame.rect, true
	}
	if w.isGeomIdle() && !w.hidden && !sendBool(w.nsWindow, "isMiniaturized") {
		return msgRect(w.nsWindow, sel("frame")), true
	}
	return nsRect{}, false
}

func (w *window) refreshPlacement() {
	if w.hidden || w.isInitializingGeometry() || w.actsAsNativeSheet() {
		return
	}
	normFrame, ok := w.normalFrameForPlacement()
	if !ok {
		return
	}
	fromLiveNormal := w.isGeomIdle() && !w.restoreFrame.valid && !w.beforeFullScreenFrame.valid &&
		!w.hidden && !sendBool(w.nsWindow, "isMiniaturized")
	var winScreen objc.ID
	if fromLiveNormal {
		winScreen = send(w.nsWindow, "screen")
	}
	displays, primaryH, idx := w.displaysForScreen(winScreen)
	if len(displays) == 0 || primaryH <= 0 {
		return
	}
	outer := appKitRectToTopLeft(normFrame, primaryH)
	if next, ok := macResolveRefreshPlacementValue(outer, fromLiveNormal, w.placement, w.hasPlacement, idx, displays); ok {
		w.placement = next
		w.hasPlacement = true
	}
}

func (w *window) applyPendingAction() {
	if !w.live() || w.panel != nil || w.hidden || !w.isGeomIdle() {
		return
	}
	act := w.pendingAction
	w.pendingAction = pendingNone
	switch act {
	case pendingMaximize:
		w.applyDirectionalMaximized(true, optionalRect{})
	case pendingEnterFullScreen:
		w.SetFullScreen(true)
	}
}

func (w *window) shouldZoom(newFrame nsRect) bool {
	if w.closed || w.panel != nil {
		return true
	}
	if w.modalBlocked || w.actsAsNativeSheet() {
		return false
	}
	if w.isApplyingZoom() {
		curFrame := msgRect(w.nsWindow, sel("frame"))
		wantMax := !w.restoreFrame.valid
		return macCheckNativeZoomDirection(wantMax, curFrame, newFrame, w.applyingTarget.rect)
	}
	if !w.isGeomIdle() {
		return false
	}
	if !w.live() || w.hidden || !w.canMaximize() || sendBool(w.nsWindow, "isMiniaturized") || w.inFullScreen() {
		return false
	}
	wantMax := !w.restoreFrame.valid
	w.app.Post(func() {
		if w.live() && !w.hidden && w.isGeomIdle() && (!w.restoreFrame.valid) == wantMax {
			w.SetMaximized(wantMax)
		}
	})
	return false
}

func (w *window) didMiniaturize() {
	w.resetPointerState()
	w.detachNativeAttachmentsForTransition()
	w.syncOcclusion()
	w.updateTitleBar()
	w.reportStateIfChanged()
}

func (w *window) didDeminiaturize() {
	w.reconcileAttachmentTree()
	w.focusDeepestAttachedSheet()
	w.wakeForOcclusion()
	w.updateTitleBar()
	w.queueDisplayOwnershipSync()
	w.reportStateIfChanged()
}

func (w *window) willUseFullScreenContentSize(proposed nsSize) nsSize {
	if !w.closed && w.panel == nil {
		w.temporarilyRelaxMaxSize()
	}
	return proposed
}

func (w *window) willEnterFullScreen() {
	if !w.closed && w.panel == nil {
		if !w.beforeFullScreenFrame.valid {
			w.captureNormalSize()
			w.refreshPlacement()
			w.beforeFullScreenFrame = optionalRect{rect: msgRect(w.nsWindow, sel("frame")), valid: true}
		}
		w.temporarilyRelaxMaxSize()
	}
	w.phase = phaseEnteringFullScreen
	w.detachNativeAttachmentsForTransition()
	w.saveTitleBarMouseDown(0)
	w.updateTitleBar()
}

func (w *window) willExitFullScreen() {
	w.phase = phaseExitingFullScreen
	w.detachNativeAttachmentsForTransition()
	w.saveTitleBarMouseDown(0)
	w.updateTitleBar()
}

func (w *window) scheduleFullScreenExitTail(attempts int) {
	w.app.Post(func() { w.finishFullScreenExitTail(attempts) })
}

func (w *window) finishFullScreenExitTail(attempts int) {
	if !w.live() || w.phase != phaseRestoringAfterExit {
		return
	}
	if !w.inFullScreen() {
		w.finishFullScreenExit()
		return
	}
	if attempts > 0 {
		w.scheduleFullScreenExitTail(attempts - 1)
		return
	}
	w.phase = phaseFullScreen
	w.pendingAction = pendingNone
	w.syncAfterControlledGeometry(true)
	w.reconcileAttachmentTree()
}
