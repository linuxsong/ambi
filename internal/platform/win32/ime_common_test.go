package win32

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PreeditEvent(t *testing.T) {
	if got := win32PreeditEvent(7, "", 0); !reflect.DeepEqual(got, platform.PreeditEvent{Session: 7}) {
		t.Fatalf("empty preedit = %+v, want Session=7", got)
	}
	want := platform.PreeditEvent{Session: 9, Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got := win32PreeditEvent(9, "你好", 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-empty preedit = %+v, want %+v", got, want)
	}
}

func TestWin32PlanComposition(t *testing.T) {
	const sess = uint64(11)
	const sess2 = uint64(22)
	// 1. Simultaneous GCS_RESULTSTR | GCS_COMPSTR merges into one atomic IMECommitEvent.
	got := win32PlanComposition(sess, true, "今日", true, "は", len("は"), true)
	wantNext := platform.PreeditEvent{Session: sess, Text: "は", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got.action != win32IMECommit ||
		got.commit.Session != sess ||
		!got.commit.FromComposition ||
		got.commit.Text != "今日" ||
		!got.commit.HasNextPreedit ||
		!reflect.DeepEqual(got.commit.NextPreedit, wantNext) ||
		got.nextPreedit != "は" || got.nextCaret != 3 {
		t.Fatalf("result+comp plan = %+v", got)
	}

	// 2. Plain GCS_RESULTSTR emits atomic IMECommit without HasNextPreedit.
	got = win32PlanComposition(sess2, true, "你好", false, "", 0, true)
	if got.action != win32IMECommit || got.commit.Session != sess2 || !got.commit.FromComposition ||
		got.commit.Text != "你好" || got.commit.HasNextPreedit || got.nextPreedit != "" {
		t.Fatalf("result-only plan = %+v", got)
	}

	// 3. Empty sanitized result with follow-up comp emits Preedit.
	got = win32PlanComposition(sess, true, "", true, "ni", 2, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess, Text: "ni", SelStart: 2, SelEnd: 2, HasSelection: true}) {
		t.Fatalf("empty-result+comp plan = %+v", got)
	}

	// 4. Empty sanitized result without comp clears prior preedit, or is no-op if idle.
	got = win32PlanComposition(sess, true, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess}) {
		t.Fatalf("empty-result with prior preedit plan = %+v", got)
	}
	got = win32PlanComposition(sess, true, "", false, "", 0, false)
	if got.action != win32IMENoop {
		t.Fatalf("empty-result without prior preedit plan = %+v, want noop", got)
	}

	// 5. Comp-only and cancel-only (neither flag).
	got = win32PlanComposition(sess, false, "", true, "拼", 3, false)
	if got.action != win32IMEPreedit || got.preedit.Session != sess || got.preedit.Text != "拼" || !got.preedit.HasSelection {
		t.Fatalf("comp-only plan = %+v", got)
	}
	got = win32PlanComposition(sess, false, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess}) {
		t.Fatalf("cancel plan = %+v", got)
	}
}

