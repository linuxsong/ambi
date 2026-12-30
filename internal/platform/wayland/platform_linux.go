//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
	"golang.org/x/sys/unix"
)

// platformLifecycle tracks monotonic shutdown progression on Platform.
type platformLifecycle uint32

const (
	lifecycleActive platformLifecycle = iota
	lifecycleQuitting
	lifecycleShuttingDown
	lifecycleAbandoning
	lifecycleDead
)

// Platform owns one connection and the default event queue. WSI uses its own
// queue on the same connection. Only Post and Quit run off the UI thread.
type Platform struct {
	*linuxdesktop.Services
	wpe                                               *linuxwpe.Manager
	settings                                          linuxdesktop.PortalSettings
	appearanceChanged, scrollbarChanged, prefsChanged func()
	hasLastPref                                       bool
	lastPrefSnap                                      platform.SystemPreferencesSnapshot

	clipboardState
	cursorState
	activationState
	xdgForeignState
	outbound       platform.OutboundBarrier
	identity       platform.AppIdentity
	client         *client
	dispatchSingle func(display, queue uintptr) int32
	display        uintptr
	registry       uintptr
	err            error
	running        bool

	compositor, shell, viewporter, outputManager    uintptr
	fractional, decorations, presentation           uintptr
	textInputManager, gestureManager, tabletManager uintptr
	fifo, imeTrace                                  bool

	globals       map[uint32]string
	outputs       map[uintptr]*output
	outputGenSeq  uint64
	watchDisplays func()
	displayDirty  bool
	windows       map[uintptr]*window
	input         *input

	proxies map[uintptr]struct{}
	tokens  map[uintptr]uintptr

	feedbackQueue          uintptr // dedicated wl_event_queue for render-thread frame/presentation feedback
	presentationWrapper    uintptr // wl_proxy wrapper of presentation bound to feedbackQueue
	presentationClockID    int32   // POSIX clockid_t reported by wp_presentation.clock_id
	hasPresentationClockID bool
	clockNow               func(int32) (int64, error) // nil uses unix.ClockGettime; overridable in tests

	feedbackMu     sync.Mutex
	feedbackTokens map[uintptr]uintptr

	wake               [2]int
	wakeMu             sync.Mutex // ordered after mu; guards wake/lifecycleDead for wakeLoop & shutdown
	mu                 sync.Mutex
	posted             []func()
	lifecycle          atomic.Uint32
	renderAbandoned    atomic.Bool
	activeDestroyHolds atomic.Int32
	shutdownHook       func()
	pendingDestroys    []*window
	ffi                *platform.FFIGuard
}

var _ platform.ShutdownSafety = (*Platform)(nil)
var _ platform.ShutdownCoordinator = (*Platform)(nil)
var _ platform.FatalMessageBox = (*Platform)(nil)
var _ platform.DisplayManager = (*Platform)(nil)

// MarkRenderThreadAbandoned implements platform.ShutdownSafety.
func (p *Platform) MarkRenderThreadAbandoned() {
	p.renderAbandoned.Store(true)
}

// SetShutdownHook implements platform.ShutdownCoordinator.
func (p *Platform) SetShutdownHook(fn func()) {
	p.shutdownHook = fn
}

func (p *Platform) lifecycleState() platformLifecycle {
	if p == nil {
		return lifecycleDead
	}
	return platformLifecycle(p.lifecycle.Load())
}

func (p *Platform) advanceLifecycle(target platformLifecycle) {
	if p == nil {
		return
	}
	for {
		cur := p.lifecycle.Load()
		if cur >= uint32(target) {
			return
		}
		if p.lifecycle.CompareAndSwap(cur, uint32(target)) {
			return
		}
	}
}

func (p *Platform) isQuitting() bool {
	return p.lifecycleState() >= lifecycleQuitting
}

func (p *Platform) isShuttingDown() bool {
	return p.lifecycleState() >= lifecycleShuttingDown
}

func (p *Platform) isAbandoning() bool {
	return p.lifecycleState() >= lifecycleAbandoning
}

func (p *Platform) isDead() bool {
	return p.lifecycleState() >= lifecycleDead
}

