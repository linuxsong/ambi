package ui

import (
	"bufio"
	"bytes"
	"fmt"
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
	"slices"
	"sort"
	"strings"
	"testing"
)

// incrementalNotifyWrites are the reviewed writers of the fields that view
// builds and memos depend on (D109). Everything else must call a setter or
// dirtyView (incremental_notify.go), which notify the builds that read them.
// Keys are file:function:Type.field; counts are the writes allowed there.
var incrementalNotifyWrites = map[string]struct {
	count  int
	reason string
}{
	"incremental_notify.go:changed:elemState.ver":                    {1, "The notification itself."},
	"incremental_notify.go:staleReaders:elemState.reader":            {1, "Every reader is stale after a consumed change, or when a state style falls back to a build (ADR-095: a layout-level or overflowing restyle)."},
	"incremental_notify.go:addReader:elemState.reader":               {1, "Subscription."},
	"incremental_notify.go:readerDetails:elemState.readers":          {1, "Allocates the state’s sparse reader metadata."},
	"incremental_notify.go:unsubscribe:elemState.reader":             {1, "A stale build unsubscribes."},
	"incremental_notify.go:setHovered:elemState.hovered":             {1, "Setter."},
	"incremental_notify.go:setPressed:elemState.pressed":             {1, "Setter."},
	"incremental_notify.go:setDragging:elemState.dragging":           {1, "Setter."},
	"incremental_notify.go:setDragOver:elemState.dragOver":           {1, "Setter."},
	"incremental_notify.go:setScroll:elemState.scroll":               {1, "Setter."},
	"incremental_notify.go:setViewport:elemState.viewport":           {1, "Setter."},
	"incremental_notify.go:setLastMaxY:elemState.lastMaxY":           {1, "Setter."},
	"incremental_notify.go:setOpen:elemState.open":                   {1, "Setter."},
	"runtime.go:state:elemState.hovered":                             {2, "Initializes newly created state from live hoverChain truth (D3569)."},
	"runtime.go:state:elemState.pressed":                             {2, "Initializes newly created state from live capture truth (D3569)."},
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

func TestIncrementalNotifyWriteGuard(t *testing.T) {
	fs, files, info, pkg := typeCheckPackage(t)
	covered := map[types.Object]string{}
	cover := func(typ string, fields ...string) {
		st := pkg.Scope().Lookup(typ).Type().Underlying().(*types.Struct)
		for _, name := range fields {
			found := false
			for i := range st.NumFields() {
				if f := st.Field(i); f.Name() == name {
					covered[f], found = typ+"."+name, true
				}
			}
			if !found {
				t.Fatalf("%s has no field %s", typ, name)
			}
		}
	}
	for _, p := range incrementalStatePolicies {
		if p.class == stateViewDependency {
			cover("elemState", p.field)
		}
	}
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
					t.Errorf("%s: %s writes %s without notifying: use its setter or dirtyView (incremental_notify.go), or add a reviewed reason to incrementalNotifyWrites; see docs/ARCHITECTURE.md section 5", fs.Position(n.Pos()), fn.Name.Name, name)
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					for _, l := range n.Lhs {
						if name := field(l); name != "" {
							write(l, name)
						} else if t := info.Types[l].Type; n.Tok != token.DEFINE && t != nil && structs[t] {
							write(l, "whole "+t.String())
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

// typeCheckPackage type-checks the package's non-test files against the
// export data of its dependencies.
func TestStateFieldReaders(t *testing.T) {
	st := new(elemState)
	w := &windowRuntime{states: map[string]*elemState{"target": st}, verifyIncremental: true}
	unused := &viewBuildCache{safe: true}
	hover := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{unused}}
	b.readState("target", 0)
	w.register(unused)
	st.setHovered(true)
	if unused.stale || !st.hasReader() || !b.verifyNotified(unused) {
		t.Fatal("a read without consumed fields lost liveness or was invalidated")
	}
	b.viewBuilds[0] = hover
	b.readState("target", stateHover)
	st.setPressed(true)
	w.register(hover)
	if hover.stale || !b.verifyNotified(hover) {
		t.Fatal("an unrelated write between reading and registration invalidated the build")
	}
	st.setScrollY(12)
	if hover.stale || unused.stale || !b.verifyNotified(hover) {
		t.Fatal("an unrelated write invalidated one of the registered builds")
	}
	st.setHovered(false)
	if !hover.stale || st.hasReader() || !unused.stale {
		t.Fatal("a write to a consumed field did not invalidate all registered readers")
	}
}

func TestStateReadChangesBackBeforeRegistration(t *testing.T) {
	st := new(elemState)
	w := &windowRuntime{states: map[string]*elemState{"target": st}}
	c := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
	b.readState("target", stateHover)
	st.setHovered(true)
	st.setHovered(false)
	st.setPressed(true)
	w.register(c)
	if !c.stale || st.hasReader() {
		t.Fatal("register missed a consumed change that was reversed")
	}
}

func typeCheckPackage(t *testing.T) (*token.FileSet, []*ast.File, *types.Info, *types.Package) {
	t.Helper()
	// A test binary run without the toolchain (the Windows VM, D921) cannot
	// load export data.
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go command unavailable: %v", err)
	}
	bp, err := build.Default.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}={{.Export}}", ".").Output()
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
		f, err := parser.ParseFile(fs, name, nil, 0)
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

func TestIncrementalNotifySubscriptions(t *testing.T) {
	w := &windowRuntime{states: map[string]*elemState{}}
	build := func(outer *viewBuildCache, ids ...string) *viewBuildCache {
		c := &viewBuildCache{safe: true, outer: outer}
		b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
		for _, id := range ids {
			b.state(id)
		}
		w.register(c)
		return c
	}
	root := build(nil, "a")
	first, second := build(root, "a", "b", "a"), build(nil, "b")
	a, bst := w.states["a"], w.states["b"]
	if a.reader != root || len(a.readers.views) != 1 || a.readers.views[0].build != first || bst.reader != first {
		t.Fatal("finished builds did not subscribe once to each state they read")
	}
	first.markStale()
	if root.stale || !slices.Equal(root.inner, []*viewBuildCache{first}) || a.reader != root || len(a.readers.views) != 0 ||
		bst.reader != nil || second.stale {
		t.Fatal("a stale build stayed subscribed or was not listed in its container")
	}
	bst.setHovered(true)
	if !second.stale || len(bst.readers.views) != 0 {
		t.Fatal("a change did not mark the remaining reader")
	}

	// A state changed after the build read it makes the build stale at once.
	c := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
	b.state("c").setPressed(true)
	w.register(c)
	if !c.stale || w.states["c"].reader != nil {
		t.Fatal("a build that read a state before it changed was registered")
	}

	// A build reused in a second live container notifies both.
	inner, o1, o2 := &viewBuildCache{}, &viewBuildCache{}, &viewBuildCache{}
	w.linkOuter(inner, o1)
	w.linkOuter(inner, o2)
	w.linkOuter(inner, o2)
	if inner.outer != o1 || len(inner.more) != 1 {
		t.Fatal("a second container was not kept once")
	}
	inner.markStale()
	if !slices.Equal(o1.inner, []*viewBuildCache{inner}) || !slices.Equal(o2.inner, []*viewBuildCache{inner}) {
		t.Fatal("a stale build was not listed in every container")
	}

	// A build notifies its containers when it stops being current only, and
	// a stale container is not notified.
	top := &viewBuildCache{}
	mid := &viewBuildCache{outer: top}
	leaf1, leaf2 := &viewBuildCache{outer: mid}, &viewBuildCache{outer: mid}
	leaf1.markStale()
	leaf2.markStale()
	mid.markStale()
	if !slices.Equal(mid.inner, []*viewBuildCache{leaf1, leaf2}) || !slices.Equal(top.inner, []*viewBuildCache{mid}) {
		t.Fatalf("builds within were listed as %v and %v", mid.inner, top.inner)
	}
	gone := &viewBuildCache{outer: mid}
	gone.markStale()
	if len(mid.inner) != 2 {
		t.Fatal("a stale container listed a build within it")
	}
}

func TestIncrementalNotifyVerifyCatchesDirectWrite(t *testing.T) {
	setup := func(t *testing.T, target func() *DivElement) *Headless {
		child := newView(func(cx *Cx) Element {
			return target().ID("target").Size(20).Background(Black).HoverStyle(func(s *Style) { s.Background(White) })
		})
		root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child), Text("sibling")) })
		h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		return h
	}
	write := func(h *Headless, hovered bool) error {
		errs := len(h.Errors())
		h.do(func() {
			h.w.states["root/target"].hovered = hovered // bypasses setHovered
			h.w.markDirty()
		})
		if all := h.Errors(); len(all) > errs {
			return all[len(all)-1]
		}
		return nil
	}
	// A Canvas consumes its whole state in the build: the version check
	// names the write.
	t.Run("build reader", func(t *testing.T) {
		h := setup(t, func() *DivElement { return Canvas(func(*Painter) {}) })
		if err := write(h, true); err == nil || !strings.Contains(err.Error(), "without its setter") {
			t.Fatalf("verification did not report a write without its setter: %v", err)
		}
	})
	// A plain Div's hover style is a style read (ADR-095): the reference
	// build resolves the written state, which the reused build missed.
	for _, hovered := range []bool{true, false} {
		t.Run(fmt.Sprint("style reader hovered=", hovered), func(t *testing.T) {
			h := setup(t, Div)
			if !hovered {
				if err := h.Hover("root/target"); err != nil {
					t.Fatal(err)
				}
				h.do(func() { h.w.markDirty() })
				noErrors(t, h)
				var reader bool
				h.do(func() {
					p := h.w.presented
					n := p.byID.get("root/target")
					reader = n.styleReads != 0 && p.effectiveStyle(n).bg == White
				})
				if !reader {
					t.Fatal("the hovered target is not a style reader painted hovered")
				}
			}
			err := write(h, hovered)
			if err == nil {
				t.Fatal("verification missed a state style write without its setter")
			}
			if msg := err.Error(); !strings.Contains(msg, `"state style:root/target"`) && !strings.Contains(msg, "id:root/target.style") {
				t.Fatalf("the error does not point at the target's state style: %v", err)
			}
		})
	}
}

