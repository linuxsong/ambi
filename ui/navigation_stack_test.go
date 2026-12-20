package ui

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type navStackObservedView struct {
	Observed
	nav          *NavigationHistory[string]
	retention    NavigationRetention
	maxCached    int
	hasMaxCached bool
	headerMode   NavigationHeaderMode
	animate      bool
	popOnEscape  bool
	onNavigate   func(*Cx, string)
	onSystemBack func(*Cx) bool
	renderPage   func(*Cx, string) NavigationPage
	direction    LayoutDirection
	extraOutside Element
}

func (v *navStackObservedView) Render(_ *Cx) Element {
	st := NavigationStack("stack", v.nav, v.renderPage).
		Retention(v.retention).
		HeaderMode(v.headerMode).
		AnimateTransitions(v.animate).
		PopOnEscape(v.popOnEscape).
		OnNavigate(v.onNavigate).
		OnSystemBack(v.onSystemBack).
		Grow(1)
	if v.hasMaxCached {
		st.MaxCachedPages(v.maxCached)
	}
	if v.direction != LayoutDirectionAutomatic {
		st.LayoutDirection(v.direction)
	}
	root := Div().ID("root").Column().SizeFull()
	if v.extraOutside != nil {
		root.Child(v.extraOutside)
	}
	return root.Child(st)
}

func TestNavigationStackValidationErrors(t *testing.T) {
	t.Run("missing ID", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		v := newView(func(*Cx) Element {
			return Div().Child(NavigationStack("", nav, func(*Cx, string) NavigationPage {
				return NavigationPage{Content: Text("home")}
			}))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "needs an ID") {
			t.Fatalf("errors = %v, want missing ID error", h.Errors())
		}
	})

	t.Run("nil history", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().Child(NavigationStack[string]("stack", nil, func(*Cx, string) NavigationPage {
				return NavigationPage{Content: Text("home")}
			}))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "NavigationHistory") {
			t.Fatalf("errors = %v, want nil NavigationHistory error", h.Errors())
		}
	})

	t.Run("nil render", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		v := newView(func(*Cx) Element {
			return Div().Child(NavigationStack("stack", nav, nil))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "render function") {
			t.Fatalf("errors = %v, want nil render error", h.Errors())
		}
	})
}

func TestNavigationStackIsolatedScopesAndReactiveUpdates(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		nav := NewNavigationHistory("item")
		var navigated []string
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			onNavigate: func(_ *Cx, route string) {
				navigated = append(navigated, route)
			},
			renderPage: func(cx *Cx, route string) NavigationPage {
				return NavigationPage{
					Content: Div().Column().Child(
						Text(route+":"+cx.ID("label")).ID("label"),
						Button("push", "Push Same").OnClick(func(*Cx) { nav.Push("item") }),
					),
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
		defer h.Close()

		// Initial mount does not fire OnNavigate.
		if len(navigated) != 0 {
			t.Fatalf("initial OnNavigate = %v, want empty", navigated)
		}
		id1 := nav.CurrentID()
		p1 := fmt.Sprintf("root/stack/p%d", id1)
		if got := h.Find(p1 + "/label").Label; got != "item:"+p1+"/label" {
			t.Fatalf("page 1 label = %q, want %q", got, "item:"+p1+"/label")
		}

		// Pushing equal route twice creates distinct scopes without ID collision.
		must(t, h.Click(p1+"/push"))
		id2 := nav.CurrentID()
		p2 := fmt.Sprintf("root/stack/p%d", id2)
		if id2 == id1 {
			t.Fatalf("duplicate Push reused entry ID %d", id2)
		}
		if got := h.Find(p2 + "/label").Label; got != "item:"+p2+"/label" {
			t.Fatalf("page 2 label = %q", got)
		}

		// External history mutation refreshes Observed view without manual Notify.
		h.Run(func(*App) { nav.Push("item") })
		id3 := nav.CurrentID()
		p3 := fmt.Sprintf("root/stack/p%d", id3)
		if h.Find(p3+"/label") == nil {
			t.Fatalf("missing active page 3 label at %s/label", p3)
		}
		// Hidden ancestors are excluded from semantic tree.
		if h.Find(p1+"/label") != nil || h.Find(p2+"/label") != nil {
			t.Fatal("hidden ancestor page leaked into semantic tree")
		}
		if len(navigated) != 2 || navigated[0] != "item" || navigated[1] != "item" {
			t.Fatalf("OnNavigate = %v, want [item item]", navigated)
		}

		h.Run(func(*App) { nav.PopToRoot() })
		if h.Find(p1+"/label") == nil || h.Find(p3+"/label") != nil {
			t.Fatal("PopToRoot did not restore root page")
		}
		if len(navigated) != 3 {
			t.Fatalf("OnNavigate count after PopToRoot = %d, want 3", len(navigated))
		}
		noErrors(t, h)
	})
}

func TestNavigationStackKeepStackRetentionAndEviction(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		nav := NewNavigationHistory("home")
		draft := "hello"
		rows := make([]string, 30)
		for i := range rows {
			rows[i] = fmt.Sprintf("Row %d", i)
		}
		v := &navStackObservedView{
			nav:          nav,
			retention:    NavigationRetentionKeepStack,
			maxCached:    2,
			hasMaxCached: true,
			headerMode:   NavigationHeaderNever,
			animate:      false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "home" {
					scroll := Div().ID("sc").Height(80).Width(200).OverflowScroll().Column()
					for i := range 20 {
						scroll.Child(Div().Width(400).Height(24).Shrink(0).Child(Text(fmt.Sprintf("Item %d", i))))
					}
					list := List("list", Slice(rows, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s).Height(28)
					}).EstimatedRowHeight(24).Height(80).Width(200)
					return NavigationPage{
						Content: Div().Column().Gap(4).Child(
							scroll,
							TextField("draft", draft).OnChange(func(_ *Cx, s string) { draft = s }).Width(180),
							list,
						),
					}
				}
				sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
				for i := range 15 {
					sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("%s-%d", route, i))))
				}
				return NavigationPage{Content: sc}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 300, verifyIncremental: verify})
		defer h.Close()

		homePrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		homeScrollID := homePrefix + "/sc"
		homeFieldID := homePrefix + "/draft"
		homeListID := homePrefix + "/list"

		// Mutate scroll X/Y, TextField edit + undo history, and List scroll + row height cache.
		h.do(func() {
			h.w.state(homeScrollID).setScroll(Point{X: 35, Y: 120})
			h.w.state(homeListID).setScroll(Point{Y: 140})
			h.w.markDirty()
		})
		h.Focus(homeFieldID)
		must(t, h.Press("end"))
		h.Type(" world")
		if txt, _, _ := h.FieldText(homeFieldID); txt != "hello world" {
			t.Fatalf("draft text = %q, want %q", txt, "hello world")
		}
		wantHomeScroll := h.w.states[homeScrollID].scroll
		wantListScroll := h.w.states[homeListID].scroll
		if wantHomeScroll.X <= 0 || wantHomeScroll.Y <= 0 || wantListScroll.Y <= 0 {
			t.Fatalf("expected nonzero scrolls: box=%+v list=%+v", wantHomeScroll, wantListScroll)
		}
		if h.w.states[homeListID].rows == nil {
			t.Fatal("expected list row height cache to be populated")
		}

		// Push page 2: home stays alive (Hidden) with all elemStates intact.
		h.Run(func(*App) { nav.Push("p2") })
		p2Prefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if h.w.states[homeScrollID] == nil || h.w.states[homeFieldID] == nil || h.w.states[homeListID] == nil {
			t.Fatal("KeepStack dropped ancestor elemState on Push")
		}
		h.do(func() {
			h.w.state(p2Prefix + "/sc").setScroll(Point{Y: 60})
			h.w.markDirty()
		})

		// Pop back to home: scroll X/Y, list scroll + row cache, and TextField undo stack survive.
		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[homeScrollID].scroll; got != wantHomeScroll {
			t.Fatalf("restored scroll = %+v, want %+v", got, wantHomeScroll)
		}
		if got := h.w.states[homeListID].scroll; got != wantListScroll {
			t.Fatalf("restored list scroll = %+v, want %+v", got, wantListScroll)
		}
		// Undo in TextField verifies edit/undo state survived Hide/Show.
		h.Focus(homeFieldID)
		must(t, h.Press("mod-z"))
		if txt, _, _ := h.FieldText(homeFieldID); txt == "hello world" {
			t.Fatalf("TextField undo history was lost while hidden (still %q)", txt)
		}
		// Popped page 2 state was released immediately by commitLiveness.
		if h.w.states[p2Prefix+"/sc"] != nil {
			t.Fatal("popped page state leaked in windowRuntime.states")
		}

		// MaxCachedPages(2): push 3 deeper pages so active is d3 and ancestors are [home, d1, d2].
		// Nearest 2 ancestors (d2, d1) stay mounted; oldest ancestor (home) is evicted.
		h.Run(func(*App) { nav.Push("d1") })
		d1ID := nav.CurrentID()
		h.Run(func(*App) { nav.Push("d2") })
		d2ID := nav.CurrentID()
		h.Run(func(*App) { nav.Push("d3") })
		if h.w.states[homeScrollID] != nil {
			t.Fatal("oldest ancestor beyond MaxCachedPages(2) was not evicted")
		}
		if h.w.states[fmt.Sprintf("root/stack/p%d/sc", d1ID)] == nil ||
			h.w.states[fmt.Sprintf("root/stack/p%d/sc", d2ID)] == nil {
			t.Fatal("nearest 2 ancestors should stay cached under MaxCachedPages(2)")
		}

		// Returning to evicted home still restores its snapshotted primary scroll offset.
		h.Run(func(*App) { nav.PopToRoot() })
		if got := h.w.states[homeScrollID].scroll; got != wantHomeScroll {
			t.Fatalf("evicted ancestor scroll after PopToRoot = %+v, want %+v", got, wantHomeScroll)
		}
		noErrors(t, h)
	})
}

