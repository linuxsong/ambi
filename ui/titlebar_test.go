package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type standardTitleBarProbe struct {
	headlessTitleBar
	height float32
}

func (p *standardTitleBarProbe) StandardTitleBarHeight() float32 { return p.height }

func TestClientDrawnStandardTitleBar(t *testing.T) {
	var area TitleBarArea
	var size Size
	v := newView(func(cx *Cx) Element {
		area, size = cx.TitleBarArea(), cx.WindowSize()
		return Div().ID("body").SizeFull().MovesWindow().Child(WindowControlsRight())
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, TitleBar: TitleBarOverlay,
		PlaceWindowControls: true, verifyIncremental: true})
	defer h.Close()
	const height = platform.LinuxTitleBarStandardHeight
	p := &standardTitleBarProbe{height: height, headlessTitleBar: headlessTitleBar{
		controlStyle: platform.WindowControlStyleGNOME, mirrorDirection: true,
		left:  []platform.WindowControl{platform.WindowControlMinimize},
		right: []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose},
	}}
	h.do(func() {
		h.Window().SetTitle("Settings")
		h.w.setTitleBar(p)
	})
	if area != (TitleBarArea{}) || size != (Size{360, 200 - height}) {
		t.Fatalf("content size %+v, overlay area %+v", size, area)
	}
	f := h.w.presented
	if n := f.byID.get("body"); n == nil || n.bounds != (Rect{0, height, 360, 200 - height}) {
		t.Fatalf("content did not start below the standard title bar: %+v", n)
	}
	bar := f.byID.get("window-controls/title-bar")
	wantWidth := p.controlStyle.ButtonWidth()
	if bar == nil || bar.style.padding[3] != wantWidth+12 || bar.style.padding[1] != 2*wantWidth+12 {
		t.Fatalf("title bar did not reserve the GNOME button widths: %+v", bar)
	}
	label := bar.children[0]
	if center := label.bounds.X + label.bounds.Width/2; label.ts.weight != Bold || absDiff(center, 180) > 0.5 {
		t.Fatalf("title weight %d at x=%g, want bold centered at x=180", label.ts.weight, center)
	}
	checkWindowRegionAndPress(t, h, "caption", Point{75, 16}, platform.WindowRegionMove, "")
	checkWindowRegionAndPress(t, h, "application MovesWindow", Point{40, 80}, platform.WindowRegionClient, "")
	h.do(func() { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	f = h.w.presented
	const closeID = "window-controls/window-controls-left/close"
	const maximizeID = "window-controls/window-controls-left/maximize"
	if maximize, close := f.byID.get(maximizeID), f.byID.get(closeID); maximize == nil || close == nil ||
		close.bounds.X != 0 || maximize.bounds.X != wantWidth {
		t.Fatal("client title bar controls did not swap sides and mirror their order in RTL")
	}
	checkWindowRegionAndPress(t, h, "close", Point{10, 16}, platform.WindowRegionClose, closeID)
	if n := f.sem.Find(closeID); n == nil || n.Label != "Close" || n.Role != string(RoleButton) {
		t.Errorf("missing semantic close button: %+v", n)
	}
	if n := f.byID.get("body/window-controls-right"); n != nil {
		t.Error("overlay control placeholder was built inside the content")
	}
	// Server-side decor can be negotiated after the first configure.
	h.do(func() {
		p.height, p.left, p.right = 0, nil, nil
		(*platformHandler)(h.w).TitleBarChanged()
		if (*platformHandler)(h.w).WindowRegionAt(10, 16) != platform.WindowRegionClose {
			t.Error("pending configure changed hit testing before the rebuilt frame")
		}
	})
	if size != (Size{360, 200}) || h.w.presented.byID.get(closeID) != nil {
		t.Error("server decoration did not remove the client title bar and restore the content size")
	}
	noErrors(t, h)
}

func TestWindowControlsFollowWindowDirection(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	const automatic = LayoutDirectionAutomatic
	const width, height, slot = 400, 32, platform.WindowsCaptionButtonWidth
	const inset = 3 * slot
	controls := []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose}
	// Read just the area here. Render must be invalidated even when it did
	// not subscribe to the window's direction.
	reader := newView(func(cx *Cx) Element {
		area := cx.TitleBarArea()
		return Div().ID("content").Row().PaddingLeft(area.LeftInset).PaddingRight(area.RightInset).
			Child(Div().ID("start").Size(20))
	})
	h := NewHeadless(reader, HeadlessOptions{
		Width: width, Height: 200, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: height, RightInset: inset},
		titleBar:     &headlessTitleBar{right: controls, mirrorDirection: true}, verifyIncremental: true,
	})
	defer h.Close()
	check := func(f *frame, direction LayoutDirection) {
		t.Helper()
		noErrors(t, h)
		side, oldSide := "right", "left"
		start, firstButton, step := float32(0), float32(width-inset), float32(slot)
		if direction == rtl {
			side, oldSide = oldSide, side
			start, firstButton, step = width-20, 2*slot, -slot
		}
		content := f.byID.get("content")
		if content == nil || content.children[0].bounds.X != start || content.ts.layoutDirection != direction {
			t.Fatalf("content did not use updated title bar insets and direction: %+v", content)
		}
		if f.byID.get(windowControlsScope+"/window-controls-"+oldSide) != nil {
			t.Fatal("old button group remains")
		}
		id := windowControlsScope + "/window-controls-" + side
		group, semantic := f.byID.get(id), f.sem.Find(id)
		if group == nil || len(group.children) != 3 || semantic == nil || len(semantic.Children) != 3 {
			t.Fatalf("button group missing: %v, semantic group: %+v", group != nil, semantic)
		}
		for i, name := range []string{"minimize", "maximize", "close"} {
			n, s := group.children[i], semantic.Children[i]
			x := firstButton + float32(i)*step
			if n.id != id+"/"+name || s.ID != n.id || n.bounds.X != x || s.Bounds[0] != x {
				t.Fatalf("button %d: element %s at %g, semantic %+v, want %s at %g", i, n.id, n.bounds.X, s, name, x)
			}
			checkWindowRegionAndPress(t, h, name, Point{x + slot/2, height / 2},
				[]platform.WindowRegion{platform.WindowRegionMinimize, platform.WindowRegionMaximize, platform.WindowRegionClose}[i], n.id)
		}
	}
	check(h.w.presented, ltr)
	var next *frame
	h.do(func() {
		h.Window().SetLayoutDirection(rtl)
		h.w.produceFrame(true)
		next = h.w.presented
	})
	check(next, rtl)
	h.do(func() {
		h.Window().SetLayoutDirection(ltr)
		h.app.SetLayoutDirection(rtl)
	})
	check(h.w.presented, ltr)
	h.do(func() { h.Window().SetLayoutDirection(automatic) })
	check(h.w.presented, rtl)
	h.Run(func(a *App) { a.SetLayoutDirection(automatic) })
	check(h.w.presented, ltr)
	h.Run(func(a *App) { a.SetLayoutDirection(rtl) })
	check(h.w.presented, rtl)
	h.Run(func(a *App) { a.SetLayoutDirection(automatic) })
	h.SetSystemLocale(Locale{Languages: []string{"ar"}})
	check(h.w.presented, rtl)
	h.SetSystemLocale(Locale{Languages: []string{"en-US"}})
	check(h.w.presented, ltr)

	// Attaching a title bar after the app resolved its system direction is
	// the native open sequence. The first render already sees the left inset.
	h.SetSystemLocale(Locale{Languages: []string{"he"}})
	h.Run(func(a *App) {
		opened := a.OpenWindow(WindowOptions{Width: width, Height: 200, TitleBar: TitleBarOverlay}, reader).rt
		opened.setTitleBar(&headlessTitleBar{right: controls, mirrorDirection: true,
			area: platform.TitleBarArea{Height: height, RightInset: inset}})
		opened.produceFrame(true)
		next = opened.presented
	})
	if group := next.byID.get(windowControlsScope + "/window-controls-left"); group == nil ||
		next.byID.get("content").children[0].bounds.X != width-20 {
		t.Fatal("new window did not use the system direction on its first frame")
	}
}

