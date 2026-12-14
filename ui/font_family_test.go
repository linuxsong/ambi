package ui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func TestStyleAndTextStyleExactLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("exact 64-bit struct size and offset assertions apply to default 64-bit builds")
	}

	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Style", unsafe.Sizeof(Style{}), 312},
		{"textStyle", unsafe.Sizeof(textStyle{}), 48},
		{"DivElement", unsafe.Sizeof(DivElement{}), 992},
		{"TextElement", unsafe.Sizeof(TextElement{}), 600},
		{"SelectElement", unsafe.Sizeof(SelectElement{}), 600},
		{"CheckboxElement", unsafe.Sizeof(CheckboxElement{}), 592},
		{"ButtonElement", unsafe.Sizeof(ButtonElement{}), 632},
		{"ImageElement", unsafe.Sizeof(ImageElement{}), 560},
		{"IconElement", unsafe.Sizeof(IconElement{}), 568},
		{"nodeBuild", unsafe.Sizeof(nodeBuild{}), 872},
		{"node", unsafe.Sizeof(node{}), 232},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s size = %d, want %d", c.name, c.got, c.want)
		}
	}

	offsets := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Style.fontFamily", unsafe.Offsetof(Style{}.fontFamily), 268},
		{"Style.textAlign", unsafe.Offsetof(Style{}.textAlign), 270},
		{"Style.truncate", unsafe.Offsetof(Style{}.truncate), 271},
		{"Style.underline", unsafe.Offsetof(Style{}.underline), 272},
		{"Style.overflowWrap", unsafe.Offsetof(Style{}.overflowWrap), 273},
		{"Style.textScaleFixed", unsafe.Offsetof(Style{}.textScaleFixed), 274},
		{"Style.textRole", unsafe.Offsetof(Style{}.textRole), 275},
		{"Style.transition", unsafe.Offsetof(Style{}.transition), 276},
		{"Style.delay", unsafe.Offsetof(Style{}.delay), 280},
		{"Style.cursor", unsafe.Offsetof(Style{}.cursor), 284},
		{"Style.ease", unsafe.Offsetof(Style{}.ease), 285},
		{"Style.motion", unsafe.Offsetof(Style{}.motion), 288},
		{"textStyle.lineHeight", unsafe.Offsetof(textStyle{}.lineHeight), 20},
		{"textStyle.maxLines", unsafe.Offsetof(textStyle{}.maxLines), 24},
		{"textStyle.weight", unsafe.Offsetof(textStyle{}.weight), 32},
		{"textStyle.lang", unsafe.Offsetof(textStyle{}.lang), 34},
		{"textStyle.family", unsafe.Offsetof(textStyle{}.family), 36},
		{"textStyle.align", unsafe.Offsetof(textStyle{}.align), 38},
		{"textStyle.truncate", unsafe.Offsetof(textStyle{}.truncate), 39},
		{"textStyle.overflowWrap", unsafe.Offsetof(textStyle{}.overflowWrap), 40},
		{"textStyle.layoutDirection", unsafe.Offsetof(textStyle{}.layoutDirection), 41},
		{"textStyle.overflowWrapSet", unsafe.Offsetof(textStyle{}.overflowWrapSet), 42},
		{"textStyle.fixedTextScale", unsafe.Offsetof(textStyle{}.fixedTextScale), 43},
	}
	for _, o := range offsets {
		if o.got != o.want {
			t.Errorf("%s offset = %d, want %d", o.name, o.got, o.want)
		}
	}

	if sFontFamily != uint64(1)<<48 || sOverflowWrap != uint64(1)<<49 || sTextScaleFixed != uint64(1)<<50 || sTextRole != uint64(1)<<51 {
		t.Fatalf("unexpected set[1] text bits: sFontFamily=%#x sOverflowWrap=%#x sTextScaleFixed=%#x sTextRole=%#x",
			sFontFamily, sOverflowWrap, sTextScaleFixed, sTextRole)
	}
}

func TestFontFamiliesComparableAndInternerBounds(t *testing.T) {
	a := FontFamilies("Inter", FontSansSerif)
	b := FontFamilies("inter", "Sans-Serif")
	c := FontFamilies(" Inter ", "", " SANS-SERIF ")
	if a == (FontFamily{}) || a != b || a != c {
		t.Fatalf("canonicalized families must compare equal: a=%+v b=%+v c=%+v", a, b, c)
	}
	// Each argument is one family name; commas and quotes are not parsed.
	if FontFamilies("Inter, sans-serif") == a || FontFamilies(`"Inter"`, FontSansSerif) == a {
		t.Fatal("a comma list or a quoted name must not equal the two-name list")
	}
	if empty := FontFamilies("", "  "); empty != (FontFamily{}) {
		t.Fatalf("empty FontFamilies = %+v, want zero", empty)
	}
	d := FontFamilies(FontSerif)
	if a == d {
		t.Fatalf("distinct families compared equal: %+v vs %+v", a, d)
	}

	// Comparable as map key and inside Theme.
	seen := map[FontFamily]string{a: "body", d: "serif"}
	if seen[b] != "body" || seen[FontFamilies("SERIF")] != "serif" {
		t.Fatalf("FontFamily map lookup mismatch: %+v", seen)
	}
	t1, t2 := *LightTheme(), *LightTheme()
	t1.FontFamily = a
	t2.FontFamily = b
	if t1 != t2 {
		t.Fatal("Theme with equal FontFamily did not compare equal")
	}
	t2.FontFamily = d
	if t1 == t2 {
		t.Fatal("Theme with distinct FontFamily compared equal")
	}

	// Verify capacity limit and cap+1 graceful degradation on an isolated interner.
	interner := &familyInterner{limit: 3}
	if got := interner.intern(""); got != 0 {
		t.Fatalf("empty intern = %d, want 0", got)
	}
	if got := interner.lookup(0); got != "" {
		t.Fatalf("lookup(0) = %q, want empty", got)
	}
	if got := interner.lookup(1); got != "" {
		t.Fatalf("lookup(1) on uninitialized interner = %q, want empty", got)
	}
	id1 := interner.intern("f1")
	id2 := interner.intern("f2")
	id3 := interner.intern("f3") // cap
	if id1 != 1 || id2 != 2 || id3 != 3 {
		t.Fatalf("interned IDs = [%d %d %d], want [1 2 3]", id1, id2, id3)
	}
	if repeat := interner.intern("f2"); repeat != id2 {
		t.Fatalf("repeat intern = %d, want %d", repeat, id2)
	}
	if over := interner.intern("f4"); over != 0 { // cap+1
		t.Fatalf("cap+1 intern = %d, want 0", over)
	}
	if interner.lookup(id3) != "f3" || interner.lookup(4) != "" {
		t.Fatalf("lookup after cap+1 = (%q, %q)", interner.lookup(id3), interner.lookup(4))
	}

	// Pre-reserved generic families survive cap and cap+1 exhaustion.
	reserved := newFamilyInterner(6)
	for i, g := range [4]string{FontSansSerif, FontSerif, FontMonospace, FontSystemUI} {
		if id := reserved.intern(g); id != familyID(i+1) {
			t.Fatalf("pre-reserved %q = %d, want %d", g, id, i+1)
		}
	}
	if got := reserved.intern("extra1"); got != 5 {
		t.Fatalf("reserved extra1 = %d, want 5", got)
	}
	if got := reserved.intern("extra2"); got != 6 { // cap
		t.Fatalf("reserved extra2 = %d, want 6", got)
	}
	if got := reserved.intern("extra3"); got != 0 { // cap+1
		t.Fatalf("reserved extra3 = %d, want 0", got)
	}
	for i, g := range [4]string{FontSansSerif, FontSerif, FontMonospace, FontSystemUI} {
		if id := reserved.intern(g); id != familyID(i+1) {
			t.Fatalf("pre-reserved %q failed after cap+1: got %d, want %d", g, id, i+1)
		}
	}
	if monoFamilyID() == 0 || monoFamilyID() != FontFamilies(FontMonospace).id {
		t.Fatalf("monoFamilyID() = %d, FontFamilies(FontMonospace).id = %d", monoFamilyID(), FontFamilies(FontMonospace).id)
	}
	unboundedLimit := &familyInterner{limit: -1}
	if got := unboundedLimit.intern("fallback-limit"); got != 1 || unboundedLimit.lookup(1) != "fallback-limit" {
		t.Fatalf("negative limit interner = %d / %q, want 1 / fallback-limit", got, unboundedLimit.lookup(1))
	}

	// Concurrent interning and lookup must stay race-free.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 32 {
				f := FontFamilies("ConcurrentFam", string(rune('a'+(i+g)%10)), FontSansSerif)
				if f == (FontFamily{}) || f.id.String() == "" {
					t.Errorf("concurrent FontFamilies failed: %+v", f)
				}
			}
		}(g)
	}
	wg.Wait()

	// Style setters for FontFamily / Mono / OverflowWrap allocate 0 bytes.
	_ = monoFamilyID()
	if allocs := testing.AllocsPerRun(100, func() {
		var s Style
		s.FontFamily(a).OverflowWrap(OverflowWrapBreakWord).Mono().OverflowWrap(OverflowWrapAnywhere)
	}); allocs != 0 {
		t.Fatalf("hot Style fontFamily/overflowWrap allocated %v times, want 0", allocs)
	}
}

func TestWeightConstantsAndMonoIsMonospaceFamily(t *testing.T) {
	if Thin != 100 || ExtraLight != 200 || Light != 300 || Regular != 400 ||
		Medium != 500 || Semibold != 600 || Bold != 700 || ExtraBold != 800 || Heavy != 900 {
		t.Fatal("Weight constant numeric values mismatch")
	}

	var sMono, sExplicit Style
	sMono.Mono()
	sExplicit.FontFamily(FontFamilies(FontMonospace))
	if sMono != sExplicit {
		t.Fatalf("Mono() style %+v != FontFamily(FontMonospace) %+v", sMono, sExplicit)
	}
	if sMono.set[1]&sFontFamily == 0 || sMono.set[0] != 0 {
		t.Fatalf("Mono() set bits = %#x, want only sFontFamily in set[1]", sMono.set)
	}

	// Last declaration wins between Mono and FontFamily on Style and TextSpan.
	custom := FontFamilies("CustomFam", FontSansSerif)
	var a, b Style
	a.Mono().FontFamily(custom)
	b.FontFamily(custom).Mono()
	if a.fontFamily != custom.id || b.fontFamily != monoFamilyID() {
		t.Fatalf("override order wrong: a=%d (want %d), b=%d (want %d)", a.fontFamily, custom.id, b.fontFamily, monoFamilyID())
	}

	sp1 := Span("x").Mono().FontFamily(custom)
	sp2 := Span("x").FontFamily(custom).Mono()
	if sp1.family != custom.id || sp2.family != monoFamilyID() {
		t.Fatalf("TextSpan override order wrong: sp1=%d sp2=%d", sp1.family, sp2.family)
	}
	if Span("x").Mono().family != Span("x").FontFamily(FontFamilies(FontMonospace)).family {
		t.Fatal("TextSpan.Mono() != TextSpan.FontFamily(FontMonospace)")
	}

	// Rendering equivalence: Text.Mono() and Text.FontFamily(FontFamilies(FontMonospace))
	// produce identical widths, noticeably wider for narrow glyphs than default sans-serif.
	v2 := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Text("iiiiiiiiii").ID("sans"),
			Text("iiiiiiiiii").ID("mono").Mono(),
			Text("iiiiiiiiii").ID("fam").FontFamily(FontFamilies(FontMonospace)),
			Div().Mono().Child(Text("iiiiiiiiii").ID("override_sans").FontFamily(FontFamilies(FontSansSerif))),
		)
	})
	h := NewHeadless(v2, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	wSans := h.Find("root/sans").Bounds[2]
	wMono := h.Find("root/mono").Bounds[2]
	wFam := h.Find("root/fam").Bounds[2]
	wOver := h.Find("root/override_sans").Bounds[2]
	if wMono != wFam {
		t.Fatalf("Mono width %v != FontFamily(FontMonospace) width %v", wMono, wFam)
	}
	if !(wMono > wSans) {
		t.Fatalf("monospace width %v not wider than sans-serif %v for 'iiiiiiiiii'", wMono, wSans)
	}
	if wOver != wSans {
		t.Fatalf("explicit sans-serif override inside Mono() width %v != %v", wOver, wSans)
	}
}

