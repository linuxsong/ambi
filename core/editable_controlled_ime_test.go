package core

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledIMEFilterResults(t *testing.T) {
	st := NewTextFieldState("abc")
	var changes, selections int
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		Controlled: ControlledText{Mode: ControlledTextStrict, Text: st.text},
		InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
			switch ch.Inserted {
			case "panic":
				panic("filter")
			case "invalid":
				return "\xff", ch.NewSelection, true
			case "reject":
				return "", TextSelection{}, false
			default:
				return ch.OldText, CollapsedSelection(1), true
			}
		},
		OnChange:          func(*Cx, string) { changes++ },
		OnSelectionChange: func(*Cx, TextSelection) { selections++ },
	}).ID("ed").Style(imeFieldStyle()), 260, 80)
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	tree := w.pipeline.tree
	ec := tree.arena.resolve(id).editableCold()
	commit := func(value string) {
		w.commitIMECompositionDirect(tree, id, st, value, nil, false, w.currentNow())
	}
	if got := expectPanic(t, "InputFilter", func() { commit("panic") }); got != "filter" || ec.strictBase.active {
		t.Fatalf("filter panic=%v active=%v", got, ec.strictBase.active)
	}
	commit("invalid")
	commit("reject")
	if errs := w.errLedger.entries; len(errs) != 1 || !errors.Is(errs[0], errInvalidUTF8Text) {
		t.Fatalf("IME filter errors=%v", errs)
	}
	if ec.strictBase.active || changes != 0 || selections != 0 || st.sel.Focus != 3 {
		t.Fatal("rejected composition changed the field")
	}
	commit("select")
	if ec.strictBase.active || changes != 0 || selections != 1 || st.sel != CollapsedSelection(1) || st.text != "abc" {
		t.Fatalf("selection-only composition: active=%v changes=%d selections=%d sel=%v text=%q", ec.strictBase.active, changes, selections, st.sel, st.text)
	}
	assertSettledOracle(t, hc, "selection-only IME filter")
}

func TestControlledIMESelectionOnlyRevert(t *testing.T) {
	st := NewTextFieldState("abc")
	st.SetSelection(CollapsedSelection(0))
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		Controlled: ControlledText{Mode: ControlledTextStrict, Text: st.text},
		OnChange: func(_ *Cx, value string) {
			if value == "xabc" {
				st.SetText("abc")
			}
		},
	}).ID("ed").Style(imeFieldStyle()), 260, 80)
	hc.app.attachPlatform(&stubRichPlatform{holdRead: true})
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	p := w.pipeline
	n := p.tree.arena.resolve(id)
	w.commitIMECompositionDirect(p.tree, id, st, "x", nil, false, w.currentNow())
	if !n.editableCold().strictBase.active || st.text != "abc" || st.sel != CollapsedSelection(1) {
		t.Fatalf("before revert: active=%v text=%q sel=%v", n.editableCold().strictBase.active, st.text, st.sel)
	}
	w.handleEditablePaste(n, n.editableCold())
	if len(w.async.pasteQueue) != 1 || w.async.pending.Load() != 1 {
		t.Fatal("missing pending paste")
	}
	before := w.captureIMEIdentity(id)
	pasteRev, textRev := st.pasteEditRev, st.textRev
	in := pendingIMEInput{
		op: imeOpCommit, session: before.session, statePtr: st, identity: before, focusSeq: w.focus.pendingSeq,
		commit: platform.IMECommitEvent{Session: before.session, Text: "y"},
	}
	hc.Frame()
	assertFrameOracle(t, hc, "selection-only revert")
	if st.sel != CollapsedSelection(0) || st.textRev != textRev || st.pasteEditRev != pasteRev+1 {
		t.Fatalf("after revert: sel=%v textRev=%d pasteRev=%d", st.sel, st.textRev, st.pasteEditRev)
	}
	if len(w.async.pasteQueue) != 0 || w.async.pending.Load() != 0 {
		t.Fatal("selection-only revert retained a stale async paste")
	}
	if w.ime.editSeq != before.editSeq+1 || w.matchesIMEIdentity(before, true) || !w.matchesPendingIMEIdentity(&in) {
		t.Fatalf("IME identity before=%+v after=%+v", before, w.captureIMEIdentity(id))
	}
	if w.dispatchPendingIMEInput(&in) || st.text != "yabc" {
		t.Fatalf("caret-relative commit was not replayed at the restored caret: %q", st.text)
	}
}

