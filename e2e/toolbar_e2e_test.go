package e2e

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestToolbarInWindow(t *testing.T) {
	a := start(t, "e2e/testdata/toolbar")
	a.hello(t)
	obs := a.observe(t)

	sendCmd := func(cmd string) {
		t.Helper()
		arg, _ := json.Marshal(cmd)
		if _, err := a.c.Invoke(agent.InvokeParams{Action: "toolbar.control", Arg: arg}); err != nil {
			t.Fatalf("toolbar.control %q: %v", cmd, err)
		}
	}

	countBoxInk := func(img image.Image, root *agent.Node, bounds [4]float32, bg color.RGBA) int {
		r := rectInImage(img, root, bounds)
		hits := 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
				if colorDistRGB(c, bg) > 24 {
					hits++
				}
			}
		}
		return hits
	}

	countRectDiffs := func(aImg, bImg image.Image, root *agent.Node, bounds [4]float32, minDist int) (diffs, total int) {
		r := rectInImage(aImg, root, bounds)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				ca := color.RGBAModel.Convert(aImg.At(x, y)).(color.RGBA)
				cb := color.RGBAModel.Convert(bImg.At(x, y)).(color.RGBA)
				total++
				if colorDistRGB(ca, cb) >= minDist {
					diffs++
				}
			}
		}
		return diffs, total
	}

	// 1. Wide baseline (LTR): verify horizontal & vertical orientation semantics and full primary bar.
	sendCmd("wide")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Bounds[2] >= 560 &&
			o.Tree.Find("root/tb/pin") != nil &&
			o.Tree.Find("root/tb/bold") != nil &&
			o.Tree.Find("root/tb/export") != nil &&
			o.Tree.Find("root/tb/mode") != nil &&
			o.Tree.Find("root/tb/overflow") == nil
	})

	tbH := obs.Tree.Find("root/tb")
	tbV := obs.Tree.Find("root/tb-vert")
	if tbH == nil || tbH.Role != "toolbar" || tbH.Orientation != "horizontal" {
		t.Fatalf("horizontal toolbar semantic node = %+v, want role=toolbar orientation=horizontal", tbH)
	}
	if tbV == nil || tbV.Role != "toolbar" || tbV.Orientation != "vertical" {
		t.Fatalf("vertical toolbar semantic node = %+v, want role=toolbar orientation=vertical", tbV)
	}

	pin := obs.Tree.Find("root/tb/pin")
	bold := obs.Tree.Find("root/tb/bold")
	exp := obs.Tree.Find("root/tb/export")
	mode := obs.Tree.Find("root/tb/mode")
	if !(pin.Bounds[0] < bold.Bounds[0] && bold.Bounds[0] < exp.Bounds[0] && exp.Bounds[0] < mode.Bounds[0]) {
		t.Fatalf("LTR wide order wrong: pin=%v bold=%v export=%v mode=%v", pin.Bounds, bold.Bounds, exp.Bounds, mode.Bounds)
	}
	if pin.Bounds[0]-tbH.Bounds[0] > 2 {
		t.Fatalf("LTR pin %v did not start at left edge of toolbar %v", pin.Bounds, tbH.Bounds)
	}

	pen := obs.Tree.Find("root/tb-vert/pen")
	erase := obs.Tree.Find("root/tb-vert/erase")
	if pen == nil || erase == nil || pen.Bounds[1]+pen.Bounds[3] >= erase.Bounds[1] {
		t.Fatalf("vertical toolbar layout wrong: pen=%+v erase=%+v", pen, erase)
	}
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb-vert/pen", Op: agent.OpActivate}); err != nil {
		t.Fatalf("activate vertical pen: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return st != nil && strings.Contains(st.Label, "pen=1")
	})

	imgWideLTR := a.decodeScreenshot(t, "toolbar-wide-ltr")
	wideLTRBG := sampleRowEmptyBG(imgWideLTR, obs.Tree, tbH.Bounds, false)
	if hits := countBoxInk(imgWideLTR, obs.Tree, pin.Bounds, wideLTRBG); hits < 15 {
		t.Fatalf("LTR wide pin ink hits=%d, want >= 15", hits)
	}
	if hits := countBoxInk(imgWideLTR, obs.Tree, pen.Bounds, wideLTRBG); hits < 10 {
		t.Fatalf("vertical pen ink hits=%d, want >= 10", hits)
	}
	ltrTrailingEmpty := [4]float32{tbH.Bounds[0] + tbH.Bounds[2] - 50, tbH.Bounds[1] + 2, 46, tbH.Bounds[3] - 4}
	if hits := countBoxInk(imgWideLTR, obs.Tree, ltrTrailingEmpty, wideLTRBG); hits > 2 {
		t.Fatalf("LTR trailing empty region unexpectedly had %d ink pixels", hits)
	}

	// 2. Narrow window: dynamic overflow triggers, pinned item stays, low/trailing items collapse.
	sendCmd("narrow")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Bounds[2] <= 275 &&
			o.Tree.Find("root/tb/pin") != nil &&
			o.Tree.Find("root/tb/overflow") != nil &&
			o.Tree.Find("root/tb/export") == nil &&
			o.Tree.Find("root/tb/mode") == nil
	})
	narrowPin := obs.Tree.Find("root/tb/pin")
	narrowOv := obs.Tree.Find("root/tb/overflow")
	if narrowOv.Role != "button" || narrowOv.HasPopup != "menu" || narrowOv.Expanded == nil || *narrowOv.Expanded {
		t.Fatalf("overflow button = %+v, want button with HasPopup=menu Expanded=false", narrowOv)
	}
	if narrowOv.Bounds[0] <= narrowPin.Bounds[0] {
		t.Fatalf("LTR narrow overflow %v should sit right of pin %v", narrowOv.Bounds, narrowPin.Bounds)
	}
	imgNarrowLTR := a.decodeScreenshot(t, "toolbar-narrow-ltr")
	narrowBG := sampleRowEmptyBG(imgNarrowLTR, obs.Tree, obs.Tree.Find("root/tb").Bounds, false)
	if hits := countBoxInk(imgNarrowLTR, obs.Tree, narrowOv.Bounds, narrowBG); hits < 10 {
		t.Fatalf("LTR narrow overflow button rendered only %d ink pixels", hits)
	}

	// 3. Open overflow menu and activate hidden items (MenuItem, MenuCheckboxItem, MenuRadioGroup).
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow", Op: agent.OpActivate}); err != nil {
		t.Fatalf("open LTR overflow menu: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		ov := o.Tree.Find("root/tb/overflow")
		return ov != nil && ov.Expanded != nil && *ov.Expanded &&
			o.Tree.Find("root/tb/overflow/menu") != nil &&
			o.Tree.Find("root/tb/overflow/menu/bold") != nil &&
			o.Tree.Find("root/tb/overflow/menu/export") != nil &&
			o.Tree.Find("root/tb/overflow/menu/mode/grid") != nil
	})
	obs, _ = a.waitScreenshot(t, "toolbar-overflow-menu-ltr", 3*time.Second, func(o agent.ObserveResult, img image.Image) (bool, string) {
		menuNode := o.Tree.Find("root/tb/overflow/menu")
		if menuNode == nil {
			return false, "overflow menu missing from tree"
		}
		diffs, total := countRectDiffs(img, imgNarrowLTR, o.Tree, menuNode.Bounds, 8)
		if total == 0 || diffs*5 < total {
			return false, fmt.Sprintf("overflow menu interior pixel diff too small: %d/%d", diffs, total)
		}
		return true, ""
	})

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow/menu/export", Op: agent.OpActivate}); err != nil {
		t.Fatalf("activate hidden Export item: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return o.Tree.Find("root/tb/overflow/menu") == nil && st != nil && strings.Contains(st.Label, "export=1")
	})

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow", Op: agent.OpActivate}); err != nil {
		t.Fatalf("reopen LTR overflow menu for bold: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Find("root/tb/overflow/menu/bold") != nil
	})
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow/menu/bold", Op: agent.OpToggle}); err != nil {
		t.Fatalf("toggle hidden Bold item: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return o.Tree.Find("root/tb/overflow/menu") == nil && st != nil && strings.Contains(st.Label, "bold=true")
	})

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow", Op: agent.OpActivate}); err != nil {
		t.Fatalf("reopen LTR overflow menu for grid: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Find("root/tb/overflow/menu/mode/grid") != nil
	})
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow/menu/mode/grid", Op: agent.OpActivate}); err != nil {
		t.Fatalf("activate hidden Grid radio item: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return o.Tree.Find("root/tb/overflow/menu") == nil && st != nil && strings.Contains(st.Label, "mode=Grid")
	})

	// 4. Widen window back: overflow disappears and all items return to the primary bar with preserved state.
	sendCmd("wide")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Bounds[2] >= 560 &&
			o.Tree.Find("root/tb/overflow") == nil &&
			o.Tree.Find("root/tb/bold") != nil &&
			o.Tree.Find("root/tb/export") != nil &&
			o.Tree.Find("root/tb/mode/grid") != nil
	})
	boldWide := obs.Tree.Find("root/tb/bold")
	gridWide := obs.Tree.Find("root/tb/mode/grid")
	if boldWide.Checked == nil || !*boldWide.Checked {
		t.Fatalf("widened bold button lost Checked=true state: %+v", boldWide)
	}
	if gridWide.Checked == nil || !*gridWide.Checked {
		t.Fatalf("widened mode/grid radio lost Checked=true state: %+v", gridWide)
	}
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/pin", Op: agent.OpActivate}); err != nil {
		t.Fatalf("activate restored pin: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return st != nil && strings.Contains(st.Label, "pin=1")
	})

	// 5. RTL mirror layout: wide mirror geometry & pixel distribution, narrow RTL overflow at physical left, and recovery.
	sendCmd("rtl")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		tNode := o.Tree.Find("root/tb")
		pNode := o.Tree.Find("root/tb/pin")
		mNode := o.Tree.Find("root/tb/mode")
		return st != nil && strings.Contains(st.Label, "rtl=true") &&
			tNode != nil && pNode != nil && mNode != nil && mNode.Bounds[0] < pNode.Bounds[0]
	})

	tbRTL := obs.Tree.Find("root/tb")
	pinRTL := obs.Tree.Find("root/tb/pin")
	boldRTL := obs.Tree.Find("root/tb/bold")
	expRTL := obs.Tree.Find("root/tb/export")
	modeRTL := obs.Tree.Find("root/tb/mode")
	if !(modeRTL.Bounds[0] < expRTL.Bounds[0] && expRTL.Bounds[0] < boldRTL.Bounds[0] && boldRTL.Bounds[0] < pinRTL.Bounds[0]) {
		t.Fatalf("RTL wide order wrong: mode=%v export=%v bold=%v pin=%v", modeRTL.Bounds, expRTL.Bounds, boldRTL.Bounds, pinRTL.Bounds)
	}
	if (tbRTL.Bounds[0]+tbRTL.Bounds[2])-(pinRTL.Bounds[0]+pinRTL.Bounds[2]) > 2 {
		t.Fatalf("RTL pin %v did not anchor to right edge of toolbar %v", pinRTL.Bounds, tbRTL.Bounds)
	}

	imgWideRTL := a.decodeScreenshot(t, "toolbar-wide-rtl")
	wideRTLBG := sampleRowEmptyBG(imgWideRTL, obs.Tree, tbRTL.Bounds, true)
	if hits := countBoxInk(imgWideRTL, obs.Tree, pinRTL.Bounds, wideRTLBG); hits < 15 {
		t.Fatalf("RTL wide pin ink hits=%d, want >= 15", hits)
	}
	rtlLeadingEmpty := [4]float32{tbRTL.Bounds[0] + 4, tbRTL.Bounds[1] + 2, 46, tbRTL.Bounds[3] - 4}
	if hits := countBoxInk(imgWideRTL, obs.Tree, rtlLeadingEmpty, wideRTLBG); hits > 2 {
		t.Fatalf("RTL left empty region unexpectedly had %d ink pixels", hits)
	}

	// Narrow in RTL: overflow button must sit at the physical left edge.
	sendCmd("narrow")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Bounds[2] <= 275 &&
			o.Tree.Find("root/tb/pin") != nil &&
			o.Tree.Find("root/tb/overflow") != nil &&
			o.Tree.Find("root/tb/export") == nil
	})
	rtlNarrowPin := obs.Tree.Find("root/tb/pin")
	rtlNarrowOv := obs.Tree.Find("root/tb/overflow")
	if rtlNarrowOv.Bounds[0] >= rtlNarrowPin.Bounds[0] {
		t.Fatalf("RTL narrow overflow %v should sit left of pin %v", rtlNarrowOv.Bounds, rtlNarrowPin.Bounds)
	}
	imgNarrowRTL := a.decodeScreenshot(t, "toolbar-narrow-rtl")
	narrowRTLBG := sampleRowEmptyBG(imgNarrowRTL, obs.Tree, obs.Tree.Find("root/tb").Bounds, true)
	if hits := countBoxInk(imgNarrowRTL, obs.Tree, rtlNarrowOv.Bounds, narrowRTLBG); hits < 10 {
		t.Fatalf("RTL narrow overflow button rendered only %d ink pixels", hits)
	}

	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow", Op: agent.OpActivate}); err != nil {
		t.Fatalf("open RTL overflow menu: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		return o.Tree.Find("root/tb/overflow/menu/export") != nil
	})
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/tb/overflow/menu/export", Op: agent.OpActivate}); err != nil {
		t.Fatalf("activate RTL hidden Export item: %v", err)
	}
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		st := o.Tree.Find("root/status")
		return o.Tree.Find("root/tb/overflow/menu") == nil && st != nil && strings.Contains(st.Label, "export=2")
	})

	// Recover wide in RTL.
	sendCmd("wide")
	obs = a.waitObs(t, func(o agent.ObserveResult) bool {
		pNode := o.Tree.Find("root/tb/pin")
		mNode := o.Tree.Find("root/tb/mode")
		return o.Tree.Bounds[2] >= 560 &&
			o.Tree.Find("root/tb/overflow") == nil &&
			pNode != nil && mNode != nil && mNode.Bounds[0] < pNode.Bounds[0]
	})
}
