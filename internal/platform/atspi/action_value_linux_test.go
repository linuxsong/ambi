//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bytes"
	"image"
	"math"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type actionValueRecorder struct {
	platform.Handler
	mu         sync.Mutex
	actions    []string
	values     []string
	textState  platform.TextState
	hasText    bool
	focusKnown bool
	focusID    string
	onAction   func(id, action string)
	onSetValue func(id, value string)
}

func (r *actionValueRecorder) AXAction(id, action string) {
	if r.onAction != nil {
		r.onAction(id, action)
	}
	r.mu.Lock()
	r.actions = append(r.actions, id+":"+action)
	r.mu.Unlock()
}

func (r *actionValueRecorder) AXSetValue(id, value string) {
	if r.onSetValue != nil {
		r.onSetValue(id, value)
	}
	r.mu.Lock()
	r.values = append(r.values, id+"="+value)
	r.mu.Unlock()
}

func (r *actionValueRecorder) TextState() (platform.TextState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.textState, r.hasText
}

type focusOverrideRecorder struct {
	actionValueRecorder
}

func (f *focusOverrideRecorder) TextInputFocused(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.focusKnown && f.focusID == id
}

func TestPropertiesSetValueNoSIGABRTAndQueueProgress(t *testing.T) {
	addr := startIsolatedBus(t)
	clientConn := dialPrivateBus(t, addr)

	var snapPtr atomic.Pointer[busSnapshot]
	var nextID, nextInc atomic.Uint64
	q := newEpochWriteQueue(1, 20)
	slider := &platform.AXNode{
		ID: "sld", Role: "slider", Label: "Vol", Value: "50", Min: new(0.0), Max: new(100.0), Checked: -1,
		Actions: []string{"focus", "set_value"},
	}
	roProg := &platform.AXNode{
		ID: "prg", Role: "progressbar", Label: "Prog", Value: "25", Min: new(0.0), Max: new(100.0), Checked: -1,
	}
	dupSlider1 := &platform.AXNode{
		ID: "dupS", Role: "slider", Value: "10", Min: new(0.0), Max: new(100.0), Checked: -1, Actions: []string{"set_value"},
	}
	dupSlider2 := &platform.AXNode{
		ID: "dupS", Role: "slider", Value: "20", Min: new(0.0), Max: new(100.0), Checked: -1, Actions: []string{"set_value"},
	}
	plainBtn := &platform.AXNode{ID: "btn", Role: "button", Label: "Go", Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{slider, roProg, dupSlider1, dupSlider2, plainBtn},
	}
	ws, _, _ := buildWindowSnapshot(1, 20, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{
		connGen: 1, windows: map[uint64]*winSnapshot{20: ws}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20},
	})

	uiEntered := make(chan struct{})
	uiRelease := make(chan struct{})
	var blockUI atomic.Bool
	var gotWrites []string
	var writeMu sync.Mutex
	var postFn func(uint64, *epochWriteQueue)
	router := newConnRouter(1, &snapPtr, func(ep uint64, queue *epochWriteQueue) {
		if postFn != nil {
			postFn(ep, queue)
		}
	}, 60*time.Millisecond, func() {})
	postFn = func(_ uint64, queue *epochWriteQueue) {
		go func() {
			for {
				slot := queue.drainReady()
				if slot == nil {
					return
				}
				if blockUI.Load() && slot.req.kind == writeSetValue {
					close(uiEntered)
					<-uiRelease
				}
				writeMu.Lock()
				switch slot.req.kind {
				case writeSetValue:
					gotWrites = append(gotWrites, "val:"+slot.req.valueStr)
				case writeGrabFocus:
					gotWrites = append(gotWrites, "focus:"+slot.req.actionNodeID)
				}
				writeMu.Unlock()
				queue.settle(slot.seq, true)
			}
		}()
	}

	mc, err := DialManagedUnix(t.Context(), addr, DialOptions{
		Handler:             router,
		IncomingInterceptor: router.IncomingInterceptor,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mc.Close()
	busName := mc.Conn().Names()[0]
	router.setBusName(busName)

	sldN := findPubByID(ws, "sld")
	prgN := findPubByID(ws, "prg")
	btnN := findPubByID(ws, "btn")
	var dupSN *pubNode
	for _, n := range ws.nodes {
		if n.accessibleID == "dupS" {
			dupSN = n
			break
		}
	}
	sldPath := formatNodePath(20, sldN.id)
	prgPath := formatNodePath(20, prgN.id)
	btnPath := formatNodePath(20, btnN.id)
	dupSPath := formatNodePath(20, dupSN.id)

	// Verify Value version is uint32(1) ("u") and Introspect lists CurrentValue readwrite.
	var verVar dbus.Variant
	if err := clientConn.Object(busName, sldPath).Call(propsIface+".Get", 0, valueIface, "version").Store(&verVar); err != nil {
		t.Fatal(err)
	}
	if v, ok := verVar.Value().(uint32); !ok || v != 1 {
		t.Fatalf("Value.version = %#v (%T), want uint32(1)", verVar.Value(), verVar.Value())
	}
	var allVal map[string]dbus.Variant
	if err := clientConn.Object(busName, sldPath).Call(propsIface+".GetAll", 0, valueIface).Store(&allVal); err != nil || allVal["CurrentValue"].Value() != float64(50) || allVal["MinimumIncrement"].Value() != float64(0) {
		t.Fatalf("GetAll(Value) = (%+v, %v)", allVal, err)
	}
	var xmlDoc string
	if err := clientConn.Object(busName, sldPath).Call(introspectIface+".Introspect", 0).Store(&xmlDoc); err != nil || !strings.Contains(xmlDoc, `name="org.a11y.atspi.Value"`) || !strings.Contains(xmlDoc, `name="version" type="u"`) {
		t.Fatalf("slider Introspect missing Value XML: %s (err=%v)", xmlDoc, err)
	}

	// Valid write normalizes -0.0 -> "0".
	if err := clientConn.Object(busName, sldPath).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant(math.Copysign(0, -1))).Err; err != nil {
		t.Fatalf("Set(-0.0) err = %v", err)
	}
	// D4603: valid float64 Properties.Set(Value, CurrentValue) on a node without
	// ifaceValue returns empty method_return (nil error) with zero side effects;
	// non-float64 payloads still return UnknownInterface (no ifaceValue) or
	// InvalidArgs (has ifaceValue).
	if err := clientConn.Object(busName, btnPath).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant(1.0)).Err; err != nil {
		t.Fatalf("Set(Value, float64) on button err = %v, want nil", err)
	}
	if err := dbusErrName(clientConn.Object(busName, btnPath).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant("bad")).Err); err != errUnknownInterface {
		t.Fatalf("Set(Value, string) on button err = %s, want UnknownInterface", err)
	}
	if err := dbusErrName(clientConn.Object(busName, sldPath).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant("bad")).Err); err != errInvalidArgs {
		t.Fatalf("Set(string) err = %s, want InvalidArgs", err)
	}
	// Read-only, duplicate ID, NaN, Inf, out-of-range all return empty method_return (nil error).
	for _, tc := range []struct {
		name string
		path dbus.ObjectPath
		val  float64
	}{
		{"readonly_progressbar", prgPath, 50},
		{"duplicate_id_slider", dupSPath, 50},
		{"nan", sldPath, math.NaN()},
		{"pos_inf", sldPath, math.Inf(1)},
		{"neg_inf", sldPath, math.Inf(-1)},
		{"below_min", sldPath, -1},
		{"above_max", sldPath, 101},
	} {
		if err := clientConn.Object(busName, tc.path).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant(tc.val)).Err; err != nil {
			t.Fatalf("%s returned error %v (violates D3614-1B-1)", tc.name, err)
		}
	}

	// Slot claimed + timeout returns nil (zero SIGABRT) and advances queued GrabFocus.
	blockUI.Store(true)
	setDone := make(chan error, 1)
	go func() {
		setDone <- clientConn.Object(busName, sldPath).Call(propsIface+".Set", 0, valueIface, "CurrentValue", dbus.MakeVariant(75.0)).Err
	}()
	<-uiEntered
	if err := <-setDone; err != nil {
		t.Fatalf("claimed Value.Set timeout returned error %v, want nil", err)
	}
	blockUI.Store(false)
	close(uiRelease)
	var grabbed bool
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".GrabFocus", 0).Store(&grabbed); err != nil || !grabbed {
		t.Fatalf("subsequent GrabFocus after Value timeout = (%v, %v)", grabbed, err)
	}

	// Unit-level coverage of exited errMethod (iface=="" and propsIface), resolveNode exit,
	// missing pending, wrong queue, postDrain==nil, submit failure, and submit-then-terminated.
	exitedMsg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(dbus.ObjectPath("/org/a11y/atspi/accessible/e99/999")),
			dbus.FieldInterface: dbus.MakeVariant(""),
			dbus.FieldMember:    dbus.MakeVariant("Set"),
		},
		Body: []any{valueIface, "CurrentValue", dbus.MakeVariant(12.0)},
	}
	em := errMethod{router: router, err: makeDBusError(errUnknownObject, "gone")}
	if _, err := em.DecodeArguments(nil, "", exitedMsg, exitedMsg.Body); err != nil {
		t.Fatalf("errMethod exited Value.Set (iface=\"\") returned err %v, want nil", err)
	}
	// Non-float64 on exited node keeps UnknownObject.
	exitedBad := *exitedMsg
	exitedBad.Body = []any{valueIface, "CurrentValue", dbus.MakeVariant("bad")}
	if _, err := em.DecodeArguments(nil, "", &exitedBad, exitedBad.Body); dbusErrName(err) != errUnknownObject {
		t.Fatalf("errMethod exited non-float64 err = %s, want UnknownObject", err)
	}
	// handleValueCurrentSet when resolveNode fails: float64 -> nil (D4603), non-float64 -> UnknownObject.
	goneObj := routedObject{router: router, path: "/org/a11y/atspi/accessible/e99/999", kind: pathWindowNode, winEpoch: 99, nodeID: 999}
	if _, err := router.handlePropertiesSet(goneObj, callEnvelope{body: []any{valueIface, "CurrentValue", dbus.MakeVariant(1.0)}}); err != nil {
		t.Fatalf("exited handleValueCurrentSet(f64) err = %v, want nil", err)
	}
	if _, err := router.handlePropertiesSet(goneObj, callEnvelope{body: []any{valueIface, "CurrentValue", dbus.MakeVariant("bad")}}); dbusErrName(err) != errUnknownObject {
		t.Fatalf("exited handleValueCurrentSet(non-f64) err = %s, want UnknownObject", err)
	}
	// Stale routedObject.ifaces after snapshot drops Value interface returns UnknownInterface.
	noValWin := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{plainBtn}}
	wsNoVal, _, _ := buildWindowSnapshot(1, 21, 1, 1, noValWin, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	noValBtn := findPubByID(wsNoVal, "btn")
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{21: wsNoVal}, rootEpochs: []uint64{21}, sortedEpochs: []uint64{21}})
	staleObj := routedObject{router: router, path: formatNodePath(21, noValBtn.id), kind: pathWindowNode, winEpoch: 21, nodeID: noValBtn.id, ifaces: ifaceAccessible | ifaceComponent | ifaceValue}
	if _, err := router.getProperty(staleObj, valueIface, "CurrentValue"); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("stale getProperty err = %s, want UnknownInterface", err)
	}
	if _, err := router.getAllProperties(staleObj, valueIface); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("stale getAllProperties err = %s, want UnknownInterface", err)
	}

	// Same unique ID morphing from slider to button (losing ifaceValue): valid
	// float64 Properties.Set(Value, CurrentValue) must still return (nil, nil).
	morphedSlider := &platform.AXNode{
		ID: "morphID", Role: "slider", Value: "10", Min: new(0.0), Max: new(100.0), Checked: -1, Actions: []string{"set_value"},
	}
	morphWin1 := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{morphedSlider}}
	wsM1, morphKeys, _ := buildWindowSnapshot(1, 22, 1, 1, morphWin1, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	morphID1 := findPubByID(wsM1, "morphID").id
	morphBtn := &platform.AXNode{ID: "morphID", Role: "button", Label: "NowButton", Checked: -1, Actions: []string{"press"}}
	morphWin2 := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{morphBtn}}
	wsM2, _, _ := buildWindowSnapshot(1, 22, 2, 1, morphWin2, true, 1, false, image.Rectangle{}, morphKeys, &nextID, &nextInc)
	morphID2 := findPubByID(wsM2, "morphID").id
	if morphID1 != morphID2 {
		t.Fatalf("same unique ID changed nodeID on role morph: %d -> %d", morphID1, morphID2)
	}
	qMorph := newEpochWriteQueue(1, 22)
	wsM2.queue = qMorph
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{22: wsM2}, rootEpochs: []uint64{22}, sortedEpochs: []uint64{22}})
	morphObj := routedObject{router: router, path: formatNodePath(22, morphID2), kind: pathWindowNode, winEpoch: 22, nodeID: morphID2, ifaces: ifaceAccessible | ifaceComponent | ifaceValue}
	morphMsg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(morphObj.path),
			dbus.FieldInterface: dbus.MakeVariant(propsIface),
			dbus.FieldMember:    dbus.MakeVariant("Set"),
		},
		Body: []any{valueIface, "CurrentValue", dbus.MakeVariant(42.0)},
	}
	router.IncomingInterceptor(morphMsg)
	if _, err := router.handlePropertiesSet(morphObj, callEnvelope{msg: morphMsg, body: morphMsg.Body}); err != nil {
		t.Fatalf("morphed node Value.Set(float64) err = %v, want nil", err)
	}
	qMorph.mu.Lock()
	morphSlots := len(qMorph.slots)
	qMorph.mu.Unlock()
	if morphSlots != 0 {
		t.Fatalf("morphed node Value.Set leaked slot: %d", morphSlots)
	}
	// Missing pending / nil postDrain / submit-then-terminated.
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{20: ws}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20}})
	sldObj := routedObject{router: router, path: sldPath, kind: pathWindowNode, winEpoch: 20, nodeID: sldN.id, ifaces: sldN.ifaces}
	if _, err := router.handlePropertiesSet(sldObj, callEnvelope{body: []any{valueIface, "CurrentValue", dbus.MakeVariant(10.0)}}); err != nil {
		t.Fatalf("no-pending Value.Set err = %v, want nil", err)
	}
	termQ := newEpochWriteQueue(1, 20)
	seqT, slotT, ok := termQ.reserve()
	if !ok {
		t.Fatal("reserve failed")
	}
	wsTerm := *ws
	wsTerm.queue = termQ
	var snapTerm atomic.Pointer[busSnapshot]
	snapTerm.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{20: &wsTerm}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20}})
	rTerm := newConnRouter(1, &snapTerm, func(uint64, *epochWriteQueue) {}, 50*time.Millisecond, func() {})
	// Submit succeeds, then race with Terminate() before postDrain.
	rTerm.terminated.Store(false)
	var submitted bool
	// Direct helper check on post-submit terminated state.
	if !termQ.submit(seqT, writeRequest{kind: writeSetValue, winEpoch: 20, nodeID: sldN.id}) {
		t.Fatal("submit failed")
	}
	submitted = true
	_ = submitted
	rTerm.Terminate()
	if res, err := rTerm.finishValueCanceledOrClaimed(pendingWrite{queue: termQ, seq: seqT, slot: slotT}); res != nil || err != nil {
		t.Fatalf("finishValueCanceledOrClaimed = (%v, %v), want (nil, nil)", res, err)
	}
	// Verify pending slot cancellation via defer on early return.
	var snapP atomic.Pointer[busSnapshot]
	qP := newEpochWriteQueue(1, 20)
	wsP := *ws
	wsP.queue = qP
	snapP.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{20: &wsP}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20}})
	rP := newConnRouter(1, &snapP, nil, 50*time.Millisecond, func() {})
	badMsg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(sldPath),
			dbus.FieldInterface: dbus.MakeVariant(propsIface),
			dbus.FieldMember:    dbus.MakeVariant("Set"),
		},
		Body: []any{valueIface, "CurrentValue", dbus.MakeVariant("bad")},
	}
	rP.IncomingInterceptor(badMsg)
	if _, err := rP.handlePropertiesSet(sldObj, callEnvelope{msg: badMsg, body: badMsg.Body}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("bad Value.Set err = %s, want InvalidArgs", err)
	}
	queueSlotsLen := func(qq *epochWriteQueue) int {
		qq.mu.Lock()
		defer qq.mu.Unlock()
		return len(qq.slots)
	}
	if queueSlotsLen(qP) != 0 {
		t.Fatalf("defer did not release pending slot on error: len=%d", queueSlotsLen(qP))
	}
	// Verify handlePropertiesSet with win.queue != pw.queue releases slot.
	wrongMsg := *badMsg
	wrongMsg.Body = []any{valueIface, "CurrentValue", dbus.MakeVariant(10.0)}
	otherQ := newEpochWriteQueue(1, 20)
	seqO, slotO, _ := otherQ.reserve()
	rP.pendingMu.Lock()
	rP.pending[&wrongMsg] = pendingWrite{queue: otherQ, seq: seqO, slot: slotO}
	rP.pendingMu.Unlock()
	if _, err := rP.handlePropertiesSet(sldObj, callEnvelope{msg: &wrongMsg, body: wrongMsg.Body}); err != nil {
		t.Fatalf("mismatched queue Value.Set err = %v", err)
	}
	if queueSlotsLen(otherQ) != 0 {
		t.Fatalf("mismatched queue slot leaked: len=%d", queueSlotsLen(otherQ))
	}
	// Verify submit-then-terminated branch directly when postDrain is set and queue is active before submit.
	var snapRace atomic.Pointer[busSnapshot]
	qRace := newEpochWriteQueue(1, 20)
	wsRace := *ws
	wsRace.queue = qRace
	snapRace.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{20: &wsRace}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20}})
	rRace := newConnRouter(1, &snapRace, func(uint64, *epochWriteQueue) {}, 50*time.Millisecond, func() {})
	raceMsg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(sldPath),
			dbus.FieldInterface: dbus.MakeVariant(propsIface),
			dbus.FieldMember:    dbus.MakeVariant("Set"),
		},
		Body: []any{valueIface, "CurrentValue", dbus.MakeVariant(25.0)},
	}
	rRace.IncomingInterceptor(raceMsg)
	pwRace, ok := rRace.takePending(raceMsg)
	if !ok {
		t.Fatal("expected reserved race slot")
	}
	// Ensure submit fails when queue is already retired.
	qRace.retire()
	if _, err := rRace.handleValueCurrentSet(sldObj, pwRace, true, dbus.MakeVariant(25.0), new(bool)); err != nil {
		t.Fatalf("retired submit Value.Set err = %v, want nil", err)
	}
	// Deterministic hit of handleValueCurrentSet's post-submit r.terminated.Load() branch:
	// hold qRace2.mu so submit blocks until rRace2.terminated is flipped to true.
	var snapRace2 atomic.Pointer[busSnapshot]
	qRace2 := newEpochWriteQueue(1, 20)
	wsRace2 := *ws
	wsRace2.queue = qRace2
	snapRace2.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{20: &wsRace2}, rootEpochs: []uint64{20}, sortedEpochs: []uint64{20}})
	var postCalled atomic.Bool
	rRace2 := newConnRouter(1, &snapRace2, func(uint64, *epochWriteQueue) { postCalled.Store(true) }, 50*time.Millisecond, func() {})
	raceMsg2 := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(sldPath),
			dbus.FieldInterface: dbus.MakeVariant(propsIface),
			dbus.FieldMember:    dbus.MakeVariant("Set"),
		},
		Body: []any{valueIface, "CurrentValue", dbus.MakeVariant(33.0)},
	}
	rRace2.IncomingInterceptor(raceMsg2)
	pwRace2, ok := rRace2.takePending(raceMsg2)
	if !ok {
		t.Fatal("expected reserved race2 slot")
	}
	qRace2.mu.Lock()
	doneRace2 := make(chan error, 1)
	go func() {
		_, err := rRace2.handleValueCurrentSet(sldObj, pwRace2, true, dbus.MakeVariant(33.0), new(bool))
		doneRace2 <- err
	}()
	// Wait deterministically via goroutine stacks until handleValueCurrentSet
	// passes canSubmitValueWrite and parks on qRace2.mu inside submit.
	deadline := time.Now().Add(3 * time.Second)
	stackBuf := make([]byte, 1<<20)
	parked := false
	for time.Now().Before(deadline) {
		n := runtime.Stack(stackBuf, true)
		if isGoroutineParkedInSubmit(stackBuf[:n]) {
			parked = true
			break
		}
		runtime.Gosched()
	}
	if !parked {
		rRace2.terminated.Store(true)
		qRace2.mu.Unlock()
		<-doneRace2
		t.Fatal("handleValueCurrentSet did not park inside epochWriteQueue.submit before deadline")
	}
	rRace2.terminated.Store(true)
	qRace2.mu.Unlock()
	if err := <-doneRace2; err != nil {
		t.Fatalf("post-submit terminated Value.Set err = %v, want nil", err)
	}
	if postCalled.Load() {
		t.Fatal("postDrain must not fire on post-submit terminated path")
	}
	if queueSlotsLen(qRace2) != 0 {
		t.Fatalf("post-submit terminated slot leaked: %d", queueSlotsLen(qRace2))
	}
	writeMu.Lock()
	defer writeMu.Unlock()
	if !reflect.DeepEqual(gotWrites, []string{"val:0", "val:75", "focus:btn"}) {
		t.Fatalf("gotWrites = %v, want [val:0 val:75 focus:btn]", gotWrites)
	}
}

