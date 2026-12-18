package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
)

type closureStat struct {
	line      int
	maxDepth  int
	branches  int
	canonical string
}

type funcStat struct {
	key       string
	line      int
	maxDepth  int
	branches  int
	canonical string
	closures  []closureStat
}

type fileAnalysis struct {
	generated bool
	funcs     []funcStat
	funcByKey map[string]int
	guards    map[string]guardGroup
}

func parseAndAnalyzeFile(relPath string, src []byte) (*fileAnalysis, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	if ast.IsGenerated(file) {
		return &fileAnalysis{generated: true}, nil
	}

	res := &fileAnalysis{
		funcByKey: make(map[string]int),
	}
	nameCounts := make(map[string]int)

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			stat := analyzeFuncDecl(fset, d, nameCounts)
			if stat != nil {
				res.funcByKey[stat.key] = len(res.funcs)
				res.funcs = append(res.funcs, *stat)
			}
		case *ast.GenDecl:
			for _, stat := range analyzeGenDeclClosures(fset, d, nameCounts) {
				res.funcByKey[stat.key] = len(res.funcs)
				res.funcs = append(res.funcs, stat)
			}
		}
	}

	res.guards = extractGuards(fset, file, relPath)
	return res, nil
}

func analyzeFuncDecl(fset *token.FileSet, fn *ast.FuncDecl, nameCounts map[string]int) *funcStat {
	if fn.Body == nil {
		return nil
	}
	baseKey := buildFuncKey(fn)
	key := uniqueFuncKey(baseKey, nameCounts)

	copied := *fn
	copied.Doc = nil
	canonical := printCanonical(&copied)

	w := &depthWalker{fset: fset}
	w.walkBlock(fn.Body, 0)

	return &funcStat{
		key:       key,
		line:      fset.Position(fn.Pos()).Line,
		maxDepth:  w.maxDepth,
		branches:  w.branches,
		canonical: canonical,
		closures:  w.closures,
	}
}

func analyzeGenDeclClosures(fset *token.FileSet, gd *ast.GenDecl, nameCounts map[string]int) []funcStat {
	if gd.Tok != token.VAR {
		return nil
	}
	var out []funcStat
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		out = append(out, analyzeValueSpecClosures(fset, vs, nameCounts)...)
	}
	return out
}

func analyzeValueSpecClosures(fset *token.FileSet, vs *ast.ValueSpec, nameCounts map[string]int) []funcStat {
	if len(vs.Names) == len(vs.Values) && len(vs.Names) > 0 {
		var out []funcStat
		for i, name := range vs.Names {
			specNode := &ast.ValueSpec{
				Names:  []*ast.Ident{name},
				Type:   vs.Type,
				Values: []ast.Expr{vs.Values[i]},
			}
			if stat := collectSpecClosures(fset, name.Name, vs.Values[i].Pos(), []ast.Expr{vs.Values[i]}, specNode, nameCounts); stat != nil {
				out = append(out, *stat)
			}
		}
		return out
	}
	if stat := collectSpecClosures(fset, valueSpecLabel(vs), vs.Pos(), vs.Values, vs, nameCounts); stat != nil {
		return []funcStat{*stat}
	}
	return nil
}

func collectSpecClosures(fset *token.FileSet, label string, pos token.Pos, values []ast.Expr, canonicalNode any, nameCounts map[string]int) *funcStat {
	w := &depthWalker{fset: fset}
	for _, val := range values {
		w.collectExprClosures(val)
	}
	if len(w.closures) == 0 {
		return nil
	}
	return &funcStat{
		key:       uniqueFuncKey("var:"+label, nameCounts),
		line:      fset.Position(pos).Line,
		canonical: printCanonical(canonicalNode),
		closures:  w.closures,
	}
}

func valueSpecLabel(vs *ast.ValueSpec) string {
	if len(vs.Names) > 0 {
		return vs.Names[0].Name
	}
	return "init"
}

func buildFuncKey(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recvType := printCanonical(fn.Recv.List[0].Type)
	if strings.HasPrefix(recvType, "*") {
		return "(" + recvType + ")." + fn.Name.Name
	}
	return recvType + "." + fn.Name.Name
}

func uniqueFuncKey(base string, counts map[string]int) string {
	counts[base]++
	if counts[base] == 1 {
		return base
	}
	return fmt.Sprintf("%s#%d", base, counts[base])
}

