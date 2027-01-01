package core

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func semActionsSlice(node SemNode) []string {
	var out []string
	for act := range node.Actions() {
		out = append(out, act)
	}
	return out
}

func semTreeOf(hc *headlessCore) *SemanticTree {
	return hc.win.pipeline.tree.sem.tree
}

func runSemAction(win *Window, targetID NodeID, op semActionMask, value string) semanticActionStatus {
	router := &win.input
	tok := pushActiveUIApp(win.app)
	defer popActiveUIApp(tok)
	router.enterAgentDispatch()
	defer router.leaveInputDispatch()
	epoch := router.nextActionEpoch()
	prev := router.pushActionEpoch(epoch)
	defer router.popActionEpoch(prev)
	st, _ := win.dispatchSemanticActionResult(targetID, op, value, epoch)
	return st
}

func runApplyEditableEdit(win *Window, targetID NodeID, rng TextRange, inserted string) bool {
	router := &win.input
	tok := pushActiveUIApp(win.app)
	defer popActiveUIApp(tok)
	router.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	defer router.leaveInputDispatch()
	return win.applyEditableEdit(win.pipeline.tree, targetID, rng, inserted, editMergeNone)
}

func TestEditableTextSemanticsExportDirtyAndOpSetValue(t *testing.T) {
	state := NewTextFieldState("hello")
	nativeRO := NewState(false)
	semRO := NewState(false)
	explicitVal := NewState(false)
	explicitPH := NewState(false)
	secureFlag := NewState(false)
	useCustomSet := NewState(false)
	withOpts := NewState(false)
	var filterMode string
	var customSetVal string

	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		builder := NewSemantics().Label("Editor")
		if semRO.Get(cx) {
			builder.ReadOnly(true)
		} else {
			builder.ReadOnly(false)
		}
		if explicitVal.Get(cx) {
			builder.Value("override-val")
		}
		if explicitPH.Get(cx) {
			builder.Placeholder("")
		}
		if secureFlag.Get(cx) {
			builder.Secure(true)
		}
		if useCustomSet.Get(cx) {
			builder.OnSetValue(func(_ *Cx, val string) bool {
				customSetVal = val
				return true
			})
		}
		if withOpts.Get(cx) {
			builder.Options([]string{"opt-a", "opt-b"})
		}
		return WithSemantics(builder.Build(),
			EditableText(EditableTextSpec{
				State:       state,
				Placeholder: "enter text",
				ReadOnly:    nativeRO.Get(cx),
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					switch filterMode {
					case "reject":
						return "", ch.OldSelection, false
					case "err":
						return string([]byte{0xff}), ch.NewSelection, true
					default:
						return ch.NewText, ch.NewSelection, true
					}
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
		)
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	// 1. Default native EditableText semantic export.
	tree := semTreeOf(hc)
	edNode, ok := tree.Find("ed")
	if !ok {
		t.Fatal("missing exported ed semantic node")
	}
	if edNode.Role() != RoleTextField || !edNode.Editable() || edNode.ReadOnly() {
		t.Fatalf("unexpected base export: role=%v editable=%v ro=%v", edNode.Role(), edNode.Editable(), edNode.ReadOnly())
	}
	if edNode.Value() != "hello" || edNode.Placeholder() != "enter text" {
		t.Fatalf("value=%q placeholder=%q, want hello / enter text", edNode.Value(), edNode.Placeholder())
	}
	if !slices.Contains(semActionsSlice(edNode), "set_value") {
		t.Fatalf("expected set_value in actions=%v", semActionsSlice(edNode))
	}

	// 2. State mutation marks dirtySemantics via subEditableText.
	rev0 := tree.Rev()
	state.SetText("world")
	hc.Settle()
	tree = semTreeOf(hc)
	edNode, _ = tree.Find("ed")
	if tree.Rev() <= rev0 || edNode.Value() != "world" {
		t.Fatalf("state mutation did not update semantics: rev %d->%d val=%q", rev0, tree.Rev(), edNode.Value())
	}

	// 3. Explicit Value / Placeholder override native defaults (including empty Placeholder presence bit).
	explicitVal.Set(true)
	explicitPH.Set(true)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if edNode.Value() != "override-val" || edNode.Placeholder() != "" {
		t.Fatalf("explicit override failed: val=%q ph=%q", edNode.Value(), edNode.Placeholder())
	}
	explicitVal.Set(false)
	explicitPH.Set(false)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if edNode.Value() != "world" || edNode.Placeholder() != "enter text" {
		t.Fatalf("clearing explicit override failed: val=%q ph=%q", edNode.Value(), edNode.Placeholder())
	}

	// 4. D4664 #Y2: semantic ReadOnly(true) on native writable EditableText blocks semantic set_value
	//    but physical keyboard input MUST still write normally.
	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(edID))
	hc.Settle()

	semRO.Set(true)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if !edNode.ReadOnly() || slices.Contains(semActionsSlice(edNode), "set_value") {
		t.Fatalf("semantic ReadOnly(true) export mismatch: ro=%v acts=%v", edNode.ReadOnly(), semActionsSlice(edNode))
	}
	if status := runSemAction(hc.win, edID, semActSetValue, "blocked"); status != semActionNotSupported {
		t.Fatalf("semantic set_value under semantic ReadOnly = %v, want NotSupported", status)
	}
	state.SetSelection(CollapsedSelection(len(state.PeekText())))
	hc.Settle()
	hc.win.sendKey(KeyEvent{Key: "!", Text: "!"})
	hc.Settle()
	if state.PeekText() != "world!" {
		t.Fatalf("D4664 #Y2 violated: physical keyboard blocked under semantic ReadOnly, text=%q", state.PeekText())
	}

	// 5. Native ReadOnly(true) + semantic ReadOnly(false) stays read-only on BOTH paths.
	semRO.Set(false)
	nativeRO.Set(true)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if !edNode.ReadOnly() || slices.Contains(semActionsSlice(edNode), "set_value") {
		t.Fatalf("native ReadOnly(true) + sem ReadOnly(false) export mismatch: ro=%v acts=%v", edNode.ReadOnly(), semActionsSlice(edNode))
	}
	if status := runSemAction(hc.win, edID, semActSetValue, "blocked"); status != semActionNotSupported {
		t.Fatalf("semantic set_value under native ReadOnly = %v, want NotSupported", status)
	}
	// applyEditableEdit returns true (consumed, no shortcut passthrough) on native ReadOnly.
	if handled := runApplyEditableEdit(hc.win, edID, TextRange{Start: 0, End: 1}, "X"); !handled {
		t.Fatal("applyEditableEdit on native ReadOnly should return handled=true")
	}
	if state.PeekText() != "world!" {
		t.Fatalf("native ReadOnly text mutated: %q", state.PeekText())
	}

	// 6. Native writable again: OpSetValue full-value replacement from mid-selection + independent Undo boundary.
	nativeRO.Set(false)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if edNode.ReadOnly() || !slices.Contains(semActionsSlice(edNode), "set_value") {
		t.Fatalf("native ReadOnly restored mismatch: ro=%v acts=%v", edNode.ReadOnly(), semActionsSlice(edNode))
	}
	state.SetText("abcdef")
	state.ClearHistory()
	state.SetSelection(TextSelection{Anchor: 2, Focus: 4})
	hc.Settle()

	// Keyboard insert followed immediately by OpSetValue must stay separate undo entries.
	hc.win.sendKey(KeyEvent{Key: "z", Text: "Z"})
	hc.Settle()
	if state.PeekText() != "abZef" {
		t.Fatalf("after keyboard insert text=%q, want abZef", state.PeekText())
	}
	state.SetSelection(TextSelection{Anchor: 1, Focus: 3})
	hc.Settle()
	if status := runSemAction(hc.win, edID, semActSetValue, "replaced"); status != semActionOK {
		t.Fatalf("OpSetValue status = %v, want OK", status)
	}
	hc.Settle()
	if state.PeekText() != "replaced" {
		t.Fatalf("OpSetValue did not replace full text from mid-selection: %q", state.PeekText())
	}
	if !state.Undo() || state.PeekText() != "abZef" {
		t.Fatalf("first Undo after OpSetValue got %q, want abZef", state.PeekText())
	}
	if !state.Undo() || state.PeekText() != "abcdef" {
		t.Fatalf("second Undo got %q, want abcdef", state.PeekText())
	}

	// 7. InputFilter reject & error on both keyboard applyEditableEdit (no passthrough) and OpSetValue.
	filterMode = "reject"
	if handled := runApplyEditableEdit(hc.win, edID, TextRange{Start: 0, End: 1}, "Q"); !handled {
		t.Fatal("applyEditableEdit filter reject must return handled=true")
	}
	if status := runSemAction(hc.win, edID, semActSetValue, "filtered"); status != semActionFilterReject {
		t.Fatalf("OpSetValue filter reject status = %v, want FilterReject", status)
	}
	filterMode = "err"
	errBefore := len(hc.Errors())
	if handled := runApplyEditableEdit(hc.win, edID, TextRange{Start: 0, End: 1}, "Q"); !handled {
		t.Fatal("applyEditableEdit filter error must return handled=true")
	}
	if len(hc.Errors()) <= errBefore {
		t.Fatal("applyEditableEdit filter error should report window error")
	}
	errBefore = len(hc.Errors())
	if status := runSemAction(hc.win, edID, semActSetValue, "bad"); status != semActionInvalidValue {
		t.Fatalf("OpSetValue filter error status = %v, want InvalidValue", status)
	}
	if len(hc.Errors()) <= errBefore {
		t.Fatal("OpSetValue filter error should report window error")
	}
	filterMode = ""

	// Dead/missing target in applyEditableEdit returns handled=false.
	if handled := runApplyEditableEdit(hc.win, NodeID(999999), TextRange{}, "x"); handled {
		t.Fatal("applyEditableEdit on dead node should return handled=false")
	}

	// 8. Explicit spec.OnSetValue takes precedence over native EditableText.
	useCustomSet.Set(true)
	hc.Settle()
	if status := runSemAction(hc.win, edID, semActSetValue, "via-callback"); status != semActionOK {
		t.Fatalf("custom OnSetValue status = %v, want OK", status)
	}
	if customSetVal != "via-callback" || state.PeekText() != "abcdef" {
		t.Fatalf("custom OnSetValue did not take precedence: cb=%q state=%q", customSetVal, state.PeekText())
	}

	// 9. Secure(true) clears exported value, and editable.redacted clears value & placeholder.
	useCustomSet.Set(false)
	secureFlag.Set(true)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if edNode.Value() != "" || !edNode.Secure() {
		t.Fatalf("Secure(true) should strip value: val=%q secure=%v", edNode.Value(), edNode.Secure())
	}
	secureFlag.Set(false)
	withOpts.Set(true)
	hc.Settle()
	edNode, _ = semTreeOf(hc).Find("ed")
	if opts, ok := edNode.Options(); !ok || !slices.Equal(opts, []string{"opt-a", "opt-b"}) {
		t.Fatalf("pre-redacted editable Options() = (%v, %v), want ([opt-a opt-b], true)", opts, ok)
	}
	rawNode := hc.win.pipeline.tree.arena.resolve(edID)
	rawNode.cold.editable.redacted = true
	if !nodeIsSemRedacted(rawNode) {
		t.Fatal("nodeIsSemRedacted must be true when editable.redacted is set")
	}
	hc.win.pipeline.tree.markDirty(rawNode, dirtySemantics)
	hc.win.pipeline.runSemanticsExportPhase(hc.win.pipeline.tree.rootNode(), 400, 300, false)
	edNode, _ = semTreeOf(hc).Find("ed")
	if edNode.Value() != "" || edNode.Placeholder() != "" {
		t.Fatalf("editable.redacted should strip value and placeholder: val=%q ph=%q", edNode.Value(), edNode.Placeholder())
	}
	if opts, ok := edNode.Options(); ok || opts != nil {
		t.Fatalf("editable.redacted should strip options: opts=%v ok=%v", opts, ok)
	}
	rawNode.cold.editable.redacted = false
	withOpts.Set(false)
	hc.win.pipeline.tree.markDirty(rawNode, dirtySemantics)
	hc.Settle()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("incremental verify error: %v", err)
	}
}

