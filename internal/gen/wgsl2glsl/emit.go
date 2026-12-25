package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// glslReserved lists GLSL ES 3.00 keywords, reserved words, and easily
// shadowed built-in function names that must be renamed with a safe w_ prefix.
var glslReserved = map[string]bool{
	"attribute": true, "const": true, "uniform": true, "varying": true,
	"layout": true, "centroid": true, "flat": true, "smooth": true,
	"break": true, "continue": true, "do": true, "for": true, "while": true, "switch": true, "case": true, "default": true,
	"if": true, "else": true, "in": true, "out": true, "inout": true,
	"float": true, "int": true, "uint": true, "bool": true, "void": true, "true": true, "false": true,
	"lowp": true, "mediump": true, "highp": true, "precision": true, "invariant": true, "discard": true, "return": true,
	"mat2": true, "mat3": true, "mat4": true, "dmat2": true, "dmat3": true, "dmat4": true,
	"vec2": true, "vec3": true, "vec4": true, "ivec2": true, "ivec3": true, "ivec4": true,
	"bvec2": true, "bvec3": true, "bvec4": true, "uvec2": true, "uvec3": true, "uvec4": true,
	"mat2x2": true, "mat2x3": true, "mat2x4": true, "mat3x2": true, "mat3x3": true, "mat3x4": true, "mat4x2": true, "mat4x3": true, "mat4x4": true,
	"sampler2D": true, "sampler3D": true, "samplerCube": true, "sampler2DShadow": true, "samplerCubeShadow": true,
	"sampler2DArray": true, "sampler2DArrayShadow": true,
	"isampler2D": true, "isampler3D": true, "isamplerCube": true, "isampler2DArray": true,
	"usampler2D": true, "usampler3D": true, "usamplerCube": true, "usampler2DArray": true,
	"struct": true, "main": true,
	// Reserved for future use in GLSL ES 3.00 section 3.7.
	"common": true, "partition": true, "active": true, "asm": true, "class": true, "union": true,
	"enum": true, "typedef": true, "template": true, "this": true, "packed": true, "goto": true,
	"inline": true, "noinline": true, "volatile": true, "public": true, "static": true,
	"extern": true, "external": true, "interface": true, "long": true, "short": true, "double": true,
	"half": true, "fixed": true, "unsigned": true, "superp": true, "input": true, "output": true,
	"hvec2": true, "hvec3": true, "hvec4": true, "dvec2": true, "dvec3": true, "dvec4": true,
	"fvec2": true, "fvec3": true, "fvec4": true, "sampler3DRect": true, "filter": true,
	"image1D": true, "image2D": true, "image3D": true, "imageCube": true, "sizeof": true, "cast": true,
	"namespace": true, "using": true, "sample": true,
	"noperspective": true, "patch": true, "subroutine": true, "coherent": true,
	"restrict": true, "readonly": true, "writeonly": true, "resource": true,
	"atomic_uint": true, "buffer": true, "shared": true,
	// GLSL ES 3.00 section 8 built-in functions that must not be shadowed or redeclared.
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

func safeIdent(name string) (string, error) {
	if strings.Contains(name, "__") || strings.HasPrefix(name, "gl_") {
		return "", newWGSLError(sourcePos{}, "identifier %q is forbidden in GLSL ES 3.00", name)
	}
	if glslReserved[name] {
		return "w_" + name, nil
	}
	return name, nil
}

func checkModuleNameCollisions(mod *module) (map[string]string, error) {
	seen := seedCompilerReservedNames()
	registerUser := func(name string, pos sourcePos) error {
		mapped, err := safeIdent(name)
		if err != nil {
			return err
		}
		if prev, dup := seen[mapped]; dup {
			return newWGSLError(pos, "GLSL rename collision between %q and %q (-> %q)", prev, name, mapped)
		}
		seen[mapped] = name
		return nil
	}
	registerSynthetic := func(name string) error {
		if prev, dup := seen[name]; dup {
			return newWGSLError(sourcePos{}, "GLSL synthetic symbol %q collides with %q", name, prev)
		}
		seen[name] = "<synthetic:" + name + ">"
		return nil
	}
	for _, s := range mod.structs {
		if err := registerUser(s.name, s.pos); err != nil {
			return nil, err
		}
		fseen := make(map[string]string)
		for _, f := range s.fields {
			mapped, err := safeIdent(f.name)
			if err != nil {
				return nil, err
			}
			if prev, dup := fseen[mapped]; dup {
				return nil, newWGSLError(f.pos, "GLSL struct field rename collision between %q and %q", prev, f.name)
			}
			fseen[mapped] = f.name
		}
	}
	for _, c := range mod.consts {
		if err := registerUser(c.name, c.pos); err != nil {
			return nil, err
		}
	}
	for _, g := range mod.globals {
		if err := registerGlobalSymbols(g, registerUser, registerSynthetic); err != nil {
			return nil, err
		}
	}
	for _, fn := range mod.funcs {
		if err := registerFuncSymbols(fn, registerUser, registerSynthetic); err != nil {
			return nil, err
		}
	}
	for _, fn := range mod.funcs {
		if err := checkFuncLocalCollisions(fn, seen); err != nil {
			return nil, err
		}
	}
	return seen, nil
}

func seedCompilerReservedNames() map[string]string {
	return map[string]string{
		"u_fb_flip":        "<synthetic:u_fb_flip>",
		"_ambi_frag_color": "<synthetic:_ambi_frag_color>",
		"_in":              "<synthetic:_in>",
		"_out":             "<synthetic:_out>",
	}
}

func registerGlobalSymbols(g *globalVarDecl, registerUser func(string, sourcePos) error, registerSynthetic func(string) error) error {
	if err := registerUser(g.name, g.pos); err != nil {
		return err
	}
	if g.addrSpace == "uniform" {
		if err := registerSynthetic(g.typ.name + "Block"); err != nil {
			return err
		}
	}
	if g.typ.name == "texture_2d" {
		if err := registerSynthetic("u_" + g.name); err != nil {
			return err
		}
	}
	return nil
}

func registerFuncSymbols(fn *funcDecl, registerUser func(string, sourcePos) error, registerSynthetic func(string) error) error {
	if err := registerUser(fn.name, fn.pos); err != nil {
		return err
	}
	if fn.stage != stageNone {
		if err := registerSynthetic("_ambi_entry_" + fn.name); err != nil {
			return err
		}
	}
	return nil
}

func checkStageNameCollisions(sa *stageAnalysis, base map[string]string) error {
	seen := make(map[string]string, len(base)+len(sa.vsInLocations)+len(sa.varyingFields))
	maps.Copy(seen, base)
	for _, loc := range sa.vsInLocations {
		synth := fmt.Sprintf("a_loc%d", loc)
		if prev, dup := seen[synth]; dup {
			return newWGSLError(sourcePos{}, "GLSL synthetic attribute %q collides with %q", synth, prev)
		}
		seen[synth] = "<synthetic:" + synth + ">"
	}
	for i := range sa.varyingFields {
		v := &sa.varyingFields[i]
		if v.isPos {
			continue
		}
		synth := fmt.Sprintf("_v_loc%d", v.location)
		if prev, dup := seen[synth]; dup {
			return newWGSLError(sourcePos{}, "GLSL synthetic varying %q collides with %q", synth, prev)
		}
		seen[synth] = "<synthetic:" + synth + ">"
	}
	for _, fn := range sa.vsReach.funcs {
		if err := checkFuncLocalCollisions(fn, seen); err != nil {
			return err
		}
	}
	for _, fn := range sa.fsReach.funcs {
		if err := checkFuncLocalCollisions(fn, seen); err != nil {
			return err
		}
	}
	return nil
}

func checkFuncLocalCollisions(fn *funcDecl, moduleSeen map[string]string) error {
	seen := make(map[string]string, len(moduleSeen)+len(fn.params))
	maps.Copy(seen, moduleSeen)
	add := func(name string, pos sourcePos) error {
		mapped, err := safeIdent(name)
		if err != nil {
			return err
		}
		if prev, dup := seen[mapped]; dup && (strings.HasPrefix(prev, "<synthetic:") || prev != name) {
			return newWGSLError(pos, "GLSL local rename collision between %q and %q in %s", prev, name, fn.name)
		}
		seen[mapped] = name
		return nil
	}
	for _, p := range fn.params {
		if err := add(p.name, p.pos); err != nil {
			return err
		}
	}
	return walkLocalCollisionBlock(fn.body, add)
}

func walkLocalCollisionBlock(blk *blockStmt, add func(string, sourcePos) error) error {
	if blk == nil {
		return nil
	}
	for _, s := range blk.stmts {
		if err := walkLocalCollisionStmt(s, add); err != nil {
			return err
		}
	}
	return nil
}

func walkLocalCollisionStmt(s stmt, add func(string, sourcePos) error) error {
	switch st := s.(type) {
	case *varStmt:
		return add(st.name, st.pos)
	case *ifStmt:
		if err := walkLocalCollisionBlock(st.then, add); err != nil {
			return err
		}
		if elsIf, ok := st.els.(*ifStmt); ok {
			return walkLocalCollisionStmt(elsIf, add)
		}
		if elsBlk, ok := st.els.(*blockStmt); ok {
			return walkLocalCollisionBlock(elsBlk, add)
		}
	case *forStmt:
		if vs, ok := st.init.(*varStmt); ok {
			if err := add(vs.name, vs.pos); err != nil {
				return err
			}
		}
		return walkLocalCollisionBlock(st.body, add)
	}
	return nil
}

type emitter struct {
	cm  *checkedModule
	buf strings.Builder
	err error
}

func emitVertexGLSL(cm *checkedModule, sa *stageAnalysis) (string, error) {
	em := &emitter{cm: cm}
	em.writeHeader()
	em.writeReachableStructs(sa.vsReach)
	em.writeUniforms(sa.vsReach, true)
	em.writeReachableConsts(sa.vsReach)
	em.writeVertexIO(sa)
	em.writeReachableFuncs(sa.vsReach)
	em.writeVertexMain(sa)
	if em.err != nil {
		return "", em.err
	}
	return em.buf.String(), nil
}

func emitFragmentGLSL(cm *checkedModule, sa *stageAnalysis) (string, error) {
	em := &emitter{cm: cm}
	em.writeHeader()
	em.writeReachableStructs(sa.fsReach)
	em.writeUniforms(sa.fsReach, sa.usesFragCoord)
	em.writeReachableConsts(sa.fsReach)
	em.writeFragmentIO(sa)
	em.writeReachableFuncs(sa.fsReach)
	em.writeFragmentMain(sa)
	if em.err != nil {
		return "", em.err
	}
	return em.buf.String(), nil
}

func (em *emitter) writeHeader() {
	em.buf.WriteString("#version 300 es\n")
	em.buf.WriteString("precision highp float;\n")
	em.buf.WriteString("precision highp int;\n")
	em.buf.WriteString("precision highp sampler2D;\n\n")
}

func (em *emitter) writeReachableStructs(reach *stageReach) {
	for _, s := range reach.structs {
		if em.isUniformBlockStruct(s.name, reach) {
			continue
		}
		em.buf.WriteString("struct ")
		em.buf.WriteString(em.ident(s.name))
		em.buf.WriteString(" {\n")
		for _, f := range s.fields {
			ft, err := resolveStructFieldType(em.cm, f)
			if err != nil {
				em.err = err
				return
			}
			em.buf.WriteString("  ")
			em.buf.WriteString(em.glslVarDecl(ft, em.ident(f.name)))
			em.buf.WriteString(";\n")
		}
		em.buf.WriteString("};\n\n")
	}
}

func (em *emitter) isUniformBlockStruct(name string, reach *stageReach) bool {
	for gName := range reach.globals {
		g := em.cm.globals[gName]
		if g.addrSpace == "uniform" && g.typ.name == name {
			return true
		}
	}
	return false
}

func (em *emitter) writeUniforms(reach *stageReach, needFBFlip bool) {
	if needFBFlip {
		em.buf.WriteString("uniform vec2 u_fb_flip;\n")
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for k := range reach.globals {
			if !yield(k) {
				return
			}
		}
	})
	for _, name := range names {
		g := em.cm.globals[name]
		gt := em.cm.globalTypes[g]
		switch gt.kind {
		case tyStruct:
			if g.addrSpace != "uniform" {
				em.err = newWGSLError(g.pos, "unsupported struct global %q", g.name)
				return
			}
			em.writeUniformBlock(g, gt.structDecl)
		case tyTexture2D:
			em.buf.WriteString("uniform highp sampler2D u_")
			em.buf.WriteString(g.name)
			em.buf.WriteString(";\n")
		case tySampler:
			// Samplers are metadata-only in WebGL2 combined sampler2D bindings.
		default:
			em.err = newWGSLError(g.pos, "unsupported global type %s for %q", gt, g.name)
			return
		}
	}
	em.buf.WriteByte('\n')
}

