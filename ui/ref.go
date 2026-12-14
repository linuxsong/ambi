package ui

import (
	"fmt"
	"sync/atomic"
)

// Ref names one element without spelling its full ID. Keep a Ref in your
// view or model (the zero value is ready to use), attach it while
// rendering with the element's Ref method, and use it from handlers:
//
//	type Search struct {
//		query string
//		field ui.Ref
//	}
//
//	// Render:
//	ui.TextField("query", s.query).OnChange(func(cx *ui.Cx, v string) { s.query = v }).Ref(&s.field)
//
//	// Any handler, in any view of the window:
//	s.field.Focus(cx)
//
// A full ID is the path of every ancestor with an ID ("app/main/search/
// query"), so it changes whenever the UI is wrapped in a new container or
// a part moves to another view. A Ref follows the element instead: it is
// resolved against each frame the window builds.
//
// Rules:
//   - The element needs an ID (as for focus and scrolling with IDs).
//   - A Ref names one element per window: attaching it to two elements of
//     the same frame is a build error, like a duplicate ID. Inside a List
//     or GridView attach it to at most one item (for example the one being
//     edited). Use the collection's own Ref with ScrollToIndex to reach other items.
//   - Requests (Focus, ScrollIntoView, ScrollToIndex, ScrollTo) apply to the
//     next frame, so the element may be added by the same handler. If that
//     frame has no element with the Ref, the error is reported to OnError.
//   - A Ref on a Table names its rows List ("<table>/rows"), which takes the
//     focus and is what ScrollToIndex scrolls.
//
// Do not copy a Ref after attaching it (go vet reports copies): attach and
// use the same variable, typically a field of a view held by pointer.
type Ref struct {
	at atomic.Pointer[refAt]
}

// refAt is where a Ref was last presented.
type refAt struct {
	w  *windowRuntime
	id string
}

// ID returns the full ID of the element the Ref is attached to in the
// latest presented frame, or "" if no presented frame has it. Use it where
// a string ID is needed, for example in tests: w.Click(v.save.ID()). Safe
// from any goroutine. Inside a handler it describes the frame on screen,
// not changes made by the handler.
func (r *Ref) ID() string {
	if a := r.at.Load(); a != nil {
		return a.id
	}
	return ""
}

// Focus moves keyboard focus to the element, like Cx.Focus with its full
// ID. The element may first appear in the next frame (a dialog opened by
// the same handler); if that frame has no element with the Ref, or it
// cannot take focus, the error is reported to OnError. A click or Tab
// that moves the focus before that frame wins over the request.
func (r *Ref) Focus(cx *Cx) {
	w := cx.w
	if w.rechecking {
		return
	}
	w.verifyMutation()
	w.focusAsked = "" // the latest request wins
	w.refAsk.focus, w.refAsk.focusMove = r, true
	if n := w.presentedRef(r); n != nil {
		// Focus now, as Cx.Focus does, so the next frame is built with
		// it; that frame moves it again if the element got another ID.
		w.requestFocus(n.id)
	}
	w.markDirty()
}

// ScrollIntoView scrolls the scroll containers around the element so that
// it is visible at the next frame, like Cx.ScrollIntoView.
func (r *Ref) ScrollIntoView(cx *Cx, opts ScrollOptions) {
	cx.requestScroll(scrollCommand{ref: r, kind: scrollCommandReveal, options: opts})
}

// ScrollToIndex scrolls the List, Table or GridView with the Ref so the
// item at the given model index is revealed, like Cx.ScrollToIndex.
func (r *Ref) ScrollToIndex(cx *Cx, index int, opts ScrollOptions) {
	cx.w.verifyMutation()
	if index < 0 {
		return
	}
	cx.requestScroll(scrollCommand{ref: r, kind: scrollCommandIndex, index: index, options: opts})
}

// ScrollTo sets the vertical offset of the scroll container or multi-line
// text field with the Ref at the next frame, like Cx.ScrollTo (math.Inf(1)
// for the bottom).
func (r *Ref) ScrollTo(cx *Cx, y float32, opts ScrollOptions) {
	cx.requestScroll(scrollCommand{ref: r, kind: scrollCommandOffset, y: y, options: opts})
}

