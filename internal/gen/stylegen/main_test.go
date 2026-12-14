package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func generateTestSrc(t *testing.T, src string) (string, error) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "style.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out, err := generateFromAST(fset, f)
	return string(out), err
}

func TestStylegenDirectives(t *testing.T) {
	src := `package ui

type Style struct{}

// Normal copies to every target.
func (s *Style) Normal() *Style { return s }

// OnlyText is restricted to TextElement and DivElement.
//stylegen:only=TextElement,DivElement
func (s *Style) OnlyText() *Style { return s }

// SkipPopover excludes PopoverElement.
//stylegen:skip=PopoverElement
func (s *Style) SkipPopover() *Style { return s }

//stylegen:only=TextElement
func (s *Style) DirectiveOnly() *Style { return s }
`
	out, err := generateTestSrc(t, src)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if strings.Contains(out, "stylegen:") {
		t.Fatalf("directive leaked into generated file:\n%s", out)
	}
	for _, want := range []string{
		"func (e *DivElement) Normal() *DivElement",
		"func (e *TextElement) Normal() *TextElement",
		"func (e *PopoverElement) Normal() *PopoverElement",
		"func (e *DivElement) OnlyText() *DivElement",
		"func (e *TextElement) OnlyText() *TextElement",
		"func (e *DivElement) SkipPopover() *DivElement",
		"func (e *TextElement) SkipPopover() *TextElement",
		"func (e *TextElement) DirectiveOnly() *TextElement",
		"// DirectiveOnly forwards to Style.DirectiveOnly.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("generated output missing %q", want)
		}
	}
	for _, forbid := range []string{
		"func (e *ButtonElement) OnlyText()",
		"func (e *PopoverElement) OnlyText()",
		"func (e *PopoverElement) SkipPopover()",
		"func (e *DivElement) DirectiveOnly()",
	} {
		if strings.Contains(out, forbid) {
			t.Errorf("generated output unexpectedly contains %q", forbid)
		}
	}
}

func TestStylegenDirectiveErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "unknown directive",
			src: `package ui
type Style struct{}
//stylegen:allow=TextElement
func (s *Style) Foo() *Style { return s }
`,
		},
		{
			name: "missing equals",
			src: `package ui
type Style struct{}
//stylegen:only
func (s *Style) Foo() *Style { return s }
`,
		},
		{
			name: "unknown target",
			src: `package ui
type Style struct{}
//stylegen:only=UnknownElement
func (s *Style) Foo() *Style { return s }
`,
		},
		{
			name: "empty target list",
			src: `package ui
type Style struct{}
//stylegen:skip= ,
func (s *Style) Foo() *Style { return s }
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := generateTestSrc(t, tc.src); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestStylegenOnlyWithSkip(t *testing.T) {
	src := `package ui

type Style struct{}

// Both combined narrows only by skip.
//stylegen:only=DivElement,TextElement
//stylegen:skip=DivElement
func (s *Style) Combo() *Style { return s }
`
	out, err := generateTestSrc(t, src)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !strings.Contains(out, "func (e *TextElement) Combo()") {
		t.Fatalf("expected TextElement.Combo in output")
	}
	if strings.Contains(out, "func (e *DivElement) Combo()") {
		t.Fatalf("DivElement.Combo should be skipped")
	}
}

func TestStylegenVariadic(t *testing.T) {
	src := `package ui

type Style struct{}
type GridTrack struct{}

// GridColumns sets column tracks.
//stylegen:only=DivElement
func (s *Style) GridColumns(tracks ...GridTrack) *Style { return s }
`
	out, err := generateTestSrc(t, src)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	wantSig := "func (e *DivElement) GridColumns(tracks ...GridTrack) *DivElement"
	wantCall := "e.styleRef().GridColumns(tracks...)"
	if !strings.Contains(out, wantSig) || !strings.Contains(out, wantCall) {
		t.Fatalf("variadic forwarding missing:\n%s", out)
	}
	if strings.Contains(out, "func (e *TextElement) GridColumns(") {
		t.Fatalf("DivElement-only variadic leaked onto TextElement:\n%s", out)
	}
}

func TestWriteFileIfChangedPreservesModTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "style_gen.go")
	initial := []byte("// generated\n")
	changed, err := writeFileIfChanged(path, initial)
	if err != nil || !changed {
		t.Fatalf("initial write: changed=%v err=%v", changed, err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	changed, err = writeFileIfChanged(path, initial)
	if err != nil || changed {
		t.Fatalf("identical write: changed=%v err=%v", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("mtime changed on identical content: got %v, want %v", info.ModTime(), past)
	}

	updated := []byte("// generated v2\n")
	changed, err = writeFileIfChanged(path, updated)
	if err != nil || !changed {
		t.Fatalf("modified write: changed=%v err=%v", changed, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(updated) {
		t.Fatalf("content mismatch: %q, err=%v", got, err)
	}
}

func TestCheckFileUpToDate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "style_gen.go")
	want := []byte("// generated\npackage ui\nfunc a() {}\n")

	// Missing file returns an error with regeneration hint and does not create the file.
	if err := checkFileUpToDate(path, want); err == nil {
		t.Fatal("expected error for missing file")
	} else if !strings.Contains(err.Error(), "run 'go generate ./ui'") {
		t.Fatalf("missing file error = %q, want regeneration hint", err.Error())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("checkFileUpToDate must not create missing file")
	}

	// Up-to-date file passes and preserves modification time.
	if err := os.WriteFile(path, want, 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := checkFileUpToDate(path, want); err != nil {
		t.Fatalf("up-to-date check failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("mtime changed on up-to-date check: got %v, want %v", info.ModTime(), past)
	}

	// Stale file reports first differing line and leaves file content and mtime untouched.
	stale := []byte("// generated\npackage ui\nfunc b() {}\n")
	if err := os.WriteFile(path, stale, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := checkFileUpToDate(path, want); err == nil {
		t.Fatal("expected error for stale file")
	} else if !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "run 'go generate ./ui'") {
		t.Fatalf("stale error = %q, want line 3 and regeneration hint", err.Error())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(stale) {
		t.Fatalf("stale file was modified: got %q, want %q", got, stale)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("mtime changed on stale check: got %v, want %v", info.ModTime(), past)
	}

	// Trailing extra line reports the appended line number.
	if line := firstDiffLine([]byte("a\nb\n"), []byte("a\nb\nc\n")); line != 3 {
		t.Fatalf("firstDiffLine trailing line = %d, want 3", line)
	}
}

func TestStylegenImports(t *testing.T) {
	t.Run("single needed import omits unused", func(t *testing.T) {
		src := `package ui

import (
	"math"
	"time"
	"unique"

	"github.com/linuxsong/ambi/internal/layout"
)

type Style struct{}

// Transition sets d.
func (s *Style) Transition(d time.Duration) *Style {
	_ = math.Pi
	_ = unique.Handle[int]{}
	_ = layout.Align(0)
	return s
}
`
		out, err := generateTestSrc(t, src)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if !strings.Contains(out, "\nimport \"time\"\n") {
			t.Fatalf("expected single import \"time\", got:\n%s", out[:min(len(out), 400)])
		}
		for _, forbid := range []string{`"math"`, `"unique"`, `internal/layout`} {
			if strings.Contains(out, forbid) {
				t.Fatalf("unused import %s leaked into output", forbid)
			}
		}
		if !strings.Contains(out, "func (e *DivElement) Transition(d time.Duration) *DivElement") {
			t.Fatalf("missing generated Transition method")
		}
	})

	t.Run("multiple and aliased imports", func(t *testing.T) {
		src := `package ui

import (
	_ "embed"
	"image"
	dur "time"
)

type Style struct{}

func (s *Style) A(d dur.Duration) *Style { return s }
func (s *Style) B(r image.Rectangle) *Style { return s }
`
		out, err := generateTestSrc(t, src)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		for _, want := range []string{"import (", `"image"`, `dur "time"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in header:\n%s", want, out[:min(len(out), 400)])
			}
		}
		if strings.Contains(out, `"embed"`) {
			t.Fatalf("blank import leaked into output")
		}
	})

	t.Run("import only used by fully skipped method is omitted", func(t *testing.T) {
		src := `package ui

import "time"

type Style struct{}

//stylegen:only=DivElement
//stylegen:skip=DivElement
func (s *Style) Hidden(d time.Duration) *Style { return s }
`
		out, err := generateTestSrc(t, src)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if strings.Contains(out, `"time"`) {
			t.Fatalf("import for unemitted method leaked into output:\n%s", out[:min(len(out), 400)])
		}
	})
}
