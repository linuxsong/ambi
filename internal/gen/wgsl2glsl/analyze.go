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
	// samplersUsed lists texture globals sampled with a sampler via textureSampleLevel.
	samplersUsed map[string]bool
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
	vars      map[string]varTaint
	ctrlTaint bool
	retTaint  varTaint
}

func newTaintEnv() *taintEnv {
	return &taintEnv{vars: make(map[string]varTaint)}
}

func (e *taintEnv) clone() *taintEnv {
	c := &taintEnv{
		vars:      make(map[string]varTaint, len(e.vars)),
		ctrlTaint: e.ctrlTaint,
		retTaint:  e.retTaint.clone(),
	}
	for k, v := range e.vars {
		c.vars[k] = v.clone()
	}
	return c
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
	mayReturn bool
	mayBreak  bool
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
		env.vars[k] = v.clone()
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
		flow.mayReturn = flow.mayReturn || sf.mayReturn
		flow.mayBreak = flow.mayBreak || sf.mayBreak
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
		return taintFlowResult{mayReturn: true}
	case *breakStmt:
		return taintFlowResult{mayBreak: true}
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
	env.vars[st.name] = vt
}

func (ta *taintAnalyzer) walkAssignStmt(st *assignStmt, env *taintEnv) {
	rhs := ta.evalExprTaint(st.rhs, env)
	if env.ctrlTaint {
		rhs.whole = true
	}
	switch lhs := st.lhs.(type) {
	case *identExpr:
		cur := env.vars[lhs.name]
		mergeVarTaint(&cur, rhs)
		env.vars[lhs.name] = cur
	case *memberExpr:
		if id, ok := lhs.base.(*identExpr); ok {
			cur := env.vars[id.name]
			if rhs.any() {
				addTaintField(&cur, lhs.member)
			}
			env.vars[id.name] = cur
			return
		}
		if root := rootIdentName(lhs.base); root != "" && rhs.any() {
			cur := env.vars[root]
			cur.whole = true
			env.vars[root] = cur
		}
	case *indexExpr:
		if root := rootIdentName(lhs.base); root != "" && rhs.any() {
			cur := env.vars[root]
			cur.whole = true
			env.vars[root] = cur
		}
	}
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
	// Restore prior control taint unless a tainted branch can early-return or break,
	// in which case subsequent statements are control-dependent on cond.
	env.ctrlTaint = savedCtrl
	if condTainted && (thenFlow.mayReturn || thenFlow.mayBreak || elsFlow.mayReturn || elsFlow.mayBreak) {
		env.ctrlTaint = true
	}
	return taintFlowResult{
		mayReturn: thenFlow.mayReturn || elsFlow.mayReturn,
		mayBreak:  thenFlow.mayBreak || elsFlow.mayBreak,
	}
}

func (ta *taintAnalyzer) walkForStmt(st *forStmt, env *taintEnv) taintFlowResult {
	if st.init != nil {
		ta.walkStmt(st.init, env)
	}
	savedCtrl := env.ctrlTaint
	var total taintFlowResult
	for range 8 {
		before := env.clone()
		condTainted := st.cond != nil && ta.evalExprTaint(st.cond, env).any()
		if condTainted {
			env.ctrlTaint = true
		}
		bf := ta.walkBlock(st.body, env)
		total.mayReturn = total.mayReturn || bf.mayReturn
		if st.post != nil {
			ta.walkStmt(st.post, env)
		}
		if condTainted && (bf.mayReturn || bf.mayBreak) {
			savedCtrl = true
		}
		env.ctrlTaint = savedCtrl
		if !envChanged(before, env) {
			break
		}
	}
	return taintFlowResult{mayReturn: total.mayReturn}
}

