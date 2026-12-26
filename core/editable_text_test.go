package core

import (
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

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

func newEditableTestHC(root Element, app *App, w, h, scale float32, dir LayoutDirection, verify bool) *headlessCore {
	cfg := corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                scale,
		Direction:            uint8(dir),
		VerifyIncremental:    verify,
		VerifyIncrementalSet: true,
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
			cr, _ := editableContentRect(n)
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
	// Verify caret quad was emitted in presented scene.
	sc := hc.win.pipeline.render.presentedScene()
	if !sceneHasThinCaretQuad(sc) {
		t.Fatal("expected caret quad immediately after focusing static EditableText without :focus style")
	}
	// Moving to start scrolls back so caret lands at contentRect.X (scroll == -min(0, InkLeft)).
	hc.win.sendKey(KeyEvent{Key: KeyHome})
	hc.Settle()
	line := &n.cold.editable.para.Lines[0]
	wantHomeScroll := -min(float32(0), line.InkLeft)
	if n.cold.editable.committedScrollX != wantHomeScroll {
		t.Fatalf("expected scrollX=%v after Home, got %v", wantHomeScroll, n.cold.editable.committedScrollX)
	}
	cr, _ := editableContentRect(n)
	if gotOrigin := singleLineOriginX(line, cr, 1, n.cold.editable.textAlign, true, n.cold.editable.frameScrollX); gotOrigin != cr.X {
		t.Fatalf("after Home originX=%v, want contentRect.X=%v", gotOrigin, cr.X)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
	// Window deactivation resets overflow scrollX and breaks undo coalescing.
	hc.win.sendKey(KeyEvent{Key: KeyEnd})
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
	oxNarrow, scrollNarrow := computeSingleLineScrollX(narrowLine, 0, text.AffinityStrong, 0, Rect{Width: 1, Height: 20}, 1, Start, true, true, false, false)
	if scrollNarrow != 2 || oxNarrow != 0 {
		t.Fatalf("narrow scroll got (ox=%v, scroll=%v), want (0, 2)", oxNarrow, scrollNarrow)
	}
	// Overflow RTL unfocused.
	rtlLine := &text.Line{Width: 120, InkRight: 120, RightToLeft: true}
	ox, srtl := computeSingleLineScrollX(rtlLine, 0, text.AffinityStrong, 0, Rect{Width: 50, Height: 20}, 1, Start, false, true, false, false)
	if srtl != 0 || ox != 50-120 {
		t.Fatalf("rtl unfocused overflow got ox=%v s=%v", ox, srtl)
	}
	// Scroll left clamp when caret moves behind committedScrollX (extentMin=-2 => caretPos=2).
	ox, scLeft := computeSingleLineScrollX(narrowLine, 0, text.AffinityStrong, 30, Rect{Width: 20, Height: 20}, 1, Start, true, true, false, false)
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

	// Closing window and re-hosting on a second window in same App breaks undo coalescing.
	hc.Close()
	if st1.textDep.src.subs.len() != 0 || st1.selDep.src.subs.len() != 0 {
		t.Fatalf("Close leaked subscribers: text=%d sel=%d", st1.textDep.src.subs.len(), st1.selDep.src.subs.len())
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
	if st.PeekText() != "" || hc.app.clipboard.read() != "ab" {
		t.Fatalf("cut failed: text=%q clip=%q", st.PeekText(), hc.app.clipboard.read())
	}
	// OnPaste blocks "BLOCK".
	hc.app.clipboard.write("BLOCK")
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
	if st.PeekText() != "" || len(pasted) != 1 {
		t.Fatalf("OnPaste did not block paste: text=%q pasted=%v", st.PeekText(), pasted)
	}
	// Normal paste passes through.
	hc.app.clipboard.write("hello")
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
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
