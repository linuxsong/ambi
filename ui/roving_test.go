package ui

import (
	"fmt"
	"slices"
	"testing"
)

func testRovingGroup(id string, vertical, explicitOrientation bool, children ...Element) *DivElement {
	d := Div().ID(id).Role(RoleGroup).Label(id)
	if vertical {
		d.Column()
		if explicitOrientation {
			d.ownAttrs().orientation = semanticOrientationVertical
		}
	} else {
		d.Row()
		if explicitOrientation {
			d.ownAttrs().orientation = semanticOrientationHorizontal
		}
	}
	d.ownAttrs().roving = rovingAttrGroup
	return d.Child(children...)
}

func TestRovingThreeLayerOrthogonalAndCoaxial(t *testing.T) {
	t.Run("orthogonal-horiz-vert-horiz-with-wrappers", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(6).Child(
				Button("before", "Before"),
				Toolbar("outer").Label("Outer").Child(
					Button("t0", "T0"),
					Div().ID("wrapV").Column().Child(
						testRovingGroup("vg", true, true,
							Button("v0", "V0"),
							Div().ID("wrapH").Row().Child(
								testRovingGroup("hg", false, true,
									Button("h0", "H0"),
									Button("h1", "H1"),
									Button("h2", "H2"),
								),
							),
							Button("v1", "V1"),
						),
					),
					Button("t1", "T1"),
				),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 320, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		const (
			idOuter = "root/outer"
			idVG    = "root/outer/wrapV/vg"
			idHG    = "root/outer/wrapV/vg/wrapH/hg"
			idH0    = idHG + "/h0"
			idH1    = idHG + "/h1"
			idH2    = idHG + "/h2"
			idV0    = idVG + "/v0"
			idV1    = idVG + "/v1"
			idT0    = "root/outer/t0"
			idT1    = "root/outer/t1"
		)

		var (
			outer, vg, hg, tabOwner         *node
			activeOuter, activeVG, activeHG bool
			order                           []string
		)
		h.do(func() {
			f := h.w.presented
			outer = f.byID.get(idOuter)
			vg = f.byID.get(idVG)
			hg = f.byID.get(idHG)
			h1 := f.byID.get(idH1)
			activeOuter = f.isActiveRovingActionGroup(outer)
			activeVG = f.isActiveRovingActionGroup(vg)
			activeHG = f.isActiveRovingActionGroup(hg)
			tabOwner = f.rovingTabOwner(h1)
			order = nodeIDs(f.focusOrderWith(h.w.toolbarFocus))
		})
		if !activeOuter || !activeVG || !activeHG {
			t.Fatalf("active flags outer=%v vg=%v hg=%v, want all true", activeOuter, activeVG, activeHG)
		}
		if tabOwner != outer {
			t.Fatalf("rovingTabOwner(h1) = %v, want outer", tabOwner)
		}
		if !slices.Equal(order, []string{"root/before", idT0, "root/after"}) {
			t.Fatalf("focusOrder = %v, want single Tab stop in outer toolbar", order)
		}

		// Single Tab stop enters outer toolbar and exits straight to after.
		h.Focus("root/before")
		pressKeys(t, h, "tab")
		if h.Focused() != idT0 {
			t.Fatalf("Tab into outer = %q, want %q", h.Focused(), idT0)
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab out of outer = %q, want root/after", h.Focused())
		}
		pressKeys(t, h, "shift-tab")
		if h.Focused() != idT0 {
			t.Fatalf("Shift-Tab back = %q, want %q", h.Focused(), idT0)
		}

		// Inner horizontal group keeps Left/Right and prioritizes Home/End inside hg.
		h.Focus(idH0)
		pressKeys(t, h, "right")
		if h.Focused() != idH1 {
			t.Fatalf("Right in hg = %q, want h1", h.Focused())
		}
		pressKeys(t, h, "right", "right") // h2 -> wrap to h0
		if h.Focused() != idH0 {
			t.Fatalf("Right wrap in hg = %q, want h0", h.Focused())
		}
		pressKeys(t, h, "left") // wrap backwards h0 -> h2
		if h.Focused() != idH2 {
			t.Fatalf("Left wrap in hg = %q, want h2", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != idH0 {
			t.Fatalf("Home in hg = %q, want h0", h.Focused())
		}
		pressKeys(t, h, "end")
		if h.Focused() != idH2 {
			t.Fatalf("End in hg = %q, want h2", h.Focused())
		}

		// Remember h1 inside hg, then Up/Down bubbles to vertical group vg and restores h1 on return.
		pressKeys(t, h, "left") // h1
		if h.Focused() != idH1 {
			t.Fatalf("Left to h1 = %q", h.Focused())
		}
		pressKeys(t, h, "down")
		if h.Focused() != idV1 {
			t.Fatalf("Down from hg = %q, want v1", h.Focused())
		}
		pressKeys(t, h, "up")
		if h.Focused() != idH1 {
			t.Fatalf("Up back into hg = %q, want remembered h1", h.Focused())
		}
		pressKeys(t, h, "up")
		if h.Focused() != idV0 {
			t.Fatalf("Up from hg = %q, want v0", h.Focused())
		}
		pressKeys(t, h, "up") // wrap v0 -> v1
		if h.Focused() != idV1 {
			t.Fatalf("Up wrap in vg = %q, want v1", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != idV0 {
			t.Fatalf("Home in vg = %q, want v0", h.Focused())
		}

		// From vg item (v0), Left/Right bubbles to outer horizontal toolbar; returning restores v0.
		pressKeys(t, h, "right")
		if h.Focused() != idT1 {
			t.Fatalf("Right from vg item = %q, want t1", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != idV0 {
			t.Fatalf("Left back into vg = %q, want remembered v0", h.Focused())
		}

		// Tab from inside innermost hg exits outer toolbar; Shift-Tab restores remembered item (h1).
		pressKeys(t, h, "down") // back to h1
		if h.Focused() != idH1 {
			t.Fatalf("Down to hg = %q, want h1", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/after" {
			t.Fatalf("Tab from innermost hg = %q, want root/after", h.Focused())
		}
		pressKeys(t, h, "shift-tab")
		if h.Focused() != idH1 {
			t.Fatalf("Shift-Tab into outer = %q, want remembered h1", h.Focused())
		}
	})

	t.Run("orthogonal-vert-horiz-vert-style-direction-only", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Toolbar("outer").Vertical().Label("VertOuter").Child(
					Button("t0", "T0"),
					testRovingGroup("hg", false, false,
						Button("h0", "H0"),
						testRovingGroup("vg", true, false,
							Button("v0", "V0"),
							Button("v1", "V1"),
						),
						Button("h1", "H1"),
					),
					Button("t1", "T1"),
				),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 360, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		const (
			idHG = "root/outer/hg"
			idVG = idHG + "/vg"
			idV0 = idVG + "/v0"
			idV1 = idVG + "/v1"
			idH0 = idHG + "/h0"
			idH1 = idHG + "/h1"
			idT0 = "root/outer/t0"
			idT1 = "root/outer/t1"
		)

		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		if !slices.Equal(order, []string{"root/before", idT0, "root/after"}) {
			t.Fatalf("focusOrder = %v, want single Tab stop in vert outer", order)
		}

		h.Focus(idV0)
		pressKeys(t, h, "down")
		if h.Focused() != idV1 {
			t.Fatalf("Down in inner vg = %q, want v1", h.Focused())
		}
		pressKeys(t, h, "home")
		if h.Focused() != idV0 {
			t.Fatalf("Home in inner vg = %q, want v0", h.Focused())
		}
		pressKeys(t, h, "end")
		if h.Focused() != idV1 {
			t.Fatalf("End in inner vg = %q, want v1", h.Focused())
		}
		pressKeys(t, h, "right")
		if h.Focused() != idH1 {
			t.Fatalf("Right from inner vg = %q, want h1 in middle hg", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != idV1 {
			t.Fatalf("Left back to inner vg = %q, want remembered v1", h.Focused())
		}
		pressKeys(t, h, "left")
		if h.Focused() != idH0 {
			t.Fatalf("Left in middle hg = %q, want h0", h.Focused())
		}
		pressKeys(t, h, "down")
		if h.Focused() != idT1 {
			t.Fatalf("Down from middle hg = %q, want t1 in vert outer", h.Focused())
		}
	})

	t.Run("coaxial-group-flattens-into-nearest-roving-group", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				// Horizontal Toolbar -> Vertical Group 1 -> Vertical Group 2 (absorbed into vg1).
				Toolbar("hv").Label("HV").Child(
					Button("a", "A"),
					testRovingGroup("vg1", true, true,
						Button("v0", "V0"),
						testRovingGroup("vg2", true, true,
							Button("v1", "V1"),
							Button("v2", "V2"),
						),
					),
					Button("b", "B"),
				),
				// Standalone 2-layer coaxial groups without a RoleToolbar.
				testRovingGroup("cg0", false, true,
					Button("c0", "C0"),
					testRovingGroup("cg1", false, true,
						Button("c1", "C1"),
						Button("c2", "C2"),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 480, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var initialOrder []string
		h.do(func() { initialOrder = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		wantInitialOrder := []string{"root/hv/a", "root/cg0/c0"}
		if !slices.Equal(initialOrder, wantInitialOrder) {
			t.Fatalf("focusOrder = %v, want %v", initialOrder, wantInitialOrder)
		}

		// 1. hv: vg2 absorbed into vg1 (Up/Down traverses v0 -> v1 -> v2 -> v0, Right leaves to b).
		h.Focus("root/hv/vg1/v0")
		for _, want := range []string{"root/hv/vg1/vg2/v1", "root/hv/vg1/vg2/v2", "root/hv/vg1/v0"} {
			pressKeys(t, h, "down")
			if h.Focused() != want {
				t.Fatalf("hv Down = %q, want %q", h.Focused(), want)
			}
		}
		pressKeys(t, h, "down", "right")
		if h.Focused() != "root/hv/b" {
			t.Fatalf("hv Right from vg2 = %q, want b", h.Focused())
		}

		// 2. Standalone coaxial cg0 -> cg1: cg1 flattens into cg0, so Right from c2
		// wraps to c0 (an active cg1 would wrap within itself to c1).
		h.Focus("root/cg0/c0")
		for _, want := range []string{"root/cg0/cg1/c1", "root/cg0/cg1/c2", "root/cg0/c0"} {
			pressKeys(t, h, "right")
			if h.Focused() != want {
				t.Fatalf("cg0 Right = %q, want %q", h.Focused(), want)
			}
		}
	})
}

func TestRovingOrthogonalRTL(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Column().Gap(8).Child(
			Toolbar("outer").Label("RTL Outer").Child(
				Button("t0", "T0"),
				Div().ID("wrap").Column().Child(
					testRovingGroup("vg", true, true,
						Button("v0", "V0"),
						testRovingGroup("hg", false, true,
							Button("h0", "H0"),
							Button("h1", "H1"),
							Button("h2", "H2"),
						),
					),
				),
				Button("t1", "T1"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 280, LayoutDirection: LayoutDirectionRightToLeft, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	const (
		idHG = "root/outer/wrap/vg/hg"
		idV0 = "root/outer/wrap/vg/v0"
	)

	// In RTL, Left is logical next and Right is logical prev; Home=h0, End=h2.
	h.Focus(idHG + "/h0")
	pressKeys(t, h, "left")
	if h.Focused() != idHG+"/h1" {
		t.Fatalf("RTL Left in hg = %q, want h1", h.Focused())
	}
	pressKeys(t, h, "left", "left") // h2 -> wrap to h0
	if h.Focused() != idHG+"/h0" {
		t.Fatalf("RTL Left wrap in hg = %q, want h0", h.Focused())
	}
	pressKeys(t, h, "right") // wrap backwards to h2
	if h.Focused() != idHG+"/h2" {
		t.Fatalf("RTL Right wrap in hg = %q, want h2", h.Focused())
	}
	pressKeys(t, h, "home")
	if h.Focused() != idHG+"/h0" {
		t.Fatalf("RTL Home in hg = %q, want h0", h.Focused())
	}
	pressKeys(t, h, "end")
	if h.Focused() != idHG+"/h2" {
		t.Fatalf("RTL End in hg = %q, want h2", h.Focused())
	}

	// Vertical Up/Down is unaffected by RTL.
	pressKeys(t, h, "up")
	if h.Focused() != idV0 {
		t.Fatalf("RTL Up from hg = %q, want v0", h.Focused())
	}
	// From v0, RTL Left moves to logical next item t1 in outer toolbar; Right returns to vg (v0).
	pressKeys(t, h, "left")
	if h.Focused() != "root/outer/t1" {
		t.Fatalf("RTL Left from vg = %q, want t1", h.Focused())
	}
	pressKeys(t, h, "right")
	if h.Focused() != idV0 {
		t.Fatalf("RTL Right back to vg = %q, want v0", h.Focused())
	}
}

func TestRovingModalBoundary(t *testing.T) {
	t.Run("modal-boundary-stops-absorption", func(t *testing.T) {
		showDlg := true
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Child(
				Toolbar("bg").Label("Background").Child(
					Button("b0", "B0"),
					testRovingGroup("bgVg", true, true,
						Button("bv0", "BV0"),
						testRovingGroup("bgHg", false, true,
							Button("bh0", "BH0"),
							Button("bh1", "BH1"),
						),
					),
				),
			)
			if showDlg {
				root.Child(
					Dialog("dlg").Title("Modal").Content(
						Column(
							// Horizontal group inside modal with a horizontal background toolbar behind it.
							testRovingGroup("dlgHg", false, true,
								Button("d0", "D0"),
								Button("d1", "D1"),
							),
							Button("d2", "D2"),
						).Gap(6),
					).Confirm("OK", func(*Cx) { showDlg = false }),
				)
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		const idDlgHG = "root/dlg/body/dlgHg"
		var (
			dlgActive         bool
			d0Owner, dlgHG    *node
			parentInsideModal *node
			parentAtModalRoot *node
			bgVg, bgTb        *node
		)
		h.do(func() {
			f := h.w.presented
			dlgHG = f.byID.get(idDlgHG)
			dlgActive = f.isActiveRovingActionGroup(dlgHG)
			d0Owner = f.rovingTabOwner(f.byID.get(idDlgHG + "/d0"))
			// Synthetic non-layer modal node nested inside a same-axis Toolbar:
			// f.blocked(p) must stop enclosingRovingActionParent before crossing modal boundary.
			bgTb = f.byID.get("root/bg")
			bgVg = f.byID.get("root/bg/bgVg")
			bgHg := f.byID.get("root/bg/bgVg/bgHg")
			savedModal := f.modal
			f.modal = bgVg
			parentInsideModal = f.enclosingRovingActionParent(bgHg)
			parentAtModalRoot = f.enclosingRovingActionParent(bgVg)
			f.modal = savedModal
		})
		if !dlgActive {
			t.Fatal("modal roving group should remain active")
		}
		if d0Owner != dlgHG {
			t.Fatalf("rovingTabOwner(d0) = %v, want dlgHg", d0Owner)
		}
		if parentInsideModal != bgVg {
			t.Fatalf("inside modal enclosingRovingActionParent(bgHg) = %v, want bgVg", parentInsideModal)
		}
		if parentAtModalRoot != nil {
			t.Fatalf("enclosingRovingActionParent(modalRoot=bgVg) crossed modal to %v (bgTb=%v)", parentAtModalRoot, bgTb)
		}

		h.Focus(idDlgHG + "/d0")
		pressKeys(t, h, "right")
		if h.Focused() != idDlgHG+"/d1" {
			t.Fatalf("Right inside modal roving group = %q, want d1", h.Focused())
		}
		pressKeys(t, h, "tab")
		if h.Focused() != "root/dlg/body/d2" {
			t.Fatalf("Tab inside modal = %q, want root/dlg/body/d2", h.Focused())
		}

		// Close dialog: background 3-layer orthogonal navigation works cleanly.
		update(h, v, func() { showDlg = false })
		h.Focus("root/bg/bgVg/bgHg/bh0")
		pressKeys(t, h, "right")
		if h.Focused() != "root/bg/bgVg/bgHg/bh1" {
			t.Fatalf("after modal closed, background Right = %q, want bh1", h.Focused())
		}
	})
}

// TestRovingNestedRegression is regression coverage for nested roving trees.
// Every check here also holds under the previous enclosing-Toolbar rule, so
// none of it verifies the nearest-roving-ancestor rule; see the tests above.
func TestRovingNestedRegression(t *testing.T) {
	t.Run("absorption", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Gap(8).Child(
				// Toolbar -> group -> group, all horizontal: both groups flatten into the toolbar.
				Toolbar("coax").Label("Coaxial").Child(
					Button("t0", "T0"),
					testRovingGroup("g1", false, true,
						Button("g1a", "G1A"),
						testRovingGroup("g2", false, true, Button("g2a", "G2A"), Button("g2b", "G2B")),
						Button("g1b", "G1B"),
					),
					Button("t1", "T1"),
				),
				// Horizontal Toolbar -> horizontal group (flattened) -> vertical group (active).
				Toolbar("hhv").Label("HHV").Child(
					Button("x", "X"),
					testRovingGroup("hg", false, true,
						Button("h0", "H0"),
						testRovingGroup("iv", true, true, Button("iv0", "IV0"), Button("iv1", "IV1")),
					),
				),
				// Standalone horizontal -> vertical -> horizontal groups.
				testRovingGroup("sg0", false, true,
					Button("s0", "S0"),
					testRovingGroup("sg1", true, true,
						Button("s1", "S1"),
						testRovingGroup("sg2", false, true, Button("s2a", "S2A"), Button("s2b", "S2B")),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 720, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var order []string
		h.do(func() { order = nodeIDs(h.w.presented.focusOrderWith(h.w.toolbarFocus)) })
		if want := []string{"root/coax/t0", "root/hhv/x", "root/sg0/s0"}; !slices.Equal(order, want) {
			t.Fatalf("focusOrder = %v, want %v", order, want)
		}
		h.Focus("root/coax/t0")
		for _, want := range []string{"root/coax/g1/g1a", "root/coax/g1/g2/g2a", "root/coax/g1/g2/g2b", "root/coax/g1/g1b", "root/coax/t1", "root/coax/t0"} {
			pressKeys(t, h, "right")
			if h.Focused() != want {
				t.Fatalf("coax Right = %q, want %q", h.Focused(), want)
			}
		}
		for _, step := range []struct{ focus, key, want string }{
			{"root/coax/g1/g2/g2a", "end", "root/coax/t1"},
			{"root/hhv/hg/iv/iv0", "down", "root/hhv/hg/iv/iv1"},
			{"root/hhv/hg/iv/iv1", "left", "root/hhv/hg/h0"},
			{"root/sg0/sg1/sg2/s2a", "right", "root/sg0/sg1/sg2/s2b"},
			{"root/sg0/sg1/sg2/s2b", "up", "root/sg0/sg1/s1"},
		} {
			h.Focus(step.focus)
			pressKeys(t, h, step.key)
			if h.Focused() != step.want {
				t.Fatalf("%s from %s = %q, want %q", step.key, step.focus, h.Focused(), step.want)
			}
		}
	})

	t.Run("popover-layer", func(t *testing.T) {
		var trig Ref
		showPop, dropP1 := true, false
		v := newView(func(*Cx) Element {
			hg := testRovingGroup("hg", false, true, Button("h0", "H0").Ref(&trig), Button("h1", "H1"))
			if showPop {
				var p1 Element
				if !dropP1 {
					p1 = Button("p1", "P1")
				}
				hg.Child(Popover("pop").Label("Actions").Trigger(&trig).OnDismiss(func(*Cx) { showPop = false }).
					Content(Column(testRovingGroup("pseg", false, true, Button("p0", "P0"), p1), Button("p2", "P2"))))
			}
			return Div().ID("root").Column().Child(
				Button("before", "Before"),
				Toolbar("outer").Label("Outer").Child(
					Button("t0", "T0"),
					testRovingGroup("vg", true, true, hg, Button("v1", "V1")),
				),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 320, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		const idPop = "root/outer/vg/hg/pop"
		const idPSeg = idPop + "/pseg"
		var psegActive bool
		var order []string
		h.do(func() {
			f := h.w.presented
			psegActive = f.isActiveRovingActionGroup(f.byID.get(idPSeg))
			order = nodeIDs(f.focusOrderWith(h.w.toolbarFocus))
		})
		if !psegActive {
			t.Fatal("roving group inside a Popover was absorbed across the layer boundary")
		}
		if want := []string{"root/before", "root/outer/t0", idPSeg + "/p0", idPop + "/p2", "root/after"}; !slices.Equal(order, want) {
			t.Fatalf("focusOrder = %v, want %v", order, want)
		}
		h.Focus(idPSeg + "/p0")
		pressKeys(t, h, "right")
		if h.Focused() != idPSeg+"/p1" {
			t.Fatalf("Right in Popover group = %q, want p1", h.Focused())
		}
		pressKeys(t, h, "down")
		if h.Focused() != idPSeg+"/p1" {
			t.Fatalf("Down in Popover group escaped to %q", h.Focused())
		}
		update(h, v, func() { dropP1 = true })
		if h.Focused() != idPSeg+"/p0" {
			t.Fatalf("lost p1 recovered to %q, want p0", h.Focused())
		}
		h.Focus(idPop + "/p2")
		update(h, v, func() { showPop = false })
		if h.Focused() != "root/outer/vg/hg/h0" {
			t.Fatalf("closed Popover recovered focus to %q, want h0", h.Focused())
		}
	})

	t.Run("clip-relocation", func(t *testing.T) {
		tbW := float32(420)
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Toolbar("outer").OverflowMode(ToolbarOverflowNone).OverflowHidden().Width(tbW).Label("Clipped").Child(
					Button("t0", "T0").Width(60),
					testRovingGroup("vg", true, true,
						Button("v0", "V0").Width(60),
						testRovingGroup("hg", false, true, Button("h0", "H0").Width(60), Button("h1", "H1").Width(60)),
					),
					Button("t1", "T1").Width(60),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/outer/vg/hg/h1")
		update(h, v, func() { tbW = 62 }) // only t0 stays unclipped
		noErrors(t, h)
		if h.Focused() != "root/outer/t0" {
			t.Fatalf("clipped h1 relocated to %q, want t0", h.Focused())
		}
	})

	t.Run("lost-focus-recovery", func(t *testing.T) {
		dropH1, disableHG, disableVG := false, false, false
		v := newView(func(*Cx) Element {
			var h1 Element
			if !dropH1 {
				h1 = Button("h1", "H1")
			}
			return Div().ID("root").Column().Child(
				Toolbar("outer").Label("Outer").Child(
					Button("t0", "T0"),
					testRovingGroup("vg", true, true,
						testRovingGroup("hg", false, true, Button("h0", "H0"), h1).Disabled(disableHG),
						Button("v1", "V1"),
					).Disabled(disableVG),
					Button("t1", "T1"),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.Focus("root/outer/vg/hg/h1")
		for _, step := range []struct {
			name   string
			change func()
			want   string
		}{
			{"removed item recovers within its group", func() { dropH1 = true }, "root/outer/vg/hg/h0"},
			{"disabled leading group falls back to the following item", func() { disableHG = true }, "root/outer/vg/v1"},
			{"disabled middle group escalates to the preceding outer item", func() { disableVG = true }, "root/outer/t0"},
		} {
			update(h, v, step.change)
			if h.Focused() != step.want {
				t.Fatalf("%s: focus = %q, want %q", step.name, h.Focused(), step.want)
			}
		}
	})
}

func TestToolbarArrowLargeToolbarZeroAllocs(t *testing.T) {
	// toolbarArrow used to collect items into [16]*node buffers; check navigation
	// and zero allocations at and beyond that former inline capacity.
	for _, count := range []int{16, 17, 24} {
		t.Run(fmt.Sprintf("items-%d", count), func(t *testing.T) {
			v := newView(func(*Cx) Element {
				items := make([]Element, count)
				for i := range count {
					items[i] = Button(fmt.Sprintf("b%d", i), fmt.Sprintf("B%d", i)).Width(40)
				}
				return Div().ID("root").Column().Child(
					Toolbar("tb").OverflowMode(ToolbarOverflowNone).Label("Large").Child(items...),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 1800, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			id := func(i int) string { return fmt.Sprintf("root/tb/b%d", i) }
			h.Focus(id(14))
			pressKeys(t, h, "right")
			if h.Focused() != id(15) {
				t.Fatalf("Right from b14 = %q, want %s", h.Focused(), id(15))
			}
			pressKeys(t, h, "right")
			if want := id(16 % count); h.Focused() != want {
				t.Fatalf("Right from b15 = %q, want %s", h.Focused(), want)
			}
			h.Focus(id(count - 1))
			pressKeys(t, h, "right")
			if h.Focused() != id(0) {
				t.Fatalf("Right wrap = %q, want %s", h.Focused(), id(0))
			}
			pressKeys(t, h, "left")
			if h.Focused() != id(count-1) {
				t.Fatalf("Left wrap = %q, want %s", h.Focused(), id(count-1))
			}
			pressKeys(t, h, "home")
			if h.Focused() != id(0) {
				t.Fatalf("Home = %q, want %s", h.Focused(), id(0))
			}
			pressKeys(t, h, "end")
			if h.Focused() != id(count-1) {
				t.Fatalf("End = %q, want %s", h.Focused(), id(count-1))
			}

			var allocs float64
			ok := true
			h.do(func() {
				f := h.w.presented
				tb := f.byID.get("root/tb")
				allocs = testing.AllocsPerRun(100, func() {
					if !h.w.toolbarArrow(tb, f.byID.get(h.w.focus), KeyLeft) {
						ok = false
					}
					if !h.w.toolbarArrow(tb, f.byID.get(h.w.focus), KeyRight) {
						ok = false
					}
				})
			})
			if !ok {
				t.Fatal("toolbarArrow did not handle the key during the alloc check")
			}
			if allocs != 0 {
				t.Fatalf("toolbarArrow with %d items allocated %.2f times, want 0", count, allocs)
			}
		})
	}
}
