package ui

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type incrementalStateClass uint8

const (
	stateViewDependency incrementalStateClass = iota + 1
	stateBuildExclusion
	stateOutsideBuild
)

// Every elemState field needs exactly one reviewed policy. Conditional build
// exclusions are checked by the integration tests below, rather than treating
// a settled animation or an editor-only cache as a global pointer prohibition.
// See docs/ARCHITECTURE.md section 5 before changing this table.
// A view dependency also needs its setter (incremental_notify.go), which the
// write guard in incremental_notify_test.go makes the only writer.
var incrementalStatePolicies = []struct {
	field, reason string
	class         incrementalStateClass
	conditional   bool
	change        func(*elemState)
	set           func(*elemState)
}{
	{"hovered", "Whole-state controls consume hover while building; a plain Div or Text style reader subscribes through styleWatch instead (ADR-095, D3563).", stateViewDependency, false, func(s *elemState) { s.hovered = true }, func(s *elemState) { s.setHovered(true) }},
	{"pressed", "Whole-state controls consume press while building; a plain Div or Text style reader subscribes through styleWatch instead (ADR-095, D3563).", stateViewDependency, false, func(s *elemState) { s.pressed = true }, func(s *elemState) { s.setPressed(true) }},
	{"dragging", "DraggingStyle consumes source drag state while building, unless its Div is a style reader (ADR-095, D3563).", stateViewDependency, false, func(s *elemState) { s.dragging = true }, func(s *elemState) { s.setDragging(true) }},
	{"dragOver", "DragOverStyle consumes drop-target state while building, unless its Div is a style reader (ADR-095, D3563).", stateViewDependency, false, func(s *elemState) { s.dragOver = true }, func(s *elemState) { s.setDragOver(true) }},
	{"scroll", "Lists consume the current scroll offset while building; ordinary scrollers only in place (D3500), StickToBottom too (ADR-096).", stateViewDependency, false, func(s *elemState) { s.scroll = Point{Y: 1} }, func(s *elemState) { s.setScroll(Point{Y: 1}) }},
	{"viewport", "List construction consumes the last viewport size; ordinary scrollers, StickToBottom included, only in place (D3660).", stateViewDependency, false, func(s *elemState) { s.viewport = Size{Width: 1} }, func(s *elemState) { s.setViewport(Size{Width: 1}) }},
	{"lastMaxY", "List rows use the previous scroll range end while building; ordinary scrollers, StickToBottom included, only in place (ADR-096, D3660).", stateViewDependency, false, func(s *elemState) { s.lastMaxY = 1 }, func(s *elemState) { s.setLastMaxY(1) }},
	{"open", "Select lowering consumes whether its option layer is open.", stateViewDependency, false, func(s *elemState) { s.open = true }, func(s *elemState) { s.setOpen(true) }},
	{"edit", "Mutable editing text/selection is excluded by builder.state and field lowering.", stateBuildExclusion, false, func(s *elemState) { s.edit = &editState{} }, nil},
	{"menu", "Mutable menu construction state is excluded by builder.state and menu lowering.", stateBuildExclusion, false, func(s *elemState) { s.menu = &menuState{} }, nil},
	{"table", "Mutable column widths, order, and hidden flags are excluded by builder.state and table dispatch.", stateBuildExclusion, false, func(s *elemState) { s.table = &tableState{} }, nil},
	{"comp", "Mutable component state and transient slider drag values are excluded by builder.state and control lowering.", stateBuildExclusion, false, func(s *elemState) { s.comp = &splitState{} }, nil},
	{"rows", "Mutable row measurements are excluded by builder.state and List lowering.", stateBuildExclusion, false, func(s *elemState) { s.rows = &rowHeights{} }, nil},
	{"anim", "Active color/opacity transitions exclude reuse; motionPass samples the layout and enter channels after construction, in reused subtrees too, without bumping ver.", stateBuildExclusion, true, func(s *elemState) { s.anim = &transitions{} }, nil},
	{"deco", "Editor paint/edit and completion-layer caret layout read this cache; Editor/field lowering already excludes reuse.", stateBuildExclusion, true, func(s *elemState) { s.deco = &decoCache{} }, nil},
	{"size", "OnSizeChange reports write it outside the build; the post-layout check only compares it with the laid-out size.", stateOutsideBuild, false, func(s *elemState) { s.size = Size{Width: 1} }, nil},
	{"sizeSeen", "OnSizeChange reports write it outside the build; the post-layout check only reads it.", stateOutsideBuild, false, func(s *elemState) { s.sizeSeen = true }, nil},
	{"thumb", "RangeSlider drag handlers pick and read the dragged thumb; its lowering does not read it.", stateOutsideBuild, false, func(s *elemState) { s.thumb = rangeThumbStart }, nil},
	{"tipTimer", "Reserved tooltip timer bookkeeping; no build consumer exists.", stateOutsideBuild, false, func(s *elemState) { s.tipTimer = true }, nil},
	{"seen", "Build writes generation liveness; commit reads it only to prune unused state.", stateOutsideBuild, false, func(s *elemState) { s.seen = 1 }, nil},
	{"ver", "Setters advance it; builds compare it with the version they read (D109).", stateOutsideBuild, false, func(s *elemState) { s.ver = 1 }, nil},
	{"lastField", "Notification bookkeeping: field index of the latest version.", stateOutsideBuild, false, func(s *elemState) { s.lastField = 1 }, nil},
	{"readFields", "Notification bookkeeping: fields consumed by the primary reader.", stateOutsideBuild, false, func(s *elemState) { s.readFields = stateAll }, nil},
	{"reader", "Notification bookkeeping: the first view build to mark stale on a change (D109).", stateOutsideBuild, false, func(s *elemState) { s.reader = &viewBuildCache{} }, nil},
	{"readers", "Notification bookkeeping: further view builds to mark stale on a change (D109).", stateOutsideBuild, false, func(s *elemState) { s.readers = &stateReaders{} }, nil},
	{"styleWatch", "Notification bookkeeping: reports state style fields to the window's style dirty set (ADR-095, D3563).", stateOutsideBuild, false, func(s *elemState) { s.styleWatch = &styleWatch{} }, nil},
	{"scroller", "Summarize and place cache a plain scroll container's children summary, and the semantic builder its children output, for its children slice (ADR-096, D3592); construction does not read them, and verifySummaries and the reference semantic tree check what they give.", stateOutsideBuild, false, func(s *elemState) { s.scroller = &scrollerCache{} }, nil},
	{"area", "Deterministic multi-line text layout cache owned by the element state (ADR-094); construction does not read it, and Editor/field lowering already excludes reuse.", stateOutsideBuild, false, func(s *elemState) { s.area = &areaLayoutCache{} }, nil},
}