func TestNavigationStackUnmountRetentionAndKeepAliveOverride(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		nav := NewNavigationHistory("first")
		renderCounts := map[string]int{}
		forceKeepSecond := false
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				renderCounts[route]++
				sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
				for i := range 20 {
					sc.Child(Button(fmt.Sprintf("btn-%d", i), fmt.Sprintf("%s %d", route, i)).Height(24))
				}
				page := NavigationPage{Content: sc}
				if route == "second" && forceKeepSecond {
					page.KeepAlive = new(true)
				}
				return page
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
		defer h.Close()

		firstPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		firstScrollID := firstPrefix + "/sc"
		firstBtnID := firstPrefix + "/sc/btn-5"

		h.Focus(firstBtnID)
		h.do(func() {
			h.w.state(firstScrollID).setScroll(Point{Y: 96})
			h.w.markDirty()
		})
		wantScroll := h.w.states[firstScrollID].scroll
		if wantScroll.Y <= 0 {
			t.Fatalf("expected nonzero scroll before Push, got %+v", wantScroll)
		}

		// Push second under Unmount: first is unmounted immediately and no longer re-rendered.
		h.Run(func(*App) { nav.Push("second") })
		if h.w.states[firstScrollID] != nil {
			t.Fatal("Unmount mode did not release inactive page state")
		}
		firstCallsAfterPush := renderCounts["first"]
		h.do(func() { h.w.markDirty() })
		if renderCounts["first"] != firstCallsAfterPush {
			t.Fatalf("unmounted ancestor rendered again: %d -> %d", firstCallsAfterPush, renderCounts["first"])
		}

		// Page-level KeepAlive(true) overrides stack Unmount policy.
		forceKeepSecond = true
		h.do(func() { h.w.markDirty() })
		secondScrollID := fmt.Sprintf("root/stack/p%d/sc", nav.CurrentID())
		h.Run(func(*App) { nav.Push("third") })
		if h.w.states[secondScrollID] == nil {
			t.Fatal("page-level KeepAlive(true) did not retain ancestor under Unmount policy")
		}

		// PopToRoot back to first: both focus and primary scroll offset are restored from snapshot.
		h.Run(func(*App) { nav.PopToRoot() })
		if got := h.w.states[firstScrollID].scroll; got != wantScroll {
			t.Fatalf("restored Unmount scroll = %+v, want %+v", got, wantScroll)
		}
		if got := h.Focused(); got != firstBtnID {
			t.Fatalf("restored Unmount focus = %q, want %q", got, firstBtnID)
		}
		noErrors(t, h)
	})

	t.Run("page KeepAlive false overrides KeepStack", func(t *testing.T) {
		nav := NewNavigationHistory("heavy")
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionKeepStack,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
				for i := range 15 {
					sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("%s-%d", route, i))))
				}
				page := NavigationPage{Content: sc}
				if route == "heavy" {
					page.KeepAlive = new(false)
				}
				return page
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		heavyScrollID := fmt.Sprintf("root/stack/p%d/sc", nav.CurrentID())
		h.do(func() {
			h.w.state(heavyScrollID).setScroll(Point{Y: 72})
			h.w.markDirty()
		})
		wantScroll := h.w.states[heavyScrollID].scroll

		h.Run(func(*App) { nav.Push("next") })
		if h.w.states[heavyScrollID] != nil {
			t.Fatal("page-level KeepAlive(false) was not unmounted under KeepStack")
		}

		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[heavyScrollID].scroll; got != wantScroll {
			t.Fatalf("restored KeepAlive(false) scroll = %+v, want %+v", got, wantScroll)
		}
		noErrors(t, h)
	})
}

func TestNavigationStackFocusSaveMigrateAndRestore(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		nav := NewNavigationHistory("list")
		explicitFocus := false
		v := &navStackObservedView{
			nav:          nav,
			retention:    NavigationRetentionKeepStack,
			headerMode:   NavigationHeaderAuto,
			animate:      false,
			extraOutside: Button("outside", "Outside").OnClick(func(*Cx) { nav.Push("detail") }),
			renderPage: func(_ *Cx, route string) NavigationPage {
				switch route {
				case "list":
					return NavigationPage{
						Title: "Items",
						Content: Div().Column().Child(
							Button("row-1", "Row 1").OnClick(func(*Cx) { nav.Push("detail") }),
							Button("row-2", "Row 2").OnClick(func(cx *Cx) {
								nav.Push("detail")
								if explicitFocus {
									cx.Focus(fmt.Sprintf("root/stack/p%d/second-btn", nav.CurrentID()))
								}
							}),
						),
					}
				case "detail":
					return NavigationPage{
						Title: "Detail",
						Content: Div().Column().Child(
							Button("first-btn", "First").OnClick(func(*Cx) { nav.Push("static") }),
							Button("second-btn", "Second"),
						),
					}
				default:
					// Static page with no focusable descendants and no header.
					return NavigationPage{Content: Text("Read only")}
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
		defer h.Close()

		listPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())

		// 1. Focus row-2 via keyboard and activate -> migrates focus to detail/first-btn.
		h.Focus(listPrefix + "/row-2")
		must(t, h.Press("enter"))
		detailPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if got := h.Focused(); got != detailPrefix+"/first-btn" {
			t.Fatalf("after Push, focus = %q, want %q", got, detailPrefix+"/first-btn")
		}
		if !h.w.focusVisible {
			t.Fatal("expected focusVisible to stay true after keyboard Push")
		}

		// 2. Push into static page (no focusable children, no header) -> focuses page container itself.
		must(t, h.Press("enter"))
		staticPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if got := h.Focused(); got != staticPrefix {
			t.Fatalf("static page focus = %q, want container %q", got, staticPrefix)
		}

		// 3. Pop back to detail -> restores detail/first-btn; click header back -> restores list/row-2.
		h.Run(func(*App) { nav.Pop() })
		if got := h.Focused(); got != detailPrefix+"/first-btn" {
			t.Fatalf("after Pop to detail, focus = %q, want %q", got, detailPrefix+"/first-btn")
		}
		must(t, h.Click("root/stack/header/back"))
		if got := h.Focused(); got != listPrefix+"/row-2" {
			t.Fatalf("after clicking header back, focus = %q, want %q", got, listPrefix+"/row-2")
		}

		// 4. Explicit cx.Focus during transition is respected.
		explicitFocus = true
		h.Focus(listPrefix + "/row-2")
		must(t, h.Press("enter"))
		detail2Prefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if got := h.Focused(); got != detail2Prefix+"/second-btn" {
			t.Fatalf("explicit focus overridden: got %q, want %q", got, detail2Prefix+"/second-btn")
		}
		explicitFocus = false
		h.Run(func(*App) { nav.Pop() })

		// 5. Navigating from an external control must not steal focus from outside the stack.
		h.Focus("root/outside")
		must(t, h.Press("enter"))
		if got := h.Focused(); got != "root/outside" {
			t.Fatalf("external focus was stolen: got %q, want root/outside", got)
		}
		noErrors(t, h)
	})
}

