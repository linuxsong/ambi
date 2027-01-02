package core

import (
	"bytes"
	"errors"
	"image"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

const agentListableActionMask = semActActivate | semActToggle | semActFocus |
	semActSetValue | semActExpand | semActCollapse | semActContextMenu |
	semActSelect | semActDeselect

var (
	_ corebridge.AgentRuntime     = (*appBridgeHandle)(nil)
	_ corebridge.AgentWindow      = agentWindowHandle{}
	_ corebridge.HeadlessAgentExt = (*headlessCore)(nil)
)

// agentWindowHandle is an unexported zero-alloc value wrapper implementing
// corebridge.AgentWindow so public *core.Window carries no extra exported API.
type agentWindowHandle struct {
	win *Window
}

func (w *Window) agentWindow() corebridge.AgentWindow {
	if w == nil {
		return nil
	}
	return agentWindowHandle{win: w}
}

func windowAgentID(id uint64) string {
	return "w" + strconv.FormatUint(id, 10)
}

func agentCapName(capLevel uint8) string {
	switch capLevel {
	case corebridge.AgentCapRead:
		return "read"
	case corebridge.AgentCapInteract:
		return "interact"
	case corebridge.AgentCapMutate:
		return "mutate"
	case corebridge.AgentCapSensitive:
		return "sensitive"
	default:
		return "unknown"
	}
}

func (a *App) activeActionMeta(name string) *actionMeta {
	if a == nil || a.actions == nil || len(a.actions.active) == 0 {
		return nil
	}
	return a.actions.active[name]
}

func (a *App) extPostQueueLen() int {
	if a == nil {
		return 0
	}
	a.postMu.Lock()
	queued := len(a.extPosts.queue)
	a.postMu.Unlock()
	return queued
}

func decodeAgentActionCall(
	meta *actionMeta,
	rawArg []byte,
	decodeArg func(raw []byte, dst any) error,
) (ActionCall, *corebridge.AgentError) {
	if meta == nil {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no action",
		}
	}
	if meta.decode == nil {
		trimmed := bytes.TrimSpace(rawArg)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return nil, &corebridge.AgentError{
				Code:    corebridge.AgentErrBadRequest,
				Message: "action " + meta.name + " does not take an argument",
			}
		}
		return argCall{meta: meta}, nil
	}
	val, err := meta.decode(rawArg, decodeArg)
	if err != nil {
		return nil, &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: err.Error(),
		}
	}
	return argCall{meta: meta, arg: val}, nil
}

func mapActionHandlerError(err error) *corebridge.AgentError {
	if err == nil {
		return nil
	}
	if _, isArgErr := errors.AsType[actionArgError](err); errors.Is(err, ErrInvalidInput) || isArgErr {
		return &corebridge.AgentError{
			Code:    corebridge.AgentErrBadRequest,
			Message: err.Error(),
		}
	}
	return &corebridge.AgentError{
		Code:    corebridge.AgentErrFailed,
		Message: err.Error(),
	}
}

func (h *appBridgeHandle) AppName() string {
	if h == nil || h.app == nil {
		return platform.ProcessName(nil)
	}
	if name := h.app.Identity().Name; name != "" {
		return name
	}
	return platform.ProcessName(h.app.plat)
}

func (h *appBridgeHandle) AgentCapabilities() (maxCap, hiddenMaxCap uint8) {
	if h == nil || h.app == nil {
		return corebridge.AgentCapRead, corebridge.AgentCapRead
	}
	h.app.checkUIThread("AgentRuntime.AgentCapabilities")
	return mapCoreCapabilityToBridge(h.app.agentCfg.maxCap),
		mapCoreCapabilityToBridge(h.app.agentCfg.hiddenMaxCap)
}

func (h *appBridgeHandle) AgentWindows() []corebridge.AgentWindowInfo {
	if h == nil || h.app == nil {
		return nil
	}
	h.app.checkUIThread("AgentRuntime.AgentWindows")
	if !h.app.isAlive() || len(h.app.windows) == 0 {
		return nil
	}
	out := make([]corebridge.AgentWindowInfo, 0, len(h.app.windows))
	for _, win := range h.app.windows {
		if win == nil || win.closed {
			continue
		}
		out = append(out, win.agentWindowInfo())
	}
	return out
}

