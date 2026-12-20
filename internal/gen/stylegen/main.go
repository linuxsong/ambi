// Command stylegen copies the chained style setters of ui.Style onto every
// element type, so each element keeps its own concrete type while chaining.
// It is run by `go generate` inside the ui directory.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
)

// targets are the element types that receive style methods. Each must have
// baseRef() *base, styleRef() *Style, states() *stateStyles, markPrivate(),
// and setRef(*Ref).
var targets = []struct{ name, typeParams string }{
	{"DivElement", ""},
	{"TextElement", ""},
	{"ButtonElement", ""},
	{"CheckboxElement", ""},
	{"TextFieldElement", ""},
	{"SearchFieldElement", ""},
	{"TextAreaElement", ""},
	{"EditorElement", ""},
	{"SelectElement", "T"},
	{"ImageElement", ""},
	{"IconElement", ""},
	{"RadioElement", "T"},
	{"RadioGroupElement", "T"},
	{"SliderElement", ""},
	{"RangeSliderElement", ""},
	{"TabsElement", ""},
	{"SegmentedElement", ""},
	{"DisclosureElement", ""},
	{"NumberFieldElement", ""},
	{"ComboboxElement", ""},
	{"DateFieldElement", ""},
	{"TimeFieldElement", ""}, // CalendarElement stays pending until ADR-072 stage 2 embeds base
	{"RangeCalendarElement", ""},
	{"DateRangeFieldElement", ""},
	{"ColorPickerElement", ""},
	{"ColorFieldElement", ""},
	{"SplitElement", ""},
	{"ProgressElement", ""},
	{"SpinnerElement", ""},
	{"WebViewElement", ""},
	{"DialogElement", ""},
	{"PopoverElement", ""},
	{"SheetElement", ""},
	{"NavigationStackElement", "T"},
	{"ToolbarElement", ""},
	{"InfoBarElement", ""},
	{"FieldElement", ""},
	{"FormElement", ""},
	{"GroupBoxElement", ""},
	{"CardElement", ""},
	{"ListElement", "T"},
	{"GridViewElement", "T"},
	{"TableElement", "T"},
	{"TreeElement", "T"},
	{"TreeTableElement", "T"},
}

// stateMethods are the state refinement setters added to every target.
var stateMethods = []struct{ name, field, doc string }{
	{"HoverStyle", "hover", "refines the style while the pointer is over the element"},
	{"ActiveStyle", "active", "refines the style while the element is pressed"},
	{"FocusStyle", "focus", "refines the style while the element has keyboard focus"},
	{"DisabledStyle", "disabled", "refines the style while the element is disabled"},
}

// privateDoc documents the Private marker added to every target.
const privateDoc = `// Private marks the element's content as private to the user: Agent
// sessions without the Sensitive capability observe it and its subtree
// (including anchored layers) without labels and values, keeping roles,
// IDs, bounds and actions, and their screenshots show its bounds as an
// opaque block. The window, accessibility and headless tests are unaffected.`

// refDoc documents the Ref attachment added to every target.
const refDoc = `// Ref attaches r to the element, so handlers can focus or scroll it with
// r.Focus(cx), r.ScrollIntoView(cx, ScrollOptions{}) and so on, and tests can read its full
// ID with r.ID(), without building the full ID from every ancestor. The
// element needs an ID; a Ref names one element per frame (see Ref).`

var bindingMethods = []struct{ name, param, helper, doc string }{
	{
		name:   "BackgroundFrom",
		param:  "src Source[Color]",
		helper: "bindBg",
		doc:    "// BackgroundFrom binds the element's background color to src, evaluated when painted without rebuilding the tree.",
	},
	{
		name:   "BorderColorFrom",
		param:  "src Source[Color]",
		helper: "bindBorderColor",
		doc:    "// BorderColorFrom binds the element's border color to src, evaluated when painted without rebuilding the tree.",
	},
	{
		name:   "TextColorFrom",
		param:  "src Source[Color]",
		helper: "bindTextColor",
		doc:    "// TextColorFrom binds the element's text color to src, evaluated when painted without rebuilding the tree.",
	},
	{
		name:   "OpacityFrom",
		param:  "src Source[float32]",
		helper: "bindOpacity",
		doc:    "// OpacityFrom binds the element's opacity to src, evaluated when painted without rebuilding the tree.",
	},
	{
		name:   "ScaleEffectFrom",
		param:  "src Source[float32]",
		helper: "bindScaleEffect",
		doc:    "// ScaleEffectFrom binds the element's scale transform to src, evaluated when painted without rebuilding the tree.",
	},
	{
		name:   "RotationEffectFrom",
		param:  "src Source[float32]",
		helper: "bindRotationEffect",
		doc:    "// RotationEffectFrom binds the element's rotation transform in radians to src, evaluated when painted without rebuilding the tree.",
	},
}