// assertSetterNotifies checks that set changes what change does and marks a
// build that read the state stale, listed in the build containing it.
func assertSetterNotifies(t *testing.T, change, set func(*elemState)) {
	t.Helper()
	st, want := &elemState{}, &elemState{}
	w := &windowRuntime{states: map[string]*elemState{"target": st}}
	outer := &viewBuildCache{safe: true}
	inner := &viewBuildCache{safe: true, outer: outer}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{outer, inner}}
	b.state("target")
	w.register(inner)
	if st.reader != inner {
		t.Fatal("a finished build did not subscribe to the state it read")
	}
	set(st)
	change(want)
	want.seen, want.ver = st.seen, 1
	if st.lastField == 0 {
		t.Fatal("setter did not record a changed field")
	}
	want.lastField = st.lastField
	if *st != *want {
		t.Fatalf("setter changed %+v, want %+v", *st, *want)
	}
	if !inner.stale || outer.stale || len(outer.inner) != 1 || outer.inner[0] != inner {
		t.Fatal("setter did not mark the reading build stale and list it in its container")
	}
	set(st)
	if st.ver != 1 {
		t.Fatal("setter advanced the version without a change")
	}
}

func TestIncrementalElemStateClassification(t *testing.T) {
	typ := reflect.TypeFor[elemState]()
	classified := make(map[string]bool)
	for _, policy := range incrementalStatePolicies {
		if classified[policy.field] {
			t.Errorf("elemState.%s has multiple policies in incrementalStatePolicies; see docs/ARCHITECTURE.md section 5", policy.field)
		}
		classified[policy.field] = true
		if _, ok := typ.FieldByName(policy.field); !ok {
			t.Errorf("incrementalStatePolicies contains removed field %s; see docs/ARCHITECTURE.md section 5", policy.field)
			continue
		}
		t.Run(policy.field, func(t *testing.T) {
			if policy.reason == "" || policy.change == nil {
				t.Fatal("every state policy needs a reason and a single-field probe")
			}
			if (policy.set != nil) != (policy.class == stateViewDependency) {
				t.Fatal("exactly the view dependencies need a setter probe")
			}
			st := &elemState{}
			w := &windowRuntime{states: map[string]*elemState{"target": st}}
			before := w.viewState("target")
			policy.change(st)
			fields := reflect.ValueOf(*st)
			for i := range typ.NumField() {
				if changed := !fields.Field(i).IsZero(); changed != (typ.Field(i).Name == policy.field) {
					t.Fatalf("policy probe must change only elemState.%s; observed %s", policy.field, typ.Field(i).Name)
				}
			}
			after := w.viewState("target")
			outer, inner := &viewBuildCache{safe: true}, &viewBuildCache{safe: true}
			b := &builder{w: w, viewBuilds: []*viewBuildCache{outer, inner}}
			b.state("target")
			switch policy.class {
			case stateViewDependency:
				if before == after {
					t.Fatal("classified build dependency is missing from windowRuntime.viewState")
				}
				if len(outer.reads) != 0 || len(inner.reads) != 1 || inner.reads[0].st != st || !outer.safe || !inner.safe {
					t.Fatal("builder.state did not record the read in the innermost view")
				}
				assertSetterNotifies(t, policy.change, policy.set)
			case stateBuildExclusion:
				if !policy.conditional && (outer.safe || inner.safe) {
					t.Fatal("present mutable build state did not disable reuse in every enclosing view")
				}
				if policy.conditional && policy.field != "anim" && policy.field != "deco" {
					t.Fatal("new conditional exclusion needs a dedicated behavior test")
				}
			case stateOutsideBuild:
				if before != after || !outer.safe || !inner.safe {
					t.Fatal("outside-build bookkeeping unexpectedly affects the build dependency snapshot")
				}
			default:
				t.Fatal("unknown state policy class")
			}
		})
	}
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		if !classified[name] {
			t.Errorf("elemState.%s is unclassified: add its policy/reason/probe to incrementalStatePolicies in incremental_state_guard_test.go; see docs/ARCHITECTURE.md section 5", name)
		}
	}
}

