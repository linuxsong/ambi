package win32

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func relIDs(recs []*uiaNodeRecord) []string {
	if len(recs) == 0 {
		return nil
	}
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.key.id
	}
	return out
}

func findPropEvents(evs []uiaQueuedEvent, autoID string, propID int32) []uiaQueuedEvent {
	var out []uiaQueuedEvent
	for _, ev := range evs {
		if ev.kind == uiaEventProperty && ev.propID == propID && ev.sender != nil && ev.sender.key.id == autoID {
			out = append(out, ev)
		}
	}
	return out
}

func TestUIARelationConstantsAndHelpers(t *testing.T) {
	if uiaPropLabeledBy != 30018 {
		t.Fatalf("uiaPropLabeledBy = %d, want 30018 (must not be 30004 LocalizedControlType)", uiaPropLabeledBy)
	}
	if uiaPropDescribedBy != 30105 {
		t.Fatalf("uiaPropDescribedBy = %d, want 30105", uiaPropDescribedBy)
	}
	if uiaPropFullDescription != 30159 {
		t.Fatalf("uiaPropFullDescription = %d, want 30159", uiaPropFullDescription)
	}

	a := &uiaNodeRecord{key: uiaNodeKey{id: "a"}}
	b := &uiaNodeRecord{key: uiaNodeKey{id: "b"}}
	var nilRel *uiaNodeRelations
	onlyA := &uiaNodeRelations{labeledBy: []*uiaNodeRecord{a}}
	onlyADesc := &uiaNodeRelations{describedBy: []*uiaNodeRecord{a}}
	aThenB := &uiaNodeRelations{describedBy: []*uiaNodeRecord{a, b}}
	bThenA := &uiaNodeRelations{describedBy: []*uiaNodeRecord{b, a}}

	if !nilRel.labeledByEqual(nil) || !nilRel.describedByEqual(nil) {
		t.Fatal("nil relations should compare equal")
	}
	if nilRel.labeledByEqual(onlyA) || onlyA.labeledByEqual(nilRel) {
		t.Fatal("nil and non-nil labeledBy should differ")
	}
	if nilRel.describedByEqual(onlyADesc) || onlyADesc.describedByEqual(nilRel) {
		t.Fatal("nil and non-nil describedBy should differ")
	}
	if !onlyA.labeledByEqual(&uiaNodeRelations{labeledBy: []*uiaNodeRecord{a}}) {
		t.Fatal("identical labeledBy slices should compare equal")
	}
	if aThenB.describedByEqual(bThenA) {
		t.Fatal("reordered describedBy slices must differ")
	}
}

