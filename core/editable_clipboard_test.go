package core

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type pasteWrapperComp struct {
	build func(*Cx) Element
}

func (c *pasteWrapperComp) Build(cx *Cx) Element {
	return c.build(cx)
}

func TestEditableTextAsyncPasteAfterCommittedFrame(t *testing.T) {
	st := NewTextFieldState("")
	var changes []string
	var selChanges []TextSelection
	hc := newEditableTestHC(Func(func(*Cx) Element {
		return EditableText(EditableTextSpec{
			State: st,
			OnChange: func(_ *Cx, v string) {
				changes = append(changes, v)
			},
			OnSelectionChange: func(_ *Cx, sel TextSelection) {
				selChanges = append(selChanges, sel)
			},
		}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	// Commit at least one full frame so commitGen >= 1 (exposing the Neon P0-1 regression
	// where missing enterInputDispatch caused dispatchRevoked() == true).
	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(edID))
	hc.Settle()
	if hc.win.input.commitGen == 0 {
		t.Fatal("expected commitGen >= 1 before Mod+V")
	}

	if err := hc.app.WriteClipboard(TextPackage("hello")); err != nil {
		t.Fatal(err)
	}
	mod := modKeyForOS(runtime.GOOS)
	// Double rapid Mod+V without intervening Settle: both pastes succeed to "hellohello"
	// with two independent Undo steps.
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
	hc.Settle()
	if st.PeekText() != "hellohello" {
		t.Fatalf("double Mod+V text = %q, want hellohello", st.PeekText())
	}
	if len(changes) != 2 || len(selChanges) != 2 {
		t.Fatalf("callbacks changes=%v sel=%v, want 2/2", changes, selChanges)
	}
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	if st.PeekText() != "hello" {
		t.Fatalf("first undo text = %q, want hello", st.PeekText())
	}
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	if st.PeekText() != "" {
		t.Fatalf("second undo text = %q, want empty", st.PeekText())
	}
	hc.Settle()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("incremental verify error: %v", err)
	}
	assertNoVerifyErr(t, hc)
}

func TestEditableTextAsyncPasteBlockedByInactiveOrHidden(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)
	for _, mode := range []string{"inactive", "hidden", "readonly", "readonly_roundtrip", "focus_change", "onpaste_edit", "onpaste_swap_readonly", "read_error", "read_canceled", "empty_no_hastext", "invalid_utf8", "filter_reject", "filter_err"} {
		t.Run(mode, func(t *testing.T) {
			st := NewTextFieldState("base")
			readOnly := NewState(false)
			var filterMode string
			var onPasteFn func(*Cx, PasteEvent) bool
			hc := newEditableTestHC(Func(func(cx *Cx) Element {
				return Column(
					EditableText(EditableTextSpec{
						State:    st,
						ReadOnly: readOnly.Get(cx),
						OnPaste: func(c *Cx, ev PasteEvent) bool {
							if onPasteFn != nil {
								return onPasteFn(c, ev)
							}
							return false
						},
						InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
							switch filterMode {
							case "reject":
								return "", ch.OldSelection, false
							case "err":
								return string([]byte{0xff}), ch.NewSelection, true
							default:
								return ch.NewText, ch.NewSelection, true
							}
						},
					}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
					Div().ID("other").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				)
			}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()

			plat := &stubRichPlatform{holdRead: true}
			hc.app.attachPlatform(plat)
			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			otherID, _ := hc.win.pipeline.tree.lookupByID("other")
			hc.Focus(uint64(edID))
			hc.Settle()

			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			if plat.heldDone == nil {
				t.Fatal("expected held clipboard read")
			}

			switch mode {
			case "inactive":
				hc.win.setActive(false)
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "hidden":
				hc.win.hide()
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "readonly":
				readOnly.Set(true)
				hc.SettleSync()
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "readonly_roundtrip":
				// P1-7: ReadOnly false -> true -> false round-trip bumps pasteEpoch
				// so in-flight async paste from before the toggle is silently discarded.
				readOnly.Set(true)
				hc.SettleSync()
				readOnly.Set(false)
				hc.SettleSync()
				plat.heldDone(platform.ClipboardData{Text: "STALE_RO", HasText: true}, nil)
			case "focus_change":
				hc.Focus(uint64(otherID))
				hc.SettleSync()
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "onpaste_edit":
				onPasteFn = func(*Cx, PasteEvent) bool {
					st.SetText("edited-in-onpaste")
					return false
				}
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "onpaste_swap_readonly":
				onPasteFn = func(*Cx, PasteEvent) bool {
					readOnly.Set(true)
					node := hc.win.pipeline.tree.arena.resolve(edID)
					node.cold.editable.spec.ReadOnly = true
					hc.win.pipeline.tree.markDirty(node, dirtySemantics)
					return false
				}
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "read_error":
				plat.heldDone(platform.ClipboardData{}, ErrUnavailable)
			case "read_canceled":
				plat.heldDone(platform.ClipboardData{}, ErrCanceled)
			case "empty_no_hastext":
				plat.heldDone(platform.ClipboardData{Text: "", HasText: false}, nil)
			case "invalid_utf8":
				plat.heldDone(platform.ClipboardData{Text: string([]byte{0xff}), HasText: true}, nil)
			case "filter_reject":
				filterMode = "reject"
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			case "filter_err":
				filterMode = "err"
				plat.heldDone(platform.ClipboardData{Text: "X", HasText: true}, nil)
			}
			hc.Settle()

			switch mode {
			case "onpaste_edit":
				if st.PeekText() != "edited-in-onpaste" {
					t.Fatalf("mode %s text = %q", mode, st.PeekText())
				}
			case "read_error", "invalid_utf8", "filter_err":
				if st.PeekText() != "base" || len(hc.Errors()) == 0 {
					t.Fatalf("mode %s text=%q errs=%v, want base + error", mode, st.PeekText(), hc.Errors())
				}
			case "read_canceled":
				if st.PeekText() != "base" || len(hc.Errors()) != 0 {
					t.Fatalf("mode %s text=%q errs=%v, want base + 0 errors", mode, st.PeekText(), hc.Errors())
				}
			default:
				if st.PeekText() != "base" {
					t.Fatalf("mode %s text = %q, want base", mode, st.PeekText())
				}
			}
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("mode %s incremental verify error: %v", mode, err)
			}
		})
	}
}

func TestEditableTextAsyncPasteInvalidatedByArrowKeyAndSelectAll(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)
	for _, action := range []string{"arrow_left", "home", "mod_a", "manual_type", "undo", "set_selection", "pending_focus"} {
		t.Run(action, func(t *testing.T) {
			st := NewTextFieldState("abcd")
			st.SetSelection(CollapsedSelection(2))
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return Column(
					EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
					Div().ID("other").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				)
			}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()

			plat := &stubRichPlatform{holdRead: true}
			hc.app.attachPlatform(plat)
			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			otherID, _ := hc.win.pipeline.tree.lookupByID("other")
			hc.Focus(uint64(edID))
			hc.Settle()

			if action == "undo" {
				hc.SendText("!")
				hc.Settle()
			}
			beforeText := st.PeekText()
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			if plat.heldDone == nil {
				t.Fatal("expected held read")
			}

			switch action {
			case "arrow_left":
				hc.win.sendKey(KeyEvent{Key: KeyLeft})
			case "home":
				hc.win.sendKey(editableLineStartKey())
			case "mod_a":
				hc.win.sendKey(KeyEvent{Key: "a", Modifiers: mod})
			case "manual_type":
				hc.SendText("Z")
				beforeText = st.PeekText()
			case "undo":
				hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
				beforeText = st.PeekText()
			case "set_selection":
				st.SetSelection(CollapsedSelection(0))
			case "pending_focus":
				hc.Focus(uint64(otherID)) // pending focus intent without settling yet
			}

			plat.heldDone(platform.ClipboardData{Text: "PASTE", HasText: true}, nil)
			hc.Settle()
			if st.PeekText() != beforeText {
				t.Fatalf("action %s failed to invalidate in-flight paste: got %q want %q", action, st.PeekText(), beforeText)
			}
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("action %s incremental verify error: %v", action, err)
			}
			assertNoVerifyErr(t, hc)
		})
	}
}

