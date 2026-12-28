package core

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func quadsOverlappingNode(sc *scene.Scene, box Rect, extraBottom float32) []scene.Quad {
	var out []scene.Quad
	for _, quad := range sc.Quads {
		if quad.Bounds.W <= 0 || quad.Bounds.H <= 0 || (quad.Fill.A <= 0 && quad.BorderWidth <= 0) {
			continue
		}
		if quad.Bounds.X+quad.Bounds.W <= box.X-1 || quad.Bounds.X >= box.X+box.Width+1 {
			continue
		}
		if quad.Bounds.Y+quad.Bounds.H <= box.Y-1 || quad.Bounds.Y >= box.Y+box.Height+extraBottom {
			continue
		}
		out = append(out, quad)
	}
	return out
}

func findCaretQuadInBox(sc *scene.Scene, box Rect) (scene.Quad, bool) {
	for _, quad := range quadsOverlappingNode(sc, box, 2) {
		if approxF32(quad.Bounds.W, 1, 1e-3) && quad.Bounds.H > 4 {
			return quad, true
		}
	}
	return scene.Quad{}, false
}

func rasterGlyphAlphaSum(fs *text.FontSystem, glyph text.Glyph) int {
	mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{
		Face:  glyph.Face,
		Glyph: glyph.ID,
		Size:  glyph.Size,
	})
	if !ok || mask == nil {
		return 0
	}
	total := 0
	for _, alpha := range mask.Pix {
		total += int(alpha)
	}
	return total
}

