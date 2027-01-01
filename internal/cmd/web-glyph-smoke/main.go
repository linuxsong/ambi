//go:build js && wasm

// Command web-glyph-smoke lays out CJK and emoji text with internal/text and
// the glyph provider of internal/platform/web in a real browser Worker, and
// prints a JSON report after WEBGLYPH_LAYOUT_RESULT on the standard output for
// scripts/web/smoke_webglyph.py. It does not import syscall/js.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"

	platweb "github.com/linuxsong/ambi/internal/platform/web"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
	"github.com/linuxsong/ambi/internal/webglyph"
)

const size = 32

type recorder struct {
	webglyph.Provider
	calls   int
	results map[string]webglyph.Result
}

func (r *recorder) Rasterize(req webglyph.Request) webglyph.Result {
	if len(req.ClusterStarts) != 1 {
		fail("request %q has %d clusters", req.Text, len(req.ClusterStarts))
	}
	res := r.Provider.Rasterize(req)
	r.calls++
	r.results[req.Text] = res
	return res
}

type diagnostic struct {
	Name     string  `json:"name"`
	Clusters int     `json:"clusters"`
	Sum      float32 `json:"sum"`
	Whole    float32 `json:"whole"`
}

type report struct {
	Failures    []string     `json:"failures"`
	Diagnostics []diagnostic `json:"diagnostics"`
	Calls       int          `json:"calls"`
}

var failures []string

func fail(format string, args ...any) {
	failures = append(failures, fmt.Sprintf(format, args...))
}

func main() {
	rec := &recorder{Provider: platweb.New().WebGlyphProvider(), results: map[string]webglyph.Result{}}
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		panic(err)
	}
	fs.SetWebGlyphProvider(rec)
	st := text.Style{Size: size, Scale: 2, Lang: "zh-CN"}
	if m := fs.Metrics(st); !(m.Ascent > 0) || !(m.Descent >= 0) || !(m.LineHeight > 0) {
		fail("metrics %+v", m)
	}

	cases := []struct {
		name     string
		clusters []string
		color    bool
	}{
		{"hans", []string{"你", "好", "世", "界"}, false},
		{"punctuation", []string{"《", "中", "文", "》", "，", "“", "好", "”", "。"}, false},
		{"kana", []string{"あ", "り", "が", "と", "ヴ", "ァ"}, false},
		{"hangul", []string{"한", "국", "어"}, false},
		{"emoji", []string{"😀", "👍🏽", "👨‍👩‍👧‍👦", "🇨🇳"}, true},
		{"vs16", []string{"©️", "™️", "☺️"}, true},
		{"keycap", []string{"1️⃣", "2️⃣", "3️⃣"}, true},
	}
	diagnostics := make([]diagnostic, 0, len(cases))
	for _, c := range cases {
		// The Go fonts have the curly quotes.
		sum := checkLayout(fs, rec, st, c.name, c.clusters, c.color, c.name != "punctuation")
		diagnostics = append(diagnostics, diagnostic{c.name, len(c.clusters), sum, wholeWidth(rec, c.clusters, c.color)})
	}
	checkBlocks(fs, rec, st)
	checkNoRequests(fs, rec, st)

	out, err := json.Marshal(report{Failures: failures, Diagnostics: diagnostics, Calls: rec.calls})
	if err != nil {
		panic(err)
	}
	fs.Close()
	fmt.Println("WEBGLYPH_LAYOUT_RESULT " + string(out))
	os.Exit(0)
}

