package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"strconv"
)

const (
	visVertex uint8 = 1 << iota
	visFragment
)

type bglEntrySpec struct {
	binding       int
	hasBinding    bool
	visMask       uint8
	isUniformBuf  bool
	textureSample string // "", "unfilterable-float", "float"
	isSampler     bool
}

type bglSpec struct {
	varName string
	label   string
	entries []bglEntrySpec
}

type pipelineLayoutSpec struct {
	varName string
	label   string
	groups  []bglSpec
}

type pipelineSpec struct {
	vertexEntry   string
	fragmentEntry string
	strideConst   string
	strideBytes   uint64
	premultiplied bool
	layout        pipelineLayoutSpec
}

type extractedRepo struct {
	shaderSource string
	wgslSHA256   string
	pipelines    []pipelineSpec
}

func extractFromFS(fsys fs.FS) (*extractedRepo, error) {
	pipeSrc, err := fs.ReadFile(fsys, "internal/gpu/pipeline.go")
	if err != nil {
		return nil, fmt.Errorf("read internal/gpu/pipeline.go: %w", err)
	}
	layerSrc, err := fs.ReadFile(fsys, "internal/gpu/layer.go")
	if err != nil {
		return nil, fmt.Errorf("read internal/gpu/layer.go: %w", err)
	}
	return extractFromSources(pipeSrc, layerSrc)
}

func extractFromSources(pipeSrc, layerSrc []byte) (*extractedRepo, error) {
	fset := gotoken.NewFileSet()
	pipeFile, err := goparser.ParseFile(fset, "internal/gpu/pipeline.go", pipeSrc, 0)
	if err != nil {
		return nil, fmt.Errorf("parse pipeline.go: %w", err)
	}
	layerFile, err := goparser.ParseFile(fset, "internal/gpu/layer.go", layerSrc, 0)
	if err != nil {
		return nil, fmt.Errorf("parse layer.go: %w", err)
	}
	shaderSrc, err := extractShaderSource(pipeFile)
	if err != nil {
		return nil, err
	}
	strides, err := extractStrideConsts(pipeFile, layerFile)
	if err != nil {
		return nil, err
	}
	layouts, err := extractPipelineLayouts(pipeFile)
	if err != nil {
		return nil, err
	}
	pipes, err := extractPipelines(pipeFile, strides, layouts)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(shaderSrc))
	return &extractedRepo{
		shaderSource: shaderSrc,
		wgslSHA256:   hex.EncodeToString(sum[:]),
		pipelines:    pipes,
	}, nil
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

func extractStrideConsts(files ...*ast.File) (map[string]uint64, error) {
	structSizes := make(map[string]uint64)
	for _, f := range files {
		collectInstanceStructSizes(f, structSizes)
	}
	strides := make(map[string]uint64)
	for _, f := range files {
		if err := collectStrideConsts(f, structSizes, strides); err != nil {
			return nil, err
		}
	}
	return strides, nil
}

func collectInstanceStructSizes(file *ast.File, out map[string]uint64) {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != gotoken.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			sz, ok := vec4StructByteSize(st)
			if ok {
				out[ts.Name.Name] = sz
			}
		}
	}
}

func vec4StructByteSize(st *ast.StructType) (uint64, bool) {
	if st.Fields == nil || len(st.Fields.List) == 0 {
		return 0, false
	}
	var count uint64
	for _, f := range st.Fields.List {
		arr, ok := f.Type.(*ast.ArrayType)
		if !ok {
			return 0, false
		}
		lenLit, ok := arr.Len.(*ast.BasicLit)
		if !ok || lenLit.Kind != gotoken.INT || lenLit.Value != "4" {
			return 0, false
		}
		elem, ok := arr.Elt.(*ast.Ident)
		if !ok || elem.Name != "float32" {
			return 0, false
		}
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
		count += uint64(n)
	}
	return count * 16, true
}

func collectStrideConsts(file *ast.File, structSizes, out map[string]uint64) error {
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
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				typeName, ok := matchSizeofComposite(vs.Values[i])
				if !ok {
					continue
				}
				sz, ok := structSizes[typeName]
				if !ok {
					return fmt.Errorf("stride const %s references non-[4]float32 struct %s", name.Name, typeName)
				}
				out[name.Name] = sz
			}
		}
	}
	return nil
}

