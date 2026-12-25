package main

import (
	"fmt"
	"slices"
)

type typeKind uint8

const (
	tyVoid typeKind = iota
	tyAbstractInt
	tyAbstractFloat
	tyF32
	tyI32
	tyU32
	tyBool
	tyVec
	tyArray
	tyStruct
	tyTexture2D
	tySampler
)

type wgslType struct {
	kind       typeKind
	vecLen     int
	elem       *wgslType
	arrayLen   int
	structDecl *structDecl
}

var (
	typeVoid          = &wgslType{kind: tyVoid}
	typeAbstractInt   = &wgslType{kind: tyAbstractInt}
	typeAbstractFloat = &wgslType{kind: tyAbstractFloat}
	typeF32           = &wgslType{kind: tyF32}
	typeI32           = &wgslType{kind: tyI32}
	typeU32           = &wgslType{kind: tyU32}
	typeBool          = &wgslType{kind: tyBool}
	typeSampler       = &wgslType{kind: tySampler}
)

func vecType(n int, elem *wgslType) *wgslType {
	return &wgslType{kind: tyVec, vecLen: n, elem: elem}
}

func (t *wgslType) isAbstract() bool {
	return t != nil && (t.kind == tyAbstractInt || t.kind == tyAbstractFloat)
}

func (t *wgslType) isScalarFloat() bool {
	return t != nil && (t.kind == tyF32 || t.kind == tyAbstractFloat)
}

func (t *wgslType) isScalarInt() bool {
	return t != nil && (t.kind == tyI32 || t.kind == tyU32 || t.kind == tyAbstractInt)
}

func (t *wgslType) isScalarNumeric() bool {
	return t.isScalarFloat() || t.isScalarInt()
}

func (t *wgslType) isConcreteScalar() bool {
	return t != nil && (t.kind == tyF32 || t.kind == tyI32 || t.kind == tyU32 || t.kind == tyBool)
}

func (t *wgslType) equals(other *wgslType) bool {
	if t == nil || other == nil {
		return t == other
	}
	if t.kind != other.kind || t.vecLen != other.vecLen || t.arrayLen != other.arrayLen {
		return false
	}
	if t.structDecl != other.structDecl {
		return false
	}
	if t.elem != nil || other.elem != nil {
		return t.elem.equals(other.elem)
	}
	return true
}

func (t *wgslType) String() string {
	if t == nil {
		return "<nil>"
	}
	switch t.kind {
	case tyVoid:
		return "void"
	case tyAbstractInt:
		return "abstract-int"
	case tyAbstractFloat:
		return "abstract-float"
	case tyF32:
		return "f32"
	case tyI32:
		return "i32"
	case tyU32:
		return "u32"
	case tyBool:
		return "bool"
	case tyVec:
		return fmt.Sprintf("vec%d<%s>", t.vecLen, t.elem.String())
	case tyArray:
		return fmt.Sprintf("array<%s, %d>", t.elem.String(), t.arrayLen)
	case tyStruct:
		return t.structDecl.name
	case tyTexture2D:
		return fmt.Sprintf("texture_2d<%s>", t.elem.String())
	case tySampler:
		return "sampler"
	default:
		return "unknown"
	}
}

type callKind uint8

const (
	callUser callKind = iota
	callBuiltin
	callTypeCtor
	callBitcast
)

type checkedModule struct {
	mod           *module
	structs       map[string]*structDecl
	structFields  map[string]map[string]structField
	consts        map[string]*constDecl
	constTypes    map[*constDecl]*wgslType
	constInts     map[string]int64
	globals       map[string]*globalVarDecl
	globalTypes   map[*globalVarDecl]*wgslType
	funcs         map[string]*funcDecl
	funcParams    map[*funcDecl][]*wgslType
	funcRet       map[*funcDecl]*wgslType
	exprTypes     map[expr]*wgslType
	numKinds      map[*numberExpr]numKind
	varTypes      map[*varStmt]*wgslType
	swizzles      map[*memberExpr]bool
	callKinds     map[*callExpr]callKind
	bitcastPairs  map[*callExpr][2]typeKind
	texDimsUnwrap map[*callExpr]*callExpr // vec2<f32>(textureDimensions(t)) -> inner call
	inForInit     map[*varStmt]bool
	paramTypes    map[*funcDecl]map[string]*wgslType
}

type typeChecker struct {
	cm     *checkedModule
	scopes []map[string]*wgslType
	curFn  *funcDecl
}

func checkModule(mod *module) (*checkedModule, error) {
	cm := &checkedModule{
		mod:           mod,
		structs:       make(map[string]*structDecl),
		structFields:  make(map[string]map[string]structField),
		consts:        make(map[string]*constDecl),
		constTypes:    make(map[*constDecl]*wgslType),
		constInts:     make(map[string]int64),
		globals:       make(map[string]*globalVarDecl),
		globalTypes:   make(map[*globalVarDecl]*wgslType),
		funcs:         make(map[string]*funcDecl),
		funcParams:    make(map[*funcDecl][]*wgslType),
		funcRet:       make(map[*funcDecl]*wgslType),
		exprTypes:     make(map[expr]*wgslType),
		numKinds:      make(map[*numberExpr]numKind),
		varTypes:      make(map[*varStmt]*wgslType),
		swizzles:      make(map[*memberExpr]bool),
		callKinds:     make(map[*callExpr]callKind),
		bitcastPairs:  make(map[*callExpr][2]typeKind),
		texDimsUnwrap: make(map[*callExpr]*callExpr),
		inForInit:     make(map[*varStmt]bool),
		paramTypes:    make(map[*funcDecl]map[string]*wgslType),
	}
	tc := &typeChecker{cm: cm}
	if err := tc.registerDecls(); err != nil {
		return nil, err
	}
	if err := tc.checkConsts(); err != nil {
		return nil, err
	}
	if err := tc.checkStructFieldTypes(); err != nil {
		return nil, err
	}
	if err := tc.checkGlobals(); err != nil {
		return nil, err
	}
	if err := tc.registerFuncSigs(); err != nil {
		return nil, err
	}
	for _, fn := range mod.funcs {
		if err := tc.checkFuncBody(fn); err != nil {
			return nil, err
		}
	}
	return cm, nil
}

