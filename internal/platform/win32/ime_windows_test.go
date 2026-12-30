//go:build windows

package win32

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type resultHandler struct {
	platform.Handler
	onCommit func(platform.IMECommitEvent)
}

func (h resultHandler) IMECommit(ev platform.IMECommitEvent) { h.onCommit(ev) }

type sessionResultHandler struct {
	platform.Handler
	commits   []platform.IMECommitEvent
	preedits  []platform.PreeditEvent
	onCommit  func(platform.IMECommitEvent)
	onPreedit func(platform.PreeditEvent)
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
	for _, change := range []string{"same", "switch", "back", "disable", "close"} {
		t.Run(change, func(t *testing.T) {
			w := &window{ime: imeState{enabled: true, focused: true, field: true, session: 1, id: "a"}}
			h := &resultHandler{}
			w.h = h
			h.onCommit = func(platform.IMECommitEvent) {
				switch change {
				case "same":
					w.SetTextInput(&platform.TextInput{Session: 1, ID: "a", Text: "字"})
				case "switch", "back":
					w.SetTextInput(&platform.TextInput{Session: 2, ID: "b"})
					if change == "back" {
						w.SetTextInput(&platform.TextInput{Session: 1, ID: "a"})
					}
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

func TestIMEResultSimultaneousNextPreeditAndSessionSwitch(t *testing.T) {
	h := &sessionResultHandler{}
	w := &window{
		h: h,
		ime: imeState{
			enabled: true,
			focused: true,
			field:   true,
			session: 42,
			preedit: "old",
		},
	}
	if !w.imeResult("今日", true, "は", len("は")) {
		t.Fatal("active Session should remain current")
	}
	wantNext := platform.PreeditEvent{Session: 42, Text: "は", SelStart: 3, SelEnd: 3, HasSelection: true}
	if len(h.commits) != 1 || h.commits[0].Session != 42 || !h.commits[0].FromComposition ||
		h.commits[0].Text != "今日" || !h.commits[0].HasNextPreedit ||
		!reflect.DeepEqual(h.commits[0].NextPreedit, wantNext) || w.ime.preedit != "は" {
		t.Fatalf("commits=%+v preedit=%q", h.commits, w.ime.preedit)
	}

	// SetTextInput switches session silently without echoing Preedit({}) (D4676).
	w.SetTextInput(&platform.TextInput{Session: 55})
	if len(h.preedits) != 0 || w.ime.preedit != "" || w.ime.session != 55 {
		t.Fatalf("session switch echoed Preedit or kept stale preedit: preedits=%+v rem=%q sess=%d",
			h.preedits, w.ime.preedit, w.ime.session)
	}

	// CommitComposition with zero or mismatched session is a strict no-op.
	w.ime.preedit = "待"
	var ctrl platform.CompositionController = w
	ctrl.CommitComposition(0)
	ctrl.CommitComposition(42)
	if len(h.commits) != 1 || w.ime.preedit != "待" {
		t.Fatalf("mismatched CommitComposition acted: commits=%+v preedit=%q", h.commits, w.ime.preedit)
	}
	ctrl.CommitComposition(55)
	if len(h.commits) != 2 || h.commits[1].Session != 55 || !h.commits[1].FromComposition || h.commits[1].Text != "待" {
		t.Fatalf("matching CommitComposition failed: commits=%+v", h.commits)
	}
}

func TestWin32DropSilentAndCommitSeqFallback(t *testing.T) {
	// 1. dropCompositionSilent clears local preedit before CPS_CANCEL so synchronous
	//    WM_IME_ENDCOMPOSITION emits 0 Preedit echoes.
	h := &sessionResultHandler{}
	w := &window{
		h: h,
		ime: imeState{
			enabled:      true,
			focused:      true,
			field:        true,
			session:      42,
			started:      true,
			preedit:      "拼",
			preeditCaret: len("拼"),
		},
	}
	w.dropCompositionSilentWith(func() {
		w.imeMessage(wmIMEEndComposition, 0, 0)
	})
	if len(h.preedits) != 0 || w.ime.preedit != "" || w.ime.started {
		t.Fatalf("synchronous WM_IME_ENDCOMPOSITION leaked preedit: preedits=%+v preedit=%q started=%v",
			h.preedits, w.ime.preedit, w.ime.started)
	}

	// 2. CPS_COMPLETE synchronous follow-up preedit is never double-committed by fallback.
	h2 := &sessionResultHandler{}
	w2 := &window{
		h: h2,
		ime: imeState{
			enabled:      true,
			focused:      true,
			field:        true,
			session:      7,
			started:      true,
			preedit:      "きょうは",
			preeditCaret: len("きょうは"),
		},
	}
	w2.commitCompositionWith(func() {
		w2.imeResult("今日", true, "は", len("は"))
	}, w2.cancelComposition)
	if len(h2.commits) != 1 || h2.commits[0].Session != 7 || h2.commits[0].Text != "今日" ||
		!h2.commits[0].HasNextPreedit || h2.commits[0].NextPreedit.Text != "は" || w2.ime.stale || w2.ime.preedit != "は" {
		t.Fatalf("CPS_COMPLETE sync follow-up preedit corrupted: commits=%+v stale=%v preedit=%q",
			h2.commits, w2.ime.stale, w2.ime.preedit)
	}

	// 3. releaseIME clears local preedit.
	w3 := &window{ime: imeState{preedit: "旧", preeditCaret: len("旧")}}
	w3.releaseIME()
	if w3.ime.preedit != "" || w3.ime.preeditCaret != 0 {
		t.Fatalf("releaseIME left local preedit: %q/%d", w3.ime.preedit, w3.ime.preeditCaret)
	}
}

func TestWin32OwnershipPredicateStartGuardAndNestedCommit(t *testing.T) {
	// 1. Muted or mismatched WM_IME_STARTCOMPOSITION must NEVER clear stale on a newer target (P1-1).
	h := &sessionResultHandler{}
	w := &window{
		h: h,
		ime: imeState{
			enabled:   true,
			focused:   true,
			field:     true,
			session:   20,
			targetRev: 5,
			stale:     true,
		},
	}
	w.withIMEOp(10, 4, true, func() {
		w.imeMessage(wmIMEStartComposition, 0, 0)
	})
	if !w.ime.stale || w.ime.started {
		t.Fatalf("muted START cleared stale on newer target: stale=%v started=%v", w.ime.stale, w.ime.started)
	}
	w.withIMEOp(10, 4, false, func() {
		w.imeMessage(wmIMEStartComposition, 0, 0)
	})
	if !w.ime.stale || w.ime.started {
		t.Fatalf("stale-session START cleared stale on newer target: stale=%v started=%v", w.ime.stale, w.ime.started)
	}
	// Unfocused window also rejects START.
	w.ime.focused = false
	w.imeMessage(wmIMEStartComposition, 0, 0)
	if !w.ime.stale || w.ime.started {
		t.Fatalf("unfocused START cleared stale: stale=%v started=%v", w.ime.stale, w.ime.started)
	}
	// Active focused non-muted target accepts START and clears stale.
	w.ime.focused = true
	w.imeMessage(wmIMEStartComposition, 0, 0)
	if w.ime.stale || !w.ime.started {
		t.Fatalf("live target START did not start composition: stale=%v started=%v", w.ime.stale, w.ime.started)
	}

	// 2. Nested commitCompositionWith stack isolates inner/outer sessions; outer never
	//    runs fallback commit, cancel, or stale write against the switched inner session.
	h2 := &sessionResultHandler{}
	w2 := &window{
		h: h2,
		ime: imeState{
			enabled:      true,
			focused:      true,
			field:        true,
			session:      10,
			targetRev:    1,
			started:      true,
			preedit:      "old",
			preeditCaret: 3,
		},
	}
	outerCanceled := false
	innerCanceled := false
	w2.commitCompositionWith(func() {
		// Reentrantly switch to Session 20 and run nested commit with live result.
		w2.ime.session = 20
		w2.ime.targetRev++
		w2.ime.started = true
		w2.ime.preedit = "new"
		w2.ime.preeditCaret = 3
		w2.commitCompositionWith(func() {
			w2.imeResult("新", false, "", 0)
		}, func() { innerCanceled = true })
	}, func() { outerCanceled = true })
	if outerCanceled || innerCanceled || w2.ime.stale || w2.ime.session != 20 || len(h2.commits) != 1 || h2.commits[0].Session != 20 || h2.commits[0].Text != "新" {
		t.Fatalf("nested commit corrupted switched target: outerCancel=%v innerCancel=%v stale=%v sess=%d commits=%+v",
			outerCanceled, innerCanceled, w2.ime.stale, w2.ime.session, h2.commits)
	}

	// 3. CommitComposition is a strict no-op when stale or unfocused.
	w2.ime.started = true
	w2.ime.preedit = "残"
	w2.ime.stale = true
	w2.CommitComposition(20)
	if len(h2.commits) != 1 {
		t.Fatalf("CommitComposition acted while stale: commits=%+v", h2.commits)
	}
	w2.ime.stale = false
	w2.ime.focused = false
	w2.CommitComposition(20)
	if len(h2.commits) != 1 {
		t.Fatalf("CommitComposition acted while unfocused: commits=%+v", h2.commits)
	}
}