func TestEditableTextPasteCancelledOnEditorOrComponentUnmount(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)

	for _, unmountKind := range []string{"editor_node", "enclosing_component"} {
		t.Run(unmountKind, func(t *testing.T) {
			st := NewTextFieldState("x")
			show := NewState(true)
			var siblingCx *Cx
			var siblingGot string
			hc := newEditableTestHC(Func(func(cx *Cx) Element {
				return Column(
					Mount(func(ic *InitContext) *mountHookComp {
						return &mountHookComp{onMount: func(c *Cx) { siblingCx = c }}
					}),
					func() Element {
						if !show.Get(cx) {
							return Div()
						}
						if unmountKind == "editor_node" {
							return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
						}
						return Mount(func(ic *InitContext) *pasteWrapperComp {
							return &pasteWrapperComp{
								build: func(*Cx) Element {
									return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
								},
							}
						})
					}(),
				)
			}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()

			plat := &stubRichPlatform{holdRead: true}
			hc.app.attachPlatform(plat)
			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			hc.Focus(uint64(edID))
			hc.Settle()

			// Start Mod+V read (platform will NEVER reply!) + sibling component read.
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			siblingCx.ReadClipboard(context.Background(), DataFormatText, func(_ *Cx, pkg DataPackage, err error) {
				if err == nil {
					siblingGot = pkg.Text
				}
			})
			siblingDone := plat.heldDone

			// Unmount editor or enclosing component: cancelByOwner must cancel paste read
			// immediately without harming sibling read.
			show.Set(false)
			hc.SettleSync()
			if hc.win.async.pending.Load() != 1 {
				t.Fatalf("%s unmount pending = %d, want 1 (only sibling)", unmountKind, hc.win.async.pending.Load())
			}
			siblingDone(platform.ClipboardData{Text: "sib-alive", HasText: true}, nil)
			hc.Settle()
			if siblingGot != "sib-alive" || st.PeekText() != "x" || hc.win.async.pending.Load() != 0 {
				t.Fatalf("%s unmount result: sib=%q text=%q pending=%d", unmountKind, siblingGot, st.PeekText(), hc.win.async.pending.Load())
			}
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("%s incremental verify error: %v", unmountKind, err)
			}
			assertNoVerifyErr(t, hc)
		})
	}
}

func textPasteData(s string) platform.PasteData {
	var pd platform.PasteData
	pd.Text = s
	pd.HasText = true
	return pd
}

