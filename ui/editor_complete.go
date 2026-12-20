package ui

import (
	"context"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// completionID identifies one request, even if the editor is remounted
// under the same ID and starts numbering requests from scratch.
type completionID struct {
	id         string
	epoch, seq uint64
}

// completionState is the completion list of an editor.
type completionState struct {
	owner   View   // task keys are scoped to the requesting view
	seq     uint64 // current request; answers to older ones are dropped
	result  uint64 // each publication within a request replaces all rows
	open    bool
	stale   bool // a newer request is pending: items are shown but cannot be accepted
	pending bool // a Go answer is running
	items   []Completion
	text    string // the text the items were made for
	sel     int    // selected item, -1 for none
}

const (
	completionRows    = 8  // visible list rows
	completionPadding = 4  // vertical padding of the list
	completionRowH    = 24 // list row height (logical px)
)

func completionTaskKey(id string) string { return "ui.editor.complete " + id }

// isEditor reports whether n is a self-drawn Editor.
func isEditor(n *node) bool { return n != nil && n.tf != nil && n.tf.editor != nil }

func (w *windowRuntime) canComplete(n *node) bool {
	return isEditor(n) && n.tf.editor.complete != nil && !n.disabled && !n.tf.readOnly && !n.isHidden() &&
		!w.closed && !w.hidden && !w.composing && w.focus == n.id
}

// requestCompletion asks editor n's Complete function for completions.
func (w *windowRuntime) requestCompletion(n *node, ed *editState, trig CompletionTrigger) {
	if !w.prepareCompletionState(n, ed) {
		return
	}
	w.dispatchCompletion(n, ed, trig)
}

func (w *windowRuntime) prepareCompletionState(n *node, ed *editState) bool {
	if !w.canComplete(n) {
		return false
	}
	c := &ed.cmp
	if c.owner != nil && c.owner != n.owner {
		w.closeCompletion(n, ed)
	}
	c.owner = n.owner
	c.seq++
	(w.nodeContext(n)).CancelTask(completionTaskKey(n.id))
	c.pending, c.stale, c.sel = false, c.open, -1
	return true
}

func (w *windowRuntime) prepareFocusCompletion(n *node, ed *editState, dst *[]postCommitEvent) {
	if !w.prepareCompletionState(n, ed) {
		return
	}
	w.markDirty()
	if dst != nil {
		*dst = append(*dst, postCommitEvent{
			kind:      postCommitEditorComplete,
			id:        n.id,
			text:      ed.text,
			editEpoch: ed.epoch,
			textRev:   ed.textRevision,
			reqSeq:    ed.cmp.seq,
			caret:     ed.caret,
		})
	}
}

func (w *windowRuntime) dispatchFocusCompletion(n *node, ed *editState) {
	w.dispatchCompletion(n, ed, TriggerFocus)
}

func (w *windowRuntime) dispatchCompletion(n *node, ed *editState, trig CompletionTrigger) {
	spec := n.tf.editor
	c := &ed.cmp
	r := &CompletionRequest{Text: ed.text, Caret: ed.caret, Trigger: trig, w: w, key: completionID{n.id, ed.epoch, c.seq}, dispatching: true}
	spec.complete(w.nodeContext(n), r)
	r.dispatching = false
	if c.seq == r.key.seq && !c.pending && (!c.open || c.stale) {
		w.closeCompletion(n, ed)
	}
	w.afterHandler(n.owner, causeEvent, n.id)
	w.markDirty()
}

// requestEditor returns the editor of a current request: focused, and not
// asked again or closed since.
func (w *windowRuntime) requestEditor(key completionID) (*node, *editState) {
	n := w.presentedNode(key.id)
	st := w.states[key.id]
	if n == nil || st == nil || st.edit == nil || st.edit.epoch != key.epoch || st.edit.cmp.seq != key.seq {
		return nil, nil
	}
	if !w.canComplete(n) || n.owner != st.edit.cmp.owner {
		w.closeCompletion(n, st.edit)
		return nil, nil
	}
	ed := w.fieldEdit(n)
	if ed == nil || ed.cmp.seq != key.seq {
		return nil, nil
	}
	return n, ed
}

func (w *windowRuntime) showCompletions(r *CompletionRequest, items []Completion) {
	n, ed := w.requestEditor(r.key)
	if ed == nil {
		return
	}
	if ed.text != r.Text || ed.caret != r.Caret {
		w.closeCompletion(n, ed)
		return
	}
	items, bad := validCompletions(r.Text, items)
	if bad != "" {
		w.app.reportError(fmt.Errorf("ui: Editor %q: completion %s", n.id, bad))
		if n, ed = w.requestEditor(r.key); ed == nil {
			return
		}
	}
	c := &ed.cmp
	// PointerUp resolves the pressed ID in the latest frame. A replacement
	// reuses the row IDs, so also cancel any press on the previous list.
	listID := joinID(n.id, "completions")
	if capID := w.captureID(); capID != "" && onOrIn(capID, listID) {
		if tok := w.interact.activeTokenFor(capID); tok != 0 {
			plan := w.retireAllInternal(retireCompletionReplace)
			w.applyTeardownPaintOnly(&plan)
		}
	}
	c.result++
	c.items, c.text, c.sel, c.stale = items, r.Text, -1, false
	c.open = len(items) > 0
	if st := w.states[listID]; st != nil {
		st.setScroll(Point{}) // a new list starts at the top
	}
	if !c.open && !c.pending && !r.dispatching {
		w.closeCompletion(n, ed)
	}
	w.markDirty()
}

func (w *windowRuntime) goCompletions(r *CompletionRequest, work func(ctx context.Context) []Completion) {
	n, ed := w.requestEditor(r.key)
	if ed == nil {
		return
	}
	ed.cmp.pending = true
	(w.nodeContext(n)).Task(completionTaskKey(n.id), func(ctx context.Context) func(*Cx) {
		items := work(ctx)
		return func(*Cx) {
			if _, ed := w.requestEditor(r.key); ed != nil {
				ed.cmp.pending = false
				w.showCompletions(r, items)
			}
		}
	})
}

// validCompletions drops items whose range does not fit t and cleans up
// their Matched ranges, describing the first problem.
func validCompletions(t string, items []Completion) (out []Completion, bad string) {
	boundary := func(i int) bool { return i == len(t) || utf8.RuneStart(t[i]) }
	for _, it := range items {
		if it.From < 0 || it.To < it.From || it.To > len(t) || !boundary(it.From) || !boundary(it.To) {
			if bad == "" {
				bad = fmt.Sprintf("item %q has range [%d, %d) outside the text or splitting a character", it.Label, it.From, it.To)
			}
			continue
		}
		var badMatch bool
		if it.Matched, badMatch = cleanMatched(it.Label, it.Matched); badMatch && bad == "" {
			bad = fmt.Sprintf("item %q has a matched range outside its label or splitting a character", it.Label)
		}
		out = append(out, it)
	}
	return out, bad
}

// closeCompletion closes editor n's list and cancels its pending request.
func (w *windowRuntime) closeCompletion(n *node, ed *editState) {
	c := &ed.cmp
	c.seq++
	if c.open || c.pending {
		w.markDirty()
	}
	if c.pending && !w.verifying() {
		cx := w.nodeContext(n)
		if c.owner != nil {
			cx.view = c.owner
		}
		cx.CancelTask(completionTaskKey(n.id))
	}
	*c = completionState{seq: c.seq, sel: -1}
}

// closeFocusedCompletion closes the list of the focused editor, if any.
func (w *windowRuntime) closeFocusedCompletion() {
	if n := w.focusedNode(); isEditor(n) {
		if st := w.states[n.id]; st != nil && st.edit != nil {
			w.closeCompletion(n, st.edit)
		}
	}
}

// commitEditorCompletion runs after state pruning but before publishVersions.
// Only the committed frame may cancel a request for a removed editor.
func (w *windowRuntime) commitEditorCompletion(f *frame) {
	id := w.focus
	if id == "" {
		return
	}
	st := w.states[id]
	if st != nil && st.edit != nil {
		c := &st.edit.cmp
		if !c.pending && !c.open {
			return
		}
		if n := f.byID.get(id); n != nil {
			if !w.canComplete(n) || n.owner != c.owner || f.blocked(n) {
				w.closeCompletion(n, st.edit)
			}
			return
		}
	} else if len(w.tasks) == 0 {
		return
	}
	// The slot still names the previous editor, even when its element
	// state has gone. The owning view may outlive the editor.
	s := w.slots[layoutKey{id: id}]
	if s != nil && isEditor(s.cur) && s.cur.tf.editor.complete != nil {
		if st != nil && st.edit != nil {
			w.closeCompletion(s.cur, st.edit)
		} else {
			w.cancelTask(taskKey{s.cur.owner, completionTaskKey(id)})
		}
	}
}

// acceptCompletion applies item i of editor n's list.
func (w *windowRuntime) acceptCompletion(n *node, ed *editState, i int) bool {
	if !w.canComplete(n) || w.presentedNode(n.id) != n || n.owner != ed.cmp.owner || w.fieldEdit(n) != ed {
		return false
	}
	c := &ed.cmp
	if !c.open || c.stale || i < 0 || i >= len(c.items) || c.text != ed.text {
		return false
	}
	it := c.items[i]
	ins := it.Insert
	if ins == "" {
		ins = it.Label
	}
	ins = sanitizeFor(n, ins)
	changed := ed.replaceRange(editOther, it.From, it.To, ins)
	ed.lastKind = editNone
	w.closeCompletion(n, ed)
	if changed {
		w.fieldChanged(n, ed)
	} else {
		w.requestAreaCaret(n, ed, 0)
	}
	if it.Retrigger {
		w.requestCompletion(n, ed, TriggerExplicit)
	}
	w.markDirty()
	return true
}

// selectCompletion moves the selection of an open list by a key.
func (w *windowRuntime) selectCompletion(n *node, c *completionState, key KeyName) {
	last := len(c.items) - 1
	switch key {
	case "down":
		c.sel = min(c.sel+1, last)
	case "up":
		if c.sel < 0 {
			c.sel = last
		} else {
			c.sel = max(c.sel-1, 0)
		}
	case "pagedown":
		c.sel = min(c.sel+completionRows, last)
	case "pageup":
		c.sel = max(c.sel-completionRows, 0)
	}
	// Keep the selected row visible in the list, as laid out in the last
	// frame (rows may be taller than the default).
	if f := w.presented; f != nil {
		listID := joinID(n.id, "completions")
		if list, row := f.byID.get(listID), f.byID.get(joinID(listID, strconv.Itoa(c.sel))); list != nil && row != nil {
			w.scrollToShow(list, row.bounds.translate(f.shiftBelow(row, list).add(list.scrollShift())))
		}
	}
	w.markDirty()
}

// editorKey handles a key in a focused Editor: the open list's keys, the
// completion shortcut, the editor's OnKeyDown, then its editing keys.
func (w *windowRuntime) editorKey(n *node, e KeyEvent, cmd platform.EditCommand) bool {
	ed := w.fieldEdit(n)
	if ed == nil {
		return false
	}
	spec := n.tf.editor
	c := &ed.cmp
	if c.open && !n.tf.readOnly && e.Mods == 0 {
		switch e.Key {
		case "down", "up", "pagedown", "pageup":
			if !c.stale {
				w.selectCompletion(n, c, e.Key)
			}
			return true
		case "enter":
			if c.sel >= 0 && w.acceptCompletion(n, ed, c.sel) {
				return true
			}
		}
	}
	if !n.tf.readOnly && e.Key == "space" && e.Mods == ModCtrl {
		w.requestCompletion(n, ed, TriggerExplicit)
		return true
	}
	if spec.onKeyDown != nil && spec.onKeyDown(w.nodeContext(n), e) {
		w.afterHandler(n.owner, causeEvent, n.id)
		return true
	}
	if spec.submitOnEnter && e.Key == "enter" {
		switch e.Mods {
		case 0:
			w.submitField(n)
			return true
		case ModShift:
			if n.tf.readOnly {
				return false
			}
			ed.record(editTyping)
			ed.insert("\n")
			w.closeCompletion(n, ed)
			w.fieldChanged(n, ed)
			return true
		}
	}
	return w.editKey(n, e, cmd)
}

// completionLayer adds the open completion list of a focused editor to the
// frame's layers, placed at the caret. The list and the info panel use the
// window's text style; default item labels keep the editor's font family.
func (b *builder) completionLayer(n *node, owner View) {
	w := b.w
	st := w.states[n.id]
	if st == nil || st.edit == nil || !st.edit.cmp.open {
		return
	}
	c := &st.edit.cmp
	if !w.canComplete(n) || n.owner != c.owner || w.resolvedFieldText(n) != st.edit.text {
		return
	}
	th := b.th
	m := b.controlMetricsForNode(n)
	rowH := m.completionRowMinH
	id := n.id
	key, result := completionID{id, st.edit.epoch, c.seq}, c.result
	custom := n.tf.editor.completionRow
	cx := b.buildNodeContext(n)
	list := Div().ID("completions").Column().PaddingY(completionPadding).Background(th.Surface).Border(1, th.Border).
		Radius(m.radius).Shadow(shadowMdPreset).MinWidth(180).MaxWidth(480).
		MaxHeight(completionRows*rowH + 2*completionPadding + 2).OverflowYScroll().
		Role(RoleList).Label(b.appStrings().Completions)
	if c.stale {
		list.Opacity(0.6)
	}
	// Matched parts are accent colored, except on the selected row where
	// the accent lacks contrast against the selection: there only weight
	// marks them.
	accent := func(s TextSpan) TextSpan { return s.TextColor(th.Accent).FontWeight(Semibold) }
	semibold := func(s TextSpan) TextSpan { return s.FontWeight(Semibold) }
	label := func(it Completion, selected bool) *TextElement {
		t := Text(it.Label)
		if len(it.Matched) > 0 {
			style := accent
			if selected {
				style = semibold
			}
			t = Rich(MatchedSpans(it.Label, it.Matched, style)...)
		}
		if n.ts.family != th.FontFamily.id {
			t.FontFamily(FontFamily{id: n.ts.family})
		}
		return t.Truncate().Grow(1)
	}
	for i, it := range c.items {
		i := i
		row := Div().ID(strconv.Itoa(i)).PaddingX(m.fieldPadX).MinHeight(rowH).Shrink(0).
			Role(RoleRow).Label(it.Label).Selected(i == c.sel).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(*Cx) {
				if n, ed := w.requestEditor(key); ed != nil && ed.cmp.result == result {
					w.acceptCompletion(n, ed, i)
				}
			})
		if custom != nil {
			row.Column().JustifyContent(Center).localChild(verifyValue(w, "completion row:"+id+":"+strconv.Itoa(i), func() Element {
				return custom(cx, it, i == c.sel)
			}))
		} else {
			row.Row().AlignItems(Center).Gap(16).Child(label(it, i == c.sel))
			if it.Detail != "" {
				row.Child(Text(it.Detail).TextColor(th.TextMuted).Truncate().Shrink(0))
			}
		}
		if i == c.sel {
			row.Background(th.Selection).HoverStyle(func(s *Style) { s.Background(th.Selection) })
		}
		list.Child(row)
	}
	content := Div().Row().AlignItems(Start).Gap(4).Child(list)
	if c.sel >= 0 && c.items[c.sel].Info != nil {
		content.Child(Div().ID("completion-info").Column().Padding(10).Background(th.Surface).Border(1, th.Border).
			Radius(m.radius).Shadow(shadowMdPreset).MaxWidth(360).localChild(verifyValue(w, "completion info:"+id, c.items[c.sel].Info)))
	}
	layer := Anchored(content).Gap(2).OnDismiss(func(*Cx) {
		if n, ed := w.requestEditor(key); ed != nil {
			w.closeCompletion(n, ed)
		}
	})
	ts := textStyle{color: th.Text, size: m.fontSize, weight: Regular, family: th.FontFamily.id, layoutDirection: n.ts.layoutDirection, lang: n.ts.lang, fixedTextScale: n.ts.fixedTextScale}
	b.deferLayer(deferredLayer{el: layer, anchor: n, owner: owner, scope: n.id, ts: ts, atCaret: true})
}