func TestUIARelationsResolutionAndFallbacks(t *testing.T) {
	root := &platform.AXNode{
		ID: "dlg", Role: "dialog", Label: "Settings",
		LabelledByIDs: []string{"dlg-title"}, LabelFromRelation: true,
		Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dlg-title", Role: "statictext", Label: "Settings", Checked: -1},
			{ID: "l1", Role: "statictext", Label: "First", Checked: -1},
			{ID: "l2", Role: "statictext", Label: "Second", Checked: -1},
			{ID: "empty-st", Role: "statictext", Label: "", Value: "ValueOnly", Checked: -1},
			{ID: "d1", Role: "statictext", Label: "Hint one", Checked: -1},
			{ID: "d2", Role: "statictext", Label: "Hint two", Checked: -1},
			{ID: "dup", Role: "statictext", Label: "Dup", Checked: -1},
			{ID: "dup", Role: "statictext", Label: "Dup", Checked: -1},
			{ID: "derived-tgt", Role: "button", Label: "First", LabelledByIDs: []string{"l1"}, LabelFromRelation: true, Checked: -1},
			{ID: "missing-wv", Role: "webview", Label: "WebLabel", Checked: -1},
			// Valid single target + describedBy multi target + duplicate ID dedup.
			{
				ID: "input-single", Role: "textfield",
				Label: "First", LabelledByIDs: []string{"l1", "l1"}, LabelFromRelation: true,
				Description: "Hint one Hint two", DescribedByIDs: []string{"d1", "d2"}, DescFromRelation: true,
				Checked: -1,
			},
			// Valid multi target LabeledBy + empty statictext skipped matching core contract.
			{
				ID: "input-multi", Role: "textfield",
				Label: "First Second", LabelledByIDs: []string{"empty-st", "l1", "l2"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Valid DescribedBy only.
			{
				ID: "desc-only", Role: "button", Label: "Save",
				Description: "Hint two", DescribedByIDs: []string{"d2"}, DescFromRelation: true,
				Checked: -1,
			},
			// Rejected: not derived from relation (keeps authoritative text).
			{
				ID: "explicit-text", Role: "textfield",
				Label: "First", LabelledByIDs: []string{"l1"}, LabelFromRelation: false,
				Description: "Hint one", DescribedByIDs: []string{"d1"}, DescFromRelation: false,
				Checked: -1,
			},
			// Rejected: duplicate target ID.
			{
				ID: "bad-dup", Role: "textfield",
				Label: "Dup", LabelledByIDs: []string{"dup"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Rejected: self-reference.
			{
				ID: "bad-self", Role: "button",
				Label: "Self", LabelledByIDs: []string{"bad-self"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Rejected: ancestor reference (including rootSourceID).
			{
				ID: "anc", Role: "group", Label: "Parent", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "bad-anc", Role: "button",
						Label: "Parent", LabelledByIDs: []string{"anc"}, LabelFromRelation: true,
						Description: "Settings", DescribedByIDs: []string{"dlg"}, DescFromRelation: true,
						Checked: -1,
					},
				},
			},
			// Rejected: target itself is relation-derived.
			{
				ID: "bad-derived", Role: "textfield",
				Label: "First", LabelledByIDs: []string{"derived-tgt"}, LabelFromRelation: true,
				Checked: -1,
			},
			// Rejected: joined target names != exported authoritative text.
			{
				ID: "bad-mismatch", Role: "textfield",
				Label: "Different", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				Description: "Hint one", DescribedByIDs: []string{"d1", "d2"}, DescFromRelation: true,
				Checked: -1,
			},
			// Valid when webview is fallback Pane, rejected when omitted by liveWebHostIDs.
			{
				ID: "wv-host", Role: "button",
				Label: "WebLabel", LabelledByIDs: []string{"missing-wv"}, LabelFromRelation: true,
				Description: "WebLabel", DescribedByIDs: []string{"missing-wv"}, DescFromRelation: true,
				Checked: -1,
			},
		},
	}

	tree := newUIATree()
	_, evs := tree.applyWithWebHosts(root, 640, 480, nil, false, true)
	if len(evs) != 0 {
		t.Fatalf("suppressed initial build emitted %d events", len(evs))
	}
	if got := relIDs(tree.root.relations.labeledByList()); !slices.Equal(got, []string{"dlg-title"}) {
		t.Fatalf("root labeledBy = %v, want [dlg-title]", got)
	}
	byID := func(id string) *uiaNodeRecord {
		return tree.nodes[uiaNodeKey{id: id}]
	}
	if got := relIDs(byID("input-single").relations.labeledByList()); !slices.Equal(got, []string{"l1"}) {
		t.Fatalf("input-single labeledBy = %v, want [l1]", got)
	}
	if got := relIDs(byID("input-single").relations.describedByList()); !slices.Equal(got, []string{"d1", "d2"}) {
		t.Fatalf("input-single describedBy = %v, want [d1 d2]", got)
	}
	if got := relIDs(byID("input-multi").relations.labeledByList()); !slices.Equal(got, []string{"l1", "l2"}) {
		t.Fatalf("input-multi labeledBy = %v, want [l1 l2]", got)
	}
	if got := relIDs(byID("desc-only").relations.describedByList()); !slices.Equal(got, []string{"d2"}) {
		t.Fatalf("desc-only describedBy = %v, want [d2]", got)
	}
	if byID("desc-only").relations.labeledByList() != nil {
		t.Fatalf("desc-only unexpectedly got labeledBy")
	}
	if got := relIDs(byID("wv-host").relations.labeledByList()); !slices.Equal(got, []string{"missing-wv"}) {
		t.Fatalf("wv-host fallback webview labeledBy = %v, want [missing-wv]", got)
	}
	if got := relIDs(byID("wv-host").relations.describedByList()); !slices.Equal(got, []string{"missing-wv"}) {
		t.Fatalf("wv-host fallback webview describedBy = %v, want [missing-wv]", got)
	}

	for _, id := range []string{"explicit-text", "bad-dup", "bad-self", "bad-anc", "bad-derived", "bad-mismatch"} {
		rec := byID(id)
		if rec == nil {
			t.Fatalf("missing node %s", id)
		}
		if rec.relations != nil {
			t.Errorf("%s unexpectedly resolved relations: %+v", id, rec.relations)
		}
		if rec.props.name == "" {
			t.Errorf("%s lost authoritative Name on relation fallback", id)
		}
	}
	if byID("explicit-text").props.fullDescription != "Hint one" || byID("bad-mismatch").props.fullDescription != "Hint one" {
		t.Fatal("rejected DescribedBy cleared authoritative FullDescription")
	}

	// Omitting missing-wv via liveWebHostIDs drops wv-host relations while keeping
	// authoritative Name/FullDescription and emits 30018/30105 events.
	_, wvEvs := tree.applyWithWebHosts(root, 640, 480, map[string]bool{"missing-wv": true}, false, false)
	wvHost := byID("wv-host")
	if wvHost.relations != nil {
		t.Fatalf("wv-host kept omitted webview relation: %+v", wvHost.relations)
	}
	if wvHost.props.name != "WebLabel" || wvHost.props.fullDescription != "WebLabel" {
		t.Fatalf("wv-host lost authoritative text: name=%q desc=%q", wvHost.props.name, wvHost.props.fullDescription)
	}
	if ev := findPropEvents(wvEvs, "wv-host", uiaPropLabeledBy); len(ev) != 1 || ev[0].oldVal != uiaEmptyProp() || ev[0].newVal != uiaEmptyProp() {
		t.Fatalf("wv-host 30018 events = %+v, want 1 empty-payload event", ev)
	}
	if ev := findPropEvents(wvEvs, "wv-host", uiaPropDescribedBy); len(ev) != 1 || ev[0].oldVal != uiaEmptyProp() || ev[0].newVal != uiaEmptyProp() {
		t.Fatalf("wv-host 30105 events = %+v, want 1 empty-payload event", ev)
	}

	// Restoring the fallback webview restores relations and emits 30018/30105 events again.
	_, restoreEvs := tree.applyWithWebHosts(root, 640, 480, nil, false, false)
	if got := relIDs(byID("wv-host").relations.labeledByList()); !slices.Equal(got, []string{"missing-wv"}) {
		t.Fatalf("wv-host restored labeledBy = %v, want [missing-wv]", got)
	}
	if len(findPropEvents(restoreEvs, "wv-host", uiaPropLabeledBy)) != 1 || len(findPropEvents(restoreEvs, "wv-host", uiaPropDescribedBy)) != 1 {
		t.Fatalf("wv-host restore missing 30018/30105 events: %+v", restoreEvs)
	}

	// SetRoot(nil) clears root.relations.
	tree.apply(nil, 640, 480, false, false)
	if tree.root.relations != nil {
		t.Fatalf("clearSubtree kept stale root.relations: %+v", tree.root.relations)
	}
}

func TestUIARelationAndFullDescriptionDiffEvents(t *testing.T) {
	makeTree := func(l1Name, l2Role string, lblIDs []string, lblText string, descIDs []string, descText string, plainDesc string) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "l1", Role: "statictext", Label: l1Name, Checked: -1},
				{ID: "l2", Role: l2Role, Label: "Two", Checked: -1},
				{ID: "d1", Role: "statictext", Label: "D1", Checked: -1},
				{ID: "d2", Role: "statictext", Label: "D2", Checked: -1},
				{
					ID: "field", Role: "textfield",
					Label: lblText, LabelledByIDs: lblIDs, LabelFromRelation: len(lblIDs) > 0,
					Description: descText, DescribedByIDs: descIDs, DescFromRelation: len(descIDs) > 0,
					Checked: -1,
				},
				{ID: "plain", Role: "button", Label: "Plain", Description: plainDesc, Checked: -1},
			},
		}
	}

	tree := newUIATree()
	// Initial suppressed build: relations populated, zero events.
	_, evs := tree.apply(makeTree("One", "statictext", []string{"l1"}, "One", []string{"d1", "d2"}, "D1 D2", ""), 400, 300, false, true)
	if len(evs) != 0 {
		t.Fatalf("initial suppressed build emitted %d events", len(evs))
	}

	// 1. No change -> zero events.
	_, evs = tree.apply(makeTree("One", "statictext", []string{"l1"}, "One", []string{"d1", "d2"}, "D1 D2", ""), 400, 300, false, false)
	if len(evs) != 0 {
		t.Fatalf("unchanged frame emitted events: %+v", evs)
	}

	// 2. Target label rename with same target identity -> Name (30005) changes, no 30018 jitter.
	_, evs = tree.apply(makeTree("OneRenamed", "statictext", []string{"l1"}, "OneRenamed", []string{"d1", "d2"}, "D1 D2", "Added desc"), 400, 300, false, false)
	if len(findPropEvents(evs, "field", uiaPropName)) != 1 {
		t.Fatalf("expected Name change on field: %+v", evs)
	}
	if len(findPropEvents(evs, "field", uiaPropLabeledBy)) != 0 || len(findPropEvents(evs, "field", uiaPropDescribedBy)) != 0 {
		t.Fatalf("same target identity jittered relation events: %+v", evs)
	}
	if got := findPropEvents(evs, "plain", uiaPropFullDescription); len(got) != 1 || got[0].oldVal != uiaEmptyProp() || got[0].newVal != uiaBSTRProp("Added desc") {
		t.Fatalf("plain FullDescription add event = %+v", got)
	}

	// 3. Reorder DescribedBy [d1, d2] -> [d2, d1], replace LabeledBy [l1] -> [l2], edit FullDescription.
	_, evs = tree.apply(makeTree("OneRenamed", "statictext", []string{"l2"}, "Two", []string{"d2", "d1"}, "D2 D1", "Edited desc"), 400, 300, false, false)
	if got := findPropEvents(evs, "field", uiaPropLabeledBy); len(got) != 1 || got[0].oldVal != uiaEmptyProp() || got[0].newVal != uiaEmptyProp() {
		t.Fatalf("field LabeledBy replace event = %+v", got)
	}
	if got := findPropEvents(evs, "field", uiaPropDescribedBy); len(got) != 1 || got[0].oldVal != uiaEmptyProp() || got[0].newVal != uiaEmptyProp() {
		t.Fatalf("field DescribedBy reorder event = %+v", got)
	}
	if got := findPropEvents(evs, "field", uiaPropFullDescription); len(got) != 1 || got[0].oldVal != uiaBSTRProp("D1 D2") || got[0].newVal != uiaBSTRProp("D2 D1") {
		t.Fatalf("field FullDescription reorder text event = %+v", got)
	}
	if got := findPropEvents(evs, "plain", uiaPropFullDescription); len(got) != 1 || got[0].oldVal != uiaBSTRProp("Added desc") || got[0].newVal != uiaBSTRProp("Edited desc") {
		t.Fatalf("plain FullDescription edit event = %+v", got)
	}

	// 4. Target node replacement (same ID "l2", role statictext -> button) emits 30018 even though ID string is unchanged.
	_, evs = tree.apply(makeTree("OneRenamed", "button", []string{"l2"}, "Two", []string{"d2", "d1"}, "D2 D1", "Edited desc"), 400, 300, false, false)
	if got := findPropEvents(evs, "field", uiaPropLabeledBy); len(got) != 1 {
		t.Fatalf("target replacement (role/ControlType change) missed 30018: %+v", evs)
	}

	// 5. Remove relations and clear FullDescription -> emits 30018, 30105, 30159 (to VT_EMPTY).
	_, evs = tree.apply(makeTree("OneRenamed", "button", nil, "Two", nil, "", ""), 400, 300, false, false)
	if got := findPropEvents(evs, "field", uiaPropLabeledBy); len(got) != 1 || got[0].newVal != uiaEmptyProp() {
		t.Fatalf("field LabeledBy clear event = %+v", got)
	}
	if got := findPropEvents(evs, "field", uiaPropDescribedBy); len(got) != 1 || got[0].newVal != uiaEmptyProp() {
		t.Fatalf("field DescribedBy clear event = %+v", got)
	}
	if got := findPropEvents(evs, "plain", uiaPropFullDescription); len(got) != 1 || got[0].oldVal != uiaBSTRProp("Edited desc") || got[0].newVal != uiaEmptyProp() {
		t.Fatalf("plain FullDescription clear event = %+v", got)
	}
}

