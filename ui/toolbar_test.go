package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/layout"
)

func TestToolbarLayoutAndSemantics(t *testing.T) {
	runModes := func(t *testing.T, fn func(t *testing.T, verify bool)) {
		t.Run("plain", func(t *testing.T) { fn(t, false) })
		t.Run("verify", func(t *testing.T) { fn(t, true) })
	}

	runModes(t, func(t *testing.T, verify bool) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Padding(8).Child(
				Toolbar("horiz").Label("Formatting").Child(
					Button("b", "Bold"),
					Divider(),
					Button("i", "Italic"),
				),
				Toolbar("vert").Vertical().Label("Drawing tools").Gap(6).Padding(4).Child(
					Button("pen", "Pen"),
					Divider(),
					Button("erase", "Erase"),
				),
				Toolbar("dis").Label("Locked").Disabled(true).Child(
					Button("locked", "Locked"),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		horiz := h.Find("root/horiz")
		if horiz == nil || horiz.Role != string(RoleToolbar) || horiz.Label != "Formatting" {
			t.Fatalf("horiz sem = %+v", horiz)
		}
		hn := presentedNode(h, "root/horiz")
		if hn.style.direction != dirRow || hn.style.alignItems != Center || hn.style.gapX != 4 {
			t.Fatalf("horiz style = dir:%v align:%v gap:%v", hn.style.direction, hn.style.alignItems, hn.style.gapX)
		}
		hDiv := hn.children[1]
		if hDiv.bounds.Width != 1 || hDiv.bounds.Height < 20 {
			t.Fatalf("horizontal toolbar divider bounds = %+v", hDiv.bounds)
		}

		vert := h.Find("root/vert")
		if vert == nil || vert.Role != string(RoleToolbar) || vert.Label != "Drawing tools" {
			t.Fatalf("vert sem = %+v", vert)
		}
		vn := presentedNode(h, "root/vert")
		if vn.style.direction != dirColumn || vn.style.alignItems != Center || vn.style.gapY != 6 || vn.style.padding[0] != 4 {
			t.Fatalf("vert style = dir:%v align:%v gapY:%v pad:%v", vn.style.direction, vn.style.alignItems, vn.style.gapY, vn.style.padding[0])
		}
		vDiv := vn.children[1]
		if vDiv.bounds.Height != 1 || vDiv.bounds.Width < 20 {
			t.Fatalf("vertical toolbar divider bounds = %+v", vDiv.bounds)
		}

		if locked := h.Find("root/dis/locked"); locked == nil || !locked.Disabled {
			t.Fatalf("disabled toolbar button = %+v", locked)
		}
	})
}

func TestToolbarEffectiveDirection(t *testing.T) {
	for _, tc := range []struct {
		name string
		bar  *ToolbarElement
		axis string
	}{
		{"Column", Toolbar("tb").Column(), "vertical"},
		{"Row-Vertical", Toolbar("tb").Row().Vertical(), "vertical"},
		{"Horizontal-Column", Toolbar("tb").Horizontal().Column(), "vertical"},
		{"Vertical-Row", Toolbar("tb").Vertical().Row(), "horizontal"},
		{"Column-Horizontal", Toolbar("tb").Column().Horizontal(), "horizontal"},
		{"ColumnReverse", Toolbar("tb").ColumnReverse(), "vertical"},
		{"RowReverse", Toolbar("tb").Vertical().RowReverse(), "horizontal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bar := tc.bar.Label("Tools").Child(Button("a", "A"), Divider(), Button("b", "B"))
			h := headless(t, newView(func(*Cx) Element { return Div().ID("root").Child(bar) }))
			noErrors(t, h)
			const id = "root/tb"
			if h.Find(id).Orientation != tc.axis || findAX(presentAX(t, h), id).Orientation != tc.axis {
				t.Fatalf("expected %s toolbar semantics", tc.axis)
			}
			vertical := tc.axis == "vertical"
			a, b := mustBounds(t, h, id+"/a"), mustBounds(t, h, id+"/b")
			div := presentedNode(h, id).children[1].bounds
			if (a.Y != b.Y) != vertical || (div.Width > div.Height) != vertical {
				t.Fatalf("expected %s layout: A=%v divider=%v B=%v", tc.axis, a, div, b)
			}
			along, across := "right", "down"
			if vertical {
				along, across = across, along
			}
			h.Focus(id + "/a")
			h.Press(across)
			if h.Focused() != id+"/a" {
				t.Fatalf("cross-axis %s moved focus to %q", across, h.Focused())
			}
			h.Press(along)
			if h.Focused() != id+"/b" {
				t.Fatalf("main-axis %s left focus at %q", along, h.Focused())
			}
			noErrors(t, h)
		})
	}
}

func TestToolbarStateStyleDirection(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Column(Toolbar("tb").Label("Tools").Horizontal().
			HoverStyle(func(s *Style) { s.Column() }).
			Child(Button("a", "A"), Button("b", "B")))
	}))
	must(t, h.Hover("tb/a"))
	if h.Find("tb").Orientation != "vertical" || !isToolbarVertical(presentedNode(h, "tb")) {
		t.Fatal("hover direction did not reach semantics and navigation")
	}
	h.MoveAt(350, 250)
	if h.Find("tb").Orientation != "horizontal" || isToolbarVertical(presentedNode(h, "tb")) {
		t.Fatal("toolbar did not return to horizontal")
	}
	noErrors(t, h)
}

