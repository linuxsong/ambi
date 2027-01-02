//go:build js && wasm

package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/webglyph"
)

const hostGlobalName = "__ambiPlatformHost"

const (
	platIdle uint32 = iota
	platRunning
	platClosing
	platClosed
)

var (
	errAlreadyRunning = errors.New("platform/web: platform already running or closed")
	errNotRunning     = errors.New("platform/web: platform is not running")
	errNilHandler     = errors.New("platform/web: nil window handler")
)

type geomState struct {
	width      float32
	height     float32
	scale      float32
	physW      int
	physH      int
	focused    bool
	docVisible bool
}

type pendingRAFEvent struct {
	fired  bool
	ticket uint64
	tsMs   float64
}

type inboundKind uint8

const (
	inboundControl inboundKind = iota + 1
	inboundPaste
	inboundHostEvent
)

type inboundItem struct {
	kind     inboundKind
	batch    []byte
	paste    webPasteMsg
	hostEv   webHostWireEvent
	estBytes int
}

// Platform implements platform.Platform, platform.FatalMessageBox,
// platform.DisplayManager, platform.SystemPreferencesSource,
// platform.LocaleSource, platform.LocaleWatcher,
// platform.LocaleDatePreferences, platform.LocaleNumberPreferences,
// platform.Clipboard, platform.StreamFileDialogs, platform.Launcher,
// platform.LauncherFileSupport, platform.ShellFiles, and
// platform.ShellFileSupport on top of the Worker-side frozen
// globalThis.__ambiPlatformHost bridge.
type Platform struct {
	// Lifecycle state (SSOT row 1).
	state         atomic.Uint32
	quitRequested atomic.Bool
	fatalShown    atomic.Bool
	outbound      platform.OutboundBarrier

	// Host bridge and resident JS callbacks (SSOT row 10).
	host          js.Value
	perf          js.Value
	jsFuncs       []js.Func
	liveFuncCnt   atomic.Int32
	u8Ctor        js.Value
	u8Clamped     js.Value
	glyphProvider *jsWebGlyphProvider

	// Queues and wakeup channel (SSOT rows 5 & 6).
	mu             sync.Mutex
	postQueue      []func()
	inQueue        []inboundItem
	hostQueueCount int
	hostQueueBytes int
	pendingRAF     pendingRAFEvent
	wakeup         chan struct{}

	// Single-window state and latest host geometry (UI thread only).
	win           *Window
	winCreated    bool
	latestGeom    geomState
	recoveryEpoch uint32

	// Preferences, locale, display, clipboard, file dialogs, agent sessions, and application handler.
	prefs             webPrefsState
	locale            webLocaleState
	display           webDisplayState
	clip              webClipboardState
	files             webFileState
	agent             webAgentState
	agentHandlerBound bool
	appHandler        platform.AppHandler
}

var (
	_ platform.Platform                = (*Platform)(nil)
	_ platform.FatalMessageBox         = (*Platform)(nil)
	_ platform.DisplayManager          = (*Platform)(nil)
	_ platform.SystemPreferencesSource = (*Platform)(nil)
	_ platform.LocaleSource            = (*Platform)(nil)
	_ platform.LocaleWatcher           = (*Platform)(nil)
	_ platform.LocaleDatePreferences   = (*Platform)(nil)
	_ platform.LocaleNumberPreferences = (*Platform)(nil)
	_ platform.Clipboard               = (*Platform)(nil)
	_ platform.AsyncClipboard          = (*Platform)(nil)
	_ platform.StreamFileDialogs       = (*Platform)(nil)
	_ platform.Launcher                = (*Platform)(nil)
	_ platform.LauncherFileSupport     = (*Platform)(nil)
	_ platform.ShellFiles              = (*Platform)(nil)
	_ platform.ShellFileSupport        = (*Platform)(nil)
)

// New constructs a Web Platform bound to globalThis.__ambiPlatformHost.
func New() *Platform {
	return newWithHost(js.Global().Get(hostGlobalName))
}

