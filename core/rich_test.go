package core

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func newTestHeadlessRich(t *testing.T, root Element, w, h, scale float32, opts ...testCoreOption) *headlessCore {
	t.Helper()
	allOpts := make([]testCoreOption, 0, len(opts)+2)
	allOpts = append(allOpts, withSize(w, h), withScale(scale))
	allOpts = append(allOpts, opts...)
	hc := newTestCore(t, root, allOpts...)
	assertLastVerifyClean(t, hc)
	return hc
}

func runRichFrame(t *testing.T, hc *headlessCore) {
	t.Helper()
	hc.win.pipeline.runFrame()
	assertLastVerifyClean(t, hc)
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
	hc := newTestHeadlessRich(t, root, 400, 120, 2)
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
	runRichFrame(t, hc)
	if rn.cold.text.rich.runsScratch[0].Lang != "zh-Hant" {
		t.Fatalf("Lang run not updated: got %q", rn.cold.text.rich.runsScratch[0].Lang)
	}
	if rn.cold.text.para == prevPara {
		t.Fatal("changing only Span.Lang must trigger metricsDirty and rebuild paragraph")
	}

	// 3. Ellipsis g.Run == len(spans) safety, 5-state underline priority, and explicit TextColor link priority.
	hostDashed := NewStyle().Width(520).Underline(UnderlineDashed).TextColor(RGB(0x222222)).Build()
	explicitLinkCol := RGB(0x9933cc)
	hoverLinkRef := NewRef()
	disabledHost := NewStyle().Width(520).TextColor(RGB(0x555555)).Build()
	hcUL := newTestHeadlessRich(t,
		Column(
			Rich(
				Span("inherit "),
				Span("none ").Underline(UnderlineNone),
				Span("dotted ").Underline(UnderlineDotted),
				Span("solid ").Underline(UnderlineSolid),
				Span("link-none ").Underline(UnderlineNone).Link(func(*Cx) {}),
				Span("link-col").TextColor(explicitLinkCol).Underline(UnderlineNone).Link(func(*Cx) {}),
			).Style(hostDashed).ID("ul-row").Ref(hoverLinkRef),
			Div().Disabled(true).Child(
				Rich(
					Span("disabled-link ").Underline(UnderlineNone).Link(func(*Cx) {}),
					Span("disabled-col").TextColor(explicitLinkCol).Underline(UnderlineNone).Link(func(*Cx) {}),
				).Style(disabledHost).ID("dis-row"),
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
		res[2].underline != UnderlineDotted || res[3].underline != UnderlineSolid ||
		res[4].underline != UnderlineNone || res[5].underline != UnderlineNone {
		t.Fatalf("unexpected resolved underline matrix: %+v", res)
	}

	// Verify hot link overrides explicit Underline(UnderlineNone) with UnderlineSolid.
	linkNode := findRichNodeByPath(hcUL.win.pipeline.tree, "ul-row/link0")
	linkColNode := findRichNodeByPath(hcUL.win.pipeline.tree, "ul-row/link1")
	if linkNode == nil || len(linkNode.cold.textLink.hits) == 0 || linkColNode == nil || len(linkColNode.cold.textLink.hits) == 0 {
		t.Fatal("expected ul-row/link0 and ul-row/link1 with non-empty hits")
	}
	colAccent, ulCold, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 4, false)
	if ulCold != UnderlineNone || colAccent != toSceneColor(ulNode.cold.text.rich.accentColor) {
		t.Fatalf("non-hot default link got col=%+v ul=%v, want accentColor and UnderlineNone", colAccent, ulCold)
	}
	hcUL.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: linkNode.cold.textLink.hits[0].Center()})
	runRichFrame(t, hcUL)
	colHot, ulHot, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 4, false)
	if ulHot != UnderlineSolid {
		t.Fatalf("hot link must force UnderlineSolid even with UnderlineNone, got %v", ulHot)
	}
	if colHot != toSceneColor(ulNode.cold.text.rich.linkHoverColor) {
		t.Fatalf("hot link color = %+v, want linkHoverColor %+v", colHot, ulNode.cold.text.rich.linkHoverColor)
	}

	// Verify color priority: disabled > explicit TextColor > hover > accent.
	wantExplicitCol := toSceneColor(explicitLinkCol.Resolve(hcUL.app.Theme()))
	colExpCold, ulExpCold, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 5, false)
	if colExpCold != wantExplicitCol || ulExpCold != UnderlineNone {
		t.Fatalf("non-hot explicit TextColor link got col=%+v ul=%v, want explicit %+v & UnderlineNone", colExpCold, ulExpCold, wantExplicitCol)
	}
	hcUL.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: linkColNode.cold.textLink.hits[0].Center()})
	runRichFrame(t, hcUL)
	colExpHot, ulExpHot, _ := resolveRichRunPaintStyle(ulNode, ulNode.cold.text, 5, false)
	if colExpHot != wantExplicitCol || ulExpHot != UnderlineSolid {
		t.Fatalf("hot explicit TextColor link must keep explicit color and force UnderlineSolid: got col=%+v ul=%v", colExpHot, ulExpHot)
	}

	// Disabled link drops back to host text color (beating explicit TextColor, hover, and accent) and never shows hot underline.
	disNode := findRichNodeByPath(hcUL.win.pipeline.tree, "dis-row")
	wantDisHost := toSceneColor(disNode.cold.text.color)
	colDis, ulDis, _ := resolveRichRunPaintStyle(disNode, disNode.cold.text, 0, true)
	colDisExp, ulDisExp, _ := resolveRichRunPaintStyle(disNode, disNode.cold.text, 1, true)
	if colDis != wantDisHost || ulDis != UnderlineNone || colDisExp != wantDisHost || ulDisExp != UnderlineNone {
		t.Fatalf("disabled link must drop to host color %+v and UnderlineNone: plain=(%+v,%v) explicit=(%+v,%v)",
			wantDisHost, colDis, ulDis, colDisExp, ulDisExp)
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

	hc := newTestHeadlessRich(t, root, 400, 200, 1)
	defer hc.Close()
	fonts := hc.win.pipeline.fonts
	rn := findRichNodeByPath(hc.win.pipeline.tree, "box-rich")
	if len(rn.cold.text.rich.resolved) != 3 || !rn.cold.text.rich.hasVisibleBox {
		t.Fatalf("expected initial resolved rich visuals with visible box on frame 1")
	}
	// Run one steady frame so PaintBindings short-circuit path would be armed.
	runRichFrame(t, hc)
	shapesBase := fonts.ShapeCalls()

	// Mutate box color/underline with PaddingX == 0 -> ShapeCalls == 0.
	bgState.Set(RGB(0xaaeeff))
	ulState.Set(UnderlineDotted)
	runRichFrame(t, hc)
	if got := fonts.ShapeCalls(); got != shapesBase {
		t.Fatalf("PaddingX==0 visual change shaped text: %d -> %d", shapesBase, got)
	}
	if got := rn.cold.text.rich.resolved[1].bgColor; got != RGB(0xaaeeff).Resolve(hc.app.Theme()) {
		t.Fatalf("PaintBindings rich node failed to materialize updated span bg: got %+v", got)
	}

	// Pure linksDirty transition (span becomes link without metric change) -> ShapeCalls == 0 and valid link hits.
	linkEnabled.Set(true)
	runRichFrame(t, hc)
	if got := fonts.ShapeCalls(); got != shapesBase {
		t.Fatalf("pure linksDirty shaped text: %d -> %d", shapesBase, got)
	}
	lk := findRichNodeByPath(hc.win.pipeline.tree, "box-rich/link0")
	if lk == nil || len(lk.cold.textLink.hits) == 0 || lk.flags&flagFocusable == 0 {
		t.Fatalf("linksDirty did not place link hits/focusable: %+v", lk)
	}

	// Mutating dynamic PaintBindings TextColor updates uncolored span color with ShapeCalls == 0.
	nextHostColor := RGB(0x557799)
	dynColor.Set(nextHostColor)
	runRichFrame(t, hc)
	if got := fonts.ShapeCalls(); got != shapesBase {
		t.Fatalf("PaintBindings TextColor update shaped text: %d -> %d", shapesBase, got)
	}
	wantDynCol := toSceneColor(nextHostColor.Resolve(hc.app.Theme()))
	if gotCol, _, _ := resolveRichRunPaintStyle(rn, rn.cold.text, 0, false); gotCol != wantDynCol {
		t.Fatalf("uncolored span did not inherit updated PaintBindings TextColor: got %+v want %+v", gotCol, wantDynCol)
	}
	sawDynGlyph := false
	for _, g := range hc.win.pipeline.render.presentedScene().Glyphs {
		if g.Color == wantDynCol {
			sawDynGlyph = true
			break
		}
	}
	if !sawDynGlyph {
		t.Fatalf("presented scene missing glyphs painted with updated PaintBindings TextColor %+v", wantDynCol)
	}

	// Dynamic theme switch (Light -> Dark) updates semantic colors with 0 extra layout/shape.
	semRoot := Func(func(cx *Cx) Element {
		return Rich(
			Span("token").Background(ColorSurface).Border(1, ColorBorder).TextColor(ColorAccent),
		).Style(NewStyle().Width(240).Build()).ID("theme-rich")
	})
	hcTheme := newTestHeadlessRich(t, semRoot, 300, 120, 1)
	defer hcTheme.Close()
	thNode := findRichNodeByPath(hcTheme.win.pipeline.tree, "theme-rich")
	lightBg := thNode.cold.text.rich.resolved[0].bgColor
	layoutsBefore := hcTheme.win.pipeline.counters.Layouts
	shapesBefore := hcTheme.win.pipeline.fonts.ShapeCalls()
	hcTheme.app.SetTheme(DarkTheme())
	runRichFrame(t, hcTheme)
	darkBg := thNode.cold.text.rich.resolved[0].bgColor
	if darkBg == lightBg {
		t.Fatalf("theme switch did not re-resolve span semantic bg: %+v", darkBg)
	}
	if hcTheme.win.pipeline.counters.Layouts != layoutsBefore || hcTheme.win.pipeline.fonts.ShapeCalls() != shapesBefore {
		t.Fatalf("theme switch triggered unexpected layout/shape: layouts %d->%d shapes %d->%d",
			layoutsBefore, hcTheme.win.pipeline.counters.Layouts, shapesBefore, hcTheme.win.pipeline.fonts.ShapeCalls())
	}

	// 2. PaddingX > 0 wrap across 3 lines + Bidi split + truncation -> AddBorderQuad open edges & AddQuad closed.
	hcWrap := newTestHeadlessRich(t,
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
		hcCap := newTestHeadlessRich(t,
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
		hcTrunc := newTestHeadlessRich(t,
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
	hcOrder := newTestHeadlessRich(t,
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
	hcLong := newTestHeadlessRich(t,
		Column(
			Div().Style(NewStyle().Width(200).Height(40).OverflowHidden().Build()).Child(
				Rich(
					Span(longText).Underline(UnderlineDashed).TextColor(RGB(0x112233)),
					Span("tail").Underline(UnderlineDotted).TextColor(RGB(0x334455)),
				).Style(NewStyle().Width(50000).Build()).ID("huge-ul"),
			),
			Rich(
				Span("e\u0301\u0327 a\u0300\u0302 שָׁלוֹם").Underline(UnderlineSolid).Strikethrough(),
			).Style(NewStyle().Width(300).Padding(16).Build()).ID("combining"),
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
	// Verify ellipsis does not receive underline quad extending across ellipsis glyph (P1-3 geometry proof).
	truncNode := findRichNodeByPath(hcLong.win.pipeline.tree, "trunc-ul")
	if !truncNode.cold.text.para.Truncated {
		t.Fatal("expected trunc-ul to be truncated")
	}
	var scTrunc scene.Scene
	scTrunc.Reset(400, 360, scene.Color{A: 1})
	hcLong.win.pipeline.paintTextNode(&scTrunc, truncNode, 1)
	truncLine := &truncNode.cold.text.para.Lines[0]
	truncContentX, truncContentY, truncAvailW := textContentBox(truncNode)
	truncOriginX, _, _, truncBaseY := richLineMetrics(truncNode.cold.text, truncLine, truncContentX, truncContentY, truncAvailW, 1)
	var contentMaxX, ellipsisMinX float32
	hasContentGlyph, hasEllipsisGlyph := false, false
	for _, g := range truncLine.Glyphs {
		gx0 := truncOriginX + g.X
		gx1 := gx0 + g.Advance
		if g.Cluster < truncLine.End {
			if !hasContentGlyph || max(gx0, gx1) > contentMaxX {
				contentMaxX = max(gx0, gx1)
				hasContentGlyph = true
			}
		} else {
			if !hasEllipsisGlyph || min(gx0, gx1) < ellipsisMinX {
				ellipsisMinX = min(gx0, gx1)
				hasEllipsisGlyph = true
			}
		}
	}
	if !hasContentGlyph || !hasEllipsisGlyph {
		t.Fatalf("expected both content and ellipsis glyphs on trunc-ul: content=%v ellipsis=%v", hasContentGlyph, hasEllipsisGlyph)
	}
	truncULCount := 0
	for _, q := range scTrunc.Quads {
		if q.Bounds.Y > truncBaseY && q.Bounds.W > 0 {
			truncULCount++
			if q.Bounds.X+q.Bounds.W > ellipsisMinX+1e-3 || q.Bounds.X+q.Bounds.W > contentMaxX+1e-3 {
				t.Fatalf("trunc-ul underline extended into ellipsis: quadRight=%v contentMaxX=%v ellipsisMinX=%v",
					q.Bounds.X+q.Bounds.W, contentMaxX, ellipsisMinX)
			}
		}
	}
	if truncULCount == 0 {
		t.Fatalf("expected at least one underline quad on trunc-ul, quads=%+v", scTrunc.Quads)
	}

	// Verify combining marks & RTL cluster envelope: underline and strikethrough quads cover full [minX, maxX].
	combNode := findRichNodeByPath(hcLong.win.pipeline.tree, "combining")
	var scComb scene.Scene
	scComb.Reset(400, 360, scene.Color{A: 1})
	hcLong.win.pipeline.paintTextNode(&scComb, combNode, 1)
	combLine := &combNode.cold.text.para.Lines[0]
	combContentX, combContentY, combAvailW := textContentBox(combNode)
	combOriginX, _, _, combBaseY := richLineMetrics(combNode.cold.text, combLine, combContentX, combContentY, combAvailW, 1)
	wantCombMinX, wantCombMaxX := glyphSliceSpanX(combLine.Glyphs, combOriginX, 1)
	sawCombUL, sawCombStrike := false, false
	for _, q := range scComb.Quads {
		leftDiff := math.Abs(float64(q.Bounds.X - wantCombMinX))
		rightDiff := math.Abs(float64((q.Bounds.X + q.Bounds.W) - wantCombMaxX))
		if q.Bounds.Y > combBaseY {
			sawCombUL = true
			if leftDiff > 1e-3 || rightDiff > 1e-3 {
				t.Fatalf("combining underline bounds [%v,%v] != cluster envelope [%v,%v]",
					q.Bounds.X, q.Bounds.X+q.Bounds.W, wantCombMinX, wantCombMaxX)
			}
		} else if q.Bounds.Y < combBaseY {
			sawCombStrike = true
			if leftDiff > 1e-3 || rightDiff > 1e-3 {
				t.Fatalf("combining strikethrough bounds [%v,%v] != cluster envelope [%v,%v]",
					q.Bounds.X, q.Bounds.X+q.Bounds.W, wantCombMinX, wantCombMaxX)
			}
		}
	}
	if !sawCombUL || !sawCombStrike {
		t.Fatalf("combining node missing underline or strikethrough quads: ul=%v strike=%v quads=%+v", sawCombUL, sawCombStrike, scComb.Quads)
	}

	// Direct unit verification of stripEllipsisGlyphs (head, tail, both, all, none) and glyphSliceSpanX negative offsets.
	if got := stripEllipsisGlyphs([]text.Glyph{{Cluster: 5}, {Cluster: 1}, {Cluster: 2}}, 5); len(got) != 2 || got[0].Cluster != 1 {
		t.Fatalf("stripEllipsisGlyphs head failed: %+v", got)
	}
	if got := stripEllipsisGlyphs([]text.Glyph{{Cluster: 1}, {Cluster: 2}, {Cluster: 5}}, 5); len(got) != 2 || got[1].Cluster != 2 {
		t.Fatalf("stripEllipsisGlyphs tail failed: %+v", got)
	}
	if got := stripEllipsisGlyphs([]text.Glyph{{Cluster: 5}, {Cluster: 1}, {Cluster: 5}}, 5); len(got) != 1 || got[0].Cluster != 1 {
		t.Fatalf("stripEllipsisGlyphs head+tail failed: %+v", got)
	}
	if got := stripEllipsisGlyphs([]text.Glyph{{Cluster: 5}, {Cluster: 6}}, 5); len(got) != 0 {
		t.Fatalf("stripEllipsisGlyphs all-ellipsis failed: %+v", got)
	}
	negMinX, negMaxX := glyphSliceSpanX([]text.Glyph{
		{X: 10, Advance: 6},
		{X: 12, Advance: -8}, // negative advance extends left to 4
		{X: 2, Advance: 0},   // negative-offset combining mark left of base
	}, 20, 1)
	if negMinX != 22 || negMaxX != 36 {
		t.Fatalf("glyphSliceSpanX negative offset = [%v,%v], want [22,36]", negMinX, negMaxX)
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
			runSecret := func(secret string) *scene.Scene {
				hc := newTestHeadlessRich(t, tc.build(secret, nil), 260, 120, tc.scale)
				defer hc.Close()
				if lk := findRichNodeByPath(hc.win.pipeline.tree, "priv-link/link0"); lk != nil {
					// Focus link via Tab and advance one extra frame so settled focusVisible paints the multi-rect focus ring.
					hc.win.sendKey(KeyEvent{Key: KeyTab})
					runRichFrame(t, hc)
					if hc.win.focus.nodeID != lk.id || !hc.win.focus.focusVisible {
						t.Fatalf("expected priv-link/link0 focused with focusVisible, got node=%d vis=%v", hc.win.focus.nodeID, hc.win.focus.focusVisible)
					}
					runRichFrame(t, hc)
					scCheck := hc.win.pipeline.render.presentedScene()
					if !scCheck.HasRedaction() {
						t.Fatal("expected Private Rich scene to have redaction")
					}
					focusCol := toSceneColor(hc.app.Theme().Focus.Resolve(hc.app.Theme()))
					var focusRingBounds []scene.Rect
					for _, q := range scCheck.Quads {
						if q.BorderColor == focusCol && q.BorderWidth > 0 {
							focusRingBounds = append(focusRingBounds, q.Bounds)
						}
					}
					if len(focusRingBounds) == 0 {
						t.Fatal("expected multi-rect link focus ring painted in original scene")
					}
					redCheck := scCheck.Redacted()
					for _, q := range redCheck.Quads {
						if q.BorderColor == focusCol && q.BorderWidth > 0 {
							t.Fatalf("private link focus ring leaked into Redacted scene: %+v", q)
						}
					}
					for _, rb := range focusRingBounds {
						covered := false
						for _, q := range redCheck.Quads {
							if q.Fill == (scene.Color{A: 1}) &&
								q.Bounds.X <= rb.X && q.Bounds.Y <= rb.Y &&
								q.Bounds.X+q.Bounds.W >= rb.X+rb.W &&
								q.Bounds.Y+q.Bounds.H >= rb.Y+rb.H {
								covered = true
								break
							}
						}
						if !covered {
							t.Fatalf("link focus ring %+v not covered by any first-class black mask quad in Redacted scene", rb)
						}
					}
				}
				sc := hc.win.pipeline.render.presentedScene()
				if !sc.HasRedaction() {
					t.Fatalf("%s: expected scene.HasRedaction() == true", tc.name)
				}
				return sc.Redacted()
			}
			// End-to-end pixel equivalence across all 6 modes and scale=2 overhang is verified
			// via dev.Headless.ScreenshotRedacted in dev/rich_privacy_test.go (ADR-128 Q3).
			redA := runSecret("S-ALPHA-9999-X")
			redB := runSecret("S-OMEGA-0000-X")
			if len(redA.Quads) == 0 || len(redB.Quads) == 0 {
				t.Fatalf("%s: expected materialized redaction quads, got %d / %d", tc.name, len(redA.Quads), len(redB.Quads))
			}
		})
	}
	// Scale=2 overhang Private Rich emits non-empty redaction covering the full node footprint.
	hcOver := newTestHeadlessRich(t,
		Div().Style(NewStyle().SizeFull().Background(RGB(0xffffff)).Padding(6).Build()).Child(
			Rich(Span("WWW-SECRET-WWW-ITALIC").Bold().Italic().TextColor(RGB(0xff00ff))).Private().Style(NewStyle().Width(120).Build()),
		),
		260, 120, 2,
	)
	defer hcOver.Close()
	if !hcOver.win.pipeline.render.presentedScene().HasRedaction() {
		t.Fatal("scale=2 overhang Private Rich must emit redaction")
	}

	// Off-screen clipped Private Rich must not emit ghost 2x2 redaction quads.
	hcOff := newTestHeadlessRich(t,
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
	hcDynPriv := newTestHeadlessRich(t,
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
	runRichFrame(t, hcDynPriv)
	if !hcDynPriv.win.pipeline.render.presentedScene().HasRedaction() {
		t.Fatal("toggling Private() on dynamic Rich must mark dirtyPaint and emit Redact quad")
	}

	// Mode A: Private Rich inside ErrorBoundary fallback is 0x0 redacted with zero glyphs, boxes, or links.
	hcModeA := newTestHeadlessRich(t,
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
	// Mode A redacted link must be absent from both SemanticTree and AccessibilityTree.
	if _, found := hcModeA.win.pipeline.tree.sem.tree.Find("fb-priv/link0"); found {
		t.Fatal("Mode A redacted link must not appear in SemanticTree")
	}
	hcModeA.win.pipeline.tree.sem.axEnabled = true
	hcModeA.win.pipeline.runSemanticsExportPhase(hcModeA.win.pipeline.tree.rootNode(), 240, 120, true)
	var walkAX func(*platform.AXNode)
	walkAX = func(ax *platform.AXNode) {
		if ax == nil {
			return
		}
		if ax.ID == "fb-priv/link0" || ax.Role == string(RoleLink) {
			t.Fatalf("Mode A redacted link leaked into AccessibilityTree: %+v", ax)
		}
		for _, ch := range ax.Children {
			walkAX(ch)
		}
	}
	walkAX(hcModeA.win.pipeline.tree.sem.axRoot)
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
			hc := newTestHeadlessRich(t, Column(children...), 400, 240, 1)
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

	hc := newTestHeadlessRich(t, root, 400, 160, 1)
	defer hc.Close()
	hc.app.OnError(func(err error) { reported = append(reported, err) })
	hc.app.RegisterActions(openAct)
	hc.app.On(openAct.Handle(func(*Cx) error { actFired++; return nil }))
	runRichFrame(t, hc)

	tree := hc.win.pipeline.tree
	if tree.textLinkCount != 3 {
		t.Fatalf("textLinkCount = %d, want 3", tree.textLinkCount)
	}
	// Click link 0 (onClick +1), link 1 (ActionCall), link 2 (Href defaultHrefClick -> ErrUnsupported).
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link0").cold.textLink.hits[0].Center())
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link1").cold.textLink.hits[0].Center())
	sendMouseClick(hc.win, findRichNodeByPath(tree, "mig/link2").cold.textLink.hits[0].Center())
	runRichFrame(t, hc)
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
	runRichFrame(t, hc)
	if tree.textLinkCount != 2 {
		t.Fatalf("after shrink textLinkCount = %d, want 2", tree.textLinkCount)
	}
	link0After := findRichNodeByPath(tree, "mig/link0")
	if link0After == nil || link0After.id != link0Before {
		t.Fatalf("expected GlobalKey link0 NodeID preserved across migration")
	}
	sendMouseClick(hc.win, link0After.cold.textLink.hits[0].Center())
	runRichFrame(t, hc)
	if clicks != 11 {
		t.Fatalf("swapped closure did not fire: clicks=%d want 11", clicks)
	}

	// Drop trailing link while staying Rich (hits trailing detach loop).
	mode.Set(2)
	runRichFrame(t, hc)
	if tree.textLinkCount != 1 {
		t.Fatalf("after dropping trailing link textLinkCount = %d, want 1", tree.textLinkCount)
	}
	// Remove last remaining link while staying Rich (hits len(nextChildren)==0 && len(oldChildren)>0).
	mode.Set(3)
	runRichFrame(t, hc)
	if tree.textLinkCount != 0 || len(findRichNodeByPath(tree, "mig").children) != 0 {
		t.Fatalf("clearing all links in Rich failed: count=%d", tree.textLinkCount)
	}
	// Switch Rich -> plain Text -> in-place plain Text update -> Rich(0 links).
	mode.Set(4)
	runRichFrame(t, hc)
	migNode := findRichNodeByPath(tree, "mig")
	if migNode.cold.text.rich != nil || len(migNode.children) != 0 {
		t.Fatal("Rich->Text must clear rich cold and detach all link children")
	}
	mode.Set(5)
	runRichFrame(t, hc)
	if migNode.cold.text.content != "plain updated" {
		t.Fatalf("plain Text in-place update failed: got %q", migNode.cold.text.content)
	}
	mode.Set(6)
	runRichFrame(t, hc)
	if migNode.cold.text.rich == nil || tree.textLinkCount != 1 {
		t.Fatalf("Text->Rich(linked) transition failed: count=%d", tree.textLinkCount)
	}
	mode.Set(7)
	runRichFrame(t, hc)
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

	hc := newTestHeadlessRich(t, root, 420, 260, 1)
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
	runRichFrame(t, hc)
	if lk.flags&flagHasHover == 0 || hc.win.pipeline.counters.Paints <= paints0 {
		t.Fatal("hovering kindTextLink must set flagHasHover and repaint parent")
	}
	paints1 := hc.win.pipeline.counters.Paints
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: p0})
	runRichFrame(t, hc)
	if lk.flags&flagHasActive == 0 || hc.win.pipeline.counters.Paints <= paints1 {
		t.Fatal("pressing kindTextLink must set flagHasActive and repaint parent")
	}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Buttons: PointerButtonsPrimary, Position: p1})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: p1})
	runRichFrame(t, hc)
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
	runRichFrame(t, hc)
	if clicks != 1 || lk.flags&(flagHasHover|flagHasActive) != 0 {
		t.Fatalf("drag-out release failed: clicks=%d flags=%#x", clicks, lk.flags)
	}

	// Hover and press dynamic-styled btn so non-link hover/active style dirty paths remain covered.
	btnNode := findRichNodeByPath(tree, "btn")
	sendMouseClick(hc.win, btnNode.bounds.Center())
	runRichFrame(t, hc)
	if btnClicks != 1 {
		t.Fatalf("btn click = %d, want 1", btnClicks)
	}
	btnClicks = 0

	// Shift link hit rects in-place (same piece count, moved X) to cover recordLinkSegmentHit in-place update.
	origHit0 := lk.cold.textLink.hits[0]
	prefixText.Set("longer intro ")
	runRichFrame(t, hc)
	if lk.cold.textLink.hits[0] == origHit0 {
		t.Fatal("expected shifted prefix to update link hit rect in place")
	}
	prefixText.Set("intro ")
	runRichFrame(t, hc)

	// 2. Keyboard activation contract (Q7=A): RoleLink activates on Enter ONLY; Space (incl. Repeat) does NOT activate and bubbles.
	// Clicking lk earlier gave it pointer focus (focusVisible=false); Shift+Tab or Tab around / reset focus to test Tab entry cleanly.
	hc.win.requestBlur()
	runRichFrame(t, hc)
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	runRichFrame(t, hc)
	if hc.win.focus.nodeID != lk.id || !hc.win.focus.focusVisible {
		t.Fatalf("expected Tab to focus wrap-rich/link0 with focusVisible, got %d (%v)", hc.win.focus.nodeID, hc.win.focus.focusVisible)
	}
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.win.sendKey(KeyEvent{Key: KeySpace, Repeat: true})
	runRichFrame(t, hc)
	if clicks != 1 || parentSpaces != 2 {
		t.Fatalf("KeySpace on kindTextLink must not activate and must bubble: clicks=%d parentSpaces=%d", clicks, parentSpaces)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	runRichFrame(t, hc)
	if clicks != 2 {
		t.Fatalf("KeyEnter on kindTextLink must activate: clicks=%d want 2", clicks)
	}

	// Control: normal focusable button DOES activate on KeySpace; explicit RoleLink does NOT.
	hc.win.sendKey(KeyEvent{Key: KeyTab}) // -> btn
	runRichFrame(t, hc)
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	runRichFrame(t, hc)
	if btnClicks != 1 {
		t.Fatalf("normal button must activate on KeySpace: btnClicks=%d", btnClicks)
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab}) // -> explicit-link
	runRichFrame(t, hc)
	spacesBefore := parentSpaces
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	runRichFrame(t, hc)
	if btnClicks != 1 || parentSpaces != spacesBefore+1 {
		t.Fatalf("explicit RoleLink must exclude KeySpace and bubble: btnClicks=%d spaces=%d", btnClicks, parentSpaces)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	runRichFrame(t, hc)
	if btnClicks != 101 {
		t.Fatalf("explicit RoleLink must activate on KeyEnter: btnClicks=%d", btnClicks)
	}

	// 3. MaxLines(1) truncation hides link in both main tree and active overlay + ADR-100 focus recovery.
	hc.win.requestFocusNode(lk.id)
	runRichFrame(t, hc)
	ovLk := findRichNodeByPath(tree, "ov-rich/link0")
	if ovLk == nil || len(ovLk.cold.textLink.hits) == 0 {
		t.Fatal("expected active overlay link hits")
	}
	sendMouseClick(hc.win, ovLk.cold.textLink.hits[0].Center())
	runRichFrame(t, hc)
	if ovClicks != 1 {
		t.Fatalf("overlay link click failed: %d", ovClicks)
	}
	// Focus wrap-rich/link0 again and narrow+MaxLines(1) so only "intro…" fits and link is fully truncated.
	hc.win.requestFocusNode(lk.id)
	runRichFrame(t, hc)
	wrapW.Set(38)
	maxLines.Set(1)
	runRichFrame(t, hc)
	if lk.flags&(flagCollapsed|flagHidden) != flagCollapsed|flagHidden || lk.flags&flagFocusable != 0 || len(lk.cold.textLink.hits) != 0 {
		t.Fatalf("fully truncated link must collapse and clear hits/focusable: flags=%#x hits=%d", lk.flags, len(lk.cold.textLink.hits))
	}
	if hc.win.focus.nodeID == lk.id {
		t.Fatal("truncated link must lose focus via ADR-100 recovery")
	}
	// Restore width and verify link recovers cleanly.
	wrapW.Set(180)
	maxLines.Set(0)
	runRichFrame(t, hc)
	if lk.flags&flagHidden != 0 || lk.flags&flagFocusable == 0 || len(lk.cold.textLink.hits) == 0 {
		t.Fatalf("untruncated link did not recover cleanly: flags=%#x hits=%d", lk.flags, len(lk.cold.textLink.hits))
	}

	// 4. OverflowRow collapse/expand + setSubtreeCollapsed protection on truncated link.
	rowW := NewState(float32(280))
	hcOvRow := newTestHeadlessRich(t,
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
	runRichFrame(t, hcOvRow)
	rowW.Set(280)
	runRichFrame(t, hcOvRow)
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
	ancClicks := 0
	behindClicks := 0
	reenterClicks := 0
	showSelfDestroy := NewState(true)

	hc := newTestHeadlessRich(t,
		Func(func(cx *Cx) Element {
			var selfDestroyEl Element
			if showSelfDestroy.Get(cx) {
				selfDestroyEl = Rich(
					Span("remove-me").Link(func(*Cx) {
						reenterClicks++
						showSelfDestroy.Set(false)
					}),
				).Style(NewStyle().Width(200).Height(24).Build()).ID("reenter-rich")
			} else {
				selfDestroyEl = Div().Style(NewStyle().Width(200).Height(24).Build())
			}
			return Column(
				Div().Style(NewStyle().Width(220).Height(40).Build()).Children(
					Div().OnClick(func(*Cx) { behindClicks++ }).Style(NewStyle().Width(200).Height(40).Build()),
					Rich(Span("ghost-link").Link(func(*Cx) { linkClicks++ })).
						Style(NewStyle().Width(200).Height(40).Opacity(0).Build()).ID("op0-rich"),
				),
				Div().Style(NewStyle().Width(220).Height(30).Opacity(0).Build()).Child(
					Rich(Span("anc-ghost-link").Link(func(*Cx) { ancClicks++ })).
						Style(NewStyle().Width(200).Height(30).Build()).ID("anc-op0-rich"),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Build(),
					Div().ID("btn-op0").Child(
						Rich(Span("hidden-by-opacity")).Private().Style(NewStyle().Opacity(0).Build()),
					),
				),
				selfDestroyEl,
			)
		}),
		260, 180, 1,
	)
	defer hc.Close()
	tree := hc.win.pipeline.tree
	lk := findRichNodeByPath(tree, "op0-rich/link0")
	ancLk := findRichNodeByPath(tree, "anc-op0-rich/link0")
	if lk == nil || len(lk.cold.textLink.hits) == 0 || ancLk == nil || len(ancLk.cold.textLink.hits) == 0 {
		t.Fatal("self and ancestor Opacity(0) rich links must retain hit geometry per core baseline")
	}
	// Hit-testable and focusable, matching core/hittest.go:99 and core/focus.go:88.
	if hit := hitTestTree(tree, lk.cold.textLink.hits[0].Center()); hit != lk {
		t.Fatalf("self Opacity(0) rich link must remain hit-testable, got %+v", hit)
	}
	if hit := hitTestTree(tree, ancLk.cold.textLink.hits[0].Center()); hit != ancLk {
		t.Fatalf("ancestor Opacity(0) rich link must remain hit-testable, got %+v", hit)
	}
	if !canReceiveFocus(tree, lk) || !canReceiveFocus(tree, ancLk) {
		t.Fatal("self and ancestor Opacity(0) rich links must remain focusable per core baseline")
	}
	sendMouseClick(hc.win, lk.cold.textLink.hits[0].Center())
	sendMouseClick(hc.win, ancLk.cold.textLink.hits[0].Center())
	runRichFrame(t, hc)
	if linkClicks != 1 || ancClicks != 1 || behindClicks != 0 {
		t.Fatalf("Opacity(0) rich link click/occlusion mismatch: self=%d anc=%d behind=%d", linkClicks, ancClicks, behindClicks)
	}
	// Self and ancestor Opacity(0) rich text must be excluded from SemanticTree and Button collectText.
	if _, found := tree.sem.tree.Find("op0-rich"); found {
		t.Fatal("Opacity(0) rich text must be excluded from SemanticTree")
	}
	if _, found := tree.sem.tree.Find("op0-rich/link0"); found {
		t.Fatal("Opacity(0) rich link must be excluded from SemanticTree")
	}
	if _, found := tree.sem.tree.Find("anc-op0-rich"); found {
		t.Fatal("ancestor Opacity(0) rich text must be excluded from SemanticTree")
	}
	if _, found := tree.sem.tree.Find("anc-op0-rich/link0"); found {
		t.Fatal("ancestor Opacity(0) rich link must be excluded from SemanticTree")
	}
	btnOp0, ok := tree.sem.tree.Find("btn-op0")
	if !ok || btnOp0.Label() != "" || btnOp0.Private() {
		t.Fatalf("Button(Rich.Opacity(0)) collectText must skip Opacity(0) Rich: ok=%v label=%q private=%v", ok, btnOp0.Label(), btnOp0.Private())
	}

	// Reentrant self-removal inside KeyEnter callback: link unmounts cleanly, zero dangling focus, Oracle green.
	reLk := findRichNodeByPath(tree, "reenter-rich/link0")
	if reLk == nil {
		t.Fatal("expected reenter-rich/link0")
	}
	reLkID := reLk.id
	hc.win.requestFocusNode(reLkID)
	runRichFrame(t, hc)
	if hc.win.focus.nodeID != reLkID {
		t.Fatalf("expected focus on reenter-rich/link0, got %d", hc.win.focus.nodeID)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	runRichFrame(t, hc)
	if reenterClicks != 1 {
		t.Fatalf("KeyEnter reentrant click = %d, want 1", reenterClicks)
	}
	if tree.arena.resolve(reLkID) != nil {
		t.Fatal("self-removed link NodeID must be dead after KeyEnter reentrant unmount")
	}
	if hc.win.focus.nodeID == reLkID {
		t.Fatal("dangling focus remained on self-removed link after KeyEnter")
	}
	// After removing reenter-rich, only Opacity(0) rich texts remain, so presented scene emits 0 glyphs.
	if len(hc.win.pipeline.render.presentedScene().Glyphs) != 0 {
		t.Fatal("Opacity(0) rich texts must skip painting glyphs")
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
	rangeMode := NewState(0) // 0: [2,4) Code; 1: [1,4) Code (Start changed); 2: [1,3) Code (End changed); 3: [1,3) Mark (Role changed)
	linkAlt := NewState("Open docs")
	linkHref := NewState("https://example.com/v1")

	root := Func(func(cx *Cx) Element {
		var rangeSpans []TextSpan
		switch rangeMode.Get(cx) {
		case 0:
			rangeSpans = []TextSpan{Span("ab"), Span("cd").SemanticRole(SpanRoleCode)}
		case 1:
			rangeSpans = []TextSpan{Span("a"), Span("bcd").SemanticRole(SpanRoleCode)}
		case 2:
			rangeSpans = []TextSpan{Span("a"), Span("bc").SemanticRole(SpanRoleCode), Span("d")}
		default:
			rangeSpans = []TextSpan{Span("a"), Span("bc").SemanticRole(SpanRoleMark), Span("d")}
		}
		return Column(
			Rich(
				Span("✓ ").AlternativeText("Read "),
				Span("•").AlternativeText("").SemanticRole(SpanRoleMark),
				Span("fmt.Println").SemanticRole(roleState.Get(cx)),
				Span(" "),
				Span("link").AlternativeText(linkAlt.Get(cx)).Href(linkHref.Get(cx)),
			).ID("sem-rich"),
			Rich(rangeSpans...).Style(NewStyle().Width(100).Height(20).Build()).ID("range-iso"),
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

	hc := newTestHeadlessRich(t, root, 400, 300, 1)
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
	runRichFrame(t, hc)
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

	// Independently mutating InlineSemanticSpan Start, End, and Role with constant Label="abcd"
	// must bump SemanticTree.Rev each time while keeping axHash strictly unchanged.
	for _, tc := range []struct {
		mode int
		want InlineSemanticSpan
		desc string
	}{
		{1, InlineSemanticSpan{Start: 1, End: 4, Role: SpanRoleCode}, "Start"},
		{2, InlineSemanticSpan{Start: 1, End: 3, Role: SpanRoleCode}, "End"},
		{3, InlineSemanticSpan{Start: 1, End: 3, Role: SpanRoleMark}, "Role"},
	} {
		rev0 := tree.sem.tree.Rev()
		ax0 := tree.sem.axHash
		rangeMode.Set(tc.mode)
		runRichFrame(t, hc)
		if tree.sem.tree.Rev() != rev0+1 {
			t.Fatalf("changing InlineSemanticSpan %s must bump SemanticTree.Rev: %d -> %d", tc.desc, rev0, tree.sem.tree.Rev())
		}
		if tree.sem.axHash != ax0 {
			t.Fatalf("changing InlineSemanticSpan %s must keep axHash unchanged: %d -> %d", tc.desc, ax0, tree.sem.axHash)
		}
		rnIso, _ := tree.sem.tree.Find("range-iso")
		if rnIso.Label() != "abcd" || rnIso.InlineSemanticCount() != 1 || rnIso.InlineSemantic(0) != tc.want {
			t.Fatalf("range-iso after %s change: label=%q span=%+v want %+v", tc.desc, rnIso.Label(), rnIso.InlineSemantic(0), tc.want)
		}
	}

	// Updating link AlternativeText and Href updates SemNode.Label and Value live.
	linkAlt.Set("Read v2")
	linkHref.Set("https://example.com/v2")
	runRichFrame(t, hc)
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
	hc := newTestCore(t,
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
		withSize(320, 200),
		withScale(1),
		withVerifyIncremental(true),
	)
	defer hc.Close()
	assertInFrameVerifyClean(t, hc)
	hc.win.sendWheel(WheelEvent{Position: Point{X: 60, Y: 35}, Delta: Point{Y: 15}})
	runRichFrame(t, hc)
	assertInFrameVerifyClean(t, hc)
	// Verify rectToWindowCoords edge cases.
	if r := rectToWindowCoords(nil, nil, Rect{Width: 10, Height: 10}); !r.Empty() {
		t.Fatalf("rectToWindowCoords(nil) = %+v, want empty", r)
	}
	// Close overlay to exercise inactive overlay skipping in walkLiveTextLinks.
	ovVisible.Set(false)
	runRichFrame(t, hc)
	assertInFrameVerifyClean(t, hc)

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
	if ink, hit := textLinkSummaryBounds(nil, 0, true, &RenderNode{kind: kindTextLink}, LightTheme()); !ink.Empty() || !hit.Empty() {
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
	hcMany := newTestHeadlessRich(t,
		Rich(manyLinks...).Style(NewStyle().Width(600).Build()).ID("many"),
		640, 120, 1,
		withVerifyIncremental(true),
	)
	defer hcMany.Close()
	assertInFrameVerifyClean(t, hcMany)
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
	hcMany.win.pipeline.paintTextLinkFocusRings(&scTmp, &RenderNode{kind: kindTextLink}, LightTheme(), nil)

	// Cover clearOverlaySubtreeBounds on a failed/empty overlay containing a Rich link.
	ovEmpty := newTestHeadlessRich(t,
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return Rich(Span("ov-hid").Link(func(*Cx) {})).Style(NewStyle().Hidden(true).Build())
			},
		}),
		200, 100, 1,
		withVerifyIncremental(true),
	)
	defer ovEmpty.Close()
	assertInFrameVerifyClean(t, ovEmpty)
	if ovEmpty.win.pipeline.tree.textLinkCount != 1 {
		t.Fatalf("expected 1 hidden overlay link tracked, got %d", ovEmpty.win.pipeline.tree.textLinkCount)
	}

	// Cover applyDerivedLinkCommon stale explicitID clearing & clearHoverFlag/syncActiveFlag on link with focus+active.
	hcFlag := newTestHeadlessRich(t,
		Rich(Span("clickme").Link(func(*Cx) {})).Style(NewStyle().Width(200).Build()).ID("fl"),
		240, 80, 1,
		withVerifyIncremental(true),
	)
	defer hcFlag.Close()
	assertInFrameVerifyClean(t, hcFlag)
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

// T02: TextSpan.Underline accepts UnderlineWavy (4) and sanitizes values > 4 to explicit UnderlineNone.
func TestRichWavyUnderlineSpanValidation(t *testing.T) {
	t.Parallel()
	if ul, set := Span("w").Underline(UnderlineWavy).underlineDecl(); !set || ul != UnderlineWavy {
		t.Fatalf("Underline(UnderlineWavy) decoded (%v, %v), want (UnderlineWavy, true)", ul, set)
	}
	for _, bad := range []UnderlineStyle{5, 7, 99} {
		if ul, set := Span("bad").Underline(bad).underlineDecl(); !set || ul != UnderlineNone {
			t.Fatalf("Underline(%d) decoded (%v, %v), want (UnderlineNone, true)", bad, ul, set)
		}
	}
	// Control: unset span returns set == false.
	if ul, set := Span("unset").underlineDecl(); set || ul != UnderlineNone {
		t.Fatalf("unset span decoded (%v, %v), want (UnderlineNone, false)", ul, set)
	}
}

// T03: Host inheritance, explicit span overrides, explicit None cancellation, and hot link forcing Solid.
func TestRichWavyUnderlinePriorityAndHotLink(t *testing.T) {
	t.Parallel()
	hostWavy := NewStyle().Width(520).Underline(UnderlineWavy).TextColor(RGB(0x222222)).Build()
	hc := newTestHeadlessRich(t,
		Column(
			Rich(
				Span("inherit "),
				Span("explicit-none ").Underline(UnderlineNone),
				Span("link-wavy").Underline(UnderlineWavy).Link(func(*Cx) {}),
			).Style(hostWavy).ID("wavy-host"),
			Rich(
				Span("only-none").Underline(UnderlineNone),
			).Style(hostWavy).ID("only-none"),
			Rich(
				Span("hot-link-only").Underline(UnderlineWavy).Link(func(*Cx) {}),
			).Style(NewStyle().Width(300).TextColor(RGB(0x222222)).Build()).ID("hot-link-row"),
		),
		560, 200, 1,
	)
	defer hc.Close()

	hostNode := findRichNodeByPath(hc.win.pipeline.tree, "wavy-host")
	res := hostNode.cold.text.rich.resolved
	if res[0].underline != UnderlineWavy || res[1].underline != UnderlineNone || res[2].underline != UnderlineWavy {
		t.Fatalf("unexpected resolved underline matrix: %+v", res)
	}

	// Control 1: explicit UnderlineNone cancels host UnderlineWavy (0 masks).
	hcNone := newTestHeadlessRich(t,
		Rich(Span("cancelled").Underline(UnderlineNone)).Style(hostWavy),
		300, 80, 1,
	)
	defer hcNone.Close()
	if len(hcNone.win.pipeline.render.presentedScene().Masks) != 0 {
		t.Fatalf("explicit UnderlineNone still drew %d wavy masks", len(hcNone.win.pipeline.render.presentedScene().Masks))
	}

	// Control 2: Link with UnderlineWavy draws wavy mask when cold, switches to Solid quad (0 masks) when hovered.
	hcLink := newTestHeadlessRich(t,
		Rich(Span("hover-link").Underline(UnderlineWavy).Link(func(*Cx) {})).
			Style(NewStyle().Width(240).TextColor(RGB(0x111111)).Build()).ID("lk"),
		300, 80, 1,
	)
	defer hcLink.Close()
	scCold := hcLink.win.pipeline.render.presentedScene()
	if len(scCold.Masks) == 0 || len(scCold.Quads) != 0 {
		t.Fatalf("cold wavy link: masks=%d quads=%d, want >0 masks and 0 quads", len(scCold.Masks), len(scCold.Quads))
	}
	lkNode := findRichNodeByPath(hcLink.win.pipeline.tree, "lk/link0")
	if lkNode == nil || len(lkNode.cold.textLink.hits) == 0 {
		t.Fatal("missing lk/link0 hits")
	}
	hcLink.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: lkNode.cold.textLink.hits[0].Center()})
	runRichFrame(t, hcLink)
	scHot := hcLink.win.pipeline.render.presentedScene()
	if len(scHot.Masks) != 0 || len(scHot.Quads) == 0 {
		t.Fatalf("hot wavy link must force UnderlineSolid: masks=%d quads=%d", len(scHot.Masks), len(scHot.Quads))
	}
}

// T16: Bidi text, combining diacritics, and ellipsis exclusion under UnderlineWavy.
func TestRichWavyUnderlineBidiCombiningAndEllipsis(t *testing.T) {
	t.Parallel()
	hcBidi := newTestHeadlessRich(t,
		Rich(
			Span("e\u0301\u0327 a\u0300\u0302 שָׁלוֹם hello").Underline(UnderlineWavy),
		).Style(NewStyle().Width(400).TextColor(RGB(0x111111)).Build()).ID("bidi"),
		440, 80, 1,
	)
	defer hcBidi.Close()
	bidiNode := findRichNodeByPath(hcBidi.win.pipeline.tree, "bidi")
	scBidi := hcBidi.win.pipeline.render.presentedScene()
	if len(scBidi.Masks) == 0 {
		t.Fatal("bidi/combining wavy emitted 0 masks")
	}
	// Verify wavy clip spans the full combining/bidi glyph cluster envelope.
	line := &bidiNode.cold.text.para.Lines[0]
	cx, _, availW := textContentBox(bidiNode)
	originX, _, _, _ := richLineMetrics(bidiNode.cold.text, line, cx, 0, availW, 1)
	wantMinX, wantMaxX := glyphSliceSpanX(line.Glyphs, originX, 1)
	clipMinX, clipMaxX := float32(math.Inf(1)), float32(math.Inf(-1))
	activeClip := scene.Rect{}
	for _, cmd := range scBidi.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			activeClip = scBidi.Clips[cmd.Start].Rect
		case scene.CmdMasks:
			clipMinX = min(clipMinX, activeClip.X)
			clipMaxX = max(clipMaxX, activeClip.X+activeClip.W)
		}
	}
	if clipMinX > float32(math.Ceil(float64(wantMinX)-0.5))+1 || clipMaxX < float32(math.Ceil(float64(wantMaxX)-0.5))-1 {
		t.Fatalf("bidi wavy clip [%v,%v] did not cover cluster envelope [%v,%v]", clipMinX, clipMaxX, wantMinX, wantMaxX)
	}

	// Control: truncated Rich with ellipsis must NOT draw wavy underline beneath ellipsis glyphs.
	hcEllip := newTestHeadlessRich(t,
		Rich(
			Span("truncated rich wavy underline with many words overflowing box").Underline(UnderlineWavy),
		).Style(NewStyle().Width(64).MaxLines(1).TextColor(RGB(0x111111)).Build()).ID("ellip"),
		120, 80, 1,
	)
	defer hcEllip.Close()
	ellipNode := findRichNodeByPath(hcEllip.win.pipeline.tree, "ellip")
	ellipLine := &ellipNode.cold.text.para.Lines[0]
	if !ellipNode.cold.text.para.Truncated {
		t.Fatal("expected ellip node to be truncated")
	}
	// Locate first ellipsis glyph X.
	ellipStartX := float32(math.Inf(1))
	hasEllip := false
	ecx, _, eAvailW := textContentBox(ellipNode)
	eOriginX, _, _, _ := richLineMetrics(ellipNode.cold.text, ellipLine, ecx, 0, eAvailW, 1)
	for _, g := range ellipLine.Glyphs {
		if g.Cluster >= ellipLine.End {
			ellipStartX = min(ellipStartX, eOriginX+g.X)
			hasEllip = true
		}
	}
	if !hasEllip {
		t.Fatal("expected ellipsis glyph in truncated rich line")
	}
	scEllip := hcEllip.win.pipeline.render.presentedScene()
	if len(scEllip.Masks) == 0 {
		t.Fatal("expected wavy masks under non-ellipsis prefix")
	}
	wavyRight := float32(math.Inf(-1))
	activeClip = scene.Rect{}
	for _, cmd := range scEllip.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			activeClip = scEllip.Clips[cmd.Start].Rect
		case scene.CmdMasks:
			wavyRight = max(wavyRight, activeClip.X+activeClip.W)
		}
	}
	if wavyRight > float32(math.Ceil(float64(ellipStartX)-0.5)) {
		t.Fatalf("wavy clip right edge %v extended under ellipsis starting at %v", wavyRight, ellipStartX)
	}
}

// T17: Adjacent same-size wavy spans keep continuous phase and share strip cache key;
// adjacent different-size wavy spans use distinct cache keys.
func TestRichWavyUnderlineAdjacentSpansPhaseAndKeys(t *testing.T) {
	t.Parallel()
	col := RGB(0xcc2222)
	hcSingle := newTestHeadlessRich(t,
		Rich(Span("Hello world").Underline(UnderlineWavy)).
			Style(NewStyle().Width(240).FontSize(14).TextColor(col).Build()),
		260, 60, 1,
	)
	defer hcSingle.Close()
	hcAdj := newTestHeadlessRich(t,
		Rich(
			Span("Hello ").Underline(UnderlineWavy),
			Span("world").Underline(UnderlineWavy),
		).Style(NewStyle().Width(240).FontSize(14).TextColor(col).Build()),
		260, 60, 1,
	)
	defer hcAdj.Close()

	scSingle := hcSingle.win.pipeline.render.presentedScene()
	scAdj := hcAdj.win.pipeline.render.presentedScene()
	if len(scSingle.Masks) == 0 || len(scAdj.Masks) < 2 {
		t.Fatalf("expected masks single=%d adj=%d", len(scSingle.Masks), len(scAdj.Masks))
	}
	if len(hcAdj.win.pipeline.paths.entries) != 1 {
		t.Fatalf("same-size adjacent wavy spans created %d cache entries, want 1", len(hcAdj.win.pipeline.paths.entries))
	}
	// Compare rendered wavy strip pixels across the entire scene (excluding glyph variations if kerning splits):
	// both spans share the exact same strip key and phase origin so their masks share identical Key values.
	wantKey := scSingle.Masks[0].Key
	for i, m := range scAdj.Masks {
		if m.Key != wantKey {
			t.Fatalf("adjacent same-size span mask[%d].Key = %#x, want shared key %#x", i, m.Key, wantKey)
		}
	}
	// Verify rendered images of single vs adjacent same-size spans match in the wavy band below baseline.
	imgSingle := renderSceneWavyTest(t, scSingle)
	imgAdj := renderSceneWavyTest(t, scAdj)
	wavyY0 := int(scSingle.Masks[0].Y)
	wavyY1 := wavyY0 + scSingle.Masks[0].Src.Rect.Dy()
	maxDiff := 0
	for y := wavyY0; y < min(wavyY1, imgSingle.Bounds().Dy()); y++ {
		for x := 0; x < imgSingle.Bounds().Dx(); x++ {
			a, b := imgSingle.RGBAAt(x, y), imgAdj.RGBAAt(x, y)
			for _, d := range [4]int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B), int(a.A) - int(b.A)} {
				if d < 0 {
					d = -d
				}
				if d > maxDiff {
					maxDiff = d
				}
			}
		}
	}
	if maxDiff > 1 {
		t.Fatalf("adjacent same-size wavy spans diverged from continuous span in wavy band: maxDiff=%d", maxDiff)
	}

	// Control: adjacent different-size wavy spans use distinct cache keys.
	hcDiff := newTestHeadlessRich(t,
		Rich(
			Span("Small ").FontSize(14).Underline(UnderlineWavy),
			Span("Large").FontSize(26).Underline(UnderlineWavy),
		).Style(NewStyle().Width(300).TextColor(col).Build()),
		320, 80, 1,
	)
	defer hcDiff.Close()
	if len(hcDiff.win.pipeline.paths.entries) != 2 {
		t.Fatalf("different-size adjacent wavy spans created %d cache entries, want 2", len(hcDiff.win.pipeline.paths.entries))
	}
	keys := map[uint64]bool{}
	for _, m := range hcDiff.win.pipeline.render.presentedScene().Masks {
		keys[m.Key] = true
	}
	if len(keys) < 2 {
		t.Fatalf("expected >= 2 distinct mask keys for 14px vs 26px spans, got %d", len(keys))
	}
}