func TestFontFamilyInherits(t *testing.T) {
	mono := FontFamilies(FontMonospace)
	sans := FontFamilies(FontSansSerif)
	custom := FontFamilies("CustomInherits", FontSerif)

	useZeroReset := false
	v := newView(func(*Cx) Element {
		child := Text("iiiiiiii").ID("child")
		if useZeroReset {
			child.FontFamily(FontFamily{})
		}
		hoverBtn := Text("iiiiiiii").ID("hover").FontFamily(sans).
			HoverStyle(func(s *Style) { s.FontFamily(mono) })
		return Div().ID("root").Column().AlignItems(Start).FontFamily(mono).Child(
			Text("iiiiiiii").ID("inherited"),
			child,
			Text("iiiiiiii").ID("overridden").FontFamily(sans),
			Rich(
				Span("iiiiiiii"),
			).ID("rich_inherit"),
			Rich(
				Span("iiiiiiii").FontFamily(sans),
			).ID("rich_override"),
			TextField("tf", ""),
			Div().FontFamily(custom).Child(Text("abc").ID("custom_fallback")),
			hoverBtn,
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	wInherited := h.Find("root/inherited").Bounds[2]
	wOverridden := h.Find("root/overridden").Bounds[2]
	wRichInh := h.Find("root/rich_inherit").Bounds[2]
	wRichOver := h.Find("root/rich_override").Bounds[2]
	if wInherited != wRichInh {
		t.Fatalf("rich text did not inherit family: plain=%v rich=%v", wInherited, wRichInh)
	}
	if wOverridden != wRichOver || !(wInherited > wOverridden) {
		t.Fatalf("override width mismatch: inherited=%v overridden=%v richOver=%v", wInherited, wOverridden, wRichOver)
	}
	h.do(func() {
		if got := h.w.presented.byID.get("root/tf").ts.family; got != mono.id {
			t.Fatalf("TextField inherited family = %d, want %d", got, mono.id)
		}
		if got := h.w.presented.byID.get("root/custom_fallback").ts.family; got != custom.id {
			t.Fatalf("custom_fallback family = %d, want %d", got, custom.id)
		}
	})

	// Style.FontFamily(FontFamily{}) and empty FontFamilies() clear sFontFamily and restore inheritance.
	var sCleared, sClearedEmpty Style
	sCleared.Mono().FontFamily(FontFamily{})
	sClearedEmpty.Mono().FontFamily(FontFamilies())
	if sCleared.fontFamily != 0 || sCleared.set[1]&sFontFamily != 0 {
		t.Fatalf("Mono().FontFamily(FontFamily{}) did not clear declaration: family=%d set1=%#x", sCleared.fontFamily, sCleared.set[1])
	}
	if sClearedEmpty != sCleared {
		t.Fatalf("Mono().FontFamily(FontFamilies()) != Mono().FontFamily(FontFamily{})")
	}

	// Setting FontFamily(FontFamily{}) on a child preserves parent font; overriding requires FontFamilies(FontSansSerif).
	update(h, v, func() { useZeroReset = true })
	noErrors(t, h)
	if got := h.Find("root/child").Bounds[2]; got != wInherited {
		t.Fatalf("zero FontFamily width = %v, want inherited mono %v", got, wInherited)
	}
	h.do(func() {
		n := h.w.presented.byID.get("root/child")
		if n.ts.family != mono.id || n.style.set[1]&sFontFamily != 0 {
			t.Fatalf("zero FontFamily on child broke inheritance: family=%d set1=%#x", n.ts.family, n.style.set[1])
		}
	})

	// Test .Mono().FontFamily(FontFamily{}) restores ancestor inheritance at runtime.
	vRestore := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).FontFamily(mono).Child(
			Text("iiiiiiii").ID("mono_then_zero").Mono().FontFamily(FontFamily{}),
			Text("iiiiiiii").ID("explicit_sans").FontFamily(FontFamilies(FontSansSerif)),
		)
	})
	hRestore := NewHeadless(vRestore, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer hRestore.Close()
	noErrors(t, hRestore)
	if got := hRestore.Find("root/mono_then_zero").Bounds[2]; got != wInherited {
		t.Fatalf("Mono().FontFamily(FontFamily{}) inside mono parent = %v, want %v", got, wInherited)
	}
	if got := hRestore.Find("root/explicit_sans").Bounds[2]; got != wOverridden {
		t.Fatalf("explicit FontFamilies(FontSansSerif) inside mono parent = %v, want %v", got, wOverridden)
	}

	// HoverStyle changing FontFamily must trigger full build (not paint-only) and update width.
	wHoverBefore := h.Find("root/hover").Bounds[2]
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	wHoverAfter := h.Find("root/hover").Bounds[2]
	if !(wHoverAfter > wHoverBefore) {
		t.Fatalf("HoverStyle FontFamily did not resize text: before=%v after=%v", wHoverBefore, wHoverAfter)
	}
	h.do(func() {
		if h.w.presented.repainted {
			t.Fatal("FontFamily change on HoverStyle falsely took paint-only fast path")
		}
	})
}

func TestThemeFontFamilyOverlays(t *testing.T) {
	monoData := renameTTFFamily(t, gomono.TTF, "OverlayTestFont")
	overlayFam := FontFamilies("OverlayTestFont", FontSansSerif)

	comboVal := ""
	canvasTextW := float32(0)
	var measuredDefault, measuredExplicit Size

	v := newView(func(cx *Cx) Element {
		measuredDefault = cx.MeasureText("iiiiiiiiii", TextStyle{})
		measuredExplicit = cx.MeasureText("iiiiiiiiii", TextStyle{Family: FontFamilies(FontSansSerif)})
		items := []string{"iiiiiiiiii", "other"}
		el := Div().ID("root").Column().AlignItems(Start).Gap(4).Child(
			Text("iiiiiiiiii").ID("plain"),
			Combobox("combo", comboVal, items).OnChange(func(_ *Cx, s string) { comboVal = s }),
			Canvas(func(p *Painter) {
				canvasTextW, _ = p.MeasureText("iiiiiiiiii", TextStyle{})
				p.DrawText(0, 12, "iiiiiiiiii", TextStyle{})
			}).ID("canvas").Width(200).Height(30),
			Canvas(func(p *Painter) {
				p.DrawText(0, 12, "iiiiiiiiii", TextStyle{Family: FontFamilies(FontSansSerif)})
			}).ID("canvas_override").Width(200).Height(30),
		)
		return el
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	wPlainBefore := h.Find("root/plain").Bounds[2]
	canvasBefore := canvasTextW
	measuredBefore := measuredDefault

	h.Run(func(a *App) {
		if _, err := a.RegisterFont(monoData); err != nil {
			t.Fatal(err)
		}
		th := LightTheme()
		th.FontFamily = overlayFam
		a.SetTheme(th)
	})
	noErrors(t, h)

	wPlainAfter := h.Find("root/plain").Bounds[2]
	if !(wPlainAfter > wPlainBefore) {
		t.Fatalf("Theme.FontFamily did not widen plain text: before=%v after=%v", wPlainBefore, wPlainAfter)
	}
	if !(canvasTextW > canvasBefore) {
		t.Fatalf("Canvas TextStyle{} did not inherit Theme.FontFamily: before=%v after=%v", canvasBefore, canvasTextW)
	}
	if !(measuredDefault.Width > measuredBefore.Width) || measuredExplicit.Width != measuredBefore.Width {
		t.Fatalf("Cx.MeasureText mismatch: default %v->%v explicit=%v", measuredBefore, measuredDefault, measuredExplicit)
	}

	// Combobox overlay inherits Theme.FontFamily via deferredLayer root textStyle.
	h.Focus("root/combo")
	h.Type("i")
	h.do(func() {
		sug := h.w.presented.byID.get("root/combo/suggestions/0")
		if sug == nil {
			t.Fatal("combobox suggestions overlay did not open")
		}
		if sug.ts.family != overlayFam.id {
			t.Fatalf("combobox overlay inherited family = %d, want %d", sug.ts.family, overlayFam.id)
		}
	})

	// Editor completion inherits Theme.FontFamily on root layer and editor's family on labels.
	edFam := FontFamilies("OverlayTestFont")
	edVal := "ii"
	vEd := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Editor("ed", edVal).OnChange(func(_ *Cx, s string) { edVal = s }).FontFamily(edFam).Width(200).Height(100).
				Complete(func(_ *Cx, r *CompletionRequest) {
					r.Show([]Completion{{Label: "iiiiiiiiii", Detail: "detail", To: r.Caret}})
				}),
		)
	})
	hEd := NewHeadless(vEd, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer hEd.Close()
	hEd.Run(func(a *App) {
		if _, err := a.RegisterFont(monoData); err != nil {
			t.Fatal(err)
		}
		th := LightTheme()
		th.FontFamily = FontFamilies(FontSansSerif)
		a.SetTheme(th)
	})
	hEd.Click("root/ed")
	hEd.Type("i")
	noErrors(t, hEd)
	hEd.do(func() {
		row := hEd.w.presented.byID.get("root/ed/completions/0")
		if row == nil || len(row.children) < 2 {
			t.Fatalf("editor completion popup row missing: %+v", row)
		}
		if got := row.children[0].ts.family; got != edFam.id {
			t.Fatalf("completion label family = %d, want editor family %d", got, edFam.id)
		}
		if got := row.children[1].ts.family; got != FontFamilies(FontSansSerif).id {
			t.Fatalf("completion detail family = %d, want theme family %d", got, FontFamilies(FontSansSerif).id)
		}
	})
}

func TestRegisterFontRelayout(t *testing.T) {
	// RegisterFont error wrapping and nil safety.
	var nilApp *App
	if _, err := nilApp.RegisterFont(gomedium.TTF); err == nil || !strings.HasPrefix(err.Error(), "ui: register font:") {
		t.Fatalf("nil App.RegisterFont err = %v, want 'ui: register font:' prefix", err)
	}

	const sample = "iiiiiiiiii MMMMMM 0123456789"
	targetFam := FontFamilies("Go Medium", FontSansSerif)
	memoBuilds := 0
	var measured Size

	// Reused child view + element memo + Cx.MeasureText to prove all caches invalidate.
	reusedChild := newView(func(cx *Cx) Element {
		memoBuilds++
		measured = cx.MeasureText(sample, TextStyle{Family: targetFam})
		return Div().ID("box").Column().AlignItems(Start).Child(
			Text(sample).ID("memo_text").FontFamily(targetFam),
		)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Text(sample).ID("direct").FontFamily(targetFam),
			Embed(reusedChild),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 500, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if _, err := h.App().RegisterFont([]byte("not a font")); err == nil || !strings.HasPrefix(err.Error(), "ui: register font:") {
		t.Fatalf("invalid font err = %v, want 'ui: register font:' prefix", err)
	}

	directBefore := h.Find("root/direct").Bounds[2]
	memoBefore := h.Find("root/box/memo_text").Bounds[2]
	measuredBefore := measured
	buildsBefore := memoBuilds
	var genBefore uint64
	h.do(func() { genBefore = h.App().fonts.Generation() })

	// Register gofont/gomedium bytes without manually calling Notify/Resize.
	var fams []string
	var err error
	h.Run(func(a *App) {
		fams, err = a.RegisterFont(gomedium.TTF)
	})
	h.Settle()
	noErrors(t, h)
	if err != nil {
		t.Fatalf("RegisterFont(gomedium.TTF): %v", err)
	}
	if len(fams) == 0 || fams[0] != "Go Medium" {
		t.Fatalf("registered families = %v, want [Go Medium]", fams)
	}
	var genAfter uint64
	h.do(func() { genAfter = h.App().fonts.Generation() })
	if genAfter == genBefore {
		t.Fatal("FontSystem generation did not advance after registering gomedium")
	}

	directAfter := h.Find("root/direct").Bounds[2]
	memoAfter := h.Find("root/box/memo_text").Bounds[2]
	if directAfter == directBefore || memoAfter == memoBefore {
		t.Fatalf("widths did not change after RegisterFont(gomedium): direct %v->%v, memo %v->%v",
			directBefore, directAfter, memoBefore, memoAfter)
	}
	if measured == measuredBefore {
		t.Fatalf("Cx.MeasureText width did not update after RegisterFont: %v", measured)
	}
	if memoBuilds == buildsBefore {
		t.Fatal("reused child view did not re-render/relayout after RegisterFont")
	}

	// Re-registering identical bytes is idempotent and does not advance generation or relayout.
	buildsStable := memoBuilds
	h.Run(func(a *App) {
		fams, err = a.RegisterFont(gomedium.TTF)
	})
	h.Settle()
	if err != nil {
		t.Fatalf("duplicate RegisterFont: %v", err)
	}
	var genRepeat uint64
	h.do(func() { genRepeat = h.App().fonts.Generation() })
	if genRepeat != genAfter {
		t.Fatalf("duplicate RegisterFont advanced generation %d -> %d", genAfter, genRepeat)
	}
	if memoBuilds != buildsStable {
		t.Fatalf("duplicate RegisterFont needlessly rerendered reused view (%d -> %d)", buildsStable, memoBuilds)
	}

	// Verify RegisterFont replaces a face of same family/weight/width/slant.
	customReplaceA := renameTTFFamily(t, goregular.TTF, "ReplaceMe")
	customReplaceB := renameTTFFamily(t, gomono.TTF, "ReplaceMe")
	repFam := FontFamilies("ReplaceMe", FontSansSerif)
	vRep := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Text("iiiiiiiiii").ID("t").FontFamily(repFam),
		)
	})
	hRep := NewHeadless(vRep, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer hRep.Close()
	hRep.Run(func(a *App) {
		if _, err := a.RegisterFont(customReplaceA); err != nil {
			t.Fatal(err)
		}
	})
	hRep.Settle()
	wA := hRep.Find("root/t").Bounds[2]
	hRep.Run(func(a *App) {
		if _, err := a.RegisterFont(customReplaceB); err != nil {
			t.Fatal(err)
		}
	})
	hRep.Settle()
	wB := hRep.Find("root/t").Bounds[2]
	if !(wB > wA) {
		t.Fatalf("replacing face did not relayout with new metrics: wA=%v wB=%v", wA, wB)
	}
}

func TestRegisterFontNameWithComma(t *testing.T) {
	for _, tc := range []struct {
		name, fontName, returned, canon string
	}{
		{"comma", "Acme, Inc.", "Acme, Inc.", "acme, inc."},
		// Name records may carry control characters (go-text keeps a trailing
		// NUL); registration, the returned name and queries normalize alike.
		{"trailing-nul", "Foo\x00", "Foo", "foo"},
		{"embedded-tab", "Tab\tName", "Tab Name", "tab name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ttf := renameTTFFamily(t, gomono.TTF, tc.fontName)
			var names []string
			var fam FontFamily
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Text("iiiiiiii").ID("named").FontFamily(fam),
					Text("iiiiiiii").ID("mono").Mono(),
					Text("iiiiiiii").ID("sans"),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) {
				var err error
				if names, err = a.RegisterFont(ttf); err != nil {
					t.Fatal(err)
				}
			})
			if len(names) != 1 || names[0] != tc.returned {
				t.Fatalf("RegisterFont names = %q, want [%q]", names, tc.returned)
			}
			update(h, v, func() { fam = FontFamilies(names[0]) })
			noErrors(t, h)
			if got := fam.id.String(); got != tc.canon {
				t.Fatalf("FontFamilies(%q) canonical form = %q, want one family %q", names[0], got, tc.canon)
			}
			named, mono, sans := h.Find("root/named").Bounds[2], h.Find("root/mono").Bounds[2], h.Find("root/sans").Bounds[2]
			if named != mono || named == sans {
				t.Fatalf("registered %q width = %v, want the monospace face width %v (sans %v)", tc.fontName, named, mono, sans)
			}
		})
	}
	if FontFamilies("Acme", "Inc.") == FontFamilies("Acme, Inc.") {
		t.Fatal("a name with a comma must not equal the two-name list")
	}
}

