package ui

import (
	"math"
	"math/bits"
	"slices"
)

// rowHeights keeps the row heights of a List with EstimatedRowHeight
// across frames (in the list's elemState).
//
// Heights are measured from the layout of the rows that were built and
// cached by row key; other rows count as the estimate. A Fenwick tree
// supports height updates, prefix sums and viewport lookup in O(log n).
// Reconcile measured keys only when the model structure may have changed.
type rowHeights struct {
	est        float32
	width      float32 // row width the heights were measured at
	key        string  // listSpec.layoutKey the heights were measured with
	fontGen    uint64  // font system generation the heights were measured with
	scale      float32
	textScale  float32
	ts         textStyle // inherited text layout style when heights were measured
	byKey      map[string]rowMeasure
	src        any // ListElement, immutable Table output, or model notifier
	structure  uint64
	n          int
	h          []float32 // height of each row: measured, or est
	top        []float64 // top[i] sums the rows in [i-lowbit(i), i)
	scan       uint32    // stamp of the last full scan
	hasHeader  bool      // whether SectionHeaders was set on the last sync
	hasUnfixed bool      // whether any built row opted into system TextScale inside a fixed List
	// anchor is the first visible row of the last build pass; the next
	// pass shifts the scroll offset by how far it moved, so measuring rows
	// above the viewport does not move what is shown.
	anchor rowAnchor
}

type rowMeasure struct {
	h      float32
	idx    int // row index where the key was last seen
	scan   uint32
	header bool
}

// rowAnchor is the first visible row (by key) and its offset; when the
// list was scrolled to its end, also the content height then.
type rowAnchor struct {
	key string // "" for none
	top float64
	// The end: kept while the row count and the scroll offset stay the
	// same (rows appended or a scroll away do not follow the end; lists
	// that should use StickToBottom).
	end    bool
	n      int
	height float64
	y      float32
}

// builtRow is a row built in the current pass, measured after layout. It
// holds the row's index in the list content's children rather than the node:
// place can replace a shared row with a copy (see placeShared), and the frame
// must not keep the presented frame's node.
type builtRow struct {
	i, c int
	key  string
}

// reset drops all measurements.
func (r *rowHeights) reset(est float32) {
	r.est = est
	clear(r.byKey)
	for i := range r.h {
		r.h[i] = est
		j := i + 1
		r.top[j] = float64(j&-j) * float64(est)
	}
}

func (l *ListElement[T]) rowSnapshotID() any {
	if m, ok := any(l.model).(immutableRowSnapshot); ok {
		return m.rowSnapshotID()
	}
	return nil
}

func (l *ListElement[T]) rowModelNotifier() *ModelNotifier {
	if m, ok := l.model.(observableListModel); ok {
		return m.modelNotifier()
	}
	return nil
}

func (l *ListElement[T]) sliceRows() bool {
	_, ok := l.model.(sliceModel[T])
	return ok
}

// Table lowers to a fresh List even when its declaring Render or Build
// output was retained. Give a Slice the same lifetime as a direct List.
// New outputs (including in-place reorders), dynamic row builders and
// arbitrary unversioned models must still reconcile keys.
func (b *builder) tableRowSource(n *node) {
	s := n.list
	if b.dynamicLower() || b.localCallbackGen != 0 || !s.src.(interface{ sliceRows() bool }).sliceRows() {
		return
	}
	if out := b.outputPeak(n.owner); out != 0 {
		s.src = out
	}
}

