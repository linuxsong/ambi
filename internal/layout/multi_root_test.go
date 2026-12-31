package layout

import (
	"slices"
	"strings"
	"testing"
)

func TestMultiRootCacheIsolation(t *testing.T) {
	tree := NewTree()
	var m1, m2, m3 int
	mkLeaf := func(counter *int, w, h *float32) NodeID {
		return tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			*counter++
			return Size[float32]{Width: *w, Height: *h}
		}))
	}

	w1, h1 := float32(40), float32(20)
	w2, h2 := float32(60), float32(30)
	w3, h3 := float32(80), float32(40)

	l1 := mkLeaf(&m1, &w1, &h1)
	l2 := mkLeaf(&m2, &w2, &h2)
	l3 := mkLeaf(&m3, &w3, &h3)

	s1 := DefaultStyle()
	s1.AlignItems = AlignItemsStart
	r1 := tree.NewNode(s1, l1)
	r2 := tree.NewNode(s1, l2)
	r3 := tree.NewNode(s1, l3)

	a1 := definiteAvailable(200, 100)
	a2 := definiteAvailable(300, 120)
	a3 := definiteAvailable(400, 140)
	o1 := Options{RoundingScale: 1}
	o2 := Options{RoundingScale: 2}
	o3 := Options{RoundingScale: 0}

	mustCompute(t, tree, r1, a1, o1)
	gen1 := tree.Generation()
	mustCompute(t, tree, r2, a2, o2)
	mustCompute(t, tree, r3, a3, o3)
	gen3 := tree.Generation()

	if len(tree.roots) != 3 {
		t.Fatalf("len(tree.roots) = %d, want 3", len(tree.roots))
	}

	// Mutating and recomputing r2 must not measure r1 or r3 or invalidate their caches.
	m1Before, m3Before := m1, m3
	w2 = 90
	tree.MarkDirty(l2)
	writesBefore := tree.layoutWrites
	mustCompute(t, tree, r2, a2, o2)
	if m1 != m1Before || m3 != m3Before {
		t.Fatalf("r2 compute touched other roots: m1 %d->%d, m3 %d->%d", m1Before, m1, m3Before, m3)
	}
	if tree.layoutWrites == writesBefore {
		t.Fatal("expected r2 mutation to perform layout writes")
	}

	// Steady repeat on r1 performs zero measures and zero layout writes.
	m1Before = m1
	writesBefore = tree.layoutWrites
	mustCompute(t, tree, r1, a1, o1)
	if (!layoutCheckEnabled && m1 != m1Before) || tree.layoutWrites != writesBefore {
		t.Fatalf("steady r1 recomputed: m1 %d->%d, writes %d->%d", m1Before, m1, writesBefore, tree.layoutWrites)
	}
	if tree.ChangedSince(r1, gen1) || tree.ChangedSince(l1, gen1) {
		t.Fatal("r1 should remain unchanged after r2 updates")
	}
	if !tree.ChangedSince(r3, gen3) {
		t.Fatal("unrounded r3 must report ChangedSince true")
	}
	expectSize(t, tree, l1, 40, 20)
	expectSize(t, tree, l2, 90, 30)
	expectSize(t, tree, l3, 80, 40)

	// Full recompute of r1 due to available size change preserves r2's cache.
	m2Before := m2
	mustCompute(t, tree, r1, definiteAvailable(250, 100), o1)
	m2AfterR1 := m2
	writesBeforeR2 := tree.layoutWrites
	mustCompute(t, tree, r2, a2, o2)
	if m2AfterR1 != m2Before || (!layoutCheckEnabled && m2 != m2AfterR1) || tree.layoutWrites != writesBeforeR2 {
		t.Fatalf("r1 full recompute evicted r2 cache: m2 %d->%d->%d, writes %d->%d",
			m2Before, m2AfterR1, m2, writesBeforeR2, tree.layoutWrites)
	}
}

