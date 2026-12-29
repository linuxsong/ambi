//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestCacheRouterContractAndPreEmbedReadiness(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)

	var preEmbedItems []cacheItem
	var preEmbedVer uint32
	var preEmbedErr error
	regSrv := &fakeSocketRegistry{}
	regSrv.onEmbed = func(plug objectRef) (objectRef, *dbus.Error) {
		// Query /org/a11y/atspi/cache synchronously INSIDE Socket.Embed to prove
		// Cache v2 is already mounted before Embed finishes.
		var verVar dbus.Variant
		if err := regConn.Object(plug.Name, cachePath).Call(propsIface+".Get", 0, cacheIface, "version").Store(&verVar); err != nil {
			preEmbedErr = err
		} else {
			preEmbedVer, _ = verVar.Value().(uint32)
		}
		if err := regConn.Object(plug.Name, cachePath).Call(cacheIface+".GetItems", 0).Store(&preEmbedItems); err != nil && preEmbedErr == nil {
			preEmbedErr = err
		}
		return objectRef{Name: "org.a11y.atspi.Registry", Path: appRootPath}, nil
	}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	sigCh := make(chan *dbus.Signal, 64)
	clientConn.Signal(sigCh)
	defer clientConn.RemoveSignal(sigCh)
	if err := clientConn.AddMatchSignal(dbus.WithMatchInterface(cacheIface)); err != nil {
		t.Fatal(err)
	}
	if err := clientConn.AddMatchSignal(dbus.WithMatchInterface(eventObjectIface)); err != nil {
		t.Fatal(err)
	}
	if err := clientConn.AddMatchSignal(dbus.WithMatchInterface(eventWindowIface)); err != nil {
		t.Fatal(err)
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 64)
	post := func(fn func()) { posted <- fn }
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}

	w := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w.Close()
	w.SetFocused(true)
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "CacheWin", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "Go", X: 5, Y: 5, W: 40, H: 20, Checked: -1, Actions: []string{"press", "focus"}},
		},
	})

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "Cache Ready emitted", func() bool {
		drainPosted()
		for {
			select {
			case s := <-sigCh:
				if s.Path == cachePath && s.Name == cacheIface+".Ready" {
					return true
				}
			default:
				return false
			}
		}
	})
	if preEmbedErr != nil {
		t.Fatalf("Cache query inside Embed failed: %v", preEmbedErr)
	}
	if preEmbedVer != 2 {
		t.Fatalf("pre-Embed Cache.version = %d, want 2", preEmbedVer)
	}
	if len(preEmbedItems) != 1 || preEmbedItems[0].Node.Path != appRootPath || preEmbedItems[0].Parent != nullRef || preEmbedItems[0].Index != -1 || preEmbedItems[0].Role != uint32(RoleApplication) {
		t.Fatalf("pre-Embed GetItems = %+v, want single Application item", preEmbedItems)
	}

	regSrv.mu.Lock()
	appBus := regSrv.embeds[0].Name
	regSrv.mu.Unlock()
	cacheObj := clientConn.Object(appBus, cachePath)

	// Properties.GetAll, Introspect, empty-interface dispatch, read-only Set, invalid args/method/interface.
	var allProps map[string]dbus.Variant
	if err := cacheObj.Call(propsIface+".GetAll", 0, cacheIface).Store(&allProps); err != nil {
		t.Fatalf("Cache GetAll err = %v", err)
	}
	if v, ok := allProps["version"].Value().(uint32); !ok || v != 2 {
		t.Fatalf("Cache GetAll version = %#v, want uint32(2)", allProps["version"].Value())
	}
	var xmlDoc string
	if err := cacheObj.Call(introspectIface+".Introspect", 0).Store(&xmlDoc); err != nil || !strings.Contains(xmlDoc, `name="org.a11y.atspi.Cache"`) {
		t.Fatalf("Cache Introspect err=%v xml=%q", err, xmlDoc)
	}
	var emptyIfaceItems []cacheItem
	if err := cacheObj.Call("GetItems", 0).Store(&emptyIfaceItems); err != nil || len(emptyIfaceItems) != 1 {
		t.Fatalf("empty-interface GetItems = (%+v, %v)", emptyIfaceItems, err)
	}
	if got := dbusErrName(cacheObj.Call(propsIface+".Set", 0, cacheIface, "version", dbus.MakeVariant(uint32(3))).Err); got != errPropertyReadOnly {
		t.Fatalf("Cache.version Set err = %s, want PropertyReadOnly", got)
	}
	if got := dbusErrName(cacheObj.Call(propsIface+".Get", 0, cacheIface, "NoSuchProp").Err); got != errUnknownProperty {
		t.Fatalf("Cache unknown prop err = %s, want UnknownProperty", got)
	}
	if got := dbusErrName(cacheObj.Call(cacheIface+".GetItems", 0, "bad").Err); got != errInvalidArgs {
		t.Fatalf("Cache.GetItems bad args err = %s, want InvalidArgs", got)
	}
	if got := dbusErrName(cacheObj.Call(cacheIface+".NoSuchMethod", 0).Err); got != errUnknownMethod {
		t.Fatalf("Cache unknown method err = %s, want UnknownMethod", got)
	}
	if got := dbusErrName(cacheObj.Call(accessibleIface+".GetRole", 0).Err); got != errUnknownInterface {
		t.Fatalf("Cache Accessible interface err = %s, want UnknownInterface", got)
	}
	if got := dbusErrName(clientConn.Object(appBus, dbus.ObjectPath("/org/a11y/atspi/accessible/e999/1")).Call(accessibleIface+".GetRole", 0).Err); got != errUnknownObject {
		t.Fatalf("missing node err = %s, want UnknownObject", got)
	}

	// Publish the window and verify Cache.GetItems returns parent-before-child order.
	waitUntil(t, "w active", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active && w.Publishes()
	})
	w.Update()

	var items []cacheItem
	waitUntil(t, "GetItems has 3 entries", func() bool {
		if err := cacheObj.Call(cacheIface+".GetItems", 0).Store(&items); err != nil {
			return false
		}
		return len(items) == 3
	})
	if items[0].Role != uint32(RoleApplication) || items[0].ChildCount != 1 {
		t.Fatalf("items[0] = %+v", items[0])
	}
	if items[1].Role != uint32(RoleFrame) || items[1].Name != "CacheWin" || items[1].Parent.Path != appRootPath || items[1].Index != 0 || items[1].ChildCount != 1 {
		t.Fatalf("items[1] = %+v", items[1])
	}
	if items[2].Role != uint32(RoleButton) || items[2].Name != "Go" || items[2].Parent.Path != items[1].Node.Path || items[2].Index != 0 || !slices.Contains(items[2].Interfaces, actionIface) {
		t.Fatalf("items[2] = %+v", items[2])
	}

	// Update existing node name: must emit PropertyChange, NEVER Cache.AddAccessible.
	waitUntil(t, "initial AddAccessible drained", func() bool {
		for {
			select {
			case s := <-sigCh:
				if s.Name == eventWindowIface+".Activate" {
					return true
				}
			default:
				return false
			}
		}
	})
	drainAll := func() []*dbus.Signal {
		var got []*dbus.Signal
		for {
			select {
			case s := <-sigCh:
				got = append(got, s)
			default:
				return got
			}
		}
	}
	drainAll()

	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "CacheWin", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "Renamed", X: 5, Y: 5, W: 40, H: 20, Checked: -1, Actions: []string{"press", "focus"}},
		},
	})
	w.Update()

	var sawRename bool
	waitUntil(t, "PropertyChange accessible-name", func() bool {
		for _, s := range drainAll() {
			if s.Name == cacheIface+".AddAccessible" {
				t.Fatalf("existing node rename erroneously emitted Cache.AddAccessible: %+v", s)
			}
			if s.Name == eventObjectIface+".PropertyChange" && len(s.Body) >= 4 && s.Body[0] == "accessible-name" {
				if v, ok := s.Body[3].(dbus.Variant); ok && v.Value() == "Renamed" {
					sawRename = true
				}
			}
		}
		return sawRename
	})
}

