package core

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func secureFieldRoot(spec func(cx *Cx) EditableTextSpec, sem func(cx *Cx) *SemanticsBuilder, style Style) Element {
	return Func(func(cx *Cx) Element {
		field := EditableText(spec(cx)).ID("pw").Style(style)
		if sem == nil {
			return Column(field)
		}
		return Column(WithSemantics(sem(cx).Build(), field))
	})
}

func secureTestClusters(s string) int {
	count := 0
	for off := 0; off < len(s); count++ {
		off = text.NextGrapheme(s, off)
	}
	return count
}

func assertBulletParagraph(t *testing.T, hc *headlessCore, ec *editableCold, para *text.Paragraph, want int) {
	t.Helper()
	p := hc.pipeline()
	bullet := p.fonts.Layout(secureMaskBullet, ec.buildTextStyle(p.tree.presentedScale, false, p.textLayoutEnv(ec.textScaleFixed)), text.LayoutOptions{})
	ref := bullet.Lines[0].Glyphs[0]
	if para == nil || len(para.Lines) != 1 || len(para.Lines[0].Glyphs) != want {
		t.Fatalf("obscured paragraph = %+v, want %d bullets", para, want)
	}
	for _, g := range para.Lines[0].Glyphs {
		if g.Face != ref.Face || g.ID != ref.ID {
			t.Fatalf("obscured paragraph contains a non-bullet glyph: %+v, want face=%d id=%d", g, ref.Face, ref.ID)
		}
	}
}

func assertPaintedText(t *testing.T, hc *headlessCore, ec *editableCold, obscured bool, clusters int) {
	t.Helper()
	painted := hc.win.pipeline.render.presentedScene().Glyphs
	if len(painted) == 0 {
		t.Fatal("nothing was painted")
	}
	p := hc.pipeline()
	bullet := p.fonts.Layout(secureMaskBullet, ec.buildTextStyle(p.tree.presentedScale, false, p.textLayoutEnv(ec.textScaleFixed)), text.LayoutOptions{})
	ref := bullet.Lines[0].Glyphs[0]
	isBullet := func(g scene.Glyph) bool { return g.Key.Face == ref.Face && g.Key.Glyph == ref.ID }
	for _, g := range painted {
		if isBullet(g) != obscured {
			t.Fatalf("painted glyph %+v is bullet=%v, want obscured=%v", g.Key, isBullet(g), obscured)
		}
	}
	if obscured && len(painted) != clusters {
		t.Fatalf("painted %d bullets, want %d", len(painted), clusters)
	}
}

func singleLineCaretPoint(hc *headlessCore, n *RenderNode, off int) Point {
	geom := imeFieldGeometryForTest(hc, n.id)
	ec := n.editableCold()
	line := &ec.para.Lines[0]
	scale := normalizeScale(hc.win.pipeline.tree.presentedScale)
	focused := n.flags&flagHasFocus != 0 && hc.win.active
	origin := singleLineOriginX(line, geom, scale, ec.textAlign, focused, ec.committedScrollX)
	caret := line.CaretXAffinity(origToProjOffset(off, ec.breakMap), text.AffinityStrong) / scale
	return Point{X: origin + caret, Y: geom.Y + geom.Height/2}
}

func heldPaste(t *testing.T, hc *headlessCore) func(platform.ClipboardData, error) {
	t.Helper()
	plat := &stubRichPlatform{holdRead: true}
	hc.app.attachPlatform(plat)
	hc.win.sendKey(KeyEvent{Key: "v", Modifiers: modKeyForOS(runtime.GOOS)})
	if plat.heldDone == nil {
		t.Fatal("expected a held clipboard read")
	}
	return plat.heldDone
}

func TestSecureProjectionOffsets(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		obscured  bool
		clusters  int
	}{
		{"ascii", "ab c", true, 4},
		{"combining", "e\u0301x", true, 2},
		{"zwj", "a👩‍👩‍👧b", true, 3},
		{"flag", "🇨🇳🇺🇸", true, 2},
		{"keycap", "1️⃣2", true, 2},
		{"breaks", "a\r\nb\nc", true, 5},
		{"rtl", "אב ג", true, 4},
		{"bidi", "aאb", true, 3},
		{"plain-breaks", "ab\r\n界\n\u2028z", false, 3},
		{"plain", "abc", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proj, breakMap := projectSingleLine(tc.doc, tc.obscured)
			if len(breakMap) != tc.clusters {
				t.Fatalf("breakMap has %d entries, want %d", len(breakMap), tc.clusters)
			}
			if tc.obscured && proj != strings.Repeat(secureMaskBullet, tc.clusters) {
				t.Fatalf("projection = %q", proj)
			}
			wantProj := func(orig int) int {
				shift := 0
				for _, entry := range breakMap {
					if orig < entry.origOff {
						break
					}
					if orig < entry.origOff+entry.origLen {
						return entry.projOff
					}
					shift += entry.projLen - entry.origLen
				}
				return orig + shift
			}
			wantOrig := func(displayed int) int {
				shift := 0
				for _, entry := range breakMap {
					if displayed < entry.projOff {
						break
					}
					if displayed < entry.projOff+entry.projLen {
						return entry.origOff
					}
					shift += entry.origLen - entry.projLen
				}
				return displayed + shift
			}
			for orig := 0; orig <= len(tc.doc); orig++ {
				if got := origToProjOffset(orig, breakMap); got != wantProj(orig) {
					t.Errorf("origToProjOffset(%d) = %d, want %d", orig, got, wantProj(orig))
				}
			}
			for displayed := 0; displayed <= len(proj); displayed++ {
				if got := projToOrigOffset(displayed, breakMap); got != wantOrig(displayed) {
					t.Errorf("projToOrigOffset(%d) = %d, want %d", displayed, got, wantOrig(displayed))
				}
			}
			if origToProjOffset(len(tc.doc), breakMap) != len(proj) || projToOrigOffset(len(proj), breakMap) != len(tc.doc) {
				t.Error("document ends do not map to each other")
			}
		})
	}
	if proj, breakMap := projectSingleLine("", true); proj != "" || breakMap != nil {
		t.Fatalf("empty projection = %q %v", proj, breakMap)
	}
}

