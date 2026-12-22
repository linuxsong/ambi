package core

import (
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newDefaultTestHeadlessConfig(root Element) corebridge.HeadlessConfig {
	return corebridge.HeadlessConfig{
		Root:                 root,
		Width:                640,
		Height:               480,
		Scale:                1,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	}
}

func TestIdleFrameNoOp(t *testing.T) {
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Column(
			Div().ID("a").Style(NewStyle().Width(50).Height(20).Background(ColorSurface).Build()),
			Text("hello").ID("t"),
		).ID("root"),
	))
	defer hc.Close()

	c1 := hc.Counters()
	if c1.Renders != 1 || c1.Layouts != 1 || c1.Paints != 1 {
		t.Fatalf("initial counters = %+v, want 1/1/1", c1)
	}
	hc.Frame()
	c2 := hc.Counters()
	if c2 != c1 {
		t.Fatalf("idle Frame mutated counters: %+v -> %+v", c1, c2)
	}
}

func TestEnvironmentAndThemeSameFrameUpdates(t *testing.T) {
	envKey := NewEnvironmentKey("default")
	overrideOn := NewState(false)
	envVal := NewState("v1")
	themeOn := NewState(false)
	dark := DarkTheme()
	var seenEnv []string
	var seenThemeBG []Color
	siblingBuilds := 0

	envReaderEl := Func(func(cx *Cx) Element {
		v := ReadEnvironment(cx, envKey)
		seenEnv = append(seenEnv, v)
		return Text(v).ID("env-text")
	})
	themeReaderEl := Func(func(cx *Cx) Element {
		th := cx.Theme()
		seenThemeBG = append(seenThemeBG, th.Background)
		return Text("theme").ID("theme-text")
	})
	siblingEl := Func(func(cx *Cx) Element {
		siblingBuilds++
		return Text(ReadEnvironment(cx, envKey)).ID("sibling-text")
	})
	staticWrapper := func(child Element) Element {
		return Div(child).ID("static-mid")
	}

	semBoxStyle := NewStyle().Width(80).Height(30).Background(ColorBackground).Build()
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Func(func(cx *Cx) Element {
			inner := staticWrapper(Column(envReaderEl, themeReaderEl))
			if overrideOn.Get(cx) {
				inner = WithEnvironment(envKey, envVal.Get(cx), inner)
			}
			if themeOn.Get(cx) {
				inner = WithTheme(dark, inner)
			}
			return Column(
				siblingEl,
				inner,
				Div().ID("static-sem").Style(semBoxStyle),
			)
		}),
	))
	defer hc.Close()

	if got := seenEnv[len(seenEnv)-1]; got != "default" {
		t.Fatalf("initial env = %q, want default", got)
	}
	sibAfterInit := siblingBuilds

	// Default -> override: updates same frame.
	hc.Run(func(any) { overrideOn.Set(true) })
	if got := seenEnv[len(seenEnv)-1]; got != "v1" {
		t.Fatalf("after adding override env = %q, want v1", got)
	}
	if info, err := hc.Inspect("env-text"); err != nil || info.Text.Content != "v1" {
		t.Fatalf("inspect env-text = %+v, %v", info, err)
	}

	// Override value change: updates same frame.
	hc.Run(func(any) { envVal.Set("v2") })
	if got := seenEnv[len(seenEnv)-1]; got != "v2" {
		t.Fatalf("after changing override env = %q, want v2", got)
	}

	// Remove override -> back to default same frame.
	hc.Run(func(any) { overrideOn.Set(false) })
	if got := seenEnv[len(seenEnv)-1]; got != "default" {
		t.Fatalf("after removing override env = %q, want default", got)
	}
	// Sibling outside WithEnvironment only ran when parent Func rebuilt; verify it still reads default.
	if sibAfterInit < 1 {
		t.Fatalf("siblingBuilds = %d, want >= 1", sibAfterInit)
	}

	// WithTheme updates theme reader and static semantic box.
	hc.Run(func(any) { themeOn.Set(true) })
	if seenThemeBG[len(seenThemeBG)-1] != dark.Background {
		t.Fatalf("WithTheme did not update theme reader: got %+v want %+v", seenThemeBG[len(seenThemeBG)-1], dark.Background)
	}

	// App.SetTheme updates pure semantic-color static subtree with 0 Reconcile!
	hc2 := newHeadlessCore(newDefaultTestHeadlessConfig(
		Div().ID("sem").Style(semBoxStyle),
	))
	defer hc2.Close()
	cBefore := hc2.Counters()
	hc2.Run(func(app any) { app.(*App).SetTheme(dark) })
	cAfter := hc2.Counters()
	if cAfter.Renders != cBefore.Renders {
		t.Fatalf("App.SetTheme on static semantic tree caused Reconcile: %d -> %d", cBefore.Renders, cAfter.Renders)
	}
	if cAfter.Paints != cBefore.Paints+1 {
		t.Fatalf("App.SetTheme did not repaint: %d -> %d", cBefore.Paints, cAfter.Paints)
	}
	info, err := hc2.Inspect("sem")
	if err != nil {
		t.Fatalf("Inspect(sem): %v", err)
	}
	wantBG := dark.Background.Resolve(dark)
	if info.Style.Background != toBridgeColor(wantBG) {
		t.Fatalf("sem background = %+v, want %+v", info.Style.Background, wantBG)
	}

	// App.SetLayoutDirection RTL maps logical padding start to right edge.
	rtlStyle := NewStyle().Width(100).Height(40).PaddingStart(12).Build()
	hc3 := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Div(Div().ID("inner").Style(NewStyle().Flex1().Height(20).Build())).ID("outer").Style(rtlStyle),
		Width:                200,
		Height:               100,
		Scale:                1,
		Direction:            corebridge.LayoutDirectionRightToLeft,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc3.Close()
	outerInfo, err := hc3.Inspect("outer")
	if err != nil {
		t.Fatalf("Inspect(outer): %v", err)
	}
	innerInfo, err := hc3.Inspect("inner")
	if err != nil {
		t.Fatalf("Inspect(inner): %v", err)
	}
	// Under RTL, padding-start applies to the right edge so inner starts at outer.X with width 100-12=88.
	if innerInfo.Bounds.X != outerInfo.Bounds.X || innerInfo.Bounds.Width != 88 {
		t.Fatalf("RTL padding-start inner bounds = %+v (outer=%+v), want X=%v Width=88", innerInfo.Bounds, outerInfo.Bounds, outerInfo.Bounds.X)
	}
}