func TestIncrementalNotifyDuringOwnRender(t *testing.T) {
	renders := 0
	child := newView(func(cx *Cx) Element {
		renders++
		if renders == 1 {
			cx.Notify() // render again at the next frame
		}
		return Text("child")
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child)) })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Settle()
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("a view invalidated by its own Render rendered %d times, want 2", renders)
	}
}

func TestIncrementalNotifyNilOutputView(t *testing.T) {
	renders := 0
	child := newView(func(cx *Cx) Element { renders++; return nil })
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child), Text("sibling")) })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := renders
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	if renders == before {
		t.Fatal("a view containing a view without output was reused")
	}
}

func TestIncrementalNotifyRefFocusDuringBuild(t *testing.T) {
	var ref Ref
	show := false
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Div().ID("a").Focusable().Size(20).Background(Black).
			FocusStyle(func(s *Style) { s.Background(White) }))
		if show {
			d.Child(Div().ID("b").Focusable().Size(20).Ref(&ref))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Focus("root/a")
	noErrors(t, h)
	// Building b moves focus away from a, which the same build read.
	h.do(func() {
		show = true
		h.w.invalidate(root)
		ref.Focus(&Cx{w: h.w, view: root})
	})
	noErrors(t, h)
	if h.Focused() != "root/b" {
		t.Fatalf("focus = %q, want root/b", h.Focused())
	}
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	h.do(func() {
		p := h.w.presented
		if bg := p.effectiveStyle(p.byID.get("root/a")).bg; bg != Black {
			t.Errorf("unfocused element kept its focus style: %v", bg)
		}
	})
}

func TestIncrementalNotifyFailedBuildsAreDropped(t *testing.T) {
	fail := false
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").HoverStyle(func(s *Style) { s.Background(White) }).Child(Div().ID("dup"))
		if fail {
			d.Child(Div().ID("dup"))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{})
	defer h.Close()
	noErrors(t, h)
	h.do(func() { fail = true; h.w.invalidate(root) })
	for range 5 {
		h.do(func() { h.w.markDirty() })
	}
	if len(h.Errors()) == 0 {
		t.Fatal("fixture did not fail")
	}
	h.do(func() {
		st := h.w.states["root"]
		if c := h.w.views[root].build; st.reader != nil && st.reader != c || st.readers != nil && len(st.readers.views) != 0 {
			t.Error("a build of a failed frame subscribed to state")
		}
	})
}
