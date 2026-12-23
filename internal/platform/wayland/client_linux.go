//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

// These three structures mirror wayland-util.h. Each wl_argument takes one
// machine word on the supported ABI. The array entry point avoids C varargs.
type wlInterface struct {
	name                 *byte
	version, methodCount int32
	methods              *wlMessage
	eventCount           int32
	events               *wlMessage
}
type wlMessage struct {
	name, signature *byte
	types           **wlInterface
}
type interfaceSpec struct {
	name             string
	version          int32
	requests, events []messageSpec
}
type messageSpec struct{ name, signature, types string }

// libwayland borrows this graph for the lifetime of its proxies, including
// proxies on Mesa's private event queues. Pin every backing array once.
type tables struct {
	interfaces map[string]*wlInterface
	pins       runtime.Pinner
}

var descriptions = sync.OnceValue(func() *tables {
	t := &tables{interfaces: make(map[string]*wlInterface)}
	for _, spec := range protocolSpecs {
		i := &wlInterface{name: t.text(spec.name), version: spec.version}
		t.pins.Pin(i)
		t.interfaces[spec.name] = i
	}
	for _, spec := range protocolSpecs {
		i := t.interfaces[spec.name]
		i.methods, i.methodCount = t.messages(spec.requests)
		i.events, i.eventCount = t.messages(spec.events)
	}
	return t
})

func (t *tables) text(s string) *byte {
	b := append([]byte(s), 0)
	t.pins.Pin(&b[0])
	return &b[0]
}
func (t *tables) messages(specs []messageSpec) (*wlMessage, int32) {
	if len(specs) == 0 {
		return nil, 0
	}
	msgs := make([]wlMessage, len(specs))
	for i, s := range specs {
		names := strings.Fields(s.types)
		args := make([]*wlInterface, max(1, len(names)))
		for a, name := range names {
			if name != "-" {
				args[a] = t.interfaces[name]
				if args[a] == nil {
					panic("wayland: unknown protocol interface " + name)
				}
			}
		}
		t.pins.Pin(&args[0])
		msgs[i] = wlMessage{t.text(s.name), t.text(s.signature), &args[0]}
	}
	t.pins.Pin(&msgs[0])
	return &msgs[0], int32(len(msgs))
}

type client struct {
	connect                                             func(uintptr) uintptr
	disconnect                                          func(uintptr)
	fd                                                  func(uintptr) int32
	roundtrip, dispatchPending, prepareRead, readEvents func(uintptr) int32
	prepareReadQueue                                    func(uintptr, uintptr) int32
	cancelRead                                          func(uintptr)
	flush, displayError                                 func(uintptr) int32
	version                                             func(uintptr) uint32
	userData                                            func(uintptr) uintptr
	marshal                                             func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr
	addDispatcher                                       func(uintptr, uintptr, uintptr, uintptr) int32
	destroyProxy                                        func(uintptr)
	createQueue                                         func(uintptr) uintptr
	destroyQueue                                        func(uintptr)
	dispatchQueuePending                                func(uintptr, uintptr) int32
	createWrapper                                       func(uintptr) uintptr
	destroyWrapper                                      func(uintptr)
	setQueue                                            func(uintptr, uintptr)
}

var loadClient = sync.OnceValues(func() (*client, error) {
	lib, err := purego.Dlopen("libwayland-client.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	c := new(client)
	for name, target := range map[string]any{
		"wl_display_connect": &c.connect, "wl_display_disconnect": &c.disconnect,
		"wl_display_get_fd": &c.fd, "wl_display_roundtrip": &c.roundtrip, "wl_display_dispatch_pending": &c.dispatchPending,
		"wl_display_prepare_read": &c.prepareRead, "wl_display_prepare_read_queue": &c.prepareReadQueue,
		"wl_display_read_events": &c.readEvents, "wl_display_cancel_read": &c.cancelRead,
		"wl_display_flush": &c.flush, "wl_display_get_error": &c.displayError,
		"wl_proxy_get_version": &c.version, "wl_proxy_marshal_array_flags": &c.marshal,
		"wl_proxy_add_dispatcher": &c.addDispatcher, "wl_proxy_get_user_data": &c.userData, "wl_proxy_destroy": &c.destroyProxy,
		"wl_display_create_queue": &c.createQueue, "wl_event_queue_destroy": &c.destroyQueue,
		"wl_display_dispatch_queue_pending": &c.dispatchQueuePending,
		"wl_proxy_create_wrapper":           &c.createWrapper, "wl_proxy_wrapper_destroy": &c.destroyWrapper,
		"wl_proxy_set_queue": &c.setQueue,
	} {
		addr, err := purego.Dlsym(lib, name)
		if err != nil {
			purego.Dlclose(lib)
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		purego.RegisterFunc(target, addr)
	}
	return c, nil
})

func ptrValue[T any](ptr *T) uintptr { return uintptr(unsafe.Pointer(ptr)) }

// address is a pointer received from the native ABI, never a Go heap address.
func address(v uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&v)) }
func nativeString(v uintptr) string    { return unix.BytePtrToString((*byte)(address(v))) }

