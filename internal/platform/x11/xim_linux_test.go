//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// XIM protocol opcodes (The Input Method Protocol, section 6).
const (
	ximConnect             = 1
	ximConnectReply        = 2
	ximDisconnect          = 3
	ximDisconnectReply     = 4
	ximOpen                = 30
	ximOpenReply           = 31
	ximClose               = 32
	ximCloseReply          = 33
	ximSetEventMask        = 37
	ximEncodingNegotiation = 38
	ximEncodingReply       = 39
	ximQueryExtension      = 40
	ximQueryExtensionReply = 41
	ximSetIMValues         = 42
	ximSetIMValuesReply    = 43
	ximGetIMValues         = 44
	ximGetIMValuesReply    = 45
	ximCreateIC            = 50
	ximCreateICReply       = 51
	ximDestroyIC           = 52
	ximDestroyICReply      = 53
	ximSetICValues         = 54
	ximSetICValuesReply    = 55
	ximGetICValues         = 56
	ximGetICValuesReply    = 57
	ximSetICFocus          = 58
	ximUnsetICFocus        = 59
	ximForwardEvent        = 60
	ximSync                = 61
	ximSyncReply           = 62
	ximCommit              = 63
	ximResetIC             = 64
	ximResetICReply        = 65
	ximOpPreeditStart      = 73
	ximOpPreeditStartReply = 74
	ximOpPreeditDraw       = 75
	ximOpPreeditCaret      = 76
	ximOpPreeditCaretReply = 77
	ximOpPreeditDone       = 78
)

const fakeXIMName = "ambitest"

type ximAttr struct {
	typ  uint16
	name string
}

// fakeICAttrs are the IC attributes the fake server announces; an
// attribute's ID is its index.
var fakeICAttrs = []ximAttr{
	{3, "inputStyle"}, {5, "clientWindow"}, {5, "focusWindow"}, {3, "filterEvents"},
	{0x7fff, "preeditAttributes"}, {0x7fff, "statusAttributes"}, {12, "spotLocation"},
	{11, "area"}, {11, "areaNeeded"}, {3, "foreground"}, {3, "background"},
	{13, "fontSet"}, {3, "lineSpace"}, {0, "separatorofNestedList"},
}

// fakeXIM is a minimal XIM server (X transport 0.0, protocol 1.0) on its own
// X connection: enough for XOpenIM, XCreateIC, focus, spot, commits and
// teardown. kill closes the connection, which is what a crashing server
// looks like to clients.
type fakeXIM struct {
	x       *xlibAPI
	dpy     uintptr
	root    uint64
	win     uint64 // selection owner of @server=NAME
	a       struct{ servers, server, locales, transport, xconnect, protocol, moredata uint64 }
	conns   map[uint64]uint64 // server comm window -> client comm window
	partial map[uint64][]byte // ClientMessage chunks of a message being received
	held    map[uint64][]byte // property data not yet consumed, by atom
	seq     int
	styles  []uint32 // queryInputStyle; none makes clients fall back to XIMPreeditNothing
	// forwardKeys makes new contexts forward key presses and releases to
	// the server (XIM_SET_EVENT_MASK), which swallows them.
	forwardKeys bool
	// syncCommit, when set, is committed with the synchronous flag while
	// handling XIM_RESET_IC, like fcitx5 in sync mode; until the client's
	// XIM_SYNC_REPLY the server then answers nothing (requests are held, and
	// counted in early, for up to 3 s).
	syncCommit string
	// stallValues makes the server leave XIM_SET_IC_VALUES unanswered until
	// a PropertyNotify on the root window (any) or, after 5 s, on its own,
	// like fcitx5 5.1 holding a request until another X event wakes it.
	// stallEnd records which one ended the last stall.
	stallValues bool
	stalled     *heldMsg
	stalledAt   time.Time
	stallEnd    string
	awaitSync   time.Time
	heldMsgs    []heldMsg
	early       int
	calls       chan func()
	stop        chan struct{}
	done        chan struct{}

	mu     sync.Mutex // guards the fields below, read by tests
	nextIC uint16
	ics    map[uint16]*fakeIC
	ops    []byte
}

type fakeIC struct {
	id            uint16
	conn          uint64
	client, focus uint64
	style         uint32
	focused       bool
	spot          xPoint
	spotSet       bool
}