func TestSecureProjectionLongDocuments(t *testing.T) {
	for _, tc := range []struct {
		doc      string
		clusters int
	}{
		{strings.Repeat("א", 10000), 10000},
		{strings.Repeat("👩‍👩‍👧", 4000), 4000},
	} {
		proj, breakMap := projectSingleLine(tc.doc, true)
		if len(breakMap) != tc.clusters || cap(breakMap) != tc.clusters || len(proj) != tc.clusters*len(secureMaskBullet) {
			t.Fatalf("clusters=%d cap=%d projLen=%d, want %d", len(breakMap), cap(breakMap), len(proj), tc.clusters)
		}
		last := breakMap[len(breakMap)-1]
		if origToProjOffset(last.origOff, breakMap) != last.projOff || projToOrigOffset(len(proj), breakMap) != len(tc.doc) {
			t.Fatal("long document mapping mismatch")
		}
	}
}

func TestSecurePaintsOnlyBullets(t *testing.T) {
	docs := []string{"secret 1", "e\u0301a", "👩‍👩‍👧x", "🇨🇳", "1️⃣", "a\r\nb", "אב ג", "漢字"}
	for _, scale := range []float32{1, 2} {
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			for _, doc := range docs {
				t.Run(fmt.Sprintf("%v/%v/%q", scale, dir, doc), func(t *testing.T) {
					state := NewTextFieldState(doc)
					hc := newEditableTestHC(secureFieldRoot(func(*Cx) EditableTextSpec {
						return EditableTextSpec{State: state, Secure: true}
					}, nil, imeFieldStyle()), nil, 260, 100, scale, dir, true)
					defer hc.Close()
					hc.EnableManualClock()
					prefs := defaultSystemPreferences()
					prefs.TextScale = 1.25
					hc.app.applySystemPreferences(prefs, true)
					focusEditableByID(t, hc, "pw")
					n := mustLayerNode(t, hc, "pw")
					ec := n.editableCold()
					clusters := secureTestClusters(doc)
					assertBulletParagraph(t, hc, ec, ec.para, clusters)
					assertPaintedText(t, hc, ec, true, clusters)

					for off := 0; ; off = text.NextGrapheme(doc, off) {
						pos := singleLineCaretPoint(hc, n, off)
						sendEditMouseDown(hc, pos, ModifierNone, 1)
						sendEditMouseUp(hc, pos)
						hc.SettleSync()
						if got := state.PeekSelection(); got != CollapsedSelection(off) {
							t.Fatalf("click on caret %d selected %+v", off, got)
						}
						if off == len(doc) {
							break
						}
					}
					geom := imeFieldGeometryForTest(hc, n.id)
					for _, posX := range []float32{geom.X, geom.X + geom.Width - 1} {
						pos := Point{X: posX, Y: geom.Y + geom.Height/2}
						sendEditMouseDown(hc, pos, ModifierNone, 1)
						sendEditMouseUp(hc, pos)
						if got := state.PeekSelection().Focus; got != 0 && got != len(doc) {
							t.Fatalf("click beyond the text selected offset %d of %d", got, len(doc))
						}
					}
					start, end := singleLineCaretPoint(hc, n, 0), singleLineCaretPoint(hc, n, len(doc))
					hc.Advance(2 * hc.win.doubleClickInterval())
					sendEditMouseDown(hc, start, ModifierNone, 1)
					sendEditMouseMove(hc, end)
					sendEditMouseUp(hc, end)
					hc.SettleSync()
					if got := state.PeekSelection().Range(); got != (TextRange{End: len(doc)}) {
						t.Fatalf("drag selected %+v", got)
					}
					assertPaintedText(t, hc, ec, true, clusters)
					assertSettledOracle(t, hc, "obscured field")
				})
			}
		}
	}
}

func TestSecurePlaceholderAndScroll(t *testing.T) {
	state := NewTextFieldState("")
	reveal := NewState(false)
	hc := newIMEHeadless(t, secureFieldRoot(func(cx *Cx) EditableTextSpec {
		return EditableTextSpec{State: state, Secure: true, RevealText: reveal.Get(cx), Placeholder: "Password"}
	}, nil, NewStyle().Width(60).Height(32).Build()), 260, 100)
	focusEditableByID(t, hc, "pw")
	n := mustLayerNode(t, hc, "pw")
	ec := n.editableCold()
	if ec.placeholderPara == nil || len(ec.placeholderPara.Lines[0].Glyphs) != len("Password") {
		t.Fatal("an empty secure field must show its placeholder")
	}
	assertPaintedText(t, hc, ec, false, 0)
	hc.win.sendText(strings.Repeat("i", 40))
	hc.SettleSync()
	if ec.placeholderPara != nil || ec.committedScrollX <= 0 {
		t.Fatalf("overflowing field: placeholder=%v scroll=%v", ec.placeholderPara != nil, ec.committedScrollX)
	}
	assertInside := func(where string) {
		t.Helper()
		geom := imeFieldGeometryForTest(hc, n.id)
		caret := singleLineCaretPoint(hc, n, state.PeekSelection().Focus)
		if caret.X < geom.X-0.5 || caret.X > geom.X+geom.Width+0.5 {
			t.Fatalf("%s: caret %v is outside %+v", where, caret.X, geom)
		}
		if limit := singleLineMaxScrollX(&ec.para.Lines[0], geom.Width, 1); ec.committedScrollX > limit {
			t.Fatalf("%s: scroll %v exceeds %v", where, ec.committedScrollX, limit)
		}
	}
	assertInside("obscured")
	scrolled := ec.committedScrollX
	reveal.Set(true)
	hc.SettleSync()
	assertInside("revealed")
	if ec.committedScrollX == scrolled {
		t.Fatal("reveal kept the scroll offset of the bullet layout")
	}
	reveal.Set(false)
	hc.SettleSync()
	assertInside("obscured again")
	hc.win.sendKey(editableLineStartKey())
	hc.SettleSync()
	if state.PeekSelection().Focus != 0 || ec.committedScrollX >= 1 {
		t.Fatalf("home: sel=%+v scroll=%v", state.PeekSelection(), ec.committedScrollX)
	}
	assertSettledOracle(t, hc, "scrolled field")
}