type listener func(op uint32, args []uintptr)

type ownedListener struct {
	p    *Platform
	call func(op uint32, args []uintptr, entered *bool)
}

var (
	nextListener   atomic.Uintptr
	listeners      sync.Map
	ownedListeners sync.Map
	dispatcher     = sync.OnceValue(func() uintptr {
		// The client library is already loaded before any proxy can listen.
		c, _ := loadClient()
		return purego.NewCallback(func(_, proxy uintptr, op uint32, msg *wlMessage, args *uintptr) int32 {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			if msg == nil {
				return 0
			}
			n, _ := scanSignature(msg.signature)
			var slice []uintptr
			if n > 0 && args != nil {
				slice = unsafe.Slice(args, n)
			}
			dispatchListener(c, c.userData(proxy), op, msg, slice)
			return 0
		})
	})
)

func deleteListener(id uintptr) {
	if id == 0 {
		return
	}
	listeners.Delete(id)
	ownedListeners.Delete(id)
}

func scanSignature(sig *byte) (count int, hasOwnedArg bool) {
	if sig == nil {
		return 0, false
	}
	for s := sig; *s != 0; s = (*byte)(unsafe.Add(unsafe.Pointer(s), 1)) {
		if *s >= 'a' && *s <= 'z' {
			count++
			if *s == 'h' || *s == 'n' {
				hasOwnedArg = true
			}
		}
	}
	return count, hasOwnedArg
}

func dispatchListener(c *client, id uintptr, op uint32, msg *wlMessage, args []uintptr) {
	if msg != nil {
		if _, hasOwned := scanSignature(msg.signature); hasOwned {
			dispatchOwnedListener(c, id, op, msg.signature, args)
			return
		}
	}
	raw, ok := listeners.Load(id)
	if !ok {
		return
	}
	if fn, ok := raw.(listener); ok {
		fn(op, args)
	}
}

func dispatchOwnedListener(c *client, id uintptr, op uint32, sig *byte, args []uintptr) {
	raw, ok := ownedListeners.Load(id)
	if !ok {
		if fallback, okFallback := listeners.Load(id); okFallback {
			if fn, okFn := fallback.(listener); okFn {
				fn(op, args)
				return
			}
		}
		// Unlistened proxies may still deliver late events with owned 'h' FDs;
		// close them in pure Go without issuing any FFI destroyProxy call.
		cleanupOwnedArgs(c, nil, sig, args, false)
		return
	}
	ol, ok := raw.(ownedListener)
	if !ok || ol.call == nil {
		cleanupOwnedArgs(c, nil, sig, args, false)
		return
	}
	entered := false
	panicking := true
	defer func() {
		if !entered {
			cleanupOwnedArgs(c, ol.p, sig, args, !panicking)
		}
	}()
	ol.call(op, args, &entered)
	panicking = false
}

func cleanupOwnedArgs(c *client, p *Platform, sig *byte, args []uintptr, allowDestroyProxy bool) {
	if sig == nil {
		return
	}
	argIdx := 0
	for s := sig; *s != 0; s = (*byte)(unsafe.Add(unsafe.Pointer(s), 1)) {
		if *s < 'a' || *s > 'z' {
			continue
		}
		if argIdx >= len(args) {
			return
		}
		switch *s {
		case 'h':
			if fd := int(int32(args[argIdx])); fd >= 0 {
				_ = unix.Close(fd)
			}
		case 'n':
			if allowDestroyProxy && args[argIdx] != 0 &&
				!platform.ActiveFFITripped() && !p.ffiTripped() && !p.skipNativeCleanup() &&
				c != nil && c.destroyProxy != nil {
				c.destroyProxy(args[argIdx])
			}
		}
		argIdx++
	}
}

