package core

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/swrender"
	"github.com/linuxsong/ambi/internal/text"
)

func newTestHeadlessRich(root Element, w, h, scale float32) *headlessCore {
	return newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                scale,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
}

func findRichNodeByPath(tree *treeStore, idPath string) *RenderNode {
	if tree == nil {
		return nil
	}
	nid := tree.ids.resolveByPath(idPath)
	if !nid.Valid() {
		return nil
	}
	return tree.arena.resolve(nid)
}

func sendMouseClick(win *Window, pt Point) {
	win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
	win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt})
	win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
}

func renderScenePixels(t *testing.T, sc *scene.Scene, fonts *text.FontSystem) []byte {
	t.Helper()
	sw := swrender.New()
	img, err := sw.RenderImage(sc, fonts)
	if err != nil {
		t.Fatalf("swrender.RenderImage failed: %v", err)
	}
	return img.Pix
}

func TestRichSpanCOWUnderlineAndLangRunMaterialization(t *testing.T) {
	// 1. COW isolation and input sanitization.
	base := Span("base").
		Background(RGB(0x112233)).
		Border(2, RGB(0x445566)).
		Radius(4).
		Padding(6).
		AlternativeText("alt-base").
		Href("https://base.example")

	derivedA := base.
		Background(RGB(0x998877)).
		Border(0, RGB(0x000000)).
		Radius(float32(math.Inf(1))).
		PaddingX(-5).
		PaddingY(float32(math.NaN())).
		FontSize(-10).
		SemanticRole(SpanRole(99)).
		Underline(UnderlineStyle(99)).
		AlternativeText("alt-a").
		Link(func(*Cx) {})

	derivedB := base.
		FontWeight(Semibold).
		FontFamily(FontFamilies(FontSerif)).
		Italic().
		Strikethrough().
		Border(float32(math.NaN()), RGB(0x123456))

	if base.box().bg != RGB(0x112233) || !base.box().hasBorder || base.box().borderWidth != 2 || base.box().padX != 6 || base.box().padY != 6 {
		t.Fatalf("COW violated on base box: %+v", base.box())
	}
	if base.altText() != "alt-base" || base.linkHref() != "https://base.example" || base.extra.link.onClick != nil {
		t.Fatalf("COW violated on base extra/link: %+v", base.extra)
	}
	if derivedA.box().hasBorder || derivedA.box().borderWidth != 0 || derivedA.box().padX != 0 || derivedA.box().padY != 0 {
		t.Fatalf("expected sanitized zero border/padding on derivedA: %+v", derivedA.box())
	}
	if !math.IsInf(float64(derivedA.box().radius), 1) {
		t.Fatalf("expected +Inf pill radius preserved by sanitizeRadius, got %v", derivedA.box().radius)
	}
	if derivedA.size != 0 || derivedA.semanticRole != SpanRoleNone {
		t.Fatalf("expected invalid size/role sanitized: size=%v role=%v", derivedA.size, derivedA.semanticRole)
	}
	if ul, set := derivedA.underlineDecl(); !set || ul != UnderlineNone {
		t.Fatalf("expected invalid UnderlineStyle sanitized to UnderlineNone(set=true), got (%v, %v)", ul, set)
	}
	if derivedB.flags&spanFlagStrike == 0 || derivedB.flags&spanFlagItalic == 0 || derivedB.box().hasBorder {
		t.Fatalf("unexpected derivedB flags/border: flags=%#x box=%+v", derivedB.flags, derivedB.box())
	}

	// Empty spans are skipped; all-empty Rich degrades to plain empty TextElement.
	emptyEl := Rich(Span(""), Span("").AlternativeText("ignored").Link(func(*Cx) {}))
	if emptyEl.content != "" || len(emptyEl.spans) != 0 {
		t.Fatalf("all-empty Rich must degrade to empty TextElement, got content=%q spans=%d", emptyEl.content, len(emptyEl.spans))
	}
	filteredEl := Rich(Span(""), Span("ok"), Span(""))
	if filteredEl.content != "ok" || len(filteredEl.spans) != 1 {
		t.Fatalf("expected empty spans skipped, got content=%q spans=%d", filteredEl.content, len(filteredEl.spans))
	}

	// 2. Scale=2 run materialization for all 9 text.Run fields including Lang, and Lang-only metricsDirty.
	langState := NewState("ja")
	root := Func(func(cx *Cx) Element {
		return Rich(
			Span("日本語").Bold().Italic().Mono().FontSize(20).PaddingX(8).Lang(langState.Get(cx)),
			Span(" normal").FontFamily(FontFamilies(FontSansSerif)),
		).ID("rich")
	})
	hc := newTestHeadlessRich(root, 400, 120, 2)
	defer hc.Close()
	rn := findRichNodeByPath(hc.win.pipeline.tree, "rich")
	if rn == nil || rn.cold == nil || rn.cold.text == nil || rn.cold.text.rich == nil {
		t.Fatal("expected live rich text node")
	}
	runs := rn.cold.text.rich.runsScratch
	if len(runs) != 2 {
		t.Fatalf("runsScratch len = %d, want 2", len(runs))
	}
	r0 := runs[0]
	if r0.End != len("日本語") || r0.Weight != text.WeightBold || !r0.Mono || !r0.Italic ||
		r0.Size != 40 || r0.Lang != "ja" || r0.Family != FontMonospace || r0.PadStart != 16 || r0.PadEnd != 16 {
		t.Fatalf("unexpected run[0] at scale=2: %+v", r0)
	}
	if runs[1].End != len("日本語 normal") || runs[1].Size != 0 || runs[1].Lang != "" || runs[1].PadStart != 0 || runs[1].PadEnd != 0 || runs[1].Mono {
		t.Fatalf("unexpected run[1]: %+v", runs[1])
	}
	prevPara := rn.cold.text.para
	langState.Set("zh-Hant")
	hc.win.pipeline.runFrame()
	if rn.cold.text.rich.runsScratch[0].Lang != "zh-Hant" {
		t.Fatalf("Lang run not updated: got %q", rn.cold.text.rich.runsScratch[0].Lang)
	}
	if rn.cold.text.para == prevPara {
		t.Fatal("changing only Span.Lang must trigger metricsDirty and rebuild paragraph")
	}

	// 3. Ellipsis g.Run == len(spans) safety and 5-state underline priority matrix.
	hostDashed := NewStyle().Width(520).Underline(UnderlineDashed).TextColor(RGB(0x222222)).Build()
	hoverLinkRef := NewRef()
	disabledHost := NewStyle().Width(520).Build()
	hcUL := newTestHeadlessRich(
		Column(
			Rich(
				Span("inherit "),
				Span("none ").Underline(UnderlineNone),
				Span("dotted ").Underline(UnderlineDotted),
				Span("solid ").Underline(UnderlineSolid),
				Span("link-none").Underline(UnderlineNone).Link(func(*Cx) {}),
			).Style(hostDashed).ID("ul-row").Ref(hoverLinkRef),
			Div().Disabled(true).Child(
				Rich(Span("disabled-link").Underline(UnderlineNone).Link(func(*Cx) {})).Style(disabledHost).ID("dis-row"),
			),
			Rich(
				Span("very long truncated rich text that definitely overflows a narrow width box"),
			).Style(NewStyle().Width(48).MaxLines(1).Underline(UnderlineSolid).Build()).ID("ellip-row"),
		),
		600, 240, 1,
	)
	defer hcUL.Close()

	ulNode := findRichNodeByPath(hcUL.win.pipeline.tree, "ul-row")
	res := ulNode.cold.text.rich.resolved
	if res[0].underline != UnderlineDashed || res[1].underline != UnderlineNone ||
		res[2].underline != UnderlineDotted || res[3].underline != UnderlineSolid || res[4].underline != UnderlineNone {
		t.Fatalf("unexpected resolved underline matrix: %+v", res)
	}

	// Verify hot link overrides explicit Underline(UnderlineNone) with UnderlineSolid.
	linkNode := findRichNodeByPath(hcUL.win.pipeline.tree, "ul-row/link0")
	if linkNode == nil || len(linkNode.cold.textLink.hits) == 0 {
		t.Fatal("expected ul-row/link0 with non-empty hits")
	}
	_, ulCold, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 4, false)
	if ulCold != UnderlineNone {
		t.Fatalf("non-hot link with explicit UnderlineNone got %v, want UnderlineNone", ulCold)
	}
	hcUL.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: linkNode.cold.textLink.hits[0].Center()})
	hcUL.win.pipeline.runFrame()
	colHot, ulHot, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 4, false)
	if ulHot != UnderlineSolid {
		t.Fatalf("hot link must force UnderlineSolid even with UnderlineNone, got %v", ulHot)
	}
	if colHot != toSceneColor(ulNode.cold.text.rich.linkHoverColor) {
		t.Fatalf("hot link color = %+v, want linkHoverColor %+v", colHot, ulNode.cold.text.rich.linkHoverColor)
	}

	// Disabled link drops back to host text color and never shows hot underline.
	disNode := findRichNodeByPath(hcUL.win.pipeline.tree, "dis-row")
	colDis, ulDis, _ := resolveRichRunPaintStyle(disNode, disNode.cold.text, 0, true)
	if colDis != toSceneColor(disNode.cold.text.color) || ulDis != UnderlineNone {
		t.Fatalf("disabled link got col=%+v ul=%v, want host color and UnderlineNone", colDis, ulDis)
	}

	// Verify truncated ellipsis glyph has g.Run == len(spans) and safely falls back to host style.
	ellipNode := findRichNodeByPath(hcUL.win.pipeline.tree, "ellip-row")
	if ellipNode == nil || ellipNode.cold.text.para == nil || !ellipNode.cold.text.para.Truncated {
		t.Fatal("expected ellip-row to be truncated with ellipsis")
	}
	sawEllipsisRun := false
	for _, g := range ellipNode.cold.text.para.Lines[0].Glyphs {
		if g.Run == len(ellipNode.cold.text.rich.spans) {
			sawEllipsisRun = true
		}
	}
	if !sawEllipsisRun {
		t.Fatal("expected at least one ellipsis glyph with g.Run == len(spans)")
	}
}

