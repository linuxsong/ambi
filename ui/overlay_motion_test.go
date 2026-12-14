package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestBuiltinPopupMotion(t *testing.T) {
	for _, tc := range []struct {
		name, popup, item, itemRole string
	}{
		{"menu", "menu", "menu/item0", string(RoleMenuItem)},
		{"select", "options", "options/opt0", string(RoleButton)},
		{"searchable select", "/select-popup", "options/opt0", string(RoleButton)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chosen, behind := 0, 0
			v := newView(func(*Cx) Element {
				var trigger Element
				switch tc.name {
				case "menu":
					trigger = Button("trigger", "Choose").Absolute().Bottom(4).Left(10).Width(100).
						Menu(MenuItem{Title: "One", OnSelect: func(*Cx) { chosen++ }})
				default:
					selectControl := Select("trigger", []string{"One", "Two"}, 1).Absolute().Bottom(4).Left(10).Width(100).Transition(0).
						OnChange(func(*Cx, int) { chosen++ })
					if tc.name == "searchable select" {
						selectControl.Searchable()
					}
					trigger = selectControl
				}
				return Div().ID("root").SizeFull().Child(
					Div().ID("behind").Absolute().Inset(0).OnClick(func(*Cx) { behind++ }), trigger,
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) {
				th := LightTheme()
				th.DurationFast, th.EasingEnter, th.EasingExit = 80*time.Millisecond, Linear, Linear
				a.SetTheme(th)
			})
			const trigger = "root/trigger"
			popup := trigger + "/" + tc.popup
			item := trigger + "/" + tc.item
			h.Focus(trigger)
			must(t, h.Press("enter"))
			rev := h.Rev()
			knob := h.Find(trigger)
			n := h.Find(item)
			if knob == nil || knob.Expanded == nil || !*knob.Expanded || n == nil || n.Role != tc.itemRole || n.Bounds[1] >= knob.Bounds[1] {
				t.Fatalf("opening semantics: trigger %+v, item %+v", knob, n)
			}
			if tc.name == "searchable select" && (h.Focused() != trigger+"/search" || h.Find(popup) != nil) {
				t.Fatalf("searchable popup exposed its animation ID or changed the search path: focus %q", h.Focused())
			}
			h.Advance(40 * time.Millisecond)
			h.do(func() {
				f := h.w.presented
				n := f.byID.get(popup)
				if n == nil {
					t.Error("no popup for motion")
					return
				}
				fx, moving := f.motionOf(n)
				x, y := n.style.effectOrigin()
				if !moving || !close01(fx.alpha, 0.5) || !close01(fx.scale, 0.985) || fx.shift.Y != 2 || x != 0.5 || y != 1 {
					t.Errorf("upward popup midpoint: %+v about %v,%v", fx, x, y)
				}
			})
			if got := h.Find(item); h.Rev() != rev || got == nil || got.Bounds != n.Bounds {
				t.Fatalf("enter changed the semantic revision or bounds: %d -> %d, %+v", rev, h.Rev(), got)
			}
			h.Advance(40 * time.Millisecond)
			c := h.Agent()
			_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract, agent.CapMutate}})
			must(t, err)
			obs, err := c.Observe(agent.ObserveParams{})
			must(t, err)
			_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: item, Op: agent.OpActivate})
			must(t, err)
			if chosen != 1 || h.Find(item) != nil || h.Focused() != trigger {
				t.Fatalf("activation did not close and restore focus immediately: chose %d, item %+v, focus %q", chosen, h.Find(item), h.Focused())
			}
			h.ClickAt(n.Bounds[0]+n.Bounds[2]/2, n.Bounds[1]+n.Bounds[3]/2)
			if behind != 1 {
				t.Fatal("a closing popup intercepted a pointer click")
			}
			rev = h.Rev()
			h.Advance(40 * time.Millisecond)
			h.do(func() {
				f := h.w.presented
				fades := 0
				for _, l := range f.scene.Layers {
					if close01(l.Opacity, 0.5) && l.Scale == 1 {
						fades++
					}
				}
				if fades != 1 || !f.repainted {
					t.Errorf("close midpoint: %d purely faded groups, repainted %v", fades, f.repainted)
				}
			})
			if h.Rev() != rev {
				t.Fatal("exit changed the semantic revision")
			}
			h.Advance(40 * time.Millisecond)
			if h.Animating() {
				t.Fatal("popup exit did not settle")
			}
			noErrors(t, h)
		})
	}
}

