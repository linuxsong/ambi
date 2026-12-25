package main

import (
	"maps"
	"slices"
	"strings"
)

type stageReach struct {
	entry   *funcDecl
	funcs   []*funcDecl
	funcSet map[string]bool
	structs []*structDecl
	consts  []*constDecl
	globals map[string]bool
	// texSamplers maps each textureSampleLevel texture global to its sampler global.
	texSamplers map[string]string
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
	vsInLocations  []int
	vsVertexIndex  string
	varyingFields  []ioFieldAttr
	usesFragCoord  bool
	usedInFragment map[int]bool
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

type taintEnv struct {
	scopes    []map[string]varTaint
	ctrlTaint bool
	retTaint  varTaint
}

func newTaintEnv() *taintEnv {
	return &taintEnv{scopes: []map[string]varTaint{make(map[string]varTaint)}}
}

func (e *taintEnv) pushScope() {
	e.scopes = append(e.scopes, make(map[string]varTaint))
}

func (e *taintEnv) popScope() {
	e.scopes = e.scopes[:len(e.scopes)-1]
}

func (e *taintEnv) declare(name string, vt varTaint) {
	e.scopes[len(e.scopes)-1][name] = vt.clone()
}

func (e *taintEnv) lookup(name string) varTaint {
	for _, sc := range slices.Backward(e.scopes) {
		if vt, ok := sc[name]; ok {
			return vt.clone()
		}
	}
	return varTaint{}
}

func (e *taintEnv) assignMerge(name string, rhs varTaint) {
	for _, sc := range slices.Backward(e.scopes) {
		if cur, ok := sc[name]; ok {
			mergeVarTaint(&cur, rhs)
			sc[name] = cur
			return
		}
	}
	top := e.scopes[len(e.scopes)-1]
	cur := top[name]
	mergeVarTaint(&cur, rhs)
	top[name] = cur
}

func (e *taintEnv) assignField(name, field string, rhs varTaint) {
	for _, sc := range slices.Backward(e.scopes) {
		if cur, ok := sc[name]; ok {
			if rhs.any() {
				addTaintField(&cur, field)
			}
			sc[name] = cur
			return
		}
	}
	top := e.scopes[len(e.scopes)-1]
	cur := top[name]
	if rhs.any() {
		addTaintField(&cur, field)
	}
	top[name] = cur
}

func (e *taintEnv) clone() *taintEnv {
	scopes := make([]map[string]varTaint, len(e.scopes))
	for i, sc := range e.scopes {
		dst := make(map[string]varTaint, len(sc))
		for k, v := range sc {
			dst[k] = v.clone()
		}
		scopes[i] = dst
	}
	return &taintEnv{
		scopes:    scopes,
		ctrlTaint: e.ctrlTaint,
		retTaint:  e.retTaint.clone(),
	}
}

// mergeExistingFrom joins control/return taint and only slots that already
// exist in e's lexical scopes, preventing inner declarations from escaping.
func (e *taintEnv) mergeExistingFrom(other *taintEnv) {
	if other.ctrlTaint {
		e.ctrlTaint = true
	}
	mergeVarTaint(&e.retTaint, other.retTaint)
	n := min(len(e.scopes), len(other.scopes))
	for i := range n {
		for k, cur := range e.scopes[i] {
			if ov, ok := other.scopes[i][k]; ok {
				mergeVarTaint(&cur, ov)
				e.scopes[i][k] = cur
			}
		}
	}
}

type taintFlowResult struct {
	mayReturn     bool
	mayBreak      bool
	taintedReturn bool
	taintedBreak  bool
}

type taintAnalyzer struct {
	cm            *checkedModule
	helperSummary map[string][]bool // fnName -> paramIdx affects return
}

func newTaintAnalyzer(cm *checkedModule) *taintAnalyzer {
	ta := &taintAnalyzer{
		cm:            cm,
		helperSummary: make(map[string][]bool),
	}
	// Compute helper parameter-to-return taint summaries to a fixed point.
	changed := true
	for changed {
		changed = false
		for _, fn := range cm.mod.funcs {
			if fn.stage != stageNone {
				continue
			}
			prev := ta.helperSummary[fn.name]
			cur := make([]bool, len(fn.params))
			for i, p := range fn.params {
				ret := ta.runFunc(fn, map[string]varTaint{p.name: {whole: true}})
				cur[i] = ret.any()
			}
			if prev == nil || !slices.Equal(prev, cur) {
				ta.helperSummary[fn.name] = cur
				changed = true
			}
		}
	}
	return ta
}

func (ta *taintAnalyzer) runFunc(fn *funcDecl, seeds map[string]varTaint) varTaint {
	env := newTaintEnv()
	for k, v := range seeds {
		env.declare(k, v)
	}
	ta.walkBlock(fn.body, env)
	return env.retTaint
}

func (ta *taintAnalyzer) walkBlock(blk *blockStmt, env *taintEnv) taintFlowResult {
	var flow taintFlowResult
	if blk == nil {
		return flow
	}
	env.pushScope()
	defer env.popScope()
	for _, s := range blk.stmts {
		sf := ta.walkStmt(s, env)
		flow.mayReturn = flow.mayReturn || sf.mayReturn
		flow.mayBreak = flow.mayBreak || sf.mayBreak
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
		return taintFlowResult{mayReturn: true, taintedReturn: env.ctrlTaint}
	case *breakStmt:
		return taintFlowResult{mayBreak: true, taintedBreak: env.ctrlTaint}
	}
	return taintFlowResult{}
}

func (ta *taintAnalyzer) walkVarStmt(st *varStmt, env *taintEnv) {
	var vt varTaint
	if st.init != nil {
		vt = ta.evalExprTaint(st.init, env)
	}
	if env.ctrlTaint {
		vt.whole = true
	}
	env.declare(st.name, vt)
}

func (ta *taintAnalyzer) walkAssignStmt(st *assignStmt, env *taintEnv) {
	rhs := ta.evalExprTaint(st.rhs, env)
	if env.ctrlTaint || ta.exprHasTaintedIndex(st.lhs, env) {
		rhs.whole = true
	}
	switch lhs := st.lhs.(type) {
	case *identExpr:
		env.assignMerge(lhs.name, rhs)
	case *memberExpr:
		if id, ok := lhs.base.(*identExpr); ok {
			env.assignField(id.name, lhs.member, rhs)
			return
		}
		if root := rootIdentName(lhs.base); root != "" && rhs.any() {
			env.assignMerge(root, varTaint{whole: true})
		}
	case *indexExpr:
		if root := rootIdentName(lhs.base); root != "" && rhs.any() {
			env.assignMerge(root, varTaint{whole: true})
		}
	}
}

func (ta *taintAnalyzer) exprHasTaintedIndex(e expr, env *taintEnv) bool {
	for e != nil {
		switch ex := e.(type) {
		case *indexExpr:
			if ta.evalExprTaint(ex.index, env).any() {
				return true
			}
			e = ex.base
		case *memberExpr:
			e = ex.base
		default:
			return false
		}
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

	env.mergeExistingFrom(thenEnv)
	env.mergeExistingFrom(elsEnv)
	taintedRet := thenFlow.taintedReturn || elsFlow.taintedReturn
	taintedBrk := thenFlow.taintedBreak || elsFlow.taintedBreak
	// Propagate tainted early exits monotonically so outer clean branches
	// cannot clear control dependence established inside nested control flow.
	env.ctrlTaint = savedCtrl || taintedRet || taintedBrk
	return taintFlowResult{
		mayReturn:     thenFlow.mayReturn || elsFlow.mayReturn,
		mayBreak:      thenFlow.mayBreak || elsFlow.mayBreak,
		taintedReturn: taintedRet,
		taintedBreak:  taintedBrk,
	}
}

func (ta *taintAnalyzer) walkForStmt(st *forStmt, env *taintEnv) taintFlowResult {
	env.pushScope()
	defer env.popScope()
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
		condTainted := st.cond != nil && ta.evalExprTaint(st.cond, iterEnv).any()
		if condTainted {
			iterCtrl = true
			exitCtrl = true
			iterEnv.ctrlTaint = true
		}
		bf := ta.walkBlock(st.body, iterEnv)
		total.mayReturn = total.mayReturn || bf.mayReturn
		if bf.taintedReturn {
			iterCtrl = true
			exitCtrl = true
			total.taintedReturn = true
		}
		if bf.taintedBreak {
			// Iteration count depends on taint, so loop-carried updates before
			// break and post-loop statements are both control-dependent.
			iterCtrl = true
			exitCtrl = true
		}
		if st.post != nil {
			iterEnv.ctrlTaint = iterCtrl
			ta.walkStmt(st.post, iterEnv)
		}
		env.mergeExistingFrom(iterEnv)
		env.ctrlTaint = exitCtrl
		if prevIterCtrl == iterCtrl && !envChanged(before, env) {
			break
		}
	}
	return taintFlowResult{
		mayReturn:     total.mayReturn,
		taintedReturn: total.taintedReturn,
	}
}

func envChanged(before, after *taintEnv) bool {
	if before.ctrlTaint != after.ctrlTaint || before.retTaint.whole != after.retTaint.whole {
		return true
	}
	if !maps.Equal(before.retTaint.fields, after.retTaint.fields) {
		return true
	}
	if len(before.scopes) != len(after.scopes) {
		return true
	}
	for i := range after.scopes {
		if len(before.scopes[i]) != len(after.scopes[i]) {
			return true
		}
		for k, av := range after.scopes[i] {
			bv := before.scopes[i][k]
			if bv.whole != av.whole || !maps.Equal(bv.fields, av.fields) {
				return true
			}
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
		return env.lookup(ex.name)
	case *numberExpr, *boolExpr:
		return varTaint{}
	case *unaryExpr:
		return ta.evalExprTaint(ex.x, env)
	case *binaryExpr:
		var out varTaint
		if ta.evalExprTaint(ex.left, env).any() || ta.evalExprTaint(ex.right, env).any() {
			out.whole = true
		}
		return out
	case *memberExpr:
		if ta.cm.swizzles[ex] {
			return varTaint{whole: ta.evalExprTaint(ex.base, env).any()}
		}
		base := ta.evalExprTaint(ex.base, env)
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
	if ta.cm.callKinds[ex] == callUser {
		summary := ta.helperSummary[ex.name]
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

func rootIdentName(e expr) string {
	for {
		switch ex := e.(type) {
		case *identExpr:
			return ex.name
		case *memberExpr:
			e = ex.base
		case *indexExpr:
			e = ex.base
		default:
			return ""
		}
	}
}

func analyzePipeline(cm *checkedModule, ps pipelineSpec) (*stageAnalysis, error) {
	vsFn, ok := cm.funcs[ps.vertexEntry]
	if !ok || vsFn.stage != stageVertex {
		return nil, newWGSLError(sourcePos{}, "missing @vertex entry %q", ps.vertexEntry)
	}
	fsFn, ok := cm.funcs[ps.fragmentEntry]
	if !ok || fsFn.stage != stageFragment {
		return nil, newWGSLError(sourcePos{}, "missing @fragment entry %q", ps.fragmentEntry)
	}
	vsReach, err := computeReachable(cm, vsFn)
	if err != nil {
		return nil, err
	}
	fsReach, err := computeReachable(cm, fsFn)
	if err != nil {
		return nil, err
	}
	viName, inParams, inLocs, err := parseVertexParams(cm, vsFn, ps)
	if err != nil {
		return nil, err
	}
	varyings, err := extractVaryings(cm, vsFn, fsFn)
	if err != nil {
		return nil, err
	}
	usesFragCoord, fsReadFields, err := checkFragmentInputs(cm, fsFn, fsReach)
	if err != nil {
		return nil, err
	}
	ta := newTaintAnalyzer(cm)
	if err := checkFlatVertexIndexSafety(ta, vsFn, viName, varyings); err != nil {
		return nil, err
	}
	usedInFrag := deriveUsedInFragment(ta, vsFn, inParams, inLocs, varyings, fsReadFields)
	if err := validatePipelineResources(cm, ps, vsReach, fsReach); err != nil {
		return nil, err
	}
	return &stageAnalysis{
		vsEntry:        vsFn,
		fsEntry:        fsFn,
		vsReach:        vsReach,
		fsReach:        fsReach,
		vsInParams:     inParams,
		vsInLocations:  inLocs,
		vsVertexIndex:  viName,
		varyingFields:  varyings,
		usesFragCoord:  usesFragCoord,
		usedInFragment: usedInFrag,
	}, nil
}

func parseVertexParams(cm *checkedModule, vsFn *funcDecl, ps pipelineSpec) (string, []funcParam, []int, error) {
	var viName string
	var params []funcParam
	var locs []int
	seenLoc := make(map[int]bool)
	for _, p := range vsFn.params {
		isVI := false
		hasLoc := false
		loc := -1
		for _, a := range p.attrs {
			switch a.name {
			case "builtin":
				if len(a.args) != 1 || identName(a.args[0]) != "vertex_index" {
					return "", nil, nil, newWGSLError(a.pos, "unsupported vertex @builtin attribute")
				}
				isVI = true
			case "location":
				v, ok := evalAttrInt(a)
				if !ok {
					return "", nil, nil, newWGSLError(a.pos, "invalid @location attribute")
				}
				hasLoc, loc = true, v
			default:
				return "", nil, nil, newWGSLError(a.pos, "unsupported vertex param attribute @%s", a.name)
			}
		}
		if isVI {
			pt := cm.paramTypes[vsFn][p.name]
			if pt.kind != tyU32 {
				return "", nil, nil, newWGSLError(p.pos, "@builtin(vertex_index) param %q must be u32, got %s", p.name, pt)
			}
			viName = p.name
			continue
		}
		if !hasLoc {
			return "", nil, nil, newWGSLError(p.pos, "vertex param %q missing @location", p.name)
		}
		if seenLoc[loc] {
			return "", nil, nil, newWGSLError(p.pos, "duplicate vertex @location(%d)", loc)
		}
		seenLoc[loc] = true
		pt := cm.paramTypes[vsFn][p.name]
		if pt.kind != tyVec || pt.vecLen != 4 || pt.elem.kind != tyF32 {
			return "", nil, nil, newWGSLError(p.pos, "vertex @location(%d) param %q must be vec4<f32>", loc, p.name)
		}
		params = append(params, p)
		locs = append(locs, loc)
	}
	if uint64(len(params))*16 != ps.strideBytes {
		return "", nil, nil, newWGSLError(vsFn.pos, "pipeline %s:%s stride %d != %d vertex attributes * 16", ps.vertexEntry, ps.fragmentEntry, ps.strideBytes, len(params))
	}
	type indexedParam struct {
		loc   int
		param funcParam
	}
	ordered := make([]indexedParam, len(params))
	for i := range params {
		ordered[i] = indexedParam{loc: locs[i], param: params[i]}
	}
	slices.SortFunc(ordered, func(a, b indexedParam) int {
		return a.loc - b.loc
	})
	for i, item := range ordered {
		if item.loc != i {
			return "", nil, nil, newWGSLError(item.param.pos, "vertex @location attributes must be contiguous 0..%d, got %d", len(ordered)-1, item.loc)
		}
		locs[i] = item.loc
		params[i] = item.param
	}
	return viName, params, locs, nil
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
		info, err := parseVaryingField(cm, f)
		if err != nil {
			return nil, err
		}
		if err := validateVaryingField(info, &posCount, seenLoc); err != nil {
			return nil, err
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
		loc, ok := evalAttrInt(a)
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

func parseVaryingField(cm *checkedModule, f structField) (ioFieldAttr, error) {
	info := ioFieldAttr{name: f.name, field: f}
	ft, err := resolveStructFieldType(cm, f)
	if err != nil {
		return ioFieldAttr{}, err
	}
	info.fieldType = ft
	for _, a := range f.attrs {
		switch a.name {
		case "builtin":
			if len(a.args) != 1 || identName(a.args[0]) != "position" {
				return ioFieldAttr{}, newWGSLError(a.pos, "unsupported varying @builtin attribute")
			}
			info.isPos = true
		case "location":
			v, ok := evalAttrInt(a)
			if !ok {
				return ioFieldAttr{}, newWGSLError(a.pos, "invalid @location attribute on %s", f.name)
			}
			info.hasLoc, info.location = true, v
		case "interpolate":
			if len(a.args) != 1 || identName(a.args[0]) != "flat" {
				return ioFieldAttr{}, newWGSLError(a.pos, "only @interpolate(flat) is supported on %s", f.name)
			}
			info.isFlat = true
		default:
			return ioFieldAttr{}, newWGSLError(a.pos, "unsupported varying attribute @%s", a.name)
		}
	}
	return info, nil
}

func validateVaryingField(info ioFieldAttr, posCount *int, seenLoc map[int]bool) error {
	if info.isPos {
		*posCount++
		if info.hasLoc || info.isFlat {
			return newWGSLError(info.field.pos, "@builtin(position) field %q cannot have @location or @interpolate", info.name)
		}
		if info.fieldType.kind != tyVec || info.fieldType.vecLen != 4 || info.fieldType.elem.kind != tyF32 {
			return newWGSLError(info.field.pos, "@builtin(position) field %q must be vec4<f32>, got %s", info.name, info.fieldType)
		}
		return nil
	}
	if !info.hasLoc || info.location < 0 {
		return newWGSLError(info.field.pos, "varying field %q requires a non-negative @location", info.name)
	}
	if seenLoc[info.location] {
		return newWGSLError(info.field.pos, "duplicate varying @location(%d) on %q", info.location, info.name)
	}
	seenLoc[info.location] = true
	return nil
}

func resolveStructFieldType(cm *checkedModule, f structField) (*wgslType, error) {
	tc := &typeChecker{cm: cm}
	return tc.resolveType(f.typ)
}

func checkFragmentInputs(cm *checkedModule, fsFn *funcDecl, fsReach *stageReach) (bool, map[string]bool, error) {
	inParam := fsFn.params[0].name
	fsStruct := cm.funcParams[fsFn][0].structDecl
	posField := ""
	for _, f := range fsStruct.fields {
		for _, a := range f.attrs {
			if a.name == "builtin" && identName(a.args[0]) == "position" {
				posField = f.name
			}
		}
	}
	readFields := make(map[string]bool)
	usesFragCoord := false
	for _, fn := range fsReach.funcs {
		if fn != fsFn {
			continue
		}
		var err error
		walkExprsInBlock(fn.body, func(e expr) bool {
			if err != nil {
				return false
			}
			// Catch swizzled access on in.pos.
			if me, ok := e.(*memberExpr); ok {
				if inner, ok := me.base.(*memberExpr); ok && isParamField(inner, inParam, posField) {
					if !isXYOnlySwizzle(me.member) {
						err = newWGSLError(me.pos, "reading @builtin(position).%s is forbidden in WebGL2", me.member)
						return false
					}
					usesFragCoord = true
					return false
				}
				if isParamField(me, inParam, posField) {
					err = newWGSLError(me.pos, "using @builtin(position) as a whole vec4 is forbidden in WebGL2")
					return false
				}
				if id, ok := me.base.(*identExpr); ok && id.name == inParam {
					readFields[me.member] = true
					return false
				}
			}
			if id, ok := e.(*identExpr); ok && id.name == inParam {
				err = newWGSLError(id.pos, "passing or aliasing fragment input struct %q directly is forbidden", inParam)
				return false
			}
			return true
		})
		if err != nil {
			return false, nil, err
		}
	}
	return usesFragCoord, readFields, nil
}

func isParamField(me *memberExpr, param, field string) bool {
	if field == "" || me.member != field {
		return false
	}
	id, ok := me.base.(*identExpr)
	return ok && id.name == param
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

func checkFlatVertexIndexSafety(ta *taintAnalyzer, vsFn *funcDecl, viName string, varyings []ioFieldAttr) error {
	if viName == "" {
		return nil
	}
	retTaint := ta.runFunc(vsFn, map[string]varTaint{viName: {whole: true}})
	for i := range varyings {
		v := &varyings[i]
		if v.isFlat && retTaint.field(v.name) {
			return newWGSLError(v.field.pos, "@interpolate(flat) varying %q depends on vertex_index", v.name)
		}
	}
	return nil
}

func deriveUsedInFragment(ta *taintAnalyzer, vsFn *funcDecl, inParams []funcParam, inLocs []int, varyings []ioFieldAttr, fsRead map[string]bool) map[int]bool {
	used := make(map[int]bool, len(inParams))
	for i, p := range inParams {
		retTaint := ta.runFunc(vsFn, map[string]varTaint{p.name: {whole: true}})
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
			funcSet:     make(map[string]bool),
			globals:     make(map[string]bool),
			texSamplers: make(map[string]string),
		},
		structSeen:    make(map[string]bool),
		constVisiting: make(map[string]bool),
		constVisited:  make(map[string]bool),
	}
	if err := rc.visitFunc(entry); err != nil {
		return nil, err
	}
	return rc.r, nil
}

type reachCollector struct {
	cm            *checkedModule
	r             *stageReach
	structSeen    map[string]bool
	constVisiting map[string]bool
	constVisited  map[string]bool
}

func (rc *reachCollector) visitType(t *wgslType) {
	if t == nil {
		return
	}
	if t.kind == tyArray || t.kind == tyVec || t.kind == tyTexture2D {
		rc.visitType(t.elem)
		return
	}
	if t.kind != tyStruct || rc.structSeen[t.structDecl.name] {
		return
	}
	rc.structSeen[t.structDecl.name] = true
	for _, f := range t.structDecl.fields {
		if ft, err := resolveStructFieldType(rc.cm, f); err == nil {
			rc.visitType(ft)
		}
	}
	rc.r.structs = append(rc.r.structs, t.structDecl)
}

func (rc *reachCollector) visitConst(c *constDecl) error {
	if rc.constVisited[c.name] {
		return nil
	}
	if rc.constVisiting[c.name] {
		return newWGSLError(c.pos, "cyclic const dependency involving %q", c.name)
	}
	rc.constVisiting[c.name] = true
	var depErr error
	walkExpr(c.value, func(e expr) bool {
		if depErr != nil {
			return false
		}
		if id, ok := e.(*identExpr); ok {
			if dep, exists := rc.cm.consts[id.name]; exists {
				depErr = rc.visitConst(dep)
			}
		}
		return true
	})
	delete(rc.constVisiting, c.name)
	if depErr != nil {
		return depErr
	}
	rc.constVisited[c.name] = true
	rc.r.consts = append(rc.r.consts, c)
	return nil
}

func (rc *reachCollector) visitFunc(fn *funcDecl) error {
	if rc.r.funcSet[fn.name] {
		return nil
	}
	rc.r.funcSet[fn.name] = true
	for _, pt := range rc.cm.funcParams[fn] {
		rc.visitType(pt)
	}
	rc.visitType(rc.cm.funcRet[fn])
	locals := make(map[string]bool, len(fn.params))
	for _, p := range fn.params {
		locals[p.name] = true
	}
	if err := rc.walkBlockScoped(fn.body, []map[string]bool{locals}); err != nil {
		return err
	}
	rc.r.funcs = append(rc.r.funcs, fn)
	return nil
}

func isShadowed(scopes []map[string]bool, name string) bool {
	for _, sc := range slices.Backward(scopes) {
		if sc[name] {
			return true
		}
	}
	return false
}

func (rc *reachCollector) walkBlockScoped(blk *blockStmt, scopes []map[string]bool) error {
	if blk == nil {
		return nil
	}
	scopes = append(scopes, make(map[string]bool))
	for _, s := range blk.stmts {
		if err := rc.walkStmtScoped(s, scopes); err != nil {
			return err
		}
	}
	return nil
}

func (rc *reachCollector) walkStmtScoped(s stmt, scopes []map[string]bool) error {
	switch st := s.(type) {
	case *varStmt:
		rc.visitType(rc.cm.varTypes[st])
		if err := rc.walkExprScoped(st.init, scopes); err != nil {
			return err
		}
		scopes[len(scopes)-1][st.name] = true
	case *assignStmt:
		if err := rc.walkExprScoped(st.lhs, scopes); err != nil {
			return err
		}
		return rc.walkExprScoped(st.rhs, scopes)
	case *ifStmt:
		return rc.walkIfScoped(st, scopes)
	case *forStmt:
		return rc.walkForScoped(st, scopes)
	case *returnStmt:
		return rc.walkExprScoped(st.value, scopes)
	}
	return nil
}

func (rc *reachCollector) walkIfScoped(st *ifStmt, scopes []map[string]bool) error {
	if err := rc.walkExprScoped(st.cond, scopes); err != nil {
		return err
	}
	if err := rc.walkBlockScoped(st.then, scopes); err != nil {
		return err
	}
	if elsIf, ok := st.els.(*ifStmt); ok {
		return rc.walkIfScoped(elsIf, scopes)
	}
	if elsBlk, ok := st.els.(*blockStmt); ok {
		return rc.walkBlockScoped(elsBlk, scopes)
	}
	return nil
}

func (rc *reachCollector) walkForScoped(st *forStmt, scopes []map[string]bool) error {
	scopes = append(scopes, make(map[string]bool))
	if st.init != nil {
		if err := rc.walkStmtScoped(st.init, scopes); err != nil {
			return err
		}
	}
	if err := rc.walkExprScoped(st.cond, scopes); err != nil {
		return err
	}
	if st.post != nil {
		if err := rc.walkStmtScoped(st.post, scopes); err != nil {
			return err
		}
	}
	return rc.walkBlockScoped(st.body, scopes)
}

func (rc *reachCollector) walkExprScoped(e expr, scopes []map[string]bool) error {
	var err error
	walkExpr(e, func(node expr) bool {
		if err != nil {
			return false
		}
		switch ex := node.(type) {
		case *identExpr:
			if isShadowed(scopes, ex.name) {
				return true
			}
			if c, ok := rc.cm.consts[ex.name]; ok {
				err = rc.visitConst(c)
			}
			if g, ok := rc.cm.globals[ex.name]; ok {
				rc.r.globals[g.name] = true
			}
		case *callExpr:
			if rc.cm.callKinds[ex] == callUser {
				err = rc.visitFunc(rc.cm.funcs[ex.name])
			}
			if ex.name == "textureSampleLevel" && len(ex.args) >= 2 {
				err = rc.recordTextureSampler(ex, scopes)
			}
		}
		return err == nil
	})
	return err
}

func (rc *reachCollector) recordTextureSampler(ex *callExpr, scopes []map[string]bool) error {
	texName := identName(ex.args[0])
	sampName := identName(ex.args[1])
	if texName == "" || sampName == "" || isShadowed(scopes, texName) || isShadowed(scopes, sampName) {
		return newWGSLError(ex.pos, "textureSampleLevel requires global texture and sampler identifiers")
	}
	if prev, exists := rc.r.texSamplers[texName]; exists && prev != sampName {
		return newWGSLError(ex.pos, "texture %q sampled with conflicting samplers %q and %q", texName, prev, sampName)
	}
	rc.r.texSamplers[texName] = sampName
	rc.r.globals[sampName] = true
	return nil
}

func validatePipelineResources(cm *checkedModule, ps pipelineSpec, vsReach, fsReach *stageReach) error {
	allowed := make(map[[2]int]bool)
	for gIdx, g := range ps.layout.groups {
		for _, e := range g.entries {
			allowed[[2]int{gIdx, e.binding}] = true
		}
	}
	for _, reach := range []*stageReach{vsReach, fsReach} {
		for gName := range reach.globals {
			g := cm.globals[gName]
			if !allowed[[2]int{g.group, g.binding}] {
				return newWGSLError(g.pos, "pipeline %s:%s uses %s (@group(%d) @binding(%d)) absent from layout %s",
					ps.vertexEntry, ps.fragmentEntry, g.name, g.group, g.binding, ps.layout.label)
			}
		}
	}
	return nil
}

func walkExprsInBlock(blk *blockStmt, fn func(expr) bool) {
	if blk == nil {
		return
	}
	for _, s := range blk.stmts {
		switch st := s.(type) {
		case *varStmt:
			walkExpr(st.init, fn)
		case *assignStmt:
			walkExpr(st.lhs, fn)
			walkExpr(st.rhs, fn)
		case *ifStmt:
			walkIfExprsOnly(st, fn)
		case *forStmt:
			if st.init != nil {
				walkExprsInBlock(&blockStmt{stmts: []stmt{st.init}}, fn)
			}
			walkExpr(st.cond, fn)
			if st.post != nil {
				walkExprsInBlock(&blockStmt{stmts: []stmt{st.post}}, fn)
			}
			walkExprsInBlock(st.body, fn)
		case *returnStmt:
			walkExpr(st.value, fn)
		}
	}
}

func walkIfExprsOnly(st *ifStmt, fn func(expr) bool) {
	walkExpr(st.cond, fn)
	walkExprsInBlock(st.then, fn)
	if elsIf, ok := st.els.(*ifStmt); ok {
		walkIfExprsOnly(elsIf, fn)
	} else if elsBlk, ok := st.els.(*blockStmt); ok {
		walkExprsInBlock(elsBlk, fn)
	}
}

func walkExpr(e expr, fn func(expr) bool) {
	if e == nil {
		return
	}
	if !fn(e) {
		return
	}
	switch ex := e.(type) {
	case *unaryExpr:
		walkExpr(ex.x, fn)
	case *binaryExpr:
		walkExpr(ex.left, fn)
		walkExpr(ex.right, fn)
	case *memberExpr:
		walkExpr(ex.base, fn)
	case *indexExpr:
		walkExpr(ex.base, fn)
		walkExpr(ex.index, fn)
	case *callExpr:
		for _, a := range ex.args {
			walkExpr(a, fn)
		}
	}
}

func identName(e expr) string {
	if id, ok := e.(*identExpr); ok {
		return id.name
	}
	return ""
}

func evalAttrInt(a attr) (int, bool) {
	if len(a.args) != 1 {
		return 0, false
	}
	ne, ok := a.args[0].(*numberExpr)
	if !ok {
		return 0, false
	}
	if ne.kind != numAbstractInt && ne.kind != numI32 && ne.kind != numU32 {
		return 0, false
	}
	var v int
	for _, ch := range strings.TrimRight(ne.raw, "iuIU") {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		v = v*10 + int(ch-'0')
	}
	return v, true
}
