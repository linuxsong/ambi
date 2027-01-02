package widgets_test

import (
	"image"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func checkNoHeadlessErrors(t *testing.T, h *dev.Headless) {
	t.Helper()
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatalf("unexpected headless errors: %v", errs)
	}
}

func hoverAt(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  pt,
	})
	h.Frame()
}

func pressDownAt(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerDown,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Position:  pt,
	})
	h.Frame()
}

func releaseAt(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerUp,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Position:  pt,
	})
	h.Frame()
}

func weightedMidbandCenterX(img *image.RGBA, r core.Rect) float64 {
	x0 := max(img.Bounds().Min.X, int(math.Floor(float64(r.X))))
	y0 := max(img.Bounds().Min.Y, int(math.Floor(float64(r.Y+r.Height*0.40))))
	x1 := min(img.Bounds().Max.X, int(math.Ceil(float64(r.X+r.Width))))
	y1 := min(img.Bounds().Max.Y, int(math.Ceil(float64(r.Y+r.Height*0.60))))
	var sumW, sumX float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			// Weight darker ink pixels over light canvas background.
			lum := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			ink := 255.0 - lum
			if ink > 12 {
				sumW += ink
				sumX += ink * (float64(x) + 0.5 - float64(r.X))
			}
		}
	}
	if sumW == 0 {
		return -1
	}
	return sumX / sumW
}

func cropInkMaskAndPeakColor(img *image.RGBA, r core.Rect, bg core.ResolvedColor) ([]bool, core.ResolvedColor, int) {
	x0 := max(img.Bounds().Min.X, int(math.Floor(float64(r.X))))
	y0 := max(img.Bounds().Min.Y, int(math.Floor(float64(r.Y))))
	x1 := min(img.Bounds().Max.X, int(math.Ceil(float64(r.X+r.Width))))
	y1 := min(img.Bounds().Max.Y, int(math.Ceil(float64(r.Y+r.Height))))
	bgR := int(math.Round(float64(bg.R) * 255))
	bgG := int(math.Round(float64(bg.G) * 255))
	bgB := int(math.Round(float64(bg.B) * 255))
	mask := make([]bool, 0, max(0, (x1-x0)*(y1-y0)))
	bestDist := 0
	var peak core.ResolvedColor
	inkCount := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			dr := int(c.R) - bgR
			if dr < 0 {
				dr = -dr
			}
			dg := int(c.G) - bgG
			if dg < 0 {
				dg = -dg
			}
			db := int(c.B) - bgB
			if db < 0 {
				db = -db
			}
			dist := dr + dg + db
			isInk := dist > 30
			mask = append(mask, isInk)
			if isInk {
				inkCount++
				if dist > bestDist {
					bestDist = dist
					peak = core.ResolvedColor{
						R: float32(c.R) / 255,
						G: float32(c.G) / 255,
						B: float32(c.B) / 255,
						A: float32(c.A) / 255,
					}
				}
			}
		}
	}
	return mask, peak, inkCount
}

func inkMaskDiffCount(a, b []bool) int {
	n := min(len(a), len(b))
	diff := len(a) - len(b)
	if diff < 0 {
		diff = -diff
	}
	for i := range n {
		if a[i] != b[i] {
			diff++
		}
	}
	return diff
}

func colorDistance(a, b core.ResolvedColor) float64 {
	return math.Abs(float64(a.R-b.R)) + math.Abs(float64(a.G-b.G)) + math.Abs(float64(a.B-b.B))
}

