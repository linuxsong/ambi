package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
)

const (
	maxArrayLen         = 256
	maxTypeScalarLeaves = 1024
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

type structRole uint8

const (
	roleUnassigned structRole = iota
	roleUniform
	roleStageIO
	roleValue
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

func (t *wgslType) isConcreteInt() bool {
	return t != nil && (t.kind == tyI32 || t.kind == tyU32)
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

func (t *wgslType) isSignedNumeric() bool {
	return t != nil && (t.kind == tyF32 || t.kind == tyI32 || t.kind == tyAbstractFloat || t.kind == tyAbstractInt)
}

func (t *wgslType) isIntOrIntVec() bool {
	if t == nil {
		return false
	}
	return t.isConcreteInt() || (t.kind == tyVec && t.elem.isConcreteInt())
}

func (t *wgslType) equals(other *wgslType) bool {
	if t == nil || other == nil {
		return t == other
	}
	if t.kind != other.kind || t.vecLen != other.vecLen || t.arrayLen != other.arrayLen || t.structDecl != other.structDecl {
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

type checkedModule struct {
	mod           *module
	res           *resolvedModule
	structRoles   map[*structDecl]structRole
	structFields  map[*structDecl]map[string]structField
	structLeaves  map[*structDecl]int64
	fieldTypes    map[*structDecl]map[string]*wgslType
	constTypes    map[*constDecl]*wgslType
	constInts     map[*symbol]int64
	globalTypes   map[*globalVarDecl]*wgslType
	funcParams    map[*funcDecl][]*wgslType
	funcRet       map[*funcDecl]*wgslType
	exprTypes     map[expr]*wgslType
	numKinds      map[*numberExpr]numKind
	intValues     map[*numberExpr]int64
	uintValues    map[*numberExpr]uint64
	varTypes      map[*varStmt]*wgslType
	swizzles      map[*memberExpr]bool
	bitcastPairs  map[*callExpr][2]typeKind
	texDimsUnwrap map[*callExpr]*callExpr
}

type typeChecker struct {
	cm        *checkedModule
	curFn     *funcDecl
	loopDepth int
}

func checkModule(rm *resolvedModule) (*checkedModule, error) {
	cm := &checkedModule{
		mod:           rm.mod,
		res:           rm,
		structRoles:   make(map[*structDecl]structRole, len(rm.mod.structs)),
		structFields:  make(map[*structDecl]map[string]structField, len(rm.mod.structs)),
		structLeaves:  make(map[*structDecl]int64, len(rm.mod.structs)),
		fieldTypes:    make(map[*structDecl]map[string]*wgslType, len(rm.mod.structs)),
		constTypes:    make(map[*constDecl]*wgslType, len(rm.mod.consts)),
		constInts:     make(map[*symbol]int64),
		globalTypes:   make(map[*globalVarDecl]*wgslType, len(rm.mod.globals)),
		funcParams:    make(map[*funcDecl][]*wgslType, len(rm.mod.funcs)),
		funcRet:       make(map[*funcDecl]*wgslType, len(rm.mod.funcs)),
		exprTypes:     make(map[expr]*wgslType),
		numKinds:      make(map[*numberExpr]numKind),
		intValues:     make(map[*numberExpr]int64),
		uintValues:    make(map[*numberExpr]uint64),
		varTypes:      make(map[*varStmt]*wgslType),
		swizzles:      make(map[*memberExpr]bool),
		bitcastPairs:  make(map[*callExpr][2]typeKind),
		texDimsUnwrap: make(map[*callExpr]*callExpr),
	}
	tc := &typeChecker{cm: cm}
	tc.indexStructFields()
	if err := tc.checkConsts(); err != nil {
		return nil, err
	}
	if err := tc.checkStructDAG(); err != nil {
		return nil, err
	}
	if err := tc.checkGlobals(); err != nil {
		return nil, err
	}
	if err := tc.assignAndCheckStructRoles(); err != nil {
		return nil, err
	}
	if err := tc.registerFuncSigs(); err != nil {
		return nil, err
	}
	for _, fn := range rm.mod.funcs {
		if err := tc.checkFuncBody(fn); err != nil {
			return nil, err
		}
	}
	return cm, nil
}

func (tc *typeChecker) indexStructFields() {
	for _, s := range tc.cm.mod.structs {
		fields := make(map[string]structField, len(s.fields))
		for _, f := range s.fields {
			fields[f.name] = f
		}
		tc.cm.structFields[s] = fields
	}
}

// checkConsts enforces explicit concrete scalar types and single-literal
// initializers with strict 32-bit integer range checking.
func (tc *typeChecker) checkConsts() error {
	for _, c := range tc.cm.mod.consts {
		if c.typ == nil {
			return newWGSLError(c.pos, "const %q requires an explicit concrete scalar type", c.name)
		}
		declType, err := tc.resolveType(c.typ)
		if err != nil {
			return err
		}
		if !declType.isConcreteScalar() {
			return newWGSLError(c.pos, "const %q must have concrete scalar type, got %s", c.name, declType)
		}
		if !isSingleLiteral(c.value) {
			return newWGSLError(c.value.exprPos(), "const %q initializer must be a single literal", c.name)
		}
		valType, err := tc.checkExpr(c.value)
		if err != nil {
			return err
		}
		if err := tc.coerceValue(c.value, valType, declType); err != nil {
			return err
		}
		sym := tc.cm.res.consts[c.name]
		sym.typ = declType
		tc.cm.constTypes[c] = declType
		if declType.kind == tyI32 || declType.kind == tyU32 {
			v, err := tc.evalLiteralInt(c.value, declType.kind)
			if err != nil {
				return err
			}
			tc.cm.constInts[sym] = v
		}
	}
	return nil
}

func isSingleLiteral(e expr) bool {
	switch ex := e.(type) {
	case *numberExpr, *boolExpr:
		return true
	case *unaryExpr:
		_, ok := ex.x.(*numberExpr)
		return ex.op == "-" && ok
	default:
		return false
	}
}

func (tc *typeChecker) evalLiteralInt(e expr, kind typeKind) (int64, error) {
	if ne, ok := e.(*numberExpr); ok {
		if kind == tyU32 {
			v, err := tc.parseAndRecordUint32(ne)
			return int64(v), err
		}
		v, err := tc.parseAndRecordInt32(ne, false)
		return int64(v), err
	}
	if ue, ok := e.(*unaryExpr); ok && ue.op == "-" {
		ne, ok := ue.x.(*numberExpr)
		if !ok {
			return 0, newWGSLError(ue.pos, "expected integer literal")
		}
		if kind == tyU32 {
			return 0, newWGSLError(ue.pos, "unary - is not valid for u32")
		}
		v, err := tc.parseAndRecordInt32(ne, true)
		return int64(v), err
	}
	return 0, newWGSLError(e.exprPos(), "expected integer literal")
}

func (tc *typeChecker) checkStructDAG() error {
	visiting := make(map[*structDecl]bool, len(tc.cm.mod.structs))
	visited := make(map[*structDecl]bool, len(tc.cm.mod.structs))
	var visit func(sd *structDecl) error
	visit = func(sd *structDecl) error {
		if visited[sd] {
			return nil
		}
		if visiting[sd] {
			return newWGSLError(sd.pos, "cyclic struct dependency involving %q", sd.name)
		}
		if len(sd.fields) == 0 {
			return newWGSLError(sd.pos, "empty struct %q is not supported", sd.name)
		}
		visiting[sd] = true
		ftMap := make(map[string]*wgslType, len(sd.fields))
		var totalLeaves int64
		for _, f := range sd.fields {
			ft, err := tc.resolveType(f.typ)
			if err != nil {
				return err
			}
			if containsHandleType(ft) {
				return newWGSLError(f.pos, "handle type %s is not supported in struct field %s.%s", ft, sd.name, f.name)
			}
			ftMap[f.name] = ft
			if dep := structInType(ft); dep != nil {
				if err := visit(dep); err != nil {
					return err
				}
			}
			totalLeaves = satAddLeaves(totalLeaves, typeScalarLeaves(ft, tc.cm.structLeaves))
			if totalLeaves > maxTypeScalarLeaves {
				return newWGSLError(sd.pos, "struct %q exceeds scalar leaf budget (%d)", sd.name, maxTypeScalarLeaves)
			}
		}
		tc.cm.fieldTypes[sd] = ftMap
		tc.cm.structLeaves[sd] = totalLeaves
		delete(visiting, sd)
		visited[sd] = true
		return nil
	}
	for _, sd := range tc.cm.mod.structs {
		if err := visit(sd); err != nil {
			return err
		}
	}
	return nil
}

func structInType(t *wgslType) *structDecl {
	if t == nil {
		return nil
	}
	if t.kind == tyStruct {
		return t.structDecl
	}
	if t.kind == tyArray {
		return structInType(t.elem)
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

func satAddLeaves(a, b int64) int64 {
	if a > maxTypeScalarLeaves || b > maxTypeScalarLeaves || a > maxTypeScalarLeaves-b {
		return maxTypeScalarLeaves + 1
	}
	return a + b
}

func satMulLeaves(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a > maxTypeScalarLeaves || b > maxTypeScalarLeaves || a > maxTypeScalarLeaves/b {
		return maxTypeScalarLeaves + 1
	}
	return a * b
}

func typeScalarLeaves(t *wgslType, structLeaves map[*structDecl]int64) int64 {
	if t == nil {
		return 0
	}
	switch t.kind {
	case tyVoid, tyTexture2D, tySampler:
		return 0
	case tyVec:
		return int64(t.vecLen)
	case tyArray:
		return satMulLeaves(typeScalarLeaves(t.elem, structLeaves), int64(t.arrayLen))
	case tyStruct:
		return structLeaves[t.structDecl]
	default:
		return 1
	}
}

func (tc *typeChecker) checkScalarLeafBudget(pos sourcePos, t *wgslType) error {
	if typeScalarLeaves(t, tc.cm.structLeaves) > maxTypeScalarLeaves {
		return newWGSLError(pos, "type %s exceeds scalar leaf budget (%d)", t, maxTypeScalarLeaves)
	}
	return nil
}

func (tc *typeChecker) checkGlobals() error {
	seenBindings := make(map[[2]int]*globalVarDecl, len(tc.cm.mod.globals))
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
		if err := validateGlobalAddrSpace(g, t); err != nil {
			return err
		}
		slot := [2]int{g.group, g.binding}
		if prev, dup := seenBindings[slot]; dup {
			return newWGSLError(g.pos, "duplicate resource binding @group(%d) @binding(%d) for %q (previously used by %q)", g.group, g.binding, g.name, prev.name)
		}
		seenBindings[slot] = g
		tc.cm.globalTypes[g] = t
		tc.cm.res.globals[g.name].typ = t
	}
	return nil
}

func validateGlobalAddrSpace(g *globalVarDecl, t *wgslType) error {
	switch g.addrSpace {
	case "uniform":
		if t.kind != tyStruct {
			return newWGSLError(g.pos, "uniform global %q must have struct type, got %s", g.name, t)
		}
		return nil
	case "":
		if t.kind != tyTexture2D && t.kind != tySampler {
			return newWGSLError(g.pos, "global %q of type %s requires var<uniform>", g.name, t)
		}
		return nil
	default:
		return newWGSLError(g.pos, "unsupported global address space %q", g.addrSpace)
	}
}

func (tc *typeChecker) parseGlobalBindingAttrs(g *globalVarDecl) error {
	hasGroup, hasBinding := false, false
	for _, a := range g.attrs {
		if len(a.args) != 1 {
			return newWGSLError(a.pos, "@%s requires exactly 1 argument", a.name)
		}
		v, err := tc.evalNonNegIntConst(a.args[0])
		if err != nil {
			return newWGSLError(a.pos, "@%s requires a non-negative integer constant: %v", a.name, err)
		}
		switch a.name {
		case "group":
			if hasGroup {
				return newWGSLError(a.pos, "duplicate @group attribute on global %q", g.name)
			}
			g.group, hasGroup = int(v), true
		case "binding":
			if hasBinding {
				return newWGSLError(a.pos, "duplicate @binding attribute on global %q", g.name)
			}
			g.binding, hasBinding = int(v), true
		default:
			return newWGSLError(a.pos, "unsupported global attribute @%s", a.name)
		}
	}
	if !hasGroup || !hasBinding {
		return newWGSLError(g.pos, "global %q requires @group and @binding attributes", g.name)
	}
	return nil
}

func (tc *typeChecker) assignAndCheckStructRoles() error {
	assign := func(sd *structDecl, role structRole, pos sourcePos) error {
		prev := tc.cm.structRoles[sd]
		if prev != roleUnassigned && prev != role {
			return newWGSLError(pos, "struct %q cannot serve both roles %d and %d", sd.name, prev, role)
		}
		tc.cm.structRoles[sd] = role
		return nil
	}
	for _, g := range tc.cm.mod.globals {
		if g.addrSpace == "uniform" {
			if err := assign(tc.cm.globalTypes[g].structDecl, roleUniform, g.pos); err != nil {
				return err
			}
		}
	}
	for _, fn := range tc.cm.mod.funcs {
		if fn.stage == stageVertex && fn.retType != nil {
			rt, err := tc.resolveType(fn.retType)
			if err != nil {
				return err
			}
			if rt.kind == tyStruct {
				if err := assign(rt.structDecl, roleStageIO, fn.retType.pos); err != nil {
					return err
				}
			}
		}
		if fn.stage == stageFragment && len(fn.params) == 1 {
			pt, err := tc.resolveType(fn.params[0].typ)
			if err != nil {
				return err
			}
			if pt.kind == tyStruct {
				if err := assign(pt.structDecl, roleStageIO, fn.params[0].pos); err != nil {
					return err
				}
			}
		}
	}
	for _, sd := range tc.cm.mod.structs {
		if tc.cm.structRoles[sd] == roleUnassigned {
			tc.cm.structRoles[sd] = roleValue
		}
		if err := tc.validateStructForRole(sd); err != nil {
			return err
		}
	}
	return nil
}

func (tc *typeChecker) validateStructForRole(sd *structDecl) error {
	role := tc.cm.structRoles[sd]
	for _, f := range sd.fields {
		ft := tc.cm.fieldTypes[sd][f.name]
		if role == roleUniform || role == roleValue {
			if len(f.attrs) != 0 {
				return newWGSLError(f.pos, "struct field %s.%s cannot carry attributes", sd.name, f.name)
			}
			if dep := structInType(ft); dep != nil && tc.cm.structRoles[dep] == roleUniform {
				return newWGSLError(f.pos, "uniform struct %q cannot be embedded as field %s.%s", dep.name, sd.name, f.name)
			}
			if role == roleUniform {
				if _, _, err := std140SizeAlign(ft); err != nil {
					return newWGSLError(f.pos, "invalid uniform field %s.%s: %v", sd.name, f.name, err)
				}
			}
			continue
		}
		if err := tc.validateStageIOField(sd, f, ft); err != nil {
			return err
		}
	}
	return nil
}

func (tc *typeChecker) validateStageIOField(sd *structDecl, f structField, ft *wgslType) error {
	isPos, isFlat, hasLoc := false, false, false
	for _, a := range f.attrs {
		switch a.name {
		case "builtin":
			if isPos {
				return newWGSLError(a.pos, "duplicate @builtin attribute on %s.%s", sd.name, f.name)
			}
			if len(a.args) != 1 || identName(a.args[0]) != "position" {
				return newWGSLError(a.pos, "unsupported varying @builtin attribute on %s.%s", sd.name, f.name)
			}
			isPos = true
		case "location":
			if hasLoc {
				return newWGSLError(a.pos, "duplicate @location attribute on %s.%s", sd.name, f.name)
			}
			if len(a.args) != 1 {
				return newWGSLError(a.pos, "invalid @location attribute on %s.%s", sd.name, f.name)
			}
			if _, err := tc.evalNonNegIntConst(a.args[0]); err != nil {
				return newWGSLError(a.pos, "invalid @location attribute on %s.%s", sd.name, f.name)
			}
			hasLoc = true
		case "interpolate":
			if isFlat {
				return newWGSLError(a.pos, "duplicate @interpolate attribute on %s.%s", sd.name, f.name)
			}
			if len(a.args) != 1 || identName(a.args[0]) != "flat" {
				return newWGSLError(a.pos, "only @interpolate(flat) is supported on %s.%s", sd.name, f.name)
			}
			isFlat = true
		default:
			return newWGSLError(a.pos, "unsupported varying attribute @%s on %s.%s", a.name, sd.name, f.name)
		}
	}
	if isPos {
		if hasLoc || isFlat {
			return newWGSLError(f.pos, "@builtin(position) field %s.%s cannot have @location or @interpolate", sd.name, f.name)
		}
		if ft.kind != tyVec || ft.vecLen != 4 || ft.elem.kind != tyF32 {
			return newWGSLError(f.pos, "@builtin(position) field %s.%s must be vec4<f32>, got %s", sd.name, f.name, ft)
		}
		return nil
	}
	if ft.kind == tyBool || ft.kind == tyArray || ft.kind == tyStruct || (ft.kind == tyVec && ft.elem.kind == tyBool) {
		return newWGSLError(f.pos, "unsupported varying type %s on %s.%s", ft, sd.name, f.name)
	}
	if ft.isIntOrIntVec() && !isFlat {
		return newWGSLError(f.pos, "integer varying %s.%s (%s) requires @interpolate(flat)", sd.name, f.name, ft)
	}
	return nil
}

func (tc *typeChecker) registerFuncSigs() error {
	for _, fn := range tc.cm.mod.funcs {
		if err := validateFuncStageAttrPlacement(fn); err != nil {
			return err
		}
		ptypes := make([]*wgslType, len(fn.params))
		psyms := tc.cm.res.paramSyms[fn]
		for i, p := range fn.params {
			t, err := tc.resolveType(p.typ)
			if err != nil {
				return err
			}
			if err := tc.checkScalarLeafBudget(p.pos, t); err != nil {
				return err
			}
			if containsHandleType(t) {
				return newWGSLError(p.pos, "handle type %s is not supported as a function parameter", t)
			}
			if tc.isUniformStructType(t) {
				return newWGSLError(p.pos, "uniform struct %s cannot be passed by value", t)
			}
			ptypes[i] = t
			psyms[i].typ = t
		}
		tc.cm.funcParams[fn] = ptypes
		if fn.retType == nil {
			tc.cm.funcRet[fn] = typeVoid
			continue
		}
		rt, err := tc.resolveType(fn.retType)
		if err != nil {
			return err
		}
		if err := tc.checkScalarLeafBudget(fn.retType.pos, rt); err != nil {
			return err
		}
		if containsHandleType(rt) {
			return newWGSLError(fn.retType.pos, "handle type %s is not supported as a function return type", rt)
		}
		if tc.isUniformStructType(rt) {
			return newWGSLError(fn.retType.pos, "uniform struct %s cannot be returned by value", rt)
		}
		tc.cm.funcRet[fn] = rt
	}
	return nil
}

func validateFuncStageAttrPlacement(fn *funcDecl) error {
	if fn.stage == stageNone || fn.stage == stageFragment {
		for _, p := range fn.params {
			if len(p.attrs) != 0 {
				return newWGSLError(p.attrs[0].pos, "unexpected parameter attribute @%s on %q", p.attrs[0].name, fn.name)
			}
		}
	}
	if (fn.stage == stageNone || fn.stage == stageVertex) && len(fn.retAttrs) != 0 {
		return newWGSLError(fn.retAttrs[0].pos, "unexpected return attribute @%s on %q", fn.retAttrs[0].name, fn.name)
	}
	return nil
}

func (tc *typeChecker) isUniformStructType(t *wgslType) bool {
	dep := structInType(t)
	return dep != nil && tc.cm.structRoles[dep] == roleUniform
}

func (tc *typeChecker) checkFuncBody(fn *funcDecl) error {
	tc.curFn = fn
	tc.loopDepth = 0
	err := tc.checkBlock(fn.body)
	tc.curFn = nil
	if err != nil {
		return err
	}
	if tc.cm.funcRet[fn].kind != tyVoid && !blockAlwaysReturns(fn.body) {
		return newWGSLError(fn.pos, "non-void function %q may exit without returning a value", fn.name)
	}
	return nil
}

func blockAlwaysReturns(blk *blockStmt) bool {
	if blk == nil {
		return false
	}
	return slices.ContainsFunc(blk.stmts, stmtAlwaysReturns)
}

func stmtAlwaysReturns(s stmt) bool {
	switch st := s.(type) {
	case *returnStmt:
		return true
	case *ifStmt:
		if st.els == nil || !blockAlwaysReturns(st.then) {
			return false
		}
		if elsIf, ok := st.els.(*ifStmt); ok {
			return stmtAlwaysReturns(elsIf)
		}
		elsBlk, ok := st.els.(*blockStmt)
		return ok && blockAlwaysReturns(elsBlk)
	default:
		return false
	}
}

func (tc *typeChecker) checkBlock(blk *blockStmt) error {
	if blk == nil {
		return nil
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
		if tc.loopDepth == 0 {
			return newWGSLError(st.pos, "break statement must appear inside a for loop")
		}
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
		initType, err := tc.checkExpr(st.init)
		if err != nil {
			return err
		}
		if declType == nil {
			declType = concretizeDefault(initType)
			if err := tc.coerceValue(st.init, initType, declType); err != nil {
				return err
			}
		} else if err := tc.coerceValue(st.init, initType, declType); err != nil {
			return err
		}
	}
	if declType == nil || declType.kind == tyVoid {
		return newWGSLError(st.pos, "cannot determine type of %q", st.name)
	}
	if containsHandleType(declType) {
		return newWGSLError(st.pos, "handle type %s is not supported in local declaration %q", declType, st.name)
	}
	if tc.isUniformStructType(declType) {
		return newWGSLError(st.pos, "uniform struct %s cannot be stored in local %q", declType, st.name)
	}
	tc.cm.varTypes[st] = declType
	tc.cm.res.varSyms[st].typ = declType
	return nil
}

func (tc *typeChecker) checkAssignStmt(st *assignStmt) error {
	lhsType, err := tc.checkExpr(st.lhs)
	if err != nil {
		return err
	}
	if err := tc.checkValidLValue(st.lhs); err != nil {
		return err
	}
	rhsType, err := tc.checkExpr(st.rhs)
	if err != nil {
		return err
	}
	if st.op == "=" {
		return tc.coerceValue(st.rhs, rhsType, lhsType)
	}
	res, err := tc.checkArithmeticBinary(st.pos, st.op[:1], st.lhs, st.rhs, lhsType, rhsType)
	if err != nil {
		return err
	}
	if !res.equals(lhsType) {
		return newWGSLError(st.pos, "compound assignment %s cannot assign %s to %s", st.op, res, lhsType)
	}
	return nil
}

func (tc *typeChecker) checkValidLValue(lhs expr) error {
	switch l := lhs.(type) {
	case *identExpr:
		return tc.requireMutableVar(l)
	case *memberExpr:
		baseID, ok := l.base.(*identExpr)
		if !ok {
			return newWGSLError(l.pos, "assignment target must be a var, top-level struct field, or local array element")
		}
		if err := tc.requireMutableVar(baseID); err != nil {
			return err
		}
		if tc.cm.swizzles[l] && hasDuplicateByte(l.member) {
			return newWGSLError(l.pos, "cannot assign to swizzle %q with duplicate components", l.member)
		}
		return nil
	case *indexExpr:
		baseID, ok := l.base.(*identExpr)
		if !ok {
			return newWGSLError(l.pos, "assignment target must be a var, top-level struct field, or local array element")
		}
		return tc.requireMutableVar(baseID)
	default:
		return newWGSLError(lhs.exprPos(), "expression is not assignable")
	}
}

func (tc *typeChecker) requireMutableVar(id *identExpr) error {
	sym := tc.cm.res.identSyms[id]
	if sym == nil || sym.kind != symVar {
		return newWGSLError(id.pos, "cannot assign to immutable symbol %q", id.name)
	}
	return nil
}

func hasDuplicateByte(s string) bool {
	var seen [256]bool
	for i := range len(s) {
		b := s[i]
		if seen[b] {
			return true
		}
		seen[b] = true
	}
	return false
}

func (tc *typeChecker) checkIfStmt(st *ifStmt) error {
	ct, err := tc.checkExpr(st.cond)
	if err != nil {
		return err
	}
	if ct.kind != tyBool {
		return newWGSLError(st.cond.exprPos(), "if condition must be bool, got %s", ct)
	}
	if err := tc.checkBlock(st.then); err != nil {
		return err
	}
	if elsIf, ok := st.els.(*ifStmt); ok {
		return tc.checkIfStmt(elsIf)
	}
	if elsBlk, ok := st.els.(*blockStmt); ok {
		return tc.checkBlock(elsBlk)
	}
	return nil
}

func (tc *typeChecker) checkForStmt(st *forStmt) error {
	if st.init != nil {
		if err := tc.checkStmt(st.init); err != nil {
			return err
		}
	}
	if st.cond != nil {
		ct, err := tc.checkExpr(st.cond)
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
	tc.loopDepth++
	err := tc.checkBlock(st.body)
	tc.loopDepth--
	return err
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
	got, err := tc.checkExpr(st.value)
	if err != nil {
		return err
	}
	return tc.coerceValue(st.value, got, want)
}

func (tc *typeChecker) resolveType(te *typeExpr) (*wgslType, error) {
	switch te.name {
	case "f32", "i32", "u32", "bool", "sampler":
		if te.elem != nil || te.count != nil {
			return nil, newWGSLError(te.pos, "type %q does not accept type arguments", te.name)
		}
		return primitiveType(te.name), nil
	case "vec2", "vec3", "vec4":
		if te.elem == nil || te.count != nil {
			return nil, newWGSLError(te.pos, "%s requires exactly one element type argument", te.name)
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
		if te.elem == nil || te.count != nil {
			return nil, newWGSLError(te.pos, "texture_2d requires exactly one element type argument")
		}
		elem, err := tc.resolveType(te.elem)
		if err != nil {
			return nil, err
		}
		return &wgslType{kind: tyTexture2D, elem: elem}, nil
	default:
		if te.elem != nil || te.count != nil {
			return nil, newWGSLError(te.pos, "type %q does not accept type arguments", te.name)
		}
		sym, ok := tc.cm.res.structs[te.name]
		if !ok {
			return nil, newWGSLError(te.pos, "unknown type %q", te.name)
		}
		return &wgslType{kind: tyStruct, structDecl: sym.structD}, nil
	}
}

func primitiveType(name string) *wgslType {
	switch name {
	case "f32":
		return typeF32
	case "i32":
		return typeI32
	case "u32":
		return typeU32
	case "bool":
		return typeBool
	default:
		return typeSampler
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
	n, err := tc.evalNonNegIntConst(te.count)
	if err != nil || n <= 0 || n > maxArrayLen {
		return nil, newWGSLError(te.count.exprPos(), "array length must be an integer constant in 1..%d", maxArrayLen)
	}
	arr := &wgslType{kind: tyArray, elem: elem, arrayLen: int(n)}
	if elem.kind != tyStruct || tc.cm.structLeaves[elem.structDecl] > 0 {
		if err := tc.checkScalarLeafBudget(te.pos, arr); err != nil {
			return nil, err
		}
	}
	return arr, nil
}

func (k numKind) isInt() bool {
	return k == numAbstractInt || k == numI32 || k == numU32
}

func parseNonNegIntLiteral(ne *numberExpr) (int64, error) {
	if !ne.kind.isInt() {
		return 0, newWGSLError(ne.pos, "expected integer literal")
	}
	s := trimSingleSuffix(trimSingleSuffix(ne.raw, 'u', 'U'), 'i', 'I')
	v, err := parseUintExplicitBase(s, ne.isHex, 31)
	if err != nil {
		return 0, newWGSLError(ne.pos, "expected non-negative 32-bit integer")
	}
	return int64(v), nil
}

func evalConstNonNegInt(cm *checkedModule, e expr) (int64, error) {
	switch ex := e.(type) {
	case *numberExpr:
		return parseNonNegIntLiteral(ex)
	case *identExpr:
		sym := cm.res.identSyms[ex]
		if sym == nil || sym.kind != symConst {
			return 0, newWGSLError(ex.pos, "expected integer const identifier")
		}
		v, ok := cm.constInts[sym]
		if !ok || v < 0 {
			return 0, newWGSLError(ex.pos, "const %q is not a non-negative integer", ex.name)
		}
		return v, nil
	default:
		return 0, newWGSLError(e.exprPos(), "expected integer literal or const")
	}
}

func (tc *typeChecker) evalNonNegIntConst(e expr) (int64, error) {
	if ne, ok := e.(*numberExpr); ok {
		if !ne.kind.isInt() {
			return 0, newWGSLError(ne.pos, "expected integer literal")
		}
		if ne.kind == numU32 {
			v, err := tc.parseAndRecordUint32(ne)
			return int64(v), err
		}
		v, err := tc.parseAndRecordInt32(ne, false)
		if err != nil || v < 0 {
			return 0, newWGSLError(ne.pos, "expected non-negative 32-bit integer")
		}
		return int64(v), nil
	}
	return evalConstNonNegInt(tc.cm, e)
}

func (tc *typeChecker) checkExpr(e expr) (*wgslType, error) {
	var t *wgslType
	var err error
	switch ex := e.(type) {
	case *identExpr:
		t, err = tc.checkIdent(ex)
	case *numberExpr:
		t, err = tc.checkNumber(ex)
	case *boolExpr:
		t = typeBool
	case *unaryExpr:
		t, err = tc.checkUnary(ex)
	case *binaryExpr:
		t, err = tc.checkBinary(ex)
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
	sym := tc.cm.res.identSyms[e]
	if sym == nil {
		return nil, newWGSLError(e.pos, "unbound identifier %q", e.name)
	}
	if sym.kind == symFunc {
		return nil, newWGSLError(e.pos, "function %q cannot be used as a value", e.name)
	}
	if sym.typ == nil {
		return nil, newWGSLError(e.pos, "unresolved type for symbol %q", e.name)
	}
	return sym.typ, nil
}

func (tc *typeChecker) checkNumber(e *numberExpr) (*wgslType, error) {
	tc.cm.numKinds[e] = e.kind
	switch e.kind {
	case numI32:
		if _, err := tc.parseAndRecordInt32(e, false); err != nil {
			return nil, err
		}
		return typeI32, nil
	case numU32:
		if _, err := tc.parseAndRecordUint32(e); err != nil {
			return nil, err
		}
		return typeU32, nil
	case numF32:
		if err := validateFloat32Literal(e); err != nil {
			return nil, err
		}
		return typeF32, nil
	case numAbstractFloat:
		if err := validateFloat32Literal(e); err != nil {
			return nil, err
		}
		return typeAbstractFloat, nil
	default:
		return typeAbstractInt, nil
	}
}

func validateFloat32Literal(ne *numberExpr) error {
	trimmed := trimSingleSuffix(ne.raw, 'f', 'F')
	v, err := strconv.ParseFloat(trimmed, 32)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		return newWGSLError(ne.pos, "float literal %q overflows finite float32 range", ne.raw)
	}
	return nil
}

func (tc *typeChecker) parseAndRecordInt32(ne *numberExpr, negated bool) (int32, error) {
	trimmed := trimSingleSuffix(ne.raw, 'i', 'I')
	if negated {
		s := "-" + trimmed
		if ne.isHex {
			v, err := parseUintExplicitBase(trimmed, true, 64)
			if err != nil || v > uint64(math.MaxInt32)+1 {
				return 0, newWGSLError(ne.pos, "i32 literal %s overflows 32-bit signed range", s)
			}
			val := -int64(v)
			tc.cm.intValues[ne] = int64(v)
			return int32(val), nil
		}
		v, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return 0, newWGSLError(ne.pos, "i32 literal %s overflows 32-bit signed range", s)
		}
		tc.cm.intValues[ne] = -v
		return int32(v), nil
	}
	if ne.isHex {
		v, err := parseUintExplicitBase(trimmed, true, 64)
		if err != nil || v > math.MaxInt32 {
			return 0, newWGSLError(ne.pos, "i32 literal %q overflows 32-bit signed range", ne.raw)
		}
		tc.cm.intValues[ne] = int64(v)
		return int32(v), nil
	}
	v, err := strconv.ParseInt(trimmed, 10, 32)
	if err != nil {
		return 0, newWGSLError(ne.pos, "i32 literal %q overflows 32-bit signed range", ne.raw)
	}
	tc.cm.intValues[ne] = v
	return int32(v), nil
}

func (tc *typeChecker) parseAndRecordUint32(ne *numberExpr) (uint32, error) {
	trimmed := trimSingleSuffix(ne.raw, 'u', 'U')
	v, err := parseUintExplicitBase(trimmed, ne.isHex, 32)
	if err != nil {
		return 0, newWGSLError(ne.pos, "u32 literal %q overflows 32-bit unsigned range", ne.raw)
	}
	tc.cm.uintValues[ne] = v
	return uint32(v), nil
}

func (tc *typeChecker) checkUnary(e *unaryExpr) (*wgslType, error) {
	if e.op == "-" {
		if ne, ok := e.x.(*numberExpr); ok && ne.kind == numI32 {
			if _, err := tc.parseAndRecordInt32(ne, true); err != nil {
				return nil, err
			}
			tc.cm.numKinds[ne] = numI32
			tc.cm.exprTypes[ne] = typeI32
			return typeI32, nil
		}
	}
	inner, err := tc.checkExpr(e.x)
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
		if inner.isSignedNumeric() || (inner.kind == tyVec && inner.elem.isSignedNumeric()) {
			return inner, nil
		}
		return nil, newWGSLError(e.pos, "unary - unsupported for %s", inner)
	default:
		return nil, newWGSLError(e.pos, "unsupported unary operator %q", e.op)
	}
}

func (tc *typeChecker) checkBinary(e *binaryExpr) (*wgslType, error) {
	lt, err := tc.checkExpr(e.left)
	if err != nil {
		return nil, err
	}
	rt, err := tc.checkExpr(e.right)
	if err != nil {
		return nil, err
	}
	if lt.kind == tyAbstractInt && rt.kind == tyAbstractInt {
		return nil, newWGSLError(e.pos, "binary operator %s on two abstract integers requires an explicit concrete type", e.op)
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
	if common == nil || !common.isConcreteInt() {
		return nil, newWGSLError(pos, "operator & requires concrete matching integer operands, got %s and %s", lt, rt)
	}
	if err := tc.coerceValue(left, lt, common); err != nil {
		return nil, err
	}
	if err := tc.coerceValue(right, rt, common); err != nil {
		return nil, err
	}
	return common, nil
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
	if err := tc.coerceValue(left, lt, target); err != nil {
		return nil, err
	}
	if err := tc.coerceValue(right, rt, target); err != nil {
		return nil, err
	}
	return typeBool, nil
}

func (tc *typeChecker) checkArithmeticBinary(pos sourcePos, op string, left, right expr, lt, rt *wgslType) (*wgslType, error) {
	if op == "%" {
		common := unifyScalar(lt, rt)
		if common == nil || !common.isConcreteInt() {
			return nil, newWGSLError(pos, "operator %% requires concrete integer operands in GLSL ES 3.00, got %s and %s", lt, rt)
		}
		if err := tc.coerceValue(left, lt, common); err != nil {
			return nil, err
		}
		if err := tc.coerceValue(right, rt, common); err != nil {
			return nil, err
		}
		if err := tc.checkIntDivMod(pos, op, left, right, common); err != nil {
			return nil, err
		}
		return common, nil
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
		if err := tc.coerceValue(right, rt, target); err != nil {
			return nil, err
		}
		return vecType(lt.vecLen, target), nil
	}
	if lt.isScalarNumeric() && rt.kind == tyVec {
		elem := unifyScalar(lt, rt.elem)
		if elem == nil {
			return nil, newWGSLError(pos, "incompatible scalar-vector operands for %s: %s and %s", op, lt, rt)
		}
		target := concretizeDefault(elem)
		if err := tc.coerceValue(left, lt, target); err != nil {
			return nil, err
		}
		return vecType(rt.vecLen, target), nil
	}
	common := unifyScalar(lt, rt)
	if common == nil {
		return nil, newWGSLError(pos, "incompatible operands for %s: %s and %s", op, lt, rt)
	}
	target := concretizeDefault(common)
	if err := tc.coerceValue(left, lt, target); err != nil {
		return nil, err
	}
	if err := tc.coerceValue(right, rt, target); err != nil {
		return nil, err
	}
	if op == "/" && target.isConcreteInt() {
		if err := tc.checkIntDivMod(pos, op, left, right, target); err != nil {
			return nil, err
		}
	}
	return target, nil
}

func (tc *typeChecker) checkIntDivMod(pos sourcePos, op string, left, right expr, target *wgslType) error {
	if target.kind == tyI32 {
		rv, ok := tc.evalStaticInt(right)
		if !ok || rv <= 0 {
			return newWGSLError(pos, "i32 %s requires a positive compile-time constant divisor in GLSL ES 3.00", op)
		}
		if lv, lok := tc.evalStaticInt(left); lok && lv < 0 {
			return newWGSLError(pos, "i32 %s does not allow negative dividend %d", op, lv)
		}
		return nil
	}
	if rv, ok := tc.evalStaticUint(right); ok && rv == 0 {
		return newWGSLError(pos, "u32 %s by zero is forbidden", op)
	}
	return nil
}

func (tc *typeChecker) evalStaticInt(e expr) (int64, bool) {
	switch ex := e.(type) {
	case *numberExpr:
		v, ok := tc.cm.intValues[ex]
		return v, ok
	case *unaryExpr:
		if ex.op != "-" {
			return 0, false
		}
		ne, ok := ex.x.(*numberExpr)
		if !ok {
			return 0, false
		}
		v, ok := tc.cm.intValues[ne]
		return -v, ok
	case *identExpr:
		sym := tc.cm.res.identSyms[ex]
		if sym == nil || sym.kind != symConst {
			return 0, false
		}
		v, ok := tc.cm.constInts[sym]
		return v, ok
	default:
		return 0, false
	}
}

func (tc *typeChecker) evalStaticUint(e expr) (uint64, bool) {
	switch ex := e.(type) {
	case *numberExpr:
		v, ok := tc.cm.uintValues[ex]
		return v, ok
	case *identExpr:
		sym := tc.cm.res.identSyms[ex]
		if sym == nil || sym.kind != symConst || sym.typ == nil || sym.typ.kind != tyU32 {
			return 0, false
		}
		v, ok := tc.cm.constInts[sym]
		return uint64(v), ok
	default:
		return 0, false
	}
}

func (tc *typeChecker) checkMember(e *memberExpr) (*wgslType, error) {
	base, err := tc.checkExpr(e.base)
	if err != nil {
		return nil, err
	}
	if base.kind == tyStruct {
		ft, ok := tc.cm.fieldTypes[base.structDecl][e.member]
		if !ok {
			return nil, newWGSLError(e.pos, "struct %s has no field %q", base.structDecl.name, e.member)
		}
		return ft, nil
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
	useXYZW, useRGBA := false, false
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
	base, err := tc.checkExpr(e.base)
	if err != nil {
		return nil, err
	}
	if base.kind != tyArray {
		return nil, newWGSLError(e.pos, "indexing is only supported on arrays, got %s", base)
	}
	idxType, err := tc.checkExpr(e.index)
	if err != nil {
		return nil, err
	}
	if !idxType.isScalarInt() {
		return nil, newWGSLError(e.index.exprPos(), "array index must be integer, got %s", idxType)
	}
	if idxType.kind == tyAbstractInt {
		if err := tc.coerceValue(e.index, idxType, typeI32); err != nil {
			return nil, err
		}
	}
	return base.elem, nil
}

func (tc *typeChecker) checkCall(e *callExpr) (*wgslType, error) {
	sym := tc.cm.res.callSyms[e]
	if sym == nil {
		return nil, newWGSLError(e.pos, "unbound callee %q", e.name)
	}
	switch sym.kind {
	case symBitcast:
		return tc.checkBitcast(e)
	case symTypeCtor:
		return tc.checkTypeCtor(e, sym)
	case symFunc:
		return tc.checkUserCall(e, sym.funcD)
	case symBuiltin:
		return tc.checkBuiltinCall(e, sym)
	default:
		return nil, newWGSLError(e.pos, "invalid call target %q", e.name)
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
	src, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if !is32BitScalar(src.kind) || !is32BitScalar(dst.kind) {
		return nil, newWGSLError(e.pos, "unsupported bitcast<%s>(%s)", dst, src)
	}
	tc.cm.bitcastPairs[e] = [2]typeKind{src.kind, dst.kind}
	return dst, nil
}

func is32BitScalar(k typeKind) bool {
	return k == tyF32 || k == tyU32 || k == tyI32
}

func (tc *typeChecker) checkTypeCtor(e *callExpr, sym *symbol) (*wgslType, error) {
	switch sym.name {
	case "array":
		return tc.checkArrayCtor(e)
	case "vec2", "vec3", "vec4":
		return tc.checkVecCtor(e)
	}
	target, err := tc.resolveType(&typeExpr{pos: e.pos, name: sym.name})
	if err != nil {
		return nil, err
	}
	if len(e.args) == 0 {
		return target, nil
	}
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s constructor expects 0 or 1 argument", sym.name)
	}
	argType, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if argType.isConcreteScalar() {
		return target, nil
	}
	if argType.isAbstract() {
		if err := tc.coerceValue(e.args[0], argType, target); err != nil {
			return nil, err
		}
		return target, nil
	}
	return nil, newWGSLError(e.pos, "cannot convert %s to %s", argType, target)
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
		at, err := tc.checkExpr(a)
		if err != nil {
			return nil, err
		}
		if err := tc.coerceValue(a, at, arrType.elem); err != nil {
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
		at, err := tc.checkExpr(a)
		if err != nil {
			return nil, err
		}
		if at.isScalarNumeric() || at.kind == tyBool {
			if err := tc.coerceValue(a, at, target.elem); err != nil {
				return nil, err
			}
			totalComps++
			continue
		}
		if at.kind == tyVec && at.elem.equals(target.elem) {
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
	at, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if at.kind == tyVec && at.vecLen == target.vecLen {
		if target.vecLen == 2 && target.elem.kind == tyF32 {
			if inner, ok := e.args[0].(*callExpr); ok {
				if isym := tc.cm.res.callSyms[inner]; isym != nil && isym.kind == symBuiltin && isym.name == "textureDimensions" {
					tc.cm.texDimsUnwrap[e] = inner
				}
			}
		}
		return target, nil
	}
	if at.isScalarNumeric() || at.kind == tyBool {
		if err := tc.coerceValue(e.args[0], at, target.elem); err != nil {
			return nil, err
		}
		return target, nil
	}
	return nil, newWGSLError(e.args[0].exprPos(), "incompatible argument %s for %s constructor", at, target)
}

func (tc *typeChecker) checkUserCall(e *callExpr, fn *funcDecl) (*wgslType, error) {
	if e.typeArg != nil {
		return nil, newWGSLError(e.pos, "user function %q does not accept type arguments", fn.name)
	}
	params := tc.cm.funcParams[fn]
	if len(e.args) != len(params) {
		return nil, newWGSLError(e.pos, "function %q expects %d args, got %d", fn.name, len(params), len(e.args))
	}
	for i, a := range e.args {
		at, err := tc.checkExpr(a)
		if err != nil {
			return nil, err
		}
		if err := tc.coerceValue(a, at, params[i]); err != nil {
			return nil, err
		}
	}
	return tc.cm.funcRet[fn], nil
}

func (tc *typeChecker) checkBuiltinCall(e *callExpr, sym *symbol) (*wgslType, error) {
	switch sym.name {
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
		return nil, newWGSLError(e.pos, "unsupported builtin function %q", sym.name)
	}
}

func (tc *typeChecker) checkSameTwoArgs(e *callExpr) (*wgslType, error) {
	if len(e.args) != 2 {
		return nil, newWGSLError(e.pos, "%s expects 2 arguments", e.name)
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	res := unifyValueTypes(a, b)
	if res == nil {
		return nil, newWGSLError(e.pos, "%s operands incompatible: %s and %s", e.name, a, b)
	}
	target := concretizeDefault(res)
	if err := tc.coerceValue(e.args[0], a, target); err != nil {
		return nil, err
	}
	if err := tc.coerceValue(e.args[1], b, target); err != nil {
		return nil, err
	}
	return target, nil
}

func (tc *typeChecker) checkClamp(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "clamp expects 3 arguments")
	}
	types := make([]*wgslType, 3)
	for i, arg := range e.args {
		t, err := tc.checkExpr(arg)
		if err != nil {
			return nil, err
		}
		types[i] = t
	}
	res := unifyValueTypes(unifyValueTypes(types[0], types[1]), types[2])
	if res == nil {
		return nil, newWGSLError(e.pos, "clamp operands incompatible: %s, %s, %s", types[0], types[1], types[2])
	}
	target := concretizeDefault(res)
	for i, arg := range e.args {
		if err := tc.coerceValue(arg, types[i], target); err != nil {
			return nil, err
		}
	}
	return target, nil
}

func (tc *typeChecker) checkFloatUnaryBuiltin(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if a.isScalarFloat() {
		if err := tc.coerceValue(e.args[0], a, typeF32); err != nil {
			return nil, err
		}
		return typeF32, nil
	}
	if a.kind == tyVec && a.elem.kind == tyF32 {
		return a, nil
	}
	return nil, newWGSLError(e.pos, "%s expects float scalar or vector, got %s", e.name, a)
}

func (tc *typeChecker) checkSignedUnaryBuiltin(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if a.isSignedNumeric() || (a.kind == tyVec && a.elem.isSignedNumeric()) {
		target := concretizeDefault(a)
		if err := tc.coerceValue(e.args[0], a, target); err != nil {
			return nil, err
		}
		return target, nil
	}
	return nil, newWGSLError(e.pos, "%s unsupported for %s in GLSL ES 3.00", e.name, a)
}

func (tc *typeChecker) checkLength(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "length expects 1 argument")
	}
	a, err := tc.checkExpr(e.args[0])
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
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	if !sameLenVec(a, b) || a.elem.kind != tyF32 || b.elem.kind != tyF32 {
		return nil, newWGSLError(e.pos, "dot expects matching float vectors, got %s and %s", a, b)
	}
	return typeF32, nil
}

func (tc *typeChecker) checkCross(e *callExpr) (*wgslType, error) {
	if len(e.args) != 2 {
		return nil, newWGSLError(e.pos, "cross expects 2 arguments")
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	if !sameLenVec(a, b) || a.vecLen != 3 || a.elem.kind != tyF32 || b.elem.kind != tyF32 {
		return nil, newWGSLError(e.pos, "cross expects vec3<f32> operands, got %s and %s", a, b)
	}
	return vecType(3, typeF32), nil
}

func (tc *typeChecker) checkMix(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "mix expects 3 arguments")
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	b, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	t, err := tc.checkExpr(e.args[2])
	if err != nil {
		return nil, err
	}
	res := unifyValueTypes(a, b)
	if res == nil || (!res.isScalarFloat() && !(res.kind == tyVec && res.elem.kind == tyF32)) {
		return nil, newWGSLError(e.pos, "mix expects float scalar or vector operands, got %s and %s", a, b)
	}
	target := concretizeDefault(res)
	if !t.isScalarFloat() && !t.equals(target) {
		return nil, newWGSLError(e.pos, "mix factor incompatible with %s: %s", target, t)
	}
	if err := tc.coerceValue(e.args[0], a, target); err != nil {
		return nil, err
	}
	if err := tc.coerceValue(e.args[1], b, target); err != nil {
		return nil, err
	}
	if t.isScalarFloat() {
		if err := tc.coerceValue(e.args[2], t, typeF32); err != nil {
			return nil, err
		}
	}
	return target, nil
}

func (tc *typeChecker) checkBoolReduce(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "%s expects 1 argument", e.name)
	}
	a, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if a.kind == tyVec && a.elem.kind == tyBool {
		return typeBool, nil
	}
	return nil, newWGSLError(e.pos, "%s expects bool vector, got %s", e.name, a)
}

func (tc *typeChecker) checkTextureSampleLevel(e *callExpr) (*wgslType, error) {
	if len(e.args) != 4 {
		return nil, newWGSLError(e.pos, "textureSampleLevel expects 4 arguments")
	}
	tex, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	samp, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	uv, err := tc.checkExpr(e.args[2])
	if err != nil {
		return nil, err
	}
	lod, err := tc.checkExpr(e.args[3])
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D || samp.kind != tySampler || uv.kind != tyVec || uv.vecLen != 2 || uv.elem.kind != tyF32 || !lod.isScalarFloat() {
		return nil, newWGSLError(e.pos, "invalid textureSampleLevel argument types")
	}
	if err := tc.coerceValue(e.args[3], lod, typeF32); err != nil {
		return nil, err
	}
	return vecType(4, typeF32), nil
}

func (tc *typeChecker) checkTextureLoad(e *callExpr) (*wgslType, error) {
	if len(e.args) != 3 {
		return nil, newWGSLError(e.pos, "textureLoad expects 3 arguments")
	}
	tex, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	coord, err := tc.checkExpr(e.args[1])
	if err != nil {
		return nil, err
	}
	lod, err := tc.checkExpr(e.args[2])
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D {
		return nil, newWGSLError(e.args[0].exprPos(), "textureLoad expects texture_2d, got %s", tex)
	}
	if coord.kind != tyVec || coord.vecLen != 2 || !coord.elem.isConcreteInt() {
		return nil, newWGSLError(e.args[1].exprPos(), "textureLoad expects ivec2/uvec2 coord, got %s", coord)
	}
	if !lod.isScalarInt() {
		return nil, newWGSLError(e.args[2].exprPos(), "textureLoad lod must be integer constant 0, got %s", lod)
	}
	lodVal, err := tc.evalNonNegIntConst(e.args[2])
	if err != nil || lodVal != 0 {
		return nil, newWGSLError(e.args[2].exprPos(), "textureLoad only supports integer constant lod == 0")
	}
	if lod.kind == tyAbstractInt {
		if err := tc.coerceValue(e.args[2], lod, typeI32); err != nil {
			return nil, err
		}
	}
	return vecType(4, typeF32), nil
}

func (tc *typeChecker) checkTextureDimensions(e *callExpr) (*wgslType, error) {
	if len(e.args) != 1 {
		return nil, newWGSLError(e.pos, "textureDimensions expects 1 argument")
	}
	tex, err := tc.checkExpr(e.args[0])
	if err != nil {
		return nil, err
	}
	if tex.kind != tyTexture2D {
		return nil, newWGSLError(e.args[0].exprPos(), "textureDimensions expects texture_2d, got %s", tex)
	}
	return vecType(2, typeU32), nil
}

// coerceValue allows only single-leaf literal concretization without implicit
// integer-to-f32 conversion or propagation across compound expressions.
func (tc *typeChecker) coerceValue(e expr, src, dst *wgslType) error {
	if src == nil {
		return newWGSLError(e.exprPos(), "unresolved expression type")
	}
	if src.equals(dst) {
		return nil
	}
	if src.kind == tyAbstractInt && (dst.kind == tyI32 || dst.kind == tyU32) {
		if !isSingleLiteral(e) {
			return newWGSLError(e.exprPos(), "cannot implicitly concretize %s expression to %s", src, dst)
		}
		if _, err := tc.evalLiteralInt(e, dst.kind); err != nil {
			return err
		}
		tc.setLeafLiteralKind(e, dst)
		return nil
	}
	if src.kind == tyAbstractFloat && dst.kind == tyF32 {
		if !isSingleLiteral(e) {
			return newWGSLError(e.exprPos(), "cannot implicitly concretize %s expression to %s", src, dst)
		}
		tc.setLeafLiteralKind(e, dst)
		return nil
	}
	return newWGSLError(e.exprPos(), "cannot assign %s to %s", src, dst)
}

func (tc *typeChecker) setLeafLiteralKind(e expr, dst *wgslType) {
	var kind numKind
	switch dst.kind {
	case tyI32:
		kind = numI32
	case tyU32:
		kind = numU32
	case tyF32:
		kind = numF32
	default:
		return
	}
	if ne, ok := e.(*numberExpr); ok {
		tc.cm.numKinds[ne] = kind
		tc.cm.exprTypes[e] = dst
		return
	}
	if ue, ok := e.(*unaryExpr); ok && ue.op == "-" {
		if ne, ok := ue.x.(*numberExpr); ok {
			tc.cm.numKinds[ne] = kind
			tc.cm.exprTypes[ne] = dst
			tc.cm.exprTypes[e] = dst
		}
	}
}

// unifyScalar forbids unifying two abstract integers or implicitly converting
// abstract integers to f32.
func unifyScalar(a, b *wgslType) *wgslType {
	if a == nil || b == nil {
		return nil
	}
	if a.kind == tyAbstractInt && b.kind == tyAbstractInt {
		return nil
	}
	if a.equals(b) && a.isScalarNumeric() {
		return a
	}
	if a.kind == tyAbstractInt && b.isConcreteInt() {
		return b
	}
	if b.kind == tyAbstractInt && a.isConcreteInt() {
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
	if sameLenVec(a, b) {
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