func TestNodeErrIsolationSelfHealAndOverwrite(t *testing.T) {
	t.Run("isolation and PrepareLeafReuse", func(t *testing.T) {
		tree := NewTree()
		l1 := tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 15))
		r1 := tree.NewNode(DefaultStyle(), l1)
		l2 := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 10))
		r2 := tree.NewNode(DefaultStyle(), l2)
		avail, opts := definiteAvailable(200, 100), Options{RoundingScale: 1}
		mustCompute(t, tree, r1, avail, opts)
		mustCompute(t, tree, r2, avail, opts)

		bad := DefaultStyle()
		bad.GridAutoRows = NewGridAutoTracks(TrackLength(-1))
		tree.SetStyle(l2, bad)

		err := tree.Compute(r2, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "GridAutoRows") {
			t.Fatalf("Compute(r2) err = %v, want GridAutoRows error", err)
		}
		if err := tree.Compute(r1, avail, opts); err != nil {
			t.Fatalf("Compute(r1) blocked by r2 error: %v", err)
		}
		if !tree.PrepareLeafReuse(l1, r1, avail, opts, true) {
			t.Fatal("PrepareLeafReuse(l1, r1) blocked by r2 error")
		}
		if tree.PrepareLeafReuse(l2, r2, avail, opts, true) {
			t.Fatal("PrepareLeafReuse(l2, r2) should be blocked by r2 error")
		}
		if tree.err != nil {
			t.Fatalf("node-scoped error polluted tree.err: %v", tree.err)
		}
	})

	t.Run("no-op early-return self-heal", func(t *testing.T) {
		tree := NewTree()
		a := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 10))
		b := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 10))
		s1 := DefaultStyle()
		s1.ToolbarItemKind = ToolbarItemFixed
		parent := tree.NewNode(s1, a, b)
		avail, opts := definiteAvailable(100, 50), Options{RoundingScale: 1}
		mustCompute(t, tree, parent, avail, opts)

		// SetStyle: S1 -> bad -> S1 (hits n.style == style early return).
		badStyle := DefaultStyle()
		badStyle.Padding.Top = Length(-2)
		tree.SetStyle(parent, badStyle)
		if err := tree.Compute(parent, avail, opts); err == nil {
			t.Fatal("expected style error")
		}
		tree.SetStyle(parent, s1)
		mustCompute(t, tree, parent, avail, opts)

		// SetToolbarItem: valid -> badKind -> valid (hits same-value early return).
		tree.SetToolbarItem(parent, ToolbarItemKind(99), 0)
		if err := tree.Compute(parent, avail, opts); err == nil {
			t.Fatal("expected toolbar error")
		}
		tree.SetToolbarItem(parent, ToolbarItemFixed, 0)
		mustCompute(t, tree, parent, avail, opts)

		// setChildren: [a,b] -> [a,a] -> [a,b] (hits slices.Equal early return).
		tree.SetChildren(parent, a, a)
		if err := tree.Compute(parent, avail, opts); err == nil {
			t.Fatal("expected duplicate child error")
		}
		tree.SetChildren(parent, a, b)
		mustCompute(t, tree, parent, avail, opts)

		// NewNode(s, invalid) -> SetChildren(id) (hits slices.Equal early return on nil/empty).
		orphan := tree.NewNode(DefaultStyle(), NodeID(999))
		if err := tree.Compute(orphan, avail, opts); err == nil {
			t.Fatal("expected missing child error")
		}
		tree.SetChildren(orphan)
		mustCompute(t, tree, orphan, avail, opts)
		if len(tree.nodeErrs) != 0 {
			t.Fatalf("expected nodeErrs map empty after self-heal, got %v", tree.nodeErrs)
		}
	})

	t.Run("NewNode bad then same SetStyle keeps error", func(t *testing.T) {
		tree := NewTree()
		avail, opts := definiteAvailable(100, 100), Options{RoundingScale: 1}
		bad := DefaultStyle()
		bad.Padding.Left = Length(-3)
		id := tree.NewNode(bad)
		tree.SetStyle(id, bad)
		err := tree.Compute(id, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "Padding.Left") {
			t.Fatalf("repeated SetStyle(bad) cleared error: %v", err)
		}
		// Same-value SetToolbarItem must also keep an invalid .style error.
		tree.SetToolbarItem(id, ToolbarItemFixed, 0)
		err = tree.Compute(id, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "Padding.Left") {
			t.Fatalf("same-value SetToolbarItem cleared invalid style error: %v", err)
		}
		tree.SetStyle(id, DefaultStyle())
		mustCompute(t, tree, id, avail, opts)

		// NewNode(bad1) -> SetStyle(bad2) -> SetStyle(bad1) must report bad1 again.
		bad2 := DefaultStyle()
		bad2.Size.Width = Length(-5)
		idSeq := tree.NewNode(bad)
		tree.SetStyle(idSeq, bad2)
		tree.SetStyle(idSeq, bad)
		err = tree.Compute(idSeq, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "Padding.Left") {
			t.Fatalf("NewNode(bad1)->SetStyle(bad2)->SetStyle(bad1) got %v, want Padding.Left", err)
		}
		// SetToolbarItemStyle follows the same early-return overwrite semantics.
		tree.SetStyle(idSeq, bad2)
		tree.SetToolbarItemStyle(idSeq, bad)
		err = tree.Compute(idSeq, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "Padding.Left") {
			t.Fatalf("NewNode(bad1)->SetStyle(bad2)->SetToolbarItemStyle(bad1) got %v, want Padding.Left", err)
		}
	})

	t.Run("cross-slot linkage and priority", func(t *testing.T) {
		tree := NewTree()
		avail, opts := definiteAvailable(100, 100), Options{RoundingScale: 1}

		// SetStyle clears stale .toolbar error, while SetToolbarItemStyle preserves it.
		id1 := tree.NewNode(DefaultStyle())
		tree.SetToolbarItem(id1, ToolbarItemKind(77), 0)
		tree.SetToolbarItemStyle(id1, DefaultStyle())
		err := tree.Compute(id1, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "invalid ToolbarItemKind 77") {
			t.Fatalf("SetToolbarItemStyle should preserve toolbar error, got %v", err)
		}
		tree.SetStyle(id1, DefaultStyle())
		mustCompute(t, tree, id1, avail, opts)

		// NewNode(badToolbarKind) repaired by SetToolbarItem clears .style error too.
		badTB := DefaultStyle()
		badTB.ToolbarItemKind = ToolbarItemKind(88)
		id2 := tree.NewNode(badTB)
		if err := tree.Compute(id2, avail, opts); err == nil {
			t.Fatal("expected NewNode badToolbarKind error")
		}
		tree.SetToolbarItem(id2, ToolbarItemFixed, 0)
		mustCompute(t, tree, id2, avail, opts)

		// NewNode(badToolbarKind + badPadding) repaired by SetToolbarItem must update
		// .style to the remaining badPadding error (matching a fresh oracle).
		badTBPad := DefaultStyle()
		badTBPad.ToolbarItemKind = ToolbarItemKind(88)
		badTBPad.Padding.Top = Length(-4)
		id2b := tree.NewNode(badTBPad)
		tree.SetToolbarItem(id2b, ToolbarItemFixed, 0)
		oracleStyle := badTBPad
		oracleStyle.ToolbarItemKind = ToolbarItemFixed
		oracle := NewTree()
		oracleID := oracle.NewNode(oracleStyle)
		err = tree.Compute(id2b, avail, opts)
		oracleErr := oracle.Compute(oracleID, avail, opts)
		if err == nil || oracleErr == nil || !strings.Contains(err.Error(), "Padding.Top") ||
			!strings.Contains(oracleErr.Error(), "Padding.Top") {
			t.Fatalf("expected Padding.Top after fixing ToolbarItemKind, got %v (oracle %v)", err, oracleErr)
		}
		// Returning to badTBPad via early-return SetStyle clears styleFromSet so
		// SetToolbarItem refreshes .style back to Padding.Top again.
		id2c := tree.NewNode(badTBPad)
		badOther := DefaultStyle()
		badOther.Size.Height = Length(-7)
		tree.SetStyle(id2c, badOther)
		tree.SetStyle(id2c, badTBPad)
		err = tree.Compute(id2c, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "invalid ToolbarItemKind 88") {
			t.Fatalf("expected badTBPad error restored on early return, got %v", err)
		}
		tree.SetToolbarItem(id2c, ToolbarItemFixed, 0)
		err = tree.Compute(id2c, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "Padding.Top") {
			t.Fatalf("expected style refreshed to Padding.Top after restore+toolbar fix, got %v", err)
		}

		// SetStyle(bad) on a valid node must NOT be swallowed by SetToolbarItem
		// (neither same-value early return nor mutating write branch).
		id4 := tree.NewNode(DefaultStyle())
		badSet := DefaultStyle()
		badSet.Gap.Height = Length(-2)
		tree.SetStyle(id4, badSet)
		tree.SetToolbarItem(id4, ToolbarItemFixed, 0)
		if err := tree.Compute(id4, avail, opts); err == nil || !strings.Contains(err.Error(), "Gap.Height") {
			t.Fatalf("same-value SetToolbarItem swallowed SetStyle error: %v", err)
		}
		tree.SetToolbarItem(id4, ToolbarItemCollapsible, 1)
		if err := tree.Compute(id4, avail, opts); err == nil || !strings.Contains(err.Error(), "Gap.Height") {
			t.Fatalf("mutating SetToolbarItem swallowed SetStyle error: %v", err)
		}
		tree.SetStyle(id4, DefaultStyle())
		mustCompute(t, tree, id4, avail, opts)

		// SetStyle(bad) after NewNode(badToolbarKind) sets styleFromSet=true, so
		// fixing ToolbarItemKind keeps the newer SetStyle error.
		id5 := tree.NewNode(badTB)
		tree.SetStyle(id5, badSet)
		tree.SetToolbarItem(id5, ToolbarItemFixed, 0)
		if err := tree.Compute(id5, avail, opts); err == nil || !strings.Contains(err.Error(), "Gap.Height") {
			t.Fatalf("SetToolbarItem overwrote newer SetStyle error: %v", err)
		}

		// Multiple slots on same node report style > toolbar > children.
		badBoth := DefaultStyle()
		badBoth.Padding.Right = Length(-1)
		id3 := tree.NewNode(badBoth, NodeID(888))
		tree.SetToolbarItem(id3, ToolbarItemKind(66), 0)
		if err := tree.Compute(id3, avail, opts); err == nil || !strings.Contains(err.Error(), "Padding.Right") {
			t.Fatalf("expected style error first, got %v", err)
		}
		// Repairing only toolbar leaves .style and .children.
		tree.SetToolbarItem(id3, ToolbarItemFixed, 0)
		if err := tree.Compute(id3, avail, opts); err == nil || !strings.Contains(err.Error(), "Padding.Right") {
			t.Fatalf("expected style error retained after toolbar fix, got %v", err)
		}
		// Repairing style exposes .children.
		tree.SetStyle(id3, DefaultStyle())
		if err := tree.Compute(id3, avail, opts); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("expected children error next, got %v", err)
		}
		tree.SetChildren(id3)
		mustCompute(t, tree, id3, avail, opts)
	})

	t.Run("same-slot overwrite matches fresh oracle", func(t *testing.T) {
		tree := NewTree()
		avail, opts := definiteAvailable(100, 100), Options{RoundingScale: 1}
		a := tree.NewNode(DefaultStyle())
		other := tree.NewNode(DefaultStyle())
		parent := tree.NewNode(DefaultStyle(), a)
		otherParent := tree.NewNode(DefaultStyle(), other)

		bad1 := DefaultStyle()
		bad1.Padding.Top = Length(-1)
		bad2 := DefaultStyle()
		bad2.Margin.Left = Length(0)
		bad2.Size.Width = Length(-5)
		tree.SetStyle(a, bad1)
		tree.SetStyle(a, bad2)
		err := tree.Compute(parent, avail, opts)

		oracle := NewTree()
		oracleNode := oracle.NewNode(bad2)
		oracleErr := oracle.Compute(oracleNode, avail, opts)
		if err == nil || oracleErr == nil || !strings.Contains(err.Error(), "Size.Width") || err.Error() != oracleErr.Error() {
			t.Fatalf("style overwrite mismatch: got %v, oracle %v", err, oracleErr)
		}
		tree.SetStyle(a, DefaultStyle())

		// Overwrite toolbar error.
		tree.SetToolbarItem(a, ToolbarItemKind(11), 0)
		tree.SetToolbarItem(a, ToolbarItemKind(22), 0)
		err = tree.Compute(parent, avail, opts)
		if err == nil || !strings.Contains(err.Error(), "invalid ToolbarItemKind 22") {
			t.Fatalf("toolbar overwrite got %v, want kind 22", err)
		}
		tree.SetToolbarItem(a, ToolbarItemFixed, 0)

		// Overwrite children errors across all 4 validation branches.
		tree.SetChildren(parent, NodeID(777))
		tree.SetChildren(parent, a, a)
		if err := tree.Compute(parent, avail, opts); err == nil || !strings.Contains(err.Error(), "duplicate child") {
			t.Fatalf("expected duplicate child overwrite, got %v", err)
		}
		tree.SetChildren(parent, parent)
		if err := tree.Compute(parent, avail, opts); err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("expected cycle overwrite, got %v", err)
		}
		// NewNode with reparent=false already-has-parent error.
		badParent := tree.NewNode(DefaultStyle(), other)
		if err := tree.Compute(badParent, avail, opts); err == nil || !strings.Contains(err.Error(), "already has a parent") {
			t.Fatalf("expected already has a parent error, got %v", err)
		}
		_ = otherParent
	})

	t.Run("Remove clears node error and invalid ID stays tree-level", func(t *testing.T) {
		tree := NewTree()
		avail, opts := definiteAvailable(100, 100), Options{RoundingScale: 1}
		bad := DefaultStyle()
		bad.Gap.Width = Length(-1)
		child := tree.NewNode(bad)
		root := tree.NewNode(DefaultStyle(), child)
		if err := tree.Compute(root, avail, opts); err == nil {
			t.Fatal("expected error from bad child")
		}
		tree.Remove(child)
		mustCompute(t, tree, root, avail, opts)
		if len(tree.nodeErrs) != 0 {
			t.Fatalf("Remove did not delete nodeErrs entry: %v", tree.nodeErrs)
		}

		tree.SetStyle(NodeID(999999), DefaultStyle())
		if tree.err == nil {
			t.Fatal("invalid NodeID should still set tree.err")
		}
		if err := tree.Compute(root, avail, opts); err == nil {
			t.Fatal("sticky tree.err should block Compute")
		}
	})
}

