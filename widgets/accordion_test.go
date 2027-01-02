package widgets_test

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type accordionLifecycleComp struct {
	mounts   *int
	unmounts *int
	count    *core.State[int]
	id       string
}

func (c *accordionLifecycleComp) OnMount(*core.Cx) {
	*c.mounts++
}

func (c *accordionLifecycleComp) OnUnmount() {
	*c.unmounts++
}

func (c *accordionLifecycleComp) Build(cx *core.Cx) core.Element {
	v := c.count.Get(cx)
	return widgets.Button(fmt.Sprintf("Count:%d", v)).ID(c.id).
		OnClick(func(*core.Cx) { c.count.Set(c.count.Peek() + 1) }).Element()
}

func collectSemNodesByRole(root core.SemNode, role core.SemanticRole) []core.SemNode {
	var out []core.SemNode
	if !root.Valid() {
		return out
	}
	var walk func(n core.SemNode)
	walk = func(n core.SemNode) {
		if n.Role() == role {
			out = append(out, n)
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(root)
	return out
}

func TestAccordionSingleMultiCollapsibleAndSemantics(t *testing.T) {
	t.Parallel()

	t.Run("single_open_mutex_and_collapsible_lock", func(t *testing.T) {
		t.Parallel()
		expanded := core.NewCustomState([]string{"a"}, slices.Equal)
		collapsible := core.NewState(true)
		var changes [][]string

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Accordion(
					widgets.AccordionItem("a", "Alpha", core.Text("Alpha body").ID("body")),
					widgets.AccordionItem("b", "Beta", core.Text("Beta body").ID("body")),
					widgets.AccordionItem("c", "Gamma", core.Text("Gamma body").ID("body")),
				).
					ID("acc").
					Expanded(expanded.Get(cx)...).
					Collapsible(collapsible.Get(cx)).
					OnChange(func(_ *core.Cx, keys []string) {
						changes = append(changes, slices.Clone(keys))
						expanded.Set(slices.Clone(keys))
					}).Element()
			}),
			dev.WithSize(360, 300),
		)
		defer h.Close()

		// Hover and active visual feedback + zero bounds jitter on focus.
		btnAInfo, err := dev.InspectPath(h, "acc/a/header")
		if err != nil {
			t.Fatalf("InspectPath(acc/a/header): %v", err)
		}
		hoverAt(h, btnAInfo.Bounds.Center())
		if h.Cursor() != core.CursorPointer {
			t.Fatalf("collapsible open header cursor = %v, want CursorPointer", h.Cursor())
		}
		pressDownAt(h, btnAInfo.Bounds.Center())
		releaseAt(h, btnAInfo.Bounds.Center())
		if len(changes) != 1 || changes[0] != nil {
			t.Fatalf("collapsible close changes = %v, want [nil]", changes)
		}

		// Click B -> opens B exclusively; verify B's chevron pixels actually switch from collapsed to expanded.
		bgColor := core.LightTheme().Background.Resolve(core.LightTheme())
		bChevBefore, err := dev.InspectPath(h, "acc/b/~canvas[0]")
		if err != nil {
			t.Fatalf("InspectPath(acc/b/~canvas[0]) collapsed: %v", err)
		}
		shotBefore, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot accordion collapsed B: %v", err)
		}
		maskBefore, _, inkBefore := cropInkMaskAndPeakColor(shotBefore, bChevBefore.Bounds, bgColor)
		if inkBefore == 0 {
			t.Fatal("collapsed accordion chevron drew zero ink pixels")
		}

		changes = nil
		if err := h.ClickPath("acc/b/header"); err != nil {
			t.Fatalf("ClickPath(acc/b/header): %v", err)
		}
		bChevAfter, err := dev.InspectPath(h, "acc/b/~canvas[0]")
		if err != nil {
			t.Fatalf("InspectPath(acc/b/~canvas[0]) expanded: %v", err)
		}
		shotAfter, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot accordion expanded B: %v", err)
		}
		maskAfter, _, inkAfter := cropInkMaskAndPeakColor(shotAfter, bChevAfter.Bounds, bgColor)
		if inkAfter == 0 {
			t.Fatal("expanded accordion chevron drew zero ink pixels")
		}
		if diff := inkMaskDiffCount(maskBefore, maskAfter); diff < 4 {
			t.Fatalf("accordion chevron pixels did not switch on expand: diff=%d before=%d after=%d", diff, inkBefore, inkAfter)
		}

		// Click A -> mutex replaces B with A.
		if err := h.ClickPath("acc/a/header"); err != nil {
			t.Fatalf("ClickPath(acc/a/header): %v", err)
		}
		if len(changes) != 2 || !slices.Equal(changes[0], []string{"b"}) || !slices.Equal(changes[1], []string{"a"}) {
			t.Fatalf("single-open mutex changes = %v, want [[b] [a]]", changes)
		}

		// Normal open header exposes focus/activate/expand/collapse and responds to semantic expand/collapse.
		aSem, ok := h.SemanticTree().Find("acc/a/header")
		if !ok || !aSem.HasAction("focus") || !aSem.HasAction("activate") || !aSem.HasAction("expand") || !aSem.HasAction("collapse") {
			t.Fatalf("normal accordion header actions mismatch: ok=%v focus=%v act=%v exp=%v col=%v",
				ok, aSem.HasAction("focus"), aSem.HasAction("activate"), aSem.HasAction("expand"), aSem.HasAction("collapse"))
		}
		changes = nil
		if !h.PerformAction("acc/c/header", "expand", "") || len(changes) != 1 || !slices.Equal(changes[0], []string{"c"}) {
			t.Fatalf("semantic expand on C failed: changes=%v", changes)
		}
		if err := h.ClickPath("acc/a/header"); err != nil {
			t.Fatalf("ClickPath(acc/a/header) restore A: %v", err)
		}

		// Switch to Collapsible(false): sole open item A stays in FocusOrder, has no
		// activate/expand/collapse, reports SemNode.Disabled()==true, CursorDefault,
		// opacity 1.0 (not dimmed), zero focus bounds jitter, and ignores click/Enter/Space.
		collapsible.Set(false)
		h.Frame()

		lockedInfo, err := dev.InspectPath(h, "acc/a/header")
		if err != nil {
			t.Fatalf("InspectPath(acc/a/header) locked: %v", err)
		}
		if !slices.Contains(h.FocusOrder(), lockedInfo.NodeID) {
			t.Fatal("locked-open accordion header must remain in FocusOrder")
		}
		if math.Abs(float64(lockedInfo.Style.EffectiveOpacity-1.0)) > 0.01 {
			t.Fatalf("locked-open header EffectiveOpacity = %v, want 1.0 (not dimmed)", lockedInfo.Style.EffectiveOpacity)
		}
		hoverAt(h, lockedInfo.Bounds.Center())
		if h.Cursor() != core.CursorDefault {
			t.Fatalf("locked-open header hover cursor = %v, want CursorDefault", h.Cursor())
		}
		lockedSem, ok := h.SemanticTree().Find("acc/a/header")
		if !ok || !lockedSem.Disabled() || !lockedSem.HasAction("focus") ||
			lockedSem.HasAction("activate") || lockedSem.HasAction("expand") || lockedSem.HasAction("collapse") {
			t.Fatalf("locked-open sem mismatch: ok=%v dis=%v focus=%v act=%v exp=%v col=%v",
				ok, lockedSem.Disabled(), lockedSem.HasAction("focus"),
				lockedSem.HasAction("activate"), lockedSem.HasAction("expand"), lockedSem.HasAction("collapse"))
		}

		boundsBefore := lockedInfo.Bounds
		h.Focus(lockedInfo.NodeID)
		h.Frame()
		lockedFocused, _ := dev.InspectPath(h, "acc/a/header")
		if lockedFocused.Bounds != boundsBefore {
			t.Fatalf("locked-open focus jitter: before=%+v after=%+v", boundsBefore, lockedFocused.Bounds)
		}

		changes = nil
		h.ClickAt(lockedInfo.Bounds.Center())
		h.Press(core.KeyEnter)
		h.Press(core.KeySpace)
		if h.PerformAction("acc/a/header", "collapse", "") {
			t.Fatal("locked-open header must reject semantic collapse")
		}
		if len(changes) != 0 {
			t.Fatalf("locked-open header fired OnChange: %v", changes)
		}

		// Normal non-locked header B still opens on click and has zero focus jitter.
		btnBInfo, _ := dev.InspectPath(h, "acc/b/header")
		bBefore := btnBInfo.Bounds
		h.Focus(btnBInfo.NodeID)
		h.Frame()
		bFocused, _ := dev.InspectPath(h, "acc/b/header")
		if bFocused.Bounds != bBefore {
			t.Fatalf("normal header focus jitter: before=%+v after=%+v", bBefore, bFocused.Bounds)
		}
		if err := h.ClickPath("acc/b/header"); err != nil {
			t.Fatalf("ClickPath(acc/b/header) while A locked: %v", err)
		}
		if len(changes) != 1 || !slices.Equal(changes[0], []string{"b"}) {
			t.Fatalf("switching from locked A to B changes = %v, want [[b]]", changes)
		}
		checkNoHeadlessErrors(t, h)

		// Zero-value AccordionElement matches Accordion() constructor defaults (collapsible == true)
		// and supports explicit Collapsible(false) locking and Collapsible(true) restoring.
		zExpanded := core.NewCustomState([]string{"a"}, slices.Equal)
		zMode := core.NewState(0) // 0=default zero-value, 1=Collapsible(false), 2=Collapsible(true)
		var zChanges [][]string
		hZero := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var z widgets.AccordionElement
				z.ID("zero").
					Items(
						widgets.AccordionItem("a", "Zero A", core.Text("Body A")),
						widgets.AccordionItem("b", "Zero B", core.Text("Body B")),
					).
					Expanded(zExpanded.Get(cx)...).
					OnChange(func(_ *core.Cx, keys []string) {
						zChanges = append(zChanges, slices.Clone(keys))
						zExpanded.Set(slices.Clone(keys))
					})
				switch zMode.Get(cx) {
				case 1:
					z.Collapsible(false)
				case 2:
					z.Collapsible(true)
				}
				return z.Element()
			}),
			dev.WithSize(320, 200),
		)
		defer hZero.Close()

		// Default zero-value allows collapsing sole open item via click AND semantic collapse.
		if err := hZero.ClickPath("zero/a/header"); err != nil {
			t.Fatalf("zero-value ClickPath(zero/a/header): %v", err)
		}
		if len(zChanges) != 1 || zChanges[0] != nil {
			t.Fatalf("zero-value click collapse changes = %v, want [nil]", zChanges)
		}
		zExpanded.Set([]string{"a"})
		hZero.Frame()
		zChanges = nil
		if !hZero.PerformAction("zero/a/header", "collapse", "") || len(zChanges) != 1 || zChanges[0] != nil {
			t.Fatalf("zero-value semantic collapse failed: changes=%v", zChanges)
		}
		// Explicit Collapsible(false) locks sole open item; Collapsible(true) restores collapse.
		zExpanded.Set([]string{"a"})
		zMode.Set(1)
		hZero.Frame()
		zChanges = nil
		_ = hZero.ClickPath("zero/a/header")
		if len(zChanges) != 0 || hZero.PerformAction("zero/a/header", "collapse", "") {
			t.Fatalf("zero-value Collapsible(false) failed to lock: changes=%v", zChanges)
		}
		zMode.Set(2)
		hZero.Frame()
		if err := hZero.ClickPath("zero/a/header"); err != nil {
			t.Fatalf("zero-value Collapsible(true) ClickPath: %v", err)
		}
		if len(zChanges) != 1 || zChanges[0] != nil {
			t.Fatalf("zero-value Collapsible(true) collapse changes = %v, want [nil]", zChanges)
		}
		checkNoHeadlessErrors(t, hZero)

		// Without OnChange, normal header exposes only focus (no activate/expand/collapse) and clicking is a no-op.
		hNoCB := dev.NewHeadless(
			widgets.Accordion(
				widgets.AccordionItem("a", "Static A", core.Text("Body A")),
			).ID("nocb").Element(),
			dev.WithSize(240, 120),
		)
		defer hNoCB.Close()
		noCBSem, ok := hNoCB.SemanticTree().Find("nocb/a/header")
		if !ok || !noCBSem.HasAction("focus") || noCBSem.HasAction("activate") || noCBSem.HasAction("expand") || noCBSem.HasAction("collapse") {
			t.Fatalf("no-OnChange header actions mismatch: ok=%v focus=%v act=%v exp=%v col=%v",
				ok, noCBSem.HasAction("focus"), noCBSem.HasAction("activate"), noCBSem.HasAction("expand"), noCBSem.HasAction("collapse"))
		}
		if err := hNoCB.ClickPath("nocb/a/header"); err != nil {
			t.Fatalf("ClickPath(nocb/a/header): %v", err)
		}
		checkNoHeadlessErrors(t, hNoCB)
	})

	t.Run("multiple_open_ordering_and_non_collapsible_last_item", func(t *testing.T) {
		t.Parallel()
		// Pass out-of-order, duplicate, and nonexistent keys to verify deterministic normalization.
		expanded := core.NewCustomState([]string{"missing", "c", "a", "c"}, slices.Equal)
		collapsible := core.NewState(false)
		multiple := core.NewState(true)
		var changes [][]string

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Accordion(
					widgets.AccordionItem("a", "First", core.Text("Body A").ID("body")),
					widgets.AccordionItem("b", "Second", core.Text("Body B").ID("body")),
					widgets.AccordionItem("c", "Third", core.Text("Body C").ID("body")),
				).
					ID("multi").
					Multiple(multiple.Get(cx)).
					Collapsible(collapsible.Get(cx)).
					Expanded(expanded.Get(cx)...).
					OnChange(func(_ *core.Cx, keys []string) {
						changes = append(changes, slices.Clone(keys))
						expanded.Set(slices.Clone(keys))
					}).Element()
			}),
			dev.WithSize(360, 320),
		)
		defer h.Close()

		// Open B while A and C are open -> document order [a b c].
		if err := h.ClickPath("multi/b/header"); err != nil {
			t.Fatalf("ClickPath(multi/b/header): %v", err)
		}
		if len(changes) != 1 || !slices.Equal(changes[0], []string{"a", "b", "c"}) {
			t.Fatalf("multi open order = %v, want [[a b c]]", changes)
		}

		// Close A and C while Collapsible(false) -> leaves B locked open.
		changes = nil
		if err := h.ClickPath("multi/a/header"); err != nil {
			t.Fatalf("ClickPath(multi/a/header): %v", err)
		}
		if err := h.ClickPath("multi/c/header"); err != nil {
			t.Fatalf("ClickPath(multi/c/header): %v", err)
		}
		if len(changes) != 2 || !slices.Equal(changes[0], []string{"b", "c"}) || !slices.Equal(changes[1], []string{"b"}) {
			t.Fatalf("multi close changes = %v, want [[b c] [b]]", changes)
		}

		// Last open item B is locked when Collapsible(false).
		changes = nil
		_ = h.ClickPath("multi/b/header")
		if len(changes) != 0 {
			t.Fatalf("multi non-collapsible last item closed: %v", changes)
		}

		// Enable Collapsible(true) -> closing B emits nil.
		collapsible.Set(true)
		h.Frame()
		if err := h.ClickPath("multi/b/header"); err != nil {
			t.Fatalf("ClickPath(multi/b/header) collapsible: %v", err)
		}
		if len(changes) != 1 || changes[0] != nil {
			t.Fatalf("multi close all changes = %v, want [nil]", changes)
		}

		// Single-open mode with out-of-order + nonexistent keys picks first in document order ("a").
		multiple.Set(false)
		expanded.Set([]string{"ghost", "c", "a"})
		h.Frame()
		aSem, _ := h.SemanticTree().Find("multi/a/header")
		cSem, _ := h.SemanticTree().Find("multi/c/header")
		aExp, _ := aSem.Expanded()
		cExp, _ := cSem.Expanded()
		if !aExp || cExp {
			t.Fatalf("single-open normalization mismatch: aExp=%v cExp=%v, want true/false", aExp, cExp)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("apg_heading_level_trailing_region_and_labelled_by_only", func(t *testing.T) {
		t.Parallel()
		// 1. Default HeadingLevel(3), last-wins HeadingLevel(0).HeadingLevel(4), RoleGroup label,
		// Trailing outside RoleHeading, and synced RoleHeading/RoleButton/RoleRegion labels for
		// normal, custom Label, empty Label(""), and blank title.
		h := dev.NewHeadless(
			widgets.Accordion(
				widgets.AccordionItem("norm", "Normal Title", core.Text("Normal panel")).
					Trailing(widgets.Button("Edit").ID("tr-edit").Element()),
				widgets.AccordionItem("custom", "Visible Custom", core.Text("Custom panel")).
					Label("Custom Accessible"),
				widgets.AccordionItem("suppressed", "Visible Suppressed", core.Text("Suppressed panel")).
					Label(""),
				widgets.AccordionItem("blank", "", core.Text("Blank panel")),
			).
				ID("apg").
				Label("FAQ Group").
				Expanded("norm", "custom", "suppressed", "blank").
				Multiple(true).
				HeadingLevel(0).
				HeadingLevel(4).
				Element(),
			dev.WithSize(420, 400),
		)
		defer h.Close()

		rootSem, ok := h.SemanticTree().Find("apg")
		if !ok || rootSem.Role() != core.RoleGroup || rootSem.Label() != "FAQ Group" {
			t.Fatalf("accordion group sem = (ok=%v role=%q label=%q), want RoleGroup/FAQ Group", ok, rootSem.Role(), rootSem.Label())
		}

		headings := collectSemNodesByRole(h.SemanticTree().Root(), core.RoleHeading)
		if len(headings) != 4 {
			t.Fatalf("heading count = %d, want 4", len(headings))
		}
		wantLabels := []string{"Normal Title", "Custom Accessible", "", ""}
		keys := []string{"norm", "custom", "suppressed", "blank"}
		for i, key := range keys {
			hd := headings[i]
			if hd.Level() != 4 {
				t.Fatalf("heading[%d] level = %d, want 4 (last-wins)", i, hd.Level())
			}
			if hd.ChildCount() != 1 || hd.Child(0).Role() != core.RoleButton {
				t.Fatalf("heading[%d] must contain only RoleButton (Trailing outside): children=%d", i, hd.ChildCount())
			}
			btnSem, ok := h.SemanticTree().Find("apg/" + key + "/header")
			if !ok {
				t.Fatalf("missing header button apg/%s/header", key)
			}
			panelSem, ok := h.SemanticTree().Find("apg/" + key + "/panel")
			if !ok || panelSem.Role() != core.RoleRegion {
				t.Fatalf("missing RoleRegion apg/%s/panel: ok=%v role=%q", key, ok, panelSem.Role())
			}
			if panelSem.LabelledByIDCount() != 1 || panelSem.LabelledByID(0) != btnSem.ID() {
				t.Fatalf("panel %s LabelledBy mismatch: count=%d first=%q want=%q",
					key, panelSem.LabelledByIDCount(), panelSem.LabelledByID(0), btnSem.ID())
			}
			// RoleHeading, RoleButton, and RoleRegion labels must be 100% synchronized.
			if hd.Label() != wantLabels[i] || btnSem.Label() != wantLabels[i] || panelSem.Label() != wantLabels[i] {
				t.Fatalf("item %q label sync mismatch: heading=%q button=%q region=%q want=%q",
					key, hd.Label(), btnSem.Label(), panelSem.Label(), wantLabels[i])
			}
		}
		// Trailing sits under <acc>/<key>/trailing/<trailingID> and outside RoleHeading.
		if _, ok := h.SemanticTree().Find("apg/norm/trailing/tr-edit"); !ok {
			t.Fatal("trailing button apg/norm/trailing/tr-edit missing")
		}
		checkNoHeadlessErrors(t, h)

		// 2. Default HeadingLevel == 3 and PanelRegion threshold (<= 6 emits RoleRegion, 7 omits, explicit overrides).
		makeItems := func(n int) []*widgets.AccordionItemElement {
			out := make([]*widgets.AccordionItemElement, n)
			for i := range n {
				out[i] = widgets.AccordionItem(fmt.Sprintf("k%d", i), fmt.Sprintf("Item %d", i), core.Text("Body"))
			}
			return out
		}
		h6 := dev.NewHeadless(
			widgets.Accordion(makeItems(6)...).ID("six").Expanded("k0").Element(),
			dev.WithSize(320, 320),
		)
		defer h6.Close()
		if hds := collectSemNodesByRole(h6.SemanticTree().Root(), core.RoleHeading); len(hds) != 6 || hds[0].Level() != 3 {
			t.Fatalf("default HeadingLevel = %d (count=%d), want 3 (6)", hds[0].Level(), len(hds))
		}
		if pSem, ok := h6.SemanticTree().Find("six/k0/panel"); !ok || pSem.Role() != core.RoleRegion {
			t.Fatalf("6-item default panel must emit RoleRegion: ok=%v role=%q", ok, pSem.Role())
		}
		checkNoHeadlessErrors(t, h6)

		h7 := dev.NewHeadless(
			widgets.Accordion(makeItems(7)...).ID("seven").Expanded("k0").Element(),
			dev.WithSize(320, 360),
		)
		defer h7.Close()
		if regs := collectSemNodesByRole(h7.SemanticTree().Root(), core.RoleRegion); len(regs) != 0 {
			t.Fatalf("7-item default accordion emitted %d RoleRegion nodes, want 0", len(regs))
		}
		checkNoHeadlessErrors(t, h7)

		h7On := dev.NewHeadless(
			widgets.Accordion(makeItems(7)...).ID("seven-on").Expanded("k0").PanelRegion(false).PanelRegion(true).Element(),
			dev.WithSize(320, 360),
		)
		defer h7On.Close()
		if regs := collectSemNodesByRole(h7On.SemanticTree().Root(), core.RoleRegion); len(regs) != 1 {
			t.Fatalf("7-item PanelRegion(true) emitted %d RoleRegion nodes, want 1", len(regs))
		}
		checkNoHeadlessErrors(t, h7On)

		h6Off := dev.NewHeadless(
			widgets.Accordion(makeItems(6)...).ID("six-off").Expanded("k0").PanelRegion(true).PanelRegion(false).Element(),
			dev.WithSize(320, 320),
		)
		defer h6Off.Close()
		if regs := collectSemNodesByRole(h6Off.SemanticTree().Root(), core.RoleRegion); len(regs) != 0 {
			t.Fatalf("6-item PanelRegion(false) emitted %d RoleRegion nodes, want 0", len(regs))
		}
		checkNoHeadlessErrors(t, h6Off)

		// 3. Invalid HeadingLevel fails via core.Fail(ErrAccordionInvalidHeadingLevel) wrapping core.ErrInvalidInput.
		checkFail := func(name string, el core.Element, want error) {
			t.Helper()
			var caught error
			hErr := dev.NewHeadless(
				core.ErrorBoundary(
					func(*core.Cx) core.Element { return el },
					func(err error, _ func()) core.Element {
						caught = err
						return core.Text("fallback")
					},
				),
				dev.WithSize(200, 100),
			)
			defer hErr.Close()
			if !errors.Is(caught, want) || !errors.Is(caught, core.ErrInvalidInput) {
				t.Fatalf("%s caught=%v, want %v wrapping core.ErrInvalidInput", name, caught, want)
			}
		}
		checkFail("level_0",
			widgets.Accordion(widgets.AccordionItem("a", "A", core.Text("x"))).HeadingLevel(0).Element(),
			widgets.ErrAccordionInvalidHeadingLevel,
		)
		checkFail("level_7_last_wins",
			widgets.Accordion(widgets.AccordionItem("a", "A", core.Text("x"))).HeadingLevel(4).HeadingLevel(7).Element(),
			widgets.ErrAccordionInvalidHeadingLevel,
		)
	})

	t.Run("duplicate_key_error_empty_content_and_keep_mounted", func(t *testing.T) {
		t.Parallel()
		// 1. Duplicate keys (regular & empty "") fail with ErrAccordionDuplicateKey wrapping core.ErrInvalidInput.
		for _, tc := range []struct {
			name string
			el   core.Element
		}{
			{
				"dup_regular",
				widgets.Accordion(
					widgets.AccordionItem("dup", "A", core.Text("1")),
					widgets.AccordionItem("dup", "B", core.Text("2")),
				).Element(),
			},
			{
				"dup_empty",
				widgets.Accordion(
					widgets.AccordionItem("", "A", core.Text("1")),
					widgets.AccordionItem("", "B", core.Text("2")),
				).Element(),
			},
		} {
			var caught error
			hErr := dev.NewHeadless(
				core.ErrorBoundary(
					func(*core.Cx) core.Element { return tc.el },
					func(err error, _ func()) core.Element {
						caught = err
						return core.Text("fallback")
					},
				),
				dev.WithSize(200, 100),
			)
			hErr.Close()
			if !errors.Is(caught, widgets.ErrAccordionDuplicateKey) || !errors.Is(caught, core.ErrInvalidInput) {
				t.Fatalf("%s caught=%v, want ErrAccordionDuplicateKey wrapping core.ErrInvalidInput", tc.name, caught)
			}
		}

		// 2. Single empty key, escaped '/' and '%' keys, empty content (nil / When(false)) never mounts panel,
		// and KeepMounted preserves component state while hiding collapsed panel from semantics and focus.
		expanded := core.NewCustomState([]string{"live", "empty-nil", "empty-when", "", "a/b%1"}, slices.Equal)
		keepMounted := core.NewState(true)
		mounts, unmounts := 0, 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Accordion(
					widgets.AccordionItem("live", "Stateful", core.Mount(func(*core.InitContext) *accordionLifecycleComp {
						return &accordionLifecycleComp{
							mounts:   &mounts,
							unmounts: &unmounts,
							count:    core.NewState(0),
							id:       "inc-btn",
						}
					})),
					widgets.AccordionItem("empty-nil", "Nil Content", nil),
					widgets.AccordionItem("empty-when", "Empty When", core.When(false, core.Text("Never"))),
					widgets.AccordionItem("", "Single Empty Key", core.Text("Empty key body").ID("ek-body")),
					widgets.AccordionItem("a/b%1", "Escaped Key", core.Text("Escaped body").ID("esc-body")),
				).
					ID("km").
					Multiple(true).
					KeepMounted(keepMounted.Get(cx)).
					Expanded(expanded.Get(cx)...).Element()
			}),
			dev.WithSize(360, 360),
		)
		defer h.Close()

		// Escaped key path uses EscapePathSegment (% -> %25, / -> %2F).
		if _, ok := h.SemanticTree().Find("km/a%2Fb%251/header"); !ok {
			t.Fatal("escaped header km/a%2Fb%251/header missing")
		}
		if _, ok := h.SemanticTree().Find("km/a%2Fb%251/panel/esc-body"); !ok {
			t.Fatal("escaped panel child km/a%2Fb%251/panel/esc-body missing")
		}
		// Single empty key mounts cleanly under km/ without duplicate ID error.
		if _, ok := h.SemanticTree().Find("km/ek-body"); !ok {
			t.Fatal("single empty key body km/ek-body missing")
		}
		// Empty content items never mount a panel container (KeepMounted true or false).
		for _, k := range []string{"empty-nil", "empty-when"} {
			if _, err := dev.InspectPath(h, "km/"+k+"/panel"); err == nil {
				t.Fatalf("empty content item %q must not mount panel under KeepMounted(true)", k)
			}
		}

		// Increment stateful panel button, focus it, record panel geometry & next header Y,
		// collapse with KeepMounted(true), verify:
		// 1) focus cleared (does not linger on hidden node),
		// 2) subsequent header shifts up (hidden panel occupies zero layout space),
		// 3) old panel area is neither hit-testable nor painted with the button,
		// then expand again and verify state preserved with mounts==1, unmounts==0.
		if err := h.ClickPath("km/live/panel/inc-btn"); err != nil {
			t.Fatalf("ClickPath(km/live/panel/inc-btn): %v", err)
		}
		if sem, ok := h.SemanticTree().Find("km/live/panel/inc-btn"); !ok || sem.Label() != "Count:1" {
			t.Fatalf("stateful button label = (%q, %v), want Count:1", sem.Label(), ok)
		}
		incBtnInfo, err := dev.InspectPath(h, "km/live/panel/inc-btn")
		if err != nil {
			t.Fatalf("InspectPath(km/live/panel/inc-btn): %v", err)
		}
		panelBefore, err := dev.InspectPath(h, "km/live/panel")
		if err != nil {
			t.Fatalf("InspectPath(km/live/panel) before collapse: %v", err)
		}
		accBefore, err := dev.InspectPath(h, "km")
		if err != nil {
			t.Fatalf("InspectPath(km) before collapse: %v", err)
		}
		nextHdrBefore, err := dev.InspectPath(h, "km/empty-nil/header")
		if err != nil {
			t.Fatalf("InspectPath(km/empty-nil/header) before collapse: %v", err)
		}
		h.Focus(incBtnInfo.NodeID)
		h.Frame()
		if h.FocusedNode() != incBtnInfo.NodeID {
			t.Fatalf("failed to focus km/live/panel/inc-btn before collapse: focused=%d want=%d", h.FocusedNode(), incBtnInfo.NodeID)
		}
		openPanelShot, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot before KeepMounted collapse: %v", err)
		}
		bgColor := core.LightTheme().Background.Resolve(core.LightTheme())
		openBtnMask, _, openBtnInk := cropInkMaskAndPeakColor(openPanelShot, incBtnInfo.Bounds, bgColor)
		if openBtnInk == 0 {
			t.Fatal("expanded KeepMounted panel button drew zero ink pixels")
		}

		expanded.Set(nil)
		h.Frame()
		if _, ok := h.SemanticTree().Find("km/live/panel/inc-btn"); ok {
			t.Fatal("KeepMounted collapsed panel button must be pruned from SemanticTree")
		}
		if h.FocusedNode() == incBtnInfo.NodeID {
			t.Fatal("focus must not linger on hidden KeepMounted panel button after collapse")
		}
		if info, err := dev.InspectPath(h, "km/live/panel/inc-btn"); err == nil && slices.Contains(h.FocusOrder(), info.NodeID) {
			t.Fatal("KeepMounted collapsed panel button must not appear in FocusOrder")
		}
		nextHdrAfter, err := dev.InspectPath(h, "km/empty-nil/header")
		if err != nil {
			t.Fatalf("InspectPath(km/empty-nil/header) after collapse: %v", err)
		}
		if !(nextHdrAfter.Bounds.Y <= nextHdrBefore.Bounds.Y-panelBefore.Bounds.Height+0.5) {
			t.Fatalf("subsequent header did not shift up by hidden panel height: before=%v after=%v panelH=%v",
				nextHdrBefore.Bounds.Y, nextHdrAfter.Bounds.Y, panelBefore.Bounds.Height)
		}
		accAfter, err := dev.InspectPath(h, "km")
		if err != nil {
			t.Fatalf("InspectPath(km) after collapse: %v", err)
		}
		if !(accAfter.Bounds.Height <= accBefore.Bounds.Height-panelBefore.Bounds.Height+0.5) {
			t.Fatalf("accordion height did not shrink when KeepMounted panel hid: before=%v after=%v panelH=%v",
				accBefore.Bounds.Height, accAfter.Bounds.Height, panelBefore.Bounds.Height)
		}
		if hitID, hitOK := h.HitTest(incBtnInfo.Bounds.Center()); hitOK && hitID == incBtnInfo.NodeID {
			t.Fatal("hidden KeepMounted panel button must not be hit-testable")
		}
		// Clicking the former panel button position must not invoke the hidden button's OnClick.
		h.ClickAt(incBtnInfo.Bounds.Center())
		collapsedPanelShot, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot after KeepMounted collapse: %v", err)
		}
		collapsedBtnMask, _, _ := cropInkMaskAndPeakColor(collapsedPanelShot, incBtnInfo.Bounds, bgColor)
		if diff := inkMaskDiffCount(openBtnMask, collapsedBtnMask); diff == 0 {
			t.Fatal("hidden KeepMounted panel button remained painted at its previous bounds")
		}
		// Area freed below the collapsed accordion must have zero leftover panel ink.
		freedRect := core.Rect{
			X:      accAfter.Bounds.X,
			Y:      accAfter.Bounds.Y + accAfter.Bounds.Height + 2,
			Width:  accAfter.Bounds.Width,
			Height: max(float32(0), accBefore.Bounds.Height-accAfter.Bounds.Height-4),
		}
		if _, _, freedInk := cropInkMaskAndPeakColor(collapsedPanelShot, freedRect, bgColor); freedInk != 0 {
			t.Fatalf("freed area below collapsed KeepMounted accordion still painted %d ink pixels", freedInk)
		}
		if mounts != 1 || unmounts != 0 {
			t.Fatalf("KeepMounted collapse lifecycle = mounts:%d unmounts:%d, want 1/0", mounts, unmounts)
		}

		expanded.Set([]string{"live"})
		h.Frame()
		if sem, ok := h.SemanticTree().Find("km/live/panel/inc-btn"); !ok || sem.Label() != "Count:1" {
			t.Fatalf("KeepMounted re-expanded label = (%q, %v), want Count:1", sem.Label(), ok)
		}
		if mounts != 1 || unmounts != 0 {
			t.Fatalf("KeepMounted re-expand lifecycle = mounts:%d unmounts:%d, want 1/0", mounts, unmounts)
		}

		// KeepMounted(false): collapsing unmounts and re-expanding resets component state.
		keepMounted.Set(false)
		expanded.Set(nil)
		h.Frame()
		if unmounts != 1 {
			t.Fatalf("KeepMounted(false) collapse unmounts = %d, want 1", unmounts)
		}
		expanded.Set([]string{"live", "empty-nil"})
		h.Frame()
		if _, err := dev.InspectPath(h, "km/empty-nil/panel"); err == nil {
			t.Fatal("empty content item must not mount panel under KeepMounted(false)")
		}
		if sem, ok := h.SemanticTree().Find("km/live/panel/inc-btn"); !ok || sem.Label() != "Count:0" || mounts != 2 {
			t.Fatalf("KeepMounted(false) remount mismatch: ok=%v label=%q mounts=%d", ok, sem.Label(), mounts)
		}
		checkNoHeadlessErrors(t, h)

		// 3. SingleSlot guards on Content, Icon, and Trailing reject Fragment(a, b).
		frag := core.Fragment(core.Text("A"), core.Text("B"))
		for _, tc := range []struct {
			name string
			item *widgets.AccordionItemElement
		}{
			{"content_frag", widgets.AccordionItem("c", "C", frag)},
			{"icon_frag", widgets.AccordionItem("i", "I", nil).Icon(frag)},
			{"trailing_frag", widgets.AccordionItem("t", "T", nil).Trailing(frag)},
		} {
			var caught error
			hFrag := dev.NewHeadless(
				core.ErrorBoundary(
					func(*core.Cx) core.Element {
						return widgets.Accordion(tc.item).Expanded(tc.name[:1]).Element()
					},
					func(err error, _ func()) core.Element {
						caught = err
						return core.Text("fallback")
					},
				),
				dev.WithSize(200, 100),
			)
			hFrag.Close()
			if caught == nil || !strings.Contains(caught.Error(), "multi-element control flow") {
				t.Fatalf("%s caught=%v, want multi-element control flow error", tc.name, caught)
			}
			checkNoHeadlessErrors(t, hFrag)
		}
	})

	t.Run("reorder_stable_key_click_item_id_isolation_and_nil_safety", func(t *testing.T) {
		t.Parallel()
		// 1. Dynamic reorder [A, B] -> [B, A]: clicking A still requests key "a".
		reversed := core.NewState(false)
		expanded := core.NewCustomState([]string(nil), slices.Equal)
		var changes [][]string
		hReorder := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				a := widgets.AccordionItem("a", "Item A", core.Text("Body A"))
				b := widgets.AccordionItem("b", "Item B", core.Text("Body B"))
				acc := widgets.Accordion().ID("ord").Expanded(expanded.Get(cx)...).
					OnChange(func(_ *core.Cx, keys []string) {
						changes = append(changes, slices.Clone(keys))
						expanded.Set(slices.Clone(keys))
					})
				if reversed.Get(cx) {
					acc.Item(b).Item(a)
				} else {
					acc.Item(a).Item(b)
				}
				return acc.Element()
			}),
			dev.WithSize(320, 200),
		)
		defer hReorder.Close()
		reversed.Set(true)
		hReorder.Frame()
		if err := hReorder.ClickPath("ord/a/header"); err != nil {
			t.Fatalf("ClickPath(ord/a/header) after reorder: %v", err)
		}
		if len(changes) != 1 || !slices.Equal(changes[0], []string{"a"}) {
			t.Fatalf("reordered click A changes = %v, want [[a]]", changes)
		}
		checkNoHeadlessErrors(t, hReorder)

		// 2. Single identity authority: item.key owns itemSeg; item.ID sets ONLY itemWrap external ID.
		// Coexistence of AccordionItem("x", ...).ID("a") with AccordionItem("a", ...) under acc.ID("faq")
		// produces zero duplicate ID diagnostics and distinct paths faq/a, faq/x/header, faq/a/header.
		// Also test immediate item freeze, decorative Icon isolation, empty accordion prune, anonymous siblings,
		// shell identity methods, and nil safety.
		var nilItem *widgets.AccordionItemElement
		if nilItem.Icon(core.Text("i")).Trailing(core.Text("t")).Disabled(true).Label("l").ID("id") != nil {
			t.Fatal("nil AccordionItemElement chain must return nil")
		}
		var nilAcc *widgets.AccordionElement
		if nilAcc.Item(nil).Items(nil).Expanded("a").OnChange(func(*core.Cx, []string) {}).
			Multiple(true).Collapsible(false).KeepMounted(true).HeadingLevel(2).
			PanelRegion(true).Disabled(true).Label("l").Style(core.NewStyle().Build()).
			Paint(core.PaintBindings{}).Ref(core.NewRef()).Private().ID("i").
			ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil AccordionElement chain must return nil and return nil Element")
		}

		itemX := widgets.AccordionItem("x", "Item X", core.Text("X Body").ID("body")).
			ID("a").
			Icon(widgets.Button("DecoIconBtn").ID("deco-icon").Element())
		rootRef := core.NewRef()
		gk := core.NewGlobalKey()
		accBuilder := widgets.Accordion(nil, itemX).
			Item(nil).
			Items(nil, widgets.AccordionItem("a", "Item A", core.Text("A Body").ID("body"))).
			ID("faq").ScopeID("sc").Key("ak").GlobalKey(gk).
			Ref(rootRef).Private().
			Paint(core.PaintBindings{}).
			Style(core.NewStyle().Padding(2).Build()).
			Expanded("x", "a").Multiple(true)
		// Mutate itemX AFTER insertion -> must NOT affect already-frozen snapshot in accBuilder!
		itemX.Disabled(true).Label("MutatedItem").ID("mutated")
		frozenAcc := accBuilder.Element()
		// Mutate accBuilder AFTER Element() -> must NOT affect frozenAcc!
		accBuilder.Disabled(true).Expanded()

		hIso := dev.NewHeadless(
			core.Column(
				frozenAcc,
				widgets.Accordion().Element(), // empty accordion exercises pruneHeaderRefs empty fast path
				widgets.Accordion(
					widgets.AccordionItem("k1", "Anon 1", core.Text("1")).
						Trailing(widgets.Button("AnonTrail").ID("anon-trail").Element()),
				).Expanded("k1").Element(),
				widgets.Accordion(widgets.AccordionItem("k1", "Anon 2", core.Text("2"))).Expanded("k1").Element(),
			),
			dev.WithSize(420, 440),
		)
		defer hIso.Close()

		if !rootRef.NodeID().Valid() {
			t.Fatal("rootRef must bind to frozen Accordion")
		}
		if info, err := dev.InspectPath(hIso, "sc/faq"); err != nil || !info.Private {
			t.Fatalf("InspectPath(sc/faq) err=%v private=%v", err, info.Private)
		}
		if _, err := dev.InspectPath(hIso, "sc/faq/a"); err != nil {
			t.Fatalf("itemWrap external ID sc/faq/a missing: %v", err)
		}
		if sem, ok := hIso.SemanticTree().Find("sc/faq/x/header"); !ok || sem.Label() != "Item X" || sem.Disabled() {
			t.Fatalf("sc/faq/x/header freeze isolation mismatch: ok=%v label=%q dis=%v", ok, sem.Label(), sem.Disabled())
		}
		if _, ok := hIso.SemanticTree().Find("sc/faq/a/header"); !ok {
			t.Fatal("sc/faq/a/header missing")
		}
		if _, ok := hIso.SemanticTree().Find("anon-trail"); !ok {
			t.Fatal("anonymous Accordion Trailing child lost its original ID")
		}
		// Decorative Icon is hidden from SemanticTree and excluded from FocusOrder.
		if _, ok := hIso.SemanticTree().Find("sc/faq/x/deco-icon"); ok {
			t.Fatal("decorative AccordionItem.Icon must be hidden from SemanticTree")
		}
		if iconInfo, err := dev.InspectPath(hIso, "sc/faq/x/deco-icon"); err == nil && slices.Contains(hIso.FocusOrder(), iconInfo.NodeID) {
			t.Fatal("decorative AccordionItem.Icon must be excluded from FocusOrder")
		}
		checkNoHeadlessErrors(t, hIso)

		// 3. Trailing sub-scope (<acc>/<key>/trailing/<childID>) prevents collisions with
		// fixed sibling IDs "header" and "panel" without cross-triggering.
		var trailCollisionEvents []string
		hTrailCol := dev.NewHeadless(
			widgets.Accordion(
				widgets.AccordionItem("k", "Title K", core.Text("Body K").ID("body")).
					Trailing(widgets.Button("TrailHdr").ID("header").OnClick(func(*core.Cx) {
						trailCollisionEvents = append(trailCollisionEvents, "trailing:header")
					}).Element()),
				widgets.AccordionItem("k2", "Title K2", core.Text("Body K2").ID("body")).
					Trailing(widgets.Button("TrailPanel").ID("panel").OnClick(func(*core.Cx) {
						trailCollisionEvents = append(trailCollisionEvents, "trailing:panel")
					}).Element()),
			).
				ID("acc").
				Expanded("k2").
				OnChange(func(_ *core.Cx, keys []string) {
					trailCollisionEvents = append(trailCollisionEvents, "change:"+strings.Join(keys, ","))
				}).Element(),
			dev.WithSize(360, 220),
		)
		defer hTrailCol.Close()
		if _, err := dev.InspectPath(hTrailCol, "acc/k2/panel"); err != nil {
			t.Fatalf("InspectPath(acc/k2/panel): %v", err)
		}
		for _, path := range []string{"acc/k/header", "acc/k/trailing/header", "acc/k2/trailing/panel"} {
			if err := hTrailCol.ClickPath(path); err != nil {
				t.Fatalf("ClickPath(%s): %v", path, err)
			}
		}
		wantTrailCol := []string{"change:k", "trailing:header", "trailing:panel"}
		if !slices.Equal(trailCollisionEvents, wantTrailCol) {
			t.Fatalf("trailing sub-scope isolation events = %v, want %v", trailCollisionEvents, wantTrailCol)
		}
		checkNoHeadlessErrors(t, hTrailCol)
	})

	t.Run("disabled_trigger_isolation_vs_ancestor_physical_disabled", func(t *testing.T) {
		t.Parallel()
		itemPanelClicks, itemTrailingClicks, itemHeaderClicks := 0, 0, 0
		grpPanelClicks, grpTrailingClicks, grpHeaderClicks := 0, 0, 0
		ancPanelClicks, ancTrailingClicks, ancHeaderClicks := 0, 0, 0
		grpPanelNavKeys, grpOuterNavKeys := 0, 0

		h := dev.NewHeadless(
			core.Column(
				// 1. Item-level Disabled(true): ONLY item header disabled; panel & Trailing stay enabled + opacity 1.0.
				widgets.Accordion(
					widgets.AccordionItem("d", "Disabled Item",
						widgets.Button("Item Panel Btn").ID("panel-btn").OnClick(func(*core.Cx) { itemPanelClicks++ }).Element()).
						Disabled(true).
						Trailing(widgets.Button("Item Trail").ID("trail-btn").OnClick(func(*core.Cx) { itemTrailingClicks++ }).Element()),
				).ID("item-dis").Expanded("d").OnChange(func(*core.Cx, []string) { itemHeaderClicks++ }).Element(),

				// 2. Accordion-level Disabled(true): ALL item headers & arrow nav disabled; panel & Trailing stay enabled + opacity 1.0.
				core.Div(
					widgets.Accordion(
						widgets.AccordionItem("g1", "Group Item 1",
							core.Div(
								widgets.Button("Group Panel Btn").ID("panel-btn").OnClick(func(*core.Cx) { grpPanelClicks++ }).Element(),
							).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
								if ev.Key == core.KeyDown {
									grpPanelNavKeys++
								}
								return false
							}),
						).Trailing(widgets.Button("Group Trail").ID("trail-btn").OnClick(func(*core.Cx) { grpTrailingClicks++ }).Element()),
						widgets.AccordionItem("g2", "Group Item 2", core.Text("G2")),
					).ID("grp-dis").Disabled(true).Expanded("g1").OnChange(func(*core.Cx, []string) { grpHeaderClicks++ }).Element(),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyDown {
						grpOuterNavKeys++
					}
					return false
				}),

				// 3. Ancestor physical Disabled(true): header, Trailing, and panel Button ALL physically disabled,
				// CursorDefault, excluded from FocusOrder, and single-pass 0.5 opacity (no 0.25 compounding).
				core.Div(
					widgets.Accordion(
						widgets.AccordionItem("a1", "Anc Item",
							widgets.Button("Anc Panel Btn").ID("panel-btn").OnClick(func(*core.Cx) { ancPanelClicks++ }).Element()).
							Trailing(widgets.Button("Anc Trail").ID("trail-btn").OnClick(func(*core.Cx) { ancTrailingClicks++ }).Element()),
					).ID("anc-dis").Expanded("a1").OnChange(func(*core.Cx, []string) { ancHeaderClicks++ }).Element(),
				).Disabled(true),
			),
			dev.WithSize(420, 480),
		)
		defer h.Close()

		focusOrder := h.FocusOrder()

		// Verify 1 (Item-level Disabled) & 2 (Accordion-level Disabled) follow symmetric B1 contract.
		for _, tc := range []struct {
			name     string
			header   string
			trail    string
			panelBtn string
		}{
			{"item_disabled", "item-dis/d/header", "item-dis/d/trailing/trail-btn", "item-dis/d/panel/panel-btn"},
			{"group_disabled", "grp-dis/g1/header", "grp-dis/g1/trailing/trail-btn", "grp-dis/g1/panel/panel-btn"},
		} {
			hSem, ok := h.SemanticTree().Find(tc.header)
			if !ok || !hSem.Disabled() {
				t.Fatalf("%s header must be disabled: ok=%v dis=%v", tc.name, ok, hSem.Disabled())
			}
			hInfo, _ := dev.InspectPath(h, tc.header)
			if slices.Contains(focusOrder, hInfo.NodeID) {
				t.Fatalf("%s header must not appear in FocusOrder", tc.name)
			}
			if math.Abs(float64(hInfo.Style.EffectiveOpacity-0.5)) > 0.01 {
				t.Fatalf("%s header EffectiveOpacity = %v, want 0.5", tc.name, hInfo.Style.EffectiveOpacity)
			}
			hoverAt(h, hInfo.Bounds.Center())
			if h.Cursor() != core.CursorDefault {
				t.Fatalf("%s header hover cursor = %v, want CursorDefault", tc.name, h.Cursor())
			}
			h.ClickAt(hInfo.Bounds.Center())

			for _, sub := range []string{tc.trail, tc.panelBtn} {
				sSem, ok := h.SemanticTree().Find(sub)
				if !ok || sSem.Disabled() {
					t.Fatalf("%s %s must remain enabled under B1: ok=%v dis=%v", tc.name, sub, ok, sSem.Disabled())
				}
				sInfo, err := dev.InspectPath(h, sub)
				if err != nil {
					t.Fatalf("InspectPath(%s): %v", sub, err)
				}
				if !slices.Contains(focusOrder, sInfo.NodeID) {
					t.Fatalf("%s %s must remain in FocusOrder under B1", tc.name, sub)
				}
				if math.Abs(float64(sInfo.Style.EffectiveOpacity-1.0)) > 0.01 {
					t.Fatalf("%s %s EffectiveOpacity = %v, want 1.0", tc.name, sub, sInfo.Style.EffectiveOpacity)
				}
				if err := h.ClickPath(sub); err != nil {
					t.Fatalf("ClickPath(%s): %v", sub, err)
				}
			}
		}
		if itemHeaderClicks != 0 || itemTrailingClicks != 1 || itemPanelClicks != 1 {
			t.Fatalf("item-disabled clicks = header:%d trail:%d panel:%d, want 0/1/1",
				itemHeaderClicks, itemTrailingClicks, itemPanelClicks)
		}
		if grpHeaderClicks != 0 || grpTrailingClicks != 1 || grpPanelClicks != 1 {
			t.Fatalf("group-disabled clicks = header:%d trail:%d panel:%d, want 0/1/1",
				grpHeaderClicks, grpTrailingClicks, grpPanelClicks)
		}

		// Pressing ArrowDown while focused inside group-disabled Accordion's panel hits p.disabled early return
		// and lets the event bubble cleanly to both inner panel and outer OnKeyDown without swallowing it.
		grpPanelInfo, _ := dev.InspectPath(h, "grp-dis/g1/panel/panel-btn")
		h.Focus(grpPanelInfo.NodeID)
		h.Frame()
		h.Press(core.KeyDown)
		if h.FocusedNode() != grpPanelInfo.NodeID || grpPanelNavKeys != 1 || grpOuterNavKeys != 1 {
			t.Fatalf("group-disabled accordion ArrowDown mismatch: focused=%d want=%d panelNav=%d outerNav=%d",
				h.FocusedNode(), grpPanelInfo.NodeID, grpPanelNavKeys, grpOuterNavKeys)
		}

		// Verify 3 (Ancestor physical Disabled): all three are disabled, unfocusable, CursorDefault, 0.5 opacity (no 0.25).
		for _, path := range []string{"anc-dis/a1/header", "anc-dis/a1/trailing/trail-btn", "anc-dis/a1/panel/panel-btn"} {
			sem, ok := h.SemanticTree().Find(path)
			if !ok || !sem.Disabled() {
				t.Fatalf("%s must be disabled under disabled ancestor: ok=%v dis=%v", path, ok, sem.Disabled())
			}
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", path, err)
			}
			if slices.Contains(focusOrder, info.NodeID) {
				t.Fatalf("%s must not appear in FocusOrder under disabled ancestor", path)
			}
			if math.Abs(float64(info.Style.EffectiveOpacity-0.5)) > 0.01 {
				t.Fatalf("%s EffectiveOpacity = %v, want 0.5 (no 0.25 compounding)", path, info.Style.EffectiveOpacity)
			}
			hoverAt(h, info.Bounds.Center())
			if h.Cursor() != core.CursorDefault {
				t.Fatalf("%s hover cursor = %v, want CursorDefault", path, h.Cursor())
			}
			h.ClickAt(info.Bounds.Center())
		}
		if ancHeaderClicks != 0 || ancTrailingClicks != 0 || ancPanelClicks != 0 {
			t.Fatalf("ancestor-disabled clicks = header:%d trail:%d panel:%d, want 0/0/0",
				ancHeaderClicks, ancTrailingClicks, ancPanelClicks)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("narrow_width_header_truncation_and_trailing_bounds", func(t *testing.T) {
		t.Parallel()
		const maxW float32 = 160
		trailClicks := 0
		h := dev.NewHeadless(
			core.Div(
				widgets.Accordion(
					widgets.AccordionItem("k1", "An extraordinarily long accordion header title that must truncate cleanly", nil).
						Trailing(widgets.Button("Act").ID("act").OnClick(func(*core.Cx) { trailClicks++ }).Element()),
				).ID("narrow").Element(),
			).Style(core.NewStyle().Column().Width(maxW).Build()),
			dev.WithSize(260, 120),
		)
		defer h.Close()

		hdrInfo, err := dev.InspectPath(h, "narrow/k1/header")
		if err != nil {
			t.Fatalf("InspectPath(narrow/k1/header): %v", err)
		}
		trailInfo, err := dev.InspectPath(h, "narrow/k1/trailing/act")
		if err != nil {
			t.Fatalf("InspectPath(narrow/k1/trailing/act): %v", err)
		}
		if trailInfo.Bounds.Width <= 0 || trailInfo.Bounds.X+trailInfo.Bounds.Width > maxW+0.5 {
			t.Fatalf("trailing button overflows container: trail=%+v maxW=%v", trailInfo.Bounds, maxW)
		}
		if hdrInfo.Bounds.X+hdrInfo.Bounds.Width > trailInfo.Bounds.X+0.5 {
			t.Fatalf("header overlaps trailing button: hdr=%+v trail=%+v", hdrInfo.Bounds, trailInfo.Bounds)
		}
		textInfo, err := dev.InspectPath(h, "narrow/k1/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(narrow/k1/~text[0]): %v", err)
		}
		if textInfo.Text == nil || textInfo.Text.Lines != 1 || !textInfo.Text.Truncated {
			t.Fatalf("accordion header text truncation mismatch: %+v, want Lines==1 && Truncated", textInfo.Text)
		}
		if err := h.ClickPath("narrow/k1/trailing/act"); err != nil {
			t.Fatalf("ClickPath(narrow/k1/trailing/act): %v", err)
		}
		if trailClicks != 1 {
			t.Fatalf("trailClicks = %d, want 1", trailClicks)
		}
		checkNoHeadlessErrors(t, h)
	})
}

