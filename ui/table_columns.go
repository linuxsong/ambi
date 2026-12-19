package ui

import (
	"maps"
	"runtime"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/scene"
)

// tableColumnEngine holds the column configuration shared by tabular widgets.
type tableColumnEngine[T any] struct {
	tableID            string
	cols               []*TableColumn[T]
	sorts              []TableSort
	onSort             func(cx *Cx, sorts []TableSort)
	disableMultiSort   bool
	allowUnsort        bool
	maxSortColumns     int
	onResize           func(cx *Cx, columnID string, width float32)
	reorderableColumns bool
	columnOrder        []string
	onOrderChange      func(cx *Cx, ids []string)
	hiddenColumns      []string
	onVisibilityChange func(cx *Cx, columnID string, visible bool)
	columnMenu         bool
	columnContextMenu  func(cx *Cx, columnID string) []MenuItem
}

type tableColDrag struct {
	tableID  string
	headerID string
	columnID string
	canDrop  func(targetColID string, after bool) bool
}

type tableColumnLayout[T any] struct {
	rawCols  []*TableColumn[T]
	rawIDs   []string
	byID     map[string]*TableColumn[T]
	allOrder []string
	cols     []*TableColumn[T]
	hidden   map[string]bool
	sizes    []func(*DivElement)
	minTotal float32
	wrap     bool
	widthKey string
}

func (e *tableColumnEngine[T]) hasColumnMenu() bool {
	return e.columnMenu || e.columnContextMenu != nil
}

func (e *tableColumnEngine[T]) activeOrder(ts *tableState) []string {
	if e.columnOrder != nil {
		return e.columnOrder
	}
	return ts.order
}

func (e *tableColumnEngine[T]) activeHidden(ts *tableState) map[string]bool {
	if e.hiddenColumns == nil {
		return ts.hidden
	}
	if len(e.hiddenColumns) == 0 {
		return nil
	}
	hidden := make(map[string]bool, len(e.hiddenColumns))
	for _, id := range e.hiddenColumns {
		if id != "" {
			hidden[id] = true
		}
	}
	return hidden
}

func (e *tableColumnEngine[T]) needsFullPipeline(ts *tableState) bool {
	return e.reorderableColumns || e.hasColumnMenu() || e.columnOrder != nil ||
		len(ts.order) > 0 || e.hiddenColumns != nil || len(ts.hidden) > 0
}

func (e *tableColumnEngine[T]) resolveColumns(b *builder, ts *tableState) tableColumnLayout[T] {
	if !e.needsFullPipeline(ts) {
		return e.resolveFastColumns(b, ts)
	}
	rawCols := make([]*TableColumn[T], 0, len(e.cols))
	rawIDs := make([]string, 0, len(e.cols))
	byID := make(map[string]*TableColumn[T], len(e.cols))
	for _, c := range e.cols {
		if c == nil {
			continue
		}
		rawCols = append(rawCols, c)
		rawIDs = append(rawIDs, c.id)
		byID[c.id] = c
	}
	allOrder := mergeColumnOrder(e.activeOrder(ts), rawIDs)
	hidden := e.activeHidden(ts)
	visCols := resolveVisibleColumns(allOrder, byID, hidden)
	layout := buildColumnLayout(b, visCols, ts, e.onResize != nil, true)
	layout.rawCols = rawCols
	layout.rawIDs = rawIDs
	layout.byID = byID
	layout.allOrder = allOrder
	layout.hidden = hidden
	return layout
}

func (e *tableColumnEngine[T]) resolveFastColumns(b *builder, ts *tableState) tableColumnLayout[T] {
	return buildColumnLayout(b, e.cols, ts, e.onResize != nil, false)
}

func buildColumnLayout[T any](b *builder, cols []*TableColumn[T], ts *tableState, controlledResize, encodeID bool) tableColumnLayout[T] {
	layout := tableColumnLayout[T]{
		cols:  cols,
		sizes: make([]func(*DivElement), len(cols)),
	}
	for _, c := range cols {
		if c != nil && c.wrap {
			layout.wrap = true
			break
		}
	}
	var widthKey []byte
	for i, c := range cols {
		if c == nil {
			continue
		}
		w, flex, minW := c.width, c.flex, max(c.minW, 0)
		if override, ok := ts.previewWidthFor(b, c.id, controlledResize); ok {
			w, flex = override, 0
		}
		if flex > 0 {
			layout.sizes[i] = func(d *DivElement) { d.Grow(flex).Basis(0).Shrink(0).MinWidth(minW) }
			layout.minTotal += minW
		} else {
			w = max(w, minW)
			layout.sizes[i] = func(d *DivElement) { d.Width(w).Shrink(0) }
			layout.minTotal += w
		}
		if layout.wrap {
			widthKey = appendColumnWidthKey(widthKey, c, w, flex, minW, encodeID)
		}
	}
	if layout.wrap {
		layout.widthKey = string(widthKey)
	}
	return layout
}