const paintStyleDoc = `// PaintStyle refines paint-only style properties (Background, BorderColor, TextColor,
// Opacity, ScaleEffect, RotationEffect, Underline) when the element is painted,
// without rebuilding or laying out the tree. Setting any other style property
// fails the frame.`

type method struct {
	name, doc, params, args string
	only, skip              map[string]bool
	usedIdents              map[string]bool
}

type sourceImport struct {
	ident   string
	name    string
	pathLit string
}

var knownTargets = func() map[string]bool {
	m := make(map[string]bool, len(targets))
	for _, t := range targets {
		m[t.name] = true
	}
	return m
}()

func main() {
	out := flag.String("out", "style_gen.go", "output file")
	src := flag.String("src", "style.go", "file declaring Style methods")
	check := flag.Bool("check", false, "verify out is up to date without writing")
	flag.Parse()
	src2, err := generateFile(*src)
	if err != nil {
		log.Fatal(err)
	}
	if *check {
		if err := checkFileUpToDate(*out, src2); err != nil {
			log.Fatal(err)
		}
		return
	}
	if _, err := writeFileIfChanged(*out, src2); err != nil {
		log.Fatal(err)
	}
}

// checkFileUpToDate verifies in memory that path matches want without writing
// or updating the file's modification time.
func checkFileUpToDate(path string, want []byte) error {
	existing, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s is missing; run 'go generate ./ui'", path)
		}
		return fmt.Errorf("read %s: %w", path, err)
	}
	if bytes.Equal(existing, want) {
		return nil
	}
	return fmt.Errorf("%s is out of date (first diff at line %d); run 'go generate ./ui'", path, firstDiffLine(existing, want))
}

func firstDiffLine(a, b []byte) int {
	n := min(len(a), len(b))
	line := 1
	for i := range n {
		if a[i] != b[i] {
			return line
		}
		if a[i] == '\n' {
			line++
		}
	}
	return line
}

func writeFileIfChanged(path string, content []byte) (bool, error) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		return false, nil
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

func generateFile(srcPath string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, srcPath, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	return generateFromAST(fset, f)
}

func generateFromAST(fset *token.FileSet, f *ast.File) ([]byte, error) {
	var methods []method
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || !fn.Name.IsExported() || !returnsStylePtr(fn) || !recvIsStylePtr(fn) {
			continue
		}
		m := method{name: fn.Name.Name}
		if fn.Doc != nil {
			doc, only, skip, err := parseMethodDoc(fn.Doc)
			if err != nil {
				return nil, fmt.Errorf("style method %s: %w", m.name, err)
			}
			m.doc, m.only, m.skip = doc, only, skip
		}
		var params, args []string
		for _, p := range fn.Type.Params.List {
			typ := exprString(fset, p.Type)
			ast.Inspect(p.Type, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok {
					if m.usedIdents == nil {
						m.usedIdents = make(map[string]bool)
					}
					m.usedIdents[id.Name] = true
				}
				return true
			})
			_, variadic := p.Type.(*ast.Ellipsis)
			for _, n := range p.Names {
				params = append(params, n.Name+" "+typ)
				if variadic {
					args = append(args, n.Name+"...")
				} else {
					args = append(args, n.Name)
				}
			}
		}
		m.params, m.args = strings.Join(params, ", "), strings.Join(args, ", ")
		methods = append(methods, m)
	}
	var body bytes.Buffer
	usedIdents := make(map[string]bool)
	for _, t := range targets {
		recv := "*" + t.name
		if t.typeParams != "" {
			recv += "[" + t.typeParams + "]"
		}
		for _, m := range methods {
			if !m.allows(t.name) {
				continue
			}
			if m.name == "Size" && t.name == "SheetElement" {
				continue // SheetElement.Size sets the sheet's width (Start/End) or height (Bottom/Top).
			}
			for id := range m.usedIdents {
				usedIdents[id] = true
			}
			fmt.Fprintf(&body, "\n%s\nfunc (e %s) %s(%s) %s {\n\te.styleRef().%s(%s)\n\treturn e\n}\n",
				docComment(m.name, m.doc), recv, m.name, m.params, recv, m.name, m.args)
		}
		for _, s := range stateMethods {
			fmt.Fprintf(&body, "\n// %s %s.\nfunc (e %s) %s(fn func(s *Style)) %s {\n\te.states().%s = append(e.states().%s, fn)\n\treturn e\n}\n",
				s.name, s.doc, recv, s.name, recv, s.field, s.field)
		}
		for _, bm := range bindingMethods {
			fmt.Fprintf(&body, "\n%s\nfunc (e %s) %s(%s) %s {\n\te.baseRef().%s(src)\n\treturn e\n}\n",
				bm.doc, recv, bm.name, bm.param, recv, bm.helper)
		}
		fmt.Fprintf(&body, "\n%s\nfunc (e %s) PaintStyle(fn func(at FrameClock, s *Style)) %s {\n\te.baseRef().addPaintStyle(fn)\n\treturn e\n}\n",
			paintStyleDoc, recv, recv)
		fmt.Fprintf(&body, "\n%s\nfunc (e %s) Private() %s {\n\te.markPrivate()\n\treturn e\n}\n", privateDoc, recv, recv)
		fmt.Fprintf(&body, "\n%s\nfunc (e %s) Ref(r *Ref) %s {\n\te.setRef(r)\n\treturn e\n}\n", refDoc, recv, recv)
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by internal/gen/stylegen; DO NOT EDIT.\n\npackage ui\n")
	writeImports(&b, collectImports(f), usedIdents)
	b.Write(body.Bytes())
	src2, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format: %w\n%s", err, b.String())
	}
	return src2, nil
}

