package main

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

type spvModule struct {
	Stage string
	Entry string
	Words []uint32
}

func (m spvModule) canonicalKey() string {
	return m.Stage + ":" + m.Entry
}

type extractedRepo struct {
	wgslSHA256  string
	spirvSHA256 string
	modules     []spvModule
}

func extractRepoDigests(fsys fs.FS) (wgslSHA, spirvSHA string, err error) {
	pipeSrc, err := fs.ReadFile(fsys, "internal/gpu/pipeline.go")
	if err != nil {
		return "", "", fmt.Errorf("read internal/gpu/pipeline.go: %w", err)
	}
	liveWGSL, err := extractWGSLShaderSourceSHA256(pipeSrc)
	if err != nil {
		return "", "", err
	}
	digestSrc, err := fs.ReadFile(fsys, spvDigestFileRel)
	if err != nil {
		return "", "", fmt.Errorf("read %s: %w", spvDigestFileRel, err)
	}
	spvWGSL, spvSHA, err := parseDigestGoFile(digestSrc)
	if err != nil {
		return "", "", err
	}
	if liveWGSL != spvWGSL {
		return "", "", fmt.Errorf("WGSL SHA-256 drift: internal/gpu/pipeline.go=%s, %s=%s", liveWGSL, spvDigestFileRel, spvWGSL)
	}
	return liveWGSL, spvSHA, nil
}

func extractWGSLShaderSourceSHA256(pipeSrc []byte) (string, error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, "internal/gpu/pipeline.go", pipeSrc, 0)
	if err != nil {
		return "", fmt.Errorf("parse pipeline.go: %w", err)
	}
	var shaderSrc string
	found := false
	err = forEachTopLevelValue(file, gotoken.CONST, func(name string, value ast.Expr) error {
		if name != "shaderSource" {
			return nil
		}
		v, parseErr := parseStringLit(value)
		if parseErr != nil {
			return fmt.Errorf("parse shaderSource: %w", parseErr)
		}
		shaderSrc = v
		found = true
		return nil
	})
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("internal/gpu/pipeline.go missing const shaderSource")
	}
	return sha256Hex([]byte(shaderSrc)), nil
}

func extractSPVFromRepo(fsys fs.FS) (*extractedRepo, error) {
	wgslSHA, spirvSHA, err := extractRepoDigests(fsys)
	if err != nil {
		return nil, err
	}
	spvSrc, err := fs.ReadFile(fsys, spvSourceFileRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", spvSourceFileRel, err)
	}
	modules, err := parseSPVGoFile(spvSrc)
	if err != nil {
		return nil, err
	}
	if len(modules) != len(expectedModuleContracts) {
		return nil, fmt.Errorf("extracted %d SPIR-V modules, want %d", len(modules), len(expectedModuleContracts))
	}
	slices.SortFunc(modules, func(a, b spvModule) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	for _, m := range modules {
		if _, ok := expectedModuleContracts[m.canonicalKey()]; !ok {
			return nil, fmt.Errorf("unexpected SPIR-V module %q", m.canonicalKey())
		}
	}
	gotSPV := canonicalSPIRVSHA256(modules)
	if gotSPV != spirvSHA {
		return nil, fmt.Errorf("SPIR-V SHA-256 mismatch: computed %s, expected %s", gotSPV, spirvSHA)
	}
	return &extractedRepo{
		wgslSHA256:  wgslSHA,
		spirvSHA256: spirvSHA,
		modules:     modules,
	}, nil
}

func parseDigestGoFile(src []byte) (wgslSHA, spirvSHA string, err error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, spvDigestFileRel, src, 0)
	if err != nil {
		return "", "", fmt.Errorf("parse %s: %w", spvDigestFileRel, err)
	}
	err = forEachTopLevelValue(file, gotoken.CONST, func(name string, value ast.Expr) error {
		switch name {
		case "ExpectedWGSLSHA256":
			v, parseErr := parseStringLit(value)
			if parseErr != nil {
				return fmt.Errorf("parse ExpectedWGSLSHA256: %w", parseErr)
			}
			wgslSHA = v
		case "ExpectedSPIRVSHA256":
			v, parseErr := parseStringLit(value)
			if parseErr != nil {
				return fmt.Errorf("parse ExpectedSPIRVSHA256: %w", parseErr)
			}
			spirvSHA = v
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if wgslSHA == "" || spirvSHA == "" {
		return "", "", fmt.Errorf("%s missing ExpectedWGSLSHA256 or ExpectedSPIRVSHA256", spvDigestFileRel)
	}
	return wgslSHA, spirvSHA, nil
}

func parseD3D11DigestGoFile(src []byte, rel string) (wgslSHA, spirvSHA, dxbcSHA, compVer, compSHA string, err error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, rel, src, 0)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("parse %s: %w", rel, err)
	}
	err = forEachTopLevelValue(file, gotoken.CONST, func(name string, value ast.Expr) error {
		v, parseErr := parseStringLit(value)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", name, parseErr)
		}
		switch name {
		case "ExpectedWGSLSHA256":
			wgslSHA = v
		case "ExpectedSPIRVSHA256":
			spirvSHA = v
		case "ExpectedDXBCSHA256":
			dxbcSHA = v
		case "ShaderCompilerVersion":
			compVer = v
		case "ShaderCompilerSHA256":
			compSHA = v
		}
		return nil
	})
	if err != nil {
		return "", "", "", "", "", err
	}
	if wgslSHA == "" || spirvSHA == "" || dxbcSHA == "" {
		return "", "", "", "", "", fmt.Errorf("%s missing required SHA-256 constants", rel)
	}
	if compVer == "" || compSHA == "" {
		return "", "", "", "", "", fmt.Errorf("%s missing required compiler metadata constants", rel)
	}
	return wgslSHA, spirvSHA, dxbcSHA, compVer, compSHA, nil
}

