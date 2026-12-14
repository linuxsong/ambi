package ui

import (
	"fmt"
	"image"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// frameNodes returns all of f's nodes in paint order.
func frameNodes(f *frame) []*node {
	var out []*node
	var walk func(*node)
	walk = func(n *node) {
		out = append(out, n)
		for _, c := range n.children {
			walk(c)
		}
	}
	if f.root != nil {
		walk(f.root)
	}
	return out
}

// hitOrder returns the nodes that can hit, in paint order: those outside
// hidden subtrees and pass-through layers (the list frames kept before D112).
func hitOrder(f *frame) []*node {
	var out []*node
	var walk func(*node)
	walk = func(n *node) {
		if n.isHidden() || (n.layer != nil && n.layer.passThrough) {
			return
		}
		out = append(out, n)
		for _, c := range n.children {
			walk(c)
		}
	}
	if f.root != nil {
		walk(f.root)
	}
	return out
}

// referenceModal is the last modal scope in hitOrder: the topmost.
func referenceModal(order []*node) *node {
	var modal *node
	for _, n := range order {
		if n.modal {
			modal = n
		}
	}
	return modal
}

// refAncestors returns the ancestors n's geometry is mapped through to
// window coordinates, nearest first: up to the root, or up to n's layer
// root, which is placed in window coordinates although its parent link
// names its anchor. The scans below walk them apart from frame.window,
// shiftBelow and spaceParent, which they check.
func refAncestors(f *frame, n *node) []*node {
	var up []*node
	for c := n; c.layer == nil; {
		if c = f.parent(c); c == nil {
			break
		}
		up = append(up, c)
	}
	return up
}

// refPoint maps p, in window coordinates, to n's space, and reports whether
// n's ancestors let it through: the inner contours of rounded Overflow
// ancestors, and the viewports of the scroll containers other than Lists,
// whose offset moves their content (ADR-096).
func refPoint(f *frame, n *node, p Point) (Point, bool) {
	up := refAncestors(f, n)
	for i := len(up) - 1; i >= 0; i-- {
		a := up[i]
		if (a.style.overflowX != overflowVisible || a.style.overflowY != overflowVisible) &&
			a.style.radii != ([4]float32{}) && !a.hitInnerRounded(p) {
			return p, false
		}
		if a.scrollable && a.list == nil {
			if !a.clip.Intersect(a.paddingBox()).Contains(p) {
				return p, false
			}
			p = Point{p.X + a.zoom*a.scroll.X, p.Y + a.zoom*a.scroll.Y}
		}
	}
	return p, true
}

// refWindow returns what maps n's space to window coordinates and n's
// visible region in them, walking the ancestors as refPoint does.
func refWindow(f *frame, n *node) (Point, Rect) {
	var shift Point
	clip := n.clip
	for _, a := range refAncestors(f, n) {
		if a.scrollable && a.list == nil {
			d := Point{-a.zoom * a.scroll.X, -a.zoom * a.scroll.Y}
			shift = Point{shift.X + d.X, shift.Y + d.Y}
			clip = Rect{clip.X + d.X, clip.Y + d.Y, clip.Width, clip.Height}.Intersect(a.clip.Intersect(a.paddingBox()))
		}
	}
	return shift, clip
}

// referenceHit is hitTest scanning hitOrder backwards, without metrics.
func referenceHit(f *frame, p Point) *node {
	order := hitOrder(f)
	for i := len(order) - 1; i >= 0; i-- {
		if n := order[i]; refHits(f, n, p) {
			if m := referenceModal(order); m != nil && !f.contains(m, n) && !f.inToast(n) {
				return nil
			}
			return n
		}
	}
	return nil
}

// refHits reports whether p, in window coordinates, hits n.
func refHits(f *frame, n *node, p Point) bool {
	q, ok := refPoint(f, n, p)
	return ok && n.hitBy(q)
}

func enclosingRovingGroup(f *frame, n *node) *node {
	for cur := n; cur != nil && cur.layer == nil; {
		p := f.parent(cur)
		if p == nil || f.blocked(p) {
			break
		}
		if p.role == RoleToolbar || p.role == RoleRadioGroup {
			return nil
		}
		if f.isActiveRovingActionGroup(p) {
			return p
		}
		cur = p
	}
	return nil
}

// referenceFocusOrder recomputes the tab order independently from tree
// structure, roving-group rules, modal scoping, and layer.popover trigger/slot
// insertion (with cycle detection), without reading incremental n.sub/n.below
// summary flags.
func referenceFocusOrder(f *frame) []*node {
	if f.root == nil {
		return nil
	}
	order := hitOrder(f)
	modal := referenceModal(order)
	takes := func(n *node) bool {
		return n.focusable && n.id != "" && !n.disabled && n.menuOpener != menuOpenerBarTitle
	}
	allowed := func(n *node) bool {
		return takes(n) && (modal == nil || f.contains(modal, n))
	}
	stops := map[*node]*node{}
	for _, n := range order {
		if !allowed(n) {
			continue
		}
		if g := f.radioGroup(n); g != nil && !n.radioDuplicate() {
			if s, ok := stops[g]; !ok || s.checked != 1 && n.checked == 1 {
				stops[g] = n
			}
		}
	}
	groupStops := map[*node]*node{}
	for _, n := range order {
		if !allowed(n) {
			continue
		}
		if g := enclosingRovingGroup(f, n); g != nil {
			if _, ok := groupStops[g]; !ok {
				groupStops[g] = n
			}
		}
	}
	toolbarStops := map[*node]*node{}
	for _, n := range order {
		if !allowed(n) {
			continue
		}
		if g := f.radioGroup(n); g != nil && stops[g] != n {
			continue
		}
		if g := enclosingRovingGroup(f, n); g != nil && groupStops[g] != n {
			continue
		}
		if tb := f.rovingTabOwner(n); f.isActiveRovingActionGroup(tb) {
			if tb.role == RoleToolbar && f.toolbarItemClipped(n) {
				continue
			}
			if _, ok := toolbarStops[tb]; !ok {
				toolbarStops[tb] = n
			}
		}
	}

	reordered := map[*node]bool{}
	afterNode := map[*node][]*node{}
	atSlot := map[*node][]*node{}
	hostOf := map[*node]*node{}
	enclosingPopover := func(n *node) *node {
		for p := n; p != nil; p = f.parent(p) {
			if p.layer != nil && p.layer.usesPopoverFocus() {
				return p
			}
		}
		return nil
	}
	inVisibleFrame := func(layer, n *node) bool {
		for p := n; p != nil; p = f.parent(p) {
			if p == layer || p.isHidden() || (p.layer != nil && p.layer.passThrough) {
				return false
			}
			if p == f.root {
				return true
			}
		}
		return false
	}
	createsCycle := func(layer, host *node) bool {
		for cur := host; cur != nil; {
			if cur == layer {
				return true
			}
			if enc := enclosingPopover(cur); enc != nil {
				if enc == layer {
					return true
				}
				cur = hostOf[enc]
				continue
			}
			break
		}
		return false
	}
	for i := 1; i < len(f.root.children); i++ {
		l := f.root.children[i]
		if l.layer == nil || !l.layer.usesPopoverFocus() || l.isHidden() || l.layer.passThrough {
			continue
		}
		var trig *node
		if l.layer.trigger != nil {
			trig = f.refs[l.layer.trigger]
		} else if l.layer.triggerID != "" {
			trig = f.byID.get(l.layer.triggerID)
		}
		if trig != nil && !f.contains(l, trig) && inVisibleFrame(l, trig) && !createsCycle(l, trig) {
			reordered[l] = true
			hostOf[l] = trig
			afterNode[trig] = append(afterNode[trig], l)
			continue
		}
		if p := f.parent(l); p != nil && p != f.root && !f.contains(l, p) && inVisibleFrame(l, p) && !createsCycle(l, p) {
			reordered[l] = true
			hostOf[l] = p
			atSlot[p] = append(atSlot[p], l)
		}
	}

	var out []*node
	visited := map[*node]bool{}
	var walk func(*node)
	visitLayer := func(l *node) {
		if visited[l] {
			return
		}
		visited[l] = true
		walk(l)
	}
	walk = func(n *node) {
		if n.isHidden() || (n.layer != nil && n.layer.passThrough) {
			return
		}
		if allowed(n) {
			skip := false
			if g := f.radioGroup(n); g != nil && stops[g] != n {
				skip = true
			}
			if g := enclosingRovingGroup(f, n); g != nil && groupStops[g] != n {
				skip = true
			}
			if tb := f.rovingTabOwner(n); f.isActiveRovingActionGroup(tb) && toolbarStops[tb] != n {
				skip = true
			}
			if !skip {
				out = append(out, n)
			}
		}
		slots := atSlot[n]
		if n.list != nil && n.list.grid != nil {
			for _, l := range slots {
				visitLayer(l)
			}
			for _, l := range afterNode[n] {
				visitLayer(l)
			}
			return
		}
		if n == f.root {
			for _, c := range n.children {
				if !reordered[c] {
					walk(c)
				}
			}
			return
		}
		for i, c := range n.children {
			for _, l := range slots {
				if l.layer.declareIndex == int32(i) {
					visitLayer(l)
				}
			}
			walk(c)
		}
		for _, l := range slots {
			idx := int(l.layer.declareIndex)
			if idx < 0 || idx >= len(n.children) {
				visitLayer(l)
			}
		}
		for _, l := range afterNode[n] {
			visitLayer(l)
		}
	}
	walk(f.root)
	return out
}

// hitCandidates counts the nodes a hit test at p visits below n, and reports
// whether one is hit.
func hitCandidates(n *node, p Point) (count int, hit bool) {
	if !n.extent.contains(p) {
		return 0, false
	}
	count = 1
	visitChildren := true
	if len(n.children) > 0 &&
		(n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible) &&
		n.style.radii != ([4]float32{}) {
		visitChildren = n.hitInnerRounded(p)
	}
	if visitChildren {
		for i := len(n.children) - 1; i >= 0; i-- {
			c, h := hitCandidates(n.children[i], p)
			if count += c; h {
				return count, true
			}
		}
	}
	return count, n.hitBy(p)
}

func nodeName(n *node) string {
	if n == nil {
		return "nothing"
	}
	return describeNode(n)
}

func nodeIDs(nodes []*node) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.id
	}
	return out
}