func (em *emitter) writeUniformBlock(g *globalVarDecl, sd *structDecl) {
	blockName := sd.name + "Block"
	em.buf.WriteString("layout(std140) uniform ")
	em.buf.WriteString(blockName)
	em.buf.WriteString(" {\n")
	for _, f := range sd.fields {
		ft, err := resolveStructFieldType(em.cm, f)
		if err != nil {
			em.err = err
			return
		}
		em.buf.WriteString("  ")
		em.buf.WriteString(em.glslVarDecl(ft, em.ident(f.name)))
		em.buf.WriteString(";\n")
	}
	em.buf.WriteString("} ")
	em.buf.WriteString(em.ident(g.name))
	em.buf.WriteString(";\n")
}

func (em *emitter) writeReachableConsts(reach *stageReach) {
	if len(reach.consts) == 0 {
		return
	}
	for _, c := range reach.consts {
		ct := em.cm.constTypes[c]
		em.buf.WriteString("const ")
		em.buf.WriteString(glslTypeName(ct))
		em.buf.WriteByte(' ')
		em.buf.WriteString(em.ident(c.name))
		em.buf.WriteString(" = ")
		em.buf.WriteString(em.emitExpr(c.value, 0))
		em.buf.WriteString(";\n")
	}
	em.buf.WriteByte('\n')
}

