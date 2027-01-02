package text

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

// webRecorder is a provider that draws every request with fixed proportions
// and records it. Requests whose text is in status get that status instead;
// hook runs before every request with no lock held.
type webRecorder struct {
	mu     sync.Mutex
	reqs   []webglyph.Request
	status map[string]webglyph.Status
	hook   func(webglyph.Request)
}

func (p *webRecorder) Rasterize(req webglyph.Request) webglyph.Result {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	st, special := p.status[req.Text]
	hook := p.hook
	p.mu.Unlock()
	if hook != nil {
		hook(req)
	}
	em := req.Style.SizePx
	adv := em
	switch {
	case req.Text == " ":
		adv = em / 4
		if !special {
			st, special = webglyph.StatusNoInk, true
		}
	case req.ColorMode == webglyph.ColorModeColor:
		adv = em * 1.25
	}
	if special && st != webglyph.StatusReady {
		return webglyph.Result{Status: st, Advance: adv, Ascent: em * 0.875, Descent: em * 0.25,
			ClusterPrefixes: []float32{0, adv}, Color: req.ColorMode == webglyph.ColorModeColor}
	}
	w, h := max(int(em), 1), max(int(em), 1)
	var res webglyph.Result
	if req.ColorMode == webglyph.ColorModeColor {
		res = makeColorResult(w, h, [4]byte{9, 8, 7, 255}, 0, em*0.875, adv, len(req.ClusterStarts))
	} else {
		res = makeMonoResult(w, h, 0x80, 0, em*0.875, adv, len(req.ClusterStarts))
	}
	res.Ascent, res.Descent = em*0.875, em*0.25
	return res
}

// setStatus makes later requests for text return st.
func (p *webRecorder) setStatus(text string, st webglyph.Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == nil {
		p.status = map[string]webglyph.Status{}
	}
	p.status[text] = st
}

// take returns the requests since the last call.
func (p *webRecorder) take() []webglyph.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	reqs := p.reqs
	p.reqs = nil
	return reqs
}

// takeTexts is take returning the texts, each of which must be one cluster.
func (p *webRecorder) takeTexts(t *testing.T) []string {
	t.Helper()
	var texts []string
	for _, r := range p.take() {
		if !slices.Equal(r.ClusterStarts, []uint32{0}) {
			t.Errorf("request %q has clusters %v, want one", r.Text, r.ClusterStarts)
		}
		texts = append(texts, r.Text)
	}
	return texts
}

func newWebFS(tb testing.TB) (*FontSystem, *webRecorder) {
	tb.Helper()
	fs, p := newGoFS(tb), &webRecorder{}
	tb.Cleanup(fs.Close)
	fs.SetWebGlyphProvider(p)
	return fs, p
}

// flatSpaceProvider is a webRecorder whose space has an advance but no
// metrics, as browsers may report for a glyph without ink, and whose color
// glyphs are taller than the monochrome ones.
type flatSpaceProvider struct{ webRecorder }

func (p *flatSpaceProvider) Rasterize(req webglyph.Request) webglyph.Result {
	res := p.webRecorder.Rasterize(req)
	em := req.Style.SizePx
	switch {
	case req.Text == " ":
		return webglyph.Result{Status: webglyph.StatusNoInk, Advance: em, ClusterPrefixes: []float32{0, em}}
	case req.ColorMode == webglyph.ColorModeColor:
		res.Ascent, res.Descent = em, em*0.5
	}
	return res
}

// newFontlessFS returns a font system without any font, as a js build with
// the ambi_web_no_gofont tag has it.
func newFontlessFS(tb testing.TB) *FontSystem {
	tb.Helper()
	fs := newGoFS(tb)
	tb.Cleanup(fs.Close)
	fs.goSans, fs.goSansI, fs.goMono, fs.goMonoI = nil, nil, nil, nil
	fs.sfntFaceCount = 0
	clear(fs.chains)
	return fs
}

// tallSpaceProvider is a webRecorder whose space is much taller than its
// other glyphs and than a font of the same size.
type tallSpaceProvider struct{ webRecorder }

func (p *tallSpaceProvider) Rasterize(req webglyph.Request) webglyph.Result {
	res := p.webRecorder.Rasterize(req)
	if req.Text == " " {
		res.Ascent, res.Descent = req.Style.SizePx*1.75, req.Style.SizePx*0.375
	}
	return res
}

// within fails the test when f does not return: a retry loop that never ends.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s does not return", what)
	}
}

func isWebFace(fs *FontSystem, id uint32) bool {
	if id == 0 || fs == nil {
		return false
	}
	spec := fs.rasterSpecs.get(id)
	return spec != nil && (spec.web != nil || spec.webEvicted)
}

func TestShapeStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit sizes")
	}
	if got := unsafe.Sizeof(sglyph{}); got != 56 {
		t.Errorf("sizeof(sglyph) = %d, want 56", got)
	}
}

func TestWebShapeClassify(t *testing.T) {
	for _, tc := range []struct {
		g    string
		want webClass
	}{
		{"中", webMono}, {"の", webMono}, {"カ", webMono}, {"한", webMono}, {"ㄅ", webMono},
		{"か\u3099", webMono}, {"葛\U000E0100", webMono}, {"《", webMono}, {"。", webMono}, {"Ａ", webMono},
		{"😀", webColor}, {"👍🏽", webColor}, {"👨‍👩‍👧‍👦", webColor}, {"🇨🇳", webColor}, {"❤️‍🔥", webColor},
		{"©", webMono}, {"©\uFE0E", webMono}, {"©\uFE0F", webColor}, {"™\uFE0F", webColor}, {"☺\uFE0F", webColor},
		{"😀\uFE0E", webMono}, {"⌚", webColor}, {"⌚\uFE0E", webMono}, {"☺", webMono},
		{"1\uFE0F\u20E3", webColor}, {"#\u20E3", webColor}, {"1", webNeutral}, {"…", webNeutral}, {" ", webNeutral},
		{"a", webNone}, {"é", webNone}, {"Ж", webNone}, {"ب", webNone}, {"क्षि", webNone}, {"ไ", webNone},
		{"،", webNone}, {"ـ", webNone}, {"।", webNone},
		{"中\u0651", webMono}, {"ا\u3099", webNone}, {"\u2060\u3099", webMono},
		// Marks of complex scripts keep emoji from the provider too.
		{"😀\u093E", webNone}, {"1\u20E3\u093E", webNone}, {"©\u093E", webNone}, {"😀\u3099", webColor},
		{"\uFD3E", webNone}, {"\uFD3F", webNone},
		// Supplementary characters with text presentation by default.
		{"🌡", webMono}, {"🌡\uFE0F", webColor}, {"🌡\uFE0E", webMono}, {"🕵", webMono}, {"🕵🏽", webColor},
		{"🕵\u200D♂", webColor}, {"👁\u200D🗨", webColor}, {"🏳\uFE0F\u200D🌈", webColor}, {"🏴", webColor},
		{"🀄", webColor}, {"🈁", webColor}, {"🏽", webColor}, {"🇨", webColor}, {"🫩", webColor},
	} {
		if got := classifyWeb([]rune(tc.g)); got != tc.want {
			t.Errorf("classifyWeb(%+q) = %d, want %d", tc.g, got, tc.want)
		}
	}
}

// Every grapheme of CJK text and emoji is one request with one cluster, and
// one glyph at the sum of the advances before it.
func TestWebShapeVectors(t *testing.T) {
	st := Style{Size: 16, Lang: "zh-CN"}
	for _, tc := range []struct {
		s     string
		want  []string // distinct requests in order; none: the Go font has it
		color bool
	}{
		{"你好世界", []string{"你", "好", "世", "界"}, false},
		{"好好好", []string{"好"}, false},
		{"《中文》", []string{"《", "中", "文", "》"}, false},
		{"かな", []string{"か", "な"}, false},
		{"한국어", []string{"한", "국", "어"}, false},
		{"ㄅㄆ", []string{"ㄅ", "ㄆ"}, false},
		{"葛\U000E0100", []string{"葛\U000E0100"}, false},
		{"😀👍🏽👨‍👩‍👧‍👦🇨🇳", []string{"😀", "👍🏽", "👨‍👩‍👧‍👦", "🇨🇳"}, true},
		{"1️⃣2️⃣3️⃣", []string{"1️⃣", "2️⃣", "3️⃣"}, true},
		{"©️™️☺️", []string{"©️", "™️", "☺️"}, true},
		{"☺︎", nil, false},
		{"🌡", []string{"🌡"}, false},
		{"🌡️", []string{"🌡️"}, true},
	} {
		fs, p := newWebFS(t)
		para := fs.Layout(tc.s, st, LayoutOptions{})
		reqs := p.take()
		var got []string
		for _, r := range reqs {
			got = append(got, r.Text)
			if !slices.Equal(r.ClusterStarts, []uint32{0}) || (r.ColorMode == webglyph.ColorModeColor) != tc.color || r.RightToLeft {
				t.Errorf("%q: request %+v", tc.s, r)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: requests %q, want %q", tc.s, got, tc.want)
		}
		if len(para.Lines) != 1 {
			t.Fatalf("%q: %d lines", tc.s, len(para.Lines))
		}
		l, x := &para.Lines[0], float32(0)
		for _, g := range l.Glyphs {
			if web := isWebFace(fs, g.Face); web != (tc.want != nil) || !web && g.Face != fs.goSans[0].id {
				t.Errorf("%q: face %d, from the provider %v", tc.s, g.Face, web)
			}
			if fs.IsColorFace(g.Face) != tc.color || g.ID == 0 || g.X != x {
				t.Errorf("%q: glyph %+v at %v", tc.s, g, x)
			}
			x += g.Advance
		}
		if l.Width != x || x == 0 {
			t.Errorf("%q: width %v, want %v", tc.s, l.Width, x)
		}
	}
}

// Text the fonts cover stays with them, except for emoji with U+FE0F, and
// scripts that join or reorder never reach the provider.
func TestWebShapeRouting(t *testing.T) {
	st := Style{Size: 16}
	for _, tc := range []struct {
		s    string
		want []string
	}{
		{"Hello, world… 123 ©™", nil},
		{"Привет Ελλάδα", nil},
		{"السلام عليكم، ١٢٣", nil},
		{"हिन्दी क्षत्रिय।", nil},
		{"ภาษาไทย", nil},
		{"שלום", nil},
		{"\u2A0B\u2A0C", nil}, // neutral, not covered, no CJK nearby
		{"中\u2A0B", []string{"中", "\u2A0B"}},
		{"\u2A0B中", []string{"\u2A0B", "中"}},
		{"か\u3099\u2A0B", []string{"か\u3099", "\u2A0B"}},
		{"中ا\u2A0B", []string{"中"}},
		{"中\n\u2A0B", []string{"中"}},
		{"a中b", []string{"中"}},
		{"中, 1文", []string{"中", "文"}},
		{"© ©️", []string{"©️"}},
		{"™️™", []string{"™️"}},
		{"😀\u093E", nil},
		{"1\u20E3\u093E", nil},
		{"\uFD3E\uFD3F", nil},
		{"中\uFD3E\uFD3F", []string{"中"}}, // the parentheses do not follow it
	} {
		fs, p := newWebFS(t)
		para := fs.Layout(tc.s, st, LayoutOptions{})
		if got := p.takeTexts(t); !slices.Equal(got, tc.want) {
			t.Errorf("%q: requests %q, want %q", tc.s, got, tc.want)
		}
		if len(para.Lines) == 0 {
			t.Errorf("%q: no lines", tc.s)
		}
	}
}

func TestWebShapeRequestStyle(t *testing.T) {
	fs, p := newWebFS(t)
	st := Style{Size: 20, Scale: 2, Weight: WeightBold, Italic: true, Lang: "ja", Family: "Noto Sans\nsans-serif"}
	fs.LayoutRuns("中中", []Run{{End: 3, Size: 30, Weight: WeightRegular, Lang: "zh-TW"}, {End: 6}}, st, LayoutOptions{})
	reqs := p.take()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want one for each style", len(reqs))
	}
	a, b := reqs[0].Style, reqs[1].Style
	if a.SizePx != 30 || a.Weight != 400 || !a.Italic || a.DPR != 2 || !strings.HasPrefix(a.Lang, "zh") {
		t.Errorf("run style %+v", a)
	}
	if b.SizePx != 20 || b.Weight != 700 || !b.Italic || b.DPR != 2 || b.Lang != "ja" || !slices.Equal(b.FontStack, []string{"noto sans", "sans-serif"}) {
		t.Errorf("base style %+v", b)
	}
}

