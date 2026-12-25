package main

import (
	"fmt"
	"maps"
	"strings"
)

type symbolKind uint8

const (
	symConst symbolKind = iota
	symGlobal
	symParam
	symLet
	symVar
	symFunc
	symStruct
	symBuiltin
	symTypeCtor
	symBitcast
)

type symbol struct {
	kind     symbolKind
	name     string
	glslName string
	mutable  bool
	pos      sourcePos
	typ      *wgslType
	constD   *constDecl
	globalD  *globalVarDecl
	funcD    *funcDecl
	structD  *structDecl
	varS     *varStmt
	param    *funcParam
}

// supportedWGSLBuiltins lists the 18 WGSL built-in names supported by this
// controlled subset. User declarations may not shadow or redefine them.
// Names that collide only with GLSL ES 3.00 reserved/built-in identifiers
// (such as in, half, step, distance) remain allowed and are renamed to w_*.
var supportedWGSLBuiltins = map[string]symbolKind{
	"min":                symBuiltin,
	"max":                symBuiltin,
	"clamp":              symBuiltin,
	"exp":                symBuiltin,
	"sqrt":               symBuiltin,
	"floor":              symBuiltin,
	"abs":                symBuiltin,
	"sign":               symBuiltin,
	"length":             symBuiltin,
	"dot":                symBuiltin,
	"cross":              symBuiltin,
	"mix":                symBuiltin,
	"all":                symBuiltin,
	"any":                symBuiltin,
	"textureSampleLevel": symBuiltin,
	"textureLoad":        symBuiltin,
	"textureDimensions":  symBuiltin,
	"bitcast":            symBitcast,
}

var wgslReservedDecls = map[string]bool{
	"f32": true, "i32": true, "u32": true, "bool": true,
	"vec2": true, "vec3": true, "vec4": true,
	"array": true, "texture_2d": true, "sampler": true,
	"true": true, "false": true,
	"fn": true, "let": true, "var": true, "const": true, "struct": true,
	"if": true, "else": true, "for": true, "return": true, "break": true,
	"switch": true, "loop": true, "while": true, "continue": true, "discard": true,
	"alias": true, "case": true, "const_assert": true, "continuing": true,
	"default": true, "diagnostic": true, "enable": true, "override": true, "requires": true,
}

var forbiddenUserPrefixes = []string{
	"_",
	"gl_",
	"w_",
	"u_",
	"a_loc",
	"_v_loc",
	"_ambi_",
}