func newWithHost(host js.Value) *Platform {
	p := &Platform{
		host:      host,
		perf:      js.Global().Get("performance"),
		u8Ctor:    js.Global().Get("Uint8Array"),
		u8Clamped: js.Global().Get("Uint8ClampedArray"),
		wakeup:    make(chan struct{}, 1),
		latestGeom: geomState{
			width:      1,
			height:     1,
			scale:      1,
			physW:      1,
			physH:      1,
			docVisible: true,
		},
		prefs: newWebPrefsState(),
		clip:  newWebClipboardState(),
	}
	p.initFileBridge()
	p.initAgentBridge()
	p.glyphProvider = newJSWebGlyphProvider(host, &p.state)
	return p
}

// WebGlyphProvider returns the stable Worker-backed glyph provider. Archived
// text epochs may retain it until Platform teardown; later calls then reject.
func (p *Platform) WebGlyphProvider() webglyph.Provider {
	if p == nil {
		return nil
	}
	return p.glyphProvider
}

func (p *Platform) workerNowEpochMs() float64 {
	if !isHostObject(p.perf) {
		return 0
	}
	origin := jsNumProp(p.perf, "timeOrigin")
	nowFn := p.perf.Get("now")
	if origin <= 0 || math.IsNaN(origin) || math.IsInf(origin, 0) || nowFn.Type() != js.TypeFunction {
		return 0
	}
	cur := p.perf.Call("now").Float()
	epoch := origin + cur
	if math.IsNaN(epoch) || math.IsInf(epoch, 0) || epoch <= 0 {
		return 0
	}
	return epoch
}

func (p *Platform) inputEventTime(tsMs float64) time.Time {
	if !platform.MeasureInputTime || tsMs <= 0 || math.IsNaN(tsMs) || math.IsInf(tsMs, 0) {
		return time.Time{}
	}
	nowEpoch := p.workerNowEpochMs()
	if nowEpoch <= 0 {
		return time.Time{}
	}
	diffMs := nowEpoch - tsMs
	if math.IsNaN(diffMs) || math.IsInf(diffMs, 0) || diffMs < -2 || diffMs > 60000 {
		return time.Time{}
	}
	return platform.EventTimeFromAge(time.Now(), time.Duration(diffMs*float64(time.Millisecond)))
}

// LiveJSFuncs returns the number of active resident js.Func callbacks held by p.
func (p *Platform) LiveJSFuncs() int {
	if p == nil {
		return 0
	}
	return int(p.liveFuncCnt.Load())
}

// Run starts the event loop on the calling goroutine, invokes ready once the
// host callbacks are attached (unless Quit or ShowFatalMessage already ran),
// and cleans up deterministically when exiting.
func (p *Platform) Run(ready func()) error {
	if p == nil {
		return errNotRunning
	}
	if !p.state.CompareAndSwap(platIdle, platRunning) {
		return errAlreadyRunning
	}

	normalExit := false
	defer func() {
		if !normalExit {
			p.minimalTeardownOnFatal()
		}
	}()

	if !isHostObject(p.host) || p.host.Get("attach").Type() != js.TypeFunction {
		p.teardown()
		normalExit = true
		return fmt.Errorf("platform/web: %s is not registered", hostGlobalName)
	}

	p.applyInitialState()
	p.installJSFuncs()
	p.callHostSafe("setClipboardHandler", p.jsFuncs[2])
	p.callHostSafe("setFileHandler", p.jsFuncs[3])
	p.callHostSafe("setHostHandler", p.jsFuncs[5])
	if p.hasAgentHandler() {
		p.bindAgentHandlerIfRunning()
	}
	p.host.Call("attach", p.jsFuncs[0], p.jsFuncs[1])

	if !p.fatalShown.Load() && !p.quitRequested.Load() && ready != nil {
		ready()
	}

	for !p.quitRequested.Load() {
		if p.dispatchOnce() {
			continue
		}
		<-p.wakeup
	}
	p.teardown()
	normalExit = true
	return nil
}

func (p *Platform) teardown() {
	p.state.Store(platClosing)
	p.outbound.BeginShutdown()
	p.agent.closeAll()
	p.files.abortAllIO(platform.ErrCanceled)

	if w := p.win; w != nil && !w.closed {
		w.Close()
	}
	p.prefs.clearWatchers()
	p.locale.clearWatchers()
	p.display.clearWatcher()
	canceledReads := p.clip.beginTeardown()
	for _, done := range canceledReads {
		done(platform.ClipboardData{}, platform.ErrCanceled)
	}
	fileDeliveries, remoteResults, openHandles := p.files.drainForTeardown()
	p.files.releaseTeardownRemoteDialogs(remoteResults)
	for _, h := range openHandles {
		_ = h.Close()
	}
	for _, d := range fileDeliveries {
		p.invokeFileDelivery(d, true)
	}
	p.outbound.DrainOnShutdown(nil)
	p.clearQueues()
	p.callHostSafe("dispose")
	p.releaseJSFuncs()

	p.state.Store(platClosed)
}