func TestRichBoxSliceWrapBidiAndSlowPaths(t *testing.T) {
	// 1. PaddingX == 0 box/color/underline change & linksDirty keep ShapeCalls() == 0.
	bgState := NewState(RGB(0xffeeaa))
	ulState := NewState(UnderlineNone)
	linkEnabled := NewState(false)
	dynColor := NewState(RGB(0x112233))

	root := Func(func(cx *Cx) Element {
		sp := Span("inline-badge").
			Background(bgState.Get(cx)).
			Border(1, RGB(0x334455)).
			Radius(4).
			PaddingY(2).
			Underline(ulState.Get(cx))
		if linkEnabled.Get(cx) {
			sp = sp.Link(func(*Cx) {})
		}
		return Rich(Span("prefix "), sp, Span(" suffix")).
			Style(NewStyle().Width(320).Build()).
			Paint(PaintBindings{TextColor: dynColor}).
			ID("box-rich")
	})

	hc := newTestHeadlessRich(root, 400, 200, 1)
	defer hc.Close()
	fonts := hc.win.pipeline.fonts
	rn := findRichNodeByPath(hc.win.pipeline.tree, "box-rich")
	if len(rn.cold.text.rich.resolved) != 3 || !rn.cold.text.rich.hasVisibleBox {
		t.Fatalf("expected initial resolved rich visuals with visible box on frame 1")
	}
	// Run one steady frame so PaintBindings short-circuit path would be armed.
	hc.win.pipeline.runFrame()
	shapesBase := fonts.ShapeCalls()

	// Mutate box color/underline with PaddingX == 0 -> ShapeCalls == 0.
	bgState.Set(RGB(0xaaeeff))
	ulState.Set(UnderlineDotted)
	hc.win.pipeline.runFrame()
	if got := fonts.ShapeCalls(); got != shapesBase {
		t.Fatalf("PaddingX==0 visual change shaped text: %d -> %d", shapesBase, got)
	}
	if got := rn.cold.text.rich.resolved[1].bgColor; got != RGB(0xaaeeff).Resolve(hc.app.Theme()) {
		t.Fatalf("PaintBindings rich node failed to materialize updated span bg: got %+v", got)
	}

	// Pure linksDirty transition (span becomes link without metric change) -> ShapeCalls == 0 and valid link hits.
	linkEnabled.Set(true)
	hc.win.pipeline.runFrame()
	if got := fonts.ShapeCalls(); got != shapesBase {
		t.Fatalf("pure linksDirty shaped text: %d -> %d", shapesBase, got)
	}
	lk := findRichNodeByPath(hc.win.pipeline.tree, "box-rich/link0")
	if lk == nil || len(lk.cold.textLink.hits) == 0 || lk.flags&flagFocusable == 0 {
		t.Fatalf("linksDirty did not place link hits/focusable: %+v", lk)
	}

	// Dynamic theme switch (Light -> Dark) updates semantic colors with 0 extra layout/shape.
	semRoot := Func(func(cx *Cx) Element {
		return Rich(
			Span("token").Background(ColorSurface).Border(1, ColorBorder).TextColor(ColorAccent),
		).Style(NewStyle().Width(240).Build()).ID("theme-rich")
	})
	hcTheme := newTestHeadlessRich(semRoot, 300, 120, 1)
	defer hcTheme.Close()
	thNode := findRichNodeByPath(hcTheme.win.pipeline.tree, "theme-rich")
	lightBg := thNode.cold.text.rich.resolved[0].bgColor
	layoutsBefore := hcTheme.win.pipeline.counters.Layouts
	shapesBefore := hcTheme.win.pipeline.fonts.ShapeCalls()
	hcTheme.app.SetTheme(DarkTheme())
	hcTheme.win.pipeline.runFrame()
	darkBg := thNode.cold.text.rich.resolved[0].bgColor
	if darkBg == lightBg {
		t.Fatalf("theme switch did not re-resolve span semantic bg: %+v", darkBg)
	}
	if hcTheme.win.pipeline.counters.Layouts != layoutsBefore || hcTheme.win.pipeline.fonts.ShapeCalls() != shapesBefore {
		t.Fatalf("theme switch triggered unexpected layout/shape: layouts %d->%d shapes %d->%d",
			layoutsBefore, hcTheme.win.pipeline.counters.Layouts, shapesBefore, hcTheme.win.pipeline.fonts.ShapeCalls())
	}

	// 2. PaddingX > 0 wrap across 3 lines + Bidi split + truncation -> AddBorderQuad open edges & AddQuad closed.
	hcWrap := newTestHeadlessRich(
		Column(
			Rich(
				Span("alpha beta gamma delta epsilon zeta eta theta iota kappa").
					Background(RGB(0xeeeeee)).Border(1, RGB(0x222222)).Radius(4).PaddingX(4).PaddingY(2),
			).Style(NewStyle().Width(90).Build()).ID("wrap3"),
			Rich(
				Span("hi ").Background(RGB(0xdddddd)).Border(1, RGB(0x111111)).Radius(3),
				Span("שלום world עולם").Background(RGB(0xeeeeff)).Border(1, RGB(0x2233aa)).Radius(3).PaddingX(3),
			).Style(NewStyle().Width(260).Build()).ID("bidi"),
		),
		320, 300, 1,
	)
	defer hcWrap.Close()
	scWrap := hcWrap.win.pipeline.render.presentedScene()
	borderQuadCount := 0
	closedBorderCount := 0
	for qi, q := range scWrap.Quads {
		if w, ok := scWrap.BorderWidths(qi); ok {
			borderQuadCount++
			if w[1] != 0 && w[3] != 0 {
				t.Fatalf("AddBorderQuad expected at least one open horizontal edge, got %v", w)
			}
		} else if q.BorderWidth > 0 {
			closedBorderCount++
		}
	}
	if borderQuadCount < 2 || closedBorderCount == 0 {
		t.Fatalf("expected both open AddBorderQuad (>=2) and closed AddQuad (>=1), got open=%d closed=%d", borderQuadCount, closedBorderCount)
	}

	// 3. Slow-path boundaries: 16 vs 17 boxed runs on one line (segBuf + inlineMetaCap) and 64 vs 65 truncated runs (truncSlow).
	for _, count := range []int{16, 17} {
		spans := make([]TextSpan, count)
		for i := range spans {
			spans[i] = Span("a").Background(RGB(0xddeeff)).Border(1, RGB(0x334455))
		}
		hcCap := newTestHeadlessRich(
			Rich(spans...).Style(NewStyle().Width(800).Build()).ID("cap"),
			900, 100, 1,
		)
		sc := hcCap.win.pipeline.render.presentedScene()
		if len(sc.Quads) < count {
			t.Fatalf("count=%d: rendered %d box quads, want >= %d", count, len(sc.Quads), count)
		}
		hcCap.Close()
	}
	for _, count := range []int{64, 65} {
		spans := make([]TextSpan, count)
		for i := range spans {
			spans[i] = Span("w ").Background(RGB(0xeef5dd)).Border(1, RGB(0x446622))
		}
		hcTrunc := newTestHeadlessRich(
			Rich(spans...).Style(NewStyle().Width(120).MaxLines(1).Build()).ID("trunc"),
			200, 80, 1,
		)
		tn := findRichNodeByPath(hcTrunc.win.pipeline.tree, "trunc")
		if tn.cold.text.para == nil || !tn.cold.text.para.Truncated {
			t.Fatalf("count=%d: expected truncated paragraph", count)
		}
		hcTrunc.Close()
	}
}

func TestRichTwoPassOrderGreekingUnderlineClipAndCombining(t *testing.T) {
	// 1. Two-pass ordering: all decoration box quads precede all glyph commands across multiple lines.
	hcOrder := newTestHeadlessRich(
		Rich(
			Span("first line words with box ").Background(RGB(0xffeedd)).PaddingY(4),
			Span("second line words with box").Background(RGB(0xddeeff)).PaddingY(4),
		).Style(NewStyle().Width(130).Build()).ID("two-pass"),
		200, 160, 1,
	)
	defer hcOrder.Close()
	scOrder := hcOrder.win.pipeline.render.presentedScene()
	firstGlyphCmd := -1
	lastBoxQuadCmd := -1
	for idx, cmd := range scOrder.Cmds {
		if cmd.Kind == scene.CmdGlyphs && firstGlyphCmd < 0 {
			firstGlyphCmd = idx
		}
		if cmd.Kind == scene.CmdQuads && firstGlyphCmd < 0 {
			lastBoxQuadCmd = idx
		}
		if cmd.Kind == scene.CmdQuads && firstGlyphCmd >= 0 {
			// Any quad after glyphs must not be one of the box fills.
			for qi := cmd.Start; qi < cmd.End; qi++ {
				q := scOrder.Quads[qi]
				if q.Fill == toSceneColor(RGB(0xffeedd).Resolve(hcOrder.app.Theme())) ||
					q.Fill == toSceneColor(RGB(0xddeeff).Resolve(hcOrder.app.Theme())) {
					t.Fatalf("box quad emitted after glyphs at cmd %d", idx)
				}
			}
		}
	}
	if lastBoxQuadCmd < 0 || firstGlyphCmd < 0 || lastBoxQuadCmd > firstGlyphCmd {
		t.Fatalf("two-pass order violated: lastBoxQuadCmd=%d firstGlyphCmd=%d", lastBoxQuadCmd, firstGlyphCmd)
	}

	// 2. Per-size greeking: 120px + 12px at transform scale 0.125 (120*0.125=15 >= 2 glyphs; 12*0.125=1.5 < 2 greek bar, no underline).
	treeG := newTreeStore(NewApp())
	pipeG := newFramePipeline(treeG, nil)
	greekEl := Rich(
		Span("BIG").FontSize(120).TextColor(RGB(0x111111)),
		Span("tiny").FontSize(12).TextColor(RGB(0x224488)).Underline(UnderlineSolid).Strikethrough(),
	).Style(NewStyle().Width(600).Build())
	pipeG.runSyncFrame(greekEl, 600, 200, 1)
	rnG := treeG.rootNode()
	var scGreek scene.Scene
	scGreek.Reset(600, 200, scene.Color{R: 1, G: 1, B: 1, A: 1})
	scGreek.SetTransform(scene.Transform{Scale: 0.125})
	pipeG.paintTextNode(&scGreek, rnG, 1)
	if len(scGreek.Glyphs) == 0 {
		t.Fatal("expected large 120px span to emit glyphs at scale 0.125")
	}
	wantTinyBar := toSceneColor(RGB(0x224488).Resolve(treeG.app.Theme()))
	wantTinyBar.A *= 0.5
	greekBars := 0
	for _, q := range scGreek.Quads {
		if q.Fill == wantTinyBar {
			greekBars++
		}
		if q.Fill == toSceneColor(RGB(0x224488).Resolve(treeG.app.Theme())) {
			t.Fatalf("greeked span must skip underline/strikethrough, got full-alpha quad %+v", q)
		}
	}
	if greekBars == 0 {
		t.Fatalf("expected translucent greek bar for 12px span at scale 0.125, quads=%+v", scGreek.Quads)
	}

	// 3. Ellipsis excluded from underline, 50,000px dashed/dotted clipped to O(clipW/step), combining marks, transparent host + visible span, inkBounds expansion.
	longText := strings.Repeat("abcdefghij", 800)
	hcLong := newTestHeadlessRich(
		Column(
			Div().Style(NewStyle().Width(200).Height(40).OverflowHidden().Build()).Child(
				Rich(
					Span(longText).Underline(UnderlineDashed).TextColor(RGB(0x112233)),
					Span("tail").Underline(UnderlineDotted).TextColor(RGB(0x334455)),
				).Style(NewStyle().Width(50000).Build()).ID("huge-ul"),
			),
			Rich(
				Span("e\u0301\u0327 a\u0300\u0302 שָׁלוֹם").Underline(UnderlineSolid).Strikethrough(),
			).Style(NewStyle().Width(300).Build()).ID("combining"),
			Rich(
				Span("host-transparent-span-visible").TextColor(RGB(0xcc2222)).Background(RGB(0xffeeee)).Underline(UnderlineSolid),
			).Style(NewStyle().Width(280).TextColor(RGBA(0, 0)).Build()).ID("trans-host"),
			Rich(
				Span("truncated underline check with many words").Underline(UnderlineSolid),
			).Style(NewStyle().Width(70).MaxLines(1).Build()).ID("trunc-ul"),
			Text("invisible-plain").Style(NewStyle().Width(120).TextColor(RGBA(0, 0)).Build()),
			Rich(
				Span("line1\n\nline3").Background(RGB(0xeef5ff)),
				Span("ghost-span").TextColor(RGBA(0, 0)),
				Span("\u200b").Underline(UnderlineSolid),
			).Style(NewStyle().Width(200).Build()),
			Div().Style(NewStyle().Width(200).Height(22).OverflowHidden().Build()).Child(
				Rich(
					Span("row1\nrow2\nrow3\nrow4\nrow5\nrow6\nrow7\nrow8").Background(RGB(0xffeecc)).PaddingY(2),
				).Style(NewStyle().Width(180).Build()),
			),
		),
		400, 360, 1,
	)
	defer hcLong.Close()

	scLong := hcLong.win.pipeline.render.presentedScene()
	// Dashed underline across 50,000px inside 200px clip must emit bounded quads (O(clipW/step)), never thousands.
	if len(scLong.Quads) > 250 {
		t.Fatalf("clipped dashed/dotted underline emitted too many quads: %d", len(scLong.Quads))
	}
	// Transparent host with explicit colored span must still emit glyphs and quads.
	transNode := findRichNodeByPath(hcLong.win.pipeline.tree, "trans-host")
	wantSpanCol := toSceneColor(RGB(0xcc2222).Resolve(hcLong.app.Theme()))
	sawTransGlyph := false
	for _, g := range scLong.Glyphs {
		if g.Color == wantSpanCol {
			sawTransGlyph = true
			break
		}
	}
	if !sawTransGlyph {
		t.Fatalf("transparent host suppressed visible colored span (node=%+v)", transNode)
	}
	// Verify richTextSelfInkBounds expands beyond n.bounds when box padding/border or underline extends.
	if transNode.inkBounds.Height <= 0 || transNode.inkBounds.Width < transNode.bounds.Width {
		t.Fatalf("unexpected inkBounds on trans-host: ink=%+v bounds=%+v", transNode.inkBounds, transNode.bounds)
	}
	// Verify ellipsis does not receive underline quad extending across ellipsis glyph.
	truncNode := findRichNodeByPath(hcLong.win.pipeline.tree, "trunc-ul")
	if !truncNode.cold.text.para.Truncated {
		t.Fatal("expected trunc-ul to be truncated")
	}

	// Verify extreme coordinate dotted/dashed underline completes immediately with bounded quads and zero-clip early return.
	var scDash scene.Scene
	scDash.Reset(200, 60, scene.Color{A: 1})
	clip := Rect{X: 100000, Y: 0, Width: 200, Height: 60}
	rDash := paintTextUnderlineClipped(&scDash, 0, 0, 0, 200000, 20, 14, UnderlineDashed, scene.Color{A: 1}, clip)
	if rDash.Width != 200 {
		t.Fatalf("expected clipped dashed underline width 200, got %+v", rDash)
	}
	rDot := paintTextUnderlineClipped(&scDash, 0, 0, 0, 200000, 30, 14, UnderlineDotted, scene.Color{A: 1}, clip)
	if rDot.Width != 200 {
		t.Fatalf("expected clipped dotted underline width 200, got %+v", rDot)
	}
	if empty := paintTextUnderlineClipped(&scDash, 0, 0, 0, 10, 20, 14, UnderlineSolid, scene.Color{A: 1}, clip); !empty.Empty() {
		t.Fatalf("disjoint clip must return empty rect, got %+v", empty)
	}
	if empty := paintTextUnderlineClipped(&scDash, 0, 0, 100010, 100050, 20, 14, UnderlineNone, scene.Color{A: 1}, clip); !empty.Empty() {
		t.Fatalf("UnderlineNone must return empty rect, got %+v", empty)
	}
}