func TestSecureIdentityMatrix(t *testing.T) {
	const doc = "ab cd"
	for _, tc := range []struct {
		name             string
		spec             EditableTextSpec
		sem              func() *SemanticsBuilder
		secure, obscured bool
	}{
		{"spec", EditableTextSpec{Secure: true}, nil, true, true},
		{"semantics", EditableTextSpec{}, func() *SemanticsBuilder { return NewSemantics().Secure(true) }, true, true},
		{"both", EditableTextSpec{Secure: true}, func() *SemanticsBuilder { return NewSemantics().Secure(true) }, true, true},
		{"semantics-false", EditableTextSpec{Secure: true}, func() *SemanticsBuilder { return NewSemantics().Secure(false) }, true, true},
		{"spec-reveal", EditableTextSpec{Secure: true, RevealText: true}, nil, true, false},
		{"semantics-reveal", EditableTextSpec{RevealText: true}, func() *SemanticsBuilder { return NewSemantics().Secure(true) }, true, false},
		{"reveal-only", EditableTextSpec{RevealText: true}, nil, false, false},
		{"plain", EditableTextSpec{}, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewTextFieldState(doc)
			spec := tc.spec
			spec.State = state
			var sem func(*Cx) *SemanticsBuilder
			if tc.sem != nil {
				sem = func(*Cx) *SemanticsBuilder { return tc.sem() }
			}
			hc := newIMEHeadless(t, secureFieldRoot(func(*Cx) EditableTextSpec { return spec }, sem, imeFieldStyle()), 260, 100)
			hc.app.SetAgentCapability(Sensitive)
			id := focusEditableByID(t, hc, "pw")
			tree := hc.win.pipeline.tree
			n := tree.arena.resolve(id)
			ec := n.editableCold()
			if editableDeclaredSecure(n) != tc.secure || editableIsSecure(n) != tc.secure || ec.publishedSecure != tc.secure || ec.obscured != tc.obscured {
				t.Fatalf("declared=%v secure=%v published=%v obscured=%v", editableDeclaredSecure(n), editableIsSecure(n), ec.publishedSecure, ec.obscured)
			}
			assertPaintedText(t, hc, ec, tc.obscured, len(doc))

			visible := doc
			if tc.secure {
				visible = ""
			}
			sn, found := tree.sem.tree.Find("pw")
			if !found || sn.Secure() != tc.secure || sn.Value() != visible {
				t.Fatalf("semantics: found=%v secure=%v value=%q", found, sn.Secure(), sn.Value())
			}
			ax := findAXNodeByID(hc.AccessibilityTree(), "pw")
			if ax == nil || ax.Secure != tc.secure || ax.Value != visible {
				t.Fatalf("accessibility node = %+v", ax)
			}
			info, err := hc.Inspect("pw")
			if err != nil || info.Text.Redacted != tc.secure || info.Text.Content != visible {
				t.Fatalf("inspect = %+v, err=%v", info.Text, err)
			}
			if got, _, _, ok := hc.FieldText("pw"); got != visible || ok == tc.secure {
				t.Fatalf("FieldText = %q, %v", got, ok)
			}
			ime, ok := hc.IMEState()
			if !ok || ime.Redacted != tc.secure || ime.DocumentText != visible || ime.Session == 0 {
				t.Fatalf("IME state = %+v, %v", ime, ok)
			}
			hc.win.sendPreedit("ni", 2)
			if hc.win.ime.comp.active == tc.secure {
				t.Fatalf("composition active = %v", hc.win.ime.comp.active)
			}
			hc.win.sendPreedit("", 0)
			hc.SettleSync()

			writes := 0
			hc.app.OnClipboardChange(func(DataFormat) { writes++ })
			mod := modKeyForOS(runtime.GOOS)
			state.SetSelection(TextSelection{Focus: 2})
			hc.win.sendKey(KeyEvent{Key: "c", Modifiers: mod})
			hc.win.sendKey(KeyEvent{Key: "x", Modifiers: mod})
			wantWrites, wantDoc := 2, " cd"
			if tc.secure {
				wantWrites, wantDoc = 0, doc
			}
			if writes != wantWrites || state.PeekText() != wantDoc {
				t.Fatalf("clipboard writes=%d text=%q, want %d and %q", writes, state.PeekText(), wantWrites, wantDoc)
			}
			state.SetText(doc)
			state.SetSelection(CollapsedSelection(0))
			hc.win.sendKey(KeyEvent{Key: KeyRight, Modifiers: wordModForOS(runtime.GOOS)})
			wantCaret := 2
			if tc.obscured {
				wantCaret = len(doc)
			}
			if got := state.PeekSelection().Focus; got != wantCaret {
				t.Fatalf("word move landed on %d, want %d", got, wantCaret)
			}
			hc.SettleSync()

			request := corebridge.AgentActRequest{
				Rev: tree.sem.tree.Rev(), Target: "pw", Op: "set_value", ValueString: "new", ValueIsString: true,
				GrantedCap: corebridge.AgentCapMutate,
			}
			preflight := hc.win.preflightAgentActSemOnly(tree, request, agentOpSetValue, true, corebridge.AgentCapMutate)
			result := hc.win.agentWindow().Act(request)
			if tc.secure {
				if preflight == nil || preflight.Code != corebridge.AgentErrDenied || result.Err == nil || result.Err.Code != corebridge.AgentErrDenied {
					t.Fatalf("mutate capability reached a secure field: preflight=%+v result=%+v", preflight, result)
				}
				request.GrantedCap = corebridge.AgentCapSensitive
				result = hc.win.agentWindow().Act(request)
			} else if preflight != nil {
				t.Fatalf("plain preflight = %+v", preflight)
			}
			if result.Err != nil || state.PeekText() != "new" {
				t.Fatalf("authorized set_value = %+v, text=%q", result, state.PeekText())
			}
			assertSettledOracle(t, hc, tc.name)
		})
	}
}