// These are reviewed exceptions to builder.state, including reads outside
// construction. Exact expression counts catch a second read in the same helper.
// An added read must register a dependency or justify its own exception here.
var incrementalBuilderStateAccess = map[string]string{
	"select.go:lowerSelect:b.w.state(full)":                 "Select dispatch disables reuse before reading open, search state or retaining its handlers.",
	"numberfield.go:lowerFrame:b.w.state(full)":             "frameLowerable dispatch disables reuse before reading the edit text.",
	"split.go:lowerFrame:b.w.state(full)":                   "frameLowerable dispatch disables reuse before reading split drag state.",
	"table_columns.go:tableStateFor:b.w.state(id)":          "tableLowerable dispatch disables reuse before reading column widths, order, visibility, and pins.",
	"tabs.go:revealTab:b.w.state(bar.id)":                   "Tabs dispatch disables reuse before reading tabs reveal state.",
	"tabs.go:measureOneTabsOverflow:b.w.state(task.fullID)": "Post-layout measurement updates Tabs overflow state; Tabs dispatch disables reuse.",
	"incremental_views.go:readState:b.w.state(id)":          "The dependency-registration wrapper itself must reach runtime state.",
	"listrows.go:measureRows:b.w.states[l.id]":              "Post-layout measurement consumes List state; List construction is never reused.",
	"textarea.go:areaState:b.w.states[n.id]":                "Placement, scroll resolution and multi-line layout caching read elemState without creating it; field construction already excludes reuse.",
	"text_bind.go:syncFieldEdits:b.w.states[n.id]":          "Post-layout pre-paint controlled field reconciliation reads editState; field construction already excludes reuse.",
	"incremental_share.go:sameScroll:b.w.states[n.id]":      "Post-layout dry run of place reads scroll state without creating it; placeShared applies place's writes through builder.state.",
	"incremental_memo.go:verifyMemoReads:b.w.states[r.id]":  "Verification only: a reused memo's states are the ones it read.",
	"paint_binding.go:evalPaintBindings:b.w.states[n.id]":   "Paint evaluates transitions for paint-bound elements; build already created and registered elemState and commitBindingAnims commits anim transactionally.",
	"incremental_share.go:keepChildren:b.w.states[n.id]":    "Post-layout place reads a scroll container's children summary cache (ADR-096) without creating state; construction does not read the cache.",
}