func TestComputePanicCrossRootIsolation(t *testing.T) {
	t.Run("reuse revalidate panic drops root state, clears subtree cache, and preserves other root", func(t *testing.T) {
		panicR1 := false
		var m1, m2 int
		w2 := float32(50)
		l1 := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			m1++
			if panicR1 {
				panic("boom in r1 revalidate")
			}
			return Size[float32]{Width: 40, Height: 20}
		})
		l2 := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			m2++
			return Size[float32]{Width: w2, Height: 20}
		})

		tree := NewTree()
		deep := tree.NewLeaf(DefaultStyle(), l1)
		cur := deep
		for range 4 {
			cur = tree.NewNode(DefaultStyle(), cur)
		}
		// Sibling branch c -> x sits shallower than deep so revalidate hits deep first
		// and panics before c's stale 20x20 cache is processed.
		xStyle := DefaultStyle()
		xStyle.Size = lengthSize(20, 20)
		x := tree.NewLeaf(xStyle, nil)
		c := tree.NewNode(DefaultStyle(), x)

		r1Style := DefaultStyle()
		r1Style.AlignItems = AlignItemsStart
		r1 := tree.NewNode(r1Style, c, cur)

		leaf2 := tree.NewLeaf(DefaultStyle(), l2)
		r2 := tree.NewNode(r1Style, leaf2)

		avail, opts := definiteAvailable(300, 200), Options{RoundingScale: 1}
		mustCompute(t, tree, r1, avail, opts)
		mustCompute(t, tree, r2, avail, opts)

		// Mutate x to 80x20 and mark both deep and leaf2 dirty; r1 panics mid-revalidate.
		xStyle.Size = lengthSize(80, 20)
		tree.SetStyle(x, xStyle)
		w2 = 75
		tree.MarkDirty(leaf2)
		tree.MarkDirty(deep)
		panicR1 = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = tree.Compute(r1, avail, opts)
		}()
		if recovered == nil {
			t.Fatal("expected panic during r1 revalidate")
		}
		panicR1 = false

		if tree.rootStateIndex(r1) >= 0 {
			t.Fatal("panicked r1 must not keep a reusable root slot")
		}
		for d, b := range tree.byDepth {
			if len(b) != 0 {
				t.Fatalf("byDepth[%d] leaked after panic: %v", d, b)
			}
		}
		if tree.nodes[c].cache.nonEmpty {
			t.Fatal("panicked r1 must invalidate stale cache on sibling branch c")
		}

		// Move c into r2: r2 must recompute c to 80x20 (not reuse stale 20x20 cache)
		// and also preserve leaf2's pending mutation.
		tree.SetChildren(r2, leaf2, c)
		mustCompute(t, tree, r2, avail, opts)
		expectSize(t, tree, leaf2, 75, 20)
		expectSize(t, tree, c, 80, 20)

		// Subsequent Compute(r1) must recompute cleanly (not reuse broken state).
		m1Before := m1
		mustCompute(t, tree, r1, avail, opts)
		if m1 == m1Before {
			t.Fatal("expected r1 to recompute after panic dropped its root slot")
		}
		expectSize(t, tree, deep, 40, 20)
	})

	t.Run("reuse computeRootLayout panic drops root state", func(t *testing.T) {
		panicNow := false
		var m int
		leaf := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			m++
			if panicNow {
				panic("boom in computeRootLayout")
			}
			return Size[float32]{Width: 30, Height: 12}
		})
		tree := NewTree()
		l := tree.NewLeaf(DefaultStyle(), leaf)
		s := DefaultStyle()
		s.AlignItems = AlignItemsStart
		r1 := tree.NewNode(s, l)
		avail, opts := definiteAvailable(200, 100), Options{RoundingScale: 1}
		mustCompute(t, tree, r1, avail, opts)

		// Mutate only r1's padding via public API: canReuse stays true, revalidate
		// clears r1 without calling Measure, and computeRootLayout misses l's cache
		// due to the narrower available width, triggering the panic there.
		padded := s
		padded.Padding = edges(Length(10))
		tree.SetStyle(r1, padded)
		panicNow = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = tree.Compute(r1, avail, opts)
		}()
		if recovered == nil {
			t.Fatal("expected panic in computeRootLayout")
		}
		panicNow = false
		if tree.rootStateIndex(r1) >= 0 {
			t.Fatal("panicked r1 must not keep a reusable root slot")
		}
		mBefore := m
		mustCompute(t, tree, r1, avail, opts)
		if m == mBefore {
			t.Fatal("expected r1 to recompute after computeRootLayout panic")
		}
		expectSize(t, tree, l, 30, 12)
	})

	t.Run("non-reuse panic marks subtree layoutChanged for reparent rounding", func(t *testing.T) {
		shouldPanic := false
		grandLeaf := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			if shouldPanic {
				panic("boom in non-reuse compute")
			}
			return Size[float32]{Width: 10.4, Height: 8.6}
		})

		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), grandLeaf)
		childStyle := DefaultStyle()
		childStyle.Padding = Rect[Dimension]{Left: Length(0.3), Top: Length(0.3), Right: Length(0), Bottom: Length(0)}
		child := tree.NewNode(childStyle, leaf)
		r1 := tree.NewNode(DefaultStyle(), child)

		r2Style := DefaultStyle()
		r2Style.Padding = Rect[Dimension]{Left: Length(0.4), Top: Length(0.4), Right: Length(0), Bottom: Length(0)}
		r2 := tree.NewNode(r2Style)

		mustCompute(t, tree, r1, definiteAvailable(200, 100), Options{RoundingScale: 1})
		mustCompute(t, tree, r2, definiteAvailable(200, 100), Options{RoundingScale: 1})

		// Trigger non-reuse (!canReuse via changed available size) and panic.
		shouldPanic = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = tree.Compute(r1, definiteAvailable(250, 100), Options{RoundingScale: 1})
		}()
		if recovered == nil {
			t.Fatal("expected panic in non-reuse Compute")
		}
		shouldPanic = false

		if !tree.nodes[child].layoutChanged || !tree.nodes[leaf].layoutChanged {
			t.Fatalf("defer did not restore layoutChanged: child=%v leaf=%v",
				tree.nodes[child].layoutChanged, tree.nodes[leaf].layoutChanged)
		}

		// Reparent child to r2 and compute r2; child & leaf must re-round cleanly.
		tree.SetChildren(r2, child)
		mustCompute(t, tree, r2, definiteAvailable(200, 100), Options{RoundingScale: 1})
		wantOrigin := float32(0.4) + float32(0.3)
		if got, ok := tree.UnroundedOrigin(leaf); !ok || got.X != wantOrigin || got.Y != wantOrigin {
			t.Fatalf("UnroundedOrigin(leaf) = (%+v, %v), want ((%v, %v), true)", got, ok, wantOrigin, wantOrigin)
		}
	})
}