func TestActionInterfaceAndDoActionQueue(t *testing.T) {
	addr := startIsolatedBus(t)
	clientConn := dialPrivateBus(t, addr)

	var snapPtr atomic.Pointer[busSnapshot]
	var nextID, nextInc atomic.Uint64
	q := newEpochWriteQueue(1, 30)

	sugg := &platform.AXNode{ID: "sugg", Role: "option", HighlightableSuggestion: true, Checked: -1, Actions: []string{"press", "select", "deselect", "toggle"}}
	deselOnly := &platform.AXNode{ID: "desel", Role: "option", Selected: true, Checked: -1, Actions: []string{"deselect"}}
	selOnly := &platform.AXNode{ID: "sel", Role: "option", Selected: false, Checked: -1, Actions: []string{"select"}}
	treeItem := &platform.AXNode{ID: "ti", Role: "treeitem", Expanded: new(false), Checked: -1, Actions: []string{"expand"}}
	focusOnly := &platform.AXNode{ID: "fo", Role: "button", Checked: -1, Actions: []string{"focus", "set_value"}}
	disabledBtn := &platform.AXNode{ID: "dis", Role: "button", Disabled: true, Checked: -1, Actions: []string{"press"}}
	spin := &platform.AXNode{ID: "sp", Role: "spinbutton", Checked: -1, Actions: []string{"increment", "decrement"}}
	win := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{sugg, deselOnly, selOnly, treeItem, focusOnly, disabledBtn, spin},
	}
	ws, _, _ := buildWindowSnapshot(1, 30, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{30: ws}, rootEpochs: []uint64{30}, sortedEpochs: []uint64{30}})

	rec := &actionValueRecorder{}
	uiEntered := make(chan struct{})
	uiRelease := make(chan struct{})
	var blockUI atomic.Bool
	router := newConnRouter(1, &snapPtr, func(_ uint64, queue *epochWriteQueue) {
		go func() {
			for {
				slot := queue.drainReady()
				if slot == nil {
					return
				}
				if blockUI.Load() {
					close(uiEntered)
					<-uiRelease
				}
				var target *platform.AXNode
				for _, c := range win.Children {
					if c.ID == slot.req.actionNodeID {
						target = c
						break
					}
				}
				ok := isActionValidNow(target, slot.req.actionName)
				if ok {
					rec.AXAction(slot.req.actionNodeID, slot.req.actionName)
				}
				queue.settle(slot.seq, ok)
			}
		}()
	}, 60*time.Millisecond, func() {})
	mc, err := DialManagedUnix(t.Context(), addr, DialOptions{
		Handler:             router,
		IncomingInterceptor: router.IncomingInterceptor,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mc.Close()
	busName := mc.Conn().Names()[0]
	router.setBusName(busName)

	pathOf := func(id string) dbus.ObjectPath { return formatNodePath(30, findPubByID(ws, id).id) }

	// focus/set_value-only and disabled nodes must not expose Action.
	for _, id := range []string{"fo", "dis"} {
		var ifaces []string
		if err := clientConn.Object(busName, pathOf(id)).Call(accessibleIface+".GetInterfaces", 0).Store(&ifaces); err != nil {
			t.Fatal(err)
		}
		if reflect.DeepEqual(ifaces, []string{accessibleIface, componentIface, actionIface}) {
			t.Fatalf("node %s unexpectedly exposed Action: %v", id, ifaces)
		}
	}

	// HighlightableSuggestion is mutually exclusive with press/select/deselect/toggle.
	var actions []actionInfo
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetActions", 0).Store(&actions); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actions, []actionInfo{{LocalizedName: "click"}}) {
		t.Fatalf("sugg GetActions = %+v, want single click", actions)
	}
	var verVar dbus.Variant
	if err := clientConn.Object(busName, pathOf("sugg")).Call(propsIface+".Get", 0, actionIface, "version").Store(&verVar); err != nil {
		t.Fatal(err)
	}
	if v, ok := verVar.Value().(uint32); !ok || v != 1 {
		t.Fatalf("Action.version = %#v (%T), want uint32(1)", verVar.Value(), verVar.Value())
	}
	var nAct dbus.Variant
	if err := clientConn.Object(busName, pathOf("sugg")).Call(propsIface+".Get", 0, actionIface, "NActions").Store(&nAct); err != nil || nAct.Value() != int32(1) {
		t.Fatalf("Action.NActions = (%v, %v), want 1", nAct.Value(), err)
	}
	var allAct map[string]dbus.Variant
	if err := clientConn.Object(busName, pathOf("sugg")).Call(propsIface+".GetAll", 0, actionIface).Store(&allAct); err != nil || allAct["version"].Value() != uint32(1) || allAct["NActions"].Value() != int32(1) {
		t.Fatalf("GetAll(Action) = (%+v, %v)", allAct, err)
	}
	// Empty interface DoAction dispatches to Action.
	var ok bool
	if err := clientConn.Object(busName, pathOf("sugg")).Call(".DoAction", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("sugg DoAction(0) via empty iface = (%v, %v)", ok, err)
	}
	// Standalone deselect, select, expand/collapse (idempotent gating), and increment/decrement.
	if err := clientConn.Object(busName, pathOf("desel")).Call(actionIface+".DoAction", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("desel DoAction = (%v, %v)", ok, err)
	}
	if err := clientConn.Object(busName, pathOf("sel")).Call(actionIface+".DoAction", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("sel DoAction = (%v, %v)", ok, err)
	}
	if err := clientConn.Object(busName, pathOf("ti")).Call(actionIface+".DoAction", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("ti expand = (%v, %v)", ok, err)
	}
	if err := clientConn.Object(busName, pathOf("ti")).Call(actionIface+".DoAction", 0, int32(1)).Store(&ok); err != nil || ok {
		t.Fatalf("ti collapse when already collapsed = (%v, %v), want false", ok, err)
	}
	if err := clientConn.Object(busName, pathOf("sp")).Call(actionIface+".DoAction", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("sp increment = (%v, %v)", ok, err)
	}
	if err := clientConn.Object(busName, pathOf("sp")).Call(actionIface+".DoAction", 0, int32(1)).Store(&ok); err != nil || !ok {
		t.Fatalf("sp decrement = (%v, %v)", ok, err)
	}
	// Out-of-bounds query methods return "" / false without error; bad arity returns InvalidArgs.
	var s string
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetName", 0, int32(0)).Store(&s); err != nil || s != "click" {
		t.Fatalf("GetName(0) = (%q, %v)", s, err)
	}
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetLocalizedName", 0, int32(9)).Store(&s); err != nil || s != "" {
		t.Fatalf("GetLocalizedName(9) = (%q, %v)", s, err)
	}
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetDescription", 0, int32(0)).Store(&s); err != nil || s != "" {
		t.Fatalf("GetDescription(0) = (%q, %v)", s, err)
	}
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetKeyBinding", 0, int32(-1)).Store(&s); err != nil || s != "" {
		t.Fatalf("GetKeyBinding(-1) = (%q, %v)", s, err)
	}
	if err := clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".DoAction", 0, int32(9)).Store(&ok); err != nil || ok {
		t.Fatalf("DoAction(9) = (%v, %v), want false", ok, err)
	}
	if err := dbusErrName(clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".GetName", 0, "bad").Err); err != errInvalidArgs {
		t.Fatalf("GetName(string) err = %s, want InvalidArgs", err)
	}
	if err := dbusErrName(clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".DoAction", 0, "bad").Err); err != errInvalidArgs {
		t.Fatalf("DoAction(string) err = %s, want InvalidArgs", err)
	}
	// HighlightableSuggestion with zero Actions still exposes click -> highlight_suggestion.
	if got := buildActions(&platform.AXNode{HighlightableSuggestion: true, Checked: -1}); !reflect.DeepEqual(got, []actionEntry{{name: "click", actionName: "highlight_suggestion"}}) {
		t.Fatalf("actionless HighlightableSuggestion = %+v", got)
	}
	q.mu.Lock()
	remainingSlots := len(q.slots)
	q.mu.Unlock()
	if remainingSlots != 0 {
		t.Fatalf("queue slots leaked after DoAction batch: %d", remainingSlots)
	}
	rec.mu.Lock()
	gotActions := append([]string(nil), rec.actions...)
	rec.mu.Unlock()
	wantActions := []string{"sugg:highlight_suggestion", "desel:deselect", "sel:select", "ti:expand", "sp:increment", "sp:decrement"}
	if !reflect.DeepEqual(gotActions, wantActions) {
		t.Fatalf("executed actions = %v, want %v", gotActions, wantActions)
	}

	// D3614-5: DoAction after slotClaimed + timeout returns org.freedesktop.DBus.Error.Timeout.
	blockUI.Store(true)
	errCh := make(chan error, 1)
	go func() {
		errCh <- clientConn.Object(busName, pathOf("sugg")).Call(actionIface+".DoAction", 0, int32(0)).Err
	}()
	<-uiEntered
	q.retire()
	if err := <-errCh; dbusErrName(err) != errTimeout {
		t.Fatalf("DoAction claimed+timeout err = %v, want %s", err, errTimeout)
	}
	close(uiRelease)
}

