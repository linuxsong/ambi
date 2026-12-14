//go:build !wasm && !android && !ios

package accesskit

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type queuedActionHandler struct {
	textLinesTestHandler
	selected [][2]int
	actions  []string
	posted   []func()
}

func (h *queuedActionHandler) SelectText(anchor, caret int) {
	h.selected = append(h.selected, [2]int{anchor, caret})
}

func (h *queuedActionHandler) AXAction(id, action string) {
	h.actions = append(h.actions, id+":"+action)
}

func (h *queuedActionHandler) post(f func()) { h.posted = append(h.posted, f) }

func (h *queuedActionHandler) drain() {
	q := h.posted
	h.posted = nil
	for _, f := range q {
		f()
	}
}

// Exercise the native request copy, publication and Post boundary on each OS.
// A stable run moves from byte 3 to 5 without changing its opaque position.
func testQueuedActions(t *testing.T, h *queuedActionHandler, m *mapper, publish func(*platform.AXNode), send func(*nativeActionRequest)) {
	t.Helper()
	item := func(selected bool) *platform.AXNode {
		return &platform.AXNode{ID: "item", Role: "row", Selected: selected, Actions: []string{"select", "deselect"}}
	}
	show := func(selected bool, ids ...uint64) {
		h.text = stableLineSnapshot(ids...)
		h.textData = platform.TextState{Text: h.text.Text, MarkStart: -1}
		publish(windowTree(editField("doc", true), item(selected)))
	}
	show(false, 1, 2, 3)
	p := m.editor.position(3)
	selectText := func() {
		send(&nativeActionRequest{action: actionSetTextSelection, target: m.editor.field,
			data: nativeOptionalActionData{hasValue: true, value: nativeActionData{tag: actionDataSetTextSelection,
				payload: [4]uint64{p.node, uint64(p.index), p.node, uint64(p.index)}}}})
	}
	click := func() { send(&nativeActionRequest{action: actionClick, target: m.id("item")}) }
	selectText()
	click()
	if len(h.posted) != 2 || len(h.actions)+len(h.selected) != 0 {
		t.Fatal("native callbacks must queue both actions")
	}
	show(true, 1, 4, 2, 3)
	if m.editor.position(5) != p {
		t.Fatal("expected a stable TextRun ID across insertion")
	}
	h.drain()
	if len(h.selected) != 0 || !slices.Equal(h.actions, []string{"item:select"}) {
		t.Fatalf("stale selection or reversed click: %v %v", h.selected, h.actions)
	}
	click()
	selectText()
	// Same bytes, different stable line order: use the request's offset
	// even though looking up the position again would now return 3.
	show(false, 1, 2, 4, 3)
	if m.editor.position(3) != p {
		t.Fatal("expected the run to move back to byte 3")
	}
	h.drain()
	if !slices.Equal(h.selected, [][2]int{{5, 5}}) || !slices.Equal(h.actions, []string{"item:select", "item:deselect"}) {
		t.Fatalf("current selection or deselect lost: %v %v", h.selected, h.actions)
	}
	click()
	selectText()
	publish(windowTree())
	show(false, 1, 4, 2, 3)
	h.drain()
	if len(h.actions) != 2 || len(h.selected) != 1 {
		t.Fatal("queued actions reached replacement controls with the same IDs")
	}
	click()
	replacement := item(false)
	replacement.Role = "treeitem"
	publish(windowTree(replacement))
	h.drain()
	if len(h.actions) != 2 {
		t.Fatal("queued click reached a different control role")
	}
}

func TestActionSnapshotRetainsOriginalByteLengths(t *testing.T) {
	var m mapper
	var published atomic.Pointer[actionSnapshot]
	field := editField("doc", false)
	field.Secure = true
	root := windowTree(field)
	install := func(text string) {
		m.updateSnapshot(root, platform.AccessibleText{ID: "doc", Text: text, Lines: []platform.TextLine{fixtureTextLine(text)}})
		m.publishActions(&published)
	}
	install("猫a")
	req := actionRequest{snapshot: published.Load(), action: actionSetTextSelection, target: m.editor.field,
		selection: &textSelection{anchor: m.editor.position(4), focus: m.editor.position(3)}}
	install("a猫")
	op, ok := m.action(req)
	if !ok || op.anchor != 4 || op.caret != 3 || op.text != "猫a" {
		t.Fatalf("queued password selection lost the original lengths or direction: %+v", op)
	}
	req.selection.focus.index = 3
	if _, ok := m.action(req); ok {
		t.Fatal("accepted a character outside the captured run")
	}
}

func TestActionSnapshotChecksStagedTree(t *testing.T) {
	var m mapper
	var published atomic.Pointer[actionSnapshot]
	button := &platform.AXNode{ID: "save", Role: "button", Actions: []string{"press"}}
	root := windowTree(button)
	m.update(root, nil)
	m.publishActions(&published)
	req := actionRequest{action: actionClick, target: m.id("save"), snapshot: published.Load()}
	op, ok := m.action(req)
	if !ok || !m.liveAction(op, windowTree(button), nil) {
		t.Fatal("a shared button must remain live")
	}
	if m.liveAction(op, windowTree(), nil) || m.liveAction(op, nil, nil) {
		t.Fatal("a retired button remained actionable before the next native update")
	}
	m.update(windowTree(), nil)
	m.update(root, nil)
	req.target = m.id("save")
	if _, ok := m.action(req); ok {
		t.Fatal("an old snapshot accepted a new numeric ID")
	}
}