func TestChangedSinceMultiRootAndTransitions(t *testing.T) {
	t.Run("scale 1 to 0 to InvalidateAll to 1", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(10.25, 4)
		leaf := tree.NewLeaf(s, nil)
		root := tree.NewNode(DefaultStyle(), leaf)
		avail := definiteAvailable(100, 100)

		mustCompute(t, tree, root, avail, Options{RoundingScale: 1})
		gen1 := tree.Generation()
		mustCompute(t, tree, root, avail, Options{RoundingScale: 0})
		gen2 := tree.Generation()
		tree.InvalidateAll()
		mustCompute(t, tree, root, avail, Options{RoundingScale: 1})
		gen3 := tree.Generation()

		if !tree.ChangedSince(leaf, gen1) || !tree.ChangedSince(leaf, gen2) || !tree.ChangedSince(root, gen2) {
			t.Fatal("expected ChangedSince true after 1 -> 0 -> InvalidateAll -> 1")
		}
		if tree.ChangedSince(leaf, gen3) {
			t.Fatal("expected ChangedSince false at current rounded generation")
		}
	})

	t.Run("cross-root unrounded to rounded and wrap root", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(12, 8)
		child := tree.NewLeaf(s, nil)
		r1 := tree.NewNode(DefaultStyle(), child)
		r2 := tree.NewNode(DefaultStyle())
		avail := definiteAvailable(100, 100)

		// Warm r1 at scale=1 so child.final is already 12x8, then compute r1 at
		// scale=0 and warm r2 at scale=1 so the reparent Compute hits all=false
		// with bit-identical final geometry and oldScale <= 0.
		mustCompute(t, tree, r1, avail, Options{RoundingScale: 1})
		mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
		genR1 := tree.Generation()
		if _, ok := tree.UnroundedOrigin(child); ok {
			t.Fatal("unrounded child must not report UnroundedOrigin")
		}
		mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})

		// Move child from unrounded r1 to already-cached rounded r2.
		tree.SetChildren(r2, child)
		mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
		genR2 := tree.Generation()
		if !tree.ChangedSince(child, genR1) {
			t.Fatal("child moved from scale=0 to scale=1 must report ChangedSince true")
		}
		if tree.ChangedSince(child, genR2) {
			t.Fatal("child should be unchanged at latest rounded generation")
		}

		// Wrap unrounded root in a new root computed with scale=1.
		r3 := tree.NewNode(DefaultStyle())
		mustCompute(t, tree, r3, avail, Options{RoundingScale: 0})
		genR3 := tree.Generation()
		outer := tree.NewNode(DefaultStyle(), r3)
		mustCompute(t, tree, outer, avail, Options{RoundingScale: 1})
		if !tree.ChangedSince(r3, genR3) {
			t.Fatal("wrapped root transitioning from scale=0 to scale=1 must report ChangedSince true")
		}
		if tree.canReuse(r3, avail, Options{RoundingScale: 0}) {
			t.Fatal("wrapped former root must not remain reusable")
		}
	})

	t.Run("other root scale 0 does not taint rounded root", func(t *testing.T) {
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Length(80), Length(24))
		c1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(120), Length(20)))
		r1 := tree.NewNode(tbStyle, c1)
		c2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(120), Length(20)))
		r2 := tree.NewNode(tbStyle, c2)
		avail := definiteAvailable(80, 24)

		mustCompute(t, tree, r1, avail, Options{RoundingScale: 1})
		gen1 := tree.Generation()
		mustCompute(t, tree, r2, avail, Options{RoundingScale: 0})

		if tree.ChangedSince(r1, gen1) || tree.ChangedSince(c1, gen1) {
			t.Fatal("r2 unrounded Compute tainted r1 ChangedSince")
		}
		if _, ok := tree.UnroundedOrigin(r1); !ok {
			t.Fatal("r1 should keep UnroundedOrigin")
		}
		if _, ok := tree.UnroundedOrigin(r2); ok {
			t.Fatal("r2 should not report UnroundedOrigin")
		}
		if !tree.Collapsed(c1) || !tree.Collapsed(c2) {
			t.Fatalf("Collapsed mismatch: c1=%v c2=%v", tree.Collapsed(c1), tree.Collapsed(c2))
		}
	})
}