func startFakeXIM(t *testing.T, x *xlibAPI, styles ...uint32) *fakeXIM {
	t.Helper()
	f := &fakeXIM{
		x: x, styles: styles, conns: map[uint64]uint64{}, partial: map[uint64][]byte{}, held: map[uint64][]byte{},
		calls: make(chan func()), stop: make(chan struct{}), done: make(chan struct{}),
		ics: map[uint16]*fakeIC{},
	}
	if f.dpy = x.openDisplay(0); f.dpy == 0 {
		t.Fatal("fake XIM server: cannot open display")
	}
	f.root = x.rootWindow(f.dpy, x.defaultScreen(f.dpy))
	in := func(name string) uint64 { return x.internAtom(f.dpy, name, 0) }
	f.a.servers, f.a.server = in("XIM_SERVERS"), in("@server="+fakeXIMName)
	f.a.locales, f.a.transport = in("LOCALES"), in("TRANSPORT")
	f.a.xconnect, f.a.protocol, f.a.moredata = in("_XIM_XCONNECT"), in("_XIM_PROTOCOL"), in("_XIM_MOREDATA")
	var attrs xSetWindowAttributes
	f.win = x.createWindow(f.dpy, f.root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, 0, &attrs)
	x.setSelectionOwner(f.dpy, f.a.server, f.win, 0)
	x.selectInput(f.dpy, f.root, maskPropertyChange) // see stallValues
	// Rewriting XIM_SERVERS is how a (re)started server announces itself.
	list := []uint64{f.a.server}
	x.changeProperty(f.dpy, f.root, f.a.servers, xaAtom, 32, propModeReplace, (*byte)(unsafe.Pointer(&list[0])), 1)
	x.sync(f.dpy, 0)
	go f.loop()
	return f
}

// kill stops the server like a crash: its connection, windows and
// selection go away at once.
func (f *fakeXIM) kill() {
	if f.dpy == 0 {
		return
	}
	close(f.stop)
	<-f.done
	f.x.closeDisplay(f.dpy)
	f.dpy = 0
}

// removeXIMServers deletes XIM_SERVERS so later clients of the shared test
// X server do not look for the fake server.
func removeXIMServers(x *xlibAPI) {
	d := x.openDisplay(0)
	if d == 0 {
		return
	}
	x.deleteProperty(d, x.rootWindow(d, x.defaultScreen(d)), x.internAtom(d, "XIM_SERVERS", 0))
	x.sync(d, 0)
	x.closeDisplay(d)
}

func (f *fakeXIM) loop() {
	defer close(f.done)
	var ev xEvent
	for {
		select {
		case <-f.stop:
			return
		case fn := <-f.calls:
			fn()
			continue
		default:
		}
		if f.stalled != nil && time.Since(f.stalledAt) > 5*time.Second {
			f.endStall("timeout")
		}
		if !f.awaitSync.IsZero() && time.Since(f.awaitSync) > 3*time.Second {
			f.releaseHeld() // do not hang a client that never acknowledges
		}
		if f.x.pending(f.dpy) == 0 {
			time.Sleep(time.Millisecond)
			continue
		}
		f.x.nextEvent(f.dpy, &ev)
		f.event(&ev)
	}
}

// do runs fn on the server goroutine.
func (f *fakeXIM) do(fn func()) {
	done := make(chan struct{})
	f.calls <- func() { defer close(done); fn() }
	<-done
}

func (f *fakeXIM) event(ev *xEvent) {
	x := f.x
	switch ev.any().Type {
	case evPropertyNotify:
		if f.stalled != nil && ev.any().Window == f.root {
			f.endStall("wake")
		}
	case evSelectionRequest:
		req := eventAs[xSelectionRequestEvent](ev)
		var data string
		switch req.Target {
		case f.a.locales:
			data = "@locale=C,POSIX,C.UTF-8,C.utf8,en_US.UTF-8,en_US.utf8,en_US,en.UTF-8,en"
		case f.a.transport:
			data = "@transport=X/"
		}
		prop := req.Property
		if data != "" {
			b := []byte(data)
			x.changeProperty(f.dpy, req.Requestor, prop, req.Target, 8, propModeReplace, &b[0], int32(len(b)))
		} else {
			prop = 0
		}
		var reply xEvent
		n := eventAs[xSelectionEvent](&reply)
		n.Type, n.Window, n.Selection, n.Target, n.Property, n.Time = evSelectionNotify, req.Requestor, req.Selection, req.Target, prop, req.Time
		x.sendEvent(f.dpy, req.Requestor, 0, 0, &reply)
		x.flush(f.dpy)
	case evClientMessage:
		cm := eventAs[xClientMessageEvent](ev)
		switch {
		case cm.MessageType == f.a.xconnect && cm.Window == f.win:
			client := uint64(cm.Data[0])
			var attrs xSetWindowAttributes
			comm := x.createWindow(f.dpy, f.root, 0, 0, 1, 1, 0, 0, classInputOnly, 0, 0, &attrs)
			f.conns[comm] = client
			var reply xEvent
			r := eventAs[xClientMessageEvent](&reply)
			r.Type, r.Window, r.MessageType, r.Format = evClientMessage, client, f.a.xconnect, 32
			r.Data[0] = int64(comm) // transport version 0.0: ClientMessage and property transfers
			x.sendEvent(f.dpy, client, 0, 0, &reply)
			x.flush(f.dpy)
		case cm.MessageType == f.a.protocol || cm.MessageType == f.a.moredata:
			f.receive(cm)
		}
	}
}