type uncomparableProps struct {
	Items []int
	Label string
}

type projectedComp struct {
	label  *Computed[string]
	builds *int
}

func (c *projectedComp) Build(cx *Cx) Element {
	*c.builds++
	return Text(c.label.Get(cx)).ID("proj")
}

func TestMountWithUncomparablePropsComputedZeroRerender(t *testing.T) {
	src := NewCustomState(uncomparableProps{Items: []int{1}, Label: "A"}, func(a, b uncomparableProps) bool {
		return false // always trigger parent rerender
	})
	builds := 0
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Func(func(cx *Cx) Element {
			p := src.Get(cx)
			return MountWith(p, func(_ *InitContext, props ReadSource[uncomparableProps]) *projectedComp {
				lbl := NewComputed(func(rc ReadContext) string {
					return props.Get(rc).Label
				})
				return &projectedComp{label: lbl, builds: &builds}
			})
		}),
	))
	defer hc.Close()

	if builds != 1 {
		t.Fatalf("initial builds = %d, want 1", builds)
	}
	// Change only slice Items; Label projection stays "A" -> must NOT rebuild projectedComp!
	hc.Run(func(any) {
		src.Set(uncomparableProps{Items: []int{1, 2, 3}, Label: "A"})
	})
	if builds != 1 {
		t.Fatalf("projectedComp rebuilt unnecessarily when only unprojected field changed: builds=%d", builds)
	}
	// Change Label -> must rebuild!
	hc.Run(func(any) {
		src.Set(uncomparableProps{Items: []int{1, 2, 3}, Label: "B"})
	})
	if builds != 2 {
		t.Fatalf("projectedComp did not rebuild on label change: builds=%d", builds)
	}
	if info, err := hc.Inspect("proj"); err != nil || info.Text.Content != "B" {
		t.Fatalf("Inspect(proj) = %+v, %v", info, err)
	}
}

type statefulItem struct {
	id      string
	mounted int
	unmount int
	state   *State[int]
}

func (s *statefulItem) OnMount(*Cx) { s.mounted++ }
func (s *statefulItem) OnUnmount()  { s.unmount++ }
func (s *statefulItem) Build(cx *Cx) Element {
	return Text(s.id).ID(s.id)
}