func TestPrepareLeafReuseCrossRootAndErrors(t *testing.T) {
	tree := NewTree()
	leaf1 := tree.NewLeaf(DefaultStyle(), fixedMeasure(40, 20))
	r1 := tree.NewNode(DefaultStyle(), leaf1)

	tbLeaf2 := tree.NewLeaf(DefaultStyle(), fixedMeasure(90, 20))
	item2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(120), Length(24)), tbLeaf2)
	r2 := tree.NewNode(toolbarContainerStyle(Length(200), Length(32)), item2)

	avail, opts := definiteAvailable(200, 100), Options{RoundingScale: 1}
	mustCompute(t, tree, r1, avail, opts)
	mustCompute(t, tree, r2, avail, opts)

	// Fast path (soleInput=true) rejects foreign leaf without disturbing caches.
	if tree.PrepareLeafReuse(tbLeaf2, r1, avail, opts, true) {
		t.Fatal("fast path accepted leaf from another root")
	}
	// Slow path (toolbar overflow) rejects foreign leaf without clearing r2's cache path.
	if tree.PrepareLeafReuse(tbLeaf2, r1, avail, opts, false) {
		t.Fatal("slow path accepted leaf from another root")
	}
	if !tree.nodes[tbLeaf2].cache.finalLayoutEntry.ok || !tree.nodes[r2].cache.finalLayoutEntry.ok {
		t.Fatal("cross-root PrepareLeafReuse cleared r2 caches")
	}

	// Dirty node in r2 must not block PrepareLeafReuse for r1.
	tree.MarkDirty(tbLeaf2)
	if !tree.PrepareLeafReuse(leaf1, r1, avail, opts, true) {
		t.Fatal("r2 pending node blocked r1 PrepareLeafReuse")
	}
	if tree.PrepareLeafReuse(NodeID(999999), r1, avail, opts, true) {
		t.Fatal("invalid node must return false")
	}
	if tree.err == nil {
		t.Fatal("invalid NodeID in PrepareLeafReuse should set tree.err")
	}
}

