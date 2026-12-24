package main

import (
	"strings"
)

type parser struct {
	tokens []token
	idx    int
}

func parseModule(src string) (*module, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: toks}
	mod := &module{}
	for p.cur().kind != tokEOF {
		if err := p.parseTopDecl(mod); err != nil {
			return nil, err
		}
	}
	return mod, nil
}

func (p *parser) cur() token {
	if p.idx >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.idx]
}

func (p *parser) next() token {
	tok := p.cur()
	if p.idx < len(p.tokens) {
		p.idx++
	}
	return tok
}

func (p *parser) matchPunct(s string) bool {
	if p.cur().kind == tokPunct && p.cur().text == s {
		p.idx++
		return true
	}
	return false
}

func (p *parser) expectPunct(s string) error {
	tok := p.cur()
	if tok.kind == tokPunct && tok.text == s {
		p.idx++
		return nil
	}
	return newWGSLError(tok.pos, "expected %q, got %q", s, tok.text)
}

func (p *parser) matchIdent(s string) bool {
	if p.cur().kind == tokIdent && p.cur().text == s {
		p.idx++
		return true
	}
	return false
}

func (p *parser) expectIdent() (token, error) {
	tok := p.cur()
	if tok.kind != tokIdent {
		return token{}, newWGSLError(tok.pos, "expected identifier, got %q", tok.text)
	}
	p.idx++
	return tok, nil
}

func (p *parser) parseTopDecl(mod *module) error {
	attrs, err := p.parseAttrs()
	if err != nil {
		return err
	}
	tok := p.cur()
	if tok.kind != tokIdent {
		return newWGSLError(tok.pos, "unexpected top-level token %q", tok.text)
	}
	switch tok.text {
	case "const":
		if len(attrs) != 0 {
			return newWGSLError(tok.pos, "attributes are not supported on const declarations")
		}
		d, err := p.parseConstDecl()
		if err != nil {
			return err
		}
		mod.consts = append(mod.consts, d)
		return nil
	case "struct":
		if len(attrs) != 0 {
			return newWGSLError(tok.pos, "attributes are not supported on struct declarations")
		}
		d, err := p.parseStructDecl()
		if err != nil {
			return err
		}
		mod.structs = append(mod.structs, d)
		return nil
	case "var":
		d, err := p.parseGlobalVarDecl(attrs)
		if err != nil {
			return err
		}
		mod.globals = append(mod.globals, d)
		return nil
	case "fn":
		d, err := p.parseFuncDecl(attrs)
		if err != nil {
			return err
		}
		mod.funcs = append(mod.funcs, d)
		return nil
	default:
		return newWGSLError(tok.pos, "unsupported top-level declaration %q", tok.text)
	}
}

func (p *parser) parseAttrs() ([]attr, error) {
	var out []attr
	for p.cur().kind == tokPunct && p.cur().text == "@" {
		at := p.next()
		nameTok, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		a := attr{pos: at.pos, name: nameTok.text}
		if p.matchPunct("(") {
			args, err := p.parseArgList(")")
			if err != nil {
				return nil, err
			}
			a.args = args
		}
		out = append(out, a)
	}
	return out, nil
}

func (p *parser) parseConstDecl() (*constDecl, error) {
	kw := p.next()
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	var typ *typeExpr
	if p.matchPunct(":") {
		typ, err = p.parseTypeExpr()
		if err != nil {
			return nil, err
		}
	}
	if err := p.expectPunct("="); err != nil {
		return nil, err
	}
	val, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	return &constDecl{pos: kw.pos, name: name.text, typ: typ, value: val}, nil
}

func (p *parser) parseStructDecl() (*structDecl, error) {
	kw := p.next()
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	decl := &structDecl{pos: kw.pos, name: name.text}
	for !p.matchPunct("}") {
		if p.cur().kind == tokEOF {
			return nil, newWGSLError(kw.pos, "unterminated struct %q", name.text)
		}
		attrs, err := p.parseAttrs()
		if err != nil {
			return nil, err
		}
		fname, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		ftyp, err := p.parseTypeExpr()
		if err != nil {
			return nil, err
		}
		decl.fields = append(decl.fields, structField{
			pos:   fname.pos,
			attrs: attrs,
			name:  fname.text,
			typ:   ftyp,
		})
		if !p.matchPunct(",") {
			if err := p.expectPunct("}"); err != nil {
				return nil, err
			}
			break
		}
	}
	// WGSL permits an optional trailing semicolon after struct definitions.
	p.matchPunct(";")
	return decl, nil
}