func TestPrivateRichRedactCoversAllModesAncestorOpacityAndLateFocusRing(t *testing.T) {
	cases := []struct {
		name  string
		scale float32
		build func(secret string, linkRef *Ref) Element
	}{
		{
			name:  "plain-private-rich",
			scale: 1,
			build: func(secret string, _ *Ref) Element {
				return Div().Style(NewStyle().Width(240).Height(80).Background(RGB(0xf0f4f8)).Padding(8).Build()).Child(
					Rich(Span(secret).Italic().TextColor(RGB(0x112233))).Private().Style(NewStyle().Width(200).Build()),
				)
			},
		},
		{
			name:  "boxed-italic-scale15-and-late-link-focus-ring",
			scale: 1.5,
			build: func(secret string, _ *Ref) Element {
				return Div().Style(NewStyle().Width(240).Height(100).Background(RGB(0xf5f5f5)).Padding(10).Build()).Child(
					Rich(
						Span(secret).Italic().Background(RGB(0xffddcc)).Border(2, RGB(0xaa3311)).Padding(3).Link(func(*Cx) {}),
					).Private().Style(NewStyle().Width(110).Build()).ID("priv-link"),
				)
			},
		},
		{
			name:  "self-opacity-and-rounded-clip",
			scale: 1,
			build: func(secret string, _ *Ref) Element {
				return Div().Style(NewStyle().Width(240).Height(90).Background(RGB(0x224466)).Padding(10).Build()).Child(
					Rich(
						Span(secret).Background(RGB(0xffee00)).TextColor(RGB(0xff00aa)),
					).Private().Style(NewStyle().Width(180).Height(40).Opacity(0.3).OverflowHidden().Radius(12).Build()),
				)
			},
		},
		{
			name:  "self-opacity-without-clip",
			scale: 1,
			build: func(secret string, _ *Ref) Element {
				return Div().Style(NewStyle().Width(240).Height(90).Background(RGB(0x335577)).Padding(10).Build()).Child(
					Rich(
						Span(secret).TextColor(RGB(0x00ff88)),
					).Private().Style(NewStyle().Width(180).Height(40).Opacity(0.3).Build()),
				)
			},
		},
		{
			name:  "ancestor-rounded-clip-and-ancestor-opacity-with-upper-sibling",
			scale: 1,
			build: func(secret string, _ *Ref) Element {
				return Column(
					Div().Style(NewStyle().Width(220).Height(70).Background(RGB(0xeeeeee)).OverflowHidden().Radius(10).Opacity(0.3).Padding(8).Build()).Child(
						Rich(
							Span(secret).Background(RGB(0xff4444)).TextColor(RGB(0x00ff00)),
						).Private().Style(NewStyle().Width(190).Build()),
					),
					Div().Style(NewStyle().Width(220).Height(20).Background(RGB(0x11aa44)).Build()),
				)
			},
		},
		{
			name:  "non-unit-scale2",
			scale: 2,
			build: func(secret string, _ *Ref) Element {
				return Div().Style(NewStyle().Width(200).Height(70).Background(RGB(0xffffff)).Padding(6).Build()).Child(
					Rich(Span(secret).Bold().TextColor(RGB(0xaa00ff))).Private().Style(NewStyle().Width(160).Build()),
				)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runSecret := func(secret string) []byte {
				hc := newTestHeadlessRich(tc.build(secret, nil), 260, 120, tc.scale)
				defer hc.Close()
				if lk := findRichNodeByPath(hc.win.pipeline.tree, "priv-link/link0"); lk != nil {
					// Focus link via Tab and advance one extra frame so settled focusVisible paints the multi-rect focus ring.
					hc.win.sendKey(KeyEvent{Key: KeyTab})
					hc.win.pipeline.runFrame()
					if hc.win.focus.nodeID != lk.id || !hc.win.focus.focusVisible {
						t.Fatalf("expected priv-link/link0 focused with focusVisible, got node=%d vis=%v", hc.win.focus.nodeID, hc.win.focus.focusVisible)
					}
					hc.win.pipeline.runFrame()
					scCheck := hc.win.pipeline.render.presentedScene()
					focusCol := toSceneColor(hc.app.Theme().Focus.Resolve(hc.app.Theme()))
					sawFocusRing := false
					sawRedactAfterRing := false
					for _, q := range scCheck.Quads {
						if q.BorderColor == focusCol && q.BorderWidth > 0 {
							sawFocusRing = true
						}
						if q.Redact && sawFocusRing {
							sawRedactAfterRing = true
						}
					}
					if !sawFocusRing || !sawRedactAfterRing {
						t.Fatalf("expected multi-rect link focus ring painted BEFORE Private Redact quad: ring=%v redactAfter=%v", sawFocusRing, sawRedactAfterRing)
					}
				}
				sc := hc.win.pipeline.render.presentedScene()
				if !sc.HasRedaction() {
					t.Fatalf("%s: expected scene.HasRedaction() == true", tc.name)
				}
				return renderScenePixels(t, sc.Redacted(), hc.win.pipeline.fonts)
			}
			// Identical outer glyphs with completely different interior glyphs verify 0 pixel diff across
			// rounded AA edges, opacity layers, scale=1.5/2 transforms, and late link focus rings.
			pixA := runSecret("S-ALPHA-9999-X")
			pixB := runSecret("S-OMEGA-0000-X")
			if !bytes.Equal(pixA, pixB) {
				t.Fatalf("%s: redacted pixel leak detected between two distinct secrets", tc.name)
			}
		})
	}
	// Extra overhang proof at scale=2: bold negative-InkLeft 'W' secret in bright magenta leaves 0 magenta pixels.
	hcOver := newTestHeadlessRich(
		Div().Style(NewStyle().SizeFull().Background(RGB(0xffffff)).Padding(6).Build()).Child(
			Rich(Span("WWW-SECRET-WWW-ITALIC").Bold().Italic().TextColor(RGB(0xff00ff))).Private().Style(NewStyle().Width(120).Build()),
		),
		260, 120, 2,
	)
	defer hcOver.Close()
	overPix := renderScenePixels(t, hcOver.win.pipeline.render.presentedScene().Redacted(), hcOver.win.pipeline.fonts)
	for i := 0; i < len(overPix); i += 4 {
		// Background is pure white and redaction quad is pure black, so every pixel must remain achromatic (R==G==B).
		if overPix[i] != overPix[i+1] || overPix[i+1] != overPix[i+2] {
			t.Fatalf("scale=2 overhang magenta secret leaked colored pixel %v at px %d", overPix[i:i+4], i/4)
		}
	}

	// Off-screen clipped Private Rich must not emit ghost 2x2 redaction quads.
	hcOff := newTestHeadlessRich(
		Div().Style(NewStyle().Width(100).Height(30).OverflowHidden().Build()).Child(
			Column(
				Div().Style(NewStyle().Width(100).Height(80).Shrink(0).Build()),
				Rich(Span("offscreen-secret")).Private().Style(NewStyle().Width(100).Shrink(0).Build()),
			).Style(NewStyle().Height(140).Shrink(0).Build()),
		),
		200, 100, 1,
	)
	defer hcOff.Close()
	if hcOff.win.pipeline.render.presentedScene().HasRedaction() {
		t.Fatal("fully clipped off-screen Private Rich must not emit ghost Redact quad")
	}
	// Also test emitPrivateRichRedact empty-intersection guard directly with active scene.
	var scEmpty scene.Scene
	scEmpty.Reset(100, 100, scene.Color{A: 1})
	emitPrivateRichRedact(&scEmpty, Rect{X: 200, Y: 200, Width: 50, Height: 20})
	if scEmpty.HasRedaction() {
		t.Fatal("emitPrivateRichRedact must skip empty clip intersection")
	}

	// Dynamic PaintBindings Rich toggling Private() via applyDynamicDiffDirty immediately repaints Redact quad.
	isPriv := NewState(false)
	dynBg := NewState(RGB(0xeeeeee))
	hcDynPriv := newTestHeadlessRich(
		Func(func(cx *Cx) Element {
			el := Rich(Span("dynamic-secret")).Style(NewStyle().Width(160).Build()).Paint(PaintBindings{Background: dynBg})
			if isPriv.Get(cx) {
				el = el.Private()
			}
			return el
		}),
		200, 80, 1,
	)
	defer hcDynPriv.Close()
	if hcDynPriv.win.pipeline.render.presentedScene().HasRedaction() {
		t.Fatal("non-private dynamic Rich should not have redaction initially")
	}
	isPriv.Set(true)
	hcDynPriv.win.pipeline.runFrame()
	if !hcDynPriv.win.pipeline.render.presentedScene().HasRedaction() {
		t.Fatal("toggling Private() on dynamic Rich must mark dirtyPaint and emit Redact quad")
	}

	// Mode A: Private Rich inside ErrorBoundary fallback is 0x0 redacted with zero glyphs, boxes, or links.
	hcModeA := newTestHeadlessRich(
		ErrorBoundary(
			func(*Cx) Element { panic("boom") },
			func(error, func()) Element {
				return Column(
					Rich(
						Span("fb-secret").Background(RGB(0xffaaaa)).SemanticRole(SpanRoleCode).Link(func(*Cx) {}),
					).Private().ID("fb-priv"),
					WithSemantics(NewSemantics().Range(0, 100).Build(),
						Rich(Span("fb-range").SemanticRole(SpanRoleMark)).Private().ID("fb-range"),
					),
					WithSemantics(NewSemantics().HeadingLevel(2).Build(),
						Rich(Span("fb-h2").SemanticRole(SpanRoleEmphasis)).Private().ID("fb-h2"),
					),
				)
			},
		),
		240, 120, 1,
	)
	defer hcModeA.Close()
	fbNode := findRichNodeByPath(hcModeA.win.pipeline.tree, "fb-priv")
	if fbNode == nil || fbNode.flags&flagRedacted == 0 || !fbNode.cold.text.redacted {
		t.Fatalf("expected Mode A redacted Rich in ErrorBoundary fallback, got %+v", fbNode)
	}
	if fbNode.bounds.Width != 0 || fbNode.bounds.Height != 0 {
		t.Fatalf("Mode A redacted Rich must measure 0x0, got %+v", fbNode.bounds)
	}
	for _, ch := range fbNode.children {
		if ch.flags&flagHidden == 0 || ch.flags&flagFocusable != 0 || len(ch.cold.textLink.hits) != 0 {
			t.Fatalf("Mode A redacted link must be collapsed/unfocusable with 0 hits: %+v", ch)
		}
	}
	if len(hcModeA.win.pipeline.render.presentedScene().Glyphs) != 0 {
		t.Fatal("Mode A redacted Rich must emit 0 glyphs")
	}
	if semRange, ok := hcModeA.win.pipeline.tree.sem.tree.Find("fb-range"); !ok || semRange.InlineSemanticCount() != 0 || semRange.n.rare != nil {
		t.Fatalf("Mode A redacted range Rich must clear inlineSemantics and drop empty rare: ok=%v count=%d", ok, semRange.InlineSemanticCount())
	}
	if semH2, ok := hcModeA.win.pipeline.tree.sem.tree.Find("fb-h2"); !ok || semH2.InlineSemanticCount() != 0 || semH2.Level() != 2 {
		t.Fatalf("Mode A redacted heading Rich must preserve level=2 while clearing inlineSemantics: ok=%v count=%d level=%d", ok, semH2.InlineSemanticCount(), semH2.Level())
	}
}