func TestTextLayoutEnvSigRichPrivateEditableAndOverlayDirty(t *testing.T) {
	t.Run("unsubscribed_text_rich_private_editable_and_bold_relayout_with_zero_renders", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.SetTheme(LightTheme())

		singleFilled := NewTextFieldState("Editable hello")
		singleEmpty := NewTextFieldState("")
		multiFilled := NewTextFieldState("Line one\nLine two wraps cleanly")
		multiEmpty := NewTextFieldState("")

		builds := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  480,
			Height: 760,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					builds++
				}
				baseRow := NewStyle().Row().AlignItems(Baseline).Gap(8).Build()
				return Div().Style(NewStyle().Column().Gap(6).Padding(8).Build()).Children(
					Text("Hello world").ID("plain-txt").Style(NewStyle().FontSize(16).Build()),
					Text("").ID("empty-lh-txt").Style(NewStyle().FontSize(16).LineHeight(1.5).Build()),
					Text("").ID("empty-auto-txt").Style(NewStyle().FontSize(16).Build()),
					Text("Private underlined").ID("priv-ul-txt").Private().Style(
						NewStyle().FontSize(16).Underline(UnderlineSolid).Build(),
					),
					Rich(
						Span("Base ").Underline(UnderlineSolid),
						Span("Big ").FontSize(22).Strikethrough(),
						Span("Tiny ").FontSize(1),
						Span("Link").Href("https://example.com").Underline(UnderlineSolid),
					).ID("rich-txt").Private().Style(NewStyle().FontSize(16).Build()),
					Div().Style(baseRow).Children(
						Text("Lbl").Style(NewStyle().FontSize(16).Build()),
						EditableText(EditableTextSpec{
							State: singleFilled,
						}).ID("edit-single").Style(NewStyle().FontSize(16).Width(160).Build()),
					),
					EditableText(EditableTextSpec{
						State:       singleEmpty,
						Placeholder: "Type here",
					}).ID("edit-single-empty").Style(NewStyle().FontSize(16).Width(160).Build()),
					EditableText(EditableTextSpec{
						State:      multiFilled,
						LineLimits: MultiLine(2, 4),
					}).ID("edit-multi").Style(NewStyle().FontSize(16).Width(160).Build()),
					EditableText(EditableTextSpec{
						State:       multiEmpty,
						LineLimits:  MultiLine(2, 4),
						Placeholder: "Multi placeholder",
					}).ID("edit-multi-empty").Style(NewStyle().FontSize(16).Width(160).Build()),
				)
			}),
		})
		t.Cleanup(hc.Close)

		// Focus empty single-line editable to exercise focused empty caret logicalLineHeight.
		root := hc.win.pipeline.tree.rootNode()
		editSingleEmptyNode := findNodeByID(root, "edit-single-empty")
		hc.Focus(uint64(editSingleEmptyNode.id))
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial VerifyIncremental: %v", err)
		}

		root = hc.win.pipeline.tree.rootNode()
		plainNode := findNodeByID(root, "plain-txt")
		emptyLHNode := findNodeByID(root, "empty-lh-txt")
		emptyAutoNode := findNodeByID(root, "empty-auto-txt")
		privNode := findNodeByID(root, "priv-ul-txt")
		richNode := findNodeByID(root, "rich-txt")
		editSingleNode := findNodeByID(root, "edit-single")
		editMultiNode := findNodeByID(root, "edit-multi")
		editMultiEmptyNode := findNodeByID(root, "edit-multi-empty")

		buildsBefore := builds
		plainH1 := plainNode.bounds.Height
		emptyLHH1 := emptyLHNode.bounds.Height
		emptyAutoH1 := emptyAutoNode.bounds.Height
		privInk1 := privNode.bounds.Height
		richInk1 := richTextSelfInkBounds(richNode, richNode.cold.text, Rect{})
		editSingleH1 := editSingleNode.bounds.Height
		editMultiH1 := editMultiNode.bounds.Height

		// Capture scale=1.0 scene geometry (D3612 anti-false-green checks).
		scene1 := hc.win.pipeline.render.presentedScene()
		caretSingle1, ok := findCaretQuadInBox(scene1, editSingleEmptyNode.bounds)
		if !ok {
			t.Fatalf("scale=1.0 missing focused empty single-line caret quad in %+v", editSingleEmptyNode.bounds)
		}
		privQuads1 := quadsOverlappingNode(scene1, privNode.bounds, 6)
		if len(privQuads1) != 1 || !approxF32(privQuads1[0].Bounds.H, 16.0/14.0, 1e-3) {
			t.Fatalf("scale=1.0 priv-ul-txt underline quads = %+v, want single quad H=%.4f", privQuads1, 16.0/14.0)
		}
		privULY1 := privQuads1[0].Bounds.Y
		privMaskQuads1 := quadsOverlappingNode(scene1.Redacted(), privNode.bounds, 6)
		if len(privMaskQuads1) == 0 {
			t.Fatalf("scale=1.0 missing PrivateMask quad for priv-ul-txt in %+v", privNode.bounds)
		}
		privMaskH1 := privMaskQuads1[0].Bounds.H

		richQuads1 := quadsOverlappingNode(scene1, richNode.bounds, 6)
		richULCount1, richStrikeCount1, richGreekCount1 := 0, 0, 0
		for _, quad := range richQuads1 {
			switch {
			case approxF32(quad.Bounds.H, 16.0/14.0, 1e-3):
				richULCount1++
			case approxF32(quad.Bounds.H, 22.0/14.0, 1e-3):
				richStrikeCount1++
			case approxF32(quad.Bounds.H, 0.4, 1e-3):
				richGreekCount1++
			}
		}
		if richULCount1 < 2 || richStrikeCount1 < 1 || richGreekCount1 < 1 {
			t.Fatalf("scale=1.0 rich-txt quads mismatch (ul=%d strike=%d greek=%d): %+v",
				richULCount1, richStrikeCount1, richGreekCount1, richQuads1)
		}
		editBase1 := (&editableLeaf{pipeline: hc.win.pipeline, nodeID: editSingleNode.id}).Baselines(layout.Size[float32]{
			Width:  editSingleNode.bounds.Width,
			Height: editSingleNode.bounds.Height,
		})
		if !editBase1.HasFirst || !(editBase1.First > 0) {
			t.Fatalf("scale=1.0 editableLeaf.Baselines = %+v, want positive first baseline", editBase1)
		}

		// Focus empty multi-line editable as well before scaling.
		hc.Focus(uint64(editMultiEmptyNode.id))
		hc.Settle()
		caretMulti1, ok := findCaretQuadInBox(hc.win.pipeline.render.presentedScene(), editMultiEmptyNode.bounds)
		if !ok {
			t.Fatalf("scale=1.0 missing focused empty multi-line caret quad in %+v", editMultiEmptyNode.bounds)
		}

		// Raise TextScale to 2.0 without any component reading Cx.TextScale().
		p2 := defaultSystemPreferences()
		p2.TextScale = 2.0
		app.applySystemPreferences(p2, platform.MotionFull, true)

		// R-P2-3: pre-Frame Inspect must report FontSize from cached layout env, not live env.
		prePlainInspect, err := hc.Inspect("plain-txt")
		if err != nil || prePlainInspect.Text == nil || !approxF32(prePlainInspect.Text.FontSize, 16, 1e-4) {
			t.Fatalf("pre-Frame plain Inspect = %+v err=%v, want cached FontSize=16", prePlainInspect.Text, err)
		}
		preEditInspect, err := hc.Inspect("edit-single")
		if err != nil || preEditInspect.Text == nil || !approxF32(preEditInspect.Text.FontSize, 16, 1e-4) {
			t.Fatalf("pre-Frame editable Inspect = %+v err=%v, want cached FontSize=16", preEditInspect.Text, err)
		}

		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("scale=2.0 VerifyIncremental: %v", err)
		}
		if builds != buildsBefore {
			t.Fatalf("component re-rendered on TextScale change without Cx.TextScale(): before=%d after=%d", buildsBefore, builds)
		}
		if plainNode.cold.text.lastEnv.effectiveTextScale != 2.0 {
			t.Fatalf("plain lastEnv.effectiveTextScale = %v, want 2.0", plainNode.cold.text.lastEnv.effectiveTextScale)
		}
		if !(plainNode.bounds.Height > plainH1*1.5) {
			t.Fatalf("plain height did not scale: before=%v after=%v", plainH1, plainNode.bounds.Height)
		}
		if !(emptyLHNode.bounds.Height >= emptyLHH1*1.9) {
			t.Fatalf("empty explicit-lh height did not scale: before=%v after=%v", emptyLHH1, emptyLHNode.bounds.Height)
		}
		if !(emptyAutoNode.bounds.Height > emptyAutoH1*1.5) {
			t.Fatalf("empty auto-lh height did not scale: before=%v after=%v", emptyAutoH1, emptyAutoNode.bounds.Height)
		}
		if !(privNode.bounds.Height > privInk1*1.5) {
			t.Fatalf("private underlined height did not scale: before=%v after=%v", privInk1, privNode.bounds.Height)
		}
		richInk2 := richTextSelfInkBounds(richNode, richNode.cold.text, Rect{})
		if !(richInk2.Height > richInk1.Height*1.5) {
			t.Fatalf("richTextSelfInkBounds did not scale: before=%+v after=%+v", richInk1, richInk2)
		}
		if !(editSingleNode.bounds.Height > editSingleH1*1.5) {
			t.Fatalf("single-line editable height did not scale: before=%v after=%v", editSingleH1, editSingleNode.bounds.Height)
		}
		if !(editMultiNode.bounds.Height > editMultiH1*1.5) {
			t.Fatalf("multi-line editable height did not scale: before=%v after=%v", editMultiH1, editMultiNode.bounds.Height)
		}
		if editMultiEmptyNode.cold.editable.placeholderPara == nil || editMultiEmptyNode.cold.editable.placeholderKey.env.effectiveTextScale != 2.0 {
			t.Fatalf("placeholder layout did not pick up scale=2.0: key=%+v", editMultiEmptyNode.cold.editable.placeholderKey)
		}

		// Verify scale=2.0 scene geometry for underline, PrivateMask, rich decorations, greeking, caret, and baselines.
		scene2 := hc.win.pipeline.render.presentedScene()
		privQuads2 := quadsOverlappingNode(scene2, privNode.bounds, 10)
		if len(privQuads2) != 1 || !approxF32(privQuads2[0].Bounds.H, 32.0/14.0, 1e-3) {
			t.Fatalf("scale=2.0 priv-ul-txt underline quads = %+v, want single quad H=%.4f", privQuads2, 32.0/14.0)
		}
		if !(privQuads2[0].Bounds.Y > privULY1+4) {
			t.Fatalf("scale=2.0 priv-ul-txt underline Y did not shift down: before=%v after=%v", privULY1, privQuads2[0].Bounds.Y)
		}
		privMaskQuads2 := quadsOverlappingNode(scene2.Redacted(), privNode.bounds, 10)
		if len(privMaskQuads2) == 0 || !(privMaskQuads2[0].Bounds.H > privMaskH1*1.5) {
			t.Fatalf("scale=2.0 PrivateMask height did not scale: before=%v after=%+v", privMaskH1, privMaskQuads2)
		}
		richQuads2 := quadsOverlappingNode(scene2, richNode.bounds, 10)
		richULCount2, richStrikeCount2, richGreekCount2 := 0, 0, 0
		for _, quad := range richQuads2 {
			switch {
			case approxF32(quad.Bounds.H, 32.0/14.0, 1e-3):
				richULCount2++
			case approxF32(quad.Bounds.H, 44.0/14.0, 1e-3):
				richStrikeCount2++
			case quad.Bounds.H < 0.9:
				richGreekCount2++
			}
		}
		if richULCount2 < 2 || richStrikeCount2 < 1 || richGreekCount2 != 0 {
			t.Fatalf("scale=2.0 rich-txt quads mismatch (ul=%d strike=%d greek=%d): %+v",
				richULCount2, richStrikeCount2, richGreekCount2, richQuads2)
		}
		foundUngreekedTinyGlyph := false
		for _, glyph := range scene2.Glyphs {
			if approxF32(glyph.Key.Size, 2.0, 1e-3) {
				foundUngreekedTinyGlyph = true
				break
			}
		}
		if !foundUngreekedTinyGlyph {
			t.Fatal("scale=2.0 expected un-greeked Size=2.0 glyphs for Tiny span")
		}
		caretMulti2, ok := findCaretQuadInBox(scene2, editMultiEmptyNode.bounds)
		if !ok || !(caretMulti2.Bounds.H > caretMulti1.Bounds.H*1.5) {
			t.Fatalf("scale=2.0 empty multi-line caret height did not scale: before=%+v after=%+v ok=%v", caretMulti1, caretMulti2, ok)
		}
		wantMultiLineH := editMultiEmptyNode.cold.editable.logicalLineHeight(hc.win.fonts, 1, false, textLayoutEnvSig{effectiveTextScale: 2.0})
		if !approxF32(caretMulti2.Bounds.H, wantMultiLineH, 1e-3) {
			t.Fatalf("scale=2.0 empty multi-line caret H=%v, want %v", caretMulti2.Bounds.H, wantMultiLineH)
		}
		editBase2 := (&editableLeaf{pipeline: hc.win.pipeline, nodeID: editSingleNode.id}).Baselines(layout.Size[float32]{
			Width:  editSingleNode.bounds.Width,
			Height: editSingleNode.bounds.Height,
		})
		if !editBase2.HasFirst || !(editBase2.First > editBase1.First*1.5) {
			t.Fatalf("scale=2.0 editableLeaf.Baselines did not scale: before=%+v after=%+v", editBase1, editBase2)
		}
		hc.Focus(uint64(editSingleEmptyNode.id))
		hc.Settle()
		caretSingle2, ok := findCaretQuadInBox(hc.win.pipeline.render.presentedScene(), editSingleEmptyNode.bounds)
		if !ok || !(caretSingle2.Bounds.H > caretSingle1.Bounds.H*1.5) {
			t.Fatalf("scale=2.0 empty single-line caret height did not scale: before=%+v after=%+v ok=%v", caretSingle1, caretSingle2, ok)
		}
		wantSingleLineH := editSingleEmptyNode.cold.editable.logicalLineHeight(hc.win.fonts, 1, false, textLayoutEnvSig{effectiveTextScale: 2.0})
		if !approxF32(caretSingle2.Bounds.H, wantSingleLineH, 1e-3) {
			t.Fatalf("scale=2.0 empty single-line caret H=%v, want %v", caretSingle2.Bounds.H, wantSingleLineH)
		}

		// InspectNode reports effective scaled font size for Text and EditableText.
		plainInspect, err := hc.Inspect("plain-txt")
		if err != nil || plainInspect.Text == nil || !approxF32(plainInspect.Text.FontSize, 32, 1e-4) {
			t.Fatalf("plain InspectNode = %+v err=%v, want FontSize=32", plainInspect.Text, err)
		}
		editInspect, err := hc.Inspect("edit-single")
		if err != nil || editInspect.Text == nil || !approxF32(editInspect.Text.FontSize, 32, 1e-4) {
			t.Fatalf("editable InspectNode = %+v err=%v, want FontSize=32", editInspect.Text, err)
		}

		// Direct unit checks for fonts==nil logicalLineHeight and para==nil inspect fallbacks.
		env2 := textLayoutEnvSig{effectiveTextScale: 2.0}
		ecZero := &editableCold{fontSize: 16}
		if lh := ecZero.logicalLineHeight(nil, 1, false, env2); !approxF32(lh, 32, 1e-4) {
			t.Fatalf("fonts==nil logicalLineHeight = %v, want 32", lh)
		}
		ecLH := &editableCold{fontSize: 16, lineHeight: 1.5}
		fbEdit := buildInspectEditableText(nil, ecLH, env2)
		if !approxF32(fbEdit.FontSize, 32, 1e-4) || !approxF32(fbEdit.LineHeight, 48, 1e-4) {
			t.Fatalf("buildInspectEditableText fallback = %+v, want FontSize=32 LineHeight=48", fbEdit)
		}
		fbText := buildInspectText(&textCold{content: "x", fontSize: 16, lineHeight: 1.5}, env2)
		if !approxF32(fbText.FontSize, 32, 1e-4) || !approxF32(fbText.LineHeight, 48, 1e-4) {
			t.Fatalf("buildInspectText fallback = %+v, want FontSize=32 LineHeight=48", fbText)
		}

		// Toggle BoldText with zero component builds.
		regPlainGlyph := plainNode.cold.text.para.Lines[0].Glyphs[0]
		regEditGlyph := editSingleNode.cold.editable.para.Lines[0].Glyphs[0]
		regPlainAlpha := rasterGlyphAlphaSum(hc.win.fonts, regPlainGlyph)
		pBold := p2
		pBold.BoldText = true
		app.applySystemPreferences(pBold, platform.MotionFull, true)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("boldText=true VerifyIncremental: %v", err)
		}
		if builds != buildsBefore {
			t.Fatalf("BoldText change triggered unexpected build: before=%d after=%d", buildsBefore, builds)
		}
		if !plainNode.cold.text.lastEnv.boldText || !editSingleNode.cold.editable.resolvedSig.env.boldText {
			t.Fatalf("BoldText env not propagated: text=%+v edit=%+v",
				plainNode.cold.text.lastEnv, editSingleNode.cold.editable.resolvedSig.env)
		}
		if !plainNode.cold.text.buildTextStyle(1, false, plainNode.cold.text.lastEnv).BoldText {
			t.Fatal("textCold.buildTextStyle did not propagate BoldText=true")
		}
		if !editSingleNode.cold.editable.buildTextStyle(1, false, editSingleNode.cold.editable.resolvedSig.env).BoldText {
			t.Fatal("editableCold.buildTextStyle did not propagate BoldText=true")
		}
		boldPlainGlyph := plainNode.cold.text.para.Lines[0].Glyphs[0]
		boldEditGlyph := editSingleNode.cold.editable.para.Lines[0].Glyphs[0]
		if boldPlainGlyph.Face == regPlainGlyph.Face || boldEditGlyph.Face == regEditGlyph.Face {
			t.Fatalf("BoldText=true did not switch glyph Face: plain %d->%d edit %d->%d",
				regPlainGlyph.Face, boldPlainGlyph.Face, regEditGlyph.Face, boldEditGlyph.Face)
		}
		boldPlainAlpha := rasterGlyphAlphaSum(hc.win.fonts, boldPlainGlyph)
		if !(boldPlainAlpha > regPlainAlpha) {
			t.Fatalf("BoldText=true did not increase glyph ink weight: regular=%d bold=%d", regPlainAlpha, boldPlainAlpha)
		}
		foundBoldFaceInScene := false
		for _, glyph := range hc.win.pipeline.render.presentedScene().Glyphs {
			if glyph.Key.Face == boldPlainGlyph.Face {
				foundBoldFaceInScene = true
				break
			}
		}
		if !foundBoldFaceInScene {
			t.Fatalf("BoldText=true face %d missing from hc.Scene().Glyphs", boldPlainGlyph.Face)
		}
	})

	t.Run("layoutCached_preserves_all_existing_keys_under_same_env", func(t *testing.T) {
		fonts, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatalf("NewFontSystem: %v", err)
		}
		tc := &textCold{content: "Alpha beta gamma delta", fontSize: 16}
		env1 := textLayoutEnvSig{effectiveTextScale: 1.25, boldText: false, fontLangGen: 1}

		p0 := tc.layoutCached(fonts, textWidthDefinite, 200, 200, 1, true, false, false, env1)
		if p0 == nil {
			t.Fatal("layoutCached returned nil paragraph")
		}
		if pHit := tc.layoutCached(fonts, textWidthDefinite, 200, 200, 1, true, false, false, env1); pHit != p0 {
			t.Fatal("identical args should hit layoutCached")
		}
		if pW := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env1); pW == p0 {
			t.Fatal("width change under same env falsely hit layoutCached")
		}
		pBase := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env1)
		if pWrap := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, false, false, false, env1); pWrap == pBase {
			t.Fatal("wrap change under same env falsely hit layoutCached")
		}
		pBase = tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env1)
		if pBreak := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, true, false, env1); pBreak == pBase {
			t.Fatal("breakWords change under same env falsely hit layoutCached")
		}
		pBase = tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env1)
		if pRTL := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, true, env1); pRTL == pBase {
			t.Fatal("rtl change under same env falsely hit layoutCached")
		}
		pBase = tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env1)
		env2 := env1
		env2.boldText = true
		if pEnv := tc.layoutCached(fonts, textWidthDefinite, 80, 80, 1, true, false, false, env2); pEnv == pBase {
			t.Fatal("env change falsely hit layoutCached")
		}
	})

	t.Run("textScaleFixed_toggle_and_overlay_inherited_style_diff", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.SetTheme(LightTheme())
		p2 := defaultSystemPreferences()
		p2.TextScale = 2.0
		app.applySystemPreferences(p2, platform.MotionFull, false)

		fixed := NewState(true)
		editSt := NewTextFieldState("Fixed edit")
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				isFixed := fixed.Get(cx)
				pos := Point{X: 10, Y: 10}
				return Div().Style(NewStyle().FontSize(16).TextScaleFixed(isFixed).Build()).Children(
					Text("Fixed text").ID("fixed-txt"),
					EditableText(EditableTextSpec{State: editSt}).ID("fixed-edit").Style(NewStyle().Width(140).Build()),
					Overlay(OverlaySpec{
						Position: &pos,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(180).Height(80).Build()).Children(
								Text("Overlay inherited").ID("ov-fixed-txt"),
							)
						},
					}),
				)
			}),
		})
		t.Cleanup(hc.Close)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial fixed VerifyIncremental: %v", err)
		}

		root := hc.win.pipeline.tree.rootNode()
		fixedTxt := findNodeByID(root, "fixed-txt")
		fixedEdit := findNodeByID(root, "fixed-edit")
		ovTxt := findNodeByID(root, "ov-fixed-txt")
		if !fixedTxt.cold.text.textScaleFixed || fixedTxt.cold.text.lastEnv.effectiveTextScale != 1.0 {
			t.Fatalf("fixed text scaled unexpectedly: fixed=%v env=%+v", fixedTxt.cold.text.textScaleFixed, fixedTxt.cold.text.lastEnv)
		}
		if !fixedEdit.cold.editable.textScaleFixed || fixedEdit.cold.editable.resolvedSig.env.effectiveTextScale != 1.0 {
			t.Fatalf("fixed editable scaled unexpectedly: fixed=%v env=%+v", fixedEdit.cold.editable.textScaleFixed, fixedEdit.cold.editable.resolvedSig.env)
		}
		if !ovTxt.cold.text.textScaleFixed || ovTxt.cold.text.lastEnv.effectiveTextScale != 1.0 {
			t.Fatalf("overlay fixed text scaled unexpectedly: fixed=%v env=%+v", ovTxt.cold.text.textScaleFixed, ovTxt.cold.text.lastEnv)
		}

		// Toggle TextScaleFixed(true -> false): invalidates via metricsChanged + diffInheritedStyleCtx.
		fixed.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("unfixed VerifyIncremental: %v", err)
		}
		if fixedTxt.cold.text.textScaleFixed || fixedTxt.cold.text.lastEnv.effectiveTextScale != 2.0 {
			t.Fatalf("unfixed text did not scale: fixed=%v env=%+v", fixedTxt.cold.text.textScaleFixed, fixedTxt.cold.text.lastEnv)
		}
		if fixedEdit.cold.editable.textScaleFixed || fixedEdit.cold.editable.resolvedSig.env.effectiveTextScale != 2.0 {
			t.Fatalf("unfixed editable did not scale: fixed=%v env=%+v", fixedEdit.cold.editable.textScaleFixed, fixedEdit.cold.editable.resolvedSig.env)
		}
		if ovTxt.cold.text.textScaleFixed || ovTxt.cold.text.lastEnv.effectiveTextScale != 2.0 {
			t.Fatalf("overlay unfixed text did not scale via diffInheritedStyleCtx: fixed=%v env=%+v", ovTxt.cold.text.textScaleFixed, ovTxt.cold.text.lastEnv)
		}
	})

	t.Run("startup_text_scale_baseline_no_second_clamp_and_rebind_nil_invalidates", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.SetTheme(LightTheme())

		plat := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{
				TextScale:          4.0,
				HasFullKeyboard:    true,
				FullKeyboardAccess: true,
			},
			startupScale: 0.5, // layoutTextScale = 4.0 / 0.5 = 8.0 (must NOT be clamped back to 4.0)
		}
		app.attachPlatform(plat)

		builds := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					builds++
				}
				return Text("Baseline").ID("base-txt").Style(NewStyle().FontSize(10).Build())
			}),
		})
		t.Cleanup(hc.Close)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("baseline VerifyIncremental: %v", err)
		}
		baseNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "base-txt")
		if !approxF32(baseNode.cold.text.lastEnv.effectiveTextScale, 8.0, 1e-4) {
			t.Fatalf("layoutTextScale = %v, want 8.0 (no second clamp)", baseNode.cold.text.lastEnv.effectiveTextScale)
		}
		if info, err := hc.Inspect("base-txt"); err != nil || !approxF32(info.Text.FontSize, 80, 1e-4) {
			t.Fatalf("InspectNode FontSize = %+v err=%v, want 80", info.Text, err)
		}

		// Rebinding to nil resets startupTextScale to 1.0 and invalidates live text with 0 builds.
		buildsBefore := builds
		app.attachPlatform(nil)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("rebind nil VerifyIncremental: %v", err)
		}
		if builds != buildsBefore {
			t.Fatalf("rebind nil triggered rebuild: before=%d after=%d", buildsBefore, builds)
		}
		if !approxF32(baseNode.cold.text.lastEnv.effectiveTextScale, 4.0, 1e-4) {
			t.Fatalf("after attachPlatform(nil) layoutTextScale = %v, want 4.0", baseNode.cold.text.lastEnv.effectiveTextScale)
		}
	})

	t.Run("active_overlay_richtext_faultclose_rollback_hidden_overlay_and_pure_div_zero_wake", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.SetTheme(LightTheme())

		// 1. Active fixed-box Overlay with RichText + hidden active Overlay (must NOT set ovDirtySemantics).
		ovBuilds := 0
		ovEditSt := NewTextFieldState("Overlay input")
		missingAnchorRef := NewRef()
		hcOv := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  420,
			Height: 320,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					ovBuilds++
				}
				pos1 := Point{X: 20, Y: 20}
				pos2 := Point{X: 40, Y: 40}
				pos3 := Point{X: 60, Y: 60}
				return Div().Children(
					Overlay(OverlaySpec{
						Position: &pos1,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(220).Height(120).Column().Build()).Children(
								Rich(
									Span("Ov ").FontSize(14),
									Span("Link").FontSize(18).Href("https://example.com").Underline(UnderlineSolid),
								).ID("ov-rich").Style(NewStyle().FontSize(14).Build()),
								EditableText(EditableTextSpec{State: ovEditSt}).ID("ov-edit").Style(NewStyle().FontSize(14).Width(160).Build()),
								Div().ID("nested-inactive-ov-wrap").Child(
									Overlay(OverlaySpec{
										AnchorRef: missingAnchorRef,
										Content: func(*Cx) Element {
											return Text("Nested inactive ov text")
										},
									}),
								),
							)
						},
					}),
					Div().ID("hidden-ov-wrap").Child(
						Overlay(OverlaySpec{
							Position: &pos2,
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(120).Height(60).Build()).Children(
									Text("Hidden ov text").ID("hidden-ov-txt"),
								)
							},
						}),
					),
					Div().ID("inactive-ov-wrap").Style(NewStyle().Hidden(true).Build()).Child(
						Overlay(OverlaySpec{
							Position: &pos3,
							Content: func(*Cx) Element {
								return Text("Inactive ov text")
							},
						}),
					),
				)
			}),
		})
		t.Cleanup(hcOv.Close)
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatalf("overlay initial VerifyIncremental: %v", err)
		}

		// 2. Pure-Div window on the same App: must get 0 wakes and 0 renders on TextScale/BoldText change.
		divBuilds := 0
		divWakes := 0
		hcDiv := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					divBuilds++
				}
				return Div().ID("pure-div").Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		t.Cleanup(hcDiv.Close)
		wakeFn := func() { divWakes++ }
		hcDiv.win.onNeedsFrame.Store(&wakeFn)
		divBuildsBefore := divBuilds
		ovBuildsBefore := ovBuilds

		// 3. Faulted modal Overlay with faultClose button child inside ovNode.children.
		hcFault := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("modal-fault-for-env-test") },
						func(_ error, _ func()) Element { return Div() },
					)
				},
			}),
		})
		t.Cleanup(hcFault.Close)
		faultOvNode := findOverlayHost(hcFault.win.pipeline.tree.rootNode())
		closeBtn := overlayFaultCloseChild(faultOvNode)
		if closeBtn == nil || !faultOvNode.overlayCold().faultActive {
			t.Fatal("expected faulted modal overlay with faultClose button")
		}
		var faultCloseTxt *RenderNode
		for _, ch := range closeBtn.children {
			if ch.kind == kindText {
				faultCloseTxt = ch
				break
			}
		}
		if faultCloseTxt == nil {
			t.Fatal("expected kindText child inside faultClose button")
		}

		// Mutate TextScale: verify hidden active overlay omits ovDirtySemantics BEFORE next frame,
		// pure-Div window receives 0 wakes, and active overlays + faultClose text re-layout cleanly.
		hiddenWrap := findNodeByID(hcOv.win.pipeline.tree.rootNode(), "hidden-ov-wrap")
		hiddenHost := findOverlayHost(hiddenWrap)
		if hiddenHost == nil || hiddenHost.overlayCold() == nil || hiddenHost.overlayCold().state != overlayActive {
			t.Fatal("expected active overlay host inside hidden-ov-wrap")
		}
		inactiveWrap := findNodeByID(hcOv.win.pipeline.tree.rootNode(), "inactive-ov-wrap")
		inactiveHost := findOverlayHost(inactiveWrap)
		if inactiveHost == nil || inactiveHost.overlayCold() == nil || inactiveHost.overlayCold().state == overlayActive {
			t.Fatal("expected inactive overlay host inside inactive-ov-wrap")
		}
		nestedInactiveWrap := findNodeByID(hcOv.win.pipeline.tree.rootNode(), "nested-inactive-ov-wrap")
		nestedInactiveHost := findOverlayHost(nestedInactiveWrap)
		if nestedInactiveHost == nil || nestedInactiveHost.overlayCold() == nil || nestedInactiveHost.overlayCold().state == overlayActive {
			t.Fatal("expected inactive nested overlay host inside active overlay")
		}
		hiddenHost.flags |= flagHidden

		pScale := defaultSystemPreferences()
		pScale.TextScale = 1.75
		app.applySystemPreferences(pScale, platform.MotionFull, true)

		hiddenTxt := findNodeByID(hiddenHost, "hidden-ov-txt")
		if hiddenTxt == nil || hiddenTxt.dirty&dirtySemantics != 0 {
			t.Fatalf("hidden active overlay child must not receive dirtySemantics: txt=%v", hiddenTxt)
		}
		if hiddenHost.overlayCold().ovDirty&ovDirtySemantics != 0 {
			t.Fatalf("hidden active overlay must not set ovDirtySemantics: dirty=%v", hiddenHost.overlayCold().ovDirty)
		}
		if hiddenHost.overlayCold().ovDirty&(ovDirtyLayout|ovDirtyPaint) == 0 {
			t.Fatalf("hidden active overlay should still mark layout/paint dirty: dirty=%v", hiddenHost.overlayCold().ovDirty)
		}
		if inactiveHost.overlayCold().ovDirty != 0 {
			t.Fatalf("inactive overlay must be skipped by invalidateTextLayoutForPreferencesDirty: dirty=%v", inactiveHost.overlayCold().ovDirty)
		}
		if nestedInactiveHost.overlayCold().ovDirty != 0 {
			t.Fatalf("nested inactive overlay inside active overlay must be skipped: dirty=%v", nestedInactiveHost.overlayCold().ovDirty)
		}
		hiddenHost.flags &^= flagHidden
		if divWakes != 0 || hcDiv.win.pipeline.render.visualStale {
			t.Fatalf("pure-Div window woke unexpectedly: wakes=%d visualStale=%v", divWakes, hcDiv.win.pipeline.render.visualStale)
		}

		hcOv.Frame()
		hcDiv.Frame()
		hcFault.Frame()
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatalf("hcOv VerifyIncremental after TextScale: %v", err)
		}
		if err := hcDiv.VerifyIncremental(); err != nil {
			t.Fatalf("hcDiv VerifyIncremental after TextScale: %v", err)
		}
		if err := hcFault.VerifyIncremental(); err != nil {
			t.Fatalf("hcFault VerifyIncremental after TextScale: %v", err)
		}
		if ovBuilds != ovBuildsBefore || divBuilds != divBuildsBefore {
			t.Fatalf("unexpected rebuilds: ov=%d->%d div=%d->%d", ovBuildsBefore, ovBuilds, divBuildsBefore, divBuilds)
		}
		ovRich := findNodeByID(hcOv.win.pipeline.tree.rootNode(), "ov-rich")
		ovEdit := findNodeByID(hcOv.win.pipeline.tree.rootNode(), "ov-edit")
		if !approxF32(ovRich.cold.text.lastEnv.effectiveTextScale, 1.75, 1e-4) {
			t.Fatalf("overlay RichText lastEnv = %+v, want 1.75", ovRich.cold.text.lastEnv)
		}
		if !approxF32(ovEdit.cold.editable.resolvedSig.env.effectiveTextScale, 1.75, 1e-4) {
			t.Fatalf("overlay EditableText env = %+v, want 1.75", ovEdit.cold.editable.resolvedSig.env)
		}
		if !approxF32(faultCloseTxt.cold.text.lastEnv.effectiveTextScale, 1.75, 1e-4) {
			t.Fatalf("faultClose button text lastEnv = %+v, want 1.75", faultCloseTxt.cold.text.lastEnv)
		}

		// 4. Overlay layout error rollback clears BOTH kindText.lastEnv and kindEditableText cache/resolvedSig.
		badGrid := NewState(false)
		badStyle := NewStyle().Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()
		okStyle := NewStyle().Column().Build()
		rollEditSt := NewTextFieldState("Rollback edit")
		hcRoll := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(cx *Cx) Element {
					st := okStyle
					if badGrid.Get(cx) {
						st = badStyle
					}
					return Div().Style(st).Children(
						Text("stable-ov-text").ID("roll-txt"),
						EditableText(EditableTextSpec{State: rollEditSt}).ID("roll-edit").Style(NewStyle().Width(120).Build()),
					)
				},
			}),
		})
		t.Cleanup(hcRoll.Close)
		rollRoot := hcRoll.win.pipeline.tree.rootNode()
		rollTxt := findNodeByID(rollRoot, "roll-txt")
		rollEdit := findNodeByID(rollRoot, "roll-edit")
		if rollTxt.cold.text.lastEnv.effectiveTextScale == 0 || !rollEdit.cold.editable.resolved {
			t.Fatalf("expected populated pre-rollback caches: txt=%+v editResolved=%v",
				rollTxt.cold.text.lastEnv, rollEdit.cold.editable.resolved)
		}
		sawClearedBeforePaint := false
		hcRoll.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n == rollTxt && !hcRoll.app.isVerifyReadOnly() {
				if n.cold.text.para == nil && n.cold.text.lastEnv == (textLayoutEnvSig{}) {
					sawClearedBeforePaint = true
				}
			}
		}
		badGrid.Set(true)
		hcRoll.Frame()
		hcRoll.win.pipeline.tree.beforePaintNode = nil
		if len(hcRoll.Errors()) == 0 {
			t.Fatal("expected overlay layoutErr when badGrid is enabled")
		}
		if !sawClearedBeforePaint {
			t.Fatal("expected clearOverlaySubtreeTextCache to clear kindText.para and lastEnv before paint")
		}
		if err := hcRoll.VerifyIncremental(); err != nil {
			t.Fatalf("rollback VerifyIncremental: %v", err)
		}
		// Heal overlay and confirm both Text and EditableText re-resolve cleanly at current TextScale.
		badGrid.Set(false)
		hcRoll.Frame()
		if err := hcRoll.VerifyIncremental(); err != nil {
			t.Fatalf("healed VerifyIncremental: %v", err)
		}
		if !approxF32(rollTxt.cold.text.lastEnv.effectiveTextScale, 1.75, 1e-4) || !rollEdit.cold.editable.resolved {
			t.Fatalf("healed overlay caches not restored: txt=%+v editResolved=%v",
				rollTxt.cold.text.lastEnv, rollEdit.cold.editable.resolved)
		}
		// Directly verify clearOverlaySubtreeTextCache clears both kindText.lastEnv and kindEditableText caches.
		hcRoll.win.pipeline.tree.editableNeedsResolve = false
		for _, ch := range overlayContentChildren(findOverlayHost(rollRoot)) {
			clearOverlaySubtreeTextCache(hcRoll.win.pipeline.tree, ch)
		}
		if rollTxt.cold.text.lastEnv != (textLayoutEnvSig{}) || rollTxt.cold.text.para != nil {
			t.Fatalf("clearOverlaySubtreeTextCache did not clear kindText: para=%v lastEnv=%+v",
				rollTxt.cold.text.para, rollTxt.cold.text.lastEnv)
		}
		ec := rollEdit.cold.editable
		if ec.para != nil || ec.blocks != nil || ec.resolved || ec.resolvedSig != (editableResolvedSig{}) {
			t.Fatalf("clearOverlaySubtreeTextCache did not clear kindEditableText: para=%v blocks=%v resolved=%v sig=%+v",
				ec.para, ec.blocks, ec.resolved, ec.resolvedSig)
		}
		if !hcRoll.win.pipeline.tree.editableNeedsResolve {
			t.Fatal("clearOverlaySubtreeTextCache did not set tree.editableNeedsResolve")
		}
		if math.IsNaN(float64(normalizeScale(float32(math.NaN())))) || normalizeScale(0) != 1 {
			t.Fatal("normalizeScale failed invalid input guard")
		}
	})

	t.Run("merge_seams_empty_multiline_caret_clip_dblclick_preferredX_and_click_env", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		app.SetTheme(LightTheme())

		emptyScaleSt := NewTextFieldState("")
		emptyFixedSt := NewTextFieldState("")
		clickSt := NewTextFieldState("alpha beta")
		prefScaleSt := NewTextFieldState("0123456789\nab\n0123456789")
		prefFixedSt := NewTextFieldState("0123456789\nab\n0123456789")

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  420,
			Height: 420,
			Scale:  1,
			Root: Div().Style(NewStyle().Column().Gap(8).Padding(8).Build()).Children(
				EditableText(EditableTextSpec{
					State:      emptyScaleSt,
					LineLimits: MultiLine(2, 4),
				}).ID("ed-empty-scale").Style(NewStyle().FontSize(16).Padding(6).Width(180).Height(56).Build()),
				EditableText(EditableTextSpec{
					State:      emptyFixedSt,
					LineLimits: MultiLine(2, 4),
				}).ID("ed-empty-fixed").Style(NewStyle().FontSize(16).TextScaleFixed(true).Padding(6).Width(180).Height(56).Build()),
				EditableText(EditableTextSpec{
					State:      clickSt,
					LineLimits: SingleLine(),
				}).ID("ed-dblclick").Style(NewStyle().FontSize(16).Width(200).Height(32).Build()),
				EditableText(EditableTextSpec{
					State:      prefScaleSt,
					LineLimits: MultiLine(2, 4),
				}).ID("ed-pref-scale").Style(NewStyle().FontSize(16).Width(200).Height(96).Build()),
				EditableText(EditableTextSpec{
					State:      prefFixedSt,
					LineLimits: MultiLine(2, 4),
				}).ID("ed-pref-fixed").Style(NewStyle().FontSize(16).TextScaleFixed(true).Width(200).Height(96).Build()),
			),
		})
		t.Cleanup(hc.Close)

		root := hc.win.pipeline.tree.rootNode()
		emptyScaleNode := findNodeByID(root, "ed-empty-scale")
		emptyFixedNode := findNodeByID(root, "ed-empty-fixed")
		clickNode := findNodeByID(root, "ed-dblclick")
		prefScaleNode := findNodeByID(root, "ed-pref-scale")
		prefFixedNode := findNodeByID(root, "ed-pref-fixed")

		// 1. DoubleClickInterval=800ms editable double-click (700ms double / 900ms single).
		prefs := defaultSystemPreferences()
		prefs.DoubleClickInterval = 800 * time.Millisecond
		app.applySystemPreferences(prefs, platform.MotionFull, true)
		hc.Frame()

		clickPoint := func(node *RenderNode, dx, dy float32) Point {
			winBounds, ok := nodeWindowBounds(hc.win.pipeline.tree, node)
			if !ok {
				t.Fatalf("missing window bounds for %v", node.id)
			}
			return Point{X: winBounds.X + dx, Y: winBounds.Y + dy}
		}
		sendClick := func(pos Point) {
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.Settle()
		}

		wordPos := clickPoint(clickNode, 18, 12)
		sendClick(wordPos)
		hc.Advance(700 * time.Millisecond)
		sendClick(wordPos)
		if got := clickSt.PeekSelection().Range(); got.Start != 0 || got.End != 5 {
			t.Fatalf("700ms gap under 800ms DoubleClickInterval sel=%+v, want [0,5] ('alpha')", got)
		}
		clickSt.SetSelection(CollapsedSelection(0))
		hc.Advance(time.Second)
		sendClick(wordPos)
		hc.Advance(900 * time.Millisecond)
		sendClick(wordPos)
		if got := clickSt.PeekSelection(); !got.Collapsed() {
			t.Fatalf("900ms gap under 800ms DoubleClickInterval unexpectedly double-clicked: sel=%+v", got)
		}

		// 2. Establish preferredX on both unfixed & TextScaleFixed multiline editables, then change TextScale -> Oracle 0-mismatch.
		hc.Focus(uint64(prefScaleNode.id))
		prefScaleSt.SetSelection(CollapsedSelection(8))
		hc.Settle()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		hc.Settle()
		hc.Focus(uint64(prefFixedNode.id))
		prefFixedSt.SetSelection(CollapsedSelection(8))
		hc.Settle()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		hc.Settle()
		if !prefScaleNode.editableCold().preferredX.valid || !prefFixedNode.editableCold().preferredX.valid {
			t.Fatalf("expected valid preferredX before scale change: scale=%+v fixed=%+v",
				prefScaleNode.editableCold().preferredX, prefFixedNode.editableCold().preferredX)
		}

		// Click wordPos right before TextScale change so editableClickLayoutIdentity.env mismatch is tested.
		hc.Advance(time.Second)
		sendClick(wordPos)

		prefs.TextScale = 2.0
		app.applySystemPreferences(prefs, platform.MotionFull, true)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("TextScaleFixed + preferredX TextScale=2.0 VerifyIncremental: %v", err)
		}
		if prefScaleNode.editableCold().preferredX.valid {
			t.Fatalf("TextScale change must invalidate unfixed preferredX, got %+v", prefScaleNode.editableCold().preferredX)
		}
		if !prefFixedNode.editableCold().preferredX.valid {
			t.Fatalf("TextScaleFixed(true) must preserve preferredX across TextScale change, got %+v", prefFixedNode.editableCold().preferredX)
		}
		// Clicking within 100ms after TextScale change must NOT trigger double-click because layout.env changed.
		hc.Advance(100 * time.Millisecond)
		sendClick(clickPoint(clickNode, 18, 12))
		if got := clickSt.PeekSelection(); !got.Collapsed() {
			t.Fatalf("TextScale change failed to invalidate editableClickLayoutIdentity: sel=%+v", got)
		}

		// 3. Empty scrolled focused multiline editable caret Y/clip + TextScale vs TextScaleFixed caret H.
		hc.Focus(uint64(emptyScaleNode.id))
		hc.Settle()
		unfixedCaret, ok := findCaretQuadInBox(hc.win.pipeline.render.presentedScene(), emptyScaleNode.bounds)
		if !ok {
			t.Fatalf("missing focused empty multiline caret at TextScale=2.0 in %+v", emptyScaleNode.bounds)
		}
		padBox, _, pad := editablePaddingAndContentRect(emptyScaleNode)
		if !approxF32(unfixedCaret.Bounds.Y, padBox.Y+pad[0], 1e-3) {
			t.Fatalf("empty multiline caret Y=%v, want padBox.Y+padTop=%v", unfixedCaret.Bounds.Y, padBox.Y+pad[0])
		}
		// Paint empty multiline caret scrolled completely past viewTopY -> must clip cleanly.
		var clipScene scene.Scene
		clipScene.Reset(420, 420, scene.Color{})
		hc.win.pipeline.paintEditableMultiLine(
			&clipScene,
			emptyScaleNode.editableCold(),
			padBox,
			Rect{X: padBox.X + pad[3], Y: padBox.Y + pad[0], Width: padBox.Width - pad[1] - pad[3], Height: padBox.Height - pad[0] - pad[2]},
			pad,
			unfixedCaret.Bounds.H+pad[0]+4,
			1,
			1,
			true,
		)
		if len(clipScene.Quads) != 0 {
			t.Fatalf("scrolled-out empty multiline caret should be clipped, got quads=%+v", clipScene.Quads)
		}

		hc.Focus(uint64(emptyFixedNode.id))
		hc.Settle()
		fixedCaret, ok := findCaretQuadInBox(hc.win.pipeline.render.presentedScene(), emptyFixedNode.bounds)
		if !ok {
			t.Fatalf("missing focused TextScaleFixed empty multiline caret in %+v", emptyFixedNode.bounds)
		}
		if !(unfixedCaret.Bounds.H > fixedCaret.Bounds.H*1.5) {
			t.Fatalf("TextScaleFixed caret H=%v should stay unscaled vs unfixed caret H=%v", fixedCaret.Bounds.H, unfixedCaret.Bounds.H)
		}

		// 4. BoldText invalidates both preferredX and editableClickLayoutIdentity.
		hc.Focus(uint64(prefScaleNode.id))
		prefScaleSt.SetSelection(CollapsedSelection(8))
		hc.Settle()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		hc.Settle()
		if !prefScaleNode.editableCold().preferredX.valid {
			t.Fatal("expected valid preferredX before BoldText toggle")
		}
		hc.Advance(time.Second)
		sendClick(clickPoint(clickNode, 18, 12))

		prefs.BoldText = true
		app.applySystemPreferences(prefs, platform.MotionFull, true)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("BoldText=true VerifyIncremental: %v", err)
		}
		if prefScaleNode.editableCold().preferredX.valid || prefFixedNode.editableCold().preferredX.valid {
			t.Fatalf("BoldText=true must invalidate preferredX: scale=%+v fixed=%+v",
				prefScaleNode.editableCold().preferredX, prefFixedNode.editableCold().preferredX)
		}
		hc.Advance(100 * time.Millisecond)
		sendClick(clickPoint(clickNode, 18, 12))
		if got := clickSt.PeekSelection(); !got.Collapsed() {
			t.Fatalf("BoldText=true failed to invalidate editableClickLayoutIdentity: sel=%+v", got)
		}

		// 5. Unresolved editableCold fallback uses live pipeline textLayoutEnv in both click geom and preferredX.
		wantEnv := hc.win.pipeline.textLayoutEnv(clickNode.editableCold().textScaleFixed)
		clickNode.editableCold().resolved = false
		clickNode.editableCold().resolvedSig = editableResolvedSig{}
		_, _, unresolvedLayout := hc.win.input.editableClickGeom(hc.win.pipeline.tree, clickNode, clickSt)
		if unresolvedLayout.env != wantEnv {
			t.Fatalf("unresolved editableClickGeom env = %+v, want %+v", unresolvedLayout.env, wantEnv)
		}
		hc.Focus(uint64(prefScaleNode.id))
		prefScaleSt.SetSelection(CollapsedSelection(8))
		hc.Settle()
		prefScaleNode.editableCold().resolved = false
		prefScaleNode.editableCold().resolvedSig = editableResolvedSig{}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		wantPrefEnv := hc.win.pipeline.textLayoutEnv(prefScaleNode.editableCold().textScaleFixed)
		if !prefScaleNode.editableCold().preferredX.valid || prefScaleNode.editableCold().preferredX.env != wantPrefEnv {
			t.Fatalf("unresolved applyEditableSelectionMode preferredX = %+v, want valid with env=%+v",
				prefScaleNode.editableCold().preferredX, wantPrefEnv)
		}
	})
}
