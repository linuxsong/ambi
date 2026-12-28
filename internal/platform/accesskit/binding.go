//go:build !wasm && !android && !ios

package accesskit

import (
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

// These signatures mirror accesskit-c 0.23.2 (99023c87). The by-value
// structs are accesskit_rect, accesskit_text_selection and accesskit_affine.
// Scalar doubles occur in the three numeric setters and macOS hit testing.
type procedures struct {
	nodeNew                                  func(role) uintptr
	addAction                                func(uintptr, action)
	setActiveDescendant                      func(uintptr, uint64)
	setLabelledBy                            func(uintptr, uintptr, *uint64)
	setDescribedBy                           func(uintptr, uintptr, *uint64)
	setRowCount, setRowIndex, setColumnIndex func(uintptr, uintptr)
	setColumnCount                           func(uintptr, uintptr)
	setChildren                              func(uintptr, uintptr, *uint64)
	setBounds                                func(uintptr, rect)
	setTransform                             func(uintptr, affine)
	setLabel                                 func(uintptr, *byte, uintptr)
	setDescription                           func(uintptr, *byte, uintptr)
	setValue                                 func(uintptr, *byte, uintptr)
	setPlaceholder                           func(uintptr, *byte, uintptr)
	setDisabled                              func(uintptr)
	setBusy                                  func(uintptr)
	setReadOnly                              func(uintptr)
	setModal                                 func(uintptr)
	setRequired                              func(uintptr)
	setInvalid                               func(uintptr, invalidKind)
	setLive                                  func(uintptr, live)
	setLiveAtomic                            func(uintptr)
	setOrientation                           func(uintptr, orientation)
	setSortDirection                         func(uintptr, sortDirection)
	setSelected                              func(uintptr, bool)
	setMultiselectable                       func(uintptr)
	setExpanded                              func(uintptr, bool)
	setHasPopup                              func(uintptr, popupKind)
	setToggled                               func(uintptr, uint8)
	setNumeric                               func(uintptr, float64)
	setMinNumeric                            func(uintptr, float64)
	setMaxNumeric                            func(uintptr, float64)
	setLevel                                 func(uintptr, uintptr)
	setSizeOfSet                             func(uintptr, uintptr)
	setPosition                              func(uintptr, uintptr)

	setTextSelection      func(uintptr, textSelection)
	setPreviousOnLine     func(uintptr, uint64)
	setNextOnLine         func(uintptr, uint64)
	setCharacterLengths   func(uintptr, uintptr, *uint8)
	setWordStarts         func(uintptr, uintptr, *uint8)
	setTextDirection      func(uintptr, uint8)
	setCharacterPositions func(uintptr, uintptr, *float32)
	setCharacterWidths    func(uintptr, uintptr, *float32)

	treeNew           func(uint64) uintptr
	updateNew         func(uintptr, uint64) uintptr
	updatePush        func(uintptr, uint64, uintptr)
	updateSetTree     func(uintptr, uintptr)
	actionRequestFree func(*nativeActionRequest)
}

// affine has the layout of accesskit_affine's double[6].
type affine struct{ scaleX, shearY, shearX, scaleY, translateX, translateY float64 }

type symbolBinding struct {
	name string
	fn   any
}

func (p *procedures) table() []symbolBinding {
	return []symbolBinding{
		{"accesskit_node_new", &p.nodeNew},
		{"accesskit_node_add_action", &p.addAction},
		{"accesskit_node_set_children", &p.setChildren},
		{"accesskit_node_set_active_descendant", &p.setActiveDescendant},
		{"accesskit_node_set_labelled_by", &p.setLabelledBy},
		{"accesskit_node_set_described_by", &p.setDescribedBy},
		{"accesskit_node_set_row_count", &p.setRowCount},
		{"accesskit_node_set_column_count", &p.setColumnCount},
		{"accesskit_node_set_row_index", &p.setRowIndex},
		{"accesskit_node_set_column_index", &p.setColumnIndex},
		{"accesskit_node_set_bounds", &p.setBounds},
		{"accesskit_node_set_transform", &p.setTransform},
		{"accesskit_node_set_label_with_length", &p.setLabel},
		{"accesskit_node_set_description_with_length", &p.setDescription},
		{"accesskit_node_set_value_with_length", &p.setValue},
		{"accesskit_node_set_placeholder_with_length", &p.setPlaceholder},
		{"accesskit_node_set_disabled", &p.setDisabled},
		{"accesskit_node_set_busy", &p.setBusy},
		{"accesskit_node_set_read_only", &p.setReadOnly},
		{"accesskit_node_set_modal", &p.setModal},
		{"accesskit_node_set_required", &p.setRequired},
		{"accesskit_node_set_invalid", &p.setInvalid},
		{"accesskit_node_set_live", &p.setLive},
		{"accesskit_node_set_live_atomic", &p.setLiveAtomic},
		{"accesskit_node_set_orientation", &p.setOrientation},
		{"accesskit_node_set_sort_direction", &p.setSortDirection},
		{"accesskit_node_set_selected", &p.setSelected},
		{"accesskit_node_set_multiselectable", &p.setMultiselectable},
		{"accesskit_node_set_expanded", &p.setExpanded},
		{"accesskit_node_set_has_popup", &p.setHasPopup},
		{"accesskit_node_set_toggled", &p.setToggled},
		{"accesskit_node_set_numeric_value", &p.setNumeric},
		{"accesskit_node_set_min_numeric_value", &p.setMinNumeric},
		{"accesskit_node_set_max_numeric_value", &p.setMaxNumeric},
		{"accesskit_node_set_level", &p.setLevel},
		{"accesskit_node_set_size_of_set", &p.setSizeOfSet},
		{"accesskit_node_set_position_in_set", &p.setPosition},
		{"accesskit_node_set_text_selection", &p.setTextSelection},
		{"accesskit_node_set_previous_on_line", &p.setPreviousOnLine},
		{"accesskit_node_set_next_on_line", &p.setNextOnLine},
		{"accesskit_node_set_character_lengths", &p.setCharacterLengths},
		{"accesskit_node_set_word_starts", &p.setWordStarts},
		{"accesskit_node_set_text_direction", &p.setTextDirection},
		{"accesskit_node_set_character_positions", &p.setCharacterPositions},
		{"accesskit_node_set_character_widths", &p.setCharacterWidths},
		{"accesskit_tree_info_new", &p.treeNew},
		{"accesskit_tree_update_with_capacity_and_focus", &p.updateNew},
		{"accesskit_tree_update_push_node", &p.updatePush},
		{"accesskit_tree_update_set_tree_info", &p.updateSetTree},
		{"accesskit_action_request_free", &p.actionRequestFree},
	}
}

func (p *procedures) minimalUpdate() uintptr {
	return p.makeUpdate(treeUpdate{
		root:  rootID,
		focus: rootID,
		nodes: []node{{id: rootID, role: roleWindow}},
	}, 1)
}

// makeUpdate returns a native tree update. The adapter takes ownership of it;
// the update owns the tree info and each node pushed onto it.
func (p *procedures) makeUpdate(update treeUpdate, scale float64) uintptr {
	out := p.updateNew(uintptr(len(update.nodes)), update.focus)
	if out == 0 {
		return 0
	}
	if update.root != 0 {
		p.updateSetTree(out, p.treeNew(update.root))
	}
	for _, n := range update.nodes {
		native := p.makeNode(n)
		// The macOS adapter expects physical pixels, while ambi lays out in
		// logical points. Scale once at the root, including text geometry.
		if n.id == rootID && scale != 1 {
			p.setTransform(native, affine{scaleX: scale, scaleY: scale})
		}
		p.updatePush(out, n.id, native)
	}
	return out
}

func (p *procedures) makeNode(n node) uintptr {
	published := n.role
	// The pinned macOS adapter lacks AXRows on both Table and TreeGrid (which
	// it exports as AXTable). Keep collection semantics in the mapper so
	// actions, coordinates and row focus survive this workaround.
	if runtime.GOOS == "darwin" && isTableCollectionRole(published) {
		published = roleGroup
	}
	// The macOS adapter only enumerates selected items for a list box and
	// skips unfocused generic containers. A GridView therefore exposes its
	// tiles directly while retaining their focus, actions, and coordinates.
	if runtime.GOOS == "darwin" && n.gridView {
		switch published {
		case roleGrid:
			published = roleListBox
		case roleRow:
			published = roleGenericContainer
		case roleGridCell:
			published = roleListItem
		}
	}
	native := p.nodeNew(published)
	p.setBounds(native, n.bounds)
	if n.shift != [2]float64{} {
		// Below the root's scale: the shift is in logical points (ADR-096).
		p.setTransform(native, affine{scaleX: 1, scaleY: 1, translateX: n.shift[0], translateY: n.shift[1]})
	}
	for _, a := range n.actions {
		p.addAction(native, a)
	}
	if len(n.children) != 0 {
		p.setChildren(native, uintptr(len(n.children)), unsafe.SliceData(n.children))
	}
	if n.activeDescendant != 0 {
		p.setActiveDescendant(native, n.activeDescendant)
	}
	if len(n.labelledBy) != 0 {
		p.setLabelledBy(native, uintptr(len(n.labelledBy)), unsafe.SliceData(n.labelledBy))
	}
	// Note: accesskit-c 0.23.2 consumer does not derive description() from described_by,
	// so described_by is attached structurally and never suppresses node.description.
	if len(n.describedBy) != 0 {
		p.setDescribedBy(native, uintptr(len(n.describedBy)), unsafe.SliceData(n.describedBy))
	}
	if t := n.table; t != nil {
		if t.rowCount != nil {
			p.setRowCount(native, uintptr(*t.rowCount))
		}
		if t.columnCount != nil {
			p.setColumnCount(native, uintptr(*t.columnCount))
		}
		if t.rowIndex != nil {
			p.setRowIndex(native, uintptr(*t.rowIndex))
		}
		if t.columnIndex != nil {
			p.setColumnIndex(native, uintptr(*t.columnIndex))
		}
	}
	if n.label != "" {
		p.setLabel(native, unsafe.StringData(n.label), uintptr(len(n.label)))
	}
	if n.description != "" {
		p.setDescription(native, unsafe.StringData(n.description), uintptr(len(n.description)))
	}
	if n.value != "" || n.text != nil || n.hasEditorValue {
		p.setValue(native, unsafe.StringData(n.value), uintptr(len(n.value)))
	}
	if n.placeholder != "" {
		p.setPlaceholder(native, unsafe.StringData(n.placeholder), uintptr(len(n.placeholder)))
	}
	if n.disabled {
		p.setDisabled(native)
	}
	if n.busy {
		p.setBusy(native)
	}
	if n.readOnly {
		p.setReadOnly(native)
	}
	if n.modal {
		p.setModal(native)
	}
	if n.required {
		p.setRequired(native)
	}
	if n.invalid {
		p.setInvalid(native, invalidTrue)
	}
	if n.live != nil {
		p.setLive(native, *n.live)
	}
	if n.liveAtomic {
		p.setLiveAtomic(native)
	}
	if n.orientation != nil {
		p.setOrientation(native, *n.orientation)
	}
	if n.sortDirection != nil {
		p.setSortDirection(native, *n.sortDirection)
	}
	if n.selected != nil {
		p.setSelected(native, *n.selected)
	}
	if n.multiselectable {
		p.setMultiselectable(native)
	}
	if n.expanded != nil {
		p.setExpanded(native, *n.expanded)
	}
	if n.hasPopup != nil {
		p.setHasPopup(native, *n.hasPopup)
	}
	if n.toggled != nil {
		p.setToggled(native, *n.toggled)
	}
	if n.numericValue != nil {
		p.setNumeric(native, *n.numericValue)
	}
	if n.minNumericValue != nil {
		p.setMinNumeric(native, *n.minNumericValue)
	}
	if n.maxNumericValue != nil {
		p.setMaxNumeric(native, *n.maxNumericValue)
	}
	if n.level > 0 {
		// AccessKit's level is zero-based; AXNode.Level is one-based (0 means unset).
		p.setLevel(native, uintptr(n.level-1))
	}
	if n.setSize != nil {
		p.setSizeOfSet(native, uintptr(*n.setSize))
	}
	if n.positionInSet != nil {
		p.setPosition(native, uintptr(*n.positionInSet))
	}
	if n.selection != nil {
		p.setTextSelection(native, *n.selection)
	}
	if n.text != nil {
		p.setTextRun(native, n.text)
	}
	return native
}

func (p *procedures) setTextRun(native uintptr, run *textRun) {
	const leftToRight, rightToLeft uint8 = 0, 1
	direction := leftToRight
	if run.rightToLeft {
		direction = rightToLeft
	}
	p.setTextDirection(native, direction)
	if len(run.lengths) != 0 {
		p.setCharacterLengths(native, uintptr(len(run.lengths)), unsafe.SliceData(run.lengths))
	}
	if len(run.words) != 0 {
		p.setWordStarts(native, uintptr(len(run.words)), unsafe.SliceData(run.words))
	}
	if len(run.positions) != 0 {
		p.setCharacterPositions(native, uintptr(len(run.positions)), unsafe.SliceData(run.positions))
		p.setCharacterWidths(native, uintptr(len(run.widths)), unsafe.SliceData(run.widths))
	}
	if run.previous != 0 {
		p.setPreviousOnLine(native, run.previous)
	}
	if run.next != 0 {
		p.setNextOnLine(native, run.next)
	}
}

func bindSymbol(handle uintptr, binding symbolBinding) error {
	address, err := librarySymbol(handle, binding.name)
	if err != nil {
		return err
	}
	purego.RegisterFunc(binding.fn, address)
	return nil
}
