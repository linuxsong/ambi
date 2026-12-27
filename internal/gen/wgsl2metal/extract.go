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

	visVertex uint8 = 1 << iota
	visFragment

	wantVertexEntryCount   = 6
	wantFragmentEntryCount = 7
	wantTotalEntryCount    = wantVertexEntryCount + wantFragmentEntryCount
)

type resourceKind string

const (
	resourceBuffer  resourceKind = "buffer"
	resourceTexture resourceKind = "texture"
	resourceSampler resourceKind = "sampler"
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

type bindingSpec struct {
	group   int
	binding int
	kind    resourceKind
}

type bglEntrySpec struct {
	binding int
	visMask uint8
	kind    resourceKind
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
	bindings     []bindingSpec // sorted by (group, binding)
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
	bindings, err := uniqueBindings(pipes)
	if err != nil {
		return nil, err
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

func uniqueBindings(pipes []pipelineSpec) ([]bindingSpec, error) {
	seen := make(map[bindingPair]resourceKind)
	for _, ps := range pipes {
		if err := collectPipelineBindings(ps.layout, seen); err != nil {
			return nil, err
		}
	}
	if len(seen) == 0 {
		return nil, errors.New("no resource bindings extracted from ensureLayouts")
	}
	out := make([]bindingSpec, 0, len(seen))
	for bp, kind := range seen {
		out = append(out, bindingSpec{group: bp.group, binding: bp.binding, kind: kind})
	}
	slices.SortFunc(out, func(a, b bindingSpec) int {
		if a.group != b.group {
			return cmp.Compare(a.group, b.group)
		}
		return cmp.Compare(a.binding, b.binding)
	})
	return out, nil
}

func collectPipelineBindings(layout pipelineLayoutSpec, seen map[bindingPair]resourceKind) error {
	for g, bgl := range layout.groups {
		for _, ent := range bgl.entries {
			bp := bindingPair{group: g, binding: ent.binding}
			if prev, exists := seen[bp]; exists && prev != ent.kind {
				return fmt.Errorf("conflicting resource kind for @group(%d) @binding(%d): %s vs %s",
					g, ent.binding, prev, ent.kind)
			}
			seen[bp] = ent.kind
		}
	}
	return nil
}

func extractShaderSource(file *ast.File) (string, error) {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != gotoken.CONST {
			continue
		}
		val, found, err := searchConstSpecs(gd.Specs, "shaderSource")
		if err != nil {
			return "", err
		}
		if found {
			// Preserve exact raw bytes including leading and trailing newlines.
			return val, nil
		}
	}
	return "", errors.New("const shaderSource not found in internal/gpu/pipeline.go")
}

func searchConstSpecs(specs []ast.Spec, target string) (string, bool, error) {
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		val, found, err := findConstString(vs, target)
		if err != nil || found {
			return val, found, err
		}
	}
	return "", false, nil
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
		key, val, err := extractKeyValue(elt, "bind group layout "+varName)
		if err != nil {
			return bglSpec{}, err
		}
		switch key {
		case "Label":
		case "EntryCount":
			v, err := parseIntLit(val)
			if err != nil {
				return bglSpec{}, err
			}
			hasCount, entryCount = true, v
		case "Entries":
			entries, err := parseBGLEntries(val)
			if err != nil {
				return bglSpec{}, err
			}
			spec.entries = entries
		default:
			return bglSpec{}, fmt.Errorf("unknown bind group layout field %s in %s", key, varName)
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
	kindCount := 0
	for _, elt := range cl.Elts {
		key, val, err := extractKeyValue(elt, "bind group layout entry")
		if err != nil {
			return bglEntrySpec{}, err
		}
		applied, err := applyBGLEntryField(&es, &hasBinding, key, val)
		if err != nil {
			return bglEntrySpec{}, err
		}
		if applied {
			kindCount++
		}
	}
	if !hasBinding {
		return bglEntrySpec{}, errors.New("bind group layout entry missing Binding")
	}
	if es.visMask == 0 {
		return bglEntrySpec{}, fmt.Errorf("bind group layout entry binding=%d missing non-zero Visibility", es.binding)
	}
	if kindCount != 1 {
		return bglEntrySpec{}, fmt.Errorf("bind group layout entry binding=%d must specify exactly 1 resource kind, got %d", es.binding, kindCount)
	}
	return es, nil
}

func applyBGLEntryField(es *bglEntrySpec, hasBinding *bool, key string, val ast.Expr) (bool, error) {
	switch key {
	case "Binding":
		v, err := parseIntLit(val)
		if err != nil {
			return false, err
		}
		if v < 0 {
			return false, fmt.Errorf("bind group layout entry Binding must be non-negative, got %d", v)
		}
		es.binding = v
		*hasBinding = true
		return false, nil
	case "Visibility":
		mask, err := parseVisibilityMask(val)
		if err != nil {
			return false, err
		}
		es.visMask = mask
		return false, nil
	case "Buffer":
		return applyBufferKind(es, selectorName(val))
	case "TextureSample":
		return applyTextureKind(es, selectorName(val))
	case "Sampler":
		return applySamplerKind(es, selectorName(val))
	default:
		return false, fmt.Errorf("unknown bind group layout entry field %s", key)
	}
}

func applyBufferKind(es *bglEntrySpec, sel string) (bool, error) {
	switch sel {
	case "BufferBindingUniform", "BufferBindingReadOnlyStorage":
		es.kind = resourceBuffer
		return true, nil
	case "BufferBindingNone":
		return false, nil
	default:
		return false, fmt.Errorf("unsupported Buffer binding enum %q", sel)
	}
}

func applyTextureKind(es *bglEntrySpec, sel string) (bool, error) {
	switch sel {
	case "TextureSampleFloat", "TextureSampleUnfilterableFloat":
		es.kind = resourceTexture
		return true, nil
	case "TextureSampleNone":
		return false, nil
	default:
		return false, fmt.Errorf("unsupported TextureSample enum %q", sel)
	}
}

func applySamplerKind(es *bglEntrySpec, sel string) (bool, error) {
	switch sel {
	case "SamplerBindingFiltering":
		es.kind = resourceSampler
		return true, nil
	case "SamplerBindingNone":
		return false, nil
	default:
		return false, fmt.Errorf("unsupported Sampler binding enum %q", sel)
	}
}

func parsePLComposite(varName string, cl *ast.CompositeLit, bgls map[string]bglSpec) (pipelineLayoutSpec, error) {
	spec := pipelineLayoutSpec{varName: varName}
	hasCount := false
	layoutCount := 0
	for _, elt := range cl.Elts {
		key, val, err := extractKeyValue(elt, "pipeline layout "+varName)
		if err != nil {
			return pipelineLayoutSpec{}, err
		}
		switch key {
		case "Label":
		case "BindGroupLayoutCount":
			v, err := parseIntLit(val)
			if err != nil {
				return pipelineLayoutSpec{}, err
			}
			hasCount, layoutCount = true, v
		case "BindGroupLayouts":
			groups, err := parsePLGroups(varName, val, bgls)
			if err != nil {
				return pipelineLayoutSpec{}, err
			}
			spec.groups = groups
		default:
			return pipelineLayoutSpec{}, fmt.Errorf("unknown pipeline layout field %s in %s", key, varName)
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

func parsePLGroups(varName string, val ast.Expr, bgls map[string]bglSpec) ([]bglSpec, error) {
	arr, ok := val.(*ast.CompositeLit)
	if !ok {
		return nil, errors.New("BindGroupLayouts is not a composite literal")
	}
	groups := make([]bglSpec, 0, len(arr.Elts))
	for _, g := range arr.Elts {
		id, ok := g.(*ast.Ident)
		if !ok {
			return nil, errors.New("BindGroupLayouts element is not an identifier")
		}
		bgl, ok := bgls[id.Name]
		if !ok {
			return nil, fmt.Errorf("unknown bind group layout %s in %s", id.Name, varName)
		}
		groups = append(groups, bgl)
	}
	return groups, nil
}

func extractPipelines(file *ast.File, layouts map[string]pipelineLayoutSpec) ([]pipelineSpec, error) {
	var out []pipelineSpec
	for _, fnName := range []string{"pipelines", "atlasPipeline"} {
		fn := findFuncDecl(file, fnName)
		if fn == nil || fn.Body == nil {
			return nil, fmt.Errorf("function %s not found in internal/gpu/pipeline.go", fnName)
		}
		found, err := collectCreatePipelineCalls(fn.Body, layouts)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	if len(out) == 0 {
		return nil, errors.New("no createPipeline calls found in internal/gpu/pipeline.go")
	}
	return out, nil
}

func collectCreatePipelineCalls(body *ast.BlockStmt, layouts map[string]pipelineLayoutSpec) ([]pipelineSpec, error) {
	var out []pipelineSpec
	var walkErr error
	ast.Inspect(body, func(n ast.Node) bool {
		if walkErr != nil {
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
		ps, err := parseCreatePipelineCall(call, layouts)
		if err != nil {
			walkErr = err
			return false
		}
		out = append(out, ps)
		return false
	})
	if walkErr != nil {
		return nil, walkErr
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

func extractKeyValue(elt ast.Expr, ctxLabel string) (string, ast.Expr, error) {
	kv, ok := elt.(*ast.KeyValueExpr)
	if !ok {
		return "", nil, fmt.Errorf("%s contains non-keyed field", ctxLabel)
	}
	key, ok := kv.Key.(*ast.Ident)
	if !ok {
		return "", nil, fmt.Errorf("%s contains invalid field key", ctxLabel)
	}
	return key.Name, kv.Value, nil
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

func parseVisibilityMask(e ast.Expr) (uint8, error) {
	switch ex := e.(type) {
	case *ast.SelectorExpr:
		switch ex.Sel.Name {
		case "ShaderStageVertex":
			return visVertex, nil
		case "ShaderStageFragment":
			return visFragment, nil
		default:
			return 0, fmt.Errorf("unsupported Visibility stage %q", ex.Sel.Name)
		}
	case *ast.BinaryExpr:
		if ex.Op != gotoken.OR {
			return 0, fmt.Errorf("unsupported Visibility operator %s", ex.Op)
		}
		left, err := parseVisibilityMask(ex.X)
		if err != nil {
			return 0, err
		}
		right, err := parseVisibilityMask(ex.Y)
		if err != nil {
			return 0, err
		}
		return left | right, nil
	default:
		return 0, errors.New("unsupported Visibility expression")
	}
}

func selectorName(e ast.Expr) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	return sel.Sel.Name
}