func (tc *typeChecker) registerDecls() error {
	for _, s := range tc.cm.mod.structs {
		if _, dup := tc.cm.structs[s.name]; dup {
			return newWGSLError(s.pos, "duplicate struct %q", s.name)
		}
		tc.cm.structs[s.name] = s
		fields := make(map[string]structField, len(s.fields))
		for _, f := range s.fields {
			if _, dup := fields[f.name]; dup {
				return newWGSLError(f.pos, "duplicate field %q in struct %q", f.name, s.name)
			}
			fields[f.name] = f
		}
		tc.cm.structFields[s.name] = fields
	}
	for _, c := range tc.cm.mod.consts {
		if _, dup := tc.cm.consts[c.name]; dup {
			return newWGSLError(c.pos, "duplicate const %q", c.name)
		}
		tc.cm.consts[c.name] = c
	}
	for _, g := range tc.cm.mod.globals {
		if _, dup := tc.cm.globals[g.name]; dup {
			return newWGSLError(g.pos, "duplicate global %q", g.name)
		}
		tc.cm.globals[g.name] = g
	}
	for _, fn := range tc.cm.mod.funcs {
		if _, dup := tc.cm.funcs[fn.name]; dup {
			return newWGSLError(fn.pos, "duplicate function %q", fn.name)
		}
		tc.cm.funcs[fn.name] = fn
	}
	return nil
}

func (tc *typeChecker) checkConsts() error {
	visiting := make(map[string]bool, len(tc.cm.mod.consts))
	for _, c := range tc.cm.mod.consts {
		if err := tc.checkSingleConst(c, visiting); err != nil {
			return err
		}
	}
	return nil
}

func (tc *typeChecker) checkStructFieldTypes() error {
	for _, s := range tc.cm.mod.structs {
		for _, f := range s.fields {
			ft, err := tc.resolveType(f.typ)
			if err != nil {
				return err
			}
			if containsHandleType(ft) {
				return newWGSLError(f.pos, "handle type %s is not supported in struct field %s.%s", ft, s.name, f.name)
			}
		}
	}
	return nil
}

func (tc *typeChecker) checkSingleConst(c *constDecl, visiting map[string]bool) error {
	if tc.cm.constTypes[c] != nil {
		return nil
	}
	if visiting[c.name] {
		return newWGSLError(c.pos, "cyclic const dependency involving %q", c.name)
	}
	visiting[c.name] = true
	var depErr error
	walkExpr(c.value, func(e expr) bool {
		if depErr != nil {
			return false
		}
		switch ex := e.(type) {
		case *identExpr:
			if _, isGlobal := tc.cm.globals[ex.name]; isGlobal {
				depErr = newWGSLError(ex.pos, "const %q cannot reference global %q", c.name, ex.name)
				return false
			}
			if dep, exists := tc.cm.consts[ex.name]; exists {
				depErr = tc.checkSingleConst(dep, visiting)
			}
		case *callExpr:
			if _, isUserFn := tc.cm.funcs[ex.name]; isUserFn {
				depErr = newWGSLError(ex.pos, "const %q cannot call user function %q", c.name, ex.name)
				return false
			}
		}
		return depErr == nil
	})
	delete(visiting, c.name)
	if depErr != nil {
		return depErr
	}
	var declType *wgslType
	var err error
	if c.typ != nil {
		declType, err = tc.resolveType(c.typ)
		if err != nil {
			return err
		}
	}
	valType, err := tc.checkExpr(c.value, declType)
	if err != nil {
		return err
	}
	if declType != nil {
		if err := tc.coerceExpr(c.value, declType); err != nil {
			return err
		}
	} else {
		declType = concretizeDefault(valType)
		tc.concretizeExprDefault(c.value, declType)
	}
	if !declType.isConcreteScalar() {
		return newWGSLError(c.pos, "const %q must have concrete scalar type, got %s", c.name, declType)
	}
	tc.cm.constTypes[c] = declType
	if declType.kind == tyI32 || declType.kind == tyU32 {
		if v, ok := tc.evalConstInt(c.value); ok {
			tc.cm.constInts[c.name] = v
		}
	}
	return nil
}

func (tc *typeChecker) checkGlobals() error {
	for _, g := range tc.cm.mod.globals {
		t, err := tc.resolveType(g.typ)
		if err != nil {
			return err
		}
		if err := tc.parseGlobalBindingAttrs(g); err != nil {
			return err
		}
		if t.kind == tyTexture2D && t.elem.kind != tyF32 {
			return newWGSLError(g.pos, "unsupported texture_2d element type %s", t.elem)
		}
		tc.cm.globalTypes[g] = t
	}
	return nil
}

func (tc *typeChecker) parseGlobalBindingAttrs(g *globalVarDecl) error {
	for _, a := range g.attrs {
		if len(a.args) != 1 {
			return newWGSLError(a.pos, "@%s requires exactly 1 argument", a.name)
		}
		v, ok := tc.evalConstInt(a.args[0])
		if !ok || v < 0 {
			return newWGSLError(a.pos, "@%s requires a non-negative integer constant", a.name)
		}
		switch a.name {
		case "group":
			g.group = int(v)
		case "binding":
			g.binding = int(v)
		default:
			return newWGSLError(a.pos, "unsupported global attribute @%s", a.name)
		}
	}
	if g.group < 0 || g.binding < 0 {
		return newWGSLError(g.pos, "global %q requires @group and @binding attributes", g.name)
	}
	return nil
}

func (tc *typeChecker) registerFuncSigs() error {
	for _, fn := range tc.cm.mod.funcs {
		ptypes := make([]*wgslType, len(fn.params))
		pmap := make(map[string]*wgslType, len(fn.params))
		for i, p := range fn.params {
			t, err := tc.resolveType(p.typ)
			if err != nil {
				return err
			}
			if containsHandleType(t) {
				return newWGSLError(p.pos, "handle type %s is not supported as a function parameter", t)
			}
			ptypes[i] = t
			pmap[p.name] = t
		}
		tc.cm.funcParams[fn] = ptypes
		tc.cm.paramTypes[fn] = pmap
		if fn.retType == nil {
			tc.cm.funcRet[fn] = typeVoid
			continue
		}
		rt, err := tc.resolveType(fn.retType)
		if err != nil {
			return err
		}
		if containsHandleType(rt) {
			return newWGSLError(fn.retType.pos, "handle type %s is not supported as a function return type", rt)
		}
		tc.cm.funcRet[fn] = rt
	}
	return nil
}