func TestNavigationStackTransitionsRTLAndReducedMotion(t *testing.T) {
	runCase := func(t *testing.T, rtl bool, mode platform.MotionMode, animate bool) (pushShiftX, popShiftX, replaceShiftX float32, pushAnimating, pushRepaintable bool) {
		t.Helper()
		nav := NewNavigationHistory("home")
		dir := LayoutDirectionLeftToRight
		if rtl {
			dir = LayoutDirectionRightToLeft
		}
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    animate,
			direction:  dir,
			renderPage: func(_ *Cx, route string) NavigationPage {
				return NavigationPage{
					Content: Div().SizeFull().Background(RGB(0xeeeeee)).Child(Text(route).ID("lbl")),
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		setTestMotionMode(h, mode)

		// Push transition.
		h.Run(func(*App) { nav.Push("detail") })
		detailID := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		pushAnimating = h.w.presented.animating
		pushRepaintable = h.w.presented.repaintable
		if n := h.w.presented.byID.get(detailID); n != nil {
			if fx, ok := h.w.presented.motionOf(n); ok {
				pushShiftX = fx.shift.X
			}
		}
		// Advance past duration so push settles cleanly.
		h.Advance(400 * time.Millisecond)
		if h.w.presented.animating {
			p := h.w.presented
			t.Fatalf("push animation did not settle: animating=%v motionAnim=%v paintAnim=%v indAnim=%v repainted=%v wAnim=%v motion=%d ghosts=%d errs=%v",
				p.animating, p.motionAnimating, p.paintAnimating, p.indicatorAnimating, p.repainted, h.w.animating, len(p.motion), len(p.exitGhosts()), h.Errors())
		}

		// Pop transition back to home.
		h.Run(func(*App) { nav.Pop() })
		homeID := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if n := h.w.presented.byID.get(homeID); n != nil {
			if fx, ok := h.w.presented.motionOf(n); ok {
				popShiftX = fx.shift.X
			}
		}
		h.Advance(400 * time.Millisecond)

		// Replace transition.
		h.Run(func(*App) { nav.Replace("other") })
		otherID := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		if n := h.w.presented.byID.get(otherID); n != nil {
			if fx, ok := h.w.presented.motionOf(n); ok {
				replaceShiftX = fx.shift.X
			}
		}
		h.Advance(400 * time.Millisecond)
		noErrors(t, h)
		return
	}

	t.Run("LTR full motion", func(t *testing.T) {
		pushX, popX, replaceX, anim, repaint := runCase(t, false, platform.MotionFull, true)
		if !anim || !repaint {
			t.Fatalf("LTR push animating=%v repaintable=%v, want true/true", anim, repaint)
		}
		if pushX <= 0 {
			t.Fatalf("LTR push shift X = %v, want > 0 (slide in from right)", pushX)
		}
		if popX >= 0 {
			t.Fatalf("LTR pop shift X = %v, want < 0 (return slide from left)", popX)
		}
		if replaceX != 0 {
			t.Fatalf("LTR replace shift X = %v, want 0 (fade only)", replaceX)
		}
	})

	t.Run("RTL mirrors slide direction", func(t *testing.T) {
		pushX, popX, replaceX, anim, _ := runCase(t, true, platform.MotionFull, true)
		if !anim {
			t.Fatal("RTL push did not animate")
		}
		if pushX >= 0 {
			t.Fatalf("RTL push shift X = %v, want < 0 (mirrored slide from left)", pushX)
		}
		if popX <= 0 {
			t.Fatalf("RTL pop shift X = %v, want > 0 (mirrored return slide from right)", popX)
		}
		if replaceX != 0 {
			t.Fatalf("RTL replace shift X = %v, want 0", replaceX)
		}
	})

	t.Run("MotionWithoutMovement fades without slide", func(t *testing.T) {
		pushX, popX, _, anim, _ := runCase(t, false, platform.MotionWithoutMovement, true)
		if !anim {
			t.Fatal("MotionWithoutMovement should still cross-fade")
		}
		if pushX != 0 || popX != 0 {
			t.Fatalf("MotionWithoutMovement had horizontal shift: push=%v pop=%v", pushX, popX)
		}
	})

	t.Run("MotionInstant and AnimateTransitions false", func(t *testing.T) {
		pushX, popX, _, anim, _ := runCase(t, false, platform.MotionInstant, true)
		if anim || pushX != 0 || popX != 0 {
			t.Fatalf("MotionInstant animated: anim=%v push=%v pop=%v", anim, pushX, popX)
		}
		pushX, popX, _, anim, _ = runCase(t, false, platform.MotionFull, false)
		if anim || pushX != 0 || popX != 0 {
			t.Fatalf("AnimateTransitions(false) animated: anim=%v push=%v pop=%v", anim, pushX, popX)
		}
	})

	t.Run("exit ghost direction, OverflowHidden clip, and mid-flight interrupt", func(t *testing.T) {
		for _, rtl := range []bool{false, true} {
			name := "LTR"
			if rtl {
				name = "RTL"
			}
			t.Run(name, func(t *testing.T) {
				nav := NewNavigationHistory("home")
				dir := LayoutDirectionLeftToRight
				if rtl {
					dir = LayoutDirectionRightToLeft
				}
				v := &navStackObservedView{
					nav:        nav,
					headerMode: NavigationHeaderNever,
					animate:    true,
					direction:  dir,
					renderPage: func(_ *Cx, route string) NavigationPage {
						return NavigationPage{
							Content: Div().SizeFull().Background(RGB(0xeeeeee)).Child(Text(route).ID("lbl")),
						}
					},
				}
				h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true, verifyIncremental: true})
				defer h.Close()
				setTestMotionMode(h, platform.MotionFull)

				stackNode := h.w.presented.byID.get("root/stack")
				if stackNode == nil || stackNode.style.overflowX != overflowHidden || stackNode.style.overflowY != overflowHidden {
					t.Fatalf("stack container must clip with OverflowHidden: node=%v", stackNode)
				}

				// Push creates an exit ghost moving toward logical start (LTR < 0, RTL > 0).
				h.Run(func(*App) { nav.Push("detail") })
				ghosts := h.w.presented.exitGhosts()
				if len(ghosts) != 1 {
					t.Fatalf("rtl=%v Push ghosts = %d, want 1", rtl, len(ghosts))
				}
				if !rtl && ghosts[0].motion.X >= 0 {
					t.Fatalf("LTR Push exit ghost X = %v, want < 0", ghosts[0].motion.X)
				}
				if rtl && ghosts[0].motion.X <= 0 {
					t.Fatalf("RTL Push exit ghost X = %v, want > 0", ghosts[0].motion.X)
				}

				// Interrupt mid-flight by popping back before animation settles.
				h.Advance(60 * time.Millisecond)
				h.Run(func(*App) { nav.Pop() })
				h.Advance(400 * time.Millisecond)
				if h.w.presented.animating {
					t.Fatalf("rtl=%v interrupted transition did not settle", rtl)
				}

				// Clean Pop after settled Push creates exit ghost moving toward logical end (LTR > 0, RTL < 0).
				h.Run(func(*App) { nav.Push("detail2") })
				h.Advance(400 * time.Millisecond)
				h.Run(func(*App) { nav.Pop() })
				popGhosts := h.w.presented.exitGhosts()
				if len(popGhosts) != 1 {
					t.Fatalf("rtl=%v Pop ghosts = %d, want 1", rtl, len(popGhosts))
				}
				if !rtl && popGhosts[0].motion.X <= 0 {
					t.Fatalf("LTR Pop exit ghost X = %v, want > 0", popGhosts[0].motion.X)
				}
				if rtl && popGhosts[0].motion.X >= 0 {
					t.Fatalf("RTL Pop exit ghost X = %v, want < 0", popGhosts[0].motion.X)
				}
				h.Advance(400 * time.Millisecond)
				noErrors(t, h)
			})
		}
	})
}