func TestAccordionKeyboardNavigationAndPanelIsolation(t *testing.T) {
	t.Parallel()

	t.Run("tab_stops_arrows_wrap_single_enabled_and_disabled_skip", func(t *testing.T) {
		t.Parallel()
		// 1. Multi-item navigation: independent Tab stops, skips physically disabled item,
		// includes locked-open item, wraps on Up/Down, jumps on Home/End, ignores modified/non-nav keys.
		h := dev.NewHeadless(
			widgets.Accordion(
				widgets.AccordionItem("a", "A", core.Text("Body A")),
				widgets.AccordionItem("b", "B Disabled", core.Text("Body B")).Disabled(true),
				widgets.AccordionItem("c", "C", core.Text("Body C")),
				widgets.AccordionItem("d", "D", core.Text("Body D")),
			).ID("nav").Expanded("a").Collapsible(false).Element(),
			dev.WithSize(320, 260),
		)
		defer h.Close()

		aInfo, _ := dev.InspectPath(h, "nav/a/header")
		bInfo, _ := dev.InspectPath(h, "nav/b/header")
		cInfo, _ := dev.InspectPath(h, "nav/c/header")
		dInfo, _ := dev.InspectPath(h, "nav/d/header")

		order := h.FocusOrder()
		if !slices.Contains(order, aInfo.NodeID) || slices.Contains(order, bInfo.NodeID) ||
			!slices.Contains(order, cInfo.NodeID) || !slices.Contains(order, dInfo.NodeID) {
			t.Fatalf("FocusOrder mismatch: got %v, want A/C/D present and B absent", order)
		}

		// Tab stops independently across A -> C -> D.
		h.Focus(aInfo.NodeID)
		h.Frame()
		h.Press(core.KeyTab)
		if h.FocusedNode() != cInfo.NodeID {
			t.Fatalf("Tab from A focused %d, want C %d", h.FocusedNode(), cInfo.NodeID)
		}
		h.Press(core.KeyTab)
		if h.FocusedNode() != dInfo.NodeID {
			t.Fatalf("Tab from C focused %d, want D %d", h.FocusedNode(), dInfo.NodeID)
		}

		// Modified ArrowDown and non-nav KeyA do not move focus.
		h.Press(core.KeyDown, core.ModifierShift)
		h.Press(core.KeyName("a"))
		if h.FocusedNode() != dInfo.NodeID {
			t.Fatalf("modified/non-nav key moved focus to %d, want D %d", h.FocusedNode(), dInfo.NodeID)
		}

		// Down from D wraps to A; Up from A wraps to D; Home -> A; Down skips B -> C; End -> D.
		h.Press(core.KeyDown)
		if h.FocusedNode() != aInfo.NodeID {
			t.Fatalf("Down from D focused %d, want wrap to A %d", h.FocusedNode(), aInfo.NodeID)
		}
		h.Press(core.KeyUp)
		if h.FocusedNode() != dInfo.NodeID {
			t.Fatalf("Up from A focused %d, want wrap to D %d", h.FocusedNode(), dInfo.NodeID)
		}
		h.Press(core.KeyHome)
		if h.FocusedNode() != aInfo.NodeID {
			t.Fatalf("Home focused %d, want A %d", h.FocusedNode(), aInfo.NodeID)
		}
		h.Press(core.KeyDown)
		if h.FocusedNode() != cInfo.NodeID {
			t.Fatalf("Down from A (skipping disabled B) focused %d, want C %d", h.FocusedNode(), cInfo.NodeID)
		}
		h.Press(core.KeyEnd)
		if h.FocusedNode() != dInfo.NodeID {
			t.Fatalf("End focused %d, want D %d", h.FocusedNode(), dInfo.NodeID)
		}
		checkNoHeadlessErrors(t, h)

		// 2. Single enabled header consumes ArrowDown/ArrowUp/Home/End without leaking to outer OnKeyDown.
		outerKeys := 0
		hSingle := dev.NewHeadless(
			core.Div(
				widgets.Accordion(
					widgets.AccordionItem("only", "Only Enabled", nil),
					widgets.AccordionItem("off", "Disabled Sibling", nil).Disabled(true),
				).ID("one").Element(),
			).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
				outerKeys++
				return false
			}),
			dev.WithSize(260, 140),
		)
		defer hSingle.Close()
		onlyInfo, _ := dev.InspectPath(hSingle, "one/only/header")
		hSingle.Focus(onlyInfo.NodeID)
		hSingle.Frame()
		for _, k := range []core.KeyName{core.KeyDown, core.KeyUp, core.KeyHome, core.KeyEnd} {
			hSingle.Press(k)
		}
		if outerKeys != 0 || hSingle.FocusedNode() != onlyInfo.NodeID {
			t.Fatalf("single enabled header leaked nav keys: outerKeys=%d focused=%d", outerKeys, hSingle.FocusedNode())
		}
		checkNoHeadlessErrors(t, hSingle)
	})

	t.Run("panel_and_trailing_keys_not_hijacked", func(t *testing.T) {
		t.Parallel()
		var panelKeys []core.KeyName
		var trailKeys []core.KeyName

		h := dev.NewHeadless(
			widgets.Accordion(
				widgets.AccordionItem("a", "A",
					core.Div(core.Text("Panel Focusable")).ID("panel-input").Focusable(true).
						OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
							panelKeys = append(panelKeys, ev.Key)
							return false
						}),
				).Trailing(
					core.Div(core.Text("Trail Focusable")).ID("trail-input").Focusable(true).
						OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
							trailKeys = append(trailKeys, ev.Key)
							return false
						}),
				),
				widgets.AccordionItem("b", "B", core.Text("Body B")),
			).ID("iso").Expanded("a").Element(),
			dev.WithSize(360, 220),
		)
		defer h.Close()

		panelInfo, _ := dev.InspectPath(h, "iso/a/panel/panel-input")
		h.Focus(panelInfo.NodeID)
		h.Frame()
		for _, k := range []core.KeyName{core.KeyDown, core.KeyUp, core.KeyHome, core.KeyEnd} {
			h.Press(k)
		}
		if h.FocusedNode() != panelInfo.NodeID || len(panelKeys) != 4 {
			t.Fatalf("panel keys hijacked: focused=%d want=%d keys=%v", h.FocusedNode(), panelInfo.NodeID, panelKeys)
		}

		trailInfo, _ := dev.InspectPath(h, "iso/a/trailing/trail-input")
		h.Focus(trailInfo.NodeID)
		h.Frame()
		for _, k := range []core.KeyName{core.KeyDown, core.KeyUp, core.KeyHome, core.KeyEnd} {
			h.Press(k)
		}
		if h.FocusedNode() != trailInfo.NodeID || len(trailKeys) != 4 {
			t.Fatalf("trailing keys hijacked: focused=%d want=%d keys=%v", h.FocusedNode(), trailInfo.NodeID, trailKeys)
		}
		checkNoHeadlessErrors(t, h)
	})
}