func (p *Platform) minimalTeardownOnFatal() {
	p.outbound.Abort()
	p.state.Store(platClosing)
	p.quitRequested.Store(true)
	p.agent.closeAll()
	p.files.abortAllIO(platform.ErrCanceled)
	p.prefs.clearWatchers()
	p.locale.clearWatchers()
	p.display.clearWatcher()
	p.clip.abortOnFatal()
	_, remoteResults, openHandles := p.files.drainForTeardown()
	p.files.releaseTeardownRemoteDialogs(remoteResults)
	for _, h := range openHandles {
		_ = h.Close()
	}
	p.clearQueues()
	p.callHostSafe("dispose")
	p.releaseJSFuncs()
	p.state.Store(platClosed)
}

func isHostObject(v js.Value) bool {
	return v.Type() == js.TypeObject && !v.IsNull()
}

func (p *Platform) clearQueues() {
	// Lock order: p.mu -> p.outbound.mu (leaf lock).
	p.mu.Lock()
	p.postQueue = nil
	p.inQueue = nil
	p.hostQueueCount = 0
	p.hostQueueBytes = 0
	p.pendingRAF = pendingRAFEvent{}
	p.clip.clearQueuesLocked()
	p.outbound.MarkDead()
	p.mu.Unlock()
}

func (p *Platform) installJSFuncs() {
	onMessage := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSMessage(args)
	})
	onRAF := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSRAF(args)
	})
	onClipboard := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSClipboard(args)
	})
	onFile := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSFile(args)
	})
	onAgent := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSAgent(args)
	})
	onHost := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSHost(args)
	})
	p.mu.Lock()
	p.jsFuncs = []js.Func{onMessage, onRAF, onClipboard, onFile, onAgent, onHost}
	p.mu.Unlock()
	p.liveFuncCnt.Store(int32(len(p.jsFuncs)))
}

func (p *Platform) releaseJSFuncs() {
	p.mu.Lock()
	funcs := p.jsFuncs
	p.jsFuncs = nil
	p.agentHandlerBound = false
	p.mu.Unlock()
	for _, fn := range funcs {
		fn.Release()
	}
	p.liveFuncCnt.Store(0)
}

func (p *Platform) callHostSafe(method string, args ...any) {
	defer func() {
		_ = recover()
	}()
	if !isHostObject(p.host) {
		return
	}
	fn := p.host.Get(method)
	if fn.Type() != js.TypeFunction {
		return
	}
	p.host.Call(method, args...)
}

func (p *Platform) applyInitialState() {
	initFn := p.host.Get("initialState")
	if initFn.Type() != js.TypeFunction {
		return
	}
	st := p.host.Call("initialState")
	if !isHostObject(st) {
		return
	}
	w := float32(jsNumProp(st, "width"))
	h := float32(jsNumProp(st, "height"))
	scale := float32(jsNumProp(st, "scale"))
	physW := jsUintProp(st, "physWidth")
	physH := jsUintProp(st, "physHeight")
	if validResizeValues(w, h, scale, physW, physH) {
		p.latestGeom.width = w
		p.latestGeom.height = h
		p.latestGeom.scale = scale
		p.latestGeom.physW = int(physW)
		p.latestGeom.physH = int(physH)
	}
	p.latestGeom.focused = jsBoolProp(st, "focused", false)
	p.latestGeom.docVisible = jsBoolProp(st, "docVisible", true)
	prefsPacket, _ := p.parseJSBytesOpt(st.Get("prefsPacket"), SystemPrefsPayloadSize)
	p.prefs.applyInitial(
		jsBoolProp(st, "dark", false),
		jsBoolProp(st, "reducedMotion", false),
		prefsPacket,
	)
	if localePacket, ok := p.parseJSBytesOpt(st.Get("localePacket"), MaxLocalePayloadBytes); ok {
		p.locale.applyInitial(localePacket)
	}
	if displayPacket, ok := p.parseJSBytesOpt(st.Get("displayPacket"), DisplayPayloadSize); ok {
		p.display.applyInitial(displayPacket)
	}
}