func TestComputeChildSubtreeBackwardCompat(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
		measure:   fixedMeasure(30, 16),
		baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 12, HasFirst: true} },
	})
	rowStyle := DefaultStyle()
	rowStyle.AlignItems = AlignItemsBaseline
	rowStyle.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
	sub := tree.NewNode(rowStyle, leaf, tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{
		measure:   fixedMeasure(20, 20),
		baselines: func(Size[float32]) LeafBaselines { return LeafBaselines{First: 10, HasFirst: true} },
	}))
	pStyle := DefaultStyle()
	pStyle.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
	p := tree.NewNode(pStyle, sub)

	var m2 int
	leaf2 := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		m2++
		return Size[float32]{Width: 50, Height: 25}
	}))
	r2 := tree.NewNode(DefaultStyle(), leaf2)

	avail := definiteAvailable(200, 200)
	mustCompute(t, tree, p, avail, Options{RoundingScale: 1})
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
	m2Before := m2

	// Partial subtree Compute with scale > 0.
	genBefore := tree.Generation()
	mustCompute(t, tree, sub, definiteAvailable(80, 40), Options{RoundingScale: 1, RoundingOrigin: Point[float32]{X: 10, Y: 20}})
	if tree.Generation() != genBefore+1 {
		t.Fatalf("Generation() = %d, want %d", tree.Generation(), genBefore+1)
	}
	if tree.ChangedSince(sub, tree.Generation()) {
		t.Fatal("ChangedSince(sub, current gen) should be false for rounded partial Compute")
	}
	if !tree.ChangedSince(p, genBefore) {
		t.Fatal("ChangedSince(p, genBefore) should be true after partial Compute(sub)")
	}
	if got, ok := tree.UnroundedOrigin(sub); !ok || got.X != 10 || got.Y != 20 {
		t.Fatalf("UnroundedOrigin(sub) = (%+v, %v), want ((10, 20), true)", got, ok)
	}
	if tree.rootStateIndex(p) >= 0 {
		t.Fatal("parent root p must be evicted after partial Compute(sub)")
	}
	expectSize(t, tree, sub, 80, 40)

	// Partial subtree Compute with scale == 0.
	genBefore = tree.Generation()
	mustCompute(t, tree, sub, definiteAvailable(80, 40), Options{RoundingScale: 0})
	if tree.Generation() != genBefore+1 {
		t.Fatalf("Generation() = %d, want %d", tree.Generation(), genBefore+1)
	}
	if !tree.ChangedSince(sub, tree.Generation()) {
		t.Fatal("ChangedSince(sub, current gen) should be true after unrounded partial Compute")
	}
	if _, ok := tree.UnroundedOrigin(sub); ok {
		t.Fatal("unrounded partial Compute must clear sub roundScale")
	}

	// Recomputing p recovers full layout; r2 remains completely undisturbed.
	mustCompute(t, tree, p, avail, Options{RoundingScale: 1})
	expectSize(t, tree, p, 200, 200)
	m2AfterP := m2
	writesBeforeR2 := tree.layoutWrites
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
	if m2AfterP != m2Before || (!layoutCheckEnabled && m2 != m2AfterP) || tree.layoutWrites != writesBeforeR2 {
		t.Fatalf("partial Compute(sub) disturbed r2: m2 %d->%d->%d, writes %d->%d",
			m2Before, m2AfterP, m2, writesBeforeR2, tree.layoutWrites)
	}
}

