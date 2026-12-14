package ui

import (
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

// A span with a larger font size makes its line taller; selection by
// dragging still maps points to the right lines.
func TestRichMixedSizes(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Padding(10).
			Child(Rich(Span("Title").FontSize(40), Span(" then body text that wraps")).ID("r").Selectable().Width(200)).
			Child(Text("plain").ID("p"))
	})
	h := headless(t, v)
	noErrors(t, h)
	r, p := h.Find("r").Bounds, h.Find("p").Bounds
	var lines []struct{ top, h float32 }
	h.do(func() {
		for _, l := range h.w.presented.byID.get("r").para.Lines {
			lines = append(lines, struct{ top, h float32 }{l.Top() / h.w.scale, l.Height / h.w.scale})
		}
	})
	if len(lines) < 2 || lines[0].h < 40 || lines[1].h > 20 || lines[1].top != lines[0].h {
		t.Fatalf("lines %+v", lines)
	}
	if want := lines[0].h + lines[1].h*float32(len(lines)-1); r[3] < want-0.5 || p[1] < r[1]+want-0.5 {
		t.Fatalf("rich bounds %v (want height %v), next text at %v", r, want, p[1])
	}
	// Drag from the start of the big first line to the end of the second
	// line (a point that a uniform line height would put on line 3).
	y1 := r[1] + lines[1].top + lines[1].h*0.9
	h.Drag(r[0]+0.5, r[1]+lines[0].h*0.8, r[0]+r[2]-0.5, y1)
	h.Press("mod-c")
	got := h.Clipboard()
	var want string
	h.do(func() {
		n := h.w.presented.byID.get("r")
		want = n.text[:n.para.Lines[1].End]
	})
	if got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}
}

var openDocs = NewAction("docs.open", Interact)

func linkView(clicks *int, opened *int) *viewFunc {
	return newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).On(openDocs.Handle(func(cx *Cx) error { *opened++; return nil })).
			Child(Rich(
				Span("Read the "),
				Span("guide").Link(func(cx *Cx) { *clicks++ }).Href("https://example.com/guide"),
				Span(" or the "),
				Span("docs").Italic().LinkAction(openDocs),
				Span(" now."),
			).ID("p").Selectable().Width(300))
	})
}

func TestRichLinks(t *testing.T) {
	var clicks, opened int
	h := headless(t, linkView(&clicks, &opened))
	noErrors(t, h)
	p := h.Find("root/p")
	if p == nil || p.Label != "Read the guide or the docs now." || len(p.Children) != 2 {
		t.Fatalf("text node %+v", p)
	}
	l0, l1 := p.Children[0], p.Children[1]
	if l0.ID != "root/p/link0" || l0.Role != "link" || l0.Label != "guide" || l0.Value != "https://example.com/guide" ||
		!strings.Contains(strings.Join(l0.Actions, ","), agent.OpActivate) || l1.ID != "root/p/link1" || l1.Label != "docs" {
		t.Fatalf("links %+v %+v", l0, l1)
	}
	// The link covers its own words only.
	if l0.Bounds[0] <= p.Bounds[0] || l0.Bounds[2] <= 0 || l0.Bounds[0]+l0.Bounds[2] >= l1.Bounds[0] {
		t.Fatalf("link bounds %v %v in %v", l0.Bounds, l1.Bounds, p.Bounds)
	}

	// Click, with the pointer cursor and a hover underline.
	if err := h.Click("root/p/link0"); err != nil || clicks != 1 {
		t.Fatalf("click: %v clicks=%d", err, clicks)
	}
	var cur Cursor
	var hot bool
	h.do(func() {
		f := h.w.presented
		ln := f.byID.get("root/p/link0")
		hit := f.hitTest(ln.bounds.Center())
		cur = hit.style.cursor
		b := &builder{w: h.w}
		hot = b.linkHot(ln)
	})
	if cur != CursorPointer || !hot {
		t.Fatalf("hover: cursor %v underline %v", cur, hot)
	}
	// Clicking the plain words does not activate a link.
	h.ClickAt(p.Bounds[0]+2, l0.Bounds[1]+l0.Bounds[3]/2)
	if clicks != 1 {
		t.Fatal("click beside the link activated it")
	}

	// Keyboard: Tab reaches the text (selectable) and then each link.
	h.Focus("")
	for _, want := range []string{"root/p", "root/p/link0", "root/p/link1"} {
		h.Press("tab")
		if f := h.Focused(); f != want {
			t.Fatalf("tab focus %q, want %q", f, want)
		}
	}
	h.Press("enter")
	if opened != 1 {
		t.Fatalf("enter on link1: opened=%d", opened)
	}
	h.Press("shift-tab")
	h.Press("enter")
	if clicks != 2 {
		t.Fatalf("enter on link0: clicks=%d", clicks)
	}

	// Agents: an Interact action link works with interact; the OnClick link
	// needs mutate (D009).
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/p/link1", Op: agent.OpActivate}); err != nil || opened != 2 {
		t.Fatalf("agent link1: %v opened=%d", err, opened)
	}
	obs, _ = c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/p/link0", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("agent link0 without mutate: %v", err)
	}

	// Dragging over the plain words still selects text.
	h.Focus("")
	y := l0.Bounds[1] + l0.Bounds[3]/2
	h.Drag(p.Bounds[0]+0.5, y, l0.Bounds[0]-0.5, y)
	h.Press("mod-c")
	if got := h.Clipboard(); got != "Read the " {
		t.Fatalf("selected %q", got)
	}
	if clicks != 2 {
		t.Fatalf("drag activated a link: %d", clicks)
	}
}

