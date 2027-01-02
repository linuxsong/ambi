package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func imeFieldStyle() Style { return NewStyle().Width(200).Height(32).Build() }

func assertFrameOracle(t *testing.T, hc *headlessCore, where string) {
	t.Helper()
	if hc == nil || hc.win == nil || hc.win.pipeline == nil {
		t.Fatalf("%s: nil headlessCore/pipeline", where)
	}
	if !hc.win.pipeline.verifyIncremental {
		t.Fatalf("%s: assertFrameOracle requires withVerifyIncremental(true)", where)
	}
	if err := lastVerifyErrOf(hc); err != nil {
		t.Fatalf("%s: frame Oracle mismatch: %v", where, err)
	}
}

func assertSettledOracle(t *testing.T, hc *headlessCore, where string) {
	t.Helper()
	hc.SettleSync()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("%s: VerifyIncremental: %v", where, err)
	}
}

func batchCommit(session uint64, value string) platform.IMEBatchOp {
	return platform.IMEBatchOp{Kind: platform.IMEBatchOpCommit, Commit: platform.IMECommitEvent{Session: session, Text: value}}
}

func batchSelect(session uint64, start, end int) platform.IMEBatchOp {
	return platform.IMEBatchOp{Kind: platform.IMEBatchOpSelect, Select: platform.IMESelectEvent{Session: session, Start: start, End: end}}
}

type imeSpyRealWindow struct {
	*fakeRealWindow
	sets   []*platform.TextInput
	onHide func()
}

func (w *imeSpyRealWindow) SetTextInput(ti *platform.TextInput) { w.sets = append(w.sets, ti) }
func (w *imeSpyRealWindow) Hide() {
	if w.onHide != nil {
		w.onHide()
	}
	w.fakeRealWindow.Hide()
}

// runIMERealWindow opens one real-host window, activates it, focuses the
// EditableText with id "ed", and hands control to body.
func runIMERealWindow(t *testing.T, opts WindowOptions, root Element, body func(w *Window, native *imeSpyRealWindow)) {
	t.Helper()
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var native *imeSpyRealWindow
	plat.onNewWindow = func(wo platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		native = &imeSpyRealWindow{fakeRealWindow: &fakeRealWindow{plat: plat, opts: wo, h: h, width: wo.Width, height: wo.Height, scale: 1}}
		return native, nil
	}
	opts.Width, opts.Height = 260, 120
	err := NewApp().runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(opts, root)
		if err != nil {
			return err
		}
		native.h.Frame(platform.FrameInfo{})
		native.h.FocusChanged(true)
		id, err := w.pipeline.tree.lookupByID("ed")
		if err != nil {
			return err
		}
		w.requestFocusNode(id)
		native.h.Frame(platform.FrameInfo{})
		native.h.Frame(platform.FrameInfo{})
		if w.focus.nodeID != id || w.ime.session.id == 0 {
			t.Fatalf("real window field not focused: focus=%v session=%d", w.focus.nodeID, w.ime.session.id)
		}
		body(w, native)
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// P0: a real window has no inbound IME wiring yet, so it must never enable the
// OS IME; a headless window with an injected platform window still does.
func TestIMERealWindowNeverEnablesNativeTextInput(t *testing.T) {
	st := NewTextFieldState("real")
	field := EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle())
	runIMERealWindow(t, WindowOptions{}, field, func(w *Window, native *imeSpyRealWindow) {
		if w.plat == nil || w.activeIMESink() != nil {
			t.Fatalf("real window sink = %v (plat=%v), want nil", w.activeIMESink(), w.plat)
		}
		st.SetText("changed")
		native.h.Frame(platform.FrameInfo{})
		native.h.FocusChanged(false)
		if len(native.sets) != 0 {
			t.Fatalf("real window received SetTextInput: %+v", native.sets)
		}
		if !w.commitsCompositionOnBlur() {
			t.Fatal("a window without an IME sink must keep the default blur-commit policy")
		}
	})

	stH := NewTextFieldState("headless")
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: stH, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	injected := &imeSpyRealWindow{fakeRealWindow: &fakeRealWindow{plat: newFakeRealPlatform(), scale: 1}}
	hc.win.plat = injected
	focusEditableByID(t, hc, "ed")
	if len(injected.sets) == 0 || injected.sets[len(injected.sets)-1] == nil {
		t.Fatalf("headless injected platform window lost SetTextInput: %+v", injected.sets)
	}
	hc.win.plat = nil
	assertSettledOracle(t, hc, "headless injected plat")
}

