package apicheck

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var uiPackageDir = filepath.Join("..", "..", "ui")

// incrementalNotifyWrites lists the reviewed writers of the fields that view
// builds and memos depend on. Everything else must call a setter or dirtyView
// (ui/incremental_notify.go), which notify the builds that read them.
// Keys are file:function:Type.field; counts are the writes allowed there.
var incrementalNotifyWrites = map[string]struct {
	count  int
	reason string
}{
	"incremental_notify.go:changed:elemState.ver":                    {1, "The notification itself."},
	"incremental_notify.go:staleReaders:elemState.reader":            {1, "Every reader is stale after a consumed change, or when a state style falls back to a build (a layout-level or overflowing restyle)."},
	"incremental_notify.go:addReader:elemState.reader":               {1, "Subscription."},
	"incremental_notify.go:readerDetails:elemState.readers":          {1, "Allocates the state's sparse reader metadata."},
	"incremental_notify.go:unsubscribe:elemState.reader":             {1, "A stale build unsubscribes."},
	"incremental_notify.go:setHovered:elemState.hovered":             {1, "Setter."},
	"incremental_notify.go:setPressed:elemState.pressed":             {1, "Setter."},
	"incremental_notify.go:setDragging:elemState.dragging":           {1, "Setter."},
	"incremental_notify.go:setDragOver:elemState.dragOver":           {1, "Setter."},
	"incremental_notify.go:setScroll:elemState.scroll":               {1, "Setter."},
	"incremental_notify.go:setViewport:elemState.viewport":           {1, "Setter."},
	"incremental_notify.go:setLastMaxY:elemState.lastMaxY":           {1, "Setter."},
	"incremental_notify.go:setOpen:elemState.open":                   {1, "Setter."},
	"runtime.go:state:elemState.hovered":                             {2, "Initializes newly created state from live hoverChain truth."},
	"runtime.go:state:elemState.pressed":                             {2, "Initializes newly created state from live capture truth."},
	"incremental_notify.go:setFocusID:windowRuntime.focus":           {1, "Setter: notifies the old and new focus."},
	"frame_tx.go:restoreCandidateFocus:windowRuntime.focus":          {1, "Restores pre-candidate focus after a failed full build without polluting styleDirty."},
	"incremental_notify.go:setTooltip:windowRuntime.tooltip":         {1, "Setter: notifies the old and new tooltip owner."},
	"incremental_notify.go:markStale:viewBuildCache.stale":           {1, "The notification itself."},
	"incremental_notify.go:dirtyView:viewEntry.dirty":                {1, "Setter: marks the view's build stale."},
	"frame_tx.go:restoreCandidateViews:viewEntry.dirty":              {1, "Restores pre-candidate view truth after a failed full build without notifying."},
	"incremental_notify.go:dropViewBuild:viewEntry.build":            {1, "Marks the dropped build stale first."},
	"incremental_notify.go:clearViewBuild:viewEntry.build":           {1, "Clears regenerable build cache references after a failed frame without marking the view dirty."},
	"incremental_notify.go:addInner:viewBuildCache.inner":            {1, "The notification itself: a build within is not current."},
	"incremental_notify.go:reconcileInner:viewBuildCache.inner":      {1, "Filters out retired or clean inner caches in place at boundary exit while preserving live invalidations."},
	"incremental_notify.go:removeInner:viewBuildCache.inner":         {1, "Retracts clean boundary references from containing builds while preserving real sibling invalidations."},
	"incremental_path.go:rebuildPath:viewBuildCache.inner":           {1, "Rebuilt by paths: every build within is current again."},
	"foreach.go:forEachRowUpdates:viewBuildCache.inner":              {1, "Rebuilt dirty row caches in place; remaining rows stay unchanged."},
	"foreach.go:forEachSplicePath:viewBuildCache.inner":              {1, "Spliced ForEach boundary in place; inner row builds are rebuilt or reconciled."},
	"foreach.go:forEachSplicePath:viewBuildCache.stale":              {1, "Clears stale after splicing the reused ForEach boundary cache in place."},
	"incremental_views.go:buildViewNew:viewEntry.build":              {1, "Installs a new build; the old one was marked stale."},
	"build.go:renderView:viewEntry.dirty":                            {2, "A new entry and clearing dirty before Render: a new output has no build to notify."},
	"incremental_verify.go:verificationClone:windowRuntime.focus":    {1, "The verification clone notifies no build."},
	"incremental_verify.go:verificationClone:windowRuntime.tooltip":  {1, "The verification clone notifies no build."},
	"incremental_verify.go:verificationRepaintClone:viewEntry.dirty": {1, "Syncs current view invalidation state onto frozen repaint verification views."},
	"incremental_verify.go:snapshotVerifyViews:viewEntry.build":      {1, "Strips mutable build caches from committed verification view snapshots."},
	"incremental_verify.go:cloneVerifyState:elemState.reader":        {1, "A clone notifies no build."},
	"incremental_verify.go:cloneVerifyState:elemState.readers":       {1, "A clone notifies no build."},
	"incremental_verify.go:verifyStatesEqual:elemState.reader":       {2, "Comparison copies."},
	"incremental_verify.go:verifyStatesEqual:elemState.readers":      {2, "Comparison copies."},
	"incremental_verify.go:apply:windowRuntime.focus":                {1, "Replays a callback on the verification clone."},
	"incremental_verify.go:apply:viewEntry.dirty":                    {1, "Replays a callback on the verification clone, which reuses no build."},
	"incremental_verify.go:applyVerifyState:elemState.hovered":       {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.pressed":       {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.dragging":      {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.lastMaxY":      {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.dragOver":      {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.scroll":        {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.viewport":      {1, "Replays a callback on a verification clone state."},
	"incremental_verify.go:applyVerifyState:elemState.open":          {1, "Replays a callback on a verification clone state."},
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
	"interaction.go:retireHoverInternal:hoverOwnership.chain":         {2, "Clears hover chain and captures exited IDs."},
	"interaction.go:hoverChainHasOtherFullFrame:hoverOwnership.chain": {1, "Marks frame dirty when press capture changes while another hoverFullFrame node is hovered."},
	"range_calendar.go:hoveredRangeCalendarDay:hoverOwnership.chain":  {2, "Derives hovered RangeCalendar cell from live hover chain without per-cell closures."},
}

var incrementalIsHoveredCalls = map[string]accessAuditEntry{
	"menu.go:menuList:isHovered":     {1, "Queries live hoverChain truth without lazy elemState allocation."},
	"rich.go:linkHot:isHovered":      {1, "Queries live hoverChain truth without lazy elemState allocation."},
	"runtime.go:state:isHovered":     {2, "Initializes new elemState hovered bit from live hoverChain truth."},
	"toast.go:expireToast:isHovered": {1, "Checks hover keepalive from live hoverChain truth with zero elemState allocation."},
}

var incrementalIsPressedCalls = map[string]accessAuditEntry{
	"runtime.go:state:isPressed": {2, "Initializes new elemState pressed bit from live capture truth."},
}

// parseViewDependencyFields extracts the elemState fields classified as
// stateViewDependency from ui/incremental_state_guard_test.go so the policy
// table stays single-sourced inside package ui.
func parseViewDependencyFields(t *testing.T, path string) []string {
	t.Helper()
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	lit := findVarCompositeLit(file, "incrementalStatePolicies")
	if lit == nil {
		t.Fatalf("%s: incrementalStatePolicies composite literal not found", path)
	}
	var fields []string
	for _, elt := range lit.Elts {
		row, ok := elt.(*ast.CompositeLit)
		if !ok || len(row.Elts) < 3 {
			t.Fatalf("%s: unexpected incrementalStatePolicies entry at %s", path, fs.Position(elt.Pos()))
		}
		classIdent, ok := row.Elts[2].(*ast.Ident)
		if !ok {
			t.Fatalf("%s: unexpected class expression at %s", path, fs.Position(row.Elts[2].Pos()))
		}
		if classIdent.Name != "stateViewDependency" {
			continue
		}
		nameLit, ok := row.Elts[0].(*ast.BasicLit)
		if !ok || nameLit.Kind != token.STRING {
			t.Fatalf("%s: unexpected field name expression at %s", path, fs.Position(row.Elts[0].Pos()))
		}
		name, err := strconv.Unquote(nameLit.Value)
		if err != nil {
			t.Fatalf("%s: unquote field name %s: %v", path, nameLit.Value, err)
		}
		fields = append(fields, name)
	}
	if len(fields) == 0 {
		t.Fatalf("%s: no stateViewDependency fields found in incrementalStatePolicies", path)
	}
	return fields
}

func findVarCompositeLit(file *ast.File, name string) *ast.CompositeLit {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name == name && i < len(vs.Values) {
					lit, _ := vs.Values[i].(*ast.CompositeLit)
					return lit
				}
			}
		}
	}
	return nil
}