// receive reassembles a client message: format 8 carries up to 20 bytes
// inline, format 32 names a property on the server's comm window.
func (f *fakeXIM) receive(cm *xClientMessageEvent) {
	conn := cm.Window
	if _, ok := f.conns[conn]; !ok {
		return
	}
	var msg []byte
	if cm.Format == 8 {
		f.partial[conn] = append(f.partial[conn], unsafe.Slice((*byte)(unsafe.Pointer(&cm.Data[0])), 20)...)
		if cm.MessageType == f.a.moredata {
			return
		}
		buf := f.partial[conn]
		delete(f.partial, conn)
		msg = buf[:min(len(buf), 4+4*int(binary.LittleEndian.Uint16(buf[2:])))]
	} else {
		length, atom := int(cm.Data[0]), uint64(cm.Data[1])
		f.held[atom] = append(f.held[atom], readProperty(f.x, f.dpy, conn, atom)...)
		if len(f.held[atom]) < length {
			return
		}
		msg, f.held[atom] = f.held[atom][:length], f.held[atom][length:]
	}
	if len(msg) >= 4 {
		f.handle(conn, msg)
	}
}

func readProperty(x *xlibAPI, dpy uintptr, w, prop uint64) []byte {
	var typ, nitems, after uint64
	var format int32
	var data *byte
	if x.getWindowProperty(dpy, w, prop, 0, 1<<20, 1, anyPropertyType, &typ, &format, &nitems, &after, &data) != 0 || data == nil {
		return nil
	}
	defer x.free(unsafe.Pointer(data))
	return append([]byte(nil), unsafe.Slice(data, int(nitems))...)
}

// send writes one message to the client through a fresh property.
func (f *fakeXIM) send(conn uint64, op byte, body []byte) {
	if len(body)%4 != 0 {
		panic(fmt.Sprintf("XIM message %d: body of %d bytes", op, len(body)))
	}
	client := f.conns[conn]
	msg := append([]byte{op, 0, 0, 0}, body...)
	binary.LittleEndian.PutUint16(msg[2:], uint16(len(body)/4))
	f.seq++
	atom := f.x.internAtom(f.dpy, fmt.Sprintf("_AMBI_TEST_XIM_%d", f.seq), 0)
	f.x.changeProperty(f.dpy, client, atom, xaString, 8, propModeReplace, &msg[0], int32(len(msg)))
	var ev xEvent
	cm := eventAs[xClientMessageEvent](&ev)
	cm.Type, cm.Window, cm.MessageType, cm.Format = evClientMessage, client, f.a.protocol, 32
	cm.Data[0], cm.Data[1] = int64(len(msg)), int64(atom)
	f.x.sendEvent(f.dpy, client, 0, 0, &ev)
	f.x.flush(f.dpy)
}

func put16(b []byte, v ...uint16) []byte {
	for _, x := range v {
		b = binary.LittleEndian.AppendUint16(b, x)
	}
	return b
}

func pad4(b []byte, n int) []byte { return append(b, make([]byte, (4-n%4)%4)...) }

// attrList encodes LISTofXIMATTR / LISTofXICATTR.
func attrList(attrs []ximAttr) []byte {
	var b []byte
	for id, a := range attrs {
		b = put16(b, uint16(id), a.typ, uint16(len(a.name)))
		b = pad4(append(b, a.name...), 2+len(a.name))
	}
	return b
}

type heldMsg struct {
	conn uint64
	msg  []byte
}

// releaseHeld handles the requests held while waiting for XIM_SYNC_REPLY.
func (f *fakeXIM) releaseHeld() {
	f.awaitSync = time.Time{}
	held := f.heldMsgs
	f.heldMsgs = nil
	for _, h := range held {
		f.handle(h.conn, h.msg)
	}
}

// endStall answers the held XIM_SET_IC_VALUES.
func (f *fakeXIM) endStall(by string) {
	h := f.stalled
	f.stalled = nil
	f.mu.Lock()
	f.stallEnd = by
	f.mu.Unlock()
	f.send(h.conn, ximSetICValuesReply, h.msg)
}

