package svg

import (
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/testexcl"
)

func TestTemplateOffscreenBudgetAndTiling(t *testing.T) {
	// 1. Small graphic inside deep opacity + clipPath nesting on a 1024x1024 canvas
	// uses tight bounding boxes instead of full-canvas alpha offscreen layers.
	var smallNest strings.Builder
	smallNest.WriteString(`<svg viewBox="0 0 1024 1024"><defs><clipPath id="c"><rect x="100" y="100" width="24" height="24"/></clipPath></defs>`)
	for i := range 18 {
		if i%2 == 0 {
			smallNest.WriteString(`<g opacity="0.95">`)
		} else {
			smallNest.WriteString(`<g clip-path="url(#c)">`)
		}
	}
	smallNest.WriteString(`<rect x="104" y="104" width="16" height="16" fill="#000"/>`)
	smallNest.WriteString(`<rect x="108" y="108" width="12" height="12" fill="#000" stroke="#000" stroke-width="2"/>`)
	for range 18 {
		smallNest.WriteString(`</g>`)
	}
	smallNest.WriteString(`</svg>`)

	vSmall, err := Parse([]byte(smallNest.String()))
	if err != nil {
		t.Fatalf("Parse smallNest failed: %v", err)
	}
	mSmall, statsSmall := vSmall.rasterizeTemplateRegionWithStats(1024, 1024, false, image.Rect(0, 0, 1024, 1024), defaultMaxOffscreenBytes)
	if statsSmall.budgetExceeded {
		t.Fatal("small nested template SVG unexpectedly exceeded offscreen budget")
	}
	if statsSmall.peakOffscreen == 0 || statsSmall.peakOffscreen > 64<<10 {
		t.Fatalf("small nested template peakOffscreen = %d, want in (0, 64 KiB]", statsSmall.peakOffscreen)
	}
	if mSmall.AlphaAt(105, 105).A == 0 || mSmall.AlphaAt(500, 500).A != 0 {
		t.Fatalf("unexpected template pixels: inside=%d outside=%d", mSmall.AlphaAt(105, 105).A, mSmall.AlphaAt(500, 500).A)
	}

	// 2. Full-canvas deep nesting (20 layers over 1024x1024 R8 = 20 MiB > 16 MiB)
	// engages 512x512 tiling with bounded peak memory and seamless tile boundaries.
	var fullNest strings.Builder
	fullNest.WriteString(`<svg viewBox="0 0 1024 1024"><defs><clipPath id="fc"><rect x="10" y="10" width="1004" height="1004"/></clipPath></defs>`)
	const fullDepth = 20
	for i := range fullDepth {
		if i%3 == 0 {
			fullNest.WriteString(`<g clip-path="url(#fc)">`)
		} else {
			fullNest.WriteString(`<g opacity="0.96">`)
		}
	}
	fullNest.WriteString(`<rect x="0" y="0" width="1024" height="1024" fill="#000"/>`)
	fullNest.WriteString(`<rect x="256" y="256" width="512" height="512" fill="#000" fill-opacity="0.5"/>`)
	for range fullDepth {
		fullNest.WriteString(`</g>`)
	}
	fullNest.WriteString(`</svg>`)

	vFull, err := Parse([]byte(fullNest.String()))
	if err != nil {
		t.Fatalf("Parse fullNest failed: %v", err)
	}
	mFull, statsFull := vFull.rasterizeTemplateRegionWithStats(1024, 1024, false, image.Rect(0, 0, 1024, 1024), defaultMaxOffscreenBytes)
	if !statsFull.tiled {
		t.Fatal("expected full-canvas deep nesting template to engage tiling")
	}
	if statsFull.budgetExceeded {
		t.Fatal("tiled deep nesting template exceeded default 64 MiB budget")
	}
	// Shared clipPath mask adds at most one tile-sized alpha buffer alongside fullDepth offscreen layers.
	maxExpectedPeak := (fullDepth + 1) * offscreenTileSize * offscreenTileSize
	if statsFull.peakOffscreen <= 0 || statsFull.peakOffscreen > maxExpectedPeak {
		t.Fatalf("tiled template peakOffscreen = %d, want in (0, %d]", statsFull.peakOffscreen, maxExpectedPeak)
	}
	a, b, c, d := mFull.AlphaAt(511, 511).A, mFull.AlphaAt(512, 511).A, mFull.AlphaAt(511, 512).A, mFull.AlphaAt(512, 512).A
	if a == 0 || a != b || a != c || a != d {
		t.Fatalf("template tile seam mismatch: %d %d %d %d", a, b, c, d)
	}
	if mFull.AlphaAt(5, 5).A != 0 {
		t.Fatalf("expected clipped border outside clipPath to be transparent, got %d", mFull.AlphaAt(5, 5).A)
	}

	// 3. Tight custom budget hits exceeded slow path on leaf fill+stroke, group opacity, and clipPath.
	budgetSVG := `<svg viewBox="0 0 64 64">
  <defs><clipPath id="bc"><rect x="0" y="0" width="64" height="64"/></clipPath></defs>
  <rect x="0" y="0" width="64" height="64" fill="#000" stroke="#000" stroke-width="2" opacity="0.5"/>
  <g opacity="0.5">
    <rect x="0" y="0" width="64" height="64" fill="#000"/>
    <rect x="16" y="16" width="32" height="32" fill="#000"/>
  </g>
  <g clip-path="url(#bc)"><rect x="0" y="0" width="64" height="64" fill="#000"/></g>
</svg>`
	vBudget, err := Parse([]byte(budgetSVG))
	if err != nil {
		t.Fatal(err)
	}
	mCap, statsCap := vBudget.rasterizeTemplateRegionWithStats(64, 64, false, image.Rect(0, 0, 64, 64), 1024)
	if mCap == nil || !statsCap.budgetExceeded || statsCap.peakOffscreen > 1024 {
		t.Fatalf("unexpected tight-budget template stats: nil=%v stats=%+v", mCap == nil, statsCap)
	}

	// 4. shouldTileOffscreenBytes division check avoids int64 overflow at extreme estimates.
	if !shouldTileOffscreenBytes(math.MaxInt64, 8192, 8192, defaultMaxOffscreenBytes) {
		t.Fatal("expected shouldTileOffscreenBytes=true for extreme bytes/pixel on 8192x8192 canvas")
	}
	if shouldTileOffscreenBytes(100, 512, 512, defaultMaxOffscreenBytes) {
		t.Fatal("expected shouldTileOffscreenBytes=false when canvas fits within a single tile")
	}

	// 5. Deep nested <clipPath> DAG on a 4096x4096 canvas (29 layers under default
	// Parse depth limit, and 31 layers under relaxed MaxDepth) engages tiling and
	// stays strictly within the 64 MiB shared offscreen budget (including clip masks).
	for _, tc := range []struct {
		name   string
		layers int
		opts   Options
	}{
		{"default_max_depth_29", 29, Options{}},
		{"relaxed_max_depth_31", 31, Options{MaxDepth: 64}},
	} {
		var clipNest strings.Builder
		clipNest.WriteString(`<svg viewBox="0 0 4096 4096"><defs>`)
		clipNest.WriteString(`<clipPath id="cp0"><rect x="100" y="100" width="3896" height="3896"/></clipPath>`)
		for i := 1; i < tc.layers; i++ {
			fmt.Fprintf(&clipNest, `<clipPath id="cp%d" clip-path="url(#cp%d)"><rect x="100" y="100" width="3896" height="3896"/></clipPath>`, i, i-1)
		}
		fmt.Fprintf(&clipNest, `</defs><rect x="0" y="0" width="4096" height="4096" fill="#000" clip-path="url(#cp%d)"/></svg>`, tc.layers-1)
		var vClip *Vector
		var parseErr error
		if tc.opts == (Options{}) {
			vClip, parseErr = Parse([]byte(clipNest.String()))
		} else {
			vClip, parseErr = ParseWithOptions([]byte(clipNest.String()), tc.opts)
		}
		if parseErr != nil {
			t.Fatalf("%s Parse clipNest failed: %v", tc.name, parseErr)
		}
		tmpl, tmplStats := vClip.rasterizeTemplateRegionWithStats(4096, 4096, false, image.Rect(0, 0, 4096, 4096), defaultMaxOffscreenBytes)
		if tmpl == nil || !tmplStats.tiled || tmplStats.budgetExceeded || tmplStats.peakOffscreen > defaultMaxOffscreenBytes {
			t.Fatalf("%s template stats unexpected: nil=%v stats=%+v", tc.name, tmpl == nil, tmplStats)
		}
		if tmpl.AlphaAt(200, 200).A != 255 || tmpl.AlphaAt(10, 10).A != 0 {
			t.Fatalf("%s template pixels wrong: in=%d out=%d", tc.name, tmpl.AlphaAt(200, 200).A, tmpl.AlphaAt(10, 10).A)
		}
		rgba, rgbaStats := vClip.rasterizeRGBARegionWithStats(4096, 4096, false, vClip.root.children[0].leaf.fillSpec.color, image.Rect(0, 0, 4096, 4096), defaultMaxOffscreenBytes)
		if rgba == nil || !rgbaStats.tiled || rgbaStats.budgetExceeded || rgbaStats.peakOffscreen > defaultMaxOffscreenBytes {
			t.Fatalf("%s rgba stats unexpected: nil=%v stats=%+v", tc.name, rgba == nil, rgbaStats)
		}
		if rgba.RGBAAt(200, 200).A != 255 || rgba.RGBAAt(10, 10).A != 0 {
			t.Fatalf("%s rgba pixels wrong: in=%+v out=%+v", tc.name, rgba.RGBAAt(200, 200), rgba.RGBAAt(10, 10))
		}
	}
}