func TestWindowDeliverPasteQueueInactiveOnPasteAndEmptyHasText(t *testing.T) {
	// Nil/closed window guard.
	var nilWin *Window
	nilWin.deliverPaste(textPasteData("x"))
	nilWin.bumpActiveEditPasteEpoch()

	st := NewTextFieldState("")
	readOnly := NewState(false)
	var onPasteEvents []string
	var blockPaste bool
	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{
			State:    st,
			ReadOnly: readOnly.Get(cx),
			OnPaste: func(c *Cx, ev PasteEvent) bool {
				onPasteEvents = append(onPasteEvents, ev.Text)
				return blockPaste
			},
		}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	// Unfocused deliverPaste is safely ignored.
	hc.win.deliverPaste(textPasteData("unfocused"))
	if st.PeekText() != "" {
		t.Fatalf("unfocused deliverPaste mutated text: %q", st.PeekText())
	}

	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(edID))
	hc.Settle()

	// Empty HasText=true reaches OnPaste with empty string without mutating text.
	hc.win.deliverPaste(textPasteData(""))
	if len(onPasteEvents) != 1 || onPasteEvents[0] != "" || st.PeekText() != "" {
		t.Fatalf("empty HasText deliverPaste: events=%v text=%q", onPasteEvents, st.PeekText())
	}
	// Empty HasText=false is ignored (never reaches OnPaste).
	hc.win.deliverPaste(platform.PasteData{})
	if len(onPasteEvents) != 1 {
		t.Fatalf("empty HasText=false reached OnPaste: %v", onPasteEvents)
	}

	// Normal deliverPaste inserts text; OnPaste returning true blocks insertion.
	hc.win.deliverPaste(textPasteData("dom"))
	if st.PeekText() != "dom" {
		t.Fatalf("deliverPaste text = %q, want dom", st.PeekText())
	}
	blockPaste = true
	hc.win.deliverPaste(textPasteData("blocked"))
	if st.PeekText() != "dom" {
		t.Fatalf("blocked deliverPaste mutated text: %q", st.PeekText())
	}
	blockPaste = false

	// Invalid UTF-8 reports window error without mutating text.
	errBefore := len(hc.Errors())
	hc.win.deliverPaste(textPasteData(string([]byte{0xff})))
	if len(hc.Errors()) <= errBefore || st.PeekText() != "dom" {
		t.Fatalf("invalid UTF-8 deliverPaste: errs=%d->%d text=%q", errBefore, len(hc.Errors()), st.PeekText())
	}

	// Busy period queuing: deliverPaste while dispatchDepth > 0 queues and replays at safe exit!
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	hc.win.deliverPaste(textPasteData("!"))
	if st.PeekText() != "dom" || !hc.win.input.hasPendingInputs() {
		t.Fatalf("busy deliverPaste did not queue: text=%q pending=%t", st.PeekText(), hc.win.input.hasPendingInputs())
	}
	hc.win.finishInputDispatch(true)
	hc.win.drainPendingInputsAtSafeExit()
	if st.PeekText() != "dom!" {
		t.Fatalf("queued deliverPaste did not replay: text=%q, want dom!", st.PeekText())
	}

	// Deferred by pending postEvents generated during prepareDiscreteInput:
	// deliverPaste pushes back to front and replays after postEvents flush.
	hc.Settle()
	hc.app.post(func() {
		hc.win.pipeline.enqueuePostEvent(func() {})
	})
	hc.win.deliverPaste(textPasteData("?"))
	if !hc.win.input.hasPendingInputs() || st.PeekText() != "dom!" {
		t.Fatalf("expected deliverPaste to defer via postEvents: pending=%t text=%q", hc.win.input.hasPendingInputs(), st.PeekText())
	}
	hc.win.flushPostAndPendingAtSafeExit()
	if st.PeekText() != "dom!?" {
		t.Fatalf("deferred deliverPaste text = %q, want dom!?", st.PeekText())
	}

	// Single-line paste of pure line breaks is accepted with no change (commitPreparedEditKeepPasteRev no-op).
	hc.win.deliverPaste(textPasteData("\r\n"))
	if st.PeekText() != "dom!?" {
		t.Fatalf("newline-only single-line paste mutated text: %q", st.PeekText())
	}

	// Pending focus intent rejects paste at applyEditablePastePayload entry guard.
	// Note: deliverPaste enters input dispatch so dispatchRevoked() is false,
	// while pending blur makes w.focus.pending.kind != focusIntentNone.
	hc.Blur()
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	hc.win.dispatchPasteEvent(textPasteData("blur"))
	hc.win.finishInputDispatch(true)
	if st.PeekText() != "dom!?" {
		t.Fatalf("paste during pending blur mutated text: %q", st.PeekText())
	}
	hc.Focus(uint64(edID))
	hc.Settle()

	// Inactive and hidden drop at top level with 0 enqueue!
	hc.win.setActive(false)
	hc.win.deliverPaste(textPasteData("drop1"))
	if hc.win.input.hasPendingInputs() || st.PeekText() != "dom!?" {
		t.Fatal("inactive deliverPaste enqueued or mutated")
	}
	hc.win.setActive(true)
	hc.win.hide()
	hc.win.deliverPaste(textPasteData("drop2"))
	if hc.win.input.hasPendingInputs() || st.PeekText() != "dom!?" {
		t.Fatal("hidden deliverPaste enqueued or mutated")
	}
	hc.win.show()

	// ReadOnly ignores deliverPaste cleanly.
	readOnly.Set(true)
	hc.Settle()
	hc.win.deliverPaste(textPasteData("ro"))
	if st.PeekText() != "dom!?" {
		t.Fatalf("ReadOnly deliverPaste mutated: %q", st.PeekText())
	}

	// Verify deferred async paste when postEvents pending + stale context after prepareDiscreteInput.
	readOnly.Set(false)
	hc.Settle()
	hc.app.post(func() {
		hc.win.pipeline.enqueuePostEvent(func() {})
	})
	deferredEntry := &asyncPasteEntry{
		ctx: pasteContext{
			targetID: edID,
			state:    st,
			epoch:    hc.win.focus.activeEdit.pasteEpoch,
			editRev:  st.pasteEditRev,
			focusSeq: hc.win.focus.pendingSeq,
		},
	}
	hc.win.async.pasteQueue = append(hc.win.async.pasteQueue, deferredEntry)
	hc.win.onEditablePasteReadDone(deferredEntry, TextPackage("+"), nil)
	if !hc.win.input.hasPendingInputs() || st.PeekText() != "dom!?" {
		t.Fatalf("expected onEditablePasteReadDone to defer via postEvents: pending=%t text=%q", hc.win.input.hasPendingInputs(), st.PeekText())
	}
	hc.win.flushPostAndPendingAtSafeExit()
	if st.PeekText() != "dom!?+" {
		t.Fatalf("deferred async paste text = %q, want dom!?+", st.PeekText())
	}
	staleCtx := pasteContext{
		targetID: edID,
		state:    st,
		epoch:    hc.win.focus.activeEdit.pasteEpoch + 99,
		editRev:  st.pasteEditRev,
		focusSeq: hc.win.focus.pendingSeq,
	}
	staleAP := &pendingAsyncPaste{
		pasteContext: staleCtx,
		text:         "stale",
	}
	if deferred := hc.win.dispatchAsyncPasteSync(staleAP); deferred || st.PeekText() != "dom!?+" {
		t.Fatalf("stale dispatchAsyncPasteSync mutated text: deferred=%t text=%q", deferred, st.PeekText())
	}
	// Nested dispatchDepth > 0 and !completed branches of finishInputDispatch.
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	hc.win.finishInputDispatch(true)  // dispatchDepth == 1 -> early return
	hc.win.finishInputDispatch(false) // dispatchDepth == 0, !completed -> wakeIfPendingDeferredWork
	hc.Settle()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("deliverPaste incremental verify error: %v", err)
	}
	assertNoVerifyErr(t, hc)

	// Closed window deliverPaste is a safe UI-thread no-op (after checkUIThread).
	closedHC := newEditableTestHC(Div(), nil, 200, 120, 1, LayoutDirectionLeftToRight, true)
	closedHC.Close()
	closedHC.win.deliverPaste(textPasteData("closed"))
}

