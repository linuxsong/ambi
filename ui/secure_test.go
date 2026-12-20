package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// fieldGlyphs returns the glyph keys drawn inside the bounds of element id.
func fieldGlyphs(h *Headless, id string) []uint32 {
	var keys []uint32
	h.do(func() {
		f := h.w.presented
		r := f.byID.get(id).bounds
		for _, g := range f.scene.Glyphs {
			x, y := g.X/f.scale, g.Y/f.scale
			if x >= r.X && x < r.X+r.Width && y >= r.Y && y <= r.Y+r.Height {
				keys = append(keys, g.Key.Glyph)
			}
		}
	})
	return keys
}

// bullets reports whether keys are n identical glyphs.
func bullets(keys []uint32, n int) bool {
	if len(keys) != n {
		return false
	}
	for _, k := range keys {
		if k != keys[0] {
			return false
		}
	}
	return true
}

func TestSecureFieldDrawsBullets(t *testing.T) {
	var pw, name string
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(8).
			Child(TextField("pw", pw).OnChange(func(_ *Cx, s string) { pw = s }).Secure().Width(300).Placeholder("Password")).
			Child(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s }).Width(300))
	})
	h := headless(t, v)
	h.Click("pw")
	h.Type("pä55wörd")
	if pw != "pä55wörd" {
		t.Fatalf("bound value %q", pw)
	}
	if g := fieldGlyphs(h, "pw"); !bullets(g, 8) {
		t.Fatalf("focused: glyphs %v, want 8 bullets", g)
	}
	// Composition is shown as bullets too.
	h.do(func() { h.w.preeditInput("ni", 2) })
	if g := fieldGlyphs(h, "pw"); !bullets(g, 10) {
		t.Fatalf("composing: glyphs %v, want 10 bullets", g)
	}
	h.do(func() { h.w.preeditInput("", 0) })
	// Undo restores text, still drawn as bullets.
	h.Press("backspace")
	h.Press("backspace")
	h.Press("mod-z")
	if pw != "pä55wörd" {
		t.Fatalf("after undo: %q", pw)
	}
	if g := fieldGlyphs(h, "pw"); !bullets(g, 8) {
		t.Fatalf("after undo: glyphs %v", g)
	}
	h.Click("name")
	h.Type("ab")
	if g := fieldGlyphs(h, "pw"); !bullets(g, 8) {
		t.Fatalf("unfocused: glyphs %v", g)
	}
	if g := fieldGlyphs(h, "name"); len(g) != 2 || g[0] == g[1] {
		t.Fatalf("normal field glyphs %v", g)
	}
	// The empty secure field shows its placeholder.
	update(h, v, func() { pw = "" })
	h.Click("pw")
	if g := fieldGlyphs(h, "pw"); len(g) != len("Password") || bullets(g, len(g)) {
		t.Fatalf("placeholder glyphs %v", g)
	}
	noErrors(t, h)
}

func TestSecureFieldClipboard(t *testing.T) {
	pw := "hunter2"
	v := newView(func(cx *Cx) Element {
		return TextField("pw", pw).OnChange(func(_ *Cx, s string) { pw = s }).Secure().Width(300)
	})
	h := headless(t, v)
	h.Run(func(a *App) { _ = a.WriteClipboard(TextPackage("clip")) })
	h.Click("pw")
	for _, k := range []string{"mod-a", "mod-c", "mod-x"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.Clipboard(); got != "clip" || pw != "hunter2" {
		t.Fatalf("copy/cut: clipboard %q, value %q", got, pw)
	}
	h.Press("end")
	h.Press("mod-v") // paste works
	if pw != "hunter2clip" {
		t.Fatalf("paste: %q", pw)
	}
}

func TestSecureOffsets(t *testing.T) {
	s := "e\u0301x中" // a two-rune grapheme, then two more runes
	if got := secureShown(s); got != strings.Repeat(bullet, 4) {
		t.Fatalf("shown %q", got)
	}
	b := len(bullet)
	for _, c := range []struct{ shown, want int }{{0, 0}, {b, 0}, {2 * b, 3}, {3 * b, 4}, {4 * b, len(s)}, {9 * b, len(s)}} {
		if got := secureIndex(s, c.shown); got != c.want {
			t.Errorf("secureIndex(%d) = %d, want %d", c.shown, got, c.want)
		}
	}
	complex := "a\u0301👩‍💻\U0001F1FA\U0001F1F8\u0600b中"
	runeEnds := []int{0}
	for i := range complex {
		if i > 0 {
			runeEnds = append(runeEnds, i)
		}
	}
	runeEnds = append(runeEnds, len(complex))
	bounds := text.GraphemeBoundaries(complex)
	for rIdx, end := range runeEnds {
		want := 0
		for _, gb := range bounds {
			if gb <= end {
				want = gb
			}
		}
		if got := secureIndex(complex, rIdx*b); got != want {
			t.Errorf("secureIndex(complex, %d*b) = %d, want %d", rIdx, got, want)
		}
	}
	if got := secureIndex("", 0); got != 0 {
		t.Errorf("secureIndex empty = %d, want 0", got)
	}
	if got := secureIndex(complex, 999); got != len(complex) {
		t.Errorf("secureIndex past end = %d, want %d", got, len(complex))
	}
	if got := secureOffset(s, 3); got != 2*b {
		t.Errorf("secureOffset(3) = %d", got)
	}
	// A click past the end puts the caret at the end of the real text.
	pw := s
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(TextField("pw", pw).OnChange(func(_ *Cx, s string) { pw = s }).Secure().Width(300))
	})
	h := headless(t, v)
	h.Click("pw")
	h.ClickAt(300, 20)
	if _, caret, _ := h.FieldText("pw"); caret != len(s) {
		t.Fatalf("caret %d after click past the end", caret)
	}
}