func (h *appBridgeHandle) AgentWindow(id string) corebridge.AgentWindow {
	if h == nil || h.app == nil {
		return nil
	}
	h.app.checkUIThread("AgentRuntime.AgentWindow")
	if !h.app.isAlive() {
		return nil
	}
	if id == "" {
		var fallback *Window
		for _, win := range h.app.windows {
			if win == nil || win.closed {
				continue
			}
			if win.hasPresentedFrame() {
				return win.agentWindow()
			}
			if fallback == nil {
				fallback = win
			}
		}
		return fallback.agentWindow()
	}
	for _, win := range h.app.windows {
		if win != nil && !win.closed && windowAgentID(win.id) == id {
			return win.agentWindow()
		}
	}
	return nil
}

func (h *appBridgeHandle) AgentAppModalBlocker() (blockerID string, blocked bool) {
	if h == nil || h.app == nil {
		return "", false
	}
	if mApp := h.app.activeAppModal(); mApp != nil {
		return windowAgentID(h.app.topmostModalTarget(mApp).id), true
	}
	return "", false
}

func (h *appBridgeHandle) AgentInvokeApp(
	action string,
	rawArg []byte,
	decodeArg func([]byte, any) error,
) corebridge.AgentExecResult {
	if h == nil || h.app == nil {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrFailed,
			Message: "application is closed",
		}}
	}
	app := h.app
	app.checkUIThread("AgentRuntime.AgentInvokeApp")
	if !app.canAcceptWindow() {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrFailed,
			Message: "application is closing",
		}}
	}
	if app.isEngineOrPhaseBusyForAgent() {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrFailed,
			Message: "application is busy",
		}}
	}
	meta := app.activeActionMeta(action)
	if meta == nil {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no action " + action,
		}}
	}
	needCap := mapCoreCapabilityToBridge(meta.cap)
	if needCap > mapCoreCapabilityToBridge(app.agentCfg.maxCap) {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDenied,
			Message: "requires capability " + agentCapName(needCap),
		}}
	}
	if blockerID, blocked := h.AgentAppModalBlocker(); blocked {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "application is blocked by modal window " + blockerID,
		}}
	}
	if app.hasUnownedModalFilePanel() {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrDisabled,
			Message: "application is blocked by modal file panel",
		}}
	}
	handler, ok := app.actionHandlers[meta.name]
	if !ok || !handler.valid() || handler.meta != meta {
		return corebridge.AgentExecResult{Err: &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no handler for action " + action,
		}}
	}
	call, aerr := decodeAgentActionCall(meta, rawArg, decodeArg)
	if aerr != nil {
		return corebridge.AgentExecResult{Err: aerr}
	}

	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)
	app.inputDispatchDepth++
	completed := false
	defer func() {
		app.inputDispatchDepth--
		if completed {
			app.flushOverflowStateWakes()
			app.flushDirtyCursors()
			return
		}
		wakeOnUnwindSafe(nil, app, false)
	}()

	cx := &Cx{
		app:       app,
		theme:     app.Theme(),
		layoutDir: app.LayoutDirection(),
		now:       time.Now(),
	}
	err := handler.run(cx, call.actionArg())
	completed = true
	if err != nil {
		return corebridge.AgentExecResult{
			Executed: true,
			Err:      mapActionHandlerError(err),
		}
	}
	return corebridge.AgentExecResult{NextGen: 0, Executed: true}
}

func (w *Window) hasPresentedFrame() bool {
	return w != nil && w.pipeline != nil && w.pipeline.hasEverPresented
}

func (w *Window) agentWindowInfo() corebridge.AgentWindowInfo {
	if w == nil {
		return corebridge.AgentWindowInfo{Closed: true}
	}
	var kind string
	switch w.meta.kind {
	case WindowKindDialog:
		kind = "dialog"
	case WindowKindUtility:
		kind = "utility"
	case WindowKindRegular:
	}
	var modal string
	switch w.meta.modality {
	case WindowModalityWindow:
		modal = "window"
	case WindowModalityApplication:
		modal = "application"
	case WindowModalityNone:
	}
	var parent string
	if !w.closed && w.meta.parent != nil && !w.meta.parent.closed {
		parent = windowAgentID(w.meta.parent.id)
	}
	return corebridge.AgentWindowInfo{
		InstanceID:   w.id,
		ID:           windowAgentID(w.id),
		Title:        w.meta.title,
		Kind:         kind,
		Hidden:       w.hidden,
		Parent:       parent,
		Modal:        modal,
		Closed:       w.closed,
		HasPresented: w.hasPresentedFrame(),
	}
}