// glslReserved lists GLSL ES 3.00.6 keywords, §3.7 reserved words (including
// texture/image qualifiers), and §8 built-in function names mapped to w_*.
var glslReserved = map[string]bool{
	"attribute": true, "const": true, "uniform": true, "varying": true,
	"layout": true, "centroid": true, "flat": true, "smooth": true,
	"break": true, "continue": true, "do": true, "for": true, "while": true, "switch": true, "case": true, "default": true,
	"if": true, "else": true, "in": true, "out": true, "inout": true,
	"float": true, "int": true, "uint": true, "bool": true, "void": true, "true": true, "false": true,
	"lowp": true, "mediump": true, "highp": true, "precision": true, "invariant": true, "discard": true, "return": true,
	"mat2": true, "mat3": true, "mat4": true, "dmat2": true, "dmat3": true, "dmat4": true,
	"dmat2x2": true, "dmat2x3": true, "dmat2x4": true,
	"dmat3x2": true, "dmat3x3": true, "dmat3x4": true,
	"dmat4x2": true, "dmat4x3": true, "dmat4x4": true,
	"vec2": true, "vec3": true, "vec4": true, "ivec2": true, "ivec3": true, "ivec4": true,
	"bvec2": true, "bvec3": true, "bvec4": true, "uvec2": true, "uvec3": true, "uvec4": true,
	"mat2x2": true, "mat2x3": true, "mat2x4": true, "mat3x2": true, "mat3x3": true, "mat3x4": true, "mat4x2": true, "mat4x3": true, "mat4x4": true,
	"sampler1D": true, "sampler1DShadow": true, "sampler1DArray": true, "sampler1DArrayShadow": true,
	"isampler1D": true, "isampler1DArray": true, "usampler1D": true, "usampler1DArray": true,
	"sampler2D": true, "sampler3D": true, "samplerCube": true, "sampler2DShadow": true, "samplerCubeShadow": true,
	"sampler2DArray": true, "sampler2DArrayShadow": true,
	"isampler2D": true, "isampler3D": true, "isamplerCube": true, "isampler2DArray": true,
	"usampler2D": true, "usampler3D": true, "usamplerCube": true, "usampler2DArray": true,
	"sampler2DRect": true, "sampler2DRectShadow": true, "isampler2DRect": true, "usampler2DRect": true,
	"sampler3DRect": true,
	"samplerBuffer": true, "isamplerBuffer": true, "usamplerBuffer": true,
	"sampler2DMS": true, "isampler2DMS": true, "usampler2DMS": true,
	"sampler2DMSArray": true, "isampler2DMSArray": true, "usampler2DMSArray": true,
	"samplerCubeArray": true, "samplerCubeArrayShadow": true,
	"isamplerCubeArray": true, "usamplerCubeArray": true,
	"image1D": true, "image2D": true, "image3D": true, "imageCube": true,
	"image2DRect": true, "image1DArray": true, "image2DArray": true, "imageBuffer": true,
	"image2DMS": true, "image2DMSArray": true,
	"iimage1D": true, "iimage2D": true, "iimage3D": true, "iimageCube": true,
	"iimage2DRect": true, "iimage1DArray": true, "iimage2DArray": true, "iimageBuffer": true,
	"iimage2DMS": true, "iimage2DMSArray": true,
	"uimage1D": true, "uimage2D": true, "uimage3D": true, "uimageCube": true,
	"uimage2DRect": true, "uimage1DArray": true, "uimage2DArray": true, "uimageBuffer": true,
	"uimage2DMS": true, "uimage2DMSArray": true,
	"struct": true, "main": true,
	// Reserved for future use in GLSL ES 3.00 section 3.7.
	"common": true, "partition": true, "active": true, "asm": true, "class": true, "union": true,
	"enum": true, "typedef": true, "template": true, "this": true, "packed": true, "goto": true,
	"inline": true, "noinline": true, "volatile": true, "public": true, "static": true,
	"extern": true, "external": true, "interface": true, "long": true, "short": true, "double": true,
	"half": true, "fixed": true, "unsigned": true, "superp": true, "input": true, "output": true,
	"hvec2": true, "hvec3": true, "hvec4": true, "dvec2": true, "dvec3": true, "dvec4": true,
	"fvec2": true, "fvec3": true, "fvec4": true, "filter": true,
	"sizeof": true, "cast": true, "namespace": true, "using": true, "sample": true,
	"noperspective": true, "patch": true, "subroutine": true, "coherent": true,
	"restrict": true, "readonly": true, "writeonly": true, "resource": true,
	"atomic_uint": true, "buffer": true, "shared": true,
	// GLSL ES 3.00 section 8 built-in functions.
	"radians": true, "degrees": true, "sin": true, "cos": true, "tan": true,
	"asin": true, "acos": true, "atan": true, "sinh": true, "cosh": true, "tanh": true,
	"asinh": true, "acosh": true, "atanh": true, "pow": true, "exp": true, "log": true,
	"exp2": true, "log2": true, "sqrt": true, "inversesqrt": true,
	"abs": true, "sign": true, "floor": true, "trunc": true, "round": true, "roundEven": true,
	"ceil": true, "fract": true, "mod": true, "modf": true,
	"min": true, "max": true, "clamp": true, "mix": true, "step": true, "smoothstep": true,
	"isnan": true, "isinf": true,
	"length": true, "distance": true, "dot": true, "cross": true,
	"normalize": true, "faceforward": true, "reflect": true, "refract": true,
	"matrixCompMult": true, "outerProduct": true, "transpose": true, "determinant": true, "inverse": true,
	"lessThan": true, "lessThanEqual": true, "greaterThan": true, "greaterThanEqual": true,
	"equal": true, "notEqual": true, "any": true, "all": true, "not": true,
	"floatBitsToInt": true, "floatBitsToUint": true, "intBitsToFloat": true, "uintBitsToFloat": true,
	"packSnorm2x16": true, "unpackSnorm2x16": true, "packUnorm2x16": true, "unpackUnorm2x16": true,
	"packHalf2x16": true, "unpackHalf2x16": true,
	"textureSize": true, "texture": true, "textureProj": true, "textureLod": true,
	"textureOffset": true, "texelFetch": true, "texelFetchOffset": true,
	"textureProjOffset": true, "textureLodOffset": true, "textureProjLod": true,
	"textureProjLodOffset": true, "textureGrad": true, "textureGradOffset": true,
	"textureProjGrad": true, "textureProjGradOffset": true,
	"dFdx": true, "dFdy": true, "fwidth": true,
}

