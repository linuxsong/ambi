package main

import (
	"maps"
	"slices"
)

type stageReach struct {
	entry       *funcDecl
	funcs       []*funcDecl
	funcSet     map[*funcDecl]bool
	structs     []*structDecl
	consts      []*constDecl
	globals     map[*globalVarDecl]bool
	texSamplers map[*globalVarDecl]*globalVarDecl
}

type ioFieldAttr struct {
	name      string
	field     structField
	isPos     bool
	hasLoc    bool
	location  int
	isFlat    bool
	fieldType *wgslType
}

type stageAnalysis struct {
	vsEntry        *funcDecl
	fsEntry        *funcDecl
	vsReach        *stageReach
	fsReach        *stageReach
	vsInParams     []funcParam
	vsInParamSyms  []*symbol
	vsInLocations  []int
	vsVertexIndex  *symbol
	varyingFields  []ioFieldAttr
	usesFragCoord  bool
	usedInFragment map[int]bool
	attrGLSL       map[int]string
	varyingGLSL    map[int]string
}

type varTaint struct {
	whole  bool
	fields map[string]bool
}

func (vt varTaint) any() bool {
	return vt.whole || len(vt.fields) > 0
}

func (vt varTaint) field(name string) bool {
	return vt.whole || vt.fields[name]
}

func addTaintField(vt *varTaint, name string) {
	if vt.whole {
		return
	}
	if vt.fields == nil {
		vt.fields = make(map[string]bool)
	}
	vt.fields[name] = true
}

func mergeVarTaint(vt *varTaint, other varTaint) {
	if other.whole {
		vt.whole = true
	}
	for k, v := range other.fields {
		if v {
			addTaintField(vt, k)
		}
	}
}

func (vt varTaint) clone() varTaint {
	c := varTaint{whole: vt.whole}
	if len(vt.fields) > 0 {
		c.fields = maps.Clone(vt.fields)
	}
	return c
}

// taintEnv uses a flat map keyed by unique resolved *symbol pointers. Because
// nested shadowing is forbidden, every parameter and local holds a distinct
// key, guaranteeing monotonic lattice convergence with zero scope stacks.
type taintEnv struct {
	vars      map[*symbol]varTaint
	ctrlTaint bool
	retTaint  varTaint
}

func newTaintEnv() *taintEnv {
	return &taintEnv{vars: make(map[*symbol]varTaint)}
}

func (e *taintEnv) clone() *taintEnv {
	vars := make(map[*symbol]varTaint, len(e.vars))
	for k, v := range e.vars {
		vars[k] = v.clone()
	}
	return &taintEnv{
		vars:      vars,
		ctrlTaint: e.ctrlTaint,
		retTaint:  e.retTaint.clone(),
	}
}

func (e *taintEnv) mergeFrom(other *taintEnv) {
	if other.ctrlTaint {
		e.ctrlTaint = true
	}
	mergeVarTaint(&e.retTaint, other.retTaint)
	for k, ov := range other.vars {
		cur := e.vars[k]
		mergeVarTaint(&cur, ov)
		e.vars[k] = cur
	}
}

type taintFlowResult struct {
	taintedReturn bool
	taintedBreak  bool
}

type taintAnalyzer struct {
	cm            *checkedModule
	helperSummary map[*funcDecl][]bool
}

func newTaintAnalyzer(cm *checkedModule) *taintAnalyzer {
	ta := &taintAnalyzer{
		cm:            cm,
		helperSummary: make(map[*funcDecl][]bool),
	}
	changed := true
	for changed {
		changed = false
		for _, fn := range cm.mod.funcs {
			if fn.stage != stageNone {
				continue
			}
			prev := ta.helperSummary[fn]
			psyms := cm.res.paramSyms[fn]
			cur := make([]bool, len(psyms))
			for i, sym := range psyms {
				ret := ta.runFunc(fn, sym)
				cur[i] = ret.any()
			}
			if prev == nil || !slices.Equal(prev, cur) {
				ta.helperSummary[fn] = cur
				changed = true
			}
		}
	}
	return ta
}

func (ta *taintAnalyzer) runFunc(fn *funcDecl, seed *symbol) varTaint {
	env := newTaintEnv()
	for _, sym := range ta.cm.res.paramSyms[fn] {
		env.vars[sym] = varTaint{whole: sym == seed}
	}
	ta.walkBlock(fn.body, env)
	return env.retTaint
}