func (w *Window) agentWaitState() corebridge.AgentWindowWaitState {
	if w == nil {
		return corebridge.AgentWindowWaitState{Closed: true}
	}
	state := corebridge.AgentWindowWaitState{
		Closed: w.closed,
		SemRev: w.lastSemRev,
	}
	if pipe := w.pipeline; pipe != nil {
		state.HasPresented = pipe.hasEverPresented
		state.Gen = pipe.frameGen
		state.PresentedGen = pipe.presentedGen
		if !w.closed && !pipe.producingFrame && pipe.presentedGen == pipe.frameGen && pipe.tree != nil && pipe.tree.sem.rev > state.SemRev {
			state.SemRev = pipe.tree.sem.rev
		}
	}
	if w.closed {
		return state
	}
	busy := w.isBusyForAgent()
	state.BusyTasks = w.pendingAsyncTaskCount()
	state.BusyForAgent = busy
	state.WaitersReady = !busy
	state.WaiterGated = busy || !state.HasPresented
	state.Stable = w.isQuiescentForAgent()
	return state
}

func (w *Window) agentFlushContinue() bool {
	return w != nil && !w.closed && w.app != nil && w.app.canAcceptWindow()
}

func (w *Window) drainAgentInputsAndWork(app *App) bool {
	if !w.agentFlushContinue() || !w.input.canDrainPendingInputs() {
		return w.agentFlushContinue()
	}
	w.drainPendingInputsAtSafeExit()
	if !w.agentFlushContinue() {
		return false
	}
	ok := w.drainAppWork()
	app.flushOverflowStateWakes()
	return ok && w.agentFlushContinue()
}

func (w *Window) flushDiscreteInputForAgent() {
	if !w.agentFlushContinue() || w.pipeline == nil || w.isBusyForAgent() {
		return
	}
	app := w.app
	pipe := w.pipeline
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)

	syncRealPresent := func(recoverWake bool) {
		if w.closed || w.host == nil || pipe.counters.Paints == w.host.seenPaints {
			return
		}
		w.host.presentDirty |= presentDirtyFrame
		if recoverWake {
			_ = callRecover(w.host.onNeedsFrame)
			return
		}
		w.host.onNeedsFrame()
	}

	app.frameTurnDepth++
	completed := false
	defer func() {
		app.frameTurnDepth--
		if completed {
			if !w.closed && w.host != nil && pipe.counters.Paints != w.host.seenPaints {
				w.host.presentDirty |= presentDirtyFrame
			}
			flushed := false
			defer func() {
				if !flushed {
					syncRealPresent(true)
				}
			}()
			app.flushOverflowStateWakes()
			app.flushDirtyCursors()
			flushed = true
			syncRealPresent(false)
			w.wakeIfNeedsNextFrame()
			return
		}
		syncRealPresent(true)
		wakeOnUnwindSafe(w, app, true)
	}()

	for range maxHeadlessSettleFrames {
		w.drainPendingInsets()
		if !w.agentFlushContinue() {
			break
		}
		drained := w.drainAppWork()
		app.flushOverflowStateWakes()
		if !drained || !w.agentFlushContinue() {
			break
		}
		if !w.drainAgentInputsAndWork(app) {
			break
		}
		needFrame := pipe.hasFrameWork()
		hasPost := w.input.dispatchDepth == 0 && pipe.lifecycle.hasPostEvents()
		if needFrame || hasPost {
			pipe.runBatchedFrameWork(app, needFrame)
			if !w.agentFlushContinue() {
				break
			}
		}
		if w.pendingInsets == nil &&
			!app.hasPendingPostWork() &&
			!w.input.canDrainPendingInputs() &&
			!pipe.hasFrameWork() &&
			!(w.input.dispatchDepth == 0 && pipe.lifecycle.hasPostEvents()) {
			break
		}
	}
	completed = true
}

func (w *Window) noElementMessage(id string) string {
	if id == "" {
		return "missing element id"
	}
	return "no element " + id
}

