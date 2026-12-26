//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"encoding/json"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type oracleSnapshot struct {
	OracleStatus string            `json:"oracle_status"`
	Slots        map[string]int    `json:"slots"`
	IIDs         map[string]string `json:"iids"`
}

func TestWindowsActiveCOMSlotsMatchOracle(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "abi_oracle_snapshot.json"))
	if err != nil {
		t.Fatalf("read oracle snapshot: %v", err)
	}
	var snap oracleSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode oracle snapshot: %v", err)
	}
	if snap.OracleStatus != "msvc_verified" {
		t.Fatalf("oracle_status = %q, want msvc_verified", snap.OracleStatus)
	}
	if got := len(activeCOMSlotTable); got < 47 || got > 49 {
		t.Fatalf("activeCOMSlotTable has %d slots, Stage 1A whitelist requires 47..49", got)
	}
	for name, slot := range activeCOMSlotTable {
		want, ok := snap.Slots[name]
		if !ok {
			t.Fatalf("active slot %q missing from MSVC oracle snapshot", name)
		}
		if slot != want {
			t.Fatalf("active slot %q = %d, oracle = %d", name, slot, want)
		}
	}
	for name, guid := range activeCOMIIDTable {
		want, ok := snap.IIDs[name]
		if !ok {
			t.Fatalf("active IID %q missing from MSVC oracle snapshot", name)
		}
		got := strings.Trim(guid.String(), "{}")
		if !strings.EqualFold(got, want) {
			t.Fatalf("active IID %q = %s, oracle = %s", name, got, want)
		}
	}
}

func TestComABIWindowsNoForbiddenWrappersDLLsOrFloats(t *testing.T) {
	src, err := os.ReadFile("com_abi_windows.go")
	if err != nil {
		t.Fatalf("read com_abi_windows.go: %v", err)
	}
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, "com_abi_windows.go", src, 0)
	if err != nil {
		t.Fatalf("parse com_abi_windows.go: %v", err)
	}
	bannedLits := map[string]bool{
		"d3dcompiler_47.dll": true,
		"dcomp.dll":          true,
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BasicLit:
			if node.Kind == gotoken.STRING {
				unq := strings.ToLower(strings.Trim(node.Value, "\"`"))
				if bannedLits[unq] {
					t.Fatalf("com_abi_windows.go must not reference DLL literal %q", unq)
				}
			}
		case *ast.Ident:
			if strings.HasPrefix(node.Name, "comCall") {
				t.Fatalf("com_abi_windows.go must not define or call %q", node.Name)
			}
		}
		return true
	})
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Type.Params == nil {
			continue
		}
		for _, field := range fn.Type.Params.List {
			if id, ok := field.Type.(*ast.Ident); ok && (id.Name == "float32" || id.Name == "float64") {
				t.Fatalf("COM wrapper %s has scalar float parameter %s (prohibited on Win64 SyscallN)", fn.Name.Name, id.Name)
			}
		}
		if fn.Type.Results != nil {
			for _, field := range fn.Type.Results.List {
				if id, ok := field.Type.(*ast.Ident); ok && (id.Name == "float32" || id.Name == "float64") {
					t.Fatalf("COM wrapper %s has scalar float return %s (prohibited on Win64 SyscallN)", fn.Name.Name, id.Name)
				}
			}
		}
	}
}
