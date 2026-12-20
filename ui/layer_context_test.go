package ui

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// TestLayerContextDeferLayerASTGuard enforces the long-term invariant that every
// deferred layer enqueue in ui/ passes through (*builder).enqueueLayer (via
// deferLayer or deferFrameworkLayer), and that deferredLayer carries ctx/theme.
func TestLayerContextDeferLayerASTGuard(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fs := token.NewFileSet()
	layerEntryCalls := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fs, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			isEnqueue := file == "text_bind.go" && fn.Name.Name == "enqueueLayer"
			isDrop := file == "text_bind.go" && fn.Name.Name == "dropDeferredLayer"
			isWrapper := file == "text_bind.go" && (fn.Name.Name == "deferLayer" || fn.Name.Name == "deferFrameworkLayer")
			builders := incrementalBuilderNames(fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.AssignStmt:
					for _, lhs := range node.Lhs {
						if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "layers" && !isEnqueue && !isDrop {
							var buf bytes.Buffer
							_ = printer.Fprint(&buf, fs, node)
							t.Errorf("%s: direct .layers write outside enqueueLayer: %s", fs.Position(node.Pos()), buf.String())
						}
					}
				case *ast.CompositeLit:
					if id, ok := node.Type.(*ast.Ident); ok && id.Name == "builder" {
						for _, elt := range node.Elts {
							if kv, ok := elt.(*ast.KeyValueExpr); ok && kv.Key.(*ast.Ident).Name == "layers" {
								t.Errorf("%s: composite init of builder.layers outside enqueueLayer", fs.Position(node.Pos()))
							}
						}
					}
				case *ast.CallExpr:
					if isDrop {
						if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "append" {
							t.Errorf("%s: dropDeferredLayer must not call append", fs.Position(node.Pos()))
						}
					}
					if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
						if x, ok := sel.X.(*ast.Ident); ok && builders[x.Name] {
							switch sel.Sel.Name {
							case "deferLayer", "deferFrameworkLayer":
								layerEntryCalls++
							case "enqueueLayer":
								if !isWrapper {
									t.Errorf("%s: call enqueueLayer via deferLayer or deferFrameworkLayer", fs.Position(node.Pos()))
								}
							}
						}
					}
				}
				return true
			})
		}
	}
	if layerEntryCalls < 10 {
		t.Fatalf("layer enqueue call count = %d, want >= 10", layerEntryCalls)
	}
	dlType := reflect.TypeFor[deferredLayer]()
	for _, name := range []string{"ctx", "theme"} {
		if _, ok := dlType.FieldByName(name); !ok {
			t.Fatalf("deferredLayer missing %s field", name)
		}
	}
}

type layerProbeState struct {
	buildTheme   *Theme
	buildCtx     *buildContext
	toolbarState toolbarContext
}

type testLayerProbeEl struct {
	id, btnID, label string
	state            *layerProbeState
	nested           Element
}

func (*testLayerProbeEl) isElement() {}

func (p *testLayerProbeEl) lowerControl(b *builder, _ View, _ string, _ LayoutDirection, _ bool) *DivElement {
	if p.state != nil && (b.f == nil || !b.f.reference) {
		*p.state = layerProbeState{buildTheme: b.th, buildCtx: b.ctx, toolbarState: b.toolbarContext()}
	}
	box := Div().ID(p.id).Column().Padding(4).Child(Button(p.btnID, p.label), Text("probe-text").ID("txt"))
	if p.nested != nil {
		box.Child(p.nested)
	}
	return box
}

type testRegisterBoundaryChildEl struct {
	targetID  string
	baseColor Color
}

func (*testRegisterBoundaryChildEl) isElement() {}

