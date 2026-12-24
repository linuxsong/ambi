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

// Platform implements platform.Platform and platform.FatalMessageBox on top
// of the Worker-side frozen 12-method globalThis.__ambiPlatformHost bridge.
type Platform struct {
	// Lifecycle state (SSOT row 1).
	state         atomic.Uint32
	quitRequested atomic.Bool
	fatalShown    atomic.Bool

	// Host bridge and resident JS callbacks (SSOT row 2).
	host        js.Value
	perf        js.Value
	jsFuncs     []js.Func
	liveFuncCnt atomic.Int32
	u8Ctor      js.Value
	u8Clamped   js.Value

	// Queues and wakeup channel (SSOT row 3).
	mu         sync.Mutex
	postQueue  []func()
	inQueue    [][]byte
	pendingRAF pendingRAFEvent
	wakeup     chan struct{}

	// Single-window state and latest host geometry (SSOT row 4, UI thread only).
	win        *Window
	winCreated bool
	latestGeom geomState

	// Preferences and application handler (SSOT row 6, UI thread only).
	dark            bool
	reducedMotion   bool
	appearanceWatch func()
	appHandler      platform.AppHandler
}

var (
	_ platform.Platform        = (*Platform)(nil)
	_ platform.FatalMessageBox = (*Platform)(nil)
)

// New constructs a Web Platform bound to globalThis.__ambiPlatformHost.
func New() *Platform {
	return newWithHost(js.Global().Get(hostGlobalName))
}

func newWithHost(host js.Value) *Platform {
	return &Platform{
		host:   host,
		perf:   js.Global().Get("performance"),
		wakeup: make(chan struct{}, 1),
		latestGeom: geomState{
			width:      1,
			height:     1,
			scale:      1,
			physW:      1,
			physH:      1,
			docVisible: true,
		},
	}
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

	var firstPanic any
	hasPanic := false
	defer func() {
		if r := recover(); r != nil {
			firstPanic = r
			hasPanic = true
		}
		p.teardown(&firstPanic, &hasPanic)
		if hasPanic {
			panic(firstPanic)
		}
	}()

	if !isHostObject(p.host) || p.host.Get("attach").Type() != js.TypeFunction {
		return fmt.Errorf("platform/web: %s is not registered", hostGlobalName)
	}

	p.applyInitialState()
	p.installJSFuncs()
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
	return nil
}

func (p *Platform) teardown(firstPanic *any, hasPanic *bool) {
	p.state.Store(platClosing)

	if w := p.win; w != nil && !w.closed {
		runRecover(w.Close, firstPanic, hasPanic)
	}
	p.clearQueues()
	runRecover(func() { p.callHostSafe("dispose") }, firstPanic, hasPanic)
	runRecover(p.releaseJSFuncs, firstPanic, hasPanic)

	p.state.Store(platClosed)
}

func runRecover(fn func(), firstPanic *any, hasPanic *bool) {
	defer func() {
		if r := recover(); r != nil && !*hasPanic {
			*firstPanic = r
			*hasPanic = true
		}
	}()
	fn()
}

func isHostObject(v js.Value) bool {
	return v.Type() == js.TypeObject && !v.IsNull()
}

func (p *Platform) clearQueues() {
	p.mu.Lock()
	p.postQueue = nil
	p.inQueue = nil
	p.pendingRAF = pendingRAFEvent{}
	p.mu.Unlock()
}

func (p *Platform) installJSFuncs() {
	p.u8Ctor = js.Global().Get("Uint8Array")
	p.u8Clamped = js.Global().Get("Uint8ClampedArray")
	onMessage := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSMessage(args)
	})
	onRAF := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return p.handleJSRAF(args)
	})
	p.jsFuncs = []js.Func{onMessage, onRAF}
	p.liveFuncCnt.Store(int32(len(p.jsFuncs)))
}

func (p *Platform) releaseJSFuncs() {
	p.mu.Lock()
	funcs := p.jsFuncs
	p.jsFuncs = nil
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
	p.dark = jsBoolProp(st, "dark", false)
	p.reducedMotion = jsBoolProp(st, "reducedMotion", false)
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
		p.inQueue = append(p.inQueue, buf)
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
	if batch, ok := p.popInbound(); ok {
		p.handleInboundBatch(batch)
		return true
	}
	if fn, ok := p.popPosted(); ok {
		fn()
		return true
	}
	if ev, ok := p.takePendingRAF(); ok {
		p.handleRAF(ev.ticket, ev.tsMs)
		return true
	}
	return false
}