func TestIncrementalBuilderStateAccessAudit(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]int)
	fs := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fs, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			builders := incrementalBuilderNames(fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				var access ast.Expr
				switch n := n.(type) {
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && builderRuntimeSelector(sel, "state", builders) {
						access = n
					}
				case *ast.IndexExpr:
					if sel, ok := n.X.(*ast.SelectorExpr); ok && builderRuntimeSelector(sel, "states", builders) {
						access = n
					}
				}
				if access == nil {
					return true
				}
				var expr bytes.Buffer
				if err := printer.Fprint(&expr, fs, access); err != nil {
					t.Fatal(err)
				}
				key := file + ":" + fn.Name.Name + ":" + expr.String()
				seen[key]++
				if reason := incrementalBuilderStateAccess[key]; reason == "" {
					t.Errorf("%s: unreviewed direct builder state access %s; use builder.state or add a reason to incrementalBuilderStateAccess in incremental_state_guard_test.go; see docs/ARCHITECTURE.md section 5", fs.Position(access.Pos()), key)
				}
				return true
			})
		}
	}
	for key, reason := range incrementalBuilderStateAccess {
		if reason == "" || seen[key] != 1 {
			t.Errorf("direct state audit entry %s has reason=%q and count=%d, want one reviewed access; update incrementalBuilderStateAccess; see docs/ARCHITECTURE.md section 5", key, reason, seen[key])
		}
	}
}

type accessAuditEntry struct {
	count  int
	reason string
}

var incrementalHoveredReads = map[string]accessAuditEntry{
	"incremental_notify.go:setHovered:elemState.hovered":          {2, "Setter maintains mirror flag on surviving elemState."},
	"incremental_views.go:viewState:elemState.hovered":            {1, "Records view build hover dependency snapshot."},
	"incremental_verify.go:applyVerifyState:elemState.hovered":    {3, "Replays live hover transition on verification clone."},
	"repaint_style.go:divStyleWithMaskFor:elemState.hovered":      {1, "Resolves Div HoverStyle/ActiveStyle from state."},
	"repaint_style.go:resolveTextStyleWithMask:elemState.hovered": {2, "Resolves Text HoverStyle/ActiveStyle from state."},
	"repaint_verify.go:verifyStyleState:elemState.hovered":        {1, "Records expected hover state for verification tape."},
	"webview.go:buildWebView:elemState.hovered":                   {2, "Resolves WebView HoverStyle/ActiveStyle from state."},
}

var incrementalPressedReads = map[string]accessAuditEntry{
	"incremental_notify.go:setPressed:elemState.pressed":          {2, "Setter maintains mirror flag on surviving elemState."},
	"incremental_views.go:viewState:elemState.pressed":            {1, "Records view build press dependency snapshot."},
	"incremental_verify.go:applyVerifyState:elemState.pressed":    {3, "Replays live press transition on verification clone."},
	"repaint_style.go:divStyleWithMaskFor:elemState.pressed":      {1, "Resolves Div ActiveStyle from state."},
	"repaint_style.go:resolveTextStyleWithMask:elemState.pressed": {1, "Resolves Text ActiveStyle from state."},
	"repaint_verify.go:verifyStyleState:elemState.pressed":        {1, "Records expected press state for verification tape."},
	"webview.go:buildWebView:elemState.pressed":                   {1, "Resolves WebView ActiveStyle from state."},
}