// Wrapping, word breaking and the ellipsis cut at grapheme boundaries at any
// width without asking the provider again.
func TestWebShapeWidths(t *testing.T) {
	st := Style{Size: 16}
	for _, s := range []string{"《中文》", "世界……", "哈！！！！！！", "1️⃣2️⃣3️⃣", "你好，世界！", "👨‍👩‍👧‍👦👍🏽a中"} {
		fs, p := newWebFS(t)
		full := fs.Layout(s, st, LayoutOptions{})
		p.takeTexts(t)
		starts := map[int]bool{len(s): true}
		for _, g := range full.Lines[0].Glyphs {
			starts[g.Cluster] = true
		}
		for w := float32(1); w <= full.Width+2; w += 3.25 {
			broken := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Wrap: true, BreakWords: true})
			end := 0
			for i := range broken.Lines {
				l := &broken.Lines[i]
				if l.Start != end || !starts[l.End] {
					t.Errorf("%q at %v: line [%d, %d) after %d", s, w, l.Start, l.End, end)
				}
				if !Fits(l, w) && len(l.Glyphs) > 1 {
					t.Errorf("%q at %v: line %q with %d glyphs does not fit", s, w, s[l.Start:l.End], len(l.Glyphs))
				}
				end = l.End
			}
			if end != len(s) {
				t.Errorf("%q at %v: lines end at %d", s, w, end)
			}
			whole := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Wrap: true})
			if len(whole.Lines) > len(broken.Lines) {
				t.Errorf("%q at %v: %d lines without BreakWords, %d with it", s, w, len(whole.Lines), len(broken.Lines))
			}
			cut := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Ellipsis: true})
			if l := &cut.Lines[0]; !Fits(l, w) || !starts[l.End] || cut.Truncated != (full.Width > w) {
				t.Errorf("%q at %v: ellipsis line [%d, %d) width %v, truncated %v", s, w, l.Start, l.End, l.Width, cut.Truncated)
			}
		}
		if n := len(p.take()); n != 0 {
			t.Errorf("%q: %d requests while changing the width", s, n)
		}
	}
}

// Typing asks only for graphemes not seen before.
func TestWebShapeTyping(t *testing.T) {
	fs, p := newWebFS(t)
	s, seen := "", map[string]bool{}
	b := fs.NewBlocks("", nil, Style{Size: 16}, LayoutOptions{MaxWidth: 60})
	for _, r := range "今天天气很好，今天很好！" {
		n := len(s)
		s += string(r)
		b.Update(s, nil, n, n, len(s))
		var want []string
		if !seen[string(r)] {
			want = []string{string(r)}
		}
		seen[string(r)] = true
		if got := p.takeTexts(t); !slices.Equal(got, want) {
			t.Errorf("typing %q: requests %q, want %q", string(r), got, want)
		}
	}
	for w := float32(20); w < 300; w += 7 {
		b.SetOptions(LayoutOptions{MaxWidth: w, BreakWords: true})
	}
	if n := len(p.take()); n != 0 {
		t.Errorf("%d requests while resizing", n)
	}
}

func TestWebShapeCaretRoundTrip(t *testing.T) {
	fs, _ := newWebFS(t)
	for _, s := range []string{"《中文》", "👨‍👩‍👧‍👦a😀", "1️⃣中", "א😀（中）ב", "עברית😀"} {
		p := fs.Layout(s, Style{Size: 16}, LayoutOptions{})
		l := &p.Lines[0]
		for _, g := range l.Glyphs {
			// Two offsets share the edge between opposite directions.
			edge, x := g.X, g.X+g.Advance/4
			if g.rtl {
				edge, x = g.X+g.Advance, g.X+g.Advance*3/4
			}
			if i, a := l.IndexAtX(x); l.CaretXAffinity(i, a) != edge {
				t.Errorf("%q: glyph %d starts at %v, but the caret nearest to %v is %d, %v at %v",
					s, g.Cluster, edge, x, i, a, l.CaretXAffinity(i, a))
			}
			for c := g.Cluster + 1; c < len(s) && !utf8.RuneStart(s[c]); c++ {
				if l.CaretX(c) != l.CaretX(g.Cluster) {
					t.Errorf("%q: caret inside the cluster at %d", s, c)
				}
			}
		}
	}
}

// Graphemes in right-to-left text are asked for with their direction (for
// mirrored brackets) and placed from the right.
func TestWebShapeRightToLeft(t *testing.T) {
	fs, p := newWebFS(t)
	s := "א😀（中）ב"
	para := fs.Layout(s, Style{Size: 16}, LayoutOptions{})
	dirs := map[string]bool{}
	for _, r := range p.take() {
		dirs[r.Text] = r.RightToLeft
	}
	if want := map[string]bool{"😀": true, "（": true, "中": false, "）": true}; fmt.Sprint(dirs) != fmt.Sprint(want) {
		t.Errorf("directions %v, want %v", dirs, want)
	}
	l := &para.Lines[0]
	if !l.RightToLeft {
		t.Error("the line is not right to left")
	}
	x := map[int]float32{}
	for _, g := range l.Glyphs {
		x[g.Cluster] = g.X
	}
	order := []int{0, strings.Index(s, "😀"), strings.Index(s, "（"), strings.Index(s, "中"), strings.Index(s, "）"), strings.Index(s, "ב")}
	for i := 1; i < len(order); i++ {
		if x[order[i]] >= x[order[i-1]] {
			t.Errorf("glyph at byte %d is not left of the one at %d", order[i], order[i-1])
		}
	}
}

func TestWebShapePads(t *testing.T) {
	fs, _ := newWebFS(t)
	s, st := "中文字", Style{Size: 16}
	plain := fs.LayoutRuns(s, []Run{{End: 3}, {End: 6}, {End: 9}}, st, LayoutOptions{})
	padded := fs.LayoutRuns(s, []Run{{End: 3}, {End: 6, PadStart: 5, PadEnd: 7}, {End: 9}}, st, LayoutOptions{})
	for i, want := range []float32{0, 5, 12} {
		if d := padded.Lines[0].Glyphs[i].X - plain.Lines[0].Glyphs[i].X; d != want {
			t.Errorf("glyph %d moved by %v, want %v", i, d, want)
		}
	}
	if d := padded.Lines[0].Width - plain.Lines[0].Width; d != 12 {
		t.Errorf("width grew by %v, want 12", d)
	}
}

func TestWebShapeLineBox(t *testing.T) {
	fs, _ := newWebFS(t)
	l := &fs.Layout("中a", Style{Size: 64}, LayoutOptions{}).Lines[0]
	if l.Ascent < 56 || l.Descent < 16 {
		t.Errorf("ascent %v and descent %v, want at least the 56 and 16 of the provider", l.Ascent, l.Descent)
	}
	if l.InkLeft > -0.5 || l.InkRight < 64 {
		t.Errorf("ink [%v, %v)", l.InkLeft, l.InkRight)
	}
}