// typeCheckUIPackage type-checks package ui's non-test files against the export
// data of its dependencies.
func typeCheckUIPackage(t *testing.T) (*token.FileSet, []*ast.File, *types.Info, *types.Package) {
	t.Helper()
	// A test binary run without the toolchain cannot load export data.
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go command unavailable: %v", err)
	}
	bp, err := build.Default.ImportDir(uiPackageDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}={{.Export}}", ".")
	cmd.Dir = uiPackageDir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	exports := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		exports[k] = v
	}
	fs := token.NewFileSet()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fs, filepath.Join(uiPackageDir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	imp := importer.ForCompiler(fs, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	info := &types.Info{
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types:      map[ast.Expr]types.TypeAndValue{},
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(bp.ImportPath, fs, files, info)
	if err != nil {
		t.Fatal(err)
	}
	return fs, files, info, pkg
}

func TestIncrementalNotifyWriteGuard(t *testing.T) {
	fs, files, info, pkg := typeCheckUIPackage(t)
	covered := map[types.Object]string{}
	cover := func(typ string, fields ...string) {
		st := pkg.Scope().Lookup(typ).Type().Underlying().(*types.Struct)
		for _, name := range fields {
			found := false
			for f := range st.Fields() {
				if f.Name() == name {
					covered[f], found = typ+"."+name, true
				}
			}
			if !found {
				t.Fatalf("%s has no field %s", typ, name)
			}
		}
	}
	policyPath := filepath.Join(uiPackageDir, "incremental_state_guard_test.go")
	cover("elemState", parseViewDependencyFields(t, policyPath)...)
	cover("elemState", "ver", "reader", "readers")
	cover("windowRuntime", "focus", "tooltip")
	cover("viewEntry", "dirty", "build")
	cover("viewBuildCache", "stale", "inner")
	structs := map[types.Type]bool{}
	for _, name := range []string{"elemState", "viewEntry", "viewBuildCache"} {
		structs[pkg.Scope().Lookup(name).Type()] = true
	}
	// field returns the covered field e writes: selections through values,
	// not pointers, write the selected field's storage.
	field := func(e ast.Expr) string {
		for {
			switch x := e.(type) {
			case *ast.ParenExpr:
				e = x.X
			case *ast.SelectorExpr:
				sel := info.Selections[x]
				if sel == nil || sel.Kind() != types.FieldVal {
					return ""
				}
				if name := covered[sel.Obj()]; name != "" {
					return name
				}
				if sel.Indirect() {
					return ""
				}
				e = x.X
			case *ast.IndexExpr:
				if _, ok := info.Types[x.X].Type.Underlying().(*types.Array); !ok {
					return ""
				}
				e = x.X
			default:
				return ""
			}
		}
	}
	seen := map[string]int{}
	for _, f := range files {
		file := filepath.Base(fs.Position(f.Pos()).Filename)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			write := func(n ast.Node, name string) {
				key := file + ":" + fn.Name.Name + ":" + name
				seen[key]++
				if _, ok := incrementalNotifyWrites[key]; !ok {
					t.Errorf("%s: %s writes %s without notifying: use its setter or dirtyView (ui/incremental_notify.go), or add a reviewed reason to incrementalNotifyWrites; see docs/ARCHITECTURE.md section 5", fs.Position(n.Pos()), fn.Name.Name, name)
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					for _, l := range n.Lhs {
						if name := field(l); name != "" {
							write(l, name)
						} else if typ := info.Types[l].Type; n.Tok != token.DEFINE && typ != nil && structs[typ] {
							write(l, "whole "+typ.String())
						}
					}
				case *ast.IncDecStmt:
					if name := field(n.X); name != "" {
						write(n, name)
					}
				case *ast.UnaryExpr:
					if name := field(n.X); n.Op == token.AND && name != "" {
						write(n, name)
					}
				case *ast.CompositeLit:
					for _, el := range n.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							if id, ok := kv.Key.(*ast.Ident); ok && covered[info.Uses[id]] != "" {
								write(kv, covered[info.Uses[id]])
							}
						}
					}
				}
				return true
			})
		}
	}
	keys := make([]string, 0, len(incrementalNotifyWrites))
	for key := range incrementalNotifyWrites {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if want := incrementalNotifyWrites[key]; want.reason == "" || seen[key] != want.count {
			t.Errorf("reviewed write %s: reason=%q, %d writes, want %d; update incrementalNotifyWrites", key, want.reason, seen[key], want.count)
		}
	}
}

func TestIncrementalHoverAccessAudit(t *testing.T) {
	fs, files, info, pkg := typeCheckUIPackage(t)
	lookupField := func(typName, fieldName string) types.Object {
		st := pkg.Scope().Lookup(typName).Type().Underlying().(*types.Struct)
		for f := range st.Fields() {
			if f.Name() == fieldName {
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