func (w *Window) observeForAgent(redactPrivate bool, maxActionCap uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
	tree, aerr := w.windowAgentPresentedTree()
	if aerr != nil {
		return corebridge.AgentObserveSnapshot{}, aerr
	}
	rawTree := w.presentedSemTree(tree)
	if rawTree == nil || rawTree.root == nil {
		return corebridge.AgentObserveSnapshot{}, &corebridge.AgentError{
			Code:    corebridge.AgentErrNotFound,
			Message: "no presented window",
		}
	}
	srcTree := rawTree
	if redactPrivate {
		srcTree = rawTree.Redacted()
	}
	var activeActions map[string]*actionMeta
	if w.app != nil && w.app.actions != nil {
		activeActions = w.app.actions.active
	}
	var focusID string
	rootSnap := projectSemNodeForAgent(srcTree.root, rawTree.root, rawTree.byID, activeActions, maxActionCap, &focusID)
	return corebridge.AgentObserveSnapshot{
		Window:    windowAgentID(w.id),
		Rev:       rawTree.Rev(),
		Frame:     w.pipeline.presentedGen,
		Focus:     focusID,
		BusyTasks: w.pendingAsyncTaskCount(),
		Tree:      rootSnap,
	}, nil
}

func projectSemNodeForAgent(
	sn *semNode,
	raw *semNode,
	rawByID map[string]*semNode,
	activeActions map[string]*actionMeta,
	maxActionCap uint8,
	focusID *string,
) *corebridge.AgentNodeSnapshot {
	if sn == nil {
		return nil
	}
	focused := sn.flags&semFlagFocused != 0
	if focused && sn.id != "" && *focusID == "" {
		*focusID = sn.id
	}
	checked, mixed := projectCheckedState(sn.checked)
	snap := &corebridge.AgentNodeSnapshot{
		ID:              sn.id,
		Role:            string(sn.role),
		Label:           sn.label,
		Value:           sn.value,
		ValueText:       sn.valueText,
		Description:     sn.description,
		Placeholder:     sn.placeholder,
		Bounds:          [4]float32{sn.bounds.X, sn.bounds.Y, sn.bounds.Width, sn.bounds.Height},
		Checked:         checked,
		Mixed:           mixed,
		HasPopup:        sn.hasPopup.String(),
		Multiselectable: sn.flags&semFlagMultiselectable != 0,
		Disabled:        sn.flags&semFlagDisabled != 0,
		ReadOnly:        sn.flags&semFlagReadOnly != 0,
		Required:        sn.flags&semFlagRequired != 0,
		Invalid:         sn.flags&semFlagInvalid != 0,
		Orientation:     sn.orientation.String(),
		SortDirection:   sn.sortDirection.String(),
		Live:            sn.live.String(),
		LiveAtomic:      sn.flags&semFlagLiveAtomic != 0,
		Focused:         focused,
		Selected:        sn.flags&semFlagSelected != 0,
		Secure:          sn.flags&semFlagSecure != 0,
		Modal:           sn.flags&semFlagModal != 0,
		Busy:            sn.flags&semFlagBusy != 0,
		Private:         sn.flags&semFlagPrivate != 0,
		Actions:         collectAgentNodeActions(sn, activeActions, maxActionCap),
	}
	if sn.present&semHasExpanded != 0 {
		expanded := sn.flags&semFlagExpandedVal != 0
		snap.Expanded = &expanded
	}
	projectSemNodeRareFields(snap, sn)
	projectSemNodeRelations(raw, rawByID, snap)
	if len(sn.children) > 0 {
		snap.Children = make([]*corebridge.AgentNodeSnapshot, 0, len(sn.children))
		for idx, child := range sn.children {
			var rawChild *semNode
			if raw != nil && idx < len(raw.children) {
				rawChild = raw.children[idx]
			}
			if childSnap := projectSemNodeForAgent(child, rawChild, rawByID, activeActions, maxActionCap, focusID); childSnap != nil {
				snap.Children = append(snap.Children, childSnap)
			}
		}
	}
	return snap
}

func projectCheckedState(state TriState) (*bool, bool) {
	switch state {
	case TriStateFalse:
		val := false
		return &val, false
	case TriStateTrue:
		val := true
		return &val, false
	case TriStateMixed:
		val := false
		return &val, true
	default:
		return nil, false
	}
}

func intPtrCopy(val int) *int {
	copyVal := val
	return &copyVal
}

