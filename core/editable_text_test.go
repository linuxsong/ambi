package core

import (
	"context"
	"errors"
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func editableLineStartKey() KeyEvent {
	if runtime.GOOS == "darwin" {
		return KeyEvent{Key: KeyLeft, Modifiers: ModifierCommand}
	}
	return KeyEvent{Key: KeyHome}
}

func editableLineEndKey() KeyEvent {
	if runtime.GOOS == "darwin" {
		return KeyEvent{Key: KeyRight, Modifiers: ModifierCommand}
	}
	return KeyEvent{Key: KeyEnd}
}

func TestEditableTextSingleLineControlAndNavigation(t *testing.T) {
	samples := []struct {
		name string
		s    string
	}{
		{"lf_combining", "\n\u0301"},
		{"tab_combining", "\t\u0301"},
		{"us_letter", "\x1fA"},
		{"us_lf", "a\x1f\nb"},
		{"crlf", "a\r\nb"},
		{"ls", "a\u2028b"},
		{"vt", "a\vb"},
		{"trailing_lf", "hello\n"},
	}
	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState(tc.s)
			st.SetSelection(TextSelection{Anchor: 0, Focus: len(tc.s)})
			hc := headlessConfigWithVerify(func() Element {
				return EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
				}).ID("ed").Style(NewStyle().Width(200).Height(32).Build())
			})
			defer hc.Close()
			nid, err := hc.win.pipeline.tree.lookupByID("ed")
			if err != nil {
				t.Fatal(err)
			}
			hc.Focus(uint64(nid))
			hc.Settle()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("initial VerifyIncremental: %v", err)
			}
			hc.win.sendKey(KeyEvent{Key: KeyLeft})
			hc.Settle()
			hc.win.sendKey(KeyEvent{Key: KeyRight, Modifiers: ModifierShift})
			hc.Settle()
			hc.win.sendKey(KeyEvent{Key: KeyRight})
			hc.Settle()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("after navigation VerifyIncremental: %v", err)
			}
		})
	}
}

// newEditableTestHC constructs an editable-text headless core. allowVerify=true
// inherits AMBI_VERIFY_INCREMENTAL; allowVerify=false disables oracle checks.
func newEditableTestHC(root Element, app *App, w, h, scale float32, dir LayoutDirection, allowVerify bool) *headlessCore {
	cfg := corebridge.HeadlessConfig{
		Root:      root,
		Width:     w,
		Height:    h,
		Scale:     scale,
		Direction: uint8(dir),
	}
	if !allowVerify {
		cfg.VerifyIncremental = false
		cfg.VerifyIncrementalSet = true
	}
	if app != nil {
		cfg.App = app
	}
	return newHeadlessCore(cfg)
}

func headlessConfigWithVerify(build func() Element) *headlessCore {
	return newEditableTestHC(build(), nil, 400, 300, 1, LayoutDirectionAutomatic, true)
}

func TestEditableTextAlignmentAndScrollX(t *testing.T) {
	// Short RTL, Center, End alignment must not jump to left on focus.
	for _, tc := range []struct {
		name  string
		text  string
		align Align
		dir   LayoutDirection
	}{
		{"center", "hi", Center, LayoutDirectionLeftToRight},
		{"end", "hi", End, LayoutDirectionLeftToRight},
		{"rtl", "שלום", Start, LayoutDirectionRightToLeft},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState(tc.text)
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
				}).ID("ed").Style(NewStyle().Width(200).Height(32).TextAlign(tc.align).Build())
			}), nil, 400, 300, 1, tc.dir, true)
			defer hc.Close()
			nid, _ := hc.win.pipeline.tree.lookupByID("ed")
			n := hc.win.pipeline.tree.arena.resolve(nid)
			ec := n.cold.editable
			line := &ec.para.Lines[0]
			cr := editableContentRect(n)
			unfocX := singleLineOriginX(line, cr, 1, ec.textAlign, false, ec.frameScrollX)
			hc.Focus(uint64(nid))
			hc.Settle()
			focX := singleLineOriginX(line, cr, 1, ec.textAlign, true, ec.frameScrollX)
			if focX != unfocX || ec.committedScrollX != 0 {
				t.Fatalf("short aligned text jumped on focus: unfocX=%v focX=%v scroll=%v", unfocX, focX, ec.committedScrollX)
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}

	// Overflow scrolling + contentW <= 1 + Padding(12) clip + Left arrow scroll back + static focus caret.
	longText := strings.Repeat("W", 40)
	st := NewTextFieldState(longText)
	hc := newEditableTestHC(Func(func(*Cx) Element {
		return EditableText(EditableTextSpec{
			State:      st,
			LineLimits: SingleLine(),
		}).ID("ed").Style(NewStyle().Width(100).Height(44).Padding(12).Build())
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()
	nid, _ := hc.win.pipeline.tree.lookupByID("ed")
	n := hc.win.pipeline.tree.arena.resolve(nid)
	if n.cold.editable.committedScrollX != 0 {
		t.Fatalf("unfocused overflow scrollX = %v, want 0", n.cold.editable.committedScrollX)
	}
	hc.Focus(uint64(nid))
	hc.Settle()
	scrollEnd := n.cold.editable.committedScrollX
	if scrollEnd <= 0 {
		t.Fatalf("expected positive scrollX after focusing end of overflowing field, got %v", scrollEnd)
	}
	// Verify caret quad and exact padded contentRect clip were emitted (R0-P1-4).
	sc := hc.win.pipeline.render.presentedScene()
	if !sceneHasThinCaretQuad(sc) {
		t.Fatal("expected caret quad immediately after focusing static EditableText without :focus style")
	}
	cr := editableContentRect(n)
	if !sceneHasClipRect(sc, cr) {
		t.Fatalf("expected contentRect clip %+v in scene clips %+v", cr, sc.Clips)
	}
	// Moving to start scrolls back so caret lands at contentRect.X (scroll == -min(0, InkLeft)).
	hc.win.sendKey(editableLineStartKey())
	hc.Settle()
	line := &n.cold.editable.para.Lines[0]
	wantHomeScroll := -min(float32(0), line.InkLeft)
	if n.cold.editable.committedScrollX != wantHomeScroll {
		t.Fatalf("expected scrollX=%v after Home, got %v", wantHomeScroll, n.cold.editable.committedScrollX)
	}
	if gotOrigin := singleLineOriginX(line, cr, 1, n.cold.editable.textAlign, true, n.cold.editable.frameScrollX); gotOrigin != cr.X {
		t.Fatalf("after Home originX=%v, want contentRect.X=%v", gotOrigin, cr.X)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
	// Window deactivation resets overflow scrollX and breaks undo coalescing.
	hc.win.sendKey(editableLineEndKey())
	hc.Settle()
	hc.SetWindowActive(false)
	hc.Settle()
	if n.cold.editable.committedScrollX != 0 {
		t.Fatalf("deactivated window retained scrollX=%v", n.cold.editable.committedScrollX)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}

	// Verify HiDPI 2x scaling keeps logical scroll and caret equivalence.
	stHi := NewTextFieldState(longText)
	hcHi := newEditableTestHC(Func(func(*Cx) Element {
		return EditableText(EditableTextSpec{
			State:      stHi,
			LineLimits: SingleLine(),
		}).ID("edHi").Style(NewStyle().Width(100).Height(44).Padding(12).Build())
	}), nil, 400, 300, 2, LayoutDirectionLeftToRight, true)
	defer hcHi.Close()
	hiID, _ := hcHi.win.pipeline.tree.lookupByID("edHi")
	hcHi.Focus(uint64(hiID))
	hcHi.Settle()
	if err := hcHi.VerifyIncremental(); err != nil {
		t.Fatalf("HiDPI 2x VerifyIncremental: %v", err)
	}
	if hcHi.win.pipeline.tree.arena.resolve(hiID).cold.editable.committedScrollX <= 0 {
		t.Fatal("expected positive logical scrollX at 2x scale")
	}

	// contentW <= 1 edge branch: caretX=0, extentMin=-2 => caretPos=2.
	narrowLine := &text.Line{Width: 80, InkLeft: -2, InkRight: 84}
	oxNarrow, scrollNarrow := computeSingleLineScrollX(narrowLine, 0, text.AffinityStrong, 0, Rect{Width: 1, Height: 20}, 1, Start, true, false, false)
	if scrollNarrow != 2 || oxNarrow != 0 {
		t.Fatalf("narrow scroll got (ox=%v, scroll=%v), want (0, 2)", oxNarrow, scrollNarrow)
	}
	// Overflow RTL unfocused.
	rtlLine := &text.Line{Width: 120, InkRight: 120, RightToLeft: true}
	ox, srtl := computeSingleLineScrollX(rtlLine, 0, text.AffinityStrong, 0, Rect{Width: 50, Height: 20}, 1, Start, false, false, false)
	if srtl != 0 || ox != 50-120 {
		t.Fatalf("rtl unfocused overflow got ox=%v s=%v", ox, srtl)
	}
	// Scroll left clamp when caret moves behind committedScrollX (extentMin=-2 => caretPos=2).
	ox, scLeft := computeSingleLineScrollX(narrowLine, 0, text.AffinityStrong, 30, Rect{Width: 20, Height: 20}, 1, Start, true, false, false)
	if scLeft != 2 || ox != 0 {
		t.Fatalf("scroll left clamp got (ox=%v, scroll=%v), want (0, 2)", ox, scLeft)
	}
}

func sceneHasThinCaretQuad(sc *scene.Scene) bool {
	if sc == nil {
		return false
	}
	for _, q := range sc.Quads {
		if q.Bounds.W == 1 {
			return true
		}
	}
	return false
}

func sceneHasClipRect(sc *scene.Scene, want Rect) bool {
	if sc == nil {
		return false
	}
	target := toSceneRect(want)
	for _, cl := range sc.Clips {
		if cl.Rect == target {
			return true
		}
	}
	return false
}

func TestEditableTextMultiStepEditDiffFold(t *testing.T) {
	// Pure unit coverage of foldEditDiffs across forward delete, backward shift, and full overlap.
	diffs := []editDiffEntry{
		{start: 2, oldEnd: 3, newEnd: 4},
		{start: 3, oldEnd: 6, newEnd: 4},
	}
	s, oe, ne := foldEditDiffs(diffs)
	if s != 2 || oe != 5 || ne != 4 {
		t.Fatalf("foldEditDiffs overlap = (%d,%d,%d), want (2,5,4)", s, oe, ne)
	}
	diffs2 := []editDiffEntry{
		{start: 4, oldEnd: 4, newEnd: 5},
		{start: 2, oldEnd: 2, newEnd: 3},
	}
	s, oe, ne = foldEditDiffs(diffs2)
	if s != 2 || oe != 4 || ne != 6 {
		t.Fatalf("foldEditDiffs backward = (%d,%d,%d), want (2,4,6)", s, oe, ne)
	}

	// End-to-end multi-line field: 3 edits hit incremental Blocks.Update, 9 edits fall back to Reset.
	initial := strings.Join([]string{"p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7"}, "\n") + "\n"
	st := NewTextFieldState(initial)
	hc := newEditableTestHC(Func(func(*Cx) Element {
		return EditableText(EditableTextSpec{
			State:      st,
			LineLimits: MultiLine(2, 5),
		}).ID("ml").Style(NewStyle().Width(200).Build())
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()
	nid, _ := hc.win.pipeline.tree.lookupByID("ml")
	ec := hc.win.pipeline.tree.arena.resolve(nid).cold.editable
	r0, _ := ec.blocks.Counts()

	// 3 edits on paragraph 0 -> incremental Update reshapes far fewer than all 8 paragraphs.
	st.Replace(TextRange{Start: 0, End: 0}, "a")
	st.Replace(TextRange{Start: 1, End: 1}, "b")
	st.Replace(TextRange{Start: 2, End: 2}, "c")
	hc.Settle()
	r1, _ := ec.blocks.Counts()
	if r1-r0 >= 8 {
		t.Fatalf("expected incremental Blocks.Update for 3 edits, reshaped delta=%d", r1-r0)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("after 3 edits VerifyIncremental: %v", err)
	}

	// 9 edits exceed editDiffRingCap=8 -> falls back to Blocks.Reset reshaping all paragraphs.
	for range 9 {
		st.Replace(TextRange{Start: 0, End: 0}, "z")
	}
	hc.Settle()
	r2, _ := ec.blocks.Counts()
	if r2-r1 < 8 {
		t.Fatalf("expected full Blocks.Reset after 9 edits, reshaped delta=%d", r2-r1)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("after 9 edits VerifyIncremental: %v", err)
	}
}

func TestEditableTextLifecycleAndSubscriptions(t *testing.T) {
	// Repeated mount/unmount leaves zero lingering subscribers and stays inside inlineSubCap=4.
	app := NewApp()
	show := NewState(true)
	st1 := NewTextFieldState("one")
	st2 := NewTextFieldState("two")
	swap := NewState(false)
	var editEnds []EditEndEvent

	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		if !show.Get(cx) {
			return Div()
		}
		a, b := st1, st2
		if swap.Get(cx) {
			a, b = st2, st1
		}
		return Column(
			EditableText(EditableTextSpec{
				State:      a,
				LineLimits: SingleLine(),
				OnEditEnd: func(_ *Cx, ev EditEndEvent) {
					editEnds = append(editEnds, ev)
				},
			}).ID("f1").Style(NewStyle().Width(120).Height(28).Build()),
			EditableText(EditableTextSpec{
				State:      b,
				LineLimits: SingleLine(),
			}).ID("f2").Style(NewStyle().Width(120).Height(28).Build()),
		)
	}), app, 400, 300, 1, LayoutDirectionLeftToRight, true)

	// S1 <-> S2 same-frame swap while f1 is focused fires OnEditEnd exactly once.
	f1ID, _ := hc.win.pipeline.tree.lookupByID("f1")
	hc.Focus(uint64(f1ID))
	hc.Settle()
	hc.SendText("!")
	hc.Settle()
	swap.Set(true)
	hc.Settle()
	if len(editEnds) != 1 || !editEnds[0].Changed {
		t.Fatalf("expected single OnEditEnd{Changed:true} on state swap, got %+v", editEnds)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}

	// Repeated mount/unmount never leaks subscribers or spills inlineSubCap.
	for range 6 {
		show.Set(false)
		hc.Settle()
		if st1.textDep.src.subs.len() != 0 || st1.selDep.src.subs.len() != 0 {
			t.Fatalf("leaked subscribers after unmount: text=%d sel=%d", st1.textDep.src.subs.len(), st1.selDep.src.subs.len())
		}
		if hc.win.pipeline.tree.editableNeedsResolve {
			t.Fatal("unmounting last EditableText left editableNeedsResolve=true")
		}
		show.Set(true)
		hc.Settle()
		if st1.textDep.src.subs.idx != nil || st1.selDep.src.subs.idx != nil {
			t.Fatal("subList unexpectedly spilled beyond inlineSubCap=4")
		}
	}

	// Zero-allocation selection notification via notifyNodeSubsOnly fast path.
	allocs := testing.AllocsPerRun(20, func() {
		st1.selDep.src.subs.notifyNodeSubsOnly()
	})
	if allocs != 0 {
		t.Fatalf("notifyNodeSubsOnly allocated %v allocs/op, want 0", allocs)
	}

	// Closing window while an active insert coalescing run exists must silently break coalescing (headless.go:582-585).
	f1ReID, _ := hc.win.pipeline.tree.lookupByID("f1")
	hc.Focus(uint64(f1ReID))
	hc.Settle()
	hc.SendText("q")
	hc.Settle()
	if st2.lastMerge != editMergeInsert {
		t.Fatalf("expected editMergeInsert on focused state before Close, got %d", st2.lastMerge)
	}
	hc.Close()
	if st2.lastMerge != editMergeNone {
		t.Fatalf("Close did not break undo coalescing on activeEdit state: got %d", st2.lastMerge)
	}
	if st1.textDep.src.subs.len() != 0 || st1.selDep.src.subs.len() != 0 || st2.textDep.src.subs.len() != 0 {
		t.Fatalf("Close leaked subscribers: st1=(%d,%d) st2=%d", st1.textDep.src.subs.len(), st1.selDep.src.subs.len(), st2.textDep.src.subs.len())
	}
	hc2 := newEditableTestHC(Func(func(*Cx) Element {
		return EditableText(EditableTextSpec{
			State:      st1,
			LineLimits: SingleLine(),
		}).ID("rehost").Style(NewStyle().Width(120).Height(28).Build())
	}), app, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc2.Close()
	if st1.lastMerge != editMergeNone {
		t.Fatalf("re-hosted state kept undo coalescing kind %d", st1.lastMerge)
	}
	if err := hc2.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}

	// Second concurrent live window on same App hosting same state must panic.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic binding same TextFieldState to two live windows")
			}
		}()
		_ = newEditableTestHC(EditableText(EditableTextSpec{State: st1}), app, 200, 100, 1, LayoutDirectionLeftToRight, false)
	}()

	// Nil TextFieldState must panic.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic on nil TextFieldState")
			}
		}()
		_ = newEditableTestHC(EditableText(EditableTextSpec{}), nil, 200, 100, 1, LayoutDirectionLeftToRight, false)
	}()
}