func TestPlacedWindowControlsFollowWindowDirection(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	for _, onlyRight := range []bool{false, true} {
		root := newView(func(*Cx) Element {
			// The physical row keeps the placeholders on their own sides.
			// Its right child forces RTL even when the window is LTR.
			row := Div().Row().LayoutDirection(ltr)
			if !onlyRight {
				row.Child(WindowControlsLeft())
			}
			return row.Child(Div().Grow(1), Div().ID("scope").LayoutDirection(rtl).Child(WindowControlsRight()))
		})
		h := NewHeadless(root, HeadlessOptions{
			Width: 400, Height: 200, TitleBar: TitleBarOverlay, PlaceWindowControls: true,
			TitleBarArea: TitleBarArea{Height: 32}, verifyIncremental: true,
			titleBar: &headlessTitleBar{mirrorDirection: true, right: []platform.WindowControl{
				platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose,
			}},
		})
		noErrors(t, h)
		minimize := presentedNode(h, "window-controls-right/minimize")
		close := presentedNode(h, "window-controls-right/close")
		if minimize == nil || close == nil || minimize.bounds.X != 262 || close.bounds.X != 354 {
			t.Fatal("RTL subtree changed LTR window button placement or order")
		}
		h.do(func() { h.Window().SetLayoutDirection(rtl) })
		if onlyRight {
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "window-controls-left is missing") {
				t.Fatalf("errors = %v, want missing left placeholder", errs)
			}
		} else {
			noErrors(t, h)
			if minimize, close := presentedNode(h, "window-controls-left/minimize"), presentedNode(h, "window-controls-left/close"); minimize == nil ||
				close == nil || minimize.bounds.X != 92 || close.bounds.X != 0 || presentedNode(h, "window-controls-right") != nil {
				t.Fatal("placed RTL controls did not mirror at the left end with an empty right end")
			}
		}
		h.Close()
	}
}

func TestWindowControlsMirrorLinuxLayout(t *testing.T) {
	const width = 420
	const height = platform.LinuxTitleBarStandardHeight
	const scope = windowControlsScope + "/window-controls-"
	buttonWidth := platform.WindowControlStyleGNOME.ButtonWidth()
	sim := &headlessTitleBar{mirrorDirection: true, controlStyle: platform.WindowControlStyleGNOME,
		left:  []platform.WindowControl{platform.WindowControlClose},
		right: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
	}
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Width: width, Height: 200, TitleBar: TitleBarOverlay, LayoutDirection: LayoutDirectionRightToLeft,
		TitleBarArea: TitleBarArea{Height: height, LeftInset: buttonWidth, RightInset: 3 * buttonWidth},
		titleBar:     sim, verifyIncremental: true,
	})
	defer h.Close()
	for id, want := range map[string]float32{
		"left/close": 0, "left/maximize": buttonWidth, "left/minimize": 2 * buttonWidth, "right/close": width - buttonWidth,
	} {
		if n := presentedNode(h, scope+id); n == nil || n.bounds.X != want {
			t.Errorf("%s: got %+v, want x=%g", id, n, want)
		}
	}
	if got := h.w.titleBar.report; got != (TitleBarArea{Height: height, LeftInset: 3 * buttonWidth, RightInset: buttonWidth}) {
		t.Errorf("RTL inset report = %+v", got)
	}
	noErrors(t, h)
}

func TestStandardTitleBarPositionsAbsoluteRootInContent(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("app").Absolute().Top(0).Left(0).Size(32)
	}), HeadlessOptions{Width: 220, Height: 160, verifyIncremental: true})
	defer h.Close()
	h.do(func() { h.w.setTitleBar(&standardTitleBarProbe{height: 36}) })
	if y := presentedNode(h, "app").bounds.Y; y != 36 {
		t.Fatalf("app origin y = %g, want 36", y)
	}
	noErrors(t, h)
}

func TestTitleBarPressRegions(t *testing.T) {
	var tab string
	clicks := 0
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("bar").Height(44).Row().Gap(5).AlignItems(Center).Child(
				Button("button", "Open").OnClick(func(*Cx) { clicks++ }),
				Text("Workspace").ID("title"),
				Tabs("tabs", tab).Width(200).Tab("one", "One").Tab("two", "Two").
					OnSelect(func(_ *Cx, selected string) { tab = selected }),
				Text("Selectable").ID("selectable").Selectable(),
				Button("disabled", "Disabled").Disabled(true).OnClick(func(*Cx) { clicks++ }),
				Div().ID("dnd").Size(20).Draggable("item").MovesWindow(),
				Div().ID("double").Size(20).OnDoubleClick(func(*Cx) {}),
				Div().ID("drag").Size(20).OnDrag(func(*Cx, DragEvent) {}),
				Button("inactive", "Inactive").Disabled(true),
			),
			Anchored(Div().ID("popup").Width(60).Height(30)).Position(700, 5),
			Div().ID("handle").Size(120).MovesWindow().Child(
				Div().ID("nested").Size(30),
				Button("nested-button", "Open").OnClick(func(*Cx) { clicks++ })),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 300, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: 44}, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	check := func(name string, p Point, want platform.WindowRegion) {
		t.Helper()
		checkWindowRegionAndPress(t, h, name, p, want, "")
	}
	const client, move = platform.WindowRegionClient, platform.WindowRegionMove
	for _, tc := range []struct {
		id   string
		want platform.WindowRegion
	}{
		{"bar/button", client}, {"bar/title", move},
		{"bar/tabs/two", client}, {"bar/selectable", client},
		{"bar/disabled", client}, {"bar/dnd", client},
		{"bar/double", client}, {"bar/drag", client},
		{"bar/inactive", client}, {"popup", client},
		{"handle/nested", move}, {"handle/nested-button", client},
	} {
		p, err := h.center("root/" + tc.id)
		if err != nil {
			t.Fatal(err)
		}
		check(tc.id, p, tc.want)
	}
	tabs := presentedNode(h, "root/bar/tabs").bounds
	check("blank tab list", Point{tabs.X + tabs.Width - 5, tabs.Y + 10}, move)
	check("blank title bar", Point{775, 12}, move)
	check("blank content", Point{775, 80}, client)
	check("outside window", Point{-1, 12}, client)
	if err := h.Click("root/bar/button"); err != nil {
		t.Fatal(err)
	}
	if err := h.Click("root/bar/tabs/two"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 || tab != "two" {
		t.Fatalf("clicks=%d selected tab=%q", clicks, tab)
	}
	noErrors(t, h)
}

// Check the synchronous query and the actual pointer-down path at one point.
func checkWindowRegionAndPress(t *testing.T, h *Headless, name string, p Point, want platform.WindowRegion, captionID string) {
	t.Helper()
	h.do(func() {
		w := h.w
		if got := (*platformHandler)(w).WindowRegionAt(p.X, p.Y); got != want {
			t.Errorf("%s at %+v: WindowRegionAt = %v, want %v", name, p, got, want)
		}
		w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.ButtonLeft, Clicks: 1})
		armed := w.titleBar != nil && w.titleBar.moveArmed
		if armed != (want == platform.WindowRegionMove) {
			t.Errorf("%s at %+v: press armed move = %v", name, p, armed)
		}
		var caption string
		if n := w.presented.byID.get(w.interact.captureID()); n != nil && n.windowControl != 0 {
			caption = n.id
		}
		if caption != captionID {
			t.Errorf("%s at %+v: press captured caption %q, want %q", name, p, caption, captionID)
		}
		// End the press outside the window to avoid activating any control.
		w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: -1, Y: -1, Button: platform.ButtonLeft, Clicks: 1})
	})
}

func TestWindowRegionAtStandardAndFallback(t *testing.T) {
	hnd := &platformHandler{titleBar: &titleBarState{report: TitleBarArea{Height: 40}}}
	if got := hnd.WindowRegionAt(10, 10); got != platform.WindowRegionClient {
		t.Fatalf("before the first frame: WindowRegionAt = %v, want Client", got)
	}
	v := newView(func(*Cx) Element {
		return Div().Size(200).MovesWindow()
	})
	for _, tc := range []struct {
		name string
		opts HeadlessOptions
	}{
		{"standard", HeadlessOptions{TitleBar: TitleBarStandard}},
		{"overlay fallback", HeadlessOptions{TitleBar: TitleBarOverlay}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(v, tc.opts)
			defer h.Close()
			checkWindowRegionAndPress(t, h, "marked content", Point{10, 10}, platform.WindowRegionClient, "")
			noErrors(t, h)
		})
	}
}