func containsHandleType(t *wgslType) bool {
	if t == nil {
		return false
	}
	if t.kind == tyTexture2D || t.kind == tySampler {
		return true
	}
	if t.kind == tyArray {
		return containsHandleType(t.elem)
	}
	return false
}

func (tc *typeChecker) checkFuncBody(fn *funcDecl) error {
	tc.curFn = fn
	tc.scopes = tc.scopes[:0]
	tc.pushScope()
	for i, p := range fn.params {
		tc.scopes[len(tc.scopes)-1][p.name] = tc.cm.funcParams[fn][i]
	}
	err := tc.checkBlock(fn.body, false)
	tc.popScope()
	tc.curFn = nil
	return err
}

func (tc *typeChecker) pushScope() {
	tc.scopes = append(tc.scopes, make(map[string]*wgslType))
}

func (tc *typeChecker) popScope() {
	tc.scopes = tc.scopes[:len(tc.scopes)-1]
}

func (tc *typeChecker) lookupVar(name string) (*wgslType, bool) {
	for _, scope := range slices.Backward(tc.scopes) {
		if t, ok := scope[name]; ok {
			return t, true
		}
	}
	if c, ok := tc.cm.consts[name]; ok {
		return tc.cm.constTypes[c], true
	}
	if g, ok := tc.cm.globals[name]; ok {
		return tc.cm.globalTypes[g], true
	}
	return nil, false
}

func (tc *typeChecker) checkBlock(blk *blockStmt, pushNew bool) error {
	if pushNew {
		tc.pushScope()
		defer tc.popScope()
	}
	for _, s := range blk.stmts {
		if err := tc.checkStmt(s); err != nil {
			return err
		}
	}
	return nil
}

func (tc *typeChecker) checkStmt(s stmt) error {
	switch st := s.(type) {
	case *varStmt:
		return tc.checkVarStmt(st)
	case *assignStmt:
		return tc.checkAssignStmt(st)
	case *ifStmt:
		return tc.checkIfStmt(st)
	case *forStmt:
		return tc.checkForStmt(st)
	case *returnStmt:
		return tc.checkReturnStmt(st)
	case *breakStmt:
		return nil
	default:
		return newWGSLError(s.stmtPos(), "unsupported statement node")
	}
}

func (tc *typeChecker) checkVarStmt(st *varStmt) error {
	var declType *wgslType
	var err error
	if st.typ != nil {
		declType, err = tc.resolveType(st.typ)
		if err != nil {
			return err
		}
	}
	if st.init != nil {
		initType, err := tc.checkExpr(st.init, declType)
		if err != nil {
			return err
		}
		if declType == nil {
			declType = concretizeDefault(initType)
			tc.concretizeExprDefault(st.init, declType)
		} else if err := tc.coerceExpr(st.init, declType); err != nil {
			return err
		}
	}
	if declType == nil || declType.kind == tyVoid {
		return newWGSLError(st.pos, "cannot determine type of %q", st.name)
	}
	if containsHandleType(declType) {
		return newWGSLError(st.pos, "handle type %s is not supported in local declaration %q", declType, st.name)
	}
	tc.cm.varTypes[st] = declType
	tc.scopes[len(tc.scopes)-1][st.name] = declType
	return nil
}

func (tc *typeChecker) checkAssignStmt(st *assignStmt) error {
	lhsType, err := tc.checkExpr(st.lhs, nil)
	if err != nil {
		return err
	}
	if _, err := tc.checkExpr(st.rhs, lhsType); err != nil {
		return err
	}
	if st.op == "=" {
		return tc.coerceExpr(st.rhs, lhsType)
	}
	rhsType := tc.cm.exprTypes[st.rhs]
	res, err := tc.checkArithmeticBinary(st.pos, st.op[:1], st.lhs, st.rhs, lhsType, rhsType)
	if err != nil {
		return err
	}
	if !res.equals(lhsType) {
		return newWGSLError(st.pos, "compound assignment %s cannot assign %s to %s", st.op, res, lhsType)
	}
	return nil
}

func (tc *typeChecker) checkIfStmt(st *ifStmt) error {
	ct, err := tc.checkExpr(st.cond, typeBool)
	if err != nil {
		return err
	}
	if ct.kind != tyBool {
		return newWGSLError(st.cond.exprPos(), "if condition must be bool, got %s", ct)
	}
	if err := tc.checkBlock(st.then, true); err != nil {
		return err
	}
	if st.els == nil {
		return nil
	}
	if elsIf, ok := st.els.(*ifStmt); ok {
		return tc.checkIfStmt(elsIf)
	}
	elsBlk, ok := st.els.(*blockStmt)
	if !ok {
		return newWGSLError(st.els.stmtPos(), "invalid else branch")
	}
	return tc.checkBlock(elsBlk, true)
}

func (tc *typeChecker) checkForStmt(st *forStmt) error {
	tc.pushScope()
	defer tc.popScope()
	if st.init != nil {
		if vs, ok := st.init.(*varStmt); ok {
			tc.cm.inForInit[vs] = true
		}
		if err := tc.checkStmt(st.init); err != nil {
			return err
		}
	}
	if st.cond != nil {
		ct, err := tc.checkExpr(st.cond, typeBool)
		if err != nil {
			return err
		}
		if ct.kind != tyBool {
			return newWGSLError(st.cond.exprPos(), "for condition must be bool, got %s", ct)
		}
	}
	if st.post != nil {
		if err := tc.checkStmt(st.post); err != nil {
			return err
		}
	}
	return tc.checkBlock(st.body, false)
}

func (tc *typeChecker) checkReturnStmt(st *returnStmt) error {
	want := tc.cm.funcRet[tc.curFn]
	if st.value == nil {
		if want.kind != tyVoid {
			return newWGSLError(st.pos, "missing return value for function %q", tc.curFn.name)
		}
		return nil
	}
	if want.kind == tyVoid {
		return newWGSLError(st.pos, "void function %q cannot return a value", tc.curFn.name)
	}
	if _, err := tc.checkExpr(st.value, want); err != nil {
		return err
	}
	return tc.coerceExpr(st.value, want)
}