func TestWin32SessionShouldReset(t *testing.T) {
	s1 := &platform.TextInput{Session: 100, ID: ""}
	s1Sel := &platform.TextInput{Session: 100, ID: "", SelStart: 1, SelEnd: 3, TextRev: 1}
	s1AX := &platform.TextInput{Session: 100, ID: "ax-100"}
	s2 := &platform.TextInput{Session: 101, ID: ""}
	s1Secure := &platform.TextInput{Session: 100, ID: "", Secure: true}
	namedZero := &platform.TextInput{Session: 0, ID: "named-only"}

	if got := win32SessionResetKindFor(0, false, s1); got != win32SessionChanged {
		t.Fatalf("entering first session = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(0, false, namedZero); got != win32SessionKeep {
		t.Fatalf("Session==0 with non-empty ID must stay inactive: got %v", got)
	}
	if got := win32SessionResetKindFor(100, false, s1Sel); got != win32SessionKeep {
		t.Fatalf("selection/text update within same Session = %v, want win32SessionKeep", got)
	}
	if got := win32SessionResetKindFor(100, false, s1AX); got != win32SessionKeep {
		t.Fatalf("attaching AX ID to same Session = %v, want win32SessionKeep", got)
	}
	if got := win32SessionResetKindFor(100, false, s2); got != win32SessionChanged {
		t.Fatalf("Session switch = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(100, false, s1Secure); got != win32SessionChanged {
		t.Fatalf("Secure toggle on = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(0, true, s1); got != win32SessionChanged {
		t.Fatalf("Secure toggle off = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(100, false, nil); got != win32SessionChanged {
		t.Fatalf("clearing TextInput to nil = %v, want win32SessionChanged", got)
	}
}

type win32CommonHandler struct {
	platform.Handler
	commits       []platform.IMECommitEvent
	preedits      []platform.PreeditEvent
	state         platform.TextState
	hasState      bool
	rect          [4]float32
	hasRect       bool
	onCommit      func(platform.IMECommitEvent)
	onPreedit     func(platform.PreeditEvent)
	onTextState   func(uint64)
	onTextRect    func(uint64)
	activeSession uint64
}

func (h *win32CommonHandler) IMECommit(ev platform.IMECommitEvent) {
	h.commits = append(h.commits, ev)
	if h.onCommit != nil {
		h.onCommit(ev)
	}
}

func (h *win32CommonHandler) Preedit(ev platform.PreeditEvent) {
	h.preedits = append(h.preedits, ev)
	if h.onPreedit != nil {
		h.onPreedit(ev)
	}
}

func (h *win32CommonHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState(session)
	}
	if !h.hasState || session == 0 || (h.activeSession != 0 && session != h.activeSession) {
		return platform.TextState{}, false
	}
	return h.state, true
}

func (h *win32CommonHandler) TextRectFor(session uint64, _, _ int) (float32, float32, float32, float32, bool) {
	if h.onTextRect != nil {
		h.onTextRect(session)
	}
	if !h.hasRect || session == 0 || (h.activeSession != 0 && session != h.activeSession) {
		return 0, 0, 0, 0, false
	}
	return h.rect[0], h.rect[1], h.rect[2], h.rect[3], true
}

func (h *win32CommonHandler) TextIndexAtFor(uint64, float32, float32) int { return -1 }

func TestWin32StateMachineSetTextInputSyncKillFocusReentrancy(t *testing.T) {
	t.Run("syncKillFocusWithoutReentrantSetTextInputPreservesNewSession", func(t *testing.T) {
		var s win32IMEState
		s.focused = true
		s.enabled = true
		s.field = true
		s.session = 10
		s.started = true
		s.preedit = "拼"
		s.preeditCaret = len("拼")

		var associates []bool
		places := 0
		axInvalidates := 0
		ui := &win32CommonHandler{
			activeSession: 20,
			hasState:      true,
			state:         platform.TextState{Text: "好", SelStart: 3, SelEnd: 3, MarkStart: -1, MarkEnd: -1},
		}
		var hooks win32IMEHooks
		hooks = win32IMEHooks{
			handler:     func() platform.Handler { return ui },
			associateIC: func(enable bool) { associates = append(associates, enable) },
			placeIME:    func() { places++ },
			invalidateAX: func() {
				axInvalidates++
			},
			notifyCancel: func(run func(notify func(), hasComp func() bool)) {
				run(func() {
					// Simulate synchronous WM_KILLFOCUS during CPS_CANCEL without reentering SetTextInput.
					s.focused = false
					s.syncIMEContext(hooks)
				}, func() bool { return false })
			},
		}

		// Orthogonal textInputSeq must keep Session 20 instead of swallowing it when WM_KILLFOCUS bumps targetRev.
		s.setTextInput(&platform.TextInput{Session: 20, ID: "ed2", X: 10, Y: 20, W: 100, H: 24, CaretX: 12, CaretY: 22, CaretH: 18}, hooks)
		if !s.field || s.session != 20 || s.id != "ed2" || s.enabled || s.focused || s.stale {
			t.Fatalf("sync WM_KILLFOCUS corrupted new session: field=%v sess=%d id=%q enabled=%v focused=%v stale=%v",
				s.field, s.session, s.id, s.enabled, s.focused, s.stale)
		}
		if len(associates) != 1 || associates[0] || places != 1 || axInvalidates != 1 {
			t.Fatalf("unexpected hooks: associates=%v places=%d ax=%d", associates, places, axInvalidates)
		}

		// Regaining focus on surviving Session 20 must accept direct WM_IME_COMPOSITION and queryCharPosition.
		s.focused = true
		s.syncIMEContext(hooks)
		if _, ok := s.queryCharPosition(0, hooks); !ok {
			t.Fatal("surviving Session 20 rejected queryCharPosition after refocus")
		}
		if !s.applyIMEComposition(true, "好", false, "", 0, hooks) || len(ui.commits) != 1 || ui.commits[0].Session != 20 || ui.commits[0].Text != "好" {
			t.Fatalf("surviving Session 20 rejected direct WM_IME_COMPOSITION: commits=%+v", ui.commits)
		}
	})

	t.Run("syncKillFocusReenteringSetTextInputAbortsOuterAtEveryStep", func(t *testing.T) {
		for _, point := range []string{"dropCancel", "syncIMEContext", "placeIME"} {
			t.Run(point, func(t *testing.T) {
				var s win32IMEState
				s.focused = true
				s.field = true
				s.session = 10
				s.enabled = point != "syncIMEContext"
				s.started = point == "dropCancel"
				if point == "dropCancel" {
					s.preedit = "旧"
				}
				reentered := false
				axCalls := 0
				innerTI := &platform.TextInput{Session: 30, ID: "inner", X: 99, Y: 88, W: 77, H: 66, CaretX: 90, CaretY: 80, CaretH: 16}
				outerTI := &platform.TextInput{Session: 20, ID: "outer", X: 1, Y: 2, W: 3, H: 4, CaretX: 5, CaretY: 6, CaretH: 10}
				if point == "placeIME" {
					// Stay on same session so dropCancel and syncIMEContext do not fire before placeIME.
					outerTI.Session = 10
				}

				ui := &win32CommonHandler{
					activeSession: 30,
					hasState:      true,
					state:         platform.TextState{Text: "好", SelStart: 3, SelEnd: 3, MarkStart: -1, MarkEnd: -1},
				}
				var hooks win32IMEHooks
				reenter := func() {
					if !reentered {
						reentered = true
						s.setTextInput(innerTI, hooks)
					}
				}
				hooks = win32IMEHooks{
					handler: func() platform.Handler { return ui },
					notifyCancel: func(run func(notify func(), hasComp func() bool)) {
						run(func() {
							if point == "dropCancel" {
								reenter()
							}
						}, func() bool { return false })
					},
					associateIC: func(bool) {
						if point == "syncIMEContext" {
							reenter()
						}
					},
					placeIME: func() {
						if point == "placeIME" {
							reenter()
						}
					},
					invalidateAX: func() { axCalls++ },
				}

				s.setTextInput(outerTI, hooks)
				if !reentered || s.session != 30 || s.id != "inner" || s.spot != spotOf(innerTI) || axCalls != 1 || s.stale {
					t.Fatalf("%s outer SetTextInput clobbered inner state: re=%v sess=%d id=%q spot=%+v ax=%d stale=%v",
						point, reentered, s.session, s.id, s.spot, axCalls, s.stale)
				}
				if _, ok := s.queryCharPosition(0, hooks); !ok {
					t.Fatalf("%s surviving Session 30 rejected queryCharPosition", point)
				}
				if !s.applyIMEComposition(true, "好", false, "", 0, hooks) || len(ui.commits) != 1 || ui.commits[0].Session != 30 || ui.commits[0].Text != "好" {
					t.Fatalf("%s surviving Session 30 rejected direct WM_IME_COMPOSITION: commits=%+v", point, ui.commits)
				}
			})
		}

		// Closed window is a strict no-op at SetTextInput entry.
		var sClosed win32IMEState
		sClosed.setTextInput(&platform.TextInput{Session: 1}, win32IMEHooks{isClosed: func() bool { return true }})
		if sClosed.session != 0 || sClosed.textInputSeq != 0 {
			t.Fatalf("closed window mutated state: sess=%d seq=%d", sClosed.session, sClosed.textInputSeq)
		}
	})
}

func TestWin32StateMachineCancelCompositionTargetRevCheck(t *testing.T) {
	// 1. Unfocused & disabled cancelComposition still clears stale when targetRev == snapRev and hasComp == false (D4679).
	s := win32IMEState{focused: false, enabled: false, session: 0, targetRev: 5, started: true, stale: true, caret: true}
	destroyed := 0
	s.cancelComposition(win32IMEHooks{
		destroyCaret: func() { destroyed++ },
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {}, func() bool { return false })
		},
	})
	if s.stale || s.started || s.caret || destroyed != 1 {
		t.Fatalf("unfocused cancelComposition failed to clear stale: stale=%v started=%v caret=%v destroyed=%d",
			s.stale, s.started, s.caret, destroyed)
	}

	// 2. hasComp == true leaves stale = true.
	s = win32IMEState{focused: false, enabled: false, targetRev: 6, started: true}
	s.cancelComposition(win32IMEHooks{
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {}, func() bool { return true })
		},
	})
	if !s.stale {
		t.Fatal("cancelComposition with remaining composition must set stale=true")
	}

	// 3. Reentrant targetRev bump during CPS_CANCEL with residual composition (hasComp==true):
	//    - when the new target has NOT started composing (!s.composing()), s.stale MUST be set to true
	//      to block late GCS_RESULTSTR from the old physical HIMC composition (E-P1-1);
	//    - when the new target HAS already started composing (s.composing()), s.stale MUST NOT be overwritten;
	//    - when the window closed, s.stale MUST NOT be overwritten.
	s = win32IMEState{focused: true, enabled: true, session: 10, targetRev: 7, started: true}
	s.cancelComposition(win32IMEHooks{
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {
				s.targetRev++
			}, func() bool { return true })
		},
	})
	if !s.stale {
		t.Fatal("cancelComposition failed to set stale=true when targetRev bumped without new composition and hasComp()==true")
	}

	s = win32IMEState{focused: true, enabled: true, session: 10, targetRev: 7, started: true}
	s.cancelComposition(win32IMEHooks{
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {
				s.session = 11
				s.targetRev++
				s.started = true // new session already began its own composition
				s.stale = false
			}, func() bool { return true })
		},
	})
	if s.stale {
		t.Fatal("cancelComposition overwrote stale=true even though reentered new session was already composing")
	}

	closed := false
	s = win32IMEState{focused: true, enabled: true, session: 10, targetRev: 8, started: true}
	s.cancelComposition(win32IMEHooks{
		isClosed: func() bool { return closed },
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {
				closed = true
				s.stale = false
			}, func() bool { return true })
		},
	})
	if s.stale {
		t.Fatal("cancelComposition overwrote stale after window closed")
	}

	// 4. Synchronous WM_IME_COMPOSITION echo during CPS_CANCEL notify() is still muted
	//    and dropped by withIMEOp(..., muteEcho: true) without setting stale prematurely.
	uiEcho := &win32CommonHandler{activeSession: 12}
	s = win32IMEState{focused: true, enabled: true, field: true, session: 12, targetRev: 9, started: true, preedit: "旧"}
	sawMuted := false
	echoAccepted := true
	var echoHooks win32IMEHooks
	echoHooks = win32IMEHooks{
		handler: func() platform.Handler { return uiEcho },
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			run(func() {
				sawMuted = s.muted()
				echoAccepted = s.applyIMEComposition(true, "echo", false, "", 0, echoHooks)
			}, func() bool { return false })
		},
	}
	s.cancelComposition(echoHooks)
	if !sawMuted || echoAccepted || s.muted() || s.stale || len(uiEcho.commits) != 0 {
		t.Fatalf("sync CPS_CANCEL echo not muted cleanly: sawMuted=%v accepted=%v postMuted=%v stale=%v commits=%+v",
			sawMuted, echoAccepted, s.muted(), s.stale, uiEcho.commits)
	}

	// 5. Nil notifyCancel returns cleanly with stale=false.
	s = win32IMEState{started: true, stale: true}
	s.cancelComposition(win32IMEHooks{})
	if s.started || s.stale {
		t.Fatalf("nil notifyCancel left started=%v stale=%v", s.started, s.stale)
	}
}