func TestSemanticsOptionsRareAndOnSelectMultiselect(t *testing.T) {
	// Nil SemanticsBuilder receiver safety.
	var nilBuilder *SemanticsBuilder
	if nilBuilder.OnSelect(func(*Cx, bool) {}) != nil || nilBuilder.Options([]string{"a"}) != nil {
		t.Fatal("nil SemanticsBuilder methods must return nil")
	}
	if opts, ok := (SemNode{}).Options(); ok || opts != nil {
		t.Fatalf("zero SemNode.Options() = (%v, %v), want (nil, false)", opts, ok)
	}

	optMode := NewState("unset") // unset | nil_clear | empty | items
	outerMulti := NewState(false)
	midOverrideFalse := NewState(false)
	itemSelected := NewState(false)
	itemBusy := NewState(false)
	clearOnSelect := NewState(false)
	showOverlay := NewState(false)

	var selectLog []bool
	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		var optSem Semantics
		switch optMode.Get(cx) {
		case "unset":
			optSem = NewSemantics().Role(RoleComboBox).Label("Combo").Build()
		case "nil_clear":
			optSem = NewSemantics().Role(RoleComboBox).Label("Combo").Options(nil).Build()
		case "empty":
			optSem = NewSemantics().Role(RoleComboBox).Label("Combo").Options([]string{}).Build()
		case "items":
			src := []string{"alpha", "beta"}
			b := NewSemantics().Role(RoleComboBox).Label("Combo").Options(src)
			src[0] = "mutated-caller"
			optSem = b.Build()
		}
		combo := WithSemantics(optSem,
			WithSemantics(NewSemantics().Options([]string{"inner-stale"}).Build(),
				Div().ID("combo").Style(NewStyle().Width(80).Height(24).Build()),
			),
		)
		// If unset, do not wrap with inner-stale so we test genuine absent state.
		if optMode.Get(cx) == "unset" {
			combo = WithSemantics(optSem, Div().ID("combo").Style(NewStyle().Width(80).Height(24).Build()))
		}

		privCombo := WithSemantics(
			NewSemantics().Role(RoleComboBox).Label("Secret").Level(2).Options([]string{"p1", "p2"}).Build(),
			Div().ID("priv_combo").Private().Style(NewStyle().Width(80).Height(24).Build()),
		)
		privOnlyOpts := WithSemantics(
			NewSemantics().Role(RoleComboBox).Options([]string{"s1"}).Build(),
			Div().ID("priv_only_opts").Private().Style(NewStyle().Width(80).Height(24).Build()),
		)

		itemSem := NewSemantics().Role(RoleOption).Label("Item").Selected(itemSelected.Get(cx)).Busy(itemBusy.Get(cx)).
			OnSelect(func(_ *Cx, sel bool) {
				selectLog = append(selectLog, sel)
			}).Build()
		itemEl := WithSemantics(itemSem, Div().ID("item").Style(NewStyle().Width(80).Height(24).Build()))
		if clearOnSelect.Get(cx) {
			itemEl = WithSemantics(NewSemantics().OnSelect(nil).Build(), itemEl)
		}

		midBuilder := NewSemantics().Role(RoleGroup)
		if midOverrideFalse.Get(cx) {
			midBuilder.Multiselectable(false)
		}
		midEl := WithSemantics(midBuilder.Build(), Column(itemEl))

		nestedMenuItem := WithSemantics(
			NewSemantics().Role(RoleMenuItem).Label("M").OnSelect(func(_ *Cx, sel bool) {
				selectLog = append(selectLog, sel)
			}).Build(),
			Div().ID("menu_item").Style(NewStyle().Width(80).Height(24).Build()),
		)
		nestedMenu := WithSemantics(NewSemantics().Role(RoleMenu).Build(), Column(nestedMenuItem))

		selfMulti := WithSemantics(
			NewSemantics().Role(RoleListBox).Multiselectable(true).OnSelect(func(_ *Cx, sel bool) {
				selectLog = append(selectLog, sel)
			}).Build(),
			Div().ID("self_multi").Style(NewStyle().Width(80).Height(24).Build()),
		)

		var ovEl Element
		if showOverlay.Get(cx) {
			ovItem := WithSemantics(
				NewSemantics().Role(RoleOption).Label("OvItem").OnSelect(func(_ *Cx, sel bool) {
					selectLog = append(selectLog, sel)
				}).Build(),
				Div().ID("ov_item").Style(NewStyle().Width(80).Height(24).Build()),
			)
			ovEl = Overlay(OverlaySpec{Content: func(*Cx) Element { return ovItem }})
		}

		outerBuilder := NewSemantics().Role(RoleListBox)
		if outerMulti.Get(cx) {
			outerBuilder.Multiselectable(true)
		}
		return Column(
			combo,
			privCombo,
			privOnlyOpts,
			selfMulti,
			WithSemantics(outerBuilder.Build(), Column(midEl, nestedMenu, ovEl)),
		)
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	// Enable AX export to verify AX hash isolation when options / onSelect change.
	hc.win.pipeline.tree.sem.axEnabled = true
	hc.win.pipeline.runSemanticsExportPhase(hc.win.pipeline.tree.rootNode(), 400, 300, true)

	// 1. Canonical 3-state Options + AX hash isolation.
	sn, _ := semTreeOf(hc).Find("combo")
	if opts, ok := sn.Options(); ok || opts != nil {
		t.Fatalf("unset options = (%v, %v), want (nil, false)", opts, ok)
	}
	axHashUnset := hc.win.pipeline.tree.sem.axHash
	semRevUnset := semTreeOf(hc).Rev()

	optMode.Set("empty")
	hc.Settle()
	sn, _ = semTreeOf(hc).Find("combo")
	opts, ok := sn.Options()
	if !ok || opts == nil || len(opts) != 0 {
		t.Fatalf("empty options = (%#v, %v), want ([]string{}, true)", opts, ok)
	}
	if semTreeOf(hc).Rev() <= semRevUnset {
		t.Fatalf("empty options must bump sem rev: %d -> %d", semRevUnset, semTreeOf(hc).Rev())
	}
	if hc.win.pipeline.tree.sem.axHash != axHashUnset {
		t.Fatalf("options change must not affect axHash: %x != %x", hc.win.pipeline.tree.sem.axHash, axHashUnset)
	}

	optMode.Set("items")
	hc.Settle()
	sn, _ = semTreeOf(hc).Find("combo")
	opts, ok = sn.Options()
	if !ok || !slices.Equal(opts, []string{"alpha", "beta"}) {
		t.Fatalf("items options = (%v, %v), want ([alpha beta], true)", opts, ok)
	}
	opts[0] = "mutated-return"
	opts2, _ := sn.Options()
	if opts2[0] != "alpha" {
		t.Fatalf("SemNode.Options did not return a fresh clone: %v", opts2)
	}
	if hc.win.pipeline.tree.sem.axHash != axHashUnset {
		t.Fatalf("items options must not affect axHash")
	}

	optMode.Set("nil_clear")
	hc.Settle()
	sn, _ = semTreeOf(hc).Find("combo")
	if opts, ok := sn.Options(); ok || opts != nil {
		t.Fatalf("Options(nil) must clear inner options: got (%v, %v)", opts, ok)
	}

	// 2. Private redaction clears options & semNodeMatchesFullRedaction rejects stale options.
	redTree := semTreeOf(hc).Redacted()
	privNode, _ := redTree.Find("priv_combo")
	if opts, ok := privNode.Options(); ok || opts != nil {
		t.Fatalf("Redacted Private node kept options: (%v, %v)", opts, ok)
	}
	if privNode.Level() != 2 {
		t.Fatalf("Redacted Private node lost level=2: got %d", privNode.Level())
	}
	privOnly, _ := redTree.Find("priv_only_opts")
	if opts, ok := privOnly.Options(); ok || opts != nil || privOnly.n.rare != nil {
		t.Fatalf("Redacted Private options-only node should nil rare: opts=%v ok=%v rare=%v", opts, ok, privOnly.n.rare)
	}
	if semNodeMatchesFullRedaction(&semNode{rare: &semNodeRare{level: 1, hasOptions: true}}) {
		t.Fatal("semNodeMatchesFullRedaction must return false when hasOptions is true")
	}
	if semNodeMatchesFullRedaction(&semNode{rare: &semNodeRare{level: 1, options: []string{"leak"}}}) {
		t.Fatal("semNodeMatchesFullRedaction must return false when options is non-empty")
	}

	// 3. OnSelect single-select vs multiselectable boundaries.
	itemID, _ := hc.win.pipeline.tree.lookupByID("item")
	menuItemID, _ := hc.win.pipeline.tree.lookupByID("menu_item")
	selfMultiID, _ := hc.win.pipeline.tree.lookupByID("self_multi")

	itemNode, _ := semTreeOf(hc).Find("item")
	if acts := semActionsSlice(itemNode); !slices.Equal(acts, []string{"select"}) {
		t.Fatalf("single-select item actions = %v, want [select]", acts)
	}
	if st := runSemAction(hc.win, itemID, semActDeselect, ""); st != semActionNotSupported {
		t.Fatalf("deselect outside multiselectable = %v, want NotSupported", st)
	}
	if st := runSemAction(hc.win, itemID, semActSelect, ""); st != semActionOK {
		t.Fatalf("select status = %v, want OK", st)
	}
	if !slices.Equal(selectLog, []bool{true}) {
		t.Fatalf("selectLog = %v, want [true]", selectLog)
	}
	// Idempotent select when already Selected(true).
	itemSelected.Set(true)
	hc.Settle()
	if st := runSemAction(hc.win, itemID, semActSelect, ""); st != semActionOK || len(selectLog) != 1 {
		t.Fatalf("idempotent select failed: st=%v log=%v", st, selectLog)
	}

	// Enable outer multiselectable: item gets select+deselect, nested menu item & self_multi & overlay do NOT!
	outerMulti.Set(true)
	showOverlay.Set(true)
	hc.Settle()
	itemNode, _ = semTreeOf(hc).Find("item")
	if acts := semActionsSlice(itemNode); !slices.Equal(acts, []string{"select", "deselect"}) {
		t.Fatalf("multiselect item actions = %v, want [select deselect]", acts)
	}
	menuNode, _ := semTreeOf(hc).Find("menu_item")
	if acts := semActionsSlice(menuNode); !slices.Equal(acts, []string{"select"}) {
		t.Fatalf("nested RoleMenu boundary should reset multiselectable: acts=%v", acts)
	}
	if nodeInMultiselectableContainer(hc.win.pipeline.tree.arena.resolve(menuItemID)) {
		t.Fatal("nested RoleMenu item must not be in multiselectable container")
	}
	selfNode, _ := semTreeOf(hc).Find("self_multi")
	if acts := semActionsSlice(selfNode); !slices.Equal(acts, []string{"select"}) {
		t.Fatalf("self Multiselectable(true) must not enable own deselect: acts=%v", acts)
	}
	if nodeInMultiselectableContainer(hc.win.pipeline.tree.arena.resolve(selfMultiID)) {
		t.Fatal("self Multiselectable node must exclude itself")
	}
	ovNode, _ := semTreeOf(hc).Find("ov_item")
	if acts := semActionsSlice(ovNode); !slices.Equal(acts, []string{"select"}) {
		t.Fatalf("overlay boundary must reset multiselectable: acts=%v", acts)
	}
	showOverlay.Set(false)
	hc.Settle()

	// Execute deselect (selected=true -> invokes onSelect(false)), then idempotent deselect when selected=false.
	if st := runSemAction(hc.win, itemID, semActDeselect, ""); st != semActionOK {
		t.Fatalf("deselect status = %v, want OK", st)
	}
	if !slices.Equal(selectLog, []bool{true, false}) {
		t.Fatalf("selectLog after deselect = %v, want [true false]", selectLog)
	}
	itemSelected.Set(false)
	hc.Settle()
	if st := runSemAction(hc.win, itemID, semActDeselect, ""); st != semActionOK || len(selectLog) != 2 {
		t.Fatalf("idempotent deselect failed: st=%v log=%v", st, selectLog)
	}

	// Intermediate explicit Multiselectable(false) overrides outer Multiselectable(true).
	midOverrideFalse.Set(true)
	hc.Settle()
	itemNode, _ = semTreeOf(hc).Find("item")
	if acts := semActionsSlice(itemNode); !slices.Equal(acts, []string{"select"}) {
		t.Fatalf("explicit Multiselectable(false) override failed: acts=%v", acts)
	}
	midOverrideFalse.Set(false)
	hc.Settle()
	itemNode, _ = semTreeOf(hc).Find("item")
	if acts := semActionsSlice(itemNode); !slices.Equal(acts, []string{"select", "deselect"}) {
		t.Fatalf("restored Multiselectable(true) failed: acts=%v", acts)
	}

	// Busy blocks select and deselect.
	itemBusy.Set(true)
	hc.Settle()
	itemNode, _ = semTreeOf(hc).Find("item")
	if len(semActionsSlice(itemNode)) != 0 {
		t.Fatalf("Busy(true) must block select/deselect: acts=%v", semActionsSlice(itemNode))
	}
	if st := runSemAction(hc.win, itemID, semActSelect, ""); st != semActionDisabled {
		t.Fatalf("Busy select status = %v, want Disabled", st)
	}
	itemBusy.Set(false)
	hc.Settle()

	// OnSelect(nil) clears inner handler on merge without affecting AX hash.
	axBeforeClear := hc.win.pipeline.tree.sem.axHash
	clearOnSelect.Set(true)
	hc.Settle()
	itemNode, _ = semTreeOf(hc).Find("item")
	if len(semActionsSlice(itemNode)) != 0 {
		t.Fatalf("OnSelect(nil) merge must clear select/deselect: acts=%v", semActionsSlice(itemNode))
	}
	if hc.win.pipeline.tree.sem.axHash != axBeforeClear {
		t.Fatal("clearing OnSelect must not affect axHash")
	}

	// Verify all 10 selectable collection roles.
	for _, role := range []SemanticRole{
		RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid,
		RoleGrid, RoleTabList, RoleRadioGroup, RoleMenu, RoleMenuBar,
	} {
		if !isSelectableCollectionRole(role) {
			t.Fatalf("isSelectableCollectionRole(%q) = false, want true", role)
		}
	}
	if isSelectableCollectionRole(RoleGroup) || isSelectableCollectionRole(RoleButton) {
		t.Fatal("non-collection roles must not match isSelectableCollectionRole")
	}
	if op, ok := parseSemanticActionOp("select"); !ok || op != semActSelect {
		t.Fatalf("parseSemanticActionOp(select) = (%v, %v)", op, ok)
	}
	if op, ok := parseSemanticActionOp("deselect"); !ok || op != semActDeselect {
		t.Fatalf("parseSemanticActionOp(deselect) = (%v, %v)", op, ok)
	}
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("incremental verify error: %v", err)
	}
}