func (tc *typeChecker) resolveType(te *typeExpr) (*wgslType, error) {
	switch te.name {
	case "f32":
		return typeF32, nil
	case "i32":
		return typeI32, nil
	case "u32":
		return typeU32, nil
	case "bool":
		return typeBool, nil
	case "sampler":
		return typeSampler, nil
	case "vec2", "vec3", "vec4":
		if te.elem == nil {
			return nil, newWGSLError(te.pos, "%s requires an element type", te.name)
		}
		elem, err := tc.resolveType(te.elem)
		if err != nil {
			return nil, err
		}
		if !elem.isConcreteScalar() {
			return nil, newWGSLError(te.pos, "unsupported vector element type %s", elem)
		}
		return vecType(int(te.name[3]-'0'), elem), nil
	case "array":
		return tc.resolveArrayType(te)
	case "texture_2d":
		if te.elem == nil {
			return nil, newWGSLError(te.pos, "texture_2d requires an element type")
		}
		elem, err := tc.resolveType(te.elem)
		if err != nil {
			return nil, err
		}
		return &wgslType{kind: tyTexture2D, elem: elem}, nil
	default:
		sd, ok := tc.cm.structs[te.name]
		if !ok {
			return nil, newWGSLError(te.pos, "unknown type %q", te.name)
		}
		return &wgslType{kind: tyStruct, structDecl: sd}, nil
	}
}

func (tc *typeChecker) resolveArrayType(te *typeExpr) (*wgslType, error) {
	if te.elem == nil || te.count == nil {
		return nil, newWGSLError(te.pos, "array requires element type and length")
	}
	elem, err := tc.resolveType(te.elem)
	if err != nil {
		return nil, err
	}
	if elem.kind == tyArray {
		return nil, newWGSLError(te.pos, "arrays of arrays are not supported in GLSL ES 3.00")
	}
	n, ok := tc.evalConstInt(te.count)
	if !ok || n <= 0 {
		return nil, newWGSLError(te.count.exprPos(), "array length must be a positive integer constant")
	}
	return &wgslType{kind: tyArray, elem: elem, arrayLen: int(n)}, nil
}

func (tc *typeChecker) checkExpr(e expr, hint *wgslType) (*wgslType, error) {
	var t *wgslType
	var err error
	switch ex := e.(type) {
	case *identExpr:
		t, err = tc.checkIdent(ex)
	case *numberExpr:
		t = tc.checkNumber(ex, hint)
	case *boolExpr:
		t = typeBool
	case *unaryExpr:
		t, err = tc.checkUnary(ex, hint)
	case *binaryExpr:
		t, err = tc.checkBinary(ex, hint)
	case *memberExpr:
		t, err = tc.checkMember(ex)
	case *indexExpr:
		t, err = tc.checkIndex(ex)
	case *callExpr:
		t, err = tc.checkCall(ex)
	default:
		return nil, newWGSLError(e.exprPos(), "unsupported expression node")
	}
	if err != nil {
		return nil, err
	}
	tc.cm.exprTypes[e] = t
	return t, nil
}

func (tc *typeChecker) checkIdent(e *identExpr) (*wgslType, error) {
	t, ok := tc.lookupVar(e.name)
	if !ok {
		return nil, newWGSLError(e.pos, "undefined identifier %q", e.name)
	}
	return t, nil
}

func (tc *typeChecker) checkNumber(e *numberExpr, hint *wgslType) *wgslType {
	if e.kind == numAbstractInt && hint != nil {
		switch hint.kind {
		case tyI32:
			tc.cm.numKinds[e] = numI32
			return typeI32
		case tyU32:
			tc.cm.numKinds[e] = numU32
			return typeU32
		case tyF32:
			tc.cm.numKinds[e] = numF32
			return typeF32
		default:
		}
	}
	if e.kind == numAbstractFloat && hint != nil && hint.kind == tyF32 {
		tc.cm.numKinds[e] = numF32
		return typeF32
	}
	tc.cm.numKinds[e] = e.kind
	switch e.kind {
	case numI32:
		return typeI32
	case numU32:
		return typeU32
	case numF32:
		return typeF32
	case numAbstractFloat:
		return typeAbstractFloat
	default:
		return typeAbstractInt
	}
}

func (tc *typeChecker) checkUnary(e *unaryExpr, hint *wgslType) (*wgslType, error) {
	inner, err := tc.checkExpr(e.x, hint)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case "!":
		if inner.kind != tyBool {
			return nil, newWGSLError(e.pos, "logical ! requires bool, got %s", inner)
		}
		return typeBool, nil
	case "-":
		if inner.isScalarNumeric() || (inner.kind == tyVec && inner.elem.isScalarNumeric()) {
			return inner, nil
		}
		return nil, newWGSLError(e.pos, "unary - unsupported for %s", inner)
	default:
		return nil, newWGSLError(e.pos, "unsupported unary operator %q", e.op)
	}
}

func (tc *typeChecker) checkBinary(e *binaryExpr, hint *wgslType) (*wgslType, error) {
	var operandHint *wgslType
	switch e.op {
	case "&", "+", "-", "*", "/", "%":
		operandHint = hint
	}
	lt, err := tc.checkExpr(e.left, operandHint)
	if err != nil {
		return nil, err
	}
	rt, err := tc.checkExpr(e.right, operandHint)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case "&&", "||":
		if lt.kind != tyBool || rt.kind != tyBool {
			return nil, newWGSLError(e.pos, "operator %s requires bool operands, got %s and %s", e.op, lt, rt)
		}
		return typeBool, nil
	case "&":
		return tc.checkBitwiseAnd(e.pos, e.left, e.right, lt, rt)
	case "==", "!=", "<", "<=", ">", ">=":
		return tc.checkComparison(e.pos, e.op, e.left, e.right, lt, rt)
	case "+", "-", "*", "/", "%":
		return tc.checkArithmeticBinary(e.pos, e.op, e.left, e.right, lt, rt)
	default:
		return nil, newWGSLError(e.pos, "unsupported binary operator %q", e.op)
	}
}

func (tc *typeChecker) checkBitwiseAnd(pos sourcePos, left, right expr, lt, rt *wgslType) (*wgslType, error) {
	common := unifyScalar(lt, rt)
	if common == nil || (common.kind != tyI32 && common.kind != tyU32 && common.kind != tyAbstractInt) {
		return nil, newWGSLError(pos, "operator & requires matching integer operands, got %s and %s", lt, rt)
	}
	target := concretizeDefault(common)
	tc.concretizeExprDefault(left, target)
	tc.concretizeExprDefault(right, target)
	return target, nil
}

func sameLenVec(a, b *wgslType) bool {
	return a.kind == tyVec && b.kind == tyVec && a.vecLen == b.vecLen
}