func TestEditableTextHiddenSwitchAndRedactedSideChannel(t *testing.T) {
	hide := NewState(false)
	multi := NewState(false)
	st := NewTextFieldState("hello\nworld")
	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		lim := SingleLine()
		if multi.Get(cx) {
			lim = MultiLine(2, 4)
		}
		return Div(
			EditableText(EditableTextSpec{
				State:      st,
				LineLimits: lim,
			}).ID("ed").Style(NewStyle().Width(180).Build()),
		).Style(NewStyle().Hidden(hide.Get(cx)).Build())
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	hide.Set(true)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("hidden VerifyIncremental: %v", err)
	}
	hide.Set(false)
	multi.Set(true)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("single->multi VerifyIncremental: %v", err)
	}

	// Redacted zero side channel: different lengths yield identical 0x0 size and ok=false.
	measureFor := func(text string) (Rect, bool) {
		s := NewTextFieldState(text)
		hcR := newEditableTestHC(Func(func(*Cx) Element {
			return Div(
				ErrorBoundary(
					func(*Cx) Element { panic("boom") },
					func(error, func()) Element {
						return EditableText(EditableTextSpec{State: s}).ID("sec")
					},
				),
			).Private()
		}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
		defer hcR.Close()
		info, err := hcR.Inspect("sec")
		if err != nil {
			t.Fatal(err)
		}
		if info.Text == nil || !info.Text.Redacted || info.Text.Content != "" {
			t.Fatalf("expected redacted InspectText, got %+v", info.Text)
		}
		_, _, _, ok := hcR.FieldText("sec")
		return Rect{Width: info.Bounds.Width, Height: info.Bounds.Height}, ok
	}
	rShort, okShort := measureFor("a")
	rLong, okLong := measureFor(strings.Repeat("X", 200))
	if rShort != (Rect{}) || rLong != (Rect{}) || okShort || okLong {
		t.Fatalf("redacted side channel leaked: short=(%+v,%v) long=(%+v,%v)", rShort, okShort, rLong, okLong)
	}
}

func TestEditableTextKeyboardAndClipboard(t *testing.T) {
	st := NewTextFieldState("ab")
	var changes []string
	var selChanges []TextSelection
	var pasted []string
	filterCalls := 0
	submitted := 0
	readOnly := NewState(false)
	acceptsTab := NewState(true)

	hc := newEditableTestHC(Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				ReadOnly:   readOnly.Get(cx),
				AcceptsTab: acceptsTab.Get(cx),
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					filterCalls++
					return ch.NewText, ch.NewSelection, true
				},
				OnChange: func(_ *Cx, val string) {
					changes = append(changes, val)
				},
				OnSelectionChange: func(_ *Cx, sel TextSelection) {
					selChanges = append(selChanges, sel)
				},
				OnPaste: func(_ *Cx, ev PasteEvent) bool {
					pasted = append(pasted, ev.Text)
					return ev.Text == "BLOCK"
				},
				OnSubmit: func(*Cx) {
					submitted++
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
			Div().ID("next").Focusable(true).Style(NewStyle().Width(80).Height(28).Build()),
		)
	}), nil, 400, 300, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	nextID, _ := hc.win.pipeline.tree.lookupByID("next")
	hc.Focus(uint64(edID))
	hc.Settle()

	mod := modKeyForOS(runtime.GOOS)
	hc.win.sendKey(KeyEvent{Key: "a", Modifiers: mod})
	hc.win.sendKey(KeyEvent{Key: "c", Modifiers: mod})
	hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
	var cutClip string
	hc.app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, _ error) { cutClip = pkg.Text })
	hc.Settle()
	if st.PeekText() != "" || cutClip != "ab" {
		t.Fatalf("cut failed: text=%q clip=%q", st.PeekText(), cutClip)
	}
	// OnPaste blocks "BLOCK".
	if err := hc.app.WriteClipboard(TextPackage("BLOCK")); err != nil {
		t.Fatal(err)
	}
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
	hc.Settle()
	if st.PeekText() != "" || len(pasted) != 1 {
		t.Fatalf("OnPaste did not block paste: text=%q pasted=%v", st.PeekText(), pasted)
	}
	// Normal paste passes through.
	if err := hc.app.WriteClipboard(TextPackage("hello")); err != nil {
		t.Fatal(err)
	}
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
	hc.Settle()
	if st.PeekText() != "hello" {
		t.Fatalf("paste failed: text=%q", st.PeekText())
	}
	// Undo/Redo must NOT re-run InputFilter.
	fcBefore := filterCalls
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	if st.PeekText() != "" || filterCalls != fcBefore {
		t.Fatalf("undo failed or ran InputFilter: text=%q fc=%d->%d", st.PeekText(), fcBefore, filterCalls)
	}
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod | ModifierShift})
	if st.PeekText() != "hello" || filterCalls != fcBefore {
		t.Fatalf("redo failed or ran InputFilter: text=%q fc=%d->%d", st.PeekText(), fcBefore, filterCalls)
	}
	// Enter submits single-line field.
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	if submitted != 1 {
		t.Fatalf("submitted = %d, want 1", submitted)
	}
	// Ctrl+Tab leaves AcceptsTab editable field for next focusable node.
	hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierControl})
	hc.Settle()
	if hc.FocusedNode() != uint64(nextID) {
		t.Fatalf("Ctrl+Tab did not move focus to next node: got %d want %d", hc.FocusedNode(), nextID)
	}
	// ReadOnly allows navigation/copy but blocks edits.
	readOnly.Set(true)
	hc.Focus(uint64(edID))
	hc.Settle()
	hc.SendText("nope")
	if st.PeekText() != "hello" {
		t.Fatalf("ReadOnly allowed text mutation: %q", st.PeekText())
	}
	if len(changes) == 0 || len(selChanges) == 0 {
		t.Fatalf("expected OnChange/OnSelectionChange callbacks, got changes=%d sel=%d", len(changes), len(selChanges))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}

