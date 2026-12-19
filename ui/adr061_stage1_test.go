package ui

import (
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestADR061Stage1SemAttrsLayoutAndZeroAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(semAttrs{}); got != 192 {
			t.Fatalf("semAttrs size = %d, want 192", got)
		}
		if off := unsafe.Offsetof(semAttrs{}.live); off != 84 {
			t.Fatalf("semAttrs.live offset = %d, want 84", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.sortDir); off != 91 {
			t.Fatalf("semAttrs.sortDir offset = %d, want 91", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.roving); off != 172 {
			t.Fatalf("semAttrs.roving offset = %d, want 172", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.orientation); off != 173 {
			t.Fatalf("semAttrs.orientation offset = %d, want 173", off)
		}
	}

	d := Div().ID("clean")
	allocs := testing.AllocsPerRun(100, func() {
		d.Invalid(false)
	})
	if allocs != 0 {
		t.Fatalf("Div().Invalid(false) allocs = %v, want 0", allocs)
	}
	if d.sem != nil {
		t.Fatal("Div().Invalid(false) unexpectedly allocated semAttrs")
	}
	d.Invalid(true)
	if !d.isInvalid() {
		t.Fatal("Div().Invalid(true) did not record invalid state")
	}
	d.Invalid(false)
	if d.isInvalid() {
		t.Fatal("Div().Invalid(false) did not clear invalid state")
	}
}

func TestADR061Stage1ProgressSemantics(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			ProgressBar(0.4).ID("bar").Label("Upload"),
			ProgressBar(0).Indeterminate().ID("ind").Label("Working"),
			Spinner().ID("spin").Label("Loading"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var p axWindow
	var firstSem *agent.Node
	h.do(func() {
		w := h.w
		w.plat, w.surface = &p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(v)
		w.produceFrame(true)
		firstSem = w.presented.sem.Find("root/bar")
		var s semBuilder
		second := s.build(w.presented, "").n.Find("root/bar")
		if firstSem.Min == nil || second.Min == nil || firstSem.Min != second.Min ||
			firstSem.Max == nil || second.Max == nil || firstSem.Max != second.Max {
			t.Fatalf("ProgressBar Min/Max pointers not reused: %p vs %p, %p vs %p",
				firstSem.Min, second.Min, firstSem.Max, second.Max)
		}
	})

	bar := h.Find("root/bar")
	if bar == nil || bar.Value != "0.4" || bar.Min == nil || *bar.Min != 0 || bar.Max == nil || *bar.Max != 1 {
		t.Fatalf("determinate ProgressBar semantic node = %+v", bar)
	}
	for _, forbidden := range []string{agent.OpSetValue, "increment", "decrement"} {
		if slices.Contains(bar.Actions, forbidden) {
			t.Fatalf("ProgressBar exposed range action %q: %v", forbidden, bar.Actions)
		}
	}
	barAX := findAX(p.trees[0], "root/bar")
	if barAX == nil || barAX.Min == nil || *barAX.Min != 0 || barAX.Max == nil || *barAX.Max != 1 || barAX.Value != "0.4" {
		t.Fatalf("determinate ProgressBar AXNode = %+v", barAX)
	}
	for _, forbidden := range []string{"set_value", "increment", "decrement"} {
		if slices.Contains(barAX.Actions, forbidden) {
			t.Fatalf("ProgressBar AXNode exposed range action %q: %v", forbidden, barAX.Actions)
		}
	}

	for _, id := range []string{"root/ind", "root/spin"} {
		sn := h.Find(id)
		if sn == nil || sn.Value != "" || sn.Min != nil || sn.Max != nil || len(sn.Actions) != 0 {
			t.Fatalf("indeterminate %s semantic node = %+v", id, sn)
		}
		ax := findAX(p.trees[0], id)
		if ax == nil || ax.Value != "" || ax.Min != nil || ax.Max != nil || len(ax.Actions) != 0 {
			t.Fatalf("indeterminate %s AXNode = %+v", id, ax)
		}
	}
}

func TestADR061Stage1OrientationSemantics(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Width(400).Height(500).Child(
			Toolbar("tb-h").Label("Horiz").Child(Button("a", "A"), Button("b", "B")),
			Toolbar("tb-v").Vertical().Label("Vert").Child(Button("a", "A"), Button("b", "B")),
			Split("sp-h",
				Pane("left", Div().ID("lc")).Size(150),
				Pane("right", Div().ID("rc")).Flex(1),
			).Width(300).Height(80),
			Split("sp-v",
				Pane("top", Div().ID("tc")).Size(60),
				Pane("bottom", Div().ID("bc")).Flex(1),
			).Vertical().Width(300).Height(160),
			Slider("sl-h", 5, 0, 10).Label("H"),
			Slider("sl-v", 5, 0, 10).Vertical().Label("V").Height(80),
			RangeSlider("rs-h", 2, 8, 0, 10).Label("RH"),
			RangeSlider("rs-v", 2, 8, 0, 10).Vertical().Label("RV").Height(80),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var p axWindow
	h.do(func() {
		w := h.w
		w.plat, w.surface = &p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(v)
		w.produceFrame(true)
	})

	cases := []struct {
		id   string
		want string
	}{
		{"root/tb-h", "horizontal"},
		{"root/tb-v", "vertical"},
		{"root/sp-h/left-divider", "vertical"},
		{"root/sp-v/top-divider", "horizontal"},
		{"root/sl-h", "horizontal"},
		{"root/sl-v", "vertical"},
		{"root/rs-h/start", "horizontal"},
		{"root/rs-h/end", "horizontal"},
		{"root/rs-v/start", "vertical"},
		{"root/rs-v/end", "vertical"},
	}
	for _, tc := range cases {
		sn := h.Find(tc.id)
		if sn == nil || sn.Orientation != tc.want {
			t.Fatalf("%s semantic orientation = %+v, want %q", tc.id, sn, tc.want)
		}
		ax := findAX(p.trees[0], tc.id)
		if ax == nil || ax.Orientation != tc.want {
			t.Fatalf("%s AX orientation = %+v, want %q", tc.id, ax, tc.want)
		}
	}

	// Verify vertical toolbar roving still tracks vertical arrow keys via orientation.
	h.Focus("root/tb-v/a")
	if got := h.Focused(); got != "root/tb-v/a" {
		t.Fatalf("focused = %q, want root/tb-v/a", got)
	}
	if err := h.Press("down"); err != nil {
		t.Fatal(err)
	}
	if got := h.Focused(); got != "root/tb-v/b" {
		t.Fatalf("after Down on vertical toolbar, focus = %q, want root/tb-v/b", got)
	}
}

func TestADR061Stage1LiveSemantics(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			InfoBar("info", InfoBarInformational).Title("Note"),
			InfoBar("err", InfoBarError).Title("Alert"),
			Button("t-info", "Info").OnClick(func(cx *Cx) {
				cx.Toast(Toast{Text: "Saved", Kind: ToastInfo, Duration: time.Second})
			}),
			Button("t-err", "Err").OnClick(func(cx *Cx) {
				cx.Toast(Toast{Text: "Failed", Kind: ToastError, Duration: time.Second})
			}),
			Calendar("cal", DateOf(2026, time.November, 15)).Label("Date"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 600, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if err := h.Click("root/t-info"); err != nil {
		t.Fatal(err)
	}
	if err := h.Click("root/t-err"); err != nil {
		t.Fatal(err)
	}

	var p axWindow
	h.do(func() {
		w := h.w
		w.plat, w.surface = &p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(v)
		w.produceFrame(true)
	})

	for _, tc := range []struct {
		id, role, live string
	}{
		{"root/info", string(RoleStatus), "polite"},
		{"root/err", string(RoleAlert), "assertive"},
		{"toasts/t1", string(RoleStatus), "polite"},
		{"toasts/t2", string(RoleAlert), "assertive"},
		{"root/cal/month", string(RoleButton), "polite"},
	} {
		sn := h.Find(tc.id)
		if sn == nil || sn.Role != tc.role || sn.Live != tc.live {
			t.Fatalf("%s sem node = %+v, want role %q live %q", tc.id, sn, tc.role, tc.live)
		}
		if direct := axNode(sn, nil); direct.Live != tc.live {
			t.Fatalf("%s direct axNode live = %q, want %q", tc.id, direct.Live, tc.live)
		}
		if ax := findAX(p.trees[0], tc.id); ax == nil || ax.Live != tc.live {
			t.Fatalf("%s published AXNode = %+v, want live %q", tc.id, ax, tc.live)
		}
	}
}

func TestADR061Stage1OrthogonalInvalidAllControls(t *testing.T) {
	var (
		tf, ta, sf, ed, cb string
		nf                 = 1.0
		sel                = 0
		chk                = true
		sw                 = false
		rg                 = 1
		sl                 = float32(4)
		rlo, rhi           = float32(2), float32(8)
		dv                 = DateOf(2026, time.November, 15)
		tv                 = TimeOf(9, 30, 0)
		invalidFlag        = true
		fieldErr           = ""
	)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Width(500).Height(900).Child(
			Div().ID("div").Invalid(invalidFlag).Label("Custom"),
			TextField("tf", tf).OnChange(func(_ *Cx, s string) { tf = s }).Label("TF").Invalid(invalidFlag),
			TextArea("ta", ta).OnChange(func(_ *Cx, s string) { ta = s }).Label("TA").Invalid(invalidFlag),
			SearchField("sf", sf).OnChange(func(_ *Cx, s string) { sf = s }).Label("SF").Invalid(invalidFlag),
			Editor("ed", ed).OnChange(func(_ *Cx, s string) { ed = s }).Label("ED").Invalid(invalidFlag),
			NumberField("nf", nf).Label("NF").Invalid(invalidFlag),
			Combobox("cb", cb, []string{"a", "b"}).OnChange(func(_ *Cx, s string) { cb = s }).Label("CB").Invalid(invalidFlag),
			DateField("df", dv).Label("DF").Invalid(invalidFlag),
			TimeField("tmf", tv).Label("TMF").Invalid(invalidFlag),
			SelectStrings("sel", []string{"One", "Two"}).SelectedKey([]string{"One", "Two"}[sel]).Label("SEL").Invalid(invalidFlag),
			Checkbox("chk", chk).Text("Agree").Invalid(invalidFlag),
			Checkbox("sw", sw).Switch().Text("Wifi").Invalid(invalidFlag),
			RadioGroup("rg", rg).Label("RG").Invalid(invalidFlag).Child(
				Radio("r1", 1).Text("First"),
				Radio("r2", 2).Text("Second"),
			),
			Slider("sl", sl, 0, 10).Label("SL").Invalid(invalidFlag),
			RangeSlider("rs", rlo, rhi, 0, 10).Label("RS").Invalid(invalidFlag),
			Field("FE", TextField("in-err", tf).OnChange(func(_ *Cx, s string) { tf = s }).Invalid(false)).Error(fieldErr),
			Field("FC", Checkbox("in-ctrl", false).Text("C").Invalid(invalidFlag)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 950, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	allIDs := []string{
		"root/div", "root/tf", "root/ta", "root/sf", "root/ed",
		"root/nf", "root/cb", "root/df", "root/tmf", "root/sel",
		"root/chk", "root/sw", "root/rg", "root/sl", "root/rs",
	}

	checkTree := func(want bool, wantErrOnly bool) {
		var p axWindow
		h.do(func() {
			w := h.w
			w.plat, w.surface = &p, &countingSurface{}
			defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
			w.invalidate(v)
			w.produceFrame(true)
		})
		for _, id := range allIDs {
			sn := h.Find(id)
			if sn == nil || sn.Invalid != want {
				t.Fatalf("control %s semantic Invalid = %v, want %v (%+v)", id, sn != nil && sn.Invalid, want, sn)
			}
			ax := findAX(p.trees[0], id)
			if ax == nil || ax.Invalid != want {
				t.Fatalf("control %s AX Invalid = %v, want %v", id, ax != nil && ax.Invalid, want)
			}
		}
		fe := h.Find("root/in-err")
		if fe == nil || fe.Invalid != wantErrOnly {
			t.Fatalf("Field OR with Error only = %v, want %v", fe != nil && fe.Invalid, wantErrOnly)
		}
		fc := h.Find("root/in-ctrl")
		if fc == nil || fc.Invalid != want {
			t.Fatalf("Field OR with Control invalid = %v, want %v", fc != nil && fc.Invalid, want)
		}
	}

	checkTree(true, false)

	invalidFlag = false
	fieldErr = "Required"
	checkTree(false, true)

	fieldErr = ""
	checkTree(false, false)
}

func TestADR061Stage1InvalidVisualsFocusAndBorderOverride(t *testing.T) {
	var (
		tf, ta, sf, ed, cb string
		nf                 = 1.0
		dv                 = DateOf(2026, time.November, 15)
		tv                 = TimeOf(9, 30, 0)
		customBorder       = RGB(0x112299)
	)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(6).Padding(8).Width(500).Height(950).Child(
			TextField("tf", tf).OnChange(func(_ *Cx, s string) { tf = s }).Label("TF").Invalid(true),
			TextArea("ta", ta).OnChange(func(_ *Cx, s string) { ta = s }).Label("TA").Invalid(true),
			SearchField("sf", sf).OnChange(func(_ *Cx, s string) { sf = s }).Label("SF").Invalid(true),
			Editor("ed", ed).OnChange(func(_ *Cx, s string) { ed = s }).Label("ED").Invalid(true),
			NumberField("nf", nf).Label("NF").Invalid(true),
			Combobox("cb", cb, []string{"a"}).OnChange(func(_ *Cx, s string) { cb = s }).Label("CB").Invalid(true),
			DateField("df", dv).Label("DF").Invalid(true),
			TimeField("tmf", tv).Label("TMF").Invalid(true),
			SelectStrings("sel", []string{"One"}).SelectedKey("One").Label("SEL").Invalid(true),

			// Explicit border colors must beat invalid defaults (including DateField/TimeField).
			TextField("tf-ov", tf).OnChange(func(_ *Cx, s string) { tf = s }).Label("TFOV").Invalid(true).BorderColor(customBorder),
			SelectStrings("sel-ov", []string{"One"}).SelectedKey("One").Label("SELOV").Invalid(true).BorderColor(customBorder),
			DateField("df-ov", dv).Label("DFOV").Invalid(true).BorderColor(customBorder),
			TimeField("tmf-ov", tv).Label("TMFOV").Invalid(true).BorderColor(customBorder),

			// Non-textbox invalid visuals.
			Checkbox("chk-off", false).Text("Off").Invalid(true),
			Checkbox("chk-on", true).Text("On").Invalid(true),
			Checkbox("chk-mix", false).Mixed(true).Text("Mix").Invalid(true),
			Checkbox("sw-off", false).Switch().Text("SwOff").Invalid(true),
			Checkbox("sw-on", true).Switch().Text("SwOn").Invalid(true),
			RadioGroup("rg", 1).Label("RG").Invalid(true).Child(
				Radio("r1", 1).Text("A"),
				Radio("r2", 2).Text("B"),
			),
			Slider("sl", 5, 0, 10).Label("SL").Invalid(true),
			RangeSlider("rs", 2, 8, 0, 10).Label("RS").Invalid(true),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 950, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var th *Theme
	h.do(func() { th = h.w.app.theme })
	dangerSC := toSceneColor(th.Danger, 1)
	accentSC := toSceneColor(th.Accent, 1)
	customSC := toSceneColor(customBorder, 1)

	assertNodeBorderQuad := func(id string, want scene.Color, forbid scene.Color) {
		t.Helper()
		var nBounds Rect
		var scale float32
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing node %q", id)
			}
			nBounds = n.bounds
			scale = h.w.presented.scale
		})
		wantRect := scene.Rect{
			X: nBounds.X * scale, Y: nBounds.Y * scale,
			W: nBounds.Width * scale, H: nBounds.Height * scale,
		}
		foundWant := false
		for _, q := range quadsIn(h, id) {
			if q.Bounds != wantRect || q.BorderWidth == 0 {
				continue
			}
			if q.BorderColor == forbid {
				t.Fatalf("%s unexpectedly drew forbidden border color %+v (quad=%+v)", id, forbid, q)
			}
			if q.BorderColor == want {
				foundWant = true
			}
		}
		if !foundWant {
			t.Fatalf("%s did not draw expected border quad %+v at %+v", id, want, wantRect)
		}
	}

	for _, id := range []string{"root/tf", "root/ta", "root/sf", "root/ed", "root/nf", "root/cb", "root/df", "root/tmf", "root/sel"} {
		assertNodeBorderQuad(id, dangerSC, accentSC)
	}

	// Focusing invalid bordered controls must preserve th.Danger border (never revert to th.Accent).
	for _, id := range []string{"root/tf", "root/ta", "root/nf", "root/sel", "root/df"} {
		h.Focus(id)
		assertNodeBorderQuad(id, dangerSC, accentSC)
	}

	// Explicit .BorderColor must override defaults even when invalid.
	for _, id := range []string{"root/tf-ov", "root/sel-ov", "root/df-ov", "root/tmf-ov"} {
		assertNodeBorderQuad(id, customSC, dangerSC)
	}

	// Checkbox / Switch visual danger borders.
	for _, id := range []string{"root/chk-off", "root/chk-on", "root/chk-mix"} {
		box := presentedNode(h, id).children[0]
		if box.style.borderC != th.Danger {
			t.Fatalf("%s box borderC = %v, want %v", id, box.style.borderC, th.Danger)
		}
	}
	for _, id := range []string{"root/sw-off", "root/sw-on"} {
		track := presentedNode(h, id).children[0]
		if track.style.borderC != th.Danger || track.style.borderW[0] != 1 {
			t.Fatalf("%s track border = (%v, %v), want (%v, 1)", id, track.style.borderC, track.style.borderW[0], th.Danger)
		}
		foundTrackQuad := false
		for _, q := range quadsIn(h, id) {
			if q.BorderColor == dangerSC && q.BorderWidth > 0 {
				foundTrackQuad = true
				break
			}
		}
		if !foundTrackQuad {
			t.Fatalf("%s paintSwitchTrack did not emit danger border quad", id)
		}
	}

	// RadioGroup propagating danger dot border to both selected and unselected radios.
	for _, id := range []string{"root/rg/r1", "root/rg/r2"} {
		dot := presentedNode(h, id).children[0]
		if dot.style.borderC != th.Danger {
			t.Fatalf("%s dot borderC = %v, want %v", id, dot.style.borderC, th.Danger)
		}
	}

	// Slider and RangeSlider danger track & knob borders.
	sl := presentedNode(h, "root/sl")
	if sl.children[0].style.bg != th.Danger || sl.children[1].style.borderC != th.Danger {
		t.Fatalf("Slider invalid styles = track:%v knob:%v, want %v", sl.children[0].style.bg, sl.children[1].style.borderC, th.Danger)
	}
	rs := presentedNode(h, "root/rs")
	if rs.children[2].style.bg != th.Danger || rs.children[1].style.borderC != th.Danger || rs.children[3].style.borderC != th.Danger {
		t.Fatalf("RangeSlider invalid styles = fill:%v start:%v end:%v, want %v",
			rs.children[2].style.bg, rs.children[1].style.borderC, rs.children[3].style.borderC, th.Danger)
	}
}
