package core

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func assertLifecyclePhasePanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected lifecyclePhaseError panic, got none")
		}
		if _, ok := r.(lifecyclePhaseError); !ok {
			t.Fatalf("expected lifecyclePhaseError panic, got %T (%v)", r, r)
		}
	}()
	fn()
}

func TestSemanticsBuilderCOWEnumsAndNilSafety(t *testing.T) {
	t.Parallel()

	// Nil builder and unmutated builder produce zero Semantics without panicking.
	var nilB *SemanticsBuilder
	if nilB.Role(RoleButton).Label("x").Description("d").Placeholder("p").
		Value("v").ValueText("vt").Range(0, 1).ClearRange().
		Checked(TriStateTrue).HasPopup(PopupMenu).Orientation(OrientationHorizontal).
		SortDirection(SortAscending).Live(LivePolite).Selected(true).
		Expanded(true).ClearExpanded().ActiveDescendant(nil).LiveAtomic(true).
		Invalid(true).Required(true).ReadOnly(true).Secure(true).Busy(true).Disabled(true).
		Modal(true).Multiselectable(true).Hidden(true).ExcludeDescendants(true).
		PresentationalDescendants(true).
		HeadingLevel(2).Level(1).Index(0).Count(1).RowIndex(0).ColumnIndex(0).
		RowCount(1).ColumnCount(1).OnActivate(nil).OnIncrement(nil).OnDecrement(nil).
		OnSetValue(nil).OnExpand(nil) != nil {
		t.Fatal("nil SemanticsBuilder methods must return nil")
	}
	if !nilB.Build().IsZero() {
		t.Fatal("nil SemanticsBuilder.Build() must be zero")
	}
	if !NewSemantics().Build().IsZero() {
		t.Fatal("unmutated NewSemantics().Build() must be zero")
	}

	// Copy-on-write isolation after Build().
	b := NewSemantics().Role(RoleSlider).Label("Volume").Range(math.Copysign(0, -1), 100)
	s1 := b.Build()
	if s1.IsZero() {
		t.Fatal("built Semantics must not be zero")
	}
	if math.Signbit(s1.spec.minVal) {
		t.Fatal("Range(-0.0, 100) must normalize -0.0 to +0.0")
	}
	s2 := b.Label("Mute").Range(10, 50).Build()
	if s1.spec.label != "Volume" || s1.spec.minVal != 0 || s1.spec.maxVal != 100 {
		t.Fatalf("COW violated: s1 mutated to label=%q range=(%v,%v)", s1.spec.label, s1.spec.minVal, s1.spec.maxVal)
	}
	if s2.spec.label != "Mute" || s2.spec.minVal != 10 || s2.spec.maxVal != 50 {
		t.Fatalf("s2 unexpected: label=%q range=(%v,%v)", s2.spec.label, s2.spec.minVal, s2.spec.maxVal)
	}
	p1 := NewSemantics().PresentationalDescendants(true).Build()
	p2 := mergeSemanticsSpecs(NewSemantics().PresentationalDescendants(false).Build().spec, p1.spec)
	if !p1.spec.presentationalDescendants || p2.presentationalDescendants {
		t.Fatalf("PresentationalDescendants merge mismatch: p1=%v p2=%v", p1.spec.presentationalDescendants, p2.presentationalDescendants)
	}

	// Enum String() tables including out-of-range fallback.
	if TriStateUnset.String() != "" || TriStateFalse.String() != "false" || TriStateTrue.String() != "true" || TriStateMixed.String() != "mixed" || TriState(99).String() != "" {
		t.Fatal("TriState.String mismatch")
	}
	if PopupNone.String() != "" || PopupMenu.String() != "menu" || PopupListbox.String() != "listbox" || PopupDialog.String() != "dialog" || PopupKind(99).String() != "" {
		t.Fatal("PopupKind.String mismatch")
	}
	if SortNone.String() != "" || SortAscending.String() != "ascending" || SortDescending.String() != "descending" || SortDirection(99).String() != "" {
		t.Fatal("SortDirection.String mismatch")
	}
	if LiveUnset.String() != "" || LiveOff.String() != "off" || LivePolite.String() != "polite" || LiveAssertive.String() != "assertive" || LivePoliteness(99).String() != "" {
		t.Fatal("LivePoliteness.String mismatch")
	}
	if OrientationUnset.String() != "" || OrientationHorizontal.String() != "horizontal" || OrientationVertical.String() != "vertical" || SemanticOrientation(99).String() != "" {
		t.Fatal("SemanticOrientation.String mismatch")
	}
}