type glslNameTable struct {
	owner map[string]string
}

func newGLSLNameTable() *glslNameTable {
	return &glslNameTable{owner: make(map[string]string)}
}

func (t *glslNameTable) clone() *glslNameTable {
	return &glslNameTable{owner: maps.Clone(t.owner)}
}

func (t *glslNameTable) reserve(pos sourcePos, glslName, owner string) error {
	if strings.Contains(glslName, "__") || strings.HasPrefix(glslName, "gl_") {
		return newWGSLError(pos, "GLSL identifier %q is forbidden", glslName)
	}
	if prev, exists := t.owner[glslName]; exists {
		return newWGSLError(pos, "GLSL name collision on %q between %s and %s", glslName, prev, owner)
	}
	t.owner[glslName] = owner
	return nil
}

func (t *glslNameTable) allocUser(pos sourcePos, name, owner string) (string, error) {
	mapped := name
	if glslReserved[name] {
		mapped = "w_" + name
	}
	if err := t.reserve(pos, mapped, owner); err != nil {
		return "", err
	}
	return mapped, nil
}

func (t *glslNameTable) allocSynthetic(pos sourcePos, glslName, owner string) (string, error) {
	if err := t.reserve(pos, glslName, owner); err != nil {
		return "", err
	}
	return glslName, nil
}

func validateUserIdent(pos sourcePos, name string) error {
	if name == "" {
		return newWGSLError(pos, "empty identifier")
	}
	if strings.HasSuffix(name, "_") {
		return newWGSLError(pos, "identifier %q must not end with '_'", name)
	}
	if strings.Contains(name, "__") {
		return newWGSLError(pos, "identifier %q must not contain '__'", name)
	}
	for _, prefix := range forbiddenUserPrefixes {
		if strings.HasPrefix(name, prefix) {
			return newWGSLError(pos, "identifier %q uses reserved prefix %q", name, prefix)
		}
	}
	return nil
}

func checkDeclNameAllowed(pos sourcePos, name string) error {
	if err := validateUserIdent(pos, name); err != nil {
		return err
	}
	if _, isBuiltin := supportedWGSLBuiltins[name]; isBuiltin {
		return newWGSLError(pos, "declaration %q cannot shadow supported WGSL builtin", name)
	}
	if wgslReservedDecls[name] {
		return newWGSLError(pos, "declaration %q uses reserved WGSL keyword or type", name)
	}
	return nil
}

type resolvedModule struct {
	mod               *module
	structs           map[string]*symbol
	consts            map[string]*symbol
	globals           map[string]*symbol
	funcs             map[string]*symbol
	identSyms         map[*identExpr]*symbol
	callSyms          map[*callExpr]*symbol
	varSyms           map[*varStmt]*symbol
	paramSyms         map[*funcDecl][]*symbol
	fieldGLSL         map[*structDecl]map[string]string
	uniformBlockNames map[*globalVarDecl]string
	texUniformNames   map[*globalVarDecl]string
	entryWrapperNames map[*funcDecl]string
	moduleGLSL        *glslNameTable
	builtins          map[string]*symbol
	typeCtors         map[string]*symbol
}

type resolver struct {
	rm          *resolvedModule
	scopes      []map[string]*symbol
	localTables []*glslNameTable
	curFunc     *funcDecl
	funcCalls   map[*funcDecl][]*funcDecl
}

