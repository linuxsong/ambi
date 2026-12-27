//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"errors"
	"image"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestPathParsingAndSanitization(t *testing.T) {
	valid := []struct {
		path dbus.ObjectPath
		want parsedPath
	}{
		{appRootPath, parsedPath{kind: pathAppRoot}},
		{accessibleBase, parsedPath{kind: pathAccessibleBase}},
		{"/org/a11y/atspi/accessible/e1", parsedPath{kind: pathEpochDir, winEpoch: 1}},
		{"/org/a11y/atspi/accessible/e42/7", parsedPath{kind: pathWindowNode, winEpoch: 42, nodeID: 7}},
	}
	for _, tc := range valid {
		if got := parseObjectPath(tc.path); got != tc.want {
			t.Fatalf("parseObjectPath(%q) = %+v, want %+v", tc.path, got, tc.want)
		}
	}
	invalid := []dbus.ObjectPath{
		"",
		"/org/a11y/atspi/accessible/e0",
		"/org/a11y/atspi/accessible/e01",
		"/org/a11y/atspi/accessible/e01/007",
		"/org/a11y/atspi/accessible/e1/0",
		"/org/a11y/atspi/accessible/e1/07",
		"/org/a11y/atspi/accessible/e1/2/3",
		"/org/a11y/atspi/accessible/ea/1",
		"/org/a11y/atspi/accessible/e1/2x",
		"/org/other/path",
	}
	for _, p := range invalid {
		if got := parseObjectPath(p); got.kind != pathInvalid {
			t.Fatalf("parseObjectPath(%q) = %+v, want invalid", p, got)
		}
	}

	if got := sanitizeText(""); got != "" {
		t.Fatalf("sanitizeText empty = %q", got)
	}
	if got := sanitizeText("hello 你好"); got != "hello 你好" {
		t.Fatalf("sanitizeText valid = %q", got)
	}
	if got := sanitizeText("a\x00b\xffc"); got != "ab\uFFFDc" {
		t.Fatalf("sanitizeText dirty = %q", got)
	}
	if got := sanitizeText("x\xffy"); got != "x\uFFFDy" {
		t.Fatalf("sanitizeText invalid utf8 = %q", got)
	}
	if allocs := testing.AllocsPerRun(50, func() { _ = sanitizeText("clean ASCII") }); allocs != 0 {
		t.Fatalf("sanitizeText clean allocs = %v, want 0", allocs)
	}
}