func (em *emitter) writeVertexIO(sa *stageAnalysis) {
	for i, loc := range sa.vsInLocations {
		pt := em.cm.paramTypes[sa.vsEntry][sa.vsInParams[i].name]
		fmt.Fprintf(&em.buf, "layout(location = %d) in %s a_loc%d;\n", loc, glslTypeName(pt), loc)
	}
	sorted := sortedVaryings(sa.varyingFields)
	for i := range sorted {
		v := &sorted[i]
		if v.isPos {
			continue
		}
		if v.isFlat {
			em.buf.WriteString("flat ")
		}
		fmt.Fprintf(&em.buf, "out %s _v_loc%d;\n", glslTypeName(v.fieldType), v.location)
	}
	em.buf.WriteByte('\n')
}

func (em *emitter) writeFragmentIO(sa *stageAnalysis) {
	for _, v := range sortedVaryings(sa.varyingFields) {
		if v.isPos {
			continue
		}
		if v.isFlat {
			em.buf.WriteString("flat ")
		}
		fmt.Fprintf(&em.buf, "in %s _v_loc%d;\n", glslTypeName(v.fieldType), v.location)
	}
	em.buf.WriteString("layout(location = 0) out vec4 _ambi_frag_color;\n\n")
}

func sortedVaryings(in []ioFieldAttr) []ioFieldAttr {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b ioFieldAttr) int {
		if a.isPos != b.isPos {
			if a.isPos {
				return -1
			}
			return 1
		}
		return a.location - b.location
	})
	return out
}