func (p *Platform) listenerActive(proxy, id uintptr) bool {
	return !p.ffiTripped() && !p.isShuttingDown() && p.tokens[proxy] == id
}

func (p *Platform) flushBeforeListener(proxy, id uintptr, applyCursor bool) bool {
	if p.input != nil && p.input.pendingMotion.valid {
		p.input.flushPendingMotion(applyCursor)
	}
	return p.listenerActive(proxy, id)
}

func (p *Platform) registerListener(proxy uintptr, makeCall func(id uintptr) func(uint32, []uintptr, *bool)) {
	if proxy == 0 {
		return
	}
	id := nextListener.Add(1)
	call := makeCall(id)
	listeners.Store(id, listener(func(op uint32, args []uintptr) {
		call(op, args, nil)
	}))
	ownedListeners.Store(id, ownedListener{p: p, call: call})
	if p.client.addDispatcher(proxy, dispatcher(), 0, id) < 0 {
		deleteListener(id)
		p.err = fmt.Errorf("wayland: cannot register event dispatcher")
		return
	}
	p.tokens[proxy] = id
}

func (p *Platform) listen(proxy uintptr, fn func(uint32, []uintptr)) {
	p.registerListener(proxy, func(id uintptr) func(uint32, []uintptr, *bool) {
		return func(op uint32, args []uintptr, entered *bool) {
			if !p.flushBeforeListener(proxy, id, true) {
				return
			}
			if entered != nil {
				*entered = true
			}
			fn(op, args)
		}
	})
}

func (p *Platform) listenPointer(s *inputSeat, proxy uintptr, fn func(uint32, []uintptr)) {
	p.registerListener(proxy, func(id uintptr) func(uint32, []uintptr, *bool) {
		return func(op uint32, args []uintptr, entered *bool) {
			if !p.listenerActive(proxy, id) {
				return
			}
			switch op {
			case 2, 5: // motion, frame
			case 1: // leave
				if !(len(args) >= 2 && s.pointed != nil && p.windows[args[1]] == s.pointed) {
					if entered != nil {
						*entered = true
					}
					return
				}
				if !p.flushBeforeListener(proxy, id, p.hasOtherSeatPendingMotion(s)) {
					return
				}
			case 0: // enter
				if !p.flushBeforeListener(proxy, id, p.hasOtherSeatPendingMotion(s)) {
					return
				}
			case 3: // button
				if !p.flushBeforeListener(proxy, id, true) {
					return
				}
			default:
				if !s.flushPendingForPointedEvent() || !p.listenerActive(proxy, id) {
					return
				}
			}
			if entered != nil {
				*entered = true
			}
			fn(op, args)
		}
	})
}
func (p *Platform) unlisten(proxy uintptr) {
	if p == nil || proxy == 0 || p.tokens == nil {
		return
	}
	if id := p.tokens[proxy]; id != 0 {
		deleteListener(id)
		delete(p.tokens, proxy)
	}
}

func (p *Platform) unlistenFeedbackLocked(proxy uintptr) {
	if p == nil || proxy == 0 || p.feedbackTokens == nil {
		return
	}
	if id := p.feedbackTokens[proxy]; id != 0 {
		deleteListener(id)
		delete(p.feedbackTokens, proxy)
	}
}

func (p *Platform) flushDisplay() {
	if p == nil || p.skipNativeCleanup() || p.display == 0 || p.client == nil || p.client.flush == nil {
		return
	}
	_ = p.client.flush(p.display)
}