func (e *testRegisterBoundaryChildEl) lowerControl(b *builder, _ View, _ string, _ LayoutDirection, _ bool) *DivElement {
	if target := b.f.byID.get(e.targetID); target != nil {
		if b.f.textColorLayers == nil {
			b.f.textColorLayers = make(map[*node]textColorLayer)
		}
		b.f.textColorLayers[target] = textColorLayer{base: e.baseColor, inherited: false}
	}
	return Div().ID("inner-probe").Width(10).Height(10)
}

func newTestLayerBuilder(t *testing.T) (*windowRuntime, *builder, *node) {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{System: false})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(nil, fonts)
	w := &windowRuntime{app: app, width: 640, height: 480, scale: 1, states: make(map[string]*elemState), views: make(map[View]*viewEntry), passSeq: 1}
	w.prepareLayout()
	ids := map[string]*node{}
	th := app.theme
	b := &builder{
		w: w, tree: w.tree, th: th, strings: app.resolvedStrings(), ctx: w.buildContextSet().root, fonts: fonts, scale: w.scale,
		f:   &frame{byID: nodeIndex{base: ids}, width: w.width, height: w.height, scale: w.scale, pass: w.passSeq, work: true},
		ids: ids, nodes: newNodeArena(nodeHint{}),
	}
	win := b.newNode(nodeBuild{kind: kindDiv, checked: -1, role: RoleWindow}, nil)
	b.slotOf(win)
	win.style.Column().AlignItems(Stretch).Background(th.Background)
	win.ts = textStyle{color: th.Text, size: th.FontSize, weight: Regular, family: th.FontFamily.id}
	return w, b, win
}

func newTestLayerAnchor(b *builder, win *node, id string, color Color, w float32) *node {
	anchor := b.newNode(nodeBuild{kind: kindDiv, id: id}, win)
	anchor.bounds = Rect{X: 10, Y: 10, Width: w, Height: 24}
	anchor.style.TextColor(color)
	anchor.ts = textStyle{color: color, size: b.th.FontSize, weight: Regular, family: b.th.FontFamily.id}
	win.children = append(win.children, anchor)
	return anchor
}

func layoutAndBuildTestLayers(t *testing.T, b *builder, win *node, children ...*node) {
	t.Helper()
	kids := make([]layout.NodeID, len(children))
	for i, c := range children {
		c.lid = b.layoutNode(c, toLayoutStyle(&c.style, c.ts.layoutDirection), nil)
		kids[i] = c.lid
	}
	winStyle := toLayoutStyle(&win.style, win.ts.layoutDirection)
	winStyle.Size = layout.Size[layout.Dimension]{Width: layout.Length(640), Height: layout.Length(480)}
	win.lid = b.layoutNode(win, winStyle, nil, kids...)
	if err := b.tree.Compute(win.lid, layout.Size[layout.AvailableSpace]{Width: layout.Definite(640), Height: layout.Definite(480)}, layout.Options{RoundingScale: 1}); err != nil {
		t.Fatal(err)
	}
	b.place(win, Point{}, 1, Rect{0, 0, 640, 480})
	if err := b.buildLayers(win, true); err != nil {
		t.Fatal(err)
	}
}