// P1-1: once a step callback moves focus away, the rest of a compound event is dropped.
func TestIMEBatchStopsWhenStepMovesFocus(t *testing.T) {
	leave := map[string]func(cx *Cx, to *Ref){
		"focus": func(cx *Cx, to *Ref) { to.Focus(cx) },
		"blur":  func(cx *Cx, _ *Ref) { cx.Blur() },
	}
	batches := []struct {
		name string
		want string
		ops  func(session uint64) []platform.IMEBatchOp
	}{
		{"commit_commit", "xyA", func(s uint64) []platform.IMEBatchOp {
			return []platform.IMEBatchOp{batchCommit(s, "A"), batchCommit(s, "B")}
		}},
		{"select_commit", "xy", func(s uint64) []platform.IMEBatchOp {
			return []platform.IMEBatchOp{batchSelect(s, 0, 2), batchCommit(s, "B")}
		}},
		{"commit_with_empty_next_preedit", "xyA", func(s uint64) []platform.IMEBatchOp {
			first := batchCommit(s, "A")
			first.Commit.HasNextPreedit = true
			first.Commit.NextPreedit = platform.PreeditEvent{Session: s}
			return []platform.IMEBatchOp{first, batchCommit(s, "B")}
		}},
	}
	for how, move := range leave {
		for _, tc := range batches {
			t.Run(how+"/"+tc.name, func(t *testing.T) {
				st, other := NewTextFieldState("xy"), NewTextFieldState("o")
				otherRef := NewRef()
				moved := false
				moveOnce := func(cx *Cx) {
					if !moved {
						moved = true
						move(cx, otherRef)
					}
				}
				hc := newIMEHeadless(t, Column(
					EditableText(EditableTextSpec{
						State:             st,
						LineLimits:        SingleLine(),
						OnChange:          func(cx *Cx, _ string) { moveOnce(cx) },
						OnSelectionChange: func(cx *Cx, _ TextSelection) { moveOnce(cx) },
					}).ID("ed").Style(imeFieldStyle()),
					EditableText(EditableTextSpec{State: other, LineLimits: SingleLine()}).ID("other").Ref(otherRef).Style(imeFieldStyle()),
				), 260, 140)
				edID := focusEditableByID(t, hc, "ed")
				st.SetSelection(CollapsedSelection(2))
				assertSettledOracle(t, hc, "before batch")
				moved = false
				session := hc.win.ime.session.id
				hc.win.sendIMEBatchEdit(platform.IMEBatchEditEvent{Session: session, Ops: tc.ops(session)})
				if !moved || st.PeekText() != tc.want {
					t.Fatalf("text = %q (moved=%v), want %q", st.PeekText(), moved, tc.want)
				}
				assertSettledOracle(t, hc, "after batch")
				if hc.FocusedNode() == uint64(edID) || other.PeekText() != "o" {
					t.Fatalf("focus transition corrupted: focus=%d other=%q", hc.FocusedNode(), other.PeekText())
				}
			})
		}
	}
}

// P1-1: an empty preedit arriving while focus is leaving must not drop the
// composition that the blur policy is about to settle.
func TestIMEEmptyPreeditWhileFocusLeavingKeepsComposition(t *testing.T) {
	st := NewTextFieldState("")
	other := NewTextFieldState("")
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()),
		EditableText(EditableTextSpec{State: other, LineLimits: SingleLine()}).ID("other").Style(imeFieldStyle()),
	), 260, 140)
	focusEditableByID(t, hc, "ed")
	otherID, _ := hc.win.pipeline.tree.lookupByID("other")
	session := hc.win.ime.session.id
	hc.win.sendPreedit("nihao", 5)
	hc.Frame()
	hc.Focus(uint64(otherID))
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: session})
	if !hc.win.ime.comp.active || hc.win.ime.comp.text != "nihao" {
		t.Fatalf("empty preedit dropped the leaving composition: %+v", hc.win.ime.comp)
	}
	assertSettledOracle(t, hc, "after blur")
	if st.PeekText() != "nihao" || hc.FocusedNode() != uint64(otherID) {
		t.Fatalf("blur policy lost composition: text=%q focus=%d", st.PeekText(), hc.FocusedNode())
	}

	// A field that stopped accepting IME still discards on any preedit.
	hc.win.sendPreedit("x", 1)
	hc.win.pipeline.tree.arena.resolve(otherID).cold.editable.spec.ReadOnly = true
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: hc.win.ime.session.id})
	if hc.win.ime.comp.active {
		t.Fatal("read-only field kept an active composition")
	}
}