func collectImports(f *ast.File) []sourceImport {
	var imps []sourceImport
	for _, imp := range f.Imports {
		pathLit := imp.Path.Value
		var name, ident string
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			name = imp.Name.Name
			ident = name
		} else {
			unquoted, err := strconv.Unquote(pathLit)
			if err != nil {
				continue
			}
			ident = path.Base(unquoted)
		}
		imps = append(imps, sourceImport{ident: ident, name: name, pathLit: pathLit})
	}
	return imps
}

func writeImports(b *bytes.Buffer, imps []sourceImport, used map[string]bool) {
	if len(used) == 0 {
		return
	}
	var needed []sourceImport
	seen := make(map[string]bool)
	for _, imp := range imps {
		if !used[imp.ident] || seen[imp.pathLit] {
			continue
		}
		seen[imp.pathLit] = true
		needed = append(needed, imp)
	}
	switch len(needed) {
	case 0:
		return
	case 1:
		imp := needed[0]
		b.WriteString("\nimport ")
		if imp.name != "" {
			b.WriteString(imp.name)
			b.WriteByte(' ')
		}
		b.WriteString(imp.pathLit)
		b.WriteByte('\n')
	default:
		b.WriteString("\nimport (\n")
		for _, imp := range needed {
			b.WriteByte('\t')
			if imp.name != "" {
				b.WriteString(imp.name)
				b.WriteByte(' ')
			}
			b.WriteString(imp.pathLit)
			b.WriteByte('\n')
		}
		b.WriteString(")\n")
	}
}

func (m method) allows(target string) bool {
	if len(m.only) > 0 && !m.only[target] {
		return false
	}
	if m.skip[target] {
		return false
	}
	return true
}

func parseMethodDoc(doc *ast.CommentGroup) (string, map[string]bool, map[string]bool, error) {
	var clean ast.CommentGroup
	var only, skip map[string]bool
	for _, c := range doc.List {
		text := c.Text
		if body, ok := strings.CutPrefix(text, "//"); ok {
			trimmed := strings.TrimSpace(body)
			if spec, isDir := strings.CutPrefix(trimmed, "stylegen:"); isDir {
				key, val, hasEq := strings.Cut(spec, "=")
				key = strings.TrimSpace(key)
				if !hasEq || (key != "only" && key != "skip") {
					return "", nil, nil, fmt.Errorf("invalid directive %q (want //stylegen:only=... or //stylegen:skip=...)", trimmed)
				}
				var dst *map[string]bool
				if key == "only" {
					dst = &only
				} else {
					dst = &skip
				}
				if *dst == nil {
					*dst = make(map[string]bool)
				}
				count := 0
				for raw := range strings.SplitSeq(val, ",") {
					name := strings.TrimSpace(raw)
					if name == "" {
						continue
					}
					if !knownTargets[name] {
						return "", nil, nil, fmt.Errorf("unknown stylegen target %q in %q", name, trimmed)
					}
					(*dst)[name] = true
					count++
				}
				if count == 0 {
					return "", nil, nil, fmt.Errorf("empty target list in %q", trimmed)
				}
				continue
			}
		}
		clean.List = append(clean.List, c)
	}
	if len(clean.List) == 0 {
		return "", only, skip, nil
	}
	return strings.TrimSpace(clean.Text()), only, skip, nil
}

func docComment(name, doc string) string {
	if doc == "" {
		return "// " + name + " forwards to Style." + name + "."
	}
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		lines[i] = "// " + l
	}
	return strings.Join(lines, "\n")
}

func recvIsStylePtr(fn *ast.FuncDecl) bool {
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "Style"
}

func returnsStylePtr(fn *ast.FuncDecl) bool {
	r := fn.Type.Results
	if r == nil || len(r.List) != 1 {
		return false
	}
	star, ok := r.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "Style"
}

func exprString(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer
	if err := format.Node(&b, fset, e); err != nil {
		log.Fatal(err)
	}
	return b.String()
}
