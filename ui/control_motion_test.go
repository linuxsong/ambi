package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestSwitchMotion(t *testing.T) {
	on := false
	root := newView(func(*Cx) Element {
		return Div().ID("root").Padding(10).Child(Checkbox("switch", on).Text("Wi-Fi").Switch().OnToggle(func(_ *Cx, checked bool) {
			on = checked
		}))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 180, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.DurationFast, theme.EasingStandard = 80*time.Millisecond, Linear
	h.Run(func(a *App) { a.SetTheme(theme) })
	knob := func() float32 { return quadOf(t, h, White).Bounds.X }
	track := func(want Color) { quadOf(t, h, want) }
	start := knob()
	toggle := func(want bool) {
		t.Helper()
		if err := h.Click("root/switch"); err != nil {
			t.Fatal(err)
		}
		n := h.Find("root/switch")
		if n.Role != string(RoleSwitch) || n.Label != "Wi-Fi" || n.Checked == nil || *n.Checked != want {
			t.Fatalf("switch semantic node %+v", n)
		}
	}
	track(theme.BorderStrong)
	toggle(true)
	if knob() != start || !h.Animating() {
		t.Fatal("the checked switch did not begin motion at the prior position")
	}
	renders, layouts, _ := frameWork(h)
	rev := h.Rev()
	h.Advance(40 * time.Millisecond)
	if r, l, repaint := frameWork(h); r != renders || l != layouts || !repaint || h.Rev() != rev {
		t.Fatalf("switch frame built or changed semantics: %d/%d %v %d", r, l, repaint, h.Rev())
	}
	track(theme.BorderStrong.Mix(theme.AccentFill, 0.5))
	middle := knob()
	if middle != start+7 {
		t.Fatalf("thumb halfway = %v, want %v", middle, start+7)
	}
	toggle(false)
	if knob() != middle {
		t.Fatal("reversing the thumb jumped")
	}
	h.Advance(80 * time.Millisecond)
	if knob() != start || h.Animating() {
		t.Fatal("switch did not settle after reversing")
	}
	client, revision := agentHello(t, h, agent.CapMutate)
	if _, err := client.Act(agent.ActParams{Rev: revision, Target: "root/switch", Op: agent.OpToggle}); err != nil || !on {
		t.Fatalf("Agent toggle: %v, checked %v", err, on)
	}
	h.Advance(20 * time.Millisecond)
	setTestMotionMode(h, platform.MotionWithoutMovement)
	if knob() != start+14 || !h.Animating() {
		t.Fatal("reducing movement did not snap the thumb and keep the color transition")
	}
	track(theme.BorderStrong.Mix(theme.AccentFill, 0.25))
	setTestMotionMode(h, platform.MotionInstant)
	track(theme.AccentFill)
	if h.Animating() {
		t.Fatal("instant mode left an active switch animation")
	}
	noErrors(t, h)
}

func TestTabIndicatorMotion(t *testing.T) {
	selected := "short"
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Tabs("tabs", selected).Tab("short", "One").Tab("long", "The wider tab").OnSelect(func(_ *Cx, key string) { selected = key }),
			Div().ID("hover").Size(30).Transition(120*time.Millisecond).Background(red).HoverStyle(func(s *Style) { s.Background(blue) }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.EasingStandard, theme.DurationMedium = Linear, 160*time.Millisecond
	h.Run(func(a *App) { a.SetTheme(theme) })
	line := func() scene.Rect { return quadOf(t, h, theme.Accent).Bounds }
	start := line()
	if err := h.Click("root/tabs/long"); err != nil {
		t.Fatal(err)
	}
	long := h.Find("root/tabs/long")
	if selected != "long" || !long.Selected || line() != start {
		t.Fatalf("tab state %+v, first indicator frame %+v", long, line())
	}
	rev := h.Rev()
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	h.Advance(80 * time.Millisecond)
	middle := line()
	if _, _, repaint := frameWork(h); !repaint || h.Rev() != rev {
		t.Fatal("resident Tabs blocked color-only hover or modified semantics")
	}
	if !close01(middle.X, (start.X+long.Bounds[0])/2) || !close01(middle.W, (start.W+long.Bounds[2])/2) {
		t.Fatalf("indicator halfway = %+v, start %+v, destination %v", middle, start, long.Bounds)
	}
	if err := h.Press("left"); err != nil {
		t.Fatal(err)
	}
	if selected != "short" || line() != middle {
		t.Fatal("keyboard selection did not reverse the indicator from its current sample")
	}
	setTestMotionMode(h, platform.MotionWithoutMovement)
	if line() != start {
		t.Fatalf("reducing movement did not snap the indicator: %+v", line())
	}
	h.Advance(200 * time.Millisecond)
	if h.Animating() {
		t.Fatal("Tabs or the unrelated hover left the clock running")
	}
	noErrors(t, h)
}

func TestFocusRingMotion(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").Row().Padding(10).Gap(12).Child(Button("first", "First"), Button("second", "Second"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 90, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.DurationFast, theme.EasingExit = 80*time.Millisecond, Linear
	h.Run(func(a *App) { a.SetTheme(theme) })
	rings := func() map[float32]float32 {
		out := map[float32]float32{}
		h.do(func() {
			for _, q := range h.w.presented.scene.Quads {
				if c := q.BorderColor; c.R == theme.Focus.R && c.G == theme.Focus.G && c.B == theme.Focus.B {
					out[q.Bounds.X] = c.A
				}
			}
		})
		return out
	}
	h.Focus("root/first")
	first := h.Find("root/first").Bounds[0] - 2
	second := h.Find("root/second").Bounds[0] - 2
	if r := rings(); len(r) != 1 || r[first] != theme.Focus.A {
		t.Fatalf("initial rings %v", r)
	}
	if err := h.Press("tab"); err != nil {
		t.Fatal(err)
	}
	if r := rings(); h.Focused() != "root/second" || len(r) != 2 || r[first] != theme.Focus.A || r[second] != theme.Focus.A {
		t.Fatalf("rings on focus handover %v, focus %s", r, h.Focused())
	}
	setTestMotionMode(h, platform.MotionWithoutMovement)
	renders, layouts, _ := frameWork(h)
	rev := h.Rev()
	h.Advance(40 * time.Millisecond)
	if r := rings(); len(r) != 2 || !close01(r[first], theme.Focus.A/2) || r[second] != theme.Focus.A {
		t.Fatalf("rings halfway %v", r)
	}
	if r, l, repaint := frameWork(h); r != renders || l != layouts || !repaint || h.Rev() != rev {
		t.Fatalf("focus fade rebuilt or changed semantics: %d/%d %v %d", r, l, repaint, h.Rev())
	}
	h.Advance(40 * time.Millisecond)
	if r := rings(); len(r) != 1 || r[second] != theme.Focus.A || h.Animating() {
		t.Fatalf("rings after fade %v", r)
	}
	h.ClickAt(240, 70)
	if r := rings(); h.Focused() != "" || len(r) != 1 || r[second] != theme.Focus.A {
		t.Fatalf("rings on mouse blur %v, focus %s", r, h.Focused())
	}
	setTestMotionMode(h, platform.MotionInstant)
	if r := rings(); len(r) != 0 || h.Animating() {
		t.Fatalf("instant mode retained rings %v", r)
	}
	noErrors(t, h)
}

func TestFocusRingMotionForListCursorAndLink(t *testing.T) {
	var selected Selection
	items := []string{"one", "two", "three"}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Padding(10).Gap(10).Child(
			List("list", Slice(items, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				return Text(s)
			}).Selection(&selected).RowHeight(24).Height(80),
			Rich(Span("Follow link").Link(func(*Cx) {})).ID("links"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 140, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	ringsAt := func(y float32) float32 {
		var alpha float32
		h.do(func() {
			for _, q := range h.w.presented.scene.Quads {
				if c := q.BorderColor; q.Bounds.Y == y && c.R == theme.Focus.R && c.G == theme.Focus.G && c.B == theme.Focus.B {
					alpha = c.A
				}
			}
		})
		return alpha
	}
	h.Focus("root/list")
	must(t, h.Press("home"))
	oneY := h.Find("root/list/one").Bounds[1] + 1
	twoY := h.Find("root/list/two").Bounds[1] + 1
	if ringsAt(oneY) != theme.Focus.A {
		t.Fatal("cursor ring missing from first row")
	}
	must(t, h.Press("down"))
	if ringsAt(oneY) != theme.Focus.A || ringsAt(twoY) != theme.Focus.A {
		t.Fatal("old and new cursor rings missing during handover")
	}
	h.Advance(60 * time.Millisecond)
	if alpha := ringsAt(oneY); !close01(alpha, theme.Focus.A*0.875) || ringsAt(twoY) != theme.Focus.A {
		t.Fatalf("old cursor alpha %v, new cursor alpha %v", alpha, ringsAt(twoY))
	}
	link := "root/links/link0"
	linkY := h.Find(link).Bounds[1]
	h.Focus(link)
	if ringsAt(linkY) != theme.Focus.A || ringsAt(twoY) != theme.Focus.A {
		t.Fatal("link did not appear at full opacity while the cursor ring fades")
	}
	h.Advance(120 * time.Millisecond)
	if ringsAt(twoY) != 0 || ringsAt(linkY) != theme.Focus.A || h.Animating() {
		t.Fatal("cursor ring did not settle after focus moved to the link")
	}
	noErrors(t, h)
}

// Switch, Tabs and Menu keep their semantic state while a new window
// direction relays out the controls in the middle of their transitions.
func TestControlMotionAcrossLayoutDirectionChange(t *testing.T) {
	checked, selected, chosen := false, "first", 0
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Checkbox("switch", checked).Switch().Text("Wi-Fi").OnToggle(func(_ *Cx, on bool) { checked = on }),
			Tabs("tabs", selected).Tab("first", "Short").Tab("second", "A wider tab").OnSelect(func(_ *Cx, key string) { selected = key }),
			Button("trigger", "Menu").Menu(MenuItem{Title: "Choose", OnSelect: func(*Cx) { chosen++ }}),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.DurationFast, theme.DurationMedium = 100*time.Millisecond, 160*time.Millisecond
	h.Run(func(a *App) { a.SetTheme(theme) })
	knob := func() (x float32) {
		t.Helper()
		h.do(func() {
			for _, q := range h.w.presented.scene.Quads {
				if q.Fill == toSceneColor(theme.Knob, 1) && scene.NormalizeRadii(q.Bounds, q.Radii) == scene.UniformRadii(7) && q.Bounds.H == 14 {
					x = q.Bounds.X
					return
				}
			}
			t.Error("no switch knob painted")
		})
		return
	}
	for i, d := range []LayoutDirection{LayoutDirectionRightToLeft, LayoutDirectionLeftToRight} {
		key := "second"
		if i == 1 {
			key = "first"
		}
		switchStart := knob()
		must(t, h.Click("root/switch"))
		must(t, h.Click("root/tabs/"+key))
		h.Focus("root/trigger")
		must(t, h.Press("enter"))
		h.Advance(30 * time.Millisecond)
		if middle := knob(); !(middle > switchStart && middle < switchStart+14) {
			t.Fatalf("steady switch animation before direction %v: %g from %g", d, middle, switchStart)
		}
		h.do(func() {
			f := h.w.presented
			bar := f.byID.get("root/tabs")
			motion, active := f.controlMotions[bar.id]
			value, _, st := motion.geometry.value(h.w.now())
			target, _ := tabIndicatorTarget(bar, f.tabIndicators[bar.nodeBuild])
			if !active || st != channelMoving || !(target[0] > value[0] && value[0] > motion.geometry.from[0]) {
				t.Errorf("steady tab animation before direction %v: target %v, current %v, from %v", d, target, value, motion.geometry.from)
			}
		})
		h.Run(func(*App) { h.Window().SetLayoutDirection(d) })
		h.Settle()
		h.do(func() {
			f := h.w.presented
			if m := f.controlMotions["root/switch"]; h.w.now().Before(m.geometry.end) {
				t.Errorf("direction %v: switch geometry still moving", d)
			}
			if _, active := f.controlMotions["root/tabs"]; active {
				t.Errorf("direction %v: tab indicator still moving", d)
			}
			popup := f.byID.get("root/trigger/menu")
			if popup == nil || popup.ts.layoutDirection != d {
				t.Errorf("direction %v: open menu did not inherit its anchor", d)
			}
		})
		if n := h.Find("root/switch"); n == nil || n.Checked == nil || *n.Checked != checked || checked != (i == 0) || selected != key || !h.Find("root/tabs/"+key).Selected {
			t.Fatalf("direction %v: switch %v, selected tab %q", d, checked, selected)
		}
		track := presentedNode(h, "root/switch").children[0].contentBox()
		if got := knob(); got != track.X {
			t.Errorf("direction %v: switch X=%g, want %g", d, got, track.X)
		}
		if focus := h.Focused(); focus != "root/trigger/menu" {
			t.Errorf("direction %v: menu focus=%q", d, focus)
		}
		h.do(func() {
			f := h.w.presented
			bar := f.byID.get("root/tabs")
			tab := f.byID.get("root/tabs/" + key)
			for _, q := range f.scene.Quads {
				if q.Fill == toSceneColor(theme.Accent, 1) && q.Bounds.H == 2 && close01(q.Bounds.X, tab.bounds.X) && close01(q.Bounds.W, tab.bounds.Width) {
					return
				}
			}
			t.Errorf("direction %v: no settled indicator at tab %+v in bar %+v", d, tab.bounds, bar.bounds)
		})
		h.Advance(time.Second)
		must(t, h.Click("root/trigger/menu/item0"))
		h.Advance(time.Second)
		if chosen != i+1 || h.Find("root/trigger/menu/item0") != nil || h.Focused() != "root/trigger" || h.Animating() {
			t.Fatalf("direction %v: menu count %d, focus %q, animating %v", d, chosen, h.Focused(), h.Animating())
		}
	}
	noErrors(t, h)
}