func TestCoordinatesRoundingClipAndWayland(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	child := &platform.AXNode{ID: "c", Role: "button", X: 10.4, Y: 20.6, W: 30.2, H: 15.0, Checked: -1, Actions: []string{"focus"}}
	offscreen := &platform.AXNode{ID: "off", Role: "button", X: 500, Y: 500, W: 40, H: 20, Checked: -1}
	ignored := &platform.AXNode{ID: "web", Role: "webview", X: 0, Y: 0, W: 10, H: 10, Checked: -1}
	scroller := &platform.AXNode{
		ID: "sc", Role: "scrollarea", X: 10, Y: 10, W: 50, H: 40, ShiftX: -5, ShiftY: -10, Scroller: true, Checked: -1,
		Children: []*platform.AXNode{child, offscreen, nil, ignored},
	}
	winRoot := &platform.AXNode{ID: "win", Role: "window", Label: "Main", X: 0, Y: 0, W: 100, H: 80, Checked: -1, Children: []*platform.AXNode{scroller}}

	// X11 with scale=2 and inner screen origin (100, 200).
	wsX11, _, _ := buildWindowSnapshot(1, 1, 1, 1, winRoot, true, 2, true, image.Rect(100, 200, 300, 360), nil, &nextID, &nextInc)
	if len(wsX11.nodes) != 4 {
		t.Fatalf("X11 node count = %d, want 4 (webview and nil skipped)", len(wsX11.nodes))
	}
	byID := func(ws *winSnapshot, raw string) *pubNode {
		for _, n := range ws.nodes {
			if n.accessibleID == raw {
				return n
			}
		}
		return nil
	}
	scNode := byID(wsX11, "sc")
	cNode := byID(wsX11, "c")
	offNode := byID(wsX11, "off")
	// Child raw win: wx1=10.4-5=5.4 -> 10.8, wy1=20.6-10=10.6 -> 21.2, wx2=35.6 -> 71.2, wy2=25.6 -> 51.2
	// Scroller clip: [20, 120) x [20, 100) -> visible child: [20, 71.2) x [21.2, 51.2)
	// math.Round both edges: x=20..71 (w=51), y=21..51 (h=30)
	// Unclipped parent origin (scroller): (20, 20) -> parentRect = (0, 1, 51, 30)
	// Screen origin (100, 200) -> screenRect = (120, 221, 51, 30)
	wantWin := rectI32{x: 20, y: 21, w: 51, h: 30}
	wantParent := rectI32{x: 0, y: 1, w: 51, h: 30}
	wantScreen := rectI32{x: 120, y: 221, w: 51, h: 30}
	if cNode.windowRect != wantWin || cNode.parentRect != wantParent || cNode.screenRect != wantScreen {
		t.Fatalf("X11 child rects: win=%+v parent=%+v screen=%+v, want %+v %+v %+v",
			cNode.windowRect, cNode.parentRect, cNode.screenRect, wantWin, wantParent, wantScreen)
	}
	if offNode.windowRect != (rectI32{}) || offNode.screenRect != (rectI32{}) || offNode.parentRect != (rectI32{}) {
		t.Fatalf("offscreen rects must be zero: %+v %+v %+v", offNode.windowRect, offNode.screenRect, offNode.parentRect)
	}
	if scNode.windowRect != (rectI32{x: 20, y: 20, w: 100, h: 80}) {
		t.Fatalf("scroller rect = %+v", scNode.windowRect)
	}

	// Wayland: CoordScreen == CoordWindow, logical scale=1.
	wsWL, _, _ := buildWindowSnapshot(1, 2, 1, 1, winRoot, false, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	cWL := byID(wsWL, "c")
	if cWL.screenRect != cWL.windowRect {
		t.Fatalf("Wayland CoordScreen %+v != CoordWindow %+v", cWL.screenRect, cWL.windowRect)
	}
	// Edge guard: clampInt32 and NaN scale fallback.
	if normalizeScale(math.NaN()) != 1 || normalizeScale(-2) != 1 {
		t.Fatal("normalizeScale failed invalid input fallback")
	}
	if clampInt32(math.MaxInt64) != math.MaxInt32 || clampInt32(math.MinInt64) != math.MinInt32 {
		t.Fatal("clampInt32 failed clamping")
	}
}

func TestRouterWireSignaturesErrorsAndGrabFocus(t *testing.T) {
	addr := startIsolatedBus(t)
	srvConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)

	var snapPtr atomic.Pointer[busSnapshot]
	var externalCalls atomic.Int64
	var nextID, nextInc atomic.Uint64
	q := newEpochWriteQueue(1, 10)
	btn := &platform.AXNode{ID: "btn", Role: "button", Label: "OK", Description: "Confirm", X: 10, Y: 20, W: 80, H: 30, Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{ID: "win", Role: "window", Label: "Demo", X: 0, Y: 0, W: 200, H: 100, Checked: -1, Children: []*platform.AXNode{btn}}
	ws, _, _ := buildWindowSnapshot(1, 10, 1, 1, win, true, 1, true, image.Rect(50, 60, 250, 160), nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{
		connGen:      1,
		windows:      map[uint64]*winSnapshot{10: ws},
		rootEpochs:   []uint64{10},
		sortedEpochs: []uint64{10},
	})

	uiEntered := make(chan struct{})
	uiRelease := make(chan struct{})
	var blockUI atomic.Bool
	var axCalls atomic.Int32
	var postFn func(uint64, *epochWriteQueue)
	router := newConnRouter(1, &snapPtr, func(ep uint64, queue *epochWriteQueue) {
		if postFn != nil {
			postFn(ep, queue)
		}
	}, 80*time.Millisecond, func() { externalCalls.Add(1) })
	postFn = func(_ uint64, queue *epochWriteQueue) {
		go func() {
			slot := queue.drainReady()
			if slot == nil {
				return
			}
			if blockUI.Load() {
				close(uiEntered)
				<-uiRelease
			}
			axCalls.Add(1)
			queue.settle(slot.seq, true)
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
	router.setExpectedRegistryOwner(srvConn.Names()[0])

	btnPath := formatNodePath(10, func() uint64 {
		for _, n := range ws.nodes {
			if n.accessibleID == "btn" {
				return n.id
			}
		}
		t.Fatal("btn node missing")
		return 0
	}())

	// nil busName safety on fresh router.
	if (&connRouter{}).busNameString() != "" {
		t.Fatal("zero-value busNameString must return empty string")
	}

	// D3614-2: Application.InterfaceVersion is uint32 ("u"), and Application.version is UnknownProperty.
	var iv dbus.Variant
	if err := clientConn.Object(busName, appRootPath).Call(propsIface+".Get", 0, applicationIface, "InterfaceVersion").Store(&iv); err != nil {
		t.Fatal(err)
	}
	if _, ok := iv.Value().(uint32); !ok {
		t.Fatalf("Application.InterfaceVersion type = %T, want uint32", iv.Value())
	}
	call := clientConn.Object(busName, appRootPath).Call(propsIface+".Get", 0, applicationIface, "version")
	if dbusErrName(call.Err) != errUnknownProperty {
		t.Fatalf("Application.version err = %v, want %s", call.Err, errUnknownProperty)
	}

	// Fixed Properties.Set error order: InvalidArgs -> UnknownInterface -> UnknownProperty -> PropertyReadOnly -> InvalidArgs (value type) -> AccessDenied -> ok.
	setErr := func(c *dbus.Conn, iface, prop string, val any) string {
		t.Helper()
		res := c.Object(busName, appRootPath).Call(propsIface+".Set", 0, iface, prop, dbus.MakeVariant(val))
		return dbusErrName(res.Err)
	}
	if got := dbusErrName(clientConn.Object(busName, appRootPath).Call(propsIface+".Set", 0, "only-one").Err); got != errInvalidArgs {
		t.Fatalf("bad Set arity err = %s", got)
	}
	if got := setErr(clientConn, "org.example.Nope", "Id", int32(1)); got != errUnknownInterface {
		t.Fatalf("unknown iface err = %s", got)
	}
	if got := setErr(clientConn, applicationIface, "Nope", int32(1)); got != errUnknownProperty {
		t.Fatalf("unknown prop err = %s", got)
	}
	if got := setErr(clientConn, applicationIface, "ToolkitName", "x"); got != errPropertyReadOnly {
		t.Fatalf("read-only prop err = %s", got)
	}
	if got := setErr(clientConn, applicationIface, "Id", "not-int32"); got != errInvalidArgs {
		t.Fatalf("wrong Id type err = %s, want InvalidArgs before AccessDenied", got)
	}
	if got := setErr(clientConn, applicationIface, "Id", int32(7)); got != errAccessDenied {
		t.Fatalf("unauthorized sender err = %s, want AccessDenied", got)
	}
	if got := setErr(srvConn, applicationIface, "Id", int32(42)); got != "" {
		t.Fatalf("authorized registry Set(Id) err = %s", got)
	}
	var gotID dbus.Variant
	if err := clientConn.Object(busName, appRootPath).Call(propsIface+".Get", 0, applicationIface, "Id").Store(&gotID); err != nil || gotID.Value() != int32(42) {
		t.Fatalf("Get(Id) = (%v, %v), want 42", gotID.Value(), err)
	}

	// D3614-1: Component.GetPosition and GetSize return wire signature "ii" (two separate int32s), GetExtents returns "(iiii)".
	posCall := clientConn.Object(busName, btnPath).Call(componentIface+".GetPosition", 0, uint32(CoordScreen))
	if posCall.Err != nil || len(posCall.Body) != 2 {
		t.Fatalf("GetPosition = (body=%v err=%v), want 2 int32s", posCall.Body, posCall.Err)
	}
	var px, py int32
	if err := posCall.Store(&px, &py); err != nil || px != 60 || py != 80 {
		t.Fatalf("GetPosition stored (%d, %d, err=%v), want (60, 80)", px, py, err)
	}
	sizeCall := clientConn.Object(busName, btnPath).Call(componentIface+".GetSize", 0)
	var sw, sh int32
	if err := sizeCall.Store(&sw, &sh); err != nil || sw != 80 || sh != 30 {
		t.Fatalf("GetSize stored (%d, %d, err=%v), want (80, 30)", sw, sh, err)
	}
	var ext rectWire
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".GetExtents", 0, uint32(CoordWindow)).Store(&ext); err != nil || ext != (rectWire{10, 20, 80, 30}) {
		t.Fatalf("GetExtents = (%+v, %v)", ext, err)
	}
	if err := dbusErrName(clientConn.Object(busName, btnPath).Call(componentIface+".GetExtents", 0, uint32(99)).Err); err != errInvalidArgs {
		t.Fatalf("invalid coordType err = %s, want InvalidArgs", err)
	}

	// D3614-3: SetExtents accepts both "(iiii)u" and "iiiiu", SetSize takes 2 ints; all return false.
	var okBool bool
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".SetExtents", 0, rectWire{1, 2, 3, 4}, uint32(CoordWindow)).Store(&okBool); err != nil || okBool {
		t.Fatalf("SetExtents((iiii)u) = (%v, %v), want (false, nil)", okBool, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".SetExtents", 0, int32(1), int32(2), int32(3), int32(4), uint32(CoordWindow)).Store(&okBool); err != nil || okBool {
		t.Fatalf("SetExtents(iiiiu) = (%v, %v), want (false, nil)", okBool, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".SetSize", 0, int32(10), int32(20)).Store(&okBool); err != nil || okBool {
		t.Fatalf("SetSize(ii) = (%v, %v), want (false, nil)", okBool, err)
	}
	if err := dbusErrName(clientConn.Object(busName, btnPath).Call(componentIface+".SetSize", 0, int32(10), int32(20), uint32(0)).Err); err != errInvalidArgs {
		t.Fatalf("SetSize(iiu) err = %s, want InvalidArgs", err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".SetPosition", 0, int32(1), int32(2), uint32(CoordWindow)).Store(&okBool); err != nil || okBool {
		t.Fatalf("SetPosition = (%v, %v), want (false, nil)", okBool, err)
	}

	// Empty interface lookup, UnknownObject sentinel, GetState au[2], and deterministic Introspect ordering.
	var roles []string
	if err := clientConn.Object(busName, appRootPath).Call(".GetInterfaces", 0).Store(&roles); err != nil || !reflect.DeepEqual(roles, []string{accessibleIface, applicationIface}) {
		t.Fatalf("LookupInterface(\"\") GetInterfaces = (%v, %v)", roles, err)
	}
	if err := dbusErrName(clientConn.Object(busName, "/org/a11y/atspi/accessible/e01/007").Call(accessibleIface+".GetRole", 0).Err); err != errUnknownObject {
		t.Fatalf("invalid path err = %s, want UnknownObject", err)
	}
	if err := dbusErrName(clientConn.Object(busName, "/org/a11y/atspi/accessible/e10").Call(accessibleIface+".GetRole", 0).Err); err != errUnknownObject {
		t.Fatalf("epoch dir non-Introspect err = %s, want UnknownObject", err)
	}
	var state []uint32
	if err := clientConn.Object(busName, btnPath).Call(accessibleIface+".GetState", 0).Store(&state); err != nil || len(state) != 2 {
		t.Fatalf("GetState = (%v, %v), want len 2", state, err)
	}
	var xmlDoc string
	if err := clientConn.Object(busName, "/org/a11y/atspi/accessible/e10").Call(introspectIface+".Introspect", 0).Store(&xmlDoc); err != nil || !strings.Contains(xmlDoc, `<node name="`) {
		t.Fatalf("epoch dir Introspect = (%q, %v)", xmlDoc, err)
	}
	if err := clientConn.Object(busName, appRootPath).Call(introspectIface+".Introspect", 0).Store(&xmlDoc); err != nil {
		t.Fatalf("root Introspect err = %v", err)
	}
	appStart := strings.Index(xmlDoc, `<interface name="org.a11y.atspi.Application">`)
	if appStart < 0 {
		t.Fatalf("root Introspect missing Application interface: %s", xmlDoc)
	}
	appEnd := strings.Index(xmlDoc[appStart:], `</interface>`)
	appXML := xmlDoc[appStart : appStart+appEnd]
	if strings.Contains(appXML, `name="version"`) || !strings.Contains(appXML, `name="InterfaceVersion" type="u"`) {
		t.Fatalf("Application XML invalid: %s", appXML)
	}

	// Verify GetAll, Accessible query methods, Application methods, and Component hit-testing.
	var allProps map[string]dbus.Variant
	if err := clientConn.Object(busName, appRootPath).Call(propsIface+".GetAll", 0, applicationIface).Store(&allProps); err != nil {
		t.Fatalf("root GetAll(Application) err = %v", err)
	}
	if _, hasVersion := allProps["version"]; hasVersion {
		t.Fatalf("GetAll(Application) unexpectedly contained version: %+v", allProps)
	}
	if _, ok := allProps["InterfaceVersion"].Value().(uint32); !ok {
		t.Fatalf("GetAll(Application).InterfaceVersion = %T, want uint32", allProps["InterfaceVersion"].Value())
	}
	if err := clientConn.Object(busName, appRootPath).Call(propsIface+".GetAll", 0, accessibleIface).Store(&allProps); err != nil {
		t.Fatalf("root GetAll(Accessible) err = %v", err)
	}
	if p, ok := allProps["Parent"].Value().([]any); !ok || len(p) != 2 || p[0] != "" || p[1] != nullPath {
		t.Fatalf("root GetAll(Accessible).Parent = %#v, want ['', %q]", allProps["Parent"].Value(), nullPath)
	}
	if err := clientConn.Object(busName, btnPath).Call(propsIface+".GetAll", 0, accessibleIface).Store(&allProps); err != nil || allProps["Name"].Value() != "OK" {
		t.Fatalf("btn GetAll(Accessible) = (%+v, %v)", allProps, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(propsIface+".GetAll", 0, componentIface).Store(&allProps); err != nil || allProps["version"].Value() != componentIfaceVersion {
		t.Fatalf("btn GetAll(Component) = (%+v, %v)", allProps, err)
	}
	var strVal string
	if err := clientConn.Object(busName, appRootPath).Call(applicationIface+".GetLocale", 0, uint32(0)).Store(&strVal); err != nil || strVal != "" {
		t.Fatalf("GetLocale = (%q, %v)", strVal, err)
	}
	if err := clientConn.Object(busName, appRootPath).Call(applicationIface+".GetApplicationBusAddress", 0).Store(&strVal); err != nil || strVal != "" {
		t.Fatalf("GetApplicationBusAddress = (%q, %v)", strVal, err)
	}
	if err := clientConn.Object(busName, appRootPath).Call(applicationIface+".RegisterEventListener", 0, "object:").Err; err != nil {
		t.Fatalf("RegisterEventListener err = %v", err)
	}
	if err := clientConn.Object(busName, appRootPath).Call(applicationIface+".DeregisterEventListener", 0, "object:").Err; err != nil {
		t.Fatalf("DeregisterEventListener err = %v", err)
	}
	var idx int32
	if err := clientConn.Object(busName, formatNodePath(10, ws.rootID)).Call(accessibleIface+".GetIndexInParent", 0).Store(&idx); err != nil || idx != 0 {
		t.Fatalf("win GetIndexInParent = (%d, %v), want 0", idx, err)
	}
	var childRef objectRef
	if err := clientConn.Object(busName, appRootPath).Call(accessibleIface+".GetChildAtIndex", 0, int32(0)).Store(&childRef); err != nil || childRef.Path != formatNodePath(10, ws.rootID) {
		t.Fatalf("root GetChildAtIndex(0) = (%+v, %v)", childRef, err)
	}
	if err := clientConn.Object(busName, appRootPath).Call(accessibleIface+".GetChildAtIndex", 0, int32(9)).Store(&childRef); err != nil || childRef != nullRef {
		t.Fatalf("root GetChildAtIndex(9) = (%+v, %v), want nullRef", childRef, err)
	}
	var rname string
	if err := clientConn.Object(busName, btnPath).Call(accessibleIface+".GetRoleName", 0).Store(&rname); err != nil || rname != "push button" {
		t.Fatalf("btn GetRoleName = (%q, %v), want push button", rname, err)
	}
	var rels []relationEntry
	if err := clientConn.Object(busName, btnPath).Call(accessibleIface+".GetRelationSet", 0).Store(&rels); err != nil || len(rels) != 0 {
		t.Fatalf("GetRelationSet = (%+v, %v)", rels, err)
	}
	var attrs map[string]string
	if err := clientConn.Object(busName, btnPath).Call(accessibleIface+".GetAttributes", 0).Store(&attrs); err != nil || len(attrs) != 0 {
		t.Fatalf("GetAttributes = (%+v, %v)", attrs, err)
	}
	var appRef objectRef
	if err := clientConn.Object(busName, btnPath).Call(accessibleIface+".GetApplication", 0).Store(&appRef); err != nil || appRef.Path != appRootPath {
		t.Fatalf("GetApplication = (%+v, %v)", appRef, err)
	}
	var contains bool
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".Contains", 0, int32(15), int32(25), uint32(CoordWindow)).Store(&contains); err != nil || !contains {
		t.Fatalf("Contains inside = (%v, %v), want true", contains, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".Contains", 0, int32(5), int32(5), uint32(CoordWindow)).Store(&contains); err != nil || contains {
		t.Fatalf("Contains outside = (%v, %v), want false", contains, err)
	}
	var hitRef objectRef
	if err := clientConn.Object(busName, formatNodePath(10, ws.rootID)).Call(componentIface+".GetAccessibleAtPoint", 0, int32(15), int32(25), uint32(CoordWindow)).Store(&hitRef); err != nil || hitRef.Path != btnPath {
		t.Fatalf("GetAccessibleAtPoint hit = (%+v, %v), want %s", hitRef, err, btnPath)
	}
	if err := clientConn.Object(busName, formatNodePath(10, ws.rootID)).Call(componentIface+".GetAccessibleAtPoint", 0, int32(999), int32(999), uint32(CoordWindow)).Store(&hitRef); err != nil || hitRef != nullRef {
		t.Fatalf("GetAccessibleAtPoint miss = (%+v, %v), want nullRef", hitRef, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".ScrollTo", 0, uint32(6)).Store(&okBool); err != nil || okBool {
		t.Fatalf("ScrollTo(6) = (%v, %v), want (false, nil)", okBool, err)
	}
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".ScrollToPoint", 0, uint32(0), int32(1), int32(2)).Store(&okBool); err != nil || okBool {
		t.Fatalf("ScrollToPoint = (%v, %v), want (false, nil)", okBool, err)
	}
	if err := dbusErrName(clientConn.Object(busName, btnPath).Call(componentIface+".ScrollToPoint", 0, uint32(3), int32(1), int32(2)).Err); err != errInvalidArgs {
		t.Fatalf("ScrollToPoint(coord=3) err = %s, want InvalidArgs", err)
	}

	// GrabFocus succeeds normally and increments ExternalEventAccessibility.
	var focused bool
	if err := clientConn.Object(busName, btnPath).Call(componentIface+".GrabFocus", 0).Store(&focused); err != nil || !focused || axCalls.Load() != 1 {
		t.Fatalf("GrabFocus = (%v, err=%v, axCalls=%d)", focused, err, axCalls.Load())
	}
	if externalCalls.Load() == 0 {
		t.Fatal("ExternalEventAccessibility was not reported")
	}

	// D3614-5: once UI claims the slot (slotClaimed), retire() skips it and timeout returns org.freedesktop.DBus.Error.Timeout.
	blockUI.Store(true)
	grabErrCh := make(chan error, 1)
	go func() {
		grabErrCh <- clientConn.Object(busName, btnPath).Call(componentIface+".GrabFocus", 0).Err
	}()
	<-uiEntered
	q.retire()
	if err := <-grabErrCh; dbusErrName(err) != errTimeout {
		t.Fatalf("GrabFocus after slotClaimed + timeout err = %v, want %s", err, errTimeout)
	}
	close(uiRelease)
}

func TestRouterTerminateRacesAndPendingCancel(t *testing.T) {
	var snapPtr atomic.Pointer[busSnapshot]
	q := newEpochWriteQueue(1, 5)
	var nextID, nextInc atomic.Uint64
	btn := &platform.AXNode{ID: "btn", Role: "button", Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn}}
	ws, _, _ := buildWindowSnapshot(1, 5, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{5: ws}, rootEpochs: []uint64{5}, sortedEpochs: []uint64{5}})

	var btnID uint64
	for _, n := range ws.nodes {
		if n.accessibleID == "btn" {
			btnID = n.id
		}
	}
	var posted atomic.Int32
	router := newConnRouter(1, &snapPtr, func(uint64, *epochWriteQueue) { posted.Add(1) }, 50*time.Millisecond, func() {})
	msg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(formatNodePath(5, btnID)),
			dbus.FieldInterface: dbus.MakeVariant(componentIface),
			dbus.FieldMember:    dbus.MakeVariant("GrabFocus"),
		},
	}

	// Simulate Terminate completing before handleGrabFocus calls postDrain.
	router.IncomingInterceptor(msg)
	if len(router.pending) != 1 {
		t.Fatalf("pending len = %d, want 1", len(router.pending))
	}
	// Take pending first, then terminate before handleGrabFocus enters postDrain.
	pw, ok := router.takePending(msg)
	if !ok {
		t.Fatal("expected reserved pending entry")
	}
	router.terminated.Store(true)
	router.pendingMu.Lock()
	router.pending[msg] = pw
	router.pendingMu.Unlock()
	res, err := router.handleGrabFocus(routedObject{router: router, kind: pathWindowNode, winEpoch: 5, nodeID: btnID}, callEnvelope{msg: msg})
	if err != nil || !reflect.DeepEqual(res, []any{false}) || posted.Load() != 0 {
		t.Fatalf("terminated handleGrabFocus = (%v, %v, posted=%d), want ([false], nil, 0)", res, err, posted.Load())
	}

	// IncomingInterceptor after Terminate must leave pending empty and never reserve.
	msg2 := &dbus.Message{
		Type:    dbus.TypeMethodCall,
		Headers: msg.Headers,
	}
	router.Terminate()
	router.IncomingInterceptor(msg2)
	if len(router.pending) != 0 {
		t.Fatalf("IncomingInterceptor reserved after Terminate: %d", len(router.pending))
	}

	// Unclaimed slot cancelled on timeout returns false (zero side effects).
	q2 := newEpochWriteQueue(2, 6)
	seq, slot, ok := q2.reserve()
	if !ok || !q2.submit(seq, writeRequest{winEpoch: 6, nodeID: 1}) {
		t.Fatal("reserve/submit failed")
	}
	r2 := newConnRouter(2, &snapPtr, nil, 15*time.Millisecond, func() {})
	out, err := r2.waitBoolWriteResult(pendingWrite{queue: q2, seq: seq, slot: slot}, "GrabFocus")
	if err != nil || !reflect.DeepEqual(out, []any{false}) {
		t.Fatalf("unclaimed timeout = (%v, %v), want ([false], nil)", out, err)
	}
	// Verify UI drainReady sees nothing after cancellation.
	if q2.drainReady() != nil {
		t.Fatal("cancelled slot must never be claimed by UI")
	}
}

func TestRouterConcurrentTerminateAndInterceptor(t *testing.T) {
	var snapPtr atomic.Pointer[busSnapshot]
	q := newEpochWriteQueue(1, 1)
	var nextID, nextInc atomic.Uint64
	btn := &platform.AXNode{ID: "btn", Role: "button", Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn}}
	ws, _, _ := buildWindowSnapshot(1, 1, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{1: ws}, rootEpochs: []uint64{1}, sortedEpochs: []uint64{1}})
	var btnID uint64
	for _, n := range ws.nodes {
		if n.accessibleID == "btn" {
			btnID = n.id
		}
	}

	for range 32 {
		router := newConnRouter(1, &snapPtr, nil, 20*time.Millisecond, func() {})
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			wg.Go(func() {
				<-start
				msg := &dbus.Message{
					Type: dbus.TypeMethodCall,
					Headers: map[dbus.HeaderField]dbus.Variant{
						dbus.FieldPath:      dbus.MakeVariant(formatNodePath(1, btnID)),
						dbus.FieldInterface: dbus.MakeVariant(componentIface),
						dbus.FieldMember:    dbus.MakeVariant("GrabFocus"),
					},
				}
				router.IncomingInterceptor(msg)
			})
		}
		wg.Go(func() {
			<-start
			router.Terminate()
		})
		close(start)
		wg.Wait()
		router.Terminate()
		if len(router.pending) != 0 {
			t.Fatalf("pending not empty after Terminate: %d", len(router.pending))
		}
	}
}