func TestToolbarButtonSubtleAndContext(t *testing.T) {
	t.Run("standalone-subtle-states", func(t *testing.T) {
		th := LightTheme()
		checked := false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Gap(6).Child(
				Button("plain", "Plain").Subtle().OnClick(func(*Cx) {}),
				Button("icon", "").Icon(IconEdit).Label("Edit").Subtle(),
				Button("toggle", "Toggle").Subtle().Checked(checked).OnToggle(func(_ *Cx, on bool) { checked = on }),
				Button("primary", "Primary").Subtle().Primary(),
				Button("custom", "Custom").Subtle().Background(RGB(0x112233)).Border(2, RGB(0x445566)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 120, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		plain := presentedNode(h, "root/plain")
		if plain.style.borderW[0] != 0 || plain.style.set[0]&sBg != 0 || plain.style.padding[3] != 8 {
			t.Fatalf("subtle default = border:%v setBg:%v padL:%v", plain.style.borderW[0], plain.style.set[0]&sBg != 0, plain.style.padding[3])
		}
		icon := presentedNode(h, "root/icon")
		if icon.bounds.Width != th.ControlHeight || icon.bounds.Height != th.ControlHeight || icon.style.padding[3] != 0 {
			t.Fatalf("subtle icon bounds = %+v, padL=%v", icon.bounds, icon.style.padding[3])
		}
		primary := presentedNode(h, "root/primary")
		if primary.style.bg != th.AccentFill || primary.style.borderC != th.AccentFill {
			t.Fatalf("primary override lost: bg=%v borderC=%v", primary.style.bg, primary.style.borderC)
		}
		custom := presentedNode(h, "root/custom")
		if custom.style.bg != RGB(0x112233) || custom.style.borderW[0] != 2 {
			t.Fatalf("custom override lost: bg=%v border=%v", custom.style.bg, custom.style.borderW[0])
		}

		plainStyleBg := func(id string) Color {
			var c Color
			h.do(func() {
				f := h.w.presented
				n := f.byID.get(id)
				s := n.style
				if o, ok := f.paintOverrides[n]; ok {
					s = o
				}
				c = s.bg
			})
			return c
		}

		// Hover & press highlight subtle button.
		must(t, h.Hover("root/plain"))
		h.Advance(300 * time.Millisecond)
		if got := plainStyleBg("root/plain"); got != th.SurfaceHover {
			t.Fatalf("subtle hover bg = %v, want %v", got, th.SurfaceHover)
		}
		pt, err := h.center("root/plain")
		if err != nil {
			t.Fatal(err)
		}
		h.PressAt(pt.X, pt.Y)
		h.Advance(300 * time.Millisecond)
		if got := plainStyleBg("root/plain"); got != th.SurfaceActive {
			t.Fatalf("subtle active bg = %v, want %v", got, th.SurfaceActive)
		}
		h.ReleaseAt(pt.X, pt.Y)

		// Toggle checked subtle button has Selection bg without adding border.
		must(t, h.Click("root/toggle"))
		h.Advance(300 * time.Millisecond)
		tog := presentedNode(h, "root/toggle")
		if got := plainStyleBg("root/toggle"); got != th.Selection || tog.style.borderW[0] != 0 {
			t.Fatalf("checked subtle = bg:%v border:%v, want bg=%v border=0", got, tog.style.borderW[0], th.Selection)
		}
	})

	t.Run("toolbar-context-cross-view-and-layers", func(t *testing.T) {
		th := LightTheme()
		inToolbar := true
		siblingTick := 0
		popOpen := true
		innerPathTick := 0
		pathLeaf := newView(func(*Cx) Element {
			return Button("leaf", fmt.Sprintf("Leaf %d", innerPathTick))
		})
		wrappedBtn := newView(func(*Cx) Element {
			return Div().ID("wrap").Row().Gap(4).Child(
				Button("sub", "Sub"),
				Embed(pathLeaf),
			)
		})
		root := newView(func(*Cx) Element {
			if inToolbar {
				return Div().ID("root").Column().Child(
					Text(fmt.Sprintf("tick %d", siblingTick)).ID("tick"),
					Toolbar("tb").Child(
						Button("direct", "Direct"),
						Button("prim", "Save").Primary(),
						Button("cust", "Tag").Background(RGB(0x223344)).Border(1, RGB(0x556677)),
						Embed(wrappedBtn),
						Popover("pop").Label("Tools").Content(
							Button("popbtn", "Popover Btn"),
						),
					),
					Div().Child(Anchored(Div().ID("dlg").Child(Button("layerbtn", "Layer Btn")))),
				)
			}
			_ = popOpen
			return Div().ID("root").Column().Child(
				Text(fmt.Sprintf("tick %d", siblingTick)).ID("tick"),
				Div().ID("plain-row").Row().Child(Embed(wrappedBtn)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 280, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		checkSubtle := func(id string, wantSubtle bool) {
			t.Helper()
			n := presentedNode(h, id)
			if n == nil {
				t.Fatalf("missing node %s", id)
			}
			if wantSubtle {
				if n.style.borderW[0] != 0 || n.style.set[0]&sBg != 0 || n.style.padding[3] != 8 {
					t.Fatalf("%s expected subtle style, got border=%v setBg=%v padL=%v", id, n.style.borderW[0], n.style.set[0]&sBg != 0, n.style.padding[3])
				}
			} else {
				if n.style.borderW[0] != 1 || n.style.bg != th.Surface || n.style.padding[3] != 12 {
					t.Fatalf("%s expected default bordered style, got border=%v bg=%v padL=%v", id, n.style.borderW[0], n.style.bg, n.style.padding[3])
				}
			}
		}

		checkSubtle("root/tb/direct", true)
		checkSubtle("root/tb/wrap/sub", true)
		checkSubtle("root/tb/wrap/leaf", true)
		// Layers declared inside Toolbar do not inherit subtle appearance.
		checkSubtle("root/tb/pop/popbtn", false)
		checkSubtle("root/dlg/layerbtn", false)
		// Explicit Primary & custom styles win inside Toolbar.
		if p := presentedNode(h, "root/tb/prim"); p.style.bg != th.AccentFill {
			t.Fatalf("toolbar Primary bg = %v, want %v", p.style.bg, th.AccentFill)
		}
		if c := presentedNode(h, "root/tb/cust"); c.style.borderW[0] != 1 || c.style.bg != RGB(0x223344) {
			t.Fatalf("toolbar custom style = border:%v bg:%v", c.style.borderW[0], c.style.bg)
		}

		// Reusing outer root keeps wrappedBtn reused while toolbar context holds.
		var reusedBefore int
		h.do(func() { reusedBefore = h.w.reusedViews })
		update(h, root, func() { siblingTick++ })
		noErrors(t, h)
		var reusedAfter int
		h.do(func() { reusedAfter = h.w.reusedViews })
		if reusedAfter <= reusedBefore {
			t.Fatalf("wrapped child view inside toolbar was not reused: %d -> %d", reusedBefore, reusedAfter)
		}
		checkSubtle("root/tb/wrap/sub", true)

		// Path rebuild of inner pathLeaf inside wrappedBtn must retain toolbar context.
		update(h, pathLeaf, func() { innerPathTick++ })
		noErrors(t, h)
		checkSubtle("root/tb/wrap/leaf", true)

		// Moving wrappedBtn out of Toolbar restores default bordered button style.
		update(h, root, func() { inToolbar = false })
		noErrors(t, h)
		checkSubtle("root/plain-row/wrap/sub", false)
		checkSubtle("root/plain-row/wrap/leaf", false)

		// Moving wrappedBtn back into Toolbar switches it back to subtle.
		update(h, root, func() { inToolbar = true })
		noErrors(t, h)
		checkSubtle("root/tb/wrap/sub", true)
		checkSubtle("root/tb/wrap/leaf", true)
	})
}

func TestToolbarEmptyIDWarning(t *testing.T) {
	showEmpty := true
	tick := 0
	v := newView(func(*Cx) Element {
		col := Div().ID("root").Column().Child(Text(fmt.Sprint(tick)).ID("t"))
		if showEmpty {
			col.Child(Toolbar("").Child(Button("a", "Alpha"), Button("b", "Beta")))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true})
	defer h.Close()

	errs := h.Errors()
	if len(errs) != 1 {
		t.Fatalf("initial empty-ID errors = %v, want 1", errs)
	}
	if h.Find("root/a") == nil || h.Find("root/b") == nil {
		t.Fatal("empty-ID toolbar still renders its children")
	}

	// Steady re-render deduplicates the warning and does not remember focus.
	h.Focus("root/b")
	pressKeys(t, h, "tab") // leaves toolbar; empty ID toolbar cannot persist memory
	update(h, v, func() { tick++ })
	if errs := h.Errors(); len(errs) != 1 {
		t.Fatalf("duplicate empty-ID warning reported: %v, want total 1", errs)
	}
	h.do(func() {
		if len(h.w.toolbarFocus) != 0 {
			t.Fatalf("empty-ID toolbar wrote toolbarFocus: %+v", h.w.toolbarFocus)
		}
	})

	// Removing and re-adding triggers warning once again (total 2).
	update(h, v, func() { showEmpty = false })
	update(h, v, func() { showEmpty = true })
	if errs := h.Errors(); len(errs) != 2 {
		t.Fatalf("re-added empty-ID warning = %v, want total 2", errs)
	}
}

func TestToolbarStaticOverflowItems(t *testing.T) {
	t.Run("horizontal-and-vertical-overflow", func(t *testing.T) {
		secondaryHits := 0
		var overflowAction = NewAction("test.toolbar.overflow", Mutate)
		hasSecondary := false
		vertical := false
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Label("Actions").Child(
				Button("a", "Copy"),
				Button("b", "Paste"),
			)
			if vertical {
				tb.Vertical()
			}
			if hasSecondary {
				tb.OverflowItems(
					MenuItem{Title: "Settings", OnSelect: func(*Cx) { secondaryHits++ }},
					MenuItem{Title: "Reset", Action: overflowAction},
				)
			}
			return Div().ID("root").Column().
				On(overflowAction.Handle(func(*Cx) error { secondaryHits += 10; return nil })).
				Child(tb)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		if h.Find("root/tb/overflow") != nil {
			t.Fatal("unexpected overflow button when OverflowItems is empty")
		}

		update(h, v, func() { hasSecondary = true })
		noErrors(t, h)
		ov := h.Find("root/tb/overflow")
		if ov == nil || ov.Label != "More options" || ov.HasPopup != "menu" {
			t.Fatalf("overflow button sem = %+v", ov)
		}

		// Trailing placement in roving order & opens menu with Enter, returning focus on Escape.
		h.Focus("root/tb/a")
		pressKeys(t, h, "right", "right")
		if h.Focused() != "root/tb/overflow" {
			t.Fatalf("focus = %q, want root/tb/overflow", h.Focused())
		}
		pressKeys(t, h, "enter")
		menu := h.Find("root/tb/overflow/menu")
		if menu == nil {
			t.Fatal("overflow menu did not open via Enter")
		}
		pressKeys(t, h, "enter") // selects Settings
		if secondaryHits != 1 || h.Find("root/tb/overflow/menu") != nil {
			t.Fatalf("after select hits=%d menu=%v", secondaryHits, h.Find("root/tb/overflow/menu"))
		}
		if h.Focused() != "root/tb/overflow" {
			t.Fatalf("focus after overflow item = %q, want root/tb/overflow", h.Focused())
		}

		// Action dispatch works from overflow menu too.
		must(t, h.Click("root/tb/overflow"))
		if h.Find("root/tb/overflow/menu") == nil {
			t.Fatal("overflow menu did not open via Click")
		}
		pressKeys(t, h, "down", "down", "enter") // selects Reset
		if secondaryHits != 11 {
			t.Fatalf("after action hits = %d, want 11", secondaryHits)
		}

		// Vertical toolbar: Up/Down moves across overflow button without opening menu; Enter opens it.
		update(h, v, func() { vertical = true })
		noErrors(t, h)
		h.Focus("root/tb/overflow")
		pressKeys(t, h, "down")
		if h.Find("root/tb/overflow/menu") != nil {
			t.Fatal("Down arrow in vertical toolbar opened overflow menu instead of roving")
		}
		if h.Focused() != "root/tb/a" {
			t.Fatalf("Down from vertical overflow focused %q, want root/tb/a", h.Focused())
		}
		pressKeys(t, h, "up")
		if h.Find("root/tb/overflow/menu") != nil || h.Focused() != "root/tb/overflow" {
			t.Fatalf("Up in vertical toolbar failed to rove to overflow: focus=%q menu=%v", h.Focused(), h.Find("root/tb/overflow/menu"))
		}
		pressKeys(t, h, "enter")
		if h.Find("root/tb/overflow/menu") == nil {
			t.Fatal("Enter on vertical toolbar overflow button did not open menu")
		}
		pressKeys(t, h, "escape")
		if h.Focused() != "root/tb/overflow" {
			t.Fatalf("Escape focus = %q, want root/tb/overflow", h.Focused())
		}
	})
}

func TestRovingAndToolbarNavigation(t *testing.T) {
	t.Run("tab-stop-memory-wrap-home-end", func(t *testing.T) {
		disableTwo := false
		showToolbar := true
		var btnThreeRef Ref
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().Gap(8).Child(Button("before", "Before"))
			if showToolbar {
				col.Child(
					Toolbar("tb").Label("Tools").Child(
						Button("b1", "One"),
						Button("b2", "Two").Disabled(disableTwo),
						Text("sep-text").ID("lbl"),
						Button("b3", "Three").Ref(&btnThreeRef),
					),
				)
			}
			col.Child(
				Toolbar("empty").Label("No stops").Child(Text("Label"), Button("dis", "Disabled").Disabled(true)),
				Button("after", "After"),
			)
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Empty/all-disabled toolbar takes 0 Tab stops; populated toolbar takes 1 Tab stop.
		if order := nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)); len(order) != 3 ||
			order[0] != "root/before" || order[1] != "root/tb/b1" || order[2] != "root/after" {
			t.Fatalf("initial focusOrder = %v", order)
		}

		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/tb/b1" {
			t.Fatalf("Tab entered toolbar at %q, want b1", h.Focused())
		}
		// Left wraps to last, Right skips b3? Wait: b2 enabled right now.
		pressKeys(t, h, "right")
		if h.Focused() != "root/tb/b2" {
			t.Fatalf("Right moved to %q, want b2", h.Focused())
		}
		// Vertical keys do not interfere in horizontal toolbar.
		pressKeys(t, h, "down")
		if h.Focused() != "root/tb/b2" {
			t.Fatalf("Down unexpectedly moved horizontal toolbar to %q", h.Focused())
		}

		// Tab away and Shift+Tab back restores remembered b2.
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab exited toolbar to %q, want after", h.Focused())
		}
		must(t, h.Press("shift-tab"))
		if h.Focused() != "root/tb/b2" {
			t.Fatalf("Shift+Tab restored %q, want remembered b2", h.Focused())
		}

		// Home/End jump to first and last, wrapping skips disabled items.
		pressKeys(t, h, "end")
		if h.Focused() != "root/tb/b3" {
			t.Fatalf("End = %q, want b3", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != "root/tb/b1" {
			t.Fatalf("Home = %q, want b1", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != "root/tb/b3" {
			t.Fatalf("Left wrap = %q, want b3", h.Focused())
		}

		// Programmatic focus via Ref updates memory cleanly; disabling remembered falls back to first.
		h.do(func() { btnThreeRef.Focus(&Cx{w: h.w, view: v}) })
		update(h, v, func() { disableTwo = true })
		h.Focus("root/tb/b1")
		pressKeys(t, h, "right") // skips disabled b2
		if h.Focused() != "root/tb/b3" {
			t.Fatalf("Right skipped disabled to %q, want b3", h.Focused())
		}
		// Disable remembered b2 case after memory set to b2:
		update(h, v, func() { disableTwo = false })
		h.Focus("root/tb/b2")
		h.Focus("root/after")
		update(h, v, func() { disableTwo = true })
		must(t, h.Press("shift-tab"))
		if h.Focused() != "root/tb/b1" {
			t.Fatalf("disabled memory fallback = %q, want b1", h.Focused())
		}

		// Removing toolbar prunes its memory entry on commit.
		update(h, v, func() { showToolbar = false })
		h.do(func() {
			if _, ok := h.w.toolbarFocus["root/tb"]; ok {
				t.Fatalf("toolbarFocus retained removed toolbar key: %+v", h.w.toolbarFocus)
			}
		})
	})

	t.Run("rtl-and-vertical", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Toolbar("rtl").LayoutDirection(LayoutDirectionRightToLeft).Label("RTL bar").
					OverflowItems(MenuItem{Title: "Extra"}).
					Child(Button("first", "First"), Button("second", "Second")),
				Toolbar("vert").Vertical().LayoutDirection(LayoutDirectionRightToLeft).Label("Vert bar").Child(
					Button("v1", "V1"), Button("v2", "V2"),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// In RTL horizontal toolbar, overflow is at visual left (trailing end).
		firstB := presentedNode(h, "root/rtl/first").bounds
		ovB := presentedNode(h, "root/rtl/overflow").bounds
		if ovB.X >= firstB.X {
			t.Fatalf("RTL overflow X=%v should be left of first X=%v", ovB.X, firstB.X)
		}
		h.Focus("root/rtl/first")
		pressKeys(t, h, "left") // logical Next in RTL -> second
		if h.Focused() != "root/rtl/second" {
			t.Fatalf("RTL Left moved to %q, want second", h.Focused())
		}
		pressKeys(t, h, "end")
		if h.Focused() != "root/rtl/overflow" {
			t.Fatalf("RTL End moved to %q, want overflow", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != "root/rtl/first" {
			t.Fatalf("RTL Home moved to %q, want first", h.Focused())
		}

		// Vertical toolbar uses Up/Down regardless of RTL.
		h.Focus("root/vert/v1")
		pressKeys(t, h, "down")
		if h.Focused() != "root/vert/v2" {
			t.Fatalf("vert Down = %q, want v2", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != "root/vert/v2" {
			t.Fatalf("vert Left unexpectedly moved focus to %q", h.Focused())
		}
	})

	t.Run("nested-groups-derailment-and-child-key-protection", func(t *testing.T) {
		mode := 0
		query := "abc"
		sliderVal := float32(50)
		activeTab := "t1"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(6).Child(
				Button("before", "Before"),
				Toolbar("outer").Label("Outer").Child(
					Div().Row().Gap(4).Child(Button("b1", "B1")),
					RadioGroup("rg", mode).Label("Mode").Row().OnSelect(func(_ *Cx, val int) { mode = val }).Child(
						Radio("m0", 0).Text("Zero"),
						Radio("m1", 1).Text("One"),
					),
					Segmented("seg", "s1").Label("Seg").Option("s0", "S0").Option("s1", "S1"),
					Toolbar("inner").Vertical().Label("Inner vertical").Child(
						Button("iv1", "IV1"), Button("iv2", "IV2"),
					),
					TextField("tf", query).OnChange(func(_ *Cx, s string) { query = s }).Width(80),
					Slider("sl", sliderVal, 0, 100).Label("Slide").OnChange(func(_ *Cx, x float32) { sliderVal = x }),
					Tabs("tabs", activeTab).OnSelect(func(_ *Cx, k string) { activeTab = k }).Tab("t1", "T1").Tab("t2", "T2"),
					DateField("df", DateOf(2026, time.November, 29)).CalendarButton(false).Locale(Locale{RegionalFormat: "en-US"}),
					WebView("wv").Size(40),
					Button("b2", "B2"),
				),
				Button("after", "After"),
				RadioGroup("standalone", 0).Label("Alone").Child(
					Radio("a0", 0).Text("A0"),
					Radio("a1", 1).Text("A1"),
				),
				Button("endbtn", "EndBtn"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 960, Height: 300, ManualClock: true})
		defer h.Close()
		noErrors(t, h)

		// Outer toolbar takes exactly 1 Tab stop even with nested Div/RadioGroup/Segmented/vertical Toolbar.
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/outer/b1" {
			t.Fatalf("Tab into outer toolbar = %q", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab out of outer toolbar = %q, want root/after", h.Focused())
		}

		// RadioGroup inside Toolbar: Left/Right stay inside RadioGroup and select; Home/End jump to outer Toolbar ends.
		h.Focus("root/outer/rg/m0")
		pressKeys(t, h, "right")
		if h.Focused() != "root/outer/rg/m1" || mode != 1 {
			t.Fatalf("nested radio Right: focus=%q mode=%d", h.Focused(), mode)
		}
		pressKeys(t, h, "end")
		if h.Focused() != "root/outer/b2" {
			t.Fatalf("End from nested RadioGroup went to %q, want root/outer/b2", h.Focused())
		}

		// Segmented inside Toolbar works identically.
		h.Focus("root/outer/seg/s1")
		pressKeys(t, h, "home")
		if h.Focused() != "root/outer/b1" {
			t.Fatalf("Home from nested Segmented went to %q, want root/outer/b1", h.Focused())
		}

		// Derailment guard: clicking unselected standalone radio a1 or nested unselected radio still Tabs to next sibling!
		must(t, h.Click("root/standalone/a1"))
		pressKeys(t, h, "tab")
		if h.Focused() != "root/endbtn" {
			t.Fatalf("Tab from unselected standalone radio = %q, want root/endbtn", h.Focused())
		}
		// Focus non-stop unselected radio inside outer toolbar when another radio is checked -> Tab exits to after.
		must(t, h.Click("root/outer/rg/m0")) // checked=1 becomes m0; focus m0, then switch mode externally or focus m1
		h.Focus("root/outer/rg/m1")          // m1 is not radioStop(rg) while m0 is checked; outer rovingStop falls back to groupMatch
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab from derailed nested radio inside toolbar = %q, want root/after", h.Focused())
		}

		// Vertical inner toolbar inside horizontal outer toolbar: Up/Down stays vertical inside inner, Left/Right moves outer.
		h.Focus("root/outer/inner/iv1")
		pressKeys(t, h, "down")
		if h.Focused() != "root/outer/inner/iv2" {
			t.Fatalf("inner vertical Down = %q, want iv2", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != "root/outer/seg/s1" {
			t.Fatalf("Left from inner vertical toolbar = %q, want seg/s1 stop", h.Focused())
		}

		// Child controls preserve arrow and Home/End keys!
		h.Focus("root/outer/tf")
		pressKeys(t, h, "home", "right")
		if h.Focused() != "root/outer/tf" {
			t.Fatalf("TextField lost focus to toolbar: %q", h.Focused())
		}
		h.Focus("root/outer/sl")
		pressKeys(t, h, "left", "home")
		if h.Focused() != "root/outer/sl" || sliderVal != 0 {
			t.Fatalf("Slider arrow/home broken: focus=%q val=%v", h.Focused(), sliderVal)
		}
		h.Focus("root/outer/tabs")
		pressKeys(t, h, "right")
		if h.Focused() != "root/outer/tabs" || activeTab != "t2" {
			t.Fatalf("Tabs arrow broken: focus=%q activeTab=%q", h.Focused(), activeTab)
		}
		h.Focus("root/outer/df/month")
		pressKeys(t, h, "right")
		if h.Focused() != "root/outer/df/day" {
			t.Fatalf("DateField lost arrow focus: %q, want root/outer/df/day", h.Focused())
		}
		h.Focus("root/outer/wv")
		pressKeys(t, h, "right", "home", "end")
		if h.Focused() != "root/outer/wv" {
			t.Fatalf("WebView lost arrow/Home/End focus: %q", h.Focused())
		}
	})

	t.Run("popover-and-layer-isolation", func(t *testing.T) {
		var trigRef Ref
		showPop := true
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Label("Actions").Child(
				Button("a", "A").Ref(&trigRef),
				Button("b", "B"),
			)
			if showPop {
				tb.Child(
					Popover("pop").Label("Details").Trigger(&trigRef).OnDismiss(func(*Cx) { showPop = false }).
						Content(Column(Button("p1", "P1"), Button("p2", "P2")).Gap(4)),
				)
			}
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				tb,
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 300, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Trigger button a is stop: Tab order is before -> a -> pop/p1 -> pop/p2 -> after.
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != "root/tb/a" {
			t.Fatalf("step 1 focus = %q", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/tb/pop/p1" {
			t.Fatalf("Tab into popover = %q, want pop/p1", h.Focused())
		}
		// Toolbar arrow keys and Home/End must NOT steal keys from inside Popover.
		pressKeys(t, h, "left", "home")
		if h.Focused() != "root/tb/pop/p1" {
			t.Fatalf("Popover inside toolbar lost focus to toolbar arrows: %q", h.Focused())
		}
		// Focusing Popover button must NOT overwrite toolbarFocus["root/tb"].
		h.do(func() {
			if got := h.w.toolbarFocus["root/tb"]; got != "root/tb/a" {
				t.Fatalf("toolbarFocus polluted by popover focus: %q", got)
			}
		})
		pressKeys(t, h, "tab", "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab out of popover = %q, want after", h.Focused())
		}

		// Arrow toolbar stop away from trigger A -> B while Popover stays open:
		// Toolbar remains 1 Tab stop (B) AND open Popover stays in Tab order!
		h.Focus("root/tb/a")
		pressKeys(t, h, "right")
		if h.Focused() != "root/tb/b" {
			t.Fatalf("toolbar arrowed to %q, want b", h.Focused())
		}
		order := nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus))
		// Popover is spliced after its trigger node a (so after a is skipped, pop appears inside tb region, b appears as tb stop, then after).
		wantContains := []string{"root/before", "root/tb/b", "root/tb/pop/p1", "root/tb/pop/p2", "root/after"}
		if len(order) != len(wantContains) {
			t.Fatalf("focusOrder len=%d (%v), want %v", len(order), order, wantContains)
		}
		for _, want := range wantContains {
			found := false
			for _, got := range order {
				if got == want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("focusOrder %v missing %q", order, want)
			}
		}
	})
}

func TestToolbarPopoverFocusReturn(t *testing.T) {
	var trigger Ref
	open, more := false, true
	v := newView(func(*Cx) Element {
		group := Div().ID("group").Child(Button("a", "A").Ref(&trigger))
		if open {
			group.Child(Popover("pop").Label("Details").Trigger(&trigger).
				OnDismiss(func(*Cx) { open = false }).Content(Button("inside", "Inside")))
		}
		tb := Toolbar("tb").Label("Actions").Child(group, Button("b", "B"))
		if more {
			tb.OverflowItems(MenuItem{Title: "Settings"})
		}
		return Column(tb)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	for _, closeBy := range []string{"escape", "programmatic"} {
		h.Focus("tb/group/a")
		update(h, v, func() { open = true })
		pressKeys(t, h, "right", "shift-tab")
		var remembered string
		h.do(func() { remembered = h.w.toolbarFocus["tb"] })
		if got := h.Focused(); got != "tb/group/pop/inside" || remembered != "tb/b" {
			t.Fatalf("before %s: focus %q, toolbar memory %q", closeBy, got, remembered)
		}
		if closeBy == "escape" {
			pressKeys(t, h, "escape")
		} else {
			update(h, v, func() { open = false })
		}
		if got := h.Focused(); got != "tb/group/a" || h.Find("tb/group/pop") != nil {
			t.Fatalf("after %s: focus %q, want the trigger", closeBy, got)
		}
	}

	// Losing a real overflow menu still falls back to the surviving toolbar.
	h.Focus("tb/overflow")
	pressKeys(t, h, "enter")
	if got := h.Focused(); got != "tb/overflow/menu" {
		t.Fatalf("overflow menu focus = %q", got)
	}
	update(h, v, func() { more = false })
	if got := h.Focused(); got != "tb/group/a" || h.Find("tb/overflow/menu") != nil {
		t.Fatalf("after removing overflow: focus %q, want first toolbar item", got)
	}
	noErrors(t, h)
}

func TestToolbarNonScrollClipAndMigration(t *testing.T) {
	t.Run("vertical-page-scroll-does-not-clip-toolbar", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(
				Div().ID("page").Column().OverflowYScroll().Grow(1).Child(
					Toolbar("tb").OverflowMode(ToolbarOverflowNone).Label("Top").Child(
						Button("b1", "One"), Button("b2", "Two"),
					),
					Div().Height(1200).Width(100),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/page/tb/b1")
		must(t, h.Scroll("root/page", 500)) // scrolls toolbar off top of viewport
		if h.Focused() != "root/page/tb/b1" {
			t.Fatalf("page vertical scroll cleared toolbar focus: %q", h.Focused())
		}
		if len(h.w.presented.focusOrderWith(h.w.toolbarFocus)) == 0 {
			t.Fatal("toolbar vanished from focusOrder when page vertically scrolled offscreen")
		}
	})

	t.Run("overflow-x-scroll-keeps-offscreen-items", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).OverflowXScroll().Width(120).Label("ScrollBar").Child(
					Button("b1", "Alpha").Width(70),
					Button("b2", "Beta").Width(70),
					Button("b3", "Gamma").Width(70),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, ManualClock: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/tb/b1")
		pressKeys(t, h, "end")
		if h.Focused() != "root/tb/b3" {
			t.Fatalf("OverflowXScroll skipped offscreen b3: focus=%q", h.Focused())
		}
		tb := presentedNode(h, "root/tb")
		if tb.scroll.X <= 0 {
			t.Fatalf("arrowing to offscreen b3 did not scroll toolbar horizontally: scroll=%+v", tb.scroll)
		}
	})

	t.Run("overflow-hidden-skips-clipped-and-relocates-focus", func(t *testing.T) {
		tbWidth := float32(300)
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).OverflowHidden().Width(tbWidth).Label("Clipped").Child(
					Button("b1", "Alpha").Width(80),
					Button("b2", "Beta").Width(80),
					Button("b3", "Gamma").Width(80),
				),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/tb/b3")
		// Shrink container to 82px: b1 fits; b2 (from X=84) and b3 are completely clipped out.
		update(h, v, func() { tbWidth = 82 })
		noErrors(t, h)

		if h.Focused() != "root/tb/b1" {
			t.Fatalf("clipped b3 relocated to %q, want b1", h.Focused())
		}
		if !h.w.focusVisible {
			t.Fatal("clipped focus relocation lost focusVisible")
		}
		// Right arrow cannot reach clipped b2/b3 (stays on b1).
		pressKeys(t, h, "right")
		if h.Focused() != "root/tb/b1" {
			t.Fatalf("arrow moved to clipped item: %q", h.Focused())
		}
		// Zero width clips all items: toolbar drops from Tab order and focus clears.
		update(h, v, func() { tbWidth = 0 })
		if h.Focused() != "" {
			t.Fatalf("all-clipped toolbar kept focus %q", h.Focused())
		}
		if order := nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)); len(order) != 2 ||
			order[0] != "root/before" || order[1] != "root/after" {
			t.Fatalf("all-clipped focusOrder = %v, want [before after]", order)
		}
	})

	t.Run("composing-not-interrupted-on-clip-relocate", func(t *testing.T) {
		tbWidth := float32(300)
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).OverflowHidden().Width(tbWidth).Label("Clipped").Child(
					Button("b1", "Alpha").Width(80),
					Button("b2", "Beta").Width(80),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, ManualClock: true})
		defer h.Close()
		h.Focus("root/tb/b2")
		h.do(func() { h.w.composing = true })
		update(h, v, func() { tbWidth = 90 })
		if h.Focused() != "root/tb/b2" {
			t.Fatalf("composing focus unexpectedly relocated to %q", h.Focused())
		}
	})
}

func TestToolbarSteadyFrameZeroAllocs(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Toolbar("tb").Label("Tools").OverflowItems(MenuItem{Title: "Settings"}).Child(
				Button("b1", "1"), Button("b2", "2"), Button("b3", "3"), Button("b4", "4"),
				Button("b5", "5"), Button("b6", "6"), Button("b7", "7"), Button("b8", "8"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 200, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	h.Focus("root/tb/b4")
	h.do(func() {
		f := h.w.presented
		b4 := f.byID.get("root/tb/b4")
		tb := f.byID.get("root/tb")
		c := h.w.views[v].build
		b := &builder{w: h.w, tree: h.w.tree, f: f, toolbars: make([]builtToolbar, 0, 1)}
		if allocs := testing.AllocsPerRun(100, func() {
			b.toolbars = b.toolbars[:0]
			b.collectViewToolbars(c, nil)
			b.prepareToolbarsForLayout(0, nil)
			b.enqueueOpenToolbarOverflowLayers(0, 0)
			h.w.recordToolbarFocus(f, "root/tb/b4")
			h.w.pruneToolbarFocus(f)
			h.w.commitToolbarWarnings()
			h.w.relocateClippedToolbarFocus(f, b4)
			h.w.closeGoneToolbarOverflowMenus(f)
			if stop := f.rovingStop(tb, h.w.toolbarFocus); stop != b4 {
				t.Fatalf("stop = %v", stop)
			}
			_ = f.toolbarItemClipped(b4)
		}); allocs != 0 {
			t.Fatalf("steady toolbar runtime helpers allocated %.2f times per run, want 0", allocs)
		}
	})

	t.Run("steady-reuse-dynamic-overflow-no-rebuild", func(t *testing.T) {
		var tick int
		barView := newView(func(*Cx) Element {
			return Toolbar("tb").Label("Tools").Child(
				Button("b1", "Alpha"), Button("b2", "Beta"), Button("b3", "Gamma"), Button("b4", "Delta"),
				Button("b5", "Epsilon"), Button("b6", "Zeta"),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Text(fmt.Sprintf("tick:%d", tick)).ID("tick"),
				Div().ID("wrap").Width(600).Child(Embed(barView)),
			)
		})
		hr := NewHeadless(root, HeadlessOptions{Width: 700, Height: 240, ManualClock: true, verifyIncremental: true})
		defer hr.Close()
		noErrors(t, hr)
		if hr.Find("root/wrap/tb/overflow") != nil {
			t.Fatal("unexpected overflow button inside wide wrapper")
		}
		var rebuiltBefore, reusedBefore, gotRebuilt, gotReused int
		hr.do(func() {
			rebuiltBefore, reusedBefore = hr.w.rebuiltViews, hr.w.reusedViews
		})
		update(hr, root, func() { tick++ })
		hr.do(func() {
			gotRebuilt = hr.w.rebuiltViews - rebuiltBefore
			gotReused = hr.w.reusedViews - reusedBefore
		})
		if gotRebuilt != 1 || gotReused <= 0 {
			t.Fatalf("steady outer update rebuilt=%d reused=%d, want rebuilt=1 reused>0 (barView reused)", gotRebuilt, gotReused)
		}
	})
}

func TestToolbarPrivateOverflowAgent(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(Div().Width(80).Child(Toolbar("tb").Label("Tools").Child(
			Button("plain", "Secret button").Private(),
			Button("toggle", "Secret toggle").Checked(true).Private(),
			Button("parent", "Secret menu").Private().Menu(MenuItem{ID: "sub", Title: "Secret child"}),
			ToolbarItem(Div().Width(150).Child(Div().Child(Text("Secret text").Private()))).
				Overflow(MenuItem{ID: "nested", Title: "Secret text"},
					MenuRadioGroup("modes", 0).Item(0, MenuItem{ID: "mode", Title: "Secret mode"}).OnSelect(func(*Cx, int) {})),
			Button("public", "Public button"),
		)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 360, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	low, high := hello(t, h, agent.CapRead), hello(t, h, agent.CapSensitive)
	const menu = "root/tb/overflow/menu/"
	must(t, h.Click("root/tb/overflow"))
	check := func(ids ...string) {
		t.Helper()
		redacted, err := low.Observe(agent.ObserveParams{})
		must(t, err)
		full, err := high.Observe(agent.ObserveParams{})
		must(t, err)
		for _, id := range ids {
			a, b := redacted.Tree.Find(menu+id), full.Tree.Find(menu+id)
			if a == nil || !a.Private || a.Label != "" || b == nil || !strings.HasPrefix(b.Label, "Secret") {
				t.Fatalf("%s: redacted=%+v sensitive=%+v", id, a, b)
			}
		}
		if p := redacted.Tree.Find(menu + "public"); p == nil || p.Private || p.Label != "Public button" {
			t.Fatalf("public sibling: %+v", p)
		}
	}
	check("plain", "toggle", "parent", "nested", "modes/mode")
	t.Run("pixels", func(t *testing.T) {
		masked, visible := agentScreenshotImage(t, low), agentScreenshotImage(t, high)
		c := LightTheme().Text
		for _, id := range []string{"plain", "toggle", "parent", "nested"} {
			b := h.Find(menu + id).Bounds
			x, y := int(b[0])+4, int(b[1]+b[3]/2)
			got := masked.RGBAAt(x, y)
			if got.R != quantize8(c.R) || got.G != quantize8(c.G) || got.B != quantize8(c.B) || got == visible.RGBAAt(x, y) {
				t.Errorf("%s: masked=%v sensitive=%v", id, got, visible.RGBAAt(x, y))
			}
		}
	})
	must(t, h.Click(menu+"parent"))
	check("parent/menu/sub")
	noErrors(t, h)
}

func TestToolbarDynamicOverflow(t *testing.T) {
	act := NewAction("test.toolbar.dual", Mutate)
	subAct := NewAction("test.toolbar.sub", Mutate)
	runModes := func(t *testing.T, fn func(t *testing.T, verify bool)) {
		t.Run("plain", func(t *testing.T) { fn(t, false) })
		t.Run("verify", func(t *testing.T) { fn(t, true) })
	}

	runModes(t, func(t *testing.T, verify bool) {
		var boxW float32 = 620
		bold := false
		toggleHits, dualClickHits, dualActionHits, subHits := 0, 0, 0, 0

		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).
				On(act.Handle(func(*Cx) error { dualActionHits++; return nil })).
				On(subAct.Handle(func(*Cx) error { subHits++; return nil })).
				Child(
					Div().ID("host").Width(boxW).Child(
						Toolbar("tb").Label("Editor").Child(
							Button("b1", "New file").OnClick(func(*Cx) {}),
							Button("b2", "Bold").Checked(bold).OnToggle(func(_ *Cx, on bool) {
								bold = on
								toggleHits++
							}),
							Button("b3", "Export").
								OnClick(func(*Cx) { dualClickHits++ }).
								Action(act),
							Button("b4", "Align").Menu(
								MenuItem{ID: "left", Title: "Left", Action: subAct},
								MenuItem{ID: "right", Title: "Right"},
							),
						),
					),
				)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 260, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		// Wide: all items stay on primary bar, zero overflow button.
		if h.Find("root/host/tb/overflow") != nil || h.Find("root/host/tb/b4") == nil {
			t.Fatalf("wide state wrong: b4=%v overflow=%v", h.Find("root/host/tb/b4"), h.Find("root/host/tb/overflow"))
		}

		// Measure exact pass-through threshold (last item just fits -> pops back without overflow button).
		var totalNeeded float32
		h.do(func() {
			tb := h.w.presented.byID.get("root/host/tb")
			first := tb.children[0].bounds.X
			last := h.w.presented.byID.get("root/host/tb/b4")
			totalNeeded = (last.bounds.X + last.bounds.Width) - first
		})

		// Slightly narrower than totalNeeded: last item (b4) overflows and overflow button appears.
		update(h, v, func() { boxW = totalNeeded - 10 })
		noErrors(t, h)
		if h.Find("root/host/tb/b4") != nil || h.Find("root/host/tb/overflow") == nil {
			t.Fatalf("expected only b4 to overflow at width %.1f: b3=%v b4=%v ov=%v",
				boxW, h.Find("root/host/tb/b3"), h.Find("root/host/tb/b4"), h.Find("root/host/tb/overflow"))
		}

		// Grow slightly back past totalNeeded: last item pops back directly via pass-through rule.
		update(h, v, func() { boxW = totalNeeded + 1 })
		noErrors(t, h)
		if h.Find("root/host/tb/b4") == nil || h.Find("root/host/tb/overflow") != nil {
			t.Fatalf("expected direct pop-back when widened to %.1f: b4=%v ov=%v",
				boxW, h.Find("root/host/tb/b4"), h.Find("root/host/tb/overflow"))
		}

		// Shrink narrow enough so b2, b3, b4 overflow (testing toggle, dual click+action, submenu).
		update(h, v, func() { boxW = 140 })
		noErrors(t, h)
		if h.Find("root/host/tb/b1") == nil || h.Find("root/host/tb/b2") != nil || h.Find("root/host/tb/b3") != nil || h.Find("root/host/tb/b4") != nil || h.Find("root/host/tb/overflow") == nil {
			t.Fatalf("unexpected narrow bar children: b1=%v b2=%v b3=%v b4=%v ov=%v",
				h.Find("root/host/tb/b1"), h.Find("root/host/tb/b2"), h.Find("root/host/tb/b3"), h.Find("root/host/tb/b4"), h.Find("root/host/tb/overflow"))
		}

		// Activate toggle button projection inside overflow menu.
		must(t, h.Click("root/host/tb/overflow"))
		b2Menu := h.Find("root/host/tb/overflow/menu/b2")
		if b2Menu == nil || b2Menu.Role != string(RoleMenuItemCheckbox) || b2Menu.Checked == nil || *b2Menu.Checked {
			t.Fatalf("projected toggle item = %+v", b2Menu)
		}
		must(t, h.Click("root/host/tb/overflow/menu/b2"))
		if !bold || toggleHits != 1 {
			t.Fatalf("after overflow toggle: bold=%v toggleHits=%d", bold, toggleHits)
		}

		// Reopen and verify checked state reflects updated prop; trigger dual click+action b3.
		must(t, h.Click("root/host/tb/overflow"))
		b2Menu = h.Find("root/host/tb/overflow/menu/b2")
		if b2Menu == nil || b2Menu.Checked == nil || !*b2Menu.Checked {
			t.Fatalf("projected toggle did not update checked: %+v", b2Menu)
		}
		must(t, h.Click("root/host/tb/overflow/menu/b3"))
		if dualClickHits != 1 || dualActionHits != 1 {
			t.Fatalf("dual dispatch hits = click:%d action:%d, want 1/1", dualClickHits, dualActionHits)
		}

		// Verify submenu projection on b4 and action dispatch inside submenu.
		must(t, h.Click("root/host/tb/overflow"))
		must(t, h.Click("root/host/tb/overflow/menu/b4"))
		must(t, h.Click("root/host/tb/overflow/menu/b4/menu/left"))
		if subHits != 1 {
			t.Fatalf("projected submenu action hits = %d, want 1", subHits)
		}

		// Restore full width: everything comes back, overflow disappears.
		update(h, v, func() { boxW = 620 })
		noErrors(t, h)
		if h.Find("root/host/tb/overflow") != nil || h.Find("root/host/tb/b4") == nil || h.Find("root/host/tb/b2") == nil {
			t.Fatal("items did not return cleanly after restoring width")
		}
	})

	t.Run("missing-title-button-warns-once-and-ignores-tooltip", func(t *testing.T) {
		tick := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(110).Child(
				Toolbar("tb").Label("Tools").Child(
					Button("keep", "Keep action"),
					Button("unnamed", "").Tooltip("Tooltip must not be borrowed"),
					Button("tick", fmt.Sprintf("T%d", tick)),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
		defer h.Close()
		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "needs Label or text for overflow menu") {
			t.Fatalf("expected 1 missing-title warning, got %v", errs)
		}
		// Headless.Errors accumulates window errors; verify the count stays 1 on subsequent renders.
		update(h, v, func() { tick++ })
		if errs := h.Errors(); len(errs) != 1 {
			t.Fatalf("unexpected duplicate warnings (total=%d): %v", len(errs), errs)
		}
		must(t, h.Click("root/tb/overflow"))
		it := h.Find("root/tb/overflow/menu/unnamed")
		if it == nil || it.Label != "unnamed" {
			t.Fatalf("projected fallback item = %+v, want Label=\"unnamed\"", it)
		}
	})
}

func TestToolbarDividerAndSpacerOverflow(t *testing.T) {
	var hostW float32 = 420
	hasStatic := true
	v := newView(func(*Cx) Element {
		tb := Toolbar("tb").Label("Format").Child(
			Button("b1", "One"),
			Divider(),
			Divider(),
			Spacer(),
			Button("b2", "Two"),
			Divider(),
			Button("b3", "Three"),
			Spacer(),
			Button("b4", "Four"),
		)
		if hasStatic {
			tb.OverflowItems(MenuItem{ID: "extra", Title: "Customize"})
		}
		return Div().ID("root").Column().Padding(4).Child(
			Div().ID("host").Width(hostW).Child(tb),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Narrow so b3 and b4 move to overflow, leaving b1, Divider, b2 (and middle Spacer) on bar,
	// without leading/trailing/consecutive dividers on either primary bar or menu.
	update(h, v, func() { hostW = 190 })
	noErrors(t, h)

	h.do(func() {
		tb := h.w.presented.byID.get("root/host/tb")
		if len(tb.children) < 4 {
			t.Fatalf("unexpected primary child count %d", len(tb.children))
		}
		// Primary bar must not end with a divider right before overflow or have consecutive dividers.
		prevDiv := false
		for i, c := range tb.children {
			isDiv := c.style.bg != (Color{}) && c.bounds.Width == 1
			if isDiv && (i == 0 || prevDiv || i == len(tb.children)-1 || tb.children[i+1].id == "root/host/tb/overflow") {
				t.Fatalf("dangling or consecutive primary divider at slot %d (prev=%v nextID=%q)", i, prevDiv, tb.children[min(i+1, len(tb.children)-1)].id)
			}
			prevDiv = isDiv
		}
	})

	must(t, h.Click("root/host/tb/overflow"))
	h.do(func() {
		menu := h.w.presented.byID.get("root/host/tb/overflow/menu")
		if menu == nil || len(menu.children) < 3 {
			t.Fatalf("unexpected overflow menu children: %v", menu)
		}
		isSep := func(n *node) bool { return n.role == RoleNone && n.bounds.Height == 1 }
		if isSep(menu.children[0]) || isSep(menu.children[len(menu.children)-1]) {
			t.Fatalf("overflow menu has leading/trailing separator: count=%d", len(menu.children))
		}
		for i := 1; i < len(menu.children); i++ {
			if isSep(menu.children[i-1]) && isSep(menu.children[i]) {
				t.Fatalf("overflow menu has consecutive separators at %d", i)
			}
		}
	})
}

func TestToolbarItemPriorityPinAndOverflow(t *testing.T) {
	var hostW float32 = 520
	mode := 0
	var search string
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Padding(8).Child(
			Div().ID("host").Width(hostW).Child(
				Toolbar("tb").Label("Tools").Child(
					ToolbarItem(Button("high", "Save")).Priority(ToolbarPriorityHigh),
					Button("def1", "Copy"),
					ToolbarItem(TextField("pin-search", search).OnChange(func(_ *Cx, s string) { search = s }).Width(90)).Pin(),
					ToolbarItem(
						RadioGroup("mode", mode).Row().Label("View").
							OnSelect(func(_ *Cx, val int) { mode = val }).
							Child(Radio("list", 0).Text("List"), Radio("grid", 1).Text("Grid")),
					).Priority(ToolbarPriorityLow).Overflow(
						MenuRadioGroup("mode", mode).
							Item(0, MenuItem{ID: "list", Title: "List"}).
							Item(1, MenuItem{ID: "grid", Title: "Grid"}).
							OnSelect(func(_ *Cx, val int) { mode = val }),
					),
					Button("def2", "Share"),
					// Direct custom element (not wrapped) stays fixed without warning.
					Div().ID("badge").Width(24).Height(20),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Narrow enough to shed low-priority RadioGroup first, while High, Default, Pin, and unwrapped badge stay.
	update(h, v, func() { hostW = 330 })
	noErrors(t, h)
	if h.Find("root/host/tb/mode") != nil || h.Find("root/host/tb/pin-search") == nil ||
		h.Find("root/host/tb/high") == nil || h.Find("root/host/tb/def2") == nil || h.Find("root/host/tb/badge") == nil {
		t.Fatalf("priority shedding order mismatch: mode=%v pin=%v high=%v def2=%v badge=%v",
			h.Find("root/host/tb/mode"), h.Find("root/host/tb/pin-search"), h.Find("root/host/tb/high"), h.Find("root/host/tb/def2"), h.Find("root/host/tb/badge"))
	}

	// Atomically projected MenuRadioGroup inside overflow menu updates mode.
	must(t, h.Click("root/host/tb/overflow"))
	must(t, h.Click("root/host/tb/overflow/menu/mode/grid"))
	if mode != 1 {
		t.Fatalf("mode = %d after overflow MenuRadioGroup click, want 1", mode)
	}

	// Tighter width sheds def2 before def1 (same priority trailing-first), keeping Pinned search and High Save.
	update(h, v, func() { hostW = 260 })
	noErrors(t, h)
	if h.Find("root/host/tb/def2") != nil || h.Find("root/host/tb/def1") == nil || h.Find("root/host/tb/pin-search") == nil || h.Find("root/host/tb/high") == nil {
		t.Fatalf("trailing same-priority / Pin behavior wrong at 260px: high=%v def1=%v def2=%v pin=%v",
			h.Find("root/host/tb/high"), h.Find("root/host/tb/def1"), h.Find("root/host/tb/def2"), h.Find("root/host/tb/pin-search"))
	}

	t.Run("unprojectable-wrapped-item-warns-once-and-stays-fixed", func(t *testing.T) {
		var boxW float32 = 120
		var query string
		w := newView(func(*Cx) Element {
			return Div().ID("root").Width(boxW).Child(
				Toolbar("tb").Label("Tools").Child(
					ToolbarItem(TextField("raw", query).OnChange(func(_ *Cx, s string) { query = s }).Width(80)).Priority(ToolbarPriorityLow),
					Button("extra", "Extra action"),
				),
			)
		})
		hw := NewHeadless(w, HeadlessOptions{Width: 200, Height: 180, ManualClock: true})
		defer hw.Close()
		errs := hw.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "needs Overflow(...), Pin(), or Button") {
			t.Fatalf("expected 1 unprojectable warning, got %v", errs)
		}
		if hw.Find("root/tb/raw") == nil {
			t.Fatal("unprojectable ToolbarItem must fall back to remaining on primary bar")
		}
		update(hw, w, func() { boxW = 100 })
		if errs := hw.Errors(); len(errs) != 1 {
			t.Fatalf("unexpected duplicate unprojectable warning (total=%d): %v", len(errs), errs)
		}
	})
}

func TestToolbarOverflowFocusAndMenuLifecycle(t *testing.T) {
	var hostW float32 = 420
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Padding(8).Child(
			Div().ID("host").Width(hostW).Child(
				Toolbar("tb").Label("Actions").Child(
					Button("b1", "One").Width(64),
					Button("b2", "Two").Width(64),
					Button("b3", "Three").Width(64),
					Button("b4", "Four").Width(64),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Focus trailing item b4, then shrink so b3+b4 overflow: focus migrates to nearest surviving preceding item (b2).
	h.Focus("root/host/tb/b4")
	update(h, v, func() { hostW = 195 })
	noErrors(t, h)
	if h.Find("root/host/tb/b3") != nil || h.Find("root/host/tb/b4") != nil {
		t.Fatalf("expected b3 and b4 to overflow at 195px")
	}
	if h.Focused() != "root/host/tb/b2" {
		t.Fatalf("focus after focused item overflowed = %q, want root/host/tb/b2", h.Focused())
	}

	// Open overflow menu (focus moves inside menu), then widen bar back to full width:
	// menu must close cleanly and focus returns to surviving toolbar without reopening on later shrink!
	must(t, h.Click("root/host/tb/overflow"))
	if h.Find("root/host/tb/overflow/menu") == nil {
		t.Fatal("expected overflow menu to open")
	}
	pressKeys(t, h, "down")
	if !strings.HasPrefix(h.Focused(), "root/host/tb/overflow/menu") {
		t.Fatalf("expected focus inside overflow menu, got %q", h.Focused())
	}

	update(h, v, func() { hostW = 420 })
	noErrors(t, h)
	if h.Find("root/host/tb/overflow") != nil || h.Find("root/host/tb/overflow/menu") != nil {
		t.Fatalf("overflow button/menu lingered after widening: ov=%v menu=%v",
			h.Find("root/host/tb/overflow"), h.Find("root/host/tb/overflow/menu"))
	}
	if !strings.HasPrefix(h.Focused(), "root/host/tb/") {
		t.Fatalf("focus after open overflow menu vanished = %q, want toolbar item", h.Focused())
	}

	// Shrink again: stale open menu must NOT auto-open.
	update(h, v, func() { hostW = 195 })
	noErrors(t, h)
	if h.Find("root/host/tb/overflow/menu") != nil {
		t.Fatal("stale overflow menu reopened after shrinking again")
	}

	// Shrink very tight so all buttons overflow leaving only the overflow button: focus moves onto overflow button.
	h.Focus("root/host/tb/b1")
	update(h, v, func() { hostW = 40 })
	noErrors(t, h)
	if h.Focused() != "root/host/tb/overflow" {
		t.Fatalf("focus when all primary buttons overflow = %q, want root/host/tb/overflow", h.Focused())
	}

	// Sweep pixel-by-pixel across critical threshold in both directions: no ping-pong or unbounded passes.
	for w := float32(250); w <= 320; w += 1 {
		update(h, v, func() { hostW = w })
		noErrors(t, h)
	}
	for w := float32(320); w >= 250; w -= 1 {
		update(h, v, func() { hostW = w })
		noErrors(t, h)
	}
}

func TestToolbarDynamicOverflowVerticalRTLAndLayers(t *testing.T) {
	t.Run("vertical-overflow", func(t *testing.T) {
		var hostH float32 = 280
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Div().ID("host").Height(hostH).Child(
					Toolbar("vtb").Vertical().Label("Vertical tools").Child(
						Button("v1", "One"),
						Button("v2", "Two"),
						Button("v3", "Three"),
						Button("v4", "Four"),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 340, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if h.Find("root/host/vtb/overflow") != nil || h.Find("root/host/vtb/v4") == nil {
			t.Fatal("tall vertical toolbar unexpectedly overflowed")
		}
		update(h, v, func() { hostH = 120 })
		noErrors(t, h)
		if h.Find("root/host/vtb/v4") != nil || h.Find("root/host/vtb/overflow") == nil {
			t.Fatalf("short vertical toolbar did not overflow: v4=%v ov=%v", h.Find("root/host/vtb/v4"), h.Find("root/host/vtb/overflow"))
		}
		update(h, v, func() { hostH = 280 })
		noErrors(t, h)
		if h.Find("root/host/vtb/v4") == nil || h.Find("root/host/vtb/overflow") != nil {
			t.Fatal("vertical toolbar did not recover after height increased")
		}
	})

	t.Run("rtl-trailing-overflow", func(t *testing.T) {
		var hostW float32 = 190
		v := newView(func(*Cx) Element {
			return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Column().Padding(8).Child(
				Div().ID("host").Width(hostW).Child(
					Toolbar("rtl").Label("RTL tools").Child(
						Button("r1", "First"),
						Button("r2", "Second"),
						Button("r3", "Third"),
						Button("r4", "Fourth"),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		r1, ov := h.Find("root/host/rtl/r1"), h.Find("root/host/rtl/overflow")
		if r1 == nil || h.Find("root/host/rtl/r4") != nil || ov == nil {
			t.Fatalf("RTL narrow state wrong: r1=%v r4=%v ov=%v", r1, h.Find("root/host/rtl/r4"), ov)
		}
		if ov.Bounds[0] >= r1.Bounds[0] {
			t.Fatalf("RTL overflow button x=%.1f should be visually left of leading item r1 x=%.1f", ov.Bounds[0], r1.Bounds[0])
		}
	})

	t.Run("inside-popover-layer", func(t *testing.T) {
		var trig Ref
		var popW float32 = 200
		open := true
		v := newView(func(*Cx) Element {
			c := Div().ID("root").Column().Padding(8).Child(
				Button("trig", "Open").Ref(&trig).OnClick(func(*Cx) { open = !open }),
			)
			if open {
				c.Child(Popover("pop").Label("Tools pop").Trigger(&trig).
					OnDismiss(func(*Cx) { open = false }).Content(
					Div().ID("box").Width(popW).Child(
						Toolbar("ptb").Label("Layer bar").Child(
							Button("p1", "Copy").Width(60),
							Button("p2", "Paste").Width(60),
							Button("p3", "Duplicate").Width(60),
							Button("p4", "Archive").Width(60),
						),
					),
				))
			}
			return c
		})
		h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if h.Find("root/pop/box/ptb/p4") != nil || h.Find("root/pop/box/ptb/overflow") == nil {
			t.Fatalf("layer toolbar did not overflow: p4=%v ov=%v", h.Find("root/pop/box/ptb/p4"), h.Find("root/pop/box/ptb/overflow"))
		}
		update(h, v, func() { popW = 360 })
		noErrors(t, h)
		if h.Find("root/pop/box/ptb/p4") == nil || h.Find("root/pop/box/ptb/overflow") != nil {
			t.Fatalf("layer toolbar did not pop back: p4=%v ov=%v", h.Find("root/pop/box/ptb/p4"), h.Find("root/pop/box/ptb/overflow"))
		}
	})
}

func TestToolbarDynamicOverflowContentChangeAndAutoWidth(t *testing.T) {
	t.Run("overflowed-label-growth-reprobe", func(t *testing.T) {
		var hostW float32 = 165
		longLabel := "Go"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Div().ID("host").Width(hostW).Child(
					Toolbar("tb").Label("Tools").Child(
						Button("b1", "Alpha action"),
						Button("b2", longLabel),
						Button("b3", "Third"),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if h.Find("root/host/tb/b2") != nil {
			t.Fatalf("expected b2 to start overflowed at 165px")
		}
		// Change overflowing button's text from very short "Go" to wide text while still overflowed.
		update(h, v, func() { longLabel = "Very wide button label" })
		// Now widen only enough to fit old "Go", NOT the wider label. b2 must re-measure and remain overflowed.
		update(h, v, func() { hostW = 195 })
		noErrors(t, h)
		if h.Find("root/host/tb/b2") != nil || h.Find("root/host/tb/overflow") == nil {
			t.Fatalf("widened b2 must re-probe and stay overflowed at 195px: b2=%v ov=%v",
				h.Find("root/host/tb/b2"), h.Find("root/host/tb/overflow"))
		}
	})

	t.Run("auto-width-in-row-and-start-column", func(t *testing.T) {
		var winW float32 = 480
		tbMaker := func() Element {
			return Toolbar("tb").Label("Auto bar").Child(
				Button("b1", "First"),
				Button("b2", "Second"),
				Button("b3", "Third"),
				Button("b4", "Fourth"),
			)
		}
		// Place auto-width toolbar directly in a Row alongside a Spacer and trailing button.
		rowRoot := newView(func(*Cx) Element {
			return Div().ID("root").Row().AlignItems(Center).Gap(8).Width(winW).Padding(4).Child(
				tbMaker(),
				Spacer(),
				Button("end", "End"),
			)
		})
		h := NewHeadless(rowRoot, HeadlessOptions{Width: 500, Height: 180, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if h.Find("root/tb/overflow") != nil || h.Find("root/tb/b4") == nil {
			t.Fatal("auto-width row toolbar should fit at 480px")
		}
		update(h, rowRoot, func() { winW = 240 })
		noErrors(t, h)
		if h.Find("root/tb/b4") != nil || h.Find("root/tb/overflow") == nil {
			t.Fatal("auto-width row toolbar did not overflow at 240px")
		}
		update(h, rowRoot, func() { winW = 480 })
		noErrors(t, h)
		if h.Find("root/tb/b4") == nil || h.Find("root/tb/overflow") != nil {
			t.Fatal("auto-width row toolbar did not restore all items at 480px")
		}

		// Also verify embedded Toolbar reused inside Column().AlignItems(Start) when parent resizes.
		barView := newView(func(*Cx) Element { return tbMaker() })
		colRoot := newView(func(*Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Child(Embed(barView))
		})
		h2 := NewHeadless(colRoot, HeadlessOptions{Width: 480, Height: 180, ManualClock: true, verifyIncremental: true})
		defer h2.Close()
		noErrors(t, h2)
		h2.Resize(200, 180, 1)
		noErrors(t, h2)
		if h2.Find("root/tb/b4") != nil || h2.Find("root/tb/overflow") == nil {
			t.Fatal("auto-width reused Start-column toolbar did not overflow on window shrink")
		}
		h2.Resize(480, 180, 1)
		noErrors(t, h2)
		if h2.Find("root/tb/b4") == nil || h2.Find("root/tb/overflow") != nil {
			t.Fatal("auto-width reused Start-column toolbar did not recover on window widen")
		}
	})

	t.Run("scale-change-reprobe", func(t *testing.T) {
		barView := newView(func(*Cx) Element {
			return Toolbar("tb").Label("Scale bar").Child(
				Button("b1", "Alpha"), Button("b2", "Beta"), Button("b3", "Gamma"), Button("b4", "Delta"),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(4).Child(Embed(barView))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 180, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if h.Find("root/tb/overflow") == nil {
			t.Fatal("expected initial overflow at 220px")
		}
		h.Resize(220, 180, 2)
		noErrors(t, h)
		h.Resize(480, 180, 2)
		noErrors(t, h)
		if h.Find("root/tb/overflow") != nil || h.Find("root/tb/b4") == nil {
			t.Fatal("scale-updated toolbar did not restore cleanly")
		}
	})
}

func TestToolbarDynamicOverflowLargeItemCounts(t *testing.T) {
	counts := []int{32, 33, 64, 65, 100}

	t.Run("partition-boundaries", func(t *testing.T) {
		for _, n := range counts {
			t.Run(fmt.Sprintf("items-%d", n), func(t *testing.T) {
				tr := layout.NewTree()
				kids := make([]layout.NodeID, n+1)
				for i := range n {
					s := layout.DefaultStyle()
					s.Size = layout.Size[layout.Dimension]{Width: layout.Length(40), Height: layout.Length(24)}
					s.FlexShrink = 0
					s.ToolbarItemKind = layout.ToolbarItemCollapsible
					kids[i] = tr.NewLeaf(s, nil)
				}
				tr.SetToolbarItem(kids[0], layout.ToolbarItemCollapsible, int32(ToolbarPriorityHigh))
				tr.SetToolbarItem(kids[n-1], layout.ToolbarItemCollapsible, int32(ToolbarPriorityLow))

				ms := layout.DefaultStyle()
				ms.Size = layout.Size[layout.Dimension]{Width: layout.Length(32), Height: layout.Length(24)}
				ms.FlexShrink = 0
				ms.ToolbarItemKind = layout.ToolbarItemOverflow
				kids[n] = tr.NewLeaf(ms, nil)

				tbStyle := layout.DefaultStyle()
				tbStyle.ToolbarOverflow = true
				tbStyle.Gap.Width = layout.Length(4)
				tbID := tr.NewNode(tbStyle, kids...)
				opts := layout.Options{RoundingScale: 1}

				wideAvail := float32(n)*40 + float32(n-1)*4 + 10
				if err := tr.Compute(tbID, layout.Size[layout.AvailableSpace]{Width: layout.Definite(wideAvail), Height: layout.Definite(40)}, opts); err != nil {
					t.Fatal(err)
				}
				if !tr.Collapsed(kids[n]) {
					t.Fatalf("wide avail %.1f unexpectedly showed More", wideAvail)
				}
				for i := range n {
					if tr.Collapsed(kids[i]) {
						t.Fatalf("item %d collapsed on wide avail", i)
					}
				}

				// Space for 8 items (8*40 + 7*4) plus gap (4) and overflow button (32).
				narrowAvail := float32(8*40 + 7*4 + 4 + 32)
				if err := tr.Compute(tbID, layout.Size[layout.AvailableSpace]{Width: layout.Definite(narrowAvail), Height: layout.Definite(40)}, opts); err != nil {
					t.Fatal(err)
				}
				if tr.Collapsed(kids[n]) {
					t.Fatalf("narrow avail %.1f should show More", narrowAvail)
				}
				if tr.Collapsed(kids[0]) {
					t.Fatal("high-priority item 0 should stay on primary bar")
				}
				if !tr.Collapsed(kids[n-1]) {
					t.Fatalf("low-priority item %d should overflow", n-1)
				}
				keptCount := 0
				for i := range n {
					if !tr.Collapsed(kids[i]) {
						keptCount++
					}
				}
				if keptCount != 8 {
					t.Fatalf("keptCount = %d, want 8", keptCount)
				}

				if err := tr.Compute(tbID, layout.Size[layout.AvailableSpace]{Width: layout.Definite(0), Height: layout.Definite(40)}, opts); err != nil {
					t.Fatal(err)
				}
				if tr.Collapsed(kids[n]) {
					t.Fatal("zero avail should show More")
				}
				for i := range n {
					if !tr.Collapsed(kids[i]) {
						t.Fatalf("zero avail unexpectedly kept item %d", i)
					}
				}
			})
		}
	})

	t.Run("headless-end-to-end", func(t *testing.T) {
		for _, count := range counts {
			t.Run(fmt.Sprintf("items-%d", count), func(t *testing.T) {
				var hostW float32 = 240
				lastClicked := 0
				lastID := fmt.Sprintf("b%d", count-1)
				winW := max(float32(600), float32(count)*44+80)
				v := newView(func(*Cx) Element {
					tb := Toolbar("tb").Label("Large tools")
					for i := range count {
						id := fmt.Sprintf("b%d", i)
						btn := Button(id, id).Width(40)
						if i == count-1 {
							btn.OnClick(func(*Cx) { lastClicked++ })
						}
						tb.Child(btn)
					}
					return Div().ID("root").Column().Padding(8).Child(
						Div().ID("host").Width(hostW).Child(tb),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: winW, Height: 4000, ManualClock: true, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				if h.Find("root/host/tb/overflow") == nil || h.Find("root/host/tb/b0") == nil || h.Find("root/host/tb/"+lastID) != nil {
					t.Fatalf("narrow state mismatch for %d items: ov=%v b0=%v last=%v",
						count, h.Find("root/host/tb/overflow"), h.Find("root/host/tb/b0"), h.Find("root/host/tb/"+lastID))
				}

				must(t, h.Click("root/host/tb/overflow"))
				must(t, h.Click("root/host/tb/overflow/menu/"+lastID))
				if lastClicked != 1 {
					t.Fatalf("lastClicked = %d after overflow menu click, want 1", lastClicked)
				}

				update(h, v, func() { hostW = float32(count)*44 + 40 })
				noErrors(t, h)
				if h.Find("root/host/tb/overflow") != nil {
					t.Fatalf("overflow button lingered after expanding to %.1fpx", hostW)
				}
				checkIDs := []string{"b0", lastID}
				if count >= 32 {
					checkIDs = append(checkIDs, "b31")
				}
				if count >= 33 {
					checkIDs = append(checkIDs, "b32")
				}
				if count >= 64 {
					checkIDs = append(checkIDs, "b63")
				}
				if count >= 65 {
					checkIDs = append(checkIDs, "b64")
				}
				for _, id := range checkIDs {
					if h.Find("root/host/tb/"+id) == nil {
						t.Fatalf("expanded %d-item toolbar missing primary child %s", count, id)
					}
				}

				update(h, v, func() { hostW = 240 })
				noErrors(t, h)
				if h.Find("root/host/tb/overflow") == nil || h.Find("root/host/tb/"+lastID) != nil {
					t.Fatalf("re-shrunk state mismatch for %d items: ov=%v last=%v",
						count, h.Find("root/host/tb/overflow"), h.Find("root/host/tb/"+lastID))
				}
			})
		}
	})
}

func BenchmarkToolbarFrame(b *testing.B) {
	tbItems := func() *ToolbarElement {
		return Toolbar("tb").Label("Tools").Child(
			Button("b1", "New"), Button("b2", "Open"), Button("b3", "Save"), Button("b4", "Undo"),
			Button("b5", "Redo"), Button("b6", "Cut"), Button("b7", "Copy"), Button("b8", "Paste"),
		)
	}
	b.Run("steady-reuse", func(b *testing.B) {
		barView := newView(func(*Cx) Element { return tbItems() })
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(Embed(barView))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 200, ManualClock: true})
		defer h.Close()
		h.Focus("root/tb/b1")
		h.do(func() {
			h.w.invalidate(root)
			h.w.produceFrame(true)
		})
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				h.w.invalidate(root)
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("subthreshold-resize", func(b *testing.B) {
		var boxW float32 = 260
		barView := newView(func(*Cx) Element { return tbItems() })
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Div().ID("host").Width(boxW).Child(Embed(barView)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 500, Height: 200, ManualClock: true})
		defer h.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			boxW = 258
			if i%2 == 1 {
				boxW = 262
			}
			h.do(func() {
				h.w.invalidate(root)
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("threshold-overflow", func(b *testing.B) {
		var boxW float32 = 640
		barView := newView(func(*Cx) Element { return tbItems() })
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(
				Div().ID("host").Width(boxW).Child(Embed(barView)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 700, Height: 200, ManualClock: true})
		defer h.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			boxW = 640
			if i%2 == 1 {
				boxW = 220
			}
			h.do(func() {
				h.w.invalidate(root)
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("idle-repaint", func(b *testing.B) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(8).Child(tbItems())
		})
		h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 200, ManualClock: true})
		defer h.Close()
		h.Focus("root/tb/b1")
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				h.w.markDirty()
				h.w.produceFrame(true)
			})
		}
	})
	for _, n := range []int{8, 32} {
		for _, narrow := range []bool{false, true} {
			mode := "wide"
			if narrow {
				mode = "narrow"
			}
			b.Run(fmt.Sprintf("rebuild-%s-%d", mode, n), func(b *testing.B) {
				var boxW float32 = 4000
				if narrow {
					boxW = 200
				}
				root := newView(func(*Cx) Element {
					tb := Toolbar("tb").Label("Tools")
					for i := range n {
						tb.Child(Button(fmt.Sprintf("b%d", i+1), fmt.Sprintf("B%d", i+1)))
					}
					return Div().ID("root").Column().Padding(8).Child(
						Div().ID("host").Width(boxW).Child(tb),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 4200, Height: 200, ManualClock: true})
				defer h.Close()
				if narrow {
					// Measure the width needed to keep exactly 3 items + overflow trigger.
					var threePlusMore float32
					h.do(func() {
						tb := h.w.presented.byID.get("root/host/tb")
						b1 := tb.children[0]
						b3 := tb.children[2]
						more := tb.children[len(tb.children)-1]
						moreW := more.bounds.Width
						if moreW <= 0 {
							moreW = h.w.app.theme.ControlHeight
						}
						threePlusMore = (b3.bounds.X + b3.bounds.Width - b1.bounds.X) + 4 + moreW + 2
					})
					boxW = threePlusMore
					h.do(func() {
						h.w.invalidate(root)
						h.w.produceFrame(true)
						tb := h.w.presented.byID.get("root/host/tb")
						if tb.children[2].isHidden() || !tb.children[3].isHidden() || tb.children[len(tb.children)-1].isHidden() {
							b.Fatalf("expected 3 items kept on bar at %.1fpx, got b3Hidden=%v b4Hidden=%v moreHidden=%v",
								boxW, tb.children[2].isHidden(), tb.children[3].isHidden(), tb.children[len(tb.children)-1].isHidden())
						}
					})
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					h.do(func() {
						h.w.invalidate(root)
						h.w.produceFrame(true)
					})
				}
			})
		}
	}
}

func TestToolbarWarningBufferSpillAndDedup(t *testing.T) {
	runWarningCase := func(t *testing.T, count int) {
		var boxW float32 = 400
		queries := make([]string, count)
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Label("Warnings")
			for i := range count {
				tb.Child(ToolbarItem(TextField(fmt.Sprintf("raw%d", i), queries[i]).OnChange(func(_ *Cx, s string) { queries[i] = s }).Width(40)).Priority(ToolbarPriorityLow))
			}
			return Div().ID("root").Width(boxW).Child(tb)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 200, ManualClock: true})
		defer h.Close()
		errs := h.Errors()
		if len(errs) != count {
			t.Fatalf("expected %d warnings, got %d (%v)", count, len(errs), errs)
		}
		for _, err := range errs {
			if !strings.Contains(err.Error(), "needs Overflow(...), Pin(), or Button") {
				t.Fatalf("unexpected warning: %v", err)
			}
		}
		// Rebuilding must not duplicate warnings stored in warnBuf or warnExtra.
		update(h, v, func() { boxW = 360 })
		if errs := h.Errors(); len(errs) != count {
			t.Fatalf("warnings duplicated after rebuild: got %d, want %d (%v)", len(errs), count, errs)
		}
	}

	t.Run("cap-4-inline", func(t *testing.T) { runWarningCase(t, 4) })
	t.Run("cap-plus-1-and-6-spill-dedup", func(t *testing.T) {
		runWarningCase(t, 5)
		runWarningCase(t, 6)
	})
}

func TestToolbarOverflowLargeSixtyFiveItems(t *testing.T) {
	// End-to-end 65-item toolbar: shrink to fit 0..63 + overflow button so only b64 overflows, then expand back.
	const count = 65
	var hostW float32 = float32(count)*44 + 60
	v := newView(func(*Cx) Element {
		tb := Toolbar("tb").Label("Sixty-five tools")
		for i := range count {
			id := fmt.Sprintf("b%d", i)
			tb.Child(Button(id, id).Width(40))
		}
		return Div().ID("root").Column().Padding(8).Child(
			Div().ID("host").Width(hostW).Child(tb),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: float32(count)*44 + 120, Height: 400, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/host/tb/b64") == nil || h.Find("root/host/tb/overflow") != nil {
		t.Fatal("expanded 65-item toolbar should render all items without overflow")
	}

	var span64 float32
	h.do(func() {
		tb := h.w.presented.byID.get("root/host/tb")
		first := tb.children[0]
		last64 := tb.children[63]
		span64 = (last64.bounds.X + last64.bounds.Width) - first.bounds.X
	})

	update(h, v, func() { hostW = 240 })
	noErrors(t, h)
	ov := h.Find("root/host/tb/overflow")
	if ov == nil {
		t.Fatal("expected overflow button at 240px")
	}
	targetW := span64 + 4 + ov.Bounds[2] + 1
	update(h, v, func() { hostW = targetW })
	noErrors(t, h)
	if h.Find("root/host/tb/b63") == nil || h.Find("root/host/tb/b64") != nil || h.Find("root/host/tb/overflow") == nil {
		t.Fatalf("expected only b64 to overflow at %.1fpx: b63=%v b64=%v ov=%v",
			targetW, h.Find("root/host/tb/b63"), h.Find("root/host/tb/b64"), h.Find("root/host/tb/overflow"))
	}

	update(h, v, func() { hostW = float32(count)*44 + 60 })
	noErrors(t, h)
	if h.Find("root/host/tb/b64") == nil || h.Find("root/host/tb/overflow") != nil {
		t.Fatalf("expanded 65-item toolbar did not restore b64 cleanly: b64=%v ov=%v",
			h.Find("root/host/tb/b64"), h.Find("root/host/tb/overflow"))
	}
}

// §15.1.3 TB1
func TestToolbarOverflowHoverStateFontSize(t *testing.T) {
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verify=%v", verify), func(t *testing.T) {
			var boxW float32
			// Measure exact toolbar span at 24px and 14px so midpoint splits overflow cleanly.
			mView := newView(func(*Cx) Element {
				return Div().ID("m").Column().AlignItems(Start).Child(
					Toolbar("w24").Padding(4).FontSize(24).Child(
						ToolbarItem(Button("pin", "Pin")).Pin(),
						ToolbarItem(Text("AlphaLongText")).Pin(),
					),
					Toolbar("w14").Padding(4).FontSize(14).Child(
						ToolbarItem(Button("pin", "Pin")).Pin(),
						ToolbarItem(Text("AlphaLongText")).Pin(),
					),
				)
			})
			mh := NewHeadless(mView, HeadlessOptions{Width: 400, Height: 200, ManualClock: true})
			w24 := mh.Find("m/w24").Bounds[2]
			w14 := mh.Find("m/w14").Bounds[2]
			mh.Close()
			if !(w24 > w14+8) {
				t.Fatalf("expected 24px bar wider than 14px: w24=%v w14=%v", w24, w14)
			}
			boxW = (w24 + w14) / 2

			v := newView(func(*Cx) Element {
				return Div().ID("root").Padding(8).Child(
					Toolbar("tb").Label("Hover font").Width(boxW).Padding(4).
						FontSize(24).HoverStyle(func(s *Style) { s.FontSize(14) }).
						Child(
							ToolbarItem(Button("pin", "Pin")).Pin(),
							ToolbarItem(Text("AlphaLongText").ID("b")).Overflow(MenuItem{ID: "m_b", Title: "Alpha"}),
						),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if h.Find("root/tb/b") != nil || h.Find("root/tb/overflow") == nil {
				t.Fatalf("expected b to overflow at 24px (boxW=%.1f): b=%v ov=%v", boxW, h.Find("root/tb/b"), h.Find("root/tb/overflow"))
			}

			tbB := h.Find("root/tb").Bounds
			h.HoverAt(tbB[0]+2, tbB[1]+2)
			noErrors(t, h)
			if h.Find("root/tb/b") == nil || h.Find("root/tb/overflow") != nil {
				t.Fatalf("expected b to return on hover 14px: b=%v ov=%v", h.Find("root/tb/b"), h.Find("root/tb/overflow"))
			}

			h.LeaveWindow()
			noErrors(t, h)
			if h.Find("root/tb/b") != nil || h.Find("root/tb/overflow") == nil {
				t.Fatalf("expected b to return to More after leave: b=%v ov=%v", h.Find("root/tb/b"), h.Find("root/tb/overflow"))
			}
		})
	}
}

// §15.1.3 TB2
func TestToolbarOverflowNestedTextChange(t *testing.T) {
	labelText := "Wide nested text label"
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(170).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Div().ID("wrap").Child(Text(labelText).ID("txt"))).
					Overflow(MenuItem{ID: "m_txt", Title: "Label"}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/wrap/txt") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected long nested text item to overflow: txt=%v ov=%v", h.Find("root/tb/wrap/txt"), h.Find("root/tb/overflow"))
	}

	update(h, v, func() { labelText = "OK" })
	noErrors(t, h)
	if h.Find("root/tb/wrap/txt") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected nested text item to return when text shortened: txt=%v ov=%v", h.Find("root/tb/wrap/txt"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB3
func TestToolbarOverflowRichSpanContentChange(t *testing.T) {
	spanText := "VeryLongSpanTextContent"
	var spanSize float32 = 22
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(150).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Rich(Span("p "), Span(spanText).FontSize(spanSize)).ID("rich")).
					Overflow(MenuItem{ID: "m_rich", Title: "Rich"}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/rich") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected wide rich span item to overflow: rich=%v ov=%v", h.Find("root/tb/rich"), h.Find("root/tb/overflow"))
	}

	update(h, v, func() {
		spanText = "Ok"
		spanSize = 12
	})
	noErrors(t, h)
	if h.Find("root/tb/rich") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected rich span item to return after text/size change: rich=%v ov=%v", h.Find("root/tb/rich"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB4
func TestToolbarOverflowInheritedLineHeight(t *testing.T) {
	var lineHeight float32 = 3
	v := newView(func(*Cx) Element {
		return Div().ID("root").LineHeight(lineHeight).Padding(8).Child(
			Toolbar("tb").Vertical().Width(120).Height(64).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Text("Line").ID("txt")).Overflow(MenuItem{ID: "m_line", Title: "Line"}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/txt") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected vertical text with LineHeight 3 to overflow: txt=%v ov=%v", h.Find("root/tb/txt"), h.Find("root/tb/overflow"))
	}

	update(h, v, func() { lineHeight = 1 })
	noErrors(t, h)
	if h.Find("root/tb/txt") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected vertical text to return after LineHeight 3->1: txt=%v ov=%v", h.Find("root/tb/txt"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB5
func TestToolbarOverflowMemoContentChange(t *testing.T) {
	memoKey := "wide"
	memoText := "VeryLongMemoContentText"
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(160).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Memo(memoKey, func(*Cx) Element {
					return Text(memoText).ID("mtxt")
				})).Overflow(MenuItem{ID: "m_memo", Title: "Memo"}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/mtxt") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected wide memo item to overflow: mtxt=%v ov=%v", h.Find("root/tb/mtxt"), h.Find("root/tb/overflow"))
	}

	update(h, v, func() {
		memoKey = "short"
		memoText = "Ok"
	})
	noErrors(t, h)
	if h.Find("root/tb/mtxt") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected memo item to return after content shortened: mtxt=%v ov=%v", h.Find("root/tb/mtxt"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB6
func TestToolbarOverflowHiddenOverflowedItemGhostMore(t *testing.T) {
	hideSelect := false
	sel := 0
	v := newView(func(*Cx) Element {
		selEl := SelectStrings("sel", []string{"Option One", "Option Two"}).SelectedKey([]string{"Option One", "Option Two"}[sel]).
			OnSelect(func(_ *Cx, _ string, item string) {
				if item == "Option Two" {
					sel = 1
				} else {
					sel = 0
				}
			}).
			Disabled(hideSelect).
			DisabledStyle(func(s *Style) { s.Hidden(true) })
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(130).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(selEl).Overflow(MenuItem{ID: "m_sel", Title: "Choice"}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/sel") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected Select to overflow initially: sel=%v ov=%v", h.Find("root/tb/sel"), h.Find("root/tb/overflow"))
	}

	update(h, v, func() { hideSelect = true })
	noErrors(t, h)
	if h.Find("root/tb/overflow") != nil {
		t.Fatal("hidden Select item must not leave a ghost overflow button")
	}
}

// §15.1.3 TB7
func TestToolbarOverflowAbsoluteItemNotCounted(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(190).Child(
				ToolbarItem(Button("abs", "AbsBadge").Width(200).Absolute().Left(0).Top(0)).Pin(),
				Button("b1", "One"),
				Button("b2", "Two"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/b1") == nil || h.Find("root/tb/b2") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("absolute item must not push b1/b2 into overflow: b1=%v b2=%v ov=%v",
			h.Find("root/tb/b1"), h.Find("root/tb/b2"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB8
func TestToolbarOverflowTabsProbePreservesReveal(t *testing.T) {
	var hostW float32 = 120
	selected := "t9"
	v := newView(func(*Cx) Element {
		tabs := Tabs("tabs", selected).Width(140).OnSelect(func(_ *Cx, k string) { selected = k }).
			Tab("t1", "Alpha").Tab("t2", "Beta").Tab("t3", "Gamma").
			Tab("t4", "Delta").Tab("t5", "Epsilon").Tab("t6", "Zeta").
			Tab("t7", "Eta").Tab("t8", "Theta").Tab("t9", "Iota")
		return Div().ID("root").Padding(8).Child(
			Div().ID("host").Width(hostW).Child(
				Toolbar("tb").Child(
					ToolbarItem(Button("pin", "Pin")).Pin(),
					ToolbarItem(tabs).Overflow(MenuItem{ID: "m_tabs", Title: "Tabs"}),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/host/tb/tabs") != nil || h.Find("root/host/tb/overflow") == nil {
		t.Fatalf("expected tabs to overflow initially at 120px: tabs=%v ov=%v",
			h.Find("root/host/tb/tabs"), h.Find("root/host/tb/overflow"))
	}

	update(h, v, func() { hostW = 340 })
	noErrors(t, h)
	if h.Find("root/host/tb/tabs") == nil || h.Find("root/host/tb/overflow") != nil {
		t.Fatalf("expected tabs to return at 340px: tabs=%v ov=%v",
			h.Find("root/host/tb/tabs"), h.Find("root/host/tb/overflow"))
	}
	var scrollX float32
	h.do(func() {
		if n := h.w.presented.byID.get("root/host/tb/tabs"); n != nil {
			scrollX = n.scroll.X
		}
	})
	if !(scrollX > 0) {
		t.Fatalf("expected returning Tabs to scroll selected trailing tab t9 into view, got scroll.X = %v", scrollX)
	}
}

// §15.1.3 TB9
func TestToolbarOverflowForEachMeasure(t *testing.T) {
	model := NewModel(func(s string) string { return s }, "First long wrapped label", "Second long wrapped label")
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Vertical().AlignItems(Stretch).Width(72).Height(120).Child(
				ToolbarItem(Button("a", "Pin")).Pin(),
				ForEach(model, func(_ *Cx, s string) Element {
					return ToolbarItem(Div().ID(s).WidthFull().Child(Text(s))).
						Pin()
				}),
				Button("b", "Tail"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/b") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected vertical wrapped ForEach rows to push trailing b into overflow: b=%v ov=%v",
			h.Find("root/tb/b"), h.Find("root/tb/overflow"))
	}
}

// §15.1.3 TB10
func TestToolbarOverflowFinalPassOpenMenu(t *testing.T) {
	relayouts := 0
	var measuredW float32
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Div().ID("watch").Width(float32(140+relayouts*5)).Height(10).OnSizeChange(func(_ *Cx, sz Size) {
				measuredW = sz.Width
				if relayouts < 3 {
					relayouts++
				}
			}),
			Toolbar("tb").Width(120).Child(
				Button("b1", "One"),
				Button("b2", "Two"),
				Button("b3", "Three"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	must(t, h.Click("root/tb/overflow"))
	if h.Find("root/tb/overflow/menu") == nil {
		t.Fatal("expected overflow menu open")
	}
	update(h, v, func() { relayouts = 0 })
	noErrors(t, h)
	if measuredW <= 0 || h.Find("root/tb/overflow/menu") == nil {
		t.Fatalf("expected overflow menu to survive final pass after OnSizeChange relayouts: measuredW=%v menu=%v",
			measuredW, h.Find("root/tb/overflow/menu"))
	}
}

// §15.11.2(1)
func TestToolbarOverflowTextFieldBindRoundTrip(t *testing.T) {
	var val Value[string]
	val.Set("init")
	var hostW float32 = 120
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Div().ID("host").Width(hostW).Child(
				Toolbar("tb").Child(
					ToolbarItem(Button("pin", "Pin")).Pin(),
					ToolbarItem(TextField("q", "").Bind(&val).Width(100)).Overflow(MenuItem{ID: "m_q", Title: "Search"}),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/host/tb/q") != nil || h.Find("root/host/tb/overflow") == nil {
		t.Fatalf("expected bound TextField to overflow initially")
	}

	// Widening back must keep value and live bidirectional binding.
	update(h, v, func() { hostW = 340 })
	noErrors(t, h)
	if got := h.Find("root/host/tb/q"); got == nil || got.Value != "init" {
		t.Fatalf("restored bound field = %+v, want Value=\"init\"", got)
	}

	h.do(func() { val.Set("from-val") })
	noErrors(t, h)
	if got := h.Find("root/host/tb/q"); got == nil || got.Value != "from-val" {
		t.Fatalf("Value.Set did not propagate to restored TextField: %+v", got)
	}

	h.Focus("root/host/tb/q")
	h.Type("!")
	noErrors(t, h)
	var gotVal string
	h.do(func() { gotVal = val.value })
	if gotVal != "from-val!" {
		t.Fatalf("val after typing = %q, want %q", gotVal, "from-val!")
	}

	// Narrow again, mutate through Value.Set while collapsed, widen, verify & type again.
	update(h, v, func() { hostW = 120 })
	noErrors(t, h)
	h.do(func() { val.Set("while-hidden") })
	update(h, v, func() { hostW = 340 })
	noErrors(t, h)
	if got := h.Find("root/host/tb/q"); got == nil || got.Value != "while-hidden" {
		t.Fatalf("Value.Set while overflowed lost on return: %+v", got)
	}
	h.Focus("root/host/tb/q")
	h.Type("2")
	noErrors(t, h)
	h.do(func() { gotVal = val.value })
	if gotVal != "while-hidden2" {
		t.Fatalf("val after second round-trip = %q, want %q", gotVal, "while-hidden2")
	}
}

// §15.11.2(2)
func TestToolbarOverflowDualDialogsOrder(t *testing.T) {
	for _, hostW := range []float32{480, 120} {
		mode := "wide"
		if hostW < 200 {
			mode = "narrow"
		}
		t.Run(mode, func(t *testing.T) {
			openFirst, openLast := true, true
			v := newView(func(*Cx) Element {
				div := Divider()
				if openFirst {
					div.Child(
						Dialog("first").Title("First").OnDismiss(func(*Cx) { openFirst = false }).
							Cancel("Close", nil),
					)
				}
				tb := Toolbar("tb").Child(
					ToolbarItem(Button("a", "FixedA")).Pin(),
					div,
					Button("b", "OverflowB"),
				)
				if openLast {
					tb.Child(
						Dialog("last").Title("Last").OnDismiss(func(*Cx) { openLast = false }).
							Cancel("Close", nil),
					)
				}
				return Div().ID("root").Padding(8).Child(Div().ID("host").Width(hostW).Child(tb))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			if h.Find("root/host/tb/first") == nil || h.Find("root/host/tb/last") == nil {
				t.Fatalf("both dialogs must be mounted in %s mode: first=%v last=%v",
					mode, h.Find("root/host/tb/first"), h.Find("root/host/tb/last"))
			}
			var topModalID string
			h.do(func() {
				if h.w.presented != nil && h.w.presented.modal != nil {
					topModalID = h.w.presented.modal.id
				}
			})
			if topModalID != "root/host/tb/last" {
				t.Fatalf("top modal = %q, want %q", topModalID, "root/host/tb/last")
			}

			must(t, h.Press("escape"))
			noErrors(t, h)
			if openLast || !openFirst {
				t.Fatalf("first Escape must close last dialog first: openFirst=%v openLast=%v", openFirst, openLast)
			}

			must(t, h.Press("escape"))
			noErrors(t, h)
			if openFirst {
				t.Fatal("second Escape did not close first dialog")
			}
		})
	}
}

// §15.11.2(3)
func TestToolbarOverflowForEachRangeAndAppend(t *testing.T) {
	model := NewModel(func(s string) string { return s }, "r0")
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(240).Child(
				ToolbarItem(Button("a", "A")).Pin(),
				Divider(),
				ForEach(model, func(_ *Cx, k string) Element {
					return ToolbarItem(Button(k, k)).Pin()
				}),
				Button("b", "ExtremelyWideTrailingButtonToOverflow"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkRangeAndOrder := func(wantStart, wantEnd int, wantOrder []string) {
		t.Helper()
		var gotStart, gotEnd int
		var gotIDs []string
		found := false
		h.do(func() {
			for _, s := range h.w.forEaches {
				gotStart, gotEnd = s.committedStart, s.committedEnd
				found = true
				break
			}
			tb := h.w.presented.byID.get("root/tb")
			for _, c := range tb.children {
				gotIDs = append(gotIDs, c.id)
			}
		})
		if !found || gotStart != wantStart || gotEnd != wantEnd {
			t.Fatalf("ForEach committed range = [%d,%d) found=%v, want [%d,%d)", gotStart, gotEnd, found, wantStart, wantEnd)
		}
		if len(gotIDs) != len(wantOrder) {
			t.Fatalf("tb.children IDs = %v, want %v", gotIDs, wantOrder)
		}
		for i := range wantOrder {
			if wantOrder[i] != "" && gotIDs[i] != wantOrder[i] {
				t.Fatalf("tb.children[%d] = %q, want %q (all=%v)", i, gotIDs[i], wantOrder[i], gotIDs)
			}
		}
	}

	checkRangeAndOrder(2, 3, []string{
		"root/tb/a", "", "root/tb/r0/r0", "root/tb/b", "root/tb/overflow",
	})

	h.do(func() { model.Append("r1") })
	noErrors(t, h)
	checkRangeAndOrder(2, 4, []string{
		"root/tb/a", "", "root/tb/r0/r0", "root/tb/r1/r1", "root/tb/b", "root/tb/overflow",
	})
}

// §15.11.2(4)
func TestToolbarOverflowDisabledStyleDividerSymmetry(t *testing.T) {
	hideD1, hideD2 := false, true
	v := newView(func(*Cx) Element {
		d1 := Divider().ID("d1").Disabled(hideD1).DisabledStyle(func(s *Style) { s.Hidden(true) })
		d2 := Divider().ID("d2").Disabled(hideD2).DisabledStyle(func(s *Style) { s.Hidden(true) })
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(260).Child(
				ToolbarItem(Button("a", "Alpha")).Pin(),
				d1,
				d2,
				ToolbarItem(Button("c", "Gamma")).Pin(),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 180, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/d1") == nil || h.Find("root/tb/d2") != nil {
		t.Fatalf("expected visible divider d1 only: d1=%v d2=%v", h.Find("root/tb/d1"), h.Find("root/tb/d2"))
	}

	update(h, v, func() {
		hideD1 = true
		hideD2 = false
	})
	noErrors(t, h)
	if h.Find("root/tb/d1") != nil || h.Find("root/tb/d2") == nil {
		t.Fatalf("expected swapped visible divider d2 only: d1=%v d2=%v", h.Find("root/tb/d1"), h.Find("root/tb/d2"))
	}
}

// §15.11.2(5)
func TestToolbarOverflowOpenPopupAndComposingPinned(t *testing.T) {
	t.Run("select-dropdown-keeps-item-until-closed", func(t *testing.T) {
		var boxW float32 = 340
		sel := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Div().ID("host").Width(boxW).Child(
					Toolbar("tb").Child(
						ToolbarItem(Button("a", "Pin")).Pin(),
						ToolbarItem(SelectStrings("sel", []string{"Opt1", "Opt2"}).SelectedKey([]string{"Opt1", "Opt2"}[sel]).OnSelect(func(_ *Cx, _ string, item string) {
							if item == "Opt2" {
								sel = 1
							} else {
								sel = 0
							}
						})).
							Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "msel", Title: "Select"}),
						ToolbarItem(Button("b", "KeepMe")).Priority(ToolbarPriorityHigh),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 260, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		must(t, h.Click("root/host/tb/sel"))
		if h.Find("root/host/tb/sel/options") == nil {
			t.Fatal("expected Select dropdown open")
		}
		update(h, v, func() { boxW = 140 })
		noErrors(t, h)
		if h.Find("root/host/tb/sel") == nil || h.Find("root/host/tb/sel/options") == nil {
			t.Fatalf("Select with open dropdown must stay pinned on primary bar: sel=%v opt=%v",
				h.Find("root/host/tb/sel"), h.Find("root/host/tb/sel/options"))
		}

		must(t, h.Press("escape"))
		noErrors(t, h)
		if h.Find("root/host/tb/sel") != nil || h.Find("root/host/tb/overflow") == nil {
			t.Fatalf("Select must overflow once dropdown closes: sel=%v ov=%v",
				h.Find("root/host/tb/sel"), h.Find("root/host/tb/overflow"))
		}
	})

	t.Run("popover-and-button-menu-keep-item-until-closed", func(t *testing.T) {
		var boxW float32 = 360
		popOpen := false
		var popTrig Ref
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Padding(8).Child(
				Div().ID("host").Width(boxW).Child(
					Toolbar("tb").Child(
						ToolbarItem(Button("popbtn", "Pop").Ref(&popTrig).OnClick(func(*Cx) { popOpen = !popOpen })).
							Priority(ToolbarPriorityLow),
						ToolbarItem(Button("mbtn", "Menu").Menu(MenuItem{ID: "act", Title: "Action"})).
							Priority(ToolbarPriorityLow),
						ToolbarItem(Button("high", "High")).Priority(ToolbarPriorityHigh),
					),
				),
			)
			if popOpen {
				root.Child(Popover("pop").Label("Tools pop").Trigger(&popTrig).OnDismiss(func(*Cx) { popOpen = false }).Content(Text("Pop content")))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 260, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Popover open keeps low-priority popbtn on bar when narrowed.
		must(t, h.Click("root/host/tb/popbtn"))
		if h.Find("root/pop") == nil {
			t.Fatal("expected Popover open")
		}
		update(h, v, func() { boxW = 110 })
		noErrors(t, h)
		if h.Find("root/host/tb/popbtn") == nil || h.Find("root/pop") == nil {
			t.Fatalf("item with open Popover must stay on primary bar: btn=%v pop=%v",
				h.Find("root/host/tb/popbtn"), h.Find("root/pop"))
		}
		must(t, h.Press("escape"))
		noErrors(t, h)
		if h.Find("root/host/tb/popbtn") != nil {
			t.Fatal("popbtn must overflow once Popover closes")
		}

		// Widen, open button menu, narrow -> menu item stays pinned until menu closes.
		update(h, v, func() { boxW = 360 })
		noErrors(t, h)
		must(t, h.Click("root/host/tb/mbtn"))
		if h.Find("root/host/tb/mbtn/menu") == nil {
			t.Fatal("expected button menu open")
		}
		update(h, v, func() { boxW = 110 })
		noErrors(t, h)
		if h.Find("root/host/tb/mbtn") == nil || h.Find("root/host/tb/mbtn/menu") == nil {
			t.Fatalf("item with open Menu must stay on primary bar: btn=%v menu=%v",
				h.Find("root/host/tb/mbtn"), h.Find("root/host/tb/mbtn/menu"))
		}
		must(t, h.Press("escape"))
		noErrors(t, h)
		if h.Find("root/host/tb/mbtn") != nil {
			t.Fatal("mbtn must overflow once menu closes")
		}
	})

	t.Run("composing-textfield-stays-pinned-and-tooltip-does-not", func(t *testing.T) {
		var boxW float32 = 340
		q := ""
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(8).Child(
				Div().ID("host").Width(boxW).Child(
					Toolbar("tb").Child(
						ToolbarItem(Button("pin", "Pin")).Pin(),
						ToolbarItem(TextField("tf", q).OnChange(func(_ *Cx, s string) { q = s }).Width(90)).
							Priority(ToolbarPriorityHigh).Overflow(MenuItem{ID: "m_tf", Title: "Input"}),
						ToolbarItem(Button("tipbtn", "LongTip").Tooltip("Just a tooltip")).
							Priority(ToolbarPriorityLow),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 220, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Tooltip must NOT pin tipbtn when narrowed.
		must(t, h.Hover("root/host/tb/tipbtn"))
		h.Advance(tooltipDelay)
		update(h, v, func() { boxW = 178 })
		noErrors(t, h)
		if h.Find("root/host/tb/tipbtn") != nil {
			t.Fatal("hover tooltip must not keep tipbtn from overflowing")
		}

		// Widen, focus tf, start IME composition -> narrowing keeps tf pinned.
		update(h, v, func() { boxW = 340 })
		noErrors(t, h)
		h.Focus("root/host/tb/tf")
		h.do(func() { h.w.preeditInput("ni", 2) })
		update(h, v, func() { boxW = 110 })
		noErrors(t, h)
		if h.Find("root/host/tb/tf") == nil || h.Focused() != "root/host/tb/tf" {
			t.Fatalf("composing TextField must remain pinned and focused: tf=%v focus=%q",
				h.Find("root/host/tb/tf"), h.Focused())
		}

		// Commit/end composition -> tf now overflows and focus migrates off it cleanly.
		h.do(func() { h.w.preeditInput("", 0) })
		noErrors(t, h)
		if h.Find("root/host/tb/tf") != nil || h.Find("root/host/tb/overflow") == nil {
			t.Fatalf("TextField must overflow once composition ends: tf=%v ov=%v",
				h.Find("root/host/tb/tf"), h.Find("root/host/tb/overflow"))
		}
	})
}

// §15.11.2(6)
func TestToolbarOverflowCriticalWidthMonotonicNoPingPong(t *testing.T) {
	var hostW float32 = 420
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Div().ID("host").Width(hostW).Child(
				Toolbar("tb").OverflowItems(MenuItem{Title: "Extra"}).Child(
					ToolbarItem(Button("b1", "One")).Pin(),
					Divider(),
					ToolbarItem(Button("b2", "Two")).Priority(ToolbarPriorityHigh),
					Spacer(),
					ToolbarItem(Button("b3", "Three")).Priority(ToolbarPriorityDefault),
					ToolbarItem(Button("b4", "Four")).Priority(ToolbarPriorityLow),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	realKeptMask := func() uint32 {
		var mask uint32
		h.do(func() {
			for i, id := range []string{"b1", "b2", "b3", "b4"} {
				if n := h.w.presented.byID.get("root/host/tb/" + id); n != nil && !n.isHidden() {
					mask |= 1 << i
				}
			}
		})
		return mask
	}

	// Sweep down by 1px and back up by 1px; verify stability on repeat frame at every width
	// and monotonic non-decreasing kept set when widening.
	shrinkMasks := make(map[int]uint32)
	for w := 360; w >= 40; w -= 2 {
		update(h, v, func() { hostW = float32(w) })
		noErrors(t, h)
		m1 := realKeptMask()
		update(h, v, func() { hostW = float32(w) })
		noErrors(t, h)
		m2 := realKeptMask()
		if m1 != m2 {
			t.Fatalf("ping-pong at width %d: mask %#b -> %#b", w, m1, m2)
		}
		shrinkMasks[w] = m1
	}

	var prev uint32
	for w := 40; w <= 360; w += 2 {
		update(h, v, func() { hostW = float32(w) })
		noErrors(t, h)
		m := realKeptMask()
		if m != shrinkMasks[w] {
			t.Fatalf("hysteresis mismatch at width %d: widen %#b != shrink %#b", w, m, shrinkMasks[w])
		}
		if prev&^m != 0 {
			t.Fatalf("non-monotonic kept set at width %d: prev %#b not subset of %#b", w, prev, m)
		}
		prev = m
	}
}

func TestToolbarOverflowEmbeddedViewIncrementalPath(t *testing.T) {
	leafTick := 0
	wrapTick := 0
	var boxW float32 = 280
	rootDirect := false
	clicked := 0

	leafView := newView(func(*Cx) Element {
		return Text(fmt.Sprintf("WrappedLeafText%d", leafTick)).ID("leaf")
	})
	wrapped := newView(func(*Cx) Element {
		if rootDirect {
			return Div().ID("w2").Padding(4).Child(Embed(leafView))
		}
		return Div().ID("w1").Padding(2).Child(
			Text(fmt.Sprintf("W%d:", wrapTick)),
			Embed(leafView),
		)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(boxW).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Embed(wrapped)).Priority(ToolbarPriorityLow).
					Overflow(MenuItem{ID: "m_wrap", Title: "WrappedItem", OnSelect: func(*Cx) { clicked++ }}),
			),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/w1/leaf") == nil {
		t.Fatal("expected initial wrapped embedded view visible on bar")
	}

	// Update leafView -> pathStep(path=true) through Toolbar -> applies wrapper on existing root.
	var pathBefore int
	h.do(func() { pathBefore = h.w.pathViews })
	update(h, leafView, func() { leafTick++ })
	noErrors(t, h)
	var pathAfter int
	h.do(func() { pathAfter = h.w.pathViews })
	if pathAfter <= pathBefore {
		t.Fatalf("expected leafView update to take incremental path through Toolbar: before=%d after=%d", pathBefore, pathAfter)
	}

	// Update wrapped to swap root w1 -> w2 -> pathStep(path=false) -> updates nd.toolbarWrapper/toolbarItem.
	update(h, wrapped, func() {
		rootDirect = true
		wrapTick++
	})
	noErrors(t, h)
	if h.Find("root/tb/w2/leaf") == nil {
		t.Fatal("expected updated w2/leaf visible after embedded view path rebuild")
	}

	// Narrow toolbar so w2 overflows, then open More and click custom Overflow item resolved via specFor vc.toolbarItem.
	update(h, root, func() { boxW = 80 })
	noErrors(t, h)
	if h.Find("root/tb/w2") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected w2 to overflow on narrow bar: w2=%v ov=%v", h.Find("root/tb/w2"), h.Find("root/tb/overflow"))
	}
	must(t, h.Click("root/tb/overflow"))
	must(t, h.Click("root/tb/overflow/menu/m_wrap"))
	noErrors(t, h)
	if clicked != 1 {
		t.Fatalf("clicked = %d, want 1", clicked)
	}
}

func TestToolbarOverflowDialogInsideMoreMenuLayerOrder(t *testing.T) {
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			clicks := 0
			extraClicks := 0
			v := newView(func(*Cx) Element {
				return Div().ID("root").Child(
					Dialog("dlg").Title("Settings").Cancel("Close", nil).Content(
						Toolbar("tb").Width(120).OverflowItems(
							MenuItem{ID: "extra", Title: "Customize", OnSelect: func(*Cx) { extraClicks++ }},
						).Child(
							ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
							Button("b2", "Actions").Width(80).OnClick(func(*Cx) { clicks++ }),
						),
					),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			if h.Find("root/dlg/body/tb/b2") != nil || h.Find("root/dlg/body/tb/overflow") == nil {
				t.Fatalf("expected b2 overflowed inside dialog toolbar: b2=%v ov=%v",
					h.Find("root/dlg/body/tb/b2"), h.Find("root/dlg/body/tb/overflow"))
			}

			// Clicking More inside modal Dialog must mount the overflow menu above the dialog scrim
			// without duplicating the dialog layer or failing layer iteration.
			must(t, h.Click("root/dlg/body/tb/overflow"))
			noErrors(t, h)
			if h.Find("root/dlg/body/tb/overflow/menu/b2") == nil || h.Find("root/dlg/body/tb/overflow/menu/extra") == nil {
				t.Fatalf("expected dialog toolbar overflow menu items: b2=%v extra=%v",
					h.Find("root/dlg/body/tb/overflow/menu/b2"), h.Find("root/dlg/body/tb/overflow/menu/extra"))
			}

			must(t, h.Click("root/dlg/body/tb/overflow/menu/b2"))
			noErrors(t, h)
			if clicks != 1 {
				t.Fatalf("clicks = %d, want 1", clicks)
			}

			must(t, h.Click("root/dlg/body/tb/overflow"))
			must(t, h.Click("root/dlg/body/tb/overflow/menu/extra"))
			noErrors(t, h)
			if extraClicks != 1 {
				t.Fatalf("extraClicks = %d, want 1", extraClicks)
			}
		})
	}
}

func TestToolbarOverflowAnchorRectFloatingLayerDoesNotPinItem(t *testing.T) {
	showFloatPopover := true
	showFloatAnchored := true
	tbW := float32(110)

	v := newView(func(*Cx) Element {
		row := Div().ID("box").Row().Gap(4).Child(
			Button("b1", "Cmd").Width(90),
		)
		if showFloatPopover {
			row.Child(Popover("float_pop").AnchorRect(Rect{X: 16, Y: 90, Width: 80, Height: 24}).Content(Text("Pop")))
		}
		if showFloatAnchored {
			row.Child(Anchored(Text("FloatCard").ID("fcard")).AnchorRect(Rect{X: 120, Y: 90, Width: 80, Height: 24}))
		}
		txt := Text("Note").ID("note").Selectable().Width(60).Menu(func(*Cx) []MenuItem { return []MenuItem{{ID: "txt_cmd", Title: "CopyNote"}} })
		tb := Toolbar("tb").Width(tbW).Child(
			ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
			ToolbarItem(row).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_box", Title: "BoxCmd"}),
			ToolbarItem(txt).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_txt", Title: "NoteCmd"}),
		)
		return Div().ID("root").Padding(8).Child(tb)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Open standalone AnchorRect popover inside box: neither float_pop nor float Anchored should pin box.
	if h.Find("root/tb/box") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected AnchorRect popovers not to pin box on narrow bar: box=%v ov=%v",
			h.Find("root/tb/box"), h.Find("root/tb/overflow"))
	}

	// Open explicit .Menu(...) on Text inside ToolbarItem while wide, then narrow toolbar:
	// Text.Menu sets anchorRect + triggerID, so it should remain pinned while open.
	update(h, v, func() {
		showFloatPopover = false
		showFloatAnchored = false
		tbW = 300
	})
	noErrors(t, h)
	var lineCenter Point
	h.do(func() {
		n := h.w.presented.byID.get("root/tb/note")
		l := n.para.Lines[0]
		cb := n.contentBox()
		lineCenter = Rect{cb.X + l.GlyphLeft, cb.Y + l.Top(), l.GlyphRight - l.GlyphLeft, l.Height}.Center()
	})
	h.ClickAt(lineCenter.X, lineCenter.Y)
	h.Advance(2 * textClickTestInterval)
	noErrors(t, h)
	if h.Find("root/tb/note/menu/txt_cmd") == nil {
		t.Fatal("expected text menu to open")
	}
	update(h, v, func() { tbW = 160 })
	noErrors(t, h)
	if h.Find("root/tb/note") == nil || h.Find("root/tb/note/menu/txt_cmd") == nil {
		t.Fatalf("expected item holding open Text.Menu (anchorRect+triggerID) to stay pinned: note=%v menu=%v",
			h.Find("root/tb/note"), h.Find("root/tb/note/menu/txt_cmd"))
	}
	must(t, h.Press("Escape"))
	noErrors(t, h)
	if h.Find("root/tb/note") != nil {
		t.Fatal("expected note to overflow once its Text.Menu closes")
	}
}

func TestToolbarOverflowNestedToolbarOpenMorePinsOuterItem(t *testing.T) {
	outerW := float32(320)
	var ibClicks int
	v := newView(func(*Cx) Element {
		inner := Toolbar("inner").Width(120).Child(
			ToolbarItem(Button("ia", "IA").Width(48)).Pin(),
			Button("ib", "InnerBtn").Width(80).OnClick(func(*Cx) { ibClicks++ }),
		)
		return Div().ID("root").Padding(8).Child(
			Toolbar("outer").Width(outerW).Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				ToolbarItem(inner).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_inner", Title: "InnerTools"}),
				Button("after", "After").Width(70),
			),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Inner toolbar overflows ib into outer/inner/overflow; click to open inner More menu.
	must(t, h.Click("root/outer/inner/overflow"))
	noErrors(t, h)
	if h.Find("root/outer/inner/overflow/menu/ib") == nil {
		t.Fatal("expected inner More menu open")
	}

	// Narrow outer toolbar: inner would normally overflow before After (same/lower prio or budget),
	// wait: give outer enough space for pin + inner + outer/overflow (48+4+120+4+28=204), not after(+74).
	update(h, v, func() { outerW = 210 })
	noErrors(t, h)
	if h.Find("root/outer/inner") == nil || h.Find("root/outer/inner/overflow/menu/ib") == nil {
		t.Fatalf("expected outer toolbar to pin item with open inner More menu: inner=%v menu=%v",
			h.Find("root/outer/inner"), h.Find("root/outer/inner/overflow/menu/ib"))
	}
	if h.Find("root/outer/after") != nil {
		t.Fatal("expected sibling After to yield/overflow while inner is pinned")
	}

	// Clicking inner More menu item closes it cleanly and executes OnClick; next frame allows inner to unpin.
	must(t, h.Click("root/outer/inner/overflow/menu/ib"))
	noErrors(t, h)
	if ibClicks != 1 {
		t.Fatalf("ibClicks = %d, want 1", ibClicks)
	}

	// Verify once narrowed further below pin + inner when inner menu is closed, inner now overflows.
	update(h, v, func() { outerW = 140 })
	noErrors(t, h)
	if h.Find("root/outer/inner") != nil || h.Find("root/outer/overflow") == nil {
		t.Fatalf("expected inner toolbar to overflow once its More menu closed: inner=%v ov=%v",
			h.Find("root/outer/inner"), h.Find("root/outer/overflow"))
	}
}

func TestToolbarOverflowContainerWrappingEmbedIncrementalPreservesMeta(t *testing.T) {
	tick := 0
	swapRoot := false
	tbW := float32(110)
	clicks := 0

	leafView := newView(func(*Cx) Element {
		if swapRoot {
			return Div().ID("leafwrap").Child(Text(fmt.Sprintf("Swapped%d", tick)))
		}
		return Text(fmt.Sprintf("Leaf%d", tick)).ID("leaf")
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(tbW).Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				ToolbarItem(Div().ID("box").Width(140).Child(Embed(leafView))).
					Priority(ToolbarPriorityLow).
					Overflow(MenuItem{ID: "m_box", Title: "BoxCmd", OnSelect: func(*Cx) { clicks++ }}),
			),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if h.Find("root/tb/box") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected initial box overflowed: box=%v ov=%v", h.Find("root/tb/box"), h.Find("root/tb/overflow"))
	}

	// Mutate only leafView so rebuildPath swaps root inside Div("box"), detaching box.nodeBuild
	// and refreshing box's layout style without rebuilding the outer Toolbar view.
	var pathBefore int
	h.do(func() { pathBefore = h.w.pathViews })
	update(h, leafView, func() {
		tick++
		swapRoot = true
	})
	noErrors(t, h)
	var pathAfter int
	h.do(func() { pathAfter = h.w.pathViews })
	if pathAfter <= pathBefore {
		t.Fatalf("expected leafView update to run incremental path: before=%d after=%d", pathBefore, pathAfter)
	}
	h.do(func() {
		box := h.w.presented.byID.get("root/tb/box")
		if box == nil || !box.collapsed {
			t.Fatalf("expected wrapped box to remain collapsed after incremental detachNodeBuild: box=%v", box)
		}
	})

	must(t, h.Click("root/tb/overflow"))
	must(t, h.Click("root/tb/overflow/menu/m_box"))
	noErrors(t, h)
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1 (custom Overflow metadata lost on incremental path)", clicks)
	}

	// Widen bar and ensure box restores cleanly.
	update(h, root, func() { tbW = 280 })
	noErrors(t, h)
	if h.Find("root/tb/box") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected widened box visible again: box=%v ov=%v", h.Find("root/tb/box"), h.Find("root/tb/overflow"))
	}
}

func TestToolbarOverflowCollapsedRichLinkCannotFocusAndRebuildsOnWiden(t *testing.T) {
	tbW := float32(90)
	linkClicks := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(8).Child(
			Toolbar("tb").Width(tbW).Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				ToolbarItem(
					Rich(Span("Read "), Span("Documentation").Link(func(*Cx) { linkClicks++ })).
						ID("rich").Width(140),
				).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_rich", Title: "Documentation"}),
			).OverflowItems(MenuItem{ID: "m1", Title: "More"}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		r := f.byID.get("root/tb/rich")
		ln := f.byID.get("root/tb/rich/link0")
		if r == nil || !r.collapsed || ln == nil || !ln.collapsed || !ln.isHidden() {
			t.Fatalf("expected collapsed propagated to Rich link child: rich=%+v link=%+v", r, ln)
		}
	})

	// Collapsed link must reject focus and must not be exposed/activatable by Agent.
	h.Focus("root/tb/rich/link0")
	if got := h.Focused(); got == "root/tb/rich/link0" {
		t.Fatalf("collapsed link accepted focus: %q", got)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract, agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if obs.Tree.Find("root/tb/rich/link0") != nil {
		t.Fatal("collapsed rich link appeared in Agent semantic tree")
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/rich/link0", Op: agent.OpActivate}); err == nil {
		t.Fatal("expected Agent Act on collapsed rich link to fail")
	}
	if linkClicks != 0 {
		t.Fatalf("linkClicks = %d, want 0", linkClicks)
	}

	// Widening back must clear collapsed on both Rich and link0 and allow focus/click again.
	update(h, v, func() { tbW = 300 })
	noErrors(t, h)
	h.Focus("root/tb/rich/link0")
	if got := h.Focused(); got != "root/tb/rich/link0" {
		t.Fatalf("expected uncollapsed link to accept focus, got %q", got)
	}
	must(t, h.Press("Enter"))
	noErrors(t, h)
	if linkClicks != 1 {
		t.Fatalf("linkClicks = %d, want 1", linkClicks)
	}
}

func TestToolbarOverflowCollapsedPausesOnSizeChange(t *testing.T) {
	tbW := float32(300)
	itemW := float32(120)
	plainHidden := false
	outerTick := 0
	var watchedSizes []Size
	var hiddenSizes []Size

	tbView := newView(func(*Cx) Element {
		return Toolbar("tb").Width(tbW).Child(
			ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
			ToolbarItem(
				Div().ID("watched").Width(itemW).Height(24).OnSizeChange(func(_ *Cx, s Size) {
					watchedSizes = append(watchedSizes, s)
				}),
			).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_watch", Title: "Watched"}),
		)
	})
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(8).Child(
			Embed(tbView),
			Text(fmt.Sprintf("Outer %d", outerTick)),
			Div().ID("plain_hidden").Width(80).Height(20).Hidden(plainHidden).OnSizeChange(func(_ *Cx, s Size) {
				hiddenSizes = append(hiddenSizes, s)
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if len(watchedSizes) != 1 || watchedSizes[0] != (Size{120, 24}) {
		t.Fatalf("initial watchedSizes = %+v, want [{120 24}]", watchedSizes)
	}

	// Narrow toolbar so watched collapses AND explicitly hide plain_hidden to confirm Hidden(true) contract stays unchanged.
	update(h, tbView, func() { tbW = 90 })
	update(h, v, func() { plainHidden = true })
	noErrors(t, h)
	if len(watchedSizes) != 1 {
		t.Fatalf("collapsed item emitted spurious OnSizeChange: %+v", watchedSizes)
	}
	if len(hiddenSizes) != 2 || hiddenSizes[1] != (Size{}) {
		t.Fatalf("plain Hidden(true) OnSizeChange contract regressed: %+v", hiddenSizes)
	}

	// Trigger outer sibling update while collapsed tbView is kept/shared (keepsPlacement -> addSizeWatchers).
	update(h, v, func() { outerTick++ })
	noErrors(t, h)
	if len(watchedSizes) != 1 {
		t.Fatalf("shared collapsed item emitted spurious OnSizeChange: %+v", watchedSizes)
	}

	// Trigger inner layout change while collapsed (samePlacement path) — still zero callbacks.
	update(h, tbView, func() { tbW = 88 })
	noErrors(t, h)
	if len(watchedSizes) != 1 {
		t.Fatalf("steady collapsed item emitted spurious OnSizeChange: %+v", watchedSizes)
	}

	// Widen back with same size: no duplicate callback; then change width: new size fires cleanly.
	update(h, tbView, func() { tbW = 300 })
	noErrors(t, h)
	if len(watchedSizes) != 1 {
		t.Fatalf("restoring same-sized item should not emit extra callback: %+v", watchedSizes)
	}
	update(h, tbView, func() { itemW = 150 })
	noErrors(t, h)
	if len(watchedSizes) != 2 || watchedSizes[1] != (Size{150, 24}) {
		t.Fatalf("watchedSizes after resize = %+v, want [{120 24} {150 24}]", watchedSizes)
	}
}

func TestToolbarOverflowLayerSiblingPopoverTriggerPinsItem(t *testing.T) {
	var f2Open = true
	var popRef Ref
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().Child(
			Button("base_anchor", "Base"),
		)
		root.Child(
			Popover("f1").Label("Layer 1").Content(
				Div().ID("wrap").Width(180).Child(
					Toolbar("ltb").Child(
						ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
						ToolbarItem(Button("target", "TrigBtn").Width(90).Ref(&popRef)).
							Priority(ToolbarPriorityLow),
						ToolbarItem(Button("extra", "Extra").Width(60)).
							Priority(ToolbarPriorityHigh),
					),
				),
			),
		)
		if f2Open {
			root.Child(
				Popover("f2").Label("Layer 2").Trigger(&popRef).
					OnDismiss(func(*Cx) { f2Open = false }).
					Content(Text("Sibling Popover")),
			)
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// f2 is queued AFTER f1 in the root view (same batch in b.layers before f1 layout);
	// under D2550 Scheme B, pre-registered sibling f2 still pins "target" in f1.
	if h.Find("root/f1/wrap/ltb/target") == nil || h.Find("root/f2") == nil {
		t.Fatalf("expected target pinned in f1 while sibling f2 triggers it: target=%v f2=%v",
			h.Find("root/f1/wrap/ltb/target"), h.Find("root/f2"))
	}
	if h.Find("root/f1/wrap/ltb/extra") != nil || h.Find("root/f1/wrap/ltb/overflow") == nil {
		t.Fatalf("expected extra yielded and overflow shown: extra=%v ov=%v",
			h.Find("root/f1/wrap/ltb/extra"), h.Find("root/f1/wrap/ltb/overflow"))
	}

	// Dismissing f2 unpins "target" (Low prio) so "extra" (High prio) returns to primary bar.
	must(t, h.Press("Escape"))
	noErrors(t, h)
	if h.Find("root/f1/wrap/ltb/target") != nil || h.Find("root/f1/wrap/ltb/extra") == nil {
		t.Fatalf("expected target to overflow once sibling f2 closes: target=%v extra=%v",
			h.Find("root/f1/wrap/ltb/target"), h.Find("root/f1/wrap/ltb/extra"))
	}
}

func TestToolbarOverflowCollapsedNoExitGhost(t *testing.T) {
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			tbW := float32(300)
			hideItem := false
			v := newView(func(*Cx) Element {
				return Div().ID("root").Padding(8).Child(
					Toolbar("tb").Width(tbW).Child(
						ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
						ToolbarItem(Button("b_exit", "ExitBtn").Width(90).Exit(Fade).Hidden(hideItem)).
							Priority(ToolbarPriorityLow),
					),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			// 1. Narrowing toolbar collapses b_exit -> must not spawn an exit ghost or overflow animation.
			update(h, v, func() { tbW = 90 })
			noErrors(t, h)
			var ghosts int
			h.do(func() { ghosts = len(h.w.presented.exitGhosts()) })
			if ghosts != 0 || h.Animating() {
				t.Fatalf("collapsed item spawned exit ghost: ghosts=%d animating=%v", ghosts, h.Animating())
			}

			// 2. Active ghost started by Hidden(true) while wide must terminate instead of continuing if item becomes collapsed.
			update(h, v, func() { tbW = 300; hideItem = false })
			noErrors(t, h)
			update(h, v, func() { hideItem = true })
			noErrors(t, h)
			h.do(func() { ghosts = len(h.w.presented.exitGhosts()) })
			if ghosts != 1 || !h.Animating() {
				t.Fatalf("expected Hidden(true) to start normal exit ghost: ghosts=%d animating=%v", ghosts, h.Animating())
			}
			update(h, v, func() { hideItem = false; tbW = 90 })
			noErrors(t, h)
			h.do(func() { ghosts = len(h.w.presented.exitGhosts()) })
			if ghosts != 0 {
				t.Fatalf("expected active exit ghost suppressed when item becomes toolbar-collapsed, got %d", ghosts)
			}
		})
	}
}

func TestToolbarOverflowReservedOverflowID(t *testing.T) {
	checkReservedErr := func(t *testing.T, errs []error, wantID string) {
		t.Helper()
		if len(errs) == 0 {
			t.Fatalf("expected reserved overflow ID error for %q, got none", wantID)
		}
		msg := errs[0].Error()
		if !strings.Contains(msg, "reserved") || !strings.Contains(msg, wantID) || !strings.Contains(msg, "rename") {
			t.Fatalf("error %q missing reserved-ID guidance for %q", msg, wantID)
		}
	}

	// 1. Direct child + ID-less wrapper + static OverflowItems under ToolbarOverflowNone.
	for _, tc := range []struct {
		name string
		el   func() Element
		id   string
	}{
		{
			name: "dynamic-direct",
			el: func() Element {
				return Div().ID("root").Child(Toolbar("tb").Child(Button("overflow", "App")))
			},
			id: "root/tb/overflow",
		},
		{
			name: "dynamic-idless-wrapper",
			el: func() Element {
				return Div().ID("root").Child(Toolbar("tb").Child(Div().Child(Button("overflow", "App"))))
			},
			id: "root/tb/overflow",
		},
		{
			name: "static-overflow-none-with-items",
			el: func() Element {
				return Div().ID("root").Child(
					Toolbar("tb").OverflowMode(ToolbarOverflowNone).
						OverflowItems(MenuItem{ID: "m1", Title: "M1"}).
						Child(Button("overflow", "App")),
				)
			},
			id: "root/tb/overflow",
		},
		{
			name: "unnamed-static-overflow",
			el: func() Element {
				return Div().Child(
					Toolbar("").OverflowMode(ToolbarOverflowNone).
						OverflowItems(MenuItem{ID: "m1", Title: "M1"}).
						Child(Button("overflow", "App")),
				)
			},
			id: "overflow",
		},
	} {
		for _, verify := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/verify=%v", tc.name, verify), func(t *testing.T) {
				v := newView(func(*Cx) Element { return tc.el() })
				h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: verify})
				defer h.Close()
				checkReservedErr(t, h.Errors(), tc.id)
			})
		}
	}

	// 2. Embedded view switching via incremental path into "overflow" (dynamic and static OverflowItems).
	for _, overflowNoneStatic := range []bool{false, true} {
		for _, verify := range []bool{false, true} {
			t.Run(fmt.Sprintf("embed-incremental/static=%v/verify=%v", overflowNoneStatic, verify), func(t *testing.T) {
				useOverflowID := false
				inner := newView(func(*Cx) Element {
					if useOverflowID {
						return Div().Child(Button("overflow", "Bad"))
					}
					return Button("ok", "OK")
				})
				outer := newView(func(*Cx) Element {
					tb := Toolbar("tb").Child(Embed(inner))
					if overflowNoneStatic {
						tb.OverflowMode(ToolbarOverflowNone).OverflowItems(MenuItem{ID: "m1", Title: "M1"})
					}
					return Div().ID("root").Child(tb)
				})
				h := NewHeadless(outer, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				if h.Find("root/tb/ok") == nil {
					t.Fatal("expected initial ok button")
				}

				update(h, inner, func() { useOverflowID = true })
				checkReservedErr(t, h.Errors(), "root/tb/overflow")
				// Failed frame must roll back cleanly leaving "ok" presented.
				if h.Find("root/tb/ok") == nil {
					t.Fatal("failed collision frame should roll back cleanly")
				}

				update(h, inner, func() { useOverflowID = false })
				if got := len(h.Errors()); got != 1 {
					t.Fatalf("expected recovery frame without new errors, got %v", h.Errors())
				}
			})
		}
	}

	// 3. Cached view (keepView / shareViewNode) colliding when parent adds OverflowItems.
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached-view-add-overflow/verify=%v", verify), func(t *testing.T) {
			hasStatic := false
			inner := newView(func(*Cx) Element { return Button("overflow", "SharedApp") })
			outer := newView(func(*Cx) Element {
				tb := Toolbar("tb").OverflowMode(ToolbarOverflowNone).Child(Embed(inner))
				if hasStatic {
					tb.OverflowItems(MenuItem{ID: "m1", Title: "M1"})
				}
				return Div().ID("root").Child(tb)
			})
			h := NewHeadless(outer, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if h.Find("root/tb/overflow") == nil {
				t.Fatal("expected app overflow button in pure OverflowNone mode")
			}

			update(h, outer, func() { hasStatic = true })
			checkReservedErr(t, h.Errors(), "root/tb/overflow")
		})
	}

	// 4. Exceptions allowed: pure ToolbarOverflowNone without OverflowItems + scoped descendant "overflow".
	{
		pureClicks := 0
		scopedClicks := 0
		nestedEmbed := newView(func(*Cx) Element {
			return Button("overflow", "NestedScoped").OnClick(func(*Cx) { scopedClicks++ })
		})
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				Toolbar("pure_none").OverflowMode(ToolbarOverflowNone).Child(
					Button("overflow", "CustomOverflow").OnClick(func(*Cx) { pureClicks++ }),
				),
				Toolbar("scoped").Width(240).Child(
					Div().ID("grp").Row().Gap(4).Child(
						Button("overflow", "GroupOverflow").OnClick(func(*Cx) { scopedClicks++ }),
					),
					Div().ID("emb").Child(Embed(nestedEmbed)),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		must(t, h.Click("root/pure_none/overflow"))
		must(t, h.Click("root/scoped/grp/overflow"))
		must(t, h.Click("root/scoped/emb/overflow"))
		noErrors(t, h)
		if pureClicks != 1 || scopedClicks != 2 {
			t.Fatalf("unexpected exception click counts: pure=%d scoped=%d", pureClicks, scopedClicks)
		}
	}

	// 5. Inline stack buffer boundaries: cap=2, cap+1=3 heap slow path, and cross-frame reuse cleanup.
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("reserved-stack-cap-slowpath/verify=%v", verify), func(t *testing.T) {
			depth3Collide := true
			depth1PostCollide := false
			okClicks := 0
			v := newView(func(*Cx) Element {
				tb3 := Toolbar("tb3").Child(Button("deep_ok", "DeepOK"))
				if depth3Collide {
					tb3.Child(Button("overflow", "Depth3Bad"))
				} else {
					tb3.Child(Div().ID("scoped").Child(Button("overflow", "ScopedOK").OnClick(func(*Cx) { okClicks++ })))
				}
				tb1 := Toolbar("tb1").Child(
					Toolbar("tb2").Child(tb3),
				)
				if depth1PostCollide {
					tb1.Child(Button("overflow", "OuterBadAfterPop"))
				}
				return Div().ID("root").Child(tb1)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 220, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			checkReservedErr(t, h.Errors(), "root/tb1/tb2/tb3/overflow")

			// Frame 2: recover with clean 3-level nested toolbars (cap+1 stack unwind leaves no residue).
			update(h, v, func() { depth3Collide = false })
			if got := len(h.Errors()); got != 1 {
				t.Fatalf("expected recovery frame without new errors, got %v", h.Errors())
			}
			must(t, h.Click("root/tb1/tb2/tb3/scoped/overflow"))
			if okClicks != 1 {
				t.Fatalf("okClicks = %d, want 1", okClicks)
			}

			// Frame 3: outer sibling after popping depth-3 stack still catches reserved "root/tb1/overflow".
			update(h, v, func() { depth1PostCollide = true })
			errs := h.Errors()
			if len(errs) != 2 || !strings.Contains(errs[1].Error(), "root/tb1/overflow") || !strings.Contains(errs[1].Error(), "reserved") {
				t.Fatalf("expected second reserved error for root/tb1/overflow, got %v", errs)
			}
		})
	}
}

func TestToolbarOverflowMinSizeAndParentRowAutoMin(t *testing.T) {
	// 1. Flex1() Toolbar + unshrinkable sibling in narrow Row(Width=200):
	// Without default MinWidth(0), tb keeps at least Pin(48)+gap(4)+More and More stays clickable inside tb!
	{
		explicitZeroMin := false
		scrollExitMin := false
		moreActionClicks := 0
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Flex1().Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				Button("b2", "MediumAction").Width(90).OnClick(func(*Cx) { moreActionClicks++ }),
			)
			if explicitZeroMin {
				tb.MinWidth(0)
			}
			if scrollExitMin {
				tb.OverflowXScroll()
			}
			return Div().ID("root").Row().Width(200).Gap(4).Child(
				tb,
				Button("side", "Side").Width(160).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		tbNode := h.Find("root/tb")
		pinNode := h.Find("root/tb/pin")
		ovNode := h.Find("root/tb/overflow")
		if tbNode == nil || pinNode == nil || ovNode == nil {
			t.Fatalf("missing expected nodes: tb=%v pin=%v ov=%v", tbNode, pinNode, ovNode)
		}
		// tb must NOT crush below Pin + gap + More (~80px).
		if tbNode.Bounds[2] < pinNode.Bounds[2]+4+ovNode.Bounds[2]-0.5 {
			t.Fatalf("toolbar crushed below fixed+more minimum: tbW=%.1f pinW=%.1f ovW=%.1f",
				tbNode.Bounds[2], pinNode.Bounds[2], ovNode.Bounds[2])
		}
		// More button rect must fit completely inside toolbar bounds so pointer click hits it cleanly.
		if ovNode.Bounds[0]+ovNode.Bounds[2] > tbNode.Bounds[0]+tbNode.Bounds[2]+0.5 {
			t.Fatalf("More button exceeds toolbar clip/bounds: ov=%v tb=%v", ovNode.Bounds, tbNode.Bounds)
		}
		must(t, h.Click("root/tb/overflow"))
		must(t, h.Click("root/tb/overflow/menu/b2"))
		noErrors(t, h)
		if moreActionClicks != 1 {
			t.Fatalf("moreActionClicks = %d, want 1", moreActionClicks)
		}

		// Explicit .MinWidth(0) allows shrinking back below min-content (< 48px).
		update(h, v, func() { explicitZeroMin = true })
		noErrors(t, h)
		if got := h.Find("root/tb").Bounds[2]; got >= 48 {
			t.Fatalf("explicit MinWidth(0) did not opt out of auto min size: tbW=%.1f", got)
		}

		// OverflowXScroll also opts out of automatic minimum width.
		update(h, v, func() { explicitZeroMin = false; scrollExitMin = true })
		noErrors(t, h)
		if got := h.Find("root/tb").Bounds[2]; got >= 48 {
			t.Fatalf("OverflowXScroll did not opt out of auto min size: tbW=%.1f", got)
		}
	}

	// 2. Short collapsible item (< More) stays visible in tight Row without static OverflowItems;
	// with static OverflowItems, More is counted on both endpoints so short item collapses.
	{
		hasStatic := false
		v := newView(func(*Cx) Element {
			tb := Toolbar("tb").Flex1().Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				Button("short", "S").Width(14),
			)
			if hasStatic {
				tb.OverflowItems(MenuItem{ID: "extra", Title: "Extra"})
			}
			return Div().ID("root").Row().Width(120).Gap(4).Child(
				tb,
				Button("side", "Side").Width(100).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Pin(48)+gap(4)+short(14)=66 <= Pin(48)+gap(4)+More(>=24): short stays on primary bar, More hidden.
		if h.Find("root/tb/short") == nil || h.Find("root/tb/overflow") != nil {
			t.Fatalf("expected short item kept without More: short=%v ov=%v",
				h.Find("root/tb/short"), h.Find("root/tb/overflow"))
		}

		update(h, v, func() { hasStatic = true })
		noErrors(t, h)
		if h.Find("root/tb/short") != nil || h.Find("root/tb/overflow") == nil {
			t.Fatalf("expected short item collapsed when static OverflowItems adds More to both endpoints: short=%v ov=%v",
				h.Find("root/tb/short"), h.Find("root/tb/overflow"))
		}
	}

	// 3. Parent flex + wrapable/min20-max80 collapsible child in tight Row: must NOT shrink below Fixed+More.
	{
		clicks := 0
		v := newView(func(*Cx) Element {
			// Text with wrapping allows MinContent << MaxContent while Toolbar measures flex basis at MaxContent.
			wrapItem := Div().Row().MaxWidth(80).Child(
				Text("AlphaBetaGammaDelta").OverflowWrap(OverflowWrapAnywhere),
			)
			return Div().ID("root").Row().Width(100).Gap(4).Child(
				Toolbar("tb").Flex1().Child(
					ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
					ToolbarItem(wrapItem).Priority(ToolbarPriorityLow).
						Overflow(MenuItem{ID: "m_wrap", Title: "Wrapped", OnSelect: func(*Cx) { clicks++ }}),
				),
				Button("side", "Side").Width(90).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		tbNode := h.Find("root/tb")
		pinNode := h.Find("root/tb/pin")
		ovNode := h.Find("root/tb/overflow")
		if tbNode == nil || pinNode == nil || ovNode == nil {
			t.Fatalf("missing nodes in 20/80 UI test: tb=%v pin=%v ov=%v", tbNode, pinNode, ovNode)
		}
		if tbNode.Bounds[2] < pinNode.Bounds[2]+4+ovNode.Bounds[2]-0.5 ||
			ovNode.Bounds[0]+ovNode.Bounds[2] > tbNode.Bounds[0]+tbNode.Bounds[2]+0.5 {
			t.Fatalf("More crushed or clipped outside tb: tb=%v pin=%v ov=%v", tbNode.Bounds, pinNode.Bounds, ovNode.Bounds)
		}
		must(t, h.Click("root/tb/overflow"))
		must(t, h.Click("root/tb/overflow/menu/m_wrap"))
		noErrors(t, h)
		if clicks != 1 {
			t.Fatalf("clicks = %d, want 1", clicks)
		}
	}

	// 4. Vertical toolbar symmetry: Flex1() + unshrinkable sibling preserves Pin + gap + More height;
	// explicit .MinHeight(0) restores shrinking.
	{
		explicitZeroMinH := false
		moreClicks := 0
		v := newView(func(*Cx) Element {
			tb := Toolbar("vtb").Vertical().Flex1().Child(
				ToolbarItem(Button("pin", "Pin").Height(40)).Pin(),
				Button("b2", "TallAction").Height(80).OnClick(func(*Cx) { moreClicks++ }),
			)
			if explicitZeroMinH {
				tb.MinHeight(0)
			}
			return Div().ID("root").Column().Height(180).Grow(0).Gap(4).Child(
				tb,
				Button("bottom", "Bottom").Height(150).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		tbNode := h.Find("root/vtb")
		pinNode := h.Find("root/vtb/pin")
		ovNode := h.Find("root/vtb/overflow")
		if tbNode == nil || pinNode == nil || ovNode == nil {
			t.Fatalf("missing vertical nodes: tb=%v pin=%v ov=%v", tbNode, pinNode, ovNode)
		}
		if tbNode.Bounds[3] < pinNode.Bounds[3]+4+ovNode.Bounds[3]-0.5 ||
			ovNode.Bounds[1]+ovNode.Bounds[3] > tbNode.Bounds[1]+tbNode.Bounds[3]+0.5 {
			t.Fatalf("vertical More crushed or clipped: tb=%v pin=%v ov=%v", tbNode.Bounds, pinNode.Bounds, ovNode.Bounds)
		}
		must(t, h.Click("root/vtb/overflow"))
		must(t, h.Click("root/vtb/overflow/menu/b2"))
		noErrors(t, h)
		if moreClicks != 1 {
			t.Fatalf("vertical moreClicks = %d, want 1", moreClicks)
		}

		update(h, v, func() { explicitZeroMinH = true })
		noErrors(t, h)
		if got := h.Find("root/vtb").Bounds[3]; got >= 40 {
			t.Fatalf("explicit MinHeight(0) did not opt out of auto min height: tbH=%.1f", got)
		}
	}
}

func TestToolbarOverflowScrollKeepChildrenCollapsePropagation(t *testing.T) {
	for _, scDim := range []struct {
		name string
		w, h float32
	}{
		{"visible-40", 100, 40},
		{"zero-zero-keepChildren", 0, 0},
	} {
		for _, verify := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/verify=%v", scDim.name, verify), func(t *testing.T) {
				var boxW float32 = 260
				clicks := 0
				scView := newView(func(*Cx) Element {
					return Div().ID("sc_wrap").Width(120).Child(
						Div().ID("sc").OverflowYScroll().Width(scDim.w).Height(scDim.h).Child(
							Button("sc_btn", "InsideScroll").OnClick(func(*Cx) { clicks++ }),
						),
					)
				})
				v := newView(func(*Cx) Element {
					return Div().ID("root").Padding(8).Child(
						Div().ID("host").Width(boxW).Child(
							Toolbar("tb").Child(
								ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
								ToolbarItem(Embed(scView)).
									Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_sc", Title: "ScrollAct"}),
							),
						),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 220, ManualClock: true, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				if h.Find("root/host/tb/sc_wrap/sc/sc_btn") == nil {
					t.Fatal("expected scroll descendant visible while wide")
				}

				// Collapse outer wrapper via shareView+copyShared; keepChildren on sc must see
				// old.collapsed != n.collapsed and fall back to per-child collapse propagation.
				update(h, v, func() { boxW = 110 })
				noErrors(t, h)
				if h.Find("root/host/tb/sc_wrap/sc/sc_btn") != nil {
					t.Fatal("collapsed scroll descendant leaked into accessibility tree")
				}
				c := h.Agent()
				_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
				must(t, err)
				obs, err := c.Observe(agent.ObserveParams{})
				must(t, err)
				if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/host/tb/sc_wrap/sc/sc_btn", Op: agent.OpActivate}); err == nil {
					t.Fatal("Agent must not activate button inside collapsed scroll container")
				}
				var btnCollapsed bool
				h.do(func() { btnCollapsed = h.w.presented.byID.get("root/host/tb/sc_wrap/sc/sc_btn").collapsed })
				if !btnCollapsed {
					t.Fatal("expected sc_btn.collapsed == true when ancestor collapsed")
				}

				// Re-widen: scroll descendant recovers collapsed=false and (for visible dim) Click works.
				update(h, v, func() { boxW = 260 })
				noErrors(t, h)
				h.do(func() { btnCollapsed = h.w.presented.byID.get("root/host/tb/sc_wrap/sc/sc_btn").collapsed })
				if btnCollapsed {
					t.Fatal("expected sc_btn.collapsed == false after widening")
				}
				if scDim.h > 0 {
					must(t, h.Click("root/host/tb/sc_wrap/sc/sc_btn"))
					if clicks != 1 {
						t.Fatalf("clicks = %d, want 1", clicks)
					}
				}
			})
		}
	}
}

func TestToolbarOverflowMoreLayerDeclarationOrder(t *testing.T) {
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verify=%v", verify), func(t *testing.T) {
			var boxW float32 = 120
			afterPopOpen := false
			var afterRef Ref
			itemClicks := 0
			v := newView(func(*Cx) Element {
				root := Div().ID("root").Column().Gap(8).Child(
					Div().ID("host").Width(boxW).Child(
						Toolbar("tb").Child(
							ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
							Button("b2", "Action2").Width(90).OnClick(func(*Cx) { itemClicks++ }),
						),
					),
					Button("later_btn", "Later").Ref(&afterRef),
				)
				if afterPopOpen {
					root.Child(
						Popover("after_pop").Label("After Popover").Trigger(&afterRef).
							OnDismiss(func(*Cx) { afterPopOpen = false }).
							Content(Text("Declared after Toolbar")),
					)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 260, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			// Open Toolbar More menu first, then open sibling Popover declared after Toolbar.
			must(t, h.Click("root/host/tb/overflow"))
			update(h, v, func() { afterPopOpen = true })
			noErrors(t, h)

			var menuIdx, popIdx = -1, -1
			h.do(func() {
				layers := h.w.presented.root.children[1:]
				for i, l := range layers {
					switch l.layerID() {
					case "root/host/tb/overflow/menu":
						menuIdx = i
					case "root/after_pop":
						popIdx = i
					}
				}
			})
			if menuIdx < 0 || popIdx < 0 || menuIdx >= popIdx {
				t.Fatalf("More layer order reversed vs later sibling Popover: menuIdx=%d popIdx=%d", menuIdx, popIdx)
			}

			// First Escape closes later-declared top layer (after_pop), keeping More menu intact;
			// second Escape closes More menu.
			must(t, h.Press("escape"))
			noErrors(t, h)
			if h.Find("root/after_pop") != nil || h.Find("root/host/tb/overflow/menu") == nil {
				t.Fatalf("first Escape should close top after_pop leaving More menu open: after_pop=%v menu=%v",
					h.Find("root/after_pop"), h.Find("root/host/tb/overflow/menu"))
			}
			must(t, h.Press("escape"))
			noErrors(t, h)
			if h.Find("root/host/tb/overflow/menu") != nil {
				t.Fatal("second Escape should close More menu")
			}

			// Widening while More open removes placeholder cleanly without leaving nil layer.
			must(t, h.Click("root/host/tb/overflow"))
			update(h, v, func() { boxW = 300 })
			noErrors(t, h)
			if h.Find("root/host/tb/overflow") != nil || h.Find("root/host/tb/overflow/menu") != nil {
				t.Fatal("expected More button and menu gone after widening")
			}
		})
	}
}

func TestToolbarOverflowPriorDialogAboveOpenMore(t *testing.T) {
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprintf("verify=%v", verify), func(t *testing.T) {
			dlgOpen := false
			itemClicks := 0
			v := newView(func(*Cx) Element {
				root := Div().ID("root").Column().Gap(8)
				if dlgOpen {
					root.Child(
						Dialog("dlg").Title("Confirm").
							Cancel("Close", nil).
							OnDismiss(func(*Cx) { dlgOpen = false }),
					)
				}
				root.Child(
					Div().ID("host").Width(120).Child(
						Toolbar("tb").Child(
							ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
							Button("b2", "Action2").Width(90).OnClick(func(*Cx) { itemClicks++ }),
						),
					),
				)
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 260, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			// 1. Open More menu while earlier-declared Dialog is closed.
			must(t, h.Click("root/host/tb/overflow"))
			noErrors(t, h)
			b2Item := h.Find("root/host/tb/overflow/menu/b2")
			if b2Item == nil {
				t.Fatal("expected More menu item b2 visible")
			}

			// 2. Open earlier-declared Dialog while More menu stays open: Dialog + scrim
			// must render and handle input above the More menu layer.
			update(h, v, func() { dlgOpen = true })
			noErrors(t, h)

			menuIdx, dlgIdx := -1, -1
			var topModalID string
			var dlgScrim bool
			h.do(func() {
				layers := h.w.presented.root.children[1:]
				for i, l := range layers {
					if l.layerID() == "root/host/tb/overflow/menu" {
						menuIdx = i
					} else if l.layer != nil && l.layer.scrim && len(l.children) == 1 && l.children[0].id == "root/dlg" {
						dlgIdx = i
						dlgScrim = true
					}
				}
				if h.w.presented.modal != nil {
					topModalID = h.w.presented.modal.id
				}
			})
			if menuIdx < 0 || dlgIdx < 0 || menuIdx >= dlgIdx || !dlgScrim || topModalID != "root/dlg" {
				t.Fatalf("Dialog must sit above open More menu: menuIdx=%d dlgIdx=%d scrim=%v topModal=%q",
					menuIdx, dlgIdx, dlgScrim, topModalID)
			}

			// 3. First Escape closes the top Dialog, uncovering the still-open More menu.
			must(t, h.Press("escape"))
			noErrors(t, h)
			if dlgOpen || h.Find("root/dlg") != nil || h.Find("root/host/tb/overflow/menu/b2") == nil {
				t.Fatalf("first Escape should dismiss Dialog while keeping More menu open: dlgOpen=%v dlg=%v b2=%v",
					dlgOpen, h.Find("root/dlg"), h.Find("root/host/tb/overflow/menu/b2"))
			}

			// 4. Open Dialog again over the open More menu and click the coordinates where b2 rendered:
			// the upper Dialog layer intercepts the hit so underlying b2 is never triggered.
			update(h, v, func() { dlgOpen = true })
			noErrors(t, h)
			b2CenterX := b2Item.Bounds[0] + b2Item.Bounds[2]/2
			b2CenterY := b2Item.Bounds[1] + b2Item.Bounds[3]/2
			h.ClickAt(b2CenterX, b2CenterY)
			noErrors(t, h)
			if itemClicks != 0 || !dlgOpen {
				t.Fatalf("upper Dialog layer must intercept click at More item coordinates: clicks=%d dlgOpen=%v",
					itemClicks, dlgOpen)
			}

			// 5. Dismiss Dialog and confirm opening & clicking b2 works normally.
			must(t, h.Press("escape"))
			must(t, h.Click("root/host/tb/overflow"))
			must(t, h.Click("root/host/tb/overflow/menu/b2"))
			noErrors(t, h)
			if itemClicks != 1 {
				t.Fatalf("expected More menu item clickable after Dialog closes, clicks=%d want 1", itemClicks)
			}
		})
	}
}

func TestToolbarOverflowListShiftF10SkipsCollapsedSubtree(t *testing.T) {
	collapsedCtxOpened := 0
	visibleCtxOpened := 0
	sel := 0

	runCase := func(t *testing.T, withVisibleFallback bool) {
		t.Helper()
		collapsedCtxOpened, visibleCtxOpened, sel = 0, 0, 0
		v := newView(func(*Cx) Element {
			tb := Toolbar("row_tb").Width(132).Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				ToolbarItem(
					Div().ID("ctx_btn").Width(90).Height(28).
						ContextMenu(func(*Cx) []MenuItem {
							collapsedCtxOpened++
							return []MenuItem{{ID: "bad", Title: "CollapsedItem"}}
						}),
				).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_ctx", Title: "CtxItem"}),
			)
			if withVisibleFallback {
				tb.Child(
					ToolbarItem(
						Div().ID("vis_ctx").Width(40).Height(28).
							ContextMenu(func(*Cx) []MenuItem {
								visibleCtxOpened++
								return []MenuItem{{ID: "good", Title: "VisibleItem"}}
							}),
					).Priority(ToolbarPriorityHigh).Overflow(MenuItem{ID: "m_vis", Title: "VisItem"}),
				)
			}
			return Div().ID("root").Child(
				List("list", Slice([]string{"r0"}, func(s string) string { return s }), func(_ *Cx, _ string, _ int) Element {
					return Div().Row().AlignItems(Center).Child(tb)
				}).EstimatedRowHeight(40).Selected(sel).OnSelect(func(_ *Cx, i int) { sel = i }).Width(300).Height(120),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/list")
		must(t, h.Press("shift-f10"))
		noErrors(t, h)
		if collapsedCtxOpened != 0 {
			t.Fatalf("Shift+F10 opened context menu of collapsed item (%d times)", collapsedCtxOpened)
		}
		if h.Find("root/list/r0/row_tb/ctx_btn") != nil || h.Find("root/list/r0/row_tb/ctx_btn/menu") != nil {
			t.Fatal("Shift+F10 must not pin collapsed context menu item back onto primary bar")
		}
		if withVisibleFallback && visibleCtxOpened != 1 {
			t.Fatalf("visibleCtxOpened = %d, want 1", visibleCtxOpened)
		}
	}

	t.Run("no-fallback-ignores-collapsed", func(t *testing.T) { runCase(t, false) })
	t.Run("picks-visible-sibling-over-collapsed", func(t *testing.T) { runCase(t, true) })
}

func TestToolbarOverflowDragAutoScrollSkipsCollapsed(t *testing.T) {
	var boxW float32 = 240
	v := newView(func(*Cx) Element {
		sc := Div().ID("drag_sc").Column().OverflowYScroll().Width(90).Height(60).Child(
			Div().Height(240).Shrink(0),
		)
		return Div().ID("root").Padding(8).Child(
			Div().ID("host").Width(boxW).Child(
				Toolbar("tb").Child(
					ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
					ToolbarItem(sc).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_sc", Title: "Scroller"}),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true})
	defer h.Close()
	noErrors(t, h)

	const scrollID = "root/host/tb/drag_sc"
	h.do(func() {
		scNode := h.w.presented.byID.get(scrollID)
		if scNode == nil || scNode.scrollMax.Y < 100 {
			t.Fatalf("expected scrollable drag_sc, node=%v maxY=%v", scNode, func() float32 {
				if scNode == nil {
					return -1
				}
				return scNode.scrollMax.Y
			}())
		}
		st := h.w.state(scrollID)
		st.setScrollY(36)
		h.w.interact.dnd = &dndState{
			active:   true,
			scroll:   scrollID,
			velocity: 200,
			lastStep: h.w.now(),
		}
	})

	// Collapse scroller while drag auto-scroll is armed, then advance frame clock.
	update(h, v, func() { boxW = 100 })
	var afterUpdateY float32
	var afterUpdateHidden bool
	h.do(func() {
		afterUpdateY = h.w.states[scrollID].scroll.Y
		afterUpdateHidden = h.w.presented.byID.get(scrollID).isHidden()
	})
	if !afterUpdateHidden || afterUpdateY != 36 {
		t.Fatalf("collapse frame state unexpected: hidden=%v y=%.1f", afterUpdateHidden, afterUpdateY)
	}
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)

	var scrollY float32
	var activeTarget string
	h.do(func() {
		scrollY = h.w.states[scrollID].scroll.Y
		activeTarget = h.w.interact.dnd.scroll
		h.w.interact.dnd = nil
	})
	if activeTarget != "" {
		t.Fatalf("expected collapsed autoScroll target cleared, got %q", activeTarget)
	}
	if scrollY != 36 {
		t.Fatalf("autoScroll cleared preserved scroll offset of collapsed item: got %.1f, want 36", scrollY)
	}

	// Widening restores scroller with its preserved offset intact.
	update(h, v, func() { boxW = 240 })
	noErrors(t, h)
	h.do(func() { scrollY = h.w.states[scrollID].scroll.Y })
	if scrollY != 36 {
		t.Fatalf("restored scrollY = %.1f, want 36", scrollY)
	}
}

func TestToolbarOverflowCrossIndependentLayerLatePopoverFallbackAndPin(t *testing.T) {
	var boxW float32 = 300
	var hostOpen = true
	var lateOpen = true
	var explicitPin = false
	var popRef Ref

	var hostBtnRef Ref
	v := newView(func(*Cx) Element {
		targetItem := ToolbarItem(Button("target", "TrigBtn").Width(90).Ref(&popRef)).
			Priority(ToolbarPriorityLow)
		if explicitPin && lateOpen {
			targetItem.Pin()
		}
		root := Div().ID("root").Column().Gap(8).Child(
			Div().ID("host").Width(boxW).Child(
				Toolbar("tb").Child(
					ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
					targetItem,
					ToolbarItem(Button("extra", "Extra").Width(60)).Priority(ToolbarPriorityHigh),
				),
			),
			Div().Row().Child(
				Div().Width(240),
				Button("anchor_btn", "HostAnchor").Ref(&hostBtnRef),
			),
		)
		if hostOpen {
			// Independent layer whose Content callback declares Popover("late_pop").Trigger(&popRef)
			// AFTER main-tree Toolbar("tb") already finished layout (D2550 Scheme B).
			root.Child(
				Popover("host_pop").Label("Host").Trigger(&hostBtnRef).
					OnDismiss(func(*Cx) { hostOpen = false }).
					Content(
						Div().Column().Gap(4).Child(
							Text("Independent overlay"),
							func() Element {
								if !lateOpen {
									return nil
								}
								return Popover("late_pop").Label("Late Pop").Trigger(&popRef).
									OnDismiss(func(*Cx) { lateOpen = false }).
									Content(Text("Late content"))
							}(),
						),
					),
			)
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1. Wide bar: target visible, late_pop anchors to target cleanly.
	targWide := h.Find("root/host/tb/target")
	lateWide := h.Find("root/host_pop/late_pop")
	if targWide == nil || lateWide == nil {
		t.Fatalf("expected target and late_pop when wide: target=%v late=%v", targWide, lateWide)
	}
	if absDiff(lateWide.Bounds[0], targWide.Bounds[0]) > 2 {
		t.Fatalf("expected late_pop anchored to target when wide: late=%v target=%v", lateWide.Bounds, targWide.Bounds)
	}

	// 2. Narrow bar without explicit Pin: Scheme B does NOT re-layout main tree backward;
	// target collapses cleanly and late_pop falls back to host_pop without error.
	update(h, v, func() { boxW = 180 })
	noErrors(t, h)
	if h.Find("root/host/tb/target") != nil || h.Find("root/host/tb/extra") == nil {
		t.Fatalf("Scheme B must let target overflow without backward main-tree relayout: target=%v extra=%v",
			h.Find("root/host/tb/target"), h.Find("root/host/tb/extra"))
	}
	hostPop := h.Find("root/host_pop")
	lateCollapsed := h.Find("root/host_pop/late_pop")
	if hostPop == nil || lateCollapsed == nil {
		t.Fatalf("expected late_pop fallback anchored to host_pop: host=%v late=%v", hostPop, lateCollapsed)
	}
	var declBounds Rect
	h.do(func() {
		declParent := h.w.presented.byID.get("root/host_pop").children[0]
		declBounds = h.w.presented.windowBounds(declParent)
	})
	if absDiff(lateCollapsed.Bounds[0], declBounds.X) > 2 ||
		absDiff(lateCollapsed.Bounds[1], declBounds.Y+declBounds.Height+4) > 2 ||
		absDiff(lateCollapsed.Bounds[0], targWide.Bounds[0]) < 100 {
		t.Fatalf("expected late_pop fallen back to declared parent %+v instead of target %v: late=%v host=%v",
			declBounds, targWide.Bounds, lateCollapsed.Bounds, hostPop.Bounds)
	}

	// 3. Shared owner conditionally sets ToolbarItem.Pin(): target stays pinned when narrow,
	// extra overflows, and late_pop anchors back onto target.
	update(h, v, func() { explicitPin = true })
	noErrors(t, h)
	targPinned := h.Find("root/host/tb/target")
	latePinned := h.Find("root/host_pop/late_pop")
	if targPinned == nil || h.Find("root/host/tb/extra") != nil || latePinned == nil {
		t.Fatalf("expected explicit Pin() keeping target for late_pop: target=%v extra=%v late=%v",
			targPinned, h.Find("root/host/tb/extra"), latePinned)
	}
	if absDiff(latePinned.Bounds[0], targPinned.Bounds[0]) > 2 {
		t.Fatalf("expected late_pop anchored back onto pinned target: late=%v target=%v", latePinned.Bounds, targPinned.Bounds)
	}

	// 4. At the same narrow width, closing late_pop or having the shared owner drop Pin()
	// causes target to overflow back into More and extra to return to the main bar.
	update(h, v, func() { lateOpen = false })
	noErrors(t, h)
	if h.Find("root/host/tb/target") != nil || h.Find("root/host/tb/extra") == nil || h.Find("root/host_pop/late_pop") != nil {
		t.Fatalf("closing late_pop at narrow width must let target overflow again: target=%v extra=%v late=%v",
			h.Find("root/host/tb/target"), h.Find("root/host/tb/extra"), h.Find("root/host_pop/late_pop"))
	}

	update(h, v, func() { lateOpen = true })
	noErrors(t, h)
	if h.Find("root/host/tb/target") == nil || h.Find("root/host/tb/extra") != nil || h.Find("root/host_pop/late_pop") == nil {
		t.Fatalf("expected target re-pinned when late_pop reopens with explicitPin=true: target=%v extra=%v late=%v",
			h.Find("root/host/tb/target"), h.Find("root/host/tb/extra"), h.Find("root/host_pop/late_pop"))
	}

	update(h, v, func() { explicitPin = false })
	noErrors(t, h)
	lateAfterUnpin := h.Find("root/host_pop/late_pop")
	if h.Find("root/host/tb/target") != nil || h.Find("root/host/tb/extra") == nil || lateAfterUnpin == nil {
		t.Fatalf("clearing Pin() at narrow width must overflow target and return extra: target=%v extra=%v late=%v",
			h.Find("root/host/tb/target"), h.Find("root/host/tb/extra"), lateAfterUnpin)
	}
	if absDiff(lateAfterUnpin.Bounds[0], declBounds.X) > 2 {
		t.Fatalf("expected late_pop back at declared parent %+v after unpin: late=%v", declBounds, lateAfterUnpin.Bounds)
	}
}

func TestToolbarItemNestedNilWithThemeScope(t *testing.T) {
	clicks := 0
	siblingScopeOK := true
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Toolbar("tb").Width(240).Child(
				ToolbarItem(
					WithTheme(nil, func(cx *Cx) Element {
						return WithTheme(nil, func(cx *Cx) Element {
							return Button("save", "Save").OnClick(func(*Cx) { clicks++ })
						})
					}),
				).Priority(ToolbarPriorityHigh),
			),
			Div().ID("after").Child(Text("after").ID("after-text")),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		if h.w.presented.byID.get("root/tb/save") == nil {
			siblingScopeOK = false
		}
		if h.w.presented.byID.get("root/after/after-text") == nil {
			siblingScopeOK = false
		}
	})
	if !siblingScopeOK {
		t.Fatal("nested nil WithTheme ToolbarItem broke item or sibling node ids")
	}
	if err := h.Click("root/tb/save"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}
}