func (em *emitter) writeReachableFuncs(reach *stageReach) {
	for _, fn := range reach.funcs {
		em.writeFunc(fn)
	}
}

func (em *emitter) writeFunc(fn *funcDecl) {
	name := em.ident(fn.name)
	if fn.stage != stageNone {
		name = "_ambi_entry_" + fn.name
	}
	rt := em.cm.funcRet[fn]
	em.buf.WriteString(glslTypeName(rt))
	em.buf.WriteByte(' ')
	em.buf.WriteString(name)
	em.buf.WriteByte('(')
	for i, p := range fn.params {
		if i > 0 {
			em.buf.WriteString(", ")
		}
		pt := em.cm.funcParams[fn][i]
		em.buf.WriteString(em.glslVarDecl(pt, em.ident(p.name)))
	}
	em.buf.WriteString(") {\n")
	em.emitBlockBody(fn.body, 1)
	em.buf.WriteString("}\n\n")
}

func (em *emitter) writeVertexMain(sa *stageAnalysis) {
	retType := em.cm.funcRet[sa.vsEntry]
	em.buf.WriteString("void main() {\n  ")
	em.buf.WriteString(glslTypeName(retType))
	em.buf.WriteString(" _out = _ambi_entry_")
	em.buf.WriteString(sa.vsEntry.name)
	em.buf.WriteByte('(')
	locByParam := make(map[string]int, len(sa.vsInParams))
	for i, p := range sa.vsInParams {
		locByParam[p.name] = sa.vsInLocations[i]
	}
	for i, p := range sa.vsEntry.params {
		if i > 0 {
			em.buf.WriteString(", ")
		}
		if p.name == sa.vsVertexIndex {
			em.buf.WriteString("uint(gl_VertexID)")
		} else {
			fmt.Fprintf(&em.buf, "a_loc%d", locByParam[p.name])
		}
	}
	em.buf.WriteString(");\n")
	var posName string
	for _, v := range sortedVaryings(sa.varyingFields) {
		if v.isPos {
			posName = em.ident(v.name)
			continue
		}
		fmt.Fprintf(&em.buf, "  _v_loc%d = _out.%s;\n", v.location, em.ident(v.name))
	}
	fmt.Fprintf(&em.buf, "  gl_Position = _out.%s;\n", posName)
	em.buf.WriteString("  gl_Position.y *= -u_fb_flip.x; // Canvas: (-1.0, fbH); FBO: (1.0, 0.0)\n")
	em.buf.WriteString("  gl_Position.z = gl_Position.z * 2.0 - gl_Position.w;\n")
	em.buf.WriteString("}\n")
}