func TestSecureRevealWithPrivateScreenshot(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	shot := &captureOffscreenRasterizer{}
	corebridge.AppBridge(app).(corebridge.OffscreenScreenshotConfig).SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer { return shot })
	state := NewTextFieldState("secret")
	hc := newEditableTestHC(EditableText(EditableTextSpec{State: state, Secure: true, RevealText: true}).
		ID("pw").Private().Style(imeFieldStyle()), app, 260, 100, 1, LayoutDirectionLeftToRight, true)
	defer hc.Close()
	assertPaintedText(t, hc, mustLayerNode(t, hc, "pw").editableCold(), false, 0)
	if _, err := hc.Screenshot(true); err != nil {
		t.Fatal(err)
	}
	if len(shot.lastScene.Glyphs) != 0 {
		t.Fatalf("remote screenshot leaked %d glyphs", len(shot.lastScene.Glyphs))
	}
	assertSettledOracle(t, hc, "private reveal")
}

func TestSecureDowngradeUnwindAndRetry(t *testing.T) {
	for _, source := range []string{"spec", "semantics"} {
		for _, reveal := range []bool{false, true} {
			for _, epoch := range []bool{false, true} {
				for _, focused := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/reveal=%v/epoch=%v/focused=%v", source, reveal, epoch, focused), func(t *testing.T) {
						checkSecureDowngradeUnwind(t, source, reveal, epoch, focused)
					})
				}
			}
		}
	}
}

func checkSecureDowngradeUnwind(t *testing.T, source string, reveal, epoch, focused bool) {
	t.Helper()
	const doc = "secret"
	state := NewTextFieldState("")
	weakened := NewState(false)
	builds := 0
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		if !cx.tree.arena.isVerifyArena {
			builds++
		}
		weak := weakened.Get(cx)
		controlled := ControlledText{Mode: ControlledTextStrict, Text: doc}
		if weak && epoch {
			controlled.Epoch = 1
		}
		field := EditableText(EditableTextSpec{
			State: state, Secure: source == "spec" && !weak, RevealText: weak && reveal, Controlled: controlled,
		}).ID("pw")
		var el Element = field
		if source == "semantics" {
			el = WithSemantics(NewSemantics().Secure(!weak).Build(), field)
		}
		return Column(el).Style(NewStyle().AlignItems(Start).Build())
	}), 260, 100, withVerifyIncremental(true))
	hc.app.SetAgentCapability(Sensitive)
	if focused {
		focusEditableByID(t, hc, "pw")
	}
	tree := hc.win.pipeline.tree
	n := mustLayerNode(t, hc, "pw")
	ec := n.editableCold()
	obscuredWidth := n.bounds.Width
	secureSession := hc.win.ime.session.id
	writes := 0
	hc.app.OnClipboardChange(func(DataFormat) { writes++ })

	assertProtected := func(where string) {
		t.Helper()
		if !editableIsSecure(n) || !ec.publishedSecure || !ec.obscured || ec.declaredSecure {
			t.Fatalf("%s: secure=%v published=%v obscured=%v declared=%v", where, editableIsSecure(n), ec.publishedSecure, ec.obscured, ec.declaredSecure)
		}
		if got, _, _, ok := hc.FieldText("pw"); got != "" || ok {
			t.Fatalf("%s: FieldText = %q", where, got)
		}
		if info, err := hc.Inspect("pw"); err != nil || !info.Text.Redacted || info.Text.Content != "" {
			t.Fatalf("%s: inspect = %+v, err=%v", where, info.Text, err)
		}
		if ime, ok := hc.IMEState(); ok != focused || ime.Redacted != focused || ime.DocumentText != "" {
			t.Fatalf("%s: IME state = %+v, %v", where, ime, ok)
		}
		sel := state.sel
		state.sel = TextSelection{Focus: len(doc)}
		for _, key := range []KeyName{"c", "x"} {
			if !hc.win.handleEditableModKey(tree, n, ec, key) {
				t.Fatalf("%s: %s was not consumed", where, key)
			}
		}
		state.sel = sel
		if writes != 0 || state.text != doc {
			t.Fatalf("%s: clipboard writes=%d text=%q", where, writes, state.text)
		}
		if got := actNodeCap(tree, "pw", n, agentOpSetValue); got != corebridge.AgentCapSensitive {
			t.Fatalf("%s: required capability = %d", where, got)
		}
		request := corebridge.AgentActRequest{
			Rev: tree.sem.tree.Rev(), Target: "pw", Op: "set_value", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
		}
		if _, err := hc.win.preflightAgentAct(request, agentOpSetValue, true, false); err == nil || err.Code != corebridge.AgentErrDenied {
			t.Fatalf("%s: live preflight = %+v", where, err)
		}
	}

	hc.win.pipeline.beforePublishStepHook = func(step int) {
		if step == 4 {
			panic("publish")
		}
	}
	layerPanickingFrame(t, hc, func() { weakened.Set(true) })
	assertProtected("first failure")
	buildsAfterFailure := builds
	layerPanickingFrame(t, hc, func() {})
	assertProtected("second failure")
	hc.win.pipeline.beforePublishStepHook = nil
	hc.Frame()
	assertFrameOracle(t, hc, "retry")
	if builds != buildsAfterFailure {
		t.Fatalf("retry reconciled the field: builds %d -> %d", buildsAfterFailure, builds)
	}
	if editableIsSecure(n) || ec.publishedSecure || ec.obscured {
		t.Fatalf("retry kept the field secure: secure=%v published=%v obscured=%v", editableIsSecure(n), ec.publishedSecure, ec.obscured)
	}
	assertPaintedText(t, hc, ec, false, 0)
	if got, _, _, ok := hc.FieldText("pw"); got != doc || !ok {
		t.Fatalf("FieldText after retry = %q, %v", got, ok)
	}
	if got := actNodeCap(tree, "pw", n, agentOpSetValue); got != corebridge.AgentCapMutate {
		t.Fatalf("required capability after retry = %d", got)
	}
	plain := newIMEHeadless(t, Column(EditableText(EditableTextSpec{State: NewTextFieldState(doc)}).ID("pw")).
		Style(NewStyle().AlignItems(Start).Build()), 260, 100, withVerifyIncremental(true))
	if want := mustLayerNode(t, plain, "pw").bounds.Width; n.bounds.Width != want || want == obscuredWidth {
		t.Fatalf("automatic width = %v, want %v (obscured %v)", n.bounds.Width, want, obscuredWidth)
	}
	if focused {
		session := hc.win.ime.session
		if session.id == 0 || session.id == secureSession || session.secure {
			t.Fatalf("session after retry = %+v, secure session was %d", session, secureSession)
		}
		if ime, ok := hc.IMEState(); !ok || ime.Redacted || ime.DocumentText != doc {
			t.Fatalf("IME state after retry = %+v, %v", ime, ok)
		}
	}
	assertSettledOracle(t, hc, "after retry")
}

