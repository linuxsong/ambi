package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

type guardSite struct {
	file string
	line int
}

type guardGroup struct {
	expr  string
	atoms int
	sites []guardSite
}

func extractGuards(fset *token.FileSet, file *ast.File, relPath string) map[string]guardGroup {
	groups := make(map[string]guardGroup)
	record := func(expr ast.Expr) {
		if expr == nil {
			return
		}
		atoms := countAtomicConditions(expr)
		if atoms < 3 {
			return
		}
		norm := canonicalCondition(expr)
		line := fset.Position(expr.Pos()).Line
		g := groups[norm]
		if g.expr == "" {
			g.expr = norm
			g.atoms = atoms
		}
		g.sites = append(g.sites, guardSite{file: relPath, line: line})
		groups[norm] = g
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.IfStmt:
			record(s.Cond)
		case *ast.ForStmt:
			record(s.Cond)
		case *ast.SwitchStmt:
			if s.Tag == nil && s.Body != nil {
				recordSwitchGuards(s.Body, record)
			}
		}
		return true
	})

	for k, g := range groups {
		slices.SortFunc(g.sites, func(a, b guardSite) int {
			return a.line - b.line
		})
		groups[k] = g
	}
	return groups
}

func recordSwitchGuards(body *ast.BlockStmt, record func(ast.Expr)) {
	for _, stmt := range body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, expr := range cc.List {
			record(expr)
		}
	}
}

func countAtomicConditions(expr ast.Expr) int {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return countAtomicConditions(e.X)
	case *ast.UnaryExpr:
		if e.Op == token.NOT {
			return countAtomicConditions(e.X)
		}
		return 1
	case *ast.BinaryExpr:
		if e.Op == token.LAND || e.Op == token.LOR {
			return countAtomicConditions(e.X) + countAtomicConditions(e.Y)
		}
		return 1
	default:
		return 1
	}
}

func canonicalCondition(expr ast.Expr) string {
	expr = unwrapAllParens(expr)
	switch e := expr.(type) {
	case *ast.BinaryExpr:
		if e.Op == token.LAND || e.Op == token.LOR {
			return formatLogicalChain(e, e.Op)
		}
	case *ast.UnaryExpr:
		if e.Op == token.NOT {
			return formatLogicalNot(e.X)
		}
	}
	return printCanonical(stripRedundantParens(expr, 0, false))
}

func formatLogicalChain(root *ast.BinaryExpr, op token.Token) string {
	var parts []ast.Expr
	collectLogicalTerms(root, op, &parts)

	formatted := make([]string, len(parts))
	for i, part := range parts {
		inner := unwrapAllParens(part)
		s := canonicalCondition(inner)
		if needsLogicalParens(inner, op) {
			s = "(" + s + ")"
		}
		formatted[i] = s
	}
	sep := " && "
	if op == token.LOR {
		sep = " || "
	}
	return strings.Join(formatted, sep)
}

func collectLogicalTerms(expr ast.Expr, op token.Token, out *[]ast.Expr) {
	expr = unwrapAllParens(expr)
	if bin, ok := expr.(*ast.BinaryExpr); ok && bin.Op == op {
		collectLogicalTerms(bin.X, op, out)
		collectLogicalTerms(bin.Y, op, out)
		return
	}
	*out = append(*out, expr)
}

func needsLogicalParens(inner ast.Expr, parentOp token.Token) bool {
	bin, ok := inner.(*ast.BinaryExpr)
	if !ok {
		return false
	}
	return (bin.Op == token.LAND || bin.Op == token.LOR) && bin.Op != parentOp
}

func formatLogicalNot(operand ast.Expr) string {
	inner := unwrapAllParens(operand)
	s := canonicalCondition(inner)
	switch inner.(type) {
	case *ast.BinaryExpr, *ast.UnaryExpr:
		return "!(" + s + ")"
	default:
		return "!" + s
	}
}

func unwrapAllParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func stripRedundantParens(expr ast.Expr, parentPrec int, isRight bool) ast.Expr {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		inner := stripRedundantParens(e.X, parentPrec, isRight)
		if canUnwrapParen(inner, parentPrec, isRight) {
			return inner
		}
		return &ast.ParenExpr{X: inner}
	case *ast.BinaryExpr:
		prec := e.Op.Precedence()
		return &ast.BinaryExpr{
			X:  stripRedundantParens(e.X, prec, false),
			Op: e.Op,
			Y:  stripRedundantParens(e.Y, prec, true),
		}
	case *ast.UnaryExpr:
		return &ast.UnaryExpr{
			Op: e.Op,
			X:  stripRedundantParens(e.X, token.UnaryPrec, false),
		}
	case *ast.StarExpr:
		return &ast.StarExpr{
			X: stripRedundantParens(e.X, token.UnaryPrec, false),
		}
	case *ast.CallExpr:
		args := make([]ast.Expr, len(e.Args))
		for i, arg := range e.Args {
			args[i] = stripRedundantParens(arg, 0, false)
		}
		copied := *e
		copied.Fun = stripRedundantParens(e.Fun, token.HighestPrec, false)
		copied.Args = args
		return &copied
	case *ast.IndexExpr:
		copied := *e
		copied.X = stripRedundantParens(e.X, token.HighestPrec, false)
		copied.Index = stripRedundantParens(e.Index, 0, false)
		return &copied
	case *ast.SelectorExpr:
		copied := *e
		copied.X = stripRedundantParens(e.X, token.HighestPrec, false)
		return &copied
	default:
		return expr
	}
}

func canUnwrapParen(inner ast.Expr, parentPrec int, isRight bool) bool {
	if parentPrec == 0 {
		return true
	}
	switch x := inner.(type) {
	case *ast.BinaryExpr:
		prec := x.Op.Precedence()
		if prec > parentPrec {
			return true
		}
		return prec == parentPrec && !isRight && isAssociativeOp(x.Op)
	case *ast.UnaryExpr, *ast.StarExpr:
		return parentPrec < token.UnaryPrec
	case *ast.Ident, *ast.BasicLit, *ast.SelectorExpr, *ast.CallExpr, *ast.IndexExpr, *ast.CompositeLit, *ast.TypeAssertExpr:
		return true
	default:
		return parentPrec < token.HighestPrec
	}
}

func isAssociativeOp(op token.Token) bool {
	return op == token.ADD || op == token.MUL || op == token.AND || op == token.OR || op == token.XOR || op == token.LAND || op == token.LOR
}

func formatGuardSites(sites []guardSite) string {
	parts := make([]string, len(sites))
	for i, s := range sites {
		parts[i] = fmt.Sprintf("%s:%d", s.file, s.line)
	}
	return strings.Join(parts, ", ")
}