func TestValueWriteTOCTOUAndD4640(t *testing.T) {
	// Exposure rules for Value interface.
	for _, tc := range []struct {
		name string
		node *platform.AXNode
		want bool
	}{
		{"slider", &platform.AXNode{Role: "slider"}, true},
		{"spinbutton", &platform.AXNode{Role: "spinbutton"}, true},
		{"progressbar", &platform.AXNode{Role: "progressbar"}, true},
		{"separator_static", &platform.AXNode{Role: "separator"}, false},
		{"separator_ranged", &platform.AXNode{Role: "separator", Min: new(0.0), Max: new(10.0)}, true},
		{"datefield", &platform.AXNode{Role: "datefield"}, false},
		{"timefield", &platform.AXNode{Role: "timefield"}, false},
		{"daterangefield", &platform.AXNode{Role: "daterangefield"}, false},
		{"colorwell", &platform.AXNode{Role: "colorwell"}, false},
	} {
		if _, got := buildValue(tc.node, "id"); got != tc.want {
			t.Errorf("%s buildValue present = %v, want %v", tc.name, got, tc.want)
		}
	}
	secVal, ok := buildValue(&platform.AXNode{Role: "slider", Secure: true, Value: "42", ValueText: "secret", Min: new(0.0), Max: new(100.0), Actions: []string{"set_value"}}, "id")
	if !ok || secVal.current != 0 || secVal.text != "" || secVal.writable {
		t.Fatalf("secure slider Value = %+v, want zeroed non-writable", secVal)
	}
	badVal, _ := buildValue(&platform.AXNode{Role: "slider", Value: "NaN", Min: new(math.Inf(-1)), Max: new(10.0), ValueText: "a\x00b"}, "id")
	if badVal.current != 0 || badVal.min != 0 || badVal.text != "ab" {
		t.Fatalf("sanitized badVal = %+v", badVal)
	}

	// Build adapter & verify TOCTOU across all 9 SameActionTarget fields + Disabled, plus D4640.
	baseSlider := func() *platform.AXNode {
		return &platform.AXNode{
			ID: "s1", Role: "slider", Value: "5", Min: new(0.0), Max: new(10.0), Checked: -1, Actions: []string{"set_value"},
		}
	}
	newAdapterWithHandler := func(h platform.Handler, root *platform.AXNode) (*WindowAdapter, *epochWriteQueue, nodeEntry) {
		mgr := newBusManager(busManagerConfig{onExternal: func() {}})
		q := newEpochWriteQueue(1, 7)
		a := &WindowAdapter{
			mgr: mgr, winID: 1, winEpoch: 7, pubEpoch: 1, active: true, scale: 1,
			handler: h, root: root,
		}
		mgr.pubMu.Lock()
		mgr.pubState = PubActive
		mgr.allowedEpochs[7] = &epochBinding{winID: 1, winEpoch: 7, order: 1, queue: q}
		mgr.pubMu.Unlock()
		a.publishCurrentTree()
		entry := a.byKey[nodeKey{hasRawID: true, rawID: "s1"}]
		return a, q, entry
	}
	runSet := func(a *WindowAdapter, q *epochWriteQueue, entry nodeEntry, fp actionFingerprint, val float64) writeOutcome {
		seq, slot, ok := q.reserve()
		if !ok {
			t.Fatal("reserve failed")
		}
		q.submit(seq, writeRequest{
			kind: writeSetValue, pubEpoch: a.pubEpoch, winEpoch: a.winEpoch,
			nodeID: entry.id, incarnation: entry.incarnation, actionNodeID: "s1",
			fp: fp, valueFloat: val, valueStr: "5",
		})
		a.drainWriteQueue(q)
		return slot.result.status
	}

	// All 9 SameActionTarget fields + Disabled drift must reject.
	drifts := []struct {
		name   string
		mutate func(*platform.AXNode)
	}{
		{"disabled", func(n *platform.AXNode) { n.Disabled = true }},
		{"role", func(n *platform.AXNode) { n.Role = "spinbutton" }},
		{"readOnly", func(n *platform.AXNode) { n.ReadOnly = true }},
		{"busy", func(n *platform.AXNode) { n.Busy = true }},
		{"secure", func(n *platform.AXNode) { n.Secure = true }},
		{"editable", func(n *platform.AXNode) { n.Editable = true }},
		{"modal", func(n *platform.AXNode) { n.Modal = true }},
		{"multiline", func(n *platform.AXNode) { n.Multiline = true }},
		{"highlightable", func(n *platform.AXNode) { n.HighlightableSuggestion = true }},
		{"actions", func(n *platform.AXNode) { n.Actions = []string{"increment"} }},
	}
	for _, tc := range drifts {
		rec := &actionValueRecorder{}
		orig := baseSlider()
		fp := captureFingerprint(orig)
		root := &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{orig}}
		a, q, entry := newAdapterWithHandler(rec, root)
		tc.mutate(orig)
		if out := runSet(a, q, entry, fp, 5); out != outcomeFalse || len(rec.values) != 0 {
			t.Errorf("drift %s: outcome=%v values=%v, want false/empty", tc.name, out, rec.values)
		}
	}

	// Tightened [Min, Max] rejects queued out-of-range value; missing AXValueHandler rejects.
	rec := &actionValueRecorder{}
	s := baseSlider()
	fp := captureFingerprint(s)
	a, q, entry := newAdapterWithHandler(rec, &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{s}})
	s.Max = new(4.0)
	if out := runSet(a, q, entry, fp, 5); out != outcomeFalse || len(rec.values) != 0 {
		t.Fatalf("tightened range accepted: out=%v values=%v", out, rec.values)
	}
	s.Max = new(10.0)
	// Valid write succeeds.
	if out := runSet(a, q, entry, fp, 5); out != outcomeTrue || !reflect.DeepEqual(rec.values, []string{"s1=5"}) {
		t.Fatalf("valid write failed: out=%v values=%v", out, rec.values)
	}
	// Missing AXValueHandler rejects.
	noVH := &focusRecorder{}
	aNoVH, qNoVH, entryNoVH := newAdapterWithHandler(noVH, &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{baseSlider()}})
	if out := runSet(aNoVH, qNoVH, entryNoVH, fp, 5); out != outcomeFalse {
		t.Fatalf("missing AXValueHandler accepted: %v", out)
	}
	// TargetIsComposing rejects via TextInputFocusHandler override.
	compRec := &focusOverrideRecorder{}
	compRec.hasText = true
	compRec.textState = platform.TextState{MarkStart: 0, MarkEnd: 1}
	compRec.focusKnown = true
	compRec.focusID = "s1"
	aComp, qComp, entryComp := newAdapterWithHandler(compRec, &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{baseSlider()}})
	if out := runSet(aComp, qComp, entryComp, fp, 5); out != outcomeFalse || len(compRec.values) != 0 {
		t.Fatalf("composing target accepted: out=%v values=%v", out, compRec.values)
	}

	// runWriteSlot panic guard: early return on inactive adapter does NOT retire queue;
	// panic inside handler DOES retire queue and unblocks pending sibling slots.
	panicRec := &actionValueRecorder{onSetValue: func(string, string) { panic("boom") }}
	aPanic, qPanic, entryPanic := newAdapterWithHandler(panicRec, &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{baseSlider()}})
	aPanic.active = false
	aPanic.drainWriteQueue(qPanic)
	if qPanic.isRetired() {
		t.Fatal("inactive drainWriteQueue retired queue on early exit")
	}
	aPanic.active = true
	s1, slot1, _ := qPanic.reserve()
	s2, slot2, _ := qPanic.reserve()
	qPanic.submit(s1, writeRequest{kind: writeSetValue, pubEpoch: aPanic.pubEpoch, winEpoch: aPanic.winEpoch, nodeID: entryPanic.id, incarnation: entryPanic.incarnation, actionNodeID: "s1", fp: fp, valueFloat: 5, valueStr: "5"})
	qPanic.submit(s2, writeRequest{kind: writeSetValue, pubEpoch: aPanic.pubEpoch, winEpoch: aPanic.winEpoch, nodeID: entryPanic.id, incarnation: entryPanic.incarnation, actionNodeID: "s1", fp: fp, valueFloat: 5, valueStr: "5"})
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		aPanic.drainWriteQueue(qPanic)
	}()
	if !qPanic.isRetired() || slot1.state != slotClaimed || slot2.result.status != outcomeSkipped {
		t.Fatalf("panic guard state wrong: retired=%v s1=%v s2=%v", qPanic.isRetired(), slot1.state, slot2.result.status)
	}
}

