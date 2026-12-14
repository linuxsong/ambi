package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestSelectableTextSelectByUnit(t *testing.T) {
	const first, second = "hello world", "second paragraph"
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text(first+"\n"+second).ID("multi").Selectable().Width(260),
			Text(first).ID("single").Selectable().Width(260),
		)
	}))
	start := selectableTextPoint(h, "multi", 0, 1)
	next := selectableTextPoint(h, "multi", 0, 8)
	last := selectableTextPoint(h, "multi", 1, len(first)+3)
	single := selectableTextPoint(h, "single", 0, 1)
	pointer := func(phase platform.PointerPhase, p Point, clicks int) {
		var btn platform.PointerButton
		if phase == platform.PointerDown || phase == platform.PointerUp {
			btn = platform.PointerButtonPrimary
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Clicks: clicks})
		})
	}
	check := func(want string) {
		t.Helper()
		h.App().writeClipboardText("")
		must(t, h.Press("mod-c"))
		if got := h.Clipboard(); got != want {
			t.Fatalf("copied %q, want %q", got, want)
		}
	}

	h.ClickAt(start.X, start.Y)
	pointer(platform.PointerDown, start, 2)
	check("hello")
	pointer(platform.PointerMove, next, 2)
	check(first)
	pointer(platform.PointerMove, start, 2)
	check("hello")
	pointer(platform.PointerUp, start, 2)

	pointer(platform.PointerDown, start, 3)
	check(first + "\n")
	pointer(platform.PointerMove, last, 3)
	check(first + "\n" + second)
	pointer(platform.PointerMove, start, 3)
	check(first + "\n")
	pointer(platform.PointerUp, start, 3)
	pointer(platform.PointerDown, single, 3)
	pointer(platform.PointerUp, single, 3)
	check(first)
}

// selectableTextPoint maps a byte offset on a shaped line to a pointer position.
func selectableTextPoint(h *Headless, id string, line, offset int) (p Point) {
	h.do(func() {
		n := h.w.presented.byID.get(id)
		l := &n.para.Lines[line]
		box, pixel := n.contentBox(), n.zoom/h.w.scale
		p = Point{
			box.X + (lineOffset(n, box.Width/pixel, l.Width, l.RightToLeft)+l.CaretX(offset))*pixel,
			box.Y + (l.Top()+l.Height/2)*pixel,
		}
	})
	return p
}

func TestRichLinkActivationIgnoresDragAndRepeat(t *testing.T) {
	clicks := 0
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Rich(Span("a long documentation link").Link(func(*Cx) { clicks++ })).ID("rich"),
		)
	}))
	const id = "rich/link0"
	p, err := h.center(id)
	must(t, err)
	h.Drag(p.X, p.Y, p.X+10, p.Y)
	if clicks != 0 {
		t.Fatalf("drag activated the link %d times", clicks)
	}
	h.PressAt(p.X, p.Y)
	h.MoveAt(p.X+10, p.Y)
	h.MoveAt(p.X, p.Y)
	h.ReleaseAt(p.X, p.Y)
	if clicks != 0 {
		t.Fatalf("drag returning to the press point activated the link %d times", clicks)
	}
	must(t, h.DoubleClick(id))
	if clicks != 1 {
		t.Fatalf("double click activated the link %d times, want 1", clicks)
	}
}

func TestSelectableRichLinkDoubleClickSelectsWord(t *testing.T) {
	var clicks, opened int
	h := headless(t, linkView(&clicks, &opened))
	must(t, h.DoubleClick("root/p/link0"))
	if clicks != 1 || h.Focused() != "root/p" {
		t.Fatalf("double click: activations %d, focus %q", clicks, h.Focused())
	}
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); got != "guide" {
		t.Fatalf("copied %q, want guide", got)
	}
}

func TestSelectableTextInactiveSelection(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("a selectable value").ID("a").Selectable(),
			Button("other", "Other"),
		)
	}))
	theme := LightTheme()
	theme.Selection = RGB(0x1246ab)
	theme.SelectionInactive = RGB(0xca791c)
	h.do(func() {
		h.app.SetTheme(theme)
		(*platformHandler)(h.w).FocusChanged(true)
	})
	check := func(active, inactive int) {
		t.Helper()
		if a, i := quadsColored(h, theme.Selection), quadsColored(h, theme.SelectionInactive); a != active || i != inactive {
			t.Fatalf("selection quads: active %d inactive %d, want %d/%d", a, i, active, inactive)
		}
	}
	h.Focus("a")
	must(t, h.Press("mod-a"))
	check(1, 0)
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "other" {
		t.Fatalf("Tab focused %q, want other", got)
	}
	check(0, 1)
	must(t, h.Press("shift-tab"))
	check(1, 0)
	h.do(func() { (*platformHandler)(h.w).FocusChanged(false) })
	check(0, 1)
	h.do(func() { (*platformHandler)(h.w).FocusChanged(true) })
	check(1, 0)
	h.Focus("other")
	fallback := *theme
	fallback.SelectionInactive = Color{}
	h.do(func() { h.app.SetTheme(&fallback) })
	check(1, 0)
}

func TestSelectableTextSelectionOwner(t *testing.T) {
	value := "raw value"
	var field string
	var menuOpened bool
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).
			ContextMenu(func(*Cx) []MenuItem {
				menuOpened = true
				return []MenuItem{{Title: "Copy value", OnSelect: func(*Cx) {}}}
			}).
			Child(Text(value).ID("a").Selectable(), Text("other value").ID("b").Selectable(),
				TextField("input", field).OnChange(func(_ *Cx, s string) { field = s }), Button("button", "Button"))
	})
	h := headless(t, root)
	var inactive Color
	h.do(func() {
		(*platformHandler)(h.w).FocusChanged(true)
		inactive = h.app.theme.SelectionInactive
	})
	selectAll := func(id string) {
		t.Helper()
		h.Focus(id)
		must(t, h.Press("mod-a"))
	}
	checkInactive := func(want int) {
		t.Helper()
		if got := quadsColored(h, inactive); got != want {
			t.Fatalf("inactive selection quads = %d, want %d", got, want)
		}
	}
	selectAll("root/a")
	must(t, h.RightClick("root/a"))
	if !menuOpened || h.Focused() == "root/a" {
		t.Fatalf("right-click menu opened %v, focus %q", menuOpened, h.Focused())
	}
	checkInactive(1)
	must(t, h.Press("escape"))
	if got := h.Focused(); got != "root/a" {
		t.Fatalf("focus restored to %q, want root/a", got)
	}
	checkInactive(0)
	must(t, h.Click("root/button"))
	checkInactive(1)
	h.ClickAt(500, 400)
	checkInactive(1)
	must(t, h.Click("root/b"))
	checkInactive(0)
	h.Focus("root/a")
	h.App().writeClipboardText("")
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); got != "" {
		t.Fatalf("copied old selection %q", got)
	}
	selectAll("root/a")
	must(t, h.Click("root/input"))
	checkInactive(0)
	selectAll("root/a")
	update(h, root, func() { value = "changed value" })
	update(h, root, func() { value = "raw value" })
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); got != "" {
		t.Fatalf("changing text restored the old selection %q", got)
	}
}