func TestWindowRegionAtUsesPresentedFrame(t *testing.T) {
	moves := false
	v := newView(func(*Cx) Element {
		marker := Div().ID("parent").Size(100)
		if moves {
			marker.MovesWindow()
		}
		return marker.Child(Div().ID("child").Size(100).Tooltip("Hover"))
	})
	h := NewHeadless(v, HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
	defer h.Close()
	h.do(func() {
		w, hnd := h.w, (*platformHandler)(h.w)
		previous := w.presented
		check := func(want platform.WindowRegion) {
			for _, p := range []Point{{20, 90}, {150, 60}} {
				if got := hnd.WindowRegionAt(p.X, p.Y); got != want {
					t.Errorf("WindowRegionAt(%v) = %v, want %v", p, got, want)
				}
			}
		}
		renders, layouts := w.renders, w.layouts
		check(platform.WindowRegionClient)
		if w.presented != previous || w.renders != renders || w.layouts != layouts || w.needsFrame ||
			w.interact.pointerIn || len(w.interact.hover.chain) != 0 || w.tipCandidate != "" {
			t.Error("query changed the frame, invalidated it, or updated hover")
		}
		w.headlessTitleBar().area.Height = 80
		hnd.TitleBarChanged()
		moves = true
		w.invalidate(v)
		next, err := w.buildFrame()
		if err != nil {
			t.Error(err)
			return
		}
		// A synchronous platform call here must see the old height and
		// ancestor versions even though their replacements are built.
		check(platform.WindowRegionClient)
		w.commit(next)
		check(platform.WindowRegionMove)
	})
	noErrors(t, h)
}

func TestWindowRegionAtLetsPressDismissLayer(t *testing.T) {
	open, dismissals := true, 0
	v := newView(func(*Cx) Element {
		bar := Div().ID("bar").Width(400).Height(40)
		if open {
			bar.Child(Anchored(Button("item", "Item").OnClick(func(*Cx) {})).Position(10, 50).
				OnDismiss(func(*Cx) { open = false; dismissals++ }))
		}
		return bar
	})
	h := NewHeadless(v, HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40},
		verifyIncremental: true})
	defer h.Close()
	blank := Point{300, 20}
	h.do(func() {
		w, hnd := h.w, (*platformHandler)(h.w)
		if got := hnd.WindowRegionAt(blank.X, blank.Y); got != platform.WindowRegionClient {
			t.Errorf("with a dismissible layer: WindowRegionAt = %v, want Client", got)
		}
		if dismissals != 0 {
			t.Error("the query dismissed the layer")
		}
		w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: blank.X, Y: blank.Y, Button: platform.ButtonLeft, Clicks: 1})
		if dismissals != 1 {
			t.Errorf("press dismissed %d layers, want 1", dismissals)
		}
		// The layer stays presented until the next frame but is dismissed.
		if got := hnd.WindowRegionAt(blank.X, blank.Y); got != platform.WindowRegionMove {
			t.Errorf("after the dismissing press: WindowRegionAt = %v, want Move", got)
		}
		w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: blank.X, Y: blank.Y, Button: platform.ButtonLeft, Clicks: 1})
	})
	h.do(func() {
		if got := (*platformHandler)(h.w).WindowRegionAt(blank.X, blank.Y); got != platform.WindowRegionMove {
			t.Errorf("after the layer closed: WindowRegionAt = %v, want Move", got)
		}
	})
	noErrors(t, h)
}

func TestWindowRegionAtLetsPressDismissLayerFromTrigger(t *testing.T) {
	var ref Ref
	open := true
	h := NewHeadless(newView(func(*Cx) Element {
		bar := Div().ID("bar").Width(400).Height(40).Ref(&ref).MovesWindow()
		if open {
			bar.Child(Anchored(Button("item", "Item")).Trigger(&ref).
				OnDismiss(func(*Cx) { open = false }))
		}
		return bar
	}), HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40},
		verifyIncremental: true})
	defer h.Close()
	checkWindowRegionAndPress(t, h, "trigger in drag region", Point{300, 20}, platform.WindowRegionClient, "")
	if open {
		t.Fatal("press on trigger did not dismiss the layer")
	}
	checkWindowRegionAndPress(t, h, "after dismissal", Point{300, 20}, platform.WindowRegionMove, "")
	noErrors(t, h)
}