// P1-3: foreign text edits abort every later step; foreign selection edits
// abort only steps carrying absolute offsets or deleting around the selection.
func TestIMECompoundStepsHonorForeignEdits(t *testing.T) {
	resetText := func(st *TextFieldState) { st.SetText("RESET") }
	moveCaret := func(st *TextFieldState) { st.SetSelection(CollapsedSelection(0)) }
	followUp := func(s uint64, ev platform.PreeditEvent) func(w *Window) {
		ev.Session = s
		return func(w *Window) {
			w.sendIMECommit(platform.IMECommitEvent{Session: s, Text: "A", HasNextPreedit: true, NextPreedit: ev})
		}
	}
	batch := func(s uint64, ops ...platform.IMEBatchOp) func(w *Window) {
		return func(w *Window) { w.sendIMEBatchEdit(platform.IMEBatchEditEvent{Session: s, Ops: ops}) }
	}
	cases := []struct {
		name    string
		foreign func(*TextFieldState)
		send    func(session uint64) func(*Window)
		text    string
		comp    string
	}{
		{"batch_select_after_reset", resetText, func(s uint64) func(*Window) {
			return batch(s, batchCommit(s, "A"), batchSelect(s, 0, 5), batchCommit(s, "B"))
		}, "RESET", ""},
		{"batch_commit_after_reset", resetText, func(s uint64) func(*Window) {
			return batch(s, batchCommit(s, "A"), batchCommit(s, "B"))
		}, "RESET", ""},
		{"commit_next_preedit_after_reset", resetText, func(s uint64) func(*Window) {
			return followUp(s, platform.PreeditEvent{Text: "ni"})
		}, "RESET", ""},
		{"preedit_replace_range_after_reset", resetText, func(s uint64) func(*Window) {
			return func(w *Window) {
				w.sendPreeditEvent(platform.PreeditEvent{Session: s, Text: "ni", HasReplaceRange: true, ReplaceEnd: 2})
			}
		}, "RESET", ""},
		{"batch_relative_commit_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			return batch(s, batchCommit(s, "A"), batchCommit(s, "B"))
		}, "BxyA", ""},
		{"batch_absolute_select_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			return batch(s, batchCommit(s, "A"), batchSelect(s, 0, 3), batchCommit(s, "B"))
		}, "xyA", ""},
		{"batch_delete_before_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			del := batchCommit(s, "B")
			del.Commit.DeleteBefore = 3
			return batch(s, batchCommit(s, "A"), del, batchCommit(s, "C"))
		}, "xyA", ""},
		{"batch_delete_after_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			del := batchCommit(s, "")
			del.Commit.DeleteAfter = 3
			return batch(s, batchCommit(s, "A"), del, batchCommit(s, "C"))
		}, "xyA", ""},
		{"batch_delete_before_after_own_edit", func(*TextFieldState) {}, func(s uint64) func(*Window) {
			del := batchCommit(s, "B")
			del.Commit.DeleteBefore = 2
			return batch(s, batchCommit(s, "A"), del, batchCommit(s, "C"))
		}, "xBC", ""},
		{"batch_absolute_preedit_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			return batch(s, batchCommit(s, "A"), platform.IMEBatchOp{
				Kind:    platform.IMEBatchOpPreedit,
				Preedit: platform.PreeditEvent{Session: s, Text: "ni", HasReplaceRange: true, ReplaceEnd: 2},
			})
		}, "xyA", ""},
		{"commit_next_preedit_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			return followUp(s, platform.PreeditEvent{Text: "ni"})
		}, "xyA", "ni"},
		{"commit_absolute_next_preedit_after_caret_move", moveCaret, func(s uint64) func(*Window) {
			return followUp(s, platform.PreeditEvent{Text: "ni", HasReplaceRange: true, ReplaceEnd: 2})
		}, "xyA", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState("xy")
			armed := false
			foreignOnce := func() {
				if armed {
					armed = false
					tc.foreign(st)
				}
			}
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{
				State:             st,
				LineLimits:        SingleLine(),
				OnChange:          func(*Cx, string) { foreignOnce() },
				OnSelectionChange: func(*Cx, TextSelection) { foreignOnce() },
			}).ID("ed").Style(imeFieldStyle()), 260, 100)
			focusEditableByID(t, hc, "ed")
			st.SetSelection(CollapsedSelection(2))
			assertSettledOracle(t, hc, "before event")
			armed = true
			tc.send(hc.win.ime.session.id)(hc.win)
			if armed || st.PeekText() != tc.text || hc.win.ime.comp.text != tc.comp {
				t.Fatalf("text=%q comp=%q (armed=%v), want text=%q comp=%q", st.PeekText(), hc.win.ime.comp.text, armed, tc.text, tc.comp)
			}
			assertSettledOracle(t, hc, "after event")
		})
	}
}