// The bitmap of a fixed-bitmap web glyph stays inside the ink of its line at
// every fractional origin after SnapGlyphWholeX (±0.5 px) alignment, and color
// web glyphs stay within line ink bounds across quantized size scaling and
// non-zero bearings too.
func TestWebShapeInkCoversBitmap(t *testing.T) {
	fs, _ := newWebFS(t)
	// Mono web glyph alone must have symmetric ±0.5 px ink padding (no -1 px bias).
	monoLine := &fs.Layout("中", Style{Size: 16}, LayoutOptions{}).Lines[0]
	if monoLine.InkLeft != -0.5 || monoLine.InkRight != 16.5 {
		t.Fatalf("mono web glyph ink = [%v, %v), want [-0.5, 16.5)", monoLine.InkLeft, monoLine.InkRight)
	}

	p := fs.Layout("a中😀", Style{Size: 15.3}, LayoutOptions{})
	l := &p.Lines[0]
	for _, g := range l.Glyphs[1:] {
		if fs.IsColorFace(g.Face) {
			cg, ok := fs.ColorGlyph(g.Face, g.ID, g.Size)
			if !ok {
				t.Fatalf("no color glyph for %+v", g)
			}
			for origin := float32(0); origin < 1; origin += 0.0625 {
				left, right := origin+g.X+cg.X, origin+g.X+cg.X+cg.W
				if left < origin+l.InkLeft || right > origin+l.InkRight {
					t.Errorf("color glyph at %v: bounds [%v, %v) outside ink [%v, %v)", origin, left, right, origin+l.InkLeft, origin+l.InkRight)
				}
			}
			continue
		}
		x0, _, x1, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
		if !ok {
			t.Fatalf("no ink bounds for %+v", g)
		}
		for origin := float32(0); origin < 1; origin += 0.0625 {
			snapped := scene.SnapGlyphWholeX(origin + g.X)
			left, right := snapped+float32(x0), snapped+float32(x1)
			if left < origin+l.InkLeft || right > origin+l.InkRight {
				t.Errorf("mono glyph at %v: bitmap [%v, %v) outside ink [%v, %v)", origin, left, right, origin+l.InkLeft, origin+l.InkRight)
			}
		}
	}

	t.Run("color_scaled_sizes_and_nonzero_bearing", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			text     string
			size     float32
			bearingX float32
			width    int
		}{
			{name: "size_128_9_upscale", text: "😀", size: 128.9, bearingX: 0, width: 128},
			{name: "size_129_1_downscale", text: "😀", size: 129.1, bearingX: 0, width: 130},
			{name: "nonzero_pos_bearing_upscale", text: "🚀", size: 10.1, bearingX: 100, width: 10},
			{name: "nonzero_neg_bearing_upscale", text: "🚀", size: 10.1, bearingX: -100, width: 10},
			{name: "nonzero_pos_bearing_large_upscale", text: "🚀", size: 128.9, bearingX: 80, width: 128},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfs := newGoFS(t)
				defer cfs.Close()
				cfs.SetWebGlyphProvider(&fakeWebGlyphProvider{
					fn: func(req webglyph.Request) webglyph.Result {
						em := req.Style.SizePx
						res := makeColorResult(tc.width, max(int(em), 1), [4]byte{1, 2, 3, 255}, tc.bearingX, em*0.875, em*1.25, len(req.ClusterStarts))
						res.Ascent, res.Descent = em*0.875, em*0.25
						return res
					},
				})
				cp := cfs.Layout(tc.text, Style{Size: tc.size}, LayoutOptions{})
				if len(cp.Lines) != 1 || len(cp.Lines[0].Glyphs) != 1 {
					t.Fatalf("layout %q at %v produced unexpected lines: %+v", tc.text, tc.size, cp.Lines)
				}
				cl := &cp.Lines[0]
				g := cl.Glyphs[0]
				cg, ok := cfs.ColorGlyph(g.Face, g.ID, g.Size)
				if !ok {
					t.Fatalf("ColorGlyph failed for %+v", g)
				}
				if !Fits(cl, cp.Width) {
					t.Fatalf("Fits(line, para.Width=%v) = false (line width=%v ink=[%v, %v))", cp.Width, cl.Width, cl.InkLeft, cl.InkRight)
				}
				for origin := float32(0); origin < 1; origin += 0.0625 {
					left, right := origin+g.X+cg.X, origin+g.X+cg.X+cg.W
					if left < origin+cl.InkLeft || right > origin+cl.InkRight {
						t.Errorf("origin %v: color glyph [%v, %v) outside line ink [%v, %v)", origin, left, right, origin+cl.InkLeft, origin+cl.InkRight)
					}
				}
				// Verify upscaled cases actually expand past unscaled bitmap bounds.
				unscaledRight := g.X + float32(int(tc.bearingX)+tc.width) + 0.5
				if cg.X+cg.W > float32(int(tc.bearingX)+tc.width)+0.5 && cl.InkRight <= unscaledRight {
					t.Errorf("upscaled InkRight=%v did not expand past unscaled bound %v (cg=[%v, %v))", cl.InkRight, unscaledRight, cg.X, cg.X+cg.W)
				}
			})
		}
	})

	t.Run("color_invalid_scale_keeps_no_ink", func(t *testing.T) {
		w := &webPlan{
			styles: []styleInfo{{size: 16}},
			reqs: []webglyph.Request{{
				Style:     webglyph.Style{SizePx: 0},
				ColorMode: webglyph.ColorModeColor,
			}},
			out: []webOutcome{{
				status: webglyph.StatusReady,
				face:   1,
				gid:    1,
				adv:    16,
				asc:    12,
				dsc:    4,
				x0:     0,
				width:  16,
			}},
		}
		g := w.glyph(run{web: 1, style: 0}, 0, false)
		if g.inkR != noInk {
			t.Fatalf("invalid scaledColorRect left inkR=%d, want noInk (%d)", g.inkR, noInk)
		}
	})
}

func TestWebShapeNoInk(t *testing.T) {
	fs, p := newWebFS(t)
	p.setStatus("中", webglyph.StatusNoInk)
	g := fs.Layout("中文", Style{Size: 16}, LayoutOptions{}).Lines[0].Glyphs
	if len(g) != 2 || g[0].Face != 0 || g[0].ID != 0 || g[0].Advance != 16 || g[1].X != 16 || g[1].Face == 0 {
		t.Errorf("glyphs %+v", g)
	}
}

func TestWebShapeFailureFallsBack(t *testing.T) {
	for _, st := range []webglyph.Status{webglyph.StatusTooLarge, webglyph.StatusRejected} {
		fs, p := newWebFS(t)
		p.setStatus("中", st)
		p.setStatus("©️", st)
		g := fs.Layout("中文©️", Style{Size: 16}, LayoutOptions{}).Lines[0].Glyphs
		regular := fs.goSans[0].id
		if len(g) < 3 || g[0].Face != regular || g[0].ID != 0 || !isWebFace(fs, g[1].Face) || g[2].Face != regular || g[2].ID == 0 {
			t.Errorf("status %v: glyphs %+v", st, g)
		}

		// Without a font there is nothing to fall back to.
		bare := newFontlessFS(t)
		bare.SetWebGlyphProvider(p)
		if got := bare.Layout("中文", Style{Size: 16}, LayoutOptions{}); len(got.Lines) != 0 {
			t.Errorf("status %v without fonts: lines %+v", st, got.Lines)
		}
	}
}

// A pending glyph leaves nothing in the caches, so the next call finds it
// ready.
func TestWebShapePending(t *testing.T) {
	fs, p := newWebFS(t)
	p.setStatus("文", webglyph.StatusPending)
	st := Style{Size: 16}
	within(t, "Layout", func() {
		if got := fs.Layout("中文文", st, LayoutOptions{}); len(got.Lines) != 0 {
			t.Errorf("pending: lines %+v", got.Lines)
		}
	})
	if got := p.takeTexts(t); !slices.Equal(got, []string{"中", "文"}) {
		t.Errorf("requests %q", got)
	}
	if fs.shapes.len() != 0 || fs.layouts.len() != 0 || len(fs.webGlyph.negCache) != 0 || len(fs.webGlyph.selection) != 1 {
		t.Errorf("caches: %d shapes, %d layouts, %d negative, %d resolved", fs.shapes.len(), fs.layouts.len(), len(fs.webGlyph.negCache), len(fs.webGlyph.selection))
	}
	p.setStatus("文", webglyph.StatusReady)
	if got := fs.Layout("中文", st, LayoutOptions{}); len(got.Lines) != 1 || len(got.Lines[0].Glyphs) != 2 {
		t.Errorf("ready: lines %+v", got.Lines)
	}
	if got := p.takeTexts(t); !slices.Equal(got, []string{"文"}) {
		t.Errorf("requests %q, want only the pending one", got)
	}
}

// A provider that replaces itself on every call gives every call up once
// instead of retrying forever.
func TestWebShapeReentrantProvider(t *testing.T) {
	st, opt := Style{Size: 16}, LayoutOptions{MaxWidth: 20, Ellipsis: true}
	calls := 0
	swap := func(fs *FontSystem) *webRecorder {
		calls = 0
		p := &webRecorder{}
		var hook func(webglyph.Request)
		hook = func(webglyph.Request) {
			calls++
			fs.SetWebGlyphProvider(&webRecorder{hook: hook})
		}
		p.hook = hook
		fs.SetWebGlyphProvider(p)
		return p
	}
	t.Run("Layout", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		p := swap(fs)
		within(t, "Layout", func() {
			if got := fs.Layout("中文字", st, opt); len(got.Lines) != 0 {
				t.Errorf("lines %+v", got.Lines)
			}
		})
		if got := p.takeTexts(t); !slices.Equal(got, []string{"中"}) || calls != 1 {
			t.Errorf("requests %q of %d, want to stop after the change", got, calls)
		}
	})
	t.Run("Ellipsis", func(t *testing.T) {
		fs, ellipses := newFontlessFS(t), 0
		p := &webRecorder{}
		p.hook = func(r webglyph.Request) {
			if r.Text == ellipsisText {
				ellipses++
				fs.SetWebGlyphProvider(&webRecorder{hook: p.hook})
			}
		}
		fs.SetWebGlyphProvider(p)
		within(t, "Layout", func() {
			if got := fs.Layout("中文字", st, opt); len(got.Lines) != 0 {
				t.Errorf("lines %+v", got.Lines)
			}
		})
		// A retry would only end with the quota of epochs.
		if fs.layouts.len() != 0 || ellipses != 1 {
			t.Errorf("%d layouts cached, %d requests for the ellipsis", fs.layouts.len(), ellipses)
		}
	})
	t.Run("Blocks", func(t *testing.T) {
		fs := newGoFS(t)
		defer fs.Close()
		swap(fs)
		s := "中文\n字\nabc"
		within(t, "NewBlocks", func() {
			b := fs.NewBlocks(s, nil, st, LayoutOptions{MaxWidth: 20})
			if b.Text() != s || b.Paragraphs() != 3 || calls != 1 {
				t.Errorf("text %q in %d paragraphs after %d requests", b.Text(), b.Paragraphs(), calls)
			}
			b.Update(s+"天", nil, len(s), len(s), len(s)+3)
			if b.Text() != s+"天" {
				t.Errorf("text %q after an update", b.Text())
			}
		})
	})
	t.Run("Metrics", func(t *testing.T) {
		fs := newFontlessFS(t)
		swap(fs)
		within(t, "Metrics", func() {
			if m := fs.Metrics(st); m != (Metrics{}) {
				t.Errorf("metrics %+v", m)
			}
		})
	})
	t.Run("Close", func(t *testing.T) {
		for _, blocks := range []bool{false, true} {
			fs, p := newWebFS(t)
			p.hook = func(webglyph.Request) { fs.Close() }
			within(t, "shaping", func() {
				if !blocks {
					if got := fs.Layout("中", st, opt); len(got.Lines) != 0 {
						t.Errorf("lines %+v", got.Lines)
					}
				} else if b := fs.NewBlocks("a\n中", nil, st, opt); b.Paragraphs() != 1 || b.Text() != "" {
					t.Errorf("text %q in %d paragraphs", b.Text(), b.Paragraphs())
				}
			})
		}
	})
}

