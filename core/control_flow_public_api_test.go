package core_test

import (
	_ "embed"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
)

//go:embed control_flow.go
var controlFlowSource string

func assertExactSignature[F any](got F) {
	_ = got
}

func TestControlFlowPublicAPISignatures(t *testing.T) {
	t.Parallel()

	// Lock the 7 declarative control-flow exported signatures.
	assertExactSignature[func(bool, core.Element) core.Element](core.When)
	assertExactSignature[func(bool, func() core.Element) core.Element](core.WhenFunc)
	assertExactSignature[func(bool, core.Element, core.Element) core.Element](core.IfElse)
	assertExactSignature[func(bool, func() core.Element, func() core.Element) core.Element](core.IfElseFunc)
	assertExactSignature[func(...core.Element) core.Element](core.Fragment)
	assertExactSignature[func([]int, func(int) string, func(*core.Cx, int, int) core.Element) core.Element](core.Each[int])
	assertExactSignature[func(core.ListSource[string], func(string) string, func(*core.Cx, int, string) core.Element) core.Element](core.EachList[string])

	// Lock the 4 transparent identity wrapper exported signatures.
	assertExactSignature[func(string, core.Element) core.Element](core.Keyed)
	assertExactSignature[func(core.GlobalKey, core.Element) core.Element](core.GlobalKeyed)
	assertExactSignature[func(string, core.Element) core.Element](core.WithID)
	assertExactSignature[func(string, core.Element) core.Element](core.WithScopeID)
}

func TestControlFlowExportedSymbolSet(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "control_flow.go", controlFlowSource, 0)
	if err != nil {
		t.Fatalf("parse control_flow.go: %v", err)
	}

	var got []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() {
				got = append(got, d.Name.Name)
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts := spec.(*ast.TypeSpec)
					if ts.Name.IsExported() {
						got = append(got, ts.Name.Name)
					}
				}
			case token.VAR, token.CONST:
				for _, spec := range d.Specs {
					vs := spec.(*ast.ValueSpec)
					for _, name := range vs.Names {
						if name.IsExported() {
							got = append(got, name.Name)
						}
					}
				}
			}
		}
	}

	slices.Sort(got)
	want := []string{"Each", "EachList", "Fragment", "IfElse", "IfElseFunc", "When", "WhenFunc"}
	if !slices.Equal(got, want) {
		t.Fatalf("exported symbols in control_flow.go = %v, want %v", got, want)
	}
}