var incrementalHoverChainAccesses = map[string]accessAuditEntry{
	"pointer.go:pointerMoved:hoverOwnership.chain":                    {1, "Dispatches OnPointerMove along active hover chain."},
	"incremental_verify.go:cloneVerifyInteract:hoverOwnership.chain":  {1, "Clones hover chain onto verification shadow runtime."},
	"runtime.go:isHovered:hoverOwnership.chain":                       {1, "Single source of truth lookup for live hover chain."},
	"input.go:setHoverChain:hoverOwnership.chain":                     {3, "Updates hover chain and diffs entered/exited nodes."},
	"interaction.go:retireHoverInternal:hoverOwnership.chain":         {2, "Stage 1 clears hover chain and captures exited IDs."},
	"interaction.go:hoverChainHasOtherFullFrame:hoverOwnership.chain": {1, "Marks frame dirty when press capture changes while another hoverFullFrame node is hovered."},
	"range_calendar.go:hoveredRangeCalendarDay:hoverOwnership.chain":  {2, "Derives hovered RangeCalendar cell from live hover chain without per-cell closures."},
}

var incrementalIsHoveredCalls = map[string]accessAuditEntry{
	"menu.go:menuList:isHovered":     {1, "Queries live hoverChain truth without lazy elemState allocation (D3569)."},
	"rich.go:linkHot:isHovered":      {1, "Queries live hoverChain truth without lazy elemState allocation (D3569)."},
	"runtime.go:state:isHovered":     {2, "Initializes new elemState hovered bit from live hoverChain truth (D3569)."},
	"toast.go:expireToast:isHovered": {1, "Checks hover keepalive from live hoverChain truth with zero elemState allocation (D3569)."},
}

var incrementalIsPressedCalls = map[string]accessAuditEntry{
	"runtime.go:state:isPressed": {2, "Initializes new elemState pressed bit from live capture truth (D3569)."},
}

func TestIncrementalHoverAccessAudit(t *testing.T) {
	fs, files, info, pkg := typeCheckPackage(t)
	lookupField := func(typName, fieldName string) types.Object {
		st := pkg.Scope().Lookup(typName).Type().Underlying().(*types.Struct)
		for i := range st.NumFields() {
			if f := st.Field(i); f.Name() == fieldName {
				return f
			}
		}
		t.Fatalf("%s has no field %s", typName, fieldName)
		return nil
	}
	wr := pkg.Scope().Lookup("windowRuntime").Type()
	lookupMethod := func(name string) types.Object {
		obj, _, _ := types.LookupFieldOrMethod(wr, true, pkg, name)
		if obj == nil {
			t.Fatalf("windowRuntime has no method %s", name)
		}
		return obj
	}
	type auditTarget struct {
		obj     types.Object
		label   string
		method  bool
		allowed map[string]accessAuditEntry
		seen    map[string]int
	}
	targets := []auditTarget{
		{obj: lookupField("elemState", "hovered"), label: "elemState.hovered", allowed: incrementalHoveredReads, seen: map[string]int{}},
		{obj: lookupField("elemState", "pressed"), label: "elemState.pressed", allowed: incrementalPressedReads, seen: map[string]int{}},
		{obj: lookupField("hoverOwnership", "chain"), label: "hoverOwnership.chain", allowed: incrementalHoverChainAccesses, seen: map[string]int{}},
		{obj: lookupMethod("isHovered"), label: "isHovered", method: true, allowed: incrementalIsHoveredCalls, seen: map[string]int{}},
		{obj: lookupMethod("isPressed"), label: "isPressed", method: true, allowed: incrementalIsPressedCalls, seen: map[string]int{}},
	}
	for _, f := range files {
		file := filepath.Base(fs.Position(f.Pos()).Filename)
		inspectNode := func(scopeName string, root ast.Node) {
			ast.Inspect(root, func(n ast.Node) bool {
				selExpr, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				sel := info.Selections[selExpr]
				if sel == nil {
					return true
				}
				for i := range targets {
					tgt := &targets[i]
					match := sel.Obj() == tgt.obj && ((!tgt.method && sel.Kind() == types.FieldVal) ||
						(tgt.method && (sel.Kind() == types.MethodVal || sel.Kind() == types.MethodExpr)))
					if !match {
						continue
					}
					key := file + ":" + scopeName + ":" + tgt.label
					tgt.seen[key]++
					if _, ok := tgt.allowed[key]; !ok {
						t.Errorf("%s: unreviewed %s access in %s", fs.Position(selExpr.Pos()), tgt.label, scopeName)
					}
				}
				return true
			})
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					inspectNode(d.Name.Name, d.Body)
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					scope := "var"
					if len(vs.Names) > 0 {
						scope = "var:" + vs.Names[0].Name
					}
					for _, val := range vs.Values {
						inspectNode(scope, val)
					}
				}
			}
		}
	}
	for _, tgt := range targets {
		for key, want := range tgt.allowed {
			if want.reason == "" || tgt.seen[key] != want.count {
				t.Errorf("reviewed %s %s: reason=%q, %d accesses, want %d", tgt.label, key, want.reason, tgt.seen[key], want.count)
			}
		}
	}
}

