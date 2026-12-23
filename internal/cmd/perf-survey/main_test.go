package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParsePprofTop(t *testing.T) {
	out := `File: ui.test
Type: alloc_space
Showing nodes accounting for 687584B, 97.90% of 702320B total
      flat  flat%   sum%        cum   cum%
   317760B 45.24% 45.24%    317760B 45.24%  github.com/linuxsong/ambi/ui.(*builder).node /src/ambi/ui/build.go (inline)
    100B 0.01% 45.25%    100B 0.01%  github.com/linuxsong/ambi/ui.(*DivElement).paintLayers /src/ambi/ui/paint_layers.go (partial-inline)
    -1024B -0.15% 45.09%     -1024B -0.15%  github.com/linuxsong/ambi/ui.appendRows[go.shape.struct { a int; b string }] /src/ambi/ui/list.go
`
	top, err := parsePprofTop(out, "/src/ambi")
	if err != nil {
		t.Fatal(err)
	}
	if top.shown != 687584 || top.total != 702320 {
		t.Errorf("shown, total = %v, %v, want 687584, 702320", top.shown, top.total)
	}
	want := []pprofRow{
		{317760, "github.com/linuxsong/ambi/ui.(*builder).node", "ui/build.go"},
		{100, "github.com/linuxsong/ambi/ui.(*DivElement).paintLayers", "ui/paint_layers.go"},
		{-1024, "github.com/linuxsong/ambi/ui.appendRows[go.shape.struct { a int; b string }]", "ui/list.go"},
	}
	if len(top.rows) != len(want) {
		t.Fatalf("rows = %+v, want %+v", top.rows, want)
	}
	for i := range want {
		if top.rows[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, top.rows[i], want[i])
		}
	}

	objects := "Showing nodes accounting for 40, 90% of 44 total\n flat flat% sum% cum cum%\n 40 90.91% 90.91% 40 90.91%  p.f /src/ambi/a.go\n"
	if top, err := parsePprofTop(objects, "/src/ambi"); err != nil || top.total != 44 || top.rows[0].flat != 40 {
		t.Errorf("objects: %+v, %v", top, err)
	}
	// Under -base, a net that cancels out across stacks shows as a small
	// or negative sum of a large total of absolute values.
	diff := "Showing nodes accounting for -2048B, 0.85% of 240000B total\n"
	if top, err := parsePprofHeader(diff); err != nil || top.shown != -2048 || top.total != 240000 {
		t.Errorf("diff: %+v, %v", top, err)
	}
	for _, bad := range []string{
		"flat flat% sum% cum cum%\n 1B 1% 1% 1B 1%  p.f /a.go\n",
		"Showing nodes accounting for 1, 1% of 1.2k total\n",
		"Showing nodes accounting for 1.2k, 1% of 2 total\n",
		"Showing nodes accounting for 1 of 2 total\n",
		"Showing nodes accounting for 1, 1% of 2 total\n flat flat% sum% cum cum%\n 1.2k 1% 1% 1 1%  p.f /a.go\n",
	} {
		if _, err := parsePprofTop(bad, "/"); err == nil {
			t.Errorf("parsePprofTop(%q) did not fail", bad)
		}
	}
}

func TestDisagreement(t *testing.T) {
	for _, c := range []struct {
		profile, benchmem float64
		want              string // "", "above" or "below"
	}{
		{100_000, 110_000, ""},      // 10% below
		{110_000, 100_000, ""},      // 10% above
		{110_001, 100_000, "above"}, // just over 10%
		{89_999, 100_000, "below"},
		{3024, 2000, ""}, // 51% but 1024 B
		{3025, 2000, "above"},
		{-1100, 0, "below"},
		{30_127, 32_097, ""},
		{233_794, 32_097, "above"},
	} {
		got := disagreement(&leaf{bytes: c.profile, benchBytes: c.benchmem})
		if prefix, _, _ := strings.Cut(got, ":"); prefix != c.want {
			t.Errorf("disagreement(%v, %v) = %q, want %q", c.profile, c.benchmem, got, c.want)
		}
	}
}

