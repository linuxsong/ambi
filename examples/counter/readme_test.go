package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestREADMEGoExamplesCompile(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("go toolchain exec is unavailable under js/wasm")
	}
	readmeFiles := []string{
		filepath.Join("..", "..", "README.md"),
		filepath.Join("..", "..", "README.zh-CN.md"),
	}

	absMain, err := filepath.Abs("main.go")
	if err != nil {
		t.Fatal(err)
	}
	absMainTest, err := filepath.Abs("main_test.go")
	if err != nil {
		t.Fatal(err)
	}
	absReadmeTest, err := filepath.Abs("readme_test.go")
	if err != nil {
		t.Fatal(err)
	}

	for _, readmePath := range readmeFiles {
		name := filepath.Base(readmePath)
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(readmePath)
			if err != nil {
				t.Fatal(err)
			}
			normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
			blocks := extractGoCodeBlocks(normalized)
			if len(blocks) == 0 {
				t.Fatalf("no ```go code blocks found in %s", name)
			}

			tmp := t.TempDir()
			var lastMainCandidate string
			var compiledMain, compiledTest int
			for i, block := range blocks {
				src := wrapSnippetIfNeeded(block)
				fset := token.NewFileSet()
				file, err := parser.ParseFile(fset, name, src, parser.AllErrors)
				if err != nil {
					t.Fatalf("%s Go block #%d failed syntax check: %v\nsource:\n%s", name, i+1, err, src)
				}

				if isTestSource(file) {
					candidatePath := filepath.Join(tmp, fmt.Sprintf("snippet_%d_test.go", i))
					if err := os.WriteFile(candidatePath, []byte(src), 0o644); err != nil {
						t.Fatal(err)
					}
					replace := map[string]string{
						absMainTest:   candidatePath,
						absReadmeTest: "",
					}
					if lastMainCandidate != "" {
						replace[absMain] = lastMainCandidate
					}
					overlayPath := writeOverlay(t, tmp, fmt.Sprintf("overlay_%d.json", i), replace)
					outBin := filepath.Join(tmp, fmt.Sprintf("test_%d.bin", i))
					cmd := exec.Command("go", "test", "-overlay="+overlayPath, "-c", "-o", outBin, ".")
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("%s Go test block #%d failed to compile: %v\n%s\nsource:\n%s", name, i+1, err, out, src)
					}
					compiledTest++
					continue
				}

				candidatePath := filepath.Join(tmp, fmt.Sprintf("snippet_%d.go", i))
				if err := os.WriteFile(candidatePath, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				overlayPath := writeOverlay(t, tmp, fmt.Sprintf("overlay_%d.json", i), map[string]string{
					absMain:       candidatePath,
					absMainTest:   "",
					absReadmeTest: "",
				})
				outBin := filepath.Join(tmp, fmt.Sprintf("out_%d", i))
				cmd := exec.Command("go", "build", "-overlay="+overlayPath, "-o", outBin, ".")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s Go block #%d failed to compile: %v\n%s\nsource:\n%s", name, i+1, err, out, src)
				}
				if file.Name.Name == "main" {
					lastMainCandidate = candidatePath
				}
				compiledMain++
			}

			if compiledMain == 0 {
				t.Fatalf("%s did not contain a runnable Go example block", name)
			}
			if compiledTest == 0 {
				t.Fatalf("%s did not contain a Go test example block", name)
			}
		})
	}

	// Guard the bare test-snippet wrapper path so headless test snippets without
	// explicit package/import declarations keep compiling via go test -c.
	t.Run("bare_testing_snippet_wrapper", func(t *testing.T) {
		bare := `func TestHeadlessBareSnippet(t *testing.T) {
	w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 360, Height: 240})
	defer w.Close()
	if err := w.Click("inc"); err != nil {
		t.Fatal(err)
	}
}`
		src := wrapSnippetIfNeeded(bare)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "bare_test.go", src, parser.AllErrors)
		if err != nil {
			t.Fatalf("wrapped bare test snippet failed syntax check: %v\nsource:\n%s", err, src)
		}
		if !isTestSource(file) {
			t.Fatalf("expected bare testing snippet to be detected as test source:\n%s", src)
		}
		tmp := t.TempDir()
		candidatePath := filepath.Join(tmp, "bare_test.go")
		if err := os.WriteFile(candidatePath, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		overlayPath := writeOverlay(t, tmp, "bare_overlay.json", map[string]string{
			absMainTest:   candidatePath,
			absReadmeTest: "",
		})
		outBin := filepath.Join(tmp, "bare_test.bin")
		cmd := exec.Command("go", "test", "-overlay="+overlayPath, "-c", "-o", outBin, ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bare test snippet failed to compile: %v\n%s\nsource:\n%s", err, out, src)
		}
	})
}

func writeOverlay(t *testing.T, dir, name string, replace map[string]string) string {
	t.Helper()
	overlayData, err := json.Marshal(struct {
		Replace map[string]string
	}{
		Replace: replace,
	})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, name)
	if err := os.WriteFile(overlayPath, overlayData, 0o644); err != nil {
		t.Fatal(err)
	}
	return overlayPath
}

func extractGoCodeBlocks(markdown string) []string {
	var blocks []string
	re := regexp.MustCompile("(?ms)^```go\\s*\n(.*?)^```\\s*$")
	for _, match := range re.FindAllStringSubmatch(markdown, -1) {
		blocks = append(blocks, match[1])
	}
	return blocks
}

func isTestSource(file *ast.File) bool {
	if strings.HasSuffix(file.Name.Name, "_test") {
		return true
	}
	for _, imp := range file.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err == nil && path == "testing" {
			return true
		}
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		name := fn.Name.Name
		if strings.HasPrefix(name, "Example") && fn.Type.Params.NumFields() == 0 && fn.Type.Results == nil {
			return true
		}
		if hasTestingParam(fn) {
			return true
		}
	}
	return false
}

func hasTestingParam(fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil {
		return false
	}
	for _, field := range fn.Type.Params.List {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != "testing" {
			continue
		}
		switch sel.Sel.Name {
		case "T", "B", "F", "M":
			return true
		}
	}
	return false
}

func wrapSnippetIfNeeded(code string) string {
	trimmed := strings.TrimSpace(code)
	if strings.HasPrefix(trimmed, "package ") {
		return code
	}
	var imports []string
	for _, candidate := range []struct {
		ident string
		path  string
	}{
		{"context.", `"context"`},
		{"fmt.", `"fmt"`},
		{"log.", `"log"`},
		{"os.", `"os"`},
		{"strings.", `"strings"`},
		{"testing.", `"testing"`},
		{"time.", `"time"`},
		{"ui.", `"github.com/linuxsong/ambi/ui"`},
		{"chart.", `"github.com/linuxsong/ambi/chart"`},
		{"agent.", `"github.com/linuxsong/ambi/agent"`},
	} {
		if strings.Contains(code, candidate.ident) {
			imports = append(imports, "\t"+candidate.path)
		}
	}
	var b bytes.Buffer
	b.WriteString("package main\n\n")
	if len(imports) > 0 {
		b.WriteString("import (\n")
		for _, imp := range imports {
			b.WriteString(imp)
			b.WriteByte('\n')
		}
		b.WriteString(")\n\n")
	}
	b.WriteString(code)
	if !strings.HasSuffix(code, "\n") {
		b.WriteByte('\n')
	}
	return b.String()
}