func (tc *typeChecker) checkComparison(pos sourcePos, op string, left, right expr, lt, rt *wgslType) (*wgslType, error) {
	if sameLenVec(lt, rt) {
		common := unifyScalar(lt.elem, rt.elem)
		if common == nil {
			return nil, newWGSLError(pos, "incompatible vector operands for %s: %s and %s", op, lt, rt)
		}
		return vecType(lt.vecLen, typeBool), nil
	}
	if lt.kind == tyBool && rt.kind == tyBool && (op == "==" || op == "!=") {
		return typeBool, nil
	}
	common := unifyScalar(lt, rt)
	if common == nil {
		return nil, newWGSLError(pos, "incompatible operands for %s: %s and %s", op, lt, rt)
	}
	target := concretizeDefault(common)
	tc.concretizeExprDefault(left, target)
	tc.concretizeExprDefault(right, target)
	return typeBool, nil
}

func (tc *typeChecker) checkArithmeticBinary(pos sourcePos, op string, left, right expr, lt, rt *wgslType) (*wgslType, error) {
	if op == "%" {
		if lt.isScalarInt() && rt.isScalarInt() {
			target := concretizeDefault(unifyScalar(lt, rt))
			if target == nil {
				return nil, newWGSLError(pos, "incompatible integer operands for %%: %s and %s", lt, rt)
			}
			tc.concretizeExprDefault(left, target)
			tc.concretizeExprDefault(right, target)
			return target, nil
		}
		return nil, newWGSLError(pos, "operator %% requires integer operands in GLSL ES 3.00, got %s and %s", lt, rt)
	}
	if sameLenVec(lt, rt) {
		elem := unifyScalar(lt.elem, rt.elem)
		if elem == nil {
			return nil, newWGSLError(pos, "incompatible vector operands for %s: %s and %s", op, lt, rt)
		}
		return vecType(lt.vecLen, concretizeDefault(elem)), nil
	}
	if lt.kind == tyVec && rt.isScalarNumeric() {
		elem := unifyScalar(lt.elem, rt)
		if elem == nil {
			return nil, newWGSLError(pos, "incompatible vector-scalar operands for %s: %s and %s", op, lt, rt)
		}
		target := concretizeDefault(elem)
		tc.concretizeExprDefault(right, target)
		return vecType(lt.vecLen, target), nil
	}
	if lt.isScalarNumeric() && rt.kind == tyVec {
		elem := unifyScalar(lt, rt.elem)
		if elem == nil {
			return nil, newWGSLError(pos, "incompatible scalar-vector operands for %s: %s and %s", op, lt, rt)
		}
		target := concretizeDefault(elem)
		tc.concretizeExprDefault(left, target)
		return vecType(rt.vecLen, target), nil
	}
	common := unifyScalar(lt, rt)
	if common == nil {
		return nil, newWGSLError(pos, "incompatible operands for %s: %s and %s", op, lt, rt)
	}
	target := concretizeDefault(common)
	tc.concretizeExprDefault(left, target)
	tc.concretizeExprDefault(right, target)
	return target, nil
}

func (tc *typeChecker) checkMember(e *memberExpr) (*wgslType, error) {
	base, err := tc.checkExpr(e.base, nil)
	if err != nil {
		return nil, err
	}
	if base.kind == tyStruct {
		f, ok := tc.cm.structFields[base.structDecl.name][e.member]
		if !ok {
			return nil, newWGSLError(e.pos, "struct %s has no field %q", base.structDecl.name, e.member)
		}
		return tc.resolveType(f.typ)
	}
	if base.kind == tyVec {
		n, err := validateSwizzle(e.pos, base.vecLen, e.member)
		if err != nil {
			return nil, err
		}
		tc.cm.swizzles[e] = true
		if n == 1 {
			return base.elem, nil
		}
		return vecType(n, base.elem), nil
	}
	return nil, newWGSLError(e.pos, "cannot access member %q on %s", e.member, base)
}

func validateSwizzle(pos sourcePos, vecLen int, sw string) (int, error) {
	if len(sw) == 0 || len(sw) > 4 {
		return 0, newWGSLError(pos, "invalid swizzle %q", sw)
	}
	useXYZW := false
	useRGBA := false
	for i := range len(sw) {
		var idx int
		switch sw[i] {
		case 'x':
			idx, useXYZW = 0, true
		case 'y':
			idx, useXYZW = 1, true
		case 'z':
			idx, useXYZW = 2, true
		case 'w':
			idx, useXYZW = 3, true
		case 'r':
			idx, useRGBA = 0, true
		case 'g':
			idx, useRGBA = 1, true
		case 'b':
			idx, useRGBA = 2, true
		case 'a':
			idx, useRGBA = 3, true
		default:
			return 0, newWGSLError(pos, "invalid swizzle component %q in %q", sw[i], sw)
		}
		if idx >= vecLen {
			return 0, newWGSLError(pos, "swizzle %q out of range for vec%d", sw, vecLen)
		}
	}
	if useXYZW && useRGBA {
		return 0, newWGSLError(pos, "swizzle %q mixes xyzw and rgba", sw)
	}
	return len(sw), nil
}

func (tc *typeChecker) checkIndex(e *indexExpr) (*wgslType, error) {
	base, err := tc.checkExpr(e.base, nil)
	if err != nil {
		return nil, err
	}
	if base.kind != tyArray {
		return nil, newWGSLError(e.pos, "indexing is only supported on arrays, got %s", base)
	}
	idxType, err := tc.checkExpr(e.index, nil)
	if err != nil {
		return nil, err
	}
	if !idxType.isScalarInt() {
		return nil, newWGSLError(e.index.exprPos(), "array index must be integer, got %s", idxType)
	}
	if idxType.isAbstract() {
		tc.concretizeExprDefault(e.index, typeI32)
	}
	return base.elem, nil
}

func (tc *typeChecker) checkCall(e *callExpr) (*wgslType, error) {
	if e.name == "bitcast" {
		return tc.checkBitcast(e)
	}
	if isTypeCtorName(e.name) {
		return tc.checkTypeCtor(e)
	}
	if fn, ok := tc.cm.funcs[e.name]; ok {
		return tc.checkUserCall(e, fn)
	}
	return tc.checkBuiltinCall(e)
}

func isTypeCtorName(name string) bool {
	switch name {
	case "f32", "i32", "u32", "bool", "vec2", "vec3", "vec4", "array":
		return true
	default:
		return false
	}
}

