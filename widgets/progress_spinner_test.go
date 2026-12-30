package widgets_test

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func imagesEqual(a, b *image.RGBA) bool {
	if a.Bounds() != b.Bounds() {
		return false
	}
	if len(a.Pix) != len(b.Pix) {
		return false
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			return false
		}
	}
	return true
}

func TestProgressBarSameShellSpinnerColorAndAnimationTime(t *testing.T) {
	t.Parallel()

	t.Run("progress_bar_same_shell_clamping_animation_time_rtl_and_transparent_color", func(t *testing.T) {
		t.Parallel()
		indet := core.NewState(false)
		val := core.NewState(float32(0.5))
		show := core.NewState(true)
		hideStyle := core.NewState(false)
		dir := core.NewState(core.LayoutDirectionLeftToRight)
		pbRef := core.NewRef()
		pbGK := core.NewGlobalKey()

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				if !show.Get(cx) {
					return core.Div().Style(core.NewStyle().Width(200).Height(40).Build())
				}
				pb := widgets.ProgressBar(val.Get(cx)).ID("pb").Label("Upload").Ref(pbRef).
					Private().ScopeID("ps").Key("pk").GlobalKey(pbGK).Paint(core.PaintBindings{})
				if indet.Get(cx) {
					pb.Indeterminate()
				}
				if hideStyle.Get(cx) {
					pb.Style(core.NewStyle().Hidden(true).Build())
				} else {
					pb.Style(core.NewStyle().Width(160).Build())
				}
				return core.Column(
					pb.Element(),
					widgets.ProgressBar(0.6).ID("pb-zero-size").Style(core.NewStyle().Width(0).Height(0).Build()).Element(),
				).Style(core.NewStyle().LayoutDirection(dir.Get(cx)).Width(200).Height(60).Build())
			}),
			dev.WithSize(200, 60),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		// Determinate mode: Animating() == false, exact Range/Value/ValueText, and stable NodeID.
		if h.Animating() {
			t.Fatal("determinate ProgressBar must report Animating() == false")
		}
		initialNodeID := pbRef.NodeID()
		if !initialNodeID.Valid() {
			t.Fatal("pbRef must bind on initial frame")
		}
		sn, ok := h.SemanticTree().Find("ps/pb")
		if !ok || sn.Role() != core.RoleProgressBar || sn.Label() != "Upload" || sn.Value() != "0.5" || sn.ValueText() != "50%" || !sn.Private() {
			t.Fatalf("determinate ProgressBar sem mismatch: ok=%v role=%q label=%q val=%q vt=%q priv=%v",
				ok, sn.Role(), sn.Label(), sn.Value(), sn.ValueText(), sn.Private())
		}
		minV, maxV, hasRange := sn.Range()
		if !hasRange || minV != 0 || maxV != 1 {
			t.Fatalf("determinate ProgressBar range = (%v, %v, %v), want (0, 1, true)", minV, maxV, hasRange)
		}

		// Clamping: NaN, -5, 99.
		for _, tc := range []struct {
			in     float32
			wantV  string
			wantVT string
		}{
			{float32(math.NaN()), "0", "0%"},
			{-5, "0", "0%"},
			{99, "1", "100%"},
		} {
			val.Set(tc.in)
			h.Frame()
			sn, _ = h.SemanticTree().Find("ps/pb")
			if sn.Value() != tc.wantV || sn.ValueText() != tc.wantVT {
				t.Fatalf("ProgressBar(%v) got val=%q vt=%q, want %q/%q", tc.in, sn.Value(), sn.ValueText(), tc.wantV, tc.wantVT)
			}
		}

		// Switch determinate -> indeterminate: SAME NodeID/Ref, clears Range/Value, Animating() == true.
		indet.Set(true)
		h.Frame()
		if pbRef.NodeID() != initialNodeID {
			t.Fatalf("ProgressBar shell NodeID changed on mode switch: got %d, want %d", pbRef.NodeID(), initialNodeID)
		}
		if !h.Animating() {
			t.Fatal("indeterminate ProgressBar must report Animating() == true")
		}
		sn, _ = h.SemanticTree().Find("ps/pb")
		if _, _, hr := sn.Range(); hr || sn.Value() != "" || sn.ValueText() != "" {
			t.Fatalf("indeterminate ProgressBar must clear Range/Value/ValueText: hasRange=%v val=%q vt=%q", hr, sn.Value(), sn.ValueText())
		}

		// Advancing manual clock drives Paint-only animation (Renders+0, Layouts+0, Paints+).
		img0, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot at t=0: %v", err)
		}
		cBefore := h.Counters()
		h.Advance(450 * time.Millisecond)
		h.Frame()
		cAfter := h.Counters()
		if cAfter.Renders != cBefore.Renders || cAfter.Layouts != cBefore.Layouts || cAfter.Paints <= cBefore.Paints {
			t.Fatalf("indeterminate ProgressBar advance counters: before=%+v after=%+v, want Renders+0 Layouts+0 Paints+",
				cBefore, cAfter)
		}
		img1, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot at t=450ms: %v", err)
		}
		if imagesEqual(img0, img1) {
			t.Fatal("indeterminate ProgressBar visual did not advance after 450ms")
		}

		// Advance past 50% (t=1050ms) to exercise second half of easeInOutQuad + RTL sweep.
		h.Advance(600 * time.Millisecond)
		h.Frame()
		imgLTR, _ := h.Screenshot()
		dir.Set(core.LayoutDirectionRightToLeft)
		h.Frame()
		imgRTL, _ := h.Screenshot()
		if imagesEqual(imgLTR, imgRTL) {
			t.Fatal("indeterminate ProgressBar RTL sweep did not mirror visually")
		}

		// Hiding, switching back to determinate, and unmounting all stop animation.
		hideStyle.Set(true)
		h.Frame()
		if h.Animating() {
			t.Fatal("hidden indeterminate ProgressBar must report Animating() == false")
		}
		hideStyle.Set(false)
		h.Frame()
		if !h.Animating() {
			t.Fatal("restored indeterminate ProgressBar must report Animating() == true")
		}
		indet.Set(false)
		h.Frame()
		if pbRef.NodeID() != initialNodeID || h.Animating() {
			t.Fatalf("back to determinate: nodeID=%d want %d, animating=%v want false", pbRef.NodeID(), initialNodeID, h.Animating())
		}
		indet.Set(true)
		h.Frame()
		show.Set(false)
		h.Frame()
		if h.Animating() {
			t.Fatal("unmounted indeterminate ProgressBar must report Animating() == false")
		}

		// Explicit core.Transparent color must differ visually from default ColorAccent.
		hDef := dev.NewHeadless(
			widgets.ProgressBar(0.7).Style(core.NewStyle().Width(120).Build()).Element(),
			dev.WithSize(140, 20),
			dev.WithManualClock(),
		)
		defer hDef.Close()
		hTrans := dev.NewHeadless(
			widgets.ProgressBar(0.7).Color(core.Transparent).Style(core.NewStyle().Width(120).Build()).Element(),
			dev.WithSize(140, 20),
			dev.WithManualClock(),
		)
		defer hTrans.Close()
		imgDef, _ := hDef.Screenshot()
		imgTrans, _ := hTrans.Screenshot()
		if imagesEqual(imgDef, imgTrans) {
			t.Fatal("ProgressBar.Color(core.Transparent) must differ from default ColorAccent fill")
		}

		// Determinate RTL fill mirrors visually.
		hDetLTR := dev.NewHeadless(
			core.Div(widgets.ProgressBar(0.35).Style(core.NewStyle().Width(120).Build()).Element()).
				Style(core.NewStyle().LayoutDirection(core.LayoutDirectionLeftToRight).Build()),
			dev.WithSize(140, 20),
		)
		defer hDetLTR.Close()
		hDetRTL := dev.NewHeadless(
			core.Div(widgets.ProgressBar(0.35).Style(core.NewStyle().Width(120).Build()).Element()).
				Style(core.NewStyle().LayoutDirection(core.LayoutDirectionRightToLeft).Build()),
			dev.WithSize(140, 20),
		)
		defer hDetRTL.Close()
		dL, _ := hDetLTR.Screenshot()
		dR, _ := hDetRTL.Screenshot()
		if imagesEqual(dL, dR) {
			t.Fatal("determinate ProgressBar RTL fill must mirror visually")
		}
	})

	t.Run("spinner_control_sizes_custom_size_color_transparent_and_animation_time", func(t *testing.T) {
		t.Parallel()
		show := core.NewState(true)
		spRef := core.NewRef()
		spGK := core.NewGlobalKey()

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				if !show.Get(cx) {
					return core.Div()
				}
				return core.Column(
					core.WithControlSize(core.ControlSizeCompact, widgets.Spinner().ID("sp-compact").Label("Busy").Element()),
					core.WithControlSize(core.ControlSizeRegular, widgets.Spinner().ID("sp-regular").Ref(spRef).Private().
						ScopeID("ss").Key("sk").GlobalKey(spGK).Paint(core.PaintBindings{}).
						Style(core.NewStyle().Opacity(1).Build()).Element()),
					core.WithControlSize(core.ControlSizeLarge, widgets.Spinner().ID("sp-large").Element()),
					widgets.Spinner().ID("sp-explicit").Size(24).Element(),
					widgets.Spinner().ID("sp-invalid").Size(-3).Element(),
					widgets.Spinner().ID("sp-nan").Size(float32(math.NaN())).Element(),
					widgets.Spinner().ID("sp-zero-box").Style(core.NewStyle().Width(0).Height(0).Build()).Element(),
				)
			}),
			dev.WithSize(200, 200),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		if !h.Animating() {
			t.Fatal("visible Spinner must report Animating() == true")
		}
		if !spRef.NodeID().Valid() {
			t.Fatal("spRef must bind to Spinner root")
		}
		for _, tc := range []struct {
			id   string
			want float32
		}{
			{"sp-compact", 12},
			{"ss/sp-regular", 14},
			{"sp-large", 16},
			{"sp-explicit", 24},
			{"sp-invalid", 14},
			{"sp-nan", 14},
		} {
			info, err := dev.InspectPath(h, tc.id)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", tc.id, err)
			}
			if info.Bounds.Width != tc.want || info.Bounds.Height != tc.want {
				t.Fatalf("Spinner %s bounds = %vx%v, want %vx%v", tc.id, info.Bounds.Width, info.Bounds.Height, tc.want, tc.want)
			}
		}

		// Semantic role is RoleProgressBar with no Range/Value.
		sn, ok := h.SemanticTree().Find("sp-compact")
		if !ok || sn.Role() != core.RoleProgressBar || sn.Label() != "Busy" || sn.Value() != "" {
			t.Fatalf("sp-compact sem mismatch: ok=%v role=%q label=%q val=%q", ok, sn.Role(), sn.Label(), sn.Value())
		}
		if _, _, hr := sn.Range(); hr {
			t.Fatal("Spinner must not expose a semantic Range")
		}

		// Paint-only clock progression: Renders+0, Layouts+0, Paints+.
		cBefore := h.Counters()
		img0, _ := h.Screenshot()
		h.Advance(200 * time.Millisecond)
		h.Frame()
		cAfter := h.Counters()
		if cAfter.Renders != cBefore.Renders || cAfter.Layouts != cBefore.Layouts || cAfter.Paints <= cBefore.Paints {
			t.Fatalf("Spinner advance counters: before=%+v after=%+v, want Renders+0 Layouts+0 Paints+", cBefore, cAfter)
		}
		img1, _ := h.Screenshot()
		if imagesEqual(img0, img1) {
			t.Fatal("Spinner visual did not rotate after 200ms")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}

		// Unmounting stops animation.
		show.Set(false)
		h.Frame()
		if h.Animating() {
			t.Fatal("unmounted Spinner must report Animating() == false")
		}

		// Explicit core.Transparent differs visually from default ColorAccent.
		hDef := dev.NewHeadless(widgets.Spinner().Size(24).Element(), dev.WithSize(40, 40), dev.WithManualClock())
		defer hDef.Close()
		hTrans := dev.NewHeadless(widgets.Spinner().Size(24).Color(core.Transparent).Element(), dev.WithSize(40, 40), dev.WithManualClock())
		defer hTrans.Close()
		dImg, _ := hDef.Screenshot()
		tImg, _ := hTrans.Screenshot()
		if imagesEqual(dImg, tImg) {
			t.Fatal("Spinner.Color(core.Transparent) must differ from default ColorAccent")
		}
	})

	t.Run("headless_without_manual_clock_stationary_and_manual_clock_animates", func(t *testing.T) {
		t.Parallel()

		// Default headless window (ManualClock: false): Indeterminate ProgressBar and Spinner
		// stay stationary (Animating() == false) and render deterministically across frames.
		tick := core.NewState(0)
		hStatic := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				_ = tick.Get(cx)
				return core.Column(
					widgets.ProgressBar(0.5).Indeterminate().ID("static-pb").Style(core.NewStyle().Width(140).Build()).Element(),
					widgets.Spinner().ID("static-sp").Size(24).Element(),
				).Style(core.NewStyle().Gap(8).Build())
			}),
			dev.WithSize(180, 60),
			dev.WithVerifyIncremental(true),
		)
		defer hStatic.Close()

		if hStatic.Animating() {
			t.Fatal("Indeterminate ProgressBar and Spinner in default headless (no ManualClock) must report Animating() == false")
		}
		img0, err := hStatic.Screenshot()
		if err != nil {
			t.Fatalf("static headless Screenshot frame 0: %v", err)
		}
		if err := hStatic.VerifyIncremental(); err != nil {
			t.Fatalf("static headless VerifyIncremental frame 0: %v", err)
		}

		hStatic.Frame()
		tick.Set(1)
		hStatic.Frame()
		if hStatic.Animating() {
			t.Fatal("default headless (no ManualClock) must remain Animating() == false after subsequent frames")
		}
		img1, err := hStatic.Screenshot()
		if err != nil {
			t.Fatalf("static headless Screenshot frame 2: %v", err)
		}
		if !imagesEqual(img0, img1) {
			t.Fatal("default headless (no ManualClock) ProgressBar/Spinner pixels drifted across frames")
		}
		if err := hStatic.VerifyIncremental(); err != nil {
			t.Fatalf("static headless VerifyIncremental frame 2: %v", err)
		}

		// Headless window with ManualClock: both controls report Animating() == true and advance with manual clock.
		hManual := dev.NewHeadless(
			core.Column(
				widgets.ProgressBar(0.5).Indeterminate().ID("manual-pb").Style(core.NewStyle().Width(140).Build()).Element(),
				widgets.Spinner().ID("manual-sp").Size(24).Element(),
			).Style(core.NewStyle().Gap(8).Build()),
			dev.WithSize(180, 60),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer hManual.Close()

		if !hManual.Animating() {
			t.Fatal("ManualClock headless ProgressBar/Spinner must report Animating() == true")
		}
		imgM0, err := hManual.Screenshot()
		if err != nil {
			t.Fatalf("ManualClock Screenshot t=0: %v", err)
		}
		hManual.Advance(350 * time.Millisecond)
		hManual.Frame()
		if !hManual.Animating() {
			t.Fatal("ManualClock headless ProgressBar/Spinner must remain Animating() == true after Advance")
		}
		imgM1, err := hManual.Screenshot()
		if err != nil {
			t.Fatalf("ManualClock Screenshot t=350ms: %v", err)
		}
		if imagesEqual(imgM0, imgM1) {
			t.Fatal("ManualClock headless ProgressBar/Spinner pixels did not advance after 350ms")
		}
		if err := hManual.VerifyIncremental(); err != nil {
			t.Fatalf("ManualClock VerifyIncremental: %v", err)
		}
	})
}