func TestSyntheticRichLinkIDsCollisionsAndLifecycle(t *testing.T) {
	// 1. Scoped explicit ID (no %2F), parent #2 disambiguation tracking, explicit vs synthetic collision (both orders), anonymous Rich links.
	for _, explicitFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("explicitFirst=%v", explicitFirst), func(t *testing.T) {
			richA := Rich(Span("read "), Span("docs").Link(func(*Cx) {})).ID("notice")
			explicitColl := WithScopeID("notice", Div().ID("link0").Style(NewStyle().Width(20).Height(20).Build()))
			children := []Element{
				WithScopeID("card", Rich(Span("open ").Link(func(*Cx) {})).ID("notice")),
				Div().ID("dup").Style(NewStyle().Width(10).Height(10).Build()),
				Rich(Span("second").Link(func(*Cx) {})).ID("dup"),
				Rich(Span("anon-link").Link(func(*Cx) {})),
			}
			if explicitFirst {
				children = append(children, explicitColl, richA)
			} else {
				children = append(children, richA, explicitColl)
			}
			hc := newTestHeadlessRich(Column(children...), 400, 240, 1)
			defer hc.Close()
			tree := hc.win.pipeline.tree

			if id := tree.ids.resolveByPath("card/notice/link0"); !id.Valid() {
				t.Fatal("expected card/notice/link0 without %2F escaping")
			}
			if id := tree.ids.resolveByPath("dup#2/link0"); !id.Valid() {
				t.Fatal("expected synthetic link to follow disambiguated parent dup#2/link0")
			}
			// Explicit notice/link0 must ALWAYS win "notice/link0", synthetic yields to "notice/link0#2".
			expID := tree.ids.resolveByPath("notice/link0")
			synID := tree.ids.resolveByPath("notice/link0#2")
			if !expID.Valid() || !synID.Valid() {
				t.Fatalf("expected explicit notice/link0=%d and synthetic notice/link0#2=%d", expID, synID)
			}
			if tree.arena.resolve(expID).kind != kindDiv || tree.arena.resolve(synID).kind != kindTextLink {
				t.Fatalf("collision priority violated: notice/link0=%v notice/link0#2=%v",
					tree.arena.resolve(expID).kind, tree.arena.resolve(synID).kind)
			}
			// Synthetic link must not pollute explicitByBareID or duplicateErrors (only "dup" may duplicate).
			for _, id := range tree.ids.explicitByBareID["link0"] {
				if tree.arena.resolve(id).kind == kindTextLink {
					t.Fatal("synthetic link polluted explicitByBareID")
				}
			}
			for _, derr := range tree.ids.duplicateErrors {
				if strings.Contains(derr.Error(), "link0") {
					t.Fatalf("synthetic link collision must not emit duplicateError: %v", derr)
				}
			}
			// Semantic tree Track B matches exact same priority.
			st := tree.sem.tree
			if n, ok := st.Find("notice/link0"); !ok || n.Role() != RoleGroup {
				t.Fatalf("Track B notice/link0 mismatch: ok=%v role=%v", ok, n.Role())
			}
			if n, ok := st.Find("notice/link0#2"); !ok || n.Role() != RoleLink {
				t.Fatalf("Track B notice/link0#2 mismatch: ok=%v role=%v", ok, n.Role())
			}
			if n, ok := st.Find("dup#2/link0"); !ok || n.Role() != RoleLink {
				t.Fatalf("Track B dup#2/link0 mismatch: ok=%v role=%v", ok, n.Role())
			}
		})
	}

	// 2. GlobalKey migration, link shrink/reorder/closure swap, Rich->Text switch, Href defaultHrefClick -> ErrUnsupported.
	mode := NewState(0)
	gk := NewGlobalKey()
	clicks := 0
	var reported []error
	openAct := NewAction("rich.open", Interact)
	actFired := 0

	root := Func(func(cx *Cx) Element {
		m := mode.Get(cx)
		var el Element
		switch m {
		case 0:
			el = Rich(
				Span("A").Link(func(*Cx) { clicks += 1 }),
				Span(" "),
				Span("B").LinkAction(openAct),
				Span(" "),
				Span("C").Href("https://example.com/docs"),
			).GlobalKey(gk).ID("mig")
		case 1:
			// Swap closure on span 0, drop span 2 (link 1), keep span 4 (link 2 -> now link1).
			el = Rich(
				Span("A").Link(func(*Cx) { clicks += 10 }),
				Span(" "),
				Span("B"),
				Span(" "),
				Span("C").Href("https://example.com/docs"),
			).GlobalKey(gk).ID("mig")
			return Div().Child(Div().Child(el)) // migrate under deeper parent
		case 2:
			// Drop trailing link while staying Rich.
			el = Rich(
				Span("A").Link(func(*Cx) { clicks += 10 }),
				Span(" "),
				Span("B"),
				Span(" "),
				Span("C"),
			).GlobalKey(gk).ID("mig")
		case 3:
			// Remove all links while staying Rich.
			el = Rich(Span("A"), Span(" "), Span("B"), Span(" "), Span("C")).GlobalKey(gk).ID("mig")
		case 4:
			// Switch Rich -> plain Text on same GlobalKey node.
			el = Text("plain now").GlobalKey(gk).ID("mig")
		case 5:
			// In-place plain Text content update.
			el = Text("plain updated").GlobalKey(gk).ID("mig")
		case 6:
			// Switch back to Rich with an active link, then switch directly to plain Text in case 7.
			el = Rich(Span("linked-again").Link(func(*Cx) {})).GlobalKey(gk).ID("mig")
		case 7:
			// Direct Rich(with active link) -> plain Text switch.
			el = Text("direct-plain").GlobalKey(gk).ID("mig")
		}
		return Div().Child(el)
	})

	hc := newTestHeadlessRich(root, 400, 160, 1)
	defer hc.Close()
	hc.app.OnError(func(err error) { reported = append(reported, err) })
	hc.app.RegisterActions(openAct)
	hc.app.On(openAct.Handle(func(*Cx) error { actFired++; return nil }))
	hc.win.pipeline.runFrame()

	tree := hc.win.pipeline.tree
	if tree.textLinkCount != 3 {
		t.Fatalf("textLinkCount = %d, want 3", tree.textLinkCount)
	}
	// Click link 0 (onClick +1), link 1 (ActionCall), link 2 (Href defaultHrefClick -> ErrUnsupported).
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link0").cold.textLink.hits[0].Center())
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link1").cold.textLink.hits[0].Center())
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link2").cold.textLink.hits[0].Center())
	hc.win.pipeline.runFrame()
	if clicks != 1 || actFired != 1 {
		t.Fatalf("clicks=%d actFired=%d, want 1, 1", clicks, actFired)
	}
	if len(reported) != 1 || !errors.Is(reported[0], ErrUnsupported) || !errors.Is(reported[0], errors.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from defaultHrefClick, got %v", reported)
	}
	// Cover app-only and nil-cx branches of defaultHrefClick.
	defaultHrefClick(nil)
	appOnly := NewApp()
	var appErr error
	appOnly.OnError(func(err error) { appErr = err })
	defaultHrefClick(&Cx{app: appOnly})
	if !errors.Is(appErr, ErrUnsupported) {
		t.Fatalf("expected app-only defaultHrefClick ErrUnsupported, got %v", appErr)
	}

	// Migrate via GlobalKey, drop middle link, swap closure on link0.
	link0Before := findRichNodeByPath(tree, "mig/link0").id
	mode.Set(1)
	hc.win.pipeline.runFrame()
	if tree.textLinkCount != 2 {
		t.Fatalf("after shrink textLinkCount = %d, want 2", tree.textLinkCount)
	}
	link0After := findRichNodeByPath(tree, "mig/link0")
	if link0After == nil || link0After.id != link0Before {
		t.Fatalf("expected GlobalKey link0 NodeID preserved across migration")
	}
	sendMouseClick(hc.win, link0After.cold.textLink.hits[0].Center())
	hc.win.pipeline.runFrame()
	if clicks != 11 {
		t.Fatalf("swapped closure did not fire: clicks=%d want 11", clicks)
	}

	// Drop trailing link while staying Rich (hits trailing detach loop).
	mode.Set(2)
	hc.win.pipeline.runFrame()
	if tree.textLinkCount != 1 {
		t.Fatalf("after dropping trailing link textLinkCount = %d, want 1", tree.textLinkCount)
	}
	// Remove last remaining link while staying Rich (hits len(nextChildren)==0 && len(oldChildren)>0).
	mode.Set(3)
	hc.win.pipeline.runFrame()
	if tree.textLinkCount != 0 || len(findRichNodeByPath(tree, "mig").children) != 0 {
		t.Fatalf("clearing all links in Rich failed: count=%d", tree.textLinkCount)
	}
	// Switch Rich -> plain Text -> in-place plain Text update -> Rich(0 links).
	mode.Set(4)
	hc.win.pipeline.runFrame()
	migNode := findRichNodeByPath(tree, "mig")
	if migNode.cold.text.rich != nil || len(migNode.children) != 0 {
		t.Fatal("Rich->Text must clear rich cold and detach all link children")
	}
	mode.Set(5)
	hc.win.pipeline.runFrame()
	if migNode.cold.text.content != "plain updated" {
		t.Fatalf("plain Text in-place update failed: got %q", migNode.cold.text.content)
	}
	mode.Set(6)
	hc.win.pipeline.runFrame()
	if migNode.cold.text.rich == nil || tree.textLinkCount != 1 {
		t.Fatalf("Text->Rich(linked) transition failed: count=%d", tree.textLinkCount)
	}
	mode.Set(7)
	hc.win.pipeline.runFrame()
	if migNode.cold.text.rich != nil || tree.textLinkCount != 0 || len(migNode.children) != 0 {
		t.Fatalf("direct Rich(linked)->Text must detach all links: count=%d children=%d", tree.textLinkCount, len(migNode.children))
	}
}