func (p *parser) parseGlobalVarDecl(attrs []attr) (*globalVarDecl, error) {
	kw := p.next()
	decl := &globalVarDecl{pos: kw.pos, attrs: attrs, group: -1, binding: -1}
	if p.matchPunct("<") {
		addr, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if addr.text != "uniform" {
			return nil, newWGSLError(addr.pos, "unsupported global address space %q", addr.text)
		}
		decl.addrSpace = addr.text
		if err := p.expectPunct(">"); err != nil {
			return nil, err
		}
	}
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(":"); err != nil {
		return nil, err
	}
	typ, err := p.parseTypeExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	decl.name = name.text
	decl.typ = typ
	return decl, nil
}

func (p *parser) parseFuncDecl(attrs []attr) (*funcDecl, error) {
	kw := p.next()
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	stage, err := parseStageAttrs(attrs)
	if err != nil {
		return nil, err
	}
	params, err := p.parseFuncParams()
	if err != nil {
		return nil, err
	}
	var retAttrs []attr
	var retType *typeExpr
	if p.matchPunct("->") {
		retAttrs, err = p.parseAttrs()
		if err != nil {
			return nil, err
		}
		retType, err = p.parseTypeExpr()
		if err != nil {
			return nil, err
		}
	}
	body, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	return &funcDecl{
		pos:      kw.pos,
		attrs:    attrs,
		stage:    stage,
		name:     name.text,
		params:   params,
		retAttrs: retAttrs,
		retType:  retType,
		body:     body,
	}, nil
}

func parseStageAttrs(attrs []attr) (stageKind, error) {
	stage := stageNone
	for _, a := range attrs {
		switch a.name {
		case "vertex":
			if stage != stageNone || len(a.args) != 0 {
				return stageNone, newWGSLError(a.pos, "invalid @vertex attribute")
			}
			stage = stageVertex
		case "fragment":
			if stage != stageNone || len(a.args) != 0 {
				return stageNone, newWGSLError(a.pos, "invalid @fragment attribute")
			}
			stage = stageFragment
		default:
			return stageNone, newWGSLError(a.pos, "unsupported function attribute @%s", a.name)
		}
	}
	return stage, nil
}

func (p *parser) parseFuncParams() ([]funcParam, error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	var params []funcParam
	for !p.matchPunct(")") {
		if p.cur().kind == tokEOF {
			return nil, newWGSLError(p.cur().pos, "unterminated parameter list")
		}
		attrs, err := p.parseAttrs()
		if err != nil {
			return nil, err
		}
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(":"); err != nil {
			return nil, err
		}
		typ, err := p.parseTypeExpr()
		if err != nil {
			return nil, err
		}
		params = append(params, funcParam{pos: name.pos, attrs: attrs, name: name.text, typ: typ})
		if !p.matchPunct(",") {
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			break
		}
	}
	return params, nil
}

func (p *parser) parseTypeExpr() (*typeExpr, error) {
	nameTok, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	te := &typeExpr{pos: nameTok.pos, name: nameTok.text}
	if !p.matchPunct("<") {
		return te, nil
	}
	elem, err := p.parseTypeExpr()
	if err != nil {
		return nil, err
	}
	te.elem = elem
	if nameTok.text == "array" {
		if err := p.expectPunct(","); err != nil {
			return nil, err
		}
		cnt, err := p.parseArrayCount()
		if err != nil {
			return nil, err
		}
		te.count = cnt
	}
	if err := p.expectPunct(">"); err != nil {
		return nil, err
	}
	return te, nil
}

func (p *parser) parseBlock() (*blockStmt, error) {
	tok := p.cur()
	if err := p.expectPunct("{"); err != nil {
		return nil, err
	}
	blk := &blockStmt{pos: tok.pos}
	for !p.matchPunct("}") {
		if p.cur().kind == tokEOF {
			return nil, newWGSLError(tok.pos, "unterminated block")
		}
		s, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		blk.stmts = append(blk.stmts, s)
	}
	return blk, nil
}