func TestSecureNonEditableDowngradeUnwind(t *testing.T) {
	weakened := NewState(false)
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return WithSemantics(NewSemantics().Role(RoleTextField).Secure(!weakened.Get(cx)).
			OnSetValue(func(*Cx, string) bool { return true }).Build(), Div().ID("custom"))
	}))
	hc.app.SetAgentCapability(Sensitive)
	tree := hc.win.pipeline.tree
	check := func(where string, want uint8) {
		t.Helper()
		if got := actNodeCap(tree, "custom", mustLayerNode(t, hc, "custom"), agentOpSetValue); got != want {
			t.Fatalf("%s: live capability = %d, want %d", where, got, want)
		}
		request := corebridge.AgentActRequest{Target: "custom", Op: "set_value", ValueIsString: true}
		err := hc.win.preflightAgentActSemOnly(tree, request, agentOpSetValue, true, corebridge.AgentCapMutate)
		if (err != nil) != (want == corebridge.AgentCapSensitive) {
			t.Fatalf("%s: published preflight = %+v", where, err)
		}
	}
	check("published", corebridge.AgentCapSensitive)
	hc.win.pipeline.beforePublishStepHook = func(step int) {
		if step == 4 {
			panic("publish")
		}
	}
	layerPanickingFrame(t, hc, func() { weakened.Set(true) })
	if editableDeclaredSecure(mustLayerNode(t, hc, "custom")) {
		t.Fatal("the failed frame did not reach the live node")
	}
	check("unwound", corebridge.AgentCapSensitive)
	hc.win.pipeline.beforePublishStepHook = nil
	hc.Frame()
	check("released", corebridge.AgentCapMutate)
	assertSettledOracle(t, hc, "non-editable downgrade")
}

func TestSecureMultiLineRejected(t *testing.T) {
	for _, source := range []string{"spec", "semantics"} {
		t.Run(source, func(t *testing.T) {
			state := NewTextFieldState("secret")
			build := func(limits LineLimits) Element {
				field := EditableText(EditableTextSpec{State: state, Secure: source == "spec", LineLimits: limits}).ID("pw")
				if source == "semantics" {
					return WithSemantics(NewSemantics().Secure(true).Build(), field)
				}
				return field
			}
			tree := newTreeStore(NewApp())
			expectPanicIs(t, errSecureMultiLine, func() { tree.runRoot(build(MultiLine(2, 4)), true) })
			if tree.editableNodeCount != 0 || len(tree.textFieldHosts) != 0 {
				t.Fatalf("rejected mount left %d nodes and %d hosts", tree.editableNodeCount, len(tree.textFieldHosts))
			}

			multi := NewState(false)
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				if multi.Get(cx) {
					return build(MultiLine(2, 4))
				}
				return build(SingleLine())
			}))
			n := mustLayerNode(t, hc, "pw")
			ec := n.editableCold()
			gen, spec := ec.secureGen, ec.spec.LineLimits
			layerPanickingFrame(t, hc, func() { multi.Set(true) })
			if mustLayerNode(t, hc, "pw") != n || ec.spec.LineLimits != spec || ec.secureGen != gen || !ec.declaredSecure || !ec.obscured {
				t.Fatalf("rejected update changed the node: limits=%+v gen=%d secure=%v", ec.spec.LineLimits, ec.secureGen, ec.declaredSecure)
			}
			multi.Set(false)
			hc.Frame()
			assertSettledOracle(t, hc, "after rejection")
		})
	}
}

type securePair struct {
	hc             *headlessCore
	stateA, stateB *TextFieldState
	secureA        *State[bool]
	revealA        *State[bool]
	secureB        *State[bool]
	revealB        *State[bool]
	idA            NodeID
}

func newSecurePair(t *testing.T, secureA bool) *securePair {
	t.Helper()
	pair := &securePair{
		stateA: NewTextFieldState("ab cd"), stateB: NewTextFieldState("other"),
		secureA: NewState(secureA), revealA: NewState(false), secureB: NewState(false), revealB: NewState(false),
	}
	pair.hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{State: pair.stateA, Secure: pair.secureA.Get(cx), RevealText: pair.revealA.Get(cx)}).ID("a").Style(imeFieldStyle()),
			EditableText(EditableTextSpec{State: pair.stateB, Secure: pair.secureB.Get(cx), RevealText: pair.revealB.Get(cx)}).ID("b").Style(imeFieldStyle()),
		)
	}), 260, 120)
	pair.idA = focusEditableByID(t, pair.hc, "a")
	return pair
}

func (pair *securePair) toggle(state *State[bool]) {
	state.Set(!state.Peek())
	pair.hc.SettleSync()
}

