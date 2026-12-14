//go:build !wasm && !android && !ios

package wgpunative

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// native_layout_test.go is a snapshot of clang measurements, so passing it
// only means the Go mirrors match the headers it was generated from. These
// tests keep that snapshot tied to the pinned headers and to every mirror in
// native.go, without needing clang.

func TestNativeBindingsVersion(t *testing.T) {
	if bindingsHeaderVersion != pinnedVersion {
		t.Fatalf("native_bindings_generated.go uses wgpu-native 0x%08x headers, but loader.go pins 0x%08x; "+
			"regenerate with go generate ./internal/gpu/wgpunative", bindingsHeaderVersion, pinnedVersion)
	}
}

func TestNativeLayoutVersion(t *testing.T) {
	if layoutHeaderVersion != pinnedVersion {
		t.Fatalf("native_layout_test.go was measured against wgpu-native 0x%08x headers but loader.go pins 0x%08x; "+
			"regenerate with go generate ./internal/gpu/wgpunative against the pinned headers", layoutHeaderVersion, pinnedVersion)
	}
}

func TestNativeLayoutComplete(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "native.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	measured := map[string]bool{}
	for _, tc := range nativeLayoutCases() {
		measured[tc.typeName] = true
	}
	for _, tc := range nativeConstCases() {
		measured[tc.name] = true
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			switch spec := spec.(type) {
			case *ast.TypeSpec:
				if _, isStruct := spec.Type.(*ast.StructType); isStruct && !measured[spec.Name.Name] {
					t.Errorf("native.go: struct %s is not measured; add it to layoutRecords in internal/gen/wgpunative/layout_spec.go and regenerate", spec.Name.Name)
				}
			case *ast.ValueSpec:
				if gen.Tok != token.CONST {
					continue
				}
				for _, name := range spec.Names {
					if !measured[name.Name] {
						t.Errorf("native.go: constant %s is not measured; add it to layoutConstants in internal/gen/wgpunative/layout_spec.go and regenerate", name.Name)
					}
				}
			}
		}
	}
}
