package dev_test

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessTextAPIs(t *testing.T) {
	// Safe no-ops on nil and zero-value handles.
	var nilH *dev.Headless
	nilH.SendText("x")
	nilH.Type("y")
	if _, _, _, ok := nilH.FieldText("ed"); ok {
		t.Fatal("nil FieldText must return ok=false")
	}
	if _, _, _, ok := nilH.FieldTextPath("ed"); ok {
		t.Fatal("nil FieldTextPath must return ok=false")
	}

	st := core.NewTextFieldState("")
	h := dev.NewHeadless(
		core.Column(
			core.EditableText(core.EditableTextSpec{
				State:      st,
				LineLimits: core.SingleLine(),
			}).ID("ed").Style(core.NewStyle().Width(200).Height(32).Build()),
			core.Text("static").ID("txt"),
		),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	info, err := dev.Inspect(h, "ed")
	if err != nil {
		t.Fatal(err)
	}
	if info.Role != core.RoleTextField {
		t.Fatalf("role = %q, want %q", info.Role, core.RoleTextField)
	}
	h.Focus(info.NodeID)
	h.Settle()

	// SendText runs 0 frames.
	c0 := h.Counters()
	h.SendText("ab")
	c1 := h.Counters()
	if c1 != c0 {
		t.Fatalf("SendText ran frames: before=%+v after=%+v", c0, c1)
	}
	// Type calls SendText + Settle.
	h.Type("c")
	got, caret, anchor, ok := h.FieldText("ed")
	if !ok || got != "abc" || caret != 3 || anchor != 3 {
		t.Fatalf("FieldText = (%q,%d,%d,%v), want (\"abc\",3,3,true)", got, caret, anchor, ok)
	}
	gotP, caretP, anchorP, okP := h.FieldTextPath(info.Path)
	if !okP || gotP != "abc" || caretP != 3 || anchorP != 3 {
		t.Fatalf("FieldTextPath = (%q,%d,%d,%v), want (\"abc\",3,3,true)", gotP, caretP, anchorP, okP)
	}
	if _, _, _, ok := h.FieldText("txt"); ok {
		t.Fatal("non-editable node must return ok=false")
	}
	if _, _, _, ok := h.FieldText("missing"); ok {
		t.Fatal("missing node must return ok=false")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}

	// Redacted field returns ("", 0, 0, false).
	sec := core.NewTextFieldState("secret")
	hRed := dev.NewHeadless(
		core.Div(
			core.ErrorBoundary(
				func(*core.Cx) core.Element { panic("fail") },
				func(error, func()) core.Element {
					return core.EditableText(core.EditableTextSpec{State: sec}).ID("sec")
				},
			),
		).Private(),
	)
	defer hRed.Close()
	if txt, c, a, ok := hRed.FieldText("sec"); ok || txt != "" || c != 0 || a != 0 {
		t.Fatalf("redacted FieldText = (%q,%d,%d,%v), want (\"\",0,0,false)", txt, c, a, ok)
	}

	// R2 P1-7: Type dispatches text grapheme-by-grapheme and settles once.
	var inserted []string
	ts := core.NewTextFieldState("")
	hType := dev.NewHeadless(
		core.EditableText(core.EditableTextSpec{
			State:      ts,
			LineLimits: core.SingleLine(),
			InputFilter: func(ch core.TextEditChange) (string, core.TextSelection, bool) {
				inserted = append(inserted, ch.Inserted)
				return ch.NewText, ch.NewSelection, true
			},
		}).ID("ty").Style(core.NewStyle().Width(200).Height(32).Build()),
		dev.WithVerifyIncremental(true),
	)
	defer hType.Close()
	tyInfo, err := dev.Inspect(hType, "ty")
	if err != nil {
		t.Fatal(err)
	}
	hType.Focus(tyInfo.NodeID)
	hType.Settle()
	cBefore := hType.Counters()
	hType.Type("ae\u0301b")
	cAfter := hType.Counters()
	if len(inserted) != 3 || inserted[0] != "a" || inserted[1] != "e\u0301" || inserted[2] != "b" {
		t.Fatalf("Type grapheme splits = %#v, want [\"a\" \"e\\u0301\" \"b\"]", inserted)
	}
	// subEditableText updates layout/paint without rebuilding (Renders=0).
	// ADR-092 prepareDiscreteInput runs a skipPaint logical flush before each
	// subsequent grapheme (2 flushes) plus the final Settle frame (L=3, P=1).
	if ts.PeekText() != "ae\u0301b" || cAfter.Renders-cBefore.Renders != 0 || cAfter.Layouts-cBefore.Layouts != 3 || cAfter.Paints-cBefore.Paints != 1 {
		t.Fatalf("Type text=%q deltas(R=%d,L=%d,P=%d), want (0,3,1)",
			ts.PeekText(), cAfter.Renders-cBefore.Renders, cAfter.Layouts-cBefore.Layouts, cAfter.Paints-cBefore.Paints)
	}
	// All 3 grapheme inserts coalesce into a single undo entry.
	if !ts.Undo() || ts.PeekText() != "" {
		t.Fatalf("Type undo did not revert coalesced graphemes: %q", ts.PeekText())
	}
	hType.Settle()
	// Empty, invalid UTF-8, and closed-window Type calls stay safe.
	hType.Type("")
	errBefore := len(hType.Errors())
	hType.Type(string([]byte{0xff}))
	if len(hType.Errors()) <= errBefore {
		t.Fatalf("expected invalid UTF-8 diagnostic from Type, errors=%v", hType.Errors())
	}
	if err := hType.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
	hType.Close()
	hType.Type("after-close")
}

func TestHeadlessEditableMultiLineScrollPointerAndKeys(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "alpha%02d beta%02d gamma%02d\n", i, i, i)
	}
	st := core.NewTextFieldState(b.String())
	ctrl := core.NewScrollController()
	var scrollInfos []core.ScrollInfo
	var ctrlAction func(cx *core.Cx)

	h := dev.NewHeadless(
		core.Column(
			core.EditableText(core.EditableTextSpec{
				State:            st,
				LineLimits:       core.MultiLine(3, 5),
				ScrollController: ctrl,
				ScrollChain:      core.ScrollChainContain,
				OnScroll: func(_ *core.Cx, info core.ScrollInfo) {
					scrollInfos = append(scrollInfos, info)
				},
			}).ID("ed").Style(core.NewStyle().Width(240).Height(96).Padding(4).Build()),
			core.Div().ID("trigger").OnClick(func(cx *core.Cx) {
				if ctrlAction != nil {
					ctrlAction(cx)
				}
			}).Style(core.NewStyle().Width(40).Height(20).Build()),
		),
		dev.WithSize(360, 260),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	info, err := dev.Inspect(h, "ed")
	if err != nil {
		t.Fatal(err)
	}
	if info.Scroll == nil || info.Scroll.Max.Y <= 0 {
		t.Fatalf("expected scrollable multi-line EditableText, got Scroll=%+v", info.Scroll)
	}

	// Wheel scroll updates inspect ScrollInfo and delivers OnScroll.
	scrollBefore := len(scrollInfos)
	cxPos := info.Bounds.X + info.Bounds.Width/2
	cyPos := info.Bounds.Y + info.Bounds.Height/2
	h.Scroll(cxPos, cyPos, 0, 80)
	h.Settle()
	infoAfterWheel, err := dev.Inspect(h, "ed")
	if err != nil {
		t.Fatal(err)
	}
	if infoAfterWheel.Scroll.Offset.Y <= 0 || len(scrollInfos) <= scrollBefore {
		t.Fatalf("wheel scroll failed: offset=%v onScrollCount=%d->%d", infoAfterWheel.Scroll.Offset.Y, scrollBefore, len(scrollInfos))
	}

	// ScrollController programmatic bottom/top via event Cx.
	ctrlAction = func(cx *core.Cx) { ctrl.ScrollToBottom(cx, core.ScrollOptions{}) }
	if err := h.Click("trigger"); err != nil {
		t.Fatal(err)
	}
	if !ctrl.Info().AtBottom() {
		t.Fatalf("ScrollToBottom did not reach bottom: %+v", ctrl.Info())
	}
	ctrlAction = func(cx *core.Cx) { ctrl.ScrollToTop(cx, core.ScrollOptions{}) }
	if err := h.Click("trigger"); err != nil {
		t.Fatal(err)
	}
	if !ctrl.Info().AtTop() {
		t.Fatalf("ScrollToTop did not reach top: %+v", ctrl.Info())
	}

	// Click unfocused editor -> focuses and accepts typing.
	if err := h.Click("ed"); err != nil {
		t.Fatal(err)
	}
	if h.FocusedNode() != info.NodeID {
		t.Fatalf("click unfocused editable did not focus: got %d want %d", h.FocusedNode(), info.NodeID)
	}

	// Drag selection across first line.
	from := core.Point{X: info.Bounds.X + 8, Y: info.Bounds.Y + 10}
	to := core.Point{X: info.Bounds.X + 90, Y: info.Bounds.Y + 10}
	h.Drag(from, to, 4)
	_, caretDrag, anchorDrag, ok := h.FieldText("ed")
	if !ok || caretDrag == anchorDrag {
		t.Fatalf("drag did not select text: anchor=%d caret=%d ok=%v", anchorDrag, caretDrag, ok)
	}

	// DoubleClick selects a word.
	if err := h.DoubleClick("ed"); err != nil {
		t.Fatal(err)
	}
	txt, caretDbl, anchorDbl, _ := h.FieldText("ed")
	if caretDbl == anchorDbl {
		t.Fatalf("DoubleClick did not select word: anchor=%d caret=%d", anchorDbl, caretDbl)
	}
	selWord := txt[min(anchorDbl, caretDbl):max(anchorDbl, caretDbl)]
	if strings.Contains(selWord, "\n") {
		t.Fatalf("DoubleClick selected across newline: %q", selWord)
	}

	// Triple-click via SendPointer selects the whole paragraph (including '\n').
	clickPt := core.Point{X: info.Bounds.X + 12, Y: info.Bounds.Y + 12}
	for range 3 {
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerDown,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Button:    core.PointerButtonPrimary,
			Position:  clickPt,
		})
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerUp,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Button:    core.PointerButtonPrimary,
			Position:  clickPt,
		})
	}
	h.Settle()
	txt, caretTri, anchorTri, _ := h.FieldText("ed")
	triSel := txt[min(anchorTri, caretTri):max(anchorTri, caretTri)]
	if !strings.HasSuffix(triSel, "\n") || len(triSel) < 10 {
		t.Fatalf("triple-click did not select paragraph: %q", triSel)
	}

	// Edge auto-scroll via manual clock Advance while dragging below viewport.
	ctrlAction = func(cx *core.Cx) { ctrl.ScrollToTop(cx, core.ScrollOptions{}) }
	if err := h.Click("trigger"); err != nil {
		t.Fatal(err)
	}
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerDown,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Position:  clickPt,
	})
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Buttons:   core.PointerButtonsPrimary,
		Position:  core.Point{X: clickPt.X, Y: info.Bounds.Y + info.Bounds.Height + 40},
	})
	h.Advance(80 * time.Millisecond)
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerUp,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  core.Point{X: clickPt.X, Y: info.Bounds.Y + info.Bounds.Height + 40},
	})
	h.Settle()
	if ctrl.Offset().Y <= 0 {
		t.Fatalf("edge auto-scroll did not scroll downward: offset=%v", ctrl.Offset().Y)
	}

	// Platform PageUp/PageDown, Home/End, and darwin Cmd+Up/Down via Press.
	h.Press(core.KeyPageDown)
	h.Press(core.KeyPageUp)
	h.Press(core.KeyEnd)
	h.Press(core.KeyHome)
	if runtime.GOOS == "darwin" {
		h.Press(core.KeyDown, core.ModifierCommand)
		_, cEnd, _, _ := h.FieldText("ed")
		if cEnd != len(st.PeekText()) {
			t.Fatalf("darwin Cmd+Down caret=%d, want %d", cEnd, len(st.PeekText()))
		}
		h.Press(core.KeyUp, core.ModifierCommand)
		_, cStart, _, _ := h.FieldText("ed")
		if cStart != 0 {
			t.Fatalf("darwin Cmd+Up caret=%d, want 0", cStart)
		}
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}