func (f *fakeXIM) handle(conn uint64, msg []byte) {
	op, b := msg[0], msg[4:]
	if !f.awaitSync.IsZero() && op != ximSyncReply {
		f.mu.Lock()
		f.early++
		f.mu.Unlock()
		f.heldMsgs = append(f.heldMsgs, heldMsg{conn, msg})
		return
	}
	u16 := func(i int) uint16 {
		if i+2 > len(b) {
			return 0
		}
		return binary.LittleEndian.Uint16(b[i:])
	}
	f.mu.Lock()
	f.ops = append(f.ops, op)
	f.mu.Unlock()
	imid, icid := u16(0), u16(2)
	switch op {
	case ximConnect:
		f.send(conn, ximConnectReply, put16(nil, 1, 0))
	case ximDisconnect:
		f.send(conn, ximDisconnectReply, nil)
		f.x.destroyWindow(f.dpy, conn)
		f.x.flush(f.dpy)
		delete(f.conns, conn)
	case ximOpen:
		im, ic := attrList([]ximAttr{{10, "queryInputStyle"}}), attrList(fakeICAttrs)
		body := put16(nil, 1, uint16(len(im)))
		body = put16(append(body, im...), uint16(len(ic)), 0)
		f.send(conn, ximOpenReply, append(body, ic...))
	case ximClose:
		f.send(conn, ximCloseReply, put16(nil, imid, 0))
	case ximQueryExtension:
		f.send(conn, ximQueryExtensionReply, put16(nil, imid, 0))
	case ximEncodingNegotiation:
		// Name category, index 1: COMPOUND_TEXT, the second name Xlib offers.
		f.send(conn, ximEncodingReply, put16(nil, imid, 0, 1, 0))
	case ximSetIMValues:
		f.send(conn, ximSetIMValuesReply, put16(nil, imid, 0))
	case ximGetIMValues:
		// IM attribute 0 is queryInputStyle (XIMStyles: count, pad, styles).
		var attrs []byte
		if len(f.styles) > 0 {
			v := put16(nil, uint16(len(f.styles)), 0)
			for _, s := range f.styles {
				v = binary.LittleEndian.AppendUint32(v, s)
			}
			attrs = append(put16(nil, 0, uint16(len(v))), v...)
		}
		f.send(conn, ximGetIMValuesReply, append(put16(nil, imid, uint16(len(attrs))), attrs...))
	case ximCreateIC:
		ic := &fakeIC{conn: conn}
		f.mu.Lock()
		parseICAttrs(ic, b[4:min(len(b), 4+int(u16(2)))])
		f.nextIC++
		ic.id = f.nextIC
		f.ics[ic.id] = ic
		f.mu.Unlock()
		f.send(conn, ximCreateICReply, put16(nil, imid, ic.id))
		if f.forwardKeys {
			body := put16(nil, imid, ic.id)
			body = binary.LittleEndian.AppendUint32(body, maskKeyPress|maskKeyRelease)
			f.send(conn, ximSetEventMask, binary.LittleEndian.AppendUint32(body, 0))
		}
	case ximDestroyIC:
		f.mu.Lock()
		delete(f.ics, icid)
		f.mu.Unlock()
		f.send(conn, ximDestroyICReply, put16(nil, imid, icid))
	case ximSetICValues:
		f.mu.Lock()
		if ic := f.ics[icid]; ic != nil {
			parseICAttrs(ic, b[8:min(len(b), 8+int(u16(4)))])
		}
		f.mu.Unlock()
		if f.stallValues {
			f.stalled, f.stalledAt = &heldMsg{conn, put16(nil, imid, icid)}, time.Now()
			return
		}
		f.send(conn, ximSetICValuesReply, put16(nil, imid, icid))
	case ximGetICValues:
		// Xlib asks for filterEvents in XGetICValues and before every focus
		// change; answer it like real servers (KeyPress|KeyRelease).
		var attrs []byte
		for i := 6; i+2 <= min(len(b), 6+int(u16(4))); i += 2 {
			if id := u16(i); int(id) < len(fakeICAttrs) && fakeICAttrs[id].name == "filterEvents" {
				attrs = binary.LittleEndian.AppendUint32(put16(attrs, id, 4), maskKeyPress|maskKeyRelease)
			}
		}
		f.send(conn, ximGetICValuesReply, append(put16(nil, imid, icid, uint16(len(attrs)), 0), attrs...))
	case ximSetICFocus, ximUnsetICFocus:
		f.mu.Lock()
		if ic := f.ics[icid]; ic != nil {
			ic.focused = op == ximSetICFocus
		}
		f.mu.Unlock()
	case ximResetIC:
		if f.syncCommit != "" {
			text := "\x1b%G" + f.syncCommit + "\x1b%@"
			body := put16(nil, imid, icid, 3 /* XimSYNCHRONUS|XimLookupChars */, uint16(len(text)))
			f.send(conn, ximCommit, pad4(append(body, text...), len(text)))
			f.awaitSync = time.Now()
		}
		f.send(conn, ximResetICReply, put16(nil, imid, icid, 0, 0))
	case ximSyncReply:
		f.releaseHeld()
	case ximSync:
		f.send(conn, ximSyncReply, put16(nil, imid, icid))
	}
}