func TestTitleBarGestures(t *testing.T) {
	contextCalls, parentCalls := 0, 0
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			OnContextMenu(func(*Cx, float32, float32) { parentCalls++ }).
			Child(
				Div().ID("header").Height(40).MovesWindow().Child(
					Div().ID("app-menu").Width(115).
						OnContextMenu(func(*Cx, float32, float32) { contextCalls++ }).
						ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "new", Title: "New"}} }),
					Div().ID("blank").Width(80)),
				Button("button", "Button"),
				Dialog("modal").Title("Modal").Confirm("OK", nil),
			)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 600, Height: 300, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: 40}, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// The modal covers the header, so its controls and application menu
	// cannot take the press. The window can still move.
	h.PressAt(475, 10)
	h.MoveAt(478, 10)
	var moves int
	h.do(func() {
		moves = h.w.headlessTitleBar().moves
		// Simulate a stale capture whose mouse-up the platform might eat.
		h.w.interact.armCapture("root/button", platform.ButtonLeft, true, Point{})
		h.w.state(h.w.interact.captureID()).setPressed(true)
	})
	if moves != 0 {
		t.Fatalf("BeginMove before threshold: %d", moves)
	}
	h.MoveAt(480, 10)
	h.MoveAt(486, 10)
	var captured bool
	h.do(func() {
		moves = h.w.headlessTitleBar().moves
		captured = h.w.interact.captureID() != "" || h.w.states["root/button"].pressed || h.w.titleBar.moveArmed
	})
	if moves != 1 || captured {
		t.Fatalf("BeginMove calls=%d, UI capture=%v", moves, captured)
	}
	h.ReleaseAt(486, 10)
	h.PressAt(470, 20)
	h.ReleaseAt(470, 20)
	h.MoveAt(490, 20)
	h.do(func() { moves = h.w.headlessTitleBar().moves })
	if moves != 1 {
		t.Fatalf("move after release: %d", moves)
	}

	// Check hover-leave Hide(), cancelTitleBarPress() Hide(), and hideTooltip() Hide()
	// before BeginMove() runs.
	t.Run("HoverLeaveOrTakeoverOrHideTooltipRetirePreventsBeginMove", func(t *testing.T) {
		type titleBarPCWindow struct {
			*pcTestWindow
			*headlessTitleBar
		}
		// 1. updateHover OnPointerLeave -> Hide().
		var hHover *Headless
		leaves := 0
		hHover = NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				Div().ID("header").Height(40).MovesWindow(),
				Div().ID("a").Width(120).Height(60).OnPointerLeave(func(cx *Cx) {
					leaves++
					cx.Window().Hide()
				}),
			)
		}), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
		defer hHover.Close()
		ap := mustBounds(t, hHover, "root/a").Center()
		hHover.HoverAt(ap.X, ap.Y)
		hHover.PressAt(260, 10)
		hHover.MoveAt(280, 10)
		hHover.do(func() {
			if leaves != 1 || hHover.w.headlessTitleBar().moves != 0 || hHover.w.titleBar.moveArmed || !hHover.w.hidden {
				t.Fatalf("TitleBar BeginMove fired after OnPointerLeave Hide: leaves=%d moves=%d armed=%v hidden=%v",
					leaves, hHover.w.headlessTitleBar().moves, hHover.w.titleBar.moveArmed, hHover.w.hidden)
			}
		})

		// 2. cancelTitleBarPress DnD Leave -> Hide().
		var hDnD *Headless
		hDnD = NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				Div().ID("header").Height(40).MovesWindow(),
				Div().ID("dst").Width(120).Height(60).
					OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							cx.Window().Hide()
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
		defer hDnD.Close()
		dp := mustBounds(t, hDnD, "root/dst").Center()
		hDnD.PressAt(260, 10)
		hDnD.DragExternalAt(dp.X, dp.Y, DataFormatText, DropCopy)
		hDnD.MoveAt(280, 10)
		hDnD.do(func() {
			if hDnD.w.headlessTitleBar().moves != 0 || !hDnD.w.hidden {
				t.Fatalf("TitleBar BeginMove fired after cancelTitleBarPress Hide: moves=%d hidden=%v",
					hDnD.w.headlessTitleBar().moves, hDnD.w.hidden)
			}
		})

		// 3. hideTooltip RequestFrame -> Hide().
		armReqHide := false
		var pcWin *Window
		tb := &headlessTitleBar{area: platform.TitleBarArea{Height: 40}}
		plat := &pcTestPlatform{
			onRequestFrame: func() {
				if armReqHide {
					armReqHide = false
					pcWin.Hide()
				}
			},
		}
		app := newApp(plat, pcTestFonts(t))
		now := time.Unix(9000, 0)
		app.clock = &now
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()
		pcWin = app.OpenWindow(WindowOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay}, newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				Div().ID("header").Row().Height(40).MovesWindow().Child(
					Div().ID("pad").Width(262).Height(40),
					Div().ID("sub").Width(38).Height(40).Tooltip("Header"),
				),
			)
		}))
		pcWin.rt.plat = &titleBarPCWindow{pcTestWindow: pcWin.rt.plat.(*pcTestWindow), headlessTitleBar: tb}
		pcWin.rt.setTitleBar(tb)
		pcWin.rt.produceFrame(true)

		// Press on pad (no tooltip), move 3px (< threshold) into sub to arm tooltip
		// while moveArmed stays true, then drag past threshold so hideTooltip -> Hide runs.
		pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 260, Y: 10, Clicks: 1})
		pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 263, Y: 10})
		now = now.Add(tooltipDelay)
		app.runTimers()
		for range 4 {
			pcWin.rt.produceFrame(true)
			if !pcWin.rt.needsFrame {
				break
			}
			now = now.Add(time.Second)
		}
		if pcWin.rt.tooltip == "" || pcWin.rt.needsFrame || !pcWin.rt.titleBar.moveArmed {
			t.Fatalf("tooltip setup failed: tooltip=%q needsFrame=%v armed=%v",
				pcWin.rt.tooltip, pcWin.rt.needsFrame, pcWin.rt.titleBar.moveArmed)
		}
		armReqHide = true
		pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 280, Y: 10})
		if tb.moves != 0 || !pcWin.rt.hidden {
			t.Fatalf("TitleBar BeginMove fired after hideTooltip RequestFrame Hide: moves=%d hidden=%v",
				tb.moves, pcWin.rt.hidden)
		}
	})

	t.Run("PointerCancelAndRePressGenerationPreventsBeginMoveAndDoubleClick", func(t *testing.T) {
		type titleBarPCWindow struct {
			*pcTestWindow
			*headlessTitleBar
		}
		// 1. hideTooltip RequestFrame -> PointerCancel(Left), and Cancel -> new Down generation change.
		for _, rePress := range []bool{false, true} {
			armCancel := false
			var pcWin *Window
			tb := &headlessTitleBar{area: platform.TitleBarArea{Height: 40}}
			plat := &pcTestPlatform{
				onRequestFrame: func() {
					if armCancel {
						armCancel = false
						pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
						if rePress {
							pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 250, Y: 10, Clicks: 1})
						}
					}
				},
			}
			app := newApp(plat, pcTestFonts(t))
			now := time.Unix(9500, 0)
			app.clock = &now
			app.SetQuitOnLastWindowClosed(false)
			defer app.shutdown()
			pcWin = app.OpenWindow(WindowOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay}, newView(func(*Cx) Element {
				return Div().ID("root").Column().Size(300).Child(
					Div().ID("header").Row().Height(40).MovesWindow().Child(
						Div().ID("pad").Width(262).Height(40),
						Div().ID("sub").Width(38).Height(40).Tooltip("Header"),
					),
				)
			}))
			pcWin.rt.plat = &titleBarPCWindow{pcTestWindow: pcWin.rt.plat.(*pcTestWindow), headlessTitleBar: tb}
			pcWin.rt.setTitleBar(tb)
			pcWin.rt.produceFrame(true)

			pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 260, Y: 10, Clicks: 1})
			pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 263, Y: 10})
			now = now.Add(tooltipDelay)
			app.runTimers()
			for range 4 {
				pcWin.rt.produceFrame(true)
				if !pcWin.rt.needsFrame {
					break
				}
				now = now.Add(time.Second)
			}
			if pcWin.rt.tooltip == "" || pcWin.rt.needsFrame || !pcWin.rt.titleBar.moveArmed {
				t.Fatalf("tooltip setup failed (rePress=%v): tooltip=%q needsFrame=%v armed=%v",
					rePress, pcWin.rt.tooltip, pcWin.rt.needsFrame, pcWin.rt.titleBar.moveArmed)
			}
			armCancel = true
			pcWin.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 280, Y: 10})
			if tb.moves != 0 || pcWin.rt.hidden {
				t.Fatalf("TitleBar BeginMove fired after hideTooltip PointerCancel(rePress=%v): moves=%d hidden=%v",
					rePress, tb.moves, pcWin.rt.hidden)
			}
		}

		// 2. updateHover OnPointerLeave -> PointerCancel(Left) prevents BeginMove.
		var hHover *Headless
		armHoverCancel := false
		leaves := 0
		hHover = NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				Div().ID("headerWrap").Width(270).Height(40).
					OnPointerLeave(func(*Cx) {
						leaves++
						if armHoverCancel {
							armHoverCancel = false
							hHover.w.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
						}
					}).
					Child(Div().ID("header").Height(40).MovesWindow()),
			)
		}), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
		defer hHover.Close()
		hHover.HoverAt(260, 10)
		hHover.PressAt(260, 10)
		hHover.do(func() { armHoverCancel = true })
		hHover.MoveAt(280, 10)
		hHover.do(func() {
			if leaves != 1 || hHover.w.headlessTitleBar().moves != 0 || hHover.w.titleBar.moveArmed || hHover.w.hidden {
				t.Fatalf("BeginMove fired after OnPointerLeave PointerCancel: leaves=%d moves=%d armed=%v hidden=%v",
					leaves, hHover.w.headlessTitleBar().moves, hHover.w.titleBar.moveArmed, hHover.w.hidden)
			}
		})

		// 3. cancelTitleBarPress DnD Leave -> PointerCancel(Left) prevents BeginMove and DoubleClick.
		for _, doubleClick := range []bool{false, true} {
			var hDnD *Headless
			armDndCancel := false
			hDnD = NewHeadless(newView(func(*Cx) Element {
				return Div().ID("root").Column().Size(300).Child(
					Div().ID("header").Height(40).MovesWindow(),
					Div().ID("dst").Width(120).Height(60).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							if e.Leave && armDndCancel {
								armDndCancel = false
								hDnD.w.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
								return DropNone
							}
							return DropCopy
						}).
						OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
				)
			}), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
			defer hDnD.Close()
			dp := mustBounds(t, hDnD, "root/dst").Center()
			if doubleClick {
				hDnD.PressAt(260, 10)
				hDnD.ReleaseAt(260, 10)
				hDnD.DragExternalAt(dp.X, dp.Y, DataFormatText, DropCopy)
				hDnD.do(func() {
					armDndCancel = true
					hDnD.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: 260, Y: 10, Clicks: 2, Time: hDnD.w.now().Add(10 * time.Millisecond)})
					if hDnD.w.headlessTitleBar().moves != 0 || len(hDnD.w.headlessTitleBar().gestures) != 0 {
						t.Fatalf("TitleBarDoubleClick fired after cancelTitleBarPress PointerCancel: moves=%d gestures=%+v",
							hDnD.w.headlessTitleBar().moves, hDnD.w.headlessTitleBar().gestures)
					}
				})
			} else {
				hDnD.PressAt(260, 10)
				hDnD.DragExternalAt(dp.X, dp.Y, DataFormatText, DropCopy)
				hDnD.do(func() { armDndCancel = true })
				hDnD.MoveAt(280, 10)
				hDnD.do(func() {
					if hDnD.w.headlessTitleBar().moves != 0 || len(hDnD.w.headlessTitleBar().gestures) != 0 || hDnD.w.hidden {
						t.Fatalf("BeginMove fired after cancelTitleBarPress PointerCancel: moves=%d gestures=%+v",
							hDnD.w.headlessTitleBar().moves, hDnD.w.headlessTitleBar().gestures)
					}
				})
			}
		}
	})

	sendTitleBarPress := func(button platform.MouseButton, clicks int, x, y float32) {
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x, Y: y, Button: button, Clicks: clicks})
		})
	}
	sendTitleBarPress(platform.ButtonLeft, 2, 480, 10)
	sendTitleBarPress(platform.ButtonRight, 1, 50, 10)
	sendTitleBarPress(platform.ButtonMiddle, 1, 480, 10)
	var gestures []headlessTitleBarGesture
	h.do(func() { gestures = slices.Clone(h.w.headlessTitleBar().gestures) })
	want := []headlessTitleBarGesture{
		{platform.TitleBarDoubleClick, 480, 10},
		{platform.TitleBarSecondaryClick, 50, 10},
		{platform.TitleBarMiddleClick, 480, 10},
	}
	if !slices.Equal(want, gestures) || contextCalls != 0 || parentCalls != 0 {
		t.Fatalf("gestures=%v contextCalls=%d parentCalls=%d", gestures, contextCalls, parentCalls)
	}

	// Without a modal, the closest application menu takes priority. A drag
	// marker bounds the lookup when there is no menu inside it.
	root = newView(func(cx *Cx) Element {
		return Div().ID("row").Row().OnContextMenu(func(*Cx, float32, float32) { parentCalls++ }).Child(
			Div().ID("drag").Height(40).MovesWindow().Child(
				Div().ID("app-menu").Width(115).
					OnContextMenu(func(*Cx, float32, float32) { contextCalls++ }).
					ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "new", Title: "New"}} }),
				Div().ID("blank").Width(80)),
			Div().ID("app-handler").MovesWindow().Size(40).
				OnContextMenu(func(*Cx, float32, float32) { contextCalls++ }),
		)
	})
	h2 := NewHeadless(root, HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
	defer h2.Close()
	for _, id := range []string{"row/drag/blank", "row/app-handler", "row/drag/app-menu"} {
		if err := h2.RightClick(id); err != nil {
			t.Fatal(err)
		}
	}
	h2.do(func() { gestures = slices.Clone(h2.w.headlessTitleBar().gestures) })
	if len(gestures) != 1 || gestures[0].kind != platform.TitleBarSecondaryClick || contextCalls != 2 || parentCalls != 0 {
		t.Fatalf("gestures=%v contextCalls=%d parentCalls=%d", gestures, contextCalls, parentCalls)
	}
	noErrors(t, h)
	noErrors(t, h2)
}