// FlushPendingDestroys implements platform.ShutdownCoordinator.
// While the event loop is running, it defers reclamation to the next top-level
// posted safepoint instead of destroying windows synchronously inside an active
// callback stack.
func (p *Platform) FlushPendingDestroys() {
	if p == nil || p.isDead() {
		return
	}
	if p.running {
		if len(p.pendingDestroys) > 0 {
			p.Post(p.flushPendingDestroys)
		}
		return
	}
	p.flushPendingDestroys()
}

func (p *Platform) flushPendingDestroys() {
	if p == nil || p.ffiTripped() || p.isDead() {
		return
	}
	for _, w := range slices.Clone(p.pendingDestroys) {
		if p.ffiTripped() {
			return
		}
		if w != nil {
			w.finishDestroy()
		}
	}
}

func (p *Platform) trackPendingDestroy(w *window) {
	if p == nil || w == nil || w.destroyed || slices.Contains(p.pendingDestroys, w) {
		return
	}
	p.pendingDestroys = append(p.pendingDestroys, w)
}

func (p *Platform) untrackPendingDestroy(w *window) {
	if p == nil || w == nil || len(p.pendingDestroys) == 0 {
		return
	}
	p.pendingDestroys = slices.DeleteFunc(p.pendingDestroys, func(o *window) bool { return o == w })
}

// New probes the registry and Vulkan WSI on the connection that Run will
// dispatch. The probe surface has no role and is never shown or committed.
func New(checkSurface func(platform.SurfaceTarget) error) (platform.Platform, error) {
	p, err := newConnection()
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			p.shutdown()
		}
	}()
	if !p.fifo {
		return nil, errors.New("wp_fifo_manager_v1 is missing; no validated FIFO presentation path")
	}
	surface := p.create(p.compositor, 0, "wl_surface", 0)
	if surface == 0 {
		return nil, p.err
	}
	err = checkSurface(platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandDisplay: p.display, WaylandSurface: surface})
	p.release(surface, 0)
	if err != nil {
		return nil, fmt.Errorf("FIFO presentation: %w", err)
	}
	p.startDesktopServices()
	ok = true
	return p, nil
}