// editorCaretRect returns the caret box of a focused editor (logical
// window coordinates).
func (b *builder) editorCaretRect(n *node) Rect {
	return b.f.window(n).rect(b.editorCaret(n))
}

// editorCaret is editorCaretRect in n's space.
func (b *builder) editorCaret(n *node) Rect {
	ed := b.w.fieldEdit(n)
	cb := n.contentBox()
	if ed == nil {
		return Rect{cb.X, cb.Y, 1, cb.Height}
	}
	lc := n.layoutContent(b.scale)
	value, affinity := ed.text, ed.affinity
	s := b.scale / n.zoom // paragraph to window pixels
	shift := startShift(lc.Width * b.scale)
	if value == "" {
		p := b.areaPlaceholderLayout(n, lc.Width)
		cx := placeholderStartCaretX(p, shift)
		return Rect{cb.X + (cx-ed.scrollX)/s, cb.Y - n.scroll.Y*b.scale/s, 1, p.LineHeight / s}
	}
	blk, _, _ := b.areaBlocks(n, ed, value, b.w.editorDecorations(n, value), lc.Width)
	ed.keepCaretVisible(blk, ed.caret, affinity, lc.Width*b.scale)
	x, y := blk.Caret(ed.caret, affinity, shift)
	return Rect{cb.X + (x-ed.scrollX)/s, cb.Y + (y-n.scroll.Y*b.scale)/s, 1, blk.LineHeight() / s}
}