func TestEditableTextR1Regressions(t *testing.T) {
	// 1. R0-P0-2: ErrorBoundary rollback after state swap must NOT break old state's undo coalescing in Phase 1.
	t.Run("rollback_preserves_coalescing", func(t *testing.T) {
		oldSt := NewTextFieldState("hi")
		newSt := NewTextFieldState("new")
		trig := NewState(false)
		observedInFallback := editMergeNone
		fallbackRecorded := false
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return ErrorBoundary(
				func(bcx *Cx) Element {
					if trig.Get(bcx) {
						return Column(
							EditableText(EditableTextSpec{State: newSt, LineLimits: SingleLine()}).ID("sw"),
							Func(func(*Cx) Element { panic("rollback") }),
						)
					}
					return EditableText(EditableTextSpec{State: oldSt, LineLimits: SingleLine()}).ID("sw").Style(NewStyle().Width(120).Height(28).Build())
				},
				func(error, func()) Element {
					// Capture the main-tree Phase 1 rollback state before commitTextFieldHosts
					// (and before the Oracle replay invokes fallback a second time).
					if !fallbackRecorded {
						fallbackRecorded = true
						observedInFallback = oldSt.lastMerge
					}
					return Text("fb")
				},
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("sw")
		hc.Focus(uint64(id))
		hc.Settle()
		hc.SendText("x")
		hc.Settle()
		if oldSt.lastMerge != editMergeInsert {
			t.Fatalf("expected editMergeInsert before rollback, got %d", oldSt.lastMerge)
		}
		trig.Set(true)
		hc.Settle()
		if observedInFallback != editMergeInsert {
			t.Fatalf("R0-P0-2: Phase 1 broke oldSt coalescing before commitTextFieldHosts: got %d", observedInFallback)
		}
		if oldSt.lastMerge != editMergeNone || oldSt.textDep.src.subs.len() != 0 {
			t.Fatalf("commitTextFieldHosts did not break coalescing & unsubscribe oldSt: merge=%d subs=%d", oldSt.lastMerge, oldSt.textDep.src.subs.len())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// 2. R0-P0-3: EditableText with PaintBindings must refresh selectionColor on SetWindowActive.
	t.Run("paint_bindings_window_active", func(t *testing.T) {
		st := NewTextFieldState("hello")
		st.SetSelection(TextSelection{Anchor: 0, Focus: 5})
		sig := NewState(float32(1))
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).
				ID("pb").
				Style(NewStyle().Width(160).Height(28).Build()).
				Paint(PaintBindings{Opacity: sig})
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("pb")
		hc.Focus(uint64(id))
		hc.Settle()
		ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
		th := hc.app.Theme()
		if ec.selectionColor != ColorSelection.Resolve(th) {
			t.Fatalf("active selectionColor=%+v, want %+v", ec.selectionColor, ColorSelection.Resolve(th))
		}
		hc.SetWindowActive(false)
		hc.Settle()
		if ec.selectionColor != ColorSelectionInactive.Resolve(th) {
			t.Fatalf("inactive selectionColor=%+v, want %+v", ec.selectionColor, ColorSelectionInactive.Resolve(th))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// 3. R0-P0-4: non-window-root ErrorBoundary paint fallback resolves EditableText (both non-empty & empty clip).
	t.Run("paint_fallback_non_root", func(t *testing.T) {
		for _, emptyBox := range []bool{false, true} {
			fbState := NewTextFieldState("fallback-text")
			w := float32(180)
			h := float32(36)
			if emptyBox {
				w, h = 0, 0
			}
			hc := newEditableTestHC(Func(func(*Cx) Element {
				return Column(
					Text("header"),
					ErrorBoundary(
						func(*Cx) Element {
							return Div().ID("boom-paint").Style(NewStyle().Width(w).Height(h).Build())
						},
						func(error, func()) Element {
							return EditableText(EditableTextSpec{State: fbState, LineLimits: SingleLine()}).
								ID("fbed").Style(NewStyle().Width(w).Height(h).Build())
						},
					),
				)
			}), nil, 300, 200, 1, LayoutDirectionLeftToRight, false)
			boomID, err := hc.win.pipeline.tree.lookupByID("boom-paint")
			if err != nil {
				hc.Close()
				t.Fatalf("emptyBox=%v: boom-paint not found: %v", emptyBox, err)
			}
			armed := true
			hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
				if armed && n.id == boomID {
					armed = false
					panic("paint boom")
				}
			}
			hc.win.pipeline.tree.markDirty(hc.win.pipeline.tree.rootNode(), dirtyPaint)
			hc.Settle()
			id, err := hc.win.pipeline.tree.lookupByID("fbed")
			if err != nil {
				hc.Close()
				t.Fatalf("emptyBox=%v: fallback editable not found: %v", emptyBox, err)
			}
			ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
			if !ec.resolved || ec.frameScrollX != 0 {
				hc.Close()
				t.Fatalf("emptyBox=%v: fallback EditableText resolved=%v frameScrollX=%v, want (true, 0)", emptyBox, ec.resolved, ec.frameScrollX)
			}
			hc.Close()
		}
	})

	// 4. R0-P1-2: word navigation & deletion never split combining grapheme clusters.
	t.Run("combining_word_boundaries", func(t *testing.T) {
		word := "cafe\u0301"
		s := word + " hi"
		if got := prevWordBoundary(s, len(word)); got != 0 {
			t.Fatalf("prevWordBoundary(%q, %d) = %d, want 0", s, len(word), got)
		}
		if got := nextWordBoundary(s, 0); got != len(word) {
			t.Fatalf("nextWordBoundary(%q, 0) = %d, want %d", s, got, len(word))
		}
		// Ensure mid-grapheme offset snaps cleanly.
		if got := prevWordBoundary(word, len("cafe")); got != 0 {
			t.Fatalf("prevWordBoundary mid-grapheme = %d, want 0", got)
		}
	})

	// 5. R0-P1-3 + R0-P1-10: multi-line center alignment vertical move and soft-wrap End affinity.
	t.Run("multiline_align_vertical_and_softwrap_end", func(t *testing.T) {
		st := NewTextFieldState("hello world wrapping here now")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 4),
			}).ID("ml").Style(NewStyle().Width(90).TextAlign(Center).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ml")
		hc.Focus(uint64(id))
		hc.Settle()
		ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
		if ec.blocks.LineCount() < 2 {
			t.Fatalf("expected soft-wrapped multi-line text, got %d line(s)", ec.blocks.LineCount())
		}
		// Place caret at start of line 0, press line-end key -> must stay on visual line 0.
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		hc.win.sendKey(editableLineEndKey())
		hc.Settle()
		_, li, _ := ec.blocks.LineOf(st.PeekSelection().Focus, st.affinity)
		if li != 0 {
			t.Fatalf("soft-wrap End jumped to visual line %d, want 0", li)
		}
		// Vertical move down uses lineShiftFunc (center alignment) without crashing or leaving bounds.
		hc.win.sendKey(KeyEvent{Key: KeyDown})
		hc.Settle()
		if _, liDown, _ := ec.blocks.LineOf(st.PeekSelection().Focus, st.affinity); liDown != 1 {
			t.Fatalf("vertical down moved to line %d, want 1", liDown)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// 6. R0-P1-4: zero-padding EditableText still emits PushClip(contentRect).
	t.Run("zero_padding_clip", func(t *testing.T) {
		st := NewTextFieldState("clip me")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("zp").Style(NewStyle().Width(100).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("zp")
		n := hc.win.pipeline.tree.arena.resolve(id)
		cr := editableContentRect(n)
		if !sceneHasClipRect(hc.win.pipeline.render.presentedScene(), cr) {
			t.Fatalf("zero-padding EditableText missing contentRect clip %+v", cr)
		}
	})

	// 7. R0-P1-5 + R0-P1-6 + R0-P1-7 + R0-P1-8 + R0-P1-9 + P2-6.
	t.Run("keys_callbacks_tabs_and_stale_blocks", func(t *testing.T) {
		// Single-line AcceptsTab preserves '\t'.
		stTab := NewTextFieldState("ab")
		stTab.SetSelection(CollapsedSelection(1))
		hcTab := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stTab,
				LineLimits: SingleLine(),
				AcceptsTab: true,
			}).ID("tab").Style(NewStyle().Width(120).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcTab.Close()
		tabID, _ := hcTab.win.pipeline.tree.lookupByID("tab")
		hcTab.Focus(uint64(tabID))
		hcTab.Settle()
		hcTab.win.sendKey(KeyEvent{Key: KeyTab})
		hcTab.Settle()
		if stTab.PeekText() != "a\tb" {
			t.Fatalf("single-line AcceptsTab did not keep tab: %q", stTab.PeekText())
		}

		// applyEditableSelection with affinity-only change notifies deps without calling OnSelectionChange.
		selCB := 0
		stAff := NewTextFieldState("ab")
		hcAff := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stAff,
				LineLimits: SingleLine(),
				OnSelectionChange: func(*Cx, TextSelection) {
					selCB++
				},
			}).ID("aff").Style(NewStyle().Width(120).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, false)
		defer hcAff.Close()
		affID, _ := hcAff.win.pipeline.tree.lookupByID("aff")
		hcAff.Focus(uint64(affID))
		hcAff.Settle()
		v0 := stAff.selDep.src.version
		hcAff.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hcAff.win.applyEditableSelection(hcAff.win.pipeline.tree, affID, stAff.PeekSelection(), text.AffinityBefore)
		hcAff.win.input.leaveInputDispatch()
		if stAff.selDep.src.version != v0+1 || selCB != 0 {
			t.Fatalf("affinity-only change: ver=%d->%d selCB=%d (want +1, 0)", v0, stAff.selDep.src.version, selCB)
		}

		// OnChange resetting selection back to oldSel suppresses OnSelectionChange (R0-P1-9).
		selCB2 := 0
		stSup := NewTextFieldState("ab")
		stSup.SetSelection(CollapsedSelection(1))
		hcSup := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stSup,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					stSup.SetSelection(CollapsedSelection(1))
				},
				OnSelectionChange: func(*Cx, TextSelection) {
					selCB2++
				},
			}).ID("sup").Style(NewStyle().Width(120).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, false)
		defer hcSup.Close()
		supID, _ := hcSup.win.pipeline.tree.lookupByID("sup")
		hcSup.Focus(uint64(supID))
		hcSup.Settle()
		hcSup.SendText("Z")
		if selCB2 != 0 {
			t.Fatalf("OnSelectionChange fired despite OnChange restoring oldSel: %d", selCB2)
		}
		// Invalid UTF-8 in KeyEvent.Text reports errInvalidUTF8Text (P2-6).
		hcSup.win.sendKey(KeyEvent{Key: "a", Text: string([]byte{0xff})})
		foundUTF8Err := false
		for _, err := range hcSup.Errors() {
			if errors.Is(err, errInvalidUTF8Text) {
				foundUTF8Err = true
			}
		}
		if !foundUTF8Err {
			t.Fatalf("expected errInvalidUTF8Text for invalid KeyEvent.Text, got %v", hcSup.Errors())
		}

		// Stale Blocks fallback when OnKeyDown mutates text and returns false (R0-P1-7).
		stStale := NewTextFieldState("line1\nline2")
		hcStale := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stStale,
				LineLimits: MultiLine(2, 4),
			}).ID("stale").Style(NewStyle().Width(120).Build()).OnKeyDown(func(*Cx, KeyEvent) bool {
				stStale.SetText("fresh1\nfresh2\nfresh3")
				return false
			})
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, false)
		defer hcStale.Close()
		staleID, _ := hcStale.win.pipeline.tree.lookupByID("stale")
		hcStale.Focus(uint64(staleID))
		hcStale.Settle()
		hcStale.win.sendKey(KeyEvent{Key: KeyDown})
		hcStale.win.sendKey(editableLineEndKey())
		hcStale.Settle()
		staleEC := hcStale.win.pipeline.tree.arena.resolve(staleID).editableCold()
		if staleEC.layoutTextRev != stStale.textRev || !staleEC.hasFreshBlocks() {
			t.Fatalf("stale blocks did not refresh after settle: layoutTextRev=%d textRev=%d", staleEC.layoutTextRev, stStale.textRev)
		}
		if stStale.PeekSelection().Focus > len(stStale.PeekText()) {
			t.Fatalf("stale blocks produced out-of-bounds offset %d", stStale.PeekSelection().Focus)
		}

		// sendText drains pending queue inputs on exit (R0-P1-5).
		stQ := NewTextFieldState("")
		queued := false
		var hcQ *headlessCore
		hcQ = newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stQ,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					if !queued {
						queued = true
						hcQ.win.input.enqueuePendingInput(pendingInput{kind: inputKindText, text: "!"})
					}
				},
			}).ID("q").Style(NewStyle().Width(120).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, false)
		defer hcQ.Close()
		qID, _ := hcQ.win.pipeline.tree.lookupByID("q")
		hcQ.Focus(uint64(qID))
		hcQ.Settle()
		hcQ.win.sendText("hi")
		if stQ.PeekText() != "hi!" {
			t.Fatalf("sendText did not drain pending input on exit: %q", stQ.PeekText())
		}
	})

	// 8. R0-P1-11 + P2-5 + P2-8: Measure double-known skip, Baselines fallback, empty caret align, redacted inspect.
	t.Run("measure_baselines_caret_and_redacted_inspect", func(t *testing.T) {
		st := NewTextFieldState("hello")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("mb").Style(NewStyle().Width(120).Height(28).TextAlign(Center).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("mb")
		n := hc.win.pipeline.tree.arena.resolve(id)
		ec := n.editableCold()
		ec.clearLayoutCache()
		leaf := &editableLeaf{pipeline: hc.win.pipeline, nodeID: id}
		sz := leaf.Measure(layout.Size[float32]{Width: 120, Height: 28}, layout.Size[layout.AvailableSpace]{})
		if sz.Width != 120 || sz.Height != 28 || ec.para != nil || ec.blocks != nil {
			t.Fatalf("double-known Measure did not skip layout: sz=%+v para=%v", sz, ec.para)
		}
		bl := leaf.Baselines(layout.Size[float32]{Width: 120, Height: 28})
		if !bl.HasFirst || !(bl.First > 0) {
			t.Fatalf("Baselines fallback failed: %+v", bl)
		}
		// Empty fonts returns zero LeafBaselines rather than HasFirst:true, First:0.
		leafNoFont := &editableLeaf{pipeline: &framePipeline{tree: hc.win.pipeline.tree}, nodeID: id}
		if got := leafNoFont.Baselines(layout.Size[float32]{Width: 120, Height: 28}); got.HasFirst {
			t.Fatalf("Baselines without fonts must return zero value, got %+v", got)
		}
		// Empty caret centering and RTL empty caret without placeholder (R2 P1-6).
		cr := Rect{X: 10, Y: 5, Width: 100, Height: 24}
		if x := emptyEditableCaretX(cr, Center, nil, false); x <= cr.X || x >= cr.X+cr.Width {
			t.Fatalf("centered empty caret x=%v out of interior", x)
		}
		if x := emptyEditableCaretX(cr, Start, nil, true); x != cr.X+cr.Width-1 {
			t.Fatalf("RTL empty caret without placeholder x=%v, want %v", x, cr.X+cr.Width-1)
		}
		// P2-8: buildInspectEditableText enforces n.flags&flagRedacted even when ec.redacted is false.
		ec.redacted = false
		n.flags |= flagRedacted
		info := buildInspectEditableText(n, ec, textLayoutEnvSig{effectiveTextScale: 1})
		if !info.Redacted || info.Content != "" {
			t.Fatalf("buildInspectEditableText leaked unredacted content: %+v", info)
		}
	})

	// 9. Same-frame state swap + blur fires OnEditEnd exactly once, and Overlay EditableText matches Oracle.
	t.Run("swap_plus_blur_and_overlay", func(t *testing.T) {
		s1 := NewTextFieldState("one")
		s2 := NewTextFieldState("two")
		swapped := NewState(false)
		ends := 0
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			cur := s1
			if swapped.Get(cx) {
				cur = s2
			}
			return Column(
				EditableText(EditableTextSpec{
					State:      cur,
					LineLimits: SingleLine(),
					OnEditEnd:  func(*Cx, EditEndEvent) { ends++ },
				}).ID("ed").Style(NewStyle().Width(120).Height(28).Build()),
				Div().ID("other").Focusable(true).Style(NewStyle().Width(60).Height(28).Build()),
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()
		swapped.Set(true)
		hc.Blur()
		hc.Settle()
		if ends != 1 {
			t.Fatalf("same-frame swap+blur fired OnEditEnd %d times, want 1", ends)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// Overlay hosting EditableText (entry 2).
		ovState := NewTextFieldState("ov")
		hcOv := newEditableTestHC(Func(func(*Cx) Element {
			return Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      ovState,
						LineLimits: SingleLine(),
					}).ID("oved").Style(NewStyle().Width(140).Height(28).Build())
				},
			})
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcOv.Close()
		ovID, err := hcOv.win.pipeline.tree.lookupByID("oved")
		if err != nil {
			t.Fatal(err)
		}
		hcOv.Focus(uint64(ovID))
		hcOv.Settle()
		hcOv.SendText("!")
		hcOv.Settle()
		if ovState.PeekText() != "ov!" {
			t.Fatalf("overlay editable text = %q, want \"ov!\"", ovState.PeekText())
		}
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEditableTextR2Regressions(t *testing.T) {
	// P0-1: Grow(1) + Height(80) multi-line field width change invalidates resolvedSig cache.
	t.Run("flex_width_change_resolves", func(t *testing.T) {
		st := NewTextFieldState("hello world this is a long wrapping line inside flex")
		wide := NewState(true)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			boxW := float32(280)
			if !wide.Get(cx) {
				boxW = 90
			}
			return Row(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: MultiLine(1, 5),
				}).ID("flexed").Style(NewStyle().Grow(1).Height(80).Build()),
			).Style(NewStyle().Width(boxW).Height(80).Build())
		}), nil, 400, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("flexed")
		ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
		linesWide := ec.blocks.LineCount()
		wide.Set(false)
		hc.Settle()
		if ec.blocks.LineCount() <= linesWide {
			t.Fatalf("expected more wrapped lines after narrowing flex box: wide=%d narrow=%d", linesWide, ec.blocks.LineCount())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// P0-2: Row(AlignBaseline) + fixed size + LineHeight(1.8) + scale 1x -> 2x uses strut formula.
	t.Run("baselines_strut_cross_scale", func(t *testing.T) {
		st := NewTextFieldState("Base")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Row(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
				}).ID("bl").Style(NewStyle().Width(120).Height(40).FontSize(16).LineHeight(1.8).Build()),
				Text("Ref").Style(NewStyle().FontSize(16).LineHeight(1.8).Build()),
			).Style(NewStyle().AlignItems(Baseline).Build())
		}), nil, 400, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("bl")
		ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
		leaf := &editableLeaf{pipeline: hc.win.pipeline, nodeID: id}
		for _, sc := range []float32{1, 2} {
			hc.Resize(400, 200, sc)
			hc.Settle()
			hc.win.pipeline.layoutScale = sc
			bl := leaf.Baselines(layout.Size[float32]{Width: 120, Height: 40})
			want := ec.para.Baseline / sc
			if !bl.HasFirst || bl.First != want {
				t.Fatalf("scale=%v: Baselines.First=%v, want para.Baseline/scale=%v", sc, bl.First, want)
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("scale=%v VerifyIncremental: %v", sc, err)
			}
		}
	})

	// P0-3: clearLayoutCache zeroes layoutTextRev; placeholder clear zeroes placeholderKey.
	t.Run("cache_clear_and_placeholder", func(t *testing.T) {
		hide := NewState(false)
		st := NewTextFieldState("")
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return Div(
				EditableText(EditableTextSpec{
					State:       st,
					LineLimits:  SingleLine(),
					Placeholder: "Hint",
				}).ID("ph").Style(NewStyle().Width(140).Height(30).Build()),
			).Style(NewStyle().Hidden(hide.Get(cx)).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ph")
		ec := hc.win.pipeline.tree.arena.resolve(id).editableCold()
		if ec.placeholderPara == nil || ec.placeholderKey == (editableLayoutKey{}) {
			t.Fatal("expected populated placeholder cache on empty field")
		}
		hc.Focus(uint64(id))
		hc.Settle()
		hc.SendText("abc")
		hc.Settle()
		if ec.placeholderPara != nil || ec.placeholderKey != (editableLayoutKey{}) {
			t.Fatalf("placeholder key leaked after input: para=%v key=%+v", ec.placeholderPara, ec.placeholderKey)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		hide.Set(true)
		hc.Settle()
		if ec.layoutTextRev != 0 || ec.para != nil {
			t.Fatalf("hidden clearLayoutCache left layoutTextRev=%d para=%v", ec.layoutTextRev, ec.para)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// P1-2: BiDi and hard-break End prefer AffinityStrong.
	t.Run("line_edge_bidi_and_hard_break_affinity", func(t *testing.T) {
		st := NewTextFieldState("abc שלום\nnext")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 4),
			}).ID("bidi").Style(NewStyle().Width(240).Build())
		}), nil, 400, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("bidi")
		hc.Focus(uint64(id))
		hc.Settle()
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		hc.win.sendKey(editableLineEndKey())
		hc.Settle()
		if st.affinity != text.AffinityStrong {
			t.Fatalf("hard-break BiDi End affinity=%v, want AffinityStrong", st.affinity)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// P1-3 / P1-4 / P1-5: Escape, Tab/Shift+Tab, KeySpace empty Text, Alt text, read-only invalid UTF-8 & Ctrl+Y.
	t.Run("keyboard_routing_edge_cases", func(t *testing.T) {
		st := NewTextFieldState("a")
		readOnly := NewState(false)
		acceptsTab := NewState(true)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					ReadOnly:   readOnly.Get(cx),
					AcceptsTab: acceptsTab.Get(cx),
				}).ID("ed").Style(NewStyle().Width(180).Height(30).Build()),
				Div().ID("nxt").Focusable(true).Style(NewStyle().Width(60).Height(28).Build()),
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		nxtID, _ := hc.win.pipeline.tree.lookupByID("nxt")
		hc.Focus(uint64(edID))
		hc.Settle()

		// Escape with control Text must return false (bubbles to blur).
		hc.win.sendKey(KeyEvent{Key: KeyEscape, Text: "\x1b"})
		hc.Settle()
		if hc.FocusedNode() != 0 {
			t.Fatalf("Escape with control Text was swallowed; focus=%d", hc.FocusedNode())
		}
		hc.Focus(uint64(edID))
		hc.Settle()

		// AcceptsTab writable: Tab inserts '\t'; Shift+Tab consumes without moving focus.
		hc.win.sendKey(KeyEvent{Key: KeyTab, Text: "\t"})
		hc.Settle()
		if st.PeekText() != "a\t" {
			t.Fatalf("Tab did not insert tab: %q", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift, Text: "\t"})
		hc.Settle()
		if hc.FocusedNode() != uint64(edID) {
			t.Fatalf("AcceptsTab Shift+Tab unexpectedly moved focus to %d", hc.FocusedNode())
		}

		// KeySpace with empty Text inserts " ".
		hc.win.sendKey(KeyEvent{Key: KeySpace})
		hc.Settle()
		if st.PeekText() != "a\t " {
			t.Fatalf("KeySpace empty Text got %q, want \"a\\t \"", st.PeekText())
		}
		// Alt/Option character input follows platform policy (allowAltTextInput).
		hc.win.sendKey(KeyEvent{Key: "s", Text: "ß", Modifiers: ModifierAlt})
		hc.Settle()
		wantAfterAlt := "a\t "
		if allowAltTextInput(runtime.GOOS) {
			wantAfterAlt = "a\t ß"
		}
		if st.PeekText() != wantAfterAlt {
			t.Fatalf("Alt text input (goos=%s) got %q, want %q", runtime.GOOS, st.PeekText(), wantAfterAlt)
		}
		if !allowAltTextInput(runtime.GOOS) {
			hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
			altHandled := hc.win.dispatchKeyL15Editable(hc.win.pipeline.tree, edID, hc.win.focus.pendingSeq, KeyEvent{Key: "s", Text: "ß", Modifiers: ModifierAlt})
			hc.win.input.leaveInputDispatch()
			if altHandled {
				t.Fatal("non-darwin Alt text must not be consumed by L1.5")
			}
		}
		// Single control rune in generic Text returns false (not swallowed).
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		ctrlHandled := hc.win.dispatchKeyL15Editable(hc.win.pipeline.tree, edID, hc.win.focus.pendingSeq, KeyEvent{Key: "g", Text: "\x07"})
		hc.win.input.leaveInputDispatch()
		if ctrlHandled {
			t.Fatal("single control rune Text must return false from L1.5")
		}

		// acceptsTab=false: Tab moves focus even with Text: "\t".
		acceptsTab.Set(false)
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: KeyTab, Text: "\t"})
		hc.Settle()
		if hc.FocusedNode() != uint64(nxtID) {
			t.Fatalf("Tab with AcceptsTab=false did not move focus: got %d want %d", hc.FocusedNode(), nxtID)
		}

		// ReadOnly: invalid UTF-8 (generic & KeySpace) reports error and consumes; valid text/KeySpace bubble without mutating (D3980).
		readOnly.Set(true)
		acceptsTab.Set(true)
		hc.Focus(uint64(edID))
		hc.Settle()
		before := st.PeekText()
		errBefore := len(hc.Errors())
		hc.win.sendKey(KeyEvent{Key: KeySpace})
		hc.win.sendKey(KeyEvent{Key: KeySpace, Text: string([]byte{0xff})})
		hc.win.sendKey(KeyEvent{Key: "a", Text: "a"})
		hc.win.sendKey(KeyEvent{Key: "a", Text: string([]byte{0xff})})
		hc.Settle()
		if st.PeekText() != before {
			t.Fatalf("ReadOnly input mutated text: %q", st.PeekText())
		}
		utf8Errs := 0
		for _, err := range hc.Errors()[errBefore:] {
			if errors.Is(err, errInvalidUTF8Text) {
				utf8Errs++
			}
		}
		if utf8Errs != 2 {
			t.Fatalf("ReadOnly invalid UTF-8 recorded %d errors (want 2): %v", utf8Errs, hc.Errors()[errBefore:])
		}
		// Verify Tab on ReadOnly+AcceptsTab also moves focus to nxt.
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if hc.FocusedNode() != uint64(nxtID) {
			t.Fatalf("ReadOnly Tab did not move focus: got %d want %d", hc.FocusedNode(), nxtID)
		}
		// Verify non-darwin read-only Ctrl+Y behavior via handleEditableModKey directly.
		ec := hc.win.pipeline.tree.arena.resolve(edID).editableCold()
		if got := hc.win.handleEditableModKey(hc.win.pipeline.tree, hc.win.pipeline.tree.arena.resolve(edID), ec, "y"); got != (runtime.GOOS != "darwin") {
			t.Fatalf("handleEditableModKey(y) = %v, want %v", got, runtime.GOOS != "darwin")
		}
	})

	// P1-6: empty multi-line RTL field without placeholder places caret at trailing edge.
	t.Run("empty_multiline_rtl_caret", func(t *testing.T) {
		st := NewTextFieldState("")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 4),
			}).ID("mlrtl").Style(NewStyle().Width(140).Build())
		}), nil, 300, 200, 1, LayoutDirectionRightToLeft, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("mlrtl")
		hc.Focus(uint64(id))
		hc.Settle()
		sc := hc.win.pipeline.render.presentedScene()
		n := hc.win.pipeline.tree.arena.resolve(id)
		cr := editableContentRect(n)
		wantX := cr.X + cr.Width - 1
		found := false
		for _, q := range sc.Quads {
			if q.Bounds.W == 1 && q.Bounds.X == wantX {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("empty multi-line RTL caret not found at x=%v (contentRect=%+v, quads=%+v)", wantX, cr, sc.Quads)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// Multi-codepoint grapheme inserts coalesce; whitespace inserts break coalescing.
	t.Run("insert_merge_grapheme", func(t *testing.T) {
		st := NewTextFieldState("")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("mg").Style(NewStyle().Width(180).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("mg")
		hc.Focus(uint64(id))
		hc.Settle()
		hc.win.sendText("a")
		hc.win.sendText("e\u0301")
		hc.win.sendText(" ")
		hc.win.sendText("b")
		hc.Settle()
		if st.PeekText() != "ae\u0301 b" {
			t.Fatalf("got %q, want \"ae\\u0301 b\"", st.PeekText())
		}
		if !st.Undo() || st.PeekText() != "ae\u0301 " {
			t.Fatalf("undo 1 got %q, want \"ae\\u0301 \"", st.PeekText())
		}
		if !st.Undo() || st.PeekText() != "ae\u0301" {
			t.Fatalf("undo 2 got %q, want \"ae\\u0301\"", st.PeekText())
		}
		if !st.Undo() || st.PeekText() != "" {
			t.Fatalf("undo 3 got %q, want \"\"", st.PeekText())
		}
	})
}

func TestEditableTextR3Regressions(t *testing.T) {
	// P0-1: multi-line AcceptsTab(true) block indent/outdent with tail-line-at-col-0 exclusion.
	t.Run("multiline_tab_indent_outdent", func(t *testing.T) {
		st := NewTextFieldState("abc\ndef\nghi")
		changes := 0
		var filterMode string
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: MultiLine(2, 6),
				AcceptsTab: true,
				OnChange: func(*Cx, string) {
					changes++
				},
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					switch filterMode {
					case "reject":
						return "", ch.OldSelection, false
					case "bad_utf8":
						return string([]byte{0xff}), ch.NewSelection, true
					default:
						return ch.NewText, ch.NewSelection, true
					}
				},
			}).ID("tabml").Style(NewStyle().Width(240).Height(120).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("tabml")
		hc.Focus(uint64(id))
		hc.Settle()

		// Multi-line selection ending at col 0 of line 3 ("abc\ndef\n") indents lines 1 & 2 only.
		st.SetSelection(TextSelection{Anchor: 0, Focus: 8})
		changes = 0
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if st.PeekText() != "\tabc\n\tdef\nghi" || st.PeekSelection() != (TextSelection{Anchor: 0, Focus: 10}) {
			t.Fatalf("indent got text=%q sel=%+v", st.PeekText(), st.PeekSelection())
		}
		if changes != 1 {
			t.Fatalf("indent OnChange count=%d, want 1", changes)
		}
		// Single Undo reverts both lines atomically.
		if !st.Undo() || st.PeekText() != "abc\ndef\nghi" {
			t.Fatalf("indent undo got %q", st.PeekText())
		}

		// Reverse selection mid-line preserves direction across indent and outdent.
		st.SetSelection(TextSelection{Anchor: 5, Focus: 1})
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if st.PeekText() != "\tabc\n\tdef\nghi" || st.PeekSelection() != (TextSelection{Anchor: 7, Focus: 2}) {
			t.Fatalf("reverse indent got text=%q sel=%+v", st.PeekText(), st.PeekSelection())
		}
		// Shift+Tab outdents back cleanly in a single step.
		changes = 0
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		hc.Settle()
		if st.PeekText() != "abc\ndef\nghi" || st.PeekSelection() != (TextSelection{Anchor: 5, Focus: 1}) || changes != 1 {
			t.Fatalf("reverse outdent got text=%q sel=%+v changes=%d", st.PeekText(), st.PeekSelection(), changes)
		}

		// Outdent with no leading tabs consumes without recording undo or firing OnChange.
		st.ClearHistory()
		changes = 0
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		hc.Settle()
		if st.PeekCanUndo() || changes != 0 {
			t.Fatalf("no-op outdent polluted history=%v changes=%d", st.PeekCanUndo(), changes)
		}

		// Partial outdent removes leading tab only where present; collapsed Shift+Tab outdents current line.
		st.SetText("\tabc\ndef")
		st.SetSelection(TextSelection{Anchor: 0, Focus: len("\tabc\ndef")})
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		hc.Settle()
		if st.PeekText() != "abc\ndef" || st.PeekSelection() != (TextSelection{Anchor: 0, Focus: 7}) {
			t.Fatalf("partial outdent got text=%q sel=%+v", st.PeekText(), st.PeekSelection())
		}
		st.SetText("\tabc")
		st.SetSelection(CollapsedSelection(2))
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		hc.Settle()
		if st.PeekText() != "abc" || st.PeekSelection() != CollapsedSelection(1) {
			t.Fatalf("collapsed outdent got text=%q sel=%+v", st.PeekText(), st.PeekSelection())
		}

		// Single-line selection + Tab still replaces selection with '\t'.
		st.SetText("abc\ndef")
		st.SetSelection(TextSelection{Anchor: 1, Focus: 2})
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if st.PeekText() != "a\tc\ndef" {
			t.Fatalf("single-line Tab replace got %q", st.PeekText())
		}

		// Option/Alt+Tab must NOT indent or insert.
		st.SetText("abc\ndef")
		st.SetSelection(TextSelection{Anchor: 0, Focus: 7})
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierAlt})
		hc.Settle()
		if st.PeekText() != "abc\ndef" {
			t.Fatalf("Alt+Tab must not indent, got %q", st.PeekText())
		}

		// InputFilter reject and invalid UTF-8 paths on block indent.
		filterMode = "reject"
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if st.PeekText() != "abc\ndef" {
			t.Fatalf("rejected block indent mutated text: %q", st.PeekText())
		}
		filterMode = "bad_utf8"
		errBefore := len(hc.Errors())
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if len(hc.Errors()) <= errBefore || st.PeekText() != "abc\ndef" {
			t.Fatalf("invalid UTF-8 filter on block indent errors=%v text=%q", hc.Errors()[errBefore:], st.PeekText())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// P1-1 (D3980): writable EditableText protects Space/Shift+Space/single printable keys from L4 bindings.
	t.Run("l4_binding_protection", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		actSpace := NewAction("act.space", Interact)
		actK := NewAction("act.k", Interact)
		actCtrlK := NewAction("act.ctrlk", Interact)
		app.RegisterActions(actSpace, actK, actCtrlK)
		spaceHits, kHits, ctrlKHits := 0, 0, 0
		app.On(actSpace.Handle(func(*Cx) error { spaceHits++; return nil }))
		app.On(actK.Handle(func(*Cx) error { kHits++; return nil }))
		app.On(actCtrlK.Handle(func(*Cx) error { ctrlKHits++; return nil }))
		if err := app.BindKeys(
			Key("space", actSpace),
			Key("shift-space", actSpace),
			Key("k", actK),
			Key("shift-k", actK),
			Key("ctrl-k", actCtrlK),
		); err != nil {
			t.Fatal(err)
		}
		st := NewTextFieldState("")
		readOnly := NewState(false)
		disabled := NewState(false)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					ReadOnly:   readOnly.Get(cx),
				}).ID("ed").Disabled(disabled.Get(cx)).Style(NewStyle().Width(180).Height(30).Build()),
				Div().ID("other").Focusable(true).Style(NewStyle().Width(60).Height(28).Build()),
			)
		}), app, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		edID, _ := hc.win.pipeline.tree.lookupByID("ed")
		otherID, _ := hc.win.pipeline.tree.lookupByID("other")
		hc.Focus(uint64(edID))
		hc.Settle()

		// Even with empty Text, Space/Shift+Space/k/Shift+k must skip L4 and insert nothing for "k".
		hc.win.sendKey(KeyEvent{Key: "k"})
		hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierShift})
		hc.win.sendKey(KeyEvent{Key: KeySpace, Modifiers: ModifierShift, Text: " "})
		hc.Settle()
		if spaceHits != 0 || kHits != 0 {
			t.Fatalf("L4 stole keys from writable EditableText: space=%d k=%d", spaceHits, kHits)
		}
		// Ctrl+K is NOT protected and still invokes L4.
		hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
		hc.Settle()
		if ctrlKHits != 1 {
			t.Fatalf("Ctrl+K should still hit L4, got %d", ctrlKHits)
		}
		// ReadOnly field does NOT block L4 (including text-bearing char keys and Space/Shift+Space).
		readOnly.Set(true)
		hc.Settle()
		beforeRO := st.PeekText()
		hc.win.sendKey(KeyEvent{Key: "k"})
		hc.win.sendKey(KeyEvent{Key: "k", Text: "k"})
		hc.win.sendKey(KeyEvent{Key: KeySpace})
		hc.win.sendKey(KeyEvent{Key: KeySpace, Text: " "})
		hc.win.sendKey(KeyEvent{Key: KeySpace, Modifiers: ModifierShift, Text: " "})
		hc.Settle()
		if kHits != 2 || spaceHits != 3 || st.PeekText() != beforeRO {
			t.Fatalf("ReadOnly field should pass all keys to L4 without mutating: k=%d space=%d text=%q", kHits, spaceHits, st.PeekText())
		}
		// Disabled or unfocused field allows L4.
		readOnly.Set(false)
		disabled.Set(true)
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: "k"})
		hc.Settle()
		if kHits != 3 {
			t.Fatalf("Disabled field should allow L4 k binding, got %d", kHits)
		}
		disabled.Set(false)
		hc.Focus(uint64(otherID))
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: "k"})
		hc.Settle()
		if kHits != 4 {
			t.Fatalf("Unfocused field should allow L4 k binding, got %d", kHits)
		}
		// Verify isSinglePrintableKey guards empty and multi-rune names.
		if isSinglePrintableKey("") || isSinglePrintableKey(KeyEnter) || isSinglePrintableKey("\x07") || !isSinglePrintableKey("a") {
			t.Fatal("isSinglePrintableKey returned unexpected classification")
		}
	})

	// P1-2 (D3981) & P2-5: cross-platform Alt text policy and Ctrl+Y redo policy.
	t.Run("platform_alt_and_redoy_policy", func(t *testing.T) {
		cases := []struct {
			goos      string
			wantAlt   bool
			wantRedoY bool
		}{
			{"darwin", true, false},
			{"linux", false, true},
			{"windows", false, true},
		}
		for _, tc := range cases {
			if got := allowAltTextInput(tc.goos); got != tc.wantAlt {
				t.Fatalf("allowAltTextInput(%q)=%v want %v", tc.goos, got, tc.wantAlt)
			}
			if got := textInputModifiersAllowed(ModifierAlt, tc.goos); got != tc.wantAlt {
				t.Fatalf("textInputModifiersAllowed(Alt,%q)=%v want %v", tc.goos, got, tc.wantAlt)
			}
			if textInputModifiersAllowed(ModifierControl, tc.goos) || textInputModifiersAllowed(ModifierCommand, tc.goos) {
				t.Fatalf("Ctrl/Cmd must never pass textInputModifiersAllowed(%q)", tc.goos)
			}
			if got := redoYKeyAllowed(tc.goos); got != tc.wantRedoY {
				t.Fatalf("redoYKeyAllowed(%q)=%v want %v", tc.goos, got, tc.wantRedoY)
			}
		}
		st := NewTextFieldState("a")
		readOnly := NewState(false)
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				ReadOnly:   readOnly.Get(cx),
			}).ID("ry").Style(NewStyle().Width(140).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ry")
		n := hc.win.pipeline.tree.arena.resolve(id)
		ec := n.editableCold()
		st.SetText("ab")
		st.Undo()
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		if hc.win.handleEditableModKeyForOS(hc.win.pipeline.tree, n, ec, "y", "darwin") {
			hc.win.input.leaveInputDispatch()
			t.Fatal("darwin mod+y must return false")
		}
		if !hc.win.handleEditableModKeyForOS(hc.win.pipeline.tree, n, ec, "y", "linux") || st.PeekText() != "ab" {
			hc.win.input.leaveInputDispatch()
			t.Fatalf("linux writable Ctrl+Y failed: text=%q", st.PeekText())
		}
		hc.win.input.leaveInputDispatch()
		st.Undo()
		readOnly.Set(true)
		hc.Settle()
		n = hc.win.pipeline.tree.arena.resolve(id)
		ec = n.editableCold()
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		defer hc.win.input.leaveInputDispatch()
		if !hc.win.handleEditableModKeyForOS(hc.win.pipeline.tree, n, ec, "y", "windows") || st.PeekText() != "a" {
			t.Fatalf("windows read-only Ctrl+Y must consume without redo: text=%q", st.PeekText())
		}
	})

	// P1-3: unified KeySpace/text path and multi-rune line-break/control rejection.
	t.Run("unified_text_and_multiline_ctrl_filter", func(t *testing.T) {
		if !isAllLineBreakOrControl("\r\n") || !isAllLineBreakOrControl("\x07\n") || isAllLineBreakOrControl("") || isAllLineBreakOrControl("a\n") {
			t.Fatal("isAllLineBreakOrControl classification mismatch")
		}
		st := NewTextFieldState("x")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("ut").Style(NewStyle().Width(160).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ut")
		hc.Focus(uint64(id))
		hc.Settle()
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		defer hc.win.input.leaveInputDispatch()
		tStore := hc.win.pipeline.tree
		seq := hc.win.focus.pendingSeq
		if hc.win.dispatchKeyL15Editable(tStore, id, seq, KeyEvent{Key: KeyEnter, Modifiers: ModifierShift, Text: "\r\n"}) {
			t.Fatal("Shift+Enter with CRLF Text must return false from L1.5")
		}
		if hc.win.dispatchKeyL15Editable(tStore, id, seq, KeyEvent{Key: KeySpace, Text: "\x07"}) {
			t.Fatal("KeySpace with control Text must return false from L1.5")
		}
		if hc.win.dispatchKeyL15Editable(tStore, id, seq, KeyEvent{Key: KeySpace, Modifiers: ModifierAlt}) {
			t.Fatal("Alt+KeySpace with empty Text must return false")
		}
		if !hc.win.dispatchKeyL15Editable(tStore, id, seq, KeyEvent{Key: KeySpace}) || st.PeekText() != "x " {
			t.Fatalf("KeySpace empty Text got %q", st.PeekText())
		}
	})

	// P1-4: handleEditableDelete full branch coverage + multi-line Enter/mod+Enter +
	// multi-line selection/placeholder + soft-wrap AffinityBefore + TypeText close mid-stream + non-finite guards.
	t.Run("delete_multiline_and_misc_branches", func(t *testing.T) {
		st := NewTextFieldState("one two\nthree four")
		readOnly := NewState(false)
		submits := 0
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State:       st,
				LineLimits:  MultiLine(2, 5),
				ReadOnly:    readOnly.Get(cx),
				Placeholder: "Enter notes",
				OnSubmit: func(*Cx) {
					submits++
				},
			}).ID("ml").Style(NewStyle().Width(220).Height(100).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ml")
		hc.Focus(uint64(id))
		hc.Settle()

		// Multi-line selection highlight quad check.
		st.SetSelection(TextSelection{Anchor: 0, Focus: 5})
		hc.Settle()
		sc := hc.win.pipeline.render.presentedScene()
		if len(sc.Quads) < 2 {
			t.Fatalf("expected selection and caret quads on multi-line field, got %d", len(sc.Quads))
		}
		// Delete selection via Backspace and Delete; unsupported modifier returns false.
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.Settle()
		if st.PeekText() != "wo\nthree four" {
			t.Fatalf("selection Backspace got %q", st.PeekText())
		}
		// Backspace at start is a no-op; Delete at end is a no-op.
		st.SetSelection(CollapsedSelection(0))
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.Settle()
		if st.PeekText() != "wo\nthree four" {
			t.Fatalf("Backspace at start mutated text: %q", st.PeekText())
		}
		st.SetSelection(CollapsedSelection(len(st.PeekText())))
		hc.win.sendKey(KeyEvent{Key: KeyDelete})
		hc.Settle()
		if st.PeekText() != "wo\nthree four" {
			t.Fatalf("Delete at end mutated text: %q", st.PeekText())
		}
		// Single grapheme Backspace & Delete, word Backspace & Delete, darwin Command line Backspace & Delete.
		st.SetText("alpha beta gamma")
		st.SetSelection(CollapsedSelection(5))
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.Settle()
		if st.PeekText() != "alph beta gamma" {
			t.Fatalf("single Backspace got %q", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: KeyDelete})
		hc.Settle()
		if st.PeekText() != "alphbeta gamma" {
			t.Fatalf("single Delete got %q", st.PeekText())
		}
		word := wordModForOS(runtime.GOOS)
		hc.win.sendKey(KeyEvent{Key: KeyBackspace, Modifiers: word})
		hc.Settle()
		if st.PeekText() != "beta gamma" {
			t.Fatalf("word Backspace got %q", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: KeyDelete, Modifiers: word})
		hc.Settle()
		if st.PeekText() != " gamma" {
			t.Fatalf("word Delete got %q", st.PeekText())
		}
		n := hc.win.pipeline.tree.arena.resolve(id)
		ec := n.editableCold()
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		if hc.win.handleEditableDelete(hc.win.pipeline.tree, id, ec, false, ModifierControl|ModifierAlt, word) {
			t.Fatal("unsupported modifier on Delete/Backspace must return false")
		}
		if runtime.GOOS == "darwin" {
			st.SetText("hello world")
			st.SetSelection(CollapsedSelection(5))
			hc.win.handleEditableDelete(hc.win.pipeline.tree, id, ec, false, ModifierCommand, word)
			if st.PeekText() != " world" {
				t.Fatalf("darwin Cmd+Backspace got %q", st.PeekText())
			}
			hc.win.handleEditableDelete(hc.win.pipeline.tree, id, ec, true, ModifierCommand, word)
			if st.PeekText() != "" {
				t.Fatalf("darwin Cmd+Delete got %q", st.PeekText())
			}
		}
		hc.win.input.leaveInputDispatch()

		// Multi-line Enter inserts newline; mod+Enter fires OnSubmit; ReadOnly blocks delete/Enter.
		st.SetText("hi")
		st.SetSelection(CollapsedSelection(2))
		hc.win.sendKey(KeyEvent{Key: KeyEnter})
		hc.Settle()
		if st.PeekText() != "hi\n" {
			t.Fatalf("multi-line Enter got %q", st.PeekText())
		}
		hc.win.sendKey(KeyEvent{Key: KeyEnter, Modifiers: modKeyForOS(runtime.GOOS)})
		hc.Settle()
		if submits != 1 {
			t.Fatalf("multi-line mod+Enter submits=%d, want 1", submits)
		}
		readOnly.Set(true)
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: KeyBackspace})
		hc.win.sendKey(KeyEvent{Key: KeyEnter})
		hc.Settle()
		if st.PeekText() != "hi\n" {
			t.Fatalf("ReadOnly mutated multi-line text: %q", st.PeekText())
		}
		// Empty multi-line placeholder renders cleanly.
		readOnly.Set(false)
		st.SetText("")
		hc.Settle()
		if ec.placeholderPara == nil {
			t.Fatal("expected placeholderPara on empty multi-line field")
		}
		// Soft-wrap End at a hanging-space wrap falls back to PrevGrapheme with AffinityStrong
		// when LineOf(end, AffinityBefore) assigns end to the next visual line.
		st.SetText("supercalifragilistic expialidocious wrapping text here")
		hc.Settle()
		st.SetSelection(CollapsedSelection(0))
		hc.Settle()
		_, line0End := ec.blocks.LineBounds(0, text.AffinityStrong)
		hc.win.sendKey(editableLineEndKey())
		hc.Settle()
		if ec.blocks.LineCount() < 2 || st.PeekSelection().Focus != text.PrevGrapheme(st.PeekText(), line0End) || st.affinity != text.AffinityStrong {
			t.Fatalf("soft-wrap End got lines=%d sel=%+v aff=%v (line0End=%d)", ec.blocks.LineCount(), st.PeekSelection(), st.affinity, line0End)
		}
		// Non-finite lineHeightPx guard.
		badEC := editableCold{fontSize: 16, lineHeight: float32(math.NaN())}
		if badEC.lineHeightPx(1, textLayoutEnvSig{effectiveTextScale: 1}) != 0 {
			t.Fatal("NaN lineHeight must yield 0 lineHeightPx")
		}
		badEC.lineHeight = float32(math.Inf(1))
		if badEC.lineHeightPx(1, textLayoutEnvSig{effectiveTextScale: 1}) != 0 {
			t.Fatal("+Inf lineHeight must yield 0 lineHeightPx")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}

		// TypeText early-exit when window closes mid-stream.
		var seen []string
		stClose := NewTextFieldState("")
		var hcClose *headlessCore
		hcClose = newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stClose,
				LineLimits: SingleLine(),
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					seen = append(seen, ch.Inserted)
					hcClose.Close()
					return ch.NewText, ch.NewSelection, true
				},
			}).ID("cl").Style(NewStyle().Width(140).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		clID, _ := hcClose.win.pipeline.tree.lookupByID("cl")
		hcClose.Focus(uint64(clID))
		hcClose.Settle()
		hcClose.TypeText("abc")
		if len(seen) != 1 || seen[0] != "a" {
			t.Fatalf("TypeText should stop after Close(), seen=%v", seen)
		}
	})
}