func jsNumProp(v js.Value, key string) float64 {
	prop := v.Get(key)
	if prop.Type() != js.TypeNumber {
		return 0
	}
	return prop.Float()
}

func jsUintProp(v js.Value, key string) uint32 {
	n := jsNumProp(v, key)
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxUint32 {
		return 0
	}
	return uint32(math.Trunc(n))
}

func jsBoolProp(v js.Value, key string, fallback bool) bool {
	prop := v.Get(key)
	if prop.Type() != js.TypeBoolean {
		return fallback
	}
	return prop.Bool()
}

func (p *Platform) isUint8View(v js.Value) bool {
	if p.u8Ctor.Type() == js.TypeFunction && v.InstanceOf(p.u8Ctor) {
		return true
	}
	return p.u8Clamped.Type() == js.TypeFunction && v.InstanceOf(p.u8Clamped)
}

func (p *Platform) handleJSMessage(args []js.Value) any {
	if p.state.Load() != platRunning || p.quitRequested.Load() {
		return nil
	}
	if len(args) < 1 || !isHostObject(args[0]) {
		return nil
	}
	v := args[0]
	if !p.isUint8View(v) {
		return nil
	}
	blVal := v.Get("byteLength")
	if blVal.Type() != js.TypeNumber {
		return nil
	}
	bl := blVal.Float()
	if math.IsNaN(bl) || math.IsInf(bl, 0) || bl < 1 || bl > MaxControlBatchBytes || math.Trunc(bl) != bl {
		return nil
	}
	n := int(bl)
	buf := make([]byte, n)
	if copied := js.CopyBytesToGo(buf, v); copied != n {
		return nil
	}

	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() {
		p.inQueue = append(p.inQueue, inboundItem{kind: inboundControl, batch: buf})
	}
	p.mu.Unlock()
	p.signalWakeup()
	return nil
}

func (p *Platform) handleJSRAF(args []js.Value) any {
	if p.state.Load() != platRunning || p.quitRequested.Load() {
		return nil
	}
	if len(args) < 2 || args[0].Type() != js.TypeNumber || args[1].Type() != js.TypeNumber {
		return nil
	}
	rawTicket := args[0].Float()
	tsMs := args[1].Float()
	if math.IsNaN(rawTicket) || math.IsInf(rawTicket, 0) || rawTicket < 0 || math.Trunc(rawTicket) != rawTicket {
		return nil
	}

	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() {
		p.pendingRAF = pendingRAFEvent{
			fired:  true,
			ticket: uint64(rawTicket),
			tsMs:   tsMs,
		}
	}
	p.mu.Unlock()
	p.signalWakeup()
	return nil
}

func (p *Platform) signalWakeup() {
	select {
	case p.wakeup <- struct{}{}:
	default:
	}
}

func (p *Platform) dispatchOnce() bool {
	if res, ok := p.files.popDialogResult(); ok {
		p.resetClipResultBurst()
		if d, matched := p.files.settleDialogResult(res); matched {
			p.invokeFileDelivery(d, p.quitRequested.Load())
		}
		return true
	}
	if res, ok := p.popClipResultWithinBudget(); ok {
		p.applyClipResult(res)
		return true
	}
	if item, ok := p.popInbound(); ok {
		p.resetClipResultBurst()
		switch item.kind {
		case inboundPaste:
			if w := p.win; w != nil && !w.closed {
				w.handlePaste(item.paste)
			}
		case inboundHostEvent:
			if w := p.win; w != nil && !w.closed {
				w.handleHostEvent(item.hostEv)
			}
		default:
			p.handleInboundBatch(item.batch)
		}
		return true
	}
	if fn, ok := p.popPosted(); ok {
		p.resetClipResultBurst()
		fn()
		return true
	}
	if ev, ok := p.takePendingRAF(); ok {
		p.resetClipResultBurst()
		p.handleRAF(ev.ticket, ev.tsMs)
		return true
	}
	if res, ok := p.popClipResultFallback(); ok {
		p.applyClipResult(res)
		return true
	}
	return false
}

func (p *Platform) resetClipResultBurst() {
	p.mu.Lock()
	p.clip.clipResultBurst = 0
	p.mu.Unlock()
}