func TestRegisterFontFS(t *testing.T) {
	var nilApp *App
	if _, err := nilApp.RegisterFontFS(fstest.MapFS{}, "*.ttf"); err == nil || !strings.HasPrefix(err.Error(), "ui: register font:") {
		t.Fatalf("nil App.RegisterFontFS err = %v", err)
	}

	validData := renameTTFFamily(t, gomono.TTF, "FSPartialMono")
	fam := FontFamilies("FSPartialMono", FontSansSerif)

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Text("iiiiiiiiii").ID("t").FontFamily(fam),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	wBefore := h.Find("root/t").Bounds[2]

	// No match returns error with ui: register font: prefix.
	emptyFS := fstest.MapFS{"readme.txt": {Data: []byte("hello")}}
	var fams []string
	var err error
	h.Run(func(a *App) {
		fams, err = a.RegisterFontFS(emptyFS, "fonts/*.ttf")
	})
	if err == nil || !strings.HasPrefix(err.Error(), "ui: register font:") || len(fams) != 0 {
		t.Fatalf("empty glob RegisterFontFS = (%v, %v), want error with prefix", fams, err)
	}

	// Partial failure: one valid file + two corrupt files. Must return joined
	// error AND immediately relayout windows because generation advanced without
	// needing extra markDirty().
	partialFS := fstest.MapFS{
		"fonts/a_valid.ttf":   {Data: validData},
		"fonts/b_broken.ttf":  {Data: []byte("corrupt font bytes")},
		"fonts/c_broken2.ttf": {Data: []byte("also corrupt")},
	}
	h.Run(func(a *App) {
		fams, err = a.RegisterFontFS(partialFS, "fonts/*.ttf")
	})
	h.Settle()
	noErrors(t, h)
	if err == nil {
		t.Fatal("expected error from partial RegisterFontFS failure")
	}
	if !strings.HasPrefix(err.Error(), "ui: register font:") {
		t.Fatalf("partial RegisterFontFS error = %q, want 'ui: register font:' prefix", err.Error())
	}
	type multiUnwrapper interface{ Unwrap() []error }
	if mu, ok := err.(multiUnwrapper); ok {
		if len(mu.Unwrap()) < 2 {
			t.Fatalf("partial error unwrapped %d errors, want >= 2", len(mu.Unwrap()))
		}
	} else if unwrapped := errors.Unwrap(err); unwrapped == nil {
		t.Fatalf("partial error lost unwrap chain: %v", err)
	} else if mu, ok := unwrapped.(multiUnwrapper); !ok || len(mu.Unwrap()) < 2 {
		t.Fatalf("partial wrapped error = %T (%v), want joined >=2 errors", unwrapped, unwrapped)
	}
	if len(fams) != 1 || fams[0] != "FSPartialMono" {
		t.Fatalf("partial RegisterFontFS families = %v, want [FSPartialMono]", fams)
	}
	wAfter := h.Find("root/t").Bounds[2]
	if !(wAfter > wBefore) {
		t.Fatalf("partial RegisterFontFS with error did not relayout valid font: before=%v after=%v", wBefore, wAfter)
	}

	// Full success with multiple patterns.
	fullFS := fstest.MapFS{
		"fonts/medium.ttf": {Data: gomedium.TTF},
	}
	h.Run(func(a *App) {
		fams, err = a.RegisterFontFS(fullFS, "fonts/*.ttf")
	})
	h.Settle()
	if err != nil || len(fams) != 1 || fams[0] != "Go Medium" {
		t.Fatalf("full RegisterFontFS = (%v, %v)", fams, err)
	}
}

func TestRegisterFontAllWindows(t *testing.T) {
	monoData := renameTTFFamily(t, gomono.TTF, "AllWindowsMono")
	fam := FontFamilies("AllWindowsMono", FontSansSerif)

	v1 := newView(func(*Cx) Element {
		return Div().ID("r1").Column().AlignItems(Start).Child(Text("iiiiiiiiii").ID("t1").FontFamily(fam))
	})
	v2 := newView(func(*Cx) Element {
		return Div().ID("r2").Column().AlignItems(Start).Child(Text("iiiiiiiiii").ID("t2").FontFamily(fam))
	})
	h := NewHeadless(v1, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()

	var win2 *Window
	h.Run(func(a *App) {
		win2 = a.OpenWindow(WindowOptions{Title: "Second", Width: 400, Height: 200}, v2)
	})
	h.Settle()
	noErrors(t, h)

	var w1Before, w2Before float32
	w1Before = h.Find("r1/t1").Bounds[2]
	h.do(func() {
		n := win2.rt.presented.byID.get("r2/t2")
		if n == nil {
			t.Fatal("window 2 text node missing")
		}
		w2Before = n.bounds.Width
	})

	h.Run(func(a *App) {
		if _, err := a.RegisterFont(monoData); err != nil {
			t.Fatal(err)
		}
	})
	h.Settle()
	noErrors(t, h)

	w1After := h.Find("r1/t1").Bounds[2]
	var w2After float32
	h.do(func() {
		w2After = win2.rt.presented.byID.get("r2/t2").bounds.Width
	})
	if !(w1After > w1Before) || !(w2After > w2Before) {
		t.Fatalf("RegisterFont did not relayout all windows: w1 %v->%v, w2 %v->%v", w1Before, w1After, w2Before, w2After)
	}
}

func TestOverflowWrapDefault(t *testing.T) {
	longWord := strings.Repeat("W", 30)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(80).Child(
			Text(longWord).ID("t"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		n := h.w.presented.byID.get("root/t")
		if n.ts.overflowWrap != OverflowWrapNormal {
			t.Fatalf("default overflowWrap = %v, want OverflowWrapNormal", n.ts.overflowWrap)
		}
		if n.para == nil || len(n.para.Lines) != 1 {
			t.Fatalf("OverflowWrapNormal should not split long word, lines = %d", len(n.para.Lines))
		}
		if !(n.para.Width/h.w.scale > 80) {
			t.Fatalf("OverflowWrapNormal expected line width > 80, got %v", n.para.Width/h.w.scale)
		}
	})
}

func TestOverflowWrapStyle(t *testing.T) {
	longWord := strings.Repeat("W", 30)
	var parentWrap, childWrap OverflowWrap
	setChild := false

	v := newView(func(*Cx) Element {
		child := Text(longWord).ID("child")
		if setChild {
			child.OverflowWrap(childWrap)
		}
		parent := Div().ID("parent").Column().Width(80).OverflowWrap(parentWrap).Child(
			Text(longWord).ID("inherited"),
			child,
		)
		return Div().ID("root").Column().Child(parent)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkLines := func(id string, wantMulti bool, wantMode OverflowWrap) {
		t.Helper()
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n.ts.overflowWrap != wantMode {
				t.Errorf("%s overflowWrap = %v, want %v", id, n.ts.overflowWrap, wantMode)
			}
			multi := len(n.para.Lines) > 1
			if multi != wantMulti {
				t.Errorf("%s lines = %d (multi=%v, want %v)", id, len(n.para.Lines), multi, wantMulti)
			}
		})
	}

	// Invalid enum value sanitizes to OverflowWrapNormal.
	var sInvalid Style
	sInvalid.OverflowWrap(OverflowWrap(99))
	if sInvalid.overflowWrap != OverflowWrapNormal {
		t.Fatalf("invalid OverflowWrap sanitized to %v, want Normal", sInvalid.overflowWrap)
	}

	// Anywhere wraps inside 80px box and inherits.
	update(h, v, func() { parentWrap = OverflowWrapAnywhere })
	noErrors(t, h)
	checkLines("root/parent/inherited", true, OverflowWrapAnywhere)
	checkLines("root/parent/child", true, OverflowWrapAnywhere)

	// BreakWord also wraps inside 80px definite box.
	update(h, v, func() { parentWrap = OverflowWrapBreakWord })
	noErrors(t, h)
	checkLines("root/parent/inherited", true, OverflowWrapBreakWord)

	// Explicit OverflowWrapNormal overrides inherited OverflowWrapBreakWord.
	update(h, v, func() { setChild = true; childWrap = OverflowWrapNormal })
	noErrors(t, h)
	checkLines("root/parent/inherited", true, OverflowWrapBreakWord)
	checkLines("root/parent/child", false, OverflowWrapNormal)

	// Declaration bit distinction in element memo: undeclared vs explicit OverflowWrapNormal.
	var sZero, sExplicit Style
	sExplicit.OverflowWrap(OverflowWrapNormal)
	if sZero == sExplicit || sExplicit.set[1]&sOverflowWrap == 0 {
		t.Fatalf("explicit OverflowWrapNormal must stay distinct from unset Style: zero=%#x exp=%#x", sZero.set, sExplicit.set)
	}
	memoMode := 0
	vMemo := newView(func(*Cx) Element {
		tEl := Text("abc").ID("t")
		if memoMode == 1 {
			tEl.OverflowWrap(OverflowWrapNormal)
		}
		return Div().ID("root").Child(Div().ID("wrap").Child(tEl))
	})
	hMemo := NewHeadless(vMemo, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer hMemo.Close()
	var reusedBefore int
	hMemo.do(func() { reusedBefore = hMemo.w.reusedElems })
	update(hMemo, vMemo, func() { memoMode = 1 })
	noErrors(t, hMemo)
	hMemo.do(func() {
		if hMemo.w.reusedElems != reusedBefore {
			t.Fatalf("memo falsely reused unset vs explicit OverflowWrapNormal (reused %d -> %d)", reusedBefore, hMemo.w.reusedElems)
		}
	})
}

func TestOverflowWrapMinContent(t *testing.T) {
	longWord := strings.Repeat("W", 20)

	// Direct leaf min-content measurement across all 3 modes.
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Text(longWord).ID("normal").OverflowWrap(OverflowWrapNormal),
			Text(longWord).ID("breakword").OverflowWrap(OverflowWrapBreakWord),
			Text(longWord).ID("anywhere").OverflowWrap(OverflowWrapAnywhere),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var minNormal, minBreakWord, minAnywhere float32
	h.do(func() {
		measureMin := func(id string) float32 {
			n := h.w.presented.byID.get(id)
			leaf := &textLeaf{fonts: h.App().fonts, n: n.nodeBuild, scale: h.w.scale}
			nanVal := float32(math.NaN())
			sz := leaf.Measure(
				layout.Size[float32]{Width: nanVal, Height: nanVal},
				layout.Size[layout.AvailableSpace]{Width: layout.MinContent(), Height: layout.MaxContent()},
			)
			return sz.Width
		}
		minNormal = measureMin("root/normal")
		minBreakWord = measureMin("root/breakword")
		minAnywhere = measureMin("root/anywhere")
	})
	if minBreakWord != minNormal {
		t.Fatalf("OverflowWrapBreakWord min-content = %v, want whole word %v", minBreakWord, minNormal)
	}
	if !(minAnywhere < minBreakWord/4) {
		t.Fatalf("OverflowWrapAnywhere min-content = %v, expected single-grapheme width << %v", minAnywhere, minBreakWord)
	}

	// Layout integration check: TrackMinContent grid columns preserve whole-word width
	// for OverflowWrapBreakWord, while OverflowWrapAnywhere collapses to a single grapheme.
	vGrid2 := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Grid(Text(longWord).ID("bw").OverflowWrap(OverflowWrapBreakWord)).ID("g_bw").GridColumns(TrackMinContent),
			Grid(Text(longWord).ID("any").OverflowWrap(OverflowWrapAnywhere)).ID("g_any").GridColumns(TrackMinContent),
		)
	})
	hGrid := NewHeadless(vGrid2, HeadlessOptions{Width: 600, Height: 300, verifyIncremental: true})
	defer hGrid.Close()
	noErrors(t, hGrid)

	wBW := hGrid.Find("root/g_bw/bw").Bounds[2]
	wAny := hGrid.Find("root/g_any/any").Bounds[2]
	if math.Abs(float64(wBW-minNormal)) > 1 {
		t.Fatalf("Grid TrackMinContent BreakWord width = %v, want ~%v", wBW, minNormal)
	}
	if math.Abs(float64(wAny-minAnywhere)) > 1 {
		t.Fatalf("Grid TrackMinContent Anywhere width = %v, want ~%v", wAny, minAnywhere)
	}

	// MaxLines clips only the laid-out lines: intrinsic widths still come from
	// the whole content, so a long word after the first line keeps BreakWord
	// at the word width and Anywhere at the grapheme width.
	clamped := "a " + longWord
	vClamp := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Grid(Text(clamped).ID("bw").MaxLines(1).OverflowWrap(OverflowWrapBreakWord)).ID("g_bw").GridColumns(TrackMinContent),
			Grid(Text(clamped).ID("any").MaxLines(1).OverflowWrap(OverflowWrapAnywhere)).ID("g_any").GridColumns(TrackMinContent),
		)
	})
	hClamp := NewHeadless(vClamp, HeadlessOptions{Width: 600, Height: 300, verifyIncremental: true})
	defer hClamp.Close()
	noErrors(t, hClamp)
	cBW, cAny := hClamp.Find("root/g_bw/bw").Bounds, hClamp.Find("root/g_any/any").Bounds
	if math.Abs(float64(cBW[2]-minNormal)) > 1 {
		t.Fatalf("MaxLines(1) TrackMinContent BreakWord width = %v, want whole word ~%v", cBW[2], minNormal)
	}
	if math.Abs(float64(cAny[2]-minAnywhere)) > 1 {
		t.Fatalf("MaxLines(1) TrackMinContent Anywhere width = %v, want one grapheme ~%v", cAny[2], minAnywhere)
	}
	var lineH float32
	var minSizes []layout.Size[float32]
	hClamp.do(func() {
		lineH = hClamp.w.presented.byID.get("root/g_bw/bw").para.LineHeight / hClamp.w.scale
		for _, id := range []string{"root/g_bw/bw", "root/g_any/any"} {
			n := hClamp.w.presented.byID.get(id)
			leaf := &textLeaf{fonts: hClamp.App().fonts, n: n.nodeBuild, scale: hClamp.w.scale}
			nanVal := float32(math.NaN())
			minSizes = append(minSizes, leaf.Measure(
				layout.Size[float32]{Width: nanVal, Height: nanVal},
				layout.Size[layout.AvailableSpace]{Width: layout.MinContent(), Height: layout.MaxContent()},
			))
		}
	})
	if math.Abs(float64(cBW[3]-lineH)) > 1 || math.Abs(float64(cAny[3]-lineH)) > 1 {
		t.Fatalf("MaxLines(1) heights = %v, %v, want one line %v", cBW[3], cAny[3], lineH)
	}
	for _, sz := range minSizes {
		if math.Abs(float64(sz.Height-lineH)) > 1 {
			t.Fatalf("MaxLines(1) min-content measure = %v, want the height of one line %v", sz, lineH)
		}
	}
}