type secretsView struct {
	pw, key string
	open    bool
}

func (v *secretsView) Render(cx *Cx) Element {
	return Div().Column().Gap(8).Padding(8).
		Child(TextField("pw", v.pw).OnChange(func(_ *Cx, s string) { v.pw = s }).Secure().Label("Password").Width(300)).
		Child(Div().ID("cloud").Column().Private().
			Child(Text("Secret key: AKIA-SECRET-1")).
			Child(TextField("key", v.key).OnChange(func(_ *Cx, s string) { v.key = s }).Width(300)).
			Child(SelectStrings("region", []string{"eu-SECRET-west"}).SelectedKey("eu-SECRET-west").OnSelect(func(cx *Cx, _, _ string) {})).
			Child(Button("show", "Reveal SECRET").OnClick(func(cx *Cx) { v.open = !v.open }))).
		Child(Text("Public text")).
		Child(Div().ID("pub").Role(RoleButton).OnClick(func(cx *Cx) {}).Child(Text("Labelled by SECRET").Private()))
}

func hello(t *testing.T, h *Headless, cp string) *agent.Client {
	t.Helper()
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{cp}}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSecureAndPrivateSemantics(t *testing.T) {
	v := &secretsView{pw: "hunter2-SECRET", key: "k-SECRET"}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })

	// Tests and accessibility see private text, never the password.
	if n := h.Find("pw"); n.Value != "" || !n.Secure || n.Label != "Password" {
		t.Fatalf("secure node %+v", n)
	}
	if n := h.Find("cloud/key"); n.Value != "k-SECRET" || !n.Private {
		t.Fatalf("private node in tests %+v", n)
	}
	var ax string
	h.do(func() {
		var walk func(*SemNode)
		walk = func(n *SemNode) {
			a := toAX(n)
			if n.ID == "pw" && !a.Secure {
				t.Error("AX node not secure")
			}
			ax += a.Value + "|"
			for _, c := range n.Children {
				walk(c)
			}
		}
		walk(h.w.presented.sem)
	})
	if strings.Contains(ax, "hunter2") {
		t.Fatalf("password reaches accessibility: %s", ax)
	}

	h.Click("cloud/region") // opens the option list (an anchored layer)
	for _, cp := range []string{agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive} {
		c := hello(t, h, cp)
		for _, p := range []agent.ObserveParams{{}, {Root: "cloud"}, {Root: "cloud/key"}, {MaxDepth: 2}} {
			obs, err := c.Observe(p)
			if err != nil {
				t.Fatalf("%s %+v: %v", cp, p, err)
			}
			raw, _ := json.Marshal(obs)
			js := string(raw)
			if strings.Contains(js, "hunter2") {
				t.Fatalf("%s: password in observe: %s", cp, js)
			}
			if leak := strings.Contains(js, "SECRET"); leak != (cp == agent.CapSensitive) {
				t.Errorf("%s %+v: private text present=%v: %s", cp, p, leak, js)
			}
		}
		obs, _ := c.Observe(agent.ObserveParams{})
		key := obs.Tree.Find("cloud/key")
		if key == nil || key.Role != string(RoleTextField) || !key.Private || key.Bounds[2] == 0 {
			t.Fatalf("%s: private field must keep role, ID and bounds: %+v", cp, key)
		}
		opts := obs.Tree.Find("cloud/region/options")
		if opts == nil || len(opts.Children) == 0 || !opts.Children[0].Private || strings.Contains(opts.Children[0].ID, "SECRET") {
			t.Errorf("%s: option layer not private or leaked key: %+v", cp, opts)
		}
		if n := obs.Tree.Find("pub"); n == nil || !n.Private {
			t.Errorf("%s: button labelled by private text: %+v", cp, n)
		}
		if n := obs.Tree.Find("pw"); n == nil || !n.Secure || n.Label != "Password" {
			t.Errorf("%s: secure node %+v", cp, n)
		}
		// Public text stays.
		pub := false
		obs.Tree.Walk(func(n *agent.Node) { pub = pub || n.Label == "Public text" })
		if !pub {
			t.Errorf("%s: public text redacted", cp)
		}
	}
}