// checkLayout lays out the clusters and returns the width of their line.
func checkLayout(fs *text.FontSystem, rec *recorder, st text.Style, name string, clusters []string, color, provided bool) float32 {
	s := strings.Join(clusters, "")
	p := fs.Layout(s, st, text.LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != len(clusters) {
		fail("%s: layout %+v, want one line of %d glyphs", name, p.Lines, len(clusters))
		return 0
	}
	l, x, at := &p.Lines[0], float32(0), 0
	for i, g := range l.Glyphs {
		if g.Face == 0 || g.ID == 0 || g.Cluster != at || g.X != x {
			fail("%s: glyph %d is %+v, want it at %v, byte %d", name, i, g, x, at)
		}
		if got := l.CaretX(at); got != x {
			fail("%s: caret %d at %v, want %v", name, at, got, x)
		}
		if got, _ := l.IndexAtX(x + g.Advance/4); got != at {
			fail("%s: index at %v is %d, want %d", name, x+g.Advance/4, got, at)
		}
		res, ok := rec.results[clusters[i]]
		if !ok && provided {
			fail("%s: %q was not requested", name, clusters[i])
		}
		if ok && math.Abs(float64(res.Advance-g.Advance)) > 1.0/64 {
			fail("%s: advance of %q is %v, the provider gave %v", name, clusters[i], g.Advance, res.Advance)
		}
		if fs.IsColorFace(g.Face) != color {
			fail("%s: color face of %q is %v", name, clusters[i], !color)
		}
		checkPixels(fs, g, name+" "+clusters[i], color)
		x += g.Advance
		at += len(clusters[i])
	}
	if got := l.CaretX(at); got != x || l.Width != x || !(x > 0) {
		fail("%s: end caret %v and width %v, want %v", name, got, l.Width, x)
	}

	calls := rec.calls
	for w := float32(4); w < x+size; w += 9 {
		q := fs.Layout(s, st, text.LayoutOptions{MaxWidth: w, Wrap: true, BreakWords: true})
		if n := len(q.Lines); n == 0 || q.Lines[n-1].End != len(s) {
			fail("%s: lines at width %v do not cover the text", name, w)
		}
	}
	if rec.calls != calls {
		fail("%s: %d requests while changing the width", name, rec.calls-calls)
	}
	return x
}

func checkPixels(fs *text.FontSystem, g text.Glyph, name string, color bool) {
	if color {
		if cg, ok := fs.ColorGlyph(g.Face, g.ID, g.Size); !ok || cg.Image == nil || !(cg.W > 0) || !(cg.H > 0) {
			fail("%s: no color bitmap", name)
		}
		return
	}
	mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
	if !ok || mask.Bounds().Empty() {
		fail("%s: no mask", name)
	}
}

// wholeWidth is the width the browser gives the clusters drawn together, for
// comparison only: contextual spacing may make it differ from the sum.
func wholeWidth(rec *recorder, clusters []string, color bool) float32 {
	req := webglyph.Request{
		Style: webglyph.Style{SizePx: size, Weight: 400, Lang: "zh-CN", DPR: 2},
		Text:  strings.Join(clusters, ""),
	}
	if color {
		req.ColorMode = webglyph.ColorModeColor
	}
	at := 0
	for _, c := range clusters {
		req.ClusterStarts = append(req.ClusterStarts, uint32(at))
		at += len(c)
	}
	res := rec.Provider.Rasterize(req)
	if res.Status != webglyph.StatusReady {
		fail("drawing %q together: status %v", req.Text, res.Status)
	}
	return res.Advance
}

func checkBlocks(fs *text.FontSystem, rec *recorder, st text.Style) {
	s := "今天天气真好，\n我们去公园。"
	b := fs.NewBlocks(s, nil, st, text.LayoutOptions{MaxWidth: 4.5 * size})
	if b.Text() != s || b.Paragraphs() != 2 || b.LineCount() != 4 || !(b.Height() > 0) {
		fail("blocks: text %q, %d paragraphs, %d lines, height %v", b.Text(), b.Paragraphs(), b.LineCount(), b.Height())
	}
	calls := rec.calls
	n := len(s)
	s += "新天"
	b.Update(s, nil, n, n, len(s))
	if b.Text() != s || rec.calls != calls+1 {
		fail("blocks: text %q after typing, %d requests, want 1", b.Text(), rec.calls-calls)
	}
	x, y := b.Caret(len(s), text.AffinityStrong, nil)
	if i, _ := b.IndexAt(x, y+1, nil); i != len(s) {
		fail("blocks: index at the end caret is %d, want %d", i, len(s))
	}
}

func checkNoRequests(fs *text.FontSystem, rec *recorder, st text.Style) {
	calls := rec.calls
	for _, s := range []string{"Hello, world", "السلام عليكم", "हिन्दी"} {
		fs.Layout(s, st, text.LayoutOptions{})
		if b := fs.NewBlocks(s, nil, st, text.LayoutOptions{}); b.Text() != s {
			fail("blocks of %q lost the text", s)
		}
	}
	if rec.calls != calls {
		fail("%d requests for Latin, Arabic and Devanagari text", rec.calls-calls)
	}
}