func TestNavigationStackMaxCachedCapBoundaryAndDeepPrune(t *testing.T) {
	nav := NewNavigationHistory(0)
	v := newView(func(_ *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			NavigationStack("stack", nav, func(_ *Cx, route int) NavigationPage {
				sc := Div().ID("sc").Height(60).Width(160).OverflowYScroll().Column()
				for i := range 10 {
					sc.Child(Div().Height(20).Shrink(0).Child(Text(fmt.Sprintf("%d-%d", route, i))))
				}
				return NavigationPage{
					Title:   fmt.Sprintf("P%d", route),
					Content: sc,
				}
			}).AnimateTransitions(false).Grow(1),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()

	// Push to exactly defaultNavStackMaxCachedPages (16) ancestors (17 total entries):
	// all 16 ancestors remain mounted and cached.
	ids := []uint64{nav.CurrentID()}
	for i := 1; i <= defaultNavStackMaxCachedPages; i++ {
		h.Run(func(*App) { nav.Push(i) })
		ids = append(ids, nav.CurrentID())
	}
	for i := range defaultNavStackMaxCachedPages {
		if h.w.states[fmt.Sprintf("root/stack/p%d/sc", ids[i])] == nil {
			t.Fatalf("ancestor %d (entry %d) evicted prematurely at cap=%d", i, ids[i], defaultNavStackMaxCachedPages)
		}
	}

	// Push one more (cap+1 = 17 ancestors, 18 total entries): triggers both ancestor
	// eviction of entry 0 and the >16 map slow path in pruneNavStackPages.
	h.Run(func(*App) { nav.Push(defaultNavStackMaxCachedPages + 1) })
	ids = append(ids, nav.CurrentID())
	if h.w.states[fmt.Sprintf("root/stack/p%d/sc", ids[0])] != nil {
		t.Fatalf("oldest ancestor (entry %d) not evicted at cap+1", ids[0])
	}
	if h.w.states[fmt.Sprintf("root/stack/p%d/sc", ids[1])] == nil {
		t.Fatalf("second ancestor (entry %d) should remain mounted at cap+1", ids[1])
	}

	// Pop one entry while Len() > 16 so pruneNavStackPages exercises deleting a
	// stale snapshot via the liveSet map slow path.
	h.Run(func(*App) { nav.Pop() })
	ns := h.w.states["root/stack"].comp.(*navStackState)
	if len(ns.pages) != nav.Len() {
		t.Fatalf("ns.pages len = %d, want %d after deep Pop", len(ns.pages), nav.Len())
	}

	// PopToRoot clears all intermediate pages and restores ns.pages to 1 entry.
	h.Run(func(*App) { nav.PopToRoot() })
	if len(ns.pages) != 1 {
		t.Fatalf("ns.pages len after PopToRoot = %d, want 1", len(ns.pages))
	}
	noErrors(t, h)
}

func TestClassifyNavStackKeyMatrix(t *testing.T) {
	tests := []struct {
		name        string
		ev          KeyEvent
		goos        string
		rtl         bool
		popOnEscape bool
		want        navKeyAction
	}{
		{"darwin LTR back", KeyEvent{Key: "[", Mods: ModCmd}, "darwin", false, false, navKeyBack},
		{"darwin LTR forward", KeyEvent{Key: "]", Mods: ModCmd}, "darwin", false, false, navKeyForward},
		{"darwin RTL back mirrored", KeyEvent{Key: "]", Mods: ModCmd}, "darwin", true, false, navKeyBack},
		{"darwin RTL forward mirrored", KeyEvent{Key: "[", Mods: ModCmd}, "darwin", true, false, navKeyForward},
		{"darwin ignores alt-left", KeyEvent{Key: KeyLeft, Mods: ModAlt}, "darwin", false, false, navKeyNone},
		{"linux LTR back", KeyEvent{Key: KeyLeft, Mods: ModAlt}, "linux", false, false, navKeyBack},
		{"linux LTR forward", KeyEvent{Key: KeyRight, Mods: ModAlt}, "linux", false, false, navKeyForward},
		{"windows RTL back mirrored", KeyEvent{Key: KeyRight, Mods: ModAlt}, "windows", true, false, navKeyBack},
		{"windows RTL forward mirrored", KeyEvent{Key: KeyLeft, Mods: ModAlt}, "windows", true, false, navKeyForward},
		{"js LTR back", KeyEvent{Key: KeyLeft, Mods: ModAlt}, "js", false, false, navKeyBack},
		{"escape disabled", KeyEvent{Key: KeyEscape}, "linux", false, false, navKeyNone},
		{"escape enabled", KeyEvent{Key: KeyEscape}, "linux", false, true, navKeyEscape},
		{"escape with mod ignored", KeyEvent{Key: KeyEscape, Mods: ModShift}, "linux", false, true, navKeyNone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyNavStackKey(tc.ev, tc.goos, tc.rtl, tc.popOnEscape); got != tc.want {
				t.Fatalf("classifyNavStackKey = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestNavigationStackKeyboardHeaderAndSystemBack(t *testing.T) {
	backShortcut, fwdShortcut := "alt-left", "alt-right"
	rtlBackShortcut, rtlFwdShortcut := "alt-right", "alt-left"
	if runtime.GOOS == "darwin" {
		backShortcut, fwdShortcut = "mod-[", "mod-]"
		rtlBackShortcut, rtlFwdShortcut = "mod-]", "mod-["
	}

	t.Run("shortcuts, TextField isolation, Escape, and Dialog precedence", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		nav.Push("editor")
		textVal := "one two"
		showDialog := false
		innerConsume := false
		v := &navStackObservedView{
			nav:         nav,
			headerMode:  NavigationHeaderNever,
			animate:     false,
			popOnEscape: false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				body := Div().Column().
					OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
						return innerConsume && ev.Key == KeyEscape
					}).
					Child(
						TextField("input", textVal).OnChange(func(_ *Cx, s string) { textVal = s }).Width(180),
						Button("btn", route),
					)
				if showDialog {
					body.Child(Dialog("dlg").Title("Confirm").Confirm("OK", nil).OnDismiss(func(*Cx) { showDialog = false }))
				}
				return NavigationPage{Content: body}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		editorPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		h.Focus(editorPrefix + "/input")

		// macOS Alt+Left inside TextField moves caret by word without popping.
		if runtime.GOOS == "darwin" {
			must(t, h.Press("mod-a"))
			must(t, h.Press("right"))
			_, before, _ := h.FieldText(editorPrefix + "/input")
			must(t, h.Press("alt-left"))
			_, after, _ := h.FieldText(editorPrefix + "/input")
			if after >= before || nav.Current() != "editor" {
				t.Fatalf("macOS alt-left broke word movement: before=%d after=%d cur=%q", before, after, nav.Current())
			}
		}

		// PopOnEscape defaults to false.
		must(t, h.Press("escape"))
		if nav.Current() != "editor" {
			t.Fatalf("Escape popped when PopOnEscape=false: cur=%q", nav.Current())
		}

		// Enable PopOnEscape: Dialog takes Escape first, inner OnKeyDown takes Escape next, then stack pops.
		v.popOnEscape = true
		showDialog = true
		h.do(func() { h.w.invalidate(v) })
		must(t, h.Press("escape"))
		if showDialog || nav.Current() != "editor" {
			t.Fatalf("Escape did not dismiss Dialog before stack: dialog=%v cur=%q", showDialog, nav.Current())
		}

		innerConsume = true
		h.Focus(editorPrefix + "/btn")
		must(t, h.Press("escape"))
		if nav.Current() != "editor" {
			t.Fatalf("inner OnKeyDown did not intercept Escape: cur=%q", nav.Current())
		}
		innerConsume = false
		must(t, h.Press("escape"))
		if nav.Current() != "home" || nav.CanGoForward() {
			t.Fatalf("PopOnEscape did not Pop: cur=%q canFwd=%v", nav.Current(), nav.CanGoForward())
		}

		// Platform back shortcut pops; forward shortcut advances after external Back().
		h.Run(func(*App) { nav.Push("step1"); nav.Push("step2") })
		h.Focus(fmt.Sprintf("root/stack/p%d/btn", nav.CurrentID()))
		must(t, h.Press(backShortcut))
		if nav.Current() != "step1" || nav.CanGoForward() {
			t.Fatalf("back shortcut did not Pop: cur=%q canFwd=%v", nav.Current(), nav.CanGoForward())
		}
		h.Run(func(*App) { nav.Back() })
		if !nav.CanGoForward() || nav.Current() != "home" {
			t.Fatalf("expected forward entry after Back: cur=%q canFwd=%v", nav.Current(), nav.CanGoForward())
		}
		h.Focus(fmt.Sprintf("root/stack/p%d/btn", nav.CurrentID()))
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "step1" {
			t.Fatalf("forward shortcut did not Forward: cur=%q", nav.Current())
		}

		// RTL mirrors keyboard shortcuts.
		v.direction = LayoutDirectionRightToLeft
		h.do(func() { h.w.invalidate(v) })
		h.Run(func(*App) { nav.Push("rtl-child") })
		h.Focus(fmt.Sprintf("root/stack/p%d/btn", nav.CurrentID()))
		must(t, h.Press(rtlBackShortcut))
		if nav.Current() != "step1" {
			t.Fatalf("RTL back shortcut failed: cur=%q", nav.Current())
		}
		h.Run(func(*App) { nav.Back() })
		h.Focus(fmt.Sprintf("root/stack/p%d/btn", nav.CurrentID()))
		must(t, h.Press(rtlFwdShortcut))
		if nav.Current() != "step1" {
			t.Fatalf("RTL forward shortcut failed: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})

	t.Run("HeaderMode, Strings.Back, CanPop, and OnSystemBack", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		canPopDetail := true
		interceptBack := false
		interceptCount := 0
		actionClicks := 0
		v := &navStackObservedView{
			nav:         nav,
			headerMode:  NavigationHeaderAuto,
			animate:     false,
			popOnEscape: true,
			onSystemBack: func(*Cx) bool {
				interceptCount++
				return interceptBack
			},
			renderPage: func(_ *Cx, route string) NavigationPage {
				switch route {
				case "home":
					return NavigationPage{
						Title:   "Home",
						Content: Button("go", "Go").OnClick(func(*Cx) { nav.Push("detail") }),
					}
				case "detail":
					return NavigationPage{
						Title:         "Details",
						CanPop:        new(canPopDetail),
						HeaderActions: Button("save", "Save").OnClick(func(*Cx) { actionClicks++ }),
						Content:       Button("body-btn", "Body"),
					}
				default:
					return NavigationPage{Content: Text("Plain")}
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		// Custom Strings.Back override applies to back button accessible label.
		h.Run(func(app *App) {
			app.SetStrings(Strings{Back: "Go Back"})
		})

		// Auto header shown because Home has Title; no back button on root.
		titleNode := h.Find("root/stack/header/title")
		if titleNode == nil || titleNode.Role != string(RoleHeading) || titleNode.Label != "Home" {
			t.Fatalf("root title node = %+v, want RoleHeading Home", titleNode)
		}
		if h.Find("root/stack/header/back") != nil {
			t.Fatal("root page should not show header back button")
		}

		// Navigate to detail: header shows back button with Strings.Back label, previous title hint, heading, and actions.
		h.Run(func(*App) { nav.Push("detail") })
		backBtn := h.Find("root/stack/header/back")
		if backBtn == nil || backBtn.Role != string(RoleButton) || backBtn.Label != "Go Back" {
			t.Fatalf("back button = %+v, want RoleButton Label=%q", backBtn, "Go Back")
		}
		if h.Find("root/stack/header/title").Label != "Details" {
			t.Fatalf("detail title = %q, want Details", h.Find("root/stack/header/title").Label)
		}
		must(t, h.Click("root/stack/header/actions/save"))
		if actionClicks != 1 {
			t.Fatalf("header action clicks = %d, want 1", actionClicks)
		}

		// OnSystemBack returning true intercepts header back button and keyboard back.
		interceptBack = true
		must(t, h.Click("root/stack/header/back"))
		if nav.Current() != "detail" || interceptCount != 1 {
			t.Fatalf("OnSystemBack did not intercept click: cur=%q count=%d", nav.Current(), interceptCount)
		}
		h.Focus(fmt.Sprintf("root/stack/p%d/body-btn", nav.CurrentID()))
		must(t, h.Press("escape"))
		if nav.Current() != "detail" || interceptCount != 2 {
			t.Fatalf("OnSystemBack did not intercept Escape: cur=%q count=%d", nav.Current(), interceptCount)
		}

		// CanPop=false hides header back button and prevents default Pop, while OnSystemBack still sees back requests.
		canPopDetail = false
		interceptBack = false
		h.do(func() { h.w.invalidate(v) })
		if h.Find("root/stack/header/back") != nil {
			t.Fatal("CanPop=false should hide header back button")
		}
		h.Focus(fmt.Sprintf("root/stack/p%d/body-btn", nav.CurrentID()))
		must(t, h.Press(backShortcut))
		if nav.Current() != "detail" || interceptCount != 3 {
			t.Fatalf("CanPop=false popped or skipped OnSystemBack: cur=%q count=%d", nav.Current(), interceptCount)
		}

		// Restore CanPop=true and let OnSystemBack return false -> pops back to home.
		canPopDetail = true
		h.do(func() { h.w.invalidate(v) })
		must(t, h.Click("root/stack/header/back"))
		if nav.Current() != "home" {
			t.Fatalf("allowed back click did not pop: cur=%q", nav.Current())
		}

		// HeaderMode Auto hides header on plain page; Always shows it; Never hides even titled page.
		h.Run(func(*App) { nav.Push("plain") })
		if h.Find("root/stack/header") != nil {
			t.Fatal("HeaderMode Auto rendered header on page without Title or HeaderActions")
		}
		v.headerMode = NavigationHeaderAlways
		h.do(func() { h.w.invalidate(v) })
		if h.Find("root/stack/header/back") == nil {
			t.Fatal("HeaderMode Always did not render header/back")
		}
		v.headerMode = NavigationHeaderNever
		h.do(func() { h.w.invalidate(v) })
		if h.Find("root/stack/header") != nil {
			t.Fatal("HeaderMode Never rendered header")
		}
		noErrors(t, h)
	})
}

type navTaskChildView struct {
	id       int
	started  bool
	canceled *atomic.Int64
}

func (v *navTaskChildView) Render(cx *Cx) Element {
	if v.id > 0 && !v.started {
		v.started = true
		canceled := v.canceled
		cx.Task("bg", func(ctx context.Context) func(*Cx) {
			<-ctx.Done()
			canceled.Add(1)
			return nil
		})
	}
	return Div().ID("child-scroll").Height(60).Width(160).OverflowYScroll().Column().Child(
		TextField("note", fmt.Sprintf("page-%d", v.id)).Width(140),
		Button("act", fmt.Sprintf("Act %d", v.id)),
	)
}

func TestNavigationStackThousandPushPopZeroLeak(t *testing.T) {
	nav := NewNavigationHistory(0)
	var canceled atomic.Int64
	views := map[int]*navTaskChildView{}
	viewFor := func(id int) *navTaskChildView {
		if v := views[id]; v != nil {
			return v
		}
		v := &navTaskChildView{id: id, canceled: &canceled}
		views[id] = v
		return v
	}

	intView := newView(func(_ *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			NavigationStack("stack", nav, func(_ *Cx, route int) NavigationPage {
				return NavigationPage{
					Title:   fmt.Sprintf("Page %d", route),
					Content: Embed(viewFor(route)),
				}
			}).HeaderMode(NavigationHeaderAuto).AnimateTransitions(false).Grow(1),
		)
	})
	h := NewHeadless(intView, HeadlessOptions{Width: 320, Height: 240})
	defer h.Close()

	baseStates := len(h.w.states)
	baseViews := len(h.w.views)
	ns := h.w.states["root/stack"].comp.(*navStackState)
	basePages := len(ns.pages)

	const iterations = 1000
	for i := 1; i <= iterations; i++ {
		h.Run(func(*App) { nav.Push(i) })
		h.Run(func(*App) { nav.Pop() })
		delete(views, i)
	}

	if got := len(h.w.states); got != baseStates {
		t.Fatalf("after %d Push+Pop cycles: len(states) = %d, want %d (leak %+d)", iterations, got, baseStates, got-baseStates)
	}
	if got := len(h.w.views); got != baseViews {
		t.Fatalf("after %d Push+Pop cycles: len(views) = %d, want %d (leak %+d)", iterations, got, baseViews, got-baseViews)
	}
	if got := len(ns.pages); got != basePages {
		t.Fatalf("after %d Push+Pop cycles: len(ns.pages) = %d, want %d (leak %+d)", iterations, got, basePages, got-basePages)
	}

	// Wait briefly for canceled task goroutines to observe ctx.Done().
	deadline := time.Now().Add(2 * time.Second)
	for canceled.Load() < iterations && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := canceled.Load(); got != iterations {
		t.Fatalf("canceled child tasks = %d, want %d", got, iterations)
	}
	noErrors(t, h)
}

func BenchmarkNavigationStackPushPop(b *testing.B) {
	nav := NewNavigationHistory(0)
	v := newView(func(_ *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			NavigationStack("stack", nav, func(_ *Cx, route int) NavigationPage {
				return NavigationPage{
					Title: fmt.Sprintf("Page %d", route),
					Content: Div().ID("body").Column().Gap(4).Child(
						Text(fmt.Sprintf("Content %d", route)).ID("txt"),
						Button("next", "Next"),
					),
				}
			}).AnimateTransitions(false).Grow(1),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()

	// Warm up.
	h.Run(func(*App) { nav.Push(1) })
	h.Run(func(*App) { nav.Pop() })

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		h.Run(func(*App) { nav.Push(i + 2) })
		h.Run(func(*App) { nav.Pop() })
	}
}

func BenchmarkNavigationStackFrame(b *testing.B) {
	nav := NewNavigationHistory(0)
	nav.Push(1)
	nav.Push(2)
	tick := 0
	v := newView(func(_ *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			NavigationStack("stack", nav, func(_ *Cx, route int) NavigationPage {
				return NavigationPage{
					Title: fmt.Sprintf("Page %d", route),
					Content: Div().ID("body").Column().Gap(4).Child(
						Text(fmt.Sprintf("Content %d tick %d", route, tick)).ID("txt"),
						Button("next", "Next"),
					),
				}
			}).AnimateTransitions(false).Grow(1),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()

	// Warm up kept ancestors.
	h.do(func() {
		tick++
		h.w.invalidate(v)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		h.do(func() {
			tick++
			h.w.invalidate(v)
		})
	}
}

type rebindNavStackView struct {
	Observed
	nav        Value[*NavigationHistory[string]]
	draftA     Value[string]
	draftB     Value[string]
	onNavigate func(*Cx, string)
}

func (v *rebindNavStackView) Render(cx *Cx) Element {
	curNav := v.nav.Get(cx)
	return Div().ID("root").Column().SizeFull().Child(
		NavigationStack("stack", curNav, func(cx *Cx, route string) NavigationPage {
			draftVal := &v.draftA
			if strings.HasPrefix(route, "B") {
				draftVal = &v.draftB
			}
			sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
			for i := range 20 {
				sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("%s-%d", route, i))))
			}
			return NavigationPage{
				Title: route,
				Content: Div().Column().Gap(4).Child(
					TextField("draft", draftVal.Get(cx)).OnChange(func(_ *Cx, s string) { draftVal.Set(s) }).Width(180),
					sc,
				),
			}
		}).AnimateTransitions(false).OnNavigate(v.onNavigate).Grow(1),
	)
}

func TestNavigationStackControllerRebindIsolation(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		navA := NewNavigationHistory("A1")
		navB := NewNavigationHistory("B1")
		if navA.CurrentID() != 1 || navB.CurrentID() != 1 {
			t.Fatalf("expected both controllers to start at entryID 1, got A=%d B=%d", navA.CurrentID(), navB.CurrentID())
		}
		var navigated []string
		v := &rebindNavStackView{
			onNavigate: func(_ *Cx, route string) {
				navigated = append(navigated, route)
			},
		}
		v.nav.Set(navA)
		v.draftA.Set("draft-A")
		v.draftB.Set("draft-B")
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify, verifyNotify: true})
		defer h.Close()

		// Mutate TextField draft + scroll offset on navA's p1 page.
		const aPage = "root/stack/p1"
		h.Focus(aPage + "/draft")
		must(t, h.Press("end"))
		h.Type(" edited")
		if txt, _, _ := h.FieldText(aPage + "/draft"); txt != "draft-A edited" {
			t.Fatalf("navA draft = %q, want %q", txt, "draft-A edited")
		}
		h.do(func() {
			h.w.state(aPage + "/sc").setScroll(Point{Y: 110})
			h.w.markDirty()
		})
		if got := h.w.states[aPage+"/sc"].scroll.Y; got != 110 {
			t.Fatalf("navA scroll = %v, want 110", got)
		}

		// Rebind the same stack ID to navB (also at entryID == 1).
		h.Run(func(*App) { v.nav.Set(navB) })
		const bPage = "root/stack/c1p1"
		if h.Find(bPage+"/draft") == nil {
			t.Fatalf("rebound page scope %s missing", bPage)
		}
		if h.Find(aPage+"/draft") != nil {
			t.Fatal("old controller scope remained visible after rebind")
		}
		if txt, _, _ := h.FieldText(bPage + "/draft"); txt != "draft-B" {
			t.Fatalf("rebound TextField leaked old draft: got %q, want %q", txt, "draft-B")
		}
		if got := h.w.states[bPage+"/sc"].scroll; got != (Point{}) {
			t.Fatalf("rebound scroll leaked old offset: got %+v, want zero", got)
		}
		if h.w.states[aPage+"/sc"] != nil || h.w.states[aPage+"/draft"] != nil {
			t.Fatal("old controller page elemStates were not reclaimed on rebind")
		}
		if got := h.Focused(); got != bPage+"/draft" {
			t.Fatalf("focus after rebind = %q, want %q", got, bPage+"/draft")
		}
		if len(navigated) != 1 || navigated[0] != "B1" {
			t.Fatalf("OnNavigate after rebind = %v, want [B1]", navigated)
		}

		// Push/Pop on navB stay under controllerGen 1; rebinding back to navA bumps to controllerGen 2.
		h.Run(func(*App) { navB.Push("B2") })
		if h.Find("root/stack/c1p2/draft") == nil {
			t.Fatal("expected pushed page under controllerGen 1 scope c1p2")
		}
		h.Run(func(*App) { navB.Pop() })
		if h.Find(bPage+"/draft") == nil {
			t.Fatal("Pop did not return to c1p1")
		}

		h.Run(func(*App) { v.nav.Set(navA) })
		const aPage2 = "root/stack/c2p1"
		if h.Find(aPage2+"/draft") == nil {
			t.Fatalf("second rebind scope %s missing", aPage2)
		}
		if h.w.states[bPage+"/sc"] != nil {
			t.Fatal("navB page elemState was not reclaimed on second rebind")
		}
		if len(navigated) != 4 || navigated[3] != "A1" {
			t.Fatalf("OnNavigate history = %v, want last A1 (len 4)", navigated)
		}
		noErrors(t, h)
	})
}

func TestNavigationStackUnmountScrollRestoreEdgeCases(t *testing.T) {
	t.Run("failed frame retry preserves scroll snapshot", func(t *testing.T) {
		nav := NewNavigationHistory("first")
		injectErr := false
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
				for i := range 20 {
					sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("%s-%d", route, i))))
				}
				if route == "first" && injectErr {
					sc.Child(Div().ID("invalid/slash"))
				}
				return NavigationPage{Content: sc}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()

		firstID := nav.CurrentID()
		firstScrollID := fmt.Sprintf("root/stack/p%d/sc", firstID)
		h.do(func() {
			h.w.state(firstScrollID).setScroll(Point{Y: 120})
			h.w.markDirty()
		})
		wantScroll := h.w.states[firstScrollID].scroll

		h.Run(func(*App) { nav.Push("second") })
		if h.w.states[firstScrollID] != nil {
			t.Fatal("expected first page to unmount")
		}
		ns := h.w.states["root/stack"].comp.(*navStackState)
		if !ns.pages[firstID].hasScroll {
			t.Fatal("expected scroll snapshot to be recorded on unmount")
		}

		// Return frame fails during build: snapshot must survive rollback.
		injectErr = true
		h.Run(func(*App) { nav.Pop() })
		if len(h.Errors()) == 0 {
			t.Fatal("expected injected build error on failed return frame")
		}
		if !ns.pages[firstID].hasScroll {
			t.Fatal("failed return frame cleared scroll snapshot before commit")
		}

		// Clear error condition and retry: scroll offset restores cleanly.
		injectErr = false
		h.do(func() { h.w.markDirty() })
		if got := h.w.states[firstScrollID].scroll; got != wantScroll {
			t.Fatalf("scroll after retry = %+v, want %+v", got, wantScroll)
		}
		if ns.pages[firstID].hasScroll {
			t.Fatal("scroll snapshot should clear after successful return commit")
		}
	})

	t.Run("virtualized List converges in single frame across relayout", func(t *testing.T) {
		nav := NewNavigationHistory("list")
		rows := make([]string, 100)
		for i := range rows {
			rows[i] = fmt.Sprintf("row-%d", i)
		}
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "list" {
					list := List("items", Slice(rows, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
						return Text(s).Height(24)
					}).RowHeight(24).Height(96).Width(200)
					return NavigationPage{Content: list}
				}
				return NavigationPage{Content: Text("Detail").ID("detail")}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		listPrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		listID := listPrefix + "/items"
		h.do(func() {
			h.w.state(listID).setScroll(Point{Y: 720})
			h.w.markDirty()
		})
		wantScroll := h.w.states[listID].scroll
		if wantScroll.Y < 700 {
			t.Fatalf("setup list scroll = %+v, want Y >= 700", wantScroll)
		}
		if h.Find(listID+"/row-30") == nil || h.Find(listID+"/row-0") != nil {
			t.Fatalf("expected virtual window around row-30 before Push (row-30=%v row-0=%v)",
				h.Find(listID+"/row-30") != nil, h.Find(listID+"/row-0") != nil)
		}

		h.Run(func(*App) { nav.Push("detail") })
		if h.w.states[listID] != nil {
			t.Fatal("expected virtualized List to unmount")
		}

		// Single Pop must converge offset and visible virtual rows within the same frame.
		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[listID].scroll; got != wantScroll {
			t.Fatalf("restored List scroll = %+v, want %+v", got, wantScroll)
		}
		if h.Find(listID+"/row-30") == nil || h.Find(listID+"/row-0") != nil {
			t.Fatalf("restored virtual window did not converge on Pop (row-30=%v row-0=%v)",
				h.Find(listID+"/row-30") != nil, h.Find(listID+"/row-0") != nil)
		}
		noErrors(t, h)
	})

	t.Run("StickToBottom scrolled away from bottom does not snap back", func(t *testing.T) {
		nav := NewNavigationHistory("log")
		itemCount := 30
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "log" {
					log := Div().ID("log").Height(100).Width(200).OverflowYScroll().StickToBottom().Column()
					for i := range itemCount {
						log.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("Line %d", i))))
					}
					return NavigationPage{Content: log}
				}
				return NavigationPage{Content: Text("Detail")}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		logID := fmt.Sprintf("root/stack/p%d/log", nav.CurrentID())
		initialBottom := h.w.states[logID].scroll.Y
		if initialBottom < 600 {
			t.Fatalf("StickToBottom did not start at bottom: Y=%v", initialBottom)
		}

		// Scroll away from bottom before pushing.
		h.do(func() {
			h.w.state(logID).setScroll(Point{Y: 180})
			h.w.markDirty()
		})
		if got := h.w.states[logID].scroll.Y; got != 180 {
			t.Fatalf("scrolled-away Y = %v, want 180", got)
		}

		h.Run(func(*App) { nav.Push("detail") })
		if h.w.states[logID] != nil {
			t.Fatal("expected StickToBottom container to unmount")
		}
		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[logID].scroll.Y; got != 180 {
			t.Fatalf("StickToBottom snapped back after unmount restore: got Y=%v, want 180", got)
		}

		// Control check: when at bottom before Push, returning still follows new bottom.
		h.do(func() {
			h.w.state(logID).setScroll(Point{Y: initialBottom})
			h.w.markDirty()
		})
		h.Run(func(*App) { nav.Push("detail") })
		itemCount = 35
		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[logID].scroll.Y; got <= initialBottom {
			t.Fatalf("StickToBottom at bottom failed to follow growth on return: got %v, prev bottom %v", got, initialBottom)
		}
		noErrors(t, h)
	})

	t.Run("explicit cx.ScrollTo wins over unmount snapshot", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		var homeScrollID string
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "home" {
					sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
					for i := range 20 {
						sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("Home %d", i))))
					}
					return NavigationPage{Content: sc}
				}
				return NavigationPage{
					Content: Button("back-top", "Back To 40").OnClick(func(cx *Cx) {
						nav.Pop()
						cx.ScrollTo(homeScrollID, 40, ScrollOptions{})
					}),
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		homeScrollID = fmt.Sprintf("root/stack/p%d/sc", nav.CurrentID())
		h.do(func() {
			h.w.state(homeScrollID).setScroll(Point{Y: 160})
			h.w.markDirty()
		})
		if got := h.w.states[homeScrollID].scroll.Y; got != 160 {
			t.Fatalf("setup scroll = %v, want 160", got)
		}

		h.Run(func(*App) { nav.Push("detail") })
		detailBtn := fmt.Sprintf("root/stack/p%d/back-top", nav.CurrentID())
		must(t, h.Click(detailBtn))

		if got := h.w.states[homeScrollID].scroll.Y; got != 40 {
			t.Fatalf("explicit cx.ScrollTo overridden by snapshot: got Y=%v, want 40", got)
		}
		noErrors(t, h)
	})

	t.Run("structural change removing old scroller leaves no orphan elemState", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		renamed := false
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionUnmount,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "home" {
					id := "sc-old"
					if renamed {
						id = "sc-new"
					}
					sc := Div().ID(id).Height(80).Width(200).OverflowYScroll().Column()
					for i := range 20 {
						sc.Child(Div().Height(24).Shrink(0).Child(Text(fmt.Sprintf("Row %d", i))))
					}
					return NavigationPage{Content: sc}
				}
				return NavigationPage{Content: Text("Detail")}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		homeID := nav.CurrentID()
		oldScrollID := fmt.Sprintf("root/stack/p%d/sc-old", homeID)
		newScrollID := fmt.Sprintf("root/stack/p%d/sc-new", homeID)
		h.do(func() {
			h.w.state(oldScrollID).setScroll(Point{Y: 120})
			h.w.markDirty()
		})

		h.Run(func(*App) { nav.Push("detail") })
		renamed = true
		h.Run(func(*App) { nav.Pop() })

		if h.w.states[oldScrollID] != nil {
			t.Fatalf("orphan elemState created or leaked for removed scroller %s", oldScrollID)
		}
		if h.w.states[newScrollID] == nil || h.w.states[newScrollID].scroll.Y != 0 {
			t.Fatalf("new scroller state = %+v, want present with Y=0", h.w.states[newScrollID])
		}
		ns := h.w.states["root/stack"].comp.(*navStackState)
		if ns.pages[homeID].hasScroll {
			t.Fatal("stale scroll snapshot remained armed after return")
		}
		noErrors(t, h)
	})
}