func TestSecureInvalidationIsNodeScoped(t *testing.T) {
	for _, secureA := range []bool{false, true} {
		t.Run(fmt.Sprintf("paste/secure=%v", secureA), func(t *testing.T) {
			pair := newSecurePair(t, secureA)
			finish := heldPaste(t, pair.hc)
			pair.toggle(pair.secureA)
			finish(platform.ClipboardData{Text: "X", HasText: true}, nil)
			pair.hc.Settle()
			if pair.stateA.PeekText() != "ab cd" {
				t.Fatalf("paste survived the secure change: %q", pair.stateA.PeekText())
			}
			finish = heldPaste(t, pair.hc)
			pair.toggle(pair.secureB)
			pair.toggle(pair.revealA)
			finish(platform.ClipboardData{Text: "X", HasText: true}, nil)
			pair.hc.Settle()
			if pair.stateA.PeekText() != "ab cdX" {
				t.Fatalf("an unrelated change dropped the paste: %q", pair.stateA.PeekText())
			}
			assertSettledOracle(t, pair.hc, "paste")
		})
		t.Run(fmt.Sprintf("pointer/secure=%v", secureA), func(t *testing.T) {
			pair := newSecurePair(t, secureA)
			n := pair.hc.win.pipeline.tree.arena.resolve(pair.idA)
			ec := n.editableCold()
			editable := &pair.hc.win.input.editable
			press := func() {
				pos := singleLineCaretPoint(pair.hc, n, 1)
				sendEditMouseUp(pair.hc, pos)
				sendEditMouseDown(pair.hc, pos, ModifierNone, 1)
				ec.setPreferredX(1, ec.resolvedSig.env)
				if editable.lastClick.targetID != pair.idA || !editable.drag.active {
					t.Fatal("press did not start a gesture")
				}
			}
			press()
			pair.toggle(pair.secureB)
			pair.toggle(pair.revealB)
			if editable.lastClick.targetID != pair.idA || !editable.drag.active || !ec.preferredX.valid {
				t.Fatal("an unrelated field reset the gesture")
			}
			pair.toggle(pair.secureA)
			if editable.lastClick.targetID.Valid() || editable.drag.active || ec.preferredX.valid {
				t.Fatal("the secure change kept the gesture")
			}
			if !pair.secureA.Peek() {
				pair.toggle(pair.secureA)
			}
			press()
			session, gen := pair.hc.win.ime.session.id, ec.secureGen
			for range 2 {
				pair.toggle(pair.revealA)
				if editable.lastClick.targetID.Valid() || editable.drag.active || ec.preferredX.valid {
					t.Fatal("the reveal change kept the gesture")
				}
				if pair.hc.win.ime.session.id != session || ec.secureGen != gen {
					t.Fatalf("reveal rotated the session %d -> %d or generation %d -> %d", session, pair.hc.win.ime.session.id, gen, ec.secureGen)
				}
				press()
			}
			assertSettledOracle(t, pair.hc, "pointer")
		})
	}
	t.Run("ime", func(t *testing.T) {
		pair := newSecurePair(t, false)
		w := pair.hc.win
		w.sendPreedit("ni", 2)
		pair.hc.Frame()
		session := w.ime.session.id
		pair.toggle(pair.secureB)
		if !w.ime.comp.active || w.ime.session.id != session {
			t.Fatal("an unrelated field broke the composition")
		}
		pair.toggle(pair.secureA)
		ec := w.pipeline.tree.arena.resolve(pair.idA).editableCold()
		secured := w.ime.session
		if w.ime.comp.active || ec.preedit != nil || w.ime.queryCache.valid || secured.id == 0 || secured.id == session || !secured.secure {
			t.Fatalf("secure change: comp=%v preedit=%v cache=%v session=%+v", w.ime.comp.active, ec.preedit != nil, w.ime.queryCache.valid, secured)
		}
		pair.toggle(pair.secureA)
		if w.ime.session.id == 0 || w.ime.session.id == secured.id || w.ime.session.secure {
			t.Fatalf("plain change kept session %+v", w.ime.session)
		}
		assertSettledOracle(t, pair.hc, "ime")
	})
}

func TestSecureToggleWithStrictControlledText(t *testing.T) {
	type config struct {
		secure, reveal bool
		text           string
	}
	state := NewTextFieldState("")
	target := NewState(config{secure: true, text: "one two"})
	hc := newIMEHeadless(t, secureFieldRoot(func(cx *Cx) EditableTextSpec {
		cfg := target.Get(cx)
		return EditableTextSpec{
			State: state, Secure: cfg.secure, RevealText: cfg.reveal,
			Controlled: ControlledText{Mode: ControlledTextStrict, Text: cfg.text},
		}
	}, nil, imeFieldStyle()), 260, 100, withVerifyIncremental(true))
	focusEditableByID(t, hc, "pw")
	ec := mustLayerNode(t, hc, "pw").editableCold()
	apply := func(where string, cfg config, edit func()) {
		t.Helper()
		hc.app.Batch(func() {
			edit()
			target.Set(cfg)
		})
		hc.SettleSync()
		assertFrameOracle(t, hc, where)
		if state.PeekText() != cfg.text || ec.obscured != (cfg.secure && !cfg.reveal) || ec.publishedSecure != cfg.secure {
			t.Fatalf("%s: text=%q obscured=%v published=%v", where, state.PeekText(), ec.obscured, ec.publishedSecure)
		}
		assertPaintedText(t, hc, ec, ec.obscured, secureTestClusters(cfg.text))
		assertNoVerifyErr(t, hc)
	}
	mod := modKeyForOS(runtime.GOOS)
	apply("accept and reveal", config{secure: true, reveal: true, text: "one twox"}, func() { hc.win.sendText("x") })
	apply("reject and obscure", config{secure: true, text: "one twox"}, func() { hc.win.sendText("y") })
	apply("rewrite and weaken", config{text: "other"}, func() { hc.win.sendText("z") })
	apply("undo and strengthen", config{secure: true, text: "one twox"}, func() { hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod}) })
	apply("redo and reveal", config{secure: true, reveal: true, text: "other"}, func() { hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod | ModifierShift}) })
}