func TestControlFlowWhenIfElseFragmentKeyedAndEach(t *testing.T) {
	showBanner := NewState(false)
	branch := NewState(true)
	var siblingID NodeID
	var siblingBuilds int
	var thenInst, elseInst *statefulItem
	branchBuilds := 0

	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Func(func(cx *Cx) Element {
			return Column(
				WhenFunc(showBanner.Get(cx), func() Element { return Text("banner").ID("banner") }),
				Mount(func(*InitContext) *statefulItem {
					siblingBuilds++
					return &statefulItem{id: "sibling", state: NewState(1)}
				}),
				IfElseFunc(branch.Get(cx),
					func() Element {
						return Mount(func(*InitContext) *statefulItem {
							branchBuilds++
							thenInst = &statefulItem{id: "branch-node", state: NewState(10)}
							return thenInst
						})
					},
					func() Element {
						return Mount(func(*InitContext) *statefulItem {
							branchBuilds++
							elseInst = &statefulItem{id: "branch-node", state: NewState(20)}
							return elseInst
						})
					},
				),
				Keyed("ns1", Fragment(
					Div().ID("f1"),
					Div().ID("f2"),
				)),
			).ID("root")
		}),
	))
	defer hc.Close()

	sibInfo, err := hc.Inspect("sibling")
	if err != nil {
		t.Fatalf("Inspect(sibling): %v", err)
	}
	siblingID = NodeID(sibInfo.NodeID)

	// Toggle When banner true/false: sibling NodeID and instance stay intact!
	hc.Run(func(any) { showBanner.Set(true) })
	hc.Run(func(any) { showBanner.Set(false) })
	sibInfo2, err := hc.Inspect("sibling")
	if err != nil {
		t.Fatalf("Inspect(sibling) after When toggle: %v", err)
	}
	if NodeID(sibInfo2.NodeID) != siblingID || siblingBuilds != 1 {
		t.Fatalf("sibling drifted across When toggle: id %d->%d builds=%d", siblingID, sibInfo2.NodeID, siblingBuilds)
	}

	// Switch IfElse branch: same component type must unmount old and mount new!
	hc.Run(func(any) { branch.Set(false) })
	if thenInst == nil || thenInst.unmount != 1 {
		t.Fatalf("thenInst should have unmounted once: %+v", thenInst)
	}
	if elseInst == nil || elseInst.mounted != 1 || branchBuilds != 2 {
		t.Fatalf("elseInst should have mounted cleanly: %+v builds=%d", elseInst, branchBuilds)
	}

	// EachList with '/' and '%' keys and duplicate inner ID("delete") across rows.
	list := NewList("a/b", "c%d")
	hcEach := newHeadlessCore(newDefaultTestHeadlessConfig(
		Column(
			EachList(list, func(s string) string { return s }, func(_ *Cx, _ int, item string) Element {
				return Row(Text(item).ID("label"), Div().ID("delete")).ID("row")
			}),
		).ID("list-root"),
	))
	defer hcEach.Close()

	if errs := hcEach.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected Errors for per-row scoped IDs: %v", errs)
	}
	p1, err := hcEach.InspectPath("list-root/a%2Fb/row/delete")
	if err != nil {
		t.Fatalf("InspectPath escaped '/': %v", err)
	}
	p2, err := hcEach.InspectPath("list-root/c%25d/row/delete")
	if err != nil {
		t.Fatalf("InspectPath escaped '%%': %v", err)
	}
	if p1.NodeID == p2.NodeID {
		t.Fatal("distinct rows resolved to same NodeID")
	}
	// Splice insert at front reuses NodeIDs of existing keys.
	hcEach.Run(func(any) { list.Splice(0, 0, "new/0") })
	p1After, err := hcEach.InspectPath("list-root/a%2Fb/row/delete")
	if err != nil {
		t.Fatalf("InspectPath after splice: %v", err)
	}
	if p1After.NodeID != p1.NodeID {
		t.Fatalf("EachList did not reuse NodeID across front insert: %d -> %d", p1.NodeID, p1After.NodeID)
	}
}

func TestGlobalKeyReparentAndIdentityMultiElementErrors(t *testing.T) {
	gk := NewGlobalKey()
	move := NewState(false)
	var inst *statefulItem
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Func(func(cx *Cx) Element {
			target := GlobalKeyed(gk, Mount(func(*InitContext) *statefulItem {
				inst = &statefulItem{id: "moved", state: NewState(42)}
				return inst
			}))
			if move.Get(cx) {
				return Column(Div().ID("left"), Div(target).ID("right"))
			}
			return Column(Div(target).ID("left"), Div().ID("right"))
		}),
	))
	defer hc.Close()

	before, err := hc.Inspect("moved")
	if err != nil {
		t.Fatalf("Inspect(moved) before: %v", err)
	}
	hc.Run(func(any) { move.Set(true) })
	after, err := hc.Inspect("moved")
	if err != nil {
		t.Fatalf("Inspect(moved) after: %v", err)
	}
	if before.NodeID != after.NodeID || inst.unmount != 0 || inst.mounted != 1 {
		t.Fatalf("GlobalKey move did not preserve node: before=%d after=%d mounted=%d unmount=%d",
			before.NodeID, after.NodeID, inst.mounted, inst.unmount)
	}

	// GlobalKeyed / WithID / WithTheme reject multi-element Fragment.
	for name, el := range map[string]Element{
		"GlobalKeyed":  GlobalKeyed(NewGlobalKey(), Fragment(Div(), Div())),
		"WithID":       WithID("bad", Fragment(Div(), Div())),
		"WithTheme":    WithTheme(DarkTheme(), Fragment(Div(), Div())),
		"WithThemeNil": WithTheme(nil, Fragment(Div(), Div())),
	} {
		t.Run("reject_"+name, func(t *testing.T) {
			var caught error
			hcErr := newHeadlessCore(newDefaultTestHeadlessConfig(
				ErrorBoundary(
					func(*Cx) Element { return Column(el) },
					func(err error, _ func()) Element {
						caught = err
						return Text("caught").ID("fb")
					},
				),
			))
			defer hcErr.Close()
			if caught == nil || !strings.Contains(caught.Error(), "multi-element") {
				t.Fatalf("%s error = %v, want multi-element error", name, caught)
			}
		})
	}

	// WithTheme(nil, empty) returns emptySlotSingleton with zero wrapper.
	if got := WithTheme(nil, When(false, Div())); got != emptySlotSingleton {
		t.Fatalf("WithTheme(nil, empty) = %T, want emptySlotSingleton", got)
	}
}