func (p *Platform) popClipResultWithinBudget() (webClipResult, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.clip.clipResults) == 0 || p.clip.clipResultBurst >= maxClipResultBurst {
		return webClipResult{}, false
	}
	res, ok := p.clip.popClipResultLocked()
	if ok {
		p.clip.clipResultBurst++
	}
	return res, ok
}

func (p *Platform) popClipResultFallback() (webClipResult, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	res, ok := p.clip.popClipResultLocked()
	p.clip.clipResultBurst = 0
	return res, ok
}

func (p *Platform) popInbound() (inboundItem, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.inQueue) == 0 {
		return inboundItem{}, false
	}
	item := p.inQueue[0]
	p.inQueue[0] = inboundItem{}
	p.inQueue = p.inQueue[1:]
	if len(p.inQueue) == 0 {
		p.inQueue = nil
	}
	switch item.kind {
	case inboundPaste:
		p.clip.notePasteDequeuedLocked(item.estBytes)
	case inboundHostEvent:
		p.hostQueueCount--
		p.hostQueueBytes -= item.estBytes
		if p.hostQueueCount < 0 {
			p.hostQueueCount = 0
		}
		if p.hostQueueBytes < 0 {
			p.hostQueueBytes = 0
		}
	default:
	}
	return item, true
}

func (p *Platform) popPosted() (func(), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.postQueue) == 0 {
		return nil, false
	}
	fn := p.postQueue[0]
	p.postQueue[0] = nil
	p.postQueue = p.postQueue[1:]
	if len(p.postQueue) == 0 {
		p.postQueue = nil
	}
	return fn, true
}

func (p *Platform) takePendingRAF() (pendingRAFEvent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.pendingRAF.fired {
		return pendingRAFEvent{}, false
	}
	ev := p.pendingRAF
	p.pendingRAF = pendingRAFEvent{}
	return ev, true
}

func (p *Platform) handleInboundBatch(batch []byte) {
	msgs, err := DecodeControlBatch(batch)
	if err != nil {
		return
	}
	for i := range msgs {
		if p.quitRequested.Load() {
			return
		}
		p.applyControlMessage(msgs[i])
	}
}

func (p *Platform) applyControlMessage(msg ControlMessage) {
	switch msg.Type {
	case MsgResize:
		p.applyResize(msg)
	case MsgPointer:
		if w := p.win; w != nil && !w.closed {
			w.handlePointer(msg)
		}
	case MsgScroll:
		if w := p.win; w != nil && !w.closed {
			w.handleScroll(msg)
		}
	case MsgKey:
		if w := p.win; w != nil && !w.closed {
			w.handleKey(msg)
		}
	case MsgTextPreedit:
		if w := p.win; w != nil && !w.closed {
			w.handleTextPreedit(msg)
		}
	case MsgTextCommit:
		if w := p.win; w != nil && !w.closed {
			w.handleTextCommit(msg)
		}
	case MsgFocus:
		p.latestGeom.focused = msg.Focused
		if !msg.Focused {
			p.handleClipFocusLost()
			if p.quitRequested.Load() {
				return
			}
		}
		w := p.win
		if w == nil || w.closed {
			return
		}
		if !msg.Focused {
			w.cancelActiveInput()
			if w.closed || p.quitRequested.Load() {
				return
			}
			w.reconcileTextInput(true, false, w.text.session)
			if w.closed || p.quitRequested.Load() {
				return
			}
			w.syncFocus()
			return
		}
		w.syncFocus()
		if w.closed || p.quitRequested.Load() {
			return
		}
		w.reconcileTextInput(false, false, w.text.session)
	case MsgVisibility:
		p.setDocVisible(msg.DocVisible)
	case MsgAppearance:
		appearChanged, prefsChanged := p.prefs.applyAppearance(msg.Dark, msg.ReducedMotion)
		p.prefs.notify(appearChanged, prefsChanged, p.quitRequested.Load)
	case MsgSystemPrefs:
		appearChanged, prefsChanged := p.prefs.applySystemPrefs(msg)
		p.prefs.notify(appearChanged, prefsChanged, p.quitRequested.Load)
	case MsgLocale:
		if msg.Locale != nil {
			changed := p.locale.applyLocale(*msg.Locale)
			p.locale.notify(changed, p.quitRequested.Load)
		}
	case MsgPageLifecycle:
		p.applyPageLifecycle(msg)
	case MsgAXActivate:
		if w := p.win; w != nil && !w.closed {
			w.handleAXActivate(msg)
		}
	case MsgAXAction:
		if w := p.win; w != nil && !w.closed {
			w.handleAXAction(msg)
		}
	case MsgAXSetValue:
		if w := p.win; w != nil && !w.closed {
			w.handleAXSetValue(msg)
		}
	case MsgDisplay:
		changed := p.display.applyDisplay(msg)
		p.display.notify(changed, p.quitRequested.Load)
	default:
	}
}