// newConnection initializes the event queue and core Wayland objects.
func newConnection() (*Platform, error) {
	client, err := loadClient()
	if err != nil {
		return nil, err
	}
	display := client.connect(0)
	if display == 0 {
		return nil, errors.New("cannot connect to Wayland display")
	}
	p := &Platform{
		client: client, display: display, imeTrace: waylandIMETrace(), wake: [2]int{-1, -1},
		dispatchSingle: loadSingleDispatch(),
		globals:        make(map[uint32]string), outputs: make(map[uintptr]*output), windows: make(map[uintptr]*window),
		proxies: make(map[uintptr]struct{}), tokens: make(map[uintptr]uintptr),
		feedbackTokens: make(map[uintptr]uintptr),
	}
	if client.createQueue != nil {
		p.feedbackQueue = client.createQueue(display)
	}
	ok := false
	defer func() {
		if !ok {
			p.shutdown()
		}
	}()
	if err := unix.Pipe2(p.wake[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		return nil, err
	}
	p.input, err = newInput(p)
	if err != nil {
		return nil, err
	}
	p.registry = p.create(display, 1, "wl_registry", 0)
	p.listen(p.registry, p.registryEvent)
	if client.roundtrip(display) < 0 || client.roundtrip(display) < 0 {
		return nil, p.connectionError()
	}
	if p.err != nil {
		return nil, p.err
	}
	if p.compositor == 0 || p.shell == 0 {
		return nil, errors.New("wl_compositor and xdg_wm_base are required")
	}
	p.displayDirty = false
	ok = true
	return p, nil
}

func (p *Platform) bind(id uint32, name string, version uint32) uintptr {
	i := descriptions().interfaces[name]
	version = min(version, uint32(i.version))
	return p.construct(p.registry, 0, name, version, []uintptr{uintptr(id), ptrValue(i.name), uintptr(version), 0})
}
func (p *Platform) registryEvent(op uint32, args []uintptr) {
	id := uint32(args[0])
	if op == 1 {
		p.handleRegistryRemove(id)
		return
	}
	p.handleRegistryGlobal(id, nativeString(args[1]), uint32(args[2]))
}

func (p *Platform) handleRegistryRemove(id uint32) {
	switch p.globals[id] {
	case "wl_seat":
		p.input.removeSeat(id)
	case "wl_output":
		p.removeOutputGlobal(id)
	case "zxdg_exporter_v2":
		p.removeExporterGlobal(id)
	case "wp_fifo_manager_v1":
		p.err = errors.New("wayland: compositor withdrew FIFO presentation support")
	}
	delete(p.globals, id)
}

func (p *Platform) removeOutputGlobal(id uint32) {
	for proxy, o := range p.outputs {
		if o.id != id {
			continue
		}
		delete(p.outputs, proxy)
		p.displayDirty = true
		platform.NoteExternalEvent(platform.ExternalEventSystemPref)
		for _, w := range p.windows {
			w.outputLeft(proxy)
		}
		if o.xdgOutput != 0 {
			p.release(o.xdgOutput, 0)
			o.xdgOutput = 0
		}
		if o.version >= 3 {
			p.release(proxy, 0)
		} else {
			p.destroy(proxy)
		}
		return
	}
}

func (p *Platform) removeExporterGlobal(id uint32) {
	if p.xdgExporterID != id {
		return
	}
	if p.xdgExporter != 0 {
		p.release(p.xdgExporter, 0)
	}
	p.xdgExporter = 0
	p.xdgExporterID = 0
	p.cancelWindowExports(nil, false)
}

func (p *Platform) handleRegistryGlobal(id uint32, name string, version uint32) {
	p.globals[id] = name
	switch name {
	case "zwp_tablet_manager_v2":
		p.tabletManager = p.bind(id, name, 1)
		for _, seat := range p.input.seats {
			seat.bindTablet()
		}
	case "zwp_pointer_gestures_v1":
		p.gestureManager = p.bind(id, name, version)
		for _, seat := range p.input.seats {
			seat.bindPinch()
		}
	case "xdg_activation_v1":
		p.activationManager = p.bind(id, name, 1)
	case "zwp_text_input_manager_v3":
		p.textInputManager = p.bind(id, name, 1)
		for _, seat := range p.input.seats {
			seat.bindTextInput()
		}
	case "wl_shm":
		p.shm = p.bind(id, name, 1)
	case "wp_cursor_shape_manager_v1":
		p.shapeManager = p.bind(id, name, 1)
		for _, seat := range p.input.seats {
			seat.bindCursorShape()
		}
	case "wl_data_device_manager":
		p.dataDeviceManager = p.bind(id, name, version)
		for _, seat := range p.input.seats {
			seat.bindDataDevice()
		}
	case "wl_compositor":
		p.compositor = p.bind(id, name, version)
	case "xdg_wm_base":
		p.shell = p.bind(id, name, version)
		p.listen(p.shell, func(op uint32, a []uintptr) {
			if op == 0 {
				p.send(p.shell, 3, a[0])
			}
		})
	case "wp_fifo_manager_v1":
		p.fifo = true // The WSI owns the per-surface FIFO object.
	case "wp_viewporter":
		p.viewporter = p.bind(id, name, version)
	case "wp_fractional_scale_manager_v1":
		if os.Getenv("AMBI_WAYLAND_DISABLE_FRACTIONAL_SCALE") != "1" {
			p.fractional = p.bind(id, name, version)
		}
	case "zxdg_decoration_manager_v1":
		p.decorations = p.bind(id, name, version)
	case "zxdg_exporter_v2":
		p.xdgExporterID = id
		p.xdgExporter = p.bind(id, name, 1)
	case "wp_presentation":
		p.bindPresentationGlobal(id, name, version)
	case "wl_output":
		p.addOutput(id, version)
	case "zxdg_output_manager_v1":
		p.outputManager = p.bind(id, name, version)
		for proxy, o := range p.outputs {
			p.bindXDGOutput(proxy, o)
		}
	case "wl_seat":
		p.input.addSeat(id, p.bind(id, name, version), min(version, uint32(descriptions().interfaces[name].version)))
	}
}

func (p *Platform) bindPresentationGlobal(id uint32, name string, version uint32) {
	p.presentation = p.bind(id, name, version)
	if p.presentation == 0 {
		return
	}
	p.listen(p.presentation, func(op uint32, a []uintptr) {
		if op == 0 {
			p.presentationClockID = int32(uint32(a[0]))
			p.hasPresentationClockID = true
		}
	})
	p.presentationWrapper = p.newWrapper(p.presentation)
}
func (p *Platform) connectionError() error {
	if n := p.client.displayError(p.display); n != 0 {
		return fmt.Errorf("wayland display: %w", syscall.Errno(n))
	}
	return errors.New("Wayland display connection lost")
}
func (p *Platform) Run(ready func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if p.running || p.display == 0 || p.isDead() {
		return errors.New("wayland: Run called more than once")
	}
	p.running = true
	g := platform.NewFFIGuard(p.abortFromFFI)
	p.ffi = g
	platform.BeginActiveFFIGuard(g)
	normalExit := false
	defer func() {
		p.running = false
		if g.Tripped() {
			p.minimalTeardownOnFatal()
			g.RethrowIfFatal()
			return
		}
		if !normalExit {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			p.minimalTeardownOnFatal()
			if g.Tripped() {
				g.RethrowIfFatal()
			}
			return
		}
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		if g.Tripped() {
			g.RethrowIfFatal()
		}
	}()
	sig := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(sig, syscall.SIGTERM)
	defer signal.Stop(sig)
	defer close(done)
	go func() {
		select {
		case <-done:
		case <-sig:
			signal.Stop(sig)
			p.Post(func() {
				if h := p.Services.AppHandler; h != nil {
					h.Terminate()
				}
				p.Quit()
			})
		}
	}()
	if ready != nil {
		ready()
	}
	for !p.isQuitting() && !g.Tripped() && p.err == nil {
		p.iterate()
	}
	if g.Tripped() {
		return p.err
	}
	p.running = false
	if hook := p.shutdownHook; hook != nil {
		p.shutdownHook = nil
		hook()
		if g.Tripped() {
			return p.err
		}
	}
	p.shutdown()
	if g.Tripped() {
		return p.err
	}
	normalExit = true
	return p.err
}

func (p *Platform) ffiTripped() bool {
	return p != nil && p.ffi != nil && p.ffi.Tripped()
}

func (p *Platform) abortFromFFI() {
	p.advanceLifecycle(lifecycleQuitting)
	p.outbound.Abort()
	p.wakeLoop()
}

func (p *Platform) minimalTeardownOnFatal() {
	p.running = false
	p.advanceLifecycle(lifecycleAbandoning)
	p.outbound.Abort()
	p.mu.Lock()
	p.wakeMu.Lock()
	p.advanceLifecycle(lifecycleDead)
	p.posted = nil
	p.wakeMu.Unlock()
	p.mu.Unlock()
}

// libwayland 1.25 added nonblocking single-event dispatch. Older clients
// only offer a bulk dispatch, which cannot be interrupted between events.
func loadSingleDispatch() func(display, queue uintptr) int32 {
	lib, err := purego.Dlopen("libwayland-client.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	defer purego.Dlclose(lib) // loadClient retains the original handle.
	main, err := purego.Dlsym(lib, "wl_display_dispatch_pending_single")
	if err != nil {
		return nil
	}
	feedback, err := purego.Dlsym(lib, "wl_display_dispatch_queue_pending_single")
	if err != nil {
		return nil
	}
	var dispatch func(uintptr) int32
	var dispatchQueue func(uintptr, uintptr) int32
	purego.RegisterFunc(&dispatch, main)
	purego.RegisterFunc(&dispatchQueue, feedback)
	return func(display, queue uintptr) int32 {
		if queue == 0 {
			return dispatch(display)
		}
		return dispatchQueue(display, queue)
	}
}

// Give each queue its own budget so input cannot crowd out frame feedback.
const maxEventsPerQueue = 64

func (p *Platform) dispatchBatch(queue uintptr) (ok bool) {
	if queue == 0 && p.input != nil {
		prev := p.input.dispatching
		p.input.dispatching = true
		defer func() {
			p.input.dispatching = prev
			if !prev {
				if ok && !p.ffiTripped() && !p.isShuttingDown() {
					p.input.flushPendingMotion(true)
				} else {
					p.input.discardPendingMotion()
				}
			}
		}()
	}
	if p.dispatchSingle == nil {
		if queue == 0 {
			return p.client.dispatchPending(p.display) >= 0
		}
		return p.client.dispatchQueuePending(p.display, queue) >= 0
	}
	for range maxEventsPerQueue {
		n := p.dispatchSingle(p.display, queue)
		if p.ffiTripped() {
			return true
		}
		if n <= 0 {
			return n == 0
		}
	}
	return true
}

func (p *Platform) iterate() {
	p.mu.Lock()
	if len(p.posted) > 0 && p.wake[0] >= 0 {
		p.drainWakeLocked()
	}
	q := p.posted
	p.posted = nil
	p.mu.Unlock()
	// A key release or focus loss read in the previous poll must cancel
	// a repeat tick even when the timer woke the loop in the same poll.
	if !p.dispatchBatch(0) {
		if !p.ffiTripped() {
			p.err = p.connectionError()
		}
		return
	}
	if p.ffiTripped() {
		return
	}
	p.flushDisplayChanges()
	if p.ffiTripped() {
		return
	}
	for _, fn := range q {
		fn()
		if p.ffiTripped() {
			return
		}
	}
	// Never hold feedbackMu across dispatchQueuePending: feedback listeners
	// lock feedbackMu briefly to remove finished proxies and unlock before
	// updating UI pacing/clock state.
	if p.feedbackQueue != 0 && (p.dispatchSingle != nil || p.client.dispatchQueuePending != nil) {
		if !p.dispatchBatch(p.feedbackQueue) {
			if !p.ffiTripped() {
				p.err = p.connectionError()
			}
			return
		}
		if p.ffiTripped() {
			return
		}
	}
	now := time.Now()
	for _, w := range p.windows {
		w.tick(now)
		if p.ffiTripped() {
			return
		}
	}
	if p.isQuitting() || p.err != nil {
		return
	}
	var next time.Time
	for _, w := range p.windows {
		due := w.nextFrame()
		if !due.IsZero() && (next.IsZero() || due.Before(next)) {
			next = due
		}
	}
	reading := p.prepareReadAll()
	events := int16(unix.POLLIN)
	if p.client.flush != nil && p.client.flush(p.display) < 0 {
		if p.client.displayError != nil && p.client.displayError(p.display) != 0 {
			if reading && p.client.cancelRead != nil {
				p.client.cancelRead(p.display)
			}
			p.err = p.connectionError()
			return
		}
		events |= unix.POLLOUT
	}
	if !reading {
		// Pending events force another turn. Service GLib timers without
		// sleeping or touching the display fd until both queues are empty.
		if p.wpe.Active() {
			if _, err := p.wpe.PrepareAndPoll(nil, 0); err != nil && err != unix.EINTR {
				p.err = err
				return
			}
			p.wpe.CheckAndDispatch()
			if p.ffiTripped() {
				return
			}
		}
		return
	}
	fds := [2]unix.PollFd{{Fd: p.client.fd(p.display), Events: events}, {Fd: int32(p.wake[0]), Events: unix.POLLIN}}
	wpeActive := p.wpe != nil && p.wpe.Active()
	var err error
	if wpeActive {
		maxWait := time.Duration(-1)
		if !next.IsZero() {
			maxWait = max(0, time.Until(next))
		}
		_, err = p.wpe.PrepareAndPoll(fds[:], maxWait)
	} else {
		var timeout *unix.Timespec
		if !next.IsZero() {
			t := unix.NsecToTimespec(int64(max(0, time.Until(next))))
			timeout = &t
		}
		_, err = unix.Ppoll(fds[:], timeout, nil)
	}
	if err != nil || fds[0].Revents&unix.POLLIN == 0 {
		p.client.cancelRead(p.display)
	} else if p.client.readEvents(p.display) < 0 {
		if wpeActive {
			p.wpe.ReleasePoll()
		}
		p.err = p.connectionError()
		return
	}
	if err != nil && err != unix.EINTR {
		if wpeActive {
			p.wpe.ReleasePoll()
		}
		p.err = err
		return
	}
	if fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
		if wpeActive {
			p.wpe.ReleasePoll()
		}
		p.err = p.connectionError()
		return
	}
	if wpeActive {
		p.wpe.CheckAndDispatch()
		if p.ffiTripped() {
			return
		}
	}
	if fds[1].Revents != 0 || (p.wake[0] >= 0 && p.hasPosted()) {
		p.mu.Lock()
		p.drainWakeLocked()
		p.mu.Unlock()
	}
}
func (p *Platform) hasPosted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.posted) > 0
}
func (p *Platform) drainWakeLocked() {
	if p.wake[0] < 0 {
		return
	}
	var buf [64]byte
	for {
		if n, err := unix.Read(p.wake[0], buf[:]); n <= 0 || err != nil {
			break
		}
	}
}
func (p *Platform) Post(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.isDead() || fn == nil {
		return
	}
	p.posted = append(p.posted, fn)
	if len(p.posted) == 1 {
		p.wakeLoop()
	}
}