// sync derives the per-row heights for the list's current model.
func (r *rowHeights) sync(s *listSpec) {
	if r.byKey == nil {
		r.byKey = map[string]rowMeasure{}
	}
	var anchor rowMeasure
	var restore bool
	if s.est != r.est {
		// Rounding the estimate at a new display scale invalidates the
		// cache before keepAnchor runs. Preserve the key's index hint and
		// provisional height so even a tall, partially visible row is built.
		anchor, restore = r.byKey[r.anchor.key]
		r.reset(s.est)
	}
	src, hasHeader := s.src, s.isHeader != nil
	var structure uint64
	if l, ok := src.(immutableRowSnapshot); ok {
		if id := l.rowSnapshotID(); id != nil {
			src = id
		}
	}
	if src == s.src {
		if l, ok := src.(interface{ rowModelNotifier() *ModelNotifier }); ok {
			if m := l.rowModelNotifier(); m != nil {
				structure = m.structVer
				// Table creates a fresh List on every build. Its order belongs
				// to the model, but header identity can depend on a new closure.
				if !hasHeader {
					src = m
				}
			}
		}
	}
	if hasHeader != r.hasHeader || src != r.src || structure != r.structure || s.n != r.n {
		r.remap(s)
		r.src, r.structure, r.hasHeader = src, structure, hasHeader
	}
	if restore {
		if i := s.indexOf(r.anchor.key, anchor.idx); i >= 0 && s.isHeaderRow(i) == anchor.header {
			r.measure(i, r.anchor.key, anchor.header, anchor.h)
		}
	}
}

// remap re-derives the per-index heights for a model that may have
// changed.
func (r *rowHeights) remap(s *listSpec) {
	n, old := s.n, r.n
	// Keys are unique: when every measured key is still at its index and
	// header identity, no other row is measured and only rows at the end
	// can have changed.
	moved := false
	for k, m := range r.byKey {
		if m.idx >= n || s.key(m.idx) != k || m.header != s.isHeaderRow(m.idx) {
			moved = true
			break
		}
	}
	r.h = resize(r.h, n)
	r.top = resize(r.top, n+1)
	r.n = n
	if !moved {
		for i := old; i < n; i++ {
			r.h[i] = r.est
		}
		r.buildSums(old)
		return
	}
	r.scan++
	for i := range n {
		k := s.key(i)
		h := s.isHeaderRow(i)
		if m, ok := r.byKey[k]; ok && m.header == h {
			m.idx, m.scan = i, r.scan
			r.byKey[k] = m
			r.h[i] = m.h
		} else {
			r.h[i] = r.est
		}
	}
	for k, m := range r.byKey {
		if m.scan != r.scan {
			delete(r.byKey, k) // the row is gone or changed kind
		}
	}
	r.buildSums(0)
}

func resize[S ~[]E, E any](s S, n int) S {
	if n > len(s) {
		s = slices.Grow(s, n-len(s))
	}
	return s[:n]
}

// buildSums assembles new nodes from their complete subtrees. Building
// the entire tree is linear; appending leaves existing nodes untouched.
func (r *rowHeights) buildSums(start int) {
	for i := start + 1; i <= r.n; i++ {
		sum := float64(r.h[i-1])
		for j := i - 1; j > i&(i-1); j &= j - 1 {
			sum += r.top[j]
		}
		r.top[i] = sum
	}
}

func (r *rowHeights) prefix(i int) float64 {
	var sum float64
	for ; i > 0; i &= i - 1 {
		sum += r.top[i]
	}
	return sum
}

// at finds the longest prefix ending at or before y, descending one
// level per bit. Zero-height rows are skipped, as in an upper bound.
func (r *rowHeights) at(y float32) int {
	i, sum := 0, float64(0)
	for step := 1 << bits.Len(uint(r.n)) >> 1; step > 0; step >>= 1 {
		if j := i + step; j <= r.n && sum+r.top[j] <= float64(y) {
			i, sum = j, sum+r.top[j]
		}
	}
	return i
}

// uniformOffset returns the content offset that shows the row at offset f
// at the same place when every row is h tall.
func (r *rowHeights) uniformOffset(f, h float32) float32 {
	if f <= 0 || r.n == 0 {
		return f
	}
	i := r.at(f)
	if i >= r.n {
		return float32(r.n)*h + f - float32(r.prefix(r.n))
	}
	return float32(i)*h + min(f-float32(r.prefix(i)), h)
}