// checkHitIndex compares f's hit testing, tab order and scroll containers
// with scans of its nodes, hitting at the corners and centers of random nodes
// (and just inside their far edges, where float rounding would show) and at
// random points.
func checkHitIndex(f *frame, rng *rand.Rand) error {
	if got, want := f.focusOrder(), referenceFocusOrder(f); !slices.Equal(got, want) {
		return fmt.Errorf("tab order %v, scan finds %v", nodeIDs(got), nodeIDs(want))
	}
	var scrollers []*node
	for _, n := range frameNodes(f) {
		if n.scrollable && n.onScroll != nil {
			scrollers = append(scrollers, n)
		}
	}
	if !slices.Equal(f.scrollers, scrollers) {
		return fmt.Errorf("scroll containers %v, scan finds %v", nodeIDs(f.scrollers), nodeIDs(scrollers))
	}
	if err := checkWindowWalk(f); err != nil {
		return err
	}
	var points []Point
	if order := hitOrder(f); len(order) != 0 {
		down := float32(math.Inf(-1))
		for range 8 {
			n := order[rng.Intn(len(order))]
			rects := n.hits
			if rects == nil {
				rects = []Rect{n.bounds}
			}
			shift, clip := refWindow(f, n)
			for _, r := range rects {
				r = r.translate(shift).Intersect(clip)
				x1, y1 := r.X+r.Width, r.Y+r.Height
				points = append(points, r.Center(), Point{r.X, r.Y}, Point{x1, y1},
					Point{math.Nextafter32(x1, down), math.Nextafter32(y1, down)}, Point{math.Nextafter32(r.X, down), r.Y})
			}
		}
	}
	for range 8 {
		points = append(points, Point{rng.Float32()*(f.width+20) - 10, rng.Float32()*(f.height+20) - 10})
	}
	for _, p := range points {
		if got, want := f.hitTest(p), referenceHit(f, p); got != want {
			return fmt.Errorf("hit at %v: %s, scan finds %s", p, nodeName(got), nodeName(want))
		}
	}
	return nil
}