func parseSPVGoFile(src []byte) ([]spvModule, error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, spvSourceFileRel, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", spvSourceFileRel, err)
	}
	arrays := make(map[string][]uint32)
	var tableExpr *ast.CompositeLit
	err = forEachTopLevelValue(file, gotoken.VAR, func(name string, value ast.Expr) error {
		if name == "precompiledSPIRVModules" {
			cl, ok := value.(*ast.CompositeLit)
			if !ok {
				return errors.New("precompiledSPIRVModules is not a composite literal")
			}
			tableExpr = cl
			return nil
		}
		if !strings.HasPrefix(name, "spv") {
			return nil
		}
		words, parseErr := parseUint32SliceLit(value)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", name, parseErr)
		}
		arrays[name] = words
		return nil
	})
	if err != nil {
		return nil, err
	}
	if tableExpr == nil {
		return nil, fmt.Errorf("%s missing precompiledSPIRVModules table", spvSourceFileRel)
	}
	return collectSPVModules(tableExpr, arrays)
}

func collectSPVModules(tableExpr *ast.CompositeLit, arrays map[string][]uint32) ([]spvModule, error) {
	modules := make([]spvModule, 0, len(tableExpr.Elts))
	usedVars := make(map[string]bool, len(tableExpr.Elts))
	for _, elt := range tableExpr.Elts {
		cl, ok := elt.(*ast.CompositeLit)
		if !ok {
			return nil, errors.New("precompiledSPIRVModules entry is not a composite literal")
		}
		mod, varRef, parseErr := parseSPVEntry(cl, arrays)
		if parseErr != nil {
			return nil, parseErr
		}
		if usedVars[varRef] {
			return nil, fmt.Errorf("duplicate slice reference %s", varRef)
		}
		usedVars[varRef] = true
		modules = append(modules, mod)
	}
	if len(usedVars) != len(arrays) {
		return nil, fmt.Errorf("found %d spv* slices but table references %d", len(arrays), len(usedVars))
	}
	return modules, nil
}

func parseSPVEntry(cl *ast.CompositeLit, arrays map[string][]uint32) (spvModule, string, error) {
	var mod spvModule
	var varRef string
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return spvModule{}, "", errors.New("precompiledSPIRVModules entry contains non-keyed field")
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return spvModule{}, "", errors.New("precompiledSPIRVModules entry contains invalid key")
		}
		var err error
		switch key.Name {
		case "stageName":
			mod.Stage, err = parseStringLit(kv.Value)
		case "entry":
			mod.Entry, err = parseStringLit(kv.Value)
		case "words":
			id, ok := kv.Value.(*ast.Ident)
			if !ok {
				return spvModule{}, "", errors.New("words field must be identifier")
			}
			varRef = id.Name
		}
		if err != nil {
			return spvModule{}, "", err
		}
	}
	if mod.Stage != stageVertex && mod.Stage != stageFragment {
		return spvModule{}, "", fmt.Errorf("invalid stage %q", mod.Stage)
	}
	if mod.Entry == "" || varRef == "" {
		return spvModule{}, "", errors.New("missing entry or words reference")
	}
	words, ok := arrays[varRef]
	if !ok {
		return spvModule{}, "", fmt.Errorf("unknown SPIR-V slice variable %q", varRef)
	}
	mod.Words = words
	return mod, varRef, nil
}

func forEachTopLevelValue(file *ast.File, tok gotoken.Token, fn func(name string, value ast.Expr) error) error {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != tok {
			continue
		}
		if err := walkValueSpecs(gd.Specs, fn); err != nil {
			return err
		}
	}
	return nil
}

func walkValueSpecs(specs []ast.Spec, fn func(name string, value ast.Expr) error) error {
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range vs.Names {
			if i >= len(vs.Values) {
				continue
			}
			if err := fn(name.Name, vs.Values[i]); err != nil {
				return err
			}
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

func parseUint32SliceLit(e ast.Expr) ([]uint32, error) {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, errors.New("expected []uint32 composite literal")
	}
	out := make([]uint32, 0, len(cl.Elts))
	for _, elt := range cl.Elts {
		lit, ok := elt.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.INT {
			return nil, errors.New("expected integer literal in []uint32")
		}
		v, err := strconv.ParseUint(lit.Value, 0, 32)
		if err != nil {
			return nil, fmt.Errorf("parse uint32 %q: %w", lit.Value, err)
		}
		out = append(out, uint32(v))
	}
	return out, nil
}