func TestLayerContextDeferLayerCaptureAndExplicitOverride(t *testing.T) {
	_, b, _ := newTestLayerBuilder(t)
	rootTh, customTh := b.th, DarkTheme()
	baseCtx := &buildContext{stringsVersion: 3, controlSize: 1}
	explicitCtx := &buildContext{stringsVersion: 3, controlSize: 2, formReadOnly: true}
	anchor := b.newNode(nodeBuild{kind: kindDiv, id: "anchor"}, nil)
	v := newView(func(*Cx) Element { return Div() })

	// Auto-capture ctx/theme and snapshot multi-level boundaries for deferLayer,
	// while deferFrameworkLayer skips b.fields cloning under the same boundaries.
	b.ctx, b.th = baseCtx, customTh
	b.pushBoundary(v, nil)
	b.pushBoundary(v, Div().ID("comp"))
	prevDyn := b.setDynamicLower(true)
	b.deferLayer(deferredLayer{el: Anchored(Text("auto")), anchor: anchor, owner: v, scope: "anchor"})
	b.deferFrameworkLayer(deferredLayer{el: Anchored(Text("fw")), anchor: anchor, owner: v, scope: "anchor"})
	b.setDynamicLower(prevDyn)
	b.popBoundary()
	b.popBoundary()

	if len(b.layers) != 2 {
		t.Fatalf("layers len = %d, want 2", len(b.layers))
	}
	if got := b.layers[0]; got.ctx != baseCtx || got.theme != customTh || len(got.boundaries) != 2 || !got.inDynamicLower {
		t.Fatalf("auto-capture mismatch: %+v", got)
	}
	if got := b.layers[1]; got.ctx != baseCtx || got.theme != customTh || got.boundaries != nil || got.inDynamicLower {
		t.Fatalf("framework layer unexpectedly cloned boundaries: %+v", got)
	}

	// Explicit ctx/theme are preserved; single-owner boundary skips slice clone.
	b.pushBoundary(v, nil)
	b.deferLayer(deferredLayer{
		el: Anchored(Text("explicit")), anchor: anchor, owner: v, scope: "anchor", ctx: explicitCtx, theme: rootTh,
	})
	b.popBoundary()
	if got := b.layers[2]; got.ctx != explicitCtx || got.theme != rootTh || got.boundaries != nil || got.inDynamicLower {
		t.Fatalf("explicit override or single-owner clone mismatch: %+v", got)
	}
}

func TestLayerContextFrameworkLayerZeroAllocUnderNestedViews(t *testing.T) {
	_, b, _ := newTestLayerBuilder(t)
	vOuter, vInner := newView(func(*Cx) Element { return Div() }), newView(func(*Cx) Element { return Div() })
	anchor := b.newNode(nodeBuild{kind: kindDiv, id: "tip-host", owner: vInner}, nil)
	anc := Anchored(Text("tip"))
	b.layers = make([]deferredLayer, 0, 8)
	b.pushBoundary(vOuter, nil)
	b.pushBoundary(vInner, nil)
	b.fields.boundaryCache = nil

	if allocs := testing.AllocsPerRun(50, func() {
		b.layers = b.layers[:0]
		b.deferFrameworkLayer(deferredLayer{el: anc, anchor: anchor, owner: vInner, scope: "tip-host"})
	}); allocs != 0 {
		t.Fatalf("deferFrameworkLayer under nested Views allocated %v times, want 0", allocs)
	}
	if b.fields.boundaryCache != nil {
		t.Fatal("deferFrameworkLayer populated boundaryCache via slices.Clone")
	}
	b.popBoundary()
	b.popBoundary()

	// Real 2-level nested View Tooltip path must never trigger snapshotBoundaries().
	inner := newView(func(*Cx) Element { return Div().ID("tip-host").Width(80).Height(24).Tooltip("Nested tooltip") })
	outer := newView(func(*Cx) Element { return Div().ID("root").Column().Size(200).Child(Embed(inner)) })
	h := NewHeadless(outer, HeadlessOptions{Width: 240, Height: 160})
	defer h.Close()
	h.do(func() { h.w.setTooltip("root/tip-host"); h.w.markDirty() })
	h.nextFrame()
	h.do(func() {
		if h.w.fieldScratch.boundaryCache != nil {
			t.Fatal("nested View Tooltip triggered snapshotBoundaries slices.Clone")
		}
	})
	noErrors(t, h)
}