func (p *Platform) forget(proxy uintptr) {
	if p == nil || proxy == 0 {
		return
	}
	delete(p.proxies, proxy)
	p.unlisten(proxy)
}
func (p *Platform) destroy(proxy uintptr) {
	if p == nil || proxy == 0 {
		return
	}
	if p.skipNativeCleanup() {
		p.unlisten(proxy)
		return
	}
	p.forget(proxy)
	if p.client != nil && p.client.destroyProxy != nil {
		p.client.destroyProxy(proxy)
	}
}
func (p *Platform) release(proxy uintptr, opcode uint32) {
	if p == nil || proxy == 0 {
		return
	}
	if p.skipNativeCleanup() {
		p.unlisten(proxy)
		return
	}
	p.forget(proxy)
	if p.client != nil && p.client.marshal != nil && p.client.version != nil {
		p.client.marshal(proxy, opcode, nil, p.client.version(proxy), 1, nil)
	}
}
func (p *Platform) create(proxy uintptr, opcode uint32, name string, args ...uintptr) uintptr {
	return p.construct(proxy, opcode, name, p.client.version(proxy), args)
}
func (p *Platform) construct(proxy uintptr, opcode uint32, name string, version uint32, args []uintptr) uintptr {
	v := p.client.marshal(proxy, opcode, descriptions().interfaces[name], version, 0, unsafe.SliceData(args))
	if v == 0 {
		p.err = fmt.Errorf("wayland: creating %s failed", name)
	} else {
		p.proxies[v] = struct{}{}
	}
	return v
}
func (p *Platform) send(proxy uintptr, opcode uint32, args ...uintptr) {
	p.client.marshal(proxy, opcode, nil, p.client.version(proxy), 0, unsafe.SliceData(args))
}

func (p *Platform) newWrapper(proxy uintptr) uintptr {
	if proxy == 0 || p.feedbackQueue == 0 || p.client.createWrapper == nil || p.client.setQueue == nil {
		return 0
	}
	w := p.client.createWrapper(proxy)
	if w != 0 {
		p.client.setQueue(w, p.feedbackQueue)
	}
	return w
}

func (p *Platform) destroyWrapper(wrapper uintptr) {
	if p == nil || wrapper == 0 || p.skipNativeCleanup() {
		return
	}
	if p.client != nil && p.client.destroyWrapper != nil {
		p.client.destroyWrapper(wrapper)
	}
}

// createFeedback creates a feedback proxy off the UI thread without touching
// p.proxies or p.err.
func (p *Platform) createFeedback(proxy uintptr, opcode uint32, name string, args ...uintptr) uintptr {
	return p.client.marshal(proxy, opcode, descriptions().interfaces[name], p.client.version(proxy), 0, unsafe.SliceData(args))
}

// listenFeedbackLocked registers a feedback listener; caller must hold p.feedbackMu.
func (p *Platform) listenFeedbackLocked(proxy uintptr, fn func(uint32, []uintptr)) bool {
	if proxy == 0 {
		return false
	}
	id := nextListener.Add(1)
	onMainQueue := p.feedbackQueue == 0 || p.client.createWrapper == nil || p.client.setQueue == nil
	if !onMainQueue {
		listeners.Store(id, listener(fn))
	} else {
		call := func(op uint32, args []uintptr, entered *bool) {
			if p.input != nil && p.input.pendingMotion.valid {
				p.input.flushPendingMotion(true)
			}
			p.feedbackMu.Lock()
			active := p.feedbackTokens[proxy] == id
			p.feedbackMu.Unlock()
			if !active || p.ffiTripped() || p.isShuttingDown() {
				return
			}
			if entered != nil {
				*entered = true
			}
			fn(op, args)
		}
		listeners.Store(id, listener(func(op uint32, args []uintptr) {
			call(op, args, nil)
		}))
		ownedListeners.Store(id, ownedListener{p: p, call: call})
	}
	if p.client.addDispatcher(proxy, dispatcher(), 0, id) < 0 {
		deleteListener(id)
		return false
	}
	if p.feedbackTokens == nil {
		p.feedbackTokens = make(map[uintptr]uintptr)
	}
	p.feedbackTokens[proxy] = id
	return true
}

// destroyFeedbackLocked unregisters a feedback listener and destroys its proxy
// when native cleanup is allowed; caller must hold p.feedbackMu.
func (p *Platform) destroyFeedbackLocked(proxy uintptr) {
	if p == nil || proxy == 0 {
		return
	}
	p.unlistenFeedbackLocked(proxy)
	if p.skipNativeCleanup() {
		// Retain the key with a zero listener token so releaseNativeResources
		// can still destroy the native proxy if sibling holds clear before
		// shutdown crosses its abandoning decision point.
		if p.feedbackTokens == nil {
			p.feedbackTokens = make(map[uintptr]uintptr)
		}
		p.feedbackTokens[proxy] = 0
		return
	}
	if p.feedbackTokens != nil {
		delete(p.feedbackTokens, proxy)
	}
	if p.client != nil && p.client.destroyProxy != nil {
		p.client.destroyProxy(proxy)
	}
}