func TestTableWrapAnywhere(t *testing.T) {
	token := strings.Repeat("A", 48)
	v := newView(func(*Cx) Element {
		rows := Slice([]string{token}, func(string) string { return "r0" })
		return Table("tbl", rows,
			TextCol("col", "Col", func(s string) string { return s }).Width(90).Wrap(0),
		).Grow(1)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		cell := h.w.presented.byID.get("tbl/rows/r0/col")
		if cell == nil || len(cell.children) == 0 {
			t.Fatalf("table wrapped cell missing text child: %+v", cell)
		}
		txt := cell.children[0]
		if txt.ts.overflowWrap != OverflowWrapAnywhere {
			t.Fatalf("table wrap cell overflowWrap = %v, want OverflowWrapAnywhere", txt.ts.overflowWrap)
		}
		if len(txt.para.Lines) < 2 || txt.bounds.Width > cell.bounds.Width {
			t.Fatalf("table wrap cell did not wrap token: lines=%d txtW=%v cellW=%v",
				len(txt.para.Lines), txt.bounds.Width, cell.bounds.Width)
		}
	})
}

func TestFontFamilyAndOverflowWrapIncrementalRandomChanges(t *testing.T) {
	monoData := renameTTFFamily(t, gomono.TTF, "FuzzMono")
	famA := FontFamilies("FuzzMono", FontSansSerif)
	famB := FontFamilies(FontMonospace)
	famC := FontFamilies(FontSerif, FontSansSerif)
	families := []FontFamily{{}, famA, famB, famC}
	wraps := []OverflowWrap{OverflowWrapNormal, OverflowWrapAnywhere, OverflowWrapBreakWord}

	step := 0
	var rootFam, cardFam FontFamily
	var cardWrap OverflowWrap
	useMono, setWrap, includeExtra := false, false, true
	var spanFam FontFamily

	v := newView(func(*Cx) Element {
		root := Div().ID("root").Column().Width(140).FontFamily(rootFam)
		card := Div().ID("card").Column().Width(110).FontFamily(cardFam)
		if useMono {
			card.Mono()
		}
		if setWrap {
			card.OverflowWrap(cardWrap)
		}
		card.Child(
			Text("superlongwordwithoutanyspaces").ID("long"),
			Rich(Span("piece1 "), Span("piece2").FontFamily(spanFam)).ID("rich"),
		)
		if includeExtra {
			card.Child(Text("extra").ID("extra").OverflowWrap(OverflowWrapNormal))
		}
		return root.Child(card)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for i := range 24 {
		step = i
		switch i {
		case 6:
			h.Run(func(a *App) {
				if _, err := a.RegisterFont(monoData); err != nil {
					t.Fatal(err)
				}
			})
		case 12:
			h.Run(func(a *App) {
				th := LightTheme()
				th.FontFamily = families[(step/3)%len(families)]
				a.SetTheme(th)
			})
		}
		update(h, v, func() {
			rootFam = families[(step*3+1)%len(families)]
			cardFam = families[(step*5+2)%len(families)]
			useMono = step%4 == 0
			setWrap = step%3 != 0
			cardWrap = wraps[step%len(wraps)]
			includeExtra = step%2 == 0
			spanFam = families[(step+1)%len(families)]
		})
		noErrors(t, h)
	}
}

func TestToolbarOverflowFontFamilyAndRegisterFontRelayout(t *testing.T) {
	const label = "iiiiiiii"
	const tbWidth = float32(220)

	// 1. Ancestor .Mono() -> default sans-serif, and Theme.FontFamily swap.
	parentMono := true
	v := newView(func(*Cx) Element {
		row := Div().ID("wrap").Column()
		if parentMono {
			row.Mono()
		}
		tb := Toolbar("tb").Child(
			Button("b1", label),
			Button("b2", label),
			Button("b3", label),
		).Width(tbWidth)
		return Div().ID("root").Column().Child(row.Child(tb))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		tb := f.byID.get("root/wrap/tb")
		b3 := f.byID.get("root/wrap/tb/b3")
		ov := f.byID.get("root/wrap/tb/overflow")
		if tb == nil || b3 == nil || !b3.collapsed || ov == nil || ov.isHidden() {
			t.Fatalf("expected item b3 to overflow under Mono: tb=%v b3=%v ov=%v", tb, b3, ov)
		}
		if tb.ts.family != monoFamilyID() {
			t.Fatalf("tb.ts.family = %d, want mono %d", tb.ts.family, monoFamilyID())
		}
	})
	if h.Find("root/wrap/tb/b3") != nil || h.Find("root/wrap/tb/overflow") == nil {
		t.Fatal("overflowed item b3 should not be exposed as visible and overflow should be visible")
	}

	// Removing parent Mono() restores b3 back to the main bar.
	update(h, v, func() { parentMono = false })
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		b3 := f.byID.get("root/wrap/tb/b3")
		ov := f.byID.get("root/wrap/tb/overflow")
		if b3 == nil || b3.collapsed || ov == nil || !ov.isHidden() {
			t.Fatalf("expected item b3 to recover after removing Mono: b3=%v ov=%v", b3, ov)
		}
	})
	if h.Find("root/wrap/tb/b3") == nil || h.Find("root/wrap/tb/overflow") != nil {
		t.Fatal("b3 was not visible after font narrowed")
	}

	// Switch Theme.FontFamily to a wide monospace font, then back to FontSansSerif.
	themeMonoData := renameTTFFamily(t, gomono.TTF, "ToolbarThemeMono")
	themeMonoFam := FontFamilies("ToolbarThemeMono", FontSansSerif)
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(themeMonoData); err != nil {
			t.Fatal(err)
		}
		th := LightTheme()
		th.FontFamily = themeMonoFam
		a.SetTheme(th)
	})
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		tb := f.byID.get("root/wrap/tb")
		b3 := f.byID.get("root/wrap/tb/b3")
		ov := f.byID.get("root/wrap/tb/overflow")
		if tb == nil || b3 == nil || !b3.collapsed || ov == nil || ov.isHidden() || tb.ts.family != themeMonoFam.id {
			t.Fatalf("Theme.FontFamily wide font did not overflow b3: tb=%v b3=%v ov=%v", tb, b3, ov)
		}
	})
	if h.Find("root/wrap/tb/b3") != nil || h.Find("root/wrap/tb/overflow") == nil {
		t.Fatal("expected overflow under wide Theme.FontFamily")
	}

	h.Run(func(a *App) {
		th := LightTheme()
		th.FontFamily = FontFamilies(FontSansSerif)
		a.SetTheme(th)
	})
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		b3 := f.byID.get("root/wrap/tb/b3")
		ov := f.byID.get("root/wrap/tb/overflow")
		if b3 == nil || b3.collapsed || ov == nil || !ov.isHidden() {
			t.Fatalf("Theme.FontFamily revert did not restore b3: b3=%v ov=%v", b3, ov)
		}
	})
	if h.Find("root/wrap/tb/b3") == nil || h.Find("root/wrap/tb/overflow") != nil {
		t.Fatal("expected b3 visible after Theme.FontFamily revert")
	}

	// 2. App.RegisterFont replaces a custom family face while Toolbar/Theme/contentSig stay unchanged.
	wideFamTTF := renameTTFFamily(t, gomono.TTF, "ToolbarDynFam")
	narrowFamTTF := renameTTFFamily(t, goregular.TTF, "ToolbarDynFam")
	dynFam := FontFamilies("ToolbarDynFam", FontSansSerif)

	vDyn := newView(func(*Cx) Element {
		tb := Toolbar("tb").Child(
			Button("b1", label),
			Button("b2", label),
			Button("b3", label),
		).FontFamily(dynFam).Width(tbWidth)
		return Div().ID("root").Column().Child(tb)
	})
	hDyn := NewHeadless(vDyn, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer hDyn.Close()
	hDyn.Run(func(a *App) {
		if _, err := a.RegisterFont(wideFamTTF); err != nil {
			t.Fatal(err)
		}
	})
	hDyn.Settle()
	noErrors(t, hDyn)

	var genBefore uint64
	hDyn.do(func() {
		f := hDyn.w.presented
		b3 := f.byID.get("root/tb/b3")
		ov := f.byID.get("root/tb/overflow")
		if b3 == nil || !b3.collapsed || ov == nil || ov.isHidden() {
			t.Fatalf("expected b3 to overflow with wide registered family: b3=%v ov=%v", b3, ov)
		}
		genBefore = hDyn.App().fonts.Generation()
	})
	if hDyn.Find("root/tb/overflow") == nil || hDyn.Find("root/tb/b3") != nil {
		t.Fatal("expected wide registered family to show overflow and hide b3")
	}

	// Replace with narrow face of the same family; only fontGen advances.
	hDyn.Run(func(a *App) {
		if _, err := a.RegisterFont(narrowFamTTF); err != nil {
			t.Fatal(err)
		}
	})
	hDyn.Settle()
	noErrors(t, hDyn)
	hDyn.do(func() {
		genAfter := hDyn.App().fonts.Generation()
		if genAfter == genBefore || hDyn.w.layoutEnv.fontGen != genAfter {
			t.Fatalf("fontGen did not advance/sync: before=%d after=%d env=%d", genBefore, genAfter, hDyn.w.layoutEnv.fontGen)
		}
		f := hDyn.w.presented
		b3 := f.byID.get("root/tb/b3")
		ov := f.byID.get("root/tb/overflow")
		if b3 == nil || b3.collapsed || ov == nil || !ov.isHidden() {
			t.Fatalf("RegisterFont did not restore b3: b3=%v ov=%v", b3, ov)
		}
	})
	if hDyn.Find("root/tb/overflow") != nil || hDyn.Find("root/tb/b3") == nil {
		t.Fatal("expected narrow registered family to restore b3 and hide overflow")
	}
}

func TestWebViewPlaceholderInheritsThemeFontFamily(t *testing.T) {
	monoData := renameTTFFamily(t, gomono.TTF, "WebViewThemeMono")
	monoFam := FontFamilies("WebViewThemeMono", FontSansSerif)

	var elemFam FontFamily
	v := newView(func(*Cx) Element {
		return Div().ID("root").FontFamily(elemFam).Child(WebView("wv").Width(280).Height(120))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 160, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		h.w.hostUnsupported = true
		h.w.markDirty()
	})
	h.Settle()
	noErrors(t, h)

	glyphMetrics := func() (face uint32, span float32, count int) {
		h.do(func() {
			gs := h.w.presented.scene.Glyphs
			if len(gs) == 0 {
				t.Fatal("expected WebView placeholder glyphs")
			}
			face = gs[0].Key.Face
			minX, maxX := gs[0].X, gs[0].X
			for _, g := range gs[1:] {
				if g.X < minX {
					minX = g.X
				}
				if g.X > maxX {
					maxX = g.X
				}
			}
			span = maxX - minX
			count = len(gs)
		})
		return
	}
	check := func(source string, faceBefore uint32, spanBefore float32, countBefore int) {
		t.Helper()
		faceAfter, spanAfter, countAfter := glyphMetrics()
		if countAfter != countBefore {
			t.Fatalf("placeholder glyph count changed: %d -> %d", countBefore, countAfter)
		}
		if faceAfter == faceBefore || !(spanAfter > spanBefore) {
			t.Fatalf("WebView placeholder did not adopt %s: face %d->%d, span %v->%v",
				source, faceBefore, faceAfter, spanBefore, spanAfter)
		}
	}

	faceBefore, spanBefore, countBefore := glyphMetrics()
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(monoData); err != nil {
			t.Fatal(err)
		}
	})
	update(h, v, func() { elemFam = monoFam })
	noErrors(t, h)
	check("the inherited element FontFamily", faceBefore, spanBefore, countBefore)

	update(h, v, func() { elemFam = FontFamily{} })
	noErrors(t, h)
	if face, span, _ := glyphMetrics(); face != faceBefore || span != spanBefore {
		t.Fatalf("placeholder did not return to the default family: face %d (want %d), span %v (want %v)", face, faceBefore, span, spanBefore)
	}
	h.Run(func(a *App) {
		th := LightTheme()
		th.FontFamily = monoFam
		a.SetTheme(th)
	})
	h.Settle()
	noErrors(t, h)
	check("Theme.FontFamily", faceBefore, spanBefore, countBefore)
}

