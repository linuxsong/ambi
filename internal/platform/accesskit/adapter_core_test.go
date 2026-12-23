//go:build (darwin && !ios && arm64) || (windows && (amd64 || arm64)) || (linux && !android && (amd64 || arm64))

package accesskit

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestNativeLeaseLifecycle(t *testing.T) {
	t.Run("zero-value-safe", func(t *testing.T) {
		var l nativeLease
		if l.leaseBusy() {
			t.Fatal("zero lease reported busy")
		}
		l.leaseLeave(false, func(uintptr) { t.Fatal("unexpected free") }, func(uintptr) { t.Fatal("unexpected delete") })
		if got := l.leaseClose(1, false, func(uintptr) { t.Fatal("unexpected free") }, func(uintptr) { t.Fatal("unexpected delete") }); got != 0 {
			t.Fatalf("zero leaseClose = %#x, want 0", got)
		}
		l.leaseTryDeleteToken(false, func(uintptr) { t.Fatal("unexpected delete") })
	})

	t.Run("idle-close-frees-before-delete-and-is-idempotent", func(t *testing.T) {
		var events []string
		var l nativeLease
		l.leaseOpen(0x11)
		got := l.leaseClose(0x22, false,
			func(h uintptr) {
				if h != 0x11 {
					t.Errorf("free handle = %#x, want 0x11", h)
				}
				events = append(events, "free")
			},
			func(tok uintptr) {
				if tok != 0x22 {
					t.Errorf("delete token = %#x, want 0x22", tok)
				}
				events = append(events, "delete")
			},
		)
		if got != 0x11 || l.handle != 0 || !slices.Equal(events, []string{"free", "delete"}) {
			t.Fatalf("got=%#x handle=%#x events=%v", got, l.handle, events)
		}
		if again := l.leaseClose(0x22, false, func(uintptr) { events = append(events, "free2") }, func(uintptr) { events = append(events, "del2") }); again != 0 {
			t.Fatalf("duplicate close = %#x, want 0", again)
		}
		if len(events) != 2 {
			t.Fatalf("duplicate close ran callbacks: %v", events)
		}
	})

	t.Run("nested-close-defers-until-depth-zero", func(t *testing.T) {
		var events []string
		var l nativeLease
		l.leaseOpen(0x31)
		l.leaseEnter()
		l.leaseEnter()
		if !l.leaseBusy() {
			t.Fatal("expected busy at depth 2")
		}
		l.leaseClose(0x32, false,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		if l.handle != 0 || len(events) != 0 {
			t.Fatalf("close freed early: handle=%#x events=%v", l.handle, events)
		}
		l.leaseLeave(false,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		if !l.leaseBusy() || len(events) != 0 {
			t.Fatalf("inner leave freed early: busy=%v events=%v", l.leaseBusy(), events)
		}
		l.leaseLeave(false,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		if l.leaseBusy() || !slices.Equal(events, []string{"free", "delete"}) {
			t.Fatalf("outer leave mismatch: busy=%v events=%v", l.leaseBusy(), events)
		}
	})

	t.Run("deferDeleteToken-retains-token-past-depth-zero-and-idle-close", func(t *testing.T) {
		var events []string
		var l nativeLease
		l.leaseOpen(0x41)
		l.leaseEnter()
		l.leaseClose(0x42, true,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		l.leaseLeave(true,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		if !slices.Equal(events, []string{"free"}) {
			t.Fatalf("after leave with deferDeleteToken=true: events=%v, want [free]", events)
		}
		l.leaseTryDeleteToken(true, func(uintptr) { events = append(events, "delete") })
		if len(events) != 1 {
			t.Fatalf("tryDeleteToken deleted while still deferred: %v", events)
		}
		l.leaseTryDeleteToken(false, func(tok uintptr) {
			if tok != 0x42 {
				t.Errorf("deferred token = %#x, want 0x42", tok)
			}
			events = append(events, "delete")
		})
		if !slices.Equal(events, []string{"free", "delete"}) {
			t.Fatalf("after tryDeleteToken(false): events=%v, want [free delete]", events)
		}

		// Idle close with deferDeleteToken=true frees immediately and retains token.
		events = nil
		l.leaseOpen(0x51)
		l.leaseClose(0x52, true,
			func(uintptr) { events = append(events, "free") },
			func(uintptr) { events = append(events, "delete") },
		)
		if !slices.Equal(events, []string{"free"}) {
			t.Fatalf("idle close with deferDeleteToken=true: events=%v, want [free]", events)
		}
		l.leaseTryDeleteToken(false, func(tok uintptr) {
			if tok != 0x52 {
				t.Errorf("idle deferred token = %#x, want 0x52", tok)
			}
			events = append(events, "delete")
		})
		if !slices.Equal(events, []string{"free", "delete"}) {
			t.Fatalf("after idle tryDeleteToken(false): events=%v, want [free delete]", events)
		}
	})
}

type corePerformHandler struct {
	platform.Handler
	textState platform.TextState
	textOK    bool
	setID     string
	setVal    string
	selAnchor int
	selCaret  int
	selCalls  int
	repStart  int
	repEnd    int
	repText   string
	repCalls  int
	actID     string
	actName   string
}

func (h *corePerformHandler) AXAction(id, name string) {
	h.actID, h.actName = id, name
}

func (h *corePerformHandler) AXSetValue(id, value string) {
	h.setID, h.setVal = id, value
}

func (h *corePerformHandler) AXTextTarget(string) bool { return true }

func (h *corePerformHandler) TextState() (platform.TextState, bool) {
	return h.textState, h.textOK
}

func (h *corePerformHandler) SelectText(anchor, caret int) {
	h.selCalls++
	h.selAnchor, h.selCaret = anchor, caret
}

func (h *corePerformHandler) ReplaceText(start, end int, text string) {
	h.repCalls++
	h.repStart, h.repEnd, h.repText = start, end, text
}

func TestPerformOperation(t *testing.T) {
	btn := &platform.AXNode{ID: "btn", Role: "button", Actions: []string{"press"}, Checked: -1}
	field := &platform.AXNode{ID: "tf", Role: "textfield", Value: "hello", Actions: []string{"set_value"}, Checked: -1}
	root := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn, field}}

	var m mapper
	m.update(root, nil)
	btnID := m.byKey[nodeKey{id: "btn"}].node.id
	tfID := m.byKey[nodeKey{id: "tf"}].node.id
	m.editor.field = tfID

	// Nil handler is a safe no-op.
	performOperation(nil, &m, root, operation{target: btnID, source: btn, id: "btn", name: "press"})

	// Non-live action is ignored.
	h := &corePerformHandler{}
	performOperation(h, &m, root, operation{target: 9999, source: btn, id: "btn", name: "press"})
	if h.actName != "" {
		t.Fatalf("stale action ran: %q", h.actName)
	}

	// Default AXAction.
	performOperation(h, &m, root, operation{target: btnID, source: btn, id: "btn", name: "press"})
	if h.actID != "btn" || h.actName != "press" {
		t.Fatalf("AXAction = (%q, %q), want (btn, press)", h.actID, h.actName)
	}

	// set_value dispatches when handler implements AXValueHandler.
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "set_value", value: "world"})
	if h.setID != "tf" || h.setVal != "world" {
		t.Fatalf("AXSetValue = (%q, %q), want (tf, world)", h.setID, h.setVal)
	}

	// select_text: blocked when !ok, MarkStart >= 0, or Text mismatch.
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "select_text", text: "hello", anchor: 1, caret: 3})
	h.textOK = true
	h.textState = platform.TextState{Text: "hello", MarkStart: 0}
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "select_text", text: "hello", anchor: 1, caret: 3})
	h.textState = platform.TextState{Text: "other", MarkStart: -1}
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "select_text", text: "hello", anchor: 1, caret: 3})
	if h.selCalls != 0 {
		t.Fatalf("unexpected SelectText calls: %d", h.selCalls)
	}
	h.textState = platform.TextState{Text: "hello", MarkStart: -1, SelStart: 1, SelEnd: 4}
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "select_text", text: "hello", anchor: 1, caret: 3})
	if h.selCalls != 1 || h.selAnchor != 1 || h.selCaret != 3 {
		t.Fatalf("SelectText = calls:%d (%d,%d), want 1 (1,3)", h.selCalls, h.selAnchor, h.selCaret)
	}

	// replace_text dispatches with current selection when uncommitted mark is absent.
	performOperation(h, &m, root, operation{target: tfID, source: field, id: "tf", name: "replace_text", value: "X"})
	if h.repCalls != 1 || h.repStart != 1 || h.repEnd != 4 || h.repText != "X" {
		t.Fatalf("ReplaceText = calls:%d (%d,%d,%q), want 1 (1,4,X)", h.repCalls, h.repStart, h.repEnd, h.repText)
	}
}