// parseICAttrs decodes a LISTofXICATTRIBUTE, descending into nested lists.
func parseICAttrs(ic *fakeIC, b []byte) {
	for len(b) >= 4 {
		id, n := binary.LittleEndian.Uint16(b), int(binary.LittleEndian.Uint16(b[2:]))
		if 4+n > len(b) {
			return
		}
		v := b[4 : 4+n]
		if int(id) < len(fakeICAttrs) {
			switch fakeICAttrs[id].name {
			case "inputStyle":
				ic.style = binary.LittleEndian.Uint32(v)
			case "clientWindow":
				ic.client = uint64(binary.LittleEndian.Uint32(v))
			case "focusWindow":
				ic.focus = uint64(binary.LittleEndian.Uint32(v))
			case "preeditAttributes", "statusAttributes":
				parseICAttrs(ic, v)
			case "spotLocation":
				ic.spot = xPoint{int16(binary.LittleEndian.Uint16(v)), int16(binary.LittleEndian.Uint16(v[2:]))}
				ic.spotSet = true
			}
		}
		b = b[min(len(b), 4+n+(4-n%4)%4):]
	}
}

// commit sends committed text to an input context, as COMPOUND_TEXT with
// non-ASCII text in a UTF-8 segment.
func (f *fakeXIM) commit(ic fakeIC, text string) {
	for _, r := range text {
		if r >= 0x80 {
			text = "\x1b%G" + text + "\x1b%@"
			break
		}
	}
	f.do(func() {
		body := put16(nil, 1, ic.id, 2 /* XimLookupChars */, uint16(len(text)))
		f.send(ic.conn, ximCommit, pad4(append(body, text...), len(text)))
	})
}

// preeditStart, preeditDraw, preeditCaret and preeditDone send the
// on-the-spot preedit callbacks to an input context. Positions are in
// characters; text is COMPOUND_TEXT, so non-Latin-1 text is sent as a UTF-8
// segment (ESC % G ... ESC % @). A nil text deletes the changed range.
func (f *fakeXIM) preeditStart(ic fakeIC) {
	f.do(func() { f.send(ic.conn, ximOpPreeditStart, put16(nil, 1, ic.id)) })
}

func (f *fakeXIM) preeditDraw(ic fakeIC, caret, chgFirst, chgLength int, text *string) {
	f.do(func() {
		var s []byte
		status := uint32(2) // no feedback
		if text == nil {
			status |= 1 // no string
		} else if *text != "" {
			s = []byte("\x1b%G" + *text + "\x1b%@")
		}
		body := put16(nil, 1, ic.id)
		for _, v := range []uint32{uint32(caret), uint32(chgFirst), uint32(chgLength), status} {
			body = binary.LittleEndian.AppendUint32(body, v)
		}
		body = pad4(append(put16(body, uint16(len(s))), s...), 2+len(s))
		f.send(ic.conn, ximOpPreeditDraw, put16(body, 0, 0))
	})
}

func (f *fakeXIM) preeditCaret(ic fakeIC, position, direction int) {
	f.do(func() {
		body := put16(nil, 1, ic.id)
		for _, v := range []uint32{uint32(position), uint32(direction), 0} {
			body = binary.LittleEndian.AppendUint32(body, v)
		}
		f.send(ic.conn, ximOpPreeditCaret, body)
	})
}

func (f *fakeXIM) preeditDone(ic fakeIC) {
	f.do(func() { f.send(ic.conn, ximOpPreeditDone, put16(nil, 1, ic.id)) })
}

// ic returns the context created for client window w.
func (f *fakeXIM) ic(w uint64) (fakeIC, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ic := range f.ics {
		if ic.client == w {
			return *ic, true
		}
	}
	return fakeIC{}, false
}

// count returns how many messages with opcode op the server received.
func (f *fakeXIM) count(op byte) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, o := range f.ops {
		if o == op {
			n++
		}
	}
	return n
}

func (f *fakeXIM) received(op byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.ops, op)
}