func TestEditableTextR4Regressions(t *testing.T) {
	// P0-1: Shift+Tab computes deltaStart/deltaEnd against original coordinates without drift.
	t.Run("outdent_selection_no_drift", func(t *testing.T) {
		cases := []struct {
			name     string
			text     string
			sel      TextSelection
			wantText string
			wantSel  TextSelection
		}{
			{"two_lines_fwd", "\ta\n\tb", TextSelection{Anchor: 0, Focus: 4}, "a\nb", TextSelection{Anchor: 0, Focus: 2}},
			{"two_lines_rev", "\ta\n\tb", TextSelection{Anchor: 4, Focus: 0}, "a\nb", TextSelection{Anchor: 2, Focus: 0}},
			{"four_tabs_prefix", "\t\n\t\n\t\n\txyz", TextSelection{Anchor: 0, Focus: 8}, "\n\n\nxyz", TextSelection{Anchor: 0, Focus: 4}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewTextFieldState(tc.text)
				st.SetSelection(tc.sel)
				hc := newEditableTestHC(Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      st,
						LineLimits: MultiLine(2, 6),
						AcceptsTab: true,
					}).ID("od").Style(NewStyle().Width(200).Height(100).Build())
				}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
				defer hc.Close()
				id, _ := hc.win.pipeline.tree.lookupByID("od")
				hc.Focus(uint64(id))
				hc.Settle()
				hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
				hc.Settle()
				if st.PeekText() != tc.wantText || st.PeekSelection() != tc.wantSel {
					t.Fatalf("got text=%q sel=%+v, want text=%q sel=%+v", st.PeekText(), st.PeekSelection(), tc.wantText, tc.wantSel)
				}
			})
		}
	})

	// P1-1: Single whole-line selection containing a line break enters block indent (forward & reverse).
	t.Run("single_whole_line_tab_indents", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			sel     TextSelection
			wantSel TextSelection
		}{
			{"forward", TextSelection{Anchor: 0, Focus: 4}, TextSelection{Anchor: 0, Focus: 5}},
			{"reverse", TextSelection{Anchor: 4, Focus: 0}, TextSelection{Anchor: 5, Focus: 0}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := NewTextFieldState("abc\ndef")
				st.SetSelection(tc.sel)
				changes := 0
				hc := newEditableTestHC(Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      st,
						LineLimits: MultiLine(2, 4),
						AcceptsTab: true,
						OnChange:   func(*Cx, string) { changes++ },
					}).ID("wl").Style(NewStyle().Width(200).Height(80).Build())
				}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
				defer hc.Close()
				id, _ := hc.win.pipeline.tree.lookupByID("wl")
				hc.Focus(uint64(id))
				hc.Settle()
				hc.win.sendKey(KeyEvent{Key: KeyTab})
				hc.Settle()
				if st.PeekText() != "\tabc\ndef" || st.PeekSelection() != tc.wantSel || changes != 1 {
					t.Fatalf("got text=%q sel=%+v changes=%d", st.PeekText(), st.PeekSelection(), changes)
				}
				if !st.Undo() || st.PeekText() != "abc\ndef" {
					t.Fatalf("single Undo failed: %q", st.PeekText())
				}
			})
		}
	})

	// P1-2: applyBlockIndent preserves untouched CRLF/\v under nil/identity filters and sanitizes only filter diffs.
	t.Run("block_indent_preserves_untouched_breaks_and_controls", func(t *testing.T) {
		for _, tc := range []struct {
			init         string
			wantIndented string
			wantInject   string
		}{
			{"a\r\nb", "\ta\r\n\tb", "\ta\n\tb!"},
			{"a\vb", "\ta\v\tb", "\ta\tb!"},
		} {
			// nil filter & identity filter keep raw bytes verbatim on Tab and Shift+Tab.
			for _, withIdentity := range []bool{false, true} {
				var flt InputFilter
				if withIdentity {
					flt = func(ch TextEditChange) (string, TextSelection, bool) {
						return ch.NewText, ch.NewSelection, true
					}
				}
				st := NewTextFieldState(tc.init)
				st.SetSelection(TextSelection{Anchor: 0, Focus: len(tc.init)})
				if _, _, ok, err := st.applyBlockIndent(st.PeekSelection(), false, true, flt); err != nil || !ok {
					t.Fatalf("indent(%q, id=%v) failed: ok=%v err=%v", tc.init, withIdentity, ok, err)
				}
				if st.PeekText() != tc.wantIndented {
					t.Fatalf("indent(%q, id=%v) got %q, want %q", tc.init, withIdentity, st.PeekText(), tc.wantIndented)
				}
				if _, _, ok, err := st.applyBlockIndent(st.PeekSelection(), true, true, flt); err != nil || !ok || st.PeekText() != tc.init {
					t.Fatalf("outdent(%q, id=%v) got %q (ok=%v err=%v), want %q", tc.init, withIdentity, st.PeekText(), ok, err, tc.init)
				}
			}
			// Rewriting filter (filtered != rawNew) triggers full-string normalization via sanitizeText.
			st := NewTextFieldState(tc.init)
			st.SetSelection(TextSelection{Anchor: 0, Focus: len(tc.init)})
			inject := func(ch TextEditChange) (string, TextSelection, bool) {
				return ch.NewText + "\x07!", ch.NewSelection, true
			}
			if _, _, ok, err := st.applyBlockIndent(st.PeekSelection(), false, true, inject); err != nil || !ok {
				t.Fatalf("inject indent(%q) failed: ok=%v err=%v", tc.init, ok, err)
			}
			if st.PeekText() != tc.wantInject {
				t.Fatalf("inject indent(%q) got %q, want %q", tc.init, st.PeekText(), tc.wantInject)
			}
		}
	})

	// P1-3: Single-line AcceptsTab Shift+Tab consumes without entering block indent or moving focus.
	t.Run("single_line_shift_tab_no_block_indent", func(t *testing.T) {
		st := NewTextFieldState("\tab")
		st.SetSelection(CollapsedSelection(2))
		changes := 0
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					AcceptsTab: true,
					OnChange:   func(*Cx, string) { changes++ },
					InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
						return ch.NewText + "\n", ch.NewSelection, true
					},
				}).ID("sl").Style(NewStyle().Width(160).Height(30).Build()),
				Div().ID("nx").Focusable(true).Style(NewStyle().Width(60).Height(28).Build()),
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		slID, _ := hc.win.pipeline.tree.lookupByID("sl")
		hc.Focus(uint64(slID))
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		hc.Settle()
		if st.PeekText() != "\tab" || st.PeekCanUndo() || changes != 0 || hc.FocusedNode() != uint64(slID) {
			t.Fatalf("single-line Shift+Tab side effect: text=%q undo=%v changes=%d focus=%d", st.PeekText(), st.PeekCanUndo(), changes, hc.FocusedNode())
		}
		// Direct call with multiLine=false also strips filter-injected newline.
		st.SetText("\tab")
		_, _, _, err := st.applyBlockIndent(CollapsedSelection(2), true, false, func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText + "\n", ch.NewSelection, true
		})
		if err != nil || strings.Contains(st.PeekText(), "\n") {
			t.Fatalf("applyBlockIndent multiLine=false kept newline: %q (err=%v)", st.PeekText(), err)
		}
	})

	// R4 P2-2 / R5 P1-1, P1-2: Cmd+Backspace / Cmd+Delete use handleEditableDeleteForOS and editableLineBounds.
	t.Run("cmd_delete_visual_and_single_line_edges", func(t *testing.T) {
		stML := NewTextFieldState("supercalifragilistic expialidocious wrapping text here")
		hcML := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stML,
				LineLimits: MultiLine(2, 5),
			}).ID("cmdml").Style(NewStyle().Width(220).Height(100).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcML.Close()
		mlID, _ := hcML.win.pipeline.tree.lookupByID("cmdml")
		hcML.Focus(uint64(mlID))
		hcML.Settle()
		nML := hcML.win.pipeline.tree.arena.resolve(mlID)
		ecML := nML.editableCold()
		_, line0End := ecML.blocks.LineBounds(0, text.AffinityStrong)
		if ecML.blocks.LineCount() < 2 {
			t.Fatal("expected soft-wrapped multi-line field")
		}
		word := wordModForOS("darwin")
		origML := stML.PeekText()
		line0Prefix := origML[:line0End]
		// Non-darwin platforms reject ModifierCommand delete without mutating text.
		hcML.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		if hcML.win.handleEditableDeleteForOS(hcML.win.pipeline.tree, mlID, ecML, false, ModifierCommand, word, "linux") ||
			hcML.win.handleEditableDeleteForOS(hcML.win.pipeline.tree, mlID, ecML, true, ModifierCommand, word, "windows") ||
			stML.PeekText() != origML {
			hcML.win.input.leaveInputDispatch()
			t.Fatalf("non-darwin ModifierCommand delete must return false without mutating: %q", stML.PeekText())
		}
		// On line 2, darwin Cmd+Backspace deletes only back to visual line 2 start (exact text).
		mid := line0End + 4
		stML.SetSelection(CollapsedSelection(mid))
		if !hcML.win.handleEditableDeleteForOS(hcML.win.pipeline.tree, mlID, ecML, false, ModifierCommand, word, "darwin") {
			hcML.win.input.leaveInputDispatch()
			t.Fatal("darwin Cmd+Backspace must return true")
		}
		wantAfterBS := line0Prefix + origML[mid:]
		if stML.PeekText() != wantAfterBS {
			hcML.win.input.leaveInputDispatch()
			t.Fatalf("Cmd+Backspace on visual line 2 got %q, want %q", stML.PeekText(), wantAfterBS)
		}
		// On soft-wrapped line 0 at line0End-1, darwin Cmd+Delete deletes through line0End (exact text, no missed grapheme).
		hcML.win.input.leaveInputDispatch()
		stML.SetText(origML)
		stML.SetSelection(CollapsedSelection(line0End - 1))
		hcML.Settle()
		nML = hcML.win.pipeline.tree.arena.resolve(mlID)
		ecML = nML.editableCold()
		hcML.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		if !hcML.win.handleEditableDeleteForOS(hcML.win.pipeline.tree, mlID, ecML, true, ModifierCommand, word, "darwin") {
			hcML.win.input.leaveInputDispatch()
			t.Fatal("darwin Cmd+Delete must return true")
		}
		wantAfterDel := origML[:line0End-1] + origML[line0End:]
		if stML.PeekText() != wantAfterDel {
			hcML.win.input.leaveInputDispatch()
			t.Fatalf("Cmd+Delete at soft-wrap end got %q, want %q", stML.PeekText(), wantAfterDel)
		}
		// Stale multi-line blocks fall back to currentHardLineBounds.
		savedBlocks := ecML.blocks
		ecML.blocks = nil
		if s, e := editableLineBounds(ecML, 3, text.AffinityStrong); s != 0 || e != len(stML.PeekText()) {
			ecML.blocks = savedBlocks
			hcML.win.input.leaveInputDispatch()
			t.Fatalf("stale editableLineBounds got (%d,%d), want (0,%d)", s, e, len(stML.PeekText()))
		}
		ecML.blocks = savedBlocks
		hcML.win.input.leaveInputDispatch()

		// Single-line field containing literal '\n' deletes to full text boundaries (matches editableLineBounds).
		stSL := NewTextFieldState("ab\ncd")
		hcSL := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      stSL,
				LineLimits: SingleLine(),
			}).ID("cmdsl").Style(NewStyle().Width(220).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hcSL.Close()
		slID, _ := hcSL.win.pipeline.tree.lookupByID("cmdsl")
		hcSL.Focus(uint64(slID))
		hcSL.Settle()
		nSL := hcSL.win.pipeline.tree.arena.resolve(slID)
		ecSL := nSL.editableCold()
		stSL.SetSelection(CollapsedSelection(3))
		hcSL.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hcSL.win.handleEditableDeleteForOS(hcSL.win.pipeline.tree, slID, ecSL, false, ModifierCommand, word, "darwin")
		if stSL.PeekText() != "cd" {
			hcSL.win.input.leaveInputDispatch()
			t.Fatalf("single-line Cmd+Backspace across '\\n' got %q, want \"cd\"", stSL.PeekText())
		}
		stSL.SetText("ab\ncd")
		stSL.SetSelection(CollapsedSelection(1))
		hcSL.win.handleEditableDeleteForOS(hcSL.win.pipeline.tree, slID, ecSL, true, ModifierCommand, word, "darwin")
		hcSL.win.input.leaveInputDispatch()
		if stSL.PeekText() != "a" {
			t.Fatalf("single-line Cmd+Delete across '\\n' got %q, want \"a\"", stSL.PeekText())
		}
	})

	// P2-3: Reactive Text/Selection/CanUndo/CanRedo subscriptions in Func + TextEditBuffer accessors + unmount cleanup.
	t.Run("reactive_sources_and_buffer_accessors", func(t *testing.T) {
		st := NewTextFieldState("init")
		show := NewState(true)
		var obsText string
		var obsSel TextSelection
		var obsUndo, obsRedo bool
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div()
			}
			obsText = st.Text(cx)
			obsSel = st.Selection(cx)
			obsUndo = st.CanUndo(cx)
			obsRedo = st.CanRedo(cx)
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("rx").Style(NewStyle().Width(160).Height(30).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		var bufText string
		var bufSel TextSelection
		st.Edit(func(b *TextEditBuffer) {
			bufText = b.Text()
			bufSel = b.Selection()
			b.Replace(TextRange{Start: 0, End: len(bufText)}, "next")
		})
		hc.Settle()
		if bufText != "init" || bufSel != CollapsedSelection(len("init")) {
			t.Fatalf("TextEditBuffer accessors got text=%q sel=%+v", bufText, bufSel)
		}
		if obsText != "next" || obsSel != CollapsedSelection(4) || !obsUndo || obsRedo {
			t.Fatalf("after Edit: text=%q sel=%+v undo=%v redo=%v", obsText, obsSel, obsUndo, obsRedo)
		}
		st.Undo()
		hc.Settle()
		if obsText != "init" || obsUndo || !obsRedo {
			t.Fatalf("after Undo: text=%q undo=%v redo=%v", obsText, obsUndo, obsRedo)
		}
		st.Redo()
		hc.Settle()
		if obsText != "next" || !obsUndo || obsRedo {
			t.Fatalf("after Redo: text=%q undo=%v redo=%v", obsText, obsUndo, obsRedo)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
		// Unmounting removes all reactive and host subscriptions cleanly.
		show.Set(false)
		hc.Settle()
		if st.textDep.src.subs.len() != 0 || st.selDep.src.subs.len() != 0 || st.historyDep.src.subs.len() != 0 {
			t.Fatalf("leaked subscribers after unmount: text=%d sel=%d hist=%d",
				st.textDep.src.subs.len(), st.selDep.src.subs.len(), st.historyDep.src.subs.len())
		}
		st.SetText("after-unmount")
		hc.Settle()
	})
}