// P1-6: a focus intent the commit phase rejects must not blank the preedit.
func TestIMERejectedFocusIntentKeepsPreeditPainted(t *testing.T) {
	for _, multi := range []bool{false, true} {
		limits := SingleLine()
		if multi {
			limits = MultiLine(2, 3)
		}
		st := NewTextFieldState("a")
		hc := newIMEHeadless(t, Column(
			EditableText(EditableTextSpec{State: st, LineLimits: limits}).ID("ed").Style(NewStyle().Width(200).Height(60).Build()),
			Div().ID("btn").Focusable(true).Disabled(true).Style(imeFieldStyle()),
		), 260, 160, withVerifyIncremental(true))
		edID := focusEditableByID(t, hc, "ed")
		btnID, _ := hc.win.pipeline.tree.lookupByID("btn")
		hc.win.sendPreedit("nihao", 5)
		hc.Frame()
		hc.Focus(uint64(btnID))
		if _, ok := hc.IMEState(); ok {
			t.Fatal("host queries must fail closed while an intent is pending")
		}
		hc.Frame()
		assertFrameOracle(t, hc, "rejected intent")
		ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
		if ec.preedit == nil || ec.preedit.doc != "anihao" || !ec.resolvedSig.preeditActive {
			t.Fatalf("multi=%v: rejected focus intent blanked the preedit: %+v", multi, ec.preedit)
		}
		state, ok := hc.IMEState()
		if !ok || !state.Active || hc.FocusedNode() != uint64(edID) {
			t.Fatalf("multi=%v: IMEState=%+v ok=%v focus=%d", multi, state, ok, hc.FocusedNode())
		}
		assertSettledOracle(t, hc, "after rejected intent")
	}
}

// P1-2: a modal file panel settles the composition when it opens and gives
// text input back when it closes.
func TestFileDialogSettlesAndRestoresIMEComposition(t *testing.T) {
	cases := []struct {
		name    string
		unowned bool
		discard bool
		want    string
	}{
		{"parented_commit", false, false, "ni"},
		{"unowned_commit", true, false, "ni"},
		{"parented_discard", false, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState("")
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100, withVerifyIncremental(true))
			sink := &spyIMESink{}
			hc.win.setIMECaptureHook(sink)
			hc.win.setCommitCompositionOnBlur(!tc.discard)
			focusEditableByID(t, hc, "ed")
			session := hc.win.ime.session.id
			hc.win.sendPreedit("ni", 2)
			hc.Frame()
			hc.HoldFileDialogs(true)
			opts := OpenFileOptions{Parent: hc.win}
			if tc.unowned {
				opts.Parent = nil
			}
			hc.app.OpenFiles(context.Background(), opts, func([]FileHandle, error) {})
			if hc.win.ime.comp.active || hc.win.ime.session.id != 0 || st.PeekText() != tc.want {
				t.Fatalf("panel left IME unsettled: comp=%v session=%d text=%q", hc.win.ime.comp.active, hc.win.ime.session.id, st.PeekText())
			}
			if last := sink.sets[len(sink.sets)-1]; last != nil {
				t.Fatalf("panel left platform text input enabled: %+v", last)
			}
			hc.Frame()
			assertFrameOracle(t, hc, "frame behind panel")
			hc.PendingFileDialogs()[0].CompleteNativeClose()
			hc.Settle()
			if id := hc.win.ime.session.id; id == 0 || id == session {
				t.Fatalf("closing the panel restored session %d (old %d)", id, session)
			}
			if last := sink.sets[len(sink.sets)-1]; last == nil || last.Session != hc.win.ime.session.id {
				t.Fatalf("closing the panel did not re-enable text input: %+v", last)
			}
			hc.win.sendText("z")
			hc.win.sendKey(KeyEvent{Key: KeyBackspace})
			hc.win.sendKey(KeyEvent{Key: KeyBackspace})
			if want := strings.TrimSuffix(tc.want, "i"); st.PeekText() != want {
				t.Fatalf("keys after panel: text=%q, want %q", st.PeekText(), want)
			}
			assertSettledOracle(t, hc, "after panel")
		})
	}
}

func TestFileDialogIMESettlementEdgeCases(t *testing.T) {
	newField := func(onChange func(*Cx, string)) (*TextFieldState, *headlessCore, *spyIMESink) {
		st := NewTextFieldState("")
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine(), OnChange: onChange}).ID("ed").Style(imeFieldStyle()), 260, 100)
		sink := &spyIMESink{}
		hc.win.setIMECaptureHook(sink)
		hc.win.setCommitCompositionOnBlur(true)
		focusEditableByID(t, hc, "ed")
		hc.win.sendPreedit("ni", 2)
		hc.Frame()
		return st, hc, sink
	}

	// A flush in progress forbids callbacks: the composition is discarded and
	// the platform reset is deferred instead of being emitted mid-flush.
	st, hc, sink := newField(nil)
	sets := len(sink.sets)
	hc.win.input.flush.phase = flushRunning
	hc.win.interruptForModalFilePanel()
	if hc.win.ime.comp.active || hc.win.ime.session.id != 0 || st.PeekText() != "" || len(sink.sets) != sets || !hc.win.ime.sync.syncDirty {
		t.Fatalf("flush-time interrupt: comp=%v session=%d text=%q sets=%d->%d dirty=%v",
			hc.win.ime.comp.active, hc.win.ime.session.id, st.PeekText(), sets, len(sink.sets), hc.win.ime.sync.syncDirty)
	}
	hc.win.input.flush = discreteFlushState{}
	assertSettledOracle(t, hc, "after flush-time interrupt")

	// Closing the window from the settlement callback stops the interrupt.
	var hcClose *headlessCore
	stClose, hcClose, _ := newField(func(*Cx, string) { hcClose.win.Close() })
	hcClose.win.interruptForModalFilePanel()
	if !hcClose.win.closed || stClose.PeekText() != "ni" {
		t.Fatalf("close during settlement: closed=%v text=%q", hcClose.win.closed, stClose.PeekText())
	}
}