func resolveModule(mod *module) (*resolvedModule, error) {
	rm := &resolvedModule{
		mod:               mod,
		structs:           make(map[string]*symbol, len(mod.structs)),
		consts:            make(map[string]*symbol, len(mod.consts)),
		globals:           make(map[string]*symbol, len(mod.globals)),
		funcs:             make(map[string]*symbol, len(mod.funcs)),
		identSyms:         make(map[*identExpr]*symbol),
		callSyms:          make(map[*callExpr]*symbol),
		varSyms:           make(map[*varStmt]*symbol),
		paramSyms:         make(map[*funcDecl][]*symbol, len(mod.funcs)),
		fieldGLSL:         make(map[*structDecl]map[string]string, len(mod.structs)),
		uniformBlockNames: make(map[*globalVarDecl]string),
		texUniformNames:   make(map[*globalVarDecl]string),
		entryWrapperNames: make(map[*funcDecl]string),
		moduleGLSL:        newGLSLNameTable(),
		builtins:          make(map[string]*symbol, len(supportedWGSLBuiltins)),
		typeCtors:         make(map[string]*symbol),
	}
	for name, kind := range supportedWGSLBuiltins {
		rm.builtins[name] = &symbol{kind: kind, name: name, glslName: name}
	}
	for _, name := range []string{"f32", "i32", "u32", "bool", "vec2", "vec3", "vec4", "array"} {
		rm.typeCtors[name] = &symbol{kind: symTypeCtor, name: name, glslName: name}
	}
	for _, synth := range []string{"u_fb_flip", "_ambi_frag_color", "_in", "_out"} {
		if _, err := rm.moduleGLSL.allocSynthetic(sourcePos{}, synth, "compiler reserved "+synth); err != nil {
			return nil, err
		}
	}
	res := &resolver{
		rm:        rm,
		scopes:    []map[string]*symbol{make(map[string]*symbol)},
		funcCalls: make(map[*funcDecl][]*funcDecl, len(mod.funcs)),
	}
	if err := res.registerTopLevel(); err != nil {
		return nil, err
	}
	if err := res.resolveStructTypesAndAttrs(); err != nil {
		return nil, err
	}
	if err := res.resolveGlobalAttrs(); err != nil {
		return nil, err
	}
	if err := res.resolveConsts(); err != nil {
		return nil, err
	}
	if err := res.resolveFuncs(); err != nil {
		return nil, err
	}
	if err := res.checkNoRecursion(); err != nil {
		return nil, err
	}
	return rm, nil
}