func TestRichLinkTruncatedFocus(t *testing.T) {
	clicks := 0
	v := newView(func(*Cx) Element {
		return Div().Column().Child(
			Rich(Span("Read the introduction before visiting "),
				Span("the guide").Link(func(*Cx) { clicks++ })).ID("p").MaxLines(1),
			Button("next", "Next"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 100, verifyIncremental: true})
	defer h.Close()
	must(t, h.Press("tab"))
	if h.Focused() != "p/link0" {
		t.Fatalf("visible link focus %q", h.Focused())
	}
	visible := presentedNode(h, "p/link0")
	h.Resize(100, 100, 1)
	truncated := presentedNode(h, "p/link0")
	if len(truncated.hits) != 0 || truncated.focusable || !visible.focusable || h.Focused() != "" {
		t.Fatalf("truncated link: hits %v, focusable %v (was %v), focus %q", truncated.hits, truncated.focusable, visible.focusable, h.Focused())
	}
	must(t, h.Press("tab"))
	must(t, h.Press("enter"))
	if h.Focused() != "next" || clicks != 0 {
		t.Fatalf("truncated link: focus %q, clicks %d", h.Focused(), clicks)
	}
	h.Resize(500, 100, 1)
	must(t, h.Press("shift-tab"))
	must(t, h.Press("enter"))
	if h.Focused() != "p/link0" || clicks != 1 || truncated.focusable {
		t.Fatalf("restored link: focus %q, clicks %d, old frame focusable %v", h.Focused(), clicks, truncated.focusable)
	}
	noErrors(t, h)
}

// A link that wraps is hit on every line it covers.
func TestRichLinkWraps(t *testing.T) {
	clicks := 0
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Rich(
			Span("Start "),
			Span("a long link that wraps over lines").Link(func(cx *Cx) { clicks++ }),
		).ID("t").Width(120))
	})
	h := headless(t, v)
	noErrors(t, h)
	var hits []Rect
	h.do(func() { hits = h.w.presented.byID.get("t/link0").hits })
	if len(hits) < 2 {
		t.Fatalf("hits %v", hits)
	}
	for i, r := range hits {
		h.ClickAt(r.X+r.Width/2, r.Y+r.Height/2)
		if clicks != i+1 {
			t.Fatalf("click on line %d of the link: clicks=%d", i, clicks)
		}
	}
	if b := h.Find("t/link0").Bounds; (Rect{b[0], b[1], b[2], b[3]}) != hits[0] {
		t.Fatalf("bounds %v, want the first line %v", b, hits[0])
	}
}

