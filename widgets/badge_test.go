package widgets_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type mountTrackerComp struct {
	mounts   *int
	unmounts *int
}

func (c *mountTrackerComp) OnMount(*core.Cx) { *c.mounts++ }
func (c *mountTrackerComp) OnUnmount()       { *c.unmounts++ }
func (c *mountTrackerComp) Build(*core.Cx) core.Element {
	return core.Div().ID("target-box").Style(core.NewStyle().Width(40).Height(40).Background(core.ColorSurface).Build())
}

func TestBadgeVariantsSemanticsAndBadgedPassThrough(t *testing.T) {
	t.Parallel()

	// BadgeCount always returns a non-nil builder; visibility is decided at Element().
	if b := widgets.BadgeCount(0); b == nil {
		t.Fatal("BadgeCount(0) must return non-nil builder")
	} else if b.Element() != nil {
		t.Fatal("BadgeCount(0).Element() without ShowZero must return nil")
	}
	if b := widgets.BadgeCount(-5).ShowZero(true); b.Element() != nil {
		t.Fatal("BadgeCount(-5).ShowZero(true).Element() must return nil")
	}
	if widgets.BadgeCount(0).ShowZero(true).Element() == nil {
		t.Fatal("BadgeCount(0).ShowZero(true).Element() must be non-nil")
	}
	if widgets.Badged(nil, widgets.Badge()).Element() != nil {
		t.Fatal("Badged(nil, ...) must return nil Element")
	}

	t.Run("standalone_tones_counts_semantics_never_role_status", func(t *testing.T) {
		t.Parallel()
		overflowStrings := widgets.NewStrings(widgets.Strings{
			CountOverflow: func(limit int) string { return fmt.Sprintf(">%d", limit) },
		})
		emptyOverflowStrings := widgets.NewStrings(widgets.Strings{
			CountOverflow: func(int) string { return "" },
		})
		bRef := core.NewRef()
		gk := core.NewGlobalKey()

		h := dev.NewHeadless(
			core.Column(
				widgets.Badge().ID("dot-anon").Tone(widgets.BadgeDanger).Element(),
				widgets.Badge().ID("dot-named").Tone(widgets.BadgeAccent).Label("Unread").Element(),
				widgets.Badge().ID("dot-empty-lbl").Tone(widgets.BadgeTone(99)).Label("").Element(),
				widgets.BadgeCount(0).ID("cnt-zero").ShowZero(true).Tone(widgets.BadgeSuccess).Element(),
				widgets.BadgeCount(120).ID("cnt-default-max").Max(0).Tone(widgets.BadgeWarning).Element(),
				widgets.WithStrings(overflowStrings, widgets.BadgeCount(150).ID("cnt-custom-overflow").Max(99).Tone(widgets.BadgeNeutral).Element()),
				widgets.WithStrings(emptyOverflowStrings, widgets.BadgeCount(150).ID("cnt-empty-overflow").Max(50).Element()),
				widgets.BadgeText("New").Element(), // anonymous with text -> spliced RoleText
				widgets.BadgeText("Pro").ID("txt-id").Ref(bRef).Private().ScopeID("bs").Key("bk").GlobalKey(gk).
					Paint(core.PaintBindings{}).Style(core.NewStyle().Opacity(0.95).Build()).Element(),
				widgets.BadgeText("").ID("txt-empty").Element(),
				widgets.BadgeText("Hidden").ID("txt-suppressed").Label("").Element(),
				core.Row(
					widgets.BadgeCount(9999).Max(9999).ID("pad-cnt").ScopeID("pc").Element(),
					widgets.BadgeText("9999").ID("pad-txt").ScopeID("pt").Element(),
					widgets.BadgeText("").ID("pad-empty").Element(),
				),
			),
			dev.WithSize(240, 360),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		st := h.SemanticTree()
		// Never default to RoleStatus across the entire tree.
		for node := range st.Root().Descendants() {
			if node.Role() == core.RoleStatus {
				t.Fatalf("Badge must never default to RoleStatus, found on %q (%q)", node.ID(), node.Label())
			}
		}

		if _, ok := st.Find("dot-anon"); ok {
			t.Fatal("anonymous dot badge must be hidden from SemanticTree")
		}
		if _, ok := st.Find("dot-empty-lbl"); ok {
			t.Fatal("empty-label dot badge must be hidden from SemanticTree")
		}
		if _, ok := st.Find("txt-empty"); ok {
			t.Fatal("empty BadgeText without Label must be hidden")
		}
		if _, ok := st.Find("txt-suppressed"); ok {
			t.Fatal(`BadgeText with Label("") must be hidden`)
		}

		dotNamed, ok := st.Find("dot-named")
		if !ok || dotNamed.Role() != core.RoleText || dotNamed.Label() != "Unread" || dotNamed.ChildCount() != 0 {
			t.Fatalf("dot-named mismatch: ok=%v role=%q label=%q children=%d", ok, dotNamed.Role(), dotNamed.Label(), dotNamed.ChildCount())
		}
		cntZero, ok := st.Find("cnt-zero")
		if !ok || cntZero.Role() != core.RoleText || cntZero.Label() != "0" {
			t.Fatalf("cnt-zero mismatch: ok=%v role=%q label=%q", ok, cntZero.Role(), cntZero.Label())
		}
		cntDef, ok := st.Find("cnt-default-max")
		if !ok || cntDef.Label() != "99+" {
			t.Fatalf("cnt-default-max label = %q (ok=%v), want 99+", cntDef.Label(), ok)
		}
		cntCustom, ok := st.Find("cnt-custom-overflow")
		if !ok || cntCustom.Label() != ">99" {
			t.Fatalf("cnt-custom-overflow label = %q (ok=%v), want >99", cntCustom.Label(), ok)
		}
		cntEmptyOv, ok := st.Find("cnt-empty-overflow")
		if !ok || cntEmptyOv.Label() != "50+" {
			t.Fatalf("cnt-empty-overflow fallback label = %q (ok=%v), want 50+", cntEmptyOv.Label(), ok)
		}
		txtID, ok := st.Find("bs/txt-id")
		if !ok || txtID.Role() != core.RoleText || txtID.Label() != "Pro" || !txtID.Private() {
			t.Fatalf("txt-id mismatch: ok=%v role=%q label=%q priv=%v", ok, txtID.Role(), txtID.Label(), txtID.Private())
		}
		if !bRef.NodeID().Valid() {
			t.Fatal("bRef must bind to badge root")
		}

		// Verify all 5 BadgeTone variants + out-of-range fallback resolve to exact LightTheme token backgrounds.
		th := core.LightTheme()
		for _, tc := range []struct {
			id     string
			wantBg core.Color
		}{
			{"dot-anon", core.ColorDangerFill},
			{"dot-named", core.ColorAccentFill},
			{"dot-empty-lbl", core.ColorDangerFill},
			{"cnt-zero", core.ColorSuccessFill},
			{"cnt-default-max", core.ColorWarningFill},
			{"cnt-custom-overflow", core.ColorSurfaceActive},
			{"txt-id", core.ColorSurfaceActive},
		} {
			info, err := dev.Inspect(h, tc.id)
			if err != nil {
				t.Fatalf("Inspect(%s): %v", tc.id, err)
			}
			want := tc.wantBg.Resolve(th)
			if info.Style.Background != want {
				t.Fatalf("%s background = %+v, want %+v", tc.id, info.Style.Background, want)
			}
		}

		// Verify exact PaddingX: BadgeCount=5px, BadgeText=6px, empty BadgeText=0px (ADR-074 §4.5).
		padCnt, err := dev.InspectPath(h, "pc/pad-cnt")
		if err != nil {
			t.Fatalf("InspectPath(pc/pad-cnt): %v", err)
		}
		padCntText, err := dev.InspectPath(h, "pc/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(pc/~text[0]): %v", err)
		}
		padTxt, err := dev.InspectPath(h, "pt/pad-txt")
		if err != nil {
			t.Fatalf("InspectPath(pt/pad-txt): %v", err)
		}
		padTxtText, err := dev.InspectPath(h, "pt/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(pt/~text[0]): %v", err)
		}
		padEmpty, err := dev.Inspect(h, "pad-empty")
		if err != nil {
			t.Fatalf("Inspect(pad-empty): %v", err)
		}
		if padCntLeft := padCntText.Bounds.X - padCnt.Bounds.X; math.Abs(float64(padCntLeft-5)) > 0.5 ||
			math.Abs(float64((padCnt.Bounds.Width-padCntText.Bounds.Width)-10)) > 0.5 {
			t.Fatalf("BadgeCount PaddingX mismatch: box=%+v text=%+v (want 5px per side / 10px total)",
				padCnt.Bounds, padCntText.Bounds)
		}
		if padTxtLeft := padTxtText.Bounds.X - padTxt.Bounds.X; math.Abs(float64(padTxtLeft-6)) > 0.5 ||
			math.Abs(float64((padTxt.Bounds.Width-padTxtText.Bounds.Width)-12)) > 0.5 {
			t.Fatalf("BadgeText PaddingX mismatch: box=%+v text=%+v (want 6px per side / 12px total)",
				padTxt.Bounds, padTxtText.Bounds)
		}
		if padTxt.Bounds.Width != padCnt.Bounds.Width+2 {
			t.Fatalf("BadgeText PaddingX(6) vs BadgeCount PaddingX(5) width mismatch: text=%v count=%v (want diff +2)",
				padTxt.Bounds.Width, padCnt.Bounds.Width)
		}
		if padEmpty.Bounds.Width != 18 || padEmpty.Bounds.Height != 18 {
			t.Fatalf("empty BadgeText bounds = %+v, want 18x18 (PaddingX=0, MinWidth/MinHeight=18)", padEmpty.Bounds)
		}

		// Anonymous BadgeText("New") splices to a single RoleText("New").
		foundAnonNew := false
		for node := range st.Root().Descendants() {
			if node.ID() == "" && node.Role() == core.RoleText && node.Label() == "New" {
				foundAnonNew = true
			}
		}
		if !foundAnonNew {
			t.Fatal(`anonymous BadgeText("New") must splice to single RoleText("New")`)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("badged_align_self_four_corners_rtl_offset_no_unmount_click_passthrough_and_d4475", func(t *testing.T) {
		t.Parallel()
		count := core.NewState(5)
		placement := core.NewState(widgets.BadgeTopEnd)
		dx := core.NewState(float32(0))
		dy := core.NewState(float32(0))
		namedBadge := core.NewState(false)
		dir := core.NewState(core.LayoutDirectionLeftToRight)
		mounts, unmounts, clicks := 0, 0, 0
		bdRef := core.NewRef()
		bdGK := core.NewGlobalKey()
		shellBadgeGK := core.NewGlobalKey()
		moveShellBadge := core.NewState(false)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				badge := widgets.BadgeCount(count.Get(cx)).ID("attached-badge")
				if namedBadge.Get(cx) {
					badge.Label("5 unread")
				}
				target := core.Div(
					core.Mount(func(*core.InitContext) *mountTrackerComp {
						return &mountTrackerComp{mounts: &mounts, unmounts: &unmounts}
					}),
				).ID("click-target").OnClick(func(*core.Cx) { clicks++ })

				var shellBadgeA, shellBadgeB *widgets.BadgeElement
				shellBadge := widgets.BadgeCount(5).ID("shell-b").ScopeID("bsh").Key("bk").GlobalKey(shellBadgeGK).Label("5")
				if moveShellBadge.Get(cx) {
					shellBadgeB = shellBadge
				} else {
					shellBadgeA = shellBadge
				}

				return core.Column(
					widgets.Badged(target, badge).
						ID("badged-wrap").
						Placement(placement.Get(cx)).
						Offset(dx.Get(cx), dy.Get(cx)).
						Ref(bdRef).Private().ScopeID("bd").Key("bdk").GlobalKey(bdGK).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(20).Build()).
						Element(),
					widgets.Badged(
						core.Div().Style(core.NewStyle().Width(24).Height(24).Build()),
						shellBadgeA,
					).ID("badged-shell").ScopeID("bwrap").Element(),
					widgets.Badged(
						core.Div().Style(core.NewStyle().Width(24).Height(24).Build()),
						shellBadgeB,
					).ID("badged-shell-b").ScopeID("bwrap2").Element(),
					// Visible non-nil badges comparing default TopEnd(0,0) vs out-of-range placement + NaN/+Inf offset.
					widgets.Badged(
						core.Div().Style(core.NewStyle().Width(24).Height(24).Build()),
						widgets.BadgeCount(3).ID("def-place-b"),
					).ID("def-place-w").ScopeID("dpw").Element(),
					widgets.Badged(
						core.Div().Style(core.NewStyle().Width(24).Height(24).Build()),
						widgets.BadgeCount(3).ID("bad-place-b"),
					).ID("bad-place-w").ScopeID("bpw").
						Placement(widgets.BadgePlacement(99)).
						Offset(float32(math.NaN()), float32(math.Inf(1))).Element(),
					widgets.Badged(core.Div().Style(core.NewStyle().Width(20).Height(20).Build()), nil).Element(),
				).Style(core.NewStyle().LayoutDirection(dir.Get(cx)).Width(240).Height(320).Build())
			}),
			dev.WithSize(240, 320),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		// AlignSelf(Start) keeps Badged wrapper tight around 40x40 target inside 240 px Column.
		wrapInfo, err := dev.InspectPath(h, "bd/badged-wrap")
		if err != nil {
			t.Fatalf("InspectPath(bd/badged-wrap): %v", err)
		}
		if wrapInfo.Bounds.Width != 40 || wrapInfo.Bounds.Height != 40 {
			t.Fatalf("Badged wrapper bounds = %+v, want 40x40 (AlignSelf Start)", wrapInfo.Bounds)
		}
		if wrapInfo.Style.OverflowX != dev.OverflowVisible || wrapInfo.Style.OverflowY != dev.OverflowVisible {
			t.Fatalf("Badged wrapper overflow = (%v,%v), want OverflowVisible", wrapInfo.Style.OverflowX, wrapInfo.Style.OverflowY)
		}
		if !bdRef.NodeID().Valid() {
			t.Fatal("bdRef must bind to Badged wrapper root")
		}

		// D4475 #3: unnamed attached badge is hidden from SemanticTree.
		if _, ok := h.SemanticTree().Find("bd/attached-badge"); ok {
			t.Fatal("unnamed attached badge must be hidden from SemanticTree (D4475 #3)")
		}

		// Verify exact -4px outset geometry and unclipped VisibleRect == Bounds on Badged TopEnd.
		badgeInfo, err := dev.InspectPath(h, "bd/attached-badge")
		if err != nil {
			t.Fatalf("InspectPath(bd/attached-badge): %v", err)
		}
		if badgeInfo.Bounds.Y != wrapInfo.Bounds.Y-4 ||
			badgeInfo.Bounds.X+badgeInfo.Bounds.Width != wrapInfo.Bounds.X+wrapInfo.Bounds.Width+4 {
			t.Fatalf("BadgeTopEnd -4px outset mismatch: badge=%+v wrap=%+v", badgeInfo.Bounds, wrapInfo.Bounds)
		}
		if badgeInfo.VisibleRect != badgeInfo.Bounds {
			t.Fatalf("attached badge clipped: visible=%+v bounds=%+v", badgeInfo.VisibleRect, badgeInfo.Bounds)
		}
		// Pick a point inside both badge and target overlap region (top-end corner of target).
		overlapPt := core.Point{
			X: wrapInfo.Bounds.X + wrapInfo.Bounds.Width - 2,
			Y: wrapInfo.Bounds.Y + 2,
		}
		if overlapPt.X < badgeInfo.Bounds.X || overlapPt.X > badgeInfo.Bounds.X+badgeInfo.Bounds.Width ||
			overlapPt.Y < badgeInfo.Bounds.Y || overlapPt.Y > badgeInfo.Bounds.Y+badgeInfo.Bounds.Height {
			t.Fatalf("expected attached badge %+v to overlap target top-end %+v", badgeInfo.Bounds, overlapPt)
		}
		h.ClickAt(overlapPt)
		if clicks != 1 {
			t.Fatalf("click on attached badge did not pass through to target: clicks=%d, want 1", clicks)
		}

		// Check all 4 logical corners in LTR (-4px outset) + Offset + RTL mirroring.
		topEndLTR := badgeInfo.Bounds
		placement.Set(widgets.BadgeTopStart)
		h.Frame()
		topStartLTR, _ := dev.InspectPath(h, "bd/attached-badge")
		if topStartLTR.Bounds.X != wrapInfo.Bounds.X-4 || topStartLTR.Bounds.Y != wrapInfo.Bounds.Y-4 {
			t.Fatalf("BadgeTopStart LTR -4px outset mismatch: start=%+v wrap=%+v", topStartLTR.Bounds, wrapInfo.Bounds)
		}

		placement.Set(widgets.BadgeBottomEnd)
		h.Frame()
		botEndLTR, _ := dev.InspectPath(h, "bd/attached-badge")
		if botEndLTR.Bounds.Y+botEndLTR.Bounds.Height != wrapInfo.Bounds.Y+wrapInfo.Bounds.Height+4 || botEndLTR.Bounds.X != topEndLTR.X {
			t.Fatalf("BadgeBottomEnd LTR -4px outset mismatch: bot=%+v wrap=%+v", botEndLTR.Bounds, wrapInfo.Bounds)
		}

		placement.Set(widgets.BadgeBottomStart)
		h.Frame()
		botStartLTR, _ := dev.InspectPath(h, "bd/attached-badge")
		if botStartLTR.Bounds.X != wrapInfo.Bounds.X-4 || botStartLTR.Bounds.Y+botStartLTR.Bounds.Height != wrapInfo.Bounds.Y+wrapInfo.Bounds.Height+4 {
			t.Fatalf("BadgeBottomStart LTR -4px outset mismatch: botStart=%+v wrap=%+v", botStartLTR.Bounds, wrapInfo.Bounds)
		}

		// Offset shifts badge deterministically, and non-finite Offset(NaN, +Inf) normalizes to (0, 0).
		placement.Set(widgets.BadgeTopEnd)
		dx.Set(3)
		dy.Set(5)
		h.Frame()
		shifted, _ := dev.InspectPath(h, "bd/attached-badge")
		if shifted.Bounds.X != topEndLTR.X+3 || shifted.Bounds.Y != topEndLTR.Y+5 {
			t.Fatalf("Offset(3,5) mismatch: got %+v want X=%v Y=%v", shifted.Bounds, topEndLTR.X+3, topEndLTR.Y+5)
		}
		dx.Set(float32(math.NaN()))
		dy.Set(float32(math.Inf(1)))
		h.Frame()
		nonFinite, err := dev.InspectPath(h, "bd/attached-badge")
		if err != nil {
			t.Fatalf("InspectPath(bd/attached-badge) after non-finite offset: %v", err)
		}
		if nonFinite.Bounds != topEndLTR {
			t.Fatalf("Offset(NaN,+Inf) bounds = %+v, want normalized (0,0) bounds %+v", nonFinite.Bounds, topEndLTR)
		}
		// Out-of-range Placement(99) + Offset(NaN, +Inf) on a real visible badge matches default TopEnd + (0, 0).
		defWrap, err := dev.InspectPath(h, "dpw/def-place-w")
		if err != nil {
			t.Fatalf("InspectPath(dpw/def-place-w): %v", err)
		}
		defBadge, err := dev.InspectPath(h, "dpw/def-place-b")
		if err != nil {
			t.Fatalf("InspectPath(dpw/def-place-b): %v", err)
		}
		badWrap, err := dev.InspectPath(h, "bpw/bad-place-w")
		if err != nil {
			t.Fatalf("InspectPath(bpw/bad-place-w): %v", err)
		}
		badBadge, err := dev.InspectPath(h, "bpw/bad-place-b")
		if err != nil {
			t.Fatalf("InspectPath(bpw/bad-place-b): %v", err)
		}
		if (badBadge.Bounds.X-badWrap.Bounds.X) != (defBadge.Bounds.X-defWrap.Bounds.X) ||
			(badBadge.Bounds.Y-badWrap.Bounds.Y) != (defBadge.Bounds.Y-defWrap.Bounds.Y) {
			t.Fatalf("invalid Placement(99)+Offset(NaN,+Inf) relative offset = (%v,%v), want default TopEnd (%v,%v)",
				badBadge.Bounds.X-badWrap.Bounds.X, badBadge.Bounds.Y-badWrap.Bounds.Y,
				defBadge.Bounds.X-defWrap.Bounds.X, defBadge.Bounds.Y-defWrap.Bounds.Y)
		}

		// Attached Badge preserves ScopeID / Key / GlobalKey via applyShellIdentity,
		// keeping the same NodeID when migrated between two Badged parents via shellBadgeGK.
		shellInfoA, err := dev.InspectPath(h, "bwrap/bsh/shell-b")
		if err != nil {
			t.Fatalf("InspectPath(bwrap/bsh/shell-b): %v", err)
		}
		if shellInfoA.Key != "bk" {
			t.Fatalf("attached badge Key = %q, want %q", shellInfoA.Key, "bk")
		}
		if shSem, ok := h.SemanticTree().Find("bwrap/bsh/shell-b"); !ok || shSem.Role() != core.RoleText || shSem.Label() != "5" {
			t.Fatalf("attached badge shell identity sem mismatch: ok=%v role=%q label=%q", ok, shSem.Role(), shSem.Label())
		}
		moveShellBadge.Set(true)
		h.Frame()
		shellInfoB, err := dev.InspectPath(h, "bwrap2/bsh/shell-b")
		if err != nil {
			t.Fatalf("InspectPath(bwrap2/bsh/shell-b) after GlobalKey migration: %v", err)
		}
		if shellInfoB.Key != "bk" {
			t.Fatalf("migrated attached badge Key = %q, want %q", shellInfoB.Key, "bk")
		}
		if shellInfoB.NodeID != shellInfoA.NodeID {
			t.Fatalf("GlobalKey migration changed attached badge NodeID: before=%d after=%d", shellInfoA.NodeID, shellInfoB.NodeID)
		}
		if shSem, ok := h.SemanticTree().Find("bwrap2/bsh/shell-b"); !ok || shSem.Role() != core.RoleText || shSem.Label() != "5" {
			t.Fatalf("migrated attached badge sem mismatch: ok=%v role=%q label=%q", ok, shSem.Role(), shSem.Label())
		}

		// RTL mirrors TopEnd to the left (physical start) side of the target.
		dx.Set(0)
		dy.Set(0)
		dir.Set(core.LayoutDirectionRightToLeft)
		h.Frame()
		topEndRTL, _ := dev.InspectPath(h, "bd/attached-badge")
		wrapRTL, _ := dev.InspectPath(h, "bd/badged-wrap")
		if topEndRTL.Bounds.X >= wrapRTL.Bounds.X+wrapRTL.Bounds.Width/2 {
			t.Fatalf("RTL BadgeTopEnd must mirror to left edge: badge=%+v wrap=%+v", topEndRTL.Bounds, wrapRTL.Bounds)
		}

		// Named attached badge exports as a single RoleText node (D4475 #3).
		namedBadge.Set(true)
		h.Frame()
		namedSem, ok := h.SemanticTree().Find("bd/attached-badge")
		if !ok || namedSem.Role() != core.RoleText || namedSem.Label() != "5 unread" || namedSem.ChildCount() != 0 {
			t.Fatalf("named attached badge mismatch: ok=%v role=%q label=%q children=%d",
				ok, namedSem.Role(), namedSem.Label(), namedSem.ChildCount())
		}

		// Toggling badge visibility off and back on must NEVER unmount target.
		count.Set(0)
		h.Frame()
		if _, err := dev.InspectPath(h, "bd/attached-badge"); err == nil {
			t.Fatal("hidden count=0 attached badge should not be mounted")
		}
		count.Set(2)
		h.Frame()
		if mounts != 1 || unmounts != 0 {
			t.Fatalf("Badged visibility toggle unmounted target: mounts=%d unmounts=%d, want 1/0", mounts, unmounts)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}