func (em *emitter) writeFragmentMain(sa *stageAnalysis) {
	inType := em.cm.funcParams[sa.fsEntry][0]
	em.buf.WriteString("void main() {\n  ")
	em.buf.WriteString(glslTypeName(inType))
	em.buf.WriteString(" _in;\n")
	for _, v := range sortedVaryings(sa.varyingFields) {
		if v.isPos {
			if sa.usesFragCoord {
				fmt.Fprintf(&em.buf, "  _in.%s = vec4(gl_FragCoord.x, u_fb_flip.x * gl_FragCoord.y + u_fb_flip.y, 0.0, 1.0);\n", em.ident(v.name))
			} else {
				fmt.Fprintf(&em.buf, "  _in.%s = vec4(0.0);\n", em.ident(v.name))
			}
			continue
		}
		fmt.Fprintf(&em.buf, "  _in.%s = _v_loc%d;\n", em.ident(v.name), v.location)
	}
	em.buf.WriteString("  _ambi_frag_color = _ambi_entry_")
	em.buf.WriteString(sa.fsEntry.name)
	em.buf.WriteString("(_in);\n}\n")
}

func (em *emitter) emitBlockBody(blk *blockStmt, indent int) {
	if blk == nil {
		return
	}
	for _, s := range blk.stmts {
		em.emitStmt(s, indent)
	}
}

func (em *emitter) emitIndent(indent int) {
	for range indent {
		em.buf.WriteString("  ")
	}
}

func (em *emitter) emitStmt(s stmt, indent int) {
	switch st := s.(type) {
	case *varStmt:
		em.emitIndent(indent)
		em.emitVarStmtInline(st)
		em.buf.WriteString(";\n")
	case *assignStmt:
		em.emitIndent(indent)
		em.emitAssignInline(st)
		em.buf.WriteString(";\n")
	case *ifStmt:
		em.emitIfStmt(st, indent)
	case *forStmt:
		em.emitForStmt(st, indent)
	case *returnStmt:
		em.emitIndent(indent)
		if st.value == nil {
			em.buf.WriteString("return;\n")
			return
		}
		em.buf.WriteString("return ")
		em.buf.WriteString(em.emitExpr(st.value, 0))
		em.buf.WriteString(";\n")
	case *breakStmt:
		em.emitIndent(indent)
		em.buf.WriteString("break;\n")
	}
}

func (em *emitter) emitVarStmtInline(st *varStmt) {
	vt := em.cm.varTypes[st]
	em.buf.WriteString(em.glslVarDecl(vt, em.ident(st.name)))
	em.buf.WriteString(" = ")
	if st.init != nil {
		em.buf.WriteString(em.emitExpr(st.init, 0))
		return
	}
	em.buf.WriteString(em.zeroValueExpr(vt))
}

func (em *emitter) emitAssignInline(st *assignStmt) {
	em.buf.WriteString(em.emitExpr(st.lhs, 0))
	em.buf.WriteByte(' ')
	em.buf.WriteString(st.op)
	em.buf.WriteByte(' ')
	em.buf.WriteString(em.emitExpr(st.rhs, 0))
}

func (em *emitter) emitIfStmt(st *ifStmt, indent int) {
	em.emitIndent(indent)
	em.emitIfStmtNoIndent(st, indent)
}

