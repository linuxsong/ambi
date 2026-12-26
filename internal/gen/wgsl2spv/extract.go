package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"slices"
	"strconv"
)

const (
	stageVertex   = "vertex"
	stageFragment = "fragment"

	wantVertexEntryCount   = 6
	wantFragmentEntryCount = 7
	wantTotalEntryCount    = wantVertexEntryCount + wantFragmentEntryCount
)

type stageEntry struct {
	stage string // "vertex" or "fragment"
	entry string
}

func (e stageEntry) canonicalKey() string {
	return e.stage + ":" + e.entry
}

type bindingPair struct {
	group   int
	binding int
}

type bglEntrySpec struct {
	binding int
	visMask uint8
}

type bglSpec struct {
	varName string
	entries []bglEntrySpec
}

type pipelineLayoutSpec struct {
	varName string
	groups  []bglSpec
}

type pipelineSpec struct {
	vertexEntry   string
	fragmentEntry string
	layout        pipelineLayoutSpec
}

type extractedRepo struct {
	shaderSource string
	wgslSHA256   string
	pipelines    []pipelineSpec
	entries      []stageEntry  // sorted by canonicalKey ("fragment:..." before "vertex:...")
	bindings     []bindingPair // sorted by (group, binding)
}

func extractFromFS(fsys fs.FS) (*extractedRepo, error) {
	pipeSrc, err := fs.ReadFile(fsys, "internal/gpu/pipeline.go")
	if err != nil {
		return nil, fmt.Errorf("read internal/gpu/pipeline.go: %w", err)
	}
	return extractFromSource(pipeSrc)
}

func extractFromSource(pipeSrc []byte) (*extractedRepo, error) {
	fset := gotoken.NewFileSet()
	pipeFile, err := goparser.ParseFile(fset, "internal/gpu/pipeline.go", pipeSrc, 0)
	if err != nil {
		return nil, fmt.Errorf("parse pipeline.go: %w", err)
	}
	shaderSrc, err := extractShaderSource(pipeFile)
	if err != nil {
		return nil, err
	}
	layouts, err := extractPipelineLayouts(pipeFile)
	if err != nil {
		return nil, err
	}
	pipes, err := extractPipelines(pipeFile, layouts)
	if err != nil {
		return nil, err
	}
	entries, err := uniqueStageEntries(pipes)
	if err != nil {
		return nil, err
	}
	bindings := uniqueBindings(pipes)
	if len(bindings) == 0 {
		return nil, errors.New("no resource bindings extracted from ensureLayouts")
	}
	sum := sha256.Sum256([]byte(shaderSrc))
	return &extractedRepo{
		shaderSource: shaderSrc,
		wgslSHA256:   hex.EncodeToString(sum[:]),
		pipelines:    pipes,
		entries:      entries,
		bindings:     bindings,
	}, nil
}

func uniqueStageEntries(pipes []pipelineSpec) ([]stageEntry, error) {
	seen := make(map[string]stageEntry, len(pipes)*2)
	var vsCount, fsCount int
	for _, ps := range pipes {
		vs := stageEntry{stage: stageVertex, entry: ps.vertexEntry}
		if _, exists := seen[vs.canonicalKey()]; !exists {
			seen[vs.canonicalKey()] = vs
			vsCount++
		}
		fsEntry := stageEntry{stage: stageFragment, entry: ps.fragmentEntry}
		if _, exists := seen[fsEntry.canonicalKey()]; !exists {
			seen[fsEntry.canonicalKey()] = fsEntry
			fsCount++
		}
	}
	if vsCount != wantVertexEntryCount || fsCount != wantFragmentEntryCount || len(seen) != wantTotalEntryCount {
		return nil, fmt.Errorf("extracted %d vertex + %d fragment = %d unique entries, want %d + %d = %d",
			vsCount, fsCount, len(seen), wantVertexEntryCount, wantFragmentEntryCount, wantTotalEntryCount)
	}
	out := make([]stageEntry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b stageEntry) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	return out, nil
}