func TestEditableTextR5Regressions(t *testing.T) {
	// P1-3: InputFilter rewriting bare '\n' to "\r\n" extends boundary and normalizes to single '\n' (never "\n\n").
	t.Run("filter_crlf_boundary_extension", func(t *testing.T) {
		st1 := NewTextFieldState("a\nb")
		_, _, ok, err := st1.applyFilteredEdit(
			TextRange{}, "",
			func(TextEditChange) (string, TextSelection, bool) {
				return "a\r\nb", CollapsedSelection(4), true
			},
			true, true, editMergeNone,
		)
		if err != nil || !ok || st1.PeekText() != "a\nb" {
			t.Fatalf("applyFilteredEdit LF->CRLF got (%q, ok=%v, err=%v), want \"a\\nb\"", st1.PeekText(), ok, err)
		}

		st2 := NewTextFieldState("a\nb")
		st2.SetSelection(TextSelection{Anchor: 0, Focus: 3})
		_, _, ok, err = st2.applyBlockIndent(
			st2.PeekSelection(), false, true,
			func(ch TextEditChange) (string, TextSelection, bool) {
				return strings.ReplaceAll(ch.NewText, "\n", "\r\n"), ch.NewSelection, true
			},
		)
		if err != nil || !ok || st2.PeekText() != "\ta\n\tb" {
			t.Fatalf("applyBlockIndent LF->CRLF got (%q, ok=%v, err=%v), want \"\\ta\\n\\tb\"", st2.PeekText(), ok, err)
		}
	})

	// P1-4: Window deactivate/activate with an unfocused EditableText keeps VerifyIncremental green.
	t.Run("window_active_unfocused_oracle", func(t *testing.T) {
		stFocused := NewTextFieldState("focused-long-text-for-overflow-check")
		stIdle := NewTextFieldState("idle-unfocused-text")
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{State: stFocused, LineLimits: SingleLine()}).ID("f").Style(NewStyle().Width(90).Height(28).Build()),
				EditableText(EditableTextSpec{State: stIdle, LineLimits: SingleLine()}).ID("u").Style(NewStyle().Width(90).Height(28).Build()),
			)
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		fID, _ := hc.win.pipeline.tree.lookupByID("f")
		hc.Focus(uint64(fID))
		hc.Settle()
		for _, active := range []bool{false, true, false, true} {
			hc.SetWindowActive(active)
			hc.Settle()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("active=%v VerifyIncremental failed: %v", active, err)
			}
		}
	})

	// P1-5: Unmounting a focused edited EditableText must NOT fire OnEditEnd on rootNode (ADR-049 §4.8),
	// while still breaking undo coalescing and clearing activeEdit.
	t.Run("unmount_focused_no_edit_end", func(t *testing.T) {
		st := NewTextFieldState("abc")
		show := NewState(true)
		editEnds := 0
		hc := newEditableTestHC(Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div()
			}
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnEditEnd:  func(*Cx, EditEndEvent) { editEnds++ },
			}).ID("ed").Style(NewStyle().Width(140).Height(28).Build())
		}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(id))
		hc.Settle()
		hc.SendText("d")
		hc.Settle()
		if st.lastMerge != editMergeInsert {
			t.Fatalf("expected active insert coalescing before unmount, got %d", st.lastMerge)
		}
		show.Set(false)
		hc.Settle()
		if editEnds != 0 {
			t.Fatalf("unmount unexpectedly fired OnEditEnd %d time(s)", editEnds)
		}
		if st.lastMerge != editMergeNone || hc.win.focus.activeEdit.nodeID != 0 || hc.win.focus.activeEdit.state != nil {
			t.Fatalf("unmount did not reset session cleanly: lastMerge=%d activeEdit=%+v", st.lastMerge, hc.win.focus.activeEdit)
		}
		// Remount stays clean with no stray callback.
		show.Set(true)
		hc.Settle()
		if editEnds != 0 {
			t.Fatalf("remount fired stray OnEditEnd %d time(s)", editEnds)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	// P2-1 & P2-2: single-line Mod+Enter falls through to L4; rejected/errored Mod+X never mutates clipboard.
	t.Run("single_line_mod_enter_and_cut_clipboard_guard", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		actSubmit := NewAction("act.modenter", Interact)
		app.RegisterActions(actSubmit)
		modEnterHits := 0
		app.On(actSubmit.Handle(func(*Cx) error { modEnterHits++; return nil }))
		mod := modKeyForOS(runtime.GOOS)
		modKeyName := "ctrl-enter"
		if mod == ModifierCommand {
			modKeyName = "cmd-enter"
		}
		if err := app.BindKeys(Key(modKeyName, actSubmit)); err != nil {
			t.Fatal(err)
		}
		st := NewTextFieldState("keep")
		filterMode := "reject"
		hc := newEditableTestHC(Func(func(*Cx) Element {
			return EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					switch filterMode {
					case "reject":
						return "", ch.OldSelection, false
					case "bad_utf8":
						return string([]byte{0xff}), ch.NewSelection, true
					default:
						return ch.NewText, ch.NewSelection, true
					}
				},
			}).ID("slc").Style(NewStyle().Width(160).Height(30).Build())
		}), app, 300, 200, 1, LayoutDirectionLeftToRight, true)
		defer hc.Close()
		id, _ := hc.win.pipeline.tree.lookupByID("slc")
		hc.Focus(uint64(id))
		hc.Settle()

		// P2-1: Single-line Mod+Enter bubbles to L4 binding.
		hc.win.sendKey(KeyEvent{Key: KeyEnter, Modifiers: mod})
		hc.Settle()
		if modEnterHits != 1 {
			t.Fatalf("single-line Mod+Enter did not reach L4: hits=%d", modEnterHits)
		}

		// P2-2: Rejected and invalid-UTF-8 Mod+X preserve clipboard and text; accepted Mod+X writes clipboard.
		readClipText := func() string {
			var txt string
			app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, _ error) { txt = pkg.Text })
			hc.Settle()
			return txt
		}
		if err := app.WriteClipboard(TextPackage("ORIG")); err != nil {
			t.Fatal(err)
		}
		st.SetSelection(TextSelection{Anchor: 0, Focus: 4})
		hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
		hc.Settle()
		if got := readClipText(); got != "ORIG" || st.PeekText() != "keep" {
			t.Fatalf("rejected Mod+X polluted clipboard/text: clip=%q text=%q", got, st.PeekText())
		}
		filterMode = "bad_utf8"
		errBefore := len(hc.Errors())
		hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
		hc.Settle()
		if got := readClipText(); len(hc.Errors()) <= errBefore || got != "ORIG" || st.PeekText() != "keep" {
			t.Fatalf("errored Mod+X polluted clipboard/text: clip=%q text=%q errs=%v", got, st.PeekText(), hc.Errors()[errBefore:])
		}
		filterMode = "accept"
		hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
		hc.Settle()
		if got := readClipText(); got != "keep" || st.PeekText() != "" {
			t.Fatalf("accepted Mod+X failed: clip=%q text=%q", got, st.PeekText())
		}
	})
}