func (ta *taintAnalyzer) walkBlock(blk *blockStmt, env *taintEnv) taintFlowResult {
	var flow taintFlowResult
	if blk == nil {
		return flow
	}
	for _, s := range blk.stmts {
		sf := ta.walkStmt(s, env)
		flow.taintedReturn = flow.taintedReturn || sf.taintedReturn
		flow.taintedBreak = flow.taintedBreak || sf.taintedBreak
		if sf.taintedReturn || sf.taintedBreak {
			env.ctrlTaint = true
		}
	}
	return flow
}

func (ta *taintAnalyzer) walkStmt(s stmt, env *taintEnv) taintFlowResult {
	switch st := s.(type) {
	case *varStmt:
		ta.walkVarStmt(st, env)
	case *assignStmt:
		ta.walkAssignStmt(st, env)
	case *ifStmt:
		return ta.walkIfStmt(st, env)
	case *forStmt:
		return ta.walkForStmt(st, env)
	case *returnStmt:
		ta.walkReturnStmt(st, env)
		return taintFlowResult{taintedReturn: env.ctrlTaint}
	case *breakStmt:
		return taintFlowResult{taintedBreak: env.ctrlTaint}
	}
	return taintFlowResult{}
}

func (ta *taintAnalyzer) walkVarStmt(st *varStmt, env *taintEnv) {
	sym := ta.cm.res.varSyms[st]
	var vt varTaint
	if st.init != nil {
		vt = ta.evalExprTaint(st.init, env)
	}
	if env.ctrlTaint {
		vt.whole = true
	}
	cur := env.vars[sym]
	mergeVarTaint(&cur, vt)
	env.vars[sym] = cur
}

func (ta *taintAnalyzer) walkAssignStmt(st *assignStmt, env *taintEnv) {
	rhs := ta.evalExprTaint(st.rhs, env)
	if env.ctrlTaint || ta.exprHasTaintedIndex(st.lhs, env) {
		rhs.whole = true
	}
	switch lhs := st.lhs.(type) {
	case *identExpr:
		sym := ta.cm.res.identSyms[lhs]
		cur := env.vars[sym]
		mergeVarTaint(&cur, rhs)
		env.vars[sym] = cur
	case *memberExpr:
		id, ok := lhs.base.(*identExpr)
		if !ok {
			return
		}
		sym := ta.cm.res.identSyms[id]
		cur := env.vars[sym]
		if ta.cm.swizzles[lhs] {
			mergeVarTaint(&cur, rhs)
		} else if rhs.any() {
			addTaintField(&cur, lhs.member)
		}
		env.vars[sym] = cur
	case *indexExpr:
		id, ok := lhs.base.(*identExpr)
		if !ok || !rhs.any() {
			return
		}
		sym := ta.cm.res.identSyms[id]
		cur := env.vars[sym]
		cur.whole = true
		env.vars[sym] = cur
	}
}

func (ta *taintAnalyzer) exprHasTaintedIndex(e expr, env *taintEnv) bool {
	if idx, ok := e.(*indexExpr); ok {
		return ta.evalExprTaint(idx.index, env).any()
	}
	return false
}

func (ta *taintAnalyzer) walkIfStmt(st *ifStmt, env *taintEnv) taintFlowResult {
	condTainted := ta.evalExprTaint(st.cond, env).any()
	savedCtrl := env.ctrlTaint

	thenEnv := env.clone()
	if condTainted {
		thenEnv.ctrlTaint = true
	}
	thenFlow := ta.walkBlock(st.then, thenEnv)

	elsEnv := env.clone()
	if condTainted {
		elsEnv.ctrlTaint = true
	}
	var elsFlow taintFlowResult
	if elsIf, ok := st.els.(*ifStmt); ok {
		elsFlow = ta.walkIfStmt(elsIf, elsEnv)
	} else if elsBlk, ok := st.els.(*blockStmt); ok {
		elsFlow = ta.walkBlock(elsBlk, elsEnv)
	}

	env.mergeFrom(thenEnv)
	env.mergeFrom(elsEnv)
	taintedRet := thenFlow.taintedReturn || elsFlow.taintedReturn
	taintedBrk := thenFlow.taintedBreak || elsFlow.taintedBreak
	env.ctrlTaint = savedCtrl || taintedRet || taintedBrk
	return taintFlowResult{taintedReturn: taintedRet, taintedBreak: taintedBrk}
}