func uniqueBindings(pipes []pipelineSpec) []bindingPair {
	seen := make(map[bindingPair]bool)
	for _, ps := range pipes {
		for g, bgl := range ps.layout.groups {
			for _, ent := range bgl.entries {
				seen[bindingPair{group: g, binding: ent.binding}] = true
			}
		}
	}
	out := make([]bindingPair, 0, len(seen))
	for bp := range seen {
		out = append(out, bp)
	}
	slices.SortFunc(out, func(a, b bindingPair) int {
		if a.group != b.group {
			return cmp.Compare(a.group, b.group)
		}
		return cmp.Compare(a.binding, b.binding)
	})
	return out
}

func extractShaderSource(file *ast.File) (string, error) {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != gotoken.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			val, found, err := findConstString(vs, "shaderSource")
			if err != nil {
				return "", err
			}
			if found {
				// Preserve exact raw bytes including leading and trailing newlines.
				return val, nil
			}
		}
	}
	return "", errors.New("const shaderSource not found in internal/gpu/pipeline.go")
}

func findConstString(vs *ast.ValueSpec, target string) (string, bool, error) {
	for i, name := range vs.Names {
		if name.Name != target || i >= len(vs.Values) {
			continue
		}
		lit, ok := vs.Values[i].(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return "", false, fmt.Errorf("const %s is not a string literal", target)
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return "", false, fmt.Errorf("unquote const %s: %w", target, err)
		}
		return val, true, nil
	}
	return "", false, nil
}

func extractPipelineLayouts(file *ast.File) (map[string]pipelineLayoutSpec, error) {
	fn := findFuncDecl(file, "ensureLayouts")
	if fn == nil || fn.Body == nil {
		return nil, errors.New("ensureLayouts function not found in internal/gpu/pipeline.go")
	}
	bgls := make(map[string]bglSpec)
	pls := make(map[string]pipelineLayoutSpec)
	fieldToPL := make(map[string]pipelineLayoutSpec)
	for _, stmt := range fn.Body.List {
		as, ok := stmt.(*ast.AssignStmt)
		if !ok {
			continue
		}
		if err := processLayoutAssign(as, bgls, pls, fieldToPL); err != nil {
			return nil, err
		}
	}
	if len(fieldToPL) == 0 {
		return nil, errors.New("no pipeline layouts extracted from ensureLayouts")
	}
	return fieldToPL, nil
}

func processLayoutAssign(as *ast.AssignStmt, bgls map[string]bglSpec, pls, fieldToPL map[string]pipelineLayoutSpec) error {
	if len(as.Lhs) == len(as.Rhs) {
		for i, lhs := range as.Lhs {
			if err := recordLayoutEdge(lhs, as.Rhs[i], bgls, pls, fieldToPL); err != nil {
				return err
			}
		}
		return nil
	}
	if len(as.Lhs) == 2 && len(as.Rhs) == 1 {
		return recordLayoutEdge(as.Lhs[0], as.Rhs[0], bgls, pls, fieldToPL)
	}
	return nil
}

func recordLayoutEdge(lhs, rhs ast.Expr, bgls map[string]bglSpec, pls, fieldToPL map[string]pipelineLayoutSpec) error {
	if sel, ok := lhs.(*ast.SelectorExpr); ok {
		id, ok := rhs.(*ast.Ident)
		if !ok {
			return nil
		}
		if pl, ok := pls[id.Name]; ok {
			fieldToPL[sel.Sel.Name] = pl
		}
		return nil
	}
	id, ok := lhs.(*ast.Ident)
	if !ok {
		return nil
	}
	call, ok := rhs.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	fnID, ok := call.Fun.(*ast.Ident)
	if !ok {
		return nil
	}
	cl, ok := call.Args[0].(*ast.CompositeLit)
	if !ok {
		return nil
	}
	switch fnID.Name {
	case "createBGL":
		spec, err := parseBGLComposite(id.Name, cl)
		if err != nil {
			return err
		}
		bgls[id.Name] = spec
	case "createPL":
		spec, err := parsePLComposite(id.Name, cl, bgls)
		if err != nil {
			return err
		}
		pls[id.Name] = spec
	}
	return nil
}