// P1-4: closing a real window from the composition settled by an in-flight
// hide/deactivate still cancels held pointers and reports the paired
// OnActiveChange(false) (ADR-066), exactly as a plain close does.
func TestIMEReentrantCloseReportsPairedDeactivation(t *testing.T) {
	exits := map[string]func(w *Window, native *imeSpyRealWindow){
		"deactivate": func(_ *Window, native *imeSpyRealWindow) { native.h.FocusChanged(false) },
		"hide":       func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
	}
	for name, exit := range exits {
		t.Run(name, func(t *testing.T) {
			var events []string
			var win *Window
			st := NewTextFieldState("")
			opts := WindowOptions{
				OnActiveChange: func(cx *Cx, active bool) {
					if cx.WindowActive() != active {
						t.Errorf("Cx.WindowActive() = %v inside OnActiveChange(%v)", cx.WindowActive(), active)
					}
					if active {
						events = append(events, "active:true")
						return
					}
					events = append(events, "active:false")
				},
				OnClosed: func() { events = append(events, "closed") },
			}
			field := Column(EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					events = append(events, "change")
					win.Close()
				},
			}).ID("ed").Style(imeFieldStyle()), Div().ID("btn").Style(imeFieldStyle()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					events = append(events, "cancel")
				}
				return true
			}))
			runIMERealWindow(t, opts, field, func(w *Window, native *imeSpyRealWindow) {
				win = w
				w.setCommitCompositionOnBlur(true)
				w.sendPointer(PointerEvent{
					Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
					Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 20, Y: 48},
				})
				w.sendPreedit("ni", 2)
				gen := w.deactivateGen
				exit(w, native)
				if !w.closed || w.active || w.deactivateGen == gen {
					t.Fatalf("closed=%v active=%v deactivateGen=%d->%d", w.closed, w.active, gen, w.deactivateGen)
				}
			})
			if want := []string{"active:true", "change", "cancel", "active:false", "closed"}; !slices.Equal(events, want) {
				t.Fatalf("events = %v, want %v", events, want)
			}
		})
	}
}

// P1-5: input injected by a callback of an exit in progress is judged against
// the requested state, even when that callback goes on to cancel the exit.
func TestIMEExitCallbackInputUsesRequestedState(t *testing.T) {
	exits := []struct {
		name   string
		leave  func(*Window)
		cancel func(*Window)
	}{
		{"deactivate", func(w *Window) { w.setActive(false) }, func(w *Window) { w.setActive(true) }},
		{"hide", func(w *Window) { w.hide() }, func(w *Window) { w.show() }},
	}
	for _, tc := range exits {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState("")
			var hc *headlessCore
			var btnID NodeID
			drop := platform.ExternalDragEvent{
				Kind: platform.ExternalDragDrop, X: 20, Y: 48, Data: platform.ClipboardData{Text: "drop", HasText: true},
				Formats: platform.ClipboardText, Allowed: platform.DragCopy, AllowedSet: true,
			}
			var selections, presses, drops int
			armed := false
			hc = newIMEHeadless(t, Column(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					OnChange: func(*Cx, string) {
						if !armed {
							return
						}
						armed = false
						w := hc.win
						if !w.input.dismissDispatchAborted() {
							t.Error("dismissDispatchAborted() = false while exiting")
						}
						w.sendPointer(PointerEvent{
							Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
							Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 20, Y: 48},
						})
						if w.effectiveHidden() {
							w.deliverExternalDrag(drop)
							if _, _, err := hc.TriggerExternalDragNode(uint64(btnID), uint8(DropCopy)); !errors.Is(err, ErrCanceled) {
								t.Errorf("drag-out while hiding: err = %v, want ErrCanceled", err)
							}
						}
						if w.input.hasPendingWork() {
							t.Error("input admitted while exiting was queued")
						}
						tc.cancel(w)
					},
					OnSelectionChange: func(*Cx, TextSelection) { selections++ },
				}).ID("ed").Style(imeFieldStyle()),
				Div().ID("btn").Style(imeFieldStyle()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							presses++
						}
						return true
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { drops++; return true }),
			), 260, 140)
			focusEditableByID(t, hc, "ed")
			btnID, _ = hc.win.pipeline.tree.lookupByID("btn")
			hc.win.sendPreedit("ni", 2)
			hc.Frame()
			selections, armed = 0, true
			tc.leave(hc.win)
			hc.SettleSync()
			if armed || !hc.win.active || hc.win.hidden {
				t.Fatalf("exit was not canceled: armed=%v active=%v hidden=%v", armed, hc.win.active, hc.win.hidden)
			}
			if presses != 0 || drops != 0 {
				t.Fatalf("input injected while exiting was dispatched: presses=%d drops=%d", presses, drops)
			}
			if st.PeekText() != "ni" || selections != 1 {
				t.Fatalf("exit commit: text=%q selection callbacks=%d, want \"ni\" and 1", st.PeekText(), selections)
			}
			if hc.win.deliverExternalDrag(drop); drops != 1 {
				t.Fatalf("drop after the canceled exit was not delivered: drops=%d", drops)
			}
			assertSettledOracle(t, hc, "after canceled exit")
		})
	}
}

