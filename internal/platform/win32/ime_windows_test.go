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
}

func (h *sessionResultHandler) TextInputSessionActive(key uint64) bool { return h.activeKey == key }
func (h *sessionResultHandler) IMECommit(ev platform.IMECommitEvent) {
	h.commits = append(h.commits, ev)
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
	h.activeKey = 99
	if w.imeResult("stale", false, "", 0) || len(h.commits) != 1 {
		t.Fatalf("inactive FieldKey delivered stale commit: %+v", h.commits)
	}
}