func TestMultiRootReparentSteadyUnroundedIDReusePendingDedup(t *testing.T) {
	tree := NewTree()
	sLeaf := DefaultStyle()
	sLeaf.Size = lengthSize(15.25, 10.25)
	c := tree.NewLeaf(sLeaf, nil)
	r1 := tree.NewNode(DefaultStyle(), c)
	r2 := tree.NewNode(DefaultStyle())
	avail := definiteAvailable(100, 100)

	// Steady scale=0 hits O(1) markSubtreeUnrounded early return.
	mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
	mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 0})

	// ID reuse + duplicate pending entries across revalidate and invalidateSubtree.
	b := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 10))
	tree.SetChildren(r2, b)
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
	tree.MarkDirty(b)

	temp := tree.NewLeaf(DefaultStyle(), fixedMeasure(5, 5))
	tree.MarkDirty(temp)
	tree.Remove(temp)
	reused := tree.NewLeaf(DefaultStyle(), fixedMeasure(12, 6))
	if reused != temp {
		t.Fatalf("expected reused ID %d, got %d", temp, reused)
	}
	tree.SetChildren(r2, b, reused)
	tree.MarkDirty(reused)

	// Trigger r1 revalidate (keeps r2 pending items and deduplicates reused).
	mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
	seen := 0
	for _, id := range tree.pending {
		if id == reused {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("reused pending count after revalidate = %d, want 1 (pending=%v)", seen, tree.pending)
	}
	if !slices.Contains(tree.pending, b) {
		t.Fatalf("r2 pending node b dropped during r1 revalidate: pending=%v", tree.pending)
	}

	// Also verify compactPending dedup on non-reuse Compute(r1).
	tree.Remove(reused)
	reused2 := tree.NewLeaf(DefaultStyle(), fixedMeasure(12, 6))
	tree.SetChildren(r2, b, reused2)
	tree.MarkDirty(reused2)
	mustCompute(t, tree, r1, definiteAvailable(120, 100), Options{RoundingScale: 0})
	seen = 0
	for _, id := range tree.pending {
		if id == reused2 {
			seen++
		}
	}
	if seen != 1 || !slices.Contains(tree.pending, b) {
		t.Fatalf("compactPending failed: seen=%d pending=%v", seen, tree.pending)
	}

	// Cross-root reparent from r1(scale=0) to r2(scale=2).
	tree.SetChildren(r2, b, reused2, c)
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 2})
	expectSize(t, tree, c, 15.5, 10.5)

	// Verify steady multi-root allocations stay zero for both scale=1 and scale=0.
	mustCompute(t, tree, r1, avail, Options{RoundingScale: 1})
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
	if allocs := testing.AllocsPerRun(50, func() {
		mustCompute(t, tree, r1, avail, Options{RoundingScale: 1})
		mustCompute(t, tree, r2, avail, Options{RoundingScale: 1})
	}); allocs != 0 {
		t.Fatalf("steady scale=1 multi-root allocs = %v, want 0", allocs)
	}
	mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
	mustCompute(t, tree, r2, avail, Options{RoundingScale: 0})
	if allocs := testing.AllocsPerRun(50, func() {
		mustCompute(t, tree, r1, avail, Options{RoundingScale: 0})
		mustCompute(t, tree, r2, avail, Options{RoundingScale: 0})
	}); allocs != 0 {
		t.Fatalf("steady scale=0 multi-root allocs = %v, want 0", allocs)
	}
}

func BenchmarkMultiRootSteady(b *testing.B) {
	for _, tc := range []struct {
		name  string
		scale float32
	}{
		{name: "scale1", scale: 1},
		{name: "scale0", scale: 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			tree := NewTree()
			avail := definiteAvailable(400, 300)
			opts := Options{RoundingScale: tc.scale}
			mkRoot := func() NodeID {
				row := DefaultStyle()
				row.Gap.Width = Length(4)
				kids := make([]NodeID, 8)
				for i := range kids {
					kids[i] = tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 16))
				}
				return tree.NewNode(row, kids...)
			}
			r1, r2, r3 := mkRoot(), mkRoot(), mkRoot()
			if err := tree.Compute(r1, avail, opts); err != nil {
				b.Fatal(err)
			}
			if err := tree.Compute(r2, avail, opts); err != nil {
				b.Fatal(err)
			}
			if err := tree.Compute(r3, avail, opts); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := tree.Compute(r1, avail, opts); err != nil {
					b.Fatal(err)
				}
				if err := tree.Compute(r2, avail, opts); err != nil {
					b.Fatal(err)
				}
				if err := tree.Compute(r3, avail, opts); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