// The provider may use the font system: no lock is held during its calls.
func TestWebShapeProviderCallsBack(t *testing.T) {
	fs, p := newWebFS(t)
	p.hook = func(r webglyph.Request) {
		if r.Text == "中" {
			fs.Layout("other 文", Style{Size: 16}, LayoutOptions{})
			fs.Metrics(Style{Size: 16})
		}
	}
	within(t, "Layout", func() {
		if got := fs.Layout("א中文 x", Style{Size: 16}, LayoutOptions{}); len(got.Lines) != 1 || got.Lines[0].End != len("א中文 x") {
			t.Errorf("lines %+v", got.Lines)
		}
	})
}

// Text that cannot be shaped stays in Blocks, with carets and lines at its
// offsets, and is laid out by the next change once it can be.
func TestWebShapeBlocksKeepText(t *testing.T) {
	st, opt := Style{Size: 16}, LayoutOptions{MaxWidth: 100}
	const s = "ab\n中文\r\ncd"
	change := map[string]func(b *Blocks){
		"Update":     func(b *Blocks) { b.Update(s, nil, 0, 0, 0) },
		"SetOptions": func(b *Blocks) { b.SetOptions(opt) },
		"SetStyle":   func(b *Blocks) { b.SetStyle(st) },
		"Reset":      func(b *Blocks) { b.Reset(s, nil, st, opt) },
	}
	for name, apply := range change {
		for _, status := range []webglyph.Status{webglyph.StatusPending, webglyph.StatusReady} {
			fs, p := newWebFS(t)
			p.setStatus("文", webglyph.StatusPending)
			b := fs.NewBlocks(s, nil, st, opt)
			checkKeptBlocks(t, b, s)
			checkKeptBlocks(t, b.Clone(), s)
			if span, _, _, ok := b.ExtractEditSpan(4, 4); !ok || !strings.Contains(span.Text(), "中文") || !span.unshaped {
				t.Errorf("%s: the edit span lost the text", name)
			}

			p.setStatus("文", status)
			within(t, name, func() { apply(b) })
			if status == webglyph.StatusPending {
				checkKeptBlocks(t, b, s)
				continue
			}
			want := fs.NewBlocks(s, nil, st, opt)
			if b.unshaped || b.Text() != s || b.Width() != want.Width() || b.Height() != want.Height() || b.LineCount() != want.LineCount() {
				t.Errorf("%s: retried blocks differ from new ones", name)
			}
			if p1, _, _ := b.Paragraph(1); len(p1.Lines[0].Glyphs) != 2 {
				t.Errorf("%s: glyphs %+v", name, p1.Lines[0].Glyphs)
			}
		}
	}

	// An edit that brings in a pending glyph keeps the edited text.
	fs, p := newWebFS(t)
	p.setStatus("文", webglyph.StatusPending)
	b := fs.NewBlocks("ab\n中\ncd", nil, st, opt)
	if b.unshaped {
		t.Fatal("unshaped before the edit")
	}
	b.Update("ab\n中文\ncd", nil, 6, 6, 9)
	checkKeptBlocks(t, b, "ab\n中文\ncd")

	// Kept lines have the box of the base style, whatever the size of their
	// runs, and the offsets of the shaped ones.
	fs, p = newWebFS(t)
	p.setStatus("文", webglyph.StatusPending)
	runs := []Run{{End: 3}, {End: 9, Size: 32}, {End: len(s)}}
	b = fs.NewBlocks(s, runs, st, opt)
	checkKeptBlocks(t, b, s)
	p.setStatus("文", webglyph.StatusReady)
	want := fs.NewBlocks(s, runs, st, opt)
	compareBlockLines(t, "kept runs", b, want, false)
	if want.unshaped || want.Height() <= b.Height() {
		t.Errorf("height %v of shaped runs, unshaped %v; want more than the %v of kept ones", want.Height(), want.unshaped, b.Height())
	}

	// A span of shaped paragraphs is updated one by one, even when others
	// outside it are not shaped.
	fs, p = newWebFS(t)
	p.setStatus("文", webglyph.StatusPending)
	b = fs.NewBlocks("ab\ncd\n中文", nil, st, opt)
	span, head, tail, ok := b.ExtractEditSpan(0, 4)
	if !ok || !b.unshaped || span.unshaped || span.Text() != "ab\ncd\n" || head != 0 || tail != 1 {
		t.Fatalf("span %+v of unshaped %v, %d paragraphs before and %d after", span, b.unshaped, head, tail)
	}
	kept := span.paras[1].sh
	span.Update("xab\ncd\n", nil, 0, 0, 1)
	if span.reshaped != 1 || span.paras[1].sh != kept || span.Text() != "xab\ncd\n" {
		t.Errorf("the update of span %q shaped %d paragraphs, want 1", span.Text(), span.reshaped)
	}
}

// Paragraphs that cannot be shaped have the lines, offsets and, with a font,
// the line boxes they get once they can be.
func TestWebShapeBlocksKeepLines(t *testing.T) {
	for _, s := range []string{
		"文", "文\n中文\r\n文", "ab\n中文\r\ncd", "文\n\n文\n",
		"文\v中\f字\u2028天\r\n文", "文\v", "\v\f文\u2028\n", "ab\v文\f\ncd\vef",
		"文\u2029中\u0085文\x1c文", "א文\vב\n文א\f", "文。\vא",
	} {
		for _, rtl := range []bool{false, true} {
			for _, lh := range []float32{0, 30} {
				st, opt := Style{Size: 16, FallbackRightToLeft: rtl}, LayoutOptions{LineHeight: lh}
				name := fmt.Sprintf("%q, right to left %v, line height %v", s, rtl, lh)
				ready, _ := newWebFS(t)
				want := ready.NewBlocks(s, nil, st, opt)
				fs, p := newWebFS(t)
				p.setStatus("文", webglyph.StatusPending)
				b := fs.NewBlocks(s, nil, st, opt)
				if want.unshaped || !b.unshaped {
					t.Fatalf("%s: unshaped %v, want %v", name, b.unshaped, want.unshaped)
				}
				compareBlockLines(t, name, b, want, true)
				p.setStatus("文", webglyph.StatusReady)
				b.SetOptions(opt)
				if b.unshaped || b.Width() != want.Width() {
					t.Errorf("%s: width %v after a retry, want %v", name, b.Width(), want.Width())
				}
				compareBlockLines(t, name+", retried", b, want, true)
			}
		}
	}
}

// Without a font the line boxes of kept paragraphs are estimates.
func TestWebShapeBlocksKeepLinesFontless(t *testing.T) {
	for _, tc := range []struct {
		size, lh, height float32
	}{{16, 0, 16}, {16, 30, 30}, {0.25, 0, 1}, {0, 0, 1}} {
		const s = "文\v中\r\n文\n\n中文\f"
		st, opt := Style{Size: tc.size}, LayoutOptions{LineHeight: tc.lh}
		name := fmt.Sprintf("size %v, line height %v", tc.size, tc.lh)
		fs, p := newFontlessFS(t), &webRecorder{}
		p.setStatus("文", webglyph.StatusPending)
		p.setStatus(" ", webglyph.StatusPending)
		fs.SetWebGlyphProvider(p)
		b := fs.NewBlocks(s, nil, st, opt)
		if !b.unshaped || b.LineCount() != 5 || b.Height() != 5*tc.height || b.LineHeight() != tc.height || b.Baseline() != 0.8*tc.height {
			t.Errorf("%s: unshaped %v, %d lines, height %v, line height %v, baseline %v",
				name, b.unshaped, b.LineCount(), b.Height(), b.LineHeight(), b.Baseline())
		}
		gofont, _ := newWebFS(t)
		compareBlockLines(t, name, b, gofont.NewBlocks(s, nil, Style{Size: 16}, opt), false)

		p.take()
		fs.mu.Lock()
		b.keepLocked(&block{}, s)
		fs.mu.Unlock()
		if got := p.takeTexts(t); len(got) != 0 {
			t.Errorf("%s: requests %q for a kept paragraph", name, got)
		}
	}
}