func TestTitleBarDoubleClickNeedsDragPress(t *testing.T) {
	clicks, dismissals := 0, 0
	open := false
	root := newView(func(*Cx) Element {
		bar := Div().Row().Height(40).Child(
			Button("action", "Action").Width(100).Height(40).OnClick(func(*Cx) { clicks++ }))
		if open {
			bar.Child(Anchored(Button("item", "Item")).Position(10, 60).
				OnDismiss(func(*Cx) { open = false; dismissals++ }))
		}
		return bar
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, ManualClock: true,
		TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}, verifyIncremental: true})
	defer h.Close()
	second := func() {
		for _, kind := range []platform.PointerKind{platform.PointerDown, platform.PointerUp} {
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: kind, X: 101, Y: 20, Clicks: 2})
			})
		}
	}
	h.ClickAt(99, 20)
	second()
	update(h, root, func() { open = true })
	h.ClickAt(101, 20)
	second()
	h.ClickAt(101, 20)
	h.Advance(2 * h.App().doubleClickInterval())
	second()
	if clicks != 1 || dismissals != 1 || len(h.w.headlessTitleBar().gestures) != 0 {
		t.Fatalf("action=%d dismissal=%d gestures=%v", clicks, dismissals, h.w.headlessTitleBar().gestures)
	}
	h.ClickAt(103, 20)
	second()
	if got := h.w.headlessTitleBar().gestures; !slices.Equal(got, []headlessTitleBarGesture{{platform.TitleBarDoubleClick, 101, 20}}) {
		t.Fatalf("blank title bar double click: %v", got)
	}
	noErrors(t, h)
}

func TestWindowControlsFullScreen(t *testing.T) {
	for _, placed := range []bool{false, true} {
		t.Run(fmt.Sprintf("placed=%t", placed), func(t *testing.T) {
			const height = platform.LinuxTitleBarStandardHeight
			sim := &headlessTitleBar{controlStyle: platform.WindowControlStyleGNOME,
				right: []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose}}
			slot := sim.controlStyle.ButtonWidth()
			inset, scope := 2*slot, windowControlsScope+"/"
			if placed {
				inset, scope = 0, ""
			}
			var area TitleBarArea
			root := newView(func(cx *Cx) Element {
				area = cx.TitleBarArea()
				bar := Div().Row().Height(height)
				if placed {
					bar.Child(Div().Grow(1), WindowControlsRight())
				}
				return bar
			})
			h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, TitleBar: TitleBarOverlay,
				TitleBarArea:        TitleBarArea{Height: height, RightInset: inset},
				PlaceWindowControls: placed, titleBar: sim, verifyIncremental: true})
			defer h.Close()
			id := scope + "window-controls-right/maximize"
			p, err := h.center(id)
			if err != nil {
				t.Fatal(err)
			}
			h.SetWindowState(WindowStateFullScreen)
			if h.Find(id) != nil || h.Find(scope+"window-controls-right/close") == nil || area.RightInset != inset/2 {
				t.Fatalf("full-screen controls: maximize=%v area=%+v", h.Find(id), area)
			}
			h.do(func() {
				if (*platformHandler)(h.w).WindowRegionAt(p.X, p.Y) == platform.WindowRegionMaximize {
					t.Error("full-screen title bar still hits maximize")
				}
				h.w.runWindowControl(platform.WindowControlMaximize)
				if sim.toggles != 0 {
					t.Error("stale maximize action reached the platform")
				}
			})
			h.SetWindowState(WindowStateMaximized)
			if n := h.Find(id); n == nil || n.Label != "Restore" || area.RightInset != inset {
				t.Fatalf("restored controls: maximize=%v area=%+v", n, area)
			}
			noErrors(t, h)
		})
	}
}

func TestTitleBarAreaSubscriptions(t *testing.T) {
	read := true
	var report TitleBarArea
	reader := newView(func(cx *Cx) Element {
		if read {
			report = cx.TitleBarArea()
		}
		return Text("reader")
	})
	unrelated := newView(func(cx *Cx) Element {
		return Text("other").Width(cx.WindowSize().Width / 2)
	})
	root := newView(func(*Cx) Element { return Div().Child(Embed(reader), Embed(unrelated)) })
	area := TitleBarArea{Height: 38, LeftInset: 74, RightInset: 3}
	h := NewHeadless(root, HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: area, verifyIncremental: true})
	defer h.Close()
	if report != area {
		t.Fatalf("got %+v, want %+v", report, area)
	}
	setArea := func(area TitleBarArea) {
		h.do(func() {
			h.w.headlessTitleBar().area = platform.TitleBarArea(area)
			(*platformHandler)(h.w).TitleBarChanged()
		})
	}
	renders := h.Renders()
	setArea(TitleBarArea{})
	if report != (TitleBarArea{}) || h.Renders() != renders+1 {
		t.Fatalf("zero area: report=%+v renders=%d (was %d)", report, h.Renders(), renders)
	}
	setArea(TitleBarArea{})
	if h.Renders() != renders+1 {
		t.Fatal("unchanged report triggered a Render")
	}
	update(h, reader, func() { read = false })
	renders = h.Renders()
	setArea(area)
	if h.Renders() != renders {
		t.Fatal("a Render that stopped reading the area stayed subscribed")
	}

	standard := NewHeadless(newView(func(cx *Cx) Element {
		report = cx.TitleBarArea()
		return nil
	}), HeadlessOptions{TitleBarArea: area})
	defer standard.Close()
	if report != (TitleBarArea{}) {
		t.Fatalf("standard window reports an area: %+v", report)
	}
	standard.do(func() {
		standard.Window().Minimize()
		standard.Window().ToggleMaximize()
		if tBar := standard.w.headlessTitleBar(); tBar.minimizes != 1 || tBar.toggles != 1 {
			t.Error("headless window commands were not recorded")
		}
	})
	noErrors(t, h)
	noErrors(t, standard)
}

func TestTitleBarElementSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("size guard targets normal 64-bit builds")
	}
	// ADR-052 stores rare motion, logical edges and shadow declarations in canonicalized handles;
	// ADR-058 places all grid declarations in layoutRareStyle (88 B);
	// ADR-057 inlines physical radii [4]float32 into hot Style (312 B) and stores logical radii in paintRareStyle;
	// ADR-101 adds 1 B elevation to paintRareStyle (52 B) while keeping Style at 312 B.
	if style, text, rare, paintRare := unsafe.Sizeof(Style{}), unsafe.Sizeof(textStyle{}), unsafe.Sizeof(layoutRareStyle{}), unsafe.Sizeof(paintRareStyle{}); style != 312 || text != 48 || rare != 88 || paintRare != 52 {
		t.Fatalf("Style/textStyle/layoutRareStyle/paintRareStyle sizes = %d/%d/%d/%d, want 312/48/88/52", style, text, rare, paintRare)
	}
	if div, n, build := unsafe.Sizeof(DivElement{}), unsafe.Sizeof(node{}), unsafe.Sizeof(nodeBuild{}); div != 992 || n != 232 || build != 872 {
		t.Fatalf("DivElement/node/nodeBuild sizes = %d/%d/%d, want 992/232/872", div, n, build)
	}
	if text, anchored, menu := unsafe.Sizeof(TextElement{}), unsafe.Sizeof(AnchoredElement{}), unsafe.Sizeof(menuState{}); text != 600 || anchored > 160 || menu > 160 {
		t.Fatalf("TextElement/AnchoredElement/menuState sizes = %d/%d/%d, want 600/<=160/<=160", text, anchored, menu)
	}
}