func (tc *typeChecker) checkBitcast(e *callExpr) (*wgslType, error) {
	if e.typeArg == nil || len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "bitcast<T>(x) requires a type argument and 1 operand")
	}
	dst, err := tc.resolveType(e.typeArg)
	if err != nil {
		return nil, err
	}
	src, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	if src.isAbstract() {
		return nil, newWGSLError(e.pos, "bitcast operand must have concrete 32-bit scalar type, got %s", src)
	}
	if !is32BitScalar(src.kind) || !is32BitScalar(dst.kind) {
		return nil, newWGSLError(e.pos, "unsupported bitcast<%s>(%s)", dst, src)
	}
	tc.cm.callKinds[e] = callBitcast
	tc.cm.bitcastPairs[e] = [2]typeKind{src.kind, dst.kind}
	return dst, nil
}

func is32BitScalar(k typeKind) bool {
	return k == tyF32 || k == tyU32 || k == tyI32
}

func (tc *typeChecker) checkTypeCtor(e *callExpr) (*wgslType, error) {
	tc.cm.callKinds[e] = callTypeCtor
	if e.name == "array" {
		return tc.checkArrayCtor(e)
	}
	if e.name == "vec2" || e.name == "vec3" || e.name == "vec4" {
		return tc.checkVecCtor(e)
	}
	// Scalar conversion constructor: f32(x), i32(x), u32(x), bool(x).
	target, err := tc.resolveType(&typeExpr{pos: e.pos, name: e.name})
	if err != nil {
		return nil, err
	}
	if len(e.args) == 0 {
		return target, nil
	}
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s constructor expects 0 or 1 argument", e.name)
	}
	argType, err := tc.checkExpr(e.args[0], target)
	if err != nil {
		return nil, err
	}
	if !argType.isConcreteScalar() && !argType.isAbstract() {
		return nil, newWGSLError(e.pos, "cannot convert %s to %s", argType, target)
	}
	return target, nil
}

func (tc *typeChecker) checkArrayCtor(e *callExpr) (*wgslType, error) {
	if e.typeArg == nil {
		return nil, newWGSLError(e.pos, "array constructor requires explicit element type and length")
	}
	arrType, err := tc.resolveArrayType(e.typeArg)
	if err != nil {
		return nil, err
	}
	if len(e.args) != arrType.arrayLen {
		return nil, newWGSLError(e.pos, "array constructor expects %d elements, got %d", arrType.arrayLen, len(e.args))
	}
	for _, a := range e.args {
		if _, err := tc.checkExpr(a, arrType.elem); err != nil {
			return nil, err
		}
		if err := tc.coerceExpr(a, arrType.elem); err != nil {
			return nil, err
		}
	}
	return arrType, nil
}

func (tc *typeChecker) checkVecCtor(e *callExpr) (*wgslType, error) {
	if e.typeArg == nil {
		return nil, newWGSLError(e.pos, "%s constructor requires an explicit type argument", e.name)
	}
	target, err := tc.resolveType(e.typeArg)
	if err != nil {
		return nil, err
	}
	if len(e.args) == 0 {
		return target, nil
	}
	if len(e.args) == 1 {
		return tc.checkVecSingleArgCtor(e, target)
	}
	totalComps := 0
	for _, a := range e.args {
		at, err := tc.checkExpr(a, target.elem)
		if err != nil {
			return nil, err
		}
		if at.isScalarNumeric() || at.kind == tyBool {
			if err := tc.coerceExpr(a, target.elem); err != nil {
				return nil, err
			}
			totalComps++
			continue
		}
		if at.kind == tyVec && tc.scalarCompatible(at.elem, target.elem) {
			totalComps += at.vecLen
			continue
		}
		return nil, newWGSLError(a.exprPos(), "incompatible argument %s for %s constructor", at, target)
	}
	if totalComps != target.vecLen {
		return nil, newWGSLError(e.pos, "%s constructor expects %d components, got %d", target, target.vecLen, totalComps)
	}
	return target, nil
}

func (tc *typeChecker) checkVecSingleArgCtor(e *callExpr, target *wgslType) (*wgslType, error) {
	at, err := tc.checkExpr(e.args[0], target.elem)
	if err != nil {
		return nil, err
	}
	if at.kind == tyVec && at.vecLen == target.vecLen {
		if target.kind == tyVec && target.vecLen == 2 && target.elem.kind == tyF32 {
			if inner, ok := e.args[0].(*callExpr); ok && inner.name == "textureDimensions" {
				tc.cm.texDimsUnwrap[e] = inner
			}
		}
		return target, nil
	}
	if at.isScalarNumeric() || at.kind == tyBool {
		if err := tc.coerceExpr(e.args[0], target.elem); err != nil {
			return nil, err
		}
		return target, nil
	}
	return nil, newWGSLError(e.args[0].exprPos(), "incompatible argument %s for %s constructor", at, target)
}

func (tc *typeChecker) checkUserCall(e *callExpr, fn *funcDecl) (*wgslType, error) {
	if e.typeArg != nil {
		return nil, newWGSLError(e.pos, "user function %q does not accept type arguments", e.name)
	}
	params := tc.cm.funcParams[fn]
	if len(e.args) != len(params) {
		return nil, newWGSLError(e.pos, "function %q expects %d args, got %d", e.name, len(params), len(e.args))
	}
	for i, a := range e.args {
		if _, err := tc.checkExpr(a, params[i]); err != nil {
			return nil, err
		}
		if err := tc.coerceExpr(a, params[i]); err != nil {
			return nil, err
		}
	}
	tc.cm.callKinds[e] = callUser
	return tc.cm.funcRet[fn], nil
}

func (tc *typeChecker) checkBuiltinCall(e *callExpr) (*wgslType, error) {
	tc.cm.callKinds[e] = callBuiltin
	switch e.name {
	case "min", "max":
		return tc.checkSameTwoArgs(e)
	case "clamp":
		return tc.checkClamp(e)
	case "exp", "sqrt", "floor":
		return tc.checkFloatUnaryBuiltin(e)
	case "abs", "sign":
		return tc.checkSignedUnaryBuiltin(e)
	case "length":
		return tc.checkLength(e)
	case "dot":
		return tc.checkDot(e)
	case "cross":
		return tc.checkCross(e)
	case "mix":
		return tc.checkMix(e)
	case "all", "any":
		return tc.checkBoolReduce(e)
	case "textureSampleLevel":
		return tc.checkTextureSampleLevel(e)
	case "textureLoad":
		return tc.checkTextureLoad(e)
	case "textureDimensions":
		return tc.checkTextureDimensions(e)
	default:
		return nil, newWGSLError(e.pos, "unsupported builtin function %q", e.name)
	}
}