func TestNavigationStackHiddenAncestorPopupsDoNotEscape(t *testing.T) {
	cases := []string{"Dialog", "Popover", "Sheet", "Select", "Combobox", "Tooltip"}
	for _, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			nav := NewNavigationHistory("home")
			var trig Ref
			comboVal := ""
			selKey := "Alpha"
			dismisses := 0
			nextClicks := 0
			v := &navStackObservedView{
				nav:        nav,
				retention:  NavigationRetentionKeepStack,
				headerMode: NavigationHeaderNever,
				animate:    false,
				renderPage: func(_ *Cx, route string) NavigationPage {
					if route == "next" {
						return NavigationPage{
							Content: Button("next-btn", "Next Action").OnClick(func(*Cx) { nextClicks++ }),
						}
					}
					switch kind {
					case "Dialog":
						return NavigationPage{
							Content: Div().Column().Child(
								Text("Home"),
								Dialog("dlg").Title("Hidden Dialog").OnDismiss(func(*Cx) { dismisses++ }).Confirm("OK", nil),
							),
						}
					case "Popover":
						return NavigationPage{
							Content: Div().Column().Child(
								Button("trig", "Open").Ref(&trig),
								Popover("pop").Trigger(&trig).Label("Hidden Popover").
									OnDismiss(func(*Cx) { dismisses++ }).
									Content(Text("Pop Body").ID("pop-body")),
							),
						}
					case "Sheet":
						return NavigationPage{
							Content: Div().Column().Child(
								Text("Home"),
								Sheet("sh").Open(true).Title("Hidden Sheet").
									OnDismiss(func(*Cx) { dismisses++ }).
									Child(Text("Sheet Body").ID("sheet-body")),
							),
						}
					case "Select":
						return NavigationPage{
							Content: SelectStrings("sel", []string{"Alpha", "Beta"}).
								SelectedKey(selKey).
								OnSelect(func(_ *Cx, key string, _ string) { selKey = key }).Width(160),
						}
					case "Combobox":
						return NavigationPage{
							Content: Combobox("combo", comboVal, []string{"Alpha", "Beta"}).
								OnChange(func(_ *Cx, s string) { comboVal = s }).Width(160),
						}
					default: // Tooltip
						return NavigationPage{
							Content: Button("tip-btn", "Hover Me").Tooltip("Hidden Tip").Width(120).Height(32),
						}
					}
				},
			}
			h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 260, ManualClock: true, verifyIncremental: true})
			defer h.Close()

			homePrefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
			switch kind {
			case "Select":
				must(t, h.Click(homePrefix+"/sel"))
				h.Advance(defaultDurationFast)
			case "Combobox":
				h.Focus(homePrefix + "/combo")
				must(t, h.Press("down"))
			case "Tooltip":
				must(t, h.Hover(homePrefix+"/tip-btn"))
				h.Advance(tooltipDelay + defaultDurationFast)
			}

			// Anti-false-green: verify the popup layer actually mounted before Push.
			if got := len(h.w.presented.root.children); got <= 1 {
				t.Fatalf("%s layer did not open before Push (root children = %d)", kind, got)
			}

			// Push a new page while keeping the ancestor mounted with Hidden(true).
			h.Run(func(*App) { nav.Push("next") })
			if got := len(h.w.presented.root.children); got != 1 {
				t.Fatalf("%s layer escaped from hidden ancestor page (root children = %d, want 1)", kind, got)
			}
			nextBtnID := fmt.Sprintf("root/stack/p%d/next-btn", nav.CurrentID())
			must(t, h.Click(nextBtnID))
			if nextClicks != 1 {
				t.Fatalf("%s blocked clicks on active page: clicks=%d", kind, nextClicks)
			}
			dismissesBeforeEsc := dismisses
			must(t, h.Press("escape"))
			if dismisses != dismissesBeforeEsc {
				t.Fatalf("Escape dismissed hidden ancestor %s (%d -> %d)", kind, dismissesBeforeEsc, dismisses)
			}
			if kind == "Tooltip" && h.w.presented.byID.get(homePrefix+"/tip-btn//tooltip") != nil {
				t.Fatal("hidden ancestor tooltip node still present after Push")
			}
			noErrors(t, h)
		})
	}
}