// P1-7: revoking IME eligibility without any layout change repaints that frame.
func TestIMEEligibilityFlipRepaintsPreedit(t *testing.T) {
	// Styles are shared across builds: a rebuilt style would dirty paint by itself.
	base, hover := imeFieldStyle(), NewStyle().Hover(NewStyle().Opacity(0.9).Build()).Build()
	for _, flip := range []string{"read_only", "exclude_focus"} {
		for _, dynamic := range []bool{false, true} {
			name := flip + "/static"
			if dynamic {
				name = flip + "/dynamic"
			}
			t.Run(name, func(t *testing.T) {
				st := NewTextFieldState("a")
				off := NewState(false)
				hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
					revoked := off.Get(cx)
					field := EditableText(EditableTextSpec{
						State:      st,
						LineLimits: SingleLine(),
						ReadOnly:   revoked && flip == "read_only",
					}).ID("ed")
					if dynamic {
						field = field.Style(base, hover)
					} else {
						field = field.Style(base)
					}
					return Div(field).ExcludeFocus(revoked && flip == "exclude_focus")
				}), 260, 100, withVerifyIncremental(true))
				edID := focusEditableByID(t, hc, "ed")
				hc.win.sendPreedit("nihao", 5)
				hc.Frame()
				paints := hc.win.pipeline.counters.Paints
				off.Set(true)
				hc.Frame()
				assertFrameOracle(t, hc, "flip frame")
				ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
				if ec.preedit != nil || hc.win.pipeline.counters.Paints == paints {
					t.Fatalf("flip frame kept stale preedit: preedit=%v paints=%d->%d", ec.preedit != nil, paints, hc.win.pipeline.counters.Paints)
				}
				assertSettledOracle(t, hc, "after flip")
				if hc.win.ime.comp.active || st.PeekText() == "" {
					t.Fatalf("revoked field still composing: %+v text=%q", hc.win.ime.comp, st.PeekText())
				}
			})
		}
	}
}

// P1-8: a modal appearing over (or an overlay turning modal above) the
// composing field hides its preedit in the same frame, wherever the field lives.
func TestOverlayModalHidesComposingPreeditSameFrame(t *testing.T) {
	// Styles are shared across builds: a rebuilt style would dirty paint by itself.
	fieldStyle := NewStyle().Width(200).Height(60).Build()
	panelStyle := NewStyle().Width(60).Height(20).Build()
	for _, host := range []string{"main", "overlay"} {
		for _, start := range []string{"closed", "modeless"} {
			for _, limits := range []LineLimits{SingleLine(), MultiLine(2, 3)} {
				t.Run(fmt.Sprintf("%s/%s/multi=%v", host, start, limits.isMulti()), func(t *testing.T) {
					st := NewTextFieldState("")
					modal := NewState(false)
					hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
						isModal := modal.Get(cx)
						var field Element = EditableText(EditableTextSpec{
							State:       st,
							LineLimits:  limits,
							Placeholder: "type here",
						}).ID("ed").Style(fieldStyle)
						if host == "overlay" {
							inner := field
							field = Overlay(OverlaySpec{Position: &Point{X: 10, Y: 10}, Content: func(*Cx) Element { return inner }})
						}
						if start == "closed" && !isModal {
							return Column(field)
						}
						return Column(field, Overlay(OverlaySpec{
							Modal:    isModal,
							Position: &Point{X: 20, Y: 90},
							Content:  func(*Cx) Element { return Div().Style(panelStyle) },
						}))
					}), 260, 160, withVerifyIncremental(true))
					edID := focusEditableByID(t, hc, "ed")
					hc.win.sendPreedit("nihao", 5)
					hc.Frame()
					ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
					if ec.preedit == nil || ec.placeholderPara != nil {
						t.Fatalf("composing setup: preedit=%v placeholder=%v", ec.preedit != nil, ec.placeholderPara != nil)
					}
					paints := hc.win.pipeline.counters.Paints
					modal.Set(true)
					hc.Frame()
					assertFrameOracle(t, hc, "modal frame")
					if !hc.ModalActive() {
						t.Fatal("overlay did not become modal")
					}
					if ec.preedit != nil || ec.placeholderPara == nil || hc.win.pipeline.counters.Paints == paints {
						t.Fatalf("modal frame: preedit=%v placeholder=%v paints=%d->%d",
							ec.preedit != nil, ec.placeholderPara != nil, paints, hc.win.pipeline.counters.Paints)
					}
					assertSettledOracle(t, hc, "after modal")
					if hc.win.ime.comp.active {
						t.Fatal("blocked field kept its composition")
					}
				})
			}
		}
	}
}