// Recognize receiver/parameter names and local *builder declarations without
// loading package types. This also covers builders created inside runtime
// methods and closure parameters, so renaming b does not hide a direct read.
func incrementalBuilderNames(fn *ast.FuncDecl) map[string]bool {
	names := make(map[string]bool)
	pointer := func(expr ast.Expr) bool {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			return false
		}
		ident, ok := star.X.(*ast.Ident)
		return ok && ident.Name == "builder"
	}
	params := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			if pointer(field.Type) {
				for _, name := range field.Names {
					names[name.Name] = true
				}
			}
		}
	}
	literal := func(expr ast.Expr) bool {
		address, ok := expr.(*ast.UnaryExpr)
		if !ok || address.Op != token.AND {
			return false
		}
		value, ok := address.X.(*ast.CompositeLit)
		if !ok {
			return false
		}
		typ, ok := value.Type.(*ast.Ident)
		return ok && typ.Name == "builder"
	}
	params(fn.Recv)
	params(fn.Type.Params)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			params(n.Type.Params)
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if pointer(n.Type) || i < len(n.Values) && literal(n.Values[i]) {
					names[name.Name] = true
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if name, ok := lhs.(*ast.Ident); ok && i < len(n.Rhs) && literal(n.Rhs[i]) {
					names[name.Name] = true
				}
			}
		}
		return true
	})
	return names
}

func builderRuntimeSelector(sel *ast.SelectorExpr, name string, builders map[string]bool) bool {
	if sel.Sel.Name != name {
		return false
	}
	window, ok := sel.X.(*ast.SelectorExpr)
	if !ok || window.Sel.Name != "w" {
		return false
	}
	b, ok := window.X.(*ast.Ident)
	return ok && builders[b.Name]
}