func (em *emitter) emitIfStmtNoIndent(st *ifStmt, indent int) {
	em.buf.WriteString("if (")
	em.buf.WriteString(em.emitExpr(st.cond, 0))
	em.buf.WriteString(") {\n")
	em.emitBlockBody(st.then, indent+1)
	em.emitIndent(indent)
	em.buf.WriteByte('}')
	if st.els == nil {
		em.buf.WriteByte('\n')
		return
	}
	if elsIf, ok := st.els.(*ifStmt); ok {
		em.buf.WriteString(" else ")
		em.emitIfStmtNoIndent(elsIf, indent)
		return
	}
	elsBlk, ok := st.els.(*blockStmt)
	if !ok {
		return
	}
	em.buf.WriteString(" else {\n")
	em.emitBlockBody(elsBlk, indent+1)
	em.emitIndent(indent)
	em.buf.WriteString("}\n")
}

func (em *emitter) emitForStmt(st *forStmt, indent int) {
	em.emitIndent(indent)
	em.buf.WriteString("for (")
	if vs, ok := st.init.(*varStmt); ok {
		em.emitVarStmtInline(vs)
	} else if as, ok := st.init.(*assignStmt); ok {
		em.emitAssignInline(as)
	}
	em.buf.WriteString("; ")
	if st.cond != nil {
		em.buf.WriteString(em.emitExpr(st.cond, 0))
	}
	em.buf.WriteString("; ")
	if as, ok := st.post.(*assignStmt); ok {
		em.emitAssignInline(as)
	}
	em.buf.WriteString(") {\n")
	em.emitBlockBody(st.body, indent+1)
	em.emitIndent(indent)
	em.buf.WriteString("}\n")
}

func (em *emitter) emitExpr(e expr, parentPrec int) string {
	switch ex := e.(type) {
	case *identExpr:
		return em.ident(ex.name)
	case *numberExpr:
		return em.emitNumber(ex)
	case *boolExpr:
		if ex.val {
			return "true"
		}
		return "false"
	case *unaryExpr:
		s := ex.op + em.emitExpr(ex.x, 9)
		if parentPrec >= 8 {
			return "(" + s + ")"
		}
		return s
	case *binaryExpr:
		return em.emitBinary(ex, parentPrec)
	case *memberExpr:
		if em.cm.swizzles[ex] {
			return em.emitExpr(ex.base, 9) + "." + ex.member
		}
		return em.emitExpr(ex.base, 9) + "." + em.ident(ex.member)
	case *indexExpr:
		return em.emitIndex(ex)
	case *callExpr:
		return em.emitCall(ex)
	default:
		return ""
	}
}

func (em *emitter) emitNumber(ne *numberExpr) string {
	k := em.cm.numKinds[ne]
	raw := ne.raw
	switch k {
	case numU32:
		trimmed := trimSingleSuffix(raw, 'u', 'U')
		v, err := parseUintExplicitBase(trimmed, ne.isHex, 32)
		if err != nil {
			em.err = newWGSLError(ne.pos, "invalid uint literal %q: %v", raw, err)
			return "0u"
		}
		if ne.isHex {
			return fmt.Sprintf("0x%xu", v)
		}
		return fmt.Sprintf("%du", v)
	case numI32, numAbstractInt:
		trimmed := trimSingleSuffix(raw, 'i', 'I')
		v, err := parseIntExplicitBase(trimmed, ne.isHex)
		if err != nil {
			em.err = newWGSLError(ne.pos, "invalid int literal %q: %v", raw, err)
			return "0"
		}
		return strconv.FormatInt(v, 10)
	case numF32, numAbstractFloat:
		if ne.isHex && !ne.isHexFloat {
			v, err := parseUintExplicitBase(raw, true, 64)
			if err != nil {
				em.err = newWGSLError(ne.pos, "invalid hex integer float literal %q: %v", raw, err)
				return "0.0"
			}
			return ensureFloatSyntax(strconv.FormatFloat(float64(v), 'g', -1, 64))
		}
		trimmed := trimSingleSuffix(raw, 'f', 'F')
		if ne.isHexFloat {
			v, err := strconv.ParseFloat(trimmed, 64)
			if err != nil {
				em.err = newWGSLError(ne.pos, "invalid hex float literal %q: %v", raw, err)
				return "0.0"
			}
			out := strconv.FormatFloat(v, 'e', -1, 64)
			return ensureFloatSyntax(out)
		}
		return ensureFloatSyntax(trimmed)
	default:
		return ensureFloatSyntax(raw)
	}
}