func TestSecureEditingKeysStillWork(t *testing.T) {
	pair := newSecurePair(t, true)
	mod := modKeyForOS(runtime.GOOS)
	heldPaste(t, pair.hc)(platform.ClipboardData{Text: "X", HasText: true}, nil)
	pair.hc.Settle()
	for _, step := range []struct {
		event KeyEvent
		want  string
	}{
		{KeyEvent{}, "ab cdX"},
		{KeyEvent{Key: "z", Modifiers: mod}, "ab cd"},
		{KeyEvent{Key: "z", Modifiers: mod | ModifierShift}, "ab cdX"},
	} {
		if step.event.Key != "" {
			pair.hc.win.sendKey(step.event)
		}
		if got := pair.stateA.PeekText(); got != step.want {
			t.Fatalf("after %+v: %q, want %q", step.event, got, step.want)
		}
	}
}

func TestSecureCutRechecks(t *testing.T) {
	flipSecure := func(hc *headlessCore, node *RenderNode, roundTrip bool) {
		ec := node.editableCold()
		ec.spec.Secure = true
		ec.syncSecureDeclaration(hc.win.pipeline.tree, node)
		if roundTrip {
			ec.spec.Secure = false
			ec.syncSecureDeclaration(hc.win.pipeline.tree, node)
		}
	}
	for _, stage := range []string{"filter", "clipboard"} {
		for _, action := range []string{"none", "secure", "roundtrip", "focus"} {
			t.Run(stage+"/"+action, func(t *testing.T) {
				state := NewTextFieldState("hello")
				var hc *headlessCore
				var node *RenderNode
				armed := false
				react := func() {
					if !armed {
						return
					}
					armed = false
					switch action {
					case "secure", "roundtrip":
						flipSecure(hc, node, action == "roundtrip")
					case "focus":
						hc.win.requestFocusNode(mustLayerNode(t, hc, "other").id)
					}
				}
				hc = newIMEHeadless(t, Column(
					EditableText(EditableTextSpec{State: state, InputFilter: func(change TextEditChange) (string, TextSelection, bool) {
						if stage == "filter" {
							react()
						}
						return change.NewText, change.NewSelection, true
					}}).ID("pw").Style(imeFieldStyle()),
					Div().ID("other").Focusable(true).Style(imeFieldStyle()),
				), 260, 120)
				focusEditableByID(t, hc, "pw")
				node = mustLayerNode(t, hc, "pw")
				state.SetSelection(TextSelection{Focus: 5})
				hc.SettleSync()
				writes := 0
				hc.app.OnClipboardChange(func(DataFormat) {
					writes++
					if stage == "clipboard" {
						react()
					}
				})
				armed = true
				hc.win.sendKey(KeyEvent{Key: "x", Modifiers: modKeyForOS(runtime.GOOS)})
				wantText, wantWrites := "hello", 1
				if action == "none" {
					wantText = ""
				} else if stage == "filter" {
					wantWrites = 0
				}
				if armed || state.PeekText() != wantText || writes != wantWrites {
					t.Fatalf("armed=%v text=%q writes=%d, want %q and %d", armed, state.PeekText(), writes, wantText, wantWrites)
				}
			})
		}
	}
}

func TestSecureWordOperationsCoverDocument(t *testing.T) {
	const doc = "ab cd ef"
	word := wordModForOS(runtime.GOOS)
	for _, reveal := range []bool{false, true} {
		t.Run(fmt.Sprintf("reveal=%v", reveal), func(t *testing.T) {
			state := NewTextFieldState(doc)
			hc := newManualClockEditableHC(secureFieldRoot(func(*Cx) EditableTextSpec {
				return EditableTextSpec{State: state, Secure: true, RevealText: reveal}
			}, nil, imeFieldStyle()), 260, 100, 1)
			defer hc.Close()
			focusEditableByID(t, hc, "pw")
			for _, tc := range []struct {
				key              KeyName
				hidden, revealed string
				hiddenCaret      int
				revealedCaret    int
			}{
				{KeyLeft, doc, doc, 0, 3},
				{KeyRight, doc, doc, len(doc), 5},
				{KeyBackspace, "d ef", "ab d ef", 0, 3},
				{KeyDelete, "ab c", "ab c ef", 4, 4},
			} {
				state.SetText(doc)
				state.SetSelection(CollapsedSelection(4))
				hc.win.sendKey(KeyEvent{Key: tc.key, Modifiers: word})
				wantText, wantCaret := tc.hidden, tc.hiddenCaret
				if reveal {
					wantText, wantCaret = tc.revealed, tc.revealedCaret
				}
				if state.PeekText() != wantText || state.PeekSelection() != CollapsedSelection(wantCaret) {
					t.Errorf("%s: text=%q sel=%+v, want %q at %d", tc.key, state.PeekText(), state.PeekSelection(), wantText, wantCaret)
				}
			}
			state.SetText(doc)
			hc.SettleSync()
			n := mustLayerNode(t, hc, "pw")
			pos := singleLineCaretPoint(hc, n, 4)
			sendEditMouseDown(hc, pos, ModifierNone, 1)
			sendEditMouseUp(hc, pos)
			sendEditMouseDown(hc, pos, ModifierNone, 2)
			want := TextRange{End: len(doc)}
			if reveal {
				want = TextRange{Start: 3, End: 5}
			}
			if got := state.PeekSelection().Range(); got != want {
				t.Fatalf("double click selected %+v, want %+v", got, want)
			}
			end := singleLineCaretPoint(hc, n, 7)
			sendEditMouseMove(hc, end)
			if reveal {
				want.End = len(doc)
			}
			if got := state.PeekSelection().Range(); got != want {
				t.Fatalf("word drag selected %+v, want %+v", got, want)
			}
			sendEditMouseUp(hc, end)
			assertSettledOracle(t, hc, "word operations")
		})
	}
	if got := editablePrevWordBoundary(doc, 4, false); got != 3 {
		t.Fatalf("plain previous word = %d", got)
	}
	if got := editableNextWordBoundary(doc, 4, false); got != 5 {
		t.Fatalf("plain next word = %d", got)
	}
}