func TestFormatNetValues(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{formatBytes(-0.3), "0 B"},
		{formatBytes(-0.6), "-1 B"},
		{formatCount(-0.04), "0.0"},
		{percent(-0.04, 100), "0.0%"},
		{percent(-0.06, 100), "-0.1%"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestModuleOf(t *testing.T) {
	for file, want := range map[string]string{
		"ui/build_test.go":                 moduleApp,
		"internal/loads/trading/a.go":      moduleApp,
		"examples/todo/main.go":            moduleApp,
		"ui/textword.go":                   moduleText,
		"internal/text/shape.go":           moduleText,
		"ui/incremental_layout.go":         moduleLayout,
		"ui/paint_text.go":                 modulePaint,
		"internal/scene/scene.go":          modulePaint,
		"ui/semantics_tree.go":             moduleSemantics,
		"internal/platform/accesskit/a.go": moduleSemantics,
		"internal/platform/mac/a.go":       modulePlatform,
		"ui/headless.go":                   modulePlatform,
		"chart/line.go":                    moduleChart,
		"ui/element.go":                    moduleBuild,
		"internal/cldr/plural.go":          moduleOther,
		"":                                 moduleOther,
	} {
		if got := moduleOf(file); got != want {
			t.Errorf("moduleOf(%q) = %s, want %s", file, got, want)
		}
	}
}

func TestGroupOf(t *testing.T) {
	for name, want := range map[string]string{
		"BenchmarkHoverFrame":                groupFrame,
		"BenchmarkHoverFrame/rows=100":       groupFrame,
		"BenchmarkSVGParseLucide":            groupNonFrame,
		"BenchmarkImageSourceColdDecode/png": groupNonFrame,
		"BenchmarkRegisterFont":              groupNonFrame,
		"BenchmarkCFHTML64KiB":               groupNonFrame,
		"BenchmarkScroll/Parse":              groupFrame, // only the top level counts
		"BenchmarkRegisterFontFamilyHandle":  groupFrame,
	} {
		if got := groupOf(name); got != want {
			t.Errorf("groupOf(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestBenchPattern(t *testing.T) {
	p := benchPattern("BenchmarkA/rows=10(x)")
	re := regexp.MustCompile(`^\^BenchmarkA\$/\^rows=10\\\(x\\\)\$$`)
	if !re.MatchString(p) {
		t.Errorf("benchPattern = %q", p)
	}
}

func TestShortName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"github.com/linuxsong/ambi/ui.(*nodePages[go.shape.d3aed1ffffffffffff]).take", "ui.(*nodePages[go.shape.d3aed1]).take"},
		{"github.com/linuxsong/ambi/internal/text.(*lru[go.shape.struct { a string; b [2]int; c string; d string },go.shape.*uint8]).putSized", "internal/text.(*lru[…]).putSized"},
		{"github.com/linuxsong/ambi/internal/text.newByteLRU[go.shape.struct { s string; st Style; opt LayoutOptions },go.shape.*uint8]", "internal/text.newByteLRU[…]"},
		{"ui.f[", "ui.f["},
	} {
		if got := shortName(c.in); got != c.want {
			t.Errorf("shortName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseBenchOutput(t *testing.T) {
	out := `goos: darwin
BenchmarkA
BenchmarkA/x
BenchmarkA/x-18         	      10	    519334 ns/op	 1541224 B/op	    4886 allocs/op
BenchmarkA/y
    bench_test.go:12: no system font
--- SKIP: BenchmarkA/y
    bench_test.go:12: no system font
BenchmarkB
--- FAIL: BenchmarkB/z-18
--- FAIL: BenchmarkB
BenchmarkC-180  	       1	       100 ns/op
`
	b := parseBenchOutput(out, 18)
	if r := b.results["BenchmarkA/x"]; r == nil || r.n != 10 || r.bytes != 1541224 || r.allocs != 4886 {
		t.Errorf("BenchmarkA/x = %+v", r)
	}
	if got := b.skipped["BenchmarkA/y"]; got != "bench_test.go:12: no system font" {
		t.Errorf("skip reason = %q", got)
	}
	if !b.failed["BenchmarkB/z"] || !b.failed["BenchmarkB"] || !b.hasChild("BenchmarkB") || b.hasChild("BenchmarkB/z") {
		t.Errorf("failures = %v, order = %v", b.failed, b.order)
	}
	if b.results["BenchmarkC-180"] == nil {
		t.Errorf("a -180 suffix lost more than -18: %v", b.order)
	}
}

func TestParseFootprint(t *testing.T) {
	var s memSample
	// footprint's dirty already includes swapped, so the categories must
	// not add it again.
	err := parseFootprint(&s, []byte(`{"bytes per unit": 1, "processes": [{"footprint": 100,
		"categories": {"IOKit": {"dirty": 30, "swapped": 2, "clean": 5, "regions": 3}},
		"auxiliary": {"phys_footprint": 120, "phys_footprint_peak": 150}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.footprint != 120 || s.peak != 150 || s.categories["IOKit"] != (memCategory{30, 2, 5, 3}) {
		t.Errorf("sample = %+v", s)
	}
	if err := parseFootprint(&s, []byte(`{"processes": []}`)); err == nil {
		t.Error("no processes did not fail")
	}
}

func TestParseSmapsRollup(t *testing.T) {
	var s memSample
	err := parseSmapsRollup(&s, []byte("55d0-7ffc ---p 00000000 00:00 0  [rollup]\nRss:              2048 kB\nPss:              1024 kB\nSwap:                0 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s.footprint != 2<<20 || s.categories["Pss"].bytes != 1<<20 {
		t.Errorf("sample = %+v", s)
	}
}

func TestParseMetricsCSV(t *testing.T) {
	csv := "t_s,/gc/heap/live:bytes,/gc/heap/goal:bytes,/gc/cycles/total:gc-cycles,/memory/classes/total:bytes,/memory/classes/heap/released:bytes\n" +
		"1.000,10,20,3,100,10\n" +
		"2.000,11,20,4,110,10\n" +
		"3.000,12,20,4,120,10\n" +
		"4.0"
	s := memSample{footprint: 150}
	if err := parseMetricsCSV(&s, []byte(csv)); err != nil {
		t.Fatal(err)
	}
	if s.metricsAt != 3 || s.live != 12 || s.goHeld != 110 || s.nonGo != 40 || s.gcCycles != 4 || math.Abs(s.sinceGC-1) > 1e-9 {
		t.Errorf("sample = %+v", s)
	}
	clamped := memSample{footprint: 80}
	if err := parseMetricsCSV(&clamped, []byte(csv)); err != nil {
		t.Fatal(err)
	}
	if clamped.nonGo != 0 {
		t.Errorf("nonGo = %v, want 0 when goHeld exceeds footprint", clamped.nonGo)
	}
}

func TestCrossOSPprofAndPathHelpers(t *testing.T) {
	if got := binarySuffix("windows"); got != ".exe" {
		t.Fatalf("binarySuffix(windows) = %q, want .exe", got)
	}
	if got := binarySuffix("linux"); got != "" {
		t.Fatalf("binarySuffix(linux) = %q, want empty", got)
	}
	if got := normalizePath(`\\srv\share\ambi\ui\..\ui\build.go`); got != "//srv/share/ambi/ui/build.go" {
		t.Fatalf("normalizePath UNC = %q", got)
	}
	cases := []struct {
		name string
		root string
		row  string
		want pprofRow
	}{
		{
			name: "posix root with spaces",
			root: "/Users/dev/My Repo/ambi",
			row:  `pkg.Fn[go.shape.struct { a int }] /Users/dev/My Repo/ambi/ui/build.go (inline)`,
			want: pprofRow{16, "pkg.Fn[go.shape.struct { a int }]", "ui/build.go"},
		},
		{
			name: "windows drive case-insensitive backslash",
			root: `C:\Work\Ambi`,
			row:  `pkg.Fn c:\Work\Ambi\internal\gpu\batch.go`,
			want: pprofRow{16, "pkg.Fn", "internal/gpu/batch.go"},
		},
		{
			name: "windows non-drive case mismatch stays unstripped",
			root: `C:\Work\İmbi`,
			row:  `pkg.Fn c:\Work\imbi\internal\gpu\batch.go`,
			want: pprofRow{16, "pkg.Fn", "c:/Work/imbi/internal/gpu/batch.go"},
		},
		{
			name: "double slash after root trimmed",
			root: "/src/ambi",
			row:  `pkg.Fn /src/ambi//ui/build.go`,
			want: pprofRow{16, "pkg.Fn", "ui/build.go"},
		},
		{
			name: "windows root with spaces",
			root: `D:\My Repos\ambi`,
			row:  `pkg.Fn D:\My Repos\ambi\ui\layout.go`,
			want: pprofRow{16, "pkg.Fn", "ui/layout.go"},
		},
		{
			name: "fallback windows drive outside root",
			root: `C:\Other`,
			row:  `pkg.Fn D:\External\lib.go`,
			want: pprofRow{16, "pkg.Fn", "D:/External/lib.go"},
		},
		{
			name: "fallback UNC outside root",
			root: "/src/ambi",
			row:  `pkg.Fn \\server\share\pkg\a.go`,
			want: pprofRow{16, "pkg.Fn", "//server/share/pkg/a.go"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := "Showing nodes accounting for 16B, 100% of 16B total\n      flat  flat%   sum%        cum   cum%\n       16B 100% 100% 16B 100%  " + tc.row + "\n"
			top, err := parsePprofTop(out, tc.root)
			if err != nil {
				t.Fatal(err)
			}
			if len(top.rows) != 1 || top.rows[0] != tc.want {
				t.Fatalf("got %+v, want %+v", top.rows, tc.want)
			}
		})
	}
	// Symlink root fallback (skip only if OS rejects symlinks).
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	linkDir := filepath.Join(dir, "link")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err == nil {
		resolved, err := filepath.EvalSymlinks(linkDir)
		if err != nil {
			t.Fatal(err)
		}
		out := "Showing nodes accounting for 16B, 100% of 16B total\n      flat  flat%   sum%        cum   cum%\n       16B 100% 100% 16B 100%  pkg.Fn " + filepath.Join(resolved, "ui", "a.go") + "\n"
		top, err := parsePprofTop(out, linkDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(top.rows) != 1 || top.rows[0].file != "ui/a.go" {
			t.Fatalf("symlink root got %+v, want ui/a.go", top.rows)
		}
	}
}

func TestSlugCollisionResistanceAndLengthCap(t *testing.T) {
	if slug("a/b") == slug("a_b") {
		t.Fatal("a/b collided with a_b")
	}
	if slug("x=1") == slug("x:1") {
		t.Fatal("x=1 collided with x:1")
	}
	if slug("CaseA") == slug("casea") {
		t.Fatal("case variants collided")
	}
	if slug("a.b", "c") == slug("a", "b.c") {
		t.Fatal("segment boundary collided")
	}
	d1, d2 := slug("pkg", "BenchmarkFoo"), slug("pkg", "BenchmarkFoo")
	if d1 != d2 {
		t.Fatal("slug is not deterministic")
	}
	longA := strings.Repeat("x", 150) + "A"
	longB := strings.Repeat("x", 150) + "B"
	sa, sb := slug(longA), slug(longB)
	if sa == sb {
		t.Fatal("long names with same prefix collided")
	}
	if len(sa) > 96+1+16 || len(sb) > 96+1+16 {
		t.Fatalf("slug exceeded max length: %d, %d", len(sa), len(sb))
	}
}

func TestParseSmapsRollupIncludesSwapAndSummaryText(t *testing.T) {
	var s memSample
	err := parseSmapsRollup(&s, []byte("Rss: 2048 kB\nPss: 1024 kB\nSwap: 512 kB\nPrivate_Dirty: 256 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s.footprint != (2048+512)*1024 {
		t.Fatalf("footprint = %v, want %d", s.footprint, (2048+512)*1024)
	}
	if s.categories["Rss"].bytes != 2048*1024 || s.categories["Swap"].bytes != 512*1024 || s.categories["Private_Dirty"].bytes != 256*1024 {
		t.Fatalf("categories missing expected fields: %+v", s.categories)
	}
	var buf bytes.Buffer
	writeMemorySummary(&buf, memOptions{at: []time.Duration{time.Second}, n: 1}, nil, nil, nil, nil)
	if !strings.Contains(buf.String(), "lower bound") {
		t.Fatalf("summary lacks lower bound wording:\n%s", buf.String())
	}
	if runtime.GOOS == "linux" && !strings.Contains(buf.String(), "Rss + Swap (/proc/<pid>/smaps_rollup)") {
		t.Fatalf("linux summary lacks Rss + Swap label:\n%s", buf.String())
	}
}

func TestStartupFailure(t *testing.T) {
	dir := t.TempDir()
	ok, bad := filepath.Join(dir, "ok.txt"), filepath.Join(dir, "bad.txt")
	os.WriteFile(ok, []byte("INFO ambi GPU adapter name=\"Apple M5 Pro\" backend=Metal\n"), 0o644)
	os.WriteFile(bad, []byte("ambi: ui: gpu library: gpu: wgpu-native v29.0.1.1 library not found; set AMBI_WGPU_LIB\n"), 0o644)
	if got := startupFailure(ok); got != "" {
		t.Errorf("startupFailure(ok) = %q", got)
	}
	if got := startupFailure(bad); !strings.Contains(got, "fetch-wgpu.sh") {
		t.Errorf("startupFailure(bad) = %q", got)
	}
	if got := startupFailure(filepath.Join(dir, "missing.txt")); got != "" {
		t.Errorf("startupFailure(missing) = %q", got)
	}
}