func TestSelectedText(t *testing.T) {
	const original = "Select 世界 from this value"
	value, hidden, removed := original, false, false
	var menuSelection string
	root := newView(func(*Cx) Element {
		d := Div().ID("root").Column().AlignItems(Start).ContextMenu(func(cx *Cx) []MenuItem {
			menuSelection = cx.SelectedText("root/a")
			return []MenuItem{{Title: "Copy selection", OnSelect: func(*Cx) {}}}
		})
		if !removed {
			d.Child(Text(value).ID("a").Selectable().Hidden(hidden))
		}
		return d.Child(Text("Other value").ID("b").Selectable(), Text("plain text").ID("plain"))
	})
	h := headless(t, root)
	read := func(id string) (got string) {
		h.do(func() { got = (&Cx{w: h.w, view: root}).SelectedText(id) })
		return got
	}
	check := func(id, want string) {
		t.Helper()
		if got := read(id); got != want {
			t.Fatalf("SelectedText(%q) = %q, want %q", id, got, want)
		}
	}
	p := selectableTextPoint(h, "root/a", 0, len("Select "))
	end := selectableTextPoint(h, "root/a", 0, len("Select 世界"))
	h.Drag(p.X, p.Y, end.X, end.Y)
	check("root/a", "世界")
	check("a", "")
	check("root/absent", "")
	check("root/plain", "")
	must(t, h.RightClick("root/a"))
	if menuSelection != "世界" {
		t.Fatalf("context menu received %q, want 世界", menuSelection)
	}
	check("root/a", "世界")
	must(t, h.Press("escape"))
	must(t, h.Click("root/b"))
	check("root/a", "")
	check("root/b", "")
	h.Focus("root/a")
	must(t, h.Press("mod-a"))
	update(h, root, func() { value = "replaced" })
	check("root/a", "")
	must(t, h.Press("mod-a"))
	update(h, root, func() { hidden = true })
	check("root/a", "")
	update(h, root, func() { hidden = false })
	h.Focus("root/a")
	must(t, h.Press("mod-a"))
	update(h, root, func() { removed = true })
	check("root/a", "")
	h.do(func() {
		if h.w.selectionOwner != "" {
			t.Fatalf("owner survived removal: %q", h.w.selectionOwner)
		}
	})
}

func TestSelectableTextBuiltinContextMenu(t *testing.T) {
	t.Run("copy_select_all_enable_states_and_strings", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Gap(8).Padding(8).Child(
				Text("hello selectable world").ID("txt").Selectable().Width(240),
				Rich(Span("Read "), Span("link").Link(func(*Cx) {})).ID("rich").Selectable().Width(240),
				Text("").ID("empty").Selectable().Width(100),
				Div().Disabled(true).Child(Text("disabled").ID("dis").Selectable()),
				Button("other", "Other"),
			)
		}))

		if !slices.Contains(h.Find("root/txt").Actions, agent.OpContextMenu) {
			t.Fatalf("selectable text actions %v, want %q", h.Find("root/txt").Actions, agent.OpContextMenu)
		}
		if slices.Contains(h.Find("root/dis").Actions, agent.OpContextMenu) {
			t.Fatalf("disabled selectable text exposed OpContextMenu: %v", h.Find("root/dis").Actions)
		}

		// Right-click without selection: Copy is disabled, Select All is enabled.
		must(t, h.RightClick("root/txt"))
		copyItem := h.Find("root/txt/menu/copy")
		selectAllItem := h.Find("root/txt/menu/selectAll")
		if copyItem == nil || !copyItem.Disabled || selectAllItem == nil || selectAllItem.Disabled {
			t.Fatalf("menu items without selection: copy=%+v selectAll=%+v", copyItem, selectAllItem)
		}

		// Click Select All -> selects entire text and focuses txt.
		must(t, h.Click("root/txt/menu/selectAll"))
		if h.Focused() != "root/txt" {
			t.Fatalf("focus after Select All = %q, want root/txt", h.Focused())
		}

		// Shift+F10 opens built-in menu with Copy now enabled.
		must(t, h.Press("shift-f10"))
		copyItem = h.Find("root/txt/menu/copy")
		if copyItem == nil || copyItem.Disabled {
			t.Fatalf("copy item after Select All = %+v", copyItem)
		}
		h.App().writeClipboardText("")
		must(t, h.Click("root/txt/menu/copy"))
		if got := h.Clipboard(); got != "hello selectable world" {
			t.Fatalf("clipboard after Copy = %q, want %q", got, "hello selectable world")
		}

		// Retained inactive selection still allows Copy via right-click.
		must(t, h.Click("root/other"))
		h.App().writeClipboardText("")
		must(t, h.RightClick("root/txt"))
		if copyItem = h.Find("root/txt/menu/copy"); copyItem == nil || copyItem.Disabled {
			t.Fatalf("copy with retained inactive selection = %+v", copyItem)
		}
		must(t, h.Click("root/txt/menu/copy"))
		if got := h.Clipboard(); got != "hello selectable world" {
			t.Fatalf("clipboard from inactive selection Copy = %q", got)
		}

		// Empty selectable text disables both Copy and Select All.
		must(t, h.RightClick("root/empty"))
		if c, sa := h.Find("root/empty/menu/copy"), h.Find("root/empty/menu/selectAll"); c == nil || !c.Disabled || sa == nil || !sa.Disabled {
			t.Fatalf("empty text menu items: copy=%+v selectAll=%+v", c, sa)
		}
		must(t, h.Press("escape"))

		// Rich selectable text (even right-clicking on a Link span) gets built-in menu.
		must(t, h.RightClick("root/rich/link0"))
		if h.Find("root/rich/menu/selectAll") == nil {
			t.Fatal("right-click on Rich link did not open Rich's built-in selectable menu")
		}
		must(t, h.Click("root/rich/menu/selectAll"))
		h.App().writeClipboardText("")
		must(t, h.Press("mod-c"))
		if got := h.Clipboard(); got != "Read link" {
			t.Fatalf("Rich Select All + mod-c = %q, want %q", got, "Read link")
		}

		// SetStrings live-updates Copy / SelectAll titles.
		h.Run(func(a *App) {
			a.SetStrings(Strings{Copy: "复制", SelectAll: "全选"})
		})
		must(t, h.RightClick("root/txt"))
		if c, sa := h.Find("root/txt/menu/copy"), h.Find("root/txt/menu/selectAll"); c.Label != "复制" || sa.Label != "全选" {
			t.Fatalf("localized titles = %q / %q, want 复制 / 全选", c.Label, sa.Label)
		}
		must(t, h.Press("escape"))

		// Agent OpContextMenu opens built-in menu.
		c := h.Agent()
		_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
		must(t, err)
		must(t, act(t, h, c, "root/txt", agent.OpContextMenu))
		if h.Find("root/txt/menu/copy") == nil {
			t.Fatal("Agent OpContextMenu did not open built-in selectable text menu")
		}
		must(t, h.Press("escape"))
		noErrors(t, h)
	})

	t.Run("custom_menu_and_ancestor_precedence", func(t *testing.T) {
		var customHandlerCalls int
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Gap(8).Child(
				Div().ID("anc").ContextMenu(func(*Cx) []MenuItem {
					return []MenuItem{{ID: "custom", Title: "Custom Ancestor"}}
				}).Child(
					Text("under ancestor context menu").ID("txt").Selectable(),
				),
				Div().ID("onctx").OnContextMenu(func(*Cx, float32, float32) {
					customHandlerCalls++
				}).Child(
					Text("under OnContextMenu").ID("txt").Selectable(),
				),
				Text("with explicit primary menu").ID("explicit").Selectable().Menu(func(*Cx) []MenuItem {
					return []MenuItem{{ID: "primary", Title: "Primary Item"}}
				}),
			)
		}))

		// Ancestor ContextMenu wins on both right-click and Shift+F10, without duplicate menus.
		must(t, h.RightClick("root/anc/txt"))
		if h.Find("root/anc/menu/custom") == nil || h.Find("root/anc/txt/menu") != nil {
			t.Fatalf("ancestor ContextMenu precedence failed: anc=%v txt=%v",
				h.Find("root/anc/menu"), h.Find("root/anc/txt/menu"))
		}
		must(t, h.Press("escape"))

		h.Focus("root/anc/txt")
		must(t, h.Press("shift-f10"))
		if h.Find("root/anc/menu/custom") == nil || h.Find("root/anc/txt/menu") != nil {
			t.Fatal("Shift+F10 did not prioritize ancestor ContextMenu")
		}
		must(t, h.Press("escape"))

		// Ancestor OnContextMenu intercepts without opening built-in menu.
		must(t, h.RightClick("root/onctx/txt"))
		if customHandlerCalls != 1 || h.Find("root/onctx/txt/menu") != nil {
			t.Fatalf("OnContextMenu calls=%d, builtin menu=%v", customHandlerCalls, h.Find("root/onctx/txt/menu"))
		}

		// Selectable text with explicit .Menu(...) does not open built-in Copy/SelectAll on right-click.
		must(t, h.RightClick("root/explicit"))
		if h.Find("root/explicit/menu") != nil {
			t.Fatal("right-click on Text.Menu opened unexpected built-in/primary menu")
		}
		h.Focus("root/explicit")
		must(t, h.Press("shift-f10"))
		if h.Find("root/explicit/menu") != nil {
			t.Fatal("Shift+F10 on Text.Menu opened unexpected built-in/primary menu")
		}
		noErrors(t, h)
	})
}