// wakeLoop holds only wakeMu (never p.mu), ordered after p.mu when both are
// acquired, so abortFromFFI can wake the loop without risking deadlock or
// writing to a closed or zero-value fd.
func (p *Platform) wakeLoop() {
	p.wakeMu.Lock()
	defer p.wakeMu.Unlock()
	if p.isDead() || p.wake[1] < 0 || p.wake[0] == p.wake[1] {
		return
	}
	for {
		_, err := unix.Write(p.wake[1], []byte{1})
		if err != unix.EINTR {
			return
		}
	}
}
func (p *Platform) prepareReadAll() bool {
	if p.client.prepareRead(p.display) < 0 {
		return false
	}
	if p.feedbackQueue != 0 && p.client.prepareReadQueue != nil {
		if p.client.prepareReadQueue(p.display, p.feedbackQueue) < 0 {
			p.client.cancelRead(p.display)
			return false
		}
		// Keep a single read reservation across both queues; cancel the extra count.
		p.client.cancelRead(p.display)
	}
	return true
}

func (p *Platform) Quit() {
	p.advanceLifecycle(lifecycleQuitting)
	p.outbound.BeginQuit()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.isDead() {
		p.wakeLoop()
	}
}
func (p *Platform) skipNativeCleanup() bool {
	return p != nil && (p.renderAbandoned.Load() || p.isAbandoning() || p.ffiTripped() ||
		(p.isShuttingDown() && p.activeDestroyHolds.Load() > 0))
}

