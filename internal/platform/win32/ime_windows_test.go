//go:build windows

package win32

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type resultHandler struct {
	platform.Handler
	focus    string
	onCommit func(platform.IMECommitEvent)
}

func (h resultHandler) IMECommit(ev platform.IMECommitEvent) { h.onCommit(ev) }
func (h resultHandler) TextInputFocused(id string) bool      { return h.focus == id }

type sessionResultHandler struct {
	platform.Handler
	activeKey uint64
	commits   []platform.IMECommitEvent
	preedits  []platform.PreeditEvent
	onPreedit func(platform.PreeditEvent)
}

func (h *sessionResultHandler) TextInputSessionActive(key uint64) bool { return h.activeKey == key }
func (h *sessionResultHandler) IMECommit(ev platform.IMECommitEvent) {
	h.commits = append(h.commits, ev)
}
func (h *sessionResultHandler) Preedit(ev platform.PreeditEvent) {
	h.preedits = append(h.preedits, ev)
	if h.onPreedit != nil {
		h.onPreedit(ev)
	}
}

func TestIMEResultRechecksTarget(t *testing.T) {
	for _, change := range []string{"same", "switch", "back", "pending", "disable", "close"} {
		t.Run(change, func(t *testing.T) {
			w := &window{ime: imeState{enabled: true, focused: true, field: true, id: "a"}}
			h := &resultHandler{focus: "a"}
			w.h = h
			h.onCommit = func(platform.IMECommitEvent) {
				switch change {
				case "same":
					w.SetTextInput(&platform.TextInput{ID: "a", Text: "字"})
				case "switch", "back":
					w.SetTextInput(&platform.TextInput{ID: "b"})
					if change == "back" {
						w.SetTextInput(&platform.TextInput{ID: "a"})
					}
				case "pending":
					h.focus = "b"
				case "disable":
					w.ime.enabled = false
				case "close":
					w.closed = true
				}
			}
			if got := w.imeResult("字", false, "", 0); got != (change == "same") {
				t.Fatalf("continue after IMECommit = %v", got)
			}
		})
	}
}

func TestIMEResultSimultaneousNextPreeditAndSessionHandler(t *testing.T) {
	h := &sessionResultHandler{activeKey: 42}
	w := &window{
		h: h,
		ime: imeState{
			enabled:  true,
			focused:  true,
			field:    true,
			fieldKey: 42,
			preedit:  "old",
		},
	}
	if !w.imeResult("今日", true, "は", len("は")) {
		t.Fatal("active FieldKey session should remain current")
	}
	if len(h.commits) != 1 || h.commits[0].Text != "今日" || !h.commits[0].HasNextPreedit ||
		!reflect.DeepEqual(h.commits[0].NextPreedit, platform.PreeditEvent{Text: "は", SelStart: 3, SelEnd: 3, HasSelection: true}) ||
		w.ime.preedit != "は" {
		t.Fatalf("commits=%+v preedit=%q", h.commits, w.ime.preedit)
	}
	// Inactive session rejects both result and pure-preedit paths silently (no Preedit("") echo to new field, P1-4).
	h.activeKey = 99
	if w.imeResult("stale", false, "", 0) || len(h.commits) != 1 || len(h.preedits) != 0 || w.ime.preedit != "" {
		t.Fatalf("inactive FieldKey leaked commit or preedit: commits=%+v preedits=%+v rem=%q", h.commits, h.preedits, w.ime.preedit)
	}
	w.ime.preedit = "stale"
	if w.applyIMEComposition(false, "", true, "next", 4) || len(h.preedits) != 0 || w.ime.preedit != "" {
		t.Fatalf("inactive FieldKey leaked pure preedit: preedits=%+v rem=%q", h.preedits, w.ime.preedit)
	}
}

func TestWin32SetTextInputResetSeqSilentAndReentrantGuard(t *testing.T) {
	h := &sessionResultHandler{activeKey: 42}
	w := &window{
		h: h,
		ime: imeState{
			enabled:  true,
			focused:  true,
			field:    true,
			fieldKey: 42,
			preedit:  "拼",
		},
	}

	// 1. Same-session CompositionResetSeq bump bumps generation and drops silently (zero Preedit echo, P1-2).
	gen0 := w.ime.generation
	w.SetTextInput(&platform.TextInput{FieldKey: 42, CompositionResetSeq: 1})
	if w.ime.generation != gen0+1 || w.ime.preedit != "" || len(h.preedits) != 0 || w.ime.resetSeq != 1 {
		t.Fatalf("same-session resetSeq failed: gen=%d->%d preedit=%q callbacks=%+v resetSeq=%d",
			gen0, w.ime.generation, w.ime.preedit, h.preedits, w.ime.resetSeq)
	}

	// 2. Cross-session switch with reentrant SetTextInput inside Preedit("") must not clobber newer session (P1-4).
	w.ime.preedit = "旧"
	reentered := false
	h.onPreedit = func(platform.PreeditEvent) {
		if reentered {
			return
		}
		reentered = true
		w.SetTextInput(&platform.TextInput{FieldKey: 99})
	}
	w.SetTextInput(&platform.TextInput{FieldKey: 55})
	if !reentered || w.ime.fieldKey != 99 {
		t.Fatalf("reentrant SetTextInput clobbered: reentered=%v fieldKey=%d", reentered, w.ime.fieldKey)
	}
}
