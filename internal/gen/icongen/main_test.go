package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testRoot = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">`

func svg(body string) []byte { return []byte(testRoot + body + "</svg>") }

func convertBody(t *testing.T, body string) shape {
	t.Helper()
	s, err := convertSVG(svg(body))
	if err != nil {
		t.Fatalf("convertSVG(%s): %v", body, err)
	}
	return s
}

func TestIconGenUpToDate(t *testing.T) {
	out, err := generate("lucide")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		path     string
		want     []byte
		optional bool
	}{
		{"../../text/icons_gen.go", out.text, false},
		{"../../../ui/icon_gen.go", out.ui, true},
	} {
		got, err := os.ReadFile(f.path)
		if err != nil {
			if f.optional {
				if _, statErr := os.Stat(filepath.Dir(f.path)); errors.Is(statErr, os.ErrNotExist) {
					t.Logf("skipping %s check while %s is removed during next transition", f.path, filepath.Dir(f.path))
					continue
				}
			}
			t.Fatal(err)
		}
		if !bytes.Equal(got, f.want) {
			t.Errorf("%s is out of date; run go generate ./internal/text", f.path)
		}
	}
}

func TestRunSkipsDefaultUIOnlyWhenDirMissing(t *testing.T) {
	lucideDir, err := filepath.Abs("lucide")
	if err != nil {
		t.Fatal(err)
	}
	want, err := generate(lucideDir)
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	textDir := filepath.Join(root, "internal", "text")
	if err := os.MkdirAll(textDir, 0o755); err != nil {
		t.Fatal(err)
	}
	textPath := filepath.Join(textDir, "icons_gen.go")
	if err := os.WriteFile(textPath, want.text, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(textDir)

	// 1. Default -ui with missing ../../ui skips UI check/write while keeping icons_gen.go verified.
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, false, true); err != nil {
		t.Fatalf("default missing ui/ dir should skip check: %v", err)
	}
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, false, false); err != nil {
		t.Fatalf("default missing ui/ dir should skip write: %v", err)
	}

	// 2. Explicit -ui pointing to a missing dir must fail strictly even if it equals defaultUIOut.
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, true, true); err == nil {
		t.Fatal("explicit -ui with missing dir must fail check")
	}

	// 3. Default -ui when ../../ui exists but icon_gen.go is missing must fail -check.
	uiDir := filepath.Join(root, "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, false, true); err == nil {
		t.Fatal("existing ui/ dir with missing icon_gen.go must fail check")
	}
	// Writing succeeds once ui/ exists and subsequent -check passes.
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, false, false); err != nil {
		t.Fatalf("write with existing ui/ dir failed: %v", err)
	}
	if err := run(lucideDir, "icons_gen.go", defaultUIOut, false, true); err != nil {
		t.Fatalf("check after write with existing ui/ dir failed: %v", err)
	}
}

func TestIconGenDeterministic(t *testing.T) {
	a, err := generate("lucide")
	if err != nil {
		t.Fatal(err)
	}
	b, err := generate("lucide")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.text, b.text) || !bytes.Equal(a.ui, b.ui) {
		t.Error("two runs produced different output")
	}
}

// sh builds a shape from its commands and their arguments.
func sh(ops string, args ...float64) shape { return shape{ops: ops, args: args} }

func TestConvertArcFlags(t *testing.T) {
	// A radius-5 arc over a 6-unit chord has its center 4 units above or
	// below the chord; the flags pick the center and the direction.
	tests := []struct {
		flags          string
		cy, sweepAngle float64
	}{
		{"0 1", 4, 73.7398},
		{"1 0", 4, -286.2602},
		{"0 0", -4, -73.7398},
		{"1 1", -4, 286.2602},
	}
	for _, tc := range tests {
		s := convertBody(t, `<path d="M0 0A5 5 0 `+tc.flags+` 6 0"/>`)
		if want := sh("MA", 0, 0, 3, tc.cy, 5, tc.sweepAngle, 6, 0); !reflect.DeepEqual(s, want) {
			t.Errorf("flags %s: got %+v, want %+v", tc.flags, s, want)
		}
	}
	// A radius too small for the chord grows to half of it (SVG F.6.6).
	s := convertBody(t, `<path d="M0 0a1 1 0 0 1 6 0"/>`)
	if want := sh("MA", 0, 0, 3, 0, 3, 180, 6, 0); !reflect.DeepEqual(s, want) {
		t.Errorf("small radius: got %+v, want %+v", s, want)
	}
}