func TestSecureSetValueNeedsSensitive(t *testing.T) {
	v := &secretsView{}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	val, _ := json.Marshal("s3cret-VALUE")

	c := hello(t, h, agent.CapMutate)
	obs, _ := c.Observe(agent.ObserveParams{})
	_, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "pw", Op: agent.OpSetValue, Value: val})
	if agent.ErrorCode(err) != agent.ErrDenied || v.pw != "" || strings.Contains(err.Error(), "VALUE") {
		t.Fatalf("mutate set_value on a secure field: %v (value %q)", err, v.pw)
	}
	// A private (not secure) field takes Mutate as usual.
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "cloud/key", Op: agent.OpSetValue, Value: val}); err != nil || v.key != "s3cret-VALUE" {
		t.Fatalf("set_value on a private field: %v (%q)", err, v.key)
	}

	s := hello(t, h, agent.CapSensitive)
	obs, _ = s.Observe(agent.ObserveParams{})
	res, err := s.Act(agent.ActParams{Rev: obs.Rev, Target: "pw", Op: agent.OpSetValue, Value: val})
	if err != nil || v.pw != "s3cret-VALUE" {
		t.Fatalf("sensitive set_value: %v (%q)", err, v.pw)
	}
	// The password never changes the revision (no length side channel)
	// and is not reported back.
	obs2, _ := s.Observe(agent.ObserveParams{Root: "pw"})
	if obs2.Rev != res.Rev || obs2.Tree.Value != "" {
		t.Fatalf("after set_value: %+v", obs2)
	}
	h.Click("pw")
	rev := h.Rev()
	h.Type("more")
	if h.Rev() != rev {
		t.Fatalf("typing in a secure field changed the revision")
	}
}

func TestPrivateScreenshot(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(20).Gap(20).
			Child(Div().ID("secret").Size(60).Background(RGB(0xff0000)).Private().Child(Text("x").TextColor(White))).
			Child(Div().ID("public").Size(60).Background(RGB(0x00ff00)))
	})
	th := LightTheme()
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })

	// The presented scene has one invisible placeholder over the element;
	// the redacted copy makes it opaque.
	h.do(func() {
		f := h.w.presented
		var ph []scene.Quad
		for _, q := range f.scene.Quads {
			if q.Redact {
				ph = append(ph, q)
			}
		}
		if len(ph) != 1 || ph[0].Fill.A != 0 || ph[0].Bounds != (scene.Rect{X: 20, Y: 20, W: 60, H: 60}) {
			t.Errorf("placeholders %+v", ph)
		}
		r := f.scene.Redacted()
		if r == f.scene || len(r.Quads) != len(f.scene.Quads) {
			t.Error("redacted scene not a copy")
		}
		for _, q := range r.Quads {
			if q.Redact && q.Fill.A != 1 {
				t.Errorf("redacted placeholder %+v", q)
			}
		}
	})

	at := func(png []byte, x, y int) [3]uint8 {
		img, err := decodePNG(png)
		if err != nil {
			t.Fatal(err)
		}
		c := img.RGBAAt(x, y)
		return [3]uint8{c.R, c.G, c.B}
	}
	shot := func(cp string) []byte {
		res, err := hello(t, h, cp).Screenshot(agent.ScreenshotParams{})
		if err != nil {
			if strings.Contains(err.Error(), ErrNoRenderer.Error()) {
				t.Skip(err)
			}
			t.Fatal(err)
		}
		return res.PNG
	}
	block := [3]uint8{uint8(th.Text.R*255 + 0.5), uint8(th.Text.G*255 + 0.5), uint8(th.Text.B*255 + 0.5)}
	read := shot(agent.CapRead)
	if got := at(read, 50, 50); got != block {
		t.Errorf("read session sees %v at the private element, want the block %v", got, block)
	}
	if got := at(read, 130, 50); got != [3]uint8{0, 255, 0} {
		t.Errorf("read session public element %v", got)
	}
	if got := at(shot(agent.CapSensitive), 50, 50); got != [3]uint8{255, 0, 0} {
		t.Errorf("sensitive session sees %v", got)
	}
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if c := img.RGBAAt(50, 50); c.R != 255 || c.G != 0 {
		t.Errorf("Headless.Screenshot is redacted: %v", c)
	}
}