func parseUintExplicitBase(s string, isHex bool, bitSize int) (uint64, error) {
	if isHex {
		return strconv.ParseUint(s[2:], 16, bitSize)
	}
	return strconv.ParseUint(s, 10, bitSize)
}

func parseIntExplicitBase(s string, isHex bool) (int64, error) {
	if isHex {
		return strconv.ParseInt(s[2:], 16, 64)
	}
	return strconv.ParseInt(s, 10, 64)
}

func trimSingleSuffix(s string, lower, upper byte) string {
	if len(s) > 0 && (s[len(s)-1] == lower || s[len(s)-1] == upper) {
		return s[:len(s)-1]
	}
	return s
}

func ensureFloatSyntax(s string) string {
	if !strings.ContainsAny(s, ".eE") {
		return s + ".0"
	}
	return s
}

func (em *emitter) emitBinary(ex *binaryExpr, parentPrec int) string {
	lt := em.cm.exprTypes[ex.left]
	rt := em.cm.exprTypes[ex.right]
	if isVectorComparison(ex.op, lt, rt) {
		fnName := vecCmpFunc(ex.op)
		return fmt.Sprintf("%s(%s, %s)", fnName, em.emitExpr(ex.left, 0), em.emitExpr(ex.right, 0))
	}
	prec := glslBinaryPrec(ex.op)
	left := em.emitExpr(ex.left, prec)
	// Wrap right side with prec+1 to preserve left-to-right grouping for - and /.
	right := em.emitExpr(ex.right, prec+1)
	s := left + " " + ex.op + " " + right
	if prec < parentPrec {
		return "(" + s + ")"
	}
	return s
}

func isVectorComparison(op string, lt, rt *wgslType) bool {
	if lt == nil || rt == nil || lt.kind != tyVec || rt.kind != tyVec {
		return false
	}
	switch op {
	case "<", "<=", ">", ">=", "==", "!=":
		return true
	default:
		return false
	}
}

func vecCmpFunc(op string) string {
	switch op {
	case "<":
		return "lessThan"
	case "<=":
		return "lessThanEqual"
	case ">":
		return "greaterThan"
	case ">=":
		return "greaterThanEqual"
	case "==":
		return "equal"
	default:
		return "notEqual"
	}
}

func glslBinaryPrec(op string) int {
	switch op {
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
		return 0
	}
}

func (em *emitter) emitIndex(ex *indexExpr) string {
	arrType := em.cm.exprTypes[ex.base]
	idxType := em.cm.exprTypes[ex.index]
	base := em.emitExpr(ex.base, 9)
	idx := em.emitExpr(ex.index, 0)
	maxIdx := arrType.arrayLen - 1
	if idxType != nil && idxType.kind == tyU32 {
		return fmt.Sprintf("%s[min(%s, uint(%d))]", base, idx, maxIdx)
	}
	return fmt.Sprintf("%s[clamp(%s, 0, %d)]", base, idx, maxIdx)
}

func (em *emitter) emitCall(ex *callExpr) string {
	switch em.cm.callKinds[ex] {
	case callBitcast:
		return em.emitBitcast(ex)
	case callTypeCtor:
		return em.emitTypeCtor(ex)
	case callBuiltin:
		return em.emitBuiltinCall(ex)
	default:
		return em.emitCallWithName(em.ident(ex.name), ex.args)
	}
}

func (em *emitter) emitBitcast(ex *callExpr) string {
	pair := em.cm.bitcastPairs[ex]
	arg := em.emitExpr(ex.args[0], 0)
	switch pair {
	case [2]typeKind{tyF32, tyU32}:
		return "floatBitsToUint(" + arg + ")"
	case [2]typeKind{tyU32, tyF32}:
		return "uintBitsToFloat(" + arg + ")"
	case [2]typeKind{tyF32, tyI32}:
		return "floatBitsToInt(" + arg + ")"
	case [2]typeKind{tyI32, tyF32}:
		return "intBitsToFloat(" + arg + ")"
	case [2]typeKind{tyI32, tyU32}:
		return "uint(" + arg + ")"
	case [2]typeKind{tyU32, tyI32}:
		return "int(" + arg + ")"
	default:
		return arg
	}
}