func TestLayerContextBuildLayersRestoreAndToolbarClearing(t *testing.T) {
	_, b, win := newTestLayerBuilder(t)
	rootTh, rootCtx := b.th, &buildContext{stringsVersion: 5, controlSize: 1}
	b.ctx = rootCtx

	localTh := DarkTheme()
	localTh.Accent = RGB(0x12aa88)
	localCtx := &buildContext{
		stringsVersion: 5, formLabelWidth: 144, toolbar: toolbarHorizontal, navCompact: true, controlSize: 2, formLayout: 1, formReadOnly: true,
	}
	anchor := newTestLayerAnchor(b, win, "anchor", rootTh.Text, 100)

	var probeA, probeB, probeNilTheme layerProbeState
	b.ctx, b.th = localCtx, localTh
	b.deferLayer(deferredLayer{el: Anchored(&testLayerProbeEl{id: "popA", btnID: "btnA", label: "A", state: &probeA}).Position(10, 10), anchor: anchor, scope: "anchor", ts: textStyle{color: localTh.Text, size: localTh.FontSize, weight: Regular, family: localTh.FontFamily.id}})
	b.ctx, b.th = rootCtx, rootTh
	b.deferLayer(deferredLayer{el: Anchored(&testLayerProbeEl{id: "popB", btnID: "btnB", label: "B", state: &probeB}).Position(10, 80), anchor: anchor, scope: "anchor", ts: win.ts})
	b.layers = append(b.layers, deferredLayer{el: Anchored(&testLayerProbeEl{id: "popNil", btnID: "btnNil", label: "Nil", state: &probeNilTheme}).Position(10, 140), anchor: anchor, scope: "anchor", ts: win.ts})

	layoutAndBuildTestLayers(t, b, win, anchor)
	if b.th != rootTh || b.ctx != rootCtx {
		t.Fatalf("b.th/b.ctx leaked after buildLayers: th=%p ctx=%+v", b.th, b.ctx)
	}
	wantCleared := *localCtx
	wantCleared.toolbar = toolbarNone
	if probeA.buildTheme != localTh || probeA.toolbarState != toolbarNone || probeA.buildCtx == nil || *probeA.buildCtx != wantCleared {
		t.Fatalf("layer A mismatch: th=%p ctx=%+v want=%+v", probeA.buildTheme, probeA.buildCtx, wantCleared)
	}
	if btnA := b.ids["anchor/popA/btnA"]; btnA == nil || btnA.style.borderW[0] != 1 || btnA.style.bg != localTh.Surface {
		t.Fatalf("layer A button got toolbar subtle or wrong theme: %+v", btnA)
	}
	if probeB.buildTheme != rootTh || probeB.buildCtx != rootCtx {
		t.Fatalf("layer B leaked context/theme: th=%p ctx=%+v", probeB.buildTheme, probeB.buildCtx)
	}
	if probeNilTheme.buildTheme != rootTh || probeNilTheme.buildCtx != nil {
		t.Fatalf("nil-theme layer failed: th=%p ctx=%+v", probeNilTheme.buildTheme, probeNilTheme.buildCtx)
	}
}