func parseBGLComposite(varName string, cl *ast.CompositeLit) (bglSpec, error) {
	spec := bglSpec{varName: varName}
	hasCount := false
	entryCount := 0
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return bglSpec{}, fmt.Errorf("bind group layout %s contains non-keyed field", varName)
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return bglSpec{}, fmt.Errorf("bind group layout %s contains invalid field key", varName)
		}
		switch key.Name {
		case "Label":
		case "EntryCount":
			v, err := parseIntLit(kv.Value)
			if err != nil {
				return bglSpec{}, err
			}
			hasCount, entryCount = true, v
		case "Entries":
			entries, err := parseBGLEntries(kv.Value)
			if err != nil {
				return bglSpec{}, err
			}
			spec.entries = entries
		default:
			return bglSpec{}, fmt.Errorf("unknown bind group layout field %s in %s", key.Name, varName)
		}
	}
	if !hasCount {
		return bglSpec{}, fmt.Errorf("bind group layout %s missing EntryCount", varName)
	}
	if entryCount != len(spec.entries) {
		return bglSpec{}, fmt.Errorf("bind group layout %s EntryCount=%d != len(Entries)=%d", varName, entryCount, len(spec.entries))
	}
	return spec, nil
}

func parseBGLEntries(e ast.Expr) ([]bglEntrySpec, error) {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, errors.New("entries field is not a composite literal")
	}
	out := make([]bglEntrySpec, 0, len(cl.Elts))
	seenBinding := make(map[int]bool, len(cl.Elts))
	for _, elt := range cl.Elts {
		entryCL, ok := elt.(*ast.CompositeLit)
		if !ok {
			return nil, errors.New("bind group layout entry is not a composite literal")
		}
		es, err := parseSingleBGLEntry(entryCL)
		if err != nil {
			return nil, err
		}
		if seenBinding[es.binding] {
			return nil, fmt.Errorf("duplicate bind group layout entry binding=%d", es.binding)
		}
		seenBinding[es.binding] = true
		out = append(out, es)
	}
	return out, nil
}

func parseSingleBGLEntry(cl *ast.CompositeLit) (bglEntrySpec, error) {
	var es bglEntrySpec
	hasBinding := false
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return bglEntrySpec{}, errors.New("bind group layout entry contains non-keyed field")
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return bglEntrySpec{}, errors.New("bind group layout entry contains invalid field key")
		}
		switch key.Name {
		case "Binding":
			v, err := parseIntLit(kv.Value)
			if err != nil {
				return bglEntrySpec{}, err
			}
			if v < 0 {
				return bglEntrySpec{}, fmt.Errorf("bind group layout entry Binding must be non-negative, got %d", v)
			}
			es.binding = v
			hasBinding = true
		case "Visibility":
			es.visMask = 1
		}
	}
	if !hasBinding {
		return bglEntrySpec{}, errors.New("bind group layout entry missing Binding")
	}
	if es.visMask == 0 {
		return bglEntrySpec{}, fmt.Errorf("bind group layout entry binding=%d missing Visibility", es.binding)
	}
	return es, nil
}