func TestEventDiffOrderingAndNoMisusedAdd(t *testing.T) {
	const busName = ":1.42"
	newWS := func(epoch uint64, active bool, root *pubNode, nodes ...*pubNode) *winSnapshot {
		m := map[uint64]*pubNode{root.id: root}
		ids := []uint64{root.id}
		for _, n := range nodes {
			m[n.id] = n
			ids = append(ids, n.id)
		}
		slices.Sort(ids)
		return &winSnapshot{winID: 1, winEpoch: epoch, rootID: root.id, windowActive: active, nodes: m, sortedIDs: ids}
	}
	newSnap := func(ws *winSnapshot) *busSnapshot {
		return &busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{ws.winEpoch: ws}, rootEpochs: []uint64{ws.winEpoch}, sortedEpochs: []uint64{ws.winEpoch}}
	}

	// Build initial state: window inactive, list with item1 selected, tf1 unfocused, oldLeaf present.
	win1 := &pubNode{id: 1, children: []uint64{2, 3, 4, 5}, role: RoleFrame, name: "W", states: StateBitmask(StateVisible, StateEnabled)}
	list1 := &pubNode{id: 2, parentID: 1, indexInParent: 0, children: []uint64{10, 11}, role: RoleListBox, ifaces: ifaceAccessible | ifaceComponent | ifaceSelection, activeDescendantID: 10, selection: &pubSelection{selectedChildIndices: []int32{0}}}
	i10a := &pubNode{id: 10, parentID: 2, indexInParent: 0, role: RoleListItem, name: "A"}
	i11a := &pubNode{id: 11, parentID: 2, indexInParent: 1, role: RoleListItem, name: "B"}
	tf1a := &pubNode{
		id: 3, parentID: 1, indexInParent: 1, role: RoleEntry, name: "T1", description: "d1",
		ifaces: ifaceAccessible | ifaceComponent | ifaceText,
		states: StateBitmask(StateVisible, StateEnabled, StateFocused),
		text:   &pubText{text: "hello", runeCount: 5, hasSelection: true, anchorRune: 0, caretRune: 5},
	}
	tf2a := &pubNode{
		id: 4, parentID: 1, indexInParent: 2, role: RoleEntry, name: "T2",
		ifaces: ifaceAccessible | ifaceComponent | ifaceText,
		states: StateBitmask(StateVisible, StateEnabled),
		text:   &pubText{text: "hi 你🌱z", runeCount: 6, hasSelection: false},
	}
	oldLeaf := &pubNode{id: 5, parentID: 1, indexInParent: 3, role: RoleLabel, name: "Bye"}
	prev := newSnap(newWS(7, false, win1, list1, i10a, i11a, tf1a, tf2a, oldLeaf))

	// Transition: window activates, oldLeaf removed, newLeaf added, list changes activeDescendant & selection
	// (same index 0, different child ID 11!), focus moves tf1 -> tf2 with text edit + caret + selection.
	win2 := &pubNode{id: 1, children: []uint64{2, 3, 4, 6}, role: RoleFrame, name: "W", states: StateBitmask(StateVisible, StateEnabled, StateActive)}
	list2 := &pubNode{id: 2, parentID: 1, indexInParent: 0, children: []uint64{11, 10}, role: RoleListBox, ifaces: ifaceAccessible | ifaceComponent | ifaceSelection, activeDescendantID: 11, selection: &pubSelection{selectedChildIndices: []int32{0}}}
	i10b := &pubNode{id: 10, parentID: 2, indexInParent: 1, role: RoleListItem, name: "A"}
	i11b := &pubNode{id: 11, parentID: 2, indexInParent: 0, role: RoleListItem, name: "B"}
	tf1b := &pubNode{
		id: 3, parentID: 1, indexInParent: 1, role: RoleEntry, name: "T1-new", description: "d2",
		ifaces: ifaceAccessible | ifaceComponent | ifaceText,
		states: StateBitmask(StateVisible, StateEnabled),
		text:   &pubText{text: "hello", runeCount: 5, hasSelection: false},
	}
	tf2b := &pubNode{
		id: 4, parentID: 1, indexInParent: 2, role: RoleEntry, name: "T2",
		ifaces: ifaceAccessible | ifaceComponent | ifaceText,
		states: StateBitmask(StateVisible, StateEnabled, StateFocused),
		text:   &pubText{text: "hi 你z!", runeCount: 6, hasSelection: true, anchorRune: 3, caretRune: 6},
	}
	newLeaf := &pubNode{id: 6, parentID: 1, indexInParent: 3, role: RoleLabel, name: "New", states: StateBitmask(StateVisible, StateFocused)}
	cur := newSnap(newWS(7, true, win2, list2, i11b, i10b, tf1b, tf2b, newLeaf))

	sigs := diffBusSnapshots(busName, prev, cur)
	var addIDs, removeIDs []dbus.ObjectPath
	indexOf := func(pred func(busSignal) bool) int {
		for i, s := range sigs {
			if pred(s) {
				return i
			}
		}
		return -1
	}
	for _, s := range sigs {
		switch s.kind {
		case sigCacheAdd:
			addIDs = append(addIDs, s.cacheItem.Node.Path)
		case sigCacheRemove:
			removeIDs = append(removeIDs, s.cacheRef.Path)
		}
	}
	wantAdd := []dbus.ObjectPath{formatNodePath(7, 6)}
	wantRem := []dbus.ObjectPath{formatNodePath(7, 5)}
	if !reflect.DeepEqual(addIDs, wantAdd) || !reflect.DeepEqual(removeIDs, wantRem) {
		t.Fatalf("add=%v rem=%v, want add=%v rem=%v", addIDs, removeIDs, wantAdd, wantRem)
	}

	idxRem := indexOf(func(s busSignal) bool { return s.kind == sigCacheRemove })
	idxAdd := indexOf(func(s busSignal) bool { return s.kind == sigCacheAdd })
	idxAct := indexOf(func(s busSignal) bool { return s.iface == eventWindowIface && s.member == "Activate" })
	idxProp := indexOf(func(s busSignal) bool { return s.member == "PropertyChange" && s.detail == "accessible-name" })
	idxBlur := indexOf(func(s busSignal) bool {
		return s.member == "StateChanged" && s.detail == "focused" && s.detail1 == 0 && s.path == formatNodePath(7, 3)
	})
	idxFocus := indexOf(func(s busSignal) bool {
		return s.member == "StateChanged" && s.detail == "focused" && s.detail1 == 1 && s.path == formatNodePath(7, 4)
	})
	idxAD := indexOf(func(s busSignal) bool { return s.member == "ActiveDescendantChanged" })
	idxSel := indexOf(func(s busSignal) bool { return s.member == "SelectionChanged" })
	idxTextDel := indexOf(func(s busSignal) bool { return s.member == "TextChanged" && s.detail == "delete" })
	idxTextIns := indexOf(func(s busSignal) bool { return s.member == "TextChanged" && s.detail == "insert" })
	idxCaret := indexOf(func(s busSignal) bool { return s.member == "TextCaretMoved" && s.path == formatNodePath(7, 4) })
	idxTextSel := indexOf(func(s busSignal) bool { return s.member == "TextSelectionChanged" && s.path == formatNodePath(7, 4) })

	order := []struct {
		name string
		idx  int
	}{
		{"remove", idxRem}, {"add", idxAdd}, {"activate", idxAct},
		{"prop", idxProp}, {"blur", idxBlur}, {"focus", idxFocus},
		{"activeDescendant", idxAD}, {"selection", idxSel},
		{"textDel", idxTextDel}, {"textIns", idxTextIns},
		{"caret", idxCaret}, {"textSel", idxTextSel},
	}
	for i, item := range order {
		if item.idx < 0 {
			t.Fatalf("missing signal %s in diff: %+v", item.name, sigs)
		}
		if i > 0 && item.idx <= order[i-1].idx {
			t.Fatalf("event order violated: %s (%d) did not follow %s (%d)", item.name, item.idx, order[i-1].name, order[i-1].idx)
		}
	}
	if sigs[idxTextDel].detail1 != 4 || sigs[idxTextDel].detail2 != 2 || sigs[idxTextDel].anyData.Value() != "🌱z" {
		t.Fatalf("TextChanged delete = %+v, want (4, 2, '🌱z')", sigs[idxTextDel])
	}
	if sigs[idxTextIns].detail1 != 4 || sigs[idxTextIns].detail2 != 2 || sigs[idxTextIns].anyData.Value() != "z!" {
		t.Fatalf("TextChanged insert = %+v, want (4, 2, 'z!')", sigs[idxTextIns])
	}
	// Verify shared UTF-8 suffix pruning removes only the single emoji rune.
	pRunes, delRunes, delStr, insRunes, insStr := diffUTF8ByRune("hi 你🌱z", "hi 你z")
	if pRunes != 4 || delRunes != 1 || delStr != "🌱" || insRunes != 0 || insStr != "" {
		t.Fatalf("diffUTF8ByRune suffix prune = (%d, %d, %q, %d, %q)", pRunes, delRunes, delStr, insRunes, insStr)
	}
}