func TestControlledIMEExternal(t *testing.T) {
	st, other := NewTextFieldState("abc"), NewTextFieldState("other")
	control := NewState(ControlledText{Mode: ControlledTextExternal, Text: st.text})
	sibling := NewState(ControlledText{Mode: ControlledTextExternal, Text: other.text})
	style := imeFieldStyle()
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{State: st, Controlled: control.Get(cx)}).ID("ed").Style(style),
			EditableText(EditableTextSpec{State: other, Controlled: sibling.Get(cx)}).ID("other").Style(style),
		)
	}), 260, 100)
	w := hc.win
	sink := &spyIMESink{}
	w.setIMECaptureHook(sink)
	id := focusEditableByID(t, hc, "ed")
	ec := w.pipeline.tree.arena.resolve(id).editableCold()
	if !ec.controlledTracked || ec.lastControlled != control.Peek() {
		t.Fatal("equal-text mount did not track the initial epoch")
	}
	compose := func() uint64 {
		t.Helper()
		w.sendPreedit("ni", 2)
		hc.Frame()
		assertFrameOracle(t, hc, "preedit")
		if !w.ime.comp.active || ec.preedit == nil || w.ime.session.id == 0 {
			t.Fatal("expected live and rendered composition")
		}
		return w.ime.session.id
	}
	before := w.captureIMEIdentity(id)
	w.syncIMEAfterControlledCommit(w.pipeline.tree, id, st, false, false, false, false)
	if w.captureIMEIdentity(id) != before || w.ime.sync.syncDirty {
		t.Fatal("unchanged document invalidated IME")
	}
	session := compose()
	before = w.captureIMEIdentity(id)
	sibling.Set(ControlledText{Mode: ControlledTextExternal, Text: "updated", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "sibling update")
	if other.text != "updated" || w.captureIMEIdentity(id) != before || !w.ime.comp.active || ec.preedit == nil {
		t.Fatal("sibling update disturbed the composing field")
	}
	rev, sel := st.textRev, st.sel
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "abc", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "epoch reset")
	if w.ime.comp.active || ec.preedit != nil || w.ime.session.id == session || w.ime.session.id == 0 {
		t.Fatal("epoch reset retained composition or session")
	}
	if st.textRev != rev || st.sel != sel || len(st.undo) != 0 || st.text != "abc" {
		t.Fatal("epoch reset changed the document")
	}
	session = w.ime.session.id
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "non-composing update")
	last := sink.sets[len(sink.sets)-1]
	if last == nil || last.Text != "changed" || last.ChangeCause != platform.TextChangeExternal || last.Session != session {
		t.Fatalf("D4676 non-composing update: %+v, want session %d", last, session)
	}
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 2})
	hc.Frame()
	assertFrameOracle(t, hc, "epoch reset without preedit")
	if w.ime.session.id == session || w.ime.session.id == 0 {
		t.Fatal("epoch reset did not replace the idle session")
	}
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 1})
	hc.Frame()
	session = compose()
	control.Set(ControlledText{})
	hc.Frame()
	assertFrameOracle(t, hc, "leave controlled mode")
	if ec.controlledTracked || ec.lastControlled != (ControlledText{}) || !w.ime.comp.active || ec.preedit == nil || w.ime.session.id != session {
		t.Fatal("leaving controlled mode lost preedit or retained the snapshot")
	}
}

func TestControlledIMEMovedState(t *testing.T) {
	st, other := NewTextFieldState("abc"), NewTextFieldState("other")
	move := NewState(false)
	style := imeFieldStyle()
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		a, b := st, other
		if move.Get(cx) {
			a, b = other, st
		}
		return Column(
			EditableText(EditableTextSpec{State: a}).ID("ed").Style(style),
			EditableText(EditableTextSpec{
				State: b, Controlled: ControlledText{Mode: ControlledTextExternal, Text: "other"},
			}).ID("next").Style(style),
		)
	}), 260, 100)
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	w.sendPreedit("ni", 2)
	hc.SettleSync()
	if !w.ime.comp.active {
		t.Fatal("missing composition before state move")
	}
	move.Set(true)
	hc.Frame()
	assertFrameOracle(t, hc, "moved composing state")
	prev := w.pipeline.tree.arena.resolve(id)
	if w.ime.comp.active || st.text != "other" || prev.dirty&dirtyPaint == 0 {
		t.Fatalf("composition=%v moved text=%q previous host dirty=%v", w.ime.comp.active, st.text, prev.dirty)
	}
	assertSettledOracle(t, hc, "moved composing state")
}