func printCanonical(node any) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, token.NewFileSet(), node)
	return buf.String()
}

type depthWalker struct {
	fset     *token.FileSet
	maxDepth int
	branches int
	closures []closureStat
}

func (w *depthWalker) recordDepth(depth int) {
	if depth > w.maxDepth {
		w.maxDepth = depth
	}
}

func (w *depthWalker) walkBlock(block *ast.BlockStmt, depth int) {
	if block == nil {
		return
	}
	for _, stmt := range block.List {
		w.walkStmt(stmt, depth)
	}
}

func (w *depthWalker) walkStmt(stmt ast.Stmt, depth int) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.IfStmt:
		w.walkIf(s, depth)
	case *ast.ForStmt:
		w.branches++
		nextDepth := depth + 1
		w.recordDepth(nextDepth)
		w.walkStmt(s.Init, depth)
		w.collectExprClosures(s.Cond)
		w.walkStmt(s.Post, depth)
		w.walkBlock(s.Body, nextDepth)
	case *ast.RangeStmt:
		w.branches++
		nextDepth := depth + 1
		w.recordDepth(nextDepth)
		w.collectExprClosures(s.Key)
		w.collectExprClosures(s.Value)
		w.collectExprClosures(s.X)
		w.walkBlock(s.Body, nextDepth)
	case *ast.SwitchStmt:
		w.walkStmt(s.Init, depth)
		w.collectExprClosures(s.Tag)
		w.walkSwitchBody(s.Body, depth)
	case *ast.TypeSwitchStmt:
		w.walkStmt(s.Init, depth)
		w.walkStmt(s.Assign, depth)
		w.walkSwitchBody(s.Body, depth)
	case *ast.SelectStmt:
		w.walkSelectBody(s.Body, depth)
	case *ast.BlockStmt:
		w.walkBlock(s, depth)
	case *ast.LabeledStmt:
		w.walkStmt(s.Stmt, depth)
	default:
		w.collectNodeClosures(stmt)
	}
}

func (w *depthWalker) walkIf(s *ast.IfStmt, depth int) {
	w.branches++
	nextDepth := depth + 1
	w.recordDepth(nextDepth)
	w.walkStmt(s.Init, depth)
	w.collectExprClosures(s.Cond)
	w.walkBlock(s.Body, nextDepth)
	if s.Else == nil {
		return
	}
	if elseIf, ok := s.Else.(*ast.IfStmt); ok {
		// Else-if chains stay at the same nesting depth as the leading if.
		w.walkIf(elseIf, depth)
		return
	}
	w.walkStmt(s.Else, nextDepth)
}

func (w *depthWalker) walkSwitchBody(body *ast.BlockStmt, depth int) {
	if body == nil {
		return
	}
	nextDepth := depth + 1
	for _, stmt := range body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		w.branches++
		w.recordDepth(nextDepth)
		for _, expr := range cc.List {
			w.collectExprClosures(expr)
		}
		for _, inner := range cc.Body {
			w.walkStmt(inner, nextDepth)
		}
	}
}

func (w *depthWalker) walkSelectBody(body *ast.BlockStmt, depth int) {
	if body == nil {
		return
	}
	nextDepth := depth + 1
	for _, stmt := range body.List {
		cc, ok := stmt.(*ast.CommClause)
		if !ok {
			continue
		}
		w.branches++
		w.recordDepth(nextDepth)
		w.walkStmt(cc.Comm, depth)
		for _, inner := range cc.Body {
			w.walkStmt(inner, nextDepth)
		}
	}
}

func (w *depthWalker) collectExprClosures(expr ast.Expr) {
	if expr == nil {
		return
	}
	w.collectNodeClosures(expr)
}

func (w *depthWalker) collectNodeClosures(node ast.Node) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		lit, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}
		w.analyzeClosure(lit)
		return false
	})
}

func (w *depthWalker) analyzeClosure(lit *ast.FuncLit) {
	idx := len(w.closures)
	w.closures = append(w.closures, closureStat{})

	inner := &depthWalker{fset: w.fset}
	inner.walkBlock(lit.Body, 0)

	w.closures[idx] = closureStat{
		line:      w.fset.Position(lit.Pos()).Line,
		maxDepth:  inner.maxDepth,
		branches:  inner.branches,
		canonical: printCanonical(lit),
	}
	w.closures = append(w.closures, inner.closures...)
}
