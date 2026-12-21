package ui

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestDateRangeFieldSegmentedDraftsAndValidation(t *testing.T) {
	inRangeModes(t, 640, 420, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var value DateRange
		var changes []DateRange
		view := newView(func(*Cx) Element {
			return Div().Column().Gap(8).Child(
				Field("Travel dates", DateRangeField("dr", value).
					Locale(Locale{RegionalFormat: "en-US"}).
					Min(DateOf(2026, time.January, 1)).Max(DateOf(2026, time.December, 31)).
					Unavailable(func(d Date) bool { return d == DateOf(2026, time.May, 7) }).
					OnChange(func(_ *Cx, r DateRange) {
						value = r
						changes = append(changes, r)
					})).Required().Description("Select trip start and end"),
				Button("after", "After"),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		root := h.Find("dr")
		if root == nil || root.Role != string(RoleDateRangeField) || root.Value != "" ||
			root.ValueText != "Start date – End date" || !root.Required || root.Label != "Travel dates" ||
			root.Description != "Select trip start and end" {
			t.Fatalf("empty DateRangeField semantic = %+v", root)
		}
		// Placeholder element should be mounted while empty and unfocused.
		if presentedNode(h, "dr/placeholder") == nil {
			t.Fatal("expected empty-state placeholder node to be visible")
		}

		// Focusing start/month hides the range placeholder and exposes segments.
		h.Focus("dr/start/month")
		if presentedNode(h, "dr/placeholder") != nil {
			t.Fatal("placeholder should hide while a segment is focused")
		}

		// Enter start = 2026-05-10; cross into end without error while still inside field.
		h.Type("05")
		h.Type("10")
		h.Type("2026")
		if h.Focused() != "dr/end/month" {
			t.Fatalf("expected auto-advance across start->end, got focus=%q", h.Focused())
		}
		if len(changes) != 0 || h.Find("dr").Invalid {
			t.Fatalf("partial range inside field should not commit or mark invalid: changes=%v node=%+v", changes, h.Find("dr"))
		}

		// Enter end = 2026-05-05 (Start > End!): does not commit or alter user's typed digits;
		// leaving the field marks Invalid = true.
		h.Type("05")
		h.Type("05")
		h.Type("2026")
		if len(changes) != 0 {
			t.Fatalf("reversed range unexpectedly committed: %v", changes)
		}
		h.Focus("after")
		if n := h.Find("dr"); n == nil || !n.Invalid || n.Value != "" {
			t.Fatalf("blurred Start > End should mark Invalid without committing: %+v", n)
		}
		if shown, _, _ := h.FieldText("dr/end/day"); shown != "5" {
			t.Fatalf("user's end day should not be silently altered, got %q", shown)
		}

		// Fix end day to 20 -> commits [2026-05-10, 2026-05-20] and clears Invalid.
		h.Focus("dr/end/day")
		must(t, h.Press("delete"))
		h.Type("20")
		want1 := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 20))
		if !slices.Equal(changes, []DateRange{want1}) || h.Find("dr").Invalid || h.Find("dr").Value != "2026-05-10/2026-05-20" {
			t.Fatalf("fixed range commit: changes=%v node=%+v", changes, h.Find("dr"))
		}

		// Paste ISO range across unavailable day (May 7) -> marks Invalid and preserves committed value.
		h.Focus("dr/start/month")
		h.SetClipboardData(TextPackage("2026-05-05/2026-05-10"))
		must(t, h.Press("mod-v"))
		if n := h.Find("dr"); n == nil || !n.Invalid || n.Value != "2026-05-10/2026-05-20" {
			t.Fatalf("paste across unavailable day = %+v", n)
		}

		// Paste valid ISO range -> updates both start & end and commits.
		h.SetClipboardData(TextPackage("2026-06-01/2026-06-05"))
		must(t, h.Press("mod-v"))
		want2 := DateRangeOf(DateOf(2026, time.June, 1), DateOf(2026, time.June, 5))
		if n := h.Find("dr"); n == nil || n.Invalid || n.Value != "2026-06-01/2026-06-05" || value != want2 {
			t.Fatalf("valid range paste = %+v, value=%v", n, value)
		}

		// Cross-group backspace / left navigation from end back to start.
		h.Focus("dr/end/month")
		must(t, h.Press("left"))
		if got := h.Focused(); got != "dr/start/year" {
			t.Fatalf("Left from end/month focus = %q, want dr/start/year", got)
		}

		// Clearing all segments manually clears committed range.
		for _, id := range []string{"dr/start/month", "dr/start/day", "dr/start/year", "dr/end/month", "dr/end/day", "dr/end/year"} {
			h.Focus(id)
			must(t, h.Press("delete"))
		}
		if n := h.Find("dr"); n == nil || n.Invalid || n.Value != "" || !value.IsZero() {
			t.Fatalf("all-cleared range = %+v, value=%v", n, value)
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldCalendarButtonBlur(t *testing.T) {
	inRangeModes(t, 760, 520, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		value := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 20))
		h := headless(t, newView(func(*Cx) Element {
			return Div().Column().Child(
				DateRangeField("dr", value).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(*Cx, DateRange) { t.Error("reversed range committed") }),
				Button("after", "After"),
			)
		}))
		h.Focus("dr/end/year")
		h.Type("20")
		must(t, h.Press("tab"))
		if h.Focused() != "dr/choose-range" || h.Find("dr").Invalid {
			t.Fatalf("internal focus: %q, field=%+v", h.Focused(), h.Find("dr"))
		}
		must(t, h.Press("tab"))
		if n := h.Find("dr"); h.Focused() != "after" || !n.Invalid || n.Value != value.String() {
			t.Fatalf("reversed range on blur: %+v", n)
		}
		h.Focus("dr/end/year")
		h.Type("2025")
		if h.Find("dr/end/year").Value != "2025" || h.Find("dr").Invalid {
			t.Fatalf("year entry did not restart: %+v", h.Find("dr"))
		}
		must(t, h.Press("alt-down"))
		if h.Find("dr/popover") == nil || h.Find("dr").Invalid {
			t.Fatalf("popup changed the draft: %+v", h.Find("dr"))
		}
		h.Focus("after")
		if n := h.Find("dr"); !n.Invalid || n.Value != value.String() || h.Find("dr/end/year").Value != "2025" {
			t.Fatalf("reversed range leaving popup: %+v", n)
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldPopoverTwoStepEscapeAndFocusReturn(t *testing.T) {
	inRangeModes(t, 760, 520, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		value := DateRangeOf(DateOf(2026, time.March, 5), DateOf(2026, time.March, 10))
		var changes []DateRange
		clearable := true
		showBtn := true
		view := newView(func(*Cx) Element {
			return Div().Column().AlignItems(Start).Padding(12).Gap(8).Child(
				DateRangeField("dr", value).
					Width(260).
					Locale(Locale{RegionalFormat: "en-US"}).
					Placeholder("Pick period").
					Clearable(clearable).
					CalendarButton(showBtn).
					OnChange(func(_ *Cx, r DateRange) {
						value = r
						changes = append(changes, r)
					}),
				Button("after", "After"),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		// Open popup via Alt+Down from dr/start/month.
		h.Focus("dr/start/month")
		must(t, h.Press("alt-down"))
		pop := h.Find("dr/popover")
		if pop == nil || pop.Role != string(RoleDialog) {
			t.Fatalf("popover missing: %+v", pop)
		}
		if n := h.Find("dr"); n == nil || n.Expanded == nil || !*n.Expanded || n.HasPopup != "dialog" {
			t.Fatalf("expanded root semantics = %+v", n)
		}
		// Even though field width is 260px, popup calendar in 760px window stays 2 months!
		if h.Find("dr/popover/calendar/grid") == nil || h.Find("dr/popover/calendar/grid-1") == nil {
			t.Fatalf("popup calendar should stay 2 months in 760px window")
		}
		if got := h.Focused(); got != "dr/popover/calendar/grid/2026-03-05" {
			t.Fatalf("popup opening focus = %q", got)
		}

		// Two-step Escape: pick anchor with Enter, first Escape cancels anchor (popup stays open),
		// second Escape dismisses popup and restores focus to dr/start/month!
		must(t, h.Press("right")) // 2026-03-06
		must(t, h.Press("enter")) // anchor = 2026-03-06
		if len(changes) != 0 || h.Find("dr/popover") == nil {
			t.Fatal("picking 1st day in popup should keep popup open without OnChange")
		}
		must(t, h.Press("escape")) // 1st Escape: cancel anchor, keep popup open
		if h.Find("dr/popover") == nil || len(changes) != 0 {
			t.Fatalf("first Escape closed popup instead of canceling anchor: pop=%v", h.Find("dr/popover"))
		}
		must(t, h.Press("escape")) // 2nd Escape: dismiss popup & return focus to dr/start/month
		if h.Find("dr/popover") != nil || h.Focused() != "dr/start/month" || len(changes) != 0 {
			t.Fatalf("second Escape failed: pop=%v focus=%q changes=%v", h.Find("dr/popover"), h.Focused(), changes)
		}

		// Re-open via choose-range button, select across months, auto-closes and syncs segments.
		must(t, h.Click("dr/choose-range"))
		must(t, h.Click("dr/popover/calendar/grid/2026-03-28"))
		must(t, h.Click("dr/popover/calendar/grid-1/2026-04-03"))
		want := DateRangeOf(DateOf(2026, time.March, 28), DateOf(2026, time.April, 3))
		if h.Find("dr/popover") != nil || value != want || !slices.Equal(changes, []DateRange{want}) ||
			h.Find("dr").Value != "2026-03-28/2026-04-03" {
			t.Fatalf("popup two-click selection failed: pop=%v value=%v sem=%+v", h.Find("dr/popover"), value, h.Find("dr"))
		}

		// Clearable button resets range to zero and displays custom placeholder.
		must(t, h.Click("dr/clear"))
		if !value.IsZero() || h.Find("dr").Value != "" || h.Find("dr").ValueText != "Pick period" {
			t.Fatalf("clear button failed: value=%v sem=%+v", value, h.Find("dr"))
		}

		// Narrow window (360px) forces popup RangeCalendar to adapt down to 1 month.
		h.Resize(360, 520, 1)
		must(t, h.Click("dr/choose-range"))
		if h.Find("dr/popover/calendar/grid") == nil || h.Find("dr/popover/calendar/grid-1") != nil {
			t.Fatalf("narrow window popup should fall back to 1 month: grid=%v grid-1=%v",
				h.Find("dr/popover/calendar/grid") != nil, h.Find("dr/popover/calendar/grid-1") != nil)
		}
		must(t, h.Press("escape"))

		// CalendarButton(false) hides button.
		update(h, view, func() { showBtn = false; clearable = false })
		if h.Find("dr/choose-range") != nil || h.Find("dr/clear") != nil {
			t.Fatal("CalendarButton(false)/Clearable(false) buttons should be hidden")
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldPresetsResponsiveAndAgent(t *testing.T) {
	inRangeModes(t, 760, 520, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		p1 := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 7))
		p2 := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 31))
		pBlocked := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 20))
		value := p1
		readOnly, disabled := false, false
		view := newView(func(*Cx) Element {
			return Column(
				DateRangeField("dr", value).
					Locale(Locale{RegionalFormat: "en-US"}).
					Min(DateOf(2026, time.May, 1)).Max(DateOf(2026, time.June, 30)).
					Unavailable(func(d Date) bool { return d == DateOf(2026, time.May, 15) }).
					Presets(
						DateRangePreset{Label: "First week", Range: p1},
						DateRangePreset{Label: "Full May", Range: p2},
						DateRangePreset{Label: "Blocked span", Range: pBlocked},
					).
					ReadOnly(readOnly).
					Disabled(disabled).
					OnChange(func(_ *Cx, r DateRange) { value = r }),
				Div().ID("priv").Private().Child(
					DateRangeField("secret", value).Locale(Locale{RegionalFormat: "en-US"}).
						OnChange(func(_ *Cx, r DateRange) { value = r }),
				),
			)
		})
		h := headless(t, view)
		noErrors(t, h)

		// Wide window: presets rail sits beside RangeCalendar (Row).
		must(t, h.Click("dr/choose-range"))
		pGroup := presentedNode(h, "dr/popover/preset")
		cNode := presentedNode(h, "dr/popover/calendar")
		if pGroup == nil || cNode == nil || pGroup.bounds.X >= cNode.bounds.X {
			t.Fatalf("wide popup presets should sit to the left of calendar: preset=%+v cal=%+v", pGroup, cNode)
		}
		if n := h.Find("dr/popover/preset/0"); n == nil || !n.Selected {
			t.Fatalf("matching preset should be Selected: %+v", n)
		}
		if n := h.Find("dr/popover/preset/2"); n == nil || !n.Disabled {
			t.Fatalf("preset spanning unavailable day should be Disabled: %+v", n)
		}
		must(t, h.Press("escape"))

		// Medium narrow window (520px): presets wrap on top of 2-month calendar!
		h.Resize(520, 520, 1)
		must(t, h.Click("dr/choose-range"))
		pGroup = presentedNode(h, "dr/popover/preset")
		cNode = presentedNode(h, "dr/popover/calendar")
		if pGroup == nil || cNode == nil || pGroup.bounds.Y >= cNode.bounds.Y {
			t.Fatalf("520px popup presets should stack above calendar: preset=%+v cal=%+v", pGroup, cNode)
		}
		if h.Find("dr/popover/calendar/grid-1") == nil {
			t.Fatal("520px popup should still keep 2 months when presets stack on top")
		}
		must(t, h.Press("escape"))

		// Agent set_value checks.
		h.Resize(760, 520, 1)
		read := hello(t, h, agent.CapInteract)
		write := hello(t, h, agent.CapMutate)
		set := func(c *agent.Client, id, raw string) error {
			_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: json.RawMessage(raw)})
			return err
		}
		agentCode(t, set(read, "dr", `"2026-06-01/2026-06-10"`), agent.ErrDenied)
		for _, bad := range []string{
			`"2026-06-10/2026-06-01"`, // reversed
			`"2026-05-10/2026-05-20"`, // spans unavailable May 15
			`"2026-04-01/2026-05-05"`, // before Min
			`"2026-06-01"`,            // single date
			`null`,
		} {
			agentCode(t, set(write, "dr", bad), agent.ErrBadRequest)
		}
		if value != p1 {
			t.Fatalf("rejected Agent set_value mutated value: %v", value)
		}
		must(t, set(write, "dr", `"2026-06-01/2026-06-10"`))
		want := DateRangeOf(DateOf(2026, time.June, 1), DateOf(2026, time.June, 10))
		if value != want || h.Find("dr").Value != "2026-06-01/2026-06-10" {
			t.Fatalf("Agent set_value failed: value=%v node=%+v", value, h.Find("dr"))
		}
		// Segment-level step via AXAction.
		h.do(func() { (*platformHandler)(h.w).AXAction("dr/end/day", "increment") })
		if value != DateRangeOf(DateOf(2026, time.June, 1), DateOf(2026, time.June, 11)) {
			t.Fatalf("segment AXAction increment failed: value=%v", value)
		}
		// Clear via set_value("").
		must(t, set(write, "dr", `""`))
		if !value.IsZero() || h.Find("dr").Value != "" {
			t.Fatalf("Agent clear failed: value=%v", value)
		}

		// Privacy redaction on Private() DateRangeField.
		h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
		must(t, set(write, "priv/secret", `"2026-06-02/2026-06-08"`))
		obsLow, err := write.Observe(agent.ObserveParams{})
		must(t, err)
		if secLow := obsLow.Tree.Find("priv/secret"); secLow == nil || !secLow.Private || secLow.Value != "" || secLow.ValueText != "" {
			t.Fatalf("low-cap agent saw private DateRangeField value: %+v", secLow)
		}
		obsSens, err := hello(t, h, agent.CapSensitive).Observe(agent.ObserveParams{})
		must(t, err)
		if secHigh := obsSens.Tree.Find("priv/secret"); secHigh == nil || secHigh.Value != "2026-06-02/2026-06-08" {
			t.Fatalf("sensitive agent missing DateRangeField value: %+v", secHigh)
		}

		// ReadOnly & Disabled semantics.
		update(h, view, func() { readOnly = true })
		if ro := h.Find("dr"); ro == nil || !ro.ReadOnly || slices.Contains(ro.Actions, agent.OpSetValue) || h.Find("dr/choose-range") != nil {
			t.Fatalf("readOnly DateRangeField semantics = %+v", ro)
		}
		agentCode(t, set(write, "dr", strconv.Quote("2026-06-01/2026-06-05")), agent.ErrBadRequest)

		update(h, view, func() { readOnly = false; disabled = true })
		if dis := h.Find("dr"); dis == nil || !dis.Disabled {
			t.Fatalf("disabled DateRangeField semantics = %+v", dis)
		}
		agentCode(t, set(write, "dr", strconv.Quote("2026-06-01/2026-06-05")), agent.ErrDisabled)
		noErrors(t, h)
	})
}

func TestDateRangeFieldPresetClick(t *testing.T) {
	inRangeModes(t, 760, 520, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		p1 := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 7))
		p2 := DateRangeOf(DateOf(2026, time.May, 10), DateOf(2026, time.May, 17))
		var value DateRange
		view := newView(func(*Cx) Element {
			return DateRangeField("dr", value).
				Locale(Locale{RegionalFormat: "en-US"}).
				Presets(
					DateRangePreset{Label: "Week 1", Range: p1},
					DateRangePreset{Label: "Week 2", Range: p2},
				).
				OnChange(func(_ *Cx, r DateRange) { value = r })
		})
		h := headless(t, view)
		must(t, h.Click("dr/choose-range"))
		must(t, h.Click("dr/popover/preset/1"))
		if value != p2 || h.Find("dr/popover") != nil || h.Find("dr").Value != "2026-05-10/2026-05-17" {
			t.Fatalf("preset click failed: value=%v pop=%v sem=%+v", value, h.Find("dr/popover"), h.Find("dr"))
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldInvalidBorder(t *testing.T) {
	val := DateRangeOf(DateOf(2026, time.May, 5), DateOf(2026, time.May, 10))
	customBorder := Color{R: 0.2, G: 0.6, B: 0.4, A: 1}
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().Padding(10).Gap(8).Child(
			DateRangeField("dr-inv", val).Locale(Locale{RegionalFormat: "en-US"}).Invalid(true),
			DateRangeField("dr-ov", val).Locale(Locale{RegionalFormat: "en-US"}).Invalid(true).BorderColor(customBorder),
			DateRangeField("dr-auto", val).Locale(Locale{RegionalFormat: "en-US"}).
				OnChange(func(_ *Cx, r DateRange) { val = r }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var th *Theme
	h.do(func() { th = h.w.app.theme })
	dangerSC := toSceneColor(th.Danger, 1)
	accentSC := toSceneColor(th.Accent, 1)
	customSC := toSceneColor(customBorder, 1)

	assertNodeBorderQuad := func(id string, want, forbid scene.Color) {
		t.Helper()
		var nBounds Rect
		var scale float32
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing node %q", id)
			}
			nBounds = n.bounds
			scale = h.w.presented.scale
		})
		wantRect := scene.Rect{
			X: nBounds.X * scale, Y: nBounds.Y * scale,
			W: nBounds.Width * scale, H: nBounds.Height * scale,
		}
		foundWant := false
		for _, q := range quadsIn(h, id) {
			if q.Bounds != wantRect || q.BorderWidth == 0 {
				continue
			}
			if q.BorderColor == forbid {
				t.Fatalf("%s unexpectedly drew forbidden border color %+v (quad=%+v)", id, forbid, q)
			}
			if q.BorderColor == want {
				foundWant = true
			}
		}
		if !foundWant {
			t.Fatalf("%s did not draw expected border quad %+v at %+v", id, want, wantRect)
		}
	}

	assertNodeBorderQuad("root/dr-inv", dangerSC, accentSC)
	// Focusing a segment inside an invalid DateRangeField must preserve th.Danger border.
	h.Focus("root/dr-inv/start/month")
	assertNodeBorderQuad("root/dr-inv", dangerSC, accentSC)

	// Explicit .BorderColor must override invalid default border.
	assertNodeBorderQuad("root/dr-ov", customSC, dangerSC)

	// Internal draft validation error (Start > End) triggers danger border on blur and clears once corrected.
	h.Focus("root/dr-auto/start/day")
	h.Type("20") // 2026-05-20 > 2026-05-10
	h.Focus("root/dr-ov/start/month")
	if autoSem := h.Find("root/dr-auto"); autoSem == nil || !autoSem.Invalid {
		t.Fatalf("dr-auto should become invalid on Start > End blur: %+v", autoSem)
	}
	assertNodeBorderQuad("root/dr-auto", dangerSC, accentSC)

	h.Focus("root/dr-auto/start/day")
	h.Type("08") // 2026-05-08 <= 2026-05-10 commits and clears invalid
	if autoSem := h.Find("root/dr-auto"); autoSem == nil || autoSem.Invalid {
		t.Fatalf("dr-auto should clear invalid after valid commit: %+v", autoSem)
	}
	noErrors(t, h)
}

func TestDateRangeFieldEmptySeparatorHiddenAndRevealedOnFocus(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().Column().Gap(8).Child(
			DateRangeField("dr", DateRange{}).Locale(Locale{RegionalFormat: "en-US"}),
			Button("other", "Other"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	collectSepTexts := func() []*node {
		var seps []*node
		h.do(func() {
			start := h.w.presented.byID.get("dr/start")
			end := h.w.presented.byID.get("dr/end")
			dr := h.w.presented.byID.get("dr")
			if start == nil || end == nil || dr == nil {
				t.Fatalf("missing range field nodes: dr=%v start=%v end=%v", dr, start, end)
			}
			for _, group := range []*node{start, end} {
				for _, c := range group.children {
					if c.id == "" && len(c.children) == 1 && c.children[0].kind == kindText {
						seps = append(seps, c.children[0])
					}
				}
			}
			// Middle separator sits directly inside segmentsBox (dr.children[0]).
			if len(dr.children) > 0 {
				for _, c := range dr.children[0].children {
					if c.id == "" && len(c.children) == 1 && c.children[0].kind == kindText {
						seps = append(seps, c.children[0])
					}
				}
			}
		})
		return seps
	}

	seps := collectSepTexts()
	if len(seps) != 5 {
		t.Fatalf("expected 5 separator text nodes (4 slashes + 1 en-dash), got %d", len(seps))
	}
	if h.Find("dr/placeholder") == nil && presentedNode(h, "dr/placeholder") == nil {
		t.Fatal("empty unfocused DateRangeField should present dr/placeholder")
	}
	for i, s := range seps {
		if s.style.set[0]&sTextColor == 0 || s.style.textColor != Transparent {
			t.Fatalf("empty separator %d should be Transparent, got set=%v color=%+v", i, s.style.set[0]&sTextColor != 0, s.style.textColor)
		}
	}

	// Focusing any segment hides placeholder and reveals separators as visible text.
	h.Focus("dr/start/month")
	if presentedNode(h, "dr/placeholder") != nil {
		t.Fatal("dr/placeholder should disappear while segment has focus")
	}
	for i, s := range collectSepTexts() {
		if s.style.set[0]&sTextColor != 0 && s.style.textColor == Transparent {
			t.Fatalf("focused separator %d remained Transparent", i)
		}
	}
	noErrors(t, h)
}

func TestDateRangeFieldLeapClampCrossGroupAndHostRebuilds(t *testing.T) {
	inRangeModes(t, 640, 320, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2024, time.February, 29), DateOf(2026, time.March, 5))
		// Intentionally do NOT call cx.Notify() in OnChange so host rebuild relies solely on afterHandler.
		view := newView(func(*Cx) Element {
			return Div().Column().Gap(8).Child(
				DateRangeField("dr", val).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, r DateRange) { val = r }),
				Text(val.String()).ID("mirror"),
				Button("outside", "Outside"),
			)
		})
		h := headless(t, view)

		// Change start year from 2024 -> 2025 (leaving 02/29/2025 incomplete until blur),
		// move across to end segment, then blur outside the DateRangeField completely.
		h.Focus("dr/start/year")
		h.Type("2025")
		h.Focus("dr/end/month")
		h.Focus("outside")

		want := DateRangeOf(DateOf(2025, time.February, 28), DateOf(2026, time.March, 5))
		if val != want {
			t.Fatalf("committed range = %v, want %v", val, want)
		}
		if dr := h.Find("dr"); dr == nil || dr.Value != "2025-02-28/2026-03-05" || dr.Invalid {
			t.Fatalf("dr semantics after leap clamp blur = %+v", dr)
		}
		if st := h.Find("dr/start"); st == nil || st.Value != "2025-02-28" {
			t.Fatalf("dr/start semantics = %+v, want 2025-02-28", st)
		}
		if dayText, _, _ := h.FieldText("dr/start/day"); dayText != "28" {
			t.Fatalf("dr/start/day visible text = %q, want 28 (must not split from committed value)", dayText)
		}
		if mirror := h.Find("mirror"); mirror == nil || mirror.Label != "2025-02-28/2026-03-05" {
			t.Fatalf("host view did not rebuild automatically via afterHandler: mirror=%+v", mirror)
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldInvalidPastePreservesCommitted(t *testing.T) {
	inRangeModes(t, 640, 320, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := DateRangeOf(DateOf(2026, time.May, 2), DateOf(2026, time.May, 4))
		view := newView(func(*Cx) Element {
			return DateRangeField("dr", val).Locale(Locale{RegionalFormat: "en-US"}).
				Unavailable(func(d Date) bool { return d == DateOf(2026, time.May, 15) }).
				OnChange(func(_ *Cx, r DateRange) { val = r })
		})
		h := headless(t, view)

		h.Focus("dr/start/month")
		h.SetClipboardData(TextPackage("2026-05-12/2026-05-18"))
		must(t, h.Press("mod-v"))

		if val != DateRangeOf(DateOf(2026, time.May, 2), DateOf(2026, time.May, 4)) {
			t.Fatalf("rejected paste mutated committed Go value: %v", val)
		}
		if dr := h.Find("dr"); dr == nil || !dr.Invalid || dr.Value != "2026-05-02/2026-05-04" {
			t.Fatalf("rejected paste parent semantics = %+v", dr)
		}
		if st := h.Find("dr/start"); st == nil || st.Value != "2026-05-02" {
			t.Fatalf("rejected paste overwrote dr/start.Value: %+v", st)
		}
		if en := h.Find("dr/end"); en == nil || en.Value != "2026-05-04" {
			t.Fatalf("rejected paste overwrote dr/end.Value: %+v", en)
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldAgentActivateAndPresetEscape(t *testing.T) {
	inRangeModes(t, 760, 520, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		p1 := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 7))
		val := DateRangeOf(DateOf(2026, time.June, 15), DateOf(2026, time.June, 20))
		view := newView(func(*Cx) Element {
			return DateRangeField("dr", val).
				Locale(Locale{RegionalFormat: "en-US"}).
				Min(DateOf(2026, time.May, 1)).
				Max(DateOf(2026, time.June, 30)).
				Presets(DateRangePreset{Label: "First week", Range: p1}).
				OnChange(func(_ *Cx, r DateRange) { val = r })
		})
		h := headless(t, view)
		if got := h.Focused(); got != "" {
			t.Fatalf("expected initial empty focus, got %q", got)
		}

		c := hello(t, h, agent.CapMutate)
		must(t, act(t, h, c, "dr/choose-range", agent.OpActivate))
		// initDay is 2026-06-15 near Max(2026-06-30); 2-month popup clamps viewMonth to [May, June],
		// so initial focus lands on grid-1/2026-06-15 (not grid/2026-06-15).
		if got := h.Focused(); got != "dr/popover/calendar/grid-1/2026-06-15" {
			t.Fatalf("opening popup focus near Max = %q, want dr/popover/calendar/grid-1/2026-06-15", got)
		}

		// Pick anchor, then move focus to preset button (sibling of calendar), press Escape:
		// 1st Escape cancels anchor while keeping popup open; 2nd Escape dismisses and restores focus (not "").
		must(t, h.Click("dr/popover/calendar/grid/2026-05-10"))
		h.Focus("dr/popover/preset/0")
		must(t, h.Press("escape"))
		if h.Find("dr/popover") == nil {
			t.Fatal("first Escape with anchor active and focus on preset should keep popup open")
		}
		// Verify anchor was actually canceled: clicking 2026-05-14 starts a new anchor rather than committing!
		must(t, h.Click("dr/popover/calendar/grid/2026-05-14"))
		if val != DateRangeOf(DateOf(2026, time.June, 15), DateOf(2026, time.June, 20)) || h.Find("dr/popover") == nil {
			t.Fatalf("anchor should have been cleared on 1st Escape: val=%v pop=%v", val, h.Find("dr/popover"))
		}

		// Clear new anchor, then dismiss popup via Escape and confirm non-empty restored focus.
		must(t, h.Press("escape"))
		must(t, h.Press("escape"))
		if h.Find("dr/popover") != nil {
			t.Fatal("final Escape should close popup")
		}
		if got := h.Focused(); got != "dr/choose-range" && got != "dr/start/month" {
			t.Fatalf("Escape after Agent OpActivate lost focus: got %q", got)
		}
		noErrors(t, h)
	})
}

func TestDateRangeFieldScanCapAndUnavailableRange(t *testing.T) {
	// 1. Only single-day Unavailable with no MaxSpan: 15y, 200y, and 400y (146,097d) pass;
	//    400y+1 (146,098d) is rejected and marked invalid without altering committed value.
	initial := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 5))
	val := initial
	v := newView(func(*Cx) Element {
		return DateRangeField("dr", val).
			Locale(Locale{RegionalFormat: "en-US"}).
			Unavailable(func(Date) bool { return false }).
			OnChange(func(_ *Cx, r DateRange) { val = r })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 460, verifyIncremental: true})
	defer h.Close()
	paste := func(text string) {
		t.Helper()
		h.Focus("dr/start/month")
		h.SetClipboardData(TextPackage(text))
		must(t, h.Press("mod-v"))
	}
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"15y", "2000-01-01/2014-12-31", "2000-01-01/2014-12-31"},
		{"200y", "1900-01-01/2099-12-31", "1900-01-01/2099-12-31"},
		{"400y_cap", "1800-01-01/2199-12-31", "1800-01-01/2199-12-31"},
	} {
		paste(tc.raw)
		if n := h.Find("dr"); n == nil || n.Invalid || n.Value != tc.want {
			t.Fatalf("%s paste failed: sem=%+v", tc.name, n)
		}
	}
	// 400y+1 (146,098 days) must be rejected and flagged invalid, keeping the 400y committed value.
	paste("1800-01-01/2200-01-01")
	if n := h.Find("dr"); n == nil || !n.Invalid || n.Value != "1800-01-01/2199-12-31" {
		t.Fatalf("cap+1 paste should be rejected as invalid: sem=%+v", n)
	}
	noErrors(t, h)

	// 2. UnavailableRange validates full 9,999-year paste in 1 range call and propagates into popup RangeCalendar.
	rangeCalls := 0
	blockedDay := DateOf(2026, time.May, 15)
	val2 := DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 5))
	v2 := newView(func(*Cx) Element {
		return DateRangeField("dr2", val2).
			Locale(Locale{RegionalFormat: "en-US"}).
			Unavailable(func(d Date) bool { return d == blockedDay }).
			UnavailableRange(func(r DateRange) bool {
				rangeCalls++
				return r.Contains(blockedDay)
			}).
			OnChange(func(_ *Cx, r DateRange) { val2 = r })
	})
	h2 := NewHeadless(v2, HeadlessOptions{Width: 760, Height: 520, verifyIncremental: true})
	defer h2.Close()

	rangeCalls = 0
	h2.Focus("dr2/start/month")
	h2.SetClipboardData(TextPackage("0001-01-01/9999-12-31"))
	must(t, h2.Press("mod-v"))
	if n := h2.Find("dr2"); n == nil || !n.Invalid || n.Value != "2026-05-01/2026-05-05" || rangeCalls != 1 {
		t.Fatalf("UnavailableRange full-span blocked paste: sem=%+v rangeCalls=%d", n, rangeCalls)
	}
	// Open popup calendar and verify UnavailableRange propagated (picking across May 15 is rejected).
	must(t, h2.Click("dr2/choose-range"))
	must(t, h2.Click("dr2/popover/calendar/grid/2026-05-12"))
	must(t, h2.Click("dr2/popover/calendar/grid/2026-05-18"))
	if h2.Find("dr2/popover") == nil || val2 != DateRangeOf(DateOf(2026, time.May, 1), DateOf(2026, time.May, 5)) {
		t.Fatalf("popup did not enforce UnavailableRange: pop=%v val2=%v", h2.Find("dr2/popover"), val2)
	}

	// Endpoint validation when only UnavailableRange is set.
	onlyField := DateRangeField("only", DateRange{}).UnavailableRange(func(r DateRange) bool { return r.Contains(blockedDay) })
	if onlyField.allowsEndpoint(blockedDay) || !onlyField.allowsEndpoint(blockedDay.stepDay(1)) {
		t.Fatal("DateRangeField allowsEndpoint did not respect UnavailableRange-only config")
	}
	// Opening popup with only UnavailableRange skips blocked Max boundary and marks cell unavailable.
	blockedMax := DateOf(2000, time.May, 15)
	v3 := newView(func(*Cx) Element {
		return DateRangeField("dr3", DateRange{}).
			Locale(Locale{RegionalFormat: "en-US"}).
			Min(DateOf(2000, time.May, 1)).Max(blockedMax).
			UnavailableRange(func(r DateRange) bool { return r.Contains(blockedMax) })
	})
	h3 := NewHeadless(v3, HeadlessOptions{Width: 760, Height: 520, verifyIncremental: true})
	defer h3.Close()
	must(t, h3.Click("dr3/choose-range"))
	if got := h3.Focused(); got != "dr3/popover/calendar/grid/2000-05-14" {
		t.Fatalf("UnavailableRange-only popup open focus = %q, want 2000-05-14", got)
	}
	if sem := h3.Find("dr3/popover/calendar/grid/2000-05-15"); sem == nil || !sem.Disabled || sem.Description != "Unavailable" {
		t.Fatalf("UnavailableRange-only popup cell semantics = %+v", sem)
	}
	noErrors(t, h2)
	noErrors(t, h3)
}