func appendColumnWidthKey[T any](dst []byte, c *TableColumn[T], w, flex, minW float32, encodeID bool) []byte {
	if len(dst) > 0 {
		dst = append(dst, ';')
	}
	if encodeID {
		dst = strconv.AppendInt(dst, int64(len(c.id)), 10)
		dst = append(append(dst, ':'), c.id...)
		if c.wrap {
			dst = append(dst, 'W')
			dst = strconv.AppendInt(dst, int64(c.maxLines), 10)
		}
	}
	if flex > 0 {
		dst = strconv.AppendFloat(append(dst, 'f'), float64(flex), 'g', -1, 32)
		return strconv.AppendFloat(append(dst, '/'), float64(minW), 'g', -1, 32)
	}
	return strconv.AppendFloat(append(dst, 'w'), float64(w), 'g', -1, 32)
}

func mergeColumnOrder(preferred, rawIDs []string) []string {
	if len(rawIDs) == 0 {
		return nil
	}
	known := make(map[string]bool, len(rawIDs))
	for _, id := range rawIDs {
		known[id] = true
	}
	seen := make(map[string]bool, len(rawIDs))
	order := make([]string, 0, len(rawIDs))
	for _, id := range preferred {
		if known[id] && !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	for _, id := range rawIDs {
		if !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	return order
}

func resolveVisibleColumns[T any](order []string, byID map[string]*TableColumn[T], hidden map[string]bool) []*TableColumn[T] {
	if len(order) == 0 {
		return nil
	}
	vis := make([]*TableColumn[T], 0, len(order))
	for _, id := range order {
		c := byID[id]
		if c == nil {
			continue
		}
		if c.isHideable() && hidden[id] {
			continue
		}
		vis = append(vis, c)
	}
	// Never hide every column; keep at least the first column in order.
	if len(vis) == 0 {
		for _, id := range order {
			if c := byID[id]; c != nil {
				return []*TableColumn[T]{c}
			}
		}
	}
	return vis
}

func normalizeTableSorts(sorts []TableSort) []TableSort {
	if len(sorts) == 0 {
		return nil
	}
	out := make([]TableSort, 0, len(sorts))
	for _, s := range sorts {
		if s.ColumnID == "" {
			continue
		}
		if findTableSort(out, s.ColumnID) >= 0 {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func findTableSort(sorts []TableSort, columnID string) int {
	for i, s := range sorts {
		if s.ColumnID == columnID {
			return i
		}
	}
	return -1
}

func nextTableSorts(current []TableSort, columnID string, shift, multiSort, allowUnsort bool, maxCols int) ([]TableSort, bool) {
	if columnID == "" {
		return nil, false
	}
	if !shift || !multiSort {
		if len(current) == 1 && current[0].ColumnID == columnID {
			if !current[0].Descending {
				return []TableSort{{ColumnID: columnID, Descending: true}}, true
			}
			if allowUnsort {
				return nil, true
			}
		}
		return []TableSort{{ColumnID: columnID, Descending: false}}, true
	}
	idx := findTableSort(current, columnID)
	if idx < 0 {
		if maxCols > 0 && len(current) >= maxCols {
			return nil, false
		}
		next := make([]TableSort, len(current)+1)
		copy(next, current)
		next[len(current)] = TableSort{ColumnID: columnID, Descending: false}
		return next, true
	}
	next := slices.Clone(current)
	if !next[idx].Descending {
		next[idx].Descending = true
		return next, true
	}
	next = slices.Delete(next, idx, idx+1)
	if len(next) == 0 {
		return nil, true
	}
	return next, true
}

func formatSortFallbackText(s *Strings, desc bool, priority, total int) string {
	dirLabel := s.SortAscending
	if desc {
		dirLabel = s.SortDescending
	}
	if total > 1 {
		return s.SortPriority(dirLabel, priority)
	}
	return dirLabel
}

func columnDropAfter(localX, width float32, dir LayoutDirection) bool {
	if dir == LayoutDirectionRightToLeft {
		return localX < width/2
	}
	return localX >= width/2
}

func canMoveColumnRange[T any](order []string, byID map[string]*TableColumn[T], fromIdx, insertIdx int) bool {
	if fromIdx < 0 || fromIdx >= len(order) || insertIdx < 0 || insertIdx > len(order) {
		return false
	}
	src := byID[order[fromIdx]]
	if src == nil || !src.isMovable() {
		return false
	}
	lo, hi := insertIdx, fromIdx
	if insertIdx > fromIdx {
		lo, hi = fromIdx+1, insertIdx
	}
	for i := lo; i < hi; i++ {
		if c := byID[order[i]]; c != nil && !c.isMovable() {
			return false
		}
	}
	return true
}

func reorderColumnIDs[T any](order []string, byID map[string]*TableColumn[T], sourceID, targetID string, after bool) ([]string, bool) {
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return nil, false
	}
	fromIdx := slices.Index(order, sourceID)
	targetIdx := slices.Index(order, targetID)
	if fromIdx < 0 || targetIdx < 0 {
		return nil, false
	}
	insertIdx := targetIdx
	if after {
		insertIdx++
	}
	if !canMoveColumnRange(order, byID, fromIdx, insertIdx) {
		return nil, false
	}
	if fromIdx < insertIdx {
		insertIdx--
	}
	if insertIdx == fromIdx {
		return nil, false
	}
	next := make([]string, 0, len(order))
	next = append(next, order[:fromIdx]...)
	next = append(next, order[fromIdx+1:]...)
	return slices.Insert(next, insertIdx, sourceID), true
}

func isColumnHidden[T any](c *TableColumn[T], hidden map[string]bool) bool {
	return c == nil || (c.isHideable() && hidden[c.id])
}

func visibleColumnOrderChanged[T any](before, after []string, byID map[string]*TableColumn[T], hidden map[string]bool) bool {
	bi, ai := 0, 0
	for {
		for bi < len(before) && isColumnHidden(byID[before[bi]], hidden) {
			bi++
		}
		for ai < len(after) && isColumnHidden(byID[after[ai]], hidden) {
			ai++
		}
		if bi == len(before) || ai == len(after) {
			return (bi == len(before)) != (ai == len(after))
		}
		if before[bi] != after[ai] {
			return true
		}
		bi++
		ai++
	}
}

func reorderDraggedColumnIDs[T any](order []string, byID map[string]*TableColumn[T], hidden map[string]bool, sourceID, targetID string, after bool) ([]string, bool) {
	next, moved := reorderColumnIDs(order, byID, sourceID, targetID, after)
	if !moved || !visibleColumnOrderChanged(order, next, byID, hidden) {
		return nil, false
	}
	return next, true
}

func stepVisibleColumn[T any](visCols []*TableColumn[T], order []string, byID map[string]*TableColumn[T], colID string, dir int) ([]string, bool) {
	if dir != -1 && dir != 1 {
		return nil, false
	}
	idx := slices.IndexFunc(visCols, func(c *TableColumn[T]) bool { return c != nil && c.id == colID })
	if idx < 0 {
		return nil, false
	}
	neighborIdx := idx + dir
	if neighborIdx < 0 || neighborIdx >= len(visCols) {
		return nil, false
	}
	cur, neighbor := visCols[idx], visCols[neighborIdx]
	if cur == nil || neighbor == nil || !cur.isMovable() || !neighbor.isMovable() {
		return nil, false
	}
	return reorderColumnIDs(order, byID, colID, neighbor.id, dir > 0)
}

func (e *tableColumnEngine[T]) emitSort(cx *Cx, columnID string, shift bool) {
	if e.onSort == nil {
		return
	}
	next, changed := nextTableSorts(e.sorts, columnID, shift, !e.disableMultiSort, e.allowUnsort, e.maxSortColumns)
	if !changed {
		return
	}
	e.onSort(cx, next)
}

func (e *tableColumnEngine[T]) applyOrderChange(cx *Cx, ts *tableState, next []string) {
	if e.columnOrder == nil {
		ts.order = slices.Clone(next)
		cx.w.markDirty()
	}
	if e.onOrderChange != nil {
		e.onOrderChange(cx, slices.Clone(next))
	}
}

func (e *tableColumnEngine[T]) applyVisibilityChange(cx *Cx, ts *tableState, colID string, visible bool, layout tableColumnLayout[T]) {
	c := layout.byID[colID]
	if c == nil || !c.isHideable() {
		return
	}
	if !visible && len(layout.cols) <= 1 {
		return
	}
	if e.hiddenColumns == nil {
		if !visible {
			if ts.hidden == nil {
				ts.hidden = make(map[string]bool)
			}
			ts.hidden[colID] = true
		} else {
			delete(ts.hidden, colID)
		}
		cx.w.markDirty()
	}
	if e.onVisibilityChange != nil {
		e.onVisibilityChange(cx, colID, visible)
	}
}

func (e *tableColumnEngine[T]) applyResetColumns(cx *Cx, ts *tableState, layout tableColumnLayout[T]) {
	var revealIDs []string
	if e.onVisibilityChange != nil {
		for _, c := range layout.rawCols {
			if c.isHideable() && layout.hidden[c.id] {
				revealIDs = append(revealIDs, c.id)
			}
		}
	}
	var rawIDs []string
	if e.onOrderChange != nil {
		rawIDs = slices.Clone(layout.rawIDs)
	}
	// Reset internal state before invoking potentially re-entrant callbacks.
	clear(ts.widths)
	ts.order = nil
	ts.hidden = nil
	ts.drag = tableResize{}
	cx.w.markDirty()
	if e.onOrderChange != nil {
		e.onOrderChange(cx, rawIDs)
	}
	if e.onVisibilityChange != nil {
		for _, id := range revealIDs {
			e.onVisibilityChange(cx, id, true)
		}
	}
}

func (e *tableColumnEngine[T]) isHeaderInteractive(c *TableColumn[T]) bool {
	if c == nil {
		return false
	}
	return e.reorderableColumns || e.hasColumnMenu() || (c.sortable && e.onSort != nil)
}

func (e *tableColumnEngine[T]) buildHeaderRow(b *builder, ts *tableState, layout tableColumnLayout[T], rowH float32) *DivElement {
	th := b.th
	header := Div().ID("header").Role(RoleRow).Row().Height(rowH).Shrink(0).Background(th.Surface).
		TextColor(th.TextMuted).TextRole(TextRoleCaption).Bold()
	headerID := joinID(e.tableID, "header")
	var navIDs []string
	for _, c := range layout.cols {
		if e.isHeaderInteractive(c) {
			navIDs = append(navIDs, c.id)
		}
	}
	if len(navIDs) > 0 {
		header.ownAttrs().roving = rovingAttrHeader
	}
	for i, c := range layout.cols {
		if c == nil {
			continue
		}
		header.Child(e.headerCell(b, headerID, c, ts, layout, layout.sizes[i], navIDs))
	}
	return header
}

func (e *tableColumnEngine[T]) headerCell(b *builder, headerID string, c *TableColumn[T], ts *tableState, layout tableColumnLayout[T], size func(*DivElement), navIDs []string) *DivElement {
	th := b.th
	h := Div().ID(c.id).Role(RoleColumnHeader).Label(c.title).Row().AlignItems(Center).Gap(4).PaddingX(8).
		JustifyContent(c.align).
		Child(Text(c.title).Truncate().MinWidth(0))
	size(h)
	e.applyHeaderSortIndicator(b, h, c.id)
	if c.sortable && e.onSort != nil {
		// Sorting changes no data: Agents may do it with interact.
		h.selectRow = true
		h.Cursor(CursorPointer).HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { e.emitSort(cx, c.id, cx.Modifiers()&ModShift != 0) })
	}
	if e.isHeaderInteractive(c) {
		h.Focusable().FocusStyle(func(s *Style) { s.Border(1, th.Focus) }).
			OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
				return e.handleHeaderKey(cx, headerID, c, ts, layout, navIDs, ev)
			})
	}
	if e.reorderableColumns {
		e.attachColumnDrag(h, headerID, c, ts, layout)
	}
	if e.hasColumnMenu() {
		h.ContextMenu(func(cx *Cx) []MenuItem {
			return e.buildColumnMenuItems(cx, c.id, ts, layout)
		})
	}
	handleID := joinID(headerID, c.id+"/resize")
	minW, onResize := max(c.minW, 0), e.onResize
	handle := Div().ID("resize").Role(RoleSeparator).Label(b.appStrings().ResizeColumn(c.title)).Absolute().Top(0).Bottom(0).InsetEnd(0).Width(6).
		Cursor(CursorResizeEW).
		Child(Div().Absolute().Top(6).Bottom(6).InsetEnd(0).Width(1).Background(th.Border)).
		OnDrag(func(cx *Cx, ev DragEvent) {
			handleHeaderResizeDrag(cx, ts, c.id, handleID, minW, onResize, ev)
		})
	return h.Child(handle)
}

func (e *tableColumnEngine[T]) applyHeaderSortIndicator(b *builder, h *DivElement, colID string) {
	sortIdx := findTableSort(e.sorts, colID)
	if sortIdx < 0 {
		return
	}
	desc := e.sorts[sortIdx].Descending
	icon, dir := IconChevronUp, semanticSortAscending
	if desc {
		icon, dir = IconChevronDown, semanticSortDescending
	}
	attrs := h.attrs()
	attrs.sortDir = dir
	if runtime.GOOS == "darwin" {
		// Provide a localized ValueText fallback on macOS without writing English status words to Value.
		attrs.valueText = formatSortFallbackText(b.appStrings(), desc, sortIdx+1, len(e.sorts))
	}
	h.Child(Icon(icon).FontSize(11).Shrink(0))
	if len(e.sorts) > 1 {
		h.Child(Text(strconv.Itoa(sortIdx + 1)).FontSize(10).TextColor(b.th.TextMuted).Shrink(0))
	}
}

func (e *tableColumnEngine[T]) attachColumnDrag(h *DivElement, headerID string, c *TableColumn[T], ts *tableState, layout tableColumnLayout[T]) {
	if c.isMovable() {
		colID := c.id
		orderSnap := layout.allOrder
		byIDSnap := layout.byID
		hiddenSnap := maps.Clone(layout.hidden)
		h.Draggable(tableColDrag{
			tableID:  e.tableID,
			headerID: headerID,
			columnID: colID,
			canDrop: func(targetColID string, after bool) bool {
				_, ok := reorderDraggedColumnIDs(orderSnap, byIDSnap, hiddenSnap, colID, targetColID, after)
				return ok
			},
		})
	}
	tableID, targetID := e.tableID, c.id
	h.OnDrop(func(cx *Cx, ev DropEvent) {
		drag, ok := ev.Data.(tableColDrag)
		if !ok || drag.tableID != tableID || drag.columnID == "" || drag.columnID == targetID {
			return
		}
		after := columnDropAfter(ev.X, ev.Width, cx.LayoutDirection())
		liveOrder := mergeColumnOrder(e.activeOrder(ts), layout.rawIDs)
		next, moved := reorderDraggedColumnIDs(liveOrder, layout.byID, e.activeHidden(ts), drag.columnID, targetID, after)
		if moved {
			e.applyOrderChange(cx, ts, next)
		}
	})
}

func (e *tableColumnEngine[T]) handleHeaderKey(cx *Cx, headerID string, c *TableColumn[T], ts *tableState, layout tableColumnLayout[T], navIDs []string, ev KeyEvent) bool {
	key := cx.LayoutDirection().logicalHorizontalKey(ev.Key)
	switch ev.Mods {
	case 0:
		return e.handleHeaderPlainKey(cx, headerID, c, navIDs, key)
	case ModShift:
		if (key == KeyEnter || key == KeySpace) && c.sortable && e.onSort != nil {
			e.emitSort(cx, c.id, true)
			return true
		}
		return false
	case ModAlt:
		if !e.reorderableColumns || (key != KeyLeft && key != KeyRight) {
			return false
		}
		dir := 1
		if key == KeyLeft {
			dir = -1
		}
		if next, moved := stepVisibleColumn(layout.cols, layout.allOrder, layout.byID, c.id, dir); moved {
			e.applyOrderChange(cx, ts, next)
			if e.shouldRevealMovedHeader(cx.w, headerID, c.id) {
				cx.w.revealFocus = true
				cx.w.markDirty()
			}
		}
		return true
	case modKey():
		if key != KeyLeft && key != KeyRight {
			return false
		}
		delta := float32(10)
		if key == KeyLeft {
			delta = -delta
		}
		e.resizeColumnBy(cx, headerID, c, ts, delta)
		return true
	default:
		return false
	}
}

func (e *tableColumnEngine[T]) shouldRevealMovedHeader(w *windowRuntime, headerID, colID string) bool {
	if e.columnOrder != nil && e.onOrderChange == nil {
		return false
	}
	return w.focus == joinID(headerID, colID) && w.focusAsked == "" && w.focusWant == "" && !w.refAsk.pending()
}

func (e *tableColumnEngine[T]) handleHeaderPlainKey(cx *Cx, headerID string, c *TableColumn[T], navIDs []string, key KeyName) bool {
	switch key {
	case KeyLeft, KeyRight, KeyHome, KeyEnd:
		targetID := stepHeaderNavID(navIDs, c.id, key)
		if targetID != "" {
			cx.Focus(joinID(headerID, targetID))
		}
		return true
	case KeyEnter, KeySpace:
		if c.sortable && e.onSort != nil {
			e.emitSort(cx, c.id, false)
			return true
		}
		return false
	default:
		return false
	}
}

func stepHeaderNavID(navIDs []string, currentID string, key KeyName) string {
	if len(navIDs) == 0 {
		return ""
	}
	idx := slices.Index(navIDs, currentID)
	switch key {
	case KeyHome:
		return navIDs[0]
	case KeyEnd:
		return navIDs[len(navIDs)-1]
	case KeyLeft:
		if idx > 0 {
			return navIDs[idx-1]
		}
		return navIDs[0]
	case KeyRight:
		if idx >= 0 && idx+1 < len(navIDs) {
			return navIDs[idx+1]
		}
		return navIDs[len(navIDs)-1]
	default:
		return ""
	}
}

func (e *tableColumnEngine[T]) resizeColumnBy(cx *Cx, headerID string, c *TableColumn[T], ts *tableState, delta float32) {
	minW := max(c.minW, 0)
	cur := max(c.width, minW)
	if n := cx.w.presented.byID.get(joinID(headerID, c.id)); n != nil {
		cur = n.localSize(cx.w.scale).Width
	} else if w, ok := ts.widths[c.id]; ok && e.onResize == nil {
		cur = w
	}
	w := max(minW, cur+delta)
	if e.onResize != nil {
		e.onResize(cx, c.id, w)
		return
	}
	ts.setWidth(c.id, w)
	cx.w.markDirty()
}

func (e *tableColumnEngine[T]) buildColumnMenuItems(cx *Cx, colID string, ts *tableState, layout tableColumnLayout[T]) []MenuItem {
	var items []MenuItem
	if e.columnMenu {
		s := cx.w.app.resolvedStrings()
		items = appendMenuSection(items, e.buildMoveMenuItems(cx, s, colID, ts, layout))
		items = appendMenuSection(items, e.buildVisibilityMenuItems(s, ts, layout))
		items = appendMenuSection(items, []MenuItem{{
			ID:       "reset-columns",
			Title:    s.ResetColumns,
			OnSelect: func(cx *Cx) { e.applyResetColumns(cx, ts, layout) },
		}})
	}
	if e.columnContextMenu != nil {
		items = appendMenuSection(items, e.columnContextMenu(cx, colID))
	}
	return items
}

func appendMenuSection(dst, section []MenuItem) []MenuItem {
	if len(section) == 0 {
		return dst
	}
	if len(dst) > 0 {
		dst = append(dst, MenuSeparator)
	}
	return append(dst, section...)
}

func (e *tableColumnEngine[T]) buildMoveMenuItems(cx *Cx, s *Strings, colID string, ts *tableState, layout tableColumnLayout[T]) []MenuItem {
	if !e.reorderableColumns {
		return nil
	}
	leftDir, rightDir := -1, 1
	if cx.LayoutDirection() == LayoutDirectionRightToLeft {
		leftDir, rightDir = 1, -1
	}
	leftNext, canLeft := stepVisibleColumn(layout.cols, layout.allOrder, layout.byID, colID, leftDir)
	rightNext, canRight := stepVisibleColumn(layout.cols, layout.allOrder, layout.byID, colID, rightDir)
	return []MenuItem{
		{
			ID:       "move-left",
			Title:    s.MoveLeft,
			Disabled: !canLeft,
			OnSelect: func(cx *Cx) { e.applyOrderChange(cx, ts, leftNext) },
		},
		{
			ID:       "move-right",
			Title:    s.MoveRight,
			Disabled: !canRight,
			OnSelect: func(cx *Cx) { e.applyOrderChange(cx, ts, rightNext) },
		},
	}
}

func (e *tableColumnEngine[T]) buildVisibilityMenuItems(_ *Strings, ts *tableState, layout tableColumnLayout[T]) []MenuItem {
	var checks []MenuItem
	visibleCount := len(layout.cols)
	for _, col := range layout.rawCols {
		if !col.isHideable() {
			continue
		}
		cid := col.id
		visible := !layout.hidden[cid]
		if visibleCount == 1 && layout.cols[0].id == cid {
			visible = true
		}
		checks = append(checks, MenuCheckboxItem(visible, MenuItem{
			ID:       "col-" + cid,
			Title:    col.title,
			Disabled: visible && visibleCount <= 1,
			OnSelect: func(cx *Cx) { e.applyVisibilityChange(cx, ts, cid, !visible, layout) },
		}))
	}
	return checks
}

func (ts *tableState) setWidth(columnID string, width float32) {
	if ts.widths == nil {
		ts.widths = make(map[string]float32)
	}
	ts.widths[columnID] = width
}

func (ts *tableState) previewWidthFor(b *builder, columnID string, controlled bool) (float32, bool) {
	if controlled {
		return 0, false
	}
	w, ok := ts.widths[columnID]
	// Capture can be released without a DragEnd. Only preview a pending width
	// while the same handle still owns the pointer.
	d := ts.drag
	if d.column == columnID && d.handle != "" && isActiveResizeHandle(b.w, d) {
		return d.preview, true
	}
	return w, ok
}

func isActiveResizeHandle(w *windowRuntime, d tableResize) bool {
	if d.token != 0 {
		return w.interact.activeTokenFor(d.handle) == d.token
	}
	return w.interact.isCapturedID(d.handle)
}

func resolveResizeDragSession(w *windowRuntime, ts *tableState, handleID string, phase DragPhase) (tableResize, bool) {
	switch phase {
	case DragStart:
		return ts.drag, true
	case DragEnd:
		if up, ok := w.interact.normalUpTable(handleID); ok {
			return up, true
		}
		if ts.drag.handle != handleID || !canContinueControlGesture(w, ts.drag.token) {
			return tableResize{}, false
		}
		d := ts.drag
		ts.drag = tableResize{}
		return d, true
	default:
		if ts.drag.handle != handleID || !canContinueControlGesture(w, ts.drag.token) {
			return tableResize{}, false
		}
		return ts.drag, true
	}
}

func liveResizeHandle(f *frame, handleID string) *node {
	target := f.byID.get(handleID)
	if target == nil || target.role != RoleSeparator || target.isHidden() ||
		target.disabled || target.isBusy() || target.onDrag == nil {
		return nil
	}
	return target
}

func handleHeaderResizeDrag(cx *Cx, ts *tableState, colID, handleID string, minW float32, onResize func(*Cx, string, float32), e DragEvent) {
	d, ok := resolveResizeDragSession(cx.w, ts, handleID, e.Phase)
	if !ok {
		return
	}
	// Never report a stale column for a removed or disabled handle.
	f := cx.w.presented
	target := liveResizeHandle(f, handleID)
	if target == nil {
		return
	}
	n := f.parent(target)
	if e.Phase == DragStart {
		tok := cx.w.interact.activeTokenFor(handleID)
		start := n.localSize(cx.w.scale).Width
		preview, ok := ts.widths[colID]
		if !ok {
			preview = start
		}
		ts.drag = tableResize{
			token:   tok,
			column:  colID,
			handle:  handleID,
			start:   start,
			preview: preview,
		}
		cx.w.interact.bindTableUnlock(tok, ts)
		return
	}
	// DX is in window pixels. In RTL the handle is on the left.
	dx := e.DX / n.zoom
	if n.ts.layoutDirection == LayoutDirectionRightToLeft {
		dx = -dx
	}
	w := max(minW, d.start+dx)
	if onResize != nil {
		onResize(cx, colID, w)
		return
	}
	if !canContinueControlGesture(cx.w, d.token) {
		return
	}
	if e.Phase == DragEnd {
		ts.setWidth(colID, w)
	} else if ts.drag.token == d.token && ts.drag.handle == handleID {
		ts.drag.preview = w
	}
}

func buildTableRowCell[T any](cx *Cx, th *Theme, rowsID string, tModel ListModel[T], c *TableColumn[T], size func(*DivElement),
	item T, rowIdx int, rowKey string, focusesRow bool, onClick func(*Cx, int, string), onActivate func(*Cx, int),
	onRowMenu func(*Cx, T, int, float32, float32), rowMenu func(*Cx, T, int) []MenuItem,
) *DivElement {
	cell := Div().ID(c.id).Role(RoleCell).Row().AlignItems(Center).PaddingX(8).JustifyContent(c.align)
	size(cell)
	cell.focusesRow = focusesRow
	if onClick != nil {
		colID := c.id
		cell.selectRow = true
		cell.Focusable().Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			FocusStyle(func(s *Style) { s.Border(1, th.Accent) }).
			OnClick(func(cx *Cx) {
				s, cur := resolveTableRow(cx, rowsID, tModel, rowKey, rowIdx)
				if cur < 0 {
					return
				}
				if s != nil && s.selectable {
					s.click(cx, cur)
					_, cur = resolveTableRow(cx, rowsID, tModel, rowKey, cur)
					if cur < 0 {
						return
					}
				}
				onClick(cx, cur, colID)
			})
		if onActivate != nil {
			cell.OnDoubleClick(func(cx *Cx) {
				if _, cur := resolveTableRow(cx, rowsID, tModel, rowKey, rowIdx); cur >= 0 {
					onActivate(cx, cur)
				}
			})
		}
	}
	if onRowMenu != nil {
		cell.OnContextMenu(func(cx *Cx, x, y float32) { onRowMenu(cx, item, rowIdx, x, y) })
	}
	if rowMenu != nil {
		cell.ContextMenu(func(cx *Cx) []MenuItem { return rowMenu(cx, item, rowIdx) })
	}
	if c.cell != nil {
		cell.Child(c.cell(cx, item, rowIdx))
	} else if c.text != nil {
		text := Text(c.text(item)).Grow(1).MinWidth(0).TextAlign(c.align)
		if !c.wrap {
			text.Truncate()
		} else {
			text.OverflowWrap(OverflowWrapAnywhere)
			cell.PaddingY(4).OverflowHidden()
			if c.maxLines > 0 {
				text.MaxLines(c.maxLines)
			}
		}
		cell.Child(text)
	}
	return cell
}

// paintColumnDragIndicator draws a 2px accent insertion line at the active
// drop target edge while dragging a table column header.
func (b *builder) paintColumnDragIndicator(sc *scene.Scene) {
	d := b.w.interact.dnd
	if d == nil || !d.active || d.external || d.over == "" {
		return
	}
	drag, ok := d.data.(tableColDrag)
	if !ok {
		return
	}
	target := b.f.byID.get(d.over)
	if target == nil || target.isHidden() || target.role != RoleColumnHeader {
		return
	}
	parent := b.f.parent(target)
	if parent == nil || parent.id != drag.headerID {
		return
	}
	local := b.f.local(target, d.last)
	after := columnDropAfter(local.X, target.localSize(b.scale).Width, target.ts.layoutDirection)
	if drag.canDrop != nil && !drag.canDrop(lastIDSegment(target.id), after) {
		return
	}
	r := b.f.windowBounds(target)
	x := r.X
	if (target.ts.layoutDirection == LayoutDirectionRightToLeft) != after {
		x = r.X + r.Width
	}
	bar := Rect{X: x - 1, Y: r.Y, Width: 2, Height: r.Height}.Intersect(b.f.window(target).clip)
	if bar.Empty() {
		return
	}
	th := b.f.effectiveTheme(target, b.th)
	sc.AddQuad(scene.Quad{Bounds: b.phys(bar), Fill: toSceneColor(th.Accent, 1)})
}

func lastIDSegment(id string) string {
	for i := len(id) - 1; i >= 0; i-- {
		if id[i] == '/' {
			return id[i+1:]
		}
	}
	return id
}

// resolveTableRow locates the row with key against the live table model,
// returning the live listSpec (if present) and the current non-header index.
func resolveTableRow[T any](cx *Cx, rowsID string, model ListModel[T], key string, hint int) (*listSpec, int) {
	if n := cx.w.presented.byID.get(rowsID); n != nil && n.list != nil {
		s := n.list.liveInput()
		at := s.indexOf(key, hint)
		if at < 0 || s.isHeaderRow(at) {
			return s, -1
		}
		return s, at
	}
	if model == nil {
		return nil, -1
	}
	return nil, modelIndexOf(model.Len(), model.Key, model, key, hint)
}