func TestWindowControlsPointerAndAgent(t *testing.T) {
	for _, place := range []bool{false, true} {
		name := "layer"
		scope := windowControlsScope + "/"
		if place {
			name, scope = "placed", ""
		}
		t.Run(name, func(t *testing.T) {
			sim := &headlessTitleBar{
				left:  []platform.WindowControl{platform.WindowControlMinimize},
				right: []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose},
			}
			closeRequests := 0
			root := newView(func(cx *Cx) Element {
				bar := Div().Row().Height(40)
				if place {
					bar.Child(WindowControlsLeft(), Div().Grow(1), WindowControlsRight())
				}
				return Div().ID("root").Column().Child(bar,
					Dialog("modal").Title("Pending").Confirm("OK", nil))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 580, Height: 350, TitleBar: TitleBarOverlay,
				PlaceWindowControls: place, TitleBarArea: TitleBarArea{Height: 40}, titleBar: sim,
				verifyIncremental: true, OnCloseRequest: func(*Cx) bool {
					closeRequests++
					return closeRequests == 2
				}})
			defer h.Close()
			noErrors(t, h)

			minID := scope + "window-controls-left/minimize"
			maxID := scope + "window-controls-right/maximize"
			closeID := scope + "window-controls-right/close"
			for _, tc := range []struct {
				id   string
				want platform.WindowRegion
			}{
				{minID, platform.WindowRegionMinimize},
				{maxID, platform.WindowRegionMaximize},
				{closeID, platform.WindowRegionClose},
			} {
				p, err := h.center(tc.id)
				if err != nil {
					t.Fatal(err)
				}
				checkWindowRegionAndPress(t, h, tc.id, p, tc.want, tc.id)
			}
			checkWindowRegionAndPress(t, h, "modal scrim", Point{70, 10}, platform.WindowRegionMove, "")
			p, err := h.center("root/modal/confirm")
			if err != nil {
				t.Fatal(err)
			}
			checkWindowRegionAndPress(t, h, "modal content", p, platform.WindowRegionClient, "")
			p, err = h.center(minID)
			if err != nil {
				t.Fatal(err)
			}
			h.PressAt(p.X, p.Y)
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.ButtonRight})
				if h.w.interact.captureID() != minID || sim.minimizes != 0 {
					t.Error("right release ended the caption button's left press")
				}
			})
			h.ReleaseAt(-1, -1)
			// Coordinate input reaches the controls even with a modal up.
			if err := h.Click(minID); err != nil {
				t.Fatal(err)
			}
			var mins int
			h.do(func() { mins = sim.minimizes })
			if mins != 1 {
				t.Fatalf("click on minimize through modal: %d", mins)
			}
			c, _ := agentHello(t, h, agent.CapMutate)
			for _, tc := range []struct{ id, label string }{
				{minID, "Minimize"}, {maxID, "Maximize"}, {closeID, "Close"},
			} {
				n := h.Find(tc.id)
				if n == nil || n.Role != string(RoleButton) || n.Label != tc.label || n.Bounds[2] != 46 || n.Bounds[3] != 40 {
					t.Fatalf("caption %q: %+v", tc.id, n)
				}
				if presentedNode(h, tc.id).focusable {
					t.Fatalf("caption %q is focusable", tc.id)
				}
				if err := act(t, h, c, tc.id, agent.OpActivate); err != nil {
					t.Fatal(err)
				}
			}
			h.do(func() {
				if sim.minimizes != 2 || sim.toggles != 1 {
					t.Errorf("commands: minimize=%d maximize=%d", sim.minimizes, sim.toggles)
				}
				sim.maximized = true
				(*platformHandler)(h.w).TitleBarChanged()
			})
			if n := h.Find(maxID); n == nil || n.Label != "Restore" {
				t.Fatalf("maximized caption = %+v", n)
			}
			if closeRequests != 1 || !h.Visible() {
				t.Fatalf("first close: requests=%d visible=%v", closeRequests, h.Visible())
			}
			if err := act(t, h, c, closeID, agent.OpActivate); err != nil {
				t.Fatal(err)
			}
			if closeRequests != 2 || h.Visible() {
				t.Fatalf("accepted close: requests=%d visible=%v", closeRequests, h.Visible())
			}
			noErrors(t, h)
		})
	}
}

func TestWindowControlsCaptionGlyphs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		style platform.WindowControlStyle
		icons [4]text.Icon // minimize, maximize, close, restore
		red   Color
	}{
		{"Windows10", platform.WindowControlStyleWindows10, [4]text.Icon{text.IconWindows10Minimize, text.IconWindows10Maximize, text.IconWindows10Close, text.IconWindows10Restore}, RGB(0xe81123)},
		{"Windows11", platform.WindowControlStyleWindows11, [4]text.Icon{text.IconWindows11Minimize, text.IconWindows11Maximize, text.IconWindows11Close, text.IconWindows11Restore}, RGB(0xc42b1c)},
	} {
		for _, height := range []float32{32, 48} {
			for _, scale := range []float32{1, 1.25, 1.5, 1.75, 2} {
				t.Run(fmt.Sprintf("%s/%g/%g", tc.name, height, scale), func(t *testing.T) {
					sim := &headlessTitleBar{controlStyle: tc.style, mirrorDirection: true, right: []platform.WindowControl{
						platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose,
					}}
					h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
						Width: 367, Height: 200, Scale: scale, TitleBar: TitleBarOverlay,
						TitleBarArea: TitleBarArea{Height: height}, titleBar: sim, verifyIncremental: true,
					})
					defer h.Close()
					scope := windowControlsScope + "/window-controls-right/"
					check := func(maxIcon text.Icon) {
						t.Helper()
						h.do(func() {
							f := h.w.presented
							if len(f.scene.Glyphs) != 3 {
								t.Errorf("got %d caption glyphs, want 3", len(f.scene.Glyphs))
								return
							}
							for i, id := range []string{"minimize", "maximize", "close"} {
								button := f.byID.get(scope + id)
								r := button.bounds
								size := float32(math.Round(10 * float64(scale)))
								x := math.Floor(float64(r.X*scale + (r.Width*scale-size)/2))
								y := math.Floor(float64(r.Y*scale + (r.Height*scale-size)/2))
								want := [3]text.Icon{tc.icons[0], maxIcon, tc.icons[2]}
								g := f.scene.Glyphs[i]
								if g.Key != text.CaptionGlyphKey(want[i], scale) || g.Key.Size != size || g.X != float32(x) || g.Y != float32(y) {
									t.Errorf("%s: got %+v, want icon %d at (%g,%g) size %g", id, g, want[i], x, y, size)
								}
								ink := button.children[0].ownInk(scale)
								if g.X < ink.x0*scale || g.Y < ink.y0*scale || g.X+size > ink.x1*scale || g.Y+size > ink.y1*scale {
									t.Errorf("%s: glyph %+v outside ink %+v at scale %g", id, g, ink, scale)
								}
							}
						})
					}
					check(tc.icons[1])
					h.do(func() { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
					scope = windowControlsScope + "/window-controls-left/"
					check(tc.icons[1])
					h.do(func() {
						f := h.w.presented
						if first, last := f.byID.get(scope+"minimize"), f.byID.get(scope+"close"); first == nil || last == nil ||
							first.bounds.X <= last.bounds.X || last.bounds.X != 0 {
							t.Error("caption controls did not mirror at the left edge in RTL")
						}
					})
					h.do(func() {
						sim.maximized = true
						(*platformHandler)(h.w).TitleBarChanged()
					})
					check(tc.icons[3])
					p, err := h.center(scope + "close")
					if err != nil {
						t.Fatal(err)
					}
					h.HoverAt(p.X, p.Y)
					h.do(func() {
						sc := h.w.presented.scene
						white := toSceneColor(White, 1)
						if len(sc.Glyphs) != 3 || sc.Glyphs[2].Color != white {
							t.Errorf("hovered close glyphs = %+v, want white close", sc.Glyphs)
						}
						closeButton := h.w.presented.byID.get(scope + "close").bounds
						for _, q := range sc.Quads {
							if q.Bounds.X == closeButton.X*scale && q.Bounds.W == closeButton.Width*scale && q.Fill == toSceneColor(tc.red, 1) {
								return
							}
						}
						t.Errorf("missing %v fill under hovered close button", tc.red)
					})
					noErrors(t, h)
				})
			}
		}
	}
}