func TestToolbarOverflowWrapAndRichSpanInvalidation(t *testing.T) {
	// 1. Ancestor OverflowWrap changing Anywhere -> Normal must invalidate
	// toolbar env cache so an overflowed item shrinks and returns to the bar.
	wrapMode := OverflowWrapAnywhere
	token := strings.Repeat("W", 24)
	vWrap := newView(func(*Cx) Element {
		tb := Toolbar("tb").Vertical().Width(60).Height(92).Child(
			ToolbarItem(Button("pin", "Pin")).Pin(),
			ToolbarItem(Text(token).ID("tok").Width(50)).Overflow(MenuItem{ID: "m_tok", Title: "Token"}),
		)
		return Div().ID("root").Column().OverflowWrap(wrapMode).Child(tb)
	})
	hWrap := NewHeadless(vWrap, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: true})
	defer hWrap.Close()
	noErrors(t, hWrap)

	hWrap.do(func() {
		f := hWrap.w.presented
		tb := f.byID.get("root/tb")
		tok := f.byID.get("root/tb/tok")
		ov := f.byID.get("root/tb/overflow")
		if tb == nil || tok == nil || !tok.collapsed || ov == nil || ov.isHidden() {
			t.Fatalf("expected wrapped vertical toolbar item to overflow under Anywhere: tb=%v tok=%v ov=%v", tb, tok, ov)
		}
		if tb.ts.overflowWrap != OverflowWrapAnywhere {
			t.Fatalf("tb.ts.overflowWrap = %v, want Anywhere", tb.ts.overflowWrap)
		}
	})
	if hWrap.Find("root/tb/tok") != nil || hWrap.Find("root/tb/overflow") == nil {
		t.Fatal("overflowed item tok should not be visible under OverflowWrapAnywhere")
	}

	update(hWrap, vWrap, func() { wrapMode = OverflowWrapNormal })
	noErrors(t, hWrap)
	hWrap.do(func() {
		f := hWrap.w.presented
		tb := f.byID.get("root/tb")
		tok := f.byID.get("root/tb/tok")
		ov := f.byID.get("root/tb/overflow")
		if tb == nil || tok == nil || tok.collapsed || ov == nil || !ov.isHidden() || tb.ts.overflowWrap != OverflowWrapNormal {
			t.Fatalf("expected item tok to return after OverflowWrap Anywhere->Normal: tok=%v ov=%v wrap=%v", tok, ov, tb.ts.overflowWrap)
		}
	})
	if hWrap.Find("root/tb/tok") == nil || hWrap.Find("root/tb/overflow") != nil {
		t.Fatal("tok did not return from overflow menu to main bar after OverflowWrapAnywhere -> Normal")
	}

	// 2. Direct Rich item inside Toolbar: changing a Span's FontFamily must
	// re-measure the Rich item and allow an overflowed item to return.
	wideMono := FontFamilies(FontMonospace)
	narrowSans := FontFamilies(FontSansSerif)
	spanFam := wideMono
	vRich := newView(func(*Cx) Element {
		tb := Toolbar("tb").Width(165).Child(
			ToolbarItem(Button("pin", "Pin")).Pin(),
			Button("b2", "Mid"),
			ToolbarItem(
				Rich(Span("p "), Span("iiiiiiiiii").FontFamily(spanFam)).ID("rich_item"),
			).Overflow(MenuItem{ID: "m_rich", Title: "Rich"}),
		)
		return Div().ID("root").Column().Child(tb)
	})
	hRich := NewHeadless(vRich, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer hRich.Close()
	noErrors(t, hRich)

	hRich.do(func() {
		f := hRich.w.presented
		rich := f.byID.get("root/tb/rich_item")
		ov := f.byID.get("root/tb/overflow")
		if rich == nil || !rich.collapsed || ov == nil || ov.isHidden() {
			t.Fatalf("expected wide Rich toolbar item to overflow: rich=%v ov=%v", rich, ov)
		}
	})
	if hRich.Find("root/tb/rich_item") != nil || hRich.Find("root/tb/overflow") == nil {
		t.Fatal("wide Rich item should be in overflow menu")
	}

	update(hRich, vRich, func() { spanFam = narrowSans })
	noErrors(t, hRich)
	hRich.do(func() {
		f := hRich.w.presented
		rich := f.byID.get("root/tb/rich_item")
		ov := f.byID.get("root/tb/overflow")
		if rich == nil || rich.collapsed || ov == nil || !ov.isHidden() {
			t.Fatalf("expected Rich item to return after narrow span FontFamily: rich=%v ov=%v", rich, ov)
		}
	})
	if hRich.Find("root/tb/rich_item") == nil || hRich.Find("root/tb/overflow") != nil {
		t.Fatal("rich_item did not return from overflow menu after Span.FontFamily change")
	}
}

func TestListAndTableRowHeightsInvalidateOnFontGen(t *testing.T) {
	wideTTF := renameTTFFamily(t, gomono.TTF, "TableDynFont")
	narrowTTF := renameTTFFamily(t, goregular.TTF, "TableDynFont")
	rowFam := FontFamilies("TableDynFont", FontSansSerif)

	type item struct {
		id   string
		text string
	}
	items := make([]item, 24)
	for i := range items {
		items[i] = item{id: fmt.Sprintf("r%d", i), text: "iiiiiiiiiiiiiiiiiiii"}
	}

	v := newView(func(*Cx) Element {
		return Table("tbl", Slice(items, func(it item) string { return it.id }),
			TextCol("col", "Col", func(it item) string { return it.text }).Width(80).Wrap(0),
		).FontFamily(rowFam).Width(140).Height(130)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(wideTTF); err != nil {
			t.Fatal(err)
		}
	})
	h.Settle()
	noErrors(t, h)

	// Scroll to bottom and back to top so offscreen rows are measured and cached
	// in rowHeights.byKey with the wide monospace wrapping height.
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		rowsNode := h.w.presented.byID.get("tbl/rows")
		cx.ScrollTo("tbl/rows", rowsNode.scrollMax.Y, ScrollOptions{})
	})
	h.Settle()
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		cx.ScrollTo("tbl/rows", 0, ScrollOptions{})
	})
	h.Settle()

	var scrollMaxWide float32
	var row2TopWide float64
	var cachedCountBefore int
	h.do(func() {
		rowsNode := h.w.presented.byID.get("tbl/rows")
		st := h.w.states["tbl/rows"]
		scrollMaxWide = rowsNode.scrollMax.Y
		row2TopWide = st.rows.top[2]
		cachedCountBefore = len(st.rows.byKey)
		if cachedCountBefore < 10 {
			t.Fatalf("expected offscreen rows cached in byKey, got %d", cachedCountBefore)
		}
	})

	// Replace "TableDynFont" with a much narrower face without changing column width.
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(narrowTTF); err != nil {
			t.Fatal(err)
		}
	})
	h.Settle()
	noErrors(t, h)

	h.do(func() {
		rowsNode := h.w.presented.byID.get("tbl/rows")
		st := h.w.states["tbl/rows"]
		if st.rows.fontGen != h.App().fonts.Generation() {
			t.Fatalf("rowHeights.fontGen = %d, want %d", st.rows.fontGen, h.App().fonts.Generation())
		}
		if len(st.rows.byKey) >= cachedCountBefore {
			t.Fatalf("stale offscreen byKey entries not invalidated: before=%d after=%d", cachedCountBefore, len(st.rows.byKey))
		}
		if !(rowsNode.scrollMax.Y < scrollMaxWide) {
			t.Fatalf("scroll range did not shrink after narrow font replacement: wide=%v narrow=%v", scrollMaxWide, rowsNode.scrollMax.Y)
		}
		if !(st.rows.top[2] < row2TopWide) {
			t.Fatalf("row 2 offset did not shrink: wide=%v narrow=%v", row2TopWide, st.rows.top[2])
		}
	})
}

func TestTextWrapZeroWidthAnd1PxBoundary(t *testing.T) {
	// Zero-width boxes must produce consistent line counts between Measure and paragraph.
	vZero := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Div().ID("w0_any").Column().Width(0).Child(Text("abcdefgh").ID("t").OverflowWrap(OverflowWrapAnywhere)),
			Div().ID("w0_bw").Column().Width(0).Child(Text("abcdefgh").ID("t").MinWidth(0).OverflowWrap(OverflowWrapBreakWord)),
			Div().ID("w0_norm").Column().Width(0).Child(Text("ab cd ef").ID("t").OverflowWrap(OverflowWrapNormal)),
			Text("abcdefgh").ID("direct0").Width(0).OverflowWrap(OverflowWrapBreakWord),
		)
	})
	hZero := NewHeadless(vZero, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer hZero.Close()
	noErrors(t, hZero)

	hZero.do(func() {
		for _, id := range []string{"root/w0_any/t", "root/w0_bw/t", "root/w0_norm/t", "root/direct0"} {
			n := hZero.w.presented.byID.get(id)
			if n == nil || n.para == nil || len(n.para.Lines) < 2 {
				t.Errorf("%s expected wrapped lines at zero width, got %+v", id, n.para)
				continue
			}
			wantH := n.para.Height / hZero.w.scale
			if math.Abs(float64(n.bounds.Height-wantH)) > float64(1/hZero.w.scale)+1e-3 {
				t.Errorf("%s zero-width height mismatch: bounds.Height=%v para.Height=%v (lines=%d)",
					id, n.bounds.Height, wantH, len(n.para.Lines))
			}
		}
	})

	// Critical 1px boundary across scales 1, 1.5 and 2.
	const sample = "abcdefgh"
	for _, scale := range []float32{1, 1.5, 2} {
		t.Run(fmt.Sprintf("scale_%v", scale), func(t *testing.T) {
			var unconstrainedW float32
			vProbe := newView(func(*Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Text(sample).ID("probe").OverflowWrap(OverflowWrapBreakWord),
				)
			})
			hProbe := NewHeadless(vProbe, HeadlessOptions{Width: 300, Height: 200, Scale: scale, verifyIncremental: true})
			hProbe.do(func() {
				unconstrainedW = hProbe.w.presented.byID.get("root/probe").para.Width / scale
			})
			hProbe.Close()

			// Pick critical boundary W just under unconstrainedW (tightly 1 physical px less)
			// and W+1px just over unconstrainedW, plus a fractional-left pixel-snap case.
			px := 1 / scale
			wBelow := float32(math.Floor(float64(unconstrainedW*scale-0.01))) / scale
			wAbove := float32(math.Ceil(float64(unconstrainedW*scale+0.01))) / scale
			if !(wBelow < unconstrainedW) {
				wBelow -= px
			}

			vBound := newView(func(*Cx) Element {
				return Div().ID("root").Column().AlignItems(Start).Child(
					Div().ID("below").Column().Width(wBelow).Child(Text(sample).ID("t").OverflowWrap(OverflowWrapBreakWord)),
					Div().ID("row_below").Row().Width(wBelow).Child(Text(sample).ID("t").MinWidth(0).OverflowWrap(OverflowWrapBreakWord)),
					Div().ID("above").Column().Width(wAbove).Child(Text(sample).ID("t").OverflowWrap(OverflowWrapBreakWord)),
					Div().ID("snap_fit").Absolute().Left(0.6*px).Top(100).Width(unconstrainedW+0.4*px).Child(
						Text(sample).ID("t").OverflowWrap(OverflowWrapBreakWord),
					),
				)
			})
			hBound := NewHeadless(vBound, HeadlessOptions{Width: 300, Height: 240, Scale: scale, verifyIncremental: true})
			defer hBound.Close()
			noErrors(t, hBound)

			hBound.do(func() {
				below := hBound.w.presented.byID.get("root/below/t")
				rowBelow := hBound.w.presented.byID.get("root/row_below/t")
				above := hBound.w.presented.byID.get("root/above/t")
				snapFit := hBound.w.presented.byID.get("root/snap_fit/t")

				for _, check := range []struct {
					name string
					n    *node
				}{
					{"below", below},
					{"row_below", rowBelow},
				} {
					if len(check.n.para.Lines) < 2 {
						t.Errorf("scale=%v %s wBelow=%v (text=%v): expected wrapped para (>=2 lines), got %d",
							scale, check.name, wBelow, unconstrainedW, len(check.n.para.Lines))
						continue
					}
					belowWantH := check.n.para.Height / scale
					if math.Abs(float64(check.n.bounds.Height-belowWantH)) > float64(px)+1e-3 {
						t.Errorf("scale=%v %s Measure vs paragraph mismatch: bounds.H=%v para.H=%v lines=%d",
							scale, check.name, check.n.bounds.Height, belowWantH, len(check.n.para.Lines))
					}
				}
				if len(above.para.Lines) != 1 {
					t.Errorf("scale=%v wAbove=%v (text=%v): expected 1 line, got %d",
						scale, wAbove, unconstrainedW, len(above.para.Lines))
				}
				if len(snapFit.para.Lines) != 1 {
					t.Errorf("scale=%v pixel-snapped fit unexpectedly wrapped to %d lines",
						scale, len(snapFit.para.Lines))
				}
				// Verify textClickAnchor sits within bounds for wrapped 2nd line.
				pt := Point{X: below.bounds.X + 2, Y: below.bounds.Y + below.bounds.Height - 2}
				anchor := hBound.w.textClickAnchor(below, &pt)
				if !below.bounds.Contains(Point{X: anchor.X + 1, Y: anchor.Y + 1}) {
					t.Errorf("scale=%v click anchor %+v outside below bounds %+v", scale, anchor, below.bounds)
				}
			})
		})
	}
}