func TestEditableTextCopyAndCutTransactions(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)
	st := NewTextFieldState("hello")
	filterCalls := 0
	hc := newEditableTestHC(Func(func(*Cx) Element {
		return Column(
			EditableText(EditableTextSpec{
				State: st,
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					filterCalls++
					return ch.NewText, ch.NewSelection, true
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
			Div().ID("other").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
		)
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	otherID, _ := hc.win.pipeline.tree.lookupByID("other")
	hc.Focus(uint64(edID))
	hc.Settle()

	// 1. Copy write error reports App.OnError.
	mem := hc.app.clipboard.ensureMem(hc.app)
	st.SetSelection(TextSelection{Anchor: 0, Focus: 5})
	mem.writeErr = ErrUnavailable
	errBefore := len(hc.Errors())
	hc.win.sendKey(KeyEvent{Key: "c", Modifiers: mod})
	if len(hc.Errors()) != errBefore+1 {
		t.Fatalf("Copy write error did not report window error: %v", hc.Errors())
	}

	// 2. Cut write error reports error and refuses to delete source text (filter ran once).
	filterCalls = 0
	hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
	if len(hc.Errors()) != errBefore+2 || st.PeekText() != "hello" || filterCalls != 1 {
		t.Fatalf("Cut write error failed: errs=%d text=%q filterCalls=%d", len(hc.Errors()), st.PeekText(), filterCalls)
	}
	mem.writeErr = nil

	// 3. Reentrant OnClipboardChange mutating text during Cut triggers ABA check and skips deletion!
	unsubTextABA := hc.app.OnClipboardChange(func(DataFormat) {
		st.SetText("mutated-reentrantly")
	})
	hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
	unsubTextABA()
	if st.PeekText() != "mutated-reentrantly" {
		t.Fatalf("Cut ABA check did not skip deletion after reentrant text edit: %q", st.PeekText())
	}

	// 4. Reentrant OnClipboardChange requesting focus change during Cut triggers pendingSeq check and skips deletion!
	st.SetText("world")
	st.SetSelection(TextSelection{Anchor: 0, Focus: 5})
	unsubFocusABA := hc.app.OnClipboardChange(func(DataFormat) {
		hc.Focus(uint64(otherID))
	})
	hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
	unsubFocusABA()
	hc.Settle()
	if st.PeekText() != "world" {
		t.Fatalf("Cut pendingSeq check did not skip deletion after reentrant focus intent: %q", st.PeekText())
	}

	// 5. Async Cut + Mod+Z restores text cleanly.
	hc.Focus(uint64(edID))
	hc.Settle()
	mem.setAsyncMode(true)
	st.SetSelection(TextSelection{Anchor: 0, Focus: 5})
	hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
	if st.PeekText() != "" {
		t.Fatalf("async Cut text = %q, want empty", st.PeekText())
	}
	mem.settleAsyncWrite(nil)
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	if st.PeekText() != "world" {
		t.Fatalf("Undo after async Cut text = %q, want world", st.PeekText())
	}

	// P1-8: Exercise isCutCommitStillValid and applyEditablePasteInsert inside a
	// real active input dispatch with concrete zero-side-effect assertions so both
	// mismatched-state and missing/non-editable target branches are genuinely hit.
	textBefore := st.PeekText()
	errsBefore := len(hc.Errors())
	secureGen := hc.win.pipeline.tree.arena.resolve(edID).editableCold().secureGen
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	if hc.win.isCutCommitStillValid(NodeID(999999), st, preparedFilteredEdit{}, hc.win.focus.pendingSeq, secureGen) {
		t.Fatal("isCutCommitStillValid must reject non-focused/non-existent targetID")
	}
	if hc.win.isCutCommitStillValid(edID, NewTextFieldState("other"), preparedFilteredEdit{}, hc.win.focus.pendingSeq, secureGen) {
		t.Fatal("isCutCommitStillValid must reject mismatched TextFieldState")
	}
	otherState := NewTextFieldState("mismatch")
	hc.win.applyEditablePastePayload(hc.win.pipeline.tree, pasteContext{
		targetID: edID,
		state:    otherState,
		epoch:    hc.win.focus.activeEdit.pasteEpoch,
		editRev:  otherState.pasteEditRev,
		focusSeq: hc.win.focus.pendingSeq,
	}, "x")
	hc.win.applyEditablePasteInsert(hc.win.pipeline.tree, NodeID(999999), "x")
	hc.win.finishInputDispatch(true)
	if st.PeekText() != textBefore || len(hc.Errors()) != errsBefore {
		t.Fatalf("missing/mismatched guard checks had side effects: text=%q->%q errs=%d->%d", textBefore, st.PeekText(), errsBefore, len(hc.Errors()))
	}
	// Focus a non-editable Div node so w.focus.nodeID == otherID passes the focus
	// check and resolveLiveEditable(otherID) == nil hits !isWritableEditableForState(nil, st).
	hc.Focus(uint64(otherID))
	hc.Settle()
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	if hc.win.isCutCommitStillValid(otherID, st, preparedFilteredEdit{}, hc.win.focus.pendingSeq, secureGen) {
		t.Fatal("isCutCommitStillValid must reject focused non-editable node")
	}
	// P2-3: Construct focused-matching missing-node state so targetID == w.focus.nodeID
	// passes the first guard and resolveLiveEditable(missingID) == nil hits missing-node.
	savedFocus := hc.win.focus.nodeID
	hc.win.focus.nodeID = NodeID(999999)
	if hc.win.isCutCommitStillValid(NodeID(999999), st, preparedFilteredEdit{}, hc.win.focus.pendingSeq, secureGen) {
		hc.win.focus.nodeID = savedFocus
		t.Fatal("isCutCommitStillValid must reject focused missing node")
	}
	hc.win.focus.nodeID = savedFocus
	hc.win.finishInputDispatch(true)
	if st.PeekText() != textBefore || len(hc.Errors()) != errsBefore {
		t.Fatalf("non-editable/missing node guard check had side effects: text=%q errs=%d", st.PeekText(), len(hc.Errors()))
	}

	// Verify dispatchPasteSync returns false when prepareDiscreteInput fails (inactive window).
	hc.win.setActive(false)
	if hc.win.dispatchPasteSync(platform.PasteData{}) || hc.win.dispatchAsyncPasteSync(&pendingAsyncPaste{}) {
		t.Fatal("inactive dispatchPasteSync/dispatchAsyncPasteSync should return false")
	}
	hc.win.setActive(true)
	hc.Settle()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("Copy/Cut incremental verify error: %v", err)
	}
	assertNoVerifyErr(t, hc)
	if errors.Is(ErrCanceled, ErrUnavailable) {
		t.Fatal("sentinel errors must be distinct")
	}
}

func TestEditableTextAsyncPasteFIFOOrderingAndSyncCancel(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)

	// 1. Out-of-order completion (B completes before A): commits strictly in FIFO
	//    key-press order ("XAB") with two independent Undo steps.
	t.Run("out_of_order_fifo_XAB", func(t *testing.T) {
		st := NewTextFieldState("X")
		st.SetSelection(CollapsedSelection(1))
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		if len(plat.heldDones) != 2 {
			t.Fatalf("expected 2 held async paste reads, got %d", len(plat.heldDones))
		}
		doneA, doneB := plat.heldDones[0], plat.heldDones[1]

		// B completes first: must stay buffered without mutating text yet.
		doneB(platform.ClipboardData{Text: "B", HasText: true}, nil)
		hc.SettleSync()
		if st.PeekText() != "X" {
			t.Fatalf("out-of-order B committed prematurely: %q", st.PeekText())
		}
		// A completes second: flushes A then buffered B -> "XAB".
		doneA(platform.ClipboardData{Text: "A", HasText: true}, nil)
		hc.Settle()
		if st.PeekText() != "XAB" {
			t.Fatalf("FIFO out-of-order paste text = %q, want XAB", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
		if st.PeekText() != "XA" {
			t.Fatalf("first undo text = %q, want XA", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
		if st.PeekText() != "X" {
			t.Fatalf("second undo text = %q, want X", st.PeekText())
		}
		hc.Settle()
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("incremental verify error: %v", err)
		}
		assertNoVerifyErr(t, hc)
	})

	// 2. Error or Cancel on earlier request advances watermark and still flushes buffered B.
	for _, firstErr := range []error{ErrUnavailable, ErrCanceled} {
		name := "first_error_advances_watermark"
		if errors.Is(firstErr, ErrCanceled) {
			name = "first_cancel_advances_watermark"
		}
		t.Run(name, func(t *testing.T) {
			st := NewTextFieldState("X")
			st.SetSelection(CollapsedSelection(1))
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
			}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()

			plat := &stubRichPlatform{holdRead: true}
			hc.app.attachPlatform(plat)
			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			hc.Focus(uint64(edID))
			hc.Settle()

			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			doneA, doneB := plat.heldDones[0], plat.heldDones[1]

			doneB(platform.ClipboardData{Text: "B", HasText: true}, nil)
			hc.SettleSync()
			errBefore := len(hc.Errors())
			doneA(platform.ClipboardData{}, firstErr)
			hc.Settle()
			if st.PeekText() != "XB" {
				t.Fatalf("buffered B not flushed after %v: text=%q", firstErr, st.PeekText())
			}
			wantErrDelta := 1
			if errors.Is(firstErr, ErrCanceled) {
				wantErrDelta = 0
			}
			if len(hc.Errors())-errBefore != wantErrDelta {
				t.Fatalf("error delta after %v = %d, want %d", firstErr, len(hc.Errors())-errBefore, wantErrDelta)
			}
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("incremental verify error: %v", err)
			}
			assertNoVerifyErr(t, hc)
		})
	}

	// 3. Newer synchronous deliverPaste bumps pasteEpoch, clears pending FIFO, and
	//    cancels earlier in-flight asynchronous Mod+V reads cleanly without blocking.
	t.Run("sync_deliverPaste_cancels_earlier_async_paste", func(t *testing.T) {
		st := NewTextFieldState("X")
		st.SetSelection(CollapsedSelection(1))
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		doneOld1, doneOld2 := plat.heldDones[0], plat.heldDones[1]
		// Buffer doneOld2 in pasteQueue before sync deliverPaste arrives.
		doneOld2(platform.ClipboardData{Text: "OLD2", HasText: true}, nil)
		hc.SettleSync()
		if len(hc.win.async.pasteQueue) != 2 || !hc.win.async.pasteQueue[1].ready {
			t.Fatalf("expected 2 entries with entry[1] ready in pasteQueue, got len=%d", len(hc.win.async.pasteQueue))
		}

		// Sync deliverPaste commits immediately, aborts both earlier reads, and drops pending to 0 WITHOUT invoking doneOld1!
		hc.win.deliverPaste(textPasteData("SYNC"))
		if st.PeekText() != "XSYNC" || len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
			t.Fatalf("sync deliverPaste state: text=%q queued=%d pending=%d",
				st.PeekText(), len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
		}

		// Late completion of doneOld1 is dropped silently.
		doneOld1(platform.ClipboardData{Text: "OLD1", HasText: true}, nil)
		hc.Settle()
		if st.PeekText() != "XSYNC" || len(hc.Errors()) != 0 {
			t.Fatalf("stale async paste leaked after sync deliverPaste: text=%q errs=%v", st.PeekText(), hc.Errors())
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("incremental verify error: %v", err)
		}
		assertNoVerifyErr(t, hc)
	})
}

func TestEditableTextPasteQueueTriggersAndReentrancyR3(t *testing.T) {
	// Size guard: windowAsyncState MUST stay exactly 88 B on 64-bit platforms (0 B bloat).
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(windowAsyncState{}); got != 88 {
			t.Fatalf("windowAsyncState size = %d B, want 88 B", got)
		}
	}

	mod := modKeyForOS(runtime.GOOS)

	// Trigger A1: Focused EditableText with GlobalKey migrates from Component A to Component B
	// while Mod+V #1 is pending -> Component A unmounts without killing #1 -> Mod+V #2
	// completes before #1 -> strict FIFO "XAB" with zero false-kill and zero head-of-line block.
	t.Run("trigger_A_global_key_migration_no_false_kill", func(t *testing.T) {
		st := NewTextFieldState("X")
		st.SetSelection(CollapsedSelection(1))
		gk := NewGlobalKey()
		inCompA := NewState(true)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			makeEditor := func(*Cx) Element {
				return EditableText(EditableTextSpec{State: st}).GlobalKey(gk).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
			}
			if inCompA.Get(cx) {
				return Mount(func(*InitContext) *pasteWrapperComp {
					return &pasteWrapperComp{build: makeEditor}
				}).Key("compA")
			}
			return Mount(func(*InitContext) *pasteWrapperComp {
				return &pasteWrapperComp{build: makeEditor}
			}).Key("compB")
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		// Mod+V #1 inside Component A (stays pending).
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		// Migrate GlobalKey EditableText from Component A to Component B (Component A unmounts).
		inCompA.Set(false)
		hc.SettleSync()
		// Mod+V #2 inside Component B; #2 returns before #1.
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		if len(plat.heldDones) != 2 {
			t.Fatalf("expected 2 held reads across GlobalKey migration, got %d", len(plat.heldDones))
		}
		done1, done2 := plat.heldDones[0], plat.heldDones[1]
		done2(platform.ClipboardData{Text: "B", HasText: true}, nil)
		hc.SettleSync()
		if st.PeekText() != "X" {
			t.Fatalf("#2 committed before #1: %q", st.PeekText())
		}
		done1(platform.ClipboardData{Text: "A", HasText: true}, nil)
		hc.Settle()
		if st.PeekText() != "XAB" || len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
			t.Fatalf("GlobalKey migration FIFO failed: text=%q q=%d pending=%d",
				st.PeekText(), len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("incremental verify error: %v", err)
		}
		assertNoVerifyErr(t, hc)
	})

	// Trigger A2: White-box aborted head op1 (op1.abortLifecycle()) is automatically
	// skipped when #2 completes, plus cancelByOwner keeps non-matching entries and
	// handleEditablePaste returns cleanly without enqueuing when op == nil.
	t.Run("trigger_A_dead_head_auto_skip_and_owner_prune", func(t *testing.T) {
		st := NewTextFieldState("X")
		st.SetSelection(CollapsedSelection(1))
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		// Cancel a different owner ID while pasteQueue is non-empty -> keeps both live entries!
		hc.win.async.cancelByOwner(NodeID(999999))
		if len(hc.win.async.pasteQueue) != 2 {
			t.Fatalf("cancelByOwner(unrelated) dropped entries: %d", len(hc.win.async.pasteQueue))
		}
		// Abort head op1 directly; when #2 finishes, flushAsyncPasteQueue skips dead head and commits "XB".
		hc.win.async.pasteQueue[0].op.abortLifecycle()
		plat.heldDones[1](platform.ClipboardData{Text: "B", HasText: true}, nil)
		hc.Settle()
		if st.PeekText() != "XB" || len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
			t.Fatalf("dead-head skip failed: text=%q q=%d pending=%d",
				st.PeekText(), len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
		}

		// handleEditablePaste when async is unavailable (op == nil) must NOT enqueue orphan entries.
		fn := hc.win.pipeline.tree.arena.resolve(edID)
		hc.win.async.closedAtomic.Store(true)
		hc.win.handleEditablePaste(fn, fn.cold.editable)
		hc.win.async.closedAtomic.Store(false)
		if len(hc.win.async.pasteQueue) != 0 {
			t.Fatalf("op==nil enqueued orphan paste entry: %d", len(hc.win.async.pasteQueue))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("incremental verify error: %v", err)
		}
		assertNoVerifyErr(t, hc)
	})

	// Trigger B: Same focus session Mod+V #1 pending -> invalidate via (1) edit/SetSelection
	// (pasteEditRev++) or (2) same-node Focus(edID)+SettleSync (pendingSeq++) -> Mod+V #2
	// prunes & aborts #1 immediately, commits #2, and drops late #1 (both text and ErrUnavailable) with 0 errors.
	for _, kind := range []string{"edit_rev", "focus_seq"} {
		for _, staleErr := range []error{nil, ErrUnavailable} {
			name := "trigger_B_" + kind
			if staleErr != nil {
				name += "_stale_err"
			}
			t.Run(name, func(t *testing.T) {
				st := NewTextFieldState("X")
				st.SetSelection(CollapsedSelection(1))
				hc := newEditableTestHC(Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
				}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
				defer hc.Close()

				plat := &stubRichPlatform{holdRead: true}
				hc.app.attachPlatform(plat)
				edID, _ := hc.win.pipeline.tree.lookupByID("ed")
				hc.Focus(uint64(edID))
				hc.Settle()

				// Mod+V #1 stays pending.
				hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
				wantPrefix := "X"
				if kind == "edit_rev" {
					hc.SendText("Y")
					hc.SettleSync()
					wantPrefix = "XY"
				} else {
					hc.Focus(uint64(edID))
					hc.SettleSync()
				}
				// R4 P1-1: Stale #1 is aborted immediately at the invalidation source
				// BEFORE Mod+V #2 and WITHOUT waiting for any platform callback, so
				// Settle() completes immediately with 0 pending reads.
				if len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
					t.Fatalf("invalidation source did not abort stale #1 immediately: q=%d pending=%d",
						len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
				}
				hc.Settle()

				// Mod+V #2 starts cleanly with 1 live entry.
				hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
				if len(hc.win.async.pasteQueue) != 1 || hc.win.async.pending.Load() != 1 {
					t.Fatalf("Mod+V #2 queue state mismatch: q=%d pending=%d",
						len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
				}
				// #2 completes -> commits immediately and pending drops to 0.
				plat.heldDones[1](platform.ClipboardData{Text: "2", HasText: true}, nil)
				hc.Settle()
				if st.PeekText() != wantPrefix+"2" || hc.win.async.pending.Load() != 0 {
					t.Fatalf("after #2: text=%q want=%q pending=%d", st.PeekText(), wantPrefix+"2", hc.win.async.pending.Load())
				}
				// Late #1 (text or ErrUnavailable) is silently dropped with 0 window errors.
				errBefore := len(hc.Errors())
				if staleErr != nil {
					plat.heldDones[0](platform.ClipboardData{}, staleErr)
				} else {
					plat.heldDones[0](platform.ClipboardData{Text: "STALE1", HasText: true}, nil)
				}
				hc.Settle()
				if st.PeekText() != wantPrefix+"2" || len(hc.Errors()) != errBefore {
					t.Fatalf("late #1 leaked: text=%q errs=%d->%d", st.PeekText(), errBefore, len(hc.Errors()))
				}
				if err := hc.win.pipeline.lastVerifyErr; err != nil {
					t.Fatalf("incremental verify error: %v", err)
				}
				assertNoVerifyErr(t, hc)
			})
		}
	}

	// Reentrancy & zero pending leak:
	// (1) Synchronous completion inside OnPaste hits pasteQueueFlushing guard and preserves FIFO.
	// (2) setActive(false) drops pending to 0 immediately without needing platform callback.
	t.Run("reentrant_onpaste_flush_guard_and_inactive_zero_pending", func(t *testing.T) {
		st := NewTextFieldState("X")
		st.SetSelection(CollapsedSelection(1))
		var onPasteHook func()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State: st,
				OnPaste: func(*Cx, PasteEvent) bool {
					if onPasteHook != nil {
						fn := onPasteHook
						onPasteHook = nil
						fn()
					}
					return false
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		entry2 := hc.win.async.pasteQueue[1]
		onPasteHook = func() {
			// Synchronously invoke onEditablePasteReadDone for entry2 while outer flushAsyncPasteQueue
			// is active (pasteQueueFlushing == true): inner call returns immediately and outer loop
			// drains entry2 strictly after entry1!
			hc.win.onEditablePasteReadDone(entry2, TextPackage("B"), nil)
		}
		plat.heldDones[0](platform.ClipboardData{Text: "A", HasText: true}, nil)
		hc.Settle()
		if st.PeekText() != "XAB" || len(hc.win.async.pasteQueue) != 0 {
			t.Fatalf("reentrant OnPaste FIFO failed: text=%q q=%d", st.PeekText(), len(hc.win.async.pasteQueue))
		}
		// Clean up entry2's underlying op before next assertion.
		entry2.abort()

		// Trigger stale err directly via processAsyncPasteResult to confirm stale err is silently dropped.
		errBefore := len(hc.Errors())
		hc.win.processAsyncPasteResult(&asyncPasteEntry{
			ctx: pasteContext{targetID: edID, state: st, epoch: hc.win.focus.activeEdit.pasteEpoch + 77},
			err: ErrUnavailable,
		})
		if len(hc.Errors()) != errBefore {
			t.Fatalf("stale error entry reported error: %v", hc.Errors())
		}

		// Mod+V pending followed by setActive(false) aborts queue and drops pending to 0 immediately!
		hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
		if hc.win.async.pending.Load() != 1 || len(hc.win.async.pasteQueue) != 1 {
			t.Fatalf("expected 1 pending paste before deactivate, got pending=%d q=%d",
				hc.win.async.pending.Load(), len(hc.win.async.pasteQueue))
		}
		hc.win.setActive(false)
		if hc.win.async.pending.Load() != 0 || len(hc.win.async.pasteQueue) != 0 {
			t.Fatalf("setActive(false) leaked pending=%d q=%d",
				hc.win.async.pending.Load(), len(hc.win.async.pasteQueue))
		}
		hc.win.setActive(true)
		hc.Settle()
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("incremental verify error: %v", err)
		}
		assertNoVerifyErr(t, hc)
	})
}

func TestEditableTextPasteQueueSourceInvalidationAndFlushDrainR4(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)

	// 1. P1-1: Every focus-intent source (requestFocusNode, requestFocusRef, requestBlur,
	//    applyDefaultPointerFocus target/blur) and every pasteEditRev mutation source
	//    (SetSelection, Undo, Replace/SendText) aborts/prunes pending pastes immediately
	//    without waiting for a platform callback or a second Mod+V.
	t.Run("all_focus_and_edit_sources_abort_immediately", func(t *testing.T) {
		// Unbound TextFieldState exercises bumpPasteEditRev() with ownerApp == nil.
		unbound := NewTextFieldState("solo")
		unbound.SetSelection(CollapsedSelection(0))
		unbound.Replace(TextRange{Start: 0, End: 0}, "a")
		if !unbound.Undo() {
			t.Fatal("unbound Undo expected true")
		}

		st := NewTextFieldState("hello")
		st.SetSelection(CollapsedSelection(5))
		otherRef := NewRef()
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Div().Style(NewStyle().Width(400).Height(300).Column().Build()).Children(
				EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
				Div().ID("other").Ref(otherRef).Focusable(true).Style(NewStyle().Width(200).Height(32).Build()),
				Div().ID("blank").Style(NewStyle().Width(200).Height(100).Build()),
			)
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()

		plat := &stubRichPlatform{holdRead: true}
		hc.app.attachPlatform(plat)
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		startPendingPaste := func(label string) {
			t.Helper()
			hc.Focus(uint64(edID))
			hc.Settle()
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			if len(hc.win.async.pasteQueue) != 1 || hc.win.async.pending.Load() != 1 {
				t.Fatalf("%s: expected 1 pending paste, got q=%d pending=%d",
					label, len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
			}
		}
		assertClearedImmediately := func(label string) {
			t.Helper()
			if len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
				t.Fatalf("%s: stale paste leaked: q=%d pending=%d",
					label, len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
			}
			hc.Settle() // Must return immediately with 0 blocked async reads.
		}

		// (a) requestFocusRef
		startPendingPaste("requestFocusRef")
		hc.win.requestFocusRef(otherRef)
		assertClearedImmediately("requestFocusRef")

		// (b) requestBlur
		startPendingPaste("requestBlur")
		hc.win.requestBlur()
		assertClearedImmediately("requestBlur")

		// (c) applyDefaultPointerFocus -> focusable target ("other" at y=40)
		startPendingPaste("pointer_focus_target")
		hc.win.sendPointer(PointerEvent{
			Phase:    PointerDown,
			Type:     PointerMouse,
			Button:   PointerButtonPrimary,
			Buttons:  PointerButtonsPrimary,
			Position: Point{X: 20, Y: 45},
		})
		assertClearedImmediately("pointer_focus_target")
		hc.win.sendPointer(PointerEvent{
			Phase:    PointerUp,
			Type:     PointerMouse,
			Button:   PointerButtonPrimary,
			Position: Point{X: 20, Y: 45},
		})
		hc.Settle()

		// (d) applyDefaultPointerFocus -> blank blur ("blank" at y=100)
		startPendingPaste("pointer_focus_blur")
		hc.win.sendPointer(PointerEvent{
			Phase:    PointerDown,
			Type:     PointerMouse,
			Button:   PointerButtonPrimary,
			Buttons:  PointerButtonsPrimary,
			Position: Point{X: 20, Y: 100},
		})
		assertClearedImmediately("pointer_focus_blur")
		hc.win.sendPointer(PointerEvent{
			Phase:    PointerUp,
			Type:     PointerMouse,
			Button:   PointerButtonPrimary,
			Position: Point{X: 20, Y: 100},
		})
		hc.Settle()

		// (e) TextFieldState.SetSelection (setSelectionInternal -> bumpPasteEditRev)
		startPendingPaste("SetSelection")
		st.SetSelection(CollapsedSelection(2))
		assertClearedImmediately("SetSelection")

		// (f) TextFieldState.Replace + TextFieldState.Undo (applyRestoredState -> bumpPasteEditRev)
		st.Replace(TextRange{Start: 2, End: 2}, "!")
		hc.Settle()
		startPendingPaste("Undo")
		if !st.Undo() {
			t.Fatal("expected Undo to succeed")
		}
		assertClearedImmediately("Undo")

		assertNoVerifyErr(t, hc)
	})

	// 2. P2-3: Removing sticky deferred in flushAsyncPasteQueue ensures that when
	//    [e1(ready), e2(ready)] drains and e1's OnPaste enqueues synchronous input
	//    into w.input.queue (causing e2 to defer into w.input.queue), a single
	//    drainExternalPosts() drains w.input.queue immediately without waiting for
	//    an extra frame.
	for _, tc := range []struct {
		name     string
		enqueue  func(w *Window)
		wantText string
	}{
		{
			name:     "sendText_in_e1_onPaste",
			enqueue:  func(w *Window) { w.sendText("M") },
			wantText: "XAM", // e1 inserts "A" -> queued "M" bumps pasteEditRev -> queued e2("B") safely skipped
		},
		{
			name:     "non_editing_key_in_e1_onPaste",
			enqueue:  func(w *Window) { w.sendKey(KeyEvent{Key: "F1"}) },
			wantText: "XAB", // e1 inserts "A" -> queued F1 -> queued e2("B") commits immediately in same drain
		},
	} {
		t.Run("p2_3_flush_drains_immediately_"+tc.name, func(t *testing.T) {
			st := NewTextFieldState("X")
			st.SetSelection(CollapsedSelection(1))
			var win *Window
			fired := false
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State: st,
					OnPaste: func(*Cx, PasteEvent) bool {
						if !fired {
							fired = true
							tc.enqueue(win)
						}
						return false
					},
				}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
			}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
			defer hc.Close()
			win = hc.win

			plat := &stubRichPlatform{holdRead: true}
			hc.app.attachPlatform(plat)
			edID, _ := hc.win.pipeline.tree.lookupByID("ed")
			hc.Focus(uint64(edID))
			hc.Settle()

			// Enqueue 2 pending pastes: resolve #2 first so both are ready when #1 arrives.
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
			plat.heldDones[1](platform.ClipboardData{Text: "B", HasText: true}, nil)
			hc.app.drainExternalPosts()
			if len(hc.win.async.pasteQueue) != 2 || !hc.win.async.pasteQueue[1].ready {
				t.Fatalf("expected [pending, ready], got q=%d", len(hc.win.async.pasteQueue))
			}

			// Resolve #1 and run a SINGLE drainExternalPosts() without extra frames!
			plat.heldDones[0](platform.ClipboardData{Text: "A", HasText: true}, nil)
			hc.app.drainExternalPosts()

			if hc.win.input.hasPendingInputs() {
				t.Fatalf("w.input.queue left undrained after single drainExternalPosts (sticky deferred regression): len=%d head=%d",
					len(hc.win.input.queue.events), hc.win.input.queue.head)
			}
			if len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
				t.Fatalf("pasteQueue not empty after drain: q=%d pending=%d",
					len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
			}
			if st.PeekText() != tc.wantText {
				t.Fatalf("text after single drainExternalPosts = %q, want %q", st.PeekText(), tc.wantText)
			}
			hc.Settle()
			assertNoVerifyErr(t, hc)
		})
	}
}