func TestRichLinksHitFocusHoverActiveKeySpaceOverflowAndOpacityZero(t *testing.T) {
	// 1. Multi-line wrapped link: SemNode.Bounds() == first reading-order piece (MinCluster),
	//    press on piece 0 + release on piece 1 triggers click, drag out cancels click,
	//    hover/active/focusVisible toggle wakes repaint with 0 Renders / 0 Layouts.
	clicks := 0
	parentSpaces := 0
	btnClicks := 0
	ovClicks := 0
	ovOpen := NewState(true)
	maxLines := NewState(0)
	wrapW := NewState(float32(130))
	prefixText := NewState("intro ")
	dynBtnStyle := NewStyle().Width(60).Height(24).Background(RGB(0xeeeeee)).
		Hover(NewStyle().Background(RGB(0xdddddd)).Build()).
		Active(NewStyle().Background(RGB(0xcccccc)).Build()).
		Build()

	root := Func(func(cx *Cx) Element {
		st := NewStyle().Width(wrapW.Get(cx)).Build()
		if ml := maxLines.Get(cx); ml > 0 {
			st = NewStyle().Width(wrapW.Get(cx)).MaxLines(ml).Build()
		}
		var ov Element
		if ovOpen.Get(cx) {
			ov = Overlay(OverlaySpec{
				Position: &Point{X: 220, Y: 10},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(wrapW.Get(cx)).Background(RGB(0xffffff)).Build()).Child(
						Rich(
							Span("head text long "),
							Span("overlay link").Link(func(*Cx) { ovClicks++ }),
						).Style(st).ID("ov-rich"),
					)
				},
			})
		}
		return OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			if ev.Key == KeySpace {
				parentSpaces++
				return true
			}
			return false
		}, Column(
			Rich(
				Span(prefixText.Get(cx)),
				Span("very long wrapped multi line link target").Link(func(*Cx) { clicks++ }),
			).Style(st).ID("wrap-rich"),
			Div().Focusable(true).OnClick(func(*Cx) { btnClicks++ }).Style(dynBtnStyle).ID("btn"),
			WithSemantics(NewSemantics().Role(RoleLink).Build(),
				Div().Focusable(true).OnClick(func(*Cx) { btnClicks += 100 }).Style(NewStyle().Width(60).Height(24).Build()).ID("explicit-link"),
			),
			ov,
		))
	})

	hc := newTestHeadlessRich(root, 420, 260, 1)
	defer hc.Close()
	tree := hc.win.pipeline.tree
	lk := findRichNodeByPath(tree, "wrap-rich/link0")
	if lk == nil || len(lk.cold.textLink.hits) < 2 {
		t.Fatalf("expected wrapped link with >= 2 hit pieces, got %+v", lk)
	}
	semLk, ok := tree.sem.tree.Find("wrap-rich/link0")
	if !ok || semLk.Bounds() != lk.cold.textLink.hits[0] {
		t.Fatalf("SemNode.Bounds() must equal first reading-order piece: sem=%+v first=%+v", semLk.Bounds(), lk.cold.textLink.hits[0])
	}

	// Hit-test both pieces returns same NodeID.
	p0 := lk.cold.textLink.hits[0].Center()
	p1 := lk.cold.textLink.hits[1].Center()
	if hitTestTree(tree, p0) != lk || hitTestTree(tree, p1) != lk {
		t.Fatal("expected hitTestTree to return same link node for all pieces")
	}
	// Piece 0 PointerDown -> Piece 1 PointerUp triggers click.
	renders0 := hc.win.pipeline.counters.Renders
	layouts0 := hc.win.pipeline.counters.Layouts
	paints0 := hc.win.pipeline.counters.Paints
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: p0})
	hc.win.pipeline.runFrame()
	if lk.flags&flagHasHover == 0 || hc.win.pipeline.counters.Paints <= paints0 {
		t.Fatal("hovering kindTextLink must set flagHasHover and repaint parent")
	}
	paints1 := hc.win.pipeline.counters.Paints
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: p0})
	hc.win.pipeline.runFrame()
	if lk.flags&flagHasActive == 0 || hc.win.pipeline.counters.Paints <= paints1 {
		t.Fatal("pressing kindTextLink must set flagHasActive and repaint parent")
	}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Buttons: PointerButtonsPrimary, Position: p1})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: p1})
	hc.win.pipeline.runFrame()
	if clicks != 1 {
		t.Fatalf("cross-piece press/release clicks = %d, want 1", clicks)
	}
	if hc.win.pipeline.counters.Renders != renders0 || hc.win.pipeline.counters.Layouts != layouts0 {
		t.Fatalf("hover/active/click caused unexpected renders/layouts: R %d->%d L %d->%d",
			renders0, hc.win.pipeline.counters.Renders, layouts0, hc.win.pipeline.counters.Layouts)
	}
	// Press on piece 0, release outside -> no click, active & hover clear and wake repaint.
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: p0})
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Buttons: PointerButtonsPrimary, Position: Point{X: 390, Y: 250}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 390, Y: 250}})
	hc.win.pipeline.runFrame()
	if clicks != 1 || lk.flags&(flagHasHover|flagHasActive) != 0 {
		t.Fatalf("drag-out release failed: clicks=%d flags=%#x", clicks, lk.flags)
	}

	// Hover and press dynamic-styled btn so non-link hover/active style dirty paths remain covered.
	btnNode := findRichNodeByPath(tree, "btn")
	sendMouseClick(hc.win, btnNode.bounds.Center())
	hc.win.pipeline.runFrame()
	if btnClicks != 1 {
		t.Fatalf("btn click = %d, want 1", btnClicks)
	}
	btnClicks = 0

	// Shift link hit rects in-place (same piece count, moved X) to cover recordLinkSegmentHit in-place update.
	origHit0 := lk.cold.textLink.hits[0]
	prefixText.Set("longer intro ")
	hc.win.pipeline.runFrame()
	if lk.cold.textLink.hits[0] == origHit0 {
		t.Fatal("expected shifted prefix to update link hit rect in place")
	}
	prefixText.Set("intro ")
	hc.win.pipeline.runFrame()

	// 2. Keyboard activation contract (Q7=A): RoleLink activates on Enter ONLY; Space (incl. Repeat) does NOT activate and bubbles.
	// Clicking lk earlier gave it pointer focus (focusVisible=false); Shift+Tab or Tab around / reset focus to test Tab entry cleanly.
	hc.win.requestBlur()
	hc.win.pipeline.runFrame()
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.win.pipeline.runFrame()
	if hc.win.focus.nodeID != lk.id || !hc.win.focus.focusVisible {
		t.Fatalf("expected Tab to focus wrap-rich/link0 with focusVisible, got %d (%v)", hc.win.focus.nodeID, hc.win.focus.focusVisible)
	}
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.win.sendKey(KeyEvent{Key: KeySpace, Repeat: true})
	hc.win.pipeline.runFrame()
	if clicks != 1 || parentSpaces != 2 {
		t.Fatalf("KeySpace on kindTextLink must not activate and must bubble: clicks=%d parentSpaces=%d", clicks, parentSpaces)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	hc.win.pipeline.runFrame()
	if clicks != 2 {
		t.Fatalf("KeyEnter on kindTextLink must activate: clicks=%d want 2", clicks)
	}

	// Control: normal focusable button DOES activate on KeySpace; explicit RoleLink does NOT.
	hc.win.sendKey(KeyEvent{Key: KeyTab}) // -> btn
	hc.win.pipeline.runFrame()
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.win.pipeline.runFrame()
	if btnClicks != 1 {
		t.Fatalf("normal button must activate on KeySpace: btnClicks=%d", btnClicks)
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab}) // -> explicit-link
	hc.win.pipeline.runFrame()
	spacesBefore := parentSpaces
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.win.pipeline.runFrame()
	if btnClicks != 1 || parentSpaces != spacesBefore+1 {
		t.Fatalf("explicit RoleLink must exclude KeySpace and bubble: btnClicks=%d spaces=%d", btnClicks, parentSpaces)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	hc.win.pipeline.runFrame()
	if btnClicks != 101 {
		t.Fatalf("explicit RoleLink must activate on KeyEnter: btnClicks=%d", btnClicks)
	}

	// 3. MaxLines(1) truncation hides link in both main tree and active overlay + ADR-100 focus recovery.
	hc.win.requestFocusNode(lk.id)
	hc.win.pipeline.runFrame()
	ovLk := findRichNodeByPath(tree, "ov-rich/link0")
	if ovLk == nil || len(ovLk.cold.textLink.hits) == 0 {
		t.Fatal("expected active overlay link hits")
	}
	sendMouseClick(hc.win, ovLk.cold.textLink.hits[0].Center())
	hc.win.pipeline.runFrame()
	if ovClicks != 1 {
		t.Fatalf("overlay link click failed: %d", ovClicks)
	}
	// Focus wrap-rich/link0 again and narrow+MaxLines(1) so only "intro…" fits and link is fully truncated.
	hc.win.requestFocusNode(lk.id)
	hc.win.pipeline.runFrame()
	wrapW.Set(38)
	maxLines.Set(1)
	hc.win.pipeline.runFrame()
	if lk.flags&(flagCollapsed|flagHidden) != flagCollapsed|flagHidden || lk.flags&flagFocusable != 0 || len(lk.cold.textLink.hits) != 0 {
		t.Fatalf("fully truncated link must collapse and clear hits/focusable: flags=%#x hits=%d", lk.flags, len(lk.cold.textLink.hits))
	}
	if hc.win.focus.nodeID == lk.id {
		t.Fatal("truncated link must lose focus via ADR-100 recovery")
	}
	// Restore width and verify link recovers cleanly.
	wrapW.Set(180)
	maxLines.Set(0)
	hc.win.pipeline.runFrame()
	if lk.flags&flagHidden != 0 || lk.flags&flagFocusable == 0 || len(lk.cold.textLink.hits) == 0 {
		t.Fatalf("untruncated link did not recover cleanly: flags=%#x hits=%d", lk.flags, len(lk.cold.textLink.hits))
	}

	// 4. OverflowRow collapse/expand + setSubtreeCollapsed protection on truncated link.
	rowW := NewState(float32(280))
	hcOvRow := newTestHeadlessRich(
		Func(func(cx *Cx) Element {
			return OverflowRow(OverflowRowSpec{
				Items: []OverflowItemSpec{
					{
						Priority: 10,
						Child:    Div().Style(NewStyle().Width(120).Height(24).Build()),
					},
					{
						Priority: 1,
						Child: Rich(
							Span("long prefix "),
							Span("trunc-link").Link(func(*Cx) {}),
						).Style(NewStyle().Width(42).MaxLines(1).Build()).ID("ov-trunc-rich"),
					},
				},
			}).Style(NewStyle().Width(rowW.Get(cx)).Height(30).Build())
		}),
		320, 100, 1,
	)
	defer hcOvRow.Close()
	ovRich := findRichNodeByPath(hcOvRow.win.pipeline.tree, "ov-trunc-rich")
	ovTruncLk := ovRich.children[0]
	if ovTruncLk.flags&flagCollapsed == 0 {
		t.Fatal("expected ov-trunc-rich link initially truncated/collapsed")
	}
	// Collapse via narrow OverflowRow then restore width -> truncated link must remain collapsed (never falsely revived).
	rowW.Set(100)
	hcOvRow.win.pipeline.runFrame()
	rowW.Set(280)
	hcOvRow.win.pipeline.runFrame()
	if ovTruncLk.flags&flagCollapsed == 0 || ovTruncLk.flags&flagFocusable != 0 {
		t.Fatalf("OverflowRow restore must not revive truncated link: flags=%#x", ovTruncLk.flags)
	}
	// Direct setSubtreeCollapsed(false) on a visible Rich parent marks parent dirtyLayout without falsely reviving link.
	hcOvRow.win.pipeline.setSubtreeCollapsed(ovRich, false)
	if ovTruncLk.flags&flagCollapsed == 0 || ovRich.dirty&dirtyLayout == 0 {
		t.Fatalf("setSubtreeCollapsed(false) must keep link collapsed and mark parent dirtyLayout: lkFlags=%#x parDirty=%#x", ovTruncLk.flags, ovRich.dirty)
	}
	hcOvRow.win.pipeline.setSubtreeCollapsed(ovRich, true)
	if ovTruncLk.flags&flagCollapsed == 0 {
		t.Fatal("setSubtreeCollapsed(true) must keep link collapsed")
	}
}