// postOrderWaylandWindows orders windows with children before parents so
// shutdown closes descendants before their owners in deterministic order.
func postOrderWaylandWindows(windows map[uintptr]*window) []*window {
	if len(windows) == 0 {
		return nil
	}
	roots := make([]*window, 0, len(windows))
	for _, w := range windows {
		if w != nil {
			roots = append(roots, w)
		}
	}
	slices.SortFunc(roots, func(a, b *window) int {
		return cmp.Compare(a.surface, b.surface)
	})
	out := make([]*window, 0, len(roots))
	visited := make(map[*window]uint8, len(roots))
	var visit func(w *window, depth int)
	visit = func(w *window, depth int) {
		if w == nil || depth >= 1024 || visited[w] != 0 {
			return
		}
		visited[w] = 1
		for _, c := range w.children {
			visit(c, depth+1)
		}
		visited[w] = 2
		out = append(out, w)
	}
	for _, w := range roots {
		visit(w, 0)
	}
	return out
}

func (p *Platform) forgetListenersLocal() {
	p.feedbackMu.Lock()
	for proxy, id := range p.feedbackTokens {
		deleteListener(id)
		delete(p.feedbackTokens, proxy)
	}
	p.feedbackMu.Unlock()
	for proxy, id := range p.tokens {
		deleteListener(id)
		delete(p.tokens, proxy)
	}
}