func (p *Platform) popInbound() ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.inQueue) == 0 {
		return nil, false
	}
	batch := p.inQueue[0]
	p.inQueue[0] = nil
	p.inQueue = p.inQueue[1:]
	if len(p.inQueue) == 0 {
		p.inQueue = nil
	}
	return batch, true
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
		w := p.win
		if w == nil || w.closed {
			return
		}
		if !msg.Focused {
			w.cancelActiveInput()
			if w.closed || p.quitRequested.Load() {
				return
			}
			w.reconcileTextInput(true, false, false, w.text.fieldID)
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
		w.reconcileTextInput(false, false, false, w.text.fieldID)
	case MsgVisibility:
		p.setDocVisible(msg.DocVisible)
	case MsgAppearance:
		if msg.Dark == p.dark && msg.ReducedMotion == p.reducedMotion {
			return
		}
		p.dark = msg.Dark
		p.reducedMotion = msg.ReducedMotion
		if p.appearanceWatch != nil {
			p.appearanceWatch()
		}
	case MsgPageLifecycle:
		p.applyPageLifecycle(msg)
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
	changed := prev.width != msg.Width ||
		prev.height != msg.Height ||
		prev.scale != msg.Scale ||
		prev.physW != msg.PhysWidth ||
		prev.physH != msg.PhysHeight
	if !changed {
		return
	}
	if w := p.win; w != nil && !w.closed {
		w.handler.Resized(msg.Width, msg.Height, msg.Scale)
	}
}

func (p *Platform) applyPageLifecycle(msg ControlMessage) {
	switch msg.Phase {
	case LifecycleSuspend:
		p.setDocVisible(false)
	case LifecycleResume:
		p.setDocVisible(msg.DocVisible)
	case LifecycleUnload:
		p.handleUnload()
	default:
	}
}

func (p *Platform) handleUnload() {
	if p.appHandler == nil {
		p.Quit()
		return
	}
	h := p.appHandler
	defer func() {
		p.quitRequested.Store(true)
		p.signalWakeup()
	}()
	h.Terminate()
}

func (p *Platform) setDocVisible(visible bool) {
	prev := p.latestGeom.docVisible
	p.latestGeom.docVisible = visible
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
		w.cancelActiveInput()
		if !w.closed && !p.quitRequested.Load() {
			w.reconcileTextInput(true, false, false, w.text.fieldID)
		}
		return
	}
	w.pendingResumeFrame = true
	if w.shown && w.frameState != frameScheduled {
		w.scheduleRAF()
	}
	w.reconcileTextInput(false, false, false, w.text.fieldID)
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

// Quit requests the event loop to stop. Safe to call from any goroutine.
func (p *Platform) Quit() {
	if p == nil {
		return
	}
	p.quitRequested.Store(true)
	p.signalWakeup()
}

// ShowFatalMessage notifies the main thread to mount a static accessible DOM
// error page, marks the platform as quitting, and returns immediately so the
// worker can exit cleanly.
func (p *Platform) ShowFatalMessage(title, message string) {
	if p == nil {
		return
	}
	p.callHostSafe("showFatal", title, message)
	p.fatalShown.Store(true)
	p.quitRequested.Store(true)
	p.signalWakeup()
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

// ReadClipboard returns ("", false) in stage 1B-1.
func (p *Platform) ReadClipboard() (string, bool) {
	return "", false
}

// WriteClipboard is a no-op in stage 1B-1.
func (p *Platform) WriteClipboard(string) {}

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

// SetMenus is a no-op on Web.
func (p *Platform) SetMenus([]platform.Menu, func(string)) {}

// MotionMode reports MotionWithoutMovement when forceReduction or the browser's
// prefers-reduced-motion preference is active, and MotionFull otherwise.
func (p *Platform) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction || (p != nil && p.reducedMotion) {
		return platform.MotionWithoutMovement
	}
	return platform.MotionFull
}

// DarkAppearance reports the browser's prefers-color-scheme: dark value.
func (p *Platform) DarkAppearance() bool {
	return p != nil && p.dark
}

// WatchAppearance replaces the appearance and motion change callback.
func (p *Platform) WatchAppearance(changed func()) {
	if p == nil {
		return
	}
	p.appearanceWatch = changed
}

// SetAppHandler installs the receiver of application lifecycle events.
func (p *Platform) SetAppHandler(h platform.AppHandler) {
	if p == nil {
		return
	}
	p.appHandler = h
}