func TestWin32StateMachineCancelResidualPreventsCrossSessionLeak(t *testing.T) {
	t.Run("syncKillFocusWithResidualCompBlocksLateResultUntilEndComposition", func(t *testing.T) {
		var s win32IMEState
		s.focused = true
		s.enabled = true
		s.field = true
		s.session = 10
		s.started = true
		s.preedit = "旧"
		s.preeditCaret = len("旧")

		ui := &win32CommonHandler{
			activeSession: 20,
			hasState:      true,
			state:         platform.TextState{Text: "新词", SelStart: 6, SelEnd: 6, MarkStart: -1, MarkEnd: -1},
		}
		var hooks win32IMEHooks
		hooks = win32IMEHooks{
			handler: func() platform.Handler { return ui },
			notifyCancel: func(run func(notify func(), hasComp func() bool)) {
				run(func() {
					// Synchronous WM_KILLFOCUS bumps targetRev while physical HIMC keeps residual composition.
					s.focused = false
					s.syncIMEContext(hooks)
				}, func() bool { return true })
			},
		}

		s.setTextInput(&platform.TextInput{Session: 20, ID: "ed2", X: 10, Y: 20, W: 100, H: 24}, hooks)
		if !s.stale || s.session != 20 {
			t.Fatalf("expected stale=true on Session 20 with residual comp, got stale=%v sess=%d", s.stale, s.session)
		}

		// Regain focus on Session 20: late GCS_RESULTSTR from Session 10 MUST be blocked while stale.
		s.focused = true
		s.syncIMEContext(hooks)
		if s.applyIMEComposition(true, "旧词", false, "", 0, hooks) || len(ui.commits) != 0 {
			t.Fatalf("residual stale composition leaked into Session 20: commits=%+v", ui.commits)
		}
		if _, ok := s.queryCharPosition(0, hooks); ok {
			t.Fatal("queryCharPosition succeeded while residual stale composition active")
		}

		// Once IMM sends WM_IME_ENDCOMPOSITION, stale clears and Session 20 recovers completely.
		s.wmIMEEndComposition(hooks)
		if s.stale {
			t.Fatal("WM_IME_ENDCOMPOSITION did not clear stale")
		}
		if _, ok := s.queryCharPosition(0, hooks); !ok {
			t.Fatal("Session 20 queryCharPosition failed after WM_IME_ENDCOMPOSITION recovery")
		}
		if !s.applyIMEComposition(true, "新词", false, "", 0, hooks) || len(ui.commits) != 1 || ui.commits[0].Session != 20 || ui.commits[0].Text != "新词" {
			t.Fatalf("Session 20 did not recover after WM_IME_ENDCOMPOSITION: commits=%+v", ui.commits)
		}
	})

	t.Run("nestedSetTextInputWithResidualCompBlocksLateResultUntilStartComposition", func(t *testing.T) {
		var s win32IMEState
		s.focused = true
		s.enabled = true
		s.field = true
		s.session = 10
		s.started = true
		s.preedit = "旧"
		s.preeditCaret = len("旧")

		ui := &win32CommonHandler{
			activeSession: 30,
			hasState:      true,
			state:         platform.TextState{Text: "新词", SelStart: 6, SelEnd: 6, MarkStart: -1, MarkEnd: -1},
		}
		reentered := false
		var hooks win32IMEHooks
		hooks = win32IMEHooks{
			handler: func() platform.Handler { return ui },
			notifyCancel: func(run func(notify func(), hasComp func() bool)) {
				run(func() {
					if !reentered {
						reentered = true
						s.setTextInput(&platform.TextInput{Session: 30, ID: "ed3", X: 20, Y: 30, W: 100, H: 24}, hooks)
					}
				}, func() bool { return true })
			},
		}

		s.setTextInput(&platform.TextInput{Session: 20, ID: "ed2", X: 10, Y: 20, W: 100, H: 24}, hooks)
		if !reentered || s.session != 30 || !s.stale {
			t.Fatalf("expected Session 30 with stale=true on residual comp, got re=%v sess=%d stale=%v", reentered, s.session, s.stale)
		}

		// Late GCS_RESULTSTR from old HIMC composition MUST be rejected by Session 30.
		if s.applyIMEComposition(true, "旧词", false, "", 0, hooks) || len(ui.commits) != 0 {
			t.Fatalf("residual stale composition leaked into nested Session 30: commits=%+v", ui.commits)
		}

		// Once IMM sends WM_IME_STARTCOMPOSITION for a new composition, stale clears and Session 30 recovers.
		s.wmIMEStartComposition(hooks)
		if s.stale || !s.started {
			t.Fatalf("WM_IME_STARTCOMPOSITION did not clear stale: stale=%v started=%v", s.stale, s.started)
		}
		if _, ok := s.queryCharPosition(0, hooks); !ok {
			t.Fatal("Session 30 queryCharPosition failed after WM_IME_STARTCOMPOSITION recovery")
		}
		if !s.applyIMEComposition(true, "新词", false, "", 0, hooks) || len(ui.commits) != 1 || ui.commits[0].Session != 30 || ui.commits[0].Text != "新词" {
			t.Fatalf("Session 30 did not recover after WM_IME_STARTCOMPOSITION: commits=%+v", ui.commits)
		}
	})

	t.Run("outerCancelMonotonicStalePreservesReenteredFallbackStale", func(t *testing.T) {
		var s win32IMEState
		s.focused = true
		s.enabled = true
		s.field = true
		s.session = 10
		s.targetRev = 1
		s.started = true
		s.preedit = "旧"
		s.preeditCaret = len("旧")

		ui := &win32CommonHandler{activeSession: 20}
		reentered := false
		var hooks win32IMEHooks
		hooks = win32IMEHooks{
			handler: func() platform.Handler { return ui },
			notifyCancel: func(run func(notify func(), hasComp func() bool)) {
				if !reentered {
					reentered = true
					// Outer cancelComposition (snapRev=1): notify() reenters into Session 20
					// and runs fallbackCommitPreedit, establishing s.stale = true on Session 20.
					// Outer hasComp() then returns false; monotonic stale write must NOT clear it.
					run(func() {
						s.session = 20
						s.targetRev++
						s.started = true
						s.preedit = "新"
						s.preeditCaret = len("新")
						s.commitCompositionWith(func() {}, func() { s.cancelComposition(hooks) }, hooks)
					}, func() bool { return false })
					return
				}
				// Inner cancelComposition invoked by fallbackCommitPreedit.
				run(func() {}, func() bool { return false })
			},
		}

		s.cancelComposition(hooks)
		if !s.stale || s.session != 20 || len(ui.commits) != 1 || ui.commits[0].Session != 20 || ui.commits[0].Text != "新" {
			t.Fatalf("outer cancelComposition cleared reentered fallback stale: stale=%v sess=%d commits=%+v",
				s.stale, s.session, ui.commits)
		}
		// Late GCS_RESULTSTR must be dropped while s.stale remains true (no duplicate commit).
		if s.applyIMEComposition(true, "新", false, "", 0, hooks) || len(ui.commits) != 1 {
			t.Fatalf("stale fallback target accepted duplicate GCS_RESULTSTR: commits=%+v", ui.commits)
		}
	})
}

