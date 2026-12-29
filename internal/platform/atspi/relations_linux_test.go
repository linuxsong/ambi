//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var wsEmptyRect image.Rectangle

func testRelationIDs(n *pubNode, kind Relation) []uint64 {
	if n == nil || n.relations == nil {
		return nil
	}
	switch kind {
	case RelationLabelFor:
		return n.relations.labelFor
	case RelationLabelledBy:
		return n.relations.labelledBy
	case RelationDescriptionFor:
		return n.relations.descriptionFor
	case RelationDescribedBy:
		return n.relations.describedBy
	default:
		return nil
	}
}

func TestSnapshotRelationsForwardBackwardAndGuards(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "Main", Checked: -1,
		Children: []*platform.AXNode{
			// Forward reference to later siblings (l1, l2) and description (h1).
			{
				ID: "field", Role: "textfield",
				Label: "First Last", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				Description: "Helper", DescribedByIDs: []string{"h1"}, DescFromRelation: true,
				Checked: -1,
			},
			// Second source in tree order referencing l1 so LabelFor order is [field, field2].
			{
				ID: "field2", Role: "textfield",
				Label: "First", LabelledByIDs: []string{"l1"}, LabelFromRelation: true,
				Checked: -1,
			},
			{ID: "l1", Role: "statictext", Label: "First", Checked: -1},
			{ID: "l2", Role: "statictext", Label: "Last", Checked: -1},
			{ID: "h1", Role: "statictext", Label: "Helper", Checked: -1},
			// Explicit Label suppresses LabelledBy even when IDs match text; Desc still binds.
			{
				ID: "explicitLbl", Role: "textfield",
				Label: "First", LabelledByIDs: []string{"l1"}, LabelFromRelation: false,
				Description: "Helper", DescribedByIDs: []string{"h1"}, DescFromRelation: true,
				Checked: -1,
			},
			// Explicit Description suppresses DescribedBy; Label still binds.
			{
				ID: "explicitDesc", Role: "textfield",
				Label: "Last", LabelledByIDs: []string{"l2"}, LabelFromRelation: true,
				Description: "Helper", DescribedByIDs: []string{"h1"}, DescFromRelation: false,
				Checked: -1,
			},
			// Mismatch (wrong order) rejects entire relation while keeping authoritative Label.
			{
				ID: "wrongOrder", Role: "textfield",
				Label: "First Last", LabelledByIDs: []string{"l2", "l1"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Partial missing target mismatches text and rejects entire relation.
			{
				ID: "partialMiss", Role: "textfield",
				Label: "First Ghost", LabelledByIDs: []string{"l1", "otherWindow"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Duplicate exported IDs never bind.
			{ID: "dup", Role: "statictext", Label: "Dup", Checked: -1},
			{ID: "dup", Role: "statictext", Label: "Dup", Checked: -1},
			{
				ID: "dupHost", Role: "textfield",
				Label: "Dup", LabelledByIDs: []string{"dup"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Chained derived-name target (field) is rejected even though its name is "First Last".
			{
				ID: "chainedHost", Role: "textfield",
				Label: "First Last", LabelledByIDs: []string{"field"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Self and ancestor references rejected; descendant reference allowed.
			{
				ID: "grp", Role: "group", Label: "GroupTitle", Checked: -1,
				LabelledByIDs: []string{"grpTitle"}, LabelFromRelation: true,
				Children: []*platform.AXNode{
					{ID: "grpTitle", Role: "statictext", Label: "GroupTitle", Checked: -1},
					{
						ID: "childRefAnc", Role: "textfield",
						Label: "GroupTitle", LabelledByIDs: []string{"grp", "childRefAnc"}, LabelFromRelation: true,
						Checked: -1,
					},
				},
			},
			// Sanitized NUL and invalid UTF-8 align across target and host; NUL-only target drops out.
			{ID: "rawBad", Role: "statictext", Label: "A\x00\xff", Checked: -1},
			{ID: "rawNUL", Role: "statictext", Label: "\x00", Checked: -1},
			{
				ID: "sanHost", Role: "textfield",
				Label: "A\x00\xff Last", LabelledByIDs: []string{"rawNUL", "rawBad", "l2"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Non-self cycle of direct-named nodes mutually describing each other keeps direct edges.
			{
				ID: "cycA", Role: "textfield", Label: "Alpha",
				Description: "Beta", DescribedByIDs: []string{"cycB"}, DescFromRelation: true,
				Checked: -1,
			},
			{
				ID: "cycB", Role: "textfield", Label: "Beta",
				Description: "Alpha", DescribedByIDs: []string{"cycA"}, DescFromRelation: true,
				Checked: -1,
			},
			// Mutual LabelledBy cycle (both LabelFromRelation=true) is rejected on both ends.
			{
				ID: "lblCycA", Role: "textfield", Label: "One",
				LabelledByIDs: []string{"lblCycB"}, LabelFromRelation: true, Checked: -1,
			},
			{
				ID: "lblCycB", Role: "textfield", Label: "Two",
				LabelledByIDs: []string{"lblCycA"}, LabelFromRelation: true, Checked: -1,
			},
		},
	}

	ws, _, _ := buildWindowSnapshot(1, 10, 1, 1, root, true, 1, false, wsEmptyRect, nil, &nextID, &nextInc)
	n := func(id string) *pubNode { return findPubByID(ws, id) }

	field, field2 := n("field"), n("field2")
	l1, l2, h1 := n("l1"), n("l2"), n("h1")
	expLbl, expDesc := n("explicitLbl"), n("explicitDesc")
	grp, grpTitle := n("grp"), n("grpTitle")
	rawBad, sanHost := n("rawBad"), n("sanHost")
	cycA, cycB := n("cycA"), n("cycB")

	// Authoritative Name/Description stay intact.
	if field.name != "First Last" || field.description != "Helper" {
		t.Fatalf("field text altered: name=%q desc=%q", field.name, field.description)
	}
	if !slices.Equal(testRelationIDs(field, RelationLabelledBy), []uint64{l1.id, l2.id}) {
		t.Fatalf("field LabelledBy = %v, want [%d %d]", testRelationIDs(field, RelationLabelledBy), l1.id, l2.id)
	}
	if !slices.Equal(testRelationIDs(field, RelationDescribedBy), []uint64{h1.id}) {
		t.Fatalf("field DescribedBy = %v, want [%d]", testRelationIDs(field, RelationDescribedBy), h1.id)
	}
	// Reverse edges preserve deterministic semantic preorder.
	if !slices.Equal(testRelationIDs(l1, RelationLabelFor), []uint64{field.id, field2.id}) {
		t.Fatalf("l1 LabelFor = %v, want [%d %d]", testRelationIDs(l1, RelationLabelFor), field.id, field2.id)
	}
	if !slices.Equal(testRelationIDs(l2, RelationLabelFor), []uint64{field.id, expDesc.id, sanHost.id}) {
		t.Fatalf("l2 LabelFor = %v, want [%d %d %d]", testRelationIDs(l2, RelationLabelFor), field.id, expDesc.id, sanHost.id)
	}
	if !slices.Equal(testRelationIDs(h1, RelationDescriptionFor), []uint64{field.id, expLbl.id}) {
		t.Fatalf("h1 DescriptionFor = %v, want [%d %d]", testRelationIDs(h1, RelationDescriptionFor), field.id, expLbl.id)
	}
	if testRelationIDs(expLbl, RelationLabelledBy) != nil || testRelationIDs(expLbl, RelationDescribedBy) == nil {
		t.Fatalf("explicitLbl unexpected relations: %+v", expLbl.relations)
	}
	if testRelationIDs(expDesc, RelationDescribedBy) != nil || testRelationIDs(expDesc, RelationLabelledBy) == nil {
		t.Fatalf("explicitDesc unexpected relations: %+v", expDesc.relations)
	}
	for _, rejected := range []string{"wrongOrder", "partialMiss", "dupHost", "chainedHost", "childRefAnc", "lblCycA", "lblCycB"} {
		if rn := n(rejected); rn.relations != nil {
			t.Errorf("%s expected nil relations, got %+v", rejected, rn.relations)
		}
	}
	// Group labelled by its descendant is allowed, and grp is not usable by childRefAnc.
	if !slices.Equal(testRelationIDs(grp, RelationLabelledBy), []uint64{grpTitle.id}) ||
		!slices.Equal(testRelationIDs(grpTitle, RelationLabelFor), []uint64{grp.id}) {
		t.Fatalf("grp/grpTitle relations mismatch: grp=%+v title=%+v", grp.relations, grpTitle.relations)
	}
	// Sanitized text comparison passes with NUL-only node dropped.
	if !slices.Equal(testRelationIDs(sanHost, RelationLabelledBy), []uint64{rawBad.id, l2.id}) {
		t.Fatalf("sanHost LabelledBy = %v, want [%d %d]", testRelationIDs(sanHost, RelationLabelledBy), rawBad.id, l2.id)
	}
	if sanHost.name != "A\uFFFD Last" {
		t.Fatalf("sanHost name = %q, want %q", sanHost.name, "A\uFFFD Last")
	}
	// Mutual DescribedBy cycle keeps direct edges without closure.
	if !slices.Equal(testRelationIDs(cycA, RelationDescribedBy), []uint64{cycB.id}) ||
		!slices.Equal(testRelationIDs(cycA, RelationDescriptionFor), []uint64{cycB.id}) ||
		!slices.Equal(testRelationIDs(cycB, RelationDescribedBy), []uint64{cycA.id}) ||
		!slices.Equal(testRelationIDs(cycB, RelationDescriptionFor), []uint64{cycA.id}) {
		t.Fatalf("mutual description cycle mismatch: cycA=%+v cycB=%+v", cycA.relations, cycB.relations)
	}
}

func TestSnapshotRelationsRebuildAndNoRelationSignals(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	frame1Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "User", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	ws1, keys, _ := buildWindowSnapshot(1, 10, 1, 1, frame1Root, true, 1, false, wsEmptyRect, nil, &nextID, &nextInc)
	lbl1, inp1 := findPubByID(ws1, "lbl"), findPubByID(ws1, "inp")
	if !slices.Equal(testRelationIDs(inp1, RelationLabelledBy), []uint64{lbl1.id}) ||
		!slices.Equal(testRelationIDs(lbl1, RelationLabelFor), []uint64{inp1.id}) {
		t.Fatalf("frame1 relations missing: lbl=%+v inp=%+v", lbl1.relations, inp1.relations)
	}

	// Frame 2: target renamed without host update -> both forward and reverse edges cleared.
	frame2Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Username", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	ws2, keys, _ := buildWindowSnapshot(1, 10, 2, 1, frame2Root, true, 1, false, wsEmptyRect, keys, &nextID, &nextInc)
	if findPubByID(ws2, "lbl").relations != nil || findPubByID(ws2, "inp").relations != nil {
		t.Fatalf("frame2 rename mismatch left stale relations: lbl=%+v inp=%+v",
			findPubByID(ws2, "lbl").relations, findPubByID(ws2, "inp").relations)
	}

	// Verify diff emits accessible-name change for target and zero relation PropertyChange signals.
	snap1 := &busSnapshot{connGen: 1, rootEpochs: []uint64{10}, windows: map[uint64]*winSnapshot{10: ws1}}
	snap2 := &busSnapshot{connGen: 1, rootEpochs: []uint64{10}, windows: map[uint64]*winSnapshot{10: ws2}}
	sigs := diffBusSnapshots(":1.9", snap1, snap2)
	sawNameChange := false
	for _, s := range sigs {
		if s.member == "PropertyChange" && (s.detail == "accessible-relation" || s.detail == "relation-set") {
			t.Fatalf("unexpected relation PropertyChange signal: %+v", s)
		}
		if s.member == "PropertyChange" && s.detail == "accessible-name" && s.path == formatNodePath(10, lbl1.id) {
			sawNameChange = true
		}
	}
	if !sawNameChange {
		t.Fatalf("expected accessible-name PropertyChange for renamed label, got %+v", sigs)
	}

	// Frame 3: target deleted -> host relation empty.
	frame3Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	ws3, keys, _ := buildWindowSnapshot(1, 10, 3, 1, frame3Root, true, 1, false, wsEmptyRect, keys, &nextID, &nextInc)
	if findPubByID(ws3, "inp").relations != nil {
		t.Fatalf("frame3 deleted target left stale relations: %+v", findPubByID(ws3, "inp").relations)
	}

	// Frame 4: target ID changed -> host relation empty.
	frame4Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lblRenamedID", Role: "statictext", Label: "User", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	ws4, keys, _ := buildWindowSnapshot(1, 10, 4, 1, frame4Root, true, 1, false, wsEmptyRect, keys, &nextID, &nextInc)
	if findPubByID(ws4, "lblRenamedID").relations != nil || findPubByID(ws4, "inp").relations != nil {
		t.Fatalf("frame4 changed target ID left stale relations")
	}

	// Verify duplicate ID change in frame 5 also clears stale relations.
	frame5Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "User", Checked: -1},
			{ID: "lbl", Role: "statictext", Label: "User", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	ws5, _, _ := buildWindowSnapshot(1, 10, 5, 1, frame5Root, true, 1, false, wsEmptyRect, keys, &nextID, &nextInc)
	if findPubByID(ws5, "inp").relations != nil {
		t.Fatalf("frame5 duplicate target ID left stale relations")
	}
}

func TestSnapshotRelationsPreservedAcrossTextRefresh(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	h := newTextTestHandler()
	h.fields["inp"] = &textTestField{
		text: "abc", anchor: 0, caret: 0, markStart: -1, focused: true, axTextTarget: true, returnOK: true,
		lines: []platform.TextLine{makeSimpleLine("abc", 10, 10, 20, false)},
	}
	h.focusedID = "inp"
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 32)
	w := newWindowAdapter(mgr, h, 1, func(fn func()) { posted <- fn }, nil)
	w.SetFocused(true)
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "W", W: 200, H: 120, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "User", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "User", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Focused: true, Checked: -1, Actions: []string{"focus", "set_value"},
			},
		},
	})
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "text refresh test active", func() bool {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				active, _, _ := mgr.windowTarget(w.winID)
				return active
			}
		}
	})
	w.Update()

	snapBefore := mgr.snapshot.Load().windows[w.winEpoch]
	lblBefore := findPubByID(snapBefore, "lbl")
	inpBefore := findPubByID(snapBefore, "inp")
	if !slices.Equal(testRelationIDs(inpBefore, RelationLabelledBy), []uint64{lblBefore.id}) {
		t.Fatalf("before refresh relations = %+v", inpBefore.relations)
	}
	h.mu.Lock()
	h.fields["inp"].text = "abcd"
	h.fields["inp"].lines = []platform.TextLine{makeSimpleLine("abcd", 10, 10, 20, false)}
	h.mu.Unlock()
	w.refreshTextSnapshots()

	snapAfter := mgr.snapshot.Load().windows[w.winEpoch]
	inpAfter := findPubByID(snapAfter, "inp")
	if !slices.Equal(testRelationIDs(inpAfter, RelationLabelledBy), []uint64{lblBefore.id}) {
		t.Fatalf("after refreshTextSnapshots relations = %+v, want [%d]", inpAfter.relations, lblBefore.id)
	}
	w.Close()
	waitUntil(t, "text refresh manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}

type wantRelation struct {
	rel       Relation
	targetIDs []uint64
}

func assertRelationSetExact(t *testing.T, got []relationEntry, wantBus string, wantEpoch uint64, want []wantRelation) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("GetRelationSet len = %d, want %d: got=%+v", len(got), len(want), got)
	}
	for i, w := range want {
		if Relation(got[i].Relation) != w.rel {
			t.Fatalf("rels[%d].Relation = %d, want %d (all=%+v)", i, got[i].Relation, w.rel, got)
		}
		if len(got[i].Targets) != len(w.targetIDs) {
			t.Fatalf("rels[%d].Targets len = %d, want %d: %+v", i, len(got[i].Targets), len(w.targetIDs), got[i].Targets)
		}
		for j, tid := range w.targetIDs {
			wantRef := objectRef{Name: wantBus, Path: formatNodePath(wantEpoch, tid)}
			if got[i].Targets[j] != wantRef {
				t.Fatalf("rels[%d].Targets[%d] = %+v, want %+v", i, j, got[i].Targets[j], wantRef)
			}
		}
	}
}

func TestGetRelationSetWireAndDynamicBusName(t *testing.T) {
	// Direct helper checks for nil/empty/dangling guards (zero-target entries omitted).
	if got := buildRelationSet(":1.1", nil, nil); len(got) != 0 {
		t.Fatalf("buildRelationSet(nil) = %v, want empty", got)
	}
	dangling := &pubNode{id: 1, relations: &nodeRelations{labelledBy: []uint64{999}}}
	wsEmpty := &winSnapshot{winEpoch: 10, nodes: map[uint64]*pubNode{1: dangling}}
	if got := buildRelationSet(":1.1", wsEmpty, dangling); len(got) != 0 {
		t.Fatalf("buildRelationSet(dangling) = %v, want empty", got)
	}

	var nextID, nextInc atomic.Uint64
	// Build a snapshot containing all 4 relation kinds on one node pointing to distinct
	// targets (including same-named peers) to verify exact order and objectRef paths.
	all4Root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "L", Checked: -1},
			{ID: "lblFor", Role: "textfield", Label: "L", Checked: -1},
			{
				ID: "four", Role: "textfield",
				Label: "L", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Description: "Desc", DescribedByIDs: []string{"desc"}, DescFromRelation: true,
				Checked: -1,
			},
			{ID: "desc", Role: "statictext", Label: "Desc", Checked: -1},
			{ID: "descFor", Role: "textfield", Label: "Desc", Checked: -1},
			{ID: "plain", Role: "statictext", Label: "Plain", Checked: -1},
		},
	}
	ws4, _, _ := buildWindowSnapshot(1, 10, 1, 1, all4Root, true, 1, false, wsEmptyRect, nil, &nextID, &nextInc)
	fourNode := findPubByID(ws4, "four")
	lblNode := findPubByID(ws4, "lbl")
	lblForNode := findPubByID(ws4, "lblFor")
	descNode := findPubByID(ws4, "desc")
	descForNode := findPubByID(ws4, "descFor")
	// Add synthetic reverse links via snapshot copy to verify exact 4-kind wire order and distinct targets.
	fourWithAll := *fourNode
	fourWithAll.relations = &nodeRelations{
		labelFor:       []uint64{lblForNode.id},
		labelledBy:     []uint64{lblNode.id},
		descriptionFor: []uint64{descForNode.id},
		describedBy:    []uint64{descNode.id},
	}
	ws4.nodes[fourNode.id] = &fourWithAll

	addr := startIsolatedBus(t)
	var snapPtr atomic.Pointer[busSnapshot]
	snapPtr.Store(&busSnapshot{connGen: 1, rootEpochs: []uint64{10}, windows: map[uint64]*winSnapshot{10: ws4}})
	router := newConnRouter(1, &snapPtr, nil, time.Second, nil)
	mc, err := DialManagedUnix(t.Context(), addr, DialOptions{
		Handler:             router,
		IncomingInterceptor: router.IncomingInterceptor,
	})
	if err != nil {
		t.Fatalf("DialManagedUnix err = %v", err)
	}
	t.Cleanup(func() { _ = mc.Close() })
	busName1 := mc.Conn().Names()[0]
	router.setBusName(busName1)

	client := dialPrivateBus(t, addr)
	fourPath := formatNodePath(10, fourNode.id)
	want := []wantRelation{
		{rel: RelationLabelFor, targetIDs: []uint64{lblForNode.id}},
		{rel: RelationLabelledBy, targetIDs: []uint64{lblNode.id}},
		{rel: RelationDescriptionFor, targetIDs: []uint64{descForNode.id}},
		{rel: RelationDescribedBy, targetIDs: []uint64{descNode.id}},
	}
	var rels []relationEntry
	if err := client.Object(busName1, fourPath).Call(accessibleIface+".GetRelationSet", 0).Store(&rels); err != nil {
		t.Fatalf("GetRelationSet err = %v", err)
	}
	assertRelationSetExact(t, rels, busName1, 10, want)

	// Simulate reconnect busName change without rebuilding snapshot: reuse full exact assertion.
	router.setBusName(":1.777")
	rels = nil
	if err := client.Object(busName1, fourPath).Call(accessibleIface+".GetRelationSet", 0).Store(&rels); err != nil {
		t.Fatalf("GetRelationSet after busName change err = %v", err)
	}
	assertRelationSetExact(t, rels, ":1.777", 10, want)

	// appRoot and plain node return empty relation sets; extra args return InvalidArgs.
	for _, p := range []dbus.ObjectPath{appRootPath, formatNodePath(10, findPubByID(ws4, "plain").id)} {
		rels = nil
		if err := client.Object(busName1, p).Call(accessibleIface+".GetRelationSet", 0).Store(&rels); err != nil || len(rels) != 0 {
			t.Fatalf("GetRelationSet(%s) = (%+v, %v), want empty", p, rels, err)
		}
	}
	if err := dbusErrName(client.Object(busName1, fourPath).Call(accessibleIface+".GetRelationSet", 0, "extra").Err); err != errInvalidArgs {
		t.Fatalf("GetRelationSet(extra) err = %s, want InvalidArgs", err)
	}
}