// checkWindowWalk compares frame.window of every node with refWindow, and
// the place layoutTarget gives it with refLayoutPlace.
func checkWindowWalk(f *frame) error {
	for _, n := range frameNodes(f) {
		shift, clip := refWindow(f, n)
		g := f.window(n)
		if g.shift != shift || g.clip != clip && !(g.clip.Empty() && clip.Empty()) {
			return fmt.Errorf("%s maps to the window by %v within %v, walk finds %v within %v", nodeName(n), g.shift, g.clip, shift, clip)
		}
		got, _, _ := f.layoutTarget(n)
		want, exact := refLayoutPlace(f, n)
		near := func(a, b float32) bool { return a == b || !exact && absDiff(a, b) <= 1e-3+1e-5*max(a, -a, b, -b) }
		if !near(got[0], want.X) || !near(got[1], want.Y) {
			return fmt.Errorf("%s has layout target %v, walk finds %v", nodeName(n), Point{got[0], got[1]}, want)
		}
	}
	return nil
}

// refLayoutPlace returns where layoutTarget places n: its position in the
// content of its nearest ContentTransform ancestor t (the window if none),
// plus the scroll offsets on the way. It sums the plain scroll containers'
// shifts up to t as refWindow does, so the result is exact (true), unless
// the walk passes a layer root below a t; then the shift to t is the
// difference of the two window shifts, equal up to rounding (false).
func refLayoutPlace(f *frame, n *node) (Point, bool) {
	var sc, d, o Point
	var t *node
	k, layered := float32(1), false
	for c, p := n, f.parent(n); p != nil; c, p = p, f.parent(p) {
		layered = layered || c.layer != nil
		if p.transform.Scale != 0 {
			o, k = p.childOrigin(f.scale)
			t = p
			break
		}
		sc = Point{sc.X + p.scroll.X, sc.Y + p.scroll.Y}
		if p.scrollable && p.list == nil {
			s := Point{-p.zoom * p.scroll.X, -p.zoom * p.scroll.Y}
			d = Point{d.X + s.X, d.Y + s.Y}
		}
	}
	exact := true
	if layered {
		d, _ = refWindow(f, n) // up to the layer root
		if t != nil {
			s, _ := refWindow(f, t)
			d, exact = Point{d.X - s.X, d.Y - s.Y}, false
		}
	}
	return Point{(n.bounds.X+d.X-o.X)/k + sc.X, (n.bounds.Y+d.Y-o.Y)/k + sc.Y}, exact
}