func TestWithSemanticsMergeInvalidMaskAndSingleSlot(t *testing.T) {
	t.Parallel()

	t.Run("nested_merge_clear_and_detach", func(t *testing.T) {
		t.Parallel()
		wrapOn := NewState(true)
		overrideClear := NewState(false)
		innerCalls, outerCalls := 0, 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				box := Div().ID("target").Style(NewStyle().Width(80).Height(30).Build())
				if !wrapOn.Get(cx) {
					return box
				}
				inner := NewSemantics().
					Role(RoleSlider).
					Label("Inner").
					Description("Desc").
					Range(0, 100).
					Expanded(true).
					Live(LiveAssertive).
					OnActivate(func(*Cx) { innerCalls++ }).
					Build()
				outerB := NewSemantics().Label("Outer")
				if overrideClear.Get(cx) {
					outerB.ClearExpanded().ClearRange().Live(LiveUnset).OnActivate(nil)
				} else {
					outerB.OnActivate(func(*Cx) { outerCalls++ })
				}
				return WithSemantics(outerB.Build(), WithSemantics(inner, box))
			}),
		})
		defer hc.Close()

		sn, ok := hc.win.pipeline.tree.sem.tree.Find("target")
		if !ok {
			t.Fatal("expected target node in SemanticTree")
		}
		if sn.Role() != RoleSlider || sn.Label() != "Outer" || sn.Description() != "Desc" || sn.Live() != LiveAssertive {
			t.Fatalf("merged fields mismatch: role=%q label=%q desc=%q live=%v", sn.Role(), sn.Label(), sn.Description(), sn.Live())
		}
		if minV, maxV, hasR := sn.Range(); !hasR || minV != 0 || maxV != 100 {
			t.Fatalf("Range = (%v, %v, %v), want (0, 100, true)", minV, maxV, hasR)
		}
		if exp, hasExp := sn.Expanded(); !hasExp || !exp {
			t.Fatalf("Expanded = (%v, %v), want (true, true)", exp, hasExp)
		}
		if info, err := hc.Inspect("target"); err != nil || info.Role != string(RoleSlider) {
			t.Fatalf("Inspect(target) role = (%q, %v), want slider", info.Role, err)
		}
		if !hc.win.performSemanticAction("target", "activate", "") || outerCalls != 1 || innerCalls != 0 {
			t.Fatalf("outer OnActivate failed: outer=%d inner=%d", outerCalls, innerCalls)
		}

		// Outer clears Expanded, Range, Live, and OnActivate.
		overrideClear.Set(true)
		hc.Settle()
		sn, _ = hc.win.pipeline.tree.sem.tree.Find("target")
		if _, _, hasR := sn.Range(); hasR {
			t.Fatal("outer ClearRange must clear inner Range")
		}
		if _, hasExp := sn.Expanded(); hasExp {
			t.Fatal("outer ClearExpanded must clear inner Expanded")
		}
		if sn.Live() != LiveUnset {
			t.Fatalf("outer Live(LiveUnset) got %v, want LiveUnset", sn.Live())
		}
		if sn.HasAction("activate") || hc.win.performSemanticAction("target", "activate", "") {
			t.Fatal("outer OnActivate(nil) must clear inner OnActivate")
		}

		// Removing WithSemantics clears cold.semantics.
		wrapOn.Set(false)
		hc.Settle()
		nid, err := hc.win.pipeline.tree.lookupByID("target")
		if err != nil {
			t.Fatalf("lookupByID: %v", err)
		}
		if n := hc.win.pipeline.tree.arena.resolve(nid); n.cold != nil && n.cold.semantics != nil {
			t.Fatal("removing WithSemantics must clear cold.semantics")
		}
	})

	t.Run("range_enums_heading_invalidMask_and_cleanup", func(t *testing.T) {
		t.Parallel()
		// 1. Invalid inputs emit ErrInvalidInput diagnostics and clear invalid fields.
		badSem := NewSemantics().
			Range(10, 5).
			Checked(TriState(99)).
			HasPopup(PopupKind(99)).
			Orientation(SemanticOrientation(99)).
			SortDirection(SortDirection(99)).
			Live(LivePoliteness(99)).
			HeadingLevel(7).
			Level(-3).
			Index(-1).
			Count(-2).
			RowIndex(-1).
			ColumnIndex(-1).
			RowCount(-1).
			ColumnCount(-1).
			Build()
		badNanSem := NewSemantics().Range(math.NaN(), 1).Build()
		badInfSem := NewSemantics().Range(0, math.Inf(1)).Build()
		conflictHeading := NewSemantics().Role(RoleButton).HeadingLevel(2).Build()
		headingOverridesLevel := NewSemantics().HeadingLevel(3).Level(5).Build()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				WithSemantics(badSem, Div().ID("bad")),
				WithSemantics(badNanSem, Div().ID("nan")),
				WithSemantics(badInfSem, Div().ID("inf")),
				WithSemantics(conflictHeading, Div().ID("conflict")),
				WithSemantics(headingOverridesLevel, Div().ID("h3").Children(Text("Title"))),
			),
		})
		defer hc.Close()

		errs := hc.Errors()
		invalidCount := 0
		for _, err := range errs {
			if errors.Is(err, ErrInvalidInput) {
				invalidCount++
			}
		}
		if invalidCount != 11 {
			t.Fatalf("expected exactly 11 ErrInvalidInput diagnostics, got %d: %v", invalidCount, errs)
		}

		badNode, ok := hc.win.pipeline.tree.sem.tree.Find("bad")
		if !ok {
			t.Fatal("missing bad node")
		}
		if badNode.Checked() != TriStateUnset || badNode.HasPopup() != PopupNone ||
			badNode.Orientation() != OrientationUnset || badNode.SortDirection() != SortNone ||
			badNode.Live() != LiveUnset {
			t.Fatalf("out-of-range enums must clear to zero: checked=%v popup=%v orient=%v sort=%v live=%v",
				badNode.Checked(), badNode.HasPopup(), badNode.Orientation(), badNode.SortDirection(), badNode.Live())
		}
		if _, _, okR := badNode.Range(); okR {
			t.Fatal("Range(10, 5) must be cleared")
		}
		if _, okI := badNode.Index(); okI {
			t.Fatal("negative Index must be cleared")
		}
		if _, okC := badNode.Count(); okC {
			t.Fatal("negative Count must be cleared")
		}
		if _, okRI := badNode.RowIndex(); okRI {
			t.Fatal("negative RowIndex must be cleared")
		}
		if _, okCI := badNode.ColumnIndex(); okCI {
			t.Fatal("negative ColumnIndex must be cleared")
		}
		if _, okRC := badNode.RowCount(); okRC {
			t.Fatal("negative RowCount must be cleared")
		}
		if _, okCC := badNode.ColumnCount(); okCC {
			t.Fatal("negative ColumnCount must be cleared")
		}
		if badNode.Level() != 0 {
			t.Fatalf("bad HeadingLevel/Level got %d, want 0", badNode.Level())
		}

		conflictNode, _ := hc.win.pipeline.tree.sem.tree.Find("conflict")
		if conflictNode.Role() != RoleButton || conflictNode.Level() != 0 {
			t.Fatalf("conflicting HeadingLevel on RoleButton = role=%q level=%d, want button/0", conflictNode.Role(), conflictNode.Level())
		}

		h3, ok := hc.win.pipeline.tree.sem.tree.Find("h3")
		if !ok || h3.Role() != RoleHeading || h3.Level() != 3 || h3.Label() != "Title" {
			t.Fatalf("HeadingLevel(3)+Level(5) = role=%q level=%d label=%q, want heading/3/Title", h3.Role(), h3.Level(), h3.Label())
		}

		// 2. Same builder fixing invalid values clears invalidMask -> zero diagnostics.
		fixedBuilder := NewSemantics().
			Range(10, 5).
			Range(0, 10).
			Checked(TriState(99)).
			Checked(TriStateTrue).
			HasPopup(PopupKind(99)).
			HasPopup(PopupDialog).
			Orientation(SemanticOrientation(99)).
			Orientation(OrientationVertical).
			SortDirection(SortDirection(99)).
			SortDirection(SortDescending).
			Live(LivePoliteness(99)).
			Live(LivePolite).
			HeadingLevel(9).
			HeadingLevel(0).
			Level(-1).
			Level(2).
			Build()
		clearedRangeBuilder := NewSemantics().Range(10, 5).ClearRange().Build()

		// 3. Outer valid override clears inner invalidMask in mergeSemanticsSpecs -> zero diagnostics.
		hcClean := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				WithSemantics(fixedBuilder, Div().ID("fixed")),
				WithSemantics(clearedRangeBuilder, Div().ID("cleared")),
				WithSemantics(fixedBuilder, WithSemantics(badSem, Div().ID("outer-fixed"))),
			),
		})
		defer hcClean.Close()
		if errs := hcClean.Errors(); len(errs) != 0 {
			t.Fatalf("expected 0 errors after valid overwrite / outer override, got %v", errs)
		}
		of, _ := hcClean.win.pipeline.tree.sem.tree.Find("outer-fixed")
		if minV, maxV, okR := of.Range(); !okR || minV != 0 || maxV != 10 {
			t.Fatalf("outer-fixed Range = (%v,%v,%v), want (0,10,true)", minV, maxV, okR)
		}

		// 4. Incremental diagnostic delta reporting (P2-2): adding a new invalid bit only emits the new bit.
		addLevelErr := NewState(false)
		hcDiag := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  200,
			Height: 100,
			Root: Func(func(cx *Cx) Element {
				sb := NewSemantics().Range(10, 5)
				if addLevelErr.Get(cx) {
					sb.Level(-1)
				}
				return WithSemantics(sb.Build(), Div().ID("diag-delta"))
			}),
		})
		defer hcDiag.Close()
		if len(hcDiag.Errors()) != 1 {
			t.Fatalf("initial diagnostic count = %d, want 1 (%v)", len(hcDiag.Errors()), hcDiag.Errors())
		}
		addLevelErr.Set(true)
		hcDiag.Settle()
		if len(hcDiag.Errors()) != 2 {
			t.Fatalf("incremental newBit diagnostic count = %d, want 2 (no duplicate Range error): %v", len(hcDiag.Errors()), hcDiag.Errors())
		}
	})

	t.Run("empty_multielement_overlay_and_closure_freshness", func(t *testing.T) {
		t.Parallel()
		// Empty child returns emptySlotSingleton with zero allocation.
		if WithSemantics(NewSemantics().Role(RoleButton).Build(), nil) != emptySlotSingleton {
			t.Fatal("WithSemantics(nil) must return emptySlotSingleton")
		}
		if WithSemantics(NewSemantics().Role(RoleButton).Build(), When(false, Div())) != emptySlotSingleton {
			t.Fatal("WithSemantics(empty When) must return emptySlotSingleton")
		}

		// Multi-element Fragment panics with errMultiElementInSingleSlot.
		func() {
			defer func() {
				r := recover()
				err, ok := r.(error)
				if !ok || !errors.Is(err, errMultiElementInSingleSlot) {
					t.Fatalf("expected errMultiElementInSingleSlot panic, got %v", r)
				}
			}()
			hcBad := newHeadlessCore(corebridge.HeadlessConfig{
				Root: WithSemantics(NewSemantics().Role(RoleGroup).Build(), Fragment(Div(), Div())),
			})
			hcBad.Close()
		}()

		// Wrapping Overlay directly is ignored on host slot (2a-Q6=A), while semantics inside Content work.
		hcOv := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				WithSemantics(NewSemantics().Role(RoleDialog).Label("IgnoredHost").Build(), Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleDialog).Label("RealDialog").Build(), Div().ID("dlg"))
					},
				})),
			),
		})
		defer hcOv.Close()
		dlg, ok := hcOv.win.pipeline.tree.sem.tree.Find("dlg")
		if !ok || dlg.Label() != "RealDialog" {
			t.Fatalf("overlay content dialog = (%v, %q), want RealDialog", ok, dlg.Label())
		}
		if root := hcOv.win.pipeline.tree.rootNode(); len(root.children) == 1 && root.children[0].cold != nil && root.children[0].cold.semantics != nil {
			t.Fatal("WithSemantics directly around Overlay must be cleared on host slot")
		}

		// Closure reallocation with same nil/non-nil presence keeps latest closure without rev bump,
		// whereas nil <-> non-nil marks dirtySemantics and bumps rev.
		ver := NewState(1)
		hasCb := NewState(true)
		lastVer := 0
		hcCb := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				v := ver.Get(cx)
				sb := NewSemantics().Role(RoleButton).Label("Go")
				if hasCb.Get(cx) {
					sb.OnActivate(func(*Cx) { lastVer = v })
				}
				return WithSemantics(sb.Build(), Div().ID("go-btn"))
			}),
		})
		defer hcCb.Close()
		rev1 := hcCb.win.pipeline.tree.sem.tree.Rev()
		ver.Set(2)
		hcCb.Settle()
		rev2 := hcCb.win.pipeline.tree.sem.tree.Rev()
		if rev2 != rev1 {
			t.Fatalf("closure reallocation unexpectedly bumped Rev: %d -> %d", rev1, rev2)
		}
		if !hcCb.win.performSemanticAction("go-btn", "activate", "") || lastVer != 2 {
			t.Fatalf("stale closure invoked: lastVer=%d, want 2", lastVer)
		}
		hasCb.Set(false)
		hcCb.Settle()
		rev3 := hcCb.win.pipeline.tree.sem.tree.Rev()
		if rev3 <= rev2 {
			t.Fatalf("removing OnActivate must bump Rev: %d -> %d", rev2, rev3)
		}
		if sn, _ := hcCb.win.pipeline.tree.sem.tree.Find("go-btn"); sn.HasAction("activate") {
			t.Fatal("removed OnActivate still present in Actions")
		}
	})
}