// compareBlockLines checks that b has the lines of want at the same offsets,
// and with boxes that they are equally tall, and that hit tests and vertical
// moves reach them.
func compareBlockLines(t *testing.T, name string, b, want *Blocks, boxes bool) {
	t.Helper()
	if b.Text() != want.Text() || b.Paragraphs() != want.Paragraphs() || b.LineCount() != want.LineCount() || !(b.Height() > 0) {
		t.Fatalf("%s: text %q, %d paragraphs, %d lines, height %v; want %q, %d, %d", name,
			b.Text(), b.Paragraphs(), b.LineCount(), b.Height(), want.Text(), want.Paragraphs(), want.LineCount())
	}
	if boxes && (b.Height() != want.Height() || b.LineHeight() != want.LineHeight() || b.Baseline() != want.Baseline()) {
		t.Errorf("%s: height %v, line height %v, baseline %v; want %v, %v, %v", name,
			b.Height(), b.LineHeight(), b.Baseline(), want.Height(), want.LineHeight(), want.Baseline())
	}
	if b.EmptyRightToLeft() != want.EmptyRightToLeft() {
		t.Errorf("%s: empty line right to left %v", name, b.EmptyRightToLeft())
	}
	compareLineBoxes(t, name, b, want, boxes)
	for i := 0; i <= len(b.Text()); i++ {
		for _, a := range []Affinity{AffinityStrong, AffinityBefore, AffinityAfter} {
			compareCaretLines(t, fmt.Sprintf("%s, caret %d, %v", name, i, a), b, want, i, a, boxes)
		}
	}
}

func compareLineBoxes(t *testing.T, name string, b, want *Blocks, boxes bool) {
	t.Helper()
	prev := float32(-1)
	for k := range b.Paragraphs() {
		p, start, top := b.Paragraph(k)
		q, wantStart, wantTop := want.Paragraph(k)
		if start != wantStart || boxes && top != wantTop || len(p.Lines) != len(q.Lines) || boxes && p.Height != q.Height {
			t.Fatalf("%s: paragraph %d at byte %d, y %v, height %v with %d lines; want %d, %v, %v, %d", name, k,
				start, top, p.Height, len(p.Lines), wantStart, wantTop, q.Height, len(q.Lines))
		}
		if got := b.ParagraphAtY(top); got != k {
			t.Errorf("%s: paragraph %d at its top %v, want %d", name, got, top, k)
		}
		for li := range p.Lines {
			l, m := &p.Lines[li], &q.Lines[li]
			if l.Start != m.Start || l.End != m.End || l.RightToLeft != m.RightToLeft ||
				boxes && (l.top != m.top || l.Height != m.Height || l.Baseline != m.Baseline || l.above != m.above) {
				t.Errorf("%s: paragraph %d, line %d is %+v, want %+v", name, k, li, *l, *m)
			}
			y := b.paras[k].lineTop(li)
			if y <= prev {
				t.Errorf("%s: paragraph %d, line %d at %v, not below %v", name, k, li, y, prev)
			}
			prev = y
			i, a := b.IndexAt(0, y+l.Height/2, nil)
			if gk, gl, _ := b.LineOf(i, a); gk != k || gl != li {
				t.Errorf("%s: index %d in the middle of paragraph %d, line %d is on %d, %d", name, i, k, li, gk, gl)
			}
		}
	}
}

func compareCaretLines(t *testing.T, name string, b, want *Blocks, i int, a Affinity, boxes bool) {
	t.Helper()
	k, li, virtual := b.LineOf(i, a)
	if wk, wl, wv := want.LineOf(i, a); k != wk || li != wl || virtual != wv {
		t.Errorf("%s: line %d, %d, %v, want %d, %d, %v", name, k, li, virtual, wk, wl, wv)
	}
	start, end := b.LineBounds(i, a)
	if ws, we := want.LineBounds(i, a); start != ws || end != we {
		t.Errorf("%s: bounds [%d, %d), want [%d, %d)", name, start, end, ws, we)
	}
	top, height := b.CaretLine(i, a)
	if wt, wh := want.CaretLine(i, a); !(height > 0) || boxes && (top != wt || height != wh) {
		t.Errorf("%s: y %v, height %v, want %v, %v", name, top, height, wt, wh)
	}
	for _, dir := range []int{-1, 1} {
		j, ja := b.Vertical(i, a, dir, nil)
		w, wa := want.Vertical(i, a, dir, nil)
		k, li, virtual := b.LineOf(j, ja)
		if wk, wl, wv := want.LineOf(w, wa); k != wk || li != wl || virtual != wv {
			t.Errorf("%s: moving by %d reaches line %d, %d, %v, want %d, %d, %v", name, dir, k, li, virtual, wk, wl, wv)
		}
	}
}

func checkKeptBlocks(t *testing.T, b *Blocks, s string) {
	t.Helper()
	if b.Text() != s || b.Paragraphs() != 3 || !b.unshaped {
		t.Fatalf("text %q in %d paragraphs, unshaped %v", b.Text(), b.Paragraphs(), b.unshaped)
	}
	p, start, _ := b.Paragraph(1)
	if l := &p.Lines[0]; len(p.Lines) != 1 || l.Start != 0 || l.End != len("中文") || len(l.Glyphs) != 0 || start != 3 {
		t.Errorf("kept line %+v of the paragraph at %d", l, start)
	}
	if p0, _, _ := b.Paragraph(0); len(p0.Lines[0].Glyphs) != 2 {
		t.Errorf("the paragraph before has glyphs %+v", p0.Lines[0].Glyphs)
	}
	if h := b.LineHeight(); !(h > 0) || b.LineCount() != 3 || b.Height() != 3*h {
		t.Errorf("%d kept lines of height %v, %v in all", b.LineCount(), h, b.Height())
	}
	for i := 0; i <= len(s); i++ {
		b.Caret(i, AffinityStrong, nil)
	}
	for y := float32(-5); y < b.Height()+5; y += 3 {
		if i, _ := b.IndexAt(4, y, nil); i < 0 || i > len(s) {
			t.Errorf("index %d at %v", i, y)
		}
	}
	for range b.Lines(0, len(s)) {
	}
}

func TestWebShapeFontless(t *testing.T) {
	fs, p := newFontlessFS(t), &webRecorder{}
	st := Style{Size: 16}
	if m := fs.Metrics(st); m != (Metrics{}) {
		t.Errorf("metrics without a provider: %+v", m)
	}
	if got := fs.Layout("中", st, LayoutOptions{}); len(got.Lines) != 0 {
		t.Errorf("lines without a provider: %+v", got.Lines)
	}
	fs.SetWebGlyphProvider(p)
	m := fs.Metrics(st)
	if m.Ascent != 14 || m.Descent != 4 || m.LineHeight < 18 {
		t.Errorf("metrics %+v", m)
	}
	p.take()
	for _, s := range []string{"中文", "你好，世界 123！", "😀👍🏽", "中\n文\t字", ""} {
		got := fs.Layout(s, st, LayoutOptions{})
		if len(got.Lines) == 0 || got.LineHeight <= 0 {
			t.Errorf("%q: %+v", s, got)
			continue
		}
		if last := got.Lines[len(got.Lines)-1]; last.End != len(s) {
			t.Errorf("%q: ends at %d", s, last.End)
		}
		b := fs.NewBlocks(s, nil, st, LayoutOptions{MaxWidth: 40})
		if b.Text() != s || b.unshaped || b.Height() <= 0 {
			t.Errorf("%q: blocks with text %q, unshaped %v, height %v", s, b.Text(), b.unshaped, b.Height())
		}
	}
	tab := fs.Layout("\t中", st, LayoutOptions{}).Lines[0].Glyphs
	if tab[0].Advance != 4*tabWidth {
		t.Errorf("tab advance %v, want %v", tab[0].Advance, 4*tabWidth)
	}
	cut := fs.Layout("中文字符", st, LayoutOptions{MaxWidth: 40, Ellipsis: true})
	if len(cut.Lines) != 1 || !cut.Truncated || !Fits(&cut.Lines[0], 40) || cut.Lines[0].End != 3 {
		t.Errorf("ellipsis: %+v", cut.Lines)
	}
	p.takeTexts(t)
	for _, s := range []string{"hello", "中a", "سلام"} {
		if got := fs.Layout(s, st, LayoutOptions{}); len(got.Lines) != 0 {
			t.Errorf("%q: lines %+v without a font for it", s, got.Lines)
		}
		if b := fs.NewBlocks(s, nil, st, LayoutOptions{}); b.Text() != s {
			t.Errorf("%q: blocks with text %q", s, b.Text())
		}
	}
	if got := p.takeTexts(t); len(got) != 0 {
		t.Errorf("requests %q for text that cannot be shaped", got)
	}

	fs.SetWebGlyphProvider(nil)
	if got := fs.Layout("中", st, LayoutOptions{}); len(got.Lines) != 0 || fs.Metrics(st) != (Metrics{}) {
		t.Errorf("lines %+v after clearing the provider", got.Lines)
	}

	// Line boxes wait for the metrics of a pending space. Without a space
	// they come from the other glyphs, but text with the space has no glyph
	// for it.
	for _, status := range []webglyph.Status{webglyph.StatusPending, webglyph.StatusRejected} {
		fs, p := newFontlessFS(t), &webRecorder{}
		p.setStatus(" ", status)
		fs.SetWebGlyphProvider(p)
		if m := fs.Metrics(st); m != (Metrics{}) {
			t.Errorf("status %v: metrics %+v", status, m)
		}
		want := 0
		if status == webglyph.StatusRejected {
			want = 1
		}
		if got := fs.Layout("中", st, LayoutOptions{}); len(got.Lines) != want {
			t.Errorf("status %v: lines %+v, want %d", status, got.Lines, want)
		}
		if got := fs.Layout("中 文", st, LayoutOptions{}); len(got.Lines) != 0 {
			t.Errorf("status %v: lines %+v with a space", status, got.Lines)
		}
	}
}