func TestEventDiffReparentSiblingShiftAndPasswordMask(t *testing.T) {
	const busName = ":1.99"
	// Case 1: Delete middle sibling B from [A, B, C] -> [A, C]; C must NOT emit ChildrenChanged noises.
	p1 := &pubNode{id: 1, children: []uint64{2, 3, 4}, role: RoleFrame}
	a1 := &pubNode{id: 2, parentID: 1, indexInParent: 0, role: RoleLabel}
	b1 := &pubNode{id: 3, parentID: 1, indexInParent: 1, role: RoleLabel}
	c1 := &pubNode{id: 4, parentID: 1, indexInParent: 2, role: RoleLabel}
	p2 := &pubNode{id: 1, children: []uint64{2, 4}, role: RoleFrame}
	c2 := &pubNode{id: 4, parentID: 1, indexInParent: 1, role: RoleLabel}
	s1 := &busSnapshot{connGen: 1, rootEpochs: []uint64{1}, windows: map[uint64]*winSnapshot{1: {winEpoch: 1, rootID: 1, nodes: map[uint64]*pubNode{1: p1, 2: a1, 3: b1, 4: c1}}}}
	s2 := &busSnapshot{connGen: 1, rootEpochs: []uint64{1}, windows: map[uint64]*winSnapshot{1: {winEpoch: 1, rootID: 1, nodes: map[uint64]*pubNode{1: p2, 2: a1, 4: c2}}}}
	sigs := diffBusSnapshots(busName, s1, s2)
	for _, s := range sigs {
		if s.member == "ChildrenChanged" {
			ref, _ := s.anyData.Value().(objectRef)
			if ref.Path == formatNodePath(1, 4) {
				t.Fatalf("left-shifted sibling C emitted spurious ChildrenChanged: %+v", s)
			}
		}
	}

	// Case 2: Reparent node M from P1 to P2 while deleting M's child X and adding Y.
	// Also test parent deletion while promoting grandchild G.
	r1 := &pubNode{id: 1, children: []uint64{2, 3, 4}, role: RoleFrame}
	oldP1 := &pubNode{id: 2, parentID: 1, children: []uint64{10}, role: RolePanel}
	oldP2 := &pubNode{id: 3, parentID: 1, children: nil, role: RolePanel}
	deadParent := &pubNode{id: 4, parentID: 1, children: []uint64{20}, role: RolePanel}
	m1 := &pubNode{id: 10, parentID: 2, children: []uint64{11}, role: RolePanel}
	x1 := &pubNode{id: 11, parentID: 10, role: RoleLabel}
	g1 := &pubNode{id: 20, parentID: 4, role: RoleLabel}

	r2 := &pubNode{id: 1, children: []uint64{2, 3, 20}, role: RoleFrame}
	newP1 := &pubNode{id: 2, parentID: 1, children: nil, role: RolePanel}
	newP2 := &pubNode{id: 3, parentID: 1, children: []uint64{10}, role: RolePanel}
	m2 := &pubNode{id: 10, parentID: 3, children: []uint64{12}, role: RolePanel}
	y2 := &pubNode{id: 12, parentID: 10, role: RoleLabel}
	g2 := &pubNode{id: 20, parentID: 1, role: RoleLabel}

	rs1 := &busSnapshot{connGen: 1, rootEpochs: []uint64{2}, windows: map[uint64]*winSnapshot{2: {winEpoch: 2, rootID: 1, nodes: map[uint64]*pubNode{1: r1, 2: oldP1, 3: oldP2, 4: deadParent, 10: m1, 11: x1, 20: g1}}}}
	rs2 := &busSnapshot{connGen: 1, rootEpochs: []uint64{2}, windows: map[uint64]*winSnapshot{2: {winEpoch: 2, rootID: 1, nodes: map[uint64]*pubNode{1: r2, 2: newP1, 3: newP2, 10: m2, 12: y2, 20: g2}}}}
	rsigs := diffBusSnapshots(busName, rs1, rs2)
	var sawRemX, sawRemDeadP, sawAddY, sawParentM, sawParentG bool
	for _, s := range rsigs {
		switch s.kind {
		case sigCacheRemove:
			if s.cacheRef.Path == formatNodePath(2, 11) {
				sawRemX = true
			}
			if s.cacheRef.Path == formatNodePath(2, 4) {
				sawRemDeadP = true
			}
			if s.cacheRef.Path == formatNodePath(2, 20) || s.cacheRef.Path == formatNodePath(2, 10) {
				t.Fatalf("surviving reparented node erroneously removed: %+v", s)
			}
		case sigCacheAdd:
			if s.cacheItem.Node.Path == formatNodePath(2, 12) {
				sawAddY = true
			} else {
				t.Fatalf("unexpected AddAccessible on reparent: %+v", s)
			}
		case sigEvent:
			if s.member == "PropertyChange" && s.detail == "accessible-parent" {
				if s.path == formatNodePath(2, 10) {
					sawParentM = true
				}
				if s.path == formatNodePath(2, 20) {
					sawParentG = true
				}
			}
		}
	}
	if !sawRemX || !sawRemDeadP || !sawAddY || !sawParentM || !sawParentG {
		t.Fatalf("reparent missing signals: remX=%v remDeadP=%v addY=%v parentM=%v parentG=%v", sawRemX, sawRemDeadP, sawAddY, sawParentM, sawParentG)
	}

	// Case 2b: Reparent existing node C into a newly created parent N (R -> P -> C
	// becomes R -> N -> C, mixed [D(new), C(existing)] under N, and surviving P
	// moving C into new sibling N). N must emit ChildrenChanged:add for existing C
	// at its exact index without emitting Cache.AddAccessible(C), while new child D
	// stays Cache.AddAccessible-only. Surviving P emits ChildrenChanged:remove(C);
	// deleted P relies on R's ChildrenChanged:remove(P) + Cache.RemoveAccessible(P).
	reparentIntoNewCases := []struct {
		name         string
		nChildren    []uint64
		withNewChild bool
		keepParentP  bool
		wantCIndex   int32
	}{
		{name: "reattachedOnly", nChildren: []uint64{30}, wantCIndex: 0},
		{name: "mixedNewAndReattached", nChildren: []uint64{40, 30}, withNewChild: true, wantCIndex: 1},
		{name: "survivingParent", nChildren: []uint64{30}, keepParentP: true, wantCIndex: 0},
	}
	for _, tc := range reparentIntoNewCases {
		prevNodes := map[uint64]*pubNode{
			1:  {id: 1, children: []uint64{2}, role: RoleFrame},
			2:  {id: 2, parentID: 1, children: []uint64{30}, role: RolePanel},
			30: {id: 30, parentID: 2, role: RoleLabel},
		}
		rootChildren := []uint64{3}
		if tc.keepParentP {
			rootChildren = []uint64{2, 3}
		}
		curNodes := map[uint64]*pubNode{
			1:  {id: 1, children: rootChildren, role: RoleFrame},
			3:  {id: 3, parentID: 1, children: tc.nChildren, role: RolePanel},
			30: {id: 30, parentID: 3, role: RoleLabel},
		}
		if tc.keepParentP {
			curNodes[2] = &pubNode{id: 2, parentID: 1, children: nil, role: RolePanel}
		}
		if tc.withNewChild {
			curNodes[40] = &pubNode{id: 40, parentID: 3, role: RoleLabel}
		}
		ps := &busSnapshot{connGen: 1, rootEpochs: []uint64{6}, windows: map[uint64]*winSnapshot{6: {winEpoch: 6, rootID: 1, nodes: prevNodes}}}
		cs := &busSnapshot{connGen: 1, rootEpochs: []uint64{6}, windows: map[uint64]*winSnapshot{6: {winEpoch: 6, rootID: 1, nodes: curNodes}}}
		rPath, pPath, nPath, cPath, dPath := formatNodePath(6, 1), formatNodePath(6, 2), formatNodePath(6, 3), formatNodePath(6, 30), formatNodePath(6, 40)
		var sawRemCFromP, sawRemPFromR, sawCacheRemP, sawCacheAddN, sawCacheAddD, sawAddNOnR, sawAddCOnN, sawParentCToN bool
		sigs := diffBusSnapshots(busName, ps, cs)
		for _, s := range sigs {
			switch s.kind {
			case sigCacheRemove:
				if s.cacheRef.Path == pPath {
					if tc.keepParentP {
						t.Fatalf("%s erroneously removed surviving parent P: %+v", tc.name, s)
					}
					sawCacheRemP = true
				}
				if s.cacheRef.Path == cPath {
					t.Fatalf("%s erroneously removed reparented node C: %+v", tc.name, s)
				}
			case sigCacheAdd:
				switch s.cacheItem.Node.Path {
				case nPath:
					sawCacheAddN = true
				case dPath:
					if !tc.withNewChild {
						t.Fatalf("%s unexpected AddAccessible(D): %+v", tc.name, s)
					}
					sawCacheAddD = true
				case cPath:
					t.Fatalf("%s erroneously emitted AddAccessible(C): %+v", tc.name, s)
				}
			case sigEvent:
				ref, _ := s.anyData.Value().(objectRef)
				switch {
				case s.member == "ChildrenChanged" && s.detail == "remove" && s.path == pPath && ref.Path == cPath:
					sawRemCFromP = true
				case s.member == "ChildrenChanged" && s.detail == "remove" && s.path == rPath && ref.Path == pPath:
					sawRemPFromR = true
				case s.member == "ChildrenChanged" && s.detail == "add" && s.path == rPath && ref.Path == nPath:
					sawAddNOnR = true
				case s.member == "ChildrenChanged" && s.detail == "add" && s.path == nPath && ref.Path == cPath:
					if s.detail1 != tc.wantCIndex {
						t.Fatalf("%s N ChildrenChanged:add(C) detail1 = %d, want %d", tc.name, s.detail1, tc.wantCIndex)
					}
					sawAddCOnN = true
				case s.member == "ChildrenChanged" && s.detail == "add" && s.path == nPath && ref.Path == dPath:
					t.Fatalf("%s unexpected ChildrenChanged:add for brand-new child D under new parent N: %+v", tc.name, s)
				case s.member == "PropertyChange" && s.detail == "accessible-parent" && s.path == cPath && ref.Path == nPath:
					sawParentCToN = true
				}
			}
		}
		if tc.keepParentP {
			if !sawRemCFromP || sawRemPFromR || sawCacheRemP || !sawCacheAddN || !sawAddNOnR || !sawAddCOnN || !sawParentCToN {
				t.Fatalf("%s missing/unexpected signals: remC=%v remP=%v cacheRemP=%v cacheAddN=%v addN=%v addC=%v parentC=%v sigs=%+v",
					tc.name, sawRemCFromP, sawRemPFromR, sawCacheRemP, sawCacheAddN, sawAddNOnR, sawAddCOnN, sawParentCToN, sigs)
			}
			continue
		}
		if !sawRemPFromR || !sawCacheRemP || !sawCacheAddN || !sawAddNOnR || !sawAddCOnN || !sawParentCToN || (tc.withNewChild && !sawCacheAddD) {
			t.Fatalf("%s missing signals: remP=%v cacheRemP=%v cacheAddN=%v cacheAddD=%v addN=%v addC=%v parentC=%v sigs=%+v",
				tc.name, sawRemPFromR, sawCacheRemP, sawCacheAddN, sawCacheAddD, sawAddNOnR, sawAddCOnN, sawParentCToN, sigs)
		}
	}

	// Case 3: Password TextChanged never leaks plaintext or delete count (always single bullet, detail2=1),
	// detects same-length docHash replacement, and derives detail1 edit offset from selection metadata.
	pwPath := formatNodePath(3, 9)
	h1 := keyedDocHash("ab")
	h2 := keyedDocHash("cd")
	var pwSigs []busSignal
	// Append without selection metadata -> falls back to old tail offset (2).
	emitTextChangedForNode(&pwSigs, pwPath, &pubText{secure: true, runeCount: 2}, &pubText{secure: true, runeCount: 5})
	// Delete without selection metadata -> falls back to new tail offset (1).
	emitTextChangedForNode(&pwSigs, pwPath, &pubText{secure: true, runeCount: 5}, &pubText{secure: true, runeCount: 1})
	// Plaintext to secure -> masked delete (detail2=1, bullet).
	emitTextChangedForNode(&pwSigs, pwPath, &pubText{secure: false, text: "hunter2", runeCount: 7}, &pubText{secure: true, runeCount: 3})
	// Identical length and identical docHash -> suppressed.
	emitTextChangedForNode(&pwSigs, pwPath, &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h1}, &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h1})
	// Same-length replacement (different docHash) with selection [0, 2] -> masked delete+insert at 0.
	emitTextChangedForNode(&pwSigs, pwPath,
		&pubText{secure: true, runeCount: 2, hasDocHash: true, docHash: h1, hasSelection: true, anchorRune: 0, caretRune: 2},
		&pubText{secure: true, runeCount: 2, hasDocHash: true, docHash: h2, hasSelection: true, anchorRune: 2, caretRune: 2})
	// Middle insert at offset 1 ("ab" -> "aXb").
	emitTextChangedForNode(&pwSigs, pwPath,
		&pubText{secure: true, runeCount: 2, hasSelection: true, anchorRune: 1, caretRune: 1},
		&pubText{secure: true, runeCount: 3, hasSelection: true, anchorRune: 2, caretRune: 2})
	// Middle insert inferred only from newT caret when oldT lacks selection metadata.
	emitTextChangedForNode(&pwSigs, pwPath,
		&pubText{secure: true, runeCount: 2},
		&pubText{secure: true, runeCount: 3, hasSelection: true, anchorRune: 2, caretRune: 2})
	// Middle delete at offset 1 ("aXb" -> "ab").
	emitTextChangedForNode(&pwSigs, pwPath,
		&pubText{secure: true, runeCount: 3, hasSelection: true, anchorRune: 2, caretRune: 2},
		&pubText{secure: true, runeCount: 2, hasSelection: true, anchorRune: 1, caretRune: 1})
	// Middle delete inferred from oldT when newT lacks selection metadata.
	emitTextChangedForNode(&pwSigs, pwPath,
		&pubText{secure: true, runeCount: 3, hasSelection: true, anchorRune: 1, caretRune: 1},
		&pubText{secure: true, runeCount: 2})
	if len(pwSigs) != 9 {
		t.Fatalf("password signals = %d, want 9: %+v", len(pwSigs), pwSigs)
	}
	for _, s := range pwSigs {
		if s.detail2 != 1 || s.anyData.Value() != passwordBullet {
			t.Fatalf("password leak detected: %+v", s)
		}
	}
	wantPW := []struct {
		detail  string
		detail1 int32
	}{
		{"insert", 2},
		{"delete", 1},
		{"delete", 3},
		{"delete", 0},
		{"insert", 0},
		{"insert", 1},
		{"insert", 1},
		{"delete", 1},
		{"delete", 1},
	}
	for i, w := range wantPW {
		if pwSigs[i].detail != w.detail || pwSigs[i].detail1 != w.detail1 {
			t.Fatalf("pwSigs[%d] = (%q, %d), want (%q, %d)", i, pwSigs[i].detail, pwSigs[i].detail1, w.detail, w.detail1)
		}
	}

	// Equal-length plaintext to secure (3 -> 3): MUST emit masked delete+insert (zero plaintext leak).
	var eqSecureSigs []busSignal
	emitTextChangedForNode(&eqSecureSigs, pwPath, &pubText{secure: false, text: "abc", runeCount: 3}, &pubText{secure: true, runeCount: 3})
	if len(eqSecureSigs) != 2 || eqSecureSigs[0].detail != "delete" || eqSecureSigs[1].detail != "insert" {
		t.Fatalf("equal-length plaintext->secure signals = %+v, want masked delete+insert", eqSecureSigs)
	}
	for _, s := range eqSecureSigs {
		if s.detail2 != 1 || s.anyData.Value() != passwordBullet {
			t.Fatalf("equal-length plaintext->secure leaked payload: %+v", s)
		}
	}
	// Empty 0 -> 0 password transitions suppress spurious TextChanged and windowHasTextChange barriers.
	var emptyPWSigs []busSignal
	emitTextChangedForNode(&emptyPWSigs, pwPath, &pubText{secure: false, runeCount: 0}, &pubText{secure: true, runeCount: 0})
	emitTextChangedForNode(&emptyPWSigs, pwPath, &pubText{secure: true, runeCount: 0}, &pubText{secure: false, runeCount: 0})
	emitTextChangedForNode(&emptyPWSigs, pwPath, &pubText{secure: true, runeCount: 0}, &pubText{secure: true, runeCount: 0})
	if len(emptyPWSigs) != 0 {
		t.Fatalf("0->0 empty password transitions emitted spurious signals: %+v", emptyPWSigs)
	}
	if textContentDiffers(&pubText{secure: false, runeCount: 0}, &pubText{secure: true, runeCount: 0}) {
		t.Fatal("textContentDiffers reported change for 0->0 empty password transition")
	}
	// Same-length password docHash replacement clamps offset to runeCount-1 when caret is at end or no selection exists.
	h3a := keyedDocHash("abc")
	h3b := keyedDocHash("xyz")
	replaceCases := []struct {
		name string
		oldT *pubText
		newT *pubText
	}{
		{
			name: "noSelection",
			oldT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3a},
			newT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3b},
		},
		{
			name: "oldCaretAtEnd",
			oldT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3a, hasSelection: true, anchorRune: 3, caretRune: 3},
			newT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3b},
		},
		{
			name: "newCaretAtEnd",
			oldT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3a},
			newT: &pubText{secure: true, runeCount: 3, hasDocHash: true, docHash: h3b, hasSelection: true, anchorRune: 3, caretRune: 3},
		},
	}
	for _, tc := range replaceCases {
		var sigs []busSignal
		emitTextChangedForNode(&sigs, pwPath, tc.oldT, tc.newT)
		if len(sigs) != 2 || sigs[0].detail != "delete" || sigs[1].detail != "insert" {
			t.Fatalf("replace %s signals = %+v, want delete+insert", tc.name, sigs)
		}
		for _, s := range sigs {
			if s.detail1 != 2 || s.detail2 != 1 || s.anyData.Value() != passwordBullet {
				t.Fatalf("replace %s signal = %+v, want detail1=2 detail2=1 bullet", tc.name, s)
			}
		}
	}
	// Verify windowHasTextChange catches a surviving node losing ifaceText.
	losePrev := &winSnapshot{winEpoch: 9, rootID: 1, sortedIDs: []uint64{1, 2}, nodes: map[uint64]*pubNode{
		1: {id: 1, role: RoleFrame},
		2: {id: 2, parentID: 1, role: RoleEntry, ifaces: ifaceAccessible | ifaceText, text: &pubText{text: "bye", runeCount: 3}},
	}}
	loseCur := &winSnapshot{winEpoch: 9, rootID: 1, sortedIDs: []uint64{1, 2}, nodes: map[uint64]*pubNode{
		1: {id: 1, role: RoleFrame},
		2: {id: 2, parentID: 1, role: RoleLabel, ifaces: ifaceAccessible},
	}}
	if !windowHasTextChange(losePrev, loseCur) {
		t.Fatal("windowHasTextChange missed surviving node losing ifaceText")
	}

	// Case 3b: Multi-window removal emits ChildrenChanged:remove in descending index order [2, 1, 0] / [1, 0].
	mwPrev := &busSnapshot{
		connGen:    1,
		rootEpochs: []uint64{10, 20, 30},
		windows: map[uint64]*winSnapshot{
			10: {winEpoch: 10, rootID: 1, nodes: map[uint64]*pubNode{1: {id: 1, role: RoleFrame}}},
			20: {winEpoch: 20, rootID: 2, nodes: map[uint64]*pubNode{2: {id: 2, role: RoleFrame}}},
			30: {winEpoch: 30, rootID: 3, nodes: map[uint64]*pubNode{3: {id: 3, role: RoleFrame}}},
		},
	}
	mwCur3 := diffBusSnapshots(busName, mwPrev, &busSnapshot{connGen: 1})
	var remIdx3 []int32
	for _, s := range mwCur3 {
		if s.path == appRootPath && s.member == "ChildrenChanged" && s.detail == "remove" {
			remIdx3 = append(remIdx3, s.detail1)
		}
	}
	if !reflect.DeepEqual(remIdx3, []int32{2, 1, 0}) {
		t.Fatalf("3-window removal indices = %v, want [2 1 0]", remIdx3)
	}
	mwTwoPrev := &busSnapshot{
		connGen:    1,
		rootEpochs: []uint64{10, 20},
		windows: map[uint64]*winSnapshot{
			10: {winEpoch: 10, rootID: 1, nodes: map[uint64]*pubNode{1: {id: 1, role: RoleFrame}}},
			20: {winEpoch: 20, rootID: 2, nodes: map[uint64]*pubNode{2: {id: 2, role: RoleFrame}}},
		},
	}
	var remIdx2 []int32
	for _, s := range diffBusSnapshots(busName, mwTwoPrev, &busSnapshot{connGen: 1}) {
		if s.path == appRootPath && s.member == "ChildrenChanged" && s.detail == "remove" {
			remIdx2 = append(remIdx2, s.detail1)
		}
	}
	if !reflect.DeepEqual(remIdx2, []int32{1, 0}) {
		t.Fatalf("2-window removal indices = %v, want [1 0]", remIdx2)
	}

	// Case 3c: Wrapped table pubTable.selectedRows changes (including same row index with different nodeID).
	tbPrev := &pubNode{
		id: 1, role: RoleTable,
		table: &pubTable{selectedRows: []int32{0}, rowsByIdx: map[int32]pubTableRow{0: {nodeID: 100}}},
	}
	tbSameIdxNewRow := &pubNode{
		id: 1, role: RoleTable,
		table: &pubTable{selectedRows: []int32{0}, rowsByIdx: map[int32]pubTableRow{0: {nodeID: 200}}},
	}
	tbDiffLen := &pubNode{
		id: 1, role: RoleTable,
		table: &pubTable{selectedRows: []int32{0, 1}, rowsByIdx: map[int32]pubTableRow{0: {nodeID: 100}, 1: {nodeID: 101}}},
	}
	if !selectionChanged(tbPrev, tbSameIdxNewRow) || !selectionChanged(tbPrev, tbDiffLen) || selectionChanged(tbPrev, tbPrev) {
		t.Fatalf("tableSelectionChanged mismatch")
	}

	// Case 4: Refresh-only leaf clone (ancestor pointer unchanged) still emits TextChanged.
	origRoot := &pubNode{id: 1, children: []uint64{2}, role: RoleFrame}
	origLeaf := &pubNode{id: 2, parentID: 1, role: RoleEntry, text: &pubText{text: "old", runeCount: 3}}
	clonedLeaf := &pubNode{id: 2, parentID: 1, role: RoleEntry, text: &pubText{text: "new", runeCount: 3}}
	ls1 := &busSnapshot{connGen: 1, rootEpochs: []uint64{4}, windows: map[uint64]*winSnapshot{4: {winEpoch: 4, rootID: 1, nodes: map[uint64]*pubNode{1: origRoot, 2: origLeaf}}}}
	ls2 := &busSnapshot{connGen: 1, rootEpochs: []uint64{4}, windows: map[uint64]*winSnapshot{4: {winEpoch: 4, rootID: 1, nodes: map[uint64]*pubNode{1: origRoot, 2: clonedLeaf}}}}
	lsigs := diffBusSnapshots(busName, ls1, ls2)
	sawLeafDel, sawLeafIns := false, false
	for _, s := range lsigs {
		if s.member == "TextChanged" && s.detail == "delete" && s.anyData.Value() == "old" {
			sawLeafDel = true
		}
		if s.member == "TextChanged" && s.detail == "insert" && s.anyData.Value() == "new" {
			sawLeafIns = true
		}
	}
	if !sawLeafDel || !sawLeafIns {
		t.Fatalf("leaf-only clone missed TextChanged: %+v", lsigs)
	}

	// Case 5: Window deactivate + removal, role/desc/value PropertyChange, ActiveDescendant cleared, and added selection.
	vr1 := &pubNode{id: 1, children: []uint64{2, 3}, role: RoleFrame, name: "V"}
	vn1 := &pubNode{id: 2, parentID: 1, role: RoleSlider, description: "d1", ifaces: ifaceAccessible | ifaceComponent | ifaceValue, value: pubValue{current: 1}, activeDescendantID: 3}
	vc1 := &pubNode{id: 3, parentID: 1, role: RoleEntry, text: &pubText{text: "a", runeCount: 1, hasSelection: true, anchorRune: 0, caretRune: 0}}
	vr2 := &pubNode{id: 1, children: []uint64{2, 3, 4}, role: RoleFrame, name: "V"}
	vn2 := &pubNode{id: 2, parentID: 1, role: RoleSpinButton, description: "d2", ifaces: ifaceAccessible | ifaceComponent | ifaceValue, value: pubValue{current: 2}, activeDescendantID: 0}
	vc2 := &pubNode{id: 3, parentID: 1, role: RoleEntry, text: &pubText{text: "a", runeCount: 1, hasSelection: true, anchorRune: 0, caretRune: 1}}
	vnNew := &pubNode{id: 4, parentID: 1, role: RoleEntry, activeDescendantID: 3, text: &pubText{text: "xy", runeCount: 2, hasSelection: true, anchorRune: 0, caretRune: 2}}
	vs1 := &busSnapshot{connGen: 1, rootEpochs: []uint64{5}, windows: map[uint64]*winSnapshot{5: {winEpoch: 5, rootID: 1, windowActive: true, nodes: map[uint64]*pubNode{1: vr1, 2: vn1, 3: vc1}}}}
	vs2 := &busSnapshot{connGen: 1, rootEpochs: []uint64{5}, windows: map[uint64]*winSnapshot{5: {winEpoch: 5, rootID: 1, windowActive: false, nodes: map[uint64]*pubNode{1: vr2, 2: vn2, 3: vc2, 4: vnNew}}}}
	vsigs := diffBusSnapshots(busName, vs1, vs2)
	var sawDeact, sawRole, sawDesc, sawVal, sawADClear, sawCaretMove, sawSelNew bool
	for _, s := range vsigs {
		switch {
		case s.iface == eventWindowIface && s.member == "Deactivate":
			sawDeact = true
		case s.member == "PropertyChange" && s.detail == "accessible-role":
			sawRole = true
		case s.member == "PropertyChange" && s.detail == "accessible-description":
			sawDesc = true
		case s.member == "PropertyChange" && s.detail == "accessible-value":
			sawVal = true
		case s.member == "ActiveDescendantChanged" && s.path == formatNodePath(5, 2) && s.anyData.Value() == nullRef:
			sawADClear = true
		case s.member == "TextCaretMoved" && s.path == formatNodePath(5, 3) && s.detail1 == 1:
			sawCaretMove = true
		case s.member == "TextSelectionChanged" && s.path == formatNodePath(5, 4):
			sawSelNew = true
		}
	}
	if !sawDeact || !sawRole || !sawDesc || !sawVal || !sawADClear || !sawCaretMove || !sawSelNew {
		t.Fatalf("missing diff signals: deact=%v role=%v desc=%v val=%v ad=%v caret=%v sel=%v", sawDeact, sawRole, sawDesc, sawVal, sawADClear, sawCaretMove, sawSelNew)
	}
	// Closing window removes it with Deactivate + ChildrenChanged:remove + Cache.RemoveAccessible.
	closeSigs := diffBusSnapshots(busName, vs1, &busSnapshot{connGen: 1})
	if len(closeSigs) < 5 || closeSigs[0].member != "Deactivate" || closeSigs[1].member != "ChildrenChanged" || closeSigs[1].detail != "remove" {
		t.Fatalf("window removal sequence unexpected: %+v", closeSigs)
	}
}