func (p *Platform) applyResize(msg ControlMessage) {
	prev := p.latestGeom
	p.latestGeom.width = msg.Width
	p.latestGeom.height = msg.Height
	p.latestGeom.scale = msg.Scale
	p.latestGeom.physW = msg.PhysWidth
	p.latestGeom.physH = msg.PhysHeight
	scaleChanged := prev.scale != msg.Scale
	changed := prev.width != msg.Width ||
		prev.height != msg.Height ||
		scaleChanged ||
		prev.physW != msg.PhysWidth ||
		prev.physH != msg.PhysHeight
	if !changed {
		return
	}
	if w := p.win; w != nil && !w.closed {
		w.handler.Resized(msg.Width, msg.Height, msg.Scale)
	}
	if scaleChanged {
		p.display.notify(true, p.quitRequested.Load)
	}
}

func (p *Platform) applyPageLifecycle(msg ControlMessage) {
	if msg.RecoveryEpoch > p.recoveryEpoch {
		p.recoveryEpoch = msg.RecoveryEpoch
	}
	switch msg.Phase {
	case LifecycleSuspend:
		p.setDocVisible(false)
	case LifecycleResume:
		prevVisible := p.latestGeom.docVisible
		p.setDocVisible(msg.DocVisible)
		if w := p.win; w != nil && !w.closed {
			// Always sync host window visibility with the new recoveryEpoch so
			// prev==visible and hidden windows emit a lightweight epoch update.
			w.syncHostsWindowVisibility()
			if msg.DocVisible && prevVisible {
				if w.ax.active {
					w.ax.stageReset()
					w.flushAXResetIfPresentable()
				}
				w.repushActiveTextInput()
			}
		}
	case LifecycleUnload:
		p.handleUnload()
	default:
	}
}

func (p *Platform) handleUnload() {
	p.files.abortAllIO(platform.ErrCanceled)
	if p.appHandler == nil {
		p.Quit()
		return
	}
	h := p.appHandler
	defer p.beginQuit()
	h.Terminate()
}

func (p *Platform) setDocVisible(visible bool) {
	prev := p.latestGeom.docVisible
	p.latestGeom.docVisible = visible
	if !visible {
		p.handleClipFocusLost()
		if p.quitRequested.Load() {
			return
		}
	}
	w := p.win
	if w == nil || w.closed || prev == visible {
		return
	}
	if !visible {
		w.pendingResumeFrame = false
		if w.frameState == frameScheduled {
			w.rafTicket++
			w.frameState = frameDeferredHidden
			p.callHostSafe("cancelRAF")
		}
		w.syncHostsWindowVisibility()
		w.cancelActiveInput()
		if !w.closed && !p.quitRequested.Load() {
			w.reconcileTextInput(true, false, w.text.session)
		}
		if !w.closed && w.ax.active {
			w.ax.stageReset()
			w.emitAXClear()
		}
		return
	}
	w.pendingResumeFrame = true
	w.syncHostsWindowVisibility()
	if w.shown && w.frameState != frameScheduled {
		w.scheduleRAF()
	}
	w.reconcileTextInput(false, false, w.text.session)
	w.flushAXResetIfPresentable()
}

func (p *Platform) handleRAF(ticket uint64, tsMs float64) {
	w := p.win
	if w == nil || w.closed || !w.canPresent() || w.frameState != frameScheduled || ticket != w.rafTicket {
		return
	}
	w.frameState = frameIdle
	resume := w.pendingResumeFrame
	w.pendingResumeFrame = false
	now := time.Now()
	target := w.resolveFrameTarget(tsMs, now, resume)
	w.lastFrameTarget = target
	info := platform.FrameInfo{
		Target:          target,
		ResetPrediction: resume,
		ContentLost:     resume,
	}
	if platform.MeasureFrameSignal {
		info.Signal = now
	}
	w.handler.Frame(info)
}