func (p *Platform) releaseNativeResources(windows []*window) {
	p.closeCursorThemes()
	destroySurfaceWrapper := func(w *window) {
		if w != nil && w.surfaceWrapper != 0 {
			p.destroyWrapper(w.surfaceWrapper)
			w.surfaceWrapper = 0
		}
	}
	for _, w := range windows {
		destroySurfaceWrapper(w)
	}
	for _, w := range p.windows {
		destroySurfaceWrapper(w)
	}
	for _, w := range p.pendingDestroys {
		destroySurfaceWrapper(w)
	}
	p.feedbackMu.Lock()
	for proxy := range p.feedbackTokens {
		p.destroyFeedbackLocked(proxy)
	}
	p.feedbackMu.Unlock()
	p.destroyWrapper(p.presentationWrapper)
	p.presentationWrapper = 0
	// wl_display_disconnect only destroys libwayland's own display and queue.
	for proxy := range p.proxies {
		p.destroy(proxy)
	}
	p.forgetListenersLocal()
	if p.feedbackQueue != 0 && p.client.destroyQueue != nil {
		p.client.destroyQueue(p.feedbackQueue)
		p.feedbackQueue = 0
	}
	if p.display != 0 {
		p.client.disconnect(p.display)
		p.display = 0
	}
}