func TestConvertEllipticalArcToCubics(t *testing.T) {
	// Half of a 4x2 ellipse becomes two quarter cubics with control arms of
	// 4/3·tan(π/8) times the radii.
	s := convertBody(t, `<path d="M0 0A4 2 0 0 1 8 0"/>`)
	want := sh("MCC", 0, 0,
		0, -1.1046, 1.7909, -2, 4, -2,
		6.2091, -2, 8, -1.1046, 8, 0)
	if !reflect.DeepEqual(s, want) {
		t.Errorf("got %+v, want %+v", s, want)
	}
	// A rotated circle is still drawn with cubics.
	if s := convertBody(t, `<path d="M0 0A3 3 45 0 1 6 0"/>`); s.ops != "MCC" {
		t.Errorf("rotated arc: got %+v, want two cubics", s)
	}
}

func TestConvertRect(t *testing.T) {
	s := convertBody(t, `<rect x="3" y="3" width="18" height="18" rx="2"/>`)
	want := sh("MLALALALAZ", 5, 3,
		19, 3, 19, 5, 2, 90, 21, 5,
		21, 19, 19, 19, 2, 90, 19, 21,
		5, 21, 5, 19, 2, 90, 3, 19,
		3, 5, 5, 5, 2, 90, 5, 3)
	if !reflect.DeepEqual(s, want) {
		t.Errorf("rounded rect: got %+v, want %+v", s, want)
	}

	s = convertBody(t, `<rect x="2" y="4" width="6" height="3"/>`)
	if want := sh("MLLLZ", 2, 4, 8, 4, 8, 7, 2, 7); !reflect.DeepEqual(s, want) {
		t.Errorf("square rect: got %+v, want %+v", s, want)
	}

	// Radii are clamped to half the size, which leaves no straight edges.
	s = convertBody(t, `<rect x="3" y="3" width="4" height="4" ry="9"/>`)
	if s.ops != "MAAAAZ" || s.args[4] != 2 {
		t.Errorf("clamped rect: got %+v, want four radius-2 arcs", s)
	}
}

func TestConvertCircles(t *testing.T) {
	s := convertBody(t, `<circle cx="12" cy="12" r="10"/><circle cx="12" cy="17" r=".5" fill="currentColor"/>`)
	if want := sh("OO", 12, 12, 10, 12, 17, 0.5); !reflect.DeepEqual(s, want) {
		t.Errorf("got %+v, want %+v", s, want)
	}
}

func TestConvertPaths(t *testing.T) {
	tests := []struct {
		d    string
		want shape
	}{
		{"M3 3h4v4H3z", sh("MLLLZ", 3, 3, 7, 3, 7, 7, 3, 7)},
		{"M1 1 2 2 3 1", sh("MLL", 1, 1, 2, 2, 3, 1)},
		{"m1 1 1 1l1-1", sh("MLL", 1, 1, 2, 2, 3, 1)},
		{"M12 8h.01", sh("ML", 12, 8, 12.01, 8)},
		{"M2 2h2zm1 1h1", sh("MLZML", 2, 2, 4, 2, 3, 3, 4, 3)},
		{"M1 1C2 1 3 2 3 3c0 1 1 2 2 2", sh("MCC", 1, 1, 2, 1, 3, 2, 3, 3, 3, 4, 4, 5, 5, 5)},
		{"M2 2Q4 0 6 2q2 2 4 0", sh("MQQ", 2, 2, 4, 0, 6, 2, 8, 4, 10, 2)},
		{"M1 1h2a1 1 0 0 1 1 1v2", sh("MLAL", 1, 1, 3, 1, 3, 2, 1, 90, 4, 2, 4, 4)},
		// A move-to draws nothing by itself; after Z, drawing starts a new
		// subpath at the closed one's start (SVG 1.1 §8.3.3).
		{"M1 1M2 2h1M5 5", sh("ML", 2, 2, 3, 2)},
		{"M1 1h1zh1", sh("MLZML", 1, 1, 2, 1, 1, 1, 2, 1)},
	}
	for _, tc := range tests {
		s := convertBody(t, `<path d="`+tc.d+`"/>`)
		if !reflect.DeepEqual(s, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.d, s, tc.want)
		}
	}
	s := convertBody(t, `<line x1="4" y1="5" x2="10" y2="5"/>`)
	if want := sh("ML", 4, 5, 10, 5); !reflect.DeepEqual(s, want) {
		t.Errorf("line: got %+v, want %+v", s, want)
	}
}

