package ui

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func nodeStyleBg(h *Headless, id string) Color {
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

func nodeTextColor(h *Headless, id string) Color {
	var c Color
	h.do(func() {
		f := h.w.presented
		if n := f.byID.get(id); n != nil {
			c = f.effectiveTextColor(n)
		}
	})
	return c
}

func rerenderView(h *Headless, v View) {
	h.do(func() { h.w.invalidate(v) })
}

func TestButtonDestructiveVariantsAndPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(8).Padding(12).Child(
					Button("def", "Default"),
					Button("prim", "Primary").Primary(),
					Button("prim-sub", "PrimSub").Primary().Subtle(),
					Button("sub-prim", "SubPrim").Subtle().Primary(),
					Button("dest", "Delete").Destructive().OnClick(func(*Cx) {}),
					Button("prim-dest", "PrimDest").Primary().Destructive(),
					Button("dest-prim", "DestPrim").Destructive().Primary(),
					Button("sub-dest", "SubDest").Subtle().Destructive().OnClick(func(*Cx) {}),
					Button("dest-sub", "DestSub").Destructive().Subtle(),
					Button("dest-menu", "More").Destructive().Menu(MenuItem{Title: "Item"}),
					Button("sub-dest-menu", "MoreSub").Subtle().Destructive().Menu(MenuItem{Title: "Item"}),
					Button("dest-chk", "Armed").Destructive().Checked(true).OnToggle(func(*Cx, bool) {}),
					Button("sub-dest-chk", "SubArmed").Subtle().Destructive().Checked(true).OnToggle(func(*Cx, bool) {}),
					Toolbar("tb").Label("Actions").Child(
						Button("tb-def", "Default"),
						Button("tb-dest", "Delete").Destructive(),
						Button("tb-sub-dest", "SubDest").Subtle().Destructive(),
					),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 840, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(th) })
			h.Advance(300 * time.Millisecond)
			rerenderView(h, v)
			noErrors(t, h)

			if got := presentedNode(h, "root/prim-sub"); got.style.bg != th.AccentFill {
				t.Errorf("Primary().Subtle() bg = %v, want AccentFill %v", got.style.bg, th.AccentFill)
			}
			if got := presentedNode(h, "root/sub-prim"); got.style.bg != th.AccentFill {
				t.Errorf("Subtle().Primary() bg = %v, want AccentFill %v", got.style.bg, th.AccentFill)
			}

			for _, id := range []string{"root/dest", "root/prim-dest", "root/dest-prim", "root/tb/tb-dest"} {
				n := presentedNode(h, id)
				if n.style.bg != th.DangerFill || n.style.borderC != th.DangerFill || n.ts.color != th.DangerText {
					t.Errorf("%s solid destructive = (bg:%v border:%v text:%v), want (%v, %v, %v)",
						id, n.style.bg, n.style.borderC, n.ts.color, th.DangerFill, th.DangerFill, th.DangerText)
				}
			}

			for _, id := range []string{"root/sub-dest", "root/dest-sub", "root/tb/tb-sub-dest"} {
				n := presentedNode(h, id)
				if n.style.borderW[0] != 0 || n.style.set[0]&sBg != 0 || n.ts.color != th.Danger {
					t.Errorf("%s subtle destructive = (border:%v setBg:%v text:%v), want border=0 setBg=false text=%v",
						id, n.style.borderW[0], n.style.set[0]&sBg != 0, n.ts.color, th.Danger)
				}
			}
			if tbDef := presentedNode(h, "root/tb/tb-def"); tbDef.style.borderW[0] != 0 || tbDef.style.set[0]&sBg != 0 {
				t.Errorf("toolbar default button = border:%v setBg:%v, want borderless transparent subtle", tbDef.style.borderW[0], tbDef.style.set[0]&sBg != 0)
			}

			// Menu chevron follows solid DangerText vs subtle Danger color.
			destMenu := presentedNode(h, "root/dest-menu")
			if chev := destMenu.children[len(destMenu.children)-1]; chev.ts.color != th.DangerText {
				t.Errorf("dest-menu chevron color = %v, want DangerText %v", chev.ts.color, th.DangerText)
			}
			subDestMenu := presentedNode(h, "root/sub-dest-menu")
			if chev := subDestMenu.children[len(subDestMenu.children)-1]; chev.ts.color != th.Danger {
				t.Errorf("sub-dest-menu chevron color = %v, want Danger %v", chev.ts.color, th.Danger)
			}

			// Hover and active transitions for solid destructive and subtle destructive.
			must(t, h.Hover("root/dest"))
			h.Advance(300 * time.Millisecond)
			if got := nodeStyleBg(h, "root/dest"); got != th.DangerHover {
				t.Errorf("dest hover bg = %v, want DangerHover %v", got, th.DangerHover)
			}
			c, err := h.center("root/dest")
			must(t, err)
			h.PressAt(c.X, c.Y)
			h.Advance(300 * time.Millisecond)
			if got := nodeStyleBg(h, "root/dest"); got != th.DangerActive {
				t.Errorf("dest active bg = %v, want DangerActive %v", got, th.DangerActive)
			}
			h.ReleaseAt(c.X, c.Y)

			must(t, h.Hover("root/sub-dest"))
			h.Advance(300 * time.Millisecond)
			if got := nodeStyleBg(h, "root/sub-dest"); got != th.SurfaceHover {
				t.Errorf("sub-dest hover bg = %v, want SurfaceHover %v", got, th.SurfaceHover)
			}
			c, err = h.center("root/sub-dest")
			must(t, err)
			h.PressAt(c.X, c.Y)
			h.Advance(300 * time.Millisecond)
			if got := nodeStyleBg(h, "root/sub-dest"); got != th.SurfaceActive {
				t.Errorf("sub-dest active bg = %v, want SurfaceActive %v", got, th.SurfaceActive)
			}
			if r := contrastRatio(th.Danger, nodeStyleBg(h, "root/sub-dest")); r < 4.5 {
				t.Errorf("sub-dest pressed contrast = %.2f < 4.5", r)
			}
			h.ReleaseAt(c.X, c.Y)

			for _, id := range []string{"root/dest-chk", "root/sub-dest-chk"} {
				chk := presentedNode(h, id)
				wantIdleBg := blendColorOver(th.Danger.WithAlpha(0.12), th.Surface)
				if chk.style.bg != wantIdleBg || chk.style.bg.A != 1 || chk.ts.color != th.Danger {
					t.Errorf("%s idle = (bg:%v text:%v), want (opaque Danger@0.12/Surface:%v, %v)", id, chk.style.bg, chk.ts.color, wantIdleBg, th.Danger)
				}
				if r := contrastRatio(chk.ts.color, chk.style.bg); r < 4.5 {
					t.Errorf("%s idle contrast = %.2f < 4.5", id, r)
				}
				// Verify effective contrast when hosted inside a Selection row.
				selRowBg := blendColorOver(th.Selection, th.Background)
				if r := contrastRatio(chk.ts.color, blendColorOver(chk.style.bg, selRowBg)); r < 4.5 {
					t.Errorf("%s idle over Selection contrast = %.2f < 4.5", id, r)
				}
				must(t, h.Hover(id))
				h.Advance(300 * time.Millisecond)
				wantHoverBg := blendColorOver(th.Danger.WithAlpha(0.16), th.Surface)
				gotHoverBg := nodeStyleBg(h, id)
				if gotHoverBg != wantHoverBg || gotHoverBg.A != 1 {
					t.Errorf("%s hover bg = %v, want opaque Danger@0.16/Surface %v", id, gotHoverBg, wantHoverBg)
				}
				if r := contrastRatio(chk.ts.color, gotHoverBg); r < 4.5 {
					t.Errorf("%s hover contrast = %.2f < 4.5", id, r)
				}
				if r := contrastRatio(chk.ts.color, blendColorOver(gotHoverBg, selRowBg)); r < 4.5 {
					t.Errorf("%s hover over Selection contrast = %.2f < 4.5", id, r)
				}
				pt, err := h.center(id)
				must(t, err)
				h.PressAt(pt.X, pt.Y)
				h.Advance(300 * time.Millisecond)
				activeBg := nodeStyleBg(h, id)
				if activeBg != th.SurfaceActive {
					t.Errorf("%s active bg = %v, want SurfaceActive %v", id, activeBg, th.SurfaceActive)
				}
				if r := contrastRatio(chk.ts.color, activeBg); r < 4.5 {
					t.Errorf("%s active contrast = %.2f < 4.5", id, r)
				}
				if r := contrastRatio(chk.ts.color, blendColorOver(activeBg, selRowBg)); r < 4.5 {
					t.Errorf("%s active over Selection contrast = %.2f < 4.5", id, r)
				}
				h.ReleaseAt(pt.X, pt.Y)
			}
		})
	}
}