// P2-1: observing SetTextInput does not change the blur-commit policy.
func TestIMEObserverHookKeepsBlurCommitDefault(t *testing.T) {
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: NewTextFieldState(""), LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	if !hc.win.commitsCompositionOnBlur() {
		t.Fatal("default policy must commit")
	}
	hc.SetIMECaptureHook(func(*corebridge.IMETextInputDTO) {}, nil)
	if !hc.win.commitsCompositionOnBlur() {
		t.Fatal("observer-only hook flipped the default policy")
	}
	hc.SetIMECaptureHook(nil, func(uint64) {})
	if !hc.win.commitsCompositionOnBlur() {
		t.Fatal("composition controller hook must commit")
	}
	hc.win.setIMECaptureHook(&spyIMESink{})
	if hc.win.commitsCompositionOnBlur() {
		t.Fatal("a platform sink without CompositionController must not commit by default")
	}
	hc.SetCommitCompositionOnBlur(true)
	if !hc.win.commitsCompositionOnBlur() {
		t.Fatal("explicit policy must win over the sink")
	}
}

// P2-2: a non-empty range inside one multi-byte rune covers that rune.
func TestIMETextRectRangeCoversPartialRune(t *testing.T) {
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: NewTextFieldState("你好"), LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	focusEditableByID(t, hc, "ed")
	full, _, _, _ := hc.win.imeTextRectRange(0, 3)
	for _, rng := range [][2]int{{1, 2}, {2, 1}, {0, 1}, {2, 3}} {
		box, first, last, ok := hc.win.imeTextRectRange(rng[0], rng[1])
		if !ok || first != 0 || last != 3 || box != full || box.W <= 0 {
			t.Fatalf("range %v = (%+v, %d, %d, %v), want (%+v, 0, 3)", rng, box, first, last, ok, full)
		}
	}
	if box, first, last, ok := hc.win.imeTextRectRange(4, 4); !ok || first != 3 || last != 3 || box.W != 0 {
		t.Fatalf("empty range = (%+v, %d, %d, %v), want a caret at 3", box, first, last, ok)
	}
	assertSettledOracle(t, hc, "after queries")

	// The same rule holds for a multi-line document queried before its next frame.
	stMulti := NewTextFieldState("")
	hcMulti := newIMEHeadless(t, EditableText(EditableTextSpec{State: stMulti, LineLimits: MultiLine(2, 3)}).ID("ed").
		Style(NewStyle().Width(200).Height(60).Build()), 260, 100)
	focusEditableByID(t, hcMulti, "ed")
	stMulti.SetText("a\n你好")
	box, first, last, ok := hcMulti.win.imeTextRectRange(3, 4)
	if !ok || first != 2 || last != 5 || box.W <= 0 {
		t.Fatalf("multi-line range = (%+v, %d, %d, %v), want a box over [2, 5)", box, first, last, ok)
	}
	assertSettledOracle(t, hcMulti, "after multi-line query")
}

// P2-3: the click that commits a composition counts toward a double click.
func TestIMECommitClickStartsDoubleClick(t *testing.T) {
	for _, align := range []Align{Center, End} {
		st := NewTextFieldState("")
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").
			Style(NewStyle().Width(200).Height(32).TextAlign(align).Build()), 260, 100)
		focusEditableByID(t, hc, "ed")
		hc.win.sendPreedit("hello", 5)
		hc.Frame()
		box, _, _, ok := hc.win.imeTextRectRange(1, 3)
		if !ok {
			t.Fatal("no preedit geometry")
		}
		pos := Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
		sendEditMouseDown(hc, pos, ModifierNone, 1)
		sendEditMouseUp(hc, pos)
		if st.PeekText() != "hello" {
			t.Fatalf("click did not commit: %q", st.PeekText())
		}
		hc.SettleSync()
		hc.Advance(100 * time.Millisecond)
		sendEditMouseDown(hc, pos, ModifierNone, 2)
		sendEditMouseUp(hc, pos)
		if got := st.PeekSelection().Range(); got != (TextRange{End: 5}) {
			t.Fatalf("align %v: double click selected %+v, want the word", align, got)
		}
		assertSettledOracle(t, hc, "after double click")
	}
}