func TestLayerContextSubmenuAndNestedLayerPropagation(t *testing.T) {
	_, b, win := newTestLayerBuilder(t)
	rootTh, rootCtx := b.th, b.ctx
	localTh := DarkTheme()
	localTh.Surface, localTh.Border, localTh.Text = RGB(0x1e222a), RGB(0x3a404d), RGB(0xe6ebf5)
	localCtx := &buildContext{
		stringsVersion: 2, toolbar: toolbarHorizontal, controlSize: 1, formLayout: 2, formLabelWidth: 120, formReadOnly: true, navCompact: true,
	}
	anchor := newTestLayerAnchor(b, win, "opener", localTh.Text, 90)
	anchor.owner = newView(func(*Cx) Element { return Div() })

	ms := &menuState{open: true, stack: &menuStack{levels: []menuLevel{
		{menuID: "opener/menu", active: 0, openSub: 0, openSubID: "more"},
		{menuID: "opener/menu/more/menu", parentID: "opener/menu/more", active: -1, openSub: -1},
	}}}
	items := []MenuItem{{ID: "more", Title: "More", Items: []MenuItem{{ID: "leaf", Title: "Leaf"}}}}
	b.ctx, b.th = localCtx, localTh
	b.addMenuLayer(anchor, ms, items)

	var innerNestedState layerProbeState
	nestedDlg := Anchored(&testLayerProbeEl{
		id: "outer-box", btnID: "outer-btn", label: "Outer",
		nested: Popover("inner-pop").Trigger(nil).Content(&testLayerProbeEl{id: "inner-box", btnID: "inner-btn", label: "Inner", state: &innerNestedState}),
	}).Position(200, 20)
	b.deferLayer(deferredLayer{el: nestedDlg, anchor: anchor, scope: "opener", ts: anchor.ts})

	b.ctx, b.th = rootCtx, rootTh
	layoutAndBuildTestLayers(t, b, win, anchor)
	if b.ctx != rootCtx || b.th != rootTh || len(b.layers) != 4 {
		t.Fatalf("post-buildLayers mismatch: ctx=%+v th=%p layers=%d", b.ctx, b.th, len(b.layers))
	}

	wantCleared := *localCtx
	wantCleared.toolbar = toolbarNone
	if sub := b.layers[2]; sub.theme != localTh || sub.ctx == nil || *sub.ctx != wantCleared {
		t.Fatalf("submenu inherited th=%p ctx=%+v, want th=%p ctx=%+v", sub.theme, sub.ctx, localTh, wantCleared)
	}
	if sub := b.ids["opener/menu/more/menu"]; sub == nil || sub.style.bg != localTh.Surface || sub.ts.color != localTh.Text {
		t.Fatalf("submenu node missing or wrong theme colors: %+v", sub)
	}
	if innerNestedState.buildTheme != localTh || innerNestedState.buildCtx == nil || *innerNestedState.buildCtx != wantCleared {
		t.Fatalf("nested popover inherited th=%p ctx=%+v, want th=%p ctx=%+v", innerNestedState.buildTheme, innerNestedState.buildCtx, localTh, wantCleared)
	}
	if btn := b.ids["opener/outer-box/inner-pop/inner-box/inner-btn"]; btn == nil || btn.style.borderW[0] != 1 || btn.style.bg != localTh.Surface {
		t.Fatalf("nested popover button lost theme or kept toolbar subtle: %+v", btn)
	}
}