// TestX11InputMethodServer runs the platform against an XIM server that
// starts after the application, crashes and comes back. Xlib frees the XIM
// and its XICs by itself when the server dies; the platform must drop them
// (XNDestroyCallback) instead of using freed memory, keep typing working
// and reconnect when the server returns.
func TestX11InputMethodServer(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XMODIFIERS", "@im="+fakeXIMName)
	var srv *fakeXIM
	t.Cleanup(func() {
		if srv != nil {
			srv.kill()
		}
		removeXIMServers(x)
	})
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		h.do(func() {
			if p.im == 0 || p.imPreferred {
				t.Errorf("without a server: im %#x, preferred %v; want the built-in fallback", p.im, p.imPreferred)
			}
		})
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "xim", Width: 300, Height: 200}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 1, ID: "field", X: 10, Y: 20, W: 120, H: 24}) })
		wantSpot := xPoint{clampInt16(10 * p.scale), clampInt16(44 * p.scale)}

		// waitIC waits until the server has a focused context for the
		// window that carries the field's spot.
		waitIC := func(what string) fakeIC {
			h.t.Helper()
			var ic fakeIC
			h.waitFor(what, func() bool {
				var ok bool
				ic, ok = srv.ic(w.id)
				return ok && ic.focused && ic.spotSet && ic.focus == w.id
			}, func() string { return fmt.Sprintf("context %+v, platform im %#x ic %#x", ic, p.im, w.ic) })
			h.t.Logf("%s: %+v", what, ic)
			if ic.spot != wantSpot || ic.style != ximPreeditNothing|ximStatusNothing {
				h.t.Errorf("%s: spot %+v style %#x, want spot %+v", what, ic.spot, ic.style, wantSpot)
			}
			return ic
		}
		commit := func(ic fakeIC, text string) {
			h.t.Helper()
			srv.commit(ic, text)
			h.waitFor("committed "+text, func() bool { return slices.Contains(r.texts, text) },
				func() string { return fmt.Sprintf("texts %q keys %+v", r.texts, r.keys) })
		}

		// The configured server starts after the application.
		srv = startFakeXIM(t, x)
		ic := waitIC("context on the late server")
		h.do(func() {
			if p.im == 0 || !p.imPreferred {
				t.Errorf("after the server started: im %#x, preferred %v", p.im, p.imPreferred)
			}
		})
		commit(ic, "late")

		// The server crashes. Xlib frees the XIM and XICs; the platform
		// falls back to the built-in method and typing keeps working.
		srv.kill()
		h.waitFor("fallback input method", func() bool { return p.im != 0 && !p.imPreferred && w.ic != 0 })
		h.do(func() { r.texts = nil })
		tx.tap('a')
		h.waitFor("typing without the server", func() bool { return slices.Contains(r.texts, "a") },
			func() string { return fmt.Sprintf("texts %q keys %+v", r.texts, r.keys) })

		// It comes back; the window gets a new, focused context.
		srv = startFakeXIM(t, x)
		ic = waitIC("context on the restarted server")
		commit(ic, "back")

		// Moving to another field resets the context (drops a composition).
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 2, ID: "field2", X: 10, Y: 20, W: 120, H: 24}) })
		h.waitFor("reset on field change", func() bool { return srv.received(ximResetIC) })

		// Losing window focus unfocuses the context.
		tx.setFocus(tx.dpy, 0, 0, 0)
		tx.sync()
		h.waitFor("context unfocused", func() bool { c, ok := srv.ic(w.id); return ok && !c.focused })
	})
	// Shutdown destroyed the context and closed the IM on the live server.
	if srv != nil {
		srv.mu.Lock()
		t.Logf("restarted server received opcodes %v", srv.ops)
		left := len(srv.ics)
		srv.mu.Unlock()
		if left != 0 || !srv.received(ximDestroyIC) || !srv.received(ximDisconnect) {
			t.Errorf("shutdown left %d contexts (destroy received %v)", left, srv.received(ximDestroyIC))
		}
	}
}

