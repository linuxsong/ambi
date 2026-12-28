//go:build !wasm && !android && !ios

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

func stubCommonProcedures(p *procedures) {
	p.nodeNew = func(role) uintptr { return 0x7003 }
	p.addAction = func(uintptr, action) {}
	p.setActiveDescendant = func(uintptr, uint64) {}
	p.setLabelledBy = func(uintptr, uintptr, *uint64) {}
	p.setDescribedBy = func(uintptr, uintptr, *uint64) {}
	p.setRowCount = func(uintptr, uintptr) {}
	p.setRowIndex = func(uintptr, uintptr) {}
	p.setColumnIndex = func(uintptr, uintptr) {}
	p.setColumnCount = func(uintptr, uintptr) {}
	p.setChildren = func(uintptr, uintptr, *uint64) {}
	p.setBounds = func(uintptr, rect) {}
	p.setTransform = func(uintptr, affine) {}
	p.setLabel = func(uintptr, *byte, uintptr) {}
	p.setDescription = func(uintptr, *byte, uintptr) {}
	p.setValue = func(uintptr, *byte, uintptr) {}
	p.setPlaceholder = func(uintptr, *byte, uintptr) {}
	p.setDisabled = func(uintptr) {}
	p.setBusy = func(uintptr) {}
	p.setReadOnly = func(uintptr) {}
	p.setModal = func(uintptr) {}
	p.setRequired = func(uintptr) {}
	p.setInvalid = func(uintptr, invalidKind) {}
	p.setLive = func(uintptr, live) {}
	p.setOrientation = func(uintptr, orientation) {}
	p.setSortDirection = func(uintptr, sortDirection) {}
	p.setSelected = func(uintptr, bool) {}
	p.setMultiselectable = func(uintptr) {}
	p.setExpanded = func(uintptr, bool) {}
	p.setHasPopup = func(uintptr, popupKind) {}
	p.setToggled = func(uintptr, uint8) {}
	p.setNumeric = func(uintptr, float64) {}
	p.setMinNumeric = func(uintptr, float64) {}
	p.setMaxNumeric = func(uintptr, float64) {}
	p.setLevel = func(uintptr, uintptr) {}
	p.setSizeOfSet = func(uintptr, uintptr) {}
	p.setPosition = func(uintptr, uintptr) {}
	p.setTextSelection = func(uintptr, textSelection) {}
	p.setPreviousOnLine = func(uintptr, uint64) {}
	p.setNextOnLine = func(uintptr, uint64) {}
	p.setCharacterLengths = func(uintptr, uintptr, *uint8) {}
	p.setWordStarts = func(uintptr, uintptr, *uint8) {}
	p.setTextDirection = func(uintptr, uint8) {}
	p.setCharacterPositions = func(uintptr, uintptr, *float32) {}
	p.setCharacterWidths = func(uintptr, uintptr, *float32) {}
	p.treeNew = func(uint64) uintptr { return 0x7002 }
	p.updateNew = func(uintptr, uint64) uintptr { return 0x7001 }
	p.updatePush = func(uintptr, uint64, uintptr) {}
	p.updateSetTree = func(uintptr, uintptr) {}
	p.actionRequestFree = func(*nativeActionRequest) {}
}

type textLinesTestHandler struct {
	platform.Handler
	text          platform.AccessibleText
	unfocused     platform.UnfocusedText
	textData      platform.TextState
	onTextLines   func(string)
	onUnfocusedTL func(string)
}

func (h *textLinesTestHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if h.onTextLines != nil {
		h.onTextLines(id)
	}
	if h.text.ID == id && id != "" {
		return h.text, true
	}
	return platform.AccessibleText{}, false
}

func (h *textLinesTestHandler) UnfocusedTextLines(id string, _ platform.UnfocusedText) (platform.UnfocusedText, bool) {
	if h.onUnfocusedTL != nil {
		h.onUnfocusedTL(id)
	}
	if id != "" && h.unfocused.Text != "" {
		return h.unfocused, true
	}
	return platform.UnfocusedText{}, false
}

func (h *textLinesTestHandler) AXTextTarget(id string) bool {
	return id != "" && (h.text.ID == id || h.unfocused.Text != "")
}

func (h *textLinesTestHandler) TextState() (platform.TextState, bool) {
	if h.text.ID == "" {
		return platform.TextState{}, false
	}
	return h.textData, true
}