func TestSelectableTextLazyMenuReuseAndMemo(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var selBuilds, memoBuilds int
		header := "header-init"
		selView := newView(func(cx *Cx) Element {
			selBuilds++
			return Div().ID("selview").Column().Gap(4).Child(
				Text("first view text").ID("t1").Selectable().Width(220),
				Text("second view text").ID("t2").Selectable().Width(220),
			)
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(6).Child(
				Text(header).ID("hdr"),
				Embed(selView),
				Memo("memo-key", func(cx *Cx) Element {
					memoBuilds++
					return Div().ID("memoed").Column().Gap(4).Child(
						Text("memo text one").ID("m1").Selectable().Width(220),
						Text("memo text two").ID("m2").Selectable().Width(220),
					)
				}),
				Div().ID("elemmemo").Column().Gap(4).Child(
					Text("direct memo").ID("d1").Selectable().Width(220),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		selectableIDs := []string{
			"root/selview/t1", "root/selview/t2",
			"root/memoed/m1", "root/memoed/m2",
			"root/elemmemo/d1",
		}
		assertNoLazyMenus := func(stage string) {
			t.Helper()
			var unsafe bool
			var leakedID string
			var leakedMenu *menuState
			h.do(func() {
				unsafe = !h.w.views[selView].build.safe
				for _, id := range selectableIDs {
					if st := h.w.states[id]; st != nil && st.menu != nil {
						leakedID = id
						leakedMenu = st.menu
						break
					}
				}
			})
			if unsafe {
				t.Fatalf("%s: selView marked !safe (noViewReuse triggered)", stage)
			}
			if leakedMenu != nil {
				t.Fatalf("%s: %s unexpectedly kept non-nil menuState %+v", stage, leakedID, leakedMenu)
			}
		}
		assertNoLazyMenus("initial")

		elemMemoBefore := presentedNode(h, "root/elemmemo/d1")
		memoNodeBefore := presentedNode(h, "root/memoed/m1")
		if elemMemoBefore == nil || memoNodeBefore == nil {
			t.Fatal("missing initial presented nodes")
		}
		var reusedViewsBefore, reusedElemsBefore int
		h.do(func() {
			reusedViewsBefore = h.w.reusedViews
			reusedElemsBefore = h.w.reusedElems
		})

		update(h, root, func() { header = "header-updated" })
		noErrors(t, h)

		var reusedViewsAfter, reusedElemsAfter int
		var verifyActive bool
		h.do(func() {
			reusedViewsAfter = h.w.reusedViews
			reusedElemsAfter = h.w.reusedElems
			verifyActive = h.w.verifyIncremental
		})
		if reusedViewsAfter <= reusedViewsBefore {
			t.Fatalf("viewReuse did not hit on view/Memo with selectable text: %d -> %d", reusedViewsBefore, reusedViewsAfter)
		}
		if reusedElemsAfter <= reusedElemsBefore {
			t.Fatalf("element memo did not hit on selectable text subtree: %d -> %d", reusedElemsBefore, reusedElemsAfter)
		}
		if got := presentedNode(h, "root/elemmemo/d1"); got != elemMemoBefore {
			t.Fatalf("element memo did not reuse selectable text node instance (%p vs %p)", got, elemMemoBefore)
		}
		if got := presentedNode(h, "root/memoed/m1"); got != memoNodeBefore {
			t.Fatalf("ui.Memo did not reuse selectable text node instance (%p vs %p)", got, memoNodeBefore)
		}
		if !verifyActive && (selBuilds != 1 || memoBuilds != 1) {
			t.Fatalf("expected 1 build each after update, got selBuilds=%d memoBuilds=%d", selBuilds, memoBuilds)
		}

		// 1) Right-click lazily attaches builtin menu and clears menuState on close.
		must(t, h.RightClick("root/selview/t1"))
		var openedLazy bool
		h.do(func() {
			st := h.w.states["root/selview/t1"]
			openedLazy = st != nil && st.menu != nil && st.menu.open && st.menu.builtinText
		})
		if !openedLazy {
			t.Fatal("right-click did not lazily initialize builtin menu state")
		}
		if h.Find("root/selview/t1/menu/copy") == nil || h.Find("root/selview/t1/menu/selectAll") == nil {
			t.Fatal("right-click failed to render lazy selectable menu items")
		}
		must(t, h.Click("root/selview/t1/menu/selectAll"))
		assertNoLazyMenus("after-selectAll")

		h.App().writeClipboardText("")
		must(t, h.RightClick("root/selview/t1"))
		must(t, h.Click("root/selview/t1/menu/copy"))
		if got := h.Clipboard(); got != "first view text" {
			t.Fatalf("right-click Copy = %q, want %q", got, "first view text")
		}
		assertNoLazyMenus("after-copy")

		// 2) Shift+F10 on Memo selectable text lazily opens & dismisses cleanly.
		h.Focus("root/memoed/m1")
		must(t, h.Press("shift-f10"))
		if h.Find("root/memoed/m1/menu/selectAll") == nil {
			t.Fatal("Shift+F10 did not open lazy menu inside Memo")
		}
		must(t, h.Press("escape"))
		assertNoLazyMenus("after-shift-f10-escape")

		// 3) Menu key lazily opens menu on another selectable text inside View.
		h.Focus("root/selview/t2")
		must(t, h.Press("menu"))
		if h.Find("root/selview/t2/menu/selectAll") == nil {
			t.Fatal("Menu key did not open lazy menu inside View")
		}
		must(t, h.Click("root/selview/t2/menu/selectAll"))
		must(t, h.Press("menu"))
		h.App().writeClipboardText("")
		must(t, h.Click("root/selview/t2/menu/copy"))
		if got := h.Clipboard(); got != "second view text" {
			t.Fatalf("Menu key Copy = %q, want %q", got, "second view text")
		}
		assertNoLazyMenus("after-menu-key")

		// 4) Agent OpContextMenu lazily opens menu inside Memo, selects all, and copies.
		c := hello(t, h, agent.CapMutate)
		must(t, act(t, h, c, "root/memoed/m1", agent.OpContextMenu))
		if h.Find("root/memoed/m1/menu/selectAll") == nil {
			t.Fatal("Agent OpContextMenu did not open lazy menu")
		}
		must(t, act(t, h, c, "root/memoed/m1/menu/selectAll", agent.OpActivate))
		must(t, act(t, h, c, "root/memoed/m1", agent.OpContextMenu))
		h.App().writeClipboardText("")
		must(t, act(t, h, c, "root/memoed/m1/menu/copy", agent.OpActivate))
		if got := h.Clipboard(); got != "memo text one" {
			t.Fatalf("Agent Copy = %q, want %q", got, "memo text one")
		}
		assertNoLazyMenus("after-agent")

		// 5) Subsequent update keeps viewReuse, Memo, and element memo intact.
		selBuildsBeforeFinal, memoBuildsBeforeFinal := selBuilds, memoBuilds
		h.do(func() {
			reusedViewsBefore = h.w.reusedViews
			reusedElemsBefore = h.w.reusedElems
		})
		update(h, root, func() { header = "header-final" })
		noErrors(t, h)
		h.do(func() {
			reusedViewsAfter = h.w.reusedViews
			reusedElemsAfter = h.w.reusedElems
		})
		if reusedViewsAfter <= reusedViewsBefore || reusedElemsAfter <= reusedElemsBefore {
			t.Fatalf("reuse degraded after menu close: views %d->%d, elems %d->%d",
				reusedViewsBefore, reusedViewsAfter, reusedElemsBefore, reusedElemsAfter)
		}
		if !verifyActive && (selBuilds != selBuildsBeforeFinal || memoBuilds != memoBuildsBeforeFinal) {
			t.Fatalf("final update rebuilt reused view/memo after menu close: sel %d->%d memo %d->%d",
				selBuildsBeforeFinal, selBuilds, memoBuildsBeforeFinal, memoBuilds)
		}
	})
}

func TestSelectableTextListRowContextMenuPrecedence(t *testing.T) {
	items := []string{"r0", "r1"}
	var selRow, selSibling, selAnc Selection
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			// Row element itself has ContextMenu and contains selectable text.
			List("rowlist", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element {
				return Div().ID("row").
					ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "rowAct", Title: "Row Action"}} }).
					Child(Text("row text " + s).ID("txt").Selectable())
			}).Selection(&selRow).Focusable().Height(80),
			// Sibling selectable text comes BEFORE custom cell ContextMenu inside the active row.
			List("siblist", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element {
				return Div().ID("row").Row().Gap(8).Child(
					Text("leading selectable "+s).ID("txt").Selectable(),
					Div().ID("cell").ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "cellAct", Title: "Cell Action"}} }).
						Child(Text("cell")),
				)
			}).Selection(&selSibling).Focusable().Height(80),
			// Ancestor around List has ContextMenu; rows contain selectable text with no row-level menu.
			Div().ID("anc_wrap").
				ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "listAct", Title: "List Action"}} }).
				Child(
					List("anclist", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element {
						return Div().ID("row").
							Child(Text("anc text " + s).ID("txt").Selectable())
					}).Selection(&selAnc).Focusable().Height(80),
				),
			// Plain list without any custom row or ancestor ContextMenu.
			List("plainlist", Slice(items, func(s string) string { return s }), func(cx *Cx, s string, i int) Element {
				return Div().ID("row").
					Child(Text("plain text " + s).ID("txt").Selectable())
			}).Focusable().Height(80),
		)
	}))
	c := hello(t, h, agent.CapInteract)

	// Case 1a: Active List row with its own ContextMenu must win over descendant selectable text.
	h.Focus("root/rowlist")
	must(t, h.Press("home"))
	must(t, h.Press("shift-f10"))
	if h.Find("root/rowlist/r0/row/menu/rowAct") == nil || h.Find("root/rowlist/r0/row/txt/menu") != nil {
		t.Fatal("Shift+F10 on active row allowed descendant selectable text to hijack row ContextMenu")
	}
	must(t, h.Press("escape"))

	must(t, act(t, h, c, "root/rowlist/r0/row/txt", agent.OpContextMenu))
	if h.Find("root/rowlist/r0/row/menu/rowAct") == nil || h.Find("root/rowlist/r0/row/txt/menu") != nil {
		t.Fatal("Agent OpContextMenu on row text allowed selectable text to bypass row ContextMenu")
	}
	must(t, h.Press("escape"))

	// Case 1b: Active List row with leading selectable text followed by custom ContextMenu sibling.
	h.Focus("root/siblist")
	must(t, h.Press("home"))
	must(t, h.Press("shift-f10"))
	if h.Find("root/siblist/r0/row/cell/menu/cellAct") == nil || h.Find("root/siblist/r0/row/txt/menu") != nil {
		t.Fatal("Shift+F10 on active row allowed leading selectable text to hijack sibling cell ContextMenu")
	}
	must(t, h.Press("escape"))

	// Case 2: Active List row without its own ContextMenu must bubble to ancestor ContextMenu,
	// not be hijacked by descendant selectable text.
	h.Focus("root/anc_wrap/anclist")
	must(t, h.Press("home"))
	must(t, h.Press("shift-f10"))
	if h.Find("root/anc_wrap/menu/listAct") == nil || h.Find("root/anc_wrap/anclist/r0/row/txt/menu") != nil {
		t.Fatal("Shift+F10 on active row allowed descendant selectable text to hijack ancestor ContextMenu")
	}
	must(t, h.Press("escape"))

	must(t, act(t, h, c, "root/anc_wrap/anclist/r0/row/txt", agent.OpContextMenu))
	if h.Find("root/anc_wrap/menu/listAct") == nil || h.Find("root/anc_wrap/anclist/r0/row/txt/menu") != nil {
		t.Fatal("Agent OpContextMenu on row text allowed selectable text to hijack ancestor ContextMenu")
	}
	must(t, h.Press("escape"))

	// Case 3: Plain row without custom row/ancestor menu still lets selectable text itself open built-in menu.
	must(t, h.RightClick("root/plainlist/r0/row/txt"))
	if h.Find("root/plainlist/r0/row/txt/menu/copy") == nil {
		t.Fatal("RightClick directly on selectable text in plain row did not open builtin menu")
	}
	must(t, h.Press("escape"))

	must(t, act(t, h, c, "root/plainlist/r0/row/txt", agent.OpContextMenu))
	if h.Find("root/plainlist/r0/row/txt/menu/selectAll") == nil {
		t.Fatal("Agent OpContextMenu directly on selectable text in plain row did not open builtin menu")
	}
	must(t, h.Press("escape"))
	noErrors(t, h)
}