func TestWin32StateMachineActiveCommitBroadcastAndIDPop(t *testing.T) {
	// 1. Nested commitCompositionWith on the SAME (session, targetRev):
	//    markActiveCommitDelivered broadcasts to all matching frames so outer skips duplicate fallback.
	ui := &win32CommonHandler{}
	enterCount, leaveCount := 0, 0
	s := win32IMEState{
		focused:      true,
		enabled:      true,
		field:        true,
		session:      50,
		targetRev:    3,
		started:      true,
		preedit:      "きょうは",
		preeditCaret: len("きょうは"),
	}
	hooks := win32IMEHooks{
		enterUI: func() { enterCount++ },
		leaveUI: func() { leaveCount++ },
		handler: func() platform.Handler { return ui },
	}
	outerCancelCalls := 0
	innerCancelCalls := 0
	s.commitCompositionWith(func() {
		// Reenter commitCompositionWith for the exact same (50, 3).
		s.commitCompositionWith(func() {
			// Simultaneous result + follow-up preedit marks BOTH frames delivered.
			if !s.applyIMEComposition(true, "今日", true, "は", len("は"), hooks) {
				t.Error("expected applyIMEComposition to keep session ownership")
			}
		}, func() { innerCancelCalls++ }, hooks)
	}, func() { outerCancelCalls++ }, hooks)

	if len(s.activeCommit) != 0 || outerCancelCalls != 0 || innerCancelCalls != 0 || s.stale ||
		len(ui.commits) != 1 || ui.commits[0].Text != "今日" || s.preedit != "は" || enterCount != leaveCount {
		t.Fatalf("nested same-session commit broadcast failed: stack=%d cancels=%d/%d stale=%v commits=%+v pre=%q ui=%d/%d",
			len(s.activeCommit), outerCancelCalls, innerCancelCalls, s.stale, ui.commits, s.preedit, enterCount, leaveCount)
	}

	// 2. Panic inside complete still pops commit frame by ID via defer.
	sPanic := win32IMEState{focused: true, enabled: true, field: true, session: 51, targetRev: 1, started: true, preedit: "a"}
	func() {
		defer func() { _ = recover() }()
		sPanic.commitCompositionWith(func() { panic("boom") }, func() {}, hooks)
	}()
	if len(sPanic.activeCommit) != 0 || len(sPanic.activeOp) != 0 {
		t.Fatalf("panic leaked commit/op frames: commit=%d op=%d", len(sPanic.activeCommit), len(sPanic.activeOp))
	}
	if sPanic.popActiveCommit(99999) {
		t.Fatal("popActiveCommit for unknown ID returned true")
	}

	// 3. Fallback commit: non-empty preedit, control-only preedit (empty PreeditEvent), and started-only cancel.
	ui.commits, ui.preedits = nil, nil
	cancels := 0
	sFall := win32IMEState{focused: true, enabled: true, field: true, session: 52, targetRev: 1, started: true, preedit: "待", preeditCaret: 3}
	sFall.commitCompositionForSession(0, hooks)
	sFall.commitCompositionForSession(99, hooks)
	sFall.commitCompositionForSession(52, win32IMEHooks{
		handler:      func() platform.Handler { return ui },
		completeComp: func() {},
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			cancels++
			run(func() {}, func() bool { return false })
		},
	})
	if len(ui.commits) != 1 || ui.commits[0].Text != "待" || !sFall.stale || cancels != 1 {
		t.Fatalf("fallback commit mismatch: commits=%+v stale=%v cancels=%d", ui.commits, sFall.stale, cancels)
	}

	ui.commits, ui.preedits = nil, nil
	sCtrl := win32IMEState{focused: true, enabled: true, field: true, session: 53, targetRev: 1, started: true, preedit: "\x01"}
	ctrlCancels := 0
	sCtrl.commitCompositionWith(func() {}, func() { ctrlCancels++ }, hooks)
	if len(ui.commits) != 0 || len(ui.preedits) != 1 || ui.preedits[0].Session != 53 || ui.preedits[0].Text != "" || ctrlCancels != 1 || !sCtrl.stale {
		t.Fatalf("control-only fallback mismatch: commits=%+v preedits=%+v cancels=%d stale=%v",
			ui.commits, ui.preedits, ctrlCancels, sCtrl.stale)
	}

	sStartedOnly := win32IMEState{focused: true, enabled: true, field: true, session: 54, targetRev: 1, started: true}
	startedCancels := 0
	sStartedOnly.commitCompositionWith(func() {}, func() { startedCancels++ }, hooks)
	if startedCancels != 1 {
		t.Fatalf("started-only commit cancel calls = %d, want 1", startedCancels)
	}

	// 4. Nested switch to different session aborts outer fallback safely.
	ui.commits = nil
	outerSwitchCancel := 0
	sSwitch := win32IMEState{focused: true, enabled: true, field: true, session: 60, targetRev: 1, started: true, preedit: "old"}
	sSwitch.commitCompositionWith(func() {
		sSwitch.session = 61
		sSwitch.targetRev++
		sSwitch.preedit = "new"
		sSwitch.commitCompositionWith(func() {
			sSwitch.applyIMEComposition(true, "新", false, "", 0, hooks)
		}, func() {}, hooks)
	}, func() { outerSwitchCancel++ }, hooks)
	if outerSwitchCancel != 0 || sSwitch.stale || len(ui.commits) != 1 || ui.commits[0].Session != 61 {
		t.Fatalf("cross-session nested commit corrupted target: cancel=%d stale=%v commits=%+v",
			outerSwitchCancel, sSwitch.stale, ui.commits)
	}
}