func TestDisclosureControlledToggleAndSemantics(t *testing.T) {
	t.Parallel()

	t.Run("click_enter_space_request_opposite_state", func(t *testing.T) {
		t.Parallel()
		expanded := core.NewState(false)
		applyToggle := false
		var requests []bool

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Disclosure("Advanced Options", expanded.Get(cx)).
					ID("adv").
					Content(core.Text("Body details").ID("body")).
					OnToggle(func(_ *core.Cx, next bool) {
						requests = append(requests, next)
						if applyToggle {
							expanded.Set(next)
						}
					}).Element()
			}),
			dev.WithSize(320, 200),
		)
		defer h.Close()

		titleInfo, err := dev.InspectPath(h, "adv/title")
		if err != nil {
			t.Fatalf("InspectPath(adv/title): %v", err)
		}
		if !slices.Contains(h.FocusOrder(), titleInfo.NodeID) {
			t.Fatalf("adv/title %d missing from FocusOrder %v", titleInfo.NodeID, h.FocusOrder())
		}

		// Exercise HoverFunc and ActiveFunc while verifying cursor and zero jitter on focus.
		boundsBefore := titleInfo.Bounds
		hoverAt(h, titleInfo.Bounds.Center())
		if h.Cursor() != core.CursorPointer {
			t.Fatalf("hovered disclosure title cursor = %v, want CursorPointer", h.Cursor())
		}
		pressDownAt(h, titleInfo.Bounds.Center())
		releaseAt(h, titleInfo.Bounds.Center())
		if !slices.Equal(requests, []bool{true}) {
			t.Fatalf("click requests = %v, want [true]", requests)
		}
		// App did not update state -> disclosure stays collapsed.
		if sem, ok := h.SemanticTree().Find("adv/title"); !ok {
			t.Fatal("adv/title missing from SemanticTree")
		} else if exp, hasExp := sem.Expanded(); !hasExp || exp {
			t.Fatalf("controlled disclosure stayed collapsed check: exp=%v hasExp=%v", exp, hasExp)
		}

		// Focus title and verify FocusRingAuto causes zero bounds jitter.
		h.Focus(titleInfo.NodeID)
		h.Frame()
		focusedInfo, err := dev.InspectPath(h, "adv/title")
		if err != nil {
			t.Fatalf("InspectPath(adv/title) focused: %v", err)
		}
		if focusedInfo.Bounds != boundsBefore {
			t.Fatalf("focus bounds jitter: before=%+v after=%+v", boundsBefore, focusedInfo.Bounds)
		}

		// Capture collapsed chevron pixels before expanding so chevron switch is verified.
		chevCollapsedInfo, err := dev.InspectPath(h, "adv/~canvas[0]")
		if err != nil {
			t.Fatalf("InspectPath(adv/~canvas[0]) collapsed: %v", err)
		}
		collapsedShot, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot collapsed: %v", err)
		}
		bgColor := core.LightTheme().Background.Resolve(core.LightTheme())
		collapsedMask, _, collapsedInk := cropInkMaskAndPeakColor(collapsedShot, chevCollapsedInfo.Bounds, bgColor)
		if collapsedInk == 0 {
			t.Fatal("collapsed disclosure chevron drew zero ink pixels")
		}

		// Enter and Space each request !expanded; once app updates, state flips cleanly.
		applyToggle = true
		requests = nil
		h.Press(core.KeyEnter)
		if !slices.Equal(requests, []bool{true}) || !expanded.Peek() {
			t.Fatalf("KeyEnter toggle mismatch: requests=%v expanded=%v", requests, expanded.Peek())
		}
		if sem, _ := h.SemanticTree().Find("adv/title"); sem.Role() != core.RoleButton {
			t.Fatalf("adv/title role = %q, want RoleButton", sem.Role())
		} else if exp, hasExp := sem.Expanded(); !hasExp || !exp {
			t.Fatalf("expanded state = (%v, %v), want (true, true)", exp, hasExp)
		}
		// Paint expanded chevron (menuChevronDownCanvas) and confirm local pixels actually switched.
		chevExpandedInfo, err := dev.InspectPath(h, "adv/~canvas[0]")
		if err != nil {
			t.Fatalf("InspectPath(adv/~canvas[0]) expanded: %v", err)
		}
		expandedShot, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot expanded: %v", err)
		}
		expandedMask, _, expandedInk := cropInkMaskAndPeakColor(expandedShot, chevExpandedInfo.Bounds, bgColor)
		if expandedInk == 0 {
			t.Fatal("expanded disclosure chevron drew zero ink pixels")
		}
		if diff := inkMaskDiffCount(collapsedMask, expandedMask); diff < 4 {
			t.Fatalf("disclosure chevron pixels did not switch on expand: diff=%d collapsedInk=%d expandedInk=%d",
				diff, collapsedInk, expandedInk)
		}

		h.Press(core.KeySpace)
		if !slices.Equal(requests, []bool{true, false}) || expanded.Peek() {
			t.Fatalf("KeySpace toggle mismatch: requests=%v expanded=%v", requests, expanded.Peek())
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("collapsed_content_omitted_and_single_slot_normalization", func(t *testing.T) {
		t.Parallel()
		expanded := core.NewState(false)
		mode := core.NewState(0) // 0=first, 1=replaced, 2=nil, 3=core.Empty

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				d := widgets.Disclosure("Section", expanded.Get(cx)).ID("sec")
				switch mode.Get(cx) {
				case 0:
					d.Content(widgets.Button("First").ID("child").Element())
				case 1:
					d.Content(widgets.Button("First").ID("old").Element()).
						Content(widgets.Button("Second").ID("child").Element())
				case 2:
					d.Content(widgets.Button("Temp").ID("old").Element()).Content(nil)
				case 3:
					d.Content(core.When(false, core.Text("Empty")))
				case 4:
					d.Content((*core.DivElement)(nil))
				}
				return d.Element()
			}),
			dev.WithSize(320, 200),
		)
		defer h.Close()

		if _, ok := h.SemanticTree().Find("sec/content/child"); ok {
			t.Fatal("collapsed content must not appear in SemanticTree")
		}
		if _, err := dev.InspectPath(h, "sec/content"); err == nil {
			t.Fatal("collapsed content container must not be mounted")
		}

		expanded.Set(true)
		h.Frame()
		if sem, ok := h.SemanticTree().Find("sec/content/child"); !ok || sem.Label() != "First" {
			t.Fatalf("expanded content child = (%q, %v), want First", sem.Label(), ok)
		}
		if _, err := dev.InspectPath(h, "sec/content"); err != nil {
			t.Fatalf("InspectPath(sec/content) expanded: %v", err)
		}

		mode.Set(1)
		h.Frame()
		if sem, ok := h.SemanticTree().Find("sec/content/child"); !ok || sem.Label() != "Second" {
			t.Fatalf("replaced content child = (%q, %v), want Second", sem.Label(), ok)
		}
		if _, ok := h.SemanticTree().Find("sec/content/old"); ok {
			t.Fatal("replaced content must not retain previous element")
		}

		for _, mVal := range []int{2, 3, 4} {
			mode.Set(mVal)
			h.Frame()
			if _, err := dev.InspectPath(h, "sec/content"); err == nil {
				t.Fatalf("mode %d cleared content must not mount empty sec/content container", mVal)
			}
		}
		checkNoHeadlessErrors(t, h)

		// Passing a multi-element Fragment to Content fails deterministically via SingleSlot.
		var caught error
		hErr := dev.NewHeadless(
			core.ErrorBoundary(
				func(*core.Cx) core.Element {
					return widgets.Disclosure("Multi", true).
						Content(core.Fragment(core.Text("A"), core.Text("B"))).Element()
				},
				func(err error, _ func()) core.Element {
					caught = err
					return core.Text("fallback")
				},
			),
			dev.WithSize(200, 100),
		)
		defer hErr.Close()
		if caught == nil || !strings.Contains(caught.Error(), "multi-element control flow") {
			t.Fatalf("multi-element Fragment in Disclosure.Content caught=%v, want multi-element control flow error", caught)
		}
		checkNoHeadlessErrors(t, hErr)
	})

	t.Run("semantic_expand_collapse_label_empty_and_disabled_scope", func(t *testing.T) {
		t.Parallel()
		expanded := core.NewState(false)
		var requests []bool
		selfInnerClicks := 0
		ancInnerClicks := 0
		selfTitleClicks := 0
		ancTitleClicks := 0

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.Disclosure("Main", expanded.Get(cx)).
						ID("main").
						OnToggle(func(_ *core.Cx, next bool) {
							requests = append(requests, next)
							expanded.Set(next)
						}).Element(),
					widgets.Disclosure("Visible Title", false).ID("custom-lbl").Label("Custom Label").Element(),
					widgets.Disclosure("Suppressed Title", false).ID("empty-lbl").Label("").Element(),
					widgets.Disclosure("", false).ID("blank-title").Element(),
					// B1 contract: Disclosure.Disabled(true) disables ONLY the header trigger;
					// expanded Content remains interactive and full opacity (1.0).
					widgets.Disclosure("Self Disabled", true).
						ID("self-dis").
						Disabled(true).
						OnToggle(func(*core.Cx, bool) { selfTitleClicks++ }).
						Content(widgets.Button("Inner Self").ID("inner-btn").
							OnClick(func(*core.Cx) { selfInnerClicks++ }).Element()).
						Element(),
					// Ancestor physical Disabled(true) disables both trigger and Content with
					// independent single-pass 0.5 opacity (no 0.25 compounding).
					core.Div(
						widgets.Disclosure("Ancestor Disabled", true).
							ID("anc-dis").
							OnToggle(func(*core.Cx, bool) { ancTitleClicks++ }).
							Content(widgets.Button("Inner Anc").ID("inner-btn").
								OnClick(func(*core.Cx) { ancInnerClicks++ }).Element()).
							Element(),
					).Disabled(true),
				)
			}),
			dev.WithSize(360, 420),
		)
		defer h.Close()

		// Semantic expand/collapse + idempotency.
		if !h.PerformAction("main/title", "collapse", "") {
			t.Fatal("idempotent collapse on collapsed disclosure returned false")
		}
		if len(requests) != 0 {
			t.Fatalf("idempotent collapse must not call OnToggle, got %v", requests)
		}
		if !h.PerformAction("main/title", "expand", "") {
			t.Fatal("expand action returned false")
		}
		if !slices.Equal(requests, []bool{true}) || !expanded.Peek() {
			t.Fatalf("expand action mismatch: requests=%v expanded=%v", requests, expanded.Peek())
		}
		if !h.PerformAction("main/title", "expand", "") {
			t.Fatal("idempotent expand on expanded disclosure returned false")
		}
		if !slices.Equal(requests, []bool{true}) {
			t.Fatalf("idempotent expand must not call OnToggle, got %v", requests)
		}
		if !h.PerformAction("main/title", "collapse", "") {
			t.Fatal("collapse action returned false")
		}
		if !slices.Equal(requests, []bool{true, false}) || expanded.Peek() {
			t.Fatalf("collapse action mismatch: requests=%v expanded=%v", requests, expanded.Peek())
		}

		// Label override, empty suppression, blank title, and no-OnToggle actions.
		if sem, ok := h.SemanticTree().Find("custom-lbl/title"); !ok || sem.Label() != "Custom Label" {
			t.Fatalf("custom label = (%q, %v), want Custom Label", sem.Label(), ok)
		} else if sem.HasAction("activate") || sem.HasAction("expand") || sem.HasAction("collapse") {
			t.Fatalf("disclosure without OnToggle must not expose activate/expand/collapse")
		}
		if sem, ok := h.SemanticTree().Find("empty-lbl/title"); !ok || sem.Label() != "" {
			t.Fatalf("explicit Label(\"\") got (%q, %v), want empty", sem.Label(), ok)
		}
		if sem, ok := h.SemanticTree().Find("blank-title/title"); !ok || sem.Label() != "" {
			t.Fatalf("blank title got (%q, %v), want empty", sem.Label(), ok)
		}
		if err := h.ClickPath("custom-lbl/title"); err != nil {
			t.Fatalf("ClickPath(custom-lbl/title) without OnToggle: %v", err)
		}

		// B1: Disclosure.Disabled(true) disables ONLY trigger; expanded Content stays enabled & opacity 1.0.
		focusOrder := h.FocusOrder()
		selfTitleSem, ok := h.SemanticTree().Find("self-dis/title")
		if !ok || !selfTitleSem.Disabled() || selfTitleSem.HasAction("activate") || selfTitleSem.HasAction("expand") || selfTitleSem.HasAction("collapse") {
			t.Fatalf("self-dis/title sem mismatch: ok=%v dis=%v act=%v exp=%v col=%v",
				ok, selfTitleSem.Disabled(), selfTitleSem.HasAction("activate"), selfTitleSem.HasAction("expand"), selfTitleSem.HasAction("collapse"))
		}
		selfTitleInfo, err := dev.InspectPath(h, "self-dis/title")
		if err != nil {
			t.Fatalf("InspectPath(self-dis/title): %v", err)
		}
		if slices.Contains(focusOrder, selfTitleInfo.NodeID) {
			t.Fatal("disabled disclosure title must not appear in FocusOrder")
		}
		if math.Abs(float64(selfTitleInfo.Style.EffectiveOpacity-0.5)) > 0.01 {
			t.Fatalf("self-dis/title EffectiveOpacity = %v, want 0.5", selfTitleInfo.Style.EffectiveOpacity)
		}
		hoverAt(h, selfTitleInfo.Bounds.Center())
		if h.Cursor() != core.CursorDefault {
			t.Fatalf("self-dis/title hover cursor = %v, want CursorDefault", h.Cursor())
		}
		h.ClickAt(selfTitleInfo.Bounds.Center())
		if selfTitleClicks != 0 {
			t.Fatalf("self-dis/title fired click while disabled: %d", selfTitleClicks)
		}

		selfInnerSem, ok := h.SemanticTree().Find("self-dis/content/inner-btn")
		if !ok || selfInnerSem.Disabled() {
			t.Fatalf("self-dis expanded inner button must remain enabled: ok=%v dis=%v", ok, selfInnerSem.Disabled())
		}
		selfInnerInfo, err := dev.InspectPath(h, "self-dis/content/inner-btn")
		if err != nil {
			t.Fatalf("InspectPath(self-dis/content/inner-btn): %v", err)
		}
		if !slices.Contains(focusOrder, selfInnerInfo.NodeID) {
			t.Fatal("self-dis expanded inner button must remain in FocusOrder")
		}
		if math.Abs(float64(selfInnerInfo.Style.EffectiveOpacity-1.0)) > 0.01 {
			t.Fatalf("self-dis expanded inner button EffectiveOpacity = %v, want 1.0", selfInnerInfo.Style.EffectiveOpacity)
		}
		if err := h.ClickPath("self-dis/content/inner-btn"); err != nil {
			t.Fatalf("ClickPath(self-dis/content/inner-btn): %v", err)
		}
		if selfInnerClicks != 1 {
			t.Fatalf("selfInnerClicks = %d, want 1", selfInnerClicks)
		}

		// Ancestor physical Disabled(true): both title and expanded Content are disabled,
		// excluded from FocusOrder, non-clickable, CursorDefault, and single-pass 0.5 opacity (no 0.25).
		if ancTitleSem, ok := h.SemanticTree().Find("anc-dis/title"); !ok ||
			ancTitleSem.HasAction("activate") || ancTitleSem.HasAction("expand") || ancTitleSem.HasAction("collapse") {
			t.Fatalf("ancestor-disabled disclosure title leaked actions: ok=%v act=%v exp=%v col=%v",
				ok, ancTitleSem.HasAction("activate"), ancTitleSem.HasAction("expand"), ancTitleSem.HasAction("collapse"))
		}
		for _, path := range []string{"anc-dis/title", "anc-dis/content/inner-btn"} {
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
		if ancTitleClicks != 0 || ancInnerClicks != 0 {
			t.Fatalf("ancestor-disabled disclosure fired clicks: title=%d inner=%d", ancTitleClicks, ancInnerClicks)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("narrow_width_title_truncation_without_overflow", func(t *testing.T) {
		t.Parallel()
		const maxW float32 = 140
		h := dev.NewHeadless(
			core.Div(
				widgets.Disclosure("An extraordinarily long disclosure section title that must truncate cleanly", false).
					ID("narrow").Element(),
			).Style(core.NewStyle().Column().Width(maxW).Build()),
			dev.WithSize(240, 120),
		)
		defer h.Close()

		titleInfo, err := dev.InspectPath(h, "narrow/title")
		if err != nil {
			t.Fatalf("InspectPath(narrow/title): %v", err)
		}
		if titleInfo.Bounds.Width > maxW+0.5 {
			t.Fatalf("narrow/title width = %v exceeds container %v", titleInfo.Bounds.Width, maxW)
		}
		textInfo, err := dev.InspectPath(h, "narrow/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(narrow/~text[0]): %v", err)
		}
		if textInfo.Bounds.X+textInfo.Bounds.Width > titleInfo.Bounds.X+titleInfo.Bounds.Width+0.5 {
			t.Fatalf("title text overflows header button: text=%+v btn=%+v", textInfo.Bounds, titleInfo.Bounds)
		}
		if textInfo.Text == nil || textInfo.Text.Lines != 1 || !textInfo.Text.Truncated {
			t.Fatalf("title text truncation mismatch: got %+v, want Lines==1 && Truncated", textInfo.Text)
		}
		checkNoHeadlessErrors(t, h)
	})

	t.Run("control_size_rtl_identity_and_builder_freeze", func(t *testing.T) {
		t.Parallel()
		// 1. ControlSize height progression: Compact < Regular < Large.
		hSizes := dev.NewHeadless(
			core.Column(
				core.WithControlSize(core.ControlSizeCompact, widgets.Disclosure("C", false).ID("sz-c").Element()),
				core.WithControlSize(core.ControlSizeRegular, widgets.Disclosure("R", false).ID("sz-r").Element()),
				core.WithControlSize(core.ControlSizeLarge, widgets.Disclosure("L", false).ID("sz-l").Element()),
			),
			dev.WithSize(240, 200),
		)
		defer hSizes.Close()
		cInfo, _ := dev.InspectPath(hSizes, "sz-c/title")
		rInfo, _ := dev.InspectPath(hSizes, "sz-r/title")
		lInfo, _ := dev.InspectPath(hSizes, "sz-l/title")
		if !(cInfo.Bounds.Height < rInfo.Bounds.Height && rInfo.Bounds.Height < lInfo.Bounds.Height) {
			t.Fatalf("ControlSize heights not strictly monotonic: compact=%v regular=%v large=%v",
				cInfo.Bounds.Height, rInfo.Bounds.Height, lInfo.Bounds.Height)
		}
		checkNoHeadlessErrors(t, hSizes)

		// 2. RTL collapsed chevron mirrors horizontally relative to LTR and sits at the start (right) edge.
		measureChevron := func(dir core.LayoutDirection) (tipX float64, width float32, chevX, textX float32) {
			hDir := dev.NewHeadless(
				core.Div(
					widgets.Disclosure("Dir", false).ID("dir-d").Element(),
				).Style(core.NewStyle().Background(core.White).Padding(8).Build()),
				dev.WithSize(160, 80),
				dev.WithDirection(dir),
			)
			defer hDir.Close()
			canvasInfo, err := dev.InspectPath(hDir, "dir-d/~canvas[0]")
			if err != nil {
				t.Fatalf("InspectPath(dir-d/~canvas[0]) dir=%v: %v", dir, err)
			}
			textInfo, err := dev.InspectPath(hDir, "dir-d/~text[0]")
			if err != nil {
				t.Fatalf("InspectPath(dir-d/~text[0]) dir=%v: %v", dir, err)
			}
			img, err := hDir.Screenshot()
			if err != nil {
				t.Fatalf("Screenshot dir=%v: %v", dir, err)
			}
			checkNoHeadlessErrors(t, hDir)
			return weightedMidbandCenterX(img, canvasInfo.Bounds), canvasInfo.Bounds.Width, canvasInfo.Bounds.X, textInfo.Bounds.X
		}
		ltrTip, width, ltrChevX, ltrTextX := measureChevron(core.LayoutDirectionLeftToRight)
		rtlTip, _, rtlChevX, rtlTextX := measureChevron(core.LayoutDirectionRightToLeft)
		if !(ltrChevX < ltrTextX && rtlChevX > rtlTextX) {
			t.Fatalf("LTR/RTL chevron layout order mismatch: ltr=(%v,%v) rtl=(%v,%v)", ltrChevX, ltrTextX, rtlChevX, rtlTextX)
		}
		if ltrTip <= float64(width)*0.55 || rtlTip >= float64(width)*0.45 {
			t.Fatalf("RTL chevron apex did not mirror horizontally: ltrTip=%v rtlTip=%v width=%v", ltrTip, rtlTip, width)
		}

		// 3. Identity shell, anonymous sibling coexistence, builder freeze isolation, and nil safety.
		var nilDisc *widgets.DisclosureElement
		if nilDisc.OnToggle(func(*core.Cx, bool) {}).Content(core.Text("x")).Disabled(true).
			Label("l").Style(core.NewStyle().Build()).Paint(core.PaintBindings{}).
			Ref(core.NewRef()).Private().ID("id").ScopeID("s").Key("k").
			GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil DisclosureElement chain must remain nil and return nil Element")
		}

		rootRef := core.NewRef()
		gk := core.NewGlobalKey()
		builder := widgets.Disclosure("Frozen", true).
			ID("frz").ScopeID("sc").Key("k1").GlobalKey(gk).
			Ref(rootRef).Private().
			Paint(core.PaintBindings{}).
			Style(core.NewStyle().Padding(2).Build()).
			Content(core.Text("Original").ID("inner"))
		frozenEl := builder.Element()
		// Mutate original builder after freezing; snapshot must stay unchanged.
		builder.Disabled(true).Label("Mutated").Content(core.Text("MutatedBody").ID("mut"))

		hIdent := dev.NewHeadless(
			core.Column(
				frozenEl,
				widgets.Disclosure("Anon A", true).Content(core.Text("A")).Element(),
				widgets.Disclosure("Anon B", true).Content(core.Text("B")).Element(),
			),
			dev.WithSize(320, 240),
		)
		defer hIdent.Close()

		if !rootRef.NodeID().Valid() {
			t.Fatal("rootRef must bind to frozen Disclosure root")
		}
		rootInfo, err := dev.InspectPath(hIdent, "sc/frz")
		if err != nil {
			t.Fatalf("InspectPath(sc/frz): %v", err)
		}
		if !rootInfo.Private {
			t.Fatal("Private() must propagate to sc/frz")
		}
		titleSem, ok := hIdent.SemanticTree().Find("sc/frz/title")
		if !ok || titleSem.Label() != "Frozen" || titleSem.Disabled() {
			t.Fatalf("builder freeze isolation violated: ok=%v label=%q dis=%v", ok, titleSem.Label(), titleSem.Disabled())
		}
		if _, ok := hIdent.SemanticTree().Find("sc/frz/content/inner"); !ok {
			t.Fatal("frozen content child sc/frz/content/inner missing")
		}
		if _, ok := hIdent.SemanticTree().Find("sc/frz/content/mut"); ok {
			t.Fatal("post-freeze Content mutation leaked into frozen element")
		}
		checkNoHeadlessErrors(t, hIdent)
	})
}