func dbusErrName(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := errors.AsType[*dbus.Error](err); ok {
		return de.Name
	}
	if de, ok := errors.AsType[dbus.Error](err); ok {
		return de.Name
	}
	return err.Error()
}

func TestGetLayerAndAccessibleAtPointSemantics(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	// Tree:
	//   win (0,0,300,200) [X11 inner origin=(100,200), scale=1]
	//     panel (non-scroller, 10,10,50,50)
	//       backBtn (15,15,40,40)
	//       frontBtn (25,25,20,20)    -- overlaps backBtn; later sibling wins
	//       outsideBtn (100,10,30,30) -- intentionally outside non-scroller panel
	//     scroller (Scroller=true, 200,10,40,40)
	//       clippedBtn (210,15,60,20) -- clipped to [200,240) x [15,35)
	backBtn := &platform.AXNode{ID: "back", Role: "button", X: 15, Y: 15, W: 40, H: 40, Checked: -1}
	frontBtn := &platform.AXNode{ID: "front", Role: "button", X: 25, Y: 25, W: 20, H: 20, Checked: -1}
	outsideBtn := &platform.AXNode{ID: "out", Role: "button", X: 100, Y: 10, W: 30, H: 30, Checked: -1}
	panel := &platform.AXNode{
		ID: "panel", Role: "group", Label: "P", X: 10, Y: 10, W: 50, H: 50, Checked: -1,
		Children: []*platform.AXNode{backBtn, frontBtn, outsideBtn},
	}
	clippedBtn := &platform.AXNode{ID: "clipped", Role: "button", X: 210, Y: 15, W: 60, H: 20, Checked: -1}
	scroller := &platform.AXNode{
		ID: "sc", Role: "scrollarea", X: 200, Y: 10, W: 40, H: 40, Scroller: true, Checked: -1,
		Children: []*platform.AXNode{clippedBtn},
	}
	win := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", X: 0, Y: 0, W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{panel, scroller},
	}
	ws, _, _ := buildWindowSnapshot(1, 3, 1, 1, win, true, 1, true, image.Rect(100, 200, 400, 400), nil, &nextID, &nextInc)
	find := func(raw string) *pubNode {
		for _, n := range ws.nodes {
			if n.accessibleID == raw {
				return n
			}
		}
		t.Fatalf("missing node %q", raw)
		return nil
	}
	winN := find("win")
	panelN := find("panel")
	backN := find("back")
	frontN := find("front")
	outN := find("out")
	clippedN := find("clipped")

	// P1-5: top-level FRAME layer is 7 (LayerWindow); descendants are 3 (LayerWidget).
	if winN.layer != LayerWindow {
		t.Fatalf("window layer = %d, want %d (LayerWindow)", winN.layer, LayerWindow)
	}
	if panelN.layer != LayerWidget || frontN.layer != LayerWidget {
		t.Fatalf("child layers = (%d, %d), want %d (LayerWidget)", panelN.layer, frontN.layer, LayerWidget)
	}

	// P1-6: deepest descendant in reverse draw order; never returns caller itself.
	if got := hitTestChildren(ws, winN, 30, 30, uint32(CoordWindow)); got != frontN.id {
		t.Fatalf("overlap hit = %d, want front (%d)", got, frontN.id)
	}
	if got := hitTestChildren(ws, winN, 16, 16, uint32(CoordWindow)); got != backN.id {
		t.Fatalf("back-only hit = %d, want back (%d)", got, backN.id)
	}
	// Non-scroller panel must NOT prune descendants outside its own box.
	if got := hitTestChildren(ws, panelN, 110, 20, uint32(CoordWindow)); got != outN.id {
		t.Fatalf("outside non-scroller hit = %d, want out (%d)", got, outN.id)
	}
	// Scroller clips descendant to [200,240).
	if got := hitTestChildren(ws, winN, 235, 20, uint32(CoordWindow)); got != clippedN.id {
		t.Fatalf("inside scroller clip hit = %d, want clipped (%d)", got, clippedN.id)
	}
	if got := hitTestChildren(ws, winN, 250, 20, uint32(CoordWindow)); got != 0 {
		t.Fatalf("outside scroller clip hit = %d, want 0 (nullRef)", got)
	}
	// Empty area on container and calls on leaf nodes return 0 (nullRef).
	if got := hitTestChildren(ws, winN, 180, 180, uint32(CoordWindow)); got != 0 {
		t.Fatalf("window empty space hit = %d, want 0", got)
	}
	if got := hitTestChildren(ws, frontN, 30, 30, uint32(CoordWindow)); got != 0 {
		t.Fatalf("leaf hit = %d, want 0", got)
	}
	// X11 CoordScreen origin (100,200).
	if got := hitTestChildren(ws, winN, 130, 230, uint32(CoordScreen)); got != frontN.id {
		t.Fatalf("CoordScreen hit = %d, want front (%d)", got, frontN.id)
	}
	// CoordParent on top-level FRAME uses CoordScreen.
	if got := hitTestChildren(ws, winN, 130, 230, uint32(CoordParent)); got != frontN.id {
		t.Fatalf("root CoordParent hit = %d, want front (%d)", got, frontN.id)
	}
	// CoordParent on nested panel uses panel's unclipped parent origin (0,0 here);
	// verify nested child under offset panel shifts accurately via int64.
	subBtn := &platform.AXNode{ID: "sub", Role: "button", X: 60, Y: 70, W: 20, H: 20, Checked: -1}
	subPanel := &platform.AXNode{ID: "subp", Role: "group", Label: "SP", X: 50, Y: 60, W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{subBtn}}
	offsetWin := &platform.AXNode{
		ID: "ow", Role: "window", Label: "OW", X: 0, Y: 0, W: 300, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "outer", Role: "group", Label: "O", X: 40, Y: 20, W: 200, H: 200, Checked: -1, Children: []*platform.AXNode{subPanel}},
		},
	}
	wsOff, _, _ := buildWindowSnapshot(1, 4, 1, 1, offsetWin, true, 1, true, image.Rect(10, 10, 310, 310), nil, &nextID, &nextInc)
	var subPanelN, subBtnN *pubNode
	for _, n := range wsOff.nodes {
		switch n.accessibleID {
		case "subp":
			subPanelN = n
		case "sub":
			subBtnN = n
		}
	}
	// subPanel's parent ("outer") starts at (40,20), so CoordParent (25,55) -> window (65,75) hits subBtn [60,80)x[70,90).
	if got := hitTestChildren(wsOff, subPanelN, 25, 55, uint32(CoordParent)); got != subBtnN.id {
		t.Fatalf("nested CoordParent hit = %d, want subBtn (%d)", got, subBtnN.id)
	}
	// math.MaxInt32 + positive parentOrigin must NOT wrap/clamp into a false hit.
	if got := hitTestChildren(wsOff, subPanelN, math.MaxInt32, math.MaxInt32, uint32(CoordParent)); got != 0 {
		t.Fatalf("MaxInt32 CoordParent overflowed into hit %d", got)
	}

	// Fractional scale=1.25 3-level nesting preserves parentRect additivity with parentOrigin and GetAccessibleAtPoint.
	fracLeaf := &platform.AXNode{ID: "fl", Role: "button", X: 3.1, Y: 5.1, W: 11.4, H: 9.4, Checked: -1}
	fracMid := &platform.AXNode{ID: "fm", Role: "group", Label: "FM", X: 2.3, Y: 4.3, W: 40, H: 30, Checked: -1, Children: []*platform.AXNode{fracLeaf}}
	fracOuter := &platform.AXNode{ID: "fo", Role: "group", Label: "FO", X: 1.3, Y: 2.3, W: 80, H: 80, Checked: -1, Children: []*platform.AXNode{fracMid}}
	fracWin := &platform.AXNode{ID: "fw", Role: "window", Label: "FW", X: 0, Y: 0, W: 100, H: 100, Checked: -1, Children: []*platform.AXNode{fracOuter}}
	wsFrac, _, _ := buildWindowSnapshot(1, 5, 1, 1, fracWin, true, 1.25, true, image.Rect(0, 0, 125, 125), nil, &nextID, &nextInc)
	var foN, fmN, flN *pubNode
	for _, n := range wsFrac.nodes {
		switch n.accessibleID {
		case "fo":
			foN = n
		case "fm":
			fmN = n
		case "fl":
			flN = n
		}
	}
	if int64(flN.parentRect.x)+flN.parentOriginX != int64(flN.windowRect.x) ||
		int64(flN.parentRect.y)+flN.parentOriginY != int64(flN.windowRect.y) ||
		flN.parentRect.w != flN.windowRect.w || flN.parentRect.h != flN.windowRect.h {
		t.Fatalf("fractional parentRect not additive: parent=%+v origin=(%d,%d) win=%+v",
			flN.parentRect, flN.parentOriginX, flN.parentOriginY, flN.windowRect)
	}
	if int64(fmN.parentRect.x)+fmN.parentOriginX != int64(fmN.windowRect.x) || fmN.parentOriginX == 0 {
		t.Fatalf("fractional mid parentRect not additive: mid=%+v outer=%+v", fmN, foN)
	}
	// On fm, CoordParent is relative to fm's unclipped parent origin (foN).
	queryX := int32(int64(flN.windowRect.x) - fmN.parentOriginX)
	queryY := int32(int64(flN.windowRect.y) - fmN.parentOriginY)
	if got := hitTestChildren(wsFrac, fmN, queryX, queryY, uint32(CoordParent)); got != flN.id {
		t.Fatalf("fractional CoordParent hit = %d, want fl (%d)", got, flN.id)
	}
	if got := roundRectI32(rectF{x1: math.NaN(), y1: 0, x2: 10, y2: 10}); got != (rectI32{}) {
		t.Fatalf("roundRectI32(NaN) = %+v, want zero", got)
	}
}