func TestSelectableTextClearedAnchorDoesNotLeakToContextMenu(t *testing.T) {
	hasExplicitMenu := true
	root := newView(func(*Cx) Element {
		t := Text("selectable line").ID("target").Width(500).Height(300).Selectable()
		if hasExplicitMenu {
			t = t.Menu(func(*Cx) []MenuItem {
				return []MenuItem{{ID: "primary", Title: "Primary Item"}}
			})
		}
		return Div().ID("root").Column().Child(t)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 600, Height: 400})
	defer h.Close()

	// Focus and activate explicit .Menu(...) so ms.anchor is populated with the first-line anchor rect.
	h.Focus("root/target")
	must(t, h.Press("enter"))
	if h.Find("root/target/menu/primary") == nil {
		t.Fatal("explicit Menu did not open via Enter")
	}
	// Closing must clear both ms.anchor and ms.at.
	must(t, h.Press("escape"))
	var leakedAfterClose bool
	h.do(func() {
		if st := h.w.states["root/target"]; st != nil && st.menu != nil && (st.menu.anchor != nil || st.menu.at != nil) {
			leakedAfterClose = true
		}
	})
	if leakedAfterClose {
		t.Fatal("closeMenu leaked positioning fields (anchor/at non-nil)")
	}

	// Drop .Menu(...) and right-click far from the first-line anchor (400, 140);
	// built-in menu must open near clickPt rather than at stale line anchor.
	update(h, root, func() { hasExplicitMenu = false })
	clickPt := Point{X: 400, Y: 140}
	rightClickAt(h, clickPt)
	if h.Find("root/target/menu/selectAll") == nil {
		t.Fatal("built-in context menu did not open after removing .Menu(...)")
	}
	var badAtState bool
	h.do(func() {
		ms := h.w.states["root/target"].menu
		badAtState = ms == nil || ms.anchor != nil || ms.at == nil || *ms.at != clickPt
	})
	if badAtState {
		t.Fatal("unexpected menuState after at-mode open (anchor not nil or at mismatch)")
	}
	diff := func(a, b float32) float32 {
		if a > b {
			return a - b
		}
		return b - a
	}
	mb := mustBounds(t, h, "root/target/menu")
	if diff(mb.X, clickPt.X) > 30 || diff(mb.Y, clickPt.Y) > 30 {
		t.Fatalf("menu opened at %+v instead of near click %+v (stale anchor leak)", mb, clickPt)
	}

	// Also verify switching directly while .Menu(...) was open cleans anchor and lets right-click position at clickPt2.
	must(t, h.Press("escape"))
	update(h, root, func() { hasExplicitMenu = true })
	h.Focus("root/target")
	must(t, h.Press("enter"))
	var hasAnchor bool
	h.do(func() {
		st := h.w.states["root/target"]
		hasAnchor = st != nil && st.menu != nil && st.menu.anchor != nil
	})
	if !hasAnchor {
		t.Fatal("expected ms.anchor while explicit .Menu is open")
	}
	update(h, root, func() { hasExplicitMenu = false })
	clickPt2 := Point{X: 380, Y: 160}
	rightClickAt(h, clickPt2)
	if h.Find("root/target/menu") == nil {
		t.Fatal("built-in context menu did not open at clickPt2")
	}
	var anchorLeft bool
	h.do(func() {
		ms := h.w.states["root/target"].menu
		anchorLeft = ms == nil || ms.anchor != nil
	})
	if anchorLeft {
		t.Fatal("ms.anchor not cleared on at-mode open")
	}
	mb2 := mustBounds(t, h, "root/target/menu")
	if diff(mb2.X, clickPt2.X) > 30 || diff(mb2.Y, clickPt2.Y) > 30 {
		t.Fatalf("second right-click opened at %+v instead of near %+v", mb2, clickPt2)
	}
	noErrors(t, h)
}