func TestAnnouncementsGuardsAndBoundedCap(t *testing.T) {
	t.Parallel()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  300,
		Height: 200,
		Root:   Div().ID("root"),
	})
	defer hc.Close()
	revBefore := hc.win.pipeline.tree.sem.tree.Rev()

	// Nil / empty / invalid / LiveUnset / LiveOff calls are no-ops.
	(*Cx)(nil).Announce("ignored", LivePolite)
	(*Window)(nil).Announce("ignored", LivePolite)
	(*Window)(nil).clearAnnouncements()
	hc.win.Announce("", LivePolite)
	hc.win.Announce("off", LiveOff)
	hc.win.Announce("unset", LiveUnset)
	hc.win.Announce("oob", LivePoliteness(99))
	if len(hc.Announcements()) != 0 {
		t.Fatalf("expected 0 announcements for invalid inputs, got %+v", hc.Announcements())
	}

	// Offline Cx is a silent no-op.
	offlineCx := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
	offlineCx.Announce("offline", LiveAssertive)
	if len(hc.Announcements()) != 0 {
		t.Fatalf("offline Cx.Announce must be no-op, got %+v", hc.Announcements())
	}

	// VerifyReadOnly silences Cx.Announce, Window.Announce, and ClearAnnouncements.
	hc.win.Announce("keep", LivePolite)
	hc.app.withVerifyReadOnly(&verifyReadContext{app: hc.app}, func() {
		(&Cx{app: hc.app, win: hc.win}).Announce("ro", LiveAssertive)
		hc.win.Announce("ro2", LivePolite)
		hc.win.clearAnnouncements()
	})
	if got := hc.Announcements(); len(got) != 1 || got[0].Text != "keep" {
		t.Fatalf("VerifyReadOnly mutated announcements: %+v", got)
	}

	// Protected phase (phaseBuild) panics with lifecyclePhaseError even on a hidden window
	// and when Cx.app is nil (falls back to cx.win.app per P2-3).
	hc.win.hide()
	hc.app.withPhase(phaseBuild, func() {
		assertLifecyclePhasePanic(t, func() {
			(&Cx{app: hc.app, win: hc.win}).Announce("bad", LivePolite)
		})
		assertLifecyclePhasePanic(t, func() {
			(&Cx{win: hc.win}).Announce("bad-nil-app", LivePolite)
		})
		assertLifecyclePhasePanic(t, func() {
			hc.win.Announce("bad", LivePolite)
		})
		assertLifecyclePhasePanic(t, func() {
			hc.win.clearAnnouncements()
		})
	})

	// Idle hidden window ignores Announce, while ClearAnnouncements still clears.
	hc.win.Announce("hidden-ignored", LiveAssertive)
	if got := hc.Announcements(); len(got) != 1 || got[0].Text != "keep" {
		t.Fatalf("hidden idle Announce should be no-op, got %+v", got)
	}
	hc.ClearAnnouncements()
	if got := hc.Announcements(); len(got) != 0 {
		t.Fatalf("ClearAnnouncements on hidden idle window must clear, got %+v", got)
	}

	// Bounded FIFO cap: 256, 257, 300 entries keep trailing 256 in FIFO order, Rev unchanged.
	hc.win.show()
	liveCx := &Cx{app: hc.app, win: hc.win}
	for i := 1; i <= maxAnnouncementsCap; i++ {
		liveCx.Announce("m"+strconv.Itoa(i), LivePolite)
	}
	if got := hc.Announcements(); len(got) != maxAnnouncementsCap || got[0].Text != "m1" || got[maxAnnouncementsCap-1].Text != "m256" {
		t.Fatalf("cap 256 mismatch: len=%d first=%v last=%v", len(got), got[0], got[len(got)-1])
	}
	hc.win.Announce("m257", LiveAssertive)
	if got := hc.Announcements(); len(got) != maxAnnouncementsCap || got[0].Text != "m2" || got[maxAnnouncementsCap-1].Text != "m257" || got[maxAnnouncementsCap-1].Politeness != corebridge.LiveAssertive {
		t.Fatalf("cap 257 overflow mismatch: len=%d first=%v last=%v", len(got), got[0], got[len(got)-1])
	}
	for i := 258; i <= 300; i++ {
		hc.win.Announce("m"+strconv.Itoa(i), LivePolite)
	}
	if got := hc.Announcements(); len(got) != maxAnnouncementsCap || got[0].Text != "m45" || got[maxAnnouncementsCap-1].Text != "m300" {
		t.Fatalf("cap 300 overflow mismatch: len=%d first=%v last=%v", len(got), got[0], got[len(got)-1])
	}
	if hc.win.pipeline.tree.sem.tree.Rev() != revBefore {
		t.Fatalf("Announce must never bump SemanticTree.Rev: %d -> %d", revBefore, hc.win.pipeline.tree.sem.tree.Rev())
	}

	hc.ClearAnnouncements()
	if len(hc.Announcements()) != 0 {
		t.Fatal("ClearAnnouncements did not empty announcements")
	}

	// Closed window is a silent no-op.
	hc.Close()
	hc.win.Announce("closed", LiveAssertive)
	hc.ClearAnnouncements()
	if len(hc.Announcements()) != 0 {
		t.Fatal("closed window must return nil announcements")
	}
}