func TestHeadlessPrivateEditableRedactedScreenshot(t *testing.T) {
	// Neon P2-2 + Codex R2 P2: Parameterize SingleLine() vs MultiLine(2,3) with 16px top/bottom padding:
	// - SingleLine clips/masks strictly contentRect, leaving top/bottom padding strips white background;
	// - MultiLine scrolled into padding clips/masks the entire padBox (including top/bottom padding strips);
	// - Both produce byte-identical redacted PNGs across distinct secrets with 0 red chromatic leakage.
	cases := []struct {
		name          string
		limits        core.LineLimits
		scrollY       float32
		wantPadMasked bool
	}{
		{name: "single_line", limits: core.SingleLine(), scrollY: 0, wantPadMasked: false},
		{name: "multi_line_scrolled", limits: core.MultiLine(2, 3), scrollY: 10, wantPadMasked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			build := func(secret string) *dev.Headless {
				var content string
				if tc.limits == core.SingleLine() {
					content = secret
				} else {
					var b strings.Builder
					for i := range 20 {
						fmt.Fprintf(&b, "%s-%02d\n", secret, i)
					}
					content = b.String()
				}
				st := core.NewTextFieldState(content)
				ctrl := core.NewScrollController()
				root := core.Div().Style(core.NewStyle().Background(core.RGB(0xffffff)).Padding(12).Width(260).Height(140).Build()).Child(
					core.EditableText(core.EditableTextSpec{
						State:            st,
						LineLimits:       tc.limits,
						ScrollController: ctrl,
					}).Private().ID("priv-ed").Style(core.NewStyle().
						Width(200).Height(84).PaddingX(8).PaddingY(16).
						TextColor(core.RGB(0xff0000)).Build()),
				)
				h := dev.NewHeadless(root, dev.WithSize(260, 140), dev.WithScale(1), dev.WithVerifyIncremental(true))
				info, err := dev.Inspect(h, "priv-ed")
				if err != nil {
					h.Close()
					t.Fatalf("Inspect(priv-ed): %v", err)
				}
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerDown,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Button:    core.PointerButtonPrimary,
					Position:  core.Point{X: info.Bounds.X + 20, Y: info.Bounds.Y + 24},
				})
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerUp,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Button:    core.PointerButtonPrimary,
					Position:  core.Point{X: info.Bounds.X + 20, Y: info.Bounds.Y + 24},
				})
				if tc.scrollY > 0 {
					h.Scroll(info.Bounds.X+20, info.Bounds.Y+24, 0, tc.scrollY)
				}
				h.Settle()
				if tc.scrollY > 0 && ctrl.Offset().Y <= 0 {
					h.Close()
					t.Fatalf("expected positive scroll offset into padding, got %v", ctrl.Offset().Y)
				}
				return h
			}

			h1 := build("SECRETAAA111")
			defer h1.Close()
			h2 := build("SECRETZZZ999")
			defer h2.Close()

			red1, err := h1.ScreenshotRedacted()
			if err != nil {
				t.Fatalf("h1.ScreenshotRedacted: %v", err)
			}
			red2, err := h2.ScreenshotRedacted()
			if err != nil {
				t.Fatalf("h2.ScreenshotRedacted: %v", err)
			}
			if !bytes.Equal(red1.Pix, red2.Pix) {
				t.Fatal("redacted screenshots differed between two distinct secrets")
			}
			for y := range red1.Bounds().Dy() {
				for x := range red1.Bounds().Dx() {
					p := red1.RGBAAt(x, y)
					if int(p.R) > int(p.G)+20 || int(p.B) > int(p.G)+20 {
						t.Fatalf("secret red pixel leaked at (%d,%d): %+v", x, y, p)
					}
				}
			}
			info, err := dev.Inspect(h1, "priv-ed")
			if err != nil {
				t.Fatalf("Inspect(priv-ed): %v", err)
			}
			// Content center is always solid black private mask.
			mid := red1.RGBAAt(int(info.Bounds.X)+20, int(info.Bounds.Y+info.Bounds.Height/2))
			if mid.R != 0 || mid.G != 0 || mid.B != 0 || mid.A != 255 {
				t.Fatalf("content_mid expected solid black private mask, got %+v", mid)
			}
			// Top & bottom padding strips: solid black for scrolled multi-line padBox, white background for single-line contentRect.
			for _, sample := range []struct {
				name string
				x, y int
			}{
				{"top_padding", int(info.Bounds.X) + 20, int(info.Bounds.Y) + 4},
				{"bottom_padding", int(info.Bounds.X) + 20, int(info.Bounds.Y+info.Bounds.Height) - 4},
			} {
				p := red1.RGBAAt(sample.x, sample.y)
				if tc.wantPadMasked {
					if p.R != 0 || p.G != 0 || p.B != 0 || p.A != 255 {
						t.Fatalf("%s (%d,%d) expected solid black padBox mask, got %+v", sample.name, sample.x, sample.y, p)
					}
				} else {
					if p.R != 255 || p.G != 255 || p.B != 255 || p.A != 255 {
						t.Fatalf("%s (%d,%d) single-line padding expected white background, got %+v", sample.name, sample.x, sample.y, p)
					}
				}
			}
			if err := h1.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