func (p *Platform) beginQuit() {
	p.outbound.BeginQuit()
	p.quitRequested.Store(true)
	p.signalWakeup()
}

// Quit requests the event loop to stop. Safe to call from any goroutine.
func (p *Platform) Quit() {
	if p == nil {
		return
	}
	p.files.abortAllIO(platform.ErrCanceled)
	p.beginQuit()
}

// ShowFatalMessage notifies the main thread to mount a static accessible DOM
// error page, marks the platform as quitting, and returns immediately so the
// worker can exit cleanly.
func (p *Platform) ShowFatalMessage(title, message string) {
	if p == nil {
		return
	}
	p.files.abortAllIO(platform.ErrCanceled)
	p.callHostSafe("showFatal", title, message)
	p.fatalShown.Store(true)
	p.beginQuit()
}

// Post schedules fn to run on the UI thread in FIFO order. Allowed while idle
// (before Run) and while running; dropped once closing or closed.
func (p *Platform) Post(fn func()) {
	if p == nil || fn == nil {
		return
	}
	st := p.state.Load()
	if st != platIdle && st != platRunning {
		return
	}
	p.mu.Lock()
	st = p.state.Load()
	if st != platIdle && st != platRunning {
		p.mu.Unlock()
		return
	}
	p.postQueue = append(p.postQueue, fn)
	p.mu.Unlock()
	p.signalWakeup()
}

// NewWindow creates the single primary window for this Worker session. Invalid
// calls before Run or with a nil handler fail without consuming the window slot.
// Subsequent calls always return platform.ErrUnsupported.
func (p *Platform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if p == nil || p.state.Load() != platRunning {
		return nil, errNotRunning
	}
	if h == nil {
		return nil, errNilHandler
	}
	if p.winCreated {
		return nil, platform.ErrUnsupported
	}

	w := &Window{
		plat:    p,
		handler: h,
		shown:   !opts.Hidden,
		title:   opts.Title,
		cursor:  platform.CursorDefault,
	}
	p.winCreated = true
	p.win = w

	p.callHostSafe("setTitle", opts.Title)
	p.callHostSafe("setCursor", CursorCSS(platform.CursorDefault))
	p.callHostSafe("setVisible", w.shown)
	p.Post(func() {
		if !w.closed {
			w.syncFocus()
		}
	})
	return w, nil
}

// DoubleClickInterval returns platform.DefaultDoubleClickInterval.
func (p *Platform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}

// OpenFiles reports ErrCanceled when ctx is already canceled or ErrUnsupported
// otherwise, dispatched asynchronously on the UI thread via Post.
func (p *Platform) OpenFiles(ctx context.Context, _ platform.OpenOptions, done func(paths []string, err error)) {
	if done == nil {
		return
	}
	err := platform.ErrUnsupported
	if ctx != nil && ctx.Err() != nil {
		err = platform.ErrCanceled
	}
	p.Post(func() { done(nil, err) })
}

// SaveFile reports ErrCanceled when ctx is already canceled or ErrUnsupported
// otherwise, dispatched asynchronously on the UI thread via Post.
func (p *Platform) SaveFile(ctx context.Context, _ platform.SaveOptions, done func(path string, err error)) {
	if done == nil {
		return
	}
	err := platform.ErrUnsupported
	if ctx != nil && ctx.Err() != nil {
		err = platform.ErrCanceled
	}
	p.Post(func() { done("", err) })
}

// OpenURL implements platform.Launcher. Browser workers have no unrestricted
// native launcher; this settles asynchronously via OutboundBarrier.
func (p *Platform) OpenURL(ctx context.Context, _ string, _ platform.Window, done func(error)) {
	if p == nil {
		return
	}
	p.outbound.SettleImmediate(ctx, p.Post, done, platform.ErrUnsupported)
}

// OpenFileSupport implements platform.LauncherFileSupport. Browser workers
// cannot launch local filesystem paths, so core short-circuits before os.Stat.
func (p *Platform) OpenFileSupport() platform.CapabilitySupport {
	return platform.CapabilityUnsupported
}

