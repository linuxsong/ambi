package inputinject

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestWindowsCallUintptrEscapes(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "windows.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "call" || fn.Doc == nil {
			continue
		}
		for _, c := range fn.Doc.List {
			if c.Text == "//go:uintptrescapes" {
				return
			}
		}
	}
	t.Fatal("the Win32 call wrapper must preserve LazyProc.Call's //go:uintptrescapes directive")
}