// Without a font, a space without metrics leaves the line boxes to the other
// glyphs: those of the same style, monochrome ones first, then other styles.
func TestWebShapeFlatSpace(t *testing.T) {
	st := Style{Size: 16}
	for _, tc := range []struct {
		name, s string
		runs    []Run
		strut   float32 // of the base style: 18 from "中", 24 from an emoji
		height  float32 // of the line
	}{
		{"monochrome", "中", nil, 18, 18},
		{"after a space", " 中", nil, 18, 18},
		{"monochrome before color", "中😀", nil, 18, 18},
		{"color before monochrome", "😀中", nil, 18, 18},
		{"color only", "😀", nil, 24, 24},
		{"run without base text", "😀中", []Run{{End: 7, Size: 32}}, 18, 36},
		{"color run without base text", "😀", []Run{{End: 4, Size: 32}}, 24, 48},
		{"base text after a color run", "😀中", []Run{{End: 4}}, 18, 18},
		{"second run", " 中", []Run{{End: 1}, {End: 4, Size: 32}}, 18, 36},
	} {
		fs := newFontlessFS(t)
		fs.SetWebGlyphProvider(&flatSpaceProvider{})
		got := fs.LayoutRuns(tc.s, tc.runs, st, LayoutOptions{})
		if len(got.Lines) != 1 {
			t.Errorf("%s: %d lines, want 1", tc.name, len(got.Lines))
			continue
		}
		l := &got.Lines[0]
		if got.LineHeight != tc.strut || l.Height != tc.height || l.End != len(tc.s) || len(l.Glyphs) != utf8.RuneCountInString(tc.s) {
			t.Errorf("%s: line height %v, height %v, end %d, %d glyphs; want %v, %v, %d, %d", tc.name,
				got.LineHeight, l.Height, l.End, len(l.Glyphs), tc.strut, tc.height, len(tc.s), utf8.RuneCountInString(tc.s))
		}
		if g := l.Glyphs[len(l.Glyphs)-1]; !isWebFace(fs, g.Face) || g.ID == 0 {
			t.Errorf("%s: last glyph %+v is not from the provider", tc.name, g)
		}
	}

	fs, p := newFontlessFS(t), &flatSpaceProvider{}
	p.setStatus("中", webglyph.StatusPending)
	fs.SetWebGlyphProvider(p)
	b := fs.NewBlocks(" 中", nil, st, LayoutOptions{})
	if !b.unshaped || b.Text() != " 中" || !(b.Height() > 0) {
		t.Errorf("pending: text %q, unshaped %v, height %v", b.Text(), b.unshaped, b.Height())
	}
	p.setStatus("中", webglyph.StatusReady)
	b.SetOptions(LayoutOptions{})
	if p0, _, _ := b.Paragraph(0); b.unshaped || len(p0.Lines) != 1 || len(p0.Lines[0].Glyphs) != 2 || b.Height() != 18 {
		t.Errorf("ready: unshaped %v, lines %+v, height %v", b.unshaped, p0.Lines, b.Height())
	}

	// Nothing has metrics.
	if got := fs.Layout(" ", st, LayoutOptions{}); len(got.Lines) != 0 {
		t.Errorf("a space alone: lines %+v", got.Lines)
	}
	b = fs.NewBlocks(" ", nil, st, LayoutOptions{})
	if !b.unshaped || b.Text() != " " || b.LineCount() != 1 || b.Height() != 16 || b.LineHeight() != 16 {
		t.Errorf("a space alone: text %q, unshaped %v, %d lines, height %v, line height %v",
			b.Text(), b.unshaped, b.LineCount(), b.Height(), b.LineHeight())
	}
}

// Without a default font, runs with a registered font keep its glyphs and
// metrics, whatever the metrics of the provider's space, which is not
// requested for them.
func TestWebShapeFlatSpaceRegisteredFont(t *testing.T) {
	const family = "App"
	font := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{name16: family, weight: 400})
	newFS := func() *FontSystem {
		fs := newFontlessFS(t)
		if _, err := fs.RegisterFont(font); err != nil {
			t.Fatal(err)
		}
		return fs
	}
	pure := newFS().Layout("ABC", Style{Size: 32, Family: family}, LayoutOptions{})
	if len(pure.Lines) != 1 || len(pure.Lines[0].Glyphs) != 3 {
		t.Fatalf("lines %+v of the registered font alone", pure.Lines)
	}
	want := &pure.Lines[0]

	type recorder interface {
		webglyph.Provider
		take() []webglyph.Request
	}
	for _, tc := range []struct {
		name   string
		p      recorder
		web    float32 // size of a second run "中" without a font; 0: none
		height float32
	}{
		{"flat space", &flatSpaceProvider{}, 0, want.Height},
		{"tall space", &tallSpaceProvider{}, 0, want.Height},
		{"flat space, small web run", &flatSpaceProvider{}, 16, want.Height},
		{"tall space, small web run", &tallSpaceProvider{}, 16, want.Height},
		{"flat space, large web run", &flatSpaceProvider{}, 64, 64 * (0.875 + 0.25)},
		{"tall space, large web run", &tallSpaceProvider{}, 64, 64 * (1.75 + 0.375)},
	} {
		fs := newFS()
		fs.SetWebGlyphProvider(tc.p)
		s, runs := "ABC", []Run{{End: 3, Family: family, Size: 32}}
		if tc.web != 0 {
			s, runs = "ABC中", append(runs, Run{End: 6, Size: tc.web})
		}
		got := fs.LayoutRuns(s, runs, Style{Size: 16}, LayoutOptions{})
		if len(got.Lines) != 1 || len(got.Lines[0].Glyphs) != utf8.RuneCountInString(s) {
			t.Errorf("%s: lines %+v", tc.name, got.Lines)
			continue
		}
		l := &got.Lines[0]
		if l.Height != tc.height || l.End != len(s) {
			t.Errorf("%s: height %v, end %d; want %v, %d", tc.name, l.Height, l.End, tc.height, len(s))
		}
		if g := l.Glyphs[:3]; !slices.Equal(g, want.Glyphs) || isWebFace(fs, g[0].Face) {
			t.Errorf("%s: glyphs %+v, want %+v of the registered font", tc.name, g, want.Glyphs)
		}
		if tc.web != 0 {
			if g := l.Glyphs[3]; !isWebFace(fs, g.Face) || g.X != want.Width || g.Advance != tc.web || g.Size != tc.web {
				t.Errorf("%s: glyph %+v, want one of the provider at %v", tc.name, g, want.Width)
			}
		}
		spaces := 0
		for _, r := range tc.p.take() {
			if r.Style.SizePx == 32 {
				t.Errorf("%s: request %q for the run with a font", tc.name, r.Text)
			}
			if r.Text == " " {
				spaces++
			}
		}
		if spaces == 0 {
			t.Errorf("%s: no space requested for the base style", tc.name)
		}
	}

	// The base style has the registered font and a larger run has none.
	base := Style{Size: 16, Family: family}
	small := newFS().Layout("ABC", base, LayoutOptions{})
	if len(small.Lines) != 1 || len(small.Lines[0].Glyphs) != 3 {
		t.Fatalf("lines %+v of the registered font at 16 px", small.Lines)
	}
	check := func(name, s string, fs *FontSystem, p recorder, got *Paragraph, height, baseline float32) {
		t.Helper()
		if len(got.Lines) != 1 || len(got.Lines[0].Glyphs) != utf8.RuneCountInString(s) {
			t.Errorf("%s: lines %+v", name, got.Lines)
			return
		}
		l := &got.Lines[0]
		if l.Height != height || l.Baseline != baseline || l.Height <= small.LineHeight || got.LineHeight != small.LineHeight {
			t.Errorf("%s: height %v, baseline %v, line height %v; want %v, %v, %v", name,
				l.Height, l.Baseline, got.LineHeight, height, baseline, small.LineHeight)
		}
		if g := l.Glyphs[:3]; !slices.Equal(g, small.Lines[0].Glyphs) {
			t.Errorf("%s: glyphs %+v, want %+v of the registered font", name, g, small.Lines[0].Glyphs)
		}
		for _, g := range l.Glyphs[3:] {
			if !isWebFace(fs, g.Face) || g.Size != 32 {
				t.Errorf("%s: glyph %+v, want one of the provider at 32 px", name, g)
			}
		}
		spaces := 0
		for _, r := range p.take() {
			if r.Style.SizePx != 32 {
				t.Errorf("%s: request %q at %v px for the base style", name, r.Text, r.Style.SizePx)
			}
			if r.Text == " " {
				spaces++
			}
		}
		if spaces != 1 {
			t.Errorf("%s: %d spaces requested for the run without a font, want 1", name, spaces)
		}
	}
	for _, run := range []Run{{Mono: true, Size: 32}, {Family: "Missing", Size: 32}} {
		kind := fmt.Sprintf("mono %v, family %q", run.Mono, run.Family)
		for _, tc := range []struct {
			name, web        string
			p                recorder
			height, baseline float32
		}{
			{"space", "中", &webRecorder{}, 36, 28},
			{"space, color", "😀", &webRecorder{}, 36, 28},
			{"flat space", "中", &flatSpaceProvider{}, 36, 28},
			{"flat space, color", "😀", &flatSpaceProvider{}, 48, 32},
			{"flat space, color before monochrome", "😀中", &flatSpaceProvider{}, 36, 28},
		} {
			fs, s := newFS(), "ABC"+tc.web
			fs.SetWebGlyphProvider(tc.p)
			run.End = len(s)
			got := fs.LayoutRuns(s, []Run{{End: 3}, run}, base, LayoutOptions{})
			check(kind+", "+tc.name, s, fs, tc.p, got, tc.height, tc.baseline)
		}

		fs, p, s := newFS(), &webRecorder{}, "ABC中"
		p.setStatus(" ", webglyph.StatusPending)
		fs.SetWebGlyphProvider(p)
		run.End = len(s)
		runs := []Run{{End: 3}, run}
		if got := fs.LayoutRuns(s, runs, base, LayoutOptions{}); len(got.Lines) != 0 {
			t.Errorf("%s, pending space: lines %+v", kind, got.Lines)
		}
		p.take()
		p.setStatus(" ", webglyph.StatusNoInk)
		check(kind+", space after pending", s, fs, p, fs.LayoutRuns(s, runs, base, LayoutOptions{}), 36, 28)

		// With the default fonts every style has one.
		fs, p = newWebFS(t)
		if _, err := fs.RegisterFont(font); err != nil {
			t.Fatal(err)
		}
		if got := fs.LayoutRuns(s, runs, base, LayoutOptions{}); len(got.Lines) != 1 {
			t.Errorf("%s, default fonts: lines %+v", kind, got.Lines)
		}
		if got := p.takeTexts(t); !slices.Equal(got, []string{"中"}) {
			t.Errorf("%s, default fonts: requests %q, want only the glyph", kind, got)
		}
	}
}