// TestX11OnTheSpotPreedit uses an input method that offers
// XIMPreeditCallbacks: the context takes that style (still with the spot
// for the candidate window), and the composition the server draws reaches
// the handler as Preedit, outside Xlib calls; commits still arrive as Text.
func TestX11OnTheSpotPreedit(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XMODIFIERS", "@im="+fakeXIMName)
	srv := startFakeXIM(t, x, ximPreeditNothing|ximStatusNothing, ximPreeditCallbacks|ximStatusNothing)
	srv.do(func() { srv.forwardKeys = true })
	t.Cleanup(func() {
		srv.kill()
		removeXIMServers(x)
	})
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "preedit", Width: 300, Height: 200}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		h.do(func() {
			w.SetTextInput(&platform.TextInput{Session: 1, ID: "field", X: 10, Y: 20, W: 120, H: 24, CaretX: 30, CaretY: 22, CaretH: 20})
		})
		wantSpot := xPoint{clampInt16(30 * p.scale), clampInt16(42 * p.scale)}
		var ic fakeIC
		h.waitFor("on-the-spot context", func() bool {
			var ok bool
			ic, ok = srv.ic(w.id)
			return ok && ic.focused && ic.spotSet
		}, func() string { return fmt.Sprintf("context %+v", ic) })
		if ic.style != ximPreeditCallbacks|ximStatusNothing || ic.spot != wantSpot {
			t.Errorf("style %#x spot %+v, want on-the-spot with spot %+v", ic.style, ic.spot, wantSpot)
		}
		last := func() preeditCall {
			if len(r.preedits) == 0 {
				return preeditCall{caret: -1}
			}
			return r.preedits[len(r.preedits)-1]
		}
		want := func(what string, text string, caret int) {
			h.t.Helper()
			h.waitFor(what, func() bool { return last() == preeditCall{text, caret} },
				func() string { return fmt.Sprintf("preedits %+v", r.preedits) })
		}
		str := func(s string) *string { return &s }
		consume := func(sym uint64) {
			t.Helper()
			before := srv.count(ximForwardEvent)
			tx.tap(sym)
			h.waitFor("key forwarded to XIM", func() bool { return srv.count(ximForwardEvent) > before })
		}

		srv.preeditStart(ic)
		h.waitFor("start reply", func() bool { return srv.received(ximOpPreeditStartReply) })
		srv.preeditDraw(ic, 2, 0, 0, str("ni"))
		want("draw", "ni", 2)
		srv.preeditDraw(ic, 1, 0, 2, str("你好"))
		want("replace", "你好", len("你"))
		srv.preeditCaret(ic, 2, ximAbsolutePosition)
		want("caret", "你好", len("你好"))
		h.waitFor("caret reply", func() bool { return srv.received(ximOpPreeditCaretReply) })
		srv.preeditCaret(ic, 0, ximBackwardChar)
		want("caret back", "你好", len("你"))
		consume(xkEscape)
		srv.preeditDraw(ic, 0, 0, 2, nil)
		srv.preeditDone(ic)
		want("cleared", "", 0)
		srv.commit(ic, "ok")
		h.waitFor("commit", func() bool { return slices.Contains(r.texts, "ok") })

		// Changing Session silently retires a composition in progress and resets XIC (D4676).
		srv.preeditDraw(ic, 1, 0, 0, str("x"))
		want("second composition", "x", 1)
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 2, ID: "field2", X: 10, Y: 60, W: 120, H: 24}) })
		h.waitFor("reset on field change", func() bool { return srv.received(ximResetIC) })

		// ibus-x11 commits without clearing the preedit (no PREEDIT_DRAW
		// or PREEDIT_DONE follows): the commit atomically ends the composition
		// via IMECommit without emitting a separate Preedit("").
		srv.preeditStart(ic)
		srv.preeditDraw(ic, 2, 0, 0, str("你好"))
		want("ibus-style composition", "你好", len("你好"))
		consume(xkReturn)
		h.do(func() { r.log = nil })
		srv.commit(ic, "你好")
		h.waitFor("commit ends the composition", func() bool { return slices.Equal(r.log, []string{"imecommit:你好"}) },
			func() string { return fmt.Sprintf("calls %q", r.log) })
		// The input method's next draw still replaces its old length.
		srv.preeditDraw(ic, 1, 0, 2, str("n"))
		want("next composition", "n", 1)
		h.do(func() {
			for _, key := range r.keys {
				if key.Down && (key.Key == "enter" || key.Key == "escape") {
					t.Errorf("XIM-consumed key reached the window: %+v", key)
				}
			}
		})
	})
}

