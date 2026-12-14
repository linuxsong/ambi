package ui

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestInfoBarSeverities(t *testing.T) {
	for _, tc := range []struct {
		name     string
		theme    *Theme
		darkMode bool
	}{
		{"light", LightTheme(), false},
		{"dark", DarkTheme(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			specs := []struct {
				id       string
				severity InfoBarSeverity
				role     string
				icon     IconName
				color    Color
			}{
				{"info", InfoBarInformational, string(RoleStatus), IconInfo, th.Accent},
				{"ok", InfoBarSuccess, string(RoleStatus), IconCheck, th.Success},
				{"warn", InfoBarWarning, string(RoleStatus), IconWarning, th.Warning},
				{"err", InfoBarError, string(RoleAlert), IconError, th.Danger},
			}
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().Gap(8).Padding(12)
				for _, sp := range specs {
					col.Child(InfoBar(sp.id, sp.severity).Title("Title " + sp.id).Message("Details " + sp.id))
				}
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 480, verifyIncremental: true})
			defer h.Close()
			if tc.darkMode {
				h.Run(func(a *App) { a.SetTheme(th) })
			}
			noErrors(t, h)

			for _, sp := range specs {
				id := "root/" + sp.id
				sn := h.Find(id)
				wantLive := "polite"
				if sp.severity == InfoBarError {
					wantLive = "assertive"
				}
				if sn == nil || sn.Role != sp.role || sn.Label != "Title "+sp.id || sn.Live != wantLive {
					t.Fatalf("%s semantic node = %+v, want role %q label %q live %q", sp.id, sn, sp.role, "Title "+sp.id, wantLive)
				}
				// Decorative icon must not enter the semantic tree.
				for _, c := range sn.Children {
					if c.Role == string(RoleImage) {
						t.Fatalf("%s exposed decorative icon in semantic tree: %+v", sp.id, c)
					}
				}
				// AX projection preserves role, label, and derived live level.
				ax := axNode(sn, nil)
				if ax.Role != sp.role || ax.Label != "Title "+sp.id || ax.Live != wantLive {
					t.Fatalf("%s AXNode = %+v, want live %q", sp.id, ax, wantLive)
				}

				n := presentedNode(h, id)
				if n == nil || len(n.children) != 2 {
					t.Fatalf("%s lowered node = %+v", sp.id, n)
				}
				if n.style.bg != th.Surface || n.style.borderC != th.Border {
					t.Fatalf("%s surface/border = %v/%v, want %v/%v", sp.id, n.style.bg, n.style.borderC, th.Surface, th.Border)
				}
				stripe := n.children[0]
				if stripe.bounds.Width != 3 || stripe.style.bg != sp.color {
					t.Fatalf("%s stripe width=%v bg=%v, want 3/%v", sp.id, stripe.bounds.Width, stripe.style.bg, sp.color)
				}
				body := n.children[1]
				if len(body.children) < 2 || body.children[0].kind != kindIcon || body.children[0].builtInIcon() != sp.icon {
					t.Fatalf("%s body icon = %+v, want %v", sp.id, body.children, sp.icon)
				}
				if body.children[0].ts.color != sp.color {
					t.Fatalf("%s icon color = %v, want %v", sp.id, body.children[0].ts.color, sp.color)
				}
				// Painted scene contains the 3px stripe quad and the icon glyph.
				if len(quads(h, sp.color)) == 0 {
					t.Fatalf("%s missing painted stripe quad of color %v", sp.id, sp.color)
				}
			}
		})
	}
}