func TestSemanticsBuilderRelationsAndSlowPaths(t *testing.T) {

	// Nil receiver safety.
	var nilB *SemanticsBuilder
	if nilB.LabelledBy(NewRef()) != nil || nilB.DescribedBy(NewRef()) != nil {
		t.Fatal("nil SemanticsBuilder relation methods must return nil")
	}

	r1, r2, r3, r4 := NewRef(), NewRef(), NewRef(), NewRef()

	// Empty and nil-only calls normalize to empty semRefList.
	empty := NewSemantics().LabelledBy(nil, nil).DescribedBy().Build()
	if !empty.spec.labelledBy.empty() || empty.spec.labelledBy.len() != 0 ||
		!empty.spec.describedBy.empty() || empty.spec.describedBy.len() != 0 {
		t.Fatalf("empty/nil relation lists did not normalize: %+v", empty.spec)
	}

	// Fast path cap=1: inline zero heap allocation, more == nil.
	single := NewSemantics().LabelledBy(r1).DescribedBy(r2).Build()
	if single.spec.labelledBy.one != r1 || single.spec.labelledBy.more != nil || single.spec.labelledBy.len() != 1 {
		t.Fatalf("cap=1 labelledBy violated inline layout: %+v", single.spec.labelledBy)
	}
	if single.spec.describedBy.one != r2 || single.spec.describedBy.more != nil || single.spec.describedBy.len() != 1 {
		t.Fatalf("cap=1 describedBy violated inline layout: %+v", single.spec.describedBy)
	}
	if l := makeSemRefList([]*Ref{r1}); l.more != nil || l.at(0) != r1 {
		t.Fatalf("makeSemRefList cap=1 spilled: %+v", l)
	}
	if a := testing.AllocsPerRun(100, func() { _ = makeSemRefList([]*Ref{r1}) }); a != 0 {
		t.Fatalf("makeSemRefList cap=1 allocated %v, want 0", a)
	}

	// Slow path cap+1=2 and deduplication of nil, r == out.one, and slices.Contains(out.more, r).
	inSlice := []*Ref{nil, r1, r1, r2, r2, r3, r1, r4, nil}
	b := NewSemantics().LabelledBy(inSlice...)
	inSlice[1] = r4 // caller slice mutation must not affect semRefList
	built := b.Build()
	if built.spec.labelledBy.len() != 4 ||
		built.spec.labelledBy.at(0) != r1 ||
		built.spec.labelledBy.at(1) != r2 ||
		built.spec.labelledBy.at(2) != r3 ||
		built.spec.labelledBy.at(3) != r4 {
		t.Fatalf("unexpected dedup/order in semRefList: %+v", built.spec.labelledBy)
	}

	// COW after Build keeps original immutable.
	cleared := b.LabelledBy().DescribedBy(r3).Build()
	if built.spec.labelledBy.len() != 4 || cleared.spec.labelledBy.len() != 0 || cleared.spec.describedBy.at(0) != r3 {
		t.Fatalf("COW violated: built=%+v cleared=%+v", built.spec, cleared.spec)
	}

	// Outer WithSemantics overrides/clears inner relations field-by-field.
	merged := mergeSemanticsSpecs(cleared.spec, built.spec)
	if !merged.labelledBy.empty() || merged.describedBy.at(0) != r3 {
		t.Fatalf("mergeSemanticsSpecs failed to override relations: %+v", merged)
	}

	// Description("") presence bit differs from unset Description in semanticsScalarsEqual.
	unsetDesc := NewSemantics().Role(RoleTextField).Build()
	emptyDesc := NewSemantics().Role(RoleTextField).Description("").Build()
	if semanticsScalarsEqual(unsetDesc.spec, emptyDesc.spec) {
		t.Fatal(`Description("") must differ from unset Description`)
	}
	emptyVal := NewSemantics().Role(RoleTextField).Value("").Build()
	if semanticsScalarsEqual(unsetDesc.spec, emptyVal.spec) {
		t.Fatal(`Value("") must differ from unset Value`)
	}
	if !semanticsScalarsEqual(emptyVal.spec, NewSemantics().Role(RoleTextField).Value("").Build().spec) {
		t.Fatal(`identical Value("") specs must compare equal`)
	}

	// Orthogonal specHasExternalRelationRefs and specHasRelationRefs.
	if specHasExternalRelationRefs(nil) || specHasRelationRefs(nil) {
		t.Fatal("nil spec must return false")
	}
	onlyAD := NewSemantics().ActiveDescendant(r1).Build()
	if specHasExternalRelationRefs(onlyAD.spec) || !specHasRelationRefs(onlyAD.spec) {
		t.Fatal("ActiveDescendant-only spec predicate mismatch")
	}
	onlyLbl := NewSemantics().LabelledBy(r1).Build()
	if !specHasExternalRelationRefs(onlyLbl.spec) || !specHasRelationRefs(onlyLbl.spec) {
		t.Fatal("LabelledBy-only spec predicate mismatch")
	}
	onlyDesc := NewSemantics().DescribedBy(r2).Build()
	if !specHasExternalRelationRefs(onlyDesc.spec) || !specHasRelationRefs(onlyDesc.spec) {
		t.Fatal("DescribedBy-only spec predicate mismatch")
	}

	// semRefList equality & target equality + syncNodeSemantics dirtying on Ref swap/reorder.
	swapState := NewState(0)
	refA, refB := NewRef(), NewRef()
	root := Func(func(cx *Cx) Element {
		var sb *SemanticsBuilder
		switch swapState.Get(cx) {
		case 0:
			sb = NewSemantics().Role(RoleTextField).LabelledBy(refA, refB).DescribedBy(refB)
		case 1:
			// Swap *Ref order -> must mark dirtySemantics.
			sb = NewSemantics().Role(RoleTextField).LabelledBy(refB, refA).DescribedBy(refB)
		case 2:
			// Clear Description via explicit "" vs unset.
			sb = NewSemantics().Role(RoleTextField).LabelledBy(refB, refA).DescribedBy(refB).Description("")
		case 3:
			// Remove semantics entirely -> cleans relationHosts.
			return Column(
				Text("A").Ref(refA),
				Text("B").Ref(refB),
				Div().ID("field"),
			)
		}
		return Column(
			Text("A").Ref(refA),
			Text("B").Ref(refB),
			WithSemantics(sb.Build(), Div().ID("field")),
		)
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	if got := hc.win.pipeline.tree.sem.tree; got == nil {
		t.Fatal("missing semantic tree")
	}
	n0, _ := hc.win.pipeline.tree.sem.tree.Find("field")
	if n0.Label() != "A B" || n0.Description() != "B" {
		t.Fatalf("state 0 label=%q desc=%q, want 'A B'/'B'", n0.Label(), n0.Description())
	}
	swapState.Set(1)
	hc.Frame()
	n1, _ := hc.win.pipeline.tree.sem.tree.Find("field")
	if n1.Label() != "B A" {
		t.Fatalf("state 1 label=%q, want 'B A'", n1.Label())
	}
	swapState.Set(2)
	hc.Frame()
	n2, _ := hc.win.pipeline.tree.sem.tree.Find("field")
	if n2.Description() != "" {
		t.Fatalf(`state 2 Description("") lost precedence: %q`, n2.Description())
	}
	swapState.Set(3)
	hc.Frame()
	if len(hc.win.pipeline.tree.sem.relationHosts) != 0 {
		t.Fatalf("relationHosts not cleaned after removing semantics: %v", hc.win.pipeline.tree.sem.relationHosts)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestSemanticsDisabledCOWOverrideNoInheritAndIncremental(t *testing.T) {
	t.Parallel()

	// COW isolation and outer Disabled(false) override over inner Disabled(true).
	b := NewSemantics().Role(RoleButton).Disabled(true)
	s1 := b.Build()
	s2 := b.Disabled(false).Build()
	if !s1.spec.disabled || s2.spec.disabled {
		t.Fatalf("COW violated on Disabled: s1=%v s2=%v", s1.spec.disabled, s2.spec.disabled)
	}
	merged := mergeSemanticsSpecs(s2.spec, s1.spec)
	if merged.disabled {
		t.Fatal("outer Disabled(false) must override inner Disabled(true)")
	}

	semDisabled := NewState(true)
	physDisabled := NewState(false)
	childRef := NewRef()
	selfRef := NewRef()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                260,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			outerSem := NewSemantics().Role(RoleButton).Disabled(semDisabled.Get(cx))
			return WithSemantics(outerSem.Build(),
				Div().ID("self").Ref(selfRef).Disabled(physDisabled.Get(cx)).Focusable(true).
					Style(NewStyle().Width(120).Height(60).Build()).Children(
					WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {}).Build(),
						Div().ID("child").Ref(childRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					),
				),
			)
		}),
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	selfNode := tree.arena.resolve(selfRef.NodeID())
	childNode := tree.arena.resolve(childRef.NodeID())
	if selfNode.flags&(flagDisabled|flagOwnDisabled) != 0 {
		t.Fatalf("semantic Disabled must not set physical flags: %#x", selfNode.flags)
	}
	if childNode.flags&flagDisabled != 0 || nodeSemDisabled(childNode) {
		t.Fatalf("semantic Disabled must not inherit to child: flags=%#x semDis=%v", childNode.flags, nodeSemDisabled(childNode))
	}
	if !canReceiveFocus(tree, selfNode) {
		t.Fatal("semantic Disabled node must remain focusable")
	}
	st := tree.sem.tree
	selfSN, _ := st.Find("self")
	childSN, _ := st.Find("child")
	if !selfSN.Disabled() || !selfSN.HasAction("focus") || semNodePhysDisabled(selfSN) {
		t.Fatalf("self sem state wrong: dis=%v focus=%v phys=%v", selfSN.Disabled(), selfSN.HasAction("focus"), semNodePhysDisabled(selfSN))
	}
	if childSN.Disabled() || !childSN.HasAction("activate") {
		t.Fatalf("child sem state wrong: dis=%v activate=%v", childSN.Disabled(), childSN.HasAction("activate"))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("frame 1 VerifyIncremental: %v", err)
	}

	// Physical Disabled overrides semantic Disabled(false) and clears focus.
	semDisabled.Set(false)
	physDisabled.Set(true)
	hc.Frame()
	selfSN, _ = hc.win.pipeline.tree.sem.tree.Find("self")
	if !selfSN.Disabled() || selfSN.HasAction("focus") || !semNodePhysDisabled(selfSN) {
		t.Fatalf("physical disabled state wrong: dis=%v focus=%v phys=%v", selfSN.Disabled(), selfSN.HasAction("focus"), semNodePhysDisabled(selfSN))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("frame 2 VerifyIncremental: %v", err)
	}

	// Toggle back to semantic-only Disabled(true) and then enabled.
	physDisabled.Set(false)
	semDisabled.Set(true)
	hc.Frame()
	selfSN, _ = hc.win.pipeline.tree.sem.tree.Find("self")
	if !selfSN.Disabled() || !selfSN.HasAction("focus") || semNodePhysDisabled(selfSN) {
		t.Fatalf("restored sem-disabled state wrong: dis=%v focus=%v phys=%v", selfSN.Disabled(), selfSN.HasAction("focus"), semNodePhysDisabled(selfSN))
	}
	semDisabled.Set(false)
	hc.Frame()
	selfSN, _ = hc.win.pipeline.tree.sem.tree.Find("self")
	if selfSN.Disabled() || !selfSN.HasAction("focus") || semNodePhysDisabled(selfSN) {
		t.Fatalf("enabled state wrong: dis=%v focus=%v phys=%v", selfSN.Disabled(), selfSN.HasAction("focus"), semNodePhysDisabled(selfSN))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("frame 4 VerifyIncremental: %v", err)
	}
}