func projectSemNodeRareFields(snap *corebridge.AgentNodeSnapshot, sn *semNode) {
	rare := sn.rare
	if rare == nil {
		return
	}
	if sn.present&semHasRange != 0 {
		minVal := rare.minVal
		maxVal := rare.maxVal
		snap.Min = &minVal
		snap.Max = &maxVal
	}
	if sn.present&semHasCount != 0 {
		snap.Count = intPtrCopy(rare.count)
	}
	if sn.present&semHasRowCount != 0 {
		snap.RowCount = intPtrCopy(rare.rowCount)
	}
	if sn.present&semHasColumnCount != 0 {
		snap.ColumnCount = intPtrCopy(rare.columnCount)
	}
	if sn.present&semHasRowIndex != 0 {
		snap.RowIndex = intPtrCopy(rare.rowIndex)
	}
	if sn.present&semHasColumnIndex != 0 {
		snap.ColumnIndex = intPtrCopy(rare.columnIndex)
	}
	if sn.present&semHasIndex != 0 {
		snap.Index = intPtrCopy(rare.index)
	}
	snap.Level = rare.level
	if rare.hasOptions {
		if len(rare.options) == 0 {
			snap.Options = []string{}
		} else {
			snap.Options = slices.Clone(rare.options)
		}
	}
	if len(rare.inlineSemantics) > 0 {
		spans := make([]corebridge.AgentInlineSemanticSpan, len(rare.inlineSemantics))
		for idx, sp := range rare.inlineSemantics {
			spans[idx] = corebridge.AgentInlineSemanticSpan{
				Start: sp.Start,
				End:   sp.End,
				Role:  sp.Role.String(),
			}
		}
		snap.InlineSemantics = spans
	}
}

func collectAgentNodeActions(
	sn *semNode,
	activeActions map[string]*actionMeta,
	maxActionCap uint8,
) []string {
	var actions []string
	listable := semVisibleActionMask(sn.actionMask) & agentListableActionMask
	if listable != 0 {
		for bit, name := range semActionNames {
			if listable&(1<<bit) != 0 {
				actions = append(actions, name)
			}
		}
	}
	if sn.rare == nil || len(sn.rare.namedActions) == 0 || len(activeActions) == 0 {
		return actions
	}
	var named []string
	for _, meta := range sn.rare.namedActions {
		if activeActions[meta.name] != meta {
			continue
		}
		if mapCoreCapabilityToBridge(meta.cap) <= maxActionCap {
			named = append(named, meta.name)
		}
	}
	if len(named) == 0 {
		return actions
	}
	slices.Sort(named)
	named = slices.Compact(named)
	for _, name := range named {
		if !slices.Contains(actions, name) {
			actions = append(actions, name)
		}
	}
	return actions
}

func (w *Window) screenshotForAgent(redactPrivate bool, done func(img *image.RGBA, err *corebridge.AgentError)) {
	if done == nil {
		return
	}
	img, err := w.screenshot(redactPrivate)
	if err == nil {
		done(img, nil)
		return
	}
	code := corebridge.AgentErrFailed
	if errors.Is(err, errHeadlessClosed) || errors.Is(err, errNoPresentedFrame) {
		code = corebridge.AgentErrNotFound
	}
	done(nil, &corebridge.AgentError{
		Code:    code,
		Message: err.Error(),
	})
}

func (h agentWindowHandle) Info() corebridge.AgentWindowInfo {
	return h.win.agentWindowInfo()
}

func (h agentWindowHandle) WaitState() corebridge.AgentWindowWaitState {
	return h.win.agentWaitState()
}

func (h agentWindowHandle) FlushDiscreteInput() {
	if h.win != nil {
		h.win.flushDiscreteInputForAgent()
	}
}

func (h agentWindowHandle) Observe(redactPrivate bool, maxActionCap uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
	return h.win.observeForAgent(redactPrivate, maxActionCap)
}

func (h agentWindowHandle) NoElementMessage(id string) string {
	return h.win.noElementMessage(id)
}

func (h agentWindowHandle) BusyActRequiredCap(rev uint64, target, op string) uint8 {
	return h.win.busyActRequiredCap(rev, target, op)
}

func (h agentWindowHandle) Act(req corebridge.AgentActRequest) corebridge.AgentExecResult {
	return h.win.actForAgent(req)
}

func (h agentWindowHandle) Invoke(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
	return h.win.invokeForAgent(req)
}

func (h agentWindowHandle) Screenshot(redactPrivate bool, done func(img *image.RGBA, err *corebridge.AgentError)) {
	h.win.screenshotForAgent(redactPrivate, done)
}