func parsePLComposite(varName string, cl *ast.CompositeLit, bgls map[string]bglSpec) (pipelineLayoutSpec, error) {
	spec := pipelineLayoutSpec{varName: varName}
	hasCount := false
	layoutCount := 0
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return pipelineLayoutSpec{}, fmt.Errorf("pipeline layout %s contains non-keyed field", varName)
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return pipelineLayoutSpec{}, fmt.Errorf("pipeline layout %s contains invalid field key", varName)
		}
		switch key.Name {
		case "Label":
		case "BindGroupLayoutCount":
			v, err := parseIntLit(kv.Value)
			if err != nil {
				return pipelineLayoutSpec{}, err
			}
			hasCount, layoutCount = true, v
		case "BindGroupLayouts":
			arr, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				return pipelineLayoutSpec{}, errors.New("BindGroupLayouts is not a composite literal")
			}
			for _, g := range arr.Elts {
				id, ok := g.(*ast.Ident)
				if !ok {
					return pipelineLayoutSpec{}, errors.New("BindGroupLayouts element is not an identifier")
				}
				bgl, ok := bgls[id.Name]
				if !ok {
					return pipelineLayoutSpec{}, fmt.Errorf("unknown bind group layout %s in %s", id.Name, varName)
				}
				spec.groups = append(spec.groups, bgl)
			}
		default:
			return pipelineLayoutSpec{}, fmt.Errorf("unknown pipeline layout field %s in %s", key.Name, varName)
		}
	}
	if !hasCount {
		return pipelineLayoutSpec{}, fmt.Errorf("pipeline layout %s missing BindGroupLayoutCount", varName)
	}
	if layoutCount != len(spec.groups) {
		return pipelineLayoutSpec{}, fmt.Errorf("pipeline layout %s BindGroupLayoutCount=%d != len(BindGroupLayouts)=%d", varName, layoutCount, len(spec.groups))
	}
	return spec, nil
}

func extractPipelines(file *ast.File, layouts map[string]pipelineLayoutSpec) ([]pipelineSpec, error) {
	var out []pipelineSpec
	for _, fnName := range []string{"pipelines", "atlasPipeline"} {
		fn := findFuncDecl(file, fnName)
		if fn == nil || fn.Body == nil {
			return nil, fmt.Errorf("function %s not found in internal/gpu/pipeline.go", fnName)
		}
		var err error
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if err != nil {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "createPipeline" {
				return true
			}
			ps, parseErr := parseCreatePipelineCall(call, layouts)
			if parseErr != nil {
				err = parseErr
				return false
			}
			out = append(out, ps)
			return false
		})
		if err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no createPipeline calls found in internal/gpu/pipeline.go")
	}
	return out, nil
}

func parseCreatePipelineCall(call *ast.CallExpr, layouts map[string]pipelineLayoutSpec) (pipelineSpec, error) {
	if len(call.Args) != 6 {
		return pipelineSpec{}, fmt.Errorf("createPipeline expected 6 args, got %d", len(call.Args))
	}
	vs, err := parseStringLit(call.Args[1])
	if err != nil {
		return pipelineSpec{}, err
	}
	fs, err := parseStringLit(call.Args[2])
	if err != nil {
		return pipelineSpec{}, err
	}
	layoutSel, ok := call.Args[5].(*ast.SelectorExpr)
	if !ok {
		return pipelineSpec{}, errors.New("createPipeline layout arg is not a selector")
	}
	layout, ok := layouts[layoutSel.Sel.Name]
	if !ok {
		return pipelineSpec{}, fmt.Errorf("unknown pipeline layout %s for %s:%s", layoutSel.Sel.Name, vs, fs)
	}
	return pipelineSpec{
		vertexEntry:   vs,
		fragmentEntry: fs,
		layout:        layout,
	}, nil
}

func findFuncDecl(file *ast.File, name string) *ast.FuncDecl {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

func parseStringLit(e ast.Expr) (string, error) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != gotoken.STRING {
		return "", errors.New("expected string literal")
	}
	return strconv.Unquote(lit.Value)
}

func parseIntLit(e ast.Expr) (int, error) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != gotoken.INT {
		return 0, errors.New("expected int literal")
	}
	return strconv.Atoi(lit.Value)
}