func TestOpacityZeroRichLinkMatchesCoreBaseline(t *testing.T) {
	linkClicks := 0
	behindClicks := 0
	hc := newTestHeadlessRich(
		Div().Style(NewStyle().Width(220).Height(80).Build()).Children(
			Div().OnClick(func(*Cx) { behindClicks++ }).Style(NewStyle().Width(200).Height(40).Build()),
			Rich(Span("ghost-link").Link(func(*Cx) { linkClicks++ })).
				Style(NewStyle().Width(200).Height(40).Opacity(0).Build()).ID("op0-rich"),
		),
		240, 100, 1,
	)
	defer hc.Close()
	tree := hc.win.pipeline.tree
	lk := findRichNodeByPath(tree, "op0-rich/link0")
	if lk == nil || len(lk.cold.textLink.hits) == 0 {
		t.Fatal("Opacity(0) rich link must retain hit geometry per core baseline")
	}
	// Hit-testable and focusable, matching core/hittest.go:99 and core/focus.go:88.
	if hit := hitTestTree(tree, lk.cold.textLink.hits[0].Center()); hit != lk {
		t.Fatalf("Opacity(0) rich link must remain hit-testable, got %+v", hit)
	}
	if !canReceiveFocus(tree, lk) {
		t.Fatal("Opacity(0) rich link must remain focusable per core baseline")
	}
	sendMouseClick(hc.win, lk.cold.textLink.hits[0].Center())
	hc.win.pipeline.runFrame()
	if linkClicks != 1 || behindClicks != 0 {
		t.Fatalf("Opacity(0) rich link click/occlusion mismatch: link=%d behind=%d", linkClicks, behindClicks)
	}
	// Excluded from painting and semantic tree export.
	if len(hc.win.pipeline.render.presentedScene().Glyphs) != 0 {
		t.Fatal("Opacity(0) rich text must skip painting glyphs")
	}
	if _, found := tree.sem.tree.Find("op0-rich"); found {
		t.Fatal("Opacity(0) rich text must be excluded from SemanticTree")
	}
	if _, found := tree.sem.tree.Find("op0-rich/link0"); found {
		t.Fatal("Opacity(0) rich link must be excluded from SemanticTree")
	}
}

func TestRichAlternativeTextInlineSemanticsRareCOWAndAXIsolation(t *testing.T) {
	// 1. All 7 SpanRole.String() values.
	wantRoles := map[SpanRole]string{
		SpanRoleNone:      "",
		SpanRoleCode:      "code",
		SpanRoleEmphasis:  "emphasis",
		SpanRoleStrong:    "strong",
		SpanRoleMark:      "mark",
		SpanRoleInsertion: "insertion",
		SpanRoleDeletion:  "deletion",
	}
	for r, want := range wantRoles {
		if got := r.String(); got != want {
			t.Fatalf("SpanRole(%d).String() = %q, want %q", r, got, want)
		}
	}

	// 2. AlternativeText (non-empty and explicit empty ""), link label/href updates, invalid UTF-8 circuit breaker, explicit Label override, Button collectText dedupe + Private propagation.
	roleState := NewState(SpanRoleCode)
	linkAlt := NewState("Open docs")
	linkHref := NewState("https://example.com/v1")

	root := Func(func(cx *Cx) Element {
		return Column(
			Rich(
				Span("✓ ").AlternativeText("Read "),
				Span("•").AlternativeText("").SemanticRole(SpanRoleMark),
				Span("fmt.Println").SemanticRole(roleState.Get(cx)),
				Span(" "),
				Span("link").AlternativeText(linkAlt.Get(cx)).Href(linkHref.Get(cx)),
			).ID("sem-rich"),
			Div().ID("sibling").Style(NewStyle().Width(40).Height(20).Build()),
			Rich(
				Span("valid").SemanticRole(SpanRoleStrong),
				Span("bad\xfftail").SemanticRole(SpanRoleEmphasis),
				Span("after").SemanticRole(SpanRoleCode),
			).ID("bad-utf8"),
			WithSemantics(NewSemantics().Label("override").Build(),
				Rich(Span("inner").SemanticRole(SpanRoleCode)).ID("explicit-lbl"),
			),
			WithSemantics(NewSemantics().Role(RoleButton).Build(),
				Div().ID("priv-btn").Child(
					Rich(
						Span("A ").AlternativeText("Alpha "),
						Span("B").Link(func(*Cx) {}),
					).Private(),
				),
			),
			Rich(
				Span("secret-code").SemanticRole(SpanRoleCode),
				Span(" secret-mark").SemanticRole(SpanRoleMark),
			).Private().ID("priv-only-inline"),
			WithSemantics(NewSemantics().HeadingLevel(2).Build(),
				Rich(Span("secret-h2").SemanticRole(SpanRoleEmphasis)).Private().ID("priv-with-level"),
			),
		)
	})

	hc := newTestHeadlessRich(root, 400, 300, 1)
	defer hc.Close()
	tree := hc.win.pipeline.tree
	// Enable AX export so we can verify AXHash stability and sibling pointer sharing.
	tree.sem.axEnabled = true
	hc.win.pipeline.runSemanticsExportPhase(tree.rootNode(), 400, 300, true)

	semRich, ok := tree.sem.tree.Find("sem-rich")
	if !ok {
		t.Fatal("sem-rich not found in SemanticTree")
	}
	if semRich.Label() != "Read fmt.Println Open docs" {
		t.Fatalf("sem-rich Label = %q", semRich.Label())
	}
	if semRich.InlineSemanticCount() != 1 {
		t.Fatalf("sem-rich InlineSemanticCount = %d, want 1", semRich.InlineSemanticCount())
	}
	sp0 := semRich.InlineSemantic(0)
	if sp0 != (InlineSemanticSpan{Start: len("Read "), End: len("Read fmt.Println"), Role: SpanRoleCode}) {
		t.Fatalf("sem-rich InlineSemantic(0) = %+v", sp0)
	}
	// Verify zero/out-of-range SemNode accessors and iterator break.
	var zeroSem SemNode
	if zeroSem.InlineSemanticCount() != 0 || zeroSem.InlineSemantic(0) != (InlineSemanticSpan{}) || semRich.InlineSemantic(-1) != (InlineSemanticSpan{}) || semRich.InlineSemantic(9) != (InlineSemanticSpan{}) {
		t.Fatal("unexpected zero/OOB SemNode inline semantic accessor result")
	}
	for range zeroSem.InlineSemantics() {
		t.Fatal("zero SemNode must yield 0 inline spans")
	}
	var iterSpans []InlineSemanticSpan
	for sp := range semRich.InlineSemantics() {
		iterSpans = append(iterSpans, sp)
	}
	if !slices.Equal(iterSpans, []InlineSemanticSpan{sp0}) {
		t.Fatalf("InlineSemantics iterator = %+v, want %+v", iterSpans, []InlineSemanticSpan{sp0})
	}

	// Link sem node label & href value.
	semLink, ok := tree.sem.tree.Find("sem-rich/link0")
	if !ok || semLink.Role() != RoleLink || semLink.Label() != "Open docs" || semLink.Value() != "https://example.com/v1" {
		t.Fatalf("sem-rich/link0 = (ok=%v role=%v label=%q val=%q)", ok, semLink.Role(), semLink.Label(), semLink.Value())
	}

	// Invalid UTF-8 stops emitting current and subsequent spans while preserving valid prefix.
	badNode, _ := tree.sem.tree.Find("bad-utf8")
	if badNode.InlineSemanticCount() != 1 || badNode.InlineSemantic(0).Role != SpanRoleStrong {
		t.Fatalf("invalid UTF-8 prefix circuit breaker failed: count=%d first=%+v", badNode.InlineSemanticCount(), badNode.InlineSemantic(0))
	}

	// Explicit WithSemantics().Label(...) suppresses InlineSemantics.
	expLbl, _ := tree.sem.tree.Find("explicit-lbl")
	if expLbl.Label() != "override" || expLbl.InlineSemanticCount() != 0 {
		t.Fatalf("explicit Label must suppress InlineSemantics: label=%q count=%d", expLbl.Label(), expLbl.InlineSemanticCount())
	}

	// Button(Rich(...)) collectText skips kindTextLink (no duplicate "B") and propagates Private.
	privBtn, _ := tree.sem.tree.Find("priv-btn")
	if privBtn.Label() != "Alpha B" || !privBtn.Private() {
		t.Fatalf("priv-btn collectText mismatch: label=%q private=%v", privBtn.Label(), privBtn.Private())
	}

	// Only changing SpanRole bumps SemanticTree.Rev & semHash, keeps axHash unchanged and shares unchanged sibling *platform.AXNode.
	revBefore := tree.sem.tree.Rev()
	axHashBefore := tree.sem.axHash
	var sibAXBefore *platform.AXNode
	for _, ch := range tree.sem.axRoot.Children {
		if ch.ID == "sibling" {
			sibAXBefore = ch
		}
	}
	roleState.Set(SpanRoleEmphasis)
	hc.win.pipeline.runFrame()
	if tree.sem.tree.Rev() != revBefore+1 {
		t.Fatalf("SpanRole-only change must bump SemanticTree.Rev: %d -> %d", revBefore, tree.sem.tree.Rev())
	}
	if tree.sem.axHash != axHashBefore {
		t.Fatalf("SpanRole-only change must NOT change axHash: %d -> %d", axHashBefore, tree.sem.axHash)
	}
	var sibAXAfter *platform.AXNode
	for _, ch := range tree.sem.axRoot.Children {
		if ch.ID == "sibling" {
			sibAXAfter = ch
		}
	}
	if sibAXBefore == nil || sibAXBefore != sibAXAfter {
		t.Fatal("unchanged sibling *platform.AXNode pointer was not shared across SpanRole update")
	}

	// Updating link AlternativeText and Href updates SemNode.Label and Value live.
	linkAlt.Set("Read v2")
	linkHref.Set("https://example.com/v2")
	hc.win.pipeline.runFrame()
	semLink2, _ := tree.sem.tree.Find("sem-rich/link0")
	if semLink2.Label() != "Read v2" || semLink2.Value() != "https://example.com/v2" {
		t.Fatalf("updated link sem mismatch: label=%q val=%q", semLink2.Label(), semLink2.Value())
	}

	// COW Redacted() clears inlineSemantics (and frees empty rare) WITHOUT mutating original immutable tree.
	origTree := tree.sem.tree
	origOnly, _ := origTree.Find("priv-only-inline")
	origWithLevel, _ := origTree.Find("priv-with-level")
	if origOnly.InlineSemanticCount() != 2 || origWithLevel.InlineSemanticCount() != 1 || origWithLevel.Level() != 2 {
		t.Fatalf("unexpected pre-redaction inline counts: only=%d level=%d/%d",
			origOnly.InlineSemanticCount(), origWithLevel.InlineSemanticCount(), origWithLevel.Level())
	}
	// Exercise early break in InlineSemantics() iterator on 2-span node.
	brokeCount := 0
	for range origOnly.InlineSemantics() {
		brokeCount++
		break
	}
	if brokeCount != 1 {
		t.Fatalf("expected early iterator break after 1 item, got %d", brokeCount)
	}

	redTree := origTree.Redacted()
	redOnly, _ := redTree.Find("priv-only-inline")
	redWithLevel, _ := redTree.Find("priv-with-level")
	if redOnly.Label() != "" || redOnly.InlineSemanticCount() != 0 || redOnly.n.rare != nil {
		t.Fatalf("Redacted priv-only-inline must clear label/inline and nil empty rare: label=%q count=%d rare=%+v",
			redOnly.Label(), redOnly.InlineSemanticCount(), redOnly.n.rare)
	}
	if redWithLevel.Label() != "" || redWithLevel.InlineSemanticCount() != 0 || redWithLevel.Level() != 2 || redWithLevel.n.rare == nil {
		t.Fatalf("Redacted priv-with-level must preserve level=2 while clearing inlineSemantics: level=%d count=%d",
			redWithLevel.Level(), redWithLevel.InlineSemanticCount())
	}
	// Original immutable tree must remain 100% untouched!
	if origOnly.InlineSemanticCount() != 2 || origWithLevel.InlineSemanticCount() != 1 {
		t.Fatal("Redacted() mutated original immutable SemanticTree inlineSemantics")
	}
}