func (ta *taintAnalyzer) walkForStmt(st *forStmt, env *taintEnv) taintFlowResult {
	if st.init != nil {
		ta.walkStmt(st.init, env)
	}
	iterCtrl := env.ctrlTaint
	exitCtrl := env.ctrlTaint
	var total taintFlowResult
	for {
		before := env.clone()
		prevIterCtrl := iterCtrl
		iterEnv := env.clone()
		iterEnv.ctrlTaint = iterCtrl
		if st.cond != nil && ta.evalExprTaint(st.cond, iterEnv).any() {
			iterCtrl = true
			exitCtrl = true
			iterEnv.ctrlTaint = true
		}
		bf := ta.walkBlock(st.body, iterEnv)
		if bf.taintedReturn {
			iterCtrl = true
			exitCtrl = true
			total.taintedReturn = true
		}
		if bf.taintedBreak {
			iterCtrl = true
			exitCtrl = true
		}
		if st.post != nil {
			iterEnv.ctrlTaint = iterCtrl
			ta.walkStmt(st.post, iterEnv)
		}
		env.mergeFrom(iterEnv)
		env.ctrlTaint = exitCtrl
		if prevIterCtrl == iterCtrl && !envChanged(before, env) {
			break
		}
	}
	return total
}

func envChanged(before, after *taintEnv) bool {
	if before.ctrlTaint != after.ctrlTaint || before.retTaint.whole != after.retTaint.whole {
		return true
	}
	if !maps.Equal(before.retTaint.fields, after.retTaint.fields) || len(before.vars) != len(after.vars) {
		return true
	}
	for k, av := range after.vars {
		bv := before.vars[k]
		if bv.whole != av.whole || !maps.Equal(bv.fields, av.fields) {
			return true
		}
	}
	return false
}

func (ta *taintAnalyzer) walkReturnStmt(st *returnStmt, env *taintEnv) {
	if st.value == nil {
		return
	}
	rv := ta.evalExprTaint(st.value, env)
	if env.ctrlTaint {
		env.retTaint.whole = true
	}
	mergeVarTaint(&env.retTaint, rv)
}

func (ta *taintAnalyzer) evalExprTaint(e expr, env *taintEnv) varTaint {
	switch ex := e.(type) {
	case *identExpr:
		sym := ta.cm.res.identSyms[ex]
		return env.vars[sym].clone()
	case *numberExpr, *boolExpr:
		return varTaint{}
	case *unaryExpr:
		return ta.evalExprTaint(ex.x, env)
	case *binaryExpr:
		if ta.evalExprTaint(ex.left, env).any() || ta.evalExprTaint(ex.right, env).any() {
			return varTaint{whole: true}
		}
		return varTaint{}
	case *memberExpr:
		base := ta.evalExprTaint(ex.base, env)
		if ta.cm.swizzles[ex] {
			return varTaint{whole: base.any()}
		}
		return varTaint{whole: base.field(ex.member)}
	case *indexExpr:
		if ta.evalExprTaint(ex.base, env).any() || ta.evalExprTaint(ex.index, env).any() {
			return varTaint{whole: true}
		}
		return varTaint{}
	case *callExpr:
		return ta.evalCallTaint(ex, env)
	default:
		return varTaint{}
	}
}

func (ta *taintAnalyzer) evalCallTaint(ex *callExpr, env *taintEnv) varTaint {
	sym := ta.cm.res.callSyms[ex]
	if sym != nil && sym.kind == symFunc {
		summary := ta.helperSummary[sym.funcD]
		for i, a := range ex.args {
			if i < len(summary) && summary[i] && ta.evalExprTaint(a, env).any() {
				return varTaint{whole: true}
			}
		}
		return varTaint{}
	}
	for _, a := range ex.args {
		if ta.evalExprTaint(a, env).any() {
			return varTaint{whole: true}
		}
	}
	return varTaint{}
}