func (tc *typeChecker) checkSameTwoArgs(e *callExpr) (*wgslType, error) {
	if len(e.args) != 2 {
		return nil, newWGSLError(e.pos, "%s expects 2 arguments", e.name)
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1], a)
	if err != nil {
		return nil, err
	}
	res := unifyValueTypes(a, b)
	if res == nil {
		return nil, newWGSLError(e.pos, "%s operands incompatible: %s and %s", e.name, a, b)
	}
	target := concretizeDefault(res)
	tc.concretizeExprDefault(e.args[0], target)
	tc.concretizeExprDefault(e.args[1], target)
	return target, nil
}

func (tc *typeChecker) checkClamp(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "clamp expects 3 arguments")
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1], a)
	if err != nil {
		return nil, err
	}
	c, err := tc.checkExpr(e.args[2], a)
	if err != nil {
		return nil, err
	}
	res := unifyValueTypes(unifyValueTypes(a, b), c)
	if res == nil {
		return nil, newWGSLError(e.pos, "clamp operands incompatible: %s, %s, %s", a, b, c)
	}
	target := concretizeDefault(res)
	for _, arg := range e.args {
		tc.concretizeExprDefault(arg, target)
	}
	return target, nil
}

func (tc *typeChecker) checkFloatUnaryBuiltin(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0], typeF32)
	if err != nil {
		return nil, err
	}
	scalarFloat := a.isScalarFloat() || a.kind == tyAbstractInt
	vecFloat := a.kind == tyVec && (a.elem.isScalarFloat() || a.elem.kind == tyAbstractInt)
	if !scalarFloat && !vecFloat {
		return nil, newWGSLError(e.pos, "%s expects float scalar or vector, got %s", e.name, a)
	}
	target := typeF32
	if vecFloat {
		target = vecType(a.vecLen, typeF32)
	}
	tc.concretizeExprDefault(e.args[0], target)
	return target, nil
}

func (tc *typeChecker) checkSignedUnaryBuiltin(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	scalarOK := a.isScalarFloat() || a.kind == tyI32 || a.kind == tyAbstractInt
	vecOK := a.kind == tyVec && (a.elem.isScalarFloat() || a.elem.kind == tyI32 || a.elem.kind == tyAbstractInt)
	if !scalarOK && !vecOK {
		return nil, newWGSLError(e.pos, "%s unsupported for %s in GLSL ES 3.00", e.name, a)
	}
	target := concretizeDefault(a)
	tc.concretizeExprDefault(e.args[0], target)
	return target, nil
}

func (tc *typeChecker) checkLength(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "length expects 1 argument")
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	if a.isScalarFloat() || (a.kind == tyVec && a.elem.isScalarFloat()) {
		return typeF32, nil
	}
	return nil, newWGSLError(e.pos, "length expects float scalar or vector, got %s", a)
}

func (tc *typeChecker) checkDot(e *callExpr) (*wgslType, error) {
	if len(e.args) != 2 {
		return nil, newWGSLError(e.pos, "dot expects 2 arguments")
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1], a)
	if err != nil {
		return nil, err
	}
	if a.kind != tyVec || b.kind != tyVec || a.vecLen != b.vecLen || !a.elem.isScalarFloat() || !b.elem.isScalarFloat() {
		return nil, newWGSLError(e.pos, "dot expects matching float vectors, got %s and %s", a, b)
	}
	return typeF32, nil
}

func (tc *typeChecker) checkCross(e *callExpr) (*wgslType, error) {
	if len(e.args) != 2 {
		return nil, newWGSLError(e.pos, "cross expects 2 arguments")
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1], a)
	if err != nil {
		return nil, err
	}
	if a.kind != tyVec || b.kind != tyVec || a.vecLen != 3 || b.vecLen != 3 || !a.elem.isScalarFloat() || !b.elem.isScalarFloat() {
		return nil, newWGSLError(e.pos, "cross expects vec3<f32> operands, got %s and %s", a, b)
	}
	return vecType(3, typeF32), nil
}

func (tc *typeChecker) checkMix(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "mix expects 3 arguments")
	}
	a, err := tc.checkExpr(e.args[0], typeF32)
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1], a)
	if err != nil {
		return nil, err
	}
	t, err := tc.checkExpr(e.args[2], typeF32)
	if err != nil {
		return nil, err
	}
	res := unifyValueTypes(a, b)
	if res == nil {
		return nil, newWGSLError(e.pos, "mix operands incompatible: %s and %s", a, b)
	}
	isFloatScalar := res.isScalarFloat() || res.kind == tyAbstractInt
	isFloatVec := res.kind == tyVec && (res.elem.isScalarFloat() || res.elem.kind == tyAbstractInt)
	if !isFloatScalar && !isFloatVec {
		return nil, newWGSLError(e.pos, "mix expects float scalar or vector operands, got %s", res)
	}
	target := typeF32
	if isFloatVec {
		target = vecType(res.vecLen, typeF32)
	}
	factorScalar := t.isScalarFloat() || t.kind == tyAbstractInt
	factorVec := t.equals(target) || (isFloatVec && t.kind == tyVec && t.vecLen == target.vecLen && t.elem.isAbstract())
	if !factorScalar && !factorVec {
		return nil, newWGSLError(e.pos, "mix factor incompatible with %s: %s", target, t)
	}
	tc.concretizeExprDefault(e.args[0], target)
	tc.concretizeExprDefault(e.args[1], target)
	if factorScalar {
		tc.concretizeExprDefault(e.args[2], typeF32)
	} else {
		tc.concretizeExprDefault(e.args[2], target)
	}
	return target, nil
}

func (tc *typeChecker) checkBoolReduce(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	if a.kind == tyBool || (a.kind == tyVec && a.elem.kind == tyBool) {
		return typeBool, nil
	}
	return nil, newWGSLError(e.pos, "%s expects bool or bool vector, got %s", e.name, a)
}