// refRequests are Ref requests waiting for the next frame.
type refRequests struct {
	focus *Ref
	// focusMove makes the next frame move the focus to the element, which
	// may not have been presented or may have got another ID meanwhile. A
	// click or Tab after the request clears it (userMovedFocus): that frame
	// then only checks the request.
	focusMove bool
}

// pending reports a request the next frame applies or checks while
// building: no subtree is then reused, so that every Ref is attached.
func (q *refRequests) pending() bool {
	return q.focus != nil
}

// userMovedFocus keeps a click or Tab handled after a Ref focus request
// from being undone by the next frame (the latest request wins, as with
// Cx.Focus). The request is still checked.
func (q *refRequests) userMovedFocus() { q.focusMove = false }

func (q *refRequests) clearFocus() { q.focus, q.focusMove = nil, false }

// setRef attaches r (see the generated Ref methods).
func (b *base) setRef(r *Ref) { b.ref = r }

// presentedRef returns the element with r in the presented frame.
func (w *windowRuntime) presentedRef(r *Ref) *node {
	if w.presented == nil {
		return nil
	}
	return w.presented.refs[r]
}

// attachRef records that n carries r in the frame being built and applies
// requests made through r, which may predate the element.
func (b *builder) attachRef(n *node, r *Ref, scope string) bool {
	if r == nil {
		return true
	}
	if n.ref != r {
		n.ref = r
	}
	if n.id == "" {
		where := "at the root"
		if scope != "" {
			where = fmt.Sprintf("under %q", scope)
		}
		b.errorf("element with a Ref %s needs an ID (use .ID(...))", where)
		return false
	}
	if prev := b.f.refs[r]; prev != nil {
		b.errorf("Ref attached to two elements, %q and %q: a Ref names one element (in List rows attach it to at most one row)", prev.id, n.id)
		return false
	}
	if b.f.refs == nil {
		b.f.refs = map[*Ref]*node{}
	}
	b.f.refs[r] = n
	w, q := b.w, &b.w.refAsk
	if q.focus == r && q.focusMove && w.focus != n.id {
		verifyValue(w, "Ref focus:"+n.id, func() bool { return w.setFocus(n.id, true) })
	}
	return true
}

// publishRefIDs atomically publishes f's Ref IDs and unpublishes dropped Refs
// after the frame's slots and state are logically committed.
func (w *windowRuntime) publishRefIDs(prev, f *frame) {
	for r, n := range f.refs {
		if a := r.at.Load(); a == nil || a.w != w || a.id != n.id {
			r.at.Store(&refAt{w: w, id: n.id})
		}
	}
	unpublishRefs(w, prev, f.refs)
}

// commitRefFocus consumes and resolves the queued entry Ref focus request at
// commit phase 1 against f's committed element snapshot.
func (w *windowRuntime) commitRefFocus(prev, f *frame) {
	q := w.refAsk
	w.refAsk = refRequests{}
	if r := q.focus; r != nil {
		switch n := f.refs[r]; {
		case n == nil:
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus: %s", r.missingIn(prev)))
		case !n.focusable || n.isHidden() || n.disabled:
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus: %q (Ref) cannot take focus (not focusable, hidden or disabled)", n.id))
		case q.focusMove && w.focus != n.id:
			w.setFocus(n.id, true)
		}
	}
}

// dropRefs forgets the Refs of a closed window.
func (w *windowRuntime) dropRefs() {
	unpublishRefs(w, w.presented, nil)
}

func unpublishRefs(w *windowRuntime, f *frame, keep map[*Ref]*node) {
	if f == nil {
		return
	}
	for r := range f.refs {
		if keep[r] == nil {
			r.unpublish(w)
		}
	}
}

// unpublish clears the ID if window w published it.
func (r *Ref) unpublish(w *windowRuntime) {
	if a := r.at.Load(); a != nil && a.w == w {
		r.at.CompareAndSwap(a, nil)
	}
}

func (r *Ref) missing() string { return r.missingIn(nil) }

// missingIn describes a Ref absent from the committed frame, falling back to prev.
func (r *Ref) missingIn(prev *frame) string {
	id := r.ID()
	if id == "" && prev != nil && prev.refs[r] != nil {
		id = prev.refs[r].id
	}
	if id != "" {
		return fmt.Sprintf("Ref is not attached to any element (last attached to %q)", id)
	}
	return "Ref is not attached to any element (not rendered, or rendered in another window)"
}