func TestAccordionItemChangesPreserveInteraction(t *testing.T) {
	t.Parallel()

	itemsState := core.NewCustomState([]string{"a", "b", "c"}, slices.Equal)
	expanded := core.NewCustomState([]string{"b"}, slices.Equal)
	keepMounted := core.NewState(false)

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			keys := itemsState.Get(cx)
			items := make([]*widgets.AccordionItemElement, len(keys))
			for i, k := range keys {
				items[i] = widgets.AccordionItem(k, "Title "+k, core.Text("Body "+k).ID("body"))
			}
			return widgets.Accordion(items...).
				ID("dyn").
				Multiple(true).
				KeepMounted(keepMounted.Get(cx)).
				Expanded(expanded.Get(cx)...).
				OnChange(func(_ *core.Cx, next []string) {
					expanded.Set(slices.Clone(next))
				}).Element()
		}),
		dev.WithSize(360, 320),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	verifyStep := func(step string) {
		t.Helper()
		checkNoHeadlessErrors(t, h)
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("%s VerifyIncremental: %v", step, err)
		}
	}

	verifyStep("initial")

	// Add item "d".
	itemsState.Set([]string{"a", "b", "c", "d"})
	h.Settle()
	verifyStep("add_item")

	// Delete currently expanded item "b" (exercises Effect pruneHeaderRefs).
	itemsState.Set([]string{"a", "c", "d"})
	h.Settle()
	verifyStep("delete_expanded_item")

	// Reorder items and toggle KeepMounted + expanded state.
	itemsState.Set([]string{"d", "a", "c"})
	keepMounted.Set(true)
	expanded.Set([]string{"a", "d"})
	h.Settle()
	verifyStep("reorder_and_keep_mounted")

	// Keyboard arrow navigation across remaining headers after add/delete/reorder.
	dInfo, err := dev.InspectPath(h, "dyn/d/header")
	if err != nil {
		t.Fatalf("InspectPath(dyn/d/header): %v", err)
	}
	aInfo, _ := dev.InspectPath(h, "dyn/a/header")
	cInfo, _ := dev.InspectPath(h, "dyn/c/header")

	h.Focus(dInfo.NodeID)
	h.Settle()
	h.Press(core.KeyDown)
	if h.FocusedNode() != aInfo.NodeID {
		t.Fatalf("ArrowDown from d focused %d, want a %d", h.FocusedNode(), aInfo.NodeID)
	}
	h.Press(core.KeyDown)
	if h.FocusedNode() != cInfo.NodeID {
		t.Fatalf("ArrowDown from a focused %d, want c %d", h.FocusedNode(), cInfo.NodeID)
	}
	if err := h.ClickPath("dyn/c/header"); err != nil {
		t.Fatalf("ClickPath(dyn/c/header): %v", err)
	}
	if !slices.Equal(expanded.Peek(), []string{"d", "a", "c"}) {
		t.Fatalf("expanded after clicking c = %v, want [d a c]", expanded.Peek())
	}
	verifyStep("post_navigation_and_click")
}