// measure records the laid-out height of row i; it reports whether the
// row's height changed.
func (r *rowHeights) measure(i int, key string, header bool, h float32) bool {
	r.byKey[key] = rowMeasure{h: h, idx: i, scan: r.scan, header: header}
	if absDiff(r.h[i], h) <= 0.01 {
		return false
	}
	delta := float64(h) - float64(r.h[i])
	r.h[i] = h
	for j := i + 1; j <= r.n; j += j & -j {
		r.top[j] += delta
	}
	return true
}

// keepAnchor shifts the scroll offset by how far the anchor moved since
// it was recorded (rows above it measured, inserted or removed). Its
// return value is that change in scroll coordinates, including the sign
// of a reverse list.
func (r *rowHeights) keepAnchor(st *elemState, fl listFlow) float32 {
	a := r.anchor
	r.anchor = rowAnchor{}
	var d float64
	if a.end && a.n == r.n && st.scroll.Y == a.y {
		d = r.prefix(r.n) - a.height
	} else if m, ok := r.byKey[a.key]; ok && a.key != "" {
		d = r.prefix(m.idx) - a.top
	}
	if d == 0 {
		return 0
	}
	old := st.scroll.Y
	y := fl.scroll(fl.offset(old) + float32(d))
	st.setScrollY(y)
	return y - old
}

func listTextStyleEqual(a, b textStyle) bool {
	return a.size == b.size &&
		a.lineHeight == b.lineHeight &&
		a.maxLines == b.maxLines &&
		a.weight == b.weight &&
		a.lang == b.lang &&
		a.family == b.family &&
		a.truncate == b.truncate &&
		a.overflowWrap == b.overflowWrap &&
		a.overflowWrapSet == b.overflowWrapSet &&
		a.fixedTextScale == b.fixedTextScale &&
		a.layoutDirection == b.layoutDirection
}

// measureRows records the heights of the rows built for list l and the
// anchor row for the next pass. Rows that change height trigger relayout.
func (b *builder) measureRows(l *node) {
	// This runs after layout; List lowering already excludes construction reuse.
	spec, st := l.list, b.w.states[l.id]
	r := spec.rows
	if r == nil || st == nil || l.isHidden() || len(l.children) == 0 || l.children[0].bounds.Width <= 0 {
		return
	}
	// Sizes in layout units: a ContentTransform around the list scales bounds.
	content := b.tree.Layout(l.children[0].lid).Size
	// The first visible row as placed (the row the previous pass showed
	// first), unless the list is at its start: rows inserted at the top
	// then show, as in CSS scroll anchoring. At the end, the end. (Rows
	// taller than estimated can overflow the content until they are
	// measured, so the end is the content height, not the scroll range.)
	fl := listFlowOf(l)
	f, vp := fl.offset(st.scroll.Y), l.viewport(b.scale).Height
	r.anchor = rowAnchor{}
	if f > -fl.padS {
		for _, row := range spec.built {
			top := r.prefix(row.i)
			if top+float64(r.h[row.i]) > float64(f) && top < float64(f+vp) {
				r.anchor.key, r.anchor.top = row.key, top
				break
			}
		}
	}
	height := r.prefix(r.n)
	if end := height + float64(fl.padE); end+float64(fl.padS) > float64(vp) && float64(f+vp) >= end-1 {
		r.anchor.end, r.anchor.n, r.anchor.height, r.anchor.y = true, r.n, height, st.scroll.Y
	}
	var fontGen uint64
	if b.fonts != nil {
		fontGen = b.fonts.Generation()
	}
	changed := false
	layoutTS := b.effectiveTextScale()
	tsScale := l.ts.effectiveScale(layoutTS)
	if r.hasUnfixed {
		tsScale = layoutTS
	}
	if w := content.Width; w != r.width || spec.layoutKey != r.key || fontGen != r.fontGen ||
		b.scale != r.scale || tsScale != r.textScale || !listTextStyleEqual(l.ts, r.ts) {
		// Wrapped text or font metrics: any height may have changed.
		changed = len(r.byKey) > 0
		r.width, r.key, r.fontGen, r.scale, r.textScale, r.ts = w, spec.layoutKey, fontGen, b.scale, tsScale, l.ts
		r.hasUnfixed = false
		r.reset(r.est)
	}
	for _, row := range spec.built {
		rowNode := l.children[0].children[row.c]
		if l.ts.fixedTextScale && !r.hasUnfixed && nodeTreeHasUnfixedTextScale(rowNode) {
			r.hasUnfixed = true
			r.textScale = layoutTS
		}
		changed = r.measure(row.i, row.key, spec.isHeaderRow(row.i), b.tree.Layout(rowNode.lid).Size.Height) || changed
	}
	if changed {
		spec.heightChanged = true
		b.relayout = true
	}
}