func TestIncrementalStatefulLoweringsRejectReuse(t *testing.T) {
	for _, kind := range []string{"select", "split", "table", "treetable", "tabs", "rows", "deco"} {
		t.Run(kind, func(t *testing.T) {
			value, builds, stableBuilds := "editor text", 0, 0
			affected := newView(func(cx *Cx) Element {
				var el Element
				switch kind {
				case "select":
					el = SelectStrings("widget", []string{"A", "B"}).SelectedKey("A")
				case "split":
					el = Split("widget", Pane("a", Text("A")).Size(80), Pane("b", Text("B"))).Height(40)
				case "table":
					el = Table("widget", Slice([]string{"row"}, func(s string) string { return s }),
						TextCol("name", "Name", func(s string) string { return s }).Width(100)).Height(80)
				case "treetable":
					el = TreeTable("widget", TreeOf([]string{"row"}, func(s string) string { return s }, func(string) []string { return nil }),
						TextCol("name", "Name", func(s string) string { return s }).Width(100)).Height(80)
				case "tabs":
					el = Tabs("widget", "a").Tab("a", "A").Tab("b", "B")
				case "rows":
					el = List("widget", Slice([]string{"row"}, func(s string) string { return s }),
						func(cx *Cx, s string, i int) Element { return Text(s).Height(25) }).EstimatedRowHeight(20).Height(80)
				case "deco":
					el = Editor("widget", value).OnChange(func(_ *Cx, s string) { value = s }).Decorations(func(string) []Decoration {
						return []Decoration{Decorate(0, 6).Bold()}
					}).Height(80)
				}
				return Div().ID("affected").Column().Width(260).Child(el, incrementalViewProbe(&builds))
			})
			stable := newView(func(cx *Cx) Element {
				return Div().ID("stable").Child(incrementalViewProbe(&stableBuilds))
			})
			root := newView(func(cx *Cx) Element { return Div().Row().Child(Embed(affected), Embed(stable)) })
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				if c := h.w.views[affected].build; c == nil || c.safe {
					t.Error("mutable lowering did not exclude its containing view from reuse")
				}
				if kind == "deco" && h.w.states["affected/widget"].deco == nil {
					t.Error("fixture did not populate the conditional decoration cache")
				}
			})
			before, stableBefore := builds, stableBuilds
			h.do(func() { h.w.markDirty() })
			noErrors(t, h)
			if builds <= before || stableBuilds != stableBefore {
				t.Fatalf("full frame must rebuild mutable lowering and reuse its independent sibling: %d->%d, stable %d->%d", before, builds, stableBefore, stableBuilds)
			}
		})
	}
}