// OpenFile implements platform.Launcher. Browser workers cannot launch local
// filesystem paths; this settles asynchronously via OutboundBarrier.
func (p *Platform) OpenFile(ctx context.Context, _ string, _ platform.Window, done func(error)) {
	if p == nil {
		return
	}
	p.outbound.SettleImmediate(ctx, p.Post, done, platform.ErrUnsupported)
}

// ShellFilesSupport implements platform.ShellFileSupport. Browser workers
// expose neither file-manager reveal nor recoverable OS trash, so core
// short-circuits before os.Lstat.
func (p *Platform) ShellFilesSupport() platform.CapabilitySupport {
	return platform.CapabilityUnsupported
}

// RevealFile implements platform.ShellFiles. Browser workers have no host
// file-manager reveal API; this settles asynchronously via OutboundBarrier.
func (p *Platform) RevealFile(ctx context.Context, _ string, _ platform.Window, done func(error)) {
	if p == nil {
		return
	}
	p.outbound.SettleImmediate(ctx, p.Post, done, platform.ErrUnsupported)
}

// TrashFile implements platform.ShellFiles. Browser workers have no
// recoverable OS trash API; this settles asynchronously via OutboundBarrier.
func (p *Platform) TrashFile(ctx context.Context, _ string, _ platform.Window, done func(error)) {
	if p == nil {
		return
	}
	p.outbound.SettleImmediate(ctx, p.Post, done, platform.ErrUnsupported)
}

// SetMenus is a no-op on Web.
func (p *Platform) SetMenus([]platform.Menu, func(string)) {}

// MotionMode reports MotionWithoutMovement when forceReduction or the browser's
// prefers-reduced-motion preference is active, and MotionFull otherwise.
func (p *Platform) MotionMode(forceReduction bool) platform.MotionMode {
	if p == nil {
		if forceReduction {
			return platform.MotionWithoutMovement
		}
		return platform.MotionFull
	}
	return p.prefs.motionMode(forceReduction)
}

// DarkAppearance reports the browser's prefers-color-scheme: dark value.
func (p *Platform) DarkAppearance() bool {
	return p != nil && p.prefs.dark
}

// WatchAppearance replaces the appearance and motion change callback.
func (p *Platform) WatchAppearance(changed func()) {
	if p == nil {
		return
	}
	p.prefs.appearanceWatch = changed
}

// SystemPreferences returns the latest normalized browser system preferences.
func (p *Platform) SystemPreferences() platform.SystemPreferencesSnapshot {
	if p == nil {
		base := newWebPrefsState()
		return base.snapshot()
	}
	return p.prefs.snapshot()
}

// WatchSystemPreferences replaces the system preferences change callback.
func (p *Platform) WatchSystemPreferences(changed func()) {
	if p == nil {
		return
	}
	p.prefs.prefsWatch = changed
}

// SystemLocale returns a deep copy of the user's browser languages and
// regional formatting locale.
func (p *Platform) SystemLocale() platform.LocaleSnapshot {
	if p == nil {
		return platform.LocaleSnapshot{}
	}
	return p.locale.systemLocale()
}

// WatchLocale replaces the locale change callback.
func (p *Platform) WatchLocale(changed func()) {
	if p == nil {
		return
	}
	p.locale.localeWatch = changed
}

// DatePreferences returns browser date/time formatting preferences.
func (p *Platform) DatePreferences() platform.DatePreferences {
	if p == nil {
		return platform.DatePreferences{}
	}
	return p.locale.datePreferences()
}

// NumberPreferences returns browser decimal and digit grouping preferences.
func (p *Platform) NumberPreferences() platform.NumberPreferences {
	if p == nil {
		return platform.NumberPreferences{}
	}
	return p.locale.numberPreferences()
}

// Displays implements platform.DisplayManager, reporting the single synthetic
// browser display with current media-query gamut/HDR state and DPR scale.
func (p *Platform) Displays() []platform.DisplayInfo {
	if p == nil {
		var base webDisplayState
		return base.displays(1)
	}
	return p.display.displays(p.latestGeom.scale)
}

// WatchDisplays implements platform.DisplayManager. Passing nil stops
// notifying and is idempotent.
func (p *Platform) WatchDisplays(changed func()) {
	if p == nil {
		return
	}
	p.display.displayWatch = changed
}

// SetAppHandler installs the receiver of application lifecycle events.
func (p *Platform) SetAppHandler(h platform.AppHandler) {
	if p == nil {
		return
	}
	p.appHandler = h
}
