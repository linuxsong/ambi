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
	activeKey          uint64
	sessionActiveCalls int
	onSessionActive    func(uint64) bool
	commits            []platform.IMECommitEvent
	preedits           []platform.PreeditEvent
	onCommit           func(platform.IMECommitEvent)
	onPreedit          func(platform.PreeditEvent)
}

func (h *sessionResultHandler) TextInputSessionActive(key uint64) bool {
	h.sessionActiveCalls++
	if h.onSessionActive != nil {
		return h.onSessionActive(key)
	}
	return h.activeKey == key
}
func (h *sessionResultHandler) IMECommit(ev platform.IMECommitEvent) {
	h.commits = append(h.commits, ev)
	if h.onCommit != nil {
		h.onCommit(ev)
	}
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

func TestWin32CommitCompositionFallbackAndSessionReset(t *testing.T) {
	// 1. commitComposition fallback drops silently when TextInputSessionActive returns false (P1-2).
	h := &sessionResultHandler{activeKey: 99}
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
	w.commitComposition()
	if len(h.commits) != 0 || len(h.preedits) != 0 || w.ime.preedit != "" {
		t.Fatalf("inactive session leaked commitComposition fallback: commits=%+v preedits=%+v rem=%q",
			h.commits, h.preedits, w.ime.preedit)
	}

	// 2. commitComposition fallback reentering SetTextInput(FieldKey: 2) must not mark stale (P1-2).
	h2 := &sessionResultHandler{activeKey: 1}
	w2 := &window{
		h: h2,
		ime: imeState{
			enabled:  true,
			focused:  true,
			field:    true,
			fieldKey: 1,
			preedit:  "词",
		},
	}
	h2.onCommit = func(platform.IMECommitEvent) {
		h2.activeKey = 2
		w2.SetTextInput(&platform.TextInput{FieldKey: 2})
	}
	w2.commitComposition()
	if len(h2.commits) != 1 || h2.commits[0].Text != "词" || w2.ime.stale || w2.ime.fieldKey != 2 {
		t.Fatalf("reentrant fallback commit clobbered new field: commits=%+v stale=%v fieldKey=%d",
			h2.commits, w2.ime.stale, w2.ime.fieldKey)
	}

	// 3. Cross-session SetTextInput drops silently when previous session is already inactive (P1-5).
	h3 := &sessionResultHandler{activeKey: 55}
	w3 := &window{
		h: h3,
		ime: imeState{
			enabled:  true,
			focused:  true,
			field:    true,
			fieldKey: 42,
			preedit:  "旧",
		},
	}
	w3.SetTextInput(&platform.TextInput{FieldKey: 55})
	if len(h3.preedits) != 0 || w3.ime.preedit != "" || w3.ime.fieldKey != 55 {
		t.Fatalf("inactive cross-session SetTextInput echoed Preedit: preedits=%+v rem=%q fieldKey=%d",
			h3.preedits, w3.ime.preedit, w3.ime.fieldKey)
	}
}

func TestWin32R3DropSilentReentrancyAndCommitSeqFallback(t *testing.T) {
	// 1. P1-2: dropCompositionSilent clears local preedit before CPS_CANCEL so a
	//    synchronous WM_IME_ENDCOMPOSITION neither echoes Preedit("") for an active
	//    session nor recurses for an inactive session.
	for _, activeKey := range []uint64{42, 99} {
		h := &sessionResultHandler{activeKey: activeKey}
		w := &window{
			h: h,
			ime: imeState{
				enabled:      true,
				focused:      true,
				field:        true,
				fieldKey:     42,
				started:      true,
				preedit:      "拼",
				preeditCaret: len("拼"),
			},
		}
		w.dropCompositionSilentWith(func() {
			w.imeMessage(wmIMEEndComposition, 0, 0)
		})
		if len(h.preedits) != 0 || w.ime.preedit != "" || w.ime.started {
			t.Fatalf("activeKey=%d: synchronous WM_IME_ENDCOMPOSITION leaked preedit or state: preedits=%+v preedit=%q started=%v",
				activeKey, h.preedits, w.ime.preedit, w.ime.started)
		}
	}

	// 2. P1-3: When CPS_COMPLETE synchronously delivers GCS_RESULTSTR + follow-up
	//    GCS_COMPSTR via WM_IME_COMPOSITION, commitComposition must observe the
	//    incremented commitSeq and skip fallback (no duplicate IMECommit, no stale=true).
	h := &sessionResultHandler{activeKey: 7}
	w := &window{
		h: h,
		ime: imeState{
			enabled:      true,
			focused:      true,
			field:        true,
			fieldKey:     7,
			started:      true,
			preedit:      "きょうは",
			preeditCaret: len("きょうは"),
		},
	}
	w.commitCompositionWith(func() {
		w.imeResult("今日", true, "は", len("は"))
	}, w.cancelComposition)
	if len(h.commits) != 1 || h.commits[0].Text != "今日" || !h.commits[0].HasNextPreedit ||
		h.commits[0].NextPreedit.Text != "は" || w.ime.stale || w.ime.preedit != "は" {
		t.Fatalf("CPS_COMPLETE sync follow-up preedit corrupted by fallback: commits=%+v stale=%v preedit=%q",
			h.commits, w.ime.stale, w.ime.preedit)
	}
}

func TestWin32R4DualSeqReentrancyAndEndCompGuards(t *testing.T) {
	// 1. P1: CheckTextInputSession inside SetTextInput reentering same-session
	//    FieldKey 7 (win32SessionKeep, generation unchanged) must win via textInputSeq.
	t.Run("setTextInputReentrantSameSessionWins", func(t *testing.T) {
		h := &sessionResultHandler{activeKey: 7}
		w := &window{
			h: h,
			ime: imeState{
				enabled:  true,
				focused:  true,
				field:    true,
				fieldKey: 7,
			},
		}
		innerTI := &platform.TextInput{FieldKey: 7, CaretX: 80, CaretY: 20, CaretH: 16}
		reentered := false
		h.onSessionActive = func(uint64) bool {
			if reentered {
				return true
			}
			reentered = true
			w.SetTextInput(innerTI)
			return true
		}
		w.SetTextInput(&platform.TextInput{FieldKey: 8, CaretX: 10, CaretY: 10, CaretH: 16})
		h.onSessionActive = nil
		if !reentered || w.ime.fieldKey != 7 || w.ime.spot != spotOf(innerTI) {
			t.Fatalf("same-session reentrant SetTextInput clobbered: reentered=%v fieldKey=%d spot=%+v",
				reentered, w.ime.fieldKey, w.ime.spot)
		}
	})

	// 2. P1: CheckTextInputSession inside SetTextInput reentering FieldKey 9 + preedit "新"
	//    must not have its preedit dropped or fieldKey clobbered by outer SetTextInput(8).
	t.Run("setTextInputReentrantNewFieldPreeditPreserved", func(t *testing.T) {
		h := &sessionResultHandler{activeKey: 7}
		w := &window{
			h: h,
			ime: imeState{
				enabled:  true,
				focused:  true,
				field:    true,
				fieldKey: 7,
				preedit:  "旧",
			},
		}
		reentered := false
		h.onSessionActive = func(uint64) bool {
			if reentered {
				return false
			}
			reentered = true
			h.activeKey = 9
			w.SetTextInput(&platform.TextInput{FieldKey: 9})
			w.ime.preedit = "新"
			w.ime.preeditCaret = len("新")
			return true
		}
		w.SetTextInput(&platform.TextInput{FieldKey: 8})
		h.onSessionActive = nil
		if !reentered || w.ime.fieldKey != 9 || w.ime.preedit != "新" || len(h.preedits) != 0 {
			t.Fatalf("new field clobbered by outer SetTextInput: reentered=%v key=%d preedit=%q preedits=%+v",
				reentered, w.ime.fieldKey, w.ime.preedit, h.preedits)
		}
	})

	// 3. P1: imeTargetCurrent returning false after reentering FieldKey 9 + preedit "新"
	//    must NOT drop the new field's preedit.
	t.Run("imeTargetCurrentReentrantFalsePreservesNewPreedit", func(t *testing.T) {
		h := &sessionResultHandler{activeKey: 7}
		w := &window{
			h: h,
			ime: imeState{
				enabled:  true,
				focused:  true,
				field:    true,
				fieldKey: 7,
				preedit:  "旧",
			},
		}
		reentered := false
		h.onSessionActive = func(uint64) bool {
			if reentered {
				return false
			}
			reentered = true
			h.activeKey = 9
			w.SetTextInput(&platform.TextInput{FieldKey: 9})
			w.ime.preedit = "新"
			w.ime.preeditCaret = len("新")
			return false
		}
		if w.imeTargetCurrent(w.ime.generation) {
			t.Fatal("imeTargetCurrent returned true after reentrant session switch")
		}
		h.onSessionActive = nil
		if w.ime.fieldKey != 9 || w.ime.preedit != "新" {
			t.Fatalf("imeTargetCurrent wiped new field preedit: key=%d preedit=%q", w.ime.fieldKey, w.ime.preedit)
		}
	})

	// 4. P2: wmIMEEndComposition with empty preedit skips CheckTextInputSession.
	t.Run("endCompositionEmptyPreeditSkipsSessionCheck", func(t *testing.T) {
		h := &sessionResultHandler{activeKey: 7}
		w := &window{
			h: h,
			ime: imeState{
				enabled:  true,
				focused:  true,
				field:    true,
				fieldKey: 7,
				started:  true,
			},
		}
		w.imeMessage(wmIMEEndComposition, 0, 0)
		if h.sessionActiveCalls != 0 || w.ime.started {
			t.Fatalf("empty preedit WM_IME_ENDCOMPOSITION queried session: calls=%d started=%v",
				h.sessionActiveCalls, w.ime.started)
		}
	})

	// 5. P2: commitCompositionWith rechecking generation after cancel does not pollute new field's stale.
	t.Run("commitCompositionCancelReentrantSwitchDoesNotSetStale", func(t *testing.T) {
		h := &sessionResultHandler{activeKey: 1}
		w := &window{
			h: h,
			ime: imeState{
				enabled:  true,
				focused:  true,
				field:    true,
				fieldKey: 1,
				preedit:  "词",
			},
		}
		w.commitCompositionWith(func() {}, func() {
			h.activeKey = 2
			w.SetTextInput(&platform.TextInput{FieldKey: 2})
		})
		if w.ime.fieldKey != 2 || w.ime.stale {
			t.Fatalf("cancel reentrant switch polluted stale: key=%d stale=%v", w.ime.fieldKey, w.ime.stale)
		}
	})

	// 6. P1: releaseIME clears local preedit and preeditCaret.
	t.Run("releaseIMEClearsLocalPreedit", func(t *testing.T) {
		w := &window{
			ime: imeState{
				preedit:      "旧",
				preeditCaret: len("旧"),
			},
		}
		w.releaseIME()
		if w.ime.preedit != "" || w.ime.preeditCaret != 0 {
			t.Fatalf("releaseIME left local preedit: preedit=%q caret=%d", w.ime.preedit, w.ime.preeditCaret)
		}
	})
}