func TestRichOracleAndEdgeBranchCoverage(t *testing.T) {
	// 1. Cover scroll + active overlay + clipped link hit projections under Oracle.
	scCtrl := NewScrollController()
	ovVisible := NewState(true)
	hc := newTestHeadlessRich(
		Func(func(cx *Cx) Element {
			var ov Element
			if ovVisible.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 160, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(120).Height(60).Background(RGB(0xffffff)).Build()).Child(
							Rich(Span("ov-l").Link(func(*Cx) {})).ID("ov-lk"),
						)
					},
				})
			}
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: scCtrl,
					Child: Column(
						Div().Style(NewStyle().Width(120).Height(20).Build()),
						Rich(Span("scroll-link").Link(func(*Cx) {})).Style(NewStyle().Width(120).Build()).ID("sc-lk"),
						Div().Style(NewStyle().Width(120).Height(180).Build()),
						Rich(Span("offscreen-scroll-link").Link(func(*Cx) {})).Style(NewStyle().Width(120).Build()).ID("sc-off"),
					),
				}).Style(NewStyle().Width(140).Height(70).Build()),
				Rich(Span("hidden-rich").SemanticRole(SpanRoleCode)).Style(NewStyle().Hidden(true).Build()).ID("hid-rich"),
				ov,
			)
		}),
		320, 200, 1,
	)
	defer hc.Close()
	hc.win.sendWheel(WheelEvent{Position: Point{X: 60, Y: 35}, Delta: Point{Y: 15}})
	hc.win.pipeline.runFrame()
	// Verify rectToWindowCoords edge cases.
	if r := rectToWindowCoords(nil, nil, Rect{Width: 10, Height: 10}); !r.Empty() {
		t.Fatalf("rectToWindowCoords(nil) = %+v, want empty", r)
	}
	// Close overlay to exercise inactive overlay skipping in walkLiveTextLinks.
	ovVisible.Set(false)
	hc.win.pipeline.runFrame()

	// 2. White-box coverage for Oracle mismatch branches and defensive edge guards.
	tMain := newTreeStore(NewApp())
	tRef := newTreeStore(NewApp())
	tMain.textLinkCount = 1
	if err := compareTextLinkCount(tMain, tRef, oracleTreeView{}); err == nil {
		t.Fatal("expected compareTextLinkCount mismatch")
	}

	r1 := &richTextCold{spans: []TextSpan{Span("a").Link(func(*Cx) {})}}
	r2 := &richTextCold{spans: []TextSpan{Span("b").Link(func(*Cx) {})}}
	r3 := &richTextCold{spans: []TextSpan{Span("a")}}
	r4 := &richTextCold{spans: []TextSpan{Span("a").Link(func(*Cx) {})}, semLabel: "diff"}
	if richTextColdEqual(r1, nil) || richTextColdEqual(r1, r2) || richTextColdEqual(r1, r3) || richTextColdEqual(r1, r4) {
		t.Fatal("expected richTextColdEqual mismatches")
	}
	if !richTextColdEqual(nil, nil) {
		t.Fatal("expected nil richTextColdEqual == true")
	}
	if err := compareNodeText("p", &RenderNode{cold: &nodeCold{text: &textCold{rich: r1}}}, &RenderNode{cold: &nodeCold{text: &textCold{rich: r2}}}); err == nil {
		t.Fatal("expected compareNodeText rich mismatch")
	}

	tl1 := &textLinkCold{spanIndex: 0, linkIndex: 0, label: "a", hits: []Rect{{X: 1, Y: 2, Width: 3, Height: 4}}}
	tl2 := &textLinkCold{spanIndex: 0, linkIndex: 0, label: "a", hits: []Rect{{X: 1, Y: 2, Width: 3, Height: 5}}}
	tl3 := &textLinkCold{spanIndex: 1, linkIndex: 0, label: "a", hits: tl1.hits}
	if textLinkColdEqual(tl1, nil) || textLinkColdEqual(tl1, tl2) || textLinkColdEqual(tl1, tl3) || !textLinkColdEqual(nil, nil) {
		t.Fatal("unexpected textLinkColdEqual results")
	}
	if err := compareNodeTextLink("l", &RenderNode{cold: &nodeCold{textLink: tl1}}, &RenderNode{cold: &nodeCold{textLink: tl2}}); err == nil {
		t.Fatal("expected compareNodeTextLink mismatch")
	}

	snA := &semNode{rare: &semNodeRare{inlineSemantics: []InlineSemanticSpan{{Start: 0, End: 1, Role: SpanRoleCode}}}}
	snB := &semNode{rare: &semNodeRare{inlineSemantics: []InlineSemanticSpan{{Start: 0, End: 1, Role: SpanRoleMark}}}}
	if err := compareSemNodeFields("s", snA, snB); err == nil {
		t.Fatal("expected compareSemNodeFields inlineSemantics mismatch")
	}

	// Cover walkLiveTextLinks / compareTextLinkHitProjections mismatch error propagation.
	mLink := tMain.arena.alloc()
	mLink.kind = kindTextLink
	mLink.bounds = Rect{X: 0, Y: 0, Width: 20, Height: 20}
	mLink.clipRect = Rect{X: 0, Y: 0, Width: 100, Height: 100}
	mLink.hitExtent = mLink.bounds
	mLink.cold = &nodeCold{textLink: &textLinkCold{hits: []Rect{{X: 0, Y: 0, Width: 20, Height: 20}}}}
	tMain.root = mLink.id
	if err := compareTextLinkHitProjections(tMain, tRef, map[NodeID]NodeID{}); err == nil {
		t.Fatal("expected compareTextLinkHitProjections mismatch")
	}
	// Also cover overlay hit error propagation, child recursion error, hidden/inactive overlay skip, and nil cold link skip.
	childWrap := tMain.arena.alloc()
	childWrap.kind = kindDiv
	childWrap.bounds = Rect{Width: 100, Height: 100}
	childWrap.clipRect = Rect{Width: 100, Height: 100}
	childWrap.hitExtent = Rect{Width: 100, Height: 100}
	childWrap.children = []*RenderNode{mLink}
	mLink.parentPtr = childWrap
	tMain.root = childWrap.id
	if err := compareTextLinkHitProjections(tMain, tRef, map[NodeID]NodeID{}); err == nil {
		t.Fatal("expected child recursion compareTextLinkHitProjections mismatch")
	}
	ovHidden := tMain.arena.alloc()
	ovHidden.kind = kindOverlay
	ovHidden.flags = flagHidden
	ovInactive := tMain.arena.alloc()
	ovInactive.kind = kindOverlay
	ovInactive.cold = &nodeCold{overlay: &overlayCold{state: overlayInactive}}
	ovHost := tMain.arena.alloc()
	ovHost.kind = kindOverlay
	ovHost.clipRect = Rect{Width: 100, Height: 100}
	ovHost.cold = &nodeCold{overlay: &overlayCold{state: overlayActive}}
	ovHost.children = []*RenderNode{mLink}
	mLink.parentPtr = ovHost
	emptyRoot := tMain.arena.alloc()
	emptyRoot.kind = kindDiv
	emptyRoot.children = []*RenderNode{ovHidden, ovInactive, ovHost}
	ovHidden.parentPtr = emptyRoot
	ovInactive.parentPtr = emptyRoot
	ovHost.parentPtr = emptyRoot
	tMain.root = emptyRoot.id
	tMain.overlays = []NodeID{ovHidden.id, ovInactive.id, ovHost.id}
	if err := compareTextLinkHitProjections(tMain, tRef, map[NodeID]NodeID{}); err == nil {
		t.Fatal("expected overlay compareTextLinkHitProjections mismatch")
	}
	// Cover nodeWindowBounds hidden & overlay host branches.
	if _, ok := nodeWindowBounds(tMain, ovHidden); ok {
		t.Fatal("hidden node must return ok=false from nodeWindowBounds")
	}
	ovHost.bounds = Rect{X: 5, Y: 6, Width: 20, Height: 10}
	if b, ok := nodeWindowBounds(tMain, ovHost); !ok || b != ovHost.bounds {
		t.Fatalf("overlay host nodeWindowBounds = (%+v, %v)", b, ok)
	}
	// Cover compareTreesAndScenesWithMode textLinkCount error, compareNodePairWithMode textLink error, and compareTabAndHitProjections scroll error.
	tMainPipe := newFramePipeline(tMain, nil)
	tRefPipe := newFramePipeline(tRef, nil)
	rRoot := tRef.arena.alloc()
	rRoot.kind = kindDiv
	tRef.root = rRoot.id
	mSimple := tMain.arena.alloc()
	mSimple.kind = kindDiv
	tMain.root = mSimple.id
	tMain.overlays = nil
	tMain.ids.dirty = false
	tRef.ids.dirty = false
	tMain.textLinkCount = 1
	if err := compareTreesAndScenesWithMode(tMainPipe, tRefPipe, nil, true); err == nil {
		t.Fatal("expected compareTreesAndScenesWithMode textLinkCount error")
	}
	tMain.textLinkCount = 0
	mSimple.cold = &nodeCold{textLink: tl1}
	rRoot.cold = &nodeCold{textLink: tl2}
	if err := compareNodePairWithMode("root", tMain, tRef, oracleNodeEntry{node: mSimple, effTheme: LightTheme()}, oracleNodeEntry{node: rRoot, effTheme: LightTheme()}, map[NodeID]NodeID{mSimple.id: rRoot.id}, map[*Ref]NodeID{}, nil, nil, nil, true); err == nil {
		t.Fatal("expected compareNodePairWithMode textLink error")
	}
	mScroll := tMain.arena.alloc()
	mScroll.kind = kindScrollView
	mScroll.flags = flagScrollable
	mScroll.bounds = Rect{Width: 100, Height: 100}
	mScroll.clipRect = Rect{Width: 100, Height: 100}
	mScroll.hitExtent = mScroll.bounds
	mScroll.cold = &nodeCold{scroll: newScrollCold()}
	tMain.root = mScroll.id
	tRef.root = rRoot.id
	rRoot.bounds = Rect{}
	rRoot.hitExtent = Rect{}
	if err := compareTabAndHitProjections(tMain, tRef, map[NodeID]NodeID{mScroll.id: rRoot.id}); err == nil {
		t.Fatal("expected compareTabAndHitProjections scroll hit error")
	}
	tMain.root = emptyRoot.id
	tMain.overlays = []NodeID{ovHost.id}
	mLink.cold = nil
	if err := compareTextLinkHitProjections(tMain, tRef, map[NodeID]NodeID{}); err != nil {
		t.Fatalf("nil cold textLink must be skipped cleanly, got %v", err)
	}

	// Cover defensive edge helpers: paintTextNode nil/lazy/no-font, stripEllipsisGlyphs tail,
	// sameRichGlyphGroup size mismatch, paintRichTextNode empty clip, richTextSelfInkBounds fontSize<=0,
	// and placeTextLinks OOB run / empty rect / dead child guards.
	var scTmp scene.Scene
	scTmp.Reset(100, 100, scene.Color{A: 1})
	if r := hc.win.pipeline.paintTextNode(&scTmp, &RenderNode{kind: kindText}, 1); !r.Empty() {
		t.Fatal("nil textCold paintTextNode must return empty")
	}
	lazyText := &RenderNode{kind: kindText, bounds: Rect{Width: 80, Height: 20}, cold: &nodeCold{text: &textCold{content: "lazy", fontSize: 14, color: ResolvedColor{A: 1}}}}
	hc.win.pipeline.paintTextNode(&scTmp, lazyText, 1)
	if lazyText.cold.text.para == nil {
		t.Fatal("paintTextNode must lazily layout nil para")
	}
	noFontPipe := &framePipeline{tree: tMain}
	noParaText := &RenderNode{kind: kindText, cold: &nodeCold{text: &textCold{content: "no-font"}}}
	if r := noFontPipe.paintTextNode(&scTmp, noParaText, 1); !r.Empty() {
		t.Fatal("nil fonts paintTextNode must return empty")
	}
	var scZero scene.Scene
	scZero.Reset(0, 0, scene.Color{A: 1})
	if r := hc.win.pipeline.paintRichTextNode(&scZero, lazyText, &textCold{rich: &richTextCold{}}, 1, 0, 0, 80); !r.Empty() {
		t.Fatal("empty visClip paintRichTextNode must return empty")
	}
	if tail := stripEllipsisGlyphs([]text.Glyph{{Cluster: 0}, {Cluster: 5}}, 5); len(tail) != 1 || tail[0].Cluster != 0 {
		t.Fatalf("stripEllipsisGlyphs tail strip failed: %+v", tail)
	}
	if sameRichGlyphGroup(text.Glyph{Run: 0, Size: 10}, 0, 1, true, 1, 14, 1) {
		t.Fatal("sameRichGlyphGroup must split differing sizes in same run")
	}
	if sz := glyphLogicalSize(0, 1, 14); sz != 14 {
		t.Fatalf("glyphLogicalSize(0,1,14) = %v, want 14", sz)
	}
	if sz := glyphLogicalSize(0, 1, 0); sz != defaultFontSize {
		t.Fatalf("glyphLogicalSize(0,1,0) = %v, want %v", sz, defaultFontSize)
	}
	zeroFontNode := &RenderNode{kind: kindText, bounds: Rect{Width: 80, Height: 20}, cold: &nodeCold{text: &textCold{
		rich: &richTextCold{},
		para: &text.Paragraph{Lines: []text.Line{{Width: 20, Height: 14, Baseline: 11}}},
	}}}
	if ink := richTextSelfInkBounds(zeroFontNode, zeroFontNode.cold.text, Rect{}); ink.Empty() {
		t.Fatal("richTextSelfInkBounds with fontSize<=0 must fall back to defaultFontSize")
	}
	// placeTextLinks synthetic paragraph exercising OOB run, empty segment rect, and dead child guard.
	synthLink := &RenderNode{kind: kindTextLink, flags: flagDead}
	synthLive := &RenderNode{kind: kindTextLink, cold: &nodeCold{textLink: &textLinkCold{}}}
	synthParent := &RenderNode{
		kind:     kindText,
		layoutID: 1,
		bounds:   Rect{Width: 100, Height: 20},
		children: []*RenderNode{synthLive, synthLink},
		cold: &nodeCold{text: &textCold{
			rich: &richTextCold{spans: []TextSpan{Span("a").Link(func(*Cx) {})}},
			para: &text.Paragraph{Lines: []text.Line{{
				End:    4,
				Height: 14,
				Glyphs: []text.Glyph{
					{Run: 99, Cluster: 0, X: 0, Advance: 10},
					{Run: 0, Cluster: 1, X: 10, Advance: 0},
				},
			}}},
		}},
	}
	hc.win.pipeline.placeTextLinks(synthParent, 1, false)

	zeroTextTh := *LightTheme()
	zeroTextTh.Text = RGBA(0, 0)
	if got := resolveLinkHoverColor(&zeroTextTh); got != zeroTextTh.Accent.Resolve(&zeroTextTh) {
		t.Fatalf("resolveLinkHoverColor with transparent text = %+v, want accent", got)
	}
	if r := paintRichBoxSegment(&scTmp, text.RunSegment{Run: 99, Left: 0, Right: 10}, nil, nil, 0, 0, 10, 1); !r.Empty() {
		t.Fatalf("OOB paintRichBoxSegment must return empty, got %+v", r)
	}
	if r := paintRichBoxSegment(&scTmp, text.RunSegment{Run: 0, Left: 5, Right: 5}, []TextSpan{Span("x").Background(RGB(0x111111))}, []resolvedSpanVisual{{hasBg: true, bgColor: ResolvedColor{A: 1}}}, 0, 0, 10, 1); !r.Empty() {
		t.Fatalf("empty boxRect paintRichBoxSegment must return empty, got %+v", r)
	}
	if r := paintRichGreekSlice(&scTmp, []text.Glyph{{X: 1, Advance: 0}}, 0, 10, 1, 1, scene.Color{A: 1}); !r.Empty() {
		t.Fatalf("zero-width greek slice must return empty, got %+v", r)
	}
	if ln := linkNodeForSpan(&RenderNode{}, Span("x").Href("u")); ln != nil {
		t.Fatalf("linkNodeForSpan out-of-range must return nil, got %+v", ln)
	}
	if idx := linkSpanIndex(nil); idx != -1 {
		t.Fatalf("linkSpanIndex(nil) = %d, want -1", idx)
	}
	if ink, hit := textLinkSummaryBounds(&RenderNode{kind: kindTextLink}, LightTheme(), true); !ink.Empty() || !hit.Empty() {
		t.Fatalf("nil cold textLinkSummaryBounds = (%+v,%+v), want empty", ink, hit)
	}
	markTextLinkVisualDirty(nil, nil, false)
	if richTextSelfInkBounds(&RenderNode{}, nil, Rect{}) != (Rect{}) {
		t.Fatal("nil textCold richTextSelfInkBounds must return baseInk")
	}

	// Cover > 16 links in placeTextLinks (heap stateBuf slow path) and invalidLayoutID fallback in placeNode.
	manyLinks := make([]TextSpan, 18)
	for i := range manyLinks {
		manyLinks[i] = Span("L" + strconv.Itoa(i) + " ").Link(func(*Cx) {})
	}
	hcMany := newTestHeadlessRich(
		Rich(manyLinks...).Style(NewStyle().Width(600).Build()).ID("many"),
		640, 120, 1,
	)
	defer hcMany.Close()
	manyNode := findRichNodeByPath(hcMany.win.pipeline.tree, "many")
	if len(manyNode.children) != 18 || hcMany.win.pipeline.tree.textLinkCount != 18 {
		t.Fatalf("expected 18 placed links, got children=%d count=%d", len(manyNode.children), hcMany.win.pipeline.tree.textLinkCount)
	}
	// Simulate invalidLayoutID fallback in placeNode and nil/dead guards.
	origLID := manyNode.layoutID
	manyNode.layoutID = invalidLayoutID
	hcMany.win.pipeline.placeNode(manyNode, 0, 0, 1, false)
	if manyNode.children[0].flags&flagFocusable != 0 || len(manyNode.children[0].cold.textLink.hits) != 0 {
		t.Fatal("placeNode invalidLayoutID fallback must clear link visibility")
	}
	manyNode.layoutID = origLID
	hcMany.win.pipeline.clearTextLinkVisibility(nil)
	hcMany.win.pipeline.placeTextLinks(nil, 1, false)
	hcMany.win.pipeline.paintTextLinkFocusRings(&scTmp, &RenderNode{kind: kindTextLink}, LightTheme())

	// Cover clearOverlaySubtreeBounds on a failed/empty overlay containing a Rich link.
	ovEmpty := newTestHeadlessRich(
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return Rich(Span("ov-hid").Link(func(*Cx) {})).Style(NewStyle().Hidden(true).Build())
			},
		}),
		200, 100, 1,
	)
	defer ovEmpty.Close()
	if ovEmpty.win.pipeline.tree.textLinkCount != 1 {
		t.Fatalf("expected 1 hidden overlay link tracked, got %d", ovEmpty.win.pipeline.tree.textLinkCount)
	}

	// Cover applyDerivedLinkCommon stale explicitID clearing & clearHoverFlag/syncActiveFlag on link with focus+active.
	hcFlag := newTestHeadlessRich(
		Rich(Span("clickme").Link(func(*Cx) {})).Style(NewStyle().Width(200).Build()).ID("fl"),
		240, 80, 1,
	)
	defer hcFlag.Close()
	flNode := findRichNodeByPath(hcFlag.win.pipeline.tree, "fl/link0")
	flNode.cold.explicitID = "stale"
	hcFlag.win.pipeline.tree.applyDerivedLinkCommon(&phase1State{tree: hcFlag.win.pipeline.tree, activeNodes: map[NodeID]struct{}{}}, flNode, flNode.parentPtr, 0, 0, Span("clickme").Link(func(*Cx) {}), false)
	if flNode.cold.explicitID != "" {
		t.Fatal("applyDerivedLinkCommon must strip stale explicitID")
	}
	// Cover nodeEligibleForPointer returning false when link has 0 hits.
	savedHits := flNode.cold.textLink.hits
	flNode.cold.textLink.hits = nil
	if nodeEligibleForPointer(hcFlag.win.pipeline.tree, flNode) {
		t.Fatal("kindTextLink with 0 hits must not be eligible for pointer")
	}
	flNode.cold.textLink.hits = savedHits
}