// The top of a short, zoomed button can leave the clip while its centered
// glyph still intersects it. The incremental oracle repaints culled nodes.
func TestWindowControlsPlacedGlyphClipping(t *testing.T) {
	y := float32(-12)
	v := newView(func(*Cx) Element {
		return Div().Width(200).Height(40).OverflowHidden().
			ContentTransform(Transform{Scale: 3, Y: y}).Child(WindowControlsRight())
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 100, Scale: 1.25, TitleBar: TitleBarOverlay,
		PlaceWindowControls: true, TitleBarArea: TitleBarArea{Height: 4}, verifyIncremental: true,
		titleBar: &headlessTitleBar{right: []platform.WindowControl{platform.WindowControlClose}}})
	defer h.Close()
	for _, tc := range []struct {
		y      float32
		glyphs int
	}{{-12, 1}, {-30, 0}, {0, 1}} {
		update(h, v, func() { y = tc.y })
		h.do(func() {
			if got := len(h.w.presented.scene.Glyphs); got != tc.glyphs {
				t.Errorf("translation %g: got %d glyphs, want %d", tc.y, got, tc.glyphs)
			}
		})
		noErrors(t, h)
	}
}

func TestWindowControlsValidationAndZeroWidth(t *testing.T) {
	for _, tc := range []struct {
		name    string
		place   bool
		height  float32
		items   []Element
		wantErr string
	}{
		{"duplicate", true, 40, []Element{WindowControlsRight(), Div().ID("more").Child(WindowControlsRight())}, "multiple window-controls-right"},
		{"duplicate empty side", true, 40, []Element{WindowControlsLeft(), WindowControlsLeft(), WindowControlsRight()}, "multiple window-controls-left"},
		{"missing", true, 40, []Element{WindowControlsLeft()}, "window-controls-right is missing"},
		{"without placement", false, 40, []Element{WindowControlsRight()}, "requires WindowOptions.PlaceWindowControls"},
		{"degraded", true, 0, []Element{WindowControlsLeft(), WindowControlsRight()}, ""},
		{"one side", true, 40, []Element{WindowControlsLeft(), WindowControlsRight()}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newView(func(cx *Cx) Element {
				return Div().ID("row").Row().Gap(8).Child(tc.items...).Child(Text("content").ID("label"))
			})
			h := NewHeadless(root, HeadlessOptions{TitleBar: TitleBarOverlay, PlaceWindowControls: tc.place,
				TitleBarArea: TitleBarArea{Height: tc.height}, verifyIncremental: true,
				titleBar: &headlessTitleBar{right: []platform.WindowControl{platform.WindowControlClose}}})
			defer h.Close()
			if tc.wantErr != "" {
				errs := h.Errors()
				if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.wantErr) {
					t.Fatalf("errors=%v, want %q", errs, tc.wantErr)
				}
				return
			}
			noErrors(t, h)
			if n := presentedNode(h, "window-controls-left"); n != nil {
				t.Fatalf("empty side occupies space: %v", n.bounds)
			}
			wantX := float32(0)
			if tc.height > 0 {
				wantX = 46 + 8
			}
			if n := presentedNode(h, "row/label"); n == nil || n.bounds.X != wantX {
				t.Fatalf("label position %+v, want x=%v", n, wantX)
			}
		})
	}
}

type titleBarPlacementProbe struct {
	headlessTitleBar
	calls [][2]platform.Rect
}

func (*titleBarPlacementProbe) NativeControlBounds() (left, right platform.Rect) {
	return platform.Rect{X: 20, Y: 8, W: 54, H: 14}, platform.Rect{}
}

func (p *titleBarPlacementProbe) PlaceControls(left, right platform.Rect) {
	p.calls = append(p.calls, [2]platform.Rect{left, right})
}

func TestWindowControlsNativePlacement(t *testing.T) {
	padding := float32(24)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().Height(40).PaddingLeft(padding).AlignItems(Center).
			Child(WindowControlsLeft(), WindowControlsRight()))
	})
	h := NewHeadless(v, HeadlessOptions{TitleBar: TitleBarOverlay, PlaceWindowControls: true, verifyIncremental: true})
	defer h.Close()
	p := &titleBarPlacementProbe{headlessTitleBar: headlessTitleBar{area: platform.TitleBarArea{Height: 40}}}
	h.do(func() { h.w.setTitleBar(p) })
	if h.Find("window-controls-left") != nil {
		t.Fatal("native placeholder is exposed to Agents")
	}
	want := [2]platform.Rect{{X: 24, Y: 13, W: 54, H: 14}, {}}
	if len(p.calls) != 1 || p.calls[0] != want {
		t.Fatalf("initial placement: got %v, want %v", p.calls, want)
	}
	h.do(h.w.markDirty)
	if len(p.calls) != 1 {
		t.Fatal("unchanged placement was re-sent")
	}
	update(h, v, func() { padding = 50 })
	if len(p.calls) != 2 || p.calls[1][0].X != 50 {
		t.Fatalf("moved placement: %v", p.calls)
	}
	h.do(func() {
		p.area = platform.TitleBarArea{}
		(*platformHandler)(h.w).TitleBarChanged()
	})
	if len(p.calls) != 2 || presentedNode(h, "window-controls-left") != nil {
		t.Fatalf("full-screen placement: %v", p.calls)
	}
	noErrors(t, h)
}

func TestWindowControlsLayerOrderAndFocus(t *testing.T) {
	popup, modal := true, true
	v := newView(func(*Cx) Element {
		if !modal {
			return Div()
		}
		d := Dialog("modal").Title("Modal").Confirm("OK", nil)
		if popup {
			d.Content(Anchored(Button("popup", "Popup").Width(46).Height(40).OnClick(func(*Cx) {})).Position(0, 0))
		}
		return Div().Child(d)
	})
	h := NewHeadless(v, HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40},
		titleBar:          &headlessTitleBar{left: []platform.WindowControl{platform.WindowControlClose}},
		verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	const closeID = "window-controls/window-controls-left/close"
	hit := func() string {
		var id string
		h.do(func() {
			f := h.w.presented
			if n := target(f, f.hitTest(Point{20, 20}), pointerPressTarget); n != nil {
				id = n.id
			}
		})
		return id
	}
	if id := hit(); !strings.HasSuffix(id, "/popup") {
		t.Fatalf("popup should be above the caption layer, got %q", id)
	}
	checkWindowRegionAndPress(t, h, "modal popup over close", Point{20, 20}, platform.WindowRegionClient, "")
	update(h, v, func() { popup = false })
	if id := hit(); id != closeID {
		t.Fatalf("caption layer should be above the modal scrim, got %q", id)
	}
	iconAlpha := func() float32 {
		var alpha float32
		h.do(func() {
			f := h.w.presented
			alpha = f.effectiveTextColor(f.byID.get(closeID).children[0]).A
		})
		return alpha
	}
	h.do(func() { (*platformHandler)(h.w).FocusChanged(true) })
	active := iconAlpha()
	h.do(func() { (*platformHandler)(h.w).FocusChanged(false) })
	if alpha := iconAlpha(); alpha >= active {
		t.Fatalf("inactive icon alpha=%v, active=%v", alpha, active)
	}
	update(h, v, func() { modal = false })
	var layouts int
	h.do(func() { layouts = h.w.layouts })
	h.MoveAt(20, 20)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(closeID)
		s := n.style
		if override, ok := f.paintOverrides[n]; ok {
			s = override
		}
		if s.bg != RGB(0xc42b1c) {
			t.Errorf("close hover background = %+v", s.bg)
		}
		if h.w.layouts != layouts {
			t.Error("caption hover triggered a layout")
		}
	})
	noErrors(t, h)
}