func envChanged(before, after *taintEnv) bool {
	if before.ctrlTaint != after.ctrlTaint || before.retTaint.whole != after.retTaint.whole {
		return true
	}
	if len(before.retTaint.fields) != len(after.retTaint.fields) {
		return true
	}
	if len(before.vars) != len(after.vars) {
		return true
	}
	for k, av := range after.vars {
		bv := before.vars[k]
		if bv.whole != av.whole || len(bv.fields) != len(av.fields) {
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
		return env.vars[ex.name].clone()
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
	vsReach := computeReachable(cm, vsFn)
	fsReach := computeReachable(cm, fsFn)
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
	var out []ioFieldAttr
	for _, f := range retType.structDecl.fields {
		info := ioFieldAttr{name: f.name, field: f}
		ft, err := resolveStructFieldType(cm, f)
		if err != nil {
			return nil, err
		}
		info.fieldType = ft
		for _, a := range f.attrs {
			switch a.name {
			case "builtin":
				if len(a.args) != 1 || identName(a.args[0]) != "position" {
					return nil, newWGSLError(a.pos, "unsupported varying @builtin attribute")
				}
				info.isPos = true
			case "location":
				v, ok := evalAttrInt(a)
				if !ok {
					return nil, newWGSLError(a.pos, "invalid @location attribute on %s", f.name)
				}
				info.hasLoc, info.location = true, v
			case "interpolate":
				if len(a.args) != 1 || identName(a.args[0]) != "flat" {
					return nil, newWGSLError(a.pos, "only @interpolate(flat) is supported on %s", f.name)
				}
				info.isFlat = true
			default:
				return nil, newWGSLError(a.pos, "unsupported varying attribute @%s", a.name)
			}
		}
		out = append(out, info)
	}
	return out, nil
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

func computeReachable(cm *checkedModule, entry *funcDecl) *stageReach {
	r := &stageReach{
		entry:        entry,
		funcSet:      make(map[string]bool),
		globals:      make(map[string]bool),
		samplersUsed: make(map[string]bool),
	}
	structSeen := make(map[string]bool)
	constSeen := make(map[string]bool)
	var visitType func(t *wgslType)
	visitType = func(t *wgslType) {
		if t == nil {
			return
		}
		if t.kind == tyArray || t.kind == tyVec || t.kind == tyTexture2D {
			visitType(t.elem)
			return
		}
		if t.kind == tyStruct && !structSeen[t.structDecl.name] {
			structSeen[t.structDecl.name] = true
			for _, f := range t.structDecl.fields {
				ft, err := resolveStructFieldType(cm, f)
				if err == nil {
					visitType(ft)
				}
			}
			r.structs = append(r.structs, t.structDecl)
		}
	}
	var visitFunc func(fn *funcDecl)
	visitFunc = func(fn *funcDecl) {
		if r.funcSet[fn.name] {
			return
		}
		r.funcSet[fn.name] = true
		for _, pt := range cm.funcParams[fn] {
			visitType(pt)
		}
		visitType(cm.funcRet[fn])
		walkStmtVarsAndExprs(fn.body, func(vt *wgslType) {
			visitType(vt)
		}, cm, func(e expr) bool {
			switch ex := e.(type) {
			case *identExpr:
				if c, ok := cm.consts[ex.name]; ok && !constSeen[c.name] {
					constSeen[c.name] = true
					r.consts = append(r.consts, c)
				}
				if g, ok := cm.globals[ex.name]; ok {
					r.globals[g.name] = true
				}
			case *callExpr:
				if cm.callKinds[ex] == callUser {
					visitFunc(cm.funcs[ex.name])
				}
				if ex.name == "textureSampleLevel" && len(ex.args) >= 2 {
					if texName := identName(ex.args[0]); texName != "" {
						r.samplersUsed[texName] = true
					}
					if sampName := identName(ex.args[1]); sampName != "" {
						r.globals[sampName] = true
					}
				}
			}
			return true
		})
		r.funcs = append(r.funcs, fn)
	}
	visitFunc(entry)
	return r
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

func walkStmtVarsAndExprs(blk *blockStmt, onType func(*wgslType), cm *checkedModule, onExpr func(expr) bool) {
	if blk == nil {
		return
	}
	for _, s := range blk.stmts {
		switch st := s.(type) {
		case *varStmt:
			onType(cm.varTypes[st])
			walkExpr(st.init, onExpr)
		case *assignStmt:
			walkExpr(st.lhs, onExpr)
			walkExpr(st.rhs, onExpr)
		case *ifStmt:
			walkIfExprs(st, onType, cm, onExpr)
		case *forStmt:
			if st.init != nil {
				walkStmtVarsAndExprs(&blockStmt{stmts: []stmt{st.init}}, onType, cm, onExpr)
			}
			walkExpr(st.cond, onExpr)
			if st.post != nil {
				walkStmtVarsAndExprs(&blockStmt{stmts: []stmt{st.post}}, onType, cm, onExpr)
			}
			walkStmtVarsAndExprs(st.body, onType, cm, onExpr)
		case *returnStmt:
			walkExpr(st.value, onExpr)
		}
	}
}

func walkIfExprs(st *ifStmt, onType func(*wgslType), cm *checkedModule, onExpr func(expr) bool) {
	walkExpr(st.cond, onExpr)
	walkStmtVarsAndExprs(st.then, onType, cm, onExpr)
	if elsIf, ok := st.els.(*ifStmt); ok {
		walkIfExprs(elsIf, onType, cm, onExpr)
	} else if elsBlk, ok := st.els.(*blockStmt); ok {
		walkStmtVarsAndExprs(elsBlk, onType, cm, onExpr)
	}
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