func TestLayerContextPreservesInnerTextColorLayer(t *testing.T) {
	outerColor, outerHover, innerBase := RGB(0x223344), RGB(0xaabbcc), RGB(0xddeeff)

	t.Run("preserve-inner-boundary", func(t *testing.T) {
		w, b, win := newTestLayerBuilder(t)
		anchor := newTestLayerAnchor(b, win, "anchor", outerColor, 80)
		rootEl := Div().ID("layer-root").Column().Child(&testRegisterBoundaryChildEl{"anchor/layer-root", innerBase}, Text("inherited-child").ID("child"))
		b.deferLayer(deferredLayer{el: Anchored(rootEl).Position(20, 40), anchor: anchor, scope: "anchor", ts: anchor.ts})
		layoutAndBuildTestLayers(t, b, win, anchor)

		layerRoot, childText := b.ids["anchor/layer-root"], b.ids["anchor/layer-root/child"]
		if boundary, ok := b.f.textColorLayers[layerRoot]; !ok || boundary.base != innerBase || boundary.inherited {
			t.Fatalf("buildLayers overwrote inner boundary: %+v (ok=%v)", boundary, ok)
		}
		var hoverStyle Style
		hoverStyle.TextColor(outerHover)
		prev, next := *b.f, *b.f
		next.paintOverrides = map[*node]Style{anchor: hoverStyle}
		if !w.prepareTextColors(&prev, &next) || next.effectiveTextColor(layerRoot) != innerBase || next.effectiveTextColor(childText) != innerBase {
			t.Fatal("outer override leaked or rejected repaint across non-inherited inner boundary")
		}
		b.f.repainted, b.f.paintDyn, b.paintNeedsRebuild = true, &framePaintDyn{textColors: map[*node]Color{anchor: outerHover}}, false
		b.checkRepaintBindingBoundaries()
		if b.paintNeedsRebuild || b.f.effectiveTextColor(childText) != innerBase {
			t.Fatal("dynamic outer text color leaked or triggered rebuild across inner boundary")
		}
	})

	t.Run("match-width-inner-boundary", func(t *testing.T) {
		w, b, win := newTestLayerBuilder(t)
		anchor := newTestLayerAnchor(b, win, "anchor", outerColor, 120)
		innerEl := Div().ID("inner-root").Column().Child(&testRegisterBoundaryChildEl{"anchor/inner-root", innerBase}, Text("inner").ID("lbl"))
		b.deferLayer(deferredLayer{el: Anchored(innerEl).MatchWidth().Position(20, 40), anchor: anchor, scope: "anchor", ts: anchor.ts})
		layoutAndBuildTestLayers(t, b, win, anchor)

		innerRoot, lbl := b.ids["anchor/inner-root"], b.ids["anchor/inner-root/lbl"]
		wrapperRoot := b.f.parent(innerRoot)
		if wrapperRoot == nil || wrapperRoot.layer == nil {
			t.Fatal("missing matchWidth wrapper root")
		}
		if bdy, ok := b.f.textColorLayers[innerRoot]; !ok || bdy.base != innerBase || bdy.inherited {
			t.Fatalf("matchWidth inner boundary = %+v (ok=%v), want {base:%v inherited:false}", bdy, ok, innerBase)
		}
		if wBdy, ok := b.f.textColorLayers[wrapperRoot]; !ok || wBdy.base != outerColor || !wBdy.inherited {
			t.Fatalf("matchWidth wrapper boundary = %+v (ok=%v), want {base:%v inherited:true}", wBdy, ok, outerColor)
		}
		var hoverStyle Style
		hoverStyle.TextColor(outerHover)
		prev, next := *b.f, *b.f
		next.paintOverrides = map[*node]Style{wrapperRoot: hoverStyle}
		if !w.prepareTextColors(&prev, &next) || next.effectiveTextColor(lbl) != innerBase {
			t.Fatal("matchWidth inner text color leaked or triggered fallback rebuild")
		}
		b.f.paintOverrides, b.f.paintTextColors = next.paintOverrides, next.paintTextColors
		b.f.summarize(wrapperRoot, b.summaryStates())
		sc := &scene.Scene{}
		sc.Reset(640, 480, toSceneColor(b.th.Background, 1))
		b.hasDynTextColor, b.dynTextColor = true, outerHover
		b.paintNode(sc, wrapperRoot, 1)
		if len(sc.Glyphs) == 0 {
			t.Fatal("expected painted glyphs inside matchWidth inner boundary")
		}
		for i, g := range sc.Glyphs {
			if g.Color != toSceneColor(innerBase, 1) {
				t.Fatalf("glyph[%d] color = %+v, want %+v", i, g.Color, toSceneColor(innerBase, 1))
			}
		}
	})

	t.Run("default-layer-boundary-written-when-absent", func(t *testing.T) {
		_, b, win := newTestLayerBuilder(t)
		anchor := newTestLayerAnchor(b, win, "anchor", outerColor, 80)
		b.deferLayer(deferredLayer{el: Anchored(Div().ID("plain-layer").Child(Text("hello").ID("lbl"))).Position(20, 40), anchor: anchor, scope: "anchor", ts: anchor.ts})
		layoutAndBuildTestLayers(t, b, win, anchor)
		if bdy, ok := b.f.textColorLayers[b.ids["anchor/plain-layer"]]; !ok || bdy.base != outerColor || !bdy.inherited {
			t.Fatalf("default layer boundary = %+v (ok=%v), want {base:%v inherited:true}", bdy, ok, outerColor)
		}
	})
}