func TestCSSDeclarationCollapseAndSelectorMerge(t *testing.T) {
	testexcl.Exclusive(t)
	// 1. Repeated declarations within a rule block collapse to <= numCSSProps while preserving !important.
	var declBuf strings.Builder
	declBuf.WriteString("fill: #ff0000 !important; ")
	for i := range 250 {
		fmt.Fprintf(&declBuf, "fill: #%06x; ", i)
	}
	declBuf.WriteString("fill: url(https://example.invalid/x); stroke: #00ff00; stroke: #0000ff;")
	cssText := fmt.Sprintf(".a, .a, .a { %s }", declBuf.String())
	rules, _, err := parseStyleSheet(cssText, 0)
	if err != nil {
		t.Fatalf("parseStyleSheet failed: %v", err)
	}
	if len(rules) != 3 || len(rules[0].decls) != 2 {
		t.Fatalf("unexpected collapsed rules: count=%d decls=%+v", len(rules), rules[0].decls)
	}
	idx := buildCSSIndex(rules)
	if len(idx.rules) != 1 {
		t.Fatalf("expected 3 identical selectors to merge into 1, got %d", len(idx.rules))
	}
	attrs := make(map[string]string)
	impSet := idx.apply(attrs, "rect", "", "a")
	if attrs["fill"] != "#ff0000" || !impSet["fill"] || attrs["stroke"] != "#0000ff" {
		t.Fatalf("unexpected collapsed cascade: attrs=%v imp=%v", attrs, impSet)
	}

	// 2. Declaration limit (256) is still enforced on non-empty entries.
	var overDecls strings.Builder
	for range maxCSSDeclarations + 1 {
		overDecls.WriteString("fill: #000;")
	}
	if _, _, err := parseStyleSheet(".x{"+overDecls.String()+"}", 0); !errors.Is(err, ErrInvalidSVG) {
		t.Fatalf("expected ErrInvalidSVG for > maxCSSDeclarations, got %v", err)
	}

	// 3. Compound selector class order normalizes while distinct specificity (.a.a vs .a) stays separate.
	orderRules, _, err := parseStyleSheet(`
		rect.b.a { fill: #111111; }
		rect.a.b { stroke: #222222; }
		rect.a.a { fill: #333333; }
		rect.a { fill: #444444; }
	`, 0)
	if err != nil {
		t.Fatal(err)
	}
	orderIdx := buildCSSIndex(orderRules)
	if len(orderIdx.rules) != 3 {
		t.Fatalf("expected rect.b.a + rect.a.b to merge while keeping rect.a.a and rect.a distinct, got %d", len(orderIdx.rules))
	}
	// Duplicate class tokens (>16) exercise seenSet dedup slow path without repeating bucket walks.
	manyClasses := strings.Repeat("a ", 20) + "b"
	orderAttrs := make(map[string]string)
	orderIdx.apply(orderAttrs, "rect", "", manyClasses)
	if orderAttrs["fill"] != "#333333" || orderAttrs["stroke"] != "#222222" {
		t.Fatalf("unexpected compound specificity cascade: %v", orderAttrs)
	}

	// 4. Worst-case repeated selectors x repeated declarations x many elements runs linearly.
	var block strings.Builder
	for i := range 200 {
		fmt.Fprintf(&block, "fill: #%06x; ", i)
	}
	block.WriteString("fill: #123456;")
	blockStr := block.String()
	var stressCSSBuf strings.Builder
	for range 1000 {
		stressCSSBuf.WriteString(".a {")
		stressCSSBuf.WriteString(blockStr)
		stressCSSBuf.WriteString("}")
	}
	stressCSS := stressCSSBuf.String()

	var stress strings.Builder
	stress.WriteString(`<svg viewBox="0 0 100 100"><style>`)
	stress.WriteString(stressCSS)
	stress.WriteString(`</style>`)
	for range 2000 {
		stress.WriteString(`<rect class="a" x="0" y="0" width="10" height="10" style="fill:#ff0000;fill:#00ff00"/>`)
	}
	stress.WriteString(`</svg>`)

	stressBytes := []byte(stress.String())
	start := time.Now()
	v, err := ParseWithOptions(stressBytes, Options{MaxBytes: len(stressBytes) + 1})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("stress Parse failed: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("repeated CSS stress parse took %v, expected linear sub-second collapse", elapsed)
	}
	img := v.RasterizeRGBA(100, 100, false, v.root.children[0].leaf.fillSpec.color)
	if img.RGBAAt(2, 2).G != 255 || img.RGBAAt(2, 2).R != 0 {
		t.Fatalf("expected inline collapsed fill #00ff00, got %+v", img.RGBAAt(2, 2))
	}

	// White-box structural collapse check: duplicate declarations collapse to one
	// slot per rule and identical selectors merge into a single indexed rule.
	stressRules, stressCount, err := parseStyleSheet(stressCSS, 0)
	if err != nil {
		t.Fatalf("stress parseStyleSheet failed: %v", err)
	}
	if stressCount != 1000 || len(stressRules) != 1000 {
		t.Fatalf("stress rules = (count=%d len=%d), want (1000, 1000)", stressCount, len(stressRules))
	}
	for i, r := range stressRules {
		if len(r.decls) != 1 || r.decls[0].prop != "fill" || r.decls[0].val != "#123456" || r.decls[0].important {
			t.Fatalf("stress rule %d decls = %+v, want single non-important fill=#123456", i, r.decls)
		}
	}
	stressIdx := buildCSSIndex(stressRules)
	if stressIdx == nil || len(stressIdx.rules) != 1 || len(stressIdx.byClass) != 1 || len(stressIdx.byClass["a"]) != 1 || len(stressIdx.byID) != 0 || len(stressIdx.byTag) != 0 {
		t.Fatalf("stress index not collapsed: %+v", stressIdx)
	}
	fillPID, ok := cssPropIDOf("fill")
	if !ok {
		t.Fatal("cssPropIDOf(fill) returned ok=false")
	}
	for pid, dv := range stressIdx.rules[0].props {
		if pid == fillPID {
			if !dv.set || dv.val != "#123456" || dv.important || dv.order != 999 {
				t.Fatalf("stress fill slot = %+v, want set val=#123456 important=false order=999", dv)
			}
			continue
		}
		if dv.set {
			t.Fatalf("unexpected non-fill slot %d populated: %+v", pid, dv)
		}
	}

	// 5. Large unique class lists reuse a single classSet for both bucket dedup and O(1) matching.
	var bigRules strings.Builder
	var bigClassList strings.Builder
	for i := range 200 {
		fmt.Fprintf(&bigClassList, "c%d ", i)
		fmt.Fprintf(&bigRules, ".c%d.c%d { fill: #%06x; }\n", i, (i+1)%200, 0x001100+i)
	}
	parsedBig, _, err := parseStyleSheet(bigRules.String(), 0)
	if err != nil {
		t.Fatalf("parse bigRules failed: %v", err)
	}
	bigIdx := buildCSSIndex(parsedBig)
	bigStart := time.Now()
	classStr := bigClassList.String()
	for range 200 {
		a := make(map[string]string)
		bigIdx.apply(a, "rect", "", classStr)
		if a["fill"] != "#0011c7" {
			t.Fatalf("big classList cascade fill = %q, want #0011c7", a["fill"])
		}
	}
	bigElapsed := time.Since(bigStart)
	t.Logf("CSS stress timings: parse=%v big_apply=%v", elapsed, bigElapsed)
	if bigElapsed > time.Second {
		t.Fatalf("big classList apply took %v, expected linear O(1) set lookup", bigElapsed)
	}
}