func (em *emitter) emitTypeCtor(ex *callExpr) string {
	if inner, ok := em.cm.texDimsUnwrap[ex]; ok {
		return fmt.Sprintf("vec2(textureSize(u_%s, 0))", identName(inner.args[0]))
	}
	t := em.cm.exprTypes[ex]
	if len(ex.args) == 0 {
		return em.zeroValueExpr(t)
	}
	return em.emitCallWithName(glslTypeName(t), ex.args)
}

func (em *emitter) emitBuiltinCall(ex *callExpr) string {
	switch ex.name {
	case "textureSampleLevel":
		tex := "u_" + identName(ex.args[0])
		uv := em.emitExpr(ex.args[2], 0)
		lod := em.emitExpr(ex.args[3], 0)
		return fmt.Sprintf("textureLod(%s, %s, %s)", tex, uv, lod)
	case "textureLoad":
		tex := "u_" + identName(ex.args[0])
		coord := em.emitExpr(ex.args[1], 0)
		ct := em.cm.exprTypes[ex.args[1]]
		if ct == nil || ct.kind != tyVec || ct.vecLen != 2 || ct.elem.kind != tyI32 {
			coord = "ivec2(" + coord + ")"
		}
		return fmt.Sprintf("texelFetch(%s, clamp(%s, ivec2(0), textureSize(%s, 0) - ivec2(1)), 0)", tex, coord, tex)
	case "textureDimensions":
		tex := "u_" + identName(ex.args[0])
		return fmt.Sprintf("uvec2(textureSize(%s, 0))", tex)
	default:
		return em.emitCallWithName(ex.name, ex.args)
	}
}

func (em *emitter) emitCallWithName(name string, args []expr) string {
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('(')
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(em.emitExpr(a, 0))
	}
	b.WriteByte(')')
	return b.String()
}

func (em *emitter) zeroValueExpr(t *wgslType) string {
	switch t.kind {
	case tyF32, tyAbstractFloat:
		return "0.0"
	case tyI32, tyAbstractInt:
		return "0"
	case tyU32:
		return "0u"
	case tyBool:
		return "false"
	case tyVec:
		return glslTypeName(t) + "(" + em.zeroValueExpr(t.elem) + ")"
	case tyArray:
		parts := make([]string, t.arrayLen)
		z := em.zeroValueExpr(t.elem)
		for i := range parts {
			parts[i] = z
		}
		return glslTypeName(t) + "(" + strings.Join(parts, ", ") + ")"
	case tyStruct:
		parts := make([]string, len(t.structDecl.fields))
		for i, f := range t.structDecl.fields {
			ft, err := resolveStructFieldType(em.cm, f)
			if err != nil {
				em.err = err
				return ""
			}
			parts[i] = em.zeroValueExpr(ft)
		}
		return em.ident(t.structDecl.name) + "(" + strings.Join(parts, ", ") + ")"
	default:
		return "0"
	}
}

func (em *emitter) glslVarDecl(t *wgslType, name string) string {
	if t.kind == tyArray {
		return fmt.Sprintf("%s %s[%d]", glslTypeName(t.elem), name, t.arrayLen)
	}
	return glslTypeName(t) + " " + name
}

func glslTypeName(t *wgslType) string {
	if t == nil {
		return "void"
	}
	switch t.kind {
	case tyVoid:
		return "void"
	case tyF32, tyAbstractFloat:
		return "float"
	case tyI32, tyAbstractInt:
		return "int"
	case tyU32:
		return "uint"
	case tyBool:
		return "bool"
	case tyVec:
		return glslVecPrefix(t.elem.kind) + strconv.Itoa(t.vecLen)
	case tyArray:
		return fmt.Sprintf("%s[%d]", glslTypeName(t.elem), t.arrayLen)
	case tyStruct:
		mapped, _ := safeIdent(t.structDecl.name)
		return mapped
	default:
		return "void"
	}
}

func glslVecPrefix(k typeKind) string {
	switch k {
	case tyI32, tyAbstractInt:
		return "ivec"
	case tyU32:
		return "uvec"
	case tyBool:
		return "bvec"
	default:
		return "vec"
	}
}

func (em *emitter) ident(name string) string {
	mapped, err := safeIdent(name)
	if err != nil {
		em.err = err
		return name
	}
	return mapped
}