func TestCompareSemNodeFieldsOptionsMismatch(t *testing.T) {
	base := &semNode{id: "c", role: RoleComboBox, rare: &semNodeRare{level: 1}}
	withEmpty := &semNode{id: "c", role: RoleComboBox, rare: &semNodeRare{level: 1, hasOptions: true, options: []string{}}}
	withItemsA := &semNode{id: "c", role: RoleComboBox, rare: &semNodeRare{level: 1, hasOptions: true, options: []string{"a"}}}
	withItemsB := &semNode{id: "c", role: RoleComboBox, rare: &semNodeRare{level: 1, hasOptions: true, options: []string{"b"}}}
	withItemsACopy := &semNode{id: "c", role: RoleComboBox, rare: &semNodeRare{level: 1, hasOptions: true, options: []string{"a"}}}

	if err := compareSemNodeFields("root/0", base, withEmpty); err == nil {
		t.Fatal("expected mismatch for absent vs non-nil empty options")
	}
	if err := compareSemNodeFields("root/0", withItemsA, withItemsB); err == nil {
		t.Fatal("expected mismatch for differing option items")
	}
	if err := compareSemNodeFields("root/0", withItemsA, withItemsACopy); err != nil {
		t.Fatalf("identical options returned unexpected mismatch: %v", err)
	}
}