func analyzePipeline(cm *checkedModule, ps pipelineSpec) (*stageAnalysis, error) {
	vsSym, ok := cm.res.funcs[ps.vertexEntry]
	if !ok || vsSym.funcD.stage != stageVertex {
		return nil, newWGSLError(sourcePos{}, "missing @vertex entry %q", ps.vertexEntry)
	}
	fsSym, ok := cm.res.funcs[ps.fragmentEntry]
	if !ok || fsSym.funcD.stage != stageFragment {
		return nil, newWGSLError(sourcePos{}, "missing @fragment entry %q", ps.fragmentEntry)
	}
	vsFn, fsFn := vsSym.funcD, fsSym.funcD
	vsReach, err := computeReachable(cm, vsFn)
	if err != nil {
		return nil, err
	}
	fsReach, err := computeReachable(cm, fsFn)
	if err != nil {
		return nil, err
	}
	if err := checkNoWholeUniformUse(cm, vsReach, fsReach); err != nil {
		return nil, err
	}
	viSym, inParams, inParamSyms, inLocs, err := parseVertexParams(cm, vsFn, ps)
	if err != nil {
		return nil, err
	}
	varyings, err := extractVaryings(cm, vsFn, fsFn)
	if err != nil {
		return nil, err
	}
	usesFragCoord, fsReadFields, err := checkFragmentInputs(cm, fsFn)
	if err != nil {
		return nil, err
	}
	ta := newTaintAnalyzer(cm)
	if err := checkFlatVertexIndexSafety(ta, vsFn, viSym, varyings); err != nil {
		return nil, err
	}
	usedInFrag := deriveUsedInFragment(ta, vsFn, inParamSyms, inLocs, varyings, fsReadFields)
	if err := validatePipelineResources(ps, vsReach, fsReach); err != nil {
		return nil, err
	}
	sa := &stageAnalysis{
		vsEntry:        vsFn,
		fsEntry:        fsFn,
		vsReach:        vsReach,
		fsReach:        fsReach,
		vsInParams:     inParams,
		vsInParamSyms:  inParamSyms,
		vsInLocations:  inLocs,
		vsVertexIndex:  viSym,
		varyingFields:  varyings,
		usesFragCoord:  usesFragCoord,
		usedInFragment: usedInFrag,
	}
	attrGLSL, varyingGLSL, err := resolveStageGLSLNames(cm.res, sa)
	if err != nil {
		return nil, err
	}
	sa.attrGLSL = attrGLSL
	sa.varyingGLSL = varyingGLSL
	return sa, nil
}