func TestIntrospectAccessibleBaseIndentation(t *testing.T) {
	var snapPtr atomic.Pointer[busSnapshot]
	snapPtr.Store(&busSnapshot{connGen: 1, sortedEpochs: []uint64{2, 5}})
	r := newConnRouter(1, &snapPtr, nil, 0, func() {})
	out, err := r.handleIntrospect(routedObject{router: r, path: accessibleBase, kind: pathAccessibleBase}, nil)
	if err != nil {
		t.Fatal(err)
	}
	xmlDoc := out[0].(string)
	if !strings.Contains(xmlDoc, "\n  <node name=\"root\"/>\n  <node name=\"e2\"/>\n  <node name=\"e5\"/>") {
		t.Fatalf("accessibleBase Introspect indentation wrong:\n%s", xmlDoc)
	}
}

func TestQueueSettleRaceCancelWakeAndLazyPrune(t *testing.T) {
	// P1-2: settle(true) + advanceConsumeLocked removes slot from q.slots, yet
	// tryCancelOrInspect(slot) must still report outcomeTrue (never outcomeSkipped).
	q := newEpochWriteQueue(1, 1)
	seq, slot, ok := q.reserve()
	if !ok || !q.submit(seq, writeRequest{winEpoch: 1, nodeID: 1}) {
		t.Fatal("reserve/submit failed")
	}
	if q.drainReady() != slot {
		t.Fatal("expected slot to be claimed")
	}
	q.settle(seq, true)
	if _, exists := q.slots[seq]; exists {
		t.Fatal("expected settled head slot to be removed from q.slots")
	}
	claimed, settled, outcome, headReady := q.tryCancelOrInspect(slot)
	if claimed || !settled || outcome != outcomeTrue || headReady {
		t.Fatalf("tryCancelOrInspect after settle(true) = (claimed=%v settled=%v outcome=%v headReady=%v)",
			claimed, settled, outcome, headReady)
	}

	// P1-3: cancelling non-head seq=2 does NOT wake UI; cancelling head seq=1 advances
	// prefix and returns headReady=true for ready seq=2 -> maybePostDrain fires once.
	var snapPtr atomic.Pointer[busSnapshot]
	var posts atomic.Int32
	r := newConnRouter(1, &snapPtr, func(uint64, *epochWriteQueue) { posts.Add(1) }, 50*time.Millisecond, func() {})
	q2 := newEpochWriteQueue(1, 2)
	s1, _, _ := q2.reserve()
	s2, _, _ := q2.reserve()
	s3, _, _ := q2.reserve()
	if !q2.submit(s2, writeRequest{winEpoch: 2, nodeID: 2}) {
		t.Fatal("submit s2 failed")
	}
	// Cancel non-head s3: must not post.
	r.cancelSlot(q2, s3)
	if posts.Load() != 0 {
		t.Fatalf("non-head cancel triggered postDrain: %d", posts.Load())
	}
	// Cancel head s1: advances to ready s2 and triggers postDrain once.
	r.cancelSlot(q2, s1)
	if posts.Load() != 1 {
		t.Fatalf("head cancel did not trigger postDrain once: %d", posts.Load())
	}

	// P1-1: submit() followed by UI claim + Terminate() honors D3614-5 (errTimeout);
	// submit() followed by unclaimed Terminate() returns false (zero side effects).
	var nextID, nextInc atomic.Uint64
	btn := &platform.AXNode{ID: "btn", Role: "button", Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn}}
	ws, _, _ := buildWindowSnapshot(1, 7, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	q3 := newEpochWriteQueue(1, 7)
	ws.queue = q3
	var btnID uint64
	for _, n := range ws.nodes {
		if n.accessibleID == "btn" {
			btnID = n.id
		}
	}
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{7: ws}, rootEpochs: []uint64{7}, sortedEpochs: []uint64{7}})

	rClaim := newConnRouter(1, &snapPtr, func(uint64, *epochWriteQueue) {}, 50*time.Millisecond, func() {})
	msgC := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(formatNodePath(7, btnID)),
			dbus.FieldInterface: dbus.MakeVariant(componentIface),
			dbus.FieldMember:    dbus.MakeVariant("GrabFocus"),
		},
	}
	rClaim.IncomingInterceptor(msgC)
	pwC, ok := rClaim.takePending(msgC)
	if !ok || !pwC.queue.submit(pwC.seq, writeRequest{winEpoch: 7, nodeID: btnID}) {
		t.Fatal("failed to submit claimed test slot")
	}
	if pwC.queue.drainReady() != pwC.slot {
		t.Fatal("expected UI claim")
	}
	// Terminate skips slotClaimed and marks queue retired; finishCanceledOrClaimed returns errTimeout.
	rClaim.Terminate()
	if _, err := rClaim.finishCanceledOrClaimed(pwC, "claimed after terminate"); dbusErrName(err) != errTimeout {
		t.Fatalf("claimed + Terminate err = %v, want %s", err, errTimeout)
	}
	// Unclaimed submitted slot under Terminate resolves to false.
	q4 := newEpochWriteQueue(1, 8)
	ws4, _, _ := buildWindowSnapshot(1, 8, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws4.queue = q4
	var btnID4 uint64
	for _, n := range ws4.nodes {
		if n.accessibleID == "btn" {
			btnID4 = n.id
		}
	}
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{8: ws4}, rootEpochs: []uint64{8}, sortedEpochs: []uint64{8}})
	rUnclaim := newConnRouter(1, &snapPtr, func(uint64, *epochWriteQueue) {}, 50*time.Millisecond, func() {})
	msgU := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(formatNodePath(8, btnID4)),
			dbus.FieldInterface: dbus.MakeVariant(componentIface),
			dbus.FieldMember:    dbus.MakeVariant("GrabFocus"),
		},
	}
	rUnclaim.IncomingInterceptor(msgU)
	pwU, ok := rUnclaim.takePending(msgU)
	if !ok || !pwU.queue.submit(pwU.seq, writeRequest{winEpoch: 8, nodeID: btnID4}) {
		t.Fatal("failed to submit unclaimed test slot")
	}
	rUnclaim.Terminate()
	if res, err := rUnclaim.finishCanceledOrClaimed(pwU, "unclaimed after terminate"); err != nil || !reflect.DeepEqual(res, []any{false}) {
		t.Fatalf("unclaimed + Terminate = (%v, %v), want ([false], nil)", res, err)
	}

	// P1-1: lazy pruning of retired queues on r.queues when new windows open.
	q5 := newEpochWriteQueue(1, 9)
	ws5, _, _ := buildWindowSnapshot(1, 9, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws5.queue = q5
	var btnID5 uint64
	for _, n := range ws5.nodes {
		if n.accessibleID == "btn" {
			btnID5 = n.id
		}
	}
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{9: ws5}, rootEpochs: []uint64{9}, sortedEpochs: []uint64{9}})
	rPrune := newConnRouter(1, &snapPtr, func(uint64, *epochWriteQueue) {}, 50*time.Millisecond, func() {})
	retiredQ := newEpochWriteQueue(1, 99)
	retiredQ.retire()
	rPrune.pendingMu.Lock()
	rPrune.queues[retiredQ] = struct{}{}
	rPrune.pendingMu.Unlock()
	msgP := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(formatNodePath(9, btnID5)),
			dbus.FieldInterface: dbus.MakeVariant(componentIface),
			dbus.FieldMember:    dbus.MakeVariant("GrabFocus"),
		},
	}
	rPrune.IncomingInterceptor(msgP)
	rPrune.pendingMu.Lock()
	_, retiredStillPresent := rPrune.queues[retiredQ]
	_, activePresent := rPrune.queues[q5]
	rPrune.pendingMu.Unlock()
	if retiredStillPresent || !activePresent {
		t.Fatalf("lazy queue prune failed: retiredPresent=%v activePresent=%v", retiredStillPresent, activePresent)
	}
	rPrune.Terminate()
}