func (hc *headlessCore) IsUIThread() bool {
	return hc != nil && hc.app != nil && hc.app.isSameGoroutineAsCreator()
}

func (hc *headlessCore) AppCanAttach() bool {
	return hc != nil && hc.app != nil && hc.app.canAcceptWindow()
}

func (hc *headlessCore) CanPumpInline() bool {
	if !hc.IsUIThread() {
		return false
	}
	return hc.app.canPumpCooperativeInline()
}

func (hc *headlessCore) ExtWakeCh() <-chan struct{} {
	if hc == nil || hc.app == nil {
		return nil
	}
	return hc.app.extWakeCh
}

func (hc *headlessCore) AfterCloseFinalize(fn func()) {
	if fn == nil {
		return
	}
	if hc != nil && hc.win != nil && hc.win.pipeline != nil && hc.win.pipeline.lifecycle.drainingUnmounts {
		hc.win.pipeline.lifecycle.onUnmountBatchDone = append(
			hc.win.pipeline.lifecycle.onUnmountBatchDone,
			func(bool) { fn() },
		)
		return
	}
	fn()
}

func (hc *headlessCore) PumpAppOnce() (progressed bool) {
	if !hc.CanPumpInline() {
		return false
	}
	app := hc.app
	tok := pushActiveUIApp(app)
	defer popActiveUIApp(tok)

	if app.drainPendingAppQueuesForPump() {
		progressed = true
	}
	if !app.canAcceptWindow() {
		return progressed
	}
	for _, win := range slices.Clone(app.windows) {
		if !app.canAcceptWindow() {
			break
		}
		if win == nil || win.closed {
			continue
		}
		if win.pumpWindowOnceForAgent(app) {
			progressed = true
		}
	}
	if app.canAcceptWindow() && app.drainPendingAppQueuesForPump() {
		progressed = true
	}
	if app.canAcceptWindow() {
		app.flushDirtyCursors()
	}
	return progressed
}

func (a *App) drainPendingAppQueuesForPump() (progressed bool) {
	if a.hasPendingExternalPostOrDraining() {
		a.drainExternalPosts()
		progressed = true
		if !a.canAcceptWindow() {
			return progressed
		}
	}
	if a.hasPendingPostWork() {
		a.drainPost()
		progressed = true
	}
	return progressed
}

func (w *Window) pumpWindowOnceForAgent(app *App) (progressed bool) {
	if w.pendingInsets != nil {
		w.drainPendingInsets()
		progressed = true
		if !w.agentFlushContinue() {
			return progressed
		}
	}
	if !w.timers.draining && w.hasDueOrPendingTimerWork() {
		budgets := defaultTurnTimerBudgets()
		now := w.currentNow()
		hitMask := w.drainPendingDeferredTimerWork(now, &budgets)
		if hitMask == 0 && !w.closed && app.isAlive() && w.hasDueTimersNow() {
			_ = w.drainDueTimers(now, &budgets)
		}
		_ = w.drainAppWork()
		app.flushOverflowStateWakes()
		progressed = true
		if !w.agentFlushContinue() {
			return progressed
		}
	}
	pipe := w.pipeline
	if pipe != nil {
		// Exclude wall-clock continuous-animation-only frames so cooperative pumping never spins.
		needFrame := pipe.hasFrameWork() || (pipe.manualClock && pipe.needsAnimationFrame())
		hasPost := w.input.dispatchDepth == 0 && pipe.lifecycle.hasPostEvents()
		if needFrame || hasPost {
			w.runPumpFrameStep(app, pipe, needFrame)
			progressed = true
			if !w.agentFlushContinue() {
				return progressed
			}
		}
	}
	if w.input.canDrainPendingInputs() {
		w.drainPendingInputsAtSafeExit()
		progressed = true
		if !w.agentFlushContinue() {
			return progressed
		}
	}
	if w.pendingInsets != nil {
		w.drainPendingInsets()
		progressed = true
	}
	return progressed
}

func (w *Window) runPumpFrameStep(app *App, pipe *framePipeline, needFrame bool) {
	app.frameTurnDepth++
	completed := false
	defer func() {
		app.frameTurnDepth--
		if completed {
			app.flushOverflowStateWakes()
			w.wakeIfNeedsNextFrame()
			return
		}
		wakeOnUnwindSafe(w, app, false)
	}()
	pipe.runBatchedFrameWork(app, needFrame)
	completed = true
}