func decodePNG(b []byte) (*image.RGBA, error) {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	return rgba, nil
}

func agentScreenshotImage(t *testing.T, c *agent.Client) *image.RGBA {
	t.Helper()
	shot, err := c.Screenshot(agent.ScreenshotParams{})
	if err != nil && strings.Contains(err.Error(), ErrNoRenderer.Error()) {
		t.Skip(err)
	}
	must(t, err)
	img, err := decodePNG(shot.PNG)
	must(t, err)
	return img
}

func TestPrivateExitGhostAgentScreenshot(t *testing.T) {
	show := true
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Row().Background(White)
		if show {
			root.Child(Div().ID("secret").Row().Size(40).Background(RGB(0xff0000)).Private().
				Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear).
				Child(Div().Width(20).Height(40).Background(RGB(0x00ff00))))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 80, ManualClock: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	low, high := hello(t, h, agent.CapRead), hello(t, h, agent.CapSensitive)
	update(h, v, func() { show = false })
	h.Advance(50 * time.Millisecond)
	h.do(func() {
		f := h.w.presented
		if f.private || len(f.exitGhosts()) != 1 || f.scene.Redacted() == f.scene {
			t.Errorf("want a redacted ghost and no live private nodes")
		}
	})
	t.Run("pixels", func(t *testing.T) {
		masked, visible := agentScreenshotImage(t, low), agentScreenshotImage(t, high)
		// The mask fades over white with the ghost and covers both colors.
		left, right := visible.RGBAAt(10, 20), visible.RGBAAt(30, 20)
		if left.G <= left.R || right.R <= right.G || masked.RGBAAt(10, 20) != masked.RGBAAt(30, 20) ||
			masked.RGBAAt(10, 20) == masked.RGBAAt(60, 20) {
			t.Fatalf("half-faded ghost: masked=%v/%v sensitive=%v/%v", masked.RGBAAt(10, 20), masked.RGBAAt(30, 20), left, right)
		}
	})
	h.Advance(100 * time.Millisecond)
	h.do(func() {
		if sc := h.w.presented.scene; sc.Redacted() != sc {
			t.Error("placeholder outlived its ghost")
		}
	})
}

// Motion keeps Private content redacted for Agents: the exit ghost of a
// removed Private element copies its placeholder, and a Private element
// gliding to a new parent (painted last) still gets one.
func TestPrivateUnderMotion(t *testing.T) {
	show, right := true, false
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Width(100)
		if show {
			col.Child(Div().ID("gone").Height(40).Background(red).Private().Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear))
		}
		card := Div().ID("card").Height(30).Background(blue).Private().AnimateLayoutAs("card").Transition(100 * time.Millisecond).Ease(Linear)
		l := Div().ID("l").Column().Width(100).Height(60)
		r := Div().ID("r").Column().Width(100).Height(60)
		if right {
			r.Child(card)
		} else {
			l.Child(card)
		}
		return Div().ID("root").Row().Child(col).Child(l).Child(r)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true})
	defer h.Close()
	placeholders := func() []scene.Rect {
		var out []scene.Rect
		h.do(func() {
			for _, q := range h.w.presented.scene.Quads {
				if q.Redact {
					out = append(out, q.Bounds)
				}
			}
		})
		return out
	}
	covers := func(rs []scene.Rect, c scene.Quad) bool {
		for _, r := range rs {
			if r.X <= c.Bounds.X && r.Y <= c.Bounds.Y && r.X+r.W >= c.Bounds.X+c.Bounds.W && r.Y+r.H >= c.Bounds.Y+c.Bounds.H {
				return true
			}
		}
		return false
	}
	update(h, v, func() { show, right = false, true })
	if !h.Animating() {
		t.Fatal("not animating")
	}
	h.Advance(50 * time.Millisecond)
	ph := placeholders()
	if g := quadOf(t, h, red); !covers(ph, g) {
		t.Errorf("exit ghost %+v not covered by placeholders %+v", g.Bounds, ph)
	}
	if c := quadOf(t, h, blue); !covers(ph, c) {
		t.Errorf("gliding card %+v not covered by placeholders %+v", c.Bounds, ph)
	}
}