func TestUIARelationsFastPathAndDefensiveGuards(t *testing.T) {
	// Tree with zero relation sources runs fast path without attaching relations.
	tree := newUIATree()
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OK", Checked: -1},
		},
	}
	tree.apply(root, 200, 100, false, true)
	if tree.root.relations != nil || tree.nodes[uiaNodeKey{id: "btn"}].relations != nil {
		t.Fatal("expected nil relations when no node requests relations")
	}

	// Defensive lookupLiveRecordByRawID guards on retired / source-nil records.
	s := uiaBuildState{
		tree:     &tree,
		idCounts: map[string]int{"win": 1, "btn": 1, "gone": 1, "dead": 1, "nosrc": 1},
	}
	deadRec := &uiaNodeRecord{key: uiaNodeKey{id: "dead"}, retired: true, source: &platform.AXNode{ID: "dead"}}
	noSrcRec := &uiaNodeRecord{key: uiaNodeKey{id: "nosrc"}}
	tree.nodes[deadRec.key] = deadRec
	tree.nodes[noSrcRec.key] = noSrcRec
	if s.lookupLiveRecordByRawID("") != nil ||
		s.lookupLiveRecordByRawID("gone") != nil ||
		s.lookupLiveRecordByRawID("dead") != nil ||
		s.lookupLiveRecordByRawID("nosrc") != nil {
		t.Fatal("lookupLiveRecordByRawID failed to reject invalid/retired/source-nil records")
	}
	if s.lookupLiveRecordByRawID("win") != tree.root || s.lookupLiveRecordByRawID("btn") != tree.nodes[uiaNodeKey{id: "btn"}] {
		t.Fatal("lookupLiveRecordByRawID failed to return live root/child records")
	}

	// Orphan non-root record in resolveRelations stays nil-safe (fail closed)
	// while retired/source-nil records in tree.nodes are skipped cleanly.
	orphan := &uiaNodeRecord{
		key: uiaNodeKey{id: "orphan"},
		source: &platform.AXNode{
			ID: "orphan", Role: "textfield", Label: "OK",
			LabelledByIDs: []string{"btn"}, LabelFromRelation: true,
		},
	}
	tree.nodes[orphan.key] = orphan
	s.resolveRelations()
	if orphan.relations != nil {
		t.Fatalf("orphan non-root node unexpectedly resolved relations: %+v", orphan.relations)
	}
	delete(tree.nodes, deadRec.key)
	delete(tree.nodes, noSrcRec.key)
}