// TestX11SecureFieldBypassesIM: in a password field the input method gets
// neither the context focus nor the keystrokes, and shows no composition;
// text comes from the keyboard layout and a late commit is dropped.
// Leaving the field gives the input method back.
func TestX11SecureFieldBypassesIM(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XMODIFIERS", "@im="+fakeXIMName)
	srv := startFakeXIM(t, x, ximPreeditCallbacks|ximStatusNothing)
	srv.do(func() { srv.forwardKeys = true })
	t.Cleanup(func() {
		srv.kill()
		removeXIMServers(x)
	})
	runHarness(t, func(h *harness) {
		tx := h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "secure", Width: 300, Height: 200}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		field := func(id string, secure bool) {
			var sess uint64
			if !secure {
				sess = 1
				for i := 0; i < len(id); i++ {
					sess = sess*131 + uint64(id[i])
				}
			}
			h.do(func() {
				w.SetTextInput(&platform.TextInput{Session: sess, ID: id, X: 10, Y: 20, W: 120, H: 24, Secure: secure})
			})
		}
		focused := func(want bool) func() bool {
			return func() bool { ic, ok := srv.ic(w.id); return ok && ic.focused == want }
		}
		dump := func() string { return fmt.Sprintf("texts %q preedits %+v", r.texts, r.preedits) }

		// A normal field: keys go to the input method, which composes.
		field("name", false)
		h.waitFor("context focused", focused(true))
		ic, _ := srv.ic(w.id)
		tx.tap('a')
		h.waitFor("key forwarded to the input method", func() bool { return srv.count(ximForwardEvent) > 0 })
		pre := "x"
		srv.preeditDraw(ic, 1, 0, 0, &pre)
		h.waitFor("composition", func() bool { return len(r.preedits) > 0 && r.preedits[len(r.preedits)-1].text == "x" }, dump)

		// The password field: composition retired silently, context unfocused,
		// keys decoded locally and never forwarded (D4676).
		field("pw", true)
		h.waitFor("context unfocused", focused(false))
		h.do(func() {
			if len(w.preedit) != 0 || w.preeditDirty {
				t.Errorf("password field retained preedit: %q dirty=%v", string(w.preedit), w.preeditDirty)
			}
			r.preedits = nil
		})
		forwards := srv.count(ximForwardEvent)
		h.do(func() { r.texts = nil })
		tx.tap('b')
		tx.tap('c')
		h.waitFor("typed text", func() bool { return slices.Equal(r.texts, []string{"b", "c"}) }, dump)
		// A late composition and commit from the input method are dropped.
		late := "y"
		srv.preeditDraw(ic, 1, 0, 0, &late)
		srv.commit(ic, "late")
		tx.tap('d')
		h.waitFor("typed text after the commit", func() bool { return slices.Contains(r.texts, "d") }, dump)
		h.do(func() {
			if !slices.Equal(r.texts, []string{"b", "c", "d"}) || len(r.preedits) != 0 {
				t.Errorf("in the password field: %s", dump())
			}
		})
		if n := srv.count(ximForwardEvent); n != forwards {
			t.Errorf("%d key events forwarded to the input method from the password field", n-forwards)
		}

		// Back in a normal field the input method works again.
		field("name", false)
		h.waitFor("context focused again", focused(true))
		srv.commit(ic, "ok")
		h.waitFor("commit", func() bool { return slices.Contains(r.texts, "ok") }, dump)
	})
}

// TestX11SyncCommitDuringReset: an input method in synchronous mode
// (fcitx5) commits with the synchronous flag while resetting the context
// and answers nothing more until the client acknowledges. The platform must
// let Xlib acknowledge (the queued commit event passing XFilterEvent) before
// its next blocking request, the spot of the new field; otherwise the UI
// thread blocks for good (seen with fcitx5 when switching fields).
func TestX11SyncCommitDuringReset(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XMODIFIERS", "@im="+fakeXIMName)
	srv := startFakeXIM(t, x)
	t.Cleanup(func() {
		srv.kill()
		removeXIMServers(x)
	})
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "sync", Width: 300, Height: 200}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", X: 10, Y: 20, W: 120, H: 24}) })
		h.waitFor("context with spot", func() bool { ic, ok := srv.ic(w.id); return ok && ic.focused && ic.spotSet })
		srv.do(func() { srv.syncCommit = "x" })
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 2, ID: "b", X: 10, Y: 60, W: 120, H: 24}) })
		wantSpot := xPoint{clampInt16(10 * p.scale), clampInt16(84 * p.scale)}
		h.waitFor("spot of the new field", func() bool { ic, _ := srv.ic(w.id); return ic.spot == wantSpot })
		srv.mu.Lock()
		early := srv.early
		srv.mu.Unlock()
		if early != 0 || !srv.received(ximSyncReply) {
			t.Errorf("%d requests sent before acknowledging the synchronous commit (sync reply %v)", early, srv.received(ximSyncReply))
		}
	})
}

// TestX11StalledServerIsWoken: an input method server that leaves a request
// unanswered until some X event reaches it (fcitx5 5.1) must not freeze the
// UI thread: the platform wakes it with a root window property change.
func TestX11StalledServerIsWoken(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XMODIFIERS", "@im="+fakeXIMName)
	srv := startFakeXIM(t, x)
	t.Cleanup(func() {
		srv.kill()
		removeXIMServers(x)
	})
	runHarness(t, func(h *harness) {
		p, tx := h.p, h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "stall", Width: 300, Height: 200}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return len(r.focus) > 0 && r.focus[len(r.focus)-1] })
		h.waitFor("context", func() bool { _, ok := srv.ic(w.id); return ok })
		srv.do(func() { srv.stallValues = true })
		h.do(func() { w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", X: 10, Y: 20, W: 120, H: 24}) })
		wantSpot := xPoint{clampInt16(10 * p.scale), clampInt16(44 * p.scale)}
		h.waitFor("spot answered", func() bool {
			ic, _ := srv.ic(w.id)
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return ic.spot == wantSpot && srv.stallEnd != ""
		})
		srv.mu.Lock()
		end := srv.stallEnd
		srv.mu.Unlock()
		if end != "wake" {
			t.Errorf("the stalled request ended by %s, want a wake-up", end)
		}
	})
}