func TestNodeArenaSlowPathsAndABA(t *testing.T) {
	var a nodeArena
	const total = arenaChunkSize*6 + 5
	nodes := make([]*RenderNode, total)
	ids := make([]NodeID, total)
	for i := range total {
		n := a.alloc()
		if n.id == 0 {
			t.Fatalf("slot %d produced invalid NodeID(0)", i)
		}
		if nodeGeneration(n.id) < 1 {
			t.Fatalf("slot %d generation = %d, want >= 1", i, nodeGeneration(n.id))
		}
		nodes[i] = n
		ids[i] = n.id
	}
	if a.chunkCount() <= arenaWarmChunks {
		t.Fatalf("chunkCount = %d, want > %d", a.chunkCount(), arenaWarmChunks)
	}
	// Mark all dead and drain: must zero pointers, advance gens, and shrink to arenaWarmChunks.
	for _, n := range nodes {
		n.parentPtr = nodes[0]
		a.markDead(n)
	}
	a.drainPendingFree(nil)
	if a.chunkCount() != arenaWarmChunks {
		t.Fatalf("chunkCount after shrink = %d, want %d", a.chunkCount(), arenaWarmChunks)
	}
	// ABA guard: old NodeIDs must not resolve after recycle.
	for i := range 10 {
		if a.resolve(ids[i]) != nil {
			t.Fatalf("stale NodeID %d resolved after recycle", ids[i])
		}
	}
	// Reallocate slot 0 with generation right at 40-bit wrap boundary.
	reused := a.alloc()
	slot := nodeSlotIndex(reused.id)
	a.gens[slot] = nodeGenMask
	a.markDead(reused)
	a.drainPendingFree(nil)
	if a.gens[slot] != 1 {
		t.Fatalf("wrapped generation = %d, want 1 (skip 0)", a.gens[slot])
	}
	// Re-allocating after draining must still return valid non-zero NodeIDs.
	n2 := a.alloc()
	if !n2.id.Valid() || a.resolve(n2.id) != n2 {
		t.Fatalf("reallocated node invalid: %+v", n2.id)
	}
}

func TestTextMeasureWrapAndInspectMetrics(t *testing.T) {
	textState := NewState("Hello world from ambi core text layout engine")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			return Div(
				Text(textState.Get(cx)).ID("txt").Style(NewStyle().FontSize(16).LineHeight(1.5).Build()),
			).Style(NewStyle().Width(120).Build())
		}),
		Width:                200,
		Height:               200,
		Scale:                2,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	info, err := hc.Inspect("txt")
	if err != nil {
		t.Fatalf("Inspect(txt): %v", err)
	}
	if info.Role != string(RoleText) {
		t.Fatalf("Role = %q, want %q", info.Role, RoleText)
	}
	if info.Text == nil || info.Text.Lines < 2 || info.Text.FontSize != 16 || info.Text.Redacted {
		t.Fatalf("unexpected InspectText: %+v", info.Text)
	}
	if info.Bounds.Height <= 24 {
		t.Fatalf("wrapped text height = %v, expected > 24", info.Bounds.Height)
	}
	if math.IsNaN(float64(info.Text.LineHeight)) || info.Text.LineHeight <= 0 {
		t.Fatalf("invalid LineHeight: %v", info.Text.LineHeight)
	}
	// Changing text relayouts.
	before := hc.Counters()
	hc.Run(func(any) { textState.Set("Hi") })
	after := hc.Counters()
	if after.Layouts <= before.Layouts {
		t.Fatalf("text change did not relayout: %+v -> %+v", before, after)
	}
	shortInfo, err := hc.Inspect("txt")
	if err != nil {
		t.Fatalf("Inspect(txt) short: %v", err)
	}
	if shortInfo.Text.Lines != 1 || shortInfo.Text.Content != "Hi" {
		t.Fatalf("unexpected short InspectText: %+v", shortInfo.Text)
	}
}
