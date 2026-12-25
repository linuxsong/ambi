package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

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
		if em.cm.structRoles[s] == roleUniform {
			continue
		}
		em.buf.WriteString("struct ")
		em.buf.WriteString(em.structGLSLName(s))
		em.buf.WriteString(" {\n")
		for _, f := range s.fields {
			ft := em.cm.fieldTypes[s][f.name]
			em.buf.WriteString("  ")
			em.buf.WriteString(em.glslVarDecl(ft, em.cm.res.fieldGLSL[s][f.name]))
			em.buf.WriteString(";\n")
		}
		em.buf.WriteString("};\n\n")
	}
}

func (em *emitter) writeUniforms(reach *stageReach, needFBFlip bool) {
	if needFBFlip {
		em.buf.WriteString("uniform vec2 u_fb_flip;\n")
	}
	globals := make([]*globalVarDecl, 0, len(reach.globals))
	for g := range reach.globals {
		globals = append(globals, g)
	}
	slices.SortFunc(globals, func(a, b *globalVarDecl) int {
		return strings.Compare(a.name, b.name)
	})
	for _, g := range globals {
		gt := em.cm.globalTypes[g]
		switch gt.kind {
		case tyStruct:
			em.writeUniformBlock(g, gt.structDecl)
		case tyTexture2D:
			em.buf.WriteString("uniform highp sampler2D ")
			em.buf.WriteString(em.cm.res.texUniformNames[g])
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
	blockName := em.cm.res.uniformBlockNames[g]
	if blockName == "" {
		em.err = newWGSLError(g.pos, "missing uniform block name for %q", g.name)
		return
	}
	em.buf.WriteString("layout(std140) uniform ")
	em.buf.WriteString(blockName)
	em.buf.WriteString(" {\n")
	for _, f := range sd.fields {
		ft := em.cm.fieldTypes[sd][f.name]
		em.buf.WriteString("  ")
		em.buf.WriteString(em.glslVarDecl(ft, em.cm.res.fieldGLSL[sd][f.name]))
		em.buf.WriteString(";\n")
	}
	em.buf.WriteString("} ")
	em.buf.WriteString(em.cm.res.globals[g.name].glslName)
	em.buf.WriteString(";\n")
}

func (em *emitter) writeReachableConsts(reach *stageReach) {
	if len(reach.consts) == 0 {
		return
	}
	for _, c := range reach.consts {
		ct := em.cm.constTypes[c]
		em.buf.WriteString("const ")
		em.buf.WriteString(em.glslTypeName(ct))
		em.buf.WriteByte(' ')
		em.buf.WriteString(em.cm.res.consts[c.name].glslName)
		em.buf.WriteString(" = ")
		em.buf.WriteString(em.emitExpr(c.value, 0))
		em.buf.WriteString(";\n")
	}
	em.buf.WriteByte('\n')
}

func (em *emitter) writeVertexIO(sa *stageAnalysis) {
	for i, loc := range sa.vsInLocations {
		pt := sa.vsInParamSyms[i].typ
		fmt.Fprintf(&em.buf, "layout(location = %d) in %s %s;\n", loc, em.glslTypeName(pt), sa.attrGLSL[loc])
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
		fmt.Fprintf(&em.buf, "out %s %s;\n", em.glslTypeName(v.fieldType), sa.varyingGLSL[v.location])
	}
	em.buf.WriteByte('\n')
}

func (em *emitter) writeFragmentIO(sa *stageAnalysis) {
	sorted := sortedVaryings(sa.varyingFields)
	for i := range sorted {
		v := &sorted[i]
		if v.isPos {
			continue
		}
		if v.isFlat {
			em.buf.WriteString("flat ")
		}
		fmt.Fprintf(&em.buf, "in %s %s;\n", em.glslTypeName(v.fieldType), sa.varyingGLSL[v.location])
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
	name := em.cm.res.funcs[fn.name].glslName
	if fn.stage != stageNone {
		name = em.cm.res.entryWrapperNames[fn]
	}
	rt := em.cm.funcRet[fn]
	em.buf.WriteString(em.glslTypeName(rt))
	em.buf.WriteByte(' ')
	em.buf.WriteString(name)
	em.buf.WriteByte('(')
	psyms := em.cm.res.paramSyms[fn]
	for i, sym := range psyms {
		if i > 0 {
			em.buf.WriteString(", ")
		}
		em.buf.WriteString(em.glslVarDecl(sym.typ, sym.glslName))
	}
	em.buf.WriteString(") {\n")
	em.emitBlockBody(fn.body, 1)
	em.buf.WriteString("}\n\n")
}

func (em *emitter) writeVertexMain(sa *stageAnalysis) {
	retType := em.cm.funcRet[sa.vsEntry]
	em.buf.WriteString("void main() {\n  ")
	em.buf.WriteString(em.glslTypeName(retType))
	em.buf.WriteString(" _out = ")
	em.buf.WriteString(em.cm.res.entryWrapperNames[sa.vsEntry])
	em.buf.WriteByte('(')
	locByParam := make(map[*symbol]int, len(sa.vsInParamSyms))
	for i, sym := range sa.vsInParamSyms {
		locByParam[sym] = sa.vsInLocations[i]
	}
	for i, sym := range em.cm.res.paramSyms[sa.vsEntry] {
		if i > 0 {
			em.buf.WriteString(", ")
		}
		if sym == sa.vsVertexIndex {
			em.buf.WriteString("uint(gl_VertexID)")
		} else {
			loc, ok := locByParam[sym]
			if !ok {
				em.err = newWGSLError(sa.vsEntry.pos, "missing @location mapping for vertex parameter %q", sym.name)
				return
			}
			em.buf.WriteString(sa.attrGLSL[loc])
		}
	}
	em.buf.WriteString(");\n")
	outStruct := retType.structDecl
	var posName string
	sorted := sortedVaryings(sa.varyingFields)
	for i := range sorted {
		v := &sorted[i]
		fname := em.cm.res.fieldGLSL[outStruct][v.name]
		if v.isPos {
			posName = fname
			continue
		}
		fmt.Fprintf(&em.buf, "  %s = _out.%s;\n", sa.varyingGLSL[v.location], fname)
	}
	fmt.Fprintf(&em.buf, "  gl_Position = _out.%s;\n", posName)
	em.buf.WriteString("  gl_Position.y *= -u_fb_flip.x; // Canvas: (-1.0, fbH); FBO: (1.0, 0.0)\n")
	em.buf.WriteString("  gl_Position.z = gl_Position.z * 2.0 - gl_Position.w;\n")
	em.buf.WriteString("}\n")
}

func (em *emitter) writeFragmentMain(sa *stageAnalysis) {
	inType := em.cm.funcParams[sa.fsEntry][0]
	inStruct := inType.structDecl
	em.buf.WriteString("void main() {\n  ")
	em.buf.WriteString(em.glslTypeName(inType))
	em.buf.WriteString(" _in;\n")
	sorted := sortedVaryings(sa.varyingFields)
	for i := range sorted {
		v := &sorted[i]
		fname := em.cm.res.fieldGLSL[inStruct][v.name]
		if v.isPos {
			if sa.usesFragCoord {
				fmt.Fprintf(&em.buf, "  _in.%s = vec4(gl_FragCoord.x, u_fb_flip.x * gl_FragCoord.y + u_fb_flip.y, 0.0, 1.0);\n", fname)
			} else {
				fmt.Fprintf(&em.buf, "  _in.%s = vec4(0.0);\n", fname)
			}
			continue
		}
		fmt.Fprintf(&em.buf, "  _in.%s = %s;\n", fname, sa.varyingGLSL[v.location])
	}
	em.buf.WriteString("  _ambi_frag_color = ")
	em.buf.WriteString(em.cm.res.entryWrapperNames[sa.fsEntry])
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
		em.emitIndent(indent)
		em.emitIfStmtNoIndent(st, indent)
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
	em.buf.WriteString(em.glslVarDecl(vt, em.cm.res.varSyms[st].glslName))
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
		return em.cm.res.identSyms[ex].glslName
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
		sd := em.cm.exprTypes[ex.base].structDecl
		return em.emitExpr(ex.base, 9) + "." + em.cm.res.fieldGLSL[sd][ex.member]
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
		if v, ok := em.cm.intValues[ne]; ok {
			return strconv.FormatInt(v, 10)
		}
		trimmed := trimSingleSuffix(raw, 'i', 'I')
		v, err := parseIntExplicitBase(trimmed, ne.isHex)
		if err != nil {
			em.err = newWGSLError(ne.pos, "invalid int literal %q: %v", raw, err)
			return "0"
		}
		return strconv.FormatInt(v, 10)
	case numF32, numAbstractFloat:
		trimmed := trimSingleSuffix(raw, 'f', 'F')
		if ne.isHexFloat {
			v, err := strconv.ParseFloat(trimmed, 64)
			if err != nil {
				em.err = newWGSLError(ne.pos, "invalid hex float literal %q: %v", raw, err)
				return "0.0"
			}
			return ensureFloatSyntax(strconv.FormatFloat(v, 'e', -1, 64))
		}
		return ensureFloatSyntax(trimmed)
	default:
		return ensureFloatSyntax(raw)
	}
}

func trimSingleSuffix(s string, lower, upper byte) string {
	if len(s) > 0 && (s[len(s)-1] == lower || s[len(s)-1] == upper) {
		return s[:len(s)-1]
	}
	return s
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
		return fmt.Sprintf("%s(%s, %s)", vecCmpFunc(ex.op), em.emitExpr(ex.left, 0), em.emitExpr(ex.right, 0))
	}
	prec := glslBinaryPrec(ex.op)
	left := em.emitExpr(ex.left, prec)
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
	sym := em.cm.res.callSyms[ex]
	switch sym.kind {
	case symBitcast:
		return em.emitBitcast(ex)
	case symTypeCtor:
		return em.emitTypeCtor(ex)
	case symBuiltin:
		return em.emitBuiltinCall(ex, sym)
	default:
		return em.emitCallWithName(sym.glslName, ex.args)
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
		return "(" + arg + ")"
	}
}

func (em *emitter) emitTypeCtor(ex *callExpr) string {
	if inner, ok := em.cm.texDimsUnwrap[ex]; ok {
		tex := em.texUniformName(inner.args[0])
		return fmt.Sprintf("vec2(textureSize(%s, 0))", tex)
	}
	t := em.cm.exprTypes[ex]
	if len(ex.args) == 0 {
		return em.zeroValueExpr(t)
	}
	return em.emitCallWithName(em.glslTypeName(t), ex.args)
}

func (em *emitter) emitBuiltinCall(ex *callExpr, sym *symbol) string {
	switch sym.name {
	case "textureSampleLevel":
		tex := em.texUniformName(ex.args[0])
		return fmt.Sprintf("textureLod(%s, %s, %s)", tex, em.emitExpr(ex.args[2], 0), em.emitExpr(ex.args[3], 0))
	case "textureLoad":
		tex := em.texUniformName(ex.args[0])
		coord := em.emitExpr(ex.args[1], 0)
		ct := em.cm.exprTypes[ex.args[1]]
		if ct == nil || ct.kind != tyVec || ct.vecLen != 2 || ct.elem.kind != tyI32 {
			coord = "ivec2(" + coord + ")"
		}
		return fmt.Sprintf("texelFetch(%s, clamp(%s, ivec2(0), textureSize(%s, 0) - ivec2(1)), 0)", tex, coord, tex)
	case "textureDimensions":
		return fmt.Sprintf("uvec2(textureSize(%s, 0))", em.texUniformName(ex.args[0]))
	default:
		return em.emitCallWithName(sym.glslName, ex.args)
	}
}

func (em *emitter) texUniformName(arg expr) string {
	id, ok := arg.(*identExpr)
	if !ok {
		em.err = newWGSLError(arg.exprPos(), "texture argument must be a global texture identifier")
		return ""
	}
	sym := em.cm.res.identSyms[id]
	if sym == nil || sym.kind != symGlobal {
		em.err = newWGSLError(id.pos, "texture %q is not a resolved global", id.name)
		return ""
	}
	name, ok := em.cm.res.texUniformNames[sym.globalD]
	if !ok {
		em.err = newWGSLError(id.pos, "missing GLSL sampler uniform name for %q", id.name)
		return ""
	}
	return name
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
		return em.glslTypeName(t) + "(" + em.zeroValueExpr(t.elem) + ")"
	case tyArray:
		parts := make([]string, t.arrayLen)
		z := em.zeroValueExpr(t.elem)
		for i := range parts {
			parts[i] = z
		}
		return em.glslTypeName(t) + "(" + strings.Join(parts, ", ") + ")"
	case tyStruct:
		sd := t.structDecl
		parts := make([]string, len(sd.fields))
		for i, f := range sd.fields {
			parts[i] = em.zeroValueExpr(em.cm.fieldTypes[sd][f.name])
		}
		return em.structGLSLName(sd) + "(" + strings.Join(parts, ", ") + ")"
	default:
		em.err = newWGSLError(sourcePos{}, "cannot zero-initialize type %s", t)
		return ""
	}
}

func (em *emitter) glslVarDecl(t *wgslType, name string) string {
	if t.kind == tyArray {
		return fmt.Sprintf("%s %s[%d]", em.glslTypeName(t.elem), name, t.arrayLen)
	}
	return em.glslTypeName(t) + " " + name
}

func (em *emitter) structGLSLName(sd *structDecl) string {
	sym, ok := em.cm.res.structs[sd.name]
	if !ok {
		em.err = newWGSLError(sd.pos, "missing resolved symbol for struct %q", sd.name)
		return ""
	}
	return sym.glslName
}

func (em *emitter) glslTypeName(t *wgslType) string {
	if t == nil {
		em.err = newWGSLError(sourcePos{}, "cannot emit nil type")
		return ""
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
		return fmt.Sprintf("%s[%d]", em.glslTypeName(t.elem), t.arrayLen)
	case tyStruct:
		return em.structGLSLName(t.structDecl)
	default:
		em.err = newWGSLError(sourcePos{}, "cannot emit non-value type %s", t)
		return ""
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