func TestRealRegistrydCacheEventsAndAnnouncementE2E(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("python3 required: %v", err)
		}
		t.Skip("python3 unavailable")
	}

	var appBusPtr atomic.Pointer[string]
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			mc, err := DialManagedUnix(ctx, rawAddr, opts)
			if err == nil {
				if names := mc.Conn().Names(); len(names) > 0 {
					n := names[0]
					appBusPtr.Store(&n)
				}
			}
			return mc, err
		},
	})
	posted := make(chan func(), 128)
	post := func(fn func()) { posted <- fn }
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}

	w := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w.Close()
	w.SetFocused(true)
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "CacheE2E", W: 200, H: 120, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Init", X: 5, Y: 5, W: 80, H: 20, Checked: -1},
		},
	})
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "app ready on registryd", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		p := appBusPtr.Load()
		return active && p != nil && *p != ""
	})
	w.Update()

	// Verify real libatspi EventListener decodes live PropertyChange and Announcement
	// signals emitted across at-spi2-registryd (not only raw godbus signals).
	var mu sync.Mutex
	var events []string
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const script = `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi, GLib

os.environ["AT_SPI_BUS_ADDRESS"] = sys.argv[1]
Atspi.init()
desk = Atspi.get_desktop(0)
app = None
for i in range(desk.get_child_count()):
    c = desk.get_child_at_index(i)
    if c is not None and c.get_application() is not None and c.get_toolkit_name() == "ambi":
        app = c
        break
assert app is not None, "ambi app missing"
assert app.get_child_count() == 1
win = app.get_child_at_index(0)
assert win.get_name() == "CacheE2E"
lbl = win.get_child_at_index(0)
assert lbl.get_name() == "Init"

loop = GLib.MainLoop()
received = []
def on_ev(ev):
    received.append((ev.type, ev.detail1, str(ev.any_data)))
    if len(received) >= 2:
        loop.quit()

listener = Atspi.EventListener.new(on_ev)
listener.register("object:property-change:accessible-name")
listener.register("object:announcement")
GLib.timeout_add(5000, lambda: (loop.quit(), False)[1])
# Signal Go test that libatspi EventListener is registered.
print("READY", flush=True)
loop.run()
print(json.dumps({"ok": True, "events": received}), flush=True)
`
	cmd := exec.CommandContext(ctx, py, "-c", script, addr)
	cmd.Env = []string{
		"AT_SPI_BUS_ADDRESS=" + addr,
		"DBUS_SESSION_BUS_ADDRESS=" + addr,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + t.TempDir(),
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	readerDone := make(chan struct{})
	readyCh := make(chan bool, 1)
	var rest bytes.Buffer
	go func() {
		defer close(readerDone)
		buf := make([]byte, 4096)
		seenReady := false
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				rest.Write(buf[:n])
				if !seenReady && strings.Contains(rest.String(), "READY\n") {
					seenReady = true
					readyCh <- true
				}
			}
			if rerr != nil {
				if !seenReady {
					readyCh <- false
				}
				return
			}
		}
	}()
	if !<-readyCh {
		<-readerDone
		_ = cmd.Wait()
		t.Fatalf("python listener failed before READY:\nstdout:\n%s\nstderr:\n%s", rest.String(), stderr.String())
	}
	// Trigger PropertyChange:accessible-name and direct Announcement.
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "CacheE2E", W: 200, H: 120, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Updated", X: 5, Y: 5, W: 80, H: 20, Checked: -1},
		},
	})
	w.Update()
	w.Announce("Saved!", true)
	<-readerDone
	if err := cmd.Wait(); err != nil {
		t.Fatalf("python Cache E2E failed: %v\nstdout:\n%s\nstderr:\n%s", err, rest.String(), stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(rest.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("unexpected python output: %q", rest.String())
	}
	var res struct {
		OK     bool    `json:"ok"`
		Events [][]any `json:"events"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &res); err != nil || !res.OK {
		t.Fatalf("unexpected python JSON: %q err=%v", lines[len(lines)-1], err)
	}
	sawName, sawAnn := false, false
	for _, ev := range res.Events {
		if len(ev) != 3 {
			continue
		}
		typ, _ := ev[0].(string)
		d1, _ := ev[1].(float64)
		val, _ := ev[2].(string)
		if typ == "object:property-change:accessible-name" && val == "Updated" {
			sawName = true
		}
		if typ == "object:announcement" && int32(d1) == int32(LiveAssertive) && val == "Saved!" {
			sawAnn = true
		}
		mu.Lock()
		events = append(events, typ+":"+val)
		mu.Unlock()
	}
	if !sawName || !sawAnn {
		t.Fatalf("libatspi EventListener missing events (name=%v ann=%v): %v", sawName, sawAnn, res.Events)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 {
		t.Fatalf("events = %v", events)
	}
}