func TestShadowAppAndSyncFrameGenCoverage(t *testing.T) {
	// 1. Nil receiver + out-of-range capability clamping on SetAgentCapability*.
	var nilApp *App
	nilApp.SetAgentCapability(Sensitive)
	nilApp.SetAgentHiddenWindowCapability(Sensitive)

	app := NewApp()
	if app.agentCfg.maxCap != Mutate || app.agentCfg.hiddenMaxCap != Read {
		t.Fatalf("default agentCfg = %+v, want Mutate/Read", app.agentCfg)
	}
	app.SetAgentCapability(Capability(99))
	app.SetAgentHiddenWindowCapability(Capability(99))
	if app.agentCfg.maxCap != Sensitive || app.agentCfg.hiddenMaxCap != Sensitive {
		t.Fatalf("clamped agentCfg = %+v, want Sensitive/Sensitive", app.agentCfg)
	}
	app.SetAgentCapability(Read)
	app.SetAgentHiddenWindowCapability(Interact)
	if app.agentCfg.maxCap != Read || app.agentCfg.hiddenMaxCap != Interact {
		t.Fatalf("updated agentCfg = %+v, want Read/Interact", app.agentCfg)
	}
	if !app.canPumpCooperativeInline() {
		t.Fatal("idle live app must allow cooperative inline pumping")
	}
	if nilApp.canPumpCooperativeInline() {
		t.Fatal("nil app must not allow cooperative inline pumping")
	}

	// 2. Shadow apps from newInitializedApp() initialize defaults cleanly.
	ts := newTreeStore(nil)
	if ts.app == nil || ts.app.agentCfg.maxCap != Mutate || ts.app.agentCfg.hiddenMaxCap != Read {
		t.Fatalf("newTreeStore(nil) shadow app agentCfg = %+v", ts.app.agentCfg)
	}
	pipe := newFramePipeline(nil, nil)
	pipe.runSyncFrame(Div().ID("sync_root"), 100, 80, 1)
	if !pipe.hasEverPresented || pipe.frameGen != 1 || pipe.presentedGen != 1 {
		t.Fatalf("runSyncFrame gen state = gen:%d presented:%d has:%v", pipe.frameGen, pipe.presentedGen, pipe.hasEverPresented)
	}
	vpipe := newVerifyFramePipeline(nil, nil)
	vpipe.runSyncFrame(Div().ID("verify_root"), 100, 80, 1)
	if vpipe.hasEverPresented || vpipe.frameGen != 0 || vpipe.presentedGen != 0 {
		t.Fatalf("verifyOnly runSyncFrame must not advance frameGen: gen=%d presented=%d", vpipe.frameGen, vpipe.presentedGen)
	}

	// 3. Full 8-field inputDispatchFrame stack nesting (including >8 deep spill) & hidden/inactive guard.
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:   Div().ID("root"),
		Width:  200,
		Height: 100,
	})
	defer hc.Close()
	win := hc.win
	win.hidden = true
	win.active = false
	router := &win.input

	router.enterAgentDispatch()
	if router.dismissDispatchAborted() {
		t.Fatal("enterAgentDispatch must allow hidden/inactive window")
	}
	router.commitGen = 10
	router.activeStartCommitGen = 10
	router.activePointerID = 42

	// Nested normal input dispatch overwrites all 8 fields and enforces hidden/inactive abort.
	router.enterInputDispatch(PointerID(7), PointerTouch, PointerDown, PointerButtonSecondary)
	router.activeAborted = true
	if !router.dismissDispatchAborted() {
		t.Fatal("nested normal enterInputDispatch must abort on hidden/inactive/aborted")
	}
	// Spill deeper than backing array capacity (8) to verify slice growth and unwind.
	for idx := range 10 {
		router.enterInputDispatch(PointerID(100+idx), PointerMouse, PointerMove, PointerButtonPrimary)
	}
	for range 10 {
		router.leaveInputDispatch()
	}
	if router.activePointerID != 7 || router.activePointerType != PointerTouch || !router.activeAborted || router.activeAllowHiddenInactive {
		t.Fatalf("inner frame corrupted after deep unwind: id=%d type=%v aborted=%v allow=%v",
			router.activePointerID, router.activePointerType, router.activeAborted, router.activeAllowHiddenInactive)
	}
	router.leaveInputDispatch()
	// Outer agent frame must be restored verbatim.
	if router.activePointerID != 42 || router.activeStartCommitGen != 10 || router.activeAborted || !router.activeAllowHiddenInactive {
		t.Fatalf("outer agent frame not restored: id=%d commitGen=%d aborted=%v allow=%v",
			router.activePointerID, router.activeStartCommitGen, router.activeAborted, router.activeAllowHiddenInactive)
	}
	if router.dismissDispatchAborted() {
		t.Fatal("restored outer agent frame should still allow hidden/inactive")
	}
	router.leaveInputDispatch()
	if router.dispatchDepth != 0 || router.activeAllowHiddenInactive || router.activePointerID != 0 || len(router.dispatchFrameStack) != 0 {
		t.Fatalf("final leaveInputDispatch did not zero state: depth=%d allow=%v id=%d stack=%d",
			router.dispatchDepth, router.activeAllowHiddenInactive, router.activePointerID, len(router.dispatchFrameStack))
	}
	win.hidden = false
	win.active = true

	// 4. Per-hook attachedCommitSeq isolation (3 scenarios) & AttachAgentHook rejection on closing/closed App.
	appIso := NewApp()
	hcIso := newHeadlessCore(corebridge.HeadlessConfig{
		App:    appIso,
		Root:   Div().ID("box").Style(NewStyle().Width(50).Height(20).Build()),
		Width:  200,
		Height: 100,
	})
	isoWin := hcIso.win
	// Scenario 1: frame committed with 0 hooks -> lastNotifiedCommitSeq == lastCommitSeq.
	if isoWin.lastCommitSeq == 0 || isoWin.lastNotifiedCommitSeq != isoWin.lastCommitSeq {
		t.Fatalf("zero-hook commit should equalize lastNotifiedCommitSeq: commit=%d notified=%d",
			isoWin.lastCommitSeq, isoWin.lastNotifiedCommitSeq)
	}
	hook1 := &testAgentHook{}
	detach1, err := corebridge.AppBridge(appIso).AttachAgentHook(hook1)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook1) err = %v", err)
	}
	// Force non-quiescent state via pendingInsets while testing notifyResolveWaitersIfIdle.
	isoWin.pendingInsets = &WindowInsets{}
	appIso.notifyResolveWaitersIfIdle(isoWin)
	if len(hook1.snapshot()) != 0 {
		t.Fatalf("scenario 1 leaked prior commit to hook1: %v", hook1.snapshot())
	}
	isoWin.pendingInsets = nil

	// Scenario 2: hook1 alive during commit -> detach hook1 -> attach hook2 -> non-quiescent flush does not leak to hook2.
	isoWin.pipeline.frameGen++
	isoWin.pipeline.commitPresentedGen(isoWin.pipeline.frameGen)
	if isoWin.lastCommitSeq <= isoWin.lastNotifiedCommitSeq {
		t.Fatalf("expected unnotified commit while hook1 attached: commit=%d notified=%d",
			isoWin.lastCommitSeq, isoWin.lastNotifiedCommitSeq)
	}
	detach1()
	hook2 := &testAgentHook{}
	detach2, err := corebridge.AppBridge(appIso).AttachAgentHook(hook2)
	if err != nil {
		t.Fatalf("AttachAgentHook(hook2) err = %v", err)
	}
	isoWin.pendingInsets = &WindowInsets{}
	appIso.notifyResolveWaitersIfIdle(isoWin)
	if len(hook2.snapshot()) != 0 {
		t.Fatalf("scenario 2 leaked hook1 commit to hook2: %v", hook2.snapshot())
	}
	isoWin.pendingInsets = nil
	detach2()

	// Scenario 3: hookA alive during commit -> attach hookB -> detach hookA -> non-quiescent flush does not leak to hookB;
	// and when hookA remains attached alongside hookB, hookA receives the commit while hookB does not.
	hookA := &testAgentHook{}
	detachA, _ := corebridge.AppBridge(appIso).AttachAgentHook(hookA)
	isoWin.pipeline.frameGen++
	isoWin.pipeline.commitPresentedGen(isoWin.pipeline.frameGen)
	hookB := &testAgentHook{}
	detachB, _ := corebridge.AppBridge(appIso).AttachAgentHook(hookB)
	isoWin.pendingInsets = &WindowInsets{}
	appIso.notifyResolveWaitersIfIdle(isoWin)
	if len(hookA.snapshot()) != 1 || len(hookB.snapshot()) != 0 {
		t.Fatalf("scenario 3 alive hookA / new hookB mismatch: A=%v B=%v", hookA.snapshot(), hookB.snapshot())
	}
	isoWin.pipeline.frameGen++
	isoWin.pipeline.commitPresentedGen(isoWin.pipeline.frameGen)
	hookC := &testAgentHook{}
	detachC, _ := corebridge.AppBridge(appIso).AttachAgentHook(hookC)
	detachA()
	appIso.notifyResolveWaitersIfIdle(isoWin)
	if len(hookC.snapshot()) != 0 || len(hookB.snapshot()) != 1 {
		t.Fatalf("scenario 3 detachA mismatch: B=%v C=%v", hookB.snapshot(), hookC.snapshot())
	}
	isoWin.pendingInsets = nil
	detachB()
	detachC()

	// AttachAgentHook rejects appClosing and appClosed; finishCloseApp zeroes agentHookCount.
	hookKeep := &testAgentHook{}
	_, _ = corebridge.AppBridge(appIso).AttachAgentHook(hookKeep)
	appIso.postMu.Lock()
	appIso.lifeState = appClosing
	appIso.postMu.Unlock()
	if _, err := corebridge.AppBridge(appIso).AttachAgentHook(&testAgentHook{}); err == nil {
		t.Fatal("AttachAgentHook must reject appClosing")
	}
	appIso.postMu.Lock()
	appIso.lifeState = appAlive
	appIso.postMu.Unlock()

	hcIso.Close()
	appIso.closeApp()
	if appIso.agentHookCount.Load() != 0 {
		t.Fatalf("finishCloseApp must zero agentHookCount, got %d", appIso.agentHookCount.Load())
	}
	if _, err := corebridge.AppBridge(appIso).AttachAgentHook(&testAgentHook{}); err == nil {
		t.Fatal("AttachAgentHook must reject appClosed")
	}
}