func TestControlledIMEStateSwapClearsSameNodeComposition(t *testing.T) {
	for _, projection := range []bool{true, false} {
		name := "equal"
		if projection {
			name = "sync"
		}
		t.Run(name, func(t *testing.T) {
			state := NewTextFieldState("a")
			nextText := "controlled"
			if projection {
				nextText = "draft"
			}
			next := NewTextFieldState(nextText)
			swapped := NewState(false)
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				current, text := state, "a"
				if swapped.Get(cx) {
					current, text = next, "controlled"
				}
				return EditableText(EditableTextSpec{
					State: current, Controlled: ControlledText{Mode: ControlledTextExternal, Text: text},
				}).ID("ed").Style(imeFieldStyle())
			}), 260, 80)
			w := hc.win
			id := focusEditableByID(t, hc, "ed")
			w.sendPreedit("ni", 2)
			hc.Frame()
			oldSession := w.ime.session.id
			if !w.ime.comp.active || oldSession == 0 {
				t.Fatal("missing composition before state swap")
			}
			swapped.Set(true)
			hc.Frame()
			assertFrameOracle(t, hc, "same-node controlled state swap")
			n := w.pipeline.tree.arena.resolve(id)
			if n == nil || n.editableCold().state != next || next.text != "controlled" {
				t.Fatal("state swap did not commit on the original node")
			}
			newSession := w.ime.session.id
			if w.ime.comp.active || newSession == 0 || newSession == oldSession || w.ime.session.statePtr != next {
				t.Fatalf("composition=%v session=%d/%d state=%p/%p", w.ime.comp.active, oldSession, newSession, state, w.ime.session.statePtr)
			}
			hc.SendText("x")
			if w.ime.session.id != newSession {
				t.Fatalf("plain text rotated the new session: %d -> %d", newSession, w.ime.session.id)
			}
		})
	}
}

func TestControlledIMEDeferredSync(t *testing.T) {
	for _, mode := range []string{"batch", "platform", "skipPaint"} {
		t.Run(mode, func(t *testing.T) {
			st := NewTextFieldState("abc")
			target := NewState("abc")
			style := imeFieldStyle()
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State:      st,
					Controlled: ControlledText{Mode: ControlledTextExternal, Text: target.Get(cx)},
				}).ID("ed").Style(style)
			}), 260, 80)
			w := hc.win
			p := w.pipeline
			sink := &spyIMESink{}
			w.setIMECaptureHook(sink)
			id := focusEditableByID(t, hc, "ed")
			w.sendPreedit("ni", 2)
			hc.SettleSync()
			session, calls := w.ime.session.id, len(sink.sets)
			target.Set("changed")
			wakes := 0
			w.setOnNeedsFrame(func() {
				if p.producingFrame {
					t.Error("controlled commit woke host inside frame")
				}
				wakes++
			})
			run := func() { p.runSyncFrame(p.rootEl, 260, 80, 1) }
			switch mode {
			case "batch":
				hc.app.Batch(run)
			case "platform":
				w.ime.sync.inPlatformSync = true
				run()
				w.ime.sync.inPlatformSync = false
			case "skipPaint":
				hc.app.Batch(func() { p.executeFramePipeline(hc.app, true) })
			}
			assertFrameOracle(t, hc, mode)
			if st.text != "changed" || w.ime.comp.active || w.ime.session.id == session || w.ime.session.id == 0 {
				t.Fatal("controlled update did not invalidate composition")
			}
			if !w.ime.sync.syncDirty || len(sink.sets) != calls {
				t.Fatalf("sync dirty=%v calls=%d want deferred sync", w.ime.sync.syncDirty, len(sink.sets)-calls)
			}
			n := p.tree.arena.resolve(id)
			if mode == "skipPaint" && n.dirty&dirtyPaint == 0 {
				t.Fatal("skipped frame did not preserve paint invalidation")
			}
			if mode != "skipPaint" && wakes == 0 {
				t.Fatal("deferred platform sync did not wake the host")
			}
			assertSettledOracle(t, hc, mode)
			if w.ime.sync.syncDirty || len(sink.sets) != calls+1 || sink.sets[calls].Text != st.text {
				t.Fatal("deferred platform sync did not publish the controlled text once")
			}
		})
	}
}