// Without a font, clearing the provider makes layout return before shaping,
// as if there never was one.
func TestWebShapeClearedProvider(t *testing.T) {
	never, cleared := newFontlessFS(t), newFontlessFS(t)
	cleared.SetWebGlyphProvider(&webRecorder{})
	st, opt := Style{Size: 16}, LayoutOptions{}
	if got := cleared.Layout("中", st, opt); len(got.Lines) != 1 || cleared.ShapeCalls() == 0 {
		t.Fatalf("lines %+v with the provider", got.Lines)
	}
	cleared.SetWebGlyphProvider(nil)
	calls := cleared.ShapeCalls()
	for _, s := range []string{"中", "文", " ", "a"} {
		if got := cleared.Layout(s, st, opt); len(got.Lines) != 0 {
			t.Errorf("%q: lines %+v", s, got.Lines)
		}
	}
	if got := cleared.ShapeCalls(); got != calls {
		t.Errorf("%d shape calls without a provider", got-calls)
	}
	if b := cleared.NewBlocks("中", nil, st, opt); b.Text() != "中" || !b.unshaped || !(b.Height() > 0) {
		t.Errorf("blocks with text %q, unshaped %v, height %v", b.Text(), b.unshaped, b.Height())
	}
	if runtime.GOOS == "js" {
		return // testing.AllocsPerRun is not representative there
	}
	cleared.mu.Lock()
	got := testing.AllocsPerRun(100, func() { cleared.shapeCached("中", st) })
	cleared.mu.Unlock()
	if got != 0 {
		t.Errorf("shaping without a provider: %v allocs, want 0", got)
	}
	// Layout itself only allocates the empty paragraph it returns.
	layout := func(fs *FontSystem) float64 {
		return testing.AllocsPerRun(100, func() { fs.Layout("中", st, opt) })
	}
	if got, want := layout(cleared), layout(never); got != want || got > 1 {
		t.Errorf("layout after clearing the provider: %v allocs, want the %v of never having one", got, want)
	}
	// Blocks calls shape without the check of shapeCached.
	for _, s := range []string{"中文", ""} {
		cleared.mu.Lock()
		got := testing.AllocsPerRun(100, func() { cleared.shape(s, nil, st.normalize()) })
		cleared.mu.Unlock()
		if got != 0 {
			t.Errorf("shape(%q) without a provider: %v allocs, want 0", s, got)
		}
		blocks := func(fs *FontSystem) float64 {
			return testing.AllocsPerRun(100, func() { fs.NewBlocks(s, nil, st, opt) })
		}
		if got, want := blocks(cleared), blocks(never); got != want {
			t.Errorf("blocks of %q after clearing the provider: %v allocs, want the %v of never having one", s, got, want)
		}
	}
}

// Glyphs of a replaced provider are drawn again by it after their bitmaps
// were evicted.
func TestWebShapeRerasterizesOldGlyphs(t *testing.T) {
	fs, old := newWebFS(t)
	g := fs.Layout("中", Style{Size: 16}, LayoutOptions{}).Lines[0].Glyphs[0]
	next := &webRecorder{}
	fs.SetWebGlyphProvider(next)
	setWebGlyphBudgetForTest(fs, 0, 0)
	old.take()
	mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
	if !ok || mask.Bounds().Dx() != 16 {
		t.Fatalf("rasterizing the old glyph: %v", ok)
	}
	if a, b := old.takeTexts(t), next.takeTexts(t); !slices.Equal(a, []string{"中"}) || len(b) != 0 {
		t.Errorf("requests to the old provider %q and the new one %q", a, b)
	}
	if n := fs.Layout("中", Style{Size: 16}, LayoutOptions{}).Lines[0].Glyphs[0]; n.Face == g.Face {
		t.Error("the new provider reuses the old face")
	}
}

func TestWebShapeConcurrent(t *testing.T) {
	fs, _ := newWebFS(t)
	var wg sync.WaitGroup
	for k := range 4 {
		wg.Go(func() {
			for i := range 40 {
				s := fmt.Sprintf("中%c文😀", rune(0x4E00+(i+k)%16))
				p := fs.Layout(s, Style{Size: 16}, LayoutOptions{MaxWidth: float32(20 + i), Wrap: true, BreakWords: true})
				if len(p.Lines) == 0 {
					t.Errorf("no lines for %q", s)
				}
				fs.NewBlocks(s+"\n"+s, nil, Style{Size: 16}, LayoutOptions{MaxWidth: 50})
			}
		})
	}
	wg.Wait()
}

// Without a provider, shaping reads no web glyph state and allocates what it
// did before there was one.
func TestWebShapeDisabledAllocs(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("testing.AllocsPerRun not representative under js/wasm")
	}
	never := newGoFS(t)
	defer never.Close()
	cleared, _ := newWebFS(t)
	cleared.SetWebGlyphProvider(nil)
	st := Style{Size: 16}.normalize()
	for _, tc := range []struct {
		s    string
		want float64 // measured before web glyphs were shaped
	}{{"ab", 15}, {"Hello, 中文 ©️.", 25}} {
		for name, fs := range map[string]*FontSystem{"never set": never, "cleared": cleared} {
			fs.mu.Lock()
			fs.shape(tc.s, nil, st)
			got := testing.AllocsPerRun(50, func() { fs.shape(tc.s, nil, st) })
			fs.mu.Unlock()
			if got > tc.want {
				t.Errorf("%q, provider %s: %v allocs, want at most %v", tc.s, name, got, tc.want)
			}
		}
	}
	if got := never.Layout("中", Style{Size: 16}, LayoutOptions{}).Lines[0].Glyphs; len(got) != 1 || got[0].Face != never.goSans[0].id {
		t.Errorf("glyphs %+v", got)
	}
}

func assertAllWebEpochPinsZero(t *testing.T, fs *FontSystem) {
	t.Helper()
	fs.webGlyph.mu.Lock()
	defer fs.webGlyph.mu.Unlock()
	for ep := fs.webGlyph.lruHead; ep != nil; ep = ep.lruNext {
		if ep.pin != 0 {
			t.Fatalf("epoch face=%d leaked pin=%d", ep.faceID, ep.pin)
		}
	}
}

// TestWebShapeMidPlanEvictionPinProtection verifies that a cold-epoch eviction
// triggered mid-webPlan does not abort shaping or evict epochs already hit or
// committed by the active plan, succeeds in a single Layout call, and leaves
// zero leaked pins.
func TestWebShapeMidPlanEvictionPinProtection(t *testing.T) {
	fs, _ := newWebFS(t)

	// Seed a hot 16 px glyph ("中") and two cold epochs (24 px, 30 px).
	fs.Layout("中", Style{Size: 16}, LayoutOptions{})
	fs.Layout("冷", Style{Size: 24}, LayoutOptions{})
	fs.Layout("旧", Style{Size: 30}, LayoutOptions{})

	// Tighten maxEpochs to 2 so a single LayoutRuns mixing hot 16 px ("中" hit
	// in peek) and new 40 px ("新") evicts cold epochs mid-webPlan while keeping
	// the pinned 16 px epoch alive.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = 2
	fs.webGlyph.mu.Unlock()

	cgenBefore := fs.configGen.Load()
	genBefore := fs.Generation()
	var para *Paragraph
	within(t, "mid-plan eviction LayoutRuns", func() {
		para = fs.LayoutRuns("中新", []Run{{End: 3, Size: 16}, {End: 6, Size: 40}}, Style{Size: 16}, LayoutOptions{})
	})
	if len(para.Lines) != 1 || len(para.Lines[0].Glyphs) != 2 {
		t.Fatalf("LayoutRuns after mid-plan eviction = %+v, want 1 line with 2 glyphs", para)
	}
	if fs.configGen.Load() != cgenBefore {
		t.Fatalf("cold-epoch eviction bumped configGen: %d -> %d", cgenBefore, fs.configGen.Load())
	}
	if fs.Generation() <= genBefore {
		t.Fatalf("cold-epoch eviction did not advance Generation: %d -> %d", genBefore, fs.Generation())
	}
	for _, g := range para.Lines[0].Glyphs {
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok {
			t.Fatalf("glyph %+v from mid-plan layout became undrawable", g)
		}
	}
	assertAllWebEpochPinsZero(t, fs)
}