func TestEditableTextR6PlanA1(t *testing.T) {
	idFilter := func(ch TextEditChange) (string, TextSelection, bool) {
		return ch.NewText, ch.NewSelection, true
	}

	// E2: inserting "\r" or "x\r" before '\n' in multi-line state produces identical result for nil & identity filter.
	t.Run("E2_insert_cr_before_lf", func(t *testing.T) {
		for _, tc := range []struct {
			ins  string
			want string
		}{
			{"\r", "a\n\nb"},
			{"x\r", "ax\n\nb"},
		} {
			for _, flt := range []InputFilter{nil, idFilter} {
				st := NewTextFieldState("a\nb")
				if _, _, ok, err := st.applyFilteredEdit(TextRange{Start: 1, End: 1}, tc.ins, flt, true, true, editMergeNone); err != nil || !ok || st.PeekText() != tc.want {
					t.Fatalf("ins=%q hasFilter=%v got (%q, ok=%v, err=%v), want %q", tc.ins, flt != nil, st.PeekText(), ok, err, tc.want)
				}
			}
		}
	})

	// E4: LF -> CRLF rewriting filters normalize to a single '\n' across both applyFilteredEdit and applyBlockIndent.
	t.Run("E4_filter_lf_to_crlf", func(t *testing.T) {
		st1 := NewTextFieldState("a\nb")
		if _, _, ok, err := st1.applyFilteredEdit(TextRange{}, "", func(TextEditChange) (string, TextSelection, bool) {
			return "a\r\nb", CollapsedSelection(4), true
		}, true, true, editMergeNone); err != nil || !ok || st1.PeekText() != "a\nb" {
			t.Fatalf("applyFilteredEdit got (%q, ok=%v, err=%v), want \"a\\nb\"", st1.PeekText(), ok, err)
		}
		st2 := NewTextFieldState("a\nb")
		st2.SetSelection(TextSelection{Anchor: 0, Focus: 3})
		if _, _, ok, err := st2.applyBlockIndent(st2.PeekSelection(), false, true, func(ch TextEditChange) (string, TextSelection, bool) {
			return strings.ReplaceAll(ch.NewText, "\n", "\r\n"), ch.NewSelection, true
		}); err != nil || !ok || st2.PeekText() != "\ta\n\tb" {
			t.Fatalf("applyBlockIndent got (%q, ok=%v, err=%v), want \"\\ta\\n\\tb\"", st2.PeekText(), ok, err)
		}
	})

	// E6: select-all replacement with matching suffix/content sanitizes identically under nil & identity filter.
	t.Run("E6_select_all_sanitize", func(t *testing.T) {
		cases := []struct {
			init, ins, want string
			multi, allowTab bool
		}{
			{"x\n", "y\n", "y", false, false},
			{"a\nb", "a\nb", "ab", false, false},
			{"x\n", "y\r\n", "y\n", true, true},
			{"a\r\nb", "a\r\nb", "a\nb", true, true},
		}
		for _, tc := range cases {
			for _, flt := range []InputFilter{nil, idFilter} {
				st := NewTextFieldState(tc.init)
				if _, _, ok, err := st.applyFilteredEdit(TextRange{Start: 0, End: len(tc.init)}, tc.ins, flt, tc.multi, tc.allowTab, editMergeNone); err != nil || !ok || st.PeekText() != tc.want {
					t.Fatalf("case=%+v hasFilter=%v got (%q, ok=%v, err=%v), want %q", tc, flt != nil, st.PeekText(), ok, err, tc.want)
				}
			}
		}
	})

	// E7: sanitize-before-filter delivers clean Inserted and NewText to digitsOnly filter.
	t.Run("E7_digits_only_clean_paste", func(t *testing.T) {
		st := NewTextFieldState("12")
		var gotIns, gotNew string
		digitsOnly := func(ch TextEditChange) (string, TextSelection, bool) {
			gotIns = ch.Inserted
			gotNew = ch.NewText
			for _, r := range ch.Inserted {
				if r < '0' || r > '9' {
					return "", ch.OldSelection, false
				}
			}
			return ch.NewText, ch.NewSelection, true
		}
		if _, _, ok, err := st.applyFilteredEdit(TextRange{Start: 2, End: 2}, "34\r\n56", digitsOnly, false, false, editMergeNone); err != nil || !ok {
			t.Fatalf("digitsOnly rejected clean paste: ok=%v err=%v", ok, err)
		}
		if gotIns != "3456" || gotNew != "123456" || st.PeekText() != "123456" {
			t.Fatalf("got ins=%q new=%q final=%q, want 3456/123456/123456", gotIns, gotNew, st.PeekText())
		}
	})

	// E8 / E9d: whole-string rewrite filters normalize historical line breaks and remap selection accurately.
	t.Run("E8_E9d_rewrite_and_selection_remap", func(t *testing.T) {
		stSL := NewTextFieldState("hello\nworld")
		if _, _, ok, err := stSL.applyFilteredEdit(TextRange{Start: 11, End: 11}, "a", func(ch TextEditChange) (string, TextSelection, bool) {
			return strings.ToUpper(ch.NewText), CollapsedSelection(len(ch.NewText)), true
		}, false, false, editMergeNone); err != nil || !ok || stSL.PeekText() != "HELLOWORLDA" {
			t.Fatalf("E8 got (%q, ok=%v, err=%v), want \"HELLOWORLDA\"", stSL.PeekText(), ok, err)
		}
		stML := NewTextFieldState("a\r\nb")
		if _, _, ok, err := stML.applyFilteredEdit(TextRange{Start: 0, End: 0}, "", func(ch TextEditChange) (string, TextSelection, bool) {
			return "(" + ch.NewText + ")", TextSelection{Anchor: 2, Focus: len("(" + ch.NewText + ")")}, true
		}, true, true, editMergeNone); err != nil || !ok || stML.PeekText() != "(a\nb)" || stML.PeekSelection() != (TextSelection{Anchor: 2, Focus: 5}) {
			t.Fatalf("E9d got text=%q sel=%+v (ok=%v, err=%v), want (\"(a\\nb)\", {2,5})", stML.PeekText(), stML.PeekSelection(), ok, err)
		}
	})

	// E12: Undo/Redo restores exact pre-edit text & selection without re-running InputFilter.
	t.Run("E12_undo_redo_no_refilter", func(t *testing.T) {
		st := NewTextFieldState("a\r\nb")
		st.SetSelection(TextSelection{Anchor: 1, Focus: 4})
		calls := 0
		flt := func(ch TextEditChange) (string, TextSelection, bool) {
			calls++
			return strings.ToUpper(ch.NewText), TextSelection{Anchor: 1, Focus: len(ch.NewText)}, true
		}
		if _, _, ok, err := st.applyFilteredEdit(TextRange{Start: 4, End: 4}, "c\r", flt, true, true, editMergeNone); err != nil || !ok {
			t.Fatalf("edit failed: ok=%v err=%v", ok, err)
		}
		if calls != 1 || st.PeekText() != "A\nBC\n" {
			t.Fatalf("after edit: calls=%d text=%q", calls, st.PeekText())
		}
		if !st.Undo() || calls != 1 || st.PeekText() != "a\r\nb" || st.PeekSelection() != (TextSelection{Anchor: 1, Focus: 4}) {
			t.Fatalf("Undo mismatch: calls=%d text=%q sel=%+v", calls, st.PeekText(), st.PeekSelection())
		}
		if !st.Redo() || calls != 1 || st.PeekText() != "A\nBC\n" {
			t.Fatalf("Redo mismatch: calls=%d text=%q", calls, st.PeekText())
		}
	})

	// P2: editMergeBackspace must NOT coalesce when top.newBytes is non-empty (symmetric with editMergeDelete).
	t.Run("backspace_coalesce_skips_rewritten_top", func(t *testing.T) {
		st := NewTextFieldState("abc")
		_, _, _, err := st.applyFilteredEdit(TextRange{Start: 2, End: 3}, "", func(TextEditChange) (string, TextSelection, bool) {
			return "abX", CollapsedSelection(2), true
		}, false, false, editMergeBackspace)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = st.applyFilteredEdit(TextRange{Start: 1, End: 2}, "", nil, false, false, editMergeBackspace)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.undo) != 2 || st.PeekText() != "aX" {
			t.Fatalf("backspace coalesced across rewritten top: undo=%d text=%q", len(st.undo), st.PeekText())
		}
	})
}