func TestButtonDestructiveInDialog(t *testing.T) {
	th := LightTheme()
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Dialog("dlg").Title("Delete file?").Message("Cannot be undone.").
				Confirm("Delete", func(*Cx) {}).Destructive().
				Secondary("Archive", func(*Cx) {}).SecondaryDestructive().
				Cancel("Cancel", func(*Cx) {}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(th) })
	noErrors(t, h)

	confirm := presentedNode(h, "root/dlg/confirm")
	if confirm.style.bg != th.DangerFill || confirm.style.borderC != th.DangerFill || confirm.ts.color != th.DangerText {
		t.Errorf("Dialog.Destructive confirm = (bg:%v border:%v text:%v), want solid (%v, %v, %v)",
			confirm.style.bg, confirm.style.borderC, confirm.ts.color, th.DangerFill, th.DangerFill, th.DangerText)
	}
	secondary := presentedNode(h, "root/dlg/secondary")
	if secondary.style.bg != th.Surface || secondary.ts.color != th.Danger {
		t.Errorf("Dialog.SecondaryDestructive = (bg:%v text:%v), want lightweight (%v, %v)",
			secondary.style.bg, secondary.ts.color, th.Surface, th.Danger)
	}
}

func TestButtonLoadingFocusAndInteractionBlocking(t *testing.T) {
	loading := false
	clicks := 0
	toggles := 0
	actions := 0
	checked := false
	dlgConfirmed := 0
	saveAct := NewAction("save-loading-test", Mutate)

	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(12).
			On(saveAct.Handle(func(*Cx) error { actions++; return nil })).
			Child(
				Button("other", "Other"),
				Button("btn", "Save").
					OnClick(func(*Cx) { clicks++ }).
					Action(saveAct).
					HoverStyle(func(s *Style) { s.Background(RGB(0x22cc44)) }).
					ActiveStyle(func(s *Style) { s.Background(RGB(0xcc2244)) }).
					Loading(loading),
				Button("tog", "Flag").Checked(checked).
					OnToggle(func(_ *Cx, v bool) { toggles++; checked = v }).
					Loading(loading),
				Button("menubtn", "Options").
					Menu(MenuItem{ID: "m1", Title: "First", OnSelect: func(*Cx) { clicks++ }}).
					Loading(loading),
				Button("disload", "DisabledLoading").Disabled(true).Loading(true),
			)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	th := LightTheme()
	h.Run(func(a *App) { a.SetTheme(th) })
	noErrors(t, h)

	// Open the menu first, then switch to loading: menu must close automatically.
	must(t, h.Click("root/menubtn"))
	if h.Find("root/menubtn/menu") == nil {
		t.Fatal("menu did not open before loading")
	}

	h.Focus("root/btn")
	if h.Focused() != "root/btn" {
		t.Fatalf("focused = %q, want root/btn", h.Focused())
	}

	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	// Focus stays on the busy button and Tab navigation still lands on it.
	if h.Focused() != "root/btn" {
		t.Fatalf("loading kicked focus to %q, want root/btn", h.Focused())
	}
	h.Focus("root/other")
	must(t, h.Press("tab"))
	if h.Focused() != "root/btn" {
		t.Fatalf("Tab did not land on loading button: %q", h.Focused())
	}

	// Cursor is CursorDefault and menu closed.
	btnNode := presentedNode(h, "root/btn")
	if btnNode.style.cursor != CursorDefault {
		t.Errorf("loading button cursor = %v, want CursorDefault", btnNode.style.cursor)
	}
	if h.Find("root/menubtn/menu") != nil {
		t.Fatal("open menu did not close when button became loading")
	}

	// Keyboard Enter/Space and clicks/toggles/menus must all be blocked.
	must(t, h.Press("enter"))
	must(t, h.Press("space"))
	must(t, h.Click("root/btn"))
	must(t, h.Click("root/tog"))
	h.Focus("root/tog")
	must(t, h.Press("space"))
	must(t, h.Click("root/menubtn"))
	h.Focus("root/menubtn")
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if h.Find("root/menubtn/menu") != nil {
		t.Fatal("loading menubtn opened menu on click/key")
	}
	if clicks != 0 || actions != 0 || toggles != 0 || checked {
		t.Fatalf("loading button fired handlers: clicks=%d actions=%d toggles=%d checked=%v", clicks, actions, toggles, checked)
	}

	// HoverStyle and ActiveStyle are suppressed while loading.
	idleBg := nodeStyleBg(h, "root/btn")
	must(t, h.Hover("root/btn"))
	h.Advance(300 * time.Millisecond)
	if got := nodeStyleBg(h, "root/btn"); got != idleBg {
		t.Errorf("loading button hover bg changed to %v, want %v", got, idleBg)
	}
	c, err := h.center("root/btn")
	must(t, err)
	h.PressAt(c.X, c.Y)
	h.Advance(300 * time.Millisecond)
	if got := nodeStyleBg(h, "root/btn"); got != idleBg {
		t.Errorf("loading button press bg changed to %v, want %v", got, idleBg)
	}
	h.ReleaseAt(c.X, c.Y)

	// Disabled+Loading stays unfocusable and dimmed.
	if dis := presentedNode(h, "root/disload"); dis.style.opacity != 0.5 || h.Find("root/disload").Disabled != true {
		t.Errorf("disabled+loading opacity=%v disabled=%v", dis.style.opacity, h.Find("root/disload").Disabled)
	}
	h.Focus("root/disload")
	if h.Focused() == "root/disload" {
		t.Fatal("disabled+loading button took focus")
	}

	// Focused loading button inside a Dialog does not fall through Enter to confirm.
	dlgView := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Dialog("dlg").Title("Wait").
				Content(Button("work", "Working").OnClick(func(*Cx) { clicks++ }).Loading(true)).
				Confirm("Confirm", func(*Cx) { dlgConfirmed++ }).
				Cancel("Cancel", nil),
		)
	})
	hd := NewHeadless(dlgView, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer hd.Close()
	hd.Focus("root/dlg/body/work")
	must(t, hd.Press("enter"))
	if dlgConfirmed != 0 || clicks != 0 {
		t.Fatalf("Enter on loading button inside Dialog triggered dlgConfirmed=%d clicks=%d", dlgConfirmed, clicks)
	}
}