// TestWebShapeEllipsisEvictionBoundedRetry verifies that layoutMiss handles
// cold-epoch eviction triggered while shaping the ellipsis inside layoutShaped
// and caps eviction retries at 1 so tight quotas can never livelock.
func TestWebShapeEllipsisEvictionBoundedRetry(t *testing.T) {
	t.Run("recovers_after_one_ellipsis_eviction_retry", func(t *testing.T) {
		fs := newFontlessFS(t)
		p := &webRecorder{}
		fs.SetWebGlyphProvider(p)

		// Prewarm two cold epochs (28 px, 32 px), then set maxEpochs=2 so a
		// 2-hot-epoch layout (20 px body + 16 px ellipsis) evicts cold epochs on
		// round 1 (body evicts 28 px, ellipsis evicts 32 px) and converges cleanly
		// on its single retry with both epochs resident.
		fs.Layout("冷", Style{Size: 28}, LayoutOptions{})
		fs.Layout("旧", Style{Size: 32}, LayoutOptions{})
		fs.webGlyph.mu.Lock()
		fs.webGlyph.maxEpochs = 2
		fs.webGlyph.mu.Unlock()

		runs := []Run{{End: 12, Size: 20}}
		st := Style{Size: 16}
		opt := LayoutOptions{MaxWidth: 50, Ellipsis: true}
		callsBefore := fs.ShapeCalls()
		genBefore := fs.Generation()

		var out *Paragraph
		within(t, "ellipsis eviction retry", func() {
			out = fs.LayoutRuns("一二三四", runs, st, opt)
		})
		if len(out.Lines) != 1 || !out.Truncated || len(out.Lines[0].Glyphs) < 2 {
			t.Fatalf("ellipsis layout = %+v, want 1 truncated line with body + ellipsis glyphs", out)
		}
		// Round 1 shapes body + ellipsis (ellipsis triggers cold eviction and caches
		// itself in fs.shapes) -> 1 retry reshapes body while ellipsis hits fs.shapes:
		// 3 shape calls total.
		callsAfterFirst := fs.ShapeCalls()
		if got := callsAfterFirst - callsBefore; got != 3 {
			t.Fatalf("ShapeCalls delta = %d, want 3 (body+ellipsis, then 1 retry body with cached ellipsis)", got)
		}
		if fs.Generation() < genBefore+2 {
			t.Fatalf("Generation = %d, want >= %d after body + ellipsis cold evictions", fs.Generation(), genBefore+2)
		}
		for _, g := range out.Lines[0].Glyphs {
			if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok {
				t.Fatalf("converged glyph %+v (body or ellipsis) failed RasterizeGlyph", g)
			}
		}
		// Repeating the identical LayoutRuns must hit fs.layouts without reshaping.
		again := fs.LayoutRuns("一二三四", runs, st, opt)
		if again != out || fs.ShapeCalls() != callsAfterFirst {
			t.Fatalf("repeat LayoutRuns missed cache: samePtr=%v ShapeCalls %d->%d", again == out, callsAfterFirst, fs.ShapeCalls())
		}
		assertAllWebEpochPinsZero(t, fs)
	})

	t.Run("caps_retry_under_persistent_eviction", func(t *testing.T) {
		fs := newFontlessFS(t)
		p := &webRecorder{}
		// Force an eviction every time ellipsis is rasterized under maxEpochs=1.
		fs.SetWebGlyphProvider(p)
		fs.webGlyph.mu.Lock()
		fs.webGlyph.maxEpochs = 1
		fs.webGlyph.mu.Unlock()

		callsBefore := fs.ShapeCalls()
		var out *Paragraph
		within(t, "bounded ellipsis eviction retry", func() {
			out = fs.LayoutRuns(
				"一二三四",
				[]Run{{End: 12, Size: 24}},
				Style{Size: 16},
				LayoutOptions{MaxWidth: 40, Ellipsis: true},
			)
		})
		if len(out.Lines) != 1 || !out.Truncated {
			t.Fatalf("bounded ellipsis layout = %+v, want 1 truncated line", out)
		}
		// Strictly capped at 1 eviction retry (2 rounds x [body + ellipsis] = 4 shape calls).
		if got := fs.ShapeCalls() - callsBefore; got != 4 {
			t.Fatalf("bounded retry ShapeCalls delta = %d, want 4", got)
		}
		// Semi-stale paragraph after persistent eviction must not be cached in fs.layouts.
		if fs.layouts.len() != 0 {
			t.Fatalf("fs.layouts cached %d entries after persistent eviction cap, want 0", fs.layouts.len())
		}
		assertAllWebEpochPinsZero(t, fs)
	})
}

// TestWebShapeBlocksRebuildOnColdEviction verifies that Blocks detects
// Generation bumps from cold-epoch eviction on Update/SetOptions/SetStyle/
// ExtractEditSpan, and bounds internal rebuild recursion without hiding stale
// generations when a multi-paragraph document itself exceeds the quota.
func TestWebShapeBlocksRebuildOnColdEviction(t *testing.T) {
	fs, _ := newWebFS(t)
	st := Style{Size: 16}
	opt := LayoutOptions{MaxWidth: 200}

	bUpdate := fs.NewBlocks("你好\n世界", nil, st, opt)
	bOpts := bUpdate.Clone()
	bStyle := bUpdate.Clone()
	bSpan := bUpdate.Clone()
	oldFace := bUpdate.paras[0].p.Lines[0].Glyphs[0].Face

	// Trigger cold-epoch eviction of the 16 px epoch using a tighter maxEpochs=1.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = 1
	fs.webGlyph.mu.Unlock()
	evictEnt, evictRes := fs.ResolveWebGlyph(makeWebRequest("新", 32))
	if evictRes.Status != webglyph.StatusReady || evictEnt.Face <= oldFace {
		t.Fatalf("evicting resolve = (%+v, %+v)", evictEnt, evictRes)
	}
	// Restore generous quota so Blocks rebuilds cleanly.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = defaultMaxWebGlyphEpochs
	fs.webGlyph.mu.Unlock()

	if _, _, _, ok := bSpan.ExtractEditSpan(0, 3); ok {
		t.Fatal("ExtractEditSpan must return false after cold-epoch eviction bumped Generation")
	}

	bUpdate.Update("你好！\n世界", nil, 6, 6, 9)
	bOpts.SetOptions(opt)
	bStyle.SetStyle(st)
	for name, b := range map[string]*Blocks{"Update": bUpdate, "SetOptions": bOpts, "SetStyle": bStyle} {
		if b.gen != fs.Generation() {
			t.Errorf("%s: blocks gen=%d, want %d", name, b.gen, fs.Generation())
		}
		p0, _, _ := b.Paragraph(0)
		if len(p0.Lines) == 0 || len(p0.Lines[0].Glyphs) == 0 {
			t.Fatalf("%s: rebuilt paragraph has no glyphs", name)
		}
		g := p0.Lines[0].Glyphs[0]
		if g.Face == oldFace {
			t.Errorf("%s: kept evicted face %d", name, oldFace)
		}
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok {
			t.Errorf("%s: rebuilt glyph %+v is not rasterizable", name, g)
		}
	}

	// Multi-paragraph rebuild that exceeds maxEpochs=1 across paragraphs must
	// complete without infinite recursion AND retain b.gen != fs.Generation()
	// so ExtractEditSpan rejects stale spans and subsequent SetOptions/Update
	// automatically rebuild once quota is restored.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = 1
	fs.webGlyph.mu.Unlock()
	doc := "一\n二\n三"
	runs := []Run{{End: 4, Size: 16}, {End: 8, Size: 24}, {End: len(doc), Size: 32}}
	var bOver *Blocks
	within(t, "multi-paragraph Blocks under maxEpochs=1", func() {
		bOver = fs.NewBlocks(doc, runs, st, opt)
		if bOver.Paragraphs() != 3 || bOver.Text() != doc {
			t.Fatalf("multi-paragraph Blocks = %d paras text=%q", bOver.Paragraphs(), bOver.Text())
		}
	})
	if bOver.gen == fs.Generation() {
		t.Fatalf("multi-paragraph Blocks overwrote stale gen (%d == %d), hiding evicted glyphs", bOver.gen, fs.Generation())
	}
	if _, _, _, ok := bOver.ExtractEditSpan(0, 3); ok {
		t.Fatal("ExtractEditSpan must return false while Blocks retains evicted glyphs after retry cap")
	}

	bAfterOpts := bOver.Clone()
	bAfterUpdate := bOver.Clone()
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = defaultMaxWebGlyphEpochs
	fs.webGlyph.mu.Unlock()

	bAfterOpts.SetOptions(opt)
	bAfterUpdate.Update(doc, runs, 0, 0, 0)
	for name, b := range map[string]*Blocks{"SetOptions_after_quota_restore": bAfterOpts, "Update_after_quota_restore": bAfterUpdate} {
		if b.gen != fs.Generation() {
			t.Errorf("%s: blocks gen=%d, want %d", name, b.gen, fs.Generation())
		}
		for k := range b.Paragraphs() {
			p, _, _ := b.Paragraph(k)
			if len(p.Lines) == 0 || len(p.Lines[0].Glyphs) == 0 {
				t.Fatalf("%s: paragraph %d missing glyphs", name, k)
			}
			for _, g := range p.Lines[0].Glyphs {
				if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}); !ok {
					t.Errorf("%s: paragraph %d glyph %+v failed RasterizeGlyph after quota restore", name, k, g)
				}
			}
		}
	}
	assertAllWebEpochPinsZero(t, fs)
}

func TestWebShapeConcurrentZoomEviction(t *testing.T) {
	fs, _ := newWebFS(t)
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxArchiveBytes = 256 << 10
	fs.webGlyph.maxEpochs = 8
	fs.webGlyph.mu.Unlock()

	var wg sync.WaitGroup
	for g := range 6 {
		id := g
		wg.Go(func() {
			gr := fs.NewGlyphRasterizer()
			defer gr.Close()
			for i := range 60 {
				sz := float32(12 + ((id*7 + i) % 24))
				st := Style{Size: sz, Scale: 2}
				s := fmt.Sprintf("中%c文😀", rune(0x4E00+(id*13+i)%32))
				p := fs.Layout(s, st, LayoutOptions{MaxWidth: 80, Wrap: true, Ellipsis: i%3 == 0})
				for _, ln := range p.Lines {
					for _, gl := range ln.Glyphs {
						_ = fs.GlyphSubpixelPhases(gl.Face)
						_ = gr.GlyphSubpixelPhases(gl.Face)
						k := scene.GlyphKey{Face: gl.Face, Glyph: gl.ID, Size: gl.Size}
						_, _, _, _, _ = fs.GlyphInkBounds(k)
						if fs.IsColorFace(gl.Face) {
							_, _ = fs.ColorGlyph(gl.Face, gl.ID, gl.Size)
						} else {
							_, _, _, _ = fs.RasterizeGlyph(k)
							_, _, _, _ = gr.RasterizeGlyph(k)
						}
					}
				}
				if i%10 == 0 {
					_ = fs.NewBlocks(s+"\n"+s, nil, st, LayoutOptions{MaxWidth: 60})
				}
			}
		})
	}
	wg.Wait()
	assertAllWebEpochPinsZero(t, fs)
	fs.webGlyph.mu.Lock()
	assertWebArchiveAccountingLocked(t, fs.webGlyph)
	fs.webGlyph.mu.Unlock()
}