func (p *Platform) shutdown() {
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.running = false
	p.advanceLifecycle(lifecycleShuttingDown)
	p.outbound.BeginShutdown()
	if p.input != nil {
		p.input.discardPendingMotion()
	}
	p.WatchDisplays(nil)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	if p.Services != nil {
		p.Services.Close()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	var closedWindows []*window
	for len(p.windows) > 0 {
		progressed := false
		for _, w := range postOrderWaylandWindows(p.windows) {
			if w != nil && !w.closed {
				progressed = true
				closedWindows = append(closedWindows, w)
				w.Close()
				if p.ffiTripped() {
					p.minimalTeardownOnFatal()
					return
				}
			}
		}
		if !progressed {
			break
		}
	}
	p.FlushPendingDestroys()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.cancelPendingExternalActivations()
	p.cancelPendingExports()
	p.releaseAllActiveExports()
	p.outbound.DrainOnShutdown(p.ffiTripped)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.finishClipboard()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	if p.wpe != nil {
		p.wpe.Close()
		p.wpe = nil
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	p.cancelPendingExternalActivations()
	p.cancelPendingExports()
	p.releaseAllActiveExports()
	p.outbound.DrainOnShutdown(p.ffiTripped)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.outbound.MarkDead()
	// Terminal native-cleanup decision point: crossing this with skipNativeCleanup
	// true permanently latches lifecycleAbandoning so late hold releases never flip
	// back to native destruction.
	skipNativeCleanup := p.skipNativeCleanup()
	if skipNativeCleanup {
		p.advanceLifecycle(lifecycleAbandoning)
	}
	if p.input != nil {
		p.input.close(skipNativeCleanup)
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	if !skipNativeCleanup {
		p.FlushPendingDestroys()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
		p.releaseNativeResources(closedWindows)
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	} else {
		p.forgetListenersLocal()
	}
	p.pendingDestroys = nil
	p.shutdownHook = nil
	p.mu.Lock()
	p.wakeMu.Lock()
	p.advanceLifecycle(lifecycleDead)
	p.posted = nil
	if p.wake[0] >= 0 {
		unix.Close(p.wake[0])
	}
	if p.wake[1] >= 0 && p.wake[1] != p.wake[0] {
		unix.Close(p.wake[1])
	}
	p.wake = [2]int{-1, -1}
	p.wakeMu.Unlock()
	p.mu.Unlock()
}
func (*Platform) SetMenus([]platform.Menu, func(string)) {}

// SetIdentity implements platform.IdentityPlatform by recording the
// application identity and updating xdg_toplevel app_id on existing windows.
func (p *Platform) SetIdentity(id platform.AppIdentity) {
	p.identity = id
	if p.Services != nil {
		p.Services.SetIdentity(id)
	}
	for _, w := range p.windows {
		w.setAppID()
	}
}

var _ platform.IdentityPlatform = (*Platform)(nil)
var _ platform.ActivationTokenConsumer = (*Platform)(nil)
var _ platform.NotificationPlatform = (*Platform)(nil)
var _ platform.PermissionPlatform = (*Platform)(nil)
var _ platform.ActivationPlatform = (*Platform)(nil)
var _ platform.Launcher = (*Platform)(nil)
var _ platform.ShellFiles = (*Platform)(nil)
var _ platform.ShareTarget = (*Platform)(nil)

func (p *Platform) sendString(proxy uintptr, op uint32, text string, following ...uintptr) {
	b := append([]byte(text), 0)
	var pin runtime.Pinner
	pin.Pin(&b[0])
	p.send(proxy, op, append([]uintptr{uintptr(unsafe.Pointer(&b[0]))}, following...)...)
	pin.Unpin()
}

// DoubleClickInterval returns the interval used by this platform's click counter.
func (p *Platform) DoubleClickInterval() time.Duration {
	if p == nil {
		return platform.DefaultDoubleClickInterval
	}
	return platform.ClampDoubleClickInterval(p.settings.DoubleClickInterval)
}