func matchSizeofComposite(e ast.Expr) (string, bool) {
	outer, ok := e.(*ast.CallExpr)
	if !ok || len(outer.Args) != 1 {
		return "", false
	}
	if id, ok := outer.Fun.(*ast.Ident); ok && id.Name == "uint64" {
		return matchSizeofComposite(outer.Args[0])
	}
	sel, ok := outer.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Sizeof" {
		return "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "unsafe" {
		return "", false
	}
	cl, ok := outer.Args[0].(*ast.CompositeLit)
	if !ok {
		return "", false
	}
	id, ok := cl.Type.(*ast.Ident)
	if !ok {
		return "", false
	}
	return id.Name, true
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
	// Handle two-return helpers such as `g0, err = createBGL(...)`.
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
			val, err := parseStringLit(kv.Value)
			if err != nil {
				return bglSpec{}, err
			}
			spec.label = val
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
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return bglEntrySpec{}, errors.New("bind group layout entry contains non-keyed field")
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return bglEntrySpec{}, errors.New("bind group layout entry contains invalid field key")
		}
		if err := applyBGLEntryField(&es, key.Name, kv.Value); err != nil {
			return bglEntrySpec{}, err
		}
	}
	if !es.hasBinding {
		return bglEntrySpec{}, errors.New("bind group layout entry missing Binding")
	}
	if es.visMask == 0 {
		return bglEntrySpec{}, fmt.Errorf("bind group layout entry binding=%d missing non-zero Visibility", es.binding)
	}
	kinds := 0
	if es.isUniformBuf {
		kinds++
	}
	if es.textureSample != "" {
		kinds++
	}
	if es.isSampler {
		kinds++
	}
	if kinds != 1 {
		return bglEntrySpec{}, fmt.Errorf("bind group layout entry binding=%d must specify exactly 1 resource kind, got %d", es.binding, kinds)
	}
	return es, nil
}

func applyBGLEntryField(es *bglEntrySpec, name string, val ast.Expr) error {
	switch name {
	case "Binding":
		v, err := parseIntLit(val)
		if err != nil {
			return err
		}
		if v < 0 {
			return fmt.Errorf("bind group layout entry Binding must be non-negative, got %d", v)
		}
		es.binding = v
		es.hasBinding = true
	case "Visibility":
		mask, err := parseVisibilityMask(val)
		if err != nil {
			return err
		}
		es.visMask = mask
	case "Buffer":
		switch sel := selectorName(val); sel {
		case "BufferBindingUniform":
			es.isUniformBuf = true
		case "BufferBindingUndefined":
		default:
			return fmt.Errorf("unsupported Buffer binding enum %q", sel)
		}
	case "TextureSample":
		switch sel := selectorName(val); sel {
		case "TextureSampleUnfilterableFloat":
			es.textureSample = "unfilterable-float"
		case "TextureSampleFloat":
			es.textureSample = "float"
		case "TextureSampleUndefined":
		default:
			return fmt.Errorf("unsupported TextureSample enum %q", sel)
		}
	case "Sampler":
		switch sel := selectorName(val); sel {
		case "SamplerBindingFiltering", "SamplerBindingNonFiltering", "SamplerBindingComparison":
			es.isSampler = true
		case "SamplerBindingUndefined":
		default:
			return fmt.Errorf("unsupported Sampler binding enum %q", sel)
		}
	default:
		return fmt.Errorf("unknown bind group layout entry field %s", name)
	}
	return nil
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
			val, err := parseStringLit(kv.Value)
			if err != nil {
				return pipelineLayoutSpec{}, err
			}
			spec.label = val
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

func extractPipelines(file *ast.File, strides map[string]uint64, layouts map[string]pipelineLayoutSpec) ([]pipelineSpec, error) {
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
			ps, parseErr := parseCreatePipelineCall(call, strides, layouts)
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

func parseCreatePipelineCall(call *ast.CallExpr, strides map[string]uint64, layouts map[string]pipelineLayoutSpec) (pipelineSpec, error) {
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
	strideID, ok := call.Args[3].(*ast.Ident)
	if !ok {
		return pipelineSpec{}, errors.New("createPipeline stride arg is not an identifier")
	}
	strideBytes, ok := strides[strideID.Name]
	if !ok {
		return pipelineSpec{}, fmt.Errorf("unknown stride const %s for %s:%s", strideID.Name, vs, fs)
	}
	premul, err := parseBoolIdent(call.Args[4])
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
		strideConst:   strideID.Name,
		strideBytes:   strideBytes,
		premultiplied: premul,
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

func parseBoolIdent(e ast.Expr) (bool, error) {
	id, ok := e.(*ast.Ident)
	if !ok || (id.Name != "true" && id.Name != "false") {
		return false, errors.New("expected boolean literal")
	}
	return id.Name == "true", nil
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