func TestTextAreaAndEditorOverflowWrap(t *testing.T) {
	token := strings.Repeat("W", 40)
	parentSet := false
	parentWrap := OverflowWrapNormal
	areaSet := false
	areaWrap := OverflowWrapNormal
	editorVal := token

	v := newView(func(*Cx) Element {
		wrap := Div().ID("wrap").Column()
		if parentSet {
			wrap.OverflowWrap(parentWrap)
		}
		ta := TextArea("ta", token).Width(100).Rows(3)
		ed := Editor("ed", editorVal).Width(100).Rows(1).MaxRows(4).OnChange(func(_ *Cx, s string) { editorVal = s })
		if areaSet {
			ta.OverflowWrap(areaWrap)
			ed.OverflowWrap(areaWrap)
		}
		wrap.Child(ta, ed)
		return Div().ID("root").Column().Child(wrap)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkWrap := func(wantMode OverflowWrap, wantMulti bool) {
		t.Helper()
		h.do(func() {
			for _, id := range []string{"root/wrap/ta", "root/wrap/ed"} {
				n := h.w.presented.byID.get(id)
				if n.ts.overflowWrap != wantMode {
					t.Errorf("%s ts.overflowWrap = %v, want %v", id, n.ts.overflowWrap, wantMode)
				}
				blk := h.w.states[id].area.blocks
				if blk == nil {
					t.Fatalf("missing Blocks layout for %s", id)
				}
				if blk.LineCount() > 1 != wantMulti {
					t.Errorf("%s blocks lines = %d (multi=%v, want %v)", id, blk.LineCount(), blk.LineCount() > 1, wantMulti)
				}
			}
		})
	}

	// 1. Default (unset & uninherited) is OverflowWrapAnywhere.
	checkWrap(OverflowWrapAnywhere, true)
	hOneRow := float32(0)
	hMultiRow := h.Find("root/wrap/ed").Bounds[3]

	// 2. Inherited OverflowWrapNormal stops mid-word breaking (including Editor MaxRows).
	update(h, v, func() { parentSet = true; parentWrap = OverflowWrapNormal })
	noErrors(t, h)
	checkWrap(OverflowWrapNormal, false)
	hOneRow = h.Find("root/wrap/ed").Bounds[3]
	if !(hMultiRow > hOneRow) {
		t.Fatalf("Editor MaxRows height should shrink under inherited OverflowWrapNormal: multi=%v one=%v", hMultiRow, hOneRow)
	}

	// 3. Inherited OverflowWrapBreakWord wraps long token again.
	update(h, v, func() { parentWrap = OverflowWrapBreakWord })
	noErrors(t, h)
	checkWrap(OverflowWrapBreakWord, true)

	// 4. Explicit OverflowWrapNormal overrides inherited OverflowWrapBreakWord,
	// and IME layout matches painted multi-line layout.
	update(h, v, func() { areaSet = true; areaWrap = OverflowWrapNormal })
	noErrors(t, h)
	checkWrap(OverflowWrapNormal, false)

	h.Focus("root/wrap/ed")
	h.do(func() {
		edNode := h.w.presented.byID.get("root/wrap/ed")
		edState := h.w.fieldEdit(edNode)
		h.w.preeditInput("XYZ", 3)
		imeSt := h.w.imeDoc(edNode, edState)
		imeBlk, _, _ := h.w.imeBlocks(edNode, edState, imeSt)
		if imeBlk.LineCount() != 1 {
			t.Fatalf("IME layout under explicit OverflowWrapNormal wrapped: %d lines", imeBlk.LineCount())
		}
		h.w.preeditInput("", 0)
	})

	// Explicit BreakWord on editor: verify IME layout wraps consistently with
	// both the previously painted layout and an independent fresh Blocks build.
	update(h, v, func() { areaWrap = OverflowWrapBreakWord })
	noErrors(t, h)
	checkWrap(OverflowWrapBreakWord, true)
	h.do(func() {
		edNode := h.w.presented.byID.get("root/wrap/ed")
		edState := h.w.fieldEdit(edNode)
		paintedLines := h.w.states["root/wrap/ed"].area.blocks.LineCount()
		imeSt := h.w.imeDoc(edNode, edState)
		b := &builder{w: h.w, th: h.w.app.theme, fonts: h.w.app.fonts, scale: h.w.scale}
		st, opt := b.areaTextOptions(edNode, edNode.layoutContent(h.w.scale).Width)
		fresh := h.w.app.fonts.NewBlocks(imeSt.Text, nil, st, opt)
		imeBlk, _, _ := h.w.imeBlocks(edNode, edState, imeSt)
		if imeBlk.LineCount() <= 1 || imeBlk.LineCount() != paintedLines || imeBlk.LineCount() != fresh.LineCount() {
			t.Fatalf("IME lines %d != painted %d / fresh %d under BreakWord", imeBlk.LineCount(), paintedLines, fresh.LineCount())
		}
	})
}

func TestComplexGraphemeZWJAndBiDiWrap(t *testing.T) {
	zwjCluster := "\U0001F468\u200d\U0001F469\u200d\U0001F467\u200d\U0001F466"
	combCluster := "e\u0301\u0327"
	sample := strings.Repeat(zwjCluster+combCluster, 4)
	bidi := "\u2067שלוםשלוםשלום\u2069" + strings.Repeat("SuperLongBiDiToken", 2)

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Div().ID("narrow").Column().Width(16).Child(
				Text(sample).ID("zwj").OverflowWrap(OverflowWrapAnywhere),
				Text(bidi).ID("bidi").MinWidth(0).OverflowWrap(OverflowWrapBreakWord),
			),
			Div().ID("tiny").Column().Width(1).Child(
				Text(zwjCluster+combCluster).ID("one_px").OverflowWrap(OverflowWrapAnywhere),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkClustersIntact := func(n *node, s string, name string) {
		t.Helper()
		if n == nil || n.para == nil || len(n.para.Lines) < 2 {
			t.Errorf("%s expected >=2 wrapped lines, got %+v", name, n.para)
			return
		}
		for i, l := range n.para.Lines {
			if l.Start < 0 || l.End > len(s) || l.Start > l.End {
				t.Errorf("%s line %d bad slice [%d:%d] of len %d", name, i, l.Start, l.End, len(s))
				return
			}
			seg := s[l.Start:l.End]
			if !utf8.ValidString(seg) {
				t.Errorf("%s line %d split UTF-8 rune: %q", name, i, seg)
				return
			}
			// Never split inside ZWJ (\u200d) or combining mark sequence.
			if strings.HasPrefix(seg, "\u200d") || strings.HasSuffix(seg, "\u200d") ||
				strings.HasPrefix(seg, "\u0301") || strings.HasPrefix(seg, "\u0327") {
				t.Errorf("%s line %d split inside grapheme cluster: %+q", name, i, seg)
				return
			}
		}
		wantH := n.para.Height / h.w.scale
		if math.Abs(float64(n.bounds.Height-wantH)) > float64(1/h.w.scale)+1e-3 {
			t.Errorf("%s height mismatch bounds.H=%v para.H=%v", name, n.bounds.Height, wantH)
		}
	}

	var fs *text.FontSystem
	h.do(func() {
		checkClustersIntact(h.w.presented.byID.get("root/narrow/zwj"), sample, "zwj")
		checkClustersIntact(h.w.presented.byID.get("root/narrow/bidi"), bidi, "bidi")
		checkClustersIntact(h.w.presented.byID.get("root/tiny/one_px"), zwjCluster+combCluster, "one_px")
		fs = h.App().fonts
	})

	// Also verify text.Layout directly reports clean grapheme boundaries on ZWJ/BiDi.
	st := text.Style{Size: 14, Scale: 1}
	p := fs.Layout(sample, st, text.LayoutOptions{MaxWidth: 1, Wrap: true, BreakWords: true})
	if len(p.Lines) != 8 {
		t.Fatalf("ZWJ+combining 1px wrap produced %d lines, want 8 grapheme clusters", len(p.Lines))
	}
}

func TestSubpixelWrapThresholdReusableViewAndRichLinks(t *testing.T) {
	t.Run("layout-ChangedSince", func(t *testing.T) {
		tree := layout.NewTree()
		leafStyle := layout.DefaultStyle()
		leafStyle.Size = layout.Size[layout.Dimension]{Width: layout.Percent(1), Height: layout.Length(48)}
		leaf := tree.NewLeaf(leafStyle, layout.MeasureFunc(func(known layout.Size[float32], _ layout.Size[layout.AvailableSpace]) layout.Size[float32] {
			return layout.Size[float32]{Width: known.Width, Height: 48}
		}))
		rootStyle := layout.DefaultStyle()
		rootStyle.Size = layout.Size[layout.Dimension]{Width: layout.Length(100.35), Height: layout.Length(48)}
		root := tree.NewNode(rootStyle, leaf)
		avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(200), Height: layout.Definite(200)}
		if err := tree.Compute(root, avail, layout.Options{RoundingScale: 1}); err != nil {
			t.Fatal(err)
		}
		gen1 := tree.Generation()
		if got := tree.Layout(leaf).Size.Width; got != 100 {
			t.Fatalf("first rounded leaf width = %v, want 100", got)
		}

		rootStyle.Size.Width = layout.Length(100.15)
		tree.SetStyle(root, rootStyle)
		if err := tree.Compute(root, avail, layout.Options{RoundingScale: 1}); err != nil {
			t.Fatal(err)
		}
		if got := tree.Layout(leaf).Size.Width; got != 100 {
			t.Fatalf("second rounded leaf width = %v, want 100", got)
		}
		if !tree.ChangedSince(leaf, gen1) {
			t.Fatal("ChangedSince(leaf, gen1) = false when unrounded leaf width changed under identical rounded size")
		}
	})

	t.Run("reusable-view-and-rich-links", func(t *testing.T) {
		famName := "SubpixelWrapFam"
		famTTF := renameTTFFamily(t, goregular.TTF, famName)
		fs, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fs.RegisterFont(famTTF); err != nil {
			t.Fatal(err)
		}
		fam := FontFamilies(famName)

		// Find a font size whose single-line width has fractional part in [0.18, 0.32]
		// so exactW +/- 0.12 crosses the wrap threshold with identical rounded widths.
		var fontSize, exactW float32
		for sz := float32(12); sz <= 28; sz += 0.05 {
			p := fs.Layout("alpha beta", text.Style{Size: sz, Scale: 1, Family: famName}, text.LayoutOptions{Wrap: false})
			frac := p.Width - float32(math.Floor(float64(p.Width)))
			if frac >= 0.18 && frac <= 0.32 {
				fontSize, exactW = sz, p.Width
				break
			}
		}
		if fontSize == 0 {
			t.Fatal("failed to find fontSize with target fractional width")
		}
		roundedW := float32(math.Round(float64(exactW)))
		wFit := exactW + 0.12
		wWrap := exactW - 0.12
		if float32(math.Round(float64(wFit))) != roundedW || float32(math.Round(float64(wWrap))) != roundedW {
			t.Fatalf("unexpected rounded widths: exact=%v wFit=%v wWrap=%v rounded=%v", exactW, wFit, wWrap, roundedW)
		}

		clicks := 0
		childSubtreeBuilds := 0
		curW := wFit
		childView := newView(func(*Cx) Element {
			return Div().ID("inner").Column().Height(60).WidthFull().Child(
				Rich(
					Span("alpha "),
					Span("beta").Link(func(*Cx) { clicks++ }),
				).ID("r").FontFamily(fam).FontSize(fontSize).WidthFull().Height(48),
				incrementalViewProbe(&childSubtreeBuilds),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("outer").Width(curW).Height(60).Child(Embed(childView))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 120, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) {
			if _, err := a.RegisterFont(famTTF); err != nil {
				t.Fatal(err)
			}
		})
		h.Settle()
		noErrors(t, h)

		const textID = "outer/inner/r"
		const linkID = "outer/inner/r/link0"
		var hitFit Rect
		var fitBoundsSize, fitLocal Size
		var fitErr string
		h.do(func() {
			n := h.w.presented.byID.get(textID)
			if n == nil || n.para == nil {
				fitErr = fmt.Sprintf("missing %s node or para: %v", textID, n)
				return
			}
			if n.bounds.Width != roundedW || n.bounds.Height != 48 {
				fitErr = fmt.Sprintf("fit rounded size = %vx%v, want %vx48", n.bounds.Width, n.bounds.Height, roundedW)
				return
			}
			fitBoundsSize = Size{n.bounds.Width, n.bounds.Height}
			fitLocal = n.localSize(h.w.scale)
			if len(n.para.Lines) != 1 {
				fitErr = fmt.Sprintf("fit lines = %d, want 1 (exactW=%v wFit=%v)", len(n.para.Lines), exactW, wFit)
				return
			}
			ln := h.w.presented.byID.get(linkID)
			if ln == nil || len(ln.hits) != 1 {
				fitErr = fmt.Sprintf("fit link node = %v", ln)
				return
			}
			hitFit = ln.hits[0]
		})
		if fitErr != "" {
			t.Fatal(fitErr)
		}
		h.ClickAt(hitFit.Center().X, hitFit.Center().Y)
		if clicks != 1 {
			t.Fatalf("fit link click count = %d, want 1", clicks)
		}
		// Move pointer off the link before shrinking so moving link0 to line 1 does
		// not trigger a post-layout hover-exit rebuild on childView.
		h.LeaveWindow()
		h.Settle()

		var reusedBefore, buildsBefore int
		h.do(func() {
			reusedBefore = h.w.reusedViews
			buildsBefore = childSubtreeBuilds
		})

		// Shrink parent width across the wrap threshold with identical round(w).
		// childView subtree nodes must be reused without rebuilding, exercising placeShared.
		update(h, root, func() { curW = wWrap })
		noErrors(t, h)
		var reuseErr string
		h.do(func() {
			if h.w.reusedViews <= reusedBefore {
				reuseErr = fmt.Sprintf("expected childView to be reused during width shrink: reused %d -> %d", reusedBefore, h.w.reusedViews)
				return
			}
			if childSubtreeBuilds != buildsBefore {
				reuseErr = fmt.Sprintf("expected childView subtree not rebuilt: %d -> %d", buildsBefore, childSubtreeBuilds)
			}
		})
		if reuseErr != "" {
			t.Fatal(reuseErr)
		}

		var hitWrap Rect
		var wrapErr string
		h.do(func() {
			n := h.w.presented.byID.get(textID)
			wrapBoundsSize := Size{n.bounds.Width, n.bounds.Height}
			if wrapBoundsSize != fitBoundsSize || n.localSize(h.w.scale) != fitLocal {
				wrapErr = fmt.Sprintf("wrap rounded size %v (local %v) != fit %v (local %v)",
					wrapBoundsSize, n.localSize(h.w.scale), fitBoundsSize, fitLocal)
				return
			}
			if len(n.para.Lines) != 2 {
				wrapErr = fmt.Sprintf("wrap lines = %d, want 2 after subpixel shrink (%v -> %v, paraWrapW=%v)", len(n.para.Lines), wFit, wWrap, n.paraWrapW)
				return
			}
			if !within(n.paraWrapW, wWrap, 1e-4) {
				wrapErr = fmt.Sprintf("paraWrapW = %v, want %v", n.paraWrapW, wWrap)
				return
			}
			line1 := &n.para.Lines[1]
			var minX, maxX float32 = math.MaxFloat32, -math.MaxFloat32
			for _, g := range line1.Glyphs {
				if g.Run == 1 {
					minX = min(minX, g.X)
					maxX = max(maxX, g.X+g.Advance)
				}
			}
			if minX > maxX {
				wrapErr = "missing link span glyphs on wrapped line 1"
				return
			}
			ln := h.w.presented.byID.get(linkID)
			if ln == nil || len(ln.hits) != 1 {
				wrapErr = fmt.Sprintf("wrap link node = %v", ln)
				return
			}
			hitWrap = ln.hits[0]
			wantX := n.bounds.X + minX
			wantY := n.bounds.Y + line1.Top()
			if !within(hitWrap.X, wantX, 0.5) || !within(hitWrap.Y, wantY, 0.5) || !within(hitWrap.Width, maxX-minX, 0.5) {
				wrapErr = fmt.Sprintf("wrapped link hit %v mismatches line 1 glyphs (%v,%v w=%v)", hitWrap, wantX, wantY, maxX-minX)
				return
			}
			if ln.bounds != hitWrap {
				wrapErr = fmt.Sprintf("wrapped link bounds %v != hitWrap %v", ln.bounds, hitWrap)
				return
			}
		})
		if wrapErr != "" {
			t.Fatal(wrapErr)
		}

		// Old line-0 hit position must no longer activate the wrapped link, while new hitWrap does.
		h.ClickAt(hitFit.Center().X, hitFit.Center().Y)
		if clicks != 1 {
			t.Fatalf("stale line-0 click activated wrapped link: clicks=%d", clicks)
		}
		h.ClickAt(hitWrap.Center().X, hitWrap.Center().Y)
		if clicks != 2 {
			t.Fatalf("wrapped link click count = %d, want 2", clicks)
		}
	})
}

func TestToolbarHoverStateFontFamilyInvalidation(t *testing.T) {
	wideName, narrowName := "TbHoverWideMono", "TbHoverNarrowSans"
	wideTTF := renameTTFFamily(t, gomono.TTF, wideName)
	narrowTTF := renameTTFFamily(t, goregular.TTF, narrowName)
	wideFam, narrowFam := FontFamilies(wideName), FontFamilies(narrowName)
	register := func(a *App) {
		for _, ttf := range [][]byte{wideTTF, narrowTTF} {
			if _, err := a.RegisterFont(ttf); err != nil {
				t.Fatal(err)
			}
		}
	}
	const label = "iiiiiiiiiiiiiiii"

	var leadW, wideW, narrowW float32
	mh := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("m").Column().AlignItems(Start).FontSize(14).Child(
			Button("lead", "L").FontFamily(wideFam),
			Text(label).ID("wide").FontFamily(wideFam),
			Text(label).ID("narrow").FontFamily(narrowFam),
		)
	}), HeadlessOptions{Width: 400, Height: 200})
	mh.Run(register)
	mh.Settle()
	leadW, wideW, narrowW = mh.Find("m/lead").Bounds[2], mh.Find("m/wide").Bounds[2], mh.Find("m/narrow").Bounds[2]
	mh.Close()
	if !(wideW > narrowW+16) {
		t.Fatalf("expected wide family to measure wider: wide=%v narrow=%v", wideW, narrowW)
	}

	root := newView(func(*Cx) Element {
		return Div().ID("root").Padding(10).FontSize(14).Child(
			Toolbar("tb").Padding(0).Width(leadW+4+(wideW+narrowW)/2).
				FontFamily(narrowFam).
				HoverStyle(func(s *Style) { s.FontFamily(wideFam) }).
				Child(
					ToolbarItem(Button("lead", "L").FontFamily(wideFam)).Priority(ToolbarPriorityHigh),
					ToolbarItem(Text(label).ID("txt")).Overflow(MenuItem{Title: "Text"}),
				),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	h.Run(register)
	h.Settle()
	noErrors(t, h)
	if h.Find("root/tb/txt") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected txt on the bar under the narrow family (txt=%v overflow=%v)", h.Find("root/tb/txt"), h.Find("root/tb/overflow"))
	}

	tbB := h.Find("root/tb").Bounds
	h.HoverAt(tbB[0]+1, tbB[1]+1)
	noErrors(t, h)
	if h.Find("root/tb/txt") != nil || h.Find("root/tb/overflow") == nil {
		t.Fatalf("expected txt to move into More under the hovered wide family (txt=%v overflow=%v)", h.Find("root/tb/txt"), h.Find("root/tb/overflow"))
	}
	var errMsg string
	h.do(func() {
		tb := h.w.presented.byID.get("root/tb")
		if tb == nil || tb.ts.family != wideFam.id || h.w.needsFrame {
			errMsg = fmt.Sprintf("toolbar did not settle on the hovered family: needsFrame=%v tb=%v", h.w.needsFrame, tb)
		}
	})
	if errMsg != "" {
		t.Fatal(errMsg)
	}

	h.LeaveWindow()
	noErrors(t, h)
	if h.Find("root/tb/txt") == nil || h.Find("root/tb/overflow") != nil {
		t.Fatalf("expected txt back on the bar after unhover (txt=%v overflow=%v)", h.Find("root/tb/txt"), h.Find("root/tb/overflow"))
	}
}

func TestToolbarHoverStateOverflowWrapInvalidation(t *testing.T) {
	famName := "TbHoverMonoFam"
	famTTF := renameTTFFamily(t, gomono.TTF, famName)
	fam := FontFamilies(famName)
	longTok := "MMMMMMMMMM"

	// Measure exact height difference of the long token under Anywhere vs Normal wrap.
	var hAnywhere, hNormal, btnH float32
	mRoot := newView(func(*Cx) Element {
		return Div().ID("m").Column().AlignItems(Start).FontFamily(fam).FontSize(14).Child(
			Div().Width(44).Child(Text(longTok).ID("any").MinWidth(0).OverflowWrap(OverflowWrapAnywhere)),
			Div().Width(44).Child(Text(longTok).ID("norm").MinWidth(0).OverflowWrap(OverflowWrapNormal)),
			Button("b", "Ok"),
		)
	})
	mh := NewHeadless(mRoot, HeadlessOptions{Width: 200, Height: 200})
	mh.Run(func(a *App) {
		if _, err := a.RegisterFont(famTTF); err != nil {
			t.Fatal(err)
		}
	})
	mh.Settle()
	hAnywhere = mh.Find("m/any").Bounds[3]
	hNormal = mh.Find("m/norm").Bounds[3]
	btnH = mh.Find("m/b").Bounds[3]
	mh.Close()
	if !(hAnywhere > hNormal+4) {
		t.Fatalf("expected OverflowWrapAnywhere to wrap taller than Normal: any=%v norm=%v", hAnywhere, hNormal)
	}

	// The toolbar height sits between the Normal and Anywhere heights of the
	// variable-height item, which is not pinned so it genuinely moves into More.
	tbH := 16 + 4 + btnH + (hNormal+hAnywhere)/2
	for _, tc := range []struct {
		name          string
		static, hover OverflowWrap
	}{
		{"anywhere-then-hover-normal", OverflowWrapAnywhere, OverflowWrapNormal},
		{"normal-then-hover-anywhere", OverflowWrapNormal, OverflowWrapAnywhere},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newView(func(*Cx) Element {
				return Div().ID("root").Padding(10).Child(
					Toolbar("tb").Vertical().AlignItems(Stretch).Padding(8).Width(60).Height(tbH).
						FontFamily(fam).FontSize(14).
						OverflowWrap(tc.static).
						HoverStyle(func(s *Style) { s.OverflowWrap(tc.hover) }).
						Child(
							ToolbarItem(Button("lead", "Ok")).Priority(ToolbarPriorityHigh),
							ToolbarItem(Div().ID("wrap").WidthFull().Child(Text(longTok).ID("txt").MinWidth(0))).
								Overflow(MenuItem{Title: "Token"}),
						),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 220, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) {
				if _, err := a.RegisterFont(famTTF); err != nil {
					t.Fatal(err)
				}
			})
			h.Settle()
			noErrors(t, h)

			check := func(stage string, wrap OverflowWrap) {
				t.Helper()
				overflowed := wrap == OverflowWrapAnywhere
				txt, more := h.Find("root/tb/wrap/txt"), h.Find("root/tb/overflow")
				if overflowed != (txt == nil) || overflowed != (more != nil) {
					t.Fatalf("%s under %v: want overflowed=%v, got txt=%v overflow=%v", stage, wrap, overflowed, txt, more)
				}
				var errMsg string
				h.do(func() {
					tb := h.w.presented.byID.get("root/tb")
					if tb == nil || tb.ts.overflowWrap != wrap || h.w.needsFrame {
						errMsg = fmt.Sprintf("%s: toolbar did not settle under %v: needsFrame=%v tb=%v", stage, wrap, h.w.needsFrame, tb)
					}
				})
				if errMsg != "" {
					t.Fatal(errMsg)
				}
			}
			check("initial", tc.static)

			// Hover over the toolbar's own padding area to switch its state style.
			tbB := h.Find("root/tb").Bounds
			h.HoverAt(tbB[0]+2, tbB[1]+2)
			noErrors(t, h)
			check("hovered", tc.hover)

			h.LeaveWindow()
			noErrors(t, h)
			check("unhovered", tc.static)
		})
	}
}

func TestVirtualListAndTableRowHeightsInvalidateOnThemeAndInheritedStyles(t *testing.T) {
	type item struct {
		id, text string
	}
	wideName := "ListInvWideMono"
	narrowName := "ListInvNarrowSans"
	wideTTF := renameTTFFamily(t, gomono.TTF, wideName)
	narrowTTF := renameTTFFamily(t, goregular.TTF, narrowName)
	wideFam := FontFamilies(wideName)
	narrowFam := FontFamilies(narrowName)

	populateAndSnapshot := func(t *testing.T, h *Headless, v View, rowsID string) (scrollMaxY float32, row2Top float64, cached int) {
		t.Helper()
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			rn := h.w.presented.byID.get(rowsID)
			cx.ScrollTo(rowsID, rn.scrollMax.Y, ScrollOptions{})
		})
		h.Settle()
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			cx.ScrollTo(rowsID, 0, ScrollOptions{})
		})
		h.Settle()
		h.do(func() {
			rn := h.w.presented.byID.get(rowsID)
			st := h.w.states[rowsID]
			scrollMaxY = rn.scrollMax.Y
			row2Top = st.rows.top[2]
			cached = len(st.rows.byKey)
			if cached < 10 {
				t.Fatalf("%s expected offscreen rows cached in byKey, got %d", rowsID, cached)
			}
		})
		return scrollMaxY, row2Top, cached
	}

	assertInvalidatedShrink := func(t *testing.T, h *Headless, rowsID string, prevMax float32, prevTop float64, prevCached int) {
		t.Helper()
		h.do(func() {
			rn := h.w.presented.byID.get(rowsID)
			st := h.w.states[rowsID]
			if len(st.rows.byKey) >= prevCached {
				t.Fatalf("%s stale offscreen byKey not invalidated: before=%d after=%d", rowsID, prevCached, len(st.rows.byKey))
			}
			if !(rn.scrollMax.Y < prevMax) {
				t.Fatalf("%s scrollMax.Y did not shrink: before=%v after=%v", rowsID, prevMax, rn.scrollMax.Y)
			}
			if !(st.rows.top[2] < prevTop) {
				t.Fatalf("%s row 2 top did not shrink: before=%v after=%v", rowsID, prevTop, st.rows.top[2])
			}
		})
	}

	t.Run("theme-font-family", func(t *testing.T) {
		items := make([]item, 24)
		for i := range items {
			items[i] = item{id: fmt.Sprintf("r%d", i), text: "iiiiiiiiiiiiiiiiiiii"}
		}
		v := newView(func(*Cx) Element {
			return Table("tbl", Slice(items, func(it item) string { return it.id }),
				TextCol("col", "Col", func(it item) string { return it.text }).Width(80).Wrap(0),
			).Width(140).Height(130)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) {
			if _, err := a.RegisterFont(wideTTF); err != nil {
				t.Fatal(err)
			}
			if _, err := a.RegisterFont(narrowTTF); err != nil {
				t.Fatal(err)
			}
			th := LightTheme()
			th.FontFamily = wideFam
			a.SetTheme(th)
		})
		h.Settle()
		noErrors(t, h)

		prevMax, prevTop, prevCached := populateAndSnapshot(t, h, v, "tbl/rows")

		h.Run(func(a *App) {
			th := LightTheme()
			th.FontFamily = narrowFam
			a.SetTheme(th)
		})
		h.Settle()
		noErrors(t, h)
		assertInvalidatedShrink(t, h, "tbl/rows", prevMax, prevTop, prevCached)
	})

	t.Run("ancestor-font-family", func(t *testing.T) {
		items := make([]item, 24)
		for i := range items {
			items[i] = item{id: fmt.Sprintf("r%d", i), text: "iiiiiiiiiiiiiiiiiiii"}
		}
		ancFam := wideFam
		v := newView(func(*Cx) Element {
			return Div().ID("root").FontFamily(ancFam).Child(
				List("list", Slice(items, func(it item) string { return it.id }), func(_ *Cx, it item, _ int) Element {
					return Div().Padding(4).Child(Text(it.text).MinWidth(0).OverflowWrap(OverflowWrapAnywhere))
				}).EstimatedRowHeight(24).Width(90).Height(110),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 180, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) {
			if _, err := a.RegisterFont(wideTTF); err != nil {
				t.Fatal(err)
			}
			if _, err := a.RegisterFont(narrowTTF); err != nil {
				t.Fatal(err)
			}
		})
		h.Settle()
		noErrors(t, h)

		prevMax, prevTop, prevCached := populateAndSnapshot(t, h, v, "root/list")
		update(h, v, func() { ancFam = narrowFam })
		noErrors(t, h)
		assertInvalidatedShrink(t, h, "root/list", prevMax, prevTop, prevCached)
	})

	t.Run("inherited-overflow-wrap", func(t *testing.T) {
		items := make([]item, 24)
		for i := range items {
			items[i] = item{id: fmt.Sprintf("r%d", i), text: "MMMMMMMMMMMMMMMMMMMM"}
		}
		wrapMode := OverflowWrapAnywhere
		v := newView(func(*Cx) Element {
			return Div().ID("root").FontFamily(wideFam).OverflowWrap(wrapMode).Child(
				List("list", Slice(items, func(it item) string { return it.id }), func(_ *Cx, it item, _ int) Element {
					return Div().Padding(4).Child(Text(it.text).MinWidth(0))
				}).EstimatedRowHeight(24).Width(100).Height(110),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 180, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) {
			if _, err := a.RegisterFont(wideTTF); err != nil {
				t.Fatal(err)
			}
		})
		h.Settle()
		noErrors(t, h)

		prevMax, prevTop, prevCached := populateAndSnapshot(t, h, v, "root/list")
		update(h, v, func() { wrapMode = OverflowWrapNormal })
		noErrors(t, h)
		assertInvalidatedShrink(t, h, "root/list", prevMax, prevTop, prevCached)
	})
}

func TestTextAreaAndEditorOverflowWrapNormalHorizontalScroll(t *testing.T) {
	longWord := strings.Repeat("M", 40)
	rtlWord := strings.Repeat("א", 40)

	for _, tc := range []struct {
		name     string
		isEditor bool
		inherit  bool
	}{
		{name: "textarea-direct", isEditor: false, inherit: false},
		{name: "textarea-inherited", isEditor: false, inherit: true},
		{name: "editor-direct", isEditor: true, inherit: false},
		{name: "editor-inherited", isEditor: true, inherit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			val := longWord
			wrap := OverflowWrapNormal
			v := newView(func(*Cx) Element {
				var field Element
				if tc.isEditor {
					ed := Editor("f", val).OnChange(func(_ *Cx, s string) { val = s }).Width(100).Rows(2)
					if !tc.inherit {
						ed.OverflowWrap(wrap)
					}
					field = ed
				} else {
					ta := TextArea("f", val).OnChange(func(_ *Cx, s string) { val = s }).Width(100).Rows(2)
					if !tc.inherit {
						ta.OverflowWrap(wrap)
					}
					field = ta
				}
				root := Div().ID("root").Padding(10).Child(field)
				if tc.inherit {
					root.OverflowWrap(wrap)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			id := "root/f"
			h.Focus(id)
			h.Press("end")
			noErrors(t, h)

			var pb, caret Rect
			var scrollXEnd float32
			h.do(func() {
				n := h.w.presented.byID.get(id)
				st := h.w.states[id]
				if n == nil || st == nil || st.area == nil || st.area.blocks == nil {
					t.Fatalf("missing node or area blocks for %s", id)
				}
				if st.area.blocks.LineCount() != 1 {
					t.Fatalf("OverflowWrapNormal must keep long token unbroken: lines=%d", st.area.blocks.LineCount())
				}
				ed := h.w.fieldEdit(n)
				if !(ed.scrollX > 0) {
					t.Fatalf("expected ed.scrollX > 0 with caret at end, got %v", ed.scrollX)
				}
				pb = n.paddingBox()
				caret = n.caret
				scrollXEnd = ed.scrollX
				if caret.X < pb.X-1 || caret.X+caret.Width > pb.X+pb.Width+1 {
					t.Fatalf("end caret %v outside visible box %v", caret, pb)
				}

				// IME and Editor completion caret coordinates must reflect scrollX.
				ix, iy, _, _, ok := h.w.imeRect(ed.caret, ed.caret)
				if !ok || !within(ix, caret.X, 1) || ix > pb.X+pb.Width+1 {
					t.Fatalf("imeRect=(%v,%v ok=%v) mismatches scrolled caret %v in %v", ix, iy, ok, caret, pb)
				}
				if idx := h.w.imeIndexAt(ix, iy+caret.Height/2); idx < len(val)-2 {
					t.Fatalf("imeIndexAt(%v,%v) = %d, want near %d", ix, iy+caret.Height/2, idx, len(val))
				}
				if tc.isEditor {
					b := builder{w: h.w, f: h.w.presented, th: h.app.theme, fonts: h.app.fonts, scale: h.w.scale}
					ec := b.editorCaretRect(n)
					if !within(ec.X, caret.X, 1) || ec.X > pb.X+pb.Width+1 {
						t.Fatalf("editorCaretRect=%v mismatches scrolled caret %v", ec, caret)
					}
				}

				// Accessibility TextLines must shift clusters and line X left by scrollX.
				ax, ok := (*platformHandler)(h.w).TextLines(id)
				if !ok || ax.LineCount() != 1 {
					t.Fatalf("AX TextLines ok=%v count=%d", ok, ax.LineCount())
				}
				l0 := ax.Line(0)
				if !(l0.X < pb.X) || len(l0.ClusterX) == 0 {
					t.Fatalf("AX line 0 not horizontally shifted left: l0.X=%v pb.X=%v clusters=%d", l0.X, pb.X, len(l0.ClusterX))
				}
				lastCX := l0.ClusterX[len(l0.ClusterX)-1]
				if lastCX < pb.X-2 || lastCX > pb.X+pb.Width+2 {
					t.Fatalf("AX last visible cluster X=%v outside %v (scrollX=%v)", lastCX, pb, scrollXEnd)
				}
			})

			// Pointer click near the visible right edge hits the scrolled-into-view tail, not byte 0.
			h.ClickAt(pb.X+pb.Width-6, caret.Y+caret.Height/2)
			h.do(func() {
				ed := h.w.fieldEdit(h.w.presented.byID.get(id))
				if ed.caret <= len(val)/2 {
					t.Fatalf("click near scrolled right edge landed at caret=%d, want > %d", ed.caret, len(val)/2)
				}
			})

			// Home scrolls back to X=0.
			h.Press("home")
			h.do(func() {
				n := h.w.presented.byID.get(id)
				ed := h.w.fieldEdit(n)
				if ed.caret != 0 || ed.scrollX != 0 {
					t.Fatalf("after Home: caret=%d scrollX=%v, want 0, 0", ed.caret, ed.scrollX)
				}
				if n.caret.X < pb.X-1 || n.caret.X > pb.X+16 {
					t.Fatalf("after Home: caret.X=%v not near box left %v", n.caret.X, pb.X)
				}
			})

			// Re-scroll to end then switch to OverflowWrapAnywhere: wraps onto multiple lines and clears scrollX.
			h.Press("end")
			update(h, v, func() { wrap = OverflowWrapAnywhere })
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get(id)
				ed := h.w.fieldEdit(n)
				blk := h.w.states[id].area.blocks
				if blk.LineCount() <= 1 {
					t.Fatalf("expected wrap onto multiple lines after OverflowWrapAnywhere, got %d", blk.LineCount())
				}
				if ed.scrollX != 0 {
					t.Fatalf("expected ed.scrollX reset to 0 after wrap enabled, got %v", ed.scrollX)
				}
			})
		})
	}

	t.Run("rtl-long-word", func(t *testing.T) {
		for _, isEditor := range []bool{false, true} {
			val := rtlWord
			v := newView(func(*Cx) Element {
				var field Element
				if isEditor {
					field = Editor("f", val).OnChange(func(_ *Cx, s string) { val = s }).Width(100).Rows(2).OverflowWrap(OverflowWrapNormal)
				} else {
					field = TextArea("f", val).OnChange(func(_ *Cx, s string) { val = s }).Width(100).Rows(2).OverflowWrap(OverflowWrapNormal)
				}
				return Div().ID("root").Padding(10).Child(field)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, verifyIncremental: true})
			id := "root/f"
			h.Focus(id)
			h.do(func() {
				n := h.w.presented.byID.get(id)
				ed := h.w.fieldEdit(n)
				ed.move(len(val), false)
				h.w.markDirty()
			})
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get(id)
				ed := h.w.fieldEdit(n)
				pb := n.paddingBox()
				blk := h.w.states[id].area.blocks
				if blk.LineCount() != 1 {
					t.Fatalf("RTL OverflowWrapNormal wrapped: lines=%d", blk.LineCount())
				}
				if !(ed.scrollX < 0) {
					t.Fatalf("RTL long word at end expected scrollX < 0, got %v", ed.scrollX)
				}
				if n.caret.X < pb.X-1 || n.caret.X > pb.X+pb.Width+1 {
					t.Fatalf("RTL scrolled end caret %v outside %v", n.caret, pb)
				}
				ix, _, _, _, ok := h.w.imeRect(ed.caret, ed.caret)
				if !ok || !within(ix, n.caret.X, 1) {
					t.Fatalf("RTL imeRect x=%v mismatches caret %v (ok=%v)", ix, n.caret, ok)
				}
			})
			h.Close()
		}
	})
}