// A link split by text of the other direction is hit on each of its
// pieces, not on the text between: in "גג בב aa dd", shown as
// "aa dd בב גג", the link "בב aa" is "aa" and " בב". Its bounds are where
// it starts, on the right.
func TestRichLinkBidi(t *testing.T) {
	clicks := 0
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Rich(
			Span("גג "),
			Span("בב aa").Link(func(cx *Cx) { clicks++ }),
			Span(" dd"),
		).ID("t"))
	})
	h := headless(t, v)
	noErrors(t, h)
	var hits []Rect
	h.do(func() { hits = h.w.presented.byID.get("t/link0").hits })
	if len(hits) != 2 || hits[0].X+hits[0].Width >= hits[1].X {
		t.Fatalf("hits %v", hits)
	}
	y := hits[0].Y + hits[0].Height/2
	h.ClickAt((hits[0].X+hits[0].Width+hits[1].X)/2, y)
	if clicks != 0 {
		t.Fatal("a click between the pieces activated the link")
	}
	for i, r := range hits {
		h.ClickAt(r.X+r.Width/2, y)
		if clicks != i+1 {
			t.Fatalf("click on piece %d: clicks=%d", i, clicks)
		}
	}
	if b := h.Find("t/link0").Bounds; (Rect{b[0], b[1], b[2], b[3]}) != hits[1] {
		t.Fatalf("bounds %v, want where the link starts %v", b, hits[1])
	}
}

func TestRichLinkNeedsID(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Child(Rich(Span("x").Link(func(*Cx) {})))
	})
	h := headless(t, v)
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "with links needs an ID") {
		t.Fatalf("errors %v", errs)
	}
}

// The text package gets the scale, and plain and rich text keep their
// logical widths at 2x with system fonts, whose spacing depends on the
// logical size (ADR-008).
func TestTextLogicalSizeAcrossScales(t *testing.T) {
	b := &builder{scale: 2}
	if st, _ := b.textOptions(textStyle{size: 13}, 0); st.Size != 26 || st.Scale != 2 {
		t.Fatalf("text style %+v at scale 2", st)
	}
	v := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Padding(10).
			Child(Text("Settings General Appearance").FontSize(13).ID("p")).
			Child(Text("Large Title").FontSize(28).Bold().ID("h")).
			Child(Rich(Span("Body "), Span("Heading").FontSize(24)).ID("r"))
	})
	widths := func(scale float32) map[string]float32 {
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, Scale: scale, SystemFonts: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		out := map[string]float32{}
		for _, id := range []string{"p", "h", "r"} {
			out[id] = h.Find(id).Bounds[2]
		}
		return out
	}
	w1, w2 := widths(1), widths(2)
	for id, w := range w1 {
		// Text boxes round up to whole physical pixels and add one, which
		// gives W+1..W+2 at 1x and W+0.5..W+1 at 2x.
		if d := w2[id] - w; d > 2 || d < -2 {
			t.Errorf("%s: width %v at 2x, %v at 1x", id, w2[id], w)
		}
	}
}

// Lang is inherited from App.SetLang and ancestors, overridden by elements
// and spans, and reaches the shaper: with per-language CJK fonts the same
// Han character uses different faces.
func TestLangInheritance(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Column().
			Child(Text("直").ID("app")).
			Child(Div().Lang("ja").
				Child(Text("直").ID("ja")).
				Child(Text("直").Lang("zh-HK").ID("hk")).
				Child(Rich(Span("直"), Span("直").Lang("ko")).ID("r")))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, SystemFonts: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	langs := func() map[string]string {
		out := map[string]string{}
		h.do(func() {
			for _, id := range []string{"app", "ja", "hk", "r"} {
				out[id] = h.w.presented.byID.get(id).ts.lang.String()
			}
		})
		return out
	}
	if got := langs(); got["app"] != "" || got["ja"] != "ja" || got["hk"] != "zh-HK" || got["r"] != "ja" {
		t.Fatalf("languages %v", got)
	}
	var faces [4]uint32 // ja, zh-HK, rich ja span, rich ko span
	h.do(func() {
		faces[0] = h.w.presented.byID.get("ja").para.Lines[0].Glyphs[0].Face
		faces[1] = h.w.presented.byID.get("hk").para.Lines[0].Glyphs[0].Face
		g := h.w.presented.byID.get("r").para.Lines[0].Glyphs
		faces[2], faces[3] = g[0].Face, g[1].Face
	})
	if faces[0] != faces[2] {
		t.Errorf("rich span did not inherit ja: faces %v", faces)
	}
	if faces[0] == faces[1] || faces[2] == faces[3] {
		t.Logf("no per-language CJK fonts: faces %v", faces)
	}
	h.Run(func(a *App) { a.SetLang("ko") })
	if got := langs(); got["app"] != "ko" || got["ja"] != "ja" {
		t.Fatalf("after SetLang: %v", got)
	}
}