func TestWriteShapeSubpathPerLine(t *testing.T) {
	var b bytes.Buffer
	writeShape(&b, sh("MLZOML", 1, 2, 3, 4, 5, 6, 0.5, 7, 8, 9, 10))
	want := "ops: \"MLZOML\",\nargs: []float32{\n1, 2, 3, 4, \n5, 6, 0.5, \n7, 8, 9, 10, \n},\n"
	if got := b.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestConvertRejectsUnsupported(t *testing.T) {
	tests := []struct {
		name, body, err string
	}{
		{"polyline", `<polyline points="1 1 2 2"/>`, "unsupported element"},
		{"polygon", `<polygon points="1 1 2 2 3 1"/>`, "unsupported element"},
		{"ellipse", `<ellipse cx="12" cy="12" rx="4" ry="2"/>`, "unsupported element"},
		{"group", `<g><path d="M1 1h2"/></g>`, "unsupported element"},
		{"transform", `<path d="M1 1h2" transform="rotate(45)"/>`, "unsupported attribute transform"},
		{"class", `<circle cx="1" cy="1" r="1" class="x"/>`, "unsupported attribute class"},
		{"S", `<path d="M1 1C2 1 3 2 3 3S5 4 6 6"/>`, "unsupported path command 'S'"},
		{"s", `<path d="M1 1C2 1 3 2 3 3s2 1 3 3"/>`, "unsupported path command 's'"},
		{"T", `<path d="M1 1Q2 0 3 1T5 1"/>`, "unsupported path command 'T'"},
		{"t", `<path d="M1 1Q2 0 3 1t2 0"/>`, "unsupported path command 't'"},
		{"fill", `<circle cx="1" cy="1" r="1" fill="red"/>`, "unsupported fill"},
		{"large filled circle", `<circle cx="5" cy="5" r="2" fill="currentColor"/>`, "unsupported fill"},
		{"filled circle wider than a thin stroke", `<circle cx="5" cy="5" r="1" fill="currentColor"/>`, "unsupported fill"},
		{"rect radii", `<rect x="1" y="1" width="4" height="4" rx="1" ry="2"/>`, "unsupported corner radii"},
		{"zero-length segment", `<path d="M1 1h0"/>`, "zero-length segment"},
		{"zero-length subpath", `<path d="M1 1z"/>`, "zero-length subpath"},
		{"precision", `<path d="M1 1h1.0001"/>`, "more than three decimals"},
		{"exponent", `<path d="M1 1h1e1"/>`, "unsupported exponent"},
		{"no command", `<path d="1 1h1"/>`, "does not start with a command"},
		{"after Z", `<path d="M1 1h1z 2 2"/>`, "after Z"},
		{"text", `hello`, "unsupported text"},
	}
	for _, tc := range tests {
		_, err := convertSVG(svg(tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: error %v, want one containing %q", tc.name, err, tc.err)
		}
	}
	for _, root := range []string{
		strings.Replace(testRoot, `stroke-width="2"`, `stroke-width="1.5"`, 1),
		strings.Replace(testRoot, ` fill="none"`, ``, 1),
		strings.Replace(testRoot, `<svg `, `<svg class="x" `, 1),
	} {
		if _, err := convertSVG([]byte(root + `<path d="M1 1h2"/></svg>`)); err == nil {
			t.Errorf("root %s: no error", root)
		}
	}
}

func TestLucideAliases(t *testing.T) {
	set, err := loadLucide("lucide")
	if err != nil {
		t.Fatal(err)
	}
	icon, err := set.resolve("bold")
	if err != nil {
		t.Fatal(err)
	}
	if icon.name != "letter-b" {
		t.Errorf("bold resolves to %s, want letter-b", icon.name)
	}
	if _, err := set.resolve("no-such-icon"); err == nil {
		t.Error("unknown icon resolved")
	}
}

func TestLoadLucideRejectsStrayInputs(t *testing.T) {
	write := func(t *testing.T, files map[string]string) string {
		dir := t.TempDir()
		for name, data := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	icon := string(svg(`<path d="M1 1h2"/>`))
	tests := []struct {
		name  string
		files map[string]string
		err   string
	}{
		{"license", map[string]string{"a.svg": icon, "a.json": `{}`}, "missing LICENSE"},
		{"stray file", map[string]string{"LICENSE": "", "a.svg": icon, "a.json": `{}`, "notes.txt": ""}, "unexpected file"},
		{"missing json", map[string]string{"LICENSE": "", "a.svg": icon}, "missing a.json"},
		{"missing svg", map[string]string{"LICENSE": "", "a.json": `{}`}, "no matching a.svg"},
		{"alias is icon", map[string]string{"LICENSE": "", "a.svg": icon, "a.json": `{"aliases":[{"name":"b"}]}`, "b.svg": icon, "b.json": `{}`}, "also an icon name"},
	}
	for _, tc := range tests {
		_, err := loadLucide(write(t, tc.files))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: error %v, want one containing %q", tc.name, err, tc.err)
		}
	}
}

func TestCamelCase(t *testing.T) {
	for in, want := range map[string]string{
		"x":                          "X",
		"octagon-x":                  "OctagonX",
		"code-xml":                   "CodeXML",
		"undo-2":                     "Undo2",
		"triangle-exclamation-point": "TriangleExclamationPoint",
		"circle-question-mark":       "CircleQuestionMark",
	} {
		if got := camelCase(in); got != want {
			t.Errorf("camelCase(%q) = %q, want %q", in, got, want)
		}
	}
}