func findAXNodeByID(n *corebridge.AccessibilityNode, id string) *corebridge.AccessibilityNode {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, ch := range n.Children {
		if found := findAXNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}

func TestEditableTextExportSemanticRole(t *testing.T) {
	stBare := NewTextFieldState("plain")
	stSearch := NewTextFieldState("query")
	hc := newEditableTestHC(Func(func(*Cx) Element {
		return Column(
			EditableText(EditableTextSpec{
				State:      stBare,
				LineLimits: SingleLine(),
			}).ID("bare").Style(NewStyle().Width(140).Height(28).Build()),
			WithSemantics(
				NewSemantics().Role(RoleSearchBox).Build(),
				EditableText(EditableTextSpec{
					State:      stSearch,
					LineLimits: SingleLine(),
				}).ID("search").Style(NewStyle().Width(140).Height(28).Build()),
			),
		)
	}), nil, 300, 200, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()

	semTree, ok := hc.SemanticTree().(*SemanticTree)
	if !ok || semTree == nil {
		t.Fatalf("expected non-nil *SemanticTree, got %T", hc.SemanticTree())
	}
	axRoot := hc.AccessibilityTree()
	if axRoot == nil {
		t.Fatal("expected non-nil AccessibilityTree")
	}

	for _, tc := range []struct {
		id   string
		want SemanticRole
	}{
		{"bare", RoleTextField},
		{"search", RoleSearchBox},
	} {
		semNode, found := semTree.Find(tc.id)
		if !found || semNode.Role() != tc.want {
			t.Fatalf("SemanticTree[%q] found=%v role=%q, want %q", tc.id, found, semNode.Role(), tc.want)
		}
		axNode := findAXNodeByID(axRoot, tc.id)
		if axNode == nil || axNode.Role != string(tc.want) {
			t.Fatalf("AccessibilityTree[%q] node=%+v, want role %q", tc.id, axNode, tc.want)
		}
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}

func TestEditableTextEditEndDisabledMetadata(t *testing.T) {
	t.Run("normal_blur_tab_and_programmatic_focus", func(t *testing.T) {
		st1 := NewTextFieldState("init")
		st2 := NewTextFieldState("other")
		var editEnds []EditEndEvent
		hc := newTestCore(t, Func(func(*Cx) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:      st1,
					LineLimits: SingleLine(),
					OnEditEnd: func(_ *Cx, ev EditEndEvent) {
						editEnds = append(editEnds, ev)
					},
				}).ID("f1").Style(NewStyle().Width(160).Height(28).Build()),
				EditableText(EditableTextSpec{
					State:      st2,
					LineLimits: SingleLine(),
				}).ID("f2").Style(NewStyle().Width(160).Height(28).Build()),
			)
		}))

		f1ID, err := hc.win.pipeline.tree.lookupByID("f1")
		if err != nil {
			t.Fatal(err)
		}
		f2ID, err := hc.win.pipeline.tree.lookupByID("f2")
		if err != nil {
			t.Fatal(err)
		}

		// Programmatic focus switch without editing reports Changed=false, Disabled=false.
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.Focus(uint64(f2ID))
		hc.Settle()
		if hc.FocusedNode() != uint64(f2ID) {
			t.Fatalf("focused node = %d, want f2=%d", hc.FocusedNode(), f2ID)
		}
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: false, Disabled: false}) {
			t.Fatalf("programmatic focus switch EditEnd = %+v, want [{Changed:false Disabled:false}]", editEnds)
		}

		// Tab switch after user edit reports Changed=true, Disabled=false.
		editEnds = nil
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.SendText("a")
		hc.Settle()
		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Settle()
		if hc.FocusedNode() != uint64(f2ID) {
			t.Fatalf("after Tab focused node = %d, want f2=%d", hc.FocusedNode(), f2ID)
		}
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: false}) {
			t.Fatalf("Tab blur EditEnd = %+v, want [{Changed:true Disabled:false}]", editEnds)
		}

		// Direct blur (clearing focus) after user edit reports Changed=true, Disabled=false.
		editEnds = nil
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.SendText("b")
		hc.Settle()
		hc.Blur()
		hc.Settle()
		if hc.FocusedNode() != 0 {
			t.Fatalf("after Blur focused node = %d, want 0", hc.FocusedNode())
		}
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: false}) {
			t.Fatalf("direct blur EditEnd = %+v, want [{Changed:true Disabled:false}]", editEnds)
		}
	})

	t.Run("self_and_ancestor_disabled_blur", func(t *testing.T) {
		cases := []struct {
			name     string
			ancestor bool
		}{
			{name: "self_disabled", ancestor: false},
			{name: "ancestor_div_disabled", ancestor: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewTextFieldState("base")
				disabled := NewState(false)
				var editEnds []EditEndEvent

				hc := newTestCore(t, Func(func(cx *Cx) Element {
					isDisabled := disabled.Get(cx)
					field := EditableText(EditableTextSpec{
						State:      st,
						LineLimits: SingleLine(),
						OnEditEnd: func(_ *Cx, ev EditEndEvent) {
							editEnds = append(editEnds, ev)
						},
					}).ID("ed").Style(NewStyle().Width(160).Height(28).Build())
					if tc.ancestor {
						return Div(Div(field)).Disabled(isDisabled)
					}
					return field.Disabled(isDisabled)
				}))

				edID, err := hc.win.pipeline.tree.lookupByID("ed")
				if err != nil {
					t.Fatal(err)
				}

				// Edited session ended by physical disable reports Changed=true, Disabled=true.
				hc.Focus(uint64(edID))
				hc.Settle()
				hc.SendText("!")
				hc.Settle()
				if st.PeekText() != "base!" {
					t.Fatalf("text = %q, want %q", st.PeekText(), "base!")
				}
				disabled.Set(true)
				hc.Settle()
				if hc.FocusedNode() != 0 {
					t.Fatalf("focused node after disable = %d, want 0", hc.FocusedNode())
				}
				if node := hc.win.pipeline.tree.arena.resolve(edID); node == nil || node.flags&flagDisabled == 0 {
					t.Fatalf("expected flagDisabled on node %d", edID)
				}
				if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: true}) {
					t.Fatalf("edited disable EditEnd = %+v, want [{Changed:true Disabled:true}]", editEnds)
				}

				// Unedited session ended by physical disable reports Changed=false, Disabled=true.
				editEnds = nil
				disabled.Set(false)
				hc.Settle()
				hc.Focus(uint64(edID))
				hc.Settle()
				disabled.Set(true)
				hc.Settle()
				if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: false, Disabled: true}) {
					t.Fatalf("unedited disable EditEnd = %+v, want [{Changed:false Disabled:true}]", editEnds)
				}
			})
		}
	})

	t.Run("ime_composition_ancestor_disabled", func(t *testing.T) {
		for _, commitOnBlur := range []bool{true, false} {
			name := "commit_on_blur_false"
			if commitOnBlur {
				name = "commit_on_blur_true"
			}
			t.Run(name, func(t *testing.T) {
				st := NewTextFieldState("base")
				ancDisabled := NewState(false)
				var editEnds []EditEndEvent

				hc := newTestCore(t, Func(func(cx *Cx) Element {
					return Div(
						EditableText(EditableTextSpec{
							State:      st,
							LineLimits: SingleLine(),
							OnEditEnd: func(_ *Cx, ev EditEndEvent) {
								editEnds = append(editEnds, ev)
							},
						}).ID("ed").Style(NewStyle().Width(180).Height(28).Build()),
					).Disabled(ancDisabled.Get(cx))
				}))
				hc.win.setCommitCompositionOnBlur(commitOnBlur)
				if hc.win.commitsCompositionOnBlur() != commitOnBlur {
					t.Fatalf("commitsCompositionOnBlur = %v, want %v", hc.win.commitsCompositionOnBlur(), commitOnBlur)
				}

				edID, err := hc.win.pipeline.tree.lookupByID("ed")
				if err != nil {
					t.Fatal(err)
				}

				// Prior edit + active IME preedit: ancestor disable discards preedit (zero commit)
				// and emits EditEndEvent{Changed: true, Disabled: true}.
				hc.Focus(uint64(edID))
				hc.Settle()
				hc.SendText("1")
				hc.Settle()
				hc.SendPreedit("preedit", 7)
				hc.Settle()
				if !hc.win.ime.comp.active || hc.win.ime.comp.text != "preedit" {
					t.Fatalf("expected active preedit before disable, got active=%v text=%q", hc.win.ime.comp.active, hc.win.ime.comp.text)
				}
				ancDisabled.Set(true)
				hc.Settle()
				if hc.win.ime.comp.active {
					t.Fatal("composition must be discarded when ancestor becomes disabled")
				}
				if st.PeekText() != "base1" {
					t.Fatalf("preedit must not commit on ancestor disable: text=%q, want %q", st.PeekText(), "base1")
				}
				if hc.FocusedNode() != 0 {
					t.Fatalf("focused node = %d, want 0", hc.FocusedNode())
				}
				if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: true}) {
					t.Fatalf("IME disable EditEnd = %+v, want [{Changed:true Disabled:true}]", editEnds)
				}

				// Preedit-only session (no prior commit): ancestor disable discards preedit
				// and emits EditEndEvent{Changed: false, Disabled: true}.
				editEnds = nil
				ancDisabled.Set(false)
				hc.Settle()
				hc.Focus(uint64(edID))
				hc.Settle()
				hc.SendPreedit("draft", 5)
				hc.Settle()
				if !hc.win.ime.comp.active {
					t.Fatal("expected active preedit for preedit-only session")
				}
				ancDisabled.Set(true)
				hc.Settle()
				if hc.win.ime.comp.active || st.PeekText() != "base1" {
					t.Fatalf("preedit-only disable leaked composition: active=%v text=%q", hc.win.ime.comp.active, st.PeekText())
				}
				if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: false, Disabled: true}) {
					t.Fatalf("preedit-only disable EditEnd = %+v, want [{Changed:false Disabled:true}]", editEnds)
				}
			})
		}
	})

	t.Run("same_frame_blur_and_unmount_skips_edit_end", func(t *testing.T) {
		st := NewTextFieldState("abc")
		stOther := NewTextFieldState("other")
		mounted := NewState(true)
		disabled := NewState(false)
		var editEnds []EditEndEvent

		hc := newTestCore(t, Func(func(cx *Cx) Element {
			var children []Element
			if mounted.Get(cx) {
				children = append(children, EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					OnEditEnd: func(_ *Cx, ev EditEndEvent) {
						editEnds = append(editEnds, ev)
					},
				}).Key("ed").ID("ed").Disabled(disabled.Get(cx)).Style(NewStyle().Width(140).Height(28).Build()))
			}
			children = append(children, EditableText(EditableTextSpec{
				State:      stOther,
				LineLimits: SingleLine(),
			}).Key("other").ID("other").Style(NewStyle().Width(140).Height(28).Build()))
			return Column(children...)
		}))

		edID, err := hc.win.pipeline.tree.lookupByID("ed")
		if err != nil {
			t.Fatal(err)
		}
		otherID, err := hc.win.pipeline.tree.lookupByID("other")
		if err != nil {
			t.Fatal(err)
		}

		// Same-frame focus move + disable + unmount marks node dead and emits zero OnEditEnd.
		hc.Focus(uint64(edID))
		hc.Settle()
		hc.SendText("d")
		hc.Settle()
		hc.Focus(uint64(otherID))
		disabled.Set(true)
		mounted.Set(false)
		hc.Settle()
		if n := hc.win.pipeline.tree.arena.resolve(edID); n != nil && n.flags&flagDead == 0 {
			t.Fatalf("expected unmounted node %d to be dead", edID)
		}
		if hc.FocusedNode() != uint64(otherID) {
			t.Fatalf("focused node after same-frame blur+unmount = %d, want other=%d", hc.FocusedNode(), otherID)
		}
		if len(editEnds) != 0 {
			t.Fatalf("same-frame blur+unmount emitted OnEditEnd %+v, want none", editEnds)
		}

		// Deferred post-event batch overflow followed by unmount before callback drains emits zero OnEditEnd.
		disabled.Set(false)
		mounted.Set(true)
		hc.Settle()
		edID, err = hc.win.pipeline.tree.lookupByID("ed")
		if err != nil {
			t.Fatal(err)
		}
		hc.Focus(uint64(edID))
		hc.Settle()
		hc.SendText("e")
		hc.Settle()
		for range maxPostCommitEventsPerBatch {
			hc.win.pipeline.enqueuePostEvent(func() {})
		}
		hc.Focus(uint64(otherID))
		hc.Frame()
		if len(editEnds) != 0 {
			t.Fatalf("overflowed OnEditEnd ran early in batch 1: %+v", editEnds)
		}
		mounted.Set(false)
		hc.Settle()
		if len(editEnds) != 0 {
			t.Fatalf("unmount before deferred OnEditEnd drained emitted %+v, want none", editEnds)
		}
	})

	t.Run("deferred_post_event_disable_and_ime_blur_commit", func(t *testing.T) {
		st1 := NewTextFieldState("hi")
		st2 := NewTextFieldState("other")
		ancDisabled := NewState(false)
		var editEnds []EditEndEvent

		hc := newTestCore(t, Func(func(cx *Cx) Element {
			return Column(
				Div(
					EditableText(EditableTextSpec{
						State:      st1,
						LineLimits: SingleLine(),
						OnEditEnd: func(_ *Cx, ev EditEndEvent) {
							editEnds = append(editEnds, ev)
						},
					}).ID("f1").Style(NewStyle().Width(160).Height(28).Build()),
				).Disabled(ancDisabled.Get(cx)),
				EditableText(EditableTextSpec{
					State:      st2,
					LineLimits: SingleLine(),
				}).ID("f2").Style(NewStyle().Width(160).Height(28).Build()),
			)
		}))
		hc.win.setCommitCompositionOnBlur(true)

		f1ID, err := hc.win.pipeline.tree.lookupByID("f1")
		if err != nil {
			t.Fatal(err)
		}
		f2ID, err := hc.win.pipeline.tree.lookupByID("f2")
		if err != nil {
			t.Fatal(err)
		}

		// 1. Normal IME blur commit via commitIMECompositionCore reports Changed=true, Disabled=false.
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.SendPreedit("!", 1)
		hc.Settle()
		hc.Focus(uint64(f2ID))
		hc.Settle()
		if st1.PeekText() != "hi!" {
			t.Fatalf("IME blur commit text = %q, want %q", st1.PeekText(), "hi!")
		}
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: false}) {
			t.Fatalf("normal IME blur commit EditEnd = %+v, want [{Changed:true Disabled:false}]", editEnds)
		}

		// 2. Queued commitIMECompositionCore callback whose target becomes physically disabled
		// before batch 2 drains must refuse to commit preedit and report Disabled=true.
		editEnds = nil
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.SendText("1")
		hc.Settle()
		hc.SendPreedit("xyz", 3)
		hc.Settle()
		for range maxPostCommitEventsPerBatch {
			hc.win.pipeline.enqueuePostEvent(func() {})
		}
		hc.Focus(uint64(f2ID))
		hc.Frame()
		if len(editEnds) != 0 || st1.PeekText() != "hi!1" {
			t.Fatalf("expected commitIMECompositionDirect deferred to batch 2, got ends=%+v text=%q", editEnds, st1.PeekText())
		}
		ancDisabled.Set(true)
		hc.Settle()
		if st1.PeekText() != "hi!1" {
			t.Fatalf("deferred IME commit leaked preedit after disable: text=%q, want %q", st1.PeekText(), "hi!1")
		}
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: true}) {
			t.Fatalf("deferred disabled commitIMECompositionCore EditEnd = %+v, want [{Changed:true Disabled:true}]", editEnds)
		}

		// 3. Queued migrateActiveEditSession callback whose target becomes physically disabled
		// before batch 2 drains reports Disabled=true via target.flags&flagDisabled.
		editEnds = nil
		ancDisabled.Set(false)
		hc.Settle()
		hc.Focus(uint64(f1ID))
		hc.Settle()
		hc.SendText("2")
		hc.Settle()
		for range maxPostCommitEventsPerBatch {
			hc.win.pipeline.enqueuePostEvent(func() {})
		}
		hc.Focus(uint64(f2ID))
		hc.Frame()
		if len(editEnds) != 0 {
			t.Fatalf("expected migrateActiveEditSession callback deferred to batch 2, got %+v", editEnds)
		}
		ancDisabled.Set(true)
		hc.Settle()
		if len(editEnds) != 1 || editEnds[0] != (EditEndEvent{Changed: true, Disabled: true}) {
			t.Fatalf("deferred disabled migrateActiveEditSession EditEnd = %+v, want [{Changed:true Disabled:true}]", editEnds)
		}
	})
}