func TestWin32StateMachineQueryCharPositionRechecks(t *testing.T) {
	baseState := func() (win32IMEState, *win32CommonHandler) {
		s := win32IMEState{
			focused:   true,
			enabled:   true,
			field:     true,
			session:   70,
			targetRev: 4,
			spot:      textSpot{x: 10, y: 20, width: 200, height: 30, caretX: 15, caretY: 22, caretHeight: 16},
		}
		h := &win32CommonHandler{
			activeSession: 70,
			hasState:      true,
			state:         platform.TextState{Text: "a你好b", SelStart: 1, SelEnd: 1, MarkStart: 1, MarkEnd: 7},
			hasRect:       true,
			rect:          [4]float32{40, 50, 10, 20},
		}
		return s, h
	}

	// 1. Live query succeeds with resolved character rect + clientToScreen origin.
	s, h := baseState()
	hooks := win32IMEHooks{
		scale:          func() float32 { return 2 },
		handler:        func() platform.Handler { return h },
		clientToScreen: func() point { return point{x: 100, y: 200} },
	}
	res, ok := s.queryCharPosition(1, hooks)
	if !ok || res.pt != (point{x: 180, y: 300}) || res.lineHeight != 40 || res.document != (rect{left: 120, top: 240, right: 520, bottom: 300}) {
		t.Fatalf("live queryCharPosition mismatch: ok=%v res=%+v", ok, res)
	}

	// Fallback to spot caret when no text state or no active mark.
	h.hasState = false
	if _, ok := s.queryCharPosition(0, hooks); !ok {
		t.Fatal("queryCharPosition without text state should fall back to spot caret")
	}
	h.hasState = true
	h.state.MarkStart, h.state.MarkEnd = -1, -1
	if _, ok := s.queryCharPosition(0, hooks); !ok {
		t.Fatal("queryCharPosition without mark should fall back to spot caret")
	}

	// 2. Entry resolves via resolveEnvelope: muted, foreign-op, stale, and unfocused fail closed.
	s, h = baseState()
	s.withIMEOp(70, 4, true, func() {
		if _, ok := s.queryCharPosition(0, hooks); ok {
			t.Fatal("muted activeOp allowed queryCharPosition")
		}
	})
	s.withIMEOp(70, 3, false, func() {
		if _, ok := s.queryCharPosition(0, hooks); ok {
			t.Fatal("stale-rev activeOp allowed queryCharPosition")
		}
	})
	s.stale = true
	if _, ok := s.queryCharPosition(0, hooks); ok {
		t.Fatal("stale state allowed queryCharPosition")
	}

	// 3. Reentrant mutation during QueryTextState, QueryTextRect, and clientToScreen aborts writeback.
	for _, stage := range []string{"TextState", "TextRect", "ClientToScreen"} {
		t.Run("reenter_"+stage, func(t *testing.T) {
			s, h := baseState()
			hk := win32IMEHooks{
				scale:   func() float32 { return 1 },
				handler: func() platform.Handler { return h },
				clientToScreen: func() point {
					if stage == "ClientToScreen" {
						s.session = 71
						s.targetRev++
					}
					return point{x: 10, y: 10}
				},
			}
			if stage == "TextState" {
				h.onTextState = func(uint64) {
					s.session = 71
					s.targetRev++
				}
			}
			if stage == "TextRect" {
				h.onTextRect = func(uint64) {
					s.stale = true
				}
			}
			if _, ok := s.queryCharPosition(0, hk); ok {
				t.Fatalf("queryCharPosition succeeded despite reentrant mutation in %s", stage)
			}
		})
	}
}