func TestAppendArcCubicLargeRadiusAndDegenerate(t *testing.T) {
	nan := math.NaN()
	inf := math.Inf(1)

	cases := []struct {
		name                string
		x1, y1, rx, ry, rot float64
		largeArc, sweep     bool
		x2, y2              float64
		wantNonEmpty        bool
	}{
		{"huge_radii_small_chord", 0, 0, 1e200, 1e200, 0, false, true, 10, 0, true},
		{"huge_radii_large_chord", 0, 0, 1e200, 1e200, 35, true, false, 1e200, 1e200, true},
		{"radius_upscale_no_overflow", 0, 0, 1e150, 1e150, 0, false, true, 2e150, 2e150, true},
		{"extreme_aspect_fallback", 0, 0, 1e200, 1e-200, 0, false, true, 10, 10, true},
		{"tiny_radius_fallback", 0, 0, 1e-300, 1e-300, 0, false, true, 10, 0, true},
		{"non_finite_input_skipped", 0, 0, nan, 10, 0, false, true, 10, 0, false},
		{"inf_endpoint_skipped", 0, 0, 10, 10, 0, false, true, inf, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var g geometry
			g.moveTo(tc.x1, tc.y1)
			appendArcCubic(&g, tc.x1, tc.y1, tc.rx, tc.ry, tc.rot, tc.largeArc, tc.sweep, tc.x2, tc.y2)
			if tc.wantNonEmpty && len(g.ops) < 2 {
				t.Fatalf("expected emitted geometry, got ops=%v", g.ops)
			}
			if !tc.wantNonEmpty && len(g.ops) != 1 {
				t.Fatalf("expected invalid arc skipped, got ops=%v", g.ops)
			}
			for i, v := range g.args {
				if !finite64(v) {
					t.Fatalf("arg[%d] is non-finite: %v (args=%v)", i, v, g.args)
				}
			}
			if tc.name == "huge_radii_small_chord" && (len(g.ops) != 2 || g.ops[1] != opLine || g.args[2] != 10 || g.args[3] != 0) {
				t.Fatalf("expected minor huge-radius small-chord arc to degrade cleanly to lineTo(10,0), got ops=%v args=%v", g.ops, g.args)
			}
		})
	}
}