func TestSecurePreeditAndQueryLayoutsStayObscured(t *testing.T) {
	state := NewTextFieldState("ab")
	hc := newIMEHeadless(t, secureFieldRoot(func(*Cx) EditableTextSpec {
		return EditableTextSpec{State: state, Secure: true}
	}, nil, imeFieldStyle()), 260, 100)
	focusEditableByID(t, hc, "pw")
	n := mustLayerNode(t, hc, "pw")
	ec := n.editableCold()
	p := hc.pipeline()
	env := p.textLayoutEnv(ec.textScaleFixed)
	key := ec.makeLayoutKey(1, 0, false, false, env)
	comp := imeCompView{active: true, text: "ni", selEnd: 2, rev: 9}
	p.resolveSingleLineEditable(ec, comp, key, editableContentRect(n), 1, false, true, false, env)
	assertBulletParagraph(t, hc, ec, ec.preedit.para, 4)
	ec.preedit = nil

	hc.win.populateIMEQueryCache(ec, ec.frameDocView(), &imeComposition{active: true, text: "ni"}, imeQueryCacheKey{layoutKey: key}, 0, 1, false, false, env)
	assertBulletParagraph(t, hc, ec, hc.win.ime.queryCache.para, 4)
	if len(hc.win.ime.queryCache.breakMap) != 4 {
		t.Fatalf("query breakMap has %d entries", len(hc.win.ime.queryCache.breakMap))
	}
	hc.win.ime.queryCache.clear()
	assertSettledOracle(t, hc, "preedit")
}

func TestSecureHelperGuards(t *testing.T) {
	for _, n := range []*RenderNode{nil, {}, {cold: &nodeCold{}}} {
		if editableDeclaredSecure(n) || editableIsSecure(n) {
			t.Fatalf("node %+v is secure", n)
		}
	}

	pair := newSecurePair(t, false)
	w := pair.hc.win
	tree := w.pipeline.tree
	nodeA := tree.arena.resolve(pair.idA)
	idB := mustLayerNode(t, pair.hc, "b").id
	for _, tc := range []struct {
		name   string
		tree   *treeStore
		key    string
		target *RenderNode
	}{
		{"nil tree", nil, "a", nodeA},
		{"no published tree", newTreeStore(NewApp()), "a", nodeA},
		{"nil target", tree, "a", nil},
		{"missing key", tree, "missing", nodeA},
		{"other node", tree, "b", nodeA},
		{"plain node", tree, "a", nodeA},
	} {
		if got := actNodeCap(tc.tree, tc.key, tc.target, agentOpSetValue); got != corebridge.AgentCapMutate {
			t.Errorf("%s: capability = %d, want mutate", tc.name, got)
		}
	}
	pair.toggle(pair.secureB)
	if got := actNodeCap(tree, "b", nodeA, agentOpSetValue); got != corebridge.AgentCapMutate {
		t.Errorf("secure state of another node applied: %d", got)
	}

	(*Window)(nil).invalidateActiveEditPasteForNode(pair.idA)
	epoch := w.focus.activeEdit.pasteEpoch
	w.invalidateActiveEditPasteForNode(0)
	w.invalidateActiveEditPasteForNode(idB)
	if w.focus.activeEdit.pasteEpoch != epoch {
		t.Fatal("foreign paste invalidation advanced the epoch")
	}
	w.invalidateActiveEditPasteForNode(pair.idA)
	if w.focus.activeEdit.pasteEpoch == epoch {
		t.Fatal("paste invalidation did not advance the epoch")
	}

	(*inputRouter)(nil).invalidateEditablePointerForNode(pair.idA)
	sendEditMouseDown(pair.hc, singleLineCaretPoint(pair.hc, nodeA, 1), ModifierNone, 1)
	w.input.invalidateEditablePointerForNode(0)
	w.input.invalidateEditablePointerForNode(idB)
	if !w.input.editable.drag.active || w.input.editable.lastClick.count == 0 {
		t.Fatal("foreign pointer invalidation ended the gesture")
	}
	w.input.invalidateEditablePointerForNode(pair.idA)
	if w.input.editable.drag.active || w.input.editable.lastClick.count != 0 {
		t.Fatal("pointer invalidation kept the gesture")
	}
}

func TestSecureOracleCloneAndMismatch(t *testing.T) {
	source := &RenderNode{cold: &nodeCold{editable: &editableCold{
		spec:           EditableTextSpec{Secure: true, RevealText: true},
		declaredSecure: true, publishedSecure: true, obscured: true, secureGen: 7,
	}}}
	clone := func() *RenderNode {
		dst := &RenderNode{}
		clonePreFrameCold(newTreeStore(NewApp()), source, dst)
		return dst
	}
	if err := compareNodeEditable("secure", source, clone()); err != nil {
		t.Fatalf("clone differs: %v", err)
	}
	for name, mutate := range map[string]func(*editableCold){
		"spec.Secure":     func(ec *editableCold) { ec.spec.Secure = false },
		"spec.RevealText": func(ec *editableCold) { ec.spec.RevealText = false },
		"declaredSecure":  func(ec *editableCold) { ec.declaredSecure = false },
		"publishedSecure": func(ec *editableCold) { ec.publishedSecure = false },
		"obscured":        func(ec *editableCold) { ec.obscured = false },
		"secureGen":       func(ec *editableCold) { ec.secureGen++ },
	} {
		ref := clone()
		mutate(ref.cold.editable)
		if err := compareNodeEditable("secure", source, ref); err == nil || !strings.Contains(err.Error(), "secure editable mismatch") {
			t.Errorf("%s: mismatch error = %v", name, err)
		}
	}
}