func TestDialogStopsHoverTooltipAndCursorAtModalBoundary(t *testing.T) {
	var open bool
	var moves, leaves, inside int
	v := newView(func(*Cx) Element {
		root := Div().ID("bg").SizeFull().Cursor(CursorGrab).Tooltip("Background").
			OnPointerMove(func(*Cx, PointerEvent) bool { moves++; return false }).
			OnPointerLeave(func(*Cx, PointerEvent) { leaves++ })
		if open {
			root.Child(Dialog("dlg").Content(Div().ID("panel").Height(120).
				OnPointerMove(func(*Cx, PointerEvent) bool { inside++; return false })))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	h.SetWindowActive(true)
	h.HoverAt(320, 240)
	h.Advance(tooltipDelay - time.Millisecond)
	cursor := func() platform.Cursor { return fw.cursors[len(fw.cursors)-1] }
	if moves != 1 || leaves != 0 || h.w.tipCandidate != "bg" || cursor() != platform.CursorGrab {
		t.Fatalf("initial hover: moves %d leaves %d tip %q cursor %v", moves, leaves, h.w.tipCandidate, cursor())
	}
	moves = 0
	update(h, v, func() { open = true })
	if leaves != 1 || h.w.tipCandidate != "" || cursor() != platform.CursorDefault {
		t.Fatalf("stationary pointer: leaves %d tip %q cursor %v", leaves, h.w.tipCandidate, cursor())
	}
	h.Advance(time.Millisecond)
	if h.w.tooltip != "" {
		t.Fatalf("old tooltip appeared: %q", h.w.tooltip)
	}
	must(t, h.Hover("bg/dlg/body/panel"))
	h.Advance(tooltipDelay)
	if inside != 1 || moves != 0 || leaves != 1 || cursor() != platform.CursorDefault || h.w.tooltip != "" {
		t.Fatalf("inside %d moves %d leaves %d cursor %v tooltip %q", inside, moves, leaves, cursor(), h.w.tooltip)
	}
	noErrors(t, h)
}

func TestTooltipTimerLifecycle(t *testing.T) {
	var removed bool
	v := newView(func(*Cx) Element {
		root := Div().Column().Child(Button("a", "A").Tooltip("First"))
		if !removed {
			root.Child(Button("b", "B").Tooltip("Second"))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()
	check := func(candidate, shown string, timers int) {
		t.Helper()
		if h.w.tipCandidate != candidate || h.w.tooltip != shown || len(h.app.timers) != timers {
			t.Fatalf("candidate %q tooltip %q timers %d, want %q %q %d",
				h.w.tipCandidate, h.w.tooltip, len(h.app.timers), candidate, shown, timers)
		}
	}
	// Default headless windows allow hover until their first focus notification.
	must(t, h.Hover("a"))
	check("a", "", 1)
	h.do(h.w.hideTooltip)
	check("a", "", 0)
	h.SetWindowActive(false)
	check("", "", 0)

	h.SetWindowActive(true)
	must(t, h.Hover("a"))
	check("a", "", 1)
	h.Advance(tooltipDelay - time.Millisecond)
	h.SetWindowActive(false)
	check("", "", 0)
	h.Advance(time.Millisecond)
	must(t, h.Hover("b"))
	h.Advance(tooltipDelay)
	check("", "", 0)

	h.SetWindowActive(true)
	must(t, h.Hover("a"))
	check("a", "", 1)
	stale := h.app.timers[0].fn
	for _, id := range []string{"b", "a", "b", "a"} {
		must(t, h.Hover(id))
		check(id, "", 1)
	}
	h.do(stale) // A callback already queued before cancellation.
	check("a", "", 1)
	h.Advance(tooltipDelay)
	check("a", "a", 0)
	h.SetWindowActive(false)
	check("", "", 0)

	h.SetWindowActive(true)
	must(t, h.Hover("b"))
	check("b", "", 1)
	update(h, v, func() { removed = true })
	check("", "", 0)
	must(t, h.Hover("a"))
	check("a", "", 1)
	h.do(func() { h.Window().Close() })
	check("", "", 0)
	noErrors(t, h)
}

func TestTooltipMotion(t *testing.T) {
	clicked := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Button("trigger", "Help").Tooltip("More about help"),
			Button("behind", "Behind").OnClick(func(*Cx) { clicked++ }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionWithoutMovement)
	fill := LightTheme().Text
	must(t, h.Hover("root/trigger"))
	h.Advance(tooltipDelay - time.Millisecond)
	if len(quads(h, fill)) != 0 {
		t.Fatal("tooltip appeared before its hover delay")
	}
	h.Advance(time.Millisecond)
	rev := h.Rev()
	h.Advance(defaultDurationFast / 2)
	if q := quadOf(t, h, fill); !close01(q.Fill.A, 0.875) || !h.Animating() {
		t.Fatalf("tooltip did not fade in at the hover deadline: %+v", q)
	}
	if n := h.Find("root/trigger"); n.Description != "More about help" || rev != h.Rev() {
		t.Fatalf("tooltip anchor or semantic revision changed during fade: %+v", n)
	}
	h.Advance(defaultDurationFast / 2)
	must(t, h.Click("root/behind"))
	if clicked != 1 {
		t.Fatal("the visible tooltip intercepted input")
	}
	h.Advance(defaultDurationFast / 2)
	if q := quadOf(t, h, fill); !close01(q.Fill.A, 0.875) {
		t.Fatalf("dismissed tooltip did not fade out: %+v", q)
	}
	h.Advance(defaultDurationFast / 2)
	if len(quads(h, fill)) != 0 || h.Animating() {
		t.Fatal("tooltip exit did not settle")
	}
	noErrors(t, h)
}

func TestPopupGhostBehindLiveLayer(t *testing.T) {
	show := false
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().Child(
			Button("trigger", "Open").Menu(MenuItem{Title: "Replace", OnSelect: func(*Cx) { show = true }}),
		)
		if show {
			root.Child(Anchored(Div().ID("replacement").Width(160).Height(40).Background(red)).Position(0, 34))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{
		Width: 400, Height: 240, ManualClock: true, verifyIncremental: true,
		TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: platform.LinuxTitleBarStandardHeight},
		titleBar: &headlessTitleBar{border: true},
	})
	defer h.Close()
	h.Run(func(a *App) {
		th := LightTheme()
		th.Surface = blue
		a.SetTheme(th)
	})
	h.Focus("root/trigger")
	must(t, h.Press("enter"))
	h.Advance(defaultDurationFast)
	must(t, h.Press("enter"))
	h.Advance(defaultDurationFast / 2)
	h.do(func() {
		border, ghost, live := -1, -1, -1
		for i, q := range h.w.presented.scene.Quads {
			switch {
			case q.BorderWidth == 1 && q.Bounds == (scene.Rect{W: 400, H: 240}):
				border = i
			case q.Fill == toSceneColor(blue, 1) && q.Bounds.Y >= 34:
				ghost = i
			case q.Fill == toSceneColor(red, 1):
				live = i
			}
		}
		if border < 0 || ghost <= border || live <= ghost {
			t.Errorf("popup ghost must paint between the window border and its replacement: border %d, ghost %d, live %d", border, ghost, live)
		}
	})
	noErrors(t, h)
}

func TestSubmenuGhostAboveLiveParent(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(Button("trigger", "Open").Menu(
			MenuItem{Title: "Parent", Items: []MenuItem{{Title: "Child"}}},
		))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Focus("root/trigger")
	must(t, h.Press("enter"))
	h.Advance(defaultDurationFast)
	must(t, h.Press("right"))
	h.Advance(defaultDurationFast)
	const parent = "root/trigger/menu"
	const submenu = parent + "/item0/menu"
	n, child := h.Find(parent), h.Find(submenu)
	if n == nil || child == nil {
		t.Fatalf("open submenu: parent %+v, child %+v", n, child)
	}
	must(t, h.Press("left"))
	h.Advance(defaultDurationFast / 2)
	if h.Find(parent) == nil || h.Find(submenu) != nil {
		t.Fatal("closing the submenu must leave its parent interactive")
	}
	quads := quads(h, LightTheme().Surface)
	parentAt, childAt := -1, -1
	for i, q := range quads {
		bounds := [4]float32{q.Bounds.X, q.Bounds.Y, q.Bounds.W, q.Bounds.H}
		switch bounds {
		case n.Bounds:
			parentAt = i
		case child.Bounds:
			childAt = i
		}
	}
	if parentAt < 0 || childAt <= parentAt {
		t.Fatalf("submenu ghost must be above its surviving parent: parent %d, child %d", parentAt, childAt)
	}
	noErrors(t, h)
}

func TestMenuReopenDuringFade(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(Button("trigger", "Open").Menu(MenuItem{Title: "Item"}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	menu := func() scene.Quad {
		t.Helper()
		var visible []scene.Quad
		for _, q := range quads(h, LightTheme().Surface) {
			if q.Bounds.Y >= 29 {
				visible = append(visible, q)
			}
		}
		if len(visible) != 1 {
			t.Fatalf("got %d menu surfaces, want one", len(visible))
		}
		return visible[0]
	}
	h.Focus("root/trigger")
	must(t, h.Press("enter"))
	h.Advance(defaultDurationFast / 2)
	enter := menu()
	must(t, h.Press("escape"))
	h.Advance(defaultDurationFast / 2)
	last := menu()
	if last.Bounds != enter.Bounds || last.Fill.A >= enter.Fill.A || h.Find("root/trigger/menu") != nil {
		t.Fatalf("closing menu changed its geometry or remained interactive: enter %+v, exit %+v", enter, last)
	}
	must(t, h.Press("enter"))
	if next := menu(); next.Bounds != last.Bounds || !close01(next.Fill.A, last.Fill.A) || h.Focused() != "root/trigger/menu" {
		t.Fatalf("reopen did not resume the exit sample: last %+v, next %+v, focus %s", last, next, h.Focused())
	}
	h.Advance(defaultDurationFast)
	if next := menu(); next.Fill.A != 1 || h.Animating() {
		t.Fatalf("reopened menu did not finish: %+v", next)
	}
	noErrors(t, h)
}

func TestDialogScrimMotion(t *testing.T) {
	for _, mode := range motionModes {
		t.Run(mode.name, func(t *testing.T) {
			v := &dialogView{dismiss: true}
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, mode.mode)
			h.Focus("root/open")
			must(t, h.Press("enter"))
			n := h.Find("root/dlg")
			if n == nil || !n.Modal || n.Label != "Rename" || h.Focused() != "root/dlg/confirm" {
				t.Fatalf("first-frame dialog: %+v, focus %q", n, h.Focused())
			}
			rev := h.Rev()
			if mode.mode == platform.MotionInstant {
				if q := quadOf(t, h, Black); !close01(q.Fill.A, 0.35) || h.Animating() {
					t.Fatalf("instant scrim: %+v", q)
				}
			} else {
				if len(quads(h, Black)) != 0 {
					t.Fatal("the scrim did not begin transparent")
				}
				h.Advance(defaultDurationFast / 2)
				if q := quadOf(t, h, Black); !close01(q.Fill.A, 0.35*0.875) || q.Bounds.W != 600 || q.Bounds.H != 400 {
					t.Fatalf("scrim fill sampling: %+v", q)
				}
				h.do(func() {
					for _, l := range h.w.presented.scene.Layers {
						if l.Bounds.W >= 600 && l.Bounds.H >= 400 {
							t.Error("scrim allocated a full-window group")
						}
					}
				})
				h.Advance(defaultDurationFast / 2)
				if q := quadOf(t, h, Black); !close01(q.Fill.A, 0.35) || !h.Animating() {
					t.Fatalf("scrim should finish before the card: %+v", q)
				}
			}
			if n2 := h.Find("root/dlg"); n2.Bounds != n.Bounds || h.Rev() != rev {
				t.Fatalf("dialog bounds or revision changed during animation: %+v", n2)
			}
			must(t, h.Press("escape"))
			if h.Find("root/dlg") != nil || h.Focused() != "root/open" {
				t.Fatalf("dialog close did not restore focus: %q", h.Focused())
			}
			noErrors(t, h)
		})
	}
}
