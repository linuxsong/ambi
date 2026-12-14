package ui

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestSegmentedIconsAndTooltip(t *testing.T) {
	svgSrc := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="3" y="3" width="18" height="18" fill="black"/></svg>`))
	pathSrc := IconFromPath(NewPath().MoveTo(4, 4).LineTo(20, 12).LineTo(4, 20).Close(), 24, 24)

	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, _, _ := controlDirection(rtl)
			sel := "text"
			root := newView(func(*Cx) Element {
				return Div().ID("root").LayoutDirection(dir).Column().Child(
					Segmented("seg", sel).Label("Mode").
						Add(
							Segment("text", "Edit").Icon(IconEdit).Tooltip("Edit mode"),
							Segment("icon-tip", "").Icon(svgSrc).Tooltip("Shape tool"),
							Segment("icon-label", "").Icon(pathSrc).Label("Play item").Tooltip("Start playback"),
							Segment("dir", "Next").Icon(IconArrowForward),
							Segment("cleared", "Plain").Icon(IconName(0)),
						).
						OnSelect(func(_ *Cx, key string) { sel = key }),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 200, LayoutDirection: dir, ManualClock: true, verifyIncremental: true})
			defer h.Close()

			// Label and Description semantics.
			if n := h.Find("root/seg/text"); n == nil || n.Label != "Edit" || n.Description != "Edit mode" || len(n.Children) != 0 {
				t.Fatalf("icon+text segment semantics = %+v", n)
			}
			if n := h.Find("root/seg/icon-tip"); n == nil || n.Label != "Shape tool" || n.Description != "" || len(n.Children) != 0 {
				t.Fatalf("icon-only fallback tooltip label = %+v", n)
			}
			if n := h.Find("root/seg/icon-label"); n == nil || n.Label != "Play item" || n.Description != "Start playback" || len(n.Children) != 0 {
				t.Fatalf("icon-only explicit label = %+v", n)
			}

			// Icon+text child ordering in LTR vs RTL and Gap(6).
			textSeg := presentedNode(h, "root/seg/text")
			if len(textSeg.children) != 2 || textSeg.children[0].kind != kindIcon || textSeg.children[1].kind != kindText {
				t.Fatalf("icon+text children = %+v", textSeg.children)
			}
			icoNode, lblNode := textSeg.children[0], textSeg.children[1]
			if (icoNode.bounds.X > lblNode.bounds.X) != rtl {
				t.Fatalf("rtl=%v icon X=%g text X=%g", rtl, icoNode.bounds.X, lblNode.bounds.X)
			}

			// Pure icon-only compact mode: omits Text child, symmetric horizontal bounds >= ControlHeight.
			compact := presentedNode(h, "root/seg/icon-tip")
			if len(compact.children) != 1 || compact.children[0].kind != kindIcon {
				t.Fatalf("icon-only compact children = %+v", compact.children)
			}
			th := LightTheme()
			if compact.bounds.Width < th.ControlHeight {
				t.Fatalf("icon-only width = %g, want >= %g", compact.bounds.Width, th.ControlHeight)
			}
			padLeft := compact.children[0].bounds.X - compact.bounds.X
			padRight := (compact.bounds.X + compact.bounds.Width) - (compact.children[0].bounds.X + compact.children[0].bounds.Width)
			if padLeft != padRight {
				t.Fatalf("icon-only asymmetric padding: left=%g right=%g", padLeft, padRight)
			}

			// Directional IconName mirrors in RTL.
			dirNode := presentedNode(h, "root/seg/dir").children[0]
			if (dirNode.iconFlags&iconFlagMirrored != 0) != rtl {
				t.Fatalf("rtl=%v iconFlags=%#x", rtl, dirNode.iconFlags)
			}

			// Zero icon produces text-only segment.
			cleared := presentedNode(h, "root/seg/cleared")
			if len(cleared.children) != 1 || cleared.children[0].kind != kindText {
				t.Fatalf("cleared icon children = %+v", cleared.children)
			}

			// Per-segment tooltip appears after tooltipDelay.
			must(t, h.Hover("root/seg/icon-tip"))
			h.Advance(tooltipDelay)
			h.Settle()
			if h.w.tooltip != "root/seg/icon-tip" {
				t.Fatalf("tooltip = %q, want root/seg/icon-tip", h.w.tooltip)
			}
			noErrors(t, h)
		})
	}
}

func TestSegmentedDisabledSegments(t *testing.T) {
	t.Run("single-select", func(t *testing.T) {
		sel := "b"
		allDisabled := false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Segmented("seg", sel).Label("Choice").Disabled(allDisabled).
					Add(
						Segment("a", "A").Disabled(true),
						Segment("b", "B"),
						Segment("c", "C").Disabled(true),
						Segment("d", "D"),
					).
					OnSelect(func(_ *Cx, key string) { sel = key }),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, verifyIncremental: true})
		defer h.Close()

		if n := h.Find("root/seg/a"); n == nil || !n.Disabled || len(n.Actions) != 0 {
			t.Fatalf("disabled segment = %+v", n)
		}
		if err := h.Click("root/seg/a"); err != nil {
			t.Fatal(err)
		}
		if sel != "b" {
			t.Fatalf("clicking disabled segment changed selection to %q", sel)
		}
		// Arrow keys wrap around disabled segments.
		h.Focus("root/seg/b")
		pressKeys(t, h, "right")
		if h.Focused() != "root/seg/d" || sel != "d" {
			t.Fatalf("Right skipped disabled c: focus=%q sel=%q", h.Focused(), sel)
		}
		pressKeys(t, h, "right")
		if h.Focused() != "root/seg/b" || sel != "b" {
			t.Fatalf("Right wrapped past disabled a: focus=%q sel=%q", h.Focused(), sel)
		}
		// Whole-control disabled does not double-apply opacity on disabled segments.
		update(h, v, func() { allDisabled = true })
		segA := presentedNode(h, "root/seg/a")
		if segA.style.set[0]&sOpacity != 0 {
			t.Fatalf("disabled parent should not double-fade child opacity: %v", segA.style.opacity)
		}
		noErrors(t, h)
	})

	t.Run("multi-select", func(t *testing.T) {
		keys := []string{"a"}
		toggles := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Segmented("seg", "").Label("Filters").
					SelectedKeys(keys).
					Add(
						Segment("a", "A").Disabled(true),
						Segment("b", "B"),
						Segment("c", "C").Disabled(true),
						Segment("d", "D"),
					).
					OnToggle(func(_ *Cx, key string, on bool) {
						toggles++
						if on {
							keys = append(keys, key)
						} else {
							keys = slices.DeleteFunc(keys, func(k string) bool { return k == key })
						}
					}),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, verifyIncremental: true})
		defer h.Close()

		// Disabled selected segment keeps Checked=true, Disabled=true, and is skipped in focus order.
		if n := h.Find("root/seg/a"); n == nil || !n.Disabled || n.Checked == nil || !*n.Checked || len(n.Actions) != 0 {
			t.Fatalf("disabled selected segment = %+v", n)
		}
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/seg/b" {
			t.Fatalf("Tab skipped disabled a to %q", h.Focused())
		}
		pressKeys(t, h, "right")
		if h.Focused() != "root/seg/d" {
			t.Fatalf("Right skipped disabled c to %q", h.Focused())
		}
		pressKeys(t, h, "end")
		if h.Focused() != "root/seg/d" {
			t.Fatalf("End stayed on last enabled d, got %q", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != "root/seg/b" {
			t.Fatalf("Home skipped disabled a to %q", h.Focused())
		}
		if err := h.Click("root/seg/c"); err != nil {
			t.Fatal(err)
		}
		if toggles != 0 {
			t.Fatalf("disabled click triggered %d toggles", toggles)
		}
		noErrors(t, h)
	})

	t.Run("all-disabled-skips-tab-and-clears-focus", func(t *testing.T) {
		disableAll := false
		disableControl := false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Segmented("seg", "").Label("Filters").Disabled(disableControl).
					SelectedKeys([]string{"a"}).
					Add(
						Segment("a", "A").Disabled(disableAll),
						Segment("b", "B").Disabled(disableAll),
					).
					OnToggle(func(*Cx, string, bool) {}),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/seg/a")
		update(h, v, func() { disableAll = true })
		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		if !slices.Equal(order, []string{"root/before", "root/after"}) {
			t.Fatalf("all-disabled multi-select focusOrder = %v", order)
		}
		if h.Focused() != "" {
			t.Fatalf("expected focus cleared when all segments disabled, got %q", h.Focused())
		}
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab across all-disabled multi-select = %q, want after", h.Focused())
		}
		pressKeys(t, h, "shift-tab")
		if h.Focused() != "root/before" {
			t.Fatalf("Shift-Tab across all-disabled multi-select = %q, want before", h.Focused())
		}

		update(h, v, func() {
			disableAll = false
			disableControl = true
		})
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab across whole-disabled multi-select = %q, want after", h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("disabled-tooltip-and-ancestor-cursor", func(t *testing.T) {
		wrapDisabled := true
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				Div().ID("ancestor").Disabled(wrapDisabled).Child(
					Segmented("inherited", "").Label("Inherited disabled").
						SelectedKeys([]string{"a"}).
						Add(
							Segment("a", "A").Tooltip("Inherited tip A"),
							Segment("b", "B").Disabled(true).Tooltip("Blocked tip B"),
						).
						OnToggle(func(*Cx, string, bool) {}),
				),
				Segmented("single", "x").Label("With disabled").
					Disabled(false).
					Add(
						Segment("x", "X"),
						Segment("y", "Y").Disabled(true).Tooltip("Disabled seg Y"),
					),
				Segmented("wholedis", "x").Label("Whole disabled").
					Disabled(true).
					Add(
						Segment("x", "X").Tooltip("Whole disabled seg X"),
					),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 220, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		// Disabled segment tooltip shows after tooltipDelay (both item-disabled and control-disabled).
		for _, id := range []string{"root/single/y", "root/wholedis/x", "root/ancestor/inherited/b"} {
			must(t, h.Hover(id))
			h.Advance(tooltipDelay)
			h.Settle()
			if h.w.tooltip != id {
				t.Fatalf("disabled segment hover %s tooltip = %q, want %q", id, h.w.tooltip, id)
			}
		}

		// Ancestor Div.Disabled(true) must leave segments with CursorDefault, never CursorPointer.
		fw := &fakeWindow{}
		var oldPlat platform.Window
		h.do(func() {
			oldPlat = h.w.plat
			h.w.plat = fw
		})
		must(t, h.Hover("root/ancestor/inherited/a"))
		var gotCursor Cursor
		h.do(func() {
			if len(fw.cursors) > 0 {
				gotCursor = Cursor(fw.cursors[len(fw.cursors)-1])
			}
			h.w.plat = oldPlat
		})
		if gotCursor != CursorDefault {
			t.Fatalf("ancestor-disabled segment cursor = %v, want CursorDefault", gotCursor)
		}
		// Ancestor-disabled control applies opacity once at group root; individually disabled segment b must not double-fade.
		for _, id := range []string{"root/ancestor/inherited/a", "root/ancestor/inherited/b"} {
			segNode := presentedNode(h, id)
			if segNode == nil || segNode.style.set[0]&sOpacity != 0 {
				t.Fatalf("ancestor-disabled %s unexpectedly applied child opacity: %+v", id, segNode)
			}
		}

		// Enabling ancestor Div restores CursorPointer on enabled segment, and restores single opacity on disabled segment b.
		update(h, v, func() { wrapDisabled = false })
		if segA := presentedNode(h, "root/ancestor/inherited/a"); segA == nil || segA.style.set[0]&sOpacity != 0 {
			t.Fatalf("re-enabled segment a unexpectedly had child opacity: %+v", segA)
		}
		if segB := presentedNode(h, "root/ancestor/inherited/b"); segB == nil || segB.style.set[0]&sOpacity == 0 || segB.style.opacity != 0.5 {
			t.Fatalf("re-enabled ancestor did not restore disabled segment b opacity=0.5: %+v", segB)
		}
		h.do(func() {
			fw.cursors = nil
			h.w.plat = fw
		})
		must(t, h.Hover("root/ancestor/inherited/a"))
		h.do(func() {
			if len(fw.cursors) > 0 {
				gotCursor = Cursor(fw.cursors[len(fw.cursors)-1])
			}
			h.w.plat = oldPlat
		})
		if gotCursor != CursorPointer {
			t.Fatalf("re-enabled ancestor segment cursor = %v, want CursorPointer", gotCursor)
		}
		noErrors(t, h)
	})
}

func TestSegmentedMultiSelectAndAllowEmpty(t *testing.T) {
	inModes(t, testSegmentedMultiSelectAndAllowEmpty)
}

func testSegmentedMultiSelectAndAllowEmpty(t *testing.T, headless func(*testing.T, View) *Headless) {
	selected := map[string]bool{"bold": true}
	allowEmpty := true
	hasAllow := false
	readOnly := false
	var log []string

	v := newView(func(*Cx) Element {
		var keys []string
		for _, k := range []string{"bold", "italic", "underline"} {
			if selected[k] {
				keys = append(keys, k)
			}
		}
		// Include an unknown key in SelectedKeys to verify AllowEmpty(false) counts real segments.
		keys = append(keys, "ghost")

		seg := Segmented("style", "underline").Label("Text style").
			SelectedKeys(keys).
			Add(
				Segment("bold", "").Icon(IconBold).Label("Bold").Tooltip("Bold"),
				Segment("italic", "").Icon(IconItalic).Label("Italic").Tooltip("Italic"),
				Segment("underline", "").Icon(IconUnderline).Label("Underline").Tooltip("Underline"),
			)
		if hasAllow {
			seg.AllowEmpty(allowEmpty)
		}
		if !readOnly {
			seg.OnToggle(func(_ *Cx, key string, on bool) {
				selected[key] = on
				state := "off"
				if on {
					state = "on"
				}
				log = append(log, key+":"+state)
			})
		}
		return Div().ID("root").Column().Child(
			Button("before", "Before"),
			seg,
			Button("after", "After"),
		)
	})

	h := headless(t, v)
	g := h.Find("root/style")
	if g == nil || g.Role != string(RoleGroup) || g.Label != "Text style" || len(g.Children) != 3 {
		t.Fatalf("multi-select segmented = %+v", g)
	}
	for i, want := range []struct {
		id      string
		label   string
		checked bool
	}{
		{"root/style/bold", "Bold", true},
		{"root/style/italic", "Italic", false},
		{"root/style/underline", "Underline", false},
	} {
		c := g.Children[i]
		if c.ID != want.id || c.Role != string(RoleButton) || c.Label != want.label ||
			c.Checked == nil || *c.Checked != want.checked ||
			!slices.Contains(c.Actions, agent.OpActivate) ||
			!slices.Contains(c.Actions, agent.OpToggle) ||
			!slices.Contains(c.Actions, agent.OpFocus) {
			t.Fatalf("segment %d = %+v", i, c)
		}
	}
	// AccessKit projection: roleGroup container + roleButton children with toggled 0/1.
	axRoot := presentAX(t, h)
	axGrp := findAX(axRoot, "root/style")
	if axGrp == nil || axGrp.Role != string(RoleGroup) || axGrp.Label != "Text style" {
		t.Fatalf("AX group = %+v", axGrp)
	}
	axBold := findAX(axRoot, "root/style/bold")
	axItalic := findAX(axRoot, "root/style/italic")
	if axBold == nil || axBold.Role != string(RoleButton) || axBold.Checked != 1 ||
		!slices.Contains(axBold.Actions, "toggle") || !slices.Contains(axBold.Actions, "press") {
		t.Fatalf("AX bold = %+v", axBold)
	}
	if axItalic == nil || axItalic.Role != string(RoleButton) || axItalic.Checked != 0 {
		t.Fatalf("AX italic = %+v", axItalic)
	}

	// Default multi-select AllowEmpty(true) allows toggling everything off via click / Space / Enter / Agent.
	must(t, h.Click("root/style/italic"))
	if !selected["bold"] || !selected["italic"] {
		t.Fatalf("multi-select state = %+v", selected)
	}
	h.Focus("root/style/bold")
	pressKeys(t, h, "space")
	h.Focus("root/style/italic")
	pressKeys(t, h, "enter")
	if selected["bold"] || selected["italic"] || selected["underline"] {
		t.Fatalf("default AllowEmpty(true) should allow all off, got %+v", selected)
	}

	// AllowEmpty(false): allows 0 -> 1, blocks 1 -> 0, allows 2 -> 1.
	update(h, v, func() {
		hasAllow, allowEmpty = true, false
		log = nil
	})
	must(t, h.Click("root/style/bold")) // 0 -> 1
	if !selected["bold"] || len(log) != 1 {
		t.Fatalf("0 -> 1 failed: selected=%+v log=%v", selected, log)
	}
	must(t, h.Click("root/style/bold")) // 1 -> 0 blocked
	h.Focus("root/style/bold")
	pressKeys(t, h, "space")
	pressKeys(t, h, "enter")
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/style/bold", Op: agent.OpToggle}); err != nil {
		t.Fatal(err)
	}
	if !selected["bold"] || len(log) != 1 {
		t.Fatalf("AllowEmpty(false) did not block removing last key: selected=%+v log=%v", selected, log)
	}

	// Select italic (1 -> 2), then uncheck bold (2 -> 1), then block unchecking italic (1 -> 0).
	must(t, h.Click("root/style/italic"))
	must(t, h.Click("root/style/bold"))
	must(t, h.Click("root/style/italic"))
	if selected["bold"] || !selected["italic"] || !slices.Equal(log, []string{"bold:on", "italic:on", "bold:off"}) {
		t.Fatalf("AllowEmpty(false) multi transitions: selected=%+v log=%v", selected, log)
	}

	// Read-only (no OnToggle) exposes Checked without activate/toggle actions.
	update(h, v, func() { readOnly = true })
	if n := h.Find("root/style/italic"); n == nil || n.Checked == nil || !*n.Checked ||
		slices.Contains(n.Actions, agent.OpToggle) || slices.Contains(n.Actions, agent.OpActivate) {
		t.Fatalf("read-only multi-select segment = %+v", n)
	}

	// OnToggle without SelectedKeys also activates multi-select mode with empty initial selection.
	update(h, v, func() { readOnly = false })
	h2 := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("r").Child(
			Segmented("onlytoggle", "a").Label("Toggle").
				Option("a", "A").Option("b", "B").
				OnToggle(func(*Cx, string, bool) {}),
		)
	}), HeadlessOptions{Width: 300, Height: 100})
	defer h2.Close()
	if n := h2.Find("r/onlytoggle"); n == nil || n.Role != string(RoleGroup) {
		t.Fatalf("OnToggle-only role = %+v", n)
	}
	if a := h2.Find("r/onlytoggle/a"); a == nil || a.Role != string(RoleButton) || a.Checked == nil || *a.Checked {
		t.Fatalf("OnToggle-only segment a = %+v", a)
	}
	noErrors(t, h)
	noErrors(t, h2)

	t.Run("duplicate-and-disabled-selected-keys", func(t *testing.T) {
		selA, selB := true, true
		extraDup := true
		toggles := 0
		v := newView(func(*Cx) Element {
			var keys []string
			if selA {
				keys = append(keys, "a", "a")
			}
			if selB {
				if extraDup {
					keys = append(keys, "b", "b", "ghost")
				} else {
					keys = append(keys, "b")
				}
			}
			return Div().ID("root").Child(
				Segmented("seg", "").Label("Boundary").
					SelectedKeys(keys).AllowEmpty(false).
					Add(
						Segment("a", "A").Disabled(true),
						Segment("b", "B"),
						Segment("c", "C"),
					).
					OnToggle(func(_ *Cx, key string, on bool) {
						toggles++
						switch key {
						case "a":
							selA = on
						case "b":
							selB = on
						}
					}),
			)
		})
		h := headless(t, v)

		// Disabled selected "a" + enabled selected "b" (with duplicate keys): turning off "b" leaves non-empty {"a"}, so it is allowed.
		must(t, h.Click("root/seg/b"))
		if selB || !selA || toggles != 1 {
			t.Fatalf("expected disabling b when disabled selected a remains: selA=%v selB=%v toggles=%d", selA, selB, toggles)
		}

		// Now only enabled "b" is selected, passed with duplicate key "b" and unknown "ghost": AllowEmpty(false) must still block turning "b" off.
		update(h, v, func() {
			selA, selB, extraDup = false, true, true
			toggles = 0
		})
		must(t, h.Click("root/seg/b"))
		h.Focus("root/seg/b")
		pressKeys(t, h, "space")
		pressKeys(t, h, "enter")
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/seg/b", Op: agent.OpToggle}); err != nil {
			t.Fatal(err)
		}
		if !selB || toggles != 0 {
			t.Fatalf("duplicate keys broke AllowEmpty(false) guard: selB=%v toggles=%d", selB, toggles)
		}
		noErrors(t, h)
	})
}

func TestSegmentedMultiSelectRovingAndDirections(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, next, prev := controlDirection(rtl)
			selected := map[string]bool{"b": true}
			toggles := 0
			dropC := false
			v := newView(func(*Cx) Element {
				var keys []string
				for _, k := range []string{"a", "b", "c", "d", "e"} {
					if selected[k] {
						keys = append(keys, k)
					}
				}
				seg := Segmented("seg", "").Label("Format").
					SelectedKeys(keys).
					Option("a", "A").
					Option("b", "B")
				if !dropC {
					seg.Option("c", "C")
				}
				seg.Option("d", "D").Option("e", "E").
					OnToggle(func(_ *Cx, key string, on bool) {
						toggles++
						selected[key] = on
					})
				return Div().ID("root").LayoutDirection(dir).Column().Child(
					Button("before", "Before"),
					seg,
					Button("after", "After"),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 180, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()

			// Single Tab stop for the entire 5-button group.
			var order []string
			h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
			if !slices.Equal(order, []string{"root/before", "root/seg/a", "root/after"}) {
				t.Fatalf("focusOrder = %v, want single Tab stop in root/seg", order)
			}

			// Tab enters group, Shift+Tab exits back to before, Tab exits directly to after.
			h.Focus("root/before")
			pressKeys(t, h, "tab")
			if h.Focused() != "root/seg/a" {
				t.Fatalf("Tab into multi-select = %q", h.Focused())
			}
			pressKeys(t, h, "tab")
			if h.Focused() != "root/after" {
				t.Fatalf("Tab out of multi-select = %q", h.Focused())
			}
			pressKeys(t, h, "shift-tab")
			if h.Focused() != "root/seg/a" {
				t.Fatalf("Shift-Tab into multi-select = %q", h.Focused())
			}

			// Arrows & Home/End move focus ONLY (never toggle!), and focus ring moves to the focused segment.
			pressKeys(t, h, next)
			if h.Focused() != "root/seg/b" || toggles != 0 {
				t.Fatalf("logical next focus=%q toggles=%d", h.Focused(), toggles)
			}
			h.do(func() {
				if h.w.presented.focusRings.shown.focus != "root/seg/b" {
					t.Fatalf("focus ring on %q, want root/seg/b", h.w.presented.focusRings.shown.focus)
				}
			})
			pressKeys(t, h, "end")
			if h.Focused() != "root/seg/e" || toggles != 0 {
				t.Fatalf("End focus=%q toggles=%d", h.Focused(), toggles)
			}
			pressKeys(t, h, next) // wraps e -> a
			if h.Focused() != "root/seg/a" || toggles != 0 {
				t.Fatalf("wrap next focus=%q toggles=%d", h.Focused(), toggles)
			}
			pressKeys(t, h, prev) // wraps a -> e
			if h.Focused() != "root/seg/e" || toggles != 0 {
				t.Fatalf("wrap prev focus=%q toggles=%d", h.Focused(), toggles)
			}
			pressKeys(t, h, "home")
			if h.Focused() != "root/seg/a" || toggles != 0 {
				t.Fatalf("Home focus=%q toggles=%d", h.Focused(), toggles)
			}

			// Up/Down do not toggle or move focus inside horizontal segmented.
			pressKeys(t, h, "down", "up")
			if h.Focused() != "root/seg/a" || toggles != 0 {
				t.Fatalf("Up/Down should not affect horizontal Segmented: focus=%q toggles=%d", h.Focused(), toggles)
			}

			// Move to c, verify Space toggles c, Tab remembers c across exit/re-entry.
			pressKeys(t, h, next, next, "space")
			if h.Focused() != "root/seg/c" || !selected["c"] || toggles != 1 {
				t.Fatalf("Space after arrow move: focus=%q selected=%+v toggles=%d", h.Focused(), selected, toggles)
			}
			pressKeys(t, h, "tab")
			if h.Focused() != "root/after" {
				t.Fatalf("Tab out = %q", h.Focused())
			}
			pressKeys(t, h, "shift-tab")
			if h.Focused() != "root/seg/c" {
				t.Fatalf("Shift-Tab did not restore remembered segment c: %q", h.Focused())
			}

			// Removing focused segment c moves focus cleanly to surviving sibling b.
			update(h, v, func() { dropC = true })
			if h.Focused() != "root/seg/b" {
				t.Fatalf("lost focused segment restored to %q, want root/seg/b", h.Focused())
			}
			noErrors(t, h)
		})
	}

	// Nested inside horizontal Toolbar (APG Toolbar Pattern): same-axis multi-select
	// Segmented flattens cleanly into the outer Toolbar roving loop without any trap,
	// recovers focus to surviving outer toolbar items if removed/disabled, and prunes
	// stale toolbarFocus entries across mode changes.
	t.Run("nested-in-horizontal-toolbar", func(t *testing.T) {
		bold, italic := false, false
		fmtDisabled := false
		dropFmt := false
		multiMode := true
		v := newView(func(*Cx) Element {
			var keys []string
			if bold {
				keys = append(keys, "bold")
			}
			if italic {
				keys = append(keys, "italic")
			}
			tb := Toolbar("tb").Label("Tools").Child(Button("open", "Open"))
			if !dropFmt {
				seg := Segmented("fmt", "bold").Label("Style").Disabled(fmtDisabled).
					Option("bold", "B").Option("italic", "I")
				if multiMode {
					seg.SelectedKeys(keys).OnToggle(func(_ *Cx, k string, on bool) {
						switch k {
						case "bold":
							bold = on
						case "italic":
							italic = on
						}
					})
				} else {
					seg.OnSelect(func(*Cx, string) {})
				}
				tb.Child(seg)
			}
			tb.Child(Button("save", "Save"))
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				tb,
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 560, Height: 160, verifyIncremental: true})
		defer h.Close()

		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		if !slices.Equal(order, []string{"root/before", "root/tb/open", "root/after"}) {
			t.Fatalf("toolbar focusOrder with nested multi-select Segmented = %v", order)
		}

		// Right traverses open -> bold -> italic -> save -> open smoothly (no trap inside fmt).
		h.Focus("root/tb/open")
		for _, want := range []string{"root/tb/fmt/bold", "root/tb/fmt/italic", "root/tb/save", "root/tb/open"} {
			pressKeys(t, h, "right")
			if h.Focused() != want {
				t.Fatalf("Right traversal got %q, want %q", h.Focused(), want)
			}
		}
		// Left reverses cleanly open -> save -> italic -> bold -> open.
		for _, want := range []string{"root/tb/save", "root/tb/fmt/italic", "root/tb/fmt/bold", "root/tb/open"} {
			pressKeys(t, h, "left")
			if h.Focused() != want {
				t.Fatalf("Left traversal got %q, want %q", h.Focused(), want)
			}
		}
		// Home / End jump to outer Toolbar endpoints even from inside fmt.
		pressKeys(t, h, "right") // fmt/bold
		pressKeys(t, h, "end")
		if h.Focused() != "root/tb/save" {
			t.Fatalf("End from fmt/bold = %q, want root/tb/save", h.Focused())
		}
		pressKeys(t, h, "left") // fmt/italic
		pressKeys(t, h, "home")
		if h.Focused() != "root/tb/open" {
			t.Fatalf("Home from fmt/italic = %q, want root/tb/open", h.Focused())
		}

		// Space toggles without breaking arrow escape; Tab exits and Shift+Tab restores remembered segment.
		pressKeys(t, h, "right", "right", "space")
		if h.Focused() != "root/tb/fmt/italic" || !italic {
			t.Fatalf("Space on fmt/italic: focus=%q italic=%v", h.Focused(), italic)
		}
		h.do(func() {
			if _, ok := h.w.toolbarFocus["root/tb/fmt"]; ok {
				t.Fatalf("absorbed fmt unexpectedly recorded its own toolbarFocus: %+v", h.w.toolbarFocus)
			}
		})
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab out = %q", h.Focused())
		}
		pressKeys(t, h, "shift-tab")
		if h.Focused() != "root/tb/fmt/italic" {
			t.Fatalf("Shift-Tab did not restore root/tb/fmt/italic: %q", h.Focused())
		}
		pressKeys(t, h, "right")
		if h.Focused() != "root/tb/save" {
			t.Fatalf("Right after Shift-Tab restore stuck at %q, want save", h.Focused())
		}

		// Disabling inner Segmented recovers focus cleanly to surviving outer toolbar neighbor (open).
		pressKeys(t, h, "left", "left") // fmt/bold
		update(h, v, func() { fmtDisabled = true })
		if h.Focused() != "root/tb/open" {
			t.Fatalf("disabling nested fmt recovered focus to %q, want root/tb/open", h.Focused())
		}

		// Removing inner Segmented while focused on it also recovers to surviving outer toolbar neighbor.
		update(h, v, func() { fmtDisabled = false })
		h.Focus("root/tb/fmt/italic")
		update(h, v, func() { dropFmt = true })
		if h.Focused() != "root/tb/open" {
			t.Fatalf("removing nested fmt recovered focus to %q, want root/tb/open", h.Focused())
		}
		noErrors(t, h)
	})

	// Orthogonal nesting: horizontal multi-select Segmented inside vertical Toolbar stays a
	// local Left/Right sub-group while Up/Down traverse the outer Toolbar, and ancestor recovery
	// falls back to the outer vertical Toolbar if the inner Segmented is disabled or removed.
	t.Run("nested-in-vertical-toolbar", func(t *testing.T) {
		fmtDisabled := false
		allSegDisabled := false
		dropFmt := false
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Vertical().Label("Vertical tools").Child(Button("open", "Open"))
			if !dropFmt {
				tb.Child(
					Segmented("fmt", "").Label("Style").Disabled(fmtDisabled).
						SelectedKeys([]string{"bold"}).
						Add(
							Segment("bold", "B").Disabled(allSegDisabled),
							Segment("italic", "I").Disabled(allSegDisabled),
						).
						OnToggle(func(*Cx, string, bool) {}),
				)
			}
			tb.Child(Button("save", "Save"))
			return Div().ID("root").Column().Child(Button("before", "Before"), tb, Button("after", "After"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 260, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tb/fmt/bold")
		pressKeys(t, h, "right") // stays in horizontal fmt
		if h.Focused() != "root/tb/fmt/italic" {
			t.Fatalf("Right inside orthogonal fmt = %q, want italic", h.Focused())
		}
		pressKeys(t, h, "right") // wraps inside horizontal fmt
		if h.Focused() != "root/tb/fmt/bold" {
			t.Fatalf("Right wrap inside orthogonal fmt = %q, want bold", h.Focused())
		}
		pressKeys(t, h, "right") // italic
		pressKeys(t, h, "down")  // Down moves out to vertical Toolbar save
		if h.Focused() != "root/tb/save" {
			t.Fatalf("Down from orthogonal fmt = %q, want save", h.Focused())
		}
		pressKeys(t, h, "up") // Up returns to remembered italic in fmt
		if h.Focused() != "root/tb/fmt/italic" {
			t.Fatalf("Up back to orthogonal fmt = %q, want remembered italic", h.Focused())
		}

		// Disabling all child segments must not strand focus or clear window focus: escalate to outer Toolbar.
		update(h, v, func() { allSegDisabled = true })
		if h.Focused() != "root/tb/open" {
			t.Fatalf("all segments disabled recovered to %q, want root/tb/open", h.Focused())
		}

		// Disabling entire inner fmt escalates recovery to outer Toolbar.
		update(h, v, func() { allSegDisabled = false })
		h.Focus("root/tb/fmt/bold")
		update(h, v, func() { fmtDisabled = true })
		if h.Focused() != "root/tb/open" {
			t.Fatalf("whole fmt disabled recovered to %q, want root/tb/open", h.Focused())
		}

		// Removing inner fmt escalates recovery to outer Toolbar.
		update(h, v, func() { fmtDisabled = false })
		h.Focus("root/tb/fmt/italic")
		update(h, v, func() { dropFmt = true })
		if h.Focused() != "root/tb/open" {
			t.Fatalf("removed fmt recovered to %q, want root/tb/open", h.Focused())
		}
		noErrors(t, h)
	})

	// Switching an independent multi-select Segmented to single-select (or plain Div) prunes stale toolbarFocus keys.
	t.Run("prune-on-mode-switch", func(t *testing.T) {
		mode := 0 // 0: multi-select Segmented, 1: single-select Segmented, 2: plain Div
		v := newView(func(*Cx) Element {
			var child Element
			switch mode {
			case 0:
				child = Segmented("seg", "").Label("Mode").SelectedKeys([]string{"a"}).
					Option("a", "A").Option("b", "B").OnToggle(func(*Cx, string, bool) {})
			case 1:
				child = Segmented("seg", "a").Label("Mode").Option("a", "A").Option("b", "B")
			default:
				child = Div().ID("seg").Child(Button("a", "A"), Button("b", "B"))
			}
			return Div().ID("root").Column().Child(child)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/seg/b")
		h.do(func() {
			if got := h.w.toolbarFocus["root/seg"]; got != "root/seg/b" {
				t.Fatalf("initial toolbarFocus = %q, want root/seg/b", got)
			}
		})

		update(h, v, func() { mode = 1 })
		h.do(func() {
			if _, ok := h.w.toolbarFocus["root/seg"]; ok {
				t.Fatalf("stale toolbarFocus kept after switching to single-select: %+v", h.w.toolbarFocus)
			}
		})

		update(h, v, func() { mode = 0 })
		h.Focus("root/seg/b")
		update(h, v, func() { mode = 2 })
		h.do(func() {
			if _, ok := h.w.toolbarFocus["root/seg"]; ok {
				t.Fatalf("stale toolbarFocus kept after switching to plain Div: %+v", h.w.toolbarFocus)
			}
		})
		noErrors(t, h)
	})
}

func TestSegmentedInPopoverAndDialog(t *testing.T) {
	t.Run("popover-inside-toolbar", func(t *testing.T) {
		var trigRef Ref
		popOpen := true
		bold := false
		v := newView(func(*Cx) Element {
			var keys []string
			if bold {
				keys = []string{"bold"}
			}
			tb := Toolbar("outer").Label("Outer").Child(
				Button("trig", "Format").Ref(&trigRef),
				Button("other", "Other"),
			)
			if popOpen {
				tb.Child(
					Popover("pop").Label("Quick format").Trigger(&trigRef).
						OnDismiss(func(*Cx) { popOpen = false }).
						Content(Column(
							Segmented("pseg", "").Label("Style").SelectedKeys(keys).
								Option("bold", "B").Option("italic", "I").
								OnToggle(func(_ *Cx, k string, on bool) {
									if k == "bold" {
										bold = on
									}
								}),
							Button("done", "Done"),
						).Gap(6)),
				)
			}
			return Div().ID("root").Column().Child(Button("before", "Before"), tb, Button("after", "After"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 560, Height: 300, verifyIncremental: true})
		defer h.Close()

		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		want := []string{"root/before", "root/outer/trig", "root/outer/pop/pseg/bold", "root/outer/pop/done", "root/after"}
		if !slices.Equal(order, want) {
			t.Fatalf("popover focusOrder = %v, want %v", order, want)
		}

		// Inside popover: pseg retains its own horizontal roving scope without escaping to outer Toolbar.
		h.Focus("root/outer/pop/pseg/bold")
		pressKeys(t, h, "right")
		if h.Focused() != "root/outer/pop/pseg/italic" || bold {
			t.Fatalf("Right inside popover pseg: focus=%q bold=%v", h.Focused(), bold)
		}
		pressKeys(t, h, "left", "space")
		if h.Focused() != "root/outer/pop/pseg/bold" || !bold {
			t.Fatalf("Left+Space inside popover pseg: focus=%q bold=%v", h.Focused(), bold)
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/outer/pop/done" {
			t.Fatalf("Tab out of popover pseg = %q, want done", h.Focused())
		}
		pressKeys(t, h, "escape")
		if popOpen || h.Focused() != "root/outer/trig" {
			t.Fatalf("Escape closing popover: open=%v focus=%q", popOpen, h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("dialog", func(t *testing.T) {
		open := true
		italic := true
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Child(Button("launch", "Launch"))
			if open {
				var keys []string
				if italic {
					keys = []string{"italic"}
				}
				root.Child(
					Dialog("dlg").Title("Options").
						Confirm("OK", func(*Cx) { open = false }).
						Cancel("Cancel", func(*Cx) { open = false }).
						Content(
							Segmented("dseg", "").Label("Style").SelectedKeys(keys).
								Option("bold", "B").Option("italic", "I").
								OnToggle(func(_ *Cx, k string, on bool) {
									if k == "italic" {
										italic = on
									}
								}),
						),
				)
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()

		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		want := []string{"root/dlg/body/dseg/bold", "root/dlg/cancel", "root/dlg/confirm"}
		if dialogConfirmFirst {
			want[1], want[2] = want[2], want[1]
		}
		if !slices.Equal(order, want) {
			t.Fatalf("dialog focusOrder = %v, want %v", order, want)
		}

		h.Focus("root/dlg/body/dseg/bold")
		pressKeys(t, h, "right", "enter")
		if h.Focused() != "root/dlg/body/dseg/italic" || italic {
			t.Fatalf("Right+Enter inside dialog dseg: focus=%q italic=%v", h.Focused(), italic)
		}
		pressKeys(t, h, "tab")
		if h.Focused() != want[1] {
			t.Fatalf("Tab from dialog dseg = %q, want %q", h.Focused(), want[1])
		}
		pressKeys(t, h, "shift-tab")
		if h.Focused() != "root/dlg/body/dseg/italic" {
			t.Fatalf("Shift-Tab back into dialog dseg = %q, want remembered italic", h.Focused())
		}
		noErrors(t, h)
	})
}

type obsSegToggleEvent struct {
	key      string
	selected bool
}

type obsSegView struct {
	Observed
	mask    Value[uint8]
	refuse  bool
	renders int
	log     []obsSegToggleEvent
}

func (v *obsSegView) Render(cx *Cx) Element {
	if cx.w == nil || !cx.w.rechecking {
		v.renders++
	}
	m := v.mask.Get(cx)
	var keys []string
	if m&1 != 0 {
		keys = append(keys, "bold")
	}
	if m&2 != 0 {
		keys = append(keys, "italic")
	}
	return Div().ID("root").Child(
		Segmented("seg", "").Label("Observed style").
			SelectedKeys(keys).AllowEmpty(false).
			Option("bold", "Bold").Option("italic", "Italic").
			OnToggle(func(cbCx *Cx, key string, selected bool) {
				v.log = append(v.log, obsSegToggleEvent{key: key, selected: selected})
				if v.refuse {
					return
				}
				var bit uint8 = 1
				if key == "italic" {
					bit = 2
				}
				cur := v.mask.Get(cbCx)
				if selected {
					v.mask.Set(cur | bit)
				} else {
					v.mask.Set(cur &^ bit)
				}
			}),
	)
}

func TestSegmentedObservedRefusalAndAllowEmpty(t *testing.T) {
	v := &obsSegView{refuse: true}
	v.mask.Set(1) // only bold initially

	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 140, verifyIncremental: true})
	defer h.Close()

	h.Focus("root/seg/italic")
	boldBuild := presentedNode(h, "root/seg/bold").nodeBuild
	italicBuild := presentedNode(h, "root/seg/italic").nodeBuild
	rendersBefore := v.renders

	// Repeated Space + Agent toggle on unselected italic when OnToggle refuses leaves nodeBuild shared and value untouched.
	pressKeys(t, h, "space", "space")
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/seg/italic", Op: agent.OpToggle}); err != nil {
		t.Fatal(err)
	}
	if len(v.log) != 3 ||
		v.log[0] != (obsSegToggleEvent{key: "italic", selected: true}) ||
		v.log[1] != (obsSegToggleEvent{key: "italic", selected: true}) ||
		v.log[2] != (obsSegToggleEvent{key: "italic", selected: true}) {
		t.Fatalf("refused repeat toggles passed corrupted state: %+v", v.log)
	}
	if v.renders != rendersBefore {
		t.Fatalf("refused update unexpectedly re-rendered view: got %d, want %d", v.renders, rendersBefore)
	}
	if presentedNode(h, "root/seg/bold").nodeBuild != boldBuild ||
		presentedNode(h, "root/seg/italic").nodeBuild != italicBuild {
		t.Fatal("refused update unexpectedly rebuilt shared nodeBuild")
	}

	// Pointer clicks also keep refused OnToggle consistent and preserve AllowEmpty(false).
	must(t, h.Click("root/seg/italic"))
	must(t, h.Click("root/seg/italic"))
	if len(v.log) != 5 ||
		v.log[3] != (obsSegToggleEvent{key: "italic", selected: true}) ||
		v.log[4] != (obsSegToggleEvent{key: "italic", selected: true}) {
		t.Fatalf("refused repeat clicks passed corrupted state: %+v", v.log)
	}

	// AllowEmpty(false) must remain intact on sole selected bold via click, Space, and Agent.
	must(t, h.Click("root/seg/bold"))
	h.Focus("root/seg/bold")
	pressKeys(t, h, "space")
	c, rev = agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/seg/bold", Op: agent.OpToggle}); err != nil {
		t.Fatal(err)
	}
	if len(v.log) != 5 || v.renders != rendersBefore {
		t.Fatalf("AllowEmpty(false) bypassed after refused clicks/toggles: log=%+v renders=%d/%d", v.log, v.renders, rendersBefore)
	}

	// Accept updates cleanly once refusal ends.
	v.refuse = false
	must(t, h.Click("root/seg/italic"))
	if len(v.log) != 6 || v.log[5] != (obsSegToggleEvent{key: "italic", selected: true}) {
		t.Fatalf("accepted click = %+v", v.log)
	}
	if n := h.Find("root/seg/italic"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("italic after accepted toggle = %+v", n)
	}
	must(t, h.Click("root/seg/bold")) // 2 -> 1 allowed
	if n := h.Find("root/seg/bold"); n == nil || n.Checked == nil || *n.Checked {
		t.Fatalf("bold after uncheck = %+v", n)
	}
	must(t, h.Click("root/seg/italic")) // 1 -> 0 blocked
	if len(v.log) != 7 {
		t.Fatalf("final sole-item AllowEmpty(false) failed: %+v", v.log)
	}
	noErrors(t, h)
}

func TestIncrementalRandomSegmentedChanges(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261203, testIncrementalRandomSegmentedChanges)
}

func testIncrementalRandomSegmentedChanges(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	steps := incrementalSteps(t, 160)
	svgIcon := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/></svg>`))
	icons := []IconSource{nil, IconBold, IconArrowForward, svgIcon}

	type segOpt struct {
		key      string
		title    string
		icon     IconSource
		tooltip  string
		disabled bool
	}

	opts := []segOpt{
		{key: "a", title: "Alpha", icon: IconBold, tooltip: "Alpha tip"},
		{key: "b", title: "", icon: svgIcon, tooltip: "Beta tip"},
		{key: "c", title: "Gamma"},
	}
	hostMode := 0 // 0: Div, 1: horizontal Toolbar, 2: vertical Toolbar, 3: Toolbar + Popover
	multi := false
	allowEmpty := true
	rtl := false
	disabled := false
	singleSel := "a"
	multiSel := map[string]bool{"a": true}
	var trigRef Ref

	segPrefix := func() string {
		switch hostMode {
		case 1, 2:
			return "root/tb/seg/"
		case 3:
			return "root/tb/pop/seg/"
		default:
			return "root/seg/"
		}
	}

	v := newView(func(*Cx) Element {
		dir := LayoutDirectionLeftToRight
		if rtl {
			dir = LayoutDirectionRightToLeft
		}
		seg := Segmented("seg", singleSel).Label("Control").Disabled(disabled)
		if multi {
			var keys []string
			for _, o := range opts {
				if multiSel[o.key] {
					keys = append(keys, o.key)
				}
			}
			seg.SelectedKeys(keys).AllowEmpty(allowEmpty).OnToggle(func(_ *Cx, key string, on bool) {
				multiSel[key] = on
			})
		} else {
			seg.OnSelect(func(_ *Cx, key string) { singleSel = key })
		}
		for _, o := range opts {
			seg.Add(Segment(o.key, o.title).Icon(o.icon).Tooltip(o.tooltip).Disabled(o.disabled))
		}
		var center Element
		switch hostMode {
		case 1:
			center = Toolbar("tb").Label("Tools").Child(
				Button("open", "Open").Ref(&trigRef),
				seg,
				Button("save", "Save"),
			)
		case 2:
			center = Toolbar("tb").Vertical().Label("VTools").Child(
				Button("open", "Open").Ref(&trigRef),
				seg,
				Button("save", "Save"),
			)
		case 3:
			center = Toolbar("tb").Label("Tools").Child(
				Button("open", "Open").Ref(&trigRef),
				Button("save", "Save"),
				Popover("pop").Label("Tools pop").Trigger(&trigRef).
					OnDismiss(func(*Cx) { hostMode = 1 }).
					Content(seg),
			)
		default:
			center = seg
		}
		return Div().ID("root").LayoutDirection(dir).Column().Gap(8).Child(
			Button("before", "Before"),
			center,
			Button("after", "After"),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 680, Height: 320, verifyIncremental: true})
	defer h.Close()

	keyChoices := []string{"tab", "shift-tab", "left", "right", "up", "down", "home", "end", "space", "enter"}
	for step := range steps {
		switch rng.Intn(10) {
		case 0:
			update(h, v, func() { multi = !multi })
		case 1:
			update(h, v, func() { allowEmpty = !allowEmpty })
		case 2:
			update(h, v, func() { disabled = !disabled })
		case 3:
			update(h, v, func() { rtl = !rtl })
		case 4:
			update(h, v, func() { hostMode = rng.Intn(4) })
		case 5:
			update(h, v, func() {
				idx := rng.Intn(len(opts))
				opts[idx].disabled = !opts[idx].disabled
				opts[idx].icon = icons[rng.Intn(len(icons))]
				if opts[idx].icon != nil && rng.Intn(2) == 0 {
					opts[idx].title = ""
					opts[idx].tooltip = "Tip " + opts[idx].key
				} else {
					opts[idx].title = "Opt " + opts[idx].key
				}
			})
		case 6:
			update(h, v, func() {
				if len(opts) < 5 && rng.Intn(2) == 0 {
					k := string(rune('a' + len(opts)))
					opts = append(opts, segOpt{key: k, title: "Added " + k, icon: icons[rng.Intn(len(icons))]})
				} else if len(opts) > 2 {
					opts = opts[:len(opts)-1]
				}
			})
		case 7:
			o := opts[rng.Intn(len(opts))]
			must(t, h.Click(segPrefix()+o.key))
		case 8:
			o := opts[rng.Intn(len(opts))]
			must(t, h.Hover(segPrefix()+o.key))
		case 9:
			must(t, h.Press(keyChoices[rng.Intn(len(keyChoices))]))
		}
		var checkErr error
		h.do(func() {
			if err := checkSlots(h.w); err != nil {
				checkErr = err
				return
			}
			checkErr = checkHitIndex(h.w.presented, rng)
		})
		if checkErr != nil {
			t.Fatalf("step %d (host=%d multi=%v rtl=%v): %v", step, hostMode, multi, rtl, checkErr)
		}
		noErrors(t, h)
	}
}