// renameTTFFamily returns a copy of a single-face TTF whose OpenType name table
// records (nameID 1, 4, 6, 16) are rewritten to targetFamily so tests can register
// distinct custom families with deterministic width differences.
func renameTTFFamily(t *testing.T, src []byte, targetFamily string) []byte {
	t.Helper()
	data := bytes.Clone(src)
	if len(data) < 12 {
		t.Fatal("font too short")
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	var nameOff, nameLen uint32
	for i := range numTables {
		off := 12 + i*16
		if off+16 > len(data) {
			t.Fatal("corrupt sfnt table directory")
		}
		if string(data[off:off+4]) == "name" {
			nameOff = binary.BigEndian.Uint32(data[off+8 : off+12])
			nameLen = binary.BigEndian.Uint32(data[off+12 : off+16])
			break
		}
	}
	if nameLen < 6 || int(nameOff+nameLen) > len(data) {
		t.Fatal("missing name table")
	}
	tbl := data[nameOff : nameOff+nameLen]
	count := int(binary.BigEndian.Uint16(tbl[2:4]))
	strBase := int(binary.BigEndian.Uint16(tbl[4:6]))

	encodeUTF16BE := func(s string) []byte {
		out := make([]byte, len(s)*2)
		for i := 0; i < len(s); i++ {
			out[2*i+1] = s[i]
		}
		return out
	}

	var newStrings bytes.Buffer
	type recInfo struct {
		platform, encoding, lang, nameID uint16
		bytes                            []byte
	}
	var recs []recInfo
	for i := range count {
		rOff := 6 + i*12
		if rOff+12 > len(tbl) {
			t.Fatal("corrupt name record")
		}
		plat := binary.BigEndian.Uint16(tbl[rOff : rOff+2])
		enc := binary.BigEndian.Uint16(tbl[rOff+2 : rOff+4])
		lang := binary.BigEndian.Uint16(tbl[rOff+4 : rOff+6])
		nid := binary.BigEndian.Uint16(tbl[rOff+6 : rOff+8])
		slen := int(binary.BigEndian.Uint16(tbl[rOff+8 : rOff+10]))
		soff := int(binary.BigEndian.Uint16(tbl[rOff+10 : rOff+12]))
		if strBase+soff+slen > len(tbl) {
			t.Fatal("corrupt name string")
		}
		raw := tbl[strBase+soff : strBase+soff+slen]
		if nid == 1 || nid == 4 || nid == 6 || nid == 16 {
			if plat == 1 && enc == 0 {
				raw = []byte(targetFamily)
			} else {
				raw = encodeUTF16BE(targetFamily)
			}
		}
		recs = append(recs, recInfo{plat, enc, lang, nid, raw})
	}
	var newTbl bytes.Buffer
	newTbl.Write(tbl[:6])
	recTable := make([]byte, len(recs)*12)
	for i, r := range recs {
		off := newStrings.Len()
		newStrings.Write(r.bytes)
		binary.BigEndian.PutUint16(recTable[i*12:], r.platform)
		binary.BigEndian.PutUint16(recTable[i*12+2:], r.encoding)
		binary.BigEndian.PutUint16(recTable[i*12+4:], r.lang)
		binary.BigEndian.PutUint16(recTable[i*12+6:], r.nameID)
		binary.BigEndian.PutUint16(recTable[i*12+8:], uint16(len(r.bytes)))
		binary.BigEndian.PutUint16(recTable[i*12+10:], uint16(off))
	}
	newTbl.Write(recTable)
	newTbl.Write(newStrings.Bytes())
	// Pad new name table to 4-byte boundary and append at end of sfnt.
	for newTbl.Len()%4 != 0 {
		newTbl.WriteByte(0)
	}
	newOff := uint32(len(data))
	for len(data)%4 != 0 {
		data = append(data, 0)
		newOff++
	}
	data = append(data, newTbl.Bytes()...)
	for i := range numTables {
		off := 12 + i*16
		if string(data[off:off+4]) == "name" {
			binary.BigEndian.PutUint32(data[off+8:off+12], newOff)
			binary.BigEndian.PutUint32(data[off+12:off+16], uint32(newTbl.Len()))
			break
		}
	}
	return data
}