func TestSelectableTextPrivateAgentClipboardBoundary(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Text("secret-direct").ID("p_direct").Selectable().Private().Width(220),
			Div().ID("p_wrap").Private().Child(
				Text("secret-child").ID("p_child").Selectable().Width(220),
			),
			Text("public-info").ID("pub").Selectable().Width(220),
		)
	}))
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })

	cMutate := hello(t, h, agent.CapMutate)
	cSensitive := hello(t, h, agent.CapSensitive)

	// Mutate-only Agent cannot bypass Private() via OpContextMenu + selectAll/copy,
	// even if the user already has text selected in the Private element.
	for _, tc := range []struct {
		id     string
		secret string
	}{
		{"root/p_direct", "secret-direct"},
		{"root/p_wrap/p_child", "secret-child"},
	} {
		// 1) Mutate-only Agent tries Select All -> ErrDenied.
		h.App().writeClipboardText("")
		if err := act(t, h, cMutate, tc.id, agent.OpContextMenu); err != nil {
			if agent.ErrorCode(err) != agent.ErrDenied {
				t.Fatalf("%s Mutate OpContextMenu unexpected err: %v", tc.id, err)
			}
		} else {
			err = act(t, h, cMutate, tc.id+"/menu/selectAll", agent.OpActivate)
			if agent.ErrorCode(err) != agent.ErrDenied {
				t.Fatalf("%s Mutate selectAll = %v, want ErrDenied", tc.id, err)
			}
			must(t, h.Press("escape"))
		}

		// 2) Real user selects the Private text first so Copy item is enabled, then Mutate-only Agent tries Copy -> ErrDenied.
		h.Focus(tc.id)
		must(t, h.Press("mod-a"))
		h.App().writeClipboardText("sentinel")
		if err := act(t, h, cMutate, tc.id, agent.OpContextMenu); err != nil {
			if agent.ErrorCode(err) != agent.ErrDenied {
				t.Fatalf("%s Mutate OpContextMenu (selected) err: %v", tc.id, err)
			}
		} else {
			err = act(t, h, cMutate, tc.id+"/menu/copy", agent.OpActivate)
			if agent.ErrorCode(err) != agent.ErrDenied {
				t.Fatalf("%s Mutate copy (selected) = %v, want ErrDenied", tc.id, err)
			}
			must(t, h.Press("escape"))
		}
		if got := h.Clipboard(); got != "sentinel" {
			t.Fatalf("%s Mutate Agent leaked secret into clipboard: %q", tc.id, got)
		}

		// 3) Agent with Sensitive capability CAN use OpContextMenu + selectAll/copy on Private selectable text.
		h.App().writeClipboardText("")
		must(t, act(t, h, cSensitive, tc.id, agent.OpContextMenu))
		must(t, act(t, h, cSensitive, tc.id+"/menu/selectAll", agent.OpActivate))
		must(t, act(t, h, cSensitive, tc.id, agent.OpContextMenu))
		must(t, act(t, h, cSensitive, tc.id+"/menu/copy", agent.OpActivate))
		if got := h.Clipboard(); got != tc.secret {
			t.Fatalf("%s Sensitive Agent copy = %q, want %q", tc.id, got, tc.secret)
		}

		// 4) Interactive real user mouse & keyboard operations work normally on Private selectable text.
		h.App().writeClipboardText("")
		must(t, h.RightClick(tc.id))
		must(t, h.Click(tc.id+"/menu/selectAll"))
		must(t, h.RightClick(tc.id))
		must(t, h.Click(tc.id+"/menu/copy"))
		if got := h.Clipboard(); got != tc.secret {
			t.Fatalf("%s interactive mouse copy = %q, want %q", tc.id, got, tc.secret)
		}

		h.App().writeClipboardText("")
		h.Focus(tc.id)
		must(t, h.Press("mod-a"))
		must(t, h.Press("mod-c"))
		if got := h.Clipboard(); got != tc.secret {
			t.Fatalf("%s interactive keyboard copy = %q, want %q", tc.id, got, tc.secret)
		}
	}

	// Non-private selectable text remains usable by Mutate-only Agent.
	h.App().writeClipboardText("")
	must(t, act(t, h, cMutate, "root/pub", agent.OpContextMenu))
	must(t, act(t, h, cMutate, "root/pub/menu/selectAll", agent.OpActivate))
	must(t, act(t, h, cMutate, "root/pub", agent.OpContextMenu))
	must(t, act(t, h, cMutate, "root/pub/menu/copy", agent.OpActivate))
	if got := h.Clipboard(); got != "public-info" {
		t.Fatalf("public Mutate Agent copy = %q, want %q", got, "public-info")
	}
	noErrors(t, h)
}

