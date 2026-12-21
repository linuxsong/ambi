package svg

import (
	"errors"
	"strings"
	"testing"
)

func TestPaintFallbackLimit(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		kind paintKind
	}{
		{"url(#g)", paintColor},
		{" Url('#İ') cUrrentColor ", paintCurrentColor},
		{"url(#g) NONE", paintNone},
		{"url(#g) #aBc", paintColor},
	} {
		got, err := parsePaint(tc.raw)
		if err != nil || got.kind != tc.kind {
			t.Errorf("parsePaint(%q) = (%v, %v), want kind %v", tc.raw, got, err, tc.kind)
		}
	}
	for _, raw := range []string{"url(#x) UrL(#y) red", strings.Repeat("URL(#)", 16384), "url(#x) inherit"} {
		if _, err := parsePaint(raw); !errors.Is(err, ErrInvalidSVG) {
			t.Errorf("invalid paint fallback returned %v, want ErrInvalidSVG", err)
		}
	}
	if _, err := parsePaint("INHERIT"); err != errInheritPaint {
		t.Errorf("standalone inherit returned %v, want errInheritPaint", err)
	}
}

func TestPointListCommandLimit(t *testing.T) {
	for _, tag := range []string{"polygon", "polyline"} {
		build := func(n int) []byte {
			return []byte(`<svg><` + tag + ` points="` + strings.Repeat("1,2 ", n) + `"/></svg>`)
		}
		if _, err := Parse(build(DefaultMaxPathCommands)); err != nil {
			t.Errorf("%s at cap: %v", tag, err)
		}
		if _, err := Parse(build(DefaultMaxPathCommands + 1)); !errors.Is(err, ErrPathLimit) {
			t.Errorf("%s above cap: %v, want ErrPathLimit", tag, err)
		}
		doc := []byte(`<svg><defs><` + tag + ` id="p" points="0,0 1-2 3,4"/></defs>
			<path d="M0 0"/><use href="#p"/><use href="#p"/></svg>`)
		v, err := ParseWithOptions(doc, Options{MaxPathCommands: 7})
		if err != nil {
			t.Fatal(err)
		}
		a, b := v.root.children[1].leaf.geom, v.root.children[2].leaf.geom
		if len(a.args) != 6 || &a.args[0] != &b.args[0] || &a.ops[0] != &b.ops[0] {
			t.Errorf("%s geometry was not shared", tag)
		}
		if _, err := ParseWithOptions(doc, Options{MaxPathCommands: 6}); !errors.Is(err, ErrPathLimit) {
			t.Errorf("%s cached expansion above cap: %v, want ErrPathLimit", tag, err)
		}
	}
	// The point budget must stop parsing before the malformed tail.
	doc := []byte(`<svg><path d="M0 0"/><polygon points="0 0 1 1 bad"/></svg>`)
	if _, err := ParseWithOptions(doc, Options{MaxPathCommands: 2}); !errors.Is(err, ErrPathLimit) {
		t.Errorf("remaining command budget: %v, want ErrPathLimit", err)
	}
	for _, points := range []string{"bad,1", "0,bad"} {
		if _, err := Parse([]byte(`<svg><polyline points="` + points + `"/></svg>`)); !errors.Is(err, ErrInvalidSVG) {
			t.Errorf("malformed points %q returned %v, want ErrInvalidSVG", points, err)
		}
	}
	g, cmds, err := parsePointList("1-2,3,4,5", true, 2)
	if err != nil || cmds != 2 || len(g.args) != 4 || len(g.ops) != 3 || g.ops[2] != opClose {
		t.Errorf("unmatched final coordinate: geometry=%v, commands=%d, err=%v", g, cmds, err)
	}
}

func TestDashArrayLimitAndReuse(t *testing.T) {
	build := func(n int) []byte {
		return []byte(`<svg viewBox="0 0 100 100">
			<style>#p {stroke:currentColor} line {stroke:none}</style>
			<defs><line id="p" x2="20" style="stroke-dasharray:10%,` + strings.Repeat("1PX ", n-1) + `"/></defs>
			<use href="#p" color="red"/><use href="#p" color="blue"/>
			<svg width="50" height="50"><use href="#p"/></svg></svg>`)
	}
	v, err := Parse(build(maxDashArrayItems))
	if err != nil {
		t.Fatal(err)
	}
	a, b := v.root.children[0].leaf, v.root.children[1].leaf
	if len(a.strokeDash) != maxDashArrayItems || &a.strokeDash[0] != &b.strokeDash[0] {
		t.Fatal("expected shared dash array at the item limit")
	}
	if a.strokeSpec.color.R != 1 || b.strokeSpec.color.B != 1 {
		t.Fatal("inherited colors must resolve separately for each use")
	}
	if a.strokeDash[0] != 10 || v.root.children[2].children[0].leaf.strokeDash[0] != 5 {
		t.Fatal("dash percentages must use the current viewport")
	}
	if _, err := Parse(build(maxDashArrayItems + 1)); !errors.Is(err, ErrInvalidSVG) {
		t.Errorf("dash array above cap: %v, want ErrInvalidSVG", err)
	}
	var el xmlElem
	first, err := el.dashArray("2 4", 100)
	if err != nil {
		t.Fatal(err)
	}
	second, err := el.dashArray("2 4", 50)
	if err != nil || len(second) != 2 || &first[0] != &second[0] {
		t.Errorf("absolute dashes should be shared across viewports: %v", err)
	}
}

func TestResolvedStyleReuse(t *testing.T) {
	rules, _, err := parseStyleSheet(".icon { fill: red !important }", 0)
	if err != nil {
		t.Fatal(err)
	}
	c := compileCtx{css: buildCSSIndex(rules)}
	el := buildXMLElem("path", nil)
	el.classAttr, el.inlineCSS = "icon", "fill: blue"
	if got := c.resolveElemAttrs(el)["fill"]; got != "red" {
		t.Fatalf("resolved fill = %q, want red", got)
	}
	if allocs := testing.AllocsPerRun(10, func() { c.resolveElemAttrs(el) }); allocs != 0 {
		t.Errorf("cached attribute resolution allocated %v times per use", allocs)
	}
}

func TestStyleSheetLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  int
		css  func(int) string
	}{
		{"rules across blocks", maxCSSRules, func(n int) string {
			return strings.Repeat("rect{fill:none}", n-1) + "</style><style>rect{fill:currentColor}"
		}},
		{"grouped selectors", maxCSSRules, func(n int) string {
			return strings.Repeat("path,", n-1) + "rect{fill:currentColor}"
		}},
		{"ignored rules", maxCSSRules, func(n int) string {
			return strings.Repeat("rect{unsupported:'a;b'}", n-1) + "rect{fill:currentColor}"
		}},
		{"declarations", maxCSSDeclarations, func(n int) string {
			return "rect{" + strings.Repeat("fill:none;", n-1) + "fill:currentColor;}"
		}},
	} {
		build := func(n int) []byte {
			return []byte(`<svg><style>` + tc.css(n) + `</style><rect width="1" height="1"/></svg>`)
		}
		if v, err := Parse(build(tc.max)); err != nil || !v.UsesCurrentColor {
			t.Errorf("%s: final rule at cap not applied, err = %v", tc.name, err)
		}
		if _, err := Parse(build(tc.max + 1)); !errors.Is(err, ErrInvalidSVG) {
			t.Errorf("%s above cap: %v, want ErrInvalidSVG", tc.name, err)
		}
	}
}