func TestDualWindowRelationsIsolation(t *testing.T) {
	var nextID, nextInc atomic.Uint64
	winARoot := &platform.AXNode{
		ID: "win", Role: "window", Label: "WinA", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "UserA", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "UserA", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
			// References an ID that exists only in winB: must never cross window boundaries.
			{
				ID: "crossHost", Role: "textfield",
				Label: "OnlyB", LabelledByIDs: []string{"onlyInB"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	}
	winBRoot := &platform.AXNode{
		ID: "win", Role: "window", Label: "WinB", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "UserB", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "UserB", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
			{ID: "onlyInB", Role: "statictext", Label: "OnlyB", Checked: -1},
		},
	}
	wsA, _, _ := buildWindowSnapshot(1, 10, 1, 1, winARoot, true, 1, false, wsEmptyRect, nil, &nextID, &nextInc)
	wsB, _, _ := buildWindowSnapshot(2, 20, 1, 2, winBRoot, false, 1, false, wsEmptyRect, nil, &nextID, &nextInc)

	lblA, inpA, crossA := findPubByID(wsA, "lbl"), findPubByID(wsA, "inp"), findPubByID(wsA, "crossHost")
	lblB, inpB, onlyB := findPubByID(wsB, "lbl"), findPubByID(wsB, "inp"), findPubByID(wsB, "onlyInB")

	if crossA.relations != nil || onlyB.relations != nil {
		t.Fatalf("cross-window relation leaked: crossA=%+v onlyB=%+v", crossA.relations, onlyB.relations)
	}

	addr := startIsolatedBus(t)
	var snapPtr atomic.Pointer[busSnapshot]
	snapPtr.Store(&busSnapshot{
		connGen:    1,
		rootEpochs: []uint64{10, 20},
		windows:    map[uint64]*winSnapshot{10: wsA, 20: wsB},
	})
	router := newConnRouter(1, &snapPtr, nil, time.Second, nil)
	mc, err := DialManagedUnix(t.Context(), addr, DialOptions{
		Handler:             router,
		IncomingInterceptor: router.IncomingInterceptor,
	})
	if err != nil {
		t.Fatalf("DialManagedUnix err = %v", err)
	}
	t.Cleanup(func() { _ = mc.Close() })
	busName := mc.Conn().Names()[0]
	router.setBusName(busName)
	client := dialPrivateBus(t, addr)

	checkCall := func(epoch, srcID uint64, want []wantRelation) {
		t.Helper()
		var got []relationEntry
		if err := client.Object(busName, formatNodePath(epoch, srcID)).Call(accessibleIface+".GetRelationSet", 0).Store(&got); err != nil {
			t.Fatalf("GetRelationSet(e%d/%d) err = %v", epoch, srcID, err)
		}
		assertRelationSetExact(t, got, busName, epoch, want)
	}
	checkCall(10, lblA.id, []wantRelation{{rel: RelationLabelFor, targetIDs: []uint64{inpA.id}}})
	checkCall(10, inpA.id, []wantRelation{{rel: RelationLabelledBy, targetIDs: []uint64{lblA.id}}})
	checkCall(10, crossA.id, nil)
	checkCall(20, lblB.id, []wantRelation{{rel: RelationLabelFor, targetIDs: []uint64{inpB.id}}})
	checkCall(20, inpB.id, []wantRelation{{rel: RelationLabelledBy, targetIDs: []uint64{lblB.id}}})
	checkCall(20, onlyB.id, nil)
}

func TestRegistryE2ERelations(t *testing.T) {
	addr := startIsolatedBus(t)
	regOwner := startRealRegistryd(t, addr)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("python3 required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("python3 unavailable")
	}

	statusBus := &fakeStatusBus{}
	var busNamePtr atomic.Pointer[string]
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			mc, err := DialManagedUnix(ctx, rawAddr, opts)
			if err == nil {
				if names := mc.Conn().Names(); len(names) > 0 {
					n := names[0]
					busNamePtr.Store(&n)
				}
			}
			return mc, err
		},
	})
	posted := make(chan func(), 64)
	post := func(fn func()) { posted <- fn }
	rec := &focusRecorder{}

	w := newWindowAdapter(mgr, rec, 1, post, func() {})
	w.SetRoot(&platform.AXNode{
		ID: "winRel", Role: "window", Label: "RelWin", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Email", Checked: -1},
			{ID: "hlp", Role: "statictext", Label: "Work address", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Description: "Work address", DescribedByIDs: []string{"hlp"}, DescFromRelation: true,
				Checked: -1,
			},
			// Same-named explicit-label host and same-named sibling label/host pair verify exact identity routing.
			{
				ID: "exp", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lbl"}, LabelFromRelation: false,
				Checked: -1,
			},
			{
				ID: "mis", Role: "textfield",
				Label: "Mismatch", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
			{ID: "lblSame", Role: "statictext", Label: "Email", Checked: -1},
			{
				ID: "inpSame", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lblSame"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	})

	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "relations e2e active", func() bool {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				active, _, _ := mgr.windowTarget(w.winID)
				return active && busNamePtr.Load() != nil
			}
		}
	})
	w.Update()

	appBus := *busNamePtr.Load()
	probe := dialPrivateBus(t, addr)
	snap1 := mgr.snapshot.Load().windows[w.winEpoch]
	assertWireRels := func(rawID string, want []wantRelation) {
		t.Helper()
		var got []relationEntry
		nodeID := findPubByID(snap1, rawID).id
		if err := probe.Object(appBus, formatNodePath(w.winEpoch, nodeID)).Call(accessibleIface+".GetRelationSet", 0).Store(&got); err != nil {
			t.Fatalf("wire GetRelationSet(%s) err = %v", rawID, err)
		}
		assertRelationSetExact(t, got, appBus, w.winEpoch, want)
	}
	assertWireRels("lbl", []wantRelation{{rel: RelationLabelFor, targetIDs: []uint64{findPubByID(snap1, "inp").id}}})
	assertWireRels("hlp", []wantRelation{{rel: RelationDescriptionFor, targetIDs: []uint64{findPubByID(snap1, "inp").id}}})
	assertWireRels("inp", []wantRelation{
		{rel: RelationLabelledBy, targetIDs: []uint64{findPubByID(snap1, "lbl").id}},
		{rel: RelationDescribedBy, targetIDs: []uint64{findPubByID(snap1, "hlp").id}},
	})
	assertWireRels("exp", nil)
	assertWireRels("mis", nil)
	assertWireRels("lblSame", []wantRelation{{rel: RelationLabelFor, targetIDs: []uint64{findPubByID(snap1, "inpSame").id}}})
	assertWireRels("inpSame", []wantRelation{{rel: RelationLabelledBy, targetIDs: []uint64{findPubByID(snap1, "lblSame").id}}})

	runPy := func(script string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, py, "-c", script, addr)
		cmd.Env = []string{
			"AT_SPI_BUS_ADDRESS=" + addr,
			"DBUS_SESSION_BUS_ADDRESS=" + addr,
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + t.TempDir(),
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		done := make(chan struct{})
		var out []byte
		var runErr error
		go func() {
			defer close(done)
			out, runErr = cmd.Output()
		}()
		for {
			select {
			case fn := <-posted:
				fn()
			case <-done:
				if runErr != nil {
					t.Fatalf("python relations E2E failed: %v\nstdout:\n%s\nstderr:\n%s", runErr, string(out), stderr.String())
				}
				var res struct {
					OK bool `json:"ok"`
				}
				if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil || !res.OK {
					t.Fatalf("invalid json result %q (err=%v)", string(out), err)
				}
				return
			}
		}
	}

	prelude := `
import json, os, sys
import gi
gi.require_version("Atspi", "2.0")
from gi.repository import Atspi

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
win = app.get_child_at_index(0)
lbl = win.get_child_at_index(0)
hlp = win.get_child_at_index(1)
inp = win.get_child_at_index(2)
exp = win.get_child_at_index(3)
mis = win.get_child_at_index(4)
lbl_same = win.get_child_at_index(5)
inp_same = win.get_child_at_index(6)
def dump_rels(obj):
    out = []
    for rel in obj.get_relation_set():
        rt = int(rel.get_relation_type())
        targets = [(rel.get_target(i).get_name(), rel.get_target(i).get_index_in_parent()) for i in range(rel.get_n_targets())]
        out.append([rt, targets])
    return out
`
	runPy(prelude + `
assert inp.get_name() == "Email"
assert inp.get_description() == "Work address"
assert dump_rels(lbl) == [[int(Atspi.RelationType.LABEL_FOR), [("Email", 2)]]], dump_rels(lbl)
assert dump_rels(hlp) == [[int(Atspi.RelationType.DESCRIPTION_FOR), [("Email", 2)]]], dump_rels(hlp)
assert dump_rels(inp) == [
    [int(Atspi.RelationType.LABELLED_BY), [("Email", 0)]],
    [int(Atspi.RelationType.DESCRIBED_BY), [("Work address", 1)]],
], dump_rels(inp)
assert dump_rels(exp) == [], dump_rels(exp)
assert dump_rels(mis) == [], dump_rels(mis)
assert mis.get_name() == "Mismatch"
assert dump_rels(lbl_same) == [[int(Atspi.RelationType.LABEL_FOR), [("Email", 6)]]], dump_rels(lbl_same)
assert dump_rels(inp_same) == [[int(Atspi.RelationType.LABELLED_BY), [("Email", 5)]]], dump_rels(inp_same)
print(json.dumps({"ok": True}))
`)

	// Rename target without updating host name: reverse and forward relations must clear.
	w.SetRoot(&platform.AXNode{
		ID: "winRel", Role: "window", Label: "RelWin", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Email address", Checked: -1},
			{ID: "hlp", Role: "statictext", Label: "Work address", Checked: -1},
			{
				ID: "inp", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Description: "Work address", DescribedByIDs: []string{"hlp"}, DescFromRelation: true,
				Checked: -1,
			},
			{
				ID: "exp", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lbl"}, LabelFromRelation: false,
				Checked: -1,
			},
			{
				ID: "mis", Role: "textfield",
				Label: "Mismatch", LabelledByIDs: []string{"lbl"}, LabelFromRelation: true,
				Checked: -1,
			},
			{ID: "lblSame", Role: "statictext", Label: "Email", Checked: -1},
			{
				ID: "inpSame", Role: "textfield",
				Label: "Email", LabelledByIDs: []string{"lblSame"}, LabelFromRelation: true,
				Checked: -1,
			},
		},
	})
	w.Update()

	runPy(prelude + `
lbl.clear_cache()
inp.clear_cache()
lbl_same.clear_cache()
inp_same.clear_cache()
assert dump_rels(lbl) == [], dump_rels(lbl)
assert dump_rels(inp) == [[int(Atspi.RelationType.DESCRIBED_BY), [("Work address", 1)]]], dump_rels(inp)
assert inp.get_name() == "Email"
assert dump_rels(lbl_same) == [[int(Atspi.RelationType.LABEL_FOR), [("Email", 6)]]], dump_rels(lbl_same)
assert dump_rels(inp_same) == [[int(Atspi.RelationType.LABELLED_BY), [("Email", 5)]]], dump_rels(inp_same)
print(json.dumps({"ok": True}))
`)

	w.Close()
	waitUntil(t, "relations e2e manager idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}