func (r *resolver) registerTopLevel() error {
	for _, s := range r.rm.mod.structs {
		if err := r.registerStruct(s); err != nil {
			return err
		}
	}
	for _, c := range r.rm.mod.consts {
		if err := r.registerConst(c); err != nil {
			return err
		}
	}
	for _, g := range r.rm.mod.globals {
		if err := r.registerGlobal(g); err != nil {
			return err
		}
	}
	for _, fn := range r.rm.mod.funcs {
		if err := r.registerFunc(fn); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) insertTopLevel(sym *symbol) error {
	if prev, dup := r.scopes[0][sym.name]; dup {
		return newWGSLError(sym.pos, "duplicate top-level declaration %q (previously declared at %s)", sym.name, prev.pos)
	}
	r.scopes[0][sym.name] = sym
	return nil
}

func (r *resolver) registerStruct(s *structDecl) error {
	if err := checkDeclNameAllowed(s.pos, s.name); err != nil {
		return err
	}
	glslName, err := r.rm.moduleGLSL.allocUser(s.pos, s.name, "struct "+s.name)
	if err != nil {
		return err
	}
	sym := &symbol{kind: symStruct, name: s.name, glslName: glslName, pos: s.pos, structD: s}
	if err := r.insertTopLevel(sym); err != nil {
		return err
	}
	r.rm.structs[s.name] = sym
	fTable := newGLSLNameTable()
	fMap := make(map[string]string, len(s.fields))
	for _, f := range s.fields {
		if err := checkDeclNameAllowed(f.pos, f.name); err != nil {
			return err
		}
		if _, dup := fMap[f.name]; dup {
			return newWGSLError(f.pos, "duplicate field %q in struct %q", f.name, s.name)
		}
		mapped, err := fTable.allocUser(f.pos, f.name, "field "+s.name+"."+f.name)
		if err != nil {
			return err
		}
		fMap[f.name] = mapped
	}
	r.rm.fieldGLSL[s] = fMap
	return nil
}

func (r *resolver) registerConst(c *constDecl) error {
	if err := checkDeclNameAllowed(c.pos, c.name); err != nil {
		return err
	}
	glslName, err := r.rm.moduleGLSL.allocUser(c.pos, c.name, "const "+c.name)
	if err != nil {
		return err
	}
	sym := &symbol{kind: symConst, name: c.name, glslName: glslName, pos: c.pos, constD: c}
	if err := r.insertTopLevel(sym); err != nil {
		return err
	}
	r.rm.consts[c.name] = sym
	return nil
}

func (r *resolver) registerGlobal(g *globalVarDecl) error {
	if err := checkDeclNameAllowed(g.pos, g.name); err != nil {
		return err
	}
	glslName, err := r.rm.moduleGLSL.allocUser(g.pos, g.name, "global "+g.name)
	if err != nil {
		return err
	}
	sym := &symbol{kind: symGlobal, name: g.name, glslName: glslName, pos: g.pos, globalD: g}
	if err := r.insertTopLevel(sym); err != nil {
		return err
	}
	r.rm.globals[g.name] = sym
	if g.addrSpace == "uniform" {
		blockName, err := r.rm.moduleGLSL.allocSynthetic(g.pos, g.typ.name+"Block", "uniform block for "+g.name)
		if err != nil {
			return err
		}
		r.rm.uniformBlockNames[g] = blockName
	}
	if g.typ.name == "texture_2d" {
		texName, err := r.rm.moduleGLSL.allocSynthetic(g.pos, "u_"+g.name, "sampler uniform for "+g.name)
		if err != nil {
			return err
		}
		r.rm.texUniformNames[g] = texName
	}
	return nil
}

func (r *resolver) registerFunc(fn *funcDecl) error {
	if err := checkDeclNameAllowed(fn.pos, fn.name); err != nil {
		return err
	}
	glslName, err := r.rm.moduleGLSL.allocUser(fn.pos, fn.name, "fn "+fn.name)
	if err != nil {
		return err
	}
	sym := &symbol{kind: symFunc, name: fn.name, glslName: glslName, pos: fn.pos, funcD: fn}
	if err := r.insertTopLevel(sym); err != nil {
		return err
	}
	r.rm.funcs[fn.name] = sym
	if fn.stage != stageNone {
		wrapper, err := r.rm.moduleGLSL.allocSynthetic(fn.pos, "_ambi_entry_"+fn.name, "entry wrapper for "+fn.name)
		if err != nil {
			return err
		}
		r.rm.entryWrapperNames[fn] = wrapper
	}
	return nil
}

func (r *resolver) resolveStructTypesAndAttrs() error {
	for _, s := range r.rm.mod.structs {
		for _, f := range s.fields {
			if err := r.resolveTypeExprCounts(f.typ); err != nil {
				return err
			}
			if err := r.resolveNumericAttrs(f.attrs); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *resolver) resolveGlobalAttrs() error {
	for _, g := range r.rm.mod.globals {
		if err := r.resolveTypeExprCounts(g.typ); err != nil {
			return err
		}
		if err := r.resolveNumericAttrs(g.attrs); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) resolveNumericAttrs(attrs []attr) error {
	for _, a := range attrs {
		switch a.name {
		case "location", "group", "binding", "align", "size":
			for _, arg := range a.args {
				if err := r.resolveExpr(arg); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *resolver) resolveConsts() error {
	for _, c := range r.rm.mod.consts {
		if err := r.resolveExpr(c.value); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) resolveFuncs() error {
	for _, fn := range r.rm.mod.funcs {
		if err := r.resolveNumericAttrs(fn.attrs); err != nil {
			return err
		}
		if err := r.resolveTypeExprCounts(fn.retType); err != nil {
			return err
		}
		if err := r.resolveNumericAttrs(fn.retAttrs); err != nil {
			return err
		}
		r.curFunc = fn
		r.pushLocalScope()
		psyms := make([]*symbol, len(fn.params))
		for i := range fn.params {
			p := &fn.params[i]
			if err := r.resolveTypeExprCounts(p.typ); err != nil {
				return err
			}
			if err := r.resolveNumericAttrs(p.attrs); err != nil {
				return err
			}
			sym, err := r.declareLocal(p.pos, p.name, symParam, false)
			if err != nil {
				return err
			}
			sym.param = p
			psyms[i] = sym
		}
		r.rm.paramSyms[fn] = psyms
		if err := r.resolveBlock(fn.body); err != nil {
			return err
		}
		r.popLocalScope()
		r.curFunc = nil
	}
	return nil
}

func (r *resolver) pushLocalScope() {
	r.scopes = append(r.scopes, make(map[string]*symbol))
	var parent *glslNameTable
	if len(r.localTables) == 0 {
		parent = r.rm.moduleGLSL.clone()
	} else {
		parent = r.localTables[len(r.localTables)-1].clone()
	}
	r.localTables = append(r.localTables, parent)
}

func (r *resolver) popLocalScope() {
	r.scopes = r.scopes[:len(r.scopes)-1]
	r.localTables = r.localTables[:len(r.localTables)-1]
}

func (r *resolver) lookup(name string) *symbol {
	for _, sc := range r.scopes {
		if sym, ok := sc[name]; ok {
			return sym
		}
	}
	return nil
}

func (r *resolver) declareLocal(pos sourcePos, name string, kind symbolKind, mutable bool) (*symbol, error) {
	if err := checkDeclNameAllowed(pos, name); err != nil {
		return nil, err
	}
	// Controlled subset forbids shadowing outer locals, parameters, or globals.
	if prev := r.lookup(name); prev != nil {
		return nil, newWGSLError(pos, "declaration %q shadows or redeclares existing symbol at %s", name, prev.pos)
	}
	curTable := r.localTables[len(r.localTables)-1]
	glslName, err := curTable.allocUser(pos, name, "local "+name)
	if err != nil {
		return nil, err
	}
	sym := &symbol{kind: kind, name: name, glslName: glslName, mutable: mutable, pos: pos}
	r.scopes[len(r.scopes)-1][name] = sym
	return sym, nil
}

func (r *resolver) resolveBlock(blk *blockStmt) error {
	if blk == nil {
		return nil
	}
	r.pushLocalScope()
	defer r.popLocalScope()
	for _, s := range blk.stmts {
		if err := r.resolveStmt(s); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) resolveStmt(s stmt) error {
	switch st := s.(type) {
	case *varStmt:
		return r.resolveVarStmt(st)
	case *assignStmt:
		if err := r.resolveExpr(st.lhs); err != nil {
			return err
		}
		return r.resolveExpr(st.rhs)
	case *ifStmt:
		return r.resolveIfStmt(st)
	case *forStmt:
		return r.resolveForStmt(st)
	case *returnStmt:
		return r.resolveExpr(st.value)
	case *breakStmt:
		return nil
	default:
		return newWGSLError(s.stmtPos(), "unsupported statement node")
	}
}

func (r *resolver) resolveVarStmt(st *varStmt) error {
	if err := r.resolveTypeExprCounts(st.typ); err != nil {
		return err
	}
	if err := r.resolveExpr(st.init); err != nil {
		return err
	}
	kind := symLet
	if st.mutable {
		kind = symVar
	}
	sym, err := r.declareLocal(st.pos, st.name, kind, st.mutable)
	if err != nil {
		return err
	}
	sym.varS = st
	r.rm.varSyms[st] = sym
	return nil
}

func (r *resolver) resolveIfStmt(st *ifStmt) error {
	if err := r.resolveExpr(st.cond); err != nil {
		return err
	}
	if err := r.resolveBlock(st.then); err != nil {
		return err
	}
	if elsIf, ok := st.els.(*ifStmt); ok {
		return r.resolveIfStmt(elsIf)
	}
	if elsBlk, ok := st.els.(*blockStmt); ok {
		return r.resolveBlock(elsBlk)
	}
	return nil
}

func (r *resolver) resolveForStmt(st *forStmt) error {
	r.pushLocalScope()
	defer r.popLocalScope()
	if st.init != nil {
		if err := r.resolveStmt(st.init); err != nil {
			return err
		}
	}
	if err := r.resolveExpr(st.cond); err != nil {
		return err
	}
	if st.post != nil {
		if err := r.resolveStmt(st.post); err != nil {
			return err
		}
	}
	return r.resolveBlock(st.body)
}

func (r *resolver) resolveTypeExprCounts(te *typeExpr) error {
	if te == nil {
		return nil
	}
	if te.count != nil {
		if err := r.resolveExpr(te.count); err != nil {
			return err
		}
	}
	return r.resolveTypeExprCounts(te.elem)
}

func (r *resolver) resolveExpr(e expr) error {
	if e == nil {
		return nil
	}
	switch ex := e.(type) {
	case *identExpr:
		sym := r.lookup(ex.name)
		if sym == nil {
			return newWGSLError(ex.pos, "undefined identifier %q", ex.name)
		}
		if sym.kind == symStruct {
			return newWGSLError(ex.pos, "struct %q cannot be used as a value", ex.name)
		}
		r.rm.identSyms[ex] = sym
		return nil
	case *numberExpr, *boolExpr:
		return nil
	case *unaryExpr:
		return r.resolveExpr(ex.x)
	case *binaryExpr:
		if err := r.resolveExpr(ex.left); err != nil {
			return err
		}
		return r.resolveExpr(ex.right)
	case *memberExpr:
		return r.resolveExpr(ex.base)
	case *indexExpr:
		if err := r.resolveExpr(ex.base); err != nil {
			return err
		}
		return r.resolveExpr(ex.index)
	case *callExpr:
		return r.resolveCallExpr(ex)
	default:
		return newWGSLError(e.exprPos(), "unsupported expression node")
	}
}

func (r *resolver) resolveCallExpr(ex *callExpr) error {
	if err := r.resolveTypeExprCounts(ex.typeArg); err != nil {
		return err
	}
	sym, err := r.bindCallee(ex)
	if err != nil {
		return err
	}
	r.rm.callSyms[ex] = sym
	if sym.kind == symFunc && r.curFunc != nil {
		r.funcCalls[r.curFunc] = append(r.funcCalls[r.curFunc], sym.funcD)
	}
	for _, a := range ex.args {
		if err := r.resolveExpr(a); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) bindCallee(ex *callExpr) (*symbol, error) {
	if sym, ok := r.rm.builtins[ex.name]; ok {
		return sym, nil
	}
	if sym, ok := r.rm.typeCtors[ex.name]; ok {
		return sym, nil
	}
	sym := r.lookup(ex.name)
	if sym == nil || sym.kind != symFunc {
		return nil, newWGSLError(ex.pos, "unsupported or undefined function %q", ex.name)
	}
	if sym.funcD.stage != stageNone {
		return nil, newWGSLError(ex.pos, "cannot call stage entry function %q", ex.name)
	}
	return sym, nil
}

func (r *resolver) checkNoRecursion() error {
	visiting := make(map[*funcDecl]bool, len(r.rm.mod.funcs))
	visited := make(map[*funcDecl]bool, len(r.rm.mod.funcs))
	var visit func(fn *funcDecl) error
	visit = func(fn *funcDecl) error {
		if visited[fn] {
			return nil
		}
		if visiting[fn] {
			return newWGSLError(fn.pos, "recursive call involving function %q is not supported", fn.name)
		}
		visiting[fn] = true
		for _, callee := range r.funcCalls[fn] {
			if err := visit(callee); err != nil {
				return err
			}
		}
		delete(visiting, fn)
		visited[fn] = true
		return nil
	}
	for _, fn := range r.rm.mod.funcs {
		if err := visit(fn); err != nil {
			return err
		}
	}
	return nil
}

// resolveStageGLSLNames allocates synthetic per-stage attribute and varying
// names from a clone of the module-level single-source GLSL name table.
func resolveStageGLSLNames(rm *resolvedModule, sa *stageAnalysis) (attrGLSL, varyingGLSL map[int]string, err error) {
	table := rm.moduleGLSL.clone()
	attrGLSL = make(map[int]string, len(sa.vsInLocations))
	for _, loc := range sa.vsInLocations {
		name, err := table.allocSynthetic(sa.vsEntry.pos, fmt.Sprintf("a_loc%d", loc), fmt.Sprintf("vertex attribute @location(%d)", loc))
		if err != nil {
			return nil, nil, err
		}
		attrGLSL[loc] = name
	}
	varyingGLSL = make(map[int]string, len(sa.varyingFields))
	for i := range sa.varyingFields {
		v := &sa.varyingFields[i]
		if v.isPos {
			continue
		}
		name, err := table.allocSynthetic(v.field.pos, fmt.Sprintf("_v_loc%d", v.location), fmt.Sprintf("varying @location(%d)", v.location))
		if err != nil {
			return nil, nil, err
		}
		varyingGLSL[v.location] = name
	}
	return attrGLSL, varyingGLSL, nil
}