// rowTop returns the offset of row i in the list content (i == n: the
// content height).
func (s *listSpec) rowTop(i int) float32 {
	if s.rows != nil {
		return float32(s.rows.prefix(i))
	}
	return float32(i) * s.rowH
}

// rowAt returns the row index at content offset y (clamped for uniform rows so virtualRowWindow cannot wrap).
func (s *listSpec) rowAt(y float32) int {
	if s.rows != nil {
		return s.rows.at(y)
	}
	q := float64(y) / float64(s.rowH)
	if !(q > -3) {
		return -3
	}
	limit := math.MaxInt
	if s.n < math.MaxInt-2 {
		limit = s.n + 2
	}
	if q >= float64(limit) {
		return limit
	}
	return int(q)
}

func nodeTreeHasUnfixedTextScale(n *node) bool {
	if n == nil {
		return false
	}
	if !n.ts.fixedTextScale {
		return true
	}
	for _, c := range n.children {
		if nodeTreeHasUnfixedTextScale(c) {
			return true
		}
	}
	return false
}

// listFlow maps a List's scroll offset to row offsets. Rows are laid out
// from row 0 at offset 0 after the start padding: downward, or upward from
// the bottom with ColumnReverse (as a ColumnReverse Div's children are),
// whose scroll offsets run from 0 (the bottom) to negative values.
type listFlow struct {
	reverse    bool
	padS, padE float32 // padding on row 0's side and on the other
}

func listFlowOf(n *node) listFlow {
	top, bottom := n.style.padding[0], n.style.padding[2]
	if n.style.direction == dirColumnReverse {
		return listFlow{reverse: true, padS: bottom, padE: top}
	}
	return listFlow{padS: top, padE: bottom}
}

// offset returns the row offset at the top (or, reversed, the bottom) of
// the viewport for scroll offset y.
func (fl listFlow) offset(y float32) float32 {
	if fl.reverse {
		return -y - fl.padS
	}
	return y - fl.padS
}

// scroll is the inverse of offset.
func (fl listFlow) scroll(f float32) float32 {
	if fl.reverse {
		return -(f + fl.padS)
	}
	return f + fl.padS
}

// virtualRowWindow includes two prebuilt rows before and after the viewport.
func virtualRowWindow(top, bottom, count int) (first, last int) {
	if count <= 0 {
		return 0, -1
	}
	if top > 2 {
		first = top - 2
	}
	if bottom < count-3 {
		return first, max(-1, bottom+2)
	}
	return first, count - 1
}

func (fl listFlow) reveal(y, vp, top, bottom float32, first, last bool) float32 {
	if first {
		top -= fl.padS
	}
	if last {
		bottom += fl.padE
	}
	f := fl.offset(y)
	if top < f {
		f = top
	} else if bottom > f+vp {
		f = min(top, bottom-vp) // a row taller than the viewport shows its start
	}
	return fl.scroll(max(-fl.padS, f))
}