func checkNoWholeUniformUse(cm *checkedModule, vsReach, fsReach *stageReach) error {
	for _, reach := range []*stageReach{vsReach, fsReach} {
		for _, fn := range reach.funcs {
			var err error
			walkBlockWithParent(fn.body, func(parent any, e expr) bool {
				if err != nil {
					return false
				}
				id, ok := e.(*identExpr)
				if !ok {
					return true
				}
				sym := cm.res.identSyms[id]
				if sym == nil || sym.kind != symGlobal || sym.globalD.addrSpace != "uniform" {
					return true
				}
				if _, ok := parent.(*memberExpr); !ok {
					err = newWGSLError(id.pos, "uniform global %q cannot be used as a whole value", id.name)
					return false
				}
				return true
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func parseVertexParams(cm *checkedModule, vsFn *funcDecl, ps pipelineSpec) (*symbol, []funcParam, []*symbol, []int, error) {
	type indexedParam struct {
		loc   int
		param funcParam
		sym   *symbol
	}
	var viSym *symbol
	var collected []indexedParam
	seenLoc := make(map[int]bool)
	psyms := cm.res.paramSyms[vsFn]
	for i, p := range vsFn.params {
		sym := psyms[i]
		isVI, loc, hasLoc, err := parseVertexParamAttrs(cm, p)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if isVI {
			if viSym != nil {
				return nil, nil, nil, nil, newWGSLError(p.pos, "duplicate @builtin(vertex_index) parameter %q", p.name)
			}
			if sym.typ.kind != tyU32 {
				return nil, nil, nil, nil, newWGSLError(p.pos, "@builtin(vertex_index) param %q must be u32, got %s", p.name, sym.typ)
			}
			viSym = sym
			continue
		}
		if !hasLoc || seenLoc[loc] {
			return nil, nil, nil, nil, newWGSLError(p.pos, "vertex param %q requires unique @location", p.name)
		}
		seenLoc[loc] = true
		if sym.typ.kind != tyVec || sym.typ.vecLen != 4 || sym.typ.elem.kind != tyF32 {
			return nil, nil, nil, nil, newWGSLError(p.pos, "vertex @location(%d) param %q must be vec4<f32>", loc, p.name)
		}
		collected = append(collected, indexedParam{loc: loc, param: p, sym: sym})
	}
	if uint64(len(collected))*16 != ps.strideBytes {
		return nil, nil, nil, nil, newWGSLError(vsFn.pos, "pipeline %s:%s stride %d != %d vertex attributes * 16", ps.vertexEntry, ps.fragmentEntry, ps.strideBytes, len(collected))
	}
	slices.SortFunc(collected, func(a, b indexedParam) int {
		return a.loc - b.loc
	})
	params := make([]funcParam, len(collected))
	paramSyms := make([]*symbol, len(collected))
	locs := make([]int, len(collected))
	for i, item := range collected {
		if item.loc != i {
			return nil, nil, nil, nil, newWGSLError(item.param.pos, "vertex @location attributes must be contiguous 0..%d, got %d", len(collected)-1, item.loc)
		}
		params[i] = item.param
		paramSyms[i] = item.sym
		locs[i] = item.loc
	}
	return viSym, params, paramSyms, locs, nil
}

func parseVertexParamAttrs(cm *checkedModule, p funcParam) (isVI bool, loc int, hasLoc bool, err error) {
	for _, a := range p.attrs {
		switch a.name {
		case "builtin":
			if isVI {
				return false, 0, false, newWGSLError(a.pos, "duplicate @builtin attribute on vertex param %q", p.name)
			}
			if len(a.args) != 1 || identName(a.args[0]) != "vertex_index" {
				return false, 0, false, newWGSLError(a.pos, "unsupported vertex @builtin attribute")
			}
			isVI = true
		case "location":
			if hasLoc {
				return false, 0, false, newWGSLError(a.pos, "duplicate @location attribute on vertex param %q", p.name)
			}
			v, ok := evalAttrNonNegInt(cm, a)
			if !ok {
				return false, 0, false, newWGSLError(a.pos, "invalid @location attribute")
			}
			hasLoc, loc = true, v
		default:
			return false, 0, false, newWGSLError(a.pos, "unsupported vertex param attribute @%s", a.name)
		}
	}
	if isVI && hasLoc {
		return false, 0, false, newWGSLError(p.pos, "vertex param %q cannot combine @builtin and @location", p.name)
	}
	return isVI, loc, hasLoc, nil
}

func extractVaryings(cm *checkedModule, vsFn, fsFn *funcDecl) ([]ioFieldAttr, error) {
	retType := cm.funcRet[vsFn]
	if retType.kind != tyStruct {
		return nil, newWGSLError(vsFn.pos, "vertex entry %q must return a struct", vsFn.name)
	}
	if len(fsFn.params) != 1 {
		return nil, newWGSLError(fsFn.pos, "fragment entry %q must take exactly 1 struct parameter", fsFn.name)
	}
	fsInType := cm.funcParams[fsFn][0]
	if !retType.equals(fsInType) {
		return nil, newWGSLError(fsFn.pos, "fragment input %s does not match vertex output %s", fsInType, retType)
	}
	if err := validateFragmentReturn(cm, fsFn); err != nil {
		return nil, err
	}
	var out []ioFieldAttr
	posCount := 0
	seenLoc := make(map[int]bool)
	for _, f := range retType.structDecl.fields {
		info := ioFieldAttr{name: f.name, field: f, fieldType: cm.fieldTypes[retType.structDecl][f.name]}
		for _, a := range f.attrs {
			switch a.name {
			case "builtin":
				info.isPos = true
			case "location":
				v, ok := evalAttrNonNegInt(cm, a)
				if !ok {
					return nil, newWGSLError(a.pos, "invalid @location attribute on %s", f.name)
				}
				info.hasLoc, info.location = true, v
			case "interpolate":
				info.isFlat = true
			}
		}
		if info.isPos {
			posCount++
		} else if !info.hasLoc || seenLoc[info.location] {
			return nil, newWGSLError(f.pos, "varying field %q requires a unique non-negative @location", f.name)
		} else {
			seenLoc[info.location] = true
		}
		out = append(out, info)
	}
	if posCount != 1 {
		return nil, newWGSLError(retType.structDecl.pos, "vertex output struct %q must contain exactly 1 @builtin(position) field, got %d", retType.structDecl.name, posCount)
	}
	return out, nil
}

func validateFragmentReturn(cm *checkedModule, fsFn *funcDecl) error {
	retType := cm.funcRet[fsFn]
	if retType.kind != tyVec || retType.vecLen != 4 || retType.elem.kind != tyF32 {
		return newWGSLError(fsFn.pos, "fragment entry %q must return vec4<f32>, got %s", fsFn.name, retType)
	}
	hasLoc0 := false
	for _, a := range fsFn.retAttrs {
		if a.name != "location" {
			return newWGSLError(a.pos, "unsupported fragment return attribute @%s", a.name)
		}
		loc, ok := evalAttrNonNegInt(cm, a)
		if !ok || loc != 0 {
			return newWGSLError(a.pos, "fragment entry %q must declare @location(0)", fsFn.name)
		}
		hasLoc0 = true
	}
	if !hasLoc0 {
		return newWGSLError(fsFn.pos, "fragment entry %q missing @location(0) return attribute", fsFn.name)
	}
	return nil
}

func checkFragmentInputs(cm *checkedModule, fsFn *funcDecl) (bool, map[string]bool, error) {
	inSym := cm.res.paramSyms[fsFn][0]
	fsStruct := cm.funcParams[fsFn][0].structDecl
	posField := ""
	for _, f := range fsStruct.fields {
		for _, a := range f.attrs {
			if a.name == "builtin" && len(a.args) == 1 && identName(a.args[0]) == "position" {
				posField = f.name
			}
		}
	}
	readFields := make(map[string]bool)
	usesFragCoord := false
	var err error
	walkExprsInBlock(fsFn.body, func(e expr) bool {
		if err != nil {
			return false
		}
		if me, ok := e.(*memberExpr); ok {
			if inner, ok := me.base.(*memberExpr); ok && isSymField(cm, inner, inSym, posField) {
				if !isXYOnlySwizzle(me.member) {
					err = newWGSLError(me.pos, "reading @builtin(position).%s is forbidden in WebGL2", me.member)
					return false
				}
				usesFragCoord = true
				return false
			}
			if isSymField(cm, me, inSym, posField) {
				err = newWGSLError(me.pos, "using @builtin(position) as a whole vec4 is forbidden in WebGL2")
				return false
			}
			if id, ok := me.base.(*identExpr); ok && cm.res.identSyms[id] == inSym {
				readFields[me.member] = true
				return false
			}
		}
		if id, ok := e.(*identExpr); ok && cm.res.identSyms[id] == inSym {
			err = newWGSLError(id.pos, "passing or aliasing fragment input struct %q directly is forbidden", inSym.name)
			return false
		}
		return true
	})
	if err != nil {
		return false, nil, err
	}
	return usesFragCoord, readFields, nil
}

func isSymField(cm *checkedModule, me *memberExpr, sym *symbol, field string) bool {
	if field == "" || me.member != field {
		return false
	}
	id, ok := me.base.(*identExpr)
	return ok && cm.res.identSyms[id] == sym
}

func isXYOnlySwizzle(sw string) bool {
	if sw == "" {
		return false
	}
	for i := range len(sw) {
		if sw[i] != 'x' && sw[i] != 'y' {
			return false
		}
	}
	return true
}

func checkFlatVertexIndexSafety(ta *taintAnalyzer, vsFn *funcDecl, viSym *symbol, varyings []ioFieldAttr) error {
	if viSym == nil {
		return nil
	}
	retTaint := ta.runFunc(vsFn, viSym)
	for i := range varyings {
		v := &varyings[i]
		if v.isFlat && retTaint.field(v.name) {
			return newWGSLError(v.field.pos, "@interpolate(flat) varying %q depends on vertex_index", v.name)
		}
	}
	return nil
}

func deriveUsedInFragment(ta *taintAnalyzer, vsFn *funcDecl, paramSyms []*symbol, inLocs []int, varyings []ioFieldAttr, fsRead map[string]bool) map[int]bool {
	used := make(map[int]bool, len(paramSyms))
	for i, sym := range paramSyms {
		retTaint := ta.runFunc(vsFn, sym)
		needed := false
		for j := range varyings {
			v := &varyings[j]
			if (v.isPos || fsRead[v.name]) && retTaint.field(v.name) {
				needed = true
				break
			}
		}
		used[inLocs[i]] = needed
	}
	return used
}

func computeReachable(cm *checkedModule, entry *funcDecl) (*stageReach, error) {
	rc := &reachCollector{
		cm: cm,
		r: &stageReach{
			entry:       entry,
			funcSet:     make(map[*funcDecl]bool),
			globals:     make(map[*globalVarDecl]bool),
			texSamplers: make(map[*globalVarDecl]*globalVarDecl),
		},
		structSeen: make(map[*structDecl]bool),
		constSeen:  make(map[*constDecl]bool),
	}
	if err := rc.visitFunc(entry); err != nil {
		return nil, err
	}
	return rc.r, nil
}

type reachCollector struct {
	cm         *checkedModule
	r          *stageReach
	structSeen map[*structDecl]bool
	constSeen  map[*constDecl]bool
}

func (rc *reachCollector) visitType(t *wgslType) {
	if t == nil {
		return
	}
	if t.kind == tyArray || t.kind == tyVec || t.kind == tyTexture2D {
		rc.visitType(t.elem)
		return
	}
	if t.kind != tyStruct || rc.structSeen[t.structDecl] {
		return
	}
	rc.structSeen[t.structDecl] = true
	for _, f := range t.structDecl.fields {
		rc.visitType(rc.cm.fieldTypes[t.structDecl][f.name])
	}
	rc.r.structs = append(rc.r.structs, t.structDecl)
}

func (rc *reachCollector) visitFunc(fn *funcDecl) error {
	if rc.r.funcSet[fn] {
		return nil
	}
	rc.r.funcSet[fn] = true
	for _, pt := range rc.cm.funcParams[fn] {
		rc.visitType(pt)
	}
	rc.visitType(rc.cm.funcRet[fn])
	var err error
	walkExprsInBlock(fn.body, func(node expr) bool {
		if err != nil {
			return false
		}
		switch ex := node.(type) {
		case *identExpr:
			sym := rc.cm.res.identSyms[ex]
			if sym == nil {
				return true
			}
			if sym.kind == symConst && !rc.constSeen[sym.constD] {
				rc.constSeen[sym.constD] = true
				rc.r.consts = append(rc.r.consts, sym.constD)
			}
			if sym.kind == symGlobal {
				rc.r.globals[sym.globalD] = true
			}
		case *callExpr:
			err = rc.visitCall(ex)
		}
		return err == nil
	})
	if err != nil {
		return err
	}
	for _, s := range collectBlockVarTypes(rc.cm, fn.body) {
		rc.visitType(s)
	}
	rc.r.funcs = append(rc.r.funcs, fn)
	return nil
}

func (rc *reachCollector) visitCall(ex *callExpr) error {
	sym := rc.cm.res.callSyms[ex]
	if sym == nil {
		return nil
	}
	if sym.kind == symFunc {
		return rc.visitFunc(sym.funcD)
	}
	if sym.kind != symBuiltin || sym.name != "textureSampleLevel" || len(ex.args) < 2 {
		return nil
	}
	texID, ok1 := ex.args[0].(*identExpr)
	sampID, ok2 := ex.args[1].(*identExpr)
	if !ok1 || !ok2 {
		return newWGSLError(ex.pos, "textureSampleLevel requires global texture and sampler identifiers")
	}
	texSym := rc.cm.res.identSyms[texID]
	sampSym := rc.cm.res.identSyms[sampID]
	if texSym == nil || texSym.kind != symGlobal || sampSym == nil || sampSym.kind != symGlobal {
		return newWGSLError(ex.pos, "textureSampleLevel requires global texture and sampler identifiers")
	}
	if prev, exists := rc.r.texSamplers[texSym.globalD]; exists && prev != sampSym.globalD {
		return newWGSLError(ex.pos, "texture %q sampled with conflicting samplers %q and %q", texSym.name, prev.name, sampSym.name)
	}
	rc.r.texSamplers[texSym.globalD] = sampSym.globalD
	rc.r.globals[sampSym.globalD] = true
	return nil
}

func collectBlockVarTypes(cm *checkedModule, blk *blockStmt) []*wgslType {
	var out []*wgslType
	if blk == nil {
		return out
	}
	for _, s := range blk.stmts {
		switch st := s.(type) {
		case *varStmt:
			if vt := cm.varTypes[st]; vt != nil {
				out = append(out, vt)
			}
		case *ifStmt:
			out = append(out, collectBlockVarTypes(cm, st.then)...)
			if elsIf, ok := st.els.(*ifStmt); ok {
				out = append(out, collectBlockVarTypes(cm, &blockStmt{stmts: []stmt{elsIf}})...)
			} else if elsBlk, ok := st.els.(*blockStmt); ok {
				out = append(out, collectBlockVarTypes(cm, elsBlk)...)
			}
		case *forStmt:
			if vs, ok := st.init.(*varStmt); ok {
				if vt := cm.varTypes[vs]; vt != nil {
					out = append(out, vt)
				}
			}
			out = append(out, collectBlockVarTypes(cm, st.body)...)
		}
	}
	return out
}

func validatePipelineResources(ps pipelineSpec, vsReach, fsReach *stageReach) error {
	allowed := make(map[[2]int]uint8)
	for gIdx, g := range ps.layout.groups {
		for _, e := range g.entries {
			allowed[[2]int{gIdx, e.binding}] = e.visMask
		}
	}
	stages := []struct {
		name  string
		flag  uint8
		reach *stageReach
	}{
		{name: "vertex", flag: visVertex, reach: vsReach},
		{name: "fragment", flag: visFragment, reach: fsReach},
	}
	for _, st := range stages {
		for g := range st.reach.globals {
			mask, ok := allowed[[2]int{g.group, g.binding}]
			if !ok {
				return newWGSLError(g.pos, "pipeline %s:%s uses %s (@group(%d) @binding(%d)) absent from layout %s",
					ps.vertexEntry, ps.fragmentEntry, g.name, g.group, g.binding, ps.layout.label)
			}
			if mask&st.flag == 0 {
				return newWGSLError(g.pos, "pipeline %s:%s uses %s (@group(%d) @binding(%d)) without %s visibility in layout %s",
					ps.vertexEntry, ps.fragmentEntry, g.name, g.group, g.binding, st.name, ps.layout.label)
			}
		}
	}
	return nil
}

func walkBlockWithParent(blk *blockStmt, fn func(parent any, e expr) bool) {
	if blk == nil {
		return
	}
	for _, s := range blk.stmts {
		switch st := s.(type) {
		case *varStmt:
			walkExprWithParent(st, st.init, fn)
		case *assignStmt:
			walkExprWithParent(st, st.lhs, fn)
			walkExprWithParent(st, st.rhs, fn)
		case *ifStmt:
			walkExprWithParent(st, st.cond, fn)
			walkBlockWithParent(st.then, fn)
			if elsIf, ok := st.els.(*ifStmt); ok {
				walkBlockWithParent(&blockStmt{stmts: []stmt{elsIf}}, fn)
			} else if elsBlk, ok := st.els.(*blockStmt); ok {
				walkBlockWithParent(elsBlk, fn)
			}
		case *forStmt:
			if st.init != nil {
				walkBlockWithParent(&blockStmt{stmts: []stmt{st.init}}, fn)
			}
			walkExprWithParent(st, st.cond, fn)
			if st.post != nil {
				walkBlockWithParent(&blockStmt{stmts: []stmt{st.post}}, fn)
			}
			walkBlockWithParent(st.body, fn)
		case *returnStmt:
			walkExprWithParent(st, st.value, fn)
		}
	}
}

func walkExprWithParent(parent any, e expr, fn func(parent any, e expr) bool) {
	if e == nil || !fn(parent, e) {
		return
	}
	switch ex := e.(type) {
	case *unaryExpr:
		walkExprWithParent(ex, ex.x, fn)
	case *binaryExpr:
		walkExprWithParent(ex, ex.left, fn)
		walkExprWithParent(ex, ex.right, fn)
	case *memberExpr:
		walkExprWithParent(ex, ex.base, fn)
	case *indexExpr:
		walkExprWithParent(ex, ex.base, fn)
		walkExprWithParent(ex, ex.index, fn)
	case *callExpr:
		for _, a := range ex.args {
			walkExprWithParent(ex, a, fn)
		}
	}
}

func walkExprsInBlock(blk *blockStmt, fn func(expr) bool) {
	walkBlockWithParent(blk, func(_ any, e expr) bool {
		return fn(e)
	})
}

func identName(e expr) string {
	if id, ok := e.(*identExpr); ok {
		return id.name
	}
	return ""
}

func evalAttrNonNegInt(cm *checkedModule, a attr) (int, bool) {
	if len(a.args) != 1 {
		return 0, false
	}
	v, err := evalConstNonNegInt(cm, a.args[0])
	if err != nil {
		return 0, false
	}
	return int(v), true
}