// P2-4: a preedit rebased by a commit restarts from the committed scroll
// offset, both in queries before the next frame and in that frame.
func TestIMEQueryScrollIgnoresStalePreeditBase(t *testing.T) {
	st := NewTextFieldState(strings.Repeat("w", 60))
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100, withVerifyIncremental(true))
	edID := focusEditableByID(t, hc, "ed")
	st.SetSelection(CollapsedSelection(0))
	assertSettledOracle(t, hc, "caret at start")
	long := strings.Repeat("W", 60)
	hc.win.sendPreedit(long, len(long))
	hc.Frame()
	ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
	if ec.preedit.committedScrollX < 100 || ec.committedScrollX > 1 {
		t.Fatalf("setup scroll: preedit=%v committed=%v", ec.preedit.committedScrollX, ec.committedScrollX)
	}
	session := hc.win.ime.session.id
	hc.win.sendIMECommit(platform.IMECommitEvent{
		Session: session, FromComposition: true, Text: "ab", HasNextPreedit: true,
		NextPreedit: platform.PreeditEvent{Session: session, Text: "cd"},
	})
	before, _, _, ok := hc.win.imeTextRectRange(0, 2)
	if !ok || !hc.win.ime.queryCache.valid {
		t.Fatalf("query before frame: ok=%v cached=%v", ok, hc.win.ime.queryCache.valid)
	}
	if again, _, _, _ := hc.win.imeTextRectRange(0, 2); again != before {
		t.Fatalf("cached query = %+v, want %+v", again, before)
	}
	geom := imeFieldGeometryForTest(hc, edID)
	if anchor, ok := hc.win.imeAnchorRect(); !ok || anchor.X < geom.X || anchor.X > geom.X+geom.Width {
		t.Fatalf("anchor = %+v (ok=%v), want it inside %+v", anchor, ok, geom)
	}
	if before.X < geom.X {
		t.Fatalf("query kept the stale preedit scroll: box=%+v field=%+v", before, geom)
	}
	hc.Frame()
	assertFrameOracle(t, hc, "rebased preedit frame")
	if after, _, _, _ := hc.win.imeTextRectRange(0, 2); after != before {
		t.Fatalf("query and frame disagree on scroll: before=%+v after=%+v", before, after)
	}
	assertSettledOracle(t, hc, "after rebase")
}

func imeFieldGeometryForTest(hc *headlessCore, id NodeID) Rect {
	n := hc.win.pipeline.tree.arena.resolve(id)
	return shiftRectToWindowCoords(hc.win.pipeline.tree, n, editableContentRect(n))
}

// A composing row that VirtualScroll retires drops its composition like any
// unmounted field, and a pinned one keeps composing; IME state and the Oracle
// agree in the scroll frame either way.
func TestIMEVirtualScrollRowRetirementClearsComposition(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned=%v", pinned), func(t *testing.T) {
			st := NewTextFieldState("")
			ctrl := NewScrollController()
			rowStyle := NewStyle().Width(200).Height(30).Build()
			hc := newIMEHeadless(t, VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ItemCount:  100,
				ItemExtent: 30,
				PinFocused: pinned,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(rowStyle)
					}
					return Div().Style(rowStyle)
				},
			}).Style(NewStyle().Width(200).Height(90).Build()), 260, 120, withVerifyIncremental(true))
			edID := focusEditableByID(t, hc, "ed")
			hc.win.sendPreedit("ni", 2)
			hc.Frame()
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 1500, ScrollOptions{})
			hc.Frame()
			assertFrameOracle(t, hc, "scroll frame")
			assertSettledOracle(t, hc, "after scroll")
			if ctrl.Offset().Y != 1500 || (hc.win.pipeline.tree.arena.resolve(edID) != nil) != pinned {
				t.Fatalf("row retirement setup: offset=%+v", ctrl.Offset())
			}
			if hc.win.ime.comp.active != pinned || (hc.win.ime.session.id != 0) != pinned || st.PeekText() != "" {
				t.Fatalf("comp=%v session=%d text=%q", hc.win.ime.comp.active, hc.win.ime.session.id, st.PeekText())
			}
		})
	}
}