func TestWin32StateMachineWMIMEEndStartAndRelease(t *testing.T) {
	ui := &win32CommonHandler{}
	createdCaret, destroyedCaret, placed, associatedFalse := 0, 0, 0, 0
	hooks := win32IMEHooks{
		handler:      func() platform.Handler { return ui },
		createCaret:  func() bool { createdCaret++; return true },
		destroyCaret: func() { destroyedCaret++ },
		placeIME:     func() { placed++ },
		associateIC: func(enable bool) {
			if !enable {
				associatedFalse++
			}
		},
	}

	// 1. wmIMEStartComposition rejects muted/foreign/unfocused, accepts live target.
	s := win32IMEState{focused: true, enabled: true, field: true, session: 80, targetRev: 2, stale: true}
	s.withIMEOp(79, 1, true, func() { s.wmIMEStartComposition(hooks) })
	s.withIMEOp(79, 1, false, func() { s.wmIMEStartComposition(hooks) })
	if !s.stale || s.started {
		t.Fatalf("invalid START cleared stale: stale=%v started=%v", s.stale, s.started)
	}
	s.wmIMEStartComposition(hooks)
	if s.stale || !s.started || !s.caret || createdCaret != 1 || placed != 1 {
		t.Fatalf("live START failed: stale=%v started=%v caret=%v created=%d placed=%d",
			s.stale, s.started, s.caret, createdCaret, placed)
	}

	// 2. Live non-stale wmIMEEndComposition delivers empty PreeditEvent once.
	s.applyIMEComposition(false, "", true, "拼", 3, hooks)
	ui.preedits = nil
	s.wmIMEEndComposition(hooks)
	if s.started || s.stale || s.caret || s.preedit != "" || destroyedCaret != 1 ||
		len(ui.preedits) != 1 || ui.preedits[0].Session != 80 || ui.preedits[0].Text != "" {
		t.Fatalf("live END mismatch: started=%v stale=%v caret=%v pre=%q preedits=%+v",
			s.started, s.stale, s.caret, s.preedit, ui.preedits)
	}

	// 3. Live wasStale wmIMEEndComposition clears preedit silently without PreeditEvent.
	ui.preedits = nil
	s.started, s.stale, s.preedit, s.preeditCaret = true, true, "旧", 3
	s.wmIMEEndComposition(hooks)
	if s.started || s.stale || s.preedit != "" || len(ui.preedits) != 0 {
		t.Fatalf("live stale END echoed preedit: started=%v stale=%v pre=%q preedits=%+v",
			s.started, s.stale, s.preedit, ui.preedits)
	}

	// 4. Same-target live muted dropCompositionSilent clears started/stale silently.
	s.started, s.stale, s.preedit = true, true, "拼"
	s.dropCompositionSilentWith(func() { s.wmIMEEndComposition(hooks) })
	if s.started || s.stale || s.preedit != "" || len(ui.preedits) != 0 {
		t.Fatalf("dropCompositionSilent END mismatch: started=%v stale=%v pre=%q preedits=%+v",
			s.started, s.stale, s.preedit, ui.preedits)
	}

	// 5. Unfocused/disabled wmIMEEndComposition clears started/stale ONLY when no stale muted or foreign activeOp exists (D4679).
	s.focused, s.enabled, s.started, s.stale, s.preedit = false, false, true, true, "残"
	// With stale muted activeOp (even same session/rev) -> MUST reject.
	s.withIMEOp(80, 2, true, func() { s.wmIMEEndComposition(hooks) })
	if !s.started || !s.stale {
		t.Fatalf("unfocused END with muted activeOp cleared started=%v stale=%v", s.started, s.stale)
	}
	// With foreign-target activeOp -> MUST reject.
	s.withIMEOp(79, 1, false, func() { s.wmIMEEndComposition(hooks) })
	if !s.started || !s.stale {
		t.Fatalf("unfocused END with foreign activeOp cleared started=%v stale=%v", s.started, s.stale)
	}
	// With empty activeOp stack -> MUST clear started/stale silently without PreeditEvent.
	s.wmIMEEndComposition(hooks)
	if s.started || s.stale || s.preedit != "" || len(ui.preedits) != 0 {
		t.Fatalf("unfocused END with empty stack failed to clear: started=%v stale=%v pre=%q preedits=%+v",
			s.started, s.stale, s.preedit, ui.preedits)
	}

	// Closed window rejects END.
	s.started, s.stale = true, true
	s.wmIMEEndComposition(win32IMEHooks{isClosed: func() bool { return true }})
	if !s.started || !s.stale {
		t.Fatalf("closed END mutated state: started=%v stale=%v", s.started, s.stale)
	}

	// 6. releaseIME cancels active composition, clears caret, and disassociates IC.
	s = win32IMEState{focused: true, enabled: true, field: true, session: 90, started: true, caret: true, preedit: "旧"}
	canceled := 0
	hooks.notifyCancel = func(run func(notify func(), hasComp func() bool)) {
		canceled++
		run(func() {}, func() bool { return false })
	}
	s.releaseIME(hooks)
	if s.session != 0 || s.field || s.enabled || s.preedit != "" || s.caret || canceled != 1 || associatedFalse != 1 {
		t.Fatalf("releaseIME state mismatch: %+v canceled=%d assocFalse=%d", s, canceled, associatedFalse)
	}
}