// checkHitGrid compares hit testing with the scan on a grid over the window.
func checkHitGrid(t *testing.T, h *Headless) {
	t.Helper()
	var err error
	h.do(func() {
		f := h.w.presented
		for y := float32(-2); y < f.height+2 && err == nil; y += 3 {
			for x := float32(-2); x < f.width+2; x += 3 {
				p := Point{x, y}
				if got, want := f.hitTest(p), referenceHit(f, p); got != want {
					err = fmt.Errorf("hit at %v: %s, scan finds %s", p, nodeName(got), nodeName(want))
					break
				}
			}
		}
		if got, want := f.focusOrder(), referenceFocusOrder(f); err == nil && !slices.Equal(got, want) {
			err = fmt.Errorf("tab order %v, scan finds %v", nodeIDs(got), nodeIDs(want))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Tab order and hits follow the summaries: hidden subtrees and pass-through
// layers neither hit nor take focus, scrolled-out nodes keep their place in
// the tab order, link lines hit, and a shown modal scopes both, including an
// anchored layer opened inside it (its nodes are the window's children).
func TestSummaryHitsAndTabOrder(t *testing.T) {
	modal, confirm := false, false
	root := newView(func(cx *Cx) Element {
		scroll := Div().ID("scroll").Column().Height(50).OverflowYScroll()
		for i := range 5 {
			scroll.Child(Button(fmt.Sprint("s", i), fmt.Sprint("Scrolled ", i)))
		}
		d := Div().ID("root").Column().Gap(4).Padding(6).SizeFull().Child(
			Button("a", "Alpha"),
			Div().ID("hidden").Hidden(true).Child(Button("h", "Hidden")),
			scroll,
			Div().Width(90).Child(Rich(Span("a linked text "), Span("that wraps over lines").Link(func(cx *Cx) {})).ID("rich")),
			Div().ID("anchor").Child(Text("Tip anchor"),
				Anchored(Div().ID("tip").Child(Button("under", "Under"))).PassThrough()),
			Button("z", "Zulu"))
		if modal {
			dlg := Div().ID("dlg").Modal().Padding(8).Column().Child(
				Button("ok", "OK"),
				Div().ID("opener").Child(Button("open", "Open"),
					Anchored(Div().ID("menu").Child(Button("item", "Item")))))
			if confirm {
				dlg.Child(Anchored(Div().ID("confirm").Modal().Padding(8).Child(Button("yes", "Yes"))).Position(200, 200))
			}
			d.Child(Anchored(dlg).Position(120, 60))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 300, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	checkHitGrid(t, h)
	var order []string
	var tip, link *node
	h.do(func() {
		f := h.w.presented
		order = nodeIDs(f.focusOrder())
		tip, link = f.byID.get("root/anchor/tip"), f.byID.get("root/rich/link0")
	})
	if tip == nil || tip.extent != (hitExtent{}) || tip.sub&subFocus != 0 {
		t.Fatalf("pass-through layer %s can hit or take focus", nodeName(tip))
	}
	if link == nil || len(link.hits) < 2 {
		t.Fatalf("link %s does not span lines", nodeName(link))
	}
	want := []string{"root/a", "root/scroll/s0", "root/scroll/s1", "root/scroll/s2", "root/scroll/s3", "root/scroll/s4", "root/rich/link0", "root/z"}
	if !slices.Equal(order, want) {
		t.Fatalf("tab order %v, want %v", order, want)
	}

	update(h, root, func() { modal = true })
	noErrors(t, h)
	checkHitGrid(t, h)
	h.do(func() { order = nodeIDs(h.w.presented.focusOrder()) })
	want = []string{"root/dlg/ok", "root/dlg/opener/open", "root/dlg/opener/menu/item"}
	if !slices.Equal(order, want) {
		t.Fatalf("modal tab order %v, want %v", order, want)
	}
	if got := h.Focused(); got != want[0] {
		t.Fatalf("modal focused %q, want %q", got, want[0])
	}
	for i := range 4 {
		if err := h.Press("tab"); err != nil {
			t.Fatal(err)
		}
		if got := h.Focused(); got != want[(i+1)%len(want)] {
			t.Fatalf("tab %d focused %q, want %q", i+1, got, want[(i+1)%len(want)])
		}
	}

	// A modal opened inside one scopes both above it.
	update(h, root, func() { confirm = true })
	noErrors(t, h)
	checkHitGrid(t, h)
	var hit *node
	h.do(func() {
		f := h.w.presented
		order = nodeIDs(f.focusOrder())
		if ok := f.byID.get("root/dlg/ok"); ok != nil {
			hit = f.hitTest(ok.bounds.Center())
		}
	})
	if want := []string{"root/dlg/confirm/yes"}; !slices.Equal(order, want) {
		t.Fatalf("nested modal tab order %v, want %v", order, want)
	}
	if hit != nil {
		t.Fatalf("the dialog below the confirmation hits %s", nodeName(hit))
	}
}

// TestSummaryPopoverTabOrder verifies that referenceFocusOrder independently
// matches frame.focusOrder across non-modal Popovers (declaration-slot,
// trigger-bound, toolbar-hosted, nested, text-only fallback, and ColorField).
func TestSummaryPopoverTabOrder(t *testing.T) {
	var trigRef Ref
	var nestedRef Ref
	showInline, showTextOnly := true, true
	showTriggered, showNested, showToolbarPop, showModal := false, false, false, false
	var tbTrigRef Ref
	var dlgTrigRef Ref
	col := RGB(0x2563eb)

	root := newView(func(cx *Cx) Element {
		host := Div().ID("host").Row().Gap(8).Child(
			Button("first", "First"),
		)
		if showInline {
			host.Child(Popover("slot").Content(Button("sbtn", "Slot Btn")))
		}
		host.Child(Button("mid", "Mid").Ref(&trigRef))
		host.Child(Button("last", "Last"))
		if showTriggered {
			outerContent := Div().Column().Gap(4).Child(
				Button("tbtn", "Trig Btn").Ref(&nestedRef),
				Button("tbtn2", "Trig Btn 2"),
			)
			if showNested {
				outerContent.Child(Popover("nested").Trigger(&nestedRef).
					OnDismiss(func(*Cx) { showNested = false }).
					Content(Button("nbtn", "Nested Btn")))
			}
			host.Child(Popover("trig").Trigger(&trigRef).
				OnDismiss(func(*Cx) { showTriggered = false }).
				Content(outerContent))
		}
		d := Div().ID("root").Column().Gap(8).Padding(8).Child(
			host,
			Toolbar("tb").Label("Bar").Child(
				Button("b1", "One"),
				Button("b2", "Two").Ref(&tbTrigRef),
			),
			ColorField("cf", col).Alpha(true).OnChange(func(_ *Cx, next Color) { col = next }),
			Button("tail", "Tail"),
		)
		if showToolbarPop {
			d.Child(Popover("tbpop").Trigger(&tbTrigRef).
				OnDismiss(func(*Cx) { showToolbarPop = false }).
				Content(Button("tbp", "In Toolbar Pop")))
		}
		if showTextOnly {
			d.Child(Div().ID("txtwrap").Child(
				Button("before-txt", "Before Text"),
				Popover("txtonly").Content(Text("Readonly popover note")),
			))
		}
		if showModal {
			dlg := Div().ID("dlg").Modal().Padding(8).Column().Child(
				Button("dok", "Dialog OK"),
				Button("dtrig", "Dialog Pop").Ref(&dlgTrigRef),
				Popover("dpop").Trigger(&dlgTrigRef).
					OnDismiss(func(*Cx) {}).
					Content(Button("dpbtn", "In Modal Pop")),
				Button("dcancel", "Dialog Cancel"),
			)
			d.Child(Anchored(dlg).Position(60, 60))
		}
		return d
	})

	h := NewHeadless(root, HeadlessOptions{Width: 520, Height: 640, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	must(t, h.Click("root/cf"))
	update(h, root, func() {
		showTriggered = true
		showNested = true
		showToolbarPop = true
	})

	checkHitGrid(t, h)
	var order []string
	h.do(func() { order = nodeIDs(h.w.presented.focusOrder()) })
	want := []string{
		"root/host/first",
		"root/host/slot/sbtn",
		"root/host/mid",
		"root/host/trig/tbtn",
		"root/host/trig/nested/nbtn",
		"root/host/trig/tbtn2",
		"root/host/last",
		"root/tb/b1",
		"root/tbpop/tbp",
		"root/cf",
		"root/cf/popover/picker/area",
		"root/cf/popover/picker/hue",
		"root/cf/popover/picker/alpha",
		"root/cf/popover/picker/format",
		"root/cf/popover/picker/hex",
		"root/tail",
		"root/txtwrap/before-txt",
		"root/txtwrap/txtonly",
	}
	if !slices.Equal(order, want) {
		t.Fatalf("popover tab order:\n got  %v\n want %v", order, want)
	}

	// Modal scopes tab order cleanly while still splicing its internal Popover after its trigger.
	update(h, root, func() { showModal = true })
	checkHitGrid(t, h)
	h.do(func() { order = nodeIDs(h.w.presented.focusOrder()) })
	wantModal := []string{
		"root/dlg/dok",
		"root/dlg/dtrig",
		"root/dlg/dpop/dpbtn",
		"root/dlg/dcancel",
	}
	if !slices.Equal(order, wantModal) {
		t.Fatalf("modal popover tab order:\n got  %v\n want %v", order, wantModal)
	}

	// Verify toggling popovers and hiding hosts keeps focusOrder and referenceFocusOrder aligned.
	update(h, root, func() {
		showModal = false
		showNested = false
		showToolbarPop = false
		showInline = false
	})
	checkHitGrid(t, h)
	update(h, root, func() {
		showTriggered = false
		showTextOnly = false
	})
	checkHitGrid(t, h)
}

// Rows shared with the presented frame keep their summaries: their scroll
// containers (hidden ones too) still notify OnScroll, their canvas and image
// still gate repainting, and their buttons keep their tab stops.
func TestSummaryOfSharedRows(t *testing.T) {
	tick := 0
	img := NewImage(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	rows := make([]*viewFunc, 6)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			row := Div().ID(fmt.Sprint("r", i)).Row().Gap(4)
			scroller := func(id string) *DivElement {
				return Div().ID(id).Height(20).OverflowYScroll().OnScroll(func(cx *Cx, s ScrollInfo) {}).Child(Div().Height(60))
			}
			switch i {
			case 0:
				row.Child(Text(fmt.Sprint("tick ", tick)))
			case 1:
				row.Child(scroller("sc"))
			case 2:
				row.Child(Div().Hidden(true).Child(scroller("hsc")))
			case 3:
				row.Child(Canvas(func(p *Painter) {}).Width(10).Height(10))
			case 4:
				row.Child(Image(img).Width(10).Height(10))
			case 5:
				row.Child(Button("b", "Button"))
			}
			return row
		})
	}
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for _, row := range rows {
			col.Child(Embed(row))
		}
		return col
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 300, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	update(h, rows[0], func() { tick++ })
	noErrors(t, h)
	var err error
	h.do(func() {
		f := h.w.presented
		for _, id := range []string{"col/r1/sc", "col/r2/hsc", "col/r4", "col/r5/b"} {
			if n := f.byID.get(id); n == nil || n.born == f.pass {
				err = fmt.Errorf("%s was not shared with the previous frame", id)
				return
			}
		}
		var live []nodeKind
		for _, s := range f.paintLiveSources {
			live = append(live, s.n.kind)
		}
		switch got := nodeIDs(f.scrollers); {
		case !slices.Equal(got, []string{"col/r1/sc", "col/r2/hsc"}):
			err = fmt.Errorf("scrollers %v", got)
		case !f.colorUnsafe:
			err = fmt.Errorf("a shared canvas no longer makes the frame unsafe to repaint colors in")
		case !slices.Equal(live, []nodeKind{kindImage}):
			err = fmt.Errorf("paint-live sources %v", live)
		case !slices.Equal(nodeIDs(f.focusOrder()), []string{"col/r5/b"}):
			err = fmt.Errorf("tab order %v", nodeIDs(f.focusOrder()))
		default:
			img.Update(image.NewRGBA(image.Rect(0, 0, 4, 4)))
			if got := f.paintLiveChange(); got != fallbackImage {
				err = fmt.Errorf("image update in a shared row: %v", got)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A reused view's subtree moved by a sibling gets its own geometry and
// summaries: place copies the shared nodes.
func TestSummaryOfMovedViews(t *testing.T) {
	gap := float32(10)
	card := newView(func(cx *Cx) Element { return Div().ID("card").Child(Button("ok", "OK")) })
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(Div().Height(gap), Embed(card))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, g := range []float32{30, 50} {
		reused := h.w.reusedViews
		update(h, root, func() { gap = g })
		noErrors(t, h)
		var err error
		h.do(func() {
			f := h.w.presented
			if h.w.reusedViews == reused {
				err = fmt.Errorf("gap %v: the card was not reused", g)
				return
			}
			if n := f.byID.get("root/card/ok"); n == nil || n.bounds.Y != g {
				err = fmt.Errorf("gap %v: the button is at %v", g, n)
				return
			}
			err = checkHitIndex(f, rand.New(rand.NewSource(1)))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A pass-through layer paints: its image is a paint-live source and its
// canvas makes the frame unsafe to repaint colors in, although it neither
// hits nor takes focus.
func TestSummaryPassThroughLiveSources(t *testing.T) {
	img := NewImage(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Text("anchor"),
			Anchored(Div().ID("tip").Child(Image(img).Width(8).Height(8), Canvas(func(*Painter) {}).Width(8).Height(8))).PassThrough())
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	var err error
	h.do(func() {
		f := h.w.presented
		if len(f.paintLiveSources) != 1 || f.paintLiveSources[0].n.img != img {
			err = fmt.Errorf("paint-live sources %+v", f.paintLiveSources)
			return
		}
		if !f.colorUnsafe {
			err = fmt.Errorf("a canvas in a pass-through layer left the frame safe to repaint colors in")
			return
		}
		img.Update(image.NewRGBA(image.Rect(0, 0, 6, 6)))
		if got := f.paintLiveChange(); got != fallbackImage {
			err = fmt.Errorf("image update in a pass-through layer: %v", got)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// hitTestTree is a random branch for TestSummaryRandomHits: a view whose
// nodes overlap, overflow their parents, scroll, hide and open layers.
type hitTestTree struct {
	kind     int // 0 container, 1 button, 2 rich text with a link, 3 checkbox
	id, text string
	x, y     float32 // with absolute: the position in the parent
	width    float32 // 0: auto
	absolute bool
	hidden   bool
	overflow int // 0 visible, 1 hidden, 2 scroll
	layer    int // 0 none, 1 anchored, 2 pass-through, 3 modal
	children []*hitTestTree
}

func (n *hitTestTree) Render(cx *Cx) Element {
	var el Element
	switch n.kind {
	case 0:
		d := Div().ID(n.id).Column().Gap(2).Padding(3).Hidden(n.hidden)
		switch n.overflow {
		case 1:
			d.Height(40).OverflowHidden()
		case 2:
			d.Height(40).OverflowYScroll().OnScroll(func(cx *Cx, s ScrollInfo) {})
		}
		for _, c := range n.children {
			d.Child(Embed(c))
		}
		if n.layer != 0 {
			content := Div().ID("layer").Padding(4).Background(RGB(0x334455)).Child(Button("item", "Item "+n.text))
			if n.layer == 3 {
				content.Modal()
			}
			a := Anchored(content)
			if n.layer == 2 {
				a.PassThrough()
			}
			if n.layer != 1 {
				a.Position(n.x+10, n.y+10)
			}
			d.Child(a)
		}
		el = d
	case 1:
		el = Button(n.id, n.text)
	case 2:
		el = Rich(Span("see "+n.text+" and "), Span("the linked words that wrap").Link(func(cx *Cx) {})).ID(n.id).Width(70)
	case 3:
		el = Checkbox(n.id, false).Text(n.text)
	}
	s := el.(interface{ styleRef() *Style }).styleRef()
	s.Shrink(0)
	if n.absolute {
		s.Absolute().Left(n.x).Top(n.y)
	}
	if n.width != 0 {
		s.Width(n.width)
	}
	return el
}

// Random trees of overlapping, overflowing, scrolled, hidden and layered
// nodes, with toasts, hit and take focus as scans of all nodes find, while
// random changes rebuild some branches and share the others.
func TestSummaryRandomHits(t *testing.T) {
	for _, seed := range []int64{1, 42, 20261111} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			nextID := 0
			var all []*hitTestTree
			var generate func(depth int) *hitTestTree
			generate = func(depth int) *hitTestTree {
				nextID++
				n := &hitTestTree{kind: max(rng.Intn(6)-2, 0), id: fmt.Sprint("n", nextID), text: fmt.Sprint("label ", nextID)}
				if depth == 0 {
					n.kind = 1 + rng.Intn(3)
				} else if depth == 3 {
					n.kind = 0
				}
				if rng.Intn(3) == 0 {
					n.absolute, n.x, n.y = true, float32(rng.Intn(160)-40), float32(rng.Intn(100)-30)
				}
				if rng.Intn(3) == 0 {
					n.width = float32(20 + rng.Intn(100))
				}
				if n.kind == 0 {
					n.overflow = rng.Intn(3)
					for range 1 + rng.Intn(4) {
						n.children = append(n.children, generate(depth-1))
					}
				}
				all = append(all, n)
				return n
			}
			var branches []*hitTestTree
			for range 4 {
				branches = append(branches, generate(3))
			}
			root := newView(func(cx *Cx) Element {
				d := Div().ID("root").Row().FlexWrap().Gap(6).Padding(4).SizeFull()
				for _, b := range branches {
					d.Child(Embed(b))
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 320, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			pick := func(kind int) *hitTestTree {
				for range 20 {
					if n := all[rng.Intn(len(all))]; kind < 0 || n.kind == kind {
						return n
					}
				}
				return nil
			}
			trees := make(map[string]*hitTestTree, len(all))
			for _, n := range all {
				trees[n.id] = n
			}
			var toasts []string
			var covered [9]int
			seenNames := [...]string{"modal", "pass-through", "toast", "scrolled", "hidden", "clipped", "overflowing", "link lines", "layer in scrolled"}
			var seen [len(seenNames)]int
			for step := range 160 {
				op := rng.Intn(len(covered))
				switch op {
				case 0:
					if n := pick(0); n != nil {
						update(h, n, func() { n.hidden = !n.hidden })
					}
				case 1:
					if n := pick(-1); n != nil {
						update(h, n, func() {
							n.absolute, n.x, n.y = !n.absolute || rng.Intn(2) == 0, float32(rng.Intn(160)-40), float32(rng.Intn(100)-30)
						})
					}
				case 2:
					if n := pick(0); n != nil {
						update(h, n, func() { n.layer = rng.Intn(4) })
					}
				case 3:
					h.do(func() {
						f := h.w.presented
						if len(f.scrollers) != 0 {
							s := f.scrollers[rng.Intn(len(f.scrollers))]
							(&Cx{w: h.w, view: root}).ScrollTo(s.id, float32(rng.Intn(80)), ScrollOptions{})
						}
					})
				case 4:
					if n := pick(-1); n != nil {
						update(h, n, func() { n.text = fmt.Sprint("text ", step, strings.Repeat(" more", rng.Intn(3))) })
					}
				case 5:
					h.do(func() {
						cx := &Cx{w: h.w, view: root}
						if len(toasts) != 0 && rng.Intn(2) == 0 {
							cx.DismissToast(toasts[0])
							toasts = toasts[1:]
						} else {
							toasts = append(toasts, cx.Toast(Toast{Text: fmt.Sprint("toast ", step), Duration: -1, Action: "Undo", OnAction: func(cx *Cx) {}}))
						}
					})
				case 6:
					h.MoveAt(float32(rng.Intn(420)), float32(rng.Intn(320)))
				case 7:
					if n := pick(-1); n != nil {
						update(h, n, func() { n.width = float32(rng.Intn(4) * 40) })
					}
				case 8:
					// Open a layer on a container in a scroll container,
					// then scroll it: the layer root's anchor moves with
					// the content, its space does not (D3590).
					var id string
					var n *hitTestTree
					h.do(func() {
						f := h.w.presented
						var scrollers []*node
						for _, s := range f.scrollers {
							if s.scrollSpanY() > 0 {
								scrollers = append(scrollers, s)
							}
						}
						if len(scrollers) == 0 {
							return
						}
						s := scrollers[rng.Intn(len(scrollers))]
						var in []*hitTestTree
						for _, c := range frameNodes(f) {
							if t := trees[c.id[strings.LastIndexByte(c.id, '/')+1:]]; t != nil && t.kind == 0 && !c.hidden && f.contains(s, c) {
								in = append(in, t)
							}
						}
						if len(in) != 0 {
							id, n = s.id, in[rng.Intn(len(in))]
						}
					})
					if n != nil {
						update(h, n, func() { n.layer = 1 + rng.Intn(3) })
						h.do(func() { (&Cx{w: h.w, view: root}).ScrollTo(id, float32(10+rng.Intn(70)), ScrollOptions{}) })
					}
				}
				covered[op]++
				noErrors(t, h)
				var err error
				h.do(func() {
					f := h.w.presented
					var has [len(seen)]bool
					has[0] = f.modal != nil
					for _, n := range frameNodes(f) {
						has[1] = has[1] || (n.layer != nil && n.layer.passThrough)
						has[2] = has[2] || f.inToast(n)
						has[3] = has[3] || n.scroll.Y != 0
						has[4] = has[4] || n.hidden
						has[5] = has[5] || (n.style.overflowY != overflowVisible && n.bounds.Intersect(n.clip) != n.bounds)
						if p := f.parent(n); p != nil && p.layer == nil && n.bounds.Width > 0 && n.bounds.Intersect(p.bounds) != n.bounds {
							has[6] = true
						}
						has[7] = has[7] || len(n.hits) > 1
						// A layer root anchored in scrolled content: its
						// space does not follow the anchor's (D3590).
						for a := f.parent(n); n.layer != nil && a != nil && !has[8]; a = f.parent(a) {
							has[8] = a.scrollable && a.list == nil && a.scroll != (Point{})
						}
					}
					for i, ok := range has {
						if ok {
							seen[i]++
						}
					}
					if err = checkHitIndex(f, rng); err != nil {
						return
					}
					for y := float32(-1); y < f.height+1; y += 7 {
						for x := float32(-1); x < f.width+1; x += 7 {
							p := Point{x, y}
							if got, want := f.hitTest(p), referenceHit(f, p); got != want {
								err = fmt.Errorf("hit at %v: %s, scan finds %s", p, nodeName(got), nodeName(want))
								return
							}
						}
					}
				})
				if err != nil {
					t.Fatalf("step %d operation %d: %v", step, op, err)
				}
			}
			t.Logf("operations %v; frames with %v %v", covered, seenNames, seen)
			for i, n := range seen {
				if n == 0 {
					t.Fatalf("no frame had %s: %v", seenNames[i], seen)
				}
			}
		})
	}
}