func (p *parser) parseStmt() (stmt, error) {
	tok := p.cur()
	if tok.kind == tokIdent {
		switch tok.text {
		case "let":
			return p.parseVarStmt(false, true)
		case "var":
			return p.parseVarStmt(true, true)
		case "if":
			return p.parseIfStmt()
		case "for":
			return p.parseForStmt()
		case "return":
			return p.parseReturnStmt()
		case "break":
			p.next()
			if err := p.expectPunct(";"); err != nil {
				return nil, err
			}
			return &breakStmt{pos: tok.pos}, nil
		case "switch", "loop", "while", "continue", "discard", "const":
			return nil, newWGSLError(tok.pos, "unsupported statement keyword %q", tok.text)
		}
	}
	s, err := p.parseAssignStmt(true)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (p *parser) parseVarStmt(mutable, needSemi bool) (*varStmt, error) {
	kw := p.next()
	name, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	var typ *typeExpr
	if p.matchPunct(":") {
		typ, err = p.parseTypeExpr()
		if err != nil {
			return nil, err
		}
	}
	var initExpr expr
	if p.matchPunct("=") {
		initExpr, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	} else if !mutable {
		return nil, newWGSLError(kw.pos, "let declaration %q requires an initializer", name.text)
	}
	if typ == nil && initExpr == nil {
		return nil, newWGSLError(kw.pos, "var declaration %q requires a type or initializer", name.text)
	}
	if needSemi {
		if err := p.expectPunct(";"); err != nil {
			return nil, err
		}
	}
	return &varStmt{pos: kw.pos, mutable: mutable, name: name.text, typ: typ, init: initExpr}, nil
}

func (p *parser) parseIfStmt() (*ifStmt, error) {
	kw := p.next()
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	thenBlk, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	s := &ifStmt{pos: kw.pos, cond: cond, then: thenBlk}
	if !p.matchIdent("else") {
		return s, nil
	}
	if p.cur().kind == tokIdent && p.cur().text == "if" {
		elsIf, err := p.parseIfStmt()
		if err != nil {
			return nil, err
		}
		s.els = elsIf
		return s, nil
	}
	elsBlk, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	s.els = elsBlk
	return s, nil
}

func (p *parser) parseForStmt() (*forStmt, error) {
	kw := p.next()
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	initStmt, err := p.parseForInit()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	var cond expr
	if p.cur().kind != tokPunct || p.cur().text != ";" {
		cond, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	var post stmt
	if p.cur().kind != tokPunct || p.cur().text != ")" {
		post, err = p.parseAssignStmt(false)
		if err != nil {
			return nil, err
		}
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	body, err := p.parseBlock()
	if err != nil {
		return nil, err
	}
	return &forStmt{pos: kw.pos, init: initStmt, cond: cond, post: post, body: body}, nil
}

func (p *parser) parseForInit() (stmt, error) {
	if p.cur().kind == tokPunct && p.cur().text == ";" {
		return nil, nil
	}
	if p.cur().kind == tokIdent && p.cur().text == "var" {
		return p.parseVarStmt(true, false)
	}
	return p.parseAssignStmt(false)
}

func (p *parser) parseReturnStmt() (*returnStmt, error) {
	kw := p.next()
	rs := &returnStmt{pos: kw.pos}
	if p.matchPunct(";") {
		return rs, nil
	}
	val, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectPunct(";"); err != nil {
		return nil, err
	}
	rs.value = val
	return rs, nil
}

func (p *parser) parseAssignStmt(needSemi bool) (*assignStmt, error) {
	lhs, err := p.parsePostfix()
	if err != nil {
		return nil, err
	}
	opTok := p.cur()
	if opTok.kind != tokPunct || (opTok.text != "=" && opTok.text != "+=" && opTok.text != "-=") {
		return nil, newWGSLError(opTok.pos, "expected assignment operator, got %q", opTok.text)
	}
	p.next()
	rhs, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if needSemi {
		if err := p.expectPunct(";"); err != nil {
			return nil, err
		}
	}
	return &assignStmt{pos: opTok.pos, op: opTok.text, lhs: lhs, rhs: rhs}, nil
}

func (p *parser) parseExpr() (expr, error) {
	return p.parseBinary(0)
}

func (p *parser) parseBinary(minPrec int) (expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.cur()
		prec := binaryPrec(tok)
		if prec < minPrec {
			return left, nil
		}
		p.next()
		right, err := p.parseBinary(prec + 1)
		if err != nil {
			return nil, err
		}
		left = &binaryExpr{pos: tok.pos, op: tok.text, left: left, right: right}
	}
}

func binaryPrec(tok token) int {
	if tok.kind != tokPunct {
		return -1
	}
	switch tok.text {
	case "||":
		return 1
	case "&&":
		return 2
	case "&":
		return 3
	case "==", "!=":
		return 4
	case "<", "<=", ">", ">=":
		return 5
	case "+", "-":
		return 6
	case "*", "/", "%":
		return 7
	default:
		return -1
	}
}

func (p *parser) parseUnary() (expr, error) {
	tok := p.cur()
	if tok.kind == tokPunct && (tok.text == "!" || tok.text == "-") {
		p.next()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryExpr{pos: tok.pos, op: tok.text, x: x}, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (expr, error) {
	base, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.cur()
		if p.matchPunct(".") {
			name, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			base = &memberExpr{pos: name.pos, base: base, member: name.text}
			continue
		}
		if p.matchPunct("[") {
			idx, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct("]"); err != nil {
				return nil, err
			}
			base = &indexExpr{pos: tok.pos, base: base, index: idx}
			continue
		}
		return base, nil
	}
}

func (p *parser) parsePrimary() (expr, error) {
	tok := p.cur()
	if tok.kind == tokPunct && tok.text == "(" {
		p.next()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
		return inner, nil
	}
	if tok.kind == tokNumber {
		p.next()
		return parseNumberLiteral(tok)
	}
	if tok.kind == tokIdent {
		return p.parseIdentPrimary()
	}
	return nil, newWGSLError(tok.pos, "unexpected expression token %q", tok.text)
}

func (p *parser) parseIdentPrimary() (expr, error) {
	tok := p.next()
	switch tok.text {
	case "true":
		return &boolExpr{pos: tok.pos, val: true}, nil
	case "false":
		return &boolExpr{pos: tok.pos, val: false}, nil
	}
	if p.canStartTypeArg(tok.text) {
		te, err := p.parseGenericCallType(tok)
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct("("); err != nil {
			return nil, err
		}
		args, err := p.parseArgList(")")
		if err != nil {
			return nil, err
		}
		return &callExpr{pos: tok.pos, name: tok.text, typeArg: te, args: args}, nil
	}
	if p.matchPunct("(") {
		args, err := p.parseArgList(")")
		if err != nil {
			return nil, err
		}
		return &callExpr{pos: tok.pos, name: tok.text, args: args}, nil
	}
	return &identExpr{pos: tok.pos, name: tok.text}, nil
}

func (p *parser) canStartTypeArg(name string) bool {
	if p.cur().kind != tokPunct || p.cur().text != "<" {
		return false
	}
	switch name {
	case "vec2", "vec3", "vec4", "array", "bitcast":
		return true
	default:
		return false
	}
}

func (p *parser) parseGenericCallType(head token) (*typeExpr, error) {
	if err := p.expectPunct("<"); err != nil {
		return nil, err
	}
	elem, err := p.parseTypeExpr()
	if err != nil {
		return nil, err
	}
	te := &typeExpr{pos: head.pos, name: head.text, elem: elem}
	if head.text == "array" {
		if err := p.expectPunct(","); err != nil {
			return nil, err
		}
		cnt, err := p.parseArrayCount()
		if err != nil {
			return nil, err
		}
		te.count = cnt
	}
	if err := p.expectPunct(">"); err != nil {
		return nil, err
	}
	if head.text == "bitcast" {
		return elem, nil
	}
	return te, nil
}

func (p *parser) parseArrayCount() (expr, error) {
	// Parse above relational precedence (5) so '>' closes array<T, N>.
	return p.parseBinary(6)
}

func (p *parser) parseArgList(closePunct string) ([]expr, error) {
	var args []expr
	for !p.matchPunct(closePunct) {
		if p.cur().kind == tokEOF {
			return nil, newWGSLError(p.cur().pos, "unterminated argument list")
		}
		a, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, a)
		if !p.matchPunct(",") {
			if err := p.expectPunct(closePunct); err != nil {
				return nil, err
			}
			break
		}
	}
	return args, nil
}

func parseNumberLiteral(tok token) (*numberExpr, error) {
	raw := tok.text
	lower := strings.ToLower(raw)
	isHex := strings.HasPrefix(lower, "0x")
	isHexFloat := isHex && strings.Contains(lower, "p")
	switch {
	case strings.HasSuffix(lower, "h"):
		return nil, newWGSLError(tok.pos, "f16 literal %q is not supported", raw)
	case strings.HasSuffix(lower, "u"):
		if isHexFloat || strings.Contains(lower, ".") {
			return nil, newWGSLError(tok.pos, "invalid uint literal %q", raw)
		}
		return &numberExpr{pos: tok.pos, raw: raw, kind: numU32, isHex: isHex}, nil
	case strings.HasSuffix(lower, "i"):
		if isHexFloat || strings.Contains(lower, ".") {
			return nil, newWGSLError(tok.pos, "invalid int literal %q", raw)
		}
		return &numberExpr{pos: tok.pos, raw: raw, kind: numI32, isHex: isHex}, nil
	case (!isHex || isHexFloat) && strings.HasSuffix(lower, "f"):
		return &numberExpr{pos: tok.pos, raw: raw, kind: numF32, isHex: isHex, isHexFloat: isHexFloat}, nil
	case isHexFloat || strings.ContainsAny(lower, ".e"):
		if !isHex || isHexFloat {
			return &numberExpr{pos: tok.pos, raw: raw, kind: numAbstractFloat, isHex: isHex, isHexFloat: isHexFloat}, nil
		}
		return &numberExpr{pos: tok.pos, raw: raw, kind: numAbstractInt, isHex: true}, nil
	default:
		return &numberExpr{pos: tok.pos, raw: raw, kind: numAbstractInt, isHex: isHex}, nil
	}
}