func TestLayerContextLazyLayerBoundaryAndContextIsolation(t *testing.T) {
	w, b, win := newTestLayerBuilder(t)
	compOwner := newView(func(*Cx) Element { return Div() })
	anchor := b.newNode(nodeBuild{kind: kindDiv, id: "a", owner: compOwner}, win)
	selNode := b.newNode(nodeBuild{kind: kindText, id: "sel", owner: compOwner, selectable: true, text: "hello"}, win)
	b.ids["sel"] = selNode
	w.states["sel"] = &elemState{menu: &menuState{open: true, builtinText: true}}
	w.builtinTextMenus = []string{"sel"}

	wvNode := b.newNode(nodeBuild{kind: kindWebView, id: "wv", owner: compOwner, wv: &webViewNode{}}, win)
	wvNode.style.Width(200).Height(120)
	b.ids["wv"] = wvNode
	b.f.hosts = []*node{wvNode}
	w.hosts = map[string]*hostState{
		"wv": {
			optMenu: &webOptionPopup{menu: &platform.WebViewOptionMenu{Anchor: platform.Rect{X: 4, Y: 4, W: 80, H: 20}, Items: []platform.WebViewOptionItem{{Label: "Opt"}}}},
			ctxMenu: &webContextPopup{menu: &platform.WebViewContextMenu{X: 5, Y: 5, Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Ctx"}}}, ms: newMenuState()},
		},
		"a/bounded/wv2": {optMenu: &webOptionPopup{menu: &platform.WebViewOptionMenu{Anchor: platform.Rect{X: 4, Y: 4, W: 80, H: 20}, Items: []platform.WebViewOptionItem{{Label: "Opt2"}}}}},
	}
	win.children = []*node{anchor, selNode, wvNode}

	// Queue an initial bounded layer with distinct ctx/theme; wv2 is lazily enqueued
	// via enqueueBeforeScrim(i+1) after leaveLayerBoundaries and context restore.
	layerTh, layerCtx := DarkTheme(), &buildContext{stringsVersion: 9, controlSize: 3}
	outerTh, outerCtx := b.th, b.ctx
	b.ctx, b.th = layerCtx, layerTh
	b.pushBoundary(compOwner, nil)
	b.pushBoundary(compOwner, Div().ID("comp"))
	prevDyn := b.setDynamicLower(true)
	b.deferLayer(deferredLayer{el: Anchored(Div().ID("bounded").Child(Text("in-comp"), WebView("wv2").Width(160).Height(80))).Position(0, 0), anchor: anchor, owner: compOwner, scope: "a", ts: win.ts})
	b.setDynamicLower(prevDyn)
	b.popBoundary()
	b.popBoundary()
	b.ctx, b.th = outerCtx, outerTh

	layoutAndBuildTestLayers(t, b, win, anchor, selNode, wvNode)
	if len(b.layers) != 5 {
		t.Fatalf("lazy layer count = %d, want 5", len(b.layers))
	}
	if len(b.layers[0].boundaries) != 2 || !b.layers[0].inDynamicLower {
		t.Fatalf("bounded layer lost boundaries/dynamic flag: %+v", b.layers[0])
	}
	for _, idx := range []int{1, 2, 3, 4} {
		L := b.layers[idx]
		wantTh := outerTh
		if idx == 3 {
			// wv2 is declared inside layer[0] (whose root carries layerTh), so Stage 1b
			// resolves its lazy option popup's theme from its anchor ancestor scope while
			// still isolating layer[0]'s boundaries, dynamic-lower flag, and ctx.
			wantTh = layerTh
		}
		if L.boundaries != nil || L.inDynamicLower || L.theme != wantTh || L.ctx != outerCtx {
			t.Fatalf("lazy layer[%d] leaked boundaries/context/theme: %+v (want theme %p)", idx, L, wantTh)
		}
	}
}