func TestNavigationStackPopupShortcutMatrix(t *testing.T) {
	backShortcut, fwdShortcut := "alt-left", "alt-right"
	if runtime.GOOS == "darwin" {
		backShortcut, fwdShortcut = "mod-[", "mod-]"
	}

	makeHistoryAtMiddle := func() *NavigationHistory[string] {
		nav := NewNavigationHistory("home")
		nav.Push("page1")
		nav.Push("page2")
		nav.Back() // at page1 with both back (home) and forward (page2)
		return nav
	}

	t.Run("Combobox open blocks shortcuts", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		val := ""
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "page1" {
					return NavigationPage{
						Content: Combobox("combo", val, []string{"Alpha", "Beta"}).
							OnChange(func(_ *Cx, s string) { val = s }).Width(160),
					}
				}
				return NavigationPage{Content: Button("btn", route)}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		comboID := fmt.Sprintf("root/stack/p%d/combo", nav.CurrentID())
		h.Focus(comboID)
		must(t, h.Press("down"))
		if len(h.w.presented.root.children) <= 1 || h.Find(comboID+"/suggestions") == nil {
			t.Fatal("Combobox suggestions layer did not open")
		}
		must(t, h.Press(backShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("back shortcut bypassed open Combobox: cur=%q", nav.Current())
		}
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("forward shortcut bypassed open Combobox: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})

	t.Run("Select open blocks shortcuts", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		sel := "One"
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "page1" {
					return NavigationPage{
						Content: SelectStrings("sel", []string{"One", "Two"}).
							SelectedKey(sel).
							OnSelect(func(_ *Cx, key string, _ string) { sel = key }).Width(160),
					}
				}
				return NavigationPage{Content: Button("btn", route)}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		selID := fmt.Sprintf("root/stack/p%d/sel", nav.CurrentID())
		must(t, h.Click(selID))
		if len(h.w.presented.root.children) <= 1 || h.Find(selID+"/options") == nil {
			t.Fatal("Select options layer did not open")
		}
		must(t, h.Press(backShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("back shortcut bypassed open Select: cur=%q", nav.Current())
		}
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("forward shortcut bypassed open Select: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})

	t.Run("Popover open blocks shortcuts", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		var trig Ref
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "page1" {
					return NavigationPage{
						Content: Div().Column().Child(
							Button("main", "Main").Ref(&trig),
							Popover("pop").Trigger(&trig).Label("Menu").
								OnDismiss(func(*Cx) {}).
								Content(Button("pop-btn", "Inside")),
						),
					}
				}
				return NavigationPage{Content: Button("btn", route)}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		if len(h.w.presented.root.children) <= 1 {
			t.Fatal("Popover layer did not open")
		}
		page1Prefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())
		for _, target := range []string{page1Prefix + "/pop/pop-btn", page1Prefix + "/main"} {
			h.Focus(target)
			must(t, h.Press(backShortcut))
			if nav.Current() != "page1" {
				t.Fatalf("back shortcut bypassed open Popover (focus=%s): cur=%q", target, nav.Current())
			}
			must(t, h.Press(fwdShortcut))
			if nav.Current() != "page1" {
				t.Fatalf("forward shortcut bypassed open Popover (focus=%s): cur=%q", target, nav.Current())
			}
		}
		noErrors(t, h)
	})

	t.Run("hovered Tooltip does not block shortcuts", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				return NavigationPage{
					Content: Button("tip-btn", route).Tooltip("Helpful tip").Width(120).Height(32),
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		p1Btn := fmt.Sprintf("root/stack/p%d/tip-btn", nav.CurrentID())
		h.Focus(p1Btn)
		must(t, h.Hover(p1Btn))
		h.Advance(tooltipDelay + defaultDurationFast)
		if len(h.w.presented.root.children) <= 1 || h.w.presented.byID.get(p1Btn+"//tooltip") == nil {
			t.Fatal("Tooltip layer did not appear")
		}

		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page2" {
			t.Fatalf("Tooltip blocked forward shortcut: cur=%q", nav.Current())
		}
		h.Run(func(*App) { nav.Back() })
		h.Focus(p1Btn)
		must(t, h.Hover(p1Btn))
		h.Advance(tooltipDelay + defaultDurationFast)
		if h.w.presented.byID.get(p1Btn+"//tooltip") == nil {
			t.Fatal("Tooltip did not reappear before back shortcut")
		}
		must(t, h.Press(backShortcut))
		if nav.Current() != "home" {
			t.Fatalf("Tooltip blocked back shortcut: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})

	t.Run("non-modal Sheet blocks inside sheet and allows on main page", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "page1" {
					return NavigationPage{
						Content: Div().Column().Child(
							Button("main-btn", "Main"),
							Sheet("inspector").Edge(SheetEdgeEnd).Modal(false).Open(true).Title("Inspector").
								Child(Button("sheet-btn", "Sheet Action")),
						),
					}
				}
				return NavigationPage{Content: Button("btn", route)}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 240, verifyIncremental: true})
		defer h.Close()

		if len(h.w.presented.root.children) <= 1 {
			t.Fatal("non-modal Sheet layer did not open")
		}
		p1Prefix := fmt.Sprintf("root/stack/p%d", nav.CurrentID())

		// Focus inside non-modal Sheet: shortcuts blocked.
		sheetBtnID := p1Prefix + "/inspector/body/sheet-btn"
		h.Focus(sheetBtnID)
		if got := h.Focused(); got != sheetBtnID {
			t.Fatalf("failed to focus button inside non-modal Sheet: got %q, want %q", got, sheetBtnID)
		}
		must(t, h.Press(backShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("back shortcut fired while focused inside non-modal Sheet: cur=%q", nav.Current())
		}
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("forward shortcut fired while focused inside non-modal Sheet: cur=%q", nav.Current())
		}

		// Focus on main page while persistent non-modal Sheet is open: shortcuts work.
		mainBtnID := p1Prefix + "/main-btn"
		h.Focus(mainBtnID)
		if got := h.Focused(); got != mainBtnID {
			t.Fatalf("failed to focus main page button: got %q, want %q", got, mainBtnID)
		}
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page2" {
			t.Fatalf("persistent non-modal Sheet blocked forward shortcut from main page: cur=%q", nav.Current())
		}
		h.Run(func(*App) { nav.Back() })
		h.Focus(mainBtnID)
		must(t, h.Press(backShortcut))
		if nav.Current() != "home" {
			t.Fatalf("persistent non-modal Sheet blocked back shortcut from main page: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})

	t.Run("NavigationStack embedded inside Sheet handles shortcuts", func(t *testing.T) {
		nav := makeHistoryAtMiddle()
		v := newView(func(_ *Cx) Element {
			return Div().ID("root").SizeFull().Child(
				Text("Host"),
				Sheet("drawer").Edge(SheetEdgeEnd).Open(true).Title("Drawer").Child(
					NavigationStack("inner", nav, func(_ *Cx, route string) NavigationPage {
						return NavigationPage{Content: Button("btn", route)}
					}).HeaderMode(NavigationHeaderNever).AnimateTransitions(false).Grow(1),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 280, verifyIncremental: true})
		defer h.Close()

		// Anti-false-green: verify stackRoot is genuinely inside a Sheet layer.
		const innerStackID = "root/drawer/body/inner"
		stackRoot := h.w.presented.byID.get(innerStackID)
		if stackRoot == nil || len(h.w.presented.root.children) <= 1 || !h.w.presented.contains(h.w.presented.root.children[1], stackRoot) {
			t.Fatalf("expected inner stack inside Sheet layer (root=%v layers=%d)", stackRoot != nil, len(h.w.presented.root.children)-1)
		}

		p1Btn := fmt.Sprintf("%s/p%d/btn", innerStackID, nav.CurrentID())
		h.Focus(p1Btn)
		if got := h.Focused(); got != p1Btn {
			t.Fatalf("failed to focus embedded stack button: got %q, want %q", got, p1Btn)
		}
		must(t, h.Press(fwdShortcut))
		if nav.Current() != "page2" {
			t.Fatalf("Sheet ancestor wrongly blocked embedded stack forward shortcut: cur=%q", nav.Current())
		}
		h.Focus(fmt.Sprintf("%s/p%d/btn", innerStackID, nav.CurrentID()))
		must(t, h.Press(backShortcut))
		if nav.Current() != "page1" {
			t.Fatalf("Sheet ancestor wrongly blocked embedded stack back shortcut: cur=%q", nav.Current())
		}
		must(t, h.Press(backShortcut))
		if nav.Current() != "home" {
			t.Fatalf("second back shortcut inside Sheet failed: cur=%q", nav.Current())
		}
		noErrors(t, h)
	})
}

func TestNavigationStackNestedAndSystemBackEdgeCases(t *testing.T) {
	backShortcut := "alt-left"
	if runtime.GOOS == "darwin" {
		backShortcut = "mod-["
	}

	outerNav := NewNavigationHistory("outer-root")
	outerNav.Push("outer-host")
	innerNav := NewNavigationHistory("inner-root")
	innerNav.Push("inner-locked")

	innerCanPop := false
	showOutside := false
	var outsideRef Ref
	var innerOnSystemBack func(*Cx) bool

	v := newView(func(_ *Cx) Element {
		root := Div().ID("root").Column().SizeFull()
		if showOutside {
			root.Child(Button("outside", "Outside").Ref(&outsideRef))
		}
		return root.Child(
			NavigationStack("outer", outerNav, func(_ *Cx, outerRoute string) NavigationPage {
				if outerRoute == "outer-root" {
					return NavigationPage{
						Title:   "Outer Root",
						Content: Button("outer-btn", "Outer"),
					}
				}
				return NavigationPage{
					Title: "Outer Host",
					Content: NavigationStack("inner", innerNav, func(_ *Cx, innerRoute string) NavigationPage {
						page := NavigationPage{
							Title: innerRoute,
							Content: Div().Column().Child(
								Button("inner-btn", innerRoute),
								Button("focus-out", "Focus Out").OnClick(func(cx *Cx) {
									showOutside = true
									innerNav.Push("after-focus-out")
									outsideRef.Focus(cx)
								}),
							),
						}
						if innerRoute == "inner-locked" {
							page.CanPop = new(innerCanPop)
						}
						return page
					}).HeaderMode(NavigationHeaderAuto).AnimateTransitions(false).PopOnEscape(true).
						OnSystemBack(func(cx *Cx) bool {
							if innerOnSystemBack != nil {
								return innerOnSystemBack(cx)
							}
							return false
						}).Grow(1),
				}
			}).HeaderMode(NavigationHeaderAuto).AnimateTransitions(false).PopOnEscape(true).Grow(1),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, verifyIncremental: true})
	defer h.Close()

	outerHostPrefix := fmt.Sprintf("root/outer/p%d", outerNav.CurrentID())
	innerStackID := outerHostPrefix + "/inner"
	lockedBtnID := fmt.Sprintf("%s/p%d/inner-btn", innerStackID, innerNav.CurrentID())

	// 1. Non-root inner page with CanPop=false blocks back shortcut and Escape without leaking to outer stack.
	must(t, h.Click(lockedBtnID))
	if h.w.focusVisible {
		t.Fatal("mouse click unexpectedly enabled focusVisible")
	}
	must(t, h.Press(backShortcut))
	if innerNav.Current() != "inner-locked" || outerNav.Current() != "outer-host" {
		t.Fatalf("CanPop=false leaked to outer stack: inner=%q outer=%q", innerNav.Current(), outerNav.Current())
	}
	must(t, h.Press("escape"))
	if innerNav.Current() != "inner-locked" || outerNav.Current() != "outer-host" {
		t.Fatalf("Escape on CanPop=false leaked to outer stack: inner=%q outer=%q", innerNav.Current(), outerNav.Current())
	}

	// 2. Rejected CanPop=false shortcut must not pollute lastNavByKey for a subsequent mouse click back.
	innerNS := h.w.states[innerStackID].comp.(*navStackState)
	if innerNS.lastNavByKey {
		t.Fatal("rejected CanPop=false back shortcut polluted lastNavByKey")
	}
	innerCanPop = true
	h.do(func() { h.w.invalidate(v) })
	must(t, h.Click(innerStackID+"/header/back"))
	if innerNav.Current() != "inner-root" {
		t.Fatalf("clicking header back after unlocking did not pop: inner=%q", innerNav.Current())
	}
	if h.w.focusVisible {
		t.Fatal("mouse click back inherited stale focusVisible from rejected keyboard shortcut")
	}

	// 3. Inner stack at root bubbles back shortcut up to outer stack.
	innerRootBtn := fmt.Sprintf("%s/p%d/inner-btn", innerStackID, innerNav.CurrentID())
	h.Focus(innerRootBtn)
	must(t, h.Press(backShortcut))
	if innerNav.Current() != "inner-root" || outerNav.Current() != "outer-root" {
		t.Fatalf("inner root back did not bubble to outer stack: inner=%q outer=%q", innerNav.Current(), outerNav.Current())
	}

	// 4. OnSystemBack returning false after mutating history itself (Back) must not double-Pop or bubble to outer.
	h.Run(func(*App) {
		outerNav.Push("outer-host")
		innerNav.Push("step1")
		innerNav.Push("step2")
	})
	outerHost2Prefix := fmt.Sprintf("root/outer/p%d", outerNav.CurrentID())
	innerStack2ID := outerHost2Prefix + "/inner"
	innerOnSystemBack = func(*Cx) bool {
		innerNav.Back()
		return false
	}
	h.Focus(fmt.Sprintf("%s/p%d/inner-btn", innerStack2ID, innerNav.CurrentID()))
	must(t, h.Press(backShortcut))
	if innerNav.Current() != "step1" || !innerNav.CanGoForward() || outerNav.Current() != "outer-host" {
		t.Fatalf("self-mutating OnSystemBack double-popped or bubbled: inner=%q canFwd=%v outer=%q",
			innerNav.Current(), innerNav.CanGoForward(), outerNav.Current())
	}
	innerOnSystemBack = nil

	// 5. Explicit Ref.Focus to a newly mounted target outside the stack during transition is preserved.
	if h.Find("root/outside") != nil {
		t.Fatal("root/outside should not exist before transition")
	}
	focusOutBtn := fmt.Sprintf("%s/p%d/focus-out", innerStack2ID, innerNav.CurrentID())
	must(t, h.Click(focusOutBtn))
	if got := h.Focused(); got != "root/outside" {
		t.Fatalf("explicit ref focus outside stack was overridden: got %q, want root/outside", got)
	}
	noErrors(t, h)

	// 6. OnSystemBack closing the window while returning false must not Pop or bubble to outer stack.
	t.Run("OnSystemBack closing window stops default Pop and bubbling", func(t *testing.T) {
		cOuter := NewNavigationHistory("outer-root")
		cOuter.Push("outer-host")
		cInner := NewNavigationHistory("inner-root")
		cInner.Push("inner-leaf")
		cv := newView(func(_ *Cx) Element {
			return Div().ID("root").SizeFull().Child(
				NavigationStack("outer", cOuter, func(_ *Cx, route string) NavigationPage {
					if route == "outer-root" {
						return NavigationPage{Content: Button("outer-btn", "Outer")}
					}
					return NavigationPage{
						Content: NavigationStack("inner", cInner, func(_ *Cx, innerRoute string) NavigationPage {
							return NavigationPage{Content: Button("inner-btn", innerRoute)}
						}).HeaderMode(NavigationHeaderNever).AnimateTransitions(false).
							OnSystemBack(func(cx *Cx) bool {
								cx.Window().Close()
								return false
							}).Grow(1),
					}
				}).HeaderMode(NavigationHeaderNever).AnimateTransitions(false).Grow(1),
			)
		})
		ch := NewHeadless(cv, HeadlessOptions{Width: 360, Height: 240})
		defer ch.Close()

		cInnerStackID := fmt.Sprintf("root/outer/p%d/inner", cOuter.CurrentID())
		ch.Focus(fmt.Sprintf("%s/p%d/inner-btn", cInnerStackID, cInner.CurrentID()))
		must(t, ch.Press(backShortcut))

		if !ch.w.closed {
			t.Fatal("expected OnSystemBack to close window")
		}
		if cInner.Current() != "inner-leaf" || cOuter.Current() != "outer-host" {
			t.Fatalf("closing window inside OnSystemBack still popped or bubbled: inner=%q outer=%q",
				cInner.Current(), cOuter.Current())
		}
		if ns := ch.w.states[cInnerStackID].comp.(*navStackState); ns.lastNavByKey {
			t.Fatal("closing window inside OnSystemBack set lastNavByKey")
		}
	})
}

func TestNavigationStackDynamicAncestorUpdatesAndMidFlightDisable(t *testing.T) {
	t.Run("kept ancestor Title update reflects in header back same frame", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		homeTitle := "Inbox (1)"
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionKeepStack,
			headerMode: NavigationHeaderAuto,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "home" {
					return NavigationPage{Title: homeTitle, Content: Text("Home")}
				}
				return NavigationPage{Title: "Message", Content: Text("Detail")}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		backVisibleText := func() string {
			t.Helper()
			back := h.w.presented.byID.get("root/stack/header/back")
			if back == nil || len(back.children) < 2 {
				t.Fatalf("unexpected header/back node: %+v", back)
			}
			return back.children[1].text
		}

		h.Run(func(*App) { nav.Push("detail") })
		if got := backVisibleText(); got != "Inbox (1)" {
			t.Fatalf("initial header/back text = %q, want %q", got, "Inbox (1)")
		}

		// Update ancestor title and re-render a single frame: header/back must update with 0-frame lag.
		homeTitle = "Inbox (5)"
		h.do(func() { h.w.invalidate(v) })
		if got := backVisibleText(); got != "Inbox (5)" {
			t.Fatalf("same-frame header/back text = %q, want %q", got, "Inbox (5)")
		}
		noErrors(t, h)
	})

	t.Run("kept ancestor toggled to KeepAlive false unmounts same frame and preserves scroll", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		dropHome := false
		v := &navStackObservedView{
			nav:        nav,
			retention:  NavigationRetentionKeepStack,
			headerMode: NavigationHeaderNever,
			animate:    false,
			renderPage: func(_ *Cx, route string) NavigationPage {
				if route == "home" {
					sc := Div().ID("sc").Height(80).Width(200).OverflowYScroll().Column()
					for i := range 20 {
						sc.Child(Button(fmt.Sprintf("btn-%d", i), fmt.Sprintf("Row %d", i)).Height(24))
					}
					page := NavigationPage{Title: "Home", Content: sc}
					if dropHome {
						page.KeepAlive = new(false)
					}
					return page
				}
				return NavigationPage{Title: "Detail", Content: Text("Detail")}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
		defer h.Close()

		homeID := nav.CurrentID()
		homePageID := fmt.Sprintf("root/stack/p%d", homeID)
		homeScrollID := homePageID + "/sc"
		// btn-5 sits at [120, 144], fully inside the [104, 184] scroll viewport,
		// so focus restoration does not need to adjust the restored scroll offset.
		homeBtnID := homeScrollID + "/btn-5"
		h.Focus(homeBtnID)
		h.do(func() {
			h.w.state(homeScrollID).setScroll(Point{Y: 104})
			h.w.markDirty()
		})
		wantScroll := h.w.states[homeScrollID].scroll

		h.Run(func(*App) { nav.Push("detail") })
		if h.w.presented.byID.get(homePageID) == nil || h.w.states[homeScrollID] == nil {
			t.Fatal("expected home ancestor to stay mounted under KeepStack before toggle")
		}

		// Toggle KeepAlive=false on the hidden ancestor: must unmount in the same frame and snapshot scroll.
		dropHome = true
		h.do(func() { h.w.invalidate(v) })
		if h.w.presented.byID.get(homePageID) != nil {
			t.Fatal("ancestor toggled to KeepAlive=false stayed mounted in viewport")
		}
		if h.w.states[homeScrollID] != nil {
			t.Fatal("ancestor toggled to KeepAlive=false leaked elemState")
		}

		// Returning restores both focus and snapshotted scroll offset.
		h.Run(func(*App) { nav.Pop() })
		if got := h.w.states[homeScrollID].scroll; got != wantScroll {
			t.Fatalf("restored scroll after dynamic KeepAlive=false = %+v, want %+v", got, wantScroll)
		}
		if got := h.Focused(); got != homeBtnID {
			t.Fatalf("restored focus after dynamic KeepAlive=false = %q, want %q", got, homeBtnID)
		}
		noErrors(t, h)
	})

	t.Run("disabling AnimateTransitions mid-flight clears active exit ghosts", func(t *testing.T) {
		nav := NewNavigationHistory("home")
		v := &navStackObservedView{
			nav:        nav,
			headerMode: NavigationHeaderNever,
			animate:    true,
			renderPage: func(_ *Cx, route string) NavigationPage {
				return NavigationPage{
					Content: Div().SizeFull().Background(RGB(0xeeeeee)).Child(Text(route).ID("lbl")),
				}
			},
		}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		setTestMotionMode(h, platform.MotionFull)

		h.Run(func(*App) { nav.Push("detail") })
		if got := len(h.w.presented.exitGhosts()); got != 1 || !h.w.presented.animating {
			t.Fatalf("expected active exit ghost on Push: ghosts=%d animating=%v", got, h.w.presented.animating)
		}

		// Advance into mid-flight and confirm ghost is still flying.
		h.Advance(60 * time.Millisecond)
		if got := len(h.w.presented.exitGhosts()); got != 1 || !h.w.presented.animating {
			t.Fatalf("expected exit ghost mid-flight at 60ms: ghosts=%d animating=%v", got, h.w.presented.animating)
		}

		// Disable transitions mid-flight without changing route: ghost must disappear immediately.
		v.animate = false
		h.do(func() { h.w.invalidate(v) })
		if got := len(h.w.presented.exitGhosts()); got != 0 {
			t.Fatalf("exit ghosts survived AnimateTransitions(false) mid-flight: got %d, want 0", got)
		}
		if h.w.presented.animating {
			t.Fatal("stack remained animating after AnimateTransitions(false) mid-flight")
		}
		noErrors(t, h)
	})
}