// Language tags are interned from any goroutine: equal tags share an ID,
// different tags (also case variants, which the text package normalizes)
// do not, and "" is 0.
func TestInternLang(t *testing.T) {
	if id := internLang(""); id != 0 {
		t.Fatalf(`internLang("") = %d`, id)
	}
	tags := []string{"ja", "zh-HK", "zh-hk", "x-ambi-test-a", "x-ambi-test-b", "x-ambi-test-c"}
	ids := make([][]langID, 8)
	var wg sync.WaitGroup
	for g := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, tag := range tags {
				ids[g] = append(ids[g], internLang(tag))
			}
		}()
	}
	wg.Wait()
	byID := map[langID]string{}
	for g := range ids {
		for i, id := range ids[g] {
			if id == 0 || id != ids[0][i] || id.String() != tags[i] {
				t.Errorf("goroutine %d: %q -> %d (%q), goroutine 0 got %d", g, tags[i], id, id.String(), ids[0][i])
			}
			if tag, ok := byID[id]; ok && tag != tags[i] {
				t.Errorf("%q and %q share ID %d", tag, tags[i], id)
			}
			byID[id] = tags[i]
		}
	}
}

func TestRichHrefOpensURL(t *testing.T) {
	var customClicks, actionCalls int
	customAct := NewAction("rich.custom", Interact)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(10).
			On(customAct.Handle(func(*Cx) error { actionCalls++; return nil })).
			Child(Rich(
				Span("Visit "),
				Span("auto").Href("https://example.com/auto"),
				Span(" or "),
				Span("custom").Href("https://example.com/ignored1").Link(func(*Cx) { customClicks++ }),
				Span(" or "),
				Span("act").Href("https://example.com/ignored2").LinkAction(customAct),
				Span(" or "),
				Span("bad").Href("file:///tmp/bad"),
			).ID("r").Width(400))
	})
	h := headless(t, v)
	noErrors(t, h)

	r := h.Find("root/r")
	if r == nil || len(r.Children) != 4 {
		t.Fatalf("rich children = %+v", r)
	}
	if r.Children[0].Role != string(RoleLink) || r.Children[0].Value != "https://example.com/auto" {
		t.Fatalf("href-only link = %+v", r.Children[0])
	}

	// Click href-only link opens URL.
	if err := h.Click("root/r/link0"); err != nil {
		t.Fatal(err)
	}
	targets := h.OpenedTargets()
	if len(targets) != 1 || targets[0].URL != "https://example.com/auto" {
		t.Fatalf("OpenedTargets after click = %+v", targets)
	}
	h.ClearOpenedTargets()

	// Keyboard Tab + Enter activates href-only link.
	h.Focus("root/r/link0")
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if targets = h.OpenedTargets(); len(targets) != 1 || targets[0].URL != "https://example.com/auto" {
		t.Fatalf("OpenedTargets after Enter = %+v", targets)
	}
	h.ClearOpenedTargets()

	// Links with explicit Link or LinkAction keep custom handler precedence without calling OpenURL.
	if err := h.Click("root/r/link1"); err != nil || customClicks != 1 {
		t.Fatalf("custom link click: err=%v clicks=%d", err, customClicks)
	}
	if err := h.Click("root/r/link2"); err != nil || actionCalls != 1 {
		t.Fatalf("action link click: err=%v calls=%d", err, actionCalls)
	}
	if len(h.OpenedTargets()) != 0 {
		t.Fatalf("custom handlers unexpectedly opened URLs: %+v", h.OpenedTargets())
	}

	// Invalid file: href routes validation error to App.OnError.
	if err := h.Click("root/r/link3"); err != nil {
		t.Fatal(err)
	}
	if errs := h.Errors(); len(errs) != 1 {
		t.Fatalf("invalid href errors = %v, want 1", errs)
	}
}