func TestIncrementalAnimationStateConditionalReuse(t *testing.T) {
	builds := 0
	view := newView(func(cx *Cx) Element {
		return Div().ID("animated").Size(80).Background(Black).Transition(100 * time.Millisecond).Ease(Linear).
			HoverStyle(func(s *Style) { s.Background(White) }).Child(incrementalViewProbe(&builds))
	})
	h := NewHeadless(view, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	assertEligibility := func(want bool) {
		t.Helper()
		h.do(func() {
			if h.w.states["animated"].anim == nil {
				t.Error("fixture did not retain an allocated animation channel")
			}
			if c := h.w.views[view].build; c == nil || c.safe != want {
				t.Errorf("animation cache safe=%v, want %v", c != nil && c.safe, want)
			}
		})
	}
	assertEligibility(true)
	before := builds
	h.do(func() { h.w.markDirty() })
	if builds != before {
		t.Fatal("settled allocated animation unnecessarily disabled view reuse")
	}
	h.do(func() {
		h.w.state("animated").setHovered(true)
		h.w.markDirty()
	})
	noErrors(t, h)
	assertEligibility(false)
	h.Advance(40 * time.Millisecond)
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	assertEligibility(false)
	h.Advance(200 * time.Millisecond)
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	assertEligibility(true)
	before = builds
	h.do(func() { h.w.markDirty() })
	if builds != before {
		t.Fatal("completed transition did not become reusable again")
	}
}

func TestIncrementalDirectStateConsumersWithReusableSibling(t *testing.T) {
	selected, position, stableBuilds := 0, float32(80), 0
	selectView := newView(func(cx *Cx) Element {
		opts := []string{"A", "B"}
		return SelectStrings("select", opts).SelectedKey(opts[selected]).
			OnSelect(func(cx *Cx, _ string, item string) { selected = slices.Index(opts, item) })
	})
	splitView := newView(func(cx *Cx) Element {
		return Split("split",
			Pane("sidebar", Text("left").ID("left")).Size(position).MinSize(40).
				OnResize(func(cx *Cx, px float32) { position = px }),
			Pane("content", Text("right")).MinSize(60),
		).Width(300).Height(40)
	})
	tableView := newView(func(cx *Cx) Element {
		return Table("table", Slice([]string{"row"}, func(s string) string { return s }),
			TextCol("name", "Name", func(s string) string { return s }).Width(100),
			TextCol("kind", "Kind", func(s string) string { return s }).Width(80)).Width(300).Height(80)
	})
	linkView := newView(func(cx *Cx) Element {
		return Rich(Span("Read "), Span("link").Link(func(*Cx) {})).ID("rich")
	})
	stable := newView(func(cx *Cx) Element { return Div().ID("stable").Child(incrementalViewProbe(&stableBuilds)) })
	root := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Child(Embed(selectView), Embed(splitView), Embed(tableView), Embed(linkView), Embed(stable))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 500, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := stableBuilds
	if err := h.Click("select"); err != nil {
		t.Fatal(err)
	}
	opts := h.Find("select/options")
	if opts == nil || len(opts.Children) < 2 {
		t.Fatal("select did not open")
	}
	if err := h.Click(opts.Children[1].ID); err != nil {
		t.Fatal(err)
	}
	if selected != 1 {
		t.Fatal("select lowering used a stale open/selection state")
	}
	h.Focus("split/sidebar-divider")
	if err := h.Press("right"); err != nil {
		t.Fatal(err)
	}
	if position != 90 || mustBounds(t, h, "split/sidebar/left").Width != position {
		t.Fatal("split lowering did not rebuild its controlled divider geometry")
	}
	h.do(func() {
		ts := h.w.states["table"].table
		ts.setWidth("name", 140)
		h.w.markDirty()
	})
	if mustBounds(t, h, "table/header/name").Width != 140 || mustBounds(t, h, "table/rows/row/name").Width != 140 {
		t.Fatal("table lowering reused stale internal column widths")
	}
	h.do(func() {
		ts := h.w.states["table"].table
		ts.order = []string{"kind", "name"}
		h.w.markDirty()
	})
	if mustBounds(t, h, "table/header/kind").X >= mustBounds(t, h, "table/header/name").X {
		t.Fatal("table lowering reused stale internal column order")
	}
	h.do(func() {
		ts := h.w.states["table"].table
		ts.hidden = map[string]bool{"kind": true}
		h.w.markDirty()
	})
	if h.Find("table/header/kind") != nil {
		t.Fatal("table lowering reused stale internal hidden columns")
	}
	if err := h.Hover("rich/link0"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, false) // Rich link targets retain their full-build fallback.
	h.do(func() {
		f := h.w.presented
		b := &builder{w: h.w, f: f, th: h.w.app.theme}
		if !b.linkHot(f.byID.get("rich/link0")) || b.spanColor(f.byID.get("rich"), 1, 1) != toSceneColor(linkHoverColor(b.th), 1) {
			t.Error("paint did not read current link hover")
		}
		h.w.markDirty()
	})
	noErrors(t, h)
	if stableBuilds != before {
		t.Fatalf("state consumers rebuilt an independent cached view: %d->%d", before, stableBuilds)
	}
}

func TestIncrementalSelectablePaintReadsCurrentState(t *testing.T) {
	root := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Child(Text("selectable text").ID("text").Selectable(),
			Div().ID("hover").Size(40).Background(Black).HoverStyle(func(s *Style) { s.Background(White) }))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.do(func() { h.Window().Activate() })
	h.Focus("text")
	if err := h.Press("mod-a"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	var before repaintFrameSnapshot
	selectionQuads := func(f *frame) int {
		n := 0
		for _, q := range f.scene.Quads {
			if q.Fill == toSceneColor(h.w.app.theme.Selection, 1) {
				n++
			}
		}
		return n
	}
	var selected int
	h.do(func() {
		before = snapshotRepaintFrame(h.w.presented)
		selected = selectionQuads(h.w.presented)
	})
	if selected == 0 {
		t.Fatal("fixture did not paint a text selection")
	}
	if err := h.Hover("hover"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() {
		if selectionQuads(h.w.presented) != selected {
			t.Error("repaint lost selectable text's live selection")
		}
		assertRepaintSnapshot(t, before)
	})
}