func TestSelectableTextOverlayBuiltinMenu(t *testing.T) {
	t.Run("dialog_and_popover_open_select_all_copy", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			showDialog := true
			showPopover := false
			showAnchored := false
			popTrig := &Ref{}
			root := newView(func(cx *Cx) Element {
				d := Div().ID("root").Column().Gap(8).Padding(12).Child(
					Button("pop_btn", "Open Popover").Ref(popTrig).OnClick(func(*Cx) { showPopover = !showPopover }),
				)
				if showDialog {
					d.Child(Dialog("dlg").Title("Inspect").
						Content(Text("dialog selectable text").ID("dtxt").Selectable().Width(240)).
						Confirm("OK", func(*Cx) { showDialog = false }).
						OnDismiss(func(*Cx) { showDialog = false }))
				}
				if showPopover {
					d.Child(Popover("pop").Trigger(popTrig).Label("Details").
						OnDismiss(func(*Cx) { showPopover = false }).
						Content(Div().Column().Gap(4).Child(
							Text("popover selectable text").ID("ptxt").Selectable().Width(240),
						)))
				}
				if showAnchored {
					d.Child(Anchored(Div().ID("anc_box").Background(White).Padding(8).Child(
						Text("anchored selectable text").ID("atxt").Selectable().Width(240),
					)).Position(40, 80).OnDismiss(func(*Cx) { showAnchored = false }))
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{Width: 560, Height: 420, verifyIncremental: verify})
			defer h.Close()
			c := hello(t, h, agent.CapMutate)

			assertCleanMenus := func(stage string, id string) {
				t.Helper()
				var leaked bool
				var tracked int
				h.do(func() {
					if st := h.w.states[id]; st != nil && st.menu != nil {
						leaked = true
					}
					tracked = len(h.w.builtinTextMenus)
				})
				if leaked || tracked != 0 {
					t.Fatalf("%s: leaked=%v tracked=%d", stage, leaked, tracked)
				}
			}

			verifyOverlayText := func(label, overlayID, textID, want string) {
				t.Helper()
				// 1) Right-click opens built-in menu, Select All selects text without closing overlay.
				must(t, h.RightClick(textID))
				copyItem := h.Find(textID + "/menu/copy")
				selectAllItem := h.Find(textID + "/menu/selectAll")
				if copyItem == nil || !copyItem.Disabled || selectAllItem == nil || selectAllItem.Disabled {
					t.Fatalf("%s right-click menu items: copy=%+v selectAll=%+v", label, copyItem, selectAllItem)
				}
				must(t, h.Click(textID+"/menu/selectAll"))
				if h.Find(overlayID) == nil {
					t.Fatalf("%s closed unexpectedly after Select All", label)
				}
				assertCleanMenus(label+"-after-selectAll", textID)

				// 2) Shift+F10 opens built-in menu with Copy enabled, copies full text.
				h.Focus(textID)
				must(t, h.Press("shift-f10"))
				if copyItem = h.Find(textID + "/menu/copy"); copyItem == nil || copyItem.Disabled {
					t.Fatalf("%s Shift+F10 copy item = %+v", label, copyItem)
				}
				h.App().writeClipboardText("")
				must(t, h.Click(textID+"/menu/copy"))
				if got := h.Clipboard(); got != want {
					t.Fatalf("%s Shift+F10 Copy = %q, want %q", label, got, want)
				}
				if h.Find(overlayID) == nil {
					t.Fatalf("%s closed unexpectedly after Copy", label)
				}
				assertCleanMenus(label+"-after-copy", textID)

				// 3) Agent OpContextMenu opens built-in menu, selects all, and copies.
				h.App().writeClipboardText("")
				must(t, act(t, h, c, textID, agent.OpContextMenu))
				if h.Find(textID+"/menu/selectAll") == nil {
					t.Fatalf("%s Agent OpContextMenu failed to open menu", label)
				}
				must(t, act(t, h, c, textID+"/menu/selectAll", agent.OpActivate))
				must(t, act(t, h, c, textID, agent.OpContextMenu))
				must(t, act(t, h, c, textID+"/menu/copy", agent.OpActivate))
				if got := h.Clipboard(); got != want {
					t.Fatalf("%s Agent Copy = %q, want %q", label, got, want)
				}
				assertCleanMenus(label+"-after-agent", textID)

				// 4) Escape dismisses menu first without closing the hosting overlay.
				must(t, h.RightClick(textID))
				if h.Find(textID+"/menu") == nil {
					t.Fatalf("%s menu did not reopen before Escape", label)
				}
				must(t, h.Press("escape"))
				if h.Find(textID+"/menu") != nil {
					t.Fatalf("%s menu remained open after Escape", label)
				}
				if h.Find(overlayID) == nil {
					t.Fatalf("%s closed on first Escape instead of closing menu only", label)
				}
				assertCleanMenus(label+"-after-escape", textID)
			}

			verifyOverlayText("dialog", "root/dlg", "root/dlg/body/dtxt", "dialog selectable text")

			update(h, root, func() { showDialog = false; showPopover = true })
			verifyOverlayText("popover", "root/pop", "root/pop/ptxt", "popover selectable text")

			update(h, root, func() { showPopover = false; showAnchored = true })
			verifyOverlayText("anchored", "root/anc_box", "root/anc_box/atxt", "anchored selectable text")

			noErrors(t, h)
		})
	})

	t.Run("close_overlay_closes_menu_without_zombie", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			header := "h0"
			showDialog := true
			showPopover := false
			keptView := newView(func(*Cx) Element {
				return Div().ID("kept").Column().Child(Text("static kept sibling").ID("ktxt"))
			})
			overlayHost := newView(func(*Cx) Element {
				d := Div().ID("host").Column().Child(Text("host"))
				if showDialog {
					d.Child(Dialog("dlg").Title("Modal").
						Content(Text("dialog zombie guard").ID("dtxt").Selectable().Width(220)).
						OnDismiss(func(*Cx) { showDialog = false }))
				}
				if showPopover {
					d.Child(Popover("pop").Label("Pop").
						OnDismiss(func(*Cx) { showPopover = false }).
						Content(Text("popover zombie guard").ID("ptxt").Selectable().Width(220)))
				}
				return d
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(8).Child(
					Text(header).ID("hdr"),
					Embed(keptView),
					Embed(overlayHost),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 520, Height: 380, verifyIncremental: verify})
			defer h.Close()

			// Warm up so keptView enters b.kept on subsequent passes.
			update(h, root, func() { header = "h1" })
			noErrors(t, h)

			// 1) Open menu inside Dialog, then close Dialog while menu is open.
			const dlgTextID = "root/host/dlg/body/dtxt"
			must(t, h.RightClick(dlgTextID))
			if h.Find(dlgTextID+"/menu/selectAll") == nil {
				t.Fatal("Dialog builtin menu did not open")
			}
			update(h, overlayHost, func() { showDialog = false })
			if h.Find("root/host/dlg") != nil || h.Find(dlgTextID+"/menu") != nil {
				t.Fatalf("closing Dialog left zombie overlay/menu: dlg=%v menu=%v",
					h.Find("root/host/dlg"), h.Find(dlgTextID+"/menu"))
			}
			h.do(func() {
				if st := h.w.states[dlgTextID]; st != nil && st.menu != nil {
					t.Errorf("closing Dialog leaked menuState: %+v", st.menu)
				}
				if len(h.w.builtinTextMenus) != 0 {
					t.Errorf("closing Dialog left tracked builtinTextMenus: %v", h.w.builtinTextMenus)
				}
			})
			noErrors(t, h)

			// 2) Open menu inside Popover, then close Popover while menu is open.
			update(h, overlayHost, func() { showPopover = true })
			const popTextID = "root/host/pop/ptxt"
			must(t, h.RightClick(popTextID))
			if h.Find(popTextID+"/menu/selectAll") == nil {
				t.Fatal("Popover builtin menu did not open")
			}
			update(h, overlayHost, func() { showPopover = false })
			if h.Find("root/host/pop") != nil || h.Find(popTextID+"/menu") != nil {
				t.Fatalf("closing Popover left zombie overlay/menu: pop=%v menu=%v",
					h.Find("root/host/pop"), h.Find(popTextID+"/menu"))
			}
			h.do(func() {
				if st := h.w.states[popTextID]; st != nil && st.menu != nil {
					t.Errorf("closing Popover leaked menuState: %+v", st.menu)
				}
				if len(h.w.builtinTextMenus) != 0 {
					t.Errorf("closing Popover left tracked builtinTextMenus: %v", h.w.builtinTextMenus)
				}
			})
			noErrors(t, h)
		})
	})

	t.Run("focus_moved_on_open_no_leak_and_view_reuse", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			header := "init"
			inputVal := ""
			peerText := "peer-0"
			showPeerSelectable := true
			var selBuilds int
			selView := newView(func(*Cx) Element {
				selBuilds++
				return Div().ID("selview").Column().Gap(4).Child(
					Text("reusable one").ID("t1").Selectable().Width(220),
					Text("reusable two").ID("t2").Selectable().Width(220),
				)
			})
			peerView := newView(func(*Cx) Element {
				d := Div().ID("peer").Column().Child(Text(peerText).ID("pt"))
				if showPeerSelectable {
					d.Child(Text("peer selectable").ID("psel").Selectable().Width(200))
				}
				return d
			})
			pathWrap := newView(func(*Cx) Element {
				return Div().ID("wrap").Column().Gap(4).Child(
					Embed(selView),
					Embed(peerView),
				)
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Row().Gap(16).Padding(8).Child(
					Div().Column().Gap(8).Child(
						Text(header).ID("hdr"),
						Embed(pathWrap),
						TextField("inp", inputVal).OnChange(func(_ *Cx, s string) { inputVal = s }).Width(180),
						Button("other", "Other"),
					),
					Div().ID("hover_box").Width(80).Height(32).Background(White).
						HoverStyle(func(s *Style) { s.Background(RGB(0xdddddd)) }),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 560, Height: 420, ManualClock: true, verifyIncremental: verify})
			defer h.Close()
			setTestMotionMode(h, platform.MotionFull)
			noErrors(t, h)

			const (
				t1ID   = "root/wrap/selview/t1"
				t2ID   = "root/wrap/selview/t2"
				pselID = "root/wrap/peer/psel"
			)

			checkReuse := func(stage, nextHeader string) {
				t.Helper()
				var reusedBefore int
				var verifyActive bool
				buildsBefore := selBuilds
				h.do(func() {
					reusedBefore = h.w.reusedViews
					verifyActive = h.w.verifyIncremental
					if !h.w.views[selView].build.safe {
						t.Errorf("%s: selView became !safe (noViewReuse)", stage)
					}
					for _, id := range []string{t1ID, t2ID, pselID} {
						if st := h.w.states[id]; st != nil && st.menu != nil {
							t.Errorf("%s: %s leaked st.menu = %+v", stage, id, st.menu)
						}
					}
					if len(h.w.builtinTextMenus) != 0 {
						t.Errorf("%s: builtinTextMenus not empty: %v", stage, h.w.builtinTextMenus)
					}
				})
				update(h, root, func() { header = nextHeader })
				noErrors(t, h)
				var reusedAfter int
				h.do(func() { reusedAfter = h.w.reusedViews })
				if reusedAfter <= reusedBefore {
					t.Fatalf("%s: viewReuse did not hit (%d -> %d)", stage, reusedBefore, reusedAfter)
				}
				if !verifyActive && selBuilds != buildsBefore {
					t.Fatalf("%s: selView rebuilt (%d -> %d)", stage, buildsBefore, selBuilds)
				}
			}

			// 1) Move focus away right after openSelectableTextMenu before next frame build.
			h.do(func() {
				n := h.w.presented.byID.get(t1ID)
				h.w.openSelectableTextMenu(n, n.bounds.Center(), false)
				h.w.setFocus("root/other", false)
			})
			if h.Find(t1ID+"/menu/selectAll") == nil {
				t.Fatal("builtin menu dropped when focus moved before next frame build")
			}
			// Advance the menu's enter animation via repaintFrame to exercise
			// repaintVerification's verificationClone fallback path.
			h.Advance(25 * time.Millisecond)
			assertStateRepaint(t, h, true)
			h.Advance(time.Second)
			noErrors(t, h)
			// Update peerView while t1's menu stays open so pathWrap uses rebuildPath
			// (exercising resolveNodeForLayer's pathCopies + !pathOut branch).
			update(h, peerView, func() { peerText = "peer-1" })
			if h.Find(t1ID+"/menu/selectAll") == nil {
				t.Fatal("builtin menu disappeared across sibling rebuildPath")
			}
			noErrors(t, h)
			must(t, h.Press("escape"))
			if h.Find(t1ID+"/menu") != nil {
				t.Fatal("menu did not close on Escape after focus moved")
			}
			checkReuse("after-focus-move", "h1")

			// Open menu on peerView's selectable text, then remove it during peerView's
			// rebuildPath (exercising resolveNodeForLayer's pathOut return-nil branch).
			must(t, h.RightClick(pselID))
			if h.Find(pselID+"/menu/selectAll") == nil {
				t.Fatal("peerView builtin menu did not open")
			}
			update(h, peerView, func() { showPeerSelectable = false })
			if h.Find(pselID+"/menu") != nil {
				t.Fatal("removed peerView selectable text left zombie menu")
			}
			noErrors(t, h)
			checkReuse("after-pathout-removal", "h1b")

			// 2) Open menu while composing on TextField, then end composition before next frame build.
			h.Focus("root/inp")
			h.do(func() {
				h.w.preeditInput("ni", 2)
				n := h.w.presented.byID.get(t2ID)
				h.w.openSelectableTextMenu(n, n.bounds.Center(), false)
				h.w.preeditInput("", 0)
			})
			if h.Find(t2ID+"/menu/selectAll") == nil {
				t.Fatal("builtin menu dropped when composition ended before next frame build")
			}
			must(t, h.Press("escape"))
			if h.Find(t2ID+"/menu") != nil {
				t.Fatal("menu did not close on Escape after composition ended")
			}
			checkReuse("after-composing-end", "h2")

			// 3) Multiple tracked menus sorting, stale pruning, closeMenu edge paths, and round-cap cleanup.
			h.do(func() {
				n2 := h.w.presented.byID.get(t2ID)
				n1 := h.w.presented.byID.get(t1ID)
				h.w.openSelectableTextMenu(n2, n2.bounds.Center(), false)
				h.w.openSelectableTextMenu(n1, n1.bounds.Center(), false)
				h.w.trackBuiltinTextMenu("root/nonexistent")
				h.w.trackBuiltinTextMenu(t1ID) // duplicate no-op
				// Exercise closeMenu defensive branches.
				h.w.closeMenu(nil, "root/nil/menu")
				stale := &menuState{open: false, builtinText: true}
				h.w.state("root/stale").menu = stale
				h.w.trackBuiltinTextMenu("root/stale")
				h.w.closeMenu(stale, "root/stale/menu")
				if h.w.states["root/stale"].menu != nil {
					t.Error("closeMenu did not clear closed builtinText st.menu")
				}
			})
			if h.Find(t1ID+"/menu") == nil || h.Find(t2ID+"/menu") == nil {
				t.Fatal("multiple tracked builtin menus did not both render")
			}
			// Advance enter animation with 2 open menus to cover multi-entry sorting in repaint verify.
			h.Advance(25 * time.Millisecond)
			assertStateRepaint(t, h, true)
			h.Advance(time.Second)
			noErrors(t, h)
			must(t, h.Press("escape"))
			must(t, h.Press("escape"))
			checkReuse("after-multi-menu", "h3")

			// Directly cover closeUnmountedBuiltinTextMenus safety fallback.
			h.do(func() {
				n1 := h.w.presented.byID.get(t1ID)
				h.w.openSelectableTextMenu(n1, n1.bounds.Center(), false)
				b := &builder{w: h.w}
				b.closeUnmountedBuiltinTextMenus(nil)
				if len(h.w.builtinTextMenus) != 0 || h.w.states[t1ID].menu != nil {
					t.Error("closeUnmountedBuiltinTextMenus did not clear unmounted builtin menu")
				}
			})
			checkReuse("after-unmounted-cleanup", "h4")
		})
	})
}

func TestIncrementalPassResultMismatchError(t *testing.T) {
	for _, tc := range []struct {
		r    passResult
		want string
	}{
		{passDone, "passDone"},
		{passRelayout, "passRelayout"},
		{passScrollRestore, "passScrollRestore"},
		{passRestart, "passRestart"},
		{passStyleRestart, "passStyleRestart"},
		{passFitResize, "passFitResize"},
		{passResult(99), "passResult(99)"},
	} {
		if got := tc.r.String(); got != tc.want {
			t.Fatalf("passResult(%d).String() = %q, want %q", tc.r, got, tc.want)
		}
	}
	errNonRelayout := formatPassResultMismatch(passFitResize, passDone)
	if strings.Contains(errNonRelayout.Error(), "false != false") ||
		!strings.Contains(errNonRelayout.Error(), "passFitResize != passDone") {
		t.Fatalf("non-relayout mismatch error = %q", errNonRelayout)
	}
	errRelayout := formatPassResultMismatch(passRelayout, passDone)
	if !strings.Contains(errRelayout.Error(), "window.relayout: true != false") ||
		!strings.Contains(errRelayout.Error(), "passRelayout != passDone") {
		t.Fatalf("relayout mismatch error = %q", errRelayout)
	}
}