func isGoroutineParkedInSubmit(stacks []byte) bool {
	for block := range bytes.SplitSeq(stacks, []byte("\n\n")) {
		if bytes.Contains(block, []byte("(*epochWriteQueue).submit(")) &&
			bytes.Contains(block, []byte("(*connRouter).handleValueCurrentSet(")) {
			return true
		}
	}
	return false
}

func TestATSPISemanticDisabledFocusAndTOCTOU(t *testing.T) {
	semBtn := &platform.AXNode{ID: "sem-f", Role: "button", Label: "Sem", Disabled: true, Actions: []string{"focus"}, Checked: -1}
	physBtn := &platform.AXNode{ID: "phys-f", Role: "button", Label: "Phys", Disabled: true, Checked: -1}
	if !isFocusableNode(semBtn) {
		t.Fatal("semantically disabled focus node must be focusable")
	}
	if isFocusableNode(physBtn) {
		t.Fatal("physically disabled node without focus action must not be focusable")
	}

	fp := captureFingerprint(semBtn)
	if fp.matches(semBtn) {
		t.Fatal("matches must reject Disabled node for non-focus actions")
	}
	if !fp.matchesFocus(semBtn) {
		t.Fatal("matchesFocus must accept unchanged semantically disabled focus node")
	}
	lostFocus := *semBtn
	lostFocus.Actions = nil
	if fp.matchesFocus(&lostFocus) {
		t.Fatal("matchesFocus must reject node that lost focus action")
	}
	flipped := *semBtn
	flipped.Disabled = false
	if fp.matchesFocus(&flipped) {
		t.Fatal("matchesFocus must reject Disabled flip")
	}

	rec := &focusRecorder{}
	mgr := newBusManager(busManagerConfig{onExternal: func() {}})
	q := newEpochWriteQueue(1, 9)
	a := &WindowAdapter{
		mgr: mgr, winID: 1, winEpoch: 9, pubEpoch: 1, active: true, scale: 1,
		handler: rec,
		root:    &platform.AXNode{ID: "w", Role: "window", Checked: -1, Children: []*platform.AXNode{semBtn}},
	}
	mgr.pubMu.Lock()
	mgr.pubState = PubActive
	mgr.allowedEpochs[9] = &epochBinding{winID: 1, winEpoch: 9, order: 1, queue: q}
	mgr.pubMu.Unlock()
	a.publishCurrentTree()
	entry := a.byKey[nodeKey{hasRawID: true, rawID: "sem-f"}]
	seq, slot, ok := q.reserve()
	if !ok {
		t.Fatal("reserve failed")
	}
	q.submit(seq, writeRequest{
		kind: writeGrabFocus, pubEpoch: a.pubEpoch, winEpoch: a.winEpoch,
		nodeID: entry.id, incarnation: entry.incarnation, actionNodeID: "sem-f", fp: fp,
	})
	a.drainWriteQueue(q)
	if slot.result.status != outcomeTrue || !reflect.DeepEqual(rec.snapshot(), []string{"sem-f:focus"}) {
		t.Fatalf("writeGrabFocus on sem-dis = (status=%v actions=%v), want (true, [sem-f:focus])", slot.result.status, rec.snapshot())
	}
}