// T21: Rich bidirectional toggle (host-inherited and span-level) updates inkBounds without relayout;
// spans overriding with explicit UnderlineNone do not trigger summary dirty on host toggle.
func TestRichWavyUnderlineSummaryDirtyToggle(t *testing.T) {
	t.Parallel()
	// Part A: host-inherited toggle Solid <-> Wavy.
	hostUL := NewState(UnderlineSolid)
	hcHost := newTestHeadlessRich(t,
		Rich(Span("inherit host wavy")).ID("host-rich").
			Style(NewStyle().Width(200).FontSize(14).Build()).
			Paint(PaintBindings{Style: func(fc FrameClock, ps *PaintStyleBuilder) {
				ps.Underline(hostUL.Get(fc))
			}}),
		260, 100, 1,
	)
	defer hcHost.Close()
	hn := findRichNodeByPath(hcHost.win.pipeline.tree, "host-rich")
	solidInk := hn.inkBounds
	paraBefore := hn.cold.text.para
	layoutsBefore := hcHost.win.pipeline.counters.Layouts

	hostUL.Set(UnderlineWavy)
	runRichFrame(t, hcHost)
	wavyInk := hn.inkBounds
	if wavyInk.Height <= solidInk.Height || wavyInk.Width <= solidInk.Width {
		t.Fatalf("host toggle Solid->Wavy did not expand inkBounds: solid=%+v wavy=%+v", solidInk, wavyInk)
	}
	if hcHost.win.pipeline.counters.Layouts != layoutsBefore || hn.cold.text.para != paraBefore {
		t.Fatalf("host toggle Solid->Wavy triggered relayout/reshape: layouts %d->%d", layoutsBefore, hcHost.win.pipeline.counters.Layouts)
	}

	hostUL.Set(UnderlineSolid)
	runRichFrame(t, hcHost)
	if hn.inkBounds != solidInk {
		t.Fatalf("host toggle Wavy->Solid did not retract inkBounds: got %+v, want %+v", hn.inkBounds, solidInk)
	}
	if hcHost.win.pipeline.counters.Layouts != layoutsBefore || hn.cold.text.para != paraBefore {
		t.Fatalf("host toggle Wavy->Solid triggered relayout/reshape")
	}

	// Part B: span-level toggle Solid <-> Wavy via Render.
	spanUL := NewState(UnderlineSolid)
	hcSpan := newTestHeadlessRich(t,
		Func(func(cx *Cx) Element {
			return Rich(Span("span toggle").Underline(spanUL.Get(cx))).ID("span-rich").
				Style(NewStyle().Width(200).FontSize(14).Build())
		}),
		260, 100, 1,
	)
	defer hcSpan.Close()
	sn := findRichNodeByPath(hcSpan.win.pipeline.tree, "span-rich")
	spanSolidInk := sn.inkBounds
	spanPara := sn.cold.text.para
	spanLayouts := hcSpan.win.pipeline.counters.Layouts

	spanUL.Set(UnderlineWavy)
	runRichFrame(t, hcSpan)
	if sn.inkBounds.Height <= spanSolidInk.Height || sn.inkBounds.Width <= spanSolidInk.Width {
		t.Fatalf("span toggle Solid->Wavy did not expand inkBounds: solid=%+v wavy=%+v", spanSolidInk, sn.inkBounds)
	}
	if hcSpan.win.pipeline.counters.Layouts != spanLayouts || sn.cold.text.para != spanPara {
		t.Fatalf("span toggle Solid->Wavy triggered relayout/reshape")
	}

	spanUL.Set(UnderlineSolid)
	runRichFrame(t, hcSpan)
	if sn.inkBounds != spanSolidInk {
		t.Fatalf("span toggle Wavy->Solid did not retract inkBounds: got %+v, want %+v", sn.inkBounds, spanSolidInk)
	}

	// Control: span with explicit UnderlineNone must not report summaryDirty when host switches Solid <-> Wavy.
	overrideUL := NewState(UnderlineSolid)
	hcOverride := newTestHeadlessRich(t,
		Rich(Span("override none").Underline(UnderlineNone)).ID("ov-rich").
			Style(NewStyle().Width(200).FontSize(14).Build()).
			Paint(PaintBindings{Style: func(fc FrameClock, ps *PaintStyleBuilder) {
				ps.Underline(overrideUL.Get(fc))
			}}),
		260, 100, 1,
	)
	defer hcOverride.Close()
	on := findRichNodeByPath(hcOverride.win.pipeline.tree, "ov-rich")
	ovInkBefore := on.inkBounds
	on.cold.text.underline = UnderlineWavy
	paintDirty, summaryDirty := syncRichVisualsFromStyle(on.cold.text, LightTheme())
	if paintDirty || summaryDirty {
		t.Fatalf("explicit UnderlineNone span unexpectedly marked dirty on host Wavy switch: paint=%v summary=%v", paintDirty, summaryDirty)
	}
	on.cold.text.underline = UnderlineSolid
	overrideUL.Set(UnderlineWavy)
	runRichFrame(t, hcOverride)
	if on.inkBounds != ovInkBefore {
		t.Fatalf("explicit UnderlineNone inkBounds changed on host Wavy switch: %+v -> %+v", ovInkBefore, on.inkBounds)
	}
}
