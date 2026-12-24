package main

import "fmt"

// sourcePos holds a 1-based line and column inside WGSL source text.
type sourcePos struct {
	line int
	col  int
}

func (p sourcePos) String() string {
	return fmt.Sprintf("%d:%d", p.line, p.col)
}

type wgslError struct {
	pos sourcePos
	msg string
}

func (e *wgslError) Error() string {
	if e.pos.line <= 0 {
		return e.msg
	}
	return fmt.Sprintf("wgsl:%d:%d: %s", e.pos.line, e.pos.col, e.msg)
}

func newWGSLError(pos sourcePos, format string, args ...any) error {
	return &wgslError{pos: pos, msg: fmt.Sprintf(format, args...)}
}

// module is the parsed representation of a WGSL shader module.
type module struct {
	structs []*structDecl
	consts  []*constDecl
	globals []*globalVarDecl
	funcs   []*funcDecl
}

type attr struct {
	pos  sourcePos
	name string
	args []expr
}

type typeExpr struct {
	pos   sourcePos
	name  string
	elem  *typeExpr
	count expr
}

type structField struct {
	pos   sourcePos
	attrs []attr
	name  string
	typ   *typeExpr
}

type structDecl struct {
	pos    sourcePos
	name   string
	fields []structField
}

type constDecl struct {
	pos   sourcePos
	name  string
	typ   *typeExpr
	value expr
}

type globalVarDecl struct {
	pos       sourcePos
	attrs     []attr
	addrSpace string
	name      string
	typ       *typeExpr
	group     int
	binding   int
}

type funcParam struct {
	pos   sourcePos
	attrs []attr
	name  string
	typ   *typeExpr
}

type stageKind uint8

const (
	stageNone stageKind = iota
	stageVertex
	stageFragment
)

type funcDecl struct {
	pos      sourcePos
	attrs    []attr
	stage    stageKind
	name     string
	params   []funcParam
	retAttrs []attr
	retType  *typeExpr
	body     *blockStmt
}

type stmt interface {
	stmtPos() sourcePos
}

type blockStmt struct {
	pos   sourcePos
	stmts []stmt
}

func (s *blockStmt) stmtPos() sourcePos { return s.pos }

type varStmt struct {
	pos     sourcePos
	mutable bool // false for let, true for var
	name    string
	typ     *typeExpr
	init    expr
}

func (s *varStmt) stmtPos() sourcePos { return s.pos }

type assignStmt struct {
	pos sourcePos
	op  string // "=", "+=", "-="
	lhs expr
	rhs expr
}

func (s *assignStmt) stmtPos() sourcePos { return s.pos }

type ifStmt struct {
	pos  sourcePos
	cond expr
	then *blockStmt
	els  stmt // nil, *blockStmt, or *ifStmt
}

func (s *ifStmt) stmtPos() sourcePos { return s.pos }

type forStmt struct {
	pos  sourcePos
	init stmt
	cond expr
	post stmt
	body *blockStmt
}

func (s *forStmt) stmtPos() sourcePos { return s.pos }

type returnStmt struct {
	pos   sourcePos
	value expr
}

func (s *returnStmt) stmtPos() sourcePos { return s.pos }

type breakStmt struct {
	pos sourcePos
}

func (s *breakStmt) stmtPos() sourcePos { return s.pos }

type expr interface {
	exprPos() sourcePos
}

type identExpr struct {
	pos  sourcePos
	name string
}

func (e *identExpr) exprPos() sourcePos { return e.pos }

type numKind uint8

const (
	numAbstractInt numKind = iota
	numI32
	numU32
	numAbstractFloat
	numF32
)

type numberExpr struct {
	pos        sourcePos
	raw        string
	kind       numKind
	isHex      bool
	isHexFloat bool
}

func (e *numberExpr) exprPos() sourcePos { return e.pos }

type boolExpr struct {
	pos sourcePos
	val bool
}

func (e *boolExpr) exprPos() sourcePos { return e.pos }

type unaryExpr struct {
	pos sourcePos
	op  string
	x   expr
}

func (e *unaryExpr) exprPos() sourcePos { return e.pos }

type binaryExpr struct {
	pos   sourcePos
	op    string
	left  expr
	right expr
}

func (e *binaryExpr) exprPos() sourcePos { return e.pos }

type callExpr struct {
	pos     sourcePos
	name    string
	typeArg *typeExpr // non-nil for vecN<T>, array<T, N>, bitcast<T>
	args    []expr
}

func (e *callExpr) exprPos() sourcePos { return e.pos }

type memberExpr struct {
	pos    sourcePos
	base   expr
	member string
}

func (e *memberExpr) exprPos() sourcePos { return e.pos }

type indexExpr struct {
	pos   sourcePos
	base  expr
	index expr
}

func (e *indexExpr) exprPos() sourcePos { return e.pos }