func TestWindowControlsGNOMEAppearance(t *testing.T) {
	const (
		leftScope  = windowControlsScope + "/window-controls-left"
		rightScope = windowControlsScope + "/window-controls-right"
		closeID    = rightScope + "/close"
	)
	style := platform.WindowControlStyleGNOME
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			sim := &headlessTitleBar{
				controlStyle: style,
				left:         []platform.WindowControl{platform.WindowControlMinimize},
				right:        []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose, platform.WindowControlClose},
			}
			area := TitleBarArea{Height: platform.LinuxTitleBarStandardHeight, LeftInset: style.ButtonWidth(), RightInset: 3 * style.ButtonWidth()}
			h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
				Width: 400, Height: 200, Scale: scale, TitleBar: TitleBarOverlay,
				TitleBarArea: area, titleBar: sim, verifyIncremental: true,
				OnCloseRequest: func(*Cx) bool { return false },
			})
			defer h.Close()
			h.do(func() { (*platformHandler)(h.w).FocusChanged(true) })
			if n := h.Find(rightScope + "/close-2"); n == nil || n.Role != string(RoleButton) || n.Label != "Close" {
				t.Fatalf("duplicate caption button has incorrect semantics: %+v", n)
			}
			check := func(maxIcon text.Icon, circleAlpha, glyphAlpha float32) {
				t.Helper()
				h.do(func() {
					f := h.w.presented
					checkGroup := func(id string, width float32) {
						t.Helper()
						if n := f.byID.get(id); n == nil || absDiff(n.bounds.Width*scale, float32(math.Round(float64(width*scale)))) > 0.001 {
							t.Errorf("group %s does not occupy its inset width %g: %+v", id, width, n)
						}
					}
					checkGroup(leftScope, area.LeftInset)
					checkGroup(rightScope, area.RightInset)
					ids := [...]string{leftScope + "/minimize", rightScope + "/maximize", closeID, rightScope + "/close-2"}
					icons := [...]text.Icon{text.IconGNOMEMinimize, maxIcon, text.IconGNOMEClose, text.IconGNOMEClose}
					if len(f.scene.Glyphs) != len(ids) || len(f.scene.Quads) != len(ids) {
						t.Errorf("got %d glyphs and %d quads, want %d of each", len(f.scene.Glyphs), len(f.scene.Quads), len(ids))
						return
					}
					for i, id := range ids {
						n := f.byID.get(id)
						if n == nil || n.focusable || absDiff(n.bounds.Width, style.ButtonWidth())*scale > 1 {
							t.Errorf("unexpected caption button %s: %+v", id, n)
							continue
						}
						g := f.scene.Glyphs[i]
						r := n.bounds
						size := 16 * scale
						x := float32(math.Floor(float64(r.X*scale + (r.Width*scale-size)/2)))
						y := float32(math.Floor(float64(r.Y*scale + (r.Height*scale-size)/2)))
						if g.Key != text.CaptionGlyphKey(icons[i], scale) || g.Key.Size != size || g.X != x || g.Y != y {
							t.Errorf("%s glyph = %+v, want icon %d at (%g, %g), size %g", id, g, icons[i], x, y, size)
						}
						if id != closeID {
							continue
						}
						fg := h.app.theme.Text
						if want := toSceneColor(fg, glyphAlpha); g.Color != want {
							t.Errorf("close glyph color = %+v, want %+v", g.Color, want)
						}
						diameter := platform.GNOMECaptionButtonDiameter * scale
						bounds := scene.Rect{X: (r.X+r.Width/2)*scale - diameter/2, Y: (r.Y+r.Height/2)*scale - diameter/2, W: diameter, H: diameter}
						q := f.scene.Quads[i]
						if q.Fill != toSceneColor(fg, circleAlpha) || q.Radii != scene.UniformRadii(diameter/2) ||
							q.Bounds.W != diameter || q.Bounds.H != diameter ||
							absDiff(q.Bounds.X, bounds.X) > 0.001 || absDiff(q.Bounds.Y, bounds.Y) > 0.001 {
							t.Errorf("close circle = %+v, want %+v with alpha %g", q, bounds, circleAlpha)
						}
					}
				})
			}
			check(text.IconGNOMEMaximize, 0.10, 1)
			h.do(func() {
				sim.maximized = true
				(*platformHandler)(h.w).TitleBarChanged()
			})
			if n := h.Find(rightScope + "/maximize"); n == nil || n.Label != "Restore" {
				t.Fatalf("maximized caption = %+v", n)
			}
			check(text.IconGNOMERestore, 0.10, 1)
			center, err := h.center(closeID)
			must(t, err)
			h.HoverAt(center.X, center.Y)
			check(text.IconGNOMERestore, 0.15, 1)
			h.PressAt(center.X, center.Y)
			check(text.IconGNOMERestore, 0.30, 1)
			h.ReleaseAt(center.X, center.Y)
			h.HoverAt(200, 100)
			h.do(func() { (*platformHandler)(h.w).FocusChanged(false) })
			check(text.IconGNOMERestore, 0.05, 0.5)
			noErrors(t, h)
		})
	}
}

func TestWindowControlsWindowBorder(t *testing.T) {
	contentColor, popupColor := RGB(0xaa3300), RGB(0x2288ee)
	popup := true
	v := newView(func(*Cx) Element {
		d := Dialog("modal").Title("Modal").Confirm("OK", nil)
		if popup {
			d.Content(Anchored(Button("popup", "Popup").Width(50).Height(40).Background(popupColor).
				OnClick(func(*Cx) {})).Position(0, 0))
		}
		return Div().SizeFull().Background(contentColor).Child(d)
	})
	sim := &headlessTitleBar{controlStyle: platform.WindowControlStyleGNOME,
		left: []platform.WindowControl{platform.WindowControlClose}, border: true}
	h := NewHeadless(v, HeadlessOptions{
		Width: 321, Height: 242, Scale: 1.25, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: platform.LinuxTitleBarStandardHeight}, titleBar: sim,
		verifyIncremental: true, OnCloseRequest: func(*Cx) bool { return false },
	})
	defer h.Close()
	check := func(hasBorder, hasPopup bool) {
		t.Helper()
		h.do(func() {
			sc := h.w.presented.scene
			content, scrim, button, border, popup := -1, -1, -1, -1, -1
			for i, q := range sc.Quads {
				switch {
				case q.Fill == toSceneColor(contentColor, 1):
					content = i
				case q.Fill == toSceneColor(RGBA(0, 0.35), 1):
					scrim = i
				case q.Radii == scene.UniformRadii(platform.GNOMECaptionButtonDiameter*1.25/2):
					button = i
				case q.BorderColor == toSceneColor(h.app.theme.Border, 1) &&
					q.Bounds == (scene.Rect{W: float32(sc.Width), H: float32(sc.Height)}):
					if q.BorderWidth != 1 || q.Fill.A != 0 || q.Radii != ([4]float32{}) {
						t.Errorf("window border must be a one-device-pixel outline: %+v", q)
					}
					border = i
				case q.Fill == toSceneColor(popupColor, 1):
					popup = i
				}
			}
			if hasBorder != (border >= 0) || hasPopup && popup < 0 ||
				hasBorder && !(0 <= content && content < scrim && scrim < button && button < border && (!hasPopup || border < popup)) {
				t.Errorf("border=%v popup=%v: quad indexes content/scrim/button/border/popup = %d/%d/%d/%d/%d",
					hasBorder, hasPopup, content, scrim, button, border, popup)
			}
		})
	}
	check(true, true)
	// Point{10, 0.5} sits on the 1-device-pixel top window border (y < 0.8),
	// inside the GNOME close button slot (x < 37), and inside the straight top
	// edge of the default Radius(6) popup button (x > 6).
	checkWindowRegionAndPress(t, h, "popup above border", Point{10, 0.5}, platform.WindowRegionClient, "")
	// Point{0.5, 0.5} falls outside the popup button's Radius(6) corner, so
	// per ADR-057 §9.1 it passes through to the close button underneath.
	checkWindowRegionAndPress(t, h, "popup rounded corner passthrough", Point{0.5, 0.5}, platform.WindowRegionClose,
		windowControlsScope+"/window-controls-left/close")
	update(h, v, func() { popup = false })
	check(true, false)
	checkWindowRegionAndPress(t, h, "border over button edge", Point{10, 0.5}, platform.WindowRegionClose,
		windowControlsScope+"/window-controls-left/close")
	h.do(func() {
		sim.maximized = true
		(*platformHandler)(h.w).TitleBarChanged()
	})
	check(false, false)
	h.do(func() {
		sim.maximized = false
		(*platformHandler)(h.w).TitleBarChanged()
	})
	check(true, false)
	h.do(func() {
		sim.border = false
		(*platformHandler)(h.w).TitleBarChanged()
	})
	check(false, false)
	noErrors(t, h)
}