func TestButtonLoadingZeroWidthShiftAndSpinnerPlacement(t *testing.T) {
	loading := false
	customColor := RGB(0x118833)
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Gap(8).Padding(12).Child(
			Button("text", "Save Changes").Loading(loading),
			Button("trunc", "Very Long Button Label Truncated").Width(90).Loading(loading),
			Button("menu-text", "Export").Menu(MenuItem{Title: "CSV"}).Loading(loading),
			Button("icon-text", "Upload").Icon(IconCheck).Primary().Loading(loading),
			Button("icon-only", "").Icon(IconCheck).Destructive().Loading(loading),
			Button("empty", "").Loading(loading),
			Button("subtle-dest", "Purge").Subtle().Destructive().Loading(loading),
			Button("custom-fg", "Custom").TextColor(customColor).Loading(loading),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 600, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	th := LightTheme()
	h.Run(func(a *App) { a.SetTheme(th) })
	noErrors(t, h)

	ids := []string{
		"root/text", "root/trunc", "root/menu-text", "root/icon-text",
		"root/icon-only", "root/empty", "root/subtle-dest", "root/custom-fg",
	}
	before := make(map[string]Size, len(ids))
	for _, id := range ids {
		b := presentedNode(h, id).bounds
		before[id] = Size{Width: b.Width, Height: b.Height}
	}

	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	findSpinner := func(n *node) *node {
		for _, c := range n.children {
			if c.ind != nil && c.ind.spinner {
				return c
			}
			for _, gc := range c.children {
				if gc.ind != nil && gc.ind.spinner {
					return gc
				}
			}
		}
		return nil
	}

	for _, id := range ids {
		btn := presentedNode(h, id)
		after := btn.bounds
		if math.Abs(float64(after.Width-before[id].Width)) > 0.01 || math.Abs(float64(after.Height-before[id].Height)) > 0.01 {
			t.Errorf("%s loading changed size from %+v to (%v, %v)", id, before[id], after.Width, after.Height)
		}
		sp := findSpinner(btn)
		if sp == nil {
			t.Fatalf("%s loading missing embedded spinner", id)
		}
		if id == "root/text" || id == "root/trunc" || id == "root/menu-text" || id == "root/empty" {
			// Text-only placeholder text must be opacity 0 and spinner centered inside button.
			if op := btn.children[0].style.opacity; op != 0 {
				t.Errorf("%s placeholder text opacity = %v, want 0", id, op)
			}
			h.do(func() {
				f := h.w.presented
				bb := f.window(btn).rect(btn.bounds)
				sb := f.window(sp).rect(sp.bounds)
				bcx, bcy := bb.X+bb.Width/2, bb.Y+bb.Height/2
				scx, scy := sb.X+sb.Width/2, sb.Y+sb.Height/2
				if math.Abs(float64(bcx-scx)) > 1 || math.Abs(float64(bcy-scy)) > 1 {
					t.Errorf("%s spinner center (%v,%v) not centered in button center (%v,%v)", id, scx, scy, bcx, bcy)
				}
			})
		}
	}

	// Verify spinner colors match foreground token rules.
	wantColors := map[string]Color{
		"root/text":        th.Text,
		"root/icon-text":   th.AccentText,
		"root/icon-only":   th.DangerText,
		"root/subtle-dest": th.Danger,
		"root/custom-fg":   customColor,
	}
	for id, want := range wantColors {
		sp := findSpinner(presentedNode(h, id))
		if sp == nil || sp.ind.color != want {
			t.Errorf("%s spinner color = %v, want %v", id, sp.ind.color, want)
		}
	}
}

func TestButtonLoadingSpinnerSemanticsAndRepaintFastPath(t *testing.T) {
	loading := false
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Button("save", "Save").Loading(loading),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if sn := h.Find("root/save"); sn.Busy {
		t.Fatalf("initial Busy = %v, want false", sn.Busy)
	}
	b, err := json.Marshal(h.Find("root/save"))
	must(t, err)
	if strings.Contains(string(b), `"busy"`) {
		t.Errorf("non-busy JSON unexpectedly serialized busy: %s", b)
	}

	revBefore := h.Rev()
	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	sn := h.Find("root/save")
	if !sn.Busy || sn.Label != "Save" || sn.Role != string(RoleButton) || len(sn.Children) != 0 {
		t.Fatalf("loading SemNode = %+v (want Busy=true, Label=Save, no exposed spinner child)", sn)
	}
	if slices.Contains(sn.Actions, agent.OpActivate) || slices.Contains(sn.Actions, agent.OpToggle) ||
		slices.Contains(sn.Actions, agent.OpExpand) || slices.Contains(sn.Actions, agent.OpCollapse) ||
		!slices.Contains(sn.Actions, agent.OpFocus) {
		t.Errorf("loading actions = %v, want focus without activation actions", sn.Actions)
	}
	if h.Rev() == revBefore {
		t.Error("toggling Busy did not advance semantic revision")
	}
	b, err = json.Marshal(sn)
	must(t, err)
	if !strings.Contains(string(b), `"busy":true`) {
		t.Errorf("busy JSON missing busy:true: %s", b)
	}

	// Embedded spinner animates on the indicator repaint fast path (0 renders/layouts, semantic rev unchanged).
	h.Settle()
	renders, layouts, _ := frameWork(h)
	rev := h.Rev()
	h.Advance(100 * time.Millisecond)
	r, l, repainted := frameWork(h)
	if r != renders || l != layouts || !repainted || h.Rev() != rev {
		t.Fatalf("spinner frame triggered build/layout/sem change: renders=%d->%d layouts=%d->%d repainted=%v rev=%d->%d",
			renders, r, layouts, l, repainted, rev, h.Rev())
	}
}

func TestButtonLoadingAgentAndToolbarOverflow(t *testing.T) {
	loading := false
	clicks := 0
	toggles := 0
	checked := true
	tbLoading := false
	tbWidth := float32(160)

	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			// Notice: loading button intentionally omits OnClick while busy to verify
			// Agent still reports ErrDisabled instead of ErrBadRequest.
			func() Element {
				btn := Button("nohandler-busy", "Upload").Loading(loading)
				if !loading {
					btn.OnClick(func(*Cx) { clicks++ })
				}
				return btn
			}(),
			Button("tog", "Auto").Checked(checked).OnToggle(func(_ *Cx, v bool) { toggles++; checked = v }).Loading(loading),
			Button("menu", "More").Menu(MenuItem{Title: "One"}).Loading(loading),
			Toolbar("tb").Label("Tools").Width(tbWidth).Child(
				Button("keep", "Keep That Wide Label").Width(100),
				Button("save", "Save Item").Loading(tbLoading).OnClick(func(*Cx) { clicks++ }),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	client, rev := agentHello(t, h, agent.CapMutate)
	for _, call := range []agent.ActParams{
		{Rev: rev, Target: "root/nohandler-busy", Op: agent.OpActivate},
		{Rev: rev, Target: "root/tog", Op: agent.OpActivate},
		{Rev: rev, Target: "root/tog", Op: agent.OpToggle},
		{Rev: rev, Target: "root/menu", Op: agent.OpActivate},
		{Rev: rev, Target: "root/menu", Op: agent.OpExpand},
		{Rev: rev, Target: "root/menu", Op: agent.OpCollapse},
	} {
		if _, err := client.Act(call); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Errorf("Act(%s, %s) err = %v, want ErrDisabled", call.Target, call.Op, err)
		}
	}
	if _, err := client.Act(agent.ActParams{Rev: rev, Target: "root/nohandler-busy", Op: agent.OpFocus}); err != nil {
		t.Errorf("OpFocus on busy button failed: %v", err)
	}
	rev = h.Rev()
	if _, err := client.Act(agent.ActParams{Rev: rev, Target: "root/nohandler-busy", Op: agent.OpToggle}); agent.ErrorCode(err) != agent.ErrBadRequest {
		t.Errorf("OpToggle on non-toggle busy button err = %v, want ErrBadRequest", err)
	}

	// Open toolbar overflow menu, verify toolbarContentSig detects Loading(true)
	// with identical sizing and projects Disabled: true + Busy: true.
	must(t, h.Click("root/tb/overflow"))
	item := h.Find("root/tb/overflow/menu/save")
	if item == nil || item.Disabled || item.Busy {
		t.Fatalf("initial overflow item = %+v, want enabled non-busy", item)
	}

	tbLoading = true
	rerenderView(h, v)
	noErrors(t, h)

	item = h.Find("root/tb/overflow/menu/save")
	if item == nil || !item.Disabled || !item.Busy {
		t.Fatalf("loading overflow item = %+v, want Disabled=true Busy=true", item)
	}
	axItem := axNode(item, nil)
	if !axItem.Disabled || !axItem.Busy {
		t.Errorf("overflow menuitem AX = %+v, want Disabled=true Busy=true", axItem)
	}
	if clicks != 0 || toggles != 0 {
		t.Fatalf("unexpected callbacks: clicks=%d toggles=%d", clicks, toggles)
	}
}

func TestSemanticHashCoversBusy(t *testing.T) {
	a := &agent.Node{ID: "save", Role: string(RoleButton), Label: "Save", Busy: false}
	b := &agent.Node{ID: "save", Role: string(RoleButton), Label: "Save", Busy: true}
	var sb semBuilder
	ha, hb := sb.hash(a, nil, "", 0, nil), sb.hash(b, nil, "", 0, nil)
	if ha.sem == hb.sem || ha.ax == hb.ax {
		t.Fatalf("semBuilder.hash did not change on Busy toggle: ha=%+v hb=%+v", ha, hb)
	}
}

func TestButtonLoadingMenuFocusRestore(t *testing.T) {
	loading := false
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Padding(12).Child(
			Button("menubtn", "Options").
				Menu(
					MenuItem{ID: "m1", Title: "First", OnSelect: func(*Cx) {}},
					MenuItem{ID: "m2", Title: "Second", OnSelect: func(*Cx) {}},
				).
				Loading(loading),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Focus the menu button and open its menu via keyboard so focus enters root/menubtn/menu.
	h.Focus("root/menubtn")
	must(t, h.Press("down"))
	if h.Find("root/menubtn/menu") == nil {
		t.Fatal("menu did not open via keyboard")
	}
	if got := h.Focused(); got != "root/menubtn/menu" {
		t.Fatalf("open menu focus = %q, want root/menubtn/menu", got)
	}

	// Switching to loading while the menu holds focus closes the menu and restores focus to root/menubtn.
	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	if h.Find("root/menubtn/menu") != nil {
		t.Fatal("menu stayed open after loading")
	}
	if got := h.Focused(); got != "root/menubtn" {
		t.Fatalf("focus after loading closed menu = %q, want root/menubtn", got)
	}
}

func TestButtonLoadingKeyBlocksBindingsAndModal(t *testing.T) {
	bindRuns := 0
	dlgConfirmed := 0
	modalActRuns := 0
	keyAct := NewAction("busy.key.block.bind", Interact)
	modalAct := NewAction("busy.key.block.modal", Mutate)

	loading := true
	showModal := false
	var v View
	v = newView(func(*Cx) Element {
		root := Div().ID("root").Column().Gap(8).Padding(12).
			On(keyAct.Handle(func(*Cx) error { bindRuns++; return nil })).
			On(modalAct.Handle(func(*Cx) error { modalActRuns++; return nil })).
			Child(
				Button("other", "Other"),
				Button("busy-nocb", "Saving").Loading(loading),
				Button("busy-cb", "Submitting").OnClick(func(*Cx) { bindRuns++ }).Loading(loading),
			)
		if showModal {
			root.Child(
				Dialog("dlg").Title("Modal").
					Content(Column(
						Button("m-busy", "ModalBusy").Action(modalAct).Loading(loading),
						Button("m-other", "ModalOther"),
					).Gap(4)).
					Confirm("Confirm", func(*Cx) { dlgConfirmed++ }).
					Cancel("Cancel", nil),
			)
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		must(t, a.BindKeys(Key("enter", keyAct), Key("space", keyAct), Key("mod-b", modalAct)))
	})
	noErrors(t, h)

	for _, id := range []string{"root/busy-nocb", "root/busy-cb"} {
		h.Focus(id)
		must(t, h.Press("enter"))
		must(t, h.Press("space"))
		if bindRuns != 0 {
			t.Fatalf("pressing Enter/Space on focused %s triggered app key binding (%d runs)", id, bindRuns)
		}
	}

	// Unbusy/non-busy neighbor still lets the global key binding fire as control baseline.
	h.Focus("root/other")
	must(t, h.Press("enter"))
	if bindRuns != 1 {
		t.Fatalf("Enter on non-busy neighbor bindRuns = %d, want 1", bindRuns)
	}

	// Open modal containing busy button bound to modalAct:
	// 1) boundIn excludes n.isBusy() so mod-b does not dispatch via modal scope;
	// 2) Enter/Space on focused m-busy triggers neither app Enter/Space bindings nor Dialog default confirm.
	showModal = true
	rerenderView(h, v)
	noErrors(t, h)

	h.do(func() {
		if boundIn(h.w.presented.modal, modalAct.Name()) {
			t.Fatal("boundIn unexpectedly matched busy button inside modal")
		}
	})
	must(t, h.Press("mod-b"))
	if modalActRuns != 0 {
		t.Fatalf("mod-b fired modalActRuns=%d through busy button inside modal", modalActRuns)
	}
	h.Focus("root/dlg/body/m-busy")
	must(t, h.Press("enter"))
	must(t, h.Press("space"))
	if bindRuns != 1 || dlgConfirmed != 0 {
		t.Fatalf("Enter/Space on modal busy button escaped: bindRuns=%d dlgConfirmed=%d", bindRuns, dlgConfirmed)
	}
}

func TestButtonLoadingNoCallbackInsideClickableParent(t *testing.T) {
	loading := false
	rowClicks := 0
	btnClicks := 0
	var v View
	v = newView(func(*Cx) Element {
		btn := Button("btn", "Save").Loading(loading)
		if !loading {
			btn.OnClick(func(*Cx) { btnClicks++ })
		}
		return Div().ID("root").Padding(12).Child(
			Div().ID("row").Padding(16).OnClick(func(*Cx) { rowClicks++ }).Child(btn),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	must(t, h.Click("root/row/btn"))
	if btnClicks != 1 || rowClicks != 0 {
		t.Fatalf("idle button click = (btn:%d row:%d), want (1, 0)", btnClicks, rowClicks)
	}

	// Clear focus to verify pointer press on loading button still acquires focus independently.
	h.Focus("")
	loading = true
	rerenderView(h, v)
	noErrors(t, h)

	pt, err := h.center("root/row/btn")
	must(t, err)
	h.PressAt(pt.X, pt.Y)
	h.ReleaseAt(pt.X, pt.Y)
	if rowClicks != 0 || btnClicks != 1 {
		t.Fatalf("loading button without callback leaked click to parent row: btn=%d row=%d", btnClicks, rowClicks)
	}
	if got := h.Focused(); got != "root/row/btn" {
		t.Fatalf("clicking loading button focused %q, want root/row/btn", got)
	}
}

func findNodeRect(h *Headless, match func(*node) bool) (Rect, bool) {
	var rect Rect
	var found bool
	h.do(func() {
		f := h.w.presented
		if f == nil || f.root == nil {
			return
		}
		var walk func(*node) bool
		walk = func(n *node) bool {
			if match(n) {
				g := f.window(n)
				rect = g.rect(n.bounds).Intersect(g.clip)
				found = !rect.Empty()
				return found
			}
			for _, c := range n.children {
				if walk(c) {
					return true
				}
			}
			return false
		}
		walk(f.root)
	})
	return rect, found
}

func TestButtonLoadingAnonymousChildDoesNotBubbleToParent(t *testing.T) {
	rowClicks := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(12).Child(
			Button("other", "Other").OnClick(func(*Cx) {}),
			Div().ID("row").Focusable().Padding(16).
				OnClick(func(*Cx) { rowClicks++ }).
				Draggable("row-item").
				Row().Gap(12).Child(
				Button("", "Save").Loading(true),
				Button("named", "Named").Loading(true),
			),
			Div().ID("labelWrap").Padding(8).
				Child(Button("", "LabeledBusy").Loading(true)),
			TextField("input", ""),
			Div().ID("titleRow").Padding(12).
				Child(Button("", "WinBusy").Loading(true)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 380, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	anonRect, ok := findNodeRect(h, func(n *node) bool {
		return n.id == "" && n.isBusy() && n.role == RoleButton
	})
	if !ok {
		t.Fatal("anonymous busy button bounds not found")
	}

	// Clicking an anonymous busy button inside a clickable, focusable, draggable parent row
	// must neither bubble the click, arm drag, nor shift primary focus to the parent row.
	for _, pt := range []Point{
		anonRect.Center(),
		{X: anonRect.X + 4, Y: anonRect.Center().Y},
	} {
		h.Focus("root/other")
		h.PressAt(pt.X, pt.Y)
		var armed bool
		h.do(func() { armed = h.w.interact.dnd != nil })
		h.ReleaseAt(pt.X, pt.Y)
		if rowClicks != 0 || armed {
			t.Fatalf("anonymous busy child leaked at %v: rowClicks=%d dnd=%v", pt, rowClicks, armed)
		}
		if got := h.Focused(); got == "root/row" {
			t.Fatalf("clicking anonymous busy child shifted focus to parent row")
		}
	}

	// Named busy sibling still acquires focus independently without bubbling click.
	namedPt, err := h.center("root/row/named")
	must(t, err)
	h.Focus("root/other")
	h.PressAt(namedPt.X, namedPt.Y)
	h.ReleaseAt(namedPt.X, namedPt.Y)
	if rowClicks != 0 {
		t.Fatalf("named busy child leaked click to parent row: rowClicks=%d", rowClicks)
	}
	if got := h.Focused(); got != "root/row/named" {
		t.Fatalf("clicking named busy sibling focused %q, want root/row/named", got)
	}

	// Anonymous busy button nested under a LabelFor ancestor must not jump focus to target input.
	var labeledCenter Point
	h.do(func() {
		f := h.w.presented
		wrap := f.byID.get("root/labelWrap")
		if wrap.attrs == nil {
			wrap.attrs = &semAttrs{}
		}
		wrap.attrs.labelFor = "root/input"
		for _, c := range wrap.children {
			if c.isBusy() {
				g := f.window(c)
				labeledCenter = g.rect(c.bounds).Intersect(g.clip).Center()
				break
			}
		}
	})
	if labeledCenter == (Point{}) {
		t.Fatal("labeled busy button bounds not found")
	}
	h.Focus("root/other")
	h.PressAt(labeledCenter.X, labeledCenter.Y)
	h.ReleaseAt(labeledCenter.X, labeledCenter.Y)
	if got := h.Focused(); got == "root/input" {
		t.Fatalf("clicking anonymous busy child inside LabelFor jumped focus to input")
	}

	// Anonymous busy button inside a window-drag header region must stay windowContent.
	h.do(func() {
		f := h.w.presented
		prevH := f.titleBarHeight
		defer func() { f.titleBarHeight = prevH }()
		f.titleBarHeight = f.root.bounds.Height
		hdr := f.byID.get("root/titleRow")
		hdr.movesWindow = true
		hdrRect := f.window(hdr).rect(hdr.bounds)
		hdrPad := Point{X: hdrRect.X + 4, Y: hdrRect.Y + 4}
		if reg, _ := f.windowRegion(f.hitTest(hdrPad), hdrPad); reg != windowDrag {
			t.Fatalf("control check windowRegion over header padding = %v, want windowDrag", reg)
		}
		var busy *node
		for _, c := range hdr.children {
			if c.isBusy() {
				busy = c
				break
			}
		}
		if busy == nil {
			t.Fatal("titlebar anonymous busy button not found")
		}
		busyPt := f.window(busy).rect(busy.bounds).Center()
		if reg, _ := f.windowRegion(f.hitTest(busyPt), busyPt); reg != windowContent {
			t.Fatalf("windowRegion over anonymous busy button = %v, want windowContent", reg)
		}
	})
}

func TestButtonLoadingPressTimingNoCaptureOrSubmit(t *testing.T) {
	loading := true
	isChecked := false
	clicks, toggles, actions := 0, 0, 0
	act := NewAction("save-now-r2", Mutate)
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(12).
			On(act.Handle(func(*Cx) error { actions++; return nil })).
			Child(
				Button("save", "Save").Loading(loading).OnClick(func(*Cx) { clicks++ }),
				Button("pin", "Pin").Checked(isChecked).Loading(loading).OnToggle(func(_ *Cx, next bool) {
					toggles++
					isChecked = next
				}),
				Button("dispatch", "Dispatch").Action(act).Loading(loading),
			)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 280, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Timing A: press while Loading(true) -> finish loading before release -> release must not submit.
	for _, id := range []string{"root/save", "root/pin", "root/dispatch"} {
		loading = true
		rerenderView(h, v)
		pt, err := h.center(id)
		must(t, err)
		h.PressAt(pt.X, pt.Y)
		var capID string
		h.do(func() { capID = h.w.interact.captureID() })
		if capID != "" {
			t.Fatalf("pressing busy %s established capture %q, want empty", id, capID)
		}
		loading = false
		rerenderView(h, v)
		h.ReleaseAt(pt.X, pt.Y)
		if clicks != 0 || toggles != 0 || actions != 0 {
			t.Fatalf("release after loading ended on %s triggered submission: clicks=%d toggles=%d actions=%d", id, clicks, toggles, actions)
		}
	}

	// Subsequent normal press-release while idle submits cleanly.
	must(t, h.Click("root/save"))
	must(t, h.Click("root/pin"))
	must(t, h.Click("root/dispatch"))
	if clicks != 1 || toggles != 1 || actions != 1 {
		t.Fatalf("idle press-release after timing A = (%d, %d, %d), want (1, 1, 1)", clicks, toggles, actions)
	}

	// Timing B: press while idle (establishes capture) -> enter Loading(true) before release -> release must not submit.
	for _, id := range []string{"root/save", "root/pin", "root/dispatch"} {
		loading = false
		rerenderView(h, v)
		pt, err := h.center(id)
		must(t, err)
		h.PressAt(pt.X, pt.Y)
		var capID string
		h.do(func() { capID = h.w.interact.captureID() })
		if capID != id {
			t.Fatalf("pressing idle %s captured %q, want %q", id, capID, id)
		}
		loading = true
		rerenderView(h, v)
		h.do(func() { capID = h.w.interact.captureID() })
		if capID != "" {
			t.Fatalf("entering busy on captured %s retained capture %q", id, capID)
		}
		// Even if loading ends again before release, cancelled capture must stay dead.
		loading = false
		rerenderView(h, v)
		h.ReleaseAt(pt.X, pt.Y)
		if clicks != 1 || toggles != 1 || actions != 1 {
			t.Fatalf("release after mid-press loading on %s triggered submission: (%d, %d, %d)", id, clicks, toggles, actions)
		}
	}
}

func TestButtonDestructiveCheckedInSelectionRowContrast(t *testing.T) {
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			selRowBg := blendColorOver(th.Selection, th.Background)
			v := newView(func(*Cx) Element {
				return Div().ID("root").Background(selRowBg).Row().Gap(8).Padding(12).Child(
					Button("chk", "Delete").Destructive().Checked(true).OnToggle(func(*Cx, bool) {}),
					Button("sub", "Delete").Subtle().Destructive().Checked(true).OnToggle(func(*Cx, bool) {}),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(th) })
			h.Advance(300 * time.Millisecond)
			noErrors(t, h)

			for _, id := range []string{"root/chk", "root/sub"} {
				fg := nodeTextColor(h, id)
				idleBg := nodeStyleBg(h, id)
				if idleBg.A != 1 {
					t.Errorf("%s bg = %v, want opaque checked danger surface", id, idleBg)
				}
				effIdle := blendColorOver(idleBg, selRowBg)
				if r := contrastRatio(fg, effIdle); r < 4.5 {
					t.Errorf("%s idle contrast inside Selection row = %.2f < 4.5 (fg=%v idleBg=%v selRowBg=%v)",
						id, r, fg, idleBg, selRowBg)
				}
				must(t, h.Hover(id))
				h.Advance(300 * time.Millisecond)
				fg = nodeTextColor(h, id)
				hoverBg := nodeStyleBg(h, id)
				effHover := blendColorOver(hoverBg, selRowBg)
				if r := contrastRatio(fg, effHover); r < 4.5 {
					t.Errorf("%s hover contrast inside Selection row = %.2f < 4.5 (fg=%v idleBg=%v hoverBg=%v selRowBg=%v)",
						id, r, fg, idleBg, hoverBg, selRowBg)
				}
				pt, err := h.center(id)
				must(t, err)
				h.PressAt(pt.X, pt.Y)
				h.Advance(300 * time.Millisecond)
				fg = nodeTextColor(h, id)
				activeBg := nodeStyleBg(h, id)
				effActive := blendColorOver(activeBg, selRowBg)
				if r := contrastRatio(fg, effActive); r < 4.5 {
					t.Errorf("%s active contrast inside Selection row = %.2f < 4.5 (fg=%v activeBg=%v selRowBg=%v)",
						id, r, fg, activeBg, selRowBg)
				}
				h.ReleaseAt(pt.X, pt.Y)
			}
		})
	}
}

func TestThemeLegacyLiteralFallback(t *testing.T) {
	legacyAccent := RGB(0x255ec4)
	legacyDanger := RGB(0xb6281e)
	legacySuccess := RGB(0x1e824c)
	legacyWarning := RGB(0xa65e00)
	legacy := &Theme{
		Background:    RGB(0xf7f8fa),
		Surface:       White,
		SurfaceHover:  RGB(0xeef1f6),
		SurfaceActive: RGB(0xe5e9f0),
		Border:        RGB(0xd5dbe4),
		BorderStrong:  RGB(0x6b7280),
		Text:          RGB(0x16191d),
		TextMuted:     RGB(0x525a67),
		Accent:        legacyAccent,
		AccentHover:   RGB(0x2f6fde),
		AccentActive:  RGB(0x1d4ea6),
		AccentText:    White,
		Danger:        legacyDanger,
		Success:       legacySuccess,
		Warning:       legacyWarning,
		Focus:         RGB(0x255ec4),
		Selection:     RGBA(0x2f6fde, 0.16),
		FontSize:      14,
		RadiusSmall:   4,
		Radius:        6,
		RadiusLarge:   10,
		ControlHeight: 32,
	}

	var observed *Theme
	v := newView(func(cx *Cx) Element {
		observed = cx.Theme()
		return Div().ID("root").Column().Gap(8).Padding(12).Child(
			Button("prim", "Primary").Primary(),
			Button("dest", "Delete").Destructive(),
			Checkbox("chk", true).Label("Agree"),
			Dialog("dlg").Title("Confirm").Confirm("Delete", func(*Cx) {}).Destructive(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 420, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(legacy) })
	noErrors(t, h)

	if legacy.AccentFill.A != 0 || legacy.DangerFill.A != 0 || legacy.DangerText.A != 0 {
		t.Fatalf("SetTheme mutated caller's legacy Theme struct: %+v", legacy)
	}
	if observed == nil || observed.AccentFill != legacyAccent || observed.DangerFill != legacyDanger ||
		observed.DangerHover != legacyDanger || observed.DangerActive != legacyDanger ||
		observed.DangerText != White || observed.SuccessFill != legacySuccess || observed.WarningFill != legacyWarning {
		t.Fatalf("normalized legacy theme tokens mismatch: %+v", observed)
	}

	prim := presentedNode(h, "root/prim")
	if prim.style.bg != legacyAccent || prim.style.bg.A == 0 || prim.ts.color != White {
		t.Errorf("legacy primary button = (bg:%v text:%v), want (%v, White)", prim.style.bg, prim.ts.color, legacyAccent)
	}
	dest := presentedNode(h, "root/dest")
	if dest.style.bg != legacyDanger || dest.style.bg.A == 0 || dest.ts.color != White {
		t.Errorf("legacy destructive button = (bg:%v text:%v), want (%v, White)", dest.style.bg, dest.ts.color, legacyDanger)
	}
	dlgConfirm := presentedNode(h, "root/dlg/confirm")
	if dlgConfirm.style.bg != legacyDanger || dlgConfirm.style.bg.A == 0 || dlgConfirm.ts.color != White {
		t.Errorf("legacy dialog destructive confirm = (bg:%v text:%v), want (%v, White)", dlgConfirm.style.bg, dlgConfirm.ts.color, legacyDanger)
	}

	// Verify checkbox indicator box received non-transparent AccentFill fallback.
	var chkBox *node
	h.do(func() {
		chk := h.w.presented.byID.get("root/chk")
		if len(chk.children) > 0 {
			chkBox = chk.children[0]
		}
	})
	if chkBox == nil || chkBox.style.bg != legacyAccent || chkBox.style.bg.A == 0 {
		t.Errorf("legacy checked checkbox box bg = %v, want %v", chkBox, legacyAccent)
	}

	// Also cover AccentText == zero and nil theme fallback cleanly.
	bare := *legacy
	bare.AccentText = Color{}
	h.Run(func(a *App) { a.SetTheme(&bare) })
	rerenderView(h, v)
	if observed.DangerText != White {
		t.Errorf("zero AccentText fallback DangerText = %v, want White", observed.DangerText)
	}
	h.Run(func(a *App) { a.SetTheme(nil) })
	rerenderView(h, v)
	if observed.DangerFill != LightTheme().DangerFill {
		t.Errorf("nil SetTheme fallback DangerFill = %v, want LightTheme().DangerFill", observed.DangerFill)
	}
}
