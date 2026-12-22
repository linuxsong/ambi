package theme_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/theme"
)

type stylePresetCase struct {
	name  string
	build func() core.Style
}

func allStylePresets() []stylePresetCase {
	return []stylePresetCase{
		{"GapExtraSmall", theme.GapExtraSmall},
		{"GapSmall", theme.GapSmall},
		{"GapMedium", theme.GapMedium},
		{"GapLarge", theme.GapLarge},
		{"GapExtraLarge", theme.GapExtraLarge},
		{"PaddingExtraSmall", theme.PaddingExtraSmall},
		{"PaddingSmall", theme.PaddingSmall},
		{"PaddingMedium", theme.PaddingMedium},
		{"PaddingLarge", theme.PaddingLarge},
		{"PaddingExtraLarge", theme.PaddingExtraLarge},
		{"FlexGrow", theme.FlexGrow},
		{"WidthFull", theme.WidthFull},
		{"HeightFull", theme.HeightFull},
		{"SizeFull", theme.SizeFull},
		{"AlignItemsStart", theme.AlignItemsStart},
		{"AlignItemsCenter", theme.AlignItemsCenter},
		{"AlignItemsEnd", theme.AlignItemsEnd},
		{"AlignItemsStretch", theme.AlignItemsStretch},
		{"JustifyContentStart", theme.JustifyContentStart},
		{"JustifyContentCenter", theme.JustifyContentCenter},
		{"JustifyContentEnd", theme.JustifyContentEnd},
		{"JustifyContentSpaceBetween", theme.JustifyContentSpaceBetween},
	}
}

func TestStylePresetsNonZeroIdempotentDistinct(t *testing.T) {
	t.Parallel()
	presets := allStylePresets()
	if len(presets) != 22 {
		t.Fatalf("expected 22 style presets, got %d", len(presets))
	}

	values := make([]core.Style, len(presets))
	for i, p := range presets {
		first := p.build()
		second := p.build()
		if first.IsZero() {
			t.Errorf("%s returned zero Style", p.name)
		}
		if first != second {
			t.Errorf("%s is not idempotent across repeated calls", p.name)
		}
		values[i] = first
	}

	for i := range presets {
		for j := i + 1; j < len(presets); j++ {
			if values[i] == values[j] {
				t.Errorf("%s and %s returned identical Style value", presets[i].name, presets[j].name)
			}
		}
	}
}

func TestStylePresetsConcurrentCalls(t *testing.T) {
	t.Parallel()
	presets := allStylePresets()
	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for _, p := range presets {
				if s := p.build(); s.IsZero() {
					t.Errorf("%s returned zero Style concurrently", p.name)
				}
			}
		}()
	}
	wg.Wait()
}

func TestNoInitAndNoInitializedPackageVars(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	parsed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		parsed++
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == "init" {
					t.Errorf("%s: forbidden func init() at %s", name, fset.Position(d.Pos()))
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					if len(vs.Values) != 0 {
						t.Errorf("%s: package-level var has initializer at %s", name, fset.Position(vs.Pos()))
					}
				}
			}
		}
	}
	if parsed == 0 {
		t.Fatal("expected at least one non-test Go source file in package theme")
	}
}