func (tc *typeChecker) checkTextureSampleLevel(e *callExpr) (*wgslType, error) {
	if len(e.args) != 4 {
		return nil, newWGSLError(e.pos, "textureSampleLevel expects 4 arguments")
	}
	tex, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	samp, err := tc.checkExpr(e.args[1], nil)
	if err != nil {
		return nil, err
	}
	uv, err := tc.checkExpr(e.args[2], nil)
	if err != nil {
		return nil, err
	}
	lod, err := tc.checkExpr(e.args[3], typeF32)
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D || samp.kind != tySampler || uv.kind != tyVec || uv.vecLen != 2 || !uv.elem.isScalarFloat() || !lod.isScalarFloat() {
		return nil, newWGSLError(e.pos, "invalid textureSampleLevel argument types")
	}
	return vecType(4, typeF32), nil
}

func (tc *typeChecker) checkTextureLoad(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "textureLoad expects 3 arguments")
	}
	tex, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	coord, err := tc.checkExpr(e.args[1], nil)
	if err != nil {
		return nil, err
	}
	lod, err := tc.checkExpr(e.args[2], typeI32)
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D {
		return nil, newWGSLError(e.args[0].exprPos(), "textureLoad expects texture_2d, got %s", tex)
	}
	if coord.kind != tyVec || coord.vecLen != 2 || !coord.elem.isScalarInt() {
		return nil, newWGSLError(e.args[1].exprPos(), "textureLoad expects ivec2/uvec2 coord, got %s", coord)
	}
	if !lod.isScalarInt() {
		return nil, newWGSLError(e.args[2].exprPos(), "textureLoad lod must be integer constant 0, got %s", lod)
	}
	lodVal, ok := tc.evalConstInt(e.args[2])
	if !ok || lodVal != 0 {
		return nil, newWGSLError(e.args[2].exprPos(), "textureLoad only supports integer constant lod == 0")
	}
	return vecType(4, typeF32), nil
}

func (tc *typeChecker) checkTextureDimensions(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "textureDimensions expects 1 argument")
	}
	tex, err := tc.checkExpr(e.args[0], nil)
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D {
		return nil, newWGSLError(e.args[0].exprPos(), "textureDimensions expects texture_2d, got %s", tex)
	}
	return vecType(2, typeU32), nil
}

func (tc *typeChecker) scalarCompatible(src, dst *wgslType) bool {
	if src.equals(dst) {
		return true
	}
	if src.kind == tyAbstractInt && (dst.kind == tyI32 || dst.kind == tyU32 || dst.kind == tyF32) {
		return true
	}
	if src.kind == tyAbstractFloat && dst.kind == tyF32 {
		return true
	}
	return false
}

func (tc *typeChecker) coerceExpr(e expr, dst *wgslType) error {
	src := tc.cm.exprTypes[e]
	if src == nil {
		return newWGSLError(e.exprPos(), "unresolved expression type")
	}
	if src.equals(dst) {
		return nil
	}
	if tc.scalarCompatible(src, dst) {
		tc.concretizeExprDefault(e, dst)
		return nil
	}
	return newWGSLError(e.exprPos(), "cannot assign %s to %s", src, dst)
}

func (tc *typeChecker) concretizeExprDefault(e expr, target *wgslType) {
	if target == nil {
		return
	}
	if ne, ok := e.(*numberExpr); ok {
		switch target.kind {
		case tyI32:
			tc.cm.numKinds[ne] = numI32
			tc.cm.exprTypes[e] = typeI32
		case tyU32:
			tc.cm.numKinds[ne] = numU32
			tc.cm.exprTypes[e] = typeU32
		case tyF32:
			tc.cm.numKinds[ne] = numF32
			tc.cm.exprTypes[e] = typeF32
		default:
		}
		return
	}
	if ue, ok := e.(*unaryExpr); ok && ue.op == "-" {
		tc.concretizeExprDefault(ue.x, target)
		tc.cm.exprTypes[e] = target
	}
}

func unifyScalar(a, b *wgslType) *wgslType {
	if a == nil || b == nil {
		return nil
	}
	if a.equals(b) && a.isScalarNumeric() {
		return a
	}
	if a.kind == tyAbstractInt && b.isScalarNumeric() {
		return b
	}
	if b.kind == tyAbstractInt && a.isScalarNumeric() {
		return a
	}
	if a.kind == tyAbstractFloat && b.isScalarFloat() {
		return b
	}
	if b.kind == tyAbstractFloat && a.isScalarFloat() {
		return a
	}
	return nil
}

func unifyValueTypes(a, b *wgslType) *wgslType {
	if a == nil || b == nil {
		return nil
	}
	if a.kind == tyVec && b.kind == tyVec && a.vecLen == b.vecLen {
		elem := unifyScalar(a.elem, b.elem)
		if elem == nil {
			return nil
		}
		return vecType(a.vecLen, elem)
	}
	return unifyScalar(a, b)
}

func concretizeDefault(t *wgslType) *wgslType {
	if t == nil {
		return nil
	}
	switch t.kind {
	case tyAbstractInt:
		return typeI32
	case tyAbstractFloat:
		return typeF32
	case tyVec:
		return vecType(t.vecLen, concretizeDefault(t.elem))
	default:
		return t
	}
}

func (tc *typeChecker) evalConstInt(e expr) (int64, bool) {
	switch ex := e.(type) {
	case *numberExpr:
		if ex.kind != numAbstractInt && ex.kind != numI32 && ex.kind != numU32 {
			return 0, false
		}
		s := trimSingleSuffix(trimSingleSuffix(ex.raw, 'u', 'U'), 'i', 'I')
		v, err := parseIntExplicitBase(s, ex.isHex)
		return v, err == nil
	case *identExpr:
		v, ok := tc.cm.constInts[ex.name]
		return v, ok
	case *unaryExpr:
		if ex.op == "-" {
			v, ok := tc.evalConstInt(ex.x)
			return -v, ok
		}
		return 0, false
	case *binaryExpr:
		return tc.evalConstIntBinary(ex)
	default:
		return 0, false
	}
}

func (tc *typeChecker) evalConstIntBinary(ex *binaryExpr) (int64, bool) {
	l, lok := tc.evalConstInt(ex.left)
	r, rok := tc.evalConstInt(ex.right)
	if !lok || !rok {
		return 0, false
	}
	switch ex.op {
	case "+":
		return l + r, true
	case "-":
		return l - r, true
	case "*":
		return l * r, true
	default:
		return 0, false
	}
}