func TestInfoBarNamingAndWrap(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Width(240).Child(
			InfoBar("msg-only", InfoBarInformational).Message("Only a message"),
			InfoBar("empty", InfoBarWarning),
			InfoBar("wide", InfoBarSuccess).Title("Saved").Message("Short."),
			InfoBar("narrow", InfoBarError).Title("Sync failed").
				Message("Unable to reach the remote server while syncing changes across folders."),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if n := h.Find("root/msg-only"); n == nil || n.Label != "Only a message" {
		t.Fatalf("message-only label = %+v", n)
	}
	if n := h.Find("root/empty"); n == nil || n.Label != "" {
		t.Fatalf("empty InfoBar label = %+v", n)
	}

	// Title is bold and shares a row with a short message when space allows.
	wideBody := presentedNode(h, "root/wide").children[1]
	wideTextBox := wideBody.children[1]
	if len(wideTextBox.children) != 2 {
		t.Fatalf("wide textBox children = %d", len(wideTextBox.children))
	}
	titleNode, shortMsgNode := wideTextBox.children[0], wideTextBox.children[1]
	if titleNode.ts.weight != Bold {
		t.Fatalf("title font weight = %v, want Bold", titleNode.ts.weight)
	}
	if shortMsgNode.bounds.X <= titleNode.bounds.X {
		t.Fatalf("short message did not stay on the same row: title=%v msg=%v", titleNode.bounds, shortMsgNode.bounds)
	}

	// Long message wraps below/across lines instead of truncating.
	narrowTextBox := presentedNode(h, "root/narrow").children[1].children[1]
	narrowMsg := narrowTextBox.children[1]
	if narrowMsg.ts.truncate || narrowMsg.ts.maxLines != 0 {
		t.Fatalf("message truncate/maxLines = %v/%d, want false/0", narrowMsg.ts.truncate, narrowMsg.ts.maxLines)
	}
	if narrowMsg.para == nil || len(narrowMsg.para.Lines) < 2 {
		t.Fatalf("long message did not wrap in narrow container: para=%+v", narrowMsg.para)
	}
}

func TestInfoBarCloseAndKeyboard(t *testing.T) {
	hasClose := false
	keepOpen := true
	closes := 0
	var barRef Ref
	v := newView(func(*Cx) Element {
		col := Div().ID("root").Column().Gap(8).Child(Button("before", "Before"))
		bar := InfoBar("bar", InfoBarWarning).Title("Warning").Message("Disk almost full").
			Button("Fix", func(*Cx) {}).Ref(&barRef)
		if hasClose {
			bar.OnClose(func(*Cx) { closes++ })
		}
		if keepOpen {
			col.Child(bar)
		}
		col.Child(Button("after", "After"))
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if h.Find("root/bar/close") != nil {
		t.Fatal("close button present without OnClose")
	}

	// Tab skips the InfoBar itself and visits its action button only.
	h.Focus("root/before")
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "root/bar/action" {
		t.Fatalf("Tab from before went to %q, want root/bar/action", got)
	}
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "root/after" {
		t.Fatalf("Tab from action went to %q, want root/after", got)
	}

	// Enabling OnClose adds the focusable close button with label "Dismiss".
	update(h, v, func() { hasClose = true })
	closeNode := h.Find("root/bar/close")
	if closeNode == nil || closeNode.Role != string(RoleButton) || closeNode.Label != "Dismiss" {
		t.Fatalf("close node = %+v", closeNode)
	}

	// Tab reaches action then close then after.
	h.Focus("root/before")
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "root/bar/action" {
		t.Fatalf("Tab 1 = %q", got)
	}
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "root/bar/close" {
		t.Fatalf("Tab 2 = %q", got)
	}
	must(t, h.Press("tab"))
	if got := h.Focused(); got != "root/after" {
		t.Fatalf("Tab 3 = %q", got)
	}

	// Clicking or pressing Enter/Space calls OnClose once; InfoBar stays visible if app keeps rendering it.
	must(t, h.Click("root/bar/close"))
	if closes != 1 || h.Find("root/bar") == nil {
		t.Fatalf("after click: closes=%d bar=%+v", closes, h.Find("root/bar"))
	}
	h.Focus("root/bar/close")
	must(t, h.Press("enter"))
	if closes != 2 {
		t.Fatalf("after Enter: closes=%d", closes)
	}
	must(t, h.Press("space"))
	if closes != 3 {
		t.Fatalf("after Space: closes=%d", closes)
	}

	// Escape does not dismiss InfoBar, whether focus is on close or action.
	must(t, h.Press("escape"))
	h.Focus("root/bar/action")
	must(t, h.Press("escape"))
	if closes != 3 || h.Find("root/bar") == nil {
		t.Fatalf("Escape triggered OnClose: closes=%d bar=%+v", closes, h.Find("root/bar"))
	}

	// Agent with Interact only can dismiss the InfoBar.
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/bar/close", Op: agent.OpActivate})
	must(t, err)
	if closes != 4 {
		t.Fatalf("after Agent activate close: closes=%d", closes)
	}

	// Focusing the InfoBar itself is rejected (not focusable).
	h.Focus("root/bar")
	if h.Focused() == "root/bar" {
		t.Fatal("InfoBar container accepted focus")
	}
	if got := barRef.ID(); got != "root/bar" {
		t.Fatalf("barRef.ID() = %q, want root/bar", got)
	}
	noErrors(t, h)
}

var testInfoBarRetry = NewAction("test.infobar.retry", Interact)

func TestInfoBarButtonAndAction(t *testing.T) {
	clicks, actions := 0, 0
	mode := 0 // 0: closure, 1: action, 2: action replaced back by closure
	v := newView(func(*Cx) Element {
		bar := InfoBar("bar", InfoBarError).Title("Sync failed")
		switch mode {
		case 0:
			bar.Button("Initial", func(*Cx) { clicks += 100 }).
				Button("Retry", func(*Cx) { clicks++ })
		case 1:
			bar.Button("Old", func(*Cx) { clicks += 100 }).
				ButtonAction("Retry Action", testInfoBarRetry)
		case 2:
			bar.ButtonAction("Old Action", testInfoBarRetry).
				Button("Retry Closure", func(*Cx) { clicks += 10 })
		}
		return Div().ID("root").Column().Child(
			Div().ID("panel").
				On(testInfoBarRetry.Handle(func(*Cx) error { actions++; return nil })).
				Child(bar.OnClose(func(*Cx) {})),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 200, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		a.BindKeys(Key("mod-r", testInfoBarRetry))
	})
	noErrors(t, h)

	// Button closure ran the last Button setting, replacing the first.
	// An Interact-only Agent cannot activate a closure button (requires Mutate).
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/panel/bar/action", Op: agent.OpActivate}); err == nil {
		t.Fatal("Interact-only Agent activated closure button")
	}
	must(t, h.Click("root/panel/bar/action"))
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}
	h.do(func() {
		if boundIn(h.w.presented.root, testInfoBarRetry.Name()) {
			t.Fatal("boundIn reported action before ButtonAction")
		}
	})

	// Switching to ButtonAction replaces the closure and exposes the action to shortcuts and Agents.
	update(h, v, func() { mode = 1 })
	h.do(func() {
		if !boundIn(h.w.presented.root, testInfoBarRetry.Name()) {
			t.Fatal("boundIn did not find action after ButtonAction")
		}
	})
	h.Focus("root/panel/bar/close")
	must(t, h.Press("mod-r"))
	if actions != 1 || clicks != 1 {
		t.Fatalf("after shortcut inside panel: actions=%d clicks=%d", actions, clicks)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	actNode := obs.Tree.Find("root/panel/bar/action")
	if actNode == nil || actNode.Label != "Retry Action" || !slices.Contains(actNode.Actions, agent.OpActivate) {
		t.Fatalf("action node = %+v", actNode)
	}
	// ButtonAction uses the action's own capability (Interact), so Agent activates it without Mutate.
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/panel/bar/action", Op: agent.OpActivate})
	must(t, err)
	if actions != 2 || clicks != 1 || h.Find("root/panel/bar") == nil {
		t.Fatalf("after Agent activate: actions=%d clicks=%d bar=%+v", actions, clicks, h.Find("root/panel/bar"))
	}

	// Calling Button after ButtonAction replaces the action with the new closure.
	update(h, v, func() { mode = 2 })
	h.do(func() {
		if boundIn(h.w.presented.root, testInfoBarRetry.Name()) {
			t.Fatal("boundIn still found action after Button replaced ButtonAction")
		}
	})
	must(t, h.Click("root/panel/bar/action"))
	if clicks != 11 || actions != 2 {
		t.Fatalf("Button did not replace ButtonAction: clicks=%d actions=%d", clicks, actions)
	}
	noErrors(t, h)
}

func TestInfoBarContent(t *testing.T) {
	var custom Element = Text("v1.2").ID("extra")
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			InfoBar("bar", InfoBarInformational).Title("Update").Message("Ready to install").
				Content(Text("old").ID("old")).
				Content(custom).
				Button("Install", func(*Cx) {}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if h.Find("root/bar/old") != nil {
		t.Fatal("replaced content still present")
	}
	extra, act := h.Find("root/bar/extra"), h.Find("root/bar/action")
	if extra == nil || act == nil {
		t.Fatalf("missing extra/action: extra=%+v act=%+v", extra, act)
	}
	body := presentedNode(h, "root/bar").children[1]
	msgBox := body.children[1]
	if extra.Bounds[0] < msgBox.bounds.X+msgBox.bounds.Width || extra.Bounds[0] >= act.Bounds[0] {
		t.Fatalf("content order/bounds wrong: msg=%v extra=%v action=%v", msgBox.bounds, extra.Bounds, act.Bounds)
	}

	var typedNil *DivElement
	for _, cleared := range []Element{nil, typedNil} {
		update(h, v, func() { custom = cleared })
		if h.Find("root/bar/extra") != nil {
			t.Fatal("cleared content still present")
		}
	}
	noErrors(t, h)
}

func TestInfoBarMotionAndReduceMotion(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode platform.MotionMode
	}{
		{"full", platform.MotionFull},
		{"without-movement", platform.MotionWithoutMovement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shown := false
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().Padding(8)
				if shown {
					col.Child(InfoBar("bar", InfoBarSuccess).Title("Connected"))
				}
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, tc.mode)
			h.Run(func(a *App) {
				th := LightTheme()
				th.DurationFast, th.EasingEnter, th.EasingExit = 80*time.Millisecond, Linear, Linear
				a.SetTheme(th)
			})
			stripeColor := LightTheme().Success

			// Insert into an already-shown container: fades in over DurationFast.
			update(h, v, func() { shown = true })
			if h.Find("root/bar") == nil {
				t.Fatal("InfoBar did not enter semantic tree immediately")
			}
			h.Advance(40 * time.Millisecond)
			h.do(func() {
				f := h.w.presented
				n := f.byID.get("root/bar")
				fx, moving := f.motionOf(n)
				if !moving || !close01(fx.alpha, 0.5) || fx.shift != (Point{}) {
					t.Errorf("enter midpoint: moving=%v fx=%+v", moving, fx)
				}
			})
			h.Advance(40 * time.Millisecond)
			if h.Animating() {
				t.Fatal("enter did not settle")
			}

			// Remove: leaves semantic tree immediately, ghost fades out over DurationFast.
			update(h, v, func() { shown = false })
			if h.Find("root/bar") != nil {
				t.Fatal("removed InfoBar remained in semantic tree")
			}
			h.Advance(40 * time.Millisecond)
			if qs := quads(h, stripeColor); len(qs) == 0 || !h.Animating() {
				t.Fatalf("exit ghost midpoint: quads=%+v animating=%v", qs, h.Animating())
			}
			h.do(func() {
				f := h.w.presented
				fades := 0
				for _, l := range f.scene.Layers {
					if close01(l.Opacity, 0.5) && l.Scale == 1 {
						fades++
					}
				}
				if fades != 1 || !f.repainted {
					t.Errorf("exit ghost midpoint: %d faded layers, repainted=%v", fades, f.repainted)
				}
			})
			h.Advance(40 * time.Millisecond)
			if len(quads(h, stripeColor)) != 0 || h.Animating() {
				t.Fatalf("exit ghost did not settle: quads=%+v animating=%v", quads(h, stripeColor), h.Animating())
			}
			noErrors(t, h)
		})
	}
}

func TestInfoBarRTL(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Width(400).Child(
			InfoBar("ltr", InfoBarInformational).LayoutDirection(LayoutDirectionLeftToRight).
				Title("Sync").Message("Up to date").Button("Check", func(*Cx) {}).OnClose(func(*Cx) {}),
			InfoBar("rtl", InfoBarInformational).LayoutDirection(LayoutDirectionRightToLeft).
				Title("Sync").Message("Up to date").Button("Check", func(*Cx) {}).OnClose(func(*Cx) {}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 440, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	ltrBar := presentedNode(h, "root/ltr")
	ltrStripe := ltrBar.children[0]
	if ltrStripe.bounds.X != ltrBar.bounds.X+1 {
		t.Fatalf("LTR stripe X=%v, bar X=%v (want +1 inside border)", ltrStripe.bounds.X, ltrBar.bounds.X)
	}

	rtlBar := presentedNode(h, "root/rtl")
	rtlStripe := rtlBar.children[0]
	wantRight := rtlBar.bounds.X + rtlBar.bounds.Width - 1
	if gotRight := rtlStripe.bounds.X + rtlStripe.bounds.Width; gotRight != wantRight {
		t.Fatalf("RTL stripe right=%v, want %v (bar %v)", gotRight, wantRight, rtlBar.bounds)
	}
	rtlAct, rtlClose := h.Find("root/rtl/action"), h.Find("root/rtl/close")
	if rtlClose.Bounds[0] >= rtlAct.Bounds[0] {
		t.Fatalf("RTL buttons not mirrored: close=%v action=%v", rtlClose.Bounds, rtlAct.Bounds)
	}
	rtlIcon := rtlBar.children[1].children[0]
	if rtlIcon.bounds.X <= rtlAct.Bounds[0] {
		t.Fatalf("RTL icon not on start (right) side of action: icon=%v action=%v", rtlIcon.bounds, rtlAct.Bounds)
	}
}

func TestInfoBarViewReuse(t *testing.T) {
	tick := 0
	barView := newView(func(*Cx) Element {
		return Div().ID("bar-wrap").Child(
			InfoBar("bar", InfoBarSuccess).Title("Ready").Message("View reuse preserved").
				Button("Run", func(*Cx) {}).OnClose(func(*Cx) {}),
		)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Embed(barView),
			Text(string(rune('A'+tick))).ID("tick"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	viewOutput := func(v View) uint64 {
		var out uint64
		h.do(func() {
			if e := h.w.views[v]; e != nil {
				out = e.output
			}
		})
		return out
	}
	beforeOut := viewOutput(barView)
	if beforeOut == 0 {
		t.Fatal("initial barView output missing")
	}
	expectKept(t, h, root, func() { tick++ })
	if afterOut := viewOutput(barView); afterOut != beforeOut {
		t.Fatalf("barView output changed on kept frame: %d -> %d", beforeOut, afterOut)
	}
}

func TestInfoBarRenderedPixels(t *testing.T) {
	toRGB := func(c Color) [3]uint8 {
		return [3]uint8{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5)}
	}
	closeRGB := func(a, b [3]uint8, tol int) bool {
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < -tol || d > tol {
				return false
			}
		}
		return true
	}
	maxDiff := func(a, b [3]uint8) int {
		best := 0
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > best {
				best = d
			}
		}
		return best
	}
	rgbColor := func(c [3]uint8) Color {
		return Color{R: float32(c[0]) / 255, G: float32(c[1]) / 255, B: float32(c[2]) / 255, A: 1}
	}

	const scale = 2.0
	for _, tc := range []struct {
		name     string
		theme    *Theme
		darkMode bool
	}{
		{"light", LightTheme(), false},
		{"dark", DarkTheme(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			specs := []struct {
				id       string
				severity InfoBarSeverity
				color    Color
			}{
				{"info", InfoBarInformational, th.Accent},
				{"ok", InfoBarSuccess, th.Success},
				{"warn", InfoBarWarning, th.Warning},
				{"err", InfoBarError, th.Danger},
			}
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().Gap(8).Padding(12).Width(460)
				for _, sp := range specs {
					col.Child(
						InfoBar(sp.id, sp.severity).
							Title("Title "+sp.id).
							Message("Details "+sp.id).
							Button("Act", func(*Cx) {}).
							OnClose(func(*Cx) {}),
					)
				}
				col.Child(
					InfoBar("rtl", InfoBarWarning).
						LayoutDirection(LayoutDirectionRightToLeft).
						Title("Sync").
						Message("Mirrored").
						Button("Act", func(*Cx) {}).
						OnClose(func(*Cx) {}),
					Div().Width(220).Child(
						InfoBar("narrow", InfoBarError).
							Title("Sync failed").
							Message("Unable to reach the remote server while syncing changes across folders.").
							Button("Retry", func(*Cx) {}),
					),
				)
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 600, Scale: scale, verifyIncremental: true})
			defer h.Close()
			if tc.darkMode {
				h.Run(func(a *App) { a.SetTheme(th) })
			}
			noErrors(t, h)

			img, err := h.Screenshot()
			if errors.Is(err, ErrNoRenderer) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}

			atPhys := func(px, py int) [3]uint8 {
				c := img.RGBAAt(px, py)
				return [3]uint8{c.R, c.G, c.B}
			}
			atLog := func(lx, ly float32) [3]uint8 {
				return atPhys(int(math.Round(float64(lx)*scale)), int(math.Round(float64(ly)*scale)))
			}
			countTintedInk := func(b Rect, want, surf [3]uint8) int {
				x0 := int(math.Floor(float64(b.X) * scale))
				y0 := int(math.Floor(float64(b.Y) * scale))
				x1 := int(math.Ceil(float64(b.X+b.Width) * scale))
				y1 := int(math.Ceil(float64(b.Y+b.Height) * scale))
				hits := 0
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						px := atPhys(x, y)
						if maxDiff(px, want) <= 85 && maxDiff(px, surf) >= 25 {
							hits++
						}
					}
				}
				return hits
			}

			surfWant := toRGB(th.Surface)
			for _, sp := range specs {
				bar := presentedNode(h, "root/"+sp.id)
				stripe := bar.children[0]
				icon := bar.children[1].children[0]

				stripeGot := atLog(stripe.bounds.X+stripe.bounds.Width/2, stripe.bounds.Y+stripe.bounds.Height/2)
				accentWant := toRGB(sp.color)
				if !closeRGB(stripeGot, accentWant, 2) {
					t.Errorf("%s stripe pixel = %v, want %v", sp.id, stripeGot, accentWant)
				}
				// Sample Surface inside body's top padding above the icon (clear of border, stripe, icon, buttons).
				surfGot := atLog(icon.bounds.X+icon.bounds.Width/2, bar.bounds.Y+4.5)
				if !closeRGB(surfGot, surfWant, 2) {
					t.Errorf("%s surface pixel = %v, want %v", sp.id, surfGot, surfWant)
				}
				if ratio := contrastRatio(rgbColor(stripeGot), rgbColor(surfGot)); ratio < 3.0 {
					t.Errorf("%s rendered WCAG 1.4.11 contrast = %.2f < 3.0 (stripe=%v surface=%v)", sp.id, ratio, stripeGot, surfGot)
				}
				if hits := countTintedInk(icon.bounds, accentWant, surfGot); hits < 20 {
					t.Errorf("%s icon rendered only %d tinted pixels in %v (want >= 20)", sp.id, hits, icon.bounds)
				}
			}

			// RTL bar: 3px stripe rendered on the right edge, Surface on the symmetric left interior.
			rtlBar := presentedNode(h, "root/rtl")
			warnWant := toRGB(th.Warning)
			rightStripeGot := atLog(rtlBar.bounds.X+rtlBar.bounds.Width-2.5, rtlBar.bounds.Y+rtlBar.bounds.Height/2)
			if !closeRGB(rightStripeGot, warnWant, 2) {
				t.Errorf("RTL right stripe pixel = %v, want %v", rightStripeGot, warnWant)
			}
			leftSymGot := atLog(rtlBar.bounds.X+2.5, rtlBar.bounds.Y+rtlBar.bounds.Height/2)
			if !closeRGB(leftSymGot, surfWant, 2) {
				t.Errorf("RTL left symmetric interior pixel = %v, want surface %v", leftSymGot, surfWant)
			}
			rtlBody := rtlBar.children[1]
			rtlIcon := rtlBody.children[0]
			rtlAct, rtlClose := h.Find("root/rtl/action"), h.Find("root/rtl/close")
			if rtlIcon.bounds.X <= rtlAct.Bounds[0] || rtlClose.Bounds[0] >= rtlAct.Bounds[0] {
				t.Fatalf("RTL layout order wrong: close=%v action=%v icon=%v", rtlClose.Bounds, rtlAct.Bounds, rtlIcon.bounds)
			}
			if hits := countTintedInk(rtlIcon.bounds, warnWant, surfWant); hits < 20 {
				t.Errorf("RTL icon rendered only %d tinted pixels (want >= 20)", hits)
			}
			// Dismiss button must have visible non-Surface glyph ink inside its bounds.
			closeNode := rtlBody.children[len(rtlBody.children)-1]
			cx0 := int(math.Floor(float64(closeNode.bounds.X) * scale))
			cy0 := int(math.Floor(float64(closeNode.bounds.Y) * scale))
			cx1 := int(math.Ceil(float64(closeNode.bounds.X+closeNode.bounds.Width) * scale))
			cy1 := int(math.Ceil(float64(closeNode.bounds.Y+closeNode.bounds.Height) * scale))
			closeInk := 0
			for y := cy0; y < cy1; y++ {
				for x := cx0; x < cx1; x++ {
					if maxDiff(atPhys(x, y), surfWant) >= 20 {
						closeInk++
					}
				}
			}
			if closeInk < 10 {
				t.Errorf("RTL close button rendered only %d ink pixels (want >= 10)", closeInk)
			}

			// Narrow bar wraps message without truncation, overlap, or overflow.
			singleErr := presentedNode(h, "root/err")
			narrow := presentedNode(h, "root/narrow")
			if narrow.bounds.Height <= singleErr.bounds.Height+10 {
				t.Errorf("narrow wrapped height = %v, expected > single-line %v + 10", narrow.bounds.Height, singleErr.bounds.Height)
			}
			nBody := narrow.children[1]
			nTextBox := nBody.children[1]
			msgNode := nTextBox.children[1]
			if msgNode.ts.truncate || msgNode.ts.maxLines != 0 {
				t.Errorf("narrow message truncated/capped: truncate=%v maxLines=%d", msgNode.ts.truncate, msgNode.ts.maxLines)
			}
			boxes := append([]Rect{narrow.children[0].bounds}, func() []Rect {
				out := make([]Rect, len(nBody.children))
				for i, c := range nBody.children {
					out[i] = c.bounds
				}
				return out
			}()...)
			const eps = 0.5
			for i, b := range boxes {
				if b.X < narrow.bounds.X-eps || b.Y < narrow.bounds.Y-eps ||
					b.X+b.Width > narrow.bounds.X+narrow.bounds.Width+eps ||
					b.Y+b.Height > narrow.bounds.Y+narrow.bounds.Height+eps {
					t.Errorf("narrow child[%d] bounds %v overflow bar %v", i, b, narrow.bounds)
				}
				for j := i + 1; j < len(boxes); j++ {
					o := boxes[j]
					if b.X+b.Width > o.X+eps && o.X+o.Width > b.X+eps &&
						b.Y+b.Height > o.Y+eps && o.Y+o.Height > b.Y+eps {
						t.Errorf("narrow child[%d] %v overlaps child[%d] %v", i, b, j, o)
					}
				}
			}
		})
	}
}
